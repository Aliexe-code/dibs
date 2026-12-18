// SPDX-License-Identifier: Apache-2.0

package textfmt

import (
	"testing"
	"time"
)

func TestAge(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		45 * time.Minute: "45m", 59 * time.Minute: "59m", time.Hour: "1h", 3 * time.Hour: "3h",
		23*time.Hour + 59*time.Minute: "23h", 24 * time.Hour: "1d", 12 * 24 * time.Hour: "12d", -time.Minute: "0m",
	} {
		if got := Age(now, now.Add(-d)); got != want {
			t.Errorf("Age(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestOneLine(t *testing.T) {
	if got := OneLine("  a\tb\n\n c  "); got != "a b c" {
		t.Errorf("OneLine = %q", got)
	}
}
