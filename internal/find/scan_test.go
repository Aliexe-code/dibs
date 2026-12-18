// SPDX-License-Identifier: Apache-2.0

package find

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// threeIssues returns a fake with three free issues in o/r (numbers 1..3).
func threeIssues() *fakeGitHub {
	return &fakeGitHub{
		searchRules: []searchRule{
			{match: "repo:o/r", items: []github.Issue{
				issue("o/r", 3, "Third", daysAgo(3)),
				issue("o/r", 1, "First", daysAgo(5)),
				issue("o/r", 2, "Second", daysAgo(4)),
			}},
		},
	}
}

// sleeps records the backoff durations passed to Options.Sleep without waiting.
type sleeps struct {
	mu sync.Mutex
	d  []time.Duration
}

func (s *sleeps) sleep(_ context.Context, d time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.d = append(s.d, d)
	return nil
}

func TestFailedIssuesAreNamedAndSorted(t *testing.T) {
	fake := threeIssues()
	fake.timelineGone = map[string]bool{"o/r#3": true, "o/r#2": true}
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Errors != 2 || len(res.Failed) != 2 {
		t.Fatalf("Errors = %d, Failed = %+v, want 2 each", res.Errors, res.Failed)
	}
	f := res.Failed[0]
	if f.Repo != "o/r" || f.Number != 2 || f.URL != "https://github.com/o/r/issues/2" {
		t.Errorf("Failed[0] = %+v, want o/r#2 with its URL", f)
	}
	if res.Failed[1].Number != 3 {
		t.Errorf("Failed[1].Number = %d, want 3 (sorted by number)", res.Failed[1].Number)
	}
	if !strings.Contains(f.Err, "not found") || strings.ContainsAny(f.Err, "\r\n") {
		t.Errorf("Err = %q, want a one-line reason mentioning not found", f.Err)
	}
}

func TestFailedSortedByRepoThenNumber(t *testing.T) {
	fake := &fakeGitHub{
		searchRules: []searchRule{{match: "org:o", items: []github.Issue{
			issue("o/b", 1, "B1", daysAgo(1)),
			issue("o/a", 10, "A10", daysAgo(1)),
			issue("o/a", 9, "A9", daysAgo(1)),
		}}},
		timelineGone: map[string]bool{"o/b#1": true, "o/a#10": true, "o/a#9": true},
	}
	res, err := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	var got []string
	for _, f := range res.Failed {
		got = append(got, f.Repo+"#"+itoa(f.Number))
	}
	if strings.Join(got, ",") != "o/a#9,o/a#10,o/b#1" {
		t.Errorf("Failed order = %v, want o/a#9,o/a#10,o/b#1", got)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestFailedIsEmptyArrayInJSON(t *testing.T) {
	res, err := Run(context.Background(), threeIssues().client(t), Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Failed == nil {
		t.Fatal("Failed = nil, want empty slice")
	}
	out, _ := json.Marshal(res)
	if !strings.Contains(string(out), `"failed":[]`) {
		t.Errorf("JSON = %s, want \"failed\":[]", out)
	}
	if strings.Contains(string(out), `"partial"`) || strings.Contains(string(out), `"unchecked"`) {
		t.Errorf("JSON = %s, partial/unchecked must be omitted when unset", out)
	}
}

func TestFailedJSONFields(t *testing.T) {
	fake := threeIssues()
	fake.timelineGone = map[string]bool{"o/r#1": true}
	res, _ := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}}, testNow, Options{})
	out, _ := json.Marshal(res.Failed)
	for _, want := range []string{`"repo":"o/r"`, `"number":1`, `"url":"https://github.com/o/r/issues/1"`, `"error":`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("JSON = %s, missing %s", out, want)
		}
	}
}

func TestRetriesRecoverTransientFailure(t *testing.T) {
	fake := threeIssues()
	fake.timelineFlaky = map[string]int{"o/r#2": 1}
	sl := &sleeps{}
	res, err := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}}, testNow,
		Options{Retries: 1, Sleep: sl.sleep})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Errors != 0 || len(res.Failed) != 0 || res.Scanned != 3 {
		t.Errorf("Errors=%d Failed=%v Scanned=%d, want 0, none, 3", res.Errors, res.Failed, res.Scanned)
	}
	if len(sl.d) != 1 || sl.d[0] != time.Second {
		t.Errorf("sleeps = %v, want [1s]", sl.d)
	}
}

