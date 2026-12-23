// SPDX-License-Identifier: Apache-2.0

package find

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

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

func comment(login, body string, at time.Time) github.Comment {
	return github.Comment{User: user(login), Body: body, CreatedAt: at}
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
	}
	pr.PullRequest = &struct {
		MergedAt *time.Time `json:"merged_at"`
	}{}
	ev := github.TimelineEvent{Event: "cross-referenced"}
	ev.Source = &struct {
		Issue *github.Issue `json:"issue"`
	}{Issue: pr}
	return ev
}

// fakeGitHub serves search, timeline and comments for find.Run tests.
type fakeGitHub struct {
	mu            sync.Mutex
	requests      int
	searchQueries []string
	searchPerPage []string
	timelineHits  map[string]int
	// searchRules are matched in order by substring of q.
	searchRules  []searchRule
	timelines    map[string][]github.TimelineEvent // key "owner/repo#n"
	comments     map[string][]github.Comment       // key "owner/repo#n"
	timelineFail map[string]bool                   // key "owner/repo#n"
	commentsFail map[string]bool                   // key "owner/repo#n"
	// timelineFlaky: the first N timeline requests for the key answer 502, then it works.
	timelineFlaky map[string]int // key "owner/repo#n"
	// timelineGone: the timeline of the key always answers 404.
	timelineGone map[string]bool // key "owner/repo#n"
}

type searchRule struct {
	match  string // substring of q; "" matches anything
	status int    // non-zero: HTTP status to return
	items  []github.Issue
}

func (f *fakeGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	return c
}

func (f *fakeGitHub) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/search/issues":
		q := r.URL.Query().Get("q")
		f.mu.Lock()
		f.searchQueries = append(f.searchQueries, q)
		f.searchPerPage = append(f.searchPerPage, r.URL.Query().Get("per_page"))
		f.mu.Unlock()
		for _, rule := range f.searchRules {
			if rule.match == "" || strings.Contains(q, rule.match) {
				if rule.status != 0 {
					http.Error(w, `{"message":"Validation Failed"}`, rule.status)
					return
				}
				writeJSON(w, github.SearchResult{TotalCount: len(rule.items), Items: searchPage(r, rule.items)})
				return
			}
		}
		writeJSON(w, github.SearchResult{Items: []github.Issue{}})
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/timeline"):
		key := repoNumberKey(r.URL.Path, "/timeline")
		f.mu.Lock()
		if f.timelineHits == nil {
			f.timelineHits = map[string]int{}
		}
		f.timelineHits[key]++
		fail := f.timelineFail[key]
		flaky := f.timelineFlaky[key] >= f.timelineHits[key] && f.timelineFlaky[key] > 0
		gone := f.timelineGone[key]
		f.mu.Unlock()
		if gone {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		if flaky {
			http.Error(w, `{"message":"Bad Gateway"}`, http.StatusBadGateway)
			return
		}
		if fail {
			http.Error(w, `{"message":"Server Error"}`, http.StatusInternalServerError)
			return
		}
		events := f.timelines[key]
		if events == nil {
			events = []github.TimelineEvent{}
		}
		writeJSON(w, events)
	case strings.HasPrefix(r.URL.Path, "/repos/") && strings.HasSuffix(r.URL.Path, "/comments"):
		key := repoNumberKey(r.URL.Path, "/comments")
		f.mu.Lock()
		fail := f.commentsFail[key]
		f.mu.Unlock()
		if fail {
			http.Error(w, `{"message":"Server Error"}`, http.StatusInternalServerError)
			return
		}
		comments := f.comments[key]
		if comments == nil {
			comments = []github.Comment{}
		}
		writeJSON(w, comments)
	default:
		http.NotFound(w, r)
	}
}

// searchPage is the page of items the request asks for.
func searchPage(r *http.Request, items []github.Issue) []github.Issue {
	per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	from := min(max(page-1, 0)*per, len(items))
	return items[from:min(from+per, len(items))]
}

