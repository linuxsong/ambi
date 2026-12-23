//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestTabletSegmentedFrameAndOverflow(t *testing.T) {
	t.Run("cross_window_segments_and_unexposed_and_hidden", func(t *testing.T) {
		hA, hB := &directTestHandler{}, &directTestHandler{}
		wA := &window{handler: hA, width: 200, height: 150}
		wB := &window{handler: hB, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: wA, 6: wB})
		tool := new(tabletTool)

		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(10), fixed(10)})
		s.tabletToolEvent(tool, 8, []uintptr{2})
		s.tabletToolEvent(tool, 18, []uintptr{100})
		hA.pointers = nil

		// Same frame: motion(wA) + up(wA) + proxOut + proxIn(wB) + motion(wB) + down(wB) + frame.
		s.tabletToolEvent(tool, 10, []uintptr{fixed(12), fixed(14)})
		s.tabletToolEvent(tool, 9, nil)
		s.tabletToolEvent(tool, 7, nil)
		s.tabletToolEvent(tool, 6, []uintptr{3, 10, 6})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(30), fixed(40)})
		s.tabletToolEvent(tool, 8, []uintptr{4})
		s.tabletToolEvent(tool, 18, []uintptr{110})

		if len(hA.pointers) != 3 || hA.pointers[0].Phase != platform.PointerMove ||
			hA.pointers[1].Phase != platform.PointerUp || hA.pointers[2].Phase != platform.PointerLeave {
			t.Fatalf("wA sequence = %+v", hA.pointers)
		}
		if len(hB.pointers) != 2 || hB.pointers[0].Phase != platform.PointerMove || hB.pointers[1].Phase != platform.PointerDown {
			t.Fatalf("wB sequence = %+v", hB.pointers)
		}

		// proxIn(wA) + proxOut + proxIn(wB) emits no Leave on unexposed wA.
		hA.pointers, hB.pointers = nil, nil
		s.tabletToolEvent(tool, 6, []uintptr{5, 10, 5})
		s.tabletToolEvent(tool, 7, nil)
		s.tabletToolEvent(tool, 6, []uintptr{6, 10, 6})
		s.tabletToolEvent(tool, 18, []uintptr{120})
		if len(hA.pointers) != 0 {
			t.Fatalf("unexposed wA emitted events: %+v", hA.pointers)
		}

		// proxIn on hidden/unknown surface retires old window without leaking motion to it.
		wA.hidden = true
		s.tabletToolEvent(tool, 6, []uintptr{7, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(5), fixed(5)})
		s.tabletToolEvent(tool, 18, []uintptr{130})
		if tool.window != nil || len(hA.pointers) != 0 {
			t.Fatalf("hidden proxIn leaked state: win=%v hA=%+v", tool.window, hA.pointers)
		}
	})

	t.Run("inline_and_overflow_caps", func(t *testing.T) {
		hA, hB := &directTestHandler{}, &directTestHandler{}
		wA := &window{handler: hA, width: 200, height: 150}
		wB := &window{handler: hB, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: wA, 6: wB})
		tool := new(tabletTool)

		// Exceed tabletSegmentsInlineCap (2) with 3 segments.
		for i := range tabletSegmentsInlineCap + 1 {
			surf := uintptr(5)
			if i%2 == 1 {
				surf = 6
			}
			s.tabletToolEvent(tool, 6, []uintptr{uintptr(10 + i), 10, surf})
			s.tabletToolEvent(tool, 10, []uintptr{fixed(float32(i)), fixed(2)})
			s.tabletToolEvent(tool, 7, nil)
		}
		if len(tool.pending.extra) != 1 {
			t.Fatalf("expected 1 extra segment, got %d", len(tool.pending.extra))
		}
		s.tabletToolEvent(tool, 18, []uintptr{200})
		if tool.window != nil || len(hA.pointers) != 4 || len(hB.pointers) != 2 {
			t.Fatalf("3-segment frame wrong: win=%v hA=%d hB=%d", tool.window, len(hA.pointers), len(hB.pointers))
		}

		// Exact maxPendingTabletSteps (64) dispatches cleanly via inline + extraSteps.
		hA.pointers = nil
		s.tabletToolEvent(tool, 6, []uintptr{20, 10, 5})
		for i := range maxPendingTabletSteps {
			if i%2 == 0 {
				s.tabletToolEvent(tool, 8, []uintptr{uintptr(30 + i)})
			} else {
				s.tabletToolEvent(tool, 9, nil)
			}
		}
		seg := tool.pending.tail()
		if seg.totalSteps() != maxPendingTabletSteps || len(seg.extraSteps) != maxPendingTabletSteps-tabletStepsInlineCap || seg.overflowed {
			t.Fatalf("steps=%d extra=%d overflowed=%v", seg.totalSteps(), len(seg.extraSteps), seg.overflowed)
		}
		s.tabletToolEvent(tool, 18, []uintptr{210})
		if len(hA.pointers) != maxPendingTabletSteps {
			t.Fatalf("dispatched steps=%d, want %d", len(hA.pointers), maxPendingTabletSteps)
		}

		// Exceed maxPendingTabletSteps (65): marks segment overflowed and retires active session cleanly.
		s.tabletToolEvent(tool, 6, []uintptr{25, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(10), fixed(10)})
		s.tabletToolEvent(tool, 8, []uintptr{26})
		s.tabletToolEvent(tool, 18, []uintptr{211})
		hA.pointers = nil
		for i := range maxPendingTabletSteps + 1 {
			if i%2 == 0 {
				s.tabletToolEvent(tool, 8, []uintptr{uintptr(40 + i)})
			} else {
				s.tabletToolEvent(tool, 9, nil)
			}
		}
		if !tool.pending.overflowed || !tool.pending.tail().overflowed {
			t.Fatalf("65th step did not mark segment and queue overflowed: q=%v seg=%v",
				tool.pending.overflowed, tool.pending.tail().overflowed)
		}
		s.tabletToolEvent(tool, 18, []uintptr{212})
		if tool.window != nil || len(hA.pointers) != 2 || hA.pointers[0].Phase != platform.PointerCancel || hA.pointers[1].Phase != platform.PointerLeave {
			t.Fatalf("65th step overflow did not retire active session: win=%v ptrs=%+v", tool.window, hA.pointers)
		}

		// Exceed maxPendingTabletSegments (8): tail gets leaveAfter=true and overflowed=true blocks 9th segment.
		hA.pointers, hB.pointers = nil, nil
		for i := range maxPendingTabletSegments {
			s.tabletToolEvent(tool, 6, []uintptr{uintptr(100 + i), 10, 5})
			s.tabletToolEvent(tool, 10, []uintptr{fixed(float32(i)), fixed(1)})
			s.tabletToolEvent(tool, 8, []uintptr{uintptr(200 + i)})
		}
		s.tabletToolEvent(tool, 6, []uintptr{999, 10, 6})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(99), fixed(99)})
		s.tabletToolEvent(tool, 7, nil)
		if !tool.pending.overflowed || !tool.pending.tail().leaveAfter || tool.pending.total() != maxPendingTabletSegments {
			t.Fatalf("overflow state wrong: overflowed=%v total=%d leaveAfter=%v",
				tool.pending.overflowed, tool.pending.total(), tool.pending.tail().leaveAfter)
		}
		s.tabletToolEvent(tool, 18, []uintptr{220})
		if tool.window != nil || len(hB.pointers) != 0 {
			t.Fatalf("overflow leaked into wB: win=%v hB=%+v", tool.window, hB.pointers)
		}

		// Duplicate proxOut when 8 segments already ended sets overflowed instead of adding a 9th.
		for i := range maxPendingTabletSegments {
			s.tabletToolEvent(tool, 6, []uintptr{uintptr(300 + i), 10, 5})
			s.tabletToolEvent(tool, 7, nil)
		}
		s.tabletToolEvent(tool, 7, nil)
		if !tool.pending.overflowed || tool.pending.total() != maxPendingTabletSegments {
			t.Fatalf("full proxOut overflow wrong: overflowed=%v total=%d", tool.pending.overflowed, tool.pending.total())
		}
		s.tabletToolEvent(tool, 18, []uintptr{230})
	})
}

