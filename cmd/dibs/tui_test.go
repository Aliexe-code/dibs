// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/tui"
)

func TestTUIRefusesNonTerminal(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"tui"}, &out, &errOut)
	if !errors.Is(err, errReported) {
		t.Fatalf("err = %v, want errReported (exit 1)", err)
	}
	if got := strings.TrimSpace(errOut.String()); got != "dibs tui needs an interactive terminal" {
		t.Errorf("stderr = %q", got)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
}

// captureTUI replaces the terminal check and the program, and records what runTUI passes on.
func captureTUI(t *testing.T) (*tui.Sources, *tui.Options) {
	t.Helper()
	old, oldRun := tuiIsInteractive, tuiRun
	t.Cleanup(func() { tuiIsInteractive, tuiRun = old, oldRun })
	tuiIsInteractive = func(io.Writer) bool { return true }
	var src tui.Sources
	var opts tui.Options
	tuiRun = func(_ context.Context, s tui.Sources, o tui.Options) error {
		src, opts = s, o
		return nil
	}
	(&fakeMineGitHub{}).use(t)
	return &src, &opts
}

func TestTUIWithoutScopesWiresEverythingButFind(t *testing.T) {
	src, opts := captureTUI(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"tui", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if opts.User != "alice" || opts.FindQuery != "" {
		t.Errorf("opts = %+v", *opts)
	}
	if src.Mine == nil || src.Check == nil || src.Rules == nil || src.Health == nil || src.OpenURL == nil || src.Now == nil {
		t.Errorf("Mine, Check, Rules, Health, OpenURL and Now must be wired: %+v", *src)
	}
	if src.Find != nil || src.RetryFind != nil {
		t.Error("Find and RetryFind must stay nil without a scope, so the tab explains how to start")
	}
}

func TestTUIScopesAndFindFlags(t *testing.T) {
	src, opts := captureTUI(t)
	var out, errOut bytes.Buffer
	// Flags and scopes may be interspersed, as with dibs find.
	args := []string{"tui", "org:etcd-io", "--label", "good first issue", "--label", "help wanted", "prometheus/prometheus", "--days", "14", "--free-only", "--text", "lease"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	want := "org:etcd-io, prometheus/prometheus · good first issue, help wanted · lease · updated in the last 14d · free only"
	if opts.FindQuery != want {
		t.Errorf("FindQuery = %q, want %q", opts.FindQuery, want)
	}
	if src.Find == nil || src.RetryFind == nil {
		t.Error("Find and RetryFind must be wired when there are scopes")
	}

	for _, args := range [][]string{{"tui", "--nope"}, {"tui", "--stale-days", "0", "o/r"}, {"tui", "--limit", "0", "o/r"}} {
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v, want errUsage", args, err)
		}
	}
	if err := run(context.Background(), []string{"tui", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: err = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"Usage: dibs tui", "-label", "-user", `dibs tui org:etcd-io --label "good first issue"`} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("-h output lacks %q:\n%s", want, errOut.String())
		}
	}
}

func TestDescribeQuery(t *testing.T) {
	if got := describeQuery(find.Query{Scopes: []string{"org:etcd-io"}, Labels: []string{"good first issue"}}); got != "org:etcd-io · good first issue" {
		t.Errorf("describeQuery = %q", got)
	}
	if got := describeQuery(find.Query{}); got != "" {
		t.Errorf("describeQuery(empty) = %q", got)
	}
}

