// SPDX-License-Identifier: Apache-2.0

package watch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/cache"
	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
)

func findQuery() find.Query { return find.Query{Scopes: []string{"o/r"}} }

var testNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func daysAgo(d int) time.Time { return testNow.AddDate(0, 0, -d) }

func user(login string) github.User { return github.User{Login: login, Type: "User"} }

func issue(repo string, number int, title string, created time.Time) github.Issue {
	return github.Issue{
		Number:    number,
		Title:     title,
		State:     "open",
		HTMLURL:   "https://github.com/" + repo + "/issues/" + strconv.Itoa(number),
		User:      user("reporter"),
		CreatedAt: created,
		UpdatedAt: created,
	}
}

func openPREvent(repo string, number int, author string, updated time.Time) github.TimelineEvent {
	pr := &github.Issue{
		Number:    number,
		Title:     "Fix it",
		State:     "open",
		HTMLURL:   "https://github.com/" + repo + "/pull/" + strconv.Itoa(number),
		User:      user(author),
		CreatedAt: updated,
		UpdatedAt: updated,
		PullRequest: &struct {
			MergedAt *time.Time `json:"merged_at"`
		}{},
	}
	ev := github.TimelineEvent{Event: "cross-referenced"}
	ev.Source = &struct {
		Issue *github.Issue `json:"issue"`
	}{Issue: pr}
	return ev
}

// fakeGitHub is a mutable httptest fake GitHub API. Tests change its data
// between polls (usually from the injected Sleep).
type fakeGitHub struct {
	mu           sync.Mutex
	items        []github.Issue
	searchStatus int                               // non-zero: HTTP status for search
	timelines    map[string][]github.TimelineEvent // key "owner/repo#n"
	comments     map[string][]github.Comment       // key "owner/repo#n"
	queries      []string
	tlStatus     map[string]int // key "owner/repo#n": non-zero HTTP status for its timeline
}

func (f *fakeGitHub) setTimelineStatus(key string, status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tlStatus == nil {
		f.tlStatus = map[string]int{}
	}
	f.tlStatus[key] = status
}

func (f *fakeGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	return f.clientAround(t, nil)
}

// clientAround is client with wrap called before each request is handled, so a
// test can change the world while a poll is in flight.
func (f *fakeGitHub) clientAround(t *testing.T, wrap func()) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if wrap != nil {
			wrap()
		}
		f.handle(w, r)
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	return c
}

func (f *fakeGitHub) setItems(items []github.Issue) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.items = append([]github.Issue(nil), items...)
}

func (f *fakeGitHub) setSearchStatus(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchStatus = status
}

func (f *fakeGitHub) setTimeline(key string, events []github.TimelineEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.timelines == nil {
		f.timelines = map[string][]github.TimelineEvent{}
	}
	if events == nil {
		delete(f.timelines, key)
	} else {
		f.timelines[key] = events
	}
}

func (f *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/search/issues":
		f.mu.Lock()
		f.queries = append(f.queries, r.URL.Query().Get("q"))
		status := f.searchStatus
		items := append([]github.Issue(nil), f.items...)
		f.mu.Unlock()
		if status != 0 {
			http.Error(w, `{"message":"Validation Failed"}`, status)
			return
		}
		writeJSON(w, github.SearchResult{TotalCount: len(items), Items: items})
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/timeline"):
		key := repoNumberKey(r.URL.Path, "/timeline")
		f.mu.Lock()
		events := f.timelines[key]
		status := f.tlStatus[key]
		f.mu.Unlock()
		if status != 0 {
			http.Error(w, `{"message":"Server Error"}`, status)
			return
		}
		if events == nil {
			events = []github.TimelineEvent{}
		}
		writeJSON(w, events)
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/comments"):
		key := repoNumberKey(r.URL.Path, "/comments")
		f.mu.Lock()
		comments := f.comments[key]
		f.mu.Unlock()
		if comments == nil {
			comments = []github.Comment{}
		}
		writeJSON(w, comments)
	default:
		http.NotFound(w, r)
	}
}

