// SPDX-License-Identifier: Apache-2.0

// Package config reads and writes dibs's user config file, which holds saved and recent searches.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Version is the schema version this build writes and the newest it reads.
const Version = 1

// MaxRecent is how many recent searches are kept.
const MaxRecent = 10

// Search is a saved search: a name and what you would type after "dibs find".
type Search struct {
	Name  string `json:"name"`
	Query string `json:"query"`
}

// Config is the whole file.
type Config struct {
	Version  int      `json:"version"`
	Default  string   `json:"default,omitempty"` // name of the saved search run at startup
	Searches []Search `json:"searches"`          // in the order they were first saved; never nil when saved
	Recent   []string `json:"recent"`            // newest first, at most MaxRecent; never nil when saved
}

// Store reads and writes the config file at Path.
type Store struct{ Path string }

// DefaultPath is dibs/config.json under os.UserConfigDir().
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "dibs", "config.json"), nil
}

// Load reads the file. A missing file is not an error: it returns an empty
// Config with Version set. A file that is not valid JSON, or whose version is
// newer than Version, is an error that names the file, e.g.
// "config /home/a/.config/dibs/config.json: invalid character ...".
func (s Store) Load() (Config, error) {
	b, err := os.ReadFile(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{Version: Version}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("config %s: %w", s.Path, err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("config %s: %w", s.Path, err)
	}
	if c.Version > Version {
		return Config{}, fmt.Errorf("config %s: version %d is newer than this dibs understands (%d); update dibs", s.Path, c.Version, Version)
	}
	c.Version = Version
	return c, nil
}

// Save writes c atomically: indented JSON (two spaces) with a trailing newline,
// written to a temp file in the same directory (os.CreateTemp), synced, closed
// and renamed over Path. The directory is created (0o700) if missing; the file
// is 0o600. Version is always written as Version; nil slices are written as [].
// On any failure the temp file is removed and the old file is left untouched.
func (s Store) Save(c Config) (err error) {
	c.Version = Version
	if c.Searches == nil {
		c.Searches = []Search{}
	}
	if c.Recent == nil {
		c.Recent = []string{}
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	dir := filepath.Dir(s.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close() // already closed on most paths; the error does not matter here
			_ = os.Remove(tmp.Name())
		}
	}()
	if err = tmp.Chmod(0o600); err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	if _, err = tmp.Write(b); err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	if err = os.Rename(tmp.Name(), s.Path); err != nil {
		return fmt.Errorf("config %s: %w", s.Path, err)
	}
	return nil
}

// AddRecent puts query at the front of Recent (trimmed; empty is ignored),
// removing an earlier copy, and keeps at most MaxRecent.
func (c *Config) AddRecent(query string) {
	query = strings.TrimSpace(query)
	if query == "" {
		return
	}
	rest := slices.DeleteFunc(slices.Clone(c.Recent), func(r string) bool { return r == query })
	c.Recent = append([]string{query}, rest...)
	if len(c.Recent) > MaxRecent {
		c.Recent = c.Recent[:MaxRecent]
	}
}

// SetSearch saves query under name (both trimmed), replacing the query of a
// search with the same name in place, else appending.
func (c *Config) SetSearch(name, query string) {
	name, query = strings.TrimSpace(name), strings.TrimSpace(query)
	// Copy first: a Config is copied by value into saves that may still be running.
	c.Searches = slices.Clone(c.Searches)
	for i := range c.Searches {
		if c.Searches[i].Name == name {
			c.Searches[i].Query = query
			return
		}
	}
	c.Searches = append(c.Searches, Search{Name: name, Query: query})
}

// RemoveSearch deletes the saved search called name, and clears Default if it was that one.
func (c *Config) RemoveSearch(name string) {
	c.Searches = slices.DeleteFunc(slices.Clone(c.Searches), func(s Search) bool { return s.Name == name })
	if c.Default == name {
		c.Default = ""
	}
}

// Lookup returns the saved search called name.
func (c Config) Lookup(name string) (Search, bool) {
	for _, s := range c.Searches {
		if s.Name == name {
			return s, true
		}
	}
	return Search{}, false
}

// Names lists the saved search names in order (for error messages).
func (c Config) Names() []string {
	names := make([]string, len(c.Searches))
	for i, s := range c.Searches {
		names[i] = s.Name
	}
	return names
}

// Startup is the search to run when dibs tui starts without a scope: the
// default saved search, else the most recent search. ok is false when there is neither
// (or Default names a search that no longer exists and Recent is empty).
func (c Config) Startup() (query string, ok bool) {
	if s, found := c.Lookup(c.Default); found && c.Default != "" {
		return s.Query, true
	}
	if len(c.Recent) > 0 {
		return c.Recent[0], true
	}
	return "", false
}
