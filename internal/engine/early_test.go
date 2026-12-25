package engine

import (
	"errors"
	"strings"
	"testing"
)

// earlyRun runs stages one at a time, each as a watcher that has just started.
func (f *fixture) earlyRun(stages ...string) {
	f.t.Helper()
	for _, stage := range stages {
		if err := f.Run(f.t.Context(), "main", stage); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) refusal(commit string) string {
	f.t.Helper()
	return f.preview(commit).Refused
}

func (f *fixture) pushed(file string) string {
	f.t.Helper()
	f.push(file)
	return f.git("rev-parse", "main")
}

// The stage before can take so long that staging has moved on by the time it passes.
func TestEnvironmentMovesOnBeforeTheStageBeforePasses(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	one := a.pushed("one")
	staging.running.Store(one)
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != "" {
		t.Fatalf("staging passed %s before fast did", tag)
	}
	if s := a.stage("staging"); s.State != StageStateWaiting || !strings.Contains(s.Waiting, "passed here but hasn't passed fast") {
		t.Errorf("staging doesn't say what it waits for: %+v", s)
	}
	b.earlyRun("fast")
	two := a.pushed("two")
	staging.running.Store(two)
	staging.sick.Store(true) // what it runs now has no say in this
	if err := b.Run(t.Context(), "main", "staging"); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("a sick staging: %v", err)
	}
	if tag := a.shared("confidence/staging"); tag != one {
		t.Errorf("staging's tag is at %q, want %s", tag, one)
	}
	if why := a.refusal(one); why != "" {
		t.Errorf("can't promote what passed both: %s", why)
	}
	if a.refusal(two) == "" {
		t.Error("can promote what passed neither")
	}
}

func TestEarlyPassOfASkippedCommit(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	one := a.pushed("one")
	staging.running.Store(one)
	b.earlyRun("staging")
	two := a.pushed("two")
	b.earlyRun("fast") // only looks at the newest
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != "" {
		t.Errorf("staging passed %s, which fast skipped", tag)
	}
	if why := a.refusal(one); why == "" {
		t.Error("can promote what fast skipped")
	}
	if rep, err := b.repo.report("staging"); err != nil || len(rep.Early) > 0 {
		t.Errorf("remembers a pass that can never count: %+v %v", rep.Early, err)
	}
	staging.running.Store(two)
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != two {
		t.Errorf("staging's tag is at %q, want %s", tag, two)
	}
}

func TestEarlyPassesOneAfterAnother(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	one := a.pushed("one")
	staging.running.Store(one)
	b.earlyRun("staging", "fast")
	two := a.pushed("two")
	staging.running.Store(two)
	b.earlyRun("staging", "fast")
	staging.running.Store(a.pushed("three"))
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != two {
		t.Errorf("staging's tag is at %q, want %s", tag, two)
	}
	for _, commit := range []string{one, two} {
		if why := a.refusal(commit); why != "" {
			t.Errorf("can't promote %s: %s", short(commit), why)
		}
	}
}

func TestEarlyPassOfWhatIsTheSame(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	a.write("trib.yaml", "ignore: [notes]\n"+a.git("show", "HEAD:trib.yaml")+"\n")
	a.git("commit", "-q", "-m", "ignore notes")
	one := a.pushed("one")
	staging.running.Store(one)
	b.earlyRun("staging")
	notes := a.pushed("notes") // which staging never gets
	b.earlyRun("fast")
	staging.running.Store(a.pushed("two"))
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != notes {
		t.Errorf("staging's tag is at %q, want %s", tag, notes)
	}
}

func TestEarlyPassOfOtherChecks(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	one := a.pushed("one")
	staging.running.Store(one)
	b.earlyRun("staging", "fast")
	a.write("trib.yaml", strings.Replace(a.git("show", "HEAD:trib.yaml"), "/health\n  live", "/health && true\n  live", 1))
	staging.running.Store(a.pushed("two"))
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != "" {
		t.Errorf("staging passed %s, but was never asked for these checks", tag)
	}
}

func TestEarlyFailure(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	staging.running.Store(a.pushed("one"))
	staging.sick.Store(true)
	if err := b.Run(t.Context(), "main", "staging"); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("a sick staging: %v", err)
	}
	if s := a.stage("staging"); s.State != StageStateFailed {
		t.Errorf("the failure doesn't show before fast is done: %+v", s)
	}
	b.earlyRun("fast")
	staging.running.Store(a.pushed("two"))
	staging.sick.Store(false)
	b.earlyRun("staging")
	if tag := a.shared("confidence/staging"); tag != "" {
		t.Errorf("staging passed %s, which failed there", tag)
	}
}