func repoNumberKey(path, suffix string) string {
	trimmed := strings.TrimSuffix(strings.TrimPrefix(path, "/repos/"), suffix)
	parts := strings.Split(trimmed, "/") // o, r, issues, 12
	if len(parts) != 4 {
		return trimmed
	}
	return parts[0] + "/" + parts[1] + "#" + parts[3]
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

type stateFile struct {
	Version int               `json:"version"`
	Seen    map[string]string `json:"seen"`
}

func readState(t *testing.T, path string) stateFile {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state %s: %v", path, err)
	}
	var s stateFile
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("decode state %s: %v\n%s", path, err, data)
	}
	return s
}

func fixedNow() time.Time { return testNow }

// Slice 1: first run with no state file records a baseline and emits nothing.
func TestRunFirstRunBaseline(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     1,
		StatePath: statePath,
		Now:       fixedNow,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 0 {
		t.Fatalf("emitted = %+v, want none on first run", emitted)
	}
	s := readState(t, statePath)
	if s.Version != 1 {
		t.Errorf("version = %d, want 1", s.Version)
	}
	wantSeen := map[string]string{
		"https://github.com/o/r/issues/1": "2026-12-17T12:00:00Z",
		"https://github.com/o/r/issues/2": "2026-12-17T12:00:00Z",
	}
	if len(s.Seen) != len(wantSeen) {
		t.Fatalf("seen = %v, want %v", s.Seen, wantSeen)
	}
	for url, want := range wantSeen {
		if s.Seen[url] != want {
			t.Errorf("seen[%q] = %q, want %q", url, s.Seen[url], want)
		}
	}
}

// Slice 2: AnnounceExisting emits on the first run, in find's order.
func TestRunFirstRunAnnounceExisting(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "Older bug", daysAgo(10)),
		issue("o/r", 2, "Newer bug", daysAgo(1)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:            1,
		StatePath:        statePath,
		AnnounceExisting: true,
		Now:              fixedNow,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 2 || emitted[0].Number != 2 || emitted[1].Number != 1 {
		t.Fatalf("emitted = %+v, want [#2 #1] in find order (newest first)", emitted)
	}
	s := readState(t, statePath)
	if len(s.Seen) != 2 {
		t.Fatalf("seen = %v, want 2 entries", s.Seen)
	}
}

// Slice 3: a second poll emits only what is new; Sleep is called once with Interval.
func TestRunSecondPollEmitsOnlyNew(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var sleeps []time.Duration
	sleep := func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		fake.setItems([]github.Issue{
			issue("o/r", 1, "First bug", daysAgo(5)),
			issue("o/r", 2, "Second bug", daysAgo(5)),
			issue("o/r", 3, "Brand new bug", daysAgo(5)),
		})
		return nil
	}

	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Interval:  5 * time.Minute,
		Polls:     2,
		StatePath: statePath,
		Now:       fixedNow,
		Sleep:     sleep,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 1 || emitted[0].Number != 3 {
		t.Fatalf("emitted = %+v, want only #3", emitted)
	}
	if len(sleeps) != 1 || sleeps[0] != 5*time.Minute {
		t.Fatalf("sleeps = %v, want [5m0s]", sleeps)
	}
	s := readState(t, statePath)
	if len(s.Seen) != 3 {
		t.Fatalf("seen = %v, want 3 entries", s.Seen)
	}
}

func TestRunZeroIntervalDefaultsToTenMinutes(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)

	var sleeps []time.Duration
	sleep := func(_ context.Context, d time.Duration) error {
		sleeps = append(sleeps, d)
		return nil
	}
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 2,
		Now:   fixedNow,
		Sleep: sleep,
	}, func(check.Report) {})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(sleeps) != 1 || sleeps[0] != 10*time.Minute {
		t.Fatalf("sleeps = %v, want [10m0s] for Interval 0", sleeps)
	}
}

// Slice 4: state saved by one Run is loaded by the next.
func TestRunPersistedStateAcrossRuns(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	opts := Options{Polls: 1, StatePath: statePath, Now: fixedNow}

	var emitted1 []check.Report
	if err := Run(context.Background(), c, findQuery(), opts, func(rep check.Report) { emitted1 = append(emitted1, rep) }); err != nil {
		t.Fatalf("Run 1: %v", err)
	}
	if len(emitted1) != 0 {
		t.Fatalf("run 1 emitted = %+v, want none", emitted1)
	}

	fake.setItems([]github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
		issue("o/r", 3, "Brand new bug", daysAgo(5)),
	})
	var emitted2 []check.Report
	if err := Run(context.Background(), c, findQuery(), opts, func(rep check.Report) { emitted2 = append(emitted2, rep) }); err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	if len(emitted2) != 1 || emitted2[0].Number != 3 {
		t.Fatalf("run 2 emitted = %+v, want only #3", emitted2)
	}
}

