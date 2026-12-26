package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"
)

// observer writes down what others do: it looks at the repository, and at how that differs
// from what the events say. So it carries on where an earlier process stopped, and what
// happened in between isn't lost.
type observer struct {
	*Trib
	branch string
	mu     sync.Mutex
	known  *knownWork
	looked string // the refs it last looked at
}

// knownWork is what events say about the refs they come from.
type knownWork struct {
	Head       string                    `json:"head,omitempty"`       // the newest commit of the branch
	Tips       map[string]string         `json:"tips,omitempty"`       // of each branch with work, by name
	Handed     map[string]string         `json:"handed,omitempty"`     // what was handed over on each branch, if nothing newer is there
	Passed     map[string]string         `json:"passed,omitempty"`     // the commit that each stage's tag is at
	Running    map[string]string         `json:"running,omitempty"`    // the commit that each environment runs
	Promotions map[string]PromotionState `json:"promotions,omitempty"` // the state of each promotion, by stage and id
}

func newKnownWork() *knownWork {
	return &knownWork{Tips: map[string]string{}, Handed: map[string]string{}, Passed: map[string]string{}, Running: map[string]string{}, Promotions: map[string]PromotionState{}}
}

func (k *knownWork) clone() *knownWork {
	c := newKnownWork()
	c.Head = k.Head
	maps.Copy(c.Tips, k.Tips)
	maps.Copy(c.Handed, k.Handed)
	maps.Copy(c.Passed, k.Passed)
	maps.Copy(c.Running, k.Running)
	maps.Copy(c.Promotions, k.Promotions)
	return c
}

// take brings what is known up to date with an event.
func (k *knownWork) take(e Event) {
	if e.Known != nil {
		*k = *e.Known.clone()
	}
	switch e.Kind {
	case WorkStarted, WorkPushed, WorkHandedOver, WorkDropped:
		k.Tips[e.Branch] = e.Commit
		delete(k.Handed, e.Branch)
		if e.Kind == WorkHandedOver {
			k.Handed[e.Branch] = e.ID
			if e.ID == "" {
				k.Handed[e.Branch] = e.Commit
			}
		}
	case WorkGone:
		delete(k.Tips, e.Branch)
		delete(k.Handed, e.Branch)
	case WorkLanded:
		delete(k.Tips, e.Branch)
		delete(k.Handed, e.Branch)
		k.Head = e.Commit
	case CommitPushed, CommitReverted, CommitsQuarantined, CommitsPutBack:
		k.Head = e.Commit
	case StagePassed:
		k.Passed[e.Stage] = e.Commit
	case EnvironmentChanged:
		k.Running[e.Stage] = e.Commit
	case PromotionChanged:
		k.Promotions[e.Stage+" "+e.ID] = PromotionState(e.State)
	}
}

// startObserving does that until ctx is cancelled. The returned function waits for the end.
func (t *Trib) startObserving(ctx context.Context, branch string, every time.Duration) (o *observer, wait func()) {
	// It is a Trib of its own, because checks can keep the other one busy.
	o = &observer{Trib: t.watchTask(t.backend), branch: branch}
	var nudged bell
	if o.page != nil {
		nudged = o.page.seen
	}
	poll := pollLoop{every: every, wake: nudged, problem: "can't tell what happened"}
	return o, poll.start(ctx, o.out, func(bool) (bool, error) {
		return false, o.look(ctx, every)
	})
}

// The ref names and IDs are the change detector. Use the listing itself
// instead of building the same listing as a cache key for for-each-ref.
func (o *observer) observedRefs() (string, error) {
	return o.repo.listRefs(remoteBranchRef(o.branch), "refs/tags/confidence", "refs/tags/env",
		protocol.Done, protocol.Branches, protocol.RequestPrefix(o.branch))
}

