// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

const api = "https://api.github.com"

func TestClassOf(t *testing.T) {
	tests := []struct {
		url  string
		want Class
	}{
		{api + "/user", NoStore},
		{api + "/rate_limit", NoStore},
		{"https://host/api/v3/user", NoStore},
		{"https://host/api/v3/rate_limit", NoStore},
		{api + "/repos/o/r", TTL},
		{api + "/repos/o/r?x=1", TTL},
		{api + "/repos/o/r/", TTL},
		{"https://host/api/v3/repos/o/r", TTL},
		{api + "/repos/o/user", TTL},
		{api + "/repos/o/r/releases/latest", TTL},
		{api + "/repos/o/r/releases", Revalidate},
		{api + "/repos/o/r/contents", TTL},
		{api + "/repos/o/r/contents/.github/CONTRIBUTING.md", TTL},
		{api + "/repos/o/r/contents/.github/workflows?ref=main", TTL},
		{"https://host/api/v3/repos/o/r/contents/x", TTL},
		{api + "/repos/o/r/commits", TTL},
		{api + "/repos/o/r/commits?path=a&per_page=100", TTL},
		{api + "/repos/o/r/commits/abc123/check-runs", Revalidate},
		{api + "/repos/o/r/commits/abc123/status", Revalidate},
		{api + "/repos/o/r/commits/abc123/pulls", Revalidate},
		{api + "/search/issues?q=x", Revalidate},
		{api + "/repos/o/r/issues", Revalidate},
		{api + "/repos/o/r/issues/1/comments", Revalidate},
		{api + "/repos/o/r/issues/1/timeline", Revalidate},
		{api + "/repos/o/r/pulls/3/reviews", Revalidate},
		{api + "/repos/o", Revalidate},
		{api + "/unknown", Revalidate},
		{"://bad url", Revalidate},
	}
	for _, tc := range tests {
		if got := ClassOf(tc.url); got != tc.want {
			t.Errorf("ClassOf(%q) = %d, want %d", tc.url, got, tc.want)
		}
	}
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func newStore(t *testing.T) (*Store, *clock) {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "http"))
	if err != nil {
		t.Fatal(err)
	}
	clk := &clock{t: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	s.Now = clk.now
	return s, clk
}

func resp(clk *clock, body string) github.CachedResponse {
	return github.CachedResponse{Status: 200, Body: []byte(body), ETag: `"e"`, LastModified: "lm", Link: "<x>; rel=\"next\"", StoredAt: clk.now()}
}

const (
	repoURL  = api + "/repos/o/r"
	issueURL = api + "/repos/o/r/issues/1/comments"
)

func TestRoundTrip(t *testing.T) {
	s, clk := newStore(t)
	want := resp(clk, `{"a":1}`)
	s.Store("alice", issueURL, want)
	got, fresh, ok := s.Lookup("alice", issueURL)
	if !ok || fresh {
		t.Fatalf("ok=%v fresh=%v, want ok and not fresh", ok, fresh)
	}
	if got.Status != 200 || string(got.Body) != `{"a":1}` || got.ETag != want.ETag || got.LastModified != "lm" || got.Link != want.Link || !got.StoredAt.Equal(want.StoredAt) {
		t.Fatalf("got %+v", got)
	}
	if _, _, ok := s.Lookup("alice", issueURL+"?page=2"); ok {
		t.Fatal("different URL must miss")
	}
}

func TestTTLBoundaries(t *testing.T) {
	s, clk := newStore(t)
	s.Store("alice", repoURL, resp(clk, `{}`))
	clk.advance(24*time.Hour - time.Nanosecond)
	if _, fresh, ok := s.Lookup("alice", repoURL); !ok || !fresh {
		t.Fatalf("just under 24h: ok=%v fresh=%v, want fresh", ok, fresh)
	}
	clk.advance(time.Nanosecond)
	if _, fresh, ok := s.Lookup("alice", repoURL); !ok || fresh {
		t.Fatalf("exactly 24h: ok=%v fresh=%v, want stale but present", ok, fresh)
	}
}

