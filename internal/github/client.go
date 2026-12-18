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
	"time"
)

// DefaultBaseURL is the public GitHub API.
const DefaultBaseURL = "https://api.github.com"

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
	// sleep is replaceable in tests.
	sleep func(context.Context, time.Duration) error
}

// New returns a client for the public API with the given token (may be empty).
func New(token string) *Client {
	return &Client{
		BaseURL:    DefaultBaseURL,
		Token:      token,
		HTTP:       &http.Client{Timeout: 30 * time.Second},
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
	var all []T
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

func (c *Client) get(ctx context.Context, rawURL string, out any) (http.Header, error) {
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

		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}

		switch {
		case resp.StatusCode >= 200 && resp.StatusCode < 300:
			if out != nil {
				if err := json.Unmarshal(body, out); err != nil {
					return nil, fmt.Errorf("github: decoding %s: %w", rawURL, err)
				}
			}
			return resp.Header, nil
		case resp.StatusCode == http.StatusNotFound:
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
