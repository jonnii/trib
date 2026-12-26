package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/protocol"
)

// making is rolling for a package that depends only on what is in src. Making it twice gives
// another one each time.
func making(t *testing.T) (a, b *fixture, production *host, first string) {
	a, b, production, first = rolling(t, "[release, after]", `
  package:
    run: echo "package $TRIB_STAGE$TRIB_FROM$TRIB_PROMOTION" >>LOG; echo "id=$(wc -l <LOG | tr -d ' ')" >>"$TRIB_GIVES"
    files: [src]
    gives: [id]
  release: {run: 'echo "release $package_id" >>LOG; echo "url=https://x/$package_id" >>"$TRIB_GIVES"; test ! -e broken', needs: [package], gives: [url]}
  after: {run: 'echo "after $package_id $release_url" >>LOG'}
`)
	b.watch()
	a.passed(first)
	return a, b, production, first
}

func TestAPackageIsMadeOnce(t *testing.T) {
	a, _, _, first := making(t)
	want := ""
	releases := func(id string) {
		t.Helper()
		before := a.promoted().ID
		a.asks(first, first)
		eventually(t, "it is done", func() bool { p := a.promoted(); return p.ID != before && p.State == PromotionStateDone })
		want += "release " + id + "\nafter " + id + " https://x/" + id + "\n"
		if got := a.stepped(); got != want {
			t.Fatalf("the steps did:\n%s\nand not:\n%s", got, want)
		}
	}
	want = "package \n"
	releases("1")
	releases("1")
	p := a.promoted()
	if p.URL != "https://x/1" || strings.Join(p.Rollout.Gave(), ", ") != "package id 1" {
		t.Errorf("%+v", p)
	}
	for in, same := range map[string]bool{"doc": true, "src": false} {
		config, err := a.repo.config(first)
		if err != nil {
			t.Fatal(err)
		}
		a.write(filepath.Join(in, "other"), "x")
		a.commit("change " + in)
		was, err := a.stepKey(config, "package", first, nil)
		if err != nil {
			t.Fatal(err)
		}
		now, err := a.stepKey(config, "package", a.git("rev-parse", "HEAD"), nil)
		if err != nil || (was == now) != same {
			t.Errorf("a change to %s: %v, %v", in, was == now, err)
		}
		a.git("reset", "-q", "--hard", first)
	}
}

func TestWhatAStepGives(t *testing.T) {
	file := filepath.Join(t.TempDir(), "gives")
	job := Job{Step: true, Gives: []string{"version", "digest"}, Secrets: []string{"KEY"}}
	for left, want := range map[string]string{
		"version=1.4\nother=x\ndigest=a=b\n":              "",
		"version=1.4\n":                                   "left no digest",
		"version=1.4\ndigest=\n":                          "left no digest",
		"version=1.4\ndigest=" + testSecrets["KEY"] + "x": "gives a secret as digest",
		"version=" + strings.Repeat("x", mostGiven):       "more than 16 KB",
	} {
		if err := os.WriteFile(file, []byte(left), 0o644); err != nil {
			t.Fatal(err)
		}
		given, err := readGiven(file, job)
		if want == "" && (err != nil || given["version"] != "1.4" || given["digest"] != "a=b" || len(given) != 2) {
			t.Errorf("%q: %v, %v", left, given, err)
		}
		if want != "" && (err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), testSecrets["KEY"])) {
			t.Errorf("%.40q: %v", left, err)
		}
	}
	os.Remove(file)
	if err := os.Symlink("/etc/passwd", file); err != nil {
		t.Fatal(err)
	}
	if _, err := readGiven(file, job); err == nil {
		t.Error("read what a step linked to")
	}
	os.Remove(file)
	if _, err := readGiven(file, job); err == nil || !strings.Contains(err.Error(), "left no version") {
		t.Errorf("without a file: %v", err)
	}
}

// The answer is kept before the promotion says so, and trib watch can be replaced in between.
func TestAPackageThatWasJustMade(t *testing.T) {
	a, b, _, first := rolling(t, "release", `
  package: {run: 'echo again >>LOG; echo id=2 >>"$TRIB_GIVES"', gives: [id]}
  release: {run: 'echo "release $package_id" >>LOG', needs: [package]}
`)
	config, err := a.repo.config(first)
	if err != nil {
		t.Fatal(err)
	}
	key, err := a.stepKey(config, "package", first, givenTo(config, "package", nil))
	if err != nil {
		t.Fatal(err)
	}
	asked := Ask{Commit: first, From: first, Time: time.Now()}
	id, err := a.ask(t.Context(), "production", asked)
	if err != nil {
		t.Fatal(err)
	}
	for ref, report := range map[string]any{
		protocol.Given + "package": stepAnswers{Past: []stepAnswer{{Key: key, Given: map[string]string{"id": "1"}, Commit: first}}},
		protocol.Done + "production": PromotionReport{Past: []Promotion{{Ask: asked, ID: id, State: PromotionStateDeploying,
			Rollout: &Rollout{Parts: []string{"package", "release"}, Running: "package"}}}},
	} {
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.repo.publish(t.Context(), ref, string(data), true); err != nil {
			t.Fatal(err)
		}
	}
	b.watch()
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })
	if got := a.stepped(); got != "release 1\n" {
		t.Errorf("the steps did:\n%s", got)
	}
}

