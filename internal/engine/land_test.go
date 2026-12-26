package engine

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

func TestLandingSubject(t *testing.T) {
	a, b := twoMachines(t)
	a.work("topic", "file", "")
	if err := a.Land(t.Context(), "main", LandOptions{Title: "Show pull requests", Wait: WaitOptions{NoWait: true}}); err != nil {
		t.Fatal(err)
	}
	b.mustTick()
	landed := b.queued().Landed[0]
	if got := b.git("log", "-1", "--format=%s", landed.Commit); got != "Show pull requests" || landed.Title != got || landed.Branch != "topic" {
		t.Fatalf("subject %q, landing %+v", got, landed)
	}
}

func TestSubmitRecognizesMergedTipFromWork(t *testing.T) {
	f := newFixture(t)
	f.git("switch", "-qc", "topic")
	head := f.more("topic")
	f.git("switch", "-q", "main")
	f.git("merge", "--no-ff", "-qm", "merge topic", "topic")
	if work, err := f.repo.work("main", head); err != nil || len(work) != 0 {
		t.Fatal(work, err)
	}
	before := gitRuns(f.repo.Dir)
	got, err := f.submit(t.Context(), f.repo.submissionState("main"), submission{Head: git.CommitID(head), Base: "main", Branch: "topic"})
	if err != nil || got != head {
		t.Fatal(got, err)
	}
	if n := gitRuns(f.repo.Dir) - before; n != 0 {
		t.Fatalf("ran Git %d times with the empty range already known", n)
	}
}

// land hands over f's branch and waits for the answer.
func (f *fixture) land() error {
	return f.Land(context.Background(), "main", LandOptions{Again: true, Wait: WaitOptions{Interval: 20 * time.Millisecond}})
}

// handOver is land without the waiting.
func (f *fixture) handOver() {
	f.t.Helper()
	if err := f.Land(context.Background(), "main", LandOptions{Again: true, Wait: WaitOptions{NoWait: true}}); err != nil {
		f.t.Fatal(err)
	}
}

// work commits a file on a new branch off the remote's main.
func (f *fixture) work(branch, file, content string) {
	f.t.Helper()
	f.git("fetch", "-q", "origin")
	f.git("switch", "-q", "-c", branch, "origin/main")
	f.write(file, content)
	f.git("commit", "-q", "-m", "add "+file)
}

// tick is one round of landing, by a machine that knows only what was published.
func (f *fixture) tick() error {
	f.t.Helper()
	t := newTrib(f.repo, f.backend, f.out)
	t.version = f.version
	return tickWith(t)
}

func tickWith(t *Trib) error {
	ctx := context.Background()
	ref, _, err := t.sync(ctx, "main")
	if err != nil {
		return err
	}
	return (&lander{Trib: t, branch: "main"}).nextSettled(ctx, ref)
}

// nextSettled also waits until it is clear whether the environment made work fail.
func (l *lander) nextSettled(ctx context.Context, ref string) error {
	_, err := l.next(ctx, ref)
	for err == nil && len(l.probes) > 0 {
		<-l.probes[0].done
		_, err = l.next(ctx, ref)
	}
	return err
}

func (f *fixture) queued() *Queue {
	f.t.Helper()
	s, err := f.Snapshot(context.Background(), "main")
	if err != nil {
		f.t.Fatal(err)
	}
	return s.Queue
}

func (f *fixture) remoteMain() string {
	return f.atRemote("refs/heads/main")
}

