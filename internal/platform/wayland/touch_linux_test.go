//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type directTestHandler struct {
	platform.Handler
	pointers   []platform.PointerEvent
	region     platform.WindowRegion
	onRegionAt func(x, y float32) platform.WindowRegion
	onPointer  func(platform.PointerEvent)
}

func (h *directTestHandler) WindowRegionAt(x, y float32) platform.WindowRegion {
	if h.onRegionAt != nil {
		return h.onRegionAt(x, y)
	}
	if h.region != 0 {
		return h.region
	}
	return platform.WindowRegionClient
}

func (h *directTestHandler) Pointer(e platform.PointerEvent) {
	h.pointers = append(h.pointers, e)
	if h.onPointer != nil {
		h.onPointer(e)
	}
}

func (*directTestHandler) VisibilityChanged(bool) {}

func fixed(v float32) uintptr {
	return uintptr(int32(math.Round(float64(v) * 256)))
}

func newDirectTestPlatform(wins map[uintptr]*window) (*Platform, *inputSeat) {
	mc, _, _ := newMockTabletClient()
	p := &Platform{
		client:  mc,
		windows: wins,
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
	}
	inp := &input{p: p, seats: make(map[uint32]*inputSeat)}
	p.input = inp
	s := &inputSeat{input: inp, proxy: 100, version: 10}
	inp.seats[1] = s
	for surf, w := range wins {
		if w.p == nil {
			w.p = p
		}
		if w.surface == 0 {
			w.surface = surf
		}
	}
	return p, s
}

func newMockTabletClient() (*client, *[]uintptr, *[]uintptr) {
	var released []uintptr
	var destroyed []uintptr
	nextProxy := uintptr(500)
	c := &client{
		version: func(uintptr) uint32 { return 1 },
		marshal: func(proxy uintptr, op uint32, iface *wlInterface, _ uint32, flags uint32, _ *uintptr) uintptr {
			if flags&1 != 0 {
				released = append(released, proxy)
				return 0
			}
			if iface != nil {
				nextProxy++
				return nextProxy
			}
			return 0
		},
		addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
		destroyProxy: func(proxy uintptr) {
			destroyed = append(destroyed, proxy)
		},
	}
	return c, &released, &destroyed
}

func TestTouchMultiSeatPrimaryAndEllipseProjection(t *testing.T) {
	h := &directTestHandler{}
	w := &window{handler: h, width: 200, height: 150}
	p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w})
	s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
	p.input.seats[2] = s2

	// Multi-seat primary rule: first active contact on w is primary until all leave.
	s1.touchEvent(0, []uintptr{10, 100, 5, 1, fixed(10), fixed(20)})
	s1.touchEvent(3, nil)
	s2.touchEvent(0, []uintptr{11, 105, 5, 1, fixed(30), fixed(40)})
	s2.touchEvent(3, nil)
	s1.touchEvent(1, []uintptr{12, 110, 1})
	s1.touchEvent(3, nil)
	s1.touchEvent(0, []uintptr{13, 115, 5, 2, fixed(50), fixed(60)})
	s1.touchEvent(3, nil)
	s2.touchEvent(1, []uintptr{14, 120, 1})
	s2.touchEvent(3, nil)
	s1.touchEvent(1, []uintptr{15, 125, 2})
	s1.touchEvent(3, nil)
	s1.touchEvent(0, []uintptr{16, 130, 5, 3, fixed(70), fixed(80)})
	s1.touchEvent(3, nil)

	wantPrimary := []struct {
		phase   platform.PointerPhase
		primary bool
	}{
		{platform.PointerDown, true},
		{platform.PointerDown, false},
		{platform.PointerUp, true},
		{platform.PointerLeave, true},
		{platform.PointerDown, false},
		{platform.PointerUp, false},
		{platform.PointerLeave, false},
		{platform.PointerUp, false},
		{platform.PointerLeave, false},
		{platform.PointerDown, true},
	}
	if len(h.pointers) != len(wantPrimary) {
		t.Fatalf("pointers len = %d, got %+v", len(h.pointers), h.pointers)
	}
	for i, want := range wantPrimary {
		if h.pointers[i].Phase != want.phase || h.pointers[i].Primary != want.primary {
			t.Fatalf("pointers[%d] = %+v, want phase=%v primary=%v", i, h.pointers[i], want.phase, want.primary)
		}
	}
	s1.touchEvent(1, []uintptr{17, 135, 3})
	s1.touchEvent(3, nil)
	if s1.serial.value != 17 {
		t.Fatalf("wl_touch.up did not record serial: got %d", s1.serial.value)
	}

	// down + shape + orientation + frame produces a single PointerDown with ellipse and zero redundant Move.
	h.pointers = nil
	s1.touchEvent(0, []uintptr{20, 200, 5, 4, fixed(15), fixed(25)})
	s1.touchEvent(5, []uintptr{4, fixed(20), fixed(10)})
	s1.touchEvent(6, []uintptr{4, fixed(90)})
	s1.touchEvent(3, nil)
	if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerDown ||
		h.pointers[0].Pressure != defaultContactPressure ||
		math.Abs(float64(h.pointers[0].ContactWidth-20)) > 0.05 ||
		math.Abs(float64(h.pointers[0].ContactHeight-10)) > 0.05 {
		t.Fatalf("down+shape+orientation produced %+v", h.pointers)
	}

	// shape-only frame emits Move with zero Time and persists across frames; shape+up emits no redundant Move.
	h.pointers = nil
	s1.touchEvent(5, []uintptr{4, fixed(16), fixed(8)})
	s1.touchEvent(6, []uintptr{4, fixed(0)})
	s1.touchEvent(3, nil)
	if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerMove || !h.pointers[0].Time.IsZero() ||
		math.Abs(float64(h.pointers[0].ContactWidth-8)) > 0.05 ||
		math.Abs(float64(h.pointers[0].ContactHeight-16)) > 0.05 {
		t.Fatalf("shape-only frame produced %+v", h.pointers)
	}
	h.pointers = nil
	s1.touchEvent(5, []uintptr{4, fixed(12), fixed(6)})
	s1.touchEvent(1, []uintptr{21, 220, 4})
	s1.touchEvent(3, nil)
	if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerUp || h.pointers[1].Phase != platform.PointerLeave ||
		h.pointers[0].Pressure != 0 ||
		math.Abs(float64(h.pointers[0].ContactWidth-6)) > 0.05 ||
		math.Abs(float64(h.pointers[0].ContactHeight-12)) > 0.05 ||
		h.pointers[1].ContactWidth != 0 || h.pointers[1].ContactHeight != 0 {
		t.Fatalf("shape+up frame produced %+v", h.pointers)
	}

	// Short args are ignored safely.
	for _, tc := range []struct {
		op   uint32
		args []uintptr
	}{
		{0, []uintptr{1, 2, 3}},
		{1, []uintptr{1}},
		{2, []uintptr{1, 2}},
		{5, []uintptr{1, 2}},
		{6, []uintptr{1}},
	} {
		s1.touchEvent(tc.op, tc.args)
	}
	if len(s1.touch.pending) != 0 {
		t.Fatalf("short touch args queued ops: %+v", s1.touch.pending)
	}
}

