// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/labels"
	"github.com/Aliexe-code/dibs/internal/textfmt"
)

const findHelp = `Usage: dibs find [flags] <scope>...

Find open issues that are actually free to work on, across one or more
repositories or organisations, newest opened first. Only FREE issues are
listed: an issue that is assigned, has an open or linked PR, is referenced by
a commit, already has a merged fix, or is a tracking issue is hidden. A
comment alone ("I'd like to work on this") does not hide an issue; it shows
as a "claim comment 3d ago" note under the issue.

<scope> is owner/repo, org:owner, a bare owner (treated as org:owner), or a
github.com URL of a repository or owner.

Columns:
  VERDICT   always FREE
  ISSUE     repo#number
  OPENED    when the issue was opened, with "new" for the last 7 days
  ACTIVE    when the issue was last active (e.g. 3d ago)
  COMMENTS  total comments on the issue
  LABELS    the labels, most useful first: good first issue, help wanted, bug,
            feature, documentation, then the rest; "+2" counts the labels that
            did not fit, "-" means none
  TITLE     issue title

Issues whose details could not be fetched are listed after the summary
("failed:") with a short reason; --retry-failed retries them. With
--max-requests the scan stops at the cap and prints a partial result.

Flags:
`

// findIsTerminal reports whether stderr may carry the progress line;
// replaceable in tests.
var findIsTerminal = isTerminal

// findSleep is the retry backoff sleep; nil means a real sleep. Replaceable in tests.
var findSleep func(context.Context, time.Duration) error

// clearLine returns to column 0 and erases the line.
const clearLine = "\r\x1b[K"

// newClient builds the GitHub client; replaceable in tests.
var newClient = func() *github.Client {
	c := github.New(github.TokenFromEnv())
	// Assign only a non-nil store: a nil *Store in the interface would not be nil.
	if store, err := cacheOpen(); err == nil && store != nil {
		c.Cache = store
	}
	return c
}

// labelFlags collects repeated --label flags.
type labelFlags []string

func (l *labelFlags) String() string { return strings.Join(*l, ",") }

func (l *labelFlags) Set(v string) error {
	*l = append(*l, v)
	return nil
}

// defaultStaleDays is the default of --stale-days: days of silence after which an assignment counts as stale.
const defaultStaleDays = 21

// addScanFlags registers the scan flags shared by find and watch
// (--retry-failed, --max-requests); maxRequestsHelp is the command's own help
// for --max-requests. The returned func gives the find.Options they set, and
// false when a value is negative.
func addScanFlags(fs *flag.FlagSet, maxRequestsHelp string) func() (find.Options, bool) {
	retryFailed := fs.Int("retry-failed", 1, "retries for an issue whose details failed to load, with backoff")
	maxRequests := fs.Int64("max-requests", 0, maxRequestsHelp)
	return func() (find.Options, bool) {
		return find.Options{Retries: *retryFailed, MaxRequests: *maxRequests}, *retryFailed >= 0 && *maxRequests >= 0
	}
}

