package engine

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
)

// Leave globbing, exclusions and unusual pathspecs to Git's index matcher.
func literalPaths(patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	for _, p := range patterns {
		if p == "" || strings.HasPrefix(p, "!") || strings.HasSuffix(p, "/") || strings.ContainsAny(p, ":*?[\\") {
			return false
		}
	}
	return true
}

// ls-tree already produces the format update-index --index-info takes.
// Include the Git metadata in each parent directory just as the index matcher does.
func (r Repo) literalEntries(tree string, patterns []string) (string, string, error) {
	args := []string{"ls-tree", "-rz", "--full-tree", tree, "--"}
	paths := map[string]bool{}
	for _, p := range patterns {
		paths[p] = true
		for dir := path.Dir(p); ; dir = path.Dir(dir) {
			paths[path.Join(dir, ".gitignore")] = true
			paths[path.Join(dir, ".gitattributes")] = true
			if dir == "." || path.Dir(dir) == dir {
				break
			}
		}
	}
	args = append(args, slices.Sorted(maps.Keys(paths))...)
	entries, err := r.run(args...)
	if err != nil {
		return "", "", err
	}
	found := map[string]bool{}
	for e := range strings.SplitSeq(strings.TrimSuffix(entries, "\x00"), "\x00") {
		if e == "" {
			continue
		}
		_, file, ok := strings.Cut(e, "\t")
		if !ok {
			return "", "", fmt.Errorf("unexpected git ls-tree entry %q", e)
		}
		for name := file; name != "."; name = path.Dir(name) {
			found[name] = true
		}
	}
	for _, p := range patterns {
		if !found[p] {
			return "", fmt.Sprintf("nothing matches %q", p), nil
		}
	}
	return entries, "", nil
}
