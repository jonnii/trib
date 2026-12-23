package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
)

// Repo runs the real git program in a repository.
type Repo struct{ Dir string }

func (r Repo) git(args ...string) (string, error) {
	return r.gitContext(context.Background(), args...)
}

// remoteGit is git for commands that use the network, which can hang.
func (r Repo) remoteGit(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return r.gitContext(ctx, args...)
}

func (r Repo) gitContext(ctx context.Context, args ...string) (string, error) {
	return r.gitInput(ctx, "", args...)
}

// gitInput is git for commands that read something. Some print an answer even when
// they fail, so it returns the output either way.
func (r Repo) gitInput(ctx context.Context, input string, args ...string) (string, error) {
	return r.gitEnv(ctx, nil, input, args...)
}

func (r Repo) gitEnv(ctx context.Context, env []string, input string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.Dir
	if env != nil {
		cmd.Env = append(os.Environ(), env...)
	}
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second // git's helpers can outlive it and hold its output open
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("git %s: %w\n%s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(stdout.String(), "\n"), err
}

// answers holds what git said about commits and trees that were named by their full
// ids. Those never change, and Watch asks about the same few over and over.
var answers struct {
	mu    sync.Mutex
	known map[string]string // by directory and arguments
	size  int
}

// maxAnswers is how many bytes of answers are kept.
const maxAnswers = 8 << 20

// gitAbout is git for commands whose answer only depends on some revisions. If those are
// all full ids, it runs git once.
func (r Repo) gitAbout(revisions []string, args ...string) (string, error) {
	for _, rev := range revisions {
		if !isID(rev) {
			return r.git(args...)
		}
	}
	key := r.Dir + "\x00" + strings.Join(args, "\x00")
	answers.mu.Lock()
	out, ok := answers.known[key]
	answers.mu.Unlock()
	if ok {
		return out, nil
	}
	out, err := r.git(args...)
	if err != nil {
		return out, err // what is missing now may be there after the next fetch
	}
	answers.mu.Lock()
	defer answers.mu.Unlock()
	if answers.known == nil || answers.size+len(key)+len(out) > maxAnswers {
		answers.known, answers.size = map[string]string{}, 0
	}
	if _, ok := answers.known[key]; !ok {
		answers.known[key] = out
		answers.size += len(key) + len(out)
	}
	return out, nil
}

// isID says whether a revision is the full id of an object, rather than a name that can
// come to mean another one.
func isID(rev string) bool {
	return (len(rev) == 40 || len(rev) == 64) && strings.Trim(rev, "0123456789abcdef") == ""
}

func openRepo(dir string) (Repo, error) {
	top, err := Repo{dir}.git("rev-parse", "--show-toplevel")
	return Repo{top}, err
}

func (r Repo) commit(ref string) (string, error) {
	return r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

func (r Repo) tree(commit string) (string, error) {
	return r.gitAbout([]string{commit}, "rev-parse", "--verify", commit+"^{tree}")
}

// tag returns what the tag ref holds and the commit it leads to. They differ
// only for annotated tags. Both are empty if the tag doesn't exist.
func (r Repo) tag(name string) (raw, commit string, err error) {
	ref := "refs/tags/" + name
	out, err := r.git("for-each-ref", "--format=%(objectname) %(objecttype)", ref)
	if err != nil || out == "" {
		return "", "", err
	}
	raw, kind, _ := strings.Cut(out, " ")
	if kind == "commit" {
		return raw, raw, nil
	}
	commit, err = r.commit(ref)
	return raw, commit, err
}

// moveTag points the tag at commit, unless someone moved it from old first.
func (r Repo) moveTag(name, commit, old string) error {
	_, err := r.git("update-ref", "refs/tags/"+name, commit, old)
	return err
}

// count returns how many commits lead to a commit from another, or from the start
// of history if from is empty. A merged branch counts as one commit.
func (r Repo) count(from, to string) (n int, err error) {
	span, ends := to, []string{to}
	if from != "" {
		span, ends = from+".."+to, []string{from, to}
	}
	out, err := r.gitAbout(ends, "rev-list", "--count", "--first-parent", span)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

const remoteName = "origin"

func (r Repo) hasRemote() (bool, error) {
	out, err := r.git("remote")
	return slices.Contains(strings.Fields(out), remoteName), err
}

// refLocks holds a lock for each repository, by directory. Two git commands that
// update the same ref at once can make each other fail.
var refLocks sync.Map

func (r Repo) lockRefs() (unlock func()) {
	lock, _ := refLocks.LoadOrStore(r.Dir, new(sync.Mutex))
	lock.(*sync.Mutex).Lock()
	return lock.(*sync.Mutex).Unlock
}

// fetch updates the remote's branch and makes the local tags, progress reports and copies of its branches match the remote's. It has to force the tags,
// because git otherwise refuses to move a tag it already has.
func (r Repo) fetch(ctx context.Context, branch string) error {
	defer r.lockRefs()()
	_, err := r.remoteGit(ctx, "fetch", "--quiet", "--no-tags", "--prune", remoteName,
		"+refs/heads/"+branch+":refs/remotes/"+remoteName+"/"+branch,
		"+refs/tags/confidence/*:refs/tags/confidence/*",
		"+refs/tags/env/*:refs/tags/env/*",
		"+"+liveRefs+"*:"+liveRefs+"*",
		"+"+queueRefs+"*:"+queueRefs+"*",
		"+refs/heads/*:"+branchRefs+"*")
	return err
}

// pushTag points the remote's tag at commit, unless someone moved it from old
// first. An empty old means the tag must not exist yet.
func (r Repo) pushTag(ctx context.Context, name, commit, old string) error {
	ref := "refs/tags/" + name
	_, err := r.remoteGit(ctx, "push", "--quiet", "--no-verify",
		"--force-with-lease="+ref+":"+old, remoteName, commit+":"+ref)
	return err
}

func (r Repo) config(tree string) (*Config, error) {
	data, err := r.gitAbout([]string{tree}, "cat-file", "blob", tree+":"+configFile)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", configFile, err)
	}
	return parseConfig([]byte(data))
}

// cleanEnv is the environment without the variables git sets for hooks and
// aliases, which would point a check's own git commands at the wrong repository. It
// also leaves out what only adapters should see.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX",
			"GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES":
		default:
			if strings.HasPrefix(name, adapter.PrivatePrefix) {
				continue
			}
			env = append(env, kv)
		}
	}
	return env
}

// usualEnv is what a check gets even if it declares its variables: who and where it is,
// how to find programs, and how to reach the network from here.
var usualEnv = []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TMPDIR", "TZ", "TERM", "LANG", "LC_ALL", "LC_CTYPE",
	"XDG_CACHE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS"}

// onlyEnv keeps the usual variables and the named ones.
func onlyEnv(env, names []string) []string {
	return slices.DeleteFunc(env, func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return !slices.Contains(usualEnv, name) && !slices.Contains(names, name)
	})
}
