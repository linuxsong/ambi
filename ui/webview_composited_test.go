package ui

import (
	"image"
	"image/color"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func newCompositedRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func TestWebViewCompositedOpacityTransitions(t *testing.T) {
	testWebViewOpacityTransitions(t, true)
}

// TestWebViewCompositedStaysLive verifies ADR-090 §4.3: a composited host has
// no airspace and stays in HostLive (empty Occlude and Cutout) under overlays,
// tooltips, modals, toasts, drag previews, rounded corners, opacity, partial
// scroll clips, animations, and built-in JS dialogs, while still transitioning
// to HostHidden when invisible, scrolled out, KeepAlive-absent, or stopped.
func TestWebViewCompositedStaysLive(t *testing.T) {
	t.Run("overlays_modal_toast_drag_dialog_motion", func(t *testing.T) {
		showPopup := false
		showTooltip := false
		showModal := false
		showWV := true
		hideWV := false
		wvOpacity := float32(0.75)
		wvWidth := float32(200)
		wvX := float32(10)

		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Size(420)
			header := Div().Row().Height(36).Gap(8).
				Child(Button("toast_btn", "Toast").OnClick(func(cx *Cx) {
					cx.Toast(Toast{Text: "Composited toast"})
				})).
				Child(Div().ID("chip").Width(60).Height(30).Background(RGB(0x446688)).Draggable("item"))
			if showPopup {
				header.Child(Anchored(Div().ID("pop").Width(120).Height(120).Background(RGB(0x222222))).Position(20, 50))
			}
			if showTooltip {
				header.Child(Anchored(Div().ID("tip").Width(120).Height(120).Background(RGB(0x333333))).Position(30, 60).PassThrough())
			}
			root.Child(header)
			if showWV {
				wv := WebView("wv").Absolute().Left(wvX).Top(50).Width(wvWidth).Height(160).
					Radius(14).Opacity(wvOpacity).KeepAlive().AnimateLayout().Transition(100 * time.Millisecond).Ease(Linear)
				if hideWV {
					wv.Hidden(true)
				}
				root.Child(wv)
			}
			if showModal {
				dlg := Div().ID("dlg").Modal().Width(240).Height(180).
					Child(Button("ok", "OK")).
					Child(WebView("modal_wv").Width(120).Height(80))
				root.Child(Anchored(dlg).Position(60, 60))
			}
			return root
		})

		cw := newHeadlessCompositedWindow()
		h := NewHeadless(v, HeadlessOptions{
			Width: 420, Height: 420, ManualClock: true,
			verifyIncremental: true, compositedHost: cw,
		})
		defer h.Close()
		noErrors(t, h)

		assertLiveClean := func(label string, wantFocus bool) {
			t.Helper()
			spec, ok := h.hostSpec("root/wv")
			if !ok {
				t.Fatalf("%s: root/wv spec missing", label)
			}
			if spec.Mode != platform.HostLive {
				t.Fatalf("%s: mode = %v, want HostLive", label, spec.Mode)
			}
			if !spec.Occlude.Empty() {
				t.Fatalf("%s: Occlude = %+v, want empty", label, spec.Occlude)
			}
			if !spec.Cutout.Empty() || spec.CutoutRadius != 0 {
				t.Fatalf("%s: Cutout = %+v (r=%g), want empty", label, spec.Cutout, spec.CutoutRadius)
			}
			if spec.Focus != wantFocus {
				t.Fatalf("%s: Focus = %v, want %v", label, spec.Focus, wantFocus)
			}
		}

		// Initial state (with Radius + Opacity): HostLive.
		h.Focus("root/wv")
		assertLiveClean("initial", true)

		// Overlapping anchored layer: stays HostLive.
		showPopup = true
		h.nextFrame()
		assertLiveClean("anchored overlay", true)
		showPopup = false

		// Overlapping PassThrough tooltip: stays HostLive.
		showTooltip = true
		h.nextFrame()
		assertLiveClean("passthrough tooltip", true)
		showTooltip = false
		h.nextFrame()

		// Overlapping toast: stays HostLive.
		if err := h.Click("root/toast_btn"); err != nil {
			t.Fatal(err)
		}
		assertLiveClean("toast", false)

		// Overlapping drag preview: stays HostLive.
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: 95, Y: 15, Button: platform.ButtonLeft, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 95, Y: 100})
		})
		h.Settle()
		assertLiveClean("drag preview", false)
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: 95, Y: 100, Button: platform.ButtonLeft, Clicks: 1})
		})
		h.Settle()

		// Modal dialog: background composited WebView stays HostLive (no snapshot
		// downgrade) with Focus=false; modal WebView is also HostLive.
		h.Focus("root/wv")
		showModal = true
		h.nextFrame()
		assertLiveClean("behind modal", false)
		if spec, ok := h.hostSpec("root/dlg/modal_wv"); !ok || spec.Mode != platform.HostLive {
			t.Fatalf("modal_wv spec = %+v (ok=%v), want HostLive", spec, ok)
		}
		showModal = false
		h.nextFrame()

		// Mid-animation resize + opacity change: stays HostLive (focus was restored by modal close).
		wvX, wvWidth, wvOpacity = 60, 260, 0.4
		h.nextFrame()
		h.Advance(50 * time.Millisecond)
		assertLiveClean("mid-resize-and-opacity-animation", true)
		h.Advance(100 * time.Millisecond)
		assertLiveClean("settled-animation", true)

		// Built-in JS dialog: stays HostLive, NO Cutout, Focus=false.
		h.Focus("root/wv")
		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind: platform.WebViewEventDialog, Dialog: platform.WebViewDialogAlert,
			ReqID: 7, Data: "Hello", Origin: "https://example.com", MainFrame: true,
		})
		assertLiveClean("js dialog", false)
		if err := h.Click("root/wv/dialog/ok"); err != nil {
			t.Fatal(err)
		}
		assertLiveClean("after js dialog", true)

		// Opacity(0) -> HostHidden.
		wvOpacity = 0
		h.nextFrame()
		h.Advance(200 * time.Millisecond)
		if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostHidden || !spec.Clip.Empty() {
			t.Fatalf("opacity 0 spec = %+v (ok=%v), want HostHidden", spec, ok)
		}
		wvOpacity = 1
		h.nextFrame()
		h.Advance(200 * time.Millisecond)
		assertLiveClean("restored opacity", true)

		// Hidden(true) -> HostHidden.
		hideWV = true
		h.nextFrame()
		if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostHidden {
			t.Fatalf("hidden spec = %+v (ok=%v), want HostHidden", spec, ok)
		}
		hideWV = false
		h.nextFrame()

		// KeepAlive absent -> HostHidden.
		showWV = false
		h.nextFrame()
		if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostHidden {
			t.Fatalf("keep-alive absent spec = %+v (ok=%v), want HostHidden", spec, ok)
		}
		showWV = true
		h.nextFrame()

		// Process stopped -> HostHidden.
		h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
		h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
		if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostHidden {
			t.Fatalf("stopped spec = %+v (ok=%v), want HostHidden", spec, ok)
		}
		noErrors(t, h)
	})

	t.Run("partial_and_full_scroll_clip", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(300).Child(
				Div().ID("sc").Column().Width(200).Height(100).OverflowYScroll().
					Child(Div().Height(60).Shrink(0)).
					Child(WebView("wv").Width(180).Height(80).Shrink(0)).
					Child(Div().Height(300).Shrink(0)))
		})
		cw := newHeadlessCompositedWindow()
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true, compositedHost: cw})
		defer h.Close()

		// Partially clipped by scroll container: HostLive with clipped Clip.
		spec, ok := h.hostSpec("root/sc/wv")
		if !ok || spec.Mode != platform.HostLive || spec.Clip != (platform.Rect{X: 0, Y: 60, W: 180, H: 40}) {
			t.Fatalf("partially clipped spec = %+v (ok=%v)", spec, ok)
		}
		// Scrolled completely out of view: HostHidden.
		h.do(func() {
			h.w.state("root/sc").setScrollY(200)
			h.w.markDirty()
		})
		if spec, ok := h.hostSpec("root/sc/wv"); !ok || spec.Mode != platform.HostHidden || !spec.Clip.Empty() {
			t.Fatalf("scrolled out spec = %+v (ok=%v), want HostHidden", spec, ok)
		}
		noErrors(t, h)
	})
}

// TestWebViewCompositedOverlayRegression confirms that non-composited overlay
// hosts (HostIsComposited == false) preserve exact existing HostSnapshot and
// Cutout behavior and never receive forwarded host input.
func TestWebViewCompositedOverlayRegression(t *testing.T) {
	showPopup := false
	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Size(300).Child(WebView("wv").Absolute().Left(20).Top(20).Size(200))
		if showPopup {
			d.Child(Anchored(Div().ID("pop").Size(80).Background(RGB(0x222222))).Position(40, 40))
		}
		return d
	})
	cw := newHeadlessCompositedWindow()
	cw.composited = false
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	h.ClickAt(60, 60)
	h.Press("a")
	h.Type("hi")
	if len(cw.pointers) != 0 || len(cw.keys) != 0 || len(cw.imes) != 0 {
		t.Fatalf("overlay host received forwarded input: ptr=%d key=%d ime=%d", len(cw.pointers), len(cw.keys), len(cw.imes))
	}

	showPopup = true
	h.nextFrame()
	if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostSnapshot || spec.Occlude.Empty() {
		t.Fatalf("overlay host under popup = %+v (ok=%v), want HostSnapshot with Occlude", spec, ok)
	}
	showPopup = false
	h.nextFrame()

	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind: platform.WebViewEventDialog, Dialog: platform.WebViewDialogAlert,
		ReqID: 1, Data: "Alert", Origin: "https://example.com", MainFrame: true,
	})
	if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostLive || spec.Cutout.Empty() {
		t.Fatalf("overlay host with dialog = %+v (ok=%v), want HostLive with Cutout", spec, ok)
	}
	noErrors(t, h)
}

