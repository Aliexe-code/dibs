// SPDX-License-Identifier: Apache-2.0

// Package health measures how welcoming a repository is to outside contributors.
//
// The statistics are pure functions over fetched data (see Summarize and
// FirstResponse) so they are unit-testable; Run does the fetching.
package health

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// responseSample bounds how many outside PRs are inspected for time-to-first-response,
// because each one costs two API calls.
const responseSample = 15

// outsideAssociations are author associations of people outside the project.
// Caveat: staff who hide their org membership also appear as CONTRIBUTOR.
var outsideAssociations = map[string]bool{
	"CONTRIBUTOR": true, "FIRST_TIME_CONTRIBUTOR": true, "FIRST_TIMER": true, "NONE": true,
}

// IsOutside reports whether an author association belongs to an outside contributor.
func IsOutside(association string) bool { return outsideAssociations[association] }

// Report summarizes a repository's health. Durations are in days; -1 means "no data".
type Report struct {
	Repo          string    `json:"repo"`
	Stars         int       `json:"stars"`
	Archived      bool      `json:"archived"`
	License       string    `json:"license"`
	LastPush      time.Time `json:"last_push"`
	LastRelease   string    `json:"last_release,omitempty"`
	LastReleaseAt time.Time `json:"last_release_at,omitzero"`
	WindowDays    int       `json:"window_days"`

	MergedPRs         int     `json:"merged_prs"`              // all merged PRs in the window
	OutsideMerged     int     `json:"outside_merged"`          // outside PRs merged (in the sample)
	OutsideAuthors    int     `json:"outside_authors"`         // distinct outside authors merged
	OutsideAcceptance float64 `json:"outside_acceptance"`      // merged / (merged + closed unmerged), 0..1
	MedianMergeDays   float64 `json:"median_merge_days"`       // outside PRs: opened -> merged
	MedianFirstReply  float64 `json:"median_first_reply_days"` // outside PRs: opened -> first maintainer response
	EasyIssues        int     `json:"easy_issues"`             // open, unassigned good-first-issue/help-wanted

	Score int      `json:"score"` // 0..100, see Score
	Notes []string `json:"notes,omitempty"`
}

// Stats is what Summarize derives from merged and closed-unmerged PRs.
type Stats struct {
	OutsideMerged     int
	OutsideAuthors    int
	OutsideAcceptance float64
	MedianMergeDays   float64
}

// Summarize computes outside-contributor statistics. Bots are ignored.
func Summarize(merged, closedUnmerged []github.Issue) Stats {
	s := Stats{OutsideAcceptance: -1, MedianMergeDays: -1}
	authors := map[string]bool{}
	var days []float64
	for _, pr := range merged {
		if pr.User.IsBot() || !IsOutside(pr.AuthorAssociation) {
			continue
		}
		s.OutsideMerged++
		authors[pr.User.Login] = true
		days = append(days, pr.ClosedAt.Sub(pr.CreatedAt).Hours()/24)
	}
	rejected := 0
	for _, pr := range closedUnmerged {
		if !pr.User.IsBot() && IsOutside(pr.AuthorAssociation) {
			rejected++
		}
	}
	s.OutsideAuthors = len(authors)
	if total := s.OutsideMerged + rejected; total > 0 {
		s.OutsideAcceptance = float64(s.OutsideMerged) / float64(total)
	}
	s.MedianMergeDays = Median(days)
	return s
}

// FirstResponse returns how long a PR waited for its first response from someone
// other than its author (a review or a comment, ignoring bots).
func FirstResponse(pr github.Issue, reviews []github.Review, comments []github.Comment) (time.Duration, bool) {
	var first time.Time
	consider := func(u github.User, at time.Time) {
		if u.Login == pr.User.Login || u.IsBot() || at.IsZero() {
			return
		}
		if first.IsZero() || at.Before(first) {
			first = at
		}
	}
	for _, r := range reviews {
		consider(r.User, r.SubmittedAt)
	}
	for _, c := range comments {
		consider(c.User, c.CreatedAt)
	}
	if first.IsZero() {
		return 0, false
	}
	return first.Sub(pr.CreatedAt), true
}

// Median returns the median of xs, or -1 when xs is empty.
func Median(xs []float64) float64 {
	if len(xs) == 0 {
		return -1
	}
	s := slices.Clone(xs)
	sort.Float64s(s)
	m := len(s) / 2
	if len(s)%2 == 1 {
		return s[m]
	}
	return (s[m-1] + s[m]) / 2
}