func TestSubmissionKeepsItsRequestState(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("work", "file", "work")
	a.handOver()
	head := a.git("rev-parse", "HEAD")

	state := a.repo.submissionState("main")
	original, returned, err := state.requestStatus("work", head)
	if err != nil || original.id == "" || returned {
		t.Fatalf("initial request = %+v, returned = %t, error = %v", original, returned, err)
	}

	ctx := context.Background()
	if err := a.Land(ctx, "main", LandOptions{Title: "Updated request", Wait: WaitOptions{NoWait: true}}); err != nil {
		t.Fatal(err)
	}
	markers, err := a.repo.markers("main")
	if err != nil {
		t.Fatal(err)
	}
	replacement, ok := requestFor(markers, "work", head)
	if !ok || replacement.id == original.id || replacement.title != "Updated request" {
		t.Fatalf("replacement request = %+v", replacement)
	}
	data, err := json.Marshal(QueueReport{Returned: []Verdict{
		{Request: RequestID(original.id)}, {Request: RequestID(replacement.id)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.repo.publish(ctx, protocol.Queue+"main", string(data), true); err != nil {
		t.Fatal(err)
	}

	if m, returned, err := state.requestStatus("work", head); err != nil || m.id != original.id || returned {
		t.Fatalf("same submission sees %+v, returned = %t, error = %v", m, returned, err)
	}
	fresh := a.repo.submissionState("main")
	if m, returned, err := fresh.requestStatus("work", head); err != nil || m.id != replacement.id || !returned {
		t.Fatalf("next submission sees %+v, returned = %t, error = %v", m, returned, err)
	}
}

func TestLandReusesEvidence(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		base := a.remoteMain()
		a.git("switch", "-q", "-c", "work")
		a.write("x", "")
		if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "add x", "--author", "Ann <ann@example.com>"}); err != nil {
			t.Fatal(err)
		}
		stop := b.watch()
		if err := a.land(); err != nil {
			t.Fatalf("%v\n%s", err, b.out)
		}
		landed := a.remoteMain()
		eventually(t, "the tag follows", func() bool { return a.sharedTag() == landed })
		stop()
		// b may have checked the first commit before the work arrived.
		if a.runs() > 2 {
			t.Errorf("ran the check %d times, want no more for landing", a.runs())
		}
		if got, want := a.git("log", "-1", "--format=%P", landed), base+" "+a.git("rev-parse", "work"); got != want {
			t.Errorf("parents = %s, want %s", got, want)
		}
		q := a.queued()
		if len(q.Requests) != 0 || len(q.Landed) != 1 || q.Landed[0].Commit != landed || q.Landed[0].Branch != "work" || q.Landed[0].Title != "add x" {
			t.Errorf("queue = %+v", q)
		}
		if out := a.out.String(); !strings.Contains(out, "landed on main as "+short(landed)) {
			t.Errorf("got:\n%s", out)
		}
		if err := a.land(); err != nil { // again, with nothing new
			t.Error(err)
		}
		if a.remoteMain() != landed {
			t.Error("landed the same work twice")
		}
	}, a, b)
}

// The connection can go down after a push got there, but before trib land hears of it.
func TestHandingOverAgainAfterALostReply(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	before := a.git("rev-parse", "HEAD")
	a.handOver()
	name := protocol.RequestPrefix("main") + "work"
	asked := a.atRemote(name)
	if asked == "" || a.git("rev-parse", "HEAD") != before || a.atRemote("refs/heads/work") != before {
		t.Fatal("submission must publish a request and leave the branch unchanged")
	}
	a.handOver()
	if got := a.atRemote(name); got != asked {
		t.Errorf("handed over %s, want the %s that is in line", got, asked)
	}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if a.atRemote(name) != "" || b.git("rev-parse", a.remoteMain()+"^2") != before {
		t.Error("landing must consume the request and merge only the original branch")
	}
	if q := a.queued(); len(q.Requests) != 0 || len(q.Landed) != 1 {
		t.Errorf("queue = %+v", q)
	}
}

func TestWorkInLineLandsTogether(t *testing.T) {
	a, b := timedMachines(t)
	a.work("one", "one", "")
	a.earlierRequest()
	a.handOver()
	a.work("alpha", "two", "")
	a.handOver()
	if q := a.queued(); len(q.Requests) != 2 || q.Requests[0].Branch != "one" || q.Requests[1].State != "waiting" {
		t.Fatalf("queue = %+v", q)
	}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	q := a.queued()
	if len(q.Landed) != 2 || q.Landed[0].Branch != "alpha" || q.Landed[1].Branch != "one" || q.Landed[1].Waited < 1 || q.Landed[1].Together != 2 {
		t.Fatalf("queue = %+v", q)
	}
	if a.runs() != 1 {
		t.Errorf("ran the check %d times, want 1", a.runs())
	}
	// The last merge carries the evidence, so verifying main has nothing left to do.
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if a.runs() != 1 {
		t.Error("checked landed work again")
	}
	timings := a.see().Timings
	if len(timings) != 1 || timings[0].By != "land" {
		t.Errorf("timings = %+v", timings)
	}
}