// TestWebViewCompositedFrameAndRedaction verifies WebViewEventFrame rendering
// with zero pixel buffer copies, stable Key / monotonic Version, clip/radius/
// opacity, hidden KeepAlive suppression, and synchronous Agent screenshot /
// Private redaction.
func TestWebViewCompositedFrameAndRedaction(t *testing.T) {
	showWV := true
	privateWV := false
	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Size(300)
		if showWV {
			wv := WebView("wv").Absolute().Left(20).Top(30).Width(160).Height(120).
				Radius(12).Opacity(0.8).KeepAlive()
			if privateWV {
				wv.Private()
			}
			d.Child(wv)
		}
		return d
	})

	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, Scale: 2, verifyIncremental: true, compositedHost: cw})
	defer h.Close()
	noErrors(t, h)

	bufA := newCompositedRGBA(320, 240, color.RGBA{R: 200, G: 30, B: 40, A: 255})
	bufB := newCompositedRGBA(320, 240, color.RGBA{R: 20, G: 180, B: 60, A: 255})

	rendersBefore := h.Renders()
	syncsBefore := h.hostSyncCount()
	h.emitHostFrame("root/wv", platform.HostImage{Pixels: bufA})
	noErrors(t, h)

	var img1 scene.Image
	h.do(func() {
		f := h.w.presented
		if len(f.scene.Images) != 1 {
			t.Fatalf("scene images = %d, want 1", len(f.scene.Images))
		}
		if len(f.webShots) != 0 {
			t.Fatalf("public composited webShots = %d, want 0 (no async HostCapture)", len(f.webShots))
		}
		img1 = f.scene.Images[0]
	})
	if img1.Src != bufA {
		t.Fatal("composited host copied zero-origin *image.RGBA instead of reusing buffer")
	}
	if !img1.Host || img1.HostPrivate || img1.Radii != scene.UniformRadii(24) || img1.Opacity != 0.8 {
		t.Fatalf("scene image props = %+v, want Host=true HostPrivate=false Radii=24 Opacity=0.8", img1)
	}
	if h.Renders() != rendersBefore {
		t.Fatalf("WebViewEventFrame re-ran view Render: %d -> %d", rendersBefore, h.Renders())
	}
	if h.hostSyncCount() != syncsBefore {
		t.Fatalf("WebViewEventFrame triggered redundant SyncHosts: %d -> %d", syncsBefore, h.hostSyncCount())
	}

	// Second frame swaps to bufB: same Key, strictly higher Version, zero copy.
	h.emitHostFrame("root/wv", platform.HostImage{Pixels: bufB})
	noErrors(t, h)
	var img2 scene.Image
	h.do(func() {
		img2 = h.w.presented.scene.Images[0]
	})
	if img2.Key != img1.Key || img2.Version <= img1.Version || img2.Src != bufB {
		t.Fatalf("second frame image = {Key:%d Ver:%d sameSrc:%v}, prev {Key:%d Ver:%d}",
			img2.Key, img2.Version, img2.Src == bufB, img1.Key, img1.Version)
	}

	// Synchronous Agent screenshotFrame delivers composited image directly.
	h.do(func() {
		called := false
		h.w.screenshotFrame(h.w.presented, func(shot *frame) {
			called = true
			if len(shot.scene.Images) != 1 || shot.scene.Images[0].Src != bufB {
				t.Errorf("public screenshotFrame lost composited image: %+v", shot.scene.Images)
			}
		})
		if !called {
			t.Error("public composited screenshotFrame did not complete synchronously")
		}
	})

	// Hidden KeepAlive WebView ignores frame wakeups while absent, then picks up
	// the pending frame immediately when reappearing.
	showWV = false
	h.nextFrame()
	var genHidden uint64
	h.do(func() { genHidden = h.w.gen })
	bufC := newCompositedRGBA(320, 240, color.RGBA{R: 10, G: 40, B: 220, A: 255})
	h.emitHostFrame("root/wv", platform.HostImage{Pixels: bufC})
	h.do(func() {
		if h.w.gen != genHidden {
			t.Errorf("hidden KeepAlive WebViewEventFrame woke window: gen %d -> %d", genHidden, h.w.gen)
		}
	})
	showWV = true
	h.nextFrame()
	h.do(func() {
		if len(h.w.presented.scene.Images) != 1 || h.w.presented.scene.Images[0].Src != bufC {
			t.Errorf("reappeared KeepAlive host did not pick up pending frame: %+v", h.w.presented.scene.Images)
		}
	})

	// Private() redaction: live window still sees bufC, while screenshotFrame
	// synchronously clears HostPrivate image and turns the redaction quad opaque.
	privateWV = true
	h.nextFrame()
	h.do(func() {
		f := h.w.presented
		if len(f.scene.Images) != 1 || !f.scene.Images[0].HostPrivate {
			t.Fatalf("private composited image = %+v, want HostPrivate=true", f.scene.Images)
		}
		if len(f.webShots) != 1 || f.webShots[0].capture {
			t.Fatalf("private composited webShots = %+v, want 1 non-capture redaction slot", f.webShots)
		}
		called := false
		h.w.screenshotFrame(f, func(shot *frame) {
			called = true
			if len(shot.scene.Images) != 1 || shot.scene.Images[0].Src != nil || shot.scene.Images[0].Opacity != 0 {
				t.Errorf("private screenshotFrame leaked pixels: %+v", shot.scene.Images)
			}
			q := shot.scene.Quads[f.webShots[0].quad]
			if q.Fill.A != 1 {
				t.Errorf("private screenshotFrame redaction quad alpha = %g, want 1", q.Fill.A)
			}
		})
		if !called {
			t.Error("private composited screenshotFrame did not complete synchronously")
		}
	})
	noErrors(t, h)
}

func TestWebViewCompositedRecreationEndsInputSessions(t *testing.T) {
	const id = "root/wv"
	width, script := float32(160), "a"
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(320).
			Child(WebView("wv").Width(width).Height(120).Script(script)).
			Child(Button("other", "Other"))
	})
	cw := newHeadlessCompositedWindow()
	cw.commitsOnBlur = true
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, verifyIncremental: true, compositedHost: cw})
	defer h.Close()
	h.emitHostEvent(id, platform.WebViewEvent{
		Kind: platform.WebViewEventTextInput, TextInput: platform.WebViewTextInput{Active: true},
	})
	var old *hostState
	h.do(func() {
		w := h.w
		old = w.hosts[id]
		w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: 30, Y: 30, Button: platform.ButtonLeft, Clicks: 1})
		w.scrollEvent(platform.ScrollEvent{X: 30, Y: 30, DY: 10, Phase: platform.ScrollBegin})
		w.preeditInput("你好", 3)
	})
	width += 10
	h.nextFrame()
	h.do(func() {
		w := h.w
		if w.hosts[id] != old || w.interact.host.captureID != id || w.interact.host.hoverID != id || w.interact.host.scrollLatch[gestureScroll] != id ||
			!w.composing || w.preedit != "你好" || cw.lastTextInput() == nil {
			t.Error("same-config relayout lost the WebView or its input sessions")
		}
		cw.resetForwarded()
	})
	script = "b"
	h.nextFrame()
	h.do(func() {
		w := h.w
		if w.hosts[id] == nil || w.hosts[id] == old || w.focus != id || w.interact.host.captureID != "" || w.interact.host.hoverID != "" ||
			w.interact.host.scrollLatch[gestureScroll] != "" || w.composing || w.preedit != "" || cw.lastTextInput() != nil {
			t.Error("recreated WebView lost logical focus or retained old input state")
		}
		// Outside the host, only the old capture or latch could forward these.
		w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 280, Y: 240})
		w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: 280, Y: 240, Button: platform.ButtonLeft})
		w.scrollEvent(platform.ScrollEvent{X: 280, Y: 240, DY: 10, Phase: platform.ScrollMomentum})
	})
	must(t, h.Click("root/other")) // blur must not commit the old preedit
	if len(cw.pointers) != 0 || len(cw.scrolls) != 0 || len(cw.imes) != 0 {
		t.Errorf("old input forwarded after recreation: pointers=%+v scrolls=%+v ime=%+v", cw.pointers, cw.scrolls, cw.imes)
	}
	noErrors(t, h)
}

