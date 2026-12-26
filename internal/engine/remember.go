package engine

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// maxRemembered is how much of the notes of passed checks is kept, newest last.
const maxRemembered = 64 << 10

// remembered returns the checks that passed in earlier runs of trib commit in this
// repository, and how long they took, by key. Those runs may have ended without a
// commit to carry the evidence, because another check failed or something stopped them.
//
// It also returns the checks that failed, by key.
func (r Repo) remembered() (checkHistory, error) {
	path, err := r.memory()
	if err != nil {
		return checkHistory{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return checkHistory{}, err
	}
	var history checkHistory
	for _, e := range parseTrailers(string(data)) {
		history.recordPass(e.key, pastPass{e.run, e.on, e.muted})
	}
	for line := range strings.Lines(string(data)) {
		if key, ok := strings.CutPrefix(strings.TrimSpace(line), failedNote); ok {
			history.recordFailure(plannedCheck{key: EvidenceKey(key)}, "")
		}
	}
	return history, nil
}

// failedNote is in front of the key of a check that failed. It never gets into a commit.
const failedNote = "failed key="

// remember notes that a check passed, as the trailer that a commit would have, or that it failed. The
// notes are in the repository's git directory, like the locks of kept checkouts.
func (r Repo) remember(note string) error {
	path, err := r.memory()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	// Several commits can be under way in worktrees of the repository.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(data) > maxRemembered {
		data = data[len(data)-maxRemembered/2:]
		if _, rest, ok := bytes.Cut(data, []byte("\n")); ok {
			data = rest
		}
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
	}
	_, err = f.WriteString(note + "\n")
	return err
}

func (r Repo) memory() (string, error) { return r.ownFile("passed") }

// ownFile is where trib keeps something about a repository, beside what git has there.
func (r Repo) ownFile(name string) (string, error) {
	if dirs, ok := r.gitDirs(); ok {
		return filepath.Join(dirs.Common, "trib", name), nil
	}
	common, err := r.git("rev-parse", "--path-format=absolute", "--git-common-dir")
	return filepath.Join(common, "trib", name), err
}

// ProfileSocket is where the trib watch, work or serve in a repository offers its profiles.
func (t *Trib) ProfileSocket(command string) (string, error) {
	return t.repo.ownFile(command + ".sock")
}

// claimCheck serializes local commits with the same evidence key until
// the winner records its answer. A bounded set of locks avoids leaving a
// file per version. Collisions only delay a check: reuse needs the full key.
func (r Repo) claimCheck(ctx context.Context, key EvidenceKey) (*os.File, error) {
	path, err := r.memory()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(filepath.Dir(path), "inflight")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	name := filepath.Join(dir, string(key[:3]))
	for {
		f, err := tryLock(name)
		if err != nil || f != nil {
			return f, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
