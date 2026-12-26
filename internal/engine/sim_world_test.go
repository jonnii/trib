package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

// simOptions says what happens in a simulation. Zero values are a quiet one.
type simOptions struct {
	seed                 uint64
	crashEventKind       EventKind
	clients, works       int  // how many clients there are, and how much each of them does
	groups               int  // batches of work tried at once
	ahead                bool // the next batch is tried on top of the one that runs
	risk                 bool // a hook says how risky work is
	quarantines, reverts bool // what the watcher does about a broken main
	declared             bool // checks say which files they need
	quick                bool // one of those takes much less time than the other
	later                bool // there is a second, slower stage
	flaky, net           int  // percentage of checks, and of fetches and pushes, that fail for no reason
	bugs                 int  // percentage of the work that has one
	crashes              int  // how often the watcher stops halfway
	handovers            int  // how often a new watcher starts before the old one has ended
	pushes               int  // how often someone pushes to main without asking
	stacks, amends       bool
	vanish               bool  // some clients never come back
	outages              int   // how often checks fail on everything for a while
	cleanup              bool  // branches go a minute after they landed, and not an hour
	workerFaults         bool  // inject adapter and worker execution errors
	odd                  bool  // for the first 20 minutes, no machine of trib can check some of the work
	mixed                bool  // half of the clients have machines on which some bugs don't show
	untold               bool  // checks notice an outage most of the time, and say that they can't tell
	workers              Scale // fixed if Min == Max, local checks if Max == 0
	pauses               int   // how often somebody pauses the queue for a while
	mutes                int   // how often somebody mutes the test that fails at random
	production           bool  // there is one, and somebody who promotes
	staged               bool  // it has a staging in front of it, which gets all of main
	fixes                int   // how many hotfixes there are
	backs                int   // how often production goes back to what it ran before
	rules                bool  // its hotfixes wait only for the first stage, and need an answer
}

// world is one simulation. It runs inside a synctest bubble, whose clock only moves
// when everybody in it is waiting for something. So hours in there take seconds, and
// the same seed leads to the same events.
type world struct {
	simOptions
	t        *testing.T
	ctx      context.Context
	dir      string
	start    time.Time
	gitCosts costTable
	judge    *party
	minutes  *atomic.Int64 // the clock has moved on by this much
	cut      bool          // it was given up, because the real time for it was over

	originRefs simRefWriter

	mu            sync.Mutex
	histories     map[string]string
	historyBytes  int
	log           []string
	wrong         []string
	seen          map[string]int // how often things happened, to know what a run covered
	nth           map[string]int
	codes         map[string]code
	moves         []move
	publications  [][]pushed
	extra         []*work              // what nobody looks after yet, as after a push right before the watcher's
	watcher       string               // the clone of the newest watcher
	spoke         map[string]int       // the newest watcher that wrote each report, by ref
	workplace     *workplace           // where the watcher waits for workers now, if it does
	machines      []context.CancelFunc // requested workers, including any restarting
	nextMachine   int
	workerJobs    sync.WaitGroup
	busy          atomic.Int32
	racing        int
	sorting       bool // a quarantine is open
	stopped       bool // the line is
	outage        []outage
	pausedAt      []span             // when nothing may land
	returned      map[string]Verdict // work that was handed back
	out           map[string]stays   // commits that stay in quarantine
	stepped       map[string]string  // how the step of each promotion ended, and that of each commit
	staging, live *site              // the environments, if there are any
}

// stays is why a commit stays in quarantine, and what main was when trib decided that.
type stays struct{ why, main string }

// move is a push that changed a ref that everybody shares.
type move struct {
	by, kind, ref, commit string
	at                    time.Time
}

// outage is a time during which the environment makes checks fail.
type outage struct{ from, to time.Duration }

func (w *world) down() bool { return w.downAt(time.Now()) }

func (w *world) downAt(when time.Time) bool {
	now := when.Sub(w.start)
	return slices.ContainsFunc(w.outage, func(o outage) bool { return o.from <= now && now < o.to })
}

// ended says whether an outage did so not long before.
func (w *world) ended(before time.Time) bool {
	at := before.Sub(w.start)
	return slices.ContainsFunc(w.outage, func(o outage) bool { return o.to <= at && at < o.to+10*time.Minute })
}