// Score condenses a report into 0..100: higher means friendlier to outside contributors.
// Weights: distinct outside authors 25, merge speed 25, first-reply speed 20,
// acceptance rate 20, recent activity 10. Missing data scores zero for that part.
func Score(r Report, now time.Time) int {
	score := 0.0
	score += 25 * min(float64(r.OutsideAuthors)/20, 1)
	if r.MedianFirstReply >= 0 {
		score += 20 * speed(r.MedianFirstReply, 1, 14)
	}
	if r.MedianMergeDays >= 0 {
		score += 25 * speed(r.MedianMergeDays, 2, 30)
	}
	if r.OutsideAcceptance >= 0 {
		score += 20 * r.OutsideAcceptance
	}
	if !r.Archived && now.Sub(r.LastPush) < 14*24*time.Hour {
		score += 10
	}
	return int(score + 0.5)
}

// speed maps days to 1 at or below good, 0 at or above bad, linear in between.
func speed(days, good, bad float64) float64 {
	switch {
	case days <= good:
		return 1
	case days >= bad:
		return 0
	}
	return (bad - days) / (bad - good)
}

// Run builds the health report for one repository.
func Run(ctx context.Context, c *github.Client, repo string, windowDays int, now time.Time) (Report, error) {
	since := now.AddDate(0, 0, -windowDays).Format("2006-01-02")
	meta, err := c.Repo(ctx, repo)
	if err != nil {
		if errors.Is(err, github.ErrNotFound) {
			return Report{}, fmt.Errorf("%s: repository not found", repo)
		}
		return Report{}, fmt.Errorf("%s: %w", repo, err)
	}
	r := Report{Repo: meta.FullName, Stars: meta.Stars, Archived: meta.Archived, LastPush: meta.PushedAt,
		WindowDays: windowDays, MedianFirstReply: -1}
	if meta.License != nil {
		r.License = meta.License.SPDX
	}

	var (
		wg                     sync.WaitGroup
		merged, closed         github.SearchResult
		easy                   github.SearchResult
		rel                    github.Release
		errM, errC, errE, errR error
	)
	wg.Go(func() {
		merged, errM = c.SearchIssues(ctx, fmt.Sprintf("repo:%s is:pr is:merged merged:>=%s", r.Repo, since), 100)
	})
	wg.Go(func() {
		closed, errC = c.SearchIssues(ctx, fmt.Sprintf("repo:%s is:pr is:closed is:unmerged closed:>=%s", r.Repo, since), 100)
	})
	wg.Go(func() {
		easy, errE = c.SearchIssues(ctx, fmt.Sprintf(`repo:%s is:issue is:open no:assignee label:"good first issue","help wanted","good-first-issue","help-wanted"`, r.Repo), 1)
	})
	wg.Go(func() { rel, errR = c.LatestRelease(ctx, r.Repo) })
	wg.Wait()
	for _, e := range []error{errM, errC, errE} {
		if e != nil {
			return Report{}, fmt.Errorf("%s: %w", r.Repo, e)
		}
	}
	if errR == nil {
		r.LastRelease, r.LastReleaseAt = rel.TagName, rel.PublishedAt
	}

	st := Summarize(merged.Items, closed.Items)
	r.MergedPRs, r.EasyIssues = merged.TotalCount, easy.TotalCount
	r.OutsideMerged, r.OutsideAuthors = st.OutsideMerged, st.OutsideAuthors
	r.OutsideAcceptance, r.MedianMergeDays = st.OutsideAcceptance, st.MedianMergeDays
	r.MedianFirstReply = firstReplyMedian(ctx, c, r.Repo, append(merged.Items, closed.Items...))

	if merged.TotalCount > len(merged.Items) {
		r.Notes = append(r.Notes, fmt.Sprintf("stats use the latest %d of %d merged PRs", len(merged.Items), merged.TotalCount))
	}
	if r.Archived {
		r.Notes = append(r.Notes, "repository is archived")
	}
	r.Score = Score(r, now)
	return r, nil
}

// firstReplyMedian samples the most recent outside PRs and returns the median days
// until someone other than the author responded. Errors on single PRs are skipped.
func firstReplyMedian(ctx context.Context, c *github.Client, repo string, prs []github.Issue) float64 {
	var sample []github.Issue
	for _, pr := range prs {
		if !pr.User.IsBot() && IsOutside(pr.AuthorAssociation) {
			sample = append(sample, pr)
		}
	}
	sort.Slice(sample, func(i, j int) bool { return sample[i].CreatedAt.After(sample[j].CreatedAt) })
	if len(sample) > responseSample {
		sample = sample[:responseSample]
	}

	days := make([]float64, len(sample))
	ok := make([]bool, len(sample))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, pr := range sample {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			reviews, err1 := c.Reviews(ctx, repo, pr.Number)
			comments, err2 := c.Comments(ctx, repo, pr.Number)
			if err1 != nil || err2 != nil {
				return
			}
			if d, found := FirstResponse(pr, reviews, comments); found {
				days[i], ok[i] = d.Hours()/24, true
			}
		})
	}
	wg.Wait()

	var got []float64
	for i := range days {
		if ok[i] {
			got = append(got, days[i])
		}
	}
	return Median(got)
}
