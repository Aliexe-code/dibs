// SPDX-License-Identifier: Apache-2.0

package find

import (
	"context"
	"testing"

	"github.com/Aliexe-code/dibs/internal/github"
)

// pagedIssues is n free issues of repo, newest first.
func pagedIssues(repo string, n int) []github.Issue {
	items := make([]github.Issue, n)
	for i := range items {
		items[i] = issue(repo, n-i, "issue", daysAgo(i))
	}
	return items
}

func TestMoreReadsEveryPageOnce(t *testing.T) {
	fake := &fakeGitHub{searchRules: []searchRule{
		{match: "repo:o/big", items: pagedIssues("o/big", 120)},
		{match: "repo:o/small", items: pagedIssues("o/small", 3)},
	}}
	c, ctx := fake.client(t), context.Background()
	q := Query{Scopes: []string{"o/big", "o/small"}, Limit: 1000}

	first, err := Run(ctx, c, q, testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if first.Found != 123 || first.Scanned != 53 || first.Kept != 53 || !first.HasMore() {
		t.Fatalf("Run: found %d, scanned %d, kept %d, more %v", first.Found, first.Scanned, first.Kept, first.HasMore())
	}
	res := first
	for _, want := range []int{103, 123} {
		if res, err = More(ctx, c, res, q, testNow, Options{}); err != nil {
			t.Fatal(err)
		}
		if res.Scanned != want || res.Kept != want || len(res.Candidates) != want || res.Found != 123 {
			t.Fatalf("More: scanned %d, kept %d, listed %d, found %d; want %d of 123", res.Scanned, res.Kept, len(res.Candidates), res.Found, want)
		}
	}
	if res.HasMore() {
		t.Error("HasMore after the last page")
	}
	if n := len(fake.searchQueries); n != 4 { // two scopes, then two more pages of the big one
		t.Errorf("%d searches, want 4", n)
	}
	if len(first.Candidates) != 53 || first.Scanned != 53 {
		t.Error("More changed the result it was given")
	}
}

func TestMoreChecksWhatTheBudgetLeft(t *testing.T) {
	fake := &fakeGitHub{searchRules: []searchRule{{match: "repo:o/r", items: pagedIssues("o/r", 10)}}}
	c, ctx, q := fake.client(t), context.Background(), Query{Scopes: []string{"o/r"}}
	res, err := Run(ctx, c, q, testNow, Options{MaxRequests: 3})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Partial || res.Unchecked == 0 || !res.HasMore() {
		t.Fatalf("Run = partial %v, unchecked %d, more %v", res.Partial, res.Unchecked, res.HasMore())
	}
	if res, err = More(ctx, c, res, q, testNow, Options{}); err != nil {
		t.Fatal(err)
	}
	if res.Partial || res.Unchecked != 0 || res.Scanned != 10 || res.HasMore() {
		t.Errorf("More = partial %v, unchecked %d, scanned %d, more %v", res.Partial, res.Unchecked, res.Scanned, res.HasMore())
	}
}

func TestSearchTermsKeepBestMatchOrder(t *testing.T) {
	fake := &fakeGitHub{}
	if _, err := Run(context.Background(), fake.client(t), Query{Scopes: []string{"o/r"}, Text: "panic"}, testNow, Options{}); err != nil {
		t.Fatal(err)
	}
	if want := "repo:o/r is:issue is:open no:assignee -linked:pr panic"; fake.searchQueries[0] != want {
		t.Errorf("q = %q, want %q", fake.searchQueries[0], want)
	}
}
