package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// event has what this needs of the events that trib events -json prints.
type event struct {
	Time     time.Time `json:"time"`
	Kind     string    `json:"kind"`
	Branch   string    `json:"branch"`
	Commit   string    `json:"commit"`
	Title    string    `json:"title"`
	By       string    `json:"by"`
	Stage    string    `json:"stage"`
	Check    string    `json:"check"`
	Checks   []string  `json:"checks"`
	Evidence string    `json:"evidence"`
	Why      string    `json:"why"`
	Seconds  float64   `json:"seconds"`
	Among    int       `json:"among"`
	ID       string    `json:"id"`
	State    string    `json:"state"`
	Run      string    `json:"run"`
	Base     string    `json:"base"`
}

// result is one of the words that OpenTelemetry has for how a pipeline or a task ended.
type result string

const (
	success      result = "success"
	failure      result = "failure"
	cancellation result = "cancellation"
	skip         result = "skip"
)

// trace is everything that happened to one piece of work, from when it was handed over until
// it landed or not. What was checked together with other work is in the trace of each.
type trace struct {
	id       string // 32 hex digits
	request  string // what the landing request is called, if it is known
	root     span
	children []span
}

type span struct {
	name       string
	id, parent string // 16 hex digits
	start, end time.Time
	result     result
	why        string // it failed
	run        string // the landing run that it is about, for a link
	task       bool   // whether it is a check
	attributes []attribute
}

type attribute struct {
	key   string
	value any // a string or an int
}

// piece is work that waits to land.
type piece struct {
	branch, commit, title, by string
	request                   string
	began, last               time.Time
	runs                      []*landingRun
	holds                     []hold
}

type hold struct {
	why        string
	start, end time.Time
}

// landingRun is one go at landing one or more pieces.
type landingRun struct {
	id, base, state, why string
	among                int
	start, last, end     time.Time
	checks               []checkRun
}

type checkRun struct {
	name, stage, evidence string
	start, end            time.Time
	result                result // empty while it runs
}

// tracer puts events together.
type tracer struct {
	open []*piece // in the order that they were handed over
	runs map[string]*landingRun
	told time.Time // when it last forgot
}

func newTracer() *tracer { return &tracer{runs: map[string]*landingRun{}} }

// memory is how long to keep what nothing was heard of. If that lands after all, the event
// says how long it had waited.
const memory = 7 * 24 * time.Hour

// Commits that a branch has gone on from are shown as branch@commit.
var earlier = regexp.MustCompile(`@[0-9a-f]{7,64}$`)

// take returns the trace of what an event ended, if it ended any.
func (t *tracer) take(e event) (trace, bool) {
	e.Branch = earlier.ReplaceAllString(e.Branch, "")
	t.forget(e.Time)
	r := t.run(e)
	if strings.HasPrefix(e.Kind, "check-") {
		if r != nil {
			r.check(e)
		}
		return trace{}, false
	}
	if e.Kind == "run-ended" && r != nil {
		r.state, r.why, r.end = e.State, e.Why, e.Time
		return trace{}, false
	}
	if e.Branch == "" {
		return trace{}, false
	}
	switch e.Kind {
	case "work-handed-over":
		if p := t.find(e); p == nil || p.commit != e.Commit {
			t.add(e)
		} else if p.request == "" {
			p.request = e.ID
		}
	case "work-checking":
		p := t.known(e)
		p.release(e.Time)
		if r != nil && !slices.Contains(p.runs, r) {
			p.runs = append(p.runs, r)
		}
	case "work-held":
		p := t.known(e)
		p.release(e.Time)
		p.holds = append(p.holds, hold{why: e.Why, start: e.Time})
	case "work-released":
		if p := t.find(e); p != nil {
			p.release(e.Time)
		}
	case "work-landed":
		return t.close(t.known(e), e, success), true
	case "work-returned":
		return t.close(t.known(e), e, failure), true
	case "work-dropped", "work-gone":
		// Most of these are about work that was never handed over, or has landed.
		if p := t.find(e); p != nil {
			return t.close(p, e, cancellation), true
		}
	}
	return trace{}, false
}

func (t *tracer) run(e event) *landingRun {
	if e.Run == "" {
		return nil
	}
	r := t.runs[e.Run]
	if r == nil {
		r = &landingRun{id: e.Run, start: e.Time}
		t.runs[e.Run] = r
	}
	r.last = e.Time
	if r.base == "" {
		r.base = e.Base
	}
	r.among = max(r.among, e.Among)
	return r
}

func (r *landingRun) check(e event) {
	i := len(r.checks) - 1
	for i >= 0 && (r.checks[i].name != e.Check || r.checks[i].result != "") {
		i--
	}
	if i < 0 {
		// Without news of its start, it says how long it took.
		start := e.Time.Add(-time.Duration(e.Seconds * float64(time.Second)))
		r.checks = append(r.checks, checkRun{name: e.Check, stage: e.Stage, start: start})
		i = len(r.checks) - 1
	}
	c := &r.checks[i]
	switch e.Kind {
	case "check-passed":
		c.result, c.end = success, e.Time
	case "check-failed":
		c.result, c.end = failure, e.Time
	case "check-skipped":
		c.result, c.end, c.evidence = skip, e.Time, e.Evidence
	}
}

