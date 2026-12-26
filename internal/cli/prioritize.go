package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/jonnii/trib/internal/engine"
)

func prioritizeCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var p engine.Priority
	repo := targetFlags(flags)
	flags.StringVar(&p.By, "by", "", "")
	flags.StringVar(&p.Why, "why", "", "")
	flags.BoolVar(&p.Undo, "undo", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 {
		return fmt.Errorf("prioritize takes one branch, and flags go first; unexpected argument %q", flags.Arg(1))
	}
	t, err := repo.open()
	if err != nil {
		return err
	}
	return t.Prioritize(ctx, repo.ref, flags.Arg(0), p)
}
