// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/mine"
)

// prItem is one row of My PRs.
type prItem struct{ pr mine.PR }

func (i prItem) FilterValue() string {
	return fmt.Sprintf("%s#%d %s %s", i.pr.Repo, i.pr.Number, i.pr.Title, i.pr.Status.Reason)
}

// reviewItem is one row of Review requests.
type reviewItem struct{ r mine.ReviewRequest }

func (i reviewItem) FilterValue() string {
	return fmt.Sprintf("%s#%d %s @%s", i.r.Repo, i.r.Number, i.r.Title, i.r.Author)
}

// groupPRs orders PRs the way `dibs mine` prints them: on you, then waiting on
// others, then the ones that could not be inspected. Order inside a group is kept.
func groupPRs(prs []mine.PR) []mine.PR {
	var onYou, waiting, unknown []mine.PR
	for _, p := range prs {
		switch p.Status.On {
		case mine.OnYou:
			onYou = append(onYou, p)
		case mine.OnUnknown:
			unknown = append(unknown, p)
		default:
			waiting = append(waiting, p)
		}
	}
	return append(append(onYou, waiting...), unknown...)
}

func prItems(prs []mine.PR) []list.Item {
	items := make([]list.Item, 0, len(prs))
	for _, p := range groupPRs(prs) {
		items = append(items, prItem{p})
	}
	return items
}

func reviewItems(rs []mine.ReviewRequest) []list.Item {
	items := make([]list.Item, 0, len(rs))
	for _, r := range rs {
		items = append(items, reviewItem{r})
	}
	return items
}

const (
	sideWidth    = 7 // "WAITING", "ON YOU", "UNKNOWN"
	maxReasonCol = 45
	minReasonCol = 8
	minRepoCol   = 16
	pingWidth    = 5 // "ping?"
	maxRepoCol   = 32
	maxByCol     = 20
	minTitleCol  = 12
	colGap       = 2
	markerWidth  = 2
)

// rowDelegate draws one-line rows laid out to the width of the list.
type rowDelegate struct {
	th      *theme
	now     func() time.Time
	repoW   int  // widest "repo#n" in the list, capped at maxRepoCol
	reasonW int  // widest reason in the list
	byW     int  // widest "by @author" in the list, capped at maxByCol
	ageW    int  // widest age of a PR
	updW    int  // widest age of a review request
	pings   bool // some row is due a ping, so the ping column is worth its space
}

// newRowDelegate measures the items once so every row lines up.
func newRowDelegate(th *theme, now func() time.Time, items []list.Item) *rowDelegate {
	d := &rowDelegate{th: th, now: now}
	for _, it := range items {
		switch v := it.(type) {
		case prItem:
			d.repoW = max(d.repoW, ansi.StringWidth(ref(v.pr.Repo, v.pr.Number)))
			d.reasonW = max(d.reasonW, ansi.StringWidth(oneLine(v.pr.Status.Reason)))
			d.pings = d.pings || v.pr.Status.Nudge
			if !v.pr.Status.Since.IsZero() {
				d.ageW = max(d.ageW, len(age(now(), v.pr.Status.Since)))
			}
		case reviewItem:
			d.repoW = max(d.repoW, ansi.StringWidth(ref(v.r.Repo, v.r.Number)))
			d.byW = max(d.byW, ansi.StringWidth("by @"+v.r.Author))
			d.updW = max(d.updW, len(age(now(), v.r.Updated)))
		}
	}
	d.repoW = min(d.repoW, maxRepoCol)
	d.byW = min(d.byW, maxByCol)
	return d
}

