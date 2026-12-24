package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"runtime"

	"github.com/jonnii/trib/internal/engine"
)

func adapterCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	usage := errors.New("adapter needs check, a kind and a name, such as trib adapter check forge github; flags go last")
	if len(args) < 3 || args[0] != "check" {
		return usage
	}
	var ref, stage string
	var local bool
	flags.StringVar(&ref, "ref", "main", "")
	flags.StringVar(&stage, "stage", "", "")
	flags.BoolVar(&local, "local", false, "")
	if err := parse(flags, args[3:]); err != nil {
		return err
	}
	if stage != "" && args[1] != "deploy" {
		return errors.New("-stage is only for deploy")
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: local})
	if err != nil {
		return err
	}
	return t.CheckAdapter(ctx, args[1], args[2], ref, stage)
}
