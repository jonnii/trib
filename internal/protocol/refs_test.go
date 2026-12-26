package protocol

import (
	"slices"
	"testing"
)

func TestFetchRefspecs(t *testing.T) {
	want := []string{
		"+refs/tags/confidence/*:refs/tags/confidence/*",
		"+refs/tags/env/*:refs/tags/env/*",
		"+refs/trib/passes/*:refs/trib/passes/*",
		"+refs/trib/live/*:refs/trib/live/*",
		"+refs/trib/workers/*:refs/trib/workers/*",
		"+refs/trib/requests/*:refs/trib/requests/*",
		"+refs/trib/announcements/*:refs/trib/announcements/*",
		"+refs/trib/queue/*:refs/trib/queue/*",
		"+refs/trib/events/*:refs/trib/events/*",
		"+refs/trib/promote/*:refs/trib/promote/*",
		"+refs/trib/hotfixes/*:refs/trib/hotfixes/*",
		"+refs/trib/tests/*:refs/trib/tests/*",
		"+refs/trib/given/*:refs/trib/given/*",
		"+refs/heads/*:refs/trib/branches/*",
	}
	if got := FetchRefspecs(); !slices.Equal(got, want) {
		t.Fatalf("fetch refspecs: %q", got)
	}
}

func TestRequestNames(t *testing.T) {
	const target = "release/next"
	if got := RequestPrefix(target); got != "refs/trib/requests/release%2Fnext/" {
		t.Fatal(got)
	}
	marker := RequestBranchPrefix(target) + "fix/one"
	if marker != "trib/requests/release%2Fnext/fix/one" {
		t.Fatal(marker)
	}
	if got := RequestedBranch(marker); got != "fix/one" {
		t.Fatal(got)
	}
	for _, branch := range []string{"fix/one", "trib/requests/main", "trib/hotfix/staging"} {
		if got := RequestedBranch(branch); got != branch {
			t.Errorf("%s became %s", branch, got)
		}
	}
}