func TestTouchNumericHelpers(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	for _, tc := range []struct {
		name           string
		maj, minr, deg float32
		wantW, wantH   float32
	}{
		{name: "zero_deg", maj: 20, minr: 10, deg: 0, wantW: 10, wantH: 20},
		{name: "ninety_deg", maj: 20, minr: 10, deg: 90, wantW: 20, wantH: 10},
		{name: "forty_five", maj: 10, minr: 0, deg: 45, wantW: 7.071, wantH: 7.071},
		{name: "circle", maj: 12, minr: 12, deg: 37, wantW: 12, wantH: 12},
		{name: "negative_and_nan", maj: -5, minr: 8, deg: nan, wantW: 8, wantH: 0},
		{name: "zero_zero", maj: 0, minr: 0, deg: 45, wantW: 0, wantH: 0},
	} {
		w, h := touchContactSize(tc.maj, tc.minr, tc.deg)
		if math.Abs(float64(w-tc.wantW)) > 0.01 || math.Abs(float64(h-tc.wantH)) > 0.01 {
			t.Errorf("%s: touchContactSize = (%v, %v), want (%v, %v)", tc.name, w, h, tc.wantW, tc.wantH)
		}
	}
	if clampFloat32(nan, -1, 1) != 0 || clampFloat32(-5, -1, 1) != -1 || clampFloat32(5, -1, 1) != 1 || clampFloat32(0.4, -1, 1) != 0.4 {
		t.Fatal("clampFloat32 mismatch")
	}
	if normalizeTwist(nan) != 0 || normalizeTwist(inf) != 0 || normalizeTwist(-90) != 270 || normalizeTwist(360) != 0 ||
		normalizeTwist(float32(math.Copysign(0, -1))) != 0 || normalizeTwist(45) != 45 {
		t.Fatal("normalizeTwist mismatch")
	}
}

