// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/config"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
)

// fakes records every call the UI makes through Sources.
type fakes struct {
	mu        sync.Mutex
	mineCalls int
	mineCtxs  []context.Context
	mineFn    func(call int) (mine.Report, error) // nil: sampleReport
	opened    []string
	openErr   error

	// Slice 2. Nil fns return the sample reports; the *Calls slices record every call.
	findCalls   int
	findQueries []find.Query // the query of every Find call
	retryQuery  []find.Query // the query of every RetryFind call
	checkStale  []time.Duration
	checkCalls  []github.IssueRef
	rulesCalls  []string
	healthCalls []string
	findFn      func(call int) (find.Result, error)
	findProg    func(progress func(find.Progress)) // nil: no progress; called inside Find
	retryCalls  []find.Result                      // the previous result of every RetryFind call
	retryFn     func(call int, prev find.Result) (find.Result, error)
	retryProg   func(progress func(find.Progress)) // nil: no progress; called inside RetryFind
	checkFn     func(call int, ref github.IssueRef) (check.Report, error)
	rulesFn     func(call int, repo string) (rules.Report, error)
	healthFn    func(call int, repo string) (health.Report, error)
}

// all is sources() with Find, Check, Rules and Health wired as well.
func (f *fakes) all() Sources {
	src := f.sources()
	src.ParseQuery = fakeParse
	src.Find = func(_ context.Context, q find.Query, progress func(find.Progress)) (find.Result, error) {
		f.mu.Lock()
		f.findCalls++
		f.findQueries = append(f.findQueries, q)
		call, fn, prog := f.findCalls, f.findFn, f.findProg
		f.mu.Unlock()
		if prog != nil {
			prog(progress)
		}
		if fn != nil {
			return fn(call)
		}
		return sampleFind(), nil
	}
	src.RetryFind = func(_ context.Context, q find.Query, prev find.Result, progress func(find.Progress)) (find.Result, error) {
		f.mu.Lock()
		f.retryQuery = append(f.retryQuery, q)
		f.retryCalls = append(f.retryCalls, prev)
		call, fn, prog := len(f.retryCalls), f.retryFn, f.retryProg
		f.mu.Unlock()
		if prog != nil {
			prog(progress)
		}
		if fn != nil {
			return fn(call, prev)
		}
		return recovered(prev), nil
	}
	src.Check = func(_ context.Context, ref github.IssueRef, stale time.Duration) (check.Report, error) {
		f.mu.Lock()
		f.checkCalls = append(f.checkCalls, ref)
		f.checkStale = append(f.checkStale, stale)
		call, fn := len(f.checkCalls), f.checkFn
		f.mu.Unlock()
		if fn != nil {
			return fn(call, ref)
		}
		return sampleIssue(), nil
	}
	src.Rules = func(_ context.Context, repo string) (rules.Report, error) {
		f.mu.Lock()
		f.rulesCalls = append(f.rulesCalls, repo)
		call, fn := len(f.rulesCalls), f.rulesFn
		f.mu.Unlock()
		if fn != nil {
			return fn(call, repo)
		}
		return sampleRules(repo), nil
	}
	src.Health = func(_ context.Context, repo string) (health.Report, error) {
		f.mu.Lock()
		f.healthCalls = append(f.healthCalls, repo)
		call, fn := len(f.healthCalls), f.healthFn
		f.mu.Unlock()
		if fn != nil {
			return fn(call, repo)
		}
		return sampleHealth(repo), nil
	}
	return src
}

func (f *fakes) rulesRepos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rulesCalls...)
}

func (f *fakes) healthRepos() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.healthCalls...)
}

// queries are the queries Find was called with, in order.
func (f *fakes) queries() []find.Query {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]find.Query(nil), f.findQueries...)
}

func (f *fakes) numRetries() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.retryCalls)
}

func (f *fakes) numFind() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.findCalls
}

func (f *fakes) checks() []github.IssueRef {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]github.IssueRef(nil), f.checkCalls...)
}

func (f *fakes) sources() Sources {
	return Sources{
		Mine: func(ctx context.Context) (mine.Report, error) {
			f.mu.Lock()
			f.mineCalls++
			call := f.mineCalls
			f.mineCtxs = append(f.mineCtxs, ctx)
			fn := f.mineFn
			f.mu.Unlock()
			if fn != nil {
				return fn(call)
			}
			return sampleReport(), nil
		},
		OpenURL: func(url string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.opened = append(f.opened, url)
			return f.openErr
		},
	}
}

