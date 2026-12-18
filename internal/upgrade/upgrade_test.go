// SPDX-License-Identifier: Apache-2.0

package upgrade

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	newBinary = "the new dibs binary"
	tag       = "v0.9.0"
	asset     = "dibs_0.9.0_linux_amd64.tar.gz"
)

// releaseServer serves a fake GitHub: the latest release and one archive with
// its checksums. Requests are counted so tests can prove what was fetched.
type releaseServer struct {
	*httptest.Server
	requests atomic.Int64
	// sums overrides checksums.txt when non-empty.
	sums string
	// archive overrides the served archive when non-nil.
	archive []byte
	// latestStatus overrides the API status when non-zero.
	latestStatus int
	// archiveStatus overrides the archive download status when non-zero.
	archiveStatus int
}

func newReleaseServer(t *testing.T) *releaseServer {
	t.Helper()
	rs := &releaseServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/Aliexe-code/dibs/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		rs.requests.Add(1)
		if rs.latestStatus != 0 {
			w.WriteHeader(rs.latestStatus)
			return
		}
		fmt.Fprintf(w, `{"tag_name":%q}`, tag)
	})
	mux.HandleFunc("/download/"+tag+"/"+asset, func(w http.ResponseWriter, r *http.Request) {
		rs.requests.Add(1)
		if rs.archiveStatus != 0 {
			w.WriteHeader(rs.archiveStatus)
			return
		}
		w.Write(rs.archive)
	})
	mux.HandleFunc("/download/"+tag+"/checksums.txt", func(w http.ResponseWriter, r *http.Request) {
		rs.requests.Add(1)
		fmt.Fprint(w, rs.sums)
	})
	rs.Server = httptest.NewServer(mux)
	t.Cleanup(rs.Close)
	rs.archive = tarGz(t, map[string]string{"dibs": newBinary, "LICENSE": "Apache-2.0"})
	rs.sums = fmt.Sprintf("%s  %s\n", sha256Hex(rs.archive), asset)
	return rs
}

func (rs *releaseServer) deps(t *testing.T) Deps {
	t.Helper()
	return Deps{
		HTTP:         rs.Client(),
		APIBase:      rs.URL,
		DownloadBase: rs.URL + "/download",
		GOOS:         "linux",
		GOARCH:       "amd64",
		Current:      "v0.5.0",
		Executable:   func() (string, error) { return "", fmt.Errorf("must not be called with --dir") },
		Stdout:       &bytes.Buffer{},
	}
}

func TestRunInstallsLatestOverExistingBinary(t *testing.T) {
	rs := newReleaseServer(t)
	dir := t.TempDir()
	target := filepath.Join(dir, "dibs")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	d := rs.deps(t)
	var out bytes.Buffer
	d.Stdout = &out
	res, err := Run(context.Background(), d, Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if res.Latest != tag || res.Current != "v0.5.0" || !res.Outdated() {
		t.Fatalf("result = %+v", res)
	}
	if res.Path != target {
		t.Errorf("path = %q, want %q", res.Path, target)
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != newBinary {
		t.Errorf("installed %q, want %q", got, newBinary)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("mode = %v, want executable", info.Mode())
	}
	for _, want := range []string{"downloading dibs v0.9.0 (linux/amd64)", "installed dibs v0.9.0 to " + target} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q does not contain %q", out.String(), want)
		}
	}
	// No temp file may be left behind next to the binary.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "dibs" {
		t.Errorf("directory after install = %v, want only dibs", names(entries))
	}
}

func TestRunCreatesMissingDirectory(t *testing.T) {
	rs := newReleaseServer(t)
	dir := filepath.Join(t.TempDir(), "bin", "nested")
	if _, err := Run(context.Background(), rs.deps(t), Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "dibs")); err != nil {
		t.Fatal(err)
	}
}

