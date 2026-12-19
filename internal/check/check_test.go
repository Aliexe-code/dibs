// SPDX-License-Identifier: Apache-2.0

package check

import (
	"encoding/json"
	"strings"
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

func commitRef(sha string, at time.Time) github.TimelineEvent {
	return github.TimelineEvent{Event: "referenced", CreatedAt: at, CommitID: sha,
		CommitURL: "https://github.com/o/r/commit/" + sha, Actor: &github.User{Login: "dev"}}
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
		{"open PR beats a claim comment", open, []github.TimelineEvent{prEvent(1, "open", false, "bob", daysAgo(1))},
			[]github.Comment{comment("bob", "I'll take this", daysAgo(3))}, HasOpenPR},
		{"PR linked in the Development sidebar", open, []github.TimelineEvent{{Event: "connected", CreatedAt: daysAgo(2)}}, nil, HasOpenPR},
		{"sidebar link removed again", open, []github.TimelineEvent{
			{Event: "connected", CreatedAt: daysAgo(5)}, {Event: "disconnected", CreatedAt: daysAgo(2)},
		}, nil, Free},
		{"closed unmerged PR only", open, []github.TimelineEvent{prEvent(1, "closed", false, "x", daysAgo(10))}, nil, Free},
		{"merged PR, issue still open", open, []github.TimelineEvent{prEvent(1, "closed", true, "x", daysAgo(3))}, nil, MaybeFixed},
		{"commit references the issue", open, []github.TimelineEvent{commitRef("abc123", daysAgo(4))}, nil, HasCommit},
		{"old commit still counts", open, []github.TimelineEvent{commitRef("abc123", daysAgo(400))}, nil, HasCommit},
		{"referenced without a commit is not work", open, []github.TimelineEvent{{Event: "referenced", CreatedAt: daysAgo(4)}}, nil, Free},
		{"mentioned in another issue is not work", open, []github.TimelineEvent{{Event: "mentioned", CreatedAt: daysAgo(4)}}, nil, Free},
		{"recently assigned", assigned, []github.TimelineEvent{{Event: "assigned", CreatedAt: daysAgo(2), Assignee: &github.User{Login: "alice"}}}, nil, Claimed},
		{"assigned long ago, silent, is still taken", assigned, []github.TimelineEvent{{Event: "assigned", CreatedAt: daysAgo(90), Assignee: &github.User{Login: "alice"}}}, nil, Claimed},
		{"assigned beats a commit", assigned, []github.TimelineEvent{commitRef("abc123", daysAgo(4))}, nil, Claimed},

		// A comment alone is talk, not work: it never hides an issue.
		{"fresh claim comment stays free", open, nil, []github.Comment{comment("bob", "I'll take this", daysAgo(3))}, Free},
		{"old claim comment stays free", open, nil, []github.Comment{comment("bob", "I'd like to work on this", daysAgo(40))}, Free},
		{"several claim comments stay free", open, nil, []github.Comment{
			comment("bob", "can I work on this?", daysAgo(50)),
			comment("carol", "/assign", daysAgo(4)),
		}, Free},
		{"bot claim ignored", open, nil, []github.Comment{{User: github.User{Login: "k8s-ci-robot", Type: "Bot"}, Body: "/assign", CreatedAt: daysAgo(1)}}, Free},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Evaluate("o/r", tt.issue, tt.timeline, tt.comments, now, DefaultStaleAfter)
			if r.Verdict != tt.want {
				t.Fatalf("verdict = %s, want %s (claims=%+v prs=%+v commits=%+v)", r.Verdict, tt.want, r.Claims, r.LinkedPRs, r.Commits)
			}
			if r.Advice == "" {
				t.Error("advice is empty")
			}
		})
	}
}