// TestWebViewCompositedPointerAndScrollForwarding verifies local coordinate
// translation, drag capture, PointerLeave, overlay occlusion, scroll latching,
// unconsumed scroll fallback, and disabled/stopped/modal/dialog blocking.
func TestWebViewCompositedPointerAndScrollForwarding(t *testing.T) {
	showOverlay := false
	showModal := false
	disabledWV := false
	overlayClicks := 0
	outerContextMenu := 0

	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Size(400).
			OnContextMenu(func(cx *Cx, x, y float32) { outerContextMenu++ }).
			Child(
				Div().ID("sc").Column().Width(360).Height(320).OverflowYScroll().
					Child(Div().Height(30).Shrink(0)).
					Child(Div().Row().Shrink(0).
						Child(Div().Width(40).Shrink(0)).
						Child(WebView("wv").Width(200).Height(160).Border(2, RGB(0x111111)).Padding(3).Shrink(0).Disabled(disabledWV))).
					Child(Div().Height(500).Shrink(0)))
		if showOverlay {
			d.Child(Anchored(Button("ov_btn", "Overlay").Width(80).Height(60).
				OnClick(func(cx *Cx) { overlayClicks++ })).Position(60, 50))
		}
		if showModal {
			d.Child(Anchored(Div().ID("dlg").Modal().Size(160).Child(Button("ok", "OK"))).Position(200, 200))
		}
		return d
	})

	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// Content box origin: Left=40 + Border=2 + Padding=3 = 45; Top=30 + Border=2 + Padding=3 = 35.
	spec, _ := h.hostSpec("root/sc/wv")
	if spec.Rect.X != 45 || spec.Rect.Y != 35 {
		t.Fatalf("content box origin = (%g, %g), want (45, 35)", spec.Rect.X, spec.Rect.Y)
	}

	// Hover + left click at window (65, 55) -> local (20, 20).
	h.ClickAt(65, 55)
	if h.Focused() != "root/sc/wv" {
		t.Fatalf("focused = %q, want root/sc/wv", h.Focused())
	}
	h.do(func() {
		if len(cw.pointers) != 3 {
			t.Fatalf("left click pointers = %+v, want move+down+up", cw.pointers)
		}
		for i, wantKind := range []platform.PointerKind{platform.PointerMove, platform.PointerDown, platform.PointerUp} {
			got := cw.pointers[i]
			if got.id != "root/sc/wv" || got.ev.Kind != wantKind || got.ev.X != 20 || got.ev.Y != 20 {
				t.Errorf("ptr[%d] = %+v, want kind=%v at (20,20)", i, got, wantKind)
			}
		}
		cw.resetForwarded()
	})

	// Pointer drag starting inside WebView, dragging outside bounds, and releasing.
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: 65, Y: 55, Button: platform.ButtonLeft, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 10, Y: 10})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: 10, Y: 10, Button: platform.ButtonLeft, Clicks: 1})
		if len(cw.pointers) != 4 ||
			cw.pointers[0].ev.Kind != platform.PointerDown ||
			cw.pointers[1].ev.Kind != platform.PointerMove || cw.pointers[1].ev.X != -35 || cw.pointers[1].ev.Y != -25 ||
			cw.pointers[2].ev.Kind != platform.PointerUp || cw.pointers[2].ev.X != -35 || cw.pointers[2].ev.Y != -25 ||
			cw.pointers[3].ev.Kind != platform.PointerLeave {
			t.Errorf("drag + leave outside = %+v", cw.pointers)
		}
		cw.resetForwarded()
	})

	// Right-click forwards Down + Up and does not bubble to outer Div OnContextMenu.
	if err := h.RightClick("root/sc/wv"); err != nil {
		t.Fatal(err)
	}
	if outerContextMenu != 0 {
		t.Fatalf("outer OnContextMenu fired %d times on composited WebView right-click", outerContextMenu)
	}
	h.do(func() {
		if len(cw.pointers) != 3 ||
			cw.pointers[1].ev.Kind != platform.PointerDown || cw.pointers[1].ev.Button != platform.ButtonRight ||
			cw.pointers[2].ev.Kind != platform.PointerUp || cw.pointers[2].ev.Button != platform.ButtonRight {
			t.Errorf("right click pointers = %+v", cw.pointers)
		}
		cw.resetForwarded()
	})

	// Middle-click forwards Down + Up.
	if err := h.MiddleClick("root/sc/wv"); err != nil {
		t.Fatal(err)
	}
	h.do(func() {
		if len(cw.pointers) != 3 ||
			cw.pointers[1].ev.Kind != platform.PointerDown || cw.pointers[1].ev.Button != platform.ButtonMiddle ||
			cw.pointers[2].ev.Kind != platform.PointerUp || cw.pointers[2].ev.Button != platform.ButtonMiddle {
			t.Errorf("middle click pointers = %+v", cw.pointers)
		}
		cw.resetForwarded()
	})

	// Overlay above WebView intercepts hover (sends PointerLeave to WebView), clicks, and scrolls.
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 70, Y: 60})
		cw.resetForwarded()
	})
	showOverlay = true
	h.nextFrame()
	h.do(func() {
		// Still pointer at (70,60) is now covered by overlay: commit emits PointerLeave!
		if len(cw.pointers) != 1 || cw.pointers[0].ev.Kind != platform.PointerLeave {
			t.Errorf("overlay appearing under pointer: pointers = %+v, want PointerLeave", cw.pointers)
		}
		cw.resetForwarded()
	})
	h.ClickAt(80, 70)
	h.do(func() {
		h.w.scrollEvent(platform.ScrollEvent{X: 80, Y: 70, DY: 30, Precise: true})
		if len(cw.pointers) != 0 || len(cw.scrolls) != 0 {
			t.Errorf("overlay leaked input to WebView: ptr=%+v scroll=%+v", cw.pointers, cw.scrolls)
		}
	})
	if overlayClicks != 1 {
		t.Fatalf("overlayClicks = %d, want 1", overlayClicks)
	}
	showOverlay = false
	h.nextFrame()

	// Scroll directly over WebView: local coordinates, consumed by host (outer sc does not scroll).
	h.do(func() {
		cw.resetForwarded()
		h.w.scrollEvent(platform.ScrollEvent{X: 75, Y: 65, DX: 4, DY: 24, Precise: true, Phase: platform.ScrollBegin})
		h.w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, DX: 0, DY: 12, Precise: true, Phase: platform.ScrollUpdate})
		h.w.scrollEvent(platform.ScrollEvent{X: 10, Y: 10, Precise: true, Phase: platform.ScrollEnd})
		if len(cw.scrolls) != 3 ||
			cw.scrolls[0].ev.X != 30 || cw.scrolls[0].ev.Y != 30 || cw.scrolls[0].ev.DY != 24 ||
			cw.scrolls[1].id != "root/sc/wv" || cw.scrolls[2].ev.Phase != platform.ScrollEnd {
			t.Errorf("latched scroll sequence = %+v", cw.scrolls)
		}
		if h.w.state("root/sc").scroll.Y != 0 {
			t.Errorf("outer scroller moved (%g) despite host consuming scroll", h.w.state("root/sc").scroll.Y)
		}

		// When host declines scroll (consumeScroll=false), outer scroll container scrolls.
		cw.consumeScroll = false
		cw.resetForwarded()
		h.w.scrollEvent(platform.ScrollEvent{X: 75, Y: 65, DY: 40, Precise: true})
		if len(cw.scrolls) != 1 || h.w.state("root/sc").scroll.Y == 0 {
			t.Errorf("unconsumed scroll did not fall back to outer scroller: scrolls=%d scrollY=%g",
				len(cw.scrolls), h.w.state("root/sc").scroll.Y)
		}
		cw.consumeScroll = true
		h.w.state("root/sc").setScrollY(0)
		h.w.markDirty()
	})
	h.Settle()

	// PointerLeave on window notifies hovered host.
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 75, Y: 65})
		cw.resetForwarded()
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerLeave})
		if len(cw.pointers) != 1 || cw.pointers[0].ev.Kind != platform.PointerLeave {
			t.Errorf("window PointerLeave = %+v", cw.pointers)
		}
		cw.resetForwarded()
	})

	// Modal blocks pointer and scroll forwarding to WebView behind it.
	showModal = true
	h.nextFrame()
	h.ClickAt(75, 65)
	h.do(func() {
		h.w.scrollEvent(platform.ScrollEvent{X: 75, Y: 65, DY: 20, Precise: true})
		if len(cw.pointers) != 0 || len(cw.scrolls) != 0 {
			t.Errorf("modal-blocked WebView received input: ptr=%+v scroll=%+v", cw.pointers, cw.scrolls)
		}
	})
	showModal = false
	h.nextFrame()

	// Disabled WebView receives no forwarded input.
	disabledWV = true
	h.nextFrame()
	h.ClickAt(75, 65)
	h.do(func() {
		h.w.scrollEvent(platform.ScrollEvent{X: 75, Y: 65, DY: 20, Precise: true})
		if len(cw.pointers) != 0 || len(cw.scrolls) != 0 {
			t.Errorf("disabled WebView received input: ptr=%+v scroll=%+v", cw.pointers, cw.scrolls)
		}
	})
	disabledWV = false
	h.nextFrame()

	// Built-in JS dialog blocks input forwarding to underlying page.
	h.emitHostEvent("root/sc/wv", platform.WebViewEvent{
		Kind: platform.WebViewEventDialog, Dialog: platform.WebViewDialogAlert,
		ReqID: 9, Data: "Blocking", Origin: "https://example.com", MainFrame: true,
	})
	h.ClickAt(50, 40) // exposed corner of WebView outside dialog card
	h.do(func() {
		if len(cw.pointers) != 0 {
			t.Errorf("JS-dialog-blocked WebView received pointer input: %+v", cw.pointers)
		}
	})
	noErrors(t, h)
}

