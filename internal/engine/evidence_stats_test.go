package engine

import (
	"strings"
	"testing"
	"time"
)

func TestEvidenceStats(t *testing.T) {
	a, b := timedMachines(t)
	a.onTop("without", "origin/main", "one")
	a.handOver()
	b.mustTick()
	a.git("fetch", "-q", "origin")
	a.git("switch", "-q", "-c", "with", "origin/main")
	a.write("two", "")
	if err := a.Commit(t.Context(), CommitOptions{}, []string{"-m", "with evidence"}); err != nil {
		t.Fatal(err)
	}
	// A later commit with the same tree can still reuse the earlier proof.
	a.git("commit", "--allow-empty", "-qm", "same files")
	a.handOver()
	b.mustTick()
	a.wantLanded("without with")
	stats, err := a.EvidenceStats(t.Context(), "main", EvidenceOptions{Runs: 10})
	if err != nil {
		t.Fatal(err)
	}
	c := stats.Checks["good"]
	if stats.Runs != 2 || stats.Unchecked != 1 || stats.MissingOnly != 1 || c == nil || c.Reused != 1 || c.Missing != 1 || stats.SavedSeconds != c.Seconds || stats.RanSeconds != c.Seconds || c.Seconds <= 0 || c.MissingSeconds != c.Seconds {
		t.Fatalf("%+v, good %+v", stats, c)
	}
	var tips TipCoverage
	for _, agent := range stats.Agents {
		tips.Tips += agent.Tips
		tips.Proven += agent.Proven
		tips.Checks += agent.Checks
	}
	if tips != (TipCoverage{Tips: 2, Checks: 2, Proven: 1}) {
		t.Fatal(tips)
	}
}

func TestEvidenceStatsChangedInputs(t *testing.T) {
	f := newFixture(t)
	f.write("trib.yaml", "checks:\n  unit:\n    run: go test\n    files: [src]\nstages:\n  - name: fast\n    checks: [unit]\n")
	f.write("src/code", "before")
	f.commit("configure")
	base := f.git("rev-parse", "HEAD")
	// Materialize the same trees that a landing would see, without running checks.
	proof := func(tree string) string {
		t.Helper()
		check := Check{Run: "go test", Files: []string{"src"}}
		c := plannedCheck{Check: check}
		in, err := f.input(c, tree)
		if err != nil {
			t.Fatal(err)
		}
		return trailer("unit", in.key(c), 3*time.Second, "")
	}
	tip := func(name string, trailers ...string) string {
		t.Helper()
		sha, err := f.repo.commitTree(t.Context(), name+"\n\n"+strings.Join(trailers, "\n")+"\n", f.git("write-tree"), base)
		if err != nil {
			t.Fatal(err)
		}
		return sha
	}
	land := func(parent, sha, run string, n int, proofs ...string) string {
		t.Helper()
		merge, err := f.repo.makeLanding(f.git("write-tree"), parent, Request{Branch: "work", Title: "work", SHA: sha}, n, append(proofs, "Trib-Agent: editor session=private"), time.Second, " run="+run)
		if err != nil {
			t.Fatal(err)
		}
		return merge
	}
	f.write("src/code", "after")
	checked := tip("checked", proof(f.git("write-tree")))
	f.write("src/code", "before")
	f.write("src/new", "new")
	f.write("src/extra", "extra")
	other := tip("other")
	f.write("src/code", "after")
	f.write("readme", "outside the check")
	ran := proof(f.git("write-tree"))
	first := land(other, checked, "first", 1, ran)
	part := land(first, other, "second", 2)
	last := land(part, checked, "second", 2, ran)
	get := func(ref string, n int, patterns ...string) *EvidenceStats {
		t.Helper()
		stats, err := f.EvidenceStats(t.Context(), ref, EvidenceOptions{Runs: n, Without: patterns})
		if err != nil {
			t.Fatal(err)
		}
		return stats
	}
	s := get(last, 2, "src/new", "src/ext*")
	c := s.Checks["unit"]
	if s.Runs != 2 || s.Unchecked != 0 || s.MissingOnly != 0 || c == nil || c.Main != 1 || c.Batch != 1 || c.WithoutSeconds != 6 || len(s.Files) != 2 || s.Files["src/new"] != 2 {
		t.Fatalf("%+v, unit %+v", s, c)
	}
	if a := s.Agents["editor"]; a == nil || *a != (TipCoverage{Tips: 3, Checks: 3, Proven: 2}) {
		t.Fatal(a)
	}
	if got := get(last, 1, "src/new").Checks["unit"]; got.Main != 0 || got.Batch != 1 || got.WithoutSeconds != 0 {
		t.Fatal(got)
	}
	if got := get(part, 2); got.Runs != 1 {
		t.Fatal(got)
	}
	skipped := tip("emergency", "Trib-Skip: unit")
	if got := get(land(last, skipped, "third", 1, ran), 1); got.Checks["unit"].Other != 1 || got.MissingOnly != 0 {
		t.Fatal(got)
	}
	if got, err := f.EvidenceStats(t.Context(), last, EvidenceOptions{Runs: 1, From: time.Now().Add(time.Hour)}); err != nil || got.Runs != 0 {
		t.Fatal(got, err)
	}
	f.write("readme", "again")
	f.write("src/code", "passed on another platform")
	away := tip("away", proof(f.git("write-tree"))+" on="+string(elsewhere))
	if got := get(land(last, away, "fourth", 1, proof(f.git("write-tree"))+" on="+string(thisPlatform)), 1).Checks["unit"]; got.Elsewhere != 1 || got.ElsewhereSeconds != 3 || got.Other != 0 {
		t.Fatal(got)
	}
	for _, opts := range []EvidenceOptions{{}, {Runs: 1, Without: []string{"["}}} {
		if _, err := f.EvidenceStats(t.Context(), last, opts); err == nil {
			t.Fatal(opts)
		}
	}
}