func TestTouchReentrancyABAAndPlaceholder(t *testing.T) {
	t.Run("same_frame_down_motion_up_and_reuse_id", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150}
		w2 := &window{handler: h2, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

		// First establish active contact id=7 on w1, then in one frame move+up id=7 and down id=7 on w2.
		s.touchEvent(0, []uintptr{1, 10, 5, 7, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		h1.pointers = nil
		s.touchEvent(2, []uintptr{11, 7, fixed(20), fixed(20)})
		s.touchEvent(1, []uintptr{2, 12, 7})
		s.touchEvent(0, []uintptr{3, 13, 6, 7, fixed(30), fixed(30)})
		s.touchEvent(2, []uintptr{14, 7, fixed(40), fixed(40)})
		s.touchEvent(1, []uintptr{4, 15, 7})
		s.touchEvent(3, nil)

		if len(h1.pointers) != 3 || h1.pointers[0].Phase != platform.PointerMove || h1.pointers[1].Phase != platform.PointerUp || h1.pointers[2].Phase != platform.PointerLeave {
			t.Fatalf("w1 sequence = %+v", h1.pointers)
		}
		if len(h2.pointers) != 4 || h2.pointers[0].Phase != platform.PointerDown || h2.pointers[1].Phase != platform.PointerMove ||
			h2.pointers[2].Phase != platform.PointerUp || h2.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("w2 sequence = %+v", h2.pointers)
		}
	})

	t.Run("hidden_placeholder_and_rejected_down_do_not_kill_active_id", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150, hidden: true}
		w2 := &window{handler: h2, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

		s.touchEvent(0, []uintptr{1, 10, 6, 7, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		h2.pointers = nil
		// Down on hidden w1 queues a placeholder; subsequent motion/up for id=7 merge into it and are swallowed.
		s.touchEvent(0, []uintptr{2, 11, 5, 7, fixed(1), fixed(1)})
		s.touchEvent(2, []uintptr{12, 7, fixed(2), fixed(2)})
		s.touchEvent(1, []uintptr{3, 13, 7})
		s.touchEvent(3, nil)
		if len(h2.pointers) != 0 || !s.hasDirectContactOn(w2) {
			t.Fatalf("hidden placeholder affected active contact on w2: ptrs=%+v", h2.pointers)
		}
		// Down on visible w1 which gets hidden before frame commit is rejected without leaking up to w2.
		w1.hidden = false
		s.touchEvent(0, []uintptr{4, 14, 5, 7, fixed(1), fixed(1)})
		s.touchEvent(2, []uintptr{15, 7, fixed(3), fixed(3)})
		s.touchEvent(1, []uintptr{5, 16, 7})
		w1.hideSurface()
		s.touchEvent(3, nil)
		if len(h2.pointers) != 0 || !s.hasDirectContactOn(w2) {
			t.Fatalf("rejected down leaked motion/up to w2: ptrs=%+v", h2.pointers)
		}
	})

	t.Run("hide_activate_aba_and_reentrant_frame_queues_fifo", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150}
		w2 := &window{handler: h2, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

		reentered := false
		h1.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown && !reentered {
				reentered = true
				w1.Hide()
				w1.Activate()
				// Reentrant down+frame for id=2 is queued behind the active outer frame via FIFO.
				s.touchEvent(0, []uintptr{50, 50, 6, 2, fixed(22), fixed(33)})
				s.touchEvent(3, nil)
			}
		}
		// Outer frame: op0 down(w1, id=1), op1 down(w1, id=3) blocked by inputGen, op2 motion/up(id=2) runs before queued frame.
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(5), fixed(5)})
		s.touchEvent(0, []uintptr{2, 11, 5, 3, fixed(6), fixed(6)})
		s.touchEvent(2, []uintptr{12, 2, fixed(99), fixed(99)})
		s.touchEvent(1, []uintptr{3, 13, 2})
		s.touchEvent(3, nil)

		if len(h1.pointers) != 3 || h1.pointers[0].Phase != platform.PointerDown ||
			h1.pointers[1].Phase != platform.PointerCancel || h1.pointers[2].Phase != platform.PointerLeave {
			t.Fatalf("w1 Hide+Activate ABA sequence = %+v", h1.pointers)
		}
		if len(h2.pointers) != 1 || h2.pointers[0].Phase != platform.PointerDown || h2.pointers[0].X != 22 || !s.hasDirectContactOn(w2) {
			t.Fatalf("outer op killed reentrant contact on w2: ptrs=%+v", h2.pointers)
		}
	})

	t.Run("duplicate_id_retires_old_and_region_at_reentry_and_cancel_mid_frame", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150, current: wlConfigureState{csd: true}}
		w2 := &window{handler: h2, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

		// Duplicate id=7 retires old contact on w2 and accepts new contact on w1.
		s.touchEvent(0, []uintptr{1, 10, 6, 7, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		h2.pointers = nil
		h1.onRegionAt = func(float32, float32) platform.WindowRegion {
			w1.Hide()
			w1.Activate()
			return platform.WindowRegionClient
		}
		s.touchEvent(0, []uintptr{2, 20, 5, 7, fixed(40), fixed(40)})
		s.touchEvent(3, nil)
		if len(h2.pointers) != 2 || h2.pointers[0].Phase != platform.PointerCancel || len(h1.pointers) != 0 {
			t.Fatalf("duplicate id + WindowRegionAt Hide+Activate: h2=%+v h1=%+v", h2.pointers, h1.pointers)
		}

		// Duplicate id=7 where cancel callback hides w1 aborts replacing w1.
		h1.onRegionAt = nil
		w1.current.csd = false
		s.touchEvent(0, []uintptr{3, 30, 5, 7, fixed(20), fixed(20)})
		s.touchEvent(3, nil)
		h1.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				w1.Hide()
				w1.Activate()
			}
		}
		s.touchEvent(0, []uintptr{4, 40, 5, 7, fixed(30), fixed(30)})
		s.touchEvent(3, nil)
		if s.hasDirectContactOn(w1) {
			t.Fatal("duplicate id created contact after retiring callback Hide+Activate")
		}

		// Mid-frame cancel clears pending backing array and aborts remaining ops.
		h1.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown {
				s.touchEvent(4, nil)
			}
		}
		s.touchEvent(0, []uintptr{5, 50, 5, 8, fixed(10), fixed(10)})
		s.touchEvent(0, []uintptr{6, 51, 6, 9, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		if s.hasActiveDirectContact() || len(h2.pointers) != 2 {
			t.Fatalf("mid-frame cancel did not abort remaining op: contacts=%+v h2=%+v", s.touch.contacts, h2.pointers)
		}
		// Queue a down then cancel directly and verify backing array slot was zeroed.
		s.touchEvent(0, []uintptr{7, 60, 5, 10, fixed(10), fixed(10)})
		s.touchEvent(4, nil)
		if raw := s.touch.pending[:1]; raw[0].downWindow != nil {
			t.Fatal("cancelTouch retained *window in pending backing array")
		}
	})

	t.Run("chrome_only_resize_and_capabilities_cleanup", func(t *testing.T) {
		mc, released, destroyed := newMockTabletClient()
		h := &directTestHandler{region: platform.WindowRegionClient}
		w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		p.client = mc
		p.proxies = make(map[uintptr]struct{})
		p.tokens = make(map[uintptr]uintptr)
		s.touchCapabilities(true)
		if s.touchProxy == 0 {
			t.Fatal("touchCapabilities(true) did not create wl_touch")
		}

		// Touch on CSD top-left resize edge marks chromeOnly and suppresses client events.
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(1), fixed(1)})
		s.touchEvent(3, nil)
		if !s.hasActiveDirectContact() || len(h.pointers) != 0 {
			t.Fatalf("resize edge touch state wrong: active=%v ptrs=%+v", s.hasActiveDirectContact(), h.pointers)
		}
		s.touchEvent(2, []uintptr{11, 1, fixed(2), fixed(2)})
		s.touchEvent(3, nil)
		s.touchCapabilities(false)
		if s.touchProxy != 0 || s.hasActiveDirectContact() || len(h.pointers) != 0 || len(*released) != 1 {
			t.Fatalf("touchCapabilities(false) wrong: proxy=%d ptrs=%+v released=%v", s.touchProxy, h.pointers, *released)
		}

		// skipNativeCleanup uses forget instead of releaseDevice.
		s.touchCapabilities(true)
		p.renderAbandoned.Store(true)
		s.touchCapabilities(false)
		if s.touchProxy != 0 || len(*released) != 1 || len(*destroyed) != 0 {
			t.Fatalf("skipNativeCleanup touchCapabilities(false) released=%v destroyed=%v", *released, *destroyed)
		}
	})
}

