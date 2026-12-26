package engine

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	cfg "github.com/jonnii/trib/internal/config"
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

// trailer records that a check passed. Failures are never written to commits. on is where
// it did, if that is known.
func trailer(check string, key EvidenceKey, run time.Duration, on Platform) string {
	line := fmt.Sprintf("%s: %s passed key=%s run=%s", trailerName, check, key, round(run))
	if on != "" {
		line += fmt.Sprintf(" on=%s", on)
	}
	return line
}

// afterFailures adds to a trailer how often the check failed first, with the same key.
func afterFailures(trailer string, failed int) string {
	if failed == 0 {
		return trailer
	}
	return fmt.Sprintf("%s failed=%d", trailer, failed)
}

// afterMuted adds to a trailer which tests failed, although the check passed.
func afterMuted(trailer string, muted []string) string {
	if len(muted) == 0 {
		return trailer
	}
	return fmt.Sprintf("%s muted=%s", trailer, strings.Join(muted, ","))
}

// evidence is what one trailer says.
type evidence struct {
	check  string
	key    EvidenceKey
	run    time.Duration // zero if the trailer doesn't say
	failed int           // how often it failed before that
	on     Platform      // empty if the trailer doesn't say, as from an older trib
	muted  []string      // tests that failed, so that this only counts while they are muted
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
			case "on":
				e.on = Platform(value)
			case "muted":
				e.muted = strings.Split(value, ",")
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
	committer string // the address
	message   string
}

// mostPast is how many commits recent history has.
const mostPast = 1000

// pastFormat is what git has to say about a commit for parsedHistory.
const pastFormat = "--format=%H%n%T%n%P%n%cI%n%ce%n%B%x00"

// recent has the arguments of git for the recent history of a commit.
func recent(ref string) []string {
	return []string{"log", fmt.Sprint("--max-count=", mostPast), pastFormat, ref}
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
	f := strings.SplitN(entry, "\n", 6)
	if len(f) != 6 {
		return nil
	}
	when, _ := time.Parse(time.RFC3339, f[3])
	message := strings.TrimSpace(f[5])
	c = &pastCommit{sha: f[0], tree: f[1], parents: strings.Fields(f[2]), when: when, committer: f[4], message: message, proofs: parseTrailers(message)}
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

// evidence has the passes recorded in the recent history of a commit of the branch, or of what
// is about to land there. It also returns how long those checks
// took, newest first. Commits that reached the branch without trib don't count.
func (t *Trib) evidence(ref string) (found passes, timings []Timing, err error) {
	return t.evidenceBeyond(ref, "")
}

// evidenceBeyond is like evidence, for a commit that may be on another branch. What that
// has on top of the given one counts too, because it hasn't reached that.
func (t *Trib) evidenceBeyond(ref, branch string) (found passes, timings []Timing, err error) {
	past, err := t.repo.past(ref)
	if err != nil {
		return nil, nil, err
	}
	anyone, err := t.trustsAnyone(ref)
	if err != nil {
		return nil, nil, err
	}
	if !anyone {
		own := func(*pastCommit) bool { return false }
		if branch != "" {
			tip, err := t.repo.ref(t.repo.at(branch))
			if err != nil {
				return nil, nil, err
			}
			on := map[string]bool{}
			if tip != "" {
				line, err := t.repo.evidenceLine(tip, past)
				if err != nil {
					return nil, nil, err
				}
				for _, sha := range line {
					on[sha] = true
				}
			}
			own = func(c *pastCommit) bool { return !on[c.sha] }
		}
		past = landed(past, own)
	}
	found, timings = collect(past)
	return found, timings, nil
}

// Keep roots (an empty parent) distinct from commits outside this walk.
func firstParents(past []*pastCommit) map[string]string {
	parents := make(map[string]string, len(past))
	for _, c := range past {
		parent := ""
		if len(c.parents) > 0 {
			parent = c.parents[0]
		}
		parents[c.sha] = parent
	}
	return parents
}

// Evidence depends on knowing every first parent of the remote branch.
// A divergent tip or a truncated chain needs Git's full answer.
func (r Repo) evidenceLine(tip string, past []*pastCommit) ([]string, error) {
	// At the history limit the root is usually out of view. Avoid
	// rebuilding an index when Git already knows the full line.
	if len(past) == mostPast {
		return r.mainline(tip)
	}
	parents := firstParents(past)
	var line []string
	for at := tip; at != ""; {
		next, ok := parents[at]
		if !ok || len(line) >= len(parents) {
			return r.mainline(tip)
		}
		line = append(line, at)
		at = next
	}
	return line, nil
}

// trustsAnyone says whether evidence counts whoever brought it to the branch. It does in a
// repository that nobody else pushes to.
func (t *Trib) trustsAnyone(ref string) (bool, error) {
	if remote, err := t.repo.hasRemote(); err != nil || !remote || t.local {
		return err == nil, err
	}
	config, err := t.repo.config(ref)
	return err == nil && config.Evidence == cfg.EvidenceOfAnyone, nil // without one there is nothing to check
}

// tribAddress is who commits what trib puts on a branch.
const tribAddress = "trib@localhost"

// landed returns the commits that trib brought to a branch, out of the recent history of its
// newest one. Each commit goes by the first one on the branch itself that has it in its
// history: if that is a merge somebody else made, or a commit pushed there directly, then
// anyone may have written the message. Who committed it can only be made up in a commit that
// is pushed to the branch as it is, since a forge that merges, squashes or rebases a pull
// request commits the result itself.
func landed(past []*pastCommit, counts func(*pastCommit) bool) []*pastCommit {
	if len(past) == 0 {
		return nil
	}
	known := make(map[string]*pastCommit, len(past))
	for _, c := range past {
		known[c.sha] = c
	}
	var line []*pastCommit
	for c := past[0]; c != nil; {
		line = append(line, c)
		if len(c.parents) == 0 {
			break
		}
		c = known[c.parents[0]]
	}
	trusted := make(map[string]bool, len(past))
	for _, first := range slices.Backward(line) {
		trust := first.committer == tribAddress || counts(first)
		for next := []*pastCommit{first}; len(next) > 0; {
			c := next[len(next)-1]
			next = next[:len(next)-1]
			if _, seen := trusted[c.sha]; seen {
				continue
			}
			trusted[c.sha] = trust
			for _, p := range c.parents {
				if known[p] != nil {
					next = append(next, known[p])
				}
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(past), func(c *pastCommit) bool { return !trusted[c.sha] })
}

// collect returns the evidence in some commits, see evidence.
func collect(past []*pastCommit) (found passes, timings []Timing) {
	found = passes{}
	for _, c := range past {
		commit, message := c.sha, c.message
		timing := Timing{Commit: commit, By: "commit"}
		timing.Time = c.when
		if strings.Contains(message, "\n"+landedTrailer+": ") {
			timing.By = "land"
		}
		for _, e := range c.proofs {
			if !found.add(e, commit) {
				continue // a squash or cherry-pick repeats the same evidence
			}
			if e.run > 0 {
				timing.Checks = append(timing.Checks, CheckTime{e.check, "passed", e.run.Seconds()})
			}
		}
		if len(timing.Checks) > 0 {
			timings = append(timings, timing)
		}
	}
	return found, timings
}

func round(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(time.Millisecond)
	}
	return d.Round(10 * time.Millisecond)
}
