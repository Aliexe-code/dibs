// SPDX-License-Identifier: Apache-2.0

package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

var now = time.Unix(1_700_000_000, 0)

type fake struct {
	userStatus int
	scopes     *string // nil = no header
	rate       map[string]*bucket
	userCalls  atomic.Int32
}

func str(s string) *string { return &s }

func (f *fake) serve(t *testing.T) *github.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user":
			f.userCalls.Add(1)
			if f.userStatus == http.StatusUnauthorized {
				http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
				return
			}
			if f.scopes != nil {
				w.Header().Set("X-OAuth-Scopes", *f.scopes)
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"login": "octocat"})
		case "/rate_limit":
			_ = json.NewEncoder(w).Encode(map[string]any{"resources": f.rate})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return clientFor(srv.URL)
}

func clientFor(url string) *github.Client {
	c := github.New("tok")
	c.BaseURL = url
	c.MaxRetries = 0
	return c
}

func healthyRate() map[string]*bucket {
	reset := now.Add(12 * time.Minute).Unix()
	return map[string]*bucket{
		"core":    {Limit: 5000, Remaining: 4990, Reset: reset},
		"search":  {Limit: 30, Remaining: 30, Reset: reset},
		"graphql": {Limit: 5000, Remaining: 5000, Reset: now.Add(65 * time.Minute).Unix()},
	}
}

func deps(c *github.Client) Deps {
	env := map[string]string{"TERM": "xterm-256color"}
	return Deps{
		GitHub: c, TokenSource: "$GITHUB_TOKEN", IsTerminal: true,
		Getenv:  func(k string) string { return env[k] },
		Version: "v1.2.3", GoVersion: "go1.26", Now: now,
	}
}

func byName(t *testing.T, r Report, name string) Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no check %q in %+v", name, r.Checks)
	return Check{}
}

func names(r Report) string {
	var n []string
	for _, c := range r.Checks {
		n = append(n, c.Name)
	}
	return strings.Join(n, ",")
}

func TestClassicToken(t *testing.T) {
	f := &fake{scopes: str("repo, read:org"), rate: healthyRate()}
	r := Run(context.Background(), deps(f.serve(t)))
	if got := names(r); got != "token,scopes,core,search,graphql,cache,terminal,version" {
		t.Fatalf("order = %s", got)
	}
	if c := byName(t, r, "token"); c.Status != OK || c.Detail != "from $GITHUB_TOKEN, logged in as octocat" {
		t.Errorf("token = %+v", c)
	}
	if c := byName(t, r, "scopes"); c.Status != OK || !strings.Contains(c.Detail, "classic token, scopes: repo, read:org;") {
		t.Errorf("scopes = %+v", c)
	}
	if c := byName(t, r, "core"); c.Detail != "4990/5000 left, resets in 12m" {
		t.Errorf("core = %+v", c)
	}
	if c := byName(t, r, "graphql"); c.Detail != "5000/5000 left, resets in 1h5m" {
		t.Errorf("graphql = %+v", c)
	}
	if r.Failed() {
		t.Error("healthy report failed")
	}
}

func TestEmptyScopes(t *testing.T) {
	f := &fake{scopes: str(""), rate: healthyRate()}
	c := byName(t, Run(context.Background(), deps(f.serve(t))), "scopes")
	if !strings.Contains(c.Detail, "scopes: (none);") {
		t.Errorf("scopes = %+v", c)
	}
}

func TestFineGrainedToken(t *testing.T) {
	f := &fake{rate: healthyRate()}
	c := byName(t, Run(context.Background(), deps(f.serve(t))), "scopes")
	if c.Status != OK || !strings.HasPrefix(c.Detail, "fine-grained or app token") {
		t.Errorf("scopes = %+v", c)
	}
}

func TestInvalidToken(t *testing.T) {
	f := &fake{userStatus: 401, rate: healthyRate()}
	r := Run(context.Background(), deps(f.serve(t)))
	c := byName(t, r, "token")
	if c.Status != Fail || c.Detail != "from $GITHUB_TOKEN: rejected by GitHub (HTTP 401: bad credentials)" {
		t.Errorf("token = %+v", c)
	}
	if strings.Contains(names(r), "scopes") {
		t.Error("scopes present after rejected token")
	}
	if byName(t, r, "core").Status != OK {
		t.Error("rate limits should still be checked")
	}
	if !r.Failed() {
		t.Error("want Failed")
	}
}

