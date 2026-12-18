// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/check"
	"github.com/Aliexe-code/dibs/internal/find"
)

// splitArgs splits a search line into arguments the way a POSIX shell would for
// plain words: whitespace separates; '...' is literal; "..." allows \" and \;
// a backslash outside quotes escapes the next character. An unterminated
// quote is an error ("unterminated \" quote").
func splitArgs(line string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inWord := false // an argument has started, even if it is still empty ("")
	runes := []rune(line)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if inWord {
				args = append(args, cur.String())
				cur.Reset()
				inWord = false
			}
		case r == '\\' && i+1 < len(runes):
			i++
			cur.WriteRune(runes[i])
			inWord = true
		case r == '\'' || r == '"':
			end, text, err := quoted(runes, i)
			if err != nil {
				return nil, err
			}
			cur.WriteString(text)
			inWord, i = true, end
		default:
			cur.WriteRune(r)
			inWord = true
		}
	}
	if inWord {
		args = append(args, cur.String())
	}
	return args, nil
}

// quoted reads the quoted text that opens at runes[start] and returns the index
// of the closing quote with the text between the quotes.
func quoted(runes []rune, start int) (end int, text string, err error) {
	q := runes[start]
	var b strings.Builder
	for i := start + 1; i < len(runes); i++ {
		switch r := runes[i]; {
		case r == q:
			return i, b.String(), nil
		case q == '"' && r == '\\' && i+1 < len(runes) && (runes[i+1] == '"' || runes[i+1] == '\\'):
			i++
			b.WriteRune(runes[i])
		default:
			b.WriteRune(r)
		}
	}
	return 0, "", fmt.Errorf("unterminated %c quote", q)
}

// parseQueryLine parses what you would type after "dibs find" (scopes and the
// query flags, plus --limit) into a query, using the same flag definitions as the CLI
// (addQueryFlags). limit is the default for --limit. Errors are one line and
// say what is wrong: the flag package's message ("flag provided but not
// defined: -nope"), "give at least one scope, for example org:etcd-io",
// "--stale-days must be more than 0", "--limit must be more than 0".
// -h/--help is an error too ("type what you would type after dibs find").
func parseQueryLine(line string, limit int) (find.Query, error) {
	args, err := splitArgs(line)
	if err != nil {
		return find.Query{}, err
	}
	fs := flag.NewFlagSet("find", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	buildQuery := addQueryFlags(fs)
	lim := fs.Int("limit", limit, "max candidates returned")
	scopes, err := parseArgs(fs, args)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return find.Query{}, errors.New("type what you would type after dibs find")
	case err != nil:
		return find.Query{}, errors.New(firstLine(err.Error()))
	case len(scopes) == 0:
		return find.Query{}, errors.New("give at least one scope, for example org:etcd-io")
	}
	q := buildQuery(scopes)
	q.Limit = *lim
	switch {
	case q.StaleAfter <= 0:
		return find.Query{}, errors.New("--stale-days must be more than 0")
	case q.Limit <= 0:
		return find.Query{}, errors.New("--limit must be more than 0")
	}
	return q, nil
}

// firstLine is s up to its first newline.
func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// formatQueryLine is the inverse of parseQueryLine (without --limit): scopes
// first, then --label for each label, --text, --days (if > 0), --stale-days (if
// not the default 21), --free-only. Values that need it are double-quoted
// ("good first issue"), with \ and " escaped. parseQueryLine(formatQueryLine(q), q.Limit) == q.
func formatQueryLine(q find.Query) string {
	var parts []string
	for _, s := range q.Scopes {
		parts = append(parts, quoteArg(s))
	}
	for _, l := range q.Labels {
		parts = append(parts, "--label", quoteArg(l))
	}
	if q.Text != "" {
		parts = append(parts, "--text", quoteArg(q.Text))
	}
	if q.Days > 0 {
		parts = append(parts, "--days", fmt.Sprint(q.Days))
	}
	if days := int(q.StaleAfter / (24 * time.Hour)); q.StaleAfter > 0 && days != defaultStaleDays {
		parts = append(parts, "--stale-days", fmt.Sprint(days))
	}
	if len(q.Want) == 1 && q.Want[0] == check.Free {
		parts = append(parts, "--free-only")
	}
	return strings.Join(parts, " ")
}

// quoteArg double-quotes s when splitArgs would otherwise read it differently.
func quoteArg(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n\r\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}
