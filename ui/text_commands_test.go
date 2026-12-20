package ui

import (
	"context"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func sendPlatformKey(h *Headless, pe platform.KeyEvent) bool {
	var handled bool
	h.do(func() { handled = h.w.key(pe) })
	return handled
}

func TestTextAreaAndEditorAcceptsTab(t *testing.T) {
	t.Run("default_moves_focus", func(t *testing.T) {
		val := "hi"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("area", val).OnChange(func(_ *Cx, s string) { val = s }),
				TextField("next", ""),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200, verifyIncremental: true})
		defer h.Close()
		h.Focus("root/area")
		must(t, h.Press("tab"))
		if h.Focused() != "root/next" || val != "hi" {
			t.Fatalf("focused=%q val=%q, want root/next and unchanged", h.Focused(), val)
		}
		must(t, h.Press("shift-tab"))
		if h.Focused() != "root/area" {
			t.Fatalf("focused=%q, want root/area", h.Focused())
		}
	})

	t.Run("indent_unindent_undo_and_completion_close", func(t *testing.T) {
		areaVal := "aa\nbb\ncc"
		changes := 0
		edVal := "foo"
		edChanges := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("area", areaVal).AcceptsTab(true).OnChange(func(_ *Cx, s string) {
					areaVal = s
					changes++
				}),
				Editor("ed", edVal).AcceptsTab(true).
					Complete(func(_ *Cx, r *CompletionRequest) {
						r.Show([]Completion{{Label: "foobar", From: 0, To: len(r.Text)}})
					}).
					OnChange(func(_ *Cx, s string) {
						edVal = s
						edChanges++
					}),
				TextField("after", ""),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 260, verifyIncremental: true})
		defer h.Close()

		// Caret insert tab and undo.
		h.Focus("root/area")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		must(t, h.Press("tab"))
		if areaVal != "\taa\nbb\ncc" || changes != 1 {
			t.Fatalf("single tab: val=%q changes=%d", areaVal, changes)
		}
		must(t, h.Press("mod-z"))
		if areaVal != "aa\nbb\ncc" {
			t.Fatalf("after undo: val=%q", areaVal)
		}

		// Multi-line selection ending at column 0 of line 2 indents line 1 only.
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = 0, len("aa\n")
		})
		must(t, h.Press("tab"))
		if areaVal != "\taa\nbb\ncc" {
			t.Fatalf("trailing col-0 selection indent: val=%q", areaVal)
		}
		// Shift-Tab removes leading tab; second Shift-Tab is a silent no-op.
		prevChanges := changes
		must(t, h.Press("shift-tab"))
		if areaVal != "aa\nbb\ncc" || changes != prevChanges+1 || h.Focused() != "root/area" {
			t.Fatalf("unindent: val=%q changes=%d focused=%q", areaVal, changes, h.Focused())
		}
		prevChanges = changes
		must(t, h.Press("shift-tab"))
		if areaVal != "aa\nbb\ncc" || changes != prevChanges || h.Focused() != "root/area" {
			t.Fatalf("noop unindent: val=%q changes=%d focused=%q", areaVal, changes, h.Focused())
		}

		// Multi-line selection covering two lines indents and unindents in one undo step each.
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = 1, len("aa\nb")
		})
		must(t, h.Press("tab"))
		if areaVal != "\taa\n\tbb\ncc" {
			t.Fatalf("multi-line indent: val=%q", areaVal)
		}
		must(t, h.Press("mod-z"))
		if areaVal != "aa\nbb\ncc" {
			t.Fatalf("multi-line undo: val=%q", areaVal)
		}
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = 1, len("aa\nb")
		})
		must(t, h.Press("tab"))
		must(t, h.Press("shift-tab"))
		if areaVal != "aa\nbb\ncc" {
			t.Fatalf("multi-line unindent: val=%q", areaVal)
		}

		// Reverse multi-line selection preserves direction (anchor > caret) across Tab and Shift-Tab.
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = len("aa\nb"), 1
		})
		must(t, h.Press("tab"))
		if areaVal != "\taa\n\tbb\ncc" {
			t.Fatalf("reverse multi-line indent: val=%q", areaVal)
		}
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			if ed.anchor <= ed.caret {
				t.Fatalf("reverse indent lost direction: anchor=%d caret=%d", ed.anchor, ed.caret)
			}
		})
		must(t, h.Press("shift-tab"))
		if areaVal != "aa\nbb\ncc" {
			t.Fatalf("reverse multi-line unindent: val=%q", areaVal)
		}
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			if ed.anchor <= ed.caret {
				t.Fatalf("reverse unindent lost direction: anchor=%d caret=%d", ed.anchor, ed.caret)
			}
		})

		// CRLF trailing col-0 selection indents and unindents line 1 only.
		update(h, root, func() { areaVal = "aa\r\nbb\r\ncc" })
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = 0, len("aa\r\n")
		})
		must(t, h.Press("tab"))
		if areaVal != "\taa\r\nbb\r\ncc" {
			t.Fatalf("CRLF trailing col-0 indent: val=%q", areaVal)
		}
		must(t, h.Press("shift-tab"))
		if areaVal != "aa\r\nbb\r\ncc" {
			t.Fatalf("CRLF trailing col-0 unindent: val=%q", areaVal)
		}

		// Editor Tab closes open completion popup.
		h.Focus("root/ed")
		h.do(func() {
			n := h.w.focusedNode()
			if st := h.w.states[n.id]; st == nil || st.edit == nil || !st.edit.cmp.open {
				t.Fatalf("expected completion list open on focus")
			}
		})
		must(t, h.Press("tab"))
		if edVal != "foo\t" || edChanges != 1 {
			t.Fatalf("editor tab: val=%q changes=%d", edVal, edChanges)
		}
		h.do(func() {
			n := h.w.focusedNode()
			if st := h.w.states[n.id]; st != nil && st.edit != nil && st.edit.cmp.open {
				t.Fatal("completion list stayed open after Tab indent")
			}
		})
	})

	t.Run("escape_chords_readonly_and_grid_priority", func(t *testing.T) {
		val := "text"
		outerHit := 0
		intercept := true
		bindHit := 0
		nextTab := NewAction("test.next-tab", Mutate)
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if intercept && e.Key == KeyTab && e.Mods == ModCtrl {
						outerHit++
						return true
					}
					return false
				}).
				On(nextTab.Handle(func(*Cx) error {
					bindHit++
					return nil
				})).
				Child(
					TextArea("area", val).AcceptsTab(true).OnChange(func(_ *Cx, s string) { val = s }),
					TextArea("ro", "readonly").AcceptsTab(true).ReadOnly(true),
					TextField("after", ""),
				)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
		defer h.Close()

		// Outer OnKeyDown sees Ctrl+Tab before fallback focus escape.
		h.Focus("root/area")
		must(t, h.Press("ctrl-tab"))
		if outerHit != 1 || h.Focused() != "root/area" {
			t.Fatalf("OnKeyDown Ctrl+Tab: outerHit=%d focused=%q", outerHit, h.Focused())
		}
		// Unhandled Ctrl+Tab falls through to app bindings.
		intercept = false
		h.Run(func(a *App) { must(t, a.BindKeys(Key("ctrl-tab", nextTab))) })
		must(t, h.Press("ctrl-tab"))
		if bindHit != 1 || h.Focused() != "root/area" {
			t.Fatalf("app binding Ctrl+Tab: bindHit=%d focused=%q", bindHit, h.Focused())
		}
		// When neither consumes Ctrl+Tab/Ctrl+Shift+Tab, focus escapes.
		h.app.bindings = nil
		must(t, h.Press("ctrl-tab"))
		if h.Focused() != "root/ro" {
			t.Fatalf("Ctrl+Tab escape: focused=%q, want root/ro", h.Focused())
		}
		must(t, h.Press("ctrl-shift-tab"))
		if h.Focused() != "root/area" {
			t.Fatalf("Ctrl+Shift+Tab escape: focused=%q, want root/area", h.Focused())
		}
		// ReadOnly area with AcceptsTab(true) moves focus instead of modifying text.
		h.Focus("root/ro")
		must(t, h.Press("tab"))
		if h.Focused() != "root/after" {
			t.Fatalf("readonly AcceptsTab: focused=%q, want root/after", h.Focused())
		}
		// Non-editor composition guard ignores editKey while composing.
		h.Focus("root/area")
		h.do(func() { h.w.preeditInput("ni", 2) })
		handled := sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "a", Mods: platform.ModCmd})
		if handled {
			t.Fatal("non-editor field handled ModCmd+A during active composition")
		}
		h.do(func() { h.w.preeditInput("", 0) })
	})

	t.Run("grid_cell_keeps_tab_priority", func(t *testing.T) {
		val := "cell"
		root := newView(func(*Cx) Element {
			return GridView("grid", gridTestModel([]string{"item"}), func(_ *Cx, _ string, _ int) Element {
				return Div().ID("cell").Child(
					TextArea("area", val).AcceptsTab(true).OnChange(func(_ *Cx, s string) { val = s }),
				)
			}).Width(220).Height(140).CellSize(180, 80)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		var areaID string
		h.do(func() {
			var walk func(n *node)
			walk = func(n *node) {
				if n == nil || areaID != "" {
					return
				}
				if n.tf != nil && n.tf.multiline {
					areaID = n.id
					return
				}
				for _, c := range n.children {
					walk(c)
				}
			}
			walk(h.w.presented.root)
		})
		if areaID == "" {
			t.Fatal("missing TextArea inside GridView cell")
		}
		h.Focus(areaID)
		must(t, h.Press("tab"))
		if val != "cell" {
			t.Fatalf("grid cell Tab modified TextArea: val=%q", val)
		}
	})
}

func TestTextEmacsCommandsAndKillBuffer(t *testing.T) {
	t.Run("single_line_cmd_delete_and_ctrl_k", func(t *testing.T) {
		val := "hello world"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextField("f", val).Width(200).OnChange(func(_ *Cx, s string) { val = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 120, verifyIncremental: true})
		defer h.Close()
		h.Focus("root/f")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(5, false) })
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "delete", Mods: platform.ModCmd})
		if val != "hello" {
			t.Fatalf("Cmd+Delete got %q, want %q", val, "hello")
		}
		must(t, h.Press("mod-z"))
		if val != "hello world" {
			t.Fatalf("undo Cmd+Delete got %q", val)
		}
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(6, false) })
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "backspace", Mods: platform.ModCmd})
		if val != "world" {
			t.Fatalf("Cmd+Backspace got %q, want %q", val, "world")
		}
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(2, false) })
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "delete", Mods: platform.ModCmd, Command: platform.EditCommandKillToParagraphEnd})
		if val != "wo" {
			t.Fatalf("single-line kill got %q, want %q", val, "wo")
		}
		if h.app.kill.buf != "rld" {
			t.Fatalf("kill.buf=%q, want %q", h.app.kill.buf, "rld")
		}
	})

	t.Run("kill_buffer_append_interrupts_secure_and_clipboard_isolation", func(t *testing.T) {
		aVal, bVal, secVal, roVal := "ab\ncd\nef", "", "secret", "locked"
		bChanges := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("a", aVal).Width(200).OnChange(func(_ *Cx, s string) { aVal = s }),
				TextField("b", bVal).Width(200).OnChange(func(_ *Cx, s string) { bVal = s; bChanges++ }),
				TextField("sec", secVal).Secure().Width(200).OnChange(func(_ *Cx, s string) { secVal = s }),
				TextField("ro", roVal).ReadOnly(true).Width(200).OnChange(func(_ *Cx, s string) { roVal = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 300, verifyIncremental: true})
		defer h.Close()
		h.app.writeClipboardText("CLIPBOARD")

		h.Focus("root/a")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		kill := platform.KeyEvent{Down: true, Key: "delete", Mods: platform.ModCmd, Command: platform.EditCommandKillToParagraphEnd}
		yank := platform.KeyEvent{Down: true, Key: "y", Mods: platform.ModCtrl, Command: platform.EditCommandYank}

		// Three consecutive kills accumulate "ab\ncd".
		sendPlatformKey(h, kill)
		sendPlatformKey(h, kill)
		sendPlatformKey(h, kill)
		if aVal != "\nef" || h.app.kill.buf != "ab\ncd" {
			t.Fatalf("consecutive kills: val=%q kill.buf=%q", aVal, h.app.kill.buf)
		}
		if clip, ok := h.app.readClipboard(); !ok || clip != "CLIPBOARD" {
			t.Fatalf("kill polluted clipboard: %q (ok=%v)", clip, ok)
		}

		// Cross-field yank sanitizes newline for single-line field, and focus switch breaks appending.
		h.Focus("root/b")
		sendPlatformKey(h, yank)
		if bVal != "ab cd" {
			t.Fatalf("single-line yank=%q, want %q", bVal, "ab cd")
		}

		// Focus switch, deactivate, pointer click, and real undo each cause the next kill to overwrite.
		h.Focus("root/a")
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after focus switch appended: kill.buf=%q, want %q", h.app.kill.buf, "\n")
		}
		h.do(func() { h.w.setActive(false) })
		h.do(func() { h.w.setActive(true) })
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "ef" {
			t.Fatalf("kill after deactivate appended: kill.buf=%q, want %q", h.app.kill.buf, "ef")
		}

		update(h, root, func() { aVal = "one\ntwo" })
		h.Focus("root/a")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, kill)
		h.do(func() {
			n := h.w.focusedNode()
			b := n.contentBox()
			h.w.fieldPointer(n, Point{X: b.X + 2, Y: b.Y + 2}, false)
		})
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after fieldPointer appended: kill.buf=%q, want %q", h.app.kill.buf, "\n")
		}

		// Real mod-z undo breaks appending; yank with identical selected text skips undo/OnChange.
		update(h, root, func() { aVal = "xy\nzz" })
		h.Focus("root/a")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, kill)
		if aVal != "\nzz" || h.app.kill.buf != "xy" {
			t.Fatalf("expected kill before undo: aVal=%q kill.buf=%q", aVal, h.app.kill.buf)
		}
		must(t, h.Press("mod-z"))
		if aVal != "xy\nzz" {
			t.Fatalf("mod-z undo failed: aVal=%q", aVal)
		}
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "xy" {
			t.Fatalf("kill after undo appended: kill.buf=%q, want %q", h.app.kill.buf, "xy")
		}
		update(h, root, func() { bVal = "ab cd" })
		bChanges = 0
		h.Focus("root/b")
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = 0, len(ed.text)
		})
		h.app.kill.buf = "ab cd"
		var bUndoBefore int
		h.do(func() { bUndoBefore = len(h.w.fieldEdit(h.w.focusedNode()).undo) })
		sendPlatformKey(h, yank)
		h.do(func() {
			if got := len(h.w.fieldEdit(h.w.focusedNode()).undo); got != bUndoBefore || bChanges != 0 {
				t.Fatalf("identical yank pushed undo or fired OnChange: undo %d->%d changes=%d", bUndoBefore, got, bChanges)
			}
		})

		// Secure field kill removes text without writing kill.buf and breaks appending.
		prevKill := h.app.kill.buf
		h.Focus("root/sec")
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.anchor, ed.caret = 0, len(ed.text)
		})
		sendPlatformKey(h, kill)
		if secVal != "" || h.app.kill.buf != prevKill || h.app.kill.win != nil {
			t.Fatalf("secure kill leaked or kept token: secVal=%q kill.buf=%q (want %q) win=%v",
				secVal, h.app.kill.buf, prevKill, h.app.kill.win)
		}

		// ReadOnly field blocks editing EditCommands.
		h.Focus("root/ro")
		for _, cmd := range []platform.EditCommand{
			platform.EditCommandKillToParagraphEnd,
			platform.EditCommandYank,
			platform.EditCommandTranspose,
			platform.EditCommandOpenLine,
		} {
			if sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "k", Mods: platform.ModCtrl, Command: cmd}) {
				t.Fatalf("readonly field consumed editing command %d", cmd)
			}
		}
		if roVal != "locked" {
			t.Fatalf("readonly field modified: %q", roVal)
		}
	})

	t.Run("paragraph_vs_visual_line_transpose_open_line_center_and_page", func(t *testing.T) {
		wrapped := "one two three four five six seven eight nine ten\nsecond line here\n" + strings.Repeat("row content line\n", 18)
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("area", wrapped).Width(140).Height(90).OnChange(func(_ *Cx, s string) { wrapped = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 200, verifyIncremental: true})
		defer h.Close()
		h.Focus("root/area")

		// Visual line (ModCmd+Left) differs from hard paragraph start on wrapped text.
		paraEnd := strings.IndexByte(wrapped, '\n')
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(paraEnd-2, false) })
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "left", Mods: platform.ModCmd})
		var visualStart int
		h.do(func() { visualStart = h.w.fieldEdit(h.w.focusedNode()).caret })
		if visualStart == 0 {
			t.Fatalf("expected wrapped line visual start > 0, got %d", visualStart)
		}
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "left", Mods: platform.ModCmd, Command: platform.EditCommandParagraphStart})
		h.do(func() {
			if got := h.w.fieldEdit(h.w.focusedNode()).caret; got != 0 {
				t.Fatalf("ParagraphStart caret=%d, want 0", got)
			}
		})
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "right", Mods: platform.ModCmd | platform.ModShift, Command: platform.EditCommandParagraphEndSelect})
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			if ed.anchor != 0 || ed.caret != paraEnd {
				t.Fatalf("ParagraphEndSelect = (%d,%d), want (0,%d)", ed.anchor, ed.caret, paraEnd)
			}
		})

		// Transpose preserves UTF-8, combining marks, and ZWJ emoji clusters.
		cases := []struct {
			name, in, want string
			caret          int
			wantCaret      int
		}{
			{"ascii_mid", "abc", "bac", 1, 2},
			{"ascii_end", "abc", "acb", 3, 3},
			{"paragraph_end", "ab\ncd", "ba\ncd", 2, 2},
			{"paragraph_start", "ab\ncd", "ab\ncd", 3, 3},
			{"too_short", "a\nb", "a\nb", 1, 1},
			{"combining_mark", "e\u0301a", "ae\u0301", len("e\u0301"), len("e\u0301a")},
			{"zwj_emoji_end", "a👩‍👩‍👧‍👦", "👩‍👩‍👧‍👦a", len("a👩‍👩‍👧‍👦"), len("a👩‍👩‍👧‍👦")},
			{"regional_indicator_merge", "🇺a🇸", "a🇺🇸", len("🇺"), len("a🇺🇸")},
			{"cjk_mid", "你好吗", "好你吗", len("你"), len("你好")},
			{"crlf_paragraph_end", "ab\r\ncd", "ba\r\ncd", 2, 2},
		}
		for _, tc := range cases {
			t.Run("transpose/"+tc.name, func(t *testing.T) {
				update(h, root, func() { wrapped = tc.in })
				h.do(func() {
					ed := h.w.fieldEdit(h.w.focusedNode())
					ed.move(tc.caret, false)
				})
				sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "t", Mods: platform.ModCtrl, Command: platform.EditCommandTranspose})
				h.do(func() {
					ed := h.w.fieldEdit(h.w.focusedNode())
					if ed.text != tc.want || ed.caret != tc.wantCaret || ed.anchor != tc.wantCaret {
						t.Fatalf("got (%q,%d,%d), want (%q,%d,%d)", ed.text, ed.caret, ed.anchor, tc.want, tc.wantCaret, tc.wantCaret)
					}
				})
			})
		}

		// OpenLine inserts '\n' without advancing caret/anchor.
		update(h, root, func() { wrapped = "hello world" })
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.move(5, false)
		})
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "o", Mods: platform.ModCtrl, Command: platform.EditCommandOpenLine})
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			if ed.text != "hello\n world" || ed.caret != 5 || ed.anchor != 5 {
				t.Fatalf("OpenLine got (%q,%d,%d), want (%q,5,5)", ed.text, ed.caret, ed.anchor, "hello\n world")
			}
		})

		// CRLF Ctrl-E stops before '\r' and consecutive Ctrl-K deletes the full "\r\n".
		update(h, root, func() { wrapped = "ab\r\ncd\r\nef" })
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "e", Mods: platform.ModCtrl, Command: platform.EditCommandParagraphEnd})
		h.do(func() {
			if got := h.w.fieldEdit(h.w.focusedNode()).caret; got != 2 {
				t.Fatalf("CRLF ParagraphEnd caret=%d, want 2", got)
			}
		})
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		killCmd := platform.KeyEvent{Down: true, Key: "k", Mods: platform.ModCtrl, Command: platform.EditCommandKillToParagraphEnd}
		sendPlatformKey(h, killCmd)
		sendPlatformKey(h, killCmd)
		if wrapped != "cd\r\nef" || h.app.kill.buf != "ab\r\n" {
			t.Fatalf("CRLF kills: val=%q kill.buf=%q", wrapped, h.app.kill.buf)
		}

		// Bare PageDown scrolls without moving caret on macOS, while EditCommandPageDownMove moves caret.
		long := strings.Repeat("0123456789\n", 40)
		update(h, root, func() { wrapped = long })
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		origMac := macTextKeys
		macTextKeys = true
		defer func() { macTextKeys = origMac }()
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "pagedown"})
		h.do(func() {
			n := h.w.presented.byID.get("root/area")
			ed := h.w.fieldEdit(n)
			if ed.caret != 0 || n.scroll.Y <= 0 {
				t.Fatalf("macOS bare PageDown: caret=%d scroll.Y=%v, want caret=0 and scroll.Y>0", ed.caret, n.scroll.Y)
			}
		})
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "pagedown", Command: platform.EditCommandPageDownMove})
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			if ed.caret <= 0 {
				t.Fatalf("PageDownMove did not advance caret: %d", ed.caret)
			}
		})
		// Move near middle and verify CenterSelection places caret line near viewport center.
		mid := len(long) / 2
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.move(mid, false)
			h.w.markDirty()
		})
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "l", Mods: platform.ModCtrl, Command: platform.EditCommandCenterSelection})
		h.do(func() {
			n := h.w.presented.byID.get("root/area")
			ed := h.w.fieldEdit(n)
			b := &builder{w: h.w, th: h.w.app.theme, fonts: h.w.app.fonts, scale: h.w.scale}
			top, lh := b.areaCaretLine(n, ed)
			vp := n.viewport(h.w.scale).Height
			center := top + lh/2 - n.scroll.Y
			if center < vp*0.3 || center > vp*0.7 {
				t.Fatalf("CenterSelection caret center=%.1f not near viewport middle %.1f (scroll=%.1f)", center, vp/2, n.scroll.Y)
			}
		})
	})

	t.Run("vertical_goal_x_preserved_across_empty_line", func(t *testing.T) {
		doc := "abcdefghij\n\nabcdefghij\n"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("area", doc).Width(240).Height(120).OnChange(func(_ *Cx, s string) { doc = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()
		h.Focus("root/area")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(6, false) })
		must(t, h.Press("down"))
		must(t, h.Press("down"))
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			want := len("abcdefghij\n\n") + 6
			if ed.caret != want {
				t.Fatalf("after crossing empty line caret=%d, want %d", ed.caret, want)
			}
		})
	})

	t.Run("resolve_edit_command_and_non_mac_protection", func(t *testing.T) {
		orig := macTextKeys
		defer func() { macTextKeys = orig }()

		macTextKeys = true
		if got := resolveEditCommand(KeyEvent{Key: "k", Mods: ModCtrl}, platform.EditCommandNone); got != platform.EditCommandKillToParagraphEnd {
			t.Fatalf("mac Ctrl-K resolved to %d, want KillToParagraphEnd", got)
		}
		if got := resolveEditCommand(KeyEvent{Key: "v", Mods: ModCtrl | ModShift}, platform.EditCommandNone); got != platform.EditCommandPageDownSelect {
			t.Fatalf("mac Ctrl-Shift-V resolved to %d, want PageDownSelect", got)
		}

		macTextKeys = false
		if got := resolveEditCommand(KeyEvent{Key: "a", Mods: ModCtrl}, platform.EditCommandNone); got != platform.EditCommandNone {
			t.Fatalf("non-mac Ctrl-A intercepted: %d", got)
		}
		if got := resolveEditCommand(KeyEvent{Key: "y", Mods: ModCtrl}, platform.EditCommandNone); got != platform.EditCommandNone {
			t.Fatalf("non-mac Ctrl-Y intercepted: %d", got)
		}
	})

	t.Run("kill_does_not_retrigger_editor_completion", func(t *testing.T) {
		val := "foo bar"
		triggers := []CompletionTrigger{}
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Editor("ed", val).Width(200).
					Complete(func(_ *Cx, r *CompletionRequest) {
						triggers = append(triggers, r.Trigger)
						r.Show([]Completion{{Label: "foobar", From: 0, To: len(r.Text)}})
					}).
					OnChange(func(_ *Cx, s string) { val = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 180})
		defer h.Close()
		h.Focus("root/ed")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(3, false) })
		triggers = nil
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "delete", Mods: platform.ModCmd, Command: platform.EditCommandKillToParagraphEnd})
		if val != "foo" {
			t.Fatalf("kill got %q, want %q", val, "foo")
		}
		if len(triggers) != 0 {
			t.Fatalf("kill unexpectedly triggered completion: %v", triggers)
		}
		h.do(func() {
			n := h.w.focusedNode()
			if st := h.w.states[n.id]; st != nil && st.edit != nil && st.edit.cmp.open {
				t.Fatal("completion list stayed open after kill")
			}
		})
	})

	t.Run("struct_size_guards", func(t *testing.T) {
		if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
			t.Skip("size guard targets normal 64-bit builds")
		}
		if got := unsafe.Sizeof(editorSpec{}); got != 40 {
			t.Fatalf("editorSpec size = %d, want 40 (maxRows hoisted to textFieldSpec)", got)
		}
		if got := unsafe.Sizeof(EditorElement{}); got != 672 {
			t.Fatalf("EditorElement size = %d, want 672 (zero growth)", got)
		}
		t.Logf("sizes: editorSpec=%d textFieldSpec=%d EditorElement=%d TextAreaElement=%d",
			unsafe.Sizeof(editorSpec{}), unsafe.Sizeof(textFieldSpec{}),
			unsafe.Sizeof(EditorElement{}), unsafe.Sizeof(TextAreaElement{}))
	})
}

