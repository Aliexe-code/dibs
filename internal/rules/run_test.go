// SPDX-License-Identifier: Apache-2.0

// Tests for Run against an httptest fake GitHub API.
package rules

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

type fakeGitHub struct {
	mu              sync.Mutex
	paths           []string
	queries         []string
	repoStatus      int
	contents        map[string]string
	contentsStatus  map[string]int
	commits         []github.Commit
	commitsStatus   int
	pulls           []github.PullRequest
	pullsStatus     int
	checkRuns       map[string][]string
	checkRunsStatus map[string]int
	statuses        map[string][]string
	statusesStatus  map[string]int
	inflight, peak  atomic.Int32
}

func (f *fakeGitHub) track() func() {
	n := f.inflight.Add(1)
	for {
		p := f.peak.Load()
		if n <= p || f.peak.CompareAndSwap(p, n) {
			break
		}
	}
	time.Sleep(2 * time.Millisecond)
	return func() { f.inflight.Add(-1) }
}

func (f *fakeGitHub) client(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.queries = append(f.queries, r.URL.RawQuery)
		f.mu.Unlock()
		defer f.track()()
		p := r.URL.Path
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		fail := func(status int) { http.Error(w, `{"message":"boom"}`, status) }
		const base = "/repos/o/r"
		switch {
		case p == base:
			if f.repoStatus != 0 {
				fail(f.repoStatus)
				return
			}
			reply(map[string]any{"full_name": "o/r"})
		case strings.HasPrefix(p, base+"/contents/"):
			file := strings.TrimPrefix(p, base+"/contents/")
			if st := f.contentsStatus[file]; st != 0 {
				fail(st)
				return
			}
			content, ok := f.contents[file]
			if !ok {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			reply(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(content))})
		case p == base+"/commits":
			if f.commitsStatus != 0 {
				fail(f.commitsStatus)
				return
			}
			reply(append([]github.Commit{}, f.commits...))
		case p == base+"/pulls":
			if f.pullsStatus != 0 {
				fail(f.pullsStatus)
				return
			}
			reply(append([]github.PullRequest{}, f.pulls...))
		case strings.HasSuffix(p, "/check-runs"):
			sha := strings.TrimSuffix(strings.TrimPrefix(p, base+"/commits/"), "/check-runs")
			if st := f.checkRunsStatus[sha]; st != 0 {
				fail(st)
				return
			}
			runs := []map[string]string{}
			for _, n := range f.checkRuns[sha] {
				runs = append(runs, map[string]string{"name": n})
			}
			reply(map[string]any{"check_runs": runs})
		case strings.HasSuffix(p, "/status"):
			sha := strings.TrimSuffix(strings.TrimPrefix(p, base+"/commits/"), "/status")
			if st := f.statusesStatus[sha]; st != 0 {
				fail(st)
				return
			}
			sts := []map[string]string{}
			for _, n := range f.statuses[sha] {
				sts = append(sts, map[string]string{"context": n})
			}
			reply(map[string]any{"statuses": sts})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	return c
}

func (f *fakeGitHub) requests() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

func commit(sha, msg string, parents ...string) github.Commit {
	c := github.Commit{SHA: sha}
	c.Commit.Message = msg
	for _, p := range parents {
		c.Parents = append(c.Parents, struct {
			SHA string `json:"sha"`
		}{p})
	}
	return c
}

func pull(n int, merged bool, labels ...string) github.PullRequest {
	pr := github.PullRequest{Number: n}
	pr.Head.SHA = fmt.Sprintf("sha%d", n)
	if merged {
		at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		pr.MergedAt = &at
	}
	for _, l := range labels {
		pr.Labels = append(pr.Labels, github.Label{Name: l})
	}
	return pr
}

func run(t *testing.T, f *fakeGitHub, opts Options) Report {
	t.Helper()
	rep, err := Run(context.Background(), f.client(t), "o/r", opts)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	return rep
}

func TestRunValidatesRepoBeforeAnyRequest(t *testing.T) {
	f := &fakeGitHub{}
	c := f.client(t)
	for _, bad := range []string{"", "bbolt", "a/b/c", "o/ r"} {
		if _, err := Run(context.Background(), c, bad, Options{}); err == nil {
			t.Errorf("Run(%q) succeeded, want error", bad)
		}
	}
	if n := f.requests(); n != 0 {
		t.Errorf("%d requests made for invalid repos, want 0", n)
	}
}