func TestNoToken(t *testing.T) {
	rate := healthyRate()
	delete(rate, "graphql")
	rate["core"] = &bucket{Limit: 60, Remaining: 60, Reset: now.Add(time.Hour).Unix()}
	f := &fake{rate: rate}
	d := deps(f.serve(t))
	d.TokenSource = ""
	r := Run(context.Background(), d)
	if f.userCalls.Load() != 0 {
		t.Error("/user was requested without a token")
	}
	if c := byName(t, r, "token"); c.Status != Warn || !strings.HasPrefix(c.Detail, "no token found; unauthenticated requests are limited to 60 an hour") {
		t.Errorf("token = %+v", c)
	}
	if strings.Contains(names(r), "scopes") {
		t.Error("scopes present without token")
	}
	if c := byName(t, r, "core"); c.Status != Warn || c.Detail != "60/60 left, resets in 1h; unauthenticated, so only 60 requests an hour" {
		t.Errorf("core = %+v", c)
	}
	if c := byName(t, r, "graphql"); c.Status != OK || c.Detail != "not available unauthenticated" {
		t.Errorf("graphql = %+v", c)
	}
}

func TestMissingBucketWithToken(t *testing.T) {
	rate := healthyRate()
	delete(rate, "search")
	f := &fake{rate: rate}
	if c := byName(t, Run(context.Background(), deps(f.serve(t))), "search"); c.Status != Warn || c.Detail != "not reported" {
		t.Errorf("search = %+v", c)
	}
}

func TestRateLimitLevels(t *testing.T) {
	rate := healthyRate()
	rate["core"] = &bucket{Limit: 5000, Remaining: 100, Reset: now.Add(30 * time.Second).Unix()}
	rate["search"] = &bucket{Limit: 30, Remaining: 0, Reset: now.Add(-time.Minute).Unix()}
	f := &fake{rate: rate}
	r := Run(context.Background(), deps(f.serve(t)))
	if c := byName(t, r, "core"); c.Status != Warn || c.Detail != "100/5000 left, resets in 0m" {
		t.Errorf("core = %+v", c)
	}
	if c := byName(t, r, "search"); c.Status != Fail || !strings.HasSuffix(c.Detail, "resets in 0m") {
		t.Errorf("search = %+v", c)
	}
	if !r.Failed() {
		t.Error("want Failed")
	}
}

// The warn threshold is "under 10% left": 499/5000 warns, 500/5000 does not.
func TestRateLimitWarnBoundary(t *testing.T) {
	for _, tc := range []struct {
		remaining int
		want      Status
	}{{499, Warn}, {500, OK}} {
		rate := healthyRate()
		rate["core"] = &bucket{Limit: 5000, Remaining: tc.remaining, Reset: now.Add(time.Hour).Unix()}
		f := &fake{rate: rate}
		r := Run(context.Background(), deps(f.serve(t)))
		if c := byName(t, r, "core"); c.Status != tc.want {
			t.Errorf("remaining %d: core = %+v, want %s", tc.remaining, c, tc.want)
		}
	}
}

func TestNoNetwork(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	r := Run(context.Background(), deps(clientFor(url)))
	if c := byName(t, r, "token"); c.Status != Fail || !strings.HasPrefix(c.Detail, "cannot reach GitHub: ") {
		t.Errorf("token = %+v", c)
	}
	for _, n := range []string{"core", "search", "graphql"} {
		if c := byName(t, r, n); c.Status != Fail || !strings.HasPrefix(c.Detail, "cannot read rate limits: ") {
			t.Errorf("%s = %+v", n, c)
		}
	}
	for _, n := range []string{"cache", "terminal", "version"} {
		byName(t, r, n)
	}
	if got := names(r); got != "token,core,search,graphql,cache,terminal,version" {
		t.Errorf("order = %s", got)
	}
}

