// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/github"
	"github.com/Aliexe-code/dibs/internal/mine"
)

func TestInitialLoadCallsMineOnce(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	if got := f.calls(); got != 1 {
		t.Fatalf("Mine called %d times, want 1", got)
	}
	h.contains("dibs · alice", "1 My PRs", "2 Find", "3 Review requests")
}

func TestMyPRsRowsAreGroupedAndFormatted(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	v := h.view()
	order := []string{"etcd-io/bbolt#1366", "prometheus/prometheus#15001", "grpc/grpc-go#8123", "kubernetes/kubernetes#99"}
	last := -1
	for _, want := range order {
		i := strings.Index(v, want)
		if i < 0 {
			t.Fatalf("view lacks %q:\n%s", want, v)
		}
		if i < last {
			t.Errorf("%q is out of mine order:\n%s", want, v)
		}
		last = i
	}
	h.contains("ON YOU", "WAITING", "UNKNOWN", "CI failing: DCO", "2d", "9d", "ping?", "…")
	// Only the stale waiting PR is nudged.
	if n := strings.Count(v, "ping?"); n != 1 {
		t.Errorf("ping? appears %d times, want 1:\n%s", n, v)
	}
}

func TestTabSwitching(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("2")
	h.contains(`dibs tui org:etcd-io --label "good first issue"`)
	h.press("3")
	h.contains("AUTHOR", "server: fix lease renewal race", "@carol")
	h.lacks("org:etcd-io")
	h.press("1")
	h.contains("etcd-io/bbolt#1366")
	h.press("tab")
	h.contains("Nothing to search yet")
	h.press("tab", "tab")
	h.contains("The Watch tab is not available.")
	h.press("tab")
	h.contains("etcd-io/bbolt#1366") // wrapped around to 1
	h.press("shift+tab", "shift+tab")
	h.contains("server: fix lease renewal race") // wrapped back to 3
}

func TestEnterOpensDetailAndEscGoesBack(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("enter") // first row: bbolt, on you
	h.contains(
		"db: reject a file truncated below the meta high-water mark",
		"https://github.com/etcd-io/bbolt/pull/1366",
		"on you", "CI failing: DCO", "2d",
	)
	h.lacks("polite ping")
	h.press("esc")
	h.lacks("https://github.com/etcd-io/bbolt/pull/1366")
	h.contains("etcd-io/bbolt#1366", "prometheus/prometheus#15001")
	if h.quit {
		t.Error("esc in a detail view quit the program")
	}
}

func TestDetailShowsNudgeHintAndQGoesBack(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("down", "enter") // second row: prometheus, nudge due
	h.contains("prometheus/prometheus#15001", "waiting on maintainers", "9d", "polite ping")
	h.press("q")
	if h.quit {
		t.Fatal("q in a detail view quit the program")
	}
	h.contains("etcd-io/bbolt#1366")
	h.press("q")
	if !h.quit {
		t.Error("q on a list did not quit")
	}
}

func TestEnterOnReviewRequestOpensURL(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	h.press("3", "enter")
	if got := f.openedURLs(); len(got) != 1 || got[0] != "https://github.com/etcd-io/etcd/pull/19001" {
		t.Errorf("opened = %v", got)
	}
	h.contains("opened https://github.com/etcd-io/etcd/pull/19001")
}

func TestOpenKeyOpensSelectedURL(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	h.press("o")
	h.press("down", "o")
	want := []string{"https://github.com/etcd-io/bbolt/pull/1366", "https://github.com/prometheus/prometheus/pull/15001"}
	got := f.openedURLs()
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("opened = %v, want %v", got, want)
	}
	h.press("enter", "o") // from the detail view too
	if got := f.openedURLs(); len(got) != 3 || got[2] != want[1] {
		t.Errorf("opened from detail = %v", got)
	}
}

func TestOpenErrorAndMissingOpener(t *testing.T) {
	f := &fakes{openErr: errors.New("no browser")}
	h := newTestModel(t, f.sources())
	h.press("o")
	h.contains("could not open", "no browser")

	src := (&fakes{}).sources()
	src.OpenURL = nil
	h = newTestModel(t, src)
	h.press("o")
	h.contains("opening links is not available")
	h.press("2", "o")
	h.contains("nothing selected")
}

func TestCopyKeySetsClipboard(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("y")
	if !h.saw(tea.SetClipboard("https://github.com/etcd-io/bbolt/pull/1366")()) {
		t.Errorf("no clipboard write for the PR URL; commands produced %v", h.emitted)
	}
	h.contains("copied https://github.com/etcd-io/bbolt/pull/1366")
	h.emitted = nil
	h.press("2", "y")
	if len(h.emitted) != 0 {
		t.Errorf("y with nothing selected produced %v", h.emitted)
	}
}

