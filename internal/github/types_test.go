// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestContentsDecodesBase64(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/contents/.github/CODEOWNERS" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		// base64 of "hello\nworld\n" with newlines inserted, as GitHub returns it
		_ = json.NewEncoder(w).Encode(map[string]string{
			"encoding": "base64",
			"content":  "aGVs\nbG8K\nd29y\nbGQK\n",
		})
	})
	got, err := c.Contents(context.Background(), "o/r", ".github/CODEOWNERS")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello\nworld\n" {
		t.Errorf("Contents = %q, want %q", got, "hello\nworld\n")
	}
}

func TestContentsNotFound(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	if _, err := c.Contents(context.Background(), "o/r", "CODEOWNERS"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestCommits(t *testing.T) {
	since := time.Date(2025, 12, 17, 12, 30, 0, 0, time.UTC)
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits" {
			t.Errorf("path = %q", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("path") != "a/b.go" || q.Get("since") != "2025-12-17T12:30:00Z" || q.Get("per_page") != "100" {
			t.Errorf("query = %v, want path=a/b.go since=2025-12-17T12:30:00Z per_page=100", q)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"sha":"abc123","author":{"login":"alice","type":"User"},"commit":{"author":{"date":"2026-12-10T08:00:00Z"}}},{"sha":"def456","author":null,"commit":{"author":{"date":"2026-12-09T08:00:00Z"}}}]`))
	})
	commits, err := c.Commits(context.Background(), "o/r", "a/b.go", since)
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 2 || commits[0].SHA != "abc123" || commits[0].Author == nil || commits[0].Author.Login != "alice" {
		t.Fatalf("commits = %+v", commits)
	}
	if commits[1].Author != nil {
		t.Errorf("second author = %+v, want nil", commits[1].Author)
	}
}

func TestCommitsDecodesDate(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"sha":"abc","author":{"login":"alice","type":"User"},"commit":{"author":{"date":"2026-12-10T08:00:00Z"}}}]`))
	})
	commits, err := c.Commits(context.Background(), "o/r", "a/b.go", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	want := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	if len(commits) != 1 || !commits[0].Commit.Author.Date.Equal(want) {
		t.Errorf("date = %v, want %v (commits %+v)", commits[0].Commit.Author.Date, want, commits)
	}
}

func TestCommitPulls(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc123/pulls" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"number":7,"user":{"login":"bob","type":"User"},"merged_at":"2026-12-10T09:00:00Z"},{"number":8,"user":{"login":"carol","type":"User"},"merged_at":null}]`))
	})
	prs, err := c.CommitPulls(context.Background(), "o/r", "abc123")
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 2 || prs[0].Number != 7 || prs[0].User.Login != "bob" || prs[0].MergedAt == nil {
		t.Fatalf("prs = %+v", prs)
	}
	want := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	if !prs[0].MergedAt.Equal(want) {
		t.Errorf("merged_at = %v, want %v", prs[0].MergedAt, want)
	}
	if prs[1].Number != 8 || prs[1].MergedAt != nil {
		t.Errorf("second PR = %+v, want number 8 merged_at nil", prs[1])
	}
}

func TestUserIsBot(t *testing.T) {
	tests := []struct {
		user User
		want bool
	}{
		{User{Login: "litbot-9000"}, true},
		{User{Login: "bot123"}, true},
		{User{Login: "mybot_2"}, true},
		{User{Login: "renovatebot-1"}, true},
		{User{Login: "k8s-ci-robot"}, true},
		{User{Login: "ci-bot"}, true},
		{User{Login: "my_bot"}, true},
		{User{Login: "bot-ci"}, true},
		{User{Login: "bot_deploy"}, true},
		{User{Login: "dependabot[bot]"}, true},
		{User{Login: "x", Type: "Bot"}, true},
		{User{Login: "CLAassistant", Type: "User"}, true},
		{User{Login: "codecov-commenter"}, true},
		{User{Login: "talbot"}, false},
		{User{Login: "abbott"}, false},
		{User{Login: "roboto"}, false},
		{User{Login: "botanist"}, false},
		{User{Login: "bottle-ninja"}, false},
		{User{Login: "alice"}, false},
		{User{Login: "robotics-fan"}, false},
		{User{Login: "Talbot"}, false},
	}
	for _, tt := range tests {
		if got := tt.user.IsBot(); got != tt.want {
			t.Errorf("User%+v.IsBot() = %v, want %v", tt.user, got, tt.want)
		}
	}
}