func TestTouchSlowPathsAndLimits(t *testing.T) {
	h := &directTestHandler{}
	w := &window{handler: h, width: 200, height: 150}
	_, s := newDirectTestPlatform(map[uintptr]*window{5: w})

	// inlineTouchFrameCap (8) vs heap snapshot (9).
	for i := range inlineTouchFrameCap {
		s.touchEvent(0, []uintptr{uintptr(10 + i), uintptr(10 + i), 5, uintptr(i), fixed(float32(i)), fixed(10)})
	}
	s.touchEvent(3, nil)
	if len(s.touch.contacts) != inlineTouchFrameCap {
		t.Fatalf("inline frame count = %d, want %d", len(s.touch.contacts), inlineTouchFrameCap)
	}
	s.cancelTouch()
	for i := range inlineTouchFrameCap + 1 {
		s.touchEvent(0, []uintptr{uintptr(20 + i), uintptr(20 + i), 5, uintptr(i), fixed(float32(i)), fixed(10)})
	}
	s.touchEvent(3, nil)
	if len(s.touch.contacts) != inlineTouchFrameCap+1 {
		t.Fatalf("heap frame count = %d, want %d", len(s.touch.contacts), inlineTouchFrameCap+1)
	}

	// inlineTouchCancelCap (9 contacts already hits heap cancel path).
	h.pointers = nil
	s.cancelTouch()
	cancels := 0
	for _, e := range h.pointers {
		if e.Phase == platform.PointerCancel {
			cancels++
		}
	}
	if cancels != inlineTouchFrameCap+1 || len(s.touch.contacts) != 0 {
		t.Fatalf("heap cancel count = %d, remaining = %d", cancels, len(s.touch.contacts))
	}

	// maxActiveTouchContacts (64 accepted, 65th rejected).
	for i := range maxActiveTouchContacts + 1 {
		s.touchEvent(0, []uintptr{uintptr(100 + i), uintptr(100 + i), 5, uintptr(i), fixed(5), fixed(5)})
	}
	s.touchEvent(3, nil)
	if len(s.touch.contacts) != maxActiveTouchContacts {
		t.Fatalf("active contacts = %d, want cap %d", len(s.touch.contacts), maxActiveTouchContacts)
	}
	s.cancelTouch()

	// maxPendingTouchOps (128 accepted, 129th down and 129th target op dropped).
	for i := range maxPendingTouchOps + 2 {
		s.touchEvent(0, []uintptr{uintptr(i), uintptr(i), 5, uintptr(i), fixed(5), fixed(5)})
	}
	if len(s.touch.pending) != maxPendingTouchOps {
		t.Fatalf("pending down ops = %d, want cap %d", len(s.touch.pending), maxPendingTouchOps)
	}
	s.touchEvent(2, []uintptr{999, 9999, fixed(5), fixed(5)})
	if len(s.touch.pending) != maxPendingTouchOps {
		t.Fatalf("pending motion op exceeded cap: %d", len(s.touch.pending))
	}
	s.cancelTouch()
}

