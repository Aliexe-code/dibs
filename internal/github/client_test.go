// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(t *testing.T, h http.HandlerFunc) (*Client, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New("test-token")
	c.BaseURL = srv.URL
	var slept []time.Duration
	c.sleep = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	return c, &slept
}

func TestGetSendsAuthAndDecodes(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q", got)
		}
		if r.URL.Path != "/repos/etcd-io/bbolt" {
			t.Errorf("path = %q", r.URL.Path)
		}
		fmt.Fprint(w, `{"full_name":"etcd-io/bbolt","stargazers_count":9938,"archived":false}`)
	})
	r, err := c.Repo(context.Background(), "etcd-io/bbolt")
	if err != nil || r.FullName != "etcd-io/bbolt" || r.Stars != 9938 {
		t.Fatalf("Repo = %+v, %v", r, err)
	}
}

func BenchmarkGetJSONNoCache(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"items":[{"id":1,"title":"one"},{"id":2,"title":"two"}]}`)
	}))
	defer srv.Close()
	c := New("")
	c.BaseURL = srv.URL
	type payload struct {
		Items []struct {
			ID    int    `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		var got payload
		if err := c.Get(context.Background(), "items", nil, &got); err != nil {
			b.Fatal(err)
		}
	}
}

func TestNotFound(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	if _, err := c.LatestRelease(context.Background(), "o/r"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestGetAllFollowsLinkHeader(t *testing.T) {
	var srvURL string
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page < 3 {
			if page == 0 {
				page = 1
			}
			w.Header().Set("Link", fmt.Sprintf(`<%s%s?page=%d>; rel="next", <%s%s?page=3>; rel="last"`,
				srvURL, r.URL.Path, page+1, srvURL, r.URL.Path))
		}
		fmt.Fprintf(w, `[{"body":"p%d-a"},{"body":"p%d-b"}]`, page, page)
	})
	srvURL = c.BaseURL
	got, err := c.Comments(context.Background(), "o/r", 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 6 || got[0].Body != "p1-a" || got[5].Body != "p3-b" {
		t.Fatalf("got %d comments: %+v", len(got), got)
	}
}

func TestRetriesAfterRateLimit(t *testing.T) {
	var calls atomic.Int32
	c, slept := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "7")
			http.Error(w, `{"message":"secondary rate limit"}`, http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"total_count":1,"items":[{"number":1}]}`)
	})
	res, err := c.SearchIssues(context.Background(), "repo:o/r", 1)
	if err != nil || res.TotalCount != 1 {
		t.Fatalf("SearchIssues = %+v, %v", res, err)
	}
	if len(*slept) != 1 || (*slept)[0] != 7*time.Second {
		t.Fatalf("slept %v, want [7s]", *slept)
	}
}

func TestGivesUpWhenResetIsTooFar(t *testing.T) {
	c, slept := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
	})
	_, err := c.Repo(context.Background(), "o/r")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden {
		t.Fatalf("err = %v, want APIError 403", err)
	}
	if len(*slept) != 0 {
		t.Fatalf("must not sleep for an hour-long reset, slept %v", *slept)
	}
}

func TestPlainForbiddenIsNotRetried(t *testing.T) {
	var calls atomic.Int32
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, `{"message":"Resource not accessible"}`, http.StatusForbidden)
	})
	if _, err := c.Repo(context.Background(), "o/r"); err == nil {
		t.Fatal("want error")
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestGetHeader(t *testing.T) {
	c, _ := testClient(t, func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-Test", "yes"); fmt.Fprint(w, `{}`) })
	h, err := c.GetHeader(context.Background(), "user", nil, &struct{}{})
	if err != nil || h.Get("X-Test") != "yes" {
		t.Fatalf("header = %v, err = %v", h, err)
	}
}

// fakeCache is an in-memory Cache. URLs listed in fresh count as fresh.
type fakeCache struct {
	mu      sync.Mutex
	entries map[string]CachedResponse
	fresh   map[string]bool
	lookups []string // identity of every Lookup
	stores  int
}

func newFakeCache() *fakeCache {
	return &fakeCache{entries: map[string]CachedResponse{}, fresh: map[string]bool{}}
}

func (f *fakeCache) Lookup(identity, rawURL string) (CachedResponse, bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups = append(f.lookups, identity)
	e, ok := f.entries[identity+"|"+rawURL]
	return e, ok && f.fresh[rawURL], ok
}

func (f *fakeCache) Store(identity, rawURL string, r CachedResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stores++
	f.entries[identity+"|"+rawURL] = r
}

func (f *fakeCache) entry(identity, rawURL string) (CachedResponse, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entries[identity+"|"+rawURL]
	return e, ok
}

// etagServer serves a resource with ETags, answers 304 on a matching
// If-None-Match and counts requests per path and conditional requests.
type etagServer struct {
	mu          sync.Mutex
	hits        map[string]int
	conditional map[string]int
	etag        string
	body        string
	login       string
	userStatus  int
	userHits    int
}

func newEtagServer(t *testing.T) (*etagServer, string) {
	t.Helper()
	s := &etagServer{hits: map[string]int{}, conditional: map[string]int{}, etag: `"v1"`, body: `{"full_name":"o/r","stargazers_count":1}`, login: "alice"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path == "/user" {
			s.userHits++
			if s.userStatus != 0 {
				http.Error(w, `{"message":"bad"}`, s.userStatus)
				return
			}
			fmt.Fprintf(w, `{"login":%q}`, s.login)
			return
		}
		s.hits[r.URL.Path]++
		if r.URL.Path == "/missing" {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		if r.URL.Path == "/boom" {
			http.Error(w, `{"message":"boom"}`, http.StatusInternalServerError)
			return
		}
		if r.URL.Path == "/pages" {
			p := r.URL.Query().Get("page")
			if p == "" {
				w.Header().Set("Link", fmt.Sprintf(`<http://%s/pages?page=2>; rel="next"`, r.Host))
				w.Header().Set("ETag", `"p1"`)
				if r.Header.Get("If-None-Match") == `"p1"` {
					s.conditional[r.URL.RequestURI()]++
					w.WriteHeader(http.StatusNotModified)
					return
				}
				fmt.Fprint(w, `[1,2]`)
				return
			}
			w.Header().Set("ETag", `"p2"`)
			if r.Header.Get("If-None-Match") == `"p2"` {
				s.conditional[r.URL.RequestURI()]++
				w.WriteHeader(http.StatusNotModified)
				return
			}
			fmt.Fprint(w, `[3]`)
			return
		}
		w.Header().Set("ETag", s.etag)
		if inm := r.Header.Get("If-None-Match"); inm != "" {
			s.conditional[r.URL.Path]++
			if inm == s.etag {
				w.WriteHeader(http.StatusNotModified)
				return
			}
		}
		fmt.Fprint(w, s.body)
	}))
	t.Cleanup(srv.Close)
	return s, srv.URL
}

