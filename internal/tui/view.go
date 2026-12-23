// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/progress"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/textfmt"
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
	plain := "dibs"
	styled := m.th.title.Render("dibs")
	if user != "" {
		plain += " · " + user
		styled += m.th.muted.Render(" · ") + m.th.accent.Render(user)
	}
	if (m.tab == tabFind || m.tab == tabWatch) && m.queryLine != "" && m.top() == nil {
		qLabel := m.queryLine
		if name := m.savedNameOf(m.queryLine); name != "" {
			qLabel = name
		}
		plain += " · " + qLabel
		styled += m.th.muted.Render(" · ") + m.th.repo.Render(qLabel)
	}
	if m.width > 2 && ansi.StringWidth(plain) > m.width-2 {
		return " " + m.th.title.Render(ansi.Truncate(plain, m.width-2, "…"))
	}
	return " " + styled
}

func (m *model) tabBar() string {
	names := [numTabs]string{"1 My PRs", "2 Find", "3 Review requests", "4 Watch"}
	unseen := m.watchUnseen()
	if unseen > 0 {
		names[tabWatch] += fmt.Sprintf(" (%d)", unseen)
	}
	parts := make([]string, numTabs)
	for i, n := range names {
		switch {
		case tab(i) == m.tab:
			parts[i] = m.th.tabOn.Render(n)
		case tab(i) == tabWatch && unseen > 0:
			badge := fmt.Sprintf(" (%d)", unseen)
			parts[i] = lipgloss.NewStyle().Padding(0, 1).Render(
				m.th.tabOff.UnsetPadding().Render("4 Watch") + m.th.tabBadge.Render(badge))
		default:
			parts[i] = m.th.tabOff.Render(n)
		}
	}
	return " " + strings.Join(parts, m.th.muted.Render("·"))
}

// footer is the status line followed by the help.
func (m *model) footer() string {
	h := m.helpSet()
	return m.statusLine() + "\n" + m.helpView(h)
}

// helpView is the key help. The short help drops keys from its end until the
// rest fits, but never "? help": it is the way to the keys that were dropped.
func (m *model) helpView(h helpSet) string {
	if !m.help.ShowAll && slices.ContainsFunc(h.short, isHelpKey) {
		full := m.help
		full.SetWidth(0)
		h.short = slices.Clone(h.short)
		for lipgloss.Width(full.ShortHelpView(h.short)) > m.width {
			i := len(h.short) - 1
			if i > 0 && isHelpKey(h.short[i]) {
				i--
			}
			if i <= 0 {
				break
			}
			h.short = slices.Delete(h.short, i, i+1)
		}
	}
	return m.help.View(h)
}

func isHelpKey(b key.Binding) bool { return b.Help().Key == "?" }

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
	case m.showingList() && m.activeList().SettingFilter():
		return m.keys.helpFor(helpFilter)
	case m.stateOf(m.tab) == stateNoQuery:
		h := m.keys.helpFor(helpFindIdle)
		if m.tab != tabFind || !m.opts.NoToken || m.noTokenDismissed {
			h = h.without("x")
		}
		return h
	case !m.showingList():
		if m.tab == tabWatch && m.watchLoad.loaded {
			return m.keys.helpFor(helpWatchEmpty).with(m.searchKeys()...)
		}
		return m.keys.helpFor(helpIdle).with(m.searchKeys()...)
	case m.tab == tabReview:
		return m.keys.helpFor(helpReview)
	case m.tab == tabFind && m.canRetry():
		return m.keys.helpFor(helpFindFailed).with(m.searchKeys()...)
	case m.tab == tabFind:
		return m.keys.helpFor(helpFind).with(m.searchKeys()...)
	case m.tab == tabWatch:
		return m.keys.helpFor(helpWatch).with(m.searchKeys()...)
	}
	return m.keys.helpFor(helpMine)
}

