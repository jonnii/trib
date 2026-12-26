package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// inAHurry has production on its first commit, and another on main that staging hasn't seen.
// The watcher b runs until the test ends. The checks before production are good and slow.
func inAHurry(t *testing.T, rules ...string) (a, b *fixture, staging, production *host, first, second string) {
	a, b, staging, production, _ = withDeploys(t)
	config := strings.Replace(a.git("show", "HEAD:trib.yaml"), "stages:\n  - name: fast\n    checks: [good]\n",
		"  slow: echo slow >> "+a.log+"; while test -e "+a.log+".hold; do sleep 0.02; done; test ! -e bug && test ! -e "+a.log+".down\nstages:\n  - name: fast\n    checks: [good]\n  - name: soak\n    checks: [slow]\n", 1)
	config += "\n"
	if len(rules) > 0 { // these are about a slow check that takes a parameter
		config = strings.Replace(config, "  slow: echo slow >> ", "  slow:\n    with: {how: full}\n    run: echo $how >> ", 1) + "    hotfix: " + rules[0] + "\n"
	}
	a.write("trib.yaml", config)
	a.write("code", "one\n")
	a.git("commit", "-q", "-m", "soak it")
	a.git("push", "-q", "origin", "main")
	first = a.git("rev-parse", "main")
	staging.running.Store(first)
	production.running.Store(first)
	b.deploying("deployed")
	stop := b.watch()
	t.Cleanup(stop)
	eventually(t, "production passes", func() bool { return a.shared("confidence/production") == first })
	a.push("other")
	second = a.git("rev-parse", "main")
	return a, b, staging, production, first, second
}

func (f *fixture) hotfix(branch, file, content string, trailers ...string) {
	f.t.Helper()
	if _, _, err := f.StartHotfix(context.Background(), "main", "production", branch); err != nil {
		f.t.Fatal(err)
	}
	f.write(file, content)
	args := []string{"commit", "-q", "-m", "mend " + file}
	for _, tr := range trailers {
		args = append(args, "--trailer", tr)
	}
	f.git(args...)
}

// ship promotes a commit, which production runs as soon as trib deploys it.
func (f *fixture) ship(production *host, from, to string) {
	f.t.Helper()
	c := &fixture{newTrib(f.repo, f.backend, new(bytes.Buffer)), f.t, new(bytes.Buffer), f.log}
	done := make(chan error, 1)
	go func() {
		done <- c.Promote(context.Background(), PromoteOptions{
			Branch: "main", Stage: "production", Commit: to, From: from,
			Wait: WaitOptions{Timeout: 20 * time.Second, Interval: 20 * time.Millisecond},
		})
	}()
	eventually(f.t, "it is under way", func() bool {
		p := f.promoted()
		return p.Commit == to && p.State != "" || len(done) > 0
	})
	production.running.Store(to)
	if err := <-done; err != nil {
		f.t.Fatalf("%v, %s", err, f.promoted())
	}
}

func (f *fixture) landHotfix(answers ...string) error {
	return f.LandHotfix(context.Background(), "main", "production", HotfixOptions{Answers: answers, Wait: WaitOptions{Timeout: 20 * time.Second, Interval: 20 * time.Millisecond}})
}

func (f *fixture) hotfixTip() string { return f.atRemote("refs/heads/" + hotfixBranch("production")) }

func (f *fixture) lineOf() *HotfixLine { return f.stage("production").Environment.Hotfix }

