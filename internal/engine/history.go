package engine

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// History is what the charts behind the dials are drawn from. The landings are in the
// commits, so they stay when the events are gone.
type History struct {
	Landings []PastLanding `json:"landings"` // oldest first
	Failed   []FailedRun   `json:"failed"`   // landing runs, newest first, as far as the events go back
	Checks   []string      `json:"checks"`   // that work needs to land now
}

// PastLanding is how one piece of work got onto the branch. Times are in seconds.
type PastLanding struct {
	Commit string `json:"commit"`
	Title  string `json:"title"`
	Author string `json:"author"`
	Makers
	Time    time.Time `json:"time"`
	Seconds float64   `json:"seconds"` // from the handover
	Run     string    `json:"run,omitempty"`
	// These add up to Seconds. An older trib didn't record them.
	Phases *PastPhases `json:"phases,omitempty"`
	// Ran has the checks that this commit has evidence of. The rest was known already, or
	// is in another commit of the same run.
	Ran map[string]float64 `json:"ran,omitempty"`
	// Evidence is "some" if the work came with evidence of a check, and "none" if not. It is
	// empty if no check needs what the work changed.
	Evidence string `json:"evidence,omitempty"`
}

// PastPhases is LandingPhases for the page, where Again isn't a part of Queue.
type PastPhases struct {
	Approval float64 `json:"approval"`
	Queue    float64 `json:"queue"`
	Again    float64 `json:"again"`
	Checks   float64 `json:"checks"` // and the merge, which takes no time to speak of
}

// FailedRun is a landing run that landed nothing.
type FailedRun struct {
	Run    string    `json:"run"`
	Time   time.Time `json:"time"`
	Title  string    `json:"title"`
	Among  int       `json:"among"`
	Checks []string  `json:"checks"`
}

const (
	historyTime = 3 * 24 * time.Hour
	historyMost = 600
	failedMost  = 10
)

// History returns how work got onto a branch lately. The head is a commit on that.
func (t *Reader) History(branch, head string) (*History, error) {
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	h := &History{Failed: []FailedRun{}, Checks: config.Stages[0].Checks}
	if h.Landings, err = t.repo.pastLandings(head); err != nil {
		return nil, err
	}
	if err := t.repo.markProven(head, h.Landings, config.Needed()); err != nil {
		return nil, err
	}
	events, err := t.Events(branch)
	if err != nil {
		return nil, err
	}
	for i := len(events) - 1; i >= 0 && len(h.Failed) < failedMost; i-- {
		if e := events[i]; e.Kind == RunEnded && failedRun(e.State) {
			h.Failed = append(h.Failed, FailedRun{Run: e.Run, Time: e.Time, Title: e.Title, Among: max(1, e.Among), Checks: e.Checks})
		}
	}
	return h, nil
}

func (r Repo) pastLandings(head string) ([]PastLanding, error) {
	out, err := r.git("log", "--first-parent", fmt.Sprint("--max-count=", historyMost), "--since="+time.Now().Add(-historyTime).Format(time.RFC3339),
		"--grep=^"+landedTrailer+": ", "-z", "--format=%H%x00%cI%x00%an%x00"+trailers(landedTrailer)+"%x00%B", "--end-of-options", head, "--")
	if err != nil {
		return nil, err
	}
	past := []PastLanding{}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for ; len(fields) >= 5; fields = fields[5:] {
		var l Landing
		if !l.read(fields[3]) || l.Request == "" {
			continue
		}
		_, body, _ := strings.Cut(fields[4], "\n")
		title, _, _ := strings.Cut(strings.TrimSpace(body), "\n")
		p := PastLanding{Commit: fields[0], Title: title, Author: fields[2], Makers: readMakers(said(fields[4], agentTrailer), said(fields[4], personTrailer)).or(fields[2]), Seconds: l.Waited, Run: l.Run}
		p.Time, _ = time.Parse(time.RFC3339, fields[1])
		if in := readPhases(fields[3], l.Waited); in != nil {
			p.Phases = &PastPhases{Approval: in.Approval.Seconds(), Queue: (in.Queue - in.Retries).Seconds(), Again: in.Retries.Seconds(), Checks: (in.Verification + in.Merge).Seconds()}
		}
		for _, e := range parseTrailers(fields[4]) {
			if e.run > 0 {
				if p.Ran == nil {
					p.Ran = map[string]float64{}
				}
				p.Ran[e.check] = e.run.Seconds()
			}
		}
		past = append(past, p)
	}
	slices.Reverse(past)
	return past, nil
}

// checksOfLandings returns how long each check took that ran to land work since then.
func (r Repo) checksOfLandings(head string, since time.Time) (map[string][]measured, error) {
	out, err := r.git("log", "--first-parent", "--since="+since.Format(time.RFC3339), "--grep=^"+landedTrailer+": ", "-z", "--format=%cI%x00%B", "--end-of-options", head, "--")
	if err != nil {
		return nil, err
	}
	ran := map[string][]measured{}
	fields := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for ; len(fields) >= 2; fields = fields[2:] {
		at, err := time.Parse(time.RFC3339, fields[0])
		if err != nil {
			continue
		}
		for _, e := range parseTrailers(fields[1]) {
			if e.run > 0 {
				ran[e.check] = append(ran[e.check], measured{at, e.run})
			}
		}
	}
	return ran, nil
}
