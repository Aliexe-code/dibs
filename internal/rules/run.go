// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/par"
)

const (
	// DefaultPRs is how many merged PRs Run samples when Options.PRs <= 0.
	DefaultPRs = 10

	concurrency = 4  // max concurrent API calls
	maxCommits  = 30 // newest non-merge commits kept
	pullsPage   = 100
)

// Options controls Run.
type Options struct {
	PRs int // merged PRs to sample; <=0 means DefaultPRs
}

// Report is the result of Run.
type Report struct {
	Repo         string   `json:"repo"`
	Contributing string   `json:"contributing,omitempty"` // path of the CONTRIBUTING file found, if any
	Rules        []Rule   `json:"rules"`                  // never null
	Notes        []string `json:"notes,omitempty"`
}

// probePaths is every file Run looks for, in a fixed order.
func probePaths() []string {
	paths := append([]string{}, contributingPaths...)
	paths = append(paths, templatePaths...)
	paths = append(paths, dcoFile, prowFile, ownersFile)
	paths = append(paths, commitlintPaths...)
	return append(paths, changesetFile)
}

// Run gathers evidence about repo ("owner/repo" or a github.com URL) and
// detects its contribution rules. It only fetches; Detect decides.
func Run(ctx context.Context, c *github.Client, repo string, opts Options) (Report, error) {
	repo, err := github.ParseRepo(repo)
	if err != nil {
		return Report{}, err
	}
	if _, err := c.Repo(ctx, repo); err != nil {
		if errors.Is(err, github.ErrNotFound) {
			return Report{}, fmt.Errorf("%s: repository not found", repo)
		}
		return Report{}, fmt.Errorf("%s: %w", repo, err)
	}
	n := opts.PRs
	if n <= 0 {
		n = DefaultPRs
	}

	rep := Report{Repo: repo}
	var ev Evidence
	var failed int
	ev.Files, failed = probeFiles(ctx, c, repo)
	if failed > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d file lookups failed", failed))
	}
	rep.Contributing = firstExisting(ev.Files, contributingPaths)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}

	commits, err := c.Commits(ctx, repo, "", time.Time{})
	if err != nil {
		rep.Notes = append(rep.Notes, fmt.Sprintf("recent commits unavailable: %v", err))
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	ev.Commits = commitMessages(commits)

	pulls, err := c.RecentPulls(ctx, repo, "closed", pullsPage)
	if err != nil {
		rep.Notes = append(rep.Notes, fmt.Sprintf("recent merged PRs unavailable: %v", err))
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	merged := make([]github.PullRequest, 0, n)
	for _, pr := range pulls {
		if pr.MergedAt != nil && len(merged) < n {
			merged = append(merged, pr)
		}
	}
	ev.PRs = len(merged)
	ev.Checks, ev.Labels, failed = samplePRs(ctx, c, repo, merged)
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if failed > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d PR check lookups failed", failed))
	}

	rep.Rules = Detect(ev)
	return rep, nil
}

// probeFiles fetches every probe path; a 404 means absent, any other error
// is counted and skipped.
func probeFiles(ctx context.Context, c *github.Client, repo string) (files map[string][]byte, failed int) {
	paths := probePaths()
	type result struct {
		content []byte
		found   bool
		failed  bool
	}
	results := make([]result, len(paths))
	par.ForEach(len(paths), concurrency, func(i int) {
		b, err := c.Contents(ctx, repo, paths[i])
		switch {
		case err == nil:
			if b == nil {
				b = []byte{}
			}
			results[i] = result{content: b, found: true}
		case errors.Is(err, github.ErrNotFound):
		default:
			results[i].failed = true
		}
	})
	files = map[string][]byte{}
	for i, r := range results {
		if r.found {
			files[paths[i]] = r.content
		}
		if r.failed {
			failed++
		}
	}
	return files, failed
}

// commitMessages returns the messages of the newest maxCommits non-merge commits.
func commitMessages(commits []github.Commit) []string {
	out := make([]string, 0, maxCommits)
	for _, cm := range commits {
		msg := cm.Commit.Message
		if len(cm.Parents) > 1 || strings.HasPrefix(msg, "Merge pull request") || strings.HasPrefix(msg, "Merge branch") {
			continue
		}
		if out = append(out, msg); len(out) == maxCommits {
			break
		}
	}
	return out
}

// samplePRs counts, once per PR, each check name, status context and label.
// failed is the number of PRs whose check-run or status lookup failed.
func samplePRs(ctx context.Context, c *github.Client, repo string, prs []github.PullRequest) (checks, labels map[string]int, failed int) {
	type result struct {
		names  []string
		failed bool
	}
	results := make([]result, len(prs))
	par.ForEach(len(prs), concurrency, func(i int) {
		sha := prs[i].Head.SHA
		runs, err := c.CheckRunNames(ctx, repo, sha)
		if err != nil {
			results[i].failed = true
		}
		ctxs, err := c.StatusContexts(ctx, repo, sha)
		if err != nil {
			results[i].failed = true
		}
		results[i].names = append(runs, ctxs...)
	})

	checks, labels = map[string]int{}, map[string]int{}
	for i, r := range results {
		if r.failed {
			failed++
		}
		count(checks, r.names)
		var ls []string
		for _, l := range prs[i].Labels {
			ls = append(ls, l.Name)
		}
		count(labels, ls)
	}
	return checks, labels, failed
}

// count adds one to m for each distinct name.
func count(m map[string]int, names []string) {
	seen := map[string]bool{}
	for _, n := range names {
		if !seen[n] {
			seen[n] = true
			m[n]++
		}
	}
}
