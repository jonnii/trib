package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// Job is one check to run against one commit.
type Job struct {
	Check   string
	Command string
	Commit  string
}

// Result is the answer to a job, and where the time went.
type Result struct {
	Passed bool
	Queue  time.Duration // waiting for somewhere to run
	Setup  time.Duration // preparing the files
	Run    time.Duration // the command itself
}

// Backend runs jobs somewhere. Run blocks until the job ends, writes the
// command's output to out as it arrives, and stops early if ctx is cancelled.
// An error means the backend couldn't get an answer, which is not the same as
// the check failing.
type Backend interface {
	Run(ctx context.Context, job Job, out io.Writer) (Result, error)
}

// Local runs each job on this machine, in its own clean checkout.
type Local struct {
	repo  Repo
	slots chan struct{}
}

func newLocal(repo Repo, parallel int) *Local {
	return &Local{repo: repo, slots: make(chan struct{}, parallel)}
}

func (l *Local) Run(ctx context.Context, job Job, out io.Writer) (res Result, err error) {
	start := time.Now()
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	case <-ctx.Done():
		return res, ctx.Err()
	}
	res.Queue = time.Since(start)

	start = time.Now()
	tmp, err := os.MkdirTemp("", "trib-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, "src-"+filepath.Base(tmp))
	// The repository's own hooks are for people's checkouts, not this one.
	add := exec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null",
		"worktree", "add", "--detach", dir, job.Commit)
	add.Dir, add.Env = l.repo.Dir, cleanEnv()
	if msg, err := add.CombinedOutput(); err != nil {
		return res, fmt.Errorf("checking out %s: %w\n%s", short(job.Commit), err, msg)
	}
	defer l.repo.git("worktree", "remove", "--force", dir)
	res.Setup = time.Since(start)

	start = time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-c", job.Command)
	cmd.Dir, cmd.Env = dir, cleanEnv()
	cmd.Stdout, cmd.Stderr = out, out
	// Run in a process group, so cancelling reaches everything the check started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return res, err
	}
	err = cmd.Wait()
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // anything left behind
	res.Run = time.Since(start)
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && !errors.Is(err, exec.ErrWaitDelay) {
		return res, err
	}
	res.Passed = cmd.ProcessState.Success()
	return res, nil
}
