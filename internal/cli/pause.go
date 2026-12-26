package cli

import (
	"context"
	"flag"
	"fmt"

	"github.com/jonnii/trib/internal/engine"
)

// pauseCommand is both trib pause and trib resume.
func pauseCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var opts engine.PauseOptions
	repo := targetFlags(flags)
	flags.BoolVar(&opts.Landing, "landing", false, "")
	flags.BoolVar(&opts.New, "new", false, "")
	flags.StringVar(&opts.By, "by", "", "")
	flags.StringVar(&opts.Why, "why", "", "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("%s takes only flags; unexpected argument %q", flags.Name(), flags.Arg(0))
	}
	t, err := repo.open()
	if err != nil {
		return err
	}
	resume := flags.Name() == "resume"
	if !opts.Landing && !opts.New {
		opts.Landing, opts.New = true, resume
	}
	if resume {
		return t.Resume(ctx, repo.ref, opts)
	}
	return t.Pause(ctx, repo.ref, opts)
}
