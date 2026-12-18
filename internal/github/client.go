// SPDX-License-Identifier: Apache-2.0

// Package github is a small GitHub REST API client covering only the endpoints
// dibs needs. It handles authentication, pagination (Link headers) and waiting
// out rate limits, so callers never deal with HTTP details.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultBaseURL is the public GitHub API.
const DefaultBaseURL = "https://api.github.com"

const (
	defaultMaxIdleConns        = 32
	defaultMaxIdleConnsPerHost = 8
)

// ErrNotFound is returned when the API answers 404.
var ErrNotFound = errors.New("not found")

// Client talks to the GitHub REST API.
type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
	// MaxRetries bounds how often one request is retried after a rate limit.
	MaxRetries int
	// MaxWait caps a single rate-limit wait, so a run never hangs for an hour.
	MaxWait time.Duration
	// Cache keeps responses between runs. Nil means no cache.
	Cache Cache

	// sleep and now are replaceable in tests.
	sleep func(context.Context, time.Duration) error
	now   func() time.Time

	sent, notModified, fromCache, errCount atomic.Int64

	idMu     sync.Mutex
	identity string    // "" until resolved
	idFailed time.Time // last failed lookup; the cache is bypassed until a retry succeeds
	meMu     sync.Mutex
	me       User
	meOK     bool
}

// CachedResponse is a stored GET response.
type CachedResponse struct {
	Status       int // 200, or 404 for a remembered "not found"
	Body         []byte
	ETag         string
	LastModified string
	Link         string // the Link header, needed by GetAll pagination
	StoredAt     time.Time
}

// Cache keeps responses between runs. The implementation decides, per URL,
// whether an entry may be used without asking GitHub (fresh) and whether a
// response is worth storing. It must be safe for concurrent use.
type Cache interface {
	Lookup(identity, rawURL string) (resp CachedResponse, fresh, ok bool)
	Store(identity, rawURL string, resp CachedResponse)
}

// RequestStats counts what one client did during a run.
type RequestStats struct {
	Sent        int64 // HTTP requests actually sent, retries and the identity lookup included
	NotModified int64 // 304 answers (body reused from the cache)
	FromCache   int64 // answered from a fresh cache entry with no request at all
	Errors      int64 // transport errors and answers with status >= 400 (404 included)
}

// Stats returns the request counters of this client.
func (c *Client) Stats() RequestStats {
	return RequestStats{
		Sent:        c.sent.Load(),
		NotModified: c.notModified.Load(),
		FromCache:   c.fromCache.Load(),
		Errors:      c.errCount.Load(),
	}
}

type ctxKey int

const (
	refreshKey ctxKey = iota
	noCacheKey
)

// WithRefresh marks ctx so no cache entry counts as fresh: every cached URL is
// revalidated (conditional request) instead of served from TTL.
func WithRefresh(ctx context.Context) context.Context {
	return context.WithValue(ctx, refreshKey, true)
}

// WithoutCache marks ctx so the client neither reads nor writes its Cache.
func WithoutCache(ctx context.Context) context.Context {
	return context.WithValue(ctx, noCacheKey, true)
}

// Refreshing reports whether ctx was marked with WithRefresh.
func Refreshing(ctx context.Context) bool { return flagged(ctx, refreshKey) }

func flagged(ctx context.Context, k ctxKey) bool {
	v, _ := ctx.Value(k).(bool)
	return v
}

func (c *Client) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// New returns a client for the public API with the given token (may be empty).
func New(token string) *Client {
	transport := http.DefaultTransport
	if base, ok := transport.(*http.Transport); ok {
		optimized := base.Clone()
		optimized.MaxIdleConns = defaultMaxIdleConns
		optimized.MaxIdleConnsPerHost = defaultMaxIdleConnsPerHost
		transport = optimized
	}
	return &Client{
		BaseURL:    DefaultBaseURL,
		Token:      token,
		HTTP:       &http.Client{Timeout: 30 * time.Second, Transport: transport},
		MaxRetries: 3,
		MaxWait:    90 * time.Second,
		sleep:      sleepCtx,
	}
}

// TokenFromEnv finds a token: $GITHUB_TOKEN, then $GH_TOKEN, then `gh auth token`.
// It returns "" if none is available; unauthenticated calls still work, with low limits.
func TokenFromEnv() string {
	tok, _ := TokenSource()
	return tok
}

