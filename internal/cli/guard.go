package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/setup"
)

func guardCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	g := setup.Guard{Out: os.Stdout}
	flags.StringVar(&g.Ref, "ref", "main", "")
	flags.StringVar(&g.Program, "run", "trib", "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	do := flags.Arg(0)
	if do != "pre-push" && flags.NArg() > 1 {
		return errors.New("usage: trib guard [-ref main] [-run trib] [on|off]; flags go first")
	}
	switch do {
	case "pre-push": // git runs this
		return guardPush(ctx, git.Repository{Dir: "."}, os.Stdin, g.Ref, flags.Arg(1), flags.Arg(2))
	case "post-commit": // and this, whose status it ignores
		t, err := engine.Open(".", io.Discard, engine.Options{Jobs: 1})
		if err != nil {
			return err
		}
		missing, err := t.Unproven(ctx, g.Ref)
		if len(missing) > 0 {
			fmt.Fprintln(os.Stderr, sayUnproven(missing))
		}
		return err
	}
	top, err := git.Repository{Dir: "."}.TopLevel(ctx)
	if err != nil {
		return err
	}
	g.Repo = git.Repository{Dir: top}
	switch do {
	case "":
		return g.State(ctx)
	case "on":
		return g.On(ctx)
	case "off":
		return g.Off(ctx)
	}
	return fmt.Errorf("trib guard can be on or off, not %q", do)
}

func sayUnproven(checks []string) string {
	return fmt.Sprintf("trib: this commit has no pass yet for %s\n"+
		"trib commit runs the checks before it commits, and the next one covers this commit too", strings.Join(checks, ", "))
}

// guardPush refuses to push to the branch that trib lands work on. It gets what git tells a
// pre-push hook: the remote's name and address, and a line for each ref. The first push of the
// branch goes through, because trib has nothing to land on before that.
func guardPush(ctx context.Context, repo git.Repository, in io.Reader, ref, remote, url string) error {
	const origin = "origin" // the only remote that trib lands on
	if remote != origin {
		// Git gives the address as the name if that is what somebody pushed to.
		if at, err := repo.Run(ctx, "remote", "get-url", "--push", origin); err != nil || at != url {
			return nil
		}
	}
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		f := strings.Fields(lines.Text()) // local ref, local commit, remote ref, remote commit
		if len(f) != 4 || f[2] != git.Branch(ref).String() || strings.Trim(f[3], "0") == "" {
			continue
		}
		return pushError(ref)
	}
	return lines.Err()
}

// pushError says that somebody pushed to the branch that trib lands work on.
type pushError string

func (e pushError) Error() string {
	return fmt.Sprintf("nothing was pushed, because work gets onto %[1]s with trib land\n"+
		"if it is on %[1]s here, make a branch of it with git switch -c first\n"+
		"git push --no-verify pushes anyway, for when a person decided that it has to", string(e))
}
