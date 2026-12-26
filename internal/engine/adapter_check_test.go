package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// goodAdapter answers a question with what is in place of ANSWER, and refuses others.
const goodAdapter = `#!/bin/sh
in=$(cat)
case $in in
*'"version":1,'* | *'"version":1}'*) ;;
*) echo "wrong version" >&2; exit 1 ;;
esac
case $in in
*'"ask":"QUESTION"'*) echo 'ANSWER' ;;
*'"ask":"news"'*) echo 'NEWS' ;;
*) echo "wrong question" >&2; exit 1 ;;
esac
`

func adapterThat(question, answer, news string) string {
	return strings.NewReplacer("QUESTION", question, "ANSWER", answer, "NEWS", news).Replace(goodAdapter)
}

// testBin is where the adapters of tests are.
func testBin(t *testing.T) string {
	t.Helper()
	program, err := exec.LookPath("trib-stacks-test")
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(program)
}

// install adds a program there. A process of its own writes it, because a file that this
// one has open can't run, and what other tests start at that moment would inherit it.
func install(t *testing.T, name, script string) {
	t.Helper()
	file := filepath.Join(testBin(t), name)
	cmd := exec.Command("sh", "-c", `cat > "$0" && chmod +x "$0"`, file)
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	t.Cleanup(func() { os.Remove(file) })
}

func TestCheckAdapter(t *testing.T) {
	const refused = `{"refused": true}`
	forge := adapterThat("pulls", `{"pulls": []}`, refused)
	a, _ := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	for name, c := range map[string]struct {
		seam, script string
		wrong        string // part of what is wrong, if anything is
	}{
		"good forge":             {"forge", forge, ""},
		"good stacks":            {"stacks", adapterThat("stacks", `{"branches": []}`, ""), ""},
		"good deploy":            {"deploy", adapterThat("running", `{"services": []}`, ""), ""},
		"good merge":             {"merge", adapterThat("merge", `{"files": []}`, ""), ""},
		"answers with an error":  {"forge", adapterThat("pulls", `{"error": "the token expired"}`, refused), `it has no "pulls"`},
		"answers anything":       {"forge", "#!/bin/sh\ncat >/dev/null; echo '{\"pulls\": []}'\n", "a question it can't know"},
		"ignores the version":    {"forge", strings.Replace(forge, "exit 1", ":", 1), "version from the future"},
		"believes anyone":        {"forge", adapterThat("pulls", `{"pulls": []}`, `{"news": [{"kind": "pushed", "branch": "work"}]}`), "nobody signed"},
		"minds new fields":       {"forge", strings.Replace(forge, "case $in in", "case $in in *new-in-trib*) exit 1;; esac; case $in in", 1), "a field it doesn't know"},
		"hides missing settings": {"forge", strings.Replace(forge, "in=$(cat)", `in=$(cat); test -n "$TRIB_ADAPTER_SECRET" || { echo '{}'; exit; }`, 1), "without its settings"},
	} {
		t.Run(name, func(t *testing.T) {
			a.out.Reset()
			own := "check-" + strings.ReplaceAll(name, " ", "-")
			install(t, "trib-"+c.seam+"-"+own, c.script)
			err := a.CheckAdapter(context.Background(), c.seam, own, "main", map[bool]string{true: "production"}[c.seam == "deploy"])
			said := a.out.String()
			if c.wrong == "" && (err != nil || strings.Contains(said, "wrong ")) {
				t.Errorf("%v\n%s", err, said)
			}
			if c.wrong != "" && (!errors.Is(err, ErrAdapter) || !strings.Contains(said, c.wrong)) {
				t.Errorf("%v, want %q\n%s", err, c.wrong, said)
			}
		})
	}
}

// Asking for a worker count could actually start or stop workers.
func TestCheckAdapterLeavesWorkersAlone(t *testing.T) {
	a := newFixture(t)
	install(t, "trib-workers-check-safe", `#!/bin/sh
cat >> requests
exit 1
`)
	if err := a.CheckAdapter(t.Context(), "workers", "check-safe", "main", ""); err != nil {
		t.Fatal(err)
	}
	asked, err := os.ReadFile(filepath.Join(a.repo.Dir, "requests"))
	if err != nil || strings.Contains(string(asked), `"workers"`) || !strings.Contains(a.out.String(), "not tried") {
		t.Fatalf("asked %s, %v\n%s", asked, err, a.out)
	}
}

// An adapter may fail, such as without its settings. That isn't wrong, and it proves nothing.
func TestCheckAnAdapterThatFails(t *testing.T) {
	a, _ := twoMachines(t)
	install(t, "trib-stacks-check-fails", "#!/bin/sh\ncat >/dev/null; echo 'no token' >&2; exit 1\n")
	err := a.CheckAdapter(context.Background(), "stacks", "check-fails", "main", "")
	if err == nil || errors.Is(err, ErrAdapter) || !strings.Contains(err.Error(), "no token") {
		t.Errorf("%v\n%s", err, a.out)
	}
}

// buildAdapter installs one of the adapters in this repository under another name.
func buildAdapter(t *testing.T, adapter, name string) {
	t.Helper()
	if out, err := exec.Command("go", "build", "-buildvcs=false", "-o", filepath.Join(testBin(t), name), "../../adapters/"+adapter).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// The adapters that need nothing but git are checked as they are.
func TestCheckStackitAdapter(t *testing.T) {
	a, _ := twoMachines(t)
	a.onTop("work", "origin/main", "one")
	buildAdapter(t, "trib-stacks-stackit", "trib-stacks-check-stackit")
	if err := a.CheckAdapter(context.Background(), "stacks", "check-stackit", "main", ""); err != nil {
		t.Errorf("%v\n%s", err, a.out)
	}
}

func TestCheckAnAdapterThatIsNotThere(t *testing.T) {
	a, _ := twoMachines(t)
	if err := a.CheckAdapter(context.Background(), "forge", "absent", "main", ""); err == nil || !strings.Contains(err.Error(), "trib-forge-absent isn't installed") {
		t.Error(err)
	}
	if err := a.CheckAdapter(context.Background(), "builds", "x", "main", ""); err == nil || !strings.Contains(err.Error(), "stacks, forge") {
		t.Error(err)
	}
}

// Without the list, trib would take a token that expired for no pull requests at all.
func TestAnswersThatLeaveSomethingOutHoldWork(t *testing.T) {
	for _, answer := range []string{`{"error": "the token expired"}`,
		`{"pulls": [{"branch": "work", "into": "main", "number": 1, "reviews": [{"by": "ann", "says": "changes_requested", "time": "2026-12-24T14:00:00Z"}]}]}`} {
		t.Run(answer, func(t *testing.T) {
			a, b := withForge(t, "")
			a.onTop("work", "origin/main", "one")
			a.handOver()
			b.answers("pulls", answer)
			b.mustTick()
			a.wantLanded("")
			a.wantState("held", "gave an answer that isn't right")
		})
	}
}
