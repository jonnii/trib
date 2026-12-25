package engine

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dependent returns two machines whose checks also fail while down says so.
func dependent(t *testing.T) (a, b *fixture, down func(bool)) {
	t.Helper()
	flag := filepath.Join(t.TempDir(), "down")
	a, b = healing(t, `checks:
  good: test ! -e `+flag+` -o -e cure || { echo no database; exit 1; }; echo ran >> LOG; test ! -e broken
stages:
  - name: fast
    checks: [good]
`)
	b.quarantines, b.reverts = true, false
	return a, b, func(is bool) {
		t.Helper()
		if is {
			if err := os.WriteFile(flag, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Remove(flag); err != nil {
			t.Fatal(err)
		}
	}
}

// unharmed makes sure that no work was blamed for the environment.
func unharmed(t *testing.T, b *fixture) {
	t.Helper()
	for _, bad := range []string{"handed back", "reverting", "quarantined in"} {
		if strings.Contains(b.out.String(), bad) {
			t.Errorf("%s:\n%s", bad, b.out)
		}
	}
}

func TestLineStopsWhenGoodWorkFailsOnAGoodBranch(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		main := a.remoteMain()
		a.work("one", "one", "")
		a.handOver()
		down(true)
		stop := b.watch()
		eventually(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		eventually(t, "it is tried again", func() bool { s := a.queued().Stopped; return s != nil && s.Tries > 0 })
		s := a.queued().Stopped
		if s.Commit != main || !slices.Equal(s.Checks, []string{"good"}) || !strings.Contains(s.Output, "no database") {
			t.Errorf("stopped = %+v", s)
		}
		got := a.explained()
		if len(got) != 1 || got[0].Kind != "stopped" || got[0].Commit != main || len(got[0].Reproduce) == 0 {
			t.Errorf("explained %+v", got)
		}
		if a.remoteMain() != main {
			t.Error("main moved")
		}
		down(false)
		eventually(t, "it starts again and the work lands", func() bool { return a.files() == "one trib.yaml" && a.queued().Stopped == nil })
		stop()
		unharmed(t, b)
	}, a, b)
}

// The commits on main fail for the same reason, but so does the one before them.
func TestLineStopsInsteadOfAQuarantineOrARevert(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		b.reverts = true
		down(true)
		a.pushAll("x", "y")
		main := a.remoteMain()
		stop := b.watch()
		eventually(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
		a.waiting("one", "one")
		eventually(t, "it is tried", func() bool { s := a.queued().Stopped; return s != nil && len(s.Tried) == 1 })
		if a.remoteMain() != main {
			t.Error("main moved")
		}
		down(false)
		eventually(t, "all of it is there", func() bool { return a.files() == "one trib.yaml x y" && b.verified("fast") })
		stop()
		unharmed(t, b)
		if o := a.see().Outages; len(o) != 1 || o[0].Response != "stop" || o[0].Ended == nil {
			t.Errorf("outages = %+v", o)
		}
	}, a, b)
}

func TestLineStopsWithoutOtherResponses(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		b.quarantines = false
		down(true)
		a.push("x")
		a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
		a.waiting("one", "one")
		stop := b.watch()
		eventually(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		down(false)
		eventually(t, "all of it is there", func() bool { return a.files() == "one trib.yaml x" && b.verified("fast") })
		stop()
		unharmed(t, b)
	}, a, b)
}

func TestWorkThatMendsTheEnvironmentStartsTheLine(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("one", "one", "")
		a.handOver()
		down(true)
		stop := b.watch()
		eventually(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		a.git("switch", "-q", "main")
		a.work("cure", "cure", "")
		if err := a.land(); err != nil {
			t.Fatalf("%v\n%s", err, b.out)
		}
		eventually(t, "the rest lands", func() bool { return a.files() == "cure one trib.yaml" && a.queued().Stopped == nil })
		stop()
		unharmed(t, b)
	}, a, b)
}

func TestStopOutlivesTheProcess(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		a.work("one", "one", "")
		a.handOver()
		down(true)
		stop := b.watch()
		eventually(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		stop()
		since := a.queued().Stopped.Since
		next := &fixture{newTrib(b.repo, b.backend, b.out), t, b.out, b.log}
		stop = next.watch()
		eventually(t, "it is tried again", func() bool { s := a.queued().Stopped; return s != nil && s.Tries > 0 })
		if s := a.queued().Stopped; s == nil || !s.Since.Equal(since) {
			t.Errorf("stopped = %+v, want since %s", s, since)
		}
		down(false)
		eventually(t, "the work lands", func() bool { return a.files() == "one trib.yaml" })
		stop()
		unharmed(t, b)
	}, a, b)
}

// Really broken commits are still dealt with once the line starts again.
func TestBrokenCommitIsFoundAfterAStop(t *testing.T) {
	a, b, down := dependent(t)
	onFakeClock(t, func(t *testing.T) {
		down(true)
		a.pushAll("x", "broken")
		a.git("fetch", "-q", "origin", "tag", "confidence/fast", "--force")
		a.waiting("one", "one")
		stop := b.watch()
		eventually(t, "the line stops", func() bool { return a.queued().Stopped != nil })
		down(false)
		eventually(t, "all but that is there", func() bool { return a.files() == "one trib.yaml x" && b.verified("fast") && a.quarantineOver() })
		stop()
	}, a, b)
}
