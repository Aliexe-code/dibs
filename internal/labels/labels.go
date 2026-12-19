// SPDX-License-Identifier: Apache-2.0

// Package labels decides which of an issue's labels matter most and how many
// of them fit a table column, so the CLI and the terminal UI agree.
package labels

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/Aliexe-code/dibs/internal/textfmt"
)

// Kind is what a label says about an issue. Kinds are declared in display
// order: the most useful to someone looking for work comes first.
type Kind int

const (
	GoodFirst Kind = iota // good first issue
	HelpWanted
	Bug     // bug, regression
	Feature // feature, enhancement
	Docs    // documentation
	Other   // everything else
)

// Sep separates two labels in a table cell.
const Sep = ", "

// MaxWidth is the widest a table should make its LABELS column. It fits "good
// first issue, help wanted"; more would cost every title for a few long lists.
const MaxWidth = 32

// None is the cell of an issue without labels.
const None = "-"

// KindOf classifies a label by its words, whatever the case, separators or
// prefix: "good-first-issue", "kind/bug", "type: bug", "C-enhancement".
func KindOf(label string) Kind {
	words := strings.FieldsFunc(strings.ToLower(label), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	has := func(any ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(any, w) })
	}
	joined := strings.Join(words, "")
	switch {
	case has("no", "not", "non"): // "not a bug", "no-docs-needed"
		return Other
	case strings.Contains(joined, "goodfirst"):
		return GoodFirst
	case strings.Contains(joined, "helpwanted"):
		return HelpWanted
	case has("bug", "bugs", "regression", "regressions"):
		return Bug
	case has("feature", "features", "enhancement", "enhancements"):
		return Feature
	case has("documentation", "docs", "doc"):
		return Docs
	}
	return Other
}

// Order returns the labels, each on one line, with the most useful first.
// Labels of the same kind keep their order. The input is not changed.
func Order(labels []string) []string {
	out := make([]string, len(labels))
	for i, l := range labels {
		out[i] = textfmt.OneLine(l)
	}
	slices.SortStableFunc(out, func(a, b string) int { return cmp.Compare(KindOf(a), KindOf(b)) })
	return out
}

// Fit returns the leading labels of an ordered list that fit whole into w
// cells, and how many are left out. The "+2" for the rest is counted in w.
// width measures a string the way the caller's table does.
func Fit(ordered []string, w int, width func(string) int) (shown []string, rest int) {
	for n := len(ordered); n > 0; n-- {
		if width(Text(ordered[:n], len(ordered)-n)) <= w {
			return ordered[:n], len(ordered) - n
		}
	}
	return nil, len(ordered)
}

// Text is the plain cell for a Fit result: "bug, docs +2", or None.
func Text(shown []string, rest int) string {
	s := strings.Join(shown, Sep)
	switch {
	case rest == 0 && s == "":
		return None
	case rest == 0:
		return s
	case s == "":
		return More(rest)
	}
	return s + " " + More(rest)
}

// More is the marker for labels that did not fit: "+2".
func More(rest int) string { return fmt.Sprintf("+%d", rest) }
