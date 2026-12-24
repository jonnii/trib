package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Older clients hand work over with a trailer on the branch tip.
const requestTrailer = "Trib-Land"

// landedTrailer is in the merge that landed some work. It says which request that
// was and how long it waited.
const landedTrailer = "Trib-Landed"

const (
	// branchRefs is where trib keeps its copy of the remote's branches, so that
	// it leaves the ones people see alone.
	branchRefs = tribRefs + "branches/"
	// queueRefs holds one QueueReport for each branch that work lands on.
	queueRefs = tribRefs + "queue/"
)

var (
	ErrReturned = errors.New("the work was handed back")
	ErrWaiting  = errors.New("the work hasn't landed yet")
)

// Request is work that was handed over and hasn't landed.
type Request struct {
	Stack     *StackSummary `json:"stack,omitempty"`
	OnSource  string        `json:"onSource,omitempty"`
	Next      string        `json:"next,omitempty"`      // how to unblock this request
	BlockedBy string        `json:"blockedBy,omitempty"` // parent preventing this request from landing
	Restack   bool          `json:"restack,omitempty"`   // request still includes a superseded parent
	SHA       string        `json:"sha"`
	Branch    string        `json:"branch"`
	Title     string        `json:"title"`
	Author    string        `json:"author"`
	Time      time.Time     `json:"time"` // when it was handed over
	// State is waiting, checking, held or returned. Held work waits for something it
	// builds on: a branch, or commits that trib hasn't decided about. Returned work is no longer in line.
	State string    `json:"state"`
	Since time.Time `json:"since"`            // when that state began
	On    string    `json:"on,omitempty"`     // the branch it is stacked on, if that hasn't landed either
	Why   string    `json:"why,omitempty"`    // what has to change before it can land
	Log   string    `json:"output,omitempty"` // the end of what the failing checks printed
	// Checks are the ones that failed, if it was handed back for that.
	Checks []string `json:"checks,omitempty"`
	Pull   *Pull    `json:"pull,omitempty"`
	Extent

	marker, markerRef string // request ref object, separate from the work at SHA, and where it is
	email             string
	reverts           string // the commit that this takes out again, if trib made it to do that
	// restores are the commits that this puts back, if trib made it to do that.
	restores []string
	// mends are the hotfixes that this brings to the branch in some form.
	mends []string
	// skipped and why are about the checks that this goes without, if it is a hotfix itself.
	skipped []string
	why     string
}

// Landing is work that landed.
type Landing struct {
	Commit  string    `json:"commit"`
	Request string    `json:"request"`
	Branch  string    `json:"branch"`
	Title   string    `json:"title"`
	Time    time.Time `json:"time"`
	Waited  float64   `json:"waited"` // seconds since it was handed over, checks included
	// Together is how many pieces of work landed on the same checks, this one included.
	Together int `json:"together"`
}

// Queue is the work on its way to a branch.
type Queue struct {
	Worker     *Worker     `json:"worker,omitempty"`
	Branches   []Branch    `json:"branches"`             // not handed over yet, newest first
	Requests   []Request   `json:"requests"`             // in the order they land
	Landed     []Landing   `json:"landed"`               // newest first
	Error      string      `json:"error,omitempty"`      // why nothing can land
	Stopped    *Stop       `json:"stopped,omitempty"`    // why nothing lands for now, if the environment is to blame
	Quarantine *Quarantine `json:"quarantine,omitempty"` // the last one, while there is something to say about it
	// Stacks is where trib learned what builds on what, if not from the commits.
	Stacks *StackSource `json:"stacks,omitempty"`
	Forge  *ForgeSource `json:"forge,omitempty"` // the same for pull requests
	// Together is the most that lands on one run of the checks.
	Together int `json:"together"`

	unlanded *unlanded
}

// QueueReport is what the machine landing work last said about it. Work is known
// by its request, so handing it over again starts afresh.
type QueueReport struct {
	Interrupted     *interruptedBatch `json:"interrupted,omitempty"`
	RequestRefs     bool              `json:"request_refs,omitempty"`     // the worker understands request refs
	RequestBranches bool              `json:"request_branches,omitempty"` // and the ones that are branches
	Checking        *Verdict          `json:"checking,omitempty"`         // the first of the work being checked
	With            []string          `json:"with,omitempty"`             // the requests being checked along with it
	Returned        []Verdict         `json:"returned,omitempty"`
	Held            []Verdict         `json:"held,omitempty"`
	Behind          []Verdict         `json:"behind,omitempty"` // held for a branch below it, or for an approval
	Pulls           *Pulls            `json:"pulls,omitempty"`
	Stacks          *Stacks           `json:"stacks,omitempty"`
	Stopped         *Stop             `json:"stopped,omitempty"`
	Quarantine      *Quarantine       `json:"quarantine,omitempty"`
	Error           string            `json:"error,omitempty"`
}

type Verdict struct {
	BlockedBy string    `json:"blockedBy,omitempty"`
	Base      string    `json:"base,omitempty"` // observed parent commit included in this request
	Restack   bool      `json:"restack,omitempty"`
	Request   string    `json:"request"`
	Time      time.Time `json:"time"`
	Why       string    `json:"why,omitempty"`
	Log       string    `json:"output,omitempty"`
	Checks    []string  `json:"checks,omitempty"`
	Refused   bool      `json:"refused,omitempty"` // someone asked for changes to it
}

