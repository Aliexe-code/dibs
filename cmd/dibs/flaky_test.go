// SPDX-License-Identifier: Apache-2.0

// Tests for dibs flaky argument handling and output.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/flaky"
	"github.com/Aliexe-code/dibs/internal/github"
)

// fakeFlakyGitHub serves the repo, search, timeline and comments endpoints.
type fakeFlakyGitHub struct {
	repoStatus int
	byLabel    []github.Issue
	byTitle    []github.Issue
	comments   map[string][]github.Comment // key issue number
	requests   atomic.Int32
}

func (f *fakeFlakyGitHub) use(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/repos/o/r":
			if f.repoStatus != 0 {
				http.Error(w, `{"message":"Not Found"}`, f.repoStatus)
				return
			}
			fmt.Fprint(w, `{"full_name":"o/r"}`)
		case p == "/search/issues":
			items := f.byTitle
			if strings.Contains(r.URL.Query().Get("q"), "label:") {
				items = f.byLabel
			}
			_ = json.NewEncoder(w).Encode(github.SearchResult{TotalCount: len(items), Items: append([]github.Issue{}, items...)})
		case strings.HasSuffix(p, "/timeline"):
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(p, "/comments"):
			parts := strings.Split(p, "/")
			_ = json.NewEncoder(w).Encode(append([]github.Comment{}, f.comments[parts[len(parts)-2]]...))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	c := github.New("")
	c.BaseURL = srv.URL
	c.MaxRetries = 0
	old := findNewClient
	findNewClient = func() *github.Client { return c }
	t.Cleanup(func() { findNewClient = old })
}

func flakyIssue(number int, title string, age time.Duration) github.Issue {
	return cliIssue("o/r", number, title, age)
}

func runFlakyCLI(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	var out, errOut bytes.Buffer
	err = run(context.Background(), append([]string{"flaky"}, args...), &out, &errOut)
	return out.String(), errOut.String(), err
}

func TestFlakyIssuesTable(t *testing.T) {
	fake := &fakeFlakyGitHub{
		byLabel: []github.Issue{
			flakyIssue(19870, "Flaky TestMemberPromote in integration", 12*24*time.Hour),
			flakyIssue(19521, "TestV3WatchRestoreSnapshotUnsync/with_a_long_subtest and TestOther fail", 90*24*time.Hour),
		},
		byTitle: []github.Issue{flakyIssue(19870, "Flaky TestMemberPromote in integration", 12*24*time.Hour)},
	}
	fake.use(t)
	out, _, err := runFlakyCLI(t, "o/r")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if lines[0] != "o/r · 2 open flaky-test issues free to take" {
		t.Errorf("heading = %q", lines[0])
	}
	if lines[1] != "" {
		t.Errorf("line 1 = %q, want blank", lines[1])
	}
	if got := strings.Fields(lines[2]); !reflect.DeepEqual(got, []string{"ISSUE", "VERDICT", "AGE", "TESTS", "TITLE"}) {
		t.Errorf("header = %q", lines[2])
	}
	if got := strings.Fields(lines[3]); !reflect.DeepEqual(got[:5], []string{"#19870", "FREE", "12d", "ago", "TestMemberPromote"}) {
		t.Errorf("row 1 = %q", lines[3])
	}
	if got := strings.Fields(lines[4]); got[0] != "#19521" || got[2] != "3mo" || got[4] != "TestV3WatchRestoreSnapshotUns…" {
		t.Errorf("row 2 = %q, want the tests column cut to 30 runes", lines[4])
	}
	if !strings.Contains(out, "scanned 3 issues · kept 2 · dropped: none") {
		t.Errorf("missing footer:\n%s", out)
	}
	want := "reproduce locally: dibs flaky run -run 'TestMemberPromote|TestV3WatchRestoreSnapshotUnsync|TestOther' ./..."
	if !strings.Contains(out, want) {
		t.Errorf("missing hint %q in:\n%s", want, out)
	}
}

func TestFlakyIssuesTestsColumnPlusN(t *testing.T) {
	fake := &fakeFlakyGitHub{byLabel: []github.Issue{
		flakyIssue(1, "TestA TestB TestC flaky", time.Hour*72),
		flakyIssue(2, "no names", time.Hour*72),
	}}
	fake.use(t)
	out, _, err := runFlakyCLI(t, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "TestA +2") {
		t.Errorf("want 'TestA +2' in:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "#2 ") && !strings.Contains(l, " -  ") {
			t.Errorf("row without tests = %q, want '-' in the TESTS column", l)
		}
	}
}

