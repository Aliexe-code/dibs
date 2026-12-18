// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

// gotoInput opens the go-to prompt, types s and presses enter.
func (h *harness) gotoInput(s string) {
	h.t.Helper()
	h.press("g")
	h.typeText(s)
	h.press("enter")
}

func TestGotoAcceptsEveryTargetForm(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		ref   github.IssueRef // set for an issue target
		repo  string          // set for a repo target
	}{
		{"issue URL", "https://github.com/etcd-io/bbolt/issues/1400", github.IssueRef{Repo: "etcd-io/bbolt", Number: 1400}, ""},
		{"issue URL with slash", "https://github.com/etcd-io/bbolt/issues/1400/", github.IssueRef{Repo: "etcd-io/bbolt", Number: 1400}, ""},
		{"PR URL", "https://github.com/etcd-io/bbolt/pull/1400", github.IssueRef{Repo: "etcd-io/bbolt", Number: 1400}, ""},
		{"short issue ref", "etcd-io/bbolt#1400", github.IssueRef{Repo: "etcd-io/bbolt", Number: 1400}, ""},
		{"short issue ref with slash", "etcd-io/bbolt#1400/", github.IssueRef{Repo: "etcd-io/bbolt", Number: 1400}, ""},
		{"trimmed issue ref", "  etcd-io/bbolt#1400  ", github.IssueRef{Repo: "etcd-io/bbolt", Number: 1400}, ""},
		{"repo URL", "https://github.com/etcd-io/bbolt", github.IssueRef{}, "etcd-io/bbolt"},
		{"repo URL with slash", "https://github.com/etcd-io/bbolt/", github.IssueRef{}, "etcd-io/bbolt"},
		{"repo URL with .git", "https://github.com/etcd-io/bbolt.git", github.IssueRef{}, "etcd-io/bbolt"},
		{"repo URL with .git and slash", "https://github.com/etcd-io/bbolt.git/", github.IssueRef{}, "etcd-io/bbolt"},
		{"short repo", "etcd-io/bbolt", github.IssueRef{}, "etcd-io/bbolt"},
		{"short repo with slash", "etcd-io/bbolt/", github.IssueRef{}, "etcd-io/bbolt"},
		{"short repo with .git", "etcd-io/bbolt.git", github.IssueRef{}, "etcd-io/bbolt"},
		{"trimmed repo", "  etcd-io/bbolt  ", github.IssueRef{}, "etcd-io/bbolt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakes{}
			h := newTestModel(t, f.all(), findOpts)
			h.gotoInput(tc.input)
			if h.prompt() != nil {
				t.Fatalf("the prompt stayed open after a valid target")
			}
			if tc.repo != "" {
				if got := f.rulesRepos(); len(got) != 1 || got[0] != tc.repo {
					t.Fatalf("Rules calls = %v, want [%s]", got, tc.repo)
				}
				if got := f.checks(); len(got) != 0 {
					t.Errorf("Check calls = %v for a repo target", got)
				}
				h.contains("Rules › "+tc.repo, "REQUIRED", "dco")
				return
			}
			if got := f.checks(); len(got) != 1 || got[0] != tc.ref {
				t.Fatalf("Check calls = %v, want [%v]", got, tc.ref)
			}
			if got := f.rulesRepos(); len(got) != 0 {
				t.Errorf("Rules calls = %v for an issue target", got)
			}
			h.contains("Go to › "+tc.ref.String(), "STALE-CLAIM", "Claims (1)", "Recent comments")
		})
	}
}

func TestGotoFromAnyTabOrViewCancelsWithEsc(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{"My PRs list", nil},
		{"Find list", []string{"2"}},
		{"Review requests list", []string{"3"}},
		{"PR detail", []string{"enter"}},
		{"issue detail", []string{"2", "enter"}},
		{"rules view", []string{"2", "r"}},
		{"health view", []string{"3", "h"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestModel(t, (&fakes{}).all(), findOpts)
			h.press(tc.keys...)
			before := h.view()
			h.press("g")
			if h.prompt() == nil || h.prompt().kind != promptGoto {
				t.Fatalf("g did not open the go-to prompt: %+v", h.prompt())
			}
			h.contains("go to")
			h.typeText("etcd-io/bbolt")
			h.press("esc")
			if h.prompt() != nil {
				t.Fatal("esc did not close the prompt")
			}
			if got := h.view(); got != before {
				t.Errorf("view changed after cancelling the prompt:\n%s\nwas:\n%s", got, before)
			}
		})
	}
}

