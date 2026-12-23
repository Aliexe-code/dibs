// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
)

// fakeFindGitHub serves search and comments for runFind tests.
type fakeFindGitHub struct {
	mu           sync.Mutex
	requests     int
	queries      []string
	items        []github.Issue
	comments     map[string][]github.Comment // key "owner/repo#n"
	searchStatus int                         // non-zero: /search/issues fails with this HTTP status
	timelineFail map[string]int              // key "owner/repo#n": timeline always fails with this HTTP status
}

func (f *fakeFindGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.requests++
		f.mu.Unlock()
		switch {
		case r.URL.Path == "/search/issues":
			f.mu.Lock()
			f.queries = append(f.queries, r.URL.Query().Get("q"))
			status := f.searchStatus
			f.mu.Unlock()
			if status != 0 {
				http.Error(w, `{"message":"Validation Failed"}`, status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(github.SearchResult{TotalCount: len(f.items), Items: f.items})
		case strings.HasSuffix(r.URL.Path, "/timeline"):
			if status := f.timelineFail[findKey(r.URL.Path)]; status != 0 {
				http.Error(w, `{"message":"Server Error"}`, status)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]github.TimelineEvent{})
		case strings.HasSuffix(r.URL.Path, "/comments"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(f.comments[findKey(r.URL.Path)])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	return c
}

func findKey(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/") // repos, o, r, issues, 1, comments
	if len(parts) != 6 {
		return path
	}
	return parts[1] + "/" + parts[2] + "#" + parts[4]
}

func (f *fakeFindGitHub) use(t *testing.T) {
	t.Helper()
	client := f.client(t)
	old := newClient
	newClient = func() *github.Client { return client }
	t.Cleanup(func() { newClient = old })
}

func cliIssue(repo string, number int, title string, createdAgo time.Duration) github.Issue {
	return github.Issue{
		Number:    number,
		Title:     title,
		State:     "open",
		HTMLURL:   "https://github.com/" + repo + "/issues/" + strconv.Itoa(number),
		User:      github.User{Login: "reporter", Type: "User"},
		CreatedAt: time.Now().Add(-createdAgo),
		UpdatedAt: time.Now().Add(-createdAgo),
	}
}

func cliComment(login, body string, ago time.Duration) github.Comment {
	return github.Comment{
		User:      github.User{Login: login, Type: "User"},
		Body:      body,
		CreatedAt: time.Now().Add(-ago),
	}
}

func TestRunFindNoScopes(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find"}, &out, &errOut); !errors.Is(err, errUsage) {
		t.Errorf("run(find) = %v, want usage error", err)
	}
}

func TestRunFindBadStaleDays(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--stale-days", "0", "o/r"}, &out, &errOut); !errors.Is(err, errUsage) {
		t.Errorf("run(find --stale-days 0 o/r) = %v, want usage error", err)
	}
}

func TestRunFindHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run(find -h) = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"dibs find", "-label", "-free-only"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("find -h output missing %q:\n%s", want, errOut.String())
		}
	}
}

func TestRunFindBadScopeBeforeNetwork(t *testing.T) {
	fake := &fakeFindGitHub{}
	fake.use(t)
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"find", "a/b/c"}, &out, &errOut)
	if err == nil {
		t.Fatal("run(find a/b/c): want error, got nil")
	}
	if errors.Is(err, flag.ErrHelp) {
		t.Error("bad scope should not be ErrHelp")
	}
	if !strings.Contains(err.Error(), "a/b/c") {
		t.Errorf("error = %q, want it to mention a/b/c", err.Error())
	}
	fake.mu.Lock()
	n := fake.requests
	fake.mu.Unlock()
	if n != 0 {
		t.Errorf("requests = %d, want 0 (bad scope must fail before any network)", n)
	}
}