func TestEditorReadOnlyGuards(t *testing.T) {
	val := "alpha beta"
	readOnly := false
	keyDownSeen := 0
	submitted := 0
	completeCalls := 0
	asyncDone := make(chan struct{})
	releaseAsync := make(chan struct{})

	pasteHits := 0
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Editor("ed", val).
				Width(220).
				Rows(2).
				SubmitOnEnter().
				ReadOnly(readOnly).
				OnPaste(func(*Cx, DataFormat) bool {
					pasteHits++
					return true
				}).
				Decorations(func(s string) []Decoration {
					if len(s) >= 5 {
						return []Decoration{Decorate(0, 5).Bold()}
					}
					return nil
				}).
				Complete(func(_ *Cx, r *CompletionRequest) {
					completeCalls++
					r.Go(func(ctx context.Context) []Completion {
						select {
						case <-releaseAsync:
						case <-ctx.Done():
							close(asyncDone)
							return nil
						}
						return []Completion{{Label: "alphabet", From: 0, To: 5}}
					})
				}).
				OnKeyDown(func(_ *Cx, e KeyEvent) bool {
					if e.Key == KeySpace && e.Mods == ModCtrl {
						keyDownSeen++
						return true
					}
					return false
				}).
				OnSubmit(func(*Cx) { submitted++ }).
				OnChange(func(_ *Cx, s string) { val = s }),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220})
	defer h.Close()

	// Start an async completion request while editable, then toggle ReadOnly(true).
	h.Focus("root/ed")
	if completeCalls != 1 {
		t.Fatalf("completeCalls=%d, want 1", completeCalls)
	}
	update(h, root, func() { readOnly = true })
	select {
	case <-asyncDone:
	case <-time.After(2 * time.Second):
		t.Fatal("async completion task was not cancelled when switching Editor to ReadOnly")
	}
	close(releaseAsync)
	noErrors(t, h)

	// Ctrl-Space must not trigger completion or swallow key before OnKeyDown.
	must(t, h.Press("ctrl-space"))
	if completeCalls != 1 || keyDownSeen != 1 {
		t.Fatalf("readonly Ctrl-Space: completeCalls=%d keyDownSeen=%d, want 1/1", completeCalls, keyDownSeen)
	}
	// Shift-Enter must not insert newline; Enter still submits.
	must(t, h.Press("shift-enter"))
	if val != "alpha beta" {
		t.Fatalf("readonly Shift-Enter modified text: %q", val)
	}
	must(t, h.Press("enter"))
	if submitted != 1 {
		t.Fatalf("readonly Enter submit count=%d, want 1", submitted)
	}
	// Select all and copy still work while paste and OnPaste are blocked and decorations remain intact.
	h.app.writeClipboardText("PASTED")
	must(t, h.Press("mod-v"))
	if pasteHits != 0 || val != "alpha beta" {
		t.Fatalf("readonly paste not blocked: pasteHits=%d val=%q", pasteHits, val)
	}
	must(t, h.Press("mod-a"))
	must(t, h.Press("mod-c"))
	if clip, ok := h.app.readClipboard(); !ok || clip != "alpha beta" {
		t.Fatalf("readonly copy got %q (ok=%v)", clip, ok)
	}
	h.do(func() {
		n := h.w.presented.byID.get("root/ed")
		if decos := h.w.editorDecorations(n, val); len(decos) == 0 {
			t.Fatal("readonly Editor lost decorations")
		}
	})
}

