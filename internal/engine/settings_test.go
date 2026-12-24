package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// addSetting commits something to trib.yaml that this version doesn't know.
func (f *fixture) addSetting(more string) {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.repo.Dir, "trib.yaml"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.write("trib.yaml", string(data)+more)
	f.git("commit", "-q", "-m", "set someday")
}

func TestAnOlderWatcherGoesWithoutAnOptionalSetting(t *testing.T) {
	a, b := twoMachines(t)
	before := a.git("show", "main:trib.yaml")
	stop := b.watch()
	a.work("work", "x", "")
	a.addSetting("\noptional: [someday]\nsomeday: [x]\n")
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, b.said())
	}
	skipped := func() string {
		s, err := a.Snapshot(context.Background(), "main")
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(s.Skipped, " ")
	}
	eventually(t, "it says what it goes without", func() bool { return skipped() == "someday" })
	if err := a.writeStatus(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if want := "trib watch doesn't know someday in trib.yaml and goes on without it; it needs a newer trib there\n"; !strings.Contains(a.said(), want) {
		t.Errorf("status doesn't say so:\n%s", a.said())
	}

	// Work still lands, and it is over once there is nothing to skip.
	a.work("more", "y", "")
	a.write("trib.yaml", before+"\n")
	a.git("commit", "-q", "-am", "without it")
	if err := a.land(); err != nil {
		t.Fatalf("%v\n%s", err, b.said())
	}
	eventually(t, "nothing is skipped", func() bool { return skipped() == "" })
	stop()
	if n := strings.Count(b.said(), "this version of trib doesn't know someday"); n != 1 {
		t.Errorf("said it %d times:\n%s", n, b.said())
	}
	if _, _, err := a.sync(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	events, err := a.Events("main")
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range events {
		if e.Kind == SettingsSkipped || e.Kind == SettingsKnown {
			kinds = append(kinds, e.String())
		}
	}
	if len(kinds) != 2 || !strings.HasPrefix(kinds[0], "settings skipped: trib watch doesn't know someday") || kinds[1] != "no settings are skipped any more: someday" {
		t.Errorf("events = %q", kinds)
	}
}

func TestAnOlderWatcherHandsBackASettingThatIsNotOptional(t *testing.T) {
	a, b := twoMachines(t)
	a.work("work", "x", "")
	a.addSetting("\nsomeday: [x]\n")
	a.handOver()
	b.mustTick()
	a.wantState("returned", `doesn't know the setting "someday"`)
	a.work("other", "y", "")
	a.handOver()
	b.mustTick()
	a.wantLanded("other")
}
