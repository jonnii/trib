package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
)

var ErrChecksFailed = errors.New("checks failed")

// failure is an ErrChecksFailed that says which checks, and what they printed.
type failure struct {
	checks []plannedCheck
	output string
	twice  bool // each of them failed two runs in a row
}

func (f *failure) Error() string        { return ErrChecksFailed.Error() }
func (f *failure) Is(target error) bool { return target == ErrChecksFailed }

// Trib ties a repository to a backend and somewhere to print.
type Trib struct {
	lookahead bool
	repo      Repo
	backend   Backend
	out       io.Writer
	// local keeps to this repository. Otherwise, a repository with an origin
	// verifies origin's branch, and its tags are the ones that count.
	local bool
	drain time.Duration // grace period for an active landing during shutdown
	// reverts takes commits that break a check out of the branch again. Only
	// Watch does that, and only if it lands work.
	reverts bool
	// quarantines lets work land while the branch is broken, by taking out what came
	// after the last verified commit. It goes with landing too.
	quarantines bool
	// clean runs every check from nothing. Otherwise checks can start from what
	// earlier runs left, and Watch checks without that once every cleanEvery.
	clean      bool
	cleanEvery time.Duration
	cleanTried time.Time
	cleaning   atomic.Bool
	cleanStop  func()    // stops the one that is running, unless that was done
	putOff     time.Time // when one first had to give way, since the last that didn't

	// skip has checks that trib commit leaves out, for a hotfix that can't wait for them.
	skip    []string
	skipWhy string

	// remembers makes checks that pass count for later runs of trib commit too.
	remembers bool
	// failing hears of a check as soon as it has failed, even if what earlier runs left
	// could be why and it is about to run again from nothing.
	failing func(check string)

	passed map[string]time.Duration // how long checks this process has seen pass took, by key
	failed string                   // the last commit this process saw fail
	since  time.Time                // when it did
	tries  int                      // how often in a row
	sure   bool                     // whether it failed twice

	searches searches
	live     *reporter
	events   *recorder // nil if nobody else would see them
	reading  struct {
		mu  sync.Mutex
		log *eventLog
	}
	page   *pageLink // where Watch hears of promotions besides the repository
	inputs struct {
		mu    sync.Mutex
		known map[string]input // by tree and patterns
		since time.Time
	}
}

func newTrib(repo Repo, backend Backend, out io.Writer) *Trib {
	return &Trib{repo: repo, backend: backend, out: &lockedWriter{w: out}}
}

// lockedWriter lets checks and searches print at the same time.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// sync fetches the branch and tags if they are shared, and returns the ref to
// verify.
func (t *Trib) sync(ctx context.Context, branch string) (ref string, shared bool, err error) {
	if t.local {
		return t.repo.localRevision(branch), false, nil
	}
	if shared, err = t.repo.hasRemote(); err != nil || !shared {
		return t.repo.localRevision(branch), false, err
	}
	if err := t.repo.fetch(ctx, branch); err != nil {
		return "", false, fmt.Errorf("%w\n(use -local to stay offline)", err)
	}
	return remoteBranchRef(branch), true, nil
}

// keepUp is sync for something that goes on. It leaves the remote alone as long as others
// tell when there is something new.
func (t *Trib) keepUp(ctx context.Context, branch string) (ref string, shared bool, err error) {
	if t.page.quiet() && t.repo.fetchedWithin(catchUp) {
		return remoteBranchRef(branch), true, nil
	}
	t.page.looking()
	return t.sync(ctx, branch)
}

// Here is the ref that sync returns, without asking the remote for news.
func (t *Trib) Here(branch string) string {
	if shared, err := t.repo.hasRemote(); err == nil && shared && !t.local {
		return remoteBranchRef(branch)
	}
	return t.repo.localRevision(branch)
}

// plan compares the evidence a stage needs with what history already holds.
type plan struct {
	target   string // the commit being verified, or empty
	running  string // what the stage's environment runs, which is the same there as target
	waiting  string // why there is none
	stage    Stage
	tagRaw   string // what the tag ref holds now
	tagged   string // the commit it leads to
	pending  int    // commits from the tag to the target, or one for an unchecked rollback
	rollback bool
	checks   []plannedCheck
	timings  []Timing // from the evidence in history
}

