// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

func watchIssue(number int, title string, created time.Time) github.Issue {
	return github.Issue{
		Number:    number,
		Title:     title,
		State:     "open",
		HTMLURL:   "https://github.com/o/r/issues/" + strconv.Itoa(number),
		User:      github.User{Login: "reporter", Type: "User"},
		CreatedAt: created,
		UpdatedAt: created,
	}
}

var (
	watchIssue1Created = time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	watchIssue2Created = time.Date(2026, 12, 16, 9, 30, 0, 0, time.UTC)
)

func twoWatchIssues() []github.Issue {
	return []github.Issue{
		watchIssue(1, "First bug", watchIssue1Created),
		watchIssue(2, "Second bug", watchIssue2Created),
	}
}

func preseedState(t *testing.T, path, seenJSON string) {
	t.Helper()
	content := `{"version":1,"seen":{` + seenJSON + `}}`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRunWatchNoScopes(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"watch"}, &out, &errOut); !errors.Is(err, errUsage) {
		t.Errorf("run(watch) = %v, want usage error", err)
	}
}

func TestRunWatchIntervalTooSmall(t *testing.T) {
	// If validation ever breaks, the watch would start and poll forever; the
	// deadline makes that regression fail in seconds instead of hanging.
	fake := &fakeFindGitHub{}
	fake.use(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var out, errOut bytes.Buffer
	if err := run(ctx, []string{"watch", "--interval", "30s", "--state", filepath.Join(t.TempDir(), "s.json"), "o/r"}, &out, &errOut); !errors.Is(err, errUsage) {
		t.Errorf("run(watch --interval 30s o/r) = %v, want usage error", err)
	}
}

func TestRunWatchBadStaleDays(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"watch", "--stale-days", "0", "o/r"}, &out, &errOut); !errors.Is(err, errUsage) {
		t.Errorf("run(watch --stale-days 0 o/r) = %v, want usage error", err)
	}
}

func TestRunWatchHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"watch", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run(watch -h) = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"dibs watch", "-label", "-free-only", "-interval", "-once", "-all", "-notify", "-state", "-json", "-verbose", "-retry-failed", "-max-requests"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("watch -h output missing %q:\n%s", want, errOut.String())
		}
	}
}

func TestRunWatchOncePrintsOnlyNewIssue(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	preseedState(t, statePath, `"https://github.com/o/r/issues/2":"2026-12-17T12:00:00Z"`)

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(watch --once ...): %v (stderr: %s)", err, errOut.String())
	}
	wantErr := "checking 1 scope(s) once · state " + statePath + "\n"
	if errOut.String() != wantErr {
		t.Errorf("stderr = %q, want %q", errOut.String(), wantErr)
	}
	wantOut := "2026-12-15 08:00  FREE  o/r#1  First bug\n" +
		"  https://github.com/o/r/issues/1\n"
	if out.String() != wantOut {
		t.Errorf("stdout = %q, want %q", out.String(), wantOut)
	}
}

func TestRunWatchOnceAllPrintsBothInFindOrder(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--all", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(watch --once --all ...): %v (stderr: %s)", err, errOut.String())
	}
	wantOut := "2026-12-16 09:30  FREE  o/r#2  Second bug\n" +
		"  https://github.com/o/r/issues/2\n" +
		"2026-12-15 08:00  FREE  o/r#1  First bug\n" +
		"  https://github.com/o/r/issues/1\n"
	if out.String() != wantOut {
		t.Errorf("stdout = %q, want %q", out.String(), wantOut)
	}
}

func TestRunWatchOnceJSON(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	preseedState(t, statePath, `"https://github.com/o/r/issues/2":"2026-12-17T12:00:00Z"`)

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--json", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(watch --once --json ...): %v (stderr: %s)", err, errOut.String())
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout lines = %d, want 1 NDJSON line:\n%s", len(lines), out.String())
	}
	var rep check.Report
	if err := json.Unmarshal([]byte(lines[0]), &rep); err != nil {
		t.Fatalf("decode NDJSON line: %v\n%s", err, lines[0])
	}
	if rep.Repo != "o/r" || rep.Number != 1 || rep.Title != "First bug" || rep.Verdict != check.Free || rep.URL != "https://github.com/o/r/issues/1" {
		t.Errorf("report = %+v, want FREE o/r#1 First bug", rep)
	}
	wantErr := "checking 1 scope(s) once · state " + statePath + "\n"
	if errOut.String() != wantErr {
		t.Errorf("stderr = %q, want %q", errOut.String(), wantErr)
	}
}

