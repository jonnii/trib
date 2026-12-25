package git

import (
	"fmt"
	"slices"
	"testing"
)

func TestBlobsPreserveTrailingNewlines(t *testing.T) {
	r := Repository{Dir: t.TempDir()}
	ctx := t.Context()
	if _, err := r.Run(ctx, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	want := []string{"", "a\n\x00b", "last\n\n"}
	var ids []string
	for _, data := range want {
		id, err := r.Input(ctx, data, "hash-object", "-w", "--stdin")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if got, err := r.Blobs(ctx, ids); err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q, %v, want %q", got, err, want)
	}
}

func TestMalformedBlobBatch(t *testing.T) {
	for _, data := range []string{"", "a missing\n", "a tree 0\n\n", "a blob -1\n", "a blob 1\nx", "a blob 1\nxx", "a blob 0\n\nextra"} {
		if _, err := parseBlobs(data, 1); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
}

func FuzzBlobBatch(f *testing.F) {
	f.Add("abc", "\n\n")
	f.Add("", "a\x00b")
	f.Fuzz(func(t *testing.T, a, b string) {
		data := fmt.Sprintf("a blob %d\n%s\nb blob %d\n%s\n", len(a), a, len(b), b)
		got, err := parseBlobs(data, 2)
		if err != nil || !slices.Equal(got, []string{a, b}) {
			t.Fatalf("got %q, %v", got, err)
		}
		if _, err := parseBlobs(data[:len(data)-1], 2); err == nil {
			t.Error("accepted a missing terminator")
		}
	})
}
