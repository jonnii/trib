package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jonnii/trib/adapter"
)

// hookEvents are what a hook can be for:
//
//	broken       a stage's checks started to fail
//	blamed       it is known which commit is to blame for that
//	mended       they pass again
//	stopped      nothing lands, because checks fail on a commit that passed before
//	started      that is over
//	taken-out    trib took a commit out, and somebody has to mend it
//	handed-back  work can't land as it is
var hookEvents = []string{"broken", "blamed", "mended", "stopped", "started", "taken-out", "handed-back"}

const (
	// hookTimeout is how long a hook may run.
	hookTimeout = time.Hour
	// hooksAtOnce is how many can run at the same time. The others wait.
	hooksAtOnce = 4
)

// HookInput is what a hook gets on its standard input.
type HookInput struct {
	Version int    `json:"version"`
	Event   string `json:"event"`
	Repo    string `json:"repo"`
	Branch  string `json:"branch"`
	Break   Break  `json:"break"` // as trib explain -json has it; for mended and started, as it last was
}

// hooks tells a project's own programs what happens. It looks at what trib explain
// would say, and at how that differs from the last time, so it knows no more than
// anyone else and never gets in the way of landing.
type hooks struct {
	*Trib
	wg    sync.WaitGroup
	slots chan struct{}
	idle  chan struct{} // holds a token unless a look is under way
	// The rest is only touched by whoever holds the token.
	known map[string]Break // what was there last time, by event and what it is about; nil at first
	said  string           // the last problem, so that it is only mentioned once
}

func newHooks(t *Trib) *hooks {
	// It is a Trib of its own, that only reads.
	h := &hooks{Trib: newTrib(t.repo, t.backend, t.out), slots: make(chan struct{}, hooksAtOnce), idle: make(chan struct{}, 1)}
	h.idle <- struct{}{}
	return h
}

// look starts the hooks for what is new, unless it is still busy with that.
func (h *hooks) look(ctx context.Context, branch, ref string, shared bool) {
	config, err := h.repo.config(ref)
	if err != nil {
		return // whoever needs the rest of it says so
	}
	select {
	case <-h.idle:
	default:
		return
	}
	if len(config.Hooks) == 0 {
		h.known = nil
		h.idle <- struct{}{}
		return
	}
	h.wg.Go(func() {
		defer func() { h.idle <- struct{}{} }()
		problem := ""
		if err := h.compare(ctx, config, branch, ref, shared); err != nil {
			problem = err.Error()
		}
		if problem != "" && problem != h.said && ctx.Err() == nil {
			fmt.Fprintf(h.out, "can't tell whether a hook has to run: %s\n", problem)
		}
		h.said = problem
	})
}

func (h *hooks) compare(ctx context.Context, config *Config, branch, ref string, shared bool) error {
	s, err := h.snapshot(branch, ref, shared)
	if err != nil {
		return err
	}
	e, err := h.explanation(s)
	if err != nil {
		return err
	}
	now := map[string]Break{}
	fire := func(event string, b Break) {
		if name := config.Hooks[event]; name != "" && h.known != nil {
			h.start(ctx, name, HookInput{Version: adapter.Version, Event: event, Repo: e.Repo, Branch: e.Branch, Break: b})
		}
	}
	see := func(event, about string, b Break) {
		key := event + " " + about
		now[key] = b
		if _, ok := h.known[key]; !ok {
			fire(event, b)
		}
	}
	for _, b := range e.Breaks {
		switch b.Kind {
		case "broken":
			began := b.Stage + " " + b.Since.Format(time.RFC3339Nano)
			see("broken", began, b)
			if b.Culprit != "" {
				see("blamed", began+" "+b.Culprit, b)
			}
		case "stopped":
			see("stopped", b.Since.Format(time.RFC3339Nano), b)
		case "taken-out", "handed-back":
			see(b.Kind, b.Commit, b)
		}
	}
	for key, b := range h.known {
		if _, still := now[key]; !still && strings.HasPrefix(key, "broken ") {
			fire("mended", b)
		} else if !still && strings.HasPrefix(key, "stopped ") {
			fire("started", b)
		}
	}
	h.known = now
	return nil
}

// start runs a hook in the background.
func (h *hooks) start(ctx context.Context, name string, in HookInput) {
	h.wg.Go(func() {
		select {
		case h.slots <- struct{}{}:
			defer func() { <-h.slots }()
		case <-ctx.Done():
			return
		}
		program := "trib-hook-" + name
		input, err := json.Marshal(in)
		if err != nil {
			fmt.Fprintf(h.out, "%s: %v\n", program, err)
			return
		}
		ctx, cancel := context.WithTimeout(ctx, hookTimeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, program)
		cmd.Dir, cmd.Env = h.repo.Dir, append(cleanEnv(), adapterEnv()...)
		cmd.Stdin = bytes.NewReader(input)
		var output bytes.Buffer
		cmd.Stdout, cmd.Stderr = &output, &output
		// Run in a process group, so cancelling reaches everything it started.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
		cmd.WaitDelay = 5 * time.Second
		fmt.Fprintf(h.out, "%s: running %s\n", in.Event, program)
		err = cmd.Run()
		how := "is done"
		switch {
		case errors.Is(err, exec.ErrNotFound):
			how = "isn't installed on this machine"
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			how = fmt.Sprintf("was stopped after %s", hookTimeout)
		case errors.Is(err, exec.ErrWaitDelay): // it left something running that holds on to its output
		case err != nil:
			how = "failed: " + err.Error()
		}
		fmt.Fprintf(h.out, "%s: %s %s\n%s", in.Event, program, how, tail(output.String()))
	})
}
