package git

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Directories separates worktree-specific Git files such as HEAD from
// the objects, configuration and refs shared by linked worktrees.
type Directories struct {
	Worktree string
	Common   string
}

// Directories asks Git for nonstandard layouts, including linked worktrees.
func (r Repository) Directories(ctx context.Context) (Directories, bool) {
	if dir := r.plainGitDir(); dir != "" {
		return Directories{Worktree: dir, Common: dir}, true
	}
	out, err := r.Run(ctx, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir")
	own, common, ok := strings.Cut(out, "\n")
	if err != nil || !ok || own == "" || common == "" || strings.Contains(common, "\n") {
		return Directories{}, false
	}
	return Directories{Worktree: own, Common: common}, true
}

// Shared returns a file in the common Git directory. A missing file
// counts as empty. Other read failures require a fallback to Git.
func (d Directories) Shared(name string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(d.Common, name))
	return string(data), err == nil || errors.Is(err, fs.ErrNotExist)
}

// plainGitDir returns the git directory if it is where git looks first, which is .git, or
// the directory itself in a bare repository. Otherwise it is empty.
func (r Repository) plainGitDir() string {
	if os.Getenv("GIT_DIR") != "" || os.Getenv("GIT_COMMON_DIR") != "" || !filepath.IsAbs(r.Dir) {
		return ""
	}
	dir := filepath.Join(r.Dir, ".git")
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		dir = r.Dir
	}
	for _, name := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return ""
		}
	}
	return dir
}
