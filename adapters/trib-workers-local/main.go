// Command trib-workers-local starts and stops workers for trib on this machine, each as a
// process with a repository of its own. TRIB_ADAPTER_LOCAL_WORKER is the command for one,
// such as "trib work -for http://localhost:7338 -take fast=2".
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/jonnii/trib/adapter"
)

const commandVariable = adapter.PrivatePrefix + "LOCAL_WORKER"

func main() { adapter.Workers(workers) }

func workers(ctx context.Context, q adapter.WorkersRequest) (a adapter.WorkersAnswer, err error) {
	command := os.Getenv(commandVariable)
	if command == "" {
		return a, fmt.Errorf("set %s to the command for a worker, such as trib work -for http://localhost:7338", commandVariable)
	}
	out, err := exec.CommandContext(ctx, "git", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return a, fmt.Errorf("finding the repository: %w", err)
	}
	home := filepath.Join(strings.TrimSpace(string(out)), "trib-workers")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return a, err
	}
	// Two trib watch can ask at once while one replaces the other.
	lock, err := os.OpenFile(filepath.Join(home, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return a, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return a, err
	}

	// The first ones stay, so that the same repositories are used again.
	known, err := filepath.Glob(filepath.Join(home, "*.pid"))
	if err != nil {
		return a, err
	}
	for _, file := range known {
		n, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(file), ".pid"))
		if err != nil || n < q.Want {
			continue
		}
		if pid := running(ctx, file); pid > 0 {
			// It doesn't get to finish what it runs, because the next one uses the same directory.
			if err := syscall.Kill(pid, syscall.SIGINT); err != nil && !errors.Is(err, syscall.ESRCH) {
				return a, fmt.Errorf("stopping worker %d: %w", n, err)
			}
		}
		os.Remove(file)
	}
	for n := range q.Want {
		file := filepath.Join(home, fmt.Sprintf("%d.pid", n))
		if running(ctx, file) == 0 {
			if err := start(ctx, filepath.Join(home, strconv.Itoa(n)), file, command); err != nil {
				return a, fmt.Errorf("starting worker %d: %w", n, err)
			}
		}
		a.Have++
	}
	return a, nil
}

// start leaves a worker running after this process ends.
func start(ctx context.Context, dir, file, command string) error {
	if out, err := exec.CommandContext(ctx, "git", "init", "--quiet", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	log, err := os.Create(dir + ".log")
	if err != nil {
		return err
	}
	defer log.Close()
	cmd := exec.Command("sh", "-c", "exec "+command)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(fmt.Sprintf("%d %s", cmd.Process.Pid, started(ctx, cmd.Process.Pid))), 0o600)
}

// running returns the process that a file is about, or 0 if it has ended. The system can give
// its number to another one, so the file also has when it started.
func running(ctx context.Context, file string) int {
	data, _ := os.ReadFile(file)
	number, when, _ := strings.Cut(string(data), " ")
	pid, err := strconv.Atoi(number)
	if err != nil || when == "" || started(ctx, pid) != when {
		return 0
	}
	return pid
}

// started says when a process did, or nothing if there is none.
func started(ctx context.Context, pid int) string {
	out, _ := exec.CommandContext(ctx, "ps", "-o", "stat=,lstart=", "-p", strconv.Itoa(pid)).Output()
	state, when, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	if strings.HasPrefix(state, "Z") {
		return ""
	}
	return strings.TrimSpace(when)
}
