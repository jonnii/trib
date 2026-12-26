package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	cfg "github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/git"
)

// mergeHead returns the other commit of an in-progress merge. The file
// belongs to this worktree. Let Git verify it whenever it might exist.
func (r Repo) mergeHead() string {
	if dirs, ok := r.gitDirs(); ok {
		if _, err := os.Lstat(filepath.Join(dirs.Worktree, "MERGE_HEAD")); os.IsNotExist(err) {
			return ""
		}
	}
	head, err := r.run(git.Revision("MERGE_HEAD").VerifyCommit()...)
	if err != nil {
		return ""
	}
	return head
}

// CommitOptions selects the stage and any hotfix exceptions for one commit.
type CommitOptions struct {
	Shadow bool // measure predicted landing inputs alongside conflict warnings
	Stage  string
	Skip   string
	Why    string
	// Target is the branch that the work is for. CommitInSteps warns about conflicts with
	// it and with other work on its way there, unless it is empty.
	Target string
}

// staged is what is about to be committed, and the stage it has to pass.
type staged struct {
	tree, head string
	config     *Config
	stage      Stage
	skip       []string
	why        string
	target     string // the branch that it is for, if known
}

func (t *Trib) staging(opts CommitOptions) (*staged, error) {
	skip := words([]string{opts.Skip})
	why := strings.Join(strings.Fields(opts.Why), " ")
	if len(skip) > 0 && why == "" {
		return nil, errors.New("skipping a check needs a reason, with -why")
	}

	tree, err := t.repo.commands().WriteTree(context.Background())
	if err != nil {
		return nil, err
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return nil, err
	}
	if headTree, err := t.repo.tree(head); err != nil {
		return nil, err
	} else if headTree == tree {
		// A merge is worth committing even if it leaves the files as they were.
		if t.repo.mergeHead() == "" {
			return nil, errors.New("nothing staged to commit")
		}
	}
	config, err := t.repo.config(tree)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(opts.Stage)
	if err != nil {
		return nil, err
	}
	if stage.Environment != "" {
		return nil, fmt.Errorf("%s checks what is running, so it can't check staged files", stage.Name)
	}
	for _, c := range skip {
		if _, ok := config.Checks[c]; !ok {
			return nil, fmt.Errorf("there is no check called %q in %s to skip", c, cfg.File)
		}
	}
	stage.Checks = slices.DeleteFunc(slices.Clone(stage.Checks), func(c string) bool { return slices.Contains(skip, c) })
	return &staged{tree: tree, head: head, config: config, stage: stage, skip: skip, why: why, target: opts.Target}, nil
}

// Commit runs a stage's checks against the staged files and, if they pass,
// commits them with the evidence as trailers. The checks see exactly what will
// be committed, so unstaged edits and stray files can't make them pass.
func (t *Trib) Commit(ctx context.Context, opts CommitOptions, gitArgs []string) error {
	s, err := t.staging(opts)
	if err != nil {
		return err
	}
	trailers, err := t.checkStaged(ctx, s, t.out, nil)
	if err != nil {
		return err
	}
	return t.commitStaged(s, trailers, gitArgs)
}

// checkStaged runs the checks, and returns the evidence.
func (engine *Trib) checkStaged(ctx context.Context, s *staged, out io.Writer, onFailure func(string, bool)) ([]string, error) {
	// The index snapshot shares the repository and backend with its caller.
	// Its reporter, output and remembered passes live only for this attempt.
	t := newTrib(engine.repo, engine.backend, out)
	t.limits = limits{} // this machine may be slower than the one that the usual times are from
	t.clean = engine.clean
	t.mutes.of(cmp.Or(s.target, "main"))
	// Backends run commits, so wrap the staged files in one no branch points to.
	candidate, err := t.repo.git("-c", "commit.gpgSign=false", "commit-tree", s.tree, "-p", s.head, "-m", "trib: staged files")
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(t.out, "%s: checking staged files\n", s.stage.Name)
	if len(s.config.Skipped) > 0 {
		fmt.Fprintln(t.out, saySkipped("this version of trib", s.config.Skipped))
	}
	if usesMise(s.config, s.stage) {
		tools, batchErr := t.repo.commands().TreeFiles(ctx, s.tree, cfg.ToolFiles())
		files := func(name string) string {
			if batchErr == nil {
				return tools[name]
			}
			data, _ := t.repo.git("cat-file", "blob", s.tree+":"+name)
			return data
		}
		if warning := cfg.LooseTools(files); warning != "" {
			fmt.Fprintln(t.out, warning)
		}
	}
	// Nothing is reported from here, but the last report that was fetched says which
	// checks have to run from nothing.
	t.live = &reporter{wake: make(chan struct{}, 1)}
	t.live.open(t.repo, s.stage.Name, false)
	// Checks whose files haven't changed since they last passed have nothing to add.
	found, _, err := t.evidenceBeyond(s.head, cmp.Or(s.target, "main"))
	if err != nil {
		return nil, err
	}
	checks, err := t.planChecks(s.config, s.stage, candidate, found)
	if err != nil {
		return nil, err
	}
	// An earlier try may have got some of the way with the same files.
	if !t.clean {
		if t.history, err = t.repo.remembered(); err != nil {
			return nil, err
		}
	}
	run := checkRun{Trib: t, persist: true, onFailure: onFailure, base: s.head}
	trailers, err := run.execute(ctx, candidate, checks, nil)
	if ctx.Err() != nil {
		return nil, errors.New("stopped before every check had an answer, so nothing was committed; run it again to go on with the rest")
	}
	if f, ok := errors.AsType[*failure](err); ok {
		t.excuse(s, f)
	} else if u := untold(err); u != nil {
		return nil, fmt.Errorf("%w\nnothing was committed, and nothing says that your change is wrong. Run the same command again once that is over, or commit with git commit, and trib land has the checks run elsewhere", u)
	}
	return trailers, err
}

func usesMise(config *Config, stage Stage) bool {
	return slices.ContainsFunc(stage.Checks, func(name string) bool { return len(config.Checks[name].Mise) > 0 })
}

// commitStaged commits the staged files, if they are still what was checked.
func (t *Trib) commitStaged(s *staged, trailers, gitArgs []string) error {
	if now, err := t.repo.commands().WriteTree(context.Background()); err != nil {
		return err
	} else if now != s.tree {
		return errors.New("staged files changed while the checks ran, so nothing was committed")
	}
	args := append([]string{"commit"}, gitArgs...)
	if len(s.skip) > 0 {
		args = append(args, "--trailer", skipTrailer+": "+strings.Join(s.skip, ", "), "--trailer", reasonTrailer+": "+s.why)
	}
	if branch, err := t.repo.commands().CurrentBranch(context.Background()); err == nil {
		if stage := t.repo.hotfixFor(context.Background(), branch); stage != "" {
			args = append(args, "--trailer", hotfixForTrailer+": "+stage)
		}
	}
	for _, tr := range append(slices.Clone(trailers), t.by.trailers()...) {
		if tr != "" {
			args = append(args, "--trailer", tr)
		}
	}
	summary, err := t.repo.git(args...)
	if err != nil {
		return err
	}
	fmt.Fprintln(t.out, summary)
	return nil
}