func TestCache(t *testing.T) {
	f := &fake{rate: healthyRate()}
	d := deps(f.serve(t))
	for _, tc := range []struct {
		bytes int64
		want  string
	}{{512, "/c, 3 entries, 512 B"}, {12595, "/c, 3 entries, 12.3 KiB"}, {4 << 20, "/c, 3 entries, 4.0 MiB"}} {
		d.CacheStats = func() (CacheStats, error) { return CacheStats{Dir: "/c", Entries: 3, Bytes: tc.bytes}, nil }
		if c := byName(t, Run(context.Background(), d), "cache"); c.Status != OK || c.Detail != tc.want {
			t.Errorf("cache = %+v, want %s", c, tc.want)
		}
	}
	if c := byName(t, Run(context.Background(), deps(f.serve(t))), "cache"); c.Detail != "no cache" {
		t.Errorf("nil cache = %+v", c)
	}
	d.CacheStats = func() (CacheStats, error) { return CacheStats{}, errors.New("boom") }
	if c := byName(t, Run(context.Background(), d), "cache"); c.Status != Warn || c.Detail != "cannot read cache: boom" {
		t.Errorf("cache err = %+v", c)
	}
}

func TestTerminal(t *testing.T) {
	f := &fake{rate: healthyRate()}
	c := f.serve(t)
	run := func(tty bool, env map[string]string) Check {
		d := deps(c)
		d.IsTerminal = tty
		d.Getenv = func(k string) string { return env[k] }
		return byName(t, Run(context.Background(), d), "terminal")
	}
	if got := run(true, map[string]string{"TERM": "xterm"}); got.Status != OK || got.Detail != "stdout is a terminal; TERM=xterm; NO_COLOR unset" {
		t.Errorf("tty = %+v", got)
	}
	if got := run(false, map[string]string{"TERM": "xterm"}); got.Status != Warn || got.Detail != "stdout is not a terminal (dibs tui needs one); TERM=xterm; NO_COLOR unset" {
		t.Errorf("pipe = %+v", got)
	}
	if got := run(true, map[string]string{"TERM": "dumb"}); got.Status != Warn {
		t.Errorf("dumb = %+v", got)
	}
	if got := run(true, map[string]string{"NO_COLOR": "1"}); got.Status != OK || got.Detail != "stdout is a terminal; TERM=unset; NO_COLOR set" {
		t.Errorf("no color = %+v", got)
	}
	d := deps(c)
	d.Getenv = nil
	byName(t, Run(context.Background(), d), "terminal")
}

func TestWriteTextGolden(t *testing.T) {
	f := &fake{scopes: str(""), rate: healthyRate()}
	d := deps(f.serve(t))
	d.CacheStats = func() (CacheStats, error) { return CacheStats{Dir: "/c", Entries: 2, Bytes: 2048}, nil }
	var buf bytes.Buffer
	Run(context.Background(), d).WriteText(&buf)
	want := `ok    token     from $GITHUB_TOKEN, logged in as octocat
ok    scopes    classic token, scopes: (none); every dibs command only reads public data, so none is required
ok    core      4990/5000 left, resets in 12m
ok    search    30/30 left, resets in 12m
ok    graphql   5000/5000 left, resets in 1h5m
ok    cache     /c, 2 entries, 2.0 KiB
ok    terminal  stdout is a terminal; TERM=xterm-256color; NO_COLOR unset
ok    version   dibs v1.2.3, built with go1.26
`
	if buf.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", buf.String(), want)
	}
}

func TestJSONRoundTrip(t *testing.T) {
	f := &fake{rate: healthyRate()}
	r := Run(context.Background(), deps(f.serve(t)))
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back Report
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r, back) {
		t.Errorf("round trip changed report:\n%+v\n%+v", r, back)
	}
	if !strings.Contains(string(b), `"status":"ok"`) {
		t.Errorf("json = %s", b)
	}
}

func TestFailed(t *testing.T) {
	if (Report{}).Failed() {
		t.Error("empty failed")
	}
	if (Report{Checks: []Check{{Status: OK}, {Status: Warn}}}).Failed() {
		t.Error("ok+warn failed")
	}
	if !(Report{Checks: []Check{{Status: OK}, {Status: Fail}}}).Failed() {
		t.Error("fail not failed")
	}
}