// TestTUISourcesCallThroughClientHook runs every wired Source against one fake GitHub.
func TestTUISourcesCallThroughClientHook(t *testing.T) {
	var mu sync.Mutex
	var searches []string
	issue := func(n int) github.Issue {
		return github.Issue{
			Number: n, Title: "an issue", State: "open", HTMLURL: fmt.Sprintf("https://github.com/o/r/issues/%d", n),
			User: github.User{Login: "reporter", Type: "User"}, CreatedAt: time.Now().Add(-48 * time.Hour), UpdatedAt: time.Now().Add(-time.Hour),
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/search/issues":
			q := r.URL.Query().Get("q")
			mu.Lock()
			searches = append(searches, q)
			mu.Unlock()
			items := []github.Issue{}
			if strings.Contains(q, "-linked:pr") { // find's search
				items = append(items, issue(7))
			}
			_ = json.NewEncoder(w).Encode(github.SearchResult{TotalCount: len(items), Items: items})
		case p == "/repos/o/r":
			fmt.Fprintf(w, `{"full_name":"o/r","stargazers_count":5,"pushed_at":%q}`, time.Now().Format(time.RFC3339))
		case p == "/repos/o/r/issues/5":
			_ = json.NewEncoder(w).Encode(issue(5))
		case strings.Contains(p, "/contents/"), strings.HasSuffix(p, "/releases/latest"):
			http.NotFound(w, r)
		default: // timelines, comments, commits, pulls
			fmt.Fprint(w, `[]`)
		}
	}))
	t.Cleanup(srv.Close)
	client := github.New("")
	client.BaseURL = srv.URL
	client.MaxRetries = 0
	old := newClient
	newClient = func() *github.Client { return client }
	t.Cleanup(func() { newClient = old })

	src := tuiSources("alice", find.Query{Scopes: []string{"o/r"}, Labels: []string{"good first issue"}, StaleAfter: 21 * 24 * time.Hour, Limit: 5})
	ctx := context.Background()

	if rep, err := src.Mine(ctx); err != nil || rep.User != "alice" {
		t.Errorf("Mine = %+v, %v", rep, err)
	}
	var last find.Progress
	res, err := src.Find(ctx, func(p find.Progress) { last = p })
	if err != nil || len(res.Candidates) != 1 || res.Candidates[0].Number != 7 {
		t.Fatalf("Find = %+v, %v", res, err)
	}
	if last.Scopes != 1 || last.Checked != 1 || last.Total != 1 {
		t.Errorf("Find progress = %+v, want it forwarded to the UI", last)
	}
	mu.Lock()
	searchesAfterFind := len(searches)
	mu.Unlock()
	if again, err := src.RetryFind(ctx, res); err != nil || len(again.Candidates) != 1 {
		t.Errorf("RetryFind = %+v, %v", again, err)
	}
	mu.Lock()
	if len(searches) != searchesAfterFind {
		t.Errorf("RetryFind searched again: %q", searches)
	}
	mu.Unlock()
	if rep, err := src.Check(ctx, github.IssueRef{Repo: "o/r", Number: 5}); err != nil || rep.Number != 5 || rep.Verdict != check.Free {
		t.Errorf("Check = %+v, %v", rep, err)
	}
	if rep, err := src.Rules(ctx, "o/r"); err != nil || rep.Repo != "o/r" {
		t.Errorf("Rules = %+v, %v", rep, err)
	}
	rep, err := src.Health(ctx, "o/r")
	if err != nil || rep.Repo != "o/r" || rep.WindowDays != 90 {
		t.Errorf("Health = %+v, %v", rep, err)
	}
	mu.Lock()
	defer mu.Unlock()
	var sawLabel bool
	for _, q := range searches {
		sawLabel = sawLabel || strings.Contains(q, `label:"good first issue"`) && strings.Contains(q, "repo:o/r")
	}
	if !sawLabel {
		t.Errorf("Find did not search the scope with the label: %q", searches)
	}
}

func TestOpenURLRejectsNonHTTP(t *testing.T) {
	for _, u := range []string{"--help", "file:///etc/passwd", "javascript:alert(1)", ""} {
		if err := openURL(u); err == nil {
			t.Errorf("openURL(%q) = nil, want an error", u)
		}
	}
}

func TestMainUsageListsTUI(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"help"}, &out, &out); err != nil || !strings.Contains(out.String(), "tui    [flags]") {
		t.Errorf("usage lacks tui: %v\n%s", err, out.String())
	}
}