type plannedCheck struct {
	typical float64 // median successful run time in seconds, if known
	name    string
	Check
	all      bool   // whether it gets all files, whatever it declares
	key      string // of its evidence
	note     string // why it gets all files, if that isn't what trib.yaml says
	evidence string // commit holding passing evidence, or empty
	keep     bool   // whether it may start from what earlier runs left
	once     bool   // whether to believe it if that fails
	kind     string // the stage it is for
	rank     int    // that stage's place
}

// plan looks at the newest commit that has reached a stage. The config on the
// branch decides what it has to pass, since a later stage can be newer than the
// commit.
func (t *Trib) plan(ref, stageName string) (*plan, error) {
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(stageName)
	if err != nil {
		return nil, err
	}
	target, waiting, err := t.reached(config, stage, head)
	if err != nil {
		return nil, err
	}
	if waiting != "" {
		p := &plan{waiting: waiting, stage: stage}
		p.tagRaw, p.tagged, err = t.repo.tag(stage.Tag())
		return p, err
	}
	return t.planCommit(target, config, stage)
}

func (t *Trib) planCommit(target string, config *Config, stage Stage) (*plan, error) {
	p := &plan{target: target, stage: stage}
	var err error
	if p.tagRaw, p.tagged, err = t.repo.tag(p.stage.Tag()); err != nil {
		return nil, err
	}
	if p.pending, err = t.repo.count(p.tagged, target); err != nil {
		return nil, err
	}
	found, timings, err := t.repo.evidence(target)
	if err != nil {
		return nil, err
	}
	p.timings = timings
	if stage.Environment == "" {
		p.checks, err = t.planChecks(config, stage, target, found)
		for i := range p.checks {
			p.checks[i].typical = typicalDuration(p.checks[i].name, timings)
		}
		return p, err
	}
	if p.pending == 0 && target != p.tagged {
		past, err := t.repo.previousPasses(stage.Name)
		if err != nil {
			return nil, err
		}
		if !past[target] {
			p.rollback = true
			p.pending = 1
		}
	}
	if _, p.running, err = t.repo.tag(stage.EnvironmentTag()); err != nil {
		return nil, err
	}
	if p.checks, err = t.planChecks(config, stage, p.running, found); err != nil {
		return nil, err
	}
	return p, t.passedThere(p, config)
}

func (t *Trib) planChecks(config *Config, stage Stage, commit string, found map[string]string) ([]plannedCheck, error) {
	var checks []plannedCheck
	rank := slices.IndexFunc(config.Stages, func(s Stage) bool { return s.Name == stage.Name })
	for _, name := range stage.Checks {
		c := plannedCheck{name: name, Check: config.Checks[name], keep: stage.Environment == "", kind: stage.Name, rank: rank}
		if t.live.short(name, c.Check) {
			c.all, c.note = true, "it needs files that it doesn't declare, so it got all of them"
		}
		if stage.Environment != "" {
			// What passed there is one deployed commit, and not anything else with
			// the same files.
			c.all, c.note, c.key = true, "", evidenceKey(commit, c.Command())
		} else {
			in, err := t.input(c, commit)
			if err != nil {
				return nil, err
			}
			c.key = in.key(c)
			if in.note != "" {
				c.note = in.note
			}
		}
		c.evidence = found[c.key]
		checks = append(checks, c)
	}
	return checks, nil
}

// Run verifies the newest commit that has reached a stage, running only the checks with no
// evidence, and moves the stage's tag to it if they all pass.
func (t *Trib) Run(ctx context.Context, branch, stageName string) error {
	if remote, err := t.repo.hasRemote(); err == nil && remote && !t.local {
		defer t.startRecording(ctx, branch)()
	}
	// The last report says which checks can't be trusted, so planning needs it.
	defer t.startReporting(ctx)()
	p, shared, err := t.next(ctx, branch, stageName)
	if err != nil {
		return err
	}
	if p.waiting != "" {
		fmt.Fprintf(t.out, "%s has nothing to check: %s\n", p.stage.Name, p.waiting)
		return nil
	}
	if p.pending == 0 {
		fmt.Fprintf(t.out, "%s is up to date at %s\n", p.stage.Tag(), short(p.tagged))
		return nil
	}
	defer t.searches.wg.Wait()
	err = t.verify(ctx, branch, p, shared)
	if err != nil && !errors.Is(err, ErrChecksFailed) {
		t.live.problem(err)
	}
	return err
}

