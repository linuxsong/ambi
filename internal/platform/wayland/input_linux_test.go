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
