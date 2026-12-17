// SPDX-License-Identifier: Apache-2.0

package mine

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/find"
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
	User  string // GitHub login; empty means the authenticated user (Client.Me)
	Limit int    // max own PRs to inspect; <=0 means 50, capped at 100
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

// Run lists the user's open PRs, classifies each one, and lists the PRs
// where the user's review was requested. It only fetches; Classify decides.
func Run(ctx context.Context, c *github.Client, opts Options, now time.Time) (Report, error) {
	user := opts.User
	if user != "" && !validUser.MatchString(user) {
		return Report{}, fmt.Errorf("invalid GitHub login %q", user)
	}
	if user == "" {
		me, err := c.Me(ctx)
		if err != nil {
			return Report{}, fmt.Errorf("cannot tell who you are: pass --user or set GITHUB_TOKEN (%w)", err)
		}
		user = me.Login
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultLimit
	}
	limit = min(limit, maxLimit)

	rep := Report{User: user, Mine: []PR{}, ReviewRequested: []ReviewRequest{}}
	res, err := c.SearchIssues(ctx, "is:pr is:open author:"+user+" archived:false sort:updated-desc", limit)
	if err != nil {
		return Report{}, fmt.Errorf("searching your open PRs: %w", err)
	}
	items := res.Items
	if len(items) > limit {
		items = items[:limit]
	}
	if res.TotalCount > limit {
		rep.Notes = append(rep.Notes, fmt.Sprintf("showing %d of %d open PRs", limit, res.TotalCount))
	}

	prs := make([]PR, len(items))
	failed := make([]bool, len(items))
	par.ForEach(len(items), concurrency, func(i int) {
		it := items[i]
		prs[i] = PR{Number: it.Number, Title: it.Title, URL: it.HTMLURL, Updated: it.UpdatedAt}
		repo, err := find.RepoFromIssue(it.HTMLURL)
		if err == nil {
			prs[i].Repo = repo
			var facts Facts
			if facts, err = gather(ctx, c, repo, it); err == nil {
				prs[i].Status = Classify(facts, now)
				return
			}
		}
		failed[i] = true
		prs[i].Status = Status{On: "unknown", Reason: "lookup failed: " + err.Error()}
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
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d PRs could not be inspected", unknown))
	}
	sortPRs(prs)
	rep.Mine = prs

	asked, err := c.SearchIssues(ctx, "is:pr is:open review-requested:"+user+" archived:false sort:updated-desc", requestedPage)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if err != nil {
		rep.Notes = append(rep.Notes, fmt.Sprintf("review requests unavailable: %v", err))
	}
	for _, it := range asked.Items {
		repo, _ := find.RepoFromIssue(it.HTMLURL) // an unparseable URL leaves Repo empty
		rep.ReviewRequested = append(rep.ReviewRequested, ReviewRequest{
			Repo: repo, Number: it.Number, Title: it.Title, URL: it.HTMLURL, Author: it.User.Login, Updated: it.UpdatedAt,
		})
	}
	return rep, nil
}

// gather fetches everything Classify needs for one PR, sequentially.
func gather(ctx context.Context, c *github.Client, repo string, it github.Issue) (Facts, error) {
	pr, err := c.PullRequest(ctx, repo, it.Number)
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

	if f.Reviews, err = c.Reviews(ctx, repo, it.Number); err != nil {
		return Facts{}, err
	}
	comments, err := c.Comments(ctx, repo, it.Number)
	if err != nil {
		return Facts{}, err
	}
	for _, cm := range comments {
		f.Activity = append(f.Activity, Activity{Login: cm.User.Login, Bot: cm.User.IsBot(), At: cm.CreatedAt, Kind: "comment"})
	}
	rcs, err := c.ReviewComments(ctx, repo, it.Number)
	if err != nil {
		return Facts{}, err
	}
	for _, rc := range rcs {
		f.Activity = append(f.Activity, Activity{Login: rc.User.Login, Bot: rc.User.IsBot(), At: rc.CreatedAt, Kind: "review-comment"})
	}
	commits, err := c.PullCommits(ctx, repo, it.Number)
	if err != nil {
		return Facts{}, err
	}
	for _, cm := range commits {
		a := Activity{Login: author, At: cm.Commit.Committer.Date, Kind: "commit"}
		if cm.Author != nil {
			a.Login, a.Bot = cm.Author.Login, cm.Author.IsBot()
		}
		f.Activity = append(f.Activity, a)
	}

	runs, err := c.CheckRunStates(ctx, repo, pr.Head.SHA)
	if err != nil {
		return Facts{}, err
	}
	statuses, err := c.StatusStates(ctx, repo, pr.Head.SHA)
	if err != nil {
		return Facts{}, err
	}
	for _, s := range append(runs, statuses...) {
		// tide is Prow's merge queue, not CI: its status only mirrors
		// merge readiness (missing lgtm, merge conflict), which the other
		// rules already report more precisely.
		if strings.EqualFold(s.Name, "tide") {
			continue
		}
		f.Checks = append(f.Checks, Check{Name: s.Name, State: s.State})
	}
	return f, nil
}

// sortPRs puts PRs on you first, then on others, then unknown; within a
// group the longest-stuck (oldest Since) first, then by repo and number.
func sortPRs(prs []PR) {
	group := func(p PR) int {
		switch p.Status.On {
		case "you":
			return 0
		case "unknown":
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
