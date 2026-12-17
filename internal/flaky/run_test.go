// SPDX-License-Identifier: Apache-2.0

package flaky

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestArgsDefaults(t *testing.T) {
	got := Args(Options{Packages: []string{"./..."}})
	want := []string{"test", "-json", "-shuffle=on", "-count=20", "-timeout", "30m0s", "./..."}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Args = %q, want %q", got, want)
	}
}

func TestArgsFullOrder(t *testing.T) {
	got := Args(Options{
		Packages: []string{"./a", "./b"},
		Count:    5,
		Run:      "TestX|TestY",
		Race:     true,
		Timeout:  90 * time.Second,
		Extra:    []string{"-v", "-cpu=1,2"},
	})
	want := []string{"test", "-json", "-shuffle=on", "-count=5", "-race", "-run", "TestX|TestY",
		"-timeout", "1m30s", "-v", "-cpu=1,2", "./a", "./b"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Args = %q, want %q", got, want)
	}
}

func TestArgsNonPositiveCountAndTimeout(t *testing.T) {
	got := Args(Options{Packages: []string{"p"}, Count: -3, Timeout: -time.Second})
	if got[3] != "-count=20" || got[5] != "30m0s" {
		t.Errorf("Args = %q, want defaults", got)
	}
}

// fixtureExec returns an Exec that writes the named testdata file and then err.
func fixtureExec(t *testing.T, name string, err error) Exec {
	t.Helper()
	data, rerr := os.ReadFile(filepath.Join("testdata", name))
	if rerr != nil {
		t.Fatal(rerr)
	}
	return func(ctx context.Context, args []string, w, _ io.Writer) error {
		_, _ = w.Write(data)
		return err
	}
}

// exitError returns a real *exec.ExitError by running a failing helper process.
func exitError(t *testing.T) error {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcessExit$")
	cmd.Env = append(os.Environ(), "FLAKY_HELPER_EXIT=1")
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		t.Fatalf("helper process error = %v, want *exec.ExitError", err)
	}
	return err
}

func TestHelperProcessExit(t *testing.T) {
	if os.Getenv("FLAKY_HELPER_EXIT") == "1" {
		os.Exit(1)
	}
}

func TestRunNoPackages(t *testing.T) {
	called := false
	_, err := Run(context.Background(), Options{}, func(context.Context, []string, io.Writer, io.Writer) error {
		called = true
		return nil
	})
	if err == nil || called {
		t.Errorf("err = %v, exec called = %v; want an error before exec", err, called)
	}
}

func TestRunPassesArgsToExec(t *testing.T) {
	var got []string
	opts := Options{Packages: []string{"./x"}, Count: 2}
	_, err := Run(context.Background(), opts, func(_ context.Context, args []string, w, _ io.Writer) error {
		got = args
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, Args(opts)) {
		t.Errorf("exec args = %q, want %q", got, Args(opts))
	}
}

func TestRunExitErrorStillReturnsResult(t *testing.T) {
	res, err := Run(context.Background(), Options{Packages: []string{"./..."}},
		fixtureExec(t, "flaky.jsonl", exitError(t)))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Total != 7 || len(res.Tests) != 4 {
		t.Errorf("res = %+v", res)
	}
}

func TestRunNilErrorReturnsResult(t *testing.T) {
	res, err := Run(context.Background(), Options{Packages: []string{"./..."}}, fixtureExec(t, "flaky.jsonl", nil))
	if err != nil || len(res.Tests) != 4 {
		t.Errorf("res = %+v err = %v", res, err)
	}
}

func TestRunOtherErrorIsReturned(t *testing.T) {
	boom := errors.New("exec: \"go\": executable file not found in $PATH")
	_, err := Run(context.Background(), Options{Packages: []string{"./..."}}, fixtureExec(t, "flaky.jsonl", boom))
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want %v", err, boom)
	}
}

func TestRunCancelledReturnsCtxErr(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, Options{Packages: []string{"./..."}}, fixtureExec(t, "flaky.jsonl", exitError(t)))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestRunExitWithNoEventsIsAnError(t *testing.T) {
	x := func(_ context.Context, _ []string, w, _ io.Writer) error {
		_, _ = io.WriteString(w, "go: unknown flag\n")
		return exitError(t)
	}
	_, err := Run(context.Background(), Options{Packages: []string{"./..."}}, x)
	if err == nil || !strings.Contains(err.Error(), "exit") {
		t.Errorf("err = %v, want an error mentioning the exit", err)
	}
}