// searchKeys are the keys that search from the Find and Watch tabs: s when
// searching is possible, and (Find only) n when the search has more issues and
// S when there is a search to save and somewhere to save it.
func (m *model) searchKeys() []key.Binding {
	switch {
	case m.tab == tabFind && m.src.ParseQuery != nil && m.src.Find != nil:
		keys := []key.Binding{m.keys.search}
		if m.queryLine != "" && m.src.Searches != nil && m.cfgErr == nil {
			keys = append(keys, m.keys.save)
		}
		if m.canLoadMore() {
			keys = slices.Insert(keys, 1, m.keys.more)
		}
		return keys
	case m.tab == tabWatch && m.src.ParseQuery != nil && m.src.Watch != nil:
		return []key.Binding{m.keys.search}
	}
	return nil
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
	if m.prompt.input.Value() != "" {
		h = h.without("tab")
	}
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
		s = m.spin.View() + m.th.accent.Render(" Refreshing…") + m.th.muted.Render(m.progressSuffix())
	case m.top() != nil:
		s = m.scrollHint(m.top())
	case m.tab == tabFind:
		if m.findLoad.loaded {
			s = m.findSummary()
		}
	case m.tab == tabWatch:
		s = m.watchSummary()
	case m.load.loaded:
		notes := m.rep.Notes
		if m.tab == tabReview { // it is about the statuses in My PRs
			notes = slices.DeleteFunc(slices.Clone(notes), func(n string) bool { return n == mine.SummaryNote })
		}
		if len(notes) > 0 {
			s = m.th.muted.Render("note: " + strings.Join(notes, " · "))
		}
	}
	return " " + ansi.Truncate(s, max(m.width-2, 1), "…")
}

// watchSummary is the Watch tab's footer: the last poll's error (if any), when
// the next check is due, and the last successful poll's summary.
func (m *model) watchSummary() string {
	var parts []string
	dots := m.th.muted.Render(" · ")
	if m.watchErr != nil {
		parts = append(parts, m.th.err.Render("poll failed: "+textfmt.OneLine(m.watchErr.Error())))
	}
	if next := m.nextCheckText(); next != "" {
		parts = append(parts, m.th.muted.Render(next))
	}
	if m.watchLast != "" {
		parts = append(parts, m.th.muted.Render(m.watchLast))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, dots)
}

// nextCheckText is "next check in 7m" for the footer.
func (m *model) nextCheckText() string {
	if m.watchNext.IsZero() {
		return ""
	}
	left := m.watchNext.Sub(m.src.Now())
	switch {
	case left <= 0:
		return "next check due"
	case left < time.Minute:
		return "next check in <1m"
	}
	return fmt.Sprintf("next check in %dm", int((left+time.Minute-1)/time.Minute))
}

// canRetry reports whether F would re-check some failed issues.
func (m *model) canRetry() bool {
	return m.src.RetryFind != nil && len(m.findRes.Failed) > 0
}

// findCounts says what the list holds and what it leaves out: "27 free ·
// checked 50 of 312 · n loads more · hidden: 15 with a PR, 8 assigned". The
// reasons come last, because a narrow window cuts the end.
func (m *model) findCounts() string {
	r := m.findRes
	free := fmt.Sprintf("%d free", r.Kept)
	if n := len(r.Candidates); n < r.Kept {
		free += fmt.Sprintf(" (showing %d)", n)
	}
	checked := fmt.Sprintf("checked %d", r.Scanned)
	if r.Found > r.Scanned {
		checked += fmt.Sprintf(" of %d", r.Found)
	}
	parts := []string{free, checked}
	if r.Partial {
		parts = append(parts, "stopped at --max-requests")
	}
	if m.canLoadMore() {
		parts = append(parts, "n loads more")
	}
	if hidden := hiddenText(r.Rejected); hidden != "" {
		parts = append(parts, "hidden: "+hidden)
	}
	return strings.Join(parts, " · ")
}

// hiddenText says why issues were left out, the most common reason first.
func hiddenText(rejected map[check.Verdict]int) string {
	verdicts := slices.SortedFunc(maps.Keys(rejected), func(a, b check.Verdict) int {
		return cmp.Or(cmp.Compare(rejected[b], rejected[a]), cmp.Compare(a, b))
	})
	parts := make([]string, len(verdicts))
	for i, v := range verdicts {
		why := string(v)
		switch v {
		case check.Claimed:
			why = "assigned"
		case check.HasOpenPR:
			why = "with a PR"
		case check.HasCommit:
			why = "with a commit"
		case check.MaybeFixed:
			why = "maybe fixed"
		case check.Tracking:
			why = "tracking"
		case check.Closed:
			why = "closed"
		}
		parts[i] = fmt.Sprintf("%d %s", rejected[v], why)
	}
	return strings.Join(parts, ", ")
}

