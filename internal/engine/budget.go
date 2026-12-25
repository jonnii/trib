package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The per-command -jobs limit still applies. These slots are shared by all
// local commits and verifies of this user, even in unrelated repositories.
type checkBudget struct {
	dir     string
	slots   int
	reserve uint64
}

func localBudget() (*checkBudget, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	b := &checkBudget{filepath.Join(base, "trib", "checks"), 4, 10 << 30}
	if value := os.Getenv("TRIB_LOCAL_JOBS"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("TRIB_LOCAL_JOBS must be a positive integer")
		}
		b.slots = n
	}
	return b, nil
}

// Never unlink a slot file. Other processes may already have it open.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, err
	}
	return f, nil
}

func (b *checkBudget) acquire(ctx context.Context) (*os.File, error) {
	if err := os.MkdirAll(b.dir, 0700); err != nil {
		return nil, err
	}
	var waiting *os.File
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for i := range b.slots {
			f, err := tryLock(filepath.Join(b.dir, "slot-"+strconv.Itoa(i)))
			if err != nil || f != nil {
				return f, err
			}
		}
		if waiting == nil {
			f, err := os.CreateTemp(b.dir, "waiting-")
			if err != nil {
				return nil, err
			}
			waiting = f
			defer f.Close()
			defer os.Remove(f.Name())
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
				return nil, err
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// On smaller volumes (including tmpfs) leave ten percent free.
func (b *checkBudget) space(paths ...string) error {
	for _, path := range paths {
		var s syscall.Statfs_t
		if err := syscall.Statfs(path, &s); err != nil {
			return fmt.Errorf("checking free space on %s: %w", path, err)
		}
		free := uint64(s.Bavail) * uint64(s.Bsize)
		need := min(b.reserve, uint64(s.Blocks)*uint64(s.Bsize)/10)
		if err := checkSpace(path, free, need); err != nil {
			return err
		}
	}
	return nil
}

func checkSpace(path string, free, need uint64) error {
	if free < need {
		return fmt.Errorf("local check stopped: %s has %d MiB free, need %d MiB", path, free>>20, need>>20)
	}
	return nil
}

// A slot owns its scratch directory until its lock is released. Reclaim
// anything left by an interrupted run before admitting the next check.
func (b *checkBudget) scratch(slot *os.File) (string, error) {
	root := filepath.Join(os.TempDir(), fmt.Sprintf("trib-checks-%d-%.8x", os.Getuid(), sha256.Sum256([]byte(b.dir))))
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return "", fmt.Errorf("unsafe check directory %s", root)
	}
	dir := filepath.Join(root, filepath.Base(slot.Name()))
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	return dir, os.Mkdir(dir, 0700)
}

// LocalChecks reports live locks only. A crash may leave an unlocked file.
func LocalChecks() string {
	b, err := localBudget()
	if err != nil {
		return err.Error()
	}
	entries, err := os.ReadDir(b.dir)
	if err != nil {
		return ""
	}
	var running, waiting int
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		f, err := os.Open(filepath.Join(b.dir, e.Name()))
		if err != nil {
			continue
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			if strings.HasPrefix(e.Name(), "slot-") {
				running++
			} else if strings.HasPrefix(e.Name(), "waiting-") {
				waiting++
			}
		}
	}
	if running+waiting == 0 {
		return ""
	}
	return fmt.Sprintf("local checks across worktrees: %d of %d running, %d waiting", running, b.slots, waiting)
}
