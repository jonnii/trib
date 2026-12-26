package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"time"

	"github.com/jonnii/trib/internal/engine"
)

type messages []string

func (m *messages) String() string     { return "" }
func (m *messages) Set(s string) error { *m = append(*m, s); return nil }

func commitCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var msgs messages
	var opts engine.CommitOptions
	var clean, worker bool
	var limit time.Duration
	jobs := runtime.GOMAXPROCS(0) // which knows of a container's limit
	flags.StringVar(&opts.Stage, "stage", "", "")
	flags.StringVar(&opts.Target, "ref", "main", "")
	flags.BoolVar(&opts.Shadow, "shadow", os.Getenv("TRIB_SHADOW") == "1", "")
	flags.BoolVar(&clean, "clean", false, "")
	flags.IntVar(&jobs, "jobs", jobs, "")
	flags.Var(&msgs, "m", "")
	flags.DurationVar(&limit, "wait", 0, "")
	flags.StringVar(&opts.Skip, "skip", "", "")
	flags.StringVar(&opts.Why, "why", "", "")
	flags.BoolVar(&worker, "worker", false, "") // for trib itself, see steps.go
	if err := parse(flags, args); err != nil {
		return err
	}
	if limit < 0 {
		return errors.New("-wait must be more than zero, and can't go with -no-wait")
	}
	if jobs < 1 {
		return errors.New("-jobs must be at least 1")
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{BudgetLocal: true, Jobs: jobs, Clean: clean})
	if err != nil {
		return err
	}
	if worker {
		return t.CheckStaged(ctx, opts)
	}
	if len(msgs) == 0 {
		return errors.New("commit needs a message, with -m")
	}
	var gitArgs []string
	for _, m := range msgs {
		gitArgs = append(gitArgs, "-m", m)
	}
	return t.CommitInSteps(ctx, opts, gitArgs, limit, func() *exec.Cmd {
		self, err := os.Executable()
		if err != nil {
			self = os.Args[0]
		}
		return exec.Command(self, "commit", "-worker", "-stage", opts.Stage, "-jobs", strconv.Itoa(jobs), fmt.Sprintf("-clean=%t", clean), "-skip", opts.Skip, "-why", opts.Why, "-ref", opts.Target)
	})
}
