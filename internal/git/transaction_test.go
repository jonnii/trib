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
