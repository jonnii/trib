package engine

import (
	"context"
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
		checks = append(checks, plannedCheck{name: name, key: name, kind: "fast", typical: []float64{1, 12, 5}[i], Check: Check{Run: "echo " + name + " >> " + log}})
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

func TestDurationDoesNotOverridePriority(t *testing.T) {
	short := Job{typical: 1}
	for _, later := range []Job{{Aside: true, typical: 20}, {Rank: 1, typical: 20}} {
		if !before(short, later) || before(later, short) {
			t.Fatal(later)
		}
	}
	if !before(Job{typical: 5}, short) || before(short, short) {
		t.Fatal("duration tie break")
	}
}
