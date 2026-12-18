// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"runtime"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/upgrade"
)

const upgradeHelp = `Usage: dibs upgrade [flags]

Replace the dibs binary with a release from GitHub. With no flags this
installs the latest release over the binary you are running: the archive
for your OS and CPU is downloaded, checked against the release's
checksums.txt, and put in place. Running it again later is how dibs
updates itself.

Flags:
`

func runUpgrade(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("upgrade", flag.ContinueOnError)
	fs.SetOutput(stderr)
	version := fs.String("version", "", "release to install, such as v0.5.0 (default: the latest)")
	dir := fs.String("dir", "", "install into this directory instead of the running binary's")
	check := fs.Bool("check", false, "only report whether the running version is the latest")
	fs.Usage = func() { fmt.Fprint(stderr, upgradeHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}

	tok, _ := github.TokenSource() // optional: avoids the anonymous rate limit
	res, err := upgrade.Run(ctx, upgrade.Deps{
		Token:   tok,
		Current: buildVersion(),
		GOOS:    runtime.GOOS,
		GOARCH:  runtime.GOARCH,
		Stdout:  stdout,
	}, upgrade.Options{Version: *version, Dir: *dir, Check: *check})
	if err != nil {
		return err
	}
	if *check {
		if res.Outdated() {
			fmt.Fprintf(stdout, "dibs %s is available (you have %s)\n", res.Latest, res.Current)
		} else {
			fmt.Fprintf(stdout, "dibs %s is up to date\n", res.Latest)
		}
	}
	return nil
}
