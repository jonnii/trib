package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// testAdapter installs an adapter that answers with what a test put in its
// repository, and hooks that write down what they hear there. It returns where.
func testAdapter(dir string) string {
	dir = filepath.Join(dir, "bin")
	script := "#!/bin/sh\ncat > .git/asked.new && mv .git/asked.new .git/asked\ntest -n \"$TRIB_ADAPTER_SECRET\" && cat .git/stacks\n"
	if err := os.Mkdir(dir, 0o755); err != nil {
		panic(err)
	}
	for name, script := range map[string]string{
		"trib-stacks-test": landingScript + strings.TrimPrefix(script, "#!/bin/sh\n") + "}\n",
		"trib-forge-test":  strings.ReplaceAll(strings.ReplaceAll(script, "stacks", "pulls"), "asked", "asked-pulls"),
		"trib-deploy-test": strings.ReplaceAll(strings.ReplaceAll(script, "stacks", "deploy"), "asked", "asked-deploy"),
		"trib-hook-review": "#!/bin/sh\ncat > .git/asked-review && test -n \"$TRIB_ADAPTER_SECRET\" && cat .git/review\n",
		"trib-hook-warn":   "#!/bin/sh\ncat > .git/asked-warn && cat .git/warn\n",
		"trib-hook-test":   "#!/bin/sh\ntest -n \"$TRIB_ADAPTER_SECRET\" && printf '%s\\n' \"$(cat)\" >> .git/told\n",
		"trib-hook-risk": `#!/bin/sh
work=$(tr '{' '\n' | sed -n 's/.*"commit":"\([0-9a-f]*\)".*"files":\["\([a-z]*\)"\].*/\1 \2/p')
echo "$work" | cut -d' ' -f1 >> .git/asked
printf '{"work": ['
echo "$work" | while read -r commit file; do
	case $file in pay) echo "$comma{\"commit\": \"$commit\", \"level\": \"high\", \"reason\": \"it is  about money\", \"alone\": true}" ;;
	*) echo "$comma{\"commit\": \"$commit\", \"level\": \"low\"}" ;; esac
	comma=,
done
echo ']}'
`,
		"trib-step-test": `#!/bin/sh
echo "purge $TRIB_STAGE $TRIB_WITH_zone $CDN $TRIB_SECRET_KEY$KEY$TRIB_ADAPTER_SECRET" >>"$TRIB_WITH_log"
echo "with $CDN"
exit $(cat .git/purge)
`,
		"trib-hook-wrong": "#!/bin/sh\necho '{}'\n",
		"trib-hook-stuck": "#!/bin/sh\ntouch .git/stuck\nsleep 600\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			panic(err)
		}
	}
	return dir
}

// landingScript has the adapter for stacks answer about landing one with what a test put in
// plan, ready, made and finish. It writes down which it was asked, and fails without an answer.
const landingScript = `#!/bin/sh
in=$(cat)
case $in in
*'"ask":"prepare"'*'"plan":'*) echo ready >>.git/calls; exec cat .git/ready ;;
*'"ask":"prepare"'*'"number":'*) exec cat .git/made ;;
*'"ask":"prepare"'*) echo plan >>.git/calls; exec cat .git/plan ;;
*'"ask":"finish"'*'"landed":true'*) echo landed >>.git/calls; exec cat .git/finish ;;
*'"ask":"finish"'*) echo back >>.git/calls; exec cat .git/finish ;;
esac
printf '%s' "$in" | {
`

// stackedOn makes the remote's main use an adapter for stacks.
func stackedOn(t *testing.T, name string) (a, b *fixture) {
	a, b = twoMachines(t)
	a.write("trib.yaml", a.git("show", "HEAD:trib.yaml")+"\nadapters:\n  stacks: "+name+"\n")
	a.git("commit", "-q", "-m", "use "+name)
	a.git("push", "-q", "origin", "main")
	return a, b
}

// says sets what the test adapter answers on this machine.
func (f *fixture) says(answer string) { f.t.Helper(); f.answers("stacks", answer) }

