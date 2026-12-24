package cli

import (
	"strings"
	"testing"
)

func TestCommandHelp(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, cmd := range commands {
		for _, args := range [][]string{{"help", cmd.name}, {cmd.name, "--help"}, {cmd.name, "-h"}} {
			var out strings.Builder
			if err := run(t.Context(), args, &out); err != nil {
				t.Fatalf("%v: %v", args, err)
			}
			if !strings.HasPrefix(out.String(), "  trib "+cmd.name+" ") || strings.Count(out.String(), "  trib ") != 1 {
				t.Errorf("%v: unexpected help %q", args, out.String())
			}
		}
	}
}

func TestCommandValidation(t *testing.T) {
	t.Chdir(t.TempDir())
	for args, want := range map[string]string{
		"land --resume 1":  "--stack",
		"watch -lookahead": "-workers",
		"watch -ahead":     "-workers",
		"watch -drain -1s": "-drain",
		"help unknown":     "unknown command",
		"commit -jobs 0":   "-jobs",
		"land --abort":     "--stack",
		"watch -revert":    "-land",
		"events -n -1":     "-n",
		"promote":          "stage",
		"work -most -1":    "-most",
		"drop extra":       "unexpected argument",
		"adapter check":    "forge github",
		"adapter check forge github -stage production": "only for deploy",
	} {
		var out strings.Builder
		if err := run(t.Context(), strings.Fields(args), &out); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want error containing %q", args, err, want)
		}
	}
}