func TestOnlyTheBrokenWorkOfABatchIsHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		for _, name := range []string{"w1", "w2", "w3", "w4", "w5", "w6", "w7", "w8"} {
			file, content := name, ""
			switch name {
			case "w4":
				file = "broken"
			case "w2", "w6":
				file, content = "same", name+"\n" // only the first of them can land
			}
			a.work(name, file, content)
			a.handOver()
		}
		stop := b.watch()
		eventually(t, "the queue is done", func() bool {
			q := a.queued()
			return len(q.Landed) == 6 && len(q.Requests) == 2 && q.Requests[0].State == "returned" && q.Requests[1].State == "returned"
		})
		stop()
		for _, r := range a.queued().Requests {
			want := map[string]string{"w4": "good failed", "w2": "conflicts with main", "w6": "conflicts with main"}[r.Branch]
			if want == "" || !strings.Contains(r.Why, want) {
				t.Errorf("%s was handed back: %s", r.Branch, r.Why)
			}
		}
		if _, err := a.repo.git("cat-file", "-e", a.remoteMain()+":broken"); err == nil {
			t.Error("broken work landed")
		}
	}, a, b)
}

// flakyBackend fails the first few runs whatever they check.
type flakyBackend struct {
	Backend
	fails int
}

func (f *flakyBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	res, err := f.Backend.Run(ctx, job, out)
	if f.fails > 0 {
		f.fails--
		res.Passed = false
	}
	return res, err
}

func TestAFlukeIsNotHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil { // so that main is known to pass
		t.Fatal(err)
	}
	a.work("work", "x", "")
	a.handOver()
	b.backend = &flakyBackend{b.backend, 1}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if q := a.queued(); len(q.Landed) != 1 {
		t.Errorf("queue = %+v\n%s", q, b.out)
	}
}

func TestConflictIsHandedBackUntilFixed(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("one", "same", "1\n")
		a.handOver()
		a.git("switch", "-q", "main")
		a.work("two", "same", "2\n")
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
		a.handOver()
		landed := a.remoteMain()
		for range 2 { // each a new process
			if err := b.tick(); err != nil {
				t.Fatal(err)
			}
		}
		if n := strings.Count(b.out.String(), "handed back"); n != 1 {
			t.Errorf("handed back %d times, want 1:\n%s", n, b.out)
		}
		if a.remoteMain() != landed {
			t.Error("main moved")
		}
		q := a.queued()
		if len(q.Requests) != 1 || q.Requests[0].State != "returned" || !strings.Contains(q.Requests[0].Why, "conflicts with main") || !strings.HasSuffix(q.Requests[0].Why, " in same") {
			t.Fatalf("queue = %+v", q)
		}

		a.repo.git("merge", "-q", "origin/main") // conflicts
		a.write("same", "2\n")                   // keep ours, which leaves the files as they were
		if err := a.Commit(context.Background(), CommitOptions{}, []string{"-m", "merge main"}); err != nil {
			t.Fatal(err)
		}
		stop := b.watch()
		if err := a.land(); err != nil {
			t.Errorf("%v\n%s", err, b.out)
		}
		stop()
	}, a, b)
}

func TestAConflictIsHandedBackBeforeOtherWorkIsChecked(t *testing.T) {
	a, b := twoMachines(t)
	for _, name := range []string{"w1", "w2", "w3"} {
		file := name
		if name == "w3" {
			file = "same"
		}
		a.work(name, file, name+"\n")
		a.handOver()
	}
	a.git("switch", "-q", "--detach", "origin/main")
	a.write("same", "other\n")
	a.git("commit", "-q", "-m", "clash")
	a.git("push", "-q", "origin", "HEAD:main")
	// Only the first is tried, and its check never gets an answer.
	machine := newTrib(b.repo, stuckBackend{}, b.out)
	ref, _, err := machine.sync(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	l := &lander{Trib: machine, branch: "main", batch: batchPolicy{limit: 1}}
	if _, err := l.next(context.Background(), ref); err == nil {
		t.Fatal("the check got an answer")
	}
	for _, r := range a.queued().Requests {
		if want := map[string]QueueState{"w3": "returned"}[r.Branch]; want != "" && r.State != want || want == "" && r.State != "waiting" {
			t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
		}
	}
}

// stuckBackend can't run anything.
type stuckBackend struct{}

func (stuckBackend) Run(context.Context, Job, io.Writer) (Result, error) {
	return Result{}, errors.New("nowhere to run")
}

func TestFailingWorkIsHandedBackAndTheRestLands(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("bad", "broken", "")
		a.handOver()
		a.work("good", "fine", "")
		stop := b.watch()
		if err := a.land(); err != nil {
			t.Errorf("%v\n%s", err, b.out)
		}
		a.git("switch", "-q", "bad")
		a.git("commit", "-q", "--allow-empty", "-m", "try again")
		if err := a.land(); !errors.Is(err, ErrReturned) {
			t.Errorf("err = %v, want ErrReturned", err)
		}
		stop()
		if out := a.out.String(); !strings.Contains(out, "handed back: good failed once merged with main at") || strings.Contains(out, "without this work") {
			t.Errorf("got:\n%s", out)
		}
		if _, err := a.repo.git("cat-file", "-e", a.remoteMain()+":broken"); err == nil {
			t.Error("broken work landed")
		}
	}, a, b)
}