func TestCommitsOmitsEmptyPathAndZeroSince(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if _, ok := q["path"]; ok {
			t.Errorf("path param present: %v", q)
		}
		if _, ok := q["since"]; ok {
			t.Errorf("since param present: %v", q)
		}
		if q.Get("per_page") != "100" {
			t.Errorf("per_page = %q, want 100", q.Get("per_page"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	})
	if _, err := c.Commits(context.Background(), "o/r", "", time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestCommitsKeepsPathWhenSinceZero(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("path") != "a.go" {
			t.Errorf("path = %q, want a.go", q.Get("path"))
		}
		if _, ok := q["since"]; ok {
			t.Errorf("since param present: %v", q)
		}
		_, _ = w.Write([]byte(`[]`))
	})
	if _, err := c.Commits(context.Background(), "o/r", "a.go", time.Time{}); err != nil {
		t.Fatal(err)
	}
}

func TestCommitsKeepsSinceWhenPathEmpty(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if _, ok := q["path"]; ok {
			t.Errorf("path param present: %v", q)
		}
		if q.Get("since") != "2025-12-17T12:30:00Z" {
			t.Errorf("since = %q", q.Get("since"))
		}
		_, _ = w.Write([]byte(`[]`))
	})
	if _, err := c.Commits(context.Background(), "o/r", "", time.Date(2025, 12, 17, 12, 30, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
}

func TestCommitDecodesMessageAndParents(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"sha":"m1","parents":[{"sha":"p1"},{"sha":"p2"}],"commit":{"message":"Merge branch 'x'\n\nbody","author":{"date":"2026-12-10T08:00:00Z"}}}]`))
	})
	commits, err := c.Commits(context.Background(), "o/r", "", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(commits) != 1 || commits[0].Commit.Message != "Merge branch 'x'\n\nbody" || len(commits[0].Parents) != 2 {
		t.Fatalf("commits = %+v", commits)
	}
}

func TestRecentPulls(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls" {
			t.Errorf("path = %q", r.URL.Path)
		}
		q := r.URL.Query()
		if q.Get("state") != "closed" || q.Get("sort") != "updated" || q.Get("direction") != "desc" || q.Get("per_page") != "3" {
			t.Errorf("query = %v", q)
		}
		_, _ = w.Write([]byte(`[
		 {"number":9,"merged_at":"2026-12-10T09:00:00Z","labels":[{"name":"lgtm"},{"name":"approved"}],"head":{"sha":"abc"}},
		 {"number":8,"merged_at":null,"labels":[],"head":{"sha":"def"}},
		 {"number":7,"merged_at":"2026-12-09T09:00:00Z","head":{"sha":"ghi"}},
		 {"number":6,"merged_at":"2026-12-08T09:00:00Z","head":{"sha":"jkl"}}]`))
	})
	prs, err := c.RecentPulls(context.Background(), "o/r", "closed", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 3 {
		t.Fatalf("len = %d, want 3 (capped at n): %+v", len(prs), prs)
	}
	if prs[0].Number != 9 || prs[0].Head.SHA != "abc" || len(prs[0].Labels) != 2 || prs[0].Labels[1].Name != "approved" || prs[0].MergedAt == nil {
		t.Errorf("prs[0] = %+v", prs[0])
	}
	if prs[1].MergedAt != nil {
		t.Errorf("prs[1] = %+v, want unmerged", prs[1])
	}
}

func TestRecentPullsPerPageBounds(t *testing.T) {
	for n, want := range map[int]string{0: "100", -1: "100", 500: "100", 1: "1"} {
		c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			if got := r.URL.Query().Get("per_page"); got != want {
				t.Errorf("n=%d: per_page = %q, want %q", n, got, want)
			}
			_, _ = w.Write([]byte(`[]`))
		})
		if _, err := c.RecentPulls(context.Background(), "o/r", "closed", n); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckRunNames(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc/check-runs" || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("request = %q ?%s", r.URL.Path, r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"total_count":2,"check_runs":[{"name":"build"},{"name":"DCO"}]}`))
	})
	names, err := c.CheckRunNames(context.Background(), "o/r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 2 || names[0] != "build" || names[1] != "DCO" {
		t.Errorf("names = %v", names)
	}
}

