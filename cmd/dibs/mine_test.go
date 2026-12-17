// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/mine"
)

// fakeMineGitHub serves one failing-CI PR, one approved PR, and one review request.
type fakeMineGitHub struct {
	ownStatus int
	own       []github.Issue
	asked     []github.Issue
}

func (f *fakeMineGitHub) use(t *testing.T) {
	t.Helper()
	now := time.Now()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/search/issues":
			if strings.Contains(r.URL.Query().Get("q"), "review-requested:") {
				_ = json.NewEncoder(w).Encode(github.SearchResult{TotalCount: len(f.asked), Items: f.asked})
				return
			}
			if f.ownStatus != 0 {
				http.Error(w, `{"message":"boom"}`, f.ownStatus)
				return
			}
			_ = json.NewEncoder(w).Encode(github.SearchResult{TotalCount: len(f.own), Items: f.own})
		case strings.HasSuffix(p, "/pulls/1"), strings.HasSuffix(p, "/pulls/2"):
			n := p[len(p)-1:]
			fmt.Fprintf(w, `{"number":%s,"user":{"login":"alice"},"mergeable_state":"clean","created_at":%q,"head":{"sha":"sha%s"}}`,
				n, now.Add(-5*24*time.Hour).Format(time.RFC3339), n)
		case strings.HasSuffix(p, "/commits/sha1/check-runs"):
			fmt.Fprint(w, `{"check_runs":[{"name":"DCO","status":"completed","conclusion":"failure"}]}`)
		case strings.HasSuffix(p, "/check-runs"):
			fmt.Fprint(w, `{"check_runs":[]}`)
		case strings.HasSuffix(p, "/status"):
			fmt.Fprint(w, `{"statuses":[]}`)
		case strings.HasSuffix(p, "/pulls/2/commits"):
			fmt.Fprintf(w, `[{"author":{"login":"alice"},"commit":{"committer":{"date":%q}}}]`, now.Add(-3*24*time.Hour).Format(time.RFC3339))
		case strings.HasSuffix(p, "/pulls/2/reviews"):
			fmt.Fprintf(w, `[{"user":{"login":"bob"},"state":"APPROVED","submitted_at":%q}]`, now.Add(-4*24*time.Hour).Format(time.RFC3339))
		default: // reviews, comments, review comments, commits of PR 1: empty
			fmt.Fprint(w, `[]`)
		}
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	old := findNewClient
	findNewClient = func() *github.Client { return c }
	t.Cleanup(func() { findNewClient = old })
}

func mineIssue(repo string, n int, title, author string, updated time.Duration) github.Issue {
	return github.Issue{
		Number: n, Title: title, User: github.User{Login: author}, UpdatedAt: time.Now().Add(-updated),
		HTMLURL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, n),
	}
}

func standardMine() *fakeMineGitHub {
	return &fakeMineGitHub{
		own: []github.Issue{
			mineIssue("o/r", 2, "approved\nthing", "alice", time.Hour),
			mineIssue("o/r", 1, "fix freelist leak", "alice", time.Hour),
		},
		asked: []github.Issue{mineIssue("org/repo", 5, "add retries", "bob", 50*time.Hour)},
	}
}

