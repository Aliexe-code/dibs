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
	"slices"
	"sort"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/config"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
	"github.com/Aliexe-code/dibs/internal/watch"
)

// Sources is the only seam: everything that touches the network or the OS. The
// CLI wires the real adapters; tests pass fakes. Any nil func disables that
// feature in the UI.
type Sources struct {
	Mine func(ctx context.Context) (mine.Report, error) // own PRs + review requests
	// MineProgress may emit snapshots from the search result through row
	// enrichment. A nil callback is never passed; the final returned report is
	// also delivered as the last snapshot.
	MineProgress func(ctx context.Context, emit func(mine.Report)) (mine.Report, error)
	// MinePR reads one PR's full history and classifies it again. The PR
	// detail view calls it when it opens and on R, because the tab's rows
	// may come from a fast summary. Nil means the view shows the row as is.
	MinePR func(ctx context.Context, pr mine.PR) (mine.PR, error)
	// Find runs q. It may call progress (from any goroutine, but never
	// concurrently with itself) to report how far the scan has got; the UI
	// never makes it wait.
	Find func(ctx context.Context, q find.Query, progress func(find.Progress)) (find.Result, error)
	// RetryFind re-checks only prev.Failed of a run of q and returns prev with
	// them merged in, reporting progress like Find. Nil means the F key does
	// nothing.
	RetryFind func(ctx context.Context, q find.Query, prev find.Result, progress func(find.Progress)) (find.Result, error)
	// MoreFind checks the next issues of a run of q and returns prev with them
	// merged in, reporting progress like Find. Nil means the n key does nothing.
	MoreFind func(ctx context.Context, q find.Query, prev find.Result, progress func(find.Progress)) (find.Result, error)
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
	// Watch runs one poll of the watch for q and returns what it found. It is
	// called at most one at a time, and must share its state file with
	// "dibs watch" for the same query. Nil disables the Watch tab.
	Watch func(ctx context.Context, q find.Query, progress func(find.Progress)) (watch.Poll, error)
	// Notify sends a desktop notification for a newly free issue. Nil means no
	// notifications (the Watch tab's --notify is off).
	Notify func(check.Report) error
	// Tick waits d and then delivers a message, like tea.Tick. Nil means
	// tea.Tick; tests replace it so they never wait on a real timer.
	Tick    func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd
	OpenURL func(url string) error // opens the browser
	Now     func() time.Time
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
	// StartOnFind opens the Find tab and runs the search at once, for a search
	// the user asked for; otherwise the TUI opens on My PRs.
	StartOnFind bool
	NoToken     bool // show the first-run anonymous-rate-limit banner
	// WatchInterval is the time between Watch polls. 0 means 10m; anything
	// below a minute is raised to a minute.
	WatchInterval time.Duration
}

// Minimum terminal size the layout needs.
const (
	minWidth  = 60
	minHeight = 15
)

// The Watch tab's polling interval, as "dibs watch" defines it.
const (
	defaultWatchInterval = 10 * time.Minute
	minWatchInterval     = time.Minute
)

type tab int

const (
	tabMine tab = iota
	tabFind
	tabReview
	tabWatch
	numTabs
)

// mineLoaded is the result of one load of Sources.Mine. Seq says which load it
// answers; a result whose seq is not the newest is dropped.
type mineLoaded struct {
	seq int
	rep mine.Report
	err error
}

type mineProgressUpdate struct {
	rep  mine.Report
	err  error
	done bool
}

type mineProgressMsg struct {
	seq    int
	ch     <-chan mineProgressUpdate
	update mineProgressUpdate
}

// findLoaded is the result of one load of Sources.Find (or of one that adds to
// its list: a retry of the failed issues, or more issues), with the same seq rule.
type findLoaded struct {
	seq    int
	res    find.Result
	err    error
	adding string // what an F or n load does ("retry"): an error keeps the list and goes to the footer
}

// findProgressMsg is the latest progress of the Find load with this seq.
type findProgressMsg struct {
	seq int
	p   find.Progress
}

// watchPolled is the result of one Watch poll, with the notification failure if
// one happened. Seq says which poll it answers.
type watchPolled struct {
	seq       int
	poll      watch.Poll
	err       error
	notifyErr error
}

// watchProgressMsg is the latest progress of the Watch poll with this seq.
type watchProgressMsg struct {
	seq int
	p   find.Progress
}

