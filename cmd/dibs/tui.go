// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/Aliexe-code/dibs/internal/mine"
	"github.com/Aliexe-code/dibs/internal/tui"
)

const tuiHelp = `Usage: dibs tui [flags]

An interactive terminal UI: your open PRs and who they are waiting on, and the
PRs waiting for your review. Press ? inside for the keys.

Flags:
`

// errReported means the message was already printed: exit 1 without the "dibs:" prefix.
var errReported = errors.New("reported")

// tuiIsInteractive reports whether stdin and stdout are terminals; replaceable in tests.
var tuiIsInteractive = func(stdout io.Writer) bool {
	f, ok := stdout.(*os.File)
	return ok && term.IsTerminal(f.Fd()) && term.IsTerminal(os.Stdin.Fd())
}

// tuiRun starts the UI; replaceable in tests.
var tuiRun = tui.Run

func runTUI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("tui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	user := fs.String("user", "", "GitHub login (default: the authenticated user)")
	fs.Usage = func() { fmt.Fprint(stderr, tuiHelp); fs.PrintDefaults() }

	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 0 {
		fs.Usage()
		return errUsage
	}
	if !tuiIsInteractive(stdout) {
		fmt.Fprintln(stderr, "dibs tui needs an interactive terminal")
		return errReported
	}
	return tuiRun(ctx, tuiSources(*user), tui.Options{User: *user})
}

// tuiSources wires the UI to the real modules. Find, Check, Rules and Health
// stay nil until the screens that use them exist.
func tuiSources(user string) tui.Sources {
	client := findNewClient()
	return tui.Sources{
		Mine: func(ctx context.Context) (mine.Report, error) {
			return mine.Run(ctx, client, mine.Options{User: user}, time.Now())
		},
		OpenURL: openURL,
		Now:     time.Now,
	}
}

// openURL opens a web page in the user's browser. Only http(s) URLs are accepted,
// so a URL can never be taken for a command-line flag or another scheme.
func openURL(url string) error {
	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return fmt.Errorf("refusing to open %q: not an http(s) URL", url)
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