func (f *fakes) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mineCalls
}

func (f *fakes) openedURLs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.opened...)
}

var errBoom = errors.New("boom: GitHub returned 500")

// sampleReport has one PR per side, deliberately not in grouped order, plus two
// review requests.
func sampleReport() mine.Report {
	ago := func(d time.Duration) time.Time { return fixedNow.Add(-d) }
	const day = 24 * time.Hour
	return mine.Report{
		User: "alice",
		Mine: []mine.PR{
			{
				Repo: "prometheus/prometheus", Number: 15001, URL: "https://github.com/prometheus/prometheus/pull/15001",
				Title:   "scrape: fix target relabeling when the service discovery returns duplicated labels in some very long edge cases",
				Updated: ago(9 * day),
				Status:  mine.Status{On: mine.OnMaintainers, Reason: "waiting for a first review", Since: ago(9 * day), Nudge: true},
			},
			{
				Repo: "kubernetes/kubernetes", Number: 99, URL: "https://github.com/kubernetes/kubernetes/pull/99",
				Title: "kubelet: could not inspect this one", Updated: ago(30 * day),
				Status: mine.Status{On: mine.OnUnknown, Reason: "could not inspect: HTTP 403"},
			},
			{
				Repo: "etcd-io/bbolt", Number: 1366, URL: "https://github.com/etcd-io/bbolt/pull/1366",
				Title: "db: reject a file truncated below the meta high-water mark", Updated: ago(2 * day),
				Status: mine.Status{On: mine.OnYou, Reason: "CI failing: DCO", Since: ago(2 * day)},
			},
			{
				Repo: "grpc/grpc-go", Number: 8123, URL: "https://github.com/grpc/grpc-go/pull/8123",
				Title: "xds: handle empty route config", Updated: ago(3 * day),
				Status: mine.Status{On: mine.OnReviewers, Reason: "review requested from @bob", Since: ago(3 * day)},
			},
		},
		ReviewRequested: []mine.ReviewRequest{
			{Repo: "etcd-io/etcd", Number: 19001, Title: "server: fix lease renewal race", URL: "https://github.com/etcd-io/etcd/pull/19001", Author: "carol", Updated: ago(5 * time.Hour)},
			{Repo: "etcd-io/raft", Number: 310, Title: "tracker: add a progress test", URL: "https://github.com/etcd-io/raft/pull/310", Author: "dave", Updated: ago(4 * day)},
		},
		Notes: nil,
	}
}

// resultN returns a report whose only PR title says which call produced it.
func resultN(call int) (mine.Report, error) {
	return mine.Report{
		User: "alice",
		Mine: []mine.PR{{
			Repo: "a/b", Number: call, Title: fmt.Sprintf("result-%d", call), URL: "https://github.com/a/b/pull/1",
			Status: mine.Status{On: mine.OnYou, Reason: "draft", Since: fixedNow.Add(-time.Hour)},
		}},
		ReviewRequested: []mine.ReviewRequest{},
	}, nil
}

// layoutReport has long reasons and ages of 1, 2 and 3 digits, to exercise column
// priority and alignment.
func layoutReport() mine.Report {
	const day = 24 * time.Hour
	ago := func(n int) time.Time { return fixedNow.Add(-time.Duration(n) * day) }
	pr := func(repo string, n int, title string, on mine.Side, reason string, days int, nudge bool) mine.PR {
		p := mine.PR{
			Repo: repo, Number: n, Title: title, URL: fmt.Sprintf("https://github.com/%s/pull/%d", repo, n),
			Status: mine.Status{On: on, Reason: reason, Nudge: nudge},
		}
		if days >= 0 { // a negative age means the PR could not be inspected: no Since
			p.Status.Since = ago(days)
		}
		return p
	}
	return mine.Report{
		User: "alice",
		Mine: []mine.PR{
			pr("etcd-io/bbolt", 1366, "db: reject a file truncated below the meta high-water mark", mine.OnYou, "merge conflict — rebase on the base branch", 1, false),
			pr("etcd-io/etcd", 19001, "server: fix lease renewal race", mine.OnMaintainers, "approved — waiting to merge; CI pending", 13, true),
			pr("kubernetes/kubernetes", 99, "kubelet: stop leaking a goroutine in the pod worker", mine.OnReviewers, "review requested from @bob", 146, true),
			pr("grpc/grpc-go", 8123, "xds: handle empty route config", mine.OnUnknown, "could not inspect", -1, false),
		},
		ReviewRequested: []mine.ReviewRequest{
			{Repo: "etcd-io/etcd", Number: 19002, Title: "server: fix lease renewal race", URL: "https://github.com/etcd-io/etcd/pull/19002", Author: "carol", Updated: ago(3)},
			{Repo: "etcd-io/raft", Number: 310, Title: "tracker: add a progress test", URL: "https://github.com/etcd-io/raft/pull/310", Author: "dave", Updated: ago(13)},
			{Repo: "etcd-io/bbolt", Number: 12, Title: "a very old review", URL: "https://github.com/etcd-io/bbolt/pull/12", Author: "erin", Updated: ago(146)},
		},
	}
}

