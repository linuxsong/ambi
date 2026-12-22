//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestWheelFrame(t *testing.T) {
	for _, source := range []uintptr{0, 2, 3, 99} {
		s := inputSeat{version: 9}
		s.pointerEvent(6, []uintptr{source})
		s.pointerEvent(4, []uintptr{1, 0, 2560})
		s.pointerEvent(4, []uintptr{1, 1, 1280})
		s.pointerEvent(8, []uintptr{0, 1})
		s.pointerEvent(8, []uintptr{1, 2})
		s.pointerEvent(9, []uintptr{0, 30})
		e, end := s.scroll.finish()
		if e.DY != 10 || e.DX != 80 || e.Precise || end || e.Phase != platform.ScrollNoPhase {
			t.Errorf("source %d frame = %+v, end %v", source, e, end)
		}
	}
	s := inputSeat{version: 5}
	s.pointerEvent(4, []uintptr{1, 1, 128})
	s.pointerEvent(4, []uintptr{2, 1, 320})
	e, _ := s.scroll.finish()
	if e.DX != 1.75 || e.Precise {
		t.Fatalf("legacy axis = %+v", e)
	}
}

func TestFingerFrame(t *testing.T) {
	s := inputSeat{version: 9}
	s.pointerEvent(4, []uintptr{1, 0, 512})
	s.pointerEvent(6, []uintptr{1})
	s.pointerEvent(4, []uintptr{1, 1, 128})
	s.pointerEvent(9, []uintptr{0, 120})
	e, end := s.scroll.finish()
	if e.DY != 2 || e.DX != .5 || !e.Precise || e.Phase != platform.ScrollBegin || end {
		t.Fatalf("begin = %+v, end %v", e, end)
	}
	s.pointerEvent(6, []uintptr{1})
	s.pointerEvent(7, []uintptr{2, 1})
	s.pointerEvent(4, []uintptr{2, 0, 768})
	e, end = s.scroll.finish()
	if e.DX != 0 || e.DY != 3 || e.Phase != platform.ScrollUpdate || end {
		t.Fatalf("update = %+v, end %v", e, end)
	}
	s.pointerEvent(7, []uintptr{3, 0})
	_, end = s.scroll.finish()
	if !end {
		t.Fatal("final stop did not end gesture")
	}
	if _, end = s.scroll.finish(); end {
		t.Fatal("extra end event")
	}
	s.pointerEvent(6, []uintptr{1})
	s.pointerEvent(4, []uintptr{5, 0, 256})
	e, _ = s.scroll.finish()
	if e.Phase != platform.ScrollBegin {
		t.Fatalf("next phase = %v", e.Phase)
	}
}

type inputRecorder struct {
	platform.Handler
	pointers []platform.PointerEvent
	scrolls  []platform.ScrollEvent
	keys     []platform.KeyEvent
	text     []string
	focus    []bool
}

func (r *inputRecorder) WindowRegionAt(x, y float32) platform.WindowRegion {
	return platform.WindowRegionMove
}
func (r *inputRecorder) Pointer(e platform.PointerEvent) { r.pointers = append(r.pointers, e) }
func (r *inputRecorder) Scroll(e platform.ScrollEvent)   { r.scrolls = append(r.scrolls, e) }
func (r *inputRecorder) Key(e platform.KeyEvent) bool    { r.keys = append(r.keys, e); return false }
func (r *inputRecorder) Text(s string)                   { r.text = append(r.text, s) }
func (r *inputRecorder) FocusChanged(v bool)             { r.focus = append(r.focus, v) }

func TestWheelAfterKeyboardWindowClosed(t *testing.T) {
	old, next := &inputRecorder{}, &inputRecorder{}
	a, b := &window{handler: old}, &window{handler: next}
	i := &input{p: &Platform{windows: map[uintptr]*window{1: a, 2: b}}}
	s := &inputSeat{input: i, version: 9, focused: a, mods: platform.ModCtrl | platform.ModShift}
	other := &inputSeat{input: i, focused: b, mods: platform.ModAlt}
	i.seats = map[uint32]*inputSeat{1: s, 2: other}
	a.closed = true
	i.windowClosed(a)
	s.pointerEvent(0, []uintptr{1, 2, 0, 0})
	s.pointerEvent(4, []uintptr{2, 0, 256})
	s.pointerEvent(5, nil)
	if len(next.scrolls) != 1 || next.scrolls[0].Mods != 0 {
		t.Fatalf("wheel inherited closed window modifiers: %+v", next.scrolls)
	}
	if len(old.focus) != 0 || other.focused != b || other.mods != platform.ModAlt {
		t.Fatalf("close notified the old window or disturbed another seat: focus=%v mods=%v", old.focus, other.mods)
	}
}

func TestPointerSeatSerialAndFrames(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h, current: wlConfigureState{csd: true}}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := inputSeat{input: &input{p: p}, version: 9, proxy: 7}
	const high = uintptr(0xfeedbeef) << 32 // high bits of a 32-bit wl_argument are unspecified
	s.pointerEvent(0, []uintptr{1, 5, 32 * 256, 8 * 256})
	s.pointerEvent(3, []uintptr{12, 97, high | 0x110, high | 1})
	s.pointerEvent(3, []uintptr{13, 98, 0x110, 0})
	s.pointerEvent(3, []uintptr{14, 105, 0x110, 1})
	if w.pressSeat != s.proxy || w.pressSerial != 14 {
		t.Fatalf("caption press = seat %d, serial %d", w.pressSeat, w.pressSerial)
	}
	if len(h.pointers) != 4 || h.pointers[0].Phase != platform.PointerMove || h.pointers[0].Button != platform.PointerButtonNone || h.pointers[0].X != 32 || h.pointers[0].Y != 8 || h.pointers[3].Clicks != 2 {
		t.Fatalf("pointers = %+v", h.pointers)
	}
	other := inputSeat{input: s.input, version: 9, proxy: 8}
	other.pointerEvent(0, []uintptr{16, 5, 128 * 256, 8 * 256})
	other.pointerEvent(3, []uintptr{17, 106, 0x111, 1})
	other.pointerEvent(1, []uintptr{18, 5})
	if len(h.pointers) != 4 || w.pressSeat != s.proxy || w.pressSerial != 14 {
		t.Fatal("another seat interrupted the caption gesture")
	}
	s.pointerEvent(6, []uintptr{high | 1})
	s.pointerEvent(4, []uintptr{106, high, 256})
	s.pointerEvent(5, nil)
	if len(h.scrolls) != 1 || !h.scrolls[0].Precise || h.scrolls[0].Phase != platform.ScrollBegin || h.scrolls[0].DY != 1 {
		t.Fatalf("scrolls = %+v", h.scrolls)
	}
	s.pointerEvent(1, []uintptr{15, 5})
	if w.pressSeat != 0 || h.pointers[4].Phase != platform.PointerCancel || h.pointers[4].Button != platform.PointerButtonNone || h.pointers[5].Phase != platform.PointerLeave || h.scrolls[1].Phase != platform.ScrollEnd {
		t.Fatal("lost pointer did not end the caption grab and gesture")
	}
}

