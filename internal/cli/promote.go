package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"runtime"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func promoteCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var ref, from string
	var asJSON, noWait, local bool
	var limit time.Duration
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&from, "from", "", "")
	flags.BoolVar(&asJSON, "json", false, "")
	flags.BoolVar(&noWait, "no-wait", false, "")
	flags.DurationVar(&limit, "wait", 0, "")
	flags.BoolVar(&local, "local", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() < 1 || flags.NArg() > 2 {
		return errors.New("promote needs the name of a stage, and then maybe a commit, such as trib promote production; flags go first")
	}
	if limit < 0 || limit > 0 && noWait {
		return errors.New("-wait must be more than zero, and can't go with -no-wait")
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: local})
	if err != nil {
		return err
	}
	// Without -from this only shows what would change; from has to be what runs there now.
	return t.Promote(ctx, ref, flags.Arg(0), flags.Arg(1), from, asJSON, !noWait, limit, 3*time.Second)
}
