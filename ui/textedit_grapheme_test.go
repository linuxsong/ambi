package ui

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/text"
)

func TestEditorGraphemeAfterSplice(t *testing.T) {
	for _, tc := range []struct {
		op, before, cluster string
		pos                 int
	}{
		{"backspace", "a\n\u0301b", "a\u0301", 2},
		{"delete", "🇨\n🇳b", "🇨🇳", len("🇨")},
		{"typing", "👩💻b", "👩‍💻", len("👩")},
		{"complete", "👩x💻b", "👩‍💻", len("👩")},
		{"ime", "a\n\u0301b", "a\u0301", 1},
	} {
		t.Run(tc.op, func(t *testing.T) {
			value := tc.before
			h := headless(t, newView(func(*Cx) Element {
				return Editor("f", value).Width(240).OnChange(func(_ *Cx, s string) { value = s }).
					Complete(func(_ *Cx, r *CompletionRequest) {
						if r.Trigger == TriggerExplicit {
							r.Show([]Completion{{Label: "join", From: tc.pos, To: tc.pos + 1, Insert: "\u200d"}})
						}
					})
			}))
			h.Focus("f")
			handler := (*platformHandler)(h.w)
			h.do(func() { handler.SelectText(tc.pos, tc.pos) })
			check := func(want string, at int) {
				t.Helper()
				s, c, a := h.FieldText("f")
				if s != want || c != at || a != at || !slices.Contains(text.GraphemeBoundaries(s), c) {
					t.Fatalf("text=%q caret=%d anchor=%d, want %q at %d", s, c, a, want, at)
				}
			}
			switch tc.op {
			case "ime":
				h.do(func() { handler.ReplaceText(tc.pos, tc.pos+1, "") })
			case "complete":
				must(t, h.Press("ctrl-space"))
				must(t, h.Press("down"))
				must(t, h.Press("enter"))
			case "typing":
				h.Type("\u200d")
			default:
				must(t, h.Press(tc.op))
			}
			check(tc.cluster+"b", len(tc.cluster))
			must(t, h.Press("mod-z"))
			check(tc.before, tc.pos)
			must(t, h.Press("mod-shift-z"))
			check(tc.cluster+"b", len(tc.cluster))
			must(t, h.Press("backspace"))
			check("b", 0)
			must(t, h.Press("mod-z"))
			check(tc.cluster+"b", len(tc.cluster))
			noErrors(t, h)
		})
	}
}

func TestIMESelectionSnapsOutward(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return TextField("f", "a\u0301b\u0301") }))
	h.Focus("f")
	for _, tc := range []struct{ start, end, anchor, caret int }{{1, 1, 0, 0}, {1, 4, 0, 6}, {4, 1, 6, 0}} {
		h.do(func() { (*platformHandler)(h.w).SelectText(tc.start, tc.end) })
		if _, c, a := h.FieldText("f"); a != tc.anchor || c != tc.caret {
			t.Fatalf("%+v: got anchor=%d caret=%d", tc, a, c)
		}
	}
}

func TestEditEqualPasteKeepsRedo(t *testing.T) {
	value := "ab"
	h := headless(t, newView(func(*Cx) Element {
		return TextField("f", value).OnChange(func(_ *Cx, s string) { value = s })
	}))
	h.Focus("f")
	h.Type("c")
	must(t, h.Press("mod-z"))
	must(t, h.Press("mod-a"))
	h.Run(func(a *App) { _ = a.WriteClipboard(TextPackage("ab")) })
	must(t, h.Press("mod-v"))
	h.do(func() {
		ed := h.w.states["f"].edit
		if len(ed.undo) != 0 || len(ed.redo) != 1 {
			t.Errorf("equal paste: undo=%d redo=%d", len(ed.undo), len(ed.redo))
		}
	})
	must(t, h.Press("mod-shift-z"))
	if value != "abc" {
		t.Fatalf("redo after equal paste = %q", value)
	}
}
