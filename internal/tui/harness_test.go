// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// fixedNow is the clock every test uses.
var fixedNow = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)

// cmdTimeout bounds how long the harness waits for one command. Commands that
// block on a timer (cursor blink, spinner ticks) are ignored this way; the fakes
// used in tests return at once.
const cmdTimeout = 150 * time.Millisecond

// harness drives a model through Update/View and runs its commands synchronously.
type harness struct {
	t         *testing.T
	m         tea.Model
	quit      bool
	clipboard []string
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

// collect runs cmd (flattening batches and sequences) and returns the messages it
// produced, without delivering them. Spinner ticks and commands that do not
// finish quickly are dropped; tea.Quit and clipboard writes are recorded.
func (h *harness) collect(cmd tea.Cmd) []tea.Msg {
	h.t.Helper()
	if cmd == nil {
		return nil
	}
	var (
		mu   sync.Mutex
		out  []tea.Msg
		wg   sync.WaitGroup
		walk func(tea.Cmd)
	)
	walk = func(c tea.Cmd) {
		defer wg.Done()
		done := make(chan tea.Msg, 1)
		go func() { done <- c() }()
		select {
		case msg := <-done:
			if subs := subCmds(msg); subs != nil {
				for _, sc := range subs {
					if sc != nil {
						wg.Add(1)
						go walk(sc)
					}
				}
				return
			}
			mu.Lock()
			defer mu.Unlock()
			out = append(out, msg)
		case <-time.After(cmdTimeout):
		}
	}
	wg.Add(1)
	go walk(cmd)
	wg.Wait()

	var msgs []tea.Msg
	for _, msg := range out {
		switch v := msg.(type) {
		case spinner.TickMsg:
		case tea.QuitMsg:
			h.quit = true
		default:
			if reflect.TypeOf(msg).Name() == "setClipboardMsg" {
				h.clipboard = append(h.clipboard, reflect.ValueOf(v).String())
				continue
			}
			msgs = append(msgs, msg)
		}
	}
	return msgs
}

// subCmds returns the commands inside a batch or sequence message, or nil.
func subCmds(msg tea.Msg) []tea.Cmd {
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeOf(tea.Cmd(nil)) {
		return nil
	}
	cmds := make([]tea.Cmd, v.Len())
	for i := range cmds {
		cmds[i], _ = v.Index(i).Interface().(tea.Cmd)
	}
	return cmds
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