func TestTextAreaMaxRowsAutoGrowth(t *testing.T) {
	val := "one"
	maxRows := 3
	fixedH := float32(0)
	root := newView(func(*Cx) Element {
		area := TextArea("area", val).Width(160).Rows(1).MaxRows(maxRows).OnChange(func(_ *Cx, s string) { val = s })
		if fixedH > 0 {
			area.Height(fixedH)
		}
		return Div().ID("root").Column().AlignItems(Start).Child(area)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 260, Height: 260, verifyIncremental: true})
	defer h.Close()

	height := func() float32 { return h.Find("root/area").Bounds[3] }
	h1 := height()

	update(h, root, func() { val = "one\ntwo" })
	h2 := height()
	if !(h2 > h1) {
		t.Fatalf("expected auto-growth from 1 to 2 rows: %.1f -> %.1f", h1, h2)
	}

	update(h, root, func() { val = "1\n2\n3\n4\n5\n6" })
	h3 := height()
	if !(h3 > h2) {
		t.Fatalf("expected auto-growth to MaxRows(3): %.1f -> %.1f", h2, h3)
	}
	h.do(func() {
		if n := h.w.presented.byID.get("root/area"); n.scrollMax.Y <= 0 {
			t.Fatalf("expected vertical scroll range past MaxRows(3), got %v", n.scrollMax.Y)
		}
	})

	update(h, root, func() { val = "one" })
	if got := height(); got != h1 {
		t.Fatalf("expected shrink back to Rows(1): %.1f, want %.1f", got, h1)
	}

	// MaxRows <= Rows disables auto-growth.
	update(h, root, func() { maxRows = 1; val = "1\n2\n3\n4" })
	if got := height(); got != h1 {
		t.Fatalf("expected disabled auto-growth height %.1f, got %.1f", h1, got)
	}

	// Explicit fixed Height skips row measurement and clears cached rows.
	update(h, root, func() { maxRows = 4; fixedH = 88 })
	if got := height(); got != 88 {
		t.Fatalf("fixed Height got %.1f, want 88", got)
	}
	h.do(func() {
		if st := h.w.states["root/area"]; st != nil && st.area != nil && st.area.rowsValid {
			t.Fatal("explicit fixed Height should not retain cached auto-growth rows")
		}
	})
}

