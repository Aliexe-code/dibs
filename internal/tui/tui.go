// SPDX-License-Identifier: Apache-2.0

// Package tui is the interactive terminal UI behind `dibs tui`, built on
// Bubble Tea v2.
//
// It is the only package (besides the CLI's tui.go) allowed to import the
// charm.land libraries; a test in cmd/dibs enforces that. Everything that touches
// the network or the OS arrives through [Sources], so the UI is tested by driving
// the model directly with fakes.
package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
)

// Sources is the only seam: everything that touches the network or the OS. The
// CLI wires the real adapters; tests pass fakes. Any nil func disables that
// feature in the UI.
type Sources struct {
	Mine    func(ctx context.Context) (mine.Report, error) // own PRs + review requests
	Find    func(ctx context.Context) (find.Result, error) // query fixed by the CLI flags
	Check   func(ctx context.Context, ref github.IssueRef) (check.Report, error)
	Rules   func(ctx context.Context, repo string) (rules.Report, error)
	Health  func(ctx context.Context, repo string) (health.Report, error)
	OpenURL func(url string) error // opens the browser
	Now     func() time.Time
}

// Options configures what the UI shows.
type Options struct {
	FindQuery string // human description of the Find query, shown in the Find tab
	User      string // shown in the header; the report's user is used when empty
}

// Minimum terminal size the layout needs.
const (
	minWidth  = 60
	minHeight = 15
)

type tab int

const (
	tabMine tab = iota
	tabFind
	tabReview
	numTabs
)

// mineLoaded is the result of one load of Sources.Mine. Seq says which load it
// answers; a result whose seq is not the newest is dropped.
type mineLoaded struct {
	seq int
	rep mine.Report
	err error
}

// routed carries a message produced by one tab's list (the result of its
// filter command) back to that same list, whichever tab is active by then.
type routed struct {
	tab tab
	msg tea.Msg
}

// openedMsg is the result of Sources.OpenURL.
type openedMsg struct {
	url string
	err error
}

// loadState is the state of the one Mine load that fills tabs 1 and 3.
type loadState struct {
	loading bool
	loaded  bool // a report has arrived at least once
	err     error
}

// detail is one entry of the navigation stack: a PR opened with enter.
type detail struct{ pr mine.PR }

// model is the root model. Update never blocks or performs I/O: every load and
// every OpenURL call is a tea.Cmd.
type model struct {
	ctx    context.Context // parent of every load; cancelled on quit
	cancel context.CancelFunc
	src    Sources
	opts   Options

	th   theme
	keys keyMap

	width, height int
	sized         bool // a WindowSizeMsg has arrived
	bodyH         int

	tab   tab
	stack []detail // detail views, top last

	seq  int // newest Mine load; older results are stale
	load loadState
	rep  mine.Report

	mineList   list.Model
	reviewList list.Model
	spin       spinner.Model
	help       help.Model

	status    string // transient message shown in the footer
	statusErr bool
}

// New builds the root model. The ctx passed to every load is derived from ctx
// and cancelled when the user quits.
func New(ctx context.Context, src Sources, opts Options) tea.Model {
	return newModel(ctx, src, opts)
}

func newModel(ctx context.Context, src Sources, opts Options) *model {
	ctx, cancel := context.WithCancel(ctx)
	if src.Now == nil {
		src.Now = time.Now
	}
	m := &model{ctx: ctx, cancel: cancel, src: src, opts: opts, keys: newKeyMap(), spin: spinner.New(), help: help.New()}
	m.mineList = newList(&m.th, src.Now)
	m.reviewList = newList(&m.th, src.Now)
	m.applyTheme(true)
	return m
}

func newList(th *theme, now func() time.Time) list.Model {
	l := list.New(nil, newRowDelegate(th, now, nil), 0, 0)
	l.SetShowTitle(false)
	l.SetShowStatusBar(false)
	l.SetShowPagination(false)
	l.SetShowHelp(false)
	l.SetFilteringEnabled(true)
	l.DisableQuitKeybindings()
	// A static cursor in the filter box: no blink timers to run or to wait for.
	st := l.FilterInput.Styles()
	st.Cursor.Blink = false
	l.FilterInput.SetStyles(st)
	return l
}

// Run starts the program on the alternate screen and returns when the user quits.
func Run(ctx context.Context, src Sources, opts Options) error {
	return runProgram(ctx, newModel(ctx, src, opts))
}