func TestRefreshReloads(t *testing.T) {
	f := &fakes{mineFn: resultN}
	h := newTestModel(t, f.sources())
	h.contains("result-1")
	h.press("R")
	if f.calls() != 2 {
		t.Fatalf("Mine called %d times, want 2", f.calls())
	}
	h.contains("result-2")
	h.lacks("result-1")
	// R also refreshes from the Review requests tab.
	h.press("3", "R")
	if f.calls() != 3 {
		t.Errorf("Mine called %d times after R on tab 3, want 3", f.calls())
	}
	// There is nothing to refresh on the Find placeholder.
	h.press("2", "R")
	if f.calls() != 3 {
		t.Errorf("R on the Find tab reloaded Mine")
	}
}

func TestStaleResultIsDropped(t *testing.T) {
	f := &fakes{mineFn: resultN}
	h := newTestModel(t, f.sources())

	// Press R twice, holding back both results.
	var held [][]tea.Msg
	for range 2 {
		var cmd tea.Cmd
		h.m, cmd = h.m.Update(keyMsg("R"))
		held = append(held, h.collect(cmd))
	}
	if f.calls() != 3 {
		t.Fatalf("Mine called %d times, want 3", f.calls())
	}
	// Deliver the newest result first, then the older one.
	for _, msg := range held[1] {
		h.send(msg)
	}
	for _, msg := range held[0] {
		h.send(msg)
	}
	h.contains("result-3")
	h.lacks("result-2")
}

func TestErrorThenRetry(t *testing.T) {
	f := &fakes{mineFn: func(call int) (mine.Report, error) {
		if call == 1 {
			return mine.Report{}, errBoom
		}
		return sampleReport(), nil
	}}
	h := newTestModel(t, f.sources())
	h.contains("boom: GitHub returned 500", "press R to retry")
	h.press("3")
	h.contains("press R to retry")
	h.press("R")
	h.contains("server: fix lease renewal race")
	h.lacks("press R to retry")
}

