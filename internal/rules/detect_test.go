// SPDX-License-Identifier: Apache-2.0

package rules

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// files builds an Evidence.Files map from path, content pairs.
func files(kv ...string) map[string][]byte {
	m := map[string][]byte{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i]] = []byte(kv[i+1])
	}
	return m
}

// msgs returns n copies of msg.
func msgs(n int, msg string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = msg
	}
	return out
}

func find(rules []Rule, id string) (Rule, bool) {
	for _, r := range rules {
		if r.ID == id {
			return r, true
		}
	}
	return Rule{}, false
}

// wantRule asserts that Detect reports id at level ("" means absent) and
// returns the rule.
func wantRule(t *testing.T, ev Evidence, id, level string) Rule {
	t.Helper()
	got := Detect(ev)
	r, ok := find(got, id)
	if level == "" {
		if ok {
			t.Fatalf("rule %s = %+v, want absent", id, r)
		}
		return Rule{}
	}
	if !ok {
		t.Fatalf("rule %s missing, got %+v", id, got)
	}
	if r.Level != level {
		t.Fatalf("rule %s level = %q, want %q (%+v)", id, r.Level, level, r)
	}
	return r
}

func hasEvidence(t *testing.T, r Rule, want string) {
	t.Helper()
	for _, e := range r.Evidence {
		if e == want {
			return
		}
	}
	t.Errorf("rule %s evidence %q missing %q", r.ID, r.Evidence, want)
}

func TestDetectEmpty(t *testing.T) {
	got := Detect(Evidence{})
	if got == nil || len(got) != 0 {
		t.Fatalf("Detect(empty) = %#v, want empty non-nil slice", got)
	}
}

func TestDetectCLA(t *testing.T) {
	tests := []struct {
		name  string
		ev    Evidence
		level string
	}{
		{"check cla", Evidence{PRs: 10, Checks: map[string]int{"cla/check": 1}}, "required"},
		{"check easycla", Evidence{PRs: 10, Checks: map[string]int{"EasyCLA": 3}}, "required"},
		{"check license/cla", Evidence{PRs: 10, Checks: map[string]int{"license/cla": 3}}, "required"},
		{"check CLA upper", Evidence{PRs: 10, Checks: map[string]int{"CLA": 3}}, "required"},
		{"clang-format is not cla", Evidence{PRs: 10, Checks: map[string]int{"clang-format": 10}}, ""},
		{"cla inside a word", Evidence{PRs: 10, Checks: map[string]int{"declaration": 10}}, ""},
		{"check with zero count", Evidence{PRs: 10, Checks: map[string]int{"cla/check": 0}}, ""},
		{"label cncf-cla: yes", Evidence{PRs: 10, Labels: map[string]int{"cncf-cla: yes": 2}}, "required"},
		{"label cla: yes", Evidence{PRs: 10, Labels: map[string]int{"cla: yes": 2}}, "required"},
		{"label cla/yes", Evidence{PRs: 10, Labels: map[string]int{"CLA/Yes": 2}}, "required"},
		{"label cla: no is nothing", Evidence{PRs: 10, Labels: map[string]int{"cla: no": 2}}, ""},
		{"label cla: yes zero count", Evidence{PRs: 10, Labels: map[string]int{"cla: yes": 0}}, ""},
		{"contributing phrase", Evidence{Files: files("CONTRIBUTING.md", "Sign the Contributor License Agreement first")}, "likely"},
		{"contributing CLA word", Evidence{Files: files("CONTRIBUTING.md", "You must sign the CLA.")}, "likely"},
		{"contributing lowercase cla is not enough", Evidence{Files: files("CONTRIBUTING.md", "the cla word in lower case")}, ""},
		{"contributing CLA inside word", Evidence{Files: files("CONTRIBUTING.md", "CLANG and XCLA are not it")}, ""},
		{"only the first contributing file counts", Evidence{Files: files("CONTRIBUTING.md", "nothing", "docs/CONTRIBUTING.md", "sign the CLA")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantRule(t, tt.ev, "cla", tt.level) })
	}
}

