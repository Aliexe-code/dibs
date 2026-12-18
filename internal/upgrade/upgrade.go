// SPDX-License-Identifier: Apache-2.0

// Package upgrade installs a dibs release over a binary.
//
// It does what the install scripts the project used to ship did: pick the
// release archive for this OS and CPU, verify it against the release's
// checksums.txt and put the binary in place. Doing it in Go keeps the project
// free of install scripts and works the same on Linux, macOS and Windows.
package upgrade

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	// Repo is the GitHub repository releases are downloaded from.
	Repo = "Aliexe-code/dibs"
	// DefaultAPIBase is the public GitHub API.
	DefaultAPIBase = "https://api.github.com"
	// DefaultDownloadBase is where release assets live.
	DefaultDownloadBase = "https://github.com/" + Repo + "/releases/download"
)

// maxBinary bounds what is read from an archive, so a wrong or hostile file
// cannot exhaust memory.
const maxBinary = 256 << 20

// Deps is what Run needs from the outside world. Tests fill it with fakes;
// the zero value works for a real upgrade.
type Deps struct {
	HTTP         *http.Client
	APIBase      string // GitHub API; tests point this at a fake server
	DownloadBase string // release download URL prefix
	Token        string // optional; avoids the anonymous API rate limit
	GOOS         string // defaults to runtime.GOOS
	GOARCH       string // defaults to runtime.GOARCH
	Current      string // the running version, e.g. v0.5.0 or "dev"
	Executable   func() (string, error)
	Stdout       io.Writer // progress; io.Discard by default
}

func (d Deps) withDefaults() Deps {
	if d.HTTP == nil {
		d.HTTP = &http.Client{Timeout: 10 * time.Minute}
	}
	if d.APIBase == "" {
		d.APIBase = DefaultAPIBase
	}
	if d.DownloadBase == "" {
		d.DownloadBase = DefaultDownloadBase
	}
	if d.GOOS == "" {
		d.GOOS = runtime.GOOS
	}
	if d.GOARCH == "" {
		d.GOARCH = runtime.GOARCH
	}
	if d.Executable == nil {
		d.Executable = os.Executable
	}
	if d.Stdout == nil {
		d.Stdout = io.Discard
	}
	return d
}

// Options chooses what to install and where.
type Options struct {
	Version string // release tag to install, e.g. v0.5.0 or 0.5.0; empty means the latest
	Dir     string // install into this directory; empty means the running binary's directory
	Check   bool   // do not install, only report whether the current version is the latest
}

// Result describes what Run found or did.
type Result struct {
	Current string // the version that was running
	Latest  string // the release that was installed, or the one --check found
	Path    string // where the binary lives; empty for --check
}

// Outdated reports whether Latest is a different release than Current.
func (r Result) Outdated() bool { return !sameVersion(r.Current, r.Latest) }

// Run installs the requested release over the target binary. With opts.Check it
// only resolves the release and changes nothing.
func Run(ctx context.Context, d Deps, opts Options) (Result, error) {
	d = d.withDefaults()
	switch d.GOOS {
	case "linux", "darwin", "windows":
	default:
		return Result{}, fmt.Errorf("unsupported OS %s", d.GOOS)
	}
	switch d.GOARCH {
	case "amd64", "arm64":
	default:
		return Result{}, fmt.Errorf("unsupported architecture %s", d.GOARCH)
	}

	tag, err := d.resolveTag(ctx, opts.Version)
	if err != nil {
		return Result{}, err
	}
	res := Result{Current: d.Current, Latest: tag}
	if opts.Check {
		return res, nil
	}

	target, self, err := d.target(opts)
	if err != nil {
		return Result{}, err
	}
	res.Path = target
	// Only the running binary is known to be at Current; a --dir target may be
	// anything, so there the release is installed (again) to prove it works.
	if self && sameVersion(d.Current, tag) {
		fmt.Fprintf(d.Stdout, "dibs %s is already installed at %s\n", tag, target)
		return res, nil
	}
	if err := d.install(ctx, tag, target); err != nil {
		return Result{}, err
	}
	return res, nil
}

// target resolves the binary to replace: opts.Dir/dibs, or the running binary.
// self reports whether target is the running binary.
func (d Deps) target(opts Options) (target string, self bool, err error) {
	if opts.Dir != "" {
		return filepath.Join(opts.Dir, binaryName(d.GOOS)), false, nil
	}
	exe, err := d.Executable()
	if err != nil {
		return "", false, fmt.Errorf("locating the running binary: %w", err)
	}
	// Follow symlinks so the real file is replaced, not the link.
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	if brewManaged(exe) {
		return "", false, fmt.Errorf("%s is managed by Homebrew; run \"brew upgrade dibs\" instead", exe)
	}
	return exe, true, nil
}

func binaryName(goos string) string {
	if goos == "windows" {
		return "dibs.exe"
	}
	return "dibs"
}

// brewManaged reports whether path belongs to a Homebrew install. Casks live in
// Caskroom, formulas in Cellar; overwriting either would leave Homebrew's
// bookkeeping wrong.
func brewManaged(path string) bool {
	p := filepath.ToSlash(path)
	return strings.Contains(p, "/Cellar/") || strings.Contains(p, "/Caskroom/")
}

// resolveTag returns the release tag to install, asking GitHub for the latest
// one when opts did not name a version.
func (d Deps) resolveTag(ctx context.Context, version string) (string, error) {
	if strings.TrimSpace(version) != "" {
		return normalizeTag(version), nil
	}
	url := strings.TrimRight(d.APIBase, "/") + "/repos/" + Repo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "dibs-upgrade")
	if d.Token != "" {
		req.Header.Set("Authorization", "Bearer "+d.Token)
	}
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("finding the latest release: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("finding the latest release: %s", resp.Status)
	}
	var release struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&release); err != nil {
		return "", fmt.Errorf("finding the latest release: %w", err)
	}
	if release.TagName == "" {
		return "", errors.New("the latest release has no tag")
	}
	return normalizeTag(release.TagName), nil
}