func TestFlakyHintCapsAtFiveDistinctTopLevelNames(t *testing.T) {
	fake := &fakeFlakyGitHub{byLabel: []github.Issue{
		flakyIssue(1, "TestA/x TestA/y TestB TestC", time.Hour*72),
		flakyIssue(2, "TestD TestE TestF TestB", time.Hour*96),
	}}
	fake.use(t)
	out, _, err := runFlakyCLI(t, "o/r")
	if err != nil {
		t.Fatal(err)
	}
	want := "reproduce locally: dibs flaky run -run 'TestA|TestB|TestC|TestD|TestE' ./..."
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, out)
	}
}

func TestFlakyIssuesEmpty(t *testing.T) {
	fake := &fakeFlakyGitHub{}
	fake.use(t)
	out, _, err := runFlakyCLI(t, "https://github.com/o/r")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "No open flaky-test issues free to take in o/r.\n") {
		t.Errorf("out = %q", out)
	}
	if !strings.Contains(out, "scanned 0 issues · kept 0 · dropped: none") || strings.Contains(out, "reproduce") {
		t.Errorf("out = %q, want the footer and no hint", out)
	}
}

func TestFlakyIssuesSingularHeading(t *testing.T) {
	fake := &fakeFlakyGitHub{byLabel: []github.Issue{flakyIssue(1, "TestA", time.Hour*72)}}
	fake.use(t)
	out, _, _ := runFlakyCLI(t, "o/r")
	if !strings.HasPrefix(out, "o/r · 1 open flaky-test issue free to take\n") {
		t.Errorf("out = %q", out)
	}
}

func TestFlakyIssuesLimitAndFreeOnly(t *testing.T) {
	fake := &fakeFlakyGitHub{
		byLabel: []github.Issue{
			flakyIssue(1, "TestA", 24*time.Hour), flakyIssue(2, "TestB", 48*time.Hour), flakyIssue(3, "TestC", 72*time.Hour),
		},
		comments: map[string][]github.Comment{"3": {cliComment("bob", "I'll take this", 24*time.Hour)}},
	}
	fake.use(t)
	out, _, err := runFlakyCLI(t, "--limit", "1", "--free-only", "o/r")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "o/r · 1 open") || !strings.Contains(out, "dropped: CLAIMED 1") || strings.Contains(out, "#2 ") {
		t.Errorf("out:\n%s", out)
	}
}

func TestFlakyIssuesJSON(t *testing.T) {
	fake := &fakeFlakyGitHub{byLabel: []github.Issue{flakyIssue(7, "Flaky TestX/sub", 72*time.Hour)}}
	fake.use(t)
	out, _, err := runFlakyCLI(t, "o/r", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res flaky.IssuesResult
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if len(res.Issues) != 1 || res.Issues[0].Number != 7 || !reflect.DeepEqual(res.Issues[0].Tests, []string{"TestX/sub"}) {
		t.Errorf("res = %+v", res)
	}
}

func TestFlakyIssuesUsageErrors(t *testing.T) {
	fake := &fakeFlakyGitHub{}
	fake.use(t)
	for _, args := range [][]string{{}, {"a/b", "c/d"}, {"notarepo"}, {"--limit", "x", "o/r"}} {
		_, _, err := runFlakyCLI(t, args...)
		if !errors.Is(err, errUsage) {
			t.Errorf("flaky %v: err = %v, want usage error", args, err)
		}
	}
	if n := fake.requests.Load(); n != 0 {
		t.Errorf("%d requests before validating the repo", n)
	}
}

func TestFlakyIssuesRepoNotFound(t *testing.T) {
	fake := &fakeFlakyGitHub{repoStatus: http.StatusNotFound}
	fake.use(t)
	_, _, err := runFlakyCLI(t, "o/r")
	if err == nil || errors.Is(err, errUsage) || err.Error() != "o/r: repository not found" {
		t.Errorf("err = %v", err)
	}
}

func TestFlakyHelp(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"run", "-h"}} {
		_, errOut, err := runFlakyCLI(t, args...)
		if !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("flaky %v: err = %v, want flag.ErrHelp", args, err)
		}
		if !strings.Contains(errOut, "dibs flaky") {
			t.Errorf("flaky %v help:\n%s", args, errOut)
		}
	}
}

