package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jonnii/trib/adapter"
)

// site is an environment. It runs one commit, and after a while the one that was
// deployed last.
type site struct {
	*world
	name, url string

	mu      sync.Mutex
	coming  []deployment // oldest first, and the first of them runs now
	history []deployment // all there were
}

// deployment is a commit that a site runs from some time on, instead of another one.
type deployment struct {
	commit, from string
	at           time.Time
}

// sites are all there are now, by the host in their address.
var sites sync.Map

func (w *world) site(name string) *site {
	host := fmt.Sprintf("%s-%d.sim", name, w.seed) // part of the first commit, so it has to be the same each time
	s := &site{world: w, name: name, url: "https://" + host + "/version"}
	sites.Store(host, s)
	return s
}

func (s *site) close() { sites.Delete(strings.Split(s.url, "/")[2]) }

func (s *site) deploy(commit string, takes time.Duration) {
	from := s.running()
	s.mu.Lock()
	defer s.mu.Unlock()
	d := deployment{commit, from, time.Now().Add(takes)}
	// One that comes later replaces those that aren't there yet.
	s.coming = append(slices.DeleteFunc(s.coming, func(o deployment) bool { return time.Now().Before(o.at) && !d.at.After(o.at) }), d)
	s.history = append(s.history, d)
}

func (s *site) running() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.coming) > 1 && !time.Now().Before(s.coming[1].at) {
		s.coming = s.coming[1:]
	}
	if len(s.coming) == 0 {
		return ""
	}
	return s.coming[0].commit
}

// simulatedSites answers for sites, and sends everything else on its way.
type simulatedSites struct{ http.RoundTripper }

func (t simulatedSites) RoundTrip(req *http.Request) (*http.Response, error) {
	found, ok := sites.Load(req.URL.Host)
	if !ok {
		return t.RoundTripper.RoundTrip(req)
	}
	s := found.(*site)
	if s.chance(s.net, "asking", s.name, time.Now().UnixNano()) {
		s.count("sites that didn't answer")
		return nil, errNet
	}
	return &http.Response{StatusCode: http.StatusOK, Request: req, Body: io.NopCloser(strings.NewReader(s.running() + "\n"))}, nil
}

// simulatedPrograms lets the watcher of a simulation deploy to its production, and leaves
// other programs as they are.
func simulatedPrograms(others func(*exec.Cmd) error) func(*exec.Cmd) error {
	return func(cmd *exec.Cmd) error {
		found, ok := parties.Load(cmd.Dir)
		if !ok {
			return others(cmd)
		}
		p := found.(*party)
		if p.dead.Load() {
			return errDead
		}
		if cmd.Args[0] == "trib-hook-sim" {
			return p.risk(cmd)
		}
		if cmd.Args[0] != "trib-deploy-sim" {
			return fmt.Errorf("nobody has %s here", cmd.Args[0])
		}
		var asked adapter.DeployRequest // the other request has less
		if err := json.NewDecoder(cmd.Stdin).Decode(&asked); err != nil {
			return err
		}
		answer, err := p.live.answer(asked)
		if err != nil {
			return err
		}
		return json.NewEncoder(cmd.Stdout).Encode(answer)
	}
}

// risk answers for the hook that says how risky work is: late, not at all, or only about
// some of it.
func (p *party) risk(cmd *exec.Cmd) error {
	var asked adapter.RiskRequest
	if err := json.NewDecoder(cmd.Stdin).Decode(&asked); err != nil {
		return err
	}
	now := time.Now().UnixNano()
	// A simulation can run out of budget with a risk request in flight.
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case <-time.After(time.Duration(pick(p.seed, "risk takes", now) % uint64(2*riskGrace))):
	}
	if p.dead.Load() {
		return errDead
	}
	if p.chance(20, "no risk", now) {
		p.count("risk hook failed")
		return errors.New("it can't tell")
	}
	answer := adapter.RiskAnswer{Work: []adapter.Risk{}}
	for _, w := range asked.Work {
		if p.chance(80, "risk of", w.Commit) {
			alone := p.chance(30, "alone", w.Commit)
			if alone {
				p.count("risky work")
			}
			answer.Work = append(answer.Work, adapter.Risk{Commit: w.Commit, Level: "some", Alone: alone})
		}
	}
	return json.NewEncoder(cmd.Stdout).Encode(answer)
}

