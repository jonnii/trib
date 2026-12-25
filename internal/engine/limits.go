package engine

import (
	"fmt"
	"strings"
	"time"
)

// limits says when a check that goes on for too long is stopped. Without that, one that
// hangs would keep everything behind it from landing.
type limits struct {
	// times is how many times as long as usual a check can take, and again is that for the
	// second try. Zero is no limit.
	times, again float64
	// least is what it gets at least, since a check from nothing takes much longer than one
	// that can start from what earlier runs left.
	least time.Duration
}

var watchLimits = limits{times: 3, again: 2, least: 5 * time.Minute}

// of returns how long a check can run, or zero for as long as it likes. Later stages give
// way to others and don't hold up anything, so those only have a limit that trib.yaml sets.
func (l limits) of(c plannedCheck) time.Duration {
	if c.Limit > 0 {
		return c.Limit
	}
	times := l.times
	if c.second {
		times = l.again
	}
	if times == 0 || c.typical == 0 || c.rank > 0 || c.outside {
		return 0 // it isn't known how long it takes until it has passed a few times
	}
	return max(time.Duration(times*c.typical*float64(time.Second)), l.least)
}

// cutOff says why a check was stopped.
func (c plannedCheck) cutOff() string {
	why := fmt.Sprintf("trib stopped %s after %s", c.name, round(c.late))
	if c.Limit > 0 {
		return why + ", which is its limit in trib.yaml"
	}
	return why + fmt.Sprintf(", since it usually takes %s", round(time.Duration(c.typical*float64(time.Second))))
}

// overdue says which of the failed checks were stopped because they took too long.
func overdue(failed []plannedCheck) string {
	var why strings.Builder
	for _, c := range failed {
		if c.late > 0 {
			why.WriteString("; " + c.cutOff())
		}
	}
	return why.String()
}
