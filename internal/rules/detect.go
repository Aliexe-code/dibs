// SPDX-License-Identifier: Apache-2.0

// Package rules answers "what do I have to do so my PR isn't blocked on
// process?": DCO sign-off, a CLA, Prow commands, commit-message style, the PR
// template, release notes and the changelog. Run gathers evidence from
// GitHub; Detect is the pure core that turns evidence into rules.
package rules

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Levels of a Rule.
const (
	Required = "required" // a machine enforces it (bot check, config file, label)
	Likely   = "likely"   // only docs or convention suggest it
)

// Rule IDs, in output order.
const (
	IDCLA         = "cla"
	IDDCO         = "dco"
	IDProw        = "prow"
	IDCommitStyle = "commit-style"
	IDPRTemplate  = "pr-template"
	IDReleaseNote = "release-note"
	IDChangelog   = "changelog"
)

const (
	minCommits     = 5  // a commit ratio needs at least this many commits
	ratioThreshold = 80 // percent
)

// Probed paths. Order matters: the first one that exists wins.
var (
	contributingPaths = []string{"CONTRIBUTING.md", ".github/CONTRIBUTING.md", "docs/CONTRIBUTING.md", "CONTRIBUTING.rst"}
	templatePaths     = []string{".github/pull_request_template.md", ".github/PULL_REQUEST_TEMPLATE.md", "PULL_REQUEST_TEMPLATE.md", "docs/pull_request_template.md"}
	commitlintPaths   = []string{".commitlintrc", ".commitlintrc.json", ".commitlintrc.yml", ".commitlintrc.yaml", "commitlint.config.js"}
)

const (
	dcoFile       = ".github/dco.yml"
	prowFile      = ".prow.yaml"
	ownersFile    = "OWNERS"
	changesetFile = ".changeset/config.json"
)

// Rule is one contribution rule: what to do and the evidence behind it.
type Rule struct {
	ID       string   `json:"id"`
	Level    string   `json:"level"`   // "required" | "likely"
	Summary  string   `json:"summary"` // one line
	Do       string   `json:"do"`      // concrete action
	Evidence []string `json:"evidence"`
}

// Evidence is everything Detect looks at. Run gathers it; Detect is pure.
type Evidence struct {
	Files   map[string][]byte // probed path -> content, only files that exist
	Commits []string          // full messages of recent default-branch commits, merges excluded, newest first
	PRs     int               // number of recent merged PRs sampled
	Checks  map[string]int    // check-run name or status context -> number of sampled PRs it appeared on
	Labels  map[string]int    // label name -> number of sampled PRs carrying it
}

var (
	claCheck       = regexp.MustCompile(`(^|[^a-z])(cla|easycla)([^a-z]|$)`)
	claWord        = regexp.MustCompile(`\bCLA\b`)
	dcoWord        = regexp.MustCompile(`(?i)\bdco\b`)
	conventionalRe = regexp.MustCompile(`(?i)^(feat|fix|docs|chore|refactor|test|ci|build|perf|style|revert)(\([^)]*\))?!?: `)
	areaPrefixRe   = regexp.MustCompile(`^[\w./-]+(, ?[\w./-]+)*: `)
)

var claLabels = map[string]bool{"cncf-cla: yes": true, "cla: yes": true, "cla/yes": true}

// Detect turns evidence into rules, in a fixed order with at most one rule
// per ID. The result is never nil.
func Detect(ev Evidence) []Rule {
	d := newDetector(ev)
	rules := []Rule{}
	for _, detect := range []func() (Rule, bool){
		d.cla, d.dco, d.prow, d.commitStyle, d.prTemplate, d.releaseNote, d.changelog,
	} {
		if r, ok := detect(); ok {
			rules = append(rules, r)
		}
	}
	return rules
}

type detector struct {
	ev           Evidence
	contribPath  string // first CONTRIBUTING file found, "" if none
	contribText  string
	templatePath string // first PR template found, "" if none
	templateText string
}

func newDetector(ev Evidence) *detector {
	d := &detector{ev: ev}
	d.contribPath = firstExisting(ev.Files, contributingPaths)
	d.contribText = string(ev.Files[d.contribPath])
	d.templatePath = firstExisting(ev.Files, templatePaths)
	d.templateText = string(ev.Files[d.templatePath])
	return d
}

// firstExisting returns the first of paths present in files, or "".
func firstExisting(files map[string][]byte, paths []string) string {
	for _, p := range paths {
		if _, ok := files[p]; ok {
			return p
		}
	}
	return ""
}

func (d *detector) has(path string) bool {
	_, ok := d.ev.Files[path]
	return ok
}

