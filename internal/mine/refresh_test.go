// SPDX-License-Identifier: Apache-2.0

package mine

import (
	"context"
	"strings"
	"testing"

	"github.com/Aliexe-code/dibs/internal/github"
)

// Refresh reads one PR's full history, so a reply the summary missed decides
// whose turn it is.
func TestRefreshReadsFullHistory(t *testing.T) {
	d := newPR(5)
	d.reviews = []github.Review{{User: user("bob"), State: "APPROVED", SubmittedAt: ago(8)}}
	d.rcomms = []github.ReviewComment{{User: user("carol"), CreatedAt: ago(2)}}
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 5, d)}

	summary := run(t, f, Options{User: "alice", Summary: true}).Mine[0]
	if summary.Status.On != "maintainers" {
		t.Fatalf("summary status = %+v, want maintainers (the reply is missed)", summary.Status)
	}
	got, err := Refresh(context.Background(), f.client(t), summary, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status.On != "you" || got.Status.Reason != "reply to @carol" {
		t.Errorf("status = %+v, want reply to @carol", got.Status)
	}
	if got.Repo != "o/r" || got.Number != 5 || got.Title != summary.Title || got.URL != summary.URL || !got.Updated.Equal(summary.Updated) {
		t.Errorf("identity changed: %+v, was %+v", got, summary)
	}
	commits := false
	for _, p := range f.paths {
		commits = commits || strings.HasSuffix(p, "/commits")
	}
	if !commits {
		t.Error("Refresh did not read the commits")
	}
}

// A failed lookup returns the PR unchanged with the error.
func TestRefreshFailureKeepsPR(t *testing.T) {
	d := newPR(5)
	d.failPath = "comments"
	f := &fakeGitHub{}
	f.own = []github.Issue{f.serve("o/r", 5, d)}
	in := PR{Repo: "o/r", Number: 5, Title: "t", URL: "https://github.com/o/r/pull/5", Status: Status{On: OnUnknown, Reason: "summary"}}
	got, err := Refresh(context.Background(), f.client(t), in, testNow)
	if err == nil {
		t.Fatal("err = nil, want the failed lookup")
	}
	if got != in {
		t.Errorf("PR = %+v, want it unchanged", got)
	}
}
