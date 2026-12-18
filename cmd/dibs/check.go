// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/textfmt"
)

const checkHelp = `Usage: dibs check [flags] <issue>

Is this issue free to work on? Looks at assignees, linked pull requests and
commits that reference the issue, then gives a verdict:

  FREE          nobody is doing the work: reproduce, then comment with your analysis
  CLAIMED       assigned to someone: leave it or offer help (ask politely if
                the assignee has been silent for --stale-days)
  HAS-OPEN-PR   a PR is open or linked: review or test it instead of competing
  HAS-COMMIT    a commit references the issue: someone has started a fix
  MAYBE-FIXED   a linked PR was merged: check if anything is left
  TRACKING      umbrella issue: claim one specific sub-task
  CLOSED        pick another issue

A comment alone, even "I'll take this", does not make an issue taken: it is
listed under Claims but the issue stays FREE.

<issue> can be a URL, owner/repo#123, or "owner/repo 123".

Flags:
`

func runCheck(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	staleDays := fs.Int("stale-days", 21, "days of silence after which an assignment counts as stale")
	fs.Usage = func() { fmt.Fprint(stderr, checkHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 || *staleDays <= 0 {
		fs.Usage()
		return errUsage
	}
	ref, err := github.ParseIssueRef(pos)
	if err != nil {
		return err
	}

	client := newClient()
	now := time.Now()
	rep, err := check.Run(ctx, client, ref, now, time.Duration(*staleDays)*24*time.Hour)
	if errors.Is(err, github.ErrNotFound) {
		return fmt.Errorf("%s: issue not found", ref)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(stdout, rep)
	}
	printCheck(stdout, rep, now, colorEnabled(stdout))
	return nil
}

func printCheck(w io.Writer, r check.Report, now time.Time, color bool) {
	fmt.Fprintf(w, "%s#%d  %s\n%s\n", r.Repo, r.Number, r.Title, r.URL)
	fmt.Fprintf(w, "state: %s · opened %s by %s · last activity %s\n",
		r.State, r.Created.Format("2006-01-02"), r.Author, textfmt.Ago(now, r.LastActivity))
	if len(r.Labels) > 0 {
		fmt.Fprintf(w, "labels: %s\n", strings.Join(r.Labels, ", "))
	}

	fmt.Fprintf(w, "\nLinked PRs (%d)\n", len(r.LinkedPRs))
	if len(r.LinkedPRs) == 0 {
		fmt.Fprintln(w, "  none")
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, pr := range r.LinkedPRs {
		fmt.Fprintf(tw, "  #%d\t%s\t%s\t%s\t%s\n", pr.Number, pr.State, pr.Author, textfmt.Ago(now, pr.Updated), truncate(pr.Title, 60))
	}
	tw.Flush()

	if len(r.Commits) > 0 {
		fmt.Fprintf(w, "\nCommits (%d)\n", len(r.Commits))
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, c := range r.Commits {
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", shortSHA(c.SHA), c.Actor, textfmt.Ago(now, c.At), c.URL)
		}
		tw.Flush()
	}

	fmt.Fprintf(w, "\nClaims (%d)\n", len(r.Claims))
	if len(r.Claims) == 0 {
		fmt.Fprintln(w, "  none")
	}
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range r.Claims {
		stale := ""
		switch {
		case c.Via == "comment":
			stale = "comment only"
		case c.Stale:
			stale = "STALE"
		}
		fmt.Fprintf(tw, "  %s\tvia %s\tsince %s\tlast active %s\t%s\n",
			c.User, c.Via, c.Since.Format("2006-01-02"), textfmt.Ago(now, c.LastActivity), stale)
	}
	tw.Flush()

	if len(r.RecentComments) > 0 {
		fmt.Fprintln(w, "\nRecent comments")
		for _, c := range r.RecentComments {
			fmt.Fprintf(w, "  %s %s: %s\n", c.CreatedAt.Format("2006-01-02"), c.User.Login,
				truncate(strings.Join(strings.Fields(c.Body), " "), 110))
		}
	}

	fmt.Fprintf(w, "\nVERDICT  %s\n  %s\n", paint(string(r.Verdict), verdictColor(r.Verdict), color), r.Advice)
}

func verdictColor(v check.Verdict) string {
	switch v {
	case check.Free:
		return "32" // green
	case check.MaybeFixed, check.Tracking:
		return "33" // yellow
	}
	return "31" // red
}

// shortSHA is the first 7 characters of a commit SHA.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func paint(s, code string, on bool) string {
	if !on {
		return s
	}
	return "\x1b[1;" + code + "m" + s + "\x1b[0m"
}

// colorEnabled honours NO_COLOR (https://no-color.org) and only colours terminals.
func colorEnabled(w io.Writer) bool {
	return os.Getenv("NO_COLOR") == "" && isTerminal(w)
}

// isTerminal reports whether w is a terminal (a character device).
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
