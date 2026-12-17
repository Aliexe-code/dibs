// SPDX-License-Identifier: Apache-2.0

// Package who answers "who should I ask, or ping for review, about this
// file or directory?" by combining declared owners (CODEOWNERS and OWNERS
// files) with the people actually committing to and reviewing changes on
// the path.
package who

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

var repoFullName = regexp.MustCompile(`^[\w.-]+/[\w.-]+$`)

// Source values for Owner.Source.
const (
	SourceCodeOwners     = "CODEOWNERS"
	SourceOwnersApprover = "OWNERS approver"
	SourceOwnersReviewer = "OWNERS reviewer"
)

// Defaults for Options and the suggestion rule.
const (
	DefaultDays     = 365                 // default look-back window in days
	DefaultPRSample = 20                  // default number of commits traced to PRs
	SuggestWindow   = 90 * 24 * time.Hour // a suggested person must have been active this recently
)

const (
	concurrency         = 4 // max concurrent API calls
	reviewWeight        = 3 // score per review
	ownerBonusPoints    = 5 // score bonus for CODEOWNERS owners and OWNERS approvers
	reviewerBonusPoints = 2 // score bonus for OWNERS reviewers
	maxSuggested        = 3
)

// Options controls the look-back window and review sampling for Run.
type Options struct {
	Days     int // look-back window for commits and reviews; <=0 means DefaultDays
	PRSample int // how many of the most recent commits to trace to their merged PR for reviews; <=0 means DefaultPRSample
}

// Owner is someone declared as an owner of the path in a file in the repo.
type Owner struct {
	Name   string `json:"name"`           // "@user", "@org/team", or an email, exactly as written in the file
	Source string `json:"source"`         // one of the Source constants
	File   string `json:"file"`           // path of the file it came from, e.g. ".github/CODEOWNERS" or "server/OWNERS"
	Rule   string `json:"rule,omitempty"` // for CODEOWNERS: the matching pattern
}

// Person is someone active on the path, or only declared as an owner.
type Person struct {
	Login      string    `json:"login"`
	Commits    int       `json:"commits"`
	Reviews    int       `json:"reviews"`
	LastActive time.Time `json:"last_active"`
	Roles      []string  `json:"roles,omitempty"` // subset of "owner", "approver", "reviewer", sorted
	Score      int       `json:"score"`
}

// Report is the result of Run.
type Report struct {
	Repo      string   `json:"repo"`
	Path      string   `json:"path"`
	Owners    []Owner  `json:"owners"`
	People    []Person `json:"people"`    // sorted by Score desc, then LastActive desc, then Login
	Suggested []string `json:"suggested"` // logins, see rule 6
	Notes     []string `json:"notes,omitempty"`
}

// Run builds the who report for path in repo.
func Run(ctx context.Context, c *github.Client, repo, path string, now time.Time, opts Options) (Report, error) {
	repo = strings.TrimSpace(repo)
	path = strings.Trim(strings.TrimSpace(path), "/")
	if !repoFullName.MatchString(repo) {
		return Report{}, fmt.Errorf("invalid repository %q: want owner/repo", repo)
	}
	if path == "" {
		return Report{}, fmt.Errorf("invalid path %q: want a non-empty path", path)
	}
	if _, err := c.Repo(ctx, repo); err != nil {
		if errors.Is(err, github.ErrNotFound) {
			return Report{}, fmt.Errorf("%s: repository not found", repo)
		}
		return Report{}, fmt.Errorf("%s: %w", repo, err)
	}
	rep := Report{Repo: repo, Path: path, Owners: []Owner{}, People: []Person{}, Suggested: []string{}}

	owners, err := fetchCodeOwners(ctx, c, repo, path)
	if err != nil {
		return Report{}, err
	}
	rep.Owners = append(rep.Owners, owners...)

	owners, err = fetchOwners(ctx, c, repo, path)
	if err != nil {
		return Report{}, err
	}
	rep.Owners = append(rep.Owners, owners...)

	days := opts.Days
	if days <= 0 {
		days = DefaultDays
	}
	commits, err := c.Commits(ctx, repo, path, now.AddDate(0, 0, -days))
	if err != nil {
		return Report{}, fmt.Errorf("%s: %w", repo, err)
	}
	if len(commits) == 100 {
		rep.Notes = append(rep.Notes, "only the first 100 commits were considered; there may be more")
	}

	people := map[string]*Person{}
	ensurePerson := func(login string) *Person {
		key := strings.ToLower(login)
		if p, ok := people[key]; ok {
			return p
		}
		p := &Person{Login: login}
		people[key] = p
		return p
	}
	touch := func(p *Person, at time.Time) {
		if at.After(p.LastActive) {
			p.LastActive = at
		}
	}
	for _, cm := range commits {
		if cm.Author == nil || cm.Author.Login == "" || cm.Author.IsBot() {
			continue
		}
		p := ensurePerson(cm.Author.Login)
		p.Commits++
		touch(p, cm.Commit.Author.Date)
	}

	prSample := opts.PRSample
	if prSample <= 0 {
		prSample = DefaultPRSample
	}
	sample := commits
	if len(sample) > prSample {
		sample = sample[:prSample]
	}
	if failures := countReviews(ctx, c, repo, sample, ensurePerson, touch); failures > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d PR lookups failed; review counts may be incomplete", failures))
	}

	// People who are only declared as owners are included with zero counts.
	// A name without a leading '@' (an email) has no login to key a person on.
	for _, o := range rep.Owners {
		if strings.HasPrefix(o.Name, "@") && o.Name != "@" {
			ensurePerson(o.Name[1:])
		}
	}
	rep.People = rankPeople(people, rep.Owners)
	rep.Suggested = suggest(rep.People, now)
	return rep, nil
}

