package cli

import (
	"context"
	"errors"
	"flag"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

func verifyCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var ref, stage, checkUser, workers, page, scale, scaleWith string
	var parallel, ahead, lookahead, landing, reverting, quarantining, local, clean bool
	var drain, every, cleanEvery time.Duration
	aheadMin := engine.DefaultAheadMin
	groups, batch := 1, engine.DefaultBatch
	jobs := runtime.GOMAXPROCS(0) // which knows of a container's limit
	if flags.Name() == "watch" {
		flags.BoolVar(&lookahead, "lookahead", false, "")
		flags.BoolVar(&parallel, "parallel", false, "")
		flags.IntVar(&aheadMin, "ahead-min", aheadMin, "")
		flags.BoolVar(&ahead, "ahead", false, "")
		flags.IntVar(&batch, "batch", batch, "")
		flags.IntVar(&groups, "groups", groups, "")
		flags.DurationVar(&drain, "drain", 0, "")
		flags.DurationVar(&every, "every", 10*time.Second, "")
		flags.DurationVar(&cleanEvery, "clean-every", time.Hour, "")
		flags.BoolVar(&landing, "land", false, "")
		flags.BoolVar(&reverting, "revert", false, "")
		flags.BoolVar(&quarantining, "quarantine", false, "")
		flags.StringVar(&checkUser, "check-user", "", "")
		flags.StringVar(&page, "page", "", "")
		flags.StringVar(&workers, "workers", "", "")
		flags.StringVar(&scale, "scale", "", "")
		flags.StringVar(&scaleWith, "scale-with", "", "")
	}
	flags.BoolVar(&clean, "clean", false, "")
	flags.IntVar(&jobs, "jobs", jobs, "")
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&stage, "stage", "", "")
	flags.BoolVar(&local, "local", false, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	if flags.Name() == "watch" && every <= 0 {
		return errors.New("-every must be more than zero")
	}
	if jobs < 1 {
		return errors.New("-jobs must be at least 1")
	}
	if landing && local {
		return errors.New("-land needs a remote, so it can't go with -local")
	}

	if lookahead && (!landing || workers == "") {
		return errors.New("-lookahead needs -land and -workers")
	}
	if ahead && (!landing || workers == "") {
		return errors.New("-ahead needs -land and -workers")
	}
	if parallel && groups < 2 {
		return errors.New("-parallel needs -groups of at least 2")
	}
	if aheadMin < 1 {
		return errors.New("-ahead-min must be at least 1")
	}
	if batch < 0 {
		return errors.New("-batch must be zero or more")
	}
	if batch == 0 {
		batch = -1
	}
	if groups < 1 {
		return errors.New("-groups must be at least 1")
	}
	if groups > 1 && !landing {
		return errors.New("-groups needs -land")
	}
	if drain < 0 {
		return errors.New("-drain needs a nonnegative duration")
	}
	if reverting && !landing {
		return errors.New("-revert needs -land")
	}
	if quarantining && !landing {
		return errors.New("-quarantine needs -land")
	}

	out := serviceOutput(flags.Name())
	t, err := engine.Open(".", out, engine.Options{
		BudgetLocal: flags.Name() != "watch", Jobs: jobs, Groups: groups, Batch: batch, Parallel: parallel, Ahead: ahead, AheadMin: aheadMin, CheckUser: checkUser, Local: local, Revert: reverting,
		Quarantine: quarantining, Clean: clean, CleanEvery: cleanEvery, Drain: drain, Lookahead: lookahead,
	})
	if err != nil {
		return err
	}
	if workers != "" {
		if err := t.Workers(workers, os.Getenv(engine.WorkPasswordVariable)); err != nil {
			return err
		}
	}
	if (scale != "") != (scaleWith != "") {
		return errors.New("-scale and -scale-with need each other")
	}
	if scale != "" {
		limits, err := engine.ParseScale(scale)
		if err != nil {
			return err
		}
		if err := t.Scale(scaleWith, limits); err != nil {
			return err
		}
	}
	if page != "" {
		if local || stage != "" {
			return errors.New("-page can't go with -local or -stage")
		}
		if err = t.WatchPage(page, os.Getenv(engine.PasswordVariable)); err != nil {
			return err
		}
	}
	if flags.Name() == "run" {
		return t.Run(ctx, ref, stage)
	}
	defer offerProfiles(t, "watch", out)()
	return t.Watch(ctx, ref, stage, every, landing)
}

func serviceOutput(command string) io.Writer {
	if os.Getenv("TRIB_LOG_FORMAT") == "json" {
		switch command {
		case "watch":
			return engine.ServiceOutput(os.Stdout, "watcher")
		case "work":
			return engine.ServiceOutput(os.Stdout, "worker")
		}
	}
	return os.Stdout
}