// maxRetry is the longest Watch waits between attempts when something is broken.
const maxRetry = 5 * time.Minute

// Watch verifies the newest commit whenever the branch moves past the stage's
// tag, until ctx is cancelled. It checks a failing commit once and then waits
// for a newer one, while the search for what broke goes on. Anything else that
// goes wrong is retried, less and less often. If it lands work too, it does so
// one batch at a time, and verifies the branch in between. Without a stage, it
// verifies the first one that way and follows the others at the same time.
func (t *Trib) Watch(ctx context.Context, branch, stageName string, every time.Duration, land bool) error {
	fmt.Fprintf(t.out, "watching %s every %s\n", branch, every)
	remote, err := t.repo.hasRemote()
	remote = remote && err == nil && !t.local
	defer t.page.start(ctx)()
	if p, ok := t.backend.(*Pool); ok && p.scale != nil {
		go p.scale(ctx)
	}
	var seen *observer
	if remote {
		defer t.startRecording(ctx, branch)()
		var wait func()
		seen, wait = t.startObserving(ctx, branch, every)
		defer wait()
	}
	defer t.startReporting(ctx)()
	defer t.searches.wg.Wait()
	wait := every
	landWait := time.Duration(0)
	poll := min(every, time.Second)
	later := &followers{by: map[string]*follower{}}
	queue := &lander{Trib: t, branch: branch, stage: stageName, later: later, every: every}
	defer later.close()
	if remote && land {
		defer queue.reportWorker(ctx)()
	}
	hooks := newHooks(t)
	defer hooks.wg.Wait()
	if remote && stageName == "" {
		defer t.startPromoting(ctx, branch, every)()
		if land {
			defer t.startHotfixing(ctx, branch, every)()
		}
	}
	for {
		var p *plan
		var more bool
		var landErr error
		ref, shared, err := t.keepUp(ctx, branch)
		if err == nil {
			seen.look(ctx, every) // if that fails, it says so when it looks by itself
		}
		idle := func() {}
		if err == nil && stageName == "" {
			idle = later.meanwhile(ctx, t, branch, ref, shared, every)
		}
		if err == nil && land {
			// Trouble with landing is no reason to stop verifying.
			more, landErr = queue.turn(ctx, ref)
			if ctx.Err() != nil {
				idle()
				return nil
			}
		}
		if err == nil {
			p, err = t.step(ctx, branch, ref, stageName, shared)
		}
		idle()
		if stageName == "" && (err == nil || errors.Is(err, ErrChecksFailed)) {
			err = errors.Join(err, later.tick(ctx, t, branch, ref, shared, every))
		}
		if ctx.Err() != nil {
			return nil
		}
		seen.look(ctx, every) // at what this did
		if err == nil || errors.Is(err, ErrChecksFailed) {
			hooks.look(ctx, branch, ref, shared)
		}
		wait = t.outcome(p, err, every, wait)
		if landErr != nil {
			// The next attempt to land is what tells whether this is over.
			landWait = max(every, min(landWait*2, maxRetry))
			wait = max(wait, landWait)
			fmt.Fprintf(t.out, "trib: can't land: %v\nretrying in %s\n", landErr, wait)
		} else {
			landWait = 0
			if more && (err == nil || errors.Is(err, ErrChecksFailed)) {
				wait = 0
			} else if more {
				wait = min(wait, every) // the next work may depend on the same answer
			}
		}
		// Look again soon after startup or landing work. Leave retries and
		// watchers with push notifications on their usual schedule.
		if remote && land && !t.page.quiet() && err == nil && landErr == nil {
			if more {
				poll = min(every, time.Second)
			} else {
				wait = min(wait, poll)
				poll = min(every, 2*poll)
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.page.nudged():
		case <-time.After(wait):
		}
	}
}

// step verifies what has reached a stage, unless it failed already.
func (t *Trib) step(ctx context.Context, branch, ref, stageName string, shared bool) (*plan, error) {
	p, err := t.look(ctx, ref, stageName, shared)
	if err != nil {
		return p, err
	}
	t.checkClean(ctx, p)
	if p.pending == 0 {
		if p.waiting == "" {
			t.live.mended(p.tagged) // someone else verified it, or took it back
		}
		return p, nil
	}
	if p.target == t.failed && !t.searches.tryAgain(p.target) {
		if time.Since(t.since) < t.recheckIn(p) {
			return p, nil
		}
		if p.stage.Environment == "" {
			fmt.Fprintf(t.out, "trying %s once more, since what failed may not have been its fault\n", short(p.target))
		}
	}
	return p, t.verify(ctx, branch, p, shared)
}

// recheckIn returns how long after a commit failed it is verified again. The cause can be
// outside the repository, and then no newer commit may come. Once a search has found what
// broke it, only a newer commit helps.
func (t *Trib) recheckIn(p *plan) time.Duration {
	if p.stage.Environment != "" {
		return recheckAfter
	}
	if t.searches.explained(p.target) {
		return math.MaxInt64
	}
	return min(recheckAfter<<min(t.tries-1, 10), maxRecheck)
}

// outcome tells people how a step went, and returns how long to wait before the
// next one.
func (t *Trib) outcome(p *plan, err error, every, wait time.Duration) time.Duration {
	switch {
	case err == nil:
		t.live.problem(nil)
	case errors.Is(err, ErrChecksFailed):
		t.live.problem(nil)
		if p.stage.Environment != "" {
			fmt.Fprintf(t.out, "%s failed in %s, checking again in %s\n", short(p.target), p.stage.Name, recheckAfter)
		} else {
			fmt.Fprintf(t.out, "%s failed, waiting for a newer commit\n", short(p.target))
		}
	default:
		wait = max(every, min(wait*2, maxRetry))
		t.live.problem(err)
		fmt.Fprintf(t.out, "trib: %v\nretrying in %s\n", err, wait)
		return wait
	}
	return every
}

// look plans a stage, after asking its environment what is running if it has one.
func (t *Trib) look(ctx context.Context, ref, stageName string, shared bool) (*plan, error) {
	config, err := t.repo.config(ref)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(stageName)
	if err != nil {
		return nil, err
	}
	t.live.open(t.repo, stage.Name, shared)
	if stage.Name == config.Stages[0].Name && t.live.skips(config.Skipped) && len(config.Skipped) > 0 {
		fmt.Fprintln(t.out, saySkipped("this version of trib", config.Skipped))
	}
	if stage.Environment != "" {
		if err := t.observe(ctx, ref, stage, shared); err != nil {
			return nil, err
		}
	}
	return t.plan(ref, stage.Name)
}

func (t *Trib) next(ctx context.Context, branch, stageName string) (p *plan, shared bool, err error) {
	ref, shared, err := t.sync(ctx, branch)
	if err != nil {
		return nil, false, err
	}
	p, err = t.look(ctx, ref, stageName, shared)
	return p, shared, err
}

func (t *Trib) verify(ctx context.Context, branch string, p *plan, shared bool) error {
	past := "no tag yet"
	if p.rollback {
		past = "rollback"
	} else if p.tagged != "" {
		past = commits(p.pending) + " past the tag"
	}
	fmt.Fprintf(t.out, "%s: verifying %s (%s)\n", p.stage.Name, short(p.target), past)
	t.live.begin(t.repo, p, shared)
	_, err := t.runChecks(ctx, p.target, p.checks, t.live.check)
	t.live.timed(p.target)
	if p.stage.Environment != "" && (err == nil || errors.Is(err, ErrChecksFailed)) {
		moved := stillRunning(ctx, p.stage, p.running)
		if errors.Is(moved, errMoved) {
			fmt.Fprintf(t.out, "%s changed during the checks, starting again\n", p.stage.Name)
			clear(t.passed)
			t.live.reset()
			return nil
		}
		if err == nil && moved != nil {
			return moved
		}
	}
	if err != nil {
		var f *failure
		if errors.As(err, &f) {
			if t.failed != p.target {
				t.tries = 0
			}
			t.failed, t.since, t.sure = p.target, time.Now(), f.twice
			t.tries++
			t.live.state("failed")
			t.live.broke(p.target, f.checks, f.output)
			if p.stage.Environment != "" {
				clear(t.passed) // the environment may have changed by the next try
				return err      // running the check on other commits says nothing about this
			}
			if err := t.blame(ctx, branch, p, f.checks); err != nil {
				fmt.Fprintf(t.out, "couldn't look for what broke: %v\n", err)
			}
		}
		return err
	}
	if t.failed == p.target {
		t.failed = "" // even if nobody can be told yet, or the lander would still act on it
	}
	if err := t.blame(ctx, branch, p, nil); err != nil {
		return err
	}
	t.live.mended(p.target)
	if p.rollback {
		if err := t.repo.recordRollback(ctx, p.stage, p.target, shared); err != nil {
			return err
		}
		fmt.Fprintf(t.out, "%s passed %s, keeping %s at %s\n", short(p.target), p.stage.Name, p.stage.Tag(), short(p.tagged))
		t.live.state("passed")
		return nil
	}
	if shared {
		if err := t.share(ctx, branch, p); err != nil {
			return err
		}
		t.live.state("passed")
		return nil
	}
	if err := t.repo.advanceConfidence(ctx, p.stage, p.target, p.tagRaw, false); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "moved %s to %s\n", p.stage.Tag(), short(p.target))
	t.live.state("passed")
	return nil
}

