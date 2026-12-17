// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Aliexe-code/dibs/internal/mine"
)

const mineHelp = `Usage: dibs mine [flags]

Answers "where are my open PRs stuck, and who are they waiting on?" For each
open PR it says whether the ball is in your court (CI failing, merge conflict,
changes requested, a question to reply to, or a draft) or waiting on reviewers
or maintainers, for how long, and whether a polite ping is due (7+ days).
It also lists PRs where someone requested your review.

Flags:
`

const mineTitleWidth = 50

func runMine(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("mine", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "", "GitHub login (default: the authenticated user)")
	limit := fs.Int("limit", 50, "max of your open PRs to inspect (at most 100)")
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	fs.Usage = func() { fmt.Fprint(stderr, mineHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}

	now := time.Now()
	rep, err := mine.Run(ctx, findNewClient(), mine.Options{User: *user, Limit: *limit}, now)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printMine(stdout, rep, now)
	return nil
}

func printMine(w io.Writer, rep mine.Report, now time.Time) {
	if len(rep.Mine) == 0 && len(rep.ReviewRequested) == 0 {
		fmt.Fprintf(w, "No open PRs by %s.\n", rep.User)
		printNotes(w, rep.Notes)
		return
	}

	var onYou, waiting, unknown []mine.PR
	for _, p := range rep.Mine {
		switch p.Status.On {
		case mine.OnYou:
			onYou = append(onYou, p)
		case mine.OnUnknown:
			unknown = append(unknown, p)
		default:
			waiting = append(waiting, p)
		}
	}

	header := fmt.Sprintf("%s · %d open PR%s · %d on you", rep.User, len(rep.Mine), plural(len(rep.Mine)), len(onYou))
	if n := len(rep.ReviewRequested); n > 0 {
		header += fmt.Sprintf(" · %d review%s requested from you", n, plural(n))
	}
	fmt.Fprintln(w, header)

	// One tabwriter for every row, so columns line up across sections.
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	row := func(p mine.PR, last string) {
		fmt.Fprintf(tw, "  %s#%d\t%s\t%s\t%s\n", p.Repo, p.Number, mineTitle(p.Title), p.Status.Reason, last)
	}
	for _, p := range onYou {
		row(p, age(now, p.Status.Since))
	}
	for _, p := range waiting {
		last := age(now, p.Status.Since)
		if p.Status.Nudge {
			last += "  ← ping?"
		}
		row(p, last)
	}
	for _, r := range rep.ReviewRequested {
		fmt.Fprintf(tw, "  %s#%d\t%s\tby @%s\tupdated %s\n", r.Repo, r.Number, mineTitle(r.Title), r.Author, ago(now, r.Updated))
	}
	for _, p := range unknown {
		row(p, "")
	}
	tw.Flush()
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")

	section := func(title string, n int) {
		fmt.Fprintf(w, "\n%s\n", title)
		for _, l := range lines[:n] {
			fmt.Fprintln(w, strings.TrimRight(l, " "))
		}
		lines = lines[n:]
	}
	if len(onYou) > 0 {
		section("ON YOU", len(onYou))
	}
	if len(waiting) > 0 {
		section("WAITING ON OTHERS", len(waiting))
	}
	if len(rep.ReviewRequested) > 0 {
		section("REVIEW REQUESTED FROM YOU", len(rep.ReviewRequested))
	}
	if len(unknown) > 0 {
		section("COULD NOT INSPECT", len(unknown))
	}
	printNotes(w, rep.Notes)
}

func printNotes(w io.Writer, notes []string) {
	if len(notes) > 0 {
		fmt.Fprintln(w)
	}
	for _, n := range notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}

// mineTitle flattens a title to one line and truncates it to 50 runes.
func mineTitle(s string) string {
	return truncate(strings.Join(strings.Fields(s), " "), mineTitleWidth)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// age formats how long ago t was, compactly: 45m, 3h, 12d.
func age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", max(int(d.Minutes()), 0))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