// look writes down what is new. Watch does that before it acts on something, so that the
// events come in the right order.
func (o *observer) look(ctx context.Context, every time.Duration) error {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.events.takenOver(observing) {
		o.known, o.looked = nil, "" // if this has to go on after all, it starts with what the other one saw
		return nil
	}
	known := o.known
	if known == nil {
		if err := o.events.claim(ctx, observing); err != nil {
			return err
		}
		var err error
		if known, err = o.events.log.knownWork(); err != nil {
			return err
		}
	}
	// The rest of Watch fetches too, unless it is busy with something. But the events can be
	// about commits that came after that, if an older trib watch wrote them just now.
	if o.known == nil || !o.page.recentFetch(o.repo, every) || o.page.unread() {
		o.page.looking()
		if err := o.repo.fetch(ctx, o.branch); err != nil {
			return err
		}
	}
	o.known = known
	refs, err := o.observedRefs()
	if err != nil || refs == o.looked {
		return err
	}
	events, err := o.news(o.known)
	if err != nil {
		return err
	}
	for _, e := range events {
		o.known.take(e)
	}
	for i := range events {
		events[i].part = observing
	}
	o.events.record(events...)
	o.page.found(events)
	o.looked = refs
	return nil
}

// news returns what happened since the last events, going by the refs.
func (o *observer) news(known *knownWork) (events []Event, err error) {
	head, err := o.repo.commit(remoteBranchRef(o.branch))
	if err != nil {
		return nil, err
	}
	tips, handed := maps.Clone(known.Tips), maps.Clone(known.Handed)
	if known.Head != head {
		landed, err := o.arrived(known.Head, head)
		if err != nil {
			return nil, err
		}
		for _, e := range landed {
			if e.Kind == WorkLanded {
				delete(tips, e.Branch)
				delete(handed, e.Branch)
			}
		}
		events = append(events, landed...)
	}
	work, err := o.changed(tips, handed, head, known.Head == "")
	if err != nil {
		return nil, err
	}
	events = append(events, work...)

	config, err := o.repo.config(head)
	if err != nil {
		return events, nil // whoever needs it says so
	}
	for _, stage := range config.Stages {
		_, passed, err := o.repo.tag(stage.Tag())
		if err != nil {
			return nil, err
		}
		if passed != "" && passed != known.Passed[stage.Name] {
			events = append(events, Event{Kind: StagePassed, Stage: stage.Name, Commit: passed})
		}
		if stage.Environment == "" {
			continue
		}
		_, running, err := o.repo.tag(stage.EnvironmentTag())
		if err != nil {
			return nil, err
		}
		if running != "" && running != known.Running[stage.Name] {
			events = append(events, Event{Kind: EnvironmentChanged, Stage: stage.Name, Commit: running})
		}
		rep, err := o.repo.promotions(stage.Name)
		if err != nil {
			return nil, err
		}
		for _, p := range slices.Backward(rep.Past) {
			if known.Promotions[stage.Name+" "+p.ID] == p.State {
				continue
			}
			e := Event{Kind: PromotionChanged, Stage: stage.Name, Commit: p.Commit, ID: p.ID, State: string(p.State), By: p.By, Why: p.Why, URL: p.URL, Time: p.Accepted}
			if p.Ended != nil {
				e.Time = *p.Ended
			}
			events = append(events, e)
		}
	}
	return events, nil
}

// arrived says how the branch got from one commit to another.
func (o *observer) arrived(from, to string) (events []Event, err error) {
	n := 1 // if nothing was written down before, or someone forced it to something else
	if from != "" {
		if on, err := o.repo.contains(to, from); err == nil && on {
			if n, err = o.repo.count(from, to); err != nil {
				return nil, err
			}
		}
	}
	line, err := o.repo.history(to, 0, min(n, 500))
	if err != nil {
		return nil, err
	}
	for _, c := range slices.Backward(line) {
		e := Event{Kind: CommitPushed, Commit: c.SHA, Title: c.Title, By: c.Author}
		if time.Since(c.Time) > time.Minute {
			e.Time = c.Time // it is only noticed now
		}
		switch {
		case len(c.Quarantined) > 0:
			e.Kind, e.Commits = CommitsQuarantined, c.Quarantined
		case len(c.Back) > 0:
			e.Kind, e.Commits = CommitsPutBack, c.Back
		case c.Reverts != "":
			e.Kind, e.Commits = CommitReverted, []string{c.Reverts}
		case c.Branch != "":
			e.Kind, e.Branch, e.Seconds, e.Among, e.Run, e.Base = WorkLanded, c.Branch, c.Waited, c.Together, c.Run, c.parent
		}
		events = append(events, e)
	}
	return events, nil
}

