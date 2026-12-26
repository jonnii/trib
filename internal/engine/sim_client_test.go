package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// work is a change on its way to main. Only its client touches it, until the end.
type work struct {
	*change
	branch    string   // empty if it was pushed straight to main
	commit    string   // the last one that has all of it, before it was handed over
	abandoned bool     // nobody comes back for it
	handed    bool     // whether it was ever handed over or pushed
	back      bool     // whether it was handed back when it was last looked at
	history   []change // what it was before it was mended
	fix       string   // the hotfix that it is on production as, if it is one
	pending   int      // how often somebody looked whether main has that hotfix, plus one
}

// client is somebody who does work and looks after it until it is on main for good. It
// uses trib the way an agent would, through what the command prints.
type client struct {
	*party
	*rand.Rand
	out      *voice
	checking sync.Mutex // keeps the judge from reading work while it is being mended
	mine     []*work
	gone     bool // it vanished
}

func (w *world) client(name string) *client {
	p := w.join(name)
	p.refs = new(simRefWriter)
	return &client{party: p, Rand: rand.New(rand.NewPCG(w.seed, pick(name))), out: &voice{world: w, who: name}}
}

// on is like that of a change, but also knows what the work was before it was mended.
func (w *work) on(c code) string {
	on := w.change.on(c)
	if on == "some" && slices.ContainsFunc(w.history, func(old change) bool { return old.on(c) == "all" }) {
		return "an old version"
	}
	return on
}

func (c *client) one(in int) bool { return c.IntN(in) == 0 }

// must runs git, which has no reason to fail here.
func (c *client) must(args ...string) string {
	out, err := c.repo.git(args...)
	if err != nil && c.ctx.Err() == nil {
		c.fail("%s: %v", c.name, err)
	}
	return out
}

func (c *client) mustCommit(ref string) string {
	id, err := c.repo.commit(ref)
	if err != nil && c.ctx.Err() == nil {
		c.fail("%s: %v", c.name, err)
	}
	return id
}

// fetch gets everything new, however long the network is down.
func (c *client) fetch() {
	for c.repo.fetch(c.ctx, "main") != nil && c.sleep(10*time.Second, c.name) {
	}
}

func (c *client) main() code { return c.read(c.mustCommit(remoteBranchRef("main"))) }

func (c *client) files() code {
	now, err := readCode(c.repo.Dir)
	if err != nil {
		c.fail("%v", err)
	}
	return now
}

// save writes code to the checkout and commits it, if that changes anything or
// finishes a merge.
func (c *client) save(files code, title string) {
	if err := files.write(c.repo.Dir); err != nil {
		c.fail("%v", err)
	}
	c.must("add", "--all")
	merging := c.repo.mergeHead() != ""
	if _, err := c.repo.git("diff", "--cached", "--quiet"); err == nil && !merging {
		return
	}
	if c.on() == simOther || !merging && c.one(3) {
		t := newTrib(c.repo, simBackend{party: c.party}, c.out)
		if t.Commit(c.ctx, CommitOptions{}, []string{"-m", title}) == nil {
			c.count("commits with evidence")
			return
		}
	}
	c.must("commit", "--quiet", "-m", title)
}

// plan makes up a change to some code.
func (c *client) plan(id string, now code) *work {
	files := []string{"src/common/more", "src/a/one", "src/a/two", "src/b/one", "src/b/two", "src/a/" + id, "src/b/" + id, "docs/notes", "docs/" + id}
	w := &work{change: &change{id: id, file: files[c.IntN(len(files))], uses: "base0"}}
	w.notes = c.IntN(3)
	if strings.HasPrefix(w.file, "docs/") {
		w.notes++
		return w
	}
	var symbols []string // those that every part of the code can use
	for _, file := range []string{baseFile, "src/common/more"} {
		for _, line := range now[file] {
			if def, ok := strings.CutPrefix(line, "def "); ok {
				name, _, _ := strings.Cut(def, " ")
				symbols = append(symbols, name)
			}
		}
	}
	if len(symbols) > 0 {
		w.uses = symbols[c.IntN(len(symbols))]
	}
	if spare := c.spare(); spare != "" && spare != w.uses && c.one(4) && !now.used(spare, w.change) && now.defines(spare) {
		w.removes = spare
	}
	if c.IntN(100) < c.bugs || c.name == "pusher" && c.one(3) {
		w.bug = "bug"
		if c.later && c.one(3) {
			w.bug = "slowbug"
		} else if c.on() == simOther && c.one(2) {
			w.bug = "localbug"
			c.count("bugs that some machines miss")
		}
	}
	return w
}

