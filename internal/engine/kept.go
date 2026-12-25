package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// kept is a checkout that stays on this machine between runs of one check, with
// whatever git ignores still in it. That is where build tools leave what they
// already know, and they only reuse it at the same path with files as old as before.
type kept struct {
	dir  string
	lock *os.File // held while in use; it says what last finished there
	asks string   // what is going to run there
	// fresh means that nothing from an earlier run is in it.
	fresh bool
}

// temp is where the check puts temporary files, on a worker.
func (k *kept) temp() string { return k.dir + ".tmp" }

// keep finds a checkout that no other run of the check is using, in this process
// or any other, and gives it a commit's files. The locks are in the repository, out
// of reach of the account that checks run as.
func (l *Local) keep(ctx context.Context, job Job) (*kept, error) {
	common, locks, err := l.keeping()
	if err != nil {
		return nil, err
	}
	var cache string
	if l.as != nil {
		cache = filepath.Join(l.as.home, ".cache")
	} else if cache, err = os.UserCacheDir(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(locks, 0o755); err != nil {
		return nil, err
	}
	home := filepath.Join(cache, "trib", fmt.Sprintf("%x", sha256.Sum256([]byte(common)))[:12])
	for n := 0; ; n++ {
		name := fmt.Sprintf("%s-%d", job.Check, n)
		lock, err := os.OpenFile(filepath.Join(locks, name), os.O_RDWR|os.O_CREATE, 0o644)
		if err != nil {
			return nil, err
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			lock.Close()
			continue
		}
		k := &kept{dir: filepath.Join(home, name), lock: lock, asks: Check{Run: job.Command, Files: job.Files, Env: job.Env}.Asks() + job.Since}
		if err == nil {
			err = l.prepare(ctx, k, job.Commit, common)
		}
		if err != nil {
			k.release(false)
			return nil, err
		}
		return k, nil
	}
}

// keeping returns the directory that worktrees of the repository share, and the one
// in it that holds the locks.
func (l *Local) keeping() (common, locks string, err error) {
	dirs, ok := l.repo.gitDirs()
	if !ok {
		return "", "", fmt.Errorf("can't find the git directory of %s", l.repo.Dir)
	}
	return dirs.Common, filepath.Join(dirs.Common, "trib", "kept"), nil
}

// forget makes the next run of a check in each of its kept checkouts start from
// nothing. It leaves out any that are in use.
func (l *Local) forget(check CheckName) error {
	_, locks, err := l.keeping()
	if err != nil {
		return err
	}
	for n := 0; ; n++ {
		lock, err := os.OpenFile(filepath.Join(locks, fmt.Sprintf("%s-%d", check, n)), os.O_RDWR, 0)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			err = lock.Truncate(0)
		} else if errors.Is(err, syscall.EWOULDBLOCK) {
			err = nil
		}
		lock.Close()
		if err != nil {
			return err
		}
	}
}

// release lets others use the checkout. If it isn't reusable, the next one to use it
// starts from nothing.
func (k *kept) release(reusable bool) {
	if reusable {
		k.lock.WriteAt([]byte(k.asks), 0)
	}
	// Closing isn't enough while a program that is just being started still has a copy.
	syscall.Flock(int(k.lock.Fd()), syscall.LOCK_UN)
	k.lock.Close()
}

// prepareKept makes the files in a kept checkout those of a commit, and touches
// only the ones that differ. The checkout is a repository of its own that borrows
// the real one's objects, so a check can't use it to change the real one. All of it
// runs as whoever runs the checks: git obeys the configuration it finds, and a check
// could have left some.
const prepareKept = `set -e
dir=$1 fresh=$2 commit=$3 common=$4 url=$5 temp=$6
if [ -n "$temp" ]; then rm -rf "$temp"; mkdir -p "$temp"; fi
if [ "$fresh" = true ]; then
	rm -rf "$dir"
	mkdir -p "$dir"
	GIT_DEFAULT_REF_FORMAT=files git init --quiet --template= "$dir"
fi
cd "$dir"
rm -rf .git/refs .git/shallow
mkdir -p .git/refs .git/objects/info
cat >.git/packed-refs
echo "$common/objects" >.git/objects/info/alternates
if [ -f "$common/shallow" ]; then cp "$common/shallow" .git/shallow; fi
echo "$commit" >.git/HEAD
if [ -n "$url" ]; then git config remote.origin.url "$url"; fi
git -c core.hooksPath=/dev/null reset --quiet --hard
if [ "$fresh" = false ]; then git -c core.hooksPath=/dev/null clean -ffdq; fi
`

func (l *Local) prepare(ctx context.Context, k *kept, commit, common string) error {
	last, err := io.ReadAll(k.lock)
	if err != nil {
		return err
	}
	k.fresh = string(last) != k.asks
	// Until the command finishes, nothing in there is worth keeping. If this process
	// dies, the next one finds the file empty.
	if err := k.lock.Truncate(0); err != nil {
		return err
	}
	refs, err := l.repo.listRefs("refs/heads", "refs/tags", "refs/remotes")
	if err != nil {
		return err
	}
	url, _ := l.repo.git("config", "--get", "remote."+remoteName+".url") // there may be none
	temp := ""                                                           // it stays the same, because build tools can take a new one for a change
	if l.numbers != nil {
		temp = k.temp()
	}
	var out bytes.Buffer
	cmd := l.command(ctx, "/", &out, "sh", "-c", prepareKept, "sh", k.dir, fmt.Sprint(k.fresh), commit, common, url, temp)
	cmd.Stdin = strings.NewReader(refs)
	if _, err := finish(ctx, cmd); err != nil {
		return fmt.Errorf("preparing %s: %w\n%s", k.dir, err, out.Bytes())
	}
	return nil
}