// addQueryFlags registers the flags shared by find and watch (--label,
// --text, --days, --stale-days, and --free-only, kept as a no-op since FREE
// is the only verdict listed) and returns a builder that turns the parsed
// values and the positional scopes, normalised (find.NormalizeScope), into
// a find.Query.
// Callers set any extra fields (e.g. find's Limit) themselves.
func addQueryFlags(fs *flag.FlagSet) func(scopes []string) find.Query {
	var labels labelFlags
	fs.Var(&labels, "label", "label to require (repeatable, OR-ed)")
	text := fs.String("text", "", "extra search terms, appended verbatim")
	days := fs.Int("days", 0, "only issues updated in the last N days (0 = no limit)")
	staleDays := fs.Int("stale-days", defaultStaleDays, "days of silence after which an assignment counts as stale (dibs check)")
	fs.Bool("free-only", false, "no-op, kept for old scripts: only FREE issues are listed")
	return func(scopes []string) find.Query {
		norm := make([]string, len(scopes))
		for i, s := range scopes {
			norm[i] = find.NormalizeScope(s)
		}
		q := find.Query{
			Scopes:     norm,
			Labels:     []string(labels),
			Text:       *text,
			Days:       *days,
			StaleAfter: time.Duration(*staleDays) * 24 * time.Hour,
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
	scan := addScanFlags(fs, "start no new API requests after N and show a partial result; work in flight may finish (0 = no cap)")
	fs.Usage = func() { fmt.Fprint(stderr, findHelp); fs.PrintDefaults() }

	scopes, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	q := buildQuery(scopes)
	q.Limit = *limit
	opts, scanOK := scan()
	if len(scopes) == 0 || q.StaleAfter <= 0 || !scanOK {
		fs.Usage()
		return errUsage
	}

	client := newClient()
	now := time.Now()
	opts.Sleep = findSleep
	showProgress := findIsTerminal(stderr)
	if showProgress {
		opts.Progress = func(p find.Progress) { fmt.Fprint(stderr, clearLine+progressLine(p)) }
	}
	res, err := find.Run(ctx, client, q, now, opts)
	if showProgress {
		fmt.Fprint(stderr, clearLine)
	}
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(stdout, res)
	}
	printFind(stdout, res, now)
	return nil
}

func printFind(w io.Writer, res find.Result, now time.Time) {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "VERDICT\tISSUE\tOPENED\tACTIVE\tCOMMENTS\tLABELS\tTITLE")
	for _, cand := range res.Candidates {
		// tabwriter counts runes, so the labels are measured the same way.
		shown, rest := labels.Fit(labels.Order(cand.Labels), labels.MaxWidth, utf8.RuneCountInString)
		fmt.Fprintf(tw, "%s\t%s#%d\t%s\t%s\t%d\t%s\t%s\n",
			cand.Verdict, cand.Repo, cand.Number, openedText(now, cand),
			textfmt.Ago(now, cand.LastActivity), cand.Comments, labels.Text(shown, rest), flatTitle(cand.Title, 70))
	}
	tw.Flush()
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	fmt.Fprintln(w, lines[0])
	for i, cand := range res.Candidates {
		fmt.Fprintln(w, lines[i+1])
		if hint := cand.ClaimHint(now); hint != "" {
			fmt.Fprintf(w, "  %s  (%s)\n", cand.URL, hint)
		} else {
			fmt.Fprintf(w, "  %s\n", cand.URL)
		}
	}
	fmt.Fprintln(w, res.Summary())
	printFailed(w, res.Failed)
}

// openedText is the OPENED column: how long ago the issue was opened, with
// "new" after it when that was less than find.NewFor ago.
func openedText(now time.Time, r check.Report) string {
	if r.Created.IsZero() {
		return "-"
	}
	s := textfmt.Ago(now, r.Created)
	if find.IsNew(r, now) {
		s += " new"
	}
	return s
}

// printFailed lists the issues whose details could not be fetched, one per
// line with a short reason. It prints nothing when there are none.
func printFailed(w io.Writer, failed []find.FailedIssue) {
	if len(failed) == 0 {
		return
	}
	fmt.Fprintln(w, "failed:")
	for _, f := range failed {
		fmt.Fprintf(w, "  %s#%d  %s\n", f.Repo, f.Number, truncate(f.Err, 80))
	}
}

// progressLine renders a scan snapshot as the single updating stderr line.
func progressLine(p find.Progress) string {
	var parts []string
	if p.Scopes > 0 {
		parts = append(parts, fmt.Sprintf("searched %d/%d scopes", p.ScopesDone, p.Scopes))
	}
	parts = append(parts,
		fmt.Sprintf("checked %d/%d issues", p.Checked, p.Total),
		fmt.Sprintf("%d requests", p.Requests))
	return strings.Join(parts, " · ")
}

// flatTitle flattens a title to one line and truncates it to n runes.
func flatTitle(s string, n int) string {
	return truncate(textfmt.OneLine(s), n)
}