func (d *rowDelegate) Height() int                         { return 1 }
func (d *rowDelegate) Spacing() int                        { return 0 }
func (d *rowDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

func (d *rowDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	th, width := d.th, m.Width()
	selected := index == m.Index()
	marker := "  "
	if selected {
		marker = th.accent.Render("▸ ")
	}
	title := func(s string) string {
		if selected {
			return th.selected.Render(s)
		}
		return s
	}
	gap := strings.Repeat(" ", colGap)

	switch v := item.(type) {
	case prItem:
		p := v.pr
		// Columns, in the order they claim width: SIDE, repo#n, REASON, AGE,
		// the ping marker, then TITLE gets what is left. Every width comes from
		// the whole list, so rows line up. The title is hidden when it would be
		// narrower than minTitleCol; only after that is the reason truncated.
		repoW, reasonW := d.repoW, min(d.reasonW, maxReasonCol)
		pingW := 0
		if d.pings {
			pingW = pingWidth
		}
		fixed := func() int {
			n := markerWidth + sideWidth + colGap + repoW + colGap + reasonW + colGap + d.ageW
			if pingW > 0 {
				n += colGap + pingW
			}
			return n
		}
		left := width - fixed()
		titleW := 0
		if left >= colGap+minTitleCol {
			titleW = left - colGap
		} else if left < 0 {
			cut := min(-left, max(reasonW-minReasonCol, 0))
			reasonW -= cut
			repoW -= min(-left-cut, max(repoW-minRepoCol, 0))
		}

		side, sideStyle := sideLabel(p.Status.On, th)
		ageText := ""
		if !p.Status.Since.IsZero() {
			ageText = age(d.now(), p.Status.Since)
		}
		cells := []string{
			marker + sideStyle.Render(fit(side, sideWidth)),
			th.muted.Render(fit(ref(p.Repo, p.Number), repoW)),
			fit(oneLine(p.Status.Reason), reasonW),
			th.muted.Render(fitRight(ageText, d.ageW)),
		}
		if pingW > 0 {
			ping := ""
			if p.Status.Nudge {
				ping = "ping?"
			}
			cells = append(cells, th.nudge.Render(fit(ping, pingW)))
		}
		if titleW > 0 {
			cells = append(cells, title(fit(oneLine(p.Title), titleW)))
		}
		fmt.Fprint(w, strings.TrimRight(strings.Join(cells, gap), " "))

	case reviewItem:
		r := v.r
		by := "by @" + r.Author
		updW := len("updated ") + d.updW
		byW := d.byW
		titleW := width - markerWidth - d.repoW - byW - updW - 3*colGap
		if titleW < minTitleCol {
			byW = 0
			titleW = width - markerWidth - d.repoW - updW - 2*colGap
		}
		cells := []string{
			marker + th.muted.Render(fit(ref(r.Repo, r.Number), d.repoW)),
			title(fit(oneLine(r.Title), max(titleW, 1))),
		}
		if byW > 0 {
			cells = append(cells, th.muted.Render(fit(by, byW)))
		}
		cells = append(cells, th.muted.Render("updated "+fitRight(age(d.now(), r.Updated), d.updW)))
		fmt.Fprint(w, strings.Join(cells, gap))
	}
}

// sideLabel is the SIDE column: who has the ball.
func sideLabel(on mine.Side, th *theme) (string, lipgloss.Style) {
	switch on {
	case mine.OnYou:
		return "ON YOU", th.onYou
	case mine.OnUnknown:
		return "UNKNOWN", th.unknown
	}
	return "WAITING", th.waiting
}

// sideSentence is the detail view's version of sideLabel.
func sideSentence(on mine.Side) string {
	switch on {
	case mine.OnYou:
		return "on you"
	case mine.OnReviewers:
		return "waiting on reviewers"
	case mine.OnMaintainers:
		return "waiting on maintainers"
	}
	return "unknown"
}

func ref(repo string, n int) string { return fmt.Sprintf("%s#%d", repo, n) }

// oneLine flattens whitespace so a title never breaks a row.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// fit truncates s to w cells with an ellipsis and pads it with spaces to exactly w.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
}

// fitRight is fit, right-aligned.
func fitRight(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return strings.Repeat(" ", max(w-ansi.StringWidth(s), 0)) + s
}

// age formats how long ago t was, compactly: 45m, 3h, 12d.
func age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", max(int(d.Minutes()), 0))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
