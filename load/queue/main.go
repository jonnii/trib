// Command queue compares ways to assemble batches under a steady stream of work.
// It models eligible, compatible requests whose checks pass. The engine's
// simulations cover Git, failures, dependencies and the watcher's actual decisions.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"text/tabwriter"
)

type options struct {
	changes, interval, batch, workers, floor, limit int
}

func main() {
	var o options
	var seeds int
	var experiment evidenceOptions
	evidence := flag.Bool("evidence", false, "compare five evidence strategies on a FIFO queue")
	flag.IntVar(&experiment.coverage, "coverage", 100, "percentage of synthetic changes with agent checks in -evidence")
	flag.IntVar(&experiment.shared, "shared", 50, "percentage of engine edits affecting all four parts when narrowed")
	flag.BoolVar(&experiment.keepTip, "keep-tip", false, "also charge for checking the original tip in parallel with changed predictions")
	flag.IntVar(&experiment.stopAt, "stop-at", 0, "keep branch evidence when this many pending edits affect a check (zero disables)")
	flag.StringVar(&experiment.trace, "trace", "", "read one evidence workload from a JSON array instead of generating streams")
	timings := flag.String("timings", "", "use measured fast check medians from trib bottlenecks -json")
	flag.IntVar(&seeds, "seeds", 20, "number of arrival streams to replay, starting at seed 1")
	flag.IntVar(&o.changes, "changes", 500, "requests in each stream")
	flag.IntVar(&o.interval, "interval", 5, "mean seconds between arrivals, zero for one burst")
	flag.IntVar(&o.batch, "batch", 64, "most requests per batch, zero for no limit")
	flag.IntVar(&o.workers, "slots", 8, "checks that can run at once")
	flag.IntVar(&o.floor, "floor", 6, "minimum ahead size for fixed, median and mean")
	flag.IntVar(&o.limit, "limit", 3, "most younger requests allowed to pass an older one in bounded orders")
	flag.Parse()
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "coverage", "shared", "changes", "interval", "seeds":
			if experiment.trace != "" {
				fmt.Fprintf(os.Stderr, "-%s cannot change a fixed trace\n", f.Name)
				os.Exit(2)
			}
		}
		switch f.Name {
		case "coverage", "shared", "keep-tip", "trace", "stop-at":
			if !*evidence {
				fmt.Fprintf(os.Stderr, "-%s requires -evidence\n", f.Name)
				os.Exit(2)
			}
		}
	})
	if experiment.coverage < 0 || experiment.coverage > 100 || experiment.shared < 0 || experiment.shared > 100 || experiment.stopAt < 0 ||
		seeds < 1 || o.changes < 1 || o.interval < 0 || o.batch < 0 || o.workers < 1 || o.floor < 1 || o.limit < 0 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}

	agent := seconds
	if *timings != "" {
		data, err := os.ReadFile(*timings)
		if err == nil {
			seconds, err = measured(data)
			if err == nil && *evidence {
				agent, err = measuredCosts(data, true)
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	slices.SortStableFunc(priority[:], func(i, j int) int { return seconds[j] - seconds[i] })
	out := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if *evidence {
		if err := experiment.compare(out, o, seeds, agent); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	} else {
		compareOrders(out, o, seeds)
	}
	if err := out.Flush(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func compareOrders(out *tabwriter.Writer, o options, seeds int) {
	fmt.Fprintln(out, "order\tahead\tmean s\tp95 s\tmax s\tlarge p95 s\tmax overtakes\tworker s/change\tfinish s")
	for _, order := range []string{"fifo", "small", "bounded-small", "bounded-base", "bounded-cost"} {
		for _, ahead := range []string{"off", "eager", "fixed", "median", "mean", "full"} {
			var r result
			for seed := 1; seed <= seeds; seed++ {
				r.play(stream(o, uint64(seed)), o, order, ahead)
			}
			n := float64(len(r.wait))
			fmt.Fprintf(out, "%s\t%s\t%.1f\t%d\t%d\t%s\t%d\t%.1f\t%.1f\n",
				order, ahead, float64(r.total)/n, p95(r.wait), slices.Max(r.wait),
				largeWait(r.large), r.passed, float64(r.worker)/n, float64(r.finish)/float64(seeds))
		}
	}
}

type request struct {
	arrival, base, lines int
	checks               int // bit set for each check whose inputs change
	passed               int // younger requests already in earlier batches
}

// Seconds per check, longest first. Four checks see the engine, one sees the
// page, and the rest see everything. Only affected checks have to run.
var seconds = [...]int{142, 131, 131, 116, 71, 54, 54, 51, 1}

// The masks below use stable indices even when the measured costs
// put the checks in a different order.
var priority = [...]int{0, 1, 2, 3, 4, 5, 6, 7, 8}

func measured(data []byte) ([len(seconds)]int, error) {
	return measuredCosts(data, false)
}

func measuredCosts(data []byte, agent bool) ([len(seconds)]int, error) {
	var report struct {
		Checks []struct {
			Stage, Check  string
			Usual, Commit float64
		}
	}
	var costs [len(seconds)]int
	if err := json.Unmarshal(data, &report); err != nil {
		return costs, err
	}
	names := [len(seconds)]string{"test", "test-2", "test-3", "test-4", "lint", "page", "test-packages", "vet", "format"}
	// The newer fast stage runs vet and lint sequentially as one job.
	// Keep the old reports usable without charging for both forms.
	timings := map[string]float64{}
	for _, c := range report.Checks {
		if c.Stage == "fast" {
			timings[c.Check] = c.Usual
			if agent && c.Commit > 0 {
				timings[c.Check] = c.Commit
			}
		}
	}
	if _, ok := timings["static-analysis"]; ok {
		names[4], names[7] = "static-analysis", ""
	}
	for i, name := range names {
		if name == "" {
			continue
		}
		if timings[name] <= 0 {
			return costs, fmt.Errorf("no successful fast/%s duration in timings", name)
		}
		costs[i] = max(1, int(math.Round(timings[name])))
	}
	return costs, nil
}

const (
	engine = 0b000001111
	page   = 0b000100000
	common = (1<<len(seconds) - 1) &^ (engine | page)
	large  = 500
)

func stream(o options, seed uint64) []request {
	rng := rand.New(rand.NewPCG(seed, 1))
	items := make([]request, o.changes)
	now := 0
	for i := range items {
		if i > 0 && o.interval > 0 {
			now += 1 + rng.IntN(2*o.interval-1)
		}
		lines := []int{5, 10, 20, 40, 80, 160, large}[rng.IntN(7)]
		area := []int{engine, engine, page, engine | page}[rng.IntN(4)]
		items[i] = request{arrival: now, base: now - rng.IntN(1800), lines: lines, checks: common | area}
	}
	return items
}

func cost(mask int) int {
	sum := 0
	for i, d := range seconds {
		if mask&(1<<i) != 0 {
			sum += d
		}
	}
	return sum
}

// take fills the batch without ever skipping a protected request. While
// choosing, charge a pass to each older request still in line. If it joins
// this same batch too, only passes from previous batches count for it.
func take(queue []request, size, limit int, order string) (batch, left []request) {
	if size >= len(queue) || order == "fifo" {
		n := min(size, len(queue))
		return queue[:n], queue[n:]
	}
	selected := 0
	for len(batch) < size {
		best, score := 0, 0
		for i, q := range queue {
			value := q.lines
			switch order {
			case "bounded-base":
				value = q.base
			case "bounded-cost":
				value = cost(q.checks &^ selected)
			}
			if i == 0 || value < score {
				best, score = i, value
			}
			if order != "small" && q.passed >= limit {
				break
			}
		}
		q := queue[best]
		selected |= q.checks
		batch = append(batch, q)
		for j := range queue[:best] {
			queue[j].passed++
		}
		queue = slices.Delete(queue, best, best+1)
	}
	return batch, queue
}

// threshold applies only to a successor. Round fractional sizes up.
func threshold(ahead string, floor int, history []int) int {
	if ahead == "eager" {
		return 1
	}
	h := history[max(0, len(history)-20):]
	n := len(h)
	if n == 0 {
		return floor
	}
	switch ahead {
	case "mean":
		sum := 0
		for _, v := range h {
			sum += v
		}
		return max(floor, (sum+n-1)/n)
	case "median":
		sorted := slices.Clone(h)
		slices.Sort(sorted)
		return max(floor, (sorted[(n-1)/2]+sorted[n/2]+1)/2)
	}
	return floor
}

type result struct {
	wait, large                   []int
	total, worker, finish, passed int
}

// play consumes input in arrival order, leaving skipped requests in place.
// All times are seconds. The active batch can have at most one successor.
// The successor can begin as soon as its grandparent lands and enough work
// has arrived. Once the active batch lands, even one request can go.
func (r *result) play(input []request, o options, order, ahead string) {
	if o.batch == 0 {
		o.batch = len(input)
	}
	free := make([]int, o.workers)
	var history []int
	earliest, finish, active := 0, 0, 0
	for len(input) > 0 {
		start := finish
		if ahead != "off" {
			need := threshold(ahead, o.floor, history)
			if ahead == "full" {
				need = o.batch
			}
			if need <= min(o.batch, len(input)) {
				start = min(finish, max(earliest, input[need-1].arrival, slices.Min(free)))
			}
		}
		start = max(start, input[0].arrival)
		n := 0
		for n < len(input) && input[n].arrival <= start {
			n++
		}
		batch, left := take(input[:n], o.batch, o.limit, order)
		// Count only requests still waiting after the whole batch was taken.
		for _, q := range left {
			r.passed = max(r.passed, q.passed)
		}
		// take leaves the remaining prefix sorted by arrival.
		input = append(left, input[n:]...)
		if active > 0 {
			history = append(history, active)
		}
		active = len(batch)
		earliest = max(finish, start)
		mask := 0
		for _, q := range batch {
			mask |= q.checks
		}
		finish = reserve(free, start, mask)
		r.worker += cost(mask)
		for _, q := range batch {
			w := finish - q.arrival
			r.wait = append(r.wait, w)
			if q.lines >= large {
				r.large = append(r.large, w)
			}
			r.total += w
		}
	}
	r.finish += finish
}

// Reserve each check on the first free slot. Earlier batches keep all
// reservations, so a successor can use spare slots but never delay its parent.
func reserve(free []int, start, mask int) int {
	for _, i := range priority {
		d := seconds[i]
		if d == 0 || mask&(1<<i) == 0 {
			continue
		}
		slot := slices.Index(free, slices.Min(free))
		free[slot] = max(free[slot], start) + d
	}
	return slices.Max(free)
}

func p95(values []int) int {
	slices.Sort(values)
	return values[(95*len(values)-1)/100]
}

func largeWait(values []int) string {
	if len(values) == 0 {
		return "-"
	}
	return fmt.Sprint(p95(values))
}
