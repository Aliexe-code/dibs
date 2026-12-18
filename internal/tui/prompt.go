// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type promptKind int

const (
	promptSearch promptKind = iota // s: a search line
	promptName                     // S: a name to save the current search under
	promptGoto                     // g: an issue or repo to jump to
)

// Examples shown to people who have not searched yet.
const (
	exampleQuery    = `org:etcd-io --label "good first issue"`
	placeholderLine = `org:etcd-io --label "good first issue" --days 30`
)

// exampleTarget is what the go-to prompt suggests when there is no history.
const exampleTarget = "https://github.com/etcd-io/bbolt/issues/1400 or etcd-io/bbolt"

// prompt is the one-line input the UI opens: a search line, a name to save a
// search under, or a go-to target.
type prompt struct {
	kind  promptKind
	input textinput.Model
	err   string // shown under the input; the prompt stays open
	pick  int    // index into entries(), -1 = nothing picked
	stash string // what was typed before the go-to history was recalled
}

// label is the word in front of the input.
func (p *prompt) label() string {
	switch p.kind {
	case promptName:
		return "save as"
	case promptGoto:
		return "go to"
	}
	return "search"
}

// setWidth sizes the input to what the label pill and rounded card leave over.
func (p *prompt) setWidth(w int) {
	// Outer margin (2*2) + box border (2) + box padding (2) + label pill (len+2) + gap (2) + safety (2)
	p.input.SetWidth(max(w-12-len(p.label()), 10))
}

// restyle applies the terminal's colours to the input.
func (p *prompt) restyle(th theme) {
	st := textinput.DefaultStyles(th.dark)
	st.Focused.Prompt = th.accent.Bold(true)
	st.Focused.Text = th.selected
	st.Focused.Placeholder = th.muted
	st.Cursor.Color = th.caret
	st.Cursor.Shape = tea.CursorBar
	st.Cursor.Blink = false // a static cursor: no timers to run or to wait for
	p.input.SetStyles(st)
}

// newPrompt builds a focused prompt holding text, with the cursor at its end.
func (m *model) newPrompt(kind promptKind, text, placeholder string) *prompt {
	p := &prompt{kind: kind, input: textinput.New(), pick: -1}
	p.input.Prompt = ""
	p.input.Placeholder = placeholder
	p.restyle(m.th)
	p.input.SetValue(text)
	p.input.CursorEnd()
	_ = p.input.Focus() // static cursor: the command it returns is nil
	p.setWidth(m.width)
	return p
}

// openSearchPrompt opens the search prompt, holding the current search, or the
// startup line that did not parse (with the reason under it).
func (m *model) openSearchPrompt() {
	if m.src.ParseQuery == nil || m.prompt != nil {
		return
	}
	if m.tab == tabFind && m.src.Find == nil || m.tab == tabWatch && m.src.Watch == nil {
		return
	}
	text := m.queryLine
	p := m.newPrompt(promptSearch, text, placeholderLine)
	if text == "" && m.startLine != "" {
		p.input.SetValue(m.startLine)
		p.input.CursorEnd()
		p.err = m.startErr
	}
	m.prompt = p
}

// openNamePrompt opens the prompt that saves the current search under a name.
func (m *model) openNamePrompt() {
	switch {
	case m.src.Searches == nil:
		m.setStatus("saving searches is not available: no config directory", true)
	case m.cfgErr != nil:
		m.setStatus("saving searches is not available: "+m.cfgErr.Error(), true)
	case m.queryLine == "":
		m.setStatus("nothing to save yet: press s to search", true)
	default:
		name := m.savedNameOf(m.queryLine)
		m.prompt = m.newPrompt(promptName, name, "name for this search")
	}
}

// savedNameOf is the name of the saved search whose query is line, or "".
func (m *model) savedNameOf(line string) string {
	for _, s := range m.cfg.Searches {
		if s.Query == line {
			return s.Name
		}
	}
	return ""
}

// entry is one row of the list under the search prompt.
type entry struct {
	query string
	name  string // the saved search's name; empty for a recent line
	saved bool
}

// entries are the saved searches in order, then the recent lines.
func (m *model) entries() []entry {
	out := make([]entry, 0, len(m.cfg.Searches)+len(m.cfg.Recent))
	for _, s := range m.cfg.Searches {
		out = append(out, entry{query: s.Query, name: s.Name, saved: true})
	}
	for _, r := range m.cfg.Recent {
		out = append(out, entry{query: r})
	}
	return out
}

// promptKey handles a key press while a prompt is open: every key is text
// except the few that drive the prompt.
func (m *model) promptKey(msg tea.KeyPressMsg) tea.Cmd {
	k, p := m.keys, m.prompt
	switch {
	case key.Matches(msg, k.promptCancel):
		m.prompt = nil
		return nil
	case key.Matches(msg, k.promptRun) && p.kind == promptSearch:
		return m.submitSearch()
	case key.Matches(msg, k.promptRun) && p.kind == promptGoto:
		return m.submitGoto()
	case key.Matches(msg, k.promptRun):
		return m.submitName()
	case p.kind == promptSearch && key.Matches(msg, k.promptExample) && p.input.Value() == "":
		p.input.SetValue(exampleQuery)
		p.input.CursorEnd()
		p.err = ""
		return nil
	case p.kind == promptSearch && key.Matches(msg, k.promptPick):
		m.movePick(msg.String() == "down")
		return nil
	case p.kind == promptGoto && key.Matches(msg, k.promptRecall):
		m.recallTarget(msg.String() == "down")
		return nil
	case p.kind == promptSearch && key.Matches(msg, k.promptDefault):
		return m.toggleDefault()
	case p.kind == promptSearch && key.Matches(msg, k.promptDelete):
		return m.deletePicked()
	}
	var cmd tea.Cmd
	p.input, cmd = p.input.Update(msg)
	return cmd
}

