package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"
)

const ErrChecksFailed RejectionError = "checks failed"

// failure is an ErrChecksFailed that says which checks, and what they printed.
type failure struct {
	checks []plannedCheck
	output string
	twice  bool // each of them failed two runs in a row
	// unfinished are the checks that didn't get to an answer, because these had failed.
	unfinished []string
	// before are the checks that trib commit found to fail without the change too.
	before []string
	// untold is about checks that couldn't tell, or nil.
	untold *Untold
}

func (f *failure) Error() string { return ErrChecksFailed.Error() }
func (f *failure) Unwrap() error { return ErrChecksFailed }

// Trib ties a repository to a backend and somewhere to print.
type Trib struct {
	nextRunID func(branch string) string // simulations supply repeatable IDs
	lookahead bool
	limits    limits
	patience  time.Duration // how long a run can take whose failure is made sure of right away
	grace     time.Duration // how long other checks of work go on after one failed, at least
	parallel  bool          // independent groups may also start before a failure
	aheadMin  int
	batchSize int  // configured ceiling on requests per landing
	together  int  // how many batches of work Watch tries at once
	ahead     bool // whether it tries the next one on top of those
	repo      Repo
	backend   Backend
	out       io.Writer
	logger    *slog.Logger
	version   string // of trib itself, see Version
	by        Makers // who runs this, for what it commits and hands over
	// local keeps to this repository. Otherwise, a repository with an origin
	// verifies origin's branch, and its tags are the ones that count.
	local bool
	drain time.Duration // grace period for an active landing during shutdown
	// During checks, look for work that can go first and changes to pull requests.
	overtakeEvery time.Duration
	// reverts takes commits that break a check out of the branch again. Only
	// Watch does that, and only if it lands work.
	reverts bool
	// quarantines lets work land while the branch is broken, by taking out what came
	// after the last verified commit. It goes with landing too.
	quarantines bool
	// clean runs every check from nothing. Otherwise checks can start from what
	// earlier runs left, and Watch checks without that once every cleanEvery.
	clean  bool
	inputs *inputCache
	usual  *usualCache
	live   *reporter
	events *recorder // nil if nobody else would see them
	page   *pageLink // where Watch hears of promotions besides the repository
	news   newsFrom  // where commands that wait hear that something happened
	tapes  *tapes    // what checks print, if there is a page to show it
	runState
}

// Each concurrent task owns its own runState. It contains locks and mutable
// maps, so start with the zero value and only copy history through forGroup.
type runState struct {
	// stale are checks that failed and then passed from nothing, so that what earlier runs
	// left may be why.
	stale    map[string]bool
	schedule cleanSchedule
	retry    verificationRetry
	history  checkHistory
	searches searches
	judged   time.Time // when it last looked whether a version that has to land work should have
	reading  struct {
		mu  sync.Mutex
		log *eventLog
	}
}

type inputCache struct {
	mu        sync.Mutex
	known     map[string]input // by tree and patterns
	subsets   subsetCache
	checkouts map[string]string // filtered tree to synthetic checkout commit
	since     time.Time
}

func newTrib(repo Repo, backend Backend, out io.Writer) *Trib {
	// Background checks share the watcher's output and its logging format.
	w, ok := out.(*lockedWriter)
	if !ok {
		w = &lockedWriter{w: out}
	}
	logger := w.logger
	if logger == nil {
		logger = slog.New(lineHandler{w})
	}
	return &Trib{
		grace: failGrace, patience: waitsForSecond, overtakeEvery: 3 * time.Second,
		limits: watchLimits, repo: repo, version: Version(), inputs: &inputCache{}, usual: &usualCache{}, backend: backend, out: w, logger: logger,
	}
}

// lockedWriter lets checks and searches print at the same time.
type lockedWriter struct {
	mu     sync.Mutex
	w      io.Writer
	logger *slog.Logger // nil if people read this, who get lines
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
	early    bool   // whether something else has to happen before target can pass
	lacks    string // what that is
	landing  string // what the environment runs, if only landing work is left for it to do
	checks   []plannedCheck
	timings  []Timing // from the evidence in history
}

type plannedCheck struct {
	typical float64 // median successful run time in seconds, if known
	name    string
	Check
	all      bool            // whether it gets all files, whatever it declares
	key      EvidenceKey     // of its evidence
	note     string          // why it gets all files, if that isn't what trib.yaml says
	evidence string          // commit holding passing evidence, or empty
	keep     bool            // whether it may start from what earlier runs left
	telling  bool            // whether it can soon show which work is to blame for a failure
	once     bool            // whether to believe it if that fails
	second   bool            // whether it runs to make sure that it fails
	late     time.Duration   // when it was stopped, if it failed by going on for too long
	kind     string          // the stage it is for
	beside   bool            // whether it runs next to the landing, which goes first
	turn     <-chan struct{} // if it isn't nil, nobody waits for it until that is closed
	outside  bool            // whether it is about an environment, which can change by itself
	rank     int             // that stage's place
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
	target, waiting, early, err := t.reached(config, stage, head)
	if err != nil {
		return nil, err
	}
	if early {
		return t.planEarly(target, waiting, config, stage)
	}
	if waiting != "" {
		p := &plan{waiting: waiting, stage: stage}
		p.tagRaw, p.tagged, err = t.repo.tag(stage.Tag())
		return p, err
	}
	return t.planCommit(target, config, stage)
}