func TestFingerScrollEndsOnceUnderGrab(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		otherSeat, stopFirst bool
	}{
		{name: "touch"},
		{name: "axis stop before leave", stopFirst: true},
		{name: "another seat's caption", otherSeat: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &inputRecorder{}
			w := &window{handler: h}
			touch := &window{handler: &inputRecorder{}}
			p := &Platform{windows: map[uintptr]*window{5: w, 6: touch}}
			s := &inputSeat{input: &input{p: p}, version: 9, pointed: w, xPos: 12, yPos: 34, mods: platform.ModShift}
			s.pointerEvent(6, []uintptr{1}) // finger
			s.pointerEvent(4, []uintptr{100, 0, 256})
			s.pointerEvent(5, nil)
			if tc.otherSeat {
				s.captionGrabs = map[*window]*inputSeat{w: {input: s.input}}
			} else {
				s.touchEvent(0, []uintptr{43, 101, 6, 7, 0, 0})
			}
			stop := func() {
				s.pointerEvent(7, []uintptr{102, 0})
				s.pointerEvent(5, nil)
			}
			if tc.stopFirst {
				stop()
			}
			s.pointerEvent(1, []uintptr{44, 5})
			stop() // A late stop or a second leave must not send a second end.
			s.pointerLeave()
			if len(h.pointers) != 0 || (s.directGrab == nil && s.captionGrabs[w] == nil) {
				t.Fatalf("pointer leave interfered with grab: %+v", h.pointers)
			}
			if len(h.scrolls) != 2 || h.scrolls[0].Phase != platform.ScrollBegin || h.scrolls[1].Phase != platform.ScrollEnd {
				t.Fatalf("scrolls = %+v, want one begin and one end", h.scrolls)
			}
			if e := h.scrolls[1]; !e.Precise || e.X != 12 || e.Y != 34 || e.Mods != platform.ModShift || e.DX != 0 || e.DY != 0 {
				t.Fatalf("end = %+v", e)
			}
		})
	}
}

func TestPointerCapabilityRevocationCancelsPressedButtons(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{client: &client{destroyProxy: func(uintptr) {}}}
	s := &inputSeat{input: &input{p: p}, pointer: 1, pointed: w}
	s.pointerEvent(3, []uintptr{1, 1, 0x110, 1})
	s.pointerEvent(3, []uintptr{2, 2, 0x111, 1})
	s.pointerEvent(3, []uintptr{3, 3, 0x111, 0})
	s.pointerEvent(3, []uintptr{4, 4, 0x112, 1})
	s.capabilities(0)
	s.capabilities(0)
	if s.pressedButtons != 0 || s.pointed != nil || s.pointer != 0 {
		t.Fatal("lost pointer retained press or focus")
	}
	got := h.pointers[4:]
	if len(got) != 2 || got[0].Phase != platform.PointerCancel || got[0].Button != platform.PointerButtonNone ||
		got[0].Buttons != 0 || !got[0].Primary || got[1].Phase != platform.PointerLeave {
		t.Fatalf("capability loss delivered %+v, want 1 whole-stream PointerCancel + PointerLeave", got)
	}
}

type windowRegionRecorder struct {
	inputRecorder
	region platform.WindowRegion
}

func (r *windowRegionRecorder) WindowRegionAt(_, _ float32) platform.WindowRegion { return r.region }

func TestCaptionResizeUsesPressAndConsumesRelease(t *testing.T) {
	h := &windowRegionRecorder{}
	var requests [][3]uintptr
	p := &Platform{client: &client{
		version: func(uintptr) uint32 { return 6 },
		marshal: func(proxy uintptr, op uint32, _ *wlInterface, _ uint32, _ uint32, args *uintptr) uintptr {
			if proxy != 15 || op != 6 {
				t.Fatalf("unexpected request %d on %d", op, proxy)
			}
			v := unsafe.Slice(args, 3)
			requests = append(requests, [3]uintptr{v[0], v[1], v[2]})
			return 0
		},
	}}
	w := &window{p: p, top: 15, handler: h, width: 100, height: 80, current: wlConfigureState{csd: true}, options: platform.WindowOptions{Resizable: true}}
	s := &inputSeat{input: &input{p: p}, pointed: w, proxy: 7}
	for _, tc := range []struct {
		x, y   float32
		edge   uintptr
		region platform.WindowRegion
	}{
		{50, 0, 1, platform.WindowRegionMove},
		{0, 0, 5, platform.WindowRegionMove},
		{99, 1, 9, platform.WindowRegionMove},
		{0, 40, 4, platform.WindowRegionClient},
		{99, 40, 8, platform.WindowRegionClient},
		{0, 79, 6, platform.WindowRegionClient},
		{99, 79, 10, platform.WindowRegionClient},
		{50, 79, 2, platform.WindowRegionClient},
	} {
		h.region = tc.region
		s.xPos, s.yPos = tc.x, tc.y
		s.pointerEvent(3, []uintptr{123, 5, 0x110, 1})
		s.pointerEvent(3, []uintptr{124, 6, 0x110, 0})
		if len(requests) != 1 || requests[0] != [3]uintptr{7, 123, tc.edge} || len(h.pointers) != 0 || w.pressSeat != 0 {
			t.Fatalf("edge %d: requests %v, pointers %+v, seat %d", tc.edge, requests, h.pointers, w.pressSeat)
		}
		requests = nil
	}
	// The close button still owns a click at the top-right corner.
	h.region = platform.WindowRegionClose
	s.xPos, s.yPos = 99, 1
	s.pointerEvent(3, []uintptr{125, 7, 0x110, 1})
	s.pointerEvent(3, []uintptr{126, 8, 0x110, 0})
	if len(requests) != 0 || len(h.pointers) != 2 {
		t.Fatalf("button: requests %v, pointers %+v", requests, h.pointers)
	}
	h.region = platform.WindowRegionClient
	for _, tt := range []struct {
		name                             string
		resizable, maximized, fullscreen bool
	}{
		{"fixed size", false, false, false},
		{"maximized", true, true, false},
		{"fullscreen", true, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w.options.Resizable, w.current.maximized, w.current.fullscreen = tt.resizable, tt.maximized, tt.fullscreen
			h.pointers = nil
			s.pointerEvent(3, []uintptr{127, 9, 0x110, 1})
			s.pointerEvent(3, []uintptr{128, 10, 0x110, 0})
			if len(requests) != 0 || len(h.pointers) != 2 {
				t.Fatalf("edge: requests %v, pointers %+v", requests, h.pointers)
			}
		})
	}
}