var testCompositedShortcut = NewAction("test.webview.composited.shortcut", Interact)

// TestWebViewCompositedKeyboardAndShortcuts verifies key down/up forwarding,
// Ctrl+Tab/Ctrl+Shift+Tab focus exit, global app shortcut & ancestor OnKeyDown
// interception, unbound Ctrl/Cmd chord forwarding, and Escape layer precedence.
func TestWebViewCompositedKeyboardAndShortcuts(t *testing.T) {
	globalHits := 0
	ancestorHits := 0
	showLayer := false

	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().
			On(testCompositedShortcut.Handle(func(*Cx) error { globalHits++; return nil })).
			OnKeyDown(func(cx *Cx, e KeyEvent) bool {
				if e.Key == "j" && e.Mods == ModCtrl {
					ancestorHits++
					return true
				}
				return false
			}).
			Child(Button("before", "Before")).
			Child(WebView("wv").Size(120)).
			Child(Button("after", "After"))
		if showLayer {
			d.Child(Anchored(Div().ID("pop").Size(40).Background(RGB(0x222222))).Position(200, 10).
				OnDismiss(func(cx *Cx) { showLayer = false; cx.Notify() }))
		}
		return d
	})

	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	h.Run(func(a *App) {
		if err := a.BindKeys(Key("k", testCompositedShortcut), Key("ctrl-k", testCompositedShortcut)); err != nil {
			t.Fatal(err)
		}
	})

	h.Focus("root/wv")
	h.do(func() { cw.resetForwarded() })

	// Plain typing key (down + up), single-key bound 'k', and Tab/Shift+Tab all go to HostKey.
	must(t, h.Press("a"))
	h.do(func() {
		h.w.key(platform.KeyEvent{Down: false, Key: "a"})
	})
	must(t, h.Press("k"))
	must(t, h.Press("tab"))
	must(t, h.Press("shift-tab"))
	if h.Focused() != "root/wv" {
		t.Fatalf("plain Tab left WebView: focused=%q", h.Focused())
	}
	if globalHits != 0 {
		t.Fatalf("single-key binding 'k' hijacked WebView input: hits=%d", globalHits)
	}
	h.do(func() {
		if len(cw.keys) != 5 ||
			cw.keys[0].ev.Key != "a" || !cw.keys[0].ev.Down ||
			cw.keys[1].ev.Key != "a" || cw.keys[1].ev.Down ||
			cw.keys[2].ev.Key != "k" ||
			cw.keys[3].ev.Key != "tab" ||
			cw.keys[4].ev.Key != "tab" || cw.keys[4].ev.Mods != platform.ModShift {
			t.Errorf("plain forwarded keys = %+v", cw.keys)
		}
		if len(cw.imes) != 0 {
			t.Errorf("Press double-delivered text via HostIME: %+v", cw.imes)
		}
		cw.resetForwarded()
	})

	// App-bound Ctrl+K and ancestor OnKeyDown Ctrl+J are intercepted and never leaked.
	must(t, h.Press("ctrl-k"))
	must(t, h.Press("ctrl-j"))
	if globalHits != 1 || ancestorHits != 1 {
		t.Fatalf("globalHits=%d ancestorHits=%d, want 1 and 1", globalHits, ancestorHits)
	}
	h.do(func() {
		if len(cw.keys) != 0 {
			t.Errorf("intercepted shortcuts leaked to HostKey: %+v", cw.keys)
		}
	})

	// Unbound Ctrl+C / Ctrl+A forward cleanly to HostKey for page copy/select-all.
	must(t, h.Press("ctrl-c"))
	must(t, h.Press("ctrl-a"))
	h.do(func() {
		if len(cw.keys) != 2 || cw.keys[0].ev.Key != "c" || cw.keys[0].ev.Mods != platform.ModCtrl ||
			cw.keys[1].ev.Key != "a" || cw.keys[1].ev.Mods != platform.ModCtrl {
			t.Errorf("unbound Ctrl chords = %+v", cw.keys)
		}
		cw.resetForwarded()
	})

	// Escape dismisses open layer first; when no layer is open, Escape forwards to HostKey.
	showLayer = true
	h.nextFrame()
	must(t, h.Press("escape"))
	if showLayer {
		t.Fatal("Escape did not dismiss open layer")
	}
	h.do(func() {
		if len(cw.keys) != 0 {
			t.Errorf("Escape that dismissed layer leaked to HostKey: %+v", cw.keys)
		}
	})
	must(t, h.Press("escape"))
	h.do(func() {
		if len(cw.keys) != 1 || cw.keys[0].ev.Key != "escape" {
			t.Errorf("Escape without open layer = %+v", cw.keys)
		}
		cw.resetForwarded()
	})

	// Ctrl+Tab and Ctrl+Shift+Tab exit WebView focus without leaking to HostKey.
	must(t, h.Press("ctrl-tab"))
	if h.Focused() != "root/after" {
		t.Fatalf("after ctrl-tab focused=%q, want root/after", h.Focused())
	}
	h.Focus("root/wv")
	must(t, h.Press("ctrl-shift-tab"))
	if h.Focused() != "root/before" {
		t.Fatalf("after ctrl-shift-tab focused=%q, want root/before", h.Focused())
	}
	h.do(func() {
		if len(cw.keys) != 0 {
			t.Errorf("webViewExitKey leaked to HostKey: %+v", cw.keys)
		}
	})
	noErrors(t, h)
}

// TestWebViewCompositedCursor verifies WebViewEventCursor updates the window
// cursor without rebuilding frames while hovering the WebView, does not clobber
// an overlay or sibling cursor, and restores cleanly on leave.
func TestWebViewCompositedCursor(t *testing.T) {
	showOverlay := false
	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Size(300).
			Child(Div().ID("bg").Absolute().Left(0).Top(0).Size(300)).
			Child(WebView("wv").Absolute().Left(20).Top(20).Size(160))
		if showOverlay {
			d.Child(Anchored(Div().ID("ov").Size(80).Background(RGB(0x222222)).Cursor(CursorGrab)).Position(40, 40))
		}
		return d
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// Hover WebView -> default cursor until page reports one.
	must(t, h.Hover("root/wv"))
	var genBefore uint64
	h.do(func() {
		genBefore = h.w.gen
		if cur, ok := cw.lastCursor(); !ok || cur != platform.CursorDefault {
			t.Fatalf("initial cursor = (%v, %v), want CursorDefault", cur, ok)
		}
	})

	// WebViewEventCursor updates window cursor immediately with 0 frame rebuilds.
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventCursor, Cursor: platform.CursorPointer})
	h.do(func() {
		if h.w.gen != genBefore {
			t.Errorf("WebViewEventCursor rebuilt frame: gen %d -> %d", genBefore, h.w.gen)
		}
		if cur, ok := cw.lastCursor(); !ok || cur != platform.CursorPointer {
			t.Fatalf("cursor after WebViewEventCursor = (%v, %v), want CursorPointer", cur, ok)
		}
	})

	// Moving over an overlay uses the overlay's cursor and ignores background WebView cursor events.
	showOverlay = true
	h.nextFrame()
	h.do(func() { h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 60, Y: 60}) })
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventCursor, Cursor: platform.CursorText})
	h.do(func() {
		if cur, ok := cw.lastCursor(); !ok || cur != platform.CursorGrab {
			t.Fatalf("overlay cursor clobbered = (%v, %v), want CursorGrab", cur, ok)
		}
	})

	// Moving back onto exposed part of WebView picks up the updated CursorText.
	h.do(func() {
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 150, Y: 150})
		if cur, ok := cw.lastCursor(); !ok || cur != platform.CursorText {
			t.Fatalf("returned to WebView cursor = (%v, %v), want CursorText", cur, ok)
		}
		// Moving off WebView restores CursorDefault.
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: 250, Y: 250})
		if cur, ok := cw.lastCursor(); !ok || cur != platform.CursorDefault {
			t.Fatalf("outside WebView cursor = (%v, %v), want CursorDefault", cur, ok)
		}
	})
	noErrors(t, h)
}

