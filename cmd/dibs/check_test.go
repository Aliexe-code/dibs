// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
)

func TestPrintCheckShowsCommitsAndCommentClaims(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	r := check.Report{
		Repo: "o/r", Number: 7, Title: "Panic", URL: "https://github.com/o/r/issues/7", State: "open",
		Created: now.AddDate(0, 0, -9), LastActivity: now.AddDate(0, 0, -1),
		Verdict: check.HasCommit, Advice: "Read the commit.",
		Commits: []check.LinkedCommit{{SHA: "0123456789abcdef", Actor: "dev", At: now.AddDate(0, 0, -3), URL: "https://github.com/o/r/commit/0123456789abcdef"}},
		Claims:  []check.Claim{{User: "bob", Via: "comment", Since: now.AddDate(0, 0, -5), LastActivity: now.AddDate(0, 0, -5)}},
	}
	var out bytes.Buffer
	printCheck(&out, r, now, false)
	s := out.String()
	for _, want := range []string{
		"Commits (1)", "0123456  dev  3d ago  https://github.com/o/r/commit/0123456789abcdef",
		"bob  via comment", "comment only",
		"VERDICT  HAS-COMMIT",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("output lacks %q:\n%s", want, s)
		}
	}
	if verdictColor(check.HasCommit) != "31" || verdictColor(check.Free) != "32" || verdictColor(check.MaybeFixed) != "33" {
		t.Error("verdict colours changed")
	}
}