func TestTitleBarGestureActions(t *testing.T) {
	var requests []uint32
	p := &Platform{client: &client{
		version: func(uintptr) uint32 { return 6 },
		marshal: func(proxy uintptr, op uint32, _ *wlInterface, _ uint32, _ uint32, args *uintptr) uintptr {
			if proxy != 15 {
				t.Fatalf("request %d on unexpected proxy %d", op, proxy)
			}
			if op == 4 && !slices.Equal(unsafe.Slice(args, 4), []uintptr{7, 123, 10, 15}) {
				t.Fatalf("window menu arguments = %v", unsafe.Slice(args, 4))
			}
			requests = append(requests, op)
			return 0
		},
	}}
	w := &window{p: p, top: 15, initialSent: true, current: wlConfigureState{csd: true}, options: platform.WindowOptions{Resizable: true}, pressSeat: 7, pressSerial: 123}
	for _, tt := range []struct {
		name     string
		settings linuxdesktop.TitleBarSettings
		gesture  platform.TitleBarGesture
		want     []uint32
	}{
		{"default double-click", linuxdesktop.TitleBarSettings{}, platform.TitleBarDoubleClick, []uint32{9}},
		{"default middle-click", linuxdesktop.TitleBarSettings{}, platform.TitleBarMiddleClick, nil},
		{"default right-click", linuxdesktop.TitleBarSettings{}, platform.TitleBarSecondaryClick, []uint32{4}},
		{"minimize override", linuxdesktop.TitleBarSettings{DoubleClick: linuxdesktop.TitleBarActionMinimize}, platform.TitleBarDoubleClick, []uint32{13}},
		{"none override", linuxdesktop.TitleBarSettings{DoubleClick: linuxdesktop.TitleBarActionNone}, platform.TitleBarDoubleClick, nil},
		{"menu override", linuxdesktop.TitleBarSettings{MiddleClick: linuxdesktop.TitleBarActionMenu}, platform.TitleBarMiddleClick, []uint32{4}},
		{"unsupported lower", linuxdesktop.TitleBarSettings{RightClick: linuxdesktop.TitleBarActionLower}, platform.TitleBarSecondaryClick, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p.settings.TitleBar = tt.settings
			requests = nil
			w.TitleBarGesture(tt.gesture, 10, 15)
			if !slices.Equal(requests, tt.want) {
				t.Fatalf("requests = %v, want %v", requests, tt.want)
			}
		})
	}
}

func TestWaylandDynamicDoubleClickIntervalPointerAndDirectDevice(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h, current: wlConfigureState{csd: false}}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := inputSeat{input: &input{p: p}, version: 9, proxy: 7}

	// Default 500ms groups 450ms apart, resets > 500ms.
	s.pointerEvent(0, []uintptr{1, 5, 20 * 256, 20 * 256})
	s.pointerEvent(3, []uintptr{1, 1000, 0x110, 1})
	s.pointerEvent(3, []uintptr{2, 1005, 0x110, 0})
	s.pointerEvent(3, []uintptr{3, 1450, 0x110, 1})
	s.pointerEvent(3, []uintptr{4, 1455, 0x110, 0})
	// pointers[0] is PointerEnter, [1..2] are the first press/release, and [3] is the second press.
	if len(h.pointers) < 4 || h.pointers[3].Clicks != 2 {
		t.Fatalf("default 500ms pointer double click = %+v", h.pointers)
	}

	// Dynamic tightening to 200ms drops a 300ms second press back to 1 on both wl_pointer and direct device.
	h.pointers = nil
	p.settings.DoubleClickInterval = 200 * time.Millisecond
	s.pointerEvent(3, []uintptr{5, 2000, 0x110, 1})
	s.pointerEvent(3, []uintptr{6, 2005, 0x110, 0})
	s.pointerEvent(3, []uintptr{7, 2300, 0x110, 1})
	if len(h.pointers) < 3 || h.pointers[2].Clicks != 1 {
		t.Fatalf("200ms dynamic pointer interval clicks = %+v, want 1", h.pointers)
	}
	s.pointerEvent(3, []uintptr{8, 2305, 0x110, 0})
	if s.pressedButtons != 0 {
		t.Fatalf("primary release left pressedButtons=%v, want 0", s.pressedButtons)
	}

	dp := &directPointer{window: w, x: 20, y: 20}
	s.directGrab = nil
	s.directDown(dp, 10, 3000)
	s.directGrab = nil
	s.directDown(dp, 11, 3150) // <= 200ms -> click 2
	if dp.clicks != 2 {
		t.Fatalf("direct device fast interval clicks = %d, want 2", dp.clicks)
	}
	s.directGrab = nil
	s.directDown(dp, 12, 3450) // > 200ms -> resets to 1
	if dp.clicks != 1 {
		t.Fatalf("direct device slow interval clicks = %d, want 1", dp.clicks)
	}
}

