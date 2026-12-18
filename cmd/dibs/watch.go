// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/watch"
)

const watchHelp = `Usage: dibs watch [flags] <scope>...

Poll the given scopes and announce issues the moment they become free, so
you see them in the first hour, before anyone claims them. Issues that are
already free are recorded silently on the first run (see --all).

<scope> is owner/repo, org:owner, or a bare owner (treated as org:owner).

Flags:
`

// notifyFunc sends a desktop notification for a newly-free issue; replaceable
// in tests. Failures are reported by the caller (once per run), never fatal.
var notifyFunc = notifyDesktop

func notifyDesktop(rep check.Report) error {
	title := "dibs: new free issue"
	body := fmt.Sprintf("%s#%d %s", rep.Repo, rep.Number, strings.Join(strings.Fields(rep.Title), " "))
	switch runtime.GOOS {
	case "linux":
		path, err := exec.LookPath("notify-send")
		if err != nil {
			return err
		}
		return exec.Command(path, title, body).Run()
	case "darwin":
		path, err := exec.LookPath("osascript")
		if err != nil {
			return err
		}
		esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace
		script := `display notification "` + esc(body) + `" with title "` + esc(title) + `"`
		return exec.Command(path, "-e", script).Run()
	default:
		return fmt.Errorf("desktop notifications unsupported on %s", runtime.GOOS)
	}
}

func runWatch(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	buildQuery := addQueryFlags(fs)
	interval := fs.Duration("interval", 10*time.Minute, "time between polls (minimum 1m)")
	once := fs.Bool("once", false, "check once, announce what's new since the last run, and exit")
	all := fs.Bool("all", false, "also announce issues that are already free on the first poll")
	notify := fs.Bool("notify", false, "desktop notification for each new issue")
	stateFlag := fs.String("state", "", "state file remembering announced issues (default: a file under the user cache dir, per query)")
	asJSON := fs.Bool("json", false, "print one JSON object per new issue (NDJSON)")
	retryFailed := fs.Int("retry-failed", 1, "retries for an issue whose details failed to load, with backoff")
	maxRequests := fs.Int64("max-requests", 0, "per poll, start no new API requests after N; work in flight may finish (0 = no cap)")
	verbose := fs.Bool("verbose", false, "after each poll, print its summary, request count and failed issues to stderr")
	fs.Usage = func() { fmt.Fprint(stderr, watchHelp); fs.PrintDefaults() }

	scopes, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	q := buildQuery(scopes)
	if len(scopes) == 0 || q.StaleAfter <= 0 || *interval < time.Minute || *retryFailed < 0 || *maxRequests < 0 {
		fs.Usage()
		return errUsage
	}

	statePath := *stateFlag
	if statePath == "" {
		p, err := watchStatePath(q)
		if err != nil {
			return err
		}
		statePath = p
	}

	if *once {
		fmt.Fprintf(stderr, "checking %d scope(s) once · state %s\n", len(scopes), statePath)
	} else {
		fmt.Fprintf(stderr, "watching %d scope(s) every %s · state %s · Ctrl-C to stop\n", len(scopes), *interval, statePath)
	}

	polls := 0
	if *once {
		polls = 1
	}
	enc := json.NewEncoder(stdout)
	warned := false
	emit := func(rep check.Report) {
		if *asJSON {
			_ = enc.Encode(rep)
		} else {
			printWatchIssue(stdout, rep)
		}
		if *notify {
			if err := notifyFunc(rep); err != nil && !warned {
				warned = true
				fmt.Fprintf(stderr, "dibs: warning: desktop notification failed: %v\n", err)
			}
		}
	}

	opts := watch.Options{
		Interval:         *interval,
		Polls:            polls,
		StatePath:        statePath,
		AnnounceExisting: *all,
		Find:             find.Options{Retries: *retryFailed, MaxRequests: *maxRequests, Sleep: findSleep},
	}
	client := newClient()
	if *verbose {
		sent := client.Stats().Sent
		opts.OnPoll = func(poll int, res find.Result) {
			now := client.Stats().Sent
			fmt.Fprintln(stderr, pollLine(poll, res, now-sent))
			printFailed(stderr, res.Failed)
			sent = now
		}
	}
	if !*once {
		opts.OnError = func(err error) {
			fmt.Fprintf(stderr, "dibs: poll failed: %v\n", err)
		}
	}
	return watch.Run(ctx, client, q, opts, emit)
}

// pollLine is the --verbose line for one poll: its summary and the requests it used.
func pollLine(poll int, res find.Result, requests int64) string {
	return fmt.Sprintf("poll %d: %s · %d requests", poll, res.Summary(), requests)
}

func printWatchIssue(w io.Writer, rep check.Report) {
	title := truncate(strings.Join(strings.Fields(rep.Title), " "), 70)
	fmt.Fprintf(w, "%s  %s  %s#%d  %s\n",
		rep.LastActivity.Format("2006-01-02 15:04"), rep.Verdict, rep.Repo, rep.Number, title)
	fmt.Fprintf(w, "  %s\n", rep.URL)
}

// watchStatePath is defaultWatchStatePath; replaceable in tests.
var watchStatePath = defaultWatchStatePath

// defaultWatchStatePath returns <UserCacheDir>/dibs/watch-<12 hex>.json where
// the hash covers the normalized query, so the same query always lands on
// the same file.
func defaultWatchStatePath(q find.Query) (string, error) {
	cacheDir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("watch: user cache dir: %w", err)
	}
	sum := sha256.Sum256([]byte(normalizedWatchQuery(q)))
	return filepath.Join(cacheDir, "dibs", fmt.Sprintf("watch-%x.json", sum[:6])), nil
}

// normalizedWatchQuery renders q canonically: scopes and labels sorted, then
// the text, days, stale window and free-only flag.
func normalizedWatchQuery(q find.Query) string {
	scopes := append([]string(nil), q.Scopes...)
	sort.Strings(scopes)
	labels := append([]string(nil), q.Labels...)
	sort.Strings(labels)
	freeOnly := len(q.Want) == 1 && q.Want[0] == check.Free
	return fmt.Sprintf("scopes=%q labels=%q text=%q days=%d stale=%s free-only=%t",
		scopes, labels, q.Text, q.Days, q.StaleAfter, freeOnly)
}
