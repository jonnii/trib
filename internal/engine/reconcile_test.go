package engine

import (
	"strings"
	"testing"
)

func TestReconcileTask(t *testing.T) {
	a, b := twoMachines(t)
	a.work("other", "unrelated", "")
	a.handOver()
	a.work("parent", "one", "")
	a.handOver()
	a.onTop("child", "parent", "two")
	reader, err := OpenReader(a.repo.Dir, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(branches []string, want string) {
		t.Helper()
		rows, err := reader.Reconcile(t.Context(), "main", branches)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range rows {
			got = append(got, r.Branch+" "+r.State)
		}
		if strings.Join(got, ", ") != want {
			t.Fatalf("want %s, got %+v", want, rows)
		}
	}
	check(nil, "parent queued, child unsubmitted")
	a.handOver()
	check([]string{"parent", "child"}, "parent queued, child queued")
	for range 4 {
		b.mustTick()
	}
	check([]string{"parent", "child"}, "parent landed, child landed")
	if _, err := reader.Reconcile(t.Context(), "main", []string{"missing"}); err == nil {
		t.Fatal("accepted missing branch")
	}
}

func TestReconcileHandback(t *testing.T) {
	a, b := twoMachines(t)
	a.work("bad", "broken", "")
	a.handOver()
	b.mustTick()
	a.git("switch", "-q", "-c", "more")
	a.write("fix", "")
	a.git("commit", "-q", "-m", "fix")
	rows, err := a.Reconcile(t.Context(), "main", nil)
	if err != nil || len(rows) != 2 || rows[0].State != "returned" || !strings.Contains(rows[0].Next, "trib explain") || rows[1].State != "unsubmitted" {
		t.Fatalf("%+v, %v", rows, err)
	}
}