func TestWaylandButtonMappingAndChordButtonsMask(t *testing.T) {
	cases := []struct {
		code uint32
		want platform.PointerButton
		ok   bool
	}{
		{0x110, platform.PointerButtonPrimary, true},
		{0x111, platform.PointerButtonSecondary, true},
		{0x112, platform.PointerButtonMiddle, true},
		{0x113, platform.PointerButtonBack, true},
		{0x114, platform.PointerButtonForward, true},
		{0x10f, platform.PointerButtonNone, false},
		{0x115, platform.PointerButtonNone, false},
	}
	for _, tc := range cases {
		got, ok := waylandPointerButton(tc.code)
		if ok != tc.ok || got != tc.want {
			t.Errorf("waylandPointerButton(%#x) = (%v, %v), want (%v, %v)", tc.code, got, ok, tc.want, tc.ok)
		}
	}

	h := &inputRecorder{}
	w := &window{handler: h}
	p := &Platform{windows: map[uintptr]*window{5: w}}
	s := &inputSeat{input: &input{p: p}, pointer: 1, pointed: w}

	s.pointerEvent(3, []uintptr{1, 10, 0x110, 1}) // primary down
	s.pointerEvent(3, []uintptr{2, 20, 0x113, 1}) // back down (chord)
	s.motion(30*256, 40*256, time.Time{})
	s.pointerEvent(3, []uintptr{3, 30, 0x113, 0}) // back up
	s.pointerEvent(3, []uintptr{4, 40, 0x110, 0}) // primary up

	if len(h.pointers) != 5 {
		t.Fatalf("events = %+v, want 5", h.pointers)
	}
	want := []struct {
		phase   platform.PointerPhase
		button  platform.PointerButton
		buttons platform.PointerButtons
	}{
		{platform.PointerDown, platform.PointerButtonPrimary, platform.PointerButtonsPrimary},
		{platform.PointerDown, platform.PointerButtonBack, platform.PointerButtonsPrimary | platform.PointerButtonsBack},
		{platform.PointerMove, platform.PointerButtonNone, platform.PointerButtonsPrimary | platform.PointerButtonsBack},
		{platform.PointerUp, platform.PointerButtonBack, platform.PointerButtonsPrimary},
		{platform.PointerUp, platform.PointerButtonPrimary, 0},
	}
	for i, w := range want {
		g := h.pointers[i]
		if g.Phase != w.phase || g.Button != w.button || g.Buttons != w.buttons || !g.Primary || g.PointerID != 0 {
			t.Errorf("event[%d] = %+v, want phase=%v btn=%v held=%#x", i, g, w.phase, w.button, w.buttons)
		}
	}
}

func TestWaylandSharedPointerIDPerButtonClicksAndCaptionGrabCleanup(t *testing.T) {
	h := &inputRecorder{}
	w := &window{handler: h}
	in := &input{p: &Platform{windows: map[uintptr]*window{5: w}}}
	s1 := &inputSeat{input: in, proxy: 1, pointer: 1, pointed: w}
	s2 := &inputSeat{input: in, proxy: 2, pointer: 2, pointed: w}

	// Pointer IDs must be unique across seats sharing one connection.
	id1 := s1.allocPointerID()
	id2 := s2.allocPointerID()
	if id1 == id2 || id1 <= 0 || id2 <= 0 {
		t.Fatalf("seat pointer IDs collided or non-positive: id1=%d id2=%d", id1, id2)
	}

	// Chorded side button must not overwrite primary's click count on release.
	s1.pointerEvent(3, []uintptr{1, 10, 0x110, 1})  // primary down (1)
	s1.pointerEvent(3, []uintptr{2, 20, 0x110, 0})  // primary up (1)
	s1.pointerEvent(3, []uintptr{3, 100, 0x110, 1}) // primary down (2)
	s1.pointerEvent(3, []uintptr{4, 120, 0x113, 1}) // back down (1)
	s1.pointerEvent(3, []uintptr{5, 130, 0x113, 0}) // back up (1)
	s1.pointerEvent(3, []uintptr{6, 140, 0x110, 0}) // primary up (must still be 2)
	if len(h.pointers) != 6 || h.pointers[5].Button != platform.PointerButtonPrimary || h.pointers[5].Clicks != 2 {
		t.Fatalf("chorded primary up clicks = %+v, want Clicks=2", h.pointers)
	}

	// Concurrent directGrab: releasing primary clears captionGrabs[w] and calls pointerChrome.
	h.pointers = nil
	w.current.csd = true
	s1.pointerEvent(3, []uintptr{10, 200, 0x110, 1})
	if s1.pressedButtons != platform.PointerButtonsPrimary || len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerDown {
		t.Fatalf("primary down not delivered: pressed=%#x ptrs=%+v", s1.pressedButtons, h.pointers)
	}
	s1.captionGrabs = map[*window]*inputSeat{w: s1}
	w.pressSeat = s1.proxy
	s1.directGrab = &s1.touchPoint
	s1.pointerEvent(3, []uintptr{11, 210, 0x110, 0})
	if s1.captionGrabs[w] != nil || w.pressSeat != 0 || s1.pressedButtons != 0 ||
		len(h.pointers) != 2 || h.pointers[1].Phase != platform.PointerUp ||
		h.pointers[1].Button != platform.PointerButtonPrimary || h.pointers[1].Buttons != 0 {
		t.Fatalf("directGrab primary release grab=%v pressSeat=%d pressed=%#x ptrs=%+v",
			s1.captionGrabs[w], w.pressSeat, s1.pressedButtons, h.pointers)
	}
	s1.directGrab = nil

	// Concurrent directGrab on pointerLeave clears captionGrabs[w] and pressSeat before emitting cancel.
	s1.pointerEvent(3, []uintptr{20, 300, 0x110, 1})
	s1.captionGrabs[w] = s1
	w.pressSeat = s1.proxy
	s1.directGrab = &s1.touchPoint
	h.pointers = nil
	s1.pointerLeave()
	if s1.captionGrabs[w] != nil || w.pressSeat != 0 || len(h.pointers) != 1 ||
		h.pointers[0].Phase != platform.PointerCancel || h.pointers[0].Button != platform.PointerButtonNone {
		t.Fatalf("directGrab pointerLeave grab=%v pressSeat=%d ptrs=%+v", s1.captionGrabs[w], w.pressSeat, h.pointers)
	}
}

type motionOrderRecorder struct {
	platform.Handler
	events     []string
	pointers   []platform.PointerEvent
	scrolls    []platform.ScrollEvent
	keys       []platform.KeyEvent
	closed     int
	visibility []bool
	region     platform.WindowRegion
}

func pointerPhaseName(p platform.PointerPhase) string {
	switch p {
	case platform.PointerMove:
		return "move"
	case platform.PointerDown:
		return "down"
	case platform.PointerUp:
		return "up"
	case platform.PointerLeave:
		return "leave"
	case platform.PointerCancel:
		return "cancel"
	default:
		return "unknown"
	}
}

func scrollPhaseName(p platform.ScrollPhase) string {
	switch p {
	case platform.ScrollNoPhase:
		return "none"
	case platform.ScrollBegin:
		return "begin"
	case platform.ScrollUpdate:
		return "update"
	case platform.ScrollEnd:
		return "end"
	case platform.ScrollMomentum:
		return "momentum"
	case platform.ScrollMomentumEnd:
		return "momentum_end"
	default:
		return "unknown"
	}
}

