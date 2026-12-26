package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cfg "github.com/jonnii/trib/internal/config"
)

// hooked makes main tell the test hook about every event, and returns what it was told.
func hooked(t *testing.T, a, b *fixture) (told func() []HookInput) {
	t.Helper()
	config := strings.ReplaceAll(talks, "LOG", a.log) + "hooks:\n"
	for _, event := range cfg.HookEvents {
		config += "  " + event + ": test\n"
	}
	a.write("trib.yaml", config)
	a.git("commit", "-q", "-am", "add hooks")
	a.git("push", "-q", "origin", "main")
	return func() (all []HookInput) {
		data, _ := os.ReadFile(filepath.Join(b.repo.Dir, ".git", "told"))
		for line := range strings.Lines(string(data)) {
			var in HookInput
			if err := json.Unmarshal([]byte(line), &in); err != nil {
				t.Fatalf("%v: %s", err, line)
			}
			all = append(all, in)
		}
		return all
	}
}

func events(told []HookInput) (names []string) {
	for _, in := range told {
		names = append(names, in.Event)
	}
	slices.Sort(names)
	return names
}

func TestHooksHearWhatHappensOnce(t *testing.T) {
	a, b := twoMachines(t)
	told := hooked(t, a, b)
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "main is verified", func() bool { return b.verified("fast") })
		a.pushAll("x", "broken", "y")
		culprit := a.git("rev-parse", "main~1")
		eventually(t, "the culprit is known", func() bool { return slices.Equal(events(told()), []string{"blamed", "broken"}) })
		for _, in := range told() {
			if in.Version != 1 || in.Branch != "origin/main" || in.Break.Kind != "broken" || !strings.Contains(in.Break.Output, "it is broken") || len(in.Break.Reproduce) == 0 {
				t.Errorf("told %+v", in)
			}
			if in.Event == "blamed" && in.Break.Culprit != culprit {
				t.Errorf("blamed %s, want %s", in.Break.Culprit, culprit)
			}
		}
		stop()
		// Another process doesn't repeat what was there before it.
		stop = b.watch()
		a.work("work", "broken", "again\n")
		a.git("switch", "-q", "main")
		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "mend it")
		a.git("push", "-q", "origin", "main")
		eventually(t, "it is mended", func() bool { return slices.Contains(events(told()), "mended") })
		a.git("switch", "-q", "-c", "worse", "origin/main")
		a.write("broken", "")
		a.git("commit", "-q", "-m", "break it")
		a.handOver()
		eventually(t, "the work is handed back", func() bool { return slices.Contains(events(told()), "handed-back") })
		stop()
		if got := events(told()); !slices.Equal(got, []string{"blamed", "broken", "handed-back", "mended"}) {
			t.Errorf("told of %v", got)
		}
	}, a, b)
}

// The first round of a new process is enough to mend main, before it looks for the first time
// at what is new.
func TestHooksHearWhatTheFirstRoundMends(t *testing.T) {
	a, b := twoMachines(t)
	told := hooked(t, a, b)
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		eventually(t, "main is verified", func() bool { return b.verified("fast") })
		a.pushAll("broken")
		eventually(t, "it is broken", func() bool { return slices.Contains(events(told()), "broken") })
		stop()
		before := len(told())
		a.git("rm", "-q", "broken")
		a.git("commit", "-q", "-m", "mend it")
		a.git("push", "-q", "origin", "main")
		stop = b.watch()
		eventually(t, "it is mended", func() bool { return slices.Contains(events(told()), "mended") })
		stop()
		if got := events(told()[before:]); !slices.Equal(got, []string{"mended"}) {
			t.Errorf("told of %v after the restart", got)
		}
	}, a, b)
}

func TestHooksHearWhatWasTakenOut(t *testing.T) {
	a, b := twoMachines(t)
	b.reverts = true
	told := hooked(t, a, b)
	onFakeClock(t, func(t *testing.T) {
		stop := b.watch()
		defer stop()
		eventually(t, "main is verified", func() bool { return b.verified("fast") })
		a.pushAll("broken")
		eventually(t, "it is taken out", func() bool { return slices.Contains(events(told()), "taken-out") })
	}, a, b)
}

func TestSlowAndMissingHooksDoNotHoldUpLanding(t *testing.T) {
	a, b := twoMachines(t)
	hooked(t, a, b)
	config, _ := os.ReadFile(filepath.Join(a.repo.Dir, "trib.yaml"))
	a.write("trib.yaml", strings.Replace(strings.Replace(string(config), "broken: test", "broken: absent", 1), "handed-back: test", "handed-back: stuck", 1))
	a.git("commit", "-q", "-am", "use other hooks")
	a.git("push", "-q", "origin", "main")
	stop := b.watch()
	eventually(t, "main is verified", func() bool { return b.verified("fast") })
	a.work("bad", "broken", "")
	a.handOver()
	stuck := filepath.Join(b.repo.Dir, ".git", "stuck")
	eventually(t, "the hook runs", func() bool { _, err := os.Stat(stuck); return err == nil })
	a.work("good", "good", "")
	if err := a.land(); err != nil {
		t.Fatal(err)
	}
	a.git("switch", "-q", "main")
	a.git("pull", "-q", "origin", "main")
	a.pushAll("broken")
	eventually(t, "the missing hook is mentioned", func() bool { return strings.Contains(b.said(), "trib-hook-absent isn't installed") })
	stop() // this has to end the hook
}

func TestAStepHearsWhatHappens(t *testing.T) {
	a, b := twoMachines(t)
	a.write("trib.yaml", strings.ReplaceAll(talks+`hooks: {broken: page-us, mended: test}
steps:
  page-us:
    run: echo "$TRIB_EVENT $TRIB_STAGE $TRIB_COMMIT $KEY" >>LOG.steps; printf %s "$TRIB_BREAK" >LOG.steps.break; test -e LOG.steps.ok || exit 75
    secrets: [KEY]
`, "LOG", a.log))
	a.commit("add a hook")
	a.git("push", "-q", "origin", "main")
	b.watch()
	eventually(t, "main is verified", func() bool { return b.verified("fast") })
	a.push("broken")
	bad := a.git("rev-parse", "main")
	line := "broken fast " + bad + " " + testSecrets["KEY"] + "\n"
	eventually(t, "it is asked again", func() bool { return strings.HasPrefix(a.stepped(), line+line) })
	a.leave("ok", "")
	var in HookInput
	data, err := os.ReadFile(a.log + ".steps.break")
	if err != nil || json.Unmarshal(data, &in) != nil || in.Event != "broken" || in.Break.Commit != bad {
		t.Errorf("%s, %v", data, err)
	}
	eventually(t, "it is done", func() bool { return strings.Contains(b.said(), "step  page-us      on "+short(bad)+": done") })
	if strings.Contains(b.said(), testSecrets["KEY"]) {
		t.Error("a secret shows")
	}
}