func TestBrokenMainIsNotBlamedOnTheWorkAndCanBeFixed(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		a.push("broken") // straight past the queue
		a.work("innocent", "x", "")
		a.handOver()
		a.work("bystander", "y", "")
		a.handOver()
		a.git("switch", "-q", "-c", "fix", "origin/main")
		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "fix")
		stop := b.watch()
		if err := a.land(); err != nil {
			t.Errorf("%v\n%s", err, b.out)
		}
		stop()
		for _, r := range a.queued().Requests {
			if r.State == "returned" && !strings.Contains(r.Why, "good fails without this work too") {
				t.Errorf("%s was handed back: %s", r.Branch, r.Why)
			}
		}
	}, a, b)
}

func TestChangingTheCommitTakesWorkBack(t *testing.T) {
	a, b := twoMachines(t)
	before := a.remoteMain()
	a.work("work", "x", "")
	a.handOver()
	a.git("commit", "-q", "--amend", "-m", "not yet")
	a.git("push", "-q", "--force", "origin", "work")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if a.remoteMain() != before || len(a.queued().Requests) != 0 {
		t.Error("landed work that was taken back")
	}
}

// moveBackend pushes to main while the first check runs.
type moveBackend struct {
	Backend
	move func()
}

func (m *moveBackend) Run(ctx context.Context, job Job, out io.Writer) (Result, error) {
	if m.move != nil {
		m.move()
		m.move = nil
	}
	return m.Backend.Run(ctx, job, out)
}

func TestLandAgainWhenMainMoves(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	a.handOver()
	a.git("switch", "-q", "main")
	b.backend = &moveBackend{b.backend, func() { a.push("sneaky") }}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if a.remoteMain() != a.git("rev-parse", "main") {
		t.Fatal("landing overwrote a newer main")
	}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	a.git("fetch", "-q", "origin")
	a.git("cat-file", "-e", "origin/main:sneaky")
	a.git("cat-file", "-e", "origin/main:x")
}

// Work can have what someone just pushed to main, before the machine that lands it knows.
func TestLandOnTopOfWhatTheWorkBuildsOn(t *testing.T) {
	a, b := twoMachines(t)
	was := a.remoteMain()
	a.push("sneaky")
	sneaky := a.remoteMain()
	a.work("work", "x", "")
	a.handOver()
	ctx := context.Background()
	c := newTrib(b.repo, b.backend, b.out)
	ref, _, err := c.sync(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	b.git("update-ref", ref, was)
	if _, err := (&lander{Trib: c, branch: "main"}).next(ctx, ref); err != nil {
		t.Fatal(err)
	}
	b.mustTick()
	a.wantLanded("work")
	a.git("fetch", "-q", "origin")
	if line, err := a.repo.mainline("origin/main"); err != nil || !slices.Contains(line, sneaky) {
		t.Errorf("main's first parents pass by what was pushed: %v, %v", line, err)
	}
}

func TestRefusedLandingIsShownAndDoesNotStopVerifying(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		remote := a.git("remote", "get-url", "origin")
		hook := filepath.Join(remote, "hooks", "update")
		os.MkdirAll(filepath.Dir(hook), 0o755)
		if err := os.WriteFile(hook, []byte("#!/bin/sh\ntest $1 != refs/heads/main\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		main := a.remoteMain()
		a.work("work", "x", "")
		a.handOver()
		stop := b.watch()
		eventually(t, "the reason shows", func() bool { return strings.Contains(a.queued().Error, "hook declined") })
		eventually(t, "main is verified anyway", func() bool { return a.sharedTag() == main })
		os.Remove(hook)
		eventually(t, "the work lands", func() bool { q := a.queued(); return len(q.Landed) == 1 && q.Error == "" })
		stop()
		if a.runs() != 2 {
			t.Errorf("ran the check %d times, want 2", a.runs())
		}
		// The pass was remembered across attempts, and so was its evidence.
		if msg := a.git("log", "-1", "--format=%B", a.remoteMain()); !strings.Contains(msg, trailerName+": good passed") {
			t.Errorf("no evidence in:\n%s", msg)
		}
	}, a, b)
}

func TestBrokenConfigIsHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "trib.yaml", "stages: []\n")
	a.handOver()
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if q := a.queued(); len(q.Requests) != 1 || !strings.Contains(q.Requests[0].Why, "no stages defined") {
		t.Errorf("queue = %+v", q)
	}
}

