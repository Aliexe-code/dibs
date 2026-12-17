// SPDX-License-Identifier: Apache-2.0

// Tests for dibs rules argument handling and output.
package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/rules"
)

// fakeRulesCLI serves the GitHub endpoints dibs rules needs.
type fakeRulesCLI struct {
	repoStatus int
	contents   map[string]string
	commits    []github.Commit
	pulls      []github.PullRequest
	checkRuns  map[string][]string
	requests   atomic.Int32
}

func (f *fakeRulesCLI) use(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		p := r.URL.Path
		reply := func(v any) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v)
		}
		switch {
		case p == "/repos/o/r":
			if f.repoStatus != 0 {
				http.Error(w, `{"message":"Not Found"}`, f.repoStatus)
				return
			}
			reply(map[string]any{"full_name": "o/r"})
		case strings.HasPrefix(p, "/repos/o/r/contents/"):
			content, ok := f.contents[strings.TrimPrefix(p, "/repos/o/r/contents/")]
			if !ok {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			reply(map[string]string{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(content))})
		case p == "/repos/o/r/commits":
			reply(append([]github.Commit{}, f.commits...))
		case p == "/repos/o/r/pulls":
			reply(append([]github.PullRequest{}, f.pulls...))
		case strings.HasSuffix(p, "/check-runs"):
			sha := strings.TrimSuffix(strings.TrimPrefix(p, "/repos/o/r/commits/"), "/check-runs")
			runs := []map[string]string{}
			for _, n := range f.checkRuns[sha] {
				runs = append(runs, map[string]string{"name": n})
			}
			reply(map[string]any{"check_runs": runs})
		case strings.HasSuffix(p, "/status"):
			reply(map[string]any{"statuses": []any{}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := github.New("")
	client.BaseURL = srv.URL
	client.MaxRetries = 0
	old := findNewClient
	findNewClient = func() *github.Client { return client }
	t.Cleanup(func() { findNewClient = old })
}

func rulesCommit(msg string) github.Commit {
	c := github.Commit{SHA: "c"}
	c.Commit.Message = msg
	return c
}

func rulesPull(n int, sha string) github.PullRequest {
	at := time.Now()
	pr := github.PullRequest{Number: n, MergedAt: &at}
	pr.Head.SHA = sha
	return pr
}

// rulesTableFake yields a required DCO rule (check + commits), a required
// prow rule, and a likely area-prefix commit-style rule.
func rulesTableFake() *fakeRulesCLI {
	var commits []github.Commit
	for i := 0; i < 10; i++ {
		commits = append(commits, rulesCommit("server: fix x\n\nSigned-off-by: A <a@x>"))
	}
	return &fakeRulesCLI{
		contents:  map[string]string{"CONTRIBUTING.md": "hello", ".prow.yaml": ""},
		commits:   commits,
		pulls:     []github.PullRequest{rulesPull(1, "s1"), rulesPull(2, "s2")},
		checkRuns: map[string][]string{"s1": {"DCO"}, "s2": {"DCO"}},
	}
}

func TestRunRulesUsageErrors(t *testing.T) {
	f := &fakeRulesCLI{}
	f.use(t)
	for _, args := range [][]string{
		{"rules"},
		{"rules", "o/r", "extra"},
		{"rules", "not-a-repo"},
		{"rules", "--bogus", "o/r"},
	} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want errUsage", args, err)
		}
		if !strings.Contains(errOut.String(), "dibs rules") {
			t.Errorf("run(%q) stderr lacks usage:\n%s", args, errOut.String())
		}
	}
	if n := f.requests.Load(); n != 0 {
		t.Errorf("%d requests made for usage errors, want 0", n)
	}
}

func TestRunRulesHelp(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"rules", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("run(rules -h) = %v, want flag.ErrHelp", err)
	}
	for _, want := range []string{"dibs rules", "REQUIRED", "LIKELY", "prs", "json"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("rules -h output missing %q:\n%s", want, errOut.String())
		}
	}
}

