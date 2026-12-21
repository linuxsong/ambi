package ui

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTextBindSameTurn(t *testing.T) {
	for _, tc := range []struct {
		name, first, undo string
		steps             int
	}{
		{"accept", "ax", "a", 2},
		{"reject", "a", "a", 2},
		{"format", "AX", "AX", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var value Value[string]
			var handler *platformHandler
			h := headless(t, newView(func(*Cx) Element {
				return TextField("f", "").Bind(&value).OnChange(func(_ *Cx, s string) {
					if s == "ax" {
						// Merely querying inside the callback must not confirm the edit.
						if st, ok := handler.TextState(); !ok || st.Text != s {
							t.Errorf("tentative state = %+v", st)
						}
						value.Set(tc.first)
					}
				})
			}))
			handler = (*platformHandler)(h.w)
			h.Focus("f")
			h.Type("a")
			must(t, h.Press("left"))
			must(t, h.Press("right"))
			h.do(func() {
				handler.Text("x")
				ed := h.w.states["f"].edit
				if ed.pending.active || ed.text != tc.first {
					t.Errorf("callback returned with text %q pending=%v", ed.text, ed.pending.active)
				}
				if st, ok := handler.TextState(); !ok || st.Text != tc.first || st.SelStart != len(tc.first) || st.SelEnd != st.SelStart {
					t.Errorf("after x: %+v", st)
				}
				handler.Text("y")
				if got := value.value; got != tc.first+"y" || ed.text != got || len(ed.undo) != tc.steps {
					t.Errorf("after y: binding=%q text=%q undo=%d", got, ed.text, len(ed.undo))
				}
			})
			must(t, h.Press("mod-z"))
			if value.value != tc.undo {
				t.Fatalf("undo: %q, want %q", value.value, tc.undo)
			}
			must(t, h.Press("mod-shift-z"))
			if value.value != tc.first+"y" {
				t.Fatalf("redo: %q", value.value)
			}
			noErrors(t, h)
		})
	}
}

func TestTextBindSameTurnExternalWrite(t *testing.T) {
	var value Value[string]
	value.Set("old")
	h := headless(t, newView(func(*Cx) Element { return Editor("f", "").Bind(&value) }))
	h.Focus("f")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		handler.Preedit("old mark", 3)
		value.Set("new")
		if st, ok := handler.TextState(); !ok || st.Text != "new" || st.MarkStart != -1 || h.w.composing {
			t.Errorf("stale preedit: %+v", st)
		}
		value.Set("新")
		handler.Text("!")
		if st, _ := handler.TextState(); st.Text != "新!" || value.value != st.Text {
			t.Errorf("input ignored external write: %+v", st)
		}
	})
	noErrors(t, h)
}

func TestTextBindEdgeDragBeforeRebuild(t *testing.T) {
	var value Value[string]
	value.Set("abcdefghijklmnopq\n" + strings.Repeat("x\n", 40))
	root := newView(func(*Cx) Element { return TextArea("f", "").Bind(&value) })
	h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 140, ManualClock: true})
	defer h.Close()
	h.Focus("f")
	box := contentOf(h, "f")
	h.do(func() {
		w := h.w
		w.pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: box.X + 4, Y: box.Y + 4, Clicks: 2})
		w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: box.X + 4, Y: box.Y + box.Height + 50})
		if !w.autoScrolling() {
			t.Error("drag was not armed")
		}
		value.Set("短")
		w.scrollAreaSelection()
		ed := w.states["f"].edit
		if ed.text != "短" || ed.caret != len("短") || ed.hasSelection() || w.autoScrolling() {
			t.Errorf("stale drag: text=%q caret=%d anchor=%d", ed.text, ed.caret, ed.anchor)
		}
		w.pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary})
	})
	noErrors(t, h)
}

func TestTextPreeditExternalResetAndReadOnly(t *testing.T) {
	for _, kind := range []string{"field", "area"} {
		t.Run(kind, func(t *testing.T) {
			value, readOnly, changes := "ab", false, 0
			change := func(_ *Cx, s string) { value = s; changes++ }
			root := newView(func(*Cx) Element {
				var field Element = TextField("f", value).ReadOnly(readOnly).OnChange(change)
				if kind == "area" {
					field = TextArea("f", value).ReadOnly(readOnly).OnChange(change)
				}
				return Div().Column().Child(field).Child(TextField("other", ""))
			})
			h := headless(t, root)
			handler := (*platformHandler)(h.w)
			h.do(func() { h.w.plat = &fakeWindow{} })
			h.Focus("f")
			mark := func() {
				h.do(func() {
					handler.Preedit("拼", len("拼"))
					if !h.w.composing {
						t.Error("missing preedit")
					}
				})
			}
			cleared := func() {
				h.do(func() {
					if st, ok := handler.TextState(); !ok || st.Text != value || st.MarkStart != -1 || h.w.composing || h.w.preedit != "" {
						t.Errorf("composition survived change: %+v", st)
					}
				})
			}
			mark()
			update(h, root, func() { value = "cd" })
			cleared()
			mark()
			update(h, root, func() { readOnly = true })
			cleared()
			h.do(func() {
				handler.Preedit("拼", len("拼"))
				handler.Text("bad")
				handler.ReplaceText(0, 1, "bad")
			})
			must(t, h.Click("other"))
			if changes != 0 || value != "cd" {
				t.Fatalf("unexpected commit: value=%q changes=%d", value, changes)
			}
			update(h, root, func() { readOnly = false })
			h.Focus("f")
			cleared()
			mark()
			h.do(func() { handler.Text("好") })
			cleared()
			if value != "cd好" || changes != 1 {
				t.Fatalf("editable again: value=%q changes=%d", value, changes)
			}
			noErrors(t, h)
		})
	}
}
