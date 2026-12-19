// SPDX-License-Identifier: Apache-2.0

package mine

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/par"
)

const (
	defaultLimit  = 50
	maxLimit      = 100
	requestedPage = 30
	concurrency   = 4 // max PRs inspected at once
)

var validUser = regexp.MustCompile(`^[A-Za-z0-9-]+$`)

// Options controls Run.
type Options struct {
	User     string       // GitHub login; empty means the authenticated user (Client.Me)
	Limit    int          // max own PRs to inspect; <=0 means 50, capped at 100
	Progress func(Report) // optional snapshots, from the search result through enrichment
	Summary  bool         // skip activity history; intended for the fast TUI summary
}

// PR is one of your open pull requests and whose turn it is.
type PR struct {
	Repo    string    `json:"repo"`
	Number  int       `json:"number"`
	Title   string    `json:"title"`
	URL     string    `json:"url"`
	Updated time.Time `json:"updated"`
	Status  Status    `json:"status"`
}

// ReviewRequest is a pull request someone asked you to review.
type ReviewRequest struct {
	Repo    string    `json:"repo"`
	Number  int       `json:"number"`
	Title   string    `json:"title"`
	URL     string    `json:"url"`
	Author  string    `json:"author"`
	Updated time.Time `json:"updated"`
}

// Report is the result of Run.
type Report struct {
	User            string          `json:"user"`
	Mine            []PR            `json:"mine"`             // never null
	ReviewRequested []ReviewRequest `json:"review_requested"` // never null
	Notes           []string        `json:"notes,omitempty"`
}

// SummaryNote is the note of a report made with Options.Summary: its statuses
// come from less history than a full look at each PR.
const SummaryNote = "open a PR to check its full history"

// Run lists the user's open PRs, classifies each one, and lists the PRs
// where the user's review was requested. It only fetches; Classify decides.
func Run(ctx context.Context, c *github.Client, opts Options, now time.Time) (Report, error) {
	gate := make(chan struct{}, concurrency)
	user, err := resolveUser(ctx, c, opts.User, gate)
	if err != nil {
		return Report{}, err
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)

	rep := Report{User: user, Mine: []PR{}, ReviewRequested: []ReviewRequest{}}
	type reviewResult struct {
		asked []ReviewRequest
		notes []string
		err   error
	}
	res, err := gated(ctx, gate, func() (github.SearchResult, error) {
		return c.SearchIssues(ctx, "is:pr is:open author:"+user+" archived:false sort:updated-desc", limit)
	})
	if err != nil {
		return Report{}, fmt.Errorf("searching your open PRs: %w", err)
	}
	reviewsDone := make(chan reviewResult, 1)
	go func() {
		asked, notes, err := reviewRequests(ctx, c, user, gate)
		reviewsDone <- reviewResult{asked: asked, notes: notes, err: err}
	}()
	items := res.Items
	if len(items) > limit {
		items = items[:limit]
	}
	if res.TotalCount > limit {
		rep.Notes = append(rep.Notes, fmt.Sprintf("showing %d of %d open PRs", limit, res.TotalCount))
	}
	if opts.Summary {
		rep.Notes = append(rep.Notes, SummaryNote)
	}

	prs := make([]PR, len(items))
	for i, it := range items {
		repo, _ := it.Repo()
		prs[i] = PR{Repo: repo, Number: it.Number, Title: it.Title, URL: it.HTMLURL, Updated: it.UpdatedAt,
			Status: Status{On: OnUnknown, Reason: "loading…"}}
	}
	emit := func(values []PR) {
		if opts.Progress == nil {
			return
		}
		snapshot := rep
		snapshot.Mine = append([]PR(nil), values...)
		sortPRs(snapshot.Mine)
		opts.Progress(snapshot)
	}
	emit(prs)
	failed := make([]bool, len(items))
	var progressMu sync.Mutex
	par.ForEach(len(items), concurrency, func(i int) {
		pr, err := inspect(ctx, c, items[i], now, gate, opts.Summary)
		if err != nil {
			failed[i] = true
			pr.Status = Status{On: OnUnknown, Reason: "lookup failed: " + err.Error()}
		}
		progressMu.Lock()
		prs[i] = pr
		snapshot := append([]PR(nil), prs...)
		progressMu.Unlock()
		emit(snapshot)
	})
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	unknown := 0
	for _, f := range failed {
		if f {
			unknown++
		}
	}
	if unknown > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d %s could not be inspected", unknown, noun(unknown, "PR")))
	}
	sortPRs(prs)
	rep.Mine = prs

	reviewed := <-reviewsDone
	if reviewed.err != nil {
		return Report{}, reviewed.err
	}
	rep.ReviewRequested = reviewed.asked
	rep.Notes = append(rep.Notes, reviewed.notes...)
	emit(rep.Mine)
	return rep, nil
}

