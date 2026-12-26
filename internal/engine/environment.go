package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// recheckAfter is how long trib leaves a check alone that failed in an
// environment. Unlike files, an environment can recover without a new commit.
const recheckAfter = 5 * time.Minute

// maxRecheck is how long that gets for other stages, where it doubles each time.
const maxRecheck = time.Hour

var environmentClient = &http.Client{Timeout: 10 * time.Second}

var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// runningAt asks a stage's environment at its address which commit it runs.
func runningAt(ctx context.Context, stage Stage) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, stage.Environment, nil)
	if err != nil {
		return "", err
	}
	res, err := environmentClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("asking what %s is running: %w", stage.Name, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking what %s is running: %s answered %s", stage.Name, stage.Environment, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 128))
	if err != nil {
		return "", fmt.Errorf("asking what %s is running: %w", stage.Name, err)
	}
	commit := strings.TrimSpace(string(body))
	if !commitID.MatchString(commit) {
		return "", fmt.Errorf("asking what %s is running: %s didn't answer with a full commit hash", stage.Name, stage.Environment)
	}
	return commit, nil
}

// observe moves an environment's tag to the commit that it says it runs. The tag
// can move back, because an environment can.
func (t *Trib) observe(ctx context.Context, ref string, stage Stage, shared bool) error {
	commit, err := t.running(ctx, ref, stage, time.Now().Add(-askEvery))
	if err != nil {
		return err
	}
	known, err := t.repo.contains(ref, commit)
	if err == nil && !known {
		// A hotfix can get there before it gets to the branch.
		if tip, _ := t.repo.ref(t.repo.at(hotfixBranch(stage.Name))); tip != "" {
			known, err = t.repo.contains(tip, commit)
		}
	}
	if err != nil || !known {
		return fmt.Errorf("%s is running %s, which isn't on %s", stage.Name, short(commit), strings.TrimPrefix(strings.TrimPrefix(ref, "refs/remotes/"), "refs/heads/"))
	}
	defer t.repo.lockRefs()()
	tag := stage.EnvironmentTag()
	raw, was, err := t.repo.tag(tag)
	if err != nil || was == commit {
		return err
	}
	if shared {
		if err := t.repo.pushTag(ctx, tag, commit, raw); err != nil {
			return err
		}
	}
	if err := t.repo.moveTag(tag, commit, raw); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "%s is now running %s\n", stage.Name, short(commit))
	return nil
}

// reached returns the newest commit that a stage may verify. For the first stage
// that is the newest on the branch. Any other stage only takes commits that passed
// the one before it, and if it has an environment, only the one running there or one
// that would be the same there. If there is no such commit, it returns why.
//
// It is early if what runs there can't pass yet but may later, and then why is what it
// hasn't done. The stage may check that commit already. See EarlyPass.
func (t *Trib) reached(config *Config, stage Stage, head string) (commit, why string, early bool, err error) {
	before, ok := config.Before(stage)
	if !ok {
		return head, "", false, nil
	}
	passes, err := t.repo.stagePasses(before)
	if err != nil {
		return "", "", false, err
	}
	if stage.Environment == "" {
		if passes.latest == "" {
			why = "nothing has passed " + before.Name + " yet"
		}
		return passes.latest, why, false, nil
	}
	_, running, err := t.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return "", "", false, err
	}
	if running == "" {
		return "", "nobody has asked it what it is running yet", false, nil
	}
	commit, lacks, err := t.eligible(config, stage, head, passes, running)
	switch {
	case err != nil || commit != "":
		return commit, "", false, err
	case lacks != "":
		return running, lacks, true, nil
	}
	return "", fmt.Sprintf("it is running %s, which has no recorded pass for %s", short(running), before.Name), false, nil
}

// eligible returns the commit that a stage can pass because of what its environment runs or
// ran. If there is none yet, lacks is what has to happen first.
func (t *Trib) eligible(config *Config, stage Stage, head string, passes stagePasses, ran string) (commit, lacks string, err error) {
	commit, early, err := t.passedBefore(config, passes, ran)
	if err != nil {
		return "", "", err
	}
	if commit == "" {
		if fix, err := t.runsHotfix(head, stage.Name, ran); err != nil {
			return "", "", err
		} else if fix {
			commit = ran
		} else if early {
			before, _ := config.Before(stage)
			return "", "passed " + before.Name, nil
		}
	}
	if commit == "" || !stage.Lands {
		return commit, "", nil
	}
	p, err := t.place(commit, stage)
	if err != nil || p.pending == 0 {
		return commit, "", err
	}
	landed, err := t.repo.landedWork(ran, head)
	if err != nil || landed {
		return commit, "", err
	}
	return "", lacksLanding, nil
}

// passedBefore returns the commit that passed an earlier stage and is, or would be the same
// as, one that an environment runs or ran. If there is none, early says whether there can
// still be one: a stage doesn't go back to commits that it skipped.
func (t *Trib) passedBefore(config *Config, passes stagePasses, ran string) (commit string, early bool, err error) {
	if passes.latest == "" {
		return "", true, nil
	}
	if ok, err := t.repo.contains(passes.latest, ran); err != nil || !ok {
		return "", err == nil, err
	}
	same, err := t.sameAs(config, ran, passes.latest)
	if err != nil {
		return "", false, err
	}
	// A newer pass alone says nothing about an older deployment. Use an
	// equivalent ignored-files target only if that target was itself verified.
	for _, c := range []string{same, ran} {
		if passes.verified(c) {
			return c, false, nil
		}
	}
	return "", false, nil
}