func (f *fixture) answers(ask, answer string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo.Dir, ".git", ask), []byte(answer), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// onTop commits a file on a new branch that starts at another, and pushes it.
func (f *fixture) onTop(branch, on, file string) {
	f.t.Helper()
	f.git("fetch", "-q", "origin")
	f.git("switch", "-q", "-c", branch, on)
	f.write(file, "")
	f.git("commit", "-q", "-m", "add "+file)
	f.git("push", "-q", "origin", branch)
}

func (f *fixture) handOverBranch(branch string) {
	f.t.Helper()
	f.git("switch", "-q", branch)
	f.handOver()
}

func (f *fixture) landed() string {
	f.t.Helper()
	var names []string
	for _, l := range f.queued().Landed {
		names = append([]string{l.Branch}, names...)
	}
	return strings.Join(names, " ")
}

// lander returns what lands one batch after another, as a watcher does that keeps running.
func (f *fixture) lander() (round func()) {
	return f.landerWith(batchPolicy{})
}

func (f *fixture) landerWith(batch batchPolicy) (round func()) {
	l := &lander{Trib: newTrib(f.repo, f.backend, f.out), branch: "main", batch: batch}
	return func() {
		f.t.Helper()
		ref, _, err := l.sync(f.t.Context(), "main")
		if err == nil {
			_, err = l.next(f.t.Context(), ref)
		}
		if err != nil {
			f.t.Fatal(err)
		}
	}
}

func TestAStackLandsFromTheBottomUp(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("bottom", "origin/main", "one")
	a.onTop("top", "bottom", "two")
	a.earlierRequest()
	a.handOverBranch("top")
	a.handOverBranch("bottom")
	if q := a.queued(); len(q.Requests) != 2 || q.Requests[0].Branch != "bottom" || q.Requests[1].On != "bottom" {
		t.Errorf("queue = %+v", q)
	}
	b.mustTick()
	if got := a.landed(); got != "bottom top" {
		t.Errorf("landed %q", got)
	}
	if n := strings.Count(b.out.String(), "landed 2 together (bottom, top)"); n != 1 {
		t.Errorf("not in one run:\n%s", b.out)
	}
}

// A failure before makes trib try less at once, but that doesn't take a stack apart.
func TestASmallBatchTakesAWholeStack(t *testing.T) {
	for name, first := range map[string]bool{"in line": false, "put first": true} {
		t.Run(name, func(t *testing.T) {
			a, b := twoMachines(t)
			a.onTop("one", "origin/main", "1")
			a.onTop("two", "one", "2")
			a.onTop("three", "two", "3")
			a.onTop("four", "three", "4")
			for _, branch := range []string{"one", "two", "three", "four"} {
				a.handOverBranch(branch)
			}
			a.onTop("other", "origin/main", "other")
			a.handOver()
			if first {
				a.prioritize("four", Priority{By: "Ann"})
			}
			b.landerWith(batchPolicy{limit: 2})()
			a.wantLanded("one two three four")
			if !strings.Contains(b.out.String(), "landed 4 together") {
				t.Errorf("not in one run:\n%s", b.out)
			}
		})
	}
}

// Only the end of what lands together is tested, as for any other work.
func TestABrokenParentLandsWithItsRepair(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("base", "origin/main", "broken")
	a.git("switch", "-qc", "repair")
	a.git("rm", "-q", "broken")
	a.write("two", "")
	a.git("commit", "-qm", "repair the parent")
	a.handOver()
	a.handOverBranch("base")
	b.mustTick()
	a.wantLanded("base repair")
}

func TestAStackIsSearchedFromTheBottomUp(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("one", "origin/main", "1")
	a.onTop("two", "one", "2")
	a.onTop("three", "two", "broken")
	a.onTop("four", "three", "4")
	for _, branch := range []string{"four", "three", "two", "one"} {
		a.handOverBranch(branch)
	}
	a.onTop("other", "origin/main", "other")
	a.handOver()
	round := b.lander()
	for range 8 {
		round()
	}
	if got := strings.Fields(a.landed()); !slices.Contains(got, "other") || !slices.Contains(got, "two") || len(got) != 4-1 {
		t.Errorf("landed %q\n%s", got, b.out)
	}
	for _, r := range a.queued().Requests {
		if want := map[string]string{"three": "returned", "four": "held"}[r.Branch]; string(r.State) != want {
			t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
		}
	}
}

