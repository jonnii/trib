package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"runtime"

	"github.com/jonnii/trib/internal/engine"
)

func promoteCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var ref, from string
	var asJSON, local bool
	wait := waitFlags(flags)
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&from, "from", "", "")
	flags.BoolVar(&asJSON, "json", false, "")
	flags.BoolVar(&local, "local", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() < 1 || flags.NArg() > 2 {
		return errors.New("promote needs the name of a stage, and then maybe a commit, such as trib promote production; flags go first")
	}
	if err := validateWait(wait); err != nil {
		return err
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: local})
	if err != nil {
		return err
	}
	// Without -from this only shows what would change; from has to be what runs there now.
	return t.Promote(ctx, engine.PromoteOptions{
		Branch: ref, Stage: flags.Arg(0), Commit: flags.Arg(1), From: from, JSON: asJSON,
		Wait: *wait,
	})
}
