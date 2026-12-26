package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// DefaultBatch is the ordinary ceiling on requests checked together.
const DefaultBatch = 64

// lander lands work on one branch. It merges everything in line and checks the
// result once. If that fails, it looks for what to hand back with a quick check that failed,
// or else by trying half of the work, and so on.
type lander struct {
	worker *workerReporter
	// recovered are the checks that passed in the watcher before this one.
	recovered map[EvidenceKey]bool
	*Trib
	branch, stage string
	retried       string     // the newest commit when a hotfix that was handed back last had another go
	hotfix, main  string     // the stage this lands hotfixes for and the ref they part from, if it does that
	later         *followers // they find commits to revert too
	report        QueueReport
	loaded        bool
	published     string // the report the remote has
	about         map[RequestID]Request
	newer         map[RequestID]Request // what was handed over while checks run, which about may lack
	below         map[string][]Request  // what each piece of work in line builds on, by commit

	batch       batchPolicy
	batchErrors int           // how often in a row work that was tried together got no answer
	examined    string        // the newest commit, if it fails and the last verified one doesn't
	every       time.Duration // how soon to try again whether a stopped line can start

	// watching ends with Watch, which outlives any turn. It is nil without Watch.
	watching context.Context

	probes []*probe // whether the environment is why some work failed
	probed bell     // rings when one of them has an answer
	// learned is what second tries found out. Checks that run meanwhile use the history, so
	// that has to wait.
	learned []*Trib

	fits   map[string]bool // requests that are known to merge into fitsOn
	fitsOn string

	askStacks, askPulls asking
	pullsKnown          map[RequestID]bool // the requests that the last answer about pull requests covers
	seen                map[string]seenWork

	// These are about the quarantine in the report, while that is open.
	triage      *triage // nil unless it is under way or has an answer
	stopTriage  func()
	triageAfter time.Time
	back        *Request // puts back what triage found, and is the first in line

	risk   risks
	groups *groups // nil unless checking ahead or splitting in parallel

	tidied  time.Time         // when it last looked for landed branches to delete
	refused map[string]string // branches that the remote doesn't let it delete, and where they are

	lifted   string // the end of a pause that it tried to clean up
	unmuted  string // the same of mutes
	unlanded string // who paused landing, if that kept the last work that passed from it

	first   map[string]First    // the branches that go before the others
	clashes map[string][]string // where two pieces of work conflict, by both
}

// restoreQueue claims the queue before reading it so a retiring watcher
// cannot add another verdict. Missing or unreadable reports leave work
// eligible for another try. Even an empty queue needs its first publication.
func (l *lander) restoreQueue(ctx context.Context) error {
	ref := protocol.Queue + l.branch
	names := []string{strings.TrimPrefix(ref, protocol.Root)}
	// A hotfix watcher restores both reports from the same event log.
	if l.hotfix != "" {
		names = append(names, strings.TrimPrefix(protocol.Hotfixes, protocol.Root)+l.hotfix)
	}
	if err := l.events.claim(ctx, names...); err != nil {
		return err
	}
	var previous *QueueReport
	if err := l.events.readClaimed(l.repo, ref, &previous); err == nil && previous != nil {
		l.report = *previous
		data, _ := json.Marshal(l.report)
		l.published = string(data)
	}
	return nil
}

// next lands the oldest work in the queue, or hands it back. It reports whether
// it dealt with any, in which case there may be more.
func (l *lander) next(ctx context.Context, ref string) (busy bool, err error) {
	if !l.loaded {
		// The stage's last report says which checks can't be trusted.
		if config, err := l.repo.config(ref); err == nil {
			if stage, err := config.Stage(l.stage); err == nil {
				l.live.open(l.repo, stage.Name, true)
			}
		}
		if err := l.restoreQueue(ctx); err != nil {
			return false, err
		}
		l.report.Groups = nil
		if s := l.report.Stopped; s != nil {
			s.Next, s.Tries = time.Now(), 0 // this may be another machine
		}
		if l.quarantines {
			if err := l.resume(ref); err != nil {
				return false, err
			}
		} else {
			l.report.Held = nil // nothing would ever let it go
		}
		l.report.Probing = nil // an earlier process did that, so the work is tried again
		l.loaded = true
	}
	l.report.Batch = l.batch.ceiling
	l.report.Checking, l.report.With, l.report.Run = nil, nil, nil
	busy, err = l.step(ctx, ref)
	l.report.Checking, l.report.With, l.report.Run, l.report.Error = nil, nil, nil, ""
	if ctx.Err() != nil {
		// Interrupted, so take back the claim that something is being checked.
		if l.groups != nil {
			for _, r := range l.groups.running {
				l.groups.end(r, RunInterrupted, "")
			}
		}
		l.report.Groups = nil
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	} else if err != nil {
		l.report.Error = err.Error()
	}
	if ctx.Err() == nil && l.groups != nil {
		l.groups.showPrimary()
	}
	published := l.publish(ctx)
	if err == nil && published == nil && ctx.Err() == nil {
		l.tidy(ctx, ref) // even if busy, since a long queue may never be done
	}
	return busy, errors.Join(err, published)
}