// sameAs returns the newest commit, up to another one, that would be the same in an
// environment as the one running there, because all since then only changed ignored files.
func (t *Trib) sameAs(config *Config, running, upTo string) (string, error) {
	if len(config.Ignore) == 0 || running == upTo {
		return running, nil
	}
	args := []string{"rev-list", "--first-parent", "--reverse", running + ".." + upTo, "--"}
	out, err := t.repo.git(append(args, pathspecs(config.Needed())...)...)
	if err != nil {
		return "", err
	}
	same := upTo
	if first, _, _ := strings.Cut(out, "\n"); first != "" {
		if same, err = t.repo.commit(first + "^1"); err != nil {
			return "", err
		}
	}
	// What runs there may come from a branch, and then the line doesn't lead through it.
	if after, err := t.repo.contains(same, running); err != nil || !after {
		return running, err
	}
	return same, nil
}

// passedThere marks the checks that passed in an environment on an earlier commit that is
// the same there, so a commit that only changes ignored files needs none of them again.
func (t *Trib) passedThere(p *plan) error {
	if p.tagged == "" || p.running == p.target || p.pending == 0 {
		return nil
	}
	if since, err := t.repo.contains(p.tagged, p.running); err != nil || !since {
		return err
	}
	then, err := t.repo.config(p.tagged)
	if err != nil {
		return nil // it can't say what passed there
	}
	stage, err := then.Stage(p.stage.Name)
	if err != nil {
		return nil
	}
	for i, c := range p.checks {
		if slices.Contains(stage.Checks, c.name) && then.Used(stage, c.name).Command() == c.Command() {
			p.checks[i].evidence = p.tagged
		}
	}
	return nil
}

// follower keeps verifying one of the later stages while Watch gets on with the
// first. Those stages are the slow ones, and mustn't hold up landing.
type follower struct {
	*Trib
	stage string
	stop  func()
	idle  chan struct{} // holds a token unless a round is under way
	next  time.Time     // this and the rest are only touched by whoever holds the token
	began time.Time     // when the last round did
	wait  time.Duration
}

// followers are the later stages a Watch is following.
type followers struct {
	mu sync.Mutex
	by map[string]*follower // by name
}

// all returns them as they are now, because landing goes on while more can come.
func (fs *followers) all() []*follower {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return slices.Collect(maps.Values(fs.by))
}

// meanwhile keeps starting rounds until stop is called, while Watch is busy with work to
// land or with the first stage. That can take minutes, and an environment that changes in
// the meantime shouldn't wait for it.
func (fs *followers) meanwhile(ctx context.Context, t *Trib, branch, ref string, shared bool, every time.Duration) (stop func()) {
	busy, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-busy.Done():
				return
			case <-time.After(every):
			}
			// If this fails, it does again once Watch gets to it, which then says so.
			fs.tick(ctx, t, branch, ref, shared, every)
		}
	}()
	return func() { cancel(); <-done }
}

// tick starts a round for each later stage that isn't already busy with one.
func (fs *followers) tick(ctx context.Context, t *Trib, branch, ref string, shared bool, every time.Duration) error {
	head, err := t.repo.commit(ref)
	if err != nil {
		return err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return err
	}
	fs.mu.Lock()
	defer fs.mu.Unlock()
	for _, stage := range config.Stages[1:] {
		f := fs.by[stage.Name]
		if f == nil {
			backend := behindOf(t.backend)
			if stage.Environment != "" {
				backend = apart(t.backend) // it looks at something that runs elsewhere
			}
			f = &follower{Trib: t.watchTask(backend), stage: stage.Name, idle: make(chan struct{}, 1), wait: every}
			f.reverts = t.reverts
			f.clean, f.schedule.interval = t.clean, t.schedule.interval
			f.stop = f.startReporting(ctx)
			f.idle <- struct{}{}
			fs.by[stage.Name] = f
		}
		select {
		case <-f.idle:
		default:
			continue
		}
		if time.Now().Before(f.next) && !f.changedSince(stage, f.began) {
			f.idle <- struct{}{}
			continue
		}
		f.began = time.Now()
		go func() {
			defer func() { f.idle <- struct{}{} }()
			p, err := f.step(ctx, branch, ref, f.stage, shared)
			if ctx.Err() == nil {
				f.wait = verificationWait(every, f.wait, err)
				f.reportOutcome(p, err, f.wait)
				if err != nil {
					f.next = time.Now().Add(f.wait)
				}
			}
		}()
	}
	return nil
}

// changedSince says whether a promotion got to an environment since then. One that couldn't
// say what it runs may well be able to now.
func (t *Trib) changedSince(stage Stage, since time.Time) bool {
	if !stage.Deploys() {
		return false
	}
	rep, err := t.repo.promotions(stage.Name)
	return err == nil && len(rep.Past) > 0 && rep.Past[0].State == PromotionStateDone && rep.Past[0].Ended.After(since)
}

// close waits for every round to end, once the context they run in is cancelled.
func (fs *followers) close() {
	for _, f := range fs.all() {
		<-f.idle
		f.searches.wg.Wait()
		f.stop()
	}
}

var errMoved = errors.New("the environment changed")

// stillRunning makes sure that checks were about the commit they were meant for.
func (t *Trib) stillRunning(ctx context.Context, ref string, stage Stage, commit string) error {
	now, err := t.running(ctx, ref, stage, time.Now())
	if err == nil && now != commit {
		return errMoved
	}
	return err
}
