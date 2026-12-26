package engine

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// landedTrailer is in the merge that landed some work. It says which request that
// was and how long it waited.
const landedTrailer = "Trib-Landed"

const (
	ErrReturned RejectionError = "the work was handed back"
	ErrWaiting  PendingError   = "the work hasn't landed yet"
)

// Request is work that was handed over and hasn't landed.
type Request struct {
	Stack     *StackSummary `json:"stack,omitempty"`
	Combines  bool          `json:"combines,omitempty"` // this is one pull request with a whole stack
	OnSource  string        `json:"onSource,omitempty"`
	Next      string        `json:"next,omitempty"`      // how to unblock this request
	BlockedBy string        `json:"blockedBy,omitempty"` // parent preventing this request from landing
	Restack   bool          `json:"restack,omitempty"`   // request still includes a superseded parent
	SHA       string        `json:"sha"`
	Branch    string        `json:"branch"`
	Of        string        `json:"of,omitempty"` // the branch it is from, if that went on since
	Title     string        `json:"title"`
	Author    string        `json:"author"`
	Time      time.Time     `json:"time"` // when it was handed over
	// State is waiting, checking, held or returned. Held work waits for something it
	// builds on: a branch, or commits that trib hasn't decided about. Or its checks failed, and
	// trib makes sure that the environment isn't why. Returned work is no longer in line.
	State QueueState `json:"state"`
	Since time.Time  `json:"since"`            // when that state began
	On    string     `json:"on,omitempty"`     // the branch it is stacked on, if that hasn't landed either
	Why   string     `json:"why,omitempty"`    // what has to change before it can land
	Log   string     `json:"output,omitempty"` // the end of what the failing checks printed
	// Checks are the ones that failed, if it was handed back for that or is about to be.
	Checks []string `json:"checks,omitempty"`
	// Tries is how often trib tried it by itself without an answer, if it is held for that.
	Tries int `json:"tries,omitempty"`
	// Among is how much work it is tried with, if that is beside what is landing.
	Among int    `json:"among,omitempty"`
	Ahead int    `json:"ahead,omitempty"` // how much unlanded work it is tried on top of
	Risk  *Risk  `json:"risk,omitempty"`  // what the project's own hook makes of it
	Pull  *Pull  `json:"pull,omitempty"`
	Run   string `json:"run,omitempty"`   // the landing run it is in, while it is being checked
	First *First `json:"first,omitempty"` // set if it goes before all other work
	Way   *Way   `json:"way,omitempty"`   // what goes first that it conflicts with
	Makers
	Extent

	reviewRefused     bool               // the refusal may be for an included branch rather than this request
	handedBy          Makers             // who handed it over
	asksFirst         *First             // what the request says about its priority
	marker, markerRef string             // request ref object, separate from the work at SHA, and where it is
	plan              *adapter.StackPlan // the stack that it was handed over with
	email             string
	reverts           string // the commit that this takes out again, if trib made it to do that
	// restores are the commits that this puts back, if trib made it to do that.
	restores []string
	// mends are the hotfixes that this brings to the branch in some form.
	mends []string
	// skipped and why are about the checks that this goes without, if it is a hotfix itself.
	skipped []string
	why     string
	// attested has the answers to what the stage of a hotfix asks.
	attested *Attestation
}

// Landing is work that landed.
type Landing struct {
	Commit  string       `json:"commit"`
	Request git.CommitID `json:"request"` // submitted tip recorded in the landing trailer
	Branch  string       `json:"branch"`
	Title   string       `json:"title"`
	Time    time.Time    `json:"time"`
	Waited  float64      `json:"waited"` // seconds since it was handed over, checks included
	// Together is how many pieces of work landed on the same checks, this one included.
	Together int    `json:"together"`
	Run      string `json:"run,omitempty"` // the landing run that they were in
}

