// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
)

const findHelp = `Usage: dibs find [flags] <scope>...

Find open, unassigned issues that are actually free to work on, across one
or more repositories or organisations. Issues with an open PR, a fresh
claim, a merged fix, or that are tracking issues are hidden.

<scope> is owner/repo, org:owner, or a bare owner (treated as org:owner).

Columns:
  VERDICT   FREE, or STALE-CLAIM when the claimer has gone silent
  ISSUE     repo#number
  ACTIVE    when the issue was last active (e.g. 3d ago)
  COMMENTS  total comments on the issue
  TITLE     issue title

Flags:
`

// findNewClient builds the GitHub client; replaceable in tests.
var findNewClient = func() *github.Client {
	return github.New(github.TokenFromEnv())
}

// labelFlags collects repeated --label flags.
type labelFlags []string

func (l *labelFlags) String() string { return strings.Join(*l, ",") }

func (l *labelFlags) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// addQueryFlags registers the flags shared by find and watch (--label,
// --text, --days, --stale-days, --free-only) and returns a builder that
// turns the parsed values and the positional scopes into a find.Query.
// Callers set any extra fields (e.g. find's Limit) themselves.
func addQueryFlags(fs *flag.FlagSet) func(scopes []string) find.Query {
	var labels labelFlags
	fs.Var(&labels, "label", "label to require (repeatable, OR-ed)")
	text := fs.String("text", "", "extra search terms, appended verbatim")
	days := fs.Int("days", 0, "only issues updated in the last N days (0 = no limit)")
	staleDays := fs.Int("stale-days", 21, "days of silence after which a claim counts as stale")
	freeOnly := fs.Bool("free-only", false, "only show FREE issues (hide STALE-CLAIM)")
	return func(scopes []string) find.Query {
		q := find.Query{
			Scopes:     scopes,
			Labels:     []string(labels),
			Text:       *text,
			Days:       *days,
			StaleAfter: time.Duration(*staleDays) * 24 * time.Hour,
		}
		if *freeOnly {
			q.Want = []check.Verdict{check.Free}
		}
		return q
	}
}

func runFind(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("find", flag.ContinueOnError)
	fs.SetOutput(stderr)
	buildQuery := addQueryFlags(fs)
	limit := fs.Int("limit", 20, "max candidates returned")
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	fs.Usage = func() { fmt.Fprint(stderr, findHelp); fs.PrintDefaults() }

	scopes, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	q := buildQuery(scopes)
	q.Limit = *limit
	if len(scopes) == 0 || q.StaleAfter <= 0 {
		fs.Usage()
		return errUsage
	}

	client := findNewClient()
	now := time.Now()
	res, err := find.Run(ctx, client, q, now)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	printFind(stdout, res, now)
	return nil
}

func printFind(w io.Writer, res find.Result, now time.Time) {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "VERDICT\tISSUE\tACTIVE\tCOMMENTS\tTITLE")
	for _, cand := range res.Candidates {
		fmt.Fprintf(tw, "%s\t%s#%d\t%s\t%d\t%s\n",
			cand.Verdict, cand.Repo, cand.Number, ago(now, cand.LastActivity),
			cand.Comments, flatTitle(cand.Title, 70))
	}
	tw.Flush()
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	fmt.Fprintln(w, lines[0])
	for i, cand := range res.Candidates {
		fmt.Fprintln(w, lines[i+1])
		fmt.Fprintf(w, "  %s\n", cand.URL)
	}
	fmt.Fprintln(w, scanFooter(res.Scanned, res.Kept, len(res.Candidates), res.Rejected, res.Errors))
}

// flatTitle flattens a title to one line and truncates it to n runes.
func flatTitle(s string, n int) string {
	return truncate(strings.Join(strings.Fields(s), " "), n)
}

// scanFooter summarises a search: how many issues were scanned, kept (and
// shown, when fewer), and dropped by verdict.
func scanFooter(scanned, kept, shown int, rejected map[check.Verdict]int, errs int) string {
	keptStr := fmt.Sprint(kept)
	if kept > shown {
		keptStr = fmt.Sprintf("%d (showing %d)", kept, shown)
	}
	return fmt.Sprintf("scanned %d issues · kept %s · dropped: %s · errors %d",
		scanned, keptStr, droppedSummary(rejected), errs)
}

func droppedSummary(rejected map[check.Verdict]int) string {
	if len(rejected) == 0 {
		return "none"
	}
	type entry struct {
		verdict check.Verdict
		count   int
	}
	entries := make([]entry, 0, len(rejected))
	for v, n := range rejected {
		entries = append(entries, entry{v, n})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].count != entries[j].count {
			return entries[i].count > entries[j].count
		}
		return entries[i].verdict < entries[j].verdict
	})
	parts := make([]string, len(entries))
	for i, e := range entries {
		parts[i] = fmt.Sprintf("%s %d", e.verdict, e.count)
	}
	return strings.Join(parts, ", ")
}