func TestRunRulesTableOutput(t *testing.T) {
	rulesTableFake().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"rules", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(rules): %v (stderr: %s)", err, errOut.String())
	}
	want := `o/r  ·  read first: CONTRIBUTING.md

REQUIRED
  dco           Sign off every commit (DCO)
                do: git commit -s; fix old commits with git rebase --signoff <base>
                evidence: check "DCO" on 2/2 recent merged PRs; 10/10 recent commits signed off
  prow          Prow-managed merges
                do: claim issues with /assign; PRs merge after /lgtm and /approve from OWNERS; first-time contributors need /ok-to-test; use /retest for flaky CI
                evidence: .prow.yaml
LIKELY
  commit-style  Prefix the subject with the area, e.g. "server: fix nil lease"
                do: start the commit subject with the package or area you changed, then a colon: server: fix nil lease
                evidence: 10/10 recent commit subjects start with an area prefix
`
	if out.String() != want {
		t.Errorf("output mismatch.\ngot:\n%s\nwant:\n%s", out.String(), want)
	}
}

func TestRunRulesOmitsEmptySectionAndHeaderWithoutContributing(t *testing.T) {
	(&fakeRulesCLI{contents: map[string]string{".prow.yaml": ""}}).use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"rules", "https://github.com/o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(rules): %v", err)
	}
	s := out.String()
	if !strings.HasPrefix(s, "o/r\n\nREQUIRED\n") {
		t.Errorf("output should start with a bare repo header:\n%s", s)
	}
	if strings.Contains(s, "LIKELY") || strings.Contains(s, "read first") {
		t.Errorf("output has an empty section or a contributing hint:\n%s", s)
	}
}

func TestRunRulesNoRules(t *testing.T) {
	(&fakeRulesCLI{}).use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"rules", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(rules): %v", err)
	}
	want := "o/r\n\nNo contribution rules detected. Read the README and recent merged PRs.\n"
	if out.String() != want {
		t.Errorf("output = %q, want %q", out.String(), want)
	}
}

func TestRunRulesJSON(t *testing.T) {
	rulesTableFake().use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"rules", "--json", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(rules --json): %v", err)
	}
	if !strings.Contains(out.String(), "\n  \"repo\": \"o/r\"") {
		t.Errorf("JSON is not indented:\n%s", out.String())
	}
	var rep rules.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Repo != "o/r" || rep.Contributing != "CONTRIBUTING.md" || len(rep.Rules) != 3 || rep.Rules[0].ID != "dco" {
		t.Errorf("report = %+v", rep)
	}
}

func TestRunRulesPRsFlagAndNotes(t *testing.T) {
	f := rulesTableFake()
	f.contents = map[string]string{}
	f.use(t)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"rules", "--prs", "1", "o/r"}, &out, &errOut); err != nil {
		t.Fatalf("run(rules --prs 1): %v", err)
	}
	if !strings.Contains(out.String(), `check "DCO" on 1/1 recent merged PRs`) {
		t.Errorf("--prs 1 not honoured:\n%s", out.String())
	}
}

func TestPrintRulesNotes(t *testing.T) {
	var buf bytes.Buffer
	printRules(&buf, rules.Report{Repo: "o/r", Notes: []string{"2 file lookups failed", "x"}})
	want := "o/r\n\nNo contribution rules detected. Read the README and recent merged PRs.\n\nnote: 2 file lookups failed\nnote: x\n"
	if buf.String() != want {
		t.Errorf("output = %q, want %q", buf.String(), want)
	}
}

func TestRunRulesRepoNotFound(t *testing.T) {
	(&fakeRulesCLI{repoStatus: http.StatusNotFound}).use(t)
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"rules", "o/r"}, &out, &errOut)
	if err == nil || errors.Is(err, errUsage) || err.Error() != "o/r: repository not found" {
		t.Fatalf("err = %v, want plain 'o/r: repository not found'", err)
	}
}

func TestUsageListsRules(t *testing.T) {
	if !strings.Contains(usage, "rules") {
		t.Error("main usage should list the rules command")
	}
}