func TestEditorReadOnlyPostCommitFocusCompleteSuppressed(t *testing.T) {
	run := func(t *testing.T, switchReadOnly bool, wantCalls int) {
		t.Helper()
		readOnly := false
		completeCalls := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextField("prev", "x"),
				Editor("ed", "alpha").
					ReadOnly(readOnly).
					Complete(func(_ *Cx, r *CompletionRequest) {
						completeCalls++
						r.Show([]Completion{{Label: "alphabet", From: 0, To: len(r.Text)}})
					}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 180})
		defer h.Close()

		h.Focus("root/prev")
		// Queue postCommitEditorComplete while the presented frame still has
		// readOnly=false; the next frame commits before drainPostCommit runs.
		h.do(func() {
			if n := h.w.presented.byID.get("root/ed"); n == nil || n.tf.readOnly {
				t.Fatalf("expected initial frame with readOnly=false, got %v", n)
			}
			if !h.w.setFocusCore("root/ed", true, false) {
				t.Fatal("setFocusCore failed")
			}
			if len(h.w.postCommit) == 0 || h.w.postCommit[len(h.w.postCommit)-1].kind != postCommitEditorComplete {
				t.Fatalf("expected queued postCommitEditorComplete, got %+v", h.w.postCommit)
			}
			if switchReadOnly {
				readOnly = true
			}
			h.w.invalidateBy(root, causeEvent, "test")
		})
		h.do(func() {
			if n := h.w.presented.byID.get("root/ed"); n == nil || n.tf.readOnly != switchReadOnly {
				t.Fatalf("expected committed frame with readOnly=%v, got %v", switchReadOnly, n)
			}
			if len(h.w.postCommit) != 0 {
				t.Fatalf("expected postCommit drained after commit, got %+v", h.w.postCommit)
			}
		})
		noErrors(t, h)
		if completeCalls != wantCalls {
			t.Fatalf("post-commit focus completion calls=%d, want %d", completeCalls, wantCalls)
		}
	}
	t.Run("editable_fires", func(t *testing.T) { run(t, false, 1) })
	t.Run("switched_readonly_suppressed", func(t *testing.T) { run(t, true, 0) })
}

