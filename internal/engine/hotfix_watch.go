package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// hotfixer lands hotfixes and looks after them, apart from the rest of Watch. They can't
// wait for what else is being checked.
type hotfixer struct {
	*Trib
	branch string // the main one
	every  time.Duration
	by     map[string]*stageHotfixes // by stage
	moved  bool                      // it has pushed something since the last fetch
	// unhurried runs what hotfixes landed without. It gives way to landing.
	unhurried Backend
	said      string // the last problem, so that it is only mentioned once
}

// stageHotfixes tracks one environment and its background checks.
type stageHotfixes struct {
	*lander
	unhurried Backend
	mu        sync.Mutex // guards what follows
	kept      hotfixReport
	busy      bool // whether those checks are running
	wg        sync.WaitGroup
}

// startHotfixing does that until ctx is cancelled. The returned function waits for the end.
func (t *Trib) startHotfixing(ctx context.Context, branch string, every time.Duration) (wait func()) {
	h := &hotfixer{Trib: newTrib(t.repo, inHurry(t.backend), t.out), branch: branch, every: every, by: map[string]*stageHotfixes{}, unhurried: behindOf(t.backend)}
	h.events, h.page = t.events, t.page
	done := make(chan struct{})
	go func() {
		defer close(done)
		// This and promoting take turns with the rest of Watch, instead of all at once.
		select {
		case <-ctx.Done():
			return
		case <-time.After(every / 3):
		}
		for {
			busy, err := h.round(ctx)
			problem := ""
			if err != nil {
				problem = err.Error()
			}
			if problem != "" && problem != h.said && ctx.Err() == nil {
				fmt.Fprintf(h.out, "trouble with hotfixes: %s\n", problem)
			}
			h.said = problem
			pause := every
			if busy && err == nil {
				pause = 0
			}
			select {
			case <-ctx.Done():
				for _, s := range h.by {
					s.wg.Wait()
				}
				return
			case <-time.After(pause):
			}
		}
	}()
	return func() { <-done }
}

func (h *hotfixer) round(ctx context.Context) (busy bool, err error) {
	ref := h.repo.at(h.branch)
	config, err := h.repo.config(ref)
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(config.Stages, func(s Stage) bool { return s.Environment != "" }) {
		return false, nil
	}
	// The rest of Watch fetches too, unless it is busy with something.
	if h.moved || !h.page.recentFetch(h.repo, h.every) {
		if err := h.repo.fetch(ctx, h.branch); err != nil {
			return false, err
		}
		h.moved = false
	}
	var errs []error
	for _, stage := range config.Stages[1:] {
		if stage.Environment == "" {
			continue
		}
		more, err := h.tend(ctx, config, ref, stage)
		if err != nil && ctx.Err() == nil {
			errs = append(errs, fmt.Errorf("%s: %w", stage.Name, err))
		}
		busy = busy || more
	}
	h.moved = h.moved || busy
	return busy, errors.Join(errs...)
}

// stage restores the last published reports once per environment.
func (h *hotfixer) stage(ctx context.Context, ref, name, firstStage string) (*stageHotfixes, error) {
	if s := h.by[name]; s != nil {
		return s, nil
	}
	branch := hotfixBranch(name)
	s := &stageHotfixes{lander: &lander{
		Trib:   newTrib(h.repo, h.backend, h.out),
		branch: branch, hotfix: name, main: ref, every: h.every,
	}, unhurried: h.unhurried}
	s.events, s.page = h.events, h.page
	s.live = &reporter{wake: make(chan struct{}, 1)}
	s.live.open(h.repo, firstStage, false)
	if err := h.events.claim(ctx, strings.TrimPrefix(protocol.Queue, protocol.Root)+branch); err != nil {
		return nil, err
	}
	h.events.takeOver(ctx, h.repo, protocol.Queue+branch, &s.report)
	data, _ := json.Marshal(s.report)
	s.published = string(data)
	s.report.RequestRefs, s.report.RequestBranches = true, true
	if err := h.events.takeOver(ctx, h.repo, protocol.Hotfixes+name, &s.kept); err != nil {
		return nil, err
	}
	h.by[name] = s

	return s, nil
}

