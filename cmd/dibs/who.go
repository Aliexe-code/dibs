// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/who"
)

const whoHelp = `Usage: dibs who [flags] <owner/repo> <path>

Answers "who should I ask, or ping for review, about this file or
directory?" It combines the declared owners of the path (CODEOWNERS and
OWNERS files) with the people actually active on it: recent committers
and reviewers of merged PRs.

<path> is a file or directory in the repo. A single GitHub blob/tree URL
works too, e.g. https://github.com/o/r/blob/main/server/kvstore.go.

Columns:
  LOGIN       who to ask
  SCORE       3*reviews + commits, plus 5 for an owner/approver and
              2 for an OWNERS reviewer
  REVIEWS     merged PRs reviewed in the window (sampled, see --prs)
  COMMITS     commits to the path in the window
  LAST ACTIVE when they last committed or reviewed
  ROLES       owner, approver and/or reviewer, if declared in a file

Suggested reviewers are up to three recently active people (within
90 days), highest scored first.

Flags:
`

func runWho(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("who", flag.ContinueOnError)
	fs.SetOutput(stderr)
	days := fs.Int("days", who.DefaultDays, "look-back window in days for commits and reviews")
	prs := fs.Int("prs", who.DefaultPRSample, "how many of the most recent commits to trace to merged PRs for reviews")
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	fs.Usage = func() { fmt.Fprint(stderr, whoHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 && len(pos) != 2 {
		fs.Usage()
		return errUsage
	}
	repo, path, err := github.ParseFileRef(pos)
	if err != nil {
		fs.Usage()
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	client := findNewClient()
	now := time.Now()
	rep, err := who.Run(ctx, client, repo, path, now, who.Options{Days: *days, PRSample: *prs})
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	effectiveDays := *days
	if effectiveDays <= 0 {
		effectiveDays = who.DefaultDays
	}
	printWho(stdout, rep, now, effectiveDays)
	return nil
}

func printWho(w io.Writer, rep who.Report, now time.Time, days int) {
	fmt.Fprintf(w, "%s  %s\n\n", rep.Repo, rep.Path)

	fmt.Fprintln(w, "Owners")
	if len(rep.Owners) == 0 {
		fmt.Fprintln(w, "  (none found)")
	} else {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, o := range rep.Owners {
			fmt.Fprintf(tw, "  %s\t%s\n", o.Name, ownerDescription(o))
		}
		tw.Flush()
	}

	fmt.Fprintf(w, "\nPeople active on this path (last %dd)\n", days)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "  LOGIN\tSCORE\tREVIEWS\tCOMMITS\tLAST ACTIVE\tROLES")
	for _, p := range rep.People {
		fmt.Fprintf(tw, "  %s\t%d\t%d\t%d\t%s\t%s\n",
			p.Login, p.Score, p.Reviews, p.Commits, ago(now, p.LastActive), strings.Join(p.Roles, ", "))
	}
	tw.Flush()

	if len(rep.Suggested) == 0 {
		fmt.Fprintln(w, "\nSuggested reviewers: none active in the last 90 days")
	} else {
		mentions := make([]string, len(rep.Suggested))
		for i, login := range rep.Suggested {
			mentions[i] = "@" + login
		}
		fmt.Fprintf(w, "\nSuggested reviewers: %s\n", strings.Join(mentions, ", "))
	}
	for _, n := range rep.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}

func ownerDescription(o who.Owner) string {
	if o.Source == who.SourceCodeOwners {
		if o.Rule != "" {
			return fmt.Sprintf("CODEOWNERS (%s: %s)", o.File, o.Rule)
		}
		return fmt.Sprintf("CODEOWNERS (%s)", o.File)
	}
	return fmt.Sprintf("%s (%s)", o.Source, o.File)
}
