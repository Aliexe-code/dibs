// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/watch"
)

// freshFind is a Find result the way find.Run returns it: ranked by
// find.Rank, with issues opened today, this week and long ago.
func freshFind() find.Result {
	const day = 24 * time.Hour
	cand := func(repo string, n int, title string, v check.Verdict, opened, active time.Duration, comments int, labels ...string) check.Report {
		return check.Report{
			Repo: repo, Number: n, Title: title, URL: fmt.Sprintf("https://github.com/%s/issues/%d", repo, n),
			State: "open", Labels: labels, Comments: comments, Verdict: v,
			Created: fixedNow.Add(-opened), LastActivity: fixedNow.Add(-active),
		}
	}
	claimed := cand("etcd-io/etcd", 19001, "server: lease renewal can race with revoke", check.Free, 3*day, day, 4, "bug")
	claimed.Claims = []check.Claim{{User: "alice", Via: "comment", Since: fixedNow.Add(-2 * day), LastActivity: fixedNow.Add(-day)}}
	cands := []check.Report{
		claimed,
		cand("kubernetes/kubernetes", 99999, "kubelet: stop leaking a goroutine in the pod worker", check.Free, 146*day, 2*day, 12, "good first issue", "sig/node"),
		cand("etcd-io/bbolt", 1402, "db: document the freelist sync option", check.Free, 5*time.Hour, 5*time.Hour, 0, "good first issue", "docs"),
		cand("etcd-io/raft", 88, "tracker: add a progress test", check.Free, 6*day, 3*day, 2, "help wanted"),
		cand("etcd-io/bbolt", 1300, "cmd: print page stats as JSON", check.Free, 20*day, 9*day, 1, "help wanted"),
	}
	find.Rank(cands)
	return find.Result{Candidates: cands, Scanned: 30, Kept: 5, Rejected: map[check.Verdict]int{check.Claimed: 25}}
}

func freshHarness(t *testing.T) *harness {
	t.Helper()
	f := &fakes{findFn: func(int) (find.Result, error) { return freshFind(), nil }}
	return newTestModel(t, f.all(), findOpts)
}

func TestGoldenFindFresh(t *testing.T) {
	for _, tc := range []struct {
		name string
		w, h int
	}{
		{"find-fresh-72", 72, 20},
		{"find-fresh-100", 100, 20},
		{"find-fresh-140", 140, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := freshHarness(t)
			h.resize(tc.w, tc.h)
			h.press("2")
			golden(t, tc.name, h.view()+"\n")
		})
	}
}

func TestFindRanksFreeAndNewFirst(t *testing.T) {
	h := freshHarness(t)
	h.resize(140, 20)
	h.press("2")
	view := h.view()
	order := []string{"etcd-io/bbolt#1402", "etcd-io/etcd#19001", "etcd-io/raft#88", "etcd-io/bbolt#1300", "kubernetes/kubernetes#99999"}
	last := -1
	for _, ref := range order {
		i := strings.Index(view, ref)
		if i < last {
			t.Fatalf("%s is out of order, want %v:\n%s", ref, order, view)
		}
		last = i
	}
	// "new" is text, not only colour: the three issues opened this week carry it.
	for ref, isNew := range map[string]bool{
		"etcd-io/bbolt#1402": true, "etcd-io/raft#88": true, "etcd-io/etcd#19001": true,
		"etcd-io/bbolt#1300": false, "kubernetes/kubernetes#99999": false,
	} {
		if got := strings.Contains(lineWith(view, ref), " new "); got != isNew {
			t.Errorf("%s marked new = %v, want %v:\n%s", ref, got, isNew, lineWith(view, ref))
		}
	}
	h.contains("LABELS", "good first issue, docs")
}

// A claim comment shows as a muted note after the title; it never hides the
// issue or changes its verdict. A narrow window drops the note first.
func TestFindShowsClaimCommentHint(t *testing.T) {
	h := freshHarness(t)
	h.resize(140, 20)
	h.press("2")
	row := lineWith(h.view(), "etcd-io/etcd#19001")
	if !strings.Contains(row, "FREE") || !strings.Contains(row, "server: lease renewal") || !strings.HasSuffix(row, "  claim comment 2d") {
		t.Errorf("row = %q, want FREE with the claim comment note after the title", row)
	}
	if strings.Contains(lineWith(h.view(), "etcd-io/raft#88"), "claim comment") {
		t.Error("an issue without a claim comment shows a note")
	}
	h.resize(72, 20)
	if row := lineWith(h.view(), "etcd-io/etcd#19001"); strings.Contains(row, "claim") {
		t.Errorf("72 wide: row = %q, want the note dropped to keep the title", row)
	}
}

func TestHintedCell(t *testing.T) {
	plain := lipgloss.NewStyle()
	for _, tc := range []struct {
		title, hint string
		w           int
		want        string
	}{
		{"short", "", 20, "short               "},
		{"short", "note", 20, "short  note         "},
		{"a title that is long enough", "note", 20, "a title that is lon…"},
		{"a title that is quite a bit longer than that", "note", 34, "a title that is quite a bit…  note"},
	} {
		if got := hinted(tc.title, tc.hint, plain, plain)(tc.w, false); got != tc.want {
			t.Errorf("hinted(%q, %q)(%d) = %q, want %q", tc.title, tc.hint, tc.w, got, tc.want)
		}
	}
}