func (s *site) answer(asked adapter.DeployRequest) (any, error) {
	now := s.running()
	if asked.Ask == "running" {
		return adapter.RunningAnswer{Services: []adapter.Service{{Name: "site", Commit: now}}}, nil
	}
	if s.chance(3*s.net, "deploying", time.Now().UnixNano()) {
		s.count("deployments that didn't answer")
		return nil, errNet
	}
	s.mu.Lock()
	last := s.coming[len(s.coming)-1]
	s.mu.Unlock()
	if last.commit != asked.Commit {
		if s.chance(5, "deployment", asked.Commit, asked.Since.UnixNano()) {
			s.count("deployments failed")
			return adapter.DeployAnswer{State: adapter.Failed, Why: "it didn't start"}, nil
		}
		s.count("deployments")
		s.afterStep(asked.Commit)
		s.say(s.name, "gets "+short(asked.Commit)+" in place of "+short(now))
		s.deploy(asked.Commit, 10*time.Second+time.Duration(pick(s.seed, "deploy", asked.Commit)%uint64(3*time.Minute)))
		return adapter.DeployAnswer{State: adapter.Deploying}, nil
	}
	if now != asked.Commit {
		return adapter.DeployAnswer{State: adapter.Deploying}, nil
	}
	return adapter.DeployAnswer{State: adapter.Deployed}, nil
}

// operate promotes whatever trib offers for production, and sometimes goes back.
func (c *client) operate() {
	backs := c.backs
	var past []string
	for c.sleep(time.Duration(60+c.IntN(240))*time.Second, c.name) {
		t := newTrib(c.repo, simBackend{party: c.party}, c.out)
		ref, _, err := t.sync(c.ctx, "main")
		if err != nil {
			continue
		}
		m, err := t.Manifest(ref, "production", "")
		if err != nil {
			if c.ctx.Err() == nil && !strings.Contains(err.Error(), "nothing has passed") {
				c.fail("%s can't see what to promote: %v", c.name, err)
			}
			continue
		}
		to := m.To.SHA
		if backs > 0 && len(past) > 0 && c.busy.Load() > 0 && c.one(3) {
			if to = past[c.IntN(len(past))]; to == m.From {
				continue
			}
			backs--
			c.count("tries to go back")
		} else if to == m.From {
			continue
		} else if m.Refused != "" {
			c.count("promotions that had to wait")
			c.say(c.name, "can't promote "+short(to)+": "+m.Refused)
			continue
		}
		from := m.From
		if from == "" {
			from = "unknown"
		}
		if err := t.Promote(c.ctx, PromoteOptions{
			Branch: "main", Stage: "production", Commit: to, From: from,
			Wait: WaitOptions{Timeout: 10 * time.Minute, Interval: 20 * time.Second},
		}); err != nil {
			c.say(c.name, "promoting "+short(to)+": "+err.Error())
			continue
		}
		c.count("promotions")
		if m.From != "" {
			past = append(past, m.From)
		}
	}
}

// fixer makes hotfixes, and looks after them until main has them too.
func (c *client) fixer() {
	for n := range c.fixes {
		c.sleep(time.Duration(120+c.IntN(400))*time.Second, c.name)
		c.hotfix(fmt.Sprint("fix-", n))
		if c.one(2) {
			c.checkOn()
		}
	}
	c.busy.Add(-1)
	c.lookAfter()
}

func (c *client) trib() *Trib {
	c.out.all.Reset()
	return newTrib(c.repo, simBackend{party: c.party}, c.out)
}

// title is a commit message for work that main needs in place of a hotfix.
func (w *work) title(s string) string {
	if w.fix != "" {
		s += "\n\n" + hotfixTrailer + ": " + short(w.fix)
	}
	return s
}

func (c *client) hotfix(id string) {
	for {
		if _, _, err := c.trib().StartHotfix(c.ctx, "main", "production", id); err == nil {
			break
		}
		if !c.sleep(30*time.Second, c.name) {
			return
		}
	}
	files := c.files()
	w := c.plan(id, files)
	w.branch, w.handed = id, true
	hurry := w.bug != "" && !c.one(3) || c.one(4)
	c.commitFix(w, files, hurry)
	c.mine = append(c.mine, w)
	c.count("hotfixes")
	c.say(c.name, fmt.Sprintf("made %s: %s", id, w))
	var answers []string
	if c.rules && !c.one(4) {
		answers = []string{id + " is"}
	}
	for n := 0; c.ctx.Err() == nil; n++ {
		if n == 60 {
			c.fail("%s still isn't a hotfix after %d tries", id, n)
			return
		}
		err := c.trib().LandHotfix(c.ctx, "main", "production", HotfixOptions{Answers: answers, Wait: WaitOptions{Timeout: time.Duration(c.IntN(2)) * 90 * time.Second, Interval: 20 * time.Second}})
		if err == nil {
			break
		}
		c.say(c.name, err.Error())
		switch said := err.Error(); {
		case c.rules && strings.Contains(said, "What is broken?") && answers == nil:
			c.count("hotfixes without an answer")
			answers = []string{id + " is"}
		case errors.Is(err, ErrWaiting), strings.Contains(said, "after it was handed over"):
		case errors.Is(err, ErrReturned), strings.Contains(said, "this can't become a hotfix"):
			c.count("hotfixes handed back")
			if !c.redoFix(w) {
				c.sleep(time.Minute, c.name)
			}
		case errors.Is(err, errNet), strings.Contains(said, errNet.Error()), strings.Contains(said, "hotfix landing needs a report"), strings.Contains(said, "once trib status says"):
			c.sleep(time.Minute, c.name)
		default:
			c.fail("%s can't tell what to do about %s: %s", c.name, id, said)
			return
		}
	}
	w.fix, w.pending = w.commit, 1
	c.say(c.name, id+" is a hotfix now, from "+short(w.commit))
}

