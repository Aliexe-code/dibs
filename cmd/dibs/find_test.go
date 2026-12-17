// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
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
	old := findNewClient
	findNewClient = func() *github.Client { return client }
	t.Cleanup(func() { findNewClient = old })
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
			cliIssue("o/r", 2, "Freshly claimed bug", 72*time.Hour),
			cliIssue("o/r", 3, "Stale claimed bug", 50*24*time.Hour),
		},
		comments: map[string][]github.Comment{
			"o/r#2": {cliComment("bob", "I'll take this", 48*time.Hour)},
			"o/r#3": {cliComment("carol", "I'll take this", 40*24*time.Hour)},
		},
	}
	fake.items[0].Comments = 28 // total count from search, not the 3 recent comments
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
		"VERDICT", "ISSUE", "ACTIVE", "COMMENTS", "TITLE",
		"FREE", "o/r#1", "Panic in Open", "3d ago",
		"  https://github.com/o/r/issues/1",
		"STALE-CLAIM", "o/r#3", "Stale claimed bug",
		"  https://github.com/o/r/issues/3",
		"scanned 3 issues · kept 2 · dropped: CLAIMED 1 · errors 0",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "Freshly claimed bug") {
		t.Errorf("output should hide the freshly claimed issue:\n%s", s)
	}
	if strings.Index(s, "FREE") > strings.Index(s, "STALE-CLAIM") {
		t.Errorf("FREE should come before STALE-CLAIM:\n%s", s)
	}
}

func TestRunFindJSONOutput(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{cliIssue("o/r", 1, "Panic in Open", 72*time.Hour)},
	}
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
	if res.Scanned != 1 || res.Errors != 0 {
		t.Errorf("Scanned/Errors = %d/%d, want 1/0", res.Scanned, res.Errors)
	}
	wantQ := `repo:o/r is:issue is:open no:assignee -linked:pr label:"help wanted","good first issue"`
	fake.mu.Lock()
	got := append([]string(nil), fake.queries...)
	fake.mu.Unlock()
	if len(got) != 1 || got[0] != wantQ {
		t.Errorf("queries = %v, want [%q]", got, wantQ)
	}
}

func TestRunFindFreeOnlyFlag(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{
			cliIssue("o/r", 1, "Free bug", 72*time.Hour),
			cliIssue("o/r", 2, "Stale claimed bug", 50*24*time.Hour),
		},
		comments: map[string][]github.Comment{
			"o/r#2": {cliComment("carol", "I'll take this", 40*24*time.Hour)},
		},
	}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"find", "--free-only", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(find --free-only o/r): %v (stderr: %s)", err, errOut.String())
	}
	s := out.String()
	if !strings.Contains(s, "Free bug") || strings.Contains(s, "Stale claimed bug") {
		t.Errorf("--free-only output wrong:\n%s", s)
	}
	wantFooter := "scanned 2 issues · kept 1 · dropped: STALE-CLAIM 1 · errors 0"
	if !strings.Contains(s, wantFooter) {
		t.Errorf("output missing footer %q:\n%s", wantFooter, s)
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