// useFlakyExec replaces flakyExec with one that records its args and writes fixture.
func useFlakyExec(t *testing.T, fixture string, execErr error) *[]string {
	t.Helper()
	var data []byte
	if fixture != "" {
		var err error
		if data, err = os.ReadFile("../../internal/flaky/testdata/" + fixture); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	old := flakyExec
	flakyExec = func(_ context.Context, args []string, w, _ io.Writer) error {
		got = args
		_, _ = w.Write(data)
		return execErr
	}
	t.Cleanup(func() { flakyExec = old })
	return &got
}

func TestFlakyRunSplitsPackagesAndExtra(t *testing.T) {
	got := useFlakyExec(t, "flaky.jsonl", nil)
	_, errOut, err := runFlakyCLI(t, "run", "--count", "3", "./a", "--run", "TestX|TestY", "./b", "--", "-v", "-cpu=1,2")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"test", "-json", "-shuffle=on", "-count=3", "-race", "-run", "TestX|TestY",
		"-timeout", "30m0s", "-v", "-cpu=1,2", "./a", "./b"}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("go args = %q, want %q", *got, want)
	}
	wantLine := "running: go test -json -shuffle=on -count=3 -race -run 'TestX|TestY' -timeout 30m0s -v -cpu=1,2 ./a ./b\n"
	if !strings.HasPrefix(errOut, wantLine) {
		t.Errorf("stderr = %q, want prefix %q", errOut, wantLine)
	}
}

func TestFlakyRunFlags(t *testing.T) {
	got := useFlakyExec(t, "flaky.jsonl", nil)
	if _, _, err := runFlakyCLI(t, "run", "--race=false", "--timeout", "90s", "--count", "0", "./..."); err != nil {
		t.Fatal(err)
	}
	want := []string{"test", "-json", "-shuffle=on", "-count=20", "-timeout", "1m30s", "./..."}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("go args = %q, want %q", *got, want)
	}
}

func TestFlakyRunUsageErrors(t *testing.T) {
	got := useFlakyExec(t, "", nil)
	for _, args := range [][]string{{"run"}, {"run", "--", "-v"}, {"run", "--timeout", "soon", "./..."}, {"run", "--bogus", "./..."}} {
		if _, _, err := runFlakyCLI(t, args...); !errors.Is(err, errUsage) {
			t.Errorf("flaky %v: err = %v, want usage error", args, err)
		}
	}
	if *got != nil {
		t.Errorf("go ran with args %q", *got)
	}
}

func TestFlakyRunReportsFailuresAsProgress(t *testing.T) {
	useFlakyExec(t, "flaky.jsonl", nil)
	_, errOut, err := runFlakyCLI(t, "run", "./...")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(errOut, "FAIL ex/a TestWatch\n"); n != 2 {
		t.Errorf("FAIL TestWatch lines = %d, want 2:\n%s", n, errOut)
	}
	if !strings.Contains(errOut, "FAIL ex/a TestSub/bad\n") {
		t.Errorf("missing subtest progress:\n%s", errOut)
	}
}

func TestFlakyRunTable(t *testing.T) {
	useFlakyExec(t, "flaky.jsonl", nil)
	out, _, err := runFlakyCLI(t, "run", "./...")
	if err != nil {
		t.Fatalf("run: %v (exit code must be 0 when flakes are found)", err)
	}
	lines := strings.Split(out, "\n")
	rows := [][]string{
		{"FLAKY", "TestWatch", "ex/a", "failed", "2/3", "races", "1"},
		{"FLAKY", "TestSub", "ex/a", "failed", "1/3"},
		{"FLAKY", "TestSub/bad", "ex/a", "failed", "1/3"},
		{"BROKEN", "TestBroken", "ex/a", "failed", "3/3"},
	}
	for i, want := range rows {
		if got := strings.Fields(lines[i]); !reflect.DeepEqual(got, want) {
			t.Errorf("row %d = %q, want %q", i, got, want)
		}
	}
	for _, want := range []string{
		"\n--- TestWatch (first failure)\n        watch_test.go:120: timed out waiting for event\n    --- FAIL: TestWatch (0.01s)\n",
		"\n--- TestBroken (first failure)\n",
		"\n21 runs of 7 tests · 3 flaky · 1 broken\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "=== RUN") {
		t.Errorf("=== RUN noise should not be shown:\n%s", out)
	}
	if strings.Contains(out, "package failure") || strings.Contains(out, "PACKAGE") {
		t.Errorf("no package failures expected:\n%s", out)
	}
}

func TestFlakyRunPackageFailures(t *testing.T) {
	useFlakyExec(t, "timeout.jsonl", nil)
	out, _, err := runFlakyCLI(t, "run", "./...")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "PACKAGE ex/slow: timeout\n    panic: test timed out after 1s\n") {
		t.Errorf("out:\n%s", out)
	}
	if !strings.Contains(out, "\n0 runs of 0 tests · 0 flaky · 0 broken · 1 package failure\n") {
		t.Errorf("out:\n%s", out)
	}
	if n := strings.Count(out, "\n    "); n != 14+1 {
		t.Errorf("indented lines = %d, want 15 output lines and the ... marker", n)
	}
	if !strings.Contains(out, "\n    ...\n") {
		t.Errorf("missing truncation marker:\n%s", out)
	}
}

