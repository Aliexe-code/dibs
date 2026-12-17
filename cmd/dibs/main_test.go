// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"io"
	"slices"
	"strings"
	"testing"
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
	for _, args := range [][]string{nil, {"nope"}, {"health"}, {"check"}, {"health", "--bogus"}} {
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