// TestWebViewCompositedIMEAndTextInput verifies WebViewEventTextInput driving
// Window.SetTextInput with window-offset caret coordinates, IME preedit/commit
// forwarding, ARCHITECTURE.md §5 Invariant 8 focus lock during preedit, blur
// preedit handling (cancel vs commit), and disabling SetTextInput on blur/hide/close.
func TestWebViewCompositedIMEAndTextInput(t *testing.T) {
	wvX, wvY := float32(40), float32(30)
	hideWV := false
	v := newView(func(cx *Cx) Element {
		wv := WebView("wv").Absolute().Left(wvX).Top(wvY).Width(200).Height(140)
		if hideWV {
			wv.Hidden(true)
		}
		return Div().ID("root").Size(360).
			Child(Button("other", "Other").Absolute().Left(260).Top(20).Width(80).Height(30)).
			Child(wv)
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 260, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// Unfocused WebView emitting WebViewEventTextInput does not enable SetTextInput.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind: platform.WebViewEventTextInput,
		TextInput: platform.WebViewTextInput{
			Active: true, Caret: platform.Rect{X: 15, Y: 25, W: 2, H: 18}, Multiline: true,
		},
	})
	h.do(func() {
		if ti := cw.lastTextInput(); ti != nil {
			t.Fatalf("unfocused WebView enabled SetTextInput: %+v", ti)
		}
	})

	// Focusing WebView enables SetTextInput with window-offset caret rect.
	h.Focus("root/wv")
	h.do(func() {
		ti := cw.lastTextInput()
		if ti == nil || ti.ID != "root/wv" || !ti.Multiline || ti.Secure ||
			ti.X != 40 || ti.Y != 30 || ti.CaretX != 55 || ti.CaretY != 55 || ti.CaretH != 18 {
			t.Fatalf("focused editable WebView SetTextInput = %+v", ti)
		}
	})

	// Moving WebView updates SetTextInput caret coordinates on commit.
	wvX, wvY = 90, 60
	h.nextFrame()
	h.do(func() {
		ti := cw.lastTextInput()
		if ti == nil || ti.CaretX != 105 || ti.CaretY != 85 {
			t.Fatalf("shifted WebView SetTextInput = %+v, want Caret (105,85)", ti)
		}
	})

	// Preedit forwards with UTF-8-aligned caret and blocks programmatic focus move (Invariant 8).
	h.do(func() {
		cw.resetForwarded()
		h.w.preeditInput("你好", 4) // byte 4 is inside '好' -> rounds down to 3
		if !h.w.composing {
			t.Fatal("preeditInput did not set w.composing")
		}
		if len(cw.imes) != 1 || cw.imes[0].ev != (platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "你好", Caret: 3}) {
			t.Fatalf("preedit forwarded = %+v", cw.imes)
		}
	})
	h.Focus("root/other")
	if h.Focused() != "root/wv" {
		t.Fatalf("programmatic Focus moved during IME preedit: focused=%q", h.Focused())
	}

	// Commit forwards HostIMECommit and clears composition.
	h.Type("你好")
	h.do(func() {
		if h.w.composing {
			t.Fatal("textInput did not clear w.composing")
		}
		if len(cw.imes) != 2 || cw.imes[1].ev != (platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: "你好"}) {
			t.Fatalf("commit forwarded = %+v", cw.imes)
		}
	})

	// Clicking another control while composing: cancels when !CommitsCompositionOnBlur, disables SetTextInput.
	h.do(func() {
		cw.commitsOnBlur = false
		cw.resetForwarded()
		h.w.preeditInput("世界", 3)
	})
	must(t, h.Click("root/other"))
	if h.Focused() != "root/other" {
		t.Fatalf("user click blur during preedit: focused=%q, want root/other", h.Focused())
	}
	h.do(func() {
		if len(cw.imes) != 2 || cw.imes[1].ev != (platform.HostIMEEvent{Kind: platform.HostIMEPreedit, Text: "", Caret: 0}) {
			t.Fatalf("blur cancel forwarded = %+v", cw.imes)
		}
		if ti := cw.lastTextInput(); ti != nil {
			t.Fatalf("blur did not disable SetTextInput: %+v", ti)
		}
	})

	// With CommitsCompositionOnBlur=true: user click blur commits preedit before leaving.
	h.Focus("root/wv")
	h.do(func() {
		cw.commitsOnBlur = true
		cw.resetForwarded()
		h.w.preeditInput("拼音", 6)
	})
	must(t, h.Click("root/other"))
	h.do(func() {
		if len(cw.imes) != 2 || cw.imes[1].ev != (platform.HostIMEEvent{Kind: platform.HostIMECommit, Text: "拼音"}) {
			t.Fatalf("blur commit forwarded = %+v", cw.imes)
		}
	})

	// Page leaving editable state clears composition and disables SetTextInput immediately (0 frame rebuilds).
	h.Focus("root/wv")
	var genBefore uint64
	h.do(func() {
		h.w.preeditInput("测试", 3)
		genBefore = h.w.gen
	})
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:      platform.WebViewEventTextInput,
		TextInput: platform.WebViewTextInput{Active: false},
	})
	h.do(func() {
		if h.w.gen != genBefore {
			t.Errorf("WebViewEventTextInput rebuilt frame: gen %d -> %d", genBefore, h.w.gen)
		}
		if h.w.composing {
			t.Error("Active=false did not clear w.composing")
		}
		if ti := cw.lastTextInput(); ti != nil {
			t.Fatalf("Active=false did not disable SetTextInput: %+v", ti)
		}
	})

	// Re-enable editable state (including Secure), then hide -> SetTextInput(nil).
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:      platform.WebViewEventTextInput,
		TextInput: platform.WebViewTextInput{Active: true, Secure: true},
	})
	h.do(func() {
		ti := cw.lastTextInput()
		if ti == nil || !ti.Secure || ti.CaretH <= 0 {
			t.Fatalf("secure WebView SetTextInput = %+v", ti)
		}
	})
	hideWV = true
	h.nextFrame()
	h.do(func() {
		if ti := cw.lastTextInput(); ti != nil {
			t.Fatalf("hiding WebView did not disable SetTextInput: %+v", ti)
		}
	})

	// Show, re-focus, then Close() -> SetTextInput(nil).
	hideWV = false
	h.nextFrame()
	h.Focus("root/wv")
	h.do(func() {
		if cw.lastTextInput() == nil {
			t.Fatal("re-focused editable WebView did not re-enable SetTextInput")
		}
		(&Cx{w: h.w, view: v}).WebView("wv").Close()
		if ti := cw.lastTextInput(); ti != nil {
			t.Fatalf("Close() did not disable SetTextInput: %+v", ti)
		}
	})
	noErrors(t, h)
}

// BenchmarkWebViewComposited measures steady-state WebViewEventFrame updates
// using double-buffered zero-origin *image.RGBA frames (ADR-090 §6, §10.3).
func BenchmarkWebViewComposited(b *testing.B) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().SizeFull().
			Child(Div().ID("bar").Height(32).Child(Text("Address"))).
			Child(WebView("wv").Width(640).Height(360).Radius(8))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600, compositedHost: cw})
	defer h.Close()

	// Preallocate two 1280x720 RGBA frame buffers (3.69 MiB each); steady-state
	// frames must not allocate per-frame pixel copies.
	bufs := [2]*image.RGBA{
		image.NewRGBA(image.Rect(0, 0, 1280, 720)),
		image.NewRGBA(image.Rect(0, 0, 1280, 720)),
	}
	h.emitHostFrame("root/wv", platform.HostImage{Pixels: bufs[0]})

	b.ReportAllocs()
	runtime.GC()
	for i := 0; b.Loop(); i++ {
		h.do(func() {
			cw.setFrame("root/wv", platform.HostImage{Pixels: bufs[i&1]})
			h.w.hostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventFrame})
			h.w.produceFrame(true)
		})
	}
	h.do(func() {
		if len(h.w.presented.scene.Images) != 1 || !slices.Contains(bufs[:], h.w.presented.scene.Images[0].Src) {
			b.Fatalf("unexpected composited frame image: %+v", h.w.presented.scene.Images)
		}
	})
}

// TestWebViewLazyHostProbe verifies ADR-090 §10.2 / §3.1: applications that
// never mount a WebView must not query SupportsHost or HostIsComposited (which
// would eagerly dlopen libWPEWebKit/libglib on Linux), and mounting a WebView
// triggers probing lazily on demand.
func TestWebViewLazyHostProbe(t *testing.T) {
	showWV := false
	clicks := 0
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Column().Size(320).Gap(8).
			Child(Button("btn", "Click").OnClick(func(cx *Cx) { clicks++ }))
		if showWV {
			root.Child(WebView("wv").Width(200).Height(120))
		}
		return root
	})

	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 320, compositedHost: cw})
	defer h.Close()
	noErrors(t, h)

	must(t, h.Click("root/btn"))
	h.nextFrame()
	if clicks != 1 {
		t.Fatalf("clicks = %d, want 1", clicks)
	}
	if cw.supportQueries != 0 || cw.compositedQueries != 0 || len(cw.syncs) != 0 {
		t.Fatalf("window without WebView probed host capabilities: support=%d composited=%d syncs=%d",
			cw.supportQueries, cw.compositedQueries, len(cw.syncs))
	}

	// Mounting a WebView probes lazily and syncs the host spec.
	showWV = true
	h.nextFrame()
	if cw.supportQueries == 0 || cw.compositedQueries == 0 || len(cw.syncs) == 0 {
		t.Fatalf("mounting WebView did not probe host capabilities: support=%d composited=%d syncs=%d",
			cw.supportQueries, cw.compositedQueries, len(cw.syncs))
	}
	noErrors(t, h)
}

func sameWebPopupCmd(a, b platform.WebViewCommand) bool {
	return a.Kind == b.Kind && a.ReqID == b.ReqID && a.OK == b.OK && a.Index == b.Index && a.Action == b.Action
}

