package engine

import (
	"os"
	"testing"
	"time"
)

// known says what is known about each check of a commit, as stage/check:by.
func (f *fixture) known(commit string) (all []string) {
	f.t.Helper()
	p, err := newTrib(f.repo, f.backend, f.out).Prove(f.t.Context(), "main", commit)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, c := range p.Checks {
		all = append(all, c.Stage+"/"+c.Check+":"+string(c.By))
		if c.By != ProofNone && c.In == "" {
			f.t.Errorf("%s passed nowhere", c.Check)
		}
	}
	return all
}

func (f *fixture) wantKnown(commit string, want ...string) {
	f.t.Helper()
	if got := f.known(commit); len(got) != len(want) {
		f.t.Fatalf("%s: %v, want %v", commit, got, want)
	} else {
		for i := range want {
			if got[i] != want[i] {
				f.t.Errorf("%s: %v, want %v", commit, got, want)
			}
		}
	}
}

func TestProveIsOnlyAboutTheCommit(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	a.believesAnyone()
	first := a.git("rev-parse", "main")
	b.git("pull", "-q")
	b.write("a", "")
	if err := b.Commit(t.Context(), CommitOptions{}, []string{"-m", "a"}); err != nil {
		t.Fatal(err)
	}
	b.git("push", "-q", "origin", "main")
	second := b.git("rev-parse", "main")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	staging.running.Store(second)
	if err := b.Run(t.Context(), "main", "staging"); err != nil {
		t.Fatal(err)
	}
	b.wantKnown(second, "fast/good:commit", "staging/up:run", "production/live:none")
	// The later pass has the first commit in it, but nothing ran on that one.
	b.wantKnown(first, "fast/good:none", "staging/up:none", "production/live:none")
	if _, err := b.Prove(t.Context(), "main", "nothing"); err == nil {
		t.Error("proves a commit that isn't there")
	}
}

func TestProveLeavesOutWhatWasDisproved(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.check("echo ran >> LOG; test ! -e LOG.outage")
		a.git("push", "-q", "origin", "main")
		if err := b.run(); err != nil {
			t.Fatal(err)
		}
		head := a.git("rev-parse", "main")
		b.wantKnown(head, "fast/good:run")
		os.WriteFile(a.log+".outage", nil, 0o644)
		b.schedule.interval = time.Millisecond
		stop := b.watch()
		defer stop()
		eventually(t, "the pass doesn't count", func() bool { return b.known(head)[0] == "fast/good:none" })
	}, a, b)
}
