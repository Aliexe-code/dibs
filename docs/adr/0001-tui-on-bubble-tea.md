# 1. The terminal UI is built on Bubble Tea v2

Status: accepted

## Context

`dibs` is a set of one-shot commands: each runs, prints a table and exits. Several of
them answer questions that lead to a follow-up (which of my PRs is stuck, what do the
rules of that repo say, is this issue still free), and today each follow-up is another
command and another API round trip. We want one interactive screen that brings these
together: your PRs and who they wait on, free issues, PRs waiting for your review, and a
drill-down into an issue, a repo's rules and its health.

The project is small, has one dependency-free core (`internal/...` plus the standard
library), and is installed with `go install`. A UI library must fit that: pure Go, no cgo,
no runtime assets, testable without a terminal.

## Decision

Use Charm's v2 line:

- `charm.land/bubbletea/v2` for the Elm-style loop (`Init`, `Update`, `View`) and commands,
- `charm.land/bubbles/v2` for `list` (filtering), `spinner`, `help`, `key` and later `viewport`,
- `charm.land/lipgloss/v2` for styling.

The UI lives in `internal/tui` behind one seam, `Sources`: every call to the network or the
operating system (GitHub, opening a browser) is a function field that the CLI fills with the
existing `Run` functions and tests fill with fakes. `Update` never does I/O; loads are
`tea.Cmd`s that carry a sequence number so a stale result is dropped, and they run with a
context that is cancelled on quit.

We do not use `teatest`: it is an experimental module published only as pseudo-versions.
Tests drive the model directly through `Update` and `View`, and compare rendered screens
(ANSI stripped) with golden files.

## Alternatives considered

- **tview** (on tcell): a widget toolkit with its own event loop and global state. It is
  quick for forms and tables, but its model is imperative and mutable, which makes
  driving it from a plain `Update`/`View` test hard, and it does not give us the
  command/message separation we use to keep I/O out of the UI.
- **Raw tcell**: full control and few dependencies, but we would write our own layout, list
  filtering, help and focus handling. Too much code for a screen that is mostly lists.
- **Plain ANSI escapes** (and `x/term`): no dependencies, but resize handling, key parsing,
  alt screen, colour downgrade and wide-character width are all ours to get wrong.

## Dependency rule

Only `internal/tui` and `cmd/dibs/tui.go` may import the Charm libraries (`charm.land/...`
and `github.com/charmbracelet/...`). Every other package, the whole analysis core included,
stays on the standard library plus this repository. `TestOnlyTUIImportsCharm` in `cmd/dibs`
parses every Go file's imports and fails the build if that changes.

## Consequences

- Good: the Elm architecture keeps screens small and testable; list filtering, help text and
  spinners come for free; the UI cannot drift into the core because of the rule above.
- Good: the seam makes the TUI independent of GitHub: all behaviour is covered with fakes and
  no network.
- Cost: the module graph grows (about twenty indirect modules), and the libraries require
  Go 1.26, so the `go` directive in `go.mod` moved from 1.25 to 1.26. Prebuilt binaries are
  unaffected; `go install` needs a Go 1.26 toolchain (or one that can download it).
- Cost: the test harness is coupled to bubbletea internals. `tea.Sequence` and
  `tea.SetClipboard` produce unexported message types, so the harness converts the former by
  reflection (failing loudly on any shape it does not know) and compares the latter by value
  equality. A bubbletea upgrade may need harness changes.
- Cost: the v2 libraries are young and their APIs differ from v1 (for example `View()` returns
  a `tea.View`, keys arrive as `tea.KeyPressMsg`, and colours are applied by the program, not
  by the style). Pinning exact versions in `go.mod` limits surprises.
- Colour: lipgloss v2 styles always carry colour; Bubble Tea detects the terminal profile when
  it writes the frame, so `NO_COLOR` and `TERM=dumb` fall back to plain text with no code in
  `dibs`. A test pins that behaviour.