// hasPassed says whether any commit had passed the first stage by then. Until one has, trib
// has no files to go back to, so it can't quarantine what breaks main.
func (w *world) hasPassed(by time.Time) bool {
	return slices.ContainsFunc(w.moves, func(m move) bool { return m.ref == "refs/tags/confidence/fast" && m.at.Before(by) })
}

// party is somebody with a clone. All of its git commands go through run.
type party struct {
	*world
	name string
	repo Repo
	refs *simRefWriter // clients and watchers keep one per clone
	// The rest is for the watcher. It dies at a push of the kind in dieAt.
	dead       atomic.Bool
	die        func()
	dieAt      string
	crashEvent EventKind
	before     bool        // the push doesn't get out any more
	number     int         // later watchers have higher ones
	connected  func() bool // for workers, whether they can reach the watcher
}

// parties are all of those that are alive now, by the directory of their clone.
var parties sync.Map

var (
	errNet  = errors.New("the network is down")
	errDead = errors.New("this process is dead")
)

// simulated lets parties run their git commands, and leaves other ones as they are.
func simulated(others func(*exec.Cmd) error) func(*exec.Cmd) error {
	return func(cmd *exec.Cmd) error {
		if p, ok := parties.Load(cmd.Dir); ok {
			return p.(*party).run(cmd)
		}
		return others(cmd)
	}
}

// run runs a git command, unless something gets in the way.
func (p *party) run(cmd *exec.Cmd) error {
	if p.dead.Load() {
		return errDead
	}
	onTime(cmd)
	if at := slices.Index(cmd.Args, "http://watcher"+GitPath); at > 0 {
		if !p.connected() {
			return errNet
		}
		p.mu.Lock()
		cmd.Args[at] = p.watcher
		p.mu.Unlock()
	}
	push := cmd.Args[1] == "push"
	if !push && cmd.Args[1] != "fetch" {
		return p.start(cmd)
	}
	p.count("fetches and pushes")
	var commit, ref string
	var refs []pushed
	if push {
		for _, spec := range cmd.Args[slices.Index(cmd.Args, remoteName)+1:] {
			commit, ref, _ := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
			refs = append(refs, pushed{commit, ref})
		}
		commit, ref = refs[0].commit, refs[0].ref // the others only go along
		if strings.HasPrefix(ref, protocol.Events) && len(refs) > 1 {
			commit, ref = refs[1].commit, refs[1].ref // it is about how this changed
		}
	}
	fault := pick(p.seed, p.name, ref, time.Now().UnixNano()) % 1000
	faulty := p.net * 10
	if push {
		faulty *= 3 // there are fewer of them, and more that can go wrong
	}
	if p != p.judge && fault < uint64(faulty) {
		p.count("network faults")
		if push && fault%2 == 0 && p.start(cmd) == nil { // it got there, but nobody heard
			p.arrived(p.kind(ref, commit), refs)
		}
		return errNet
	}
	if !push {
		return p.start(cmd)
	}
	kind := p.kind(ref, commit)
	if kind == "main" && p.name == "watcher" && p.racing > 0 && fault%4 == 0 {
		p.race()
	}
	p.mu.Lock()
	before := p.before
	dies := p.dieAt != "" && (kind == p.dieAt || p.dieAt == "main" && strings.HasPrefix(ref, "refs/heads/"))
	p.mu.Unlock()
	if dies && before {
		p.kill(kind + ", before its push")
		return errDead
	}
	err := p.start(cmd)
	if err == nil {
		p.arrived(kind, refs)
		p.checkDeleted(cmd.Args)
	}
	if err == nil && p.crashEvent != "" && p.published(refs, p.crashEvent) {
		p.kill(string(p.crashEvent) + ", after publishing")
		return errDead
	}
	if dies {
		p.kill(kind + ", after its push")
		return errDead
	}
	return err
}

// checkDeleted makes sure that main has all that was on the branches that a push deleted.
func (p *party) checkDeleted(args []string) {
	for _, arg := range args {
		ref, deleted := strings.CutPrefix(arg, ":refs/heads/")
		if !deleted || strings.HasPrefix(ref, protocol.RequestBranches) || isHotfixBranch(ref) {
			continue
		}
		p.count("landed branches deleted")
		lease := "--force-with-lease=refs/heads/" + ref + ":"
		i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, lease) })
		if i < 0 {
			p.fail("%s was deleted whatever was on it", ref)
			continue
		}
		cmd := exec.Command("git", "merge-base", "--is-ancestor", strings.TrimPrefix(args[i], lease), "main")
		cmd.Dir = filepath.Join(p.dir, "remote.git")
		if err := cmd.Run(); err != nil {
			p.fail("%s was deleted, and main doesn't have all of it: %v", ref, err)
		}
	}
}

