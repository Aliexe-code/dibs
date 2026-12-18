// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/watch"
)

// fakeClock is a manual clock and tick source: Tick records what it was asked
// for and returns nil, so tests fire the tick themselves with fireWatchTick.
type fakeClock struct {
	now   time.Time
	ticks []fakeTick
}

type fakeTick struct {
	d   time.Duration
	msg func(time.Time) tea.Msg
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) advance(d time.Duration) {
	c.now = c.now.Add(d)
}
func (c *fakeClock) Tick(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
	c.ticks = append(c.ticks, fakeTick{d: d, msg: fn})
	return nil
}
func (c *fakeClock) lastTick() fakeTick {
	return c.ticks[len(c.ticks)-1]
}

// watchStub is a Sources.Watch and Sources.Notify that tests script per call.
type watchStub struct {
	calls     int
	queries   []find.Query
	fn        func(call int, q find.Query) (watch.Poll, error)
	notified  []check.Report
	notifyErr error
}

func (w *watchStub) watch(_ context.Context, q find.Query, _ func(find.Progress)) (watch.Poll, error) {
	w.calls++
	call := w.calls
	w.queries = append(w.queries, q)
	if w.fn != nil {
		return w.fn(call, q)
	}
	return watch.Poll{N: call, At: fixedNow}, nil
}

func (w *watchStub) notify(rep check.Report) error {
	w.notified = append(w.notified, rep)
	return w.notifyErr
}

func watchReport(repo string, n int, title string, v check.Verdict) check.Report {
	return check.Report{
		Repo: repo, Number: n, Title: title,
		URL:     fmt.Sprintf("https://github.com/%s/issues/%d", repo, n),
		Verdict: v, Labels: []string{"good first issue"},
	}
}

func foundAt(c check.Report, t time.Time) watch.Found { return watch.Found{Report: c, Since: t} }

// pollWith builds a Watch poll result: the new issues and the current free
// issues, with a summary of 12 scanned and 2 claimed.
func pollWith(at time.Time, n int, newIssues []check.Report, current []watch.Found) watch.Poll {
	res := find.Result{Scanned: 12, Kept: len(current), Rejected: map[check.Verdict]int{check.Claimed: 2}}
	for _, f := range current {
		res.Candidates = append(res.Candidates, f.Report)
	}
	return watch.Poll{N: n, At: at, New: newIssues, Current: current, Result: res}
}

func watchSources(f *fakes, w *watchStub, c *fakeClock) Sources {
	if f == nil {
		f = &fakes{}
	}
	src := f.all()
	src.Now = c.Now
	src.Tick = c.Tick
	src.Watch = w.watch
	src.Notify = w.notify
	return src
}

func watchHarness(t *testing.T, f *fakes, w *watchStub, c *fakeClock, opts Options) *harness {
	t.Helper()
	if opts.User == "" {
		opts.User = "alice"
	}
	return newTestModel(t, watchSources(f, w, c), opts)
}

// fireWatchTick delivers the tick most recently scheduled by the Watch tab.
func fireWatchTick(h *harness, c *fakeClock) {
	h.t.Helper()
	if len(c.ticks) == 0 {
		h.t.Fatal("no watch tick was scheduled")
	}
	tick := c.lastTick()
	h.send(tick.msg(c.Now()))
}

func TestWatchFirstPollIsSilentAndShowsAllCurrent(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/etcd", 42, "server: lease renewal race", check.Free)
	b := watchReport("etcd-io/bbolt", 7, "db: close the file on error", check.StaleClaim)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		return pollWith(c.Now(), call, nil, []watch.Found{foundAt(a, fixedNow), foundAt(b, fixedNow)}), nil
	}}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	if w.calls != 1 {
		t.Fatalf("Init did not start the first Watch poll: %d calls", w.calls)
	}
	if q := w.queries[0]; len(q.Scopes) != 1 || q.Scopes[0] != "org:etcd-io" || len(q.Labels) != 1 || q.Labels[0] != "good first issue" {
		t.Errorf("watch query = %+v, want the startup Find search", q)
	}
	if len(w.notified) != 0 {
		t.Errorf("first poll notified %+v, want none", w.notified)
	}
	h.press("4")
	h.contains("4 Watch", "next check in 10m", "scanned 12 issues · kept 2 · dropped: CLAIMED 2 · errors 0")
	h.lacks("4 Watch (")
	if len(c.ticks) != 1 || c.ticks[0].d != time.Minute {
		t.Errorf("ticks = %+v, want one minute tick", c.ticks)
	}

	h.contains("No new issues yet for org:etcd-io", "Press a to show all current.", "a show all current")
	h.lacks("etcd-io/etcd#42")
	h.press("a")
	h.contains("etcd-io/etcd#42", "server: lease renewal race", "FREE",
		"etcd-io/bbolt#7", "db: close the file on error", "STALE-CLAIM", "12:00")
	h.lacks("4 Watch (", "▸ new")
	h.press("a")
	h.lacks("etcd-io/etcd#42")
	h.contains("Press a to show all current")
}

