// SPDX-License-Identifier: Apache-2.0

package github

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// IssueRef identifies an issue: owner/repo and a number.
type IssueRef struct {
	Repo   string // "owner/repo"
	Number int
}

func (r IssueRef) String() string { return fmt.Sprintf("%s#%d", r.Repo, r.Number) }

var (
	refURL   = regexp.MustCompile(`^(?:https?://)?github\.com/([\w.-]+/[\w.-]+)/(?:issues|pull)/(\d+)(?:[/?#].*)?$`)
	refShort = regexp.MustCompile(`^([\w.-]+/[\w.-]+)#(\d+)$`)
	repoName = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)
	fileURL  = regexp.MustCompile(`^(?:https?://)?github\.com/([\w.-]+/[\w.-]+)/(?:blob|tree)/([^/]+)/(.+)$`)
)

// ParseIssueRef accepts "https://github.com/o/r/issues/12", "o/r#12", or ["o/r", "12"].
func ParseIssueRef(args []string) (IssueRef, error) {
	var repo, num string
	switch len(args) {
	case 1:
		a := strings.TrimSpace(args[0])
		if m := refURL.FindStringSubmatch(a); m != nil {
			repo, num = m[1], m[2]
		} else if m := refShort.FindStringSubmatch(a); m != nil {
			repo, num = m[1], m[2]
		}
	case 2:
		repo, num = strings.TrimSpace(args[0]), strings.TrimPrefix(strings.TrimSpace(args[1]), "#")
	}
	n, err := strconv.Atoi(num)
	if !repoName.MatchString(repo) || err != nil || n <= 0 {
		return IssueRef{}, fmt.Errorf("cannot parse issue %q: want a URL, owner/repo#N, or owner/repo N", strings.Join(args, " "))
	}
	return IssueRef{Repo: repo, Number: n}, nil
}

// ParseFileRef accepts ["owner/repo", "path"] or a single GitHub blob/tree
// URL such as "https://github.com/o/r/blob/main/a/b.go". The branch or tag
// in a URL is taken to be its first path segment.
func ParseFileRef(args []string) (repo, path string, err error) {
	fail := func() (string, string, error) {
		return "", "", fmt.Errorf("cannot parse file %q: want owner/repo <path> or a github.com blob/tree URL", strings.Join(args, " "))
	}
	switch len(args) {
	case 1:
		m := fileURL.FindStringSubmatch(strings.TrimSpace(args[0]))
		if m == nil {
			return fail()
		}
		repo, path = m[1], m[3]
		// Drop any query or fragment.
		if i := strings.IndexAny(path, "?#"); i >= 0 {
			path = path[:i]
		}
		if path, err = url.PathUnescape(path); err != nil {
			return fail()
		}
	case 2:
		repo, err = ParseRepo(args[0])
		if err != nil {
			return fail()
		}
		path = strings.TrimSpace(args[1])
	default:
		return fail()
	}
	path = strings.Trim(path, "/")
	if !repoName.MatchString(repo) || path == "" {
		return fail()
	}
	return repo, path, nil
}

// ParseRepo accepts "owner/repo" or a github.com repository URL.
func ParseRepo(s string) (string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s = strings.TrimPrefix(s, "github.com/")
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	if !repoName.MatchString(s) {
		return "", fmt.Errorf("cannot parse repository %q: want owner/repo", s)
	}
	return s, nil
}
