// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/labels"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
	"github.com/Aliexe-code/dibs/internal/textfmt"
)

type screenKind int

const (
	screenPR screenKind = iota
	screenIssue
	screenRules
	screenHealth
)

// screen is one view on the navigation stack. All of them scroll in a viewport.
type screen struct {
	id   int
	kind screenKind
	vp   viewport.Model

	pr     mine.PR      // screenPR
	issue  check.Report // screenIssue: the snapshot, replaced by a recheck
	repo   string       // screenRules, screenHealth
	rules  rules.Report
	health health.Report
	from   string // screenIssue breadcrumb: "" for Find, "Go to" for the g prompt

	load loadState
	seq  int // newest load of this view; older results are dropped
}

func (s *screen) url() string {
	switch s.kind {
	case screenPR:
		return s.pr.URL
	case screenIssue:
		return s.issue.URL
	}
	return "https://github.com/" + s.repo
}

func (s *screen) repoName() string {
	switch s.kind {
	case screenPR:
		return s.pr.Repo
	case screenIssue:
		return s.issue.Repo
	}
	return s.repo
}

func (m *model) top() *screen {
	if len(m.stack) == 0 {
		return nil
	}
	return m.stack[len(m.stack)-1]
}

func (m *model) push(s *screen) {
	m.nextID++
	s.id = m.nextID
	s.vp = viewport.New()
	m.stack = append(m.stack, s)
}

// drill pushes the rules or health view of the selected repo. A repo already
// fetched this session is shown from the cache without calling Sources.
func (m *model) drill(kind screenKind) tea.Cmd {
	repo, ok := m.selectedRepo()
	if !ok {
		m.setStatus("nothing selected", true)
		return nil
	}
	if t := m.top(); t != nil && t.kind == kind && t.repoName() == repo {
		return nil // already looking at it
	}
	return m.openRepo(kind, repo)
}

// openRepo pushes the rules or health view of repo, from the cache when this
// session already fetched it. It is how both the r and h keys and the go-to
// prompt open a repository.
func (m *model) openRepo(kind screenKind, repo string) tea.Cmd {
	s := &screen{kind: kind, repo: repo}
	switch kind {
	case screenRules:
		if m.src.Rules == nil {
			m.setStatus("rules are not available", true)
			return nil
		}
		if rep, ok := m.rulesCache[repo]; ok {
			s.rules, s.load.loaded = rep, true
			m.push(s)
			return nil
		}
	case screenHealth:
		if m.src.Health == nil {
			m.setStatus("health is not available", true)
			return nil
		}
		if rep, ok := m.healthCache[repo]; ok {
			s.health, s.load.loaded = rep, true
			m.push(s)
			return nil
		}
	}
	m.push(s)
	return m.loadScreen(s)
}

// loadScreen (re)loads what a stacked view shows: a recheck, or a repo's rules
// or health. The result carries the view's new seq, so an older one is dropped.
func (m *model) loadScreen(s *screen) tea.Cmd {
	ctx, id, repo := m.ctx, s.id, s.repoName()
	var fetch func() (any, error)
	switch s.kind {
	case screenPR:
		f, pr := m.src.MinePR, s.pr
		if f == nil {
			return nil
		}
		fetch = func() (any, error) { return f(ctx, pr) }
	case screenIssue:
		f, ref, stale := m.src.Check, github.IssueRef{Repo: s.issue.Repo, Number: s.issue.Number}, m.query.StaleAfter
		if f == nil {
			m.setStatus("recheck is not available", true)
			return nil
		}
		fetch = func() (any, error) { return f(ctx, ref, stale) }
	case screenRules:
		f := m.src.Rules
		if f == nil {
			return nil
		}
		fetch = func() (any, error) { return f(ctx, repo) }
	case screenHealth:
		f := m.src.Health
		if f == nil {
			return nil
		}
		fetch = func() (any, error) { return f(ctx, repo) }
	default:
		return nil
	}
	wasBusy := m.busy()
	m.screenSeq++
	s.seq = m.screenSeq
	s.load.loading, s.load.err = true, nil
	seq := s.seq
	return m.withSpinner(func() tea.Msg {
		v, err := fetch()
		return screenLoaded{id: id, seq: seq, repo: repo, val: v, err: err}
	}, wasBusy)
}

