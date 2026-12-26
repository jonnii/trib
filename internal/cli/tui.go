package cli

import (
	"context"
	"flag"
	"io"
	"runtime"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/tui"
)

func tuiCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	ref := flags.String("ref", "main", "")
	local := flags.Bool("local", false, "")
	demo := flags.Bool("demo", false, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	if *demo {
		return tui.Demo(ctx)
	}
	t, err := engine.Open(".", io.Discard, engine.Options{Jobs: runtime.NumCPU(), Local: *local})
	if err != nil {
		return err
	}
	return tui.Run(ctx, func(ctx context.Context) (*engine.Snapshot, error) {
		return t.Snapshot(ctx, *ref)
	})
}
