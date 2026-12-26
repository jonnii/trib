package engine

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
	cfg "github.com/jonnii/trib/internal/config"
)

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
	begun bool          // only touched by Watch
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

// begin takes in what is there before this process does anything, so that whatever comes
// of its first round is news. That round can take minutes, and can mend main.
func (h *hooks) begin(ctx context.Context, branch, ref string, shared bool) {
	if h.begun {
		return
	}
	h.begun = true
	h.look(ctx, branch, ref, shared)
	<-h.idle // until it is done
	h.idle <- struct{}{}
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
			in := HookInput{Version: adapter.Version, Event: event, Repo: e.Repo, Branch: e.Branch, Break: b}
			if step, ok := config.Steps[name]; ok {
				h.startStep(ctx, name, step, e.Commit, in)
			} else {
				h.start(ctx, name, in)
			}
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
		case "leftovers":
			see("disproved", b.Stage+" "+b.Since.Format(time.RFC3339Nano), b)
		}
	}
	for _, st := range s.Stages {
		for _, f := range st.Flaky {
			see("flaky", st.Name+" "+string(f.Key), f.explain(st.Name, config))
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

// mostOfBreak is how long the break can be that a step gets in a variable. A system doesn't
// start programs with longer ones.
const mostOfBreak = 64 << 10

// startStep runs a step in the background, and again for as long as it says that it isn't done
// yet. It comes from the newest commit of the branch.
func (h *hooks) startStep(ctx context.Context, name string, step cfg.Step, commit string, in HookInput) {
	h.wg.Go(func() {
		about, err := json.Marshal(in)
		if err == nil && len(about) > mostOfBreak {
			short := in
			short.Break.Output, short.Break.Suspects = "", nil
			about, err = json.Marshal(short)
		}
		if err != nil || len(about) > mostOfBreak {
			about = nil // the rest still says what it is about
		}
		vars := []string{"TRIB_EVENT=" + in.Event, "TRIB_COMMIT=" + in.Break.Commit, "TRIB_STAGE=" + in.Break.Stage,
			"TRIB_BRANCH=" + in.Break.Branch, "TRIB_TITLE=" + in.Break.Title, "TRIB_CULPRIT=" + in.Break.Culprit,
			"TRIB_WHY=" + in.Break.Why, "TRIB_BREAK=" + string(about)}
		began := time.Now()
		limited, cancel := context.WithTimeout(ctx, step.Longest())
		defer cancel()
		for {
			select {
			case h.slots <- struct{}{}:
			case <-limited.Done():
				return
			}
			fmt.Fprintf(h.out, "%s: running the step %s\n", in.Event, name)
			_, err := h.runStep(limited, name, step, commit, vars, nil, func(string) {})
			<-h.slots
			if untold(err) == nil {
				return
			}
			pause(limited, min(max(time.Since(began)/10, notYetWait), notYetMost))
		}
	})
}
