// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"strings"
	"testing"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/tui"
)

func TestTUIRefusesNonTerminal(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(context.Background(), []string{"tui"}, &out, &errOut)
	if !errors.Is(err, errReported) {
		t.Fatalf("err = %v, want errReported (exit 1)", err)
	}
	if got := strings.TrimSpace(errOut.String()); got != "dibs tui needs an interactive terminal" {
		t.Errorf("stderr = %q", got)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
}

func TestTUIFlags(t *testing.T) {
	old, oldRun := tuiIsInteractive, tuiRun
	t.Cleanup(func() { tuiIsInteractive, tuiRun = old, oldRun })
	tuiIsInteractive = func(io.Writer) bool { return true }
	var gotSrc tui.Sources
	var gotOpts tui.Options
	tuiRun = func(_ context.Context, src tui.Sources, opts tui.Options) error {
		gotSrc, gotOpts = src, opts
		return nil
	}
	(&fakeMineGitHub{}).use(t)

	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"tui", "--user", "alice"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if gotOpts.User != "alice" {
		t.Errorf("User = %q", gotOpts.User)
	}
	if gotSrc.Mine == nil || gotSrc.OpenURL == nil || gotSrc.Now == nil {
		t.Errorf("Mine, OpenURL and Now must be wired: %+v", gotSrc)
	}
	if gotSrc.Find != nil || gotSrc.Check != nil || gotSrc.Rules != nil || gotSrc.Health != nil {
		t.Error("Find, Check, Rules and Health are not wired in slice 1")
	}

	for _, args := range [][]string{{"tui", "extra"}, {"tui", "--nope"}} {
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("%v: err = %v, want errUsage", args, err)
		}
	}
	if err := run(context.Background(), []string{"tui", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h: err = %v, want flag.ErrHelp", err)
	}
	if !strings.Contains(errOut.String(), "Usage: dibs tui") {
		t.Errorf("no usage printed:\n%s", errOut.String())
	}
}

func TestTUIMineSourceCallsThroughClientHook(t *testing.T) {
	fake := &fakeMineGitHub{
		own:   []github.Issue{mineIssue("etcd-io/bbolt", 1, "fix a thing", "alice", 0)},
		asked: []github.Issue{mineIssue("etcd-io/etcd", 7, "review me", "bob", 0)},
	}
	fake.use(t)
	src := tuiSources("alice")
	rep, err := src.Mine(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rep.User != "alice" || len(rep.Mine) != 1 || rep.Mine[0].Number != 1 {
		t.Errorf("Mine = %+v", rep)
	}
	if len(rep.ReviewRequested) != 1 || rep.ReviewRequested[0].Author != "bob" {
		t.Errorf("ReviewRequested = %+v", rep.ReviewRequested)
	}
}

func TestOpenURLRejectsNonHTTP(t *testing.T) {
	for _, u := range []string{"--help", "file:///etc/passwd", "javascript:alert(1)", ""} {
		if err := openURL(u); err == nil {
			t.Errorf("openURL(%q) = nil, want an error", u)
		}
	}
}

func TestMainUsageListsTUI(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"help"}, &out, &out); err != nil || !strings.Contains(out.String(), "tui    [flags]") {
		t.Errorf("usage lacks tui: %v\n%s", err, out.String())
	}
}
