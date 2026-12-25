package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const wordsMerged = `{"files": [{"path": "words", "merged": "both\n\n"}]}`

// conflicting has work that conflicts with the remote's main in the file words. more goes
// at the end of trib.yaml, and tool is what main names to solve it.
func conflicting(t *testing.T, more string) (a, b *fixture) {
	t.Helper()
	a, b = twoMachines(t)
	a.write("trib.yaml", a.git("show", "HEAD:trib.yaml")+"\n"+more)
	a.write("words", "base\n\n")
	a.git("commit", "-q", "-m", "add words")
	a.git("push", "-q", "origin", "main")
	a.work("work", "words", "theirs\n\n")
	a.git("push", "-q", "origin", "work")
	a.git("switch", "-q", "main")
	a.write("words", "ours\n\n")
	a.git("commit", "-q", "-m", "change words")
	a.git("push", "-q", "origin", "main")
	a.git("switch", "-q", "work")
	b.git("fetch", "-q", "origin")
	return a, b
}

func mergeTool(t *testing.T) (name string) {
	t.Helper()
	name = "settle-" + strings.ToLower(strings.NewReplacer("/", "-", "_", "-", ",", "", "'", "").Replace(t.Name()))
	install(t, "trib-merge-"+name, "#!/bin/sh\ncat > .git/asked-merge; echo >> .git/asks; cat .git/merge\n")
	return name
}

// settling is tick on a machine that asks the merge tool.
func (f *fixture) settling() {
	f.t.Helper()
	machine := newTrib(f.repo, f.backend, f.out)
	machine.repo.settler = newSettler("main", "", machine.out)
	if err := tickWith(machine); err != nil {
		f.t.Fatal(err)
	}
}

func TestAMergeToolSettlesAConflict(t *testing.T) {
	name := mergeTool(t)
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	b.answers("merge", wordsMerged)
	a.handOver()
	b.settling()
	a.wantLanded("work")
	a.git("fetch", "-q", "origin")
	words, err := a.repo.commands().Blob(t.Context(), "origin/main:words")
	if err != nil || words != "both\n\n" {
		t.Errorf("words = %q, %v", words, err)
	}
	if got := a.git("log", "-1", "--format=%B", "origin/main"); !strings.Contains(got, `Trib-Settled: ["words"] by `+name) || !strings.Contains(got, "good ") {
		t.Errorf("message = %s", got)
	}
	asked, err := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asked-merge"))
	if want := `{"path":"words","base":"base\n\n","ours":"ours\n\n","theirs":"theirs\n\n"}`; err != nil || !strings.Contains(string(asked), want) {
		t.Errorf("asked %s, %v", asked, err)
	}
	if ran, _ := os.ReadFile(b.log); !strings.Contains(string(ran), "ran") {
		t.Error("landed without running the check")
	}
}

func TestWhatAMergeToolSettledStillHasToPass(t *testing.T) {
	name := mergeTool(t)
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	b.answers("merge", wordsMerged)
	a.write("trib.yaml", strings.Replace(a.git("show", "HEAD:trib.yaml"), "test ! -e broken", "! grep both words", 1)+"\n")
	a.git("commit", "-q", "-m", "refuse both")
	a.git("push", "-q", "origin", "work")
	a.handOver()
	b.settling()
	a.wantLanded("")
	a.wantState("returned", "good failed")
}

func TestConflictsThatStay(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, more, answer string
		why                string // part of the reason, besides the conflict
		asked              bool
	}{
		{"no tool", "", wordsMerged, "", false},
		{"left out", "adapters: {merge: TOOL}", `{"files": []}`, "", true},
		{"still in conflict", "adapters: {merge: TOOL}", `{"files": [{"path": "words", "merged": "<<<<<<< a\nx\n=======\ny\n>>>>>>> b\n"}]}`, "", true},
		{"no text", "adapters: {merge: TOOL}", `{"files": [{"path": "words"}]}`, "doesn't say what words is", true},
		{"another file", "adapters: {merge: TOOL}", `{"files": [{"path": "other", "merged": ""}]}`, `nobody asked about "other"`, true},
		{"not installed", "adapters: {merge: absent}", "", "trib-merge-absent isn't installed", false},
		{"takes an approval", "adapters: {merge: TOOL, forge: test}\napproval: [words]", wordsMerged, "", true},
		{"no check sees it", "ignore: [words]\nadapters: {merge: TOOL}", wordsMerged, "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, b := conflicting(t, strings.ReplaceAll(c.more, "TOOL", mergeTool(t))+"\n")
			b.answers("merge", c.answer)
			b.repo.settler = newSettler("main", "", b.out)
			for range 2 {
				tree, why, err := b.repo.merge("origin/main", "origin/work", "main")
				if err != nil || tree != "" || !strings.Contains(why, "conflicts with main") || !strings.Contains(why, c.why) || c.why == "" && strings.Contains(why, "merge tool") {
					t.Errorf("tree %q, why %q, %v", tree, why, err)
				}
			}
			asks, _ := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asks"))
			if want := map[bool]int{true: 1}[c.asked]; len(asks) != want {
				t.Errorf("asked %d times, want %d", len(asks), want)
			}
		})
	}
}

// Only a person can tell what was meant if one side deleted the file.
func TestAMergeToolOnlyGetsFilesThatBothSidesChanged(t *testing.T) {
	name := mergeTool(t)
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	b.answers("merge", wordsMerged)
	a.git("rm", "-q", "words")
	a.git("commit", "-q", "-m", "drop words")
	a.git("push", "-q", "origin", "work")
	b.git("fetch", "-q", "origin")
	b.repo.settler = newSettler("main", "", b.out)
	if _, why, err := b.repo.merge("origin/main", "origin/work", "main"); why == "" || err != nil {
		t.Errorf("why = %q, %v", why, err)
	}
	if _, err := os.Stat(filepath.Join(b.repo.Dir, ".git", "asks")); err == nil {
		t.Error("asked about a file that is gone")
	}
}

func TestAMergeToolIsAskedAgainAfterARest(t *testing.T) {
	name := mergeTool(t)
	_, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	b.answers("merge", `{}`)
	b.repo.settler = newSettler("main", "", b.out)
	if _, why, _ := b.repo.merge("origin/main", "origin/work", "main"); why == "" {
		t.Fatal("merged without an answer")
	}
	b.answers("merge", wordsMerged)
	if _, why, _ := b.repo.merge("origin/main", "origin/work", "main"); why == "" {
		t.Fatal("asked again right away")
	}
	b.repo.settler.rest = time.Now()
	if tree, why, err := b.repo.merge("origin/main", "origin/work", "main"); why != "" || tree == "" || err != nil {
		t.Errorf("why = %q, %v", why, err)
	}
	if tree, _, _ := b.repo.merge("origin/main", "origin/work", "other"); tree != "" {
		t.Error("used it for another branch")
	}
}
