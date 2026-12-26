package engine

import (
	"reflect"
	"testing"
)

func TestHotfixEventShowsReasonOnce(t *testing.T) {
	event := Event{
		Kind: HotfixLanded, Stage: "production", Commit: "123456789", Title: "restore service",
		Checks: []string{"slow", "slower"}, Why: "users\nare waiting",
	}
	want := "production: hotfix 12345678 can go there: restore service, without slow, slower: users are waiting"
	if got := event.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestUnknownEventDoesNotCountAsAResult(t *testing.T) {
	e := Event{Kind: "future", Check: "test", Seconds: 5}
	if _, ok := e.CheckStatus(); ok || e.Kind.ranCheck() || failedRun("future") {
		t.Fatal("unrecognized result was counted")
	}
}

func TestCheckEvents(t *testing.T) {
	for _, c := range []struct {
		was, now CheckStatus
		want     Event
	}{
		{CheckStatus{}, CheckStatus{State: "passed", Evidence: "abc"}, Event{Kind: CheckSkipped, Evidence: "abc"}},
		{CheckStatus{State: "waiting"}, CheckStatus{State: "passed", Reused: true}, Event{Kind: CheckSkipped}},
		{CheckStatus{State: "running"}, CheckStatus{State: "failed", Seconds: 2}, Event{Kind: CheckFailed, Seconds: 2}},
		{CheckStatus{State: "running"}, CheckStatus{State: "passed", Seconds: 3}, Event{Kind: CheckPassed, Seconds: 3}},
		// It is tried again, so the time is about the try before.
		{CheckStatus{State: "failed", Seconds: 3}, CheckStatus{State: "running", Seconds: 3}, Event{Kind: CheckStarted}},
	} {
		got, _ := checkEvent(c.was, c.now)
		status, ok := got.CheckStatus()
		if !ok || status.State != c.now.State || status.Evidence != c.now.Evidence || status.Reused != c.now.Reused || status.Seconds != c.want.Seconds {
			t.Errorf("read back %+v from %+v", status, got)
		}
		if got.Kind.ranCheck() != (c.want.Seconds > 0) {
			t.Errorf("wrong worker accounting for %s", got.Kind)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v is %+v, want %+v", c.now, got, c.want)
		}
	}
	if got := (Event{Kind: CheckSkipped, Stage: "fast", Check: "vet"}).String(); got != "fast: vet skipped, it passed on the same files before" {
		t.Error(got)
	}
}
