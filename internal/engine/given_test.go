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

func TestTwoStagesDontMakeAPackageAtOnce(t *testing.T) {
	s := &runningStep{name: "package", key: "k"}
	r := runningSteps{by: map[string]*runningStep{"staging": s}}
	if got := r.making("package", "production"); got != "staging" {
		t.Errorf("%q makes it", got)
	}
	s.end(nil, nil)
	if got := r.making("package", "production"); got != "staging" {
		t.Error("nobody has kept the answer yet")
	}
	s.taken = true
	if got := r.making("package", "production"); got != "" {
		t.Errorf("%q still makes it", got)
	}
}
