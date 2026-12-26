package engine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/jonnii/trib/internal/protocol"
)

// fixtureTransport handles local transfers after the simulation has
// applied network faults. Git handles anything we can't reproduce here.
func fixtureTransport(run func(*exec.Cmd) error) func(*exec.Cmd) error {
	return func(cmd *exec.Cmd) error {
		n, _ := gitRan.LoadOrStore(cmd.Dir, new(atomic.Int64))
		n.(*atomic.Int64).Add(1)
		here, args := Repo{Dir: cmd.Dir}, cmd.Args[2:]
		switch cmd.Args[1] {
		case "fetch":
			if updates, there, ok := toFetch(here, args); ok && applyTransfer(there, here, updates) {
				return nil
			}
		case "push":
			if reports, there, ok := toPush(here, args); ok && applyTransfer(here, there, reports) {
				return nil
			}
		}
		return run(cmd)
	}
}

// Exercise the real Git transport in publication tests. Only plain local
// paths qualify for the fixture shortcut, so use Git's file protocol here.
func gitTransferMachines(t *testing.T) (*fixture, *fixture) {
	t.Helper()
	a, b := twoMachines(t)
	for _, f := range []*fixture{a, b} {
		f.git("remote", "set-url", "origin", "file://"+f.git("remote", "get-url", "origin"))
	}
	return a, b
}

// toPush returns the reports that a push brings to the remote, by ref, if that is all.
func toPush(r Repo, args []string) (reports map[string]string, there Repo, ok bool) {
	at := slices.Index(args, "origin")
	config, _ := r.shared("config")
	url := fixtureOrigin(config)
	if at < 0 || url == "" {
		return nil, there, false
	}
	there = Repo{Dir: url}
	if _, err := os.Stat(filepath.Join(there.Dir, "hooks")); err == nil {
		return nil, there, false // one could refuse it
	}
	// Copying reports to a missing remote would recreate it during an outage.
	if _, err := os.Stat(filepath.Join(there.Dir, "HEAD")); err != nil {
		return nil, there, false
	}
	free := map[string]bool{} // what may be there already
	for _, arg := range args[:at] {
		lease, leased := strings.CutPrefix(arg, "--force-with-lease=")
		switch {
		case leased:
			name, was, explicit := strings.Cut(lease, ":")
			if !explicit || !isReport(name) {
				return nil, there, false
			}
			if id, ok := there.singleRef(name); !ok || id != was {
				return nil, there, false
			}
			free[name] = true
		case arg == "--force":
			for _, spec := range args[at+1:] {
				_, ref, _ := strings.Cut(spec, ":")
				free[ref] = true
			}
		case arg != "--quiet" && arg != "--no-verify" && arg != "--atomic":
			return nil, there, false
		}
	}
	reports = map[string]string{}
	for _, spec := range args[at+1:] {
		spec, forced := strings.CutPrefix(spec, "+")
		id, ref, _ := strings.Cut(spec, ":")
		if !isReport(ref) || !forced && !free[ref] {
			return nil, there, false
		}
		reports[ref] = id
	}
	return reports, there, true
}

func isReport(ref string) bool {
	return strings.HasPrefix(ref, protocol.Workers) || strings.HasPrefix(ref, protocol.Live) || strings.HasPrefix(ref, protocol.Queue) || strings.HasPrefix(ref, protocol.Events) || strings.HasPrefix(ref, protocol.Promote)
}

// Pass history and hotfix reports have the same single-file layout as
// events. Leave their pushes (which may carry other leases) to Git.
func fetchReport(ref string) bool {
	return isReport(ref) || strings.HasPrefix(ref, protocol.Passes) || strings.HasPrefix(ref, protocol.Hotfixes)
}

// Transfer every object before publishing any of the new refs.
func applyTransfer(from, to Repo, updates map[string]string) bool {
	for ref, id := range updates {
		if fetchReport(ref) && !copyReport(from, to, id) {
			return false
		}
	}
	for ref, id := range updates {
		if !setRef(to, ref, id) {
			return false
		}
	}
	return true
}

