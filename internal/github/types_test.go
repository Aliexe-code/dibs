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