func sampleFind() find.Result {
	const day = 24 * time.Hour
	cand := func(repo string, n int, title string, v check.Verdict, days, comments int) check.Report {
		return check.Report{
			Repo: repo, Number: n, Title: title, URL: fmt.Sprintf("https://github.com/%s/issues/%d", repo, n),
			State: "open", Author: "maintainer", Labels: []string{"good first issue", "help wanted"}, Comments: comments,
			Created: fixedNow.Add(-time.Duration(days+20) * day), LastActivity: fixedNow.Add(-time.Duration(days) * day),
			Verdict: v, Advice: "Reproduce it, then comment with the root cause and your proposed fix.",
		}
	}
	first := cand("etcd-io/bbolt", 1400, "db: Open accepts a file truncated below meta.Pgid, then faults on the first page access", check.Free, 1, 3)
	first.Claims = []check.Claim{
		{User: "alice", Via: "comment", Since: fixedNow.Add(-40 * 24 * time.Hour), LastActivity: fixedNow.Add(-30 * 24 * time.Hour), Stale: true},
	}
	first.LinkedPRs = []check.LinkedPR{
		{Number: 1401, Title: "db: reject truncated files", State: "closed", Author: "alice", Updated: fixedNow.Add(-20 * 24 * time.Hour)},
	}
	first.Body = "### What happened?\n\nOpening a truncated file crashes.\n\n```\nunexpected fault address\n```"
	first.RecentComments = []github.Comment{
		{User: github.User{Login: "alice"}, Body: "I'll take this one.", CreatedAt: fixedNow.Add(-40 * 24 * time.Hour)},
		{User: github.User{Login: "maintainer"}, Body: "Sure, go ahead.\n\nPlease add a test.", CreatedAt: fixedNow.Add(-39 * 24 * time.Hour)},
		{User: github.User{Login: "alice"}, Body: "Sorry, I no longer have time for this.", CreatedAt: fixedNow.Add(-30 * 24 * time.Hour)},
	}
	return find.Result{
		Candidates: []check.Report{
			first,
			cand("etcd-io/etcd", 19001, "server: lease renewal can race with revoke", check.Free, 13, 1),
			cand("kubernetes/kubernetes", 99999, "kubelet: stop leaking a goroutine in the pod worker", check.Free, 146, 120),
		},
		Scanned: 42, Kept: 3, Errors: 1,
		Rejected: map[check.Verdict]int{check.HasOpenPR: 20, check.Claimed: 15, check.Tracking: 3},
	}
}

// sampleIssue is the full check report of the first Find candidate.
func sampleIssue() check.Report { return sampleFind().Candidates[0] }

func sampleRules(repo string) rules.Report {
	return rules.Report{
		Repo: repo, Contributing: "CONTRIBUTING.md",
		Rules: []rules.Rule{
			{ID: "dco", Level: rules.Required, Summary: "Every commit must be signed off (DCO)", Do: "commit with git commit -s", Evidence: []string{"DCO check on 10 of 10 merged PRs", "CONTRIBUTING.md mentions Signed-off-by"}},
			{ID: "ci-checks", Level: rules.Required, Summary: "CI must pass before merge", Do: "run make test locally", Evidence: []string{"required check: build"}},
			{ID: "conventional", Level: rules.Likely, Summary: "Commit titles use a conventional prefix", Do: "start the title with fix:, feat: or docs:", Evidence: []string{"8 of 10 recent commits"}},
		},
		Notes: []string{"sampled 10 merged PRs"},
	}
}