// names returns the sorted keys of m with a positive count whose lowercase
// form satisfies match.
func names(m map[string]int, match func(lower string) bool) []string {
	var out []string
	for name, n := range m {
		if n > 0 && match(strings.ToLower(name)) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// evidenceFor finds the names in m (kind is "check" or "label") that satisfy
// match and returns them with their evidence strings, both sorted by name.
func (d *detector) evidenceFor(kind string, m map[string]int, match func(lower string) bool) (found, evidence []string) {
	found = names(m, match)
	evidence = make([]string, 0, len(found))
	for _, name := range found {
		evidence = append(evidence, fmt.Sprintf("%s %q on %d/%d recent merged PRs", kind, name, m[name], d.ev.PRs))
	}
	return found, evidence
}

func (d *detector) checks(match func(string) bool) (found, evidence []string) {
	return d.evidenceFor("check", d.ev.Checks, match)
}

func (d *detector) labels(match func(string) bool) (found, evidence []string) {
	return d.evidenceFor("label", d.ev.Labels, match)
}

func mentioned(path string) string { return "mentioned in " + path }

func (d *detector) cla() (Rule, bool) {
	checks, ev := d.checks(claCheck.MatchString)
	labels, labelEv := d.labels(func(l string) bool { return claLabels[l] })
	if len(checks)+len(labels) > 0 {
		summary := "Sign the CLA"
		if f := claFlavour(strings.ToLower(strings.Join(append(checks, labels...), " "))); f != "" {
			summary += ": " + f
		}
		return Rule{
			ID: IDCLA, Level: Required, Summary: summary,
			Do:       "sign the CLA when the bot comments on your first PR; it blocks merging until you do",
			Evidence: append(ev, labelEv...),
		}, true
	}
	lower := strings.ToLower(d.contribText)
	if d.contribPath != "" && (strings.Contains(lower, "contributor license agreement") || claWord.MatchString(d.contribText)) {
		return Rule{
			ID: IDCLA, Level: Likely, Summary: "Sign the CLA",
			Do:       "read the CLA section of " + d.contribPath + " and sign before your first PR",
			Evidence: []string{mentioned(d.contribPath)},
		}, true
	}
	return Rule{}, false
}

// claFlavour names the CLA from the lowercased matching names; "" means a
// generic CLA.
func claFlavour(lower string) string {
	switch {
	case strings.Contains(lower, "easycla") || strings.Contains(lower, "cncf"):
		return "CNCF / Linux Foundation EasyCLA"
	case strings.Contains(lower, "google"):
		return "Google CLA"
	case strings.Contains(lower, "license/cla"):
		return "CLA Assistant"
	}
	return ""
}

// ratio counts messages satisfying pred. ok is false with fewer than
// minCommits messages or a share below ratioThreshold.
func ratio(msgs []string, pred func(string) bool) (n, total int, ok bool) {
	total = len(msgs)
	for _, m := range msgs {
		if pred(m) {
			n++
		}
	}
	return n, total, total >= minCommits && n*100 >= ratioThreshold*total
}

func subject(msg string) string {
	line, _, _ := strings.Cut(msg, "\n")
	return strings.TrimRight(line, "\r")
}

func (d *detector) dco() (Rule, bool) {
	var evidence []string
	if d.has(dcoFile) {
		evidence = append(evidence, dcoFile)
	}
	_, e := d.checks(func(n string) bool { return strings.Contains(n, "dco") })
	evidence = append(evidence, e...)
	_, e = d.labels(func(l string) bool { return l == "dco-signoff: yes" })
	evidence = append(evidence, e...)
	if n, total, ok := ratio(d.ev.Commits, func(m string) bool {
		return strings.Contains(strings.ToLower(m), "signed-off-by:")
	}); ok {
		evidence = append(evidence, fmt.Sprintf("%d/%d recent commits signed off", n, total))
	}
	rule := Rule{
		ID: IDDCO, Summary: "Sign off every commit (DCO)",
		Do: "git commit -s; fix old commits with git rebase --signoff <base>",
	}
	if len(evidence) > 0 {
		rule.Level, rule.Evidence = Required, evidence
		return rule, true
	}
	lower := strings.ToLower(d.contribText)
	if d.contribPath != "" && (strings.Contains(lower, "signed-off-by") ||
		strings.Contains(lower, "developer certificate of origin") ||
		dcoWord.MatchString(d.contribText) ||
		strings.Contains(lower, "git commit -s")) {
		rule.Level, rule.Evidence = Likely, []string{mentioned(d.contribPath)}
		return rule, true
	}
	return Rule{}, false
}

func (d *detector) prow() (Rule, bool) {
	var evidence []string
	if d.has(prowFile) {
		evidence = append(evidence, prowFile)
	}
	_, e := d.checks(func(n string) bool { return n == "tide" })
	evidence = append(evidence, e...)
	_, e = d.labels(func(l string) bool { return l == "lgtm" || l == "approved" })
	evidence = append(evidence, e...)
	rule := Rule{
		ID: IDProw, Summary: "Prow-managed merges",
		Do: "claim issues with /assign; PRs merge after /lgtm and /approve from OWNERS; first-time contributors need /ok-to-test; use /retest for flaky CI",
	}
	if len(evidence) > 0 {
		rule.Level, rule.Evidence = Required, evidence
		return rule, true
	}
	if d.has(ownersFile) {
		rule.Level, rule.Evidence = Likely, []string{ownersFile}
		return rule, true
	}
	return Rule{}, false
}

func (d *detector) commitStyle() (Rule, bool) {
	var evidence []string
	for _, p := range commitlintPaths {
		if d.has(p) {
			evidence = append(evidence, p)
		}
	}
	_, e := d.checks(func(n string) bool {
		return strings.Contains(n, "semantic") || strings.Contains(n, "commitlint") || strings.Contains(n, "conventional")
	})
	evidence = append(evidence, e...)

	rule := Rule{ID: IDCommitStyle}
	if n, total, ok := ratio(d.ev.Commits, func(m string) bool { return conventionalRe.MatchString(subject(m)) }); ok {
		rule.Summary = `Use Conventional Commits, e.g. "fix(server): handle nil lease"`
		rule.Do = "write commit subjects as type(scope): description, e.g. fix(server): handle nil lease"
		rule.Evidence = []string{fmt.Sprintf("%d/%d recent commit subjects follow Conventional Commits", n, total)}
	} else if n, total, ok := ratio(d.ev.Commits, func(m string) bool { return areaPrefixRe.MatchString(subject(m)) }); ok {
		rule.Summary = `Prefix the subject with the area, e.g. "server: fix nil lease"`
		rule.Do = "start the commit subject with the package or area you changed, then a colon: server: fix nil lease"
		rule.Evidence = []string{fmt.Sprintf("%d/%d recent commit subjects start with an area prefix", n, total)}
	}
	switch {
	case len(evidence) > 0:
		rule.Level = Required
		if rule.Summary == "" {
			rule.Summary = "Follow the repo's commit message convention"
			rule.Do = "read the commit lint config or CONTRIBUTING and match recent commit subjects; the bot check fails the PR otherwise"
		}
		rule.Evidence = append(evidence, rule.Evidence...)
		return rule, true
	case rule.Summary != "":
		rule.Level = Likely
		return rule, true
	}
	return Rule{}, false
}

func (d *detector) prTemplate() (Rule, bool) {
	if d.templatePath == "" {
		return Rule{}, false
	}
	return Rule{
		ID: IDPRTemplate, Level: Required, Summary: "Fill in the PR template",
		Do:       "keep every section of " + d.templatePath + " in your PR description and fill it in",
		Evidence: []string{d.templatePath},
	}, true
}

func (d *detector) releaseNote() (Rule, bool) {
	if d.templatePath == "" || !strings.Contains(strings.ToLower(d.templateText), "```release-note") {
		return Rule{}, false
	}
	return Rule{
		ID: IDReleaseNote, Level: Required, Summary: "Write a release note in the PR description",
		Do:       "fill in the ```release-note block of the PR description; write NONE if there is no user-facing change",
		Evidence: []string{d.templatePath + " has a release-note block"},
	}, true
}

func (d *detector) changelog() (Rule, bool) {
	if d.has(changesetFile) {
		return Rule{
			ID: IDChangelog, Level: Required, Summary: "Add a changeset for your change",
			Do:       "run npx changeset and commit the generated file with your PR",
			Evidence: []string{changesetFile},
		}, true
	}
	var evidence []string
	if strings.Contains(strings.ToLower(d.contribText), "changelog") && d.contribPath != "" {
		evidence = append(evidence, mentioned(d.contribPath))
	}
	if strings.Contains(strings.ToLower(d.templateText), "changelog") && d.templatePath != "" {
		evidence = append(evidence, mentioned(d.templatePath))
	}
	if len(evidence) == 0 {
		return Rule{}, false
	}
	return Rule{
		ID: IDChangelog, Level: Likely, Summary: "Update the changelog",
		Do:       "add an entry to the changelog if your change is user-visible",
		Evidence: evidence,
	}, true
}
