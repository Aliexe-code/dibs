// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Aliexe-code/dibs/internal/config"
	"github.com/Aliexe-code/dibs/internal/find"
)

const (
	gfiLine  = `org:etcd-io --label "good first issue"`
	promLine = "prometheus/prometheus --label bug"
	kubeLine = `org:kubernetes --label "help wanted"`
)

// savedConfig has two saved searches (gfi is the default) and one recent line.
func savedConfig() config.Config {
	return config.Config{
		Version: config.Version, Default: "gfi",
		Searches: []config.Search{{Name: "gfi", Query: gfiLine}, {Name: "prom", Query: promLine}},
		Recent:   []string{kubeLine},
	}
}

// searchHarness opens a model on the Find tab with a store holding cfg.
func searchHarness(t *testing.T, cfg config.Config, opts Options) (*harness, *fakes, *fakeStore) {
	t.Helper()
	f, store := &fakes{}, &fakeStore{cfg: cfg}
	if opts.User == "" {
		opts.User = "alice"
	}
	return newTestModel(t, f.withSearches(store), opts), f, store
}

// typeLine replaces whatever the prompt holds with s.
func (h *harness) typeLine(s string) {
	h.t.Helper()
	p := h.m.(*model).prompt
	p.input.SetValue("")
	h.typeText(s)
}

func (h *harness) prompt() *prompt { return h.m.(*model).prompt }

func TestStartupDefaultSearchRunsOnFirstVisit(t *testing.T) {
	h, f, _ := searchHarness(t, savedConfig(), Options{})
	if f.numFind() != 0 {
		t.Fatalf("Find ran before the Find tab was shown")
	}
	h.press("2")
	qs := f.queries()
	if len(qs) != 1 || !reflect.DeepEqual(qs[0].Labels, []string{"good first issue"}) || qs[0].Scopes[0] != "org:etcd-io" {
		t.Fatalf("Find queries = %+v, want the default saved search", qs)
	}
	h.contains("dibs · alice · gfi", "etcd-io/bbolt#1400")
}

func TestStartupRecentRunsNewestWhenNoDefault(t *testing.T) {
	cfg := savedConfig()
	cfg.Default = ""
	cfg.Recent = []string{promLine, kubeLine}
	h, f, _ := searchHarness(t, cfg, Options{})
	h.press("2")
	if qs := f.queries(); len(qs) != 1 || qs[0].Scopes[0] != "prometheus/prometheus" {
		t.Fatalf("Find queries = %+v, want the newest recent search", qs)
	}
	h.contains("dibs · alice · prom") // it equals a saved search, so the header names it
}

func TestStartupQueryLineBeatsConfig(t *testing.T) {
	h, f, _ := searchHarness(t, savedConfig(), Options{QueryLine: "a/b --stale-days 5"})
	h.press("2")
	qs := f.queries()
	if len(qs) != 1 || qs[0].Scopes[0] != "a/b" {
		t.Fatalf("Find queries = %+v, want the QueryLine", qs)
	}
	h.contains("dibs · alice · a/b --stale-days 5")
}

func TestStartupWithNothingOpensThePrompt(t *testing.T) {
	h, f, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	if f.numFind() != 0 {
		t.Fatal("Find ran without a search")
	}
	if h.prompt() == nil {
		t.Fatal("the search prompt did not open")
	}
	h.contains("search", `org:etcd-io --label "good first issue" --days 30`, "Saved and recent searches will show up here.")
	h.press("esc")
	h.contains("No search yet. Press s to search, for example:", gfiLine)
	h.lacks("R refresh")
	h.press("s")
	if h.prompt() == nil {
		t.Error("s did not open the prompt")
	}
}

func TestStartupLineThatDoesNotParseOpensPromptWithError(t *testing.T) {
	h, f, _ := searchHarness(t, config.Config{}, Options{QueryLine: "org:x --nope"})
	h.press("2")
	if f.numFind() != 0 {
		t.Fatal("Find ran for a line that does not parse")
	}
	h.contains("org:x --nope", "flag provided but not defined: -nope")
}