func TestRunPinnedVersionWithoutVPrefix(t *testing.T) {
	rs := newReleaseServer(t)
	res, err := Run(context.Background(), rs.deps(t), Options{Dir: t.TempDir(), Version: "0.9.0"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Latest != tag {
		t.Errorf("latest = %q, want %q", res.Latest, tag)
	}
}

func TestRunAlreadyInstalledDoesNotDownload(t *testing.T) {
	rs := newReleaseServer(t)
	d := rs.deps(t)
	d.Current = tag
	target := filepath.Join(t.TempDir(), "dibs")
	if err := os.WriteFile(target, []byte("running binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	d.Executable = func() (string, error) { return target, nil }
	var out bytes.Buffer
	d.Stdout = &out
	res, err := Run(context.Background(), d, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Outdated() {
		t.Error("Outdated() = true for the installed version")
	}
	if n := rs.requests.Load(); n != 1 { // only the latest-release lookup
		t.Errorf("requests = %d, want 1", n)
	}
	if !strings.Contains(out.String(), "already installed") {
		t.Errorf("output = %q", out.String())
	}
	if got, _ := os.ReadFile(target); string(got) != "running binary" {
		t.Errorf("target = %q, want it untouched", got)
	}
}

func TestRunReinstallsWhenDirIsGiven(t *testing.T) {
	rs := newReleaseServer(t)
	d := rs.deps(t)
	d.Current = tag // even the installed version is written again
	dir := t.TempDir()
	if _, err := Run(context.Background(), d, Options{Dir: dir}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "dibs")); string(got) != newBinary {
		t.Errorf("target = %q, want %q", got, newBinary)
	}
}

func TestRunCheckChangesNothing(t *testing.T) {
	rs := newReleaseServer(t)
	dir := t.TempDir()
	res, err := Run(context.Background(), rs.deps(t), Options{Dir: dir, Check: true})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Outdated() || res.Latest != tag {
		t.Errorf("result = %+v", res)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("--check wrote %v", names(entries))
	}
}

func TestRunCheckWorksForHomebrewInstalls(t *testing.T) {
	rs := newReleaseServer(t)
	d := rs.deps(t)
	d.Executable = func() (string, error) { return "/opt/homebrew/Caskroom/dibs/0.5.0/dibs", nil }
	res, err := Run(context.Background(), d, Options{Check: true})
	if err != nil {
		t.Fatal(err)
	}
	if res.Latest != tag || res.Path != "" {
		t.Errorf("result = %+v", res)
	}
}

func TestRunChecksumMismatchLeavesTargetAlone(t *testing.T) {
	rs := newReleaseServer(t)
	rs.sums = fmt.Sprintf("%s  %s\n", strings.Repeat("0", 64), asset)
	dir := t.TempDir()
	target := filepath.Join(dir, "dibs")
	if err := os.WriteFile(target, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := Run(context.Background(), rs.deps(t), Options{Dir: dir})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("err = %v, want a checksum mismatch", err)
	}
	if got, _ := os.ReadFile(target); string(got) != "old binary" {
		t.Errorf("target = %q, want the old binary", got)
	}
}

func TestRunMissingChecksumEntry(t *testing.T) {
	rs := newReleaseServer(t)
	rs.sums = "deadbeef  other_file.tar.gz\n"
	_, err := Run(context.Background(), rs.deps(t), Options{Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "no checksum for") {
		t.Fatalf("err = %v, want a missing checksum", err)
	}
}

func TestRunLatestReleaseErrors(t *testing.T) {
	rs := newReleaseServer(t)
	rs.latestStatus = http.StatusForbidden
	_, err := Run(context.Background(), rs.deps(t), Options{Dir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v, want an HTTP 403", err)
	}
}

// A release published before its binaries finished uploading must say so,
// not just report a 404.
func TestRunMissingAssetSaysTryAgain(t *testing.T) {
	rs := newReleaseServer(t)
	rs.archiveStatus = http.StatusNotFound
	_, err := Run(context.Background(), rs.deps(t), Options{Dir: t.TempDir()})
	if err == nil {
		t.Fatal("err = nil, want a missing download")
	}
	for _, want := range []string{tag + " has no linux/amd64 download yet", "try again in a few minutes"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %q, want it to contain %q", err, want)
		}
	}
}

func TestRunRejectsUnsupportedTargets(t *testing.T) {
	d := Deps{GOOS: "plan9", GOARCH: "amd64"}
	if _, err := Run(context.Background(), d, Options{Dir: t.TempDir()}); err == nil {
		t.Error("unsupported OS: want an error")
	}
	d = Deps{GOOS: "linux", GOARCH: "386"}
	if _, err := Run(context.Background(), d, Options{Dir: t.TempDir()}); err == nil {
		t.Error("unsupported architecture: want an error")
	}
}

func TestTargetUsesRunningBinaryAndRefusesHomebrew(t *testing.T) {
	d := Deps{
		GOOS:       "linux",
		Executable: func() (string, error) { return "/home/me/.local/bin/dibs", nil },
	}
	target, self, err := d.target(Options{})
	if err != nil {
		t.Fatal(err)
	}
	if target != "/home/me/.local/bin/dibs" || !self {
		t.Errorf("target = %q, self = %v", target, self)
	}

	if target, self, err := d.target(Options{Dir: "/tmp/bin"}); err != nil || target != "/tmp/bin/dibs" || self {
		t.Errorf("target with --dir = %q, self = %v, err = %v", target, self, err)
	}

	for _, path := range []string{
		"/opt/homebrew/Caskroom/dibs/0.5.0/dibs",
		"/usr/local/Cellar/dibs/0.5.0/bin/dibs",
	} {
		d.Executable = func() (string, error) { return path, nil }
		if _, _, err := d.target(Options{}); err == nil || !strings.Contains(err.Error(), "brew upgrade") {
			t.Errorf("target(%q) err = %v, want a Homebrew hint", path, err)
		}
	}
}

func TestAssetNameMatchesGoreleaser(t *testing.T) {
	cases := []struct{ goos, goarch, want string }{
		{"linux", "amd64", "dibs_0.5.0_linux_amd64.tar.gz"},
		{"darwin", "arm64", "dibs_0.5.0_darwin_arm64.tar.gz"},
		{"windows", "amd64", "dibs_0.5.0_windows_amd64.zip"},
	}
	for _, c := range cases {
		if got := assetName("0.5.0", c.goos, c.goarch); got != c.want {
			t.Errorf("assetName(%s/%s) = %q, want %q", c.goos, c.goarch, got, c.want)
		}
	}
}

func TestExtractWindowsZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("dibs.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(newBinary)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "dibs_0.9.0_windows_amd64.zip")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := extractBinary(path, filepath.Base(path), "windows")
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != newBinary {
		t.Errorf("extracted %q, want %q", got, newBinary)
	}
}

func TestExtractMissingBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), asset)
	if err := os.WriteFile(path, tarGz(t, map[string]string{"LICENSE": "Apache-2.0"}), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractBinary(path, asset, "linux"); err == nil || !strings.Contains(err.Error(), "does not contain") {
		t.Fatalf("err = %v, want a missing binary error", err)
	}
}

func TestChecksumForAcceptsBinaryModeMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checksums.txt")
	if err := os.WriteFile(path, []byte("abc  other.tar.gz\nDEF *"+asset+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := checksumFor(path, asset)
	if err != nil {
		t.Fatal(err)
	}
	if got != "DEF" {
		t.Errorf("checksum = %q, want DEF", got)
	}
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func names(entries []os.DirEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name()
	}
	return out
}
