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
