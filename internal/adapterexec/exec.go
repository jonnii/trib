// Package adapterexec runs an adapter process with the environment its caller provides.
package adapterexec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
)

// Ask encodes a question and checks the adapter's answer.
func Ask(name string, question any, answer adapter.Answer, run func([]byte) ([]byte, error)) error {
	input, err := json.Marshal(question)
	if err != nil {
		return err
	}
	output, err := run(input)
	if err != nil {
		return err
	}
	if err := adapter.Read(output, answer); err != nil {
		return fmt.Errorf("%s gave an answer that isn't right: %w", name, err)
	}
	return nil
}

// Command describes the adapter and the environment chosen by the caller.
type Command struct {
	Program string
	Dir     string
	Env     []string
	Limit   time.Duration
}

// Failure preserves the details the caller uses to report a failed run.
type Failure struct {
	Err      error
	Stderr   string
	TimedOut bool
}

// Run sends input to the adapter and returns its stdout. The engine supplies
// its own process runner in simulations.
func (c Command) Run(ctx context.Context, input []byte, run func(*exec.Cmd) error) ([]byte, *Failure) {
	ctx, cancel := context.WithTimeout(ctx, c.Limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.Program)
	cmd.Dir, cmd.Env, cmd.WaitDelay = c.Dir, c.Env, time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), &stdout, &stderr
	if err := run(cmd); err != nil {
		return nil, &Failure{Err: err, Stderr: strings.TrimSpace(stderr.String()), TimedOut: ctx.Err() == context.DeadlineExceeded}
	}
	return stdout.Bytes(), nil
}
