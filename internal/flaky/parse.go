// SPDX-License-Identifier: Apache-2.0

// Package flaky finds flaky-test issues that are free to take, and
// reproduces flaky Go tests locally by running them many times.
//
// Parse is a pure function over a `go test -json` stream, Run gathers that
// stream by running go, and Issues searches GitHub for flaky-test issues.
package flaky

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sort"
	"strings"
)

// Status says how a test behaved across all of its runs.
type Status string

const (
	Flaky  Status = "flaky"  // passed and failed
	Broken Status = "broken" // failed every run
	Stable Status = "stable" // never failed
)

// MaxOutput is the most output lines kept per failing run or package.
const MaxOutput = 40

const raceMarker = "WARNING: DATA RACE"

// Test is the outcome of one test, across every run in the stream.
type Test struct {
	Package string   `json:"package"`
	Name    string   `json:"name"` // includes subtests: "TestA/sub"
	Runs    int      `json:"runs"` // pass + fail (skips excluded)
	Passes  int      `json:"passes"`
	Fails   int      `json:"fails"`
	Races   int      `json:"races"` // runs whose output contained "WARNING: DATA RACE"
	Status  Status   `json:"status"`
	Output  []string `json:"output,omitempty"` // first MaxOutput lines of the FIRST failing run
}

// PackageFailure is a package that failed for a reason other than its tests.
type PackageFailure struct {
	Package string   `json:"package"`
	Reason  Reason   `json:"reason"` // "build failed" | "panic" | "timeout" | "failed"
	Output  []string `json:"output"` // see Parse for which lines
}

// Result is what Parse and Run report.
type Result struct {
	Tests    []Test           `json:"tests"`    // only flaky and broken
	Packages []PackageFailure `json:"packages"` // never null
	Total    int              `json:"total"`    // distinct tests seen
	Runs     int              `json:"runs"`     // total pass+fail test runs seen
}

// Reason says why a package failed.
type Reason string

// Package failure reasons.
const (
	reasonBuild   Reason = "build failed"
	reasonPanic   Reason = "panic"
	reasonTimeout Reason = "timeout"
	reasonFailed  Reason = "failed"
)

// event is the subset of a test2json event that Parse reads.
type event struct {
	Action      string
	Package     string
	Test        string
	Output      string
	ImportPath  string // build-output, build-fail
	FailedBuild string // package fail caused by a build failure
}

type testKey struct{ pkg, name string }

type testState struct {
	Test
	cur       []string // output of the current run, first MaxOutput lines
	curRace   bool
	hasFailed bool
}

type pkgState struct {
	name        string
	out         []string // last MaxOutput lines of package-level output
	testFails   int
	failed      bool
	failedBuild string
	panicSeen   bool
	timeout     bool
	panicTest   string   // the test whose output carries the panic, "" for package level
	panicOut    []string // MaxOutput lines starting at the panic line
}

type parser struct {
	onFail   func(pkg, test string)
	tests    map[testKey]*testState
	order    []*testState
	pkgs     map[string]*pkgState
	pkgOrder []*pkgState
	buildOut map[string][]string // by ImportPath
	buildBad []string            // ImportPaths that failed, in order
	events   int                 // test2json events read
}

// Parse reads a `go test -json` (test2json) stream and reports the tests that
// failed at least once. Lines that are not JSON are ignored.
//
// A package failure's Output is the last 40 lines of package-level output,
// except for a panic or timeout, where go reports the panic under the
// running test rather than the package: then Output is up to 40 lines
// starting at the line that begins with "panic:". A build failure's Output
// is the compiler output. Only a line that starts with "panic:" counts, so a
// test log that merely mentions the word does not.
func Parse(r io.Reader) (Result, error) {
	res, _, err := parse(r, nil)
	return res, err
}

// parse is Parse plus a callback for each failing run, and the number of
// test2json events read.
func parse(r io.Reader, onFail func(pkg, test string)) (Result, int, error) {
	p := &parser{
		onFail:   onFail,
		tests:    map[testKey]*testState{},
		pkgs:     map[string]*pkgState{},
		buildOut: map[string][]string{},
	}
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			p.line(line)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return p.result(), p.events, err
		}
	}
	return p.result(), p.events, nil
}

func (p *parser) line(b []byte) {
	if len(b) == 0 || b[0] != '{' {
		return
	}
	var e event
	if json.Unmarshal(b, &e) != nil || e.Action == "" {
		return
	}
	p.events++
	switch e.Action {
	case "build-output":
		p.buildOut[e.ImportPath] = appendLast(p.buildOut[e.ImportPath], splitOutput(e.Output)...)
	case "build-fail":
		if !slices.Contains(p.buildBad, e.ImportPath) {
			p.buildBad = append(p.buildBad, e.ImportPath)
		}
	case "output":
		p.output(e)
	case "run":
		if e.Test != "" {
			ts := p.test(e.Package, e.Test)
			ts.cur, ts.curRace = nil, false
		}
	case "pass", "fail":
		if e.Test != "" {
			p.finish(e)
		} else if e.Package != "" && e.Action == "fail" {
			ps := p.pkg(e.Package)
			ps.failed = true
			if ps.failedBuild == "" {
				ps.failedBuild = e.FailedBuild
			}
		}
	}
}