func repoNumberKey(path, suffix string) string {
	// /repos/o/r/issues/12/timeline -> o/r#12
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

// Slice 1: one repo scope, one free issue.
func TestRunFreeIssue(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{issue("o/r", 1, "Panic in Open", daysAgo(5))}},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Candidates) != 1 {
		t.Fatalf("Candidates = %+v, want exactly 1", res.Candidates)
	}
	got := res.Candidates[0]
	if got.Verdict != check.Free {
		t.Errorf("Verdict = %s, want FREE", got.Verdict)
	}
	if got.Repo != "o/r" || got.Number != 1 {
		t.Errorf("candidate = %s#%d, want o/r#1", got.Repo, got.Number)
	}
	if res.Scanned != 1 {
		t.Errorf("Scanned = %d, want 1", res.Scanned)
	}
	if len(res.Rejected) != 0 {
		t.Errorf("Rejected = %v, want empty", res.Rejected)
	}
	if res.Errors != 0 {
		t.Errorf("Errors = %d, want 0", res.Errors)
	}
	if len(fake.searchQueries) != 1 {
		t.Fatalf("searches = %v, want exactly 1", fake.searchQueries)
	}
	wantQ := "repo:o/r is:issue is:open no:assignee -linked:pr sort:created-desc"
	if fake.searchQueries[0] != wantQ {
		t.Errorf("q = %q, want %q", fake.searchQueries[0], wantQ)
	}
	if fake.searchPerPage[0] != "50" {
		t.Errorf("per_page = %q, want %q", fake.searchPerPage[0], "50")
	}
}

// Slice 2: labels, days and text change the query; bare scope is an org.
func TestRunQueryLabelsDaysText(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{issue("o/r", 1, "Panic in Open", daysAgo(5))}},
		},
	}
	c := fake.client(t)

	_, err := Run(context.Background(), c, Query{
		Scopes: []string{"o/r"},
		Labels: []string{"help wanted", "good first issue"},
		Text:   "panic crash",
		Days:   30,
	}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantQ := `repo:o/r is:issue is:open no:assignee -linked:pr label:"help wanted","good first issue" updated:>=2026-11-17 panic crash`
	if len(fake.searchQueries) != 1 || fake.searchQueries[0] != wantQ {
		t.Errorf("q = %v, want [%q]", fake.searchQueries, wantQ)
	}
}

func TestRunBareScopeIsOrg(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "org:etcd-io", items: []github.Issue{issue("etcd-io/bbolt", 7, "Fault on open", daysAgo(3))}},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"etcd-io"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantQ := "org:etcd-io is:issue is:open no:assignee -linked:pr sort:created-desc"
	if len(fake.searchQueries) != 1 || fake.searchQueries[0] != wantQ {
		t.Errorf("q = %v, want [%q]", fake.searchQueries, wantQ)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Repo != "etcd-io/bbolt" {
		t.Errorf("Candidates = %+v, want etcd-io/bbolt#7", res.Candidates)
	}
}

func TestRunOrgScopeKept(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "org:x", items: []github.Issue{issue("x/y", 2, "Broken build", daysAgo(1))}},
		},
	}
	c := fake.client(t)

	_, err := Run(context.Background(), c, Query{Scopes: []string{"org:x"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	wantQ := "org:x is:issue is:open no:assignee -linked:pr sort:created-desc"
	if len(fake.searchQueries) != 1 || fake.searchQueries[0] != wantQ {
		t.Errorf("q = %v, want [%q]", fake.searchQueries, wantQ)
	}
}

// Slice 3: only FREE issues are kept. Assigned issues, open PRs and commits
// hide an issue; a claim comment alone does not.
func TestRunFiltering(t *testing.T) {
	assigned := issue("o/r", 5, "Assigned", daysAgo(20))
	assigned.Assignees = []github.User{user("alice")}
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{
				issue("o/r", 1, "Has open PR", daysAgo(20)),
				issue("o/r", 2, "Fresh claim comment", daysAgo(20)),
				issue("o/r", 3, "Old claim comment", daysAgo(60)),
				issue("o/r", 4, "Free one", daysAgo(20)),
				assigned,
				issue("o/r", 6, "Has a commit", daysAgo(20)),
			}},
		},
		timelines: map[string][]github.TimelineEvent{
			"o/r#1": {openPREvent("o/r", 99, "pr-author", daysAgo(1))},
			"o/r#6": {{Event: "referenced", CommitID: "abc123", CreatedAt: daysAgo(3)}},
		},
		comments: map[string][]github.Comment{
			"o/r#2": {comment("bob", "I'll take this", daysAgo(2))},
			"o/r#3": {comment("carol", "I'll take this", daysAgo(40))},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Scanned != 6 {
		t.Errorf("Scanned = %d, want 6", res.Scanned)
	}
	if res.Errors != 0 {
		t.Errorf("Errors = %d, want 0", res.Errors)
	}
	got := candidateNumbers(res)
	if want := []int{2, 4, 3}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("candidates = %v, want %v (claim comments stay FREE)", got, want)
	}
	for _, cand := range res.Candidates {
		if cand.Verdict != check.Free {
			t.Errorf("#%d verdict = %s, want FREE", cand.Number, cand.Verdict)
		}
	}
	if hint := res.Candidates[0].ClaimHint(testNow); hint != "claim comment 2d ago" {
		t.Errorf("#2 hint = %q, want the claim comment hint", hint)
	}
	wantRejected := map[check.Verdict]int{check.HasOpenPR: 1, check.Claimed: 1, check.HasCommit: 1}
	if len(res.Rejected) != len(wantRejected) {
		t.Fatalf("Rejected = %v, want %v", res.Rejected, wantRejected)
	}
	for v, n := range wantRejected {
		if res.Rejected[v] != n {
			t.Errorf("Rejected[%s] = %d, want %d", v, res.Rejected[v], n)
		}
	}
}

