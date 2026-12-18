// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/textfmt"
)

const healthHelp = `Usage: dibs health [flags] <owner/repo>...

Measures how welcoming each project is to OUTSIDE contributors, from recent PRs.

Columns:
  SCORE      0-100 summary (higher = friendlier to outsiders)
  AUTHORS    distinct outside people who got PRs merged in the window
  ACCEPT     share of outside PRs merged (vs. closed without merge)
  1ST REPLY  median days until an outside PR got its first human response
  MERGE      median days from opening an outside PR to merge
  EASY       open, unassigned good-first-issue / help-wanted issues

Rough guide: AUTHORS < 5 means effectively closed to outsiders;
1ST REPLY under 3 days is great, over 14 days is painful.
Caveat: staff who hide their org membership count as "outside".

Flags:
`

func runHealth(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("health", flag.ContinueOnError)
	fs.SetOutput(stderr)
	days := fs.Int("days", 90, "look-back window in days")
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	fs.Usage = func() { fmt.Fprint(stderr, healthHelp); fs.PrintDefaults() }

	repos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(repos) == 0 || *days <= 0 {
		fs.Usage()
		return errUsage
	}
	for i, r := range repos {
		if repos[i], err = github.ParseRepo(r); err != nil {
			return err
		}
	}

	client := github.New(github.TokenFromEnv())
	now := time.Now()
	reports := make([]health.Report, len(repos))
	errs := make([]error, len(repos))
	sem := make(chan struct{}, 3) // the search API allows ~30 requests/minute
	var wg sync.WaitGroup
	for i, repo := range repos {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			reports[i], errs[i] = health.Run(ctx, client, repo, *days, now)
		})
	}
	wg.Wait()

	var ok []health.Report
	failed := 0
	for i := range repos {
		if errs[i] != nil {
			fmt.Fprintln(stderr, "dibs:", errs[i])
			failed++
			continue
		}
		ok = append(ok, reports[i])
	}

	if *asJSON {
		if err := encodeJSON(stdout, ok); err != nil {
			return err
		}
	} else {
		printHealth(stdout, ok, now)
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d repositories failed", failed, len(repos))
	}
	return nil
}

func printHealth(w io.Writer, reports []health.Report, now time.Time) {
	if len(reports) == 0 {
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "REPO\tSCORE\tAUTHORS\tACCEPT\t1ST REPLY\tMERGE\tEASY\tSTARS\tLAST PUSH\tRELEASE")
	for _, r := range reports {
		release := "-"
		if r.LastRelease != "" {
			release = fmt.Sprintf("%s (%s)", r.LastRelease, textfmt.Ago(now, r.LastReleaseAt))
		}
		fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
			r.Repo, r.Score, r.OutsideAuthors, textfmt.Pct(r.OutsideAcceptance), textfmt.Days(r.MedianFirstReply),
			textfmt.Days(r.MedianMergeDays), r.EasyIssues, textfmt.Compact(r.Stars), textfmt.Ago(now, r.LastPush), release)
	}
	tw.Flush()
	for _, r := range reports {
		for _, n := range r.Notes {
			fmt.Fprintf(w, "note: %s: %s\n", r.Repo, n)
		}
	}
}