func (t *tracer) add(e event) *piece {
	p := &piece{branch: e.Branch, commit: e.Commit, title: e.Title, by: e.By, request: e.ID, began: e.Time, last: e.Time}
	t.open = append(t.open, p)
	return p
}

// find returns the piece that an event is about. One about a landing has the merge instead of
// the commit, so then the run decides, or else what was handed over first.
func (t *tracer) find(e event) *piece {
	var found *piece
	best := 0
	for _, p := range t.open {
		if p.branch != e.Branch {
			continue
		}
		score := 1
		if p.commit == e.Commit {
			score = 3
		} else if e.Run != "" && slices.ContainsFunc(p.runs, func(r *landingRun) bool { return r.id == e.Run }) {
			score = 2
		}
		if score > best {
			found, best = p, score
		}
	}
	return found
}

// known also makes up for a piece whose hand-over wasn't among the events.
func (t *tracer) known(e event) *piece {
	p := t.find(e)
	if p == nil {
		p = t.add(e)
		p.request = ""
		if e.Kind == "work-landed" {
			p.began = e.Time.Add(-time.Duration(e.Seconds * float64(time.Second)))
			if r := t.runs[e.Run]; r != nil {
				p.runs = append(p.runs, r)
			}
		}
	}
	p.last = e.Time
	return p
}

func (p *piece) release(at time.Time) {
	if n := len(p.holds); n > 0 && p.holds[n-1].end.IsZero() {
		p.holds[n-1].end = at
	}
}

func (t *tracer) forget(now time.Time) {
	if now.Sub(t.told) < time.Hour {
		return
	}
	t.told = now
	t.open = slices.DeleteFunc(t.open, func(p *piece) bool { return now.Sub(p.last) > memory })
	for id, r := range t.runs {
		if now.Sub(r.last) > memory {
			delete(t.runs, id)
		}
	}
}

func (t *tracer) close(p *piece, e event, how result) trace {
	t.open = slices.DeleteFunc(t.open, func(o *piece) bool { return o == p })
	p.release(e.Time)
	// The same events give the same ids, so sending them twice doesn't make another trace.
	it := trace{id: digest(32, p.branch, p.commit, p.request, p.began.UTC().Format(time.RFC3339Nano)), request: p.request}
	id := func(path ...string) string { return digest(16, append([]string{it.id}, path...)...) }
	it.root = span{
		name: "RUN land", id: id("land"), start: p.began, end: e.Time, result: how,
		attributes: []attribute{{"vcs.ref.head.name", p.branch}, {"vcs.ref.head.revision", p.commit}, {"trib.title", p.title}, {"trib.author", p.by}},
	}
	if how == success {
		it.root.attributes = append(it.root.attributes, attribute{"trib.landed.commit", e.Commit}, attribute{"trib.landed.together", e.Among})
	} else {
		it.root.why = e.Why
	}
	if n := len(p.runs); n > 0 {
		it.root.run = p.runs[n-1].id
	}
	for i, h := range p.holds {
		it.children = append(it.children, span{
			name: "held", id: id("held", fmt.Sprint(i)), parent: it.root.id, start: h.start, end: h.end, result: success,
			attributes: []attribute{{"trib.why", h.why}},
		})
	}
	for i, r := range p.runs {
		it.children = append(it.children, r.spans(id, it.root.id, e, how, i == len(p.runs)-1)...)
	}
	return it
}

// spans has a run and its checks. The last run ended with the work, and trib may have stopped
// before it could say how another one did.
func (r *landingRun) spans(id func(...string) string, parent string, last event, how result, isLast bool) []span {
	s := span{
		name: "try", id: id(r.id), parent: parent, start: r.start, end: r.end, run: r.id, result: cancellation, why: r.why,
		attributes: []attribute{{"trib.run.id", r.id}, {"trib.run.base", r.base}, {"trib.run.together", r.among}},
	}
	state := r.state
	switch {
	case state == "passed":
		s.result = success
	case state == "split" || state == "failed" || state == "stopped":
		s.result = failure
	case state != "":
		// It was postponed or interrupted.
	case isLast && last.Run == r.id:
		s.result, s.end, s.why = how, last.Time, last.Why
		state = map[result]string{success: "landed", failure: "returned", cancellation: "dropped"}[how]
	default:
		state = "interrupted"
	}
	if s.end.IsZero() {
		s.end = r.last
	}
	s.attributes = append(s.attributes, attribute{"trib.run.state", state})
	all := []span{s}
	for i, c := range r.checks {
		if c.result == "" {
			c.result, c.end = cancellation, s.end // something else failed, or trib stopped
		}
		if c.start.Before(s.start) {
			c.start = s.start
		}
		check := span{
			name: c.name, id: id(r.id, fmt.Sprint(i)), parent: s.id, start: c.start, end: c.end, run: r.id, task: true, result: c.result,
			attributes: []attribute{{"trib.stage", c.stage}},
		}
		if c.evidence != "" {
			check.attributes = append(check.attributes, attribute{"trib.evidence", c.evidence})
		}
		if c.result == failure {
			check.why = c.name + " failed"
		}
		all = append(all, check)
	}
	return all
}

func digest(digits int, parts ...string) string {
	sum := sha256.Sum256([]byte("trib\x00" + strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])[:digits]
}