// normalizeTag accepts both "0.5.0" and "v0.5.0" and returns the tag form.
func normalizeTag(v string) string {
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "v") {
		return v
	}
	return "v" + v
}

func sameVersion(a, b string) bool {
	return strings.TrimPrefix(strings.TrimSpace(a), "v") == strings.TrimPrefix(strings.TrimSpace(b), "v")
}

// install downloads, verifies and unpacks the release, then replaces target.
func (d Deps) install(ctx context.Context, tag, target string) error {
	asset := assetName(strings.TrimPrefix(tag, "v"), d.GOOS, d.GOARCH)
	base := strings.TrimRight(d.DownloadBase, "/") + "/" + tag
	fmt.Fprintf(d.Stdout, "downloading dibs %s (%s/%s)\n", tag, d.GOOS, d.GOARCH)

	tmp, err := os.MkdirTemp("", "dibs-upgrade-")
	if err != nil {
		return fmt.Errorf("creating a temp dir: %w", err)
	}
	defer os.RemoveAll(tmp)

	archive := filepath.Join(tmp, asset)
	if err := d.download(ctx, base+"/"+asset, archive); err != nil {
		if errors.Is(err, errNotFound) {
			// A release is visible as soon as it is published, a minute or two
			// before its binaries finish uploading.
			return fmt.Errorf("dibs %s has no %s/%s download yet; its binaries may still be uploading, try again in a few minutes (%w)",
				tag, d.GOOS, d.GOARCH, err)
		}
		return err
	}
	sums := filepath.Join(tmp, "checksums.txt")
	if err := d.download(ctx, base+"/checksums.txt", sums); err != nil {
		return err
	}

	want, err := checksumFor(sums, asset)
	if err != nil {
		return err
	}
	got, err := fileSHA256(archive)
	if err != nil {
		return err
	}
	if !strings.EqualFold(got, want) {
		return fmt.Errorf("checksum mismatch for %s (expected %s, got %s); nothing installed", asset, want, got)
	}

	bin, err := extractBinary(archive, asset, d.GOOS)
	if err != nil {
		return err
	}
	if err := installFile(target, bin, d.GOOS); err != nil {
		return err
	}
	fmt.Fprintf(d.Stdout, "installed dibs %s to %s\n", tag, target)
	return nil
}

// assetName mirrors the archive names in .goreleaser.yaml.
func assetName(version, goos, goarch string) string {
	if goos == "windows" {
		return fmt.Sprintf("dibs_%s_%s_%s.zip", version, goos, goarch)
	}
	return fmt.Sprintf("dibs_%s_%s_%s.tar.gz", version, goos, goarch)
}

// errNotFound is a download that answered 404 Not Found.
var errNotFound = errors.New("404 Not Found")

func (d Deps) download(ctx context.Context, url, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "dibs-upgrade")
	resp, err := d.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("downloading %s: %w", url, errNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: %s", url, resp.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("downloading %s: %w", url, err)
	}
	return nil
}

// checksumFor finds name's SHA-256 in a goreleaser checksums.txt.
func checksumFor(path, name string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if strings.TrimPrefix(fields[1], "*") == name {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("no checksum for %s in checksums.txt", name)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractBinary returns the dibs binary from a release archive.
func extractBinary(path, asset, goos string) ([]byte, error) {
	if goos == "windows" {
		return extractZip(path, asset)
	}
	return extractTarGz(path, asset)
}

func extractTarGz(path, asset string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", asset, err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", asset, err)
		}
		if h.Typeflag != tar.TypeReg || filepath.Base(h.Name) != "dibs" {
			continue
		}
		return readBinary(tr)
	}
	return nil, fmt.Errorf("%s does not contain dibs", asset)
}

func extractZip(path, asset string) ([]byte, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", asset, err)
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if filepath.Base(zf.Name) != "dibs.exe" {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", asset, err)
		}
		defer rc.Close()
		return readBinary(rc)
	}
	return nil, fmt.Errorf("%s does not contain dibs.exe", asset)
}

func readBinary(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxBinary))
	if err != nil {
		return nil, err
	}
	if len(b) >= maxBinary {
		return nil, fmt.Errorf("the binary in the archive is larger than %d MiB", maxBinary>>20)
	}
	return b, nil
}

// installFile writes bin to target, replacing it atomically where the OS allows.
func installFile(target string, bin []byte, goos string) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	// A .old file left by an earlier Windows upgrade is no longer running.
	_ = os.Remove(target + ".old")

	f, err := os.CreateTemp(dir, ".dibs-new-")
	if err != nil {
		return fmt.Errorf("writing to %s: %w", dir, err)
	}
	tmp := f.Name()
	if _, err := f.Write(bin); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("writing to %s: %w", dir, err)
	}
	if err := f.Chmod(0o755); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("writing to %s: %w", dir, err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("writing to %s: %w", dir, err)
	}
	if err := replace(tmp, target, goos); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// replace moves tmp over target. Windows cannot replace a running executable
// but can rename it, so the old binary is moved aside and removed later.
func replace(tmp, target, goos string) error {
	if goos == "windows" {
		old := target + ".old"
		if err := os.Rename(target, old); err == nil {
			if err := os.Rename(tmp, target); err != nil {
				_ = os.Rename(old, target) // put the old binary back
				return fmt.Errorf("installing %s: %w", target, err)
			}
			_ = os.Remove(old)
			return nil
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		return fmt.Errorf("installing %s: %w", target, err)
	}
	return nil
}