// changed says what happened on branches with work, going by what was on them before.
func (o *observer) changed(before, handed map[string]string, head string, first bool) (events []Event, err error) {
	scan, err := o.repo.scan(o.branch, head)
	if err != nil {
		return nil, err
	}
	requests := scan.requests
	if err := scan.showAnnouncements(o.repo); err != nil {
		return nil, err
	}
	u, err := o.repo.indexTips(o.branch, head, scan)
	if err != nil {
		return nil, err
	}
	asks := map[string]Request{}
	for _, q := range requests {
		asks[q.Branch+" "+q.SHA] = q
	}
	gone := maps.Clone(before)
	for _, tip := range scan.tips {
		if tip.of != "" || tip.branch == o.branch {
			continue
		}
		delete(gone, tip.branch)
		was, seen := before[tip.branch]
		q, asked := asks[tip.branch+" "+tip.sha]
		if was == tip.sha && (!asked || RequestID(handed[tip.branch]) == q.id()) {
			continue
		}
		e := Event{Kind: WorkPushed, Branch: tip.branch, Commit: tip.sha, Title: tip.title, By: tip.author}
		started, _ := announced(u.own(tip.sha, ""), tip.branch)
		if a := tip.notice; a != nil && a.title != "" {
			started = &workCommit{sha: a.id, title: a.title, time: a.began}
		}
		if started != nil {
			e.Title = started.title
		}
		if first {
			e.Time = tip.time // nothing was written down before, so this can be long ago
		}
		switch c := u.commits[tip.sha]; {
		case asked:
			e.Kind, e.ID, e.Title = WorkHandedOver, q.marker, q.Title
			if first {
				e.Time = q.Time
			}
		case c.drops == tip.branch:
			e.Kind = WorkDropped
		case started != nil && started.sha == tip.sha:
			e.Kind = WorkStarted
		case started != nil && !seen:
			first := e
			first.Kind, first.Commit, first.Time = WorkStarted, started.sha, started.time
			events = append(events, first)
		}
		events = append(events, e)
	}
	for _, name := range slices.Sorted(maps.Keys(gone)) {
		e := Event{Kind: WorkGone, Branch: name, Commit: gone[name], Why: "the branch was deleted"}
		if there, err := o.repo.ref(protocol.Branches + name); err != nil {
			return nil, err
		} else if there != "" {
			e.Why = o.branch + " has all of it"
		}
		events = append(events, e)
	}
	return events, nil
}

// stageEvents says what happened to a stage between two reports about it.
func stageEvents(stage string, was, now *Report) (events []Event) {
	add := func(e Event) {
		e.Stage = stage
		events = append(events, e)
	}
	before := was.Checks
	if now.State == "checking" && (was.State != "checking" || was.Target != now.Target) {
		add(Event{Kind: StageChecking, Commit: now.Target})
		before = nil
	}
	if len(before) != len(now.Checks) {
		before = make([]CheckStatus, len(now.Checks))
	}
	for i, c := range now.Checks {
		if e, ok := checkEvent(before[i], c); ok {
			e.Commit = now.Target
			add(e)
		}
	}
	if now.State == "failed" && (was.State != "failed" || was.Target != now.Target) {
		e := Event{Kind: StageFailed, Commit: now.Target}
		for _, c := range now.Checks {
			if c.State == "failed" {
				e.Checks = append(e.Checks, c.Name)
			}
		}
		add(e)
	}
	if now.Error != was.Error {
		if now.Error != "" {
			add(Event{Kind: StageStuck, Commit: now.Target, Why: now.Error})
		} else {
			add(Event{Kind: StageUnstuck, Commit: now.Target})
		}
	}
	if !slices.Equal(now.Skipped, was.Skipped) {
		if len(now.Skipped) > 0 {
			add(Event{Kind: SettingsSkipped, Why: saySkipped("trib watch", now.Skipped)})
		} else {
			add(Event{Kind: SettingsKnown, Why: strings.Join(was.Skipped, ", ")})
		}
	}
	for _, d := range now.Disproved {
		if !slices.Contains(was.Disproved, d) {
			add(Event{Kind: EvidenceDisproved, Check: d.Check, Commit: d.Commit})
		}
	}
	for _, s := range now.Searches {
		i := slices.IndexFunc(was.Searches, func(o SearchStatus) bool { return o.Command == s.Command })
		var o SearchStatus
		if i >= 0 {
			o = was.Searches[i]
		}
		if s.Answer == "" && (i < 0 || o.Answer != "") {
			add(Event{Kind: SearchStarted, Check: s.Check, Among: s.Among})
		}
		if s.Answer != "" && s.Answer != o.Answer {
			e := Event{Kind: SearchAnswered, Check: s.Check, Among: s.Among, Why: s.Answer}
			if s.Culprit != "" {
				e.Commits = []string{s.Culprit}
			}
			add(e)
		}
	}
	return events
}

