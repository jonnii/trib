package engine

import (
	"reflect"
	"testing"
)

func TestCheckHistoryRetry(t *testing.T) {
	var h checkHistory
	check := plannedCheck{key: "test"}
	h.recordFailure(check, "first")
	h.recordFailure(check, "second")
	h.recordFailure(plannedCheck{key: "external", outside: true}, "environment")
	h.recordPass(check.key, pastPass{took: 0, on: ""})
	if _, ok := h.passed[check.key]; !ok {
		t.Fatal("lost zero-duration pass")
	}
	h.forgetPasses()
	if len(h.passed) != 0 || len(h.failed) != 1 || !reflect.DeepEqual(h.failed[check.key], failures{count: 2, output: "second"}) {
		t.Fatalf("retry history: %+v", h)
	}
}