func TestGotoBadInputKeepsTextInline(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("g")
	h.typeText("  not a target  ")
	h.press("enter")
	if h.prompt() == nil {
		t.Fatal("the prompt closed on bad input")
	}
	if got := h.prompt().input.Value(); got != "  not a target  " {
		t.Errorf("input = %q, want the text kept", got)
	}
	h.contains("cannot go to", "want a GitHub issue or PR URL", "owner/repo#123")
	if len(f.checks()) != 0 || len(f.rulesRepos()) != 0 {
		t.Error("bad input called Check or Rules")
	}
	h.typeText("more") // the prompt still takes keys after the error
	if got := h.prompt().input.Value(); got != "  not a target  more" {
		t.Errorf("input after typing = %q", got)
	}
	h.press("esc")
	h.press("g", "enter")
	h.contains("type an issue or repo")
}

func TestGotoPasteFullURL(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("g")
	const url = "https://github.com/etcd-io/bbolt/issues/1400"
	h.send(tea.PasteMsg{Content: url})
	if got := h.prompt().input.Value(); got != url {
		t.Fatalf("pasted input = %q, want %q", got, url)
	}
	h.press("enter")
	h.contains("Go to › etcd-io/bbolt#1400", "STALE-CLAIM")
}

func TestGotoHistoryRecallAndLimit(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	// Open three targets; history keeps the newest first and normalizes them.
	h.gotoInput("https://github.com/one/a/issues/1")
	h.press("esc")
	h.gotoInput("two/b/")
	h.press("esc")
	h.gotoInput("three/c#3")
	h.press("esc")
	m := h.m.(*model)
	want := []string{"three/c#3", "two/b", "one/a#1"}
	if got := m.targetHistory; strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("history = %v, want %v", got, want)
	}
	h.press("g")
	h.contains("Recent", "three/c#3", "two/b", "one/a#1")
	h.press("up")
	if got := h.prompt().input.Value(); got != "three/c#3" {
		t.Errorf("first up = %q", got)
	}
	h.contains("> three/c#3")
	h.press("up", "up", "up")
	if got := h.prompt().input.Value(); got != "one/a#1" {
		t.Errorf("up to the oldest = %q", got)
	}
	h.press("down", "down", "down")
	if got := h.prompt().input.Value(); got != "" {
		t.Errorf("down past the newest = %q, want the stashed input", got)
	}

	// What was typed before recalling comes back when walking down past the newest.
	h.typeText("draft")
	h.press("up")
	if got := h.prompt().input.Value(); got != "three/c#3" {
		t.Errorf("up after typing = %q", got)
	}
	h.press("down")
	if got := h.prompt().input.Value(); got != "draft" {
		t.Errorf("down back to the draft = %q", got)
	}

	// Only the last 10 targets are remembered, and duplicates move to the front.
	h.press("esc")
	for i := range 12 {
		h.gotoInput(fmt.Sprintf("o/r%d", i))
		h.press("esc")
	}
	if len(m.targetHistory) != maxTargets {
		t.Fatalf("history length = %d, want %d", len(m.targetHistory), maxTargets)
	}
	if m.targetHistory[0] != "o/r11" || m.targetHistory[9] != "o/r2" {
		t.Errorf("history = %v, want o/r11 down to o/r2", m.targetHistory)
	}
	h.gotoInput("o/r5") // already in the history: it moves to the front
	h.press("esc")
	if len(m.targetHistory) != maxTargets || m.targetHistory[0] != "o/r5" {
		t.Errorf("history after a duplicate = %v", m.targetHistory)
	}
	if n := strings.Count(strings.Join(m.targetHistory, ","), "o/r5"); n != 1 {
		t.Errorf("duplicate count = %d, want 1 in %v", n, m.targetHistory)
	}
}

func TestGotoEscFromOpenedViewReturnsToPreviousContext(t *testing.T) {
	h := newTestModel(t, (&fakes{}).all(), findOpts)
	h.press("2", "enter") // a Find issue detail
	detail := h.view()
	h.press("g")
	h.typeText("https://github.com/prometheus/prometheus")
	h.press("enter")
	h.contains("Rules › prometheus/prometheus", "REQUIRED")
	h.press("h") // h switches the opened repo view to health
	h.contains("Health › prometheus/prometheus", "87 / 100")
	if h.quit {
		t.Fatal("h quit")
	}
	h.press("esc") // back to the rules below health
	h.contains("Rules › prometheus/prometheus")
	h.lacks("Health › prometheus/prometheus")
	h.press("esc") // back to the issue detail we left
	if got := h.view(); got != detail {
		t.Errorf("esc did not return to the issue detail:\n%s\nwant:\n%s", got, detail)
	}
	h.press("esc") // and then to the Find list
	h.contains("etcd-io/bbolt#1400", "STALE-CLAIM")
	if h.quit {
		t.Fatal("esc quit")
	}
}