func TestLoadingState(t *testing.T) {
	// The load never returns, so Init's commands are deliberately not run.
	m := newModel(context.Background(), (&fakes{}).sources(), Options{User: "alice"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Init()
	h := &harness{t: t, m: m}
	h.contains("Loading your pull requests")
	h.press("3")
	h.contains("Loading review requests")
}

func TestEmptyStates(t *testing.T) {
	f := &fakes{mineFn: func(int) (mine.Report, error) {
		return mine.Report{User: "alice", Mine: []mine.PR{}, ReviewRequested: []mine.ReviewRequest{}}, nil
	}}
	h := newTestModel(t, f.sources())
	h.contains("You have no open pull requests.")
	h.press("3")
	h.contains("Nobody has asked for your review.")
}

func TestMineUnavailable(t *testing.T) {
	h := newTestModel(t, Sources{})
	h.contains("not available")
	h.press("R")
	h.press("3")
	h.contains("not available")
}

func TestNotesShownInStatusLine(t *testing.T) {
	f := &fakes{mineFn: func(int) (mine.Report, error) {
		r := sampleReport()
		r.Notes = []string{"2 PRs could not be inspected", "rate limit is low"}
		return r, nil
	}}
	h := newTestModel(t, f.sources())
	h.contains("2 PRs could not be inspected", "rate limit is low")
	h.press("o")
	h.lacks("rate limit is low") // a transient status replaces the notes
	h.contains("opened")
}

func TestTooSmallWindow(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	for _, size := range [][2]int{{59, 30}, {100, 14}, {10, 3}} {
		h.resize(size[0], size[1])
		h.contains("Terminal too small (need at least 60×15)")
		h.lacks("etcd-io/bbolt")
	}
	h.press("q")
	if !h.quit {
		t.Error("q did not quit from the too-small screen")
	}

	h = newTestModel(t, (&fakes{}).sources())
	h.resize(60, 15)
	h.lacks("Terminal too small")
	h.contains("etcd-io/bbolt#1366")
}

func TestLayoutFitsWindow(t *testing.T) {
	for _, size := range [][2]int{{60, 15}, {80, 24}, {100, 30}, {200, 50}} {
		h := newTestModel(t, (&fakes{}).sources())
		h.resize(size[0], size[1])
		for _, keys := range [][]string{{}, {"?"}, {"?", "enter"}, {"3"}, {"2"}} {
			h.press(keys...)
			lines := strings.Split(h.view(), "\n")
			if len(lines) > size[1] {
				t.Errorf("%dx%d after %v: %d lines", size[0], size[1], keys, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > size[0] {
					t.Errorf("%dx%d after %v: line is %d wide: %q", size[0], size[1], keys, w, l)
				}
			}
		}
	}
}

func TestQuitCancelsLoadContext(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	if err := f.mineCtxs[0].Err(); err != nil {
		t.Fatalf("ctx cancelled before quit: %v", err)
	}
	_, cmd := h.m.Update(keyMsg("q"))
	if cmd == nil {
		t.Fatal("q returned no command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Errorf("q did not produce tea.Quit")
	}
	if f.mineCtxs[0].Err() == nil {
		t.Error("the load ctx was not cancelled on quit")
	}
}

func TestCtrlCQuitsEverywhere(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("/") // while typing a filter, q is text but ctrl+c still quits
	h.press("q")
	if h.quit {
		t.Fatal("q quit while typing a filter")
	}
	h.press("ctrl+c")
	if !h.quit {
		t.Error("ctrl+c did not quit")
	}
}

func TestParentContextCancelStopsLoads(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakes{}
	newTestModelCtx(t, ctx, f.sources())
	cancel()
	if f.mineCtxs[0].Err() == nil {
		t.Error("cancelling the parent ctx did not cancel the load ctx")
	}
}

func TestFilterNarrowsList(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("/")
	h.typeText("prometh")
	h.contains("prometheus/prometheus#15001")
	h.lacks("etcd-io/bbolt#1366", "kubernetes/kubernetes#99")
	h.press("enter") // accept the filter
	h.contains("prometheus/prometheus#15001")
	h.lacks("etcd-io/bbolt#1366")
	h.press("enter") // detail of the filtered row
	h.contains("waiting on maintainers")
	h.press("esc")
	h.contains("prometheus/prometheus#15001")
	h.lacks("etcd-io/bbolt#1366")
	h.press("esc") // clears the filter before anything else
	if h.quit {
		t.Fatal("esc quit")
	}
	h.contains("etcd-io/bbolt#1366", "prometheus/prometheus#15001")
}

func TestQClearsAppliedFilterBeforeQuitting(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("/")
	h.typeText("grpc")
	h.press("enter")
	h.lacks("etcd-io/bbolt#1366")
	h.press("q")
	if h.quit {
		t.Fatal("q quit instead of clearing the filter")
	}
	h.contains("etcd-io/bbolt#1366")
}

func TestFilterWithNoMatchEmptiesList(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("/")
	h.typeText("zzzzz")
	h.lacks("etcd-io/bbolt#1366")
	h.press("esc")
	h.contains("etcd-io/bbolt#1366")
}

func TestHelpToggles(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.contains("enter details", "o open", "y copy", "? help", "q quit")
	h.lacks("next tab")
	h.press("?")
	h.contains("next tab", "previous tab", "refresh")
	h.press("?")
	h.lacks("next tab")
	h.press("enter")
	h.contains("esc/q back")
	h.lacks("enter details")
}

func TestNavigationKeysMoveSelection(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	h.press("j", "j")
	h.press("o")
	if got := f.openedURLs(); got[0] != "https://github.com/grpc/grpc-go/pull/8123" {
		t.Errorf("third row = %v", got)
	}
	h.press("k", "o")
	if got := f.openedURLs(); got[1] != "https://github.com/prometheus/prometheus/pull/15001" {
		t.Errorf("after k = %v", got)
	}
}

func TestBackgroundColorMessageRetheme(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	before := h.view()
	h.send(tea.BackgroundColorMsg{Color: lightColor{}})
	if h.view() != before {
		t.Error("changing the theme changed the text")
	}
	h.send(tea.BackgroundColorMsg{Color: darkColor{}})
	if h.view() != before {
		t.Error("changing the theme changed the text")
	}
}

type lightColor struct{}

func (lightColor) RGBA() (r, g, b, a uint32) { return 0xffff, 0xffff, 0xffff, 0xffff }

type darkColor struct{}

func (darkColor) RGBA() (r, g, b, a uint32) { return 0, 0, 0, 0xffff }

func TestViewRequestsAltScreen(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	if !h.m.View().AltScreen {
		t.Error("view does not request the alternate screen")
	}
}

func TestInitRequestsBackgroundColor(t *testing.T) {
	m := New(context.Background(), (&fakes{}).sources(), Options{})
	var kinds []string
	for _, msg := range (&harness{t: t}).collect(m.Init()) {
		kinds = append(kinds, fmt.Sprintf("%T", msg))
	}
	if !slices.Contains(kinds, "tea.backgroundColorMsg") {
		t.Errorf("Init did not request the background colour; it produced %v", kinds)
	}
}

func TestNoColorAndDumbTerminalsFallBackToPlain(t *testing.T) {
	render := func(env ...string) string {
		var sb strings.Builder
		w := &colorprofile.Writer{Forward: &sb, Profile: colorprofile.Env(env)}
		th := newTheme(true)
		_, _ = w.WriteString(th.onYou.Render("ON YOU") + " " + th.title.Render("dibs"))
		return sb.String()
	}
	if got := render("TERM=xterm-256color", "COLORTERM=truecolor"); !strings.Contains(got, "\x1b[") {
		t.Errorf("a colour terminal got no styling: %q", got)
	}
	for _, env := range [][]string{
		{"TERM=xterm-256color", "NO_COLOR=1"},
		{"TERM=dumb"},
	} {
		got := render(env...)
		if strings.Contains(got, "38;") || strings.Contains(got, "48;") || strings.Contains(got, "\x1b[3") {
			t.Errorf("env %v still emits colour: %q", env, got)
		}
		if env[len(env)-1] == "TERM=dumb" && strings.Contains(got, "\x1b") {
			t.Errorf("dumb terminal got escapes: %q", got)
		}
	}
}

func TestNilNowFallsBackToWallClock(t *testing.T) {
	src := (&fakes{}).sources()
	src.Now = nil
	m := New(context.Background(), src, Options{User: "alice"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if !strings.Contains(ansi.Strip(m.View().Content), "dibs") {
		t.Error("model without Now does not render")
	}
}

// col is the display column at which byte offset i of line falls.
func col(line string, i int) int { return ansi.StringWidth(line[:i]) }

func distinct(vals ...int) int {
	seen := map[int]bool{}
	for _, v := range vals {
		seen[v] = true
	}
	return len(seen)
}

var ageCell = regexp.MustCompile(`  (\d+[dhm])(  |$)`)

func TestColumnsAlignAcrossRows(t *testing.T) {
	f := &fakes{mineFn: func(int) (mine.Report, error) { return layoutReport(), nil }}
	reasons := []string{"merge conflict", "approved —", "review requested", "could not inspect"}
	for _, w := range []int{140, 100, 72} {
		h := newTestModel(t, f.sources())
		h.resize(w, 30)

		// My PRs: repo#n and REASON start at one offset, and the right-aligned
		// AGE ends at one offset, whatever its digit count.
		var repos, starts, ends []int
		for _, l := range strings.Split(h.view(), "\n") {
			var r int
			for _, n := range reasons {
				if i := strings.Index(l, n); i >= 0 {
					starts = append(starts, col(l, i))
					m := ageCell.FindStringSubmatchIndex(l[i:])
					if m != nil { // the row that could not be inspected has no age
						ends = append(ends, col(l, i+m[3]))
					}
					r = strings.Index(l, "/")
					repos = append(repos, col(l, strings.LastIndex(l[:r], " ")+1))
				}
			}
		}
		if len(starts) != 4 || distinct(repos...) != 1 || len(ends) != 3 || distinct(starts...) != 1 || distinct(ends...) != 1 {
			t.Errorf("%d wide: repo %v reason %v age end %v:\n%s", w, repos, starts, ends, h.view())
		}

		// The header names the same columns: PR over repo#n, REASON over the
		// reason, and the right-aligned SINCE ends where the ages end.
		head := lineWith(h.view(), "REASON")
		if col(head, strings.Index(head, " PR ")+1) != repos[0] || col(head, strings.Index(head, "REASON")) != starts[0] ||
			col(head, strings.Index(head, "SINCE")+len("SINCE")) != ends[0] {
			t.Errorf("%d wide: header %q does not line up with repo %d reason %d age end %d", w, head, repos[0], starts[0], ends[0])
		}

		// Review requests: AUTHOR and the @author start at one offset on every
		// row, and UPDATED and the ages end at one offset even when their digit
		// count differs.
		h.press("3")
		var bys, rends []int
		for _, l := range strings.Split(h.view(), "\n") {
			switch {
			case strings.Contains(l, "AUTHOR"):
				bys = append(bys, col(l, strings.Index(l, "AUTHOR")))
			case strings.Contains(l, "#") && strings.Contains(l, " @"):
				bys = append(bys, col(l, strings.Index(l, " @")+1))
			default:
				continue
			}
			rends = append(rends, ansi.StringWidth(strings.TrimRight(l, " ")))
		}
		if len(bys) != 4 || distinct(bys...) != 1 || distinct(rends...) != 1 {
			t.Errorf("%d wide: author %v end %v:\n%s", w, bys, rends, h.view())
		}
	}
}

// lineWith is the first line of view that contains s, or "".
func lineWith(view, s string) string {
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}

func TestReasonOutranksTitle(t *testing.T) {
	f := &fakes{mineFn: func(int) (mine.Report, error) { return layoutReport(), nil }}
	h := newTestModel(t, f.sources())
	reasons := []string{"merge conflict — rebase on the base branch", "approved — waiting to merge; CI pending"}
	h.resize(140, 30)
	h.contains(append(reasons, "db: reject a file truncated")...)
	// Too narrow for a 12-cell title: the title goes first, every reason stays whole.
	h.resize(100, 30)
	h.contains(reasons...)
	h.lacks("TITLE", "…")
	h.contains("  db: reject a file truncated") // the preview still has it
	// Only when even that does not fit is a reason truncated.
	h.resize(72, 20)
	h.lacks("TITLE")
	h.contains("…")
}

func TestReloadKeepsEachListsFilterResult(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	h.press("3", "/")
	h.typeText("carol")
	h.press("enter")
	h.contains("server: fix lease renewal race")
	h.lacks("tracker: add a progress test")
	// Reload from another tab: the review list's re-filter result must go back
	// to the review list, not to the list that is on screen.
	h.press("1", "R")
	h.contains("etcd-io/bbolt#1366", "prometheus/prometheus#15001")
	h.press("3")
	h.contains("server: fix lease renewal race")
	h.lacks("tracker: add a progress test")
	h.press("esc")
	h.contains("tracker: add a progress test")
}

// headless runs a real tea.Program on a pipe and returns a way to type into it
// and a channel with Run's result.
func headless(t *testing.T, ctx context.Context, f *fakes) (*model, io.Writer, <-chan error) {
	t.Helper()
	m := newModel(ctx, f.sources(), Options{User: "alice"})
	pr, pw := io.Pipe()
	t.Cleanup(func() { pw.Close() })
	done := make(chan error, 1)
	go func() {
		done <- runProgram(ctx, m, tea.WithInput(pr), tea.WithOutput(io.Discard),
			tea.WithWindowSize(100, 30), tea.WithoutSignalHandler())
	}()
	deadline := time.Now().Add(5 * time.Second)
	for f.calls() == 0 { // wait for the first load to start
		if time.Now().After(deadline) {
			t.Fatal("the program never started its first load")
		}
		time.Sleep(time.Millisecond)
	}
	return m, pw, done
}

func waitDone(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the program did not exit")
		return nil
	}
}

func TestRunQuitReturnsNilAndCancelsLoads(t *testing.T) {
	for _, input := range []string{"q", "\x03"} { // q and ctrl+c
		f := &fakes{}
		_, in, done := headless(t, context.Background(), f)
		if _, err := io.WriteString(in, input); err != nil {
			t.Fatal(err)
		}
		if err := waitDone(t, done); err != nil {
			t.Errorf("input %q: Run returned %v, want nil", input, err)
		}
		if f.mineCtxs[0].Err() == nil {
			t.Errorf("input %q: the load ctx was not cancelled", input)
		}
	}
}

func TestRunParentCancelReturnsNil(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &fakes{}
	_, _, done := headless(t, ctx, f)
	cancel()
	if err := waitDone(t, done); err != nil {
		t.Errorf("Run returned %v after the parent ctx was cancelled, want nil", err)
	}
	if f.mineCtxs[0].Err() == nil {
		t.Error("the load ctx was not cancelled")
	}
}

func TestLightAndDarkThemesDiffer(t *testing.T) {
	h := newTestModel(t, (&fakes{}).sources())
	dark := h.m.View().Content
	h.send(tea.BackgroundColorMsg{Color: lightColor{}})
	if h.m.View().Content == dark {
		t.Error("a light background renders exactly like a dark one")
	}
	golden(t, "my-prs-light", h.view()+"\n")
}

func TestRefreshBypassesCacheTTL(t *testing.T) {
	f := &fakes{}
	h := newTestModel(t, f.sources())
	h.press("R")
	f.mu.Lock()
	ctxs := append([]context.Context(nil), f.mineCtxs...)
	f.mu.Unlock()
	if len(ctxs) != 2 {
		t.Fatalf("Mine called %d times, want 2", len(ctxs))
	}
	if github.Refreshing(ctxs[0]) {
		t.Error("the initial load must use the cache normally")
	}
	if !github.Refreshing(ctxs[1]) {
		t.Error("R must reload with github.WithRefresh")
	}
}