func (r *motionOrderRecorder) WindowRegionAt(_, _ float32) platform.WindowRegion { return r.region }
func (r *motionOrderRecorder) Pointer(e platform.PointerEvent) {
	r.pointers = append(r.pointers, e)
	r.events = append(r.events, "pointer:"+pointerPhaseName(e.Phase))
}
func (r *motionOrderRecorder) Scroll(e platform.ScrollEvent) {
	r.scrolls = append(r.scrolls, e)
	r.events = append(r.events, "scroll:"+scrollPhaseName(e.Phase))
}
func (r *motionOrderRecorder) Key(e platform.KeyEvent) bool {
	r.keys = append(r.keys, e)
	r.events = append(r.events, "key:"+e.Key)
	return false
}
func (r *motionOrderRecorder) Closed() {
	r.closed++
	r.events = append(r.events, "closed")
}
func (r *motionOrderRecorder) VisibilityChanged(v bool) {
	r.visibility = append(r.visibility, v)
	if v {
		r.events = append(r.events, "visible")
	} else {
		r.events = append(r.events, "hidden")
	}
}
func (*motionOrderRecorder) FocusChanged(bool) {}

func newMotionTestHarness(version uint32) (*Platform, *window, *motionOrderRecorder, *inputSeat, *[][2]uintptr) {
	var cursorReqs [][2]uintptr
	p := &Platform{
		windows: make(map[uintptr]*window),
		wake:    [2]int{-1, -1},
		client: &client{
			version:      func(uintptr) uint32 { return 1 },
			destroyProxy: func(uintptr) {},
			marshal: func(proxy uintptr, op uint32, _ *wlInterface, _, _ uint32, args *uintptr) uintptr {
				if proxy == 17 && op == 1 {
					cursorReqs = append(cursorReqs, *(*[2]uintptr)(unsafe.Pointer(args)))
				}
				return 0
			},
		},
	}
	in := &input{p: p, seats: make(map[uint32]*inputSeat)}
	p.input = in
	h := &motionOrderRecorder{region: platform.WindowRegionClient}
	w := &window{p: p, handler: h, surface: 5, width: 100, height: 80, current: wlConfigureState{csd: true}, options: platform.WindowOptions{Resizable: true}}
	p.windows[w.surface] = w
	s := &inputSeat{input: in, proxy: 7, pointer: 3, version: version}
	s.cursorDevice = 17
	in.seats[1] = s
	return p, w, h, s, &cursorReqs
}

func TestPointerMotionCoalescingFrameAndBatch(t *testing.T) {
	t.Run("v5_same_frame_coalesces_position_and_time", func(t *testing.T) {
		_, w, h, s, cursorReqs := newMotionTestHarness(9)
		base := time.Unix(100, 0)
		s.pointerEvent(0, []uintptr{42, w.surface, 10 * 256, 10 * 256})
		if len(h.pointers) != 1 || h.pointers[0].X != 10 || h.pointers[0].Y != 10 || len(*cursorReqs) != 1 {
			t.Fatalf("enter did not position and apply cursor immediately: ptrs=%+v cursors=%v", h.pointers, *cursorReqs)
		}
		h.pointers = nil
		*cursorReqs = nil

		s.motion(20*256, 25*256, base.Add(1*time.Millisecond))
		s.motion(99*256, 79*256, base.Add(2*time.Millisecond))
		s.motion(30*256, 40*256, base.Add(3*time.Millisecond))
		if len(h.pointers) != 0 || len(*cursorReqs) != 0 || s.xPos != 10 || s.yPos != 10 {
			t.Fatalf("v5 motions flushed before frame: ptrs=%+v cursors=%v pos=(%v,%v)", h.pointers, *cursorReqs, s.xPos, s.yPos)
		}

		// Frame with no scroll flushes the coalesced move and applies cursor once.
		w.cursor = platform.CursorText
		s.pointerEvent(5, nil)
		if len(h.pointers) != 1 || h.pointers[0].X != 30 || h.pointers[0].Y != 40 || !h.pointers[0].Time.Equal(base.Add(3*time.Millisecond)) {
			t.Fatalf("frame flushed = %+v, want single move (30,40) at +3ms", h.pointers)
		}
		if len(*cursorReqs) != 1 || (*cursorReqs)[0] != [2]uintptr{42, uintptr(shapeText)} {
			t.Fatalf("cursor requests = %v, want single shapeText", *cursorReqs)
		}
	})

	for _, mode := range []string{"single", "bulk"} {
		t.Run("v5_multi_frame_dispatch_batch_"+mode, func(t *testing.T) {
			p, w, h, s, cursorReqs := newMotionTestHarness(9)
			base := time.Unix(200, 0)
			s.pointerEvent(0, []uintptr{10, w.surface, 1 * 256, 1 * 256})
			h.pointers = nil
			*cursorReqs = nil

			steps := []struct {
				x, y uintptr
				at   time.Time
			}{
				{10 * 256, 11 * 256, base.Add(1 * time.Millisecond)},
				{99 * 256, 79 * 256, base.Add(2 * time.Millisecond)},
				{50 * 256, 60 * 256, base.Add(3 * time.Millisecond)},
				{70 * 256, 80 * 256, base.Add(4 * time.Millisecond)},
			}
			idx := 0
			emit := func() bool {
				stepIdx := idx / 2
				if stepIdx >= len(steps) {
					return false
				}
				if idx%2 == 0 {
					st := steps[stepIdx]
					s.motion(st.x, st.y, st.at)
				} else {
					s.pointerEvent(5, nil)
				}
				idx++
				return true
			}
			if mode == "single" {
				p.dispatchSingle = func(_, _ uintptr) int32 {
					if emit() {
						return 1
					}
					return 0
				}
			} else {
				p.client.dispatchPending = func(uintptr) int32 {
					for emit() {
					}
					return int32(idx)
				}
			}
			if !p.dispatchBatch(0) {
				t.Fatal("dispatchBatch failed")
			}
			if p.input.dispatching {
				t.Fatal("dispatching flag stayed true after dispatchBatch")
			}
			if len(h.pointers) != 1 || h.pointers[0].X != 70 || h.pointers[0].Y != 80 || !h.pointers[0].Time.Equal(base.Add(4*time.Millisecond)) {
				t.Fatalf("batch pointers = %+v, want single (70,80) at +4ms", h.pointers)
			}
			if len(*cursorReqs) != 1 || (*cursorReqs)[0] != [2]uintptr{10, uintptr(shapeDefault)} {
				t.Fatalf("cursor requests = %v, want single final shapeDefault (enter was resize edge, intermediate was resize edge)", *cursorReqs)
			}
		})
	}

	t.Run("v4_non_batch_immediate_and_batch_coalesces", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(4)
		s.pointerEvent(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})
		h.pointers = nil

		s.pointerEvent(2, []uintptr{1, 10 * 256, 10 * 256})
		s.pointerEvent(2, []uintptr{2, 20 * 256, 20 * 256})
		if len(h.pointers) != 2 || h.pointers[0].X != 10 || h.pointers[1].X != 20 {
			t.Fatalf("v4 non-batch pointers = %+v, want immediate delivery of both", h.pointers)
		}

		h.pointers = nil
		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				s.pointerEvent(2, []uintptr{3, 30 * 256, 30 * 256})
				s.pointerEvent(2, []uintptr{4, 40 * 256, 40 * 256})
				s.pointerEvent(2, []uintptr{5, 50 * 256, 55 * 256})
			}
			return 3
		}
		if !p.dispatchBatch(0) {
			t.Fatal("dispatchBatch failed")
		}
		if len(h.pointers) != 1 || h.pointers[0].X != 50 || h.pointers[0].Y != 55 {
			t.Fatalf("v4 batch pointers = %+v, want single (50,55)", h.pointers)
		}
	})
}

