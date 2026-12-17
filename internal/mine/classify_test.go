// SPDX-License-Identifier: Apache-2.0

package mine

import (
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

var testNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// ago returns the instant d days before testNow.
func ago(days float64) time.Time {
	return testNow.Add(-time.Duration(days * float64(24*time.Hour)))
}

func chk(name, state string) github.CheckState { return github.CheckState{Name: name, State: state} }

func user(login string) github.User { return github.User{Login: login, Type: "User"} }

func review(login, state string, days float64) github.Review {
	return github.Review{User: user(login), State: state, SubmittedAt: ago(days)}
}

func act(login, kind string, days float64) Activity {
	return Activity{Login: login, Kind: kind, At: ago(days)}
}

// base is a ready-for-review PR by alice, opened 20 days ago, with nothing else on it.
func base() Facts {
	return Facts{Author: "alice", MergeableState: "clean", CreatedAt: ago(20)}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(f *Facts)
		on     Side
		reason string
		since  time.Time
	}{
		// rule 1
		{"draft", func(f *Facts) { f.Draft = true }, OnYou, "draft — mark it ready for review when done", ago(20)},
		{"draft since author activity", func(f *Facts) {
			f.Draft = true
			f.Activity = []Activity{act("alice", "comment", 4)}
		}, OnYou, "draft — mark it ready for review when done", ago(4)},
		{"draft beats CI failing", func(f *Facts) {
			f.Draft = true
			f.Checks = []github.CheckState{chk("build", github.CheckFail)}
		}, OnYou, "draft — mark it ready for review when done", ago(20)},

		// author activity sources
		{"author activity: own review", func(f *Facts) {
			f.Draft = true
			f.Reviews = []github.Review{review("Alice", "COMMENTED", 3)}
		}, OnYou, "draft — mark it ready for review when done", ago(3)},
		{"author activity: commit by someone else", func(f *Facts) {
			f.Draft = true
			f.Activity = []Activity{act("bob", "commit", 2)}
		}, OnYou, "draft — mark it ready for review when done", ago(2)},
		{"author activity: login compared case-insensitively", func(f *Facts) {
			f.Draft = true
			f.Activity = []Activity{act("ALICE", "comment", 5)}
		}, OnYou, "draft — mark it ready for review when done", ago(5)},
		{"author activity: newest wins", func(f *Facts) {
			f.Draft = true
			f.Activity = []Activity{act("alice", "comment", 5), act("alice", "review-comment", 1), act("alice", "comment", 8)}
		}, OnYou, "draft — mark it ready for review when done", ago(1)},

		// rule 2
		{"CI failing one", func(f *Facts) {
			f.Checks = []github.CheckState{chk("DCO", github.CheckFail), chk("build", github.CheckPass), chk("lint", github.CheckPending)}
		}, OnYou, "CI failing: DCO", ago(20)},
		{"CI failing sorted, three names", func(f *Facts) {
			f.Checks = []github.CheckState{chk("c", github.CheckFail), chk("a", github.CheckFail), chk("b", github.CheckFail)}
		}, OnYou, "CI failing: a, b, c", ago(20)},
		{"CI failing truncated", func(f *Facts) {
			f.Checks = []github.CheckState{chk("e", github.CheckFail), chk("c", github.CheckFail), chk("a", github.CheckFail), chk("d", github.CheckFail), chk("b", github.CheckFail)}
		}, OnYou, "CI failing: a, b, c +2 more", ago(20)},
		{"CI failing beats merge conflict", func(f *Facts) {
			f.MergeableState = "dirty"
			f.Checks = []github.CheckState{chk("build", github.CheckFail)}
		}, OnYou, "CI failing: build", ago(20)},
		{"CI failing beats changes requested", func(f *Facts) {
			f.Checks = []github.CheckState{chk("build", github.CheckFail)}
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 3)}
		}, OnYou, "CI failing: build", ago(20)},
		{"CI failing since author activity", func(f *Facts) {
			f.Checks = []github.CheckState{chk("build", github.CheckFail)}
			f.Activity = []Activity{act("alice", "commit", 2)}
		}, OnYou, "CI failing: build", ago(2)},

		// rule 3
		{"merge conflict", func(f *Facts) { f.MergeableState = "dirty" },
			OnYou, "merge conflict — rebase on the base branch", ago(20)},
		{"merge conflict beats changes requested", func(f *Facts) {
			f.MergeableState = "dirty"
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 3)}
		}, OnYou, "merge conflict — rebase on the base branch", ago(20)},
		{"behind is not a conflict", func(f *Facts) { f.MergeableState = "behind" },
			OnMaintainers, "waiting for a first review", ago(20)},

		// rule 4
		{"changes requested", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 3)}
		}, OnYou, "changes requested by @bob", ago(3)},
		{"changes requested by two, sorted, since newest", func(f *Facts) {
			f.Reviews = []github.Review{review("zed", "CHANGES_REQUESTED", 4), review("bob", "CHANGES_REQUESTED", 2)}
		}, OnYou, "changes requested by @bob, @zed", ago(2)},
		{"changes requested beats reply and approval", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 3), review("carol", "APPROVED", 2)}
			f.Activity = []Activity{act("dave", "comment", 1)}
		}, OnYou, "changes requested by @bob", ago(3)},
		{"author commit after changes requested moves it off rule 4", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 3)}
			f.Activity = []Activity{act("alice", "commit", 1)}
		}, OnMaintainers, "waiting for review", ago(1)},
		{"dismissed review cancels changes requested", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 3), review("bob", "DISMISSED", 2)}
		}, OnMaintainers, "waiting for review", ago(20)},
		{"dismissed only cancels the earlier review", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "DISMISSED", 4), review("bob", "CHANGES_REQUESTED", 3)}
		}, OnYou, "changes requested by @bob", ago(3)},
		{"later approval replaces changes requested", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "CHANGES_REQUESTED", 4), review("bob", "APPROVED", 3)}
			f.Activity = []Activity{act("alice", "commit", 2)}
		}, OnMaintainers, "approved — waiting to merge", ago(3)},
		{"pending review is ignored", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "PENDING", 3)}
		}, OnMaintainers, "waiting for a first review", ago(20)},

		// rule 5
		{"reply to commenter", func(f *Facts) {
			f.Activity = []Activity{act("bob", "comment", 2)}
		}, OnYou, "reply to @bob", ago(2)},
		{"reply to newest of several", func(f *Facts) {
			f.Activity = []Activity{act("bob", "comment", 3), act("carol", "review-comment", 1)}
		}, OnYou, "reply to @carol", ago(1)},
		{"reply to a COMMENTED review", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "COMMENTED", 2)}
		}, OnYou, "reply to @bob", ago(2)},
		{"bot comment is ignored", func(f *Facts) {
			f.Activity = []Activity{{Login: "ci-bot", Bot: true, Kind: "comment", At: ago(1)}}
		}, OnMaintainers, "waiting for a first review", ago(20)},
		{"bot review is ignored", func(f *Facts) {
			f.Reviews = []github.Review{{User: github.User{Login: "copilot[bot]", Type: "Bot"}, State: "COMMENTED", SubmittedAt: ago(1)}}
		}, OnMaintainers, "waiting for a first review", ago(20)},
		{"author's own comment is not a reply", func(f *Facts) {
			f.Activity = []Activity{act("alice", "comment", 1)}
		}, OnMaintainers, "waiting for a first review", ago(1)},
		{"comment older than author activity is answered", func(f *Facts) {
			f.Activity = []Activity{act("bob", "comment", 3), act("alice", "comment", 2)}
		}, OnMaintainers, "waiting for a first review", ago(2)},
		{"fresh approval is not something to reply to", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "APPROVED", 2)}
		}, OnMaintainers, "approved — waiting to merge", ago(2)},

		// rule 6
		{"approved", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "APPROVED", 5)}
			f.Activity = []Activity{act("alice", "commit", 4)}
		}, OnMaintainers, "approved — waiting to merge", ago(5)},
		{"approved, since newest approval", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "APPROVED", 6), review("carol", "APPROVED", 5)}
			f.Activity = []Activity{act("alice", "commit", 4)}
		}, OnMaintainers, "approved — waiting to merge", ago(5)},
		{"approved with CI pending", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "APPROVED", 5)}
			f.Activity = []Activity{act("alice", "commit", 4)}
			f.Checks = []github.CheckState{chk("build", github.CheckPass), chk("slow", github.CheckPending)}
		}, OnMaintainers, "approved — waiting to merge; CI pending", ago(5)},
		{"approved beats requested reviewers", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "APPROVED", 5)}
			f.Activity = []Activity{act("alice", "commit", 4)}
			f.RequestedReviewers = []string{"@carol"}
		}, OnMaintainers, "approved — waiting to merge", ago(5)},
		{"dismissed approval is not an approval", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "APPROVED", 6), review("bob", "DISMISSED", 5)}
			f.Activity = []Activity{act("alice", "commit", 4)}
		}, OnMaintainers, "waiting for review", ago(4)},

		// rule 7
		{"review requested", func(f *Facts) {
			f.RequestedReviewers = []string{"@zed", "@bob"}
		}, OnReviewers, "review requested from @bob, @zed", ago(20)},
		{"review requested from a team", func(f *Facts) {
			f.RequestedReviewers = []string{"@etcd-io/maintainers"}
			f.Activity = []Activity{act("alice", "commit", 3)}
		}, OnReviewers, "review requested from @etcd-io/maintainers", ago(3)},

		// rule 8
		{"waiting for a first review", func(f *Facts) {}, OnMaintainers, "waiting for a first review", ago(20)},
		{"waiting for review", func(f *Facts) {
			f.Reviews = []github.Review{review("bob", "COMMENTED", 4)}
			f.Activity = []Activity{act("alice", "commit", 3)}
		}, OnMaintainers, "waiting for review", ago(3)},
		{"bot review does not end the first-review wait", func(f *Facts) {
			f.Reviews = []github.Review{{User: github.User{Login: "x-bot"}, State: "COMMENTED", SubmittedAt: ago(4)}}
			f.Activity = []Activity{act("alice", "commit", 3)}
		}, OnMaintainers, "waiting for a first review", ago(3)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := base()
			tt.mutate(&f)
			got := Classify(f, testNow)
			if got.On != tt.on || got.Reason != tt.reason || !got.Since.Equal(tt.since) {
				t.Errorf("Classify = {%s, %q, %s}, want {%s, %q, %s}",
					got.On, got.Reason, got.Since.Format(time.RFC3339), tt.on, tt.reason, tt.since.Format(time.RFC3339))
			}
		})
	}
}

func TestClassifyNudge(t *testing.T) {
	week := 7 * 24 * time.Hour
	tests := []struct {
		name   string
		mutate func(f *Facts)
		now    time.Time
		want   bool
	}{
		{"exactly 7 days", func(f *Facts) { f.CreatedAt = testNow.Add(-week) }, testNow, true},
		{"just under 7 days", func(f *Facts) { f.CreatedAt = testNow.Add(-week + time.Nanosecond) }, testNow, false},
		{"reviewers side", func(f *Facts) {
			f.CreatedAt = testNow.Add(-week)
			f.RequestedReviewers = []string{"@bob"}
		}, testNow, true},
		{"never when on you", func(f *Facts) {
			f.CreatedAt = testNow.Add(-30 * 24 * time.Hour)
			f.Draft = true
		}, testNow, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := base()
			tt.mutate(&f)
			if got := Classify(f, tt.now).Nudge; got != tt.want {
				t.Errorf("Nudge = %v, want %v", got, tt.want)
			}
		})
	}
}
