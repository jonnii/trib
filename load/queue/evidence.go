package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
)

// edit describes the same work before any policy chooses what to verify.
// Times are seconds on the stream's clock. Part zero touches shared engine code.
type edit struct {
	Ready    int    `json:"ready"`
	Base     int    `json:"base"`
	Area     string `json:"area"`
	Part     int    `json:"part"`
	Evidence bool   `json:"evidence"`
}

func readTrace(file string) ([]edit, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var edits []edit
	if err := json.Unmarshal(data, &edits); err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, fmt.Errorf("empty evidence trace")
	}
	for i, e := range edits {
		if e.Ready < 0 || e.Base > e.Ready || e.Part < 0 || e.Part > 4 || e.mask(false) == 0 || e.Part != 0 && e.mask(false)&engine == 0 {
			return nil, fmt.Errorf("invalid evidence trace entry %d: %+v", i+1, e)
		}
	}
	return edits, nil
}

func (e edit) mask(narrow bool) int {
	parts := engine
	if narrow && e.Part != 0 {
		parts = 1 << (e.Part - 1)
	}
	switch e.Area {
	case "engine":
		return common | parts
	case "page":
		return common | page
	case "both":
		return common | parts | page
	case "other":
		return common
	}
	return 0
}

func editsFor(o options, seed uint64, coverage, shared int) []edit {
	// Draw separately so changing coverage never changes the arrivals or areas.
	rng := rand.New(rand.NewPCG(seed, 2))
	edits := make([]edit, o.changes)
	for i, q := range stream(o, seed) {
		e := edit{Ready: q.arrival, Base: q.base, Evidence: rng.IntN(100) < coverage}
		switch q.checks & (engine | page) {
		case engine:
			e.Area = "engine"
		case page:
			e.Area = "page"
		case engine | page:
			e.Area = "both"
		}
		share, part := rng.IntN(100), 1+rng.IntN(4)
		if q.checks&engine != 0 && share >= shared {
			e.Part = part
		}
		edits[i] = e
	}
	return edits
}

type evidenceOptions struct {
	coverage, shared, stopAt int
	keepTip                  bool
	trace                    string
}

type strategy struct {
	name                    string
	latest, predict, narrow bool
}

var strategies = []strategy{
	{name: "branch"},
	{name: "latest", latest: true},
	{name: "predict", latest: true, predict: true},
	{name: "narrow", narrow: true},
	{name: "narrow+predict", latest: true, predict: true, narrow: true},
}

type submission struct {
	edit
	checks, handed, landed int
}

type evidenceResult struct {
	wait, total                 []int
	batches, clear              int
	affected, landing, agent    int // worker seconds
	predictions, misses, wasted int // changed inputs tried at commit, misses, seconds lost
}

// Each edit contributes unique content. FIFO and no withdrawals mean that
// every snapshot of one check's inputs is a prefix of its previous edits.
// The agent can see work handed over before it starts, including an active
// batch, but can't know about other agents still preparing their commits.
func (p strategy) snapshot(prior []*submission, q *submission, stopAt int) (base, checked int) {
	landedBy := func(at int) int {
		return sort.Search(len(prior), func(i int) bool { return prior[i].landed > at })
	}
	base = landedBy(q.Base)
	if !p.latest {
		return base, base
	}
	checked = landedBy(q.Ready)
	queued := sort.Search(len(prior), func(i int) bool { return prior[i].handed >= q.Ready })
	if stopAt > 0 && queued-checked >= stopAt {
		return base, base
	}
	if p.predict {
		checked = max(checked, queued)
	}
	return base, checked
}

func prepare(edits []edit, p strategy, agent [len(seconds)]int) ([]submission, int) {
	work := 0
	queue := make([]submission, len(edits))
	for i, e := range edits {
		q := submission{edit: e, checks: e.mask(p.narrow), handed: e.Ready, landed: math.MaxInt}
		if e.Evidence {
			for j, d := range agent {
				if q.checks&(1<<j) != 0 {
					work += d
					q.handed = max(q.handed, e.Ready+d)
				}
			}
		}
		queue[i] = q
	}
	slices.SortStableFunc(queue, func(a, b submission) int { return cmp.Compare(a.handed, b.handed) })
	return queue, work
}