func (p *parser) test(pkg, name string) *testState {
	k := testKey{pkg, name}
	ts := p.tests[k]
	if ts == nil {
		ts = &testState{Test: Test{Package: pkg, Name: name}}
		p.tests[k] = ts
		p.order = append(p.order, ts)
	}
	return ts
}

func (p *parser) pkg(name string) *pkgState {
	ps := p.pkgs[name]
	if ps == nil {
		ps = &pkgState{name: name}
		p.pkgs[name] = ps
		p.pkgOrder = append(p.pkgOrder, ps)
	}
	return ps
}

func (p *parser) output(e event) {
	if e.Package == "" {
		return
	}
	ps := p.pkg(e.Package)
	lines := splitOutput(e.Output)
	if e.Test == "" {
		ps.out = appendLast(ps.out, lines...)
	} else {
		ts := p.test(e.Package, e.Test)
		for _, l := range lines {
			if len(ts.cur) < MaxOutput {
				ts.cur = append(ts.cur, l)
			}
			if strings.Contains(l, raceMarker) {
				ts.curRace = true
			}
		}
	}
	for _, l := range lines {
		if !ps.panicSeen && strings.HasPrefix(l, "panic:") {
			ps.panicSeen = true
			ps.timeout = strings.HasPrefix(l, "panic: test timed out")
			ps.panicTest = e.Test
		}
		if ps.panicSeen && ps.panicTest == e.Test && len(ps.panicOut) < MaxOutput {
			ps.panicOut = append(ps.panicOut, l)
		}
	}
}

func (p *parser) finish(e event) {
	ts := p.test(e.Package, e.Test)
	ts.Runs++
	if ts.curRace {
		ts.Races++
	}
	if e.Action == "pass" {
		ts.Passes++
		return
	}
	ts.Fails++
	p.pkg(e.Package).testFails++
	if !ts.hasFailed {
		ts.hasFailed = true
		ts.Output = append([]string(nil), ts.cur...)
	}
	if p.onFail != nil {
		p.onFail(e.Package, e.Test)
	}
}

func (p *parser) result() Result {
	res := Result{Tests: []Test{}, Packages: []PackageFailure{}}
	for _, ts := range p.order {
		if ts.Runs == 0 {
			continue // seen only as output or skips
		}
		res.Total++
		res.Runs += ts.Runs
		switch {
		case ts.Fails == 0:
			ts.Status = Stable
		case ts.Passes == 0:
			ts.Status = Broken
		default:
			ts.Status = Flaky
		}
		if ts.Status != Stable {
			res.Tests = append(res.Tests, ts.Test)
		}
	}
	sort.SliceStable(res.Tests, func(i, j int) bool {
		a, b := res.Tests[i], res.Tests[j]
		if a.Status != b.Status {
			return a.Status == Flaky
		}
		if l, r := a.Fails*b.Runs, b.Fails*a.Runs; l != r {
			return l > r
		}
		if a.Package != b.Package {
			return a.Package < b.Package
		}
		return a.Name < b.Name
	})

	claimed := map[string]bool{}
	for _, ps := range p.pkgOrder {
		if !ps.failed {
			continue
		}
		pf := PackageFailure{Package: ps.name, Output: []string{}}
		switch {
		case ps.failedBuild != "":
			claimed[ps.failedBuild] = true
			pf.Reason = reasonBuild
			pf.Output = orElse(p.buildOut[ps.failedBuild], ps.out)
		case ps.panicSeen && ps.timeout:
			pf.Reason, pf.Output = reasonTimeout, ps.panicOut
		case ps.panicSeen:
			pf.Reason, pf.Output = reasonPanic, ps.panicOut
		case ps.testFails > 0:
			continue // failed only because its tests failed
		default:
			pf.Reason, pf.Output = reasonFailed, orElse(ps.out, nil)
		}
		res.Packages = append(res.Packages, pf)
	}
	for _, ip := range p.buildBad {
		if claimed[ip] {
			continue
		}
		pkg, _, _ := strings.Cut(ip, " [")
		res.Packages = append(res.Packages, PackageFailure{
			Package: pkg, Reason: reasonBuild, Output: orElse(p.buildOut[ip], nil),
		})
	}
	sort.SliceStable(res.Packages, func(i, j int) bool { return res.Packages[i].Package < res.Packages[j].Package })
	return res
}

// splitOutput splits an output event into lines, dropping one trailing newline.
func splitOutput(s string) []string {
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// appendLast appends lines and keeps only the last MaxOutput.
func appendLast(dst []string, lines ...string) []string {
	dst = append(dst, lines...)
	if len(dst) > MaxOutput {
		dst = append(dst[:0], dst[len(dst)-MaxOutput:]...)
	}
	return dst
}

// orElse returns primary, or fallback if primary is empty; never nil.
func orElse(primary, fallback []string) []string {
	if len(primary) > 0 {
		return append([]string{}, primary...)
	}
	return append([]string{}, fallback...)
}
