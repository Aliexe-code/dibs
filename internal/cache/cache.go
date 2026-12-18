// SPDX-License-Identifier: Apache-2.0

// Package cache stores GitHub API responses on disk between dibs runs.
//
// Issue data (search, issues, comments, timelines, PRs) is never served
// without asking GitHub first: entries are revalidated with If-None-Match, and
// GitHub does not count a 304 against the rate limit. Slow-moving repo data
// (metadata, contents, latest release, the commit list) is reused for a TTL.
// ClassOf is the only place that knows which endpoint is which.
//
// Entries are keyed by a hash of the authenticated identity and the full URL.
// The token itself is never used in a key or written anywhere. Every failure
// to read or write is treated as a miss: a cache must never break a command.
package cache

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// DefaultMaxBytes is the size cap of the cache directory.
const DefaultMaxBytes = 200 << 20

const processCacheMaxBytes = 8 << 20

// DefaultTTL is how long a TTL-class entry is used without asking GitHub.
const DefaultTTL = 24 * time.Hour

const (
	entrySuffix = ".json"
	tempPrefix  = ".tmp-"
)

// Class says how a URL is cached.
type Class int

const (
	// Revalidate entries are always asked again with If-None-Match. It is the
	// default for unknown URLs.
	Revalidate Class = iota
	// TTL entries are used without asking while younger than the TTL.
	TTL
	// NoStore entries are never stored.
	NoStore
)

// ClassOf classifies a full request URL. It matches on the path suffix, so a
// GitHub Enterprise base such as https://host/api/v3 works too, and ignores
// the query.
func ClassOf(rawURL string) Class {
	u, err := url.Parse(rawURL)
	if err != nil {
		return Revalidate
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	// The first "repos" segment followed by owner and repo starts a repo
	// path. Whatever precedes it is the API base, so a repo named "user" is
	// not mistaken for the identity endpoint.
	for i := 0; i+2 < len(segs); i++ {
		if segs[i] != "repos" {
			continue
		}
		rest := segs[i+3:]
		switch {
		case len(rest) == 0:
			return TTL
		case rest[0] == "contents":
			return TTL
		case len(rest) == 1 && rest[0] == "commits":
			return TTL
		case len(rest) == 2 && rest[0] == "releases" && rest[1] == "latest":
			return TTL
		}
		return Revalidate
	}
	if last := segs[len(segs)-1]; last == "user" || last == "rate_limit" {
		return NoStore
	}
	return Revalidate
}

// Stats describes what is on disk.
type Stats struct {
	Dir     string
	Entries int
	Bytes   int64
}

// Store is an on-disk github.Cache. It is safe for concurrent use.
type Store struct {
	// MaxBytes caps the total size of the entries.
	MaxBytes int64
	// TTL is how long a TTL-class entry stays fresh.
	TTL time.Duration
	// Now is replaceable in tests.
	Now func() time.Time

	dir string

	mu      sync.Mutex
	scanned bool
	size    int64
	mem     map[string]memoryEntry
	memSize int64
}

type memoryEntry struct {
	response github.CachedResponse
	size     int64
	modTime  time.Time
}

var _ github.Cache = (*Store)(nil)

// DefaultDir is os.UserCacheDir()/dibs/http. The dibs directory itself also
// holds other files; nothing outside the http subdirectory is ever touched.
func DefaultDir() (string, error) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "dibs", "http"), nil
}

// Open creates dir (mode 0700) and returns a Store with the default limits.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{MaxBytes: DefaultMaxBytes, TTL: DefaultTTL, Now: time.Now, dir: dir, mem: make(map[string]memoryEntry)}, nil
}

// Key is the hex sha256 of the identity and the URL.
func Key(identity, rawURL string) string {
	sum := sha256.Sum256([]byte(identity + "\n" + rawURL))
	return hex.EncodeToString(sum[:])
}

// file is the on-disk form of an entry.
type file struct {
	Identity string                `json:"identity"`
	URL      string                `json:"url"`
	Response github.CachedResponse `json:"response"`
}

func (s *Store) path(identity, rawURL string) string {
	return s.pathForKey(Key(identity, rawURL))
}

func (s *Store) pathForKey(key string) string {
	return filepath.Join(s.dir, key+entrySuffix)
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Lookup returns the stored response, whether it may be used without asking
// GitHub, and whether there is an entry at all.
func (s *Store) Lookup(identity, rawURL string) (github.CachedResponse, bool, bool) {
	class := ClassOf(rawURL)
	if class == NoStore {
		return github.CachedResponse{}, false, false
	}
	key := Key(identity, rawURL)
	path := s.pathForKey(key)
	fi, err := os.Stat(path)
	if err != nil {
		return github.CachedResponse{}, false, false
	}
	s.mu.Lock()
	if entry, ok := s.mem[key]; ok && entry.size == fi.Size() && entry.modTime.Equal(fi.ModTime()) {
		s.mu.Unlock()
		return s.result(entry.response, class)
	}
	s.mu.Unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return github.CachedResponse{}, false, false
	}
	var f file
	if json.Unmarshal(data, &f) != nil || f.Identity != identity || f.URL != rawURL {
		return github.CachedResponse{}, false, false
	}
	s.mu.Lock()
	s.rememberLocked(key, f.Response, fi.Size(), fi.ModTime())
	s.mu.Unlock()
	return s.result(f.Response, class)
}

