package engine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"
)

func (f *fixture) writeStatus(ctx context.Context, asJSON bool) error {
	s, err := f.Snapshot(ctx, "main")
	if err != nil {
		return err
	}
	if asJSON {
		return s.WriteJSON(f.out)
	}
	return s.WriteStatus(f.out)
}

func TestSnapshotRendering(t *testing.T) {
	s := Snapshot{Branch: "main", Commits: []Commit{{SHA: "123456789", Title: "example"}}, Stages: []StageSnapshot{
		{Name: "fast", Tagged: "123456789"},
		{Name: "slow", Behind: 1, Checks: []CheckStatus{{Name: "test", State: "waiting"}}},
	}, Queue: &Queue{Error: "offline"}}
	var out bytes.Buffer
	if err := s.WriteStatus(&out); err != nil {
		t.Fatal(err)
	}
	const want = "main is at 12345678 example\n\nfast: up to date, tag at 12345678\n\nslow: not verified yet\n  missing  test\n\nqueue: empty\n  nothing can land: offline\n"
	if out.String() != want {
		t.Fatalf("status = %q", out.String())
	}
	r, w := io.Pipe()
	r.Close()
	defer w.Close()
	if err := s.WriteStatus(w); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write error = %v", err)
	}
}