func TestGotoReusesRepoCaches(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.gotoInput("etcd-io/bbolt")
	h.press("esc")
	h.gotoInput("https://github.com/etcd-io/bbolt/")
	if got := f.rulesRepos(); len(got) != 1 {
		t.Errorf("Rules calls = %v, want the cached report reused", got)
	}
	h.press("h")
	if got := f.healthRepos(); len(got) != 1 || got[0] != "etcd-io/bbolt" {
		t.Errorf("Health calls = %v", got)
	}
	h.press("esc")
	h.gotoInput("etcd-io/bbolt")
	h.press("esc", "g")
	h.typeText("etcd-io/bbolt")
	h.press("enter", "h")
	if got := f.healthRepos(); len(got) != 1 {
		t.Errorf("Health calls after reopening = %v, want 1", got)
	}
}

func TestGotoIssueLoadingErrorAndRetry(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.all(), findOpts)
	h.press("g")
	h.typeText("etcd-io/bbolt#1400")
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(keyMsg("enter")) // hold the load: it is still in flight
	held := h.collect(cmd)
	h.contains("Go to › etcd-io/bbolt#1400", "Loading etcd-io/bbolt#1400")
	for _, msg := range held {
		h.send(msg)
	}
	h.contains("Go to › etcd-io/bbolt#1400", "STALE-CLAIM", "Claims (1)")
	h.lacks("Loading etcd-io/bbolt#1400")

	// A failed first load shows the error and R retries it.
	fails := &fakes{checkFn: func(call int, ref github.IssueRef) (check.Report, error) {
		if call == 1 {
			return check.Report{}, errBoom
		}
		r := sampleIssue()
		r.Repo, r.Number, r.URL = ref.Repo, ref.Number, "https://github.com/"+ref.Repo+"/issues/12"
		return r, nil
	}}
	h = newTestModel(t, fails.all(), findOpts)
	h.gotoInput("etcd-io/bbolt#12")
	h.contains("Go to › etcd-io/bbolt#12", "Could not load", "boom: GitHub returned 500", "press R to retry")
	if got := h.m.(*model).status; !strings.Contains(got, "could not load etcd-io/bbolt#12") {
		t.Errorf("status = %q, want a could-not-load message", got)
	}
	h.press("R")
	h.contains("Go to › etcd-io/bbolt#12", "STALE-CLAIM", "Claims (1)")
	h.lacks("Could not load")
}

func TestGotoUnavailableSourcesKeepThePromptOpen(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		nilIt string
		want  string
	}{
		{"no Check", "etcd-io/bbolt#12", "check", "checking issues is not available"},
		{"no Rules", "etcd-io/bbolt", "rules", "rules are not available"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := (&fakes{}).all()
			if tc.nilIt == "check" {
				src.Check = nil
			} else {
				src.Rules = nil
			}
			h := newTestModel(t, src, findOpts)
			h.gotoInput(tc.input)
			if h.prompt() == nil {
				t.Fatal("the prompt closed")
			}
			h.contains(tc.want)
			if got := h.prompt().input.Value(); got != tc.input {
				t.Errorf("input = %q, want it kept", got)
			}
			if n := len(h.m.(*model).targetHistory); n != 0 {
				t.Errorf("history length = %d, want nothing remembered", n)
			}
			if n := len(h.m.(*model).stack); n != 0 {
				t.Errorf("stack length = %d, want no view pushed", n)
			}
		})
	}
}

func TestGotoHelpAndPromptHelp(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
	}{
		{"My PRs list", nil},
		{"Find list", []string{"2"}},
		{"Review requests list", []string{"3"}},
		{"PR detail", []string{"enter"}},
		{"issue detail", []string{"2", "enter"}},
		{"rules view", []string{"2", "r"}},
		{"health view", []string{"3", "h"}},
		{"idle Find", nil}, // handled separately below
	} {
		if tc.name == "idle Find" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			h := newTestModel(t, (&fakes{}).all(), findOpts)
			h.press(tc.keys...)
			h.contains("g go to")
		})
	}
	h := newTestModel(t, (&fakes{}).sources(), Options{User: "alice"})
	h.press("2")
	h.contains("g go to", "1-3 switch tab")

	h = newTestModel(t, (&fakes{}).all(), findOpts)
	h.press("g")
	h.contains("go to", "enter go", "esc cancel")
	h.lacks("recall", "pick")
	h.typeText("etcd-io/bbolt")
	h.press("enter")
	h.press("esc", "g")
	h.contains("enter go", "esc cancel", "↑/↓ recall")
	h.press("esc")
}