func (l *lander) step(ctx context.Context, ref string) (busy bool, err error) {
	head, err := l.repo.commit(ref)
	if err != nil {
		return false, err
	}
	l.tidyMutes(ctx)
	paused, err := l.paused(ctx)
	if err != nil {
		return false, err
	}
	if (l.quarantines || l.reverts) && !paused && l.report.Stopped == nil && head == l.retry.commit && l.examined != head {
		// Before taking a commit out, make sure that it can be to blame. If trib doesn't
		// do that, this can wait until there is work that fails.
		good, err := l.verified(head)
		if err != nil {
			return false, err
		}
		if good != head {
			s, _, err := l.environment(ctx, good, l.stage, nil)
			if err != nil {
				return false, err
			}
			l.examined = head
			if s != nil {
				l.halt(s)
				return false, nil
			}
		}
	}
	if l.report.Stopped != nil {
		if started, err := l.restart(ctx, head); started || err != nil {
			return started, err // verifying the branch comes next
		}
	} else if !paused {
		if l.quarantines {
			if err := l.tend(ctx, head); err != nil {
				return false, err
			}
		}
		if busy, err := l.revert(ctx, ref, head); busy || err != nil || l.report.Stopped != nil {
			return busy, err
		}
	}
	scan, err := l.repo.scan(l.branch, head)
	if err != nil {
		return false, err
	}
	l.cleanRequests(ctx, scan.stale)
	requests := scan.requests
	u, err := l.repo.indexTips(l.branch, head, scan)
	if err != nil {
		return false, err
	}
	l.forgetPlaces(func(branch string) bool { return u.tips[branch] == "" })
	requests = l.line(u, requests)
	if err := l.learn(ctx, head, u, requests); err != nil {
		return false, err
	}
	if err := l.holdBack(u, head, requests); err != nil {
		return false, err
	}
	if l.back != nil {
		requests = append([]Request{*l.back}, requests...)
	}
	if err := l.retryHotfix(head, requests); err != nil {
		return false, err
	}
	if l.hotfix == "" {
		l.askRisk(ctx, head, requests)
	}
	var waiting []Request
	l.about, waiting = l.report.reconcile(requests)
	// A previously suspected child may now be waiting for its parent.
	// It must not keep the parent out of the next batch.
	l.batch.retain(waiting)
	if l.report.Stopped == nil {
		if s, err := l.settle(); err != nil {
			return false, err
		} else if s != nil {
			l.halt(s)
			return false, nil
		}
	}
	l.takeIn()
	if paused {
		return false, l.rest(head, waiting)
	}
	if l.report.Stopped != nil {
		return l.tryNew(ctx, head, waiting)
	}
	if waiting, err = l.available(head, slices.DeleteFunc(waiting, l.risk.pending)); err != nil {
		return false, err
	}
	held := 0
	if q := l.report.Quarantine; q.open() && l.back == nil {
		held = len(q.undecided()) // trib can't tell what to put back on a broken branch
	}
	if l.quarantines && len(waiting)+held > 0 && head == l.retry.commit {
		if busy, err := l.quarantine(ctx, head, len(waiting)+held); busy || err != nil {
			return busy, err
		}
	}
	var work []Request
	grouped := l.groups != nil && l.groups.useful(head, waiting)
	if grouped {
		// The groups start first, since a long line takes a while to look through.
		if work, err = l.groups.choose(head, waiting); err != nil {
			return false, err
		}
		if err := l.refuseConflicts(head, waiting, nil); err != nil {
			return false, err
		}
	} else {
		if l.groups != nil {
			l.groups.drop()
		}
		work = l.report.apart(l.choose(head, waiting))
	}
	if len(work) == 0 {
		return false, nil
	}
	if !grouped {
		if err := l.refuseConflicts(head, waiting, work); err != nil {
			return false, err
		}
	}
	from := l.batch.source(head, work)
	if grouped && from == "" {
		from = l.groups.source(work)
	}
	run := l.newRun(from, head)
	a, err := l.landIn(ctx, run, head, work)
	for err == nil && a.overtaken {
		// Its checks passed, and still count on top of what landed meanwhile.
		var left []Request
		for _, q := range a.work {
			on, err := l.repo.contains(a.head, q.SHA)
			if err != nil {
				return false, err
			}
			if !on {
				left = append(left, q)
				continue
			}
			for sha, below := range l.below {
				l.below[sha] = slices.DeleteFunc(below, func(p Request) bool { return p.SHA == q.SHA })
			}
		}
		conflicts := a.conflicts
		if a, err = l.landIn(ctx, run, a.head, left); err == nil {
			a.conflicts = append(conflicts, a.conflicts...)
		}
	}
	if l.countAttempt(ctx, a, work, err) && err != nil {
		fmt.Fprintf(l.out, "can't land %s: %v\n", describe(work), err)
		return true, nil
	}
	if err != nil {
		return false, err
	}
	for _, v := range a.conflicts {
		if err := l.refuse(v); err != nil {
			return false, err
		}
	}
	if a.landed {
		if l.back != nil && contains(a.work, l.back.SHA) {
			l.endQuarantine(a.commits[slices.IndexFunc(a.work, func(q Request) bool { return q.SHA == l.back.SHA })])
		}
		if grouped && l.groups.ahead && !l.groups.recovering && from == "" {
			l.groups.rememberSize(len(a.work))
		}
		l.batch.accept(a.work)
		l.forgetPlaces(func(branch string) bool {
			return slices.ContainsFunc(a.work, func(q Request) bool { return q.work() == branch })
		})
		return true, nil
	}
	if a.stopped != nil {
		l.halt(a.stopped)
		return false, nil
	}
	if a.why == "" {
		return true, nil // the branch moved or has to be verified first, or nothing was left to try
	}
	if grouped {
		l.groups.recovering = true
		l.groups.record(false)
	}
	if grouped && l.groups.fresh && !a.narrowed && len(a.work) > 1 && len(a.before) == 0 && len(a.suspects) > 0 {
		l.groups.divide(run.ID, a.work, a.suspects, names(a.failed))
		return true, nil
	}
	next, action := l.batch.afterFailedLanding(a)
	switch action {
	case isolateFixes:
		fmt.Fprintf(l.out, "%s is broken at %s, trying one at a time\n", l.branch, short(head))
	case splitBatch:
		fmt.Fprintf(l.out, "%d together failed, trying fewer\n", len(a.work))
		if n := len(next.cleared); n > 0 && a.narrowed {
			fmt.Fprintf(l.out, "%d of them go first\n", n)
		} else if n > 0 {
			fmt.Fprintf(l.out, "%d of them can't be to blame for %s, so they go first\n", n, strings.Join(names(a.failed), ", "))
		}
	case rejectSingle:
		v := Verdict{Request: a.work[0].id(), Time: time.Now(), Why: a.why, Log: a.output, Checks: names(a.failed), Tests: testsOf(a.failed), Run: run.ID}
		if a.probe != nil {
			l.holdFor(a.probe, v)
		} else if err := l.refuse(v); err != nil {
			return false, err
		} else {
			l.noteUnanswered(v.Request, nil)
		}
	}
	l.batch = next
	return true, nil
}