func TestTwoDontMakeAPackageAtOnce(t *testing.T) {
	m := newMakers()
	done, _ := m.begin("package", "staging")
	if _, other := m.begin("package", "production"); other == nil || other.who != "staging" {
		t.Errorf("%+v makes it", other)
	}
	if _, other := m.begin("another", "production"); other != nil {
		t.Errorf("%s makes another one", other.who)
	}
	done()
	if _, other := m.begin("package", "production"); other != nil {
		t.Errorf("%s still makes it", other.who)
	}
}

func TestAStepThatWentWrongWaits(t *testing.T) {
	m := newMakers()
	if err := m.lately("key"); err != nil {
		t.Error(err)
	}
	for _, wait := range []time.Duration{recheckAfter, 2 * recheckAfter, 4 * recheckAfter, 8 * recheckAfter, maxRecheck, maxRecheck} {
		m.fail("key", &stepFailed{"no room"})
		if got := m.failed["key"]; got.wait != wait || m.lately("key") == nil {
			t.Errorf("waits %s and not %s", got.wait, wait)
		}
	}
	m.failed["key"].again = time.Now()
	if err := m.lately("key"); err != nil {
		t.Error(err)
	}
}

// checking is a project whose second stage tests the package that production then gets.
func checking(t *testing.T) (a, b *fixture, first string) {
	t.Helper()
	a, b = twoMachines(t)
	host := newHost(t)
	a.write("src/file", "1")
	a.write("trib.yaml", strings.ReplaceAll(`checks:
  good: test ! -e broken
  installs: {run: 'echo "check $package_id$KEY" >>LOG; echo it broke; test "$package_id" != bad-3', files: [test], needs: [package]}
  up: "true"
steps:
  package:
    run: echo package >>LOG; test ! -e LOG.full || { echo no room; exit 1; }; echo "id=bad-$(cat src/file)" >>"$TRIB_GIVES"
    files: [src]
    gives: [id]
    secrets: [KEY]
  release: {run: 'echo "release $package_id" >>LOG', needs: [package]}
stages:
  - {name: fast, checks: [good]}
  - {name: package, checks: [installs]}
  - {name: production, environment: HOST/version, deploy: release, checks: [up]}
`, "LOG", a.log+".steps"))
	a.write("trib.yaml", strings.Replace(a.git("show", ":trib.yaml"), "HOST", host.url, 1))
	a.write("test/file", "")
	a.commit("test the package")
	a.git("push", "-q", "origin", "main")
	first = a.git("rev-parse", "main")
	host.running.Store(first)
	return a, b, first
}

func TestACheckOfAPackage(t *testing.T) {
	a, b, first := checking(t)
	_, address := pooled(t, b)
	worker(t, a, address, "other=2", 2)
	b.watch()
	passed := func(commit string) {
		t.Helper()
		eventually(t, "the package passes", func() bool { return a.shared("confidence/package") == commit })
	}
	did := func(want string) {
		t.Helper()
		if got := a.stepped(); got != want {
			t.Fatalf("the steps did:\n%s\nand not:\n%s\n%s", got, want, b.said())
		}
	}
	passed(first)
	want := "package\ncheck bad-1\n"
	did(want)

	// Neither the package nor its test see this.
	passed(a.pushed("words"))
	did(want)

	a.passed(first)
	a.asks(first, first)
	eventually(t, "it is done", func() bool { return a.promoted().State == PromotionStateDone })
	want += "release bad-1\n"
	did(want)

	a.write("src/file", "2")
	a.commit("another package")
	a.git("push", "-q", "origin", "main")
	passed(a.git("rev-parse", "main"))
	want += "package\ncheck bad-2\n"
	did(want)

	a.write("src/file", "3")
	a.commit("a bad package")
	a.git("push", "-q", "origin", "main")
	eventually(t, "it fails", func() bool { return a.stage("package").State == "failed" })
	e, err := a.Explain(t.Context(), "main", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.Breaks) == 0 || !strings.Contains(strings.Join(e.Breaks[0].Reproduce, "\n"), "export package_id=bad-3\n") {
		t.Errorf("%+v", e.Breaks)
	}
	if got := strings.Count(a.stepped(), "package\n"); got != 3 {
		t.Errorf("made %d packages of 3", got)
	}
}

// A package that can't be made says nothing about the commit, and nobody else asks for another try.
func TestACheckWithoutItsPackage(t *testing.T) {
	a, b, first := checking(t)
	a.leave("full", "")
	if err := b.Run(t.Context(), "main", "fast"); err != nil {
		t.Fatal(err)
	}
	if err := b.Run(t.Context(), "main", "package"); err == nil || !strings.Contains(err.Error(), "installs: it needs package: only trib watch runs that") {
		t.Errorf("somebody at a terminal: %v", err)
	}
	b.watch()
	eventually(t, "it says why", func() bool {
		return strings.Contains(a.stage("package").Error, "installs: it needs package: it failed: no room")
	})
	time.Sleep(200 * time.Millisecond)
	if got := a.stepped(); got != "package\n" {
		t.Errorf("the steps did:\n%s", got)
	}
	if a.shared("confidence/package") == first || a.stage("package").State == "failed" {
		t.Errorf("%+v", a.stage("package"))
	}
}
