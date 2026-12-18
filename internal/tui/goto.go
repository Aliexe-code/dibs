// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

// maxTargets is how many go-to targets the prompt remembers for this session.
const maxTargets = 10

// openGotoPrompt opens the go-to prompt, from any tab or view. A target opened
// from it is pushed on top of what is on screen, so esc returns there.
func (m *model) openGotoPrompt() {
	if m.prompt != nil {
		return
	}
	m.prompt = m.newPrompt(promptGoto, "", "issue URL, owner/repo#123, or owner/repo")
}

// submitGoto opens the issue or repo the prompt holds, or shows why it cannot.
func (m *model) submitGoto() tea.Cmd {
	p := m.prompt
	line := strings.TrimSpace(p.input.Value())
	if line == "" {
		p.err = "type an issue or repo, for example " + exampleTarget
		return nil
	}
	ref, repo, err := parseTarget(line)
	if err != nil {
		p.err = err.Error()
		return nil
	}
	if repo != "" {
		if m.src.Rules == nil {
			p.err = "rules are not available"
			return nil
		}
		m.prompt = nil
		m.rememberTarget(repo)
		return m.openRepo(screenRules, repo)
	}
	if m.src.Check == nil {
		p.err = "checking issues is not available"
		return nil
	}
	m.prompt = nil
	m.rememberTarget(ref.String())
	return m.openIssueRef(ref)
}

// parseTarget parses a go-to line as an issue (or PR) reference or as a repo.
// Exactly one of the results is set. It accepts what ParseIssueRef and
// ParseRepo accept, ignoring a trailing ".git" or "/" as typed in a URL.
func parseTarget(line string) (github.IssueRef, string, error) {
	line = trimTarget(line)
	if ref, err := github.ParseIssueRef([]string{line}); err == nil {
		return ref, "", nil
	}
	if repo, err := github.ParseRepo(line); err == nil {
		return github.IssueRef{}, repo, nil
	}
	return github.IssueRef{}, "", fmt.Errorf(
		"cannot go to %q: want a GitHub issue or PR URL, owner/repo#123, or owner/repo", line)
}

// trimTarget trims space and any trailing ".git" or "/" from a target.
func trimTarget(s string) string {
	s = strings.TrimSpace(s)
	for {
		t := strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
		if t == s {
			return s
		}
		s = t
	}
}

// rememberTarget puts target at the front of the prompt's history, without a
// duplicate, keeping the newest maxTargets.
func (m *model) rememberTarget(target string) {
	m.targetHistory = slices.DeleteFunc(slices.Clone(m.targetHistory), func(t string) bool { return t == target })
	m.targetHistory = append([]string{target}, m.targetHistory...)
	if len(m.targetHistory) > maxTargets {
		m.targetHistory = m.targetHistory[:maxTargets]
	}
}

// recallTarget moves through the remembered targets: up picks the newest first,
// down walks back to what was typed before.
func (m *model) recallTarget(down bool) {
	p, hs := m.prompt, m.targetHistory
	if len(hs) == 0 {
		return
	}
	if p.pick == -1 {
		p.stash = p.input.Value()
	}
	next := p.pick
	switch {
	case down && p.pick >= 0:
		next--
	case !down && p.pick < len(hs)-1:
		next++
	default:
		return
	}
	p.pick = next
	if p.pick < 0 {
		p.input.SetValue(p.stash)
	} else {
		p.input.SetValue(hs[p.pick])
	}
	p.input.CursorEnd()
	p.err = ""
}

// openIssueRef opens the issue detail of ref, loading its check report.
func (m *model) openIssueRef(ref github.IssueRef) tea.Cmd {
	s := &screen{kind: screenIssue, from: "Go to", issue: check.Report{
		Repo: ref.Repo, Number: ref.Number,
		URL: fmt.Sprintf("https://github.com/%s/issues/%d", ref.Repo, ref.Number),
	}}
	m.push(s)
	return m.loadScreen(s)
}

// targetLines is the recent go-to targets under the prompt, or a hint.
func (m *model) targetLines() []string {
	if len(m.targetHistory) == 0 {
		return []string{"", "  " + m.th.muted.Render("Try "+exampleTarget+".")}
	}
	lines := []string{"", "  " + m.th.muted.Render("Recent")}
	for i, t := range m.targetHistory {
		if i == m.prompt.pick {
			lines = append(lines, "  "+m.th.accent.Render("> "+t))
			continue
		}
		lines = append(lines, "  "+"  "+t)
	}
	return lines
}
