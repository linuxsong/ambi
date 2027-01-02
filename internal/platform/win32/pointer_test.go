package win32

import (
	"math"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PointerABILayout(t *testing.T) {
	ptrSize := unsafe.Sizeof(uintptr(0))
	switch ptrSize {
	case 8:
		if got := unsafe.Sizeof(pointerInfo{}); got != 96 {
			t.Fatalf("sizeof(pointerInfo) = %d, want 96", got)
		}
		if got := unsafe.Sizeof(pointerTouchInfo{}); got != 144 {
			t.Fatalf("sizeof(pointerTouchInfo) = %d, want 144", got)
		}
		if got := unsafe.Sizeof(pointerPenInfo{}); got != 120 {
			t.Fatalf("sizeof(pointerPenInfo) = %d, want 120", got)
		}
		checkOffset(t, "pointerInfo.pointerType", unsafe.Offsetof(pointerInfo{}.pointerType), 0)
		checkOffset(t, "pointerInfo.pointerID", unsafe.Offsetof(pointerInfo{}.pointerID), 4)
		checkOffset(t, "pointerInfo.frameID", unsafe.Offsetof(pointerInfo{}.frameID), 8)
		checkOffset(t, "pointerInfo.pointerFlags", unsafe.Offsetof(pointerInfo{}.pointerFlags), 12)
		checkOffset(t, "pointerInfo.sourceDevice", unsafe.Offsetof(pointerInfo{}.sourceDevice), 16)
		checkOffset(t, "pointerInfo.hwndTarget", unsafe.Offsetof(pointerInfo{}.hwndTarget), 24)
		checkOffset(t, "pointerInfo.ptPixelLocation", unsafe.Offsetof(pointerInfo{}.ptPixelLocation), 32)
		checkOffset(t, "pointerInfo.ptHimetricLocation", unsafe.Offsetof(pointerInfo{}.ptHimetricLocation), 40)
		checkOffset(t, "pointerInfo.ptPixelLocationRaw", unsafe.Offsetof(pointerInfo{}.ptPixelLocationRaw), 48)
		checkOffset(t, "pointerInfo.ptHimetricLocationRaw", unsafe.Offsetof(pointerInfo{}.ptHimetricLocationRaw), 56)
		checkOffset(t, "pointerInfo.dwTime", unsafe.Offsetof(pointerInfo{}.dwTime), 64)
		checkOffset(t, "pointerInfo.historyCount", unsafe.Offsetof(pointerInfo{}.historyCount), 68)
		checkOffset(t, "pointerInfo.inputData", unsafe.Offsetof(pointerInfo{}.inputData), 72)
		checkOffset(t, "pointerInfo.dwKeyStates", unsafe.Offsetof(pointerInfo{}.dwKeyStates), 76)
		checkOffset(t, "pointerInfo.performanceCount", unsafe.Offsetof(pointerInfo{}.performanceCount), 80)
		checkOffset(t, "pointerInfo.buttonChangeType", unsafe.Offsetof(pointerInfo{}.buttonChangeType), 88)
		checkOffset(t, "pointerTouchInfo.touchFlags", unsafe.Offsetof(pointerTouchInfo{}.touchFlags), 96)
		checkOffset(t, "pointerTouchInfo.touchMask", unsafe.Offsetof(pointerTouchInfo{}.touchMask), 100)
		checkOffset(t, "pointerTouchInfo.rcContact", unsafe.Offsetof(pointerTouchInfo{}.rcContact), 104)
		checkOffset(t, "pointerTouchInfo.rcContactRaw", unsafe.Offsetof(pointerTouchInfo{}.rcContactRaw), 120)
		checkOffset(t, "pointerTouchInfo.orientation", unsafe.Offsetof(pointerTouchInfo{}.orientation), 136)
		checkOffset(t, "pointerTouchInfo.pressure", unsafe.Offsetof(pointerTouchInfo{}.pressure), 140)
		checkOffset(t, "pointerPenInfo.penFlags", unsafe.Offsetof(pointerPenInfo{}.penFlags), 96)
		checkOffset(t, "pointerPenInfo.penMask", unsafe.Offsetof(pointerPenInfo{}.penMask), 100)
		checkOffset(t, "pointerPenInfo.pressure", unsafe.Offsetof(pointerPenInfo{}.pressure), 104)
		checkOffset(t, "pointerPenInfo.rotation", unsafe.Offsetof(pointerPenInfo{}.rotation), 108)
		checkOffset(t, "pointerPenInfo.tiltX", unsafe.Offsetof(pointerPenInfo{}.tiltX), 112)
		checkOffset(t, "pointerPenInfo.tiltY", unsafe.Offsetof(pointerPenInfo{}.tiltY), 116)
	case 4:
		if got := unsafe.Sizeof(pointerInfo{}); got != 88 {
			t.Fatalf("sizeof(pointerInfo) = %d, want 88", got)
		}
		if got := unsafe.Sizeof(pointerTouchInfo{}); got != 136 {
			t.Fatalf("sizeof(pointerTouchInfo) = %d, want 136", got)
		}
		if got := unsafe.Sizeof(pointerPenInfo{}); got != 112 {
			t.Fatalf("sizeof(pointerPenInfo) = %d, want 112", got)
		}
		checkOffset(t, "pointerInfo.pointerType", unsafe.Offsetof(pointerInfo{}.pointerType), 0)
		checkOffset(t, "pointerInfo.pointerID", unsafe.Offsetof(pointerInfo{}.pointerID), 4)
		checkOffset(t, "pointerInfo.frameID", unsafe.Offsetof(pointerInfo{}.frameID), 8)
		checkOffset(t, "pointerInfo.pointerFlags", unsafe.Offsetof(pointerInfo{}.pointerFlags), 12)
		checkOffset(t, "pointerInfo.sourceDevice", unsafe.Offsetof(pointerInfo{}.sourceDevice), 16)
		checkOffset(t, "pointerInfo.hwndTarget", unsafe.Offsetof(pointerInfo{}.hwndTarget), 20)
		checkOffset(t, "pointerInfo.ptPixelLocation", unsafe.Offsetof(pointerInfo{}.ptPixelLocation), 24)
		checkOffset(t, "pointerInfo.ptHimetricLocation", unsafe.Offsetof(pointerInfo{}.ptHimetricLocation), 32)
		checkOffset(t, "pointerInfo.ptPixelLocationRaw", unsafe.Offsetof(pointerInfo{}.ptPixelLocationRaw), 40)
		checkOffset(t, "pointerInfo.ptHimetricLocationRaw", unsafe.Offsetof(pointerInfo{}.ptHimetricLocationRaw), 48)
		checkOffset(t, "pointerInfo.dwTime", unsafe.Offsetof(pointerInfo{}.dwTime), 56)
		checkOffset(t, "pointerInfo.historyCount", unsafe.Offsetof(pointerInfo{}.historyCount), 60)
		checkOffset(t, "pointerInfo.inputData", unsafe.Offsetof(pointerInfo{}.inputData), 64)
		checkOffset(t, "pointerInfo.dwKeyStates", unsafe.Offsetof(pointerInfo{}.dwKeyStates), 68)
		checkOffset(t, "pointerInfo.performanceCount", unsafe.Offsetof(pointerInfo{}.performanceCount), 72)
		checkOffset(t, "pointerInfo.buttonChangeType", unsafe.Offsetof(pointerInfo{}.buttonChangeType), 80)
		checkOffset(t, "pointerTouchInfo.touchFlags", unsafe.Offsetof(pointerTouchInfo{}.touchFlags), 88)
		checkOffset(t, "pointerTouchInfo.touchMask", unsafe.Offsetof(pointerTouchInfo{}.touchMask), 92)
		checkOffset(t, "pointerTouchInfo.rcContact", unsafe.Offsetof(pointerTouchInfo{}.rcContact), 96)
		checkOffset(t, "pointerTouchInfo.rcContactRaw", unsafe.Offsetof(pointerTouchInfo{}.rcContactRaw), 112)
		checkOffset(t, "pointerTouchInfo.orientation", unsafe.Offsetof(pointerTouchInfo{}.orientation), 128)
		checkOffset(t, "pointerTouchInfo.pressure", unsafe.Offsetof(pointerTouchInfo{}.pressure), 132)
		checkOffset(t, "pointerPenInfo.penFlags", unsafe.Offsetof(pointerPenInfo{}.penFlags), 88)
		checkOffset(t, "pointerPenInfo.penMask", unsafe.Offsetof(pointerPenInfo{}.penMask), 92)
		checkOffset(t, "pointerPenInfo.pressure", unsafe.Offsetof(pointerPenInfo{}.pressure), 96)
		checkOffset(t, "pointerPenInfo.rotation", unsafe.Offsetof(pointerPenInfo{}.rotation), 100)
		checkOffset(t, "pointerPenInfo.tiltX", unsafe.Offsetof(pointerPenInfo{}.tiltX), 104)
		checkOffset(t, "pointerPenInfo.tiltY", unsafe.Offsetof(pointerPenInfo{}.tiltY), 108)
	default:
		t.Fatalf("unexpected pointer size %d", ptrSize)
	}
}

func checkOffset(t *testing.T, name string, got, want uintptr) {
	t.Helper()
	if got != want {
		t.Errorf("offsetof(%s) = %d, want %d", name, got, want)
	}
}

func TestWin32PointerRoutingAndExtraInfo(t *testing.T) {
	for _, tc := range []struct {
		pt   uint32
		want bool
	}{
		{ptPointer, false},
		{ptTouch, true},
		{ptPen, true},
		{ptMouse, false},
		{ptTouchpad, false},
		{0, false},
	} {
		if got := shouldHandlePointerType(tc.pt); got != tc.want {
			t.Errorf("shouldHandlePointerType(%d) = %v, want %v", tc.pt, got, tc.want)
		}
	}
	for _, tc := range []struct {
		extra uintptr
		want  bool
	}{
		{0, false},
		{0xff515700, true}, // pen signature
		{0xff515780, true}, // touch signature
		{0xff5157ff, true},
		{^uintptr(0x00aea87f), true}, // sign-extended 64-bit 0xff515780
		{0xff515800, false},
		{0x12345678, false},
	} {
		if got := isSynthesizedMouseExtraInfo(tc.extra); got != tc.want {
			t.Errorf("isSynthesizedMouseExtraInfo(%#x) = %v, want %v", tc.extra, got, tc.want)
		}
	}
	if got := pointerIDFromWParam(0x12340007); got != 7 {
		t.Errorf("pointerIDFromWParam(0x12340007) = %d, want 7", got)
	}
}

func testTouchInfo(osID, flags, dwTime, mask, pressure uint32, px, py int32, rc rect) pointerTouchInfo {
	return pointerTouchInfo{
		pointerInfo: pointerInfo{
			pointerType:     ptTouch,
			pointerID:       osID,
			pointerFlags:    flags,
			ptPixelLocation: point{x: px, y: py},
			dwTime:          dwTime,
		},
		touchMask: mask,
		rcContact: rc,
		pressure:  pressure,
	}
}

func testPenInfo(osID, flags, penFlags, penMask, pressure, rotation uint32, tiltX, tiltY, change int32, dwTime uint32) pointerPenInfo {
	return pointerPenInfo{
		pointerInfo: pointerInfo{
			pointerType:      ptPen,
			pointerID:        osID,
			pointerFlags:     flags,
			dwTime:           dwTime,
			buttonChangeType: change,
		},
		penFlags: penFlags,
		penMask:  penMask,
		pressure: pressure,
		rotation: rotation,
		tiltX:    tiltX,
		tiltY:    tiltY,
	}
}

func finishPointerBatch(s *win32PointerState, b win32PointerBatch) win32PointerBatch {
	if b.pendingLeaveID != 0 {
		s.consumePendingLeave(b.pendingLeaveID)
	}
	return b
}

func drivePen(s *win32PointerState, info *pointerPenInfo, in win32PointerInput) []platform.PointerEvent {
	var out []platform.PointerEvent
	for range 2 {
		res := s.stepPen(info, in)
		for i := range res.batch.n {
			ev := res.batch.events[i]
			if ev.Phase == platform.PointerLeave && res.batch.pendingLeaveID != 0 && ev.PointerID == res.batch.pendingLeaveID {
				if !s.consumePendingLeave(res.batch.pendingLeaveID) {
					continue
				}
			}
			out = append(out, ev)
		}
		if !res.more {
			break
		}
		if _, ok := s.penStepIndex(info.pointerInfo.pointerID, res.trackedID, res.expectedButtons); !ok {
			break
		}
	}
	return out
}

func TestWin32MultiTouchPrimaryAndOSIDReuse(t *testing.T) {
	var s win32PointerState
	now := time.Unix(10, 0)
	in := func(msg uint32, pt point) win32PointerInput {
		return win32PointerInput{
			msg:           msg,
			clientPt:      pt,
			scale:         1.5,
			mods:          platform.ModShift,
			doubleClickMS: 500,
			slopX:         4,
			slopY:         4,
			at:            now,
		}
	}

	// Finger 1 down: primary, DPI scaled position and rcContact, no pressure -> 0.5 fallback.
	ti1 := testTouchInfo(10, pointerFlagInContact|pointerFlagPrimary, 1000, touchMaskContactArea, 0,
		150, 300, rect{left: 141, top: 288, right: 171, bottom: 318})
	b1 := s.handleTouch(&ti1, in(wmPointerDown, point{x: 150, y: 300}))
	if b1.n != 1 {
		t.Fatalf("finger1 down count = %d, want 1", b1.n)
	}
	e1 := b1.events[0]
	if e1.Phase != platform.PointerDown || e1.Type != platform.PointerTouch || !e1.Primary || e1.PointerID <= 0 ||
		e1.X != 100 || e1.Y != 200 || e1.ContactWidth != 20 || e1.ContactHeight != 20 ||
		e1.Pressure != 0.5 || e1.Button != platform.PointerButtonPrimary || e1.Buttons != platform.PointerButtonsPrimary ||
		e1.Clicks != 1 || e1.Mods != platform.ModShift {
		t.Fatalf("unexpected finger1 down: %+v", e1)
	}

	// Finger 2 down while finger 1 active: non-primary even if OS sets POINTER_FLAG_PRIMARY; resets touch click streak.
	ti2 := testTouchInfo(11, pointerFlagInContact|pointerFlagPrimary, 1020, touchMaskPressure, 256, 300, 450, rect{})
	b2 := s.handleTouch(&ti2, in(wmPointerDown, point{x: 300, y: 450}))
	e2 := b2.events[0]
	if b2.n != 1 || e2.Primary || e2.PointerID == e1.PointerID || e2.Pressure != 0.25 {
		t.Fatalf("unexpected finger2 down: n=%d %+v", b2.n, e2)
	}

	// Finger 1 lifts: finger 2 stays active, so touchPrimaryActive stays true and finger 3 is still non-primary.
	bu1 := finishPointerBatch(&s, s.handleTouch(&ti1, in(wmPointerUp, point{x: 150, y: 300})))
	if bu1.n != 2 || bu1.events[0].Phase != platform.PointerUp || bu1.events[1].Phase != platform.PointerLeave ||
		bu1.events[0].PointerID != e1.PointerID || bu1.events[0].Pressure != 0 {
		t.Fatalf("unexpected finger1 up: %+v", bu1)
	}

	// OS reuses osID 10 immediately for finger 3: must allocate a new unique PointerID and remain non-primary.
	ti3 := testTouchInfo(10, pointerFlagInContact|pointerFlagPrimary, 1100, touchMaskPressure, 2048, 150, 300, rect{})
	b3 := s.handleTouch(&ti3, in(wmPointerDown, point{x: 150, y: 300}))
	e3 := b3.events[0]
	if b3.n != 1 || e3.Primary || e3.PointerID == e1.PointerID || e3.PointerID == e2.PointerID || e3.Pressure != 1 {
		t.Fatalf("unexpected finger3 down after osID reuse: %+v", b3)
	}

	// Move finger 2 independently.
	bm2 := s.handleTouch(&ti2, in(wmPointerUpdate, point{x: 330, y: 465}))
	if bm2.n != 1 || bm2.events[0].Phase != platform.PointerMove || bm2.events[0].PointerID != e2.PointerID ||
		bm2.events[0].X != 220 || bm2.events[0].Y != 310 {
		t.Fatalf("unexpected finger2 move: %+v", bm2)
	}

	// Lift both remaining fingers to end the touch batch.
	finishPointerBatch(&s, s.handleTouch(&ti2, in(wmPointerUp, point{x: 330, y: 465})))
	finishPointerBatch(&s, s.handleTouch(&ti3, in(wmPointerUp, point{x: 150, y: 300})))

	// New batch: finger 4 becomes primary, and Clicks resets to 1 because multi-touch broke the double-click sequence.
	ti4 := testTouchInfo(42, pointerFlagInContact, 1200, touchMaskNone, 0, 150, 300, rect{})
	b4 := s.handleTouch(&ti4, in(wmPointerDown, point{x: 150, y: 300}))
	if b4.n != 1 || !b4.events[0].Primary || b4.events[0].Clicks != 1 {
		t.Fatalf("unexpected new-batch finger4 down: %+v", b4)
	}

	// Duplicate leave after up emits nothing.
	if bl := finishPointerBatch(&s, s.handleTouch(&ti4, in(wmPointerUp, point{x: 150, y: 300}))); bl.n != 2 {
		t.Fatalf("finger4 up count = %d, want 2", bl.n)
	}
	if bl := s.handleTouch(&ti4, in(wmPointerLeave, point{})); bl.n != 0 {
		t.Fatalf("duplicate leave emitted %+v", bl)
	}
}

func TestWin32TouchSingleFingerMultiClickAndDwTimeFallback(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32, msgTime uint32, pt point) win32PointerInput {
		return win32PointerInput{
			msg:           msg,
			clientPt:      pt,
			scale:         1,
			msgTime:       msgTime,
			doubleClickMS: 500,
			slopX:         4,
			slopY:         4,
		}
	}
	for i, want := range []int{1, 2, 3} {
		// dwTime == 0 falls back to msgTime; slop uses clientPt.
		ti := testTouchInfo(uint32(10+i), pointerFlagInContact, 0, touchMaskNone, 0, 9999, 9999, rect{})
		bd := s.handleTouch(&ti, in(wmPointerDown, uint32(1000+i*150), point{x: 50 + int32(i), y: 60}))
		if bd.n != 1 || bd.events[0].Clicks != want {
			t.Fatalf("tap %d clicks = %d, want %d (%+v)", i+1, bd.events[0].Clicks, want, bd)
		}
		bu := finishPointerBatch(&s, s.handleTouch(&ti, in(wmPointerUp, uint32(1050+i*150), point{x: 50 + int32(i), y: 60})))
		if bu.n != 2 || bu.events[0].Clicks != want || bu.events[1].Phase != platform.PointerLeave {
			t.Fatalf("tap %d up = %+v", i+1, bu)
		}
	}
	// With dwTime == 0, a msgTime gap exceeding doubleClickMS (1300 -> 2000) resets Clicks to 1.
	late := testTouchInfo(19, pointerFlagInContact, 0, touchMaskNone, 0, 9999, 9999, rect{})
	bd := s.handleTouch(&late, in(wmPointerDown, 2000, point{x: 52, y: 60}))
	if bd.n != 1 || bd.events[0].Clicks != 1 {
		t.Fatalf("late fallback tap clicks = %d, want 1 (%+v)", bd.events[0].Clicks, bd)
	}
}