func TestChromeSSOTAndLifecycle(t *testing.T) {
	t.Run("csd_toggle_off_still_releases_press_seat", func(t *testing.T) {
		h := &directTestHandler{region: platform.WindowRegionMove}
		w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})

		s.touchEvent(0, []uintptr{41, 10, 5, 1, fixed(50), fixed(12)})
		s.touchEvent(3, nil)
		if w.pressSeat != s.proxy || w.pressPointerID <= 0 || s.captionGrabs[w].seat != s {
			t.Fatalf("expected CSD touch grab: pressSeat=%d pressPtr=%d grab=%+v", w.pressSeat, w.pressPointerID, s.captionGrabs[w])
		}
		w.current.csd = false
		s.touchEvent(1, []uintptr{42, 20, 1})
		s.touchEvent(3, nil)
		if w.pressSeat != 0 || w.pressPointerID != 0 || s.captionGrabs[w].seat != nil {
			t.Fatalf("csd toggle deadlocked pressSeat: pressSeat=%d pressPtr=%d grab=%+v", w.pressSeat, w.pressPointerID, s.captionGrabs[w])
		}
	})

	t.Run("multi_seat_mouse_and_touch_do_not_split_chrome_owner", func(t *testing.T) {
		h := &directTestHandler{region: platform.WindowRegionClient}
		w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
		p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w})
		s2 := &inputSeat{input: p.input, proxy: 101, version: 10, pointed: w}
		p.input.seats[2] = s2

		// s1 touch holds pressSeat on CSD client area; s2 mouse down must not overwrite, up must not clear.
		s1.touchEvent(0, []uintptr{10, 10, 5, 1, fixed(50), fixed(50)})
		s1.touchEvent(3, nil)
		touchPtrID := w.pressPointerID
		s2.pointerEvent(3, []uintptr{20, 20, 0x110, 1})
		if w.pressSeat != s1.proxy || w.pressPointerID != touchPtrID {
			t.Fatalf("mouse overwrote touch pressSeat: seat=%d ptr=%d", w.pressSeat, w.pressPointerID)
		}
		s2.pointerEvent(3, []uintptr{21, 21, 0x110, 0})
		if w.pressSeat != s1.proxy || w.pressPointerID != touchPtrID {
			t.Fatalf("mouse up cleared touch pressSeat: seat=%d ptr=%d", w.pressSeat, w.pressPointerID)
		}
		// WindowRegionAt returning after CSD turns off does not claim chrome or caption grab.
		s1.touchEvent(1, []uintptr{11, 25, 1})
		s1.touchEvent(3, nil)
		h.onRegionAt = func(float32, float32) platform.WindowRegion {
			w.current.csd = false
			return platform.WindowRegionMove
		}
		s2.pointerEvent(3, []uintptr{22, 30, 0x110, 1})
		if w.pressSeat != 0 || s2.captionGrabs[w].seat != nil {
			t.Fatalf("mouse claimed chrome after WindowRegionAt cleared csd: seat=%d grab=%+v", w.pressSeat, s2.captionGrabs[w])
		}
	})

	t.Run("hide_and_tray_panel_activate_reentry_and_pending_motion_and_modal", func(t *testing.T) {
		h := &directTestHandler{}
		w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
		w2 := &window{handler: &directTestHandler{}, width: 200, height: 150}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: w, 6: w2})
		tp := &trayPanel{window: w}

		// Hide with pendingMotion targeting w2 discards pendingMotion and saves (xPos, yPos).
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(20), fixed(20)})
		s.touchEvent(3, nil)
		p.input.pendingMotion = pendingPointerMotion{seat: s, window: w2, x: 77, y: 88, valid: true}
		h.pointers = nil
		h.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				w.Activate()
			}
		}
		w.Hide()
		if p.input.pendingMotion.valid || s.xPos != 77 || s.yPos != 88 {
			t.Fatalf("hide did not discard pendingMotion symmetrically: valid=%v pos=(%v,%v)", p.input.pendingMotion.valid, s.xPos, s.yPos)
		}
		if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerCancel || h.pointers[1].Phase != platform.PointerLeave {
			t.Fatalf("hide+activate truncated retire: %+v", h.pointers)
		}

		// trayPanel.HidePanel delivers full cancel+leave even if callback reactivates.
		w.panel = tp
		s.touchEvent(0, []uintptr{2, 20, 5, 2, fixed(20), fixed(20)})
		s.touchEvent(3, nil)
		h.pointers = nil
		tp.HidePanel()
		if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerCancel || h.pointers[1].Phase != platform.PointerLeave {
			t.Fatalf("trayPanel.HidePanel truncated retire: %+v", h.pointers)
		}

		// SetModalBlocked(true) clears press* and captionGrabs independent of skipNativeCleanup.
		w.panel = nil
		h.onPointer = nil
		h.region = platform.WindowRegionMove
		p.renderAbandoned.Store(true)
		s.touchEvent(0, []uintptr{3, 30, 5, 3, fixed(20), fixed(10)})
		s.touchEvent(3, nil)
		w.SetModalBlocked(true)
		if w.pressSeat != 0 || w.pressPointerID != 0 || p.input.captionGrabs[w].seat != nil {
			t.Fatalf("SetModalBlocked(true) left chrome state: seat=%d ptr=%d grab=%+v", w.pressSeat, w.pressPointerID, p.input.captionGrabs[w])
		}
		// After unblocking, a new pointer claims pressSeat; old touch up must not clear it.
		w.SetModalBlocked(false)
		w.pressSeat, w.pressPointerID = 999, 999
		s.touchEvent(1, []uintptr{4, 35, 3})
		s.touchEvent(3, nil)
		if w.pressSeat != 999 || w.pressPointerID != 999 {
			t.Fatalf("old touch up cleared newer press owner: seat=%d ptr=%d", w.pressSeat, w.pressPointerID)
		}

		// directWindowClosed clears pending downWindow while preserving placeholder slot.
		s.touchEvent(0, []uintptr{5, 40, 5, 4, fixed(10), fixed(10)})
		s.directWindowClosed(w)
		if len(s.touch.pending) != 1 || s.touch.pending[0].downWindow != nil || !s.touch.pending[0].hasDown {
			t.Fatalf("directWindowClosed did not preserve cleared placeholder: %+v", s.touch.pending)
		}
	})
}