// TokenSource reports the token and where it was found.
func TokenSource() (token, source string) {
	for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v, "$" + k
		}
	}
	out, err := exec.Command("gh", "auth", "token").Output()
	if err != nil {
		return "", ""
	}
	tok := strings.TrimSpace(string(out))
	if tok == "" {
		return "", ""
	}
	return tok, "gh auth token"
}

// APIError is a non-2xx response.
type APIError struct {
	Status  int
	Message string
}

func (e *APIError) Error() string { return fmt.Sprintf("github: HTTP %d: %s", e.Status, e.Message) }

// Get fetches path (e.g. "repos/etcd-io/bbolt") with query parameters and decodes JSON into out.
func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	_, err := c.get(ctx, c.url(path, query), out)
	return err
}

// GetHeader fetches path, decodes JSON into out and returns response headers.
func (c *Client) GetHeader(ctx context.Context, path string, query url.Values, out any) (http.Header, error) {
	return c.get(ctx, c.url(path, query), out)
}

// GetAll follows Link: rel="next" pages and returns the items of every page's JSON array.
// maxPages <= 0 means no limit.
func GetAll[T any](ctx context.Context, c *Client, path string, query url.Values, maxPages int) ([]T, error) {
	if query == nil {
		query = url.Values{}
	}
	if query.Get("per_page") == "" {
		query.Set("per_page", "100")
	}
	// GitHub requests up to 100 items per page by default. Reserving that
	// capacity avoids the first-page slice growth/copy on the common path
	// without retaining capacity for unusually large result sets.
	all := make([]T, 0, 100)
	next := c.url(path, query)
	for page := 0; next != "" && (maxPages <= 0 || page < maxPages); page++ {
		var batch []T
		hdr, err := c.get(ctx, next, &batch)
		if err != nil {
			return nil, err
		}
		all = append(all, batch...)
		next = nextLink(hdr.Get("Link"))
	}
	return all, nil
}

func (c *Client) url(path string, query url.Values) string {
	u := strings.TrimRight(c.BaseURL, "/") + "/" + strings.TrimLeft(path, "/")
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	return u
}

// AnonIdentity scopes cache entries of unauthenticated runs. A GitHub login
// cannot contain ":", so it never collides with a real account.
const AnonIdentity = ":anon"

// identityRetry is how long a failed identity lookup bypasses the cache before
// it is tried again, so a transient failure does not disable a long watch.
const identityRetry = time.Minute

// cacheIdentity returns the identity that scopes cache keys, resolving it once
// per client: AnonIdentity without a token, otherwise the login from GET user.
// An empty result means the cache must be bypassed for this request.
func (c *Client) cacheIdentity(ctx context.Context) string {
	c.idMu.Lock()
	defer c.idMu.Unlock()
	if c.identity != "" {
		return c.identity
	}
	if c.Token == "" {
		c.identity = AnonIdentity
		return c.identity
	}
	if !c.idFailed.IsZero() && c.clock().Sub(c.idFailed) < identityRetry {
		return ""
	}
	var u struct {
		Login string `json:"login"`
	}
	if _, err := c.get(WithoutCache(ctx), c.url("user", nil), &u); err != nil || u.Login == "" {
		c.idFailed = c.clock()
		return ""
	}
	c.identity = u.Login
	return c.identity
}