func TestRunFindTableOutput(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{
			cliIssue("o/r", 1, "Panic in Open", 72*time.Hour),
			cliIssue("o/r", 2, "Assigned bug", 72*time.Hour),
			cliIssue("o/r", 3, "Claimed in a comment", 50*24*time.Hour),
		},
		comments: map[string][]github.Comment{
			"o/r#3": {cliComment("carol", "I'll take this", 40*24*time.Hour)},
		},
	}
	fake.items[0].Comments = 28 // total count from search, not the 3 recent comments
	fake.items[0].Labels = []github.Label{{Name: "sig/node"}, {Name: "area/storage"}, {Name: "kind/bug"}, {Name: "good-first-issue"}}
	fake.items[1].Assignees = []github.User{{Login: "bob", Type: "User"}}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(find o/r): %v (stderr: %s)", err, errOut.String())
	}
	s := out.String()
	if line := lineContaining(s, "o/r#1"); !strings.Contains(line, " 28 ") {
		t.Errorf("COMMENTS for o/r#1 should be the total 28, got line %q", line)
	}
	for _, want := range []string{
		"VERDICT", "ISSUE", "OPENED", "ACTIVE", "COMMENTS", "LABELS", "TITLE",
		"FREE", "o/r#1", "Panic in Open", "3d ago",
		"  https://github.com/o/r/issues/1\n",
		"o/r#3", "Claimed in a comment",
		"  https://github.com/o/r/issues/3  (claim comment 40d ago)\n",
		"scanned 3 issues · kept 2 · dropped: CLAIMED 1 · errors 0",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	if got := strings.Fields(strings.SplitN(s, "\n", 2)[0]); strings.Join(got, " ") != "VERDICT ISSUE OPENED ACTIVE COMMENTS LABELS TITLE" {
		t.Errorf("header = %q, want VERDICT ISSUE OPENED ACTIVE COMMENTS LABELS TITLE", got)
	}
	if line := lineContaining(s, "o/r#1"); !strings.Contains(line, "  good-first-issue, kind/bug +2  Panic in Open") {
		t.Errorf("LABELS should list the useful labels first and count the rest, got line %q", line)
	}
	if line := lineContaining(s, "o/r#3"); !strings.Contains(line, "  -  ") {
		t.Errorf("an issue without labels should show -, got line %q", line)
	}
	if line := lineContaining(s, "o/r#1"); !strings.Contains(line, "3d ago new") {
		t.Errorf("o/r#1 was opened 3 days ago and should be marked new, got line %q", line)
	}
	if line := lineContaining(s, "o/r#3"); strings.Contains(line, " new ") || !strings.HasPrefix(line, "FREE") {
		t.Errorf("o/r#3 was opened 50 days ago: FREE, not new; got line %q", line)
	}
	if strings.Contains(s, "Assigned bug") {
		t.Errorf("output should hide the assigned issue:\n%s", s)
	}
	if strings.Index(s, "o/r#1") > strings.Index(s, "o/r#3") {
		t.Errorf("newest opened should come first:\n%s", s)
	}
}

func TestRunFindJSONOutput(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{cliIssue("o/r", 1, "Panic in Open", 72*time.Hour)},
	}
	fake.items[0].Labels = []github.Label{{Name: "sig/node"}, {Name: "bug"}}
	fake.use(t)
	var out, errOut bytes.Buffer
	args := []string{"find", "--json", "--label", "help wanted", "--label", "good first issue", "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(find --json ...): %v (stderr: %s)", err, errOut.String())
	}
	var res find.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode JSON output: %v\n%s", err, out.String())
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Verdict != check.Free || res.Candidates[0].Repo != "o/r" || res.Candidates[0].Number != 1 {
		t.Errorf("Candidates = %+v, want FREE o/r#1", res.Candidates)
	}
	if got := res.Candidates[0].Labels; len(got) != 2 || got[0] != "sig/node" || got[1] != "bug" {
		t.Errorf("JSON labels = %q, want them all in GitHub's order", got)
	}
	if res.Scanned != 1 || res.Errors != 0 {
		t.Errorf("Scanned/Errors = %d/%d, want 1/0", res.Scanned, res.Errors)
	}
	wantQ := `repo:o/r is:issue is:open no:assignee -linked:pr label:"help wanted","good first issue" sort:created-desc`
	fake.mu.Lock()
	got := append([]string(nil), fake.queries...)
	fake.mu.Unlock()
	if len(got) != 1 || got[0] != wantQ {
		t.Errorf("queries = %v, want [%q]", got, wantQ)
	}
}

