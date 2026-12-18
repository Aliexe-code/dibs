// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"sync"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/mine"
)

// prFake answers Sources.MinePR: by default the PR with a full-history status.
type prFake struct {
	mu    sync.Mutex
	calls []mine.PR
	ctxs  []context.Context
	err   error
}

func (p *prFake) fn(ctx context.Context, pr mine.PR) (mine.PR, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, pr)
	p.ctxs = append(p.ctxs, ctx)
	if p.err != nil {
		return mine.PR{}, p.err
	}
	pr.Status = mine.Status{On: mine.OnYou, Reason: "reply to @carol (full)"}
	return pr, nil
}

func (p *prFake) n() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func withMinePR(f *fakes, p *prFake) Sources {
	src := f.sources()
	src.MinePR = p.fn
	return src
}

func TestEnterFetchesFullPRAndUpdatesRow(t *testing.T) {
	p := &prFake{}
	f := &fakes{}
	h := newTestModel(t, withMinePR(f, p))
	h.press("down", "enter") // prometheus, summary: waiting for a first review
	if p.n() != 1 || p.calls[0].Number != 15001 {
		t.Fatalf("MinePR calls = %+v, want one for #15001", p.calls)
	}
	h.contains("reply to @carol (full)", "on you")
	h.lacks("loading full history")
	h.press("esc")
	h.contains("reply to @carol (full)") // the row is updated too
	h.lacks("waiting for a first review")
	if f.calls() != 1 {
		t.Errorf("Mine calls = %d, want 1: opening a PR must not reload the tab", f.calls())
	}
}

func TestPRDetailShowsLoadingHint(t *testing.T) {
	p := &prFake{}
	h := newTestModel(t, withMinePR(&fakes{}, p))
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(keyMsg("enter")) // the fetch has not run yet
	h.contains("CI failing: DCO", "loading full history")
	h.feed(cmd)
	h.lacks("loading full history")
}

func TestRInPRDetailRefetchesOnlyThatPR(t *testing.T) {
	p := &prFake{}
	f := &fakes{}
	h := newTestModel(t, withMinePR(f, p))
	h.press("enter", "R")
	if p.n() != 2 {
		t.Fatalf("MinePR calls = %d, want 2", p.n())
	}
	if !github.Refreshing(p.ctxs[1]) || github.Refreshing(p.ctxs[0]) {
		t.Error("only the R fetch must bypass the cache")
	}
	if f.calls() != 1 {
		t.Errorf("Mine calls = %d, want 1", f.calls())
	}
}

func TestPRDetailFetchFailureKeepsSummary(t *testing.T) {
	p := &prFake{err: errors.New("HTTP 502")}
	h := newTestModel(t, withMinePR(&fakes{}, p))
	h.press("enter")
	h.contains("CI failing: DCO", "could not load the full history: HTTP 502")
}

// A tab reload brings summary statuses; a PR whose full status is known and
// has not changed since keeps it, in the list and in an open view.
func TestTabReloadKeepsFullStatus(t *testing.T) {
	p := &prFake{}
	f := &fakes{}
	h := newTestModel(t, withMinePR(f, p))
	h.press("enter")
	h.m.(*model).seq++ // a reload's result arriving while the view is open
	h.send(mineLoaded{seq: h.m.(*model).seq, rep: sampleReport()})
	h.contains("reply to @carol (full)")
	h.press("esc")
	h.contains("reply to @carol (full)")

	// Once the PR changes on GitHub, the summary wins until it is opened again.
	rep := sampleReport()
	for i := range rep.Mine {
		if rep.Mine[i].Number == 1366 {
			rep.Mine[i].Updated = rep.Mine[i].Updated.Add(1)
		}
	}
	h.m.(*model).seq++
	h.send(mineLoaded{seq: h.m.(*model).seq, rep: rep})
	h.lacks("reply to @carol (full)")
	h.contains("CI failing: DCO")
}

func TestWithoutMinePRDetailIsTheSummary(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	h.press("enter")
	h.lacks("loading full history")
	h.press("R")
	if f.calls() != 2 {
		t.Errorf("Mine calls = %d, want 2: R reloads the tab without MinePR", f.calls())
	}
}