// checkEvent says what happened to a check, if anything did.
func checkEvent(was, now CheckStatus) (e Event, ok bool) {
	if was.State == now.State && was.Evidence == now.Evidence {
		return e, false
	}
	e = Event{Check: now.Name}
	switch {
	case now.State == "running":
		e.Kind = CheckStarted
	case now.State == "failed":
		e.Kind, e.Seconds = CheckFailed, now.Seconds
	case now.State == "passed" && (now.Evidence != "" || now.Reused):
		e.Kind, e.Evidence = CheckSkipped, now.Evidence
	case now.State == "passed":
		e.Kind, e.Seconds = CheckPassed, now.Seconds
	default:
		return e, false
	}
	return e, true
}

// queueEvents says what happened to the queue between two reports about it. about returns
// an event with what is known about the work in a request.
func queueEvents(was, now *QueueReport, about func(kind EventKind, request RequestID) Event) (events []Event) {
	checking := func(r *QueueReport) []RequestID {
		if r.Checking == nil {
			return nil
		}
		return append([]RequestID{r.Checking.Request}, r.With...)
	}
	trying := checking(now)
	run := func(r *QueueReport) Run {
		if r.Run == nil {
			return Run{} // an older trib said so
		}
		return *r.Run
	}
	// Moving an ahead run into the primary slot continues the same checks.
	in := run(now)
	promoted := in.ID != "" && slices.ContainsFunc(was.Groups, func(t Trial) bool { return t.Run.ID == in.ID })
	if !promoted && (!slices.Equal(checking(was), trying) || in != run(was)) {
		for _, request := range trying {
			e := about(WorkChecking, request)
			e.Among, e.Run, e.From, e.Base = len(trying), in.ID, in.From, in.Base
			events = append(events, e)
		}
	}
	for _, t := range now.Groups {
		if slices.ContainsFunc(was.Groups, func(o Trial) bool { return o.Since.Equal(t.Since) && slices.Equal(o.Requests, t.Requests) }) {
			continue
		}
		for _, request := range t.Requests {
			e := about(WorkChecking, request)
			e.Among, e.Run, e.From, e.Base = len(t.Requests), t.Run.ID, t.Run.From, t.Run.Base
			events = append(events, e)
		}
	}
	for _, v := range now.Returned {
		if was.returned(v.Request) == nil {
			e := about(WorkReturned, v.Request)
			e.Why, e.Checks, e.Run = v.Why, v.Checks, v.Run
			events = append(events, e)
		}
	}
	for _, v := range slices.Concat(now.Held, now.Probing, now.Behind, now.Aside) {
		if o, _ := was.hold(v.Request); o == nil || o.Why != v.Why {
			e := about(WorkHeld, v.Request)
			if e.Why, e.Checks, e.Run = v.Why, v.Checks, v.Run; v.Refused {
				e.Kind = WorkReturned
			} else if verdict(now.Aside, v.Request) != nil {
				e.State = asideState
			}
			events = append(events, e)
		}
	}
	for _, v := range slices.Concat(was.Held, was.Probing, was.Behind, was.Aside) {
		if hold, _ := now.hold(v.Request); hold == nil && now.returned(v.Request) == nil {
			// Work that isn't in line any more has other events.
			if e := about(WorkReleased, v.Request); e.Branch != "" {
				events = append(events, e)
			}
		}
	}
	for _, branch := range slices.Sorted(maps.Keys(now.First)) {
		f, known := now.First[branch], false
		for before, w := range was.First { // the name changes when the branch goes on
			known = known || w.Time.Equal(f.Time) && (before == branch || earlierOf(before) == branch || earlierOf(branch) == before)
		}
		if !known {
			events = append(events, Event{Kind: WorkPrioritized, Branch: branch, Title: f.Title, By: f.By, Why: f.Why})
		}
	}
	switch {
	case was.Stopped == nil && now.Stopped != nil:
		events = append(events, Event{Kind: LineStopped, Commit: now.Stopped.Commit, Checks: now.Stopped.Checks, Why: now.Stopped.String()})
	case was.Stopped != nil && now.Stopped == nil:
		events = append(events, Event{Kind: LineStarted})
	}
	for _, part := range []struct {
		what     string
		was, now bool
		by       func() *Paused
	}{
		{pausedLanding, was.Pause.landing(), now.Pause.landing(), func() *Paused { return now.Pause.Landing }},
		{pausedNew, was.Pause.refuses(), now.Pause.refuses(), func() *Paused { return now.Pause.New }},
	} {
		if e := (Event{Kind: QueuePaused, State: part.what}); part.now && !part.was {
			e.By, e.Why = part.by().By, part.by().Why
			events = append(events, e)
		} else if part.was && !part.now {
			e.Kind = QueueResumed
			if now.Pause != nil && now.Pause.Lifted != nil {
				e.By, e.Why = now.Pause.Lifted.By, now.Pause.Lifted.Why
			}
			events = append(events, e)
		}
	}
	if q := now.Quarantine; q != nil && !q.open() && was.Quarantine.open() {
		e := Event{Kind: QuarantineEnded, Commit: q.Commit}
		for _, o := range q.Out {
			e.Commits = append(e.Commits, o.Commit)
		}
		events = append(events, e)
	}
	if was.Error != now.Error {
		if now.Error != "" {
			events = append(events, Event{Kind: LandingStuck, Why: now.Error})
		} else {
			events = append(events, Event{Kind: LandingUnstuck})
		}
	}
	return append(events, pullEvents(was.Pulls, now.Pulls)...)
}