func TestDetectCLAFlavour(t *testing.T) {
	tests := []struct {
		name    string
		ev      Evidence
		summary string
	}{
		{"easycla", Evidence{Checks: map[string]int{"EasyCLA": 1}}, "Sign the CLA: CNCF / Linux Foundation EasyCLA"},
		{"cncf label", Evidence{Labels: map[string]int{"cncf-cla: yes": 1}}, "Sign the CLA: CNCF / Linux Foundation EasyCLA"},
		{"google", Evidence{Checks: map[string]int{"cla/google": 1}}, "Sign the CLA: Google CLA"},
		{"assistant", Evidence{Checks: map[string]int{"license/cla": 1}}, "Sign the CLA: CLA Assistant"},
		{"generic", Evidence{Labels: map[string]int{"cla: yes": 1}}, "Sign the CLA"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.ev.PRs = 10
			r := wantRule(t, tt.ev, "cla", "required")
			if r.Summary != tt.summary {
				t.Errorf("Summary = %q, want %q", r.Summary, tt.summary)
			}
			if r.Do == "" {
				t.Error("Do is empty")
			}
		})
	}
}

func TestDetectCLAEvidence(t *testing.T) {
	r := wantRule(t, Evidence{
		PRs:    10,
		Checks: map[string]int{"cla/check": 9, "zz-cla": 2, "build": 10},
		Labels: map[string]int{"cla: yes": 8},
		Files:  files("CONTRIBUTING.md", "sign the CLA"),
	}, "cla", "required")
	want := []string{
		`check "cla/check" on 9/10 recent merged PRs`,
		`check "zz-cla" on 2/10 recent merged PRs`,
		`label "cla: yes" on 8/10 recent merged PRs`,
	}
	if !reflect.DeepEqual(r.Evidence, want) {
		t.Errorf("Evidence = %q, want %q", r.Evidence, want)
	}
	r = wantRule(t, Evidence{Files: files(".github/CONTRIBUTING.md", "Contributor License Agreement")}, "cla", "likely")
	if !reflect.DeepEqual(r.Evidence, []string{"mentioned in .github/CONTRIBUTING.md"}) {
		t.Errorf("likely Evidence = %q", r.Evidence)
	}
}

func TestDetectDCO(t *testing.T) {
	signed := func(n, total int) []string {
		return append(msgs(n, "x\n\nSigned-off-by: A <a@x>"), msgs(total-n, "x")...)
	}
	tests := []struct {
		name  string
		ev    Evidence
		level string
	}{
		{"dco.yml", Evidence{Files: files(".github/dco.yml", "")}, "required"},
		{"check DCO", Evidence{PRs: 10, Checks: map[string]int{"DCO": 9}}, "required"},
		{"check dco zero count", Evidence{PRs: 10, Checks: map[string]int{"DCO": 0}}, ""},
		{"label", Evidence{PRs: 10, Labels: map[string]int{"dco-signoff: yes": 1}}, "required"},
		{"label zero count", Evidence{PRs: 10, Labels: map[string]int{"dco-signoff: yes": 0}}, ""},
		{"10 of 10 signed", Evidence{Commits: signed(10, 10)}, "required"},
		{"8 of 10 signed", Evidence{Commits: signed(8, 10)}, "required"},
		{"exactly 80 percent of 5", Evidence{Commits: signed(4, 5)}, "required"},
		{"7 of 10 is below 80 percent", Evidence{Commits: signed(7, 10)}, ""},
		{"3 of 4 is too few commits", Evidence{Commits: signed(3, 4)}, ""},
		{"4 of 4 is too few commits", Evidence{Commits: signed(4, 4)}, ""},
		{"signed-off-by case-insensitive", Evidence{Commits: msgs(5, "x\n\nsigned-off-by: a")}, "required"},
		{"contributing signed-off-by", Evidence{Files: files("CONTRIBUTING.md", "Add a Signed-off-by line")}, "likely"},
		{"contributing DCO phrase", Evidence{Files: files("CONTRIBUTING.md", "Developer Certificate of Origin applies")}, "likely"},
		{"contributing DCO word", Evidence{Files: files("CONTRIBUTING.md", "Please follow the DCO.")}, "likely"},
		{"contributing dco inside a word", Evidence{Files: files("CONTRIBUTING.md", "abcdcodef")}, ""},
		{"contributing git commit -s", Evidence{Files: files("CONTRIBUTING.md", "run git commit -s")}, "likely"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantRule(t, tt.ev, "dco", tt.level) })
	}
}

