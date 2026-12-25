package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Whatever happens to a branch is written down as a series of events. Like all that trib
// says, they travel through the repository: a ref leads to the newest ones, in a commit
// whose parent has the ones before. A push only gets there if it adds to what is there, so
// two machines can't write over each other's events, and everybody sees them in one order.
//
// The state of the queue and of the stages follows from them: each event also has what it
// changed in those reports. The refs that hold the reports are there so that nobody has to
// go through all events to know how things are, and get there in the same push.

const (
	// keepEvents is how many are kept at least. Once there are twice as many, the older
	// half goes.
	keepEvents = 5000
	// maxPending is how many can wait while the remote can't be reached.
	maxPending = 2000
)

// EventKind identifies a recorded action. Readers may encounter new kinds.
type EventKind string

// Event is something that happened. It never changes afterwards.
type Event struct {
	N    int64     `json:"n"` // its place among the events of the branch; later ones have higher numbers
	Time time.Time `json:"time"`
	Kind EventKind `json:"kind"`
	// The rest depends on the kind.
	Branch   string   `json:"branch,omitempty"` // the work it is about
	Commit   string   `json:"commit,omitempty"`
	Title    string   `json:"title,omitempty"`
	By       string   `json:"by,omitempty"`
	Stage    string   `json:"stage,omitempty"`
	Check    string   `json:"check,omitempty"`
	Checks   []string `json:"checks,omitempty"`
	Evidence string   `json:"evidence,omitempty"` // the commit that proves a skipped check
	Why      string   `json:"why,omitempty"`
	Seconds  float64  `json:"seconds,omitempty"`
	Among    int      `json:"among,omitempty"`   // how many commits, or pieces of work, it is one of
	Commits  []string `json:"commits,omitempty"` // others that it deals with
	Branches []string `json:"branches,omitempty"`
	ID       string   `json:"id,omitempty"` // of a promotion, pull request or landing request
	State    string   `json:"state,omitempty"`
	URL      string   `json:"url,omitempty"`
	Run      string   `json:"run,omitempty"`  // the landing run that it was a step of, see Run
	From     string   `json:"from,omitempty"` // the run that failed and was split into this one
	Base     string   `json:"base,omitempty"` // the commit that a run put its work on
	// Changes has what else is different from then on in each report, by its ref without
	// "refs/trib/".
	Changes map[string][]edit `json:"changes,omitempty"`

	about string // the ref of a report, if that changed
	now   []byte // and what it says from then on
}

// The kinds of events. More can come, so readers have to put up with ones they don't know.
const (
	// Noted is an event that only matters for what it changes in a report. It isn't shown.
	Noted = "noted"

	// About work that hasn't landed. Commit is the newest one on its branch.
	WorkStarted    = "work-started" // it was announced
	WorkPushed     = "work-pushed"
	WorkHandedOver = "work-handed-over"
	WorkDropped    = "work-dropped"
	WorkGone       = "work-gone" // the branch was deleted, or the target has all of it
	WorkChecking   = "work-checking"
	WorkHeld       = "work-held"
	WorkReleased   = "work-released" // it no longer has to wait
	WorkReturned   = "work-returned"
	RunEnded       = "run-ended" // without landing anything itself; State has how, and Checks what failed
	// By put it before all other work.
	WorkPrioritized = "work-prioritized"
	PullOpened      = "pull-opened"
	PullReviewed    = "pull-reviewed"
	PullClosed      = "pull-closed"

	// About the branch itself.
	WorkLanded         = "work-landed"
	CommitPushed       = "commit-pushed" // without trib
	CommitReverted     = "commit-reverted"
	CommitsQuarantined = "commits-quarantined"
	CommitsPutBack     = "commits-put-back"
	QuarantineEnded    = "quarantine-ended"
	LineStopped        = "line-stopped"
	LineStarted        = "line-started"
	LandingStuck       = "landing-stuck"
	LandingUnstuck     = "landing-unstuck"
	BranchesDeleted    = "branches-deleted" // Branches landed a while ago, and were at Commits

	// About a stage and its checks. A check with a branch is about whether that work can land.
	StageChecking      = "stage-checking"
	CheckStarted       = "check-started"
	CheckPassed        = "check-passed"
	CheckFailed        = "check-failed"
	CheckSkipped       = "check-skipped"
	StagePassed        = "stage-passed" // its tag moved
	StageFailed        = "stage-failed"
	StageStuck         = "stage-stuck"
	StageUnstuck       = "stage-unstuck"
	EvidenceDisproved  = "evidence-disproved" // Check passed on Commit, but not from nothing
	SearchStarted      = "search-started"
	SearchAnswered     = "search-answered"
	EnvironmentChanged = "environment-changed"
	PromotionChanged   = "promotion-changed" // State has what it is now
	HotfixLanded       = "hotfix-landed"     // on its own branch; Checks has what it skipped, and Why the reason

	// About settings in trib.yaml that trib watch is too old for.
	SettingsSkipped = "settings-skipped"
	SettingsKnown   = "settings-known" // it knows all of them again
)

