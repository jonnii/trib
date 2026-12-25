package git

import (
	"fmt"
	"testing"
)

func TestRefSnapshot(t *testing.T) {
	snapshot := RefSnapshot{
		"HEAD":                     "ref: refs/heads/main",
		"refs/heads/main":          "a",
		"refs/tags/main":           "b",
		"refs/heads/z":             "ref: refs/heads/main",
		"refs/heads/loop":          "ref: refs/heads/loop",
		"refs/heads-old/main":      "c",
		"refs/remotes/origin/main": "d",
	}
	for _, tc := range []struct {
		name string
		ref  Ref
		id   string
	}{
		{"main", Tag("main"), "b"},
		{"HEAD", Branch("main"), "a"},
		{"origin/main", RemoteBranch("origin", "main"), "d"},
		{"loop", "", ""},
		{"missing", "", ""},
	} {
		if ref, id := snapshot.Resolve(tc.name); ref != tc.ref || id != tc.id {
			t.Errorf("Resolve(%q) = (%q, %q), want (%q, %q)", tc.name, ref, id, tc.ref, tc.id)
		}
	}
	const want = "a refs/heads/main\na refs/heads/z\nb refs/tags/main\n"
	if got := snapshot.List("refs/tags/main", "refs/heads/", "refs/heads/z"); got != want {
		t.Errorf("List = %q, want %q", got, want)
	}
}

func BenchmarkRefSnapshotList(b *testing.B) {
	refs := RefSnapshot{"refs/heads/main": "a"}
	for i := range 10000 {
		refs[fmt.Sprintf("refs/tags/%d", i)] = "b"
	}
	b.ReportAllocs()
	for b.Loop() {
		refs.List("refs/heads")
	}
}
