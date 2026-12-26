package git

import (
	"errors"
	"io/fs"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// maxLoose is how many refs can have a file of their own. With more, reading them
// takes longer than asking git.
const maxLoose = 500

func (d Directories) fileRefs() bool {
	_, err := os.Lstat(filepath.Join(d.Common, "reftable"))
	return errors.Is(err, fs.ErrNotExist)
}

// ListRefs avoids opening loose refs outside the requested namespaces.
func (d Directories) ListRefs(under ...string) (string, bool) {
	refs, ok := d.ReadRefs(under...)
	if !ok {
		return "", false
	}
	return refs.List(under...), true
}

// ReadRefs reads HEAD and loose and packed refs. Supplying prefixes lets
// it skip unrelated loose refs. The snapshot can still include other refs.
// A false result means the caller must ask Git, including for reftable storage.
func (d Directories) ReadRefs(under ...string) (RefSnapshot, bool) {
	own, shared := d.Worktree, d.Common
	if !d.fileRefs() {
		return nil, false
	}
	loose := map[string]string{}
	read := func(path, name string) error {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // it went away in the meantime
		}
		if value := strings.TrimSpace(string(data)); IsID(value) || strings.HasPrefix(value, "ref: ") {
			loose[name] = value
		} else if err == nil {
			err = fs.ErrInvalid
		}
		return err
	}
	if (len(under) == 0 || overlaps("HEAD", under)) && read(filepath.Join(own, "HEAD"), "HEAD") != nil {
		return nil, false
	}
	err := filepath.WalkDir(filepath.Join(shared, "refs"), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || strings.HasSuffix(path, ".lock") {
			return err
		}
		if d.IsDir() && len(under) == 0 {
			return nil
		}
		relative, err := filepath.Rel(shared, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(relative)
		if len(under) > 0 && !overlaps(name, under) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if len(loose) > maxLoose {
			return fs.ErrInvalid
		}
		return read(path, name)
	})
	if err != nil {
		return nil, false
	}
	// A symbolic ref may point outside the directories we visited.
	if len(under) > 0 {
		for _, value := range loose {
			if target, symbolic := strings.CutPrefix(value, "ref: "); symbolic && !overlaps(target, under) {
				return d.ReadRefs()
			}
		}
	}
	// This comes last, because git writes it before it removes the files of refs that are
	// in it from then on. A file wins if there is one.
	packed, ok := d.Shared("packed-refs")
	if !ok {
		return nil, false
	}
	all := maps.Collect(packedRefs(packed, ""))
	maps.Copy(all, loose)
	return all, true
}

// A directory can contain a requested prefix or lie below it.
func overlaps(name string, under []string) bool {
	for _, prefix := range under {
		prefix = strings.TrimSuffix(prefix, "/")
		if name == prefix || strings.HasPrefix(name, prefix+"/") || strings.HasPrefix(prefix, name+"/") {
			return true
		}
	}
	return false
}

// ReadRef looks up one fully qualified ref. A loose ref wins over a packed
// one. Symbolic refs require the full snapshot or Git itself.
func (d Directories) ReadRef(ref Ref) (string, bool) {
	name := ref.String()
	if !strings.HasPrefix(name, "refs/") || !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return "", false
	}
	if !d.fileRefs() {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(d.Common, name))
	if err == nil {
		id := strings.TrimSpace(string(data))
		return id, IsID(id)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	packed, ok := d.Shared("packed-refs")
	if !ok {
		return "", false
	}
	for _, id := range packedRefs(packed, name) {
		return id, true
	}
	return "", true
}

// packedRefs skips comments and lines peeling annotated tags.
// A nonempty filter avoids validating every unrelated object ID.
func packedRefs(data, filter string) iter.Seq2[string, string] {
	return func(yield func(string, string) bool) {
		for line := range strings.Lines(data) {
			id, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
			if !ok || (filter != "" && name != filter) || !IsID(id) {
				continue
			}
			if !yield(name, id) {
				return
			}
		}
	}
}

// ResolveRef handles an exact ref or the worktree's HEAD. Leave shorthand,
// symbolic chains and ambiguous missing names to the snapshot resolver.
func (d Directories) ResolveRef(name string) (Ref, string) {
	if name == "HEAD" {
		data, err := os.ReadFile(filepath.Join(d.Worktree, "HEAD"))
		if err != nil {
			return "", ""
		}
		value := strings.TrimSpace(string(data))
		if IsID(value) && d.fileRefs() {
			return "HEAD", value
		}
		target, ok := strings.CutPrefix(value, "ref: ")
		if !ok {
			return "", ""
		}
		name = target
	}
	if id, ok := d.ReadRef(Ref(name)); ok && id != "" {
		return Ref(name), id
	}
	return "", ""
}
