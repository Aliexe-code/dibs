// SPDX-License-Identifier: Apache-2.0

package health

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// fakeGitHub serves the subset of the GitHub REST API that Run calls.
// Requests have no /api/v3 prefix, so paths look like /repos/o/r.
type fakeGitHub struct {
	now           time.Time
	repoStatus    int // non-zero: status to return for /repos/o/r
	releaseStatus int // non-zero: status to return for /releases/latest
	searchStatus  int // non-zero: status to return for /search/issues
	mergedTotal   int
	merged        []github.Issue
	closed        []github.Issue
	reviews       map[int][]github.Review
	comments      map[int][]github.Comment
}

func newFakeGitHub(now time.Time) *fakeGitHub {
	mergedAt := now
	mergedPR := func(number int, login, userType, assoc string, openDays int) github.Issue {
		return github.Issue{
			Number:            number,
			User:              github.User{Login: login, Type: userType},
			AuthorAssociation: assoc,
			CreatedAt:         now.AddDate(0, 0, -openDays),
			ClosedAt:          mergedAt,
			PullRequest: &struct {
				MergedAt *time.Time `json:"merged_at"`
			}{MergedAt: &mergedAt},
		}
	}

	maint := github.User{Login: "maint", Type: "User"}
	created1 := now.AddDate(0, 0, -2)
	created2 := now.AddDate(0, 0, -4)
	created3 := now.AddDate(0, 0, -6)
	created6 := now.AddDate(0, 0, -4)

	return &fakeGitHub{
		now:         now,
		mergedTotal: 5,
		merged: []github.Issue{
			mergedPR(1, "alice", "User", "CONTRIBUTOR", 2),
			mergedPR(2, "alice", "User", "CONTRIBUTOR", 4),
			mergedPR(3, "bob", "User", "FIRST_TIME_CONTRIBUTOR", 6),
			mergedPR(4, "maint", "User", "MEMBER", 1),
			mergedPR(5, "dependabot[bot]", "Bot", "CONTRIBUTOR", 1),
		},
		closed: []github.Issue{
			{
				Number:            6,
				User:              github.User{Login: "carol", Type: "User"},
				AuthorAssociation: "NONE",
				CreatedAt:         created6,
				ClosedAt:          now.AddDate(0, 0, -3),
				PullRequest: &struct {
					MergedAt *time.Time `json:"merged_at"`
				}{MergedAt: nil},
			},
		},
		reviews: map[int][]github.Review{
			// #1: first non-author response is this review, 1h after opening.
			1: {{User: maint, State: "APPROVED", SubmittedAt: created1.Add(time.Hour)}},
			3: {{User: maint, State: "APPROVED", SubmittedAt: created3.Add(3 * time.Hour)}},
			6: {{User: maint, State: "APPROVED", SubmittedAt: created6.Add(4 * time.Hour)}},
		},
		comments: map[int][]github.Comment{
			// #3: the author's own earlier comment must be ignored. If it were counted,
			// #3 would drop from 3h to 0.5h and the median would become 1.5h, not 2.5h.
			3: {{User: github.User{Login: "bob", Type: "User"}, Body: "wip", CreatedAt: created3.Add(30 * time.Minute), AuthorAssociation: "FIRST_TIME_CONTRIBUTOR"}},
			// #2: first response is a comment (not a review), 2h after opening.
			2: {{User: maint, Body: "welcome", CreatedAt: created2.Add(2 * time.Hour), AuthorAssociation: "MEMBER"}},
		},
	}
}

func (f *fakeGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	return c
}

func (f *fakeGitHub) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/o/r":
			if f.repoStatus != 0 {
				http.Error(w, `{"message":"Not Found"}`, f.repoStatus)
				return
			}
			writeFakeJSON(t, w, github.Repo{
				FullName: "o/r",
				Stars:    123,
				Archived: false,
				PushedAt: f.now.AddDate(0, 0, -1),
				License: &struct {
					SPDX string `json:"spdx_id"`
				}{SPDX: "Apache-2.0"},
			})
		case r.URL.Path == "/repos/o/r/releases/latest":
			if f.releaseStatus != 0 {
				http.Error(w, `{"message":"Not Found"}`, f.releaseStatus)
				return
			}
			writeFakeJSON(t, w, github.Release{
				TagName:     "v1.2.3",
				PublishedAt: f.now.AddDate(0, 0, -7),
			})
		case r.URL.Path == "/search/issues":
			if f.searchStatus != 0 {
				http.Error(w, `{"message":"Validation Failed"}`, f.searchStatus)
				return
			}
			q := r.URL.Query().Get("q")
			switch {
			case strings.Contains(q, "is:merged"):
				writeFakeJSON(t, w, github.SearchResult{TotalCount: f.mergedTotal, Items: f.merged})
			case strings.Contains(q, "is:unmerged"):
				writeFakeJSON(t, w, github.SearchResult{TotalCount: len(f.closed), Items: f.closed})
			case strings.Contains(q, "is:issue"):
				writeFakeJSON(t, w, github.SearchResult{TotalCount: 4, Items: []github.Issue{}})
			default:
				t.Errorf("unexpected search query %q", q)
				http.NotFound(w, r)
			}
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/pulls/") && strings.HasSuffix(r.URL.Path, "/reviews"):
			n, err := pathNumber(r.URL.Path, "/repos/o/r/pulls/", "/reviews")
			if err != nil {
				t.Errorf("bad reviews path %q: %v", r.URL.Path, err)
				http.NotFound(w, r)
				return
			}
			reviews := f.reviews[n]
			if reviews == nil {
				reviews = []github.Review{}
			}
			writeFakeJSON(t, w, reviews)
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/issues/") && strings.HasSuffix(r.URL.Path, "/comments"):
			n, err := pathNumber(r.URL.Path, "/repos/o/r/issues/", "/comments")
			if err != nil {
				t.Errorf("bad comments path %q: %v", r.URL.Path, err)
				http.NotFound(w, r)
				return
			}
			comments := f.comments[n]
			if comments == nil {
				comments = []github.Comment{}
			}
			writeFakeJSON(t, w, comments)
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}
}

