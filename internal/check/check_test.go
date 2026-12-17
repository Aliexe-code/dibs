// SPDX-License-Identifier: Apache-2.0

package check

import (
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

func TestIsClaim(t *testing.T) {
	tests := []struct {
		body string
		want bool
	}{
		{"/assign", true},
		{"/assign @me", true},
		{"I'll take this one", true},
		{"I’ll work on this", true},
		{"I will pick this up", true},
		{"I'd like to work on this issue", true},
		{"I would love to take a stab: I'd like to try this", true},
		{"Can I work on this?", true},
		{"could i take this?", true},
		{"Hi, may I work on it?", true},
		{"Let me take a look and fix this", true},
		{"I'm currently working on this", true},
		{"I am working on a fix", true},
		{"Please assign this to me", true},
		{"I'm on it", true},

		{"Thanks for the report!", false},
		{"This is a duplicate of #12", false},
		{"I think the root cause is in db.go", false},
		{"Who will work on this?", false},
		{"> I'll take this\n\nAre you still working on it?", false}, // quoting a claim is not a claim
		{"The assignee field is wrong", false},
	}
	for _, tt := range tests {
		if got := IsClaim(tt.body); got != tt.want {
			t.Errorf("IsClaim(%q) = %v, want %v", tt.body, got, tt.want)
		}
	}
}

func TestIsTracking(t *testing.T) {
	tests := []struct {
		title  string
		labels []string
		want   bool
	}{
		{"Unify testing framework", []string{"help wanted", "stage/tracked"}, true},
		{"[Meta] Created timestamp plan", nil, true},
		{"Tracking issue: remove v1 format", nil, true},
		{"Panic in Open", []string{"kind/bug"}, false},
		{"Metadata is lost on restart", nil, false}, // "meta" inside a word in the title is not a prefix match
	}
	for _, tt := range tests {
		is := github.Issue{Title: tt.title}
		for _, l := range tt.labels {
			is.Labels = append(is.Labels, github.Label{Name: l})
		}
		if got := IsTracking(is); got != tt.want {
			t.Errorf("IsTracking(%q, %v) = %v, want %v", tt.title, tt.labels, got, tt.want)
		}
	}
}

var now = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

func daysAgo(d int) time.Time { return now.AddDate(0, 0, -d) }

func user(login string) github.User { return github.User{Login: login, Type: "User"} }

func prEvent(number int, state string, merged bool, author string, updated time.Time) github.TimelineEvent {
	pr := &github.Issue{Number: number, State: state, User: user(author), UpdatedAt: updated,
		HTMLURL: "https://github.com/o/r/pull/" + string(rune('0'+number))}
	pr.PullRequest = &struct {
		MergedAt *time.Time `json:"merged_at"`
	}{}
	if merged {
		pr.PullRequest.MergedAt = &updated
	}
	ev := github.TimelineEvent{Event: "cross-referenced"}
	ev.Source = &struct {
		Issue *github.Issue `json:"issue"`
	}{Issue: pr}
	return ev
}

func comment(login, body string, at time.Time) github.Comment {
	return github.Comment{User: user(login), Body: body, CreatedAt: at}
}

func TestEvaluateVerdicts(t *testing.T) {
	open := github.Issue{Number: 7, Title: "Panic in Open", State: "open", User: user("reporter"), CreatedAt: daysAgo(60), UpdatedAt: daysAgo(1)}
	closed := open
	closed.State = "closed"
	tracking := open
	tracking.Labels = []github.Label{{Name: "stage/tracked"}}
	assigned := open
	assigned.Assignees = []github.User{user("alice")}

	tests := []struct {
		name     string
		issue    github.Issue
		timeline []github.TimelineEvent
		comments []github.Comment
		want     Verdict
	}{
		{"nothing happening", open, nil, []github.Comment{comment("bob", "Same here on v1.4", daysAgo(5))}, Free},
		{"closed wins over everything", closed, []github.TimelineEvent{prEvent(1, "open", false, "x", daysAgo(1))}, nil, Closed},
		{"tracking issue with open PRs", tracking, []github.TimelineEvent{prEvent(1, "open", false, "x", daysAgo(1))}, nil, Tracking},
		{"open PR", open, []github.TimelineEvent{prEvent(1, "open", false, "x", daysAgo(1))}, nil, HasOpenPR},
		{"closed unmerged PR only", open, []github.TimelineEvent{prEvent(1, "closed", false, "x", daysAgo(10))}, nil, Free},
		{"merged PR, issue still open", open, []github.TimelineEvent{prEvent(1, "closed", true, "x", daysAgo(3))}, nil, MaybeFixed},
		{"fresh comment claim", open, nil, []github.Comment{comment("bob", "I'll take this", daysAgo(3))}, Claimed},
		{"old comment claim", open, nil, []github.Comment{comment("bob", "I'll take this", daysAgo(40))}, StaleClaim},
		{"old claim but claimer active again", open, nil, []github.Comment{
			comment("bob", "I'll take this", daysAgo(40)),
			comment("bob", "Still on it, found the root cause", daysAgo(2)),
		}, Claimed},
		{"bot claim ignored", open, nil, []github.Comment{{User: github.User{Login: "k8s-ci-robot", Type: "Bot"}, Body: "/assign", CreatedAt: daysAgo(1)}}, Free},
		{"recently assigned", assigned, []github.TimelineEvent{{Event: "assigned", CreatedAt: daysAgo(2), Assignee: &github.User{Login: "alice"}}}, nil, Claimed},
		{"assigned long ago, silent", assigned, []github.TimelineEvent{{Event: "assigned", CreatedAt: daysAgo(90), Assignee: &github.User{Login: "alice"}}}, nil, StaleClaim},
		{"one fresh claim among stale ones", open, nil, []github.Comment{
			comment("bob", "can I work on this?", daysAgo(50)),
			comment("carol", "I'd like to work on this", daysAgo(4)),
		}, Claimed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Evaluate("o/r", tt.issue, tt.timeline, tt.comments, now, DefaultStaleAfter)
			if r.Verdict != tt.want {
				t.Fatalf("verdict = %s, want %s (claims=%+v prs=%+v)", r.Verdict, tt.want, r.Claims, r.LinkedPRs)
			}
			if r.Advice == "" {
				t.Error("advice is empty")
			}
		})
	}
}

func TestEvaluateDeduplicatesPRsAndKeepsLastThreeComments(t *testing.T) {
	issue := github.Issue{Number: 1, State: "open", CreatedAt: daysAgo(30)}
	ev := prEvent(5, "open", false, "x", daysAgo(1))
	var comments []github.Comment
	for i := 10; i > 0; i-- {
		comments = append(comments, comment("u", "note", daysAgo(i)))
	}
	r := Evaluate("o/r", issue, []github.TimelineEvent{ev, ev}, comments, now, DefaultStaleAfter)
	if len(r.LinkedPRs) != 1 {
		t.Errorf("linked PRs = %d, want 1 (duplicates must collapse)", len(r.LinkedPRs))
	}
	if len(r.RecentComments) != 3 || !r.RecentComments[2].CreatedAt.Equal(daysAgo(1)) {
		t.Errorf("recent comments = %+v, want the last 3", r.RecentComments)
	}
	if !r.LastActivity.Equal(daysAgo(1)) {
		t.Errorf("last activity = %v, want %v", r.LastActivity, daysAgo(1))
	}
}