// landings lists what recently landed on a branch, newest first. If request isn't
// empty, it only looks for that.
func (r Repo) landings(ref, request string, n int) ([]Landing, error) {
	pattern := "^" + landedTrailer + ": "
	if request != "" {
		pattern += ".* request=" + request
	}
	out, err := r.git("log", "--first-parent", fmt.Sprint("--max-count=", n), "--grep="+pattern, "-z",
		"--format=%H%n%cI%n%(trailers:key="+landedTrailer+",valueonly,separator=%x2C)%n%b", ref)
	if err != nil || out == "" {
		return nil, err
	}
	var found []Landing
	for entry := range strings.SplitSeq(strings.TrimSuffix(out, "\x00"), "\x00") {
		f := strings.SplitN(entry, "\n", 4)
		if len(f) != 4 {
			return nil, fmt.Errorf("unexpected output from git log: %q", entry)
		}
		l := Landing{Commit: f[0], Together: 1}
		l.Time, _ = time.Parse(time.RFC3339, f[1])
		l.Title, _, _ = strings.Cut(f[3], "\n")
		l.read(f[2])
		if l.Request != "" {
			found = append(found, l)
		}
	}
	return found, nil
}

// read takes in what a landed trailer says.
func (l *Landing) read(trailer string) {
	for i, field := range strings.Fields(trailer) {
		name, value, _ := strings.Cut(field, "=")
		switch {
		case i == 0:
			l.Branch = field
		case name == "request":
			l.Request = value
		case name == "waited":
			waited, _ := time.ParseDuration(value)
			l.Waited = waited.Seconds()
		case name == "together":
			if n, err := strconv.Atoi(value); err == nil {
				l.Together = n
			}
		}
	}
}

// queue combines what the branches ask for with what the lander said about it.
func (t *Trib) queue(branch, head string) (*Queue, error) {
	return t.readQueue(branch, head, true)
}

