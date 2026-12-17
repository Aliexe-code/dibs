// SPDX-License-Identifier: Apache-2.0

// Package check decides whether an issue is free to work on.
//
// Evaluate is a pure function over data already fetched from GitHub, so the
// decision logic is fully unit-testable; Run does the fetching.
package check

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// Verdict is the answer to "can I take this issue?".
type Verdict string

const (
	Free       Verdict = "FREE"
	Claimed    Verdict = "CLAIMED"
	StaleClaim Verdict = "STALE-CLAIM"
	HasOpenPR  Verdict = "HAS-OPEN-PR"
	MaybeFixed Verdict = "MAYBE-FIXED"
	Tracking   Verdict = "TRACKING"
	Closed     Verdict = "CLOSED"
)

// DefaultStaleAfter is how long a claimer may be silent before the claim counts as stale.
const DefaultStaleAfter = 21 * 24 * time.Hour

// LinkedPR is a pull request that references the issue.
type LinkedPR struct {
	Number  int       `json:"number"`
	Title   string    `json:"title"`
	State   string    `json:"state"` // open, closed, merged
	Author  string    `json:"author"`
	URL     string    `json:"url"`
	Updated time.Time `json:"updated"`
}

// Claim is someone who said, or was assigned, that they would work on the issue.
type Claim struct {
	User         string    `json:"user"`
	Via          string    `json:"via"` // "assigned" or "comment"
	Since        time.Time `json:"since"`
	LastActivity time.Time `json:"last_activity"`
	Stale        bool      `json:"stale"`
}

// Report is the full answer for one issue.
type Report struct {
	Repo           string           `json:"repo"`
	Number         int              `json:"number"`
	Title          string           `json:"title"`
	URL            string           `json:"url"`
	State          string           `json:"state"`
	Author         string           `json:"author"`
	Labels         []string         `json:"labels"`
	Comments       int              `json:"comments"` // total comment count on the issue
	Created        time.Time        `json:"created"`
	LastActivity   time.Time        `json:"last_activity"`
	Verdict        Verdict          `json:"verdict"`
	Advice         string           `json:"advice"`
	LinkedPRs      []LinkedPR       `json:"linked_prs"`
	Claims         []Claim          `json:"claims"`
	RecentComments []github.Comment `json:"recent_comments"`
}

// claimPattern matches comments where someone claims an issue.
var claimPattern = regexp.MustCompile(`(?im)` +
	`^\s*/assign\b` +
	`|\b(?:i['’]?ll|i will|i['’]?d (?:like|love) to|i would (?:like|love) to|can i|could i|may i|let me|i want to|i['’]?m going to)\s+(?:\w+\s+){0,3}?(?:work|take|pick|handle|fix|tackle|look into|try|send a pr|open a pr)\b` +
	`|\b(?:i['’]?m|i am|currently)\s+(?:\w+\s+){0,2}?working on (?:this|it|a fix|a pr)\b` +
	`|\bassign (?:this|it) to me\b` +
	`|\bi['’]?m on it\b`)

// IsClaim reports whether a comment body claims the issue.
func IsClaim(body string) bool {
	// Ignore quoted text ("> I'll take this") so quoting a claim is not a claim.
	var b strings.Builder
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), ">") {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	return claimPattern.MatchString(b.String())
}

var trackingWords = []string{"tracking", "tracked", "umbrella", "epic", "meta"}

