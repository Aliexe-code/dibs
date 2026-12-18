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