func TestWin32TouchDuplicateOSIDDownRetiresOldThenStartsFresh(t *testing.T) {
	var s win32PointerState
	ti := testTouchInfo(7, pointerFlagInContact, 100, touchMaskNone, 0, 20, 40, rect{})
	in := win32PointerInput{msg: wmPointerDown, clientPt: point{x: 20, y: 40}, scale: 2, doubleClickMS: 500, slopX: 4, slopY: 4}
	first := s.handleTouch(&ti, in)
	if blocked := s.handleTouch(&ti, in); blocked.n != 0 {
		t.Fatalf("unretired duplicate down should be rejected, got %+v", blocked)
	}
	retired := finishPointerBatch(&s, s.retireConflictingPointer(7, platform.PointerTouch, platform.ModCtrl, time.Time{}))
	if retired.n != 2 || retired.events[0].Phase != platform.PointerCancel ||
		retired.events[0].PointerID != first.events[0].PointerID ||
		retired.events[1].Phase != platform.PointerLeave ||
		retired.events[1].PointerID != first.events[0].PointerID {
		t.Fatalf("retired = %+v, want [Cancel, Leave]", retired)
	}
	second := s.handleTouch(&ti, in)
	if second.n != 1 || second.events[0].Phase != platform.PointerDown ||
		second.events[0].PointerID == first.events[0].PointerID ||
		!second.events[0].Primary {
		t.Fatalf("expected fresh primary down after retirement, got %+v", second)
	}
}

