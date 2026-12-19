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
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/config"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/tui"
)

// tempConfig points the config path at a file in a fresh temp dir, so no test
// reads or writes the real one, and returns the store for that path.
func tempConfig(t *testing.T) config.Store {
	t.Helper()
	old := configPath
	path := filepath.Join(t.TempDir(), "dibs", "config.json")
	configPath = func() (string, error) { return path, nil }
	t.Cleanup(func() { configPath = old })
	return config.Store{Path: path}
}

func TestTUIRefusesNonTerminal(t *testing.T) {
	tempConfig(t)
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
	tempConfig(t)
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

func TestTUIWithoutScopesWiresEverything(t *testing.T) {
	src, opts := captureTUI(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"tui", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if opts.User != "alice" || opts.QueryLine != "" || opts.StartOnFind {
		t.Errorf("opts = %+v", *opts)
	}
	if src.Mine == nil || src.Find == nil || src.RetryFind == nil || src.Check == nil || src.Rules == nil || src.Health == nil ||
		src.ParseQuery == nil || src.Searches == nil || src.OpenURL == nil || src.Now == nil {
		t.Errorf("every source must be wired: %+v", *src)
	}
}

func TestTUIScopesAndFindFlags(t *testing.T) {
	_, opts := captureTUI(t)
	var out, errOut bytes.Buffer
	// Flags and scopes may be interspersed, as with dibs find.
	args := []string{"tui", "org:etcd-io", "--label", "good first issue", "--label", "help wanted", "prometheus/prometheus", "--days", "14", "--free-only", "--text", "lease"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	q, err := parseQueryLine(opts.QueryLine, 20)
	if err != nil {
		t.Fatalf("QueryLine %q does not parse: %v", opts.QueryLine, err)
	}
	if want := []string{"org:etcd-io", "prometheus/prometheus"}; !reflect.DeepEqual(q.Scopes, want) || q.Days != 14 || q.Text != "lease" || len(q.Labels) != 2 || q.Want != nil {
		t.Errorf("QueryLine %q parsed to %+v", opts.QueryLine, q)
	}
	want := `org:etcd-io prometheus/prometheus --label "good first issue" --label "help wanted" --text lease --days 14` // --free-only is a no-op and is dropped
	if !opts.StartOnFind {
		t.Error("a search on the command line should open the Find tab")
	}
	if opts.QueryLine != want {
		t.Errorf("QueryLine = %q, want %q", opts.QueryLine, want)
	}

	for _, args := range [][]string{{"tui", "--nope"}, {"tui", "--stale-days", "0", "o/r"}, {"tui", "--limit", "0", "o/r"}} {
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v, want errUsage", args, err)
		}
	}
	if err := run(context.Background(), []string{"tui", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: err = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"Usage: dibs tui", "-label", "-user", "-search", `dibs tui org:etcd-io --label "good first issue"`, "config.json", "ctrl+d"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("-h output lacks %q:\n%s", want, errOut.String())
		}
	}
}

func TestTUISearchRunsASavedSearch(t *testing.T) {
	_, opts := captureTUI(t)
	store := tempConfig(t)
	cfg := config.Config{Searches: []config.Search{{Name: "gfi", Query: `org:etcd-io --label "good first issue"`}, {Name: "prom", Query: "prometheus/prometheus"}}}
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"tui", "--search", "prom"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if opts.QueryLine != "prometheus/prometheus" || !opts.StartOnFind {
		t.Errorf("QueryLine = %q", opts.QueryLine)
	}
}

func TestTUISearchErrors(t *testing.T) {
	captureTUI(t)
	store := tempConfig(t)
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"tui", "--search", "x"}, &out, &errOut)
	if err == nil || err.Error() != `no saved search "x" (no saved searches yet)` {
		t.Errorf("empty config: err = %v", err)
	}
	if err := store.Save(config.Config{Searches: []config.Search{{Name: "a", Query: "o/r"}, {Name: "b", Query: "o/s"}}}); err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"tui", "--search", "x"}, &out, &errOut)
	if err == nil || err.Error() != `no saved search "x" (saved: a, b)` {
		t.Errorf("unknown name: err = %v", err)
	}
	if err := os.WriteFile(store.Path, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"tui", "--search", "a"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), store.Path) {
		t.Errorf("corrupt file: err = %v, want it to name %s", err, store.Path)
	}
	errOut.Reset()
	err = run(context.Background(), []string{"tui", "--search", "a", "o/r"}, &out, &errOut)
	if !errors.Is(err, errUsage) || !strings.Contains(errOut.String(), "give scopes or --search, not both") {
		t.Errorf("--search with scopes: err = %v, stderr = %q", err, errOut.String())
	}
}

