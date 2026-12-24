package engine

import (
	"context"
	"fmt"
	"strings"
)

// One append-only history per stage. Each subject is the exact commit the
// confidence tag used to point to. The current tag remains authoritative,
// including on upgrade from a watcher that wrote no history.
const passRefs = tribRefs + "passes/"

func (r Repo) previousPasses(stage string) (map[string]bool, error) {
	tip, err := r.ref(passRefs + stage)
	if err != nil || tip == "" {
		return nil, err
	}
	out, err := r.git("log", "--first-parent", "--format=%s", tip)
	if err != nil {
		return nil, err
	}
	past := map[string]bool{}
	for id := range strings.SplitSeq(out, "\n") {
		if !isID(id) {
			return nil, fmt.Errorf("invalid pass in %s history: %q", stage, id)
		}
		past[id] = true
	}
	return past, nil
}

// advanceConfidence archives the displaced tag in the same transaction.
// A competing verifier must retry against both new refs.
func (r Repo) advanceConfidence(ctx context.Context, stage Stage, target, old string, shared bool) error {
	tag := "refs/tags/" + stage.Tag()
	history := passRefs + stage.Name
	push := []string{"push", "--quiet", "--no-verify", "--atomic", "--force-with-lease=" + tag + ":" + old}
	refs := []string{target + ":" + tag}
	updates := fmt.Sprintf("update %s %s %s\n", tag, target, old)
	if old != "" {
		previous, err := r.commit(old)
		if err != nil {
			return err
		}
		tip, err := r.ref(history)
		if err != nil {
			return err
		}
		var parents []string
		if tip != "" {
			parents = append(parents, tip)
		}
		next, err := r.reportCommit(ctx, previous, "", parents...)
		if err != nil {
			return err
		}
		push = append(push, "--force-with-lease="+history+":"+tip)
		refs = append(refs, next+":"+history)
		updates += fmt.Sprintf("update %s %s %s\n", history, next, tip)
	}
	if shared {
		if _, err := r.remoteGit(ctx, append(append(push, remoteName), refs...)...); err != nil {
			return err
		}
	}
	defer r.lockRefs()()
	if shared {
		// A fetch may have installed this update or a newer one during the push.
		raw, err := r.ref(tag)
		if err != nil || raw != old {
			return err
		}
	}
	// Let Git finish the local transaction even when a watcher stops mid-update.
	_, err := r.gitInput(context.Background(), updates, "update-ref", "--stdin")
	return err
}

type stagePasses struct {
	latest string
	past   map[string]bool
}

func (r Repo) stagePasses(stage Stage) (stagePasses, error) {
	_, latest, err := r.tag(stage.Tag())
	if err != nil {
		return stagePasses{}, err
	}
	past, err := r.previousPasses(stage.Name)
	return stagePasses{latest, past}, err
}

func (v stagePasses) verified(commit string) bool {
	return commit != "" && (commit == v.latest || v.past[commit])
}