// IsTracking reports whether the issue is an umbrella issue with many sub-tasks.
func IsTracking(issue github.Issue) bool {
	for _, l := range issue.Labels {
		name := strings.ToLower(l.Name)
		for _, w := range trackingWords {
			if strings.Contains(name, w) {
				return true
			}
		}
	}
	t := strings.ToLower(strings.TrimSpace(issue.Title))
	for _, p := range []string{"[meta]", "meta:", "[tracking]", "tracking issue", "tracking:", "[umbrella]", "umbrella:", "[epic]"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// Evaluate decides the verdict from already-fetched data.
func Evaluate(repo string, issue github.Issue, timeline []github.TimelineEvent, comments []github.Comment,
	now time.Time, staleAfter time.Duration) Report {

	r := Report{
		Repo: repo, Number: issue.Number, Title: issue.Title, URL: issue.HTMLURL, State: issue.State,
		Author: issue.User.Login, Created: issue.CreatedAt, LastActivity: issue.CreatedAt, Comments: issue.Comments,
		LinkedPRs: linkedPRs(timeline),
	}
	for _, l := range issue.Labels {
		r.Labels = append(r.Labels, l.Name)
	}
	for _, c := range comments {
		if c.CreatedAt.After(r.LastActivity) {
			r.LastActivity = c.CreatedAt
		}
	}
	r.Claims = claims(issue, timeline, comments, r.LinkedPRs, now, staleAfter)
	if n := len(comments); n > 3 {
		r.RecentComments = comments[n-3:]
	} else {
		r.RecentComments = comments
	}

	var open, merged int
	for _, pr := range r.LinkedPRs {
		switch pr.State {
		case "open":
			open++
		case "merged":
			merged++
		}
	}
	allStale := len(r.Claims) > 0
	for _, c := range r.Claims {
		allStale = allStale && c.Stale
	}

	switch {
	case issue.State == "closed":
		r.Verdict, r.Advice = Closed, "This issue is closed. Pick another one."
	case IsTracking(issue):
		r.Verdict, r.Advice = Tracking, "Umbrella issue: many PRs are expected. Claim one specific sub-task in a comment (e.g. \"I'll take package X\")."
	case open > 0:
		r.Verdict, r.Advice = HasOpenPR, "Someone has an open PR. Review or test it instead of competing; if it has stalled for weeks, offer to continue it with credit."
	case merged > 0:
		r.Verdict, r.Advice = MaybeFixed, "A linked PR was merged but the issue is still open. Check whether it is really fixed, or whether backports, docs, or a follow-up are missing."
	case len(r.Claims) > 0 && allStale:
		r.Verdict, r.Advice = StaleClaim, "Claimed, but the claimer has been silent for weeks. Ask them politely if they're still on it; if no answer within a week, ask a maintainer."
	case len(r.Claims) > 0:
		r.Verdict, r.Advice = Claimed, "Someone is on it. Leave it, or offer specific help (tests, reproduction, review)."
	default:
		r.Verdict, r.Advice = Free, "Looks free. Reproduce it on main first, then comment with the root cause and your proposed fix."
	}
	return r
}

// linkedPRs collects unique pull requests that cross-reference the issue.
func linkedPRs(timeline []github.TimelineEvent) []LinkedPR {
	seen := map[string]bool{}
	var prs []LinkedPR
	for _, ev := range timeline {
		if ev.Event != "cross-referenced" || ev.Source == nil || ev.Source.Issue == nil || !ev.Source.Issue.IsPR() {
			continue
		}
		pr := ev.Source.Issue
		if seen[pr.HTMLURL] {
			continue
		}
		seen[pr.HTMLURL] = true
		state := pr.State
		if pr.Merged() {
			state = "merged"
		}
		prs = append(prs, LinkedPR{Number: pr.Number, Title: pr.Title, State: state, Author: pr.User.Login,
			URL: pr.HTMLURL, Updated: pr.UpdatedAt})
	}
	sort.Slice(prs, func(i, j int) bool { return prs[i].Updated.After(prs[j].Updated) })
	return prs
}

// claims finds assignees and commenters who claimed the issue, with their latest activity.
func claims(issue github.Issue, timeline []github.TimelineEvent, comments []github.Comment, prs []LinkedPR,
	now time.Time, staleAfter time.Duration) []Claim {

	byUser := map[string]*Claim{}
	order := []string{}
	add := func(user, via string, at time.Time) {
		if c, ok := byUser[user]; ok {
			if c.Via != "assigned" && via == "assigned" {
				c.Via = via
			}
			return
		}
		byUser[user] = &Claim{User: user, Via: via, Since: at, LastActivity: at}
		order = append(order, user)
	}

	assignedAt := map[string]time.Time{}
	for _, ev := range timeline {
		if ev.Event == "assigned" && ev.Assignee != nil {
			assignedAt[ev.Assignee.Login] = ev.CreatedAt
		}
	}
	for _, a := range issue.Assignees {
		at, ok := assignedAt[a.Login]
		if !ok {
			at = issue.UpdatedAt // best guess when the timeline lacks the event
		}
		add(a.Login, "assigned", at)
	}
	for _, c := range comments {
		if !c.User.IsBot() && IsClaim(c.Body) {
			add(c.User.Login, "comment", c.CreatedAt)
		}
	}

	// Any later comment or PR by the claimer counts as activity.
	for _, c := range comments {
		if cl, ok := byUser[c.User.Login]; ok && c.CreatedAt.After(cl.LastActivity) {
			cl.LastActivity = c.CreatedAt
		}
	}
	for _, pr := range prs {
		if cl, ok := byUser[pr.Author]; ok && pr.Updated.After(cl.LastActivity) {
			cl.LastActivity = pr.Updated
		}
	}

	out := make([]Claim, 0, len(order))
	for _, u := range order {
		c := *byUser[u]
		c.Stale = now.Sub(c.LastActivity) >= staleAfter
		out = append(out, c)
	}
	return out
}

// Run fetches everything about one issue and evaluates it.
func Run(ctx context.Context, c *github.Client, ref github.IssueRef, now time.Time, staleAfter time.Duration) (Report, error) {
	var (
		wg       sync.WaitGroup
		issue    github.Issue
		timeline []github.TimelineEvent
		comments []github.Comment
		errs     [3]error
	)
	wg.Go(func() { issue, errs[0] = c.Issue(ctx, ref.Repo, ref.Number) })
	wg.Go(func() { timeline, errs[1] = c.Timeline(ctx, ref.Repo, ref.Number) })
	wg.Go(func() { comments, errs[2] = c.Comments(ctx, ref.Repo, ref.Number) })
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return Report{}, err
		}
	}
	return Evaluate(ref.Repo, issue, timeline, comments, now, staleAfter), nil
}
