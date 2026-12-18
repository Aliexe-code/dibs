// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/find"
)

func TestSplitArgs(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     []string
		err      string
	}{
		{"empty", "", nil, ""},
		{"only spaces", "   \t ", nil, ""},
		{"plain", "a b c", []string{"a", "b", "c"}, ""},
		{"multiple spaces", "  a    b  ", []string{"a", "b"}, ""},
		{"single quotes", `--label 'good first issue'`, []string{"--label", "good first issue"}, ""},
		{"single quotes are literal", `'a\b "c"'`, []string{`a\b "c"`}, ""},
		{"double quotes", `--label "good first issue"`, []string{"--label", "good first issue"}, ""},
		{"double quote escapes", `"a \"b\" \\ c"`, []string{`a "b" \ c`}, ""},
		{"other backslash in double quotes is literal", `"a\nb"`, []string{`a\nb`}, ""},
		{"backslash escape", `a\ b c\"d`, []string{"a b", `c"d`}, ""},
		{"quotes inside a word", `--text="a b"`, []string{"--text=a b"}, ""},
		{"empty quoted argument", `a "" b`, []string{"a", "", "b"}, ""},
		{"trailing backslash is literal", `a\`, []string{`a\`}, ""},
		{"unterminated single", `a 'b c`, nil, `unterminated ' quote`},
		{"unterminated double", `a "b c`, nil, `unterminated " quote`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := splitArgs(tc.in)
			if tc.err != "" {
				if err == nil || err.Error() != tc.err {
					t.Fatalf("err = %v, want %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("splitArgs(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestParseQueryLine(t *testing.T) {
	q, err := parseQueryLine(`org:etcd-io --label "good first issue" prometheus/prometheus --label 'help wanted' --days 14 --text lease --stale-days 30 --free-only --limit 5`, 20) // --free-only is a no-op
	if err != nil {
		t.Fatal(err)
	}
	want := find.Query{
		Scopes: []string{"org:etcd-io", "prometheus/prometheus"}, Labels: []string{"good first issue", "help wanted"},
		Text: "lease", Days: 14, Limit: 5, StaleAfter: 30 * 24 * time.Hour,
	}
	if !reflect.DeepEqual(q, want) {
		t.Errorf("query = %+v, want %+v", q, want)
	}
}

func TestParseQueryLineNormalizesPastedURLs(t *testing.T) {
	q, err := parseQueryLine("https://github.com/etcd-io/bbolt github.com/etcd-io/raft.git https://github.com/kubernetes", 20)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"etcd-io/bbolt", "etcd-io/raft", "kubernetes"}; !reflect.DeepEqual(q.Scopes, want) {
		t.Errorf("scopes = %q, want %q", q.Scopes, want)
	}
}

func TestParseQueryLineDefaults(t *testing.T) {
	q, err := parseQueryLine("org:etcd-io", 7)
	if err != nil {
		t.Fatal(err)
	}
	if q.Limit != 7 || q.StaleAfter != defaultStaleDays*24*time.Hour || q.Want != nil || q.Labels != nil {
		t.Errorf("defaults = %+v", q)
	}
}

func TestParseQueryLineErrors(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"org:x --nope", "flag provided but not defined: -nope"},
		{"", "give at least one scope, for example org:etcd-io"},
		{"--days 3", "give at least one scope, for example org:etcd-io"},
		{"org:x --stale-days 0", "--stale-days must be more than 0"},
		{"org:x --limit 0", "--limit must be more than 0"},
		{"org:x --label", "flag needs an argument: -label"},
		{`org:x --label "a`, `unterminated " quote`},
		{"org:x -h", "type what you would type after dibs find"},
		{"org:x --help", "type what you would type after dibs find"},
	} {
		_, err := parseQueryLine(tc.line, 20)
		if err == nil || err.Error() != tc.want {
			t.Errorf("parseQueryLine(%q) error = %v, want %q", tc.line, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "\n") {
			t.Errorf("error for %q spans lines: %q", tc.line, err)
		}
	}
}

func TestParseQueryLineKeepsHelpErrorDistinct(t *testing.T) {
	_, err := parseQueryLine("-h", 20)
	if err == nil || err == flag.ErrHelp {
		t.Errorf("err = %v, want a plain message, not flag.ErrHelp", err)
	}
}

func TestFormatQueryLine(t *testing.T) {
	q := find.Query{Scopes: []string{"org:etcd-io"}, Labels: []string{"good first issue"}, Days: 30, StaleAfter: defaultStaleDays * 24 * time.Hour}
	if got, want := formatQueryLine(q), `org:etcd-io --label "good first issue" --days 30`; got != want {
		t.Errorf("formatQueryLine = %q, want %q", got, want)
	}
}

func TestFormatQueryLineRoundTrips(t *testing.T) {
	day := 24 * time.Hour
	for _, q := range []find.Query{
		{Scopes: []string{"a/b"}, Limit: 20, StaleAfter: 21 * day},
		{Scopes: []string{"org:x", "y/z"}, Labels: []string{"good first issue", "bug"}, Text: `say "hi" \ there`, Days: 3, Limit: 9, StaleAfter: 5 * day},
		{Scopes: []string{"a/b"}, Labels: []string{"it's"}, Text: "x", Limit: 1, StaleAfter: 21 * day},
		{Scopes: []string{"a/b"}, Labels: []string{""}, Limit: 1, StaleAfter: 21 * day},
	} {
		line := formatQueryLine(q)
		got, err := parseQueryLine(line, q.Limit)
		if err != nil {
			t.Fatalf("%q: %v", line, err)
		}
		if !reflect.DeepEqual(got, q) {
			t.Errorf("%q round-tripped to %+v, want %+v", line, got, q)
		}
	}
}