func sampleHealth(repo string) health.Report {
	return health.Report{
		Repo: repo, Stars: 9900, License: "MIT", LastPush: fixedNow.Add(-2 * time.Hour),
		LastRelease: "v1.5.1", LastReleaseAt: fixedNow.Add(-9 * 24 * time.Hour), WindowDays: 90,
		MergedPRs: 56, OutsideMerged: 12, OutsideAuthors: 12, OutsideAcceptance: 0.84,
		MedianMergeDays: 1.6, MedianFirstReply: 0.8, EasyIssues: 3, Score: 87,
		Notes: []string{"outside PRs are counted from author association"},
	}
}

// mineLoadedFor is the message that delivers sampleReport for the model's newest Mine load.
func mineLoadedFor(m *model) tea.Msg {
	m.loadMine() // starts a load; its command is not run, the message is built by hand
	return mineLoaded{seq: m.seq, rep: sampleReport()}
}

// failedFind is sampleFind with two issues whose details could not be fetched.
func failedFind() find.Result {
	r := sampleFind()
	r.Errors = 2
	r.Failed = []find.FailedIssue{
		{Repo: "etcd-io/bbolt", Number: 12, URL: "https://github.com/etcd-io/bbolt/issues/12", Err: "github: GET timeline: 502 Bad Gateway"},
		{Repo: "etcd-io/etcd", Number: 7, URL: "https://github.com/etcd-io/etcd/issues/7", Err: "not found"},
	}
	return r
}

// recovered is prev with every failure fixed: the failed issues are gone and a
// new candidate "recovered-issue" is listed.
func recovered(prev find.Result) find.Result {
	res := prev
	res.Candidates = append(append([]check.Report(nil), prev.Candidates...), check.Report{
		Repo: "etcd-io/bbolt", Number: 12, Title: "recovered-issue", URL: "https://github.com/etcd-io/bbolt/issues/12",
		Verdict: check.Free, LastActivity: fixedNow.Add(-time.Hour), Created: fixedNow.Add(-48 * time.Hour),
	})
	res.Failed, res.Errors = []find.FailedIssue{}, 0
	res.Scanned += len(prev.Failed)
	return res
}

// defaultStale is the stale-claim window the fake parser gives a line without --stale-days.
const defaultStale = 21 * 24 * time.Hour

// fakeParse stands in for the CLI's parser: the first plain word is a scope,
// "--label X" and "--stale-days N" are understood, "--nope" is rejected, and
// double quotes group words.
func fakeParse(line string) (find.Query, error) {
	if strings.Contains(line, "--nope") {
		return find.Query{}, errors.New("flag provided but not defined: -nope")
	}
	words := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' })
	// Re-join words split inside double quotes.
	var args []string
	var open bool
	for _, w := range words {
		if open {
			args[len(args)-1] += " " + w
		} else {
			args = append(args, w)
		}
		if n := strings.Count(w, `"`); n%2 == 1 {
			open = !open
		}
	}
	q := find.Query{StaleAfter: defaultStale, Limit: 20}
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--label" && i+1 < len(args):
			i++
			q.Labels = append(q.Labels, strings.Trim(args[i], `"`))
		case a == "--stale-days" && i+1 < len(args):
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return find.Query{}, errors.New("--stale-days must be more than 0")
			}
			q.StaleAfter = time.Duration(n) * 24 * time.Hour
		case strings.HasPrefix(a, "--"):
		default:
			q.Scopes = append(q.Scopes, find.NormalizeScope(a))
		}
	}
	if len(q.Scopes) == 0 {
		return find.Query{}, errors.New("give at least one scope, for example org:etcd-io")
	}
	return q, nil
}

// fakeStore is a SearchStore that records every Save. Nothing in it blocks:
// tests that need a save "in flight" simply do not run its command yet.
type fakeStore struct {
	mu      sync.Mutex
	cfg     config.Config
	loadErr error
	saveErr error
	saved   []config.Config
}

func (s *fakeStore) Load() (config.Config, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg, s.loadErr
}

func (s *fakeStore) Save(c config.Config) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, c)
	return s.saveErr
}

// saves are the configs saved so far, in order.
func (s *fakeStore) saves() []config.Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]config.Config(nil), s.saved...)
}

// last is the newest saved config; it fails the test when nothing was saved.
func (s *fakeStore) last(t *testing.T) config.Config {
	t.Helper()
	saves := s.saves()
	if len(saves) == 0 {
		t.Fatal("nothing was saved")
	}
	return saves[len(saves)-1]
}

// withSearches is all() with a store wired in.
func (f *fakes) withSearches(store *fakeStore) Sources {
	src := f.all()
	src.Searches = store
	return src
}