// --free-only is a no-op kept for old scripts: the output is the same with or without it.
func TestRunFindFreeOnlyFlagIsANoOp(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{
			cliIssue("o/r", 1, "Free bug", 72*time.Hour),
			cliIssue("o/r", 2, "Claimed in a comment", 50*24*time.Hour),
		},
		comments: map[string][]github.Comment{
			"o/r#2": {cliComment("carol", "I'll take this", 40*24*time.Hour)},
		},
	}
	fake.use(t)
	var with, without, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--free-only", "o/r"}, &with, &errOut); err != nil {
		t.Fatalf("run(find --free-only o/r): %v (stderr: %s)", err, errOut.String())
	}
	if err := run(context.Background(), []string{"find", "o/r"}, &without, &errOut); err != nil {
		t.Fatalf("run(find o/r): %v", err)
	}
	if with.String() != without.String() || !strings.Contains(with.String(), "scanned 2 issues · kept 2 · dropped: none · errors 0") {
		t.Errorf("--free-only changed the output:\n%s\nvs\n%s", with.String(), without.String())
	}
}

func TestRunFindAcceptsRepoURL(t *testing.T) {
	fake := &fakeFindGitHub{items: []github.Issue{cliIssue("o/r", 1, "Free bug", 72*time.Hour)}}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "https://github.com/o/r/"}, &out, &errOut); err != nil {
		t.Fatalf("run(find URL): %v (stderr: %s)", err, errOut.String())
	}
	fake.mu.Lock()
	got := append([]string(nil), fake.queries...)
	fake.mu.Unlock()
	if len(got) != 1 || !strings.HasPrefix(got[0], "repo:o/r ") || !strings.Contains(out.String(), "o/r#1") {
		t.Errorf("queries = %v, out:\n%s", got, out.String())
	}
}

func TestRunFindTextDaysLimitFlags(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{
			cliIssue("o/r", 1, "First bug", 24*time.Hour),
			cliIssue("o/r", 2, "Second bug", 48*time.Hour),
		},
	}
	fake.use(t)
	var out, errOut bytes.Buffer
	args := []string{"find", "o/r", "--text", "panic crash", "--days", "30", "--limit", "1"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(find ...): %v (stderr: %s)", err, errOut.String())
	}
	s := out.String()
	if !strings.Contains(s, "scanned 2 issues · kept 2 (showing 1) · dropped: none · errors 0") {
		t.Errorf("output missing footer:\n%s", s)
	}
	fake.mu.Lock()
	got := append([]string(nil), fake.queries...)
	fake.mu.Unlock()
	if len(got) != 1 || !strings.Contains(got[0], "updated:>=") || !strings.HasSuffix(got[0], "panic crash") {
		t.Errorf("queries = %v, want updated:>=... ending in text", got)
	}
}

func lineContaining(s, sub string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			return l
		}
	}
	return ""
}

func TestProgressLine(t *testing.T) {
	tests := []struct {
		p    find.Progress
		want string
	}{
		{find.Progress{Scopes: 3, ScopesDone: 2, Total: 120, Checked: 37, Requests: 85},
			"searched 2/3 scopes · checked 37/120 issues · 85 requests"},
		{find.Progress{Scopes: 1, ScopesDone: 1, Total: 0, Checked: 0, Requests: 1},
			"searched 1/1 scopes · checked 0/0 issues · 1 requests"},
		{find.Progress{Total: 2, Checked: 1, Requests: 4},
			"checked 1/2 issues · 4 requests"},
	}
	for _, tt := range tests {
		if got := progressLine(tt.p); got != tt.want {
			t.Errorf("progressLine(%+v) = %q, want %q", tt.p, got, tt.want)
		}
	}
}

func TestRunFindNoProgressWhenStderrIsNotATerminal(t *testing.T) {
	fake := &fakeFindGitHub{items: []github.Issue{cliIssue("o/r", 1, "Bug", 72*time.Hour)}}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want nothing when it is not a terminal", errOut.String())
	}
}

