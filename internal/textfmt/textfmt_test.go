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

func TestAgo(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		t    time.Time
		want string
	}{
		{time.Time{}, "-"}, {now.Add(-10 * time.Minute), "just now"}, {now.Add(-5 * time.Hour), "5h ago"},
		{now.Add(-10 * 24 * time.Hour), "10d ago"}, {now.Add(-90 * 24 * time.Hour), "3mo ago"},
		{now.Add(-800 * 24 * time.Hour), "2y ago"},
	} {
		if got := Ago(now, tc.t); got != tc.want {
			t.Errorf("Ago = %q, want %q", got, tc.want)
		}
	}
}

func TestNumberFormats(t *testing.T) {
	if Pct(-1) != "-" || Pct(0.844) != "84%" || Days(-1) != "-" || Days(1.64) != "1.6d" || Compact(950) != "950" || Compact(9900) != "9.9k" {
		t.Error("number formats changed")
	}
}

func TestBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1 << 20: "1.0 MiB", 200 << 20: "200.0 MiB"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}