// refuse deals with work that can't land as things are.
func (l *lander) refuse(v Verdict) error {
	if l.back != nil && v.Request == l.back.id() {
		l.notPutBack(v)
		return nil
	}
	if wait, err := l.waitsForQuarantine(v.Request); err != nil {
		return err
	} else if wait {
		fmt.Fprintf(l.out, "%s waits for what is in quarantine: %s\n", short(string(v.Request)), v.Why)
		v.Why += ". It builds on commits that are in quarantine, so it waits until trib has decided about those"
		l.report.Held = append(l.report.Held, v)
		return nil
	}
	l.explainQuarantine(&v)
	if q := l.about[v.Request]; isHotfixBranch(q.Branch) {
		v.Why += q.byHand(l.branch)
	}
	l.handBack(v)
	return nil
}

// refuseConflicts hands back what is in line behind the work that is tried next and
// conflicts with the branch already. Checking that work can take long, and nobody has to
// wait for it to hear about a conflict.
func (l *lander) refuseConflicts(head string, waiting, work []Request) error {
	if l.fitsOn != head {
		l.fits, l.fitsOn = map[string]bool{}, head
	}
	for _, q := range waiting {
		if l.fits[q.SHA] || contains(work, q.SHA) || !l.stands(q, nil) {
			continue
		}
		_, why, err := l.repo.merge(head, q.SHA, l.branch)
		if err != nil {
			fmt.Fprintf(l.out, "can't tell whether %s conflicts with %s: %v\n", short(q.SHA), l.branch, err)
			l.noAnswer(q, head, err) // the others don't have to wait for that
			continue
		}
		if why == "" {
			l.fits[q.SHA] = true
		} else if err := l.refuse(Verdict{Request: q.id(), Time: time.Now(), Why: why + l.restack(q)}); err != nil {
			return err
		}
	}
	return nil
}

