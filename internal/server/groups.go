package server

import (
	"cmp"
	"fmt"

	"github.com/jonnii/trib/internal/engine"
)

// grouped says for each event what it is a step of, so that the page can show that as one
// thing. That is one of these:
//
//   - a landing run, with the work in it, its checks and what came of them. That work was
//     handed over is a step of the first run that it was in.
//   - work on its way to land that no run has tried yet
//   - a stage that checks a commit
//   - a promotion, with what its stage did about the commit
//
// Events from before trib wrote down the runs only say which work they are about. There,
// work on its way is one thing until it landed or came back, and the checks for several
// pieces of work are a step of each. Events that stand alone have nothing.
func grouped(events []engine.Event) [][]string {
	// The stage that work passes to land is the first one to say something about the commit
	// it landed as, and does that shortly before.
	landed, first := map[string]bool{}, map[string]string{}
	for _, e := range events {
		if e.Kind == engine.WorkLanded {
			landed[e.Commit] = true
		}
		if e.Stage != "" && e.Branch == "" && e.Commit != "" && first[e.Commit] == "" {
			first[e.Commit] = e.Stage
		}
	}
	var (
		all       = make([][]string, len(events))
		way       = map[string]string{}   // what a branch is on its way in, if it is
		together  = map[string][]string{} // the branches that a branch was last checked with
		trial     []string                // the branches of the newest of those
		landedIn  = map[string]string{}   // the same for the commit it landed as
		promoted  = map[string]string{}   // by stage and commit
		stageLast = map[string]string{}   // what a stage did last
		gate      = map[int]string{}      // the events that belong to where a commit landed
		tried     = map[string]string{}   // the run that work on its way got into
	)
	for i, e := range events {
		if e.Run != "" {
			run := runOf(e)
			all[i] = []string{run}
			if before := way[e.Branch]; before != "" {
				tried[before] = run
				delete(way, e.Branch)
			}
			if e.Kind == engine.WorkLanded {
				landedIn[e.Commit] = run
			}
			continue
		}
		switch e.Kind {
		case engine.WorkHandedOver, engine.WorkHeld, engine.WorkReleased, engine.WorkChecking, engine.WorkLanded, engine.WorkReturned, engine.WorkPrioritized:
			if way[e.Branch] == "" {
				way[e.Branch] = fmt.Sprintf("landing %d", e.N)
			}
			all[i] = []string{way[e.Branch]}
		case engine.WorkDropped, engine.WorkGone:
			if way[e.Branch] != "" {
				all[i] = []string{way[e.Branch]}
			}
		}
		switch e.Kind {
		case engine.WorkChecking:
			// They are written down one after the other.
			if i == 0 || events[i-1].Kind != engine.WorkChecking || len(trial) >= events[i-1].Among {
				trial = nil
			}
			trial = append(trial, e.Branch)
			for _, branch := range trial {
				together[branch] = trial
			}
		case engine.WorkLanded:
			landedIn[e.Commit] = way[e.Branch]
			delete(way, e.Branch)
		case engine.WorkReturned, engine.WorkDropped, engine.WorkGone:
			delete(way, e.Branch)
		case engine.PromotionChanged:
			key := "promotion " + e.ID
			promoted[e.Stage+" "+e.Commit] = key
			all[i] = []string{key}
		case engine.SearchStarted, engine.SearchAnswered:
			if last := stageLast[e.Stage]; last != "" {
				all[i] = []string{last}
			}
		case engine.StageChecking, engine.StagePassed, engine.StageFailed, engine.StageStuck, engine.StageUnstuck, engine.EnvironmentChanged,
			engine.CheckStarted, engine.CheckPassed, engine.CheckFailed, engine.CheckSkipped:
			if e.Branch != "" {
				for _, branch := range together[e.Branch] {
					if way[branch] != "" {
						all[i] = append(all[i], way[branch])
					}
				}
				continue
			}
			if e.Commit == "" {
				continue
			}
			key := promoted[e.Stage+" "+e.Commit]
			if key == "" {
				key = "stage " + e.Stage + " " + e.Commit
				if landed[e.Commit] && first[e.Commit] == e.Stage {
					gate[i] = e.Commit
				}
			}
			stageLast[e.Stage] = key
			all[i] = []string{key}
		}
	}
	for i, commit := range gate {
		all[i] = []string{landedIn[commit]}
	}
	for _, of := range all {
		for i := range of {
			of[i] = cmp.Or(tried[of[i]], of[i])
		}
	}
	return all
}

func runOf(e engine.Event) string { return "run " + e.Run }

// around returns the run that somebody looks at, the one it was split from, and those that
// what it left undone was tried in next.
func around(events []engine.Event, run string) map[string]bool {
	found, left := map[string]bool{"run " + run: true}, map[string]bool{}
	for _, e := range events {
		switch {
		case e.Run == run && e.Branch != "":
			left[e.Branch] = e.Kind != engine.WorkLanded && e.Kind != engine.WorkReturned
		case e.Run != "" && left[e.Branch]:
			found[runOf(e)] = true
			left[e.Branch] = false
		}
		if e.Run == run && e.From != "" {
			found["run "+e.From] = true
		}
		if e.From == run {
			found[runOf(e)] = true
		}
	}
	return found
}

// batchChecks fills in progress for groups beside the landing. The worker's
// check list belongs only to the landing. Each group reports its own events,
// including retries, under the same run ID for all requests in the group.
func batchChecks(queue *engine.Queue, happened func() []engine.Event) map[string][]engine.CheckStatus {
	if queue == nil {
		return nil
	}
	active := make(map[string][]engine.CheckStatus)
	for _, r := range queue.Requests {
		if r.State == engine.QueueStateChecking && r.Run != "" && (r.Among > 0 || r.Ahead > 0) {
			active[r.Run] = nil
		}
	}
	if len(active) == 0 {
		return nil
	}
	events := happened()
	seen := make(map[[2]string]bool)
	for i := len(events) - 1; i >= 0; i-- {
		e := &events[i]
		checks, ok := active[e.Run]
		key := [2]string{e.Run, e.Check}
		if !ok || e.Check == "" || seen[key] {
			continue
		}
		c := engine.CheckStatus{Name: e.Check, Seconds: e.Seconds}
		switch e.Kind {
		case engine.CheckStarted:
			started := e.Time
			c.State, c.Started = engine.CheckStateRunning, &started
		case engine.CheckPassed:
			c.State = engine.CheckStatePassed
		case engine.CheckSkipped:
			c.State, c.Evidence, c.Reused = engine.CheckStatePassed, e.Evidence, e.Evidence == ""
		case engine.CheckFailed:
			c.State = engine.CheckStateFailed
		default:
			continue
		}
		seen[key] = true
		active[e.Run] = append(checks, c)
	}
	return active
}