func (r *evidenceResult) play(edits []edit, o options, p strategy, agent [len(seconds)]int, settings evidenceOptions) {
	queue, work := prepare(edits, p, agent)
	r.agent += work
	free := make([]int, o.workers)
	var history [len(seconds)][]*submission
	finish := 0
	for len(queue) > 0 {
		start := max(queue[0].handed, finish)
		n := 0
		for n < len(queue) && queue[n].handed <= start && (o.batch == 0 || n < o.batch) {
			n++
		}
		batch := queue[:n]
		queue = queue[n:]
		// An earlier member can't know about a later member at commit time.
		var last [len(seconds)]int
		mask := 0
		for i, q := range batch {
			mask |= q.checks
			for j := range seconds {
				if q.checks&(1<<j) != 0 {
					last[j] = i
				}
			}
		}
		needed := mask
		for i := range batch {
			q := &batch[i]
			for j, d := range seconds {
				if d == 0 || q.checks&(1<<j) == 0 {
					continue
				}
				prior := history[j]
				history[j] = append(prior, q)
				if !q.Evidence {
					continue
				}
				base, checked := p.snapshot(prior, q, settings.stopAt)
				// A proof covers the final input only if it saw every earlier
				// edit of this check and nothing later in the batch changes it.
				hit := checked == len(prior) && i == last[j]
				if hit {
					needed &^= 1 << j
				}
				if checked > base {
					// The agent tested different inputs. Optionally also pay for
					// checking the original tip in parallel.
					r.predictions++
					if settings.keepTip {
						r.agent += agent[j]
					}
					if !hit {
						r.misses++
						r.wasted += agent[j]
					}
				}
			}
		}
		r.batches++
		if cost(needed) == 0 {
			r.clear++
		}
		r.affected += cost(mask)
		r.landing += cost(needed)
		finish = max(start, reserve(free, start, needed))
		for i := range batch {
			q := &batch[i]
			q.landed = finish
			r.wait = append(r.wait, finish-q.handed)
			r.total = append(r.total, finish-q.Ready)
		}
	}
}

func (settings evidenceOptions) compare(out io.Writer, o options, seeds int, agent [len(seconds)]int) error {
	var fixed []edit
	if settings.trace != "" {
		var err error
		fixed, err = readTrace(settings.trace)
		if err != nil {
			return err
		}
		seeds = 1
	}
	results := make([]evidenceResult, len(strategies))
	for seed := 1; seed <= seeds; seed++ {
		edits := fixed
		if edits == nil {
			edits = editsFor(o, uint64(seed), settings.coverage, settings.shared)
		}
		for i, p := range strategies {
			results[i].play(edits, o, p, agent, settings)
		}
	}
	fmt.Fprintln(out, "strategy\treuse\tclear/batches\tmiss/tries\twaste s\tagent s\tland s\ttotal s\twait p95 s\tend p95 s")
	for i, r := range results {
		n := float64(len(r.wait))
		fmt.Fprintf(out, "%s\t%.1f%%\t%d/%d\t%d/%d\t%.1f\t%.1f\t%.1f\t%.1f\t%d\t%d\n", strategies[i].name,
			100*float64(r.affected-r.landing)/float64(r.affected), r.clear, r.batches, r.misses, r.predictions,
			float64(r.wasted)/n, float64(r.agent)/n, float64(r.landing)/n, float64(r.agent+r.landing)/n, p95(r.wait), p95(r.total))
	}
	_, err := fmt.Fprintf(out, "\nEdits compared  %d\nReuse is the share of affected check time saved. Worker seconds are per change.\n", len(results[0].wait))
	return err
}
