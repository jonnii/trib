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
	if err := parse(flags, args); err != nil {
		return err
	}
	top, err := exec.CommandContext(ctx, "git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return fmt.Errorf("trib init has to run in a git repository with a working copy: %w", err)
	}
	return setup.Init(strings.TrimSuffix(string(top), "\n"), os.Stdout, ci.Sources...)
}