// Slice 4: Want={FREE} is the default, so asking for it changes nothing.
func TestRunWantFreeIsTheDefault(t *testing.T) {
	assigned := issue("o/r", 2, "Assigned", daysAgo(60))
	assigned.Assignees = []github.User{user("carol")}
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{issue("o/r", 1, "Free one", daysAgo(5)), assigned}},
		},
	}
	for _, want := range [][]check.Verdict{nil, {check.Free}} {
		res, err := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}, Want: want}, testNow, Options{})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(res.Candidates) != 1 || res.Candidates[0].Number != 1 {
			t.Fatalf("Want=%v: candidates = %+v, want only FREE #1", want, res.Candidates)
		}
		if len(res.Rejected) != 1 || res.Rejected[check.Claimed] != 1 {
			t.Errorf("Want=%v: Rejected = %v, want {CLAIMED: 1}", want, res.Rejected)
		}
	}
}

func TestRunWantClaimed(t *testing.T) {
	assigned := issue("o/r", 2, "Assigned", daysAgo(5))
	assigned.Assignees = []github.User{user("bob")}
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{issue("o/r", 1, "Free one", daysAgo(5)), assigned}},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{
		Scopes: []string{"o/r"},
		Want:   []check.Verdict{check.Claimed},
	}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Number != 2 || res.Candidates[0].Verdict != check.Claimed {
		t.Fatalf("Candidates = %+v, want only CLAIMED #2", res.Candidates)
	}
	if len(res.Rejected) != 1 || res.Rejected[check.Free] != 1 {
		t.Errorf("Rejected = %v, want {FREE: 1}", res.Rejected)
	}
}

// Slice 5: newest opened first; ties by last activity, then number.
func sortingFake() *fakeGitHub {
	return &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{
				issue("o/r", 10, "Free ten days old", daysAgo(10)),
				issue("o/r", 12, "Claim comment, fifty days", daysAgo(50)),
				issue("o/r", 11, "Free one day old", daysAgo(1)),
				issue("o/r", 14, "Free one day old too", daysAgo(1)),
				issue("o/r", 13, "Claim comment, fifty days", daysAgo(50)),
			}},
		},
		comments: map[string][]github.Comment{
			"o/r#12": {comment("carol", "I'll take this", daysAgo(40))},
			"o/r#13": {comment("dave", "I'll take this", daysAgo(30))},
		},
	}
}

func candidateNumbers(res Result) []int {
	var nums []int
	for _, cand := range res.Candidates {
		nums = append(nums, cand.Number)
	}
	return nums
}

func TestRunSorting(t *testing.T) {
	c := sortingFake().client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	want := []int{11, 14, 10, 13, 12}
	got := candidateNumbers(res)
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates = %v, want %v", got, want)
		}
	}
	for _, cand := range res.Candidates {
		if cand.Verdict != check.Free {
			t.Errorf("#%d verdict = %s, want FREE", cand.Number, cand.Verdict)
		}
	}
}

