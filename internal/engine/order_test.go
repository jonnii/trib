package engine

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLongChecksGetTheFirstFreeWorker(t *testing.T) {
	a, b := twoMachines(t)
	_, addr := pooled(t, b)
	worker(t, a, addr, "fast=1", 1)
	log := a.log
	checks := []plannedCheck{}
	for i, name := range []string{"short", "long", "middle"} {
		checks = append(checks, plannedCheck{name: name, key: EvidenceKey(name), kind: "fast", typical: []float64{1, 12, 5}[i], Run: "echo " + name + " >> " + log})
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
	if got := strings.Join(strings.Fields(string(data)), " "); got != "long middle short" {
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
	a, _ := twoMachines(t)
	for _, alone := range []bool{true, false} {
		checks := []plannedCheck{
			{name: "slow", key: "slow", typical: 100, alone: alone, Run: "exit 1"},
			{name: "other", key: "other", typical: 120, alone: alone, Run: "sleep 60"},
			{name: "quick", key: "quick", typical: 2, alone: alone, Run: "sleep 2; exit 1"},
		}
		machine := newTrib(a.repo, apart(a.backend), a.out)
		machine.grace = 10 * time.Millisecond
		_, err := machine.runLanding(t.Context(), a.git("rev-parse", "HEAD"), checks, nil)
		var f *failure
		if !errors.As(err, &f) {
			t.Fatal(err)
		}
		failed, stopped := strings.Join(names(f.checks), " "), strings.Join(f.unfinished, " ")
		if alone && (failed != "slow quick" || stopped != "other") || !alone && (failed != "slow" || stopped != "other quick") {
			t.Errorf("alone %t: %s failed, %s stopped", alone, failed, stopped)
		}
		if alone && quickest(f.checks).name != "quick" {
			t.Errorf("compares %s", quickest(f.checks).name)
		}
	}
}

func TestOnlyWhatIsQuickerIsWorthwhile(t *testing.T) {
	check := func(typical float64) plannedCheck { return plannedCheck{typical: typical, alone: true} }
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
