package server

import (
	"fmt"

	"github.com/jonnii/trib/internal/engine"
)

// grouped says for each event what it is a step of, so that the page can show that as one
// thing. That is one of these:
//
//   - work on its way to land, from when it was handed over until it landed or came back
//   - a stage that checks a commit
//   - a promotion, with what its stage did about the commit
//
// The checks that work has to pass can be about several pieces of work at once, and are a
// step of each. Events that stand alone have nothing.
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
	)
	for i, e := range events {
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
	return all
}
