package engine

import (
	"os"
	"strings"
	"testing"
	"time"
)

// questioned is rolling without a staging, where a step says what production runs.
func questioned(t *testing.T, promotion, steps string) (a, b *fixture, first string) {
	t.Helper()
	a, b, production, _ := rolling(t, "release", steps)
	file := strings.Replace(a.git("show", "HEAD:trib.yaml"), production.url+"/version", "whats-live", 1)
	staging, rest := strings.Index(file, "  - name: staging"), strings.Index(file, "  - name: production")
	file = file[:staging] + file[rest:]
	a.write("trib.yaml", strings.Replace(file, "    deploy: ", promotion+"    deploy: ", 1))
	a.commit("ask a step")
	a.git("push", "-q", "origin", "main")
	return a, b, a.git("rev-parse", "main")
}

func (f *fixture) leave(name, text string) {
	f.t.Helper()
	if err := os.WriteFile(f.log+".steps."+name, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) saysItRuns(commit string) {
	f.t.Helper()
	eventually(f.t, "trib knows what production runs", func() bool { return f.shared("env/production") == commit })
}

func TestAStepSaysWhatRuns(t *testing.T) {
	key := testSecrets["KEY"]
	a, b, first := questioned(t, "", `
  release: echo "release $TRIB_COMMIT" >>LOG; echo "commit=$TRIB_COMMIT" >LOG.live
  whats-live:
    run: echo "$KEY for $TRIB_STAGE" >LOG.asked; cat LOG.live >>"$TRIB_GIVES"
    gives: [commit]
    secrets: [KEY]
`)
	_, address := pooled(t, b)
	worker(t, a, address, "other=2", 2)
	a.leave("live", "commit=not-a-commit\n")
	b.watch()
	eventually(t, "it says what is wrong", func() bool {
		return strings.Contains(b.said(), `asking what production is running: whats-live: it gives "not-a-commit" as the commit`)
	})
	a.leave("live", "commit="+first+"\n")
	a.saysItRuns(first)
	if data, _ := os.ReadFile(a.log + ".steps.asked"); string(data) != key+" for production\n" {
		t.Errorf("the step heard %q", data)
	}
	second := a.pushed("second")
	eventually(t, "it can go on", func() bool { return a.shared("confidence/fast") == second })
	a.asks(first, second)
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })
	a.saysItRuns(second)
	if got := a.stepped(); got != "release "+second+"\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

// A package doesn't say which of the commits that share it was promoted.
func TestAPackageSaysWhatRuns(t *testing.T) {
	a, b, first := questioned(t, "", `
  package: {run: 'echo package >>LOG; echo "version=1.$(cat src/file)" >>"$TRIB_GIVES"', files: [src], gives: [version]}
  release: {run: 'echo "package_version=$package_version" >LOG.live', needs: [package]}
  whats-live: {run: 'cat LOG.live >>"$TRIB_GIVES"', gives: [package_version]}
`)
	a.leave("live", "package_version=0.9\n")
	b.watch()
	eventually(t, "it says what is wrong", func() bool {
		return strings.Contains(b.said(), "production runs package version 0.9, and trib didn't put that there")
	})
	eventually(t, "it can go there", func() bool { return a.refusal(first) == "" })
	a.asks("", first)
	eventually(t, "the first is done", func() bool { return a.promoted().State == PromotionStateDone })
	if t.Failed() {
		t.Fatalf("%+v\n%s", a.promoted(), b.said())
	}
	a.saysItRuns(first)

	second := a.pushed("second") // nothing in src
	eventually(t, "it can go on", func() bool { return a.refusal(second) == "" })
	a.asks(first, second)
	eventually(t, "the second is done", func() bool {
		p := a.promoted()
		return p.Commit == second && p.State == PromotionStateDone
	})
	a.saysItRuns(second)
	stage := Stage{Name: "production", Deploy: []string{"release"}}
	done := *a.promoted().Ended
	// The watcher's own copy of the report comes after the push that others see.
	eventually(t, "the environment is worth asking again", func() bool { return b.changedSince(stage, done.Add(-1)) })
	if b.changedSince(stage, done) {
		t.Error("an environment is worth asking again although nothing was promoted to it since")
	}
	if got := a.stepped(); got != "package\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

func TestAStepDecidesAboutPromotions(t *testing.T) {
	a, b, first := questioned(t, "    promotion: {required: [ticket], advisory: [warn]}\n", `
  release: echo "release $TRIB_COMMIT" >>LOG; echo "commit=$TRIB_COMMIT" >LOG.live
  whats-live: {run: 'cat LOG.live >>"$TRIB_GIVES"', gives: [commit]}
  ticket:
    run: echo "$TRIB_COMMIT $TRIB_FROM $TRIB_STAGE" >LOG.asked; echo "ticket $KEY"; exit $(cat LOG.ticket)
    secrets: [KEY]
  warn: {use: test, with: {log: LOG.warned}}
`)
	b.answers("purge", "1")
	a.leave("live", "commit="+first+"\n")
	a.leave("ticket", "75")
	b.watch()
	a.saysItRuns(first)
	second := a.pushed("second")
	eventually(t, "it has to wait", func() bool { return strings.Contains(a.refusal(second), "ticket pending — ticket ***") })
	if data, _ := os.ReadFile(a.log + ".steps.asked"); string(data) != second+" "+first+" production\n" {
		t.Errorf("the step heard %q", data)
	}
	hooks := a.stage("production").Environment.Hooks
	if len(hooks) != 2 || hooks[1].Name != "warn" || !hooks[1].Advisory {
		t.Errorf("%+v", hooks)
	}
	a.leave("ticket", "0")
	third := a.pushed("third")
	eventually(t, "it agrees", func() bool { return a.refusal(third) == "" })
	a.asks(first, third)
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })
	a.saysItRuns(third)

	a.leave("ticket", "1")
	fourth := a.pushed("fourth")
	eventually(t, "it says no", func() bool { return strings.Contains(a.refusal(fourth), "ticket failed — ticket ***") })
}

func TestAQuestionThatNobodyAnswers(t *testing.T) {
	a, _, _, first := rolling(t, "release", `
  release: "true"
  ask: {run: sleep 60, limit: 100ms}
`)
	config, err := a.repo.config(first)
	if err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	_, _, err = a.askStep(t.Context(), "ask", config.Steps["ask"], first, nil)
	if err == nil || err.Error() != "it didn't answer within 100ms" || time.Since(began) > 10*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
}

// Whoever comes by less often than answers get old still has to see them.
func TestAnAnswerThatCameMeanwhile(t *testing.T) {
	a, _, _ := questioned(t, "", `
  release: "true"
  whats-live: {run: sleep 60, gives: [commit]}
`)
	stage := Stage{Name: "production", Environment: "whats-live"}
	began := time.Now().Add(-time.Hour)
	for commit, want := range map[string]string{"new": "new", "old": "old"} {
		done := make(chan struct{})
		close(done)
		a.environments.by["production"] = &environmentAnswer{began: began, done: done, commit: commit}
		got, err := a.lately(t.Context(), "main", stage, began, "new")
		if err != nil || got == nil || got.commit != want {
			t.Errorf("%s: %+v, %v", commit, got, err)
		}
		if asks := !a.environments.by["production"].ended(); asks != (commit == "old") {
			t.Errorf("%s: asks again is %v", commit, asks)
		}
	}
	if got, err := a.lately(t.Context(), "main", stage, began.Add(time.Second), "new"); err != nil || got != nil {
		t.Errorf("an answer from before: %+v, %v", got, err)
	}
}
