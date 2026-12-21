package ui

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type webFrameProbe struct {
	fakeWindow
	before, committed        []platform.HostSpec
	attempts, rejected       int
	renders, requests        int
	axUpdates                int
	skippedGeometryCommitted bool
	nextError                error
	check                    func(*scene.Scene, []platform.HostSpec)
}

func (*webFrameProbe) SupportsHost(k platform.HostKind) bool { return k == platform.HostWebView }
func (p *webFrameProbe) RequestFrame()                       { p.requests++ }
func (p *webFrameProbe) SetAccessibility(*platform.AXNode)   { p.axUpdates++ }

func (p *webFrameProbe) BeginHostFrame(specs []platform.HostSpec) func(bool) {
	p.before = slices.Clone(specs)
	p.attempts++
	return func(presented bool) {
		if !presented {
			p.rejected++
		}
	}
}

func (p *webFrameProbe) SyncHosts(specs []platform.HostSpec) {
	p.committed = slices.Clone(specs)
}

func (*webFrameProbe) Configure(int, int) error { return nil }
func (*webFrameProbe) Close()                   {}
func (p *webFrameProbe) Render(sc *scene.Scene, _ scene.GlyphRasterizer) error {
	p.renders++
	if p.check != nil {
		p.check(sc, p.before)
	}
	err := p.nextError
	p.nextError = nil
	return err
}

type occlusionFrameProbe struct {
	webFrameProbe
	covered  bool
	released []uint64
}

func (p *occlusionFrameProbe) Occluded() bool { return p.covered }
func (p *occlusionFrameProbe) releaseImages(keys []uint64) {
	p.released = append(p.released, keys...)
}

func TestOccludedFrameCommitsAndReplaysHostGeometry(t *testing.T) {
	x := float32(10)
	v := newView(func(*Cx) Element {
		return Div().ID("root").Size(320).Child(Text(fmt.Sprint(x))).
			Child(WebView("web").Absolute().Left(x).Size(100))
	})
	h := NewHeadless(v, HeadlessOptions{ManualClock: true})
	defer h.Close()
	h.do(func() {
		w := h.w
		p := &occlusionFrameProbe{}
		w.plat, w.surface = p, p
		defer func() { w.stopOcclusionRetries(); w.plat, w.surface, w.needsFrame = nil, nil, false }()
		w.invalidate(v)
		w.produceFrame(true)
		previous, rev, ax := w.presented, w.semRev, p.axUpdates
		renders, attempts := p.renders, p.attempts

		p.covered = true
		w.hostImages = []uint64{23} // a snapshot texture still on the surface
		x = 40
		w.invalidate(v)
		resolved := false
		w.addWaiter(&waiter{afterRev: rev, idle: true, afterGen: previous.gen + 1, done: func(uint64, bool) {
			resolved = true
		}}, 0)
		w.produceFrame(true)
		if w.presented == previous || w.presented.gen <= previous.gen || w.semRev <= rev || p.axUpdates <= ax || !resolved {
			t.Error("occluded frame did not publish its generation, semantics, accessibility and waiter")
		}
		if p.renders != renders || p.attempts != attempts || !w.visualStale || len(w.app.timers) != 0 || len(p.released) != 0 {
			t.Errorf("occluded frame rendered, began a host frame, armed a retry or failed to mark stale: %+v", p)
		}
		if len(p.committed) != 1 || p.committed[0].Rect.X != x {
			t.Errorf("occluded commit did not synchronize host geometry: %+v", p.committed)
		}

		p.covered = false
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if p.renders != renders+1 || p.attempts != attempts+1 || p.rejected != 0 || !slices.Equal(p.before, p.committed) ||
			w.visualStale || len(w.app.timers) != 0 || !slices.Equal(p.released, []uint64{23}) {
			t.Errorf("visible replay did not present the committed host geometry: %+v", p)
		}
	})
}