// findSummary is findCounts, followed by the failure count and the key
// that retries them. The hint is kept whole when the line is too narrow: the
// summary is what gets cut.
func (m *model) findSummary() string {
	summary := m.findCounts()
	if n := len(m.findRes.Failed); n > 0 {
		hint := fmt.Sprintf(" · %d failed", n)
		if m.src.RetryFind != nil {
			hint += ", press F to retry them"
		}
		summary = ansi.Truncate(summary, max(m.width-2-ansi.StringWidth(hint), 1), "…")
		return m.th.muted.Render(summary) + m.th.err.Render(hint)
	}
	return m.th.muted.Render(summary)
}

// progressSuffix is " 37/120" while a Find or Watch scan with known progress
// is in flight on its tab, else "".
func (m *model) progressSuffix() string {
	if m.top() != nil {
		return ""
	}
	switch m.tab {
	case tabFind:
		if m.findLoad.loading && m.findProg.Total > 0 {
			return fmt.Sprintf(" %d/%d", m.findProg.Checked, m.findProg.Total)
		}
	case tabWatch:
		if m.watchLoad.loading && m.watchProg.Total > 0 {
			return fmt.Sprintf(" %d/%d", m.watchProg.Checked, m.watchProg.Total)
		}
	}
	return ""
}

// hasContent reports whether something is already on screen to refresh, as
// opposed to a first load that shows its own spinner.
func (m *model) hasContent() bool {
	if top := m.top(); top != nil {
		return top.load.loaded
	}
	switch m.tab {
	case tabFind:
		return m.findLoad.loaded
	case tabWatch:
		return m.watchLoad.loaded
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
		switch m.tab {
		case tabFind:
			return m.message("Nothing to search yet. Start dibs with a scope, for example:", "",
				"  "+m.th.accent.Render(`dibs tui org:etcd-io --label "good first issue"`))
		case tabWatch:
			return m.message("The Watch tab is not available.")
		}
		return m.message("My PRs and review requests are not available.")
	case stateNoQuery:
		if m.tab == tabWatch {
			card := m.th.box.Width(max(m.width-6, 20)).Render(strings.Join([]string{
				"No search to watch yet. Press " + m.th.accent.Bold(true).Render("s") + " to search or pick a saved search, for example:",
				"",
				"  " + m.th.accent.Bold(true).Render(exampleQuery),
			}, "\n"))
			return m.message(strings.Split(card, "\n")...)
		}
		card := m.th.box.Width(max(m.width-6, 20)).Render(strings.Join([]string{
			"No search yet. Press " + m.th.accent.Bold(true).Render("s") + " to search, for example:",
			"",
			"  " + m.th.accent.Bold(true).Render(exampleQuery),
			"",
			m.th.muted.Render("Save a search with S; press ? for all keys."),
		}, "\n"))
		var lines []string
		if m.opts.NoToken && !m.noTokenDismissed {
			warn := m.th.warnBox.Width(max(m.width-6, 20)).Render(strings.Join([]string{
				m.th.unknown.Bold(true).Render("No GitHub token found. Anonymous access is limited to 60 requests an hour."),
				"Run " + m.th.repo.Render("gh auth login") + " or set " + m.th.repo.Render("GITHUB_TOKEN") + ".  " + m.th.muted.Render("(x to dismiss)"),
			}, "\n"))
			lines = append(lines, strings.Split(warn, "\n")...)
			lines = append(lines, "")
		}
		lines = append(lines, strings.Split(card, "\n")...)
		return m.message(lines...)
	case stateError:
		err := m.load.err
		switch m.tab {
		case tabFind:
			err = m.findLoad.err
		case tabWatch:
			err = m.watchErr
		}
		return m.message(m.th.err.Render("Could not load: "+err.Error()), "", m.th.muted.Render("press R to retry"))
	case stateLoading:
		return m.loadingView()
	case stateEmpty:
		return m.message(m.emptyText())
	}
	return m.listView(m.activeList())
}

