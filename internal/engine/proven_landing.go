package engine

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A merge that lands work says which version of trib made it, and how many checks that
// version ran for it. So whether a version can land work is in the history of the branch,
// and outlives the watcher that did it.

// landedBy is what a landing's trailer says about that.
func landedBy(version string, checked int) string {
	if !isID(version) {
		return "" // it was built from who knows what
	}
	return fmt.Sprintf(" trib=%s checked=%d", version, checked)
}

// ranChecks counts the checks of a landing that this watcher has an answer to of its own.
func (l *lander) ranChecks(checks []plannedCheck) (n int) {
	for _, c := range checks {
		if c.evidence == "" && !l.recovered[c.key] {
			n++
		}
	}
	return n
}

// landedWork says whether a version of trib has landed work up to head that it had to check.
// Work that comes with all of its evidence says little: a version that can't get an answer
// from any check lands that too.
func (r Repo) landedWork(version, head string) (bool, error) {
	out, err := r.git("log", "--first-parent", "--fixed-strings", "--grep= trib="+version+" ",
		"-z", "--format=%ce%x20"+trailers(landedTrailer), "--end-of-options", version+".."+head, "--")
	if err != nil {
		return false, err
	}
	for entry := range strings.SplitSeq(out, "\x00") {
		fields := strings.Fields(entry)
		if len(fields) == 0 || fields[0] != tribAddress || !slices.Contains(fields, "trib="+version) {
			continue
		}
		for _, f := range fields {
			if value, ok := strings.CutPrefix(f, "checked="); ok {
				if n, err := strconv.Atoi(value); err == nil && n > 0 {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

const (
	// lacksLanding is what a version hasn't done that has to land work.
	lacksLanding = "landed work that it had to check"
	// landingCheck stands for that among the checks of a stage. No check can have this name.
	landingCheck = "landing work"
	judgeEvery   = time.Minute
)

// judgeLanding fails a stage whose environment should have landed work by now, or takes that
// back. While there is nothing to land, there is nothing to say.
func (t *Trib) judgeLanding(branch, ref string, p *plan, now time.Time) error {
	if now.Sub(t.judged) < judgeEvery {
		return nil
	}
	t.judged = now
	head, err := t.repo.commit(ref)
	if err != nil {
		return err
	}
	why, err := t.landsNothing(branch, head, p.stage, p.landing, now)
	if err != nil {
		return err
	}
	said, blamed := t.live.saidOfLanding(p.landing)
	switch {
	case why != "" && !said:
		fmt.Fprintf(t.out, "%s failed in %s: %s\n", short(p.landing), p.stage.Name, why)
		t.live.update(func(rep *Report) {
			rep.Target, rep.State = p.landing, "failed"
			rep.Checks = append(slices.DeleteFunc(slices.Clone(rep.Checks), func(c CheckStatus) bool { return c.Name == landingCheck }),
				CheckStatus{Name: landingCheck, State: CheckStateFailed})
		})
		t.live.broke(p.landing, []plannedCheck{{name: landingCheck}}, why)
	case why == "" && blamed:
		fmt.Fprintf(t.out, "%s may still land work in %s\n", short(p.landing), p.stage.Name)
		t.live.update(func(rep *Report) {
			rep.State = "passed"
			rep.Checks = slices.DeleteFunc(slices.Clone(rep.Checks), func(c CheckStatus) bool { return c.Name == landingCheck })
		})
		t.live.mended(p.landing)
	}
	return nil
}

// saidOfLanding says whether the report has a version failing for that, and whether an outage
// goes on because of it, which a watcher that just started also knows.
func (r *reporter) saidOfLanding(version string) (said, blamed bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o := r.report.outage()
	return r.report.State == "failed" && r.report.Target == version,
		o != nil && o.Latest == version && slices.Contains(o.Checks, landingCheck)
}

// landsNothing says that work has been in line for too long since a version began to run in
// an environment, and nothing landed or was handed back. The limit is that of DialLanding.
func (t *Trib) landsNothing(branch, head string, stage Stage, version string, now time.Time) (why string, err error) {
	config, err := t.repo.config(head)
	if err != nil {
		return "", err
	}
	events, err := t.Events(branch)
	if err != nil {
		return "", err
	}
	// Its checks begin as soon as it runs there.
	var began time.Time
	for _, e := range slices.Backward(events) {
		if e.Kind == StageChecking && e.Stage == stage.Name && e.Commit == version {
			began = e.Time
			break
		}
	}
	if began.IsZero() || now.Sub(began) <= quietLimit {
		return "", nil
	}
	q, err := t.repo.queue(branch, head)
	if err != nil {
		return "", err
	}
	first, err := t.repo.report(config.Stages[0].Name)
	if err != nil {
		return "", err
	}
	if q.Pause.landing() || q.Stopped != nil || first.State == "failed" {
		return "", nil // that is why, and it says so itself
	}
	usual, err := t.usualChecks(head, config.Stages[0].Checks, now)
	if err != nil {
		return "", err
	}
	f := flowOf(events, nil)
	f.settle(q.Requests)
	quiet := min(f.quiet(now), now.Sub(began))
	if quiet <= landingLimit(normal{checks: usual}.slowest()) {
		return "", nil
	}
	return fmt.Sprintf("work has been in line for %s, and nothing landed or was handed back since %s runs there",
		quiet.Round(time.Minute), short(version)), nil
}