func withOcclusionFrameProbe(t *testing.T, run func(*windowRuntime, *platformHandler, *occlusionFrameProbe, func(time.Duration))) {
	t.Helper()
	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100) }), HeadlessOptions{ManualClock: true})
	defer h.Close()
	h.do(func() {
		w, p := h.w, &occlusionFrameProbe{}
		w.plat, w.surface = p, p
		defer func() { w.stopOcclusionRetries(); w.plat, w.surface, w.needsFrame = nil, nil, false }()
		run(w, (*platformHandler)(w), p, func(d time.Duration) {
			*w.app.clock = w.app.clock.Add(d)
			w.app.runTimers()
		})
	})
}

func TestOcclusionWakeSignals(t *testing.T) {
	for _, tc := range []struct {
		name                                   string
		signal                                 func(*platformHandler)
		requestsWhenCurrent, requestsWhenStale int
	}{
		{"platform frame", func(h *platformHandler) { h.Frame(platform.FrameInfo{}) }, 0, 0}, // already a frame
		{"focus", func(h *platformHandler) { h.FocusChanged(true) }, 0, 1},                   // WindowActive is fine-grained; static roots stay clean
		{"pointer", func(h *platformHandler) { h.Pointer(platform.PointerEvent{Phase: platform.PointerMove}) }, 0, 1},
		{"key", func(h *platformHandler) { h.Key(platform.KeyEvent{Key: "F12", Down: true}) }, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withOcclusionFrameProbe(t, func(w *windowRuntime, ph *platformHandler, p *occlusionFrameProbe, _ func(time.Duration)) {
				tc.signal(ph)
				if p.requests != tc.requestsWhenCurrent || p.renders != 0 || len(w.app.timers) != 0 {
					t.Errorf("current frame: requests=%d, renders=%d, timers=%d", p.requests, p.renders, len(w.app.timers))
				}
				if w.needsFrame {
					ph.Frame(platform.FrameInfo{}) // consume the ordinary focus invalidation
				}
				p.covered = true
				w.markDirty()
				ph.Frame(platform.FrameInfo{})
				requests, renders := p.requests, p.renders
				tc.signal(ph)
				if p.requests != requests+tc.requestsWhenStale || p.renders != renders || len(w.app.timers) != 1 {
					t.Errorf("stale frame: new requests=%d, new renders=%d, timers=%d", p.requests-requests, p.renders-renders, len(w.app.timers))
				}
			})
		})
	}
}

func TestOcclusionRetriesAreBounded(t *testing.T) {
	for _, tc := range []string{"first frame", "restart on signal", "drawable race"} {
		t.Run(tc, func(t *testing.T) {
			withOcclusionFrameProbe(t, func(w *windowRuntime, ph *platformHandler, p *occlusionFrameProbe, advance func(time.Duration)) {
				switch tc {
				case "first frame":
					w.presented = nil
					p.covered = true
					w.markDirty()
					ph.Frame(platform.FrameInfo{})
				case "restart on signal":
					p.covered = true
					w.markDirty()
					ph.Frame(platform.FrameInfo{})
					ph.Frame(platform.FrameInfo{}) // unrequested wake
					advance(50 * time.Millisecond)
					ph.Key(platform.KeyEvent{Key: "F12", Down: true}) // restart from this point
					ph.Frame(platform.FrameInfo{})                    // consume the immediate request
				case "drawable race":
					p.nextError = errOccluded
					w.markDirty()
					ph.Frame(platform.FrameInfo{})
				}
				if !w.visualStale || w.retryPending {
					t.Error("expected stale visuals without the legacy poll")
				}
				for i, delta := range []time.Duration{100 * time.Millisecond, 150 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond} {
					requests := p.requests
					advance(delta - time.Millisecond)
					if p.requests != requests {
						t.Errorf("retry %d ran early", i+1)
					}
					advance(time.Millisecond)
					if p.requests != requests+1 {
						t.Errorf("retry %d requested %d frames", i+1, p.requests-requests)
					}
					if tc == "drawable race" {
						p.nextError = errOccluded
						if i == 3 {
							w.markDirty() // a coalesced UI request also consumes the marker in produceFrame
						}
					}
					ph.Frame(platform.FrameInfo{})
				}
				requests := p.requests
				advance(2 * time.Second)
				if p.requests != requests || len(w.app.timers) != 0 || !w.visualStale {
					t.Error("retry sequence did not stop after four checks")
				}
			})
		})
	}
}

