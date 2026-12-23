package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// maxRemembered is how much of the notes of passed checks is kept, newest last.
const maxRemembered = 64 << 10

// remembered returns the checks that passed in earlier runs of trib commit in this
// repository, and how long they took, by key. Those runs may have ended without a
// commit to carry the evidence, because another check failed or something stopped them.
func (r Repo) remembered() (map[string]time.Duration, error) {
	path, err := r.memory()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	found := map[string]time.Duration{}
	for _, e := range parseTrailers(string(data)) {
		found[e.key] = e.run
	}
	return found, nil
}

// remember notes that a check passed, as the trailer that a commit would have. The
// notes are in the repository's git directory, like the locks of kept checkouts.
func (r Repo) remember(trailer string) error {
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
	_, err = f.WriteString(trailer + "\n")
	return err
}

func (r Repo) memory() (string, error) {
	if dirs, ok := r.gitDirs(); ok {
		return filepath.Join(dirs[1], "trib", "passed"), nil
	}
	common, err := r.git("rev-parse", "--path-format=absolute", "--git-common-dir")
	return filepath.Join(common, "trib", "passed"), err
}
