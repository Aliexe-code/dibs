// SPDX-License-Identifier: Apache-2.0

// Package watch polls find.Run and announces issues the moment they become
// free, remembering which ones it has already announced.
package watch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
	"github.com/Aliexe-code/dibs/internal/github"
)

// Options controls Run. The zero value polls until ctx is cancelled, in
// memory only.
type Options struct {
	Interval         time.Duration                              // time between polls; 0 means 10m
	Polls            int                                        // stop after N polls; 0 means run until ctx is cancelled
	StatePath        string                                     // JSON file remembering announced issues; "" means in memory only
	AnnounceExisting bool                                       // also announce issues that are already free on the very first poll
	OnError          func(error)                                // poll errors; nil means Run returns the first poll error
	Now              func() time.Time                           // nil means time.Now
	Sleep            func(context.Context, time.Duration) error // nil means a real, ctx-aware sleep
	Find             find.Options                               // passed to every find.Run (retries, request budget per poll, progress)
	OnPoll           func(poll int, res find.Result)            // called after each successful poll; nil means none
}

// Poll is the outcome of one successful poll.
type Poll struct {
	N       int            // attempt number, counting failed attempts, as "poll 3" in the CLI
	At      time.Time      // when the poll started
	First   bool           // the first poll for a state file that did not exist yet
	New     []check.Report // issues that became free since the last poll, in find's order
	Current []Found        // every free issue of this poll, in find's order
	Result  find.Result    // the whole scan: Summary, Failed, Partial, Unchecked
}

// Found is an issue that is free now, and when watch first saw it free.
type Found struct {
	Report check.Report
	Since  time.Time
}

// StateError is a failure to read or write the state file. Run returns it
// instead of reporting it as a poll failure, because the next poll would fail
// the same way; a caller driving Poller itself (the TUI) shows it and keeps
// going.
type StateError struct{ Err error }

func (e *StateError) Error() string { return e.Err.Error() }
func (e *StateError) Unwrap() error { return e.Err }

// Poller applies watch's state rules one poll at a time. Run loops over it,
// and the TUI steps it from a tea command, so both share one implementation.
// It is not safe for concurrent use.
type Poller struct {
	c    *github.Client
	q    find.Query
	opts Options
	now  func() time.Time

	loaded   bool
	seen     map[string]time.Time
	firstRun bool
	attempts int
}

// NewPoller builds a poller for q. It reads the state file on the first poll,
// not here, so construction does no I/O. Only StatePath, AnnounceExisting and
// Find of opts are used; Interval, Polls, Sleep, OnError and OnPoll belong to
// Run.
func NewPoller(c *github.Client, q find.Query, opts Options) *Poller {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Poller{c: c, q: q, opts: opts, now: now}
}

// Poll runs one poll. A failed scan is returned as is and leaves the state
// untouched; a state file failure is a *StateError. Cancelling ctx during the
// poll returns ctx.Err().
//
// The state is saved before Poll returns, so the caller can announce New
// afterwards without the next poll announcing it again.
func (p *Poller) Poll(ctx context.Context, progress func(find.Progress)) (Poll, error) {
	unlock, err := acquireStateLock(ctx, p.opts.StatePath)
	if err != nil {
		return Poll{}, &StateError{Err: err}
	}
	defer unlock()
	if !p.loaded {
		seen, first, err := loadState(p.opts.StatePath)
		if err != nil {
			return Poll{}, &StateError{Err: err}
		}
		p.seen, p.firstRun, p.loaded = seen, first, true
	}
	p.attempts++
	now := p.now()
	q := p.q
	// Find more issues than the list shows, so issues don't flicker in and out
	// of the result because of truncation.
	q.Limit = 100
	findOpts := p.opts.Find
	findOpts.Progress = progress
	res, err := find.Run(ctx, p.c, q, now, findOpts)
	if err != nil {
		return Poll{}, err
	}

	poll := Poll{N: p.attempts, At: now, First: p.firstRun, Result: res}
	if !poll.First || p.opts.AnnounceExisting {
		for _, cand := range res.Candidates {
			if _, ok := p.seen[cand.URL]; !ok {
				poll.New = append(poll.New, cand)
			}
		}
	}

	newSeen := make(map[string]time.Time, len(res.Candidates))
	// An issue that failed to load, or was not checked because of the request
	// budget, is unknown rather than gone: keep what we knew, or it would be
	// announced again once it loads.
	keep := func(url string) {
		if at, ok := p.seen[url]; ok {
			newSeen[url] = at
		}
	}
	for _, f := range res.Failed {
		keep(f.URL)
	}
	if res.Partial {
		for url := range p.seen {
			keep(url)
		}
	}
	for _, cand := range res.Candidates {
		if at, ok := p.seen[cand.URL]; ok {
			newSeen[cand.URL] = at
		} else {
			newSeen[cand.URL] = now
		}
	}
	poll.Current = make([]Found, 0, len(res.Candidates))
	for _, cand := range res.Candidates {
		poll.Current = append(poll.Current, Found{Report: cand, Since: newSeen[cand.URL]})
	}

	// Remember the poll before saving: if the file cannot be written, the next
	// poll must not announce the same issues again.
	p.seen, p.firstRun = newSeen, false
	if p.opts.StatePath != "" {
		if err := saveState(p.opts.StatePath, newSeen); err != nil {
			return Poll{}, &StateError{Err: err}
		}
	}
	return poll, nil
}

