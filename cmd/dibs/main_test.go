// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Aliexe-code/dibs/internal/github"
)

func TestParseFlagsInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	days := fs.Int("days", 90, "")
	pos, err := parseFlags(fs, []string{"a/b", "--json", "c/d", "-days", "30", "e/f"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(pos, []string{"a/b", "c/d", "e/f"}) || !*asJSON || *days != 30 {
		t.Fatalf("pos=%v json=%v days=%d", pos, *asJSON, *days)
	}
}

func TestRunUsageErrors(t *testing.T) {
	for _, args := range [][]string{nil, {"nope"}, {"health"}, {"check"}, {"health", "--bogus"}, {"upgrade", "extra"}} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want usage error", args, err)
		}
	}
}

func TestRunHelpAndVersion(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"health", "-h"}, &out, &errOut); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("health -h = %v, want flag.ErrHelp", err)
	}
	if !strings.Contains(errOut.String(), "1ST REPLY") {
		t.Error("health -h should explain the columns")
	}
	out.Reset()
	if err := run(context.Background(), []string{"version"}, &out, &errOut); err != nil || !strings.HasPrefix(out.String(), "dibs ") {
		t.Errorf("version: %q, %v", out.String(), err)
	}
}

func TestRunRejectsBadInputBeforeNetwork(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"check", "not-a-ref"}, &out, &errOut); err == nil {
		t.Error("check with a bad reference should fail")
	}
	if err := run(context.Background(), []string{"health", "bbolt"}, &out, &errOut); err == nil {
		t.Error("health with a bad repo name should fail")
	}
}

func TestStripGlobalFlags(t *testing.T) {
	tests := []struct {
		in               []string
		want             []string
		noCache, refresh bool
	}{
		{[]string{"health", "a/b"}, []string{"health", "a/b"}, false, false},
		{[]string{"--no-cache", "health", "a/b"}, []string{"health", "a/b"}, true, false},
		{[]string{"health", "a/b", "--refresh"}, []string{"health", "a/b"}, false, true},
		{[]string{"-refresh", "rules", "-no-cache", "a/b"}, []string{"rules", "a/b"}, true, true},
		{[]string{"flaky", "run", "./...", "--", "-refresh", "--no-cache"}, []string{"flaky", "run", "./...", "--", "-refresh", "--no-cache"}, false, false},
		{[]string{"--refresh", "flaky", "run", "--", "-no-cache"}, []string{"flaky", "run", "--", "-no-cache"}, false, true},
		{nil, []string{}, false, false},
	}
	for _, tc := range tests {
		got, noCache, refresh := stripGlobalFlags(tc.in)
		if !slices.Equal(got, tc.want) || noCache != tc.noCache || refresh != tc.refresh {
			t.Errorf("stripGlobalFlags(%q) = %q %v %v, want %q %v %v", tc.in, got, noCache, refresh, tc.want, tc.noCache, tc.refresh)
		}
	}
}

func TestRunGlobalFlagsAreNotPositional(t *testing.T) {
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"--no-cache", "--refresh"}, &out, &errOut); !errors.Is(err, errUsage) {
		t.Errorf("only global flags = %v, want usage error", err)
	}
	if err := run(context.Background(), []string{"check", "--refresh", "not-a-ref"}, &out, &errOut); err == nil || errors.Is(err, errUsage) {
		t.Errorf("check --refresh not-a-ref = %v, want a reference error", err)
	}
}

func TestUsageListsCacheAndGlobalFlags(t *testing.T) {
	for _, want := range []string{"cache  info|clear", "--refresh", "--no-cache"} {
		if !strings.Contains(usage, want) {
			t.Errorf("usage lacks %q", want)
		}
	}
}

// recordingCache counts how often the client consults it.
type recordingCache struct {
	mu    sync.Mutex
	calls int
}

func (r *recordingCache) Lookup(string, string) (github.CachedResponse, bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return github.CachedResponse{}, false, false
}

func (r *recordingCache) Store(string, string, github.CachedResponse) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
}

func TestApplyGlobalFlagsMarksContext(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("ETag", `"e"`)
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	get := func(args ...string) (calls int, refreshing bool, rest []string) {
		ctx, rest := applyGlobalFlags(context.Background(), args)
		rc := &recordingCache{}
		c := github.New("")
		c.BaseURL = srv.URL
		c.Cache = rc
		if err := c.Get(ctx, "repos/a/b/issues/1", nil, nil); err != nil {
			t.Fatal(err)
		}
		return rc.calls, github.Refreshing(ctx), rest
	}
	if calls, refreshing, rest := get("check", "a/b#1"); calls == 0 || refreshing || len(rest) != 2 {
		t.Errorf("no flags: cache calls %d, refreshing %v, rest %q", calls, refreshing, rest)
	}
	if calls, _, rest := get("--no-cache", "check", "a/b#1"); calls != 0 || len(rest) != 2 {
		t.Errorf("--no-cache: cache calls %d, want 0; rest %q", calls, rest)
	}
	if _, refreshing, _ := get("check", "--refresh", "a/b#1"); !refreshing {
		t.Error("--refresh did not mark the context")
	}
}
