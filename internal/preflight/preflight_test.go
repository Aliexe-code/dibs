// SPDX-License-Identifier: Apache-2.0

package preflight

import (
	"context"
	"errors"
	"testing"
)

func TestRunCleanRepository(t *testing.T) {
	got := run(context.Background(), ".", func(_ context.Context, _ string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			if len(args) > 1 && args[1] == "--show-toplevel" {
				return "/repo", nil
			}
			return "origin/feature", nil
		case "status":
			return "", nil
		case "branch":
			return "feature", nil
		}
		return "", errors.New("unexpected git command")
	})
	if got.Failed() || len(got.Checks) != 4 {
		t.Fatalf("report = %+v", got)
	}
}

func TestRunRejectsDirtyRepository(t *testing.T) {
	got := run(context.Background(), ".", func(_ context.Context, _ string, args ...string) (string, error) {
		switch args[0] {
		case "rev-parse":
			return "/repo", nil
		case "status":
			return " M file.go", nil
		case "branch":
			return "feature", nil
		}
		return "", errors.New("no upstream")
	})
	if !got.Failed() || got.Checks[1].Detail != "uncommitted or untracked changes present" {
		t.Fatalf("report = %+v", got)
	}
}
