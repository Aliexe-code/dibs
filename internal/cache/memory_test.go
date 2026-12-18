// SPDX-License-Identifier: Apache-2.0

package cache

import (
	"fmt"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// The in-process copy of the cache never holds more than processCacheMaxBytes,
// and an entry larger than the cap is not kept in memory at all.
func TestProcessCacheIsBounded(t *testing.T) {
	s := &Store{}
	const size = 1 << 20
	for i := range 3 * processCacheMaxBytes / size {
		s.rememberLocked(fmt.Sprint(i), github.CachedResponse{}, size, time.Time{})
		if s.memSize > processCacheMaxBytes {
			t.Fatalf("after %d entries memSize = %d, over the %d cap", i+1, s.memSize, processCacheMaxBytes)
		}
		var sum int64
		for _, e := range s.mem {
			sum += e.size
		}
		if sum != s.memSize {
			t.Fatalf("memSize = %d, entries add up to %d", s.memSize, sum)
		}
	}
	s.rememberLocked("huge", github.CachedResponse{}, processCacheMaxBytes+1, time.Time{})
	if _, ok := s.mem["huge"]; ok {
		t.Error("an entry over the cap was kept in memory")
	}
	// Replacing a key does not count it twice.
	s = &Store{}
	s.rememberLocked("k", github.CachedResponse{}, size, time.Time{})
	s.rememberLocked("k", github.CachedResponse{}, size, time.Time{})
	if s.memSize != size || len(s.mem) != 1 {
		t.Errorf("after replacing a key: memSize = %d, entries = %d", s.memSize, len(s.mem))
	}
}
