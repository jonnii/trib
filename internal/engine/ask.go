package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/adapterexec"
)

// adapterTimeout is how long an adapter gets to answer. Landing waits for it.
const adapterTimeout = 30 * time.Second

// errNotInstalled comes after the name of a program.
var errNotInstalled = errors.New("isn't installed on this machine")

// runProgram runs an adapter. The simulator puts its own ones in here.
var runProgram = (*exec.Cmd).Run

// askAdapter runs one of a project's adapters. trib.yaml only has its name: which
// program that is depends on the machine, because it can hold credentials that
// whoever changes trib.yaml shouldn't get. env is what this one gets besides that.
func (r Repo) askAdapter(ctx context.Context, program string, question any, answer adapter.Answer, env ...string) error {
	return r.askSlowly(ctx, adapterTimeout, program, question, answer, env...)
}

// askSlowly is askAdapter for a question that can take longer.
func (r Repo) askSlowly(ctx context.Context, limit time.Duration, program string, question any, answer adapter.Answer, env ...string) error {
	return adapterexec.Ask(program, question, answer, func(input []byte) ([]byte, error) {
		return r.runAdapter(ctx, limit, program, input, append(adapterEnv(), env...))
	})
}

// runAdapter returns what an adapter prints, if it says that this is an answer. env is what
// it gets besides what any program here does.
func (r Repo) runAdapter(ctx context.Context, limit time.Duration, program string, input []byte, env []string) ([]byte, error) {
	command := adapterexec.Command{Program: program, Dir: r.Dir, Env: append(cleanEnv(), env...), Limit: limit}
	said, failure := command.Run(ctx, input, runProgram)
	if failure == nil {
		return said, nil
	}
	if errors.Is(failure.Err, exec.ErrNotFound) {
		return nil, fmt.Errorf("%s %w", program, errNotInstalled)
	}
	if failure.TimedOut {
		return nil, fmt.Errorf("%s didn't answer within %s", program, limit)
	}
	if failure.Stderr != "" {
		return nil, errors.New(tail(failure.Stderr))
	}
	return nil, fmt.Errorf("%s: %w", program, failure.Err)
}

// adapterEnv is the part of the environment that only adapters get.
func adapterEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return !strings.HasPrefix(kv, adapter.PrivatePrefix) })
}
