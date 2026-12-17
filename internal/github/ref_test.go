// SPDX-License-Identifier: Apache-2.0

package github

import "testing"

func TestParseIssueRef(t *testing.T) {
	ok := []struct {
		args []string
		want IssueRef
	}{
		{[]string{"https://github.com/etcd-io/bbolt/issues/1374"}, IssueRef{"etcd-io/bbolt", 1374}},
		{[]string{"https://github.com/etcd-io/bbolt/issues/1374#issuecomment-1"}, IssueRef{"etcd-io/bbolt", 1374}},
		{[]string{"github.com/etcd-io/bbolt/pull/1344"}, IssueRef{"etcd-io/bbolt", 1344}},
		{[]string{"etcd-io/bbolt#1374"}, IssueRef{"etcd-io/bbolt", 1374}},
		{[]string{"etcd-io/bbolt", "1374"}, IssueRef{"etcd-io/bbolt", 1374}},
		{[]string{"etcd-io/bbolt", "#1374"}, IssueRef{"etcd-io/bbolt", 1374}},
		{[]string{"kubernetes-sigs/controller-runtime#1"}, IssueRef{"kubernetes-sigs/controller-runtime", 1}},
	}
	for _, tt := range ok {
		got, err := ParseIssueRef(tt.args)
		if err != nil || got != tt.want {
			t.Errorf("ParseIssueRef(%q) = %v, %v; want %v", tt.args, got, err, tt.want)
		}
	}
	bad := [][]string{nil, {"etcd-io/bbolt"}, {"bbolt#12"}, {"etcd-io/bbolt#0"}, {"etcd-io/bbolt", "x"}, {"https://gitlab.com/o/r/issues/1"}}
	for _, args := range bad {
		if _, err := ParseIssueRef(args); err == nil {
			t.Errorf("ParseIssueRef(%q) succeeded, want error", args)
		}
	}
}

func TestParseFileRef(t *testing.T) {
	ok := []struct {
		args     []string
		wantRepo string
		wantPath string
	}{
		{[]string{"o/r", "a/b.go"}, "o/r", "a/b.go"},
		{[]string{"o/r", "/a/b.go/"}, "o/r", "a/b.go"},
		{[]string{"https://github.com/o/r/blob/main/server/kv.go"}, "o/r", "server/kv.go"},
		{[]string{"https://github.com/o/r/tree/main/internal/freelist"}, "o/r", "internal/freelist"},
		{[]string{"github.com/o/r/blob/v1.0/x.go"}, "o/r", "x.go"},
		{[]string{"https://github.com/o/r/blob/main/a/b.go#L10"}, "o/r", "a/b.go"},
		{[]string{"https://github.com/o/r/blob/main/docs/my%20file.md"}, "o/r", "docs/my file.md"},
	}
	for _, tt := range ok {
		repo, path, err := ParseFileRef(tt.args)
		if err != nil || repo != tt.wantRepo || path != tt.wantPath {
			t.Errorf("ParseFileRef(%q) = %q, %q, %v; want %q, %q", tt.args, repo, path, err, tt.wantRepo, tt.wantPath)
		}
	}
	bad := [][]string{
		nil,
		{},
		{"o/r"},
		{"o/r", "a/b.go", "extra"},
		{"bad", "a/b.go"},
		{"o/r", ""},
		{"o/r", "/"},
		{"https://github.com/o/r/blob/main"},
		{"https://github.com/o/r/blob/main/"},
		{"https://gitlab.com/o/r/blob/main/x.go"},
		{"https://github.com/o/r/issues/1"},
		{"a/b/c", "x.go"},
	}
	for _, args := range bad {
		if _, _, err := ParseFileRef(args); err == nil {
			t.Errorf("ParseFileRef(%q) succeeded, want error", args)
		}
	}
}

func TestParseRepo(t *testing.T) {
	for in, want := range map[string]string{
		"etcd-io/bbolt":                     "etcd-io/bbolt",
		"https://github.com/etcd-io/bbolt":  "etcd-io/bbolt",
		"https://github.com/etcd-io/bbolt/": "etcd-io/bbolt",
		"github.com/etcd-io/bbolt.git":      "etcd-io/bbolt",
	} {
		if got, err := ParseRepo(in); err != nil || got != want {
			t.Errorf("ParseRepo(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "bbolt", "a/b/c"} {
		if _, err := ParseRepo(in); err == nil {
			t.Errorf("ParseRepo(%q) succeeded, want error", in)
		}
	}
}
