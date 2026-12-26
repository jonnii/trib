package tui

import (
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/jonnii/trib/internal/engine"
)

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.layout()
	case tickMsg:
		m.now = time.Time(msg)
		if m.read != nil && !m.loading && m.now.Sub(m.attempted) >= refreshEvery {
			return m, tea.Batch(tick(), m.refresh())
		}
		return m, tick()
	case snapshotMsg:
		m.loading, m.err = false, msg.err
		m.now = time.Now()
		m.attempted = m.now
		if msg.err == nil {
			m.received = m.now
			m.replace(msg.snapshot)
		}
	case tea.KeyPressMsg:
		return m, m.key(msg)
	}
	return m, nil
}

func (m *model) key(k tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(k, keys.quit):
		return tea.Quit
	case key.Matches(k, keys.refresh):
		return m.refresh()
	case key.Matches(k, keys.scenario) && m.read == nil:
		m.scene = (m.scene + 1) % len(scenes)
		m.lines = nil
		m.replace(sample(scenes[m.scene], m.now))
	case m.selected() == nil:
		return nil
	case key.Matches(k, keys.expand) || (m.expanded && key.Matches(k, keys.back)):
		m.expanded = !m.expanded
		m.details.GotoTop()
		m.layout()
	case m.expanded:
		var cmd tea.Cmd
		m.details, cmd = m.details.Update(k)
		return cmd
	case key.Matches(k, keys.up, keys.down, keys.next, keys.previous):
		dir := 1
		if key.Matches(k, keys.up, keys.previous) {
			dir = -1
		}
		m.move(dir, key.Matches(k, keys.next, keys.previous))
	}
	return nil
}

func (m *model) selected() *line {
	if m.cursor < 0 || m.cursor >= len(m.lines) {
		return nil
	}
	return &m.lines[m.cursor]
}

// Follow a branch through reorderings. If it leaves, close its details instead
// of replacing the contents under the reader.
func (m *model) replace(s *engine.Snapshot) {
	old := m.selected()
	m.snapshot = s
	m.lines = overview(s)
	m.cursor = -1
	for i, l := range m.lines {
		if l.id == "" {
			continue
		}
		if m.cursor < 0 {
			m.cursor = i
		}
		if old != nil && l.id == old.id {
			m.cursor = i
			m.layout()
			return
		}
	}
	m.expanded = false
	m.top = 0
	m.details.GotoTop()
	m.layout()
}

func (m *model) move(dir int, section bool) {
	n := len(m.lines)
	for step := 1; step <= n; step++ {
		i := m.cursor + step*dir
		if section {
			i = (i + n) % n
		} else if i < 0 || i >= n {
			return
		}
		if m.lines[i].id == "" || (section && i > 0 && m.lines[i-1].id != "") {
			continue
		}
		m.cursor = i
		if section {
			m.top = max(0, i-1)
		}
		m.details.GotoTop()
		m.layout()
		return
	}
}
