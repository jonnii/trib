package engine

import (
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
	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/git"
)

// Repo runs the real git program in a repository.
type Repo struct {
	Dir  string
	view *refs // only while building a read-only status snapshot
}

// git runs a git command, unless it only reads and it is known what it would say.
func (r Repo) git(args ...string) (string, error) {
	return r.ask(args)
}

func (r Repo) run(args ...string) (string, error) {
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

// runGit runs a git command. Tests put themselves in between.
var runGit = (*exec.Cmd).Run

// gitInput is git for commands that read something. Some print an answer even when
// they fail, so it returns the output either way.
func (r Repo) gitInput(ctx context.Context, input string, args ...string) (string, error) {
	return r.gitEnv(ctx, nil, input, args...)
}

func (r Repo) gitEnv(ctx context.Context, env []string, input string, args ...string) (string, error) {
	return git.Run(ctx, r.Dir, env, input, runGit, args...)
}

func openRepo(dir string) (Repo, error) {
	top, err := Repo{Dir: dir}.git("rev-parse", "--show-toplevel")
	return Repo{Dir: top}, err
}

func (r Repo) commit(ref string) (string, error) {
	if all, ok := r.refs(); ok {
		// Git doesn't let a branch hold anything but a commit.
		if name, id := all.find(ref); strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/remotes/") {
			return id, nil
		}
		if isID(ref) && all.branchAt(ref) {
			return ref, nil
		}
	}
	return r.git("rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

func (r Repo) tree(commit string) (string, error) {
	if out, ok := r.recall(recent(commit)); ok {
		if past := parsePast(out); len(past) > 0 {
			return past[0].tree, nil
		}
	}
	return r.git("rev-parse", "--verify", commit+"^{tree}")
}

// tag returns what the tag ref holds and the commit it leads to. They differ
// only for annotated tags. Both are empty if the tag doesn't exist.
func (r Repo) tag(name string) (raw, commit string, err error) {
	raw, err = r.ref("refs/tags/" + name)
	if err != nil || raw == "" {
		return "", "", err
	}
	commit, err = r.commit(raw)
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
	if from == to && isID(to) {
		return 0, nil
	}
	if (from == "" || isID(from)) && isID(to) {
		// Whoever asks this tends to want the evidence too, which takes the same history.
		if past, err := r.past(to); err == nil {
			parents := map[string][]string{}
			for _, c := range past {
				parents[c.sha] = c.parents
			}
			n := 1
			for at := to; ; n++ {
				next, ok := parents[at]
				if ok && len(next) == 0 && from == "" {
					return n, nil
				}
				if len(next) == 0 {
					break // it goes further back, or from isn't on the way
				}
				if at = next[0]; at == from {
					return n, nil
				}
			}
		}
	}
	span := to
	if from != "" {
		span = from + ".." + to
	}
	out, err := r.git("rev-list", "--count", "--first-parent", span)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

const remoteName = "origin"

func remoteBranchRef(branch string) string {
	return "refs/remotes/" + remoteName + "/" + branch
}

// Prefer a local branch to a tag of the same name. Keep accepting other
// revisions (such as HEAD~1) for offline commands.
func (r Repo) localRevision(name string) string {
	ref := "refs/heads/" + name
	if id, _ := r.ref(ref); id != "" {
		return ref
	}
	return name
}

func (r Repo) currentBranch() (string, error) {
	// --short can return heads/name when a tag also has this name.
	ref, err := r.git("symbolic-ref", "--quiet", "HEAD")
	return strings.TrimPrefix(ref, "refs/heads/"), err
}

func (r Repo) hasRemote() (bool, error) {
	if config, ok := r.shared("config"); ok && strings.Contains(config, "\n[remote \""+remoteName+"\"]\n") {
		return true, nil
	}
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
	args := []string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--prune", remoteName}
	if !isHotfixBranch(branch) { // which may not be there, and comes with the copies below
		args = append(args, "+refs/heads/"+branch+":"+remoteBranchRef(branch))
	}
	_, err := r.remoteGit(ctx, append(args,
		"+refs/tags/confidence/*:refs/tags/confidence/*",
		"+refs/tags/env/*:refs/tags/env/*",
		"+"+passRefs+"*:"+passRefs+"*",
		"+"+liveRefs+"*:"+liveRefs+"*",
		"+"+workerRefs+"*:"+workerRefs+"*",
		"+"+requestRefs+"*:"+requestRefs+"*",
		"+"+queueRefs+"*:"+queueRefs+"*",
		"+"+eventRefs+"*:"+eventRefs+"*",
		"+"+promoteRefs+"*:"+promoteRefs+"*",
		"+"+hotfixRefs+"*:"+hotfixRefs+"*",
		"+refs/heads/*:"+branchRefs+"*")...)
	if err == nil {
		fetched.Store(r.Dir, time.Now())
	}
	return err
}

// fetched has when each repository was last fetched into, by directory.
var fetched sync.Map

func (r Repo) fetchedWithin(d time.Duration) bool {
	when, ok := fetched.Load(r.Dir)
	return ok && time.Since(when.(time.Time)) < d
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
	data, err := r.git("cat-file", "blob", tree+":"+config.File)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", config.File, err)
	}
	return config.Parse([]byte(data))
}

// cleanEnv is the environment without the variables git sets for hooks and
// aliases, which would point a check's own git commands at the wrong repository. It
// also leaves out what only adapters should see, and the page's password.
func cleanEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX",
			"GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES",
			PasswordVariable, WorkPasswordVariable:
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
