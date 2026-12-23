// SPDX-License-Identifier: Apache-2.0

// Package find lists open issues that are actually free to work on, across
// one or more repositories or organisations. By default it keeps only FREE
// issues (see package check), newest opened first.
package find

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/par"
)

// Query describes a find search.
type Query struct {
	Scopes     []string        // "owner/repo", "org:owner", bare "owner" (treated as org:owner), or a github.com URL of either
	Labels     []string        // OR-ed: label:"a","b"
	Text       string          // extra search terms, appended verbatim
	Days       int             // >0: only issues updated in the last N days (updated:>=YYYY-MM-DD from now)
	Limit      int             // max candidates returned; <=0 means 20
	StaleAfter time.Duration   // passed to check.Evaluate; 0 means check.DefaultStaleAfter
	Want       []check.Verdict // verdicts to keep; empty means {check.Free}
}

// Result is the outcome of a find search.
type Result struct {
	Candidates []check.Report        `json:"candidates"`          // kept issues, sorted, at most Limit
	Scanned    int                   `json:"scanned"`             // issues evaluated
	Kept       int                   `json:"kept"`                // issues that passed the filter, before Limit
	Rejected   map[check.Verdict]int `json:"rejected"`            // count of evaluated issues dropped, by verdict
	Errors     int                   `json:"errors"`              // issues skipped because fetching their details failed; equals len(Failed)
	Failed     []FailedIssue         `json:"failed"`              // those issues, sorted by repo then number; never nil
	Partial    bool                  `json:"partial,omitempty"`   // the request budget stopped the scan
	Unchecked  int                   `json:"unchecked,omitempty"` // issues found but not checked because of the budget
	Found      int                   `json:"found"`               // issues GitHub says match the search, checked or not

	// Where More continues.
	next    []int           // per scope: the search page to read next; 0 means none is left
	seen    map[string]bool // html_url of every issue already found
	pending []github.Issue  // issues found but not checked because of the budget
}

// pageSize is how many issues per scope one Run or More reads. Each one costs
// two more requests to check.
const pageSize = 50

// HasMore reports whether More would find or check further issues.
func (r Result) HasMore() bool {
	return len(r.pending) > 0 || slices.ContainsFunc(r.next, func(page int) bool { return page > 0 })
}

var ownerOrRepoName = regexp.MustCompile(`^[\w.-]+$`)

// NormalizeScope turns a pasted github.com address into a scope: a repository
// URL ("https://github.com/owner/repo", with or without a trailing slash,
// ".git", or a deeper path such as "/issues") becomes "owner/repo"; an owner
// URL ("https://github.com/owner", ".../orgs/owner") becomes "owner"; an SSH
// remote ("git@github.com:owner/repo.git") becomes "owner/repo". Anything else
// is returned trimmed and otherwise unchanged, for renderScope to validate.
func NormalizeScope(scope string) string {
	s := strings.TrimSpace(scope)
	rest, ok := strings.CutPrefix(s, "git@github.com:")
	if !ok {
		rest = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
		rest = strings.TrimPrefix(rest, "www.")
		if rest, ok = strings.CutPrefix(rest, "github.com/"); !ok {
			return s
		}
	}
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) >= 2 && parts[0] == "orgs" {
		parts = parts[1:2]
	}
	if len(parts) > 2 {
		parts = parts[:2]
	}
	if len(parts) == 2 {
		parts[1] = strings.TrimSuffix(parts[1], ".git")
	}
	for _, p := range parts {
		if !ownerOrRepoName.MatchString(p) {
			return s
		}
	}
	return strings.Join(parts, "/")
}

