// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
)

// pagedSources searches a fake GitHub with total free issues, numbered from
// total down to 1, through the real find package.
func pagedSources(t *testing.T, total int) Sources {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search/issues" {
			fmt.Fprint(w, "[]") // no timeline events, no comments
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from := max(page-1, 0) * 50
		res := github.SearchResult{TotalCount: total}
		for i := from; i < min(from+50, total); i++ {
			n := total - i
			res.Items = append(res.Items, github.Issue{
				Number: n, Title: fmt.Sprintf("issue-%d-title", n), State: "open",
				HTMLURL:   fmt.Sprintf("https://github.com/o/r/issues/%d", n),
				CreatedAt: fixedNow.Add(-time.Duration(i+1) * time.Hour),
				UpdatedAt: fixedNow.Add(-time.Duration(i+1) * time.Hour),
			})
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL, c.MaxRetries = srv.URL, 0
	src := (&fakes{}).all()
	src.Find = func(ctx context.Context, q find.Query, p func(find.Progress)) (find.Result, error) {
		q.Limit = 1000
		return find.Run(ctx, c, q, fixedNow, find.Options{Progress: p})
	}
	src.MoreFind = func(ctx context.Context, q find.Query, prev find.Result, p func(find.Progress)) (find.Result, error) {
		q.Limit = 1000
		return find.More(ctx, c, prev, q, fixedNow, find.Options{Progress: p})
	}
	parse := src.ParseQuery
	src.ParseQuery = func(line string) (find.Query, error) {
		q, err := parse(line)
		if !strings.Contains(line, "--limit") {
			q.Limit = 1000
		}
		return q, err
	}
	return src
}

func TestFindLoadsMore(t *testing.T) {
	h := newTestModel(t, pagedSources(t, 70), findOpts)
	h.press("2")
	h.contains("50 free · checked 50 of 70 · n loads more", "n load more")
	h.press("down", "down")
	h.contains("o/r#68  issue-68-title")

	h.press("n")
	h.contains("70 free · checked 70", "o/r#68  issue-68-title") // the cursor stays on its issue
	h.lacks("n loads more", "n load more")
	h.press("n") // nothing left: no load, no error
	h.contains("70 free · checked 70")
}

func TestFindLoadMoreFailureKeepsTheList(t *testing.T) {
	src := pagedSources(t, 70)
	src.MoreFind = func(context.Context, find.Query, find.Result, func(find.Progress)) (find.Result, error) {
		return find.Result{}, errors.New("no network")
	}
	h := newTestModel(t, src, findOpts)
	h.press("2", "n")
	h.contains("loading more failed: no network", "issue-70-title", "n load more")
}

func TestFindExplicitLimitStopsLoadingMore(t *testing.T) {
	src := pagedSources(t, 70)
	h := newTestModel(t, src, Options{User: "alice", QueryLine: "o/r --limit", StartOnFind: true})
	h.contains("50 free") // the fake parser reads --limit as 20, which the list has reached
	h.lacks("n load more")
}

func TestSelectedRowIsHighlightedToTheEdge(t *testing.T) {
	th := newTheme(true)
	line := highlight("a "+th.muted.Render("b")+" c", 20, th.rowOn)
	if w := ansi.StringWidth(line); w != 20 {
		t.Errorf("width = %d, want 20", w)
	}
	if on := ansi.NewStyle().BackgroundColor(th.rowOn).String(); strings.Count(line, on) != 2 {
		t.Errorf("background not set again after the cell's reset: %q", line)
	}
}
