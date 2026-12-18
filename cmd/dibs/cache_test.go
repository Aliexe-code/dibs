// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/cache"
	"github.com/Aliexe-code/dibs/internal/github"
)

// TestMain keeps every test away from the real user cache.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dibs-cmd-test-")
	if err != nil {
		panic(err)
	}
	cacheOpen = func() (*cache.Store, error) { return cache.Open(filepath.Join(dir, "http")) }
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// useCacheDir points cacheOpen at a fresh directory and returns a store on it.
func useCacheDir(t *testing.T) *cache.Store {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "http")
	old := cacheOpen
	t.Cleanup(func() { cacheOpen = old })
	cacheOpen = func() (*cache.Store, error) { return cache.Open(dir) }
	s, err := cache.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func fill(s *cache.Store, n int) {
	for i := range n {
		s.Store("a", "https://api.github.com/repos/o/r"+strings.Repeat("x", i), github.CachedResponse{
			Status: 200, Body: []byte(`{}`), StoredAt: time.Now(),
		})
	}
}

func TestCacheInfoText(t *testing.T) {
	s := useCacheDir(t)
	fill(s, 3)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"cache", "info"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	st, _ := s.Stats()
	for _, want := range []string{"location  " + st.Dir, "entries   3", "limit 200.0 MiB"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
}

func TestCacheInfoJSON(t *testing.T) {
	s := useCacheDir(t)
	fill(s, 2)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"cache", "info", "--json"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Dir      string `json:"dir"`
		Entries  int    `json:"entries"`
		Bytes    int64  `json:"bytes"`
		MaxBytes int64  `json:"max_bytes"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if got.Entries != 2 || got.Bytes <= 0 || got.MaxBytes != cache.DefaultMaxBytes || got.Dir == "" {
		t.Fatalf("got %+v", got)
	}
}

func TestCacheClear(t *testing.T) {
	s := useCacheDir(t)
	fill(s, 4)
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"cache", "clear"}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "removed 4 cache entries") {
		t.Fatalf("output = %q", out.String())
	}
	if st, _ := s.Stats(); st.Entries != 0 {
		t.Fatalf("entries left: %d", st.Entries)
	}
}

func TestCacheUsageErrors(t *testing.T) {
	useCacheDir(t)
	for _, args := range [][]string{{"cache"}, {"cache", "bogus"}, {"cache", "info", "extra"}, {"cache", "clear", "extra"}, {"cache", "info", "--bogus"}} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), args, &out, &errOut); !errors.Is(err, errUsage) {
			t.Errorf("run(%q) = %v, want usage error", args, err)
		}
	}
	var out, errOut bytes.Buffer
	if err := run(context.Background(), []string{"cache", "help"}, &out, &errOut); err != nil || !strings.Contains(out.String(), "Usage: dibs cache") {
		t.Errorf("cache help: %v %q", err, out.String())
	}
}

func TestCacheOpenFailure(t *testing.T) {
	old := cacheOpen
	t.Cleanup(func() { cacheOpen = old })
	cacheOpen = func() (*cache.Store, error) { return nil, errors.New("no dir") }
	for _, sub := range []string{"info", "clear"} {
		var out, errOut bytes.Buffer
		if err := run(context.Background(), []string{"cache", sub}, &out, &errOut); err == nil || !strings.Contains(err.Error(), "no dir") {
			t.Errorf("cache %s: err = %v", sub, err)
		}
	}
	if _, err := doctorCacheStats(); err == nil {
		t.Error("doctorCacheStats must report the open error")
	}
	// A failed open leaves the client without a cache, not with a typed nil.
	if c := findNewClient(); c.Cache != nil {
		t.Errorf("Cache = %#v, want nil interface", c.Cache)
	}
}

func TestFindNewClientAttachesCache(t *testing.T) {
	useCacheDir(t)
	if c := findNewClient(); c.Cache == nil {
		t.Fatal("client has no cache")
	}
}

func TestDoctorCacheStats(t *testing.T) {
	s := useCacheDir(t)
	fill(s, 2)
	got, err := doctorCacheStats()
	if err != nil || got.Entries != 2 || got.Bytes <= 0 || got.Dir == "" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1 << 20: "1.0 MiB", 200 << 20: "200.0 MiB"} {
		if got := humanSize(n); got != want {
			t.Errorf("humanSize(%d) = %q, want %q", n, got, want)
		}
	}
}
