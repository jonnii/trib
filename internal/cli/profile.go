package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/profile"
)

// profiled are the commands that go on for long enough to look into.
var profiled = []string{"watch", "work", "serve"}

func profileCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var of string
	var over time.Duration
	flags.StringVar(&of, "of", "watch", "")
	flags.DurationVar(&over, "for", 10*time.Second, "")
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("say which profile first: " + strings.Join(profile.Kinds(), ", "))
	}
	kind := args[0]
	if err := parse(flags, args[1:]); err != nil {
		return err
	}
	if !slices.Contains(profiled, of) {
		return fmt.Errorf("-of needs %s, not %q", strings.Join(profiled, ", "), of)
	}
	if info, err := os.Stdout.Stat(); kind != "goroutines" && err == nil && info.Mode()&os.ModeCharDevice != 0 {
		return fmt.Errorf("this isn't text, so send it to a file: trib profile %s > %s.out", strings.Join(args, " "), kind)
	}
	t, err := engine.Open(".", io.Discard, engine.Options{Jobs: 1})
	if err != nil {
		return err
	}
	socket, err := t.ProfileSocket(of)
	if err != nil {
		return err
	}
	if err := profile.Take(ctx, socket, kind, over, os.Stdout); err != nil {
		return fmt.Errorf("can't get it from a trib %s in this clone: %w", of, err)
	}
	return nil
}

// offerProfiles lets trib profile look into this command. It goes on without that if it has to.
func offerProfiles(t *engine.Trib, command string, out io.Writer) (stop func()) {
	socket, err := t.ProfileSocket(command)
	if err == nil {
		stop, err = profile.Offer(socket)
	}
	if err != nil {
		fmt.Fprintf(out, "trib profile won't work here: %v\n", err)
		return func() {}
	}
	return stop
}
