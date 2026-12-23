// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// User is a GitHub account.
type User struct {
	Login string `json:"login"`
	Type  string `json:"type"` // "User", "Bot", "Organization"
}

// knownBots are bot accounts registered as ordinary users whose logins the
// naming rules below cannot recognise.
var knownBots = map[string]bool{
	"claassistant":      true,
	"codecov-commenter": true,
	"coveralls":         true,
}

// IsBot reports whether the account is an automation account. It returns
// true when any of these hold (login comparisons are case-insensitive):
//
//   - u.Type is "Bot";
//   - the login ends with "[bot]" or is one of knownBots;
//   - the last segment of the login, split on '-' and '_', is exactly
//     "bot" or "robot";
//   - the login ends with "bot" immediately followed by digits, with an
//     optional single '-' or '_' between them;
//   - the first segment of the login is exactly "bot" and there is more
//     than one segment.
func (u User) IsBot() bool {
	if u.Type == "Bot" {
		return true
	}
	login := strings.ToLower(u.Login)
	if strings.HasSuffix(login, "[bot]") || knownBots[login] {
		return true
	}

	// Login ends with "bot", optionally one '-' or '_', then digits.
	end := len(login)
	for end > 0 && login[end-1] >= '0' && login[end-1] <= '9' {
		end--
	}
	if end < len(login) {
		prefix := login[:end]
		if n := len(prefix); n > 0 && (prefix[n-1] == '-' || prefix[n-1] == '_') {
			prefix = prefix[:n-1]
		}
		if strings.HasSuffix(prefix, "bot") {
			return true
		}
	}

	// Split on '-' and '_', preserving empty segments.
	var segments []string
	start := 0
	for i := 0; i < len(login); i++ {
		if login[i] == '-' || login[i] == '_' {
			segments = append(segments, login[start:i])
			start = i + 1
		}
	}
	segments = append(segments, login[start:])

	if last := segments[len(segments)-1]; last == "bot" || last == "robot" {
		return true
	}
	return len(segments) > 1 && segments[0] == "bot"
}

// Repo is the subset of repository metadata dibs uses.
type Repo struct {
	FullName string    `json:"full_name"`
	Stars    int       `json:"stargazers_count"`
	Archived bool      `json:"archived"`
	PushedAt time.Time `json:"pushed_at"`
	License  *struct {
		SPDX string `json:"spdx_id"`
	} `json:"license"`
}

// Release is a published release.
type Release struct {
	TagName     string    `json:"tag_name"`
	PublishedAt time.Time `json:"published_at"`
}

// Label is an issue label.
type Label struct {
	Name string `json:"name"`
}