// eventLog is what a process has read of the events of a branch.
type eventLog struct {
	repo Repo
	ref  string

	mu     sync.Mutex
	tip    string  // the commit that has the newest of these
	events []Event // oldest first, without the ones that aren't shown and without changes
	last   int64   // the number of the newest one, shown or not
	since  int     // how many there are, shown or not, since the log was cut short
	state  state
}

// state has what the reports say after some events, by what Changes calls them.
type state map[string]any

func (s state) take(e Event) error {
	for name, changes := range e.Changes {
		for _, change := range changes {
			now, err := change.make(s[name])
			if err != nil {
				return fmt.Errorf("event %d, %s: %w", e.N, name, err)
			}
			s[name] = now
		}
	}
	return nil
}

func newEventLog(repo Repo, branch string) *eventLog {
	return &eventLog{repo: repo, ref: protocol.Events + branch, state: state{}}
}

// read takes in what was fetched since the last time, and returns all there is. Nobody may
// change that.
func (l *eventLog) read() ([]Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	err := l.catchUp()
	return l.events, err
}

// catchUp needs mu.
func (l *eventLog) catchUp() error {
	tip, err := l.repo.ref(l.ref)
	if err != nil || tip == l.tip {
		return err
	}
	if tip == "" {
		l.clear()
		return nil
	}
	added, err := l.repo.eventsSince(l.tip, tip)
	if err != nil && l.tip != "" {
		// What was read before may be gone since the log was cut short.
		l.clear()
		added, err = l.repo.eventsSince("", tip)
	}
	if err != nil {
		return err
	}
	if err := l.take(added); err != nil {
		l.clear()
		return err
	}
	l.tip = tip
	return nil
}

func (l *eventLog) clear() {
	l.tip, l.events, l.last, l.since, l.state = "", nil, 0, 0, state{}
}

func (l *eventLog) take(added []Event) error {
	events := l.events
	for _, e := range added {
		if e.N <= l.last {
			// The log was cut short, and starts again with what was here already.
			events, l.last, l.since, l.state = nil, 0, 0, state{}
		}
		if err := l.state.take(e); err != nil {
			return err
		}
		l.last = e.N
		l.since++
		if e.Kind != Noted {
			events = append(events, e.plain())
		}
	}
	if len(events) > 2*keepEvents {
		events = slices.Clone(events[len(events)-keepEvents:])
	}
	l.events = events
	return nil
}

// plain leaves out what an event changes in the reports.
func (e Event) plain() Event {
	e.Changes, e.about, e.now = nil, "", nil
	return e
}

