package engine

import (
	"bytes"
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
func (r Repo) remembered() (passed map[string]time.Duration, failed map[string]failures, err error) {
	path, err := r.memory()
	if err != nil {
		return nil, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}
	passed, failed = map[string]time.Duration{}, map[string]failures{}
	for _, e := range parseTrailers(string(data)) {
		passed[e.key] = e.run
	}
	for line := range strings.Lines(string(data)) {
		if key, ok := strings.CutPrefix(strings.TrimSpace(line), failedNote); ok {
			failed[key] = failures{count: failed[key].count + 1}
		}
	}
	return passed, failed, nil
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

func (r Repo) memory() (string, error) {
	if dirs, ok := r.gitDirs(); ok {
		return filepath.Join(dirs[1], "trib", "passed"), nil
	}
	common, err := r.git("rev-parse", "--path-format=absolute", "--git-common-dir")
	return filepath.Join(common, "trib", "passed"), err
}
