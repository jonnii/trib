package engine

import (
	"context"
	"strings"
	"testing"
)

// ignoring adds a list of what to ignore to a repository's trib.yaml.
func (f *fixture) ignoring(list string) {
	f.t.Helper()
	f.write("trib.yaml", "ignore: "+list+"\n"+f.git("show", "main:trib.yaml"))
	f.git("commit", "-q", "-m", "ignore "+list)
}

func TestIgnoredFilesRunNoChecks(t *testing.T) {
	f := newFixture(t)
	f.withParts(`checks:
  all: echo all >> LOG; test ! -e readme.md
  own:
    run: echo own >> LOG
    files: ["*.md", web]
stages:
  - name: fast
    checks: [all, own]
`)
	f.ignoring(`["*.md", docs]`)
	for _, step := range []struct{ file, ran string }{
		{"readme.md", "all own"}, // the first time, and all doesn't see it
		{"docs/a/b", ""},
		{"other.md", "own"},
		{"web/readme.md", "all own"}, // it isn't at the top
	} {
		f.write(step.file, "")
		if err := f.Commit(context.Background(), CommitOptions{}, []string{"-q", "-m", step.file}); err != nil {
			t.Fatal(step.file, err)
		}
		if ran := f.ran(); ran != step.ran {
			t.Errorf("%s ran %q, want %q", step.file, ran, step.ran)
		}
	}
}

func TestIgnoredFilesNeedNoDeployment(t *testing.T) {
	a, b, staging, production := withEnvironments(t)
	a.ignoring(`["*.md"]`)
	a.push("x")
	first := a.git("rev-parse", "main")
	staging.running.Store(first)
	production.running.Store(first)
	for _, stage := range []string{"", "staging", "production"} {
		if err := b.Run(context.Background(), "main", stage); err != nil {
			t.Fatal(err)
		}
	}

	// A merge that only changes documents passes where nobody deployed it, and asks the
	// environments nothing, not even after trib starts again.
	a.git("checkout", "-q", "-b", "docs")
	a.write("readme.md", "one")
	a.git("commit", "-q", "-m", "one")
	a.git("checkout", "-q", "main")
	a.git("merge", "-q", "--no-ff", "-m", "Merge docs", "docs")
	a.git("push", "-q", "origin", "main")
	documents := a.git("rev-parse", "main")
	staging.sick.Store(true)
	production.sick.Store(true)
	b.history.forgetPasses()
	for _, stage := range []string{"", "staging", "production"} {
		if err := b.Run(context.Background(), "main", stage); err != nil {
			t.Fatal(err)
		}
	}
	for _, stage := range []string{"staging", "production"} {
		if a.shared("confidence/"+stage) != documents || a.shared("env/"+stage) != first {
			t.Errorf("%s passed %s and runs %s", stage, a.shared("confidence/"+stage), a.shared("env/"+stage))
		}
		s := a.stage(stage)
		if e := s.Environment; s.State != "passed" || e.Running != first || e.Same != documents || e.Ready != "" || e.Newer != 0 {
			t.Errorf("%s shows %s, %+v", stage, s.State, e)
		}
	}
	m, err := a.Manifest("origin/main", "production", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(m.Look, " "), "needn't go there") {
		t.Errorf("a promotion that changes nothing there doesn't say so: %q", m.Look)
	}

	// Something else does need one, and so does what comes after it.
	staging.sick.Store(false)
	a.push("y")
	a.push("more.md")
	newest := a.git("rev-parse", "main")
	for _, stage := range []string{"", "staging"} {
		if err := b.Run(context.Background(), "main", stage); err != nil {
			t.Fatal(err)
		}
	}
	if a.shared("confidence/staging") != documents {
		t.Error("staging passed something that it doesn't run")
	}
	if e := a.stage("staging").Environment; e.Same != documents || e.Ready != newest || e.Newer != 3 {
		t.Errorf("with work to deploy: %+v", e)
	}
	// It runs the one before the newest, which is as good.
	staging.running.Store(a.git("rev-parse", "main^"))
	if err := b.Run(context.Background(), "main", "staging"); err != nil {
		t.Fatal(err)
	}
	if a.shared("confidence/staging") != newest {
		t.Error("staging didn't pass the newest commit, which only adds a document")
	}
}

func TestADocumentIsNoWayAroundASickEnvironment(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	a.ignoring(`["*.md"]`)
	a.push("x")
	staging.running.Store(a.git("rev-parse", "main"))
	staging.sick.Store(true)
	a.push("readme.md")
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	if err := b.Run(context.Background(), "main", "staging"); err == nil {
		t.Error("a commit passed in an environment that is down")
	}
	if tag := a.shared("confidence/staging"); tag != "" {
		t.Errorf("staging passed %s", tag)
	}
}
