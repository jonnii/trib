package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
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
	input, err := json.Marshal(question)
	if err != nil {
		return err
	}
	said, err := r.runAdapter(ctx, limit, program, input, append(adapterEnv(), env...))
	if err != nil {
		return err
	}
	if err := adapter.Read(said, answer); err != nil {
		return fmt.Errorf("%s gave an answer that isn't right: %w", program, err)
	}
	return nil
}

// runAdapter returns what an adapter prints, if it says that this is an answer. env is what
// it gets besides what any program here does.
func (r Repo) runAdapter(ctx context.Context, limit time.Duration, program string, input []byte, env []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, program)
	cmd.Dir, cmd.Env = r.Dir, append(cleanEnv(), env...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := runProgram(cmd); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, fmt.Errorf("%s %w", program, errNotInstalled)
		}
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("%s didn't answer within %s", program, limit)
		}
		if said := strings.TrimSpace(stderr.String()); said != "" {
			return nil, errors.New(tail(said))
		}
		return nil, fmt.Errorf("%s: %w", program, err)
	}
	return stdout.Bytes(), nil
}

// adapterEnv is the part of the environment that only adapters get.
func adapterEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return !strings.HasPrefix(kv, adapter.PrivatePrefix) })
}