func TestGroupsKeepAStackTogether(t *testing.T) {
	a, b := twoMachines(t)
	onFakeClock(t, func(t *testing.T) {
		a.onTop("one", "origin/main", "1")
		for i, branch := range []string{"two", "three", "four", "five", "six"} {
			a.onTop(branch, []string{"one", "two", "three", "four", "five"}[i], []string{"2", "3", "4", "broken", "6"}[i])
		}
		for _, branch := range []string{"six", "five", "four", "three", "two", "one"} {
			a.handOverBranch(branch)
		}
		for i := range 6 {
			a.onTop(fmt.Sprint("other", i), "origin/main", fmt.Sprint("other", i))
			a.handOver()
		}
		b.together, b.ahead = 4, true
		stop := b.watch()
		defer stop()
		patiently(t, "all below the broken one lands", func() bool {
			got := strings.Fields(a.landed())
			return len(got) == 10 && slices.Contains(got, "four")
		})
		patiently(t, "that comes back, and what builds on it waits", func() bool {
			a.git("fetch", "-q", "origin")
			q := a.queued().Requests
			return len(q) == 2 && q[0].Branch == "five" && q[0].State == "returned" && q[1].State == "held"
		})
		if t.Failed() {
			t.Log(b.said())
		}
	}, a, b)
}

// A child contains its parent, so landing it would take along what isn't handed over any more.
func TestAChildWaitsIfItsParentIsRewrittenWhileBothAreInLine(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("wrong", "origin/main", "broken")
	a.onTop("base", "origin/main", "one")
	a.onTop("top", "base", "two")
	for _, branch := range []string{"wrong", "base", "top"} {
		a.handOverBranch(branch)
	}
	round := b.lander()
	round() // all three fail together
	a.wantLanded("")
	a.git("switch", "-q", "base")
	a.git("commit", "-q", "--amend", "-m", "another one")
	a.git("push", "-q", "--force", "origin", "base")
	for range 4 {
		round()
	}
	a.wantLanded("")
	r := a.queued().Requests
	if i := slices.IndexFunc(r, func(q Request) bool { return q.Branch == "top" }); i < 0 || r[i].State != "held" || !r[i].Restack {
		t.Fatalf("requests = %+v", r)
	}
}

// A merge builds on several branches, and all of those have to come first.
func TestWorkWaitsForAllThatItBuildsOn(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("bad", "origin/main", "broken")
	a.onTop("good", "origin/main", "one")
	a.git("switch", "-qc", "both")
	a.git("merge", "-q", "--no-edit", "bad")
	for _, branch := range []string{"bad", "good", "both"} {
		a.handOverBranch(branch)
	}
	round := b.lander()
	for range 6 {
		round()
	}
	a.wantLanded("good")
	for _, r := range a.queued().Requests {
		if want := map[string]string{"bad": "returned", "both": "held"}[r.Branch]; string(r.State) != want {
			t.Errorf("%s is %s: %s", r.Branch, r.State, r.Why)
		}
	}
}