func (s *etagServer) count(path string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits[path]
}

func cachedClient(base string, c Cache) *Client {
	cl := New("tok")
	cl.BaseURL = base
	cl.Cache = c
	return cl
}

func TestCacheStoresThenRevalidates(t *testing.T) {
	s, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	ctx := context.Background()

	r, err := c.Repo(ctx, "o/r")
	if err != nil || r.FullName != "o/r" {
		t.Fatalf("first Repo = %+v, %v", r, err)
	}
	e, ok := fc.entry("alice", base+"/repos/o/r")
	if !ok || e.Status != 200 || e.ETag != `"v1"` || string(e.Body) != s.body {
		t.Fatalf("stored entry = %+v, %v", e, ok)
	}
	r, err = c.Repo(ctx, "o/r")
	if err != nil || r.FullName != "o/r" || r.Stars != 1 {
		t.Fatalf("second Repo = %+v, %v", r, err)
	}
	if s.conditional["/repos/o/r"] != 1 {
		t.Fatalf("conditional requests = %d, want 1", s.conditional["/repos/o/r"])
	}
	st := c.Stats()
	if st.NotModified != 1 || st.Sent != 3 || st.FromCache != 0 || st.Errors != 0 {
		t.Fatalf("stats = %+v, want Sent 3 (user + 2) NotModified 1", st)
	}
}