func (l *lander) handBack(v Verdict) {
	fmt.Fprintf(l.out, "handed back %s: %s\n", short(string(v.Request)), v.Why)
	l.report.Returned = append(l.report.Returned, v)
	if q := l.about[v.Request]; strings.Contains(v.Why, brokenAnyway) {
		// Ahead of others it would only fail again, and what mends the branch may be waiting.
		l.forgetPlaces(func(branch string) bool { return branch == q.work() })
	} else {
		l.keepPlace(q)
	}
}

// keepPlace lets work that has to change first go on from where it was in line. Otherwise
// what takes long to get right would be behind all that is new, each time.
func (l *lander) keepPlace(q Request) {
	if _, ok := l.report.Places[q.work()]; ok || q.Branch == "" || q.Time.IsZero() {
		return
	}
	places := map[string]time.Time{q.work(): q.Time}
	maps.Copy(places, l.report.Places) // copies of the report share the old one
	l.report.Places = places
}

func (l *lander) forgetPlaces(gone func(branch string) bool) {
	left := map[string]time.Time{}
	for branch, at := range l.report.Places {
		if !gone(branch) {
			left[branch] = at
		}
	}
	l.report.Places = left
}

func contains(work []Request, request string) bool {
	return slices.ContainsFunc(work, func(q Request) bool { return q.SHA == request })
}

// attempt is what came of trying to land some work.
type attempt struct {
	run       Run
	work      []Request // what was merged, in order
	tree      string    // the last of those
	landed    bool
	commits   []string  // the merges that landed it, in order
	conflicts []Verdict // work that can't be merged as it is
	head      string    // where the branch was afterwards, if this didn't land
	overtaken bool      // the checks passed, but other work landed first
	gaveWay   bool      // work that goes first ended this
	// The rest is only there if the merged work can't land. why is about the last of it.
	why    string
	output string
	failed []plannedCheck
	before []string // the failed checks that fail without the work too
	// suspects are those that can be to blame, if there was more than one.
	suspects []Request
	narrowed bool      // whether the quickest check found those, so the rest passes it
	unsure   []Request // unless this is set, about which nothing is known yet
	stopped  *Stop     // set if it isn't about the work at all
	probe    *probe    // finds out whether that is so, unless it is clear
	later    string    // why it has to be tried again, if it wasn't about the work either
}

// A landingPlan pins the base and the tree after each merge. The temporary
// commits used for checking don't yet carry evidence.
type landingPlan struct {
	head         string
	result       *attempt
	trees        []string
	verification *plan
}

// A preparedLanding keeps the checked requests and trees separate from
// the report of the attempt. Only the last merge gets the batch evidence.
type preparedLanding struct {
	clock    landingClock
	owner    *lander
	run      Run
	head     string
	work     []Request
	trees    []string
	trailers []string
}

func (l *lander) land(ctx context.Context, head string, work []Request) (*attempt, error) {
	return l.landIn(ctx, l.newRun("", head), head, work)
}

// landIn is one more go at landing something in a run.
func (l *lander) landIn(ctx context.Context, run Run, head string, work []Request) (*attempt, error) {
	a, began := &attempt{head: head, run: run}, time.Now()
	err := l.tryLanding(ctx, a, work)
	if !a.landed {
		l.failedFor(a, began)
	}
	l.endRun(ctx, a, err)
	return a, err
}

