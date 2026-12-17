// SPDX-License-Identifier: Apache-2.0

// Tests for dibs who argument handling and output.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/who"
)

// fakeWhoCLI serves the GitHub endpoints dibs who needs.
type fakeWhoCLI struct {
	mu              sync.Mutex
	repoStatus      int
	contents        map[string]string
	commits         []github.Commit
	commitPulls     map[string][]github.PullRequest
	commitPullsStat map[string]int
	reviews         map[int][]github.Review
	reviewsStatus   map[int]int
}

func (f *fakeWhoCLI) use(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/repos/o/r":
			if f.repoStatus != 0 {
				http.Error(w, `{"message":"Not Found"}`, f.repoStatus)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": "o/r"})
		case strings.HasPrefix(p, "/repos/o/r/contents/"):
			file := strings.TrimPrefix(p, "/repos/o/r/contents/")
			f.mu.Lock()
			content, ok := f.contents[file]
			f.mu.Unlock()
			if !ok {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(content)),
			})
		case p == "/repos/o/r/commits":
			commits := f.commits
			if commits == nil {
				commits = []github.Commit{}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(commits)
		case strings.HasPrefix(p, "/repos/o/r/commits/") && strings.HasSuffix(p, "/pulls"):
			sha := strings.TrimSuffix(strings.TrimPrefix(p, "/repos/o/r/commits/"), "/pulls")
			f.mu.Lock()
			status := f.commitPullsStat[sha]
			prs := f.commitPulls[sha]
			f.mu.Unlock()
			if status != 0 {
				http.Error(w, `{"message":"boom"}`, status)
				return
			}
			if prs == nil {
				prs = []github.PullRequest{}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(prs)
		case strings.HasPrefix(p, "/repos/o/r/pulls/") && strings.HasSuffix(p, "/reviews"):
			n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(p, "/repos/o/r/pulls/"), "/reviews"))
			if err != nil {
				http.NotFound(w, r)
				return
			}
			f.mu.Lock()
			status := f.reviewsStatus[n]
			revs := f.reviews[n]
			f.mu.Unlock()
			if status != 0 {
				http.Error(w, `{"message":"boom"}`, status)
				return
			}
			if revs == nil {
				revs = []github.Review{}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(revs)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := github.New("")
	client.BaseURL = srv.URL
	client.MaxRetries = 0
	old := findNewClient
	findNewClient = func() *github.Client { return client }
	t.Cleanup(func() { findNewClient = old })
}

func cliWhoCommit(sha, login string, at time.Time) github.Commit {
	c := github.Commit{SHA: sha, Author: &github.User{Login: login, Type: "User"}}
	c.Commit.Author.Date = at
	return c
}

func cliWhoPR(number int, login string) github.PullRequest {
	at := time.Now()
	return github.PullRequest{Number: number, User: github.User{Login: login, Type: "User"}, MergedAt: &at}
}

func cliWhoReview(login string, at time.Time) github.Review {
	return github.Review{User: github.User{Login: login, Type: "User"}, State: "APPROVED", SubmittedAt: at}
}

// whoTableFake returns a fake with one CODEOWNERS owner, one OWNERS
// approver, and two active people.
func whoTableFake() *fakeWhoCLI {
	now := time.Now()
	return &fakeWhoCLI{
		contents: map[string]string{
			".github/CODEOWNERS": "* @ahrtr\n",
			"internal/OWNERS":    "approvers:\n- bob\n",
		},
		commits: []github.Commit{
			cliWhoCommit("s1", "ahrtr", now.Add(-48*time.Hour)),
			cliWhoCommit("s2", "ahrtr", now.Add(-10*24*time.Hour)),
			cliWhoCommit("s3", "tjungblu", now.Add(-48*time.Hour)),
		},
		commitPulls: map[string][]github.PullRequest{
			"s1": {cliWhoPR(7, "zoe")},
		},
		reviews: map[int][]github.Review{
			7: {cliWhoReview("ahrtr", now.Add(-48*time.Hour))},
		},
	}
}

func TestRunWhoMissingAndExtraArgs(t *testing.T) {
	for _, args := range [][]string{
		{"who"},
		{"who", "o/r", "a/b.go", "extra"},
		{"who", "o/r"},
	} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want errUsage", args, err)
		}
	}
}

func TestRunWhoHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"who", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run(who -h) = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"dibs who", "days", "prs", "json"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("who -h output missing %q:\n%s", want, errOut.String())
		}
	}
}

func TestRunWhoTableOutput(t *testing.T) {
	whoTableFake().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"who", "o/r", "internal/x.go"}, &out, &errOut); err != nil {
		t.Fatalf("run(who): %v (stderr: %s)", err, errOut.String())
	}
	s := out.String()
	for _, want := range []string{
		"o/r  internal/x.go",
		"Owners",
		"@ahrtr",
		"CODEOWNERS (.github/CODEOWNERS: *)",
		"@bob",
		"OWNERS approver (internal/OWNERS)",
		"People active on this path (last 365d)",
		"LOGIN", "SCORE", "REVIEWS", "COMMITS", "LAST ACTIVE", "ROLES",
		"2d ago",
		"Suggested reviewers: @ahrtr, @tjungblu",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
	// ahrtr: 2 commits + 1 review (3) + owner bonus (5) = 10, role owner.
	peopleSection := s[strings.Index(s, "People active"):]
	line := lineContaining(peopleSection, "ahrtr")
	for _, want := range []string{"10", "owner"} {
		if !strings.Contains(line, want) {
			t.Errorf("ahrtr line %q missing %q", line, want)
		}
	}
	if strings.Index(s, "@ahrtr") > strings.Index(s, "People active") {
		t.Errorf("owners should come before people:\n%s", s)
	}
}

func TestRunWhoURLForm(t *testing.T) {
	whoTableFake().use(t)
	var out, errOut bytes.Buffer
	args := []string{"who", "https://github.com/o/r/blob/main/internal/x.go"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(who URL): %v (stderr: %s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "o/r  internal/x.go") {
		t.Errorf("output missing first line:\n%s", out.String())
	}
}

func TestRunWhoNoneFoundAndNoneSuggested(t *testing.T) {
	(&fakeWhoCLI{}).use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"who", "o/r", "x.go"}, &out, &errOut); err != nil {
		t.Fatalf("run(who): %v (stderr: %s)", err, errOut.String())
	}
	s := out.String()
	for _, want := range []string{
		"  (none found)",
		"Suggested reviewers: none active in the last 90 days",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output missing %q:\n%s", want, s)
		}
	}
}

func TestRunWhoJSONOutput(t *testing.T) {
	whoTableFake().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"who", "--json", "o/r", "internal/x.go"}, &out, &errOut); err != nil {
		t.Fatalf("run(who --json): %v (stderr: %s)", err, errOut.String())
	}
	var rep who.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, out.String())
	}
	if rep.Repo != "o/r" || rep.Path != "internal/x.go" {
		t.Errorf("Repo/Path = %q/%q, want o/r/internal/x.go", rep.Repo, rep.Path)
	}
	if len(rep.Owners) != 2 || len(rep.People) == 0 || rep.People[0].Login != "ahrtr" || rep.People[0].Score != 10 {
		t.Errorf("report = %+v, want 2 owners and ahrtr score10 first", rep)
	}
	if len(rep.Suggested) != 2 || rep.Suggested[0] != "ahrtr" || rep.Suggested[1] != "tjungblu" {
		t.Errorf("Suggested = %v, want [ahrtr tjungblu]", rep.Suggested)
	}
}

func TestRunWhoDaysFlagHeader(t *testing.T) {
	whoTableFake().use(t)
	var out, errOut bytes.Buffer
	args := []string{"who", "--days", "30", "--prs", "5", "o/r", "internal/x.go"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(who --days 30): %v (stderr: %s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "People active on this path (last 30d)") {
		t.Errorf("output missing 30d header:\n%s", out.String())
	}
}

func TestRunWhoNotesPrinted(t *testing.T) {
	fake := whoTableFake()
	fake.reviewsStatus = map[int]int{7: http.StatusInternalServerError}
	fake.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"who", "o/r", "internal/x.go"}, &out, &errOut); err != nil {
		t.Fatalf("run(who): %v (stderr: %s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "note: 1 PR lookups failed; review counts may be incomplete") {
		t.Errorf("output missing note:\n%s", out.String())
	}
}