// forEachLimit runs fn(0..n-1) with at most limit calls in flight and waits
// for all of them.
func forEachLimit(n, limit int, fn func(i int)) {
	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			fn(i)
		})
	}
	wg.Wait()
}

// countReviews traces the sampled commits to their merged PRs and credits
// each non-author reviewer once per PR. It returns how many lookups failed.
func countReviews(ctx context.Context, c *github.Client, repo string, sample []github.Commit,
	ensure func(string) *Person, touch func(*Person, time.Time)) (failures int) {
	type pullsResult struct {
		prs []github.PullRequest
		err error
	}
	pulls := make([]pullsResult, len(sample))
	forEachLimit(len(sample), concurrency, func(i int) {
		pulls[i].prs, pulls[i].err = c.CommitPulls(ctx, repo, sample[i].SHA)
	})

	merged := map[int]github.PullRequest{}
	var order []int
	for _, res := range pulls {
		if res.err != nil {
			failures++
			continue
		}
		for _, pr := range res.prs {
			if pr.Number == 0 || pr.MergedAt == nil {
				continue
			}
			if _, dup := merged[pr.Number]; dup {
				continue
			}
			merged[pr.Number] = pr
			order = append(order, pr.Number)
		}
	}

	type reviewsResult struct {
		reviews []github.Review
		err     error
	}
	revResults := make([]reviewsResult, len(order))
	forEachLimit(len(order), concurrency, func(i int) {
		revResults[i].reviews, revResults[i].err = c.Reviews(ctx, repo, order[i])
	})

	for i, n := range order {
		if revResults[i].err != nil {
			failures++
			continue
		}
		pr := merged[n]
		seenReviewer := map[string]bool{}
		for _, rev := range revResults[i].reviews {
			login := rev.User.Login
			if login == "" || rev.User.IsBot() || strings.EqualFold(login, pr.User.Login) {
				continue
			}
			p := ensure(login)
			touch(p, rev.SubmittedAt)
			key := strings.ToLower(login)
			if seenReviewer[key] {
				continue
			}
			seenReviewer[key] = true
			p.Reviews++
		}
	}
	return failures
}

// rankPeople assigns roles and scores from the declared owners and returns
// the people sorted by Score desc, then LastActive desc, then Login.
func rankPeople(people map[string]*Person, owners []Owner) []Person {
	out := []Person{}
	for _, p := range people {
		roleSet := map[string]bool{}
		ownerBonus, reviewerBonus := false, false
		for _, o := range owners {
			if !strings.EqualFold(o.Name, "@"+p.Login) {
				continue
			}
			switch o.Source {
			case SourceCodeOwners:
				roleSet["owner"] = true
				ownerBonus = true
			case SourceOwnersApprover:
				roleSet["approver"] = true
				ownerBonus = true
			case SourceOwnersReviewer:
				roleSet["reviewer"] = true
				reviewerBonus = true
			}
		}
		for role := range roleSet {
			p.Roles = append(p.Roles, role)
		}
		sort.Strings(p.Roles)
		p.Score = reviewWeight*p.Reviews + p.Commits
		if ownerBonus {
			p.Score += ownerBonusPoints
		}
		if reviewerBonus {
			p.Score += reviewerBonusPoints
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Score != b.Score {
			return a.Score > b.Score
		}
		if !a.LastActive.Equal(b.LastActive) {
			return a.LastActive.After(b.LastActive)
		}
		return a.Login < b.Login
	})
	return out
}

// suggest returns the logins of the top-ranked people active within
// SuggestWindow of now, at most maxSuggested.
func suggest(people []Person, now time.Time) []string {
	out := []string{}
	for _, p := range people {
		if len(out) >= maxSuggested {
			break
		}
		if !p.LastActive.IsZero() && now.Sub(p.LastActive) <= SuggestWindow {
			out = append(out, p.Login)
		}
	}
	return out
}

// ownersEntry is one approver or reviewer named in an OWNERS file.
type ownersEntry struct {
	name   string // bare login, no leading '@'
	source string // "OWNERS approver" or "OWNERS reviewer"
}

// ownersFile is a parsed OWNERS file.
type ownersFile struct {
	entries   []ownersEntry // in file order
	noParents bool
}

