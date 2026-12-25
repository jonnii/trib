package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/adapterexec"
	cfg "github.com/jonnii/trib/internal/config"
)

// settledTrailer is in a merge that has files that a merge tool put together, and names both.
const settledTrailer = "Trib-Settled"

const (
	// maxConflict is the size of the largest version of a file that a merge tool gets.
	maxConflict = 1 << 20
	// maxSettled is how many answers are remembered.
	maxSettled = 10000
	// settlerRest is how long a merge tool that failed isn't asked. Otherwise each piece of
	// work in line could take as long as an adapter may.
	settlerRest = time.Minute
)

// settler has a project's merge tool look at conflicts that git can't solve, before the
// work is handed back. What comes of it is checked like any other merge.
type settler struct {
	branch, stage string // the only branch it is for, and what work has to pass to land there
	out           io.Writer
	workers       *Pool // who has the tool, or nil if that is this machine

	mu     sync.Mutex
	known  map[[32]byte]string // the merged file for three versions of it, or "" if there is none
	files  map[string]string   // what it settled, by the resulting tree and the work
	rest   time.Time           // when it can be asked again after a failure
	failed error
}

func newSettler(branch, stage string, out io.Writer) *settler {
	return &settler{branch: branch, stage: stage, out: out, known: map[[32]byte]string{}, files: map[string]string{}}
}

// about says which files of a merge were settled, and by what.
func (s *settler) about(tree, work string) string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.files[tree+work]
}