func TestPointerMotionFlushBarriers(t *testing.T) {
	t.Run("button_double_click_uses_latest_motion", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			midX, endX uintptr
			wantClicks int
			wantEndX   float32
		}{
			{name: "moved_away", midX: 12 * 256, endX: 100 * 256, wantClicks: 1, wantEndX: 100},
			{name: "moved_back", midX: 100 * 256, endX: 12 * 256, wantClicks: 2, wantEndX: 12},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, w, h, s, _ := newMotionTestHarness(9)
				s.pointerEvent(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
				s.pointerEvent(3, []uintptr{2, 100, 0x110, 1})
				s.pointerEvent(3, []uintptr{3, 110, 0x110, 0})
				h.pointers = nil
				h.events = nil

				s.pointerEvent(2, []uintptr{120, tc.midX, 10 * 256})
				s.pointerEvent(2, []uintptr{130, tc.endX, 10 * 256})
				s.pointerEvent(3, []uintptr{4, 150, 0x110, 1})
				if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerMove || h.pointers[0].X != tc.wantEndX ||
					h.pointers[1].Phase != platform.PointerDown || h.pointers[1].X != tc.wantEndX || h.pointers[1].Clicks != tc.wantClicks {
					t.Fatalf("pointers = %+v, want move(%v) then down(%v, clicks=%d)", h.pointers, tc.wantEndX, tc.wantEndX, tc.wantClicks)
				}
			})
		}
	})

	t.Run("leave_and_capabilities_flush_before_leave", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			fire func(*inputSeat, *window)
		}{
			{name: "leave", fire: func(s *inputSeat, w *window) { s.pointerEvent(1, []uintptr{9, w.surface}) }},
			{name: "capabilities_removed", fire: func(s *inputSeat, _ *window) { s.capabilities(0) }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, w, h, s, cursorReqs := newMotionTestHarness(9)
				s.pointerEvent(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
				h.pointers = nil
				*cursorReqs = nil

				s.pointerEvent(2, []uintptr{2, 20 * 256, 20 * 256})
				s.pointerEvent(2, []uintptr{3, 99 * 256, 79 * 256})
				tc.fire(s, w)
				if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerMove || h.pointers[0].X != 99 || h.pointers[0].Y != 79 ||
					h.pointers[1].Phase != platform.PointerLeave || h.pointers[1].X != 99 || h.pointers[1].Y != 79 {
					t.Fatalf("pointers = %+v, want move(99,79) then leave(99,79)", h.pointers)
				}
				if len(*cursorReqs) != 0 {
					t.Fatalf("leaving sent redundant cursor request: %v", *cursorReqs)
				}
			})
		}
	})

	t.Run("scroll_barriers_v5_and_v4", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(9)
		s.pointerEvent(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})
		h.pointers = nil
		h.scrolls = nil
		h.events = nil

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				s.pointerEvent(2, []uintptr{1, 10 * 256, 10 * 256})
				s.pointerEvent(5, nil)
				s.pointerEvent(2, []uintptr{2, 20 * 256, 20 * 256})
				s.pointerEvent(4, []uintptr{3, 0, 256})
				s.pointerEvent(5, nil)
				s.pointerEvent(2, []uintptr{4, 30 * 256, 30 * 256})
				s.pointerEvent(5, nil)
				s.pointerEvent(2, []uintptr{5, 40 * 256, 40 * 256})
				s.pointerEvent(5, nil)
			}
			return 9
		}
		p.dispatchBatch(0)
		wantEvents := []string{"pointer:move", "scroll:none", "pointer:move"}
		if !slices.Equal(h.events, wantEvents) || h.pointers[0].X != 20 || h.scrolls[0].X != 20 || h.scrolls[0].DY != 1 || h.pointers[1].X != 40 {
			t.Fatalf("events=%v ptrs=%+v scrolls=%+v", h.events, h.pointers, h.scrolls)
		}

		// axis_stop ending an active finger scroll flushes pending motion before ScrollEnd.
		h.pointers, h.scrolls, h.events = nil, nil, nil
		s.pointerEvent(6, []uintptr{1})
		s.pointerEvent(4, []uintptr{6, 0, 256})
		s.pointerEvent(5, nil)
		s.pointerEvent(2, []uintptr{7, 15 * 256, 15 * 256})
		s.pointerEvent(2, []uintptr{8, 25 * 256, 35 * 256})
		s.pointerEvent(7, []uintptr{9, 0})
		s.pointerEvent(5, nil)
		if len(h.pointers) != 1 || h.pointers[0].X != 25 || h.pointers[0].Y != 35 ||
			len(h.scrolls) != 2 || h.scrolls[1].Phase != platform.ScrollEnd || h.scrolls[1].X != 25 || h.scrolls[1].Y != 35 {
			t.Fatalf("axis_stop ptrs=%+v scrolls=%+v", h.pointers, h.scrolls)
		}

		// v4 inside dispatchBatch flushes before legacy axis scroll delivery.
		p4, w4, h4, s4, _ := newMotionTestHarness(4)
		s4.pointerEvent(0, []uintptr{1, w4.surface, 1 * 256, 1 * 256})
		h4.pointers, h4.scrolls, h4.events = nil, nil, nil
		emitted = false
		p4.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				s4.pointerEvent(2, []uintptr{1, 10 * 256, 10 * 256})
				s4.pointerEvent(2, []uintptr{2, 22 * 256, 33 * 256})
				s4.pointerEvent(4, []uintptr{3, 0, 256})
			}
			return 3
		}
		p4.dispatchBatch(0)
		wantV4 := []string{"pointer:move", "scroll:none"}
		if !slices.Equal(h4.events, wantV4) || h4.pointers[0].X != 22 || h4.scrolls[0].X != 22 || h4.scrolls[0].DY != 1 {
			t.Fatalf("v4 axis events=%v ptrs=%+v scrolls=%+v", h4.events, h4.pointers, h4.scrolls)
		}
	})

	t.Run("keyboard_mods_key_and_focus_loss", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(9)
		var shiftActive int32
		s.x = &xkbLibrary{
			updateMask: func(_ uintptr, depressed, _, _, _, _, _ uint32) uint32 {
				if depressed != 0 {
					shiftActive = 1
				} else {
					shiftActive = 0
				}
				return 0
			},
			modActive: func(_ uintptr, name string, _ uint32) int32 {
				if name == "Shift" {
					return shiftActive
				}
				return 0
			},
			sym:       func(uintptr, uint32) uint32 { return 0x20 },
			layout:    func(uintptr, uint32) uint32 { return 0 },
			levelSyms: func(uintptr, uint32, uint32, uint32, **uint32) int32 { return 0 },
			utf32:     func(sym uint32) uint32 { return sym },
			utf8:      func(uintptr, uint32, *byte, uintptr) int32 { return 0 },
			repeats:   func(uintptr, uint32) int32 { return 0 },
		}
		s.state = 1
		s.focused = w
		s.pointerEvent(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})
		h.pointers, h.events = nil, nil

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				s.pointerEvent(2, []uintptr{1, 10 * 256, 10 * 256})
				s.keyboardEvent(4, []uintptr{1, 0, 0, 0, 0}) // unchanged mods: keeps coalescing
				s.pointerEvent(2, []uintptr{2, 20 * 256, 20 * 256})
				s.keyboardEvent(4, []uintptr{2, 1, 0, 0, 0}) // mods 0 -> Shift: flushes (20,20) with mods=0
				s.pointerEvent(2, []uintptr{3, 30 * 256, 30 * 256})
				s.pointerEvent(2, []uintptr{4, 40 * 256, 40 * 256})
				s.keyboardEvent(3, []uintptr{3, 5, 57, 1}) // key press flushes (40,40) with Shift
				s.pointerEvent(2, []uintptr{6, 50 * 256, 50 * 256})
				s.focus(nil) // resetKeys clears Shift: flushes (50,50) with Shift first
			}
			return 9
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 3 ||
			h.pointers[0].X != 20 || h.pointers[0].Mods != 0 ||
			h.pointers[1].X != 40 || h.pointers[1].Mods != platform.ModShift ||
			h.pointers[2].X != 50 || h.pointers[2].Mods != platform.ModShift {
			t.Fatalf("mods barrier pointers = %+v", h.pointers)
		}
		wantEvents := []string{"pointer:move", "pointer:move", "key:space", "pointer:move"}
		if !slices.Equal(h.events, wantEvents) {
			t.Fatalf("mods barrier events = %v, want %v", h.events, wantEvents)
		}
	})

	t.Run("pinch_cursor_and_modal_blocked", func(t *testing.T) {
		_, w, h, s, cursorReqs := newMotionTestHarness(9)
		s.pointerEvent(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
		h.pointers, h.scrolls, h.events = nil, nil, nil
		*cursorReqs = nil

		s.pointerEvent(2, []uintptr{1, 20 * 256, 20 * 256})
		s.pointerEvent(2, []uintptr{2, 44 * 256, 55 * 256})
		s.pinchEvent(0, []uintptr{3, 10, w.surface, 2})
		if !slices.Equal(h.events, []string{"pointer:move", "scroll:begin"}) || h.pointers[0].X != 44 || h.scrolls[0].X != 44 || h.scrolls[0].Y != 55 {
			t.Fatalf("pinch barrier events=%v ptrs=%+v scrolls=%+v", h.events, h.pointers, h.scrolls)
		}

		h.pointers, *cursorReqs = nil, nil
		s.pointerEvent(2, []uintptr{4, 99 * 256, 79 * 256})
		w.SetCursor(platform.CursorText)
		if len(h.pointers) != 1 || h.pointers[0].X != 99 || h.pointers[0].Y != 79 || len(*cursorReqs) != 1 || (*cursorReqs)[0] != [2]uintptr{1, uintptr(shapeSouthEast)} {
			t.Fatalf("SetCursor barrier ptrs=%+v cursors=%v", h.pointers, *cursorReqs)
		}

		h.pointers, *cursorReqs = nil, nil
		s.pointerEvent(2, []uintptr{5, 98 * 256, 79 * 256})
		w.SetModalBlocked(true)
		if len(h.pointers) != 1 || h.pointers[0].X != 98 || h.pointers[0].Y != 79 || len(*cursorReqs) != 1 || (*cursorReqs)[0] != [2]uintptr{1, uintptr(shapeText)} {
			t.Fatalf("SetModalBlocked barrier ptrs=%+v cursors=%v", h.pointers, *cursorReqs)
		}
	})

	t.Run("window_close_hide_and_skip_native_close", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(9)
		p.renderAbandoned.Store(true)
		s.pointerEvent(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})
		h.pointers, h.events = nil, nil
		s.pointerEvent(2, []uintptr{2, 10 * 256, 10 * 256})
		s.pointerEvent(2, []uintptr{3, 50 * 256, 60 * 256})
		w.Hide()
		if !slices.Equal(h.events, []string{"pointer:move", "hidden"}) || h.pointers[0].X != 50 || h.pointers[0].Y != 60 || s.pendingMotion.valid {
			t.Fatalf("hide barrier events=%v ptrs=%+v pending=%v", h.events, h.pointers, s.pendingMotion.valid)
		}

		h.pointers, h.events = nil, nil
		s.pointerEvent(2, []uintptr{4, 70 * 256, 80 * 256})
		w.Close()
		if !slices.Equal(h.events, []string{"pointer:move", "closed"}) || h.pointers[0].X != 70 || h.pointers[0].Y != 80 || s.pendingMotion.valid {
			t.Fatalf("close barrier events=%v ptrs=%+v pending=%v", h.events, h.pointers, s.pendingMotion.valid)
		}

		// Already-closed window passed to windowClosed discards pending motion and never leaks to the next window.
		p2, a, ha, s2, _ := newMotionTestHarness(9)
		hb := &motionOrderRecorder{region: platform.WindowRegionClient}
		b := &window{p: p2, handler: hb, surface: 6}
		p2.windows[b.surface] = b
		s2.pointerEvent(0, []uintptr{1, a.surface, 1 * 256, 1 * 256})
		ha.pointers = nil
		s2.pointerEvent(2, []uintptr{2, 42 * 256, 43 * 256})
		a.closed = true
		p2.input.windowClosed(a)
		s2.pointerEvent(0, []uintptr{3, b.surface, 5 * 256, 6 * 256})
		if len(ha.pointers) != 0 || len(hb.pointers) != 1 || hb.pointers[0].X != 5 || hb.pointers[0].Y != 6 || s2.pendingMotion.valid {
			t.Fatalf("closed window leaked motion: a=%+v b=%+v pending=%v", ha.pointers, hb.pointers, s2.pendingMotion.valid)
		}

		// skipNative close drops pending motion without calling handler callbacks.
		p3, w3, h3, s3, _ := newMotionTestHarness(9)
		s3.pointerEvent(0, []uintptr{1, w3.surface, 1 * 256, 1 * 256})
		h3.pointers = nil
		s3.pointerEvent(2, []uintptr{2, 88 * 256, 99 * 256})
		p3.input.close(true)
		if len(h3.pointers) != 0 || s3.pendingMotion.valid {
			t.Fatalf("skipNative close dispatched pending motion: ptrs=%+v pending=%v", h3.pointers, s3.pendingMotion.valid)
		}
	})
}

