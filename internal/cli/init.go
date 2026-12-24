package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/jonnii/trib/adapters/ci"
	"github.com/jonnii/trib/internal/setup"
)

func initCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var groups []string
	flags.Func("mise", "", func(value string) error {
		groups = append(groups, value)
		return nil
	})
	if err := parse(flags, args); err != nil {
		return err
	}
	top, err := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fmt.Errorf("trib init has to run in a git repository with a working copy: %w", err)
	}
	sources := ci.Sources
	if len(groups) > 0 {
		sources = []setup.Source{setup.Mise(groups)}
	}
	return setup.Init(strings.TrimSuffix(string(top), "\n"), os.Stdout, sources...)
}
