package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
)

func branchCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var title string
	repo := targetFlags(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	switch flags.Name() {
	case "start":
		if flags.NArg() != 1 {
			return errors.New("start needs a title in quotes, such as trib start \"Show pull requests\"")
		}
		title = flags.Arg(0)
	case "hotfix":
		if flags.NArg() < 1 || flags.NArg() > 2 {
			return errors.New("hotfix needs the name of a stage, and then maybe one for a new branch, such as trib hotfix production fix/login; flags go first")
		}
	case "drop":
		if flags.NArg() > 0 {
			return fmt.Errorf("unexpected argument %q", flags.Arg(0))
		}
	}
	t, err := repo.open()
	if err != nil {
		return err
	}
	switch flags.Name() {
	case "start":
		return t.Start(ctx, repo.ref, title)
	case "drop":
		return t.Drop(ctx, repo.ref)
	default:
		return hotfix(ctx, os.Stdout, t, repo.ref, flags.Arg(0), flags.Arg(1))
	}
}
