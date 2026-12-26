package engine

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// Simulation clones have full histories, no grafts and no replacement
// refs. Follow just the new commits and trees. Leave packed objects,
// unfamiliar layouts and long walks to Git.
func copyLooseHistory(from, to Repo, tips, have []string) bool {
	seen := map[string]bool{}
	for _, old := range have {
		seen[strings.TrimPrefix(old, "^")] = true
	}
	// A new branch usually starts at the last fetch of main, even when
	// main itself isn't among the refs changing in this transaction.
	if base, ok := to.singleRef(remoteBranchRef("main")); ok && base != "" {
		seen[base] = true
	}
	var visit func(string) bool
	visit = func(id string) bool {
		if seen[id] {
			return true
		}
		if len(seen) >= 256 {
			return false
		}
		seen[id] = true
		kind, data, ok := from.object(id)
		if !ok {
			return false
		}
		switch kind {
		case "commit":
			line, rest, ok := bytes.Cut(data, []byte("\n"))
			tree, found := strings.CutPrefix(string(line), "tree ")
			if !ok || !found || !visit(tree) {
				return false
			}
			for bytes.HasPrefix(rest, []byte("parent ")) {
				line, rest, ok = bytes.Cut(rest, []byte("\n"))
				if !ok || !visit(string(line[len("parent "):])) {
					return false
				}
			}
		case "tree":
			if !copyLooseTree(from, to, data, len(id)/2, visit) {
				return false
			}
		default:
			return false
		}
		return copyObject(from, to, id)
	}
	for _, tip := range tips {
		if !visit(tip) {
			return false
		}
	}
	return true
}

// Tree entries end with a raw object ID. Blobs can be linked without
// inflating their contents. Leave gitlinks and unknown modes to Git.
func copyLooseTree(from, to Repo, data []byte, width int, visit func(string) bool) bool {
	for len(data) > 0 {
		name, after, ok := bytes.Cut(data, []byte{0})
		if !ok || len(after) < width {
			return false
		}
		child := hex.EncodeToString(after[:width])
		data = after[width:]
		mode, _, _ := strings.Cut(string(name), " ")
		switch mode {
		case "40000":
			if !visit(child) {
				return false
			}
		case "100644", "100755", "120000":
			if !copyObject(from, to, child) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func TestSimulationLooseHistory(t *testing.T) {
	a, b, _ := simulationClones(t)
	base := a.git("rev-parse", "HEAD")
	a.git("switch", "-qc", "side")
	side := a.more("dir/side")
	a.git("switch", "-q", "main")
	a.more("dir/main")
	a.git("merge", "-q", "--no-edit", "side")
	merged := a.git("rev-parse", "HEAD")
	if !copyLooseHistory(a.repo, b.repo, []string{merged, side}, []string{"^" + base}) {
		t.Fatal("unexpected fallback")
	}
	b.git("fsck", "--strict", merged)
	if b.git("rev-parse", merged+"^2") != side {
		t.Fatal("missing merge parent")
	}
	if copyLooseHistory(a.repo, b.repo, []string{strings.Repeat("0", 40)}, nil) {
		t.Fatal("accepted a missing object")
	}
	a.git("repack", "-ad")
	if copyLooseHistory(a.repo, b.repo, []string{merged}, nil) {
		t.Fatal("expected packed history to use Git")
	}
}
