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
	retryFailed      key.Binding // F: re-check the Find issues that failed
	recheck          key.Binding // c: re-run check on an issue
	rules, health    key.Binding // r, h: repo drill-down
	enter            key.Binding
	back             key.Binding
	help             key.Binding
	quit             key.Binding
	forceQuit        key.Binding

	move   key.Binding // help only
	scroll key.Binding // help only
	filter key.Binding // help only
}

func newKeyMap() keyMap {
	return keyMap{
		tab1:        key.NewBinding(key.WithKeys("1")),
		tab2:        key.NewBinding(key.WithKeys("2")),
		tab3:        key.NewBinding(key.WithKeys("3")),
		tabs:        key.NewBinding(key.WithKeys("1", "2", "3"), key.WithHelp("1-3", "switch tab")),
		next:        key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next tab")),
		prev:        key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous tab")),
		open:        key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open")),
		copy:        key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy")),
		refresh:     key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh")),
		retryFailed: key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "retry failed")),
		enter:       key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "details")),
		back:        key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc", "back")),
		help:        key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		quit:        key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit")),
		forceQuit:   key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		recheck:     key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "recheck")),
		rules:       key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "rules")),
		health:      key.NewBinding(key.WithKeys("h"), key.WithHelp("h", "health")),
		scroll:      key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "scroll")),
		move:        key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "move")),
		filter:      key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
	}
}

// helpSet adapts two slices to the help.KeyMap interface.
type helpSet struct {
	short []key.Binding
	full  [][]key.Binding
}

func (h helpSet) ShortHelp() []key.Binding  { return h.short }
func (h helpSet) FullHelp() [][]key.Binding { return h.full }

// helpCtx is the screen the user is on; it decides which keys the help lists.
type helpCtx int

const (
	helpMine       helpCtx = iota // a list whose enter opens details
	helpReview                    // a list whose enter opens the link
	helpFindFailed                // the Find list while some issues failed to load
	helpIdle                      // a tab with no list (loading, error, nothing to search)
	helpPR                        // PR detail
	helpIssue                     // issue detail
	helpRules                     // rules view
	helpHealth                    // health view
)

// helpFor returns only the bindings that do something on the given screen.
func (k keyMap) helpFor(c helpCtx) helpSet {
	switch c {
	case helpIdle:
		return helpSet{
			short: []key.Binding{k.tabs, k.refresh, k.help, k.quit},
			full:  [][]key.Binding{{k.tabs, k.next, k.prev}, {k.refresh, k.help, k.quit}},
		}
	case helpPR:
		return helpSet{
			short: []key.Binding{k.back, k.open, k.copy, k.rules, k.health, k.refresh, k.help, k.quit},
			full: [][]key.Binding{
				{k.back, k.quit},
				{k.open, k.copy, k.refresh},
				{k.rules, k.health},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpIssue:
		return helpSet{
			short: []key.Binding{k.back, k.recheck, k.open, k.copy, k.rules, k.health, k.scroll, k.help, k.quit},
			full: [][]key.Binding{
				{k.back, k.quit, k.scroll},
				{k.recheck, k.refresh},
				{k.open, k.copy},
				{k.rules, k.health},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpRules:
		return helpSet{
			short: []key.Binding{k.back, k.scroll, k.refresh, k.health, k.open, k.copy, k.help, k.quit},
			full: [][]key.Binding{
				{k.back, k.quit, k.scroll},
				{k.refresh, k.health},
				{k.open, k.copy},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpHealth:
		return helpSet{
			short: []key.Binding{k.back, k.scroll, k.refresh, k.rules, k.open, k.copy, k.help, k.quit},
			full: [][]key.Binding{
				{k.back, k.quit, k.scroll},
				{k.refresh, k.rules},
				{k.open, k.copy},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	}
	enter := k.enter
	if c == helpReview {
		enter.SetHelp("enter", "open")
	}
	h := helpSet{
		short: []key.Binding{enter, k.open, k.copy, k.rules, k.health, k.filter, k.refresh, k.help, k.quit},
		full: [][]key.Binding{
			{k.move, enter, k.back},
			{k.tabs, k.next, k.prev},
			{k.open, k.copy, k.filter},
			{k.rules, k.health},
			{k.refresh, k.help, k.quit},
		},
	}
	if c == helpFindFailed {
		h.short = []key.Binding{enter, k.open, k.copy, k.rules, k.health, k.filter, k.refresh, k.retryFailed, k.help, k.quit}
		h.full[4] = []key.Binding{k.refresh, k.retryFailed, k.help, k.quit}
	}
	return h
}
