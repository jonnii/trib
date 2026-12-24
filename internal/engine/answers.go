package engine

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Starting git is most of what trib costs, and mostly to hear again what it already
// said. So trib remembers answers, along with what they were about.

// answers has what git said about one repository.
type answers struct {
	mu    sync.Mutex
	dirs  []string          // its own git directory, and the one it shares with other worktrees
	known map[string]answer // by arguments and what those refer to
	size  int
}

type answer struct {
	out string
	err error
}

// final says whether an answer holds as long as what it is about stays the same. An
// error doesn't, because what is missing now may be there after the next fetch. But
// merge-base also has one that means no.
func (a answer) final(args []string) bool {
	return a.err == nil || args[0] == "merge-base" && exitCode(a.err) == 1
}

// repositories holds the answers for each repository, by directory.
var repositories sync.Map

const (
	// maxAnswers is how many bytes of answers are kept for a repository.
	maxAnswers = 16 << 20
	// maxLoose is how many refs can have a file of their own. With more, reading them
	// takes longer than asking git.
	maxLoose = 500
)

func (r Repo) answers() *answers {
	if a, ok := repositories.Load(r.Dir); ok {
		return a.(*answers)
	}
	a, _ := repositories.LoadOrStore(r.Dir, &answers{known: map[string]answer{}})
	return a.(*answers)
}

// ask runs a git command, unless it is known what it would say.
func (r Repo) ask(args []string) (string, error) {
	about, ok := r.about(args)
	if !ok {
		return r.run(args...)
	}
	a, key := r.answers(), about
	a.mu.Lock()
	said, ok := a.known[key]
	a.mu.Unlock()
	if ok {
		return said.out, said.err
	}
	if said.out, ok = r.read(args); !ok {
		said.out, said.err = r.run(args...)
	}
	if !said.final(args) {
		return said.out, said.err
	}
	// A ref may have moved before git got to it.
	// A snapshot may still have the old name after Git read a new one.
	// Only the live refs can validate an entry for the shared answer cache.
	if now, ok := (Repo{Dir: r.Dir}).about(args); ok && now == about {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.size += len(key) + len(said.out); a.size > maxAnswers {
			clear(a.known)
			a.size = len(key) + len(said.out)
		}
		a.known[key] = said
	}
	return said.out, said.err
}

// recall returns the answer to a git command if it is known.
func (r Repo) recall(args []string) (string, bool) {
	about, ok := r.about(args)
	if !ok {
		return "", false
	}
	a := r.answers()
	a.mu.Lock()
	defer a.mu.Unlock()
	said, ok := a.known[about]
	return said.out, ok && said.err == nil
}

// about returns all that the answer to a git command depends on, apart from objects,
// which never change. That is the command, with ids in place of names, and what else it
// reads. Commands that come down to the same are about the same. It reports false if it
// can't tell, and for commands that don't only read.
func (r Repo) about(args []string) (about string, ok bool) {
	if len(args) == 0 {
		return "", false
	}
	asked := strings.Join(args, "\x00") + "\x00\x00"
	command, args := args[0], args[1:]
	switch command {
	case "remote", "config":
		if command == "config" && (len(args) != 2 || args[0] != "--get") || command == "remote" && len(args) > 0 && args[0] != "get-url" {
			return "", false
		}
		config, ok := r.shared("config")
		return asked + config, ok
	case "for-each-ref":
		var under []string
		for _, arg := range args {
			if name, ok := strings.CutPrefix(arg, "--no-merged="); ok && !isID(name) {
				return "", false
			}
			if !strings.HasPrefix(arg, "-") {
				under = append(under, arg)
			}
		}
		refs, ok := r.refs()
		if !ok || len(under) == 0 {
			return "", false
		}
		shallow, ok := r.shared("shallow")
		return asked + refs.list(under...) + shallow, ok
	case "cat-file":
		if len(args) != 2 || args[0] != "blob" {
			return "", false
		}
		args = args[1:]
	case "rev-parse":
		if len(args) == 0 || args[0] != "--verify" {
			return "", false
		}
	case "log", "rev-list", "merge-base", "ls-tree":
	default:
		return "", false
	}
	var refs refs
	var said strings.Builder
	said.WriteString(command)
	found := false
	for i, arg := range args {
		if arg == "--" && (command == "log" || command == "rev-list") {
			said.WriteString("\x00" + strings.Join(args[i:], "\x00")) // only paths come after this
			break
		}
		if arg == "--stdin" || arg == "--" || arg == "--all" {
			return "", false
		}
		said.WriteByte(0)
		if strings.HasPrefix(arg, "-") {
			said.WriteString(arg)
			continue
		}
		for i, name := range strings.Split(arg, "..") {
			if i > 0 {
				said.WriteString("..")
			}
			if left, ok := strings.CutPrefix(name, "^"); ok {
				said.WriteByte('^')
				name = left
			}
			rest := ""
			if i := strings.IndexAny(name, ":^~"); i >= 0 {
				name, rest = name[:i], name[i:]
			}
			found = true
			if isID(name) {
				said.WriteString(name + rest)
				continue
			}
			if refs == nil {
				if refs, ok = r.refs(); !ok {
					return "", false
				}
			}
			_, id := refs.find(name)
			if id == "" {
				return "", false
			}
			said.WriteString(id + rest)
		}
	}
	if !found {
		return "", false
	}
	// This says where a history ends that wasn't fetched in full, and that can change.
	shallow, ok := r.shared("shallow")
	return said.String() + "\x00\x00" + shallow, ok
}