// Slice 5: an issue that stops being free leaves the seen set and is
// announced again if it becomes free; other first-seen times are preserved.
func TestRunReannouncesReturningIssue(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "Stays free", daysAgo(5)),
		issue("o/r", 2, "Comes and goes", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	now := testNow
	poll := 0
	sleep := func(_ context.Context, _ time.Duration) error {
		poll++
		now = now.Add(time.Hour)
		if poll == 1 {
			// Poll 2: #2 has an open PR, so it is no longer free.
			fake.setTimeline("o/r#2", []github.TimelineEvent{openPREvent("o/r", 99, "pr-author", daysAgo(1))})
		} else if poll == 2 {
			// Poll 3: the PR is gone and #2 is free again.
			fake.setTimeline("o/r#2", nil)
		}
		return nil
	}

	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     3,
		StatePath: statePath,
		Now:       func() time.Time { return now },
		Sleep:     sleep,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 1 || emitted[0].Number != 2 {
		t.Fatalf("emitted = %+v, want only #2 re-announced on poll 3", emitted)
	}
	s := readState(t, statePath)
	wantSeen := map[string]string{
		"https://github.com/o/r/issues/1": "2026-12-17T12:00:00Z",
		"https://github.com/o/r/issues/2": "2026-12-17T14:00:00Z",
	}
	if len(s.Seen) != len(wantSeen) {
		t.Fatalf("seen = %v, want %v", s.Seen, wantSeen)
	}
	for url, want := range wantSeen {
		if s.Seen[url] != want {
			t.Errorf("seen[%q] = %q, want %q", url, s.Seen[url], want)
		}
	}
}

// Slice 6: find.Run is called with Limit 100 even if q.Limit is smaller.
func TestRunForcesLimit100(t *testing.T) {
	var items []github.Issue
	for n := 1; n <= 7; n++ {
		items = append(items, issue("o/r", n, "Free bug", daysAgo(5)))
	}
	fake := &fakeGitHub{items: items}
	c := fake.client(t)

	var emitted []check.Report
	err := Run(context.Background(), c, find.Query{Scopes: []string{"o/r"}, Limit: 5}, Options{
		Polls:            1,
		AnnounceExisting: true,
		Now:              fixedNow,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 7 {
		t.Fatalf("emitted = %d issues, want 7 (Limit forced to 100, not q.Limit 5)", len(emitted))
	}
}

// Slice 7: a poll error goes to OnError, the state is kept and the loop continues.
func TestRunPollErrorWithOnErrorKeepsState(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	sleepCalls := 0
	var stateAfterError stateFile
	sleep := func(_ context.Context, _ time.Duration) error {
		sleepCalls++
		switch sleepCalls {
		case 1: // after poll 1 (baseline): make poll 2 fail
			fake.setSearchStatus(http.StatusUnprocessableEntity)
		case 2: // after the failed poll 2: state must be unchanged; poll 3 succeeds with a new issue
			stateAfterError = readState(t, statePath)
			fake.setSearchStatus(0)
			fake.setItems([]github.Issue{
				issue("o/r", 1, "First bug", daysAgo(5)),
				issue("o/r", 2, "Second bug", daysAgo(5)),
			})
		}
		return nil
	}

	var errs []error
	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     3,
		StatePath: statePath,
		Now:       fixedNow,
		Sleep:     sleep,
		OnError:   func(err error) { errs = append(errs, err) },
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "o/r") {
		t.Fatalf("OnError errs = %v, want one error mentioning o/r", errs)
	}
	if len(stateAfterError.Seen) != 1 || stateAfterError.Seen["https://github.com/o/r/issues/1"] != "2026-12-17T12:00:00Z" {
		t.Fatalf("state after failed poll = %v, want only #1 at 2026-12-17T12:00:00Z", stateAfterError.Seen)
	}
	if len(emitted) != 1 || emitted[0].Number != 2 {
		t.Fatalf("emitted = %+v, want only #2 on poll 3", emitted)
	}
}

func TestRunPollErrorWithoutOnErrorReturns(t *testing.T) {
	fake := &fakeGitHub{searchStatus: http.StatusUnprocessableEntity}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     1,
		StatePath: statePath,
		Now:       fixedNow,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err == nil {
		t.Fatal("Run: want error, got nil")
	}
	if !strings.Contains(err.Error(), "o/r") {
		t.Errorf("error = %q, want it to mention o/r", err.Error())
	}
	if len(emitted) != 0 {
		t.Fatalf("emitted = %+v, want none", emitted)
	}
	if _, statErr := os.Stat(statePath); !os.IsNotExist(statErr) {
		t.Fatalf("state file stat err = %v, want not-exist (no successful poll)", statErr)
	}
}

// Slice 8: a corrupt state file is an error.
func TestRunCorruptStateIsError(t *testing.T) {
	for _, content := range []string{"not json", `{"version":2,"seen":{}}`} {
		fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
		c := fake.client(t)
		statePath := filepath.Join(t.TempDir(), "state.json")
		if err := os.WriteFile(statePath, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		err := Run(context.Background(), c, findQuery(), Options{
			Polls:     1,
			StatePath: statePath,
			Now:       fixedNow,
		}, func(check.Report) {})
		if err == nil {
			t.Fatalf("Run with state %q: want error, got nil", content)
		}
	}
}

func TestRunCreatesMissingStateDirs(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "a", "b", "state.json")

	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     1,
		StatePath: statePath,
		Now:       fixedNow,
	}, func(check.Report) {})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	s := readState(t, statePath)
	if s.Version != 1 || len(s.Seen) != 1 || s.Seen["https://github.com/o/r/issues/1"] != "2026-12-17T12:00:00Z" {
		t.Fatalf("state = %+v, want version 1 with #1 at testNow", s)
	}
}