func TestPointerMotionCrossWindowAndReenter(t *testing.T) {
	p, a, ha, s, _ := newMotionTestHarness(9)
	hb := &motionOrderRecorder{region: platform.WindowRegionClient}
	b := &window{p: p, handler: hb, surface: 6}
	p.windows[b.surface] = b

	s.pointerEvent(0, []uintptr{1, a.surface, 1 * 256, 1 * 256})
	s.pointerEvent(2, []uintptr{2, 10 * 256, 10 * 256})
	s.pointerEvent(2, []uintptr{3, 20 * 256, 20 * 256})
	s.pointerEvent(0, []uintptr{4, b.surface, 5 * 256, 5 * 256})
	s.pointerEvent(2, []uintptr{5, 30 * 256, 30 * 256})
	s.pointerEvent(5, nil)

	if len(ha.pointers) != 3 || ha.pointers[0].X != 1 || ha.pointers[1].Phase != platform.PointerMove || ha.pointers[1].X != 20 || ha.pointers[2].Phase != platform.PointerLeave || ha.pointers[2].X != 20 {
		t.Fatalf("window A pointers = %+v", ha.pointers)
	}
	if len(hb.pointers) != 2 || hb.pointers[0].X != 5 || hb.pointers[1].X != 30 {
		t.Fatalf("window B pointers = %+v", hb.pointers)
	}

	// Re-entering the same window flushes pending motion before positioning at the new enter coordinates.
	hb.pointers = nil
	s.pointerEvent(2, []uintptr{6, 60 * 256, 60 * 256})
	s.pointerEvent(0, []uintptr{7, b.surface, 7 * 256, 8 * 256})
	if len(hb.pointers) != 2 || hb.pointers[0].X != 60 || hb.pointers[1].X != 7 || hb.pointers[1].Y != 8 {
		t.Fatalf("reenter pointers = %+v", hb.pointers)
	}
}