// runProgram runs m until it quits. The program gets the PARENT ctx: bubbletea
// reports a cancelled program ctx as a kill, and quitting cancels m.ctx (the
// loads' ctx). m.ctx is cancelled once the program has returned.
func runProgram(parent context.Context, m *model, opts ...tea.ProgramOption) error {
	defer m.cancel()
	_, err := tea.NewProgram(m, append([]tea.ProgramOption{tea.WithContext(parent)}, opts...)...).Run()
	if errors.Is(err, tea.ErrInterrupted) || (errors.Is(err, tea.ErrProgramKilled) && parent.Err() != nil) {
		return nil
	}
	return err
}

// applyTheme rebuilds the palette for a dark or light terminal background and
// pushes it into the widgets.
func (m *model) applyTheme(dark bool) {
	m.th = newTheme(dark)
	m.help.Styles = m.th.helpStyles()
	m.spin.Style = m.th.accent
	for _, l := range []*list.Model{&m.mineList, &m.reviewList} {
		l.Styles = m.th.listStyles()
	}
}

// Init loads My PRs and asks the terminal for its background colour.
func (m *model) Init() tea.Cmd {
	return tea.Batch(m.loadMine(), tea.RequestBackgroundColor)
}

// loadMine starts a load. The result carries the new sequence number.
func (m *model) loadMine() tea.Cmd {
	if m.src.Mine == nil {
		return nil
	}
	m.seq++
	seq, ctx, fetch := m.seq, m.ctx, m.src.Mine
	spinning := m.load.loading
	m.load.loading, m.load.err = true, nil
	run := func() tea.Msg {
		rep, err := fetch(ctx)
		return mineLoaded{seq: seq, rep: rep, err: err}
	}
	if spinning {
		return run
	}
	return tea.Batch(run, m.spin.Tick)
}

// Update handles one message.
func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height, m.sized = msg.Width, msg.Height, true
	case tea.BackgroundColorMsg:
		m.applyTheme(msg.IsDark())
	case spinner.TickMsg:
		if m.load.loading {
			m.spin, cmd = m.spin.Update(msg)
		}
	case mineLoaded:
		cmd = m.onMineLoaded(msg)
	case openedMsg:
		if msg.err != nil {
			m.setStatus(fmt.Sprintf("could not open %s: %v", msg.url, msg.err), true)
		} else {
			m.setStatus("opened "+msg.url, false)
		}
	case tea.KeyPressMsg:
		m.status = ""
		cmd = m.onKey(msg)
	case routed:
		if l := m.listFor(msg.tab); l != nil {
			*l, cmd = l.Update(msg.msg)
		}
	default:
		if l := m.activeList(); l != nil {
			*l, cmd = l.Update(msg)
		}
	}
	m.layout()
	return m, cmd
}

func (m *model) onMineLoaded(msg mineLoaded) tea.Cmd {
	if msg.seq != m.seq {
		return nil // a newer load is in flight or done
	}
	m.load.loading = false
	if msg.err != nil {
		m.load.err = msg.err
		return nil
	}
	m.load.loaded, m.load.err = true, nil
	m.rep = msg.rep
	for i, d := range m.stack { // keep open detail views current
		for _, p := range msg.rep.Mine {
			if p.Repo == d.pr.Repo && p.Number == d.pr.Number {
				m.stack[i].pr = p
			}
		}
	}
	return tea.Batch(
		route(tabMine, setItems(&m.mineList, &m.th, m.src.Now, prItems(msg.rep.Mine))),
		route(tabReview, setItems(&m.reviewList, &m.th, m.src.Now, reviewItems(msg.rep.ReviewRequested))),
	)
}

// route makes the result of cmd return to the list of tab t.
func route(t tab, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg { return routed{tab: t, msg: cmd()} }
}

// setItems swaps a list's rows, re-measuring its columns and keeping the cursor in range.
func setItems(l *list.Model, th *theme, now func() time.Time, items []list.Item) tea.Cmd {
	l.SetDelegate(newRowDelegate(th, now, items))
	cmd := l.SetItems(items)
	l.Select(min(l.GlobalIndex(), max(len(items)-1, 0)))
	return cmd
}

