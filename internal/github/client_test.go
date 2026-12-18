// SPDX-License-Identifier: Apache-2.0

package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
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
