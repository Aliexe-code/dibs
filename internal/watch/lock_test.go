// SPDX-License-Identifier: Apache-2.0

package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/github"
)

// A lock file left behind by a watch that crashed or was killed must not make
// every later watch for the same query wait forever.
func TestRunStaleLockIsTakenOver(t *testing.T) {
	fake := &fakeGitHub{items: []github.Issue{issue("o/r", 1, "First bug", daysAgo(5))}}
	c := fake.client(t)
	statePath := filepath.Join(t.TempDir(), "state.json")
	lockPath := statePath + ".lock"
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := Run(ctx, c, findQuery(), Options{Polls: 1, StatePath: statePath, Now: fixedNow}, func(check.Report) {})
	if err != nil {
		t.Fatalf("Run = %v, want the stale lock taken over", err)
	}
	if ctx.Err() != nil {
		t.Fatal("Run waited for the stale lock until the deadline")
	}
	if _, err := os.Stat(statePath); err != nil {
		t.Fatalf("state file not written: %v", err)
	}
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lock file left behind: %v", err)
	}
}

// A lock whose holder is alive (fresh mtime) is still respected.
func TestPollWaitsForLiveLock(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(statePath+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := acquireStateLock(ctx, statePath)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("acquireStateLock = %v, want to wait for the live holder until ctx ends", err)
	}
}

// The holder refreshes the lock while it works, so a long poll is not
// mistaken for a dead one.
func TestLockHeartbeat(t *testing.T) {
	defer setLockTiming(t, 20*time.Millisecond, time.Hour)()
	statePath := filepath.Join(t.TempDir(), "state.json")
	lockPath := statePath + ".lock"
	unlock, err := acquireStateLock(context.Background(), statePath)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		fi, err := os.Stat(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(fi.ModTime()) < time.Minute {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("lock mtime never refreshed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	unlock()
	if _, err := os.Stat(lockPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unlock left the lock file: %v", err)
	}
}

func setLockTiming(t *testing.T, heartbeat, staleAfter time.Duration) func() {
	t.Helper()
	h, s := lockHeartbeat, lockStaleAfter
	lockHeartbeat, lockStaleAfter = heartbeat, staleAfter
	return func() { lockHeartbeat, lockStaleAfter = h, s }
}