// read answers some git commands from the files that git keeps new objects in, which is
// where what was just fetched is. Those are asked for all the time: what a commit's
// configuration is, or a report, and which files a commit has. It reports false for
// anything else, and for objects that are in a pack.
func (r Repo) read(args []string) (string, bool) {
	rev := args[len(args)-1]
	i := strings.IndexAny(rev, ":^~")
	if i < 0 {
		return "", false
	}
	name, rest := rev[:i], rev[i:]
	if !isID(name) {
		refs, ok := r.refs()
		if !ok {
			return "", false
		}
		_, name = refs.find(name)
	}
	kind, content, ok := r.object(name)
	if !ok {
		return "", false
	}
	tree := name
	if kind == "commit" {
		line, _, _ := bytes.Cut(content, []byte("\n"))
		tree = strings.TrimPrefix(string(line), "tree ")
	} else if kind != "tree" {
		return "", false
	}
	path, ok := strings.CutPrefix(rest, ":")
	switch {
	case args[0] == "rev-parse" && rest == "^{commit}" && kind == "commit":
		return name, true
	case args[0] == "rev-parse" && rest == "^{tree}":
		return tree, true
	case args[0] != "cat-file" || !ok || path == "" || strings.Contains(path, "/"):
		return "", false
	}
	if _, content, ok = r.object(tree); !ok {
		return "", false
	}
	// Each entry is a mode, a space, a name, a zero and an id that isn't in hex.
	for size := len(tree) / 2; ; {
		entry, after, ok := bytes.Cut(content, []byte{0})
		if !ok || len(after) < size {
			return "", false
		}
		if _, name, _ := strings.Cut(string(entry), " "); name == path {
			kind, content, ok := r.object(fmt.Sprintf("%x", after[:size]))
			return strings.TrimRight(string(content), "\n"), ok && kind == "blob"
		}
		content = after[size:]
	}
}

// object reads an object that has a file of its own. See git help gitrepository-layout.
func (r Repo) object(id string) (kind string, content []byte, ok bool) {
	dirs, ok := r.gitDirs()
	if !ok || !isID(id) {
		return "", nil, false
	}
	file, err := os.Open(filepath.Join(dirs[1], "objects", id[:2], id[2:]))
	if err != nil {
		return "", nil, false
	}
	defer file.Close()
	z, err := zlib.NewReader(file)
	if err != nil {
		return "", nil, false
	}
	data, err := io.ReadAll(z)
	header, content, ok := bytes.Cut(data, []byte{0})
	kind, _, _ = strings.Cut(string(header), " ")
	return kind, content, ok && err == nil
}

// shared returns what is in a file of the git directory, or nothing if there is none.
func (r Repo) shared(name string) (string, bool) {
	dirs, ok := r.gitDirs()
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(dirs[1], name))
	return string(data), err == nil || errors.Is(err, fs.ErrNotExist)
}

// gitDirs returns the repository's own git directory, and the one it shares with other
// worktrees.
func (r Repo) gitDirs() ([]string, bool) {
	a := r.answers()
	a.mu.Lock()
	dirs := a.dirs
	a.mu.Unlock()
	if dirs != nil {
		return dirs, true
	}
	if dir := r.plainGitDir(); dir != "" {
		dirs = []string{dir, dir}
	} else {
		out, err := r.run("rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
		if dirs = strings.Split(out, "\n"); err != nil || len(dirs) != 2 {
			return nil, false
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.dirs = dirs
	return dirs, true
}

// plainGitDir returns the git directory if it is where git looks first, which is .git, or
// the directory itself in a bare repository. Otherwise it is empty.
func (r Repo) plainGitDir() string {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_COMMON_DIR") != "" || !filepath.IsAbs(r.Dir) {
		return ""
	}
	dir := filepath.Join(r.Dir, ".git")
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		dir = r.Dir
	}
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return ""
		}
	}
	return dir
}

// refs are the refs of a repository, HEAD included, with the id each holds or "ref: "
// and the name of another one.
type refs map[string]string

