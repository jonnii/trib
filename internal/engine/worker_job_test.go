package engine

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

func TestWorkerJobCompatibility(t *testing.T) {
	const legacy = `{"id":"id","since":"reset","doubts":true,"calls":true,"job":{"Check":"unit","Command":"test","Commit":"abc","Files":["src"],"Keep":true,"Once":true,"Forget":true,"Env":%s,"Kind":"fast","Rank":2,"Aside":true%s}}`
	for _, tc := range []struct {
		name      string
		envJSON   string
		inherits  bool
		limitJSON string
		limit     time.Duration
	}{
		{name: "empty environment", envJSON: "[]"},
		{name: "inherited environment with limit", envJSON: "null", inherits: true, limitJSON: `,"Limit":1500000000`, limit: 1500 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire := fmt.Sprintf(legacy, tc.envJSON, tc.limitJSON)
			var sent SentJob
			if err := json.Unmarshal([]byte(wire), &sent); err != nil {
				t.Fatal(err)
			}

			j := sent.execution()
			if j.Check != CheckName("unit") || j.Kind != StageName("fast") ||
				j.Priority != (scheduler.Priority{Rank: 2, Aside: true}) || j.Limit != tc.limit || j.Since != "reset" {
				t.Fatalf("decoded job: %+v", j)
			}
			if (j.Env == nil) != tc.inherits || len(j.Env) != 0 {
				t.Fatalf("decoded environment: %#v", j.Env)
			}

			j.Urgent, j.Behind, j.Beside, j.Speculative, j.Quick = true, true, true, true, true
			j.TypicalSeconds = 12
			j.Turn = func(bool) {}
			j.Hurry = make(chan struct{})
			j.Doubt = func([]byte, time.Duration) {}
			j.Tape = new(Tape)
			j.Since, j.scratch, j.slot = "local reset", "scratch", "slot"

			sent.Job = j.wire()
			got, err := json.Marshal(sent)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != wire {
				t.Fatalf("encoded job:\n got %s\nwant %s", got, wire)
			}
		})
	}
}
