// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// User is a GitHub account.
type User struct {
	Login string `json:"login"`
	Type  string `json:"type"` // "User", "Bot", "Organization"
}

// IsBot reports whether the account is an automation account.
func (u User) IsBot() bool {
	return u.Type == "Bot" || strings.HasSuffix(u.Login, "[bot]") || strings.HasSuffix(u.Login, "-bot") ||
		strings.HasSuffix(u.Login, "-robot")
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
	var r SearchResult
	v := url.Values{"q": {q}, "per_page": {strconv.Itoa(perPage)}}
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

// Reviews returns the reviews on a pull request (first page only; the earliest review is what matters).
func (c *Client) Reviews(ctx context.Context, fullName string, number int) ([]Review, error) {
	return GetAll[Review](ctx, c, fmt.Sprintf("repos/%s/pulls/%d/reviews", fullName, number), nil, 1)
}
