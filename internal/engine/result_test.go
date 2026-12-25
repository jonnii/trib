package engine

import (
	"errors"
	"fmt"
	"testing"
)

func TestCheckFailureIsARejection(t *testing.T) {
	err := fmt.Errorf("verification: %w", &failure{})
	if !errors.Is(err, ErrChecksFailed) {
		t.Fatal("lost the specific check failure")
	}
	if got, ok := errors.AsType[RejectionError](err); !ok || got != ErrChecksFailed {
		t.Errorf("expected a rejected check, got %v", got)
	}
}