func TestFutureStoredAtIsNotFresh(t *testing.T) {
	s, clk := newStore(t)
	r := resp(clk, `{}`)
	r.StoredAt = r.StoredAt.Add(time.Hour) // written by a clock that ran ahead
	s.Store("alice", repoURL, r)
	if _, fresh, ok := s.Lookup("alice", repoURL); !ok || fresh {
		t.Fatalf("future StoredAt: ok=%v fresh=%v, want stale but present", ok, fresh)
	}
}

func TestRevalidateNeverFresh(t *testing.T) {
	s, clk := newStore(t)
	s.Store("alice", issueURL, resp(clk, `[]`))
	if _, fresh, ok := s.Lookup("alice", issueURL); !ok || fresh {
		t.Fatalf("ok=%v fresh=%v", ok, fresh)
	}
}

func TestIdentityIsolation(t *testing.T) {
	s, clk := newStore(t)
	s.Store("alice", repoURL, resp(clk, `{"who":"alice"}`))
	s.Store("bob", repoURL, resp(clk, `{"who":"bob"}`))
	a, _, _ := s.Lookup("alice", repoURL)
	b, _, _ := s.Lookup("bob", repoURL)
	if string(a.Body) != `{"who":"alice"}` || string(b.Body) != `{"who":"bob"}` {
		t.Fatalf("bodies: %s %s", a.Body, b.Body)
	}
	if _, _, ok := s.Lookup("carol", repoURL); ok {
		t.Fatal("third identity must miss")
	}
	if st, _ := s.Stats(); st.Entries != 2 {
		t.Fatalf("entries = %d, want 2", st.Entries)
	}
	if Key("a", "b") == Key("ab", "") {
		t.Fatal("key must separate identity and URL")
	}
}

func TestCorruptAndMismatchedFilesMiss(t *testing.T) {
	s, clk := newStore(t)
	s.Store("alice", repoURL, resp(clk, `{}`))
	path := s.path("alice", repoURL)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Lookup("alice", repoURL); ok {
		t.Fatal("corrupt file must miss")
	}

	// A valid file for another URL placed under this key (a "collision").
	s.Store("alice", repoURL+"/contents", resp(clk, `{}`))
	data, _ := os.ReadFile(s.path("alice", repoURL+"/contents"))
	os.WriteFile(path, data, 0o600)
	if _, _, ok := s.Lookup("alice", repoURL); ok {
		t.Fatal("entry with a different URL inside must miss")
	}
	// And one for another identity.
	s.Store("bob", repoURL, resp(clk, `{}`))
	data, _ = os.ReadFile(s.path("bob", repoURL))
	os.WriteFile(path, data, 0o600)
	if _, _, ok := s.Lookup("alice", repoURL); ok {
		t.Fatal("entry with a different identity inside must miss")
	}
	if _, _, ok := s.Lookup("alice", api+"/repos/o/never"); ok {
		t.Fatal("missing file must miss")
	}
}

func TestStoreRules(t *testing.T) {
	s, clk := newStore(t)
	notFound := github.CachedResponse{Status: 404, StoredAt: clk.now()}

	s.Store("a", repoURL, notFound)
	if r, fresh, ok := s.Lookup("a", repoURL); !ok || !fresh || r.Status != 404 {
		t.Fatalf("TTL 404: %+v fresh=%v ok=%v", r, fresh, ok)
	}
	s.Store("a", issueURL, notFound)
	if _, _, ok := s.Lookup("a", issueURL); ok {
		t.Fatal("Revalidate 404 must not be stored")
	}
	noValidator := github.CachedResponse{Status: 200, Body: []byte(`[]`), StoredAt: clk.now()}
	s.Store("a", issueURL, noValidator)
	if _, _, ok := s.Lookup("a", issueURL); ok {
		t.Fatal("Revalidate 200 without validators must not be stored")
	}
	s.Store("a", issueURL, github.CachedResponse{Status: 200, Body: []byte(`[]`), LastModified: "lm", StoredAt: clk.now()})
	if _, _, ok := s.Lookup("a", issueURL); !ok {
		t.Fatal("Last-Modified alone is enough to revalidate")
	}
	s.Store("a", api+"/user", resp(clk, `{"login":"a"}`))
	s.Store("a", api+"/rate_limit", resp(clk, `{}`))
	if _, _, ok := s.Lookup("a", api+"/user"); ok {
		t.Fatal("NoStore must miss")
	}
	if st, _ := s.Stats(); st.Entries != 2 {
		t.Fatalf("entries = %d, want 2 (TTL 404 and Last-Modified entry)", st.Entries)
	}
	// A TTL-class 200 needs no validator.
	s.Store("a", repoURL+"/contents/x", noValidator)
	if _, fresh, ok := s.Lookup("a", repoURL+"/contents/x"); !ok || !fresh {
		t.Fatal("TTL 200 without validators is storable")
	}
}

func TestPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits")
	}
	parent := t.TempDir()
	dir := filepath.Join(parent, "http")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.Store("a", repoURL, resp(&clock{t: time.Now()}, `{}`))
	di, _ := os.Stat(dir)
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %v, want 0700", di.Mode().Perm())
	}
	fi, err := os.Stat(s.path("a", repoURL))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v, want 0600", fi.Mode().Perm())
	}
}

func TestOpenFailsOnFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "f")
	os.WriteFile(f, nil, 0o600)
	if _, err := Open(filepath.Join(f, "sub")); err == nil {
		t.Fatal("want error")
	}
}

func entrySize(t *testing.T, s *Store, id, u string) int64 {
	t.Helper()
	fi, err := os.Stat(s.path(id, u))
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}

func TestEvictionOldestFirst(t *testing.T) {
	s, clk := newStore(t)
	urls := make([]string, 4)
	for i := range urls {
		urls[i] = fmt.Sprintf("%s/repos/o/r/issues/%d/comments", api, i)
	}
	for _, u := range urls[:3] {
		s.Store("a", u, resp(clk, "xxxxxxxxxx"))
	}
	size := entrySize(t, s, "a", urls[0])
	// Make mtimes explicit: urls[1] oldest, then urls[0], then urls[2].
	base := time.Now().Add(-time.Hour)
	os.Chtimes(s.path("a", urls[1]), base, base)
	os.Chtimes(s.path("a", urls[0]), base.Add(time.Minute), base.Add(time.Minute))
	os.Chtimes(s.path("a", urls[2]), base.Add(2*time.Minute), base.Add(2*time.Minute))

	s.MaxBytes = 3 * size
	s.Store("a", urls[3], resp(clk, "xxxxxxxxxx"))
	if _, _, ok := s.Lookup("a", urls[1]); ok {
		t.Fatal("oldest entry must be evicted")
	}
	for _, u := range []string{urls[0], urls[2], urls[3]} {
		if _, _, ok := s.Lookup("a", u); !ok {
			t.Fatalf("%s must survive", u)
		}
	}
	if st, _ := s.Stats(); st.Bytes > s.MaxBytes || st.Entries != 3 {
		t.Fatalf("stats = %+v, cap %d", st, s.MaxBytes)
	}
}

func TestSizeCapBoundary(t *testing.T) {
	s, clk := newStore(t)
	s.Store("a", issueURL, resp(clk, "x"))
	size := entrySize(t, s, "a", issueURL)
	s.MaxBytes = size // exactly at the limit: nothing evicted
	s.Store("a", issueURL, resp(clk, "x"))
	if _, _, ok := s.Lookup("a", issueURL); !ok {
		t.Fatal("entry exactly at the cap must stay")
	}
	s.MaxBytes = size - 1
	s.Store("a", issueURL, resp(clk, "x"))
	if st, _ := s.Stats(); st.Entries != 0 || st.Bytes != 0 {
		t.Fatalf("one byte over the cap: %+v, want empty", st)
	}
}

