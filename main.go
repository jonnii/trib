// Command trib verifies commits and marks how far verification has got.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"
)

const usage = `trib verifies commits and marks how far verification has got.

  trib commit [-stage name] -m message   check the staged files, then commit
                                         them with the evidence attached
  trib run [-ref main] [-stage name]     check the newest commit, skipping what
                                         has evidence, and move the stage's tag
  trib status [-ref main]                show each stage's tag and what's missing

If there is a remote named origin, run and status use its branch and its tags,
and run pushes the tag it moves. Add -local to use only this repository.
Without -stage, trib uses the first stage in trib.yaml.
Exit status is 1 if a check failed, and 2 if trib couldn't get an answer.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:])
	switch {
	case err == nil:
	case errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errChecksFailed):
		fmt.Fprintln(os.Stderr, "trib:", err)
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "trib:", err)
		os.Exit(2)
	}
}

type messages []string

func (m *messages) String() string     { return "" }
func (m *messages) Set(s string) error { *m = append(*m, s); return nil }

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.Usage = func() { fmt.Fprint(flags.Output(), usage) }
	var ref, stage string
	var local bool
	var msgs messages
	switch args[0] {
	case "commit":
		flags.StringVar(&stage, "stage", "", "")
		flags.Var(&msgs, "m", "")
	case "run":
		flags.StringVar(&ref, "ref", "main", "")
		flags.StringVar(&stage, "stage", "", "")
		flags.BoolVar(&local, "local", false, "")
	case "status":
		flags.StringVar(&ref, "ref", "main", "")
		flags.BoolVar(&local, "local", false, "")
	default:
		return fmt.Errorf("unknown command %q, see trib help", args[0])
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}

	repo, err := openRepo(".")
	if err != nil {
		return err
	}
	t := &Trib{repo: repo, backend: newLocal(repo, runtime.NumCPU()), out: os.Stdout, local: local}
	switch args[0] {
	case "commit":
		if len(msgs) == 0 {
			return errors.New("commit needs a message, with -m")
		}
		var gitArgs []string
		for _, m := range msgs {
			gitArgs = append(gitArgs, "-m", m)
		}
		return t.Commit(ctx, stage, gitArgs)
	case "run":
		return t.Run(ctx, ref, stage)
	default:
		return t.Status(ref)
	}
}