func TestOcclusionRetriesStop(t *testing.T) {
	for _, tc := range []string{"replay", "new frame", "hide", "close"} {
		t.Run(tc, func(t *testing.T) {
			withOcclusionFrameProbe(t, func(w *windowRuntime, ph *platformHandler, p *occlusionFrameProbe, advance func(time.Duration)) {
				p.covered = true
				w.markDirty()
				ph.Frame(platform.FrameInfo{})
				ph.Frame(platform.FrameInfo{}) // unrequested wake
				advance(100 * time.Millisecond)
				switch tc {
				case "replay", "new frame":
					p.covered = false
					if tc == "new frame" {
						w.markDirty()
					}
					ph.Frame(platform.FrameInfo{})
					if w.visualStale || p.renders != 1 || w.ownFrameAsked {
						t.Error("presentation did not clear stale visuals and consume the request")
					}
				case "hide":
					ph.VisibilityChanged(false)
				case "close":
					ph.Closed()
				}
				if len(w.app.timers) != 0 {
					t.Error("retry timer was not cancelled immediately")
				}
				requests := p.requests
				advance(2 * time.Second)
				if p.requests != requests || len(w.app.timers) != 0 {
					t.Error("retry timer survived presentation, hide or close")
				}
			})
		})
	}
}

func TestOcclusionRetriesAfterShowingHiddenWindow(t *testing.T) {
	withOcclusionFrameProbe(t, func(w *windowRuntime, ph *platformHandler, p *occlusionFrameProbe, advance func(time.Duration)) {
		ph.VisibilityChanged(false)
		w.markDirty()
		ph.Frame(platform.FrameInfo{})
		requests := p.requests
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove})
		ph.Key(platform.KeyEvent{Key: "F12", Down: true})
		ph.Frame(platform.FrameInfo{})
		if p.requests != requests || p.renders != 0 || len(w.app.timers) != 0 {
			t.Error("wake signals affected the hidden window")
		}
		ph.VisibilityChanged(true)
		if p.requests != requests+1 {
			t.Error("show did not request a visual check")
		}
		p.nextError = errOccluded
		ph.Frame(platform.FrameInfo{})
		advance(100 * time.Millisecond)
		if p.requests != requests+2 || p.renders != 1 || !w.visualStale || w.retryPending {
			t.Error("occluded replay after show did not use the bounded sequence")
		}
		ph.Frame(platform.FrameInfo{})
		if p.renders != 2 || w.visualStale || len(w.app.timers) != 0 {
			t.Error("visible retry did not present or cancel the sequence")
		}
	})
}