// commitFix makes a hotfix of some work. In a hurry it skips the checks that would fail,
// or just any.
func (c *client) commitFix(w *work, files code, hurry bool) {
	w.apply(files)
	var skipped []string
	all := c.fixChecks()
	if c.rules { // nobody can skip the others
		all = slices.DeleteFunc(all, func(check string) bool { return check != "deep" })
	}
	if hurry = hurry && len(all) > 0; hurry {
		if skipped = slices.DeleteFunc(slices.Clone(all), func(check string) bool { return files.fails(check) == "" }); len(skipped) == 0 {
			skipped = all[:1+c.IntN(len(all))]
		}
		c.count("hotfixes that skip checks")
	}
	if err := files.write(c.repo.Dir); err != nil {
		c.fail("%v", err)
	}
	c.must("add", "--all")
	title, checks := "Fix "+w.id, strings.Join(skipped, ", ")
	if c.one(2) {
		t := c.trib()
		if t.Commit(c.ctx, CommitOptions{Skip: checks, Why: "no time"}, []string{"-m", title}) == nil {
			c.count("hotfixes with evidence")
			w.commit = c.mustCommit("HEAD")
			return
		}
	}
	args := []string{"commit", "--quiet", "--allow-empty", "-m", title}
	if hurry {
		args = append(args, "--trailer", skipTrailer+": "+checks, "--trailer", reasonTrailer+": no time")
	}
	c.must(args...)
	w.commit = c.mustCommit("HEAD")
}

// fixChecks are the checks that a hotfix needs.
func (w *world) fixChecks() (checks []string) {
	checks = []string{"all"}
	if w.declared {
		checks = []string{"a", "b"}
	}
	if w.later && !w.steps() { // it needs a package, and those are only made for what landed
		checks = append(checks, "deep")
	}
	return checks
}

// redoFix makes a hotfix again on top of what is there now, without what was wrong with it
// or with others there. It returns false if that is not known yet.
func (c *client) redoFix(w *work) bool {
	_, base, err := c.trib().hotfixBase(c.ctx, "main", "production")
	if err != nil {
		return false
	}
	c.must("switch", "--quiet", "--no-track", "-C", w.branch, base)
	files := c.files()
	for _, o := range c.mine {
		if o != w && o.on(files) != "none" {
			o.mend(files)
			o.apply(files)
		}
	}
	w.mend(files)
	c.commitFix(w, files, false)
	for !c.pushBranch(w) && c.sleep(10*time.Second, c.name) { // trib land doesn't rewrite a branch
	}
	return true
}

// bring makes sure that a hotfix gets to main. trib does that, unless it says otherwise.
func (c *client) bring(w *work) {
	c.fetch()
	on := w.on(c.main())
	if on == "all" || on == "an old version" {
		c.count("hotfixes on main")
		w.pending, w.branch = 0, ""
		return
	}
	w.pending++
	tip, err := c.repo.hotfixTip("production")
	if err != nil {
		c.fail("%v", err)
		return
	}
	live, err := c.repo.contains(tip, w.fix)
	if err != nil {
		c.fail("%v", err)
		return
	}
	if live {
		_, line, err := c.trib().HotfixStatus(c.ctx, "main", "production")
		if err != nil {
			return
		}
		if line == nil || line.Merge == nil || !strings.Contains(line.Merge.Why, "needs it before the next promotion") {
			if w.pending > 80 {
				c.fail("trib doesn't bring %s to main, and doesn't say why", w.id)
			}
			return
		}
		if c.one(2) {
			return // trib tries again once main has changed
		}
	} else {
		c.count("hotfixes dropped before main had them")
	}
	w.pending, w.branch = 0, w.id+"-main"
	c.must("switch", "--quiet", "--no-track", "-c", w.branch, "origin/main")
	if live && c.one(2) {
		c.count("hotfixes merged by hand")
		if _, err := c.repo.git("merge", "--quiet", "--no-edit", tip); err != nil {
			files := c.main().clone()
			for _, o := range c.mine { // the merge says that it has all of them
				if on, _ := c.repo.contains(tip, o.fix); o.fix != "" && on {
					o.mend(files)
					o.apply(files)
				}
			}
			if err := files.write(c.repo.Dir); err != nil {
				c.fail("%v", err)
			}
			c.must("add", "--all")
			c.must("commit", "--quiet", "--no-edit")
		}
	} else {
		c.count("hotfixes made again for main")
	}
	files := c.files()
	for _, o := range c.mine {
		if o == w || o.on(files) != "none" && o.on(c.main()) == "none" {
			o.mend(files)
			o.apply(files)
		}
	}
	c.mendRest(files)
	c.save(files, w.title("Mend "+w.id))
	w.commit = c.mustCommit("HEAD")
	c.deliver(w)
}