func TestStatusContexts(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc/status" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"state":"success","statuses":[{"context":"tide"},{"context":"cla/google"}]}`))
	})
	ctxs, err := c.StatusContexts(context.Background(), "o/r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(ctxs) != 2 || ctxs[0] != "tide" || ctxs[1] != "cla/google" {
		t.Errorf("contexts = %v", ctxs)
	}
}

func TestCheckRunNamesAndStatusContextsErrors(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	if _, err := c.CheckRunNames(context.Background(), "o/r", "abc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("CheckRunNames err = %v", err)
	}
	if _, err := c.StatusContexts(context.Background(), "o/r", "abc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("StatusContexts err = %v", err)
	}
}

func TestMe(t *testing.T) {
	var requests int
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		if r.URL.Path != "/user" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"login":"alice","type":"User"}`))
	})
	u, err := c.Me(context.Background())
	if err != nil || u.Login != "alice" {
		t.Fatalf("Me = %+v, %v", u, err)
	}
	if u, err = c.Me(context.Background()); err != nil || u.Login != "alice" {
		t.Fatalf("cached Me = %+v, %v", u, err)
	}
	if requests != 1 {
		t.Fatalf("/user requests = %d, want 1", requests)
	}
}

func TestMeError(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Requires authentication"}`, http.StatusUnauthorized)
	})
	if _, err := c.Me(context.Background()); err == nil {
		t.Fatal("Me succeeded, want error")
	}
}

func TestPullRequestDecodesDetails(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"number":7,"user":{"login":"alice","type":"User"},"draft":true,"mergeable_state":"dirty",
			"created_at":"2026-12-01T10:00:00Z","head":{"sha":"abc"},
			"requested_reviewers":[{"login":"bob","type":"User"}],
			"requested_teams":[{"slug":"maintainers"}]}`))
	})
	pr, err := c.PullRequest(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !pr.Draft || pr.MergeableState != "dirty" || pr.Head.SHA != "abc" || pr.User.Login != "alice" {
		t.Errorf("pr = %+v", pr)
	}
	if !pr.CreatedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("CreatedAt = %v", pr.CreatedAt)
	}
	if len(pr.RequestedReviewers) != 1 || pr.RequestedReviewers[0].Login != "bob" ||
		len(pr.RequestedTeams) != 1 || pr.RequestedTeams[0].Slug != "maintainers" {
		t.Errorf("requested = %+v / %+v", pr.RequestedReviewers, pr.RequestedTeams)
	}
}

func TestPullRequestNotFound(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	if _, err := c.PullRequest(context.Background(), "o/r", 7); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

// pagesHandler serves n pages of one-element arrays, linking each to the next.
func pagesHandler(t *testing.T, wantPath string, n int, item string, hits *int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != wantPath {
			t.Errorf("path = %q, want %q", r.URL.Path, wantPath)
		}
		*hits++
		if *hits < n+5 { // always advertise a next page; the client must stop by itself
			w.Header().Set("Link", `<http://`+r.Host+r.URL.Path+`?page=`+"x"+`>; rel="next"`)
		}
		_, _ = w.Write([]byte(`[` + item + `]`))
	}
}

