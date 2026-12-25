package engine

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// Evidence that was disproved because of a passing problem has to count again, or the check
// would run for the same files forever.
func TestDisprovedEvidenceCountsAgainOnceItPassesFromNothing(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.check("echo ran >> LOG; test ! -e LOG.outage")
		a.git("push", "-q", "origin", "main")
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		head := a.git("rev-parse", "main")
		key := evidenceKey(a.git("rev-parse", "main^{tree}"), a.command())
		os.WriteFile(a.log+".outage", nil, 0o644)
		b.schedule.interval = time.Millisecond
		stop := b.watch()
		eventually(t, "the pass is disproved", func() bool { return b.disproved("fast", key) })
		stop()
		config, _ := b.repo.config(head)
		planned := func(on *Trib) plannedCheck {
			checks, err := on.planChecks(config, config.Stages[0], head, map[EvidenceKey]string{key: head})
			if err != nil {
				t.Fatal(err)
			}
			return checks[0]
		}
		if c := planned(b.Trib); c.evidence != "" || !b.doubts(c) {
			t.Errorf("still counts: %+v", c)
		}
		// Someone who only looks sees the same.
		if c := planned(newTrib(b.repo, b.backend, b.out)); c.evidence != "" {
			t.Error("status would show the evidence")
		}
		os.Remove(a.log + ".outage")
		if _, err := b.runChecks(context.Background(), head, []plannedCheck{planned(b.Trib)}, nil); err != nil {
			t.Fatal(err)
		}
		if c := planned(b.Trib); c.evidence != head || b.doubts(c) {
			t.Errorf("doesn't count again: %+v", c)
		}
	}, a, b)
}

func TestCommitSaysHowOftenACheckFailedFirst(t *testing.T) {
	f := newFixture(t)
	f.check("echo ran >> LOG; test -e LOG.ok")
	f.write("a", "")
	for range 2 {
		again := newTrib(f.repo, f.backend, f.out) // each try is another process
		if err := again.Commit(context.Background(), CommitOptions{}, []string{"-m", "a"}); !errors.Is(err, ErrChecksFailed) {
			t.Fatalf("err = %v, want ErrChecksFailed", err)
		}
	}
	os.WriteFile(f.log+".ok", nil, 0o644)
	if err := newTrib(f.repo, f.backend, f.out).Commit(context.Background(), CommitOptions{}, []string{"-m", "a"}); err != nil {
		t.Fatal(err)
	}
	if got := parseTrailers(f.git("log", "-1", "--format=%B")); len(got) != 1 || got[0].failed != 2 {
		t.Errorf("evidence is %+v, want 2 failures", got)
	}
	s, err := f.snapshot("main", "main", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Stages[0].Flaky; len(got) != 1 || got[0].By != "commit" || got[0].Commit != f.git("rev-parse", "main") {
		t.Errorf("shows %+v", got)
	}

}

func TestAFlukeWhileLandingIsRecordedAndTold(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		told := hooked(t, a, b)
		stop := b.watch()
		eventually(t, "main is verified", func() bool { return b.verified("fast") })
		stop()
		b.backend = &flakyBackend{b.backend, 1}
		stop = b.watch()
		defer stop()
		a.work("work", "new", "")
		sha := a.git("rev-parse", "HEAD")
		if err := a.land(); err != nil {
			t.Fatal(err)
		}
		eventually(t, "the hook hears of it", func() bool { return strings.Join(events(told()), " ") == "flaky" })
		in := told()[0].Break
		if in.Kind != "flaky" || in.Branch != "work" || in.Commit != sha || len(in.Checks) != 1 || len(in.Reproduce) == 0 {
			t.Errorf("told %+v", in)
		}
		if got := parseTrailers(b.git("log", "-1", "--format=%B", "origin/main")); len(got) != 1 || got[0].failed != 1 {
			t.Errorf("evidence is %+v, want 1 failure", got)
		}
	}, a, b)
}

func TestTheHookHearsOfDisprovedEvidence(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		told := hooked(t, a, b)
		config, _ := os.ReadFile(a.repo.Dir + "/trib.yaml")
		a.write("trib.yaml", strings.Replace(string(config), "if test -e broken", "if test -e "+a.log+".outage", 1))
		a.git("commit", "-q", "-m", "depend on something else")
		a.git("push", "-q", "origin", "main")
		b.schedule.interval = time.Hour
		stop := b.watch()
		eventually(t, "it passes from nothing", func() bool { c := a.see().Clean; return c != nil && len(c.Failed) == 0 })
		stop()
		os.WriteFile(a.log+".outage", nil, 0o644)
		head := a.git("rev-parse", "main")
		// It came with evidence, so only the check from nothing notices.
		a.write("new", "")
		a.git("commit", "-q", "-m", "new", "--trailer", trailer("good", evidenceKey(a.git("write-tree"), a.command()), time.Second))
		a.git("push", "-q", "origin", "main")
		b.schedule.interval = time.Millisecond
		stop = b.watch()
		defer stop()
		eventually(t, "the hook hears of it", func() bool { return strings.Contains(strings.Join(events(told()), " "), "disproved") })
		for _, in := range told() {
			if in.Event == "disproved" && (in.Break.Commit == head || !strings.Contains(in.Break.Output, "it is broken")) {
				t.Errorf("told %+v", in)
			}
		}
		events, err := b.events.log.read()
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range events {
			found = found || e.Kind == EvidenceDisproved && e.Check == "good"
		}
		if !found {
			t.Error("the events don't mention it")
		}
	}, a, b)
}