func TestHotfixGoesFromProductionToMain(t *testing.T) {
	a, _, staging, production, first, second := inAHurry(t)
	a.hotfix("fix/one", "mended", "x")
	if on := a.git("merge-base", "HEAD", "main"); on != first {
		t.Fatalf("it started off %s, want %s", short(on), short(first))
	}
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	if files := a.remote("ls-tree", "--name-only", fix); strings.Contains(files, "other") || !strings.Contains(files, "mended") {
		t.Errorf("the hotfix has %q", files)
	}

	// It is what a promotion takes by itself, and brings nothing else.
	m := a.preview("")
	if !m.Hotfix || m.From != first || m.To.SHA != fix || m.To.Title != "mend mended" || len(m.Changes) != 1 || m.Files != 1 || !strings.Contains(strings.Join(m.Look, "\n"), "This is a hotfix, so it hasn't been through staging.") {
		t.Fatalf("hotfix preview: %+v", m.Manifest)
	}
	a.ship(production, first, fix)

	// Main has gone on, and gets it too.
	eventually(t, "main has it", func() bool { l := a.lineOf(); return l != nil && l.Fixes[0].How == "merged" && l.Fixes[0].Live })
	merged := a.remoteMain()
	if ok, _ := a.repo.contains(merged, second); !ok {
		t.Error("main lost something")
	}
	if c := a.git("log", "-1", "--format=%B", merged); !strings.Contains(c, "Trib-Hotfix: "+fix) {
		t.Errorf("main has it as:\n%s", c)
	}
	staging.running.Store(second)
	eventually(t, "staging passes without it", func() bool { return a.shared("confidence/staging") == second })
	if err := a.promote(fix, second); err == nil || !strings.Contains(err.Error(), "it lacks the hotfix "+short(fix)) {
		t.Errorf("err = %v", err)
	}
	// Whoever looks hears of it before what the promotion would bring.
	if e := a.stage("production").Environment; e.Ready != second || !strings.Contains(e.Refused, "it lacks the hotfix "+short(fix)) {
		t.Errorf("status has %+v", e)
	}
	if draft := a.preview(second); !strings.Contains(draft.Refused, "it lacks the hotfix") || len(draft.Changes) == 0 || !strings.Contains(strings.Join(draft.Look, "\n"), "It takes away the hotfix "+short(fix)) {
		t.Errorf("unexpected refused preview: %+v", draft.Manifest)
	}
	staging.running.Store(merged)
	eventually(t, "staging passes with it", func() bool { return a.shared("confidence/staging") == merged })
	if e := a.stage("production").Environment; e.Ready != merged || e.Refused != "" {
		t.Errorf("status has %+v", e)
	}
	a.refuse("refs/trib/promote/asked/*")
	if err := a.promote(fix, merged); err == nil || !strings.Contains(err.Error(), "promote it on trib's page") {
		t.Errorf("err = %v", err)
	}
	a.refuse("nothing")
	preview := a.preview(merged)
	a.ship(production, fix, merged)
	eventually(t, "the hotfix branch is gone", func() bool { return a.hotfixTip() == "" })
	r := a.releases()
	if len(r) != 2 || !r[0].Runs || r[0].Hotfix || r[1].Runs || !r[1].Hotfix {
		t.Fatalf("releases: %+v", r)
	}
	if got := r[1]; got.Title != "mend mended" || got.Commit != fix || !slices.Equal(shas(got.Changes), []string{fix}) || len(got.Removed) != 0 {
		t.Errorf("the hotfix release: %+v", got)
	}
	if preview.Back || !slices.Equal(shas(preview.Changes), shas(r[0].Changes)) || len(preview.Changes) != 2 || !preview.Changes[0].Had || preview.Changes[1].Had {
		t.Errorf("preview after hotfix: %+v", preview.Changes)
	}
	// Production had the hotfix, so only the other change is new.
	if got := r[0]; !slices.Equal(shas(got.Changes), []string{merged, second}) || !got.Changes[0].Had || got.Changes[1].Had || len(got.Removed) != 0 {
		t.Errorf("the release after it: %+v", got)
	}
	if l := a.lineOf(); l != nil {
		t.Errorf("there are hotfixes left: %+v", l)
	}
}

