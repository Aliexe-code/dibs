// SPDX-License-Identifier: Apache-2.0

package flaky

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

var testNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func TestExtractTests(t *testing.T) {
	tests := []struct {
		title string
		want  []string
	}{
		{"Flaky TestMemberPromote in integration", []string{"TestMemberPromote"}},
		{"TestA and TestB/sub_case fail; TestA again", []string{"TestA", "TestB/sub_case"}},
		{"flaky: TestV3Watch/with.dots-and-dash, see #12", []string{"TestV3Watch/with.dots-and-dash"}},
		{"Flaky TestX/sub.", []string{"TestX/sub"}},
		{"pkg.TestDotted fails", []string{"TestDotted"}},
		{"Test_underscore and Test9 and TestÄ", []string{"Test_underscore", "Test9"}},
		{"the Testing framework, a Test, latest TestFoo", []string{"TestFoo"}},
		{"nothing here", []string{}},
		{"", []string{}},
	}
	for _, tt := range tests {
		got := ExtractTests(tt.title)
		if got == nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("ExtractTests(%q) = %#v, want %#v", tt.title, got, tt.want)
		}
	}
}

func issue(number int, title string, updated time.Time) github.Issue {
	return github.Issue{
		Number:    number,
		Title:     title,
		State:     "open",
		HTMLURL:   "https://github.com/o/r/issues/" + strconv.Itoa(number),
		User:      github.User{Login: "reporter", Type: "User"},
		CreatedAt: updated,
		UpdatedAt: updated,
	}
}

func daysAgo(d int) time.Time { return testNow.AddDate(0, 0, -d) }

// fakeGH serves the repo, search, timeline and comments endpoints.
type fakeGH struct {
	mu           sync.Mutex
	requests     int
	queries      []string
	repoStatus   int
	byLabel      []github.Issue // answers the label search
	byTitle      []github.Issue // answers the title-text search
	comments     map[int][]github.Comment
	timelineFail map[int]bool
}

func (f *fakeGH) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	return c
}

func (f *fakeGH) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests++
	f.mu.Unlock()
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	p := r.URL.Path
	switch {
	case p == "/repos/o/r":
		if f.repoStatus != 0 {
			http.Error(w, `{"message":"Not Found"}`, f.repoStatus)
			return
		}
		reply(map[string]any{"full_name": "o/r"})
	case p == "/search/issues":
		q := r.URL.Query().Get("q")
		f.mu.Lock()
		f.queries = append(f.queries, q)
		f.mu.Unlock()
		items := f.byTitle
		if strings.Contains(q, "label:") {
			items = f.byLabel
		}
		if items == nil {
			items = []github.Issue{}
		}
		reply(github.SearchResult{TotalCount: len(items), Items: items})
	case strings.HasSuffix(p, "/timeline"):
		n := numberIn(p)
		if f.timelineFail[n] {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		reply([]github.TimelineEvent{})
	case strings.HasSuffix(p, "/comments"):
		cs := f.comments[numberIn(p)]
		if cs == nil {
			cs = []github.Comment{}
		}
		reply(cs)
	default:
		http.NotFound(w, r)
	}
}

// numberIn extracts 12 from /repos/o/r/issues/12/timeline.
func numberIn(path string) int {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	n, _ := strconv.Atoi(parts[len(parts)-2])
	return n
}

func claim(login string, at time.Time) []github.Comment {
	return []github.Comment{{User: github.User{Login: login, Type: "User"}, Body: "I'll take this", CreatedAt: at}}
}

func numbers(res IssuesResult) []int {
	out := []int{}
	for _, i := range res.Issues {
		out = append(out, i.Number)
	}
	return out
}

func TestIssuesMergesAndDedupesByURL(t *testing.T) {
	f := &fakeGH{
		byLabel: []github.Issue{issue(1, "Flaky TestA", daysAgo(1)), issue(2, "Flaky TestB/sub", daysAgo(2))},
		byTitle: []github.Issue{issue(2, "Flaky TestB/sub", daysAgo(2)), issue(3, "flake in TestC and TestC", daysAgo(3))},
	}
	res, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(res); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Errorf("issues = %v, want [1 2 3]: label results first, then new title results", got)
	}
	if res.Scanned != 4 {
		t.Errorf("Scanned = %d, want 4 (issue 2 is scanned by both searches)", res.Scanned)
	}
	if !reflect.DeepEqual(res.Issues[2].Tests, []string{"TestC"}) {
		t.Errorf("Tests = %v", res.Issues[2].Tests)
	}
	if res.Issues[0].Verdict != check.Free {
		t.Errorf("verdict = %s", res.Issues[0].Verdict)
	}
}

func TestIssuesSearchQueries(t *testing.T) {
	f := &fakeGH{}
	if _, err := Issues(context.Background(), f.client(t), "https://github.com/o/r", IssuesOptions{}, testNow); err != nil {
		t.Fatal(err)
	}
	if len(f.queries) != 2 {
		t.Fatalf("queries = %q, want 2", f.queries)
	}
	for _, q := range f.queries {
		if !strings.Contains(q, "repo:o/r") {
			t.Errorf("query %q is not scoped to the repo", q)
		}
	}
	labels := `label:"flaky","flaky-test","flaky test","flaky-tests","flake","kind/flake","type/flake","kind/flaky-test","type/flaky-test","type: flaky test","area/flaky-test","test-flake"`
	if !strings.Contains(f.queries[0], labels) || strings.Contains(f.queries[0], "in:title") {
		t.Errorf("first query = %q, want the flaky labels only", f.queries[0])
	}
	if !strings.Contains(f.queries[1], "flaky OR flake OR flaking in:title") || strings.Contains(f.queries[1], "label:") {
		t.Errorf("second query = %q, want the title text search only", f.queries[1])
	}
}

