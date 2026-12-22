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

	// Finger 2 down while finger 1 active: non-primary even if OS sets POINTER_FLAG_PRIMARY.
	ti2 := testTouchInfo(11, pointerFlagInContact|pointerFlagPrimary, 1020, touchMaskPressure, 256, 300, 450, rect{})
	b2 := s.handleTouch(&ti2, in(wmPointerDown, point{x: 300, y: 450}))
	e2 := b2.events[0]
	if b2.n != 1 || e2.Primary || e2.PointerID == e1.PointerID || e2.Pressure != 0.25 {
		t.Fatalf("unexpected finger2 down: n=%d %+v", b2.n, e2)
	}

	// Finger 1 lifts: finger 2 stays active, so touchPrimaryActive stays true and finger 3 is still non-primary.
	bu1 := s.handleTouch(&ti1, in(wmPointerUp, point{x: 150, y: 300}))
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

	// Move finger 2 and finger 3 independently.
	bm2 := s.handleTouch(&ti2, in(wmPointerUpdate, point{x: 330, y: 465}))
	if bm2.n != 1 || bm2.events[0].Phase != platform.PointerMove || bm2.events[0].PointerID != e2.PointerID ||
		bm2.events[0].X != 220 || bm2.events[0].Y != 310 {
		t.Fatalf("unexpected finger2 move: %+v", bm2)
	}

	// Lift both remaining fingers to end the touch batch.
	s.handleTouch(&ti2, in(wmPointerUp, point{x: 330, y: 465}))
	s.handleTouch(&ti3, in(wmPointerUp, point{x: 150, y: 300}))

	// New batch: finger 4 becomes primary and double-click counter works across new osID.
	ti4 := testTouchInfo(42, pointerFlagInContact, 1200, touchMaskNone, 0, 150, 300, rect{})
	b4 := s.handleTouch(&ti4, in(wmPointerDown, point{x: 150, y: 300}))
	if b4.n != 1 || !b4.events[0].Primary || b4.events[0].Clicks != 2 {
		t.Fatalf("unexpected new-batch finger4 down: %+v", b4)
	}

	// Duplicate leave after up emits nothing.
	if bl := s.handleTouch(&ti4, in(wmPointerUp, point{x: 150, y: 300})); bl.n != 2 {
		t.Fatalf("finger4 up count = %d, want 2", bl.n)
	}
	if bl := s.handleTouch(&ti4, in(wmPointerLeave, point{})); bl.n != 0 {
		t.Fatalf("duplicate leave emitted %+v", bl)
	}
}