// Slice 9: ctx cancelled while sleeping is a clean stop.
func TestRunContextCancelledWhileSleeping(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)

	ctx, cancel := context.WithCancel(context.Background())
	sleeps := 0
	sleep := func(ctx context.Context, _ time.Duration) error {
		sleeps++
		cancel()
		return ctx.Err()
	}
	err := Run(ctx, c, findQuery(), Options{
		Polls: 0, // until cancelled
		Now:   fixedNow,
		Sleep: sleep,
	}, func(check.Report) {})
	if err != nil {
		t.Fatalf("Run: %v, want nil on ctx cancel during sleep", err)
	}
	if sleeps != 1 {
		t.Fatalf("sleeps = %d, want 1", sleeps)
	}
}

func TestRunExistingStateFileIsNotFirstRun(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(statePath, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     1,
		StatePath: statePath,
		Now:       fixedNow,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 2 {
		t.Fatalf("emitted = %+v, want both (state file exists, so not a first run)", emitted)
	}
}

func TestRunLoadStateDirectoryIsError(t *testing.T) {
	fake := &fakeGitHub{}
	c := fake.client(t)
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     1,
		StatePath: t.TempDir(), // a directory, not a file
		Now:       fixedNow,
	}, func(check.Report) {})
	if err == nil {
		t.Fatal("Run: want error for unreadable state path, got nil")
	}
}

func TestRunSleepErrorReturned(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	boom := errors.New("boom")
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 2,
		Now:   fixedNow,
		Sleep: func(context.Context, time.Duration) error { return boom },
	}, func(check.Report) {})
	if !errors.Is(err, boom) {
		t.Fatalf("Run err = %v, want boom", err)
	}
}

func TestRunSaveErrorAlwaysReturned(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	// Replace the state dir with a regular file while the poll runs, so saving
	// fails when it tries to create the parent directory.
	c := fake.clientAround(t, func() {
		_ = os.RemoveAll(dir)
		_ = os.WriteFile(dir, []byte("x"), 0o644)
	})
	var pollErrs []error
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:            1,
		StatePath:        statePath,
		AnnounceExisting: true,
		Now:              fixedNow,
		OnError:          func(err error) { pollErrs = append(pollErrs, err) },
	}, func(check.Report) {})
	if err == nil {
		t.Fatal("Run: want save error, got nil")
	}
	if !strings.Contains(err.Error(), "watch: save state") {
		t.Fatalf("err = %q, want it to mention save state", err.Error())
	}
	if len(pollErrs) != 0 {
		t.Fatalf("OnError called with %v, want save errors not routed to OnError", pollErrs)
	}
}