func TestRunAcceptsRepoURL(t *testing.T) {
	f := &fakeGitHub{}
	rep, err := Run(context.Background(), f.client(t), "https://github.com/o/r", Options{})
	if err != nil || rep.Repo != "o/r" {
		t.Fatalf("Run = %+v, %v", rep, err)
	}
}

func TestRunRepoNotFound(t *testing.T) {
	f := &fakeGitHub{repoStatus: http.StatusNotFound}
	_, err := Run(context.Background(), f.client(t), "o/r", Options{})
	if err == nil || err.Error() != "o/r: repository not found" {
		t.Fatalf("err = %v, want %q", err, "o/r: repository not found")
	}
	if n := f.requests(); n != 1 {
		t.Errorf("%d requests after a 404 repo, want 1", n)
	}
}

func TestRunRepoOtherErrorWrapped(t *testing.T) {
	f := &fakeGitHub{repoStatus: http.StatusInternalServerError}
	_, err := Run(context.Background(), f.client(t), "o/r", Options{})
	if err == nil || !strings.HasPrefix(err.Error(), "o/r: ") || strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v, want wrapped non-404 error", err)
	}
}

func TestRunEmptyRepoRulesNeverNil(t *testing.T) {
	rep := run(t, &fakeGitHub{}, Options{})
	if rep.Rules == nil || len(rep.Rules) != 0 || rep.Repo != "o/r" || rep.Contributing != "" || len(rep.Notes) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"rules":[]`) {
		t.Errorf("JSON = %s, want rules:[]", b)
	}
}

func TestRunProbesEveryFileAtMostFourAtATime(t *testing.T) {
	f := &fakeGitHub{}
	run(t, f, Options{})
	want := []string{
		"CONTRIBUTING.md", ".github/CONTRIBUTING.md", "docs/CONTRIBUTING.md", "CONTRIBUTING.rst",
		".github/pull_request_template.md", ".github/PULL_REQUEST_TEMPLATE.md", "PULL_REQUEST_TEMPLATE.md", "docs/pull_request_template.md",
		".github/dco.yml", ".prow.yaml", "OWNERS",
		".commitlintrc", ".commitlintrc.json", ".commitlintrc.yml", ".commitlintrc.yaml", "commitlint.config.js",
		".changeset/config.json",
	}
	got := map[string]bool{}
	for _, p := range f.paths {
		if file, ok := strings.CutPrefix(p, "/repos/o/r/contents/"); ok {
			got[file] = true
		}
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("file %s was not probed", w)
		}
	}
	if len(got) != len(want) {
		t.Errorf("probed %d files, want %d", len(got), len(want))
	}
	if f.peak.Load() > 4 {
		t.Errorf("peak concurrency = %d, want <= 4", f.peak.Load())
	}
}

func TestRunFilesFeedDetect(t *testing.T) {
	f := &fakeGitHub{contents: map[string]string{
		".github/CONTRIBUTING.md":          "Please sign off: git commit -s",
		"docs/CONTRIBUTING.md":             "second",
		".github/pull_request_template.md": "```release-note\n```",
		".prow.yaml":                       "",
		".changeset/config.json":           "{}",
	}}
	rep := run(t, f, Options{})
	if rep.Contributing != ".github/CONTRIBUTING.md" {
		t.Errorf("Contributing = %q", rep.Contributing)
	}
	var ids []string
	for _, r := range rep.Rules {
		ids = append(ids, r.ID+":"+r.Level)
	}
	want := []string{"dco:likely", "prow:required", "pr-template:required", "release-note:required", "changelog:required"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("rules = %v, want %v", ids, want)
	}
}

func TestRunFileLookupFailureBecomesNote(t *testing.T) {
	f := &fakeGitHub{
		contents:       map[string]string{".prow.yaml": ""},
		contentsStatus: map[string]int{"OWNERS": 500, ".github/dco.yml": 500},
	}
	rep := run(t, f, Options{})
	if !reflect.DeepEqual(rep.Notes, []string{"2 file lookups failed"}) {
		t.Errorf("Notes = %q", rep.Notes)
	}
	if _, ok := find(rep.Rules, "prow"); !ok {
		t.Errorf("rules = %+v, want prow despite failures", rep.Rules)
	}
}

func TestRunCommitsExcludeMergesAndKeepNewest30(t *testing.T) {
	var commits []github.Commit
	commits = append(commits, commit("m1", "Merge pull request #1 from a/b"), commit("m2", "Merge branch 'main'"))
	commits = append(commits, commit("m3", "feat: two parents", "p1", "p2"))
	for i := 0; i < 40; i++ {
		commits = append(commits, commit(fmt.Sprintf("c%d", i), "x\n\nSigned-off-by: A <a@x>", "p"))
	}
	f := &fakeGitHub{commits: commits}
	rep := run(t, f, Options{})
	r, ok := find(rep.Rules, "dco")
	if !ok || r.Level != "required" {
		t.Fatalf("rules = %+v, want required dco", rep.Rules)
	}
	hasEvidence(t, r, "30/30 recent commits signed off")
	for _, q := range f.queries {
		if strings.Contains(q, "path=") || strings.Contains(q, "since=") {
			t.Errorf("commits query %q should not filter by path or since", q)
		}
	}
}

func TestRunCommitsKeepOrderNewestFirst(t *testing.T) {
	// 30 signed newest commits followed by 20 unsigned: only the newest 30 count.
	var commits []github.Commit
	for i := 0; i < 30; i++ {
		commits = append(commits, commit(fmt.Sprintf("n%d", i), "x\n\nSigned-off-by: A"))
	}
	for i := 0; i < 20; i++ {
		commits = append(commits, commit(fmt.Sprintf("o%d", i), "x"))
	}
	rep := run(t, &fakeGitHub{commits: commits}, Options{})
	r, ok := find(rep.Rules, "dco")
	if !ok {
		t.Fatalf("rules = %+v, want dco", rep.Rules)
	}
	hasEvidence(t, r, "30/30 recent commits signed off")
}

func TestRunCommitsFailureIsANote(t *testing.T) {
	rep := run(t, &fakeGitHub{commitsStatus: 500, contents: map[string]string{".prow.yaml": ""}}, Options{})
	if len(rep.Notes) != 1 || !strings.HasPrefix(rep.Notes[0], "recent commits unavailable: ") {
		t.Errorf("Notes = %q", rep.Notes)
	}
	if _, ok := find(rep.Rules, "prow"); !ok {
		t.Error("prow missing; a commit failure must not be fatal")
	}
}

func TestRunMergedPRsAreSampledAndCountedOncePerPR(t *testing.T) {
	f := &fakeGitHub{
		pulls: []github.PullRequest{
			pull(1, true, "lgtm", "lgtm", "bug"),
			pull(2, false, "approved"), // unmerged: ignored
			pull(3, true, "lgtm"),
			pull(4, true),
		},
		checkRuns: map[string][]string{
			"sha1": {"DCO", "DCO", "build"},
			"sha2": {"DCO"},
			"sha3": {"DCO"},
		},
		statuses: map[string][]string{
			"sha1": {"DCO", "tide"}, // DCO again as a status: still once for PR 1
			"sha3": {"tide"},
		},
	}
	rep := run(t, f, Options{PRs: 10})
	dco, ok := find(rep.Rules, "dco")
	if !ok || dco.Level != "required" {
		t.Fatalf("rules = %+v", rep.Rules)
	}
	hasEvidence(t, dco, `check "DCO" on 2/3 recent merged PRs`)
	prow, _ := find(rep.Rules, "prow")
	hasEvidence(t, prow, `check "tide" on 2/3 recent merged PRs`)
	hasEvidence(t, prow, `label "lgtm" on 2/3 recent merged PRs`)
	for _, p := range f.paths {
		if strings.Contains(p, "sha2") {
			t.Errorf("unmerged PR was looked up: %s", p)
		}
	}
	for _, q := range f.queries {
		if strings.Contains(q, "state=closed") && !strings.Contains(q, "sort=updated") {
			t.Errorf("pulls query = %q", q)
		}
	}
}

func TestRunLimitsSampleToOptionsPRs(t *testing.T) {
	var pulls []github.PullRequest
	for i := 1; i <= 15; i++ {
		pulls = append(pulls, pull(i, true, "lgtm"))
	}
	rep := run(t, &fakeGitHub{pulls: pulls}, Options{PRs: 3})
	prow, _ := find(rep.Rules, "prow")
	hasEvidence(t, prow, `label "lgtm" on 3/3 recent merged PRs`)

	rep = run(t, &fakeGitHub{pulls: pulls}, Options{})
	prow, _ = find(rep.Rules, "prow")
	hasEvidence(t, prow, fmt.Sprintf(`label "lgtm" on %d/%d recent merged PRs`, DefaultPRs, DefaultPRs))
	rep = run(t, &fakeGitHub{pulls: pulls}, Options{PRs: -5})
	prow, _ = find(rep.Rules, "prow")
	hasEvidence(t, prow, fmt.Sprintf(`label "lgtm" on %d/%d recent merged PRs`, DefaultPRs, DefaultPRs))
}

func TestRunLimitSkipsUnmergedBeforeCounting(t *testing.T) {
	pulls := []github.PullRequest{pull(1, false, "lgtm"), pull(2, false), pull(3, true, "lgtm"), pull(4, true, "lgtm"), pull(5, true)}
	rep := run(t, &fakeGitHub{pulls: pulls}, Options{PRs: 2})
	prow, _ := find(rep.Rules, "prow")
	hasEvidence(t, prow, `label "lgtm" on 2/2 recent merged PRs`)
}

func TestRunPRCheckLookupFailuresAreNotes(t *testing.T) {
	f := &fakeGitHub{
		pulls:           []github.PullRequest{pull(1, true), pull(2, true), pull(3, true)},
		checkRuns:       map[string][]string{"sha3": {"tide"}},
		checkRunsStatus: map[string]int{"sha1": 500, "sha2": 500},
		statusesStatus:  map[string]int{"sha2": 500},
	}
	rep := run(t, f, Options{})
	if !reflect.DeepEqual(rep.Notes, []string{"2 PR check lookups failed"}) {
		t.Errorf("Notes = %q", rep.Notes)
	}
	prow, ok := find(rep.Rules, "prow")
	if !ok {
		t.Fatalf("rules = %+v", rep.Rules)
	}
	hasEvidence(t, prow, `check "tide" on 1/3 recent merged PRs`)
}

func TestRunPullsFailureIsANote(t *testing.T) {
	rep := run(t, &fakeGitHub{pullsStatus: 500}, Options{})
	if len(rep.Notes) != 1 || !strings.HasPrefix(rep.Notes[0], "recent merged PRs unavailable: ") {
		t.Errorf("Notes = %q", rep.Notes)
	}
}

func TestRunPRLookupsAtMostFourAtATime(t *testing.T) {
	var pulls []github.PullRequest
	for i := 1; i <= 10; i++ {
		pulls = append(pulls, pull(i, true))
	}
	f := &fakeGitHub{pulls: pulls}
	run(t, f, Options{})
	if f.peak.Load() > 4 {
		t.Errorf("peak concurrency = %d, want <= 4", f.peak.Load())
	}
}

func TestRunReportIsDeterministic(t *testing.T) {
	mk := func() *fakeGitHub {
		return &fakeGitHub{
			pulls:     []github.PullRequest{pull(1, true, "lgtm", "approved"), pull(2, true, "approved")},
			checkRuns: map[string][]string{"sha1": {"DCO", "cla/x", "tide"}, "sha2": {"tide", "DCO"}},
		}
	}
	first := run(t, mk(), Options{})
	for i := 0; i < 10; i++ {
		if again := run(t, mk(), Options{}); !reflect.DeepEqual(first, again) {
			t.Fatalf("run %d differs:\n%+v\n%+v", i, first, again)
		}
	}
}

func TestRunReturnsContextErrorInsteadOfNotes(t *testing.T) {
	// Cancel when the named path is first requested, so the cancellation lands
	// in a specific gather phase.
	for _, trigger := range []string{"/contents/", "/commits", "/pulls", "/check-runs"} {
		t.Run(trigger, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f := &fakeGitHub{pulls: []github.PullRequest{pull(1, true)}}
			inner := f.client(t)
			base := inner.HTTP.Transport
			if base == nil {
				base = http.DefaultTransport
			}
			inner.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				resp, err := base.RoundTrip(r)
				if strings.Contains(r.URL.Path, trigger) {
					cancel()
				}
				return resp, err
			})
			rep, err := Run(ctx, inner, "o/r", Options{})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled (report %+v)", err, rep)
			}
			if rep.Notes != nil || rep.Rules != nil {
				t.Errorf("report = %+v, want zero", rep)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