func TestCacheRenewsStoredAtOn304(t *testing.T) {
	_, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return t0 }
	c.Repo(context.Background(), "o/r")
	c.now = func() time.Time { return t0.Add(time.Hour) }
	c.Repo(context.Background(), "o/r")
	e, _ := fc.entry("alice", base+"/repos/o/r")
	if !e.StoredAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("StoredAt = %v, want renewed", e.StoredAt)
	}
}

func TestCacheChangedResourceReplacesEntry(t *testing.T) {
	s, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	ctx := context.Background()
	c.Repo(ctx, "o/r")

	s.mu.Lock()
	s.etag, s.body = `"v2"`, `{"full_name":"o/r","stargazers_count":2}`
	s.mu.Unlock()
	r, err := c.Repo(ctx, "o/r")
	if err != nil || r.Stars != 2 {
		t.Fatalf("Repo = %+v, %v; want new body", r, err)
	}
	e, _ := fc.entry("alice", base+"/repos/o/r")
	if e.ETag != `"v2"` || string(e.Body) != s.body {
		t.Fatalf("entry not replaced: %+v", e)
	}
	if c.Stats().NotModified != 0 {
		t.Fatalf("NotModified = %d, want 0", c.Stats().NotModified)
	}
}

func TestCacheFreshEntryAndRefresh(t *testing.T) {
	s, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	ctx := context.Background()
	c.Repo(ctx, "o/r")
	fc.fresh[base+"/repos/o/r"] = true

	before := s.count("/repos/o/r")
	r, err := c.Repo(ctx, "o/r")
	if err != nil || r.Stars != 1 {
		t.Fatalf("Repo = %+v, %v", r, err)
	}
	if s.count("/repos/o/r") != before {
		t.Fatal("a fresh entry must not send a request")
	}
	if c.Stats().FromCache != 1 {
		t.Fatalf("FromCache = %d, want 1", c.Stats().FromCache)
	}

	if _, err := c.Repo(WithRefresh(ctx), "o/r"); err != nil {
		t.Fatal(err)
	}
	if s.count("/repos/o/r") != before+1 || s.conditional["/repos/o/r"] != 1 {
		t.Fatalf("refresh must send one conditional request, hits=%d conditional=%d", s.count("/repos/o/r"), s.conditional["/repos/o/r"])
	}
}

func TestWithoutCacheSkipsCache(t *testing.T) {
	s, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	ctx := WithoutCache(context.Background())
	for range 2 {
		if _, err := c.Repo(ctx, "o/r"); err != nil {
			t.Fatal(err)
		}
	}
	if len(fc.lookups) != 0 || fc.stores != 0 {
		t.Fatalf("lookups=%d stores=%d, want none", len(fc.lookups), fc.stores)
	}
	if s.userHits != 0 || s.conditional["/repos/o/r"] != 0 {
		t.Fatal("WithoutCache must not even resolve the identity or send conditional requests")
	}
}