func TestNoRetriesLeavesTransientFailure(t *testing.T) {
	fake := threeIssues()
	fake.timelineFlaky = map[string]int{"o/r#2": 1}
	sl := &sleeps{}
	res, _ := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}}, testNow, Options{Sleep: sl.sleep})
	if len(res.Failed) != 1 || res.Failed[0].Number != 2 {
		t.Errorf("Failed = %+v, want #2", res.Failed)
	}
	if len(sl.d) != 0 {
		t.Errorf("sleeps = %v, want none", sl.d)
	}
	if !strings.Contains(res.Failed[0].Err, "502") {
		t.Errorf("Err = %q, want the 502 status", res.Failed[0].Err)
	}
}

func TestPermanentFailureStaysAfterRetries(t *testing.T) {
	fake := threeIssues()
	fake.timelineGone = map[string]bool{"o/r#2": true}
	sl := &sleeps{}
	res, _ := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}}, testNow,
		Options{Retries: 2, Sleep: sl.sleep})
	if len(res.Failed) != 1 || res.Errors != 1 {
		t.Fatalf("Failed = %+v Errors = %d, want one failure", res.Failed, res.Errors)
	}
	if got := fake.hits("o/r#2"); got != 3 {
		t.Errorf("attempts = %d, want exactly 3 (1 + 2 retries)", got)
	}
	if len(sl.d) != 2 || sl.d[0] != time.Second || sl.d[1] != 2*time.Second {
		t.Errorf("sleeps = %v, want [1s 2s]", sl.d)
	}
}

func TestNoRetryWhenContextDone(t *testing.T) {
	fake := threeIssues()
	fake.timelineGone = map[string]bool{"o/r#2": true}
	ctx, cancel := context.WithCancel(context.Background())
	sl := &sleeps{}
	opts := Options{Retries: 3, Sleep: func(ctx context.Context, d time.Duration) error {
		cancel()
		return sl.sleep(ctx, d)
	}}
	res, _ := Run(ctx, fake.client(t), Query{Scopes: []string{"o/r"}}, testNow, opts)
	if got := fake.hits("o/r#2"); got > 2 {
		t.Errorf("attempts = %d, want no more retries once ctx is done", got)
	}
	if len(res.Failed) == 0 {
		t.Error("Failed empty, want the cancelled issue listed")
	}
}

func TestSummaryPartialSuffix(t *testing.T) {
	r := Result{Scanned: 1, Kept: 1, Candidates: nil}
	plain := r.Summary()
	r.Partial, r.Unchecked = true, 4
	got := r.Summary()
	if !strings.HasPrefix(got, plain) || !strings.HasSuffix(got, " · partial: request budget reached (4 unchecked)") {
		t.Errorf("Summary = %q, want %q + partial suffix", got, plain)
	}
}

// manyIssues returns a fake with n free issues in o/r, numbered 1..n.
func manyIssues(n int) *fakeGitHub {
	var items []github.Issue
	for i := 1; i <= n; i++ {
		items = append(items, issue("o/r", i, "Issue", daysAgo(i)))
	}
	return &fakeGitHub{searchRules: []searchRule{{match: "repo:o/r", items: items}}}
}

func TestProgressSnapshots(t *testing.T) {
	fake := manyIssues(9)
	fake.searchRules = append([]searchRule{
		{match: "repo:o/a", items: []github.Issue{issue("o/a", 1, "A", daysAgo(1))}},
	}, fake.searchRules...)
	c := fake.client(t)

	// calls and last are deliberately unsynchronised: -race fails the test if
	// Progress is ever called from two goroutines at once.
	var calls []Progress
	var last Progress
	opts := Options{Progress: func(p Progress) {
		calls = append(calls, p)
		last = p
	}}
	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/a", "o/r"}}, testNow, opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Scanned != 10 {
		t.Fatalf("Scanned = %d, want 10", res.Scanned)
	}
	if last.Scopes != 2 || last.ScopesDone != 2 || last.Total != 10 || last.Checked != 10 {
		t.Errorf("final = %+v, want 2/2 scopes, 10/10 issues", last)
	}
	if want := c.Stats().Sent; last.Requests != want {
		t.Errorf("final Requests = %d, want %d (client Sent)", last.Requests, want)
	}
	if len(calls) != 2+10 {
		t.Errorf("calls = %d, want 12 (2 scopes + 10 issues)", len(calls))
	}
	prev := Progress{}
	for i, p := range calls {
		if p.Scopes < prev.Scopes || p.ScopesDone < prev.ScopesDone || p.Total < prev.Total ||
			p.Checked < prev.Checked || p.Requests < prev.Requests {
			t.Errorf("call %d = %+v went backwards from %+v", i, p, prev)
		}
		prev = p
	}
}