func TestWin32CrossTypeOSIDIsolation(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32) win32PointerInput {
		return win32PointerInput{msg: msg, clientPt: point{x: 10, y: 20}, scale: 1, doubleClickMS: 500}
	}
	ti := testTouchInfo(5, pointerFlagInContact, 100, touchMaskNone, 0, 10, 20, rect{})
	bTouch := s.handleTouch(&ti, in(wmPointerDown))
	if bTouch.n != 1 || !s.hasCrossTypeConflict(5, platform.PointerPen) || !s.hasDownConflict(5, platform.PointerPen) {
		t.Fatalf("expected cross-type conflict for osID 5: %+v", bTouch)
	}

	// Out-of-order pen events with same osID must never read, mutate, or cancel the touch entry.
	pen := testPenInfo(5, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 110)
	if evs := drivePen(&s, &pen, in(wmPointerEnter)); len(evs) != 0 {
		t.Fatalf("pen enter polluted touch entry: %+v", evs)
	}
	if evs := drivePen(&s, &pen, in(wmPointerUpdate)); len(evs) != 0 {
		t.Fatalf("pen update polluted touch entry: %+v", evs)
	}
	if evs := drivePen(&s, &pen, in(wmPointerLeave)); len(evs) != 0 {
		t.Fatalf("pen leave canceled touch entry: %+v", evs)
	}
	if !s.hasActiveContact(5) || s.indexByOSIDAndType(5, platform.PointerTouch) != 0 {
		t.Fatal("touch entry was disturbed by cross-type pen messages")
	}

	// Explicit conflict retirement emits [Cancel, Leave] for touch before pen proceeds.
	retired := finishPointerBatch(&s, s.retireConflictingPointer(5, platform.PointerPen, 0, time.Time{}))
	if retired.n != 2 || retired.events[0].Type != platform.PointerTouch ||
		retired.events[0].Phase != platform.PointerCancel || retired.events[1].Phase != platform.PointerLeave {
		t.Fatalf("retireConflictingPointer = %+v, want touch [Cancel, Leave]", retired)
	}
	penDown := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonDown, 120)
	evs := drivePen(&s, &penDown, in(wmPointerDown))
	if len(evs) != 1 || evs[0].Type != platform.PointerPen || evs[0].PointerID == bTouch.events[0].PointerID {
		t.Fatalf("expected fresh pen session after touch retirement, got %+v", evs)
	}
	// Out-of-order touch up/leave must not touch the pen entry.
	if bu := s.handleTouch(&ti, in(wmPointerUp)); bu.n != 0 {
		t.Fatalf("touch up polluted pen entry: %+v", bu)
	}
	if bl := s.handleTouch(&ti, in(wmPointerLeave)); bl.n != 0 {
		t.Fatalf("touch leave polluted pen entry: %+v", bl)
	}
	if !s.hasActiveContact(5) || !s.hasCrossTypeConflict(5, platform.PointerTouch) {
		t.Fatal("pen entry was removed by cross-type touch message")
	}
}

