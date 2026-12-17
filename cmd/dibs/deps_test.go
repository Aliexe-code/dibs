// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestOnlyTUIImportsCharm enforces the dependency rule: the Charm libraries
// (charm.land/... and github.com/charmbracelet/...) are imported only by
// internal/tui and by cmd/dibs/tui.go. Every other package stays standard-library
// plus the repo's own packages.
func TestOnlyTUIImportsCharm(t *testing.T) {
	root := filepath.Join("..", "..")
	allowed := func(rel string) bool {
		rel = filepath.ToSlash(rel)
		return strings.HasPrefix(rel, "internal/tui/") || rel == "cmd/dibs/tui.go" || rel == "cmd/dibs/tui_test.go"
	}
	var checked int
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		checked++
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if (strings.HasPrefix(p, "charm.land/") || strings.HasPrefix(p, "github.com/charmbracelet/")) && !allowed(rel) {
				t.Errorf("%s imports %s: only internal/tui and cmd/dibs/tui.go may import the Charm libraries", filepath.ToSlash(rel), p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 20 {
		t.Errorf("only %d Go files were checked; the walk is broken", checked)
	}
}
