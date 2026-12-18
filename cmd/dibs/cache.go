// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/Aliexe-code/dibs/internal/cache"
	"github.com/Aliexe-code/dibs/internal/doctor"
)

const cacheHelp = `Usage: dibs cache <info|clear> [flags]

Manage the on-disk cache of GitHub responses.

  info   [--json]  Show where the cache lives, how many entries it holds and its size.
  clear            Delete every cached response.

Issue data is always rechecked with GitHub, so the cache never makes a
verdict stale. Use --refresh on any command to recheck slow repo data too,
or --no-cache to skip the cache for one run.
`

// cacheOpen opens the response cache. Tests replace it so they never touch the
// real user cache.
var cacheOpen = func() (*cache.Store, error) {
	dir, err := cache.DefaultDir()
	if err != nil {
		return nil, err
	}
	return cache.Open(dir)
}

// doctorCacheStats reports the cache for dibs doctor.
func doctorCacheStats() (doctor.CacheStats, error) {
	s, err := cacheOpen()
	if err != nil {
		return doctor.CacheStats{}, err
	}
	st, err := s.Stats()
	if err != nil {
		return doctor.CacheStats{}, err
	}
	return doctor.CacheStats{Dir: st.Dir, Entries: st.Entries, Bytes: st.Bytes}, nil
}

func runCache(_ context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, cacheHelp)
		return errUsage
	}
	switch sub, rest := args[0], args[1:]; sub {
	case "info":
		return runCacheInfo(rest, stdout, stderr)
	case "clear":
		return runCacheClear(rest, stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, cacheHelp)
		return nil
	default:
		fmt.Fprintf(stderr, "dibs cache: unknown subcommand %q\n\n%s", sub, cacheHelp)
		return errUsage
	}
}

func runCacheInfo(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("cache info", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print JSON instead of text")
	fs.Usage = func() { fmt.Fprint(stderr, cacheHelp); fs.PrintDefaults() }
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}
	s, err := cacheOpen()
	if err != nil {
		return fmt.Errorf("opening cache: %w", err)
	}
	st, err := s.Stats()
	if err != nil {
		return err
	}
	if *asJSON {
		return encodeJSON(stdout, struct {
			Dir      string `json:"dir"`
			Entries  int    `json:"entries"`
			Bytes    int64  `json:"bytes"`
			MaxBytes int64  `json:"max_bytes"`
		}{st.Dir, st.Entries, st.Bytes, s.MaxBytes})

	}
	fmt.Fprintf(stdout, "location  %s\nentries   %d\nsize      %s (limit %s)\n",
		st.Dir, st.Entries, humanSize(st.Bytes), humanSize(s.MaxBytes))
	return nil
}

func runCacheClear(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("cache clear", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { fmt.Fprint(stderr, cacheHelp); fs.PrintDefaults() }
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}
	s, err := cacheOpen()
	if err != nil {
		return fmt.Errorf("opening cache: %w", err)
	}
	before, err := s.Stats()
	if err != nil {
		return err
	}
	if err := s.Clear(); err != nil {
		return err
	}
	after, err := s.Stats()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "removed %d cache entries (%s)\n", before.Entries-after.Entries, humanSize(before.Bytes-after.Bytes))
	return nil
}

func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}