func TestWin32TouchCanceledFlagAndPointerIDWrap(t *testing.T) {
	s := win32PointerState{nextID: math.MaxInt - 1}
	ti := testTouchInfo(1, pointerFlagInContact, 100, touchMaskNone, 0, 10, 20, rect{})
	in := win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1}
	b1 := s.handleTouch(&ti, in)
	ti.pointerInfo.pointerID = 2
	b2 := s.handleTouch(&ti, in)
	if b1.events[0].PointerID != math.MaxInt || b2.events[0].PointerID != 1 {
		t.Fatalf("wrap IDs = (%d, %d), want (%d, 1)", b1.events[0].PointerID, b2.events[0].PointerID, math.MaxInt)
	}
	ti.pointerInfo.pointerFlags |= pointerFlagCanceled
	in.msg = wmPointerUpdate
	bc := s.handleTouch(&ti, in)
	if bc.n != 2 || bc.events[0].Phase != platform.PointerCancel || bc.events[1].Phase != platform.PointerLeave {
		t.Fatalf("canceled update = %+v, want [Cancel, Leave]", bc)
	}
}

func TestWin32PenHoverAxesButtonsAndEraser(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32, pt point, mods platform.Modifiers) win32PointerInput {
		return win32PointerInput{
			msg:           msg,
			clientPt:      pt,
			scale:         2,
			mods:          mods,
			doubleClickMS: 500,
			slopX:         4,
			slopY:         4,
		}
	}

	// Hover enter: Pressure == 0, Buttons == 0, tilt and twist populated.
	enter := testPenInfo(5, pointerFlagInRange, penFlagNone, penMaskTiltX|penMaskTiltY|penMaskRotation|penMaskPressure, 768, 45, -30, 120, pointerChangeNone, 100)
	evs := drivePen(&s, &enter, in(wmPointerEnter, point{x: 20, y: 40}, 0))
	if len(evs) != 1 {
		t.Fatalf("pen enter count = %d, want 1", len(evs))
	}
	ep := evs[0]
	if ep.Phase != platform.PointerMove || ep.Type != platform.PointerPen || !ep.Primary ||
		ep.Buttons != 0 || ep.Pressure != 0 || ep.TiltX != -30 || ep.TiltY != 90 || ep.Twist != 45 ||
		ep.X != 10 || ep.Y != 20 || ep.Eraser {
		t.Fatalf("unexpected pen enter: %+v", ep)
	}

	// Barrel flag while hovering without POINTER_FLAG_SECONDBUTTON must not start a contact or emit Down(Secondary).
	hoverBarrel := testPenInfo(5, pointerFlagInRange, penFlagBarrel, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 110)
	if evs = drivePen(&s, &hoverBarrel, in(wmPointerUpdate, point{x: 22, y: 42}, 0)); len(evs) != 1 || evs[0].Phase != platform.PointerMove || evs[0].Buttons != 0 {
		t.Fatalf("hover barrel should stay hover move: %+v", evs)
	}

	// Pen down with tip + pressure + eraser inverted flag: keeps same PointerID as hover session.
	down := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton,
		penFlagInverted|penFlagEraser, penMaskPressure|penMaskTiltX|penMaskTiltY|penMaskRotation,
		512, 359, 15, -100, pointerChangeFirstButtonDown, 120)
	evs = drivePen(&s, &down, in(wmPointerDown, point{x: 24, y: 44}, platform.ModCtrl))
	if len(evs) != 1 {
		t.Fatalf("pen down count = %d, want 1", len(evs))
	}
	ed := evs[0]
	if ed.Phase != platform.PointerDown || ed.PointerID != ep.PointerID || !ed.Eraser ||
		ed.Button != platform.PointerButtonPrimary || ed.Buttons != platform.PointerButtonsPrimary ||
		ed.Pressure != 0.5 || ed.TiltX != 15 || ed.TiltY != -90 || ed.Twist != 359 || ed.Mods != platform.ModCtrl {
		t.Fatalf("unexpected pen down: %+v", ed)
	}

	// Pressing PEN_FLAG_BARREL during contact (without POINTER_FLAG_SECONDBUTTON) emits independent PointerDown(Secondary).
	barrelDown := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton,
		penFlagBarrel, penMaskPressure, 768, 0, 0, 0, pointerChangeNone, 140)
	if !s.penUpdateNeedsClickMetrics(5, barrelDown.pointerInfo.pointerFlags, barrelDown.penFlags) {
		t.Fatal("expected penUpdateNeedsClickMetrics to be true for barrel press")
	}
	evs = drivePen(&s, &barrelDown, in(wmPointerUpdate, point{x: 30, y: 50}, 0))
	if len(evs) != 1 || evs[0].Phase != platform.PointerDown ||
		evs[0].Button != platform.PointerButtonSecondary ||
		evs[0].Buttons != platform.PointerButtonsPrimary|platform.PointerButtonsSecondary ||
		evs[0].Pressure != 0.75 {
		t.Fatalf("unexpected barrel down: %+v", evs)
	}

	// Steady move does not request click metrics.
	if s.penUpdateNeedsClickMetrics(5, barrelDown.pointerInfo.pointerFlags, barrelDown.penFlags) {
		t.Fatal("steady contact move must not request click metrics")
	}

	// Release barrel button: chorded independent PointerUp(Secondary) with Primary still held.
	barrelUp := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton,
		penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeSecondButtonUp, 160)
	evs = drivePen(&s, &barrelUp, in(wmPointerUpdate, point{x: 32, y: 52}, 0))
	if len(evs) != 1 || evs[0].Phase != platform.PointerUp ||
		evs[0].Button != platform.PointerButtonSecondary ||
		evs[0].Buttons != platform.PointerButtonsPrimary ||
		evs[0].Pressure != 0.5 {
		t.Fatalf("unexpected barrel up: %+v", evs)
	}

	// Primary -> Secondary swap in one update emits Down(Secondary) before Up(Primary) so capture stays held.
	swap := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagSecondButton,
		penFlagBarrel, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 170)
	evs = drivePen(&s, &swap, in(wmPointerUpdate, point{x: 33, y: 53}, 0))
	if len(evs) != 2 ||
		evs[0].Phase != platform.PointerDown || evs[0].Button != platform.PointerButtonSecondary ||
		evs[0].Buttons != platform.PointerButtonsPrimary|platform.PointerButtonsSecondary ||
		evs[1].Phase != platform.PointerUp || evs[1].Button != platform.PointerButtonPrimary ||
		evs[1].Buttons != platform.PointerButtonsSecondary {
		t.Fatalf("unexpected Primary->Secondary transition: %+v", evs)
	}

	// Lift pen tip while remaining in range: stays alive in hover state (no PointerLeave).
	upInRange := testPenInfo(5, pointerFlagInRange, penFlagNone, penMaskPressure, 500, 0, 0, 0, pointerChangeSecondButtonUp, 180)
	evs = drivePen(&s, &upInRange, in(wmPointerUp, point{x: 34, y: 54}, 0))
	if len(evs) != 1 || evs[0].Phase != platform.PointerUp || evs[0].Button != platform.PointerButtonSecondary ||
		evs[0].Buttons != 0 || evs[0].Pressure != 0 {
		t.Fatalf("unexpected pen up in range: %+v", evs)
	}

	// Hover move still carries same PointerID, zero buttons and zero pressure.
	hover := testPenInfo(5, pointerFlagInRange, penFlagNone, penMaskPressure, 999, 0, 0, 0, pointerChangeNone, 200)
	evs = drivePen(&s, &hover, in(wmPointerUpdate, point{x: 40, y: 60}, 0))
	if len(evs) != 1 || evs[0].Phase != platform.PointerMove || evs[0].PointerID != ep.PointerID ||
		evs[0].Buttons != 0 || evs[0].Pressure != 0 {
		t.Fatalf("unexpected pen hover after up: %+v", evs)
	}

	// Leave removes pen entry and emits PointerLeave.
	evs = drivePen(&s, &hover, in(wmPointerLeave, point{x: 40, y: 60}, 0))
	if len(evs) != 1 || evs[0].Phase != platform.PointerLeave || evs[0].PointerID != ep.PointerID ||
		s.hasActive(5) {
		t.Fatalf("unexpected pen leave: %+v active=%v", evs, s.hasActive(5))
	}
}

