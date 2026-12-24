package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestConflictPreview(t *testing.T) {
	a, b := twoMachines(t)
	const file = "two\nlines"
	a.write("shared", "one\ntwo\nthree\nfour\nfive\n")
	a.git("commit", "-qm", "common")
	a.git("push", "-q", "origin", "main")
	a.onTop("parent", "main", "base")
	a.git("switch", "-qc", "mine")
	a.write(file, "mine")
	a.write("shared", "mine\ntwo\nthree\nfour\nfive\n")
	a.git("commit", "-qm", "mine")
	a.write("staged", "leave me alone")
	before := a.git("write-tree")
	head := a.git("rev-parse", "HEAD")
	b.work("theirs", file, "theirs")
	b.write("shared", "one\ntwo\nthree\nfour\ntheirs\n")
	b.git("commit", "-qam", "also change shared")
	b.handOver()
	b.onTop("active", "origin/main", file)
	b.write(file, "active")
	b.git("commit", "-qm", "change active")
	b.git("push", "-q", "origin", "active")
	a.out.Reset()
	if err := a.Conflicts(t.Context(), "main", true); err != nil {
		t.Fatal(err)
	}
	var p preview
	if err := json.Unmarshal(a.out.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Head != head || len(p.Against) != 4 {
		t.Fatalf("%+v", p)
	}
	for _, c := range p.Against {
		switch c.Branch {
		case "parent", "origin/main":
			if len(c.Conflicts)+len(c.Shared) != 0 {
				t.Errorf("inherited change: %+v", c)
			}
		case "theirs":
			if !slices.Equal(c.Conflicts, []string{file}) || !slices.Equal(c.Shared, []string{"shared"}) {
				t.Errorf("queued: %+v", c)
			}
		case "active":
			if !slices.Equal(c.Conflicts, []string{file}) {
				t.Errorf("active: %+v", c)
			}
		default:
			t.Errorf("unexpected %+v", c)
		}
	}
	if a.git("write-tree") != before || a.git("rev-parse", "HEAD") != head || len(a.queued().Requests) != 1 {
		t.Fatal("preview changed the index, HEAD or queue")
	}
	b.mustTick()
	a.out.Reset()
	if err := a.Conflicts(t.Context(), "main", false); err != nil {
		t.Fatal(err)
	}
	if got := a.out.String(); !strings.Contains(got, "conflict with origin/main") || !strings.Contains(got, "merges cleanly") || !strings.Contains(got, "restack") {
		t.Fatal(got)
	}
}

func TestConflictPreviewOnDetachedHead(t *testing.T) {
	a := newFixture(t)
	a.git("switch", "--detach", "-q")
	if err := a.Conflicts(t.Context(), "main", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(a.out.String(), "No conflicts") {
		t.Fatal(a.out)
	}
}

func TestConflictPreviewRecommendsRestackAfterParentMoves(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("base", "origin/main", "one")
	a.onTop("top", "base", "two")
	b.says(`{"branches":[{"name":"top","on":"base"}]}`)
	a.handOver()
	b.mustTick()
	a.git("switch", "-q", "base")
	a.write("three", "")
	a.git("commit", "-qm", "extend base")
	a.git("push", "-q", "origin", "base")
	a.git("switch", "-q", "top")
	a.out.Reset()
	if err := a.Conflicts(t.Context(), "main", true); err != nil {
		t.Fatal(err)
	}
	var got preview
	if err := json.Unmarshal(a.out.Bytes(), &got); err != nil || got.Restack != "base" {
		t.Fatalf("%v: %+v", err, got)
	}
}

func TestConflictPreviewOmitsInheritedConflicts(t *testing.T) {
	a, b := twoMachines(t)
	b.work("other", "old", "other")
	b.git("push", "-q", "origin", "other")
	a.write("old", "main")
	a.git("commit", "-qm", "change on main")
	a.git("push", "-q", "origin", "main")
	a.onTop("mine", "main", "mine")
	a.out.Reset()
	if err := a.Conflicts(t.Context(), "main", false); err != nil {
		t.Fatal(err)
	}
	if got := a.out.String(); !strings.Contains(got, "No conflicts") || strings.Contains(got, "old") {
		t.Fatal(got)
	}
}
