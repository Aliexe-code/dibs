// SPDX-License-Identifier: Apache-2.0

// Package textfmt holds the small text formatters shared by the CLI commands
// and the terminal UI.
package textfmt

import (
	"fmt"
	"strings"
	"time"
)

// Age formats how long ago t was, compactly: 45m, 3h, 12d.
func Age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", max(int(d.Minutes()), 0))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

// OneLine flattens every run of whitespace, newlines included, to one space.
func OneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Ago formats how long ago t was in words: "just now", "5h ago", "12d ago",
// "3mo ago", "2y ago". The zero time is "-".
func Ago(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return "just now"
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	case d < 730*24*time.Hour:
		return fmt.Sprintf("%dmo ago", int(d.Hours()/24/30))
	}
	return fmt.Sprintf("%dy ago", int(d.Hours()/24/365))
}

// Pct formats a 0..1 ratio as a percentage; a negative ratio means "no data" and is "-".
func Pct(f float64) string {
	if f < 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", f*100)
}

// Days formats a number of days with one decimal; a negative value means "no data" and is "-".
func Days(d float64) string {
	if d < 0 {
		return "-"
	}
	return fmt.Sprintf("%.1fd", d)
}

// Compact formats a count, abbreviating thousands: 950, 9.9k.
func Compact(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprint(n)
}

// Bytes formats a size in bytes: 512 B, 1.5 KiB, 200.0 MiB.
func Bytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1024*1024))
	}
}
