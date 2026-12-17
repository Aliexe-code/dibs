// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/rules"
)

const rulesHelp = `Usage: dibs rules [flags] <owner/repo | repo URL>

Answers "what do I have to do so my PR isn't blocked on process?" before
you write any code: DCO sign-off, a CLA, Prow commands, commit-message
style, the PR template, release notes and the changelog.

Each rule says what to do and shows the evidence behind it.
  REQUIRED  a machine enforces it: a bot check, a config file, a label
  LIKELY    only docs or convention suggest it

Evidence comes from the repo's contribution files, its recent commits and
its recent merged PRs (their checks and labels).

Flags:
`

// ruleIDWidth fits the longest rule ID ("commit-style") in the table.
const ruleIDWidth = 12

func runRules(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	fs.SetOutput(stderr)
	prs := fs.Int("prs", rules.DefaultPRs, "how many recent merged PRs to sample for checks and labels")
	asJSON := fs.Bool("json", false, "print JSON instead of a table")
	fs.Usage = func() { fmt.Fprint(stderr, rulesHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		fs.Usage()
		return errUsage
	}
	repo, err := github.ParseRepo(pos[0])
	if err != nil {
		fs.Usage()
		return fmt.Errorf("%w: %v", errUsage, err)
	}

	rep, err := rules.Run(ctx, findNewClient(), repo, rules.Options{PRs: *prs})
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	printRules(stdout, rep)
	return nil
}

func printRules(w io.Writer, rep rules.Report) {
	if rep.Contributing != "" {
		fmt.Fprintf(w, "%s  ·  read first: %s\n\n", rep.Repo, rep.Contributing)
	} else {
		fmt.Fprintf(w, "%s\n\n", rep.Repo)
	}
	if len(rep.Rules) == 0 {
		fmt.Fprintln(w, "No contribution rules detected. Read the README and recent merged PRs.")
	}
	for _, section := range []struct{ title, level string }{
		{"REQUIRED", rules.Required},
		{"LIKELY", rules.Likely},
	} {
		printed := false
		for _, r := range rep.Rules {
			if r.Level != section.level {
				continue
			}
			if !printed {
				fmt.Fprintln(w, section.title)
				printed = true
			}
			indent := strings.Repeat(" ", 2+ruleIDWidth+2)
			fmt.Fprintf(w, "  %-*s  %s\n", ruleIDWidth, r.ID, r.Summary)
			fmt.Fprintf(w, "%sdo: %s\n", indent, r.Do)
			fmt.Fprintf(w, "%sevidence: %s\n", indent, strings.Join(r.Evidence, "; "))
		}
	}
	if len(rep.Notes) > 0 {
		fmt.Fprintln(w)
	}
	for _, n := range rep.Notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
}
