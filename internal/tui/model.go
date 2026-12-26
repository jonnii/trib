// Package tui presents TRIB snapshots in a read-only terminal dashboard.
package tui

import (
	"context"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/jonnii/trib/internal/engine"
)

const refreshEvery = 15 * time.Second

type model struct {
	ctx                      context.Context
	read                     func(context.Context) (*engine.Snapshot, error)
	scene                    int
	snapshot                 *engine.Snapshot
	now, attempted, received time.Time
	loading                  bool
	err                      error

	width, height int
	lines         []line
	cursor, top   int
	expanded      bool
	details       viewport.Model
}

var keys = struct {
	up, down, next, previous, expand, back, refresh, scenario, quit key.Binding
}{
	up:       key.NewBinding(key.WithKeys("up", "k")),
	down:     key.NewBinding(key.WithKeys("down", "j")),
	next:     key.NewBinding(key.WithKeys("tab")),
	previous: key.NewBinding(key.WithKeys("shift+tab")),
	expand:   key.NewBinding(key.WithKeys("enter")),
	back:     key.NewBinding(key.WithKeys("esc")),
	refresh:  key.NewBinding(key.WithKeys("r")),
	scenario: key.NewBinding(key.WithKeys("n")),
	quit:     key.NewBinding(key.WithKeys("q", "ctrl+c")),
}

// Run follows snapshots from read until the user quits or ctx is cancelled.
func Run(ctx context.Context, read func(context.Context) (*engine.Snapshot, error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	m := &model{ctx: ctx, read: read, now: time.Now(), details: viewport.New()}
	_, err := tea.NewProgram(m, tea.WithContext(ctx)).Run()
	return err
}

// Demo never opens a repository or starts a fetch.
func Demo(ctx context.Context) error { return Run(ctx, nil) }

type tickMsg time.Time
type snapshotMsg struct {
	snapshot *engine.Snapshot
	err      error
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func (m *model) Init() tea.Cmd {
	if m.read == nil {
		m.replace(sample(scenes[m.scene], m.now))
		return tick()
	}
	return tea.Batch(m.refresh(), tick())
}

func (m *model) refresh() tea.Cmd {
	if m.read == nil || m.loading {
		return nil
	}
	m.loading = true
	read, parent := m.read, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		defer cancel()
		s, err := read(ctx)
		return snapshotMsg{s, err}
	}
}
