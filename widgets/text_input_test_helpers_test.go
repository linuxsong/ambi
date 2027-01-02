package widgets_test

import (
	"image"
	"os"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func newTextInputHeadless(t *testing.T, root core.Element, opts ...dev.HeadlessOption) *dev.Headless {
	t.Helper()
	allOpts := make([]dev.HeadlessOption, 0, len(opts)+1)
	allOpts = append(allOpts, dev.WithSize(520, 420))
	allOpts = append(allOpts, opts...)
	h := dev.NewHeadless(root, allOpts...)
	t.Cleanup(h.Close)
	return h
}

func mustInspectTextInput(t *testing.T, h *dev.Headless, path string) dev.InspectInfo {
	t.Helper()
	info, err := dev.InspectPath(h, path)
	if err != nil {
		t.Fatalf("InspectPath(%q): %v", path, err)
	}
	return info
}

func mustInspectTextInputRoot(t *testing.T, h *dev.Headless, path string) dev.InspectInfo {
	t.Helper()
	info, err := dev.InspectPath(h, path)
	if err != nil {
		t.Fatalf("InspectPath(%q): %v", path, err)
	}
	if info.Path != path {
		t.Fatalf("root canonical path = %q, want %q", info.Path, path)
	}
	return info
}

func requireTextInputValue(t *testing.T, h *dev.Headless, path, want string) {
	t.Helper()
	text, _, _, ok := h.FieldTextPath(path)
	if !ok || text != want {
		t.Fatalf("FieldTextPath(%q) = %q, ok=%v; want %q", path, text, ok, want)
	}
}

func verifyTextInputIncremental(t *testing.T, h *dev.Headless) {
	t.Helper()
	if os.Getenv("AMBI_VERIFY_INCREMENTAL") != "1" {
		return
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func requireTextInputHealthy(t *testing.T, h *dev.Headless) {
	t.Helper()
	h.Settle()
	verifyTextInputIncremental(t, h)
	if errors := h.Errors(); len(errors) != 0 {
		t.Fatalf("unexpected headless errors: %v", errors)
	}
}

func textInputKey(t *testing.T, value string) core.KeyEvent {
	t.Helper()
	keystroke, err := core.ParseKeystroke(value)
	if err != nil {
		t.Fatalf("ParseKeystroke(%q): %v", value, err)
	}
	return core.KeyEvent{Key: keystroke.Key, Modifiers: keystroke.Modifiers}
}

func sendTextInputKey(t *testing.T, h *dev.Headless, value string) {
	t.Helper()
	h.SendKey(textInputKey(t, value))
	h.Settle()
}

func focusTextInput(t *testing.T, h *dev.Headless, path string) core.NodeID {
	t.Helper()
	info := mustInspectTextInput(t, h, path)
	h.Focus(info.NodeID)
	h.Settle()
	return info.NodeID
}

func assertNoClearButton(t *testing.T, h *dev.Headless, path string) {
	t.Helper()
	if _, err := dev.InspectPath(h, path); err == nil {
		t.Fatalf("clear button %q should not be mounted", path)
	}
	if _, ok := h.Find(path); ok {
		t.Fatalf("clear button %q should not appear in semantics", path)
	}
}

func assertClearButtonSemantics(t *testing.T, h *dev.Headless, path, wantLabel string) {
	t.Helper()
	semantic, ok := h.Find(path)
	if !ok || semantic.Role() != core.RoleButton || semantic.Label() != wantLabel {
		t.Fatalf("clear semantics %q = ok=%v role=%q label=%q, want RoleButton/%q",
			path, ok, semantic.Role(), semantic.Label(), wantLabel)
	}
}

func focusRingPixelPresent(img *image.RGBA, x0, y0, x1, y1 int) bool {
	b := img.Bounds()
	for y := max(b.Min.Y, y0); y < min(b.Max.Y, y1); y++ {
		for x := max(b.Min.X, x0); x < min(b.Max.X, x1); x++ {
			off := img.PixOffset(x, y)
			r, g, bl, a := img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3]
			if a == 255 && r >= 250 && g <= 2 && bl >= 165 && bl <= 175 {
				return true
			}
		}
	}
	return false
}

func regionPixelsEqual(a, b *image.RGBA, x0, y0, x1, y1 int) bool {
	ba, bb := a.Bounds(), b.Bounds()
	minX := max(max(ba.Min.X, bb.Min.X), x0)
	minY := max(max(ba.Min.Y, bb.Min.Y), y0)
	maxX := min(min(ba.Max.X, bb.Max.X), x1)
	maxY := min(min(ba.Max.Y, bb.Max.Y), y1)
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			oa, ob := a.PixOffset(x, y), b.PixOffset(x, y)
			if a.Pix[oa] != b.Pix[ob] || a.Pix[oa+1] != b.Pix[ob+1] ||
				a.Pix[oa+2] != b.Pix[ob+2] || a.Pix[oa+3] != b.Pix[ob+3] {
				return false
			}
		}
	}
	return true
}