// share moves the remote's tag to a commit that passed. If another machine moved
// the tag in the meantime, the newer of the two commits wins.
func (t *Trib) share(ctx context.Context, branch string, p *plan) error {
	tag, old := p.stage.Tag(), p.tagRaw
	for {
		pushErr := t.repo.advanceConfidence(ctx, p.stage, p.target, old, true)
		if pushErr == nil {
			fmt.Fprintf(t.out, "moved %s to %s on %s\n", tag, short(p.target), remoteName)
			return nil
		}
		if err := t.repo.fetch(ctx, branch); err != nil {
			return errors.Join(pushErr, err)
		}
		raw, tagged, err := t.repo.tag(tag)
		if err != nil {
			return err
		}
		if raw == old {
			return pushErr // nobody moved it, so the push failed for another reason
		}
		if tagged != "" {
			pending, err := t.repo.count(tagged, p.target)
			if err != nil {
				return err
			}
			if pending == 0 {
				fmt.Fprintf(t.out, "%s was already moved to %s\n", tag, short(tagged))
				return nil
			}
		}
		old = raw
	}
}

// runChecks runs the checks that have no evidence, all at once, and returns a
// trailer for each. note hears how each one is getting on, unless it is nil. It lets every check finish, so one run reports every failure.
func (t *Trib) runChecks(ctx context.Context, commit string, checks []plannedCheck, note func(int, func(*CheckStatus))) ([]string, error) {
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // guards t.out and errs
		errs     []error
		failed   []plannedCheck
		twice    = true
		printed  strings.Builder
		trailers = make([]string, len(checks))
	)
	if note == nil {
		note = func(int, func(*CheckStatus)) {}
	}
	pool, _ := t.backend.(*Pool)
	order := make([]int, len(checks))
	for i := range order {
		order[i] = i
	}
	if pool != nil {
		// Keep progress and trailers in configuration order.
		slices.SortStableFunc(order, func(i, j int) int { return cmp.Compare(checks[j].typical, checks[i].typical) })
	}
	for _, i := range order {
		c := checks[i]
		// A pass is remembered so that retrying a refused push doesn't repeat it.
		mu.Lock()
		took, seen := t.passed[c.key]
		mu.Unlock()
		// Unless it turned out that this check can pass when it shouldn't.
		distrusted := t.live.distrusts(c.name)
		if seen && !distrusted {
			note(i, func(s *CheckStatus) { s.State = "passed" })
			if c.evidence == "" {
				trailers[i] = trailer(c.name, c.key, took)
			}
			if t.remembers {
				mu.Lock()
				fmt.Fprintf(t.out, "  skip  %-12s already passed here, in %s\n", c.name, round(took))
				mu.Unlock()
			}
			continue
		}
		if c.evidence != "" && !distrusted {
			mu.Lock()
			fmt.Fprintf(t.out, "  skip  %-12s already passed, evidence in %s\n", c.name, short(c.evidence))
			mu.Unlock()
			continue
		}
		t.giveWay()
		turn := func(running bool) {
			state, started := "waiting", (*time.Time)(nil)
			if running {
				now := time.Now()
				state, started = "running", &now
			}
			note(i, func(s *CheckStatus) { s.State, s.Started, s.Evidence = state, started, "" })
		}
		turn(!saysTurns(t.backend))
		// Wait only for submission, never for a result. Launch order alone
		// cannot ensure that the longest job reaches an idle worker first.
		var queued chan struct{}
		if pool != nil && c.typical > 0 {
			queued = make(chan struct{})
		}
		wg.Go(func() {
			var output bytes.Buffer
			job, err := t.job(c, commit)
			job.Turn = turn
			job.Keep, job.Once, job.Forget = c.keep && !t.clean && !distrusted, c.once, distrusted
			doubted := false
			if t.failing != nil {
				job.Doubt = func(output []byte, took time.Duration) {
					mu.Lock()
					defer mu.Unlock()
					doubted = true
					fmt.Fprintf(t.out, "  FAIL  %-12s run %s\n%s        making sure: running %s again without files kept from earlier runs\n",
						c.name, round(took), output, c.name)
					t.failing(c.name)
				}
			}
			var res Result
			if err == nil {
				if queued != nil {
					job.typical = c.typical
					res, err = pool.run(ctx, job, &output, queued)
				} else {
					res, err = t.backend.Run(ctx, job, &output)
				}
			} else if queued != nil {
				close(queued)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", c.name, err))
				note(i, func(s *CheckStatus) { s.State, s.Started = "waiting", nil })
				return
			}
			word, state := "pass", "passed"
			if !res.Passed {
				word, state, failed = "FAIL", "failed", append(failed, c)
				twice = twice && res.Twice
			}
			note(i, func(s *CheckStatus) { s.State, s.Seconds = state, res.Run.Seconds() })
			if res.Passed {
				output.Reset() // only failures are worth reading
			}
			fmt.Fprintf(t.out, "  %s  %-12s run %s, setup %s, queue %s\n",
				word, c.name, round(res.Run), round(res.Setup), round(res.Queue))
			for _, note := range []string{c.note, res.Note} {
				if note != "" {
					fmt.Fprintf(t.out, "        %s\n", note)
				}
			}
			if doubted && !res.Passed {
				fmt.Fprintf(t.out, "        it failed again from nothing, so files kept from earlier runs aren't why\n")
			} else {
				t.out.Write(output.Bytes())
			}
			if !res.Passed && t.failing != nil {
				t.failing(c.name)
			}
			if !res.Passed {
				fmt.Fprintf(&printed, "%s:\n%s\n", c.name, output.Bytes())
				return
			}
			if distrusted {
				t.live.trust(c.name)
			}
			if t.passed == nil {
				t.passed = map[string]time.Duration{}
			}
			t.passed[c.key] = res.Run
			trailers[i] = trailer(c.name, c.key, res.Run)
			if t.remembers {
				if err := t.repo.remember(trailers[i]); err != nil {
					fmt.Fprintf(t.out, "        couldn't note that it passed: %v\n", err)
				}
			}
		})
		if queued != nil {
			<-queued
		}
	}
	wg.Wait()
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	if len(failed) > 0 {
		return nil, &failure{failed, printed.String(), twice}
	}
	return trailers, nil
}

