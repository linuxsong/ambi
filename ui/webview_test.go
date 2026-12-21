package ui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type webViewVisibilityWindow struct {
	*headlessCompositedWindow
	platform.GeometryWindow
	occluded bool
}

func (w *webViewVisibilityWindow) Occluded() bool { return w.occluded }

func TestWebViewWindowVisibility(t *testing.T) {
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Child(WebView("web").Size(100))
	}), HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
	defer h.Close()
	h.Focus("web")
	h.do(func() {
		w := h.w
		g := &geomTestWindow{normalW: 300, normalH: 300}
		win := &webViewVisibilityWindow{headlessCompositedWindow: cw, GeometryWindow: g}
		w.plat = win
		handler := (*platformHandler)(w)
		check := func(visible bool) {
			t.Helper()
			spec := cw.syncs[len(cw.syncs)-1][0]
			if spec.Visible() != visible || spec.Mode != platform.HostLive || !spec.Focus || w.presented.hostSpecs[0].WindowHidden {
				t.Fatalf("want visible=%v with unchanged layout and focus, got %+v", visible, spec)
			}
		}
		check(true)
		handler.VisibilityChanged(false)
		check(false)
		w.syncHosts(w.presented.hostSpecs)
		check(false)
		g.state = platform.WindowStateMinimized
		handler.StateChanged()
		handler.VisibilityChanged(true)
		check(false)
		g.state = platform.WindowStateNormal
		handler.StateChanged()
		check(true)
		win.occluded = true
		handler.Resized(w.width, w.height, w.scale)
		check(false)
		win.occluded = false
		handler.Resized(w.width, w.height, w.scale)
		check(true)
		w.plat = cw
	})
}

// TestWebViewIDRules verifies that WebView requires a non-empty ID without
// slashes and rejects duplicate sibling IDs.
func TestWebViewIDRules(t *testing.T) {
	t.Run("empty_id", func(t *testing.T) {
		h := NewHeadless(newView(func(cx *Cx) Element {
			return Div().Child(WebView(""))
		}), HeadlessOptions{})
		defer h.Close()
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "non-empty ID") {
			t.Fatalf("expected non-empty ID error, got %v", errs)
		}
	})

	t.Run("slash_in_id", func(t *testing.T) {
		h := NewHeadless(newView(func(cx *Cx) Element {
			return Div().Child(WebView("bad/id"))
		}), HeadlessOptions{})
		defer h.Close()
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "contains '/'") {
			t.Fatalf("expected slash ID error, got %v", errs)
		}
	})

	t.Run("duplicate_sibling_id", func(t *testing.T) {
		h := NewHeadless(newView(func(cx *Cx) Element {
			return Div().Column().
				Child(WebView("dup").Size(100)).
				Child(WebView("dup").Size(100))
		}), HeadlessOptions{})
		defer h.Close()
		errs := h.Errors()
		if len(errs) == 0 || !strings.Contains(errs[0].Error(), "duplicate element ID") {
			t.Fatalf("expected duplicate ID error, got %v", errs)
		}
	})
}

func TestWebViewHostIDResolution(t *testing.T) {
	exact := false
	v := newView(func(*Cx) Element {
		d := Div().Column().Child(
			Div().ID("left").Child(WebView("page").Size(40)),
			Div().ID("right").Child(WebView("page").Size(40), WebView("only").Size(40)),
		)
		if exact {
			d.Child(WebView("page").Size(40))
		}
		return d
	})
	h := headless(t, v)
	var ambiguous *WebViewHandle
	h.do(func() {
		cx := &Cx{w: h.w, scoped: true, scope: "left"}
		cx.WebView("right/page").PostMessage("exact")
		cx.WebView("page").PostMessage("scoped")
		cx.WebView("only").PostMessage("unique")
		ambiguous = (&Cx{w: h.w, view: v}).WebView("page")
		ambiguous.Reload()
	})
	errs := h.Errors()
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "ambiguous WebView") || !strings.Contains(errs[0].Error(), "page") {
		t.Fatalf("expected one ambiguous ID diagnostic, got %v", errs)
	}
	update(h, v, func() { exact = true })
	h.do(func() {
		ambiguous.Reload() // A rejected handle must not retarget a later exact ID.
		(&Cx{w: h.w, scoped: true, scope: "left"}).WebView("page").PostMessage("root")
	})
	for id, want := range map[string]string{
		"left/page": "scoped", "right/page": "exact", "right/only": "unique", "page": "root",
	} {
		if got := h.hostCommands(id); len(got) != 1 || got[0].Kind != platform.WebViewCmdPostMessage || got[0].Data != want {
			t.Errorf("commands for %q = %+v, want one message %q", id, got, want)
		}
	}
	if errs := h.Errors(); len(errs) != 1 {
		t.Errorf("unexpected diagnostics: %v", errs)
	}
}

// TestWebViewSnapshotOcclusion verifies switching to HostSnapshot when
// occluded by AnchoredElement (normal and PassThrough tooltip), Modal (outside vs
// inside), Toast, and drag preview.
func TestWebViewSnapshotOcclusion(t *testing.T) {
	t.Run("anchored_and_passthrough", func(t *testing.T) {
		showPopup := false
		showTooltip := false
		showNonOverlapping := false
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Size(400)
			trigger := Div().ID("trig").Width(100).Height(30)
			if showPopup {
				trigger.Child(Anchored(Div().ID("pop").Width(120).Height(120).Background(RGB(0x222222))))
			}
			if showTooltip {
				trigger.Child(Anchored(Div().ID("tip").Width(120).Height(120).Background(RGB(0x333333))).PassThrough())
			}
			if showNonOverlapping {
				trigger.Child(Anchored(Div().ID("far").Width(50).Height(20).Background(RGB(0x444444))).Position(320, 320))
			}
			return root.
				Child(trigger).
				Child(WebView("wv").Width(200).Height(200))
		})
		h := headless(t, v)
		spec, ok := h.hostSpec("root/wv")
		if !ok || spec.Mode != platform.HostLive {
			t.Fatalf("initial spec = %+v, ok=%v; want HostLive", spec, ok)
		}

		// Non-overlapping anchored layer keeps WebView in HostLive.
		showNonOverlapping = true
		h.nextFrame()
		if spec, _ = h.hostSpec("root/wv"); spec.Mode != platform.HostLive {
			t.Fatalf("non-overlapping anchored layer switched mode to %v, want HostLive", spec.Mode)
		}
		showNonOverlapping = false

		// Overlapping anchored layer switches WebView to HostSnapshot.
		showPopup = true
		h.nextFrame()
		if spec, _ = h.hostSpec("root/wv"); spec.Mode != platform.HostSnapshot {
			t.Fatalf("overlapping anchored layer mode = %v, want HostSnapshot", spec.Mode)
		}
		showPopup = false
		h.nextFrame()
		if spec, _ = h.hostSpec("root/wv"); spec.Mode != platform.HostLive {
			t.Fatalf("after closing anchored layer mode = %v, want HostLive", spec.Mode)
		}

		// Overlapping PassThrough anchored layer (tooltip) also switches to HostSnapshot.
		showTooltip = true
		h.nextFrame()
		if spec, _ = h.hostSpec("root/wv"); spec.Mode != platform.HostSnapshot {
			t.Fatalf("overlapping PassThrough layer mode = %v, want HostSnapshot", spec.Mode)
		}
		noErrors(t, h)
	})

	t.Run("modal_outside_and_inside", func(t *testing.T) {
		modalOpen := false
		wvInsideModal := false
		v := newView(func(cx *Cx) Element {
			root := Div().ID("root").Column().Size(400).
				Child(WebView("bg_wv").Width(200).Height(150))
			if modalOpen {
				dialog := Div().ID("dlg").Modal().Width(300).Height(250).
					Child(Button("ok", "OK"))
				if wvInsideModal {
					dialog.Child(WebView("modal_wv").Width(160).Height(120))
				}
				root.Child(Anchored(dialog).Position(50, 50))
			}
			return root
		})
		h := headless(t, v)
		if spec, _ := h.hostSpec("root/bg_wv"); spec.Mode != platform.HostLive {
			t.Fatalf("initial bg_wv mode = %v, want HostLive", spec.Mode)
		}

		modalOpen = true
		wvInsideModal = true
		h.nextFrame()
		if spec, _ := h.hostSpec("root/bg_wv"); spec.Mode != platform.HostSnapshot {
			t.Fatalf("bg_wv outside modal mode = %v, want HostSnapshot", spec.Mode)
		}
		if spec, ok := h.hostSpec("root/dlg/modal_wv"); !ok || spec.Mode != platform.HostLive {
			t.Fatalf("modal_wv inside modal spec = %+v, ok=%v; want HostLive", spec, ok)
		}
		noErrors(t, h)
	})

	t.Run("toast_intersection", func(t *testing.T) {
		var triggerToast func()
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(400).
				Child(Button("btn", "Toast").OnClick(func(cx *Cx) {
					cx.Toast(Toast{Text: "Saved successfully"})
				})).
				Child(WebView("wv").Width(400).Height(360))
		})
		_ = triggerToast
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, ManualClock: true})
		defer h.Close()
		if spec, _ := h.hostSpec("root/wv"); spec.Mode != platform.HostLive {
			t.Fatalf("before toast mode = %v, want HostLive", spec.Mode)
		}
		h.Click("root/btn")
		if spec, _ := h.hostSpec("root/wv"); spec.Mode != platform.HostSnapshot {
			t.Fatalf("while toast overlaps mode = %v, want HostSnapshot", spec.Mode)
		}
		noErrors(t, h)
	})

	t.Run("drag_preview_intersection", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(10).Padding(10).Size(400).
				Child(Div().ID("chip").Width(80).Height(40).Background(RGB(0x446688)).Draggable("item")).
				Child(WebView("wv").Width(200).Height(200))
		})
		h := headless(t, v)
		if spec, _ := h.hostSpec("root/wv"); spec.Mode != platform.HostLive {
			t.Fatalf("before drag mode = %v, want HostLive", spec.Mode)
		}
		// Start dragging "chip" from (30, 30) down onto the WebView at (80, 120).
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 30, Y: 30, Button: platform.PointerButtonPrimary, Clicks: 1})
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 80, Y: 120})
		})
		h.Settle()
		if spec, _ := h.hostSpec("root/wv"); spec.Mode != platform.HostSnapshot {
			t.Fatalf("during overlapping drag preview mode = %v, want HostSnapshot", spec.Mode)
		}
		h.do(func() {
			h.w.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 80, Y: 120, Button: platform.PointerButtonPrimary, Clicks: 1})
		})
		h.Settle()
		if spec, _ := h.hostSpec("root/wv"); spec.Mode != platform.HostLive {
			t.Fatalf("after drag release mode = %v, want HostLive", spec.Mode)
		}
		noErrors(t, h)
	})
}

