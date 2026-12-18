// SPDX-License-Identifier: Apache-2.0

// Tests for Run against an httptest fake GitHub API.
package mine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// prData is what the fake serves for one pull request, keyed "owner/repo#n".
type prData struct {
	pr       map[string]any
	reviews  []github.Review
	comments []github.Comment
	rcomms   []github.ReviewComment
	commits  []map[string]any
	runs     []map[string]any
	statuses []map[string]any
	failPath string // path suffix that answers 500, e.g. "reviews"
}

type fakeGitHub struct {
	mu          sync.Mutex
	paths       []string
	searches    []string // "q|per_page"
	me          string
	meStatus    int
	own         []github.Issue
	ownTotal    int
	ownStatus   int
	asked       []github.Issue
	askedStatus int
	prs         map[string]*prData
	delay       time.Duration
	inflight    atomic.Int32
	peak        atomic.Int32
}

func issue(repo string, n int, title, author string, updated time.Time) github.Issue {
	return github.Issue{
		Number: n, Title: title, User: github.User{Login: author, Type: "User"}, UpdatedAt: updated,
		HTMLURL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, n),
	}
}

// newPR returns a ready, clean PR by alice with head sha "sha<n>" opened 20 days before testNow.
func newPR(n int) *prData {
	return &prData{pr: map[string]any{
		"number": n, "user": map[string]string{"login": "alice", "type": "User"},
		"mergeable_state": "clean", "created_at": ago(20), "head": map[string]string{"sha": fmt.Sprintf("sha%d", n)},
		"requested_reviewers": []any{}, "requested_teams": []any{},
	}}
}

