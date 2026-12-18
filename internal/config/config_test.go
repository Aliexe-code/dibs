// SPDX-License-Identifier: Apache-2.0

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func storeIn(t *testing.T) Store {
	t.Helper()
	return Store{Path: filepath.Join(t.TempDir(), "dibs", "config.json")}
}

func TestLoadMissingFileIsEmptyConfig(t *testing.T) {
	c, err := storeIn(t).Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != Version || len(c.Searches) != 0 || len(c.Recent) != 0 || c.Default != "" {
		t.Errorf("Load of a missing file = %+v", c)
	}
}

func TestSaveThenLoadRoundTrips(t *testing.T) {
	s := storeIn(t)
	in := Config{
		Default:  "gfi",
		Searches: []Search{{Name: "gfi", Query: `org:etcd-io --label "good first issue"`}, {Name: "prom", Query: "prometheus/prometheus"}},
		Recent:   []string{"a/b", "org:c"},
	}
	if err := s.Save(in); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	in.Version = Version
	if !reflect.DeepEqual(got, in) {
		t.Errorf("round trip = %+v, want %+v", got, in)
	}
}

func TestLoadCorruptFileNamesThePath(t *testing.T) {
	s := storeIn(t)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.Load()
	if err == nil || !strings.Contains(err.Error(), s.Path) {
		t.Fatalf("err = %v, want it to name %s", err, s.Path)
	}
}

