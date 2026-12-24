package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// host is an environment that a test can deploy to.
type host struct {
	url     string
	running atomic.Value
	sick    atomic.Bool
}

func newHost(t *testing.T) *host {
	h := &host{}
	h.running.Store("")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" && h.sick.Load() || h.running.Load() == "" {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte(h.running.Load().(string) + "\n"))
	}))
	t.Cleanup(srv.Close)
	h.url = srv.URL
	return h
}

// withEnvironments gives the repository a staging and a production stage. A check
// passes if its host is healthy.
func withEnvironments(t *testing.T) (a, b *fixture, staging, production *host) {
	a, b = twoMachines(t)
	staging, production = newHost(t), newHost(t)
	a.write("trib.yaml", "checks:\n  good: echo ran >> "+a.log+"; test ! -e broken\n"+
		"  up: curl -fsS "+staging.url+"/health\n  live: curl -fsS "+production.url+"/health\n"+
		"stages:\n  - name: fast\n    checks: [good]\n"+
		"  - name: staging\n    environment: "+staging.url+"/version\n    checks: [up]\n"+
		"  - name: production\n    environment: "+production.url+"/version\n    checks: [live]\n")
	a.git("commit", "-q", "-m", "add environments")
	a.git("push", "-q", "origin", "main")
	return a, b, staging, production
}

// shared is what a tag on the remote points at.
func (f *fixture) shared(tag string) string {
	return f.atRemote("refs/tags/" + tag)
}

func (f *fixture) stage(name string) StageSnapshot {
	f.t.Helper()
	s, err := f.Snapshot(context.Background(), "main")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, st := range s.Stages {
		if st.Name == name {
			return st
		}
	}
	f.t.Fatalf("no stage %s", name)
	return StageSnapshot{}
}

