package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// untoldStatus is how a check exits if it can't tell whether the work is any good, because
// something else is wrong. Mail programs have long used it for "try again later" (EX_TEMPFAIL).
const untoldStatus = 75

// Untold is the error of checks that say themselves that they have no answer. It is never
// held against the work.
type Untold struct {
	Checks []string `json:"checks"`
	Said   string   `json:"said,omitempty"` // the end of what they printed
}

func (u *Untold) Error() string {
	why := fmt.Sprintf("%s couldn't tell (exit status %d)", strings.Join(u.Checks, ", "), untoldStatus)
	if u.Said != "" {
		why += ": " + u.Said
	}
	return why
}

// untold returns what checks that couldn't tell said, unless something else went wrong too.
func untold(errs ...error) *Untold {
	all := &Untold{}
	var said []string
	for _, err := range errs {
		u, ok := errors.AsType[*Untold](err)
		if !ok {
			return nil
		}
		all.Checks = append(all.Checks, u.Checks...)
		if u.Said != "" && !slices.Contains(said, u.Said) {
			said = append(said, u.Said)
		}
	}
	if len(all.Checks) == 0 {
		return nil
	}
	slices.Sort(all.Checks) // they end in any order
	all.Checks, all.Said = slices.Compact(all.Checks), strings.Join(said, "; ")
	return all
}

// lastWords keeps the end of what a check prints, which should say why it couldn't tell.
type lastWords struct{ end []byte }

func (l *lastWords) Write(p []byte) (int, error) {
	const most = 2 << 10
	l.end = append(l.end, p[max(0, len(p)-most):]...)
	if extra := len(l.end) - most; extra > 0 {
		l.end = append(l.end[:0], l.end[extra:]...)
	}
	return len(p), nil
}

// String returns the last two lines that aren't empty, since tools that run a command often
// end with one of their own.
func (l *lastWords) String() string {
	var lines []string
	for line := range bytes.Lines(l.end) {
		if line := strings.TrimSpace(strings.ToValidUTF8(string(line), "?")); line != "" {
			lines = append(lines, line)
		}
	}
	return oneLine(strings.Join(lines[max(0, len(lines)-2):], " / "), 300)
}

// untoldPauses is how long trib commit waits before it asks a check again that couldn't tell.
// The queue has its own way to try work again, which doesn't keep others waiting.
var untoldPauses = []time.Duration{2 * time.Second, 10 * time.Second}

// persevere runs a check again if it couldn't tell. again hears of that before each pause.
func persevere(ctx context.Context, run func() (Result, error), again func(*Untold, time.Duration)) (res Result, err error) {
	for _, wait := range untoldPauses {
		res, err = run()
		u := untold(err)
		if u == nil || ctx.Err() != nil {
			return res, err
		}
		again(u, wait)
		pause(ctx, wait)
	}
	return run()
}
