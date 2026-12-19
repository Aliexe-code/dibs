// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
)

var findOpts = Options{User: "alice", QueryLine: `org:etcd-io --label "good first issue"`}

func TestFindLoadsLazilyOnFirstShow(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	if f.numFind() != 0 {
		t.Fatalf("Find called %d times before the tab was shown", f.numFind())
	}
	h.press("2")
	if f.numFind() != 1 {
		t.Fatalf("Find called %d times, want 1", f.numFind())
	}
	h.contains("ISSUE", "OPENED", "ACTIVE", "LABELS", "TITLE",
		"etcd-io/bbolt#1400", "etcd-io/etcd#19001", "  good first issue +1  ", "146d")
	h.contains("scanned 42 issues · kept 3 · dropped: HAS-OPEN-PR 20, CLAIMED 15, TRACKING 3 · errors 1")
	h.press("1", "2", "tab", "tab", "tab") // shown again and again: no new load
	if f.numFind() != 1 {
		t.Errorf("Find called %d times after showing the tab again, want 1", f.numFind())
	}
}

func TestFindLazyLoadViaTabKeys(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("tab")
	if f.numFind() != 1 {
		t.Errorf("tab onto Find: %d calls, want 1", f.numFind())
	}
	h = newTestModel(t, f.all(), findOpts)
	h.press("shift+tab", "shift+tab", "shift+tab") // 1 -> 4 -> 3 -> 2
	if f.numFind() != 2 {
		t.Errorf("shift+tab onto Find: %d calls total, want 2", f.numFind())
	}
}

func TestFindNoScopeExplainsHowToStart(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("2")
	h.contains("Nothing to search yet", `dibs tui org:etcd-io --label "good first issue"`)
	h.press("R")
	h.contains("nothing to refresh here")
}

