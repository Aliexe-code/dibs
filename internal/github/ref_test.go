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