func TestPointerMotionCaptionGrabsAndDirectGrab(t *testing.T) {
	t.Run("caption_grab_coalesces_owner_and_suppresses_other_seat", func(t *testing.T) {
		p, w, h, s1, _ := newMotionTestHarness(9)
		h.region = platform.WindowRegionMove
		s2 := &inputSeat{input: p.input, proxy: 8, pointer: 4, version: 9}
		p.input.seats[2] = s2

		s1.pointerEvent(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
		s1.pointerEvent(3, []uintptr{2, 20, 0x110, 1})
		if p.input.captionGrabs[w] != s1 {
			t.Fatalf("captionGrabs owner = %v, want s1", p.input.captionGrabs[w])
		}
		s2.pointerEvent(0, []uintptr{3, w.surface, 50 * 256, 50 * 256})
		h.pointers = nil

		s2.pointerEvent(2, []uintptr{21, 60 * 256, 60 * 256})
		s2.pointerEvent(5, nil)
		if len(h.pointers) != 0 {
			t.Fatalf("other seat broke through caption grab: %+v", h.pointers)
		}

		s1.pointerEvent(2, []uintptr{22, 15 * 256, 15 * 256})
		s1.pointerEvent(2, []uintptr{23, 25 * 256, 35 * 256})
		s1.pointerEvent(3, []uintptr{4, 30, 0x110, 0})
		if len(h.pointers) != 2 || h.pointers[0].Phase != platform.PointerMove || h.pointers[0].X != 25 || h.pointers[0].Y != 35 ||
			h.pointers[1].Phase != platform.PointerUp || h.pointers[1].X != 25 || p.input.captionGrabs[w] != nil {
			t.Fatalf("owner release ptrs=%+v grab=%v", h.pointers, p.input.captionGrabs[w])
		}
	})

	t.Run("direct_grab_flushes_suppressed_motion_before_release", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(9)
		s.pointerEvent(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers = nil

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				s.pointerEvent(2, []uintptr{1, 15 * 256, 15 * 256})
				s.touchEvent(0, []uintptr{2, 2, w.surface, 7, 20 * 256, 20 * 256})
				s.pointerEvent(2, []uintptr{3, 100 * 256, 100 * 256})
				s.touchEvent(1, []uintptr{4, 4, 7})
			}
			return 4
		}
		p.dispatchBatch(0)

		if len(h.pointers) != 4 ||
			h.pointers[0].Type != platform.PointerMouse || h.pointers[0].Phase != platform.PointerMove || h.pointers[0].X != 15 ||
			h.pointers[1].Type != platform.PointerTouch || h.pointers[1].Phase != platform.PointerDown ||
			h.pointers[2].Type != platform.PointerTouch || h.pointers[2].Phase != platform.PointerUp ||
			h.pointers[3].Type != platform.PointerTouch || h.pointers[3].Phase != platform.PointerLeave {
			t.Fatalf("directGrab leaked or misordered motion: %+v", h.pointers)
		}
		if s.xPos != 100 || s.yPos != 100 {
			t.Fatalf("suppressed motion did not update seat coords before directUp: (%v,%v)", s.xPos, s.yPos)
		}
	})
}
