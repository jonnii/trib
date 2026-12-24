package git

import (
	"slices"
	"testing"
)

func TestTransaction(t *testing.T) {
	tx := Transaction{
		{Ref: "refs/tags/confidence/fast", Old: "old", New: "next"},
		{Ref: "refs/trib/passes/fast", New: "history"},
	}
	want := []string{"push", "--quiet", "--no-verify", "--atomic",
		"--force-with-lease=refs/tags/confidence/fast:old",
		"--force-with-lease=refs/trib/passes/fast:",
		"origin", "next:refs/tags/confidence/fast", "history:refs/trib/passes/fast"}
	if got := tx.PushArgs("origin"); !slices.Equal(got, want) {
		t.Errorf("push args = %q", got)
	}
	const input = "update refs/tags/confidence/fast next old\ncreate refs/trib/passes/fast history\n"
	if got := tx.UpdateRefInput(); got != input {
		t.Errorf("update-ref input = %q", got)
	}
}

func TestLandingPushModes(t *testing.T) {
	tx := Transaction{
		{Mode: FastForward, Ref: "refs/heads/main", New: "merge"},
		{Ref: "refs/trib/requests/main/topic", Old: "marker"},
		{Ref: "refs/trib/events/main", Old: "last", New: "next"},
		{Mode: Force, Ref: "refs/trib/queue/main", New: "report"},
	}
	want := []string{"push", "--quiet", "--no-verify", "--atomic",
		"--force-with-lease=refs/trib/requests/main/topic:marker",
		"--force-with-lease=refs/trib/events/main:last", "origin",
		"merge:refs/heads/main", ":refs/trib/requests/main/topic",
		"next:refs/trib/events/main", "+report:refs/trib/queue/main"}
	if got := tx.PushArgs("origin"); !slices.Equal(got, want) {
		t.Errorf("push args = %q", got)
	}
}
