// SPDX-License-Identifier: Apache-2.0

package tui

import "charm.land/bubbles/v2/key"

// keyMap holds every binding the root model handles itself. The list widget
// owns movement and "/" filtering; they appear here only to show help for them.
type keyMap struct {
	tab1, tab2, tab3 key.Binding
	tabs             key.Binding // 1/2/3, help only
	next, prev       key.Binding
	open, copy       key.Binding
	refresh          key.Binding
	enter            key.Binding
	back             key.Binding
	help             key.Binding
	quit             key.Binding
	forceQuit        key.Binding

	move   key.Binding // help only
	filter key.Binding // help only
}

func newKeyMap() keyMap {
	return keyMap{
		tab1:      key.NewBinding(key.WithKeys("1")),
		tab2:      key.NewBinding(key.WithKeys("2")),
		tab3:      key.NewBinding(key.WithKeys("3")),
		tabs:      key.NewBinding(key.WithHelp("1-3", "switch tab")),
		next:      key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next tab")),
		prev:      key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous tab")),
		open:      key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open")),
		copy:      key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy")),
		refresh:   key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh")),
		enter:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "details")),
		back:      key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc", "back")),
		help:      key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		quit:      key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit")),
		forceQuit: key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		move:      key.NewBinding(key.WithHelp("↑/↓", "move")),
		filter:    key.NewBinding(key.WithHelp("/", "filter")),
	}
}

// helpSet adapts two slices to the help.KeyMap interface.
type helpSet struct {
	short []key.Binding
	full  [][]key.Binding
}

func (h helpSet) ShortHelp() []key.Binding  { return h.short }
func (h helpSet) FullHelp() [][]key.Binding { return h.full }

// helpFor returns the bindings to show for the screen the user is on.
func (k keyMap) helpFor(inDetail, enterOpens, listed bool) helpSet {
	if inDetail {
		return helpSet{
			short: []key.Binding{k.back, k.open, k.copy, k.refresh, k.help, k.quit},
			full: [][]key.Binding{
				{k.back, k.quit},
				{k.open, k.copy},
				{k.refresh, k.help},
				{k.tabs, k.next, k.prev},
			},
		}
	}
	if !listed {
		return helpSet{
			short: []key.Binding{k.tabs, k.refresh, k.help, k.quit},
			full:  [][]key.Binding{{k.tabs, k.next, k.prev}, {k.refresh, k.help, k.quit}},
		}
	}
	enter := k.enter
	if enterOpens {
		enter.SetHelp("enter", "open")
	}
	return helpSet{
		short: []key.Binding{enter, k.open, k.copy, k.filter, k.refresh, k.help, k.quit},
		full: [][]key.Binding{
			{k.move, enter, k.back},
			{k.tabs, k.next, k.prev},
			{k.open, k.copy, k.filter},
			{k.refresh, k.help, k.quit},
		},
	}
}