func TestTabletFullProtocolAxesButtonsAndClicks(t *testing.T) {
	h := &directTestHandler{region: platform.WindowRegionClient}
	w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
	p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w})
	s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
	p.input.seats[2] = s2
	tool := new(tabletTool)

	// Configure eraser without pressure capability; after done, spurious pressure is ignored.
	s1.tabletToolEvent(tool, 0, []uintptr{uintptr(tabletToolTypeEraser)})
	s1.tabletToolEvent(tool, 3, []uintptr{1}) // tilt
	s1.tabletToolEvent(tool, 3, []uintptr{4}) // rotation
	s1.tabletToolEvent(tool, 3, []uintptr{3}) // ignored distance
	s1.tabletToolEvent(tool, 4, nil)          // done
	s1.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
	s1.tabletToolEvent(tool, 11, []uintptr{60000}) // ignored after done without cap
	s1.tabletToolEvent(tool, 13, []uintptr{fixed(120), fixed(-120)})
	s1.tabletToolEvent(tool, 14, []uintptr{fixed(-30)})
	s1.tabletToolEvent(tool, 10, []uintptr{fixed(50), fixed(50)})
	s1.tabletToolEvent(tool, 8, []uintptr{2})
	s1.tabletToolEvent(tool, 18, []uintptr{10})

	if len(h.pointers) != 2 || !h.pointers[1].Eraser || h.pointers[1].Pressure != defaultContactPressure ||
		h.pointers[1].TiltX != 90 || h.pointers[1].TiltY != -90 || h.pointers[1].Twist != 330 {
		t.Fatalf("eraser/axes without pressure cap = %+v", h.pointers)
	}

	// Hover pre-pressure on a capable tool emits no redundant Move; down+pressure+up resets pressure.
	pen := new(tabletTool)
	s1.tabletTools = map[uintptr]*tabletTool{1: tool}
	s2.tabletTools = map[uintptr]*tabletTool{2: pen}
	s2.tabletToolEvent(pen, 3, []uintptr{2}) // pressure
	s2.tabletToolEvent(pen, 4, nil)
	s2.tabletToolEvent(pen, 6, []uintptr{3, 10, 5})
	s2.tabletToolEvent(pen, 11, []uintptr{32768})
	h.pointers = nil
	s2.tabletToolEvent(pen, 18, []uintptr{20})
	if len(h.pointers) != 0 || pen.primary {
		t.Fatalf("hover pre-pressure emitted Move or wrong primary: ptrs=%+v primary=%v", h.pointers, pen.primary)
	}
	s2.tabletToolEvent(pen, 8, []uintptr{4})
	s2.tabletToolEvent(pen, 11, []uintptr{65535})
	s2.tabletToolEvent(pen, 9, nil)
	s2.tabletToolEvent(pen, 18, []uintptr{21})
	if len(h.pointers) != 2 || h.pointers[0].Pressure != 1 || h.pointers[1].Pressure != 0 || pen.pressure != 0 {
		t.Fatalf("down+pressure+up = %+v, pen.pressure=%v", h.pointers, pen.pressure)
	}

	// Chord: tip + barrel Secondary; releasing tip drops pressure to 0 and clears captionGrab immediately.
	// Move pen out of proximity first so tool becomes primary again on w.
	s2.tabletToolEvent(pen, 7, nil)
	s2.tabletToolEvent(pen, 18, []uintptr{22})
	s1.tabletToolEvent(tool, 7, nil)
	s1.tabletToolEvent(tool, 18, []uintptr{22})
	h.pointers = nil
	h.region = platform.WindowRegionMove
	s1.tabletToolEvent(tool, 3, []uintptr{2}) // enable pressure cap
	s1.tabletToolEvent(tool, 6, []uintptr{5, 10, 5})
	s1.tabletToolEvent(tool, 10, []uintptr{fixed(50), fixed(12)})
	s1.tabletToolEvent(tool, 11, []uintptr{32768})
	s1.tabletToolEvent(tool, 8, []uintptr{6})
	s1.tabletToolEvent(tool, 17, []uintptr{0, 0x14b, 1}) // serial 0 with hasSerial=true
	s1.tabletToolEvent(tool, 9, nil)
	s1.tabletToolEvent(tool, 18, []uintptr{30})
	if s1.captionGrabs[w].seat != nil || w.pressSeat != s1.proxy || s1.serial.value != 0 ||
		len(h.pointers) != 4 || h.pointers[3].Pressure != 0 || h.pointers[3].Buttons != platform.PointerButtonsSecondary {
		t.Fatalf("chord tip release wrong: grab=%+v pressSeat=%d serial=%v ptrs=%+v",
			s1.captionGrabs[w], w.pressSeat, s1.serial, h.pointers)
	}
	// Releasing barrel button clears pressSeat; unknown/state>1 buttons are ignored.
	s1.tabletToolEvent(tool, 17, []uintptr{8, 0x14b, 2})
	s1.tabletToolEvent(tool, 17, []uintptr{9, 0x999, 1})
	s1.tabletToolEvent(tool, 17, []uintptr{7, 0x14b, 0})
	s1.tabletToolEvent(tool, 18, []uintptr{31})
	if w.pressSeat != 0 || tool.buttons != 0 {
		t.Fatalf("barrel release left state: pressSeat=%d buttons=%#x", w.pressSeat, tool.buttons)
	}

	// Barrel button mapping & unsigned 32-bit double-click wrap & CSD secondary pressSeat.
	for _, tc := range []struct {
		code uint32
		want platform.PointerButton
	}{
		{0x14b, platform.PointerButtonSecondary},
		{0x14c, platform.PointerButtonBack},
		{0x149, platform.PointerButtonForward},
		{0x110, platform.PointerButtonPrimary},
	} {
		got, ok := waylandTabletButton(tc.code)
		if !ok || got != tc.want {
			t.Fatalf("waylandTabletButton(%#x) = (%v, %v), want %v", tc.code, got, ok, tc.want)
		}
	}
	h.pointers = nil
	s1.tabletToolEvent(tool, 17, []uintptr{10, 0x14b, 1})
	s1.tabletToolEvent(tool, 17, []uintptr{11, 0x14b, 0})
	s1.tabletToolEvent(tool, 18, []uintptr{0xfffffff0})
	if w.pressSeat != 0 || h.pointers[0].Clicks != 1 {
		t.Fatalf("first barrel tap wrong: %+v", h.pointers)
	}
	s1.tabletToolEvent(tool, 17, []uintptr{12, 0x14b, 1})
	s1.tabletToolEvent(tool, 18, []uintptr{20}) // unsigned wrap delta = 46ms
	if w.pressSeat != s1.proxy || h.pointers[2].Clicks != 2 {
		t.Fatalf("wrapped barrel double-click wrong: pressSeat=%d ptrs=%+v", w.pressSeat, h.pointers)
	}

	// Reject press while mouse held -> subsequent release emits no orphan PointerUp.
	s1.tabletToolEvent(tool, 17, []uintptr{13, 0x14b, 0})
	s1.tabletToolEvent(tool, 18, []uintptr{25})
	s1.pressedButtons = platform.PointerButtonsPrimary
	h.pointers = nil
	s1.tabletToolEvent(tool, 8, []uintptr{14})
	s1.tabletToolEvent(tool, 9, nil)
	s1.tabletToolEvent(tool, 18, []uintptr{30})
	s1.pressedButtons = 0
	if len(h.pointers) != 0 {
		t.Fatalf("rejected tablet press emitted orphan events: %+v", h.pointers)
	}

	// chromeOnly resize session absorbs barrel presses cleanly and emits no Down/Up/Cancel on proximity_out.
	// Reset proximity first so no prior hover entered the client area.
	s1.tabletToolEvent(tool, 7, nil)
	s1.tabletToolEvent(tool, 18, []uintptr{35})
	h.pointers = nil
	s1.tabletToolEvent(tool, 6, []uintptr{15, 10, 5})
	s1.tabletToolEvent(tool, 10, []uintptr{fixed(1), fixed(1)})
	s1.tabletToolEvent(tool, 8, []uintptr{16})
	s1.tabletToolEvent(tool, 18, []uintptr{36})
	if !tool.chromeOnly || len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerMove {
		t.Fatalf("chromeOnly down leaked client press: chrome=%v ptrs=%+v", tool.chromeOnly, h.pointers)
	}
	h.pointers = nil
	s1.tabletToolEvent(tool, 10, []uintptr{fixed(2), fixed(2)})
	s1.tabletToolEvent(tool, 17, []uintptr{17, 0x14b, 1})
	s1.tabletToolEvent(tool, 17, []uintptr{18, 0x14b, 0})
	s1.tabletToolEvent(tool, 7, nil)
	s1.tabletToolEvent(tool, 18, []uintptr{40})
	if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerLeave || tool.chromeOnly || tool.window != nil {
		t.Fatalf("chromeOnly tablet session leaked: ptrs=%+v chrome=%v win=%v", h.pointers, tool.chromeOnly, tool.window)
	}

	// Short args are ignored without panic.
	for _, tc := range []struct {
		op   uint32
		args []uintptr
	}{
		{0, nil}, {3, nil}, {6, []uintptr{1, 2}}, {8, nil}, {10, []uintptr{1}},
		{11, nil}, {13, []uintptr{1}}, {14, nil}, {17, []uintptr{1, 2}}, {18, nil},
	} {
		s1.tabletToolEvent(tool, tc.op, tc.args)
	}
}

