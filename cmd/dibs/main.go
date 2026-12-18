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

	"github.com/Aliexe-code/dibs/internal/github"
)

// version is set at build time: -ldflags "-X main.version=v0.1.0".
var version = ""

const usage = `dibs: find open source issues that are actually free.

Usage:
  dibs <command> [flags] [arguments]

Run plain dibs in a terminal to open the interactive TUI.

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
  preflight [flags] [path] Check a local repository before opening a PR.
  cache  info|clear        Show or delete the on-disk response cache.
  upgrade [flags]          Replace dibs with a newer release, or install the one you name.
  version                  Print the version

Global flags (any command, before a literal "--"):
  --refresh                Recheck cached repo data with GitHub instead of reusing it.
  --no-cache               Do not read or write the response cache.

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
		if tuiIsInteractive(stdout) {
			return runTUI(ctx, nil, stdout, stderr)
		}
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	ctx, args = applyGlobalFlags(ctx, args)
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return errUsage
	}
	switch cmd, rest := args[0], args[1:]; cmd {
	case "cache":
		return runCache(ctx, rest, stdout, stderr)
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
	case "preflight":
		return runPreflight(ctx, rest, stdout, stderr)
	case "upgrade":
		return runUpgrade(ctx, rest, stdout, stderr)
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

// applyGlobalFlags strips the global flags from args and marks ctx with them.
func applyGlobalFlags(ctx context.Context, args []string) (context.Context, []string) {
	args, noCache, refresh := stripGlobalFlags(args)
	if noCache {
		ctx = github.WithoutCache(ctx)
	}
	if refresh {
		ctx = github.WithRefresh(ctx)
	}
	return ctx, args
}

// stripGlobalFlags removes --no-cache and --refresh (also with one dash) from
// args, up to a literal "--": everything after it belongs to the command, as in
// "dibs flaky run ./... -- -refresh".
func stripGlobalFlags(args []string) (rest []string, noCache, refresh bool) {
	rest = make([]string, 0, len(args))
	for i, a := range args {
		switch a {
		case "--":
			return append(rest, args[i:]...), noCache, refresh
		case "--no-cache", "-no-cache":
			noCache = true
		case "--refresh", "-refresh":
			refresh = true
		default:
			rest = append(rest, a)
		}
	}
	return rest, noCache, refresh
}

// parseArgs parses flags that may appear before, between or after positional
// arguments ("dibs health a/b --json c/d"), which the flag package alone does not
// allow. It returns the flag package's own error, flag.ErrHelp included.
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// parseFlags is parseArgs for the commands: a flag error has already been
// printed by the flag set, so it becomes errUsage (exit 2), and -h becomes
// flag.ErrHelp (exit 0).
func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	positional, err := parseArgs(fs, args)
	switch {
	case err == nil:
		return positional, nil
	case errors.Is(err, flag.ErrHelp):
		return nil, flag.ErrHelp // -h: usage already printed, exit 0
	}
	return nil, errUsage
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