// fetchOwners fetches OWNERS files for path and each parent directory,
// nearest first, at most 4 at a time. Collection stops above a file that
// sets no_parent_owners.
func fetchOwners(ctx context.Context, c *github.Client, repo, path string) ([]Owner, error) {
	segments := strings.Split(path, "/")
	var files []string
	for i := len(segments); i >= 1; i-- {
		files = append(files, strings.Join(segments[:i], "/")+"/OWNERS")
	}
	files = append(files, "OWNERS")

	type result struct {
		data  []byte
		found bool
		err   error
	}
	results := make([]result, len(files))
	forEachLimit(len(files), concurrency, func(i int) {
		data, err := c.Contents(ctx, repo, files[i])
		switch {
		case errors.Is(err, github.ErrNotFound):
			// No OWNERS file here.
		case err != nil:
			results[i].err = err
		default:
			results[i].data, results[i].found = data, true
		}
	})

	var owners []Owner
	seen := map[string]bool{}
	for i, file := range files {
		if results[i].err != nil {
			return nil, fmt.Errorf("%s: %s: %w", repo, file, results[i].err)
		}
		if !results[i].found {
			continue
		}
		parsed := parseOwners(results[i].data)
		for _, e := range parsed.entries {
			owner := Owner{Name: "@" + e.name, Source: e.source, File: file}
			key := owner.Name + "\x00" + owner.Source
			if seen[key] {
				continue
			}
			seen[key] = true
			owners = append(owners, owner)
		}
		if parsed.noParents {
			break
		}
	}
	return owners, nil
}

// parseOwners parses the YAML subset used by OWNERS files: top-level
// approvers: and reviewers: lists of "- name" items, and options:
// no_parent_owners: true. Comments and quotes around names are handled;
// everything else is ignored.
func parseOwners(data []byte) ownersFile {
	var out ownersFile
	section := ""
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indented := len(line) > 0 && (line[0] == ' ' || line[0] == '\t')
		if !indented && !strings.HasPrefix(trimmed, "-") {
			if key, ok := topLevelKey(trimmed); ok {
				section = key
				continue
			}
		}
		switch section {
		case "approvers", "reviewers":
			if !strings.HasPrefix(trimmed, "-") {
				continue
			}
			name := parseOwnersName(strings.TrimSpace(trimmed[1:]))
			if name == "" {
				continue
			}
			source := SourceOwnersApprover
			if section == "reviewers" {
				source = SourceOwnersReviewer
			}
			out.entries = append(out.entries, ownersEntry{name: name, source: source})
		case "options":
			s := stripHashComment(trimmed)
			key, val, found := strings.Cut(s, ":")
			if found && strings.TrimSpace(key) == "no_parent_owners" &&
				strings.EqualFold(strings.TrimSpace(val), "true") {
				out.noParents = true
			}
		}
	}
	return out
}

var topLevelKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]+:`)

// topLevelKey returns the key of a "key:" line at column zero.
func topLevelKey(s string) (string, bool) {
	loc := topLevelKeyRe.FindStringIndex(s)
	if loc == nil {
		return "", false
	}
	return strings.TrimSuffix(s[:loc[1]], ":"), true
}

// parseOwnersName extracts a bare name from a list item, removing quotes,
// inline comments and a leading '@'.
func parseOwnersName(s string) string {
	s = strings.TrimSpace(stripHashComment(s))
	if s == "" {
		return ""
	}
	if s[0] == '"' || s[0] == '\'' {
		if i := strings.IndexByte(s[1:], s[0]); i >= 0 {
			s = s[1 : 1+i]
		} else {
			s = strings.Trim(s, `"'`)
		}
	} else if fields := strings.Fields(s); len(fields) > 0 {
		s = fields[0]
	}
	return strings.TrimSpace(strings.TrimPrefix(s, "@"))
}

// stripHashComment removes a " #..." comment that is not inside quotes.
func stripHashComment(s string) string {
	var inSingle, inDouble bool
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\'' && !inDouble:
			inSingle = !inSingle
		case s[i] == '"' && !inSingle:
			inDouble = !inDouble
		case s[i] == '#' && !inSingle && !inDouble && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t'):
			return strings.TrimRight(s[:i], " \t")
		}
	}
	return s
}

// fetchCodeOwners tries the CODEOWNERS locations in order and returns the
// owners from the first file that exists.
func fetchCodeOwners(ctx context.Context, c *github.Client, repo, path string) ([]Owner, error) {
	for _, file := range []string{".github/CODEOWNERS", "CODEOWNERS", "docs/CODEOWNERS"} {
		data, err := c.Contents(ctx, repo, file)
		if errors.Is(err, github.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", repo, file, err)
		}
		names, rule := CodeOwners(data, path)
		var owners []Owner
		for _, name := range names {
			owners = append(owners, Owner{Name: name, Source: SourceCodeOwners, File: file, Rule: rule})
		}
		return owners, nil
	}
	return nil, nil
}