// Lock timing; variables so tests can shorten them. The holder refreshes the
// lock file's mtime every lockHeartbeat, and a waiter treats a lock that has
// not been refreshed for lockStaleAfter as left behind by a watch that crashed
// or was killed, and takes it over instead of waiting forever.
var (
	lockHeartbeat  = 10 * time.Second
	lockStaleAfter = 2 * time.Minute
)

// acquireStateLock serializes the read/scan/write transaction shared by the
// CLI and TUI. The lock file is created exclusively, kept fresh while held and
// removed after Poll; callers waiting for a live holder retry until their
// context is cancelled, and take over a stale lock.
func acquireStateLock(ctx context.Context, path string) (func(), error) {
	if path == "" {
		return func() {}, nil
	}
	lockPath := path + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("watch: save state lock %s: %w", path, err)
	}
	for {
		f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			f.Close()
			return holdLock(lockPath), nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, fmt.Errorf("watch: save state lock %s: %w", path, err)
		}
		if fi, err := os.Stat(lockPath); err == nil && time.Since(fi.ModTime()) > lockStaleAfter {
			// The holder stopped refreshing it: it is gone. Two waiters may
			// both remove it; at worst two polls overlap once, and the state
			// file is replaced atomically either way.
			_ = os.Remove(lockPath)
			continue
		}
		t := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil, ctx.Err()
		case <-t.C:
		}
	}
}

// holdLock refreshes lockPath until the returned unlock removes it.
func holdLock(lockPath string) func() {
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(lockHeartbeat)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				now := time.Now()
				_ = os.Chtimes(lockPath, now, now)
			}
		}
	}()
	return func() {
		close(done)
		<-stopped
		_ = os.Remove(lockPath)
	}
}

// Run polls q until Polls is reached or ctx is cancelled, calling emit for
// every newly-free issue, in find's order. It overrides q.Limit with 100 so
// issues don't flicker in and out of the result because of truncation.
func Run(ctx context.Context, c *github.Client, q find.Query, opts Options, emit func(check.Report)) error {
	sleepFn := opts.Sleep
	if sleepFn == nil {
		sleepFn = sleepCtx
	}
	interval := opts.Interval
	if interval == 0 {
		interval = 10 * time.Minute
	}
	p := NewPoller(c, q, opts)

	for poll := 1; ; poll++ {
		res, err := p.Poll(ctx, opts.Find.Progress)
		if err != nil {
			if ctx.Err() != nil {
				return nil // cancelled mid-poll (Ctrl-C): a clean stop, not a poll failure
			}
			var stateErr *StateError
			if errors.As(err, &stateErr) || opts.OnError == nil {
				return err
			}
			opts.OnError(err)
		} else {
			if emit != nil {
				for _, rep := range res.New {
					emit(rep)
				}
			}
			if opts.OnPoll != nil {
				opts.OnPoll(res.N, res.Result)
			}
		}
		if opts.Polls > 0 && poll >= opts.Polls {
			return nil
		}
		if err := sleepFn(ctx, interval); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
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

type state struct {
	Version int                  `json:"version"`
	Seen    map[string]time.Time `json:"seen"`
}

func loadState(path string) (map[string]time.Time, bool, error) {
	if path == "" {
		return map[string]time.Time{}, true, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]time.Time{}, true, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("watch: load state %s: %w", path, err)
	}
	var s state
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, false, fmt.Errorf("watch: corrupt state %s: %w", path, err)
	}
	if s.Version != 1 {
		return nil, false, fmt.Errorf("watch: corrupt state %s: unsupported version %d", path, s.Version)
	}
	if s.Seen == nil {
		s.Seen = map[string]time.Time{}
	}
	return s.Seen, false, nil
}

func saveState(path string, seen map[string]time.Time) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("watch: save state %s: %w", path, err)
	}
	data, err := json.Marshal(state{Version: 1, Seen: seen})
	if err != nil {
		return fmt.Errorf("watch: save state %s: %w", path, err)
	}
	tmp, err := os.CreateTemp(dir, ".watch-*.tmp")
	if err != nil {
		return fmt.Errorf("watch: save state %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("watch: save state %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("watch: save state %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("watch: save state %s: %w", path, err)
	}
	return nil
}