func TestTouchFullQueueActiveUpAndDuplicateUp(t *testing.T) {
	h := &directTestHandler{}
	w := &window{handler: h, width: 200, height: 150}
	_, s := newDirectTestPlatform(map[uintptr]*window{5: w})

	// Establish active contact id=7 first.
	s.touchEvent(0, []uintptr{1, 10, 5, 7, fixed(10), fixed(10)})
	s.touchEvent(3, nil)
	if !s.hasDirectContactOn(w) {
		t.Fatal("expected active touch contact id=7")
	}

	// Fill pending queue to maxPendingTouchOps with unrelated ops.
	for i := range maxPendingTouchOps {
		s.touchEvent(0, []uintptr{uintptr(10 + i), uintptr(10 + i), 5, uintptr(100 + i), fixed(5), fixed(5)})
	}
	if len(s.touch.pending) != maxPendingTouchOps {
		t.Fatalf("pending len = %d, want %d", len(s.touch.pending), maxPendingTouchOps)
	}

	// Inactive up is dropped when queue is full.
	s.touchEvent(1, []uintptr{200, 50, 99})
	if len(s.touch.pending) != maxPendingTouchOps {
		t.Fatalf("inactive up bypassed cap: len=%d", len(s.touch.pending))
	}

	// Active up for id=7 is admitted once, duplicate up for id=7 is suppressed, and frame releases id=7.
	s.touchEvent(1, []uintptr{201, 51, 7})
	if len(s.touch.pending) != maxPendingTouchOps+1 {
		t.Fatalf("active up dropped at cap: len=%d want %d", len(s.touch.pending), maxPendingTouchOps+1)
	}
	s.touchEvent(1, []uintptr{202, 52, 7})
	if len(s.touch.pending) != maxPendingTouchOps+1 {
		t.Fatalf("duplicate active up bypassed dedupe: len=%d want %d", len(s.touch.pending), maxPendingTouchOps+1)
	}
	h.pointers = nil
	s.touchEvent(3, nil)
	if s.touchIndexByID(7) >= 0 {
		t.Fatalf("active contact id=7 stayed stuck after full-queue up: contacts=%d", len(s.touch.contacts))
	}
	sawUp := false
	for _, e := range h.pointers {
		if e.Phase == platform.PointerUp && e.X == 10 {
			sawUp = true
		}
	}
	if !sawUp {
		t.Fatalf("full-queue active up was not delivered: ptrs=%+v", h.pointers)
	}
}