func TestIssuesTruncatesToLimit(t *testing.T) {
	f := &fakeGH{
		byLabel: []github.Issue{issue(1, "TestA", daysAgo(1)), issue(2, "TestB", daysAgo(2))},
		byTitle: []github.Issue{issue(3, "TestC", daysAgo(3)), issue(4, "TestD", daysAgo(4))},
	}
	res, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{Limit: 3}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(res); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Errorf("issues = %v, want [1 2 3]", got)
	}
}

func TestIssuesDefaultLimitIs20(t *testing.T) {
	f := &fakeGH{}
	for i := 1; i <= 25; i++ {
		f.byLabel = append(f.byLabel, issue(i, "TestN", daysAgo(i)))
	}
	res, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != 20 {
		t.Errorf("issues = %d, want 20", len(res.Issues))
	}
}

func TestIssuesFreeOnly(t *testing.T) {
	f := &fakeGH{
		byLabel: []github.Issue{issue(1, "TestA", daysAgo(1)), issue(2, "TestB", daysAgo(2)), issue(3, "TestC", daysAgo(3))},
		byTitle: []github.Issue{issue(2, "TestB", daysAgo(2))},
		comments: map[int][]github.Comment{
			2: claim("stale", daysAgo(60)), // silent for weeks
			3: claim("busy", daysAgo(1)),   // fresh claim
		},
	}
	all, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(all); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Errorf("default issues = %v, want FREE and STALE-CLAIM", got)
	}
	free, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{FreeOnly: true}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(free); !reflect.DeepEqual(got, []int{1}) {
		t.Errorf("free-only issues = %v, want [1]", got)
	}
	want := map[check.Verdict]int{check.StaleClaim: 2, check.Claimed: 1}
	if !reflect.DeepEqual(free.Rejected, want) {
		t.Errorf("Rejected = %v, want %v (summed over both searches)", free.Rejected, want)
	}
}

func TestIssuesSumsErrors(t *testing.T) {
	f := &fakeGH{
		byLabel:      []github.Issue{issue(1, "TestA", daysAgo(1)), issue(2, "TestB", daysAgo(2))},
		byTitle:      []github.Issue{issue(2, "TestB", daysAgo(2))},
		timelineFail: map[int]bool{2: true},
	}
	res, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if res.Errors != 2 || res.Scanned != 1 || !reflect.DeepEqual(numbers(res), []int{1}) {
		t.Errorf("res = %+v, want 2 errors (one per search), 1 scanned, issue 1 only", res)
	}
}

func TestIssuesNeverNull(t *testing.T) {
	f := &fakeGH{byLabel: []github.Issue{issue(1, "no test names here", daysAgo(1))}}
	res, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	if !strings.Contains(string(b), `"tests":[]`) || !strings.Contains(string(b), `"rejected":{}`) {
		t.Errorf("json = %s", b)
	}
	empty, _ := Issues(context.Background(), (&fakeGH{}).client(t), "o/r", IssuesOptions{}, testNow)
	b, _ = json.Marshal(empty)
	if !strings.HasPrefix(string(b), `{"issues":[]`) {
		t.Errorf("empty json = %s", b)
	}
}

func TestIssuesRepoNotFound(t *testing.T) {
	f := &fakeGH{repoStatus: http.StatusNotFound}
	_, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err == nil || err.Error() != "o/r: repository not found" {
		t.Errorf("err = %v", err)
	}
	if len(f.queries) != 0 {
		t.Errorf("searched anyway: %q", f.queries)
	}
}

func TestIssuesRepoOtherError(t *testing.T) {
	f := &fakeGH{repoStatus: http.StatusInternalServerError}
	_, err := Issues(context.Background(), f.client(t), "o/r", IssuesOptions{}, testNow)
	if err == nil || !strings.HasPrefix(err.Error(), "o/r: ") || strings.Contains(err.Error(), "not found") {
		t.Errorf("err = %v", err)
	}
}

func TestIssuesInvalidRepoBeforeAnyRequest(t *testing.T) {
	f := &fakeGH{}
	c := f.client(t)
	for _, repo := range []string{"", "nope", "a/b/c"} {
		if _, err := Issues(context.Background(), c, repo, IssuesOptions{}, testNow); err == nil {
			t.Errorf("Issues(%q) succeeded", repo)
		}
	}
	if f.requests != 0 {
		t.Errorf("%d requests made for invalid repos", f.requests)
	}
}

func TestIssuesSearchFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search/issues" {
			http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	if _, err := Issues(context.Background(), c, "o/r", IssuesOptions{}, testNow); err == nil {
		t.Error("want an error when search fails")
	}
}

func TestIssuesSecondSearchFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/search/issues" && strings.Contains(r.URL.Query().Get("q"), "in:title") {
			http.Error(w, `{"message":"Validation Failed"}`, http.StatusUnprocessableEntity)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/search/issues" {
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	if _, err := Issues(context.Background(), c, "o/r", IssuesOptions{}, testNow); err == nil {
		t.Error("want an error when the second search fails")
	}
}
