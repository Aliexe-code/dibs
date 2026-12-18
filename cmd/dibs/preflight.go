// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/Aliexe-code/dibs/internal/preflight"
)

const preflightHelp = `Usage: dibs preflight [flags] [path]

Check a local Git repository before opening a pull request. The check is local
only and exits 1 when the repository is not ready.

Flags:
`

func runPreflight(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print JSON instead of text")
	fs.Usage = func() { fmt.Fprint(stderr, preflightHelp); fs.PrintDefaults() }
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) > 1 {
		fs.Usage()
		return errUsage
	}
	dir := "."
	if len(pos) == 1 {
		dir = pos[0]
	}
	rep := preflight.Run(ctx, dir)
	if *asJSON {
		if err := encodeJSON(stdout, rep); err != nil {
			return err
		}
	} else {
		for _, c := range rep.Checks {
			fmt.Fprintf(stdout, "%-10s %-4s %s\n", c.Name, c.Status, c.Detail)
		}
	}
	if rep.Failed() {
		return errReported
	}
	return nil
}