func TestRunLimitTruncates(t *testing.T) {
	c := sortingFake().client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}, Limit: 2}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	got := candidateNumbers(res)
	if len(got) != 2 || got[0] != 11 || got[1] != 14 {
		t.Errorf("candidates = %v, want [11 14]", got)
	}
	if res.Scanned != 5 {
		t.Errorf("Scanned = %d, want 5", res.Scanned)
	}
	if res.Kept != 5 {
		t.Errorf("Kept = %d, want 5 (counted before Limit truncates)", res.Kept)
	}
}

func TestRunLimitDefaultIs20(t *testing.T) {
	var items []github.Issue
	for n := 1; n <= 25; n++ {
		items = append(items, issue("o/r", n, "Free issue", daysAgo(n)))
	}
	fake := &fakeGitHub{searchRules: []searchRule{{match: "repo:o/r", items: items}}}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Candidates) != 20 {
		t.Fatalf("Candidates = %d, want 20 (Limit<=0 means 20)", len(res.Candidates))
	}
	if res.Candidates[0].Number != 1 || res.Candidates[19].Number != 20 {
		t.Errorf("first/last = #%d/#%d, want #1/#20", res.Candidates[0].Number, res.Candidates[19].Number)
	}
	if res.Scanned != 25 {
		t.Errorf("Scanned = %d, want 25", res.Scanned)
	}
}

// StaleAfter is passed through to check.Evaluate.
func TestRunStaleAfter(t *testing.T) {
	assigned := issue("o/r", 1, "Assigned ten days ago", daysAgo(30))
	assigned.Assignees = []github.User{user("bob")}
	fake := &fakeGitHub{
		searchRules: []searchRule{{match: "repo:o/r", items: []github.Issue{assigned}}},
		timelines: map[string][]github.TimelineEvent{
			"o/r#1": {{Event: "assigned", CreatedAt: daysAgo(10), Assignee: &github.User{Login: "bob"}}},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{
		Scopes:     []string{"o/r"},
		StaleAfter: 7 * 24 * time.Hour,
		Want:       []check.Verdict{check.Claimed},
	}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Candidates) != 1 || len(res.Candidates[0].Claims) != 1 || !res.Candidates[0].Claims[0].Stale {
		t.Fatalf("Candidates = %+v, want #1 with a stale assignment under a 7-day threshold", res.Candidates)
	}
}

func TestNormalizeScope(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"etcd-io/bbolt", "etcd-io/bbolt"},
		{"  etcd-io/bbolt  ", "etcd-io/bbolt"},
		{"https://github.com/etcd-io/bbolt", "etcd-io/bbolt"},
		{"http://github.com/etcd-io/bbolt/", "etcd-io/bbolt"},
		{"https://www.github.com/etcd-io/bbolt", "etcd-io/bbolt"},
		{"github.com/etcd-io/bbolt.git", "etcd-io/bbolt"},
		{"https://github.com/etcd-io/bbolt/issues", "etcd-io/bbolt"},
		{"https://github.com/etcd-io/bbolt/issues?q=is%3Aopen", "etcd-io/bbolt"},
		{"https://github.com/etcd-io/bbolt#readme", "etcd-io/bbolt"},
		{"https://github.com/etcd-io", "etcd-io"},
		{"https://github.com/orgs/etcd-io", "etcd-io"},
		{"git@github.com:etcd-io/bbolt.git", "etcd-io/bbolt"},
		{"org:etcd-io", "org:etcd-io"},
		{"a/b/c", "a/b/c"}, // not a URL: left for validation to reject
		{"https://gitlab.com/a/b", "https://gitlab.com/a/b"},
	} {
		if got := NormalizeScope(tc.in); got != tc.want {
			t.Errorf("NormalizeScope(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRunAcceptsRepoURL(t *testing.T) {
	fake := &fakeGitHub{searchRules: []searchRule{{match: "repo:o/r", items: []github.Issue{issue("o/r", 1, "Free", daysAgo(1))}}}}
	res, err := Run(context.Background(), fake.client(t), Query{Scopes: []string{"https://github.com/o/r/"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Candidates) != 1 || !strings.HasPrefix(fake.searchQueries[0], "repo:o/r ") {
		t.Errorf("queries = %v, candidates = %d, want repo:o/r and 1", fake.searchQueries, len(res.Candidates))
	}
}

// Slice 6: duplicates across scopes are evaluated once.
func TestRunDeduplicatesAcrossScopes(t *testing.T) {
	dup := issue("o/r", 1, "Same issue twice", daysAgo(5))
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{dup}},
			{match: "org:o", items: []github.Issue{dup, issue("o/other", 2, "Only in org", daysAgo(4))}},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r", "org:o"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Scanned != 2 {
		t.Errorf("Scanned = %d, want 2 (duplicate counted once)", res.Scanned)
	}
	if len(res.Candidates) != 2 {
		t.Fatalf("Candidates = %+v, want 2", res.Candidates)
	}
	if got := fake.timelineHits["o/r#1"]; got != 1 {
		t.Errorf("timeline fetches for o/r#1 = %d, want 1", got)
	}
}

// Slice 7: a timeline/comments failure skips one issue; the rest still return.
func TestRunFetchFailureSkipsIssue(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{
				issue("o/r", 1, "Good issue", daysAgo(5)),
				issue("o/r", 2, "Broken timeline", daysAgo(4)),
				issue("o/r", 3, "Broken comments", daysAgo(3)),
			}},
		},
		timelineFail: map[string]bool{"o/r#2": true},
		commentsFail: map[string]bool{"o/r#3": true},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Errors != 2 {
		t.Errorf("Errors = %d, want 2", res.Errors)
	}
	if res.Scanned != 1 {
		t.Errorf("Scanned = %d, want 1", res.Scanned)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Number != 1 {
		t.Errorf("Candidates = %+v, want only #1", res.Candidates)
	}
}

func TestRunBadIssueURLCountsError(t *testing.T) {
	bad := issue("o/r", 9, "Bad URL", daysAgo(1))
	bad.HTMLURL = "not a url"
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{bad, issue("o/r", 1, "Good issue", daysAgo(5))}},
		},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Errors != 1 {
		t.Errorf("Errors = %d, want 1", res.Errors)
	}
	if len(res.Candidates) != 1 || res.Candidates[0].Number != 1 {
		t.Errorf("Candidates = %+v, want only #1", res.Candidates)
	}
}