func TestTUIWithoutConfigDirectoryHasNoStore(t *testing.T) {
	src, _ := captureTUI(t)
	configPath = func() (string, error) { return "", errors.New("no home") }
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"tui"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if src.Searches != nil {
		t.Error("Searches must be nil (an interface holding nil would crash) when there is no config directory")
	}
	err := run(context.Background(), []string{"tui", "--search", "a"}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "no config directory") {
		t.Errorf("--search without a store: err = %v", err)
	}
}

func TestTUIParseQueryUsesTheLimitFlag(t *testing.T) {
	src, _ := captureTUI(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"tui", "--limit", "7", "--stale-days", "9"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	q, err := src.ParseQuery("o/r")
	if err != nil || q.Limit != 7 {
		t.Errorf("ParseQuery = %+v, %v; want Limit 7", q, err)
	}
	if q, err := src.ParseQuery("o/r --limit 3"); err != nil || q.Limit != 3 {
		t.Errorf("ParseQuery with --limit = %+v, %v", q, err)
	}
	if _, err := src.ParseQuery("--nope"); err == nil {
		t.Error("ParseQuery accepted a bad line")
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

	src := tuiSources("alice", 5, 21*24*time.Hour, 0, nil, false)
	ctx := context.Background()
	q := find.Query{Scopes: []string{"o/r"}, Labels: []string{"good first issue"}, StaleAfter: 21 * 24 * time.Hour, Limit: 5}

	if rep, err := src.Mine(ctx); err != nil || rep.User != "alice" {
		t.Errorf("Mine = %+v, %v", rep, err)
	}
	if src.MinePR == nil {
		t.Error("MinePR is not wired: opening a PR would show only the summary")
	}
	var last find.Progress
	res, err := src.Find(ctx, q, func(p find.Progress) { last = p })
	if err != nil || len(res.Candidates) != 1 || res.Candidates[0].Number != 7 {
		t.Fatalf("Find = %+v, %v", res, err)
	}
	if last.Scopes != 1 || last.Checked != 1 || last.Total != 1 {
		t.Errorf("Find progress = %+v, want it forwarded to the UI", last)
	}
	mu.Lock()
	searchesAfterFind := len(searches)
	mu.Unlock()
	if again, err := src.RetryFind(ctx, q, res, func(find.Progress) {}); err != nil || len(again.Candidates) != 1 {
		t.Errorf("RetryFind = %+v, %v", again, err)
	}
	mu.Lock()
	if len(searches) != searchesAfterFind {
		t.Errorf("RetryFind searched again: %q", searches)
	}
	mu.Unlock()
	if rep, err := src.Check(ctx, github.IssueRef{Repo: "o/r", Number: 5}, 0); err != nil || rep.Number != 5 || rep.Verdict != check.Free {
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

// TestTUICheckUsesTheStaleDaysFlagUnlessTheSearchSaysOtherwise checks an issue
// assigned 10 days ago: the assignment is stale after 5 days, not after 21. It
// is CLAIMED either way.
func TestTUICheckUsesTheStaleDaysFlagUnlessTheSearchSaysOtherwise(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch p := r.URL.Path; {
		case p == "/repos/o/r/issues/5":
			_ = json.NewEncoder(w).Encode(github.Issue{
				Number: 5, Title: "an issue", State: "open", HTMLURL: "https://github.com/o/r/issues/5",
				User: github.User{Login: "reporter", Type: "User"}, CreatedAt: time.Now().Add(-30 * 24 * time.Hour), UpdatedAt: time.Now().Add(-10 * 24 * time.Hour),
				Assignees: []github.User{{Login: "bob", Type: "User"}},
			})
		case p == "/repos/o/r/issues/5/comments":
			_ = json.NewEncoder(w).Encode([]github.Comment{{User: github.User{Login: "bob", Type: "User"}, Body: "I'll take this", CreatedAt: time.Now().Add(-10 * 24 * time.Hour)}})
		default:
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

	ref := github.IssueRef{Repo: "o/r", Number: 5}
	day := 24 * time.Hour
	for _, tc := range []struct {
		flag, arg time.Duration
		stale     bool
	}{
		{5 * day, 0, true},        // the flag applies when the search has no opinion
		{21 * day, 0, false},      // and a long one keeps the assignment fresh
		{21 * day, 5 * day, true}, // the current search wins over the flag
	} {
		rep, err := tuiSources("alice", 20, tc.flag, 0, nil, false).Check(context.Background(), ref, tc.arg)
		if err != nil || rep.Verdict != check.Claimed || len(rep.Claims) != 1 || rep.Claims[0].Stale != tc.stale {
			t.Errorf("flag %v, arg %v: verdict = %v, claims %+v, %v; want CLAIMED, stale %v", tc.flag, tc.arg, rep.Verdict, rep.Claims, err, tc.stale)
		}
	}
}
