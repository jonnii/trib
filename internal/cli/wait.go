package cli

import (
	"errors"
	"flag"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func waitFlags(flags *flag.FlagSet) *engine.WaitOptions {
	w := &engine.WaitOptions{Interval: 3 * time.Second}
	flags.BoolVar(&w.NoWait, "no-wait", false, "")
	flags.DurationVar(&w.Timeout, "wait", 0, "")
	return w
}

func validateWait(w *engine.WaitOptions) error {
	if w.Timeout < 0 || w.Timeout > 0 && w.NoWait {
		return errors.New("-wait must be more than zero, and can't go with -no-wait")
	}
	return nil
}