func TestWebViewOcclusionUsesVisibleIntersections(t *testing.T) {
	h := NewHeadless(newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(300).
			Child(Div().ID("sc").Column().Width(200).Height(100).OverflowYScroll().
				Child(Div().Height(60).Shrink(0)).
				Child(WebView("wv").Width(180).Height(80).Shrink(0))).
			Child(Anchored(Div().Width(40).Height(50)).Position(20, 40)).
			Child(Anchored(Div().Width(50).Height(40)).Position(140, 80).PassThrough()).
			Child(Anchored(Div().Width(180).Height(20)).Position(0, 110))
	}), HeadlessOptions{Width: 300, Height: 300})
	defer h.Close()

	// The first two layers cross different edges of Clip. The third only
	// overlaps the portion of the host that the scroll container clips out.
	spec, ok := h.hostSpec("root/sc/wv")
	want := platform.Rect{X: 20, Y: 60, W: 160, H: 40}
	if !ok || spec.Mode != platform.HostSnapshot || spec.Occlude != want {
		t.Fatalf("clipped occlusion = %+v (found %v), want HostSnapshot with %+v", spec, ok, want)
	}
	noErrors(t, h)
}

// TestWebViewHiddenAndClipping verifies switching to HostHidden when scrolled
// completely out of view or when an ancestor is hidden, and partial clipping
// in HostLive mode.
func TestWebViewHiddenAndClipping(t *testing.T) {
	hideParent := false
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(300).
			Child(Div().ID("sc").Column().Width(200).Height(100).OverflowYScroll().Hidden(hideParent).
				Child(Div().Height(60).Shrink(0)).
				Child(WebView("wv").Width(180).Height(80).Shrink(0)).
				Child(Div().Height(300).Shrink(0)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300})
	defer h.Close()

	// At scrollY=0, WebView is at Y=[60..140] inside sc [0..100]: partially clipped [60..100].
	spec, ok := h.hostSpec("root/sc/wv")
	if !ok || spec.Mode != platform.HostLive {
		t.Fatalf("partially clipped spec = %+v, ok=%v; want HostLive", spec, ok)
	}
	wantRect := platform.Rect{X: 0, Y: 60, W: 180, H: 80}
	wantClip := platform.Rect{X: 0, Y: 60, W: 180, H: 40}
	if spec.Rect != wantRect || spec.Clip != wantClip {
		t.Fatalf("partially clipped Rect=%+v Clip=%+v, want Rect=%+v Clip=%+v", spec.Rect, spec.Clip, wantRect, wantClip)
	}

	// Scroll down by 160px so WebView (at 60..140 in content) moves to Y=[-100..-20], completely out of view.
	h.Scroll("root/sc", 160)
	spec, ok = h.hostSpec("root/sc/wv")
	if !ok || spec.Mode != platform.HostHidden || !spec.Clip.Empty() {
		t.Fatalf("scrolled out of view spec = %+v, ok=%v; want HostHidden with empty Clip", spec, ok)
	}

	// Scroll back to 0: returns to HostLive.
	h.Scroll("root/sc", -160)
	if spec, _ = h.hostSpec("root/sc/wv"); spec.Mode != platform.HostLive {
		t.Fatalf("scrolled back in view mode = %v, want HostLive", spec.Mode)
	}

	// Hide ancestor: switches to HostHidden with empty Clip.
	hideParent = true
	h.nextFrame()
	spec, ok = h.hostSpec("root/sc/wv")
	if !ok || spec.Mode != platform.HostHidden || !spec.Clip.Empty() {
		t.Fatalf("hidden ancestor spec = %+v, ok=%v; want HostHidden with empty Clip", spec, ok)
	}
	noErrors(t, h)
}

// TestWebViewAnimations verifies that pure position translation animations keep
// HostLive while updating Rect/Clip every frame, whereas size or opacity
// animations switch to HostSnapshot during the animation and return to HostLive
// when settled.
func TestWebViewAnimations(t *testing.T) {
	offsetX := float32(0)
	width := float32(160)
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(400).
			Child(Div().ID("drawer").Absolute().Left(offsetX).Top(20).Width(width).Height(120).
				AnimateLayout().Transition(200 * time.Millisecond).Ease(Linear).
				Child(WebView("wv").Width(width).Height(120).AnimateLayout().Transition(200 * time.Millisecond).Ease(Linear)))
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, ManualClock: true})
	defer h.Close()

	// Pure translation: move Left from 0 to 100.
	offsetX = 100
	h.nextFrame()
	h.Advance(100 * time.Millisecond)
	spec, ok := h.hostSpec("root/drawer/wv")
	if !ok || spec.Mode != platform.HostLive {
		t.Fatalf("mid-translation spec = %+v; want HostLive", spec)
	}
	if spec.Rect.X <= 10 || spec.Rect.X >= 90 || spec.Clip.X != spec.Rect.X {
		t.Fatalf("mid-translation Rect=%+v Clip=%+v; expected X near 50", spec.Rect, spec.Clip)
	}
	h.Advance(150 * time.Millisecond)
	spec, _ = h.hostSpec("root/drawer/wv")
	if spec.Mode != platform.HostLive || spec.Rect.X != 100 {
		t.Fatalf("settled translation spec = %+v; want HostLive at X=100", spec)
	}

	// Size change animation: change Width from 160 to 260.
	width = 260
	h.nextFrame()
	h.Advance(100 * time.Millisecond)
	spec, _ = h.hostSpec("root/drawer/wv")
	if spec.Mode != platform.HostSnapshot {
		t.Fatalf("mid-resize mode = %v; want HostSnapshot", spec.Mode)
	}
	h.Advance(150 * time.Millisecond)
	spec, _ = h.hostSpec("root/drawer/wv")
	if spec.Mode != platform.HostLive || spec.Rect.W != 260 {
		t.Fatalf("settled resize spec = %+v; want HostLive with W=260", spec)
	}
	noErrors(t, h)
}

