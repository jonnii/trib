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

// Decode only the explicit leases and refspecs emitted by git.Transaction.
// Git handles any other options and all non-atomic multi-ref pushes.
func pushUpdates(args []string) git.Transaction {
	if len(args) < 5 || !slices.Equal(args[:2], []string{"--quiet", "--no-verify"}) {
		return nil
	}
	args = args[2:]
	atomic := args[0] == "--atomic"
	if atomic {
		args = args[1:]
	}
	at := slices.Index(args, remoteName)
	if at < 1 || at == len(args)-1 {
		return nil
	}
	leases, specs := args[:at], args[at+1:]
	if atomic != (len(specs) > 1) {
		return nil
	}
	var tx git.Transaction
	for _, spec := range specs {
		spec, force := strings.CutPrefix(spec, "+")
		id, name, ok := strings.Cut(spec, ":")
		if !ok || id != "" && !git.IsID(id) || strings.ContainsAny(name, " \t\r\n") {
			return nil
		}
		u := git.RefUpdate{Ref: git.Ref(name), New: id, Mode: git.FastForward}
		if force {
			u.Mode = git.Force
		} else if len(leases) > 0 {
			if old, leased := strings.CutPrefix(leases[0], "--force-with-lease="+name+":"); leased {
				if old != "" && !git.IsID(old) {
					return nil
				}
				u.Mode, u.Old = git.WithLease, old
				leases = leases[1:]
			}
		}
		tx = append(tx, u)
	}
	if len(leases) != 0 {
		return nil
	}
	return tx
}

// Transfer work and its request in one walk. Reports have a known
// single-file layout, and verification tags point to commits already
// present. Git enforces all leases together after the objects arrive.
func (p *party) pushTransaction(args []string) bool {
	tx := pushUpdates(args)
	if len(tx) == 0 {
		return false
	}
	remote, ok := p.localOrigin()
	if !ok {
		return false
	}
	var tips []string
	var branch string
	for i, u := range tx {
		name := u.Ref.String()
		b, head := u.Ref.BranchName()
		switch {
		case head:
			if i != 0 || b == "HEAD" || u.New == "" || u.Mode == git.Force {
				return false
			}
			if u.Mode == git.FastForward {
				// Only a new or unchanged branch needs no ancestry check.
				old, ok := remote.singleRef(name)
				if !ok || old != "" && old != u.New {
					return false
				}
				tx[i].Mode, tx[i].Old = git.WithLease, old
			}
			branch = b
			tips = append(tips, u.New)
		case strings.HasPrefix(name, protocol.Requests):
			if u.Mode != git.WithLease || u.New == "" && u.Old == "" {
				return false
			}
			if u.New != "" {
				tips = append(tips, u.New)
			}
		case fetchReport(name):
			if u.New == "" || u.Mode == git.FastForward || !copyReport(p.repo, remote, u.New) {
				return false
			}
		case strings.HasPrefix(name, "refs/tags/confidence/"), strings.HasPrefix(name, "refs/tags/env/"):
			if kind, _, ok := remote.object(u.New); u.Mode != git.WithLease || !ok || kind != "commit" {
				return false
			}
		default:
			return false
		}
	}
	if len(tips) > 0 {
		base, ok := p.repo.singleRef(remoteBranchRef("main"))
		if !ok || base == "" {
			return false
		}
		if kind, _, ok := remote.object(base); !ok || kind != "commit" {
			return false
		}
		if !p.copyReachable(p.repo, remote, tips, []string{"^" + base}) {
			return false
		}
	}
	if p.originRefs.update(p, remote.Dir, nil, tx.UpdateRefInput()) != nil {
		return false
	}
	if branch != "" && !setRef(p.repo, remoteBranchRef(branch), tx[0].New) {
		p.fail("could not update tracking branch for %s", branch)
	}
	return true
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
	w := &world{dir: dir, seen: map[string]int{}}
	t.Cleanup(w.originRefs.close)
	return a, b, &party{repo: b.repo, world: w}
}

