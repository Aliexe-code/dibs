// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/list"
	"charm.land/lipgloss/v2"
)

// theme is every style the UI uses, so the look lives in one place.
//
// lipgloss v2 styles always carry their colours; the terminal profile
// (NO_COLOR, TERM=dumb, 16 colours, ...) is applied when bubbletea writes the
// frame, so a theme never needs to know about it.
type theme struct {
	dark bool

	title    lipgloss.Style // "dibs · user"
	tabOn    lipgloss.Style // the active tab
	tabOff   lipgloss.Style
	muted    lipgloss.Style // secondary text: repo, age, hints
	accent   lipgloss.Style // selection marker, spinner
	onYou    lipgloss.Style // the PR is waiting on you: prominent
	waiting  lipgloss.Style
	unknown  lipgloss.Style
	nudge    lipgloss.Style
	err      lipgloss.Style
	ok       lipgloss.Style
	selected lipgloss.Style // the title of the selected row
	label    lipgloss.Style // "Reason:" in the detail view
}

// newTheme builds the palette for a dark or a light terminal background.
func newTheme(dark bool) theme {
	ld := lipgloss.LightDark(dark)
	fg := func(light, dk string) lipgloss.Style {
		return lipgloss.NewStyle().Foreground(ld(lipgloss.Color(light), lipgloss.Color(dk)))
	}
	return theme{
		dark:     dark,
		title:    fg("#5A4FCF", "#B4A7FF").Bold(true),
		tabOn:    fg("#1F1F1F", "#FFFFFF").Bold(true).Underline(true),
		tabOff:   fg("#6B6B6B", "#8A8A8A"),
		muted:    fg("#6B6B6B", "#8A8A8A"),
		accent:   fg("#5A4FCF", "#B4A7FF"),
		onYou:    fg("#B00020", "#FF6B81").Bold(true),
		waiting:  fg("#1B7F3B", "#6FD08C"),
		unknown:  fg("#8A6D00", "#E0C060"),
		nudge:    fg("#9A5B00", "#FFB454"),
		err:      fg("#B00020", "#FF6B81"),
		ok:       fg("#1B7F3B", "#6FD08C"),
		selected: lipgloss.NewStyle().Bold(true),
		label:    fg("#6B6B6B", "#8A8A8A"),
	}
}

// helpStyles colours the bubbles/help widget to match the theme.
func (t theme) helpStyles() help.Styles { return help.DefaultStyles(t.dark) }

// listStyles colours the bubbles/list widget (its filter prompt) to match the theme.
func (t theme) listStyles() list.Styles {
	s := list.DefaultStyles(t.dark)
	s.TitleBar = lipgloss.NewStyle()
	return s
}