func TestFindLoadingErrorRetryAndEmpty(t *testing.T) {
	f := &fakes{findFn: func(call int) (find.Result, error) {
		switch call {
		case 1:
			return find.Result{}, errBoom
		case 2:
			return find.Result{Scanned: 7, Rejected: map[check.Verdict]int{check.Claimed: 7}}, nil
		}
		return sampleFind(), nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2")
	h.contains("boom: GitHub returned 500", "press R to retry")
	h.press("1", "2") // an error is not retried by merely showing the tab
	if f.numFind() != 1 {
		t.Errorf("Find retried without R: %d calls", f.numFind())
	}
	h.press("R")
	h.contains(`No free issues found for org:etcd-io --label "good first issue".`, "scanned 7 issues")
	h.press("R")
	h.contains("etcd-io/bbolt#1400")
}

func TestFindLoadingStateShowsQuery(t *testing.T) {
	m := newModel(context.Background(), (&fakes{}).all(), findOpts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(keyMsg("2")) // the load command is not run: it stays loading
	h := &harness{t: t, m: m}
	h.contains(`Searching org:etcd-io --label "good first issue"…`)
}

func TestFindRefreshReloads(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "R")
	if f.numFind() != 2 {
		t.Errorf("Find called %d times, want 2", f.numFind())
	}
}

func TestFindFilter(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	h.press("2", "/")
	h.typeText("kubelet")
	h.contains("kubernetes/kubernetes#99999")
	h.lacks("etcd-io/bbolt#1400")
}

func TestIssueDetailShowsTheCheckReport(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	h.resize(100, 45)
	h.press("2", "enter")
	h.contains(
		"Find › etcd-io/bbolt#1400", "Description", "Opening a truncated file crashes.",
		"https://github.com/etcd-io/bbolt/issues/1400",
		"FREE", "Reproduce it, then comment with the root cause",
		"good first issue, help wanted", "@maintainer",
		"Claims (1)", "@alice via comment", "comment only",
		"Linked PRs (1)", "#1401 closed @alice",
		"Recent comments", "@alice: I'll take this one.", "@maintainer: Sure, go ahead. Please add a test.", "@alice: Sorry, I no longer have time",
	)
	h.contains("c recheck", "esc/q back")
	h.press("esc")
	h.contains("etcd-io/bbolt#1400", "OPENED")
}

func TestIssueDetailListsCommits(t *testing.T) {
	f := &fakes{checkFn: func(int, github.IssueRef) (check.Report, error) {
		r := sampleIssue()
		r.Verdict = check.HasCommit
		r.Commits = []check.LinkedCommit{{SHA: "0123456789abcdef", Actor: "dev", At: fixedNow.AddDate(0, 0, -2)}}
		return r, nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "enter", "c") // c rechecks the issue through Check
	h.contains("HAS-COMMIT", "Commits (1)", "0123456 @dev, 2d ago")
}

func TestRecheckReloadsThatIssue(t *testing.T) {
	f := &fakes{checkFn: func(call int, ref github.IssueRef) (check.Report, error) {
		r := sampleIssue()
		r.Advice = fmt.Sprintf("advice-%d", call)
		return r, nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "down", "enter") // etcd-io/etcd#19001
	if len(f.checks()) != 0 {
		t.Fatal("opening the detail view must not call Check")
	}
	h.press("c")
	if got := f.checks(); len(got) != 1 || got[0] != (github.IssueRef{Repo: "etcd-io/etcd", Number: 19001}) {
		t.Errorf("Check calls = %v", got)
	}
	h.contains("advice-1")
	h.press("R") // R in an issue view is a recheck too
	h.contains("advice-2")
	h.press("c") // a third recheck, still inside the issue view
	if len(f.checks()) != 3 {
		t.Errorf("Check calls = %d, want 3", len(f.checks()))
	}
	h.press("esc", "c") // c does nothing outside an issue view
	if len(f.checks()) != 3 {
		t.Errorf("c on the list called Check: %d calls, want 3", len(f.checks()))
	}
}

func TestRecheckDropsStaleResults(t *testing.T) {
	f := &fakes{checkFn: func(call int, _ github.IssueRef) (check.Report, error) {
		r := sampleIssue()
		r.Advice = fmt.Sprintf("advice-%d", call)
		return r, nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "enter")
	var held [][]tea.Msg
	for range 2 {
		var cmd tea.Cmd
		h.m, cmd = h.m.Update(keyMsg("c"))
		held = append(held, h.collect(cmd))
	}
	for _, msg := range held[1] { // newest first, then the older one
		h.send(msg)
	}
	for _, msg := range held[0] {
		h.send(msg)
	}
	h.contains("advice-2")
	h.lacks("advice-1")
}

func TestFindDropsStaleResults(t *testing.T) {
	f := &fakes{findFn: func(call int) (find.Result, error) {
		r := sampleFind()
		r.Candidates[0].Title = fmt.Sprintf("title-of-load-%d", call)
		return r, nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2") // load 1, delivered
	var held [][]tea.Msg
	for range 2 {
		var cmd tea.Cmd
		h.m, cmd = h.m.Update(keyMsg("R"))
		held = append(held, h.collect(cmd))
	}
	if f.numFind() != 3 {
		t.Fatalf("Find calls = %d, want 3", f.numFind())
	}
	for _, msg := range held[1] { // newest first, then the older one
		h.send(msg)
	}
	for _, msg := range held[0] {
		h.send(msg)
	}
	h.contains("title-of-load-3")
	h.lacks("title-of-load-2")
}

func TestRecheckErrorKeepsTheReport(t *testing.T) {
	f := &fakes{checkFn: func(int, github.IssueRef) (check.Report, error) { return check.Report{}, errBoom }}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "enter", "c")
	h.contains("recheck failed: boom", "Claims (1)")
}

func TestRecheckUnavailableWithoutSource(t *testing.T) {
	src := (&fakes{}).all()
	src.Check = nil
	h := newTestModel(t, src, findOpts)
	h.press("2", "enter", "c")
	h.contains("recheck is not available")
}

func TestRecheckAfterLeavingDropsResult(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("2", "enter")
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(keyMsg("c"))
	held := h.collect(cmd)
	h.press("esc")
	for _, msg := range held {
		h.send(msg) // the view is gone: nothing happens
	}
	h.contains("etcd-io/bbolt#1400")
}

func TestDrillDownCallsTheRightRepoFromEveryScreen(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
		want string
	}{
		{"my PRs row", nil, "etcd-io/bbolt"},
		{"my PRs second row", []string{"down"}, "prometheus/prometheus"},
		{"review request row", []string{"3"}, "etcd-io/etcd"},
		{"find row", []string{"2", "down"}, "etcd-io/etcd"},
		{"PR detail", []string{"down", "enter"}, "prometheus/prometheus"},
		{"issue detail", []string{"2", "down", "down", "enter"}, "kubernetes/kubernetes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakes{}
			h := newTestModel(t, f.all(), findOpts)
			h.press(tc.keys...)
			h.press("r")
			if got := f.rulesRepos(); len(got) != 1 || got[0] != tc.want {
				t.Errorf("Rules called with %v, want [%s]", got, tc.want)
			}
			h.contains("Rules › "+tc.want, "REQUIRED", "dco")
			h.press("esc")
			h.press("h")
			if got := f.healthRepos(); len(got) != 1 || got[0] != tc.want {
				t.Errorf("Health called with %v, want [%s]", got, tc.want)
			}
			h.contains("Health › "+tc.want, "87 / 100")
		})
	}
}

func TestDrillDownWithoutSourcesOrSelection(t *testing.T) {
	src := (&fakes{}).sources() // no Rules or Health
	h := newTestModel(t, src, findOpts)
	h.press("r")
	h.contains("rules are not available")
	h.press("h")
	h.contains("health is not available")
	empty := &fakes{mineFn: func(int) (mine.Report, error) { return mine.Report{User: "alice"}, nil }}
	h = newTestModel(t, empty.all(), findOpts)
	h.press("r")
	h.contains("nothing selected")
}

func TestDrillDownIsCachedPerRepo(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("r", "esc", "r", "esc")
	if got := f.rulesRepos(); len(got) != 1 {
		t.Fatalf("a second r called Rules again: %v", got)
	}
	h.press("down", "r") // another repo is fetched
	if got := f.rulesRepos(); len(got) != 2 || got[1] != "prometheus/prometheus" {
		t.Errorf("Rules calls = %v", got)
	}
	h.press("esc", "up", "r", "R") // R forces a refresh of the repo on screen
	if got := f.rulesRepos(); len(got) != 3 || got[2] != "etcd-io/bbolt" {
		t.Errorf("Rules calls after R = %v", got)
	}
	h.press("esc", "r") // and the refreshed report is cached again
	if got := f.rulesRepos(); len(got) != 3 {
		t.Errorf("Rules calls = %v", got)
	}
	// Health has its own cache.
	h.press("esc", "h", "esc", "h", "R")
	if got := f.healthRepos(); len(got) != 2 {
		t.Errorf("Health calls = %v, want 2 (one fetch, one forced)", got)
	}
}

func TestDrillDownCachesResultOfPoppedView(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(keyMsg("r"))
	held := h.collect(cmd)
	h.press("esc") // the view is gone before the load finishes
	for _, msg := range held {
		h.send(msg)
	}
	h.press("r")
	if got := f.rulesRepos(); len(got) != 1 {
		t.Errorf("Rules calls = %v, want 1 (the late result is cached)", got)
	}
	h.contains("Rules › etcd-io/bbolt", "REQUIRED", "dco")
}

func TestLongCommentWrapsUnderItsText(t *testing.T) {
	f := &fakes{}
	f.findFn = func(int) (find.Result, error) {
		r := sampleFind()
		r.Candidates[0].RecentComments = []github.Comment{{
			User: github.User{Login: "alice"}, CreatedAt: fixedNow,
			Body: strings.Repeat("wrapword ", 40),
		}}
		return r, nil
	}
	h := newTestModel(t, f.all(), findOpts)
	h.resize(100, 40)
	h.press("2", "enter")
	var rows []string
	in := false
	for _, l := range strings.Split(h.view(), "\n") {
		if strings.Contains(l, "@alice: wrapword") {
			in = true
		} else if in && !strings.Contains(l, "wrapword") {
			break
		}
		if in {
			rows = append(rows, l)
		}
	}
	if len(rows) < 2 {
		t.Fatalf("comment did not wrap at 100 columns:\n%s", h.view())
	}
	indent := func(l string) int { return len(l) - len(strings.TrimLeft(l, " ")) }
	for _, l := range rows[1:] {
		if indent(l) != indent(rows[0]) {
			t.Errorf("continuation %q indented %d, first line %d", l, indent(l), indent(rows[0]))
		}
	}
}

func TestDrillDownErrorAndRetry(t *testing.T) {
	f := &fakes{rulesFn: func(call int, repo string) (rules.Report, error) {
		if call == 1 {
			return rules.Report{}, errBoom
		}
		return sampleRules(repo), nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.press("r")
	h.contains("Could not load: boom", "press R to retry")
	h.press("esc", "r") // an error is not cached: opening the view retries
	h.contains("REQUIRED", "dco")
	if len(f.rulesRepos()) != 2 {
		t.Errorf("Rules calls = %v", f.rulesRepos())
	}
	h.press("esc")
	f.healthFn = func(call int, repo string) (health.Report, error) {
		if call == 1 {
			return health.Report{}, errBoom
		}
		return sampleHealth(repo), nil
	}
	h.press("h")
	h.contains("Could not load: boom", "press R to retry")
	h.press("R")
	h.contains("87 / 100")
}

func TestDrillDownLoadingState(t *testing.T) {
	m := newModel(context.Background(), (&fakes{}).all(), findOpts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(mineLoadedFor(m))
	m.Update(keyMsg("r")) // the command is not run
	h := &harness{t: t, m: m}
	h.contains("Loading rules for", "Rules ›")
}

func TestViewsScroll(t *testing.T) {
	f := &fakes{rulesFn: func(_ int, repo string) (rules.Report, error) {
		rep := sampleRules(repo)
		rep.Rules = nil
		for i := range 30 {
			rep.Rules = append(rep.Rules, rules.Rule{ID: fmt.Sprintf("rule-%02d", i), Level: rules.Required,
				Summary: "summary " + fmt.Sprint(i), Do: "do it", Evidence: []string{"seen"}})
		}
		return rep, nil
	}}
	h := newTestModel(t, f.all(), findOpts)
	h.resize(80, 20)
	h.press("r")
	h.contains("rule-00", "0% · ↑/↓ scroll")
	h.lacks("rule-29")
	h.press("pgdown")
	h.lacks("rule-00")
	first := h.view()
	h.press("down", "down", "down")
	if h.view() == first {
		t.Error("down did not scroll")
	}
	for range 20 {
		h.press("pgdown")
	}
	h.contains("rule-29", "100%")
	for range 30 {
		h.press("pgup")
	}
	h.contains("rule-00")
}

func TestEscWalksBackThroughTheStack(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	h.press("2", "enter") // issue
	h.press("r")          // rules
	h.press("r")          // already on rules: no second copy
	h.press("h")          // health
	h.contains("Health › etcd-io/bbolt")
	h.press("esc")
	h.contains("Rules › etcd-io/bbolt")
	h.press("esc")
	h.contains("Find › etcd-io/bbolt#1400")
	h.press("q") // q also goes back
	h.contains("etcd-io/bbolt#1400", "OPENED")
	if h.quit {
		t.Fatal("q quit instead of going back")
	}
	h.press("enter", "r", "3") // switching tabs drops the whole stack
	h.contains("server: fix lease renewal race")
	h.press("2")
	h.lacks("Rules ›")
}

func TestOpenAndCopyInRepoViews(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("r", "o", "y")
	if got := f.openedURLs(); len(got) != 1 || got[0] != "https://github.com/etcd-io/bbolt" {
		t.Errorf("opened %v", got)
	}
	if !h.saw(tea.SetClipboard("https://github.com/etcd-io/bbolt")()) {
		t.Error("y did not copy the repo URL")
	}
	h.press("esc", "2", "enter", "o")
	if got := f.openedURLs(); got[len(got)-1] != "https://github.com/etcd-io/bbolt/issues/1400" {
		t.Errorf("opened %v", got)
	}
}

func TestHelpShowsOnlyKeysThatApply(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	h.contains("r rules", "h health")
	h.lacks("c recheck", "scroll")
	h.press("2")
	h.contains("enter details", "r rules")
	h.press("enter")
	h.contains("c recheck", "r rules", "h health", "↑/↓ scroll")
	h.press("r")
	h.contains("h health", "R refresh")
	h.lacks("c recheck", "r rules")
	h.press("h")
	h.contains("r rules")
	h.lacks("h health", "c recheck")
	h.press("?")
	h.contains("next tab", "scroll", "go to")
	h.press("3")
	h.contains("enter open") // the review list: enter opens the link
	h.lacks("enter details")
	// A tab that shows no list lists only the keys that work there.
	h = newTestModel(t, (&fakes{}).sources())
	h.press("2")
	h.contains("1-4 switch tab", "R refresh")
	h.lacks("r rules", "enter", "/ filter")
}

func TestStatusLineShowsRefreshingNotFirstLoad(t *testing.T) {
	m := newModel(context.Background(), (&fakes{}).all(), findOpts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(mineLoadedFor(m))
	m.Update(keyMsg("R")) // reload with data on screen
	h := &harness{t: t, m: m}
	h.contains("Refreshing…")
	if strings.Contains(h.view(), "Loading your pull requests") {
		t.Error("a refresh replaced the list with the first-load message")
	}
}
