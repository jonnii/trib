package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"runtime"

	"github.com/jonnii/trib/internal/engine"
)

func landCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var resume int
	flags.IntVar(&resume, "resume", 0, "")
	var stack, preview, abort bool
	var ref, title, hotfix string
	wait := waitFlags(flags)
	flags.BoolVar(&stack, "stack", false, "")
	flags.BoolVar(&preview, "dry-run", false, "")
	flags.BoolVar(&abort, "abort", false, "")
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&hotfix, "hotfix", "", "")
	flags.StringVar(&title, "m", "", "")
	if err := parse(flags, args); err != nil {
		return err
	}
	resumeSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "resume" {
			resumeSet = true
		}
	})
	if resumeSet && (!stack || resume <= 0 || preview || abort || wait.NoWait || title != "") {
		return errors.New("use land --stack --resume PR with a positive PR number and optionally -ref or -wait")
	}
	if stack && hotfix != "" {
		return errors.New("choose either --stack or --hotfix")
	}
	if (preview || abort) && !stack || preview && abort {
		return errors.New("use --dry-run or --abort with land --stack")
	}
	if err := validateWait(wait); err != nil {
		return err
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU()})
	if err != nil {
		return err
	}
	if resumeSet {
		return t.ResumeStack(ctx, ref, resume, *wait)
	}
	if stack {
		action := engine.StackSubmit
		switch {
		case preview:
			action = engine.StackPreview
		case abort:
			action = engine.StackAbort
		}
		return t.LandStack(ctx, ref, title, action, *wait)
	}
	if hotfix != "" { // it goes on top of what that stage runs, and trib brings it to ref later
		return t.LandHotfix(ctx, ref, hotfix, title, *wait)
	}
	return t.Land(ctx, ref, title, *wait)
}