// A frame committed while occluded was never shown, so an unchanged spinner
// phase must not skip presenting it once the window is uncovered (D601, D202).
func TestOcclusionStaleFrameIgnoresIndicatorSkip(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element { return Div().Size(100).Child(Spinner()) }), HeadlessOptions{ManualClock: true})
	defer h.Close()
	h.do(func() {
		w, p := h.w, &occlusionFrameProbe{}
		w.plat, w.surface = p, p
		defer func() {
			w.stopOcclusionRetries()
			w.stopOccludedAnimTimer()
			w.plat, w.surface, w.needsFrame = nil, nil, false
		}()
		ph := (*platformHandler)(w)
		p.covered = true
		w.markDirty()
		ph.Frame(platform.FrameInfo{})
		if !w.visualStale || p.renders != 0 || !w.animThrottledPending || w.needsFrame {
			t.Fatalf("occluded spinner should be stale and throttled: stale=%v renders=%d pending=%v needs=%v",
				w.visualStale, p.renders, w.animThrottledPending, w.needsFrame)
		}

		// Verify real ManualClock throttling first (<250ms stays idle, 250ms fires the timer),
		// keeping the occluded window unpresented throughout.
		gen := w.gen
		*h.app.clock = h.app.clock.Add(200 * time.Millisecond)
		w.app.runTimers()
		if w.needsFrame {
			t.Fatal("occluded animation fired prematurely before 250ms")
		}
		*h.app.clock = h.app.clock.Add(50 * time.Millisecond)
		w.app.runTimers()
		if !w.needsFrame || !w.repaint {
			t.Fatal("occluded animation tick did not request a repaint at 250ms")
		}
		ph.Frame(platform.FrameInfo{}) // advances spinner phase at t=250ms while still occluded (no render)
		if w.gen <= gen || p.renders != 0 || !w.visualStale || !w.animThrottledPending || w.needsFrame {
			t.Fatalf("occluded 250ms tick did not commit stale repaint cleanly: gen=%d->%d renders=%d stale=%v pending=%v needs=%v",
				gen, w.gen, p.renders, w.visualStale, w.animThrottledPending, w.needsFrame)
		}

		// With ManualClock still frozen at t=250ms and p.covered=true (identical
		// spinner phase), another occluded repaint pass must skip rebuilding (D202).
		genAtTick := w.gen
		w.stepAnimation()
		ph.Frame(platform.FrameInfo{})
		if w.gen != genAtTick || p.renders != 0 || !w.visualStale || !w.animThrottledPending || w.needsFrame {
			t.Fatalf("occluded same-phase frame rebuilt or rendered unexpectedly: gen=%d->%d renders=%d stale=%v pending=%v needs=%v",
				genAtTick, w.gen, p.renders, w.visualStale, w.animThrottledPending, w.needsFrame)
		}

		// Keep ManualClock frozen at t=250ms so the spinner phase remains identical
		// to the occluded commit above. platform.Handler has no explicit occlusion-changed
		// callback (platforms wake the UI thread via input/Frame events); uncover and wake
		// with PointerMove: resumeThrottledAnimation must restore the request immediately
		// and indicator skip must not drop the stale presentation.
		p.covered = false
		ph.Pointer(platform.PointerEvent{Phase: platform.PointerMove, X: -10, Y: -10})
		if !w.needsFrame || !w.repaint || w.animThrottledPending {
			t.Fatalf("uncovered wake did not resume throttled animation: needs=%v repaint=%v pending=%v",
				w.needsFrame, w.repaint, w.animThrottledPending)
		}
		ph.Frame(platform.FrameInfo{})
		if p.renders != 1 || w.visualStale {
			t.Errorf("uncovered window kept the stale picture: renders=%d visualStale=%v", p.renders, w.visualStale)
		}
	})
}

func TestOcclusionLegacyPollAndExpose(t *testing.T) {
	withOcclusionFrameProbe(t, func(w *windowRuntime, ph *platformHandler, p *occlusionFrameProbe, advance func(time.Duration)) {
		w.plat = &p.webFrameProbe                       // does not implement Occlusion
		ph.Frame(platform.FrameInfo{ContentLost: true}) // X11 Expose
		p.nextError = errOccluded
		ph.Frame(platform.FrameInfo{ContentLost: true})
		for i := 0; i < 2; i++ {
			advance(249 * time.Millisecond)
			if p.requests != i {
				t.Error("legacy poll ran before 250 ms")
			}
			advance(time.Millisecond)
			if p.requests != i+1 {
				t.Error("legacy poll did not request a frame")
			}
			if i == 0 {
				p.nextError = errOccluded
			}
			ph.Frame(platform.FrameInfo{})
		}
		if p.renders != 4 || w.visualStale || len(w.app.timers) != 0 {
			t.Error("legacy platform did not redraw Expose and retry until presentation")
		}
	})
}