func TestTextKillBufferSourceResetAndOpenLineCR(t *testing.T) {
	kill := platform.KeyEvent{Down: true, Key: "k", Mods: platform.ModCtrl, Command: platform.EditCommandKillToParagraphEnd}

	t.Run("bare_modifier_keys_preserve_consecutive_kills", func(t *testing.T) {
		val := "aa\nbb\ncc"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("a", val).Width(200).OnChange(func(_ *Cx, s string) { val = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 180})
		defer h.Close()

		h.Focus("root/a")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, kill)
		// Simulate macOS flagsChanged bare modifier presses between consecutive kills.
		for _, modKey := range []string{"ctrl", "shift", "alt", "cmd", "capslock", "fn"} {
			sendPlatformKey(h, platform.KeyEvent{Down: true, Key: modKey, Mods: platform.ModCtrl})
		}
		sendPlatformKey(h, kill)
		sendPlatformKey(h, kill)
		if val != "\ncc" || h.app.kill.buf != "aa\nbb" {
			t.Fatalf("consecutive kills interrupted by modifiers: val=%q buf=%q", val, h.app.kill.buf)
		}
	})

	t.Run("unrelated_field_window_and_verify_do_not_interrupt_kills", func(t *testing.T) {
		val, side := "aa\nbb\ncc", "old"
		num := 1.0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("a", val).Width(200).OnChange(func(_ *Cx, s string) { val = s }),
				TextField("side", side).Width(160).OnChange(func(_ *Cx, s string) { side = s }),
				NumberField("num", num).Width(160).OnChange(func(_ *Cx, v float64) { num = v }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 220, verifyIncremental: true})
		defer h.Close()

		root2 := newView(func(*Cx) Element {
			return Div().ID("w2").Column().Child(TextField("x", ""), TextField("y", ""))
		})
		var w2 *Window
		h.Run(func(a *App) { w2 = a.OpenWindow(WindowOptions{Hidden: true, Width: 200, Height: 120}, root2) })
		defer w2.Close()

		h.Focus("root/a")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "aa" {
			t.Fatalf("initial kill buf=%q, want %q", h.app.kill.buf, "aa")
		}

		// Non-focused sibling reconcileEdit, NumberField external reset, verifying() replay,
		// and sibling window setFocusID / retireHide must leave W1's kill chain intact.
		update(h, root, func() { side = "new"; num = 42 })
		h.do(func() {
			if n := h.w.presented.byID.get("root/side"); n != nil {
				_ = h.w.fieldEdit(n)
			}
			if n := h.w.presented.byID.get("root/num"); n != nil {
				_ = h.w.fieldEdit(n)
			}
			w2.rt.setFocusID("w2/y")
			_ = w2.rt.retireAllInternal(retireHide)
			seqBefore := h.w.killSeq
			h.w.verify = &verifyPass{replaying: true}
			h.w.bumpKillSeq()
			h.w.verify = nil
			if h.w.killSeq != seqBefore {
				t.Fatalf("verifying() mutated killSeq: %d -> %d", seqBefore, h.w.killSeq)
			}
		})
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "aa\n" {
			t.Fatalf("unrelated updates interrupted kill chain: buf=%q, want %q", h.app.kill.buf, "aa\n")
		}
	})

	t.Run("completion_search_clear_ime_submit_wall_and_click_interrupt_kills", func(t *testing.T) {
		val, query := "first\nsecond\nthird", "abc"
		submitted := 0
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Editor("ed", val).Width(200).SubmitOnEnter().
					Complete(func(_ *Cx, r *CompletionRequest) {
						r.Show([]Completion{{Label: "one", From: 0, To: 0}, {Label: "two", From: 0, To: 0}})
					}).
					OnSubmit(func(*Cx) { submitted++ }).
					OnChange(func(_ *Cx, s string) { val = s }),
				SearchField("q", query).Width(160).OnChange(func(_ *Cx, s string) { query = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 240})
		defer h.Close()

		resetDoc := func() {
			update(h, root, func() { val = "first\nsecond\nthird" })
			h.Focus("root/ed")
			h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		}

		// SubmitOnEnter breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		must(t, h.Press("enter"))
		if submitted != 1 {
			t.Fatalf("expected submit, got %d", submitted)
		}
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after SubmitOnEnter appended: buf=%q", h.app.kill.buf)
		}

		// Completion list navigation breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		must(t, h.Press("ctrl-space"))
		must(t, h.Press("down"))
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after completion navigation appended: buf=%q", h.app.kill.buf)
		}

		// Left arrow hitting start wall breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		must(t, h.Press("left"))
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after wall arrow appended: buf=%q", h.app.kill.buf)
		}

		// In-place pointer click breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		var px, py float32
		h.do(func() {
			b := h.w.presented.byID.get("root/ed").contentBox()
			px, py = b.X, b.Y
		})
		h.ClickAt(px+2, py+2)
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after in-place click appended: buf=%q", h.app.kill.buf)
		}

		// IME preedit cancelled with Escape breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		h.do(func() { h.w.preeditInput("ni", 2) })
		must(t, h.Press("escape"))
		h.do(func() { h.w.preeditInput("", 0) })
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after IME preedit cancel appended: buf=%q", h.app.kill.buf)
		}

		// SearchField clear button click breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		must(t, h.Click("root/q/clear"))
		h.Focus("root/ed")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after SearchField clear appended: buf=%q", h.app.kill.buf)
		}
	})

	t.Run("controlled_rejection_rolls_back_and_breaks_append", func(t *testing.T) {
		syncVal := "line1\nline2"
		asyncVal := "first\nsecond"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("sync", syncVal).Width(200),
				TextArea("async", asyncVal).Width(200).OnChange(func(cx *Cx, _ string) {
					cx.Notify()
				}),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 220})
		defer h.Close()

		// Synchronous rejection restores text and undo stack, and bumps textRevision so the next kill overwrites.
		h.Focus("root/sync")
		var syncRevBefore uint64
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.move(0, false)
			syncRevBefore = ed.textRevision
		})
		sendPlatformKey(h, kill)
		var syncRevAfter uint64
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			syncRevAfter = ed.textRevision
			if ed.text != "line1\nline2" || len(ed.undo) != 0 {
				t.Fatalf("sync rejection did not restore: text=%q undo=%d", ed.text, len(ed.undo))
			}
			if syncRevAfter <= syncRevBefore {
				t.Fatalf("sync rejection did not advance textRevision: %d -> %d", syncRevBefore, syncRevAfter)
			}
		})
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "line1" {
			t.Fatalf("kill after sync rejection appended: buf=%q, want %q", h.app.kill.buf, "line1")
		}

		// Cross-frame controlled rejection restores text and undo stack, and breaks appending.
		h.Focus("root/async")
		var asyncRevBefore uint64
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			ed.move(0, false)
			asyncRevBefore = ed.textRevision
		})
		sendPlatformKey(h, kill)
		var asyncRevAfter uint64
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			asyncRevAfter = ed.textRevision
			if ed.text != "first\nsecond" || len(ed.undo) != 0 || asyncVal != "first\nsecond" {
				t.Fatalf("async rejection did not restore: val=%q text=%q undo=%d", asyncVal, ed.text, len(ed.undo))
			}
			if asyncRevAfter <= asyncRevBefore {
				t.Fatalf("async rejection did not advance textRevision: %d -> %d", asyncRevBefore, asyncRevAfter)
			}
		})
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "first" {
			t.Fatalf("kill after async rejection appended: buf=%q, want %q", h.app.kill.buf, "first")
		}
	})

	t.Run("window_close_releases_kill_window_and_keeps_buf", func(t *testing.T) {
		yank := platform.KeyEvent{Down: true, Key: "y", Mods: platform.ModCtrl, Command: platform.EditCommandYank}
		dstVal := ""
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextField("dst", dstVal).Width(200).OnChange(func(_ *Cx, s string) { dstVal = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 180})
		defer h.Close()

		checkYank := func(want string) {
			t.Helper()
			if h.app.kill.win != nil || h.app.kill.buf != want {
				t.Fatalf("after close: kill.win=%v kill.buf=%q, want nil and %q", h.app.kill.win, h.app.kill.buf, want)
			}
			update(h, root, func() { dstVal = "" })
			h.Focus("root/dst")
			sendPlatformKey(h, yank)
			if dstVal != want {
				t.Fatalf("cross-window yank got %q, want %q", dstVal, want)
			}
		}

		// Regular window close.
		w2Val := "from-w2"
		root2 := newView(func(*Cx) Element {
			return Div().ID("w2").Child(TextArea("a", w2Val).Width(200).OnChange(func(_ *Cx, s string) { w2Val = s }))
		})
		var w2 *Window
		h.Run(func(a *App) { w2 = a.OpenWindow(WindowOptions{Width: 240, Height: 120}, root2) })
		h2 := h.Windows()[len(h.Windows())-1]
		h2.Focus("w2/a")
		h2.do(func() { h2.w.fieldEdit(h2.w.focusedNode()).move(0, false) })
		sendPlatformKey(h2, kill)
		if h.app.kill.win != w2.rt || h.app.kill.buf != "from-w2" {
			t.Fatalf("setup w2 kill: win=%v buf=%q", h.app.kill.win, h.app.kill.buf)
		}
		h.Run(func(*App) { w2.Close() })
		checkYank("from-w2")

		// Synchronous Close inside OnChange.
		w3Val := "from-onchange"
		var w3 *Window
		root3 := newView(func(*Cx) Element {
			return Div().ID("w3").Child(TextArea("a", w3Val).Width(200).OnChange(func(_ *Cx, s string) {
				w3Val = s
				w3.Close()
			}))
		})
		h.Run(func(a *App) { w3 = a.OpenWindow(WindowOptions{Width: 240, Height: 120}, root3) })
		h3 := h.Windows()[len(h.Windows())-1]
		h3.Focus("w3/a")
		h3.do(func() { h3.w.fieldEdit(h3.w.focusedNode()).move(0, false) })
		sendPlatformKey(h3, kill)
		checkYank("from-onchange")

		// Tray panel close (ClosePanel freezes and breaks kill append; Close destroys and releases win).
		panelVal := "from-panel"
		var tr *Tray
		h.Run(func(a *App) {
			var err error
			tr, err = a.NewTray(TrayOptions{
				Icon:    trayIcon(),
				Tooltip: "Kill",
				Panel: &TrayPanelOptions{
					Width: 260, Height: 160,
					Root: newView(func(*Cx) Element {
						return Div().ID("tp").Child(TextArea("a", panelVal).Width(200).OnChange(func(_ *Cx, s string) { panelVal = s }))
					}),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
		})
		must(t, h.OpenTrayPanel(0))
		pw, err := h.TrayPanelWindow(0)
		if err != nil {
			t.Fatal(err)
		}
		pw.Focus("tp/a")
		pw.do(func() { pw.w.fieldEdit(pw.w.focusedNode()).move(0, false) })
		sendPlatformKey(pw, kill)
		if h.app.kill.win != pw.w || h.app.kill.buf != "from-panel" {
			t.Fatalf("setup tray panel kill: win=%v buf=%q", h.app.kill.win, h.app.kill.buf)
		}
		must(t, h.CloseTrayPanel(0))
		pw.do(func() {
			if h.app.kill.seq == pw.w.killSeq {
				t.Fatalf("CloseTrayPanel did not advance killSeq to break consecutive kills")
			}
		})
		h.Run(func(*App) { tr.Close() })
		checkYank("from-panel")

		// Headless.Close releases win while preserving kill.buf.
		hCloseVal := "from-headless"
		hClose := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("hc").Child(TextArea("a", hCloseVal).Width(200).OnChange(func(_ *Cx, s string) { hCloseVal = s }))
		}), HeadlessOptions{Width: 240, Height: 120})
		appClose := hClose.app
		hClose.Focus("hc/a")
		hClose.do(func() { hClose.w.fieldEdit(hClose.w.focusedNode()).move(0, false) })
		sendPlatformKey(hClose, kill)
		if appClose.kill.win != hClose.w || appClose.kill.buf != "from-headless" {
			t.Fatalf("setup headless kill: win=%v buf=%q", appClose.kill.win, appClose.kill.buf)
		}
		hClose.Close()
		if appClose.kill.win != nil || appClose.kill.buf != "from-headless" {
			t.Fatalf("after Headless.Close: win=%v buf=%q, want nil and %q", appClose.kill.win, appClose.kill.buf, "from-headless")
		}
	})

	t.Run("date_segment_ignores_edit_commands", func(t *testing.T) {
		yank := platform.KeyEvent{Down: true, Key: "y", Mods: platform.ModCtrl, Command: platform.EditCommandYank}
		date := DateOf(2026, time.May, 10)
		clock := TimeOf(14, 34, 0)
		root := newView(func(*Cx) Element {
			return Column(
				DateField("date", date).Locale(Locale{RegionalFormat: "en-US"}).
					OnChange(func(_ *Cx, v Date) { date = v }),
				TimeField("clock", clock).HourCycle(HourCycle24).
					OnChange(func(_ *Cx, v TimeOfDay) { clock = v }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 180})
		defer h.Close()

		h.app.kill.buf = "sentinel"
		for _, id := range []string{"date/year", "clock/hour"} {
			h.Focus(id)
			var segBefore string
			h.do(func() { segBefore = h.w.fieldEdit(h.w.focusedNode()).text })
			for _, ev := range []platform.KeyEvent{
				kill,
				yank,
				{Down: true, Key: "t", Mods: platform.ModCtrl, Command: platform.EditCommandTranspose},
			} {
				sendPlatformKey(h, ev)
			}
			var segAfter string
			h.do(func() { segAfter = h.w.fieldEdit(h.w.focusedNode()).text })
			if segAfter != segBefore || h.app.kill.buf != "sentinel" {
				t.Fatalf("segment %s reacted to edit command: seg %q->%q buf=%q", id, segBefore, segAfter, h.app.kill.buf)
			}
		}
		if date != DateOf(2026, time.May, 10) || clock != TimeOf(14, 34, 0) {
			t.Fatalf("date/time changed: date=%v clock=%v", date, clock)
		}
	})

	t.Run("inplace_select_field_menu_and_onchange_interrupt_kills", func(t *testing.T) {
		val := "one\ntwo\nthree"
		switchFocus := false
		rewrite := false
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("a", val).Width(200).OnChange(func(cx *Cx, s string) {
					val = s
					if switchFocus {
						cx.w.setFocusID("root/other")
					} else if rewrite {
						val = "rewritten\nnext"
						cx.Notify()
					}
				}),
				TextField("other", "x").Width(160),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 200})
		defer h.Close()

		resetDoc := func() {
			switchFocus, rewrite = false, false
			update(h, root, func() { val = "one\ntwo\nthree" })
			h.Focus("root/a")
			h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		}

		// In-place selectText (early exit with identical range) breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			h.w.selectText(ed.anchor, ed.caret)
		})
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after in-place selectText appended: buf=%q", h.app.kill.buf)
		}

		// fieldMenuCommand hitting the focused field breaks appending.
		resetDoc()
		sendPlatformKey(h, kill)
		h.do(func() { h.w.fieldMenuCommand("root/a", "c") })
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after fieldMenuCommand appended: buf=%q", h.app.kill.buf)
		}

		// Synchronous focus switch inside OnChange breaks appending.
		resetDoc()
		switchFocus = true
		sendPlatformKey(h, kill)
		switchFocus = false
		h.Focus("root/a")
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "\n" {
			t.Fatalf("kill after OnChange focus switch appended: buf=%q", h.app.kill.buf)
		}

		// Synchronous external rewrite inside OnChange breaks appending.
		resetDoc()
		rewrite = true
		sendPlatformKey(h, kill)
		rewrite = false
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(0, false) })
		sendPlatformKey(h, kill)
		if h.app.kill.buf != "rewritten" {
			t.Fatalf("kill after OnChange rewrite appended: buf=%q, want %q", h.app.kill.buf, "rewritten")
		}
	})

	t.Run("open_line_after_lone_cr_avoids_splitting_crlf", func(t *testing.T) {
		val := "a\rb"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("area", val).Width(200).OnChange(func(_ *Cx, s string) { val = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 300, Height: 160})
		defer h.Close()

		h.Focus("root/area")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(2, false) })
		sendPlatformKey(h, platform.KeyEvent{Down: true, Key: "o", Mods: platform.ModCtrl, Command: platform.EditCommandOpenLine})
		h.do(func() {
			ed := h.w.fieldEdit(h.w.focusedNode())
			if ed.text != "a\r\nb" || ed.caret != 1 || ed.anchor != 1 {
				t.Fatalf("OpenLine after CR got (%q,%d,%d), want (%q,1,1)", ed.text, ed.caret, ed.anchor, "a\r\nb")
			}
		})
	})

	t.Run("vertical_goalX_sweeps_across_soft_wrapped_lines", func(t *testing.T) {
		val := strings.Repeat("123456789 ", 12) + "42"
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				TextArea("area", val).Mono().Width(240).Rows(4).OnChange(func(_ *Cx, s string) { val = s }),
			)
		})
		h := NewHeadless(root, HeadlessOptions{Width: 320, Height: 200})
		defer h.Close()

		h.Focus("root/area")
		h.do(func() { h.w.fieldEdit(h.w.focusedNode()).move(len(val), false) })
		prev := len(val)
		steps := 0
		for prev > 0 && steps < 20 {
			if err := h.Press("up"); err != nil {
				t.Fatal(err)
			}
			_, cur, _ := h.FieldText("root/area")
			if cur >= prev {
				t.Fatalf("Up step %d stalled: prev=%d cur=%d", steps, prev, cur)
			}
			prev = cur
			steps++
		}
		if prev != 0 || steps < 3 {
			t.Fatalf("Up sweep ended at %d in %d steps, want 0 in >= 3 steps", prev, steps)
		}
	})
}