func (c *Client) get(ctx context.Context, rawURL string, out any) (http.Header, error) {
	var cache Cache
	var identity string
	if c.Cache != nil && !flagged(ctx, noCacheKey) {
		if identity = c.cacheIdentity(ctx); identity != "" {
			cache = c.Cache
		}
	}
	var entry CachedResponse
	var have bool
	if cache != nil {
		var fresh bool
		entry, fresh, have = cache.Lookup(identity, rawURL)
		if have && fresh && !flagged(ctx, refreshKey) {
			c.fromCache.Add(1)
			return entryResult(entry, rawURL, out)
		}
	}

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("User-Agent", "dibs-cli")
		if c.Token != "" {
			req.Header.Set("Authorization", "Bearer "+c.Token)
		}
		if have {
			if entry.ETag != "" {
				req.Header.Set("If-None-Match", entry.ETag)
			}
			if entry.LastModified != "" {
				req.Header.Set("If-Modified-Since", entry.LastModified)
			}
		}

		c.sent.Add(1)
		resp, err := c.HTTP.Do(req)
		if err != nil {
			c.errCount.Add(1)
			return nil, err
		}
		// Uncached successful responses can be decoded directly from the
		// transport. The cached path still buffers the body because it must
		// retain the exact bytes for a later conditional request. Avoiding the
		// intermediate byte slice on the hot uncached path reduces peak memory
		// and one full JSON copy for large search responses.
		if cache == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil {
				if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
					resp.Body.Close()
					return nil, fmt.Errorf("github: decoding %s: %w", rawURL, err)
				}
			}
			// Drain any trailing bytes so net/http can reuse the connection.
			_, _ = io.Copy(io.Discard, resp.Body)
			if err := resp.Body.Close(); err != nil {
				return nil, err
			}
			return resp.Header, nil
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			c.errCount.Add(1)
			return nil, err
		}
		if resp.StatusCode >= 400 {
			c.errCount.Add(1)
		}

		switch {
		case resp.StatusCode == http.StatusNotModified && have:
			c.notModified.Add(1)
			entry.StoredAt = c.clock()
			cache.Store(identity, rawURL, entry)
			return entryResult(entry, rawURL, out)
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			if out != nil {
				if err := json.Unmarshal(body, out); err != nil {
					return nil, fmt.Errorf("github: decoding %s: %w", rawURL, err)
				}
			}
			if cache != nil {
				cache.Store(identity, rawURL, CachedResponse{
					Status:       http.StatusOK,
					Body:         body,
					ETag:         resp.Header.Get("ETag"),
					LastModified: resp.Header.Get("Last-Modified"),
					Link:         resp.Header.Get("Link"),
					StoredAt:     c.clock(),
				})
			}
			return resp.Header, nil
		case resp.StatusCode == http.StatusNotFound:
			if cache != nil {
				cache.Store(identity, rawURL, CachedResponse{
					Status:   http.StatusNotFound,
					ETag:     resp.Header.Get("ETag"),
					StoredAt: c.clock(),
				})
			}
			return nil, ErrNotFound
		}

		apiErr := &APIError{Status: resp.StatusCode, Message: errorMessage(body)}
		wait, limited := rateLimitWait(resp, time.Now())
		if !limited || attempt >= c.MaxRetries {
			return nil, apiErr
		}
		if wait > c.MaxWait {
			return nil, fmt.Errorf("%w (rate limit resets in %s; try again later)", apiErr, wait.Round(time.Second))
		}
		if err := c.sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// entryResult answers a request from a stored entry.
func entryResult(e CachedResponse, rawURL string, out any) (http.Header, error) {
	if e.Status == http.StatusNotFound {
		return nil, ErrNotFound
	}
	if out != nil {
		if err := json.Unmarshal(e.Body, out); err != nil {
			return nil, fmt.Errorf("github: decoding cached %s: %w", rawURL, err)
		}
	}
	h := http.Header{}
	if e.Link != "" {
		h.Set("Link", e.Link)
	}
	if e.ETag != "" {
		h.Set("ETag", e.ETag)
	}
	if e.LastModified != "" {
		h.Set("Last-Modified", e.LastModified)
	}
	return h, nil
}

// rateLimitWait reports whether resp is a rate-limit response and how long to wait.
// GitHub signals limits with 403 or 429, plus Retry-After or X-RateLimit-Reset.
func rateLimitWait(resp *http.Response, now time.Time) (time.Duration, bool) {
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusTooManyRequests {
		return 0, false
	}
	if s := resp.Header.Get("Retry-After"); s != "" {
		if secs, err := strconv.Atoi(s); err == nil {
			return time.Duration(secs) * time.Second, true
		}
	}
	if resp.Header.Get("X-RateLimit-Remaining") == "0" {
		if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil {
			d := time.Unix(reset, 0).Sub(now) + time.Second
			return max(d, time.Second), true
		}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return time.Minute, true
	}
	return 0, false // a plain 403 (no permission) is not worth retrying
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextLink(h string) string {
	if m := linkNext.FindStringSubmatch(h); m != nil {
		return m[1]
	}
	return ""
}

func errorMessage(body []byte) string {
	var e struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &e) == nil && e.Message != "" {
		return e.Message
	}
	return strings.TrimSpace(string(body))
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