// The commits don't show that top is stacked on bottom, because bottom was changed.
func TestWorkWaitsForAChangedBranchBelowIt(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("bottom", "origin/main", "one")
	a.onTop("top", "bottom", "two")
	a.git("switch", "-q", "bottom")
	a.write("more", "")
	a.git("commit", "-q", "--amend", "-m", "add one and more")
	a.git("push", "-q", "--force", "origin", "bottom")
	b.says(`{"branches": [{"name": "top", "on": "bottom", "new": 1}, {"name": "bottom", "on": "main"}, {"name": "gone", "on": "top"}]}`)
	a.handOverBranch("top")
	if on := a.queued().Requests[0].On; on != "" {
		t.Errorf("top is on %q before anyone asked", on)
	}
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	q := a.queued()
	if len(q.Requests) != 1 || q.Requests[0].State != "held" || !strings.Contains(q.Requests[0].Why, "builds on bottom, which has commits that this doesn't") || q.Requests[0].On != "bottom" {
		t.Fatalf("queue = %+v", q)
	}
	if q.Stacks == nil || q.Stacks.From != "test" || q.Stacks.Error != "" {
		t.Errorf("stacks = %+v", q.Stacks)
	}
	asked, _ := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "asked"))
	if want := `{"version":1,"ask":"stacks","remote":"origin","target":"main","branches":["bottom","top"]}`; string(asked) != want {
		t.Errorf("asked %s, want %s", asked, want)
	}

	a.handOverBranch("bottom")
	for range 2 {
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	if got := a.landed(); got != "bottom top" {
		t.Errorf("landed %q\n%s", got, b.out)
	}
	if out := b.out.String(); !strings.Contains(out, "builds on bottom, which lands first") {
		t.Errorf("got:\n%s", out)
	}
}

