package engine

import (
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

func TestSimulationVerificationLeases(t *testing.T) {
	a, _ := twoMachines(t)
	dir := t.TempDir()
	origin := filepath.Join(dir, "remote.git")
	if err := os.Rename(a.git("remote", "get-url", "origin"), origin); err != nil {
		t.Fatal(err)
	}
	a.git("remote", "set-url", "origin", origin)
	p := party{repo: a.repo, world: &world{dir: dir, seen: map[string]int{}}}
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
