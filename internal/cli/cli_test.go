package cli

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/engine"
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
		"land -local":                   "flag provided but not defined",
		"start -local title":            "flag provided but not defined",
		"releases -local -ref topic":    "stage",
		"watch -local -ref topic -land": "needs a remote",
		"land --resume 1":               "--stack",
		"watch -lookahead":              "flag provided but not defined",
		"watch -ahead-min 0":            "-ahead-min",
		"watch -batch -1":               "-batch",
		"watch -parallel":               "flag provided but not defined",
		"watch -split-concurrency 0":    "-split-concurrency",
		"watch -split-concurrency 2":    "-land",
		"watch -ahead":                  "-workers",
		"watch -drain -1s":              "-drain",
		"help unknown":                  "unknown command",
		"commit -jobs 0":                "-jobs",
		"land --abort":                  "--stack",
		"watch -revert":                 "-land",
		"events -n -1":                  "-n",
		"promote":                       "stage",
		"releases":                      "stage",
		"releases -n 0 x":               "-n",
		"work -most -1":                 "-most",
		"drop extra":                    "unexpected argument",
		"adapter check":                 "forge github",
		"adapter check forge github -stage production": "only for deploy",
	} {
		var out strings.Builder
		if err := run(t.Context(), strings.Fields(args), &out); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want error containing %q", args, err, want)
		}
	}
}

func TestExitCode(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{nil, 0}, {flag.ErrHelp, 0},
		{errors.Join(engine.ErrWaiting, engine.ErrReturned), 1},
		{engine.ErrChecksFailed, 1}, {engine.ErrReturned, 1}, {engine.ErrRefused, 1}, {engine.ErrAdapter, 1},
		{errors.New("unknown command"), 2},
		{engine.ErrWaiting, 3}, {engine.ErrChecking, 3}, {engine.ErrPromoting, 3},
	} {
		if got := exitCode(tc.err); got != tc.want {
			t.Errorf("exitCode(%v) = %d, want %d", tc.err, got, tc.want)
		}
		if tc.err != nil {
			if got := exitCode(fmt.Errorf("command: %w", tc.err)); got != tc.want {
				t.Errorf("wrapped %v: got %d, want %d", tc.err, got, tc.want)
			}
		}
	}
}