// copyReport also brings the reports before that one, for events.
func copyReport(from, to Repo, id string) bool {
	for id != "" {
		if _, _, there := to.object(id); there {
			return true
		}
		_, commit, ok := from.object(id)
		if !ok {
			return false
		}
		tree := strings.TrimPrefix(strings.SplitN(string(commit), "\n", 2)[0], "tree ")
		_, entry, ok := from.object(tree)
		start := len("100644 " + reportFile + "\x00")
		if !ok || len(entry) != start+len(id)/2 {
			return false
		}
		for _, id := range []string{fmt.Sprintf("%x", entry[start:]), tree, id} {
			if !copyObject(from, to, id) {
				return false
			}
		}
		_, before, _ := strings.Cut(string(commit), "\nparent ")
		id, _, _ = strings.Cut(before, "\n")
	}
	return true
}

func copyObject(from, to Repo, id string) bool {
	source, _ := from.gitDirs()
	target, ok := to.gitDirs()
	if !ok {
		return false
	}
	name := filepath.Join("objects", id[:2], id[2:])
	at := filepath.Join(target.Common, name)
	if _, err := os.Stat(at); err == nil {
		return true
	}
	// Another name for the same file will do, since objects never change.
	os.MkdirAll(filepath.Dir(at), 0o755)
	err := os.Link(filepath.Join(source.Common, name), at)
	return err == nil || errors.Is(err, os.ErrExist)
}

// setRef takes the lock that git does.
func setRef(r Repo, ref, id string) bool {
	dirs, _ := r.gitDirs()
	at := filepath.Join(dirs.Common, ref)
	os.MkdirAll(filepath.Dir(at), 0o755)
	lock, err := os.OpenFile(at+".lock", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return false
	}
	_, err = lock.WriteString(id + "\n")
	if err := errors.Join(err, lock.Close()); err != nil {
		os.Remove(at + ".lock")
		return false
	}
	return os.Rename(at+".lock", at) == nil
}

var originURL = regexp.MustCompile(`(?m)^\[remote "origin"\]\n\turl = (/[^"\\\n]*|"/[^"\\\n]*")$`)

func fixtureOrigin(config string) string {
	if url := originURL.FindStringSubmatch(config); url != nil {
		return strings.Trim(url[1], `"`)
	}
	return ""
}

// Only forced mirrors can move backwards without an ancestry check.
func knownCommitMirror(from, to string) bool {
	if from == "refs/heads/" {
		return to == protocol.Branches
	}
	return to == from && (from == protocol.Requests || from == "refs/tags/confidence/" || from == "refs/tags/env/")
}

// Plan the whole fetch before changing any refs. Leave pruning, unknown
// commits and changes to Git's own remote-tracking branches to Git.
func toFetch(r Repo, args []string) (updates map[string]string, remote Repo, ok bool) {
	return planFetch(r, args, false)
}

