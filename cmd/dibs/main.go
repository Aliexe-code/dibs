// SPDX-License-Identifier: Apache-2.0

// Command dibs helps open source contributors find issues that are actually
// free and communities that welcome outside contributors.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = ""

const usage = `dibs: find open source issues that are actually free.

Usage:
  dibs <command> [flags] [arguments]

Commands:
  health <owner/repo>...   How welcoming is this project to outside contributors?
  check  <issue>           Is this issue free to work on?
  find   <scope>...        Find issues that are actually free across repos and orgs.
  watch  <scope>...        Announce issues the moment they become free.
  who    [flags] <owner/repo> <path>
                           Who to ask or ping about a file or directory.
  rules  [flags] <owner/repo>
                           What do I have to do so my PR isn't blocked on process?
  mine   [flags]           Where are my open PRs stuck, and who are they waiting on?
  tui    [flags] [scope]...
                           Interactive terminal UI: my PRs, free issues, review requests.
  flaky  [flags] <owner/repo>
                           Flaky-test issues free to take.
  flaky  run [flags] <packages...> [-- go test flags]
                           Run tests many times and find the ones that fail sometimes.
  doctor [flags]           Check token, rate limits, cache and terminal.
  version                  Print the version

Run "dibs <command> -h" for command flags.

Authentication: $GITHUB_TOKEN, $GH_TOKEN, or a logged-in "gh" CLI.
`

// errUsage signals a usage error: the message was already printed, exit 2.
var errUsage = errors.New("usage")

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
	case errors.Is(err, errUsage):
		os.Exit(2)
	case errors.Is(err, errReported):
		os.Exit(1)
	default:
		fmt.Fprintln(os.Stderr, "dibs:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "health":
		return runHealth(ctx, rest, stdout, stderr)
	case "check":
		return runCheck(ctx, rest, stdout, stderr)
	case "find":
		return runFind(ctx, rest, stdout, stderr)
	case "watch":
		return runWatch(ctx, rest, stdout, stderr)
	case "who":
		return runWho(ctx, rest, stdout, stderr)
	case "rules":
		return runRules(ctx, rest, stdout, stderr)
	case "mine":
		return runMine(ctx, rest, stdout, stderr)
	case "tui":
		return runTUI(ctx, rest, stdout, stderr)
	case "flaky":
		return runFlaky(ctx, rest, stdout, stderr)
	case "doctor":
		return runDoctor(ctx, rest, stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintln(stdout, "dibs", buildVersion())
		return nil
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return nil
	default:
		fmt.Fprintf(stderr, "dibs: unknown command %q\n\n%s", cmd, usage)
		return errUsage
	}
}

// parseFlags parses flags that may appear before, between or after positional
// arguments ("dibs health a/b --json c/d"), which the flag package alone does not allow.
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, flag.ErrHelp // -h: usage already printed, exit 0
			}
			return nil, errUsage
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