func TestRunSaveTempErrorReturned(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write permissions")
	}
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	dir := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:     1,
		StatePath: filepath.Join(dir, "state.json"),
		Now:       fixedNow,
	}, func(check.Report) {})
	if err == nil {
		t.Fatal("Run: want save error for read-only state dir, got nil")
	}
	if !strings.Contains(err.Error(), "watch: save state") {
		t.Fatalf("err = %q, want it to mention save state", err.Error())
	}
}

func TestRunSaveRenameErrorReturned(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	statePath := filepath.Join(t.TempDir(), "state.json")
	// Simulate a race: the target path becomes a directory while the poll runs.
	c := fake.clientAround(t, func() { _ = os.Mkdir(statePath, 0o755) })
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:            1,
		StatePath:        statePath,
		AnnounceExisting: true,
		Now:              fixedNow,
	}, func(check.Report) {})
	if err == nil {
		t.Fatal("Run: want rename error, got nil")
	}
	if !strings.Contains(err.Error(), "watch: save state") {
		t.Fatalf("err = %q, want it to mention save state", err.Error())
	}
}

func TestRunNilNowAndNilEmit(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	err := Run(context.Background(), c, findQuery(), Options{
		Polls:            1,
		StatePath:        statePath,
		AnnounceExisting: true,
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	s := readState(t, statePath)
	if len(s.Seen) != 1 || s.Seen["https://github.com/o/r/issues/1"] == "" {
		t.Fatalf("state = %+v, want #1 recorded with a real timestamp", s)
	}
}

func TestRunDefaultSleepStopsOnCancel(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	ctx, cancel := context.WithCancel(context.Background())
	// Sleep is nil (real ctx-aware sleep); emit cancels ctx so the default
	// sleep returns immediately instead of waiting out the interval.
	err := Run(ctx, c, findQuery(), Options{
		Polls:            0,
		AnnounceExisting: true,
		Now:              fixedNow,
	}, func(check.Report) { cancel() })
	if err != nil {
		t.Fatalf("Run: %v, want nil on cancel during default sleep", err)
	}
}

func TestRunContextCancelledDuringPoll(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	fake := &fakeGitHub{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel() // Ctrl-C arrives while the search request is in flight
		fake.handle(w, r)
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL

	onErrorCalls := 0
	err := Run(ctx, c, findQuery(), Options{
		Now:     fixedNow,
		OnError: func(error) { onErrorCalls++ },
	}, nil)
	if err != nil {
		t.Fatalf("Run = %v, want nil (clean stop)", err)
	}
	if onErrorCalls != 0 {
		t.Fatalf("OnError called %d times, want 0: cancellation is not a poll failure", onErrorCalls)
	}
}

// A second poll over unchanged issues must cost only conditional requests that
// GitHub answers with 304.
func TestRunSecondPollOnlyConditionalRequests(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}

	var mu sync.Mutex
	var total, conditional, notModified int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		fake.handle(rec, r)
		sum := sha256.Sum256(rec.Body.Bytes())
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		inm := r.Header.Get("If-None-Match")
		mu.Lock()
		total++
		if inm != "" {
			conditional++
		}
		mu.Unlock()
		w.Header().Set("ETag", etag)
		if inm == etag {
			mu.Lock()
			notModified++
			mu.Unlock()
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.WriteHeader(rec.Code)
		w.Write(rec.Body.Bytes())
	}))
	t.Cleanup(srv.Close)

	store, err := cache.Open(filepath.Join(t.TempDir(), "http"))
	if err != nil {
		t.Fatal(err)
	}
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	c.Cache = store

	var firstPoll int
	var afterFirst github.RequestStats
	sleep := func(context.Context, time.Duration) error {
		mu.Lock()
		firstPoll = total
		mu.Unlock()
		afterFirst = c.Stats()
		return nil
	}
	err = Run(context.Background(), c, findQuery(), Options{
		Interval:  time.Minute,
		Polls:     2,
		StatePath: filepath.Join(t.TempDir(), "state.json"),
		Now:       fixedNow,
		Sleep:     sleep,
	}, func(check.Report) {})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if firstPoll < 5 { // search + timeline and comments for two issues
		t.Fatalf("first poll sent %d requests, want at least 5", firstPoll)
	}
	second := total - firstPoll
	if second != firstPoll {
		t.Fatalf("second poll sent %d requests, first sent %d", second, firstPoll)
	}
	if conditional != second {
		t.Fatalf("conditional requests = %d, want all %d of the second poll", conditional, second)
	}
	if notModified != second {
		t.Fatalf("304 answers = %d, want %d", notModified, second)
	}
	st := c.Stats()
	if st.NotModified != int64(second) || st.Sent-afterFirst.Sent != int64(second) || st.Errors != 0 {
		t.Fatalf("stats = %+v (after first poll %+v), want %d 304s", st, afterFirst, second)
	}
}

