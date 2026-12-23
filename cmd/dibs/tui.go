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
	"github.com/Aliexe-code/dibs/internal/config"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/health"
	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/rules"
	"github.com/Aliexe-code/dibs/internal/tui"
	"github.com/Aliexe-code/dibs/internal/watch"
)

const tuiHelp = `Usage: dibs tui [flags] [scope]...

An interactive terminal UI with four tabs:
  1 My PRs           your open PRs and who they are waiting on
  2 Find             free issues for a search (same flags as "dibs find")
  3 Review requests  PRs waiting for your review
  4 Watch            newly free issues for the current search, polled while dibs runs

<scope> is owner/repo, org:owner, or a bare owner. Scopes on the command line
set the Find search, for example:

  dibs tui org:etcd-io --label "good first issue"

Inside, press s on the Find tab to type a new search: exactly what you would
type after "dibs find". Up and down pick a saved or recent search, S saves the
current one under a name, ctrl+d makes the picked one the default and ctrl+x
deletes it. The last 10 searches are remembered.

Watch polls the current search every --watch-interval (minimum 1m; R checks
now) and shares its state file with "dibs watch" for the same query, so the
two never announce the same issue twice. The first poll of a query records
the issues already free silently; a on the Watch tab shows every current free
issue instead of only the new ones. Press s there to pick another saved search.

Without scopes, Find runs --search NAME, else your default saved search, else
the most recent search, else it asks for one. Saved searches live in a JSON
file you can edit by hand: dibs/config.json under your user config directory
(~/.config/dibs/config.json on Linux).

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

// configPath is where saved and recent searches live; replaceable in tests.
var configPath = config.DefaultPath

// tuiStore is the search store at configPath, or nil when there is no config
// directory (searches are then not remembered).
func tuiStore() tui.SearchStore {
	path, err := configPath()
	if err != nil {
		return nil
	}
	return config.Store{Path: path}
}

func runTUI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "", "GitHub login (default: the authenticated user)")
	search := fs.String("search", "", "run a saved search (see s and S inside)")
	buildQuery := addQueryFlags(fs)
	limit := fs.Int("limit", github.MaxSearchResults, "max issues listed in the Find tab")
	watchInterval := fs.Duration("watch-interval", 10*time.Minute, "time between Watch polls (minimum 1m)")
	maxRequests := fs.Int64("max-requests", 0, "maximum GitHub requests per Find or Watch poll (0 = unlimited)")
	notify := fs.Bool("notify", false, "desktop notification for each newly free issue")
	fs.Usage = func() { fmt.Fprint(stderr, tuiHelp); fs.PrintDefaults() }

	scopes, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	q := buildQuery(scopes)
	q.Limit = *limit
	if q.StaleAfter <= 0 || *limit <= 0 || *watchInterval < time.Minute {
		fs.Usage()
		return errUsage
	}
	if *search != "" && len(scopes) > 0 {
		fmt.Fprintln(stderr, "give scopes or --search, not both")
		return errUsage
	}
	store := tuiStore()
	_, tokenSource := github.TokenSource()
	opts := tui.Options{User: *user, WatchInterval: *watchInterval, NoToken: tokenSource == ""}
	switch {
	case len(scopes) > 0:
		opts.QueryLine = formatQueryLine(q)
	case *search != "":
		if opts.QueryLine, err = savedSearch(store, *search); err != nil {
			return err
		}
	}
	opts.StartOnFind = opts.QueryLine != ""
	if !tuiIsInteractive(stdout) {
		fmt.Fprintln(stderr, "dibs tui needs an interactive terminal")
		return errReported
	}
	return tuiRun(ctx, tuiSources(*user, *limit, q.StaleAfter, *maxRequests, store, *notify), opts)
}

// savedSearch is the query line of the saved search called name.
func savedSearch(store tui.SearchStore, name string) (string, error) {
	if store == nil {
		return "", fmt.Errorf("no saved search %q: there is no config directory", name)
	}
	cfg, err := store.Load()
	if err != nil {
		return "", err
	}
	if s, ok := cfg.Lookup(name); ok {
		return s.Query, nil
	}
	if names := cfg.Names(); len(names) > 0 {
		return "", fmt.Errorf("no saved search %q (saved: %s)", name, strings.Join(names, ", "))
	}
	return "", fmt.Errorf("no saved search %q (no saved searches yet)", name)
}

// healthWindowDays is the look-back window of the health view, the same default as "dibs health".
const healthWindowDays = 90

// tuiSources wires the UI to the real modules. limit is the default of --limit
// in a search typed inside; staleAfter is the --stale-days an issue check uses
// when the current search does not say. notify enables desktop notifications
// for newly free Watch issues, through the same notifier as "dibs watch".
func tuiSources(user string, limit int, staleAfter time.Duration, maxRequests int64, store tui.SearchStore, notify bool) tui.Sources {
	client := newClient()
	src := tui.Sources{
		Mine: func(ctx context.Context) (mine.Report, error) {
			return mine.Run(ctx, client, mine.Options{User: user}, time.Now())
		},
		MineProgress: func(ctx context.Context, emit func(mine.Report)) (mine.Report, error) {
			return mine.Run(ctx, client, mine.Options{User: user, Progress: emit, Summary: true}, time.Now())
		},
		MinePR: func(ctx context.Context, pr mine.PR) (mine.PR, error) {
			return mine.Refresh(ctx, client, pr, time.Now())
		},
		Find: func(ctx context.Context, q find.Query, progress func(find.Progress)) (find.Result, error) {
			return find.Run(ctx, client, q, time.Now(), find.Options{Progress: progress, Retries: 1, MaxRequests: maxRequests})
		},
		RetryFind: func(ctx context.Context, q find.Query, prev find.Result, progress func(find.Progress)) (find.Result, error) {
			return find.Retry(ctx, client, prev, q, time.Now(), find.Options{Progress: progress, Retries: 1, MaxRequests: maxRequests})
		},
		MoreFind: func(ctx context.Context, q find.Query, prev find.Result, progress func(find.Progress)) (find.Result, error) {
			return find.More(ctx, client, prev, q, time.Now(), find.Options{Progress: progress, Retries: 1, MaxRequests: maxRequests})
		},
		Check: func(ctx context.Context, ref github.IssueRef, stale time.Duration) (check.Report, error) {
			if stale == 0 {
				stale = staleAfter
			}
			return check.Run(ctx, client, ref, time.Now(), stale)
		},
		Rules: func(ctx context.Context, repo string) (rules.Report, error) {
			return rules.Run(ctx, client, repo, rules.Options{})
		},
		Health: func(ctx context.Context, repo string) (health.Report, error) {
			return health.Run(ctx, client, repo, healthWindowDays, time.Now())
		},
		ParseQuery: func(line string) (find.Query, error) { return parseQueryLine(line, limit) },
		Searches:   store,
		Watch: func(ctx context.Context, q find.Query, progress func(find.Progress)) (watch.Poll, error) {
			path, err := watchStatePath(q)
			if err != nil {
				return watch.Poll{}, err
			}
			// A fresh poller per poll reads the state file again, so a
			// concurrent "dibs watch" for the same query sees every poll and
			// neither announces what the other already did.
			p := watch.NewPoller(client, q, watch.Options{
				StatePath: path,
				Find:      find.Options{Retries: 1, MaxRequests: maxRequests},
			})
			return p.Poll(ctx, progress)
		},
		OpenURL: openURL,
		Now:     time.Now,
	}
	if notify {
		src.Notify = func(rep check.Report) error { return notifyFunc(rep) }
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
