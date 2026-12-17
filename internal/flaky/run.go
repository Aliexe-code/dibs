// SPDX-License-Identifier: Apache-2.0

package flaky

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"
)

const (
	// DefaultCount is how many times Run runs each test when Options.Count <= 0.
	DefaultCount = 20
	// DefaultTimeout is the go test timeout when Options.Timeout <= 0.
	DefaultTimeout = 30 * time.Minute
)

// Options controls Run.
type Options struct {
	Packages []string               // required, e.g. ./... or ./internal/freelist
	Count    int                    // <=0 means DefaultCount
	Run      string                 // -run regexp, optional
	Race     bool                   // -race
	Timeout  time.Duration          // <=0 means DefaultTimeout
	Extra    []string               // extra go test flags, appended before the packages
	OnFail   func(pkg, test string) // optional; called as each failing run is seen
}

// Exec runs `go <args...>`, writing stdout to stdout and stderr to stderr.
// The default, ExecGo, uses exec.CommandContext.
type Exec func(ctx context.Context, args []string, stdout, stderr io.Writer) error

// ExecGo runs the go tool in the current directory.
func ExecGo(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// After ctx kills go, test binaries it started can keep the stdout pipe
	// open and block Wait forever; WaitDelay force-closes the pipe.
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

// Args returns the exact arguments Run gives to go.
func Args(opts Options) []string {
	count := opts.Count
	if count <= 0 {
		count = DefaultCount
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	args := []string{"test", "-json", "-shuffle=on", "-count=" + strconv.Itoa(count)}
	if opts.Race {
		args = append(args, "-race")
	}
	if opts.Run != "" {
		args = append(args, "-run", opts.Run)
	}
	args = append(args, "-timeout", timeout.String())
	args = append(args, opts.Extra...)
	return append(args, opts.Packages...)
}

// Run runs the tests with x (ExecGo if nil) and parses its output as it
// streams, so OnFail fires while go is still running.
//
// A failing test run makes go exit non-zero; that is normal and the parsed
// Result is returned. A cancelled ctx returns ctx.Err(). Any other error from
// x is returned, as is a failed run that produced no test2json at all.
func Run(ctx context.Context, opts Options, x Exec) (Result, error) {
	if len(opts.Packages) == 0 {
		return Result{}, errors.New("flaky: at least one package is required")
	}
	if x == nil {
		x = ExecGo
	}
	pr, pw := io.Pipe()
	execErr := make(chan error, 1)
	go func() {
		err := x(ctx, Args(opts), pw, os.Stderr)
		pw.CloseWithError(err) // nil closes normally (EOF)
		execErr <- err
	}()
	res, events, perr := parse(pr, opts.OnFail)
	pr.Close() // unblock exec if parse stopped early
	err := <-execErr
	// perr is exec's own error when the pipe was closed with it; handled below.
	if perr != nil && perr != err {
		return Result{}, perr
	}
	if err == nil {
		return res, nil
	}
	if cerr := ctx.Err(); cerr != nil {
		return Result{}, cerr
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return Result{}, err
	}
	if events == 0 {
		return Result{}, fmt.Errorf("go test produced no test output and exited: %w (see stderr)", err)
	}
	return res, nil
}
