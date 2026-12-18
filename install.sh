#!/bin/sh
# SPDX-License-Identifier: Apache-2.0
#
# dibs installer for Linux and macOS.
#   curl -fsSL https://raw.githubusercontent.com/Aliexe-code/dibs/main/install.sh | sh
#
# Environment:
#   DIBS_VERSION      release to install, e.g. v0.5.0 or 0.5.0 (default: latest)
#   DIBS_INSTALL_DIR  target directory (default: $HOME/.local/bin)
set -eu

REPO="Aliexe-code/dibs"
BASE="https://github.com/$REPO/releases"

say() { printf '%s\n' "$*"; }
die() { printf 'error: %s\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

fetch() { # fetch <url> <dest>
	if have curl; then
		curl -fsSL -o "$2" "$1" || die "download failed: $1"
	else
		wget -q -O "$2" "$1" || die "download failed: $1"
	fi
}

latest_tag() {
	if have curl; then
		url=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$BASE/latest") || die "could not reach $BASE/latest"
	else
		url=$(wget --spider -S "$BASE/latest" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tail -n 1 | tr -d '\r') || true
		[ -n "$url" ] || die "could not reach $BASE/latest"
	fi
	printf '%s\n' "${url##*/tag/}"
}

sha256_of() {
	if have sha256sum; then
		sha256sum "$1" | cut -d ' ' -f 1
	elif have shasum; then
		shasum -a 256 "$1" | cut -d ' ' -f 1
	else
		die "need sha256sum or shasum to verify the download"
	fi
}

main() {
	have curl || have wget || die "need curl or wget"
	have tar || die "need tar"

	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) die "unsupported OS $(uname -s); on Windows use install.ps1" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) die "unsupported architecture $(uname -m)" ;;
	esac

	tag=${DIBS_VERSION:-}
	if [ -z "$tag" ]; then
		tag=$(latest_tag)
		[ -n "$tag" ] && [ "${tag#*/}" = "$tag" ] || die "could not determine the latest release"
	fi
	case "$tag" in
	v*) ;;
	*) tag="v$tag" ;;
	esac
	ver=${tag#v}
	dir=${DIBS_INSTALL_DIR:-$HOME/.local/bin}

	asset="dibs_${ver}_${os}_${arch}.tar.gz"
	tmp=$(mktemp -d) || die "could not create a temp dir"
	# shellcheck disable=SC2064
	trap "rm -f '$tmp/$asset' '$tmp/checksums.txt' '$tmp/dibs'; rmdir '$tmp' 2>/dev/null || true" EXIT
	trap 'exit 130' INT TERM

	say "downloading dibs $tag ($os/$arch)"
	fetch "$BASE/download/$tag/$asset" "$tmp/$asset"
	fetch "$BASE/download/$tag/checksums.txt" "$tmp/checksums.txt"

	want=$(awk -v f="$asset" '$2 == f || $2 == "*" f { print $1; exit }' "$tmp/checksums.txt")
	[ -n "$want" ] || die "no checksum for $asset in checksums.txt"
	got=$(sha256_of "$tmp/$asset")
	[ "$got" = "$want" ] || die "checksum mismatch for $asset (expected $want, got $got); nothing installed"

	tar -xzf "$tmp/$asset" -C "$tmp" dibs || die "could not extract dibs from $asset"

	mkdir -p "$dir" 2>/dev/null || die "cannot create $dir; set DIBS_INSTALL_DIR to a writable directory or run with sudo"
	[ -w "$dir" ] || die "$dir is not writable; set DIBS_INSTALL_DIR to a writable directory or run with sudo"
	# Install under a temp name and rename, so replacing a running binary works.
	cp "$tmp/dibs" "$dir/.dibs.new" || die "could not write to $dir"
	chmod 0755 "$dir/.dibs.new"
	mv -f "$dir/.dibs.new" "$dir/dibs" || die "could not install to $dir/dibs"

	installed=$("$dir/dibs" version 2>/dev/null | sed 's/^dibs //') || installed=$tag
	say "installed dibs ${installed:-$tag} to $dir/dibs"

	case ":${PATH:-}:" in
	*":$dir:"*) ;;
	*)
		say ""
		say "$dir is not on your PATH. Add it with:"
		case "${SHELL:-}" in
		*/zsh) say "  echo 'export PATH=\"$dir:\$PATH\"' >> ~/.zshrc" ;;
		*/bash) say "  echo 'export PATH=\"$dir:\$PATH\"' >> ~/.bashrc" ;;
		*/fish) say "  fish_add_path $dir" ;;
		*) say "  echo 'export PATH=\"$dir:\$PATH\"' >> ~/.profile" ;;
		esac
		;;
	esac

	say ""
	say "next steps:"
	say "  gh auth login            (or export GITHUB_TOKEN=...; dibs works without one, at 60 requests an hour)"
	say "  dibs doctor              check the token, rate limits and terminal"
	say "  dibs tui org:etcd-io --label \"good first issue\""
}

main "$@"