func TestWebViewCompositedOptionMenu(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).Padding(20).Gap(8).
			Child(Button("outside", "Outside")).
			Child(WebView("wv").Width(320).Height(200))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, compositedHost: cw})
	defer h.Close()

	// 1. Open option menu with group header, disabled item, and selectable items.
	h.Focus("root/wv")
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 11,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 16, Y: 24, W: 140, H: 30},
			Items: []platform.WebViewOptionItem{
				{Label: "Fruits", Group: true},
				{Label: "Apple", Selected: true},
				{Label: "Banana", Disabled: true},
				{Label: "Cherry"},
			},
		},
	})
	h.nextFrame()

	if h.Find("root/wv/options") == nil {
		t.Fatal("option menu layer root/wv/options did not mount")
	}
	if h.Focused() != "root/wv/options" {
		t.Fatalf("focused = %q, want root/wv/options", h.Focused())
	}
	opt3 := h.Find("root/wv/options/opt3")
	if opt3 == nil || opt3.Label != "Cherry" {
		t.Fatalf("opt3 = %+v, want Cherry", opt3)
	}
	// Click "Cherry" -> emits WebViewCmdOptionSelect{ReqID:11, OK:true, Index:3}, closes popup, restores focus.
	must(t, h.Click("root/wv/options/opt3"))
	h.nextFrame()
	if h.Find("root/wv/options") != nil {
		t.Fatal("option menu stayed mounted after selecting option")
	}
	if h.Focused() != "root/wv" {
		t.Fatalf("focus after select = %q, want root/wv", h.Focused())
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		if len(cmds) == 0 {
			t.Fatal("expected WebViewCmdOptionSelect command")
		}
		last := cmds[len(cmds)-1]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 11, OK: true, Index: 3}
		if !sameWebPopupCmd(last, want) {
			t.Fatalf("option select cmd = %+v, want %+v", last, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 2. Open again -> keyboard Down skips disabled item -> Enter picks index 3.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 12,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 16, Y: 24, W: 140, H: 30},
			Items: []platform.WebViewOptionItem{
				{Label: "Fruits", Group: true},
				{Label: "Apple", Selected: true},
				{Label: "Banana", Disabled: true},
				{Label: "Cherry"},
			},
		},
	})
	h.nextFrame()
	h.Press("down")
	h.Press("enter")
	h.nextFrame()
	h.do(func() {
		cmds := cw.commands["root/wv"]
		if len(cmds) == 0 {
			t.Fatal("expected keyboard WebViewCmdOptionSelect command")
		}
		last := cmds[len(cmds)-1]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 12, OK: true, Index: 3}
		if !sameWebPopupCmd(last, want) {
			t.Fatalf("keyboard option select cmd = %+v, want %+v", last, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 3. Escape dismisses with OK=false and restores focus to WebView.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 13,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 10, Y: 10, W: 100, H: 24},
			Items:  []platform.WebViewOptionItem{{Label: "One"}, {Label: "Two"}},
		},
	})
	h.nextFrame()
	h.Press("escape")
	h.nextFrame()
	if h.Find("root/wv/options") != nil {
		t.Fatal("Escape did not dismiss option menu")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 13, OK: false, Index: -1}
		if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], want) {
			t.Fatalf("Escape cmd = %+v, want %+v", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 4. Navigation (LoadStart) cancels open option menu cleanly.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 14,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 10, Y: 10, W: 100, H: 24},
			Items:  []platform.WebViewOptionItem{{Label: "One"}},
		},
	})
	h.nextFrame()
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventLoadStart})
	h.nextFrame()
	if h.Find("root/wv/options") != nil {
		t.Fatal("LoadStart did not cancel open option menu")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 14, OK: false, Index: -1}
		if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], want) {
			t.Fatalf("LoadStart cancel cmd = %+v, want %+v", cmds, want)
		}
	})
	noErrors(t, h)
}

func TestWebViewCompositedContextMenu(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).Padding(20).Gap(8).
			Child(Button("outside", "Outside")).
			Child(WebView("wv").Width(320).Height(200))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, compositedHost: cw})
	defer h.Close()

	// 1. Open context menu with action, disabled item, separator, checked item, and submenu.
	h.Focus("root/wv")
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 21,
		ContextMenu: &platform.WebViewContextMenu{
			X: 40, Y: 50,
			Items: []platform.WebViewContextMenuItem{
				{Action: 1, Label: "Copy"},
				{Action: 2, Label: "Paste", Disabled: true},
				{Separator: true},
				{Action: 3, Label: "Loop", Checked: true},
				{Label: "More", Submenu: []platform.WebViewContextMenuItem{
					{Action: 4, Label: "Reload"},
				}},
			},
		},
	})
	h.nextFrame()

	menuNode := h.Find("root/wv/menu")
	if menuNode == nil || menuNode.Role != string(RoleMenu) {
		t.Fatalf("context menu node = %+v, want RoleMenu", menuNode)
	}
	if h.Focused() != "root/wv/menu" {
		t.Fatalf("focused = %q, want root/wv/menu", h.Focused())
	}
	pasteItem := h.Find("root/wv/menu/item1")
	if pasteItem == nil || !pasteItem.Disabled {
		t.Fatalf("Paste item = %+v, want Disabled=true", pasteItem)
	}

	// Click "Copy" -> emits WebViewCmdContextAction{ReqID:21, OK:true, Action:1} and closes menu.
	must(t, h.Click("root/wv/menu/item0"))
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("context menu stayed mounted after choosing item")
	}
	if h.Focused() != "root/wv" {
		t.Fatalf("focus after context action = %q, want root/wv", h.Focused())
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		if len(cmds) == 0 {
			t.Fatal("expected WebViewCmdContextAction command")
		}
		last := cmds[len(cmds)-1]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 21, OK: true, Action: 1}
		if !sameWebPopupCmd(last, want) {
			t.Fatalf("context action cmd = %+v, want %+v", last, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 2. Click outside dismisses context menu with OK=false.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 22,
		ContextMenu: &platform.WebViewContextMenu{
			X: 40, Y: 50,
			Items: []platform.WebViewContextMenuItem{{Action: 9, Label: "Reload"}},
		},
	})
	h.nextFrame()
	must(t, h.Click("root/outside"))
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("outside click did not dismiss context menu")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 22, OK: false, Action: 0}
		if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], want) {
			t.Fatalf("dismiss context cmd = %+v, want %+v", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 3. Process termination closes context menu without sending a command.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 23,
		ContextMenu: &platform.WebViewContextMenu{
			X: 40, Y: 50,
			Items: []platform.WebViewContextMenuItem{{Action: 9, Label: "Reload"}},
		},
	})
	h.nextFrame()
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("Terminated did not close context menu")
	}
	noErrors(t, h)
}

func TestWebViewCompositedPopupsClosedOnModalBlockAndHide(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(360).
			Child(WebView("wv").Absolute().Left(20).Top(20).Size(240))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// Open an option menu, then open a window-modal child dialog -> popup cancels cleanly.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 31,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 10, Y: 10, W: 80, H: 24},
			Items:  []platform.WebViewOptionItem{{Label: "One", Selected: true}},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/options") == nil {
		t.Fatal("option menu did not mount before modal block")
	}

	var modalWin *Window
	h.do(func() {
		modalWin = h.w.app.OpenWindow(WindowOptions{
			Title:  "Modal",
			Parent: h.w.handle,
			Kind:   WindowKindDialog,
			Modal:  WindowModalityWindow,
		}, newView(func(*Cx) Element { return Text("blocking") }))
	})
	h.nextFrame()
	if !h.Blocked() {
		t.Fatal("parent window expected to be modal-blocked")
	}
	if h.Find("root/wv/options") != nil {
		t.Fatal("option menu stayed mounted after modal block")
	}
	var cmds []platform.WebViewCommand
	h.do(func() {
		cmds = append([]platform.WebViewCommand(nil), cw.commands["root/wv"]...)
		cw.commands["root/wv"] = nil
	})
	wantCancel := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 31, OK: false, Index: -1}
	if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], wantCancel) {
		t.Fatalf("modal block cancel cmd = %+v, want %+v", cmds, wantCancel)
	}

	// New option and context menus arriving while modal-blocked are immediately rejected.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 32,
		OptionMenu: &platform.WebViewOptionMenu{
			Items: []platform.WebViewOptionItem{{Label: "Blocked"}},
		},
	})
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 33,
		ContextMenu: &platform.WebViewContextMenu{
			Items: []platform.WebViewContextMenuItem{{Action: 1, Label: "Copy"}},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/options") != nil || h.Find("root/wv/menu") != nil {
		t.Fatal("popups mounted while window was modal-blocked")
	}
	h.do(func() {
		cmds = append([]platform.WebViewCommand(nil), cw.commands["root/wv"]...)
		cw.commands["root/wv"] = nil
		modalWin.Close()
	})
	wantOpt := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 32, OK: false, Index: -1}
	wantCtx := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 33, OK: false}
	if len(cmds) != 2 || !sameWebPopupCmd(cmds[0], wantOpt) || !sameWebPopupCmd(cmds[1], wantCtx) {
		t.Fatalf("blocked popup reject cmds = %+v, want [%+v %+v]", cmds, wantOpt, wantCtx)
	}
	h.nextFrame()
	if h.Blocked() {
		t.Fatal("parent window still blocked after modal close")
	}

	// Hiding the window cancels an open WebView context menu and sends OK=false
	// so re-activating the window does not resurrect a stale popup.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 34,
		ContextMenu: &platform.WebViewContextMenu{
			Items: []platform.WebViewContextMenuItem{{Action: 1, Label: "Copy"}},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/menu") == nil {
		t.Fatal("context menu did not mount after modal unblock")
	}
	h.do(func() {
		cw.commands["root/wv"] = nil
		h.w.handle.Hide()
		cmds = append([]platform.WebViewCommand(nil), cw.commands["root/wv"]...)
	})
	wantHide := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 34, OK: false}
	if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], wantHide) {
		t.Fatalf("hide cancel cmd = %+v, want %+v", cmds, wantHide)
	}
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("context menu stayed mounted after window Hide")
	}
	h.do(func() { h.w.handle.Activate() })
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("stale context menu resurrected after Activate")
	}
	noErrors(t, h)
}

