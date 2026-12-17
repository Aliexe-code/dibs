// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/mine"
)

// headerHeight is the title line plus the tab bar.
const headerHeight = 2

// View renders the whole screen on the alternate screen.
func (m *model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *model) render() string {
	if !m.sized {
		return ""
	}
	if m.tooSmall() {
		msg := fmt.Sprintf("Terminal too small (need at least %d×%d)", minWidth, minHeight)
		return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, m.th.err.Render(msg))
	}
	body := clip(m.body(), m.bodyH)
	return strings.Join([]string{m.header(), m.tabBar(), body, m.footer()}, "\n")
}

func (m *model) header() string {
	user := m.opts.User
	if user == "" {
		user = m.rep.User
	}
	s := "dibs"
	if user != "" {
		s += " · " + user
	}
	return " " + m.th.title.Render(s)
}

func (m *model) tabBar() string {
	names := [numTabs]string{"1 My PRs", "2 Find", "3 Review requests"}
	parts := make([]string, numTabs)
	for i, n := range names {
		if tab(i) == m.tab {
			parts[i] = m.th.tabOn.Render(n)
		} else {
			parts[i] = m.th.tabOff.Render(n)
		}
	}
	return " " + strings.Join(parts, m.th.muted.Render(" · "))
}

// footer is the status line followed by the help.
func (m *model) footer() string {
	return m.statusLine() + "\n" + m.help.View(m.helpSet())
}

func (m *model) helpSet() helpSet {
	return m.keys.helpFor(len(m.stack) > 0, m.tab == tabReview, m.tab != tabFind)
}

// statusLine is one line: a transient message, else "Refreshing…", else the
// report's notes.
func (m *model) statusLine() string {
	var s string
	switch {
	case m.status != "" && m.statusErr:
		s = m.th.err.Render(m.status)
	case m.status != "":
		s = m.th.ok.Render(m.status)
	case m.load.loading && m.load.loaded:
		s = m.spin.View() + m.th.muted.Render(" Refreshing…")
	case m.load.loaded && len(m.rep.Notes) > 0:
		s = m.th.muted.Render("note: " + strings.Join(m.rep.Notes, " · "))
	}
	return " " + ansi.Truncate(s, max(m.width-2, 1), "…")
}

func (m *model) body() string {
	if len(m.stack) > 0 {
		return m.detailView(m.stack[len(m.stack)-1])
	}
	if m.tab == tabFind {
		return m.findView()
	}
	loadingText, emptyText := "Loading your pull requests…", "You have no open pull requests."
	if m.tab == tabReview {
		loadingText, emptyText = "Loading review requests…", "Nobody has asked for your review."
	}
	switch {
	case m.src.Mine == nil:
		return m.message("My PRs and review requests are not available.")
	case m.load.err != nil:
		return m.message(m.th.err.Render("Could not load: "+m.load.err.Error()), "", m.th.muted.Render("press R to retry"))
	case !m.load.loaded:
		return m.message(m.spin.View() + " " + loadingText)
	case !m.showingList():
		return m.message(emptyText)
	}
	return m.activeList().View()
}

// findView is the slice-1 placeholder for the Find tab.
func (m *model) findView() string {
	lines := []string{"Find arrives in the next release"}
	if q := m.opts.FindQuery; q != "" {
		lines = append(lines, "", m.th.muted.Render("Query: "+q))
	}
	return m.message(lines...)
}

// message indents text a little and wraps it to the window.
func (m *model) message(lines ...string) string {
	return lipgloss.NewStyle().Padding(1, 2).Width(m.width).Render(strings.Join(lines, "\n"))
}

// detailView shows everything about one PR.
func (m *model) detailView(d detail) string {
	p, now := d.pr, m.src.Now()
	inner := m.width - 4 // two cells of padding on each side
	valueW := max(inner-detailLabelWidth-1, 20)
	row := func(label, value string) string {
		return lipgloss.JoinHorizontal(lipgloss.Top,
			m.th.label.Render(fit(label, detailLabelWidth))+" ",
			lipgloss.NewStyle().Width(valueW).Render(value))
	}
	sideStyle := m.th.waiting
	switch p.Status.On {
	case mine.OnYou:
		sideStyle = m.th.onYou
	case mine.OnUnknown:
		sideStyle = m.th.unknown
	}
	lines := []string{
		m.th.muted.Render("My PRs › " + ref(p.Repo, p.Number)),
		"",
		lipgloss.NewStyle().Bold(true).Width(inner).Render(oneLine(p.Title)),
		"",
		row("URL", p.URL),
		row("Side", sideStyle.Render(sideSentence(p.Status.On))),
		row("Reason", p.Status.Reason),
	}
	if !p.Status.Since.IsZero() {
		lines = append(lines, row("Waiting", fmt.Sprintf("%s (since %s)", age(now, p.Status.Since), p.Status.Since.Format("2006-01-02"))))
	}
	if p.Status.Nudge {
		days := int(mine.NudgeAfter.Hours() / 24)
		lines = append(lines, "", lipgloss.NewStyle().Width(inner).Render(m.th.nudge.Render(fmt.Sprintf(
			"A polite ping is due: this has waited %d+ days on others. Leave a short, friendly comment asking if anything blocks the review.", days))))
	}
	return lipgloss.NewStyle().Padding(0, 2).Width(m.width).Render(strings.Join(lines, "\n"))
}

const detailLabelWidth = 8

// clip keeps at most h lines and pads with blank lines to exactly h.
func clip(s string, h int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}