func gated[T any](ctx context.Context, gate chan struct{}, fn func() (T, error)) (T, error) {
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
		return fn()
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// noun returns word, pluralised with "s" unless n is 1.
func noun(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

// resolveUser validates a given login, or asks GitHub who the token belongs to.
func resolveUser(ctx context.Context, c *github.Client, user string, gate chan struct{}) (string, error) {
	if user != "" {
		if !validUser.MatchString(user) {
			return "", fmt.Errorf("invalid GitHub login %q", user)
		}
		return user, nil
	}
	me, err := gated(ctx, gate, func() (github.User, error) { return c.Me(ctx) })
	if err != nil {
		return "", fmt.Errorf("cannot tell who you are: pass --user or set GITHUB_TOKEN (%w)", err)
	}
	return me.Login, nil
}

// reviewRequests lists the PRs awaiting the user's review. A failed search
// or an unreadable item becomes a note; only context cancellation is an error.
func reviewRequests(ctx context.Context, c *github.Client, user string, gate chan struct{}) ([]ReviewRequest, []string, error) {
	out := []ReviewRequest{}
	var notes []string
	asked, err := gated(ctx, gate, func() (github.SearchResult, error) {
		return c.SearchIssues(ctx, "is:pr is:open review-requested:"+user+" archived:false sort:updated-desc", requestedPage)
	})
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err != nil {
		return out, []string{fmt.Sprintf("review requests unavailable: %v", err)}, nil
	}
	skipped := 0
	for _, it := range asked.Items {
		repo, err := it.Repo()
		if err != nil {
			skipped++
			continue
		}
		out = append(out, ReviewRequest{
			Repo: repo, Number: it.Number, Title: it.Title, URL: it.HTMLURL, Author: it.User.Login, Updated: it.UpdatedAt,
		})
	}
	if skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d review %s could not be read", skipped, noun(skipped, "request")))
	}
	return out, notes, nil
}

// inspect gathers the facts for one PR and classifies it. On error the
// returned PR still carries its identity so the caller can report it.
func inspect(ctx context.Context, c *github.Client, it github.Issue, now time.Time, gate chan struct{}, summary bool) (PR, error) {
	pr := PR{Number: it.Number, Title: it.Title, URL: it.HTMLURL, Updated: it.UpdatedAt}
	repo, err := it.Repo()
	if err != nil {
		return pr, err
	}
	pr.Repo = repo
	facts, err := gather(ctx, c, repo, it, gate, summary)
	if err != nil {
		return pr, err
	}
	pr.Status = Classify(facts, now)
	return pr, nil
}

// Refresh reads the full history of one PR, as Run does without Summary, and
// classifies it again. It is how the TUI completes a PR its fast summary may
// have misjudged. On error it returns pr unchanged.
func Refresh(ctx context.Context, c *github.Client, pr PR, now time.Time) (PR, error) {
	it := github.Issue{Number: pr.Number, Title: pr.Title, HTMLURL: pr.URL, UpdatedAt: pr.Updated}
	got, err := inspect(ctx, c, it, now, make(chan struct{}, concurrency), false)
	if err != nil {
		return pr, err
	}
	return got, nil
}

// gatherSummary completes f with only the decisive facts: reviews and checks.
// It skips comments, inline review comments and commits, so Activity stays
// empty and the classification can miss a newer reply; it is the TUI's fast path.
func gatherSummary(ctx context.Context, c *github.Client, repo string, number int, sha string, f Facts, gate chan struct{}) (Facts, error) {
	var reviews []github.Review
	var runs, statuses []github.CheckState
	var errs [3]error
	par.ForEach(3, 3, func(i int) {
		switch i {
		case 0:
			reviews, errs[i] = gated(ctx, gate, func() ([]github.Review, error) { return c.Reviews(ctx, repo, number) })
		case 1:
			runs, errs[i] = gated(ctx, gate, func() ([]github.CheckState, error) { return c.CheckRunStates(ctx, repo, sha) })
		case 2:
			statuses, errs[i] = gated(ctx, gate, func() ([]github.CheckState, error) { return c.StatusStates(ctx, repo, sha) })
		}
	})
	for _, err := range errs {
		if err != nil {
			return Facts{}, err
		}
	}
	f.Reviews = reviews
	for _, s := range append(runs, statuses...) {
		if strings.EqualFold(s.Name, "tide") {
			continue
		}
		f.Checks = append(f.Checks, s)
	}
	return f, nil
}

// gather fetches everything Classify needs for one PR. With summary it fetches
// only the PR, its reviews and its checks (see gatherSummary).
func gather(ctx context.Context, c *github.Client, repo string, it github.Issue, gate chan struct{}, summary bool) (Facts, error) {
	pr, err := gated(ctx, gate, func() (github.PullRequest, error) { return c.PullRequest(ctx, repo, it.Number) })
	if err != nil {
		return Facts{}, err
	}
	author := pr.User.Login
	if author == "" {
		author = it.User.Login
	}
	f := Facts{Author: author, Draft: pr.Draft, MergeableState: pr.MergeableState, CreatedAt: pr.CreatedAt}
	for _, u := range pr.RequestedReviewers {
		f.RequestedReviewers = append(f.RequestedReviewers, "@"+u.Login)
	}
	owner, _, _ := strings.Cut(repo, "/")
	for _, t := range pr.RequestedTeams {
		f.RequestedReviewers = append(f.RequestedReviewers, "@"+owner+"/"+t.Slug)
	}
	if summary {
		return gatherSummary(ctx, c, repo, it.Number, pr.Head.SHA, f, gate)
	}

	var reviews []github.Review
	var comments []github.Comment
	var reviewComments []github.ReviewComment
	var commits []github.PullCommit
	var detailErr [4]error
	par.ForEach(4, 4, func(i int) {
		switch i {
		case 0:
			reviews, detailErr[i] = gated(ctx, gate, func() ([]github.Review, error) { return c.Reviews(ctx, repo, it.Number) })
		case 1:
			comments, detailErr[i] = gated(ctx, gate, func() ([]github.Comment, error) { return c.Comments(ctx, repo, it.Number) })
		case 2:
			reviewComments, detailErr[i] = gated(ctx, gate, func() ([]github.ReviewComment, error) { return c.ReviewComments(ctx, repo, it.Number) })
		case 3:
			commits, detailErr[i] = gated(ctx, gate, func() ([]github.PullCommit, error) { return c.PullCommits(ctx, repo, it.Number) })
		}
	})
	for _, err := range detailErr {
		if err != nil {
			return Facts{}, err
		}
	}
	f.Reviews = reviews
	for _, cm := range comments {
		f.Activity = append(f.Activity, Activity{Login: cm.User.Login, Bot: cm.User.IsBot(), At: cm.CreatedAt, Kind: "comment"})
	}
	for _, rc := range reviewComments {
		f.Activity = append(f.Activity, Activity{Login: rc.User.Login, Bot: rc.User.IsBot(), At: rc.CreatedAt, Kind: "review-comment"})
	}
	for _, cm := range commits {
		a := Activity{Login: author, At: cm.Commit.Committer.Date, Kind: "commit"}
		if cm.Author != nil {
			a.Login, a.Bot = cm.Author.Login, cm.Author.IsBot()
		}
		f.Activity = append(f.Activity, a)
	}

	var runs []github.CheckState
	var statuses []github.CheckState
	var checkErr [2]error
	par.ForEach(2, 2, func(i int) {
		if i == 0 {
			runs, checkErr[i] = gated(ctx, gate, func() ([]github.CheckState, error) { return c.CheckRunStates(ctx, repo, pr.Head.SHA) })
		} else {
			statuses, checkErr[i] = gated(ctx, gate, func() ([]github.CheckState, error) { return c.StatusStates(ctx, repo, pr.Head.SHA) })
		}
	})
	for _, err := range checkErr {
		if err != nil {
			return Facts{}, err
		}
	}
	for _, s := range append(runs, statuses...) {
		// tide is Prow's merge queue, not CI: its status only mirrors
		// merge readiness (missing lgtm, merge conflict), which the other
		// rules already report more precisely.
		if strings.EqualFold(s.Name, "tide") {
			continue
		}
		f.Checks = append(f.Checks, s)
	}
	return f, nil
}

// sortPRs puts PRs on you first, then on others, then unknown; within a
// group the longest-stuck (oldest Since) first, then by repo and number.
func sortPRs(prs []PR) {
	group := func(p PR) int {
		switch p.Status.On {
		case OnYou:
			return 0
		case OnUnknown:
			return 2
		}
		return 1
	}
	sort.SliceStable(prs, func(i, j int) bool {
		a, b := prs[i], prs[j]
		if ga, gb := group(a), group(b); ga != gb {
			return ga < gb
		}
		if !a.Status.Since.Equal(b.Status.Since) {
			return a.Status.Since.Before(b.Status.Since)
		}
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		return a.Number < b.Number
	})
}