// refs reads the refs. The files that they are in have a fixed format: see git help
// gitrepository-layout and git help pack-refs. It reports false if they aren't in those.
func (r Repo) refs() (refs, bool) {
	if r.view != nil {
		return *r.view, true
	}
	dirs, ok := r.gitDirs()
	if !ok {
		return nil, false
	}
	own, shared := dirs[0], dirs[1]
	if _, err := os.Lstat(filepath.Join(shared, "reftable")); !errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	loose := refs{}
	read := func(path, name string) error {
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // it went away in the meantime
		}
		if value := strings.TrimSpace(string(data)); isID(value) || strings.HasPrefix(value, "ref: ") {
			loose[name] = value
		} else if err == nil {
			err = fs.ErrInvalid
		}
		return err
	}
	if read(filepath.Join(own, "HEAD"), "HEAD") != nil {
		return nil, false
	}
	err := filepath.WalkDir(filepath.Join(shared, "refs"), func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() || strings.HasSuffix(path, ".lock") {
			return err
		}
		if len(loose) > maxLoose {
			return fs.ErrInvalid
		}
		name, err := filepath.Rel(shared, path)
		if err != nil {
			return err
		}
		return read(path, filepath.ToSlash(name))
	})
	if err != nil {
		return nil, false
	}
	// This comes last, because git writes it before it removes the files of refs that are
	// in it from then on. A file wins if there is one.
	data, err := os.ReadFile(filepath.Join(shared, "packed-refs"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, false
	}
	all := refs{}
	for line := range strings.Lines(string(data)) {
		// Other lines are comments, and what the tag on the line before leads to.
		if id, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " "); ok && isID(id) {
			all[name] = id
		}
	}
	maps.Copy(all, loose)
	return all, true
}

// id is what a ref holds in the end, or empty.
func (r refs) id(name string) string {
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

// find returns the ref that git takes a name for, and the id that it holds. A name that
// leads to another ref, as HEAD does, gives that one. Both are empty if there is none.
func (r refs) find(name string) (ref, id string) {
	for _, before := range []string{"", "refs/", "refs/tags/", "refs/heads/", "refs/remotes/"} {
		if id := r.id(before + name); id != "" {
			ref = before + name
			if to, ok := strings.CutPrefix(r[ref], "ref: "); ok {
				ref = to
			}
			return ref, id
		}
	}
	return "", ""
}

// branchAt says whether a branch holds an id, here or in the copies of the remote's.
func (r refs) branchAt(id string) bool {
	for name, held := range r {
		if held == id && (strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/remotes/") || strings.HasPrefix(name, branchRefs)) {
			return true
		}
	}
	return false
}

// list has a line with the id and the name of each ref that is, or is under, one of
// the given names, in order.
func (r refs) list(under ...string) string {
	var lines strings.Builder
	for _, name := range slices.Sorted(maps.Keys(r)) {
		if slices.ContainsFunc(under, func(u string) bool {
			u = strings.TrimSuffix(u, "/")
			return name == u || strings.HasPrefix(name, u+"/")
		}) {
			if id := r.id(name); id != "" {
				lines.WriteString(id + " " + name + "\n")
			}
		}
	}
	return lines.String()
}

// listRefs is refs.list for a repository, whatever way it keeps its refs.
func (r Repo) listRefs(under ...string) (string, error) {
	if all, ok := r.refs(); ok {
		return all.list(under...), nil
	}
	out, err := r.run(append([]string{"for-each-ref", "--format=%(objectname) %(refname)"}, under...)...)
	if out != "" {
		out += "\n"
	}
	return out, err
}

// ref returns what a ref holds, by its full name. It is empty if there is no such ref.
func (r Repo) ref(name string) (string, error) {
	if r.view != nil {
		return (*r.view).id(name), nil
	}
	// A loose ref wins over a packed one. Read packed-refs second, since
	// Git packs a ref before removing its loose file. Leave symbolic refs
	// and other storage formats to the usual resolver.
	if id, ok := r.singleRef(name); ok {
		return id, nil
	}
	out, err := r.listRefs(name)
	for line := range strings.Lines(out) {
		if id, found, _ := strings.Cut(strings.TrimSuffix(line, "\n"), " "); found == name {
			return id, err
		}
	}
	return "", err
}

func (r Repo) singleRef(name string) (string, bool) {
	if !strings.HasPrefix(name, "refs/") || !fs.ValidPath(name) || strings.Contains(name, "\\") {
		return "", false
	}
	dirs, ok := r.gitDirs()
	if !ok {
		return "", false
	}
	if _, err := os.Lstat(filepath.Join(dirs[1], "reftable")); !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(dirs[1], name))
	if err == nil {
		id := strings.TrimSpace(string(data))
		return id, isID(id)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	packed, ok := r.shared("packed-refs")
	if !ok {
		return "", false
	}
	for line := range strings.Lines(packed) {
		if id, ref, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " "); ok && ref == name && isID(id) {
			return id, true
		}
	}
	return "", true
}

// isID says whether a revision is the full id of an object, rather than a name that can
// come to mean another one.
func isID(rev string) bool {
	return (len(rev) == 40 || len(rev) == 64) && strings.Trim(rev, "0123456789abcdef") == ""
}
