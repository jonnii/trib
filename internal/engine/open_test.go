package engine

import (
	"io"
	"testing"
	"time"
)

func TestBackgroundCheckState(t *testing.T) {
	parent := newTrib(Repo{}, nil, io.Discard)
	parent.live, parent.events, parent.page = &reporter{}, &recorder{}, &pageLink{}
	parent.stale = map[string]bool{"build": true}
	parent.clean = true
	parent.history.recordPass("build", pastPass{took: time.Second, on: ""})
	parent.history.recordFailure(plannedCheck{key: "test"}, "failed")
	parent.limits = limits{times: 7}

	task := parent.watchTask(nil)
	if task.events != parent.events || task.page != parent.page || task.environments != parent.environments || task.makers != parent.makers || task.live != nil || task.inputs == parent.inputs {
		t.Fatal("watch tasks share communication but own their reporter and cache")
	}
	probe := parent.independentChecks(nil)
	if probe.live != parent.live || probe.limits != parent.limits || probe.makers != parent.makers || len(probe.history.passed) != 0 || probe.inputs == parent.inputs {
		t.Fatal("investigations need fresh results under the same limits")
	}
	group := parent.parallelChecks(nil)
	if group.inputs != parent.inputs || !group.clean || group.history.passed["build"].took != time.Second || group.history.failed["test"].count != 1 {
		t.Fatal("parallel checks lost their starting history or input cache")
	}
	group.history.forgetPasses()
	group.history.recordFailure(plannedCheck{key: "test"}, "again")
	if parent.history.passed["build"].took != time.Second || parent.history.failed["test"].count != 1 || len(group.stale) != 0 {
		t.Fatal("concurrent checks shared mutable state")
	}
}
