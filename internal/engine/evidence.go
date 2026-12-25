package engine

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const trailerName = "Trib-Evidence"

// EvidenceKey identifies the inputs of a check, independent of the commit recording its result.
type EvidenceKey string

// evidenceKey identifies a command run against exact file contents. It uses the
// tree, not the commit, because a commit can't contain its own hash. That also
// keeps evidence valid when a commit is reworded, or rebased without changing
// its files.
func evidenceKey(tree, command string) EvidenceKey {
	sum := sha256.Sum256([]byte("trib-v1\x00" + tree + "\x00" + command))
	return EvidenceKey(fmt.Sprintf("%x", sum[:16]))
}

// trailer records that a check passed. Failures are never written to commits.
func trailer(check string, key EvidenceKey, run time.Duration) string {
	return fmt.Sprintf("%s: %s passed key=%s run=%s", trailerName, check, key, round(run))
}

// afterFailures adds to a trailer how often the check failed first, with the same key.
func afterFailures(trailer string, failed int) string {
	if failed == 0 {
		return trailer
	}
	return fmt.Sprintf("%s failed=%d", trailer, failed)
}

// evidence is what one trailer says.
type evidence struct {
	check  string
	key    EvidenceKey
	run    time.Duration // zero if the trailer doesn't say
	failed int           // how often it failed before that
}

// parseTrailers returns the passing evidence in a commit message.
// It accepts trailers anywhere in the message, because squash merges move them
// out of the last paragraph. Fields it doesn't know are ignored.
func parseTrailers(message string) []evidence {
	var found []evidence
	for line := range strings.Lines(message) {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), trailerName+":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) < 3 || fields[1] != "passed" {
			continue
		}
		e := evidence{check: fields[0]}
		for _, f := range fields[2:] {
			switch name, value, _ := strings.Cut(f, "="); name {
			case "key":
				e.key = EvidenceKey(value)
			case "run":
				e.run, _ = time.ParseDuration(value)
			case "failed":
				e.failed, _ = strconv.Atoi(value)
			}
		}
		if e.key != "" {
			found = append(found, e)
		}
	}
	return found
}

// pastCommit is a commit in recent history.
type pastCommit struct {
	sha, tree string
	when      time.Time
	proofs    []evidence
	parents   []string
	message   string
}

// mostPast is how many commits recent history has.
const mostPast = 1000

// recent has the arguments of git for the recent history of a commit.
func recent(ref string) []string {
	return []string{"log", fmt.Sprint("--max-count=", mostPast), "--format=%H%n%T%n%P%n%cI%n%B%x00", ref}
}

// past lists the recent history of a commit, itself first.
func (r Repo) past(ref string) ([]*pastCommit, error) {
	out, err := r.git(recent(ref)...)
	return parsedHistory.parse(out), err
}

// mentions says whether a trailer may be in the history of a commit. It is there to not
// search a history for something that most don't have.
func (r Repo) mentions(ref, trailer string) bool {
	past, err := r.past(ref)
	return err != nil || len(past) == mostPast || slices.ContainsFunc(past, func(c *pastCommit) bool {
		return strings.Contains(c.message, trailer+":")
	})
}

// Git still chooses membership and order on every history read. Share only
// immutable records, keyed by the complete log entry so even a change to
// shallow parents or replacement objects produces a different answer.
var parsedHistory historyIndex

const historyBytes = 8 << 20

type historyIndex struct {
	mu      sync.Mutex
	entries map[string]*pastCommit
	bytes   int
}

func (h *historyIndex) parse(out string) (past []*pastCommit) {
	for entry := range strings.SplitSeq(out, "\x00") {
		if entry = strings.TrimPrefix(entry, "\n"); entry != "" {
			if c := h.lookup(entry); c != nil {
				past = append(past, c)
			}
		}
	}
	return past
}

func (h *historyIndex) lookup(entry string) *pastCommit {
	h.mu.Lock()
	c := h.entries[entry]
	h.mu.Unlock()
	if c != nil {
		return c
	}

	// A single retained commit must not keep the entire log alive.
	entry = strings.Clone(entry)
	f := strings.SplitN(entry, "\n", 5)
	if len(f) != 5 {
		return nil
	}
	when, _ := time.Parse(time.RFC3339, f[3])
	message := strings.TrimSpace(f[4])
	c = &pastCommit{sha: f[0], tree: f[1], parents: strings.Fields(f[2]), when: when, message: message, proofs: parseTrailers(message)}
	if len(entry) > historyBytes {
		return c
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if old := h.entries[entry]; old != nil {
		return old
	}
	if h.entries == nil || len(h.entries) >= 4*mostPast || h.bytes+len(entry) > historyBytes {
		h.entries = make(map[string]*pastCommit)
		h.bytes = 0
	}
	h.entries[entry] = c
	h.bytes += len(entry)
	return c
}

// evidence maps each key recorded in recent history to the commit recording it. It
// also returns how long those checks took, newest first.
func (r Repo) evidence(ref string) (found map[EvidenceKey]string, timings []Timing, err error) {
	past, err := r.past(ref)
	if err != nil {
		return nil, nil, err
	}
	found = map[EvidenceKey]string{}
	for _, c := range past {
		commit, message := c.sha, c.message
		timing := Timing{Commit: commit, By: "commit"}
		timing.Time = c.when
		if strings.Contains(message, "\n"+landedTrailer+": ") {
			timing.By = "land"
		}
		for _, e := range c.proofs {
			if _, ok := found[e.key]; ok {
				continue // a squash or cherry-pick repeats the same evidence
			}
			found[e.key] = commit
			if e.run > 0 {
				timing.Checks = append(timing.Checks, CheckTime{e.check, "passed", e.run.Seconds()})
			}
		}
		if len(timing.Checks) > 0 {
			timings = append(timings, timing)
		}
	}
	return found, timings, nil
}

func round(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(time.Millisecond)
	}
	return d.Round(10 * time.Millisecond)
}
