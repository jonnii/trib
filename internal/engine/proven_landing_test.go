package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// withTrib is withEnvironments where production is the trib that lands the work.
func withTrib(t *testing.T) (a, b *fixture, production *host, version string) {
	a, b, staging, production := withEnvironments(t)
	config := strings.Replace(a.git("show", "HEAD:trib.yaml"), "checks: [live]", "checks: [live]\n    lands: true", 1)
	a.write("trib.yaml", config+"\n")
	a.git("commit", "-q", "-m", "production lands")
	version = a.pushed("one")
	staging.running.Store(version)
	production.running.Store(version)
	b.version = version
	b.earlyRun("fast", "staging")
	return a, b, production, version
}

func TestPassesOnceItLandedWork(t *testing.T) {
	a, b, production, version := withTrib(t)

	// Its checks don't wait for that.
	production.sick.Store(true)
	if err := b.Run(t.Context(), "main", "production"); !errors.Is(err, ErrChecksFailed) {
		t.Fatalf("a sick production: %v", err)
	}
	production.sick.Store(false)
	b.earlyRun("production")
	if tag := a.shared("confidence/production"); tag != "" {
		t.Fatalf("production passed %s before that landed anything", tag)
	}
	if s := a.stage("production"); s.State != StageStateWaiting || !strings.Contains(s.Waiting, "passed here but hasn't landed work") {
		t.Errorf("production doesn't say what it waits for: %+v", s)
	}

	// Work that has all of its evidence needs no answer from a check.
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "proven", "origin/main")
	a.write("proven", "x")
	a.git("add", "proven")
	if err := a.commitFor("main"); err != nil {
		t.Fatal(err)
	}
	a.handOver()
	b.mustTick()
	a.wantLanded("proven")
	b.earlyRun("production")
	if tag := a.shared("confidence/production"); tag != "" {
		t.Fatalf("production passed %s, which only landed what was proven", tag)
	}

	a.work("feature", "feature", "x")
	a.handOver()
	b.mustTick()
	a.wantLanded("proven feature")
	production.sick.Store(true) // it passed before
	_ = b.Run(t.Context(), "main", "production")
	if tag := a.shared("confidence/production"); tag != version {
		t.Fatalf("production's tag is at %q, want %s: %s", tag, version, b.out)
	}
	if s := a.stage("production"); s.State != StageStatePassed {
		t.Errorf("production: %+v", s)
	}
}

func TestWhatAnotherTribLanded(t *testing.T) {
	a, b, _, version := withTrib(t)
	b.earlyRun("production")
	b.version = strings.Repeat("b", 40) // as if the watcher wasn't replaced
	a.work("feature", "feature", "x")
	a.handOver()
	b.mustTick()
	a.wantLanded("feature")
	b.earlyRun("production")
	if tag := a.shared("confidence/production"); tag != "" {
		t.Errorf("production passed %s, but another version landed the work", tag)
	}

	// Anyone who can push can write the same words.
	a.git("switch", "-q", "main")
	a.git("pull", "-q", "origin", "main")
	a.write("forged", "x")
	a.git("commit", "-q", "-m", "Land forged\n\n"+landedTrailer+": forged request="+version+" waited=1s run=1 trib="+version+" checked=3")
	a.git("push", "-q", "origin", "main")
	b.earlyRun("production")
	if tag := a.shared("confidence/production"); tag != "" {
		t.Errorf("production passed %s by a stranger's word", tag)
	}
}

// Whoever promotes doesn't have to wait until somebody has work to land.
func TestPromotingWhatHasNotLandedWork(t *testing.T) {
	a, b, _, version := withTrib(t)
	b.earlyRun("production")
	now := time.Now()
	data, err := json.Marshal(PromotionReport{Past: []Promotion{{Commit: version, Time: now, ID: "asked", State: PromotionStateDone, Accepted: now, Ended: &now}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.repo.publish(t.Context(), protocol.Done+"production", string(data), true); err != nil {
		t.Fatal(err)
	}
	a.out.Reset()
	if err := a.awaitPromotion(t.Context(), "main", "production", version, "asked", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	wantAll(t, a.out.String(), "it hasn't passed there yet", "hasn't landed work")
}

func TestFailsIfItLandsNothing(t *testing.T) {
	a, b, _, version := withTrib(t)
	b.earlyRun("production")
	a.work("feature", "feature", "x")
	a.handOver()

	// judge looks as a watcher that has just started would, some time from now.
	judge := func(from *Trib, after time.Duration) {
		t.Helper()
		w := newTrib(from.repo, from.backend, from.out)
		stop := w.startReporting(t.Context())
		defer stop()
		ref, _, err := w.sync(t.Context(), "main")
		if err != nil {
			t.Fatal(err)
		}
		p, err := w.look(t.Context(), "main", ref, "production", true)
		if err != nil || p.landing != version {
			t.Fatalf("plan = %+v, %v", p, err)
		}
		if err := w.judgeLanding("main", ref, p, time.Now().Add(after)); err != nil {
			t.Fatal(err)
		}
	}
	judge(b.Trib, 10*time.Minute)
	if s := a.stage("production"); s.State != StageStateWaiting {
		t.Fatalf("too soon: %+v", s)
	}
	for range 2 { // a restart doesn't change that
		judge(b.Trib, 20*time.Minute)
		s := a.stage("production")
		if s.State != StageStateFailed || !slices.ContainsFunc(s.Checks, func(c CheckStatus) bool { return c.Name == landingCheck && c.State == CheckStateFailed }) {
			t.Fatalf("production: %+v", s)
		}
		if len(s.Outages) != 1 || !strings.Contains(s.Outages[0].Output, "work has been in line for 20m0s") {
			t.Errorf("outages: %+v", s.Outages)
		}
	}

	// Work that is gone says nothing about the version.
	a.git("push", "-q", "origin", ":feature")
	judge(b.Trib, 30*time.Minute)
	if s := a.stage("production"); s.State != StageStateWaiting || s.Outages[0].Ended == nil {
		t.Errorf("with nothing in line: %+v", s)
	}
}

// What had waited before a version came isn't its fault.
func TestWhatWaitedForAnotherVersion(t *testing.T) {
	a, b, production, _ := withTrib(t)
	a.work("feature", "feature", "x")
	a.handOver()
	b.earlyRun("production")
	head := a.git("rev-parse", "origin/main")
	config, err := b.repo.config(head)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := config.Stage("production")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(20 * time.Minute)
	for version, late := range map[string]bool{production.running.Load().(string): true, strings.Repeat("b", 40): false} {
		if why, err := b.landsNothing("main", head, stage, version, now); err != nil || (why != "") != late {
			t.Errorf("%s: %q, %v", short(version), why, err)
		}
	}
}