// Queue is the work on its way to a branch.
type Queue struct {
	Worker     *Worker     `json:"worker,omitempty"`
	Branches   []Branch    `json:"branches"`             // not handed over yet, newest first
	Requests   []Request   `json:"requests"`             // in the order they land
	Landed     []Landing   `json:"landed"`               // newest first
	Error      string      `json:"error,omitempty"`      // why nothing can land
	Stopped    *Stop       `json:"stopped,omitempty"`    // why nothing lands for now, if the environment is to blame
	Pause      *QueuePause `json:"pause,omitempty"`      // what a person has paused, if anything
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
	Batch int `json:"batch,omitempty"` // configured ceiling on requests, negative for unlimited
	// Completed approval gate intervals, keyed by handover and pruned on each scan.
	GateWait map[RequestID]time.Duration `json:"gateWait,omitempty"`
	// Retried is how long checks of work in line ran that failed, also by handover.
	Retried map[RequestID]time.Duration `json:"retried,omitempty"`

	Interrupted *interruptedBatch `json:"interrupted,omitempty"`
	Checking    *Verdict          `json:"checking,omitempty"` // the first of the work being checked
	With        []RequestID       `json:"with,omitempty"`     // the requests being checked along with it
	Run         *Run              `json:"run,omitempty"`      // the run that those are in
	Groups      []Trial           `json:"groups,omitempty"`   // what is tried beside that
	Returned    []Verdict         `json:"returned,omitempty"`
	// Places are when branches got in line that were handed back since.
	Places map[string]time.Time `json:"places,omitempty"`
	// Risks are what the project's hook made of the work in line, by commit.
	Risks map[string]Risk `json:"risks,omitempty"`
	Held  []Verdict       `json:"held,omitempty"`
	// Probing is work that failed, though the environment may be why.
	Probing []Verdict `json:"probing,omitempty"`
	// Aside is work that trib tried again and again without an answer. Unanswered counts that.
	Aside      []Verdict                `json:"aside,omitempty"`
	Unanswered map[RequestID]unanswered `json:"unanswered,omitempty"`

	Behind []Verdict `json:"behind,omitempty"` // held for a branch below it, or for an approval
	// Joined is work that is tried together with the branch below it. Like what is Behind,
	// it says what that was, in case the branch changes.
	Joined     []Verdict        `json:"joined,omitempty"`
	Pulls      *Pulls           `json:"pulls,omitempty"`
	Stacks     *Stacks          `json:"stacks,omitempty"`
	Stopped    *Stop            `json:"stopped,omitempty"`
	Pause      *QueuePause      `json:"pause,omitempty"`
	Quarantine *Quarantine      `json:"quarantine,omitempty"`
	Error      string           `json:"error,omitempty"`
	First      map[string]First `json:"first,omitempty"`   // the branches that were put first
	MadeWay    []Verdict        `json:"madeWay,omitempty"` // work that was held for those; Why has their title
}

// batchSize is the ceiling used when estimating how many runs remain.
// An unlimited watcher can fit the entire queue in a single run. Keep
// the step positive even when there are no requests.
func (r *QueueReport) batchSize(waiting int) int {
	if r.Batch < 0 {
		return max(1, waiting)
	}
	if r.Batch == 0 {
		return DefaultBatch
	}
	return r.Batch
}