func TestWebViewZeroScale(t *testing.T) {
	for _, composited := range []bool{false, true} {
		t.Run(fmt.Sprintf("composited=%t", composited), func(t *testing.T) {
			var scale, decoration Value[float32]
			scale.Set(1)
			decoration.Set(1)
			v := newView(func(*Cx) Element {
				return Column(
					Div().ScaleEffect(0).Child(WebView("static").Size(40)),
					Div().ScaleEffectFrom(&scale).Child(WebView("bound").Size(40)),
					WebView("override").Size(40).ScaleEffect(0).ScaleEffectFrom(&scale),
					Div().Size(20).Background(red).ScaleEffectFrom(&decoration),
				)
			})
			cw := newHeadlessCompositedWindow()
			cw.composited = composited
			cw.setFrame("override", platform.HostImage{Pixels: newCompositedRGBA(4, 4, color.RGBA{R: 255, A: 255})})
			h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 200, verifyIncremental: true, compositedHost: cw})
			defer h.Close()
			h.emitHostEvent("override", platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
			var syncs int
			h.do(func() { syncs = len(cw.syncs) })
			for i, value := range []float32{1, 0, 1} {
				h.do(func() { scale.Set(value) })
				noErrors(t, h)
				for _, id := range []string{"static", "bound", "override"} {
					want := platform.HostLive
					if id == "static" || value == 0 {
						want = platform.HostHidden
					}
					spec, ok := h.hostSpec(id)
					if !ok || spec.Mode != want || spec.Visible() != (want == platform.HostLive) || spec.Clip.Empty() != (want == platform.HostHidden) {
						t.Fatalf("scale %v: %s spec = %+v, want mode %v", value, id, spec, want)
					}
				}
				h.do(func() {
					if len(cw.syncs) != syncs+i || i > 0 && h.w.presented.repainted {
						t.Errorf("scale %v: syncs = %d, repainted = %t", value, len(cw.syncs), h.w.presented.repainted)
					}
					if got := len(h.w.presented.scene.Images); (got != 0) != (value > 0) {
						t.Errorf("scale %v: got %d images", value, got)
					}
				})
			}
			var layouts int
			h.do(func() {
				layouts = h.w.layouts
				decoration.Set(0)
			})
			paintBindingAssertRepaint(t, h, true, layouts)
			h.do(func() { decoration.Set(1) })
			paintBindingAssertRepaint(t, h, true, layouts)
		})
	}
}

func TestWebViewOpacityTransitions(t *testing.T) {
	testWebViewOpacityTransitions(t, false)
}

func testWebViewOpacityTransitions(t *testing.T, composited bool) {
	const id = "root/wv"
	const duration = 200 * time.Millisecond
	for _, path := range []string{"host", "ancestor", "binding", "animated_ancestor"} {
		t.Run(path, func(t *testing.T) {
			alpha := float32(1)
			var bound Value[float32]
			var anim Animated[float32]
			bound.Set(1)
			anim.Set(1)
			v := newView(func(cx *Cx) Element {
				d := Div().ID("root").Size(180)
				wv := WebView("wv").Size(120)
				switch path {
				case "host":
					wv.Opacity(alpha).Transition(duration).Ease(Linear)
				case "ancestor":
					d.Opacity(alpha).Transition(duration).Ease(Linear)
				case "binding":
					wv.Opacity(0).OpacityFrom(&bound).Transition(duration).Ease(Linear)
				case "animated_ancestor":
					d.OpacityFrom(&anim)
				}
				return d.Child(wv)
			})
			cw := newHeadlessCompositedWindow()
			cw.composited = composited
			cw.setFrame(id, platform.HostImage{Pixels: newCompositedRGBA(4, 4, color.RGBA{R: 255, A: 255})})
			h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 180, ManualClock: true, verifyIncremental: true, compositedHost: cw})
			defer h.Close()
			// Publish the initial frame from the newly created host after SyncHosts.
			h.emitHostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventSnapshot})
			set := func(target float32) {
				switch path {
				case "binding":
					h.do(func() { bound.Set(target) })
				case "animated_ancestor":
					h.do(func() {
						anim.AnimateTo(h.w.hostContext(h.w.hosts[id]), target, Timing{Duration: duration, Easing: Linear})
					})
				default:
					alpha = target
					h.nextFrame()
				}
			}
			check := func(label string, mode platform.HostMode) {
				t.Helper()
				noErrors(t, h)
				spec, ok := h.hostSpec(id)
				if !ok || spec.Mode != mode || spec.Clip.Empty() != (mode == platform.HostHidden) ||
					(mode == platform.HostSnapshot && spec.Occlude != spec.Clip) {
					t.Fatalf("%s: spec=%+v, want mode %v", label, spec, mode)
				}
				h.do(func() {
					images := h.w.presented.scene.Images
					if (len(images) != 0) != (mode != platform.HostHidden) {
						t.Errorf("%s: got %d images for mode %v", label, len(images), mode)
					}
				})
			}
			moving := platform.HostSnapshot
			if composited {
				moving = platform.HostLive
			}
			check("initial", platform.HostLive)
			set(0)
			check("fade start", moving)
			h.Advance(duration / 2)
			check("fade midpoint", moving)
			set(1)
			check("reversed", moving)
			h.Advance(duration)
			check("reversed end", platform.HostLive)
			set(0)
			h.Advance(duration)
			check("transparent", platform.HostHidden)
			set(1)
			check("still transparent", platform.HostHidden)
			h.Advance(duration / 2)
			check("fade in", moving)
			h.Advance(duration / 2)
			check("opaque", platform.HostLive)
		})
	}
}

// TestWebViewStackingOrder verifies that multiple hosts receive increasing
// Order values matching their build/paint order.
func TestWebViewStackingOrder(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).
			Child(WebView("first").Size(80)).
			Child(WebView("second").Size(80)).
			Child(WebView("third").Size(80))
	})
	h := headless(t, v)
	specs := h.hostSpecs()
	if len(specs) != 3 {
		t.Fatalf("got %d specs, want 3", len(specs))
	}
	wantIDs := []string{"root/first", "root/second", "root/third"}
	for i, s := range specs {
		if s.ID != wantIDs[i] || s.Order != i {
			t.Fatalf("specs[%d] = {ID:%q Order:%d}, want {ID:%q Order:%d}", i, s.ID, s.Order, wantIDs[i], i)
		}
	}
}

