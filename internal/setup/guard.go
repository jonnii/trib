package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jonnii/trib/internal/git"
)

// Guard puts trib into a clone's git hooks. Git 2.54 and newer read hooks from the
// configuration, which leaves the files of other hook managers alone. An older git only knows
// one file for each hook, so there trib writes that, unless somebody else has.
type Guard struct {
	Repo git.Repository
	Out  io.Writer
	// Ref is the branch to guard, and Program the one that the hooks run.
	Ref, Program string
}

// guards are git's names of the hooks, with what each does.
var guards = []struct{ hook, does string }{
	{"pre-push", "refuses a push to %s, and says to use trib land"},
	{"post-commit", "says which checks a commit has no pass for, and stops nothing"},
}

// guardMark is in every hook file that trib wrote.
const guardMark = "# Written by trib guard. trib guard off removes it.\n"

// guardSection is where the configuration has a hook.
func guardSection(hook string) string { return "hook.trib-" + hook }

func quote(word string) string { return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'" }

// line runs a hook, and does nothing where the command isn't there. Git and hook files add the
// hook's own arguments at the end.
func (g Guard) line(hook string) string {
	run := quote(g.Program)
	return fmt.Sprintf("! command -v %s >/dev/null 2>&1 || %s guard -ref %s %s", run, run, quote(g.Ref), hook)
}

var gitVersion = regexp.MustCompile(`(\d+)\.(\d+)`)

// configured says whether this git reads hooks from the configuration.
func (g Guard) configured(ctx context.Context) (bool, error) {
	out, err := g.Repo.Run(ctx, "version")
	if err != nil {
		return false, err
	}
	m := gitVersion.FindStringSubmatch(out)
	if m == nil {
		return false, fmt.Errorf("can't tell which git this is from %q", out)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major > 2 || major == 2 && minor >= 54, nil
}

func (g Guard) path(ctx context.Context, args ...string) (string, error) {
	return g.Repo.Run(ctx, append([]string{"rev-parse", "--path-format=absolute"}, args...)...)
}

// setting reads a setting of this clone. It is empty if there is none.
func (g Guard) setting(ctx context.Context, name string) string {
	out, err := g.Repo.Run(ctx, "config", "--local", "--get", name)
	if err != nil {
		return ""
	}
	return out
}

// On turns the hooks on. It changes nothing if it can't turn on both.
func (g Guard) On(ctx context.Context) error {
	inConfig, err := g.configured(ctx)
	if err != nil {
		return err
	}
	dir, err := g.path(ctx, "--git-path", "hooks")
	if err != nil {
		return err
	}
	if !inConfig {
		if err := g.room(ctx, dir); err != nil {
			return err
		}
	}
	if err := g.remove(ctx); err != nil {
		return err
	}
	for _, h := range guards {
		if inConfig {
			if _, err := g.Repo.Run(ctx, "config", "--local", guardSection(h.hook)+".command", g.line(h.hook)); err != nil {
				return err
			}
			if _, err := g.Repo.Run(ctx, "config", "--local", guardSection(h.hook)+".event", h.hook); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return err
		}
		script := "#!/bin/sh\n" + guardMark + g.line(h.hook) + ` "$@"` + "\n"
		if err := os.WriteFile(filepath.Join(dir, h.hook), []byte(script), 0o777); err != nil {
			return err
		}
	}
	return g.State(ctx)
}

// room makes sure that hook files can go in a folder without getting in anybody's way.
func (g Guard) room(ctx context.Context, dir string) error {
	why := ""
	if path, _ := g.Repo.Run(ctx, "config", "--get", "core.hooksPath"); path != "" {
		why = "another tool keeps this clone's hooks in " + path
	} else {
		for _, h := range guards {
			switch data, err := os.ReadFile(filepath.Join(dir, h.hook)); {
			case errors.Is(err, fs.ErrNotExist) || err == nil && strings.Contains(string(data), guardMark):
			case err != nil:
				return err
			default:
				why = "there is a " + h.hook + " hook already, in " + dir
			}
		}
	}
	if why == "" {
		return nil
	}
	var lines strings.Builder
	for _, h := range guards {
		if data, err := os.ReadFile(filepath.Join(dir, h.hook)); err == nil && strings.Contains(string(data), guardMark) {
			continue // that one is on
		}
		// Whatever follows it in the hook would hide its exit status.
		fmt.Fprintf(&lines, "\n  %s:\n    %s \"$@\" || exit 1", h.hook, g.line(h.hook))
	}
	return fmt.Errorf("%s, so nothing was changed\ngit 2.54 and newer can run trib's hooks beside those. With this git, add it to each hook yourself:%s", why, lines.String())
}

// Off removes the hooks that On added.
func (g Guard) Off(ctx context.Context) error {
	if err := g.remove(ctx); err != nil {
		return err
	}
	return g.State(ctx)
}

func (g Guard) remove(ctx context.Context) error {
	dir, err := g.path(ctx, "--git-common-dir")
	if err != nil {
		return err
	}
	for _, h := range guards {
		if g.setting(ctx, guardSection(h.hook)+".command") != "" {
			if _, err := g.Repo.Run(ctx, "config", "--local", "--remove-section", guardSection(h.hook)); err != nil {
				return err
			}
		}
		name := filepath.Join(dir, "hooks", h.hook)
		if data, err := os.ReadFile(name); err != nil || !strings.Contains(string(data), guardMark) {
			continue // it isn't there, or somebody else's
		}
		if err := os.Remove(name); err != nil {
			return err
		}
	}
	return nil
}

// State says which of the hooks run in this clone, including a line that somebody added to a
// hook of their own.
func (g Guard) State(ctx context.Context) error {
	inConfig, err := g.configured(ctx)
	if err != nil {
		return err
	}
	dir, err := g.path(ctx, "--git-path", "hooks")
	if err != nil {
		return err
	}
	off := false
	for _, h := range guards {
		line := ""
		if inConfig {
			line = g.setting(ctx, guardSection(h.hook)+".command")
		}
		if line == "" {
			data, _ := os.ReadFile(filepath.Join(dir, h.hook))
			line = string(data)
		}
		state := "on "
		ref := g.Ref
		if m := guardLine.FindStringSubmatch(line); m == nil || m[2] != h.hook {
			state, off = "off", true
		} else if m[1] != "" {
			ref = strings.Trim(m[1], "'")
		}
		does := h.does
		if strings.Contains(does, "%s") {
			does = fmt.Sprintf(does, ref)
		}
		fmt.Fprintf(g.Out, "%s  %-11s  %s\n", state, h.hook, does)
	}
	if off {
		fmt.Fprintln(g.Out, "trib guard on turns them on in this clone and its worktrees")
	} else {
		fmt.Fprintln(g.Out, "trib guard off turns them off; git push --no-verify gets past the first one")
	}
	return nil
}

var guardLine = regexp.MustCompile(`guard (?:-ref (\S+) )?(pre-push|post-commit)`)
