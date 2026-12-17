// SPDX-License-Identifier: Apache-2.0

package health

import (
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

var t0 = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func pr(login, assoc string, openedDaysAfter, closedDaysAfter float64) github.Issue {
	typ := "User"
	if login == "dependabot[bot]" {
		typ = "Bot"
	}
	return github.Issue{
		User:              github.User{Login: login, Type: typ},
		AuthorAssociation: assoc,
		CreatedAt:         t0.Add(time.Duration(openedDaysAfter * 24 * float64(time.Hour))),
		ClosedAt:          t0.Add(time.Duration(closedDaysAfter * 24 * float64(time.Hour))),
	}
}

func TestSummarize(t *testing.T) {
	merged := []github.Issue{
		pr("alice", "CONTRIBUTOR", 0, 1),           // outside, 1 day
		pr("alice", "CONTRIBUTOR", 0, 3),           // same author again, 3 days
		pr("bob", "FIRST_TIME_CONTRIBUTOR", 0, 5),  // outside, 5 days
		pr("maint", "MEMBER", 0, 0.1),              // insider: ignored
		pr("dependabot[bot]", "CONTRIBUTOR", 0, 0), // bot: ignored
	}
	rejected := []github.Issue{
		pr("carol", "NONE", 0, 2),  // outside rejection
		pr("maint", "OWNER", 0, 2), // insider rejection: ignored
	}
	s := Summarize(merged, rejected)
	if s.OutsideMerged != 3 || s.OutsideAuthors != 2 {
		t.Errorf("merged/authors = %d/%d, want 3/2", s.OutsideMerged, s.OutsideAuthors)
	}
	if s.MedianMergeDays != 3 {
		t.Errorf("median merge days = %v, want 3", s.MedianMergeDays)
	}
	if s.OutsideAcceptance != 0.75 {
		t.Errorf("acceptance = %v, want 0.75", s.OutsideAcceptance)
	}
}

func TestSummarizeNoData(t *testing.T) {
	s := Summarize(nil, nil)
	if s.OutsideAcceptance != -1 || s.MedianMergeDays != -1 {
		t.Errorf("empty input should give -1 (no data), got %+v", s)
	}
}

func TestFirstResponse(t *testing.T) {
	p := pr("alice", "CONTRIBUTOR", 0, 5)
	reviews := []github.Review{
		{User: github.User{Login: "alice"}, SubmittedAt: t0.Add(time.Hour)},      // author: ignored
		{User: github.User{Login: "maint"}, SubmittedAt: t0.Add(30 * time.Hour)}, // real review
		{User: github.User{Login: "x"}, SubmittedAt: time.Time{}},                // pending review: ignored
	}
	comments := []github.Comment{
		{User: github.User{Login: "ci-bot", Type: "Bot"}, CreatedAt: t0.Add(time.Minute)}, // bot: ignored
		{User: github.User{Login: "other"}, CreatedAt: t0.Add(10 * time.Hour)},            // earliest human
	}
	d, ok := FirstResponse(p, reviews, comments)
	if !ok || d != 10*time.Hour {
		t.Errorf("first response = %v, %v; want 10h, true", d, ok)
	}
	if _, ok := FirstResponse(p, nil, []github.Comment{{User: github.User{Login: "alice"}, CreatedAt: t0}}); ok {
		t.Error("author-only activity must not count as a response")
	}
}

func TestMedian(t *testing.T) {
	tests := []struct {
		in   []float64
		want float64
	}{
		{nil, -1},
		{[]float64{4}, 4},
		{[]float64{3, 1, 2}, 2},
		{[]float64{4, 1, 3, 2}, 2.5},
	}
	for _, tt := range tests {
		if got := Median(tt.in); got != tt.want {
			t.Errorf("Median(%v) = %v, want %v", tt.in, got, tt.want)
		}
	}
	in := []float64{3, 1, 2}
	Median(in)
	if in[0] != 3 {
		t.Error("Median must not reorder its input")
	}
}

func TestScore(t *testing.T) {
	now := t0
	great := Report{OutsideAuthors: 25, MedianFirstReply: 0.5, MedianMergeDays: 1, OutsideAcceptance: 1, LastPush: now}
	if got := Score(great, now); got != 100 {
		t.Errorf("great project score = %d, want 100", got)
	}
	dead := Report{OutsideAuthors: 0, MedianFirstReply: -1, MedianMergeDays: -1, OutsideAcceptance: -1, LastPush: now.AddDate(-1, 0, 0)}
	if got := Score(dead, now); got != 0 {
		t.Errorf("dead project score = %d, want 0", got)
	}
	slow := great
	slow.MedianMergeDays = 60
	if Score(slow, now) >= Score(great, now)-20 {
		t.Errorf("a 60-day merge time should cost at least 20 points: %d vs %d", Score(slow, now), Score(great, now))
	}
	archived := great
	archived.Archived = true
	if Score(archived, now) != 90 {
		t.Errorf("archived project should lose the activity points, got %d", Score(archived, now))
	}
}
