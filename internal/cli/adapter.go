package cli

import (
	"context"
	"errors"
	"flag"
)

func adapterCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	usage := errors.New("adapter needs check, a kind and a name, such as trib adapter check forge github; flags go last")
	if len(args) < 3 || args[0] != "check" {
		return usage
	}
	var stage string
	repo := repositoryFlags(flags)
	flags.StringVar(&stage, "stage", "", "")
	if err := parse(flags, args[3:]); err != nil {
		return err
	}
	if stage != "" && args[1] != "deploy" {
		return errors.New("-stage is only for deploy")
	}
	t, err := repo.open()
	if err != nil {
		return err
	}
	return t.CheckAdapter(ctx, args[1], args[2], repo.ref, stage)
}