func TestLoadNewerVersionIsAnError(t *testing.T) {
	s := storeIn(t)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte(`{"version": 2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.Load()
	if err == nil || !strings.Contains(err.Error(), s.Path) || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("err = %v, want it to name the file and say newer", err)
	}
}

func TestLoadUnreadableFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	s := Store{Path: dir} // a directory where the file should be
	if _, err := s.Load(); err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("err = %v, want a read error naming the path", err)
	}
}

func TestLoadFileWithoutVersionIsAccepted(t *testing.T) {
	s := storeIn(t)
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Path, []byte(`{"searches":[{"name":"a","query":"x/y"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := s.Load()
	if err != nil || c.Version != Version || len(c.Searches) != 1 {
		t.Errorf("Load = %+v, %v", c, err)
	}
}

func TestSaveCreatesDirectoryAndModes(t *testing.T) {
	s := storeIn(t)
	if err := s.Save(Config{}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode = %v, want 0600", fi.Mode().Perm())
	}
	di, err := os.Stat(filepath.Dir(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v, want 0700", di.Mode().Perm())
	}
}

func TestSaveWritesIndentedJSONWithEmptyArrays(t *testing.T) {
	s := storeIn(t)
	if err := s.Save(Config{Version: 99}); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"version\": 1,\n  \"searches\": [],\n  \"recent\": []\n}\n"
	if string(b) != want {
		t.Errorf("file = %q, want %q", b, want)
	}
}

func TestSaveLeavesNoTempFilesAndReplacesTheOldFile(t *testing.T) {
	s := storeIn(t)
	for _, name := range []string{"one", "two"} {
		if err := s.Save(Config{Searches: []Search{{Name: name, Query: "a/b"}}}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Load()
	if err != nil || len(got.Searches) != 1 || got.Searches[0].Name != "two" {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	entries, err := os.ReadDir(filepath.Dir(s.Path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Errorf("directory holds %v, want only config.json", entries)
	}
}

func TestSaveFailsWhenParentIsAFile(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := Store{Path: filepath.Join(blocker, "config.json")}
	if err := s.Save(Config{}); err == nil {
		t.Fatal("Save under a regular file succeeded")
	}
}

func TestSaveFailureKeepsOldFileAndRemovesTemp(t *testing.T) {
	s := storeIn(t)
	if err := s.Save(Config{Searches: []Search{{Name: "keep", Query: "a/b"}}}); err != nil {
		t.Fatal(err)
	}
	// Make the rename fail: replace the target with a non-empty directory.
	dir := filepath.Dir(s.Path)
	bad := Store{Path: filepath.Join(dir, "sub")}
	if err := os.MkdirAll(filepath.Join(bad.Path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := bad.Save(Config{}); err == nil {
		t.Fatal("Save over a non-empty directory succeeded")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "config.json" && e.Name() != "sub" {
			t.Errorf("leftover file %s", e.Name())
		}
	}
	got, err := s.Load()
	if err != nil || len(got.Searches) != 1 || got.Searches[0].Name != "keep" {
		t.Errorf("old file changed: %+v, %v", got, err)
	}
}

func TestAddRecent(t *testing.T) {
	var c Config
	c.AddRecent("  ")
	if len(c.Recent) != 0 {
		t.Fatalf("empty line added: %v", c.Recent)
	}
	c.AddRecent("a")
	c.AddRecent(" b ")
	c.AddRecent("a")
	if want := []string{"a", "b"}; !reflect.DeepEqual(c.Recent, want) {
		t.Errorf("Recent = %v, want %v", c.Recent, want)
	}
}

func TestAddRecentCapsAtMaxRecent(t *testing.T) {
	var c Config
	for i := 1; i <= MaxRecent; i++ {
		c.AddRecent(string(rune('a' + i - 1)))
	}
	if len(c.Recent) != MaxRecent || c.Recent[MaxRecent-1] != "a" {
		t.Fatalf("with %d entries: %v", MaxRecent, c.Recent)
	}
	c.AddRecent("z")
	if len(c.Recent) != MaxRecent || c.Recent[0] != "z" || c.Recent[MaxRecent-1] != "b" {
		t.Errorf("after the 11th: %v, want the oldest dropped", c.Recent)
	}
}

func TestSetSearchReplacesInPlaceOrAppends(t *testing.T) {
	var c Config
	c.SetSearch(" a ", " x/y ")
	c.SetSearch("b", "p/q")
	c.SetSearch("a", "x/z")
	want := []Search{{Name: "a", Query: "x/z"}, {Name: "b", Query: "p/q"}}
	if !reflect.DeepEqual(c.Searches, want) {
		t.Errorf("Searches = %v, want %v", c.Searches, want)
	}
}

func TestRemoveSearchClearsDefault(t *testing.T) {
	c := Config{Default: "a", Searches: []Search{{"a", "x/y"}, {"b", "p/q"}}}
	c.RemoveSearch("b")
	if c.Default != "a" || len(c.Searches) != 1 {
		t.Errorf("after removing b: %+v", c)
	}
	c.RemoveSearch("a")
	if c.Default != "" || len(c.Searches) != 0 {
		t.Errorf("after removing a: %+v", c)
	}
	c.RemoveSearch("missing") // no panic
}

func TestLookupAndNames(t *testing.T) {
	c := Config{Searches: []Search{{"a", "x/y"}, {"b", "p/q"}}}
	if s, ok := c.Lookup("b"); !ok || s.Query != "p/q" {
		t.Errorf("Lookup(b) = %v, %v", s, ok)
	}
	if _, ok := c.Lookup("zzz"); ok {
		t.Error("Lookup(zzz) found something")
	}
	if got := c.Names(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("Names = %v", got)
	}
}

func TestStartup(t *testing.T) {
	saved := []Search{{"a", "x/y"}, {"b", "p/q"}}
	for _, tc := range []struct {
		name string
		c    Config
		want string
		ok   bool
	}{
		{"default wins", Config{Default: "b", Searches: saved, Recent: []string{"r"}}, "p/q", true},
		{"recent without default", Config{Searches: saved, Recent: []string{"r", "s"}}, "r", true},
		{"stale default falls back to recent", Config{Default: "gone", Searches: saved, Recent: []string{"r"}}, "r", true},
		{"stale default and no recent", Config{Default: "gone", Searches: saved}, "", false},
		{"nothing", Config{}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.c.Startup()
			if got != tc.want || ok != tc.ok {
				t.Errorf("Startup = %q, %v; want %q, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	t.Setenv("HOME", "/home/x")
	p, err := DefaultPath()
	if err != nil {
		t.Skipf("no user config dir here: %v", err)
	}
	if filepath.Base(p) != "config.json" || filepath.Base(filepath.Dir(p)) != "dibs" {
		t.Errorf("DefaultPath = %s", p)
	}
}