func TestRunWatchNotifyCallsOncePerNewIssue(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	preseedState(t, statePath, `"https://github.com/o/r/issues/2":"2026-12-17T12:00:00Z"`)

	var notified []check.Report
	old := notifyFunc
	notifyFunc = func(rep check.Report) error {
		notified = append(notified, rep)
		return nil
	}
	t.Cleanup(func() { notifyFunc = old })

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--notify", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(watch --once --notify ...): %v (stderr: %s)", err, errOut.String())
	}
	if len(notified) != 1 || notified[0].Number != 1 {
		t.Fatalf("notified = %+v, want only #1", notified)
	}
}

func TestRunWatchNotifyFailureWarnsOnce(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	calls := 0
	old := notifyFunc
	notifyFunc = func(check.Report) error {
		calls++
		return errors.New("nope")
	}
	t.Cleanup(func() { notifyFunc = old })

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--all", "--notify", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(watch --once --all --notify ...): %v (stderr: %s)", err, errOut.String())
	}
	if calls != 2 {
		t.Errorf("notify calls = %d, want 2", calls)
	}
	if n := strings.Count(errOut.String(), "warning"); n != 1 {
		t.Errorf("stderr warning count = %d, want 1:\n%s", n, errOut.String())
	}
	wantOut := "2026-12-16 09:30  FREE  o/r#2  Second bug\n" +
		"  https://github.com/o/r/issues/2\n" +
		"2026-12-15 08:00  FREE  o/r#1  First bug\n" +
		"  https://github.com/o/r/issues/1\n"
	if out.String() != wantOut {
		t.Errorf("stdout = %q, want %q (notify failures must not stop output)", out.String(), wantOut)
	}
}

func TestRunWatchSharedFlagsReachQuery(t *testing.T) {
	fake := &fakeFindGitHub{
		items: []github.Issue{
			cliIssue("o/r", 1, "Free bug", 72*time.Hour),
			cliIssue("o/r", 2, "Stale claimed bug", 50*24*time.Hour),
		},
		comments: map[string][]github.Comment{
			"o/r#2": {cliComment("carol", "I'll take this", 40*24*time.Hour)},
		},
	}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--all", "--free-only", "--label", "help wanted", "--label", "good first issue", "--text", "panic crash", "--days", "90", "--stale-days", "7", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run(watch ...): %v (stderr: %s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "Free bug") || strings.Contains(out.String(), "Stale claimed bug") {
		t.Errorf("--free-only output wrong:\n%s", out.String())
	}
	fake.mu.Lock()
	got := append([]string(nil), fake.queries...)
	fake.mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("queries = %v, want exactly 1", got)
	}
	for _, want := range []string{`label:"help wanted","good first issue"`, "updated:>="} {
		if !strings.Contains(got[0], want) {
			t.Errorf("query = %q, want it to contain %q", got[0], want)
		}
	}
	if !strings.HasSuffix(got[0], "panic crash") {
		t.Errorf("query = %q, want it to end with text %q", got[0], "panic crash")
	}
}

func TestRunWatchContinuousStartLineAndPollError(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues(), searchStatus: http.StatusUnprocessableEntity}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	// Press "Ctrl-C" as soon as the poll failure is reported, so the default
	// 10m sleep stops at once and the test never waits.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out bytes.Buffer
	errOut := &cancelOnWrite{cancel: cancel, trigger: "poll failed"}
	args := []string{"watch", "--state", statePath, "o/r"}
	if err := run(ctx, args, &out, errOut); err != nil {
		t.Fatalf("run(watch ...): %v, want nil on ctx cancel (stderr: %s)", err, errOut.String())
	}
	wantStart := "watching 1 scope(s) every 10m0s · state " + statePath + " · Ctrl-C to stop\n"
	if !strings.HasPrefix(errOut.String(), wantStart) {
		t.Fatalf("stderr = %q, want prefix %q", errOut.String(), wantStart)
	}
	if !strings.Contains(errOut.String(), "dibs: poll failed:") {
		t.Errorf("stderr missing poll-failed line:\n%s", errOut.String())
	}
}

