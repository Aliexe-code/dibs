// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/flaky"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/textfmt"
)

const flakyHelp = `Usage:
  dibs flaky [flags] <owner/repo | repo URL>
  dibs flaky run [flags] <packages...> [-- extra go test flags]

A flaky test is a real bug that nobody has claimed, which makes it a good
first contribution.

"dibs flaky <repo>" lists open flaky-test issues that are free to take,
with the Go test names pulled out of their titles. It searches by the
usual flaky labels and by title, and lists only FREE issues: it hides
issues that are assigned, have an open PR or a referencing commit, or are
already fixed. A claim comment alone does not hide an issue.

"dibs flaky run" runs tests many times (race detector on, shuffled order)
and reports which tests fail only sometimes. Run "dibs flaky run -h".

Flags:
`

const flakyRunHelp = `Usage: dibs flaky run [flags] <packages...> [-- extra go test flags]

Run "go test" many times with shuffled test order and report the tests that
fail only sometimes (FLAKY) or every time (BROKEN), with the output of each
test's first failure, data-race counts, and packages that failed to build,
panicked or timed out. Run it from the repo root, e.g.

  dibs flaky run --count 50 --run 'TestWatch' ./server/...
  dibs flaky run ./pkg -- -v -cpu=1,4

Packages go before "--"; everything after it is passed to go test as is.
The exit code is 0 whether or not flakes were found.

Flags:
`

// flakyExec runs the go tool; replaceable in tests.
var flakyExec flaky.Exec = flaky.ExecGo

const (
	flakyTestsWidth = 30 // TESTS column, in runes
	flakyHintTests  = 5  // test names in the "reproduce locally" hint
	flakyShowLines  = 15 // output lines shown per failing test or package
)

func runFlaky(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "run" {
		return runFlakyRun(ctx, args[1:], stdout, stderr)
	}
	return runFlakyIssues(ctx, args, stdout, stderr)
}

func runFlakyIssues(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("flaky", flag.ContinueOnError)
	fs.SetOutput(stderr)
	limit := fs.Int("limit", flaky.DefaultIssuesLimit, "max issues returned")
	fs.Bool("free-only", false, "no-op, kept for old scripts: only FREE issues are listed")
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	fs.Usage = func() { fmt.Fprint(stderr, flakyHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		fs.Usage()
		return errUsage
	}
	repo, err := github.ParseRepo(pos[0])
	if err != nil {
		fs.Usage()
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	now := time.Now()
	res, err := flaky.Issues(ctx, newClient(), repo, flaky.IssuesOptions{Limit: *limit}, now)
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(stdout, res)
	}
	printFlakyIssues(stdout, repo, res, now)
	return nil
}

func encodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printFlakyIssues(w io.Writer, repo string, res flaky.IssuesResult, now time.Time) {
	footer := find.ScanSummary(res.Scanned, len(res.Issues), len(res.Issues), res.Rejected, res.Errors)
	if len(res.Issues) == 0 {
		fmt.Fprintf(w, "No open flaky-test issues free to take in %s.\n\n%s\n", repo, footer)
		return
	}
	fmt.Fprintf(w, "%s · %d open flaky-test issue%s free to take\n\n", repo, len(res.Issues), plural(len(res.Issues)))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ISSUE\tVERDICT\tAGE\tTESTS\tTITLE")
	for _, iss := range res.Issues {
		fmt.Fprintf(tw, "#%d\t%s\t%s\t%s\t%s\n", iss.Number, iss.Verdict, textfmt.Ago(now, iss.LastActivity),
			testsColumn(iss.Tests), flatTitle(iss.Title, 70))
	}
	tw.Flush()
	fmt.Fprintf(w, "\n%s\n", footer)
	if names := hintTests(res.Issues); len(names) > 0 {
		fmt.Fprintf(w, "\nreproduce locally: dibs flaky run -run %s ./...\n", shellQuote(strings.Join(names, "|")))
	}
}

// testsColumn shows the first test name plus how many more the title names.
func testsColumn(tests []string) string {
	switch len(tests) {
	case 0:
		return "-"
	case 1:
		return truncate(tests[0], flakyTestsWidth)
	}
	return truncate(fmt.Sprintf("%s +%d", tests[0], len(tests)-1), flakyTestsWidth)
}

// hintTests returns up to flakyHintTests distinct top-level test names, in order.
func hintTests(issues []flaky.Issue) []string {
	var names []string
	for _, iss := range issues {
		for _, t := range iss.Tests {
			top, _, _ := strings.Cut(t, "/")
			if !slices.Contains(names, top) {
				names = append(names, top)
			}
			if len(names) == flakyHintTests {
				return names
			}
		}
	}
	return names
}

func runFlakyRun(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	var extra []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, extra = args[:i], args[i+1:]
	}
	fs := flag.NewFlagSet("flaky run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	count := fs.Int("count", flaky.DefaultCount, "how many times to run each test")
	runRe := fs.String("run", "", "only run tests matching this regexp (go test -run)")
	race := fs.Bool("race", true, "run with the race detector")
	timeout := fs.Duration("timeout", flaky.DefaultTimeout, "go test timeout for the whole run")
	asJSON := fs.Bool("json", false, "print JSON instead of a report")
	fs.Usage = func() { fmt.Fprint(stderr, flakyRunHelp); fs.PrintDefaults() }

	pkgs, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pkgs) == 0 {
		fs.Usage()
		return errUsage
	}

	opts := flaky.Options{
		Packages: pkgs,
		Count:    *count,
		Run:      *runRe,
		Race:     *race,
		Timeout:  *timeout,
		Extra:    extra,
		OnFail:   func(pkg, test string) { fmt.Fprintf(stderr, "FAIL %s %s\n", pkg, test) },
	}
	quoted := flaky.Args(opts)
	for i, a := range quoted {
		quoted[i] = shellQuote(a)
	}
	fmt.Fprintf(stderr, "running: go %s\n", strings.Join(quoted, " "))

	res, err := flaky.Run(ctx, opts, func(ctx context.Context, args []string, out, _ io.Writer) error {
		return flakyExec(ctx, args, out, stderr)
	})
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(stdout, res)
	}
	printFlakyRun(stdout, res)
	return nil
}

