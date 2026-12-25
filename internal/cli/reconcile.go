package cli

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/jonnii/trib/internal/engine"
)

func reconcileCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	ref := flags.String("ref", "main", "")
	asJSON := flags.Bool("json", false, "")
	local := flags.Bool("local", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	t, err := engine.Open(".", os.Stdout, engine.Options{Local: *local})
	if err != nil {
		return err
	}
	rows, err := t.Reconcile(ctx, *ref, flags.Args())
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(os.Stdout, rows)
	}
	for _, row := range rows {
		fmt.Printf("%-12s %s %s\n", row.State, short(row.SHA), row.Branch)
		if row.Why != "" {
			fmt.Println("  " + row.Why)
		}
		if row.Next != "" {
			fmt.Println("  " + row.Next)
		}
	}
	return nil
}