func TestHotfixThatConflictsNeedsAnother(t *testing.T) {
	a, _, staging, production, first, _ := inAHurry(t)
	a.write("code", "two\n")
	a.git("commit", "-q", "-m", "change the code")
	a.git("push", "-q", "origin", "main")
	a.hotfix("fix/code", "code", "one, mended\n")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	a.ship(production, first, fix)
	eventually(t, "it is handed back", func() bool { l := a.lineOf(); return l != nil && l.Merge != nil && l.Merge.State == "returned" })
	if why := a.lineOf().Merge.Why; !strings.Contains(why, "conflicts with main") || !strings.Contains(why, "Trib-Hotfix: "+short(fix)) {
		t.Errorf("why = %s", why)
	}

	a.git("switch", "-q", "main")
	a.work("better", "code", "two, mended\n")
	a.git("commit", "-q", "--amend", "-m", "mend it properly\n\nTrib-Hotfix: "+short(fix))
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	better := a.remoteMain()
	eventually(t, "that takes its place", func() bool { f := a.lineOf().Fixes[0]; return f.How == "matched" && f.In == better })
	if a.lineOf().Merge != nil {
		t.Error("it still waits to be merged")
	}
	if s, err := a.Snapshot(context.Background(), "main"); err != nil || len(s.Commits[0].Hotfixes) != 1 {
		t.Errorf("%v, %+v", err, s.Commits[0])
	}
	staging.running.Store(better)
	eventually(t, "staging passes", func() bool { return a.shared("confidence/staging") == better })
	a.ship(production, fix, better)
}

// Whoever is in a hurry has to know that it isn't their hotfix that is broken.
func TestHotfixWhileTheEnvironmentIsDown(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	if err := os.WriteFile(a.log+".down", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); !errors.Is(err, ErrReturned) || !strings.Contains(a.out.String(), "slow "+brokenAnyway) {
		t.Errorf("err = %v\n%s", err, a.out)
	}
}

// The same, but the person does what trib failed to: merge it.
func TestHotfixMergedByHand(t *testing.T) {
	a, b, _, production, first, _ := inAHurry(t)
	a.write("code", "two\n")
	a.git("commit", "-q", "-m", "change the code")
	a.git("push", "-q", "origin", "main")
	a.hotfix("fix/code", "code", "one, mended\n")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	a.ship(production, first, fix)
	eventually(t, "it is handed back", func() bool { l := a.lineOf(); return l != nil && l.Merge != nil && l.Merge.State == "returned" })
	a.git("switch", "-q", "-c", "by-hand", "main")
	a.git("merge", "-q", "-s", "ours", "-m", "merge the hotfix", fix)
	a.write("code", "two, mended\n")
	a.git("commit", "-q", "--amend", "--no-edit")
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	eventually(t, "main has it", func() bool { return a.lineOf().Fixes[0].How == "merged" })
	if said := b.said(); strings.Contains(said, "could not clean up") {
		t.Errorf("the watcher says:\n%s", said)
	}
}

func TestHotfixGetsToMainOnceThatWorks(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	a.push("broken")
	broken := a.git("rev-parse", "main")
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	eventually(t, "it is handed back", func() bool { l := a.lineOf(); return l != nil && l.Merge != nil && l.Merge.State == "returned" })
	if a.remoteMain() != broken {
		t.Fatal("it landed on a broken main")
	}
	a.git("switch", "-q", "main")
	a.git("rm", "-q", "broken")
	a.git("commit", "-q", "-m", "mend main")
	a.git("push", "-q", "origin", "main")
	eventually(t, "main has it", func() bool { return a.lineOf().Fixes[0].How == "merged" })
}

func TestHotfixSkipsChecks(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	// The bug fails the slow check, which the hotfix has no time for.
	a.hotfix("fix/bug", "bug", "x", "Trib-Skip: slow")
	if err := a.landHotfix(); err == nil || !strings.Contains(err.Error(), "doesn't say why") {
		t.Fatalf("err = %v", err)
	}
	a.git("commit", "-q", "--amend", "-m", "mend bug", "--trailer", "Trib-Skip: slow", "--trailer", "Trib-Skip-Reason: the site is down")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	eventually(t, "the skipped check has run", func() bool {
		f := a.lineOf().Fixes[0]
		return len(f.Checks) == 1 && f.Checks[0].State == "failed" && f.Log != ""
	})
	if m := a.preview(""); !strings.Contains(strings.Join(m.Look, "\n"), "skipped slow: the site is down; slow failed since") || m.Refused != "" {
		t.Errorf("unexpected skipped check preview: %+v", m.Manifest)
	}
	// On main, nothing is skipped.
	eventually(t, "main has it", func() bool { return a.lineOf().Fixes[0].In != "" })
	if m := a.git("log", "-1", "--format=%B", a.remoteMain()); strings.Contains(m, "Trib-Skip") {
		t.Errorf("main has:\n%s", m)
	}
	// One that fails a check without saying so doesn't get anywhere.
	a.hotfix("fix/more", "broken", "x")
	if err := a.landHotfix(); !errors.Is(err, ErrReturned) || a.hotfixTip() != fix {
		t.Errorf("err = %v", err)
	}
}