// published inspects the successful push before its caller gets an answer.
func (p *party) published(refs []pushed, kind EventKind) bool {
	for _, r := range refs {
		if r.ref != protocol.Events+"main" {
			continue
		}
		data, err := p.repo.git("cat-file", "blob", r.commit+":"+reportFile)
		if err != nil {
			p.fail("reading pushed events: %v", err)
			return false
		}
		events, err := parseEvents([]string{data})
		if err != nil {
			p.fail("decoding pushed events: %v", err)
			return false
		}
		return slices.ContainsFunc(events, func(e Event) bool { return e.Kind == kind })
	}
	return false
}

// pushed is what one ref gets in a push.
type pushed struct{ commit, ref string }

func (p *party) arrived(kind string, refs []pushed) {
	// Preserve the atomic boundary even when the acknowledgement was lost.
	p.mu.Lock()
	p.publications = append(p.publications, refs)
	late := ""
	for _, r := range refs {
		if p.name != "watcher" || !r.isReport() {
			continue
		}
		if p.number < p.spoke[r.ref] {
			late = r.ref
		}
		p.spoke[r.ref] = max(p.spoke[r.ref], p.number)
	}
	p.mu.Unlock()
	if late != "" {
		p.fail("an older watcher wrote over %s", late)
	}
	for _, r := range refs {
		if strings.HasPrefix(r.ref, protocol.Queue) {
			p.moved("queue", r.ref, r.commit)
			p.look(r.ref, r.commit)
		} else if r.ref == "refs/heads/main" {
			p.moved(kind, r.ref, r.commit)
		} else {
			// Reports and events travel with a quarantine but have their own
			// history. Only the main update removes work from the branch.
			p.moved(r.ref, r.ref, r.commit)
		}
	}
}

// start runs git, if it takes git to do that.
func (p *party) start(cmd *exec.Cmd) error {
	// Plan a mirror just once. The generic fixture would read both
	// repositories before finding it needs a prune or a new commit.
	if cmd.Args[1] == "fetch" && simulationMirror(cmd.Args[1:]) {
		if p.fetchMirrors(cmd.Args[1:]) {
			return nil
		}
		return p.invoke(cmd)
	}
	return fixtureTransport(func(cmd *exec.Cmd) error {
		if cmd.Args[1] == "push" && p.pushTransaction(cmd.Args[2:]) {
			return nil
		}
		if p.refs != nil && cmd.Args[1] == "update-ref" {
			if slices.Equal(cmd.Args[2:], []string{"--stdin"}) {
				data, err := io.ReadAll(cmd.Stdin)
				if err != nil {
					return err
				}
				return p.refs.update(p, cmd.Dir, cmd.Env, string(data))
			}
			if len(cmd.Args) == 4 && isReport(cmd.Args[2]) && isID(cmd.Args[3]) {
				return p.refs.update(p, cmd.Dir, cmd.Env, "update "+cmd.Args[2]+" "+cmd.Args[3]+"\n")
			}
		}
		if cmd.Args[1] == "log" {
			return p.history(cmd)
		}
		return p.invoke(cmd)
	})(cmd)
}

func (p *party) invoke(cmd *exec.Cmd) error {
	p.count("git commands")
	return testGit(cmd)
}

// onTime tells git what time it is, because it can't know this clock.
func onTime(cmd *exec.Cmd) {
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	now := fmt.Sprintf("@%d +0000", time.Now().Unix())
	cmd.Env = append(cmd.Env, "GIT_COMMITTER_DATE="+now, "GIT_AUTHOR_DATE="+now)
}

// kind says what a push is for.
func (p *party) kind(ref, commit string) string {
	switch {
	case ref == "refs/heads/main" && p.name == "watcher":
		message := p.message(commit)
		switch {
		case strings.Contains(message, "\n"+quarantineTrailer+": "):
			p.count("quarantines")
			return "quarantine"
		case strings.Contains(message, "\n"+backTrailer+": "):
			p.count("put back")
			return "put back"
		case strings.Contains(message, "\n"+revertTrailer+": "):
			p.count("reverts")
			return "revert"
		}
		return "main"
	case strings.HasPrefix(ref, "refs/tags/"):
		return "tag"
	case ref == protocol.Queue+"main":
		return "queue"
	}
	return ref
}