func TestWithoutParseQueryTheFindTabNeverHasASearch(t *testing.T) {
	f := &fakes{}
	src := f.all()
	src.ParseQuery = nil
	h := newTestModel(t, src, Options{User: "alice", QueryLine: "org:x"})
	h.press("2", "s")
	h.contains("Nothing to search yet")
	if h.prompt() != nil || f.numFind() != 0 {
		t.Error("a prompt or a search appeared without ParseQuery")
	}
}

func TestSOpensAndEscCancelsKeepingState(t *testing.T) {
	h, f, store := searchHarness(t, savedConfig(), Options{})
	h.press("2")
	before := h.view()
	h.press("s")
	if h.prompt() == nil || h.prompt().input.Value() != gfiLine {
		t.Fatalf("prompt = %+v, want it prefilled with the current search", h.prompt())
	}
	h.typeText(" --days 3")
	h.press("esc")
	if h.prompt() != nil {
		t.Fatal("esc did not close the prompt")
	}
	if got := h.view(); got != before {
		t.Errorf("screen changed after cancel:\n%s\nwas:\n%s", got, before)
	}
	if f.numFind() != 1 || len(store.saves()) != 1 {
		t.Errorf("Find calls = %d, saves = %d, want 1 and 1 (the startup run)", f.numFind(), len(store.saves()))
	}
}

func TestEnterRunsTheSearchAndRemembersIt(t *testing.T) {
	h, f, store := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	h.typeText(`org:etcd-io --label "help wanted" --stale-days 7`)
	h.press("enter")
	if h.prompt() != nil {
		t.Fatal("the prompt stayed open after a valid search")
	}
	qs := f.queries()
	if len(qs) != 1 || qs[0].Scopes[0] != "org:etcd-io" || qs[0].Labels[0] != "help wanted" {
		t.Fatalf("Find queries = %+v", qs)
	}
	h.contains(`dibs · alice · org:etcd-io --label "help wanted" --stale-days 7`, "etcd-io/bbolt#1400")
	got := store.last(t)
	if !reflect.DeepEqual(got.Recent, []string{`org:etcd-io --label "help wanted" --stale-days 7`}) {
		t.Errorf("recent = %v", got.Recent)
	}
}

func TestEnterClearsOldResultsAndFilter(t *testing.T) {
	block := make(chan struct{})
	f := &fakes{}
	src := f.all()
	inner := src.Find
	src.Find = func(ctx_ context.Context, q find.Query, p func(find.Progress)) (find.Result, error) {
		if q.Scopes[0] == "slow/repo" {
			<-block
		}
		return inner(ctx_, q, p)
	}
	h := newTestModel(t, src, findOpts)
	h.press("2", "/", "b", "b", "o", "enter")
	h.contains("etcd-io/bbolt#1400")
	m := h.m.(*model)
	m.Update(keyMsg("s"))
	m.prompt.input.SetValue("slow/repo")
	_, cmd := m.Update(keyMsg("enter")) // starts the slow search; its command is not run
	defer close(block)
	if cmd == nil {
		t.Fatal("no command")
	}
	if len(m.findList.Items()) != 0 || m.findList.FilterState() != 0 || m.findLoad.loaded {
		t.Errorf("old results kept: items=%d filter=%v loaded=%v", len(m.findList.Items()), m.findList.FilterState(), m.findLoad.loaded)
	}
	if v := ansi.Strip(m.View().Content); !strings.Contains(v, "Searching slow/repo…") {
		t.Errorf("view does not say it is searching:\n%s", v)
	}
}

func TestParseErrorKeepsTextAndShowsError(t *testing.T) {
	h, f, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	h.typeText("org:x --nope")
	h.press("enter")
	if h.prompt() == nil || h.prompt().input.Value() != "org:x --nope" {
		t.Fatalf("prompt closed or lost its text: %+v", h.prompt())
	}
	h.contains("flag provided but not defined: -nope")
	if f.numFind() != 0 {
		t.Error("Find ran for a bad line")
	}
}

func TestEmptyLineShowsHint(t *testing.T) {
	h, _, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2", "enter")
	h.contains(`type a search, for example org:etcd-io --label "good first issue"`)
	h.typeText("   ")
	h.press("enter")
	h.contains("type a search")
}