// place starts a plan with where a commit is from the stage's tag. Only an environment can
// go back to one behind the tag.
func (t *Trib) place(target string, stage Stage) (*plan, error) {
	p := &plan{target: target, stage: stage}
	var err error
	if p.tagRaw, p.tagged, err = t.repo.tag(stage.Tag()); err != nil {
		return nil, err
	}
	if p.pending, err = t.repo.count(p.tagged, target); err != nil {
		return nil, err
	}
	if stage.Environment != "" && p.pending == 0 && target != p.tagged {
		past, err := t.repo.previousPasses(stage.Name)
		if err != nil {
			return nil, err
		}
		if !past[target] {
			p.rollback = true
			p.pending = 1
		}
	}
	return p, nil
}

func (t *Trib) planCommit(target string, config *Config, stage Stage) (*plan, error) {
	p, err := t.place(target, stage)
	if err != nil {
		return nil, err
	}
	found, timings, err := t.evidence(target)
	if err != nil {
		return nil, err
	}
	p.timings = timings
	if stage.Environment == "" {
		p.checks, err = t.planChecks(config, stage, target, found)
		for i := range p.checks {
			c := &p.checks[i]
			c.typical = typicalDuration(c.name, timings)
			if c.typical == 0 {
				c.typical = t.live.runDuration(stage.Name, c.name)
			}
		}
		return p, err
	}
	if _, p.running, err = t.repo.tag(stage.EnvironmentTag()); err != nil {
		return nil, err
	}
	if p.checks, err = t.planChecks(config, stage, p.running, found); err != nil {
		return nil, err
	}
	return p, t.passedThere(p)
}

func (t *Trib) planChecks(config *Config, stage Stage, commit string, found map[EvidenceKey]string) ([]plannedCheck, error) {
	var checks []plannedCheck
	rank := slices.IndexFunc(config.Stages, func(s Stage) bool { return s.Name == stage.Name })
	for _, name := range stage.Checks {
		c := plannedCheck{name: name, Check: config.Used(stage, name), keep: stage.Environment == "", kind: stage.Name, rank: rank, outside: stage.Environment != ""}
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
		if sha := found[c.key]; sha != "" && !t.disproved(stage.Name, c.key) {
			c.evidence = sha
		}
		checks = append(checks, c)
	}
	return checks, nil
}

// Run verifies the newest commit that has reached a stage, running only the checks with no
// evidence, and moves the stage's tag to it if they all pass.
func (t *Trib) Run(ctx context.Context, branch, stageName string) error {
	t.limits = limits{} // somebody is watching, and this machine may be slower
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
	t.logger.Info("Watcher started", "event", "watcher.started", "branch", branch, "interval_ms", every.Milliseconds(), "land", land,
		linef("watching %s every %s", branch, every))
	remote, err := t.repo.hasRemote()
	remote = remote && err == nil && !t.local
	if land {
		t.repo.settler = newSettler(branch, stageName, t.out) // before anything here copies the repo
		t.repo.settler.workers, _ = t.backend.(*Pool)
	}
	defer t.page.start(ctx)()
	if p, ok := t.backend.(*Pool); ok {
		defer p.startScaling(ctx)()
	}
	var seen *observer
	if remote {
		defer t.startRecordingAs(ctx, branch, newWriter())()
		var wait func()
		seen, wait = t.startObserving(ctx, branch, every)
		defer wait()
	}
	defer t.startReporting(ctx)()
	defer t.searches.wg.Wait()
	schedule := newWatchSchedule(every)
	later := &followers{by: map[string]*follower{}}
	queue := &lander{Trib: t, batch: batchPolicy{ceiling: t.batchSize}, branch: branch, stage: stageName, later: later, every: every, probed: make(bell, 1), watching: ctx}
	defer later.close()
	queue.risk.done = make(bell, 1)
	defer queue.risk.drop()
	if land && (t.together > 1 || t.ahead) {
		queue.groups = &groups{lander: queue, most: max(t.together, 1), ahead: t.ahead, ctx: ctx, done: make(bell, 1)}
		defer queue.groups.drop()
		if p, ok := t.backend.(*Pool); ok {
			p.tries(queue.groups.most)
		}
	}
	// Without landing, whoever sets up workers still has to see whether they are there.
	if _, pool := t.backend.(*Pool); remote && (land || pool) {
		defer queue.reportWorker(ctx, land)()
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
			hooks.begin(ctx, branch, ref, shared)
		}
		if err == nil {
			p, more, landErr, err = t.watchRound(ctx, queue, ref, shared, land)
		}
		if ctx.Err() != nil {
			return nil
		}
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
		verifyWait, wait := schedule.next(err, landErr, more, remote && land && !t.page.quiet())
		t.reportOutcome(p, err, verifyWait)
		if landErr != nil {
			fmt.Fprintf(t.out, "trib: can't land: %v\nretrying in %s\n", landErr, wait)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.page.nudged():
		case <-queue.probed:
		case <-queue.groups.news():
		case <-queue.risk.done:
		case <-time.After(wait):
		}
	}
}