// TestWebViewLifecycle verifies:
// - disappearing without KeepAlive hides on frame 1 and destroys on frame 2;
// - reappearing on frame 2 reuses the instance without re-navigating;
// - KeepAlive retains the instance across multiple absent frames;
// - Close explicitly destroys the instance;
// - Config (Script) change destroys and recreates the instance;
// - identical HostSpec lists across frames do not call SyncHosts again.
func TestWebViewLifecycle(t *testing.T) {
	t.Run("one_frame_grace_and_destroy", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Size(300)
			if show {
				d.Child(WebView("wv").Size(100).URL("https://example.com"))
			}
			return d
		})
		h := headless(t, v)
		if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostLive {
			t.Fatalf("initial spec = %+v, ok=%v", spec, ok)
		}

		// Frame 1 of absence: hidden, not yet destroyed.
		show = false
		h.nextFrame()
		spec, ok := h.hostSpec("root/wv")
		if !ok || spec.Mode != platform.HostHidden {
			t.Fatalf("first absent frame: spec = %+v, ok=%v; want present with HostHidden", spec, ok)
		}

		// Frame 2 of absence: destroyed (removed from SyncHosts).
		h.nextFrame()
		if _, ok := h.hostSpec("root/wv"); ok {
			t.Fatalf("second absent frame: expected host to be destroyed, but still in specs: %+v", h.hostSpecs())
		}
	})

	t.Run("reappear_next_frame_reuses_instance", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Size(300)
			if show {
				d.Child(WebView("wv").Size(100).URL("https://example.com"))
			}
			return d
		})
		h := headless(t, v)
		if cmds := h.hostCommands("root/wv"); len(cmds) != 1 {
			t.Fatalf("initial commands = %+v, want 1 navigate", cmds)
		}

		// Disappear for 1 frame, then reappear on the next frame.
		show = false
		h.nextFrame()
		show = true
		h.nextFrame()
		spec, ok := h.hostSpec("root/wv")
		if !ok || spec.Mode != platform.HostLive {
			t.Fatalf("reappeared spec = %+v, ok=%v; want HostLive", spec, ok)
		}
		if cmds := h.hostCommands("root/wv"); len(cmds) != 1 {
			t.Fatalf("expected reused instance with 1 navigate command, got %+v", cmds)
		}
	})

	t.Run("keep_alive_and_explicit_close", func(t *testing.T) {
		show := true
		v := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Size(300).
				Child(Button("close", "Close").OnClick(func(cx *Cx) {
					cx.WebView("wv").Close()
				}))
			if show {
				d.Child(WebView("wv").Size(100).KeepAlive().URL("https://example.com"))
			}
			return d
		})
		h := headless(t, v)

		// Disappear for 3 consecutive frames: KeepAlive retains the host in HostHidden.
		show = false
		for i := 0; i < 3; i++ {
			h.nextFrame()
			spec, ok := h.hostSpec("root/wv")
			if !ok || spec.Mode != platform.HostHidden {
				t.Fatalf("KeepAlive absent frame %d: spec=%+v, ok=%v; want HostHidden", i+1, spec, ok)
			}
		}

		// Reappear: restores to HostLive without re-navigating.
		show = true
		h.nextFrame()
		if spec, ok := h.hostSpec("root/wv"); !ok || spec.Mode != platform.HostLive {
			t.Fatalf("KeepAlive restored spec=%+v, ok=%v; want HostLive", spec, ok)
		}
		if cmds := h.hostCommands("root/wv"); len(cmds) != 1 {
			t.Fatalf("KeepAlive commands = %+v, want 1", cmds)
		}

		// Explicit Close destroys the instance even when KeepAlive is set.
		show = false
		h.Click("root/close")
		if _, ok := h.hostSpec("root/wv"); ok {
			t.Fatalf("after Close(): expected host removed from specs, got %+v", h.hostSpecs())
		}
	})

	t.Run("config_change_recreates_and_dedup_synchosts", func(t *testing.T) {
		const address = "https://example.com"
		cfg := platform.WebViewConfig{Script: "console.log(1);"}
		v := newView(func(cx *Cx) Element {
			wv := WebView("wv").Size(100).Script(cfg.Script).URL(address)
			if cfg.Ephemeral {
				wv.Ephemeral()
			}
			return Div().ID("root").Column().Size(300).Child(wv)
		})
		h := headless(t, v)
		for i, want := range []platform.WebViewConfig{
			cfg,
			{Script: "console.log(2);"},
			{Script: "console.log(2);", Ephemeral: true},
			{Script: "console.log(2);"},
		} {
			if i > 0 {
				before := h.hostSyncCount()
				var historyStart int
				h.do(func() { historyStart = len(h.w.hostSpecHistory) })
				cfg = want
				h.nextFrame()
				h.do(func() {
					history := h.w.hostSpecHistory[historyStart:]
					if h.w.syncCalls-before != 2 || len(history) != 2 ||
						len(history[0]) != 0 || len(history[1]) != 1 || history[1][0].Config != want {
						t.Errorf("changing config to %+v: expected removal then creation, got %+v", want, history)
					}
				})
			}
			spec, ok := h.hostSpec("root/wv")
			if !ok || spec.Config != want {
				t.Fatalf("spec = %+v, want config %+v", spec, want)
			}
			if cmds := h.hostCommands("root/wv"); len(cmds) != 1 ||
				cmds[0].Kind != platform.WebViewCmdNavigate || cmds[0].URL != address {
				t.Fatalf("new host commands = %+v, want one navigation to %s", cmds, address)
			}
			before := h.hostSyncCount()
			h.nextFrame()
			if after := h.hostSyncCount(); after != before {
				t.Fatalf("SyncHosts called on identical specs: count %d -> %d", before, after)
			}
		}
	})
}

func TestHeadlessClearWebsiteData(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element { return Div() }))
	h.do(func() {
		a := h.w.app
		calls := 0
		a.ClearWebsiteData(func(err error) {
			calls++
			if err != nil {
				t.Errorf("headless clear: %v", err)
			}
		})
		a.ClearWebsiteData(nil)
		if calls != 1 || a.websiteDataClearCalls != 2 {
			t.Errorf("got %d immediate callbacks and %d clears; want 1 and 2", calls, a.websiteDataClearCalls)
		}
	})
}

type websiteDataUnsupportedPlatform struct {
	platform.Platform
	posted []func()
}

func (p *websiteDataUnsupportedPlatform) Post(fn func()) {
	p.posted = append(p.posted, fn)
}

func TestUnsupportedClearWebsiteData(t *testing.T) {
	p := &websiteDataUnsupportedPlatform{}
	a := &App{plat: p}
	calls := 0
	a.ClearWebsiteData(func(err error) {
		calls++
		if !errors.Is(err, platform.ErrUnsupported) {
			t.Errorf("clear error = %v, want ErrUnsupported", err)
		}
	})
	a.ClearWebsiteData(nil)
	if calls != 0 || len(p.posted) != 1 {
		t.Fatalf("got %d immediate callbacks and %d posted; want 0 and 1", calls, len(p.posted))
	}
	p.posted[0]()
	if calls != 1 {
		t.Errorf("got %d callbacks after posting; want 1", calls)
	}
}

// TestWebViewNavigation verifies declarative URL changes, in-page navigation
// not snapping back when declarative URL is unchanged, and AllowNavigation.
func TestWebViewNavigation(t *testing.T) {
	declURL := "https://ambi.dev/start"
	allowCustom := false
	var navEvents []string

	v := newView(func(cx *Cx) Element {
		wv := WebView("wv").Size(200).URL(declURL).
			OnNavigate(func(cx *Context, u string) {
				navEvents = append(navEvents, u)
			})
		if allowCustom {
			wv.AllowNavigation(func(u string) bool {
				return strings.HasPrefix(u, "https://allowed.example/")
			})
		}
		return Div().ID("root").Column().Size(300).
			Child(Button("noop", "Re-render").OnClick(func(cx *Cx) {})).
			Child(wv)
	})
	h := headless(t, v)

	cmds := h.hostCommands("root/wv")
	if len(cmds) != 1 || cmds[0].Kind != platform.WebViewCmdNavigate || cmds[0].URL != "https://ambi.dev/start" {
		t.Fatalf("initial commands = %+v", cmds)
	}

	// In-page navigation changes current URL to /page2.
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind: platform.WebViewEventNavigate,
		URL:  "https://ambi.dev/page2",
	})
	if got := h.hostURL("root/wv"); got != "https://ambi.dev/page2" {
		t.Fatalf("hostURL after in-page navigate = %q, want https://ambi.dev/page2", got)
	}

	// Re-rendering while declarative URL is still "https://ambi.dev/start" must NOT snap back.
	h.Click("root/noop")
	if cmds = h.hostCommands("root/wv"); len(cmds) != 1 {
		t.Fatalf("re-render with unchanged declarative URL issued extra command: %+v", cmds)
	}
	if got := h.hostURL("root/wv"); got != "https://ambi.dev/page2" {
		t.Fatalf("hostURL snapped back to %q", got)
	}

	// Changing declarative URL triggers a new navigation.
	declURL = "https://ambi.dev/page3"
	h.nextFrame()
	if cmds = h.hostCommands("root/wv"); len(cmds) != 2 || cmds[1].URL != "https://ambi.dev/page3" {
		t.Fatalf("after declarative URL change commands = %+v", cmds)
	}

	// An empty declaration resets the comparison without navigating.
	declURL = ""
	h.nextFrame()
	if cmds = h.hostCommands("root/wv"); len(cmds) != 2 {
		t.Fatalf("empty URL navigated: %+v", cmds)
	}
	declURL = "https://ambi.dev/page3"
	h.nextFrame()
	if cmds = h.hostCommands("root/wv"); len(cmds) != 3 || cmds[2].Kind != platform.WebViewCmdNavigate || cmds[2].URL != declURL {
		t.Fatalf("same URL after reset did not navigate: %+v", cmds)
	}

	// Default AllowNavigation blocks non-http(s) schemes (e.g. file://, javascript:).
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind: platform.WebViewEventNavigate,
		URL:  "javascript:alert(1)",
	})
	if got := h.hostURL("root/wv"); got != "https://ambi.dev/page3" {
		t.Fatalf("default policy allowed javascript: URL, currentURL = %q", got)
	}

	// Custom AllowNavigation policy blocks disallowed https URLs and allows matching ones.
	allowCustom = true
	h.nextFrame()
	h.do(func() {
		cx := &Cx{w: h.w, view: v}
		cx.WebView("wv").Navigate("https://blocked.example/path")
		cx.WebView("wv").Navigate("https://allowed.example/ok")
	})
	h.Settle()
	if got := h.hostURL("root/wv"); got != "https://allowed.example/ok" {
		t.Fatalf("custom AllowNavigation currentURL = %q, want https://allowed.example/ok", got)
	}
}