// Issue is an issue or a pull request (the search and issues APIs return both).
type Issue struct {
	Number            int       `json:"number"`
	Title             string    `json:"title"`
	State             string    `json:"state"` // "open" or "closed"
	Body              string    `json:"body"`
	HTMLURL           string    `json:"html_url"`
	User              User      `json:"user"`
	Assignees         []User    `json:"assignees"`
	Labels            []Label   `json:"labels"`
	Comments          int       `json:"comments"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	ClosedAt          time.Time `json:"closed_at"`
	AuthorAssociation string    `json:"author_association"`
	PullRequest       *struct {
		MergedAt *time.Time `json:"merged_at"`
	} `json:"pull_request"`
}

// IsPR reports whether the issue is a pull request.
func (i Issue) IsPR() bool { return i.PullRequest != nil }

var repoPart = regexp.MustCompile(`^[\w.-]+$`)

// Repo extracts "owner/repo" from the issue's html_url.
func (i Issue) Repo() (string, error) {
	u, err := url.Parse(i.HTMLURL)
	if err != nil {
		return "", err
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || !repoPart.MatchString(parts[0]) || !repoPart.MatchString(parts[1]) {
		return "", fmt.Errorf("cannot parse repository from %q", i.HTMLURL)
	}
	return parts[0] + "/" + parts[1], nil
}

// Merged reports whether the pull request was merged.
func (i Issue) Merged() bool { return i.PullRequest != nil && i.PullRequest.MergedAt != nil }

// Comment is an issue comment.
type Comment struct {
	User              User      `json:"user"`
	Body              string    `json:"body"`
	CreatedAt         time.Time `json:"created_at"`
	AuthorAssociation string    `json:"author_association"`
}

// TimelineEvent is one entry of an issue timeline. Only fields dibs uses are decoded.
type TimelineEvent struct {
	Event     string    `json:"event"`
	CreatedAt time.Time `json:"created_at"`
	Assignee  *User     `json:"assignee"` // set on "assigned" events
	Actor     *User     `json:"actor"`
	CommitID  string    `json:"commit_id"`  // set on "referenced" events made by a commit
	CommitURL string    `json:"commit_url"` // API URL of that commit
	Source    *struct {
		Issue *Issue `json:"issue"`
	} `json:"source"`
}

// Review is a pull request review.
type Review struct {
	User        User      `json:"user"`
	State       string    `json:"state"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Commit is one commit from the list-commits endpoint. Author is nil when
// GitHub cannot map the commit to an account.
type Commit struct {
	SHA     string `json:"sha"`
	Author  *User  `json:"author"`
	Parents []struct {
		SHA string `json:"sha"`
	} `json:"parents"`
	Commit struct {
		Message string `json:"message"`
		Author  struct {
			Date time.Time `json:"date"`
		} `json:"author"`
	} `json:"commit"`
}

// PullRequest is a pull request as returned for a commit.
type PullRequest struct {
	Number   int        `json:"number"`
	User     User       `json:"user"`
	MergedAt *time.Time `json:"merged_at"` // nil when not merged
	Labels   []Label    `json:"labels"`
	Head     struct {
		SHA string `json:"sha"`
	} `json:"head"`

	// Details below are filled by Client.PullRequest, not by the list endpoints.
	Draft              bool      `json:"draft"`
	MergeableState     string    `json:"mergeable_state"`
	RequestedReviewers []User    `json:"requested_reviewers"`
	RequestedTeams     []Team    `json:"requested_teams"`
	CreatedAt          time.Time `json:"created_at"`
}

// Team is a team a review was requested from.
type Team struct {
	Slug string `json:"slug"`
}

// ReviewComment is an inline comment on a pull request diff.
type ReviewComment struct {
	User      User      `json:"user"`
	CreatedAt time.Time `json:"created_at"`
}

// PullCommit is one commit of a pull request. Author is nil when GitHub
// cannot map the commit to an account.
type PullCommit struct {
	Author *User `json:"author"`
	Commit struct {
		Committer struct {
			Date time.Time `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

// Check states reported by CheckRunStates and StatusStates.
const (
	CheckPass    = "pass"
	CheckFail    = "fail"
	CheckPending = "pending"
)

// CheckState is the name and state (CheckPass, CheckFail or CheckPending) of one check.
type CheckState struct {
	Name  string
	State string
}

// MaxSearchResults is how many results of one search GitHub serves, over all pages.
const MaxSearchResults = 1000

// SearchResult is a page of issue search results.
type SearchResult struct {
	TotalCount int     `json:"total_count"`
	Items      []Issue `json:"items"`
}

// Repo fetches repository metadata.
func (c *Client) Repo(ctx context.Context, fullName string) (Repo, error) {
	var r Repo
	err := c.Get(ctx, "repos/"+fullName, nil, &r)
	return r, err
}

// LatestRelease returns the latest release, or ErrNotFound if the repo has none.
func (c *Client) LatestRelease(ctx context.Context, fullName string) (Release, error) {
	var r Release
	err := c.Get(ctx, "repos/"+fullName+"/releases/latest", nil, &r)
	return r, err
}

// SearchIssues runs an issue/PR search and returns one page (up to perPage items, max 100).
func (c *Client) SearchIssues(ctx context.Context, q string, perPage int) (SearchResult, error) {
	return c.SearchIssuesPage(ctx, q, perPage, 1)
}

// SearchIssuesPage is SearchIssues for a later page; the first page is 1.
// GitHub serves only the first MaxSearchResults results of a search.
func (c *Client) SearchIssuesPage(ctx context.Context, q string, perPage, page int) (SearchResult, error) {
	var r SearchResult
	v := url.Values{"q": {q}, "per_page": {strconv.Itoa(perPage)}}
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	err := c.Get(ctx, "search/issues", v, &r)
	return r, err
}

// Issue fetches one issue or pull request.
func (c *Client) Issue(ctx context.Context, fullName string, number int) (Issue, error) {
	var i Issue
	err := c.Get(ctx, fmt.Sprintf("repos/%s/issues/%d", fullName, number), nil, &i)
	return i, err
}

// Comments returns all comments on an issue (up to 10 pages).
func (c *Client) Comments(ctx context.Context, fullName string, number int) ([]Comment, error) {
	return GetAll[Comment](ctx, c, fmt.Sprintf("repos/%s/issues/%d/comments", fullName, number), nil, 10)
}

// Timeline returns an issue's timeline events (up to 10 pages).
func (c *Client) Timeline(ctx context.Context, fullName string, number int) ([]TimelineEvent, error) {
	return GetAll[TimelineEvent](ctx, c, fmt.Sprintf("repos/%s/issues/%d/timeline", fullName, number), nil, 10)
}

// Reviews returns all reviews on a pull request (up to 10 pages).
func (c *Client) Reviews(ctx context.Context, fullName string, number int) ([]Review, error) {
	return GetAll[Review](ctx, c, fmt.Sprintf("repos/%s/pulls/%d/reviews", fullName, number), nil, 10)
}

// Contents fetches and decodes a file from a repository. It returns
// ErrNotFound when the path does not exist.
func (c *Client) Contents(ctx context.Context, fullName, path string) ([]byte, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	var resp struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := c.Get(ctx, fmt.Sprintf("repos/%s/contents/%s", fullName, strings.Join(parts, "/")), nil, &resp); err != nil {
		return nil, err
	}
	if resp.Content == "" {
		return nil, nil
	}
	if resp.Encoding != "" && resp.Encoding != "base64" {
		return nil, fmt.Errorf("github: unsupported content encoding %q for %s", resp.Encoding, path)
	}
	cleaned := strings.NewReplacer("\n", "", "\r", "").Replace(resp.Content)
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		if raw, rawErr := base64.RawStdEncoding.DecodeString(cleaned); rawErr == nil {
			return raw, nil
		}
		return nil, fmt.Errorf("github: decoding contents of %s: %w", path, err)
	}
	return decoded, nil
}

// Commits returns the first page (up to 100) of commits, newest first. An
// empty path or a zero since omits that filter.
func (c *Client) Commits(ctx context.Context, fullName, path string, since time.Time) ([]Commit, error) {
	q := url.Values{"per_page": {"100"}}
	if path != "" {
		q.Set("path", path)
	}
	if !since.IsZero() {
		q.Set("since", since.Format(time.RFC3339))
	}
	var commits []Commit
	err := c.Get(ctx, "repos/"+fullName+"/commits", q, &commits)
	return commits, err
}

// RecentPulls returns the first page of pull requests in the given state
// ("open", "closed" or "all"), most recently updated first, at most n of
// them. n <= 0 or n > 100 means 100. Closed pull requests include unmerged
// ones; check MergedAt.
func (c *Client) RecentPulls(ctx context.Context, fullName, state string, n int) ([]PullRequest, error) {
	if n <= 0 || n > 100 {
		n = 100
	}
	q := url.Values{
		"state":     {state},
		"sort":      {"updated"},
		"direction": {"desc"},
		"per_page":  {strconv.Itoa(n)},
	}
	var prs []PullRequest
	err := c.Get(ctx, "repos/"+fullName+"/pulls", q, &prs)
	if len(prs) > n {
		prs = prs[:n]
	}
	return prs, err
}

// CheckRunStates returns the check runs on a commit (first 100) with their
// state. A run that has not completed is pending; failure, timed_out,
// cancelled, action_required and startup_failure conclusions are failures;
// anything else passes.
func (c *Client) CheckRunStates(ctx context.Context, fullName, sha string) ([]CheckState, error) {
	var resp struct {
		CheckRuns []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"check_runs"`
	}
	q := url.Values{"per_page": {"100"}}
	if err := c.Get(ctx, fmt.Sprintf("repos/%s/commits/%s/check-runs", fullName, sha), q, &resp); err != nil {
		return nil, err
	}
	out := make([]CheckState, len(resp.CheckRuns))
	for i, cr := range resp.CheckRuns {
		state := CheckPass
		switch {
		case cr.Status != "completed":
			state = CheckPending
		case failedConclusions[cr.Conclusion]:
			state = CheckFail
		}
		out[i] = CheckState{Name: cr.Name, State: state}
	}
	return out, nil
}

var failedConclusions = map[string]bool{
	"failure": true, "timed_out": true, "cancelled": true, "action_required": true, "startup_failure": true,
}

// CheckRunNames returns the names of the check runs on a commit (first 100).
func (c *Client) CheckRunNames(ctx context.Context, fullName, sha string) ([]string, error) {
	states, err := c.CheckRunStates(ctx, fullName, sha)
	if err != nil {
		return nil, err
	}
	return checkNames(states), nil
}

// StatusStates returns the commit statuses on a commit with their state:
// failure and error fail, pending is pending, success passes.
func (c *Client) StatusStates(ctx context.Context, fullName, sha string) ([]CheckState, error) {
	var resp struct {
		Statuses []struct {
			Context string `json:"context"`
			State   string `json:"state"`
		} `json:"statuses"`
	}
	if err := c.Get(ctx, fmt.Sprintf("repos/%s/commits/%s/status", fullName, sha), nil, &resp); err != nil {
		return nil, err
	}
	out := make([]CheckState, len(resp.Statuses))
	for i, s := range resp.Statuses {
		state := CheckPass
		switch s.State {
		case "failure", "error":
			state = CheckFail
		case "pending":
			state = CheckPending
		}
		out[i] = CheckState{Name: s.Context, State: state}
	}
	return out, nil
}

// StatusContexts returns the contexts of the commit statuses on a commit.
func (c *Client) StatusContexts(ctx context.Context, fullName, sha string) ([]string, error) {
	states, err := c.StatusStates(ctx, fullName, sha)
	if err != nil {
		return nil, err
	}
	return checkNames(states), nil
}

func checkNames(states []CheckState) []string {
	names := make([]string, len(states))
	for i, s := range states {
		names[i] = s.Name
	}
	return names
}

// CommitPulls returns the pull requests associated with a commit.
func (c *Client) CommitPulls(ctx context.Context, fullName, sha string) ([]PullRequest, error) {
	var prs []PullRequest
	err := c.Get(ctx, fmt.Sprintf("repos/%s/commits/%s/pulls", fullName, sha), nil, &prs)
	return prs, err
}

// Me returns the authenticated user.
func (c *Client) Me(ctx context.Context) (User, error) {
	c.meMu.Lock()
	defer c.meMu.Unlock()
	if c.meOK {
		return c.me, nil
	}
	var u User
	err := c.Get(ctx, "user", nil, &u)
	if err == nil {
		c.me = u
		c.meOK = true
	}
	return u, err
}

// PullRequest fetches one pull request with its details (draft flag,
// mergeable state, requested reviewers).
func (c *Client) PullRequest(ctx context.Context, fullName string, number int) (PullRequest, error) {
	var pr PullRequest
	err := c.Get(ctx, fmt.Sprintf("repos/%s/pulls/%d", fullName, number), nil, &pr)
	return pr, err
}

// ReviewComments returns all inline review comments on a pull request (up to 10 pages).
func (c *Client) ReviewComments(ctx context.Context, fullName string, number int) ([]ReviewComment, error) {
	return GetAll[ReviewComment](ctx, c, fmt.Sprintf("repos/%s/pulls/%d/comments", fullName, number), nil, 10)
}

// PullCommits returns the commits of a pull request (up to 3 pages).
func (c *Client) PullCommits(ctx context.Context, fullName string, number int) ([]PullCommit, error) {
	return GetAll[PullCommit](ctx, c, fmt.Sprintf("repos/%s/pulls/%d/commits", fullName, number), nil, 3)
}
