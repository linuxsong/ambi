package ui

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestPointerCancelReleasesSliderWithoutCommit(t *testing.T) {
	ends := 0
	h := headless(t, newView(func(*Cx) Element {
		return Slider("s", 10, 0, 100).Width(216).OnChangeEnd(func(*Cx, float32) { ends++ })
	}))
	b := mustBounds(t, h, "s")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		e := platform.PointerEvent{Phase: platform.PointerDown, Primary: true, X: b.X + b.Width/2, Y: b.Y + b.Height/2, Button: platform.PointerButtonPrimary, Clicks: 1}
		handler.Pointer(e)
		if h.w.activeCaptureID() != "s" {
			t.Fatal("slider did not capture press")
		}
		e.Phase = platform.PointerCancel
		e.Button = platform.PointerButtonNone
		handler.Pointer(e)
		_, dragging := h.w.states["s"].comp.(*sliderDragState)
		if cap := h.w.activeCaptureID(); cap != "" || dragging || ends != 0 {
			t.Fatalf("cancel retained capture %q, dragging=%v, commits=%d", cap, dragging, ends)
		}
	})
}

func TestIMEFocusBeforeNextFrame(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Child(WebView("web").Size(100)).
			Child(TextField("editor", "").OnChange(func(*Cx, string) {}))
	}), HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
	defer h.Close()
	h.emitHostEvent("web", platform.WebViewEvent{
		Kind: platform.WebViewEventTextInput, TextInput: platform.WebViewTextInput{Active: true},
	})
	h.Focus("web")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		if !handler.TextInputFocused("web") {
			t.Fatal("active composited host rejected")
		}
		h.w.setFocus("editor", true)
		if handler.TextInputFocused("web") || !handler.TextInputFocused("editor") {
			t.Fatal("IME target did not follow live focus")
		}
	})
}