// Exercise the real UI build/present/commit path with the platform and GPU
// replaced by observers. The host background travels through the ordinary
// GPU scene, while the native path gets its independently computed bounds.
func TestWebViewFrameGeometryAgreement(t *testing.T) {
	x := float32(0)
	overlay := false
	fill := RGB(0x3269aa)
	view := newView(func(*Cx) Element {
		root := Div().ID("root").Size(320).
			Child(Div().ID("scroll").Absolute().Top(24).Left(x).Width(200).Height(150).
				AnimateLayout().Transition(200 * time.Millisecond).Ease(Linear).Column().OverflowYScroll().
				Child(Div().Height(45).Shrink(0)).
				Child(WebView("web").Background(fill).Width(175).Height(180).Shrink(0)).
				Child(Div().Height(190).Shrink(0)))
		if overlay {
			root.Child(Anchored(Div().Width(45).Height(50).Background(RGB(0x330000))).Position(110, 70))
		}
		return root
	})
	h := NewHeadless(view, HeadlessOptions{Width: 320, Height: 320, ManualClock: true})
	defer h.Close()
	p := &webFrameProbe{}
	p.check = func(sc *scene.Scene, specs []platform.HostSpec) {
		if len(specs) != 1 {
			t.Errorf("before render: %+v", specs)
			return
		}
		s := specs[0]
		want := scene.Rect(s.Rect)
		for _, q := range sc.Quads {
			if q.Fill == toSceneColor(fill, 1) && q.Bounds == want {
				return
			}
		}
		t.Errorf("GPU host background did not match pre-render host rectangle %+v", want)
	}
	h.do(func() {
		w := h.w
		w.plat, w.surface = p, p
		defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
		p.committed = slices.Clone(w.lastHosts)
		check := func(name string, mode platform.HostMode) {
			if len(p.before) != 1 || len(p.committed) != 1 {
				t.Errorf("%s: before=%+v committed=%+v", name, p.before, p.committed)
				return
			}
			a, b := p.before[0], p.committed[0]
			if a.Rect != b.Rect || a.Clip != b.Clip || a.Mode != b.Mode || a.Occlude != b.Occlude || a.Mode != mode {
				t.Errorf("%s: before=%+v committed=%+v want mode=%v", name, a, b, mode)
			}
		}
		w.scrollEvent(platform.ScrollEvent{X: 185, Y: 50, DY: 55, Precise: true})
		w.produceFrame(true)
		check("scroll", platform.HostLive)
		x = 100
		w.invalidate(view)
		w.produceFrame(true)
		*w.app.clock = w.app.clock.Add(100 * time.Millisecond)
		w.produceFrame(true)
		check("mid-translation", platform.HostLive)
		*w.app.clock = w.app.clock.Add(150 * time.Millisecond)
		w.produceFrame(true)
		check("settled translation", platform.HostLive)
		overlay = true
		p.nextError = errSkipped
		w.invalidate(view)
		committed := slices.Clone(p.committed)
		w.produceFrame(true)
		p.skippedGeometryCommitted = !slices.Equal(committed, p.committed)
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		check("snapshot after skipped render", platform.HostSnapshot)

		overlay = false
		p.nextError = errOccluded
		w.invalidate(view)
		w.produceFrame(true)
		check("occluded commit", platform.HostLive)
		if !w.visualStale {
			t.Error("occluded commit did not retain a stale surface")
		}
		(*platformHandler)(w).Frame(platform.FrameInfo{})
		if w.visualStale {
			t.Error("replaying the committed frame did not clear the stale surface")
		}
	})
	if p.rejected != 2 || !p.skippedGeometryCommitted || p.attempts < 5 {
		t.Fatalf("attempts=%d rejected=%d skipped frame changed committed geometry=%v", p.attempts, p.rejected, p.skippedGeometryCommitted)
	}
}