func TestRunWatchDefaultStatePath(t *testing.T) {
	fake := &fakeFindGitHub{}
	fake.use(t)
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	runOnce := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); err != nil {
			t.Fatalf("run(%v): %v (stderr: %s)", args, err, errOut.String())
		}
		line := errOut.String()
		idx := strings.Index(line, "state ")
		if idx < 0 {
			t.Fatalf("stderr missing state path: %q", line)
		}
		return strings.TrimSpace(line[idx+len("state "):])
	}

	p1 := runOnce("watch", "--once", "--label", "b", "--label", "a", "b/r", "a/r")
	p2 := runOnce("watch", "--once", "--label", "a", "--label", "b", "a/r", "b/r")
	if p1 != p2 {
		t.Errorf("state paths differ for same normalized query: %q vs %q", p1, p2)
	}
	wantPrefix := filepath.Join(cache, "dibs", "watch-")
	if !strings.HasPrefix(p1, wantPrefix) || !strings.HasSuffix(p1, ".json") {
		t.Fatalf("state path = %q, want %q<12 hex>.json", p1, wantPrefix)
	}
	hexPart := strings.TrimSuffix(strings.TrimPrefix(p1, wantPrefix), ".json")
	if len(hexPart) != 12 {
		t.Errorf("state path hex part = %q, want 12 chars", hexPart)
	}
	if _, err := os.Stat(p1); err != nil {
		t.Fatalf("default state file missing: %v", err)
	}
}

func TestRunWatchOncePollErrorExits(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues(), searchStatus: http.StatusUnprocessableEntity}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--state", statePath, "o/r"}
	err := run(context.Background(), args, &out, &errOut)
	if err == nil {
		t.Fatal("run(watch --once) with failing poll: want error, got nil")
	}
	if errors.Is(err, errUsage) {
		t.Errorf("err = %v, want a poll error, not usage", err)
	}
}

// cancelOnWrite is a stderr buffer that cancels a context once the trigger
// text has been written.
type cancelOnWrite struct {
	bytes.Buffer
	cancel  context.CancelFunc
	trigger string
}

func (w *cancelOnWrite) Write(p []byte) (int, error) {
	n, err := w.Buffer.Write(p)
	if strings.Contains(w.Buffer.String(), w.trigger) {
		w.cancel()
	}
	return n, err
}

func TestRunWatchVerbosePollLine(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	statePath := filepath.Join(t.TempDir(), "state.json")

	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--verbose", "--state", statePath, "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run: %v (stderr: %s)", err, errOut.String())
	}
	// One search plus a timeline and a comments request for each of 2 issues.
	want := "poll 1: scanned 2 issues · kept 2 · dropped: none · errors 0 · 5 requests\n"
	if !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr = %q, want it to contain %q", errOut.String(), want)
	}
}

func TestRunWatchQuietByDefault(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--state", filepath.Join(t.TempDir(), "s.json"), "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(errOut.String(), "poll 1:") {
		t.Errorf("stderr = %q, want no poll line without --verbose", errOut.String())
	}
}

func TestRunWatchVerboseListsFailed(t *testing.T) {
	fake := &fakeFindGitHub{
		items:        twoWatchIssues(),
		timelineFail: map[string]int{"o/r#2": http.StatusBadGateway},
	}
	fake.use(t)
	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--verbose", "--retry-failed", "0", "--state", filepath.Join(t.TempDir(), "s.json"), "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(errOut.String(), "failed:\n  o/r#2  ") {
		t.Errorf("stderr = %q, want the failed list", errOut.String())
	}
}

func TestRunWatchMaxRequestsMarksPartial(t *testing.T) {
	fake := &fakeFindGitHub{items: twoWatchIssues()}
	fake.use(t)
	var out, errOut bytes.Buffer
	args := []string{"watch", "--once", "--verbose", "--max-requests", "1", "--state", filepath.Join(t.TempDir(), "s.json"), "o/r"}
	if err := run(context.Background(), args, &out, &errOut); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(errOut.String(), "partial: request budget reached (2 unchecked)") {
		t.Errorf("stderr = %q, want a partial poll line", errOut.String())
	}
}

func TestRunWatchNegativeFlagsAreUsageErrors(t *testing.T) {
	for _, args := range [][]string{
		{"watch", "--once", "--retry-failed", "-1", "o/r"},
		{"watch", "--once", "--max-requests", "-1", "o/r"},
	} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%v) = %v, want usage error", args, err)
		}
	}
}