func (l *lander) tryLanding(ctx context.Context, a *attempt, work []Request) error {
	started, head := time.Now(), a.head
	batch, err := l.planLanding(head, work, a)
	if err != nil || batch == nil {
		return err
	}
	defer l.worker.progress("", nil)
	checking := time.Now()
	ready, err := l.prepareLanding(ctx, batch)
	if err != nil || ready == nil {
		return err
	}
	ready.clock = landingClock{start: started, verification: time.Since(checking), checked: l.ranChecks(batch.verification.checks)}
	a.commits, err = ready.apply(ctx)
	a.landed = len(a.commits) > 0
	if !a.landed && err == nil {
		if a.later = l.branch + " or some of the work changed in the meantime"; l.unlanded != "" {
			a.later, l.unlanded = l.unlanded, ""
			l.saveChecks(a, batch.verification.checks) // the pause may outlast this process
			fmt.Fprintf(l.out, "%s has passed and waits, because %s\n", describe(a.work), a.later)
		}
	}
	return err
}

// merging puts work together on a commit of the branch, one piece after another.
type merging struct {
	*lander
	head, tip string
	on        []Request // work that is in the head already, though it hasn't landed
	work      []Request
	trees     []string  // after each of those
	conflicts []Verdict // work that can't be merged with the branch as it is
}

func (m *merging) tree() string {
	if len(m.trees) == 0 {
		return ""
	}
	return m.trees[len(m.trees)-1]
}

// add merges a piece of work, unless that conflicts or what it builds on isn't in there.
func (m *merging) add(q Request) error {
	if !m.stands(q, slices.Concat(m.on, m.work)) {
		return nil
	}
	if m.tip == "" {
		m.tip = m.head
	}
	tree, why, err := m.repo.merge(m.tip, q.SHA, m.branch)
	if err == nil && why != "" && m.tip != m.head {
		// It may be at odds with work that won't land, so it waits its turn.
		if _, why, err = m.repo.merge(m.head, q.SHA, m.branch); why == "" && err == nil {
			return nil
		}
	}
	if err != nil {
		return err
	}
	if why != "" {
		m.conflicts = append(m.conflicts, Verdict{Request: q.id(), Time: time.Now(), Why: why + m.restack(q)})
		return nil
	}
	if m.tip, err = m.repo.commitLanding(tree, m.tip, q, 0, nil); err != nil {
		return err
	}
	m.work, m.trees = append(m.work, q), append(m.trees, tree)
	return nil
}

// planLanding creates Git objects without moving refs. Conflicts and invalid
// configuration go on the attempt even when there's nothing to check.
func (l *lander) planLanding(head string, work []Request, a *attempt) (*landingPlan, error) {
	m := merging{lander: l, head: head}
	for _, q := range work {
		if err := m.add(q); err != nil {
			return nil, err
		}
	}
	tip, trees := m.tip, m.trees
	for i := range m.conflicts {
		m.conflicts[i].Run = a.run.ID
	}
	a.work, a.tree, a.conflicts = m.work, m.tree(), append(a.conflicts, m.conflicts...)
	if len(a.work) == 0 {
		return nil, nil
	}
	fmt.Fprintf(l.out, "landing %s\n", describe(a.work))
	config, err := l.repo.config(a.tree)
	if err != nil {
		a.why = err.Error()
		return nil, nil
	}
	stage, err := l.stageOf(config, head, work[0].skipped)
	if err != nil {
		a.why = err.Error()
		return nil, nil
	}
	if stage.Environment != "" {
		return nil, fmt.Errorf("%s checks what is running, so it can't check work before it lands", stage.Name)
	}
	p, err := l.planCommit(tip, config, stage)
	if err != nil {
		return nil, err
	}
	for i := range p.checks {
		c := &p.checks[i]
		c.telling = len(a.work) == 1 || pinpoints(*c, p.checks)
		c.once = len(a.work) > 1 || l.canWait(a)                          // nothing is handed back for that yet
		c.second = l.canWait(a) && slices.Contains(l.batch.failed, c.key) // it failed among other work
	}
	return &landingPlan{head: head, result: a, trees: trees, verification: p}, nil
}