type webNavigationWindow struct {
	fakeWindow
	handler  *platformHandler
	commands []platform.WebViewCommand
	err      error
}

func (*webNavigationWindow) SupportsHost(k platform.HostKind) bool { return k == platform.HostWebView }
func (w *webNavigationWindow) Close()                              { w.handler.Closed() }

func (w *webNavigationWindow) HostCommand(_ string, raw any) error {
	w.commands = append(w.commands, raw.(platform.WebViewCommand))
	return w.err
}

func TestWebViewNavigationRejection(t *testing.T) {
	const original, target = "https://example.com/original", "https://example.com/rejected"
	rejected := errors.New("navigation rejected")
	for _, tc := range []struct {
		name                             string
		declared, queued, close, initial bool
		unsupported                      bool
	}{
		{name: "imperative"},
		{name: "unsupported command on live host", unsupported: true},
		{name: "declarative", declared: true},
		{name: "first load", declared: true, initial: true},
		{name: "queued", declared: true, queued: true},
		{name: "close in load callback", declared: true, close: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decl := original
			if tc.initial {
				decl = ""
			}
			var loads []WebLoad
			v := newView(func(*Cx) Element {
				return Div().ID("root").Child(WebView("wv").Size(150).URL(decl).OnLoad(func(cx *Context, ev WebLoad) {
					loads = append(loads, ev)
					if tc.close {
						cx.Window().Close()
					}
				}))
			})
			h := headless(t, v)
			want := decl
			wantErr := rejected
			if tc.unsupported {
				wantErr = platform.ErrUnsupported
			}
			p := &webNavigationWindow{handler: (*platformHandler)(h.w), err: wantErr}
			if tc.queued {
				p.err = nil
			}
			h.do(func() {
				h.w.plat = p
				if tc.declared {
					decl = target
					h.w.invalidate(v)
				} else {
					(&Cx{w: h.w, view: v}).WebView("wv").Navigate(target)
				}
			})
			h.Settle()
			if tc.queued {
				if len(loads) != 0 || h.hostURL("wv") != want || h.Find("root/wv").Value != want {
					t.Fatal("a queued command published its URL or a load event before confirmation")
				}
				h.emitHostEvent("wv", platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: target, Err: rejected})
			}
			if !tc.close {
				h.nextFrame()
				if got, value := h.hostURL("wv"), h.Find("root/wv").Value; got != want || value != want {
					t.Fatalf("URL = %q, semantic value = %q, want %q", got, value, want)
				}
			} else if !h.w.closed {
				t.Error("OnLoad did not close the window")
			}
			if len(p.commands) != 1 || p.commands[0].URL != target || len(loads) != 1 || loads[0] != (WebLoad{URL: target, Err: wantErr}) {
				t.Fatalf("commands = %+v, loads = %+v", p.commands, loads)
			}
			noErrors(t, h)
		})
	}
}

func TestWebViewTabFocusWrap(t *testing.T) {
	const id = "root/wv"
	other := false
	v := newView(func(cx *Cx) Element {
		d := Div().ID("root").Column().Size(300).Child(WebView("wv").Size(140))
		if other {
			d.Child(Button("after", "After"))
		}
		return d
	})
	cw := newHeadlessCompositedWindow()
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 300, compositedHost: cw})
	defer h.Close()
	h.Focus(id)
	for _, delta := range []int{1, -1} {
		before := len(cw.syncs)
		h.emitHostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: delta})
		h.nextFrame()
		if h.Focused() != id || len(cw.syncs) != before+1 || !cw.syncs[before][0].Focus {
			t.Fatalf("Tab delta %d: focus=%q, syncs=%+v, want one refocus", delta, h.Focused(), cw.syncs[before:])
		}
	}
	// A shortcut handled directly by UI has no native FocusOut to repair.
	for _, key := range []string{"ctrl-tab", "ctrl-shift-tab"} {
		h.Press(key)
		if h.Focused() != id || !cw.syncs[len(cw.syncs)-1][0].Focus || len(cw.keys) != 0 {
			t.Fatalf("%s failed to loop on the sole WebView", key)
		}
	}
	other = true
	h.nextFrame()
	before := len(cw.syncs)
	h.emitHostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: 1})
	if h.Focused() != "root/after" || len(cw.syncs) != before+1 || cw.syncs[before][0].Focus {
		t.Fatalf("Tab to sibling: focus=%q syncs=%+v", h.Focused(), cw.syncs[before:])
	}
	noErrors(t, h)
}

// TestWebViewEventsFocusAndCommands verifies UI-thread event delivery
// (OnLoad, OnNavigate, OnMessage with Origin, Eval callback), imperative handle
// commands, Tab order participation, and FocusIn / FocusOut synchronization.
func TestWebViewEventsFocusAndCommands(t *testing.T) {
	var trace []string
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Size(400).
			Child(Button("before", "Before").OnClick(func(cx *Cx) {
				wv := cx.WebView("wv")
				wv.Back()
				wv.Reload()
				wv.PostMessage("ping")
				wv.Eval("1+1", func(res string, err error) {
					trace = append(trace, "eval:"+res)
				})
			})).
			Child(WebView("wv").Size(200).URL("https://example.com").
				OnLoad(func(cx *Context, e WebLoad) {
					trace = append(trace, "load:"+e.URL)
				}).
				OnNavigate(func(cx *Context, u string) {
					trace = append(trace, "nav:"+u)
				}).
				OnMessage(func(cx *Context, m WebMessage) {
					trace = append(trace, "msg:"+m.Origin+":"+m.Data)
				})).
			Child(Button("after", "After"))
	})
	h := headless(t, v)

	// Tab order: before -> wv -> after.
	h.Press("tab")
	if h.Focused() != "root/before" {
		t.Fatalf("focused = %q, want root/before", h.Focused())
	}
	h.Press("tab")
	if h.Focused() != "root/wv" {
		t.Fatalf("focused = %q, want root/wv", h.Focused())
	}
	if spec, _ := h.hostSpec("root/wv"); !spec.Focus {
		t.Fatalf("expected HostSpec.Focus=true when root/wv is focused")
	}

	// Ctrl+Tab leaves WebView to next focusable; Ctrl+Shift+Tab returns.
	h.Press("ctrl-tab")
	if h.Focused() != "root/after" {
		t.Fatalf("after ctrl-tab focused = %q, want root/after", h.Focused())
	}

	// Platform FocusIn sets ui focus to the WebView; FocusOut moves focus.
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
	if h.Focused() != "root/wv" {
		t.Fatalf("after WebViewEventFocusIn focused = %q, want root/wv", h.Focused())
	}
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventFocusOut, Delta: -1})
	if h.Focused() != "root/before" {
		t.Fatalf("after WebViewEventFocusOut(-1) focused = %q, want root/before", h.Focused())
	}

	// Trigger imperative commands and events in order.
	h.Click("root/before")
	cmds := h.hostCommands("root/wv")
	if len(cmds) != 5 { // initial Navigate + Back + Reload + PostMessage + Eval
		t.Fatalf("commands = %+v, want 5 commands", cmds)
	}
	evalReqID := cmds[4].ReqID

	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: "https://example.com"})
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventNavigate, URL: "https://example.com/next"})
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventMessage, Data: "hello", Origin: "https://example.com"})
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: evalReqID, Result: "2"})

	wantTrace := []string{
		"load:https://example.com",
		"nav:https://example.com/next",
		"msg:https://example.com:hello",
		"eval:2",
	}
	if strings.Join(trace, "|") != strings.Join(wantTrace, "|") {
		t.Fatalf("event trace = %v, want %v", trace, wantTrace)
	}
}