func TestWatchTickPollsWhenDueAndNewIssues(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/etcd", 42, "server: lease renewal race", check.Free)
	b := watchReport("etcd-io/bbolt", 7, "db: close the file on error", check.Free)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		if call == 1 {
			return pollWith(c.Now(), 1, nil, []watch.Found{foundAt(a, fixedNow)}), nil
		}
		return pollWith(c.Now(), 2, []check.Report{b},
			[]watch.Found{foundAt(a, fixedNow), foundAt(b, c.Now())}), nil
	}}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	h.press("4")

	// A tick before the next check only refreshes the footer countdown.
	c.advance(3 * time.Minute)
	fireWatchTick(h, c)
	if w.calls != 1 {
		t.Fatalf("polled early: %d calls", w.calls)
	}
	h.contains("next check in 7m")
	if d := c.lastTick().d; d != time.Minute {
		t.Errorf("rescheduled tick = %v, want 1m", d)
	}

	// The tick at the due time polls.
	c.advance(7 * time.Minute)
	fireWatchTick(h, c)
	if w.calls != 2 {
		t.Fatalf("due tick did not poll: %d calls", w.calls)
	}
	if len(w.notified) != 1 || w.notified[0].URL != b.URL {
		t.Errorf("notified = %+v, want only the new issue", w.notified)
	}
	h.contains("4 Watch (1)", "next check in 10m", "scanned 12 issues · kept 2")
	h.contains("▸ new", "FREE", "etcd-io/bbolt#7", "12:10")
	h.lacks("etcd-io/etcd#42")
	if d := c.lastTick().d; d != time.Minute {
		t.Errorf("tick after poll = %v, want 1m", d)
	}
}

func TestWatchNewIssuesNewestFirstAndUnseenClearedOnOpen(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	existing := watchReport("a/one", 1, "first existing issue", check.Free)
	older := watchReport("b/two", 2, "second new issue", check.Free)
	newer := watchReport("c/three", 3, "third new issue", check.StaleClaim)
	latest := watchReport("d/four", 4, "fourth new issue", check.Free)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		switch call {
		case 1:
			return pollWith(c.Now(), 1, nil, []watch.Found{foundAt(existing, c.Now())}), nil
		case 2:
			return pollWith(c.Now(), 2, []check.Report{older, newer}, []watch.Found{
				foundAt(existing, fixedNow), foundAt(older, c.Now()), foundAt(newer, c.Now()),
			}), nil
		}
		return pollWith(c.Now(), 3, []check.Report{latest}, []watch.Found{
			foundAt(existing, fixedNow), foundAt(older, fixedNow.Add(10*time.Minute)),
			foundAt(newer, fixedNow.Add(10*time.Minute)), foundAt(latest, c.Now()),
		}), nil
	}}
	f := &fakes{}
	h := watchHarness(t, f, w, c, Options{QueryLine: gfiLine})
	h.press("4")

	c.advance(10 * time.Minute)
	h.press("R")
	if w.calls != 2 {
		t.Fatalf("R did not poll: %d calls", w.calls)
	}
	h.contains("4 Watch (2)")

	c.advance(10 * time.Minute)
	h.press("R")
	if w.calls != 3 {
		t.Fatalf("second R did not poll: %d calls", w.calls)
	}
	h.contains("4 Watch (3)")

	v := h.view()
	order := []string{"fourth new issue", "second new issue", "third new issue"}
	last := -1
	for _, want := range order {
		i := strings.Index(v, want)
		if i < 0 || i < last {
			t.Fatalf("rows are not newest first:\n%s", v)
		}
		last = i
	}
	h.contains("12:20", "12:10", "▸ new")

	// Opening the detail clears the marker of that row.
	h.press("enter")
	if got := h.m.(*model).watchUnseen(); got != 2 {
		t.Errorf("unseen after enter = %d, want 2", got)
	}
	h.contains("4 Watch (2)")
	h.lacks("4 Watch (3)")
	h.press("esc")
	m := h.m.(*model)
	if m.watchNew[0].unseen {
		t.Error("opened issue stayed unseen")
	}
	// The selected row is no longer marked new; the others still are.
	h.lacks("▸ new")
	h.contains("  new")

	// Opening the link (o) clears the marker too.
	h.press("down", "o")
	if got := m.watchUnseen(); got != 1 {
		t.Errorf("unseen after o = %d, want 1", got)
	}
	if got := f.openedURLs(); len(got) != 1 || got[0] != older.URL {
		t.Errorf("opened = %v, want %s", got, older.URL)
	}
	h.contains("4 Watch (1)")

	// The last new issue is cleared by opening its detail.
	h.press("down", "enter")
	if got := m.watchUnseen(); got != 0 {
		t.Errorf("unseen after opening all = %d, want 0", got)
	}
	h.lacks("4 Watch (")
}