func TestProgressRequestsAreRelativeToRunStart(t *testing.T) {
	fake := manyIssues(2)
	c := fake.client(t)
	if _, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{}); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	before := c.Stats().Sent
	var last Progress
	if _, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow,
		Options{Progress: func(p Progress) { last = p }}); err != nil {
		t.Fatalf("second Run: %v", err)
	}
	if want := c.Stats().Sent - before; last.Requests != want {
		t.Errorf("Requests = %d, want %d (delta of this run only)", last.Requests, want)
	}
}

func TestBudgetStopsScanWithPartialResult(t *testing.T) {
	fake := manyIssues(10)
	c := fake.client(t)

	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r"}}, testNow, Options{MaxRequests: 3})
	if err != nil {
		t.Fatalf("Run: %v, want a partial result and no error", err)
	}
	if !res.Partial || res.Unchecked == 0 {
		t.Errorf("Partial = %v Unchecked = %d, want partial with unchecked issues", res.Partial, res.Unchecked)
	}
	if got := res.Scanned + res.Errors + res.Unchecked; got != 10 {
		t.Errorf("Scanned+Errors+Unchecked = %d, want 10 issues found", got)
	}
	if !strings.Contains(res.Summary(), "partial: request budget reached") {
		t.Errorf("Summary = %q, want the partial note", res.Summary())
	}
	if len(res.Failed) != 0 {
		t.Errorf("Failed = %+v, want unchecked issues not counted as failed", res.Failed)
	}
}

func TestBudgetZeroMeansUnlimited(t *testing.T) {
	res, err := Run(context.Background(), manyIssues(10).client(t), Query{Scopes: []string{"o/r"}}, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Partial || res.Unchecked != 0 || res.Scanned != 10 {
		t.Errorf("Partial=%v Unchecked=%d Scanned=%d, want a full scan", res.Partial, res.Unchecked, res.Scanned)
	}
}

func TestBudgetEqualToFullScanIsNotPartial(t *testing.T) {
	full := manyIssues(5)
	if _, err := Run(context.Background(), full.client(t), Query{Scopes: []string{"o/r"}}, testNow, Options{}); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	need := int64(full.requests)

	res, err := Run(context.Background(), manyIssues(5).client(t), Query{Scopes: []string{"o/r"}}, testNow,
		Options{MaxRequests: need})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Partial || res.Unchecked != 0 || res.Scanned != 5 {
		t.Errorf("budget %d: Partial=%v Unchecked=%d Scanned=%d, want a complete scan", need, res.Partial, res.Unchecked, res.Scanned)
	}
}

func TestBudgetSkipsLaterScopes(t *testing.T) {
	fake := manyIssues(1)
	fake.searchRules = append(fake.searchRules, searchRule{match: "repo:o/b", items: []github.Issue{issue("o/b", 1, "B", daysAgo(1))}})
	c := fake.client(t)

	var last Progress
	res, err := Run(context.Background(), c, Query{Scopes: []string{"o/r", "o/b"}}, testNow,
		Options{MaxRequests: 1, Progress: func(p Progress) { last = p }})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(fake.searchQueries) != 1 {
		t.Errorf("searches = %v, want only the first scope", fake.searchQueries)
	}
	if !res.Partial || res.Unchecked != 1 {
		t.Errorf("Partial = %v Unchecked = %d, want partial with the one found issue unchecked", res.Partial, res.Unchecked)
	}
	if last.ScopesDone != 1 || last.Scopes != 2 {
		t.Errorf("progress = %+v, want 1 of 2 scopes searched", last)
	}
}

func TestBudgetStopsRetries(t *testing.T) {
	fake := threeIssues()
	fake.timelineGone = map[string]bool{"o/r#1": true}
	sl := &sleeps{}
	res, err := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}}, testNow,
		Options{Retries: 5, MaxRequests: 6, Sleep: sl.sleep})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got := fake.hits("o/r#1"); got >= 6 {
		t.Errorf("timeline attempts = %d, want the budget to stop the retries", got)
	}
	if len(res.Failed) != 1 {
		t.Errorf("Failed = %+v, want the issue listed as failed", res.Failed)
	}
}

// retryFake: four free issues, #4 fails once (502), #1 never works (404).
func retryFake() *fakeGitHub {
	var items []github.Issue
	for i := 1; i <= 4; i++ {
		items = append(items, issue("o/r", i, "Issue", daysAgo(6-i)))
	}
	return &fakeGitHub{
		searchRules:   []searchRule{{match: "repo:o/r", items: items}},
		timelineFlaky: map[string]int{"o/r#4": 1},
		timelineGone:  map[string]bool{"o/r#1": true},
	}
}

