// Command trib-merge-mergiraf has Mergiraf solve conflicts for trib. That merges code by
// its structure instead of its lines, so two changes to different parts of the same line
// can both stay.
//
// It needs mergiraf on the PATH, see https://mergiraf.org.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jonnii/trib/adapter"
)

func main() { adapter.Merge(merge) }

func merge(ctx context.Context, req adapter.MergeRequest) (a adapter.MergeAnswer, err error) {
	if _, err := exec.LookPath("mergiraf"); err != nil {
		return a, errors.New("mergiraf isn't installed on this machine")
	}
	for _, f := range req.Files {
		merged, ok, err := settle(ctx, f)
		if err != nil {
			return a, fmt.Errorf("%s: %w", f.Path, err)
		}
		if ok {
			a.Files = append(a.Files, adapter.MergedFile{Path: f.Path, Merged: &merged})
		}
	}
	return a, nil
}

// settle reports false if there are conflicts left.
func settle(ctx context.Context, f adapter.ConflictFile) (merged string, ok bool, err error) {
	dir, err := os.MkdirTemp("", "trib-merge-")
	if err != nil {
		return "", false, err
	}
	defer os.RemoveAll(dir)
	for name, text := range map[string]string{"base": f.Base, "ours": f.Ours, "theirs": f.Theirs} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return "", false, err
		}
	}
	cmd := exec.CommandContext(ctx, "mergiraf", "merge", "base", "ours", "theirs", "--output", "merged", "--path-name", f.Path)
	cmd.Dir = dir
	// It keeps a copy of each conflict that it solves, for people to review.
	cmd.Env = append(os.Environ(), "XDG_DATA_HOME="+dir)
	var said strings.Builder
	cmd.Stdout, cmd.Stderr = &said, &said
	var exit *exec.ExitError
	if err := cmd.Run(); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", false, nil
	} else if err != nil {
		return "", false, fmt.Errorf("%w: %s", err, strings.TrimSpace(said.String()))
	}
	data, err := os.ReadFile(filepath.Join(dir, "merged"))
	return string(data), err == nil, err
}
