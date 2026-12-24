package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// LandHotfix is Land for work that goes on top of what a stage's environment runs.
func (t *Trib) LandHotfix(ctx context.Context, main, stage, title string, wait WaitOptions) error {
	branch, err := t.repo.commands().CurrentBranch(ctx)
	if err != nil || branch == main {
		return fmt.Errorf("a hotfix needs a branch of its own; make one with trib hotfix %s fix/something", stage)
	}
	ref, base, err := t.hotfixBase(ctx, main, stage)
	if err != nil {
		return err
	}
	var w Worker
	if err := t.repo.readReport(protocol.Workers+main, &w); err != nil {
		return err
	}
	if !slices.Contains(w.Capabilities, hotfixCapability) {
		return errors.New("the trib watch that lands work here doesn't know hotfixes yet, so update that first")
	}
	head, err := t.repo.commit("HEAD")
	if err != nil {
		return err
	}
	if why, err := t.repo.stray(head, base, ref); err != nil {
		return err
	} else if why != "" {
		return errors.New("this can't become a hotfix: " + why)
	}
	skipped, why, err := t.repo.skips(base + ".." + head)
	if err != nil {
		return err
	}
	if len(skipped) > 0 && why == "" {
		return fmt.Errorf("this skips %s and doesn't say why; add a trailer %s: with the reason", strings.Join(skipped, ", "), reasonTrailer)
	}
	target := hotfixBranch(stage)
	request, err := t.submit(ctx, submission{
		Head: git.CommitID(head), Base: git.Revision(base),
		Branch: git.BranchName(branch), Target: git.BranchName(target), Title: title,
	})
	if err != nil {
		return err
	}
	if wait.NoWait {
		fmt.Fprintf(t.out, "not waiting; to see whether it landed, run trib hotfix %s\n", stage)
		return nil
	}
	ctx, cancel := wait.context(ctx)
	defer cancel()
	if err := t.await(ctx, target, branch, request, wait.Interval); err != nil {
		return err
	}
	fmt.Fprintf(t.out, "it isn't on %s yet; to see what would change and put it there, run\n  trib promote %s\n", stage, stage)
	return nil
}

// hotfixBase returns the commit that the next hotfix goes on top of.
func (t *Trib) hotfixBase(ctx context.Context, main, name string) (ref, base string, err error) {
	ref, shared, err := t.sync(ctx, main)
	if err != nil {
		return "", "", err
	}
	if !shared {
		return "", "", fmt.Errorf("hotfixes need a remote named %s", remoteName)
	}
	config, err := t.repo.config(ref)
	if err != nil {
		return "", "", err
	}
	stage, err := config.Stage(name)
	if err != nil {
		return "", "", err
	}
	if _, later := config.Before(stage); !later || stage.Environment == "" {
		return "", "", fmt.Errorf("%s has no environment, so there is nothing to put a hotfix on top of", name)
	}
	base, err = t.repo.hotfixTip(name)
	if err == nil && base == "" {
		err = fmt.Errorf("it isn't known what %s runs", name)
	}
	return ref, base, err
}

// StartHotfix creates a branch at the stage's hotfix tip. Pending means the
// new branch includes fixes that have not reached the environment yet.
func (t *Trib) StartHotfix(ctx context.Context, main, name, branch string) (base string, pending bool, err error) {
	_, base, err = t.hotfixBase(ctx, main, name)
	if err != nil {
		return "", false, err
	}
	_, running, err := t.repo.tag(Stage{Name: name}.EnvironmentTag())
	if err != nil {
		return "", false, err
	}
	if _, err := t.repo.git("switch", "--no-track", "-c", branch, base); err != nil {
		return "", false, err
	}
	// It isn't meant to have what main has, so trib commit doesn't compare them.
	if _, err := t.repo.git("config", "branch."+branch+"."+hotfixSetting, name); err != nil {
		return "", false, err
	}
	return base, running != base, nil
}

// HotfixStatus returns the commit to build on and the stage's hotfixes, if any.
func (t *Trib) HotfixStatus(ctx context.Context, main, name string) (base string, line *HotfixLine, err error) {
	ref, base, err := t.hotfixBase(ctx, main, name)
	if err != nil {
		return "", nil, err
	}
	head, err := t.repo.commit(ref)
	if err != nil {
		return "", nil, err
	}
	q, err := t.queue(main, head)
	if err != nil {
		return "", nil, err
	}
	line, err = t.hotfixLine(ref, name, q)
	return base, line, err
}
