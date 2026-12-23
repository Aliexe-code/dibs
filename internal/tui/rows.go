// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"image/color"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/labels"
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
	return fmt.Sprintf("%s#%d %s %s", i.c.Repo, i.c.Number, i.c.Title, strings.Join(i.c.Labels, " "))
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
	newMark      = "new"
	busyComments = 10 // a thread this long is worth a second look
)

// Widths of the Find tab. LABELS gets labelsCol ("good first issue +12"), more
// if the first useful label of a row needs it, and spreads out to labels.MaxWidth
// while the title keeps wideTitleCol. COMMENTS and ACTIVE are hidden when the
// title has less than findTitleCol, LABELS only below minFindTitle.
const (
	labelsCol    = 20
	longLabelCol = 28
	wideTitleCol = 60
	findTitleCol = 28
	minFindTitle = 24
)

// rowDelegate draws one-line rows laid out to the width of the list, and the
// header row that names their columns. Both come from the same columns, so
// they always line up.
type rowDelegate struct {
	th      *theme
	now     func() time.Time
	repoW   int  // widest reference ("repo#n") in the list, capped at maxRepoCol
	oneRepo bool // every issue is in the same repo, so rows show only "#n"
	titleW  int  // widest title of a Find row, its claim note included
	reasonW int  // widest reason in the list
	byW     int  // widest "@author" in the list, capped at maxByCol
	ageW    int  // widest age of a PR
	issAgeW int  // widest last-activity age of a Find row
	openW   int  // widest opened age of a Find row
	anyNew  bool // some Find row was opened less than find.NewFor ago
	verdW   int  // widest verdict of a Watch row
	cmtW    int  // widest comment count of a Find row
	labelsW int  // widest label list of a Find row, capped at labels.MaxWidth; 0 when no row has labels
	labelW  int  // width that shows the first useful label of every Find row, capped at longLabelCol
	foundW  int  // widest "found" time of a Watch row
	hasNew  bool // some Watch row is new, so the "new" column is worth its space
	updW    int  // widest age of a review request
	pings   bool // some row is due a ping, so the ping column is worth its space
}

// newRowDelegate measures the items once so every row lines up.
func newRowDelegate(th *theme, now func() time.Time, items []list.Item) *rowDelegate {
	d := &rowDelegate{th: th, now: now, oneRepo: oneRepo(items)}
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
			d.repoW = max(d.repoW, ansi.StringWidth(d.issueRef(v.c)))
			w := ansi.StringWidth(textfmt.OneLine(v.c.Title))
			if note := claimNote(v.c, now()); note != "" {
				w += colGap + ansi.StringWidth(note)
			}
			d.titleW = max(d.titleW, w)
			d.issAgeW = max(d.issAgeW, len(textfmt.Age(now(), v.c.LastActivity)))
			d.openW = max(d.openW, len(openedAge(now(), v.c)))
			d.anyNew = d.anyNew || find.IsNew(v.c, now())
			d.cmtW = max(d.cmtW, len(fmt.Sprint(v.c.Comments)))
			if ls := labels.Order(v.c.Labels); len(ls) > 0 {
				d.labelsW = max(d.labelsW, ansi.StringWidth(labels.Text(ls, 0)))
				if labels.KindOf(ls[0]) != labels.Other {
					d.labelW = max(d.labelW, ansi.StringWidth(labels.Text(ls[:1], len(ls)-1)))
				}
			}
		case watchItem:
			d.repoW = max(d.repoW, ansi.StringWidth(d.issueRef(v.e.c)))
			d.verdW = max(d.verdW, len(v.e.c.Verdict))
			d.foundW = max(d.foundW, ansi.StringWidth(foundTime(now(), v.e.found)))
			d.hasNew = d.hasNew || v.e.unseen
		case reviewItem:
			d.repoW = max(d.repoW, ansi.StringWidth(ref(v.r.Repo, v.r.Number)))
			d.byW = max(d.byW, ansi.StringWidth("@"+v.r.Author))
			d.updW = max(d.updW, len(textfmt.Age(now(), v.r.Updated)))
		}
	}
	d.repoW = min(d.repoW, maxRepoCol)
	d.byW = min(d.byW, maxByCol)
	d.labelsW = min(d.labelsW, labels.MaxWidth)
	d.labelW = min(d.labelW, longLabelCol)
	return d
}