// renderScope validates a scope and renders it as a search qualifier.
func renderScope(scope string) (string, error) {
	s := NormalizeScope(scope)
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

// Options controls how a scan runs, as opposed to what it looks for (Query).
// The zero value: no progress, no retries, no request budget.
type Options struct {
	// Progress is called after each scope search and after each checked
	// issue. It runs only on Run's own goroutine (the collector), never on a
	// worker, so a slow callback delays the collector but no request. Nil
	// means no progress.
	Progress func(Progress)
	// Retries is the number of extra attempts for a failed detail fetch
	// (timeline and comments), with 1s, 2s, 4s... of backoff. 0 means none.
	Retries int
	// MaxRequests, when above 0, stops the scan once this many requests were
	// sent during this Run and returns a partial result. The check happens
	// before each scope search, issue fetch and retry attempt, so work already
	// in flight (at most four issues) may overshoot the budget slightly.
	MaxRequests int64
	// Sleep waits between retry attempts. Nil means a real, ctx-aware sleep.
	Sleep func(context.Context, time.Duration) error
}

// Progress is a snapshot of a running scan. Every field only grows.
type Progress struct {
	Scopes, ScopesDone int   // scopes to search, and searched so far
	Total, Checked     int   // issues found so far, and issues whose check finished (ok or failed)
	Requests           int64 // requests sent by the client since Run started
}

// FailedIssue is an issue whose details could not be fetched.
type FailedIssue struct {
	Repo   string       `json:"repo"`
	Number int          `json:"number"`
	URL    string       `json:"url"`
	Err    string       `json:"error"` // short reason, one line
	issue  github.Issue // lets Retry re-check without searching again
}

// outcome is what one issue's check produced.
type outcome struct {
	report  check.Report
	err     error // non-nil: the details could not be fetched
	skipped bool  // the request budget stopped the check before it started
}

// scan carries what one Run (or Retry) needs to check issues.
type scan struct {
	c          *github.Client
	opts       Options
	now        time.Time
	staleAfter time.Duration
	base       int64 // requests already sent when the scan started
}

func newScan(c *github.Client, q Query, now time.Time, opts Options) *scan {
	staleAfter := q.StaleAfter
	if staleAfter == 0 {
		staleAfter = check.DefaultStaleAfter
	}
	return &scan{c: c, opts: opts, now: now, staleAfter: staleAfter, base: c.Stats().Sent}
}

// sent is the number of requests sent since the scan started.
func (s *scan) sent() int64 { return s.c.Stats().Sent - s.base }

// exhausted reports whether the request budget is used up.
func (s *scan) exhausted() bool {
	return s.opts.MaxRequests > 0 && s.sent() >= s.opts.MaxRequests
}

// report sends a snapshot to the Progress callback, if any.
func (s *scan) report(p Progress) {
	if s.opts.Progress == nil {
		return
	}
	p.Requests = s.sent()
	s.opts.Progress(p)
}

func (s *scan) sleep(ctx context.Context, d time.Duration) error {
	if s.opts.Sleep != nil {
		return s.opts.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// checkAll checks every issue, at most 4 in flight. Workers send their
// outcome to the collector (this goroutine), which counts them and reports
// progress; p carries the scope counts into every snapshot.
func (s *scan) checkAll(ctx context.Context, issues []github.Issue, p Progress) []outcome {
	type indexed struct {
		i int
		outcome
	}
	outs := make([]outcome, len(issues))
	ch := make(chan indexed, len(issues))
	go func() {
		par.ForEach(len(issues), 4, func(i int) {
			ch <- indexed{i, s.checkOne(ctx, issues[i])}
		})
		close(ch)
	}()
	p.Total = len(issues)
	for o := range ch {
		outs[o.i] = o.outcome
		p.Checked++
		s.report(p)
	}
	return outs
}

// checkOne evaluates one issue: it skips it when the budget is used up, and
// otherwise fetches its details, retrying per Options.Retries.
func (s *scan) checkOne(ctx context.Context, iss github.Issue) outcome {
	repo, err := iss.Repo()
	if err != nil {
		return outcome{err: err}
	}
	if s.exhausted() {
		return outcome{skipped: true}
	}
	for attempt := 0; ; attempt++ {
		timeline, comments, err := s.details(ctx, repo, iss.Number)
		if err == nil {
			return outcome{report: check.Evaluate(repo, iss, timeline, comments, s.now, s.staleAfter)}
		}
		if attempt >= s.opts.Retries || ctx.Err() != nil || s.exhausted() {
			return outcome{err: err}
		}
		if s.sleep(ctx, time.Second<<attempt) != nil || s.exhausted() {
			return outcome{err: err}
		}
	}
}

func (s *scan) details(ctx context.Context, repo string, number int) ([]github.TimelineEvent, []github.Comment, error) {
	timeline, err := s.c.Timeline(ctx, repo, number)
	if err != nil {
		return nil, nil, err
	}
	comments, err := s.c.Comments(ctx, repo, number)
	if err != nil {
		return nil, nil, err
	}
	return timeline, comments, nil
}

// failedIssue names an issue whose check failed.
func failedIssue(iss github.Issue, err error) FailedIssue {
	repo, _ := iss.Repo() // "" when the URL is unparseable, which is the failure itself
	return FailedIssue{
		Repo:   repo,
		Number: iss.Number,
		URL:    iss.HTMLURL,
		Err:    strings.Join(strings.Fields(err.Error()), " "),
		issue:  iss,
	}
}

func sortFailed(failed []FailedIssue) {
	sort.SliceStable(failed, func(i, j int) bool {
		if failed[i].Repo != failed[j].Repo {
			return failed[i].Repo < failed[j].Repo
		}
		return failed[i].Number < failed[j].Number
	})
}

// wantedVerdicts is the set of verdicts q keeps.
func wantedVerdicts(q Query) map[check.Verdict]bool {
	want := map[check.Verdict]bool{}
	if len(q.Want) == 0 {
		want[check.Free] = true
		return want
	}
	for _, v := range q.Want {
		want[v] = true
	}
	return want
}

// fold adds the checked outcomes into res: candidates, Scanned, Rejected and
// the failures. It returns the indexes of the issues the budget skipped.
func fold(res *Result, want map[check.Verdict]bool, issues []github.Issue, outs []outcome) (skipped []int) {
	for i, o := range outs {
		switch {
		case o.skipped:
			skipped = append(skipped, i)
		case o.err != nil:
			res.Failed = append(res.Failed, failedIssue(issues[i], o.err))
		default:
			res.Scanned++
			if want[o.report.Verdict] {
				res.Candidates = append(res.Candidates, o.report)
			} else {
				res.Rejected[o.report.Verdict]++
			}
		}
	}
	return skipped
}

// NewFor is how long after it was opened an issue counts as new. A week is
// long enough to see an issue before someone claims it, and short enough that
// "new" still means "nobody has had time to take it".
const NewFor = 7 * 24 * time.Hour

// IsNew reports whether r was opened less than NewFor before now.
func IsNew(r check.Report, now time.Time) bool {
	return !r.Created.IsZero() && now.Sub(r.Created) < NewFor
}

// Rank orders reports the way dibs shows them, in the CLI and the TUI alike:
// FREE first, then anything else (only seen when Query.Want asks for it);
// inside that the most recently opened issue first, because a fresh issue is
// the one most likely still free. Ties go to the most recent activity, then
// repo and number.
func Rank(cands []check.Report) {
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if ra, rb := verdictRank(a.Verdict), verdictRank(b.Verdict); ra != rb {
			return ra < rb
		}
		if !a.Created.Equal(b.Created) {
			return a.Created.After(b.Created)
		}
		if !a.LastActivity.Equal(b.LastActivity) {
			return a.LastActivity.After(b.LastActivity)
		}
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		return a.Number < b.Number
	})
}

// sortCandidates ranks reports (see Rank) and cuts them to limit.
func sortCandidates(cands []check.Report, limit int) []check.Report {
	Rank(cands)
	if limit <= 0 {
		limit = 20
	}
	if len(cands) > limit {
		cands = cands[:limit]
	}
	return cands
}

// Run searches the given scopes for issues that are actually free. It checks
// the first pageSize issues of each scope, newest opened first unless
// Query.Text is set; More continues from there.
//
// An exhausted request budget (Options.MaxRequests) is not an error: Run
// returns what it has with Partial set. Detail-fetch failures are listed in
// Result.Failed; only a failed search or an invalid query returns an error.
func Run(ctx context.Context, c *github.Client, q Query, now time.Time, opts Options) (Result, error) {
	if len(q.Scopes) == 0 {
		return Result{}, fmt.Errorf("find: at least one scope is required")
	}
	first := Result{Candidates: []check.Report{}, Rejected: map[check.Verdict]int{}, Failed: []FailedIssue{}}
	for range q.Scopes {
		first.next = append(first.next, 1)
	}
	return step(ctx, c, first, q, now, opts)
}

// More checks the next page of prev's search, plus any issue the request
// budget left unchecked, and returns prev with the outcome merged in. prev is
// not changed, and must come from Run, More or Retry with the same query, not
// from JSON. Partial and Unchecked describe this step only.
func More(ctx context.Context, c *github.Client, prev Result, q Query, now time.Time, opts Options) (Result, error) {
	if !prev.HasMore() {
		return prev, nil
	}
	return step(ctx, c, prev, q, now, opts)
}

// step reads the next search page of every scope that has one, checks what it
// found and merges it into a copy of prev.
func step(ctx context.Context, c *github.Client, prev Result, q Query, now time.Time, opts Options) (Result, error) {
	rendered := make([]string, len(q.Scopes))
	for i, scope := range q.Scopes {
		r, err := renderScope(scope)
		if err != nil {
			return Result{}, err
		}
		rendered[i] = r
	}
	s := newScan(c, q, now, opts)
	result := prev.clone()
	result.Partial, result.Unchecked = false, 0

	// Read one page of each scope, removing duplicates by html_url.
	issues := result.pending
	result.pending = nil
	p := Progress{Total: len(issues)}
	for _, page := range result.next {
		if page > 0 {
			p.Scopes++
		}
	}
	for i, scope := range q.Scopes {
		page := result.next[i]
		if page == 0 {
			continue
		}
		if s.exhausted() {
			result.Partial = true
			break
		}
		searchQ := rendered[i] + " is:issue is:open no:assignee -linked:pr"
		if len(q.Labels) > 0 {
			searchQ += ` label:"` + strings.Join(q.Labels, `","`) + `"`
		}
		if q.Days > 0 {
			searchQ += " updated:>=" + now.AddDate(0, 0, -q.Days).Format("2006-01-02")
		}
		if q.Text != "" {
			searchQ += " " + q.Text
		} else {
			// The order of the list, so a later page only adds older issues.
			// With search terms GitHub's best match decides what is read first.
			searchQ += " sort:created-desc"
		}
		res, err := c.SearchIssuesPage(ctx, searchQ, pageSize, page)
		if err != nil {
			return Result{}, fmt.Errorf("find %s: %w", scope, err)
		}
		if page == 1 {
			result.Found += res.TotalCount
		}
		result.next[i] = 0
		if len(res.Items) > 0 && page*pageSize < min(res.TotalCount, github.MaxSearchResults) {
			result.next[i] = page + 1
		}
		for _, iss := range res.Items {
			if result.seen[iss.HTMLURL] {
				continue
			}
			result.seen[iss.HTMLURL] = true
			issues = append(issues, iss)
		}
		p.ScopesDone++
		p.Total = len(issues)
		s.report(p)
	}

	before := len(result.Candidates)
	skipped := fold(&result, wantedVerdicts(q), issues, s.checkAll(ctx, issues, p))
	if len(skipped) > 0 {
		result.Partial = true
		result.Unchecked = len(skipped)
		for _, i := range skipped {
			result.pending = append(result.pending, issues[i])
		}
	}
	sortFailed(result.Failed)
	result.Errors = len(result.Failed)
	result.Kept += len(result.Candidates) - before
	result.Candidates = sortCandidates(result.Candidates, q.Limit)
	return result, nil
}

// clone copies everything a step or a retry changes, so the caller's Result
// stays valid when it fails.
func (r Result) clone() Result {
	r.Candidates = append([]check.Report{}, r.Candidates...)
	r.Failed = append([]FailedIssue{}, r.Failed...)
	r.next = slices.Clone(r.next)
	r.pending = slices.Clone(r.pending)
	rejected := make(map[check.Verdict]int, len(r.Rejected))
	maps.Copy(rejected, r.Rejected)
	r.Rejected = rejected
	seen := make(map[string]bool, len(r.seen))
	maps.Copy(seen, r.seen)
	r.seen = seen
	return r
}

// Retry re-checks the issues in prev.Failed with the same query rules and
// merges the outcome into prev: recovered issues become candidates (or
// rejections), Failed is replaced by what still fails, Scanned/Kept/Rejected/
// Errors are updated, and Candidates are re-sorted and cut to q.Limit.
//
// It never searches again: it uses the issue kept in each FailedIssue, so
// prev must come from Run or Retry, not from JSON. Partial and Unchecked are
// kept from prev. When the request budget stops the retry, the issues it did
// not reach stay in Failed.
func Retry(ctx context.Context, c *github.Client, prev Result, q Query, now time.Time, opts Options) (Result, error) {
	s := newScan(c, q, now, opts)
	issues := make([]github.Issue, len(prev.Failed))
	for i, f := range prev.Failed {
		issues[i] = f.issue
	}
	res := prev.clone()
	res.Failed = []FailedIssue{}

	keptBefore := len(res.Candidates)
	outs := s.checkAll(ctx, issues, Progress{})
	for _, i := range fold(&res, wantedVerdicts(q), issues, outs) {
		res.Failed = append(res.Failed, prev.Failed[i])
	}
	sortFailed(res.Failed)
	res.Errors = len(res.Failed)
	res.Kept = prev.Kept + len(res.Candidates) - keptBefore
	res.Candidates = sortCandidates(res.Candidates, q.Limit)
	return res, nil
}

// verdictRank orders FREE first, then anything else.
func verdictRank(v check.Verdict) int {
	if v == check.Free {
		return 0
	}
	return 1
}

// Summary describes a search in one line: how many issues were scanned, kept
// (and shown, when fewer) and dropped by verdict.
func (r Result) Summary() string {
	line := ScanSummary(r.Scanned, r.Kept, len(r.Candidates), r.Rejected, r.Errors)
	if r.Partial {
		line += " · partial: request budget reached"
		if r.Unchecked > 0 {
			line += fmt.Sprintf(" (%d unchecked)", r.Unchecked)
		}
	}
	return line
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
