package engine

import "testing"

func TestHotfixDeploymentDirection(t *testing.T) {
	fixes := []string{"latest", "first"}
	for _, tc := range []struct {
		previous, running string
		keep              bool
	}{
		{"", "base", true},
		{"", "first", true},
		{"base", "latest", true},
		{"first", "latest", true},
		{"latest", "first", false},
		{"first", "base", false},
		{"latest", "release", false},
		{"base", "unrelated", false},
	} {
		if got := advancesHotfix(fixes, "base", tc.previous, tc.running); got != tc.keep {
			t.Errorf("%q -> %q: keep = %t", tc.previous, tc.running, got)
		}
	}
}