func TestTabletReentrancyLifecycleAndPadObjects(t *testing.T) {
	t.Run("retire_callback_removes_tool_and_stage3_hide_aborts_steps", func(t *testing.T) {
		mc, released, destroyed := newMockTabletClient()
		hA, hB := &directTestHandler{}, &directTestHandler{}
		wA := &window{handler: hA, width: 200, height: 150}
		wB := &window{handler: hB, width: 200, height: 150}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: wA, 6: wB})
		p.client = mc
		p.proxies = make(map[uintptr]struct{})
		p.tokens = make(map[uintptr]uintptr)
		p.tabletManager = 10
		s.bindTablet()
		s.tabletSeatEvent(0, []uintptr{200}) // tablet
		s.tabletSeatEvent(1, []uintptr{201}) // tool
		s.tabletSeatEvent(2, []uintptr{202}) // pad
		tool := s.tabletTools[201]

		// Start active press on wA.
		s.tabletToolEvent(tool, 6, []uintptr{1, 200, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(10), fixed(10)})
		s.tabletToolEvent(tool, 8, []uintptr{2})
		s.tabletToolEvent(tool, 18, []uintptr{100})

		// When retiring wA during proxIn(wB), remove the tool; it must not resurrect on wB.
		hA.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				s.removeTabletTool(201, tool)
			}
		}
		s.tabletToolEvent(tool, 6, []uintptr{3, 200, 6})
		s.tabletToolEvent(tool, 8, []uintptr{4})
		s.tabletToolEvent(tool, 18, []uintptr{110})
		if !tool.removed || tool.window != nil || len(hB.pointers) != 0 {
			t.Fatalf("removed tool resurrected: removed=%v win=%v hB=%+v", tool.removed, tool.window, hB.pointers)
		}

		// Stage 3 Hide during first down aborts subsequent stepButtonDown (including extraSteps) and still retires in stage 4.
		s.tabletSeatEvent(1, []uintptr{203})
		tool2 := s.tabletTools[203]
		hB.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown {
				wB.Hide()
			}
		}
		s.tabletToolEvent(tool2, 6, []uintptr{5, 200, 6})
		s.tabletToolEvent(tool2, 10, []uintptr{fixed(20), fixed(20)})
		s.tabletToolEvent(tool2, 8, []uintptr{6})
		for i := range tabletStepsInlineCap {
			s.tabletToolEvent(tool2, 17, []uintptr{uintptr(7 + i), 0x14b, 1})
		}
		s.tabletToolEvent(tool2, 18, []uintptr{120})
		if tool2.buttons != 0 || tool2.window != nil {
			t.Fatalf("stage 3 hide did not abort/retire: buttons=%#x win=%v", tool2.buttons, tool2.window)
		}

		// directWindowClosed clears lastWindow, sessionGen, and pending proxInWindow placeholders across inline and extra segments.
		wB.Activate()
		hB.onPointer = nil
		s.tabletToolEvent(tool2, 6, []uintptr{8, 200, 6})
		s.tabletToolEvent(tool2, 10, []uintptr{fixed(15), fixed(15)})
		s.tabletToolEvent(tool2, 8, []uintptr{9})
		s.tabletToolEvent(tool2, 18, []uintptr{130})
		if !s.hasDirectContactOn(wB) || !s.hasActiveDirectContact() {
			t.Fatal("pressed tablet tool did not report active direct contact")
		}
		prevGen := tool2.sessionGen
		for i := range tabletSegmentsInlineCap + 1 {
			s.tabletToolEvent(tool2, 6, []uintptr{uintptr(10 + i), 200, 6})
			s.tabletToolEvent(tool2, 7, nil)
		}
		s.directWindowClosed(wB)
		if tool2.window != nil || tool2.lastWindow != nil || tool2.sessionGen <= prevGen ||
			tool2.pending.inline[0].proxInWindow != nil || !tool2.pending.inline[0].hasProxIn ||
			tool2.pending.extra[0].proxInWindow != nil {
			t.Fatalf("directWindowClosed tablet state wrong: win=%v last=%v gen=%d/%d pending=%+v extra=%+v",
				tool2.window, tool2.lastWindow, tool2.sessionGen, prevGen, tool2.pending.inline[0], tool2.pending.extra[0])
		}

		// closeTablet sorts retire plans by pointerID and releases tablet objects + seat.
		wB.closed = false
		s.tabletSeatEvent(1, []uintptr{204})
		tool3 := s.tabletTools[204]
		s.tabletToolEvent(tool2, 6, []uintptr{11, 200, 5})
		s.tabletToolEvent(tool2, 10, []uintptr{fixed(5), fixed(5)})
		s.tabletToolEvent(tool2, 8, []uintptr{12})
		s.tabletToolEvent(tool2, 18, []uintptr{140})
		s.tabletToolEvent(tool3, 6, []uintptr{13, 200, 5})
		s.tabletToolEvent(tool3, 10, []uintptr{fixed(6), fixed(6)})
		s.tabletToolEvent(tool3, 8, []uintptr{14})
		s.tabletToolEvent(tool3, 18, []uintptr{141})
		hA.pointers, hA.onPointer = nil, nil
		s.closeTablet()
		if s.tabletSeat != 0 || len(s.tabletTools) != 0 || len(s.tabletObjects) != 0 || len(*released) == 0 {
			t.Fatalf("closeTablet left state: seat=%d tools=%d objs=%d released=%v",
				s.tabletSeat, len(s.tabletTools), len(s.tabletObjects), *released)
		}
		if len(hA.pointers) != 4 || hA.pointers[0].PointerID >= hA.pointers[2].PointerID {
			t.Fatalf("closeTablet did not sort retire plans by pointerID: %+v", hA.pointers)
		}
		if len(*destroyed) != 0 {
			t.Fatalf("unexpected proxy destroys during normal closeTablet: %v", *destroyed)
		}
	})

	t.Run("pad_group_ring_strip_and_skip_native_cleanup", func(t *testing.T) {
		mc, released, _ := newMockTabletClient()
		h := &directTestHandler{}
		w := &window{handler: h, width: 200, height: 150}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		p.client = mc
		p.proxies = make(map[uintptr]struct{})
		p.tokens = make(map[uintptr]uintptr)
		p.tabletManager = 10
		s.bindTablet()
		s.tabletSeatEvent(2, []uintptr{300}) // pad
		padRaw, _ := listeners.Load(p.tokens[300])
		padFn := padRaw.(listener)
		padFn(0, []uintptr{301}) // group
		grpRaw, _ := listeners.Load(p.tokens[301])
		grpFn := grpRaw.(listener)
		grpFn(1, []uintptr{302}) // ring
		p.renderAbandoned.Store(true)
		grpFn(2, []uintptr{303}) // strip under skipNativeCleanup
		padFn(7, nil)            // pad removed
		if len(*released) != 1 || (*released)[0] != 302 {
			t.Fatalf("pad ring/strip release = %v, want [302]", *released)
		}
		s.closeTablet()
		if s.tabletSeat != 0 {
			t.Fatalf("closeTablet under skipNativeCleanup left seat=%d", s.tabletSeat)
		}
	})
}