func TestSimulationWorkTransactions(t *testing.T) {
	_, f, p := simulationClones(t)
	base := f.git("rev-parse", "main")
	f.work("topic", "change", "contents")
	head := f.git("rev-parse", "HEAD")
	marker, err := f.repo.emptyCommit(t.Context(), head, "submit")
	if err != nil {
		t.Fatal(err)
	}
	ref := protocol.RequestPrefix("main") + "topic"
	submit := []string{"--quiet", "--no-verify", "--atomic", "--force-with-lease=" + ref + ":",
		"origin", head + ":refs/heads/topic", marker + ":" + ref}
	if p.pushTransaction(slices.Delete(slices.Clone(submit), 2, 3)) {
		t.Fatal("accepted non-atomic push")
	}
	if !p.pushTransaction(submit) || f.remote("rev-parse", ref) != marker ||
		f.remote("rev-parse", "topic") != head || f.git("rev-parse", "origin/topic") != head {
		t.Fatal("submission did not publish both refs and update tracking")
	}
	stale := slices.Clone(submit)
	stale[3] = "--force-with-lease=" + ref + ":" + marker
	stale[5] = base + ":refs/heads/topic"
	if p.pushTransaction(stale) {
		t.Fatal("rewind needs Git's fast-forward check")
	}
	report, err := f.repo.addReport(t.Context(), "{}")
	if err != nil {
		t.Fatal(err)
	}
	events := protocol.Events + "main"
	if err := f.repo.publish(t.Context(), events, "[]", true); err != nil {
		t.Fatal(err)
	}
	parent := f.remote("rev-parse", events)
	next, err := f.repo.addReport(t.Context(), "[{}]", parent)
	if err != nil {
		t.Fatal(err)
	}
	queue := protocol.Queue + "main"
	land := []string{"--quiet", "--no-verify", "--atomic",
		"--force-with-lease=refs/heads/main:" + base, "--force-with-lease=" + ref + ":" + base,
		"--force-with-lease=" + events + ":" + parent,
		"origin", head + ":refs/heads/main", ":" + ref, next + ":" + events, "+" + report + ":" + queue}
	if p.pushTransaction(land) || f.remote("rev-parse", "main") != base ||
		f.remote("rev-parse", ref) != marker || f.remote("for-each-ref", queue) != "" ||
		f.remote("rev-parse", events) != parent || f.git("rev-parse", "origin/main") != base {
		t.Fatal("stale marker lease allowed a partial landing")
	}
	land[4] = "--force-with-lease=" + ref + ":" + marker
	if !p.pushTransaction(land) || f.remote("rev-parse", "main") != head ||
		f.remote("for-each-ref", ref) != "" || f.remote("rev-parse", queue) != report ||
		f.remote("rev-parse", events) != next || f.git("rev-parse", "origin/main") != head {
		t.Fatal("landing did not publish all changes")
	}
	f.remote("fsck", "--strict")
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
	if p.pushTransaction(args) || a.remote("tag", "--list") != "" {
		t.Fatal("stale history lease allowed the tag to move")
	}
	args[4] = "--force-with-lease=" + history + ":"
	if !p.pushTransaction(args) || a.remote("rev-parse", tag) != head || a.remote("rev-parse", history) != pass {
		t.Fatal("verification did not publish both refs")
	}
	a.remote("fsck", "--strict")
}

func simulationMirror(args []string) bool {
	return slices.Equal(args, fetchArgs("main", protocol.FetchRefspecs())) ||
		slices.Equal(args, fetchArgs("main", protocol.QueueRefspecs()))
}

// fetchMirrors handles only the simulation's standard forced mirrors.
// A different origin or a missing object still needs Git.
func (p *party) fetchMirrors(args []string) bool {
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
		if !p.copyReachable(remote, p.repo, tips, have) {
			return false
		}
	}
	// The calling fetch already holds the local ref lock.
	_, err := p.repo.commands().Input(context.Background(), tx.UpdateRefInput(), "update-ref", "--stdin")
	return err == nil
}

func TestSimulationQueueFetchSkipsUnrelatedRefs(t *testing.T) {
	_, b, p := simulationClones(t)
	remote, ok := p.localOrigin()
	if !ok {
		t.Fatal("missing local origin")
	}
	// A full scan would reject these loose refs. Neither belongs to a queue poll.
	for _, repo := range []Repo{b.repo, remote} {
		if !setRef(repo, protocol.Live+"fast", "invalid") {
			t.Fatal("could not write unrelated ref")
		}
	}
	args := fetchArgs("main", protocol.QueueRefspecs())
	if !simulationMirror(args) || !p.fetchMirrors(args) {
		t.Fatal("queue poll read unrelated refs")
	}
	if simulationMirror([]string{"fetch", "origin"}) || p.fetchMirrors(fetchArgs("main", protocol.FetchRefspecs())) {
		t.Fatal("expected fallback for a plain fetch or invalid live ref")
	}
}

func TestSimulationMirrorsMatchGit(t *testing.T) {
	a, b, p := simulationClones(t)
	p.refs = new(simRefWriter)
	defer p.refs.close()
	other := b.again()
	other.git("remote", "set-url", "origin", "file://"+b.git("remote", "get-url", "origin"))
	check := func(specs []string) {
		t.Helper()
		args := fetchArgs("main", specs)
		previous := p.refs.cmd
		parties.Store(p.repo.Dir, p)
		mirrored := p.fetchMirrors(args)
		parties.Delete(p.repo.Dir)
		if !mirrored {
			t.Fatal("mirror transfer fell back")
		}
		if p.refs.cmd == nil || previous != nil && p.refs.cmd != previous {
			t.Fatal("mirror fetches did not share one ref writer")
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

// Copy commits last, parents before children. A fallback to Git must
// never see a new tip without the objects it references.
func (p *party) copyReachable(from, to Repo, tips, have []string) bool {
	if copyLooseHistory(from, to, tips, have) {
		return true
	}
	if from.Dir != p.repo.Dir {
		p.count("git commands")
	} // the bare origin has no party

	walk := []string{"rev-list", "--objects", "--no-object-names", "--topo-order"}
	walk = append(walk, tips...)
	objects, err := from.run(append(walk, have...)...)
	if err != nil {
		return false
	}
	for _, id := range slices.Backward(strings.Fields(objects)) {
		if !git.IsID(id) || !copyObject(from, to, id) {
			return false
		}
	}
	return true
}