func TestPromptTakesEveryKeyAsText(t *testing.T) {
	h, _, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	h.typeText("q1r2h?sSR")
	if h.quit {
		t.Fatal("q quit the program")
	}
	if got := h.prompt().input.Value(); got != "q1r2h?sSR" {
		t.Errorf("input = %q", got)
	}
	h.contains("2 Find") // still on the Find tab
	h.press("ctrl+c")
	if !h.quit {
		t.Error("ctrl+c must still quit")
	}
}

func TestUpDownPickEntriesSavedFirst(t *testing.T) {
	h, _, _ := searchHarness(t, savedConfig(), Options{QueryLine: "a/b"})
	h.press("2", "s")
	h.press("up")
	if h.prompt().pick != -1 || h.prompt().input.Value() != "a/b" {
		t.Errorf("up with nothing picked changed things: pick=%d input=%q", h.prompt().pick, h.prompt().input.Value())
	}
	h.press("down")
	if h.prompt().pick != 0 || h.prompt().input.Value() != gfiLine {
		t.Errorf("first down: pick=%d input=%q", h.prompt().pick, h.prompt().input.Value())
	}
	// Entries: gfi, prom (saved), then the recent lines: a/b (this session's startup search) and kube.
	h.press("down", "down", "down")
	if h.prompt().pick != 3 || h.prompt().input.Value() != kubeLine {
		t.Errorf("last entry: pick=%d input=%q", h.prompt().pick, h.prompt().input.Value())
	}
	h.press("down")
	if h.prompt().pick != 3 {
		t.Errorf("down past the end wrapped: pick=%d", h.prompt().pick)
	}
	h.press("up", "up", "up", "up")
	if h.prompt().pick != 0 || h.prompt().input.Value() != gfiLine {
		t.Errorf("up past the top: pick=%d input=%q", h.prompt().pick, h.prompt().input.Value())
	}
}

func TestPickWithNoEntriesDoesNothing(t *testing.T) {
	h, _, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	h.typeText("x")
	h.press("down", "up")
	if h.prompt().pick != -1 || h.prompt().input.Value() != "x" {
		t.Errorf("pick=%d input=%q", h.prompt().pick, h.prompt().input.Value())
	}
}

func TestSavingASearchByName(t *testing.T) {
	h, _, store := searchHarness(t, config.Config{}, Options{QueryLine: gfiLine})
	h.press("2", "S")
	if h.prompt() == nil || h.prompt().kind != promptName || h.prompt().input.Value() != "" {
		t.Fatalf("name prompt = %+v", h.prompt())
	}
	h.contains("save as", "name for this search", "search: "+gfiLine)
	h.press("enter")
	h.contains("give the search a name")
	h.typeText("  mine ")
	h.press("enter")
	if h.prompt() != nil {
		t.Fatal("the name prompt stayed open")
	}
	h.contains("saved search mine", "dibs · alice · mine")
	if got := store.last(t).Searches; !reflect.DeepEqual(got, []config.Search{{Name: "mine", Query: gfiLine}}) {
		t.Errorf("saved searches = %v", got)
	}
}

func TestSavePromptPrefillsExistingName(t *testing.T) {
	h, _, _ := searchHarness(t, savedConfig(), Options{QueryLine: promLine})
	h.press("2", "S")
	if got := h.prompt().input.Value(); got != "prom" {
		t.Errorf("name = %q, want the existing name", got)
	}
}

func TestSaveNeedsASearchAndAWorkingConfig(t *testing.T) {
	h, _, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2", "esc", "S")
	h.contains("nothing to save yet: press s to search")
	if h.prompt() != nil {
		t.Error("a name prompt opened without a search")
	}

	f := &fakes{}
	h = newTestModel(t, f.all(), Options{User: "alice", QueryLine: gfiLine}) // no store at all
	h.press("2", "S")
	h.contains("saving searches is not available")
	h.lacks("S save search")

	broken := &fakeStore{loadErr: errors.New("config /x/config.json: invalid character")}
	h = newTestModel(t, (&fakes{}).withSearches(broken), Options{User: "alice", QueryLine: gfiLine})
	h.contains("config /x/config.json: invalid character")
	h.press("2", "S")
	h.contains("saving searches is not available: config /x/config.json: invalid character")
}

