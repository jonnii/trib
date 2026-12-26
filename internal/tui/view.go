package tui

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/jonnii/trib/internal/engine"
)

var (
	bold      = lipgloss.NewStyle().Bold(true)
	accent    = bold.Foreground(lipgloss.Color("6"))
	alert     = bold.Foreground(lipgloss.Color("1"))
	muted     = lipgloss.NewStyle().Faint(true)
	highlight = bold.Reverse(true)
)

// Repository text and check output may contain terminal control sequences.
// Strip them before applying styles or measuring any column.
func plain(s string) string {
	return strings.Map(func(r rune) rune {
		if !unicode.IsPrint(r) {
			return ' '
		}
		return r
	}, ansi.Strip(s))
}

func fit(s string, w int) string {
	s = ansi.Truncate(plain(s), w, "…")
	return s + strings.Repeat(" ", max(0, w-lipgloss.Width(s)))
}

func age(now, since time.Time) string {
	if since.IsZero() {
		return ""
	}
	d := max(0, now.Sub(since))
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
}

func stateStyle(state string) lipgloss.Style {
	switch state {
	case "failed", "stuck", "returned":
		return alert
	case "queued", "checking", "busy":
		return accent
	default:
		return muted
	}
}

func (m *model) sizes() (left, right, height int) {
	height = max(1, m.height-4)
	left = max(1, m.width-2)
	if m.expanded {
		return 0, left, height
	}
	if m.width >= 108 && m.selected() != nil {
		right = min(m.width/3, 48)
		left -= right + 3
	}
	return left, right, height
}

func (m *model) layout() {
	_, right, h := m.sizes()
	m.top = max(0, min(m.top, m.cursor-1, len(m.lines)-h), m.cursor-h+1)
	l := m.selected()
	if l == nil || right == 0 {
		return
	}
	m.details.SetHeight(h)
	m.details.SetWidth(right)
	parts := []string{bold.Render(ansi.Wrap(plain(l.title), right, "")), stateStyle(l.state).Render(plain(l.state)), ""}
	for _, text := range l.info {
		if text == "" {
			continue
		}
		for field := range strings.SplitSeq(text, "\n") {
			parts = append(parts, ansi.Wrap(plain(field), right, ""))
		}
	}
	m.details.SetContent(strings.Join(parts, "\n"))
}

func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *model) render() string {
	if m.width < 36 || m.height < 9 {
		return ansi.Truncate("Resize to 36×9 or larger · q quit", max(0, m.width), "")
	}
	w := m.width - 2
	title, status := "", "CONNECTING"
	if m.snapshot != nil {
		s := m.snapshot
		title = s.Repo + " / " + s.Branch
		if len(s.Commits) > 0 {
			title += "  " + short(s.Commits[0].SHA)
		}
		status = "LIVE · " + age(m.now, m.received) + " ago"
		if m.err != nil {
			status = "STALE · " + age(m.now, m.received) + " ago"
		} else if m.loading {
			status = "REFRESHING"
		}
	} else if m.err != nil {
		status = "OFFLINE"
	}
	if m.read == nil {
		status = "DEMO · " + scenes[m.scene]
	}
	style := bold
	if m.err != nil {
		style = alert
	}
	header := accent.Render("TRIB") + "  " + bold.Render(fit(title, w-7-lipgloss.Width(status))) + " " + style.Render(status)
	summary, warn := m.summary()
	style = muted
	if warn {
		style = alert
	}
	left, right, h := m.sizes()
	var rows []string
	if left > 0 {
		for i := m.top; i < min(m.top+h, len(m.lines)); i++ {
			rows = append(rows, m.lines[i].render(left, i == m.cursor, m.now))
		}
	}
	for len(rows) < h {
		rows = append(rows, "")
	}
	body := strings.Join(rows, "\n")
	hint := ""
	if m.expanded {
		body = m.details.View()
	} else if right > 0 {
		divider := strings.TrimSuffix(strings.Repeat(" │ \n", h), "\n")
		body = lipgloss.JoinHorizontal(lipgloss.Top, body, muted.Render(divider), m.details.View())
	} else if l := m.selected(); l != nil {
		hint = l.hint
		if (strings.HasPrefix(l.id, "request/") || strings.HasPrefix(l.id, "branch/")) && len(l.info) > 0 {
			hint = l.info[0] + "  ·  " + hint
		}
	}
	footer := "↑↓ move   Tab section   Enter details   r refresh   q quit"
	if w < 60 {
		footer = "↑↓  Tab  Enter  r refresh  q quit"
	}
	if m.read == nil {
		footer = strings.Replace(footer, "r refresh", "n scenario", 1)
	}
	if m.expanded {
		footer = "Esc back   ↑↓ scroll   q quit"
	}
	out := strings.Join([]string{header, style.Render(ansi.Truncate(plain(summary), w, "…")), bold.Render(ansi.Truncate(plain(hint), w, "…")), body, accent.Render(footer)}, "\n")
	return " " + strings.ReplaceAll(out, "\n", "\n ")
}