// checkProduction makes sure that production only got what may go there, by the code alone.
func (w *world) checkProduction(place map[string]int, clients []*client) {
	if !w.production {
		return
	}
	p := w.judge
	check := func(commit, where string) {
		message := p.message(commit)
		skipped := words(said(message, skipTrailer))
		if w.rules {
			skipped = append(skipped, "deep")
			if len(said(message, answeredTrailer)) != 1 {
				w.fail("%s got the hotfix %.8s, and nobody answered for it", where, commit)
			}
			w.count("hotfixes with an answer")
		}
		for _, check := range w.fixChecks() {
			if why := p.read(commit).fails(check); why != "" && !slices.Contains(skipped, check) {
				w.fail("%s got the hotfix %.8s, which is broken and doesn't say so: %s", where, commit, why)
			} else if why != "" {
				w.count("broken hotfixes, as they said")
			}
		}
	}
	for _, m := range w.moves {
		if m.ref == "refs/heads/"+hotfixBranch("production") && m.commit != "" {
			w.count("hotfixes landed")
			check(m.commit, "the hotfix branch")
		}
	}
	for _, d := range w.live.history[1:] {
		if place[d.commit] == 0 {
			w.count("hotfixes deployed")
			check(d.commit, "production")
			continue
		}
		for _, check := range w.fixChecks() {
			if why := p.read(d.commit).fails(check); why != "" {
				w.fail("production got %.8s, which is broken: %s", d.commit, why)
			}
		}
		if place[d.from] > 0 {
			continue
		}
		w.count("hotfixes replaced")
		w.keepsFixes(place, clients, d)
	}
}

// keepsFixes makes sure that nothing from main took the place of a hotfix without having
// it, unless production went back on purpose.
func (w *world) keepsFixes(place map[string]int, clients []*client, d deployment) {
	p := w.judge
	parts := 0 // where the hotfixes part from main
	for commit := range strings.FieldsSeq(w.setUp(p.repo.Dir, "rev-list", "--first-parent", d.from)) {
		if parts = place[commit]; parts > 0 {
			break
		}
	}
	if place[d.commit] <= parts {
		w.count("hotfixes taken away on purpose")
		return
	}
	was, now := p.read(d.from), p.read(d.commit)
	for _, c := range clients {
		for _, work := range c.mine {
			if work.fix != "" && work.on(was) != "none" && !slices.ContainsFunc(now[work.file], work.wrote) {
				w.fail("production lost the hotfix %s when %.8s replaced %.8s", work.id, d.commit, d.from)
			}
		}
	}
}

// In this one, both hotfixes skip checks that they fail, and one conflicts with main.
func TestSimulatedHotfixes(t *testing.T) {
	t.Parallel()
	w := simulate(t, simOptions{seed: 3, clients: 1, works: 1, production: true, fixes: 2, backs: 1, bugs: 50})
	for _, wrong := range w.wrong {
		t.Error(wrong)
	}
	for _, what := range []string{"hotfixes landed", "hotfixes deployed", "hotfixes replaced", "broken hotfixes, as they said"} {
		if w.seen[what] == 0 {
			t.Errorf("no %s in %v", what, w.seen)
		}
	}
	if t.Failed() {
		t.Log(strings.Join(w.log, "\n"))
	}
}

func TestSimulatedRiskHookStopsWithTheWorld(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		p := &party{world: &world{ctx: ctx, seen: map[string]int{}}}
		result := make(chan error, 1)
		go func() { result <- p.risk(&exec.Cmd{Stdin: strings.NewReader("{}"), Stdout: io.Discard}) }()
		synctest.Wait()
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}
