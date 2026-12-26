package tui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jonnii/trib/internal/engine"
)

func demoModel() *model {
	m := &model{now: time.Now(), details: viewport.New()}
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return m
}

func TestScenariosFitTerminal(t *testing.T) {
	m := demoModel()
	for _, scene := range scenes {
		for _, size := range []tea.WindowSizeMsg{
			{Width: 25, Height: 6}, {Width: 36, Height: 9}, {Width: 60, Height: 16},
			{Width: 80, Height: 24}, {Width: 107, Height: 22}, {Width: 108, Height: 22}, {Width: 156, Height: 46},
		} {
			m.Update(size)
			for range 2 {
				v := m.View()
				if !v.AltScreen || lipgloss.Height(v.Content) > size.Height || lipgloss.Width(v.Content) > size.Width {
					t.Fatalf("%s overflows %v\n%s", scene, size, ansi.Strip(v.Content))
				}
				if size.Width >= 36 && !strings.Contains(ansi.Strip(v.Content), "DEMO · "+scene) {
					t.Fatalf("missing demo label for %s", scene)
				}
				m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			}
		}
		m.Update(tea.KeyPressMsg{Code: 'n'})
	}
}

func TestNavigationAndFailureOutput(t *testing.T) {
	m := demoModel()
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "6 in line") || !strings.Contains(got, "#32 needs approval") {
		t.Fatal(got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "got 3, want 4") {
		t.Fatal(got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	m.Update(tea.KeyPressMsg{Code: 'j'})
	if m.selected().id != "request/fix/double" {
		t.Fatal(m.selected())
	}
	m.Update(tea.KeyPressMsg{Code: 'k'})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "WATCHER · LANDING CHECKS") {
		t.Fatal(got)
	}
}

func TestRefreshKeepsSelectionAndLastGoodSnapshot(t *testing.T) {
	m := demoModel()
	m.ctx = t.Context()
	m.read = func(context.Context) (*engine.Snapshot, error) { return nil, errors.New("fetch failed") }
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	id := m.selected().id
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	cmd := m.refresh()
	if cmd == nil || m.refresh() != nil {
		t.Fatal("expected one outstanding read")
	}
	m.Update(cmd())
	if got := ansi.Strip(m.View().Content); !strings.Contains(got, "STALE") || !strings.Contains(got, "fetch failed") || !strings.Contains(got, "fix/double") {
		t.Fatal(got)
	}
	m.Update(tickMsg(m.attempted.Add(refreshEvery)))
	if !m.loading {
		t.Fatal("no automatic retry")
	}
	s := sample("busy", m.now)
	s.Queue.Requests = s.Queue.Requests[1:]
	m.Update(snapshotMsg{snapshot: s})
	if m.err != nil || !m.expanded || m.selected().id != id || m.cursor != 1 {
		t.Fatal("lost selection during refresh")
	}
	m.Update(snapshotMsg{snapshot: sample("healthy", m.now)})
	if m.expanded || m.selected().id == id {
		t.Fatal("kept a missing request open")
	}
}

func TestUntrustedOutputAndScrolling(t *testing.T) {
	m := demoModel()
	s := sample("busy", m.now)
	s.Queue.Requests[0].Title = "\033[2Jprice\n\t世界"
	s.Queue.Requests[0].Log = strings.Repeat("\033]52;c;copy\a中界\n", 60)
	m.replace(s)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	got := m.View().Content
	if m.details.YOffset() != 1 || strings.Contains(got, "\033[2J") || strings.Contains(got, "copy") || !strings.Contains(got, "中界") {
		t.Fatal(got)
	}
}

func TestLocalSnapshotAndEmptyQueue(t *testing.T) {
	m := demoModel()
	m.replace(&engine.Snapshot{Repo: "local", Branch: "main"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !strings.Contains(m.View().Content, "Local repository") {
		t.Fatal(m.View())
	}
	m.replace(&engine.Snapshot{Queue: &engine.Queue{}})
	if m.selected() != nil || !strings.Contains(m.View().Content, "empty") {
		t.Fatal(m.View())
	}
}