// headerRow is the index of the column header in the view, or -1.
func headerRow(view, head string) int {
	for i, l := range strings.Split(view, "\n") {
		if strings.Contains(l, head) && strings.Contains(l, "TITLE") {
			return i
		}
	}
	return -1
}

func TestHeaderStaysPutWhileScrolling(t *testing.T) {
	var res find.Result
	for i := 1; i <= 20; i++ {
		res.Candidates = append(res.Candidates, check.Report{
			Repo: "o/r", Number: i, Title: fmt.Sprintf("issue %d", i), Verdict: check.Free,
			Created: fixedNow.Add(-time.Duration(i) * time.Hour), LastActivity: fixedNow,
		})
	}
	f := &fakes{findFn: func(int) (find.Result, error) { return res, nil }}
	h := newTestModel(t, f.all(), findOpts)
	h.resize(100, 15)
	h.press("2")
	at := headerRow(h.view(), "VERDICT")
	if at < 0 {
		t.Fatalf("no header:\n%s", h.view())
	}
	h.lacks("o/r#20")
	for range 19 {
		h.press("down")
	}
	if got := headerRow(h.view(), "VERDICT"); got != at {
		t.Fatalf("header moved from line %d to %d while scrolling:\n%s", at, got, h.view())
	}
	h.contains("o/r#20")
	if lines := strings.Split(h.view(), "\n"); !strings.Contains(lines[at+1], "o/r#") {
		t.Errorf("the line under the header should be a row, got %q", lines[at+1])
	}
	h.lacks("o/r#1 ")
}

func TestHeaderStaysUnderTheFilterBox(t *testing.T) {
	h := freshHarness(t)
	h.resize(100, 20)
	h.press("2")
	at := headerRow(h.view(), "VERDICT")
	h.press("/")
	h.typeText("raft")
	view := h.view()
	if got := headerRow(view, "VERDICT"); got != at {
		t.Fatalf("header at line %d while filtering, want %d:\n%s", got, at, view)
	}
	lines := strings.Split(view, "\n")
	if !strings.Contains(lines[at-1], "raft") {
		t.Errorf("filter box should sit just above the header, got %q", lines[at-1])
	}
}

func TestEveryListHasAHeader(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	for _, w := range []int{72, 100, 140} {
		h.resize(w, 30)
		for tab, heads := range map[string][]string{
			"1": {"STATUS", "PR", "REASON", "SINCE"},
			"2": {"VERDICT", "ISSUE", "OPENED", "ACTIVE", "TITLE"},
			"3": {"PR", "TITLE", "UPDATED"},
		} {
			h.press(tab)
			head := lineWith(h.view(), heads[0]+" ")
			for _, want := range heads {
				if !strings.Contains(head, want) {
					t.Errorf("%d wide, tab %s: header %q lacks %s", w, tab, head, want)
				}
			}
		}
	}
}

func TestLayoutDropsColumnsForTheTitle(t *testing.T) {
	cols := []column{
		newColumn("A", 10),
		{head: "B", w: 10, drop: 1},
		{head: "C", w: 10, drop: 2},
		{head: "T", title: true},
	}
	widths := func(width int) []int {
		var ws []int
		for _, c := range layout(cols, width) {
			ws = append(ws, c.w)
		}
		return ws
	}
	// 2 marker + 10 + 2 + 10 + 2 + 10 + 2 + 12 title = 50.
	if got := fmt.Sprint(widths(50)); got != "[10 10 10 12]" {
		t.Errorf("50 wide = %s, want every column", got)
	}
	// One short: C (drop 2) goes before B (drop 1).
	if got := fmt.Sprint(widths(49)); got != "[10 10 0 23]" {
		t.Errorf("49 wide = %s, want C dropped", got)
	}
	if got := fmt.Sprint(widths(20)); got != "[10 0 0 0]" {
		t.Errorf("20 wide = %s, want only A", got)
	}
}

func TestWatchHasAHeader(t *testing.T) {
	c := &fakeClock{now: fixedNow}
	a := watchReport("etcd-io/bbolt", 1400, "db: accept a truncated file", check.Free)
	w := &watchStub{fn: func(call int, q find.Query) (watch.Poll, error) {
		p := pollWith(c.Now(), call, nil, []watch.Found{foundAt(a, fixedNow)})
		if call > 1 {
			p.New = []check.Report{a}
		}
		return p, nil
	}}
	h := watchHarness(t, &fakes{}, w, c, Options{QueryLine: gfiLine})
	h.resize(100, 20)
	h.press("4", "R")
	head := lineWith(h.view(), "FOUND")
	row := lineWith(h.view(), "etcd-io/bbolt#1400")
	for _, want := range []string{"NEW", "VERDICT", "ISSUE", "FOUND", "TITLE"} {
		if !strings.Contains(head, want) {
			t.Errorf("Watch header %q lacks %s", head, want)
		}
	}
	if col(head, strings.Index(head, "VERDICT")) != col(row, strings.Index(row, "FREE")) || col(head, strings.Index(head, "NEW")) != col(row, strings.Index(row, "new")) {
		t.Errorf("Watch header does not line up:\n%s\n%s", head, row)
	}
}
