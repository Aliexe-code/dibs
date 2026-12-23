// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"image/color"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/list"
	"charm.land/lipgloss/v2"

	"github.com/Aliexe-code/dibs/internal/labels"
)

// theme is every style the UI uses, so the look lives in one place.
//
// lipgloss v2 styles always carry their colours; the terminal profile
// (NO_COLOR, TERM=dumb, 16 colours, ...) is applied when bubbletea writes the
// frame, so a theme never needs to know about it.
type theme struct {
	dark bool

	title    lipgloss.Style // "dibs · user"
	tabOn    lipgloss.Style // active tab pill
	tabOff   lipgloss.Style
	tabBadge lipgloss.Style // unseen Watch count
	muted    lipgloss.Style // secondary text: age, hints, dividers
	accent   lipgloss.Style // selection marker, spinner, active keys
	repo     lipgloss.Style // owner/repo#number and @user handles
	onYou    lipgloss.Style // PR waiting on you: prominent
	waiting  lipgloss.Style
	unknown  lipgloss.Style
	nudge    lipgloss.Style
	err      lipgloss.Style
	ok       lipgloss.Style
	selected lipgloss.Style // title of the selected row
	label    lipgloss.Style // "Reason:" in the detail view
	tag      lipgloss.Style // issue labels and query tags
	head     lipgloss.Style // column header row of a list
	fresh    lipgloss.Style // a recently opened issue: the "new" marker and its age

	// Issue labels in a list row, by what they say; the rest are muted.
	labelOpen lipgloss.Style // good first issue, help wanted
	labelBug  lipgloss.Style // bug, regression
	labelFeat lipgloss.Style // feature, enhancement
	labelDocs lipgloss.Style // documentation

	pill    lipgloss.Style // prompt mode badge ("SEARCH", "GO TO", "SAVE AS")
	box     lipgloss.Style // rounded-border card for prompts and loading
	warnBox lipgloss.Style // rounded-border card for notices

	progFrom color.Color // progress bar gradient start
	progTo   color.Color // progress bar gradient end
	rowOn    color.Color // background of the selected row
	caret    color.Color // textinput cursor colour
}

// newTheme builds the palette for a dark or a light terminal background.
func newTheme(dark bool) theme {
	ld := lipgloss.LightDark(dark)
	pick := func(light, dk string) color.Color {
		return ld(lipgloss.Color(light), lipgloss.Color(dk))
	}
	fg := func(light, dk string) lipgloss.Style {
		return lipgloss.NewStyle().Foreground(pick(light, dk))
	}
	accentCol := pick("#5A4FCF", "#B4A7FF")
	warnCol := pick("#9A6700", "#E3B341")
	pillFg := pick("#FFFFFF", "#14161F")

	return theme{
		dark:     dark,
		title:    fg("#5A4FCF", "#B4A7FF").Bold(true),
		tabOn:    lipgloss.NewStyle().Foreground(pillFg).Background(accentCol).Bold(true).Padding(0, 1),
		tabOff:   fg("#57606A", "#8B949E").Padding(0, 1),
		tabBadge: fg("#BC4C00", "#FFA657").Bold(true),
		muted:    fg("#57606A", "#8B949E"),
		accent:   lipgloss.NewStyle().Foreground(accentCol),
		repo:     fg("#0969DA", "#79C0FF"),
		onYou:    fg("#CF222E", "#FF6B81").Bold(true),
		waiting:  fg("#1A7F37", "#6FD08C"),
		unknown:  lipgloss.NewStyle().Foreground(warnCol),
		nudge:    fg("#BC4C00", "#FFA657").Bold(true),
		err:      fg("#CF222E", "#FF6B81"),
		ok:       fg("#1A7F37", "#6FD08C"),
		selected: fg("#111827", "#FFFFFF").Bold(true),
		label:    fg("#57606A", "#8B949E"),
		tag:      lipgloss.NewStyle().Foreground(pick("#0969DA", "#79C0FF")).Background(pick("#DDF4FF", "#1C2D42")).Padding(0, 1),
		head:     fg("#57606A", "#8B949E").Bold(true),
		fresh:    fg("#0E7C86", "#56D4DD"),

		labelOpen: fg("#1A7F37", "#6FD08C"),
		labelBug:  fg("#CF222E", "#FF6B81"),
		labelFeat: fg("#0969DA", "#79C0FF"),
		labelDocs: fg("#8250DF", "#D2A8FF"),

		pill:     lipgloss.NewStyle().Foreground(pillFg).Background(accentCol).Bold(true).Padding(0, 1),
		box:      lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(accentCol).Padding(0, 1),
		warnBox:  lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(warnCol).Padding(0, 1),
		progFrom: accentCol,
		progTo:   pick("#1A7F37", "#6FD08C"),
		rowOn:    pick("#E4E1FB", "#33365A"),
		caret:    accentCol,
	}
}

// labelStyle is the colour of an issue label of kind k in a list row. The
// label is always spelled out, so the colour only helps the eye.
func (t theme) labelStyle(k labels.Kind) lipgloss.Style {
	switch k {
	case labels.GoodFirst, labels.HelpWanted:
		return t.labelOpen
	case labels.Bug:
		return t.labelBug
	case labels.Feature:
		return t.labelFeat
	case labels.Docs:
		return t.labelDocs
	}
	return t.muted
}

// helpStyles colours the bubbles/help widget to match the theme.
func (t theme) helpStyles() help.Styles {
	s := help.DefaultStyles(t.dark)
	s.ShortKey = t.accent.Bold(true)
	s.FullKey = t.accent.Bold(true)
	s.ShortDesc = t.muted
	s.FullDesc = t.muted
	s.ShortSeparator = t.muted
	s.FullSeparator = t.muted
	s.Ellipsis = t.muted
	return s
}

// listStyles colours the bubbles/list widget (its filter prompt) to match the theme.
func (t theme) listStyles() list.Styles {
	s := list.DefaultStyles(t.dark)
	s.TitleBar = lipgloss.NewStyle()
	s.Filter.Focused.Prompt = t.accent.Bold(true)
	s.Filter.Blurred.Prompt = t.accent
	s.Filter.Cursor.Color = t.caret
	return s
}
