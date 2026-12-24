package engine

import (
	"fmt"
	"io"
	"os"
	"time"
)

type landProgress struct {
	pollProgress
	terminal bool
	clock    string
	printed  time.Time
}

func newLandProgress(out io.Writer) *landProgress {
	p := &landProgress{pollProgress: pollProgress{out: out}}
	writer := out
	if locked, ok := out.(*lockedWriter); ok {
		writer = locked.w
	}
	if f, ok := writer.(*os.File); ok && os.Getenv("TERM") != "dumb" {
		info, err := f.Stat()
		p.terminal = err == nil && info.Mode()&os.ModeCharDevice != 0
	}
	return p
}

// Keep the clock on its own short line so a wrapped branch or check list
// never gets overwritten. Clear it before printing a result or diagnostic.
func (p *landProgress) clear() {
	if p.clock != "" {
		fmt.Fprint(p.out, "\r\033[K")
		p.clock = ""
	}
}

func (p *landProgress) say(line string) {
	p.clear()
	p.pollProgress.say(line)
}

// A worker reports the first request of a batch. Resolve its attempt ID,
// since a branch can be handed over more than once at the same commit.
func (q *Queue) otherChecks() string {
	w := q.Worker
	if w == nil {
		return ""
	}
	if w.State == WorkerStateQuiet {
		return ", worker reports stopped"
	}
	for _, other := range q.Requests {
		if other.State != QueueStateChecking || w.Request == "" || other.id() != w.Request {
			continue
		}
		label := ", checking " + other.Branch
		if len(w.Checks) == 0 {
			return label
		}
		passed, failed := 0, 0
		for _, c := range w.Checks {
			if c.State == CheckStateFailed {
				failed++
			} else if c.State == CheckStatePassed || c.Evidence != "" {
				passed++
			}
		}
		label += fmt.Sprintf(" (%d/%d passed", passed, len(w.Checks))
		if failed > 0 {
			label += fmt.Sprintf(", %d failed", failed)
		}
		return label + ")"
	}
	return ""
}

func (p *landProgress) report(q *Queue, mine *Request, target string, ahead int, now time.Time) {
	var line, clock string
	if mine.State == QueueStateChecking {
		line = "checking " + mine.Branch + " merged with " + target
		beside := mine.Ahead+mine.Among > 0
		switch detail := q.Worker.progressAt(time.Time{}); {
		case mine.Ahead > 0:
			line = fmt.Sprintf("checking %s ahead of its turn, on top of %d that aren't on %s yet", mine.Branch, mine.Ahead, target)
		case beside:
			line += fmt.Sprintf(", in a group of %d beside others", mine.Among)
		case detail != "":
			line += ", " + detail
		}
		if !mine.Since.IsZero() {
			clock = "checking for " + max(0, now.Sub(mine.Since)).Round(time.Second).String()
		}
		if w := q.Worker; w != nil && clock != "" && !beside {
			if left := w.remaining(now); left > 0 {
				clock += ", about " + left.String() + " left"
			}
		}
	} else {
		line = fmt.Sprintf("%s queued, %d ahead", mine.Branch, ahead) + q.otherChecks()
		if !mine.Time.IsZero() {
			clock = "queued for " + max(0, now.Sub(mine.Time)).Round(time.Second).String()
		}
	}
	p.display(line, clock, now)
}

// Compare only the state, never the elapsed time or forecast.
func (p *landProgress) display(line, clock string, now time.Time) {
	if p.terminal {
		if line != p.last {
			p.say(line)
		}
		if clock != p.clock {
			fmt.Fprint(p.out, "\r\033[K", clock)
			p.clock = clock
		}
		return
	}
	if line == p.last && now.Sub(p.printed) < time.Minute {
		return
	}
	p.last, p.printed = line, now
	if clock != "" {
		line += ", " + clock
	}
	fmt.Fprintln(p.out, line)
}
