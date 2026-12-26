package engine

import (
	"context"
	"errors"
	"slices"
	"time"
)

// MuteAsk is what somebody decided about a test on the page.
type MuteAsk struct {
	Check string    `json:"check"`
	Group string    `json:"group,omitempty"`
	Name  string    `json:"name"`
	Off   bool      `json:"off,omitempty"` // have its failures count again
	Why   string    `json:"why,omitempty"`
	By    string    `json:"by,omitempty"`
	Time  time.Time `json:"time"` // in whole seconds, as the mutes have it
}

// About says whether it is about the same test as another.
func (a MuteAsk) About(o MuteAsk) bool {
	return a.Check == o.Check && a.Group == o.Group && a.Name == o.Name
}

// Settled says whether the mutes are as it asks, or were changed after it.
func (a MuteAsk) Settled(all []Mute) bool {
	i := slices.IndexFunc(all, func(m Mute) bool { return a.About(MuteAsk{Check: m.Check, Group: m.Group, Name: m.Name}) })
	if i < 0 {
		return a.Off
	}
	return a.Off && all[i].Time.After(a.Time) || !a.Off && !all[i].Time.Before(a.Time)
}

// muter does what people decide about tests on the page, which can't push.
type muter struct {
	*Trib
	branch    string
	told      bool      // somebody decided something
	collected time.Time // when the page last said what
	done      []MuteAsk // so that none is done twice, or tried again after it was refused
}

func (t *Trib) startMuting(ctx context.Context, branch string, every time.Duration) (wait func()) {
	m := &muter{Trib: t.watchTask(t.backend), branch: branch}
	poll := pollLoop{stagger: every, every: every, wake: t.page.mutes, problem: "can't mute tests from the page"}
	return poll.start(ctx, t.out, func(woken bool) (bool, error) {
		m.told = m.told || woken
		return false, m.round(ctx)
	})
}

func (m *muter) round(ctx context.Context) error {
	if !m.told && m.page.connected() && time.Since(m.collected) < catchUp {
		return nil
	}
	m.told = true // until this works
	asks, err := m.page.muteAsks(ctx)
	if err != nil {
		return err
	}
	var errs []error
	m.done = slices.DeleteFunc(m.done, func(a MuteAsk) bool { return time.Since(a.Time) > 2*AskFresh })
	for _, a := range asks {
		if age := time.Since(a.Time); age > AskFresh || age < -AskFresh || slices.ContainsFunc(m.done, func(d MuteAsk) bool { return d.About(a) && !d.Time.Before(a.Time) }) {
			continue
		}
		if !a.Settled(m.mutes.now(m.repo)) {
			opts := MuteOptions{Test: a.Name, Check: a.Check, Group: a.Group, By: a.By, Why: a.Why, Time: a.Time}
			change := m.Mute
			if a.Off {
				change = m.Unmute
			}
			if err := change(ctx, m.branch, opts); err != nil {
				if errs = append(errs, err); !errors.Is(err, ErrNotMuted) {
					continue // it may work the next time
				}
			}
		}
		m.done = append(m.done, a)
		m.page.tell()
	}
	if len(errs) == 0 {
		m.told, m.collected = false, time.Now()
	}
	return errors.Join(errs...)
}
