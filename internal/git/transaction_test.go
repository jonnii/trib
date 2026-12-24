package git

import (
	"os/exec"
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
	if got := tx.pushArgs("origin"); !slices.Equal(got, want) {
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
	if got := tx.pushArgs("origin"); !slices.Equal(got, want) {
		t.Errorf("push args = %q", got)
	}
}

func TestPushRequiresExplicitUpdates(t *testing.T) {
	r := Repository{Exec: func(*exec.Cmd) error { t.Fatal("ran git without a refspec"); return nil }}
	if err := r.Push(t.Context(), "origin", nil); err == nil {
		t.Fatal("accepted empty transaction")
	}
}

func TestPushSingleLease(t *testing.T) {
	for _, tc := range []struct {
		ref      Ref
		old, new string
	}{
		{Tag("env/prod"), "annotated-tag", "next"},
		{"refs/trib/requests/main/topic", "", "marker"},
		{"refs/trib/requests/main/topic", "marker", ""},
	} {
		tx := Transaction{{Ref: tc.ref, Old: tc.old, New: tc.new}}
		want := []string{"push", "--quiet", "--no-verify", "--force-with-lease=" + tc.ref.String() + ":" + tc.old, "origin", tc.new + ":" + tc.ref.String()}
		if got := tx.pushArgs("origin"); !slices.Equal(got, want) {
			t.Errorf("args=%q want=%q", got, want)
		}
	}
}