func TestDetectDCOEvidenceAndDo(t *testing.T) {
	commits := append(msgs(28, "x\n\nSigned-off-by: A <a@x>"), msgs(2, "x")...)
	r := wantRule(t, Evidence{
		PRs:     10,
		Checks:  map[string]int{"DCO": 9},
		Labels:  map[string]int{"dco-signoff: yes": 4},
		Files:   files(".github/dco.yml", ""),
		Commits: commits,
	}, "dco", "required")
	want := []string{
		".github/dco.yml",
		`check "DCO" on 9/10 recent merged PRs`,
		`label "dco-signoff: yes" on 4/10 recent merged PRs`,
		"28/30 recent commits signed off",
	}
	if !reflect.DeepEqual(r.Evidence, want) {
		t.Errorf("Evidence = %q, want %q", r.Evidence, want)
	}
	if r.Summary != "Sign off every commit (DCO)" {
		t.Errorf("Summary = %q", r.Summary)
	}
	if r.Do != "git commit -s; fix old commits with git rebase --signoff <base>" {
		t.Errorf("Do = %q", r.Do)
	}
	r = wantRule(t, Evidence{Files: files("CONTRIBUTING.md", "git commit -s")}, "dco", "likely")
	hasEvidence(t, r, "mentioned in CONTRIBUTING.md")
}

func TestDetectProw(t *testing.T) {
	tests := []struct {
		name  string
		ev    Evidence
		level string
	}{
		{".prow.yaml", Evidence{Files: files(".prow.yaml", "")}, "required"},
		{"tide check", Evidence{PRs: 10, Checks: map[string]int{"tide": 10}}, "required"},
		{"Tide check case", Evidence{PRs: 10, Checks: map[string]int{"Tide": 10}}, "required"},
		{"tide-like name is not tide", Evidence{PRs: 10, Checks: map[string]int{"tidewater": 10}}, ""},
		{"tide zero count", Evidence{PRs: 10, Checks: map[string]int{"tide": 0}}, ""},
		{"lgtm label", Evidence{PRs: 10, Labels: map[string]int{"lgtm": 10}}, "required"},
		{"approved label", Evidence{PRs: 10, Labels: map[string]int{"approved": 1}}, "required"},
		{"approved zero count", Evidence{PRs: 10, Labels: map[string]int{"approved": 0}}, ""},
		{"OWNERS only", Evidence{Files: files("OWNERS", "approvers: [a]")}, "likely"},
		{"nothing", Evidence{PRs: 10, Labels: map[string]int{"bug": 3}}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantRule(t, tt.ev, "prow", tt.level) })
	}
}

func TestDetectProwEvidenceAndDo(t *testing.T) {
	r := wantRule(t, Evidence{
		PRs:    10,
		Files:  files(".prow.yaml", "", "OWNERS", ""),
		Checks: map[string]int{"tide": 10},
		Labels: map[string]int{"lgtm": 10, "approved": 9},
	}, "prow", "required")
	want := []string{
		".prow.yaml",
		`check "tide" on 10/10 recent merged PRs`,
		`label "approved" on 9/10 recent merged PRs`,
		`label "lgtm" on 10/10 recent merged PRs`,
	}
	if !reflect.DeepEqual(r.Evidence, want) {
		t.Errorf("Evidence = %q, want %q", r.Evidence, want)
	}
	wantDo := "claim issues with /assign; PRs merge after /lgtm and /approve from OWNERS; first-time contributors need /ok-to-test; use /retest for flaky CI"
	if r.Do != wantDo {
		t.Errorf("Do = %q", r.Do)
	}
	r = wantRule(t, Evidence{Files: files("OWNERS", "")}, "prow", "likely")
	if !reflect.DeepEqual(r.Evidence, []string{"OWNERS"}) {
		t.Errorf("likely Evidence = %q", r.Evidence)
	}
}

