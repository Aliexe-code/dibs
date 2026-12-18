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

type state struct {
	Version int                  `json:"version"`
	Seen    map[string]time.Time `json:"seen"`
}

// Run polls q until Polls is reached or ctx is cancelled, calling emit for
// every newly-free issue, in find's order. It overrides q.Limit with 100 so
// issues don't flicker in and out of the result because of truncation.
func Run(ctx context.Context, c *github.Client, q find.Query, opts Options, emit func(check.Report)) error {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	sleepFn := opts.Sleep
	if sleepFn == nil {
		sleepFn = sleepCtx
	}
	interval := opts.Interval
	if interval == 0 {
		interval = 10 * time.Minute
	}

	seen, firstRun, err := loadState(opts.StatePath)
	if err != nil {
		return err
	}
	q.Limit = 100

	for poll := 1; ; poll++ {
		now := nowFn()
		res, err := find.Run(ctx, c, q, now, opts.Find)
		if err != nil {
			if ctx.Err() != nil {
				return nil // cancelled mid-poll (Ctrl-C): a clean stop, not a poll failure
			}
			if opts.OnError == nil {
				return err
			}
			opts.OnError(err)
		} else {
			suppress := firstRun && !opts.AnnounceExisting
			if !suppress && emit != nil {
				for _, cand := range res.Candidates {
					if _, ok := seen[cand.URL]; !ok {
						emit(cand)
					}
				}
			}
			newSeen := make(map[string]time.Time, len(res.Candidates))
			// An issue that failed to load, or was not checked because of the
			// request budget, is unknown rather than gone: keep what we knew,
			// or it would be announced again once it loads.
			keep := func(url string) {
				if at, ok := seen[url]; ok {
					newSeen[url] = at
				}
			}
			for _, f := range res.Failed {
				keep(f.URL)
			}
			if res.Partial {
				for url := range seen {
					keep(url)
				}
			}
			for _, cand := range res.Candidates {
				if at, ok := seen[cand.URL]; ok {
					newSeen[cand.URL] = at
				} else {
					newSeen[cand.URL] = now
				}
			}
			seen = newSeen
			firstRun = false
			if opts.StatePath != "" {
				if err := saveState(opts.StatePath, seen); err != nil {
					return err
				}
			}
			if opts.OnPoll != nil {
				opts.OnPoll(poll, res)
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