func (l line) render(w int, selected bool, now time.Time) string {
	if l.id == "" {
		return bold.Render(l.title) + "  " + muted.Render(strings.Repeat("─", max(0, w-lipgloss.Width(l.title)-2)))
	}
	marker := "  "
	style := lipgloss.NewStyle()
	if selected {
		marker = accent.Render("› ")
		style = highlight
	}
	titleWidth := w - 19
	hint := ""
	if w >= 56 {
		titleWidth = min(48, w*3/5-13)
		if strings.HasPrefix(l.id, "stage/") {
			titleWidth = 14
		}
		hint = "  " + muted.Render(fit(l.hint, w-21-titleWidth))
	}
	return marker + stateStyle(l.state).Render(fit(l.state, 9)) + " " + style.Render(fit(l.title, titleWidth)) + hint + muted.Render(fmt.Sprintf("%7s", age(now, l.since)))
}

func (m *model) summary() (string, bool) {
	if m.err != nil {
		return m.err.Error(), true
	}
	if m.snapshot == nil {
		return "Reading status…", false
	}
	s := m.snapshot
	var warnings []string
	for _, st := range s.Stages {
		if st.State == engine.StageStateFailed || st.State == engine.StageStateStuck || st.State == engine.StageStateQuiet {
			warnings = append(warnings, st.Name+" "+string(st.State))
		}
	}
	summary := "Local repository"
	if q := s.Queue; q != nil {
		state := "unknown"
		if w := q.Worker; w != nil {
			state = string(w.State)
			if w.State == engine.WorkerStateQuiet {
				warnings = append(warnings, "Watcher silent for "+age(m.now, w.Updated))
			}
			if w.OnlyChecks {
				warnings = append(warnings, "Watcher only runs checks")
			}
		}
		for _, why := range []string{q.Error, q.Pause.LandingText(), q.Pause.NewText()} {
			if why != "" {
				warnings = append(warnings, why)
			}
		}
		if q.Stopped != nil {
			warnings = append(warnings, q.Stopped.String())
		}
		n := q.Waiting()
		summary = fmt.Sprintf("Watcher %s   %d in line", state, n)
		held := 0
		for _, r := range q.Requests {
			if r.State == engine.QueueStateHeld {
				held++
			}
		}
		if held > 0 {
			summary += fmt.Sprintf(" (%d held)", held)
		}
		if back := len(q.Requests) - n; back > 0 {
			summary += fmt.Sprintf("   %d handed back", back)
		}
		if q.Worker != nil && q.Worker.Pool != nil {
			waiting := 0
			for _, count := range q.Worker.Pool.Waiting {
				waiting += count
			}
			if waiting > 0 {
				summary += fmt.Sprintf("   %d waiting for a worker", waiting)
			}
		}
		if len(q.Landed) > 0 {
			summary += "   Last landed in " + (time.Duration(q.Landed[0].Waited) * time.Second).String()
		}
	}
	if len(warnings) > 0 {
		return strings.Join(warnings, "  ·  "), true
	}
	return summary, false
}
