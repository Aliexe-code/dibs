// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
	"github.com/Aliexe-code/dibs/internal/tui"
)

const tuiHelp = `Usage: dibs tui [flags] [scope]...

An interactive terminal UI with three tabs:
  1 My PRs           your open PRs and who they are waiting on
  2 Find             free issues for the scopes you give (same flags as "dibs find")
  3 Review requests  PRs waiting for your review

<scope> is owner/repo, org:owner, or a bare owner. Without a scope the Find tab
only explains how to start, for example:

  dibs tui org:etcd-io --label "good first issue"

From any row, "r" shows the repo's contribution rules and "h" its health. Press ?
inside for all keys.

Flags:
`

// errReported means the message was already printed: exit 1 without the "dibs:" prefix.
var errReported = errors.New("reported")

// tuiIsInteractive reports whether stdin and stdout are terminals; replaceable in tests.
var tuiIsInteractive = func(stdout io.Writer) bool {
	f, ok := stdout.(*os.File)
	return ok && term.IsTerminal(f.Fd()) && term.IsTerminal(os.Stdin.Fd())
}

// tuiRun starts the UI; replaceable in tests.
var tuiRun = tui.Run

func runTUI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "", "GitHub login (default: the authenticated user)")
	buildQuery := addQueryFlags(fs)
	limit := fs.Int("limit", 20, "max issues listed in the Find tab")
	fs.Usage = func() { fmt.Fprint(stderr, tuiHelp); fs.PrintDefaults() }

	scopes, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	q := buildQuery(scopes)
	q.Limit = *limit
	if q.StaleAfter <= 0 || *limit <= 0 {
		fs.Usage()
		return errUsage
	}
	if !tuiIsInteractive(stdout) {
		fmt.Fprintln(stderr, "dibs tui needs an interactive terminal")
		return errReported
	}
	return tuiRun(ctx, tuiSources(*user, q), tui.Options{User: *user, FindQuery: describeQuery(q)})
}

// describeQuery says what a Find query looks for, for the tab: "org:etcd-io · good first issue".
func describeQuery(q find.Query) string {
	var parts []string
	if len(q.Scopes) > 0 {
		parts = append(parts, strings.Join(q.Scopes, ", "))
	}
	if len(q.Labels) > 0 {
		parts = append(parts, strings.Join(q.Labels, ", "))
	}
	if q.Text != "" {
		parts = append(parts, q.Text)
	}
	if q.Days > 0 {
		parts = append(parts, fmt.Sprintf("updated in the last %dd", q.Days))
	}
	if len(q.Want) == 1 && q.Want[0] == check.Free {
		parts = append(parts, "free only")
	}
	return strings.Join(parts, " · ")
}

// healthWindowDays is the look-back window of the health view, the same default as "dibs health".
const healthWindowDays = 90

// tuiSources wires the UI to the real modules. Find is nil without scopes, so the
// Find tab explains how to start instead.
func tuiSources(user string, q find.Query) tui.Sources {
	client := newClient()
	src := tui.Sources{
		Mine: func(ctx context.Context) (mine.Report, error) {
			return mine.Run(ctx, client, mine.Options{User: user}, time.Now())
		},
		Check: func(ctx context.Context, ref github.IssueRef) (check.Report, error) {
			return check.Run(ctx, client, ref, time.Now(), q.StaleAfter)
		},
		Rules: func(ctx context.Context, repo string) (rules.Report, error) {
			return rules.Run(ctx, client, repo, rules.Options{})
		},
		Health: func(ctx context.Context, repo string) (health.Report, error) {
			return health.Run(ctx, client, repo, healthWindowDays, time.Now())
		},
		OpenURL: openURL,
		Now:     time.Now,
	}
	if len(q.Scopes) > 0 {
		src.Find = func(ctx context.Context, progress func(find.Progress)) (find.Result, error) {
			return find.Run(ctx, client, q, time.Now(), find.Options{Progress: progress, Retries: 1})
		}
		src.RetryFind = func(ctx context.Context, prev find.Result) (find.Result, error) {
			return find.Retry(ctx, client, prev, q, time.Now(), find.Options{Retries: 1})
		}
	}
	return src
}

// openURL opens a web page in the user's browser. Only http(s) URLs are accepted,
// so a URL can never be taken for a command-line flag or another scheme.
func openURL(url string) error {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return fmt.Errorf("refusing to open %q: not an http(s) URL", url)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
