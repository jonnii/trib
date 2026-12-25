package engine

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jonnii/trib/internal/git"
	"github.com/jonnii/trib/internal/protocol"
)

// Only the simulated bare origin has no hooks or access controls. Keep these
// shortcuts inside party.start so crashes, races and lost replies still apply.
func (p *party) localOrigin() (Repo, bool) {
	config, _ := p.repo.shared("config")
	dir := filepath.Join(p.dir, "remote.git")
	if fixtureOrigin(config) != dir {
		return Repo{}, false
	}
	_, err := os.Stat(filepath.Join(dir, "hooks"))
	return Repo{Dir: dir}, os.IsNotExist(err)
}

// Verification pushes a tag at a commit the remote already has, sometimes
// with a pass report. Let Git enforce every lease in one ref transaction.
// Anything unfamiliar or rejected goes through the ordinary push.
func (p *party) pushVerification(args []string) bool {
	if len(args) < 5 || !slices.Equal(args[:2], []string{"--quiet", "--no-verify"}) {
		return false
	}
	args = args[2:]
	atomic := args[0] == "--atomic"
	if atomic {
		args = args[1:]
	}
	at := slices.Index(args, remoteName)
	if at < 1 || at > 2 || atomic != (at == 2) || len(args) != 2*at+1 {
		return false
	}
	var tx git.Transaction
	for i, spec := range args[at+1:] {
		id, name, ok := strings.Cut(spec, ":")
		old, leased := strings.CutPrefix(args[i], "--force-with-lease="+name+":")
		if !ok || !leased || !git.IsID(id) || old != "" && !git.IsID(old) {
			return false
		}
		if !strings.HasPrefix(name, "refs/tags/confidence/") && !strings.HasPrefix(name, "refs/tags/env/") && !strings.HasPrefix(name, protocol.Passes) {
			return false
		}
		tx = append(tx, git.RefUpdate{Ref: git.Ref(name), Old: old, New: id})
	}
	remote, ok := p.localOrigin()
	if !ok {
		return false
	}
	for _, u := range tx {
		if strings.HasPrefix(u.Ref.String(), protocol.Passes) {
			if !copyReport(p.repo, remote, u.New) {
				return false
			}
		} else if kind, _, ok := remote.object(u.New); !ok || kind != "commit" {
			return false
		}
	}
	p.count("git commands")
	return remote.updateRefs(tx.UpdateRefInput()) == nil
}

func simulationClones(t *testing.T) (*fixture, *fixture, *party) {
	t.Helper()
	a, b := twoMachines(t)
	dir := t.TempDir()
	url := filepath.Join(dir, "remote.git")
	if err := os.Rename(a.git("remote", "get-url", "origin"), url); err != nil {
		t.Fatal(err)
	}
	for _, f := range []*fixture{a, b} {
		f.git("remote", "set-url", "origin", url)
	}
	return a, b, &party{repo: b.repo, world: &world{dir: dir, seen: map[string]int{}}}
}

func TestSimulationVerificationLeases(t *testing.T) {
	_, a, p := simulationClones(t)
	head := a.git("rev-parse", "main")
	pass, err := a.repo.addPass(t.Context(), head, "")
	if err != nil {
		t.Fatal(err)
	}
	tag, history := "refs/tags/confidence/fast", protocol.Passes+"fast"
	args := []string{"--quiet", "--no-verify", "--atomic", "--force-with-lease=" + tag + ":",
		"--force-with-lease=" + history + ":" + head, "origin", head + ":" + tag, pass + ":" + history}
	if p.pushVerification(args) || a.remote("tag", "--list") != "" {
		t.Fatal("stale history lease allowed the tag to move")
	}
	args[4] = "--force-with-lease=" + history + ":"
	if !p.pushVerification(args) || a.remote("rev-parse", tag) != head || a.remote("rev-parse", history) != pass {
		t.Fatal("verification did not publish both refs")
	}
	a.remote("fsck", "--strict")
}

// fetchMirrors handles only the simulation's standard forced mirrors.
// A plain fetch, a different origin or a missing object still needs Git.
func (p *party) fetchMirrors(args []string) bool {
	if !slices.Equal(args, fetchArgs("main", protocol.FetchRefspecs())) &&
		!slices.Equal(args, fetchArgs("main", protocol.QueueRefspecs())) {
		return false
	}
	remote, ok := p.localOrigin()
	if !ok {
		return false
	}
	updates, from, ok := planFetch(p.repo, args[1:], true)
	if !ok || from.Dir != remote.Dir {
		return false
	}
	var tx git.Transaction
	var tips, have []string
	for ref, id := range updates {
		old, ok := p.repo.singleRef(ref)
		if !ok {
			return false
		}
		tx = append(tx, git.RefUpdate{Ref: git.Ref(ref), Old: old, New: id})
		if id != "" {
			tips = append(tips, id)
		}
		if old != "" {
			have = append(have, "^"+old)
		}
	}
	if len(tx) == 0 {
		return true
	}
	if len(tips) > 0 {
		// Ask Git for the whole difference at once. Only link immutable
		// objects reachable from advertised tips, never a shared object store.
		p.count("git commands")
		walk := []string{"rev-list", "--objects", "--no-object-names", "--topo-order"}
		walk = append(walk, tips...)
		objects, err := remote.run(append(walk, have...)...)
		if err != nil {
			return false
		}
		// Copy commits last, parents before children, so a fallback to
		// Git cannot see a new tip without its history.
		for _, id := range slices.Backward(strings.Fields(objects)) {
			if !git.IsID(id) || !copyObject(remote, p.repo, id) {
				return false
			}
		}
	}
	// The calling fetch already holds the local ref lock.
	_, err := p.repo.commands().Input(context.Background(), tx.UpdateRefInput(), "update-ref", "--stdin")
	return err == nil
}

func TestSimulationMirrorsMatchGit(t *testing.T) {
	a, b, p := simulationClones(t)
	other := b.again()
	other.git("remote", "set-url", "origin", "file://"+b.git("remote", "get-url", "origin"))
	check := func(specs []string) {
		t.Helper()
		args := fetchArgs("main", specs)
		if !p.fetchMirrors(args) {
			t.Fatal("mirror transfer fell back")
		}
		other.git(args...)
		got, ok := b.repo.refs()
		want, read := other.repo.refs()
		if !ok || !read || !maps.Equal(got, want) {
			t.Fatalf("mirrored %v, Git fetched %v", got, want)
		}
		b.git("fsck", "--strict")
	}
	a.push("new")
	a.work("topic", "dir/file", "content")
	a.git("push", "-q", "origin", "topic", "main:refs/tags/confidence/fast")
	check(protocol.QueueRefspecs())
	check(protocol.FetchRefspecs())
	a.git("push", "-q", "origin", ":refs/heads/topic", ":refs/tags/confidence/fast")
	check(protocol.FetchRefspecs())
}
