package engine

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/jonnii/trib/internal/engine/scheduler"
)

func TestWorkerJobCompatibility(t *testing.T) {
	const legacy = `{"id":"id","since":"reset","doubts":true,"calls":true,"job":{"Check":"unit","Command":"test","Commit":"abc","Files":["src"],"Keep":true,"Once":true,"Forget":true,"Env":[],"Kind":"fast","Rank":2,"Aside":true}}`
	var sent SentJob
	if err := json.Unmarshal([]byte(legacy), &sent); err != nil {
		t.Fatal(err)
	}
	j := sent.execution()
	want := Job{Check: "unit", Command: "test", Commit: "abc", Files: []string{"src"}, Keep: true, Once: true, Forget: true, Env: []string{}, Kind: "fast", Priority: scheduler.Priority{Rank: 2, Aside: true}, Since: "reset"}
	if !reflect.DeepEqual(j, want) {
		t.Fatalf("decoded job: %+v", j)
	}
	j.Behind = true
	j.Turn = func(bool) {}
	sent.Job = j.wire()
	if got, err := json.Marshal(sent); err != nil || string(got) != legacy {
		t.Fatalf("encoded job: %s, %v", got, err)
	}
	if (Job{}).wire().Env != nil {
		t.Fatal("lost inherited environment")
	}
}