// oneRepo reports whether all items are issues of a single repository.
func oneRepo(items []list.Item) bool {
	first := ""
	for _, it := range items {
		var repo string
		switch v := it.(type) {
		case issueItem:
			repo = v.c.Repo
		case watchItem:
			repo = v.e.c.Repo
		}
		if repo == "" || (first != "" && repo != first) {
			return false
		}
		first = repo
	}
	return first != ""
}

// issueRef is the ISSUE cell. The repo is left out when every row would repeat
// it: the preview under the list names it.
func (d *rowDelegate) issueRef(c check.Report) string {
	if d.oneRepo {
		return fmt.Sprintf("#%d", c.Number)
	}
	return ref(c.Repo, c.Number)
}

func (d *rowDelegate) Height() int                         { return 1 }
func (d *rowDelegate) Spacing() int                        { return 0 }
func (d *rowDelegate) Update(tea.Msg, *list.Model) tea.Cmd { return nil }

// column is one column of a list: its header, its width and how it gives way
// when the terminal is narrow.
type column struct {
	head  string
	w     int  // width; 0 hides the column
	min   int  // shrinks down to this when the row is too wide; 0 means it never shrinks
	right bool // right-aligned
	drop  int  // >0: hidden to make room for the title, highest first
	title bool // takes the width that is left over
	keep  int  // the title width below which the column is hidden (0: minTitleCol)
	grow  int  // widens up to this while the title keeps wideTitleCol
	max   int  // the title gets no wider than this (0: no limit)
}

// newColumn sizes a column to fit both its widest cell and its header.
func newColumn(head string, w int) column {
	return column{head: head, w: max(w, len(head))}
}

// layout fits cols into width. The title gets what is left; below minTitleCol
// the droppable columns go first (highest drop first), then the title itself,
// and only then do shrinkable columns shrink, the rightmost first. Room the
// title can spare goes to the columns that grow.
func layout(cols []column, width int) []column {
	cols = append([]column(nil), cols...)
	ti := -1
	for i, c := range cols {
		if c.title {
			ti = i
		}
	}
	used := func() int {
		n := markerWidth
		for i, c := range cols {
			if i == ti || c.w == 0 {
				continue
			}
			if n > markerWidth {
				n += colGap
			}
			n += c.w
		}
		return n
	}
	titleRoom := func() int { return width - used() - colGap }
	for {
		best := -1
		for i, c := range cols {
			if c.w > 0 && c.drop > 0 && titleRoom() < max(c.keep, minTitleCol) && (best < 0 || c.drop > cols[best].drop) {
				best = i
			}
		}
		if best < 0 {
			break
		}
		cols[best].w = 0
	}
	for i, c := range cols {
		if c.w > 0 && c.grow > c.w {
			cols[i].w += min(c.grow-c.w, max(titleRoom()-wideTitleCol, 0))
		}
	}
	if ti >= 0 {
		cols[ti].w = 0
		if r := titleRoom(); r >= minTitleCol {
			cols[ti].w = r
			if c := cols[ti]; c.max > 0 {
				cols[ti].w = min(r, max(c.max, len(c.head)))
			}
		}
	}
	for i := len(cols) - 1; i >= 0; i-- {
		over := used() - width
		if over <= 0 {
			break
		}
		if c := cols[i]; c.min > 0 && c.w > c.min {
			cols[i].w -= min(over, c.w-c.min)
		}
	}
	return cols
}

// cell is the content of one column of a row; it renders itself to a width.
type cell func(w int, right bool) string

func text(s string, st lipgloss.Style) cell {
	return func(w int, right bool) string {
		if right {
			return st.Render(fitRight(s, w))
		}
		return st.Render(fit(s, w))
	}
}

// claimNote is the muted note after a Find title when someone said in a
// comment that they would work on the issue: "claim comment 2d", or "".
func claimNote(c check.Report, now time.Time) string {
	if t := c.LastClaimComment(); !t.IsZero() {
		return "claim comment " + textfmt.Age(now, t)
	}
	return ""
}

// minHintTitle is how much of a title a hint may leave visible; below it the
// hint is dropped so the title stays readable.
const minHintTitle = 24