func TestWatchKeysWorkLikeFind(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/bbolt", 1400, "db: accept a truncated file", check.StaleClaim)
	a.Advice = "Reproduce it first."
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		p := pollWith(c.Now(), call, nil, []watch.Found{foundAt(a, fixedNow)})
		if call > 1 {
			p.New = []check.Report{a}
		}
		return p, nil
	}}
	f := &fakes{}
	h := watchHarness(t, f, w, c, Options{QueryLine: gfiLine})
	h.press("4", "R")
	h.contains("etcd-io/bbolt#1400", "▸ new")

	h.press("y")
	if !h.saw(tea.SetClipboard(a.URL)()) {
		t.Error("y did not copy the issue URL")
	}
	h.contains("copied " + a.URL)
	h.press("r")
	h.contains("Rules › etcd-io/bbolt")
	h.press("esc")
	h.press("h")
	h.contains("Health › etcd-io/bbolt")
	h.press("esc")
	if got := h.m.(*model).watchUnseen(); got != 1 {
		t.Errorf("copy, rules and health cleared the new marker: unseen = %d", got)
	}

	h.press("o")
	if got := f.openedURLs(); len(got) != 1 || got[0] != a.URL {
		t.Errorf("opened = %v, want %s", got, a.URL)
	}
	if got := h.m.(*model).watchUnseen(); got != 0 {
		t.Errorf("unseen after o = %d, want 0", got)
	}
	h.press("enter")
	h.contains("Find › etcd-io/bbolt#1400", "db: accept a truncated file", "STALE-CLAIM")
}

func TestWatchPollErrorKeepsTabAndRecovers(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/etcd", 42, "server: lease renewal race", check.Free)
	b := watchReport("etcd-io/bbolt", 7, "db: close the file on error", check.Free)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		switch call {
		case 1:
			return pollWith(c.Now(), 1, nil, []watch.Found{foundAt(a, fixedNow)}), nil
		case 2:
			return watch.Poll{}, errBoom
		}
		return pollWith(c.Now(), call, []check.Report{b},
			[]watch.Found{foundAt(a, fixedNow), foundAt(b, c.Now())}), nil
	}}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	h.press("4", "a")
	h.contains("etcd-io/etcd#42")

	c.advance(10 * time.Minute)
	fireWatchTick(h, c)
	if w.calls != 2 {
		t.Fatalf("due tick did not poll: %d calls", w.calls)
	}
	h.contains("poll failed: boom: GitHub returned 500", "next check in 10m", "etcd-io/etcd#42")
	h.lacks("4 Watch (")

	// The next tick still polls and clears the error.
	c.advance(10 * time.Minute)
	fireWatchTick(h, c)
	if w.calls != 3 {
		t.Fatalf("tick after a poll error did not poll: %d calls", w.calls)
	}
	h.lacks("poll failed")
	h.contains("etcd-io/bbolt#7", "next check in 10m", "4 Watch (1)")
}

