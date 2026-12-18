// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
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
	if m.tab == tabFind && m.queryLine != "" && m.top() == nil {
		if name := m.savedNameOf(m.queryLine); name != "" {
			s += " · " + name
		} else {
			s += " · " + m.queryLine
		}
	}
	if m.width > 2 {
		s = ansi.Truncate(s, m.width-2, "…")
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
	if m.prompt != nil {
		return m.promptHelp()
	}
	if top := m.top(); top != nil {
		switch top.kind {
		case screenPR:
			return m.keys.helpFor(helpPR)
		case screenIssue:
			return m.keys.helpFor(helpIssue)
		case screenRules:
			return m.keys.helpFor(helpRules)
		}
		return m.keys.helpFor(helpHealth)
	}
	switch {
	case m.stateOf(m.tab) == stateNoQuery:
		return m.keys.helpFor(helpFindIdle)
	case !m.showingList():
		return m.keys.helpFor(helpIdle).with(m.searchKeys()...)
	case m.tab == tabReview:
		return m.keys.helpFor(helpReview)
	case m.tab == tabFind && m.canRetry():
		return m.keys.helpFor(helpFindFailed).with(m.searchKeys()...)
	case m.tab == tabFind:
		return m.keys.helpFor(helpFind).with(m.searchKeys()...)
	}
	return m.keys.helpFor(helpMine)
}

// searchKeys are the keys that search from the Find tab: s when searching is
// possible, and S when there is a search to save and somewhere to save it.
func (m *model) searchKeys() []key.Binding {
	if m.tab != tabFind || m.src.ParseQuery == nil || m.src.Find == nil {
		return nil
	}
	keys := []key.Binding{m.keys.search}
	if m.queryLine != "" && m.src.Searches != nil && m.cfgErr == nil {
		keys = append(keys, m.keys.save)
	}
	return keys
}

// promptHelp is the help while a prompt is open: only the keys that would do
// something now.
func (m *model) promptHelp() helpSet {
	switch m.prompt.kind {
	case promptName:
		return m.keys.helpFor(helpPromptName)
	case promptGoto:
		h := m.keys.helpFor(helpPromptGoto)
		if len(m.targetHistory) == 0 {
			return h.without("↑/↓")
		}
		return h
	}
	h := m.keys.helpFor(helpPromptSearch)
	e, picked := m.picked()
	if len(m.entries()) == 0 {
		h = h.without("↑/↓")
	}
	if !picked {
		h = h.without("ctrl+d", "ctrl+x")
	} else if !e.saved {
		h = h.without("ctrl+d")
	}
	return h
}

// statusLine is one line: a transient message, else "Refreshing…", else the
// tab's own summary (report notes, or the find scan summary).
func (m *model) statusLine() string {
	var s string
	switch {
	case m.status != "" && m.statusErr:
		s = m.th.err.Render(m.status)
	case m.status != "":
		s = m.th.ok.Render(m.status)
	case m.busy() && m.hasContent():
		s = m.spin.View() + m.th.muted.Render(" Refreshing…"+m.progressSuffix())
	case m.top() != nil:
		s = m.scrollHint(m.top())
	case m.tab == tabFind && m.findLoad.loaded:
		s = m.findSummary()
	case m.tab != tabFind && m.load.loaded && len(m.rep.Notes) > 0:
		s = m.th.muted.Render("note: " + strings.Join(m.rep.Notes, " · "))
	}
	return " " + ansi.Truncate(s, max(m.width-2, 1), "…")
}

// canRetry reports whether F would re-check some failed issues.
func (m *model) canRetry() bool {
	return m.src.RetryFind != nil && len(m.findRes.Failed) > 0
}

// findSummary is the scan summary, followed by the failure count and the key
// that retries them. The hint is kept whole when the line is too narrow: the
// summary is what gets cut.
func (m *model) findSummary() string {
	summary := m.findRes.Summary()
	if n := len(m.findRes.Failed); n > 0 {
		hint := fmt.Sprintf(" · %d failed", n)
		if m.src.RetryFind != nil {
			hint += ", press F to retry them"
		}
		summary = ansi.Truncate(summary, max(m.width-2-ansi.StringWidth(hint), 1), "…") + hint
	}
	return m.th.muted.Render(summary)
}

// progressSuffix is " 37/120" while a Find load with known progress is in
// flight on the Find tab, else "".
func (m *model) progressSuffix() string {
	if !m.findLoad.loading || m.tab != tabFind || m.top() != nil || m.findProg.Total == 0 {
		return ""
	}
	return fmt.Sprintf(" %d/%d", m.findProg.Checked, m.findProg.Total)
}

// hasContent reports whether something is already on screen to refresh, as
// opposed to a first load that shows its own spinner.
func (m *model) hasContent() bool {
	if top := m.top(); top != nil {
		return top.load.loaded
	}
	if m.tab == tabFind {
		return m.findLoad.loaded
	}
	return m.load.loaded
}

// scrollHint shows how far a scrolling view is from its top, when it scrolls at all.
func (m *model) scrollHint(s *screen) string {
	if s.vp.TotalLineCount() <= s.vp.Height() {
		return ""
	}
	return m.th.muted.Render(fmt.Sprintf("%d%% · ↑/↓ scroll", int(s.vp.ScrollPercent()*100)))
}

func (m *model) body() string {
	if m.prompt != nil {
		return m.promptBody()
	}
	if top := m.top(); top != nil {
		return top.vp.View()
	}
	switch m.stateOf(m.tab) {
	case stateUnavailable:
		if m.tab == tabFind {
			return m.message("Nothing to search yet. Start dibs with a scope, for example:", "",
				"  "+m.th.accent.Render(`dibs tui org:etcd-io --label "good first issue"`))
		}
		return m.message("My PRs and review requests are not available.")
	case stateNoQuery:
		return m.message("No search yet. Press s to search, for example:", "", "  "+m.th.accent.Render(exampleQuery))
	case stateError:
		err := m.load.err
		if m.tab == tabFind {
			err = m.findLoad.err
		}
		return m.message(m.th.err.Render("Could not load: "+err.Error()), "", m.th.muted.Render("press R to retry"))
	case stateLoading:
		return m.message(m.spin.View() + " " + m.loadingText())
	case stateEmpty:
		return m.message(m.emptyText())
	}
	return m.activeList().View()
}

func (m *model) loadingText() string {
	switch m.tab {
	case tabFind:
		if m.findProg.Total > 0 {
			return fmt.Sprintf("Checking %d/%d…", m.findProg.Checked, m.findProg.Total)
		}
		if m.queryLine != "" {
			return "Searching " + m.queryLine + "…"
		}
		return "Searching…"
	case tabReview:
		return "Loading review requests…"
	}
	return "Loading your pull requests…"
}

func (m *model) emptyText() string {
	switch m.tab {
	case tabFind:
		if m.queryLine != "" {
			return "No free issues found for " + m.queryLine + "."
		}
		return "No free issues found."
	case tabReview:
		return "Nobody has asked for your review."
	}
	return "You have no open pull requests."
}

// message indents text a little and wraps it to the window.
func (m *model) message(lines ...string) string {
	return lipgloss.NewStyle().Padding(1, 2).Width(m.width).Render(strings.Join(lines, "\n"))
}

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
