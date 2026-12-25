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
	"github.com/jonnii/trib/internal/protocol"
)

// Repo runs the real git program in a repository.
type Repo struct {
	Dir  string
	view *git.RefSnapshot // only while building a read-only status snapshot
	// settler asks a merge tool about conflicts. Only what lands work has one.
	settler *settler
}

// git runs a git command, unless it only reads and it is known what it would say.
func (r Repo) git(args ...string) (string, error) {
	return r.ask(args)
}

func (r Repo) run(args ...string) (string, error) {
	return r.commands().Run(context.Background(), args...)
}

// Tests intercept Git commands for simulations and profiling.
var runGit = (*exec.Cmd).Run

func (r Repo) commands() git.Repository {
	return git.Repository{Dir: r.Dir, Exec: runGit}
}

func openRepo(dir string) (Repo, error) {
	top, err := Repo{Dir: dir}.commands().TopLevel(context.Background())
	return Repo{Dir: top}, err
}

func (r Repo) commit(ref string) (string, error) {
	// Verify object IDs directly (a tag may need peeling). The answer
	// cache already remembers successful verification by object ID.
	if !isID(ref) && !strings.ContainsAny(ref, "^~:") {
		if name, id := r.resolve(ref); name.IsBranch() {
			return id, nil
		}
	}
	return r.git(git.Revision(ref).VerifyCommit()...)
}

func (r Repo) tree(commit string) (string, error) {
	if out, ok := r.recall(recent(commit)); ok {
		first, _, _ := strings.Cut(out, "\x00")
		if c := parsedHistory.lookup(strings.TrimPrefix(first, "\n")); c != nil {
			return c.tree, nil
		}
	}
	return r.git(git.Revision(commit).VerifyTree()...)
}

// tag returns what the tag ref holds and the commit it leads to. They differ
// only for annotated tags. Both are empty if the tag doesn't exist.
func (r Repo) tag(name string) (raw, commit string, err error) {
	raw, err = r.ref(git.Tag(name).String())
	if err != nil || raw == "" {
		return "", "", err
	}
	commit, err = r.commit(raw)
	return raw, commit, err
}

// moveTag points the tag at commit, unless someone moved it from old first.
func (r Repo) moveTag(name, commit, old string) error {
	_, err := r.git("update-ref", git.Tag(name).String(), commit, old)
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
	return git.RemoteBranch(remoteName, branch).String()
}

// Prefer a local branch to a tag of the same name. Keep accepting other
// revisions (such as HEAD~1) for offline commands.
func (r Repo) localRevision(name string) string {
	ref := git.Branch(name).String()
	if id, _ := r.ref(ref); id != "" {
		return ref
	}
	return name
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

func fetchArgs(branch string, specs []string) []string {
	if !isHotfixBranch(branch) { // hotfixes may be absent and come with the mirrors
		specs = append([]string{"+" + git.Branch(branch).String() + ":" + remoteBranchRef(branch)}, specs...)
	}
	return mirrorFetchArgs(specs)
}

func mirrorFetchArgs(specs []string) []string {
	return append([]string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--prune", remoteName}, specs...)
}

// fetchRefs updates a subset of origin's refs without recording a full fetch.
func (r Repo) fetchRefs(ctx context.Context, args []string) error {
	defer r.lockRefs()()
	_, err := r.commands().Remote(ctx, args...)
	return err
}

// Waiting follows a full sync. Poll only what answer reads, without marking
// the rest of the repository fresh. Hotfixes also need the environment tag.
func (r Repo) fetchQueue(ctx context.Context, branch string) error {
	if isHotfixBranch(branch) {
		return r.fetch(ctx, branch)
	}
	return r.fetchRefs(ctx, fetchArgs(branch, protocol.QueueRefspecs()))
}

// fetch updates the remote's branch and makes the local tags, progress reports and copies of its branches match the remote's. It has to force the tags,
// because git otherwise refuses to move a tag it already has.
func (r Repo) fetch(ctx context.Context, branch string) error {
	return r.fetchSince(ctx, branch, time.Now())
}

// Callers queued behind the same ref lock can share a fetch that started
// after they asked. A fetch already in flight may have missed their push.
func (r Repo) fetchSince(ctx context.Context, branch string, requested time.Time) error {
	defer r.lockRefs()()
	if err := ctx.Err(); err != nil {
		return err
	}
	if last, ok := fetched.Load(r.Dir); ok {
		f := last.(completedFetch)
		if f.branch == branch && f.started.After(requested) {
			return nil
		}
	}
	args := fetchArgs(branch, protocol.FetchRefspecs())
	r.deepen(ctx, args)
	started := time.Now()
	_, err := r.commands().Remote(ctx, args...)
	if err == nil {
		fetched.Store(r.Dir, completedFetch{branch, started, time.Now()})
	} else {
		// A failed fetch may still have changed some refs.
		fetched.Delete(r.Dir)
	}
	return err
}

// deepen does a fetch that also gets the history that a shallow clone lacks. Without that,
// work that landed long ago looks as if it never did. If it fails, trib goes on with what
// there is, and this process doesn't try again.
func (r Repo) deepen(ctx context.Context, fetch []string) {
	if shallow, ok := r.shared("shallow"); !ok || shallow == "" {
		return
	}
	if _, tried := deepened.LoadOrStore(r.Dir, true); tried {
		return
	}
	// It can be a lot, but only once.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	r.commands().Run(ctx, append(slices.Clone(fetch), "--unshallow")...)
}

// deepened has the repositories that deepen dealt with, by directory.
var deepened sync.Map

type completedFetch struct {
	branch            string
	started, finished time.Time
}

// fetched holds the last successful full fetch by repository directory.
var fetched sync.Map

func (r Repo) fetchedWithin(d time.Duration) bool {
	when, ok := fetched.Load(r.Dir)
	return ok && time.Since(when.(completedFetch).finished) < d
}

// pushTag points the remote's tag at commit, unless someone moved it from old
// first. An empty old means the tag must not exist yet.
func (r Repo) pushTag(ctx context.Context, name, commit, old string) error {
	tx := git.Transaction{{Ref: git.Tag(name), Old: old, New: commit}}
	return r.commands().Push(ctx, remoteName, tx)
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
			PasswordVariable, WorkPasswordVariable, MetricsTokenVariable, NewsTokenVariable:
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
