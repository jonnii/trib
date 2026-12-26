package engine

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// input is what a check gets to see of a commit.
type input struct {
	commit string // to check out
	tree   string // its files, which evidence is about
	only   bool   // whether they are only those that the check declares
	note   string // why they aren't, if it declares some
	needs  string // stands for the steps that the check needs, if any
}

func (in input) key(c plannedCheck) EvidenceKey { return evidenceKey(in.tree, c.Command()+in.needs) }

// inputTTL is how long inputs are remembered. Nothing refers to the commits they are
// in, so git deletes those after some weeks.
const inputTTL = time.Hour

// Planning and status only need the tree to compare evidence.
func (t *Reader) input(c plannedCheck, commit string) (input, error) {
	return t.checkInput(c, commit, false)
}

func (t *Reader) checkInput(c plannedCheck, commit string, checkout bool) (in input, err error) {
	if in, err = t.filesFor(c, commit, checkout); err == nil && len(c.Needs) > 0 {
		in.needs, err = t.needsKey(c, commit)
	}
	return in, err
}

func (t *Reader) filesFor(c plannedCheck, commit string, checkout bool) (input, error) {
	tree, err := t.repo.tree(commit)
	if err != nil || len(c.Files) == 0 || c.all {
		return input{commit: commit, tree: tree}, err
	}
	t.inputs.mu.Lock()
	defer t.inputs.mu.Unlock()
	if time.Since(t.inputs.since) > inputTTL {
		t.inputs.known, t.inputs.since = map[string]input{}, time.Now()
		t.inputs.subsets = subsetCache{}
		t.inputs.checkouts = map[string]string{}
	}
	id := fmt.Sprintf("%s %q %q", tree, c.Files, c.Always())
	in, ok := t.inputs.known[id]
	if !ok {
		subset, unmatched, err := t.repo.only(tree, c.Files, c.Always(), t.inputs.subsets)
		if err != nil {
			return input{}, err
		}
		if unmatched != "" {
			// A typo must never hide files from a check.
			in.tree, in.note = tree, fmt.Sprintf("%s in its files, so it got all of them", unmatched)
		} else {
			in.tree, in.only = subset, true
		}
		t.inputs.known[id] = in
	}
	if !in.only {
		in.commit = commit // several commits can have the same tree
	} else if checkout {
		// Different candidates can expose exactly the same files. Give them
		// the same parentless checkout even when prepared at different times.
		in.commit = t.inputs.checkouts[in.tree]
		if in.commit == "" {
			in.commit, err = t.repo.commitTree(context.Background(), "trib: only the files that a check declares\n", in.tree)
			if err != nil {
				return input{}, err
			}
			t.inputs.checkouts[in.tree] = in.commit
		}
	}
	return in, nil
}

// jobFor keeps clean and incremental runs on the same check and worker lane.
func (c plannedCheck) jobFor(commit string) Job {
	return Job{Check: CheckName(c.name), Command: c.Script(), Commit: commit, Env: c.Env, Kind: StageName(c.kind), Rank: c.rank, Tests: c.Tests}
}

// job prepares a check to run on a commit, with what it needs. That can take a step.
func (t *Trib) job(ctx context.Context, c plannedCheck, commit string) (Job, error) {
	in, err := t.checkInput(c, commit, true)
	job := c.jobFor(in.commit)
	job.Beside, job.Aside, job.Hurry = c.beside, c.turn != nil, c.turn
	job.Limit, job.Muted = t.limits.of(c), t.mutedOf(c)
	if in.only {
		job.Files = c.Files
	}
	if err == nil {
		job.Command, err = t.commandWith(ctx, c, commit)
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
// comes along: the .gitignore and .gitattributes in the directories that lead to them. So
// do the files that match always, which may be none.
func (r Repo) only(tree string, patterns, always []string, cache subsetCache) (subset, unmatched string, err error) {
	return r.selectFiles(tree, patterns, always, len(always) == 0 && literalPaths(patterns), cache)
}

func (r Repo) selectFiles(tree string, patterns, always []string, literal bool, cache subsetCache) (subset, unmatched string, err error) {
	tmp, err := os.MkdirTemp("", "trib-index-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(tmp)
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	git := func(input string, args ...string) (string, error) {
		return r.commands().RunEnv(context.Background(), env, input, args...)
	}
	if literal {
		entries, why, err := r.literalEntries(tree, patterns)
		if err != nil || why != "" {
			return "", why, err
		}
		return cache.writeSubset(git, entries)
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
	if len(always) > 0 {
		more, err := git("", append([]string{"ls-files", "-z", "--"}, pathspecs(always)...)...)
		if err != nil {
			return "", "", err
		}
		matched += more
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
	return cache.writeSubset(git, entries.String())
}

// Different source trees can select identical files. Hash the exact index
// input (modes, object IDs and paths) so we needn't retain large listings.
type subsetCache map[[sha256.Size]byte]string

func (cache subsetCache) writeSubset(git func(string, ...string) (string, error), entries string) (string, string, error) {
	key := sha256.Sum256([]byte(entries))
	if tree, ok := cache[key]; ok {
		return tree, "", nil
	}
	if _, err := git(entries, "update-index", "-z", "--index-info"); err != nil {
		return "", "", err
	}
	subset, err := git("", "write-tree")
	if err == nil {
		cache[key] = subset
	}
	return subset, "", err
}