func TestTabletReentrantFramesAndCapabilityGuards(t *testing.T) {
	t.Run("fifo_reentrant_frames_drain_in_order_and_ignore_empty_frame", func(t *testing.T) {
		hA, hB, hC := &directTestHandler{}, &directTestHandler{}, &directTestHandler{}
		wA := &window{handler: hA, width: 200, height: 150}
		wB := &window{handler: hB, width: 200, height: 150}
		wC := &window{handler: hC, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: wA, 6: wB, 7: wC})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}

		// Empty frame (only ignored axis after done) leaves tool idle and allocates nothing.
		s.tabletToolEvent(tool, 4, nil) // done with no caps
		s.tabletToolEvent(tool, 13, []uintptr{fixed(10), fixed(20)})
		s.tabletToolEvent(tool, 18, []uintptr{50})
		if tool.window != nil || len(tool.readyFrames) != 0 {
			t.Fatalf("empty frame mutated state: win=%v queued=%d", tool.window, len(tool.readyFrames))
		}

		// Outer down+up: down callback queues up+down via FIFO; outer up completes, then queued frame re-presses.
		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(10), fixed(10)})
		s.tabletToolEvent(tool, 18, []uintptr{100})
		hA.pointers = nil
		reentered := false
		hA.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown && !reentered {
				reentered = true
				s.tabletToolEvent(tool, 9, nil)
				s.tabletToolEvent(tool, 8, []uintptr{3})
				s.tabletToolEvent(tool, 18, []uintptr{102})
			}
		}
		s.tabletToolEvent(tool, 8, []uintptr{2})
		s.tabletToolEvent(tool, 9, nil)
		s.tabletToolEvent(tool, 18, []uintptr{101})
		if !tool.buttons.Has(platform.PointerButtonPrimary) || len(hA.pointers) != 3 ||
			hA.pointers[0].Phase != platform.PointerDown || hA.pointers[1].Phase != platform.PointerUp || hA.pointers[2].Phase != platform.PointerDown {
			t.Fatalf("FIFO down+up reentrancy wrong: buttons=%#x ptrs=%+v", tool.buttons, hA.pointers)
		}

		// Outer proxIn(wB) retires wA; cancel callback queues proxIn(wC)+down; outer runs wB, then FIFO switches to wC.
		hA.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				s.tabletToolEvent(tool, 6, []uintptr{5, 10, 7})
				s.tabletToolEvent(tool, 10, []uintptr{fixed(30), fixed(30)})
				s.tabletToolEvent(tool, 8, []uintptr{6})
				s.tabletToolEvent(tool, 18, []uintptr{106})
			}
		}
		s.tabletToolEvent(tool, 6, []uintptr{4, 10, 6})
		s.tabletToolEvent(tool, 8, []uintptr{7})
		s.tabletToolEvent(tool, 18, []uintptr{105})
		if tool.window != wC || len(hB.pointers) != 3 || hB.pointers[0].Phase != platform.PointerDown ||
			hB.pointers[1].Phase != platform.PointerCancel || hB.pointers[2].Phase != platform.PointerLeave ||
			len(hC.pointers) != 2 || hC.pointers[1].Phase != platform.PointerDown {
			t.Fatalf("FIFO proxIn reentrancy wrong: win=%v hB=%+v hC=%+v", tool.window, hB.pointers, hC.pointers)
		}

		// proxIn retiring wC triggers wB.Hide()+wB.Activate(); ABA check must drop stale proxIn(wB).
		hB.pointers = nil
		hC.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				wB.Hide()
				wB.Activate()
			}
		}
		s.tabletToolEvent(tool, 6, []uintptr{8, 10, 6})
		s.tabletToolEvent(tool, 8, []uintptr{9})
		s.tabletToolEvent(tool, 18, []uintptr{110})
		if tool.window != nil || len(hB.pointers) != 0 {
			t.Fatalf("Hide+Activate ABA allowed stale proxIn(wB): win=%v hB=%+v", tool.window, hB.pointers)
		}
	})

	t.Run("no_pressure_cap_barrel_and_tilt_rotation_caps_and_cross_seat_hover", func(t *testing.T) {
		h := &directTestHandler{}
		w := &window{handler: h, width: 200, height: 150}
		p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w})
		s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
		p.input.seats[2] = s2
		tool := new(tabletTool)
		s1.tabletTools = map[uintptr]*tabletTool{1: tool}

		// Done without tilt/rotation/pressure caps: tilt and rotation are ignored and emit no hover Move.
		s1.tabletToolEvent(tool, 4, nil)
		s1.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s1.tabletToolEvent(tool, 13, []uintptr{fixed(15), fixed(-15)})
		s1.tabletToolEvent(tool, 14, []uintptr{fixed(45)})
		s1.tabletToolEvent(tool, 18, []uintptr{10})
		if len(h.pointers) != 0 {
			t.Fatalf("uncapped tilt/rotation emitted move: %+v", h.pointers)
		}

		// Declaring tilt/rotation caps enables them.
		s1.tabletToolEvent(tool, 3, []uintptr{1})
		s1.tabletToolEvent(tool, 3, []uintptr{4})
		s1.tabletToolEvent(tool, 13, []uintptr{fixed(15), fixed(-15)})
		s1.tabletToolEvent(tool, 14, []uintptr{fixed(45)})
		s1.tabletToolEvent(tool, 18, []uintptr{11})
		if len(h.pointers) != 1 || h.pointers[0].TiltX != 15 || h.pointers[0].Twist != 45 {
			t.Fatalf("capped tilt/rotation failed: %+v", h.pointers)
		}

		// Without pressure cap, barrel-only press and tip release while barrel held report Pressure == 0.
		h.pointers = nil
		s1.tabletToolEvent(tool, 17, []uintptr{2, 0x14b, 1})
		s1.tabletToolEvent(tool, 18, []uintptr{12})
		s1.tabletToolEvent(tool, 8, []uintptr{3})
		s1.tabletToolEvent(tool, 9, nil)
		s1.tabletToolEvent(tool, 18, []uintptr{13})
		if len(h.pointers) != 3 || h.pointers[0].Pressure != 0 || h.pointers[1].Pressure != defaultContactPressure || h.pointers[2].Pressure != 0 {
			t.Fatalf("no-pressure-cap pressures wrong: %+v", h.pointers)
		}

		// Cross-seat captionGrab suppresses hover Move on the other seat.
		s1.tabletToolEvent(tool, 7, nil)
		s1.tabletToolEvent(tool, 18, []uintptr{14})
		s2.setCaptionGrab(w, 0)
		h.pointers = nil
		s1.tabletToolEvent(tool, 6, []uintptr{4, 10, 5})
		s1.tabletToolEvent(tool, 10, []uintptr{fixed(20), fixed(20)})
		s1.tabletToolEvent(tool, 18, []uintptr{15})
		if len(h.pointers) != 0 {
			t.Fatalf("cross-seat captionGrab did not suppress hover Move: %+v", h.pointers)
		}

		// Unknown tabletSeatEvent op does not pollute p.proxies, and closeTablet tolerates nil tool entry.
		s1.tabletSeatEvent(99, []uintptr{777})
		if _, ok := p.proxies[777]; ok {
			t.Fatal("unknown tabletSeatEvent op polluted p.proxies")
		}
		s1.tabletTools[999] = nil
		s1.closeTablet()
		if len(s1.tabletTools) != 0 {
			t.Fatalf("closeTablet left tools: %+v", s1.tabletTools)
		}
	})
}

