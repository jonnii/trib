package main

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
)

const trailerName = "Trib-Evidence"

// evidenceKey identifies a command run against exact file contents. It uses the
// tree, not the commit, because a commit can't contain its own hash. That also
// keeps evidence valid when a commit is reworded, or rebased without changing
// its files.
func evidenceKey(tree, command string) string {
	sum := sha256.Sum256([]byte("trib-v1\x00" + tree + "\x00" + command))
	return fmt.Sprintf("%x", sum[:16])
}

// trailer records that a check passed. Failures are never written to commits.
func trailer(check, key string, run time.Duration) string {
	return fmt.Sprintf("%s: %s passed key=%s run=%s", trailerName, check, key, round(run))
}

// parseTrailers returns the keys of the passing evidence in a commit message.
// It accepts trailers anywhere in the message, because squash merges move them
// out of the last paragraph. Fields it doesn't know are ignored.
func parseTrailers(message string) []string {
	var keys []string
	for line := range strings.Lines(message) {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), trailerName+":")
		if !ok {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) < 3 || fields[1] != "passed" {
			continue
		}
		for _, f := range fields[2:] {
			if key, ok := strings.CutPrefix(f, "key="); ok && key != "" {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

// evidence maps each key recorded in recent history to the commit recording it.
func (r Repo) evidence(ref string) (map[string]string, error) {
	out, err := r.git("log", "-n", "1000", "--format=%H%n%B%x00", ref)
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	for entry := range strings.SplitSeq(out, "\x00") {
		commit, message, _ := strings.Cut(strings.TrimSpace(entry), "\n")
		for _, key := range parseTrailers(message) {
			if _, ok := found[key]; !ok {
				found[key] = commit
			}
		}
	}
	return found, nil
}

func round(d time.Duration) time.Duration {
	if d < time.Second {
		return d.Round(time.Millisecond)
	}
	return d.Round(10 * time.Millisecond)
}
