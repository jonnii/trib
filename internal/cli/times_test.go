package cli

import (
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func TestTimes(t *testing.T) {
	at := time.Date(2026, 12, 24, 9, 30, 0, 0, time.Local)
	end := at.Add(time.Minute)
	s := &engine.Snapshot{Stages: []engine.StageSnapshot{
		{Name: "fast", Checks: []engine.CheckStatus{{Name: "test"}, {Name: "build"}},
			Timings: []engine.Timing{{Commit: "123456789", Time: at, By: "run", Checks: []engine.CheckTime{{Name: "test", Seconds: 1.25, State: engine.CheckStateFailed}}}},
			Flaky:   []engine.Flake{{Check: "good", Time: at, By: "commit", Commit: "abc"}, {Check: "bad", Time: at, By: "land", Branch: "topic"}, {Check: "bad", Time: at}},
			Outages: []engine.Outage{{Commit: "abc", Began: at, Ended: &end, Fixed: "def", Checks: []string{"test"}}}},
		{Name: "slow"},
	}, Queue: &engine.Queue{Landed: []engine.Landing{{Commit: "def", Time: end, Waited: 2, Together: 1, Branch: "topic"}}}}
	var out strings.Builder
	if err := writeTimes(&out, s); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(out.String()), " ")
	const want = "fast commit finished by test build 12345678 2026-12-24 09:30 run 1.25s failed - " +
		"slow no checks have been timed yet fast, checks that failed and then passed on the same files " +
		"check times last where bad 2 2026-12-24 09:30 while landing topic good 1 2026-12-24 09:30 before abc was committed " +
		"fast was broken commit noticed lasted checks end why abc 2026-12-24 09:30 1m0s test fixed by def - " +
		"landing commit landed waited together branch def 2026-12-24 09:31 2s 1 topic"
	if got != want || strings.Count(out.String(), "\n") != 15 {
		t.Fatalf("%q", out.String())
	}
}

func TestTimesWriteError(t *testing.T) {
	r, w := io.Pipe()
	r.Close()
	defer w.Close()
	if err := writeTimes(w, &engine.Snapshot{Stages: []engine.StageSnapshot{{Name: "fast"}}}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}