func TestHotfixHasRules(t *testing.T) {
	const questions = `attest: ["What is broken?", "How do you know?"]`
	a, _, _, production, first, _ := inAHurry(t, "{checks: [fast, {slow: {how: short}}], "+questions+"}")
	ran := func(how string) int {
		log, _ := os.ReadFile(a.log)
		return strings.Count(string(log), how+"\n")
	}
	a.hotfix("fix/one", "mended", "x")
	for want, answers := range map[string][]string{
		"this has 0 of 2":                   nil,
		"this has 1 of 2":                   {"nobody can log in"},
		"this has 3 of 2":                   {"a", "b", "c"},
		"2. How do you know?":               {"nobody can log in", " "},
		`-hotfix production -answer "1 ...`: nil,
	} {
		if err := a.landHotfix(answers...); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want %s", answers, err, want)
		}
	}
	a.by = Makers{Person: "Ann", Agents: []Agent{{Name: "robot", Session: "7"}}}
	if err := a.landHotfix("nobody can  log in", "I logged in"); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	if c := a.git("log", "-1", "--format=%B", fix); !strings.Contains(c, "Trib-Asked: What is broken?\nTrib-Answered: nobody can log in\n") || !strings.Contains(c, "Trib-Attested-By: Ann agent=robot session=7\n") {
		t.Errorf("the hotfix says:\n%s", c)
	}
	if ran("short") != 1 {
		t.Errorf("the short check ran %d times", ran("short"))
	}
	// The long one is something else, and still has to run.
	eventually(t, "the full check has run", func() bool {
		f := a.lineOf().Fixes[0]
		return len(f.Checks) == 1 && f.Checks[0].State == "passed" && f.Checks[0].Evidence == "" && slices.Equal(f.Later, []string{"slow"})
	})
	m := a.preview("")
	look := strings.Join(m.Look, "\n")
	for _, want := range []string{"didn't have to wait for slow; slow passed since", "What is broken? Answer by robot for Ann, for " + short(fix) + ": nobody can log in"} {
		if !strings.Contains(look, want) {
			t.Errorf("no %q in:\n%s", want, look)
		}
	}
	if f := m.Hotfixes[0]; m.Refused != "" || f.Attested == nil || f.Attested.Agent.Session != "7" || f.Attested.Answers[1].Answer != "I logged in" {
		t.Errorf("%+v, %+v", m.Manifest, f.Attested)
	}
	if !slices.ContainsFunc(m.Proof, func(p Proof) bool { return p.Name == "slow (how=short)" && p.By == ProofLand }) {
		t.Errorf("proof: %+v", m.Proof)
	}
	a.ship(production, first, fix)

	// It can't skip what the rules ask for, and can't change them for itself or the next one.
	a.hotfix("fix/two", "mended", "y", "Trib-Skip: slow", "Trib-Skip-Reason: hurry")
	if err := a.landHotfix("a", "b"); err == nil || !strings.Contains(err.Error(), "every hotfix for production needs") {
		t.Errorf("err = %v", err)
	}
	a.git("switch", "-q", "--detach", fix)
	config := a.git("show", "HEAD:trib.yaml")
	a.hotfix("fix/rules", "trib.yaml", strings.Replace(config, "{slow: {how: short}}], "+questions, "], attest: [Really]", 1)+"\n")
	if err := a.landHotfix("a"); err == nil || !strings.Contains(err.Error(), "What is broken?") {
		t.Errorf("err = %v", err)
	}
	// Nor can it take out the check.
	config = strings.Replace(config, "with: {how: full}", "with: {what: full}", 1)
	config = strings.Replace(config, "{slow: {how: short}}", "slow", 1)
	a.write("trib.yaml", config+"\n")
	a.git("commit", "-q", "--amend", "-m", "no short one")
	if err := a.landHotfix("a", "b"); !errors.Is(err, ErrReturned) || !strings.Contains(a.out.String(), "needs slow (how=short), but this one") {
		t.Errorf("err = %v\n%s", err, a.out)
	}
}

