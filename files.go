package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Check is a shell command and the files that its answer depends on. In trib.yaml it
// is only the command if it doesn't declare any.
type Check struct {
	Run string
	// Files are patterns for the only files that the command gets to see, so that a
	// pass can't depend on any others. Without them it sees all.
	Files []string
	// Env names the only variables that the command gets, besides the usual ones. An
	// empty list means none, and without a list it gets all.
	Env []string
}

func (c *Check) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return node.Decode(&c.Run)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		var err error
		switch key.Value {
		case "run":
			err = value.Decode(&c.Run)
		case "files":
			if err = value.Decode(&c.Files); err == nil && len(c.Files) == 0 {
				err = fmt.Errorf("line %d: files is empty; leave it out if the check needs all of them", key.Line)
			}
		case "env":
			c.Env = []string{}
			err = value.Decode(&c.Env)
		default:
			err = fmt.Errorf("line %d: a check has no field %q", key.Line, key.Value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (c Check) validate() error {
	if c.Run == "" {
		return errors.New("has no command")
	}
	if err := validPatterns(c.Files); err != nil {
		return fmt.Errorf("files %w", err)
	}
	for _, name := range c.Env {
		if !validVariable.MatchString(name) {
			return fmt.Errorf("can't use %q in its env: it lists names of variables, without values", name)
		}
	}
	return nil
}

func validPatterns(patterns []string) error {
	for _, pattern := range patterns {
		p := strings.TrimSuffix(strings.TrimPrefix(pattern, "!"), "/")
		if p == "" || path.IsAbs(p) || path.Clean(p) != p || p == ".." || strings.HasPrefix(p, "../") {
			return fmt.Errorf("can't have %q: patterns are paths from the top of the repository", pattern)
		}
	}
	return nil
}

var validVariable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (c Check) equal(other Check) bool {
	return c.Run == other.Run && slices.Equal(c.Files, other.Files) &&
		(c.Env == nil) == (other.Env == nil) && slices.Equal(c.Env, other.Env)
}

// asks identifies what the check finds out. Two checks can run the same command on
// different files.
func (c Check) asks() string {
	asks := c.command()
	if len(c.Files) > 0 {
		asks += fmt.Sprintf("\n# sees only %q", c.Files)
	}
	return asks
}

// command is what evidence is about, besides files: what runs, and which variables it
// gets if it declares them. Their values aren't in it, just like versions of tools.
func (c Check) command() string {
	if c.Env == nil {
		return c.Run
	}
	return fmt.Sprintf("%s\n# gets only %q", c.Run, c.Env)
}

// input is what a check gets to see of a commit.
type input struct {
	commit string // to check out
	tree   string // its files, which evidence is about
	only   bool   // whether they are only those that the check declares
	note   string // why they aren't, if it declares some
}

func (in input) key(c plannedCheck) string { return evidenceKey(in.tree, c.command()) }

// inputTTL is how long inputs are remembered. Nothing refers to the commits they are
// in, so git deletes those after some weeks.
const inputTTL = time.Hour

// input returns what a check gets to see of a commit. If it declares its files, that is
// a commit that has nothing else, not even a history.
func (t *Trib) input(c plannedCheck, commit string) (input, error) {
	tree, err := t.repo.tree(commit)
	if err != nil || len(c.Files) == 0 || c.all {
		return input{commit: commit, tree: tree}, err
	}
	t.inputs.mu.Lock()
	defer t.inputs.mu.Unlock()
	if time.Since(t.inputs.since) > inputTTL {
		t.inputs.known, t.inputs.since = map[string]input{}, time.Now()
	}
	id := fmt.Sprintf("%s %q", tree, c.Files)
	if in, ok := t.inputs.known[id]; ok {
		if !in.only {
			in.commit = commit // another one may have had the same files
		}
		return in, nil
	}
	in := input{commit: commit, tree: tree}
	subset, unmatched, err := t.repo.only(tree, c.Files)
	if err != nil {
		return in, err
	}
	if unmatched != "" {
		// It may be a typing error, and then the check would miss what it is for.
		in.note = fmt.Sprintf("%s in its files, so it got all of them", unmatched)
	} else {
		in.tree, in.only = subset, true
		if in.commit, err = t.repo.commitTree(context.Background(), "trib: only the files that a check declares\n", subset); err != nil {
			return in, err
		}
	}
	t.inputs.known[id] = in
	return in, nil
}

// job prepares a check to run on a commit.
func (t *Trib) job(c plannedCheck, commit string) (Job, error) {
	in, err := t.input(c, commit)
	job := Job{Check: c.name, Command: c.Run, Commit: in.commit, Env: c.Env}
	if in.only {
		job.Files = c.Files
	}
	return job, err
}

// pathspecs turns patterns into what git calls them.
func pathspecs(patterns []string) (specs []string) {
	for _, p := range patterns {
		if left, ok := strings.CutPrefix(p, "!"); ok {
			specs = append(specs, ":(top,exclude,glob)"+left)
		} else {
			specs = append(specs, ":(top,glob)"+p)
		}
	}
	return specs
}

// only makes a tree with only those files of another one that match the patterns, or
// says what is wrong with the patterns. What git needs to treat the files the same way
// comes along: the .gitignore and .gitattributes in the directories that lead to them.
func (r Repo) only(tree string, patterns []string) (subset, unmatched string, err error) {
	tmp, err := os.MkdirTemp("", "trib-index-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	git := func(input string, args ...string) (string, error) {
		return r.gitEnv(context.Background(), env, input, args...)
	}
	if _, err := git("", "read-tree", tree); err != nil {
		return "", "", err
	}
	list := []string{"ls-files", "-z", "--error-unmatch", "--"}
	matched, err := git("", append(slices.Clone(list), pathspecs(patterns)...)...)
	if exitCode(err) == 1 {
		for _, p := range patterns {
			if strings.HasPrefix(p, "!") {
				continue
			}
			if _, err := git("", append(slices.Clone(list), ":(top,glob)"+p)...); exitCode(err) == 1 {
				return "", fmt.Sprintf("nothing matches %q", p), nil
			}
		}
	}
	if exitCode(err) == 1 || err == nil && matched == "" {
		return "", "nothing is left", nil
	} else if err != nil {
		return "", "", err
	}
	files, dirs := map[string]bool{}, map[string]bool{}
	for file := range strings.SplitSeq(strings.TrimSuffix(matched, "\x00"), "\x00") {
		files[file] = true
		for dir := path.Dir(file); !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	all, err := git("", "ls-files", "-z", "--stage")
	if err != nil {
		return "", "", err
	}
	var entries strings.Builder
	for entry := range strings.SplitSeq(strings.TrimSuffix(all, "\x00"), "\x00") {
		_, file, _ := strings.Cut(entry, "\t")
		name := path.Base(file)
		if files[file] || dirs[path.Dir(file)] && (name == ".gitignore" || name == ".gitattributes") {
			entries.WriteString(entry + "\x00")
		}
	}
	if err := os.Remove(filepath.Join(tmp, "index")); err != nil {
		return "", "", err
	}
	if _, err := git(entries.String(), "update-index", "-z", "--index-info"); err != nil {
		return "", "", err
	}
	subset, err = git("", "write-tree")
	return subset, "", err
}