func TestRetryRecoversAndMerges(t *testing.T) {
	fake := retryFake()
	c := fake.client(t)
	q := Query{Scopes: []string{"o/r"}, Limit: 2}

	prev, err := Run(context.Background(), c, q, testNow, Options{})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prev.Failed) != 2 || prev.Scanned != 2 || prev.Kept != 2 {
		t.Fatalf("prev = Failed %d Scanned %d Kept %d, want 2, 2, 2", len(prev.Failed), prev.Scanned, prev.Kept)
	}
	searches := len(fake.searchQueries)

	res, err := Retry(context.Background(), c, prev, q, testNow, Options{})
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if len(fake.searchQueries) != searches {
		t.Errorf("searches = %d, want %d: Retry must not search", len(fake.searchQueries), searches)
	}
	if len(res.Failed) != 1 || res.Failed[0].Number != 1 || res.Errors != 1 {
		t.Errorf("Failed = %+v Errors = %d, want only #1 still failing", res.Failed, res.Errors)
	}
	if res.Scanned != 3 || res.Kept != 3 {
		t.Errorf("Scanned = %d Kept = %d, want 3, 3", res.Scanned, res.Kept)
	}
	// #4 is the most recent: it sorts first, and the list is cut to the limit of 2.
	if got := candidateNumbers(res); len(got) != 2 || got[0] != 4 || got[1] != 3 {
		t.Errorf("candidates = %v, want [4 3]", got)
	}
	if len(prev.Failed) != 2 || len(prev.Candidates) != 2 {
		t.Errorf("prev was modified: Failed %d Candidates %d", len(prev.Failed), len(prev.Candidates))
	}
}

func TestRetryCountsRejectedAndKeepsPartial(t *testing.T) {
	fake := &fakeGitHub{
		searchRules:   []searchRule{{match: "repo:o/r", items: []github.Issue{issue("o/r", 1, "Claimed", daysAgo(2))}}},
		timelines:     map[string][]github.TimelineEvent{"o/r#1": {openPREvent("o/r", 9, "bob", daysAgo(1))}},
		timelineFlaky: map[string]int{"o/r#1": 1},
	}
	c := fake.client(t)
	q := Query{Scopes: []string{"o/r"}}
	prev, _ := Run(context.Background(), c, q, testNow, Options{})
	prev.Partial, prev.Unchecked = true, 7

	res, err := Retry(context.Background(), c, prev, q, testNow, Options{})
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if res.Scanned != 1 || len(res.Failed) != 0 || res.Kept != 0 || len(res.Candidates) != 0 {
		t.Errorf("res = %+v, want one scanned and rejected issue", res)
	}
	if len(res.Rejected) != 1 {
		t.Errorf("Rejected = %v, want one entry", res.Rejected)
	}
	if !res.Partial || res.Unchecked != 7 {
		t.Errorf("Partial = %v Unchecked = %d, want kept from prev", res.Partial, res.Unchecked)
	}
}

func TestRetryProgress(t *testing.T) {
	fake := retryFake()
	c := fake.client(t)
	q := Query{Scopes: []string{"o/r"}}
	prev, _ := Run(context.Background(), c, q, testNow, Options{})

	var last Progress
	if _, err := Retry(context.Background(), c, prev, q, testNow, Options{Progress: func(p Progress) { last = p }}); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if last.Scopes != 0 || last.Total != 2 || last.Checked != 2 || last.Requests == 0 {
		t.Errorf("final = %+v, want Scopes 0, 2/2 issues and some requests", last)
	}
}

func TestRetryBudgetKeepsUnreachedIssuesFailed(t *testing.T) {
	fake := retryFake()
	c := fake.client(t)
	q := Query{Scopes: []string{"o/r"}}
	prev, _ := Run(context.Background(), c, q, testNow, Options{})

	res, err := Retry(context.Background(), c, prev, q, testNow, Options{MaxRequests: 1, Retries: 0})
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if got := res.Scanned + len(res.Failed); got != prev.Scanned+len(prev.Failed) {
		t.Errorf("Scanned+Failed = %d, want %d: no issue may vanish", got, prev.Scanned+len(prev.Failed))
	}
	if res.Errors != len(res.Failed) {
		t.Errorf("Errors = %d, want len(Failed) = %d", res.Errors, len(res.Failed))
	}
}

// hits is the number of timeline requests the fake saw for key.
func (f *fakeGitHub) hits(key string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.timelineHits[key]
}