func printFlakyRun(w io.Writer, res flaky.Result) {
	if len(res.Tests) == 0 && len(res.Packages) == 0 {
		fmt.Fprintf(w, "clean: no failures in %d runs of %d tests.\n", res.Runs, res.Total)
		return
	}
	var flakyN, brokenN int
	if len(res.Tests) > 0 {
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		for _, t := range res.Tests {
			fmt.Fprintf(tw, "%s\t%s\t%s\tfailed %d/%d", strings.ToUpper(string(t.Status)), t.Name, t.Package, t.Fails, t.Runs)
			if t.Races > 0 {
				fmt.Fprintf(tw, "\traces %d", t.Races)
			}
			fmt.Fprintln(tw)
			if t.Status == flaky.Flaky {
				flakyN++
			} else {
				brokenN++
			}
		}
		tw.Flush()
		fmt.Fprintf(w, "%s\n", buf.String())
	}
	for _, t := range res.Tests {
		if out := showLines(dropRunNoise(t.Output), false); len(out) > 0 {
			fmt.Fprintf(w, "--- %s (first failure)\n", t.Name)
			printIndented(w, out)
		}
	}
	for _, p := range res.Packages {
		fmt.Fprintf(w, "PACKAGE %s: %s\n", p.Package, p.Reason)
		printIndented(w, showLines(p.Output, p.Reason == "failed"))
	}
	fmt.Fprintf(w, "\n%d runs of %d tests · %d flaky · %d broken", res.Runs, res.Total, flakyN, brokenN)
	if n := len(res.Packages); n > 0 {
		fmt.Fprintf(w, " · %d package failure%s", n, plural(n))
	}
	fmt.Fprintln(w)
}

// dropRunNoise removes the "=== RUN" style progress lines go test prints.
func dropRunNoise(lines []string) []string {
	var out []string
	for _, l := range lines {
		if !strings.HasPrefix(l, "=== ") {
			out = append(out, l)
		}
	}
	return out
}

// showLines caps lines at flakyShowLines including the "..." marker, keeping
// the head (or the tail when fromEnd) and marking the cut.
func showLines(lines []string, fromEnd bool) []string {
	if len(lines) <= flakyShowLines {
		return lines
	}
	if fromEnd {
		return append([]string{"..."}, lines[len(lines)-(flakyShowLines-1):]...)
	}
	return append(slices.Clone(lines[:flakyShowLines-1]), "...")
}

func printIndented(w io.Writer, lines []string) {
	for _, l := range lines {
		fmt.Fprintf(w, "    %s\n", l)
	}
}

// shellQuote quotes s for display in a shell command line when it needs it.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