// watchRound keeps later stages moving during landing and verification.
// Stop their background polling before Watch ticks them in the foreground.
func (t *Trib) watchRound(ctx context.Context, queue *lander, ref string, shared, land bool) (p *plan, more bool, landErr, verifyErr error) {
	if queue.stage == "" {
		defer queue.later.meanwhile(ctx, t, queue.branch, ref, shared, queue.every)()
	}
	if land {
		// A landing error does not prevent verification.
		more, landErr = queue.turn(ctx, ref)
	}
	if ctx.Err() == nil {
		p, verifyErr = t.step(ctx, queue.branch, ref, queue.stage, shared)
	}
	return
}

// step verifies what has reached a stage, unless it failed already.
func (t *Trib) step(ctx context.Context, branch, ref, stageName string, shared bool) (*plan, error) {
	p, err := t.look(ctx, branch, ref, stageName, shared)
	if err != nil {
		return p, err
	}
	t.checkClean(ctx, p)
	if p.pending == 0 {
		if p.waiting == "" {
			t.live.mended(p.tagged) // someone else verified it, or took it back
		}
		if p.landing != "" {
			return p, t.judgeLanding(branch, ref, p, time.Now())
		}
		return p, nil
	}
	if p.target == t.retry.commit && !t.searches.tryAgain(p.target) {
		environment := p.stage.Environment != ""
		explained := !environment && t.searches.explained(p.target)
		if time.Since(t.retry.lastFailure) < t.retry.delay(environment, explained) {
			return p, nil
		}
		if p.stage.Environment == "" {
			fmt.Fprintf(t.out, "trying %s once more, since what failed may not have been its fault\n", short(p.target))
		}
	}
	return p, t.verify(ctx, branch, p, shared)
}

func (t *Trib) reportOutcome(p *plan, err error, wait time.Duration) {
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
		t.live.problem(err)
		fmt.Fprintf(t.out, "trib: %v\nretrying in %s\n", err, wait)
	}
}

// look plans a stage, after asking its environment what is running if it has one.
func (t *Trib) look(ctx context.Context, branch, ref, stageName string, shared bool) (*plan, error) {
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
		if err := t.countEarly(ctx, branch, ref, config, stage, shared); err != nil {
			return nil, err
		}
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
	p, err = t.look(ctx, branch, ref, stageName, shared)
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
			t.history.forgetPasses()
			t.live.reset()
			return nil
		}
		if err == nil && moved != nil {
			return moved
		}
	}
	if err != nil {
		if f, ok := errors.AsType[*failure](err); ok {
			t.retry.record(p.target, time.Now(), f.twice)
			t.live.state("failed")
			t.live.broke(p.target, f.checks, f.output)
			if p.stage.Environment != "" {
				t.history.forgetPasses() // the environment may have changed by the next try
				return err               // running the check on other commits says nothing about this
			}
			if err := t.blame(ctx, branch, p, f.checks); err != nil {
				fmt.Fprintf(t.out, "couldn't look for what broke: %v\n", err)
			}
		}
		return err
	}
	if t.retry.commit == p.target {
		t.retry = verificationRetry{} // Clear before publishing so the lander stops acting on it.
	}
	if err := t.blame(ctx, branch, p, nil); err != nil {
		return err
	}
	t.live.mended(p.target)
	if p.early {
		t.live.passedEarly(p)
		fmt.Fprintf(t.out, "%s passed %s early, which counts once it has %s\n", short(p.target), p.stage.Name, p.lacks)
	} else if err := t.pass(ctx, branch, p, shared); err != nil {
		return err
	}
	t.live.state("passed")
	return nil
}

// pass records that a commit passed a stage, and moves its tag there unless that is ahead.
func (t *Trib) pass(ctx context.Context, branch string, p *plan, shared bool) error {
	if p.rollback {
		if err := t.repo.recordRollback(ctx, p.stage, p.target, shared); err != nil {
			return err
		}
		fmt.Fprintf(t.out, "%s passed %s, keeping %s at %s\n", short(p.target), p.stage.Name, p.stage.Tag(), short(p.tagged))
		return nil
	}
	if shared {
		return t.share(ctx, branch, p)
	}
	if err := t.repo.advanceConfidence(ctx, p.stage, p.target, p.tagRaw, false); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "moved %s to %s\n", p.stage.Tag(), short(p.target))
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

func short(commit string) string { return commit[:min(len(commit), 8)] }

func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}