func TestRunBuildFailureEventsCountAsEvents(t *testing.T) {
	res, err := Run(context.Background(), Options{Packages: []string{"./..."}},
		fixtureExec(t, "build.jsonl", exitError(t)))
	if err != nil || len(res.Packages) != 1 {
		t.Errorf("res = %+v err = %v", res, err)
	}
}

func TestRunOnFailIsLive(t *testing.T) {
	first := make(chan struct{}, 1)
	var mu sync.Mutex
	var seen []string
	opts := Options{
		Packages: []string{"./..."},
		OnFail: func(pkg, test string) {
			mu.Lock()
			seen = append(seen, pkg+" "+test)
			mu.Unlock()
			select {
			case first <- struct{}{}:
			default:
			}
		},
	}
	x := func(ctx context.Context, _ []string, w, _ io.Writer) error {
		_, _ = io.WriteString(w, ev("run", "p", "TestA", "")+ev("fail", "p", "TestA", ""))
		select {
		case <-first: // only reachable if OnFail ran before exec returned
		case <-time.After(5 * time.Second):
			t.Error("OnFail was not called while exec was still running")
		}
		_, _ = io.WriteString(w, ev("run", "p", "TestB", "")+ev("pass", "p", "TestB", ""))
		return nil
	}
	if _, err := Run(context.Background(), opts, x); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []string{"p TestA"}) {
		t.Errorf("OnFail calls = %q", seen)
	}
}

func TestExecGoMissingBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	err := ExecGo(context.Background(), []string{"version"}, io.Discard, io.Discard)
	if err == nil {
		t.Fatal("want an error when go is not on PATH")
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		t.Errorf("err = %v, must not be an ExitError", err)
	}
}

func TestRunNilExecUsesGo(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := Run(context.Background(), Options{Packages: []string{"./..."}}, nil)
	if err == nil {
		t.Error("want an error when go is not on PATH")
	}
}

// TestRunRealGoTest runs the real go tool on a tiny module whose test fails
// on every odd run, counted through a file.
func TestRunRealGoTest(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go tool")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	dir := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/flakyfix\n\ngo 1.25\n",
		"f_test.go": `package flakyfix

import (
	"os"
	"strconv"
	"testing"
)

func TestOddFails(t *testing.T) {
	path := os.Getenv("FLAKY_COUNTER")
	b, _ := os.ReadFile(path)
	n, _ := strconv.Atoi(string(b))
	n++
	if err := os.WriteFile(path, []byte(strconv.Itoa(n)), 0o644); err != nil {
		t.Fatal(err)
	}
	if n%2 == 1 {
		t.Fatalf("run %d fails", n)
	}
}

func TestAlwaysPasses(t *testing.T) {}
`,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Hermetic: ignore the developer's go environment and never use the network.
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOTOOLCHAIN", "local")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	// The counter file is shared by every run, which is only safe because
	// runs are sequential within one test binary (no t.Parallel, no -parallel).
	t.Setenv("FLAKY_COUNTER", filepath.Join(t.TempDir(), "counter"))
	t.Chdir(dir)

	var failed []string
	res, err := Run(context.Background(), Options{
		Packages: []string{"./..."},
		Count:    4,
		Timeout:  2 * time.Minute,
		OnFail:   func(pkg, test string) { failed = append(failed, pkg+" "+test) },
	}, ExecGo)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Tests) != 1 {
		t.Fatalf("tests = %+v", res.Tests)
	}
	tc := res.Tests[0]
	if tc.Name != "TestOddFails" || tc.Status != Flaky || tc.Runs != 4 || tc.Fails != 2 || tc.Passes != 2 {
		t.Errorf("test = %+v, want flaky 2/4", tc)
	}
	if len(failed) != 2 || res.Total != 2 || res.Runs != 8 {
		t.Errorf("failed = %q total = %d runs = %d", failed, res.Total, res.Runs)
	}
}

func TestRunExecErrorReachesParserAndStillReturnsResult(t *testing.T) {
	boom := errors.New("pipe broke")
	_, err := Run(context.Background(), Options{Packages: []string{"p"}},
		func(_ context.Context, _ []string, w, _ io.Writer) error {
			_, _ = io.WriteString(w, ev("run", "p", "TestA", "")+ev("fail", "p", "TestA", ""))
			return boom
		})
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want %v", err, boom)
	}
}