// TestWebViewClickNoPassThroughAndUnsupported verifies that clicking a Live
// WebView hits the host node itself without activating an underlying or parent
// button, that unsupported platforms render a placeholder and report Err in
// OnLoad, and that semantics obey RoleWebView, Label/Title fallback, and
// CapSensitive URL redaction.
func TestWebViewClickNoPassThroughAndUnsupported(t *testing.T) {
	t.Run("click_live_does_not_pierce", func(t *testing.T) {
		parentClicked := 0
		underClicked := 0
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Size(300).OnClick(func(cx *Cx) {
				parentClicked++
			}).
				Child(Div().ID("under").Absolute().Left(0).Top(0).Size(200).Role(RoleButton).Label("Under").
					OnClick(func(cx *Cx) { underClicked++ })).
				Child(WebView("wv").Absolute().Left(0).Top(0).Size(200))
		})
		h := headless(t, v)
		h.ClickAt(100, 100)
		if parentClicked != 0 || underClicked != 0 {
			t.Fatalf("click on Live WebView pierced through: parentClicked=%d underClicked=%d", parentClicked, underClicked)
		}
		if h.Focused() != "root/wv" {
			t.Fatalf("click on Live WebView focused = %q, want root/wv", h.Focused())
		}
	})

	t.Run("unsupported_platform_placeholder_and_onload_err", func(t *testing.T) {
		var loadErr error
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(300).
				Child(WebView("wv").Width(240).Height(120).URL("https://example.com").
					OnLoad(func(cx *Context, e WebLoad) {
						loadErr = e.Err
					}))
		})
		h := headless(t, v)
		h.do(func() {
			h.w.hostUnsupported = true
			h.w.lastHosts = nil
			h.w.invalidate(v)
		})
		h.Settle()
		if !errors.Is(loadErr, platform.ErrUnsupported) {
			t.Fatalf("OnLoad Err = %v, want ErrUnsupported", loadErr)
		}
		var glyphs int
		h.do(func() {
			glyphs = len(h.w.presented.scene.Glyphs)
		})
		if glyphs == 0 {
			t.Fatalf("expected placeholder text glyphs to be drawn on unsupported platform")
		}
	})

	t.Run("semantics_label_title_and_capsensitive_url", func(t *testing.T) {
		explicitLabel := ""
		v := newView(func(cx *Cx) Element {
			wv := WebView("wv").Size(200).URL("https://secret.example/token")
			if explicitLabel != "" {
				wv.Label(explicitLabel)
			}
			return Div().ID("root").Column().Size(300).Child(wv)
		})
		h := headless(t, v)

		// Title fallback when Label is not set.
		h.emitHostEvent("root/wv", platform.WebViewEvent{
			Kind:  platform.WebViewEventTitle,
			Title: "Page Title",
		})
		sn := h.Find("root/wv")
		if sn == nil || sn.Role != string(RoleWebView) || sn.Label != "Page Title" || sn.Value != "https://secret.example/token" {
			t.Fatalf("SemNode with title = %+v", sn)
		}

		// Public semantics (below CapSensitive) redacts Value (URL) while keeping Label.
		var pubVal, pubLabel string
		h.do(func() {
			pub := h.w.presented.publicSem()
			pub.Walk(func(n *SemNode) {
				if n.ID == "root/wv" {
					pubLabel = n.Label
					pubVal = n.Value
				}
			})
		})
		if pubLabel != "Page Title" || pubVal != "" {
			t.Fatalf("publicSem (without CapSensitive): Label=%q Value=%q, want Label=%q Value=\"\"", pubLabel, pubVal, "Page Title")
		}

		// Explicit Label overrides page title.
		explicitLabel = "Custom Docs"
		h.nextFrame()
		sn = h.Find("root/wv")
		if sn == nil || sn.Label != "Custom Docs" {
			t.Fatalf("SemNode with explicit Label = %+v, want Label=\"Custom Docs\"", sn)
		}

		// Snapshot image drawing when in HostSnapshot mode.
		img := image.NewRGBA(image.Rect(0, 0, 10, 10))
		img.Set(0, 0, color.RGBA{R: 255, A: 255})
		h.do(func() {
			h.w.setHeadlessHostSnapshot("root/wv", img)
		})
		h.Settle()
	})
}

func TestWebViewShortcutRouting(t *testing.T) {
	var hits int
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().
			On(testWebViewShortcut.Handle(func(*Cx) error { hits++; return nil })).
			Child(Button("before", "Before")).
			Child(WebView("wv").Size(80)).
			Child(Button("after", "After"))
	})
	h := headless(t, v)
	h.Run(func(a *App) {
		if err := a.BindKeys(Key("k", testWebViewShortcut), Key("ctrl-k", testWebViewShortcut),
			Key("ctrl-tab", testWebViewShortcut), Key("ctrl-shift-tab", testWebViewShortcut)); err != nil {
			t.Error(err)
		}
		for _, mods := range []Modifiers{ModCtrl, ModCtrl | ModShift} {
			k := Keystroke{Key: KeyTab, Mods: mods}
			uses := a.KeyUses(k)
			if len(uses) != 2 || uses[0].Builtin != webViewExitUse || !slices.Contains(a.KeyConflicts(), k) {
				t.Errorf("shortcut %+v: uses %+v; conflicts %+v", k, uses, a.KeyConflicts())
			}
		}
	})
	h.Press("tab")
	h.Press("tab")
	h.Press("k")
	h.Press("ctrl-k")
	h.Press("ctrl-tab")
	if h.Focused() != "root/after" || hits != 1 {
		t.Fatalf("focus = %q, binding calls = %d; want after and only Ctrl+K", h.Focused(), hits)
	}
	h.emitHostEvent("root/wv", platform.WebViewEvent{Kind: platform.WebViewEventFocusIn})
	h.Press("ctrl-shift-tab")
	if h.Focused() != "root/before" || hits != 1 {
		t.Fatalf("focus = %q, binding calls = %d; want before and no additional calls", h.Focused(), hits)
	}
}

var testWebViewShortcut = NewAction("test.webview.shortcut", Interact)

type recoveryWebViewWindow struct {
	*headlessCompositedWindow
	reject bool
}

func (w *recoveryWebViewWindow) HostCommand(id string, raw any) error {
	if err := w.headlessCompositedWindow.HostCommand(id, raw); err != nil {
		return err
	}
	if w.reject {
		return errors.New("synchronous navigation failure")
	}
	return nil
}