func TestWin32TouchDuplicateOSIDDownCancelsOld(t *testing.T) {
	var s win32PointerState
	ti := testTouchInfo(7, pointerFlagInContact, 100, touchMaskNone, 0, 20, 40, rect{})
	in := win32PointerInput{msg: wmPointerDown, clientPt: point{x: 20, y: 40}, scale: 2, doubleClickMS: 500, slopX: 4, slopY: 4}
	first := s.handleTouch(&ti, in)
	second := s.handleTouch(&ti, in)
	if second.n != 2 || second.events[0].Phase != platform.PointerCancel ||
		second.events[0].PointerID != first.events[0].PointerID ||
		second.events[1].Phase != platform.PointerDown ||
		second.events[1].PointerID == first.events[0].PointerID ||
		!second.events[1].Primary {
		t.Fatalf("expected cancel-then-down with fresh ID, got %+v", second)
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
		t.Fatalf("canceled update = %+v, want cancel + leave", bc)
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
	be := s.handlePen(&enter, in(wmPointerEnter, point{x: 20, y: 40}, 0))
	if be.n != 1 {
		t.Fatalf("pen enter count = %d, want 1", be.n)
	}
	ep := be.events[0]
	if ep.Phase != platform.PointerMove || ep.Type != platform.PointerPen || !ep.Primary ||
		ep.Buttons != 0 || ep.Pressure != 0 || ep.TiltX != -30 || ep.TiltY != 90 || ep.Twist != 45 ||
		ep.X != 10 || ep.Y != 20 || ep.Eraser {
		t.Fatalf("unexpected pen enter: %+v", ep)
	}

	// Pen down with tip + pressure + eraser inverted flag: keeps same PointerID as hover session.
	down := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton,
		penFlagInverted|penFlagEraser, penMaskPressure|penMaskTiltX|penMaskTiltY|penMaskRotation,
		512, 359, 15, -100, pointerChangeFirstButtonDown, 120)
	bd := s.handlePen(&down, in(wmPointerDown, point{x: 24, y: 44}, platform.ModCtrl))
	if bd.n != 1 {
		t.Fatalf("pen down count = %d, want 1", bd.n)
	}
	ed := bd.events[0]
	if ed.Phase != platform.PointerDown || ed.PointerID != ep.PointerID || !ed.Eraser ||
		ed.Button != platform.PointerButtonPrimary || ed.Buttons != platform.PointerButtonsPrimary ||
		ed.Pressure != 0.5 || ed.TiltX != 15 || ed.TiltY != -90 || ed.Twist != 359 || ed.Mods != platform.ModCtrl {
		t.Fatalf("unexpected pen down: %+v", ed)
	}

	// Press barrel button during contact: chorded independent PointerDown(Secondary).
	barrelDown := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton|pointerFlagSecondButton,
		penFlagBarrel, penMaskPressure, 768, 0, 0, 0, pointerChangeSecondButtonDown, 140)
	bbd := s.handlePen(&barrelDown, in(wmPointerUpdate, point{x: 30, y: 50}, 0))
	if bbd.n != 1 || bbd.events[0].Phase != platform.PointerDown ||
		bbd.events[0].Button != platform.PointerButtonSecondary ||
		bbd.events[0].Buttons != platform.PointerButtonsPrimary|platform.PointerButtonsSecondary ||
		bbd.events[0].Pressure != 0.75 {
		t.Fatalf("unexpected barrel down: %+v", bbd)
	}

	// Release barrel button: chorded independent PointerUp(Secondary) with Primary still held.
	barrelUp := testPenInfo(5, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton,
		penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeSecondButtonUp, 160)
	bbu := s.handlePen(&barrelUp, in(wmPointerUpdate, point{x: 32, y: 52}, 0))
	if bbu.n != 1 || bbu.events[0].Phase != platform.PointerUp ||
		bbu.events[0].Button != platform.PointerButtonSecondary ||
		bbu.events[0].Buttons != platform.PointerButtonsPrimary ||
		bbu.events[0].Pressure != 0.5 { // no pressure mask while Primary still held -> 0.5 fallback
		t.Fatalf("unexpected barrel up: %+v", bbu)
	}

	// Lift pen tip while remaining in range: stays alive in hover state (no PointerLeave).
	upInRange := testPenInfo(5, pointerFlagInRange, penFlagNone, penMaskPressure, 500, 0, 0, 0, pointerChangeFirstButtonUp, 180)
	bu := s.handlePen(&upInRange, in(wmPointerUp, point{x: 34, y: 54}, 0))
	if bu.n != 1 || bu.events[0].Phase != platform.PointerUp || bu.events[0].Buttons != 0 || bu.events[0].Pressure != 0 {
		t.Fatalf("unexpected pen up in range: %+v", bu)
	}

	// Hover move still carries same PointerID, zero buttons and zero pressure.
	hover := testPenInfo(5, pointerFlagInRange, penFlagNone, penMaskPressure, 999, 0, 0, 0, pointerChangeNone, 200)
	bh := s.handlePen(&hover, in(wmPointerUpdate, point{x: 40, y: 60}, 0))
	if bh.n != 1 || bh.events[0].Phase != platform.PointerMove || bh.events[0].PointerID != ep.PointerID ||
		bh.events[0].Buttons != 0 || bh.events[0].Pressure != 0 {
		t.Fatalf("unexpected pen hover after up: %+v", bh)
	}

	// Leave removes pen entry and emits PointerLeave.
	bl := s.handlePen(&hover, in(wmPointerLeave, point{x: 40, y: 60}, 0))
	if bl.n != 1 || bl.events[0].Phase != platform.PointerLeave || bl.events[0].PointerID != ep.PointerID ||
		s.hasActive(5) {
		t.Fatalf("unexpected pen leave: %+v active=%v", bl, s.hasActive(5))
	}
}

func TestWin32PenNoPressureFallbackAndCancelOnLeave(t *testing.T) {
	var s win32PointerState
	in := win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 10}, scale: 1, doubleClickMS: 500}
	down := testPenInfo(9, pointerFlagInContact|pointerFlagSecondButton, penFlagBarrel, penMaskNone, 0, 0, 0, 0, pointerChangeSecondButtonDown, 100)
	bd := s.handlePen(&down, in)
	if bd.n != 1 || bd.events[0].Button != platform.PointerButtonSecondary || bd.events[0].Pressure != 0.5 {
		t.Fatalf("unexpected barrel-only down: %+v", bd)
	}
	in.msg = wmPointerLeave
	bl := s.handlePen(&down, in)
	if bl.n != 2 || bl.events[0].Phase != platform.PointerCancel || bl.events[1].Phase != platform.PointerLeave ||
		s.hasActive(9) {
		t.Fatalf("leave while in contact should cancel then leave: %+v", bl)
	}
}