func (m *model) onKey(msg tea.KeyPressMsg) tea.Cmd {
	k := m.keys
	if key.Matches(msg, k.forceQuit) {
		return m.quit()
	}
	if m.tooSmall() {
		if key.Matches(msg, k.quit) {
			return m.quit()
		}
		return nil
	}
	l := m.activeList()
	if l != nil && l.SettingFilter() {
		var cmd tea.Cmd // typing a filter: every other key is text
		*l, cmd = l.Update(msg)
		return cmd
	}
	switch {
	case key.Matches(msg, k.back):
		switch {
		case len(m.stack) > 0:
			m.stack = m.stack[:len(m.stack)-1]
		case l != nil && l.FilterState() != list.Unfiltered:
			l.ResetFilter()
		case key.Matches(msg, k.quit):
			return m.quit()
		}
		return nil
	case key.Matches(msg, k.tab1):
		m.goTo(tabMine)
	case key.Matches(msg, k.tab2):
		m.goTo(tabFind)
	case key.Matches(msg, k.tab3):
		m.goTo(tabReview)
	case key.Matches(msg, k.next):
		m.goTo((m.tab + 1) % numTabs)
	case key.Matches(msg, k.prev):
		m.goTo((m.tab + numTabs - 1) % numTabs)
	case key.Matches(msg, k.help):
		m.help.ShowAll = !m.help.ShowAll
	case key.Matches(msg, k.refresh):
		if m.tab == tabFind {
			m.setStatus("nothing to refresh here", false)
			return nil
		}
		return m.loadMine()
	case key.Matches(msg, k.open):
		return m.openSelected()
	case key.Matches(msg, k.copy):
		return m.copySelected()
	case key.Matches(msg, k.enter) && len(m.stack) == 0:
		return m.enter()
	case len(m.stack) == 0 && l != nil && m.showingList():
		var cmd tea.Cmd
		*l, cmd = l.Update(msg)
		return cmd
	}
	return nil
}

func (m *model) quit() tea.Cmd {
	m.cancel()
	return tea.Quit
}

func (m *model) goTo(t tab) {
	m.tab, m.stack = t, nil
}

// enter opens the detail view of a PR, or the URL of a review request.
func (m *model) enter() tea.Cmd {
	if !m.showingList() {
		return nil
	}
	switch it := m.activeList().SelectedItem().(type) {
	case prItem:
		m.stack = append(m.stack, detail{pr: it.pr})
	case reviewItem:
		return m.openSelected()
	}
	return nil
}

// activeList is the list of the current tab, or nil on the Find tab.
func (m *model) activeList() *list.Model { return m.listFor(m.tab) }

// listFor is the list of tab t, or nil for the Find tab.
func (m *model) listFor(t tab) *list.Model {
	switch t {
	case tabMine:
		return &m.mineList
	case tabReview:
		return &m.reviewList
	}
	return nil
}

// showingList reports whether the current tab is showing its list rather than
// a loading, error or empty message.
func (m *model) showingList() bool {
	l := m.activeList()
	return l != nil && m.src.Mine != nil && m.load.err == nil && m.load.loaded && len(l.Items()) > 0
}

// selectedURL is the URL of what the user is looking at.
func (m *model) selectedURL() (string, bool) {
	if n := len(m.stack); n > 0 {
		return m.stack[n-1].pr.URL, true
	}
	if !m.showingList() {
		return "", false
	}
	switch it := m.activeList().SelectedItem().(type) {
	case prItem:
		return it.pr.URL, true
	case reviewItem:
		return it.r.URL, true
	}
	return "", false
}

func (m *model) openSelected() tea.Cmd {
	url, ok := m.selectedURL()
	switch {
	case !ok:
		m.setStatus("nothing selected", true)
		return nil
	case m.src.OpenURL == nil:
		m.setStatus("opening links is not available", true)
		return nil
	}
	open := m.src.OpenURL
	return func() tea.Msg { return openedMsg{url: url, err: open(url)} }
}

func (m *model) copySelected() tea.Cmd {
	url, ok := m.selectedURL()
	if !ok {
		m.setStatus("nothing selected", true)
		return nil
	}
	m.setStatus("copied "+url, false)
	return tea.SetClipboard(url)
}

func (m *model) setStatus(s string, isErr bool) {
	m.status, m.statusErr = s, isErr
}

func (m *model) tooSmall() bool {
	return m.sized && (m.width < minWidth || m.height < minHeight)
}

// layout sizes the lists to what the header and footer leave over.
func (m *model) layout() {
	if !m.sized || m.tooSmall() {
		return
	}
	m.help.SetWidth(m.width)
	m.bodyH = max(m.height-headerHeight-strings.Count(m.footer(), "\n")-1, 1)
	m.mineList.SetSize(m.width, m.bodyH)
	m.reviewList.SetSize(m.width, m.bodyH)
}