func TestDetectCommitStyle(t *testing.T) {
	conv := func(n, total int) []string {
		return append(msgs(n, "fix(server): handle nil lease\n\nbody"), msgs(total-n, "random words")...)
	}
	area := func(n, total int) []string {
		return append(msgs(n, "server: fix nil lease"), msgs(total-n, "random words")...)
	}
	tests := []struct {
		name  string
		ev    Evidence
		level string
	}{
		{".commitlintrc", Evidence{Files: files(".commitlintrc", "")}, "required"},
		{".commitlintrc.json", Evidence{Files: files(".commitlintrc.json", "")}, "required"},
		{".commitlintrc.yml", Evidence{Files: files(".commitlintrc.yml", "")}, "required"},
		{".commitlintrc.yaml", Evidence{Files: files(".commitlintrc.yaml", "")}, "required"},
		{"commitlint.config.js", Evidence{Files: files("commitlint.config.js", "")}, "required"},
		{"semantic check", Evidence{PRs: 10, Checks: map[string]int{"Semantic Pull Request": 10}}, "required"},
		{"commitlint check", Evidence{PRs: 10, Checks: map[string]int{"commitlint": 10}}, "required"},
		{"conventional check", Evidence{PRs: 10, Checks: map[string]int{"conventional-commits": 10}}, "required"},
		{"check zero count", Evidence{PRs: 10, Checks: map[string]int{"commitlint": 0}}, ""},
		{"unrelated check", Evidence{PRs: 10, Checks: map[string]int{"build": 10}}, ""},
		{"conventional 8/10", Evidence{Commits: conv(8, 10)}, "likely"},
		{"conventional 7/10 below threshold", Evidence{Commits: conv(7, 10)}, ""},
		{"conventional 4/4 too few", Evidence{Commits: conv(4, 4)}, ""},
		{"conventional 4/5", Evidence{Commits: conv(4, 5)}, "likely"},
		{"conventional case-insensitive", Evidence{Commits: msgs(5, "Fix(api): x")}, "likely"},
		{"area 8/10", Evidence{Commits: area(8, 10)}, "likely"},
		{"area 7/10 below threshold", Evidence{Commits: area(7, 10)}, ""},
		{"area 4/4 too few", Evidence{Commits: area(4, 4)}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantRule(t, tt.ev, "commit-style", tt.level) })
	}
}

func TestDetectCommitStyleNaming(t *testing.T) {
	r := wantRule(t, Evidence{Commits: msgs(10, "feat!: drop api\n\nbody")}, "commit-style", "likely")
	if r.Summary != `Use Conventional Commits, e.g. "fix(server): handle nil lease"` {
		t.Errorf("Summary = %q", r.Summary)
	}
	hasEvidence(t, r, "10/10 recent commit subjects follow Conventional Commits")

	// "fix: x" matches both patterns; Conventional Commits wins.
	r = wantRule(t, Evidence{Commits: msgs(5, "fix: x")}, "commit-style", "likely")
	if !strings.Contains(r.Summary, "Conventional Commits") {
		t.Errorf("Summary = %q, want Conventional Commits", r.Summary)
	}

	r = wantRule(t, Evidence{Commits: append(msgs(5, "server, wal: fix nil lease"), msgs(1, "x")...)}, "commit-style", "likely")
	if r.Summary != `Prefix the subject with the area, e.g. "server: fix nil lease"` {
		t.Errorf("Summary = %q", r.Summary)
	}
	hasEvidence(t, r, "5/6 recent commit subjects start with an area prefix")

	// Conventional ratio below the threshold but area ratio met: area style.
	mixed := append(msgs(3, "feat: a"), msgs(7, "wal: b")...)
	r = wantRule(t, Evidence{Commits: mixed}, "commit-style", "likely")
	if !strings.Contains(r.Summary, "area") {
		t.Errorf("Summary = %q, want area style for %v", r.Summary, mixed)
	}

	// Required by a config, with a style evident in the commits.
	r = wantRule(t, Evidence{Files: files("commitlint.config.js", ""), Commits: msgs(10, "fix: x")}, "commit-style", "required")
	if !strings.Contains(r.Summary, "Conventional Commits") {
		t.Errorf("Summary = %q", r.Summary)
	}
	want := []string{"commitlint.config.js", "10/10 recent commit subjects follow Conventional Commits"}
	if !reflect.DeepEqual(r.Evidence, want) {
		t.Errorf("Evidence = %q, want %q", r.Evidence, want)
	}

	// Required with no style visible in the commits.
	r = wantRule(t, Evidence{PRs: 4, Checks: map[string]int{"semantic-pr": 4}}, "commit-style", "required")
	if r.Summary != "Follow the repo's commit message convention" {
		t.Errorf("Summary = %q", r.Summary)
	}
	hasEvidence(t, r, `check "semantic-pr" on 4/4 recent merged PRs`)
	if r.Do == "" {
		t.Error("Do is empty")
	}
}

func TestDetectPRTemplate(t *testing.T) {
	for _, p := range []string{
		".github/pull_request_template.md",
		".github/PULL_REQUEST_TEMPLATE.md",
		"PULL_REQUEST_TEMPLATE.md",
		"docs/pull_request_template.md",
	} {
		r := wantRule(t, Evidence{Files: files(p, "## Summary")}, "pr-template", "required")
		if !reflect.DeepEqual(r.Evidence, []string{p}) {
			t.Errorf("%s: Evidence = %q", p, r.Evidence)
		}
		if !strings.Contains(r.Do, p) {
			t.Errorf("%s: Do = %q should name the template", p, r.Do)
		}
	}
	wantRule(t, Evidence{Files: files("README.md", "x")}, "pr-template", "")
}