func (c code) defines(symbol string) bool {
	return slices.ContainsFunc(c[baseFile], func(line string) bool { return strings.HasPrefix(line, "def "+symbol+" ") })
}

// spare gives out the symbols that nothing needs, each of them once.
func (w *world) spare() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.nth["spare"] == 4 {
		return ""
	}
	w.nth["spare"]++
	return fmt.Sprint("spare", w.nth["spare"]-1)
}

// start makes a change on a branch of its own. Without anything to build on, that is
// main as the client last saw it, which may be a while ago.
func (c *client) start(id string, on *work) *work {
	from := "origin/main"
	if on != nil {
		from = on.branch
	} else if !c.one(3) {
		c.fetch()
	}
	c.must("switch", "--quiet", "--no-track", "-c", id, from)
	now := c.files()
	w := c.plan(id, now)
	w.branch = id
	w.apply(now)
	c.save(now, "Add "+id)
	w.commit = c.mustCommit("HEAD")
	c.mine = append(c.mine, w)
	c.say(c.name, fmt.Sprintf("made %s: %s", id, w))
	return w
}

func (w *work) String() string {
	s := fmt.Sprintf("%s, uses %s", w.file, w.uses)
	if w.removes != "" {
		s += ", removes " + w.removes
	}
	if w.bug != "" {
		s += ", has a " + w.bug
	}
	return s
}

// land runs trib land on the branch that is checked out.
func (c *client) land(w *work, wait bool, limit time.Duration) (said string, err error) {
	w.handed = true
	c.out.all.Reset()
	t := newTrib(c.repo, simBackend{party: c.party}, c.out)
	err = t.Land(c.ctx, "main", LandOptions{Again: w.back, Wait: WaitOptions{NoWait: !wait, Timeout: limit, Interval: 20 * time.Second}})
	w.back = errors.Is(err, ErrReturned)
	if err != nil {
		c.say(c.name, err.Error())
		return err.Error(), err
	}
	// Which ones go first doesn't depend on the seed's other choices, so those stay the same.
	if !wait && sha256.Sum256([]byte(w.id))[0] < 64 {
		if err := t.Prioritize(c.ctx, "main", "", Priority{By: c.name}); err == nil {
			c.count("put first")
		}
	}
	return c.out.all.String(), nil
}

// deliver gets a piece of work to main, whatever it takes.
func (c *client) deliver(w *work) {
	c.must("switch", "--quiet", w.branch)
	for n := 0; c.ctx.Err() == nil; n++ {
		if n == 60 {
			c.fail("%s still hasn't landed %s after %d tries", c.name, w.id, n)
			return
		}
		limit := time.Duration(c.IntN(2)) * 90 * time.Second
		said, err := c.land(w, true, limit)
		switch {
		case err == nil:
			c.say(c.name, "landed "+w.id)
			return
		case c.ctx.Err() != nil:
			return
		case errors.Is(err, ErrWaiting):
		case errors.Is(err, ErrReturned):
			c.count("handed back")
			if !c.mendBranch(w) {
				c.count("handed back for nothing")
				c.sleep(2*time.Minute, c.name)
			}
		case strings.Contains(said, "bring it back with: "):
			c.bringBack(w, said)
		case errors.Is(err, ErrNotTaken):
			c.count("refused during a pause")
			c.sleep(time.Minute, c.name)
		case strings.Contains(said, "once trib status says"), errors.Is(err, errNet), strings.Contains(said, errNet.Error()):
			c.sleep(time.Minute, c.name)
		case strings.Contains(said, "after it was handed over"):
		default:
			c.fail("%s can't tell what to do about %s: %s", c.name, w.id, said)
			return
		}
	}
}

// merged finishes a merge or something like it. In a conflict, the client takes
// main's side and makes its own change to that again.
func (c *client) merged(w *work, err error, finish ...string) {
	if err == nil {
		return
	}
	if unmerged, _ := c.repo.git("diff", "--name-only", "--diff-filter=U"); unmerged == "" {
		c.fail("%s: %v", c.name, err)
		return
	}
	c.count("conflicts resolved")
	files := c.main().clone()
	w.mend(files)
	w.apply(files)
	if err := files.write(c.repo.Dir); err != nil {
		c.fail("%v", err)
	}
	c.must("add", "--all")
	c.must(finish...)
}

func (w *work) mend(c code) bool {
	was := *w.change
	if !w.change.mend(c) {
		return false
	}
	w.history = append(w.history, was)
	return true
}

