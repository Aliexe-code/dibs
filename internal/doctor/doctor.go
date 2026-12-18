// SPDX-License-Identifier: Apache-2.0

// Package doctor diagnoses a dibs setup: token, rate limits, cache and terminal.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// Status is the outcome of one check.
type Status string

const (
	OK   Status = "ok"
	Warn Status = "warn"
	Fail Status = "fail"
)

// Check is one diagnostic result.
type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
}

// Report is the ordered list of checks.
type Report struct {
	Checks []Check `json:"checks"`
}

// Failed reports whether any check failed.
func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

// WriteText prints one line per check.
func (r Report) WriteText(w io.Writer) {
	for _, c := range r.Checks {
		fmt.Fprintf(w, "%-5s %-9s %s\n", c.Status, c.Name, c.Detail)
	}
}

// CacheStats describes the on-disk cache.
type CacheStats struct {
	Dir     string
	Entries int
	Bytes   int64
}

// Deps is everything Run needs from the outside world.
type Deps struct {
	GitHub      *github.Client
	TokenSource string
	Getenv      func(string) string
	IsTerminal  bool
	CacheStats  func() (CacheStats, error)
	Version     string
	GoVersion   string
	Now         time.Time
}

// rateBuckets are the rate-limit buckets doctor reports, in output order.
var rateBuckets = []string{"core", "search", "graphql"}

type bucket struct {
	Limit     int   `json:"limit"`
	Remaining int   `json:"remaining"`
	Reset     int64 `json:"reset"`
}

// Run performs every check. It never fails: problems become Fail or Warn checks.
func Run(ctx context.Context, d Deps) Report {
	var r Report
	add := func(name string, s Status, detail string) {
		r.Checks = append(r.Checks, Check{Name: name, Status: s, Detail: detail})
	}
	hasToken := d.TokenSource != ""

	if !hasToken {
		add("token", Warn, "no token found; unauthenticated requests are limited to 60 an hour (set $GITHUB_TOKEN or run gh auth login)")
	} else {
		var u struct {
			Login string `json:"login"`
		}
		h, err := d.GitHub.GetHeader(ctx, "user", nil, &u)
		var apiErr *github.APIError
		switch {
		case err == nil:
			add("token", OK, fmt.Sprintf("from %s, logged in as %s", d.TokenSource, u.Login))
			if scopes, ok := h["X-Oauth-Scopes"]; ok {
				s := strings.TrimSpace(strings.Join(scopes, ", "))
				if s == "" {
					s = "(none)"
				}
				add("scopes", OK, "classic token, scopes: "+s+"; every dibs command only reads public data, so none is required")
			} else {
				add("scopes", OK, "fine-grained or app token; public read access is all dibs needs")
			}
		case errors.As(err, &apiErr) && apiErr.Status == 401:
			// The API message is not echoed: it could carry credentials.
			add("token", Fail, fmt.Sprintf("from %s: rejected by GitHub (%s)", d.TokenSource, describe(err)))
		case errors.As(err, &apiErr):
			add("token", Fail, fmt.Sprintf("from %s: GitHub answered %s", d.TokenSource, describe(err)))
		default:
			add("token", Fail, "cannot reach GitHub: "+err.Error())
		}
	}

	var rl struct {
		Resources map[string]*bucket `json:"resources"`
	}
	if _, err := d.GitHub.GetHeader(ctx, "rate_limit", nil, &rl); err != nil {
		for _, n := range rateBuckets {
			add(n, Fail, "cannot read rate limits: "+describe(err))
		}
	} else {
		for _, n := range rateBuckets {
			b := rl.Resources[n]
			switch {
			case b == nil && !hasToken:
				add(n, OK, "not available unauthenticated")
			case b == nil:
				add(n, Warn, "not reported")
			default:
				s := OK
				if b.Remaining == 0 {
					s = Fail
				} else if b.Remaining*10 < b.Limit {
					s = Warn
				}
				detail := fmt.Sprintf("%d/%d left, resets in %s", b.Remaining, b.Limit, resetIn(b.Reset, d.Now))
				if n == "core" && !hasToken {
					detail += "; unauthenticated, so only 60 requests an hour"
					if s == OK {
						s = Warn
					}
				}
				add(n, s, detail)
			}
		}
	}

	if d.CacheStats == nil {
		add("cache", OK, "no cache")
	} else if cs, err := d.CacheStats(); err != nil {
		add("cache", Warn, "cannot read cache: "+err.Error())
	} else {
		add("cache", OK, fmt.Sprintf("%s, %d entries, %s", cs.Dir, cs.Entries, humanBytes(cs.Bytes)))
	}

	getenv := d.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	term := getenv("TERM")
	termShown := term
	if termShown == "" {
		termShown = "unset"
	}
	noColor := "unset"
	if getenv("NO_COLOR") != "" {
		noColor = "set"
	}
	detail := "stdout is a terminal"
	if !d.IsTerminal {
		detail = "stdout is not a terminal (dibs tui needs one)"
	}
	detail += fmt.Sprintf("; TERM=%s; NO_COLOR %s", termShown, noColor)
	ts := OK
	if !d.IsTerminal || term == "dumb" {
		ts = Warn
	}
	add("terminal", ts, detail)

	add("version", OK, fmt.Sprintf("dibs %s, built with %s", d.Version, d.GoVersion))
	return r
}

// describe renders err for output. For a 401 the API message is dropped: it
// could carry credentials, and "bad credentials" is all it ever says.
func describe(err error) string {
	var apiErr *github.APIError
	if errors.As(err, &apiErr) && apiErr.Status == 401 {
		return "HTTP 401: bad credentials"
	}
	return err.Error()
}

func resetIn(reset int64, now time.Time) string {
	dur := time.Unix(reset, 0).Sub(now)
	if dur < time.Minute {
		return "0m"
	}
	s := strings.TrimSuffix(dur.Round(time.Minute).String(), "0s") // "1h5m0s" -> "1h5m"
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m") // "2h0m" -> "2h"
	}
	return s
}

func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}
