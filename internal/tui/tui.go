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
	"github.com/Aliexe-code/dibs/internal/config"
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
	Mine func(ctx context.Context) (mine.Report, error) // own PRs + review requests
	// Find runs q. It may call progress (from any goroutine, but never
	// concurrently with itself) to report how far the scan has got; the UI
	// never makes it wait.
	Find func(ctx context.Context, q find.Query, progress func(find.Progress)) (find.Result, error)
	// RetryFind re-checks only prev.Failed of a run of q and returns prev with
	// them merged in. Nil means the F key does nothing.
	RetryFind func(ctx context.Context, q find.Query, prev find.Result) (find.Result, error)
	// Check checks one issue. staleAfter is the current search's --stale-days;
	// 0 means the CLI default.
	Check  func(ctx context.Context, ref github.IssueRef, staleAfter time.Duration) (check.Report, error)
	Rules  func(ctx context.Context, repo string) (rules.Report, error)
	Health func(ctx context.Context, repo string) (health.Report, error)
	// ParseQuery parses a search line (what you would type after "dibs find").
	// Nil disables searching from the TUI: no prompt, and the Find tab never
	// has a search.
	ParseQuery func(line string) (find.Query, error)
	// Searches loads and saves saved and recent searches. Nil means nothing is
	// remembered and S is not available; the prompt still works.
	Searches SearchStore
	OpenURL  func(url string) error // opens the browser
	Now      func() time.Time
}

// SearchStore is where saved and recent searches live (config.Store in the CLI).
type SearchStore interface {
	Load() (config.Config, error)
	Save(config.Config) error
}