type Verdict struct {
	BlockedBy string    `json:"blockedBy,omitempty"`
	Base      string    `json:"base,omitempty"` // observed parent commit included in this request
	Restack   bool      `json:"restack,omitempty"`
	Request   RequestID `json:"request"`
	Time      time.Time `json:"time"`
	Why       string    `json:"why,omitempty"`
	Log       string    `json:"output,omitempty"`
	Checks    []string  `json:"checks,omitempty"`
	Refused   bool      `json:"refused,omitempty"` // someone asked for changes to it
	Run       string    `json:"run,omitempty"`     // the landing run that found this out, if one did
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
func (l *Landing) read(trailer string) (timed bool) {
	for i, field := range strings.Fields(trailer) {
		name, value, _ := strings.Cut(field, "=")
		switch {
		case i == 0:
			l.Branch = field
		case name == "request":
			l.Request = git.CommitID(value)
		case name == "waited":
			waited, err := time.ParseDuration(value)
			timed = err == nil && waited >= 0
			l.Waited = waited.Seconds()
		case name == "run":
			l.Run = value
		case name == "together":
			if n, err := strconv.Atoi(value); err == nil {
				l.Together = n
			}
		}
	}
	return timed
}

// LandingTimes reads recorded handover-to-land durations in seconds. A previous
// head still in this snapshot's first-parent history lets the caller append to
// its totals. Otherwise rebuild them, including after a rewrite or long gap.
func (t *Trib) LandingTimes(commits []Commit, previous string) (times []LandingTiming, rebuild bool, err error) {
	if len(commits) == 0 {
		return nil, true, nil
	}
	ref := commits[0].SHA
	if ref == previous {
		return nil, false, nil
	}
	rebuild = true
	for _, c := range commits {
		if c.SHA == previous {
			ref = previous + ".." + ref
			rebuild = false
			break
		}
	}
	out, err := t.repo.git("log", "--first-parent", "--grep=^"+landedTrailer+": ", "--format="+trailers(landedTrailer), "-z", "--end-of-options", ref, "--")
	if err != nil {
		return nil, false, err
	}
	for entry := range strings.SplitSeq(out, "\x00") {
		var l Landing
		if l.read(entry) && l.Request != "" {
			times = append(times, LandingTiming{Seconds: l.Waited, Phases: readPhases(entry, l.Waited)})
		}
	}
	return times, rebuild, nil
}

// queue combines what the branches ask for with what the lander said about it.
func (t *Trib) queue(branch, head string) (*Queue, error) {
	return t.readQueue(branch, head, true)
}

// A waiting client needs the same order, verdicts and instructions as status,
// but never displays past landings or a catalogue of unfinished branches.
func (t *Trib) readQueue(branch, head string, details bool) (*Queue, error) {
	scan, err := t.repo.scan(branch, head)
	if err != nil {
		return nil, err
	}
	requests := scan.requests
	if details {
		if err := scan.showAnnouncements(t.repo); err != nil {
			return nil, err
		}
	}
	u, err := t.repo.indexTips(branch, head, scan)
	if err != nil {
		return nil, err
	}
	var rep QueueReport
	if err := t.repo.readReport(protocol.Queue+branch, &rep); err != nil {
		return nil, err
	}
	requests, first, _ := rep.inLine(u, requests)
	for i := range requests {
		rep.applyVerdict(&requests[i])
		if f, ok := first[requests[i].Branch]; ok {
			f.Away = nil
			requests[i].First = &f
		}
	}
	worker := t.repo.workerStatus(branch, rep.Checking)
	q := &Queue{Worker: worker, Stopped: rep.Stopped, Requests: requests, Error: rep.Error, Together: rep.batchSize(len(requests)), unlanded: u}
	if q.Pause, err = t.repo.pause(branch); err != nil {
		return nil, err
	} else if !q.Pause.any() {
		q.Pause = nil
	}
	for i := range requests {
		if details {
			requests[i].On, requests[i].OnSource = u.on(requests[i].Branch, rep.Stacks)
			requests[i].Makers = madeBy(u.own(requests[i].SHA, requests[i].On), requests[i].handedBy).or(requests[i].Author)
		} else if requests[i].State != QueueStateHeld && requests[i].State != QueueStateReturned {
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
			if requests[i].Stack, err = t.repo.stackOf(u, rep.Pulls, r); err != nil {
				return nil, err
			}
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
	q.Branches = u.pendingBranches(asksForReview)
	for i := range q.Branches {
		q.Branches[i].On, q.Branches[i].OnSource = u.on(q.Branches[i].Name, rep.Stacks)
		q.Branches[i].Makers = madeBy(u.own(q.Branches[i].SHA, q.Branches[i].On), q.Branches[i].Makers).or(q.Branches[i].Author)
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

type holdReason uint8

const (
	heldDirectly holdReason = iota
	heldForProbe
	heldBehind
	heldAside
)

// hold looks up the reason for a wait in display order.
func (rep *QueueReport) hold(id RequestID) (*Verdict, holdReason) {
	if v := verdict(rep.Held, id); v != nil {
		return v, heldDirectly
	}
	if v := verdict(rep.Probing, id); v != nil {
		return v, heldForProbe
	}
	if v := verdict(rep.Behind, id); v != nil {
		return v, heldBehind
	}
	return verdict(rep.Aside, id), heldAside
}

func (rep *QueueReport) returned(id RequestID) *Verdict {
	return verdict(rep.Returned, id)
}

// needsAttention lists verdicts a client should surface outside of queue status.
func (rep *QueueReport) needsAttention() map[RequestID]Verdict {
	actions := map[RequestID]Verdict{}
	for _, v := range rep.Returned {
		actions[v.Request] = v
	}
	for _, v := range rep.Behind {
		if v.Refused || v.Restack {
			actions[v.Request] = v
		}
	}
	return actions
}

// failed says whether work was handed back, or will be unless its environment is at fault.
func (rep *QueueReport) failed(q Request) bool {
	return rep.returned(q.id()) != nil || verdict(rep.Probing, q.id()) != nil
}

// applyVerdict overlays the watcher's report on a newly scanned request.
// Returns and holds take precedence over checks still listed in a batch.
func (rep *QueueReport) applyVerdict(q *Request) {
	id := q.id()
	if r, ok := rep.Risks[q.SHA]; ok {
		q.Risk = &r
	}
	returned := rep.returned(id)
	var wait *Verdict
	var reason holdReason
	if returned == nil {
		wait, reason = rep.hold(id)
	}
	if v := verdict(rep.MadeWay, id); v != nil && (returned != nil || wait != nil) {
		q.Way = &Way{Branch: v.BlockedBy, Title: v.Why}
	}
	if returned != nil {
		q.State, q.Since, q.Why, q.Log, q.Checks = QueueStateReturned, returned.Time, returned.Why, returned.Log, returned.Checks
	} else if wait != nil {
		q.State, q.Since, q.Why = QueueStateHeld, wait.Time, wait.Why
		switch reason {
		case heldDirectly:
			q.Log = wait.Log
		case heldForProbe:
			q.Log, q.Checks = wait.Log, wait.Checks
		case heldAside:
			q.Tries = rep.Unanswered[id].Times
		case heldBehind:
			q.BlockedBy, q.Restack = wait.BlockedBy, wait.Restack
			if wait.Refused {
				q.reviewRefused = true
				q.State = QueueStateReturned
			}
		}
	} else if rep.Checking != nil && (rep.Checking.Request == id || slices.Contains(rep.With, id)) {
		q.State, q.Since = QueueStateChecking, rep.Checking.Time
		if rep.Run != nil {
			q.Run = rep.Run.ID
		}
	} else if i := slices.IndexFunc(rep.Groups, func(t Trial) bool { return slices.Contains(t.Requests, id) }); i >= 0 {
		q.State, q.Since, q.Among = QueueStateChecking, rep.Groups[i].Since, len(rep.Groups[i].Requests)
		q.Run, q.Ahead = rep.Groups[i].Run.ID, rep.Groups[i].Ahead
	}
}

// trackRequests indexes current attempts and removes returns for old handovers.
func (r *QueueReport) trackRequests(requests []Request) map[RequestID]Request {
	current := make(map[RequestID]Request, len(requests))
	for _, q := range requests {
		current[q.id()] = q
	}
	r.Returned = pruneVerdicts(r.Returned, current)
	retried := map[RequestID]time.Duration{} // copies of the report share the old one
	for id, took := range r.Retried {
		if _, ok := current[id]; ok {
			retried[id] = took
		}
	}
	r.Retried = retried
	left := maps.Clone(r.Unanswered)
	maps.DeleteFunc(left, func(id RequestID, _ unanswered) bool { _, ok := current[id]; return !ok })
	r.Unanswered = left
	return current
}

func pruneVerdicts(verdicts []Verdict, current map[RequestID]Request) []Verdict {
	return slices.DeleteFunc(verdicts, func(v Verdict) bool {
		_, ok := current[v.Request]
		return !ok
	})
}

// reconcile indexes every current attempt for reporting and returns eligible
// work in queue order. The caller gives up the requests slice, which is reused
// for waiting.
func (r *QueueReport) reconcile(requests []Request) (current map[RequestID]Request, waiting []Request) {
	current = r.trackRequests(requests)
	r.Held = pruneVerdicts(r.Held, current)
	r.Probing = pruneVerdicts(r.Probing, current)
	r.Aside = pruneVerdicts(r.Aside, current)
	// Behind is rebuilt by holdBack on each scan.
	return current, slices.DeleteFunc(requests, r.blocked)
}

// blocked reports whether a verdict keeps this attempt out of both the
// next batch and the work allowed to overtake it. A new request for the
// same commit gets its own verdict.
func (r *QueueReport) blocked(q Request) bool {
	id := q.id()
	if r.returned(id) != nil {
		return true
	}
	wait, reason := r.hold(id)
	return wait != nil && reason != heldAside // the lander looks at that each time
}

func verdict(among []Verdict, request RequestID) *Verdict {
	i := slices.IndexFunc(among, func(v Verdict) bool { return v.Request == request })
	if i < 0 {
		return nil
	}
	return &among[i]
}