func TestEvaluateRecordsCommits(t *testing.T) {
	issue := github.Issue{Number: 1, State: "open", CreatedAt: daysAgo(30)}
	r := Evaluate("o/r", issue, []github.TimelineEvent{
		commitRef("aaa", daysAgo(9)), commitRef("bbb", daysAgo(2)), commitRef("aaa", daysAgo(9)),
	}, nil, now, DefaultStaleAfter)
	if len(r.Commits) != 2 || r.Commits[0].SHA != "bbb" || r.Commits[1].SHA != "aaa" {
		t.Fatalf("commits = %+v, want bbb then aaa, duplicates collapsed", r.Commits)
	}
	if r.Commits[0].URL == "" || r.Commits[0].Actor != "dev" || !r.Commits[0].At.Equal(daysAgo(2)) {
		t.Errorf("commit = %+v, want url, actor and time", r.Commits[0])
	}
}

func TestEvaluateAssigneeStaleAdvice(t *testing.T) {
	issue := github.Issue{Number: 1, State: "open", CreatedAt: daysAgo(100), Assignees: []github.User{user("alice")}}
	silent := Evaluate("o/r", issue, []github.TimelineEvent{{Event: "assigned", CreatedAt: daysAgo(90), Assignee: &github.User{Login: "alice"}}}, nil, now, DefaultStaleAfter)
	busy := Evaluate("o/r", issue, []github.TimelineEvent{{Event: "assigned", CreatedAt: daysAgo(2), Assignee: &github.User{Login: "alice"}}}, nil, now, DefaultStaleAfter)
	if silent.Advice == busy.Advice {
		t.Errorf("a silent assignee should get different advice than an active one: %q", silent.Advice)
	}
	if len(silent.Claims) != 1 || !silent.Claims[0].Stale {
		t.Errorf("claims = %+v, want alice, stale", silent.Claims)
	}
}

func TestClaimHint(t *testing.T) {
	open := github.Issue{Number: 7, State: "open", CreatedAt: daysAgo(60)}
	assigned := open
	assigned.Assignees = []github.User{user("bob")}
	tests := []struct {
		name     string
		issue    github.Issue
		comments []github.Comment
		want     string
	}{
		{"no comments", open, nil, ""},
		{"ordinary comment", open, []github.Comment{comment("bob", "Same here", daysAgo(3))}, ""},
		{"one claim", open, []github.Comment{comment("bob", "I'll take this", daysAgo(3))}, "claim comment 3d ago"},
		{"latest claim wins", open, []github.Comment{
			comment("bob", "can I work on this?", daysAgo(50)),
			comment("carol", "I'd like to work on this", daysAgo(4)),
		}, "claim comment 4d ago"},
		{"assignee's own claim is not a comment claim", assigned, []github.Comment{comment("bob", "I'll take this", daysAgo(3))}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Evaluate("o/r", tt.issue, nil, tt.comments, now, DefaultStaleAfter)
			if got := r.ClaimHint(now); got != tt.want {
				t.Errorf("ClaimHint = %q, want %q", got, tt.want)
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

func TestCommitHTMLURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://api.github.com/repos/o/r/commits/abc": "https://github.com/o/r/commit/abc",
		"https://github.com/o/r/commit/abc":            "https://github.com/o/r/commit/abc",
		"":                                             "",
	} {
		if got := commitHTMLURL(in); got != want {
			t.Errorf("commitHTMLURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRecentCommentsLeaveOutBots(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	var cs []github.Comment
	for i, u := range []string{"ann", "ben", "cat", "dan", "k8s-triage[bot]", "k8s-triage[bot]", "k8s-triage[bot]"} {
		cs = append(cs, github.Comment{User: github.User{Login: u, Type: "User"}, CreatedAt: at.Add(time.Duration(i) * time.Hour)})
	}
	r := Evaluate("o/r", github.Issue{State: "open", Body: "It broke."}, nil, cs, at.Add(24*time.Hour), time.Hour)
	var got []string
	for _, c := range r.RecentComments {
		got = append(got, c.User.Login)
	}
	if strings.Join(got, " ") != "ben cat dan" {
		t.Errorf("recent comments by %v, want the last 3 people", got)
	}
	if !r.LastActivity.Equal(cs[6].CreatedAt) {
		t.Errorf("LastActivity = %v, want the bot's comment to count", r.LastActivity)
	}
	if r.Body != "It broke." {
		t.Errorf("Body = %q", r.Body)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "It broke") {
		t.Error("the description leaked into the JSON output")
	}
}