func TestFlakyRunBuildFailure(t *testing.T) {
	useFlakyExec(t, "build.jsonl", nil)
	out, _, err := runFlakyCLI(t, "run", "./...")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "PACKAGE ex/broken: build failed\n    # ex/broken [ex/broken.test]\n    build/b_test.go:3:39: cannot use") ||
		!strings.Contains(out, "1 package failure\n") {
		t.Errorf("out:\n%s", out)
	}
}

func TestFlakyRunPackagePluralAndFailedTail(t *testing.T) {
	var b strings.Builder
	for _, pkg := range []string{"p", "q"} {
		for i := 0; i < 20; i++ {
			fmt.Fprintf(&b, `{"Action":"output","Package":%q,"Output":"l%d\n"}`+"\n", pkg, i)
		}
		fmt.Fprintf(&b, `{"Action":"fail","Package":%q}`+"\n", pkg)
	}
	old := flakyExec
	flakyExec = func(_ context.Context, _ []string, w, _ io.Writer) error {
		_, err := io.WriteString(w, b.String())
		return err
	}
	t.Cleanup(func() { flakyExec = old })
	out, _, err := runFlakyCLI(t, "run", "./...")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "PACKAGE p: failed\n    ...\n    l6\n") || !strings.Contains(out, "    l19\nPACKAGE q: failed") || !strings.Contains(out, "2 package failures\n") {
		t.Errorf("a plain failure shows the tail of its output:\n%s", out)
	}
}

func TestFlakyRunOutputCappedAt15Lines(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"Action":"run","Package":"p","Test":"TestBig"}` + "\n")
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&b, `{"Action":"output","Package":"p","Test":"TestBig","Output":"line %d\n"}`+"\n", i)
	}
	b.WriteString(`{"Action":"fail","Package":"p","Test":"TestBig"}` + "\n")
	old := flakyExec
	flakyExec = func(_ context.Context, _ []string, w, _ io.Writer) error {
		_, err := io.WriteString(w, b.String())
		return err
	}
	t.Cleanup(func() { flakyExec = old })
	out, _, _ := runFlakyCLI(t, "run", "./...")
	if !strings.Contains(out, "    line 13\n    ...\n") || strings.Contains(out, "line 14") {
		t.Errorf("out:\n%s", out)
	}
}

func TestFlakyRunClean(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 3; i++ {
		b.WriteString(`{"Action":"run","Package":"p","Test":"TestA"}` + "\n" + `{"Action":"pass","Package":"p","Test":"TestA"}` + "\n")
	}
	old := flakyExec
	flakyExec = func(_ context.Context, _ []string, w, _ io.Writer) error {
		_, err := io.WriteString(w, b.String())
		return err
	}
	t.Cleanup(func() { flakyExec = old })
	out, _, err := runFlakyCLI(t, "run", "./...")
	if err != nil || out != "clean: no failures in 3 runs of 1 tests.\n" {
		t.Errorf("out = %q err = %v", out, err)
	}
}

func TestFlakyRunJSON(t *testing.T) {
	useFlakyExec(t, "flaky.jsonl", nil)
	out, _, err := runFlakyCLI(t, "run", "--json", "./...")
	if err != nil {
		t.Fatal(err)
	}
	var res flaky.Result
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("bad JSON: %v\n%s", err, out)
	}
	if res.Total != 7 || len(res.Tests) != 4 || res.Packages == nil {
		t.Errorf("res = %+v", res)
	}
}

func TestFlakyRunExecError(t *testing.T) {
	useFlakyExec(t, "", errors.New(`exec: "go": executable file not found in $PATH`))
	_, _, err := runFlakyCLI(t, "run", "./...")
	if err == nil || errors.Is(err, errUsage) || !strings.Contains(err.Error(), "executable file not found") {
		t.Errorf("err = %v, want the exec error (exit 1)", err)
	}
}

func TestFlakyRunCancelled(t *testing.T) {
	useFlakyExec(t, "flaky.jsonl", errors.New("signal: killed"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	err := run(ctx, []string{"flaky", "run", "./..."}, &out, &errOut)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"plain-1.2/x=y,z": "plain-1.2/x=y,z",
		"a|b":             "'a|b'",
		"":                "''",
		"it's":            `'it'\''s'`,
		"two words":       "'two words'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFlakyRunPassesInjectedStderrToExec(t *testing.T) {
	old := flakyExec
	flakyExec = func(_ context.Context, _ []string, _, errW io.Writer) error {
		_, err := io.WriteString(errW, "go: noise\n")
		return err
	}
	t.Cleanup(func() { flakyExec = old })
	_, errOut, err := runFlakyCLI(t, "run", "--json", "./...")
	if err != nil || !strings.Contains(errOut, "go: noise\n") {
		t.Errorf("stderr = %q err = %v, want exec's stderr in the injected writer", errOut, err)
	}
}
