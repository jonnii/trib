package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Whatever happens to a branch is written down as a series of events. Like all that trib
// says, they travel through the repository: a ref leads to the newest ones, in a commit
// whose parent has the ones before. A push only gets there if it adds to what is there, so
// two machines can't write over each other's events, and everybody sees them in one order.

// eventRefs holds the events of each branch that work lands on.
const eventRefs = "refs/trib/events/"

const (
	// keepEvents is how many are kept at least. Once there are twice as many, the older
	// half goes.
	keepEvents = 5000
	// maxPending is how many can wait while the remote can't be reached.
	maxPending = 2000
)

// Event is something that happened. It never changes afterwards.
type Event struct {
	N    int64     `json:"n"` // its place among the events of the branch; later ones have higher numbers
	Time time.Time `json:"time"`
	Kind string    `json:"kind"`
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
	ID       string   `json:"id,omitempty"`      // of a promotion, pull request or landing request
	State    string   `json:"state,omitempty"`
	URL      string   `json:"url,omitempty"`
}

// The kinds of events. More can come, so readers have to put up with ones they don't know.
const (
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
	PullOpened     = "pull-opened"
	PullReviewed   = "pull-reviewed"
	PullClosed     = "pull-closed"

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
	SearchStarted      = "search-started"
	SearchAnswered     = "search-answered"
	EnvironmentChanged = "environment-changed"
	PromotionChanged   = "promotion-changed" // State has what it is now
)

// eventLog is what a process has read of the events of a branch.
type eventLog struct {
	repo Repo
	ref  string

	mu     sync.Mutex
	tip    string  // the commit that has the newest of these
	events []Event // oldest first
}

