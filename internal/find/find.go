// SPDX-License-Identifier: Apache-2.0

// Package find lists open issues that are actually free to work on, across
// one or more repositories or organisations.
package find

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

// Query describes a find search.
type Query struct {
	Scopes     []string        // "owner/repo", "org:owner", or bare "owner" (treated as org:owner)
	Labels     []string        // OR-ed: label:"a","b"
	Text       string          // extra search terms, appended verbatim
	Days       int             // >0: only issues updated in the last N days (updated:>=YYYY-MM-DD from now)
	Limit      int             // max candidates returned; <=0 means 20
	StaleAfter time.Duration   // passed to check.Evaluate; 0 means check.DefaultStaleAfter
	Want       []check.Verdict // verdicts to keep; empty means {check.Free, check.StaleClaim}
}

// Result is the outcome of a find search.
type Result struct {
	Candidates []check.Report        `json:"candidates"` // kept issues, sorted, at most Limit
	Scanned    int                   `json:"scanned"`    // issues evaluated
	Kept       int                   `json:"kept"`       // issues that passed the filter, before Limit
	Rejected   map[check.Verdict]int `json:"rejected"`   // count of evaluated issues dropped, by verdict
	Errors     int                   `json:"errors"`     // issues skipped because fetching their details failed
}

var ownerOrRepoName = regexp.MustCompile(`^[\w.-]+$`)

// renderScope validates a scope and renders it as a search qualifier.
func renderScope(scope string) (string, error) {
	s := strings.TrimSpace(scope)
	switch {
	case s == "":
		return "", fmt.Errorf("invalid scope %q: want owner/repo, org:owner, or owner", scope)
	case strings.HasPrefix(s, "org:"):
		owner := strings.TrimPrefix(s, "org:")
		if !ownerOrRepoName.MatchString(owner) {
			return "", fmt.Errorf("invalid scope %q: want owner/repo, org:owner, or owner", scope)
		}
		return "org:" + owner, nil
	case strings.Contains(s, "/"):
		parts := strings.Split(s, "/")
		if len(parts) != 2 || !ownerOrRepoName.MatchString(parts[0]) || !ownerOrRepoName.MatchString(parts[1]) {
			return "", fmt.Errorf("invalid scope %q: want owner/repo, org:owner, or owner", scope)
		}
		return "repo:" + s, nil
	case ownerOrRepoName.MatchString(s):
		return "org:" + s, nil
	default:
		return "", fmt.Errorf("invalid scope %q: want owner/repo, org:owner, or owner", scope)
	}
}

// Run searches the given scopes for issues that are actually free.
func Run(ctx context.Context, c *github.Client, q Query, now time.Time) (Result, error) {
	if len(q.Scopes) == 0 {
		return Result{}, fmt.Errorf("find: at least one scope is required")
	}
	rendered := make([]string, len(q.Scopes))
	for i, scope := range q.Scopes {
		r, err := renderScope(scope)
		if err != nil {
			return Result{}, err
		}
		rendered[i] = r
	}

	// Search each scope once, removing duplicates by html_url.
	seen := map[string]bool{}
	var issues []github.Issue
	for i, scope := range q.Scopes {
		searchQ := rendered[i] + " is:issue is:open no:assignee -linked:pr"
		if len(q.Labels) > 0 {
			searchQ += ` label:"` + strings.Join(q.Labels, `","`) + `"`
		}
		if q.Days > 0 {
			searchQ += " updated:>=" + now.AddDate(0, 0, -q.Days).Format("2006-01-02")
		}
		if q.Text != "" {
			searchQ += " " + q.Text
		}
		res, err := c.SearchIssues(ctx, searchQ, 50)
		if err != nil {
			return Result{}, fmt.Errorf("find %s: %w", scope, err)
		}
		for _, iss := range res.Items {
			if seen[iss.HTMLURL] {
				continue
			}
			seen[iss.HTMLURL] = true
			issues = append(issues, iss)
		}
	}

	staleAfter := q.StaleAfter
	if staleAfter == 0 {
		staleAfter = check.DefaultStaleAfter
	}

	// Fetch timeline and comments for each issue, at most 4 in flight.
	reports := make([]check.Report, len(issues))
	failed := make([]bool, len(issues))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, iss := range issues {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			repo, err := iss.Repo()
			if err != nil {
				failed[i] = true
				return
			}
			timeline, err := c.Timeline(ctx, repo, iss.Number)
			if err != nil {
				failed[i] = true
				return
			}
			comments, err := c.Comments(ctx, repo, iss.Number)
			if err != nil {
				failed[i] = true
				return
			}
			reports[i] = check.Evaluate(repo, iss, timeline, comments, now, staleAfter)
		})
	}
	wg.Wait()

	want := map[check.Verdict]bool{}
	if len(q.Want) == 0 {
		want[check.Free] = true
		want[check.StaleClaim] = true
	} else {
		for _, v := range q.Want {
			want[v] = true
		}
	}
	result := Result{Candidates: []check.Report{}, Rejected: map[check.Verdict]int{}}
	for i := range issues {
		if failed[i] {
			result.Errors++
			continue
		}
		result.Scanned++
		rep := reports[i]
		if want[rep.Verdict] {
			result.Candidates = append(result.Candidates, rep)
		} else {
			result.Rejected[rep.Verdict]++
		}
	}

	sort.Slice(result.Candidates, func(i, j int) bool {
		a, b := result.Candidates[i], result.Candidates[j]
		if ra, rb := verdictRank(a.Verdict), verdictRank(b.Verdict); ra != rb {
			return ra < rb
		}
		if !a.LastActivity.Equal(b.LastActivity) {
			return a.LastActivity.After(b.LastActivity)
		}
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		return a.Number < b.Number
	})

	result.Kept = len(result.Candidates)
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if len(result.Candidates) > limit {
		result.Candidates = result.Candidates[:limit]
	}
	return result, nil
}

// verdictRank orders FREE first, then STALE-CLAIM, then anything else.
func verdictRank(v check.Verdict) int {
	switch v {
	case check.Free:
		return 0
	case check.StaleClaim:
		return 1
	default:
		return 2
	}
}

// Summary describes a search in one line: how many issues were scanned, kept
// (and shown, when fewer) and dropped by verdict.
func (r Result) Summary() string {
	return ScanSummary(r.Scanned, r.Kept, len(r.Candidates), r.Rejected, r.Errors)
}

// ScanSummary is the one-line summary of a scan, shared by every command that
// scans issues: how many were scanned, kept (and shown, when fewer), and dropped by verdict.
func ScanSummary(scanned, kept, shown int, rejected map[check.Verdict]int, errs int) string {
	keptStr := fmt.Sprint(kept)
	if kept > shown {
		keptStr = fmt.Sprintf("%d (showing %d)", kept, shown)
	}
	return fmt.Sprintf("scanned %d issues · kept %s · dropped: %s · errors %d",
		scanned, keptStr, droppedSummary(rejected), errs)
}

func droppedSummary(rejected map[check.Verdict]int) string {
	if len(rejected) == 0 {
		return "none"
	}
	type entry struct {
		verdict check.Verdict
		count   int
	}
	entries := make([]entry, 0, len(rejected))
	for v, n := range rejected {
		entries = append(entries, entry{v, n})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].count != entries[j].count {
			return entries[i].count > entries[j].count
		}
		return entries[i].verdict < entries[j].verdict
	})
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = fmt.Sprintf("%s %d", e.verdict, e.count)
	}
	return strings.Join(parts, ", ")
}