func TestCacheIdentity(t *testing.T) {
	s, base := newEtagServer(t)
	ctx := context.Background()

	anon := New("")
	anon.BaseURL = base
	fa := newFakeCache()
	anon.Cache = fa
	if _, err := anon.Repo(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if fa.lookups[0] != AnonIdentity || s.userHits != 0 {
		t.Fatalf("anon: identity %q, user hits %d", fa.lookups[0], s.userHits)
	}

	fc := newFakeCache()
	c := cachedClient(base, fc)
	for range 5 {
		c.Repo(ctx, "o/r")
		c.Repo(ctx, "o/other")
	}
	if s.userHits != 1 {
		t.Fatalf("GET /user hits = %d, want exactly 1", s.userHits)
	}

	s.mu.Lock()
	s.login = "bob"
	s.mu.Unlock()
	fc2 := newFakeCache()
	c2 := cachedClient(base, fc2)
	c2.Repo(ctx, "o/r")
	if fc.lookups[0] != "alice" || fc2.lookups[0] != "bob" {
		t.Fatalf("identities = %q, %q", fc.lookups[0], fc2.lookups[0])
	}
}

func TestCacheBypassedWhenIdentityFails(t *testing.T) {
	s, base := newEtagServer(t)
	s.userStatus = http.StatusInternalServerError
	fc := newFakeCache()
	c := cachedClient(base, fc)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return t0 }
	ctx := context.Background()
	for range 2 {
		r, err := c.Repo(ctx, "o/r")
		if err != nil || r.FullName != "o/r" {
			t.Fatalf("Repo = %+v, %v; request must still work", r, err)
		}
	}
	if len(fc.lookups) != 0 || fc.stores != 0 {
		t.Fatalf("cache used despite failed identity: lookups=%d stores=%d", len(fc.lookups), fc.stores)
	}
	if s.userHits != 1 {
		t.Fatalf("user hits = %d, want 1 (no retry within a minute)", s.userHits)
	}

	// The lookup is retried once identityRetry has passed, and the cache comes back.
	c.now = func() time.Time { return t0.Add(identityRetry - time.Second) }
	c.Repo(ctx, "o/r")
	if s.userHits != 1 {
		t.Fatalf("user hits = %d before identityRetry, want 1", s.userHits)
	}
	s.userStatus = 0
	c.now = func() time.Time { return t0.Add(identityRetry) }
	if _, err := c.Repo(ctx, "o/r"); err != nil {
		t.Fatal(err)
	}
	if s.userHits != 2 || len(fc.lookups) != 1 || fc.lookups[0] != "alice" {
		t.Fatalf("after retry: user hits %d, lookups %q", s.userHits, fc.lookups)
	}
}

func TestCacheGetAllFrom304s(t *testing.T) {
	s, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	ctx := context.Background()
	for i := range 2 {
		got, err := GetAll[int](ctx, c, "pages", nil, 0)
		if err != nil || len(got) != 3 || got[0] != 1 || got[2] != 3 {
			t.Fatalf("run %d: GetAll = %v, %v", i, got, err)
		}
	}
	if c.Stats().NotModified != 2 {
		t.Fatalf("NotModified = %d, want 2 (one per page)", c.Stats().NotModified)
	}
	if s.count("/pages") != 4 {
		t.Fatalf("page hits = %d, want 4", s.count("/pages"))
	}
}

func TestCacheFresh404(t *testing.T) {
	s, base := newEtagServer(t)
	fc := newFakeCache()
	c := cachedClient(base, fc)
	ctx := context.Background()
	var out any
	if err := c.Get(ctx, "missing", nil, &out); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if e, ok := fc.entry("alice", base+"/missing"); !ok || e.Status != 404 {
		t.Fatalf("404 not stored: %+v %v", e, ok)
	}
	fc.fresh[base+"/missing"] = true
	if err := c.Get(ctx, "missing", nil, &out); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if s.count("/missing") != 1 {
		t.Fatalf("hits = %d, want 1", s.count("/missing"))
	}
}

func TestStatsCountsErrors(t *testing.T) {
	_, base := newEtagServer(t)
	c := cachedClient(base, newFakeCache())
	c.MaxRetries = 0
	ctx := context.Background()
	var out any
	c.Get(ctx, "boom", nil, &out)
	c.Get(ctx, "missing", nil, &out)
	if st := c.Stats(); st.Errors != 2 {
		t.Fatalf("Errors = %d, want 2", st.Errors)
	}
}

func TestStatsCountsTransportError(t *testing.T) {
	c := New("")
	c.BaseURL = "http://127.0.0.1:1"
	var out any
	if err := c.Get(context.Background(), "x", nil, &out); err == nil {
		t.Fatal("want error")
	}
	if st := c.Stats(); st.Errors != 1 || st.Sent != 1 {
		t.Fatalf("stats = %+v", st)
	}
}

func TestNilCacheUnchanged(t *testing.T) {
	_, base := newEtagServer(t)
	c := New("tok")
	c.BaseURL = base
	if _, err := c.Repo(context.Background(), "o/r"); err != nil {
		t.Fatal(err)
	}
	if st := c.Stats(); st.Sent != 1 {
		t.Fatalf("Sent = %d, want 1 (no identity lookup without a cache)", st.Sent)
	}
}
