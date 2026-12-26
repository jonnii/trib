package engine

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestWorkWithoutEvidence(t *testing.T) {
	f := newFixture(t)
	f.write("trib.yaml", "ignore: [\"*.md\"]\nchecks:\n  unit:\n    run: go test\nstages:\n  - name: fast\n    checks: [unit]\n")
	f.commit("configure")
	proof := trailer("unit", "abc", time.Second, "")
	head := f.git("rev-parse", "HEAD")
	n := 0
	change := func(file, message string) {
		t.Helper()
		n++
		f.write(file, fmt.Sprint(n))
		f.git("add", "-A")
		f.git("commit", "-qm", message)
	}
	// land merges work that starts at main, or goes on from what the last one left.
	land := func(stacked bool, work func()) {
		t.Helper()
		if !stacked {
			f.git("switch", "-q", "--detach", head)
		}
		work()
		tip := f.git("rev-parse", "HEAD")
		tree := f.git("merge-tree", "--write-tree", head, tip)
		merge, err := f.repo.makeLanding(tree, head, Request{Branch: "work", Title: "work", SHA: tip}, 1, nil, time.Second, " run=r")
		if err != nil {
			t.Fatal(err)
		}
		head = merge
	}
	proven := "code\n\n" + proof
	var want []string
	for _, c := range []struct {
		name, want string
		stacked    bool
		work       func()
	}{
		{"checked", "some", false, func() { change("a", proven) }},
		{"unchecked", "none", false, func() { change("b", "code") }},
		{"checked, then a document", "some", false, func() { change("c", proven); change("c.md", "words") }},
		{"checked, then nothing", "some", false, func() { change("d", proven); f.git("commit", "--allow-empty", "-qm", "again") }},
		{"checked, then more code", "none", false, func() { change("e", proven); change("e", "more") }},
		{"only a document", "", false, func() { change("f.md", "words") }},
		{"a document on top of what landed", "", true, func() { change("g.md", "words") }},
		{"checked, then merged with main", "none", false, func() {
			f.git("switch", "-q", "--detach", head+"~2")
			change("h", proven)
			f.git("merge", "-q", "--no-ff", "-m", "merge main", head)
		}},
	} {
		land(c.stacked, c.work)
		want = append(want, c.name+": "+c.want)
	}
	h, err := f.History("main", head)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Landings) != len(want) {
		t.Fatalf("%d landings, not %d", len(h.Landings), len(want))
	}
	for i, l := range h.Landings {
		if name, _, _ := strings.Cut(want[i], ": "); name+": "+l.Evidence != want[i] {
			t.Errorf("got %q, want %s", l.Evidence, want[i])
		}
	}
}