// TestWebViewProcessTermination covers ADR-014 section 3.5: one automatic
// reload, the 30 second retry window, deferral while a KeepAlive host is
// absent, and OnProcessGone taking over recovery.
func TestWebViewProcessTermination(t *testing.T) {
	const id = "root/wv"
	terminated := platform.WebViewEvent{Kind: platform.WebViewEventTerminated}
	loadStart := platform.WebViewEvent{Kind: platform.WebViewEventLoadStart}
	open := func(t *testing.T, v View) *Headless {
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, ManualClock: true, verifyIncremental: true})
		t.Cleanup(h.Close)
		return h
	}
	reloads := func(h *Headless) int {
		n := 0
		for _, c := range h.hostCommands(id) {
			if c.Kind == platform.WebViewCmdReload {
				n++
			}
		}
		return n
	}
	wantStopped := func(t *testing.T, h *Headless, want bool) {
		t.Helper()
		noErrors(t, h)
		var got bool
		h.do(func() {
			if n := h.w.presented.byID.get(id); n != nil && n.wv != nil {
				got = n.wv.stopped
			}
		})
		mode := platform.HostLive
		if want {
			mode = platform.HostHidden
		}
		if spec, ok := h.hostSpec(id); !ok || got != want || spec.Mode != mode || (want && !spec.Clip.Empty()) {
			t.Fatalf("stopped = %v, spec = %+v, ok = %v; want stopped %v in mode %v", got, spec, ok, want, mode)
		}
	}

	t.Run("auto_reload_and_retry_window", func(t *testing.T) {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(300).Child(WebView("wv").Size(200).URL("https://example.com"))
		})
		h := open(t, v)

		h.emitHostEvent(id, terminated)
		if n := reloads(h); n != 1 {
			t.Fatalf("reloads after first termination = %d, want 1", n)
		}
		wantStopped(t, h, false)
		h.emitHostEvent(id, loadStart)

		h.Advance(10 * time.Second)
		h.emitHostEvent(id, terminated)
		if n := reloads(h); n != 1 {
			t.Fatalf("reloads after termination within the window = %d, want 1", n)
		}
		wantStopped(t, h, true)

		h.emitHostEvent(id, loadStart)
		wantStopped(t, h, false)

		h.Advance(21 * time.Second)
		h.emitHostEvent(id, terminated)
		if n := reloads(h); n != 2 {
			t.Fatalf("reloads after the window = %d, want 2", n)
		}
		wantStopped(t, h, false)
	})

	t.Run("keep_alive_defers_reload", func(t *testing.T) {
		show, address := true, "https://example.com"
		v := newView(func(cx *Cx) Element {
			d := Div().ID("root").Column().Size(300)
			if show {
				d.Child(WebView("wv").Size(200).KeepAlive().URL(address))
			}
			return d
		})
		h := open(t, v)

		show = false
		h.nextFrame()
		h.emitHostEvent(id, terminated)
		h.nextFrame()
		if n := reloads(h); n != 0 {
			t.Fatalf("reloads while absent = %d, want 0", n)
		}
		show = true
		h.nextFrame()
		cmds := h.hostCommands(id)
		if len(cmds) != 2 || cmds[1].Kind != platform.WebViewCmdReload {
			t.Fatalf("commands after reappearing = %+v, want Navigate then Reload", cmds)
		}
		wantStopped(t, h, false)
		h.nextFrame()
		if n := reloads(h); n != 1 {
			t.Fatalf("reloads after another frame = %d, want 1", n)
		}

		// A declarative navigation queued in the same frame replaces it.
		h.Advance(31 * time.Second)
		show = false
		h.nextFrame()
		h.emitHostEvent(id, terminated)
		show, address = true, "https://example.com/next"
		h.nextFrame()
		cmds = h.hostCommands(id)
		if last := cmds[len(cmds)-1]; len(cmds) != 3 || last.Kind != platform.WebViewCmdNavigate || last.URL != address {
			t.Fatalf("commands after reappearing with a new URL = %+v, want a Navigate to %s and no Reload", cmds, address)
		}
	})

	for _, tc := range []struct {
		name           string
		absent, reject bool
		manual         platform.WebViewCommandKind
	}{
		{name: "reject_immediate_reload", reject: true},
		{name: "reject_deferred_reload", absent: true, reject: true},
		{name: "manual_reload", absent: true, manual: platform.WebViewCmdReload},
		{name: "manual_navigate", absent: true, manual: platform.WebViewCmdNavigate},
		{name: "reject_manual_reload", absent: true, manual: platform.WebViewCmdReload, reject: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			show := true
			h := open(t, newView(func(cx *Cx) Element {
				d := Div().ID("root").Size(300)
				if show {
					d.Child(WebView("wv").Size(200).KeepAlive().URL("https://example.com"))
				}
				return d
			}))
			fw := &recoveryWebViewWindow{newHeadlessCompositedWindow(), tc.reject}
			h.do(func() { h.w.plat = fw })
			if tc.absent {
				show = false
				h.nextFrame()
			}
			h.emitHostEvent(id, terminated)
			if tc.manual != 0 {
				h.do(func() {
					handle := h.w.hostContext(h.w.hosts[id]).WebView(id)
					if tc.manual == platform.WebViewCmdNavigate {
						handle.Navigate("https://example.com/next")
					} else {
						handle.Reload()
					}
					fw.reject = false
				})
			}
			// Remount before LoadStart can acknowledge a manual command.
			show = true
			h.nextFrame()
			want := 1
			if tc.manual != 0 && tc.reject {
				want++ // rejected manual command, then a successful automatic retry
			}
			cmds := fw.commands[id]
			if len(cmds) != want || (tc.manual != 0 && cmds[0].Kind != tc.manual) ||
				(tc.manual == 0 && cmds[0].Kind != platform.WebViewCmdReload) {
				t.Fatalf("commands after remount = %+v, want %d", cmds, want)
			}
			wantStopped(t, h, tc.manual == 0)
			h.emitHostEvent(id, loadStart)
			wantStopped(t, h, false)
			h.Advance(time.Second)
			h.emitHostEvent(id, terminated)
			manualAccepted := tc.manual != 0 && !tc.reject
			if manualAccepted {
				want++
			}
			if cmds = fw.commands[id]; len(cmds) != want || cmds[want-1].Kind != platform.WebViewCmdReload {
				t.Fatalf("commands after second termination = %+v, want %d ending in Reload", cmds, want)
			}
			wantStopped(t, h, !manualAccepted)
		})
	}

	t.Run("on_process_gone", func(t *testing.T) {
		calls := 0
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Size(300).Child(WebView("wv").Size(200).URL("https://example.com").
				OnProcessGone(func(cx *Context) {
					calls++
					cx.WebView("wv").Reload()
				}))
		})
		h := open(t, v)

		for i := 1; i <= 2; i++ {
			h.emitHostEvent(id, terminated)
			if calls != i || reloads(h) != i {
				t.Fatalf("termination %d: calls = %d, reloads = %d; want only the handler's reloads", i, calls, reloads(h))
			}
			wantStopped(t, h, true)
			h.emitHostEvent(id, loadStart)
			wantStopped(t, h, false)
		}
	})
}

type captureWebViewWindow struct {
	*headlessCompositedWindow
	result platform.HostImage
	delay  bool
	late   func(platform.HostImage)
	calls  int
}

func (w *captureWebViewWindow) CaptureHost(id string, done func(platform.HostImage)) {
	w.calls++
	if w.delay {
		w.late = done
		return
	}
	done(w.result)
}