func (m *model) onScreenLoaded(msg screenLoaded) tea.Cmd {
	var cmd tea.Cmd
	var s *screen
	for _, c := range m.stack {
		if c.id == msg.id {
			s = c
		}
	}
	if msg.err == nil { // a finished report is worth keeping even if its view is gone
		switch v := msg.val.(type) {
		case rules.Report:
			m.rulesCache[msg.repo] = v
		case health.Report:
			m.healthCache[msg.repo] = v
		case mine.PR:
			cmd = m.onFullPR(v)
		}
	}
	if s == nil || s.seq != msg.seq {
		return cmd // popped, or a newer load of this view is in flight
	}
	s.load.loading = false
	if msg.err != nil {
		s.load.err = msg.err
		if s.kind == screenIssue {
			if s.load.loaded {
				m.setStatus("recheck failed: "+msg.err.Error(), true)
			} else {
				m.setStatus("could not load "+ref(s.issue.Repo, s.issue.Number)+": "+msg.err.Error(), true)
			}
		}
		if s.kind == screenPR {
			m.setStatus("could not load the full history: "+msg.err.Error(), true)
		}
		return cmd
	}
	s.load.loaded, s.load.err = true, nil
	switch v := msg.val.(type) {
	case check.Report:
		s.issue = v
	case rules.Report:
		s.rules = v
	case health.Report:
		s.health = v
	case mine.PR:
		s.pr = v
	}
	return cmd
}

// content renders what a view shows; the viewport scrolls it.
func (m *model) content(s *screen) string {
	inner := m.width - 4 // two cells of padding on each side
	var lines []string
	switch s.kind {
	case screenPR:
		lines = m.prLines(s.pr, inner)
		if s.load.loading {
			lines = append(lines, "", m.spin.View()+m.th.muted.Render(" loading full history…"))
		}
	case screenIssue:
		lines = m.issueScreenLines(s, inner)
	case screenRules:
		lines = m.repoLines("Rules", s, inner, m.rulesLines)
	case screenHealth:
		lines = m.repoLines("Health", s, inner, m.healthLines)
	}
	return lipgloss.NewStyle().Padding(0, 2).Width(m.width).Render(strings.Join(lines, "\n"))
}

const labelWidth = 12

// hang renders a label column with its text wrapped beside it.
func (m *model) hang(label, text string, inner int) string {
	return lipgloss.JoinHorizontal(lipgloss.Top,
		m.th.label.Render(fit(label, labelWidth))+" ",
		lipgloss.NewStyle().Width(max(inner-labelWidth-1, 10)).Render(text))
}

// indented renders s wrapped, with every line indented by two cells.
func (m *model) indented(s string, inner int) string {
	return lipgloss.JoinHorizontal(lipgloss.Top, "  ", lipgloss.NewStyle().Width(max(inner-2, 10)).Render(s))
}

// noteLine renders one wrapped, muted note.
func (m *model) noteLine(n string, inner int) string {
	return lipgloss.NewStyle().Width(inner).Render(m.th.muted.Render("note: " + n))
}

func (m *model) crumb(parts ...string) string {
	return m.th.muted.Render(strings.Join(parts, " › "))
}

func (m *model) heading(s string) string { return m.th.title.Render(s) }