// settle returns the files of a merge in which git found conflicts, if a merge tool can
// solve them all. Otherwise trouble says why it couldn't be asked, if that is the reason.
func (r Repo) settle(head, work, branch string) (tree, trouble string) {
	s := r.settler
	if s == nil || branch != s.branch {
		return "", ""
	}
	config, err := r.config(head) // the work can't choose the tool that merges it
	if err != nil || config.Adapters.Merge == "" {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tree, files, err := s.merge(r, config, head, work)
	if err != nil {
		return "", fmt.Sprintf(". The merge tool couldn't help: %v", err)
	}
	if tree != "" {
		if len(s.files) >= maxSettled {
			clear(s.files)
		}
		if _, ok := s.files[tree+work]; !ok {
			fmt.Fprintf(s.out, "%s solved the conflict of %s with %s in %s\n", config.Adapters.Merge, short(work), short(head), strings.Join(files, ", "))
		}
		s.files[tree+work] = fmt.Sprintf("%q by %s", files, config.Adapters.Merge)
	}
	return tree, ""
}

// conflict is a file with its three versions, by id.
type conflict struct {
	path, mode         string
	base, ours, theirs string
}

func (c conflict) key(tool string) [32]byte {
	return sha256.Sum256([]byte(strings.Join([]string{tool, c.path, c.base, c.ours, c.theirs}, "\x00")))
}

func (s *settler) merge(r Repo, config *Config, head, work string) (tree string, files []string, err error) {
	ctx := context.Background()
	out, err := r.commands().Run(ctx, "merge-tree", "--write-tree", "-z", "--messages", head, work)
	if exitCode(err) != 1 {
		return "", nil, err
	}
	partly, conflicts := readConflicts(out)
	if len(conflicts) == 0 {
		return "", nil, nil
	}
	question := adapter.MergeRequest{Version: adapter.Version, Ask: "merge"}
	asked := map[string]conflict{}
	tool := config.Adapters.Merge
	if len(s.known) >= maxSettled {
		clear(s.known)
	}
	for _, c := range conflicts {
		if merged, ok := s.known[c.key(tool)]; ok {
			if merged == "" {
				return "", nil, nil
			}
			continue
		}
		file := adapter.ConflictFile{Path: c.path}
		for _, v := range []struct {
			id   string
			text *string
		}{{c.base, &file.Base}, {c.ours, &file.Ours}, {c.theirs, &file.Theirs}} {
			if *v.text, err = r.commands().Blob(ctx, v.id); err != nil {
				return "", nil, err
			}
			if len(*v.text) > maxConflict || !utf8.ValidString(*v.text) || strings.Contains(*v.text, "\x00") {
				return "", nil, nil // JSON can't carry it as it is
			}
		}
		question.Files = append(question.Files, file)
		asked[c.path] = c
	}
	if len(asked) > 0 {
		if err := s.ask(ctx, r, tool, question, asked); err != nil {
			return "", nil, err
		}
	}
	var entries strings.Builder
	for _, c := range conflicts {
		merged := s.known[c.key(tool)]
		if merged == "" {
			return "", nil, nil
		}
		fmt.Fprintf(&entries, "%s %s 0\t%s\x00", c.mode, merged, c.path)
		files = append(files, c.path)
	}
	tree, err = r.replaceFiles(ctx, partly, entries.String())
	if err != nil {
		return "", nil, err
	}
	if ok, err := s.allowed(r, config, partly, tree); err != nil || !ok {
		return "", nil, err
	}
	return tree, files, nil
}

// ask remembers what the tool makes of some files.
func (s *settler) ask(ctx context.Context, r Repo, tool string, question adapter.MergeRequest, asked map[string]conflict) error {
	if time.Now().Before(s.rest) {
		return s.failed
	}
	var answer adapter.MergeAnswer
	var err error
	if s.workers != nil {
		err = adapterexec.Ask(mergeProgram+tool, question, &answer, func(input []byte) ([]byte, error) {
			return s.workers.ask(ctx, adapterTimeout, tool, input)
		})
	} else {
		err = r.askAdapter(ctx, mergeProgram+tool, question, &answer)
	}
	for _, f := range answer.Files {
		if _, ok := asked[f.Path]; err == nil && !ok {
			err = fmt.Errorf("%s%s gave an answer that isn't right: nobody asked about %q", mergeProgram, tool, f.Path)
		}
	}
	if err != nil {
		s.rest, s.failed = time.Now().Add(settlerRest), err
		fmt.Fprintf(s.out, "can't ask the merge tool: %v\n", err)
		return err
	}
	for _, c := range asked {
		s.known[c.key(tool)] = ""
	}
	for _, f := range answer.Files {
		i := slices.IndexFunc(question.Files, func(q adapter.ConflictFile) bool { return q.Path == f.Path })
		if q := question.Files[i]; hasMarkers(*f.Merged) && !hasMarkers(q.Ours) && !hasMarkers(q.Theirs) {
			continue // it says that it is merged, but it isn't
		}
		id, err := r.commands().Input(ctx, *f.Merged, "hash-object", "-w", "--stdin")
		if err != nil {
			return err
		}
		s.known[asked[f.Path].key(tool)] = id
	}
	return nil
}

func hasMarkers(text string) bool { return strings.Contains("\n"+text, "\n<<<<<<<") }

// allowed says whether a tool may change what it did between two trees. A check has to see
// each file before it lands. And it can't touch files that take a person's approval, who
// only saw one side of the conflict.
func (s *settler) allowed(r Repo, config *Config, before, after string) (bool, error) {
	changed := func(specs []string) (map[string]bool, error) {
		if len(specs) > 0 && !slices.ContainsFunc(specs, func(p string) bool { return !strings.HasPrefix(p, ":(top,exclude") }) {
			specs = append(specs, ":(top)")
		}
		out, err := r.git(append([]string{"diff", "--name-only", "--no-renames", "--no-ext-diff", "-z", before, after, "--"}, specs...)...)
		files := map[string]bool{}
		for file := range strings.SplitSeq(out, "\x00") {
			if file != "" {
				files[file] = true
			}
		}
		return files, err
	}
	left, err := changed(nil)
	if err != nil || left[cfg.File] {
		return false, err
	}
	if len(config.Approval) > 0 {
		if guarded, err := changed(pathspecs(config.Approval)); err != nil || len(guarded) > 0 {
			return false, err
		}
	}
	stage, err := config.Stage(s.stage)
	if err != nil {
		return false, err
	}
	for _, name := range stage.Checks {
		seen, err := changed(pathspecs(config.Checks[name].Files))
		if err != nil {
			return false, err
		}
		for file := range seen {
			delete(left, file)
		}
	}
	return len(left) == 0, nil
}

// readConflicts reads what git merge-tree -z --messages says about a merge that it can't
// do: the tree as far as it got, and the files that both sides changed. It returns none
// unless that is the only kind of conflict. If one side deleted or renamed a file, say, it
// takes a person to tell what was meant.
func readConflicts(out string) (tree string, conflicts []conflict) {
	fields := strings.Split(out, "\x00")
	tree, fields = fields[0], fields[1:]
	byPath := map[string]map[string]string{}
	modes := map[string]string{}
	var paths []string
	for len(fields) > 0 && fields[0] != "" {
		about, path, ok := strings.Cut(fields[0], "\t")
		entry := strings.Fields(about) // mode, id and stage
		if !ok || len(entry) != 3 || !strings.HasPrefix(entry[0], "100") || modes[path] != "" && modes[path] != entry[0] {
			return "", nil
		}
		if byPath[path] == nil {
			byPath[path] = map[string]string{}
			paths = append(paths, path)
		}
		modes[path], byPath[path][entry[2]] = entry[0], entry[1]
		fields = fields[1:]
	}
	if len(fields) == 0 {
		return "", nil
	}
	// Then come messages: how many paths, those, a kind that never changes and a text.
	for fields = fields[1:]; len(fields) > 0 && fields[0] != ""; {
		var n int
		if _, err := fmt.Sscan(fields[0], &n); err != nil || n < 0 || len(fields) < n+3 {
			return "", nil
		}
		if kind := fields[n+1]; kind != "Auto-merging" && kind != "CONFLICT (contents)" {
			return "", nil
		}
		fields = fields[n+3:]
	}
	for _, path := range paths {
		v := byPath[path]
		if len(v) != 3 {
			return "", nil
		}
		conflicts = append(conflicts, conflict{path, modes[path], v["1"], v["2"], v["3"]})
	}
	return tree, conflicts
}

// replaceFiles returns a tree with some entries in place of the ones that it has.
func (r Repo) replaceFiles(ctx context.Context, tree, entries string) (replaced string, err error) {
	tmp, err := os.MkdirTemp("", "trib-index-")
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(tmp)) }()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if _, err := r.commands().RunEnv(ctx, env, "", "read-tree", tree); err != nil {
		return "", err
	}
	if _, err := r.commands().RunEnv(ctx, env, entries, "update-index", "-z", "--index-info"); err != nil {
		return "", err
	}
	return r.commands().RunEnv(ctx, env, "", "write-tree")
}