// A failed issue is not in res.Candidates; it must not be forgotten, or the
// poll after it recovers would announce it again.
func TestRunFailedIssueIsNotForgotten(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var seenDuringFailure map[string]string
	sleeps := 0
	sleep := func(context.Context, time.Duration) error {
		sleeps++
		switch sleeps {
		case 1:
			fake.setTimelineStatus("o/r#1", http.StatusBadGateway)
		case 2:
			seenDuringFailure = readState(t, statePath).Seen
			fake.setTimelineStatus("o/r#1", 0)
		}
		return nil
	}
	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 3, StatePath: statePath, Now: fixedNow, Sleep: sleep,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if _, ok := seenDuringFailure["https://github.com/o/r/issues/1"]; !ok {
		t.Errorf("state after the failed poll = %v, want #1 kept", seenDuringFailure)
	}
	if len(emitted) != 0 {
		t.Errorf("emitted = %+v, want nothing: #1 was announced (as baseline) before it failed", emitted)
	}
}

// With a partial result every previous entry is kept, because the unchecked
// issues are simply unknown, not gone.
func TestRunPartialPollKeepsAllSeen(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	preseedSeen := map[string]time.Time{
		"https://github.com/o/r/issues/1": daysAgo(1),
		"https://github.com/o/r/issues/2": daysAgo(1),
		"https://github.com/o/r/issues/7": daysAgo(1),
	}
	data, _ := json.Marshal(state{Version: 1, Seen: preseedSeen})
	if err := os.WriteFile(statePath, data, 0o644); err != nil {
		t.Fatal(err)
	}

	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 1, StatePath: statePath, Now: fixedNow,
		Find: find.Options{MaxRequests: 1},
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := readState(t, statePath).Seen; len(got) != 3 {
		t.Errorf("state = %v, want all 3 previous entries kept after a partial poll", got)
	}
	if len(emitted) != 0 {
		t.Errorf("emitted = %+v, want none (nothing was checked)", emitted)
	}
}

func TestRunOnPollGetsEachSuccessfulPoll(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	sleeps := 0
	sleep := func(context.Context, time.Duration) error {
		sleeps++
		if sleeps == 1 {
			fake.setSearchStatus(http.StatusUnprocessableEntity) // poll 2 fails
		} else {
			fake.setSearchStatus(0)
		}
		return nil
	}
	type call struct {
		poll    int
		scanned int
	}
	var calls []call
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 3, Now: fixedNow, Sleep: sleep,
		OnError: func(error) {},
		OnPoll:  func(poll int, res find.Result) { calls = append(calls, call{poll, res.Scanned}) },
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(calls) != 2 || calls[0] != (call{1, 1}) || calls[1] != (call{3, 1}) {
		t.Errorf("OnPoll calls = %v, want polls 1 and 3 only", calls)
	}
}

func TestRunPassesFindOptions(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	var last find.Progress
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 1, Now: fixedNow,
		Find: find.Options{Progress: func(p find.Progress) { last = p }},
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if last.Checked != 1 || last.Requests == 0 {
		t.Errorf("progress = %+v, want the Find options to reach find.Run", last)
	}
}