func TestDetectReleaseNote(t *testing.T) {
	r := wantRule(t, Evidence{Files: files(".github/pull_request_template.md", "```release-note\nNONE\n```")}, "release-note", "required")
	hasEvidence(t, r, ".github/pull_request_template.md has a release-note block")
	wantRule(t, Evidence{Files: files(".github/pull_request_template.md", "```RELEASE-NOTE\n```")}, "release-note", "required")
	wantRule(t, Evidence{Files: files(".github/pull_request_template.md", "release-note without fence")}, "release-note", "")
	wantRule(t, Evidence{Files: files("CONTRIBUTING.md", "```release-note")}, "release-note", "")
	// Only the first template is consulted.
	wantRule(t, Evidence{Files: files(".github/pull_request_template.md", "hi", "PULL_REQUEST_TEMPLATE.md", "```release-note")}, "release-note", "")
}

func TestDetectChangelog(t *testing.T) {
	tests := []struct {
		name  string
		ev    Evidence
		level string
	}{
		{"changeset", Evidence{Files: files(".changeset/config.json", "{}")}, "required"},
		{"contributing", Evidence{Files: files("CONTRIBUTING.md", "Update the CHANGELOG.")}, "likely"},
		{"template", Evidence{Files: files(".github/pull_request_template.md", "- [ ] changelog updated")}, "likely"},
		{"neither", Evidence{Files: files("CONTRIBUTING.md", "hello", ".github/pull_request_template.md", "hi")}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { wantRule(t, tt.ev, "changelog", tt.level) })
	}
	r := wantRule(t, Evidence{Files: files("CONTRIBUTING.md", "changelog", ".github/pull_request_template.md", "changelog")}, "changelog", "likely")
	want := []string{"mentioned in CONTRIBUTING.md", "mentioned in .github/pull_request_template.md"}
	if !reflect.DeepEqual(r.Evidence, want) {
		t.Errorf("Evidence = %q, want %q", r.Evidence, want)
	}
	r = wantRule(t, Evidence{Files: files(".changeset/config.json", "{}", "CONTRIBUTING.md", "changelog")}, "changelog", "required")
	if !reflect.DeepEqual(r.Evidence, []string{".changeset/config.json"}) {
		t.Errorf("required Evidence = %q", r.Evidence)
	}
}

func TestDetectOrderAndUniqueness(t *testing.T) {
	ev := Evidence{
		PRs: 10,
		Files: files(
			"CONTRIBUTING.md", "CLA, DCO, changelog",
			".github/pull_request_template.md", "```release-note\n```",
			".github/dco.yml", "", ".prow.yaml", "", "commitlint.config.js", "",
			".changeset/config.json", "{}",
		),
		Checks: map[string]int{"cla/check": 5, "DCO": 5, "tide": 5, "commitlint": 5},
		Labels: map[string]int{"lgtm": 5},
	}
	got := Detect(ev)
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	want := []string{"cla", "dco", "prow", "commit-style", "pr-template", "release-note", "changelog"}
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("IDs = %v, want %v", ids, want)
	}
	for i := 0; i < 20; i++ {
		if again := Detect(ev); !reflect.DeepEqual(got, again) {
			t.Fatalf("Detect is not deterministic on run %d:\n%+v\n%+v", i, got, again)
		}
	}
	for _, r := range got {
		if r.Summary == "" || r.Do == "" || len(r.Evidence) == 0 {
			t.Errorf("rule %s is incomplete: %+v", r.ID, r)
		}
	}
}

func TestDetectContributingFirstFileWins(t *testing.T) {
	ev := Evidence{Files: files("docs/CONTRIBUTING.md", "git commit -s", ".github/CONTRIBUTING.md", "git commit -s")}
	r := wantRule(t, ev, "dco", "likely")
	hasEvidence(t, r, "mentioned in .github/CONTRIBUTING.md")
	// Probe order is CONTRIBUTING.md, .github/, docs/, .rst.
	for i, p := range contributingPaths {
		ev := Evidence{Files: files(p, "git commit -s")}
		r := wantRule(t, ev, "dco", "likely")
		hasEvidence(t, r, fmt.Sprintf("mentioned in %s", contributingPaths[i]))
	}
}