func (m *model) prLines(p mine.PR, inner int) []string {
	now := m.src.Now()
	_, sideStyle := sideLabel(p.Status.On, &m.th)
	lines := []string{
		m.crumb("My PRs", ref(p.Repo, p.Number)),
		"",
		lipgloss.NewStyle().Bold(true).Width(inner).Render(textfmt.OneLine(p.Title)),
		"",
		m.hang("URL", m.th.repo.Underline(true).Render(p.URL), inner),
		m.hang("Side", sideStyle.Render(sideSentence(p.Status.On)), inner),
		m.hang("Reason", p.Status.Reason, inner),
	}
	if !p.Status.Since.IsZero() {
		lines = append(lines, m.hang("Waiting", fmt.Sprintf("%s (since %s)", textfmt.Age(now, p.Status.Since), p.Status.Since.Format("2006-01-02")), inner))
	}
	if p.Status.Nudge {
		days := int(mine.NudgeAfter.Hours() / 24)
		lines = append(lines, "", lipgloss.NewStyle().Width(inner).Render(m.th.nudge.Render(fmt.Sprintf(
			"A polite ping is due: this has waited %d+ days on others. Leave a short, friendly comment asking if anything blocks the review.", days))))
	}
	return lines
}

// issueScreenLines wraps the check report with its breadcrumb, and shows the
// loading or error message until the report is there.
func (m *model) issueScreenLines(s *screen, inner int) []string {
	from := s.from
	if from == "" {
		from = "Find"
	}
	lines := []string{m.crumb(from, ref(s.issue.Repo, s.issue.Number)), ""}
	switch {
	case !s.load.loaded && s.load.err != nil:
		return append(lines,
			lipgloss.NewStyle().Width(inner).Render(m.th.err.Render("Could not load: "+s.load.err.Error())),
			"", m.th.muted.Render("press R to retry"))
	case !s.load.loaded:
		return append(lines, m.spin.View()+" Loading "+ref(s.issue.Repo, s.issue.Number)+"…")
	}
	return append(lines, m.issueLines(s.issue, inner)...)
}

// issueLines is the check report: verdict and advice, facts, claims, linked PRs
// and the last comments.
func (m *model) issueLines(r check.Report, inner int) []string {
	now := m.src.Now()
	labelText := m.th.muted.Render("-")
	if len(r.Labels) > 0 {
		styled := make([]string, len(r.Labels))
		for i, l := range r.Labels {
			styled[i] = m.th.labelStyle(labels.KindOf(l)).Render(l)
		}
		labelText = strings.Join(styled, m.th.muted.Render(", "))
	}
	lines := []string{
		lipgloss.NewStyle().Bold(true).Width(inner).Render(textfmt.OneLine(r.Title)),
		"",
		m.hang("URL", m.th.repo.Underline(true).Render(r.URL), inner),
		m.hang("Verdict", verdictStyle(r.Verdict, &m.th).Render(string(r.Verdict)), inner),
		m.hang("Advice", r.Advice, inner),
		m.hang("Labels", labelText, inner),
		m.hang("Author", m.th.repo.Render("@"+r.Author), inner),
		m.hang("Created", fmt.Sprintf("%s (%s)", r.Created.Format("2006-01-02"), textfmt.Ago(now, r.Created)), inner),
		m.hang("Last active", textfmt.Ago(now, r.LastActivity), inner),
	}
	// Empty sections take one line each, so the description stays in sight.
	if len(r.Claims) == 0 {
		lines = append(lines, m.hang("Claims", m.th.muted.Render("none"), inner))
	}
	if len(r.LinkedPRs) == 0 {
		lines = append(lines, m.hang("Linked PRs", m.th.muted.Render("none"), inner))
	}
	if len(r.Claims) > 0 {
		lines = append(lines, "", m.heading(fmt.Sprintf("Claims (%d)", len(r.Claims))))
	}
	for _, c := range r.Claims {
		s := fmt.Sprintf("%s via %s, since %s, last active %s", m.th.repo.Render("@"+c.User), c.Via, c.Since.Format("2006-01-02"), textfmt.Ago(now, c.LastActivity))
		switch {
		case c.Via == "comment":
			s += "  " + m.th.muted.Render("comment only")
		case c.Stale:
			s += "  " + m.th.unknown.Bold(true).Render("STALE")
		}
		lines = append(lines, m.indented(s, inner))
	}
	if len(r.Commits) > 0 {
		lines = append(lines, "", m.heading(fmt.Sprintf("Commits (%d)", len(r.Commits))))
		for _, c := range r.Commits {
			sha := c.SHA
			if len(sha) > 7 {
				sha = sha[:7]
			}
			s := fmt.Sprintf("%s %s, %s", m.th.repo.Render(sha), m.th.repo.Render("@"+c.Actor), textfmt.Ago(now, c.At))
			lines = append(lines, m.indented(s, inner))
		}
	}
	if len(r.LinkedPRs) > 0 {
		lines = append(lines, "", m.heading(fmt.Sprintf("Linked PRs (%d)", len(r.LinkedPRs))))
	}
	for _, pr := range r.LinkedPRs {
		stStyle := m.th.muted
		switch pr.State {
		case "open":
			stStyle = m.th.ok.Bold(true)
		case "merged":
			stStyle = m.th.accent.Bold(true)
		}
		s := fmt.Sprintf("%s %s %s, %s: %s",
			m.th.repo.Render(fmt.Sprintf("#%d", pr.Number)),
			stStyle.Render(pr.State),
			m.th.repo.Render("@"+pr.Author),
			textfmt.Ago(now, pr.Updated),
			textfmt.OneLine(pr.Title))
		lines = append(lines, m.indented(s, inner))
	}
	lines = append(lines, "", m.heading("Description"))
	lines = append(lines, m.descriptionLines(r.Body, inner)...)
	if len(r.RecentComments) > 0 {
		lines = append(lines, "", m.heading("Recent comments"))
	}
	for _, c := range r.RecentComments {
		body := textfmt.OneLine(plainBody(c.Body))
		if rs := []rune(body); len(rs) > maxCommentRunes {
			body = string(rs[:maxCommentRunes-1]) + "…"
		}
		s := fmt.Sprintf("%s %s: %s", m.th.muted.Render(c.CreatedAt.Format("2006-01-02")), m.th.repo.Render("@"+c.User.Login), body)
		lines = append(lines, m.indented(s, inner))
	}
	return lines
}