// watchTickMsg is the Watch tab's timer. It polls when a poll is due, and
// otherwise only refreshes the countdown in the footer. Gen drops ticks
// scheduled for a search that is no longer watched.
type watchTickMsg struct{ gen int }

// watchEntry is one row of the Watch tab: an issue, when watch found it free,
// and whether it is still new.
type watchEntry struct {
	c      check.Report
	found  time.Time
	unseen bool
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

	watchSeq  int
	watchLoad loadState
	watchNew  []watchEntry // issues found in this session, newest first
	watchCur  []watchEntry // every current free issue of the last poll, newest first
	watchAll  bool         // show every current free issue, not only this session's new ones
	watchErr  error        // the last poll's failure; cleared by the next successful poll
	watchLast string       // last successful poll's summary
	watchAt   time.Time    // when the last poll started
	watchNext time.Time    // when the next poll is due; zero means not scheduled
	watchProg find.Progress
	watchCh   <-chan find.Progress
	watchGen  int  // changes when the watched search changes; older ticks are dropped
	watchTick bool // a tick is outstanding
	watchBusy bool // a poll command is in flight, even for a search since replaced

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
	fullPRs     map[string]mine.PR // full-history statuses from MinePR, by repo#number
	healthCache map[string]health.Report

	mineList     list.Model
	findList     list.Model
	reviewList   list.Model
	watchList    list.Model
	spin         spinner.Model
	findProgBar  progress.Model
	watchProgBar progress.Model
	help         help.Model

	noTokenDismissed bool // user dismissed the first-run no-token banner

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
	if opts.WatchInterval <= 0 {
		opts.WatchInterval = defaultWatchInterval
	}
	if opts.WatchInterval < minWatchInterval {
		opts.WatchInterval = minWatchInterval
	}
	m := &model{
		ctx: ctx, cancel: cancel, src: src, opts: opts, keys: newKeyMap(),
		spin: spinner.New(spinner.WithSpinner(spinner.MiniDot)), help: help.New(),
		rulesCache: map[string]rules.Report{}, healthCache: map[string]health.Report{},
		fullPRs: map[string]mine.PR{},
	}
	m.mineList = newList(&m.th, src.Now)
	m.findList = newList(&m.th, src.Now)
	m.reviewList = newList(&m.th, src.Now)
	m.watchList = newList(&m.th, src.Now)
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
	if m.opts.StartOnFind {
		m.tab = tabFind
	}
	line := strings.TrimSpace(m.opts.QueryLine)
	if line == "" {
		line, _ = m.cfg.Startup()
	}
	if line == "" || m.src.ParseQuery == nil {
		if m.src.ParseQuery != nil && line == "" {
			m.tab = tabFind
		}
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

func newProgressBar(th theme, width int) progress.Model {
	p := progress.New(progress.WithColors(th.progFrom, th.progTo), progress.WithWidth(max(width, 20)))
	p.PercentageStyle = th.muted
	return p
}

func (m *model) progWidth() int {
	if !m.sized {
		return 44
	}
	return min(max(m.width-12, 20), 56)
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
	w := m.progWidth()
	fp, wp := m.findProgBar.Percent(), m.watchProgBar.Percent()
	m.findProgBar = newProgressBar(m.th, w)
	m.watchProgBar = newProgressBar(m.th, w)
	if fp > 0 {
		m.findProgBar.SetPercent(fp)
	}
	if wp > 0 {
		m.watchProgBar.SetPercent(wp)
	}
	for _, l := range []*list.Model{&m.mineList, &m.findList, &m.reviewList, &m.watchList} {
		l.Styles = m.th.listStyles()
	}
}

// Init loads My PRs, runs the search when it starts on Find, starts the Watch
// poll when there is a search, and asks the terminal for its background colour.
func (m *model) Init() tea.Cmd {
	search := m.ensureWatch
	if m.opts.StartOnFind {
		search = m.ensureFind // runs the search and starts the watch for it
	}
	return tea.Batch(m.loadMine(), search(), tea.RequestBackgroundColor)
}

// busy reports whether any load is in flight, i.e. whether the spinner must spin.
func (m *model) busy() bool {
	if m.load.loading || m.findLoad.loading || m.watchLoad.loading || m.watchBusy {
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
	if m.src.Mine == nil && m.src.MineProgress == nil {
		return nil
	}
	m.seq++
	seq, ctx, wasBusy := m.seq, m.ctx, m.busy()
	m.load.loading, m.load.err = true, nil
	if m.src.MineProgress != nil {
		ch := make(chan mineProgressUpdate, 1)
		go func() {
			rep, err := m.src.MineProgress(ctx, func(rep mine.Report) {
				select {
				case ch <- mineProgressUpdate{rep: rep}:
				case <-ctx.Done():
				}
			})
			select {
			case ch <- mineProgressUpdate{rep: rep, err: err, done: true}:
			case <-ctx.Done():
			}
			close(ch)
		}()
		return m.withSpinner(waitMineProgress(seq, ch), wasBusy)
	}
	fetch := m.src.Mine
	return m.withSpinner(func() tea.Msg {
		rep, err := fetch(ctx)
		return mineLoaded{seq: seq, rep: rep, err: err}
	}, wasBusy)
}

func waitMineProgress(seq int, ch <-chan mineProgressUpdate) tea.Cmd {
	return func() tea.Msg {
		update, ok := <-ch
		if !ok {
			return mineProgressMsg{seq: seq, update: mineProgressUpdate{done: true}}
		}
		return mineProgressMsg{seq: seq, ch: ch, update: update}
	}
}

// loadFind starts a load of the Find tab for the current search.
func (m *model) loadFind() tea.Cmd {
	if m.src.Find == nil || m.queryLine == "" {
		return nil
	}
	fetch, q := m.src.Find, m.query
	return m.startFind(func(ctx context.Context, progress func(find.Progress)) (find.Result, error) {
		return fetch(ctx, q, progress)
	}, "")
}

// retryFailed re-checks the failed issues of the Find tab, if there are any.
func (m *model) retryFailed() tea.Cmd {
	if m.src.RetryFind == nil || m.tab != tabFind || m.top() != nil || m.findLoad.loading || len(m.findRes.Failed) == 0 {
		return nil
	}
	retry, q, prev := m.src.RetryFind, m.query, m.findRes
	return m.startFind(func(ctx context.Context, progress func(find.Progress)) (find.Result, error) {
		return retry(ctx, q, prev, progress)
	}, "retry")
}

// canLoadMore reports whether n would add issues to the Find list: the search
// has unchecked issues, and an explicit --limit is not reached yet.
func (m *model) canLoadMore() bool {
	return m.src.MoreFind != nil && m.findLoad.loaded && m.findRes.HasMore() &&
		(m.query.Limit <= 0 || len(m.findRes.Candidates) < m.query.Limit)
}

// loadMore checks the next issues of the current search and adds the free ones.
func (m *model) loadMore() tea.Cmd {
	if m.tab != tabFind || m.top() != nil || m.findLoad.loading || !m.canLoadMore() {
		return nil
	}
	more, q, prev := m.src.MoreFind, m.query, m.findRes
	return m.startFind(func(ctx context.Context, progress func(find.Progress)) (find.Result, error) {
		return more(ctx, q, prev, progress)
	}, "loading more")
}

// startFind runs fetch as the newest Find load. Progress goes through a
// one-slot channel that always holds the latest value, so a slow UI can never
// stall the scan: Update never blocks and neither does the progress callback.
func (m *model) startFind(fetch func(context.Context, func(find.Progress)) (find.Result, error), adding string) tea.Cmd {
	m.findSeq++
	seq, ctx, wasBusy := m.findSeq, m.ctx, m.busy()
	m.findLoad.loading, m.findLoad.err = true, nil
	m.findProg = find.Progress{}
	m.findProgBar = newProgressBar(m.th, m.progWidth())
	ch := make(chan find.Progress, 1)
	m.findCh = ch
	run := func() tea.Msg {
		defer close(ch)
		res, err := fetch(ctx, latestWins(ch))
		return findLoaded{seq: seq, res: res, err: err, adding: adding}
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
	next := waitProgress(msg.seq, m.findCh)
	if msg.p.Total > 0 {
		pct := min(max(float64(msg.p.Checked)/float64(msg.p.Total), 0), 1)
		return tea.Batch(next, m.findProgBar.SetPercent(pct))
	}
	return next
}

// watchPoll starts a poll now, if there is a watched search and none is in
// flight. Notifications for what the poll finds are sent from the same command,
// never from Update.
func (m *model) watchPoll() tea.Cmd {
	if m.src.Watch == nil || m.queryLine == "" || m.watchBusy || m.watchLoad.loading {
		return nil
	}
	m.watchSeq++
	seq, ctx, q := m.watchSeq, m.ctx, m.query
	fetch, notify := m.src.Watch, m.src.Notify
	wasBusy := m.busy()
	m.watchBusy, m.watchLoad.loading = true, true
	m.watchProg = find.Progress{}
	m.watchProgBar = newProgressBar(m.th, m.progWidth())
	ch := make(chan find.Progress, 1)
	m.watchCh = ch
	run := func() tea.Msg {
		defer close(ch)
		poll, err := fetch(ctx, q, latestWins(ch))
		if err != nil {
			return watchPolled{seq: seq, err: err}
		}
		var notifyErr error
		if notify != nil {
			for _, rep := range poll.New {
				if err := notify(rep); err != nil && notifyErr == nil {
					notifyErr = err
				}
			}
		}
		return watchPolled{seq: seq, poll: poll, notifyErr: notifyErr}
	}
	return m.withSpinner(tea.Batch(run, waitProgress(seq, ch)), wasBusy)
}

// onWatchPolled applies one poll: its new issues become rows, its summary goes
// to the footer, and the next poll is scheduled. A failure only sets the footer
// message: the tab keeps what it has and keeps polling.
func (m *model) onWatchPolled(msg watchPolled) tea.Cmd {
	if msg.seq != m.watchSeq {
		// The search changed while this poll was in flight: free the slot and
		// start the poll of the new search that was waiting for it.
		m.watchBusy = false
		return m.ensureWatch()
	}
	m.watchBusy, m.watchLoad.loading = false, false
	var cmds []tea.Cmd
	if msg.err != nil {
		m.watchErr = msg.err
	} else {
		m.watchErr = nil
		m.watchLoad.loaded = true
		m.watchLast = msg.poll.Result.Summary()
		m.watchAt = msg.poll.At
		m.addWatchNew(msg.poll)
		m.watchCur = watchEntries(msg.poll.Current)
		cmds = append(cmds, route(tabWatch, setItems(&m.watchList, &m.th, m.src.Now, m.watchItems())))
	}
	if msg.notifyErr != nil {
		m.setStatus("desktop notification failed: "+msg.notifyErr.Error(), true)
	}
	m.watchNext = m.src.Now().Add(m.opts.WatchInterval)
	cmds = append(cmds, m.watchSchedule())
	return tea.Batch(cmds...)
}

func (m *model) onWatchProgress(msg watchProgressMsg) tea.Cmd {
	if msg.seq != m.watchSeq || !m.watchLoad.loading {
		return nil
	}
	m.watchProg = msg.p
	next := waitProgress(msg.seq, m.watchCh)
	if msg.p.Total > 0 {
		pct := min(max(float64(msg.p.Checked)/float64(msg.p.Total), 0), 1)
		return tea.Batch(next, m.watchProgBar.SetPercent(pct))
	}
	return next
}

// onWatchTick fires the Watch timer: it polls when a poll is due, and otherwise
// just schedules the next tick, which refreshes the footer countdown.
func (m *model) onWatchTick(msg watchTickMsg) tea.Cmd {
	if msg.gen != m.watchGen {
		return nil
	}
	m.watchTick = false
	if m.src.Watch == nil || m.queryLine == "" {
		return nil
	}
	if m.watchLoad.loading {
		return m.watchSchedule()
	}
	if m.watchNext.IsZero() || !m.src.Now().Before(m.watchNext) {
		return m.watchPoll()
	}
	return m.watchSchedule()
}

// watchSchedule arms the Watch timer, at most once: it fires when the next poll
// is due, and at least once a minute so the footer countdown stays current.
func (m *model) watchSchedule() tea.Cmd {
	if m.src.Watch == nil || m.queryLine == "" || m.watchTick {
		return nil
	}
	m.watchTick = true
	d := time.Minute
	if !m.watchLoad.loading && !m.watchNext.IsZero() {
		if left := m.watchNext.Sub(m.src.Now()); left < d {
			d = max(left, time.Second)
		}
	}
	tick := m.src.Tick
	if tick == nil {
		tick = tea.Tick
	}
	gen := m.watchGen
	return tick(d, func(time.Time) tea.Msg { return watchTickMsg{gen: gen} })
}

// ensureWatch shows the Watch tab: the first time with a search it polls now.
func (m *model) ensureWatch() tea.Cmd {
	if m.src.Watch == nil || m.queryLine == "" {
		return nil
	}
	if m.watchLoad.loading || m.watchLoad.loaded || m.watchErr != nil {
		return nil
	}
	return m.watchPoll()
}

// resetWatch forgets everything about the watched search, so the next visit
// polls the new one. A poll in flight for the old search is dropped by its seq.
func (m *model) resetWatch() {
	m.watchGen++
	m.watchSeq++
	m.watchLoad = loadState{}
	m.watchNew, m.watchCur = nil, nil
	m.watchAll = false
	m.watchErr = nil
	m.watchLast = ""
	m.watchAt = time.Time{}
	m.watchNext = time.Time{}
	m.watchProg = find.Progress{}
	m.watchTick = false
}

// addWatchNew records the issues a poll found as new, newest first. An issue
// that comes back after a while is marked new again.
func (m *model) addWatchNew(p watch.Poll) {
	for _, rep := range p.New {
		e := watchEntry{c: rep, found: p.At, unseen: true}
		replaced := false
		for i := range m.watchNew {
			if m.watchNew[i].c.URL == rep.URL {
				m.watchNew[i], replaced = e, true
				break
			}
		}
		if !replaced {
			m.watchNew = append(m.watchNew, e)
		}
	}
	sortWatchEntries(m.watchNew)
}

// watchEntries turns a poll's current issues into rows.
func watchEntries(found []watch.Found) []watchEntry {
	es := make([]watchEntry, 0, len(found))
	for _, f := range found {
		es = append(es, watchEntry{c: f.Report, found: f.Since})
	}
	sortWatchEntries(es)
	return es
}

// sortWatchEntries orders rows newest first, keeping find's order for issues
// found at the same moment.
func sortWatchEntries(es []watchEntry) {
	sort.SliceStable(es, func(i, j int) bool { return es[i].found.After(es[j].found) })
}

// watchItems is the Watch list: this session's new issues, or every current
// free issue when a is on.
func (m *model) watchItems() []list.Item {
	es := m.watchNew
	if m.watchAll {
		es = m.watchCur
	}
	unseen := map[string]bool{}
	for _, e := range m.watchNew {
		if e.unseen {
			unseen[e.c.URL] = true
		}
	}
	items := make([]list.Item, 0, len(es))
	for _, e := range es {
		e.unseen = unseen[e.c.URL]
		items = append(items, watchItem{e})
	}
	return items
}

// watchUnseen is the number of issues found this session that were not opened.
func (m *model) watchUnseen() int {
	n := 0
	for _, e := range m.watchNew {
		if e.unseen {
			n++
		}
	}
	return n
}

// markSeen clears the "new" marker of the selected Watch row, if any.
func (m *model) markSeen() tea.Cmd {
	if m.tab != tabWatch || m.top() != nil {
		return nil
	}
	it, ok := m.activeList().SelectedItem().(watchItem)
	if !ok || !it.e.unseen {
		return nil
	}
	for i := range m.watchNew {
		if m.watchNew[i].c.URL == it.e.c.URL {
			m.watchNew[i].unseen = false
		}
	}
	return route(tabWatch, setItems(&m.watchList, &m.th, m.src.Now, m.watchItems()))
}

// toggleWatchAll switches the Watch list between this session's new issues
// and every current free issue of the last poll.
func (m *model) toggleWatchAll() tea.Cmd {
	if m.tab != tabWatch || m.top() != nil || m.src.Watch == nil || m.queryLine == "" {
		return nil
	}
	m.watchAll = !m.watchAll
	return route(tabWatch, setItems(&m.watchList, &m.th, m.src.Now, m.watchItems()))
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
// old results and the old watch, starts the load the current tab needs, and
// remembers the line as a recent search.
func (m *model) runSearch(line string, q find.Query) tea.Cmd {
	m.query, m.queryLine = q, line
	m.startLine, m.startErr = "", ""
	m.findRes = find.Result{}
	m.findLoad = loadState{}
	m.findList.ResetFilter()
	m.resetWatch()
	clear := tea.Batch(
		route(tabFind, setItems(&m.findList, &m.th, m.src.Now, nil)),
		route(tabWatch, setItems(&m.watchList, &m.th, m.src.Now, nil)),
	)
	cmds := []tea.Cmd{clear}
	if m.tab == tabFind {
		cmds = append(cmds, m.loadFind())
	}
	// The Watch tab follows the current search in the background, whichever
	// tab the search was typed on.
	cmds = append(cmds, m.ensureWatch())
	m.cfg.AddRecent(line)
	return tea.Batch(append(cmds, m.saveConfig())...)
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
	case progress.FrameMsg:
		var cmds []tea.Cmd
		if m.findProgBar.IsAnimating() {
			var c tea.Cmd
			m.findProgBar, c = m.findProgBar.Update(msg)
			cmds = append(cmds, c)
		}
		if m.watchProgBar.IsAnimating() {
			var c tea.Cmd
			m.watchProgBar, c = m.watchProgBar.Update(msg)
			cmds = append(cmds, c)
		}
		cmd = tea.Batch(cmds...)
	case mineLoaded:
		cmd = m.onMineLoaded(msg)
	case mineProgressMsg:
		cmd = m.onMineProgress(msg)
	case findLoaded:
		cmd = m.onFindLoaded(msg)
	case findProgressMsg:
		cmd = m.onFindProgress(msg)
	case watchPolled:
		cmd = m.onWatchPolled(msg)
	case watchProgressMsg:
		cmd = m.onWatchProgress(msg)
	case watchTickMsg:
		cmd = m.onWatchTick(msg)
	case screenLoaded:
		cmd = m.onScreenLoaded(msg)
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
	msg.rep.Mine = m.withFullPRs(msg.rep.Mine)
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

// prKey identifies a PR in fullPRs.
func prKey(p mine.PR) string { return ref(p.Repo, p.Number) }

// withFullPRs returns prs with the full-history status MinePR found for a PR,
// as long as the PR has not changed on GitHub since; a PR that has changed
// drops it, so its summary shows until it is opened again.
func (m *model) withFullPRs(prs []mine.PR) []mine.PR {
	if len(m.fullPRs) == 0 {
		return prs
	}
	out := append([]mine.PR(nil), prs...)
	for i, p := range out {
		full, ok := m.fullPRs[prKey(p)]
		switch {
		case !ok:
		case full.Updated.Equal(p.Updated):
			out[i].Status = full.Status
		default:
			delete(m.fullPRs, prKey(p))
		}
	}
	return out
}

// onFullPR records a PR's full-history status and puts it in its row.
func (m *model) onFullPR(p mine.PR) tea.Cmd {
	m.fullPRs[prKey(p)] = p
	m.rep.Mine = m.withFullPRs(m.rep.Mine)
	return route(tabMine, setItems(&m.mineList, &m.th, m.src.Now, prItems(m.rep.Mine)))
}

func (m *model) onMineProgress(msg mineProgressMsg) tea.Cmd {
	if msg.seq != m.seq {
		return nil
	}
	if msg.update.err != nil {
		m.load.loading = false
		m.load.err = msg.update.err
		return nil
	}
	msg.update.rep.Mine = m.withFullPRs(msg.update.rep.Mine)
	m.rep = msg.update.rep
	// A progressive snapshot is already renderable even while enrichment is
	// still running; keep the spinner via loading but let the rows show.
	m.load.loaded, m.load.err = true, nil
	if msg.update.done {
		m.load.loading = false
	}
	cmd := tea.Batch(
		route(tabMine, setItems(&m.mineList, &m.th, m.src.Now, prItems(msg.update.rep.Mine))),
		route(tabReview, setItems(&m.reviewList, &m.th, m.src.Now, reviewItems(msg.update.rep.ReviewRequested))),
	)
	if !msg.update.done && msg.ch != nil {
		cmd = tea.Batch(cmd, waitMineProgress(msg.seq, msg.ch))
	}
	return cmd
}

func (m *model) onFindLoaded(msg findLoaded) tea.Cmd {
	if msg.seq != m.findSeq {
		return nil
	}
	m.findLoad.loading = false
	if msg.err != nil {
		if msg.adding != "" {
			m.setStatus(msg.adding+" failed: "+msg.err.Error(), true)
			return nil
		}
		m.findLoad.err = msg.err
		return nil
	}
	m.findLoad.loaded, m.findLoad.err = true, nil
	m.findRes = msg.res
	selected, _ := m.findList.SelectedItem().(issueItem)
	cmd := route(tabFind, setItems(&m.findList, &m.th, m.src.Now, issueItems(m.findRes.Candidates)))
	if msg.adding != "" && m.findList.FilterState() == list.Unfiltered {
		// Added issues are ranked into the list; the cursor stays on its issue.
		if i := slices.IndexFunc(m.findRes.Candidates, func(c check.Report) bool { return c.URL == selected.c.URL }); i >= 0 {
			m.findList.Select(i)
		}
	}
	return cmd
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
	case key.Matches(msg, k.tab4):
		return m.goTo(tabWatch)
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
	case key.Matches(msg, k.more) && top == nil && m.tab == tabFind:
		return m.loadMore()
	case key.Matches(msg, k.dismiss) && top == nil && m.tab == tabFind && m.stateOf(tabFind) == stateNoQuery && m.opts.NoToken && !m.noTokenDismissed:
		m.noTokenDismissed = true
		return nil
	case key.Matches(msg, k.search) && top == nil && (m.tab == tabFind || m.tab == tabWatch):
		m.openSearchPrompt()
		return nil
	case key.Matches(msg, k.gotoTarget):
		m.openGotoPrompt()
		return nil
	case key.Matches(msg, k.save) && top == nil && m.tab == tabFind:
		m.openNamePrompt()
		return nil
	case key.Matches(msg, k.watchAll) && top == nil && m.tab == tabWatch:
		return m.toggleWatchAll()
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

// goTo shows a tab, loading Find the first time and starting the Watch the
// first time.
func (m *model) goTo(t tab) tea.Cmd {
	m.tab, m.stack = t, nil
	switch t {
	case tabFind:
		return m.ensureFind()
	case tabWatch:
		return m.ensureWatch()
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
			if m.src.MinePR != nil {
				return m.loadScreen(top)
			}
			return m.loadMine()
		default:
			return m.loadScreen(top)
		}
	}
	switch {
	case m.tab == tabFind && m.src.Find != nil && m.queryLine != "":
		return m.loadFind()
	case m.tab == tabWatch && m.src.Watch != nil && m.queryLine != "":
		return m.watchPoll()
	case m.tab == tabFind || m.tab == tabWatch:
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
		s := &screen{kind: screenPR, pr: it.pr}
		m.push(s)
		return m.loadScreen(s)
	case issueItem:
		m.push(&screen{kind: screenIssue, issue: it.c, load: loadState{loaded: true}})
	case watchItem:
		mark := m.markSeen()
		m.push(&screen{kind: screenIssue, issue: it.e.c, load: loadState{loaded: true}})
		return mark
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
	case tabWatch:
		return &m.watchList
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
	switch t {
	case tabFind:
		src, ld = m.src.Find != nil, m.findLoad
	case tabWatch:
		src, ld = m.src.Watch != nil, m.watchLoad
	}
	switch {
	case !src || ((t == tabFind || t == tabWatch) && m.src.ParseQuery == nil && m.queryLine == ""):
		return stateUnavailable
	case (t == tabFind || t == tabWatch) && m.queryLine == "":
		return stateNoQuery
	case ld.err != nil || (t == tabWatch && m.watchErr != nil && !ld.loaded):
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
	case watchItem:
		return it.e.c.URL, true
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
	case watchItem:
		return it.e.c.Repo, true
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
	mark := m.markSeen()
	open := m.src.OpenURL
	return tea.Batch(mark, func() tea.Msg { return openedMsg{url: url, err: open(url)} })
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
	m.findProgBar.SetWidth(m.progWidth())
	m.watchProgBar.SetWidth(m.progWidth())
	if m.prompt != nil {
		m.prompt.setWidth(m.width)
	}
	m.bodyH = max(m.height-headerHeight-strings.Count(m.footer(), "\n")-1, 1)
	for _, l := range []*list.Model{&m.mineList, &m.findList, &m.reviewList, &m.watchList} {
		l.SetSize(m.width, max(m.bodyH-1-m.previewHeight(), 1)) // one line for the column header
	}
	if s := m.top(); s != nil {
		s.vp.SetWidth(m.width)
		s.vp.SetHeight(m.bodyH)
		s.vp.SetContent(m.content(s))
	}
}