func TestBrokenConfigIsNeverSaved(t *testing.T) {
	broken := &fakeStore{loadErr: errors.New("config /x: corrupt")}
	h := newTestModel(t, (&fakes{}).withSearches(broken), Options{User: "alice"})
	h.press("2")
	h.typeText("a/b")
	h.press("enter")
	h.contains("etcd-io/bbolt#1400") // searching still works
	h.press("s", "down", "ctrl+d", "ctrl+x")
	if n := len(broken.saves()); n != 0 {
		t.Errorf("Save called %d times on a config that failed to load", n)
	}
}

func TestCtrlDTogglesTheDefault(t *testing.T) {
	h, _, store := searchHarness(t, savedConfig(), Options{QueryLine: "a/b"})
	h.press("2", "s", "down", "down") // prom
	h.press("ctrl+d")
	h.contains("default search: prom")
	if got := store.last(t).Default; got != "prom" {
		t.Errorf("default = %q", got)
	}
	h.press("ctrl+d")
	h.contains("no default search")
	if got := store.last(t).Default; got != "" {
		t.Errorf("default = %q after toggling off", got)
	}
	h.press("down", "ctrl+d") // a recent line cannot be the default
	if got := store.last(t).Default; got != "" {
		t.Errorf("a recent line became the default: %q", got)
	}
	h.press("esc", "s", "ctrl+d") // nothing picked
}

func TestCtrlXDeletesTheEntry(t *testing.T) {
	h, _, store := searchHarness(t, savedConfig(), Options{QueryLine: "a/b"})
	h.press("2", "s", "down") // gfi, the default
	h.press("ctrl+x")
	got := store.last(t)
	if len(got.Searches) != 1 || got.Searches[0].Name != "prom" || got.Default != "" {
		t.Errorf("after deleting gfi: %+v", got)
	}
	h.press("down", "ctrl+x") // the recent line (a/b was added by the startup run, so it is first)
	if len(store.last(t).Recent) != 1 {
		t.Errorf("recent after delete: %v", store.last(t).Recent)
	}
	h.press("ctrl+x") // kube, the last entry
	if p := h.prompt().pick; p != 0 {
		t.Errorf("pick = %d, want it kept in range", p)
	}
	h.press("ctrl+x")
	h.contains("Saved and recent searches will show up here.")
	if p := h.prompt().pick; p != -1 {
		t.Errorf("pick = %d with no entries left", p)
	}
	h.press("ctrl+x") // nothing picked: no-op
}

func TestRefreshDoesNotAddARecentEntry(t *testing.T) {
	h, f, store := searchHarness(t, config.Config{}, Options{QueryLine: "a/b"})
	h.press("2")
	saves := len(store.saves())
	h.press("R")
	if f.numFind() != 2 || len(store.saves()) != saves {
		t.Errorf("Find calls = %d, saves = %d -> %d", f.numFind(), saves, len(store.saves()))
	}
	if r := store.last(t).Recent; !reflect.DeepEqual(r, []string{"a/b"}) {
		t.Errorf("recent = %v", r)
	}
}

func TestRetryAndCheckUseTheCurrentQuery(t *testing.T) {
	f := &fakes{findFn: func(int) (find.Result, error) { return failedFind(), nil }}
	h := newTestModel(t, f.all(), Options{User: "alice", QueryLine: "a/b --stale-days 5"})
	h.press("2", "F")
	if len(f.retryQuery) != 1 || f.retryQuery[0].Scopes[0] != "a/b" {
		t.Errorf("RetryFind queries = %+v", f.retryQuery)
	}
	h.press("enter", "c")
	want := 5 * 24 * 60 * 60 * 1e9
	if len(f.checkStale) != 1 || float64(f.checkStale[0]) != want {
		t.Errorf("Check staleAfter = %v, want 5 days", f.checkStale)
	}
}

func TestSaveFailureGoesToTheStatusLine(t *testing.T) {
	h, _, store := searchHarness(t, config.Config{}, Options{QueryLine: "a/b"})
	store.saveErr = errors.New("disk full")
	h.press("2")
	h.contains("could not save searches: disk full")
}