// prepareLanding records failures and changes of base on the attempt. Neither
// leaves a batch that can be published.
func (l *lander) prepareLanding(ctx context.Context, batch *landingPlan) (*preparedLanding, error) {
	head, p, a := batch.head, batch.verification, batch.result
	tip := p.target
	l.recoverChecks(a, p.checks)
	if slices.ContainsFunc(p.checks, func(c plannedCheck) bool { return c.evidence == "" }) {
		l.report.Checking, l.report.With = &Verdict{Request: a.work[0].id(), Time: time.Now()}, nil
		for _, q := range a.work[1:] {
			l.report.With = append(l.report.With, q.id())
		}
		l.report.Run = &a.run
		if err := l.publish(ctx); err != nil {
			return nil, err
		}
	}
	note := l.noteChecks(a.run, a.work, p)
	checks, stopLooking := l.giveWay(ctx, head, a.work)
	stop := func() string { return head }
	if a.work[0].reverts == "" && l.hotfix == "" {
		stop = l.overtake(ctx, head, tip, p.checks)
	}
	began := time.Now()
	run := l.runLanding
	if a.work[0].reverts != "" {
		run = l.runChecks // it can land if others fail, so all of them have to finish
	}
	trailers, err := run(checks, tip, p.checks, note)
	a.head = stop()
	if ctx.Err() != nil {
		l.saveChecks(a, p.checks)
	}
	if way := stopLooking(); way != "" {
		fmt.Fprintf(l.out, "%s makes way for %s, which goes first\n", describe(a.work), way)
		a.later, a.gaveWay = "it makes way for "+way+", which goes first", true
		return nil, nil
	}
	var f *failure
	if errors.As(err, &f) && f.untold != nil && a.work[0].reverts != "" {
		return nil, f.untold // the check that it is for may be among those
	}
	// A revert has already got its own check to pass. If others were failing before
	// it, they have their own culprits.
	if errors.As(err, &f) && (a.work[0].reverts == "" || !l.knownBroken(head, f.checks)) {
		if l.quarantines && head != l.retry.commit && head != p.tagged && slices.ContainsFunc(f.checks, func(c plannedCheck) bool { return !l.passes(head, c) }) {
			// It may be the branch that is broken. Verifying it comes next, and if it
			// fails, the work can land without what broke it.
			fmt.Fprintf(l.out, "%s failed, so %s has to be verified first\n", describe(a.work), short(head))
			a.failed, a.later = f.checks, fmt.Sprintf("%s failed, and %s has to be verified first", strings.Join(names(f.checks), ", "), short(head))
			return nil, nil
		}
		if a.before, err = l.failBefore(ctx, head, f.checks); err != nil {
			return nil, err
		}
		a.failed = f.checks
		decision := l.batch.afterFailure(a, f.twice)
		if decision.confirm {
			if time.Since(began) > l.patience && l.canWait(a) {
				a.failed, a.output = f.checks, tail(f.output)
				a.why = explain(l.branch, head, f.checks, a.before) + unfinished(f)
				a.probe = l.tryAgain(ctx, a, tip, p.checks, f)
				return nil, nil
			}
			// Nobody should have to look into a fluke.
			fmt.Fprintf(l.out, "%s failed, making sure\n", short(a.work[0].SHA))
			if trailers, f, err = l.confirm(ctx, tip, p.checks, f, note); err != nil {
				return nil, err
			}
			a.failed = nil
			if f != nil {
				if a.before, err = l.failBefore(ctx, head, f.checks); err != nil {
					return nil, err
				}
			}
		}
		if f != nil {
			a.failed, a.output = f.checks, tail(f.output)
			a.why = explain(l.branch, head, f.checks, a.before) + unfinished(f)
			if len(a.work) > 1 && len(a.before) == 0 {
				inputs := batchInputs{head: head, work: a.work, trees: batch.trees, below: l.below}
				var found *finding
				a.suspects, found, err = l.isolate(ctx, inputs, tip, f.checks, p.checks)
				if err != nil {
					return nil, err
				}
				if found != nil {
					l.accuse(a, found)
				}
			}
			if l.hotfix == "" && l.report.Stopped == nil && decision.checkEnvironment {
				a.probe, err = l.suspectEnvironment(ctx, head, f.checks, a.before)
				if a.probe != nil && a.work[0].reverts != "" {
					// Nothing is worth checking before the branch is mended.
					<-a.probe.done
					a.stopped, err = a.probe.stop, a.probe.err
				}
			}
			return nil, err
		}
	} else if err != nil && f == nil {
		return nil, err
	}
	if a.head != head {
		a.overtaken = true
		return nil, nil
	}
	return &preparedLanding{
		owner: l, run: a.run, head: head, work: slices.Clone(a.work),
		trees: batch.trees, trailers: trailers,
	}, nil
}