func TestReviewCommentsPagesUpToTen(t *testing.T) {
	hits := 0
	c, _ := testClient(t, pagesHandler(t, "/repos/o/r/pulls/7/comments", 10, `{"user":{"login":"bob"},"created_at":"2026-12-02T00:00:00Z"}`, &hits))
	got, err := c.ReviewComments(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if hits != 10 || len(got) != 10 || got[0].User.Login != "bob" || got[0].CreatedAt.IsZero() {
		t.Errorf("hits=%d len=%d got[0]=%+v", hits, len(got), got[0])
	}
}

func TestPullCommitsPagesUpToThree(t *testing.T) {
	hits := 0
	item := `{"sha":"s","author":null,"commit":{"committer":{"date":"2026-12-03T00:00:00Z"}}}`
	c, _ := testClient(t, pagesHandler(t, "/repos/o/r/pulls/7/commits", 3, item, &hits))
	got, err := c.PullCommits(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if hits != 3 || len(got) != 3 || got[0].Author != nil ||
		!got[0].Commit.Committer.Date.Equal(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("hits=%d len=%d got[0]=%+v", hits, len(got), got[0])
	}
}

func TestCheckRunStates(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc/check-runs" || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("request = %q ?%s", r.URL.Path, r.URL.RawQuery)
		}
		_, _ = w.Write([]byte(`{"check_runs":[
			{"name":"queued","status":"queued","conclusion":null},
			{"name":"running","status":"in_progress","conclusion":null},
			{"name":"ok","status":"completed","conclusion":"success"},
			{"name":"neutral","status":"completed","conclusion":"neutral"},
			{"name":"skipped","status":"completed","conclusion":"skipped"},
			{"name":"failure","status":"completed","conclusion":"failure"},
			{"name":"timed_out","status":"completed","conclusion":"timed_out"},
			{"name":"cancelled","status":"completed","conclusion":"cancelled"},
			{"name":"action_required","status":"completed","conclusion":"action_required"},
			{"name":"startup_failure","status":"completed","conclusion":"startup_failure"}]}`))
	})
	got, err := c.CheckRunStates(context.Background(), "o/r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"queued": "pending", "running": "pending",
		"ok": "pass", "neutral": "pass", "skipped": "pass",
		"failure": "fail", "timed_out": "fail", "cancelled": "fail",
		"action_required": "fail", "startup_failure": "fail",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d states, want %d: %+v", len(got), len(want), got)
	}
	for _, s := range got {
		if want[s.Name] != s.State {
			t.Errorf("%s = %q, want %q", s.Name, s.State, want[s.Name])
		}
	}
}

func TestStatusStates(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc/status" {
			t.Errorf("path = %q", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"statuses":[
			{"context":"a","state":"success"},{"context":"b","state":"failure"},
			{"context":"c","state":"error"},{"context":"d","state":"pending"}]}`))
	})
	got, err := c.StatusStates(context.Background(), "o/r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	want := []CheckState{{"a", "pass"}, {"b", "fail"}, {"c", "fail"}, {"d", "pending"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestStateMethodsErrors(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	ctx := context.Background()
	if _, err := c.CheckRunStates(ctx, "o/r", "abc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("CheckRunStates err = %v", err)
	}
	if _, err := c.StatusStates(ctx, "o/r", "abc"); !errors.Is(err, ErrNotFound) {
		t.Errorf("StatusStates err = %v", err)
	}
	if _, err := c.ReviewComments(ctx, "o/r", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("ReviewComments err = %v", err)
	}
	if _, err := c.PullCommits(ctx, "o/r", 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("PullCommits err = %v", err)
	}
}

func TestIssueRepo(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/etcd-io/bbolt/issues/5": "etcd-io/bbolt",
		"https://github.com/o/r.js/pull/7":          "o/r.js",
	} {
		got, err := Issue{HTMLURL: url}.Repo()
		if err != nil || got != want {
			t.Errorf("Repo(%q) = %q, %v; want %q", url, got, err, want)
		}
	}
	for _, bad := range []string{"", "https://example.com/", "https://github.com/only", "https://github.com/a b/c/pull/1", "%zz"} {
		if _, err := (Issue{HTMLURL: bad}).Repo(); err == nil {
			t.Errorf("Repo(%q) succeeded, want error", bad)
		}
	}
}

func TestReviewsPagesUpToTen(t *testing.T) {
	hits := 0
	c, _ := testClient(t, pagesHandler(t, "/repos/o/r/pulls/7/reviews", 10, `{"user":{"login":"bob"},"state":"APPROVED"}`, &hits))
	got, err := c.Reviews(context.Background(), "o/r", 7)
	if err != nil {
		t.Fatal(err)
	}
	if hits != 10 || len(got) != 10 {
		t.Errorf("hits=%d len=%d, want 10 pages", hits, len(got))
	}
}