func TestOverwriteDoesNotDoubleCount(t *testing.T) {
	s, clk := newStore(t)
	s.Store("a", issueURL, resp(clk, "x"))
	size := entrySize(t, s, "a", issueURL)
	s.MaxBytes = size
	for range 5 {
		s.Store("a", issueURL, resp(clk, "x"))
	}
	if _, _, ok := s.Lookup("a", issueURL); !ok {
		t.Fatal("rewriting the same entry must not trigger eviction")
	}
}

func TestInitialScanCountsExistingFiles(t *testing.T) {
	s, clk := newStore(t)
	s.Store("a", issueURL, resp(clk, "x"))
	size := entrySize(t, s, "a", issueURL)
	s2, err := Open(s.dir) // a new run over the same directory
	if err != nil {
		t.Fatal(err)
	}
	s2.Now = clk.now
	s2.MaxBytes = size
	other := issueURL + "2"
	os.Chtimes(s.path("a", issueURL), time.Now().Add(-time.Hour), time.Now().Add(-time.Hour))
	s2.Store("a", other, resp(clk, "x"))
	if _, _, ok := s2.Lookup("a", issueURL); ok {
		t.Fatal("pre-existing older entry must be evicted by the scan-based total")
	}
}

func TestClearAndStats(t *testing.T) {
	s, clk := newStore(t)
	s.Store("a", repoURL, resp(clk, `{}`))
	s.Store("a", issueURL, resp(clk, `[]`))
	tmp := filepath.Join(s.dir, tempPrefix+"stray")
	os.WriteFile(tmp, []byte("x"), 0o600)
	unrelatedInDir := filepath.Join(s.dir, "notes.json")
	os.WriteFile(unrelatedInDir, []byte("x"), 0o600)
	unrelated := filepath.Join(filepath.Dir(s.dir), "watch-state.json")
	os.WriteFile(unrelated, []byte("x"), 0o600)

	st, err := s.Stats()
	if err != nil || st.Entries != 2 || st.Bytes <= 0 || st.Dir != s.dir {
		t.Fatalf("before: %+v, %v", st, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	st, _ = s.Stats()
	if st.Entries != 0 || st.Bytes != 0 {
		t.Fatalf("after: %+v", st)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatal("temp file must be removed")
	}
	for _, p := range []string{unrelated, unrelatedInDir} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s must be left alone: %v", p, err)
		}
	}
	// The running total was reset: a small cap still works after Clear.
	s.Store("a", repoURL, resp(clk, `{}`))
	if _, _, ok := s.Lookup("a", repoURL); !ok {
		t.Fatal("store after clear")
	}
}

func TestStatsAndClearMissingDir(t *testing.T) {
	s, _ := newStore(t)
	os.RemoveAll(s.dir)
	if st, err := s.Stats(); err != nil || st.Entries != 0 {
		t.Fatalf("Stats = %+v, %v", st, err)
	}
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	// Store into a vanished directory is swallowed.
	s.Store("a", repoURL, github.CachedResponse{Status: 200, StoredAt: time.Now()})
}

func TestDefaultDir(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/xdg")
	t.Setenv("HOME", "/home/x")
	d, err := DefaultDir()
	if err != nil {
		t.Skip(err)
	}
	if filepath.Base(d) != "http" || filepath.Base(filepath.Dir(d)) != "dibs" {
		t.Fatalf("DefaultDir = %q", d)
	}
}

func TestConcurrentStoreLookup(t *testing.T) {
	s, clk := newStore(t)
	s.MaxBytes = 2000
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 30 {
				u := fmt.Sprintf("%s/repos/o/r/issues/%d/comments", api, (g*30+i)%20)
				s.Store("a", u, resp(clk, "body"))
				s.Lookup("a", u)
				s.Stats()
			}
		})
	}
	wg.Wait()
	if st, _ := s.Stats(); st.Bytes > s.MaxBytes {
		t.Fatalf("bytes %d over cap %d", st.Bytes, s.MaxBytes)
	}
}