// Without the command that asks, somebody can still hand a hotfix over.
func TestHotfixWithoutAnswersIsHandedBack(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t, `{attest: ["What is broken?"]}`)
	a.hotfix("fix/one", "mended", "x")
	a.git("push", "-q", "origin", "fix/one")
	id, err := a.repo.emptyCommit(context.Background(), "HEAD", "one")
	if err != nil {
		t.Fatal(err)
	}
	a.git("push", "-q", "origin", id+":"+protocol.RequestPrefix(hotfixBranch("production"))+"fix/one")
	eventually(t, "it is handed back", func() bool {
		l := a.lineOf()
		return l != nil && len(l.Requests) == 1 && l.Requests[0].State == "returned"
	})
	if why := a.lineOf().Requests[0].Why; !strings.Contains(why, "answers that this lacks: What is broken?") {
		t.Errorf("why = %s", why)
	}
	if err := a.landHotfix("the login"); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	// It has no rules about checks, so it needs them all.
	if f := a.lineOf().Fixes[0]; len(f.Later) > 0 || f.Attested == nil {
		t.Errorf("%+v", f)
	}
}

func TestHotfixLeavesTheRestOut(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	a.work("fix/late", "mended", "x")
	if err := a.landHotfix(); err == nil || !strings.Contains(err.Error(), "it also has 1 commit that landed since") {
		t.Errorf("err = %v", err)
	}
	// Someone can ask without that command.
	a.git("push", "-q", "origin", "fix/late")
	id, err := a.repo.emptyCommit(context.Background(), "HEAD", "late")
	if err != nil {
		t.Fatal(err)
	}
	a.git("push", "-q", "origin", id+":"+protocol.RequestPrefix(hotfixBranch("production"))+"fix/late")
	eventually(t, "it is handed back", func() bool {
		l := a.lineOf()
		return l != nil && len(l.Requests) == 1 && l.Requests[0].State == "returned"
	})
	if a.hotfixTip() != "" {
		t.Error("it landed")
	}
}

func TestHotfixThatCannotBeAskedFor(t *testing.T) {
	a, _, _, _, _, _ := inAHurry(t)
	a.refuse("refs/trib/requests/*|refs/heads/trib/requests/*")
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err == nil || errors.Is(err, ErrWaiting) {
		t.Errorf("err = %v\n%s", err, a.out)
	}
}

func TestHotfixNeedsAWatcherThatLands(t *testing.T) {
	a, b, _, _, first := withDeploys(t)
	a.git("push", "-q", "origin", first+":refs/tags/env/production")
	a.hotfix("fix/one", "mended", "x")
	opts := HotfixOptions{Wait: WaitOptions{NoWait: true}}
	submit := func() error { return a.LandHotfix(t.Context(), "main", "production", opts) }
	if err := submit(); err == nil || !strings.Contains(err.Error(), "needs a report from trib watch -land") {
		t.Fatalf("missing worker: %v", err)
	}
	checksOnly := asJSON(t, Worker{Updated: time.Now(), OnlyChecks: true})
	if err := b.repo.publish(t.Context(), protocol.Workers+"main", checksOnly, true); err != nil {
		t.Fatal(err)
	}
	if err := submit(); err == nil || !strings.Contains(err.Error(), "needs a report from trib watch -land") {
		t.Fatalf("checks-only worker: %v", err)
	}
	quiet := asJSON(t, Worker{Updated: time.Now().Add(-quietAfter)})
	if err := b.repo.publish(t.Context(), protocol.Workers+"main", quiet, true); err != nil {
		t.Fatal(err)
	}
	if err := submit(); err != nil {
		t.Fatalf("quiet landing worker: %v", err)
	}
}