// hinted is a title cell followed by a muted hint ("claim comment 3d ago")
// when there is room for both: the title keeps at least minHintTitle cells
// (or all of itself, when shorter), and the hint is dropped first.
func hinted(title, hint string, st, hintSt lipgloss.Style) cell {
	return func(w int, right bool) string {
		tw, hw := ansi.StringWidth(title), ansi.StringWidth(hint)+colGap
		if hint == "" || w-hw < min(tw, minHintTitle) {
			return text(title, st)(w, right)
		}
		t := min(tw, w-hw)
		return st.Render(fit(title, t)) + hintSt.Render(fit(strings.Repeat(" ", colGap)+hint, w-t))
	}
}

// join renders the visible columns of one line, after a two-cell lead.
func join(lead string, cols []column, cells []cell) string {
	parts := make([]string, 0, len(cols))
	for i, c := range cols {
		if c.w > 0 {
			parts = append(parts, cells[i](c.w, c.right))
		}
	}
	return strings.TrimRight(lead+strings.Join(parts, strings.Repeat(" ", colGap)), " ")
}

// columns is the layout of the rows of item at the given width.
func (d *rowDelegate) columns(item list.Item, width int) []column {
	var cols []column
	switch item.(type) {
	case prItem:
		reason := newColumn("REASON", min(d.reasonW, maxReasonCol))
		reason.min = minReasonCol
		repo := newColumn("PR", d.repoW)
		repo.min = minRepoCol
		since := newColumn("SINCE", d.ageW)
		since.right = true
		cols = []column{newColumn("STATUS", sideWidth), repo, reason, since}
		if d.pings {
			cols = append(cols, newColumn("PING", pingWidth))
		}
		cols = append(cols, column{head: "TITLE", title: true})
	case issueItem:
		repo := newColumn("ISSUE", d.repoW)
		repo.min = minRepoCol
		openW := d.openW
		if d.anyNew {
			openW += len(newMark) + 1
		}
		opened := newColumn("OPENED", openW)
		opened.right = true
		active := newColumn("ACTIVE", d.issAgeW)
		active.right, active.drop, active.keep = true, 2, findTitleCol
		cmts := newColumn("COMMENTS", d.cmtW)
		cmts.right, cmts.drop, cmts.keep = true, 3, findTitleCol
		cols = []column{repo, {head: "TITLE", title: true, max: d.titleW}}
		if d.labelsW > 0 {
			lab := newColumn("LABELS", min(d.labelsW, max(d.labelW, labelsCol)))
			lab.drop, lab.keep, lab.grow = 1, minFindTitle, d.labelsW
			cols = append(cols, lab)
		}
		cols = append(cols, opened, active, cmts)
	case watchItem:
		repo := newColumn("ISSUE", d.repoW)
		repo.min = minRepoCol
		found := newColumn("FOUND", d.foundW)
		found.right = true
		if d.hasNew {
			cols = append(cols, newColumn("NEW", len(newMark)))
		}
		cols = append(cols, newColumn("VERDICT", d.verdW), repo, found, column{head: "TITLE", title: true})
	case reviewItem:
		by := newColumn("AUTHOR", d.byW)
		by.drop = 1
		upd := newColumn("UPDATED", d.updW)
		upd.right = true
		cols = []column{newColumn("PR", d.repoW), {head: "TITLE", title: true}, by, upd}
	}
	return layout(cols, width)
}

// header is the row that names the columns of item's list at width.
func (d *rowDelegate) header(item list.Item, width int) string {
	cols := d.columns(item, width)
	cells := make([]cell, len(cols))
	for i, c := range cols {
		cells[i] = text(c.head, d.th.head)
	}
	return join(strings.Repeat(" ", markerWidth), cols, cells)
}

