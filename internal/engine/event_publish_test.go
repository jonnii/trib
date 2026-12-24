package engine

import (
	"errors"
	"testing"
)

func TestPublicationResult(t *testing.T) {
	failed := errors.New("push failed")
	for _, tc := range []struct {
		name, tip, remote string
		try               int
		retry             bool
		want              error
	}{
		{"unchanged", "new", "old", 0, false, failed},
		{"reports only", "old", "old", 0, false, failed},
		{"lost reply", "new", "new", 0, false, nil},
		{"other writer", "new", "other", 0, true, nil},
		{"exhausted retries", "new", "other", maxEventRetries, false, failed},
		{"lost final reply", "new", "new", maxEventRetries, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			retry, err := publicationResult("old", tc.tip, tc.remote, tc.try, failed)
			if retry != tc.retry || !errors.Is(err, tc.want) {
				t.Fatalf("retry=%t err=%v, want %t %v", retry, err, tc.retry, tc.want)
			}
		})
	}
}