func TestWin32PenNeverSynthesizesDownAndDualPenPrimary(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32) win32PointerInput {
		return win32PointerInput{msg: msg, clientPt: point{x: 10, y: 10}, scale: 1, doubleClickMS: 500}
	}

	// Untracked pen update with InContact must be ignored.
	untracked := testPenInfo(1, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 100)
	if evs := drivePen(&s, &untracked, in(wmPointerUpdate)); len(evs) != 0 || s.hasActive(1) {
		t.Fatalf("untracked in-contact pen update synthesized %+v", evs)
	}

	// Hovering pen update with InContact must also be ignored without prior Down.
	hover := testPenInfo(2, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 110)
	drivePen(&s, &hover, in(wmPointerEnter))
	contactUpdate := testPenInfo(2, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 120)
	if evs := drivePen(&s, &contactUpdate, in(wmPointerUpdate)); len(evs) != 0 || s.hasActiveContact(2) {
		t.Fatalf("hovering in-contact pen update synthesized %+v", evs)
	}

	// Stray WM_POINTERUP while hovering in-range does not emit Up or Cancel; out-of-range emits Leave only.
	if evs := drivePen(&s, &hover, in(wmPointerUp)); len(evs) != 0 || !s.hasActive(2) {
		t.Fatalf("stray in-range hover up = %+v active=%v", evs, s.hasActive(2))
	}
	outOfRange := testPenInfo(2, 0, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonUp, 130)
	if evs := drivePen(&s, &outOfRange, in(wmPointerUp)); len(evs) != 1 || evs[0].Phase != platform.PointerLeave || s.hasActive(2) {
		t.Fatalf("stray out-of-range hover up = %+v active=%v", evs, s.hasActive(2))
	}

	// Dual pens: second pen is non-primary even if OS sets POINTER_FLAG_PRIMARY, and resets penClicks.
	p1 := testPenInfo(3, pointerFlagInContact|pointerFlagFirstButton|pointerFlagPrimary, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonDown, 200)
	p2 := testPenInfo(4, pointerFlagInContact|pointerFlagFirstButton|pointerFlagPrimary, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonDown, 220)
	evs1 := drivePen(&s, &p1, in(wmPointerDown))
	evs2 := drivePen(&s, &p2, in(wmPointerDown))
	if len(evs1) != 1 || !evs1[0].Primary || len(evs2) != 1 || evs2[0].Primary || evs2[0].Clicks != 1 {
		t.Fatalf("dual pen primary mismatch: p1=%+v p2=%+v", evs1, evs2)
	}
}