func pathNumber(path, prefix, suffix string) (int, error) {
	return strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(path, prefix), suffix))
}

func writeFakeJSON(t *testing.T, w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func TestRunComputesReport(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	c := newFakeGitHub(now).client(t)

	report, err := Run(context.Background(), c, "o/r", 30, now)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Repo != "o/r" {
		t.Errorf("Repo = %q, want %q", report.Repo, "o/r")
	}
	if report.Stars != 123 {
		t.Errorf("Stars = %d, want 123", report.Stars)
	}
	if report.License != "Apache-2.0" {
		t.Errorf("License = %q, want %q", report.License, "Apache-2.0")
	}
	if report.LastRelease != "v1.2.3" {
		t.Errorf("LastRelease = %q, want %q", report.LastRelease, "v1.2.3")
	}
	if report.MergedPRs != 5 {
		t.Errorf("MergedPRs = %d, want 5", report.MergedPRs)
	}
	if report.OutsideMerged != 3 {
		t.Errorf("OutsideMerged = %d, want 3", report.OutsideMerged)
	}
	if report.OutsideAuthors != 2 {
		t.Errorf("OutsideAuthors = %d, want 2", report.OutsideAuthors)
	}
	if report.OutsideAcceptance != 0.75 {
		t.Errorf("OutsideAcceptance = %v, want 0.75", report.OutsideAcceptance)
	}
	if report.MedianMergeDays != 4 {
		t.Errorf("MedianMergeDays = %v, want 4", report.MedianMergeDays)
	}
	if want := 2.5 / 24; math.Abs(report.MedianFirstReply-want) > 1e-9 {
		t.Errorf("MedianFirstReply = %v, want %v", report.MedianFirstReply, want)
	}
	if report.EasyIssues != 4 {
		t.Errorf("EasyIssues = %d, want 4", report.EasyIssues)
	}
	if report.Score <= 0 {
		t.Errorf("Score = %d, want > 0", report.Score)
	}
	if len(report.Notes) != 0 {
		t.Errorf("Notes = %q, want empty", report.Notes)
	}
}

func TestRunRepoNotFound(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	fake := newFakeGitHub(now)
	fake.repoStatus = http.StatusNotFound
	c := fake.client(t)

	_, err := Run(context.Background(), c, "o/r", 30, now)
	if err == nil {
		t.Fatal("Run: want error for missing repository, got nil")
	}
	if !strings.Contains(err.Error(), "repository not found") {
		t.Errorf("error = %q, want it to contain %q", err.Error(), "repository not found")
	}
}

func TestRunNoRelease(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	fake := newFakeGitHub(now)
	fake.releaseStatus = http.StatusNotFound
	c := fake.client(t)

	report, err := Run(context.Background(), c, "o/r", 30, now)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.LastRelease != "" {
		t.Errorf("LastRelease = %q, want empty", report.LastRelease)
	}
}

func TestRunNoteWhenSampleTruncated(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	fake := newFakeGitHub(now)
	fake.mergedTotal = 250
	fake.merged = fake.merged[:2]
	c := fake.client(t)

	report, err := Run(context.Background(), c, "o/r", 30, now)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	found := false
	for _, note := range report.Notes {
		if strings.Contains(note, "250") {
			found = true
		}
	}
	if !found {
		t.Errorf("Notes = %q, want a note mentioning 250", report.Notes)
	}
}

func TestRunSearchError(t *testing.T) {
	now := time.Date(2026, 12, 17, 0, 0, 0, 0, time.UTC)
	fake := newFakeGitHub(now)
	fake.searchStatus = http.StatusUnprocessableEntity
	c := fake.client(t)

	_, err := Run(context.Background(), c, "o/r", 30, now)
	if err == nil {
		t.Fatal("Run: want error for failed search, got nil")
	}
}
