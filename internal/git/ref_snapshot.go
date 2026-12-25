package git

import (
	"slices"
	"strings"
)

// RefSnapshot records object IDs and symbolic targets, including HEAD.
// Treat a snapshot as read-only once shared.
type RefSnapshot map[string]string

// IsBranch identifies local and remote-tracking branches.
func (r Ref) IsBranch() bool {
	return strings.HasPrefix(r.String(), "refs/heads/") || strings.HasPrefix(r.String(), "refs/remotes/")
}

// ID follows symbolic refs, returning an empty ID for missing refs and cycles.
func (r RefSnapshot) ID(name string) string {
	for range 5 {
		value := r[name]
		next, ok := strings.CutPrefix(value, "ref: ")
		if !ok {
			return value
		}
		name = next
	}
	return ""
}

// Resolve tries the exact name before short names in Git precedence order.
// For a symbolic ref, it returns the immediate target and the final object ID.
func (r RefSnapshot) Resolve(name string) (Ref, string) {
	for _, before := range []string{"", "refs/", "refs/tags/", "refs/heads/", "refs/remotes/"} {
		if id := r.ID(before + name); id != "" {
			ref := before + name
			if to, ok := strings.CutPrefix(r[ref], "ref: "); ok {
				ref = to
			}
			return Ref(ref), id
		}
	}
	return "", ""
}

// List formats matching refs in name order, as for-each-ref does for the cache.
func (r RefSnapshot) List(under ...string) string {
	var names []string
	for name := range r {
		if slices.ContainsFunc(under, func(prefix string) bool {
			rest, ok := strings.CutPrefix(name, strings.TrimSuffix(prefix, "/"))
			return ok && (rest == "" || strings.HasPrefix(rest, "/"))
		}) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	var lines strings.Builder
	for _, name := range names {
		if id := r.ID(name); id != "" {
			lines.WriteString(id + " " + name + "\n")
		}
	}
	return lines.String()
}
