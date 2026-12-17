// SPDX-License-Identifier: Apache-2.0

package flaky

import (
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func parseFixture(t *testing.T, name string) Result {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	res, err := Parse(f)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	return res
}

func findTest(t *testing.T, res Result, pkg, name string) Test {
	t.Helper()
	for _, tc := range res.Tests {
		if tc.Package == pkg && tc.Name == name {
			return tc
		}
	}
	t.Fatalf("test %s %s not in result: %+v", pkg, name, res.Tests)
	return Test{}
}

// ev builds one test2json line.
func ev(action, pkg, test, output string) string {
	s := fmt.Sprintf(`{"Action":%q,"Package":%q`, action, pkg)
	if test != "" {
		s += fmt.Sprintf(`,"Test":%q`, test)
	}
	if action == "output" {
		s += fmt.Sprintf(`,"Output":%q`, output)
	}
	return s + "}\n"
}

func parseString(t *testing.T, s string) Result {
	t.Helper()
	res, err := Parse(strings.NewReader(s))
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestParseClassifiesFlakyBrokenStable(t *testing.T) {
	res := parseFixture(t, "flaky.jsonl")

	watch := findTest(t, res, "ex/a", "TestWatch")
	if watch.Status != Flaky || watch.Runs != 3 || watch.Passes != 1 || watch.Fails != 2 || watch.Races != 1 {
		t.Errorf("TestWatch = %+v, want flaky 1 pass 2 fails 1 race of 3 runs", watch)
	}
	broken := findTest(t, res, "ex/a", "TestBroken")
	if broken.Status != Broken || broken.Runs != 3 || broken.Fails != 3 || broken.Passes != 0 {
		t.Errorf("TestBroken = %+v, want broken 3/3", broken)
	}
	for _, tc := range res.Tests {
		if tc.Status == Stable {
			t.Errorf("stable test %s must not be listed", tc.Name)
		}
		if tc.Name == "TestSteady" || tc.Name == "TestB" || tc.Name == "TestSkip" || tc.Name == "TestSub/ok" {
			t.Errorf("%s listed but never failed", tc.Name)
		}
	}
	if res.Total != 7 {
		t.Errorf("Total = %d, want 7 (skip-only tests are not seen)", res.Total)
	}
	if res.Runs != 21 {
		t.Errorf("Runs = %d, want 21", res.Runs)
	}
}

func TestParseSubtestsAndParent(t *testing.T) {
	res := parseFixture(t, "flaky.jsonl")
	parent := findTest(t, res, "ex/a", "TestSub")
	sub := findTest(t, res, "ex/a", "TestSub/bad")
	for _, tc := range []Test{parent, sub} {
		if tc.Status != Flaky || tc.Runs != 3 || tc.Fails != 1 {
			t.Errorf("%s = %+v, want flaky 1/3", tc.Name, tc)
		}
	}
	if !reflect.DeepEqual(sub.Output, []string{
		"=== RUN   TestSub/bad",
		"    sub_test.go:31: got 3, want 4",
		"--- FAIL: TestSub/bad (0.00s)",
	}) {
		t.Errorf("sub output = %q", sub.Output)
	}
}

func TestParseFirstFailureOutput(t *testing.T) {
	res := parseFixture(t, "flaky.jsonl")
	watch := findTest(t, res, "ex/a", "TestWatch")
	want := []string{
		"=== RUN   TestWatch",
		"    watch_test.go:120: timed out waiting for event",
		"--- FAIL: TestWatch (0.01s)",
	}
	if !reflect.DeepEqual(watch.Output, want) {
		t.Errorf("output = %q, want the first failing run's %q", watch.Output, want)
	}
}

func TestParseSortOrder(t *testing.T) {
	res := parseFixture(t, "flaky.jsonl")
	var got []string
	for _, tc := range res.Tests {
		got = append(got, string(tc.Status)+" "+tc.Name)
	}
	want := []string{"flaky TestWatch", "flaky TestSub", "flaky TestSub/bad", "broken TestBroken"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
}

func TestParseSortByPackageThenFraction(t *testing.T) {
	var b strings.Builder
	// pkg b: X fails 1/2; pkg a: Y fails 1/2; pkg a: Z fails 1/4.
	for _, step := range []struct{ pkg, name, a string }{
		{"b", "TestX", "fail"}, {"b", "TestX", "pass"},
		{"a", "TestY", "fail"}, {"a", "TestY", "pass"},
		{"a", "TestZ", "fail"}, {"a", "TestZ", "pass"}, {"a", "TestZ", "pass"}, {"a", "TestZ", "pass"},
	} {
		b.WriteString(ev("run", step.pkg, step.name, ""))
		b.WriteString(ev(step.a, step.pkg, step.name, ""))
	}
	res := parseString(t, b.String())
	var got []string
	for _, tc := range res.Tests {
		got = append(got, tc.Package+"."+tc.Name)
	}
	want := []string{"a.TestY", "b.TestX", "a.TestZ"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
}

func TestParseSameNameInTwoPackagesIsTwoTests(t *testing.T) {
	s := ev("run", "a", "TestX", "") + ev("fail", "a", "TestX", "") +
		ev("run", "b", "TestX", "") + ev("pass", "b", "TestX", "")
	res := parseString(t, s)
	if res.Total != 2 || len(res.Tests) != 1 || res.Tests[0].Package != "a" || res.Tests[0].Status != Broken {
		t.Errorf("res = %+v", res)
	}
}

func TestParseNonJSONAndEmpty(t *testing.T) {
	res := parseString(t, "ok  \tex/x\t0.1s\n\n{broken\n")
	if res.Tests == nil || res.Packages == nil {
		t.Error("Tests and Packages must be non-nil")
	}
	if res.Total != 0 || res.Runs != 0 || len(res.Tests) != 0 || len(res.Packages) != 0 {
		t.Errorf("res = %+v, want empty", res)
	}
}

func TestParseOutputCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(ev("run", "p", "TestBig", ""))
	for i := 0; i < 100; i++ {
		b.WriteString(ev("output", "p", "TestBig", fmt.Sprintf("line %d\n", i)))
	}
	b.WriteString(ev("fail", "p", "TestBig", ""))
	res := parseString(t, b.String())
	out := res.Tests[0].Output
	if len(out) != 40 || out[0] != "line 0" || out[39] != "line 39" {
		t.Errorf("output len %d first %q last %q, want first 40 lines", len(out), out[0], out[len(out)-1])
	}
}

func TestParseOutputBufferResetsOnRun(t *testing.T) {
	s := ev("run", "p", "TestR", "") + ev("output", "p", "TestR", "old run\n") + ev("pass", "p", "TestR", "") +
		ev("run", "p", "TestR", "") + ev("output", "p", "TestR", "new run\n") + ev("fail", "p", "TestR", "")
	res := parseString(t, s)
	if got := res.Tests[0].Output; !reflect.DeepEqual(got, []string{"new run"}) {
		t.Errorf("output = %q, want only the failing run's", got)
	}
}

func TestParseOutputMultiLineEvent(t *testing.T) {
	s := ev("run", "p", "TestM", "") + ev("output", "p", "TestM", "a\nb\n\n") + ev("fail", "p", "TestM", "")
	res := parseString(t, s)
	if got := res.Tests[0].Output; !reflect.DeepEqual(got, []string{"a", "b", ""}) {
		t.Errorf("output = %q", got)
	}
}

func TestParseRacesCountRunsNotLines(t *testing.T) {
	s := ev("run", "p", "TestRace", "") +
		ev("output", "p", "TestRace", "WARNING: DATA RACE\n") +
		ev("output", "p", "TestRace", "WARNING: DATA RACE\n") +
		ev("fail", "p", "TestRace", "") +
		ev("run", "p", "TestRace", "") + ev("pass", "p", "TestRace", "") +
		ev("run", "p", "TestRace", "") + ev("output", "p", "TestRace", "WARNING: DATA RACE\n") + ev("pass", "p", "TestRace", "")
	res := parseString(t, s)
	tc := res.Tests[0]
	if tc.Races != 2 || tc.Runs != 3 {
		t.Errorf("races = %d runs = %d, want 2 of 3", tc.Races, tc.Runs)
	}
}

func TestParseOutputWithoutRunCreatesBuffer(t *testing.T) {
	s := ev("output", "p", "TestP", "hello\n") + ev("fail", "p", "TestP", "")
	res := parseString(t, s)
	if got := res.Tests[0].Output; !reflect.DeepEqual(got, []string{"hello"}) {
		t.Errorf("output = %q", got)
	}
}

func TestParsePanicPackageFailure(t *testing.T) {
	res := parseFixture(t, "panic.jsonl")
	if len(res.Packages) != 1 {
		t.Fatalf("packages = %+v", res.Packages)
	}
	pf := res.Packages[0]
	if pf.Package != "ex/crash" || pf.Reason != Reason("panic") {
		t.Errorf("pkg failure = %+v, want panic", pf)
	}
	if len(pf.Output) == 0 || !strings.HasPrefix(pf.Output[0], "panic: assignment to entry in nil map") {
		t.Errorf("output = %q, want to start at the panic line", pf.Output)
	}
	if len(pf.Output) > 40 {
		t.Errorf("output has %d lines, cap is 40", len(pf.Output))
	}
	if got := findTest(t, res, "ex/crash", "TestPanic"); got.Status != Broken {
		t.Errorf("TestPanic = %+v, want broken", got)
	}
}

func TestParseTimeoutPackageFailure(t *testing.T) {
	res := parseFixture(t, "timeout.jsonl")
	if len(res.Packages) != 1 {
		t.Fatalf("packages = %+v", res.Packages)
	}
	pf := res.Packages[0]
	if pf.Package != "ex/slow" || pf.Reason != Reason("timeout") {
		t.Errorf("pkg failure = %+v, want timeout", pf)
	}
	if pf.Output[0] != "panic: test timed out after 1s" {
		t.Errorf("output[0] = %q", pf.Output[0])
	}
	if res.Total != 0 || len(res.Tests) != 0 {
		t.Errorf("unfinished test must not count: %+v", res)
	}
}

func TestParsePanicFromPackageLevelOutput(t *testing.T) {
	s := ev("output", "p", "", "panic: boom\n") + ev("output", "p", "", "goroutine 1 [running]:\n") + ev("fail", "p", "", "")
	res := parseString(t, s)
	if len(res.Packages) != 1 || res.Packages[0].Reason != Reason("panic") || len(res.Packages[0].Output) != 2 {
		t.Errorf("packages = %+v", res.Packages)
	}
}

func TestParsePanicOutputCap(t *testing.T) {
	var b strings.Builder
	b.WriteString(ev("output", "p", "", "panic: boom\n"))
	for i := 0; i < 100; i++ {
		b.WriteString(ev("output", "p", "", fmt.Sprintf("frame %d\n", i)))
	}
	b.WriteString(ev("fail", "p", "", ""))
	res := parseString(t, b.String())
	if n := len(res.Packages[0].Output); n != 40 {
		t.Errorf("panic output has %d lines, want 40", n)
	}
}

func TestParseIndentedPanicTextInTestLogIsNotAPanic(t *testing.T) {
	s := ev("run", "p", "TestL", "") + ev("output", "p", "TestL", "    l_test.go:3: handler said panic: ignore\n") +
		ev("fail", "p", "TestL", "") + ev("fail", "p", "", "")
	res := parseString(t, s)
	if len(res.Packages) != 0 {
		t.Errorf("packages = %+v, want none", res.Packages)
	}
}

func TestParseBuildFailure(t *testing.T) {
	res := parseFixture(t, "build.jsonl")
	if len(res.Packages) != 1 {
		t.Fatalf("packages = %+v", res.Packages)
	}
	pf := res.Packages[0]
	if pf.Package != "ex/broken" || pf.Reason != Reason("build failed") {
		t.Errorf("pkg failure = %+v", pf)
	}
	if len(pf.Output) != 2 || !strings.Contains(pf.Output[1], "cannot use") {
		t.Errorf("output = %q, want the compiler output", pf.Output)
	}
}

func TestParseBuildFailureImportPathDiffersFromPackage(t *testing.T) {
	res := parseFixture(t, "buildx.jsonl")
	var names []string
	for _, pf := range res.Packages {
		if pf.Reason != Reason("build failed") {
			t.Errorf("%+v: want build failed", pf)
		}
		names = append(names, pf.Package)
	}
	if !reflect.DeepEqual(names, []string{"ex/vet", "ex/xt"}) {
		t.Errorf("packages = %q, want ex/vet and ex/xt (keyed by the package, not the import path)", names)
	}
	if !strings.Contains(strings.Join(res.Packages[1].Output, "\n"), "cannot use") {
		t.Errorf("xt output = %q", res.Packages[0].Output)
	}
}

func TestParseBuildFailWithoutPackageEvent(t *testing.T) {
	s := `{"ImportPath":"ex/q [ex/q.test]","Action":"build-output","Output":"oops\n"}` + "\n" +
		`{"ImportPath":"ex/q [ex/q.test]","Action":"build-fail"}` + "\n"
	res := parseString(t, s)
	if len(res.Packages) != 1 || res.Packages[0].Package != "ex/q" || res.Packages[0].Reason != Reason("build failed") ||
		!reflect.DeepEqual(res.Packages[0].Output, []string{"oops"}) {
		t.Errorf("packages = %+v", res.Packages)
	}
}

func TestParsePackageFailedOnlyBecauseOfTests(t *testing.T) {
	res := parseFixture(t, "flaky.jsonl")
	if len(res.Packages) != 0 {
		t.Errorf("packages = %+v, want none: ex/a only failed through its tests", res.Packages)
	}
}

func TestParsePlainPackageFailure(t *testing.T) {
	s := ev("output", "p", "", "exit status 1\n") + ev("output", "p", "", "FAIL\tp\t0.1s\n") + ev("fail", "p", "", "")
	res := parseString(t, s)
	if len(res.Packages) != 1 || res.Packages[0].Reason != Reason("failed") ||
		!reflect.DeepEqual(res.Packages[0].Output, []string{"exit status 1", "FAIL\tp\t0.1s"}) {
		t.Errorf("packages = %+v", res.Packages)
	}
}

func TestParsePackageOutputKeepsLast40Lines(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 100; i++ {
		b.WriteString(ev("output", "p", "", fmt.Sprintf("l%d\n", i)))
	}
	b.WriteString(ev("fail", "p", "", ""))
	out := parseString(t, b.String()).Packages[0].Output
	if len(out) != 40 || out[0] != "l60" || out[39] != "l99" {
		t.Errorf("output = %q ... %q (len %d)", out[0], out[len(out)-1], len(out))
	}
}

func TestParsePackageFailureKeyedOncePerPackage(t *testing.T) {
	s := ev("fail", "p", "", "") + ev("fail", "p", "", "") + ev("fail", "q", "", "")
	res := parseString(t, s)
	if len(res.Packages) != 2 {
		t.Errorf("packages = %+v, want one per package", res.Packages)
	}
}

func TestParsePassingPackageAndSkippedTests(t *testing.T) {
	s := ev("run", "p", "TestS", "") + ev("skip", "p", "TestS", "") + ev("pass", "p", "", "")
	res := parseString(t, s)
	if res.Total != 0 || res.Runs != 0 || len(res.Packages) != 0 {
		t.Errorf("res = %+v", res)
	}
}

func TestParsePackagesSortedByName(t *testing.T) {
	s := ev("fail", "z/pkg", "", "") + ev("fail", "a/pkg", "", "") + ev("fail", "m/pkg", "", "")
	var got []string
	for _, pf := range parseString(t, s).Packages {
		got = append(got, pf.Package)
	}
	if !reflect.DeepEqual(got, []string{"a/pkg", "m/pkg", "z/pkg"}) {
		t.Errorf("packages = %q, want sorted by name", got)
	}
}