func TestWatchFirstPollErrorRetriesOnTick(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/etcd", 42, "server: lease renewal race", check.Free)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		if call == 1 {
			return watch.Poll{}, errBoom
		}
		return pollWith(c.Now(), call, nil, []watch.Found{foundAt(a, fixedNow)}), nil
	}}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	h.press("4")
	h.contains("Could not load: boom", "press R to retry", "poll failed: boom", "next check in 10m")

	c.advance(10 * time.Minute)
	fireWatchTick(h, c)
	if w.calls != 2 {
		t.Fatalf("tick after a first poll error did not poll: %d calls", w.calls)
	}
	h.lacks("poll failed", "Could not load", "press R to retry")
	h.contains("No new issues yet", "next check in 10m", "scanned 12 issues · kept 1")
}

func TestWatchIntervalAndImmediateRefresh(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	w := &watchStub{}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine, WatchInterval: 5 * time.Minute})
	h.press("4")
	h.contains("next check in 5m")
	if d := c.lastTick().d; d != time.Minute {
		t.Errorf("first tick = %v, want 1m", d)
	}

	c.advance(4 * time.Minute)
	fireWatchTick(h, c)
	if w.calls != 1 {
		t.Fatalf("polled early: %d calls", w.calls)
	}
	h.contains("next check in 1m")

	c.advance(time.Minute)
	fireWatchTick(h, c)
	if w.calls != 2 {
		t.Fatalf("due tick did not poll: %d calls", w.calls)
	}
	h.contains("next check in 5m")

	h.press("R")
	if w.calls != 3 {
		t.Fatalf("R did not poll immediately: %d calls", w.calls)
	}

	// Under a minute left, the tick is shortened and the footer says so.
	c.advance(4*time.Minute + 30*time.Second)
	fireWatchTick(h, c)
	if w.calls != 3 {
		t.Fatalf("polled with 30s left: %d calls", w.calls)
	}
	h.contains("next check in <1m")
	if d := c.lastTick().d; d != 30*time.Second {
		t.Errorf("tick with 30s left = %v, want 30s", d)
	}

	// An interval below a minute is raised to a minute.
	m := newModel(context.Background(), watchSources(&fakes{}, &watchStub{}, c),
		Options{User: "alice", QueryLine: gfiLine, WatchInterval: 10 * time.Second})
	if m.opts.WatchInterval != time.Minute {
		t.Errorf("WatchInterval = %v, want the 1m minimum", m.opts.WatchInterval)
	}
}

func TestWatchPicksSavedSearchAndFollowsFind(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		issue := watchReport("etcd-io/result", call, "issue for "+q.Scopes[0], check.Free)
		p := pollWith(c.Now(), call, nil, []watch.Found{foundAt(issue, c.Now())})
		if call > 1 {
			p.New = []check.Report{issue}
		}
		return p, nil
	}}
	store := &fakeStore{cfg: savedConfig()}
	f := &fakes{}
	src := f.withSearches(store)
	src.Now = c.Now
	src.Tick = c.Tick
	src.Watch = w.watch
	src.Notify = w.notify
	h := newTestModel(t, src, Options{User: "alice", QueryLine: gfiLine})
	h.press("4")
	if w.calls != 1 {
		t.Fatalf("Init did not poll: %d calls", w.calls)
	}

	// s on the Watch tab picks another saved search.
	h.press("s")
	h.press("down", "down", "enter")
	if w.calls != 2 {
		t.Fatalf("picking a saved search did not poll it: %d calls", w.calls)
	}
	if q := w.queries[1]; len(q.Scopes) != 1 || q.Scopes[0] != "prometheus/prometheus" || len(q.Labels) != 1 || q.Labels[0] != "bug" {
		t.Errorf("watch query = %+v, want the picked saved search", q)
	}
	h.contains("4 Watch (1)", "issue for prometheus/prometheus", "etcd-io/result#2")

	// A search run on the Find tab resets and polls the Watch too.
	h.press("2", "s")
	h.typeLine(kubeLine)
	h.press("enter")
	if w.calls < 3 {
		t.Fatalf("a Find search did not reset the Watch: %d calls", w.calls)
	}
	if q := w.queries[len(w.queries)-1]; len(q.Scopes) != 1 || q.Scopes[0] != "org:kubernetes" || len(q.Labels) != 1 || q.Labels[0] != "help wanted" {
		t.Errorf("last watch query = %+v, want the new Find search", q)
	}
	h.contains("4 Watch (1)")
	h.press("4")
	h.contains("issue for org:kubernetes", fmt.Sprintf("etcd-io/result#%d", w.calls))
	h.lacks("issue for prometheus/prometheus")
}