func TestWin32PenChordedDownAndUpSteps(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32) win32PointerInput {
		return win32PointerInput{msg: msg, clientPt: point{x: 10, y: 10}, scale: 1, doubleClickMS: 500}
	}
	// Dual-button Down advances in two atomic steps respecting change hint only when present.
	down := testPenInfo(9, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton|pointerFlagSecondButton,
		penFlagBarrel, penMaskNone, 0, 0, 0, 0, pointerChangeSecondButtonDown, 100)
	evs := drivePen(&s, &down, in(wmPointerDown))
	if len(evs) != 2 ||
		evs[0].Phase != platform.PointerDown || evs[0].Button != platform.PointerButtonSecondary || evs[0].Buttons != platform.PointerButtonsSecondary ||
		evs[1].Phase != platform.PointerDown || evs[1].Button != platform.PointerButtonPrimary || evs[1].Buttons != platform.PointerButtonsPrimary|platform.PointerButtonsSecondary {
		t.Fatalf("chorded pen down = %+v", evs)
	}

	// Simulate interruption between step 1 and step 2 of Up: entry stays tracked with remaining button.
	up := testPenInfo(9, 0, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeSecondButtonUp, 120)
	step1 := s.stepPen(&up, in(wmPointerUp))
	if !step1.more || step1.batch.n != 1 || step1.batch.events[0].Button != platform.PointerButtonSecondary ||
		step1.batch.events[0].Buttons != platform.PointerButtonsPrimary || !s.hasActiveContact(9) {
		t.Fatalf("unexpected pen up step1: %+v active=%v", step1, s.hasActiveContact(9))
	}
	// Canceling between steps breaks the second step cleanly via penStepIndex.
	if cancelled := finishPointerBatch(&s, s.cancelByOSID(9, 0, time.Time{})); cancelled.n != 2 || cancelled.events[0].Phase != platform.PointerCancel || cancelled.events[1].Phase != platform.PointerLeave {
		t.Fatalf("mid-step cancel = %+v", cancelled)
	}
	if _, ok := s.penStepIndex(9, step1.trackedID, step1.expectedButtons); ok {
		t.Fatal("penStepIndex should fail after mid-step cancellation")
	}

	// Full out-of-range chorded Up releases both buttons and emits trailing Leave.
	drivePen(&s, &down, in(wmPointerDown))
	evs = drivePen(&s, &up, in(wmPointerUp))
	if len(evs) != 3 ||
		evs[0].Phase != platform.PointerUp || evs[0].Button != platform.PointerButtonSecondary ||
		evs[1].Phase != platform.PointerUp || evs[1].Button != platform.PointerButtonPrimary ||
		evs[2].Phase != platform.PointerLeave {
		t.Fatalf("chorded pen up out-of-range = %+v", evs)
	}
}

func TestWin32PointerCaptureChangedAndDrainAllBuffers(t *testing.T) {
	var s win32PointerState
	for osID := uint32(1); osID <= 3; osID++ {
		ti := testTouchInfo(osID, pointerFlagInContact, 100, touchMaskNone, 0, int32(osID*10), 20, rect{})
		s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: int32(osID * 10), y: 20}, scale: 1})
	}
	// Single-point capture changed emits [Cancel, Leave] only for osID 2.
	cancelAt := time.Unix(10, 0)
	cb := finishPointerBatch(&s, s.cancelByOSID(2, platform.ModAlt, cancelAt))
	if cb.n != 2 || cb.events[0].Phase != platform.PointerCancel || cb.events[1].Phase != platform.PointerLeave ||
		cb.events[0].Mods != platform.ModAlt || !cb.events[0].Time.Equal(cancelAt) || s.hasActive(2) || len(s.entries) != 2 {
		t.Fatalf("cancelByOSID(2) = %+v remaining=%d", cb, len(s.entries))
	}
	if dup := s.cancelByOSID(2, 0, time.Time{}); dup.n != 0 {
		t.Fatalf("duplicate cancelByOSID(2) emitted %+v", dup)
	}

	// Capture changed on a hovering pen emits [Leave] only.
	penHover := testPenInfo(50, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 120)
	drivePen(&s, &penHover, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 5, y: 5}, scale: 1})
	hb := s.cancelByOSID(50, 0, time.Time{})
	if hb.n != 1 || hb.events[0].Phase != platform.PointerLeave {
		t.Fatalf("hovering pen capture changed = %+v, want [Leave]", hb)
	}

	// Pop terminal events incrementally before callbacks so reentrant close/modal calls cannot double-cancel.
	popAll := func(mods platform.Modifiers) []platform.PointerEvent {
		var out []platform.PointerEvent
		for {
			ev, ok := s.popNextTerminalEvent(mods)
			if !ok {
				return out
			}
			out = append(out, ev)
		}
	}
	drained := popAll(platform.ModCtrl)
	if len(drained) != 4 || len(s.entries) != 0 {
		t.Fatalf("drained=%d remaining=%d, want 4 ([Cancel,Leave]*2) and 0", len(drained), len(s.entries))
	}
	if drained[0].Phase != platform.PointerCancel || drained[1].Phase != platform.PointerLeave ||
		drained[2].Phase != platform.PointerCancel || drained[3].Phase != platform.PointerLeave ||
		drained[0].Mods != platform.ModCtrl || drained[3].Mods != platform.ModCtrl {
		t.Fatalf("unexpected drained sequence: %+v", drained)
	}
	if again := popAll(0); len(again) != 0 {
		t.Fatalf("reentrant popNextTerminalEvent emitted duplicates: %+v", again)
	}

	// 8 active touches -> 16 paired terminal events.
	for osID := uint32(1); osID <= 8; osID++ {
		ti := testTouchInfo(osID, pointerFlagInContact, 200, touchMaskNone, 0, int32(osID), 1, rect{})
		s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: int32(osID), y: 1}, scale: 1})
	}
	drained = popAll(0)
	if len(drained) != 16 {
		t.Fatalf("8-touch terminal pop emitted %d events, want 16", len(drained))
	}

	// 8 active touches + 1 hovering pen -> 17 terminal events.
	for osID := uint32(1); osID <= 8; osID++ {
		ti := testTouchInfo(osID, pointerFlagInContact, 200, touchMaskNone, 0, int32(osID), 1, rect{})
		s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: int32(osID), y: 1}, scale: 1})
	}
	pen := testPenInfo(99, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 210)
	drivePen(&s, &pen, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 5, y: 5}, scale: 1})
	drained = popAll(0)
	if len(drained) != 17 || drained[16].Type != platform.PointerPen || drained[16].Phase != platform.PointerLeave {
		t.Fatalf("17-event terminal pop = len %d last %+v", len(drained), drained[len(drained)-1])
	}
}

func TestWin32PointerCapacityLimitAndHoverReuse(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32) win32PointerInput {
		return win32PointerInput{msg: msg, clientPt: point{x: 10, y: 20}, scale: 1, doubleClickMS: 500}
	}
	// Fill to 63 touches + 1 hovering pen == maxActivePointers (64).
	for osID := uint32(1); osID <= maxActivePointers-1; osID++ {
		ti := testTouchInfo(osID, pointerFlagInContact, 100, touchMaskNone, 0, int32(osID), 1, rect{})
		if b := s.handleTouch(&ti, in(wmPointerDown)); b.n != 1 {
			t.Fatalf("touch %d rejected unexpectedly", osID)
		}
	}
	penHover := testPenInfo(500, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 120)
	if evs := drivePen(&s, &penHover, in(wmPointerEnter)); len(evs) != 1 {
		t.Fatalf("64th hovering pen rejected: %+v", evs)
	}
	if len(s.entries) != maxActivePointers {
		t.Fatalf("len(entries) = %d, want %d", len(s.entries), maxActivePointers)
	}

	// 65th new touch and new pen are dropped without mutating nextID or entries.
	savedNextID := s.nextID
	extraTouch := testTouchInfo(900, pointerFlagInContact, 130, touchMaskNone, 0, 1, 1, rect{})
	if b := s.handleTouch(&extraTouch, in(wmPointerDown)); b.n != 0 {
		t.Fatalf("65th touch accepted: %+v", b)
	}
	extraPen := testPenInfo(901, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 140)
	if evs := drivePen(&s, &extraPen, in(wmPointerEnter)); len(evs) != 0 {
		t.Fatalf("65th pen accepted: %+v", evs)
	}
	if s.nextID != savedNextID || len(s.entries) != maxActivePointers {
		t.Fatalf("capacity rejection mutated state: nextID=%d (want %d) len=%d", s.nextID, savedNextID, len(s.entries))
	}

	// Existing hovering pen can still transition to Down at capacity.
	penDown := testPenInfo(500, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonDown, 150)
	if evs := drivePen(&s, &penDown, in(wmPointerDown)); len(evs) != 1 || evs[0].Phase != platform.PointerDown {
		t.Fatalf("existing hovering pen down failed at capacity: %+v", evs)
	}

	// After retiring one entry, a new touch is accepted again.
	finishPointerBatch(&s, s.cancelByOSID(1, 0, time.Time{}))
	if b := s.handleTouch(&extraTouch, in(wmPointerDown)); b.n != 1 {
		t.Fatalf("touch after release rejected: %+v", b)
	}
}

