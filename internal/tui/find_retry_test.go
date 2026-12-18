// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/find"
)

// loadingFind returns a model whose Find load is in flight (its command is
// not run), so tests can feed it messages by hand. The load has seq 1.
func loadingFind(t *testing.T) *harness {
	t.Helper()
	m := newModel(context.Background(), (&fakes{}).all(), findOpts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(keyMsg("2"))
	return &harness{t: t, m: m}
}

// deliver sends msg to the model without running the command it returns:
// the load in flight never ends, so its progress wait would block the test.
func (h *harness) deliver(msg tea.Msg) {
	h.t.Helper()
	h.m, _ = h.m.Update(msg)
}

func TestFindLoadingShowsProgress(t *testing.T) {
	h := loadingFind(t)
	h.contains(`Searching org:etcd-io --label "good first issue"…`)

	h.deliver(findProgressMsg{seq: 1, p: find.Progress{Scopes: 1, ScopesDone: 1}}) // nothing found yet
	h.contains(`Searching org:etcd-io --label "good first issue"…`)

	h.deliver(findProgressMsg{seq: 1, p: find.Progress{Scopes: 1, ScopesDone: 1, Total: 120, Checked: 37}})
	h.contains("Checking 37/120…")
	h.lacks("Searching")
}

func TestFindProgressFromAStaleLoadIsIgnored(t *testing.T) {
	h := loadingFind(t)
	h.deliver(findProgressMsg{seq: 0, p: find.Progress{Total: 9, Checked: 9}})
	h.lacks("Checking")
	h.contains("Searching")
}

func TestFindProgressAfterTheLoadFinishedIsIgnored(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2") // load 1 done
	h.deliver(findProgressMsg{seq: 1, p: find.Progress{Total: 9, Checked: 3}})
	h.lacks("Checking", "3/9")
	h.press("R") // the next load must not show the old count
	h.lacks("3/9")
}

func TestFindRefreshingShowsCount(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	h.m.Update(keyMsg("R")) // reload in flight, command not run: load 2
	h.deliver(findProgressMsg{seq: 2, p: find.Progress{Total: 120, Checked: 37}})
	h.contains("Refreshing… 37/120")
}

func TestFindProgressNeverBlocksTheScan(t *testing.T) {
	f := &fakes{findProg: func(progress func(find.Progress)) {
		for i := 1; i <= 1000; i++ { // nobody reads: a blocking send would hang here
			progress(find.Progress{Total: 1000, Checked: i})
		}
	}}
	done := make(chan struct{})
	go func() {
		defer close(done)
		newTestModel(t, f.all(), findOpts).press("2")
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Find blocked on its progress callback")
	}
}

func TestFindProgressReachesTheModelLive(t *testing.T) {
	release := make(chan struct{})
	f := &fakes{findProg: func(progress func(find.Progress)) {
		progress(find.Progress{Total: 10, Checked: 4})
		<-release
	}}
	m := newModel(context.Background(), f.all(), findOpts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, cmd := m.Update(keyMsg("2"))
	msgs := make(chan tea.Msg, 8)
	var start func(c tea.Cmd)
	start = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if b, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range b {
					start(sub)
				}
				return
			}
			msgs <- msg
		}()
	}
	start(cmd)
	t.Cleanup(func() { close(release) })

	timeout := time.After(5 * time.Second)
	for {
		select {
		case msg := <-msgs:
			p, ok := msg.(findProgressMsg)
			if !ok {
				continue // the spinner tick
			}
			if p.p.Checked != 4 || p.seq != 1 {
				t.Fatalf("progress = %+v, want seq 1, 4/10", p)
			}
			h := &harness{t: t, m: m}
			h.deliver(p)
			h.contains("Checking 4/10…")
			return
		case <-timeout:
			t.Fatal("no progress message arrived while the scan was running")
		}
	}
}

func TestFindFooterReportsFailures(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	h.contains("2 failed, press F to retry them")
}

