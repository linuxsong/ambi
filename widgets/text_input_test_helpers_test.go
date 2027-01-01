package widgets_test

import (
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func newTextInputHeadless(t *testing.T, root core.Element) *dev.Headless {
	t.Helper()
	h := dev.NewHeadless(root, dev.WithSize(520, 420), dev.WithVerifyIncremental(true))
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

func requireTextInputValue(t *testing.T, h *dev.Headless, path, want string) {
	t.Helper()
	text, _, _, ok := h.FieldTextPath(path)
	if !ok || text != want {
		t.Fatalf("FieldTextPath(%q) = %q, ok=%v; want %q", path, text, ok, want)
	}
}

func requireTextInputHealthy(t *testing.T, h *dev.Headless) {
	t.Helper()
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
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