// listView is a list with its column header: the list's own first line (blank,
// or the filter box while filtering), then the header, then the rows. The list
// is shorter than the body to make room, so the header never scrolls. The
// selected row's full title sits under the rows.
func (m *model) listView(l *list.Model) string {
	v := l.View()
	items := l.Items()
	if len(items) == 0 {
		return v
	}
	head := newRowDelegate(&m.th, m.src.Now, items).header(items[0], l.Width())
	first, rest, _ := strings.Cut(v, "\n")
	pattern := m.th.accent.Render(ansi.Truncate(textfmt.OneLine(l.FilterValue()), max(m.width/2, 10), "…"))
	switch {
	case len(l.VisibleItems()) == 0:
		rest = clip("\n  Nothing matches "+pattern+". "+m.th.muted.Render("esc clears the filter."), strings.Count(rest, "\n")+1)
	case l.FilterState() == list.FilterApplied:
		first = "  " + m.th.muted.Render("filter: ") + pattern +
			m.th.muted.Render(fmt.Sprintf(" · %d of %d · esc clears it", len(l.VisibleItems()), len(items)))
	}
	return strings.Join(append([]string{first, head, rest}, m.preview(l)...), "\n")
}

// previewHeight is how many lines preview takes: a blank one, then two for the
// title, or one when the window is short.
func (m *model) previewHeight() int {
	switch {
	case m.bodyH >= 14:
		return 3
	case m.bodyH >= 8:
		return 2
	}
	return 0
}

// preview names the selected row in full, since rows cut long titles.
func (m *model) preview(l *list.Model) []string {
	h := m.previewHeight()
	if h == 0 {
		return nil
	}
	out := make([]string, h) // the first line stays blank
	var name, title string
	switch it := l.SelectedItem().(type) {
	case prItem:
		name, title = ref(it.pr.Repo, it.pr.Number), it.pr.Title
	case reviewItem:
		name, title = ref(it.r.Repo, it.r.Number), it.r.Title
	case issueItem:
		name, title = ref(it.c.Repo, it.c.Number), it.c.Title
	case watchItem:
		name, title = ref(it.e.c.Repo, it.e.c.Number), it.e.c.Title
	default:
		return out
	}
	w := max(m.width-2*markerWidth, 10)
	lines := strings.Split(ansi.Wrap(name+"  "+textfmt.OneLine(title), w, ""), "\n")
	if n := h - 1; len(lines) > n {
		lines[n-1] = ansi.Truncate(strings.Join(lines[n-1:], " "), w, "…")
		lines = lines[:n]
	}
	if rest, ok := strings.CutPrefix(lines[0], name); ok {
		lines[0] = m.th.repo.Render(name) + rest
	}
	for i, line := range lines {
		out[i+1] = strings.Repeat(" ", markerWidth) + line
	}
	return out
}

func (m *model) loadingView() string {
	lines := []string{m.spin.View() + " " + m.th.selected.Render(m.loadingText())}
	if m.tab == tabFind && m.findProg.Total > 0 {
		lines = append(lines, "", m.renderProgressBar(&m.findProgBar))
	} else if m.tab == tabWatch && m.watchProg.Total > 0 {
		lines = append(lines, "", m.renderProgressBar(&m.watchProgBar))
	}
	if (m.tab == tabFind || m.tab == tabWatch) && m.queryLine != "" {
		lines = append(lines, "", m.th.muted.Render("query: ")+m.th.repo.Render(m.queryLine))
	}
	card := m.th.box.Width(max(m.width-6, 20)).Render(strings.Join(lines, "\n"))
	return m.message(strings.Split(card, "\n")...)
}

func (m *model) renderProgressBar(bar *progress.Model) string {
	return bar.View()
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
	case tabWatch:
		if m.watchProg.Total > 0 {
			return fmt.Sprintf("Checking %d/%d…", m.watchProg.Checked, m.watchProg.Total)
		}
		if m.queryLine != "" {
			return "Checking " + m.queryLine + "…"
		}
		return "Checking…"
	case tabReview:
		return "Loading review requests…"
	}
	return "Loading your pull requests…"
}

func (m *model) emptyText() string {
	switch m.tab {
	case tabFind:
		text := "No free issues found."
		if m.queryLine != "" {
			text = "No free issues found for " + m.queryLine + "."
		}
		if m.canLoadMore() {
			text += " Press n to check more."
		}
		return text
	case tabWatch:
		if m.watchAll {
			if m.queryLine != "" {
				return "No free issues found for " + m.queryLine + "."
			}
			return "No free issues found."
		}
		if m.queryLine != "" {
			return "No new issues yet for " + m.queryLine + ". Press a to show all current."
		}
		return "No new issues yet. Press a to show all current."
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