const maxCommentRunes = 300

// maxBodyLines is how much of a description the detail view shows, so a long
// log does not bury the comments.
const maxBodyLines = 40

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`) // issue template hints
	foldTag     = regexp.MustCompile(`(?i)</?(?:details|summary)[^>]*>`)
	mdHeading   = regexp.MustCompile(`^#{1,6}\s+(.+)$`)
)

// plainBody drops what GitHub does not show either (HTML comments, fold tags)
// and every control character, so a body cannot drive the terminal.
func plainBody(s string) string {
	s = foldTag.ReplaceAllString(htmlComment.ReplaceAllString(s, ""), "")
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// descriptionLines is the start of an issue's description: Markdown kept as
// text, with headings in bold and code blocks muted and indented.
func (m *model) descriptionLines(body string, inner int) []string {
	var out []string
	code, blank := false, true // blank: the last line was empty, so skip another
	for _, line := range strings.Split(plainBody(body), "\n") {
		line = strings.TrimRight(line, " ")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			code = !code
			continue
		}
		if line == "" {
			if !blank {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		switch h := mdHeading.FindStringSubmatch(line); {
		case code:
			line = m.indented(m.th.muted.Render(line), inner-2)
			line = "  " + strings.ReplaceAll(line, "\n", "\n  ")
		case h != nil:
			line = m.indented(lipgloss.NewStyle().Bold(true).Render(h[1]), inner)
		default:
			line = m.indented(line, inner)
		}
		out = append(out, strings.Split(line, "\n")...)
		if len(out) > maxBodyLines {
			return append(out[:maxBodyLines], m.th.muted.Render("  … press o to read the rest on GitHub"))
		}
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	if len(out) == 0 {
		return []string{m.th.muted.Render("  none")}
	}
	return out
}

// repoLines wraps a repo view's body with its breadcrumb, and shows the
// loading or error message until the report is there.
func (m *model) repoLines(title string, s *screen, inner int, body func(*screen, int) []string) []string {
	lines := []string{m.crumb(title, s.repo), ""}
	switch {
	case s.load.err != nil:
		return append(lines,
			lipgloss.NewStyle().Width(inner).Render(m.th.err.Render("Could not load: "+s.load.err.Error())),
			"", m.th.muted.Render("press R to retry"))
	case !s.load.loaded:
		return append(lines, m.spin.View()+" Loading "+strings.ToLower(title)+" for "+s.repo+"…")
	}
	return append(lines, body(s, inner)...)
}

func (m *model) rulesLines(s *screen, inner int) []string {
	rep := s.rules
	var lines []string
	if rep.Contributing != "" {
		lines = append(lines, m.th.muted.Render("Read first: ")+m.th.repo.Render(rep.Contributing), "")
	}
	if len(rep.Rules) == 0 {
		lines = append(lines, "No contribution rules detected. Read the README and recent merged PRs.")
	}
	idW := 0
	for _, r := range rep.Rules {
		idW = max(idW, len(r.ID))
	}
	for _, sec := range []struct {
		title, level string
		style        lipgloss.Style
	}{
		{"REQUIRED", rules.Required, m.th.onYou},
		{"LIKELY", rules.Likely, m.th.unknown.Bold(true)},
	} {
		first := true
		for _, r := range rep.Rules {
			if r.Level != sec.level {
				continue
			}
			if first {
				lines = append(lines, sec.style.Render(sec.title))
				first = false
			}
			text := lipgloss.NewStyle().Width(max(inner-2-idW-2, 10)).Render(
				r.Summary + "\n" + m.th.ok.Render("do: ") + r.Do + "\n" + m.th.muted.Render("evidence: ") + strings.Join(r.Evidence, "; "))
			lines = append(lines, lipgloss.JoinHorizontal(lipgloss.Top, "  "+m.th.accent.Bold(true).Render(fit(r.ID, idW))+"  ", text), "")
		}
	}
	for _, n := range rep.Notes {
		lines = append(lines, m.noteLine(n, inner))
	}
	return lines
}

func (m *model) healthLines(s *screen, inner int) []string {
	r, now := s.health, m.src.Now()
	scoreStyle := m.th.err
	switch {
	case r.Score >= 70:
		scoreStyle = m.th.ok
	case r.Score >= 40:
		scoreStyle = m.th.unknown
	}
	release := "-"
	if r.LastRelease != "" {
		release = fmt.Sprintf("%s (%s)", r.LastRelease, textfmt.Ago(now, r.LastReleaseAt))
	}
	license := r.License
	if license == "" {
		license = "-"
	}
	lines := []string{
		m.hang("Score", scoreStyle.Render(fmt.Sprintf("%d / 100", r.Score)), inner),
		m.hang("Stars", textfmt.Compact(r.Stars), inner),
		m.hang("License", license, inner),
		m.hang("Last push", textfmt.Ago(now, r.LastPush), inner),
		m.hang("Release", release, inner),
	}
	if r.Archived {
		lines = append(lines, m.hang("Archived", m.th.err.Render("yes"), inner))
	}
	lines = append(lines, "", m.heading(fmt.Sprintf("Outside contributors, last %d days", r.WindowDays)),
		m.hang("Authors", fmt.Sprint(r.OutsideAuthors), inner),
		m.hang("Accepted", textfmt.Pct(r.OutsideAcceptance), inner),
		m.hang("1st reply", textfmt.Days(r.MedianFirstReply), inner),
		m.hang("Merge time", textfmt.Days(r.MedianMergeDays), inner),
		m.hang("Merged PRs", fmt.Sprint(r.MergedPRs), inner),
		m.hang("Easy issues", fmt.Sprint(r.EasyIssues), inner),
	)
	for _, n := range r.Notes {
		if len(lines) > 0 && !strings.HasPrefix(lines[len(lines)-1], "note") {
			lines = append(lines, "")
		}
		lines = append(lines, m.noteLine(n, inner))
	}
	return lines
}

// verdictStyle colours a verdict: green when it is free, yellow when it needs a closer look.
func verdictStyle(v check.Verdict, th *theme) lipgloss.Style {
	switch v {
	case check.Free:
		return th.ok.Bold(true)
	case check.MaybeFixed, check.Tracking:
		return th.unknown.Bold(true)
	}
	return th.err.Bold(true)
}
