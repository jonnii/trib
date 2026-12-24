package engine

import (
	"encoding/json"
	"testing"
)

func TestStateVocabulary(t *testing.T) {
	for _, tc := range []struct {
		states any
		want   string
	}{
		{StageStates(), `["passed","waiting","checking","failed","stuck","quiet"]`},
		{QueueStates(), `["waiting","held","checking","returned"]`},
		{[]WorkerState{WorkerStateOnline, WorkerStateChecking, WorkerStateQuiet}, `["online","checking","quiet"]`},
		{[]CheckState{CheckStateWaiting, CheckStateRunning, CheckStatePassed, CheckStateFailed}, `["waiting","running","passed","failed"]`},
	} {
		if got, err := json.Marshal(tc.states); err != nil || string(got) != tc.want {
			t.Errorf("%T: got %s, %v; want %s", tc.states, got, err, tc.want)
		}
	}
}
