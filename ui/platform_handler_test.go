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
		e := platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b.X + b.Width/2, Y: b.Y + b.Height/2, Clicks: 1}
		handler.Pointer(e)
		if h.w.captureID() != "s" {
			t.Fatal("slider did not capture press")
		}
		e.Phase = platform.PointerCancel
		handler.Pointer(e)
		_, dragging := h.w.states["s"].comp.(*sliderDragState)
		if h.w.captureID() != "" || dragging || ends != 0 {
			t.Fatalf("cancel retained capture %q, dragging=%v, commits=%d", h.w.captureID(), dragging, ends)
		}
	})
}

func TestLegacyWholeStreamCancelAndSideButtons(t *testing.T) {
	ends := 0
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().
			Child(Slider("s", 10, 0, 100).Width(216).OnChangeEnd(func(*Cx, float32) { ends++ })).
			Child(WebView("web").Size(100))
	}), HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
	defer h.Close()

	b := mustBounds(t, h, "s")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		down := platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary, X: b.X + b.Width/2, Y: b.Y + b.Height/2, Clicks: 1}
		handler.Pointer(down)
		if h.w.captureID() != "s" {
			t.Fatal("slider did not capture primary press")
		}
		// None, Back, and Forward presses/releases must neither disturb active primary capture nor commit.
		for _, btn := range []platform.PointerButton{platform.PointerButtonNone, platform.PointerButtonBack, platform.PointerButtonForward} {
			handler.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: btn, X: down.X, Y: down.Y, Clicks: 1})
			handler.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: btn, X: down.X, Y: down.Y, Clicks: 1})
		}
		if h.w.captureID() != "s" || ends != 0 {
			t.Fatalf("unhandled button perturbed capture=%q ends=%d", h.w.captureID(), ends)
		}
		// Whole-stream cancel (Button=None) releases active primary capture without committing.
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone})
		_, dragging := h.w.states["s"].comp.(*sliderDragState)
		if h.w.captureID() != "" || dragging || ends != 0 || h.w.interact.primary.downButtons != 0 {
			t.Fatalf("whole-stream cancel retained capture=%q dragging=%v ends=%d down=%#x",
				h.w.captureID(), dragging, ends, h.w.interact.primary.downButtons)
		}

		// Whole-stream cancel also clears middle press and composited host capture.
		h.w.interact.middlePress = "mid"
		st := h.w.hosts["web"]
		h.w.interact.setHostCapture("web", st, platform.PointerButtonSecondary)
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone})
		if h.w.interact.middlePress != "" || h.w.interact.host.captureID != "" {
			t.Fatalf("whole-stream cancel left middlePress=%q hostCapture=%q",
				h.w.interact.middlePress, h.w.interact.host.captureID)
		}

		// Busy whole-stream cancel marks all buttons canceled and clears downButtons.
		h.w.interact.primary.downButtons.set(platform.PointerButtonPrimary)
		h.w.activeCancelMask = 0
		h.w.pointerCancelBusy(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone})
		if h.w.activeCancelMask != allPointerButtonsMask || h.w.interact.primary.downButtons != 0 {
			t.Fatalf("busy whole-stream cancel mask=%#x down=%#x, want %#x / 0",
				h.w.activeCancelMask, h.w.interact.primary.downButtons, allPointerButtonsMask)
		}
	})
}

func TestWholeStreamCancelClearsSuppressPress(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().
			Child(WebView("web").Size(100))
	}), HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
	defer h.Close()

	b := mustBounds(t, h, "web")
	h.do(func() {
		handler := (*platformHandler)(h.w)
		// Simulate a dangling layer-dismiss suppressPress/linkPressID with no captured gesture ID.
		h.w.interact.primary.gesture.suppressPress = true
		h.w.interact.primary.gesture.linkPressID = "link"
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone})
		if h.w.interact.primary.gesture.suppressPress || h.w.interact.primary.gesture.linkPressID != "" {
			t.Fatalf("whole-stream cancel retained gesture state: suppress=%v link=%q",
				h.w.interact.primary.gesture.suppressPress, h.w.interact.primary.gesture.linkPressID)
		}
		// Subsequent middle press on the composited WebView must forward cleanly.
		beforeFwd := len(cw.pointers)
		handler.Pointer(platform.PointerEvent{
			Phase:  platform.PointerDown,
			Button: platform.PointerButtonMiddle,
			X:      b.X + b.Width/2,
			Y:      b.Y + b.Height/2,
			Clicks: 1,
		})
		if len(cw.pointers) != beforeFwd+1 || cw.pointers[len(cw.pointers)-1].ev.Button != platform.PointerButtonMiddle {
			t.Fatalf("middle press after whole-stream cancel did not forward to composited WebView: %+v", cw.pointers[beforeFwd:])
		}
		// Unhandled side-button down/up must not enter pending queue when busy.
		h.w.building = true
		before := len(h.w.pendingInputs)
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonBack, X: 10, Y: 10})
		handler.Pointer(platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonForward, X: 10, Y: 10})
		h.w.building = false
		if len(h.w.pendingInputs) != before {
			t.Fatalf("unhandled side button queued %d pending input(s)", len(h.w.pendingInputs)-before)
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
