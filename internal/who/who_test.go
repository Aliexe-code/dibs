// SPDX-License-Identifier: Apache-2.0

// Tests for Run against an httptest fake GitHub API.
package who

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

var testNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// fakeWhoGitHub serves the subset of the GitHub API that Run calls.
type fakeWhoGitHub struct {
	mu              sync.Mutex
	paths           []string
	repoStatus      int
	contents        map[string]string
	contentsStatus  map[string]int
	commits         []github.Commit
	commitsStatus   int
	commitPulls     map[string][]github.PullRequest
	commitPullsStat map[string]int
	reviews         map[int][]github.Review
	reviewsStatus   map[int]int
}

func (f *fakeWhoGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.mu.Unlock()
		p := r.URL.Path
		switch {
		case p == "/repos/o/r":
			if f.repoStatus != 0 {
				http.Error(w, `{"message":"Not Found"}`, f.repoStatus)
				return
			}
			writeJSON(t, w, map[string]any{"full_name": "o/r"})
		case strings.HasPrefix(p, "/repos/o/r/contents/"):
			file := strings.TrimPrefix(p, "/repos/o/r/contents/")
			f.mu.Lock()
			status := f.contentsStatus[file]
			content, ok := f.contents[file]
			f.mu.Unlock()
			if status != 0 {
				http.Error(w, `{"message":"boom"}`, status)
				return
			}
			if !ok {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			writeJSON(t, w, map[string]string{
				"encoding": "base64",
				"content":  base64.StdEncoding.EncodeToString([]byte(content)),
			})
		case p == "/repos/o/r/commits":
			if f.commitsStatus != 0 {
				http.Error(w, `{"message":"Validation Failed"}`, f.commitsStatus)
				return
			}
			commits := f.commits
			if commits == nil {
				commits = []github.Commit{}
			}
			writeJSON(t, w, commits)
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
			writeJSON(t, w, prs)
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
			writeJSON(t, w, revs)
		default:
			t.Errorf("unexpected request path %q", p)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	return c
}

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func (f *fakeWhoGitHub) requested() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func (f *fakeWhoGitHub) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

func makeCommit(sha, login, userType string, date time.Time) github.Commit {
	c := github.Commit{SHA: sha}
	if login != "" {
		c.Author = &github.User{Login: login, Type: userType}
	}
	c.Commit.Author.Date = date
	return c
}

func makePR(number int, login string, merged bool) github.PullRequest {
	pr := github.PullRequest{Number: number, User: github.User{Login: login, Type: "User"}}
	if merged {
		at := testNow
		pr.MergedAt = &at
	}
	return pr
}

func makeReview(login, userType string, at time.Time) github.Review {
	return github.Review{User: github.User{Login: login, Type: userType}, State: "APPROVED", SubmittedAt: at}
}

func personByLogin(t *testing.T, rep Report, login string) Person {
	t.Helper()
	for _, p := range rep.People {
		if p.Login == login {
			return p
		}
	}
	t.Fatalf("person %q not in People %+v", login, rep.People)
	return Person{}
}

func TestRunRepoNotFound(t *testing.T) {
	fake := &fakeWhoGitHub{repoStatus: http.StatusNotFound}
	c := fake.client(t)
	_, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{})
	if err == nil || !strings.Contains(err.Error(), "repository not found") {
		t.Fatalf("err = %v, want containing %q", err, "repository not found")
	}
	if fake.count() != 1 {
		t.Errorf("requests = %d, want 1 (repo checked first)", fake.count())
	}
}

func TestRunInvalidBeforeRequests(t *testing.T) {
	cases := []struct{ repo, path string }{
		{"bad", "a/b.go"},
		{"a/b/c", "a/b.go"},
		{"", "a/b.go"},
		{"o/r", ""},
		{"o/r", "/"},
		{"o/r", "///"},
	}
	for _, tt := range cases {
		fake := &fakeWhoGitHub{}
		c := fake.client(t)
		if _, err := Run(context.Background(), c, tt.repo, tt.path, testNow, Options{}); err == nil {
			t.Errorf("Run(%q, %q): want error", tt.repo, tt.path)
		}
		if fake.count() != 0 {
			t.Errorf("Run(%q, %q): requests = %d, want 0", tt.repo, tt.path, fake.count())
		}
	}
}

func TestRunOwnersWalk(t *testing.T) {
	fake := &fakeWhoGitHub{contents: map[string]string{
		"a/b/c.go/OWNERS": "approvers:\n- eve\n",
		"a/b/OWNERS":      "# comment\napprovers:\n- alice # lead\n- \"bob\"\nreviewers:\n  - 'carol'\noptions:\n  no_parent_owners: false\n",
		"a/OWNERS":        "reviewers:\n- dave\napprovers:\n- frank\n",
		"OWNERS":          "approvers:\n- alice\n- grace\nreviewers:\n- carol\n",
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b/c.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Owner{
		{Name: "@eve", Source: "OWNERS approver", File: "a/b/c.go/OWNERS"},
		{Name: "@alice", Source: "OWNERS approver", File: "a/b/OWNERS"},
		{Name: "@bob", Source: "OWNERS approver", File: "a/b/OWNERS"},
		{Name: "@carol", Source: "OWNERS reviewer", File: "a/b/OWNERS"},
		{Name: "@dave", Source: "OWNERS reviewer", File: "a/OWNERS"},
		{Name: "@frank", Source: "OWNERS approver", File: "a/OWNERS"},
		{Name: "@grace", Source: "OWNERS approver", File: "OWNERS"},
	}
	if !reflect.DeepEqual(rep.Owners, want) {
		t.Errorf("Owners = %+v\nwant %+v", rep.Owners, want)
	}
}

func TestRunOwnersNoParentOwners(t *testing.T) {
	fake := &fakeWhoGitHub{contents: map[string]string{
		"a/b/OWNERS": "approvers:\n- alice\noptions:\n  no_parent_owners: true\n",
		"a/OWNERS":   "approvers:\n- bob\n",
		"OWNERS":     "approvers:\n- carol\n",
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b/c.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Owner{{Name: "@alice", Source: "OWNERS approver", File: "a/b/OWNERS"}}
	if !reflect.DeepEqual(rep.Owners, want) {
		t.Errorf("Owners = %+v, want %+v", rep.Owners, want)
	}
}

func TestRunCommitsCounting(t *testing.T) {
	fake := &fakeWhoGitHub{commits: []github.Commit{
		makeCommit("s1", "alice", "User", testNow.AddDate(0, 0, -2)),
		makeCommit("s2", "alice", "User", testNow.AddDate(0, 0, -10)),
		makeCommit("s3", "dependabot[bot]", "Bot", testNow.AddDate(0, 0, -1)),
		makeCommit("s4", "ci-bot", "User", testNow.AddDate(0, 0, -1)),
		makeCommit("s5", "", "", testNow.AddDate(0, 0, -1)),
		makeCommit("s6", "carol", "User", testNow.AddDate(0, 0, -30)),
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.People) != 2 {
		t.Fatalf("People = %+v, want alice and carol only", rep.People)
	}
	alice := personByLogin(t, rep, "alice")
	if alice.Commits != 2 || !alice.LastActive.Equal(testNow.AddDate(0, 0, -2)) {
		t.Errorf("alice = %+v, want 2 commits last active 2d ago", alice)
	}
	carol := personByLogin(t, rep, "carol")
	if carol.Commits != 1 || !carol.LastActive.Equal(testNow.AddDate(0, 0, -30)) {
		t.Errorf("carol = %+v, want 1 commit last active 30d ago", carol)
	}
}

func TestRunCommitsHundredNote(t *testing.T) {
	var commits []github.Commit
	for i := 0; i < 100; i++ {
		commits = append(commits, makeCommit(fmt.Sprintf("s%03d", i), "alice", "User", testNow.AddDate(0, 0, -1)))
	}
	fake := &fakeWhoGitHub{commits: commits}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range rep.Notes {
		if strings.Contains(n, "100") {
			found = true
		}
	}
	if !found {
		t.Errorf("Notes = %q, want a note mentioning 100", rep.Notes)
	}
	if alice := personByLogin(t, rep, "alice"); alice.Commits != 100 {
		t.Errorf("alice commits = %d, want 100", alice.Commits)
	}
}

func TestRunCommitsError(t *testing.T) {
	fake := &fakeWhoGitHub{commitsStatus: http.StatusUnprocessableEntity}
	c := fake.client(t)
	if _, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{}); err == nil {
		t.Fatal("want error when commits call fails")
	}
}

func TestRunReviewsCounting(t *testing.T) {
	at := func(daysAgo int) time.Time { return testNow.AddDate(0, 0, -daysAgo) }
	fake := &fakeWhoGitHub{
		commits: []github.Commit{
			makeCommit("s1", "alice", "User", at(1)),
			makeCommit("s2", "bob", "User", at(2)),
			makeCommit("s3", "alice", "User", at(3)),
		},
		commitPulls: map[string][]github.PullRequest{
			"s1": {makePR(10, "alice", true)},
			"s2": {makePR(10, "alice", true), makePR(11, "carol", false)},
			"s3": {makePR(12, "bob", true)},
		},
		reviews: map[int][]github.Review{
			10: {
				makeReview("bob", "User", at(1)),
				makeReview("bob", "User", at(1)),
				makeReview("alice", "User", testNow),
				makeReview("dependabot[bot]", "Bot", testNow),
				makeReview("carol", "User", at(5)),
			},
			12: {
				makeReview("alice", "User", at(2)),
				makeReview("bob", "User", testNow),
			},
		},
	}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	alice := personByLogin(t, rep, "alice")
	if alice.Commits != 2 || alice.Reviews != 1 || !alice.LastActive.Equal(at(1)) {
		t.Errorf("alice = %+v, want commits2 reviews1 lastActive -1d", alice)
	}
	bob := personByLogin(t, rep, "bob")
	if bob.Commits != 1 || bob.Reviews != 1 || !bob.LastActive.Equal(at(1)) {
		t.Errorf("bob = %+v, want commits1 reviews1 lastActive -1d", bob)
	}
	carol := personByLogin(t, rep, "carol")
	if carol.Commits != 0 || carol.Reviews != 1 || !carol.LastActive.Equal(at(5)) {
		t.Errorf("carol = %+v, want commits0 reviews1 lastActive -5d", carol)
	}
	if len(rep.People) != 3 {
		t.Errorf("People = %+v, want exactly alice, bob, carol", rep.People)
	}
	reviews10 := 0
	for _, p := range fake.requested() {
		if p == "/repos/o/r/pulls/10/reviews" {
			reviews10++
		}
		if p == "/repos/o/r/pulls/11/reviews" {
			t.Errorf("unmerged PR 11 must not have its reviews fetched; paths %v", fake.requested())
		}
	}
	if reviews10 != 1 {
		t.Errorf("PR10 reviews fetched %d times, want 1 (deduped)", reviews10)
	}
}

func TestRunReviewsSampleLimit(t *testing.T) {
	fake := &fakeWhoGitHub{
		commits: []github.Commit{
			makeCommit("s1", "alice", "User", testNow.AddDate(0, 0, -1)),
			makeCommit("s2", "bob", "User", testNow.AddDate(0, 0, -2)),
			makeCommit("s3", "carol", "User", testNow.AddDate(0, 0, -3)),
		},
		commitPulls: map[string][]github.PullRequest{
			"s1": {makePR(20, "alice", true)},
			"s2": {makePR(21, "bob", true)},
			"s3": {makePR(22, "carol", true)},
		},
		reviews: map[int][]github.Review{
			20: {makeReview("dave", "User", testNow.AddDate(0, 0, -1))},
			21: {makeReview("dave", "User", testNow.AddDate(0, 0, -2))},
			22: {makeReview("dave", "User", testNow.AddDate(0, 0, -3))},
		},
	}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{PRSample: 1})
	if err != nil {
		t.Fatal(err)
	}
	if dave := personByLogin(t, rep, "dave"); dave.Reviews != 1 {
		t.Errorf("dave reviews = %d, want 1 (PRSample=1)", dave.Reviews)
	}
	for _, p := range fake.requested() {
		if strings.Contains(p, "/commits/s2/pulls") || strings.Contains(p, "/commits/s3/pulls") {
			t.Errorf("PRSample=1 must not trace s2/s3, path %q in %v", p, fake.requested())
		}
		if p == "/repos/o/r/pulls/21/reviews" || p == "/repos/o/r/pulls/22/reviews" {
			t.Errorf("PRSample=1 must not fetch reviews for PR21/22, paths %v", fake.requested())
		}
	}
}

func TestRunReviewsLookupFailure(t *testing.T) {
	fake := &fakeWhoGitHub{
		commits: []github.Commit{
			makeCommit("s1", "alice", "User", testNow.AddDate(0, 0, -1)),
			makeCommit("s2", "bob", "User", testNow.AddDate(0, 0, -2)),
		},
		commitPulls: map[string][]github.PullRequest{
			"s1": {makePR(20, "alice", true)},
			"s2": {makePR(21, "bob", true)},
		},
		reviewsStatus: map[int]int{20: http.StatusInternalServerError},
		reviews: map[int][]github.Review{
			21: {makeReview("carol", "User", testNow.AddDate(0, 0, -2))},
		},
	}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range rep.Notes {
		if n == "1 PR lookups failed; review counts may be incomplete" {
			found = true
		}
	}
	if !found {
		t.Errorf("Notes = %q, want %q", rep.Notes, "1 PR lookups failed; review counts may be incomplete")
	}
	if carol := personByLogin(t, rep, "carol"); carol.Reviews != 1 {
		t.Errorf("carol reviews = %d, want 1 (other PR still counted)", carol.Reviews)
	}
}

func TestRunCommitPullsFailureNote(t *testing.T) {
	fake := &fakeWhoGitHub{
		commits: []github.Commit{
			makeCommit("s1", "alice", "User", testNow.AddDate(0, 0, -1)),
			makeCommit("s2", "bob", "User", testNow.AddDate(0, 0, -2)),
		},
		commitPullsStat: map[string]int{"s1": http.StatusInternalServerError},
		commitPulls: map[string][]github.PullRequest{
			"s2": {makePR(21, "bob", true)},
		},
		reviews: map[int][]github.Review{
			21: {makeReview("carol", "User", testNow.AddDate(0, 0, -2))},
		},
	}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/b.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, n := range rep.Notes {
		if n == "1 PR lookups failed; review counts may be incomplete" {
			found = true
		}
	}
	if !found {
		t.Errorf("Notes = %q, want %q", rep.Notes, "1 PR lookups failed; review counts may be incomplete")
	}
}

func TestRunRankingRolesAndSuggested(t *testing.T) {
	at := func(daysAgo int) time.Time { return testNow.AddDate(0, 0, -daysAgo) }
	var commits []github.Commit
	commits = append(commits, makeCommit("s-both", "both", "User", at(2)))
	for i := 0; i < 3; i++ {
		commits = append(commits, makeCommit(fmt.Sprintf("s-a%d", i), "alice", "User", at(1+i)))
	}
	for i := 0; i < 5; i++ {
		commits = append(commits, makeCommit(fmt.Sprintf("s-c%d", i), "carol", "User", at(100)))
	}
	fake := &fakeWhoGitHub{
		contents: map[string]string{
			".github/CODEOWNERS": "*.go @both @owneronly alice@example.com\n",
			"a/OWNERS":           "approvers:\n- both\nreviewers:\n- both\n- revieweronly\n",
		},
		commits: commits,
		commitPulls: map[string][]github.PullRequest{
			"s-both": {makePR(30, "zoe", true)},
			"s-a0":   {makePR(31, "zoe", true)},
			"s-a1":   {makePR(32, "zoe", true)},
		},
		reviews: map[int][]github.Review{
			30: {makeReview("both", "User", at(2)), makeReview("alice", "User", at(2))},
			31: {makeReview("both", "User", at(1))},
			32: {},
		},
	}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "a/x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var logins []string
	for _, p := range rep.People {
		logins = append(logins, p.Login)
	}
	wantOrder := []string{"both", "alice", "carol", "owneronly", "revieweronly"}
	if !reflect.DeepEqual(logins, wantOrder) {
		t.Errorf("People order = %v, want %v (people %+v)", logins, wantOrder, rep.People)
	}
	both := personByLogin(t, rep, "both")
	if both.Commits != 1 || both.Reviews != 2 || both.Score != 14 {
		t.Errorf("both = %+v, want commits1 reviews2 score14 (6+1+5+2)", both)
	}
	if !reflect.DeepEqual(both.Roles, []string{"approver", "owner", "reviewer"}) {
		t.Errorf("both Roles = %v, want [approver owner reviewer]", both.Roles)
	}
	if alice := personByLogin(t, rep, "alice"); alice.Score != 6 || len(alice.Roles) != 0 {
		t.Errorf("alice = %+v, want score6 no roles", alice)
	}
	if carol := personByLogin(t, rep, "carol"); carol.Score != 5 {
		t.Errorf("carol = %+v, want score5", carol)
	}
	owneronly := personByLogin(t, rep, "owneronly")
	if owneronly.Commits != 0 || owneronly.Reviews != 0 || owneronly.Score != 5 || !owneronly.LastActive.IsZero() {
		t.Errorf("owneronly = %+v, want zero counts, score5, zero LastActive", owneronly)
	}
	if !reflect.DeepEqual(owneronly.Roles, []string{"owner"}) {
		t.Errorf("owneronly Roles = %v, want [owner]", owneronly.Roles)
	}
	if ro := personByLogin(t, rep, "revieweronly"); ro.Score != 2 || !reflect.DeepEqual(ro.Roles, []string{"reviewer"}) {
		t.Errorf("revieweronly = %+v, want score2 roles [reviewer]", ro)
	}
	for _, p := range rep.People {
		if strings.Contains(p.Login, "@") {
			t.Errorf("email owner must not become a person, got %+v", p)
		}
	}
	if !reflect.DeepEqual(rep.Suggested, []string{"both", "alice"}) {
		t.Errorf("Suggested = %v, want [both alice]", rep.Suggested)
	}
}

func TestRunSuggestedLimitThree(t *testing.T) {
	var commits []github.Commit
	counts := map[string]int{"p1": 4, "p2": 3, "p3": 2, "p4": 1}
	for login, n := range counts {
		for i := 0; i < n; i++ {
			commits = append(commits, makeCommit(fmt.Sprintf("s-%s-%d", login, i), login, "User", testNow.AddDate(0, 0, -1)))
		}
	}
	fake := &fakeWhoGitHub{commits: commits}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rep.Suggested, []string{"p1", "p2", "p3"}) {
		t.Errorf("Suggested = %v, want [p1 p2 p3]", rep.Suggested)
	}
}

func TestRunOwnerOnlyTeamAndEmail(t *testing.T) {
	fake := &fakeWhoGitHub{contents: map[string]string{
		"CODEOWNERS": "* @org/team alice@example.com @solo\n",
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.People) != 2 {
		t.Fatalf("People = %+v, want org/team and solo only", rep.People)
	}
	team := personByLogin(t, rep, "org/team")
	if team.Score != 5 || !reflect.DeepEqual(team.Roles, []string{"owner"}) {
		t.Errorf("org/team = %+v, want score5 roles [owner]", team)
	}
	if solo := personByLogin(t, rep, "solo"); solo.Score != 5 {
		t.Errorf("solo = %+v, want score5", solo)
	}
	if len(rep.Suggested) != 0 {
		t.Errorf("Suggested = %v, want none (no recent activity)", rep.Suggested)
	}
}

func TestRunSuggestedNoneActive(t *testing.T) {
	fake := &fakeWhoGitHub{commits: []github.Commit{
		makeCommit("s1", "old1", "User", testNow.AddDate(0, 0, -200)),
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Suggested) != 0 {
		t.Errorf("Suggested = %v, want empty", rep.Suggested)
	}
}

func TestRunRepoOtherError(t *testing.T) {
	fake := &fakeWhoGitHub{repoStatus: http.StatusInternalServerError}
	c := fake.client(t)
	if _, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{}); err == nil {
		t.Fatal("want error for repo 500")
	}
}

func TestRunCodeOwnersFetchError(t *testing.T) {
	fake := &fakeWhoGitHub{contentsStatus: map[string]int{".github/CODEOWNERS": http.StatusInternalServerError}}
	c := fake.client(t)
	if _, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{}); err == nil {
		t.Fatal("want error when .github/CODEOWNERS fetch fails with 500")
	}
}

func TestRunOwnersFetchError(t *testing.T) {
	fake := &fakeWhoGitHub{contentsStatus: map[string]int{"OWNERS": http.StatusInternalServerError}}
	c := fake.client(t)
	if _, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{}); err == nil {
		t.Fatal("want error when OWNERS fetch fails with 500")
	}
}

func TestRunOwnersOddLines(t *testing.T) {
	fake := &fakeWhoGitHub{contents: map[string]string{
		"OWNERS": "approvers:\n- \n- @prefixed\nstray line here\n- \"unclosed\nbogus:\n- ignored\nreviewers:\n  justaword\n- ok\n",
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Owner{
		{Name: "@prefixed", Source: "OWNERS approver", File: "OWNERS"},
		{Name: "@unclosed", Source: "OWNERS approver", File: "OWNERS"},
		{Name: "@ok", Source: "OWNERS reviewer", File: "OWNERS"},
	}
	if !reflect.DeepEqual(rep.Owners, want) {
		t.Errorf("Owners = %+v, want %+v", rep.Owners, want)
	}
}

func TestRunCodeOwnersFileOrder(t *testing.T) {
	fake := &fakeWhoGitHub{contents: map[string]string{
		"CODEOWNERS": "* @alice\ninternal/ @bob\n",
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "internal/x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Owner{{Name: "@bob", Source: "CODEOWNERS", File: "CODEOWNERS", Rule: "internal/"}}
	if fmt.Sprint(rep.Owners) != fmt.Sprint(want) {
		t.Errorf("Owners = %+v, want %+v", rep.Owners, want)
	}
	for _, p := range fake.requested() {
		if strings.Contains(p, "docs/CODEOWNERS") {
			t.Errorf("docs/CODEOWNERS must never be requested, paths %v", fake.requested())
		}
	}
}

func TestRunCodeOwnersPrefersDotGithub(t *testing.T) {
	fake := &fakeWhoGitHub{contents: map[string]string{
		".github/CODEOWNERS": "* @alice\n",
		"CODEOWNERS":         "* @bob\n",
		"docs/CODEOWNERS":    "* @carol\n",
	}}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Owner{{Name: "@alice", Source: "CODEOWNERS", File: ".github/CODEOWNERS", Rule: "*"}}
	if fmt.Sprint(rep.Owners) != fmt.Sprint(want) {
		t.Errorf("Owners = %+v, want %+v", rep.Owners, want)
	}
	for _, p := range fake.requested() {
		if p == "/repos/o/r/contents/CODEOWNERS" || strings.Contains(p, "docs/CODEOWNERS") {
			t.Errorf("later CODEOWNERS files must not be requested once .github/CODEOWNERS exists, paths %v", fake.requested())
		}
	}
}

func TestRunCodeOwnersNone(t *testing.T) {
	fake := &fakeWhoGitHub{}
	c := fake.client(t)
	rep, err := Run(context.Background(), c, "o/r", "x.go", testNow, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Owners) != 0 {
		t.Errorf("Owners = %+v, want none", rep.Owners)
	}
	// All three locations tried, in order, before giving up.
	var codeownersReqs []string
	for _, p := range fake.requested() {
		if strings.HasSuffix(p, "CODEOWNERS") {
			codeownersReqs = append(codeownersReqs, strings.TrimPrefix(p, "/repos/o/r/contents/"))
		}
	}
	want := "[.github/CODEOWNERS CODEOWNERS docs/CODEOWNERS]"
	if fmt.Sprint(codeownersReqs) != want {
		t.Errorf("CODEOWNERS requests = %v, want %s", codeownersReqs, want)
	}
}
