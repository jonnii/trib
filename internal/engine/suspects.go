package engine

import (
	"slices"

	"github.com/jonnii/trib/internal/config"
)

// suspects finds the work that can be to blame for a failed batch: what changed files that
// a failed check gets to see, or trib.yaml, which says what the checks are. It is only a
// hint about what to try next, since other work can fail by itself once it is without
// the work that it shares commits with.
func (l *lander) suspects(head string, a *attempt, trees []string) ([]Request, error) {
	type inputs struct {
		settings string
		keys     []EvidenceKey
	}
	seen := func(tree string) (inputs, error) {
		// Without the file there is no commit to land on, so that is somebody else's error.
		settings, _ := l.repo.git("rev-parse", "--verify", "--quiet", tree+":"+config.File)
		keys := make([]EvidenceKey, 0, len(a.failed))
		for _, c := range a.failed {
			in, err := l.input(c, tree)
			if err != nil {
				return inputs{}, err
			}
			keys = append(keys, in.key(c))
		}
		return inputs{settings, keys}, nil
	}
	before, err := l.repo.tree(head)
	if err != nil {
		return nil, err
	}
	was, err := seen(before)
	if err != nil {
		return nil, err
	}
	var found []Request
	for i, q := range a.work {
		now, err := seen(trees[i])
		if err != nil {
			return nil, err
		}
		// What builds on a suspect can't land without it.
		on := slices.ContainsFunc(l.below[q.SHA], func(p Request) bool { return contains(found, p.SHA) })
		if on || was.settings != now.settings || !slices.Equal(was.keys, now.keys) {
			found = append(found, q)
		}
		was = now
	}
	return found, nil
}