func (s *Store) result(r github.CachedResponse, class Class) (github.CachedResponse, bool, bool) {
	age := s.now().Sub(r.StoredAt)
	fresh := class == TTL && age >= 0 && age < s.TTL // a future StoredAt (clock skew) is not fresh
	return r, fresh, true
}

// Store keeps r if the URL's class allows it. Errors are swallowed.
func (s *Store) Store(identity, rawURL string, r github.CachedResponse) {
	class := ClassOf(rawURL)
	switch {
	case class == NoStore:
		return
	case r.Status == 404 && class != TTL:
		return
	case r.Status != 404 && class == Revalidate && r.ETag == "" && r.LastModified == "":
		return
	}
	data, err := json.Marshal(file{Identity: identity, URL: rawURL, Response: r})
	if err != nil {
		return
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.scanLocked()
	key := Key(identity, rawURL)
	dest := s.pathForKey(key)
	var old int64
	if fi, err := os.Stat(dest); err == nil {
		old = fi.Size()
	}
	if err := s.writeAtomic(dest, data); err != nil {
		return
	}
	s.size += int64(len(data)) - old
	s.evictLocked()
	if fi, err := os.Stat(dest); err == nil {
		s.rememberLocked(key, r, fi.Size(), fi.ModTime())
	} else {
		delete(s.mem, key)
	}
}

func (s *Store) rememberLocked(key string, r github.CachedResponse, size int64, modTime time.Time) {
	if s.mem == nil {
		s.mem = make(map[string]memoryEntry)
	}
	if old, ok := s.mem[key]; ok {
		s.memSize -= old.size
		delete(s.mem, key)
	}
	if size > processCacheMaxBytes {
		return
	}
	if s.memSize+size > processCacheMaxBytes {
		clear(s.mem)
		s.memSize = 0
	}
	s.mem[key] = memoryEntry{response: r, size: size, modTime: modTime}
	s.memSize += size
}

func (s *Store) writeAtomic(dest string, data []byte) error {
	tmp, err := os.CreateTemp(s.dir, tempPrefix)
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, os.Chmod(name, 0o600)); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, dest); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

type entryInfo struct {
	path string
	size int64
	mod  time.Time
}

// isEntryName reports whether name looks like <sha256 hex>.json.
func isEntryName(name string) bool {
	hexPart, ok := strings.CutSuffix(name, entrySuffix)
	if !ok || len(hexPart) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(hexPart)
	return err == nil
}

// entries lists the entry files (not temp files) of the directory.
func (s *Store) entries() []entryInfo {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var out []entryInfo
	for _, de := range des {
		name := de.Name()
		if de.IsDir() || !isEntryName(name) {
			continue
		}
		fi, err := de.Info()
		if err != nil {
			continue
		}
		out = append(out, entryInfo{filepath.Join(s.dir, name), fi.Size(), fi.ModTime()})
	}
	return out
}

func (s *Store) scanLocked() {
	if s.scanned {
		return
	}
	s.scanned = true
	s.size = 0
	for _, e := range s.entries() {
		s.size += e.size
	}
}

// evictLocked deletes the oldest entries until the total fits MaxBytes.
func (s *Store) evictLocked() {
	if s.size <= s.MaxBytes {
		return
	}
	es := s.entries()
	sort.Slice(es, func(i, j int) bool { return es[i].mod.Before(es[j].mod) })
	var total int64
	for _, e := range es {
		total += e.size
	}
	for _, e := range es {
		if total <= s.MaxBytes {
			break
		}
		if os.Remove(e.path) == nil {
			total -= e.size
		}
	}
	s.size = total
}

// Stats counts the entry files on disk.
func (s *Store) Stats() (Stats, error) {
	if _, err := os.Stat(s.dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Stats{Dir: s.dir}, nil
		}
		return Stats{}, err
	}
	st := Stats{Dir: s.dir}
	for _, e := range s.entries() {
		st.Entries++
		st.Bytes += e.size
	}
	return st, nil
}

// Clear deletes this store's entry files and stray temp files, nothing else.
func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.mem)
	s.memSize = 0
	des, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var errs []error
	for _, de := range des {
		name := de.Name()
		if de.IsDir() {
			continue
		}
		isTemp := strings.HasPrefix(name, tempPrefix)
		if !isTemp && !isEntryName(name) {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	s.size = 0
	s.scanned = true
	return errors.Join(errs...)
}