func TestLandNeedsABranch(t *testing.T) {
	a, _ := twoMachines(t)
	if err := a.land(); err == nil || !strings.Contains(err.Error(), "already on main") {
		t.Errorf("err = %v", err)
	}
}

func TestWaitingCanStopAndGoOn(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	wait := func(limit time.Duration) error {
		return a.Land(context.Background(), "main", LandOptions{Wait: WaitOptions{Timeout: limit, Interval: 20 * time.Millisecond}})
	}
	if err := wait(200 * time.Millisecond); !errors.Is(err, ErrWaiting) {
		t.Fatalf("err = %v\n%s", err, a.out)
	}
	if out := a.out.String(); !strings.Contains(out, "still queued; to go on waiting, run trib land -wait 90s again") {
		t.Errorf("got:\n%s", out)
	}
	asked := a.git("rev-parse", "work")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if err := wait(time.Minute); err != nil {
		t.Fatal(err)
	}
	if a.git("rev-parse", "work") != asked || a.landed() != "work" {
		t.Error("handed it over twice")
	}
}

// If only the answer to a push gets lost, what it brought has landed all the same.
func TestLandingCountsIfTheReplyIsLost(t *testing.T) {
	a, b := twoMachines(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	a.work("work", "x", "")
	a.handOver()
	remote := strings.TrimSpace(a.git("remote", "get-url", "origin"))
	hook := filepath.Join(remote, "hooks", "post-receive") // it runs once the refs have moved
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nif grep -q refs/heads/main; then kill -9 $PPID; fi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	before := a.remoteMain()
	b.tick()
	if a.remoteMain() == before {
		t.Fatalf("nothing landed:\n%s", b.out)
	}
	if out := b.out.String(); strings.Contains(out, "trying again") || !strings.Contains(out, "landed ") {
		t.Errorf("want it to know that the work landed:\n%s", out)
	}
}

func TestRetryKeepsWorkAndTitle(t *testing.T) {
	a, b := twoMachines(t)
	a.work("topic/fix", "trib.yaml", "stages: []\n")
	head := a.git("rev-parse", "HEAD")
	if err := a.Land(context.Background(), "main", LandOptions{Title: "A better title", Wait: WaitOptions{NoWait: true}}); err != nil {
		t.Fatal(err)
	}
	b.mustTick()
	a.wantState("returned", "no stages")
	name := protocol.RequestPrefix("main") + "topic/fix"
	first := a.atRemote(name)
	a.handOver()
	q := a.queued()
	if len(q.Requests) != 1 || len(q.Branches) != 0 || q.Requests[0].Title != "A better title" || q.Requests[0].State != "waiting" || q.Requests[0].SHA != head || a.atRemote(name) == first {
		t.Fatalf("retry = %+v", q)
	}
}

func TestPreparedLanding(t *testing.T) {
	for _, action := range []string{"publish", "withdraw", "fail"} {
		t.Run(action, func(t *testing.T) {
			a, b := twoMachines(t)
			base := a.remoteMain()
			file := "one"
			if action == "fail" {
				file = "broken"
			}
			a.work("work", file, "")
			a.handOver()
			if action == "publish" {
				a.work("second", "another", "")
				a.handOver()
			}
			l := lander{Trib: b.Trib, branch: "main"}
			result := &attempt{head: base}
			runs := a.runs()
			batch, err := l.planLanding(base, b.queued().Requests, result)
			if err != nil || batch == nil || a.runs() != runs || a.remoteMain() != base {
				t.Fatalf("planning: %+v, %v, runs %d", result, err, a.runs())
			}
			ready, err := l.prepareLanding(t.Context(), batch)
			if err != nil || a.remoteMain() != base || a.runs() == runs {
				t.Fatalf("checking: %+v, %v, runs %d", result, err, a.runs())
			}
			if action == "fail" {
				if ready != nil || len(result.failed) == 0 {
					t.Fatalf("failed checks yielded %v, result %+v", ready, result)
				}
				return
			}
			if ready == nil {
				t.Fatalf("nothing to publish: %+v", result)
			}
			if action == "withdraw" {
				a.git("commit", "-q", "--amend", "-m", "something else")
				a.git("push", "-q", "--force", "origin", "work")
			}
			commits, err := ready.apply(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if action == "withdraw" {
				if len(commits) != 0 || a.remoteMain() != base {
					t.Fatalf("published withdrawn work: %v", commits)
				}
				return
			}
			if len(commits) != 2 || a.remoteMain() != commits[1] {
				t.Fatalf("expected both merges to land: %v", commits)
			}
			if b.git("rev-parse", commits[1]+"^{tree}") != b.git("rev-parse", batch.verification.target+"^{tree}") {
				t.Fatalf("didn't publish the checked tree: %v", commits)
			}
		})
	}
}

func TestWithdrawDuringChecks(t *testing.T) {
	a, b := twoMachines(t)
	base := a.remoteMain()
	a.work("work", "one", "")
	a.handOver()
	batch := b.queued().Requests
	if len(batch) != 1 {
		t.Fatal("missing request")
	}
	a.write("two", "")
	a.git("commit", "-q", "--amend", "-m", "one and two")
	a.git("push", "-q", "--force", "origin", "work")
	l := lander{Trib: b.Trib, branch: "main"}
	if result, err := l.land(context.Background(), base, batch); err != nil || result.landed {
		t.Fatalf("outdated batch = %+v, %v", result, err)
	}
	b.mustTick()
	if a.remoteMain() != base || a.atRemote(protocol.RequestPrefix("main")+"work") != "" {
		t.Fatal("withdrawn work landed or its request survived")
	}
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
}

func TestOnlyTheRequestMarkerHandsWorkOver(t *testing.T) {
	a, b := twoMachines(t)
	a.work("legacy", "one", "")
	a.git("commit", "-q", "--allow-empty", "-m", "old client\n\nTrib-Land: main")
	legacy := a.git("rev-parse", "HEAD")
	a.git("push", "-q", "origin", "legacy")
	a.work("current", "two", "")
	a.handOver()
	b.mustTick()
	a.wantLanded("current")
	if on, err := a.repo.contains(a.remoteMain(), legacy); err != nil || on {
		t.Fatalf("trailer alone landed work: %v, %v", on, err)
	}
}

func TestReplacingRequestProtectsItFromCleanup(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	a.handOver()
	a.git("commit", "--amend", "-qm", "withdraw")
	a.git("push", "-q", "--force", "origin", "work")
	b.queued()
	scan, err := b.repo.scan("main", a.remoteMain())
	stale := scan.stale
	if err != nil || len(stale) != 1 {
		t.Fatalf("stale requests = %v, %v", stale, err)
	}
	a.handOver()
	name := protocol.RequestPrefix("main") + "work"
	replacement := a.atRemote(name)
	l := lander{Trib: b.Trib, branch: "main"}
	l.cleanRequests(context.Background(), stale)
	if a.atRemote(name) != replacement {
		t.Fatal("deleted the replacement")
	}
	b.mustTick()
	a.wantLanded("work")
}

// refuse makes the remote turn down pushes to some refs, by shell pattern.
func (f *fixture) refuse(refs string) {
	f.t.Helper()
	hook := filepath.Join(f.git("remote", "get-url", "origin"), "hooks", "update")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ncase $1 in "+refs+") exit 1;; esac\n"), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func TestRejectedRequestLeavesBranchAlone(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("work", "x", "")
	head := a.git("rev-parse", "HEAD")
	a.refuse("refs/trib/requests/*|refs/heads/*")
	err := a.Land(context.Background(), "main", LandOptions{Wait: WaitOptions{NoWait: true}})
	if err == nil || !strings.Contains(err.Error(), "hook declined") {
		t.Fatalf("expected request rejection, got %v", err)
	}
	if a.git("rev-parse", "HEAD") != head || a.atRemote("refs/heads/work") != "" {
		t.Fatal("partial submission")
	}
}

// Agents often work where they can push branches and nothing else.
func TestLandWhereOnlyBranchesCanBePushed(t *testing.T) {
	a, b := twoMachines(t)
	a.refuse("refs/trib/requests/*")
	name := "refs/heads/" + protocol.RequestBranchPrefix("main") + "work"
	a.work("work", "x", "")
	head := a.git("rev-parse", "HEAD")
	a.handOver()
	if a.git("rev-parse", "HEAD") != head || a.atRemote("refs/heads/work") != head || a.atRemote(name) == "" {
		t.Fatalf("the request isn't on a branch of its own:\n%s", a.out)
	}
	q := a.queued()
	if len(q.Requests) != 1 || q.Requests[0].Branch != "work" || q.Requests[0].SHA != head || len(q.Branches) != 0 {
		t.Errorf("in line: %+v, worked on: %+v", q.Requests, q.Branches)
	}

	// Changing it takes it back.
	a.git("commit", "-q", "--amend", "-m", "something else")
	a.git("push", "-q", "--force", "origin", "work")
	b.mustTick()
	if a.atRemote(name) != "" || len(a.queued().Requests) != 0 {
		t.Error("the request survived")
	}
	a.handOver()
	b.mustTick()
	a.wantLanded("work")
	if a.atRemote(name) != "" {
		t.Error("the request is still there after landing")
	}
}

// The same work can be asked for in both ways, from different machines. The last one counts.
func TestRequestsInBothPlaces(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	a.earlierRequest()
	a.handOver()
	a.refuse("refs/trib/requests/*")
	if err := a.Land(context.Background(), "main", LandOptions{Title: "A better title", Wait: WaitOptions{NoWait: true}}); err != nil {
		t.Fatal(err)
	}
	if q := a.queued().Requests; len(q) != 1 || q[0].Title != "A better title" {
		t.Errorf("in line: %+v", q)
	}
	if err := os.RemoveAll(filepath.Join(a.git("remote", "get-url", "origin"), "hooks")); err != nil {
		t.Fatal(err)
	}
	b.mustTick()
	a.wantLanded("work")
	if refs := a.remote("for-each-ref", protocol.Requests, "refs/heads/"+protocol.RequestBranches); refs != "" {
		t.Errorf("left behind: %s", refs)
	}
}

func TestPriorityNeedsARequestMarker(t *testing.T) {
	a, _ := twoMachines(t)
	a.work("work", "x", "")
	head := a.git("rev-parse", "HEAD")
	a.refuse("refs/trib/requests/*|refs/heads/trib/requests/*")
	err := a.Prioritize(t.Context(), "main", "", Priority{By: "Ann"})
	if err == nil || !strings.Contains(err.Error(), "hook declined") {
		t.Fatalf("expected request rejection, got %v", err)
	}
	if a.git("rev-parse", "HEAD") != head || a.atRemote("refs/heads/work") != "" || len(a.queued().Requests) != 0 {
		t.Fatal("rejected priority changed the branch or queued ordinary work")
	}
}

func TestObserverListsOnlyWatchedRefs(t *testing.T) {
	a, _ := twoMachines(t)
	o := observer{Trib: a.Trib, branch: "main"}
	read := func() string {
		t.Helper()
		before := gitRuns(a.repo.Dir)
		got, err := o.observedRefs()
		if err != nil || gitRuns(a.repo.Dir) != before {
			t.Fatalf("listing ran Git or failed: %v", err)
		}
		return got
	}
	head := a.git("rev-parse", "HEAD")
	want := head + " refs/remotes/origin/main\n"
	if got := read(); got != want {
		t.Fatalf("initial refs = %q, want %q", got, want)
	}
	a.git("tag", "ignored")
	a.git("update-ref", protocol.RequestPrefix("other")+"topic", head)
	a.git("pack-refs", "--all")
	if got := read(); got != want {
		t.Fatalf("unrelated refs changed listing: %q", got)
	}
	ref := protocol.RequestPrefix("main") + "topic"
	a.git("update-ref", ref, head)
	if got := read(); got != want+head+" "+ref+"\n" {
		t.Fatalf("missed request: %q", got)
	}
}

func TestObserverSeesRequestWithoutBranchMovement(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("work", "origin/main", "x")
	head := a.git("rev-parse", "HEAD")
	o := observer{Trib: b.Trib, branch: "main"}
	known := newKnownWork()
	known.take(Event{Kind: WorkPushed, Branch: "work", Commit: head})
	for _, title := range []string{"first", "revised"} {
		if err := a.Land(context.Background(), "main", LandOptions{Title: title, Wait: WaitOptions{NoWait: true}}); err != nil {
			t.Fatal(err)
		}
		b.queued()
		events, err := o.changed(known.Tips, known.Handed, a.remoteMain(), false)
		if err != nil || len(events) != 1 || events[0].Kind != WorkHandedOver || events[0].Commit != head || events[0].Title != title {
			t.Fatalf("events = %+v, %v", events, err)
		}
		known.take(events[0])
		if again, err := o.changed(known.Tips, known.Handed, a.remoteMain(), false); err != nil || len(again) != 0 {
			t.Fatalf("repeated events = %+v, %v", again, err)
		}
	}
}

func TestWaitingFetchesOnlyQueueRefs(t *testing.T) {
	a, b := twoMachines(t)
	a.work("topic", "new", "")
	head := a.git("rev-parse", "HEAD")
	refs := []string{protocol.Queue + "main", protocol.Workers + "main", protocol.RequestPrefix("main") + "topic"}
	event := protocol.Events + "main"
	a.git("push", "-q", "origin", "topic", "HEAD:main", "HEAD:"+refs[0], "HEAD:"+refs[1], "HEAD:"+refs[2], "HEAD:"+event)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := b.await(ctx, "main", "topic", head, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	for _, ref := range append(refs, protocol.Branches+"topic", remoteBranchRef("main")) {
		if got, err := b.repo.ref(ref); err != nil || got != head {
			t.Errorf("waiting fetched %s at %s, want %s: %v", ref, got, head, err)
		}
	}
	if got, err := b.repo.ref(event); err != nil || got != "" || b.repo.fetchedWithin(time.Minute) {
		t.Fatalf("queue poll refreshed unrelated history or recorded a full fetch: %q, %v", got, err)
	}
	if err := b.repo.fetch(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	if got, err := b.repo.ref(event); err != nil || got != head {
		t.Fatalf("full fetch missed event history: %q, %v", got, err)
	}
}

func TestWaitingQueueSkipsBranchDetails(t *testing.T) {
	a, b := twoMachines(t)
	a.work("one", "one", "")
	a.handOver()
	a.work("two", "two", "")
	a.handOver()
	a.work("other", "other", "")
	a.git("push", "-q", "origin", "HEAD")
	full := b.queued()
	if len(full.Requests) != 2 || len(full.Branches) == 0 {
		t.Fatal("missing queue details")
	}
	light, err := b.repo.queueProgress("main", b.remoteMain())
	if err != nil {
		t.Fatal(err)
	}
	if len(light.Requests) != len(full.Requests) || light.Branches != nil || light.Landed != nil {
		t.Fatal("wrong waiting queue")
	}
	for i, r := range light.Requests {
		want := full.Requests[i]
		if r.SHA != want.SHA || r.State != want.State || r.Next != want.Next {
			t.Fatalf("waiting for %+v, status says %+v", r, want)
		}
	}
}

func TestWorkThatWasHandedBackKeepsItsPlace(t *testing.T) {
	a, b := twoMachines(t)
	tick := func() {
		t.Helper()
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	line := func(want string) {
		t.Helper()
		var got []string
		for _, q := range a.queued().Requests {
			got = append(got, q.Branch)
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%v are in line, want %s", got, want)
		}
	}
	a.work("one", "same", "1\n")
	a.handOver()
	a.git("switch", "-q", "main")
	a.work("two", "same", "2\n")
	tick()
	a.earlierRequest()
	a.handOver()
	tick()
	a.wantState("returned", "conflicts with main")

	a.git("switch", "-q", "main")
	a.work("three", "other", "3\n")
	a.handOver()
	a.git("switch", "-q", "two")
	a.repo.git("merge", "-q", "origin/main") // conflicts
	a.write("same", "2\n")
	a.git("add", "same")
	a.git("commit", "-q", "-m", "merge main")
	a.handOver()
	line("two three")

	tick()
	line("")
	a.write("more", "2\n")
	a.git("add", "more")
	a.git("commit", "-q", "-m", "go on")
	a.git("switch", "-q", "-c", "four", "origin/main")
	a.write("last", "4\n")
	a.git("add", "last")
	a.git("commit", "-q", "-m", "last")
	a.earlierRequest()
	a.handOver()
	a.git("switch", "-q", "two")
	a.handOver()
	line("four two")
}
