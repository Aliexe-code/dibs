// SPDX-License-Identifier: Apache-2.0

package find

import (
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
)

func rep(repo string, n int, v check.Verdict, createdDays, activeDays int) check.Report {
	return check.Report{Repo: repo, Number: n, Verdict: v, Created: daysAgo(createdDays), LastActivity: daysAgo(activeDays)}
}

func TestRankFreeFirstThenNewest(t *testing.T) {
	cands := []check.Report{
		rep("o/r", 1, check.StaleClaim, 1, 0),  // newest overall, but a stale claim
		rep("o/r", 2, check.Free, 90, 0),       // old but very active
		rep("o/r", 3, check.Free, 2, 30),       // fresh, quiet
		rep("o/r", 4, check.Claimed, 0, 0),     // anything else goes last
		rep("o/r", 5, check.StaleClaim, 40, 1), // old stale claim
		rep("o/r", 6, check.Free, 2, 5),        // same age as 3, more recent activity
		rep("a/b", 7, check.Free, 2, 5),        // full tie with 6: repo breaks it
	}
	Rank(cands)
	want := []int{7, 6, 3, 2, 1, 5, 4}
	for i, c := range cands {
		if c.Number != want[i] {
			var got []int
			for _, c := range cands {
				got = append(got, c.Number)
			}
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestRankNumberBreaksLastTie(t *testing.T) {
	cands := []check.Report{rep("o/r", 9, check.Free, 1, 1), rep("o/r", 8, check.Free, 1, 1)}
	Rank(cands)
	if cands[0].Number != 8 {
		t.Errorf("first = #%d, want #8", cands[0].Number)
	}
}

func TestIsNew(t *testing.T) {
	for _, tc := range []struct {
		age  time.Duration
		want bool
	}{
		{0, true},
		{time.Hour, true},
		{NewFor - time.Second, true},
		{NewFor, false},
		{30 * 24 * time.Hour, false},
	} {
		r := check.Report{Created: testNow.Add(-tc.age)}
		if got := IsNew(r, testNow); got != tc.want {
			t.Errorf("IsNew(opened %v ago) = %v, want %v", tc.age, got, tc.want)
		}
	}
	if IsNew(check.Report{}, testNow) {
		t.Error("IsNew(zero Created) = true, want false")
	}
	if NewFor != 7*24*time.Hour {
		t.Errorf("NewFor = %v, want 7 days", NewFor)
	}
}