func TestRunFindProgressOnTerminal(t *testing.T) {
	fake := &fakeFindGitHub{items: []github.Issue{
		cliIssue("o/r", 1, "Bug", 72*time.Hour),
		cliIssue("o/r", 2, "Other bug", 72*time.Hour),
	}}
	fake.use(t)
	old := findIsTerminal
	findIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { findIsTerminal = old })

	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	got := errOut.String()
	for _, want := range []string{"\r\x1b[Ksearched 1/1 scopes", "checked 2/2 issues"} {
		if !strings.Contains(got, want) {
			t.Errorf("stderr = %q, missing %q", got, want)
		}
	}
	if !strings.HasSuffix(got, "\r\x1b[K") {
		t.Errorf("stderr = %q, want the progress line cleared at the end", got)
	}
	if strings.Contains(out.String(), "\x1b") {
		t.Errorf("stdout must not carry progress escapes: %q", out.String())
	}
}

func TestRunFindFailedList(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{
			cliIssue("o/r", 1, "Good bug", 72*time.Hour),
			cliIssue("o/r", 12, "Broken one", 72*time.Hour),
		},
		timelineFail: map[string]int{"o/r#12": http.StatusBadGateway},
	}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--retry-failed", "0", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	s := out.String()
	i := strings.Index(s, "errors 1\nfailed:\n  o/r#12  ")
	if i < 0 || !strings.Contains(s[i:], "502") {
		t.Errorf("output lacks the failed list after the summary:\n%s", s)
	}
}

func TestRunFindFailedReasonTruncated(t *testing.T) {
	long := strings.Repeat("x", 200)
	var buf bytes.Buffer
	printFind(&buf, find.Result{Failed: []find.FailedIssue{{Repo: "o/r", Number: 3, Err: long}}, Errors: 1}, time.Now())
	line := lineContaining(buf.String(), "o/r#3")
	if want := "  o/r#3  " + strings.Repeat("x", 79) + "…"; line != want {
		t.Errorf("failed line = %q, want %q", line, want)
	}
}

func TestRunFindRetryFailedFlag(t *testing.T) {
	fake := &fakeFindGitHub{
		items:        []github.Issue{cliIssue("o/r", 1, "Broken one", 72*time.Hour)},
		timelineFail: map[string]int{"o/r#1": http.StatusBadGateway},
	}
	fake.use(t)
	oldSleep := findSleep
	findSleep = func(context.Context, time.Duration) error { return nil }
	t.Cleanup(func() { findSleep = oldSleep })
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--retry-failed", "1", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	fake.mu.Lock()
	n := fake.requests
	fake.mu.Unlock()
	if n != 1+2 { // search, timeline, retried timeline
		t.Errorf("requests = %d, want 3 (search + 2 timeline attempts)", n)
	}
}

func TestRunFindJSONIncludesFailed(t *testing.T) {
	fake := &fakeFindGitHub{
		items:        []github.Issue{cliIssue("o/r", 1, "Broken one", 72*time.Hour)},
		timelineFail: map[string]int{"o/r#1": http.StatusNotFound},
	}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--json", "--retry-failed", "0", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	var res find.Result
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(res.Failed) != 1 || res.Failed[0].Number != 1 || res.Failed[0].Repo != "o/r" || res.Failed[0].Err == "" {
		t.Errorf("Failed = %+v, want o/r#1 with a reason", res.Failed)
	}
}

func TestRunFindMaxRequestsPartial(t *testing.T) {
	items := make([]github.Issue, 8)
	for i := range items {
		items[i] = cliIssue("o/r", i+1, "Bug", 72*time.Hour)
	}
	fake := &fakeFindGitHub{items: items}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--max-requests", "3", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out.String(), "partial: request budget reached (") {
		t.Errorf("output lacks the partial note:\n%s", out.String())
	}
}

func TestRunFindNegativeFlagsAreUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"find", "--retry-failed", "-1", "o/r"},
		{"find", "--max-requests", "-1", "o/r"},
	} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%v) = %v, want usage error", args, err)
		}
	}
}