func TestWorkWaitsWhileTheBranchBelowItIsHandedBack(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("bottom", "origin/main", "broken")
	a.onTop("top", "origin/main", "two") // as if it was restacked on an older bottom
	b.says(`{"branches": [{"name": "top", "on": "bottom"}]}`)
	a.handOverBranch("bottom")
	a.handOverBranch("top")
	for range 2 {
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	q := a.queued()
	if len(q.Landed) != 0 || len(q.Requests) != 2 {
		t.Fatalf("queue = %+v", q)
	}
	for _, r := range q.Requests {
		if r.Branch == "top" && (r.State != "held" || !strings.HasSuffix(r.Why, "which was handed back")) {
			t.Errorf("top = %+v", r)
		}
	}
	// Without its branch, nothing is left to wait for.
	a.git("push", "-q", "origin", ":bottom")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if got := a.landed(); got != "top" {
		t.Errorf("landed %q", got)
	}
}

func TestTroubleWithAnAdapterDoesNotStopLanding(t *testing.T) {
	for name, want := range map[string]string{"test": "No such file", "absent": "trib-stacks-absent isn't installed"} {
		t.Run(name, func(t *testing.T) {
			a, b := stackedOn(t, name)
			a.onTop("work", "origin/main", "one")
			a.handOver()
			a.onTop("next", "work", "two")
			if err := b.tick(); err != nil {
				t.Fatal(err)
			}
			q := a.queued()
			if a.landed() != "work" || q.Stacks == nil || !strings.Contains(q.Stacks.Error, want) {
				t.Errorf("queue = %+v, stacks = %+v", q, q.Stacks)
			}
		})
	}
}

func TestChecksCannotSeeWhatIsForAdapters(t *testing.T) {
	a := newFixture(t)
	a.write("trib.yaml", "checks:\n  good: test -z \"$TRIB_ADAPTER_SECRET\"\nstages:\n  - name: fast\n    checks: [good]\n")
	a.git("commit", "-q", "-m", "look for a secret")
	if err := a.run(); err != nil {
		t.Errorf("%v\n%s", err, a.out)
	}
}

func TestStacksThatGoInCirclesHoldNothing(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("one", "origin/main", "one")
	a.onTop("two", "one", "two")
	b.says(`{"branches": [{"name": "one", "on": "two"}, {"name": "two", "on": "one"}]}`)
	a.handOverBranch("two")
	if err := b.tick(); err != nil {
		t.Fatal(err)
	}
	if got := a.landed(); got != "two" {
		t.Errorf("landed %q", got)
	}
}

func TestAConflictWithWhatABranchWasBuiltOnSaysToRestack(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.git("switch", "-q", "-c", "bottom", "origin/main")
	a.write("one", "old\n")
	a.git("commit", "-q", "-m", "add one")
	a.onTop("top", "bottom", "two")
	a.git("switch", "-q", "bottom")
	a.write("one", "new\n")
	a.git("commit", "-q", "--amend", "-m", "add one")
	a.git("push", "-q", "--force", "origin", "bottom")
	b.says(`{"branches": [{"name": "top", "on": "bottom"}, {"name": "bottom", "on": "main"}]}`)
	a.handOverBranch("bottom")
	a.handOverBranch("top")
	for range 3 {
		if err := b.tick(); err != nil {
			t.Fatal(err)
		}
	}
	got := a.explained()
	if len(got) != 1 || !strings.Contains(got[0].Why, "conflicts with main") || !strings.Contains(got[0].Why, "built on bottom") || !strings.Contains(got[0].Next, "Restack") {
		t.Errorf("explained %+v", got)
	}
}

func TestAChildWaitsWhileItsParentIsHandedBack(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("base", "origin/main", "broken")
	a.git("switch", "-qc", "repair")
	a.git("rm", "-q", "broken")
	a.write("two", "")
	a.git("commit", "-qm", "repair the parent")
	a.handOverBranch("base")
	b.mustTick()
	a.handOverBranch("repair")
	b.mustTick()
	a.wantLanded("")
	a.onTop("independent", "origin/main", "three")
	a.handOver()
	b.mustTick()
	a.wantLanded("independent")
	q := a.queued()
	if len(q.Requests) != 2 || q.Requests[0].State != "returned" || q.Requests[1].State != "held" || !strings.Contains(q.Requests[1].Why, "base, which was handed back") {
		t.Fatalf("requests = %+v", q.Requests)
	}
}

func TestExplicitStackNeedsSeparateSubmissions(t *testing.T) {
	a, b := stackedOn(t, "test")
	a.onTop("base", "origin/main", "one")
	a.onTop("middle", "base", "two")
	a.onTop("top", "middle", "three")
	b.says(`{"branches":[{"name":"top","on":"middle"},{"name":"middle","on":"base"}]}`)
	a.handOver()
	b.mustTick()
	a.wantState("held", "Run trib land on middle")
	a.handOverBranch("middle")
	b.mustTick()
	a.wantLanded("")
	a.handOverBranch("base")
	b.mustTick()
	a.wantLanded("base middle top")
}

func TestRewrittenParentRequiresRestackingWaitingChild(t *testing.T) {
	a, b := twoMachines(t)
	a.onTop("base", "origin/main", "broken")
	a.onTop("top", "base", "child")
	a.handOver()
	a.handOverBranch("base")
	b.mustTick()
	a.wantLanded("")
	old := a.git("rev-parse", "HEAD")
	a.git("rm", "-q", "broken")
	a.write("fixed", "")
	a.git("commit", "-q", "--amend", "-m", "fix base")
	a.git("push", "-q", "--force", "origin", "base")
	b.mustTick()
	a.wantLanded("")
	a.handOver()
	b.mustTick()
	b.mustTick()
	a.wantLanded("base")
	if r := a.queued().Requests; len(r) != 1 || r[0].BlockedBy != "base" || !r[0].Restack || r[0].State != "held" {
		t.Fatalf("waiting child = %+v", r)
	}
	a.git("switch", "-q", "-c", "next", "top")
	out, err := a.saying(func() error { return a.Start(t.Context(), "main", "more work") })
	if err != nil || strings.Contains(out, "handed back:") {
		t.Fatalf("start: %v, %s", err, out)
	}
	wantAll(t, out, "restack needed on top", "from base", "run trib land again")
	a.git("rebase", "--onto", "base", strings.TrimSpace(old), "top")
	out, _ = a.saying(func() error {
		a.tellCameBack(a.out, a.repo.submissionState("main"), "")
		return nil
	})
	if strings.Contains(out, "restack needed") {
		t.Fatalf("warning after restacking: %s", out)
	}
	a.git("push", "-q", "--force", "origin", "top")
	b.mustTick()
	a.wantLanded("base")
	a.handOver()
	b.mustTick()
	a.wantLanded("base top")
}
