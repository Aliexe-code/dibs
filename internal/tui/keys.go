// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"

	"charm.land/bubbles/v2/key"
)

// keyMap holds every binding the root model handles itself. The list widget
// owns movement and "/" filtering; they appear here only to show help for them.
type keyMap struct {
	tab1, tab2, tab3, tab4 key.Binding
	tabs                   key.Binding // 1/2/3/4, help only
	next, prev             key.Binding
	open, copy             key.Binding
	refresh                key.Binding
	retryFailed            key.Binding // F: re-check the Find issues that failed
	more                   key.Binding // n: check the next issues of the Find search
	recheck                key.Binding // c: re-run check on an issue
	rules, health          key.Binding // r, h: repo drill-down
	watchAll               key.Binding // a: show all current issues on the Watch tab
	gotoTarget             key.Binding // g: jump to an issue or repo
	dismiss                key.Binding // x: dismiss first-run no-token banner
	enter                  key.Binding
	back                   key.Binding
	help                   key.Binding
	quit                   key.Binding
	forceQuit              key.Binding
	search                 key.Binding // s: type a new search
	save                   key.Binding // S: save the current search under a name

	// The search prompt.
	promptRun, promptSave, promptCancel     key.Binding
	promptPick, promptRecall, promptDefault key.Binding
	promptDelete, promptExample             key.Binding

	move   key.Binding // help only
	scroll key.Binding // help only
	filter key.Binding // help only
}

func newKeyMap() keyMap {
	return keyMap{
		tab1:        key.NewBinding(key.WithKeys("1")),
		tab2:        key.NewBinding(key.WithKeys("2")),
		tab3:        key.NewBinding(key.WithKeys("3")),
		tab4:        key.NewBinding(key.WithKeys("4")),
		tabs:        key.NewBinding(key.WithKeys("1", "2", "3", "4"), key.WithHelp("1-4", "switch tab")),
		next:        key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "next tab")),
		prev:        key.NewBinding(key.WithKeys("shift+tab"), key.WithHelp("shift+tab", "previous tab")),
		open:        key.NewBinding(key.WithKeys("o"), key.WithHelp("o", "open")),
		copy:        key.NewBinding(key.WithKeys("y"), key.WithHelp("y", "copy")),
		refresh:     key.NewBinding(key.WithKeys("R"), key.WithHelp("R", "refresh")),
		more:        key.NewBinding(key.WithKeys("n"), key.WithHelp("n", "load more")),
		retryFailed: key.NewBinding(key.WithKeys("F"), key.WithHelp("F", "retry failed")),
		enter:       key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "details")),
		back:        key.NewBinding(key.WithKeys("esc", "q"), key.WithHelp("esc", "back")),
		help:        key.NewBinding(key.WithKeys("?"), key.WithHelp("?", "help")),
		quit:        key.NewBinding(key.WithKeys("q"), key.WithHelp("q", "quit")),
		forceQuit:   key.NewBinding(key.WithKeys("ctrl+c"), key.WithHelp("ctrl+c", "quit")),
		search:      key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "search")),
		save:        key.NewBinding(key.WithKeys("S"), key.WithHelp("S", "save search")),

		promptRun:     key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "run")),
		promptSave:    key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "save")),
		promptCancel:  key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel")),
		promptPick:    key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "pick")),
		promptRecall:  key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "recall")),
		promptDefault: key.NewBinding(key.WithKeys("ctrl+d"), key.WithHelp("ctrl+d", "default")),
		promptDelete:  key.NewBinding(key.WithKeys("ctrl+x"), key.WithHelp("ctrl+x", "delete")),
		promptExample: key.NewBinding(key.WithKeys("tab"), key.WithHelp("tab", "example")),
		recheck:       key.NewBinding(key.WithKeys("c"), key.WithHelp("c", "recheck")),
		rules:         key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "rules")),
		health:        key.NewBinding(key.WithKeys("h"), key.WithHelp("h", "health")),
		watchAll:      key.NewBinding(key.WithKeys("a"), key.WithHelp("a", "show all current")),
		gotoTarget:    key.NewBinding(key.WithKeys("g"), key.WithHelp("g", "go to")),
		dismiss:       key.NewBinding(key.WithKeys("x"), key.WithHelp("x", "dismiss")),
		scroll:        key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "scroll")),
		move:          key.NewBinding(key.WithKeys("up", "down"), key.WithHelp("↑/↓", "move")),
		filter:        key.NewBinding(key.WithKeys("/"), key.WithHelp("/", "filter")),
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
	helpMine         helpCtx = iota // a list whose enter opens details
	helpReview                      // a list whose enter opens the link
	helpFind                        // the Find list
	helpFindFailed                  // the Find list while some issues failed to load
	helpWatch                       // the Watch list
	helpWatchEmpty                  // the Watch tab, loaded, with nothing to show
	helpIdle                        // a tab with no list (loading, error, nothing to search)
	helpPR                          // PR detail
	helpIssue                       // issue detail
	helpRules                       // rules view
	helpHealth                      // health view
	helpFindIdle                    // the Find tab with no search yet
	helpPromptSearch                // the search prompt
	helpPromptName                  // the name prompt
	helpPromptGoto                  // go-to prompt
	helpFilter                      // typing a filter: every other key is text
)