// tend moves the hotfixes of a stage along by one step.
func (h *hotfixer) tend(ctx context.Context, config *Config, ref string, stage Stage) (busy bool, err error) {
	branch := hotfixBranch(stage.Name)
	tip, err := h.repo.ref(h.repo.at(branch))
	if err != nil {
		return false, err
	}
	asked, err := h.repo.markers(branch)
	if err != nil || tip == "" && len(asked) == 0 {
		return false, err
	}
	_, running, err := h.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return false, err
	}
	if running == "" {
		return false, fmt.Errorf("it isn't known what it runs, so nothing can go on top of that")
	}
	s, err := h.stage(ctx, ref, stage.Name, config.Stages[0].Name)
	if err != nil {
		return false, err
	}
	if gone, err := s.track(ctx, ref, tip, running); err != nil {
		return false, err
	} else if gone {
		return true, nil
	}
	if tip != "" {
		if err := s.makeUp(ctx, ref, tip); err != nil {
			return false, err
		}
	}
	if len(asked) == 0 {
		return false, nil
	}
	// Whatever is being deployed now is what the next one has to go on top of.
	if deploying, err := h.deploying(stage.Name); err != nil || deploying {
		return false, err
	}
	head := tip
	if head == "" {
		head = running
	}
	busy, err = s.landNext(ctx, config, ref, head)
	s.report.Checking, s.report.With, s.report.Run, s.report.Error = nil, nil, nil, ""
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	} else if err != nil {
		s.report.Error = err.Error()
	}
	return busy, errors.Join(err, s.publish(ctx))
}

// deploying says whether a promotion of a stage is under way.
func (t *Trib) deploying(stage string) (bool, error) {
	id, asked, err := t.asked(stage)
	if err != nil || id == "" {
		return false, err
	}
	rep, err := t.repo.promotions(stage)
	if err != nil {
		return false, err
	}
	now := rep.answer(id)
	return now.Ended == nil && (now.ID != "" || time.Since(asked.Time) < AskFresh), nil
}

// advancesHotfix keeps the branch when deployment moves forward along
// its first-parent history. A rollback or a release from another line
// retires the branch. The caller filters out unchanged deployments.
func advancesHotfix(newestFirst []string, base, previous, running string) bool {
	line := append(slices.Clone(newestFirst), base)
	current, prior := slices.Index(line, running), slices.Index(line, previous)
	return current >= 0 && (prior < 0 || current <= prior)
}

// track ends the hotfix branch once the environment has moved on from it, to something that
// came another way or back to what it ran before. It reports whether it did that.
func (s *stageHotfixes) track(ctx context.Context, ref, tip, running string) (gone bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.kept.Running
	if was == running {
		return false, nil
	}
	next := hotfixReport{Running: running, Runs: s.kept.Runs}
	if tip == "" {
		return false, s.keep(ctx, next, nil)
	}
	base, own, err := s.repo.offLine(tip, ref)
	if err != nil {
		return false, err
	}
	if advancesHotfix(own, base, was, running) {
		return false, s.keep(ctx, next, nil)
	}
	next.Runs = nil
	name := git.Branch(s.branch)
	with := git.Transaction{{Ref: name, Old: tip}}
	if err := s.keep(ctx, next, with); err != nil {
		return false, err
	}
	fmt.Fprintf(s.out, "%s runs %s now, so its hotfix branch is gone\n", s.hotfix, short(running))
	return true, nil
}

// keep shares a new report. It needs mu.
func (s *stageHotfixes) keep(ctx context.Context, rep hotfixReport, with git.Transaction) error {
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	events := changing(nil, strings.TrimPrefix(protocol.Hotfixes, protocol.Root)+s.hotfix, data)
	events[0].must = len(with) > 0
	if err := s.events.flush(ctx, with, events...); err != nil {
		return err
	}
	s.kept = rep
	s.page.tell()
	return nil
}