func TestWin32PointerCaptureChangedAndDrainAllReentrancy(t *testing.T) {
	var s win32PointerState
	for osID := uint32(1); osID <= 3; osID++ {
		ti := testTouchInfo(osID, pointerFlagInContact, 100, touchMaskNone, 0, int32(osID*10), 20, rect{})
		s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: int32(osID * 10), y: 20}, scale: 1})
	}
	// Single-point capture changed cancels only osID 2.
	ev, ok := s.cancelByOSID(2, platform.ModAlt, time.Time{})
	if !ok || ev.Phase != platform.PointerCancel || ev.Mods != platform.ModAlt || s.hasActive(2) || len(s.entries) != 2 {
		t.Fatalf("cancelByOSID(2) = (%+v, %v), remaining=%d", ev, ok, len(s.entries))
	}
	if _, ok := s.cancelByOSID(2, 0, time.Time{}); ok {
		t.Fatal("duplicate cancelByOSID(2) should be ignored")
	}

	// Drain all remaining points before invoking any handler so reentrant close/modal calls cannot double-cancel.
	var buf [8]platform.PointerEvent
	drained := s.drainAll(buf[:0], platform.ModCtrl, time.Time{})
	if len(drained) != 2 || len(s.entries) != 0 {
		t.Fatalf("drained=%d remaining=%d, want 2 and 0", len(drained), len(s.entries))
	}
	for _, e := range drained {
		if e.Phase != platform.PointerCancel || e.Buttons != 0 || e.Mods != platform.ModCtrl {
			t.Fatalf("unexpected drained event: %+v", e)
		}
		if again := s.drainAll(nil, 0, time.Time{}); len(again) != 0 {
			t.Fatalf("reentrant drainAll emitted duplicates: %+v", again)
		}
	}

	// Drain more than the 8-element stack buffer to verify slice growth cleanly.
	for osID := uint32(1); osID <= 10; osID++ {
		ti := testTouchInfo(osID, pointerFlagInContact, 200, touchMaskNone, 0, int32(osID), 1, rect{})
		s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: int32(osID), y: 1}, scale: 1})
	}
	pen := testPenInfo(99, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 210)
	s.handlePen(&pen, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 5, y: 5}, scale: 1})

	drained = s.drainAll(buf[:0], 0, time.Time{})
	if len(drained) != 11 {
		t.Fatalf("drained %d events, want 11 (10 touches + 1 hovering pen)", len(drained))
	}
	if drained[10].Type != platform.PointerPen || drained[10].Phase != platform.PointerLeave {
		t.Fatalf("hovering pen drain event = %+v, want PointerLeave", drained[10])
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
	// Pen rotation >= 360 wraps into [0, 359]; pen in-range up clears state without leaving.
	pen := testPenInfo(2, pointerFlagInContact|pointerFlagFirstButton, penFlagNone, penMaskRotation|penMaskTiltX|penMaskTiltY, 0, 725, 45, -45, pointerChangeFirstButtonDown, 120)
	bp := s.handlePen(&pen, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	if bp.n != 1 || bp.events[0].Twist != 5 || bp.events[0].Pressure != 0.5 || bp.events[0].TiltX != 45 || bp.events[0].TiltY != -45 {
		t.Fatalf("unexpected normalized pen down: %+v", bp)
	}
	// Lift pen out of range: emits PointerUp and PointerLeave and removes entry.
	pen.pointerInfo.pointerFlags = 0
	pen.pointerInfo.buttonChangeType = pointerChangeFirstButtonUp
	bu := s.handlePen(&pen, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 10, y: 20}, scale: 1})
	if bu.n != 2 || bu.events[0].Phase != platform.PointerUp || bu.events[1].Phase != platform.PointerLeave || s.hasActive(2) {
		t.Fatalf("unexpected out-of-range pen up: %+v active=%v", bu, s.hasActive(2))
	}
	// Explicit nil info is ignored cleanly.
	if bn := s.handleTouch(nil, win32PointerInput{msg: wmPointerDown}); bn.n != 0 {
		t.Fatalf("nil touch info emitted %+v", bn)
	}
	if bn := s.handlePen(nil, win32PointerInput{msg: wmPointerDown}); bn.n != 0 {
		t.Fatalf("nil pen info emitted %+v", bn)
	}
}