// eventsSince returns what the commits that lead to one have, oldest first. It leaves out
// those that lead to an earlier one, unless that is empty.
func (r Repo) eventsSince(from, to string) (events []Event, err error) {
	// Mostly there are only a few new ones, and trib can read those without git.
	var datas []string
	at := to
	for range 20 {
		_, commit, ok := r.object(at)
		if !ok {
			break
		}
		data, err := r.git("cat-file", "blob", at+":"+reportFile)
		if err != nil {
			return nil, err
		}
		datas = append(datas, data)
		at = ""
		for line := range strings.Lines(string(commit)) {
			if line == "\n" {
				break
			}
			if parent, ok := strings.CutPrefix(line, "parent "); ok {
				at = strings.TrimSpace(parent)
			}
		}
		if at == from || at == "" {
			slices.Reverse(datas)
			return parseEvents(datas)
		}
	}
	args := []string{"rev-list", "--reverse", to}
	if from != "" {
		args = append(args, "^"+from)
	}
	list, err := r.git(args...)
	if err != nil {
		return nil, err
	}
	datas, err = r.reportBlobs(strings.Fields(list))
	if err != nil {
		return nil, err
	}
	return parseEvents(datas)
}

// reportBlobs reads the reports in the same order as their commits.
func (r Repo) reportBlobs(commits []string) ([]string, error) {
	var ask strings.Builder
	for _, commit := range commits {
		fmt.Fprintf(&ask, "%s:%s\n", commit, reportFile)
	}
	out, err := r.commands().Input(context.Background(), ask.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	datas := make([]string, 0, len(commits))
	for out != "" {
		head, rest, _ := strings.Cut(out, "\n")
		f := strings.Fields(head)
		if len(f) != 3 {
			return nil, fmt.Errorf("unexpected output from git cat-file: %q", head)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size < 0 || size > len(rest) {
			return nil, fmt.Errorf("unexpected output from git cat-file: %q", head)
		}
		datas = append(datas, rest[:size])
		out = strings.TrimPrefix(rest[size:], "\n")
	}
	if len(datas) != len(commits) {
		return nil, fmt.Errorf("got %d reports for %d commits", len(datas), len(commits))
	}
	return datas, nil
}

func parseEvents(datas []string) (all []Event, err error) {
	for _, data := range datas {
		var some []Event
		if err := json.Unmarshal([]byte(data), &some); err != nil {
			return nil, fmt.Errorf("reading events: %w", err)
		}
		all = append(all, some...)
	}
	return all, nil
}

// batch numbers events and works out what they change, and has the reports as they are
// after that. It leaves out what changes nothing. It needs mu.
func (l *eventLog) batch(events []Event) (batch []Event, now state, err error) {
	now = maps.Clone(l.state)
	for _, e := range events {
		if e.about != "" {
			var report any
			if err := json.Unmarshal(e.now, &report); err != nil {
				return nil, nil, err
			}
			if changes := edits(now[e.about], report); len(changes) > 0 {
				e.Changes = map[string][]edit{e.about: changes}
			}
			now[e.about] = report
		}
		if e.Kind == Noted && len(e.Changes) == 0 {
			continue
		}
		e.N = l.last + 1 + int64(len(batch))
		batch = append(batch, e)
	}
	return batch, now, nil
}

// shorten returns what the log starts again with: the last events, and then all that the
// reports say. It needs mu.
func (l *eventLog) shorten(batch []Event, now state) (kept []Event) {
	kept = make([]Event, 0, keepEvents+1)
	for _, list := range [][]Event{batch, l.events} {
		for i := len(list) - 1; i >= 0 && len(kept) < keepEvents; i-- {
			if list[i].Kind != Noted {
				kept = append(kept, list[i].plain())
			}
		}
	}
	slices.Reverse(kept)
	last := batch[len(batch)-1]
	all := Event{N: last.N + 1, Time: last.Time, Kind: Noted, Changes: map[string][]edit{}}
	for name, report := range now {
		all.Changes[name] = []edit{{To: report}}
	}
	return append(kept, all)
}

func (r Repo) fetchEvents(ctx context.Context, ref string) error {
	defer r.lockRefs()()
	_, err := r.commands().Remote(ctx, "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", remoteName, "+"+ref+":"+ref)
	return err
}

// localMirrors maps a successful publication to the refs a fetch would
// update. Request markers are reconciled by the next fetch, as a client
// may already have replaced one.
func localMirrors(tx git.Transaction) git.Transaction {
	var local git.Transaction
	for _, u := range tx {
		if strings.HasPrefix(u.Ref.String(), protocol.Requests) || strings.HasPrefix(u.Ref.String(), "refs/heads/"+protocol.RequestBranches) {
			continue
		}
		mirror := func(ref string) { local = append(local, git.RefUpdate{Mode: git.Force, Ref: git.Ref(ref), New: u.New}) }
		if branch, ok := u.Ref.BranchName(); ok {
			mirror(protocol.Branches + branch)
			if !isHotfixBranch(branch) {
				mirror(remoteBranchRef(branch))
			}
		} else {
			mirror(u.Ref.String())
		}
	}
	return local
}

// updateRefs does what git update-ref --stdin takes.
func (r Repo) updateRefs(updates string) error {
	defer r.lockRefs()()
	_, err := r.commands().Input(context.Background(), updates, "update-ref", "--stdin")
	return err
}

// recorder writes events down without holding up whatever they are about. A nil recorder
// does nothing.
type recorder struct {
	log     *eventLog
	sending sync.Mutex // so that they are written down in order
	mu      sync.Mutex
	pending []Event
	wake    chan struct{}
}

func newRecorder(repo Repo, branch string) *recorder {
	return &recorder{log: newEventLog(repo, branch), wake: make(chan struct{}, 1)}
}

// record notes that something happened. Events without a time happened now.
func (r *recorder) record(events ...Event) {
	if r == nil || len(events) == 0 {
		return
	}
	r.mu.Lock()
	r.pending = follow(r.pending, events)
	if extra := len(r.pending) - maxPending; extra > 0 {
		r.pending = slices.Delete(r.pending, 0, extra)
	}
	r.mu.Unlock()
	r.poke()
}

// follow puts events after others that weren't written down yet. What those said about a
// report no longer matters if it changed again.
func follow(pending, events []Event) []Event {
	for _, e := range events {
		if e.Time.IsZero() {
			e.Time = time.Now()
		}
		e.Time = e.Time.UTC().Truncate(time.Millisecond)
		if e.about != "" {
			if i := slices.IndexFunc(pending, func(p Event) bool { return p.about == e.about }); i >= 0 {
				if pending[i].about, pending[i].now = "", nil; pending[i].Kind == Noted {
					pending = slices.Delete(pending, i, i+1)
				}
			}
		}
		pending = append(pending, e)
	}
	return pending
}

// changing says that some events are how a report got to be what it is now. There may be
// nothing else to say about it.
func changing(events []Event, about string, now []byte) []Event {
	if len(events) == 0 {
		events = []Event{{Kind: Noted}}
	}
	last := &events[len(events)-1]
	last.about, last.now = about, now
	return events
}

// flush writes down what is pending, and then some events that only happen if what is
// alongside gets there too.
func (r *recorder) flush(ctx context.Context, with git.Transaction, events ...Event) error {
	r.sending.Lock()
	defer r.sending.Unlock()
	r.mu.Lock()
	pending := r.pending
	r.pending = nil
	r.mu.Unlock()
	err := r.log.add(ctx, follow(slices.Clone(pending), events), with)
	if err != nil {
		r.mu.Lock()
		r.pending = follow(pending, r.pending)
		r.mu.Unlock()
	}
	return err
}

// startRecording makes t write down what it does, until the returned function is called.
// Trouble with that is worth a mention, but never stops the work.
func (t *Trib) startRecording(ctx context.Context, branch string) (stop func()) {
	r := newRecorder(t.repo, branch)
	t.events = r
	quit, done := make(chan struct{}), make(chan struct{})
	complained := false
	send := func(ctx context.Context) bool {
		err := r.flush(ctx, nil)
		if err != nil && ctx.Err() == nil && !complained {
			fmt.Fprintf(t.out, "couldn't write down what happened: %v\n", err)
		}
		complained = err != nil
		t.page.tell()
		return err == nil
	}
	go func() {
		defer close(done)
		var sent time.Time
		wait := between
		for {
			select {
			case <-r.wake:
			case <-quit:
				return
			}
			select {
			case <-time.After(max(settle, wait-time.Since(sent))):
			case <-quit:
				return
			}
			if send(ctx) {
				wait = between
			} else {
				wait = min(wait*2, time.Minute)
				r.poke()
			}
			sent = time.Now()
		}
	}()
	return func() {
		close(quit)
		<-done
		last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		send(last)
	}
}

func (r *recorder) poke() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Events returns what happened to a branch, oldest first, as of the last fetch. Nobody may
// change that.
func (t *Trib) Events(branch string) ([]Event, error) {
	t.reading.mu.Lock()
	defer t.reading.mu.Unlock()
	if t.reading.log == nil || t.reading.log.ref != protocol.Events+branch {
		t.reading.log = newEventLog(t.repo, branch)
	}
	return t.reading.log.read()
}

// StreamEvents delivers the current history (even if empty), oldest first.
// With a positive interval it then polls for new events until cancellation.
// The callback must treat the log as read-only.
func (t *Trib) StreamEvents(ctx context.Context, branch string, every time.Duration, emit func([]Event) error) error {
	if shared, err := t.repo.hasRemote(); err != nil {
		return err
	} else if !shared {
		return fmt.Errorf("there is no %s, and only what happens to a shared branch is written down", remoteName)
	}
	last := int64(0)
	for first := true; ; first = false {
		if first {
			if _, _, err := t.sync(ctx, branch); err != nil {
				return err
			}
		} else if err := t.repo.fetchEvents(ctx, protocol.Events+branch); err != nil && ctx.Err() == nil {
			return err
		}
		events, err := t.Events(branch)
		if err != nil {
			return err
		}
		// Walk back from the newest event so an idle poll only checks one.
		start := len(events)
		for start > 0 && events[start-1].N > last {
			start--
		}
		events = events[start:]
		if len(events) > 0 {
			last = events[len(events)-1].N
		}
		if first || len(events) > 0 {
			if err := emit(events); err != nil {
				return err
			}
		}
		if every <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

// String says what happened, in one line.
func (e Event) String() string {
	work := cmp.Or(e.Title, e.Branch, short(e.Commit))
	if e.Title != "" && e.Branch != "" {
		work += " (" + e.Branch + ")"
	}
	where := e.Stage
	if e.Branch != "" {
		where = "landing " + work
		if e.Among > 1 {
			where += fmt.Sprintf(" and %d more", e.Among-1)
		}
	}
	said := ""
	switch e.Kind {
	case WorkStarted:
		said = "started: " + work
	case WorkPushed:
		said = "pushed: " + work
	case WorkHandedOver:
		said = "handed over: " + work
	case WorkDropped:
		said = "dropped: " + work
	case WorkGone:
		said = "gone: " + work
	case WorkChecking:
		said = "trying to land: " + work
		if e.Among > 1 {
			said += fmt.Sprintf(", %d together", e.Among)
		}
	case RunEnded:
		if e.Among > 1 {
			work = fmt.Sprintf("%d together", e.Among)
		}
		switch e.State {
		case RunPassed:
			said = "ready to land: " + work
		case RunSplit:
			said = "didn't land: " + work + ", split to find out why"
		default:
			said = "didn't land: " + work
		}
	case WorkHeld:
		said = "held: " + work
	case WorkReleased:
		said = "queued again: " + work
	case WorkPrioritized:
		said = "put first by " + e.By + ": " + work
	case WorkReturned:
		said = "handed back: " + work
	case WorkLanded:
		said = fmt.Sprintf("landed: %s as %s, after %s", work, short(e.Commit), seconds(e.Seconds))
	case PullOpened:
		said = fmt.Sprintf("pull request #%s opened: %s", e.ID, work)
	case PullReviewed:
		said = fmt.Sprintf("pull request #%s %s by %s: %s", e.ID, e.State, e.By, work)
	case PullClosed:
		said = fmt.Sprintf("pull request #%s %s: %s", e.ID, cmp.Or(e.State, "closed or merged"), work)
	case CommitPushed:
		said = fmt.Sprintf("pushed straight to it: %s %s", short(e.Commit), e.Title)
	case CommitReverted:
		said = fmt.Sprintf("reverted %s in %s", shorts(e.Commits), short(e.Commit))
	case CommitsQuarantined:
		said = fmt.Sprintf("quarantined %s in %s", shorts(e.Commits), short(e.Commit))
	case CommitsPutBack:
		said = fmt.Sprintf("put back %s in %s", shorts(e.Commits), short(e.Commit))
	case QuarantineEnded:
		said = "quarantine ended"
		if len(e.Commits) > 0 {
			said += ", kept " + shorts(e.Commits)
		}
	case LineStopped:
		said = "the line stopped"
	case LineStarted:
		said = "the line started again"
	case LandingStuck:
		said = "can't land anything"
	case LandingUnstuck:
		said = "can land again"
	case BranchesDeleted:
		n, names := len(e.Branches), e.Branches
		more := ""
		if n > 3 {
			names, more = names[:2], fmt.Sprintf(" and %d more", n-2)
		}
		said = "deleted a branch that landed: "
		if n != 1 {
			said = fmt.Sprintf("deleted %d branches that landed: ", n)
		}
		said += strings.Join(names, ", ") + more
	case StageChecking:
		said = fmt.Sprintf("%s: checking %s", e.Stage, short(e.Commit))
	case CheckStarted:
		said = fmt.Sprintf("%s: %s started", where, e.Check)
	case CheckPassed:
		said = fmt.Sprintf("%s: %s passed in %s", where, e.Check, seconds(e.Seconds))
	case CheckFailed:
		said = fmt.Sprintf("%s: %s failed in %s", where, e.Check, seconds(e.Seconds))
	case CheckSkipped:
		said = fmt.Sprintf("%s: %s skipped, evidence in %s", where, e.Check, short(e.Evidence))
	case StagePassed:
		said = fmt.Sprintf("%s: %s passed", e.Stage, short(e.Commit))
	case StageFailed:
		said = fmt.Sprintf("%s: %s failed %s", e.Stage, short(e.Commit), strings.Join(e.Checks, ", "))
	case StageStuck:
		said = e.Stage + ": can't be checked"
	case StageUnstuck:
		said = e.Stage + ": can be checked again"
	case EvidenceDisproved:
		said = fmt.Sprintf("%s: %s passed on %s, but not from nothing, so that evidence doesn't count any more", e.Stage, e.Check, short(e.Commit))
	case SearchStarted:
		said = fmt.Sprintf("%s: looking for what broke %s among %s", e.Stage, e.Check, commits(e.Among))
	case SearchAnswered:
		said = fmt.Sprintf("%s: search for what broke %s is over", e.Stage, e.Check)
	case EnvironmentChanged:
		said = fmt.Sprintf("%s: runs %s now", e.Stage, short(e.Commit))
	case PromotionChanged:
		said = fmt.Sprintf("%s: promotion to %s by %s: %s", e.Stage, short(e.Commit), e.By, e.State)
	case HotfixLanded:
		said = fmt.Sprintf("%s: hotfix %s can go there: %s", e.Stage, short(e.Commit), e.Title)
		if len(e.Checks) > 0 {
			said += fmt.Sprintf(", without %s (%s)", strings.Join(e.Checks, ", "), e.Why)
		}
	case SettingsSkipped:
		said = "settings skipped"
	case SettingsKnown:
		said = "no settings are skipped any more"
	default:
		said = strings.TrimSpace(string(e.Kind) + " " + work)
	}
	if e.Why != "" {
		said += ": " + strings.Join(strings.Fields(e.Why), " ")
	}
	return said
}

func shorts(ids []string) string {
	var all []string
	for _, id := range ids {
		all = append(all, short(id))
	}
	return strings.Join(all, ", ")
}