func TestSavesAreOrderedAndCoalesced(t *testing.T) {
	store := &fakeStore{}
	f := &fakes{}
	m := newModel(t.Context(), f.withSearches(store), Options{QueryLine: "a/b"})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, first := m.Update(keyMsg("2")) // the startup run starts a save
	var inFlight savedMsg
	var got bool
	for _, msg := range runAll(first) { // the save runs, but its result is not delivered yet
		if s, ok := msg.(savedMsg); ok {
			inFlight, got = s, true
		}
	}
	if !got || !m.saving || len(store.saves()) != 1 {
		t.Fatalf("after the first change: result=%v saving=%v saves=%d", got, m.saving, len(store.saves()))
	}
	// Two more changes while it is in flight: no new save, one dirty mark.
	m.Update(keyMsg("s"))
	m.prompt.input.SetValue("c/d")
	_, cmd := m.Update(keyMsg("enter"))
	for _, msg := range runAll(cmd) {
		if _, ok := msg.(savedMsg); ok {
			t.Fatal("a second save started while one was in flight")
		}
	}
	m.Update(keyMsg("S"))
	m.prompt.input.SetValue("cd")
	_, cmd = m.Update(keyMsg("enter"))
	if len(runAll(cmd)) != 0 || len(store.saves()) != 1 || !m.saveDirty {
		t.Fatalf("saves = %d, dirty = %v; want 1 and true", len(store.saves()), m.saveDirty)
	}
	// The first save returns: exactly one more save, with the newest config.
	_, next := m.Update(inFlight)
	msgs := runAll(next)
	saves := store.saves()
	if len(msgs) != 1 || len(saves) != 2 {
		t.Fatalf("follow-up messages = %v, saves = %d, want one of each", msgs, len(saves))
	}
	last := saves[1]
	if !reflect.DeepEqual(last.Recent, []string{"c/d", "a/b"}) || len(last.Searches) != 1 || last.Searches[0].Name != "cd" {
		t.Errorf("second save = %+v, want the newest config", last)
	}
	if _, again := m.Update(msgs[0]); again != nil || m.saving {
		t.Errorf("after the last save: follow-up = %v, saving = %v", again != nil, m.saving)
	}
}

// runAll runs cmd and every command a batch holds once, and returns the messages.
func runAll(cmd tea.Cmd) []tea.Msg {
	if cmd == nil {
		return nil
	}
	switch msg := cmd().(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range msg {
			out = append(out, runAll(c)...)
		}
		return out
	default:
		return []tea.Msg{msg}
	}
}

func TestPasteGoesToThePrompt(t *testing.T) {
	h, _, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	h.send(tea.PasteMsg{Content: "a/b --label bug"})
	if got := h.prompt().input.Value(); got != "a/b --label bug" {
		t.Errorf("input = %q", got)
	}
}

func TestHelpFollowsThePrompt(t *testing.T) {
	h, _, _ := searchHarness(t, savedConfig(), Options{QueryLine: "a/b"})
	h.press("2")
	h.contains("s search", "S save search")
	h.press("s")
	h.contains("enter run", "esc cancel", "↑/↓ pick")
	h.lacks("ctrl+d", "ctrl+x")
	h.press("down") // a saved entry
	h.contains("ctrl+d default", "ctrl+x delete")
	h.press("down", "down") // a recent line: it cannot be the default
	h.contains("ctrl+x delete")
	h.lacks("ctrl+d")
	h.press("esc", "S")
	h.contains("enter save", "esc cancel")
	h.lacks("↑/↓ pick")
	h.press("esc", "s", "?")
	h.contains("enter run")
}

func TestHeaderIsCutToTheWidth(t *testing.T) {
	long := "org:etcd-io " + strings.Repeat("--label verylonglabel ", 10)
	h, _, _ := searchHarness(t, config.Config{}, Options{QueryLine: long})
	h.press("2")
	h.resize(60, 20)
	first := strings.Split(h.view(), "\n")[0]
	if !strings.Contains(first, "…") || len([]rune(first)) > 60 {
		t.Errorf("header = %q", first)
	}
}

func TestSearchPromptListsMarkersAndDefault(t *testing.T) {
	h, _, _ := searchHarness(t, savedConfig(), Options{})
	h.press("2", "s", "down")
	h.contains("Saved", "Recent", "> gfi", "default", "  prom", kubeLine)
}

