package engine

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const elsewhere = Platform("plan9/mips")

// A pass from another kind of machine doesn't let work land that fails here.
func TestAPassFromAnotherPlatform(t *testing.T) {
	for _, tc := range []struct {
		name     string
		on       Platform
		anywhere bool
		runs     int
	}{
		{"the same", thisPlatform, false, 0},
		{"another", elsewhere, false, 1},
		{"another, and that can't matter", elsewhere, true, 0},
		{"unknown, from an older trib", "", false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := twoMachines(t)
			setting := ""
			if tc.anywhere {
				setting = "\n    anywhere: true"
			}
			a.write("trib.yaml", "checks:\n  good:\n    run: echo ran >> "+a.log+setting+"\nstages:\n  - name: fast\n    checks: [good]\n")
			a.git("commit", "-q", "-m", "change the check")
			a.git("push", "-q", "origin", "main")
			if err := b.run(); err != nil {
				t.Fatal(err)
			}
			os.Remove(a.log)
			a.work("good-work", "file", "x")
			key := evidenceKey(a.git("write-tree"), a.command())
			a.git("commit", "-q", "--amend", "-m", "proven\n\n"+trailer("good", key, time.Second, tc.on))
			a.handOver()
			b.decide()
			if err := b.tick(); err != nil {
				t.Fatal(err)
			}
			a.git("fetch", "-q", "origin")
			if ok, err := a.repo.contains("origin/main", a.git("rev-parse", "HEAD")); err != nil || !ok {
				t.Fatalf("it didn't land: %v", err)
			}
			log, _ := os.ReadFile(a.log)
			if got := strings.Count(string(log), "ran"); got != tc.runs {
				t.Errorf("the check ran %d times, want %d", got, tc.runs)
			}
			message := a.git("log", "-1", "--format=%B", "origin/main")
			if again := strings.Contains(message, " on="+string(thisPlatform)); again != (tc.runs > 0) {
				t.Errorf("the landing says:\n%s", message)
			}
			// It counts as a pass for those who only commit or look.
			viewer := newTrib(b.repo, newLocal(b.repo, 1), b.out)
			found := passes{key: {{commit: "commit", on: tc.on}}}
			if got := viewer.proof(plannedCheck{key: key}, found); got != "commit" {
				t.Error("who doesn't decide leaves it out")
			}
		})
	}
}

func TestPassesOfSeveralPlatforms(t *testing.T) {
	found := passes{}
	for i, on := range []Platform{elsewhere, thisPlatform, elsewhere} {
		if added := found.add(evidence{key: "k", on: on}, string(rune('a'+i))); added != (i < 2) {
			t.Errorf("pass %d: added is %v", i, added)
		}
	}
	local := newLocal(Repo{}, 1)
	trib := &Trib{backend: local}
	trib.decide()
	if got := trib.proof(plannedCheck{key: "k"}, found); got != "b" {
		t.Errorf("got %q, want the one from here", got)
	}
	if found.elsewhere(evidence{key: "k", on: thisPlatform}) || !found.elsewhere(evidence{key: "k", on: "other"}) {
		t.Error("doesn't tell where it passed")
	}
}

func TestWorkersSayWhatTheyAre(t *testing.T) {
	p := newPool(Repo{}, testPassword, &strings.Builder{})
	of := func(kind string, want ...Platform) {
		t.Helper()
		for _, b := range []Backend{p, behindOf(p), inHurry(p)} {
			if got := platformsOf(b, kind); !slices.Equal(got, want) {
				t.Errorf("%T takes %s on %v, want %v", b, kind, got, want)
			}
		}
	}
	of("fast", thisPlatform) // nobody knows yet
	p.register(Offer{Name: "old", Most: 1, Take: map[string]int{Other: 1}}, make(chan attemptID, 1))
	of("fast", thisPlatform)
	p.register(Offer{Name: "one", Most: 1, On: elsewhere, Take: map[string]int{"fast": 1}}, make(chan attemptID, 1))
	of("fast", elsewhere)
	of("soak", thisPlatform)
	if s := p.status().String(); !strings.Contains(s, "one on plan9/mips takes fast=1") || !strings.Contains(s, "old takes other=1") {
		t.Error(s)
	}
}
