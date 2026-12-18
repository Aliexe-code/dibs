// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/mine"
)

// fakes records every call the UI makes through Sources.
type fakes struct {
	mu        sync.Mutex
	mineCalls int
	mineCtxs  []context.Context
	mineFn    func(call int) (mine.Report, error) // nil: sampleReport
	opened    []string
	openErr   error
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