// landNext lands the oldest hotfix that was handed over, or hands it back. They go one at a
// time, because each can skip other checks.
func (s *stageHotfixes) landNext(ctx context.Context, config *Config, ref, head string) (busy bool, err error) {
	requests, stale, err := s.repo.scan(s.branch, head)
	if err != nil {
		return false, err
	}
	s.cleanRequests(ctx, stale)
	s.about = map[RequestID]Request{}
	for _, q := range requests {
		s.about[q.id()] = q
	}
	s.report.Returned = slices.DeleteFunc(s.report.Returned, func(v Verdict) bool { return s.about[v.Request].SHA == "" })
	was := s.report.Behind
	s.report.Behind = nil
	if len(requests) == 0 {
		return false, nil
	}
	u, err := s.repo.unlanded(s.branch, head, requests)
	if err != nil {
		return false, err
	}
	if err := s.learnPulls(ctx, config, u, requests); err != nil {
		return false, err
	}
	for _, q := range requests {
		if verdict(s.report.Returned, q.id()) != nil {
			continue
		}
		v, err := s.approval(u, config, head, q)
		if err != nil {
			return false, err
		}
		if v != nil {
			v.Request, v.Time = q.id(), time.Now()
			if old := verdict(was, q.id()); old != nil && old.Why == v.Why {
				v.Time = old.Time
			}
			s.report.Behind = append(s.report.Behind, *v)
			continue
		}
		why, err := s.repo.stray(q.SHA, head, ref)
		if err != nil {
			return false, err
		}
		if why == "" {
			if q.skipped, q.why, err = s.repo.skips(head + ".." + q.SHA); err != nil {
				return false, err
			}
			if len(q.skipped) > 0 && q.why == "" {
				why = fmt.Sprintf("it skips %s and doesn't say why. Add a trailer %s: with the reason", strings.Join(q.skipped, ", "), reasonTrailer)
			}
		}
		if why == "" {
			if why, err = s.meetsRules(ref, head, &q); err != nil {
				return false, err
			}
		}
		if why != "" {
			s.handBack(Verdict{Request: q.id(), Time: time.Now(), Why: why})
			return true, nil
		}
		a, err := s.land(ctx, head, []Request{q})
		switch {
		case err != nil:
			return false, err
		case a.landed:
			s.events.record(Event{Kind: HotfixLanded, Stage: s.hotfix, Commit: a.commits[0], Branch: q.Branch, Title: q.Title, By: q.Author, Checks: q.skipped, Why: q.why, Run: a.run.ID, Base: a.run.Base})
		case len(a.conflicts) > 0:
			s.handBack(a.conflicts[0])
		case a.why != "":
			s.handBack(Verdict{Request: q.id(), Time: time.Now(), Why: a.why, Log: a.output, Checks: names(a.failed), Run: a.run.ID})
		}
		return true, nil // or the environment changed, and it goes on top of something else
	}
	return false, nil
}

// meetsRules says why a hotfix can't be checked as it is, if so: it skips what it needs, or
// lacks answers. It adds the answers to the request.
func (s *stageHotfixes) meetsRules(ref, head string, q *Request) (why string, err error) {
	rules, err := s.repo.hotfixRules(ref, s.hotfix, head)
	if err != nil {
		return "", err
	}
	if why := rules.refuses(q.skipped); why != "" {
		return why, nil
	}
	if q.marker != "" {
		message, err := s.repo.git("log", "-1", "--format=%B", q.marker)
		if err != nil {
			return "", err
		}
		q.attested = readAttestation(message)
	}
	if open := q.attested.unanswered(rules.asks); len(open) > 0 {
		return fmt.Sprintf("a hotfix for %s needs answers that this lacks: %s Hand it over with trib land -hotfix %s, which says how to give them", s.hotfix, strings.Join(open, " "), s.hotfix), nil
	}
	return "", nil
}

// movedOn says whether the environment changed since a hotfix was put on top of what runs
// there, or is about to.
func (l *lander) movedOn(ctx context.Context, head string) (bool, error) {
	if err := l.repo.fetch(ctx, strings.TrimPrefix(l.main, remoteBranchRef(""))); err != nil {
		return false, err
	}
	now, err := l.repo.newest(l.branch)
	if err != nil || now != head {
		return err == nil, err
	}
	_, running, err := l.repo.tag(Stage{Name: l.hotfix}.EnvironmentTag())
	if err != nil {
		return false, err
	}
	if on, err := l.repo.contains(head, running); err != nil || !on {
		return err == nil, err
	}
	return l.deploying(l.hotfix)
}

// retryHotfix lets a hotfix that was handed back have another go, once the branch has changed
// so that this may help. Nobody hands it over, so nobody can do that again.
func (l *lander) retryHotfix(head string, requests []Request) error {
	for _, q := range requests {
		v := verdict(l.report.Returned, q.id())
		if !isHotfixBranch(q.Branch) || v == nil || l.retried == head {
			continue
		}
		l.retried = head
		if len(v.Checks) > 0 && !strings.Contains(v.Why, brokenAnyway) {
			continue // it is the hotfix that fails
		}
		_, why, err := l.repo.merge(head, q.SHA, l.branch)
		if err != nil {
			return err
		}
		if why == "" {
			l.report.Returned = slices.DeleteFunc(l.report.Returned, func(o Verdict) bool { return o.Request == q.id() })
		}
	}
	return nil
}

// byHand is what to add if a hotfix couldn't be merged into the main branch.
func (q Request) byHand(branch string) string {
	var fixes []string
	for _, fix := range q.mends {
		fixes = append(fixes, short(fix))
	}
	return fmt.Sprintf(". This is a hotfix, so %s needs it before the next promotion. Merge %s into a branch off %s by hand and land that, "+
		"or land a better fix that says %s: %s", branch, short(q.SHA), branch, hotfixTrailer, strings.Join(fixes, ", "))
}