func TestRunMineTable(t *testing.T) {
	standardMine().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v\n%s", err, errOut.String())
	}
	got := out.String()
	for _, want := range []string{
		"alice · 2 open PRs · 1 on you · 1 review requested from you\n",
		"\nON YOU\n  o/r#1  fix freelist leak  CI failing: DCO  5d\n",
		"\nWAITING ON OTHERS\n  o/r#2  approved thing  approved — waiting to merge  4d\n",
		"\nREVIEW REQUESTED FROM YOU\n  org/repo#5  add retries  by @bob  updated 2d ago\n",
	} {
		if !strings.Contains(squeeze(got), want) {
			t.Errorf("output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "COULD NOT INSPECT") || strings.Contains(got, "note:") {
		t.Errorf("unexpected sections:\n%s", got)
	}
}

var columnGap = regexp.MustCompile(`(\S) {2,}`)

// squeeze collapses column padding to two spaces so assertions don't depend on widths.
func squeeze(s string) string { return columnGap.ReplaceAllString(s, "$1  ") }

func TestRunMineTableAlignsColumnsAcrossSections(t *testing.T) {
	standardMine().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var cols []int
	for _, title := range []string{"fix freelist leak", "approved thing", "add retries"} {
		for _, l := range strings.Split(out.String(), "\n") {
			if i := strings.Index(l, title); i >= 0 {
				cols = append(cols, i)
			}
		}
	}
	if len(cols) != 3 || cols[0] != cols[1] || cols[1] != cols[2] {
		t.Errorf("title columns %v differ across sections:\n%s", cols, out.String())
	}
}

func TestRunMinePingMarker(t *testing.T) {
	f := &fakeMineGitHub{own: []github.Issue{mineIssue("o/r", 2, "t", "alice", time.Hour)}}
	f.use(t)
	// PR 2 was approved 4d ago: no nudge yet.
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "ping?") {
		t.Errorf("unexpected ping marker:\n%s", out.String())
	}
	var buf bytes.Buffer
	printMine(&buf, mine.Report{User: "alice", Mine: []mine.PR{{
		Repo: "o/r", Number: 3, Title: "t",
		Status: mine.Status{On: "reviewers", Reason: "review requested from @x", Since: time.Now().Add(-12 * 24 * time.Hour), Nudge: true},
	}}}, time.Now())
	if !strings.Contains(buf.String(), "12d  ← ping?") {
		t.Errorf("missing ping marker:\n%s", buf.String())
	}
}

func TestPrintMineTruncatesAndFlattensTitles(t *testing.T) {
	now := time.Now()
	long := strings.Repeat("x", 60)
	var buf bytes.Buffer
	printMine(&buf, mine.Report{User: "alice", Mine: []mine.PR{
		{Repo: "o/r", Number: 1, Title: "two\n\tlines  here", Status: mine.Status{On: "you", Reason: "r", Since: now}},
		{Repo: "o/r", Number: 2, Title: long, Status: mine.Status{On: "you", Reason: "r", Since: now}},
	}}, now)
	out := buf.String()
	if !strings.Contains(out, "two lines here") {
		t.Errorf("title not flattened:\n%s", out)
	}
	if want := strings.Repeat("x", 49) + "…"; !strings.Contains(out, want) || strings.Contains(out, strings.Repeat("x", 50)) {
		t.Errorf("title not truncated to 50 runes:\n%s", out)
	}
}

func TestPrintMineUnknownSectionAndNotes(t *testing.T) {
	now := time.Now()
	var buf bytes.Buffer
	printMine(&buf, mine.Report{User: "alice",
		Mine:  []mine.PR{{Repo: "o/r", Number: 9, Title: "t", Status: mine.Status{On: "unknown", Reason: "lookup failed: boom"}}},
		Notes: []string{"1 PRs could not be inspected"},
	}, now)
	out := buf.String()
	if !strings.Contains(out, "COULD NOT INSPECT\n  o/r#9") || !strings.Contains(out, "lookup failed: boom") {
		t.Errorf("missing unknown section:\n%s", out)
	}
	if strings.Contains(out, "ON YOU") || strings.Contains(out, "WAITING ON OTHERS") || strings.Contains(out, "REVIEW REQUESTED") {
		t.Errorf("empty sections not omitted:\n%s", out)
	}
	if !strings.HasSuffix(out, "\nnote: 1 PRs could not be inspected\n") {
		t.Errorf("missing note:\n%s", out)
	}
}

func TestPrintMineSectionOrder(t *testing.T) {
	now := time.Now()
	you := mine.Status{On: mine.OnYou, Reason: "r", Since: now}
	var buf bytes.Buffer
	printMine(&buf, mine.Report{User: "alice",
		Mine: []mine.PR{
			{Repo: "o/r", Number: 1, Title: "t", Status: you},
			{Repo: "o/r", Number: 2, Title: "t", Status: mine.Status{On: mine.OnMaintainers, Reason: "r", Since: now}},
			{Repo: "o/r", Number: 3, Title: "t", Status: mine.Status{On: mine.OnUnknown, Reason: "lookup failed: x"}},
		},
		ReviewRequested: []mine.ReviewRequest{{Repo: "a/b", Number: 4, Title: "t", Author: "bob", Updated: now}},
	}, now)
	out, last := buf.String(), -1
	for _, h := range []string{"ON YOU", "WAITING ON OTHERS", "REVIEW REQUESTED FROM YOU", "COULD NOT INSPECT"} {
		i := strings.Index(out, h)
		if i <= last {
			t.Fatalf("section %q out of order:\n%s", h, out)
		}
		last = i
	}
	if i := strings.LastIndex(out, "o/r#3"); i < strings.Index(out, "COULD NOT INSPECT") {
		t.Errorf("unknown PR printed outside its section:\n%s", out)
	}
	if strings.Index(out, "a/b#4") > strings.Index(out, "COULD NOT INSPECT") {
		t.Errorf("review request printed after the unknown section:\n%s", out)
	}
}