// staged is what is about to be committed, and the stage it has to pass.
type staged struct {
	tree, head string
	config     *Config
	stage      Stage
}

// Skip makes Commit leave out some checks, and say so in the commit.
func (t *Trib) Skip(checks, why string) error {
	t.skip, t.skipWhy = words([]string{checks}), strings.Join(strings.Fields(why), " ")
	if len(t.skip) > 0 && t.skipWhy == "" {
		return errors.New("skipping a check needs a reason, with -why")
	}
	return nil
}

func (t *Trib) staging(name string) (*staged, error) {
	tree, err := t.repo.git("write-tree")
	if err != nil {
		return nil, err
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return nil, err
	}
	if headTree, err := t.repo.tree(head); err != nil {
		return nil, err
	} else if headTree == tree {
		// A merge is worth committing even if it leaves the files as they were.
		if _, err := t.repo.commit("MERGE_HEAD"); err != nil {
			return nil, errors.New("nothing staged to commit")
		}
	}
	config, err := t.repo.config(tree)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(name)
	if err != nil {
		return nil, err
	}
	if stage.Environment != "" {
		return nil, fmt.Errorf("%s checks what is running, so it can't check staged files", stage.Name)
	}
	for _, c := range t.skip {
		if _, ok := config.Checks[c]; !ok {
			return nil, fmt.Errorf("there is no check called %q in %s to skip", c, cfg.File)
		}
	}
	stage.Checks = slices.DeleteFunc(slices.Clone(stage.Checks), func(c string) bool { return slices.Contains(t.skip, c) })
	return &staged{tree, head, config, stage}, nil
}