func TestWebViewScreenshotOnReturnToLive(t *testing.T) {
	const id = "root/wv"
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	for _, scale := range []float32{1, 1.5, 2} {
		t.Run(fmt.Sprintf("%gx", scale), func(t *testing.T) {
			covered, hidden := true, false
			sibling := NewImage(newCompositedRGBA(4, 4, blue))
			v := newView(func(cx *Cx) Element {
				d := Div().ID("root").Row().Size(180).
					Child(WebView("wv").Size(100).Hidden(hidden)).
					Child(Image(sibling).Size(20))
				if covered {
					d.Child(Anchored(Div().Size(20).Background(White)).Position(10, 10))
				}
				return d
			})
			h := NewHeadless(v, HeadlessOptions{Width: 180, Height: 180, Scale: scale, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			fresh := platform.HostImage{Pixels: newCompositedRGBA(4, 4, green)}
			fw := &captureWebViewWindow{headlessCompositedWindow: newHeadlessCompositedWindow(), result: fresh}
			fw.composited = false
			fw.setFrame(id, platform.HostImage{Pixels: newCompositedRGBA(4, 4, red), Region: platform.Rect{X: 10, Y: 10, W: 20, H: 20}})
			h.do(func() { h.w.plat = fw })
			h.nextFrame()
			var shot *frame
			completions := 0
			capture := func() {
				shot = nil
				h.do(func() {
					h.w.screenshotFrame(h.w.presented, func(f *frame) {
						shot = f
						completions++
					})
				})
			}
			checkImages := func(label string, f *frame, want ...color.RGBA) {
				t.Helper()
				if f == nil {
					t.Fatalf("%s: missing screenshot", label)
				}
				var got []color.RGBA
				for _, cmd := range f.scene.Cmds {
					if cmd.Kind != scene.CmdImages {
						continue
					}
					for _, im := range f.scene.Images[cmd.Start:cmd.End] {
						c := im.Src.RGBAAt(0, 0)
						got = append(got, c)
						if c == green && im.Bounds != (scene.Rect{W: 100 * scale, H: 100 * scale}) {
							t.Errorf("%s: capture bounds=%+v", label, im.Bounds)
						}
					}
				}
				if !slices.Equal(got, want) {
					t.Fatalf("%s: image paint order=%v, want %v", label, got, want)
				}
			}
			if s, _ := h.hostSpec(id); s.Mode != platform.HostSnapshot || s.Occlude == s.Clip {
				t.Fatalf("expected partial snapshot, got %+v", s)
			}
			capture()
			checkImages("partial snapshot", shot, green, red, blue)
			covered = false
			h.nextFrame()
			if s, _ := h.hostSpec(id); s.Mode != platform.HostLive {
				t.Fatalf("expected Live, got %+v", s)
			}
			capture()
			checkImages("first Live screenshot", shot, green, blue)
			checkImages("retained display", h.w.presented, red, blue)
			h.do(func() {
				img, err := renderOffscreen(h.app, shot)
				if errors.Is(err, ErrNoRenderer) {
					t.Log("no GPU renderer; verified command pixels and order")
				} else if err != nil {
					t.Error(err)
				} else if c := img.RGBAAt(int(20*scale), int(20*scale)); c != green {
					t.Errorf("pixel under old snapshot = %v, want green", c)
				}
			})
			fw.result = platform.HostImage{}
			capture()
			checkImages("failed capture", shot, blue)
			if shot.scene.Quads[shot.webShots[0].quad].Fill.A != 1 {
				t.Error("failed capture did not paint the placeholder")
			}
			fw.delay = true
			capture()
			if shot != nil || fw.late == nil {
				t.Fatal("capture did not stay pending")
			}
			h.Advance(2 * time.Second)
			checkImages("timeout", shot, blue)
			h.do(func() { fw.late(fresh) })
			if completions != 4 || shot.scene.Quads[shot.webShots[0].quad].Fill.A != 1 {
				t.Errorf("late capture changed placeholder or completed twice: %d completions", completions)
			}
			hidden = true
			h.nextFrame()
			capture()
			checkImages("empty clip", shot, blue)
			if fw.calls != 4 || len(shot.webShots) != 0 {
				t.Errorf("empty clip scheduled a capture: calls=%d slots=%+v", fw.calls, shot.webShots)
			}
			noErrors(t, h)
		})
	}
}

func TestHostLiveWebViewOpacityScreenshotPreservesLayer(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Size(240).Child(WebView("wv").Size(120).URL("https://example.com").Opacity(0.5))
	})
	h := headless(t, v)
	capImg := image.NewRGBA(image.Rect(0, 0, 4, 4))
	capImg.SetRGBA(0, 0, color.RGBA{R: 255, A: 255})
	hw := &hostSyncTestWindow{captures: map[string]platform.HostImage{"root/wv": {Pixels: capImg}}}
	h.do(func() {
		h.w.plat = hw
		defer func() { h.w.plat = nil }()
		h.w.invalidate(v)
		h.w.produceFrame(true)
		f := h.w.presented
		if len(f.scene.Layers) != 1 || f.scene.Layers[0].Opacity != 0.5 {
			t.Fatalf("HostLive Opacity(0.5) scene layers = %+v, want 1 layer Opacity=0.5", f.scene.Layers)
		}
		if len(f.webShots) != 1 {
			t.Fatalf("webShots = %+v, want 1", f.webShots)
		}
		called := false
		h.w.screenshotFrame(f, func(shot *frame) {
			called = true
			if len(shot.scene.Layers) != 1 || shot.scene.Layers[0].Opacity != 0.5 {
				t.Errorf("captured screenshot layers = %+v, want 1 layer Opacity=0.5", shot.scene.Layers)
			}
			if len(shot.scene.Images) != 1 || shot.scene.Images[0].Opacity != 1 {
				t.Errorf("captured screenshot images = %+v, want Image Opacity=1 inside 0.5 layer", shot.scene.Images)
			}
		})
		if !called {
			t.Fatal("CaptureHost screenshot did not complete")
		}
		// Unavailable capture still preserves 0.5 opacity via the retained layer.
		hw.captures["root/wv"] = platform.HostImage{}
		called = false
		h.w.screenshotFrame(f, func(shot *frame) {
			called = true
			if len(shot.scene.Layers) != 1 || shot.scene.Layers[0].Opacity != 0.5 {
				t.Errorf("fallback screenshot layers = %+v, want 1 layer Opacity=0.5", shot.scene.Layers)
			}
			if q := shot.scene.Quads[f.webShots[0].quad]; q.Fill.A != 1 {
				t.Errorf("fallback placeholder alpha = %v, want 1 inside 0.5 layer", q.Fill.A)
			}
		})
		if !called {
			t.Fatal("fallback screenshot did not complete")
		}
	})
}

func TestWebViewReplacementDropsCoveredSnapshot(t *testing.T) {
	script := "first"
	h := headless(t, newView(func(*Cx) Element {
		return Div().ID("root").Size(200).
			Child(WebView("wv").Size(160).Script(script)).
			Child(Anchored(Div().Size(30).Background(RGB(0x223344))).Position(10, 10))
	}))
	const id = "root/wv"
	if spec, ok := h.hostSpec(id); !ok || spec.Mode != platform.HostSnapshot {
		t.Fatalf("expected covered WebView, got %+v", spec)
	}
	h.do(func() { h.w.setHeadlessHostSnapshot(id, image.NewRGBA(image.Rect(0, 0, 8, 8))) })
	h.do(func() {
		if len(h.w.presented.scene.Images) != 1 {
			t.Error("missing original cached snapshot")
		}
	})
	script = "next"
	h.nextFrame()
	h.do(func() {
		if len(h.w.presented.scene.Images) != 0 || h.w.hosts[id].snapImg != nil {
			t.Error("replacement used the previous host's cached pixels")
		}
	})
	noErrors(t, h)
}

func TestWebViewReplacementIgnoresOldLoadError(t *testing.T) {
	script := "first"
	h := headless(t, newView(func(*Cx) Element { return WebView("wv").Size(200).Script(script) }))
	h.emitHostEvent("wv", platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: errors.New("old load failed")})
	h.do(func() {
		if len(h.w.presented.scene.Glyphs) == 0 {
			t.Error("missing initial error placeholder")
		}
	})
	script = "next"
	h.nextFrame()
	h.do(func() {
		if len(h.w.presented.scene.Glyphs) != 0 {
			t.Error("replacement inherited the error placeholder")
		}
	})
	noErrors(t, h)
}

func TestWebViewEvalLifetime(t *testing.T) {
	for _, reason := range []string{"close", "unmount", "replace", "terminate", "window", "interrupted", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			show, ephemeral := true, false
			h := headless(t, newView(func(*Cx) Element {
				d := Div().ID("root").Size(200)
				if show {
					wv := WebView("wv").Size(160)
					if ephemeral {
						wv.Ephemeral()
					}
					d.Child(wv)
				}
				return d
			}))
			const id = "root/wv"
			wv := &WebViewHandle{w: h.w, id: id}
			var canceled, completed int
			h.do(func() {
				for range 2 {
					wv.Eval("1", func(result string, err error) {
						if result != "" || !errors.Is(err, platform.ErrCanceled) {
							t.Errorf("retired Eval returned %q, %v", result, err)
						}
						canceled++
					})
				}
			})
			old := h.hostCommands(id)[0].ReqID
			switch reason {
			case "close":
				h.do(wv.Close)
			case "unmount":
				show = false
				h.nextFrame()
				if canceled != 0 {
					t.Fatal("first missed frame destroyed the host")
				}
				h.nextFrame()
			case "replace":
				ephemeral = true
				h.nextFrame()
			case "terminate":
				h.emitHostEvent(id, platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
			case "window":
				h.RequestClose()
			case "interrupted":
				// A platform callback may close the window after publication
				// but before executeHostCommitPlan runs.
				show = false
				h.nextFrame()
				h.do(func() {
					h.w.prepareHostsInternal(&frame{})
					if canceled != 0 || h.w.hosts[id] != nil {
						t.Error("retirement must detach without calling user code")
					}
					h.w.closeRuntime()
				})
			case "shutdown":
				h.Close()
			}
			if canceled != 2 {
				t.Fatalf("got %d cancellations, want 2", canceled)
			}
			if reason == "window" || reason == "interrupted" || reason == "shutdown" {
				return
			}
			show = true
			h.nextFrame()
			h.do(func() {
				wv.Eval("2", func(result string, err error) {
					completed++
					if result != "2" || err != nil {
						t.Errorf("new Eval returned %q, %v", result, err)
					}
				})
			})
			cmds := h.hostCommands(id)
			req := cmds[len(cmds)-1].ReqID
			for _, event := range []platform.WebViewEvent{
				{Kind: platform.WebViewEventEval, ReqID: old, Result: "1"},
				{Kind: platform.WebViewEventEval, ReqID: req, Result: "2"},
				{Kind: platform.WebViewEventEval, ReqID: req, Result: "duplicate"},
			} {
				h.emitHostEvent(id, event)
			}
			if canceled != 2 || completed != 1 {
				t.Fatalf("canceled=%d completed=%d", canceled, completed)
			}
			noErrors(t, h)
		})
	}
}
