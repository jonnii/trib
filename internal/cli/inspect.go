package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"time"

	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/server"
)

func inspectCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var ref, addr, only, people string
	var local, asJSON, follow, hosted bool
	var last int
	switch flags.Name() {
	case "serve":
		flags.StringVar(&addr, "addr", "127.0.0.1:7337", "")
		flags.StringVar(&people, "people", "", "")
		flags.BoolVar(&hosted, "hosted", false, "") // for trib host, which has other projects two levels up
	case "events":
		flags.BoolVar(&asJSON, "json", false, "")
		flags.BoolVar(&follow, "follow", false, "")
		flags.IntVar(&last, "n", 50, "")
	case "status", "conflicts", "explain":
		flags.BoolVar(&asJSON, "json", false, "")
		if flags.Name() == "explain" {
			flags.StringVar(&only, "only", "", "")
		}
	}
	flags.StringVar(&ref, "ref", "main", "")
	flags.BoolVar(&local, "local", false, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	if people != "" && !config.ValidName(people) {
		return fmt.Errorf("-people needs the name of an adapter, not %q", people)
	}
	if last < 0 {
		return errors.New("-n can't be less than zero")
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: local})
	if err != nil {
		return err
	}
	switch flags.Name() {
	case "conflicts":
		preview, err := t.Conflicts(ctx, ref)
		if err != nil {
			return err
		}
		return writeConflicts(os.Stdout, preview, asJSON)
	case "explain":
		explanation, err := t.Explain(ctx, ref, only)
		if err != nil {
			return err
		}
		return writeExplanation(os.Stdout, explanation, only, asJSON)
	case "events":
		var every time.Duration
		if follow {
			every = 3 * time.Second
		}
		t.NewsFrom(os.Getenv(engine.PageVariable), os.Getenv(engine.NewsTokenVariable))
		return t.StreamEvents(ctx, ref, every, eventPrinter(os.Stdout, ref, last, asJSON, follow))
	case "serve":
		defer offerProfiles(t, "serve", os.Stdout)()
		return server.Serve(ctx, t, os.Stdout, ref, addr, os.Getenv(engine.PasswordVariable), people, hosted)
	default:
		snapshot, err := t.Snapshot(ctx, ref)
		if err != nil {
			return err
		}
		if flags.Name() == "times" {
			return writeTimes(os.Stdout, snapshot)
		}
		if asJSON {
			if err := t.MeasureDials(ref, snapshot); err != nil {
				return err
			}
			return writeJSON(os.Stdout, snapshot)
		}
		if local := engine.LocalChecks(); local != "" {
			fmt.Println(local)
		}
		if err := t.MeasureDials(ref, snapshot); err != nil {
			return err
		}
		return writeStatus(os.Stdout, snapshot)
	}
}
