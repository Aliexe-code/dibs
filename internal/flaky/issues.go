// SPDX-License-Identifier: Apache-2.0

package flaky

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
)

// DefaultIssuesLimit is how many issues Issues returns when Limit <= 0.
const DefaultIssuesLimit = 20

// flakyLabels are the labels projects use for flaky-test issues.
var flakyLabels = []string{
	"flaky", "flaky-test", "flaky test", "flaky-tests", "flake",
	"kind/flake", "type/flake", "kind/flaky-test", "type/flaky-test", "type: flaky test", "area/flaky-test", "test-flake",
}

// flakyTitleSearch finds unlabelled flaky-test issues by their title.
const flakyTitleSearch = "flaky OR flake OR flaking in:title"

// Issue is a flaky-test issue and the Go tests its title names.
type Issue struct {
	check.Report
	Tests []string `json:"tests"` // Go test names found in the title, deduped, in order, never null
}

// IssuesResult is the outcome of Issues.
type IssuesResult struct {
	Issues   []Issue               `json:"issues"` // never null
	Scanned  int                   `json:"scanned"`
	Rejected map[check.Verdict]int `json:"rejected"`
	Errors   int                   `json:"errors"`
}

// IssuesOptions controls Issues.
type IssuesOptions struct {
	Limit    int  // <=0 means DefaultIssuesLimit
	FreeOnly bool // hide STALE-CLAIM issues
}

// testName matches a Go test name, with an optional subtest path.
var testName = regexp.MustCompile(`\bTest[A-Z0-9_]\w*(/[\w./-]+)?`)

// ExtractTests returns the Go test names in a title, deduped, in order. It is
// never nil. Trailing punctuation that ends a sentence ("TestA/sub.") is not
// part of the name.
func ExtractTests(title string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, m := range testName.FindAllString(title, -1) {
		m = strings.TrimRight(m, "./-")
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}

// Issues lists open flaky-test issues in repo that are free to take. It runs
// two searches, one by flaky labels and one by title text, and merges them:
// the label results first, then the title results not already found, cut to
// Limit. Scanned, Errors and Rejected are summed over both searches, so an
// issue that both searches find is counted twice.
func Issues(ctx context.Context, c *github.Client, repo string, opts IssuesOptions, now time.Time) (IssuesResult, error) {
	repo, err := github.ParseRepo(repo)
	if err != nil {
		return IssuesResult{}, err
	}
	if _, err := c.Repo(ctx, repo); err != nil {
		if errors.Is(err, github.ErrNotFound) {
			return IssuesResult{}, fmt.Errorf("%s: repository not found", repo)
		}
		return IssuesResult{}, fmt.Errorf("%s: %w", repo, err)
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = DefaultIssuesLimit
	}
	base := find.Query{Scopes: []string{repo}, Limit: limit}
	if opts.FreeOnly {
		base.Want = []check.Verdict{check.Free}
	}
	byLabel, byTitle := base, base
	byLabel.Labels = flakyLabels
	byTitle.Text = flakyTitleSearch

	res := IssuesResult{Issues: []Issue{}, Rejected: map[check.Verdict]int{}}
	seen := map[string]bool{}
	for _, q := range []find.Query{byLabel, byTitle} {
		found, err := find.Run(ctx, c, q, now, find.Options{})
		if err != nil {
			return IssuesResult{}, err
		}
		res.Scanned += found.Scanned
		res.Errors += found.Errors
		for v, n := range found.Rejected {
			res.Rejected[v] += n
		}
		for _, rep := range found.Candidates {
			if seen[rep.URL] {
				continue
			}
			seen[rep.URL] = true
			res.Issues = append(res.Issues, Issue{Report: rep, Tests: ExtractTests(rep.Title)})
		}
	}
	if len(res.Issues) > limit {
		res.Issues = res.Issues[:limit]
	}
	return res, nil
}