func TestTabletFIFOOverflowAndSegOverflow(t *testing.T) {
	t.Run("ready_queue_overflow_aborts_segment_and_drops_cancel_reentry", func(t *testing.T) {
		hA, hB := &directTestHandler{}, &directTestHandler{}
		wA := &window{handler: hA, width: 200, height: 150}
		wB := &window{handler: hB, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: wA, 6: wB})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}

		overflowed := false
		cancelReentered := false
		hA.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerDown && !overflowed {
				overflowed = true
				for i := range maxQueuedTabletFrames + 1 {
					s.tabletToolEvent(tool, 6, []uintptr{uintptr(100 + i), 10, 6})
					s.tabletToolEvent(tool, 10, []uintptr{fixed(1), fixed(1)})
					s.tabletToolEvent(tool, 8, []uintptr{uintptr(200 + i)})
					s.tabletToolEvent(tool, 18, []uintptr{uintptr(50 + i)})
				}
			}
			if e.Phase == platform.PointerCancel && !cancelReentered {
				cancelReentered = true
				s.tabletToolEvent(tool, 6, []uintptr{999, 10, 6})
				s.tabletToolEvent(tool, 10, []uintptr{fixed(9), fixed(9)})
				s.tabletToolEvent(tool, 8, []uintptr{998})
				s.tabletToolEvent(tool, 18, []uintptr{900})
			}
		}
		// Segment 0: proxIn wA + down + up; Segment 1: proxIn wB + down.
		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(10), fixed(10)})
		s.tabletToolEvent(tool, 8, []uintptr{2})
		s.tabletToolEvent(tool, 9, nil)
		s.tabletToolEvent(tool, 6, []uintptr{3, 10, 6})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(20), fixed(20)})
		s.tabletToolEvent(tool, 8, []uintptr{4})
		s.tabletToolEvent(tool, 18, []uintptr{10})

		if !cancelReentered || tool.window != nil || tool.flushing || tool.readyOverflowed ||
			len(tool.readyFrames) != 0 || len(hB.pointers) != 0 {
			t.Fatalf("tablet overflow failed: cancelReentered=%v win=%v flushing=%v ov=%v ready=%d hB=%+v",
				cancelReentered, tool.window, tool.flushing, tool.readyOverflowed, len(tool.readyFrames), hB.pointers)
		}
		if len(hA.pointers) != 4 || hA.pointers[1].Phase != platform.PointerDown ||
			hA.pointers[2].Phase != platform.PointerCancel || hA.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("tablet overflow did not abort remaining step cleanly: hA=%+v", hA.pointers)
		}
	})

	t.Run("prox_in_retire_callback_overflow_blocks_new_prox_in", func(t *testing.T) {
		hA, hB := &directTestHandler{}, &directTestHandler{}
		wA := &window{handler: hA, width: 200, height: 150}
		wB := &window{handler: hB, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: wA, 6: wB})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}

		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(5), fixed(5)})
		s.tabletToolEvent(tool, 8, []uintptr{2})
		s.tabletToolEvent(tool, 18, []uintptr{10})

		hA.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				for i := range maxQueuedTabletFrames + 1 {
					s.tabletToolEvent(tool, 6, []uintptr{uintptr(100 + i), 10, 6})
					s.tabletToolEvent(tool, 18, []uintptr{uintptr(50 + i)})
				}
			}
		}
		s.tabletToolEvent(tool, 6, []uintptr{3, 10, 6})
		s.tabletToolEvent(tool, 8, []uintptr{4})
		s.tabletToolEvent(tool, 18, []uintptr{20})
		if tool.window != nil || len(hB.pointers) != 0 {
			t.Fatalf("proxIn retire overflow leaked into wB: win=%v hB=%+v", tool.window, hB.pointers)
		}
	})

	t.Run("overflowed_segment_without_active_window_is_noop", func(t *testing.T) {
		h := &directTestHandler{}
		w := &window{handler: h, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}
		for i := range maxPendingTabletSteps + 1 {
			s.tabletToolEvent(tool, 8, []uintptr{uintptr(1 + i)})
		}
		s.tabletToolEvent(tool, 18, []uintptr{30})
		if tool.window != nil || len(h.pointers) != 0 {
			t.Fatalf("idle overflowed segment mutated state: win=%v ptrs=%+v", tool.window, h.pointers)
		}
	})

	t.Run("clear_window_refs_clears_ready_frames", func(t *testing.T) {
		w := &window{handler: &directTestHandler{}, width: 200, height: 150}
		var q tabletFrameQueue
		q.pushSegment().hasProxIn = true
		q.inline[0].proxInWindow = w
		tool := &tabletTool{readyFrames: []queuedTabletFrame{{q: q}}}
		tool.clearWindowRefs(w)
		if tool.readyFrames[0].q.inline[0].proxInWindow != nil {
			t.Fatal("clearWindowRefs left proxInWindow in readyFrames")
		}
	})

	t.Run("step_after_prox_out_is_dropped_by_active_segment", func(t *testing.T) {
		w := &window{handler: &directTestHandler{}, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}
		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 7, nil)
		s.tabletToolEvent(tool, 8, []uintptr{2})
		if tool.pending.inline[0].stepCount != 0 {
			t.Fatalf("step after proxOut was appended: %+v", tool.pending.inline[0])
		}
	})
}

