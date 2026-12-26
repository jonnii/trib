package engine

import (
	"slices"

	"github.com/jonnii/trib/internal/config"
)

// batchInputs describes the original merges even if the queue has moved
// while checks ran. Each tree is the result of adding one request in order.
type batchInputs struct {
	head  string
	work  []Request
	trees []string
	below map[string][]Request
}

// suspects finds the work that can be to blame for a failed batch: what changed files that
// a failed check gets to see, or trib.yaml, which says what the checks are. It is only a
// hint about what to try next, since other work can fail by itself once it is without
// the work that it shares commits with.
func (t *Trib) suspects(batch batchInputs, failed []plannedCheck) ([]Request, error) {
	type inputs struct {
		settings string
		keys     []EvidenceKey
	}
	seen := func(tree string) (inputs, error) {
		// Without the file there is no commit to land on, so that is somebody else's error.
		settings, _ := t.repo.git("rev-parse", "--verify", "--quiet", tree+":"+config.File)
		keys := make([]EvidenceKey, 0, len(failed))
		for _, c := range failed {
			in, err := t.input(c, tree)
			if err != nil {
				return inputs{}, err
			}
			keys = append(keys, in.key(c))
		}
		return inputs{settings, keys}, nil
	}
	before, err := t.repo.tree(batch.head)
	if err != nil {
		return nil, err
	}
	was, err := seen(before)
	if err != nil {
		return nil, err
	}
	var found []Request
	for i, q := range batch.work {
		now, err := seen(batch.trees[i])
		if err != nil {
			return nil, err
		}
		// What builds on a suspect can't land without it.
		on := slices.ContainsFunc(batch.below[q.SHA], func(p Request) bool { return contains(found, p.SHA) })
		if on || was.settings != now.settings || !slices.Equal(was.keys, now.keys) {
			found = append(found, q)
		}
		was = now
	}
	return found, nil
}