func (d *rowDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	th := d.th
	selected := index == m.Index()
	lead := "  "
	if selected {
		lead = th.accent.Bold(true).Render("▸ ")
	}
	titleStyle := lipgloss.NewStyle()
	if selected {
		titleStyle = th.selected
	}
	title := func(s string) cell { return text(textfmt.OneLine(s), titleStyle) }
	now := d.now()

	var cells []cell
	switch v := item.(type) {
	case prItem:
		p := v.pr
		side, sideStyle := sideLabel(p.Status.On, th)
		ageText := ""
		if !p.Status.Since.IsZero() {
			ageText = textfmt.Age(now, p.Status.Since)
		}
		cells = []cell{
			text(side, sideStyle),
			text(ref(p.Repo, p.Number), th.repo),
			text(textfmt.OneLine(p.Status.Reason), lipgloss.NewStyle()),
			text(ageText, th.muted),
		}
		if d.pings {
			ping := ""
			if p.Status.Nudge {
				ping = "ping?"
			}
			cells = append(cells, text(ping, th.nudge))
		}
		cells = append(cells, title(p.Title))

	case issueItem:
		c := v.c
		cells = []cell{
			text(d.issueRef(c), th.repo),
			hinted(textfmt.OneLine(c.Title), claimNote(c, now), titleStyle, th.muted),
		}
		if d.labelsW > 0 {
			cells = append(cells, labelsCell(c.Labels, th))
		}
		cells = append(cells,
			d.openedCell(c, now),
			text(textfmt.Age(now, c.LastActivity), th.muted),
			text(fmt.Sprint(c.Comments), commentStyle(c.Comments, th)),
		)

	case watchItem:
		e := v.e
		if d.hasNew {
			badge := ""
			if e.unseen {
				badge = newMark
			}
			cells = append(cells, text(badge, th.fresh.Bold(true)))
		}
		cells = append(cells,
			text(string(e.c.Verdict), verdictStyle(e.c.Verdict, th)),
			text(d.issueRef(e.c), th.repo),
			text(foundTime(now, e.found), th.muted),
			title(e.c.Title),
		)

	case reviewItem:
		r := v.r
		cells = []cell{
			text(ref(r.Repo, r.Number), th.repo),
			title(r.Title),
			text("@"+r.Author, th.muted),
			text(textfmt.Age(now, r.Updated), th.muted),
		}
	}
	line := join(lead, d.columns(item, m.Width()), cells)
	if selected {
		line = highlight(line, m.Width(), th.rowOn)
	}
	fmt.Fprint(w, line)
}

// highlight puts bg behind a whole rendered line, padded to width. The cells
// carry their own styles and each one ends with a reset, so the background is
// set again after every reset.
func highlight(line string, width int, bg color.Color) string {
	on := ansi.NewStyle().BackgroundColor(bg).String()
	line += strings.Repeat(" ", max(width-ansi.StringWidth(line), 0))
	return on + strings.ReplaceAll(line, ansi.ResetStyle, ansi.ResetStyle+on) + ansi.ResetStyle
}

// openedCell is the OPENED column of a Find row: "new" and a teal age for an
// issue opened less than find.NewFor ago, else the age, plain when it is
// recent and muted when it is old.
func (d *rowDelegate) openedCell(c check.Report, now time.Time) cell {
	age := openedAge(now, c)
	if !find.IsNew(c, now) {
		st := d.th.muted
		if !c.Created.IsZero() && now.Sub(c.Created) < 30*24*time.Hour {
			st = lipgloss.NewStyle()
		}
		return text(age, st)
	}
	return func(w int, _ bool) string {
		ageW := max(w-len(newMark)-1, 0)
		return d.th.fresh.Bold(true).Render(newMark) + " " + d.th.fresh.Render(fitRight(age, ageW))
	}
}

// openedAge is how long ago an issue was opened, or "-" when unknown.
func openedAge(now time.Time, c check.Report) string {
	if c.Created.IsZero() {
		return "-"
	}
	return textfmt.Age(now, c.Created)
}

// labelsCell is the LABELS column of a Find row: the whole labels that fit,
// the most useful first and each coloured by its kind, then "+2" for the rest.
func labelsCell(names []string, th *theme) cell {
	return func(w int, _ bool) string {
		shown, rest := labels.Fit(labels.Order(names), w, ansi.StringWidth)
		parts := make([]string, len(shown))
		for i, l := range shown {
			parts[i] = th.labelStyle(labels.KindOf(l)).Render(l)
		}
		s := strings.Join(parts, th.muted.Render(labels.Sep))
		switch {
		case len(names) == 0:
			s = th.muted.Render(labels.None)
		case len(shown) == 0:
			s = th.muted.Render(labels.More(rest))
		case rest > 0:
			s += th.muted.Render(" " + labels.More(rest))
		}
		return s + strings.Repeat(" ", max(w-ansi.StringWidth(s), 0))
	}
}

// commentStyle colours a comment count: an untouched issue is quiet, a long
// thread stands out because it is worth reading before you claim the issue.
func commentStyle(n int, th *theme) lipgloss.Style {
	switch {
	case n == 0:
		return th.muted
	case n >= busyComments:
		return th.unknown
	}
	return lipgloss.NewStyle()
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
