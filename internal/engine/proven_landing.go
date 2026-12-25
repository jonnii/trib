package engine

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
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