func TestWebViewCompositedOptionMenuAllDisabledNavigation(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(360).
			Child(WebView("wv").Width(240).Height(160))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	h.Focus("root/wv")
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 41,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 10, Y: 10, W: 120, H: 24},
			Items: []platform.WebViewOptionItem{
				{Label: "Header", Group: true},
				{Label: "OptA", Disabled: true},
				{Label: "OptB", Disabled: true},
			},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/options") == nil {
		t.Fatal("all-disabled option menu did not mount")
	}

	// Up/Down/Home/End/Enter must not out-of-bounds ScrollIntoView or activate disabled options.
	for _, key := range []string{"up", "down", "home", "end", "enter", "space"} {
		must(t, h.Press(key))
	}
	h.nextFrame()
	noErrors(t, h)
	h.do(func() {
		if len(cw.commands["root/wv"]) != 0 {
			t.Fatalf("all-disabled navigation emitted commands: %+v", cw.commands["root/wv"])
		}
		if st := h.w.hosts["root/wv"]; st == nil || st.optMenu == nil || st.optMenu.active != -1 {
			t.Fatalf("unexpected active index on all-disabled menu: %+v", st)
		}
	})

	must(t, h.Press("escape"))
	h.nextFrame()
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 41, OK: false, Index: -1}
		if len(cmds) != 1 || !sameWebPopupCmd(cmds[0], want) {
			t.Fatalf("escape cmds = %+v, want [%+v]", cmds, want)
		}
	})
	noErrors(t, h)
}

func TestWebViewCompositedPopupsVisibilityDisabledAndEmptyContextPruning(t *testing.T) {
	disabled := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(360).
			Child(WebView("wv").Width(240).Height(160).Disabled(disabled))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// 1. Disabling WebView cancels an open popup immediately (no zombie resurrection on re-enable).
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 51,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 10, Y: 10, W: 100, H: 24},
			Items:  []platform.WebViewOptionItem{{Label: "One", Selected: true}},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/options") == nil {
		t.Fatal("option menu did not mount before disable")
	}

	disabled = true
	h.nextFrame()
	if h.Find("root/wv/options") != nil {
		t.Fatal("option menu stayed mounted after WebView Disabled(true)")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 51, OK: false, Index: -1}
		if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], want) {
			t.Fatalf("disable cancel cmd = %+v, want %+v", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// New events while disabled are rejected immediately.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 52,
		ContextMenu: &platform.WebViewContextMenu{
			Items: []platform.WebViewContextMenuItem{{Action: 1, Label: "Copy"}},
		},
	})
	disabled = false
	h.nextFrame()
	if h.Find("root/wv/options") != nil || h.Find("root/wv/menu") != nil {
		t.Fatal("disabled-rejected popup resurrected after re-enable")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 52, OK: false}
		if len(cmds) != 1 || !sameWebPopupCmd(cmds[0], want) {
			t.Fatalf("disabled context reject cmds = %+v, want [%+v]", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 2. Context menu containing only separators or empty submenus is pruned and immediately answered OK=false.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 53,
		ContextMenu: &platform.WebViewContextMenu{
			X: 20, Y: 20,
			Items: []platform.WebViewContextMenuItem{
				{Separator: true},
				{Label: "EmptySub", Submenu: []platform.WebViewContextMenuItem{{Separator: true}}},
			},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("empty/separator-only context menu mounted")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 53, OK: false}
		if len(cmds) != 1 || !sameWebPopupCmd(cmds[0], want) {
			t.Fatalf("empty-pruned context reject cmds = %+v, want [%+v]", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 3. Stopped WebView rejects incoming popup events immediately.
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
	h.do(func() {
		if st := h.w.hosts["root/wv"]; st == nil || !st.stopped {
			t.Fatalf("expected stopped=true after repeated termination, got %+v", st)
		}
		cw.commands["root/wv"] = nil
	})
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 54,
		OptionMenu: &platform.WebViewOptionMenu{
			Items: []platform.WebViewOptionItem{{Label: "Stopped"}},
		},
	})
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 54, OK: false, Index: -1}
		if len(cmds) != 1 || !sameWebPopupCmd(cmds[0], want) {
			t.Fatalf("stopped WebView popup reject cmds = %+v, want [%+v]", cmds, want)
		}
	})
	noErrors(t, h)
}

func TestWebViewCompositedPopupsSameWindowModalIsolationAndZOrder(t *testing.T) {
	showDialog := false
	showLayerWV := false
	v := newView(func(cx *Cx) Element {
		root := Div().ID("root").Size(400).
			Child(WebView("wv").Absolute().Left(20).Top(20).Size(240))
		if showLayerWV {
			root.Child(Anchored(Div().ID("pop").Size(160).Child(WebView("pop_wv").Size(120))).Position(30, 30))
		}
		if showDialog {
			root.Child(Dialog("dlg").Title("Modal").
				Content(WebView("modal_wv").Size(120)).
				Cancel("Close", func(cx *Cx) { showDialog = false }))
		}
		return root
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// 1. Open context menu on background WebView, then open a same-window Dialog.
	// On the transition frame itself, the background popup layer MUST sit before
	// the Dialog scrim, and prepareHosts immediately cancels it with OK=false.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 61,
		ContextMenu: &platform.WebViewContextMenu{
			X: 30, Y: 30,
			Items: []platform.WebViewContextMenuItem{{Action: 1, Label: "Inspect"}},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/menu") == nil {
		t.Fatal("background context menu did not mount")
	}

	showDialog = true
	h.do(func() {
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		kids := h.w.presented.root.children
		scrimIdx, popupIdx := -1, -1
		for i, c := range kids {
			if c.layer != nil && c.layer.scrim && scrimIdx < 0 {
				scrimIdx = i
			}
			if h.w.presented.contains(c, h.w.presented.byID.get("root/wv/menu")) {
				popupIdx = i
			}
		}
		if scrimIdx < 0 {
			t.Fatalf("expected Dialog scrim layer in transition frame")
		}
		if popupIdx >= 0 && popupIdx >= scrimIdx {
			t.Fatalf("background WebView popup (idx=%d) rendered above Dialog scrim (idx=%d)", popupIdx, scrimIdx)
		}
	})
	h.Settle()

	if h.Find("root/wv/menu") != nil {
		t.Fatal("background context menu survived same-window Dialog")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 61, OK: false}
		if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], want) {
			t.Fatalf("same-window modal cancel cmd = %+v, want %+v", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 2. Incoming popup events on background WebView while same-window Dialog is open are rejected.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 62,
		OptionMenu: &platform.WebViewOptionMenu{
			Items: []platform.WebViewOptionItem{{Label: "Blocked"}},
		},
	})
	h.nextFrame()
	if h.Find("root/wv/options") != nil {
		t.Fatal("background option menu mounted while same-window Dialog is open")
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdOptionSelect, ReqID: 62, OK: false, Index: -1}
		if len(cmds) != 1 || !sameWebPopupCmd(cmds[0], want) {
			t.Fatalf("same-window modal reject cmds = %+v, want [%+v]", cmds, want)
		}
		cw.commands["root/wv"] = nil
	})

	// 3. WebView inside the active Dialog is unblocked and can open popups above the scrim.
	h.emitHostEvent("root/dlg/body/modal_wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 63,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 5, Y: 5, W: 80, H: 24},
			Items:  []platform.WebViewOptionItem{{Label: "InsideModal", Selected: true}},
		},
	})
	h.nextFrame()
	if h.Find("root/dlg/body/modal_wv/options") == nil {
		t.Fatal("modal-child WebView option menu did not mount")
	}

	// Dismissing Dialog closes cleanly without resurrecting background popup.
	showDialog = false
	h.nextFrame()
	if h.Find("root/wv/menu") != nil || h.Find("root/wv/options") != nil || h.Find("root/dlg/body/modal_wv/options") != nil {
		t.Fatal("stale popup appeared after closing Dialog")
	}

	// 4. WebView inside a non-modal Anchored layer declared before Dialog also
	// orders its popup layer before the trailing Dialog scrim on transition frames.
	showLayerWV = true
	h.nextFrame()
	h.emitHostEvent("root/pop/pop_wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 64,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 5, Y: 5, W: 80, H: 24},
			Items:  []platform.WebViewOptionItem{{Label: "LayerOpt", Selected: true}},
		},
	})
	h.nextFrame()
	if h.Find("root/pop/pop_wv/options") == nil {
		t.Fatal("non-modal layer WebView option menu did not mount")
	}
	showDialog = true
	h.do(func() {
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
		kids := h.w.presented.root.children
		scrimIdx, popupIdx := -1, -1
		for i, c := range kids {
			if c.layer != nil && c.layer.scrim && scrimIdx < 0 {
				scrimIdx = i
			}
			if h.w.presented.contains(c, h.w.presented.byID.get("root/pop/pop_wv/options")) {
				popupIdx = i
			}
		}
		if scrimIdx < 0 {
			t.Fatalf("expected trailing Dialog scrim layer")
		}
		if popupIdx >= 0 && popupIdx >= scrimIdx {
			t.Fatalf("non-modal layer WebView popup (idx=%d) rendered above trailing Dialog scrim (idx=%d)", popupIdx, scrimIdx)
		}
	})
	h.Settle()
	if h.Find("root/pop/pop_wv/options") != nil {
		t.Fatal("non-modal layer WebView option menu survived trailing Dialog")
	}
	noErrors(t, h)
}

