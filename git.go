package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Repo runs the real git program in a repository.
type Repo struct{ Dir string }

func (r Repo) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(stdout.String(), "\n"), nil
}

func openRepo(dir string) (Repo, error) {
	top, err := Repo{dir}.git("rev-parse", "--show-toplevel")
	return Repo{top}, err
}

func (r Repo) commit(ref string) (string, error) {
	return r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

func (r Repo) tree(commit string) (string, error) {
	return r.git("rev-parse", "--verify", commit+"^{tree}")
}

// tag returns what the tag ref holds and the commit it leads to. They differ
// only for annotated tags. Both are empty if the tag doesn't exist.
func (r Repo) tag(name string) (raw, commit string, err error) {
	ref := "refs/tags/" + name
	raw, err = r.git("for-each-ref", "--format=%(objectname)", ref)
	if err != nil || raw == "" {
		return "", "", err
	}
	commit, err = r.commit(ref)
	return raw, commit, err
}

// moveTag points the tag at commit, unless someone moved it from old first.
func (r Repo) moveTag(name, commit, old string) error {
	_, err := r.git("update-ref", "refs/tags/"+name, commit, old)
	return err
}

func (r Repo) config(tree string) (*Config, error) {
	data, err := r.git("cat-file", "blob", tree+":"+configFile)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", configFile, err)
	}
	return parseConfig([]byte(data))
}

// cleanEnv is the environment without the variables git sets for hooks and
// aliases, which would point a check's own git commands at the wrong repository.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX",
			"GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
		default:
			env = append(env, kv)
		}
	}
	return env
}
