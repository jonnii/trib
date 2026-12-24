package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

const (
	// again is how long to wait before starting a project's programs again, at first and at most.
	again, mostAgain = 2 * time.Second, time.Minute
	// steady is how long they have to run for the next wait to be a short one again.
	steady = 5 * time.Minute
	// leave is how long a program gets to stop by itself. trib watch finishes a landing first.
	leave = 30 * time.Second
)

// runner keeps the programs for a project running.
type runner struct {
	project Project
	cancel  context.CancelFunc
	done    chan struct{}

	mu         sync.Mutex
	page, work string // where they listen, or empty while they don't run
	problem    string // why they don't
}

func (r *runner) stop() {
	r.cancel()
	<-r.done
}

// at returns where the project's page and its queue for workers are.
func (r *runner) at() (page, work, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.page, r.work, r.problem
}

func (r *runner) set(page, work, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.page, r.work, r.problem = page, work, problem
}

// run starts a project's programs once those from before have stopped, because two watchers
// for one repository would get in each other's way.
func (h *Host) run(ctx context.Context, p Project, before *runner) *runner {
	ctx, cancel := context.WithCancel(ctx)
	r := &runner{project: p, cancel: cancel, done: make(chan struct{}), problem: "starting"}
	go func() {
		defer close(r.done)
		defer cancel()
		if before != nil {
			before.stop()
		}
		wait := again
		for ctx.Err() == nil {
			started := time.Now()
			err := h.once(ctx, r)
			if ctx.Err() != nil {
				return
			}
			r.set("", "", err.Error())
			fmt.Fprintf(h.out.of(p.Name), "%v\nstarting again in %s\n", err, wait)
			if time.Since(started) > steady {
				wait = again
			}
			select {
			case <-ctx.Done():
			case <-time.After(wait):
			}
			wait = min(2*wait, mostAgain)
		}
	}()
	return r
}

// once runs the programs until one of them stops, and then stops the other.
func (h *Host) once(ctx context.Context, r *runner) error {
	p := r.project
	l, err := h.logIn(ctx, p)
	if err != nil {
		return err
	}
	if err := h.get(ctx, p, l); err != nil {
		return err
	}
	page, err := freeAddress()
	if err != nil {
		return err
	}
	work, err := freeAddress()
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	watch := []string{"watch", "-workers", work, "-page", "http://" + page}
	if p.Landing {
		watch = append(watch, "-land", "-drain", "20s")
	}
	var wg sync.WaitGroup
	if l != nil {
		go h.renew(ctx, p, l)
	}
	for _, args := range [][]string{{"serve", "-hosted", "-addr", page}, watch} {
		cmd := exec.CommandContext(ctx, h.Program, args...)
		cmd.Dir, cmd.Env = h.clone(p.Name), h.environment(p, l)
		out := h.out.of(p.Name)
		cmd.Stdout, cmd.Stderr = out, out
		// It passes the signal on to its own programs, which would otherwise get it twice.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = leave
		if err := cmd.Start(); err != nil {
			stop(err)
			break
		}
		wg.Go(func() {
			err := cmd.Wait()
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // what it left behind
			stop(fmt.Errorf("trib %s stopped: %w", args[0], errors.Join(err, errors.New("it isn't meant to"))))
		})
	}
	r.set(page, work, "")
	wg.Wait()
	return context.Cause(ctx)
}

// freeAddress finds a port that nothing listens on. If something else takes it before the
// program does, the program stops and gets another one.
func freeAddress() (string, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer l.Close()
	return l.Addr().String(), nil
}

// lines writes the output of several programs a line at a time.
type lines struct {
	mu sync.Mutex
	to io.Writer
}

// of returns a writer that puts a project's name before each line.
func (l *lines) of(name string) io.Writer { return &named{lines: l, name: name} }

type named struct {
	*lines
	name string
	part []byte
}

func (n *named) Write(p []byte) (int, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.part = append(n.part, p...)
	for {
		line, rest, ok := bytes.Cut(n.part, []byte("\n"))
		if !ok {
			return len(p), nil
		}
		fmt.Fprintf(n.to, "%s | %s\n", n.name, line)
		n.part = rest
	}
}
