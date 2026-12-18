// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"

	"github.com/Aliexe-code/dibs/internal/doctor"
	"github.com/Aliexe-code/dibs/internal/github"
)

const doctorHelp = `Usage: dibs doctor [flags]

Checks that dibs can do its job: whether a GitHub token is found and
accepted, how much of each API rate limit is left, the cache, the
terminal and the dibs version.

Each check prints ok, warn or fail. The exit code is 1 when any check
fails, 0 otherwise. Tokens are never printed.

Flags:
`

// doctorNewClient builds the client and names where its token came from.
// Tests replace it.
var doctorNewClient = func() (*github.Client, string) {
	tok, src := github.TokenSource()
	return github.New(tok), src
}

// doctorIsTerminal reports whether w is a terminal. Tests replace it.
var doctorIsTerminal = func(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func runDoctor(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print JSON instead of text")
	fs.Usage = func() { fmt.Fprint(stderr, doctorHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}

	client, source := doctorNewClient()
	client.MaxRetries = 0 // never wait out a rate limit
	report := doctor.Run(ctx, doctor.Deps{
		GitHub:      client,
		TokenSource: source,
		Getenv:      os.Getenv,
		IsTerminal:  doctorIsTerminal(stdout),
		Version:     buildVersion(),
		GoVersion:   runtime.Version(),
		Now:         time.Now(),
	})
	if *asJSON {
		if err := encodeJSON(stdout, report); err != nil {
			return err
		}
	} else {
		report.WriteText(stdout)
	}
	if report.Failed() {
		return errReported
	}
	return nil
}