func (p *party) message(commit string) string {
	cmd := exec.Command("git", "log", "-1", "--format=%B", commit)
	cmd.Dir = p.repo.Dir
	out, err := cmd.Output()
	if err != nil {
		p.fail("reading the message of %s: %v", commit, err)
	}
	return string(out)
}

func (p *party) kill(when string) {
	if p.dead.Swap(true) {
		return
	}
	p.count("crashes at " + strings.Split(when, ",")[0])
	p.say(p.name, "dies at "+when)
	p.die()
}

func (p *party) moved(kind, ref, commit string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.moves = append(p.moves, move{p.name, kind, ref, commit, time.Now()})
	if ref == "refs/heads/main" && p.staging != nil {
		p.staging.deploy(commit, 20*time.Second+time.Duration(pick(p.seed, "staging", commit)%uint64(2*time.Minute)))
	}
	if kind == "quarantine" {
		if p.sorting {
			p.seen["quarantines while one was open"]++
		}
		p.sorting = true
	}
}

// look takes in what the watcher says.
func (p *party) look(ref, commit string) {
	cmd := exec.Command("git", "cat-file", "blob", commit+":"+reportFile)
	cmd.Dir = p.repo.Dir
	out, err := cmd.Output()
	var rep QueueReport
	if err == nil {
		err = json.Unmarshal(out, &rep)
	}
	if err != nil {
		p.fail("reading the queue: %v", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, v := range rep.Returned {
		p.returned[string(v.Request)] = v
	}
	if ref != protocol.Queue+"main" {
		return // the rest is about main
	}
	if stopped := rep.Stopped != nil; stopped != p.stopped {
		if p.stopped = stopped; stopped {
			p.seen["stops"]++
		}
	}
	if rep.Quarantine == nil || rep.Quarantine.open() || !p.sorting {
		return
	}
	main := ""
	for _, m := range p.moves {
		if m.ref == "refs/heads/main" {
			main = m.commit
		}
	}
	culprits := 0
	for _, o := range rep.Quarantine.Out {
		p.out[o.Commit] = stays{o.Why, main}
		if strings.HasPrefix(o.Why, "broke ") {
			culprits++
		}
	}
	p.sorting = false
	if culprits > 1 {
		p.seen["quarantines with several culprits"]++
	}
}

func (w *world) say(who, what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for line := range strings.Lines(what) {
		if who == "watcher" && strings.Contains(line, " fails from ") {
			w.seen["culprits found with a quick check"]++
		}
		w.log = append(w.log, fmt.Sprintf("%9s %-10s %s", time.Since(w.start).Round(time.Second/10), who, strings.TrimRight(line, "\n")))
		if *simSeed != 0 {
			fmt.Println(w.log[len(w.log)-1])
		}
	}
}

// voice is where a trib prints.
type voice struct {
	*world
	who string
	all bytes.Buffer
}

func (v *voice) Write(p []byte) (int, error) {
	v.all.Write(p)
	v.say(v.who, string(p))
	return len(p), nil
}

// fail notes that trib got something wrong.
func (w *world) fail(format string, args ...any) {
	what := fmt.Sprintf(format, args...)
	w.say("WRONG", what)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.wrong = append(w.wrong, what)
}

func (w *world) count(what string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seen[what]++
}

// chance is true for a percentage of the things that are asked about.
func (w *world) chance(percentage int, about ...any) bool {
	return pick(append([]any{w.seed, " "}, about...)...)%100 < uint64(percentage)
}

// sleep waits, and reports whether the simulation still goes on after that. No two
// parties wake up in the same instant, so that their order doesn't depend on luck.
func (w *world) sleep(d time.Duration, who string) bool {
	return w.sleepContext(w.ctx, d, who)
}

func (w *world) sleepContext(ctx context.Context, d time.Duration, who string) bool {
	d += time.Duration(pick(w.seed, who, time.Now().UnixNano()) % uint64(time.Second))
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// join gives somebody a clone.
func (w *world) join(name string) *party {
	p := &party{world: w, name: name, repo: Repo{Dir: filepath.Join(w.dir, name)}}
	// A concurrent push can remove its temporary object directory while a
	// local clone copies it. Fetch from advertised refs as a remote client would.
	w.setUp(w.dir, "clone", "--no-local", "--quiet", "remote.git", name)
	parties.Store(p.repo.Dir, p)
	return p
}

// setUp runs git without anything getting in the way.
func (w *world) setUp(dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	onTime(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		w.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// read returns the code in a commit.
func (p *party) read(commit string) code {
	p.mu.Lock()
	c := p.codes[commit]
	p.mu.Unlock()
	if c != nil {
		return c
	}
	cmd := exec.Command("git", "archive", "--format=tar", commit)
	cmd.Dir = p.repo.Dir
	out, err := cmd.Output()
	if err != nil {
		p.fail("reading %s: %v", commit, err)
		return code{}
	}
	c = code{}
	for in := tar.NewReader(bytes.NewReader(out)); ; {
		h, err := in.Next()
		if err != nil {
			break
		}
		if h.Typeflag == tar.TypeReg && h.Name != cfg.File {
			data, _ := io.ReadAll(in)
			c[h.Name] = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		}
	}
	if len(commit) == 40 { // and not the name of something that moves
		p.mu.Lock()
		p.codes[commit] = c
		p.mu.Unlock()
	}
	return c
}

const simPlatform, simOther = Platform("sim/one"), Platform("sim/other")

// on is the kind of machine that somebody has.
func (p *party) on() Platform {
	if p.mixed && slices.Contains([]string{"client0", "client2", "client4", "client6"}, p.name) {
		return simOther
	}
	return simPlatform
}

// platforms has what trib watch goes by. Nobody else decides anything.
func (b simBackend) platforms(StageName) []Platform {
	if b.name != "watcher" {
		return nil
	}
	return []Platform{b.on()}
}

// simBackend answers for checks without running anything. Time is all they take.
type simBackend struct {
	*party
	slow func() int // how many times longer it takes, or nil
}

func (b simBackend) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	if job.Step {
		return b.step(ctx, job, out)
	}
	if b.odd && b.name != "judge" && !strings.HasPrefix(b.name, "client") && time.Since(b.world.start) < 20*time.Minute && b.read(job.Commit).odd(b.seed) {
		b.count("checks without an answer")
		if b.untold {
			return res, &Untold{Checks: []string{string(job.Check)}, Said: "a file of it can't be written here"}
		}
		return res, errors.New("a file of it can't be written here")
	}
	res.on = b.on()
	files := b.read(job.Commit)
	if res.on == simOther {
		files = files.without("localbug ")
	}
	for try := 0; ; try++ {
		b.mu.Lock()
		key := string(job.Check) + " " + job.Commit
		if b.workerFaults && b.connected != nil && try == 0 {
			b.nth["worker run"]++
			if pick(b.seed, "worker run", b.nth["worker run"])%10 == 0 {
				b.seen["worker execution errors"]++
				b.mu.Unlock()
				return res, errors.New("worker ran out of disk space")
			}
		}
		b.nth[key]++
		n := b.nth[key]
		b.mu.Unlock()
		took := 5*time.Second + time.Duration(pick(b.seed, key, n)%uint64(40*time.Second))
		if b.quick && job.Check == "a" {
			took /= 8
		}
		if b.slow != nil {
			took *= time.Duration(b.slow())
		}
		select {
		case <-ctx.Done():
			return res, ctx.Err()
		case <-time.After(took):
		}
		b.count("check runs")
		if job.Check == "deep" && b.steps() && !simPackage.MatchString(job.Command) {
			b.fail("a check doesn't get the package that it needs: %s", job.Command)
		}
		res.Run += took
		why := files.fails(string(job.Check))
		real, shaky := why != "", false
		if why == "" && b.down() {
			if b.untold && pick(b.seed, "untold", key, n)%4 > 0 {
				b.count("checks that couldn't tell")
				return res, &Untold{Checks: []string{string(job.Check)}, Said: "the service it needs is down"}
			}
			b.count("failures in an outage")
			real, why = true, "the service it needs is down"
		}
		if why == "" && b.chance(b.flaky, "flaky", key, n) {
			b.count("flaky failures")
			why, shaky = "failed for no reason", true
			if job.Limit > took && n%2 == 0 {
				// It hangs until somebody stops it.
				b.count("checks that hung")
				select {
				case <-ctx.Done():
					return res, ctx.Err()
				case <-time.After(job.Limit - took):
				}
				res.Run += job.Limit - took
				res.Late = job.Limit
				fmt.Fprintln(out, why)
				return res, nil
			}
		}
		if job.Tests != "" {
			res.Tests = b.tests(real, shaky, key, n)
		}
		if res.Passed = why == ""; res.Passed {
			res.Twice = false
			return res, nil
		}
		fmt.Fprintln(out, why)
		if !job.Keep || job.Once || try > 0 || job.tolerates(res) {
			res.Twice = try > 0
			return res, nil
		}
		res.Before = res.Tests
	}
}

// tests is the report of a run. What really breaks sometimes takes the run down while the test
// that fails at random does, and then the report has only that one.
func (b simBackend) tests(real, shaky bool, about ...any) *Tests {
	state := func(failed bool) TestState {
		if failed {
			return TestFailed
		}
		return TestPassed
	}
	if real && b.chance(50, append([]any{"cut off"}, about...)...) {
		b.count("reports that were cut off")
		return &Tests{Results: []TestResult{{Name: "shaky", State: TestFailed}}}
	}
	return &Tests{Results: []TestResult{{Name: "works", State: state(real)}, {Name: "shaky", State: state(shaky)}}}
}

func (w *world) config() string {
	checks, names := "  all: sim all\n", "all"
	if w.declared {
		checks, names = "", "a, b"
		for _, part := range []string{"a", "b"} {
			checks += fmt.Sprintf("  %s: {run: sim %s, files: [src/common, src/%s]}\n", part, part, part)
		}
	}
	if w.mutes > 0 {
		checks = strings.Replace(checks, "all: sim all", "all: {run: sim all}", 1)
		checks = strings.ReplaceAll(checks, "{run: ", "{tests: junit.xml, run: ")
	}
	stages := "  - {name: fast, checks: [" + names + "]}\n"
	if w.later {
		if w.steps() {
			checks += "  deep: {run: sim deep, needs: [package]}\n"
		} else {
			checks += "  deep: sim deep\n"
		}
		stages += "  - {name: slow, checks: [deep]}\n"
	}
	if w.production {
		checks += "  smoke: sim smoke\n"
		rules := ""
		if w.rules {
			rules = ", hotfix: {checks: [fast], attest: [\"What is broken?\"]}"
		}
		deploy := "sim"
		if w.steps() {
			deploy = "[before, sim]"
		}
		address := w.live.url
		if w.asksStep() {
			address = "whats-live"
		}
		if w.staged {
			stages += "  - {name: staging, checks: [smoke], environment: \"" + w.staging.url + "\"}\n"
		}
		stages += "  - {name: production, checks: [smoke], environment: \"" + address + "\", deploy: " + deploy + rules + "}\n"
	}
	if w.steps() {
		stages += "steps: {package: {run: sim package, gives: [id]}, before: {run: sim step, needs: [package]}"
		if w.asksStep() {
			stages += ", whats-live: {run: sim live, gives: [package_id]}"
		}
		stages += "}\n"
	}
	if w.risk {
		stages += "hooks: {risk: sim}\n"
	}
	// The watcher is older than whoever wrote this.
	more := ""
	if w.cleanup {
		more = "cleanup: 1m\n"
	}
	return "checks:\n" + checks + "stages:\n" + stages + "optional: [someday]\nsomeday: true\n" + more
}

func (w *world) stages() map[string][]string {
	stages := map[string][]string{"fast": {"all"}}
	if w.later {
		stages["slow"] = []string{"all", "deep"}
	}
	if w.production {
		stages["production"] = []string{"smoke"} // what else it needs depends on whether it is a hotfix
		if w.staged {
			stages["staging"] = []string{"all"}
		}
	}
	return stages
}

// write makes the files in a directory those of the code.
func (c code) write(dir string) error {
	now, err := readCode(dir)
	if err != nil {
		return err
	}
	for file := range now {
		if c[file] == nil {
			if err := os.Remove(filepath.Join(dir, file)); err != nil {
				return err
			}
		}
	}
	for file, lines := range c {
		if slices.Equal(now[file], lines) {
			continue
		}
		at := filepath.Join(dir, file)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(at, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// readCode reads the code in a directory.
func readCode(dir string) (code, error) {
	c := code{}
	for _, top := range []string{"src", "docs"} {
		err := filepath.WalkDir(filepath.Join(dir, top), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				if errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			data, err := os.ReadFile(path)
			name, _ := filepath.Rel(dir, path)
			c[name] = strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return c, nil
}

// The run ID goes into the landing commit, whose ID determines later
// check durations and failures. Keep each watcher's queues independent.
func (p *party) nextRunID(branch string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := fmt.Sprintf("run %d %s", p.number, branch)
	p.nth[key]++
	return fmt.Sprintf("%012x", pick(p.seed, key, " ", p.nth[key])&0xffffffffffff)
}

func TestSimulationRunIDs(t *testing.T) {
	replay := func(extra bool) []string {
		w := &world{simOptions: simulation(2), nth: map[string]int{}}
		var ids []string
		for n := range 2 {
			p := &party{world: w, number: n}
			watcher := &Trib{nextRunID: p.nextRunID}
			main := lander{Trib: watcher, branch: "main"}
			fix := lander{Trib: watcher.watchTask(nil), branch: hotfixBranch("production")}
			ids = append(ids, main.newRun("", "base").ID)
			if extra {
				main.newRun("", "base")
			}
			ids = append(ids, fix.newRun("", "base").ID, fix.newRun("", "base").ID)
		}
		return ids
	}
	ids := replay(false)
	if again := replay(true); !slices.Equal(ids, again) {
		t.Fatalf("unrelated runs changed the replay: %v vs %v", ids, again)
	}
	slices.Sort(ids)
	if len(slices.Compact(ids)) != len(ids) {
		t.Fatalf("duplicate run IDs: %v", ids)
	}
}

// watch keeps a watcher running until the simulation is over. It stops now and then,
// sometimes in the worst moment, and comes back a while later.
func (w *world) watch() {
	kinds := []string{"", "main", "tag", "queue", "quarantine", "put back", "revert", "after quarantine"}
	if w.fixes > 0 {
		kinds = append(kinds, "refs/heads/"+hotfixBranch("production"), protocol.Queue+hotfixBranch("production"), protocol.Hotfixes+"production", protocol.Done+"production")
	}
	var p *party
	var older sync.WaitGroup // that still have to end
	defer older.Wait()
	replaced := false
	for n := 0; w.ctx.Err() == nil; n++ {
		if p == nil || replaced || w.chance(50, "new clone", n) { // as after a deploy
			if p != nil && !replaced {
				os.RemoveAll(p.repo.Dir)
			}
			p = w.join(fmt.Sprint("watcher", n))
			p.name = "watcher"
		} else {
			p = &party{world: w, name: "watcher", repo: p.repo}
			parties.Store(p.repo.Dir, p)
		}
		p.refs = new(simRefWriter)
		p.number, replaced = n, false
		w.mu.Lock()
		w.watcher = p.repo.Dir
		w.mu.Unlock()
		ctx, cancel := context.WithCancel(w.ctx)
		p.die = cancel
		t := newTrib(p.repo, simBackend{party: p}, &voice{world: w, who: "watcher"})
		t.nextRunID = p.nextRunID
		if w.chance(50, "drain", n) {
			t.drain = 20 * time.Second // as in production
		}
		closed := func() {}
		if w.workers.Max > 0 {
			closed = w.employ(t)
			p.die = func() { cancel(); closed() }
		}
		if n == 0 && w.crashEventKind != "" {
			p.crashEvent = w.crashEventKind
		} else if n < w.crashes {
			after := 30*time.Second + time.Duration(pick(w.seed, "crash", n)%uint64(10*time.Minute))
			p := p // A delayed crash belongs to this watcher, even after a restart.
			kind, before := kinds[pick(w.seed, "kind", n)%uint64(len(kinds))], w.chance(50, "before", n)
			go func() {
				select {
				case <-ctx.Done():
					return
				case <-time.After(after):
				}
				switch {
				case kind == "" && before:
					w.count("clean stops")
					w.say(p.name, "is stopped")
					cancel()
				case kind == "":
					p.kill("nothing special")
				case kind == "after quarantine":
					p.awaitQuarantine(ctx)
					if w.sleep(time.Duration(pick(w.seed, "into", n)%uint64(90*time.Second)), "killer") && ctx.Err() == nil {
						p.kill("sorting a quarantine")
					}
				default:
					p.mu.Lock()
					p.before, p.dieAt = before, kind
					p.mu.Unlock()
				}
			}()
		}
		t.together, t.ahead = w.groups, w.ahead
		// Small ceilings exercise splitting, promotion and cancellation even on short queues.
		t.batchSize = []int{0, 2, 4, -1}[pick(w.seed, "batch ceiling")%4]
		t.aheadMin = []int{1, 2, DefaultAheadMin}[pick(w.seed, "ahead floor")%3]
		t.quarantines, t.reverts, t.schedule.interval = w.quarantines, w.reverts, 20*time.Minute
		w.say("watcher", "starts")
		w.mu.Lock()
		if w.sorting {
			w.seen["restarts while a quarantine was open"]++
		}
		w.mu.Unlock()
		if n < w.handovers {
			t.drain = 20 * time.Second // as in production
		}
		ended := make(chan struct{})
		refs := p.refs
		older.Go(func() {
			defer close(ended)
			defer refs.close()
			if err := t.Watch(ctx, "main", "", 15*time.Second, true); err != nil {
				w.fail("trib watch stopped by itself: %v", err)
			}
			cancel()
			closed()
		})
		var next <-chan time.Time
		if n < w.handovers {
			next = time.After(time.Minute + time.Duration(pick(w.seed, "handover", n)%uint64(8*time.Minute)))
		}
		select {
		case <-ended:
		case <-next:
			// As when a deploy replaces it: the new one starts, and the old one hears of it later.
			w.count("watchers replaced by a new one beside them")
			w.say("watcher", "gets a successor")
			after, stop := time.Duration(pick(w.seed, "beside", n)%uint64(40*time.Second)), cancel
			older.Go(func() {
				select {
				case <-ctx.Done():
				case <-time.After(after):
					w.say("watcher", "is told to stop, as there is a newer one")
					stop()
				}
			})
			replaced = true
			continue
		}
		if !w.sleep(time.Duration(pick(w.seed, "down", n)%uint64(3*time.Minute)), "watcher") {
			return
		}
	}
}

// awaitQuarantine waits for the watcher to set something aside.
func (p *party) awaitQuarantine(ctx context.Context) {
	p.mu.Lock()
	from := len(p.moves)
	p.mu.Unlock()
	for ctx.Err() == nil {
		p.mu.Lock()
		open := slices.ContainsFunc(p.moves[from:], func(m move) bool { return m.kind == "quarantine" })
		p.mu.Unlock()
		if open {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// queue returns what the watcher last said about the work waiting to land.
func (p *party) queue() (rep QueueReport) {
	if err := p.repo.readReport(protocol.Queue+"main", &rep); err != nil {
		p.fail("reading the queue: %v", err)
	}
	return rep
}

func TestQuarantineOnlyMovesMainOutOfLine(t *testing.T) {
	p := party{world: &world{seen: map[string]int{}, spoke: map[string]int{}}, name: "watcher"}
	p.arrived("quarantine", []pushed{{"rollback", "refs/heads/main"}, {"event", protocol.Events + "main"}, {"report", protocol.Live + "fast"}})
	var quarantined []string
	for _, m := range p.moves {
		if m.kind == "quarantine" {
			quarantined = append(quarantined, m.commit)
		}
	}
	if len(p.moves) != 3 || !slices.Equal(quarantined, []string{"rollback"}) || p.seen["quarantines while one was open"] != 0 {
		t.Fatalf("wrong quarantine history: %+v", p.moves)
	}
}

func TestHandingBackForABrokenMainIsOnlyFairBeforeItEverPassed(t *testing.T) {
	passed := time.Now()
	for _, tc := range []struct {
		name  string
		moves []move
		fair  bool
	}{
		{"nothing passed", nil, true},
		{"it passed afterwards", []move{{ref: "refs/tags/confidence/fast", at: passed.Add(2 * time.Minute)}}, true},
		{"only main moved", []move{{ref: "refs/heads/main", at: passed}}, true},
		{"it passed before", []move{{ref: "refs/tags/confidence/fast", at: passed}}, false},
	} {
		w := &world{quarantines: true, seen: map[string]int{}, moves: tc.moves, start: passed}
		w.judge = &party{world: w}
		w.rightly(Verdict{Request: "a7b17df4", Time: passed.Add(time.Minute), Why: "a failed once merged with main at 31eef342, where a fails without this work too"})
		if fair := len(w.wrong) == 0; fair != tc.fair {
			t.Errorf("%s: fair = %v, want %v", tc.name, fair, tc.fair)
		}
	}
}