// The first poll of a state file that does not exist records the current free
// issues silently: no New, and Current carries every one with its seen time.
func TestPollerFirstPollIsSilent(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "Older bug", daysAgo(10)),
		issue("o/r", 2, "Newer bug", daysAgo(1)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	p := NewPoller(c, findQuery(), Options{StatePath: statePath, Now: fixedNow})

	poll, err := p.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if !poll.First || poll.N != 1 {
		t.Errorf("poll = %+v, want First and N=1", poll)
	}
	if len(poll.New) != 0 {
		t.Errorf("New = %+v, want none on the first poll", poll.New)
	}
	if len(poll.Current) != 2 || poll.Current[0].Report.Number != 2 || poll.Current[1].Report.Number != 1 {
		t.Fatalf("Current = %+v, want #2 then #1 in find order", poll.Current)
	}
	for _, f := range poll.Current {
		if !f.Since.Equal(testNow) {
			t.Errorf("%s#%d Since = %v, want the poll time", f.Report.Repo, f.Report.Number, f.Since)
		}
	}
	if s := readState(t, statePath); len(s.Seen) != 2 {
		t.Errorf("seen = %v, want both issues recorded", s.Seen)
	}
}

// A later poll reports only what became free since the last one, in find order,
// and keeps the first-seen time of the issues that were already there.
func TestPollerSecondPollReportsOnlyNew(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	p := NewPoller(c, findQuery(), Options{StatePath: statePath, Now: fixedNow})
	if _, err := p.Poll(context.Background(), nil); err != nil {
		t.Fatalf("poll 1: %v", err)
	}

	fake.setItems([]github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
		issue("o/r", 3, "Brand new bug", daysAgo(5)),
	})
	later := func() time.Time { return testNow.Add(time.Hour) }
	p.now = later
	poll, err := p.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("poll 2: %v", err)
	}
	if poll.N != 2 || poll.First {
		t.Errorf("poll = %+v, want N=2 and not First", poll)
	}
	if len(poll.New) != 1 || poll.New[0].Number != 3 {
		t.Fatalf("New = %+v, want only #3", poll.New)
	}
	for _, f := range poll.Current {
		want := testNow
		if f.Report.Number == 3 {
			want = later()
		}
		if !f.Since.Equal(want) {
			t.Errorf("#%d Since = %v, want %v", f.Report.Number, f.Since, want)
		}
	}
}

// AnnounceExisting makes the first poll announce what is already free, as
// "dibs watch --all" does, while still marking it First.
func TestPollerAnnounceExisting(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	p := NewPoller(c, findQuery(), Options{AnnounceExisting: true, Now: fixedNow})
	poll, err := p.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if !poll.First || len(poll.New) != 1 || poll.New[0].Number != 1 {
		t.Errorf("poll = %+v, want First with #1 announced", poll)
	}
}

// The poller and the CLI loop read and write the same state file, so neither
// announces an issue the other already did.
func TestPollerSharesStateWithRun(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	p := NewPoller(c, findQuery(), Options{StatePath: statePath, Now: fixedNow})
	if _, err := p.Poll(context.Background(), nil); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	// The CLI starts afterwards: it must stay quiet.
	var emitted []check.Report
	err := Run(context.Background(), c, findQuery(), Options{
		Polls: 1, StatePath: statePath, Now: fixedNow,
	}, func(rep check.Report) { emitted = append(emitted, rep) })
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(emitted) != 0 {
		t.Errorf("Run emitted %+v after the poller seeded the state", emitted)
	}

	// And the other way round: the CLI seeds, then the poller stays quiet.
	statePath2 := filepath.Join(t.TempDir(), "state.json")
	if err := Run(context.Background(), c, findQuery(), Options{
		Polls: 1, StatePath: statePath2, Now: fixedNow,
	}, func(check.Report) {}); err != nil {
		t.Fatalf("Run 2: %v", err)
	}
	p2 := NewPoller(c, findQuery(), Options{StatePath: statePath2, Now: fixedNow})
	poll, err := p2.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("Poll 2: %v", err)
	}
	if poll.First || len(poll.New) != 0 {
		t.Errorf("poll = %+v, want a non-first poll with nothing new", poll)
	}
}

// A failed issue is not in the candidates: its seen time must survive the poll,
// or it would be announced again once it loads.
func TestPollerFailedIssueIsNotForgotten(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	p := NewPoller(c, findQuery(), Options{StatePath: statePath, Now: fixedNow})
	if _, err := p.Poll(context.Background(), nil); err != nil {
		t.Fatalf("poll 1: %v", err)
	}

	fake.setTimelineStatus("o/r#1", http.StatusBadGateway)
	poll, err := p.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("poll 2: %v", err)
	}
	if len(poll.New) != 0 {
		t.Errorf("New = %+v, want none", poll.New)
	}
	if _, ok := readState(t, statePath).Seen["https://github.com/o/r/issues/1"]; !ok {
		t.Errorf("state lost #1 while its details failed to load")
	}
	if len(poll.Result.Failed) != 1 || poll.Result.Failed[0].Number != 1 {
		t.Errorf("Failed = %+v, want #1", poll.Result.Failed)
	}
}