// A waiting client needs the same order, verdicts and instructions as status,
// but never displays past landings or a catalogue of unfinished branches.
func (t *Trib) readQueue(branch, head string, details bool) (*Queue, error) {
	requests, err := t.repo.requests(branch, head)
	if err != nil {
		return nil, err
	}
	u, err := t.repo.unlanded(branch, head, requests)
	if err != nil {
		return nil, err
	}
	requests = u.inOrder(requests)
	var rep QueueReport
	if err := t.repo.readReport(queueRefs+branch, &rep); err != nil {
		return nil, err
	}
	for i := range requests {
		q := &requests[i]
		if v := verdict(rep.Returned, q.id()); v != nil {
			q.State, q.Since, q.Why, q.Log, q.Checks = "returned", v.Time, v.Why, v.Log, v.Checks
		} else if v := verdict(rep.Held, q.id()); v != nil {
			q.State, q.Since, q.Why, q.Log = "held", v.Time, v.Why, v.Log
		} else if v := verdict(rep.Behind, q.id()); v != nil {
			q.State, q.Since, q.Why = "held", v.Time, v.Why
			q.BlockedBy, q.Restack = v.BlockedBy, v.Restack
			if v.Refused {
				q.State = "returned"
			}
		} else if rep.Checking != nil && (rep.Checking.Request == q.id() || slices.Contains(rep.With, q.id())) {
			q.State, q.Since = "checking", rep.Checking.Time
		}
	}
	worker := t.repo.workerStatus(branch, rep.Checking, requests...)
	q := &Queue{Worker: worker, Stopped: rep.Stopped, Requests: requests, Error: rep.Error, Together: maxTogether, unlanded: u}
	for i := range requests {
		if details {
			requests[i].On, requests[i].OnSource = u.on(requests[i].Branch, rep.Stacks)
		} else if requests[i].State != "held" && requests[i].State != "returned" {
			continue
		}
		if requests[i].Pull, err = t.repo.pull(rep.Pulls, requests[i].Branch, requests[i].SHA); err == nil && requests[i].Pull == nil {
			requests[i].Pull, err = t.repo.closed(rep.Pulls, requests[i].Branch, requests[i].SHA)
		}
		if err != nil {
			return nil, err
		}
	}
	q.nextSteps(branch)
	if !details {
		return q, nil
	}
	observer := lander{Trib: t, branch: branch, report: rep}
	for i, r := range requests {
		if !r.consolidated() {
			continue
		}
		var summary StackSummary
		if _, err := observer.inspectStack(u, head, r, &summary); err == nil && len(summary.Members) > 0 {
			requests[i].Stack = &summary
		}
	}
	if q.Landed, err = t.repo.landings(head, "", keepTimings); err != nil {
		return nil, err
	}
	asksForReview := func(branch string) bool {
		if rep.Pulls == nil {
			return false
		}
		pull, open := rep.Pulls.Open[branch]
		return open && !pull.Draft
	}
	if q.Branches, err = t.repo.branches(u, head, asksForReview); err != nil {
		return nil, err
	}
	for i := range q.Branches {
		q.Branches[i].On, q.Branches[i].OnSource = u.on(q.Branches[i].Name, rep.Stacks)
		if q.Branches[i].Pull, err = t.repo.pull(rep.Pulls, q.Branches[i].Name, q.Branches[i].SHA); err == nil && q.Branches[i].Pull == nil {
			q.Branches[i].Pull, err = t.repo.closed(rep.Pulls, q.Branches[i].Name, q.Branches[i].SHA)
			if b := q.Branches[i]; b.Pull != nil && b.Started != nil && b.Started.After(*b.Pull.Ended) {
				q.Branches[i].Pull = nil // somebody has begun again
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if rep.Stacks != nil {
		q.Stacks = &rep.Stacks.StackSource
	}
	if rep.Pulls != nil {
		q.Forge = &rep.Pulls.ForgeSource
	}
	if f := rep.Quarantine; f.open() || f != nil && len(f.Out) > 0 && time.Since(*f.Ended) < showQuarantine {
		q.Quarantine = f
	}
	return q, nil
}

func verdict(among []Verdict, request string) *Verdict {
	i := slices.IndexFunc(among, func(v Verdict) bool { return v.Request == request })
	if i < 0 {
		return nil
	}
	return &among[i]
}

// maxTogether is the most work that lands on the same checks.
const maxTogether = 32

// lander lands work on one branch. It merges everything in line and checks the
// result once. If that fails, it halves the work until it has found what to hand back.
type lander struct {
	worker *workerReporter
	*Trib
	branch, stage string
	retried       string     // the newest commit when a hotfix that was handed back last had another go
	hotfix, main  string     // the stage this lands hotfixes for and the ref they part from, if it does that
	later         *followers // they find commits to revert too
	report        QueueReport
	loaded        bool
	published     string // the report the remote has
	about         map[string]Request

	most     int           // how much work to try at once
	landed   int           // how much landed since some was last handed back
	suspects []string      // requests that failed together
	doubted  string        // the files they failed with
	broken   string        // the newest commit, if it fails without any more work
	examined string        // the newest commit, if it fails and the last verified one doesn't
	every    time.Duration // how soon to try again whether a stopped line can start

	fits   map[string]bool // requests that are known to merge into fitsOn
	fitsOn string

	askStacks, askPulls asking
	pullsKnown          map[string]bool // the requests that the last answer about pull requests covers
	seen                map[string]seenWork

	// These are about the quarantine in the report, while that is open.
	triage      *triage // nil unless it is under way or has an answer
	stopTriage  func()
	triageAfter time.Time
	back        *Request // puts back what triage found, and is the first in line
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
		// Remember what an earlier process handed back. If its report can't be
		// read, the worst that happens is that the work is tried again.
		l.repo.readReport(queueRefs+l.branch, &l.report)
		data, _ := json.Marshal(l.report)
		l.published = string(data)
		l.report.RequestRefs, l.report.RequestBranches = true, true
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
		l.loaded = true
	}
	busy, err = l.step(ctx, ref)
	l.report.Checking, l.report.With, l.report.Error = nil, nil, ""
	if ctx.Err() != nil {
		// Interrupted, so take back the claim that something is being checked.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	} else if err != nil {
		l.report.Error = err.Error()
	}
	return busy, errors.Join(err, l.publish(ctx))
}

func (l *lander) step(ctx context.Context, ref string) (busy bool, err error) {
	head, err := l.repo.commit(ref)
	if err != nil {
		return false, err
	}
	if (l.quarantines || l.reverts) && l.report.Stopped == nil && head == l.failed && l.examined != head {
		// Before taking a commit out, make sure that it can be to blame. If trib doesn't
		// do that, this can wait until there is work that fails.
		good, err := l.verified(head)
		if err != nil {
			return false, err
		}
		if good != head {
			s, err := l.environment(ctx, good, nil)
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
	} else {
		if l.quarantines {
			if err := l.tend(ctx, head); err != nil {
				return false, err
			}
		}
		if busy, err := l.revert(ctx, ref, head); busy || err != nil || l.report.Stopped != nil {
			return busy, err
		}
	}
	requests, stale, err := l.repo.scan(l.branch, head)
	if err != nil {
		return false, err
	}
	l.cleanRequests(ctx, stale)
	u, err := l.repo.unlanded(l.branch, head, requests)
	if err != nil {
		return false, err
	}
	requests = u.inOrder(requests)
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
	// Forget work that has landed, or that has been changed since.
	gone := func(request string) bool {
		return !slices.ContainsFunc(requests, func(q Request) bool { return q.id() == request })
	}
	l.report.Returned = slices.DeleteFunc(l.report.Returned, func(v Verdict) bool { return gone(v.Request) })
	l.report.Held = slices.DeleteFunc(l.report.Held, func(v Verdict) bool { return gone(v.Request) })

	l.about = map[string]Request{}
	for _, q := range requests {
		l.about[q.id()] = q
	}
	waiting := slices.DeleteFunc(requests, func(q Request) bool {
		return verdict(l.report.Returned, q.id()) != nil || verdict(l.report.Held, q.id()) != nil ||
			verdict(l.report.Behind, q.id()) != nil
	})
	// A previously suspected child may now be waiting for its parent.
	// It must not keep the parent out of the next batch.
	l.suspects = slices.DeleteFunc(l.suspects, func(sha string) bool { return !contains(waiting, sha) })
	if l.report.Stopped != nil {
		return l.tryNew(ctx, head, waiting)
	}
	held := 0
	if q := l.report.Quarantine; q.open() && l.back == nil {
		held = len(q.undecided()) // trib can't tell what to put back on a broken branch
	}
	if l.quarantines && len(waiting)+held > 0 && head == l.failed {
		if busy, err := l.quarantine(ctx, head, len(waiting)+held); busy || err != nil {
			return busy, err
		}
	}
	work := l.choose(head, slices.Clone(waiting)) // it changes what it gets
	if len(work) == 0 {
		return false, nil
	}
	if err := l.refuseConflicts(head, waiting, work); err != nil {
		return false, err
	}
	a, err := l.land(ctx, head, work)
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
			}
		}
		conflicts := a.conflicts
		if a, err = l.land(ctx, a.head, left); err == nil {
			a.conflicts = append(conflicts, a.conflicts...)
		}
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
		l.landed += len(a.work)
		l.suspects = slices.DeleteFunc(l.suspects, func(request string) bool { return contains(a.work, request) })
		if len(l.suspects) == 0 {
			l.most = min(l.most*2, maxTogether)
		}
		return true, nil
	}
	if a.stopped != nil {
		l.halt(a.stopped)
		return false, nil
	}
	if a.why == "" {
		return true, nil // the branch moved or has to be verified first, or nothing was left to try
	}
	if len(a.work) > 1 && len(a.before) == len(a.failed) && len(a.before) > 0 {
		// Only work that mends the branch can land, and what comes with it could
		// hide that. So try each on its own.
		fmt.Fprintf(l.out, "%s is broken at %s, trying one at a time\n", l.branch, short(head))
		l.broken, l.suspects = a.head, nil
		return true, nil
	}
	if len(a.work) > 1 {
		fmt.Fprintf(l.out, "%d together failed, trying fewer\n", len(a.work))
		l.suspects, l.doubted = nil, a.tree
		for _, q := range a.work {
			l.suspects = append(l.suspects, q.SHA)
		}
		return true, nil
	}
	if err := l.refuse(Verdict{Request: a.work[0].id(), Time: time.Now(), Why: a.why, Log: a.output, Checks: names(a.failed)}); err != nil {
		return false, err
	}
	l.suspects = nil
	if len(a.before) == 0 {
		// If work fails often, trying a lot at once mostly tells that it failed.
		l.most, l.landed = min(max(2, l.landed*2), maxTogether), 0
	}
	return true, nil
}

