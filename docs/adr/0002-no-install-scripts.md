# 2. Installation and upgrades are Go code, not scripts

Status: accepted

## Context

v0.5 shipped one-line installers: `install.sh` for macOS and Linux, `install.ps1` for Windows.
Both worked, but they were the only non-Go code in the repository, and they duplicated the same
logic twice: pick the archive for the OS and CPU, verify `checksums.txt`, unpack, install, and
print PATH advice. That logic also had to stay in step with `.goreleaser.yaml`.

The project aims to be Go only: one language to read, test and review, and no shell to audit
before piping it into a shell. Removing the scripts must not remove installation, though.

## Decision

- Delete `install.sh` and `install.ps1`.
- Add `dibs upgrade`, backed by `internal/upgrade`. It resolves the release (the latest, or
  `--version`), downloads the archive for `runtime.GOOS`/`runtime.GOARCH`, verifies it against the
  release's `checksums.txt`, and replaces the running binary. `--dir` installs elsewhere and
  `--check` only reports whether a newer release exists.
- `dibs upgrade` refuses to overwrite a Homebrew install (it points at `brew upgrade dibs`), and
  on Windows it renames the running executable aside before moving the new one in, because a
  running executable cannot be replaced but can be renamed.
- First installs stay script-free: Homebrew, `go install`, or the release archive. CI runs the
  same end-to-end checks the installer job ran, now through `go run ./cmd/dibs upgrade --dir ...`
  on Linux, macOS and Windows.

## Alternatives considered

- **Keep the scripts.** Cheapest, but leaves the repository not-Go and keeps two copies of the
  release logic.
- **Delete the scripts and document Homebrew and `go install` only.** Works for macOS, Linux with
  Homebrew, and anyone with a Go toolchain, but leaves everyone else (notably Windows) with no
  automated way to update except re-downloading an archive by hand.
- **A separate `dibs-install` binary.** Same code, but a second artifact to build, publish and
  keep in step; a subcommand ships with the binary people already have.

## Consequences

- Good: no shell or PowerShell in the repository; one implementation of the release logic, tested
  with fake servers like the rest of the code.
- Good: updates work the same on all three OSes and need no Go toolchain.
- Cost: there is no script-free one-line *first* install for Linux users without Homebrew or Go;
  they download the archive once. That is the price of removing the scripts.
- Cost: the asset names in `internal/upgrade/assetName` must match `.goreleaser.yaml`; a comment
  in both files says so.
