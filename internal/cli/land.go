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

func landCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var resume int
	flags.IntVar(&resume, "resume", 0, "")
	var stack, preview, abort, noWait bool
	var ref, title, hotfix string
	var limit time.Duration
	flags.BoolVar(&stack, "stack", false, "")
	flags.BoolVar(&preview, "dry-run", false, "")
	flags.BoolVar(&abort, "abort", false, "")
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&hotfix, "hotfix", "", "")
	flags.StringVar(&title, "m", "", "")
	flags.BoolVar(&noWait, "no-wait", false, "")
	flags.DurationVar(&limit, "wait", 0, "")
	if err := parse(flags, args); err != nil {
		return err
	}
	resumeSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "resume" {
			resumeSet = true
		}
	})
	if resumeSet && (!stack || resume <= 0 || preview || abort || noWait || title != "") {
		return errors.New("use land --stack --resume PR with a positive PR number and optionally -ref or -wait")
	}
	if stack && hotfix != "" {
		return errors.New("choose either --stack or --hotfix")
	}
	if (preview || abort) && !stack || preview && abort {
		return errors.New("use --dry-run or --abort with land --stack")
	}
	if limit < 0 || limit > 0 && noWait {
		return errors.New("-wait must be more than zero, and can't go with -no-wait")
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU()})
	if err != nil {
		return err
	}
	if resumeSet {
		return t.ResumeStack(ctx, ref, resume, limit, 3*time.Second)
	}
	if stack {
		return t.LandStack(ctx, ref, title, !noWait, preview, abort, limit, 3*time.Second)
	}
	if hotfix != "" { // it goes on top of what that stage runs, and trib brings it to ref later
		return t.LandHotfix(ctx, ref, hotfix, title, !noWait, limit, 3*time.Second)
	}
	return t.Land(ctx, ref, title, !noWait, limit, 3*time.Second)
}