func buildTextInputKind(kind, id, value string, state *core.TextFieldState, onChange func(*core.Cx, string)) core.Element {
	switch kind {
	case "field":
		return widgets.TextField(value).ID(id).State(state).OnChange(onChange).Element()
	case "search":
		return widgets.SearchField(value).ID(id).State(state).OnChange(onChange).Element()
	default:
		return widgets.TextArea(value).ID(id).State(state).OnChange(onChange).Element()
	}
}

func runTextInputIMELifecycleMatrix(t *testing.T, kind string) {
	t.Helper()
	t.Run("controlled_reject_and_rewrite", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("a")
		rewrite := core.NewState(false)
		var changes []string
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			return buildTextInputKind(kind, "ime", value.Get(cx), nil, func(_ *core.Cx, next string) {
				changes = append(changes, next)
				if rewrite.Peek() {
					value.Set("canonical")
				}
			})
		}))
		focusTextInput(t, h, "ime/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		if len(changes) != 0 {
			t.Fatalf("%s preedit emitted OnChange: %v", kind, changes)
		}
		ime, ok := h.IMEState()
		if !ok || !ime.Active || ime.Preedit != "ni" {
			t.Fatalf("%s preedit state = %+v ok=%v", kind, ime, ok)
		}
		h.SendIMECommit(dev.IMECommit{Session: ime.Session, FromComposition: true, Text: "好"})
		h.Settle()
		requireTextInputValue(t, h, "ime/input", "a")
		if !slices.Equal(changes, []string{"a好"}) {
			t.Fatalf("%s rejected commit changes = %v", kind, changes)
		}

		rewrite.Set(true)
		h.Settle()
		h.SendPreedit("ma", 2)
		h.Settle()
		ime, ok = h.IMEState()
		if !ok || !ime.Active || ime.Preedit != "ma" {
			t.Fatalf("%s rewrite preedit state = %+v ok=%v", kind, ime, ok)
		}
		h.SendIMECommit(dev.IMECommit{Session: ime.Session, FromComposition: true, Text: "吗"})
		h.Settle()
		requireTextInputValue(t, h, "ime/input", "canonical")
		if !slices.Equal(changes, []string{"a好", "a吗"}) {
			t.Fatalf("%s rewritten commit changes = %v", kind, changes)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("composition_state_swap", func(t *testing.T) {
		t.Parallel()
		value := core.NewState("a")
		external := core.NewTextFieldState("")
		useExternal := core.NewState(false)
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			var state *core.TextFieldState
			if useExternal.Get(cx) {
				state = external
			}
			return buildTextInputKind(kind, "ime", value.Get(cx), state, func(_ *core.Cx, next string) {
				if !useExternal.Peek() {
					value.Set(next)
				}
			})
		}))
		focusTextInput(t, h, "ime/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		before, ok := h.IMEState()
		if !ok || !before.Active || before.Preedit != "ni" {
			t.Fatalf("%s pre-swap IME = %+v ok=%v", kind, before, ok)
		}
		useExternal.Set(true)
		h.Settle()
		after, ok := h.IMEState()
		if ok && (after.Preedit != "" || after.Session == before.Session) {
			t.Fatalf("%s state swap kept stale composition: before=%+v after=%+v", kind, before, after)
		}
		requireTextInputHealthy(t, h)
	})

	t.Run("composition_unmount", func(t *testing.T) {
		t.Parallel()
		mounted := core.NewState(true)
		value := core.NewState("a")
		h := newTextInputHeadless(t, core.Func(func(cx *core.Cx) core.Element {
			if !mounted.Get(cx) {
				return core.Div()
			}
			return buildTextInputKind(kind, "ime", value.Get(cx), nil, func(_ *core.Cx, next string) {
				value.Set(next)
			})
		}))
		focusTextInput(t, h, "ime/input")
		h.SendPreedit("ni", 2)
		h.Settle()
		if ime, ok := h.IMEState(); !ok || !ime.Active || ime.Preedit != "ni" {
			t.Fatalf("%s pre-unmount IME = %+v ok=%v", kind, ime, ok)
		}
		mounted.Set(false)
		h.Settle()
		if ime, ok := h.IMEState(); ok && (ime.Active || ime.Preedit != "") {
			t.Fatalf("%s unmount retained active IME composition: %+v", kind, ime)
		}
		requireTextInputHealthy(t, h)
	})
}