// Simulated mirrors also have a Git object walk and a ref transaction,
// so they can fetch new commits and prune deleted branches.
func planFetch(r Repo, args []string, mirror bool) (updates map[string]string, remote Repo, ok bool) {
	updates = map[string]string{}
	prune, tags, private := false, true, false
	for len(args) > 0 && args[0] != "origin" {
		switch args[0] {
		case "-q", "--quiet":
		case "--no-write-fetch-head":
			private = true
		case "--no-tags":
			tags = false
		case "--prune":
			prune = true
		default:
			return nil, remote, false
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return nil, remote, false
	}
	specs := args[1:]
	if slices.Contains(specs, "tag") {
		return nil, remote, false
	}
	if len(specs) == 0 {
		specs = []string{"refs/heads/*"}
	}
	config, _ := r.shared("config")
	url := fixtureOrigin(config)
	if url == "" {
		return nil, remote, false
	}
	// The simulator only mirrors explicit, fully qualified refspecs
	// with --no-tags. Git also updates origin's copy of each branch.
	var local, source []string
	if mirror {
		local = append(local, remoteBranchRef(""))
		for _, spec := range specs {
			from, to, _ := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
			source = append(source, strings.TrimSuffix(from, "*"))
			local = append(local, strings.TrimSuffix(to, "*"))
		}
	}
	here, ok := r.refs(local...)
	if !ok {
		return nil, remote, false
	}
	remote = Repo{Dir: url}
	there, ok := remote.refs(source...)
	if !ok {
		return nil, remote, false
	}
	for _, spec := range specs {
		from, to, copies := strings.Cut(strings.TrimPrefix(spec, "+"), ":")
		if !strings.HasPrefix(from, "refs/") {
			from = "refs/heads/" + from
		}
		from, all := strings.CutSuffix(from, "*")
		to = strings.TrimSuffix(to, "*")
		found := false
		for name := range there {
			rest, ok := strings.CutPrefix(name, from)
			if !ok || !all && rest != "" {
				continue
			}
			found = true
			if copies && here.ID(to+rest) != there.ID(name) {
				dest, id := to+rest, there.ID(name)
				switch {
				case mirror || dest == name && fetchReport(name):
					updates[dest] = id
				case private && all && strings.HasPrefix(spec, "+") &&
					knownCommitMirror(from, to):
					if kind, _, ok := r.object(id); !ok || kind != "commit" {
						return nil, remote, false
					}
					updates[dest] = id
				default:
					return nil, remote, false
				}
			}
			// Git updates its usual copy of a branch too, wherever it was asked to put it.
			if branch, ok := strings.CutPrefix(name, "refs/heads/"); ok && here.ID("refs/remotes/origin/"+branch) != there.ID(name) {
				if !mirror {
					return nil, remote, false
				}
				updates["refs/remotes/origin/"+branch] = there.ID(name)
			}
		}
		if !found && !all {
			return nil, remote, false // which is an error
		}
		for name := range here {
			if rest, ok := strings.CutPrefix(name, to); ok && prune && copies && all && there[from+rest] == "" {
				if !mirror {
					return nil, remote, false
				}
				updates[name] = ""
			}
		}
	}
	for name := range there {
		if tags && strings.HasPrefix(name, "refs/tags/") && here[name] == "" {
			return nil, remote, false
		}
	}
	return updates, remote, true
}

func TestFixtureFetchMirrorsOnlyKnownCommits(t *testing.T) {
	a, b := twoMachines(t)
	a.work("topic", "one", "")
	head := a.git("rev-parse", "HEAD")
	request, err := a.repo.emptyCommit(t.Context(), head, "request")
	if err != nil {
		t.Fatal(err)
	}
	ref := protocol.RequestPrefix("main") + "topic"
	a.git("push", "-q", "--atomic", "origin", "topic", request+":"+ref)
	args := append([]string{"--quiet", "--no-tags", "--no-write-fetch-head", "--prune", "origin"}, protocol.FetchRefspecs()...)
	if _, _, ok := toFetch(b.repo, args); ok {
		t.Fatal("another clone needs a real fetch")
	}
	updates, remote, ok := toFetch(a.repo, args)
	if !ok || updates[protocol.Branches+"topic"] != head || updates[ref] != request || !applyTransfer(remote, a.repo, updates) {
		t.Fatalf("local fetch: %v, %v", updates, ok)
	}
	if a.git("rev-parse", ref) != request || a.git("rev-parse", protocol.Branches+"topic") != head {
		t.Fatal("wrong mirrors")
	}
	a.git("push", "-q", "origin", ":"+ref)
	if _, _, ok := toFetch(a.repo, args); ok {
		t.Fatal("pruning needs a real fetch")
	}
}

func TestFixtureSnapshotFetch(t *testing.T) {
	a, b := twoMachines(t)
	head := a.git("rev-parse", "HEAD")
	pass, err := a.repo.addPass(t.Context(), head, "")
	if err != nil {
		t.Fatal(err)
	}
	confidence, env, history := "refs/tags/confidence/fast", "refs/tags/env/test", protocol.Passes+"fast"
	a.git("push", "-q", "--atomic", "origin", head+":"+confidence, head+":"+env, pass+":"+history)
	args := append([]string{"--quiet", "--no-tags", "--no-write-fetch-head", "--prune", "origin"}, protocol.FetchRefspecs()...)
	updates, remote, ok := toFetch(b.repo, args)
	if !ok || updates[confidence] != head || updates[env] != head || updates[history] != pass || !applyTransfer(remote, b.repo, updates) {
		t.Fatalf("snapshot fetch: %v, %v", updates, ok)
	}
	if got := b.git("log", "-1", "--format=%s", history); got != head {
		t.Fatalf("pass history: %s", got)
	}
	a.git("tag", "-a", "env/annotated", "-m", "deploy")
	a.git("push", "-q", "origin", "refs/tags/env/annotated")
	if _, _, ok := toFetch(a.repo, args); !ok {
		t.Fatal("unchanged annotated tag should need no transfer")
	}
	if _, _, ok := toFetch(b.repo, args); ok {
		t.Fatal("annotated tags need Git")
	}
}