func TestTabletBarrelFirstWithTipOnResizeEdge(t *testing.T) {
	t.Run("barrel_first_then_tip_on_resize_edge_preserves_secondary", func(t *testing.T) {
		h := &directTestHandler{region: platform.WindowRegionClient}
		w := &window{
			handler: h,
			options: platform.WindowOptions{Resizable: true},
			width:   200,
			height:  150,
			current: wlConfigureState{csd: true},
		}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}

		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(198), fixed(50)})
		s.tabletToolEvent(tool, 17, []uintptr{2, 0x14b, 1}) // barrel Secondary down
		s.tabletToolEvent(tool, 18, []uintptr{10})
		if tool.buttons != platform.PointerButtonsSecondary || tool.chromeOnly {
			t.Fatalf("barrel down state wrong: buttons=%#x chromeOnly=%v", tool.buttons, tool.chromeOnly)
		}

		// Tip lands on resize edge while barrel Secondary is held: chrome claims tip only.
		h.pointers = nil
		s.tabletToolEvent(tool, 8, []uintptr{77})
		s.tabletToolEvent(tool, 18, []uintptr{11})
		if tool.chromeOnly || tool.buttons != platform.PointerButtonsSecondary || s.serial.value != 77 || len(h.pointers) != 0 {
			t.Fatalf("tip on resize edge corrupted barrel hold: chromeOnly=%v buttons=%#x serial=%d ptrs=%+v",
				tool.chromeOnly, tool.buttons, s.serial.value, h.pointers)
		}

		// Releasing barrel button delivers PointerUp(Secondary) cleanly.
		s.tabletToolEvent(tool, 17, []uintptr{78, 0x14b, 0})
		s.tabletToolEvent(tool, 18, []uintptr{12})
		if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerUp ||
			h.pointers[0].Button != platform.PointerButtonSecondary || tool.buttons != 0 || w.pressSeat != 0 {
			t.Fatalf("barrel release failed: buttons=%#x pressSeat=%d ptrs=%+v", tool.buttons, w.pressSeat, h.pointers)
		}
	})

	t.Run("region_at_reentry_changes_buttons_or_hides_and_chrome_only_barrel", func(t *testing.T) {
		h := &directTestHandler{region: platform.WindowRegionClient}
		w := &window{
			handler: h,
			options: platform.WindowOptions{Resizable: true},
			width:   200,
			height:  150,
			current: wlConfigureState{csd: true},
		}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		tool := new(tabletTool)
		s.tabletTools = map[uintptr]*tabletTool{1: tool}

		// Tip-first on resize edge enters chromeOnly; subsequent barrel press/release stays chrome-only.
		s.tabletToolEvent(tool, 6, []uintptr{1, 10, 5})
		s.tabletToolEvent(tool, 10, []uintptr{fixed(198), fixed(50)})
		s.tabletToolEvent(tool, 8, []uintptr{2})
		s.tabletToolEvent(tool, 17, []uintptr{3, 0x14b, 1})
		s.tabletToolEvent(tool, 18, []uintptr{10})
		if !tool.chromeOnly || tool.buttons != (platform.PointerButtonsPrimary|platform.PointerButtonsSecondary) {
			t.Fatalf("chrome-only chord state wrong: chromeOnly=%v buttons=%#x", tool.chromeOnly, tool.buttons)
		}
		s.tabletToolEvent(tool, 17, []uintptr{4, 0x14b, 0})
		s.tabletToolEvent(tool, 9, nil)
		s.tabletToolEvent(tool, 18, []uintptr{11})
		if tool.chromeOnly || tool.buttons != 0 {
			t.Fatalf("chrome-only release left state: chromeOnly=%v buttons=%#x", tool.chromeOnly, tool.buttons)
		}

		// WindowRegionAt releasing barrel button aborts tip chrome claim.
		s.tabletToolEvent(tool, 17, []uintptr{5, 0x14b, 1})
		s.tabletToolEvent(tool, 18, []uintptr{12})
		h.onRegionAt = func(float32, float32) platform.WindowRegion {
			tool.buttons = 0
			return platform.WindowRegionClient
		}
		h.pointers = nil
		s.tabletToolEvent(tool, 8, []uintptr{6})
		s.tabletToolEvent(tool, 18, []uintptr{13})
		if tool.chromeOnly || tool.buttons != 0 || len(h.pointers) != 0 {
			t.Fatalf("WindowRegionAt button change did not abort tip claim: chromeOnly=%v buttons=%#x ptrs=%+v",
				tool.chromeOnly, tool.buttons, h.pointers)
		}

		// WindowRegionAt hiding the window terminates session check cleanly.
		h.onRegionAt = func(float32, float32) platform.WindowRegion {
			w.Hide()
			return platform.WindowRegionClient
		}
		s.tabletToolEvent(tool, 8, []uintptr{7})
		s.tabletToolEvent(tool, 18, []uintptr{14})
		if tool.window != nil {
			t.Fatalf("WindowRegionAt hide kept tablet window: %v", tool.window)
		}
	})
}