func TestWatchNotifiesNewIssuesAndReportsNotifierErrors(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/etcd", 42, "server: lease renewal race", check.Free)
	b := watchReport("etcd-io/bbolt", 7, "db: close the file on error", check.Free)
	other := watchReport("etcd-io/bbolt", 8, "another new issue", check.StaleClaim)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		switch call {
		case 1:
			return pollWith(c.Now(), 1, nil, []watch.Found{foundAt(a, fixedNow)}), nil
		case 2:
			return pollWith(c.Now(), 2, []check.Report{b},
				[]watch.Found{foundAt(a, fixedNow), foundAt(b, c.Now())}), nil
		}
		return pollWith(c.Now(), call, []check.Report{other}, []watch.Found{foundAt(other, c.Now())}), nil
	}}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	h.press("4")
	if len(w.notified) != 0 {
		t.Errorf("the silent first poll notified %+v", w.notified)
	}
	h.press("R")
	if len(w.notified) != 1 || w.notified[0].URL != b.URL {
		t.Errorf("notified = %+v, want only the new issue", w.notified)
	}

	w.notifyErr = errBoom
	h.press("R")
	if len(w.notified) != 2 {
		t.Errorf("notified %d issues, want 2", len(w.notified))
	}
	h.contains("desktop notification failed: boom: GitHub returned 500")
	// The transient message clears on the next key; the Watch footer returns.
	h.press("down")
	h.lacks("desktop notification failed", "poll failed")
	h.contains("next check in 10m", "scanned 12 issues")
}

func TestWatchShowsPollProgress(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	src := watchSources(&fakes{}, &watchStub{}, c)
	m := newModel(context.Background(), src, Options{User: "alice", QueryLine: gfiLine})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, cmd := m.Update(keyMsg("4")) // starts the poll; do not run its command
	_ = cmd
	if !m.watchLoad.loading {
		t.Fatal("the Watch poll is not in flight")
	}
	m.Update(watchProgressMsg{seq: m.watchSeq, p: find.Progress{Checked: 3, Total: 8}})
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Checking 3/8…") {
		t.Errorf("the loading screen lacks progress:\n%s", v)
	}

	// After a successful poll, the footer shows the progress of the next poll.
	w := &watchStub{}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	h.press("4")
	hm := h.m.(*model)
	hm.Update(keyMsg("R")) // do not feed: the poll stays in flight
	hm.Update(watchProgressMsg{seq: hm.watchSeq, p: find.Progress{Checked: 5, Total: 9}})
	if v := ansi.Strip(hm.View().Content); !strings.Contains(v, "Refreshing… 5/9") {
		t.Errorf("the footer lacks poll progress:\n%s", v)
	}
}

func TestWatchStopsOnQuit(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	var pollCtx context.Context
	w := &watchStub{}
	src := watchSources(&fakes{}, w, c)
	inner := src.Watch
	src.Watch = func(ctx context.Context, q find.Query, progress func(find.Progress)) (watch.Poll, error) {
		pollCtx = ctx
		return inner(ctx, q, progress)
	}
	h := newTestModel(t, src, Options{User: "alice", QueryLine: gfiLine})
	if pollCtx == nil {
		t.Fatal("no Watch poll started")
	}
	h.press("q")
	if !h.quit {
		t.Error("q did not quit")
	}
	if pollCtx.Err() == nil {
		t.Error("quitting did not cancel the Watch poll's context")
	}
}