// mendBranch brings the branch up to date and takes out what is wrong. It returns
// false if nothing was.
func (c *client) mendBranch(w *work) bool {
	c.fetch()
	_, err := c.repo.git("merge", "--quiet", "--no-edit", "origin/main")
	c.merged(w, err, "commit", "--quiet", "--no-edit")
	files := c.files()
	wrong := w.mend(files)
	w.apply(files)
	c.mendRest(files)
	c.save(files, w.title("Mend "+w.id))
	w.commit = c.mustCommit("HEAD")
	return wrong || err != nil
}

// mendRest mends everything of the client's own that is broken on main. If there are
// two such things, mending one of them doesn't make the checks pass.
func (c *client) mendRest(files code) {
	main := c.main()
	for _, w := range c.mine {
		if w.change.on(main) == "all" && w.mend(files) {
			w.apply(files)
		} else if w.on(main) == "an old version" {
			w.apply(files)
		}
	}
}

// bringBack runs the commands that trib land gives for work that was taken out.
func (c *client) bringBack(w *work, said string) {
	c.count("brought back")
	_, commands, _ := strings.Cut(said, "bring it back with: ")
	commands, _, _ = strings.Cut(commands, "\n")
	for command := range strings.SplitSeq(commands, " && ") {
		args := strings.Fields(command)[1:]
		if args[0] == "merge" || args[0] == "revert" {
			args = append(args, "--no-edit")
		}
		_, err := c.repo.git(args...)
		if args[0] == "cherry-pick" && err != nil && c.must("status", "--porcelain") == "" {
			c.must("cherry-pick", "--skip") // it is there already
			continue
		}
		c.merged(w, err, "commit", "--quiet", "--no-edit")
	}
	files := c.files()
	removed := w.removed()
	w.mend(c.main().clone())
	if w.mend(files); w.removes == "" && c.main().has(removed) && !files.has(removed) {
		files[baseFile] = append(files[baseFile], removed) // something on main needs it now
	}
	w.apply(files)
	c.save(files, w.title("Mend "+w.id))
	w.commit = c.mustCommit("HEAD")
}

// push puts several changes on main without asking anybody.
func (c *client) push(ids ...string) {
	var all []*work
	for c.ctx.Err() == nil {
		c.fetch()
		c.must("checkout", "--quiet", "--detach", "origin/main")
		all = nil
		for _, id := range ids {
			now := c.files()
			w := c.plan(id, now)
			w.handed = true
			w.apply(now)
			if err := now.write(c.repo.Dir); err != nil {
				c.fail("%v", err)
			}
			c.must("add", "--all")
			c.must("commit", "--quiet", "-m", "Push "+id)
			w.commit = c.mustCommit("HEAD")
			all = append(all, w)
		}
		head := c.mustCommit("HEAD")
		_, err := c.repo.git("push", "--quiet", "origin", head+":refs/heads/main")
		if err != nil { // that says nothing about whether it got there
			c.fetch()
			if on, _ := c.repo.contains("origin/main", head); !on {
				c.sleep(10*time.Second, c.name)
				continue
			}
		}
		break
	}
	c.count("pushes to main")
	for _, w := range all {
		c.say(c.name, fmt.Sprintf("pushed %s to main as %s: %s", w.id, short(w.commit), w))
	}
	c.mine = append(c.mine, all...)
}