// refuse deals with work that can't land as things are.
func (l *lander) refuse(v Verdict) error {
	if l.back != nil && v.Request == l.back.SHA {
		l.notPutBack(v)
		return nil
	}
	if wait, err := l.waitsForQuarantine(v.Request); err != nil {
		return err
	} else if wait {
		fmt.Fprintf(l.out, "%s waits for what is in quarantine: %s\n", short(v.Request), v.Why)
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
		if l.fits[q.SHA] || contains(work, q.SHA) {
			continue
		}
		_, why, err := l.repo.merge(head, q.SHA, l.branch)
		if err != nil {
			return err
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
	fmt.Fprintf(l.out, "handed back %s: %s\n", short(v.Request), v.Why)
	l.report.Returned = append(l.report.Returned, v)
}

func contains(work []Request, request string) bool {
	return slices.ContainsFunc(work, func(q Request) bool { return q.SHA == request })
}

// choose picks what to try next from the work in line.
func (l *lander) choose(head string, waiting []Request) []Request {
	if l.most == 0 {
		l.most = maxTogether
	}
	if l.broken == head {
		return waiting[:min(len(waiting), 1)]
	}
	if len(l.suspects) > 0 {
		// These failed, but the first half of them may not.
		n := max(1, len(l.suspects)/2)
		return slices.DeleteFunc(waiting, func(q Request) bool { return !slices.Contains(l.suspects[:n], q.SHA) })
	}
	return waiting[:min(len(waiting), l.most)]
}

// attempt is what came of trying to land some work.
type attempt struct {
	work      []Request // what was merged, in order
	trees     []string  // the files after each of them
	tree      string    // the last of those
	landed    bool
	commits   []string  // the merges that landed it, in order
	conflicts []Verdict // work that can't be merged as it is
	head      string    // where the branch was afterwards, if this didn't land
	overtaken bool      // the checks passed, but other work landed first
	// The rest is only there if the merged work can't land. why is about the last of it.
	why     string
	output  string
	failed  []plannedCheck
	before  []string // the failed checks that fail without the work too
	stopped *Stop    // set if it isn't about the work at all
}

// land merges work into the branch, if the result passes the stage's checks.
func (l *lander) land(ctx context.Context, head string, work []Request) (a *attempt, err error) {
	a = &attempt{head: head}
	tip := head
	for _, q := range work {
		tree, why, err := l.repo.merge(tip, q.SHA, l.branch)
		if err == nil && why != "" && tip != head {
			// It may be at odds with work that won't land, so it waits its turn.
			if _, why, err = l.repo.merge(head, q.SHA, l.branch); why == "" && err == nil {
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		if why != "" {
			a.conflicts = append(a.conflicts, Verdict{Request: q.id(), Time: time.Now(), Why: why + l.restack(q)})
			continue
		}
		if tip, err = l.repo.commitLanding(tree, tip, q, 0, nil); err != nil {
			return nil, err
		}
		a.work, a.trees, a.tree = append(a.work, q), append(a.trees, tree), tree
	}
	if len(a.work) == 0 {
		return a, nil
	}
	fmt.Fprintf(l.out, "landing %s\n", describe(a.work))
	config, err := l.repo.config(a.tree)
	if err != nil {
		a.why = err.Error()
		return a, nil
	}
	stage, err := l.stageOf(config, work[0].skipped)
	if err != nil {
		a.why = err.Error()
		return a, nil
	}
	if stage.Environment != "" {
		return nil, fmt.Errorf("%s checks what is running, so it can't check work before it lands", stage.Name)
	}
	p, err := l.planCommit(tip, config, stage)
	if err != nil {
		return nil, err
	}
	for i := range p.checks {
		p.checks[i].once = len(a.work) > 1 // nothing is handed back for that yet
	}
	l.recoverChecks(a, p.checks)
	if slices.ContainsFunc(p.checks, func(c plannedCheck) bool { return c.evidence == "" }) {
		l.report.Checking, l.report.With = &Verdict{Request: a.work[0].id(), Time: time.Now()}, nil
		for _, q := range a.work[1:] {
			l.report.With = append(l.report.With, q.id())
		}
		if err := l.publish(ctx); err != nil {
			return nil, err
		}
	}
	note := l.noteChecks(a.work, p)
	defer l.worker.progress("", nil)
	stop := func() string { return head }
	if a.work[0].reverts == "" && l.hotfix == "" {
		stop = l.overtake(ctx, head, tip, p.checks)
	}
	trailers, err := l.runChecks(ctx, tip, p.checks, note)
	a.head = stop()
	if ctx.Err() != nil {
		l.saveChecks(a, p.checks)
	}
	var f *failure
	// A revert has already got its own check to pass. If others were failing before
	// it, they have their own culprits.
	if errors.As(err, &f) && !(a.work[0].reverts != "" && l.knownBroken(head, f.checks)) {
		if l.quarantines && head != l.failed && head != p.tagged && slices.ContainsFunc(f.checks, func(c plannedCheck) bool { return !l.passes(head, c) }) {
			// It may be the branch that is broken. Verifying it comes next, and if it
			// fails, the work can land without what broke it.
			fmt.Fprintf(l.out, "%s failed, so %s has to be verified first\n", describe(a.work), short(head))
			return a, nil
		}
		if a.before, err = l.failBefore(ctx, head, f.checks); err != nil {
			return nil, err
		}
		if len(a.work) == 1 && len(a.before) == 0 && !f.twice && a.tree != l.doubted {
			// Nobody should have to look into a fluke.
			fmt.Fprintf(l.out, "%s failed, making sure\n", short(a.work[0].SHA))
			if trailers, err = l.runChecks(ctx, tip, p.checks, note); err == nil {
				f = nil
			} else if !errors.As(err, &f) {
				return nil, err
			}
		}
		if f != nil {
			a.failed, a.output = f.checks, tail(f.output)
			a.why = explain(l.branch, head, f.checks, a.before)
			if l.hotfix == "" && l.report.Stopped == nil && (len(a.work) == 1 || len(a.before) > 0) {
				a.stopped, err = l.suspectEnvironment(ctx, head, f.checks, a.before)
			}
			return a, err
		}
	} else if err != nil && f == nil {
		return nil, err
	}
	if a.head != head {
		a.overtaken = true
		return a, nil
	}
	landing := head
	for i, q := range a.work {
		if l.hotfix == "" && len(q.mends) == 0 {
			if q.mends, err = l.repo.mends(head, q.SHA); err != nil {
				return nil, err
			}
		}
		var evidence []string
		if i == len(a.work)-1 {
			evidence = trailers // it is only about what came of all of them
		}
		if landing, err = l.repo.commitLanding(a.trees[i], landing, q, len(a.work), evidence); err != nil {
			return nil, err
		}
		a.commits = append(a.commits, landing)
	}
	if moved, err := l.push(ctx, head, landing, a.work...); err != nil || moved {
		return a, err
	}
	a.landed = true
	fmt.Fprintf(l.out, "landed %s on %s as %s\n", describe(a.work), l.branch, short(landing))
	return a, nil
}

// push moves the branch on from head to a commit that follows it, unless someone else
// moved it first. The report that this ends the checking goes along with it.
func (l *lander) push(ctx context.Context, head, commit string, work ...Request) (moved bool, err error) {
	if ok, err := l.recheck(ctx, head, work); !ok || err != nil {
		return !ok, err
	}
	if l.hotfix != "" {
		if moved, err := l.movedOn(ctx, head); moved || err != nil {
			return moved, err
		}
	}
	done := l.report
	// An overtaking push lands unrelated work while this batch still runs.
	if done.Checking == nil || slices.ContainsFunc(work, func(q Request) bool { return q.id() == done.Checking.Request }) {
		done.Checking, done.With = nil, nil
	}
	done.Error = ""
	data, err := json.Marshal(done)
	if err != nil {
		return false, err
	}
	leases, deletes, changed, err := l.guardRequests(ctx, work)
	if changed || err != nil {
		return changed, err
	}
	updates := fmt.Sprintf("update %s%s %s\n", branchRefs, l.branch, commit)
	if l.hotfix == "" {
		updates += fmt.Sprintf("update refs/remotes/%s/%s %s\n", remoteName, l.branch, commit)
	}
	pushErr := l.share(ctx, string(data), alongside{
		leases: leases,
		// This isn't forced, so it can only add to the branch.
		refs:    append([]string{commit + ":refs/heads/" + l.branch}, deletes...),
		updates: updates,
	})
	if pushErr != nil {
		if err := l.repo.fetch(ctx, l.branch); err != nil {
			return false, errors.Join(pushErr, err)
		}
		now, err := l.repo.newest(l.branch)
		if err != nil {
			return false, err
		}
		if now == head {
			return false, pushErr // the branch didn't move, so that isn't the reason
		}
		if on, err := l.repo.contains(now, commit); err != nil {
			return false, err
		} else if on {
			l.published = string(data)
			return false, nil // it got there, and only the answer was lost
		}
		fmt.Fprintf(l.out, "%s moved in the meantime, trying again\n", l.branch)
		return true, nil
	}
	return false, nil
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
func (l *lander) stageOf(config *Config, skipped []string) (Stage, error) {
	if l.hotfix != "" {
		return hotfixStage(config, l.hotfix, skipped)
	}
	return config.Stage(l.stage)
}

// passes says whether a check is known to pass on a commit of the branch.
func (l *lander) passes(head string, c plannedCheck) bool {
	config, err := l.repo.config(head)
	if err != nil || !config.Checks[c.name].Equal(c.Check) {
		return true // whatever brought the check is what fails it
	}
	stage, err := l.stageOf(config, nil)
	if err != nil {
		return true
	}
	if l.live.distrusts(c.name) {
		return false
	}
	p, err := l.planCommit(head, config, stage)
	return err == nil && (p.tagged == head || slices.ContainsFunc(p.checks, func(b plannedCheck) bool {
		return b.name == c.name && (b.evidence != "" || l.passed[b.key] > 0)
	}))
}

// failBefore returns those of the failed checks that a branch fails without the work
// that was merged into it.
func (l *lander) failBefore(ctx context.Context, head string, failed []plannedCheck) (before []string, err error) {
	for _, c := range failed {
		if l.passes(head, c) {
			continue
		}
		if !l.knownBroken(head, []plannedCheck{c}) {
			job, err := l.job(c, head)
			if err != nil {
				return nil, err
			}
			res, err := l.backend.Run(ctx, job, discard{})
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
	why := fmt.Sprintf("%s failed once merged with %s at %s", strings.Join(names(failed), ", "), branch, short(head))
	if len(before) > 0 {
		why += fmt.Sprintf(", where %s %s", strings.Join(before, ", "), brokenAnyway)
	}
	return why
}

// share writes down what a report changes, together with what is alongside.
func (l *lander) share(ctx context.Context, report string, with alongside) error {
	if l.events == nil {
		l.events = newRecorder(l.repo, l.branch)
	}
	var events []Event
	if report != l.published {
		var was, now QueueReport
		json.Unmarshal([]byte(l.published), &was)
		json.Unmarshal([]byte(report), &now)
		events = queueEvents(&was, &now, func(kind, request string) Event {
			q := l.about[request]
			return Event{Kind: kind, Commit: q.SHA, Branch: q.Branch, Title: q.Title, By: q.Author}
		})
		events = changing(events, strings.TrimPrefix(queueRefs, tribRefs)+l.branch, []byte(report))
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
func (l *lander) noteChecks(work []Request, p *plan) func(int, func(*CheckStatus)) {
	checks := checkStatuses(p.checks)
	for i := range checks {
		checks[i].TypicalSeconds = typicalDuration(checks[i].Name, p.timings)
	}
	var mu sync.Mutex
	return func(i int, change func(*CheckStatus)) {
		mu.Lock()
		defer mu.Unlock()
		was := checks[i]
		change(&checks[i])
		l.worker.progress(work[0].id(), checks)
		if e, ok := checkEvent(was, checks[i]); ok {
			q := work[0]
			e.Stage, e.Commit, e.Branch, e.Title, e.Among = p.stage.Name, q.SHA, q.Branch, q.Title, len(work)
			l.events.record(e)
		}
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
	return l.share(ctx, string(data), alongside{})
}

// merge returns the files that result from merging work into head, without
// touching any checkout, or why they can't be merged.
func (r Repo) merge(head, work, branch string) (tree, why string, err error) {
	out, err := r.git("merge-tree", "--write-tree", "--name-only", "--no-messages", head, work)
	tree, conflicts, _ := strings.Cut(out, "\n")
	if exitCode(err) == 1 {
		return "", fmt.Sprintf("conflicts with %s at %s in %s", branch, short(head),
			strings.ReplaceAll(conflicts, "\n", ", ")), nil
	}
	if err != nil {
		if _, none := r.git("merge-base", head, work); exitCode(none) == 1 {
			return "", "it shares no history with " + branch, nil
		}
	}
	return tree, "", err
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return 0
}

// commitLanding makes the merge that lands some work. It has the work's author.
func (r Repo) commitLanding(tree, head string, q Request, together int, trailers []string) (string, error) {
	waited := max(0, time.Since(q.Time))
	message := fmt.Sprintf("Land %s\n\n%s\n\n%s: %s request=%s waited=%s together=%d\n", q.Branch, q.Title,
		landedTrailer, q.Branch, q.SHA, waited.Round(time.Second), together)
	if q.reverts != "" {
		message += revertTrailer + ": " + q.reverts + "\n"
	}
	for _, s := range q.restores {
		message += backTrailer + ": " + s + "\n"
	}
	for _, s := range q.mends {
		message += hotfixTrailer + ": " + s + "\n"
	}
	if len(q.skipped) > 0 {
		message += skipTrailer + ": " + strings.Join(q.skipped, ", ") + "\n" + reasonTrailer + ": " + q.why + "\n"
	}
	for _, tr := range trailers {
		if tr != "" {
			message += tr + "\n"
		}
	}
	author, email := q.Author, q.email
	if author == "" || email == "" {
		author, email = "trib", "trib@localhost"
	}
	return r.gitInput(context.Background(), message, "-c", "commit.gpgSign=false",
		"-c", "author.name="+author, "-c", "author.email="+email,
		"-c", "committer.name=trib", "-c", "committer.email=trib@localhost",
		"commit-tree", tree, "-p", head, "-p", q.SHA)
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

// Land hands over the current branch, to be merged into the target branch by
// whichever machine runs `trib watch -land`, and waits for the answer. Running it
// again carries on waiting, unless the work was handed back: then it tries again. It
// waits for as long as limit says, or until there is an answer if that is 0.
func (t *Trib) Land(ctx context.Context, target, title string, wait bool, limit, every time.Duration) error {
	branch, err := t.repo.currentBranch()
	if err != nil {
		return errors.New("not on a branch, so there is nothing to hand over; make one with git switch -c")
	}
	if branch == target {
		return fmt.Errorf("already on %s; move your commits to a branch with git switch -c, then run trib land there", target)
	}
	ref, shared, err := t.sync(ctx, target)
	if err != nil {
		return err
	}
	if !shared {
		return fmt.Errorf("landing needs a remote named %s", remoteName)
	}
	if dirty, err := t.repo.git("status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	} else if dirty != "" {
		fmt.Fprintln(t.out, "note: uncommitted changes stay behind")
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	if err := t.checkLanding(head, ref, target); err != nil {
		return err
	}
	head, err = t.submit(ctx, head, ref, branch, target, title)
	if err != nil {
		return err
	}
	if !wait {
		fmt.Fprintln(t.out, "not waiting; to see whether it landed, run trib land again")
		return nil
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	return t.await(ctx, target, branch, head, every)
}

func (t *Trib) checkLanding(head, ref, target string) error {
	if merge, err := t.repo.lost(head, ref); err != nil {
		return err
	} else if merge != "" {
		return fmt.Errorf("work on this branch broke %s and was reverted in %s, so landing it again would leave that work out\n"+
			"bring it back with: git merge %s && git revert %s\nthen fix it and run trib land again", target, short(merge), ref, short(merge)+"^2")
	}
	if s, err := t.repo.quarantined(head, ref); err != nil {
		return err
	} else if s != "" {
		var rep QueueReport
		if err := t.repo.readReport(queueRefs+target, &rep); err != nil {
			return err
		}
		if rep.Quarantine.open() && !rep.Quarantine.keeps(s) {
			return fmt.Errorf("%s was quarantined, because %s broke, and it has work from this branch; run trib land again once trib status says whether it is back", short(s), target)
		}
		return fmt.Errorf("work on this branch was quarantined in %s after %s broke, so landing it again would leave that work out\n"+
			"bring it back with: git merge %s && git cherry-pick -x -m 1 %s\nthen fix it and run trib land again", target, target, ref, short(s))
	}
	return nil
}

// contains says whether a branch already has a commit.
func (r Repo) contains(ref, commit string) (bool, error) {
	if isID(commit) {
		// This is only worth a look if it was asked for before.
		if out, ok := r.recall(recent(ref)); ok && strings.Contains("\x00\n"+out, "\x00\n"+commit+"\n") {
			return true, nil
		}
	}
	_, err := r.git("merge-base", "--is-ancestor", commit, ref)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

// await waits until a request lands or is handed back.
func (t *Trib) await(ctx context.Context, target, branch, request string, every time.Duration) error {
	started, said, hinted := time.Now(), "", false
	delay := min(time.Second, every)
	say := func(line string) {
		if line != said {
			fmt.Fprintln(t.out, line)
			said = line
		}
	}
	for {
		if err := t.repo.fetch(ctx, target); err != nil {
			if ctx.Err() == nil {
				say("can't reach " + remoteName + ", trying again")
			}
		} else if done, err := t.answer(target, branch, request, say); done || err != nil {
			return err
		} else if !hinted && time.Since(started) > time.Minute && said == nextInLine {
			fmt.Fprintln(t.out, "still waiting, is trib watch -land running somewhere?")
			hinted = true
		}
		select {
		case <-ctx.Done():
			again := "trib land"
			if strings.HasPrefix(branch, stackPrefix) {
				again += " --stack"
			}
			fmt.Fprintf(t.out, "stopped waiting, but the work is still in line; to go on waiting, run %s again\n", again)
			return ErrWaiting
		case <-time.After(delay):
			delay = min(every, delay*2)
		}
	}
}

const nextInLine = "next in line"

// answer looks at how a request is doing. It is done once the work has landed or
// was handed back.
func (t *Trib) answer(target, branch, request string, say func(string)) (done bool, err error) {
	head, err := t.repo.newest(target)
	if err != nil {
		return false, err
	}
	if landed, err := t.repo.contains(head, request); err != nil {
		return false, err
	} else if landed {
		return true, t.sayLanded(target, head, request)
	}
	q, err := t.readQueue(target, head, false)
	if err != nil {
		return false, err
	}
	ahead, mine := 0, (*Request)(nil)
	for i := range q.Requests {
		if q.Requests[i].SHA == request {
			mine = &q.Requests[i]
			break
		}
		if q.Requests[i].State != "returned" {
			ahead++
		}
	}
	switch {
	case mine == nil:
		return false, fmt.Errorf("%s changed on %s after it was handed over, so it won't land; run trib land again", branch, remoteName)
	case mine.State == "returned":
		fmt.Fprintf(t.out, "handed back: %s\n", mine.Why)
		if mine.Log != "" {
			fmt.Fprintf(t.out, "\n%s\n\n", strings.TrimSpace(mine.Log))
		}
		if mine.consolidated() {
			fmt.Fprintln(t.out, "Use trib land --stack to retry or trib land --stack --abort to withdraw before changing the stack.")
			return true, ErrReturned
		}
		fmt.Fprintf(t.out, "To try again, fix it on %s and run the same command. %s is up to date here if you need to merge it.\n", branch, t.repo.at(target))
		return true, ErrReturned
	case q.Error != "":
		say("nothing can land right now: " + q.Error)
	case mine.State == "held" && mine.BlockedBy != "" && mine.Next != "":
		say("waiting: " + mine.Why + "\n" + mine.Next)
	case mine.State == "held" && mine.consolidated():
		say("waiting: " + mine.Why)
	case mine.State == "held" && mine.Pull != nil && (mine.Pull.State == "review" || mine.Pull.State == "changed"):
		say("waiting: " + mine.Why + "\nonce it is approved, it lands by itself, so nobody has to wait here")
	case q.Stopped != nil && mine.State != "checking":
		say("your work stays in line, but " + q.Stopped.String())
	case mine.State == "held":
		say("waiting: " + mine.Why)
	case mine.State == "checking":
		line := "checking it merged with " + target
		if detail := q.Worker.progressText(); detail != "" {
			line += ", " + detail
		}
		say(line)
	case ahead > 0:
		line := "waiting behind " + strconv.Itoa(ahead) + " more"
		if detail := q.Worker.progressText(); detail != "" {
			line += ", " + detail
		}
		say(line)
	case q.Worker != nil && q.Worker.State == "quiet":
		say("next in line, worker reports stopped")
	default:
		say(nextInLine)
	}
	return false, nil
}

func (t *Trib) sayLanded(target, head, request string) error {
	landed, err := t.repo.landings(head, request, 1)
	if err != nil {
		return err
	}
	for _, l := range landed {
		if l.Request == request {
			fmt.Fprintf(t.out, "landed on %s as %s, %s after it was handed over\n", target, short(l.Commit), seconds(l.Waited))
			return nil
		}
	}
	fmt.Fprintf(t.out, "already on %s\n", target)
	return nil
}

func seconds(s float64) string {
	return round(time.Duration(s * float64(time.Second))).String()
}

// sayQueue prints the work on its way to a branch.
func (t *Trib) sayQueue(q *Queue) {
	if q != nil {
		if q.Worker != nil {
			fmt.Fprintln(t.out, "\n"+q.Worker.summary())
			if q.Worker.Pool != nil {
				fmt.Fprint(t.out, q.Worker.Pool)
			}
			if detail := q.Worker.progressText(); detail != "" {
				fmt.Fprintln(t.out, "  "+detail)
			}
		}
		branches := q.Branches
		for _, r := range q.Requests {
			if r.Stack == nil {
				continue
			}
			branches = slices.DeleteFunc(slices.Clone(branches), func(b Branch) bool {
				return slices.ContainsFunc(r.Stack.Members, func(m StackPull) bool {
					return m.Branch == b.Name && m.SHA == b.SHA && b.Pull != nil && b.Pull.Number == m.PR
				})
			})
		}
		sayBranches(t.out, branches)
	}
	if q == nil || len(q.Requests)+len(q.Landed) == 0 && q.Error == "" && q.Stopped == nil && q.Quarantine == nil && q.Forge == nil {
		return
	}
	fmt.Fprint(t.out, "\nqueue: ")
	if waiting := q.waiting(); waiting > 0 {
		fmt.Fprintf(t.out, "%d waiting to land", waiting)
	} else {
		fmt.Fprint(t.out, "empty")
	}
	if len(q.Landed) > 0 {
		fmt.Fprintf(t.out, ", last landed %s after %s", short(q.Landed[0].Commit), seconds(q.Landed[0].Waited))
	}
	fmt.Fprintln(t.out)
	if q.Error != "" {
		fmt.Fprintf(t.out, "  nothing can land: %s\n", q.Error)
	}
	if s := q.Stopped; s != nil {
		fmt.Fprintf(t.out, "  %s\n  stopped for %s; it starts again by itself once that passes, next try at %s\n",
			s, round(time.Since(s.Since)), s.Next.Local().Format(time.TimeOnly))
	}
	if f := q.Quarantine; f != nil {
		fmt.Fprintf(t.out, "  %s\n", f)
		for _, o := range f.Out {
			fmt.Fprintf(t.out, "  %s (%s) stays there\n           %s\n", o.Title, short(o.Commit), o.Why)
		}
	}
	if s := q.Stacks; s != nil && s.Error != "" {
		fmt.Fprintf(t.out, "  can't ask %s what builds on what: %s\n", s.From, s.Error)
	}
	position, total := 0, q.waiting()
	for _, r := range q.Requests {
		fmt.Fprintf(t.out, "  %-8s %s (%s)\n", r.State, r.Title, r.Branch)
		if r.State != "returned" {
			position++
			fmt.Fprintf(t.out, "           %d of %d, submitted %s ago", position, total, round(max(0, time.Since(r.Time))))
			if r.State == "checking" {
				fmt.Fprintf(t.out, ", checking for %s", round(max(0, time.Since(r.Since))))
			}
			fmt.Fprintln(t.out)
		}
		if s := r.Stack; s != nil {
			fmt.Fprintf(t.out, "           stack approval %s\n", s.Approval)
			for _, m := range s.Members {
				fmt.Fprintf(t.out, "           #%d %s at %s %s\n", m.PR, m.Branch, short(m.SHA), m.URL)
			}
		}
		r.Extent.say(t.out, r.On, r.OnSource)
		if r.Why != "" {
			fmt.Fprintf(t.out, "           %s\n", r.Why)
		}
		if r.Next != "" {
			fmt.Fprintln(t.out, "           "+r.Next)
		}
	}
	t.sayPulls(q)
}

func (q *Queue) waiting() (n int) {
	for _, r := range q.Requests {
		if r.State != "returned" {
			n++
		}
	}
	return n
}