// Slice 8: a search failure returns an error mentioning the scope.
func TestRunSearchErrorMentionsScope(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", status: http.StatusUnprocessableEntity},
		},
	}
	c := fake.client(t)

	_, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err == nil {
		t.Fatal("Run: want error for failed search, got nil")
	}
	if !strings.Contains(err.Error(), "o/r") {
		t.Errorf("error = %q, want it to mention scope %q", err.Error(), "o/r")
	}
}

// Slice 9: invalid scope or no scopes -> error, with zero requests made.
func TestRunInvalidScopes(t *testing.T) {
	tests := []struct {
		name   string
		scopes []string
	}{
		{"no scopes", nil},
		{"three segments", []string{"a/b/c"}},
		{"empty scope", []string{""}},
		{"empty org", []string{"org:"}},
		{"org with repo", []string{"org:a/b"}},
		{"one bad among good", []string{"o/r", "a/b/c"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fake := &fakeGitHub{}
			c := fake.client(t)
			_, err := Run(context.Background(), c, Query{Scopes: tt.scopes}, testNow, Options{})
			if err == nil {
				t.Fatalf("Run(%v): want error, got nil", tt.scopes)
			}
			fake.mu.Lock()
			n := fake.requests
			fake.mu.Unlock()
			if n != 0 {
				t.Errorf("requests = %d, want 0 (validate before any request)", n)
			}
		})
	}
}

func TestRunEmptySearch(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{{match: "repo:o/r", items: []github.Issue{}}},
	}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Candidates) != 0 || res.Scanned != 0 || res.Errors != 0 || len(res.Rejected) != 0 {
		t.Errorf("Result = %+v, want empty", res)
	}
	if res.Candidates == nil {
		t.Error("Candidates = nil, want empty slice for JSON")
	}
	if res.Rejected == nil {
		t.Error("Rejected = nil, want empty map for JSON")
	}
}
