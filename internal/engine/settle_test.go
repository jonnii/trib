package engine

import (
	"context"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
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

// settledBy gives the fixture's questions to its workers.
func settledBy(b *fixture, p *Pool) {
	b.repo.settler = newSettler("main", "", b.out)
	b.repo.settler.workers = p
}

func (p *Pool) connected() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.ContainsFunc(slices.Collect(maps.Values(p.workers)), func(w *poolWorker) bool { return w.asks != nil })
}

func TestAMergeToolRunsOnAWorker(t *testing.T) {
	name := "on-a-worker"
	answer, asked := filepath.Join(t.TempDir(), "answer"), filepath.Join(t.TempDir(), "asked")
	install(t, "trib-merge-"+name, "#!/bin/sh\ncat > /dev/null; pwd >> "+asked+"; cat "+answer+"\n")
	if err := os.WriteFile(answer, []byte(wordsMerged), 0o600); err != nil {
		t.Fatal(err)
	}
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	p, address := pooled(t, b)
	worker(t, a, address, "fast=1", 1)
	a.handOver()
	work := a.git("rev-parse", "HEAD")
	stop := b.watch()
	eventually(t, "it landed", func() bool {
		a.git("fetch", "-q", "origin")
		ok, err := a.repo.contains("origin/main", work)
		return err == nil && ok
	})
	stop()
	where, err := os.ReadFile(asked)
	if dir := strings.TrimSpace(string(where)); err != nil || dir == "" || strings.Contains(dir, b.repo.Dir) {
		t.Errorf("asked in %q, %v", dir, err)
	}
	if len(p.questions) > 0 {
		t.Errorf("%d questions are left", len(p.questions))
	}
}

// A question takes a moment, so it can't wait until a long check is done.
func TestABusyWorkerStillMerges(t *testing.T) {
	name := mergeTool(t)
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	install(t, "trib-merge-"+name, "#!/bin/sh\ncat > /dev/null; printf '%s' '"+wordsMerged+"'\n")
	p, address := pooled(t, b)
	worker(t, a, address, "fast=1", 1)
	started := filepath.Join(t.TempDir(), "started")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go p.Run(ctx, b.unpushed("touch "+started+"; sleep 60", "fast"), io.Discard)
	eventually(t, "the check runs", func() bool { _, err := os.Stat(started); return err == nil })
	settledBy(b, p)
	if tree, why, err := b.repo.merge("origin/main", "origin/work", "main"); tree == "" || why != "" || err != nil {
		t.Errorf("tree %q, why %q, %v", tree, why, err)
	}
	if s := p.status(); len(s.Workers) != 1 || s.Workers[0].Running["fast"] != 1 {
		t.Errorf("the check stopped: %+v", s)
	}
}

func TestWhyAWorkerCouldntMerge(t *testing.T) {
	name := mergeTool(t)
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	p, address := pooled(t, b)
	merge := func(want string) {
		t.Helper()
		settledBy(b, p)
		if tree, why, err := b.repo.merge("origin/main", "origin/work", "main"); tree != "" || err != nil || !strings.Contains(why, want) {
			t.Errorf("tree %q, why %q, %v, want %q", tree, why, err, want)
		}
	}
	install(t, "trib-merge-"+name, "#!/bin/sh\ncat > /dev/null; echo 'no licence' >&2; exit 1\n")
	stop := worker(t, a, address, "fast=1", 1)
	eventually(t, "it is there", p.connected)
	merge(": no licence")
	install(t, "trib-merge-"+name, "#!/bin/sh\necho '{}'\n")
	eventually(t, "it is there", p.connected)
	merge("gave an answer that isn't right")
	stop()

	p, address = pooled(t, b)
	w := &workshop{base: address, password: testPassword, client: workClient, offer: Offer{Name: "old", Take: map[string]int{"fast": 1}, Most: 1}}
	go w.next(t.Context())
	eventually(t, "it is there", p.connected)
	merge("no worker has trib-merge-" + name)

	p, _ = pooled(t, b)
	if _, err := p.ask(t.Context(), 10*time.Millisecond, name, []byte("{}")); err == nil || !strings.Contains(err.Error(), "came within") {
		t.Errorf("without workers: %v", err)
	}
	if len(p.questions) > 0 {
		t.Error("it is still asked")
	}
}

// Workers connect again shortly after the watcher is replaced.
func TestAQuestionWaitsForAWorker(t *testing.T) {
	name := mergeTool(t)
	a, b := conflicting(t, "adapters: {merge: "+name+"}\n")
	install(t, "trib-merge-"+name, "#!/bin/sh\ncat > /dev/null; printf '%s' '"+wordsMerged+"'\n")
	p, address := pooled(t, b)
	settledBy(b, p)
	merged := make(chan string, 1)
	go func() {
		_, why, _ := b.repo.merge("origin/main", "origin/work", "main")
		merged <- why
	}()
	eventually(t, "it is asked", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.questions) == 1 })
	worker(t, a, address, "fast=1", 1)
	if why := <-merged; why != "" {
		t.Error(why)
	}
}