// A partial poll keeps every entry: the issues it did not reach are unknown,
// not gone.
func TestPollerPartialPollKeepsSeen(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	preseed := map[string]time.Time{
		"https://github.com/o/r/issues/1": daysAgo(1),
		"https://github.com/o/r/issues/2": daysAgo(1),
		"https://github.com/o/r/issues/7": daysAgo(1),
	}
	data, _ := json.Marshal(state{Version: 1, Seen: preseed})
	if err := os.WriteFile(statePath, data, 0o644); err != nil {
		t.Fatal(err)
	}
	p := NewPoller(c, findQuery(), Options{
		StatePath: statePath, Now: fixedNow, Find: find.Options{MaxRequests: 1},
	})
	poll, err := p.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if !poll.Result.Partial {
		t.Fatalf("Result = %+v, want a partial poll", poll.Result)
	}
	if got := readState(t, statePath).Seen; len(got) != 3 {
		t.Errorf("state = %v, want all 3 entries kept", got)
	}
	if len(poll.New) != 0 {
		t.Errorf("New = %+v, want none", poll.New)
	}
}

// A failed scan leaves the state alone and the poller keeps the attempt count,
// so the next poll is "poll 2" and still reports what is new.
func TestPollerPollErrorKeepsState(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	p := NewPoller(c, findQuery(), Options{StatePath: statePath, Now: fixedNow})
	if _, err := p.Poll(context.Background(), nil); err != nil {
		t.Fatalf("poll 1: %v", err)
	}
	before := readState(t, statePath)

	fake.setSearchStatus(http.StatusUnprocessableEntity)
	if _, err := p.Poll(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "o/r") {
		t.Fatalf("poll 2 err = %v, want the search failure", err)
	}
	if after := readState(t, statePath); len(after.Seen) != len(before.Seen) {
		t.Errorf("state changed by a failed poll: %v -> %v", before.Seen, after.Seen)
	}

	fake.setSearchStatus(0)
	fake.setItems([]github.Issue{
		issue("o/r", 1, "First bug", daysAgo(5)),
		issue("o/r", 2, "Second bug", daysAgo(5)),
	})
	poll, err := p.Poll(context.Background(), nil)
	if err != nil {
		t.Fatalf("poll 3: %v", err)
	}
	if poll.N != 3 || len(poll.New) != 1 || poll.New[0].Number != 2 {
		t.Errorf("poll = %+v, want poll 3 announcing only #2", poll)
	}
}

// A state file that cannot be read is a *StateError, not a poll failure, so the
// CLI stops and the TUI can say what is wrong.
func TestPollerCorruptStateIsStateError(t *testing.T) {
	fake := &fakeGitHub{}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(statePath, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := NewPoller(c, findQuery(), Options{StatePath: statePath, Now: fixedNow})
	_, err := p.Poll(context.Background(), nil)
	var stateErr *StateError
	if !errors.As(err, &stateErr) {
		t.Fatalf("err = %v, want a *StateError", err)
	}
	if !strings.Contains(err.Error(), "corrupt state") {
		t.Errorf("err = %q, want it to mention the corrupt state", err.Error())
	}
}

// Progress is per poll: each Poll call gets the callback it was given.
func TestPollerForwardsProgress(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	p := NewPoller(c, findQuery(), Options{Now: fixedNow})
	var last find.Progress
	if _, err := p.Poll(context.Background(), func(pr find.Progress) { last = pr }); err != nil {
		t.Fatalf("Poll: %v", err)
	}
	if last.Checked != 1 || last.Total != 1 || last.Requests == 0 {
		t.Errorf("progress = %+v, want the poll's scan", last)
	}
	last = find.Progress{}
	if _, err := p.Poll(context.Background(), nil); err != nil {
		t.Fatalf("Poll 2: %v", err)
	}
	if last.Checked != 0 {
		t.Errorf("progress = %+v after a poll without a callback, want no call", last)
	}
}
