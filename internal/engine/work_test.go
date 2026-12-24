package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jonnii/trib/internal/config"
)

func TestWorkerMeasurements(t *testing.T) {
	for stat, want := range map[string]time.Duration{"": -1, "throttled_usec invalid": -1, "nr_throttled 10\nthrottled_usec 1234\n": 1234 * time.Microsecond} {
		if got := throttleTime(stat); got != want {
			t.Fatalf("%q gave %s, want %s", stat, got, want)
		}
	}
	f := newFixture(t)
	w := &workshop{Trib: f.Trib}
	first := w.measure(&SentJob{})
	second := w.measure(&SentJob{})
	second()
	first()
	w.measure(&SentJob{})()
	if got := f.said(); strings.Count(got, "peak jobs 2") != 2 || strings.Count(got, "peak jobs 1") != 1 {
		t.Fatal(got)
	}
}

// A machine can run checks through a command that gives them its tools. The evidence is the
// same as without.
func TestChecksRunThroughACommand(t *testing.T) {
	f := newFixture(t)
	local := f.backend.(*Local)
	local.with = []string{"env", "TOOLS=here"}
	var out bytes.Buffer
	res, err := local.Run(t.Context(), Job{Check: "tools", Commit: f.git("rev-parse", "HEAD"), Command: `test "$TOOLS" = here`}, &out)
	if err != nil || !res.Passed {
		t.Fatalf("%+v, %v: %s", res, err, &out)
	}
}

func TestMiseChecksOnWorkers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mise"), []byte(`#!/bin/sh
set -eu
test "$MISE_TRUSTED_CONFIG_PATHS" = "$(pwd -P)"
test -f mise.toml
test "$1 $2" = "run --force"
echo "$3"
case "$3" in
  web:install) touch installed ;;
  check:web) test -f installed ;;
  fail) exit 1 ;;
  *) exit 2 ;;
esac
`), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	f, _ := shareFixture(t, newSerialFixture(t))
	f.write("mise.toml", "[tasks]\n")
	f.commit("add mise tasks")
	c, err := config.Parse([]byte(`checks:
  web: {mise: ['web:install', 'check:web'], env: []}
  broken: {mise: [fail, 'check:web']}
stages: [{name: fast, checks: [web, broken]}]`))
	if err != nil {
		t.Fatal(err)
	}
	local := f.backend.(*Local)
	local.with = []string{"mise", "exec", "--"}
	run := func(b Backend, name, want string, pass bool) {
		t.Helper()
		check := c.Checks[name]
		job := f.unpushed(check.Run, "fast")
		job.Env = check.Env
		var out bytes.Buffer
		res, err := b.Run(t.Context(), job, &out)
		if err != nil || res.Passed != pass || out.String() != want {
			t.Fatalf("%+v, %v: %q", res, err, out.String())
		}
	}
	run(local, "web", "web:install\ncheck:web\n", true)
	run(local, "broken", "fail\n", false)
	// Use a custom wrapper that fails before mise runs.
	local.with = []string{"false"}
	run(local, "web", "", false)
	p, address := pooled(t, f)
	worker(t, f, address, "fast=1", 1)
	run(p, "web", "web:install\ncheck:web\n", true)
}