// Options configures what the UI shows.
type Options struct {
	User string // shown in the header; the report's user is used when empty
	// QueryLine is the search the Find tab starts with, as typed after "dibs
	// find". Empty means: the default saved search, else the most recent one,
	// else the Find tab opens the search prompt.
	QueryLine string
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

// findLoaded is the result of one load of Sources.Find (or of a retry of its
// failed issues), with the same seq rule.
type findLoaded struct {
	seq   int
	res   find.Result
	err   error
	retry bool // the load was an F retry: an error keeps the list and goes to the footer
}

// findProgressMsg is the latest progress of the Find load with this seq.
type findProgressMsg struct {
	seq int
	p   find.Progress
}

// screenLoaded is the result of a load started by a view on the stack (a
// recheck, or the rules or health of a repo). It is applied only if the view is
// still on the stack and seq is still its newest load.
type screenLoaded struct {
	id   int
	seq  int
	repo string // for caching rules and health
	val  any    // check.Report, rules.Report or health.Report
	err  error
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

// loadState is the state of one load.
type loadState struct {
	loading bool
	loaded  bool // a result has arrived at least once
	err     error
}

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

	tab           tab
	stack         []*screen // views pushed on top of the tab, top last
	targetHistory []string  // go-to targets, newest first, at most maxTargets

	seq  int // newest Mine load; older results are stale
	load loadState
	rep  mine.Report

	findSeq  int
	findLoad loadState
	findRes  find.Result
	findProg find.Progress        // latest progress of the Find load in flight
	findCh   <-chan find.Progress // where that load's progress arrives; closed when it ends

	query     find.Query // the current search; valid when queryLine != ""
	queryLine string     // the current search as typed; empty means no search yet
	startLine string     // a startup line that did not parse, offered back in the prompt
	startErr  string     // why startLine did not parse

	cfg       config.Config
	cfgErr    error // the config could not be read: it is never saved over
	saving    bool  // a save is in flight
	saveDirty bool  // the config changed while a save was in flight
	prompt    *prompt

	screenSeq   int // newest load of any stacked view
	nextID      int
	rulesCache  map[string]rules.Report
	healthCache map[string]health.Report

	mineList   list.Model
	findList   list.Model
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
	m := &model{
		ctx: ctx, cancel: cancel, src: src, opts: opts, keys: newKeyMap(), spin: spinner.New(), help: help.New(),
		rulesCache: map[string]rules.Report{}, healthCache: map[string]health.Report{},
	}
	m.mineList = newList(&m.th, src.Now)
	m.findList = newList(&m.th, src.Now)
	m.reviewList = newList(&m.th, src.Now)
	m.applyTheme(true)
	m.startup()
	return m
}

// startup reads the config and picks the first search: opts.QueryLine, else the
// default saved search, else the most recent one. It reads the config file
// here, in construction, because it is one small synchronous read that happens
// before the program starts; Update never does I/O.
func (m *model) startup() {
	if m.src.Searches != nil {
		cfg, err := m.src.Searches.Load()
		if err != nil {
			m.cfgErr = err
			m.setStatus(err.Error(), true)
		} else {
			m.cfg = cfg
		}
	}
	line := strings.TrimSpace(m.opts.QueryLine)
	if line == "" {
		line, _ = m.cfg.Startup()
	}
	if line == "" || m.src.ParseQuery == nil {
		return
	}
	q, err := m.src.ParseQuery(line)
	if err != nil {
		m.startLine, m.startErr = line, err.Error()
		return
	}
	m.query, m.queryLine = q, line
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
	if m.prompt != nil {
		m.prompt.restyle(m.th)
	}
	m.help.Styles = m.th.helpStyles()
	m.spin.Style = m.th.accent
	for _, l := range []*list.Model{&m.mineList, &m.findList, &m.reviewList} {
		l.Styles = m.th.listStyles()
	}
}

// Init loads My PRs and asks the terminal for its background colour.
func (m *model) Init() tea.Cmd {
	return tea.Batch(m.loadMine(), tea.RequestBackgroundColor)
}

// busy reports whether any load is in flight, i.e. whether the spinner must spin.
func (m *model) busy() bool {
	if m.load.loading || m.findLoad.loading {
		return true
	}
	for _, s := range m.stack {
		if s.load.loading {
			return true
		}
	}
	return false
}

// withSpinner starts the spinner's tick chain unless one is already running.
func (m *model) withSpinner(run tea.Cmd, wasBusy bool) tea.Cmd {
	if wasBusy {
		return run
	}
	return tea.Batch(run, m.spin.Tick)
}

// loadMine starts a load. The result carries the new sequence number.
func (m *model) loadMine() tea.Cmd {
	if m.src.Mine == nil {
		return nil
	}
	m.seq++
	seq, ctx, fetch, wasBusy := m.seq, m.ctx, m.src.Mine, m.busy()
	m.load.loading, m.load.err = true, nil
	return m.withSpinner(func() tea.Msg {
		rep, err := fetch(ctx)
		return mineLoaded{seq: seq, rep: rep, err: err}
	}, wasBusy)
}

// loadFind starts a load of the Find tab for the current search.
func (m *model) loadFind() tea.Cmd {
	if m.src.Find == nil || m.queryLine == "" {
		return nil
	}
	fetch, q := m.src.Find, m.query
	return m.startFind(func(ctx context.Context, progress func(find.Progress)) (find.Result, error) {
		return fetch(ctx, q, progress)
	}, false)
}

// retryFailed re-checks the failed issues of the Find tab, if there are any.
func (m *model) retryFailed() tea.Cmd {
	if m.src.RetryFind == nil || m.tab != tabFind || m.top() != nil || m.findLoad.loading || len(m.findRes.Failed) == 0 {
		return nil
	}
	retry, q, prev := m.src.RetryFind, m.query, m.findRes
	return m.startFind(func(ctx context.Context, _ func(find.Progress)) (find.Result, error) {
		return retry(ctx, q, prev)
	}, true)
}

// startFind runs fetch as the newest Find load. Progress goes through a
// one-slot channel that always holds the latest value, so a slow UI can never
// stall the scan: Update never blocks and neither does the progress callback.
func (m *model) startFind(fetch func(context.Context, func(find.Progress)) (find.Result, error), retry bool) tea.Cmd {
	m.findSeq++
	seq, ctx, wasBusy := m.findSeq, m.ctx, m.busy()
	m.findLoad.loading, m.findLoad.err = true, nil
	m.findProg = find.Progress{}
	ch := make(chan find.Progress, 1)
	m.findCh = ch
	run := func() tea.Msg {
		defer close(ch)
		res, err := fetch(ctx, latestWins(ch))
		return findLoaded{seq: seq, res: res, err: err, retry: retry}
	}
	return m.withSpinner(tea.Batch(run, waitProgress(seq, ch)), wasBusy)
}

// latestWins returns a progress callback that never blocks: when the channel
// is full the older value is dropped for the new one. It must only be called
// from one goroutine at a time, which find guarantees.
func latestWins(ch chan find.Progress) func(find.Progress) {
	return func(p find.Progress) {
		for {
			select {
			case ch <- p:
				return
			default:
			}
			select {
			case <-ch:
			default:
			}
		}
	}
}

// waitProgress waits for the next progress value of load seq. It returns nil
// once the channel is closed, which ends the chain.
func waitProgress(seq int, ch <-chan find.Progress) tea.Cmd {
	return func() tea.Msg {
		p, ok := <-ch
		if !ok {
			return nil
		}
		return findProgressMsg{seq: seq, p: p}
	}
}

func (m *model) onFindProgress(msg findProgressMsg) tea.Cmd {
	if msg.seq != m.findSeq || !m.findLoad.loading {
		return nil
	}
	m.findProg = msg.p
	return waitProgress(msg.seq, m.findCh)
}

// ensureFind shows the Find tab: the first time with a search it runs it, and
// with no search it opens the search prompt.
func (m *model) ensureFind() tea.Cmd {
	if m.src.Find == nil {
		return nil
	}
	if m.queryLine == "" {
		m.openSearchPrompt()
		return nil
	}
	if m.findLoad.loading || m.findLoad.loaded || m.findLoad.err != nil {
		return nil
	}
	return m.runSearch(m.queryLine, m.query)
}

// runSearch makes line (already parsed into q) the current search: it drops the
// old results, starts the load and remembers the line as a recent search.
func (m *model) runSearch(line string, q find.Query) tea.Cmd {
	m.query, m.queryLine = q, line
	m.startLine, m.startErr = "", ""
	m.findRes = find.Result{}
	m.findLoad = loadState{}
	m.findList.ResetFilter()
	clear := route(tabFind, setItems(&m.findList, &m.th, m.src.Now, nil))
	load := m.loadFind()
	m.cfg.AddRecent(line)
	return tea.Batch(clear, load, m.saveConfig())
}

// savedMsg is the result of one save of the config.
type savedMsg struct{ err error }

// saveConfig saves the config in the background. Only one save runs at a time,
// so writes cannot be reordered: a change made while one is in flight marks the
// config dirty and is saved, newest state first, when that save returns. Nothing
// is saved when there is no store or the file could not be read, so a hand-edited
// file with a typo is never overwritten.
func (m *model) saveConfig() tea.Cmd {
	if m.src.Searches == nil || m.cfgErr != nil {
		return nil
	}
	if m.saving {
		m.saveDirty = true
		return nil
	}
	m.saving = true
	store, snapshot := m.src.Searches, m.cfg
	return func() tea.Msg { return savedMsg{err: store.Save(snapshot)} }
}

func (m *model) onSaved(msg savedMsg) tea.Cmd {
	m.saving = false
	if msg.err != nil {
		m.setStatus("could not save searches: "+msg.err.Error(), true)
	}
	if m.saveDirty {
		m.saveDirty = false
		return m.saveConfig()
	}
	return nil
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
		if m.busy() {
			m.spin, cmd = m.spin.Update(msg)
		}
	case mineLoaded:
		cmd = m.onMineLoaded(msg)
	case findLoaded:
		cmd = m.onFindLoaded(msg)
	case findProgressMsg:
		cmd = m.onFindProgress(msg)
	case screenLoaded:
		m.onScreenLoaded(msg)
	case savedMsg:
		cmd = m.onSaved(msg)
	case tea.PasteMsg:
		if m.prompt != nil {
			m.prompt.input, cmd = m.prompt.input.Update(msg)
		}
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
	for _, s := range m.stack { // keep open PR views current
		if s.kind != screenPR {
			continue
		}
		for _, p := range msg.rep.Mine {
			if p.Repo == s.pr.Repo && p.Number == s.pr.Number {
				s.pr = p
			}
		}
	}
	return tea.Batch(
		route(tabMine, setItems(&m.mineList, &m.th, m.src.Now, prItems(msg.rep.Mine))),
		route(tabReview, setItems(&m.reviewList, &m.th, m.src.Now, reviewItems(msg.rep.ReviewRequested))),
	)
}

func (m *model) onFindLoaded(msg findLoaded) tea.Cmd {
	if msg.seq != m.findSeq {
		return nil
	}
	m.findLoad.loading = false
	if msg.err != nil {
		if msg.retry {
			m.setStatus("retry failed: "+msg.err.Error(), true)
			return nil
		}
		m.findLoad.err = msg.err
		return nil
	}
	m.findLoad.loaded, m.findLoad.err = true, nil
	m.findRes = msg.res
	return route(tabFind, setItems(&m.findList, &m.th, m.src.Now, issueItems(msg.res.Candidates)))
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
	if m.prompt != nil {
		return m.promptKey(msg)
	}
	l := m.activeList()
	if l != nil && len(m.stack) == 0 && l.SettingFilter() {
		var cmd tea.Cmd // typing a filter: every other key is text
		*l, cmd = l.Update(msg)
		return cmd
	}
	top := m.top()
	switch {
	case key.Matches(msg, k.back):
		switch {
		case top != nil:
			m.stack = m.stack[:len(m.stack)-1]
		case l != nil && l.FilterState() != list.Unfiltered:
			l.ResetFilter()
		case key.Matches(msg, k.quit):
			return m.quit()
		}
		return nil
	case key.Matches(msg, k.tab1):
		return m.goTo(tabMine)
	case key.Matches(msg, k.tab2):
		return m.goTo(tabFind)
	case key.Matches(msg, k.tab3):
		return m.goTo(tabReview)
	case key.Matches(msg, k.next):
		return m.goTo((m.tab + 1) % numTabs)
	case key.Matches(msg, k.prev):
		return m.goTo((m.tab + numTabs - 1) % numTabs)
	case key.Matches(msg, k.help):
		m.help.ShowAll = !m.help.ShowAll
	case key.Matches(msg, k.refresh):
		return m.refresh()
	case key.Matches(msg, k.retryFailed):
		return m.retryFailed()
	case key.Matches(msg, k.search) && top == nil && m.tab == tabFind:
		m.openSearchPrompt()
		return nil
	case key.Matches(msg, k.gotoTarget):
		m.openGotoPrompt()
		return nil
	case key.Matches(msg, k.save) && top == nil && m.tab == tabFind:
		m.openNamePrompt()
		return nil
	case key.Matches(msg, k.open):
		return m.openSelected()
	case key.Matches(msg, k.copy):
		return m.copySelected()
	case key.Matches(msg, k.recheck):
		if top != nil && top.kind == screenIssue {
			return m.loadScreen(top)
		}
	case key.Matches(msg, k.rules):
		return m.drill(screenRules)
	case key.Matches(msg, k.health):
		return m.drill(screenHealth)
	case key.Matches(msg, k.enter) && top == nil:
		return m.enter()
	case top != nil:
		var cmd tea.Cmd
		top.vp, cmd = top.vp.Update(msg) // scroll
		return cmd
	case l != nil && m.showingList():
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

// goTo shows a tab, loading Find the first time.
func (m *model) goTo(t tab) tea.Cmd {
	m.tab, m.stack = t, nil
	if t == tabFind {
		return m.ensureFind()
	}
	return nil
}

// refresh reloads what is on screen. The reload bypasses cache TTLs, so R
// really asks GitHub again; the loaders capture m.ctx when they are built.
func (m *model) refresh() tea.Cmd {
	parent := m.ctx
	m.ctx = github.WithRefresh(parent)
	defer func() { m.ctx = parent }()
	if top := m.top(); top != nil {
		switch top.kind {
		case screenPR:
			return m.loadMine()
		default:
			return m.loadScreen(top)
		}
	}
	switch {
	case m.tab == tabFind && m.src.Find != nil && m.queryLine != "":
		return m.loadFind()
	case m.tab == tabFind:
		m.setStatus("nothing to refresh here", false)
		return nil
	}
	return m.loadMine()
}

// enter opens the detail view of the selected row, or the URL of a review request.
func (m *model) enter() tea.Cmd {
	if !m.showingList() {
		return nil
	}
	switch it := m.activeList().SelectedItem().(type) {
	case prItem:
		m.push(&screen{kind: screenPR, pr: it.pr})
	case issueItem:
		m.push(&screen{kind: screenIssue, issue: it.c, load: loadState{loaded: true}})
	case reviewItem:
		return m.openSelected()
	}
	return nil
}

// activeList is the list of the current tab.
func (m *model) activeList() *list.Model { return m.listFor(m.tab) }

// listFor is the list of tab t.
func (m *model) listFor(t tab) *list.Model {
	switch t {
	case tabMine:
		return &m.mineList
	case tabFind:
		return &m.findList
	case tabReview:
		return &m.reviewList
	}
	return nil
}

// tabState says what a tab's body shows.
type tabState int

const (
	stateUnavailable tabState = iota // the source is nil
	stateNoQuery                     // the Find tab has no search yet
	stateLoading
	stateError
	stateEmpty
	stateList
)

func (m *model) stateOf(t tab) tabState {
	src, ld, l := m.src.Mine != nil, m.load, m.listFor(t)
	if t == tabFind {
		src, ld = m.src.Find != nil, m.findLoad
	}
	switch {
	case !src || (t == tabFind && m.src.ParseQuery == nil && m.queryLine == ""):
		return stateUnavailable
	case t == tabFind && m.queryLine == "":
		return stateNoQuery
	case ld.err != nil:
		return stateError
	case !ld.loaded:
		return stateLoading
	case len(l.Items()) == 0:
		return stateEmpty
	}
	return stateList
}

// showingList reports whether the current tab is showing its list rather than
// a loading, error or empty message.
func (m *model) showingList() bool { return m.stateOf(m.tab) == stateList }

// selectedURL is the URL of what the user is looking at.
func (m *model) selectedURL() (string, bool) {
	if top := m.top(); top != nil {
		return top.url(), true
	}
	if !m.showingList() {
		return "", false
	}
	switch it := m.activeList().SelectedItem().(type) {
	case prItem:
		return it.pr.URL, true
	case reviewItem:
		return it.r.URL, true
	case issueItem:
		return it.c.URL, true
	}
	return "", false
}

// selectedRepo is the repository of what the user is looking at.
func (m *model) selectedRepo() (string, bool) {
	if top := m.top(); top != nil {
		return top.repoName(), true
	}
	if !m.showingList() {
		return "", false
	}
	switch it := m.activeList().SelectedItem().(type) {
	case prItem:
		return it.pr.Repo, true
	case reviewItem:
		return it.r.Repo, true
	case issueItem:
		return it.c.Repo, true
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

// layout sizes the lists and the top view to what the header and footer leave over.
func (m *model) layout() {
	if !m.sized || m.tooSmall() {
		return
	}
	m.help.SetWidth(m.width)
	if m.prompt != nil {
		m.prompt.setWidth(m.width)
	}
	m.bodyH = max(m.height-headerHeight-strings.Count(m.footer(), "\n")-1, 1)
	for _, l := range []*list.Model{&m.mineList, &m.findList, &m.reviewList} {
		l.SetSize(m.width, m.bodyH)
	}
	if s := m.top(); s != nil {
		s.vp.SetWidth(m.width)
		s.vp.SetHeight(m.bodyH)
		s.vp.SetContent(m.content(s))
	}
}