func TestTouchFIFOQueueAndOverflow(t *testing.T) {
	t.Run("reentrant_same_op_down_up_and_second_window_and_cancel_recovery", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150}
		w2 := &window{handler: h2, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

		reentered := false
		h1.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown && !reentered {
				reentered = true
				s.touchEvent(0, []uintptr{20, 20, 5, 3, fixed(15), fixed(25)})
				s.touchEvent(1, []uintptr{21, 21, 3})
				s.touchEvent(3, nil)
			}
		}
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(5), fixed(5)})
		s.touchEvent(0, []uintptr{2, 11, 6, 2, fixed(6), fixed(6)})
		s.touchEvent(3, nil)

		if len(h2.pointers) != 1 || h2.pointers[0].Phase != platform.PointerDown {
			t.Fatalf("second window op dropped during reentrant FIFO drain: %+v", h2.pointers)
		}
		if len(h1.pointers) != 4 || h1.pointers[0].Phase != platform.PointerDown ||
			h1.pointers[1].Phase != platform.PointerDown || h1.pointers[2].Phase != platform.PointerUp ||
			h1.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("reentrant down+up sequence wrong: %+v", h1.pointers)
		}
		if s.touchIndexByID(3) >= 0 || s.touch.flushing {
			t.Fatalf("reentrant touch contact stayed stuck or flushing left true: contacts=%d flushing=%v", len(s.touch.contacts), s.touch.flushing)
		}

		// cancelTouch inside an outer frame stops remaining ops, clears queues, and lets later frames drain normally.
		s.touchEvent(1, []uintptr{22, 11, 2})
		s.touchEvent(3, nil)
		h1.pointers, h2.pointers = nil, nil
		canceled := false
		h1.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown && !canceled {
				canceled = true
				s.touchEvent(0, []uintptr{30, 30, 6, 8, fixed(1), fixed(2)})
				s.touchEvent(3, nil)
				s.cancelTouch()
			}
		}
		s.touchEvent(0, []uintptr{3, 12, 5, 4, fixed(10), fixed(10)})
		s.touchEvent(0, []uintptr{4, 13, 6, 5, fixed(12), fixed(12)})
		s.touchEvent(3, nil)
		if len(h2.pointers) != 0 || len(s.touch.readyFrames) != 0 || s.touch.flushing {
			t.Fatalf("cancelTouch did not halt outer frame and clear queue: h2=%+v ready=%d flushing=%v",
				h2.pointers, len(s.touch.readyFrames), s.touch.flushing)
		}
		h1.onPointer = nil
		s.touchEvent(0, []uintptr{5, 14, 6, 6, fixed(30), fixed(40)})
		s.touchEvent(3, nil)
		if len(h2.pointers) != 1 || h2.pointers[0].Phase != platform.PointerDown {
			t.Fatalf("touch frame after cancelTouch failed: %+v", h2.pointers)
		}
	})

	t.Run("overflow_truncates_outer_frame_and_drops_cancel_reentry", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150}
		w2 := &window{handler: h2, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

		overflowed := false
		cancelReentered := false
		h1.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown && !overflowed {
				overflowed = true
				for i := range maxQueuedTouchFrames + 1 {
					s.touchEvent(0, []uintptr{uintptr(100 + i), uintptr(100 + i), 6, uintptr(50 + i), fixed(1), fixed(1)})
					s.touchEvent(3, nil)
				}
			}
			if e.Phase == platform.PointerCancel && !cancelReentered {
				cancelReentered = true
				s.touchEvent(0, []uintptr{200, 200, 6, 99, fixed(9), fixed(9)})
				s.touchEvent(3, nil)
			}
		}
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(5), fixed(5)})
		s.touchEvent(0, []uintptr{2, 11, 6, 2, fixed(6), fixed(6)})
		s.touchEvent(3, nil)
		if !cancelReentered || len(h2.pointers) != 0 || len(s.touch.contacts) != 0 ||
			s.touch.flushing || s.touch.readyOverflowed || len(s.touch.readyFrames) != 0 {
			t.Fatalf("overflow failed: cancelReentered=%v h2=%+v contacts=%d flushing=%v ov=%v ready=%d",
				cancelReentered, h2.pointers, len(s.touch.contacts), s.touch.flushing, s.touch.readyOverflowed, len(s.touch.readyFrames))
		}
		// Subsequent frames after overflow unwind work normally again.
		h1.onPointer = nil
		s.touchEvent(0, []uintptr{3, 12, 6, 7, fixed(15), fixed(25)})
		s.touchEvent(3, nil)
		if len(h2.pointers) != 1 || h2.pointers[0].Phase != platform.PointerDown {
			t.Fatalf("frame after overflow failed: %+v", h2.pointers)
		}
	})

	t.Run("touch_capabilities_disabled_clears_ready_frames_and_window_refs", func(t *testing.T) {
		h := &directTestHandler{}
		w := &window{handler: h, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		s.touchProxy = 44
		s.touch.readyFrames = [][]pendingTouchOp{{{id: 1, hasDown: true, downWindow: w}}}
		s.clearTouchWindowRefs(w)
		if s.touch.readyFrames[0][0].downWindow != nil {
			t.Fatal("clearTouchWindowRefs left downWindow in readyFrames")
		}
		s.touchCapabilities(false)
		if s.touchProxy != 0 || len(s.touch.readyFrames) != 0 {
			t.Fatalf("touchCapabilities(false) left state: proxy=%d ready=%d", s.touchProxy, len(s.touch.readyFrames))
		}
	})

	t.Run("shutdown_during_frame_breaks_outer_loop_cleanly", func(t *testing.T) {
		h := &directTestHandler{}
		w := &window{handler: h, width: 200, height: 150}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		h.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown {
				p.advanceLifecycle(lifecycleShuttingDown)
			}
		}
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(5), fixed(5)})
		s.touchEvent(3, nil)
		if s.touch.flushing || s.touch.readyOverflowed {
			t.Fatalf("shutdown left flushing flags: flushing=%v ov=%v", s.touch.flushing, s.touch.readyOverflowed)
		}
	})
}

