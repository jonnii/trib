package engine

import "testing"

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