func TestWebViewCompositedContextMenuDuringIMEPreedit(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(360).
			Child(WebView("wv").Width(240).Height(160))
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 360, verifyIncremental: true, compositedHost: cw})
	defer h.Close()

	// Focus WebView and enter Chinese IME preedit composition.
	h.Focus("root/wv")
	h.do(func() {
		h.w.preeditInput("中文", 6)
		if !h.w.composing {
			t.Fatal("expected w.composing = true")
		}
		cw.resetForwarded()
	})

	// Right-click opens context menu while composing -> leavePreedit ends composition,
	// moves focus into the menu, and arrow/Escape keys control the menu normally.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventContextMenu,
		ReqID: 71,
		ContextMenu: &platform.WebViewContextMenu{
			X: 40, Y: 40,
			Items: []platform.WebViewContextMenuItem{
				{Action: 10, Label: "Copy"},
				{Action: 11, Label: "Paste"},
			},
		},
	})
	h.nextFrame()

	h.do(func() {
		if h.w.composing {
			t.Fatal("w.composing stayed true after opening context menu")
		}
	})
	if h.Focused() != "root/wv/menu" {
		t.Fatalf("focused = %q, want root/wv/menu", h.Focused())
	}

	must(t, h.Press("down"))
	h.nextFrame()
	h.do(func() {
		st := h.w.hosts["root/wv"]
		if st == nil || st.ctxMenu == nil || st.ctxMenu.ms == nil || st.ctxMenu.ms.active != 0 {
			t.Fatalf("arrow down did not highlight first context item: %+v", st)
		}
	})

	must(t, h.Press("escape"))
	h.nextFrame()
	if h.Find("root/wv/menu") != nil {
		t.Fatal("Escape did not close context menu opened during preedit")
	}
	if h.Focused() != "root/wv" {
		t.Fatalf("focused after Escape = %q, want root/wv", h.Focused())
	}
	h.do(func() {
		cmds := cw.commands["root/wv"]
		want := platform.WebViewCommand{Kind: platform.WebViewCmdContextAction, ReqID: 71, OK: false}
		if len(cmds) == 0 || !sameWebPopupCmd(cmds[len(cmds)-1], want) {
			t.Fatalf("Escape cancel cmd = %+v, want %+v", cmds, want)
		}
	})
	noErrors(t, h)
}

func TestWebViewCompositedSnapshotOwnership(t *testing.T) {
	const id = "root/wv"
	show, private := true, true
	script := "old"
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(newView(func(*Cx) Element {
		d := Div().ID("root").Size(100)
		if show {
			wv := WebView("wv").Size(80).Script(script).KeepAlive()
			if private {
				wv.Private().Ephemeral()
			}
			d.Child(wv)
		}
		return d
	}), HeadlessOptions{compositedHost: cw, verifyIncremental: true})
	defer h.Close()
	old := image.NewRGBA(image.Rect(0, 0, 8, 8))
	h.emitHostFrame(id, platform.HostImage{Pixels: old})
	h.emitHostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventTitle, Title: "private"})
	h.emitHostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventNavigate, URL: "https://private.example/"})
	var key uint64
	h.do(func() {
		if imgs := h.w.presented.scene.Images; len(imgs) == 1 && imgs[0].HostPrivate {
			key = imgs[0].Key
		} else {
			t.Errorf("expected one private image before hiding, got %+v", imgs)
		}
	})
	show = false
	h.nextFrame()
	show = true
	h.nextFrame()
	h.do(func() {
		imgs := h.w.presented.scene.Images
		if len(imgs) != 1 || imgs[0].Key != key || imgs[0].Src != old || !imgs[0].HostPrivate {
			t.Errorf("same-config KeepAlive lost its private image: %+v", imgs)
		}
	})
	// The platform still has the old buffer until the new frame is committed.
	for _, change := range []func(){func() { private = false }, func() { script = "new" }} {
		before := cw.snapshotCalls
		change()
		h.nextFrame()
		h.do(func() {
			f := h.w.presented
			n := f.byID.get(id)
			if cw.snapshotCalls != before || len(f.scene.Images) != 0 || n.label != "" || n.value != "" {
				t.Errorf("replacement read previous host: calls=%d images=%d label=%q value=%q", cw.snapshotCalls-before, len(f.scene.Images), n.label, n.value)
			}
		})
		fresh := image.NewRGBA(old.Bounds())
		h.emitHostFrame(id, platform.HostImage{Pixels: fresh})
		h.do(func() {
			imgs := h.w.presented.scene.Images
			if len(imgs) != 1 || imgs[0].Src != fresh || imgs[0].HostPrivate || imgs[0].Key == key {
				t.Errorf("replacement did not paint its own image: %+v", imgs)
			} else {
				key = imgs[0].Key
			}
		})
	}
	noErrors(t, h)
}

func TestWebViewExplicitCloseStopsPendingAndSetCursorMoves(t *testing.T) {
	// 1. Ancestor OnPointerMove closing child WebView suppresses subsequent HostPointer(Move) and hostHoverID.
	cw := newHeadlessCompositedWindow()
	closeInMove := false
	v := newView(func(*Cx) Element {
		return Div().ID("root").Size(300).Child(
			Div().ID("parent").Size(240).
				OnPointerMove(func(cx *Cx, _ PointerEvent) {
					if closeInMove {
						closeInMove = false
						cx.WebView("wv").Close()
					}
				}).
				Child(WebView("wv").KeepAlive().Width(200).Height(140)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
	defer h.Close()

	wp := mustBounds(t, h, "root/parent/wv").Center()
	h.HoverAt(wp.X, wp.Y)
	h.do(func() {
		cw.resetForwarded()
		closeInMove = true
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: wp.X + 4, Y: wp.Y})
		for _, ev := range cw.pointers {
			if ev.id == "root/parent/wv" && ev.ev.Kind == platform.PointerMove {
				t.Fatalf("forwarded HostPointer(Move) after ancestor OnPointerMove closed WebView: %+v", cw.pointers)
			}
		}
		if h.w.interact.hostHoverID() != "" {
			t.Fatalf("leaked hostHoverID=%q after WebView.Close()", h.w.interact.hostHoverID())
		}
	})
	noErrors(t, h)

	// 2. Active host capture: SetCursor outbound closing WebView suppresses subsequent HostPointer(Move).
	var forwarded []*platform.PointerEvent
	closeInSetCursor := false
	var win *Window
	var view2 View
	plat := &pcTestPlatform{
		supportsHost:   true,
		compositedHost: true,
		onSetCursor: func(platform.Cursor) {
			if closeInSetCursor {
				closeInSetCursor = false
				(&Cx{w: win.rt, view: view2}).WebView("wv").Close()
			}
		},
		onHostPointer: func(id string, ev platform.PointerEvent) {
			if id == "root/wv" {
				cp := ev
				forwarded = append(forwarded, &cp)
			}
		},
	}
	app := newApp(plat, pcTestFonts(t))
	app.SetQuitOnLastWindowClosed(false)
	defer app.shutdown()

	view2 = newView(func(*Cx) Element {
		return Div().ID("root").Size(300).Child(
			WebView("wv").KeepAlive().Cursor(CursorPointer).Width(200).Height(140),
		)
	})
	win = app.OpenWindow(WindowOptions{Width: 300, Height: 300}, view2)
	win.rt.produceFrame(true)

	p2 := win.rt.presentedNode("root/wv").bounds.Center()
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p2.X, Y: p2.Y})
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerDown, Button: platform.ButtonLeft, X: p2.X, Y: p2.Y, Clicks: 1})
	forwarded = nil
	closeInSetCursor = true
	win.rt.pointer(platform.PointerEvent{Kind: platform.PointerMove, X: p2.X + 5, Y: p2.Y})
	for _, ev := range forwarded {
		if ev.Kind == platform.PointerMove {
			t.Fatalf("forwarded HostPointer(Move) after SetCursor closed WebView: %+v", ev)
		}
	}
	if win.rt.interact.host.captureID != "" || win.rt.interact.host.hoverID != "" {
		t.Fatalf("leaked host session after SetCursor WebView.Close(): capture=%q hover=%q",
			win.rt.interact.host.captureID, win.rt.interact.host.hoverID)
	}
}
