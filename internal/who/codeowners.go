// SPDX-License-Identifier: Apache-2.0

// CodeOwners matching follows the subset of GitHub's CODEOWNERS rules
// described in the who specification: gitignore-style patterns, last
// matching line wins, and a pattern matching a parent directory matching
// everything under it.
package who

import (
	"regexp"
	"strings"
)

// CodeOwners returns the owners that apply to path under the GitHub CODEOWNERS
// rules, and the pattern that matched ("" and nil if none matched).
func CodeOwners(file []byte, path string) (owners []string, rule string) {
	path = strings.Trim(strings.TrimSpace(path), "/")
	if path == "" {
		return nil, ""
	}
	candidates := []string{path}
	for p := path; ; {
		i := strings.LastIndex(p, "/")
		if i < 0 {
			break
		}
		p = p[:i]
		candidates = append(candidates, p)
	}

	for _, line := range strings.Split(string(file), "\n") {
		line = strings.TrimRight(line, "\r")
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = line[:idx]
		} else if idx := strings.Index(line, "\t#"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		pattern := fields[0]
		if !matchesPattern(pattern, candidates) {
			continue
		}
		rule = pattern
		if len(fields) == 1 {
			owners = nil
		} else {
			owners = fields[1:]
		}
	}
	return owners, rule
}

// matchesPattern reports whether pattern matches path itself or any parent.
func matchesPattern(pattern string, candidates []string) bool {
	re, anchored := patternRegexp(pattern)
	if re == nil {
		return false
	}
	// "dir/*" owns only the direct children of dir (as GitHub documents),
	// so it must not match through a nested file's parent directories.
	if strings.HasSuffix(pattern, "/*") {
		candidates = candidates[:1]
	}
	for _, cand := range candidates {
		target := cand
		if !anchored {
			if i := strings.LastIndex(target, "/"); i >= 0 {
				target = target[i+1:]
			}
		}
		if re.MatchString(target) {
			return true
		}
	}
	return false
}

// patternRegexp compiles an anchored pattern, or a single-component
// (unanchored) pattern tested against each candidate's base name.
func patternRegexp(pattern string) (*regexp.Regexp, bool) {
	core := pattern
	// A trailing slash denotes a directory; it does not anchor by itself.
	core = strings.TrimSuffix(core, "/")
	if core == "" {
		return nil, false
	}
	anchored := strings.HasPrefix(core, "/") || strings.Contains(core, "/")
	core = strings.TrimPrefix(core, "/")
	re, err := regexp.Compile("^" + globToRegex(core) + "$")
	if err != nil {
		return nil, anchored
	}
	return re, anchored
}

// globToRegex converts a gitignore-style glob to a regular expression body.
// '*' matches within a component, a '**' path component matches across
// directories, '?' matches one non-separator character.
func globToRegex(pattern string) string {
	runes := []rune(pattern)
	var b strings.Builder
	for i := 0; i < len(runes); {
		c := runes[i]
		// Double star.
		if c == '*' && i+1 < len(runes) && runes[i+1] == '*' {
			segStart := i == 0 || runes[i-1] == '/'
			segEnd := i+2 == len(runes) || runes[i+2] == '/'
			if segStart && segEnd {
				if i+2 < len(runes) && runes[i+2] == '/' {
					// "**/" : zero or more leading directories. Any
					// preceding '/' was already emitted, so a/**/b
					// becomes a/(?:.*/)?b, which matches a/b too.
					b.WriteString(`(?:.*/)?`)
					i += 3
				} else {
					// Trailing "**" (or the whole pattern).
					b.WriteString(`.*`)
					i += 2
				}
				continue
			}
			// Not a whole component: behaves like a single '*'.
			b.WriteString(`[^/]*`)
			i += 2
			continue
		}
		switch c {
		case '*':
			b.WriteString(`[^/]*`)
			i++
		case '?':
			b.WriteString(`[^/]`)
			i++
		case '[':
			cls, n, ok := globClass(runes[i:])
			if !ok {
				b.WriteString(`\[`)
				i++
			} else {
				b.WriteString(cls)
				i += n
			}
		case '\\':
			if i+1 < len(runes) {
				b.WriteString(regexp.QuoteMeta(string(runes[i+1])))
				i += 2
			} else {
				b.WriteString(`\\`)
				i++
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
			i++
		}
	}
	return b.String()
}

// globClass converts a [...] character class at the start of runes.
func globClass(runes []rune) (string, int, bool) {
	i := 1
	negate := false
	if i < len(runes) && (runes[i] == '!' || runes[i] == '^') {
		negate = true
		i++
	}
	if i < len(runes) && runes[i] == ']' {
		i++
	}
	for i < len(runes) && runes[i] != ']' {
		i++
	}
	if i >= len(runes) {
		return "", 0, false
	}
	body := string(runes[1:i])
	if negate {
		body = body[1:]
	}
	var b strings.Builder
	b.WriteString("[")
	if negate {
		b.WriteString("^")
	}
	for _, r := range body {
		switch r {
		case '\\', ']', '^':
			b.WriteString("\\")
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString("]")
	return b.String(), i + 1, true
}