func TestSearchPromptTabInsertsExampleWhenEmpty(t *testing.T) {
	h, f, _ := searchHarness(t, config.Config{}, Options{})
	h.press("2")
	h.contains("tab example")
	h.press("tab")
	if got := h.prompt().input.Value(); got != exampleQuery {
		t.Fatalf("input after tab = %q, want %q", got, exampleQuery)
	}
	h.lacks("tab example")
	h.press("enter")
	if f.numFind() != 1 {
		t.Fatalf("Find calls = %d, want 1", f.numFind())
	}
}

// Find lists only FREE issues, so there is no f toggle any more; a saved
// search with --free-only still runs.
func TestFindHasNoFreeOnlyToggle(t *testing.T) {
	h, f, _ := searchHarness(t, config.Config{}, Options{QueryLine: "org:etcd-io --free-only"})
	h.press("2")
	h.contains("etcd-io/bbolt#1400", "kubernetes/kubernetes#99999")
	h.press("f")
	h.contains("etcd-io/bbolt#1400", "kubernetes/kubernetes#99999")
	h.lacks("[FREE only]")
	h.press("?")
	h.lacks("free only", "all verdicts")
	if f.numFind() != 1 {
		t.Errorf("Find calls = %d, want 1", f.numFind())
	}
}

// Pasting a repository as owner/repo or as its github.com URL searches it.
func TestPastedRepoSearches(t *testing.T) {
	for _, paste := range []string{"etcd-io/bbolt", "https://github.com/etcd-io/bbolt", "https://github.com/etcd-io/bbolt/", "github.com/etcd-io/bbolt.git"} {
		t.Run(paste, func(t *testing.T) {
			h, f, _ := searchHarness(t, config.Config{}, Options{})
			h.press("2")
			h.send(tea.PasteMsg{Content: paste})
			h.press("enter")
			qs := f.queries()
			if len(qs) != 1 || len(qs[0].Scopes) != 1 || qs[0].Scopes[0] != "etcd-io/bbolt" {
				t.Fatalf("queries = %+v, want one search of etcd-io/bbolt", qs)
			}
			h.contains("etcd-io/bbolt#1400")
		})
	}
}

func TestNoTokenBannerIsDismissible(t *testing.T) {
	h, _, _ := searchHarness(t, config.Config{}, Options{NoToken: true})
	h.contains("No GitHub token found", "x dismiss")
	h.press("x")
	h.lacks("No GitHub token found", "x dismiss")
}

func TestProgressBarAndSpinnerAnimateDuringScan(t *testing.T) {
	src := (&fakes{}).all()
	src.Watch = (&watchStub{}).watch
	m := newModel(context.Background(), src, findOpts)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.Update(keyMsg("2"))

	// Spinner tick advances spinner while busy.
	beforeSpin := m.spin.View()
	_, spinCmd := m.Update(m.spin.Tick())
	if spinCmd == nil {
		t.Fatal("spinner stopped ticking while Find is loading")
	}
	if m.spin.View() == beforeSpin {
		t.Errorf("spinner frame did not advance from %q", beforeSpin)
	}

	// Close channels so waitProgress does not block in the synchronous test.
	closed := make(chan find.Progress)
	close(closed)
	m.findCh = closed

	// Progress update triggers a spring animation FrameMsg chain on the progress bar.
	_, cmd := m.Update(findProgressMsg{seq: m.findSeq, p: find.Progress{Checked: 50, Total: 100}})
	for _, msg := range runAll(cmd) {
		if frame, ok := msg.(progress.FrameMsg); ok {
			m.Update(frame)
		}
	}
	v := ansi.Strip(m.View().Content)
	if !strings.Contains(v, "Checking 50/100…") || !strings.Contains(v, "%") {
		t.Errorf("expected animated progress bar during scan:\n%s", v)
	}

	// Watch progress updates the Watch progress bar too.
	m.Update(keyMsg("4"))
	m.watchCh = closed
	_, wcmd := m.Update(watchProgressMsg{seq: m.watchSeq, p: find.Progress{Checked: 3, Total: 10}})
	for _, msg := range runAll(wcmd) {
		if frame, ok := msg.(progress.FrameMsg); ok {
			m.Update(frame)
		}
	}
	wv := ansi.Strip(m.View().Content)
	if !strings.Contains(wv, "Checking 3/10…") || !strings.Contains(wv, "%") {
		t.Errorf("expected Watch progress bar during poll:\n%s", wv)
	}
	_ = spinner.TickMsg{}
}