// confirm runs checks again that failed for some work. They go by themselves, since the
// answer is known once one of them fails again. If they pass, so may the rest, which can
// have been stopped because of them. It returns a failure only if that happened twice.
func (t *Trib) confirm(ctx context.Context, tip string, checks []plannedCheck, f *failure, note func(int, func(*CheckStatus))) ([]string, *failure, error) {
	for {
		var failed []plannedCheck
		var at []int
		for i, c := range checks {
			if slices.Contains(names(f.checks), c.name) {
				c.second = true
				failed, at = append(failed, c), append(at, i)
			}
		}
		skipped := f.unfinished
		_, err := t.runLanding(ctx, tip, failed, func(i int, change func(*CheckStatus)) {
			if note != nil {
				note(at[i], change)
			}
		})
		if errors.As(err, &f) {
			f.unfinished = append(skipped, f.unfinished...)
			return nil, f, nil
		} else if err != nil {
			return nil, nil, err
		}
		trailers, err := t.runLanding(ctx, tip, checks, note)
		if err == nil {
			return trailers, nil, nil
		}
		// Checks that passed don't run again, so this ends, unless one can't be trusted.
		if known := names(f.checks); !errors.As(err, &f) {
			return nil, nil, err
		} else if f.twice || slices.ContainsFunc(f.checks, func(c plannedCheck) bool { return slices.Contains(known, c.name) }) {
			return nil, f, nil
		}
	}
}

// apply rebuilds the checked trees with evidence and lets push revalidate
// the requests. A changed request or base leaves no landed commits.
func (ready *preparedLanding) apply(ctx context.Context) ([]string, error) {
	l, head, work := ready.owner, ready.head, ready.work
	var commits []string
	var err error
	var fixes map[string][]string
	if l.hotfix == "" {
		if fixes, err = l.repo.batchMends(head, work); err != nil {
			return nil, err
		}
	}
	landing := head
	for i, q := range work {
		if len(q.mends) == 0 {
			q.mends = fixes[q.SHA]
		}
		var evidence []string
		if i == len(work)-1 {
			evidence = ready.trailers // it is only about what came of all of them
		}
		if landing, err = l.commitTimed(ready.clock, ready.trees[i], landing, q, len(work), ready.run.ID, evidence); err != nil {
			return nil, err
		}
		commits = append(commits, landing)
	}
	if moved, err := l.push(ctx, head, landing, work...); err != nil || moved {
		return nil, err
	}
	fmt.Fprintf(l.out, "landed %s on %s as %s\n", describe(work), l.branch, short(landing))
	return commits, nil
}

func describe(work []Request) string {
	if len(work) == 1 {
		return fmt.Sprintf("%s from %s: %s", short(work[0].SHA), work[0].Branch, work[0].Title)
	}
	var branches []string
	for _, q := range work {
		branches = append(branches, q.Branch)
	}
	return fmt.Sprintf("%d together (%s)", len(work), strings.Join(branches, ", "))
}

// stageOf returns the stage that work has to pass before it lands.
func (l *lander) stageOf(config *Config, head string, skipped []string) (Stage, error) {
	if l.hotfix != "" {
		rules, err := l.repo.hotfixRules(l.main, l.hotfix, head)
		if err != nil {
			return Stage{}, err
		}
		return rules.before(config, skipped)
	}
	return config.Stage(l.stage)
}

// passes says whether a check is known to pass on a commit of the branch.
func (l *lander) passes(head string, c plannedCheck) bool {
	config, err := l.repo.config(head)
	if err != nil {
		return true
	}
	stage, err := l.stageOf(config, head, nil)
	if err != nil || !config.Used(stage, c.name).Equal(c.Check) {
		return true // whatever brought the check is what fails it
	}
	if l.live.distrusts(c.name) {
		return false
	}
	p, err := l.planCommit(head, config, stage)
	return err == nil && !slices.ContainsFunc(p.checks, func(b plannedCheck) bool {
		return b.name == c.name && l.doubts(b)
	}) && (p.tagged == head || slices.ContainsFunc(p.checks, func(b plannedCheck) bool {
		return b.name == c.name && (b.evidence != "" || l.didPass(b))
	}))
}

// failBefore returns those of the failed checks that a branch fails without the work
// that was merged into it.
func (l *lander) failBefore(ctx context.Context, head string, failed []plannedCheck) (before []string, err error) {
	for _, c := range failed {
		// Nothing stops the line for hotfixes if the environment is down, so for those this
		// has to tell, whatever passed before.
		if l.hotfix == "" && l.passes(head, c) {
			continue
		}
		if !l.knownBroken(head, []plannedCheck{c}) {
			job, err := l.job(ctx, c, head)
			if err != nil {
				return nil, err
			}
			res, err := l.runForgiving(ctx, l.backend, c, job, discard{})
			if err != nil {
				return nil, err
			}
			if res.Passed {
				continue
			}
		}
		before = append(before, c.name)
	}
	return before, nil
}