// pullEvents says what happened to pull requests between two answers about them.
func pullEvents(was, now *Pulls) (events []Event) {
	if now == nil || now.Error != "" {
		return nil // no answer doesn't mean that they are gone
	}
	if was == nil {
		was = &Pulls{}
	}
	for _, branch := range slices.Sorted(maps.Keys(now.Open)) {
		p, o := now.Open[branch], was.Open[branch]
		e := Event{Kind: PullOpened, Branch: branch, Title: p.Title, ID: fmt.Sprint(p.Number), URL: p.URL}
		if o.Number != p.Number {
			events = append(events, e)
			o.Reviews = nil
		}
		for _, r := range p.Reviews {
			if !slices.ContainsFunc(o.Reviews, func(b adapter.Review) bool {
				// Without a time, what they looked at tells one review from the next.
				return b.By == r.By && b.Says == r.Says && b.Time.Equal(r.Time) && (!r.Time.IsZero() || b.Commit == r.Commit)
			}) {
				e.Kind, e.By, e.Commit, e.State = PullReviewed, r.By, r.Commit, "approved"
				if r.Says != adapter.Approved {
					e.State = "sent back"
				}
				events = append(events, e)
			}
		}
	}
	for _, branch := range slices.Sorted(maps.Keys(was.Open)) {
		if o := was.Open[branch]; now.Open[branch].Number != o.Number {
			e := Event{Kind: PullClosed, Branch: branch, Title: o.Title, ID: fmt.Sprint(o.Number), URL: o.URL}
			if c := now.Closed[branch]; c.Number == o.Number {
				e.State = "closed"
				if c.Merged {
					e.State = "merged"
				}
			}
			events = append(events, e)
		}
	}
	return events
}