func TestWin32PointerRemainingBranchBoundaries(t *testing.T) {
	var s win32PointerState
	in := func(msg uint32) win32PointerInput {
		return win32PointerInput{msg: msg, clientPt: point{x: 10, y: 20}, scale: 1}
	}

	// Touch up with POINTER_FLAG_CANCELED and active touch leave without prior up both cancel then leave.
	ti := testTouchInfo(1, pointerFlagInContact, 100, touchMaskNone, 0, 10, 20, rect{})
	s.handleTouch(&ti, in(wmPointerDown))
	ti.pointerInfo.pointerFlags |= pointerFlagCanceled
	if bc := s.handleTouch(&ti, in(wmPointerUp)); bc.n != 2 || bc.events[0].Phase != platform.PointerCancel || bc.events[1].Phase != platform.PointerLeave {
		t.Fatalf("canceled touch up = %+v, want cancel + leave", bc)
	}
	ti.pointerInfo.pointerFlags = pointerFlagInContact
	s.handleTouch(&ti, in(wmPointerDown))
	if bl := s.handleTouch(&ti, in(wmPointerLeave)); bl.n != 2 || bl.events[0].Phase != platform.PointerCancel || bl.events[1].Phase != platform.PointerLeave {
		t.Fatalf("active touch leave = %+v, want cancel + leave", bl)
	}

	// PointerID wrap skips IDs still in use.
	s.nextID = math.MaxInt
	ti1 := testTouchInfo(10, pointerFlagInContact, 100, touchMaskNone, 0, 1, 1, rect{})
	b1 := s.handleTouch(&ti1, in(wmPointerDown))
	s.nextID = math.MaxInt
	ti2 := testTouchInfo(11, pointerFlagInContact, 101, touchMaskNone, 0, 2, 2, rect{})
	b2 := s.handleTouch(&ti2, in(wmPointerDown))
	if b1.events[0].PointerID != 1 || b2.events[0].PointerID != 2 {
		t.Fatalf("wrap collision skip = (%d, %d), want (1, 2)", b1.events[0].PointerID, b2.events[0].PointerID)
	}

	// Pen duplicate in-contact down cancels old contact and starts fresh ID; no changeType derives button from flags.
	pen := testPenInfo(20, pointerFlagInContact|pointerFlagSecondButton, penFlagBarrel, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 200)
	bp1 := s.handlePen(&pen, in(wmPointerDown))
	bp2 := s.handlePen(&pen, in(wmPointerDown))
	if bp1.n != 1 || bp1.events[0].Button != platform.PointerButtonSecondary ||
		bp2.n != 2 || bp2.events[0].Phase != platform.PointerCancel || bp2.events[1].Phase != platform.PointerDown ||
		bp2.events[1].PointerID == bp1.events[0].PointerID {
		t.Fatalf("pen duplicate down = (%+v, %+v)", bp1, bp2)
	}

	// Capture changed on a hovering pen emits PointerLeave rather than PointerCancel.
	penHover := testPenInfo(21, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 210)
	s.handlePen(&penHover, in(wmPointerEnter))
	if ev, ok := s.cancelByOSID(21, 0, time.Time{}); !ok || ev.Phase != platform.PointerLeave {
		t.Fatalf("hovering pen capture changed = (%+v, %v), want PointerLeave", ev, ok)
	}

	// Out-of-range pen up with both buttons held releases chorded buttons cleanly before leaving.
	penChord := testPenInfo(22, pointerFlagInRange|pointerFlagInContact|pointerFlagFirstButton|pointerFlagSecondButton, penFlagBarrel, penMaskNone, 0, 0, 0, 0, pointerChangeFirstButtonDown, 220)
	s.handlePen(&penChord, in(wmPointerDown))
	penChord.pointerInfo.pointerFlags = 0
	penChord.pointerInfo.buttonChangeType = pointerChangeSecondButtonUp
	bu := s.handlePen(&penChord, in(wmPointerUp))
	if bu.n != 3 || bu.events[0].Phase != platform.PointerUp || bu.events[0].Button != platform.PointerButtonSecondary ||
		bu.events[1].Phase != platform.PointerUp || bu.events[1].Button != platform.PointerButtonPrimary ||
		bu.events[2].Phase != platform.PointerLeave {
		t.Fatalf("chorded pen up out-of-range = %+v, want Secondary Up + Primary Up + Leave", bu)
	}
}