// submitSearch runs the line in the prompt, or shows why it cannot.
func (m *model) submitSearch() tea.Cmd {
	p := m.prompt
	line := strings.TrimSpace(p.input.Value())
	if line == "" {
		p.err = `type a search, for example ` + exampleQuery
		return nil
	}
	q, err := m.src.ParseQuery(line)
	if err != nil {
		p.err = err.Error()
		return nil
	}
	m.prompt = nil
	return m.runSearch(line, q)
}

// submitName saves the current search under the name in the prompt.
func (m *model) submitName() tea.Cmd {
	p := m.prompt
	name := strings.TrimSpace(p.input.Value())
	if name == "" {
		p.err = "give the search a name"
		return nil
	}
	m.cfg.SetSearch(name, m.queryLine)
	m.prompt = nil
	m.setStatus("saved search "+name, false)
	return m.saveConfig()
}

// movePick moves the picked entry one step (no wrap) and copies its query into the input.
func (m *model) movePick(down bool) {
	p, es := m.prompt, m.entries()
	next := p.pick
	switch {
	case down && p.pick < len(es)-1:
		next++
	case !down && p.pick > 0:
		next--
	}
	if next == p.pick || next < 0 {
		return
	}
	p.pick = next
	p.input.SetValue(es[next].query)
	p.input.CursorEnd()
	p.err = ""
}

// picked is the entry picked in the search prompt.
func (m *model) picked() (entry, bool) {
	es := m.entries()
	if m.prompt == nil || m.prompt.pick < 0 || m.prompt.pick >= len(es) {
		return entry{}, false
	}
	return es[m.prompt.pick], true
}

// toggleDefault makes the picked saved search the default, or clears the default.
func (m *model) toggleDefault() tea.Cmd {
	e, ok := m.picked()
	if !ok || !e.saved {
		return nil
	}
	if m.cfg.Default == e.name {
		m.cfg.Default = ""
		m.setStatus("no default search", false)
	} else {
		m.cfg.Default = e.name
		m.setStatus("default search: "+e.name, false)
	}
	return m.saveConfig()
}

// deletePicked removes the picked saved search or recent line.
func (m *model) deletePicked() tea.Cmd {
	e, ok := m.picked()
	if !ok {
		return nil
	}
	if e.saved {
		m.cfg.RemoveSearch(e.name)
	} else {
		m.cfg.Recent = slices.DeleteFunc(slices.Clone(m.cfg.Recent), func(r string) bool { return r == e.query })
	}
	m.prompt.pick = min(m.prompt.pick, len(m.entries())-1)
	return m.saveConfig()
}

// promptBody is what the tab shows while a prompt is open.
func (m *model) promptBody() string {
	p := m.prompt
	boxW := max(m.width-4, 20)
	cardLines := []string{m.th.pill.Render(p.label()) + "  " + p.input.View()}
	if p.err != "" {
		cardLines = append(cardLines, m.th.err.Bold(true).Render(p.err))
	}
	if p.kind == promptSearch && m.width >= 68 {
		cardLines = append(cardLines, m.th.muted.Render(`flags: --label "..."  --text "..."  --days N  --stale-days N  --free-only  --limit N`))
	}
	card := m.th.box.Width(boxW).Render(strings.Join(cardLines, "\n"))
	lines := []string{"  " + strings.ReplaceAll(card, "\n", "\n  ")}
	if p.kind == promptName {
		lines = append(lines, "  "+m.th.muted.Render("search: ")+m.th.repo.Render(m.queryLine))
	} else if p.kind == promptGoto {
		lines = append(lines, m.targetLines()...)
	} else {
		lines = append(lines, m.entryLines()...)
	}
	out := strings.Split(strings.Join(lines, "\n"), "\n")
	for i, l := range out {
		out[i] = ansi.Truncate(l, m.width, "…")
	}
	return strings.Join(out, "\n")
}

// entryLines is the Saved and Recent list under the search prompt.
func (m *model) entryLines() []string {
	if len(m.cfg.Searches)+len(m.cfg.Recent) == 0 {
		if m.src.Searches == nil {
			return nil
		}
		return []string{"", "  " + m.th.muted.Render("Saved and recent searches will show up here.")}
	}
	var lines []string
	width := 0
	for _, s := range m.cfg.Searches {
		width = max(width, ansi.StringWidth(s.Name))
	}
	es := m.entries()
	for i, e := range es {
		if i == 0 && e.saved {
			lines = append(lines, "", "  "+m.th.title.Render("Saved"))
		}
		if !e.saved && (i == 0 || es[i-1].saved) {
			lines = append(lines, "  "+m.th.title.Render("Recent"))
		}
		lines = append(lines, m.entryLine(i, e, width))
	}
	return lines
}

// entryLine is one row: a marker, the name (saved ones) and the query, and the
// default marker.
func (m *model) entryLine(i int, e entry, nameWidth int) string {
	isDefault := e.saved && e.name == m.cfg.Default
	pad := ""
	if e.saved {
		pad = strings.Repeat(" ", nameWidth-ansi.StringWidth(e.name))
	}
	if i == m.prompt.pick {
		var body string
		if e.saved {
			body = e.name + pad + "  " + e.query
		} else {
			body = e.query
		}
		if isDefault {
			body += "  default"
		}
		return "  " + m.th.accent.Bold(true).Render("> "+body)
	}
	var row string
	if e.saved {
		row = m.th.repo.Bold(true).Render(e.name) + pad + "  " + e.query
	} else {
		row = e.query
	}
	if isDefault {
		row += m.th.ok.Bold(true).Render("  default")
	}
	return "    " + row
}