// helpFor returns only the bindings that do something on the given screen.
func (k keyMap) helpFor(c helpCtx) helpSet {
	back := k.back // in a view, q goes back too instead of quitting
	back.SetHelp("esc/q", "back")
	switch c {
	case helpFilter:
		apply, clear := k.promptRun, k.promptCancel
		apply.SetHelp("enter", "apply filter")
		clear.SetHelp("esc", "clear")
		return helpSet{short: []key.Binding{apply, clear}, full: [][]key.Binding{{apply, clear}}}
	case helpIdle:
		return helpSet{
			short: []key.Binding{k.gotoTarget, k.tabs, k.refresh, k.help, k.quit},
			full:  [][]key.Binding{{k.tabs, k.next, k.prev}, {k.gotoTarget, k.refresh}, {k.help, k.quit}},
		}
	case helpFindIdle:
		return helpSet{
			short: []key.Binding{k.search, k.gotoTarget, k.dismiss, k.tabs, k.help, k.quit},
			full:  [][]key.Binding{{k.search, k.gotoTarget, k.dismiss}, {k.tabs, k.next, k.prev}, {k.help, k.quit}},
		}
	case helpPromptSearch:
		return helpSet{
			short: []key.Binding{k.promptRun, k.promptCancel, k.promptExample, k.promptPick, k.promptDefault, k.promptDelete},
			full:  [][]key.Binding{{k.promptRun, k.promptCancel, k.promptExample}, {k.promptPick, k.promptDefault, k.promptDelete}},
		}
	case helpPromptName:
		return helpSet{
			short: []key.Binding{k.promptSave, k.promptCancel},
			full:  [][]key.Binding{{k.promptSave, k.promptCancel}},
		}
	case helpPromptGoto:
		run := k.promptRun
		run.SetHelp("enter", "go")
		return helpSet{short: []key.Binding{run, k.promptCancel, k.promptRecall}, full: [][]key.Binding{{run, k.promptCancel, k.promptRecall}}}
	case helpPR:
		return helpSet{
			short: []key.Binding{back, k.open, k.copy, k.gotoTarget, k.rules, k.health, k.refresh, k.help},
			full: [][]key.Binding{
				{back, k.forceQuit},
				{k.open, k.copy, k.refresh},
				{k.rules, k.health, k.gotoTarget},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpIssue:
		return helpSet{
			short: []key.Binding{back, k.scroll, k.recheck, k.open, k.copy, k.gotoTarget, k.rules, k.health, k.help},
			full: [][]key.Binding{
				{back, k.forceQuit, k.scroll},
				{k.recheck, k.refresh},
				{k.open, k.copy},
				{k.rules, k.health, k.gotoTarget},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpRules:
		return helpSet{
			short: []key.Binding{back, k.scroll, k.open, k.copy, k.gotoTarget, k.health, k.refresh, k.help},
			full: [][]key.Binding{
				{back, k.forceQuit, k.scroll},
				{k.refresh, k.health, k.gotoTarget},
				{k.open, k.copy},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpHealth:
		return helpSet{
			short: []key.Binding{back, k.scroll, k.open, k.copy, k.gotoTarget, k.rules, k.refresh, k.help},
			full: [][]key.Binding{
				{back, k.forceQuit, k.scroll},
				{k.refresh, k.rules, k.gotoTarget},
				{k.open, k.copy},
				{k.tabs, k.next, k.prev, k.help},
			},
		}
	case helpWatch:
		return helpSet{
			short: []key.Binding{k.enter, k.open, k.copy, k.gotoTarget, k.watchAll, k.rules, k.health, k.filter, k.refresh, k.help, k.quit},
			full: [][]key.Binding{
				{k.move, k.enter, k.back},
				{k.tabs, k.next, k.prev},
				{k.open, k.copy, k.filter},
				{k.rules, k.health, k.gotoTarget, k.watchAll},
				{k.refresh, k.help, k.quit},
			},
		}
	case helpWatchEmpty:
		return helpSet{
			short: []key.Binding{k.watchAll, k.refresh, k.help, k.quit},
			full:  [][]key.Binding{{k.watchAll, k.tabs, k.next, k.prev}, {k.refresh, k.help, k.quit}},
		}
	}
	enter := k.enter
	if c == helpReview {
		enter.SetHelp("enter", "open")
	}
	h := helpSet{
		short: []key.Binding{enter, k.open, k.copy, k.gotoTarget, k.rules, k.health, k.refresh, k.help, k.quit},
		full: [][]key.Binding{
			{k.move, enter, k.back},
			{k.tabs, k.next, k.prev},
			{k.open, k.copy, k.filter},
			{k.rules, k.health, k.gotoTarget},
			{k.refresh, k.help, k.quit},
		},
	}
	if c == helpFind || c == helpFindFailed {
		// The Find list also carries s and S (see model.helpSet), so the keys that
		// matter most come first and a narrow window cuts the tail.
		h.short = []key.Binding{enter, k.open, k.gotoTarget, k.rules, k.filter, k.refresh, k.help, k.quit, k.copy}
		h.full[2] = []key.Binding{k.open, k.copy, k.filter}
	}
	if c == helpFindFailed {
		h.short = []key.Binding{k.retryFailed, enter, k.open, k.gotoTarget, k.rules, k.filter, k.refresh, k.help, k.quit, k.copy}
		h.full[4] = []key.Binding{k.refresh, k.retryFailed, k.help, k.quit}
	}
	return h
}

// with returns h with extra listed first in the short help and as a column of
// their own, before the last one, in the full help.
func (h helpSet) with(extra ...key.Binding) helpSet {
	if len(extra) == 0 {
		return h
	}
	h.short = slices.Insert(slices.Clone(h.short), 0, extra...)
	full := slices.Clone(h.full)
	h.full = slices.Insert(full, max(len(full)-1, 0), extra)
	return h
}

// without returns h minus the bindings with the given help keys.
func (h helpSet) without(keys ...string) helpSet {
	drop := func(b key.Binding) bool { return slices.Contains(keys, b.Help().Key) }
	h.short = slices.DeleteFunc(slices.Clone(h.short), drop)
	full := make([][]key.Binding, 0, len(h.full))
	for _, col := range h.full {
		full = append(full, slices.DeleteFunc(slices.Clone(col), drop))
	}
	h.full = full
	return h
}