func newEventLog(repo Repo, branch string) *eventLog {
	return &eventLog{repo: repo, ref: eventRefs + branch}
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
		l.tip, l.events = "", nil
		return nil
	}
	added, err := l.repo.eventsSince(l.tip, tip)
	if err != nil && l.tip != "" {
		// What was read before may be gone since the log was cut short.
		added, err = l.repo.eventsSince("", tip)
	}
	if err != nil {
		return err
	}
	events := l.events
	for _, e := range added {
		if len(events) == 0 || e.N > events[len(events)-1].N {
			events = append(events, e)
		}
	}
	if len(events) > 2*keepEvents {
		events = slices.Clone(events[len(events)-keepEvents:])
	}
	l.tip, l.events = tip, events
	return nil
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
	var ask strings.Builder
	for commit := range strings.FieldsSeq(list) {
		fmt.Fprintf(&ask, "%s:%s\n", commit, reportFile)
	}
	out, err := r.gitInput(context.Background(), ask.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	datas = nil
	for out != "" {
		head, rest, _ := strings.Cut(out, "\n")
		f := strings.Fields(head)
		if len(f) != 3 {
			return nil, fmt.Errorf("unexpected output from git cat-file: %q", head)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size > len(rest) {
			return nil, fmt.Errorf("unexpected output from git cat-file: %q", head)
		}
		datas = append(datas, rest[:size])
		out = strings.TrimPrefix(rest[size:], "\n")
	}
	return parseEvents(datas)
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

// add writes events down, after all that others wrote.
func (l *eventLog) add(ctx context.Context, events []Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for try := 0; ; try++ {
		if err := l.catchUp(); err != nil {
			return err
		}
		last := int64(0)
		if len(l.events) > 0 {
			last = l.events[len(l.events)-1].N
		}
		batch := slices.Clone(events)
		for i := range batch {
			batch[i].N = last + 1 + int64(i)
		}
		var before []string
		if l.tip != "" {
			before = []string{l.tip}
		}
		all := append(l.events, batch...)
		if len(all) > 2*keepEvents {
			all = slices.Clone(all[len(all)-keepEvents:])
			batch, before = all, nil // start again without the older ones
		}
		data, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		commit, err := l.repo.addReport(ctx, string(data), before...)
		if err != nil {
			return err
		}
		// It only gets there if nobody else wrote something in the meantime.
		_, pushErr := l.repo.remoteGit(ctx, "push", "--quiet", "--no-verify", "--force-with-lease="+l.ref+":"+l.tip, remoteName, commit+":"+l.ref)
		if pushErr != nil {
			if err := l.repo.fetchEvents(ctx, l.ref); err != nil {
				return pushErr // which may also be because there are none yet
			}
			now, err := l.repo.ref(l.ref)
			if err != nil {
				return err
			}
			if now != commit { // otherwise it got there, and only the answer was lost
				if now == l.tip || try == 5 {
					return pushErr
				}
				continue
			}
		} else if err := l.repo.setRef(l.ref, commit); err != nil {
			return err
		}
		l.tip, l.events = commit, all
		return nil
	}
}

func (r Repo) fetchEvents(ctx context.Context, ref string) error {
	defer r.lockRefs()()
	_, err := r.remoteGit(ctx, "fetch", "--quiet", "--no-tags", remoteName, "+"+ref+":"+ref)
	return err
}

func (r Repo) setRef(ref, commit string) error {
	defer r.lockRefs()()
	_, err := r.git("update-ref", ref, commit)
	return err
}

// recorder writes events down without holding up whatever they are about. A nil recorder
// does nothing.
type recorder struct {
	log     *eventLog
	mu      sync.Mutex
	pending []Event
	wake    chan struct{}
}

// record notes that something happened. Events without a time happened now.
func (r *recorder) record(events ...Event) {
	if r == nil || len(events) == 0 {
		return
	}
	r.mu.Lock()
	for _, e := range events {
		if e.Time.IsZero() {
			e.Time = time.Now()
		}
		e.Time = e.Time.UTC().Truncate(time.Millisecond)
		r.pending = append(r.pending, e)
	}
	if extra := len(r.pending) - maxPending; extra > 0 {
		r.pending = slices.Delete(r.pending, 0, extra)
	}
	r.mu.Unlock()
	r.poke()
}

// flush writes down what is pending.
func (r *recorder) flush(ctx context.Context) error {
	r.mu.Lock()
	events := r.pending
	r.pending = nil
	r.mu.Unlock()
	if len(events) == 0 {
		return nil
	}
	err := r.log.add(ctx, events)
	if err != nil {
		r.mu.Lock()
		r.pending = append(events, r.pending...)
		r.mu.Unlock()
	}
	return err
}

// startRecording makes t write down what it does, until the returned function is called.
// Trouble with that is worth a mention, but never stops the work.
func (t *Trib) startRecording(ctx context.Context, branch string) (stop func()) {
	r := &recorder{log: newEventLog(t.repo, branch), wake: make(chan struct{}, 1)}
	t.events = r
	quit, done := make(chan struct{}), make(chan struct{})
	complained := false
	send := func(ctx context.Context) bool {
		err := r.flush(ctx)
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
	if t.reading.log == nil || t.reading.log.ref != eventRefs+branch {
		t.reading.log = newEventLog(t.repo, branch)
	}
	return t.reading.log.read()
}

// SayEvents prints what happened, oldest first: the last n, or with follow also what
// happens from then on.
func (t *Trib) SayEvents(ctx context.Context, branch string, n int, asJSON, follow bool, every time.Duration) error {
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
		} else if err := t.repo.fetchEvents(ctx, eventRefs+branch); err != nil && ctx.Err() == nil {
			return err
		}
		events, err := t.Events(branch)
		if err != nil {
			return err
		}
		if first {
			if len(events) == 0 && !follow {
				fmt.Fprintf(t.out, "nothing has been written down about %s yet; trib watch does that\n", branch)
			}
			events = events[max(0, len(events)-n):]
		}
		for _, e := range events {
			if e.N <= last {
				continue
			}
			last = e.N
			if asJSON {
				data, err := json.Marshal(e)
				if err != nil {
					return err
				}
				fmt.Fprintf(t.out, "%s\n", data)
			} else {
				e.print(t.out)
			}
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(every):
		}
	}
}

func (e Event) print(out io.Writer) {
	fmt.Fprintf(out, "%s  %s\n", e.Time.Local().Format("2006-01-02 15:04:05"), e)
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
	case WorkHeld:
		said = "held: " + work
	case WorkReleased:
		said = "back in line: " + work
	case WorkReturned:
		said = "handed back: " + work
	case WorkLanded:
		said = fmt.Sprintf("landed: %s as %s, after %s", work, short(e.Commit), seconds(e.Seconds))
	case PullOpened:
		said = fmt.Sprintf("pull request #%s opened: %s", e.ID, work)
	case PullReviewed:
		said = fmt.Sprintf("pull request #%s %s by %s: %s", e.ID, e.State, e.By, work)
	case PullClosed:
		said = fmt.Sprintf("pull request #%s closed or merged: %s", e.ID, work)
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
	case SearchStarted:
		said = fmt.Sprintf("%s: looking for what broke %s among %s", e.Stage, e.Check, commits(e.Among))
	case SearchAnswered:
		said = fmt.Sprintf("%s: search for what broke %s is over", e.Stage, e.Check)
	case EnvironmentChanged:
		said = fmt.Sprintf("%s: runs %s now", e.Stage, short(e.Commit))
	case PromotionChanged:
		said = fmt.Sprintf("%s: promotion to %s by %s: %s", e.Stage, short(e.Commit), e.By, e.State)
	default:
		said = strings.TrimSpace(e.Kind + " " + work)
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