func TestPromotion(t *testing.T) {
	a, b, staging, production := withEnvironments(t)
	first := a.git("rev-parse", "main")
	stop := b.watch()
	defer stop()
	eventually(t, "a silent environment shows", func() bool { return a.stage("staging").State == "stuck" })
	staging.running.Store(first)
	production.running.Store(first)
	eventually(t, "the first commit gets through", func() bool { return a.shared("confidence/production") == first })

	a.push("x")
	second := a.git("rev-parse", "main")
	eventually(t, "fast passes", func() bool { return a.shared("confidence/fast") == second })
	if e := a.stage("staging").Environment; e.Running != first || e.Ready != second || e.Newer != 1 {
		t.Errorf("before the deploy: %+v", e)
	}
	staging.running.Store(second)
	eventually(t, "staging passes", func() bool { return a.shared("confidence/staging") == second })
	if a.shared("env/staging") != second {
		t.Error("staging's tag didn't follow it")
	}
	var s StageSnapshot
	eventually(t, "production has an answer", func() bool { s = a.stage("production"); return s.State == "passed" })
	if s.Environment.Running != first || s.Environment.Ready != second || s.Behind != 1 {
		t.Errorf("production doesn't show what is ready: %+v %+v", s, s.Environment)
	}
	a.out.Reset()
	if err := a.writeStatus(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if want := "production: running " + short(first) + ", which passed\n  " + short(second) + " passed staging and is 1 commit newer\n"; !strings.Contains(a.out.String(), want) {
		t.Errorf("got:\n%s\nwant:\n%s", a.out, want)
	}

	// Going back moves the environment's tag, but takes nothing away from the
	// newer commit.
	staging.running.Store(first)
	eventually(t, "the tag goes back", func() bool { return a.shared("env/staging") == first })
	if a.shared("confidence/staging") != second {
		t.Error("going back undid what had passed")
	}
}

func TestEnvironmentChangesDuringALanding(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	gate := filepath.Join(t.TempDir(), "gate")
	a.write("trib.yaml", strings.Replace(a.git("show", "HEAD:trib.yaml"), "test ! -e broken", "while test -e slow -a ! -e "+gate+"; do sleep 0.05; done", 1))
	a.git("commit", "-q", "-m", "wait for the gate")
	a.git("push", "-q", "origin", "main")
	first := a.git("rev-parse", "main")
	staging.running.Store(first)
	stop := b.watch()
	defer stop()
	defer os.WriteFile(gate, nil, 0o644) // or stopping takes as long as the check may
	eventually(t, "staging passes", func() bool { return a.shared("confidence/staging") == first })
	a.push("x")
	second := a.git("rev-parse", "main")
	eventually(t, "fast passes", func() bool { return a.shared("confidence/fast") == second })
	a.work("task", "slow", "")
	a.handOver()
	eventually(t, "the work is being checked", func() bool {
		return slices.ContainsFunc(a.queued().Requests, func(q Request) bool { return q.State == "checking" })
	})
	staging.running.Store(second)
	eventually(t, "staging passes meanwhile", func() bool { return a.shared("confidence/staging") == second })
	if a.remoteMain() != second {
		t.Error("the work landed before that")
	}
}

func TestEnvironmentAheadOfTheStageBefore(t *testing.T) {
	a, b, staging, production := withEnvironments(t)
	first := a.git("rev-parse", "main")
	staging.running.Store(first)
	// Staging needs a recorded fast pass for the older deployment.
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	a.push("x")
	second := a.git("rev-parse", "main")
	production.running.Store(second)
	stop := b.watch()
	defer stop()
	eventually(t, "production says why it waits", func() bool {
		return strings.Contains(a.stage("production").Waiting, "hasn't passed staging")
	})
	if tag := a.shared("confidence/production"); tag != "" {
		t.Errorf("production passed %s, which staging hadn't", tag)
	}
	staging.running.Store(second)
	eventually(t, "production passes once staging has", func() bool { return a.shared("confidence/production") == second })
}

func TestFailingEnvironment(t *testing.T) {
	a, b, staging, production := withEnvironments(t)
	first := a.git("rev-parse", "main")
	staging.running.Store(first)
	production.running.Store(first)
	staging.sick.Store(true)
	stop := b.watch()
	eventually(t, "the failure shows", func() bool { return a.stage("staging").State == "failed" })
	if a.shared("confidence/staging") != "" {
		t.Error("a sick environment passed")
	}
	// It doesn't hold up the first stage.
	a.push("x")
	eventually(t, "fast passes", func() bool { return a.shared("confidence/fast") == a.git("rev-parse", "main") })
	stop()
	// Trying again needs no new commit.
	staging.sick.Store(false)
	b.retry.commit = ""
	if err := b.Run(context.Background(), "main", "staging"); err != nil {
		t.Fatal(err)
	}
	if a.shared("confidence/staging") != first {
		t.Error("staging didn't pass once it recovered")
	}
}

func TestEnvironmentThatChangesDuringItsChecks(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	first := a.git("rev-parse", "main")
	staging.running.Store(first)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	a.push("x")
	b.backend = raceBackend{b.backend, func() { staging.running.Store(a.git("rev-parse", "main")) }}
	if err := b.Run(context.Background(), "main", "staging"); err != nil {
		t.Fatal(err)
	}
	if tag := a.shared("confidence/staging"); tag != "" {
		t.Errorf("staging passed %s, but its checks were about something else", tag)
	}
}

func TestEnvironmentAnswers(t *testing.T) {
	a, b, staging, _ := withEnvironments(t)
	if err := b.run(); err != nil {
		t.Fatal(err)
	}
	for answer, want := range map[string]string{
		"<html>":                          "full commit hash",
		short(a.git("rev-parse", "main")): "full commit hash",
		strings.Repeat("a", 40):           "isn't on origin/main",
	} {
		staging.running.Store(answer)
		if err := b.Run(context.Background(), "main", "staging"); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("answering %q gave %v, want %q", answer, err, want)
		}
	}
}

func TestStagedFilesCannotPassAnEnvironment(t *testing.T) {
	a, _, _, _ := withEnvironments(t)
	a.write("x", "")
	if err := a.Commit(context.Background(), CommitOptions{Stage: "staging"}, []string{"-m", "x"}); err == nil {
		t.Error("checked staged files against what is running")
	}
}
