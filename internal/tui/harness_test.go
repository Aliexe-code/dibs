// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// fixedNow is the clock every test uses.
var fixedNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// harness drives a model through Update/View and runs its commands synchronously.
type harness struct {
	t       *testing.T
	m       tea.Model
	quit    bool
	emitted []tea.Msg // every message a command produced, in order
}

// saw reports whether a command produced a message equal to want.
func (h *harness) saw(want tea.Msg) bool {
	for _, m := range h.emitted {
		if m == want {
			return true
		}
	}
	return false
}

// newTestModel builds a model, sends a 100x30 window size and runs Init.
func newTestModel(t *testing.T, src Sources, opts ...Options) *harness {
	t.Helper()
	return newTestModelCtx(t, context.Background(), src, opts...)
}

func newTestModelCtx(t *testing.T, ctx context.Context, src Sources, opts ...Options) *harness {
	t.Helper()
	if src.Now == nil {
		src.Now = func() time.Time { return fixedNow }
	}
	o := Options{User: "alice"}
	if len(opts) > 0 {
		o = opts[0]
	}
	h := &harness{t: t, m: New(ctx, src, o)}
	h.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	h.feed(h.m.Init())
	return h
}

// send delivers one message and everything it causes.
func (h *harness) send(msg tea.Msg) {
	h.t.Helper()
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(msg)
	h.feed(cmd)
}

// feed runs cmd and feeds each resulting message back into the model.
func (h *harness) feed(cmd tea.Cmd) {
	h.t.Helper()
	for _, msg := range h.collect(cmd) {
		h.send(msg)
	}
}

// collect runs cmd synchronously and returns the messages it produced, without
// delivering them. Commands are never run on timers: the spinner's first tick
// is dropped here, so the tea.Tick chain that would follow never starts, and the
// filter box has a static cursor, so nothing in the model sleeps. A fake that
// blocks must therefore not be run through collect (see TestLoadingState).
func (h *harness) collect(cmd tea.Cmd) []tea.Msg {
	h.t.Helper()
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch v := msg.(type) {
	case nil:
		return nil
	case tea.BatchMsg:
		var out []tea.Msg
		for _, c := range v {
			out = append(out, h.collect(c)...)
		}
		return out
	case tea.QuitMsg:
		h.quit = true
		return nil
	case spinner.TickMsg, progress.FrameMsg:
		return nil
	}
	if t := reflect.TypeOf(msg); t.Kind() == reflect.Slice && t.PkgPath() == reflect.TypeOf(tea.QuitMsg{}).PkgPath() {
		// tea.Sequence's message type is unexported; it is a []tea.Cmd.
		cmdSlice := reflect.TypeOf([]tea.Cmd(nil))
		if !t.ConvertibleTo(cmdSlice) {
			h.t.Fatalf("harness: unrecognised bubbletea slice message %T; teach collect about it", msg)
		}
		cmds := reflect.ValueOf(msg).Convert(cmdSlice).Interface().([]tea.Cmd)
		var out []tea.Msg
		for _, c := range cmds {
			out = append(out, h.collect(c)...)
		}
		return out
	}
	h.emitted = append(h.emitted, msg)
	return []tea.Msg{msg}
}

// press sends key presses. Names: "enter", "esc", "tab", "shift+tab", "up",
// "down", "ctrl+c"; anything else is typed as text, one rune at a time.
func (h *harness) press(keys ...string) {
	h.t.Helper()
	for _, k := range keys {
		h.send(keyMsg(k))
	}
}

// typeText types s one rune at a time.
func (h *harness) typeText(s string) {
	h.t.Helper()
	for _, r := range s {
		h.press(string(r))
	}
}

func keyMsg(k string) tea.KeyPressMsg {
	switch k {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r := []rune(k)
	return tea.KeyPressMsg{Code: r[0], Text: k}
}

// view returns the rendered screen with ANSI sequences stripped.
func (h *harness) view() string {
	return ansi.Strip(h.m.View().Content)
}

// resize sends a window size.
func (h *harness) resize(w, ht int) { h.send(tea.WindowSizeMsg{Width: w, Height: ht}) }

// contains fails unless the view includes every want.
func (h *harness) contains(wants ...string) {
	h.t.Helper()
	v := h.view()
	for _, w := range wants {
		if !strings.Contains(v, w) {
			h.t.Errorf("view lacks %q:\n%s", w, v)
		}
	}
}

// lacks fails if the view includes any of the given strings.
func (h *harness) lacks(nots ...string) {
	h.t.Helper()
	v := h.view()
	for _, w := range nots {
		if strings.Contains(v, w) {
			h.t.Errorf("view should not contain %q:\n%s", w, v)
		}
	}
}
