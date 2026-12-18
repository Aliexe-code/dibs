// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aliexe-code/dibs/internal/config"
	"github.com/Aliexe-code/dibs/internal/mine"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// golden compares got with testdata/<name>.golden, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	if strings.Contains(got, "\x1b") {
		t.Fatalf("golden %s contains an escape sequence; goldens are plain text", name)
	}
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the tests with -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file (run with -update if the change is intended)\n--- got ---\n%s\n--- want ---\n%s", name, got, want)
	}
}

func TestGoldenScreens(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
		w, h int
	}{
		{"my-prs", nil, 100, 30},
		{"my-prs-narrow", nil, 60, 15},
		{"my-prs-full-help", []string{"?"}, 100, 30},
		{"pr-detail", []string{"down", "enter"}, 100, 30},
		{"review-requests", []string{"3"}, 100, 30},
		{"find-no-scope", []string{"2"}, 100, 30},
		{"too-small", nil, 50, 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestModel(t, (&fakes{}).sources(), Options{User: "alice"})
			h.resize(tc.w, tc.h)
			h.press(tc.keys...)
			golden(t, tc.name, h.view()+"\n")
		})
	}
}

func TestGoldenLayoutWidths(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
		w, h int
	}{
		{"my-prs-140", nil, 140, 30},
		{"my-prs-72", nil, 72, 20},
		{"review-requests-140", []string{"3"}, 140, 30},
		{"review-requests-72", []string{"3"}, 72, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakes{mineFn: func(int) (mine.Report, error) { return layoutReport(), nil }}
			h := newTestModel(t, f.sources())
			h.resize(tc.w, tc.h)
			h.press(tc.keys...)
			golden(t, tc.name, h.view()+"\n")
		})
	}
}

func TestGoldenFindAndDrillDown(t *testing.T) {
	for _, tc := range []struct {
		name string
		keys []string
		w, h int
	}{
		{"find-100", []string{"2"}, 100, 30},
		{"find-140", []string{"2"}, 140, 30},
		{"find-72", []string{"2"}, 72, 20},
		{"issue-detail", []string{"2", "enter"}, 100, 30},
		{"rules-view", []string{"r"}, 100, 30},
		{"health-view", []string{"h"}, 100, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTestModel(t, (&fakes{}).all(), findOpts)
			h.resize(tc.w, tc.h)
			h.press(tc.keys...)
			golden(t, tc.name, h.view()+"\n")
		})
	}
}

func TestGoldenSearchPrompt(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  config.Config
		opts Options
		keys []string
		w, h int
	}{
		{"find-prompt", savedConfig(), Options{}, []string{"2", "s", "down", "down"}, 100, 30},
		{"find-prompt-narrow", savedConfig(), Options{}, []string{"2", "s", "down"}, 60, 15},
		{"find-prompt-error", config.Config{}, Options{}, []string{"2", "--nope", "enter"}, 100, 30},
		{"find-prompt-empty", config.Config{}, Options{}, []string{"2"}, 100, 30},
		{"find-save-name", savedConfig(), Options{QueryLine: `org:etcd-io --label "help wanted"`}, []string{"2", "S", "m", "i", "n", "e"}, 100, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _ := searchHarness(t, tc.cfg, tc.opts)
			h.resize(tc.w, tc.h)
			for _, k := range tc.keys {
				if k == "--nope" {
					h.typeText("org:x --nope")
					continue
				}
				h.press(k)
			}
			golden(t, tc.name, h.view()+"\n")
		})
	}
}