func TestWin32PointerSteadyAllocZero(t *testing.T) {
	var s win32PointerState
	ti := testTouchInfo(1, pointerFlagInContact, 100, touchMaskPressure|touchMaskContactArea, 512, 10, 20, rect{left: 0, top: 0, right: 20, bottom: 20})
	s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	touchMove := win32PointerInput{msg: wmPointerUpdate, clientPt: point{x: 12, y: 22}, scale: 1}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = s.handleTouch(&ti, touchMove)
	}); allocs != 0 {
		t.Fatalf("steady touch update allocated %v times", allocs)
	}

	pen := testPenInfo(2, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskPressure|penMaskTiltX|penMaskTiltY|penMaskRotation, 512, 90, 10, -10, pointerChangeFirstButtonDown, 120)
	_ = s.stepPen(&pen, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	penMove := win32PointerInput{msg: wmPointerUpdate, clientPt: point{x: 14, y: 24}, scale: 1}
	if allocs := testing.AllocsPerRun(100, func() {
		_ = s.stepPen(&pen, penMove)
	}); allocs != 0 {
		t.Fatalf("steady pen update allocated %v times", allocs)
	}

	s.entries = make([]win32PointerEntry, 0, 4)
	if allocs := testing.AllocsPerRun(50, func() {
		s.entries = append(s.entries[:0], win32PointerEntry{osID: 10, pointerID: 10, typ: platform.PointerTouch, inContact: true, buttons: platform.PointerButtonsPrimary})
		for {
			if _, ok := s.popNextTerminalEvent(0); !ok {
				break
			}
		}
	}); allocs != 0 {
		t.Fatalf("popNextTerminalEvent allocated %v times", allocs)
	}
}

func TestWin32PointerEdgeNormalization(t *testing.T) {
	var s win32PointerState
	// Inverted rcContact and non-positive scale fall back safely without negative sizes or NaN.
	ti := testTouchInfo(1, pointerFlagInContact, 100, touchMaskContactArea|touchMaskPressure, 0,
		10, 20, rect{left: 50, top: 40, right: 10, bottom: 20})
	b := s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 0})
	if b.n != 1 || b.events[0].X != 10 || b.events[0].Y != 20 ||
		b.events[0].ContactWidth != 0 || b.events[0].ContactHeight != 0 || b.events[0].Pressure != 0 {
		t.Fatalf("unexpected normalized touch event: %+v", b)
	}
	// Pen rotation >= 360 wraps into [0, 359]; canceled touch/pen down & leave normalize cleanly.
	pen := testPenInfo(2, pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskRotation|penMaskTiltX|penMaskTiltY, 0, 725, 45, -45, pointerChangeFirstButtonDown, 120)
	evs := drivePen(&s, &pen, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	if len(evs) != 1 || evs[0].Twist != 5 || evs[0].Pressure != 0.5 || evs[0].TiltX != 45 || evs[0].TiltY != -45 {
		t.Fatalf("unexpected normalized pen down: %+v", evs)
	}
	// Canceled touch up and active touch leave both emit [Cancel, Leave].
	ti.pointerInfo.pointerFlags |= pointerFlagCanceled
	if bc := finishPointerBatch(&s, s.handleTouch(&ti, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 10, y: 20}, scale: 1})); bc.n != 2 || bc.events[0].Phase != platform.PointerCancel || bc.events[1].Phase != platform.PointerLeave {
		t.Fatalf("canceled touch up = %+v, want [Cancel, Leave]", bc)
	}
	ti.pointerInfo.pointerFlags = pointerFlagInContact
	s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	if bl := finishPointerBatch(&s, s.handleTouch(&ti, win32PointerInput{msg: wmPointerLeave})); bl.n != 2 || bl.events[0].Phase != platform.PointerCancel || bl.events[1].Phase != platform.PointerLeave {
		t.Fatalf("active touch leave = %+v, want [Cancel, Leave]", bl)
	}
	// Explicit nil info is ignored cleanly.
	if bn := s.handleTouch(nil, win32PointerInput{msg: wmPointerDown}); bn.n != 0 {
		t.Fatalf("nil touch info emitted %+v", bn)
	}
	if evs := drivePen(&s, nil, win32PointerInput{msg: wmPointerDown}); len(evs) != 0 {
		t.Fatalf("nil pen info emitted %+v", evs)
	}
	// PointerID wrap skips IDs still in use.
	s.nextID = math.MaxInt
	ti1 := testTouchInfo(10, pointerFlagInContact, 100, touchMaskNone, 0, 1, 1, rect{})
	b1 := s.handleTouch(&ti1, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 1, y: 1}, scale: 1})
	s.nextID = math.MaxInt
	ti2 := testTouchInfo(11, pointerFlagInContact, 101, touchMaskNone, 0, 2, 2, rect{})
	b2 := s.handleTouch(&ti2, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 2, y: 2}, scale: 1})
	if b1.events[0].PointerID == b2.events[0].PointerID || b2.events[0].PointerID <= 0 {
		t.Fatalf("wrap collision skip = (%d, %d)", b1.events[0].PointerID, b2.events[0].PointerID)
	}
}

