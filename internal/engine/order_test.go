package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestQuickAndThenLongChecksGetTheFirstFreeWorker(t *testing.T) {
	a, b := twoMachines(t)
	_, addr := pooled(t, b)
	worker(t, a, addr, "fast=1", 1)
	log := a.log
	checks := []plannedCheck{}
	for i, name := range []string{"long", "short", "middle", "shortest"} {
		checks = append(checks, plannedCheck{name: name, key: EvidenceKey(name), kind: "fast", typical: []float64{12, 2, 5, 1}[i], Run: "echo " + name + " >> " + log})
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	trailers, err := b.runChecks(ctx, b.git("rev-parse", "HEAD"), checks, nil)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(strings.Fields(string(data)), " "); got != "shortest short long middle" {
		t.Fatal(got)
	}
	for i, c := range checks {
		if !strings.Contains(trailers[i], c.name) {
			t.Fatal(trailers)
		}
	}
}

// The quickest check that fails is the one that gets compared with the branch, so it is
// worth a moment.
func TestAQuickCheckFinishesAfterAFailure(t *testing.T) {
	a := newFixture(t)
	head := a.git("rev-parse", "HEAD")
	synctest.Test(t, func(t *testing.T) {
		// Slow fails first. Quick would finish just past the grace period,
		// while other would outlast even the extension for worthwhile checks.
		durations := map[CheckName]time.Duration{
			"slow": time.Second, "quick": failGrace + 2*time.Second, "other": time.Minute,
		}
		backend := hookBackend{run: func(ctx context.Context, job Job, _ io.Writer) (Result, error) {
			d := durations[job.Check]
			select {
			case <-time.After(d):
				return Result{Run: d, Twice: true}, nil
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		}}
		for _, telling := range []bool{true, false} {
			checks := []plannedCheck{
				{name: "slow", key: "slow", typical: 100, telling: telling},
				{name: "other", key: "other", typical: 120, telling: telling},
				{name: "quick", key: "quick", typical: 2, telling: telling},
			}
			machine := newTrib(a.repo, backend, io.Discard)

			_, err := machine.runLanding(t.Context(), head, checks, nil)
			var f *failure
			if !errors.As(err, &f) {
				t.Fatal(err)
			}
			failed, stopped := strings.Join(names(f.checks), " "), strings.Join(f.unfinished, " ")
			if telling && (failed != "slow quick" || stopped != "other") || !telling && (failed != "slow" || stopped != "other quick") {
				t.Errorf("telling %t: %s failed, %s stopped", telling, failed, stopped)
			}
			if telling && quickest(f.checks).name != "quick" {
				t.Errorf("compares %s", quickest(f.checks).name)
			}
		}
	})
}

func TestOnlyWhatIsQuickerIsWorthwhile(t *testing.T) {
	check := func(typical float64) plannedCheck { return plannedCheck{typical: typical, telling: true} }
	for _, c := range []struct {
		typical float64
		failed  []plannedCheck
		want    bool
	}{
		{8, []plannedCheck{check(120)}, true},
		{8, []plannedCheck{check(120), check(2)}, false},
		{8, []plannedCheck{check(0)}, true}, // nobody knows how long that takes
		{0, []plannedCheck{check(120)}, false},
		{45, []plannedCheck{check(120)}, false},
	} {
		if got := check(c.typical).worthwhile(c.failed); got != c.want {
			t.Errorf("%v after %v: %t", c.typical, c.failed, got)
		}
	}
}