// Commit runs a stage's checks against the staged files and, if they pass,
// commits them with the evidence as trailers. The checks see exactly what will
// be committed, so unstaged edits and stray files can't make them pass.
func (t *Trib) Commit(ctx context.Context, stageName string, gitArgs []string) error {
	s, err := t.staging(stageName)
	if err != nil {
		return err
	}
	trailers, err := t.checkStaged(ctx, s)
	if err != nil {
		return err
	}
	return t.commitStaged(s, trailers, gitArgs)
}

// checkStaged runs the checks, and returns the evidence.
func (t *Trib) checkStaged(ctx context.Context, s *staged) ([]string, error) {
	// Backends run commits, so wrap the staged files in one no branch points to.
	candidate, err := t.repo.git("-c", "commit.gpgSign=false", "commit-tree", s.tree, "-p", s.head, "-m", "trib: staged files")
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(t.out, "%s: checking staged files\n", s.stage.Name)
	if len(s.config.Skipped) > 0 {
		fmt.Fprintln(t.out, saySkipped("this version of trib", s.config.Skipped))
	}
	// Nothing is reported from here, but the last report that was fetched says which
	// checks have to run from nothing.
	t.live = &reporter{wake: make(chan struct{}, 1)}
	t.live.open(t.repo, s.stage.Name, false)
	// Checks whose files haven't changed since they last passed have nothing to add.
	found, _, err := t.repo.evidence(s.head)
	if err != nil {
		return nil, err
	}
	checks, err := t.planChecks(s.config, s.stage, candidate, found)
	if err != nil {
		return nil, err
	}
	// An earlier try may have got some of the way with the same files.
	t.remembers = true
	if !t.clean {
		if t.passed, err = t.repo.remembered(); err != nil {
			return nil, err
		}
	}
	trailers, err := t.runChecks(ctx, candidate, checks, nil)
	if ctx.Err() != nil {
		return nil, errors.New("stopped before every check had an answer, so nothing was committed; run it again to go on with the rest")
	}
	return trailers, err
}

// commitStaged commits the staged files, if they are still what was checked.
func (t *Trib) commitStaged(s *staged, trailers, gitArgs []string) error {
	if now, err := t.repo.git("write-tree"); err != nil {
		return err
	} else if now != s.tree {
		return errors.New("staged files changed while the checks ran, so nothing was committed")
	}
	args := append([]string{"commit"}, gitArgs...)
	if len(t.skip) > 0 {
		args = append(args, "--trailer", skipTrailer+": "+strings.Join(t.skip, ", "), "--trailer", reasonTrailer+": "+t.skipWhy)
	}
	for _, tr := range trailers {
		if tr != "" {
			args = append(args, "--trailer", tr)
		}
	}
	summary, err := t.repo.git(args...)
	if err != nil {
		return err
	}
	fmt.Fprintln(t.out, summary)
	return nil
}

func short(commit string) string { return commit[:min(len(commit), 8)] }

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}
