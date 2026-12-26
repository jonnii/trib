package engine

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// These are about somebody who can't push to the repository, but whose pull request a person
// merged without trib. SECURITY.md says what they must not be able to do.

// believesAnyone turns that on in trib.yaml, in the newest commit of main.
func (f *fixture) believesAnyone() {
	f.t.Helper()
	config, err := os.ReadFile(f.repo.Dir + "/trib.yaml")
	if err != nil {
		f.t.Fatal(err)
	}
	f.write("trib.yaml", "evidence: anyone\n"+string(config))
	f.git("commit", "-q", "--amend", "--no-edit")
	f.git("push", "-q", "-f", "origin", "main")
}

// stranger commits something broken on a branch, and says that trib landed it and that it passed.
func (f *fixture) stranger() {
	f.t.Helper()
	f.git("switch", "-q", "-c", "stranger")
	f.write("broken", "")
	made := trailer("good", evidenceKey(f.git("write-tree"), f.command()), time.Second, "")
	f.git("commit", "-q", "--author", "trib <"+tribAddress+">", "-m", "Land stranger", "-m",
		landedTrailer+": stranger request="+f.git("rev-parse", "HEAD")+" waited=1s together=1\n"+made)
	f.git("switch", "-q", "main")
}

func TestEvidenceOfStrangersDoesntCount(t *testing.T) {
	for how, merge := range map[string][][]string{
		"merged":   {{"merge", "-q", "--no-ff", "-m", "Merge pull request #1", "stranger"}},
		"squashed": {{"merge", "-q", "--squash", "stranger"}, {"commit", "-q", "-C", "stranger"}},
		"rebased":  {{"commit", "-q", "--allow-empty", "-m", "other"}, {"cherry-pick", "stranger"}},
	} {
		for _, anyone := range []bool{false, true} {
			t.Run(how+map[bool]string{true: ", but anyone counts"}[anyone], func(t *testing.T) {
				a, b := twoMachines(t)
				if anyone {
					a.believesAnyone()
				}
				if err := b.run(); err != nil {
					t.Fatal(err)
				}
				before := a.sharedTag()
				a.stranger()
				for _, args := range merge {
					a.git(args...)
				}
				a.git("push", "-q", "origin", "main")
				err := b.run()
				if anyone {
					if err != nil || a.sharedTag() != a.remoteMain() {
						t.Errorf("didn't count: %v", err)
					}
					return
				}
				if !errors.Is(err, ErrChecksFailed) {
					t.Errorf("err = %v, want ErrChecksFailed", err)
				}
				if got := a.sharedTag(); got != before {
					t.Errorf("the tag moved to %s", got)
				}
				// It doesn't start to count once other work lands on top.
				a.git("switch", "-q", "-c", "work")
				a.write("other", "")
				a.git("commit", "-q", "-m", "other")
				found, _, err := b.evidence(b.git("rev-parse", "origin/main"))
				if err != nil {
					t.Fatal(err)
				}
				head := a.git("rev-parse", "main")
				landing, err := a.repo.commitLanding(a.git("rev-parse", "work^{tree}"), head, Request{Branch: "work", SHA: a.git("rev-parse", "work")}, 1, nil)
				if err != nil {
					t.Fatal(err)
				}
				after, _, err := a.evidence(landing)
				if err != nil {
					t.Fatal(err)
				}
				if len(found) != 0 || len(after) != 0 {
					t.Errorf("counts %v, and with work on top %v", found, after)
				}
			})
		}
	}
}

func TestWhatCountsGoesByWhoBroughtItFirst(t *testing.T) {
	// Newest first, as git lists them. The stranger's commit s came with m, which somebody
	// merged by hand. trib landed w, which was made on top of that.
	all := []*pastCommit{
		{sha: "l", parents: []string{"m", "w"}, committer: tribAddress},
		{sha: "w", parents: []string{"m"}, committer: "ann@example.com"},
		{sha: "m", parents: []string{"a", "s"}, committer: "noreply@github.com"},
		{sha: "s", parents: []string{"a"}, committer: tribAddress},
		{sha: "a", parents: []string{"b", "v"}, committer: tribAddress},
		{sha: "v", parents: []string{"b"}, committer: "ann@example.com"},
		{sha: "b", parents: []string{"older"}, committer: "ann@example.com"},
	}
	names := func(past []*pastCommit) string {
		var got []string
		for _, c := range past {
			got = append(got, c.sha)
		}
		return strings.Join(got, "")
	}
	none := func(*pastCommit) bool { return false }
	if got := names(landed(all, none)); got != "lwav" {
		t.Errorf("counts %s, want l w a v", got)
	}
	// A branch on top of m, which hasn't landed.
	if got := names(landed(all[1:], func(c *pastCommit) bool { return c.sha == "w" })); got != "wav" {
		t.Errorf("on a branch it counts %s, want w a v", got)
	}
	if got := landed(nil, none); len(got) != 0 {
		t.Errorf("made up %v", got)
	}
}
