// SPDX-License-Identifier: Apache-2.0

package labels

import (
	"reflect"
	"testing"
	"unicode/utf8"
)

func TestKindOf(t *testing.T) {
	for kind, names := range map[Kind][]string{
		GoodFirst:  {"good first issue", "good-first-issue", "Good First Issue", "status/good_first_issue", "GoodFirstIssue", "good first bug"},
		HelpWanted: {"help wanted", "help-wanted", "Status: Help Wanted", "HelpWanted"},
		Bug:        {"bug", "kind/bug", "type: bug", "C-bug", "🐛 Bug", "kind/regression", "regression"},
		Feature:    {"feature", "kind/feature", "feature request", "enhancement", "type:enhancement"},
		Docs:       {"documentation", "kind/documentation", "docs", "area/docs"},
		Other:      {"", "debug", "sig/node", "not a bug", "no-docs-needed", "docker", "help", "good", "priority/P1", "wanted"},
	} {
		for _, name := range names {
			if got := KindOf(name); got != kind {
				t.Errorf("KindOf(%q) = %d, want %d", name, got, kind)
			}
		}
	}
}

func TestOrder(t *testing.T) {
	in := []string{"sig/node", "docs", "enhancement", "area/a", "kind/bug", "help\nwanted", "good-first-issue"}
	before := append([]string(nil), in...)
	want := []string{"good-first-issue", "help wanted", "kind/bug", "enhancement", "docs", "sig/node", "area/a"}
	if got := Order(in); !reflect.DeepEqual(got, want) {
		t.Errorf("Order = %q, want %q", got, want)
	}
	if !reflect.DeepEqual(in, before) {
		t.Errorf("Order changed its input to %q", in)
	}
}

func TestFit(t *testing.T) {
	three := []string{"good first issue", "bug", "sig/node"}
	for _, tc := range []struct {
		labels []string
		w      int
		want   string
	}{
		{nil, 20, "-"},
		{nil, 0, "-"},
		{[]string{"bug"}, 3, "bug"},
		{[]string{"bug"}, 2, "+1"},
		{three, 31, "good first issue, bug, sig/node"},
		{three, 30, "good first issue, bug +1"},
		{three, 24, "good first issue, bug +1"},
		{three, 23, "good first issue +2"},
		{three, 19, "good first issue +2"},
		{three, 18, "+3"},
	} {
		if got := Text(Fit(tc.labels, tc.w, utf8.RuneCountInString)); got != tc.want {
			t.Errorf("Fit(%q, %d) = %q, want %q", tc.labels, tc.w, got, tc.want)
		}
	}
}