func TestTouchRegionAtOverflowAbortsChromeAndDown(t *testing.T) {
	h1, h2 := &directTestHandler{}, &directTestHandler{}
	w1 := &window{
		handler: h1,
		options: platform.WindowOptions{Resizable: true},
		top:     77,
		width:   200,
		height:  150,
		current: wlConfigureState{csd: true},
	}
	w2 := &window{handler: h2, width: 200, height: 150}
	p, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})

	resizeCalls := 0
	origMarshal := p.client.marshal
	p.client.marshal = func(proxy uintptr, op uint32, iface *wlInterface, ver, flags uint32, args *uintptr) uintptr {
		if proxy == w1.top && op == 6 {
			resizeCalls++
		}
		return origMarshal(proxy, op, iface, ver, flags, args)
	}
	overflowed := false
	h1.onRegionAt = func(float32, float32) platform.WindowRegion {
		if !overflowed {
			overflowed = true
			for i := range maxQueuedTouchFrames + 1 {
				s.touchEvent(0, []uintptr{uintptr(100 + i), uintptr(100 + i), 6, uintptr(50 + i), fixed(1), fixed(1)})
				s.touchEvent(3, nil)
			}
		}
		return platform.WindowRegionClient
	}
	s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(198), fixed(50)})
	s.touchEvent(3, nil)

	if !overflowed || resizeCalls != 0 || w1.pressSeat != 0 || len(h1.pointers) != 0 || len(h2.pointers) != 0 ||
		s.touch.flushing || s.touch.readyOverflowed || len(s.touch.readyFrames) != 0 {
		t.Fatalf("WindowRegionAt overflow leaked chrome/down: overflowed=%v resize=%d pressSeat=%d h1=%+v h2=%+v flushing=%v ov=%v ready=%d",
			overflowed, resizeCalls, w1.pressSeat, h1.pointers, h2.pointers, s.touch.flushing, s.touch.readyOverflowed, len(s.touch.readyFrames))
	}

	// Duplicate touch ID cancellation callback triggering overflow also aborts before WindowRegionAt/Down.
	h1.onRegionAt = nil
	h1.pointers, h2.pointers = nil, nil
	s.touchEvent(0, []uintptr{2, 20, 5, 1, fixed(30), fixed(30)})
	s.touchEvent(3, nil)
	if len(h1.pointers) != 1 || h1.pointers[0].Phase != platform.PointerDown {
		t.Fatalf("initial touch down failed: %+v", h1.pointers)
	}
	h1.pointers = nil
	regionCalled := false
	h1.onRegionAt = func(float32, float32) platform.WindowRegion {
		regionCalled = true
		return platform.WindowRegionClient
	}
	dupOverflowed := false
	h1.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel && !dupOverflowed {
			dupOverflowed = true
			for i := range maxQueuedTouchFrames + 1 {
				s.touchEvent(0, []uintptr{uintptr(200 + i), uintptr(200 + i), 6, uintptr(80 + i), fixed(2), fixed(2)})
				s.touchEvent(3, nil)
			}
		}
	}
	s.touchEvent(0, []uintptr{3, 21, 5, 1, fixed(198), fixed(50)})
	s.touchEvent(3, nil)
	if !dupOverflowed || regionCalled || resizeCalls != 0 ||
		len(h1.pointers) != 2 || h1.pointers[0].Phase != platform.PointerCancel || h1.pointers[1].Phase != platform.PointerLeave ||
		len(h2.pointers) != 0 || len(s.touch.contacts) != 0 || s.touch.flushing || s.touch.readyOverflowed || len(s.touch.readyFrames) != 0 {
		t.Fatalf("duplicate-contact cancel overflow leaked: dupOv=%v region=%v resize=%d h1=%+v h2=%+v contacts=%d flushing=%v ov=%v ready=%d",
			dupOverflowed, regionCalled, resizeCalls, h1.pointers, h2.pointers, len(s.touch.contacts), s.touch.flushing, s.touch.readyOverflowed, len(s.touch.readyFrames))
	}
}