func TestGoingBackDropsAHotfix(t *testing.T) {
	a, _, _, production, first, _ := inAHurry(t)
	a.hotfix("fix/one", "mended", "x")
	if err := a.landHotfix(); err != nil {
		t.Fatalf("%v\n%s", err, a.out)
	}
	fix := a.hotfixTip()
	a.ship(production, first, fix)
	eventually(t, "production passes with it", func() bool { return a.shared("confidence/production") == fix })
	m := a.preview(first)
	if !m.Back || m.From != fix || m.To.SHA != first || !strings.Contains(strings.Join(m.Look, "\n"), "It takes away the hotfix "+short(fix)) {
		t.Errorf("hotfix rollback: %+v", m.Manifest)
	}
	a.ship(production, fix, first)
	eventually(t, "the hotfix branch is gone", func() bool { return a.hotfixTip() == "" })
	if r := a.releases(); len(r) != 2 || len(r[0].Changes) != 0 || !slices.Equal(shas(r[0].Removed), []string{fix}) || !slices.Equal(shas(m.Changes), shas(r[0].Removed)) {
		t.Errorf("releases: %+v, preview: %+v", r, m.Changes)
	}
	// The hotfix is nowhere any more, and what the release changed can still be seen.
	if diff, err := a.Diff(t.Context(), a.Here("main"), first, fix); err != nil || !strings.Contains(diff, "b/mended") {
		t.Errorf("diff: %q, %v", diff, err)
	}
}

func TestWhatCountsAsAHotfixOnMain(t *testing.T) {
	f := newFixture(t)
	base := f.git("rev-parse", "main")
	f.git("switch", "-q", "-c", "line")
	f.write("mended", "x")
	f.git("commit", "-q", "-m", "mend it")
	fix := f.git("rev-parse", "HEAD")
	want := func(in, how string) {
		t.Helper()
		if gotIn, got, err := f.repo.mended(fix, base, "main"); err != nil || got != how || gotIn != in {
			t.Errorf("%s in %s, %v; want %s in %s", got, gotIn, err, how, in)
		}
	}
	f.git("switch", "-q", "main")
	f.write("x", "")
	f.git("commit", "-q", "-m", "x")
	want("", "")
	f.git("merge", "-q", "--no-ff", "-m", "merge it", "line")
	merge := f.git("rev-parse", "main")
	want(merge, "merged")
	f.git("revert", "-m", "1", "--no-edit", merge)
	want("", "")
	f.write("y", "")
	f.git("commit", "-q", "-m", "mend it again\n\nTrib-Hotfix: "+short(fix)+"\n\nand more")
	again := f.git("rev-parse", "main")
	want(again, "matched")
	f.git("commit", "-q", "--allow-empty", "-m", "Set aside\n\nTrib-Quarantined: "+again)
	want("", "")
	f.git("commit", "-q", "--allow-empty", "-m", "Put back\n\nTrib-Put-Back: "+again)
	want(again, "matched")
}

func TestPromotingSaysThatAHotfixStartsOver(t *testing.T) {
	a, _, _, _, _, second := inAHurry(t)
	hold := a.log + ".hold"
	if err := os.WriteFile(hold, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(hold) })
	a.hotfix("fix/one", "mended", "x")
	if err := a.LandHotfix(context.Background(), "main", "production", HotfixOptions{Wait: WaitOptions{NoWait: true}}); err != nil {
		t.Fatal(err)
	}
	const warning = "A hotfix is being checked on top of what production runs now: mend mended (fix/one)."
	warned := func() bool { return strings.Contains(strings.Join(a.preview(second).Look, "\n"), warning) }
	eventually(t, "it warns while the hotfix is checked", warned)
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the hotfix lands", func() bool { return a.hotfixTip() != "" })
	eventually(t, "it no longer warns", func() bool { return !warned() })
}

