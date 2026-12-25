package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"runtime"

	"github.com/jonnii/trib/internal/engine"
)

func prioritizeCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var ref string
	var p engine.Priority
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&p.By, "by", "", "")
	flags.StringVar(&p.Why, "why", "", "")
	flags.BoolVar(&p.Undo, "undo", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 1 {
		return fmt.Errorf("prioritize takes one branch, and flags go first; unexpected argument %q", flags.Arg(1))
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU()})
	if err != nil {
		return err
	}
	return t.Prioritize(ctx, ref, flags.Arg(0), p)
}
