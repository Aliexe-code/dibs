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

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/textfmt"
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

// issueItem is one row of Find.
type issueItem struct{ c check.Report }

func (i issueItem) FilterValue() string {
	return fmt.Sprintf("%s#%d %s %s %s", i.c.Repo, i.c.Number, i.c.Title, i.c.Verdict, strings.Join(i.c.Labels, " "))
}

// watchItem is one row of Watch.
type watchItem struct{ e watchEntry }

func (i watchItem) FilterValue() string {
	c := i.e.c
	return fmt.Sprintf("%s#%d %s %s %s", c.Repo, c.Number, c.Title, c.Verdict, strings.Join(c.Labels, " "))
}

func issueItems(cs []check.Report) []list.Item {
	items := make([]list.Item, 0, len(cs))
	for _, c := range cs {
		items = append(items, issueItem{c})
	}
	return items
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
	issAgeW int  // widest last-activity age of a Find row
	verdW   int  // widest verdict of a Find or Watch row
	cmtW    int  // widest comment count of a Find row
	foundW  int  // widest "found" time of a Watch row
	hasNew  bool // some Watch row is new, so the "new" column is worth its space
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
			d.reasonW = max(d.reasonW, ansi.StringWidth(textfmt.OneLine(v.pr.Status.Reason)))
			d.pings = d.pings || v.pr.Status.Nudge
			if !v.pr.Status.Since.IsZero() {
				d.ageW = max(d.ageW, len(textfmt.Age(now(), v.pr.Status.Since)))
			}
		case issueItem:
			d.repoW = max(d.repoW, ansi.StringWidth(ref(v.c.Repo, v.c.Number)))
			d.verdW = max(d.verdW, len(v.c.Verdict))
			d.issAgeW = max(d.issAgeW, len(textfmt.Age(now(), v.c.LastActivity)))
			d.cmtW = max(d.cmtW, len(commentsText(v.c.Comments)))
		case watchItem:
			d.repoW = max(d.repoW, ansi.StringWidth(ref(v.e.c.Repo, v.e.c.Number)))
			d.verdW = max(d.verdW, len(v.e.c.Verdict))
			d.foundW = max(d.foundW, ansi.StringWidth(foundTime(now(), v.e.found)))
			d.hasNew = d.hasNew || v.e.unseen
		case reviewItem:
			d.repoW = max(d.repoW, ansi.StringWidth(ref(v.r.Repo, v.r.Number)))
			d.byW = max(d.byW, ansi.StringWidth("by @"+v.r.Author))
			d.updW = max(d.updW, len(textfmt.Age(now(), v.r.Updated)))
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
		marker = th.accent.Bold(true).Render("▸ ")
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
			ageText = textfmt.Age(d.now(), p.Status.Since)
		}
		cells := []string{
			marker + sideStyle.Render(fit(side, sideWidth)),
			th.repo.Render(fit(ref(p.Repo, p.Number), repoW)),
			fit(textfmt.OneLine(p.Status.Reason), reasonW),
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
			cells = append(cells, title(fit(textfmt.OneLine(p.Title), titleW)))
		}
		fmt.Fprint(w, strings.TrimRight(strings.Join(cells, gap), " "))

	case issueItem:
		c := v.c
		// VERDICT repo#n age comments, then TITLE with what is left; the title is
		// hidden below minTitleCol, then the comment count goes, then the repo shrinks.
		repoW, cmtW := d.repoW, d.cmtW
		fixed := func() int {
			n := markerWidth + d.verdW + colGap + repoW + colGap + d.issAgeW
			if cmtW > 0 {
				n += colGap + cmtW
			}
			return n
		}
		left := width - fixed()
		titleW := 0
		if left >= colGap+minTitleCol {
			titleW = left - colGap
		} else if left < 0 {
			cmtW = 0
			repoW -= min(max(-(width-fixed()), 0), max(repoW-minRepoCol, 0))
		}
		cells := []string{
			marker + verdictStyle(c.Verdict, th).Render(fit(string(c.Verdict), d.verdW)),
			th.repo.Render(fit(ref(c.Repo, c.Number), repoW)),
			th.muted.Render(fitRight(textfmt.Age(d.now(), c.LastActivity), d.issAgeW)),
		}
		if cmtW > 0 {
			cells = append(cells, th.muted.Render(fitRight(commentsText(c.Comments), cmtW)))
		}
		if titleW > 0 {
			cells = append(cells, title(fit(textfmt.OneLine(c.Title), titleW)))
		}
		fmt.Fprint(w, strings.TrimRight(strings.Join(cells, gap), " "))

	case watchItem:
		e := v.e
		// NEW verdict repo#n found, then TITLE with what is left; the title is
		// hidden below minTitleCol, then the repo shrinks.
		repoW := d.repoW
		newW := 0
		if d.hasNew {
			newW = 3 + colGap // "new" and its gap
		}
		fixed := func() int {
			return markerWidth + newW + d.verdW + colGap + repoW + colGap + d.foundW
		}
		left := width - fixed()
		titleW := 0
		if left >= colGap+minTitleCol {
			titleW = left - colGap
		} else if left < 0 {
			repoW -= min(max(-left, 0), max(repoW-minRepoCol, 0))
		}
		lead := marker
		if d.hasNew {
			badge := strings.Repeat(" ", 3)
			if e.unseen {
				badge = th.nudge.Render("new")
			}
			lead += badge + gap
		}
		cells := []string{
			lead + verdictStyle(e.c.Verdict, th).Render(fit(string(e.c.Verdict), d.verdW)),
			th.repo.Render(fit(ref(e.c.Repo, e.c.Number), repoW)),
			th.muted.Render(fitRight(foundTime(d.now(), e.found), d.foundW)),
		}
		if titleW > 0 {
			cells = append(cells, title(fit(textfmt.OneLine(e.c.Title), titleW)))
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
			marker + th.repo.Render(fit(ref(r.Repo, r.Number), d.repoW)),
			title(fit(textfmt.OneLine(r.Title), max(titleW, 1))),
		}
		if byW > 0 {
			cells = append(cells, th.muted.Render(fit(by, byW)))
		}
		cells = append(cells, th.muted.Render("updated "+fitRight(textfmt.Age(d.now(), r.Updated), d.updW)))
		fmt.Fprint(w, strings.Join(cells, gap))
	}
}

// foundTime is when an issue was found free: a clock time today, a date before.
func foundTime(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	ny, nm, nd := now.Date()
	ty, tm, td := t.Date()
	switch {
	case ny == ty && nm == tm && nd == td:
		return t.Format("15:04")
	case ny == ty:
		return t.Format("Jan 2")
	}
	return t.Format("2006-01-02")
}

func commentsText(n int) string {
	if n == 1 {
		return "1 comment"
	}
	return fmt.Sprintf("%d comments", n)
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
