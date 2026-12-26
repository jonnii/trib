package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
)

func reconcileCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	repo := repositoryFlags(flags)
	asJSON := flags.Bool("json", false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	reader, err := repo.reader()
	if err != nil {
		return err
	}
	rows, err := reader.Reconcile(ctx, repo.ref, flags.Args())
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