func TestPrintMineSingularHeader(t *testing.T) {
	var buf bytes.Buffer
	printMine(&buf, mine.Report{User: "alice", Mine: []mine.PR{{Repo: "o/r", Number: 1, Title: "t", Status: mine.Status{On: "you", Reason: "r", Since: time.Now()}}}}, time.Now())
	if !strings.HasPrefix(buf.String(), "alice · 1 open PR · 1 on you\n") {
		t.Errorf("header:\n%s", buf.String())
	}
}

func TestRunMineEmpty(t *testing.T) {
	(&fakeMineGitHub{}).use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if out.String() != "No open PRs by alice.\n" {
		t.Errorf("output = %q", out.String())
	}
}

func TestPrintMineEmptyWithNotes(t *testing.T) {
	var buf bytes.Buffer
	printMine(&buf, mine.Report{User: "alice", Notes: []string{"review requests unavailable: boom"}}, time.Now())
	if buf.String() != "No open PRs by alice.\n\nnote: review requests unavailable: boom\n" {
		t.Errorf("output = %q", buf.String())
	}
}

func TestRunMineOnlyReviewRequests(t *testing.T) {
	(&fakeMineGitHub{asked: []github.Issue{mineIssue("org/repo", 5, "add retries", "bob", time.Hour)}}).use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "No open PRs") || !strings.Contains(out.String(), "REVIEW REQUESTED FROM YOU") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestRunMineJSON(t *testing.T) {
	standardMine().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "--user", "alice", "--json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "\n  \"user\": \"alice\"") {
		t.Errorf("JSON not indented:\n%s", out.String())
	}
	var rep mine.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Mine) != 2 || len(rep.ReviewRequested) != 1 || rep.Mine[0].Status.On != "you" {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunMineUsageErrors(t *testing.T) {
	for _, args := range [][]string{{"mine", "extra"}, {"mine", "--user", "alice", "extra"}, {"mine", "--bogus"}} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%v) = %v, want usage error", args, err)
		}
		if len(args) == 2 && args[1] == "extra" && !strings.Contains(errOut.String(), "dibs mine") {
			t.Errorf("usage not printed: %q", errOut.String())
		}
	}
}

func TestRunMineHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"mine", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("err = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"dibs mine", "-user", "-limit", "-json"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("help missing %q:\n%s", want, errOut.String())
		}
	}
}

func TestRunMineErrorsAreRuntimeErrors(t *testing.T) {
	(&fakeMineGitHub{ownStatus: 500}).use(t)
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"mine", "--user", "alice"}, &out, &errOut)
	if err == nil || errors.Is(err, errUsage) {
		t.Errorf("err = %v, want a non-usage error (exit 1)", err)
	}
	err = run(context.Background(), []string{"mine", "--user", "bad user"}, &out, &errOut)
	if err == nil || errors.Is(err, errUsage) {
		t.Errorf("invalid user err = %v", err)
	}
}

func TestAge(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		45 * time.Minute: "45m", 59 * time.Minute: "59m", time.Hour: "1h", 3 * time.Hour: "3h",
		23*time.Hour + 59*time.Minute: "23h", 24 * time.Hour: "1d", 12 * 24 * time.Hour: "12d", -time.Minute: "0m",
	} {
		if got := age(now, now.Add(-d)); got != want {
			t.Errorf("age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestMainUsageListsMine(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"help"}, &out, &out); err != nil || !strings.Contains(out.String(), "mine") {
		t.Errorf("usage lacks mine: %v\n%s", err, out.String())
	}
}