// race pushes something harmless to main right before the watcher does.
func (p *party) race() {
	p.racing--
	p.count("races for main")
	dir := filepath.Join(p.dir, "racer")
	p.setUp(dir, "fetch", "--quiet", "origin", "main")
	p.setUp(dir, "checkout", "--quiet", "--detach", "FETCH_HEAD")
	w := &work{change: &change{id: fmt.Sprint("race", p.racing), file: "docs/notes", notes: 1}, handed: true}
	files, err := readCode(dir)
	if err != nil {
		p.fail("%v", err)
	}
	w.apply(files)
	if err := files.write(dir); err != nil {
		p.fail("%v", err)
	}
	p.setUp(dir, "add", "--all")
	p.setUp(dir, "commit", "--quiet", "-m", "Push "+w.id)
	w.commit = p.setUp(dir, "rev-parse", "HEAD")
	p.setUp(dir, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	p.say("racer", "pushed "+w.id+" to main as "+short(w.commit))
	p.moved("main", "refs/heads/main", w.commit)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.extra = append(p.extra, w)
}

// work does everything a client has to do, and then looks after it.
func (c *client) work() {
	c.sleep(time.Duration(c.IntN(180))*time.Second, c.name)
	for n := 0; n < c.works && c.ctx.Err() == nil && !c.gone; n++ {
		c.branches(fmt.Sprintf("%s-%d", c.name, n))
		c.sleep(time.Duration(c.IntN(150))*time.Second, c.name)
	}
	c.busy.Add(-1)
	c.lookAfter()
}

func (c *client) branches(id string) {
	w := c.start(id, nil)
	if c.vanish && c.one(8) {
		c.leave(w)
		return
	}
	if c.stacks && c.one(4) {
		c.count("stacks")
		first, second := w, c.start(id+"-top", w)
		if c.one(2) {
			first, second = second, first
		}
		for _, w := range []*work{first, second} {
			c.must("switch", "--quiet", w.branch)
			c.handOver(w)
		}
		if first != w { // the lower one first, so that the other can build on what it became
			first, second = second, first
		}
		c.deliver(first)
		c.deliver(second)
		return
	}
	if c.amends && c.one(4) {
		c.count("amended")
		c.handOver(w)
		c.sleep(time.Duration(c.IntN(60))*time.Second, c.name)
		w.history = append(w.history, *w.change)
		w.notes++
		files := c.files()
		w.apply(files)
		if c.one(2) {
			c.save(files, "Add more to "+w.id)
		} else {
			c.must("reset", "--quiet", "--hard", w.commit)
			if err := files.write(c.repo.Dir); err != nil {
				c.fail("%v", err)
			}
			c.must("add", "--all")
			c.must("commit", "--quiet", "--amend", "-m", "Add "+w.id+" and more")
			for !c.pushBranch(w) && c.sleep(10*time.Second, c.name) {
			}
		}
		w.commit = c.mustCommit("HEAD")
	}
	c.deliver(w)
}

func (c *client) pushBranch(w *work) bool {
	_, err := c.repo.git("push", "--quiet", "--force", "origin", w.branch+":refs/heads/"+w.branch)
	return err == nil
}

// handOver hands work over without waiting for what becomes of it.
func (c *client) handOver(w *work) {
	for c.ctx.Err() == nil {
		if _, err := c.land(w, false, 0); err == nil || errors.Is(err, ErrReturned) {
			return
		}
		c.sleep(10*time.Second, c.name)
	}
}

// leave stops working for good, before or after handing over.
func (c *client) leave(w *work) {
	c.count("vanished")
	c.gone, w.abandoned = true, true
	if c.one(3) {
		c.pushBranch(w)
	} else {
		c.handOver(w)
	}
	c.say(c.name, "vanishes")
	// Somebody has to look after what is on main, and the pusher starts afresh for that.
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, w := range c.mine {
		w.branch = ""
	}
	c.extra, c.mine = append(c.extra, c.mine...), nil
}

// pauser stops landing or new work for a while, now and then, and always resumes it.
func (c *client) pauser() {
	defer c.busy.Add(-1)
	for range c.pauses {
		c.sleep(time.Duration(60+c.IntN(500))*time.Second, c.name)
		opts := []PauseOptions{{Landing: true}, {New: true}, {Landing: true, New: true}}[c.IntN(3)]
		until := func(change func(context.Context, string, PauseOptions) error) bool {
			for c.ctx.Err() == nil {
				err := change(c.ctx, "main", opts)
				if err == nil {
					return true
				}
				c.say(c.name, err.Error())
				c.sleep(20*time.Second, c.name)
			}
			return false
		}
		if !until(c.trib().Pause) {
			return
		}
		c.count("pauses")
		c.say(c.name, fmt.Sprintf("paused: landing %t, new work %t", opts.Landing, opts.New))
		from := time.Now()
		c.sleep(time.Duration(30+c.IntN(500))*time.Second, c.name)
		if opts.Landing {
			c.mu.Lock()
			c.pausedAt = append(c.pausedAt, span{from, time.Now()})
			c.mu.Unlock()
		}
		if !until(c.trib().Resume) {
			return
		}
		c.say(c.name, "resumed")
	}
}

// muter mutes the test that fails at random as soon as it may, and sometimes has it count again.
func (c *client) muter() {
	defer c.busy.Add(-1)
	opts := MuteOptions{Test: "shaky", Why: "it fails for no reason"}
	muted := 0
	for tries := 0; muted < c.mutes && tries < 40; tries++ {
		if !c.sleep(time.Duration(30+c.IntN(90))*time.Second, c.name) {
			return
		}
		if err := c.trib().Mute(c.ctx, "main", opts); err != nil {
			c.say(c.name, err.Error())
			continue
		}
		muted++
		c.count("mutes")
		c.say(c.name, "muted shaky")
		c.sleep(time.Duration(60+c.IntN(600))*time.Second, c.name)
		if c.one(2) {
			if err := c.trib().Unmute(c.ctx, "main", opts); err != nil {
				c.say(c.name, err.Error())
				continue
			}
			c.count("unmutes")
			c.say(c.name, "unmuted shaky")
		}
	}
}

// pusher pushes to main now and then, and looks after that.
func (c *client) pusher() {
	for n := range c.pushes {
		c.sleep(time.Duration(20+c.IntN(200))*time.Second, c.name)
		ids := []string{fmt.Sprintf("%s-%d", c.name, n)}
		for c.one(2) && len(ids) < 4 {
			ids = append(ids, fmt.Sprintf("%s-%d-%d", c.name, n, len(ids)))
		}
		c.push(ids...)
		if c.one(2) {
			c.checkOn()
		}
	}
	c.busy.Add(-1)
	c.lookAfter()
}

func (c *client) lookAfter() {
	for c.sleep(3*time.Minute, c.name) && !c.gone {
		c.checkOn()
	}
}

// checkOn makes sure that all of the client's work is on main and good, and does
// something about it otherwise.
func (c *client) checkOn() {
	c.checking.Lock()
	defer c.checking.Unlock()
	c.mu.Lock()
	if c.name == "pusher" {
		c.mine = append(c.mine, c.extra...)
		c.extra = nil
	}
	c.mu.Unlock()
	for _, w := range c.mine {
		if w.pending > 0 {
			c.bring(w)
			continue
		}
		c.fetch()
		if c.queue().Quarantine.open() || c.ctx.Err() != nil {
			return // it may come back by itself
		}
		on := w.on(c.main())
		if on == "all" && w.bug == "" || w.abandoned && on != "all" && on != "an old version" {
			continue
		}
		c.say(c.name, fmt.Sprintf("main has %s of %s (%s)", on, w.id, w))
		if on != "none" && (c.quarantines || c.reverts) && c.one(2) {
			continue // trib may be about to take it out
		}
		if on != "all" && on != "an old version" && !c.explained(w) {
			c.fail("%s of %s is on main, and nothing says why", on, w.id)
			return
		}
		if w.branch == "" {
			w.abandoned = false
			w.branch = fmt.Sprintf("%s-again", w.id)
			c.must("switch", "--quiet", "--no-track", "-c", w.branch, "origin/main")
			files := c.files()
			w.mend(files)
			w.apply(files)
			c.mendRest(files)
			c.save(files, w.title("Mend "+w.id))
			w.commit = c.mustCommit("HEAD")
		} else if on == "all" || on == "an old version" {
			c.must("switch", "--quiet", w.branch)
			c.mendBranch(w)
		}
		c.deliver(w)
	}
}

// taken is a commit that trib took out of main and didn't put back.
type taken struct{ commit, how string }

// takenOut lists those, by the branch's history alone.
func (p *party) takenOut(ref string) (all []taken) {
	out, err := p.repo.git("log", "--first-parent", "--reverse", "--format=%(trailers:key="+quarantineTrailer+
		",valueonly,separator=%x20)%x00%(trailers:key="+backTrailer+",valueonly,separator=%x20)%x00%(trailers:key="+revertTrailer+",valueonly,separator=%x20)", ref)
	if err != nil {
		p.fail("%v", err)
	}
	for line := range strings.Lines(out) {
		f := strings.Split(strings.TrimSpace(line), "\x00")
		for commit := range strings.FieldsSeq(f[0]) {
			all = append(all, taken{commit, "quarantine"})
		}
		for commit := range strings.FieldsSeq(f[1]) {
			all = slices.DeleteFunc(all, func(t taken) bool { return t == taken{commit, "quarantine"} })
		}
		for commit := range strings.FieldsSeq(f[2]) {
			all = append(all, taken{commit, "revert"})
		}
	}
	return all
}

// added returns the lines that a commit brought to the line it is on.
func (p *party) added(commit string) (lines []string) {
	parent, err := p.repo.commit(commit + "^1")
	if err != nil {
		p.fail("%v", err)
		return nil
	}
	before := p.read(parent)
	for file, now := range p.read(commit) {
		for _, line := range now {
			if !slices.Contains(before[file], line) {
				lines = append(lines, line)
			}
		}
	}
	return lines
}

// explained says whether trib says that it took some work out.
func (c *client) explained(w *work) bool {
	return slices.ContainsFunc(c.takenOut("origin/main"), func(t taken) bool {
		return slices.ContainsFunc(c.added(t.commit), w.wrote)
	})
}