func TestHotfixIsKnownFromTheStart(t *testing.T) {
	a, b, _, _, _, _ := inAHurry(t)
	if _, _, err := a.StartHotfix(context.Background(), "main", "production", "fix"); err != nil {
		t.Fatal(err)
	}
	stageOf := func(branch string) string {
		t.Helper()
		for _, w := range b.queued().Branches {
			if w.Name == branch {
				return w.Hotfix
			}
		}
		t.Fatalf("%s isn't shown", branch)
		return ""
	}
	a.start("Mend it")
	if got := stageOf("fix"); got != "production" {
		t.Errorf("announced, it is a hotfix for %q", got)
	}
	a.git("reset", "-q", "--hard", "HEAD~1")
	a.write("mended", "")
	if err := a.Commit(context.Background(), CommitOptions{Stage: "fast"}, []string{"-m", "mend it"}); err != nil {
		t.Fatal(err)
	}
	a.git("push", "-q", "-f", "origin", "HEAD")
	if got := stageOf("fix"); got != "production" {
		t.Errorf("committed, it is a hotfix for %q", got)
	}

	// What builds on a hotfix that has landed isn't one itself.
	a.git("push", "-q", "origin", "HEAD:refs/heads/"+hotfixBranch("production"))
	a.git("switch", "-q", "-c", "other")
	a.add("more")
	if got := stageOf("other"); got != "" {
		t.Errorf("work on top of it is a hotfix for %q", got)
	}
}

func TestBatchMends(t *testing.T) {
	f := newFixture(t)
	base := f.git("rev-parse", "HEAD")
	commit := func(parent, message string) string {
		t.Helper()
		return f.git("commit-tree", base+"^{tree}", "-p", parent, "-m", message)
	}
	one := commit(base, "one")
	two := commit(base, "two")
	before := gitRuns(f.repo.Dir)
	got, err := f.repo.batchMends(base, []Request{{SHA: one}, {SHA: two}})
	if err != nil || len(got) != 0 || gitRuns(f.repo.Dir)-before != 1 {
		t.Fatalf("ordinary batch: %v, %v, %d Git calls", got, err, gitRuns(f.repo.Dir)-before)
	}
	fix := commit(one, "repair\n\nTrib-Hotfix: abcdef1")
	next := commit(fix, "more\n\nTrib-Hotfix: abcdef2 abcdef1")
	other := commit(two, "another fix\n\nTrib-Hotfix: abcdef3\n\nMore details")
	merge := f.git("commit-tree", base+"^{tree}", "-p", next, "-p", other, "-m", "merge")
	before = gitRuns(f.repo.Dir)
	got, err = f.repo.batchMends(base, []Request{{SHA: fix}, {SHA: next}, {SHA: two}, {SHA: merge}})
	if calls := gitRuns(f.repo.Dir) - before; calls != 1 {
		t.Fatalf("mixed batch used %d Git calls, want one", calls)
	}
	if !slices.Equal(got[merge], []string{"abcdef1", "abcdef2", "abcdef3"}) {
		t.Fatalf("merge fixes: %v", got)
	}
	if err != nil || !slices.Equal(got[fix], []string{"abcdef1"}) ||
		!slices.Equal(got[next], []string{"abcdef1", "abcdef2"}) || len(got[two]) != 0 {
		t.Fatalf("mixed batch: %v, %v", got, err)
	}
	got, err = f.repo.batchMends(fix, []Request{{SHA: next}, {SHA: two, mends: []string{"known"}}})
	if err != nil || len(got) != 1 || !slices.Equal(got[next], []string{"abcdef1", "abcdef2"}) {
		t.Fatalf("one pending tip: %v, %v", got, err)
	}
}

func TestUndoneSearchesOnceUnlessFixWasRemoved(t *testing.T) {
	f := newFixture(t)
	fix := f.git("rev-parse", "HEAD")
	add := func(parent, message string) string {
		return f.git("commit-tree", fix+"^{tree}", "-p", parent, "-m", message)
	}
	check := func(ref string, want bool) {
		t.Helper()
		if got, err := f.repo.undone(fix, ref); err != nil || got != want {
			t.Fatalf("undone at %s = %t, %v, want %t", ref, got, err, want)
		}
	}
	later := add(fix, "ordinary change")
	before := gitRuns(f.repo.Dir)
	check(later, false)
	if calls := gitRuns(f.repo.Dir) - before; calls != 1 {
		t.Fatalf("ordinary history used %d Git calls", calls)
	}
	removed := add(later, quarantineTrailer+": "+fix)
	check(removed, true)
	restored := add(removed, backTrailer+": "+fix)
	check(restored, false)
	check(add(restored, revertTrailer+": "+fix), true)
	check(add(restored, "This reverts commit "+fix+"."), true)
	check(add(add(removed, revertTrailer+": "+fix), backTrailer+": "+fix), true)
}