func TestFindFooterWithoutFailuresHasNoHint(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	h.press("2")
	h.lacks("press F", "failed")
}

func TestFindFooterNoHintWithoutRetrySource(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	src := f.all()
	src.RetryFind = nil
	h := newTestModel(t, src, findOpts)
	h.press("2")
	h.contains("2 failed")
	h.lacks("press F")
}

func TestRetryKeyRetriesOnlyTheFailedIssues(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	h.press("F")
	if f.numRetries() != 1 || f.numFind() != 1 {
		t.Fatalf("RetryFind calls = %d, Find calls = %d, want 1 and 1", f.numRetries(), f.numFind())
	}
	if got := f.retryCalls[0]; len(got.Failed) != 2 || got.Failed[0].Number != 12 {
		t.Errorf("RetryFind got %+v, want the current result with its failures", got)
	}
	h.contains("recovered-issue")
	h.lacks("failed, press F")
}

func TestRetryKeyWithoutFailuresDoesNothing(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "F")
	if f.numRetries() != 0 || f.numFind() != 1 {
		t.Errorf("RetryFind calls = %d, Find calls = %d, want 0 and 1", f.numRetries(), f.numFind())
	}
}

func TestRetryKeyOnOtherScreensDoesNothing(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "enter", "F") // on an issue detail
	h.press("esc", "1", "F")   // on the My PRs tab
	if f.numRetries() != 0 {
		t.Errorf("RetryFind calls = %d, want 0 outside the Find list", f.numRetries())
	}
}

func TestRetryKeyWithoutSourceDoesNothing(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	src := f.all()
	src.RetryFind = nil
	h := newTestModel(t, src, findOpts)
	h.press("2", "F")
	h.contains("etcd-io/bbolt#1400")
	if f.numFind() != 1 {
		t.Errorf("Find calls = %d, want 1: F must not fall back to a full search", f.numFind())
	}
}

func TestRetryFailureKeepsTheListAndShowsStatus(t *testing.T) {
	f := &fakes{
		findFn:  func(int) (find.Result, error) { return failedFind(), nil },
		retryFn: func(int, find.Result) (find.Result, error) { return find.Result{}, errBoom },
	}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "F")
	h.contains("retry failed: boom", "etcd-io/bbolt#1400")
	h.press("down")
	h.lacks("retry failed: boom")
}

func TestRetryDropsStaleResults(t *testing.T) {
	var calls atomic.Int32
	f := &fakes{
		findFn: func(int) (find.Result, error) { return failedFind(), nil },
		retryFn: func(_ int, prev find.Result) (find.Result, error) {
			calls.Add(1)
			return recovered(prev), nil
		},
	}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(keyMsg("F"))
	held := h.collect(cmd) // the retry's result, not yet delivered
	h.press("R")           // a newer load supersedes it (sampleFind: no recovered issue)
	for _, msg := range held {
		h.send(msg)
	}
	h.lacks("recovered-issue")
}

func TestHelpListsRetryOnlyWithFailures(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	h.contains("F retry failed")
	g := &fakes{}
	h = newTestModel(t, g.all(), findOpts)
	h.press("2")
	h.lacks("retry failed")
}

func TestGoldenFindWithFailures(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	golden(t, "find-failed", h.view()+"\n")
}

// An F retry reports live progress like a full scan.
func TestRetryShowsProgress(t *testing.T) {
	f := &fakes{
		findFn:    func(int) (find.Result, error) { return failedFind(), nil },
		retryProg: func(progress func(find.Progress)) { progress(find.Progress{Total: 2, Checked: 1}) },
	}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(keyMsg("F"))
	var prog *findProgressMsg
	for _, msg := range h.collect(cmd) {
		if p, ok := msg.(findProgressMsg); ok {
			prog = &p
		}
	}
	if prog == nil || prog.p.Total != 2 || prog.p.Checked != 1 {
		t.Fatalf("progress = %+v, want the retry's 1/2", prog)
	}
	h.deliver(*prog) // the retry's result is held back: it is still running
	h.contains("1/2")
}