func TestWin32PointerHalfRetiredAndCancelModsReset(t *testing.T) {
	// (a) Half-retired touch after popNextTerminalEvent ignores normal WM_POINTERUPDATE
	// (never emits Move with Buttons==0), emits only [Leave] on WM_POINTERUP or canceled
	// WM_POINTERUPDATE, and normal handleTouch/stepPen clear stale frozen cancelMods.
	var s win32PointerState
	ti := testTouchInfo(1, pointerFlagInContact, 100, touchMaskNone, 0, 10, 20, rect{})
	s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})

	evCancel, ok := s.popNextTerminalEvent(platform.ModShift)
	if !ok || evCancel.Phase != platform.PointerCancel || !s.cancelModsValid {
		t.Fatalf("expected Cancel with frozen ModShift, got (%+v, %v, valid=%v)", evCancel, ok, s.cancelModsValid)
	}
	// Normal update while half-retired emits nothing and clears cancelModsValid.
	if bMove := s.handleTouch(&ti, win32PointerInput{msg: wmPointerUpdate, clientPt: point{x: 15, y: 25}, scale: 1}); bMove.n != 0 || s.cancelModsValid {
		t.Fatalf("half-retired touchUpdate = (%+v, modsValid=%v), want empty and modsValid=false", bMove, s.cancelModsValid)
	}
	// Follow-up WM_POINTERUP while half-retired emits only [Leave] (never duplicate Up) and removes entry.
	bUp := s.handleTouch(&ti, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 18, y: 28}, scale: 1})
	if bUp.n != 1 || bUp.events[0].Phase != platform.PointerLeave || bUp.events[0].X != 18 || bUp.events[0].Y != 28 || s.hasActive(1) {
		t.Fatalf("half-retired touchUp = %+v active=%v, want [Leave(18,28)] and inactive", bUp, s.hasActive(1))
	}

	// (b) Canceled WM_POINTERUPDATE on half-retired touch emits only [Leave].
	s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	_, _ = s.popNextTerminalEvent(platform.ModCtrl)
	tiCanceled := testTouchInfo(1, pointerFlagCanceled, 120, touchMaskNone, 0, 10, 20, rect{})
	bCancUpd := s.handleTouch(&tiCanceled, win32PointerInput{msg: wmPointerUpdate, clientPt: point{x: 10, y: 20}, scale: 1})
	if bCancUpd.n != 1 || bCancUpd.events[0].Phase != platform.PointerLeave || s.hasActive(1) {
		t.Fatalf("half-retired canceled touchUpdate = %+v active=%v, want [Leave] and inactive", bCancUpd, s.hasActive(1))
	}

	// (c) stepPen also clears stale frozen cancelModsValid when normal pen traffic resumes.
	ti2 := testTouchInfo(2, pointerFlagInContact, 130, touchMaskNone, 0, 10, 20, rect{})
	s.handleTouch(&ti2, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	_, _ = s.popNextTerminalEvent(platform.ModAlt)
	if !s.cancelModsValid {
		t.Fatal("precondition: cancelModsValid must be true")
	}
	pen := testPenInfo(20, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 140)
	_ = s.stepPen(&pen, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 5, y: 5}, scale: 1})
	if s.cancelModsValid {
		t.Fatal("stepPen must clear stale cancelModsValid")
	}

	// (d) Struct size lock: leaving bool fits in the 1 B padding hole after inContact (+0 B).
	ptrSize := unsafe.Sizeof(uintptr(0))
	if got := unsafe.Offsetof(win32PointerEntry{}.buttons) - unsafe.Offsetof(win32PointerEntry{}.typ); got != 4 {
		t.Fatalf("win32PointerEntry typ..buttons span = %d, want 4 (+0 B padding fit)", got)
	}
	wantEntrySize := uintptr(44)
	if ptrSize == 8 {
		wantEntrySize = 72
	}
	if got := unsafe.Sizeof(win32PointerEntry{}); got != wantEntrySize {
		t.Fatalf("sizeof(win32PointerEntry) = %d, want %d (+0 B)", got, wantEntrySize)
	}

	// (e) Half-retired pen (leaving == true) is never reused as a hovering pen session:
	// conflicts force retirement with [Leave] first, and direct hover/down/update reject it.
	var ps win32PointerState
	penDown := testPenInfo(30, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonDown, 200)
	downEvs := drivePen(&ps, &penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	if len(downEvs) != 1 {
		t.Fatalf("pen down = %+v, want 1 event", downEvs)
	}
	oldPID := downEvs[0].PointerID
	penUpOut := testPenInfo(30, 0, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonUp, 210)
	upRes := ps.stepPen(&penUpOut, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 12, y: 22}, scale: 1})
	if upRes.batch.pendingLeaveID != oldPID || len(ps.entries) != 1 || !ps.entries[0].leaving || ps.entries[0].isContact() {
		t.Fatalf("out-of-range penUp must mark leaving: pending=%d entries=%+v", upRes.batch.pendingLeaveID, ps.entries)
	}
	if !ps.hasDownConflict(30, platform.PointerPen) || !ps.hasPenHoverConflict(30) {
		t.Fatal("leaving pen must report both down conflict and hover conflict")
	}
	if _, ok := ps.penStepIndex(30, oldPID, 0); ok {
		t.Fatal("penStepIndex must reject leaving pen")
	}
	penHover := testPenInfo(30, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 220)
	if r := ps.stepPen(&penHover, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 14, y: 24}, scale: 1}); r.batch.n != 0 {
		t.Fatalf("penEnter unexpectedly reused leaving pen: %+v", r.batch)
	}
	if r := ps.stepPen(&penHover, win32PointerInput{msg: wmPointerUpdate, clientPt: point{x: 14, y: 24}, scale: 1}); r.batch.n != 0 {
		t.Fatalf("penUpdate unexpectedly reused leaving pen: %+v", r.batch)
	}
	if r := ps.stepPen(&penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 14, y: 24}, scale: 1}); r.batch.n != 0 {
		t.Fatalf("penDown unexpectedly reused leaving pen: %+v", r.batch)
	}
	// penUpStep even with pointerFlagInRange retires a leaving pen with [Leave].
	if r := ps.stepPen(&penHover, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 14, y: 24}, scale: 1}); r.batch.n != 1 || r.batch.events[0].Phase != platform.PointerLeave || ps.hasActive(30) {
		t.Fatalf("leaving penUp(inRange) = (%+v, active=%v), want [Leave] and removed", r.batch, ps.hasActive(30))
	}

	// Re-seed leaving pen and verify retireConflictingPointer retires it with [Leave] so fresh pen down gets a new PointerID.
	downEvs2 := drivePen(&ps, &penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	oldPID2 := downEvs2[0].PointerID
	_ = ps.stepPen(&penUpOut, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 12, y: 22}, scale: 1})
	retBatch := ps.retireConflictingPointer(30, platform.PointerPen, 0, time.Time{})
	if retBatch.n != 1 || retBatch.events[0].Phase != platform.PointerLeave || retBatch.events[0].PointerID != oldPID2 || ps.hasActive(30) {
		t.Fatalf("retireConflictingPointer on leaving pen = (%+v, active=%v), want [Leave(%d)] and removed", retBatch, ps.hasActive(30), oldPID2)
	}
	downEvs3 := drivePen(&ps, &penDown, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 15, y: 25}, scale: 1})
	if len(downEvs3) != 1 || downEvs3[0].PointerID == oldPID2 {
		t.Fatalf("fresh pen down after leaving retirement = %+v, want new PointerID != %d", downEvs3, oldPID2)
	}

	// (f) hasActiveType ignores leaving entries so a distinct pen arriving while an old
	// pen is half-retired still becomes Primary.
	_ = ps.stepPen(&penUpOut, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 16, y: 26}, scale: 1})
	if ps.hasActiveType(platform.PointerPen) {
		t.Fatal("hasActiveType(PointerPen) must ignore leaving pen entry")
	}
	otherPen := testPenInfo(31, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 240)
	otherEvs := drivePen(&ps, &otherPen, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 30, y: 40}, scale: 1})
	if len(otherEvs) != 1 || !otherEvs[0].Primary {
		t.Fatalf("distinct pen arriving while old pen is leaving = %+v, want Primary=true", otherEvs)
	}
}