func names(checks []plannedCheck) (found []string) {
	for _, c := range checks {
		found = append(found, c.name)
	}
	return found
}

// brokenAnyway is what explain says if the work isn't to blame, or not alone.
const brokenAnyway = "fails without this work too"

// explain says why failing checks stop some work from landing. When a branch is
// already broken, that isn't the fault of the work that comes next.
func explain(branch, head string, failed []plannedCheck, before []string) string {
	why := fmt.Sprintf("%s failed once merged with %s at %s", strings.Join(namesWithTests(failed), ", "), branch, short(head))
	if len(before) > 0 {
		why += fmt.Sprintf(", where %s %s", strings.Join(before, ", "), brokenAnyway)
	}
	return why + overdue(failed)
}

// share writes down what a report changes, together with what is alongside. If it must, a
// report that is no longer for this trib watch to write keeps that from getting there.
func (l *lander) share(ctx context.Context, report string, with git.Transaction, must bool) error {
	if l.events == nil {
		l.events = newRecorder(l.repo, l.branch)
	}
	var events []Event
	if report != l.published {
		var was, now QueueReport
		json.Unmarshal([]byte(l.published), &was)
		json.Unmarshal([]byte(report), &now)
		events = queueEvents(&was, &now, func(kind EventKind, request RequestID) Event {
			q, ok := l.about[request]
			if !ok {
				q = l.newer[request]
			}
			return Event{Kind: kind, Commit: q.SHA, Branch: q.Branch, Title: q.Title, By: q.Author}
		})
		events = changing(events, strings.TrimPrefix(protocol.Queue, protocol.Root)+l.branch, []byte(report))
		for i := range events {
			events[i].must = must
		}
	}
	if err := l.events.flush(ctx, with, events...); err != nil {
		return err
	}
	l.published = report
	l.page.found(events)
	l.page.tell()
	return nil
}

// noteChecks writes down how the checks of some work are getting on.
func (l *lander) noteChecks(run Run, work []Request, p *plan) func(int, func(*CheckStatus)) {
	return l.noteRun(run, work, p, func(checks []CheckStatus) { l.worker.progress(work[0].id(), checks) })
}

// noteRun is that for a run that may be beside what is landing. It passes on how all of
// them are doing.
func (l *lander) noteRun(run Run, work []Request, p *plan, progress func([]CheckStatus)) func(int, func(*CheckStatus)) {
	checks := checkStatuses(p.checks)
	record := func(was, now CheckStatus) {
		if e, ok := checkEvent(was, now); ok {
			q := work[0]
			e.Stage, e.Commit, e.Branch, e.Title, e.Among, e.Run = p.stage.Name, q.SHA, q.Branch, q.Title, len(work), run.ID
			l.events.record(e)
		}
	}
	// If none has to run, the stage says the same about the commit that lands.
	some := slices.ContainsFunc(p.checks, func(c plannedCheck) bool { return c.evidence == "" })
	for i := range checks {
		checks[i].TypicalSeconds = p.checks[i].typical
		if some {
			record(CheckStatus{}, checks[i])
		}
	}
	var mu sync.Mutex
	return func(i int, change func(*CheckStatus)) {
		mu.Lock()
		defer mu.Unlock()
		was := checks[i]
		change(&checks[i])
		progress(checks)
		record(was, checks[i])
	}
}

// publish shares the report if it changed.
func (l *lander) publish(ctx context.Context) error {
	data, err := json.Marshal(l.report)
	if err != nil {
		return err
	}
	if string(data) == l.published {
		return nil
	}
	return l.share(ctx, string(data), nil, false)
}

// tail keeps the end of a check's output, which is where most tools say what went
// wrong. The rest is in the log of whatever ran it.
func tail(output string) string {
	const most = 8 << 10
	if len(output) > most {
		output = "[...]\n" + output[len(output)-most:]
	}
	return strings.ToValidUTF8(output, "?")
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// lasting returns the context for what goes on after a turn.
func (l *lander) lasting(turn context.Context) context.Context {
	if l.watching != nil {
		return l.watching
	}
	return turn
}
