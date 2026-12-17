// SPDX-License-Identifier: Apache-2.0

// Tests for CodeOwners pattern matching.
package who

import (
	"reflect"
	"testing"
)

func TestCodeOwners(t *testing.T) {
	tests := []struct {
		name string
		file string
		path string
		want []string
		rule string
	}{
		{"star anything", "* @alice\n", "a/b.go", []string{"@alice"}, "*"},
		{"star go nested", "*.go @alice\n", "a/b.go", []string{"@alice"}, "*.go"},
		{"star go no match", "*.go @alice\n", "a/b.js", nil, ""},
		{"anchored dir", "/docs/ @alice\n", "docs/x.md", []string{"@alice"}, "/docs/"},
		{"anchored dir nested no", "/docs/ @alice\n", "a/docs/x.md", nil, ""},
		{"unanchored dir nested", "docs/ @alice\n", "a/docs/x.md", []string{"@alice"}, "docs/"},
		{"anchored file glob", "docs/* @alice\n", "docs/x.md", []string{"@alice"}, "docs/*"},
		// GitHub docs: "docs/*" matches docs/getting-started.md but not nested files.
		{"dir/* not nested", "docs/* @alice\n", "docs/build-app/troubleshooting.md", nil, ""},
		{"dir matches itself", "apps/ @alice\n", "apps", []string{"@alice"}, "apps/"},
		{"anchored logs dir", "/build/logs/ @alice\n", "build/logs/a/b.txt", []string{"@alice"}, "/build/logs/"},
		{"double star logs", "**/logs @alice\n", "x/y/logs/z", []string{"@alice"}, "**/logs"},
		{"double star middle", "a/**/b @alice\n", "a/x/y/b", []string{"@alice"}, "a/**/b"},
		{"anchored path parent", "/internal/freelist @alice\n", "internal/freelist/shared.go", []string{"@alice"}, "/internal/freelist"},
		{"last match wins", "* @alice\n*.go @bob\n", "a/b.go", []string{"@bob"}, "*.go"},
		{"last match wins reverse", "*.go @bob\n* @alice\n", "a/b.go", []string{"@alice"}, "*"},
		{"comments and blanks", "# comment\n\n  * @alice # inline comment\n", "x.go", []string{"@alice"}, "*"},
		{"no owners pattern", "* @alice\n*.go\n", "a/b.go", nil, "*.go"},
		{"query slashes trimmed", "* @alice\n", "/a/b.go/", []string{"@alice"}, "*"},
		{"docs double star", "docs/** @alice\n", "docs/sub/x.md", []string{"@alice"}, "docs/**"},
		{"double star zero dirs", "a/**/b @alice\n", "a/b", []string{"@alice"}, "a/**/b"},
		{"double star leading zero", "**/logs @alice\n", "logs/z", []string{"@alice"}, "**/logs"},
		{"multiple owners", "*.go @alice @org/team alice@example.com\n", "b.go", []string{"@alice", "@org/team", "alice@example.com"}, "*.go"},
		{"no match empty file", "", "a/b.go", nil, ""},
		{"question mark", "*.g? @alice\n", "a/b.go", []string{"@alice"}, "*.g?"},
		{"question mark requires char", "*.g? @alice\n", "a/b.g", nil, ""},
		{"class match", "[ab].go @alice\n", "x/a.go", []string{"@alice"}, "[ab].go"},
		{"class no match", "[ab].go @alice\n", "x/c.go", nil, ""},
		{"class negated", "[!a].go @alice\n", "x/b.go", []string{"@alice"}, "[!a].go"},
		{"class range", "[a-c].go @alice\n", "x/b.go", []string{"@alice"}, "[a-c].go"},
		{"class bad range", "[z-a].go @alice\n", "x/b.go", nil, ""},
		{"unclosed class is literal", "[ab.go @alice\n", "[ab.go", []string{"@alice"}, "[ab.go"},
		{"escaped star is literal", "a\\*.go @alice\n", "a*.go", []string{"@alice"}, "a\\*.go"},
		{"escaped star no glob", "a\\*.go @alice\n", "ab.go", nil, ""},
		{"slash only pattern", "/ @alice\n", "x.go", nil, ""},
		{"double star alone", "** @alice\n", "a/b/c.go", []string{"@alice"}, "**"},
		{"tab inline comment", "* @alice\t# note\n", "x.go", []string{"@alice"}, "*"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, rule := CodeOwners([]byte(tt.file), tt.path)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("CodeOwners(%q, %q) owners = %v, want %v", tt.file, tt.path, got, tt.want)
			}
			if rule != tt.rule {
				t.Errorf("CodeOwners(%q, %q) rule = %q, want %q", tt.file, tt.path, rule, tt.rule)
			}
		})
	}
}