func (f *fakeGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		n := f.inflight.Add(1)
		for p := f.peak.Load(); n > p && !f.peak.CompareAndSwap(p, n); p = f.peak.Load() {
		}
		defer f.inflight.Add(-1)
		if f.delay > 0 {
			select {
			case <-time.After(f.delay):
			case <-r.Context().Done():
				return
			}
		}
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(status int) { http.Error(w, `{"message":"boom"}`, status) }
		p := r.URL.Path
		switch {
		case p == "/user":
			if f.meStatus != 0 {
				fail(f.meStatus)
				return
			}
			reply(map[string]string{"login": f.me})
		case p == "/search/issues":
			q, per := r.URL.Query().Get("q"), r.URL.Query().Get("per_page")
			f.mu.Lock()
			f.searches = append(f.searches, q+"|"+per)
			f.mu.Unlock()
			if strings.Contains(q, "review-requested:") {
				if f.askedStatus != 0 {
					fail(f.askedStatus)
					return
				}
				reply(github.SearchResult{TotalCount: len(f.asked), Items: f.asked})
				return
			}
			if f.ownStatus != 0 {
				fail(f.ownStatus)
				return
			}
			total := f.ownTotal
			if total == 0 {
				total = len(f.own)
			}
			reply(github.SearchResult{TotalCount: total, Items: f.own})
		case strings.HasPrefix(p, "/repos/"):
			f.repoPath(w, p, reply, fail)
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

func (f *fakeGitHub) repoPath(w http.ResponseWriter, p string, reply func(any), fail func(int)) {
	parts := strings.Split(strings.TrimPrefix(p, "/repos/"), "/") // o r pulls 5 [sub] | o r commits sha sub
	if len(parts) < 4 {
		http.NotFound(w, nil)
		return
	}
	repo := parts[0] + "/" + parts[1]
	sub := ""
	if len(parts) > 4 {
		sub = parts[4]
	}
	var d *prData
	if parts[2] == "pulls" || parts[2] == "issues" {
		d = f.prs[fmt.Sprintf("%s#%s", repo, parts[3])]
	} else {
		for key, v := range f.prs {
			if strings.HasPrefix(key, repo+"#") && fmt.Sprint(v.pr["head"].(map[string]string)["sha"]) == parts[3] {
				d = v
			}
		}
	}
	if d == nil {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		return
	}
	if d.failPath != "" && d.failPath == sub {
		fail(500)
		return
	}
	switch {
	case parts[2] == "pulls" && sub == "":
		reply(d.pr)
	case parts[2] == "pulls" && sub == "reviews":
		reply(append([]github.Review{}, d.reviews...))
	case parts[2] == "pulls" && sub == "comments":
		reply(append([]github.ReviewComment{}, d.rcomms...))
	case parts[2] == "pulls" && sub == "commits":
		reply(append([]map[string]any{}, d.commits...))
	case parts[2] == "issues" && sub == "comments":
		reply(append([]github.Comment{}, d.comments...))
	case sub == "check-runs":
		reply(map[string]any{"check_runs": append([]map[string]any{}, d.runs...)})
	case sub == "status":
		reply(map[string]any{"statuses": append([]map[string]any{}, d.statuses...)})
	default:
		http.NotFound(w, nil)
	}
}

func (f *fakeGitHub) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

// serve registers one PR in the fake and returns its search item.
func (f *fakeGitHub) serve(repo string, n int, d *prData) github.Issue {
	if f.prs == nil {
		f.prs = map[string]*prData{}
	}
	f.prs[fmt.Sprintf("%s#%d", repo, n)] = d
	return issue(repo, n, fmt.Sprintf("title %d", n), "alice", ago(1))
}

func run(t *testing.T, f *fakeGitHub, opts Options) Report {
	t.Helper()
	rep, err := Run(context.Background(), f.client(t), opts, testNow)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return rep
}

func TestRunSearchQueriesAreExact(t *testing.T) {
	f := &fakeGitHub{own: []github.Issue{issue("o/r", 1, "t", "alice", ago(1))}, prs: map[string]*prData{"o/r#1": newPR(1)}}
	run(t, f, Options{User: "alice", Limit: 25})
	want := []string{
		"is:pr is:open author:alice archived:false sort:updated-desc|25",
		"is:pr is:open review-requested:alice archived:false sort:updated-desc|30",
	}
	if !reflect.DeepEqual(f.searches, want) {
		t.Errorf("searches = %q, want %q", f.searches, want)
	}
}

func TestRunProgressReportsSearchAndEnrichment(t *testing.T) {
	f := &fakeGitHub{own: []github.Issue{issue("o/r", 1, "t", "alice", ago(1))}, prs: map[string]*prData{"o/r#1": newPR(1)}}
	var mu sync.Mutex
	var snapshots []Report
	got, err := Run(context.Background(), f.client(t), Options{User: "alice", Progress: func(rep Report) {
		mu.Lock()
		snapshots = append(snapshots, rep)
		mu.Unlock()
	}}, testNow)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(snapshots) < 2 {
		t.Fatalf("progress snapshots = %d, want search plus enrichment", len(snapshots))
	}
	if len(snapshots[0].Mine) != len(got.Mine) {
		t.Fatalf("initial rows = %d, want %d", len(snapshots[0].Mine), len(got.Mine))
	}
	if snapshots[0].Mine[0].Status.Reason != "loading…" {
		t.Fatalf("initial status = %q, want loading", snapshots[0].Mine[0].Status.Reason)
	}
	if snapshots[len(snapshots)-1].Mine[0].Status.Reason == "loading…" {
		t.Fatal("final snapshot still has loading status")
	}
}

func TestRunLimitDefaultsAndCap(t *testing.T) {
	for limit, want := range map[int]string{0: "50", -3: "50", 100: "100", 500: "100", 7: "7"} {
		f := &fakeGitHub{}
		run(t, f, Options{User: "alice", Limit: limit})
		if !strings.HasSuffix(f.searches[0], "|"+want) {
			t.Errorf("Limit %d: search = %q, want per_page %s", limit, f.searches[0], want)
		}
	}
}

func TestRunUsesMeWhenUserEmpty(t *testing.T) {
	f := &fakeGitHub{me: "carol"}
	rep := run(t, f, Options{})
	if rep.User != "carol" || !strings.Contains(f.searches[0], "author:carol ") {
		t.Errorf("user = %q, searches = %q", rep.User, f.searches)
	}
}

func TestRunDoesNotCallMeWhenUserGiven(t *testing.T) {
	f := &fakeGitHub{me: "carol"}
	run(t, f, Options{User: "alice"})
	for _, p := range f.paths {
		if p == "/user" {
			t.Error("/user was requested although --user was given")
		}
	}
}

func TestRunMeFailure(t *testing.T) {
	f := &fakeGitHub{meStatus: http.StatusUnauthorized}
	_, err := Run(context.Background(), f.client(t), Options{}, testNow)
	if err == nil || !strings.HasPrefix(err.Error(), "cannot tell who you are: pass --user or set GITHUB_TOKEN (") {
		t.Fatalf("err = %v", err)
	}
	var apiErr *github.APIError
	if !errors.As(err, &apiErr) {
		t.Errorf("err does not wrap the API error: %v", err)
	}
}

func TestRunInvalidUserFailsBeforeAnyRequest(t *testing.T) {
	f := &fakeGitHub{}
	c := f.client(t)
	for _, bad := range []string{"a b", "a/b", "al ice", "a:b", "ali\n", "é"} {
		if _, err := Run(context.Background(), c, Options{User: bad}, testNow); err == nil {
			t.Errorf("Run(User=%q) succeeded, want error", bad)
		}
	}
	if n := f.requests(); n != 0 {
		t.Errorf("%d requests for invalid users, want 0", n)
	}
}

func TestRunOwnSearchFailureIsFatal(t *testing.T) {
	f := &fakeGitHub{ownStatus: 500}
	if _, err := Run(context.Background(), f.client(t), Options{User: "alice"}, testNow); err == nil {
		t.Fatal("Run succeeded, want error")
	}
}

func TestRunEmptyReportHasNonNilSlices(t *testing.T) {
	rep := run(t, &fakeGitHub{}, Options{User: "alice"})
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"mine":[]`) || !strings.Contains(string(b), `"review_requested":[]`) || strings.Contains(string(b), "notes") {
		t.Errorf("json = %s", b)
	}
}

func TestRunTotalCountNote(t *testing.T) {
	f := &fakeGitHub{ownTotal: 12}
	f.own = []github.Issue{f.serve("o/r", 1, newPR(1))}
	rep := run(t, f, Options{User: "alice", Limit: 1})
	if want := []string{"showing 1 of 12 open PRs"}; !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes = %q, want %q", rep.Notes, want)
	}
	f.ownTotal = 1
	if rep := run(t, f, Options{User: "alice", Limit: 1}); len(rep.Notes) != 0 {
		t.Errorf("notes = %q, want none when total == limit", rep.Notes)
	}
}

func TestRunGathersFacts(t *testing.T) {
	d := newPR(5)
	d.pr["draft"] = false
	d.pr["requested_reviewers"] = []map[string]string{{"login": "zed", "type": "User"}}
	d.pr["requested_teams"] = []map[string]string{{"slug": "maintainers"}}
	d.runs = []map[string]any{{"name": "build", "status": "completed", "conclusion": "success"}}
	d.statuses = []map[string]any{{"context": "ci/jenkins", "state": "pending"}}
	d.reviews = []github.Review{{User: user("bob"), State: "APPROVED", SubmittedAt: ago(8)}}
	d.commits = []map[string]any{{"author": nil, "commit": map[string]any{"committer": map[string]string{"date": ago(7).Format(time.RFC3339)}}}}
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 5, d)}
	rep := run(t, f, Options{User: "alice"})
	if len(rep.Mine) != 1 {
		t.Fatalf("mine = %+v", rep.Mine)
	}
	got := rep.Mine[0]
	if got.Repo != "o/r" || got.Number != 5 || got.Title != "title 5" || got.URL != "https://github.com/o/r/pull/5" || !got.Updated.Equal(ago(1)) {
		t.Errorf("PR = %+v", got)
	}
	// Approved (8d ago) before the author's commit (7d ago): waiting on maintainers, CI pending.
	if got.Status.On != "maintainers" || got.Status.Reason != "approved — waiting to merge; CI pending" || !got.Status.Since.Equal(ago(8)) || !got.Status.Nudge {
		t.Errorf("status = %+v", got.Status)
	}
}

func TestRunIgnoresTideStatus(t *testing.T) {
	// Prow's tide reports "error" for a merge conflict; that is not CI.
	d := newPR(5)
	d.pr["mergeable_state"] = "dirty"
	d.statuses = []map[string]any{{"context": "tide", "state": "error"}}
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 5, d)}
	rep := run(t, f, Options{User: "alice"})
	if got := rep.Mine[0].Status; got.On != "you" || got.Reason != "merge conflict — rebase on the base branch" {
		t.Errorf("status = %+v", got)
	}
}

func TestRunFactsFeedRequestedReviewersAndActivity(t *testing.T) {
	d := newPR(5)
	d.pr["requested_reviewers"] = []map[string]string{{"login": "zed", "type": "User"}}
	d.pr["requested_teams"] = []map[string]string{{"slug": "maintainers"}}
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 5, d)}
	rep := run(t, f, Options{User: "alice"})
	if got := rep.Mine[0].Status; got.On != "reviewers" || got.Reason != "review requested from @o/maintainers, @zed" {
		t.Errorf("status = %+v", got)
	}

	// Comments, review comments and bot filtering all feed Classify.
	d.comments = []github.Comment{
		{User: github.User{Login: "ci-bot", Type: "Bot"}, CreatedAt: ago(1)},
		{User: user("bob"), CreatedAt: ago(3)},
	}
	d.rcomms = []github.ReviewComment{{User: user("carol"), CreatedAt: ago(2)}}
	rep = run(t, f, Options{User: "alice"})
	if got := rep.Mine[0].Status; got.On != "you" || got.Reason != "reply to @carol" {
		t.Errorf("status = %+v", got)
	}

	// A failing check beats everything below it.
	d.runs = []map[string]any{{"name": "DCO", "status": "completed", "conclusion": "failure"}}
	rep = run(t, f, Options{User: "alice"})
	if got := rep.Mine[0].Status; got.Reason != "CI failing: DCO" {
		t.Errorf("status = %+v", got)
	}
}

func TestRunPerPRFailureBecomesUnknown(t *testing.T) {
	good, bad := newPR(1), newPR(2)
	bad.failPath = "reviews"
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 1, good), f.serve("o/r", 2, bad)}
	rep := run(t, f, Options{User: "alice"})
	if len(rep.Mine) != 2 {
		t.Fatalf("mine = %+v", rep.Mine)
	}
	var unknown PR
	for _, p := range rep.Mine {
		if p.Number == 2 {
			unknown = p
		}
	}
	if unknown.Status.On != OnUnknown || !strings.HasPrefix(unknown.Status.Reason, "lookup failed: ") {
		t.Errorf("status = %+v", unknown.Status)
	}
	if want := []string{"1 PR could not be inspected"}; !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes = %q, want %q", rep.Notes, want)
	}
}

func TestRunEveryLookupFailureIsDetected(t *testing.T) {
	for _, sub := range []string{"", "reviews", "comments", "commits", "check-runs", "status"} {
		d := newPR(1)
		d.failPath = sub
		if sub == "" { // the PR itself is missing
			d = nil
		}
		f := &fakeGitHub{}
		if d != nil {
			f.own = []github.Issue{f.serve("o/r", 1, d)}
		} else {
			f.own = []github.Issue{issue("o/r", 1, "t", "alice", ago(1))}
		}
		rep := run(t, f, Options{User: "alice"})
		if rep.Mine[0].Status.On != OnUnknown {
			t.Errorf("failing %q: status = %+v, want unknown", sub, rep.Mine[0].Status)
		}
	}
}

func TestRunUnparseableURLIsUnknown(t *testing.T) {
	f := &fakeGitHub{own: []github.Issue{{Number: 1, Title: "t", HTMLURL: "https://example.com/"}}}
	rep := run(t, f, Options{User: "alice"})
	if rep.Mine[0].Status.On != OnUnknown || rep.Notes[0] != "1 PR could not be inspected" {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunConcurrencyIsBounded(t *testing.T) {
	f := &fakeGitHub{delay: 5 * time.Millisecond}
	for i := 1; i <= 12; i++ {
		f.own = append(f.own, f.serve("o/r", i, newPR(i)))
	}
	run(t, f, Options{User: "alice"})
	if p := f.peak.Load(); p > 4 || p < 2 {
		t.Errorf("peak concurrency = %d, want 2..4", p)
	}
}

func TestRunContextCancelled(t *testing.T) {
	f := &fakeGitHub{delay: 200 * time.Millisecond}
	f.own = []github.Issue{f.serve("o/r", 1, newPR(1))}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, err := Run(ctx, f.client(t), Options{User: "alice"}, testNow)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
}

func TestRunContextCancelledDuringGather(t *testing.T) {
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 1, newPR(1))}
	c := f.client(t)
	ctx, cancel := context.WithCancel(context.Background())
	c.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/pulls/") {
			cancel()
		}
		return http.DefaultTransport.RoundTrip(r.Clone(r.Context()))
	})}
	if _, err := Run(ctx, c, Options{User: "alice"}, testNow); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled (not an unknown PR)", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRunSortOrder(t *testing.T) {
	f := &fakeGitHub{}
	mk := func(repo string, n int, mutate func(d *prData)) github.Issue {
		d := newPR(n)
		mutate(d)
		return f.serve(repo, n, d)
	}
	draftSince := func(days float64) func(d *prData) {
		return func(d *prData) {
			d.pr["draft"] = true
			d.pr["created_at"] = ago(days)
		}
	}
	waiting := func(days float64) func(d *prData) {
		return func(d *prData) { d.pr["created_at"] = ago(days) }
	}
	f.own = []github.Issue{
		mk("o/r", 1, func(d *prData) { d.failPath = "reviews" }), // unknown
		mk("o/r", 2, waiting(3)),                                 // maintainers, 3d
		mk("o/r", 3, draftSince(2)),                              // you, 2d
		mk("o/r", 4, waiting(9)),                                 // maintainers, 9d
		mk("b/r", 5, draftSince(6)),                              // you, 6d
		mk("a/r", 6, draftSince(6)),                              // you, 6d (repo tiebreak)
		mk("a/r", 7, draftSince(6)),                              // you, 6d (number tiebreak)
	}
	rep := run(t, f, Options{User: "alice"})
	var got []string
	for _, p := range rep.Mine {
		got = append(got, fmt.Sprintf("%s#%d", p.Repo, p.Number))
	}
	want := []string{"a/r#6", "a/r#7", "b/r#5", "o/r#3", "o/r#4", "o/r#2", "o/r#1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestRunReviewRequested(t *testing.T) {
	f := &fakeGitHub{}
	f.asked = []github.Issue{issue("org/repo", 5, "add retries", "bob", ago(2))}
	rep := run(t, f, Options{User: "alice"})
	want := []ReviewRequest{{Repo: "org/repo", Number: 5, Title: "add retries", URL: "https://github.com/org/repo/pull/5", Author: "bob", Updated: ago(2)}}
	if !reflect.DeepEqual(rep.ReviewRequested, want) {
		t.Errorf("review requested = %+v, want %+v", rep.ReviewRequested, want)
	}
	for _, p := range f.paths {
		if strings.HasPrefix(p, "/repos/") {
			t.Errorf("unexpected per-PR fetch %s for review requests", p)
		}
	}
}

func TestRunReviewRequestedFailureIsANote(t *testing.T) {
	f := &fakeGitHub{askedStatus: 500}
	f.own = []github.Issue{f.serve("o/r", 1, newPR(1))}
	rep := run(t, f, Options{User: "alice"})
	if len(rep.Mine) != 1 || rep.ReviewRequested == nil || len(rep.ReviewRequested) != 0 {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.Notes) != 1 || !strings.HasPrefix(rep.Notes[0], "review requests unavailable: ") {
		t.Errorf("notes = %q", rep.Notes)
	}
}

func TestRunNoteOrder(t *testing.T) {
	bad := newPR(2)
	bad.failPath = "reviews"
	f := &fakeGitHub{ownTotal: 9, askedStatus: 500}
	f.own = []github.Issue{f.serve("o/r", 2, bad)}
	rep := run(t, f, Options{User: "alice", Limit: 1})
	if len(rep.Notes) != 3 || rep.Notes[0] != "showing 1 of 9 open PRs" || rep.Notes[1] != "1 PR could not be inspected" ||
		!strings.HasPrefix(rep.Notes[2], "review requests unavailable") {
		t.Errorf("notes = %q", rep.Notes)
	}
}

func TestRunReviewRequestWithUnparseableURLIsSkippedAndCounted(t *testing.T) {
	f := &fakeGitHub{}
	f.asked = []github.Issue{
		issue("org/repo", 5, "ok", "bob", ago(2)),
		{Number: 6, Title: "bad", HTMLURL: "https://example.com/"},
	}
	rep := run(t, f, Options{User: "alice"})
	if len(rep.ReviewRequested) != 1 || rep.ReviewRequested[0].Number != 5 {
		t.Errorf("review requested = %+v", rep.ReviewRequested)
	}
	if want := []string{"1 review request could not be read"}; !reflect.DeepEqual(rep.Notes, want) {
		t.Errorf("notes = %q, want %q", rep.Notes, want)
	}
	f.asked = append(f.asked, github.Issue{Number: 7, HTMLURL: "nope"})
	if rep := run(t, f, Options{User: "alice"}); !reflect.DeepEqual(rep.Notes, []string{"2 review requests could not be read"}) {
		t.Errorf("notes = %q", rep.Notes)
	}
}

func TestRunNotesPluralise(t *testing.T) {
	f := &fakeGitHub{}
	for i := 1; i <= 2; i++ {
		d := newPR(i)
		d.failPath = "reviews"
		f.own = append(f.own, f.serve("o/r", i, d))
	}
	if rep := run(t, f, Options{User: "alice"}); !reflect.DeepEqual(rep.Notes, []string{"2 PRs could not be inspected"}) {
		t.Errorf("notes = %q", rep.Notes)
	}
}

func TestRunSkipsTideStatus(t *testing.T) {
	d := newPR(1)
	d.statuses = []map[string]any{{"context": "tide", "state": "failure"}}
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 1, d)}
	if got := run(t, f, Options{User: "alice"}).Mine[0].Status; got.On != OnMaintainers {
		t.Errorf("status = %+v, want tide ignored", got)
	}
}

func TestRunSummarySkipsActivityHistory(t *testing.T) {
	d := newPR(5)
	d.runs = []map[string]any{{"name": "build", "status": "completed", "conclusion": "success"}}
	d.statuses = []map[string]any{{"context": "tide", "state": "error"}}
	d.reviews = []github.Review{{User: user("bob"), State: "APPROVED", SubmittedAt: ago(8)}}
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 5, d)}
	rep := run(t, f, Options{User: "alice", Summary: true})
	for _, p := range f.paths {
		for _, skipped := range []string{"/comments", "/commits"} {
			if strings.HasSuffix(p, skipped) {
				t.Errorf("summary mode fetched %s", p)
			}
		}
	}
	if got := rep.Mine[0].Status; got.On != "maintainers" {
		t.Errorf("status = %+v, want an approved PR waiting on maintainers", got)
	}
	if !slices.Contains(rep.Notes, "fast summary: activity history is deferred") {
		t.Errorf("notes = %v, want the summary note", rep.Notes)
	}
	full := &fakeGitHub{}
	full.own = []github.Issue{full.serve("o/r", 5, newPR(5))}
	run(t, full, Options{User: "alice"})
	if f.requests() >= full.requests() {
		t.Errorf("summary sent %d requests, full sent %d; summary must send fewer", f.requests(), full.requests())
	}
}
