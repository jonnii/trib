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

// askAdapter runs one of a project's adapters. trib.yaml only has its name: which
// program that is depends on the machine, because it can hold credentials that
// whoever changes trib.yaml shouldn't get. env is what this one gets besides that.
func (r Repo) askAdapter(ctx context.Context, program string, question, answer any, env ...string) error {
	input, err := json.Marshal(question)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, adapterTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program)
	cmd.Dir, cmd.Env = r.Dir, append(append(cleanEnv(), adapterEnv()...), env...)
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("%s isn't installed where trib watch runs", program)
		}
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("%s didn't answer within %s", program, adapterTimeout)
		}
		if said := strings.TrimSpace(stderr.String()); said != "" {
			return errors.New(tail(said))
		}
		return fmt.Errorf("%s: %w", program, err)
	}
	if err := json.Unmarshal(stdout.Bytes(), answer); err != nil {
		return fmt.Errorf("%s gave an answer that isn't right: %w", program, err)
	}
	return nil
}

// adapterEnv is the part of the environment that only adapters get.
func adapterEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool { return !strings.HasPrefix(kv, adapter.PrivatePrefix) })
}
