package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"sync"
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
	trees *sync.Mutex // git can't add a checkout while it removes the last one
	as    *account    // who checks run as, or nil for the current user
}

func newLocal(repo Repo, parallel int) *Local {
	return &Local{repo: repo, slots: make(chan struct{}, parallel), trees: new(sync.Mutex)}
}

// apart returns a backend that runs as many jobs as this one does, without
// competing with it for a slot. Other kinds of backend are shared.
func apart(b Backend) Backend {
	l, ok := b.(*Local)
	if !ok {
		return b
	}
	other := *l
	other.slots = make(chan struct{}, cap(l.slots))
	return &other
}

// account is a user to run checks as. Checks run whatever has been committed, so
// this keeps them away from the credentials trib pushes with. It needs root.
type account struct {
	name, home string
	uid, gid   int
}

func lookupAccount(name string) (*account, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return nil, err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return nil, err
	}
	gid, err := strconv.Atoi(u.Gid)
	if err != nil {
		return nil, err
	}
	return &account{u.Username, u.HomeDir, uid, gid}, nil
}

// give hands a directory over to the account. The directory itself goes last:
// until then nothing else running as the account can get in and swap a file for
// a link to something it shouldn't own.
func (a *account) give(dir string) error {
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil || path == dir {
			return err
		}
		return os.Lchown(path, a.uid, a.gid)
	})
	if err != nil {
		return err
	}
	return os.Lchown(dir, a.uid, a.gid)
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
	l.trees.Lock()
	msg, err := add.CombinedOutput()
	l.trees.Unlock()
	if err != nil {
		return res, fmt.Errorf("checking out %s: %w\n%s", short(job.Commit), err, msg)
	}
	defer func() {
		l.trees.Lock()
		defer l.trees.Unlock()
		l.repo.git("worktree", "remove", "--force", dir)
	}()
	if l.as != nil {
		if err := l.as.give(tmp); err != nil {
			return res, err
		}
	}
	res.Setup = time.Since(start)

	start = time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-c", job.Command)
	cmd.Dir, cmd.Env = dir, cleanEnv()
	cmd.Stdout, cmd.Stderr = out, out
	// Run in a process group, so cancelling reaches everything the check started.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if l.as != nil {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(l.as.uid), Gid: uint32(l.as.gid)}
		cmd.Env = append(cmd.Env, "HOME="+l.as.home, "USER="+l.as.name, "LOGNAME="+l.as.name)
	}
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
