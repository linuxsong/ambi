//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"errors"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
	"golang.org/x/sys/unix"
)

func TestWheelFrame(t *testing.T) {
	w := &window{handler: &inputRecorder{}}
	for _, source := range []uintptr{0, 2, 3, 99} {
		s := inputSeat{version: 9, pointed: w}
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
	s := inputSeat{version: 5, pointed: w}
	s.pointerEvent(4, []uintptr{1, 1, 128})
	s.pointerEvent(4, []uintptr{2, 1, 320})
	e, _ := s.scroll.finish()
	if e.DX != 1.75 || e.Precise {
		t.Fatalf("legacy axis = %+v", e)
	}
}

func TestFingerFrame(t *testing.T) {
	s := inputSeat{version: 9, pointed: &window{handler: &inputRecorder{}}}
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
				s.captionGrabs = map[*window]captionGrabOwner{w: {seat: &inputSeat{input: s.input}}}
			} else {
				s.touchEvent(0, []uintptr{43, 101, 6, 7, 0, 0})
				s.touchEvent(3, nil)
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
			if len(h.pointers) != 0 || (!s.hasActiveDirectContact() && s.captionGrabs[w].seat == nil) {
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

	s.touchEvent(0, []uintptr{10, 3000, 5, 1, 20 * 256, 20 * 256})
	s.touchEvent(3, nil)
	s.touchEvent(1, []uintptr{11, 3005, 1})
	s.touchEvent(3, nil)
	s.touchEvent(0, []uintptr{12, 3150, 5, 2, 20 * 256, 20 * 256}) // <= 200ms -> click 2
	s.touchEvent(3, nil)
	s.touchEvent(1, []uintptr{13, 3155, 2})
	s.touchEvent(3, nil)
	if s.touch.clicks != 2 {
		t.Fatalf("touch fast interval clicks = %d, want 2", s.touch.clicks)
	}
	s.touchEvent(0, []uintptr{14, 3450, 5, 3, 20 * 256, 20 * 256}) // > 200ms -> resets to 1
	s.touchEvent(3, nil)
	s.touchEvent(1, []uintptr{15, 3455, 3})
	s.touchEvent(3, nil)
	if s.touch.clicks != 1 {
		t.Fatalf("touch slow interval clicks = %d, want 1", s.touch.clicks)
	}

	tool := new(tabletTool)
	s.tabletToolEvent(tool, 6, []uintptr{20, 7, 5})
	s.tabletToolEvent(tool, 10, []uintptr{20 * 256, 20 * 256})
	s.tabletToolEvent(tool, 8, []uintptr{21})
	s.tabletToolEvent(tool, 9, nil)
	s.tabletToolEvent(tool, 18, []uintptr{4000})
	s.tabletToolEvent(tool, 8, []uintptr{22})
	s.tabletToolEvent(tool, 9, nil)
	s.tabletToolEvent(tool, 18, []uintptr{4150}) // <= 200ms -> click 2
	if tool.clicks != 2 {
		t.Fatalf("tablet fast interval clicks = %d, want 2", tool.clicks)
	}
	s.tabletToolEvent(tool, 8, []uintptr{23})
	s.tabletToolEvent(tool, 9, nil)
	s.tabletToolEvent(tool, 18, []uintptr{4450}) // > 200ms -> resets to 1
	if tool.clicks != 1 {
		t.Fatalf("tablet slow interval clicks = %d, want 1", tool.clicks)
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
	s.motion(0, 30*256, 40*256)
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

	// Concurrent direct contact: releasing primary clears captionGrabs[w] and calls pointerChrome.
	h.pointers = nil
	w.current.csd = true
	s1.pointerEvent(3, []uintptr{10, 200, 0x110, 1})
	if s1.pressedButtons != platform.PointerButtonsPrimary || len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerDown {
		t.Fatalf("primary down not delivered: pressed=%#x ptrs=%+v", s1.pressedButtons, h.pointers)
	}
	s1.captionGrabs = map[*window]captionGrabOwner{w: {seat: s1, pointerID: 0}}
	w.pressSeat = s1.proxy
	s1.touch.contacts = []wlTouchContact{{id: 1, pointerID: id1, window: w, primary: true}}
	s1.pointerEvent(3, []uintptr{11, 210, 0x110, 0})
	if s1.captionGrabs[w] != (captionGrabOwner{}) || w.pressSeat != 0 || s1.pressedButtons != 0 ||
		len(h.pointers) != 2 || h.pointers[1].Phase != platform.PointerUp ||
		h.pointers[1].Button != platform.PointerButtonPrimary || h.pointers[1].Buttons != 0 {
		t.Fatalf("direct contact primary release grab=%+v pressSeat=%d pressed=%#x ptrs=%+v",
			s1.captionGrabs[w], w.pressSeat, s1.pressedButtons, h.pointers)
	}
	s1.touch.contacts = nil

	// Concurrent direct contact on pointerLeave clears captionGrabs[w] and pressSeat before emitting cancel.
	s1.pointerEvent(3, []uintptr{20, 300, 0x110, 1})
	s1.captionGrabs[w] = captionGrabOwner{seat: s1, pointerID: 0}
	w.pressSeat = s1.proxy
	s1.touch.contacts = []wlTouchContact{{id: 1, pointerID: id1, window: w, primary: true}}
	h.pointers = nil
	s1.pointerLeave()
	if s1.captionGrabs[w] != (captionGrabOwner{}) || w.pressSeat != 0 || len(h.pointers) != 1 ||
		h.pointers[0].Phase != platform.PointerCancel || h.pointers[0].Button != platform.PointerButtonNone {
		t.Fatalf("direct contact pointerLeave grab=%+v pressSeat=%d ptrs=%+v", s1.captionGrabs[w], w.pressSeat, h.pointers)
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
	onPointer  func(platform.PointerEvent)
}

func pointerEventName(p platform.PointerPhase) string {
	switch p {
	case platform.PointerMove:
		return "pointer:move"
	case platform.PointerDown:
		return "pointer:down"
	case platform.PointerUp:
		return "pointer:up"
	case platform.PointerLeave:
		return "pointer:leave"
	case platform.PointerCancel:
		return "pointer:cancel"
	default:
		return "pointer:unknown"
	}
}

func scrollEventName(p platform.ScrollPhase) string {
	switch p {
	case platform.ScrollNoPhase:
		return "scroll:none"
	case platform.ScrollBegin:
		return "scroll:begin"
	case platform.ScrollUpdate:
		return "scroll:update"
	case platform.ScrollEnd:
		return "scroll:end"
	case platform.ScrollMomentum:
		return "scroll:momentum"
	case platform.ScrollMomentumEnd:
		return "scroll:momentum_end"
	default:
		return "scroll:unknown"
	}
}

func (r *motionOrderRecorder) WindowRegionAt(_, _ float32) platform.WindowRegion { return r.region }
func (r *motionOrderRecorder) Pointer(e platform.PointerEvent) {
	r.pointers = append(r.pointers, e)
	r.events = append(r.events, pointerEventName(e.Phase))
	if r.onPointer != nil {
		r.onPointer(e)
	}
}
func (r *motionOrderRecorder) Scroll(e platform.ScrollEvent) {
	r.scrolls = append(r.scrolls, e)
	r.events = append(r.events, scrollEventName(e.Phase))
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

func newMotionTestHarness(t *testing.T, version uint32) (*Platform, *window, *motionOrderRecorder, *inputSeat, *[][2]uintptr) {
	t.Helper()
	var cursorReqs [][2]uintptr
	p := &Platform{
		windows:        make(map[uintptr]*window),
		proxies:        make(map[uintptr]struct{}),
		tokens:         make(map[uintptr]uintptr),
		feedbackTokens: make(map[uintptr]uintptr),
		wake:           [2]int{-1, -1},
		client: &client{
			version:       func(uintptr) uint32 { return 1 },
			destroyProxy:  func(uintptr) {},
			addDispatcher: func(uintptr, uintptr, uintptr, uintptr) int32 { return 0 },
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
	p.listenPointer(s, s.pointer, s.pointerEvent)
	t.Cleanup(func() { p.forgetListenersLocal() })
	return p, w, h, s, &cursorReqs
}

func registeredListener(t *testing.T, p *Platform, proxy uintptr) listener {
	t.Helper()
	raw, ok := listeners.Load(p.tokens[proxy])
	if !ok {
		t.Fatalf("missing listener for proxy %d", proxy)
	}
	return raw.(listener)
}

func monotonicNowMs(t *testing.T) uint32 {
	t.Helper()
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_MONOTONIC, &ts); err != nil {
		t.Fatalf("ClockGettime: %v", err)
	}
	return uint32(ts.Sec*1000 + ts.Nsec/1e6)
}

func TestPointerMotionCoalescingBatchAndAllocs(t *testing.T) {
	for _, mode := range []string{"single", "bulk"} {
		t.Run("multi_frame_dispatch_batch_"+mode, func(t *testing.T) {
			p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
			ptrFn := registeredListener(t, p, s.pointer)
			ptrFn(0, []uintptr{10, w.surface, 1 * 256, 1 * 256})
			h.pointers = nil
			*cursorReqs = nil

			nowMs := monotonicNowMs(t)
			tFirst := nowMs - 80
			tMid := nowMs - 40
			tLast := nowMs - 10
			steps := []struct {
				ts, x, y uintptr
			}{
				{uintptr(tFirst), 10 * 256, 11 * 256},
				{uintptr(tMid), 99 * 256, 79 * 256},
				{uintptr(tLast), 70 * 256, 60 * 256},
			}
			idx := 0
			emit := func() bool {
				stepIdx := idx / 2
				if stepIdx >= len(steps) {
					return false
				}
				if idx%2 == 0 {
					st := steps[stepIdx]
					ptrFn(2, []uintptr{st.ts, st.x, st.y})
				} else {
					ptrFn(5, nil)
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
			if p.input.dispatching || p.input.pendingMotion.valid {
				t.Fatalf("batch left state dirty: dispatching=%v pending=%v", p.input.dispatching, p.input.pendingMotion.valid)
			}
			if len(h.pointers) != 1 || h.pointers[0].X != 70 || h.pointers[0].Y != 60 {
				t.Fatalf("batch pointers = %+v, want single (70,60)", h.pointers)
			}
			if platform.MeasureInputTime {
				gotAge := time.Since(h.pointers[0].Time)
				if h.pointers[0].Time.IsZero() || gotAge < 60*time.Millisecond || gotAge > 5*time.Second {
					t.Fatalf("coalesced event time did not retain earliest timestamp (~80ms ago): time=%v age=%v", h.pointers[0].Time, gotAge)
				}
			}
			if len(*cursorReqs) != 1 || (*cursorReqs)[0] != [2]uintptr{10, uintptr(shapeDefault)} {
				t.Fatalf("cursor requests = %v, want single final shapeDefault", *cursorReqs)
			}
		})
	}

	t.Run("zero_timestamp_filled_by_later_nonzero", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers = nil
		nowMs := monotonicNowMs(t)
		tSecond := nowMs - 60
		tThird := nowMs - 10
		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{0, 10 * 256, 10 * 256})
				ptrFn(2, []uintptr{uintptr(tSecond), 20 * 256, 20 * 256})
				ptrFn(2, []uintptr{uintptr(tThird), 30 * 256, 30 * 256})
			}
			return 3
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 1 || h.pointers[0].X != 30 || h.pointers[0].Y != 30 {
			t.Fatalf("pointers = %+v, want single (30,30)", h.pointers)
		}
		if platform.MeasureInputTime {
			gotAge := time.Since(h.pointers[0].Time)
			if h.pointers[0].Time.IsZero() || gotAge < 40*time.Millisecond || gotAge > 5*time.Second {
				t.Fatalf("expected timestamp filled by second nonzero (~60ms ago), got time=%v age=%v", h.pointers[0].Time, gotAge)
			}
		}
	})

	t.Run("non_batch_immediate_for_v9_and_v4_batch_coalesces", func(t *testing.T) {
		for _, ver := range []uint32{4, 9} {
			p, w, h, s, _ := newMotionTestHarness(t, ver)
			ptrFn := registeredListener(t, p, s.pointer)
			ptrFn(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})
			h.pointers = nil

			ptrFn(2, []uintptr{1, 10 * 256, 10 * 256})
			ptrFn(2, []uintptr{2, 20 * 256, 20 * 256})
			if len(h.pointers) != 2 || h.pointers[0].X != 10 || h.pointers[1].X != 20 {
				t.Fatalf("v%d non-batch pointers = %+v, want immediate delivery of both", ver, h.pointers)
			}

			h.pointers = nil
			emitted := false
			p.client.dispatchPending = func(uintptr) int32 {
				if !emitted {
					emitted = true
					ptrFn(2, []uintptr{3, 30 * 256, 30 * 256})
					ptrFn(5, nil)
					ptrFn(2, []uintptr{4, 50 * 256, 55 * 256})
				}
				return 3
			}
			p.dispatchBatch(0)
			if len(h.pointers) != 1 || h.pointers[0].X != 50 || h.pointers[0].Y != 55 {
				t.Fatalf("v%d batch pointers = %+v, want single (50,55)", ver, h.pointers)
			}
		}
	})

	t.Run("zero_allocs_per_coalesced_motion", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers = nil
		args := [3]uintptr{10, 20 * 256, 25 * 256}
		p.client.dispatchPending = func(uintptr) int32 {
			for i := range 8 {
				args[1] = uintptr((20 + i) * 256)
				ptrFn(2, args[:])
				ptrFn(5, nil)
			}
			return 16
		}
		// Warm slice backing before measuring steady-state allocations.
		h.pointers = make([]platform.PointerEvent, 0, 16)
		h.events = make([]string, 0, 16)
		allocs := testing.AllocsPerRun(100, func() {
			h.pointers = h.pointers[:0]
			h.events = h.events[:0]
			p.dispatchBatch(0)
		})
		if allocs != 0 {
			t.Fatalf("coalesced motion batch allocs = %v, want 0", allocs)
		}
	})
}

func TestPointerMotionBarrierCloseInMoveCallback(t *testing.T) {
	t.Run("button_after_move_closes_window", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
		h.pointers = nil
		h.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerMove {
				w.closed = true
				p.input.windowClosed(w)
			}
		}
		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{10, 20 * 256, 20 * 256})
				ptrFn(3, []uintptr{99, 20, 0x110, 1})
			}
			return 2
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerMove || s.clicks != 0 || s.downClicks != ([platform.PointerButtonCount]int{}) {
			t.Fatalf("close in move polluted button state: ptrs=%+v clicks=%d downClicks=%v", h.pointers, s.clicks, s.downClicks)
		}
	})

	t.Run("axis_after_move_closes_window", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
		h.pointers = nil
		h.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerMove {
				w.closed = true
				p.input.windowClosed(w)
			}
		}
		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{10, 20 * 256, 20 * 256})
				ptrFn(4, []uintptr{20, 0, 512})
			}
			return 2
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerMove || s.scroll.hasFrameState() {
			t.Fatalf("close in move polluted scroll state: ptrs=%+v scroll=%+v", h.pointers, s.scroll)
		}
	})
}

func TestPointerMotionStaleLeaveAndEmptyScrollFrame(t *testing.T) {
	t.Run("stale_leave_keeps_coalescing_and_cursor", func(t *testing.T) {
		p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
		other := &window{p: p, handler: &motionOrderRecorder{}, surface: 99}
		p.windows[other.surface] = other
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{7, w.surface, 20 * 256, 20 * 256})
		h.pointers = nil
		*cursorReqs = nil

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{1, 30 * 256, 30 * 256})
				ptrFn(1, []uintptr{8, other.surface}) // stale leave
				ptrFn(2, []uintptr{2, 99 * 256, 79 * 256})
			}
			return 3
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 1 || h.pointers[0].X != 99 || h.pointers[0].Y != 79 {
			t.Fatalf("stale leave split coalesced motions: %+v", h.pointers)
		}
		if len(*cursorReqs) != 1 || (*cursorReqs)[0] != [2]uintptr{7, uintptr(shapeSouthEast)} {
			t.Fatalf("stale leave dropped resize cursor: %v", *cursorReqs)
		}
	})

	t.Run("axis_then_motion_then_frame_and_empty_scroll_frames", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})
		h.pointers, h.scrolls, h.events = nil, nil, nil

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(4, []uintptr{1, 0, 256})
				ptrFn(2, []uintptr{2, 42 * 256, 43 * 256})
				ptrFn(5, nil)
			}
			return 3
		}
		p.dispatchBatch(0)
		if !slices.Equal(h.events, []string{"pointer:move", "scroll:none"}) || h.pointers[0].X != 42 || h.scrolls[0].X != 42 || h.scrolls[0].DY != 1 {
			t.Fatalf("axis->motion->frame events=%v ptrs=%+v scrolls=%+v", h.events, h.pointers, h.scrolls)
		}

		// Empty scroll frames (axis_source / axis_stop / axis_value120(0)) must clear
		// frame state without emitting orphan ScrollEnd or leaking finger into the next wheel frame.
		h.pointers, h.scrolls, h.events = nil, nil, nil
		emitted = false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(6, []uintptr{1})
				ptrFn(5, nil)
				ptrFn(7, []uintptr{3, 0})
				ptrFn(5, nil)
				ptrFn(9, []uintptr{0, 0})
				ptrFn(5, nil)
				ptrFn(4, []uintptr{4, 0, 256})
				ptrFn(5, nil)
			}
			return 8
		}
		p.dispatchBatch(0)
		if len(h.scrolls) != 1 || h.scrolls[0].Precise || h.scrolls[0].Phase != platform.ScrollNoPhase || h.scrolls[0].DY != 1 {
			t.Fatalf("empty scroll frame leaked state: %+v", h.scrolls)
		}
		if s.scroll.hasFrameState() {
			t.Fatalf("scroll frame state not cleared: %+v", s.scroll)
		}
	})
}

func TestPointerMotionSourceGateBarriers(t *testing.T) {
	t.Run("keyboard_touch_tablet_pinch_xdg_dnd_ime_via_listen", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 1 * 256, 1 * 256})

		registerBarrier := func(proxy uintptr, label string, cb func()) listener {
			p.listen(proxy, func(uint32, []uintptr) {
				h.events = append(h.events, label)
				if cb != nil {
					cb()
				}
			})
			return registeredListener(t, p, proxy)
		}
		kbdFn := registerBarrier(30, "kbd", nil)
		touchFn := registerBarrier(31, "touch", nil)
		tabletFn := registerBarrier(32, "tablet", nil)
		pinchFn := registerBarrier(33, "pinch", nil)
		xdgFn := registerBarrier(34, "xdg", nil)
		dndFn := registerBarrier(35, "dnd", nil)
		imeFn := registerBarrier(36, "ime", nil)

		cases := []struct {
			name string
			fn   listener
			x    uintptr
		}{
			{"kbd", kbdFn, 11 * 256},
			{"touch", touchFn, 12 * 256},
			{"tablet", tabletFn, 13 * 256},
			{"pinch", pinchFn, 14 * 256},
			{"xdg", xdgFn, 15 * 256},
			{"dnd", dndFn, 16 * 256},
			{"ime", imeFn, 17 * 256},
		}
		for _, tc := range cases {
			h.pointers, h.events = nil, nil
			emitted := false
			p.client.dispatchPending = func(uintptr) int32 {
				if !emitted {
					emitted = true
					ptrFn(2, []uintptr{1, tc.x, 20 * 256})
					tc.fn(0, nil)
				}
				return 2
			}
			p.dispatchBatch(0)
			if !slices.Equal(h.events, []string{"pointer:move", tc.name}) || h.pointers[0].X != inputFixed(tc.x) {
				t.Fatalf("%s barrier failed: events=%v ptrs=%+v", tc.name, h.events, h.pointers)
			}
		}
	})

	t.Run("cross_seat_caption_grab_and_other_seat_cursor_apply", func(t *testing.T) {
		p, w, h, s1, cursorReqs := newMotionTestHarness(t, 9)
		h.region = platform.WindowRegionMove
		s2 := &inputSeat{input: p.input, proxy: 8, pointer: 4, version: 9}
		s2.cursorDevice = 17
		p.input.seats[2] = s2
		p.listenPointer(s2, s2.pointer, s2.pointerEvent)
		ptr1 := registeredListener(t, p, s1.pointer)
		ptr2 := registeredListener(t, p, s2.pointer)

		ptr1(0, []uintptr{1, w.surface, 10 * 256, 10 * 256})
		ptr1(3, []uintptr{2, 20, 0x110, 1})
		ptr2(0, []uintptr{3, w.surface, 20 * 256, 20 * 256})
		h.pointers = nil
		*cursorReqs = nil

		// Seat 1 has pending motion on resize edge; seat 2 entering must flush seat 1 with applyCursor=true.
		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptr1(2, []uintptr{25, 99 * 256, 79 * 256})
				ptr2(0, []uintptr{4, w.surface, 30 * 256, 30 * 256})
			}
			return 2
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 1 || h.pointers[0].X != 99 || h.pointers[0].Y != 79 {
			t.Fatalf("cross-seat flush ptrs=%+v", h.pointers)
		}
		if !slices.Contains(*cursorReqs, [2]uintptr{1, uintptr(shapeSouthEast)}) {
			t.Fatalf("other seat cursor was not applied before enter: %v", *cursorReqs)
		}
	})

	t.Run("cross_window_direct_grab_close_suppresses_ghost_motion", func(t *testing.T) {
		p, winA, hA, s, _ := newMotionTestHarness(t, 9)
		hB := &motionOrderRecorder{region: platform.WindowRegionClient}
		winB := &window{p: p, handler: hB, surface: 6, width: 100, height: 80}
		p.windows[winB.surface] = winB
		ptrFn := registeredListener(t, p, s.pointer)

		ptrFn(0, []uintptr{1, winB.surface, 5 * 256, 5 * 256})
		hA.pointers, hB.pointers = nil, nil
		s.touchEvent(0, []uintptr{2, 5, winA.surface, 1, 10 * 256, 10 * 256})
		s.touchEvent(3, nil)
		hA.pointers, hB.pointers = nil, nil

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{10, 88 * 256, 77 * 256})
				winA.closed = true
				p.input.windowClosed(winA)
			}
			return 2
		}
		p.dispatchBatch(0)
		if len(hB.pointers) != 0 || p.input.pendingMotion.valid || s.xPos != 88 || s.yPos != 77 {
			t.Fatalf("cross-window directGrab close leaked motion: b=%+v pending=%v pos=(%v,%v)", hB.pointers, p.input.pendingMotion.valid, s.xPos, s.yPos)
		}
	})

	t.Run("main_queue_feedback_flushes_before_lock_check_and_reentry", func(t *testing.T) {
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		// feedbackQueue == 0 selects the main-queue path in listenFeedbackLocked.
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers, h.events = nil, nil

		const fbProxy = uintptr(77)
		p.feedbackMu.Lock()
		ok := p.listenFeedbackLocked(fbProxy, func(uint32, []uintptr) {
			h.events = append(h.events, "feedback")
			p.feedbackMu.Lock()
			p.destroyFeedbackLocked(fbProxy)
			p.feedbackMu.Unlock()
		})
		fbID := p.feedbackTokens[fbProxy]
		p.feedbackMu.Unlock()
		if !ok {
			t.Fatal("listenFeedbackLocked failed")
		}
		raw, ok := listeners.Load(fbID)
		if !ok {
			t.Fatal("feedback listener missing")
		}
		fbFn := raw.(listener)

		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{10, 40 * 256, 50 * 256})
				fbFn(0, nil)
			}
			return 2
		}
		p.dispatchBatch(0)
		if !slices.Equal(h.events, []string{"pointer:move", "feedback"}) || h.pointers[0].X != 40 || h.pointers[0].Y != 50 {
			t.Fatalf("feedback barrier failed: events=%v ptrs=%+v", h.events, h.pointers)
		}
		if _, exists := ownedListeners.Load(fbID); exists {
			t.Fatal("destroyed feedback listener leaked in ownedListeners")
		}
	})
}

func makeTestPipeFD(t *testing.T) int {
	t.Helper()
	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatalf("Pipe2: %v", err)
	}
	_ = unix.Close(fds[1])
	t.Cleanup(func() { _ = unix.Close(fds[0]) })
	return fds[0]
}

func cStringBytes(s string) *byte {
	b := append([]byte(s), 0)
	return &b[0]
}

func TestDispatchListenerOwnedArgsCleanup(t *testing.T) {
	t.Run("skipped_fd_and_new_id_cleaned_up", func(t *testing.T) {
		var destroyed []uintptr
		p, _, _, _, _ := newMotionTestHarness(t, 9)
		p.client.destroyProxy = func(proxy uintptr) { destroyed = append(destroyed, proxy) }
		const proxy = uintptr(51)
		p.listen(proxy, func(uint32, []uintptr) { t.Fatal("inactive listener invoked") })
		id := p.tokens[proxy]
		delete(p.tokens, proxy) // mark inactive

		for _, sig := range []string{"sh", "uhu"} {
			fd := makeTestPipeFD(t)
			args := []uintptr{0, uintptr(fd)}
			if sig == "uhu" {
				args = []uintptr{0, uintptr(fd), 0}
			}
			msg := &wlMessage{signature: cStringBytes(sig)}
			dispatchListener(p.client, id, 0, msg, args)
			if err := unix.Close(fd); !errors.Is(err, syscall.EBADF) {
				t.Fatalf("sig %q did not close skipped fd %d: err=%v", sig, fd, err)
			}
		}
		for _, sig := range []string{"n", "2n"} {
			msg := &wlMessage{signature: cStringBytes(sig)}
			dispatchListener(p.client, id, 0, msg, []uintptr{901})
		}
		if !slices.Equal(destroyed, []uintptr{901, 901}) {
			t.Fatalf("destroyed proxies = %v, want [901 901]", destroyed)
		}
	})

	t.Run("panic_during_flush_closes_fd_but_skips_destroyProxy", func(t *testing.T) {
		var destroyed []uintptr
		p, w, h, s, _ := newMotionTestHarness(t, 9)
		p.client.destroyProxy = func(proxy uintptr) { destroyed = append(destroyed, proxy) }
		h.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerMove {
				panic("flush boom")
			}
		}
		const proxy = uintptr(52)
		p.listen(proxy, func(uint32, []uintptr) { t.Fatal("listener invoked after flush panic") })
		id := p.tokens[proxy]

		s.pointed = w
		p.input.dispatching = true
		p.input.pendingMotion = pendingPointerMotion{seat: s, window: w, x: 10, y: 10, valid: true}

		fd := makeTestPipeFD(t)
		msg := &wlMessage{signature: cStringBytes("hn")}
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic from flush")
				}
			}()
			dispatchListener(p.client, id, 0, msg, []uintptr{uintptr(fd), 902})
		}()
		if err := unix.Close(fd); !errors.Is(err, syscall.EBADF) {
			t.Fatalf("flush panic leaked fd %d: err=%v", fd, err)
		}
		if len(destroyed) != 0 {
			t.Fatalf("flush panic must not call destroyProxy: %v", destroyed)
		}
	})

	t.Run("panic_after_entering_listener_does_not_double_close_or_destroy", func(t *testing.T) {
		var destroyed []uintptr
		p, _, _, _, _ := newMotionTestHarness(t, 9)
		p.client.destroyProxy = func(proxy uintptr) { destroyed = append(destroyed, proxy) }
		const proxy = uintptr(53)
		p.listen(proxy, func(uint32, []uintptr) { panic("handler boom") })
		id := p.tokens[proxy]

		fd := makeTestPipeFD(t)
		msg := &wlMessage{signature: cStringBytes("hn")}
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("expected panic from handler")
				}
			}()
			dispatchListener(p.client, id, 0, msg, []uintptr{uintptr(fd), 903})
		}()
		if err := unix.Close(fd); err != nil {
			t.Fatalf("handler panic double-closed fd %d: err=%v", fd, err)
		}
		if len(destroyed) != 0 {
			t.Fatalf("handler panic destroyed owned proxy: %v", destroyed)
		}
	})

	t.Run("skip_native_cleanup_closes_fd_only_and_forget_clears_both_maps", func(t *testing.T) {
		var destroyed []uintptr
		p, _, _, _, _ := newMotionTestHarness(t, 9)
		p.renderAbandoned.Store(true)
		p.client.destroyProxy = func(proxy uintptr) { destroyed = append(destroyed, proxy) }
		const proxy = uintptr(54)
		p.listen(proxy, func(uint32, []uintptr) { t.Fatal("inactive listener invoked") })
		id := p.tokens[proxy]
		delete(p.tokens, proxy)

		fd := makeTestPipeFD(t)
		dispatchListener(p.client, id, 0, &wlMessage{signature: cStringBytes("hn")}, []uintptr{uintptr(fd), 904})
		if err := unix.Close(fd); !errors.Is(err, syscall.EBADF) {
			t.Fatalf("skipNativeCleanup leaked fd %d: err=%v", fd, err)
		}
		if len(destroyed) != 0 {
			t.Fatalf("skipNativeCleanup called destroyProxy: %v", destroyed)
		}

		const liveProxy = uintptr(55)
		p.listen(liveProxy, func(uint32, []uintptr) {})
		liveID := p.tokens[liveProxy]
		p.forgetListenersLocal()
		if _, ok := listeners.Load(liveID); ok {
			t.Fatal("listeners map retained id after forgetListenersLocal")
		}
		if _, ok := ownedListeners.Load(liveID); ok {
			t.Fatal("ownedListeners map retained id after forgetListenersLocal")
		}
	})
}

func TestPointerMotionAbortAndErrorPaths(t *testing.T) {
	t.Run("dispatch_batch_error_discards_pending", func(t *testing.T) {
		p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers = nil
		*cursorReqs = nil
		p.dispatchSingle = func(_, _ uintptr) int32 {
			if !p.input.pendingMotion.valid {
				ptrFn(2, []uintptr{1, 99 * 256, 79 * 256})
				return 1
			}
			return -1
		}
		if p.dispatchBatch(0) {
			t.Fatal("expected dispatchBatch error")
		}
		if len(h.pointers) != 0 || len(*cursorReqs) != 0 || p.input.pendingMotion.valid || p.input.dispatching {
			t.Fatalf("error path flushed pending motion: ptrs=%+v cursors=%v pending=%v dispatching=%v",
				h.pointers, *cursorReqs, p.input.pendingMotion.valid, p.input.dispatching)
		}
	})

	t.Run("ffi_tripped_discards_pending", func(t *testing.T) {
		p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
		p.ffi = platform.NewFFIGuard(nil)
		t.Cleanup(platform.ResetProcessFFIFatalForTest)
		t.Cleanup(p.ffi.DisarmWatchdog)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers = nil
		*cursorReqs = nil
		emitted := false
		p.client.dispatchPending = func(uintptr) int32 {
			if !emitted {
				emitted = true
				ptrFn(2, []uintptr{1, 99 * 256, 79 * 256})
				p.ffi.Catch("trip")
			}
			return 1
		}
		p.dispatchBatch(0)
		if len(h.pointers) != 0 || len(*cursorReqs) != 0 || p.input.pendingMotion.valid {
			t.Fatalf("ffi tripped path flushed pending motion: ptrs=%+v cursors=%v pending=%v",
				h.pointers, *cursorReqs, p.input.pendingMotion.valid)
		}
	})

	t.Run("shutdown_discards_pending_without_callbacks", func(t *testing.T) {
		p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
		p.renderAbandoned.Store(true)
		ptrFn := registeredListener(t, p, s.pointer)
		ptrFn(0, []uintptr{1, w.surface, 5 * 256, 5 * 256})
		h.pointers = nil
		*cursorReqs = nil
		p.input.dispatching = true
		p.input.pendingMotion = pendingPointerMotion{seat: s, window: w, x: 99, y: 79, valid: true}
		p.shutdown()
		if len(h.pointers) != 0 || len(*cursorReqs) != 0 || p.input.pendingMotion.valid {
			t.Fatalf("shutdown flushed pending motion: ptrs=%+v cursors=%v pending=%v",
				h.pointers, *cursorReqs, p.input.pendingMotion.valid)
		}
	})
}

type closeSpyTestHandler struct {
	directTestHandler
	onClosed func()
}

func (h *closeSpyTestHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
}

func TestPointerSuppressionAndLifecycleGuards(t *testing.T) {
	t.Run("window_region_at_reentry_records_ignored_buttons", func(t *testing.T) {
		for _, mode := range []string{"other_seat_caption", "same_seat_direct"} {
			t.Run(mode, func(t *testing.T) {
				h := &directTestHandler{}
				w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
				p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w})
				s1.pointed = w
				s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
				p.input.seats[2] = s2
				reentered := false
				h.onRegionAt = func(float32, float32) platform.WindowRegion {
					if reentered {
						return platform.WindowRegionClient
					}
					reentered = true
					if mode == "other_seat_caption" {
						s2.setCaptionGrab(w, 0)
					} else {
						s1.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(10), fixed(10)})
						s1.touchEvent(3, nil)
					}
					return platform.WindowRegionClient
				}
				s1.pointerEvent(3, []uintptr{10, 20, 0x110, 1})
				if s1.ignoredButtons&platform.PointerButtonsPrimary == 0 || s1.pressedButtons != 0 {
					t.Fatalf("%s: expected ignored primary down, got ignored=%#x pressed=%#x", mode, s1.ignoredButtons, s1.pressedButtons)
				}
				if mode == "other_seat_caption" {
					s2.releaseCaptionGrab(w, 0)
				} else {
					s1.touchEvent(1, []uintptr{2, 25, 1})
					s1.touchEvent(3, nil)
				}
				h.pointers = nil
				s1.pointerEvent(3, []uintptr{11, 30, 0x110, 0})
				if len(h.pointers) != 0 || s1.ignoredButtons != 0 {
					t.Fatalf("%s: expected suppressed orphan up, got ptrs=%+v ignored=%#x", mode, h.pointers, s1.ignoredButtons)
				}
			})
		}
	})

	t.Run("has_direct_ignored_buttons_and_duplicate_down_and_secondary_release", func(t *testing.T) {
		h := &directTestHandler{}
		w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, width: 200, height: 150, current: wlConfigureState{csd: true}}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		s.pointed = w

		// TouchDown -> MouseDown -> TouchUp -> MouseUp emits no orphan PointerUp.
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		s.pointerEvent(3, []uintptr{2, 11, 0x110, 1})
		s.touchEvent(1, []uintptr{3, 12, 1})
		s.touchEvent(3, nil)
		h.pointers = nil
		s.pointerEvent(3, []uintptr{4, 13, 0x110, 0})
		if len(h.pointers) != 0 || s.ignoredButtons != 0 {
			t.Fatalf("TouchDown/MouseDown/TouchUp/MouseUp leaked: ptrs=%+v ignored=%#x", h.pointers, s.ignoredButtons)
		}

		// TouchDown -> MouseDown -> MouseUp -> TouchUp clears ignoredButtons cleanly.
		s.touchEvent(0, []uintptr{5, 20, 5, 2, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		s.pointerEvent(3, []uintptr{6, 21, 0x110, 1})
		s.pointerEvent(3, []uintptr{7, 22, 0x110, 0})
		if s.ignoredButtons != 0 {
			t.Fatalf("MouseUp under direct contact left ignoredButtons=%#x", s.ignoredButtons)
		}
		s.touchEvent(1, []uintptr{8, 23, 2})
		s.touchEvent(3, nil)

		// MouseDown(Secondary) -> TouchDown -> duplicate MouseDown(Secondary) -> MouseUp(Secondary) releases pressSeat.
		h.pointers = nil
		s.pointerEvent(3, []uintptr{10, 30, 0x111, 1})
		if w.pressSeat != s.proxy || w.pressPointerID != 0 {
			t.Fatalf("secondary down did not record pressSeat: seat=%d ptr=%d", w.pressSeat, w.pressPointerID)
		}
		s.touchEvent(0, []uintptr{11, 31, 5, 3, fixed(10), fixed(10)})
		s.touchEvent(3, nil)
		s.pointerEvent(3, []uintptr{12, 32, 0x111, 1}) // duplicate down while held
		if s.ignoredButtons&platform.PointerButtonsSecondary != 0 {
			t.Fatalf("duplicate held down polluted ignoredButtons: %#x", s.ignoredButtons)
		}
		h.pointers = nil
		s.pointerEvent(3, []uintptr{13, 33, 0x111, 0})
		if w.pressSeat != 0 || s.pressedButtons != 0 || len(h.pointers) != 1 || h.pointers[0].Phase != platform.PointerUp {
			t.Fatalf("secondary release under direct contact failed: seat=%d pressed=%#x ptrs=%+v", w.pressSeat, s.pressedButtons, h.pointers)
		}
	})

	t.Run("hide_discards_direct_pending_motion_and_preserves_other_window_seat", func(t *testing.T) {
		h1, h2 := &directTestHandler{}, &directTestHandler{}
		w1 := &window{handler: h1, width: 200, height: 150}
		w2 := &window{handler: h2, width: 200, height: 150}
		p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
		s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
		p.input.seats[2] = s2
		s1.pointed = w1

		// Hide clears pendingMotion pointing directly at w1 even with no direct contact.
		p.input.pendingMotion = pendingPointerMotion{seat: s1, window: w1, x: 40, y: 50, valid: true}
		w1.Hide()
		p.input.flushPendingMotion(false)
		if p.input.pendingMotion.valid || len(h1.pointers) != 0 {
			t.Fatalf("hide leaked direct pendingMotion: valid=%v ptrs=%+v", p.input.pendingMotion.valid, h1.pointers)
		}

		// Positive isolation: s2 has direct contact on w1, s1 has pendingMotion targeting w2 -> w1.Hide keeps s1's motion.
		w1.Activate()
		s2.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(10), fixed(10)})
		s2.touchEvent(3, nil)
		s1.pointed = w2
		p.input.pendingMotion = pendingPointerMotion{seat: s1, window: w2, x: 60, y: 70, valid: true}
		w1.Hide()
		if !p.input.pendingMotion.valid || p.input.pendingMotion.window != w2 {
			t.Fatalf("hide wrongly cleared unrelated seat pendingMotion: %+v", p.input.pendingMotion)
		}
	})

	t.Run("close_clears_press_owner_with_and_without_input", func(t *testing.T) {
		var moveCalls int
		h := &closeSpyTestHandler{}
		h.region = platform.WindowRegionMove
		w := &window{handler: h, options: platform.WindowOptions{Resizable: true}, top: 77, width: 200, height: 150, current: wlConfigureState{csd: true}}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		origMarshal := p.client.marshal
		p.client.marshal = func(proxy uintptr, op uint32, iface *wlInterface, ver, flags uint32, args *uintptr) uintptr {
			if proxy == w.top && op == 5 {
				moveCalls++
			}
			return origMarshal(proxy, op, iface, ver, flags, args)
		}
		s.touchEvent(0, []uintptr{1, 10, 5, 1, fixed(50), fixed(12)})
		s.touchEvent(3, nil)
		if w.pressSeat != s.proxy || w.pressPointerID <= 0 {
			t.Fatalf("expected touch pressSeat before close: seat=%d ptr=%d", w.pressSeat, w.pressPointerID)
		}
		h.onClosed = func() {
			if w.pressSeat != 0 || w.pressPointerID != 0 || w.pressSerial != 0 {
				t.Fatalf("Closed saw stale press owner: seat=%d ptr=%d serial=%d", w.pressSeat, w.pressPointerID, w.pressSerial)
			}
			w.BeginMove()
		}
		w.Close()
		if moveCalls != 0 {
			t.Fatalf("BeginMove sent xdg_toplevel.move after Close: %d", moveCalls)
		}

		// Minimal platform with p.input == nil still clears press owner fields.
		w2 := &window{p: &Platform{}, handler: &closeSpyTestHandler{}, pressSeat: 9, pressPointerID: 4, pressSerial: 12}
		w2.Close()
		if w2.pressSeat != 0 || w2.pressPointerID != 0 || w2.pressSerial != 0 {
			t.Fatalf("Close with nil input left press owner: seat=%d ptr=%d serial=%d", w2.pressSeat, w2.pressPointerID, w2.pressSerial)
		}
	})
}

type retireSpyHandler struct {
	closeSpyTestHandler
	scrolls       []platform.ScrollEvent
	keys          []platform.KeyEvent
	texts         []string
	preedits      []string
	drags         []platform.ExternalDragEvent
	visibilities  []bool
	titleBarCalls int
	stateCalls    int
	focusedID     string
	onScroll      func(platform.ScrollEvent)
	onKey         func(platform.KeyEvent) bool
	onTitleBar    func()
	onState       func()
	onDrag        func(platform.ExternalDragEvent)
	onPreedit     func(string, int)
	onFocus       func(bool)
}

func (h *retireSpyHandler) Scroll(e platform.ScrollEvent) {
	h.scrolls = append(h.scrolls, e)
	if h.onScroll != nil {
		h.onScroll(e)
	}
}
func (h *retireSpyHandler) Key(e platform.KeyEvent) bool {
	h.keys = append(h.keys, e)
	if h.onKey != nil {
		return h.onKey(e)
	}
	return false
}
func (h *retireSpyHandler) Preedit(e platform.PreeditEvent) {
	h.preedits = append(h.preedits, e.Text)
	if h.onPreedit != nil {
		h.onPreedit(e.Text, e.SelEnd)
	}
}
func (h *retireSpyHandler) IMECommit(e platform.IMECommitEvent) {
	if e.Text != "" {
		h.texts = append(h.texts, e.Text)
	}
}
func (h *retireSpyHandler) TextInputFocused(id string) bool { return h.focusedID == id }
func (h *retireSpyHandler) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (h *retireSpyHandler) TextLines(string) (platform.AccessibleText, bool) {
	return platform.AccessibleText{}, false
}
func (h *retireSpyHandler) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (h *retireSpyHandler) Text(text string)                  { h.texts = append(h.texts, text) }
func (h *retireSpyHandler) Resized(float32, float32, float32) {}

func newMockXKB() *xkbLibrary {
	var symA uint32 = 'a'
	return &xkbLibrary{
		sym:     func(uintptr, uint32) uint32 { return symA },
		layout:  func(uintptr, uint32) uint32 { return 0 },
		repeats: func(uintptr, uint32) int32 { return 1 },
		levelSyms: func(_ uintptr, _, _, _ uint32, out **uint32) int32 {
			*out = &symA
			return 1
		},
		utf32: func(uint32) uint32 { return symA },
		utf8: func(_ uintptr, _ uint32, buf *byte, size uintptr) int32 {
			if size > 0 {
				*buf = 'a'
			}
			return 1
		},
	}
}
func (h *retireSpyHandler) ExternalDrag(_ platform.Window, e platform.ExternalDragEvent) platform.DragOperation {
	h.drags = append(h.drags, e)
	if h.onDrag != nil {
		h.onDrag(e)
	}
	return platform.DragCopy
}
func (h *retireSpyHandler) VisibilityChanged(v bool) { h.visibilities = append(h.visibilities, v) }
func (h *retireSpyHandler) TitleBarChanged() {
	h.titleBarCalls++
	if h.onTitleBar != nil {
		h.onTitleBar()
	}
}
func (h *retireSpyHandler) StateChanged() {
	h.stateCalls++
	if h.onState != nil {
		h.onState()
	}
}
func (h *retireSpyHandler) FocusChanged(v bool) {
	if h.onFocus != nil {
		h.onFocus(v)
	}
}

func TestRetireWindowFenceAndDeferredLeave(t *testing.T) {
	t.Run("multi_seat_hide_blocks_reentrant_inbound_allows_text_input_and_defers_leave", func(t *testing.T) {
		h1 := &retireSpyHandler{focusedID: "f1"}
		h2 := &retireSpyHandler{}
		w1 := &window{handler: h1, width: 200, height: 150, textInput: platform.TextInput{Session: 1, ID: "f1"}, hasTextInput: true}
		w2 := &window{handler: h2, width: 200, height: 150}
		p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
		p.client.version = func(uintptr) uint32 { return 3 }
		s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
		p.input.seats[2] = s2
		s1.pointer, s2.pointer = 201, 202
		s1.keyboard = 301
		p.input.x = newMockXKB()
		s1.state = 1
		s1.keymap = 1
		s1.compose = 0
		s1.repeatRate = time.Hour
		s1.repeatDelay = time.Hour
		s1.textInputProxy = 401
		s1.pinchProxy = 501
		s1.offers = map[uintptr]*selectionOffer{}
		s1.pointed, s2.pointed = w1, w1
		s1.focused = w1
		w1.focused = true
		s1.repeatKey = 38
		s1.repeatEpoch = 7
		s1.timer = time.AfterFunc(time.Hour, func() {})
		defer s1.stopRepeat()
		s1.scroll.active = 1
		s1.pressedButtons = platform.PointerButtonsPrimary
		s2.pressedButtons = platform.PointerButtonsPrimary
		s1.pinchWindow, s1.pinchScale = w1, 1
		s1.drag = seatDragState{window: w1, offer: &selectionOffer{proxy: 601}}
		s1.textWindow = w1
		s1.session = 1
		s1.field = "f1"
		s1.enabledAt = 1
		s1.commits = 1
		s1.batch = textInputBatch{preedit: "dirty"}

		var s1Order []platform.PointerPhase
		var s2LeaveCount int
		reentered := false
		h1.onScroll = func(e platform.ScrollEvent) {
			if e.Phase == platform.ScrollEnd && !e.Pinch && !reentered {
				reentered = true
				if !w1.retiringInput || s1.timer != nil {
					t.Fatalf("expected retiringInput=true and repeat stopped: retiring=%v timer=%v", w1.retiringInput, s1.timer)
				}
				// Application API Activate and SetTextInput remain allowed during retire.
				w1.Activate()
				h1.focusedID = "f2"
				w1.SetTextInput(&platform.TextInput{Session: 2, ID: "f2"})

				// Reentrant inbound events on retiring w1 are fenced.
				s1.pointerEvent(3, []uintptr{50, 50, 0x111, 1}) // Right down -> suppressed debt
				s1.pointerEvent(0, []uintptr{51, 5, fixed(1), fixed(1)})
				s1.pointerEvent(4, []uintptr{52, 0, fixed(10)})
				s1.pointerEvent(6, []uintptr{1})
				s1.pointerEvent(7, []uintptr{52, 0})
				s1.pointerEvent(8, []uintptr{0, 1})
				s1.pointerEvent(9, []uintptr{0, 120})
				s1.scroll = pointerScroll{axes: [2]scrollAxis{{distance: 10}}}
				s1.flushScroll()
				if len(h1.scrolls) != 2 {
					t.Fatalf("reentrant scroll leaked during retire: scrolls=%+v", h1.scrolls)
				}
				s1.pinchEvent(0, []uintptr{53, 53, 5})
				if s1.pinchWindow != nil {
					t.Fatalf("reentrant pinch began during retire: %v", s1.pinchWindow)
				}
				s1.offers[602] = &selectionOffer{proxy: 602}
				s1.dragEnter(54, 5, 1, 1, 602)
				s1.keyboardEvent(1, []uintptr{55, 5, 0})
				prevOrder := s1.serial.order
				s1.keyboardEvent(3, []uintptr{56, 56, 30, 1})
				if s1.serial.order != prevOrder || s1.timer != nil {
					t.Fatalf("keyboardEvent recorded serial or scheduled repeat while retiring: order=%d/%d timer=%v", s1.serial.order, prevOrder, s1.timer)
				}
				s1.repeatTick(s1.repeatEpoch, time.Time{})
				s1.key(38, true, false, time.Time{})
				if len(h1.keys) != 0 || len(h1.texts) != 0 {
					t.Fatalf("keyboard events leaked while retiring: keys=%+v texts=%v", h1.keys, h1.texts)
				}
				s1.textInputEvent(0, []uintptr{5})
				s1.textInputEvent(2, []uintptr{0, 0, 0})
				s1.textInputEvent(3, []uintptr{0})
				s1.textInputEvent(4, []uintptr{1, 1})
				s1.textInputEvent(5, []uintptr{uintptr(s1.commits)})
				if s1.batch != (textInputBatch{}) || len(h1.preedits) != 0 || len(h1.texts) != 0 {
					t.Fatalf("textInputEvent done leaked or left batch: batch=%+v preedits=%v texts=%v", s1.batch, h1.preedits, h1.texts)
				}
				// pointerLeave during Phase 2 defers Leave until after PointerCancel.
				s1.pointerLeave()
			}
		}
		h1.onPointer = func(e platform.PointerEvent) {
			s1Order = append(s1Order, e.Phase)
			if e.Phase == platform.PointerCancel && s2.pointer != 0 && s2LeaveCount == 0 && len(s1Order) >= 3 {
				s2LeaveCount++
				p.input.removeSeat(2)
			}
		}

		w1.Hide()

		if s1.ignoredButtons&platform.PointerButtonsSecondary == 0 || s1.pressedButtons != 0 {
			t.Fatalf("reentrant Right down state wrong: ignored=%#x pressed=%#x", s1.ignoredButtons, s1.pressedButtons)
		}
		if s1.session != 2 || s1.field != "f2" || len(h1.preedits) != 0 {
			t.Fatalf("SetTextInput during retire was blocked or old Preedit fired: session=%d field=%q preedits=%v", s1.session, s1.field, h1.preedits)
		}
		wantOrder := []platform.PointerPhase{
			platform.PointerCancel, platform.PointerLeave, // s1 deferred leave after cancel
			platform.PointerCancel, platform.PointerLeave, // s2 hot-unplug leave after cancel
		}
		if !slices.Equal(s1Order, wantOrder) {
			t.Fatalf("phase 2 cancel/leave ordering wrong: got %v, want %v", s1Order, wantOrder)
		}
		if s1.retiringMouse != nil || w1.retiringInput {
			t.Fatalf("retire defer did not restore guards: retiringMouse=%v retiringInput=%v", s1.retiringMouse, w1.retiringInput)
		}
		if len(h1.drags) != 1 || h1.drags[0].Kind != platform.ExternalDragLeave {
			t.Fatalf("expected single ExternalDragLeave, got %+v", h1.drags)
		}
		if _, ok := p.input.seats[2]; ok {
			t.Fatal("removeSeat did not remove seat 2")
		}
	})

	t.Run("retire_hide_emits_disable_preedit_and_enter_closed_priority_and_short_args", func(t *testing.T) {
		h1, h2 := &retireSpyHandler{focusedID: "f1"}, &retireSpyHandler{}
		w1 := &window{handler: h1, width: 200, height: 150, textInput: platform.TextInput{Session: 1, ID: "f1"}, hasTextInput: true}
		w2 := &window{handler: h2, width: 200, height: 150}
		p, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
		var disableCalls int
		origMarshal := p.client.marshal
		p.client.marshal = func(proxy uintptr, op uint32, iface *wlInterface, ver, flags uint32, args *uintptr) uintptr {
			if proxy == 401 && op == 2 {
				disableCalls++
			}
			return origMarshal(proxy, op, iface, ver, flags, args)
		}
		s.textInputProxy = 401
		s.textWindow = w1
		s.session = 1
		s.field = "f1"
		s.preeditActive = true
		s.enabledAt = 1
		s.commits = 1
		w1.Hide()
		if disableCalls != 1 || !slices.Equal(h1.preedits, []string{""}) {
			t.Fatalf("retireHide IME disable wrong: calls=%d preedits=%v", disableCalls, h1.preedits)
		}

		// Retiring enters targeting a different window clear the old binding without rebinding w1.
		w1.retiringInput = true
		s.pointed, s.focused, s.textWindow = w2, w2, w2
		s.pointerEvent(0, []uintptr{1, 5, fixed(1), fixed(1)})
		s.keyboardEvent(1, []uintptr{2, 5, 0})
		s.textInputEvent(0, []uintptr{5})
		if s.pointed != nil || s.focused != nil || s.textWindow != nil {
			t.Fatalf("different retiring window remained bound: p=%v f=%v t=%v", s.pointed, s.focused, s.textWindow)
		}
		// Closed window wins over retiringInput on all three enter paths.
		w1.closed = true
		s.pointed, s.focused, s.textWindow = w2, w2, w2
		s.pointerEvent(0, []uintptr{3, 5, fixed(1), fixed(1)})
		s.keyboardEvent(1, []uintptr{4, 5, 0})
		s.textInputEvent(0, []uintptr{5})
		if s.pointed != nil || s.focused != nil || s.textWindow != nil {
			t.Fatalf("closed+retiring window did not clear bindings: p=%v f=%v t=%v", s.pointed, s.focused, s.textWindow)
		}
		// pointerLeave callback turning target window retiring prevents rebinding w1.
		w1.closed, w1.retiringInput = false, false
		s.pointed = w2
		h2.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerLeave {
				w1.retiringInput = true
			}
		}
		s.pointerEvent(0, []uintptr{5, 5, fixed(1), fixed(1)})
		if s.pointed != nil {
			t.Fatalf("pointerEvent bound window that became retiring during leave: %v", s.pointed)
		}
		// textInputEvent case 0 tolerates s.p == nil.
		bare := &inputSeat{input: &input{}}
		bare.textInputEvent(0, []uintptr{5})
		// Short args on pinch/keyboard/textInput are ignored safely.
		s.pinchEvent(0, []uintptr{1, 2})
		s.pinchEvent(1, []uintptr{1, 2, 3})
		s.pinchEvent(2, []uintptr{1})
		s.keyboardEvent(1, []uintptr{1})
		s.keyboardEvent(2, []uintptr{1})
		s.keyboardEvent(3, []uintptr{1, 2, 3})
		for _, op := range []uint32{0, 1, 2, 3, 4, 5} {
			s.textInputEvent(op, nil)
		}
		// Repeat tick stops when window is hidden/retiring or input stopped.
		s.focused = w1
		w1.retiringInput = true
		s.repeatEpoch = 3
		s.repeatTick(3, time.Time{})
		if s.repeatEpoch == 3 {
			t.Fatal("repeatTick did not stop repeat for retiring window")
		}
	})
}

func TestPhysicalSuppressionDebtAcrossHideLeaveAndActivate(t *testing.T) {
	h1, h2 := &retireSpyHandler{}, &retireSpyHandler{}
	w1 := &window{handler: h1, width: 200, height: 150}
	w2 := &window{handler: h2, width: 200, height: 150}
	_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
	s.pointer = 201
	s.pointed = w1

	w1.Hide()
	// Down while hidden records physical suppression debt.
	s.pointerEvent(3, []uintptr{1, 10, 0x110, 1})
	if s.ignoredButtons&platform.PointerButtonsPrimary == 0 || s.pressedButtons != 0 {
		t.Fatalf("hidden down did not record suppression debt: ignored=%#x pressed=%#x", s.ignoredButtons, s.pressedButtons)
	}
	// pointerLeave preserves physical suppression debt.
	s.pointerLeave()
	if s.ignoredButtons&platform.PointerButtonsPrimary == 0 {
		t.Fatalf("pointerLeave cleared suppression debt: ignored=%#x", s.ignoredButtons)
	}
	// Switching to w2 (or reactivating w1) and releasing consumes debt with zero orphan PointerUp.
	s.pointerEvent(0, []uintptr{2, 6, fixed(10), fixed(10)})
	h2.pointers = nil
	s.pointerEvent(3, []uintptr{3, 20, 0x110, 0})
	if len(h2.pointers) != 0 || s.ignoredButtons != 0 {
		t.Fatalf("orphan Up leaked after hide+leave+switch: ptrs=%+v ignored=%#x", h2.pointers, s.ignoredButtons)
	}

	// capabilities losing wl_pointer resets physical suppression debt.
	s.pointerEvent(3, []uintptr{4, 30, 0x110, 1}) // delivered
	w1.Activate()
	s.pointerEvent(0, []uintptr{5, 5, fixed(1), fixed(1)})
	w1.Hide()
	s.pointerEvent(3, []uintptr{6, 40, 0x111, 1}) // suppressed
	s.capabilities(0)
	if s.pressedButtons != 0 || s.ignoredButtons != 0 {
		t.Fatalf("capabilities(0) left button state: pressed=%#x ignored=%#x", s.pressedButtons, s.ignoredButtons)
	}
}

func TestHideSurfaceDoubleUnmapGuard(t *testing.T) {
	for _, stage := range []string{"retire_cancel", "title_bar", "state_changed"} {
		t.Run(stage, func(t *testing.T) {
			h := &retireSpyHandler{}
			w := &window{
				handler:     h,
				width:       200,
				height:      150,
				hasBuffer:   true,
				initialSent: true,
				top:         77,
				xdg:         78,
				current:     wlConfigureState{csd: true, fullscreen: true},
			}
			p, s := newDirectTestPlatform(map[uintptr]*window{5: w})
			s.pointed = w
			s.pressedButtons = platform.PointerButtonsPrimary
			unmapCommits := 0
			origMarshal := p.client.marshal
			p.client.marshal = func(proxy uintptr, op uint32, iface *wlInterface, ver, flags uint32, args *uintptr) uintptr {
				if proxy == w.surface && op == 1 {
					unmapCommits++
				}
				return origMarshal(proxy, op, iface, ver, flags, args)
			}
			triggered := false
			rehide := func() {
				if !triggered {
					triggered = true
					w.Activate()
					w.hasBuffer = true
					w.initialSent = true
					w.Hide()
				}
			}
			switch stage {
			case "retire_cancel":
				h.onPointer = func(e platform.PointerEvent) {
					if e.Phase == platform.PointerCancel {
						rehide()
					}
				}
			case "title_bar":
				h.onTitleBar = rehide
			case "state_changed":
				h.onTitleBar = nil
				w.current.csd = false
				h.onState = rehide
			}
			w.Hide()
			if !triggered || unmapCommits != 1 || !slices.Equal(h.visibilities, []bool{true, false}) {
				t.Fatalf("%s double unmap guard failed: triggered=%v unmaps=%d vis=%v", stage, triggered, unmapCommits, h.visibilities)
			}
		})
	}

	// hideSurface with nil platform still clears press owner fields.
	w := &window{pressSeat: 10, pressPointerID: 3, pressSerial: 9}
	w.hideSurface()
	if w.pressSeat != 0 || w.pressPointerID != 0 || w.pressSerial != 0 {
		t.Fatalf("hideSurface with nil platform left press owner: seat=%d ptr=%d serial=%d", w.pressSeat, w.pressPointerID, w.pressSerial)
	}
}

func TestDispatchBatchMotionClosePreservesButtonSuppression(t *testing.T) {
	p, w1, h1, s, _ := newMotionTestHarness(t, 9)
	h2 := &motionOrderRecorder{region: platform.WindowRegionClient}
	w2 := &window{p: p, handler: h2, surface: 6, width: 100, height: 80}
	p.windows[w2.surface] = w2
	ptrFn := registeredListener(t, p, s.pointer)

	ptrFn(0, []uintptr{1, w1.surface, 5 * 256, 5 * 256})
	h1.pointers = nil
	h1.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerMove {
			w1.Close()
		}
	}
	emitted := false
	p.client.dispatchPending = func(uintptr) int32 {
		if !emitted {
			emitted = true
			ptrFn(2, []uintptr{10, 40 * 256, 50 * 256})
			ptrFn(3, []uintptr{11, 12, 0x110, 1})
		}
		return 2
	}
	p.dispatchBatch(0)

	if !w1.closed || s.pressedButtons != 0 || s.ignoredButtons&platform.PointerButtonsPrimary == 0 {
		t.Fatalf("batch motion Close dropped button suppression: closed=%v pressed=%#x ignored=%#x",
			w1.closed, s.pressedButtons, s.ignoredButtons)
	}
	// Release on w2 is swallowed by the recorded suppression debt.
	ptrFn(0, []uintptr{20, w2.surface, 5 * 256, 5 * 256})
	h2.pointers = nil
	ptrFn(3, []uintptr{21, 22, 0x110, 0})
	if len(h2.pointers) != 0 || s.ignoredButtons != 0 {
		t.Fatalf("orphan Up leaked after batch Close: ptrs=%+v ignored=%#x", h2.pointers, s.ignoredButtons)
	}
}

func TestHiddenWindowInputGuardsAndScrollEndPairing(t *testing.T) {
	t.Run("hidden_window_blocks_enter_motion_scroll_cursor_and_pending_gen", func(t *testing.T) {
		p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p, s.pointer)
		w.hidden = true
		w.inputGen = 2

		// Enter + non-batch motion update coordinates without emitting callbacks or cursor requests.
		ptrFn(0, []uintptr{1, w.surface, 10 * 256, 20 * 256})
		ptrFn(2, []uintptr{2, 30 * 256, 40 * 256})
		if len(h.pointers) != 0 || len(*cursorReqs) != 0 || s.xPos != 30 || s.yPos != 40 {
			t.Fatalf("hidden enter/motion polluted output: ptrs=%+v cursors=%v pos=(%v,%v)", h.pointers, *cursorReqs, s.xPos, s.yPos)
		}
		// Axis events and flushScroll clear frame state without emitting scroll events.
		s.pointerEvent(4, []uintptr{3, 0, 256})
		s.pointerEvent(6, []uintptr{1})
		s.pointerEvent(7, []uintptr{3, 0})
		s.pointerEvent(8, []uintptr{0, 1})
		s.pointerEvent(9, []uintptr{0, 120})
		s.scroll = pointerScroll{axes: [2]scrollAxis{{distance: 12}}}
		s.flushScroll()
		s.applyCursor()
		if len(h.scrolls) != 0 || s.scroll != (pointerScroll{}) || len(*cursorReqs) != 0 {
			t.Fatalf("hidden axis/flushScroll/applyCursor polluted state: scrolls=%+v scroll=%+v cursors=%v", h.scrolls, s.scroll, *cursorReqs)
		}

		// Batched motion discards stale pendingMotion when window becomes hidden or inputGen changes.
		p.input.dispatching = true
		w.hidden = false
		s.motion(10, 15*256, 25*256)
		w.hidden = true
		s.motion(11, 55*256, 65*256)
		if p.input.pendingMotion.valid || s.xPos != 55 || s.yPos != 65 {
			t.Fatalf("hidden batch motion kept pending: valid=%v pos=(%v,%v)", p.input.pendingMotion.valid, s.xPos, s.yPos)
		}
		w.hidden = false
		s.motion(12, 16*256, 26*256)
		w.inputGen++
		s.motion(13, 75*256, 85*256)
		if !p.input.pendingMotion.valid || p.input.pendingMotion.x != 75 || p.input.pendingMotion.y != 85 || len(h.pointers) != 0 {
			t.Fatalf("stale windowGen pending motion was not discarded before replacement: valid=%v pos=(%v,%v) ptrs=%+v",
				p.input.pendingMotion.valid, p.input.pendingMotion.x, p.input.pendingMotion.y, h.pointers)
		}
		w.inputGen++
		p.input.flushPendingMotion(false)
		if len(h.pointers) != 0 || p.input.pendingMotion.valid {
			t.Fatalf("flushPendingMotion leaked stale windowGen motion: valid=%v ptrs=%+v", p.input.pendingMotion.valid, h.pointers)
		}
		p.input.dispatching = false
	})

	t.Run("same_frame_scroll_begin_hide_emits_single_paired_scroll_end", func(t *testing.T) {
		h := &retireSpyHandler{}
		w := &window{handler: h, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		s.version = 9
		s.pointed = w
		h.onScroll = func(e platform.ScrollEvent) {
			if e.Phase == platform.ScrollBegin {
				w.Hide()
			}
		}
		s.pointerEvent(6, []uintptr{1}) // finger
		s.pointerEvent(4, []uintptr{1, 0, fixed(10)})
		s.pointerEvent(7, []uintptr{1, 0}) // axis_stop in same frame -> end=true
		s.flushScroll()

		if len(h.scrolls) != 2 || h.scrolls[0].Phase != platform.ScrollBegin ||
			h.scrolls[1].Phase != platform.ScrollEnd || s.scroll.active != 0 {
			t.Fatalf("scroll begin+stop hide emitted wrong sequence: scrolls=%+v active=%d", h.scrolls, s.scroll.active)
		}
	})
}

func TestMouseButtonControllerAndRetirePanicRecovery(t *testing.T) {
	t.Run("orphan_release_cancel_all_and_direct_and_caption_guards", func(t *testing.T) {
		h1, h2 := &retireSpyHandler{}, &retireSpyHandler{}
		w1 := &window{handler: h1, width: 200, height: 150}
		w2 := &window{handler: h2, width: 200, height: 150}
		p, s1 := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
		s2 := &inputSeat{input: p.input, proxy: 101, version: 10}
		p.input.seats[2] = s2
		s1.pointer = 201

		// Orphan release with nil pointed and with hidden pointed and zero pressedButtons.
		s1.pointed = nil
		s1.pointerEvent(3, []uintptr{1, 10, 0x110, 0})
		s1.pointed = w1
		w1.hidden = true
		s1.pointerEvent(3, []uintptr{2, 11, 0x110, 0})
		w1.hidden = false
		if len(h1.pointers) != 0 {
			t.Fatalf("orphan Up leaked: %+v", h1.pointers)
		}

		// pendingMotion flushed directly in pointerEvent case 3.
		p.input.pendingMotion = pendingPointerMotion{seat: s1, window: w1, windowGen: w1.inputGen, x: 12, y: 13, valid: true}
		s1.pointerEvent(3, []uintptr{3, 12, 0x110, 1})
		if p.input.pendingMotion.valid || s1.pressedButtons != platform.PointerButtonsPrimary {
			t.Fatalf("case 3 did not flush pendingMotion and record down: valid=%v pressed=%#x",
				p.input.pendingMotion.valid, s1.pressedButtons)
		}

		// PointerCancel with PointerButtonNone clears all held buttons.
		s1.dispatchPointer(0, platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone})
		if s1.pressedButtons != 0 {
			t.Fatalf("cancel-all left pressedButtons=%#x", s1.pressedButtons)
		}

		// Direct dispatchPointer guards during active touch and cross-seat caption grab.
		s1.touchEvent(0, []uintptr{4, 13, 5, 1, fixed(5), fixed(5)})
		s1.touchEvent(3, nil)
		h1.pointers = nil
		s1.dispatchPointer(5, platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary})
		s1.dispatchPointer(6, platform.PointerEvent{Phase: platform.PointerUp, Button: platform.PointerButtonPrimary})
		s1.dispatchPointer(0, platform.PointerEvent{Phase: platform.PointerMove})
		if len(h1.pointers) != 0 || s1.ignoredButtons != 0 {
			t.Fatalf("direct suppressed down+up leaked or left ignoredButtons: ptrs=%+v ignored=%#x", h1.pointers, s1.ignoredButtons)
		}
		s1.touchEvent(1, []uintptr{7, 14, 1})
		s1.touchEvent(3, nil)
		s2.setCaptionGrab(w1, 0)
		s1.dispatchPointer(8, platform.PointerEvent{Phase: platform.PointerDown, Button: platform.PointerButtonPrimary})
		if s1.ignoredButtons&platform.PointerButtonsPrimary == 0 {
			t.Fatalf("cross-seat caption grab did not suppress down: ignored=%#x", s1.ignoredButtons)
		}
		s2.releaseCaptionGrab(w1, 0)
		s1.resetMouseButtons()

		// pointerLeave callback rebinding s.pointed to retiring w1 triggers post-leave guard.
		s1.pointed = w2
		w1.retiringInput = false
		h1.pointers = nil
		h2.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerLeave {
				w1.retiringInput = true
				s1.pointed = w1
			}
		}
		s1.pointerEvent(0, []uintptr{9, 5, fixed(1), fixed(1)})
		if s1.pointed != w1 || len(h1.pointers) != 0 {
			t.Fatalf("post-leave retiring guard failed: pointed=%v ptrs=%+v", s1.pointed, h1.pointers)
		}
		w1.retiringInput = false

		// Stopped platform drops button events in both pointerEvent case 3 and listenPointer case 3.
		p.advanceLifecycle(lifecycleShuttingDown)
		s1.pointerEvent(3, []uintptr{10, 15, 0x110, 1})
		p.lifecycle.Store(uint32(lifecycleActive))
		if s1.pressedButtons != 0 || s1.ignoredButtons != 0 {
			t.Fatalf("stopped pointerEvent case 3 mutated state: pressed=%#x ignored=%#x", s1.pressedButtons, s1.ignoredButtons)
		}

		p2, w3, _, s3, _ := newMotionTestHarness(t, 9)
		ptrFn := registeredListener(t, p2, s3.pointer)
		p2.advanceLifecycle(lifecycleShuttingDown)
		ptrFn(3, []uintptr{11, 16, 0x110, 1})
		if s3.pressedButtons != 0 || s3.ignoredButtons != 0 || w3.pressSeat != 0 {
			t.Fatalf("stopped listenPointer case 3 mutated state: pressed=%#x ignored=%#x", s3.pressedButtons, s3.ignoredButtons)
		}
	})

	t.Run("retire_window_panic_restores_guards", func(t *testing.T) {
		h := &retireSpyHandler{}
		w := &window{handler: h, width: 200, height: 150}
		_, s := newDirectTestPlatform(map[uintptr]*window{5: w})
		s.pointed = w
		s.pressedButtons = platform.PointerButtonsPrimary
		h.onPointer = func(e platform.PointerEvent) {
			if e.Phase == platform.PointerCancel {
				panic("simulated callback panic")
			}
		}
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("expected callback panic")
				}
			}()
			w.Hide()
		}()
		if s.retiringMouse != nil || w.retiringInput {
			t.Fatalf("panic leaked retire guards: retiringMouse=%v retiringInput=%v", s.retiringMouse, w.retiringInput)
		}
	})
}

func TestRetireMouseHeldTransfersDebt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		action     func(w1 *window, s *inputSeat)
		reactivate bool
	}{
		{name: "hide_reactivate", action: func(w1 *window, _ *inputSeat) { w1.Hide() }, reactivate: true},
		{name: "hide_switch_w2", action: func(w1 *window, _ *inputSeat) { w1.Hide() }},
		{name: "close_switch_w2", action: func(w1 *window, _ *inputSeat) { w1.Close() }},
		{name: "pointer_leave_switch_w2", action: func(_ *window, s *inputSeat) { s.pointerLeave() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h1, h2 := &retireSpyHandler{}, &retireSpyHandler{}
			w1 := &window{handler: h1, width: 200, height: 150, initialSent: true}
			w2 := &window{handler: h2, width: 200, height: 150, initialSent: true}
			_, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
			s.pointer = 201

			s.pointerEvent(0, []uintptr{1, 5, fixed(10), fixed(10)})
			s.pointerEvent(3, []uintptr{2, 10, 0x110, 1})
			if s.pressedButtons != platform.PointerButtonsPrimary || s.ignoredButtons != 0 {
				t.Fatalf("down failed: pressed=%#x ignored=%#x", s.pressedButtons, s.ignoredButtons)
			}

			tc.action(w1, s)
			if s.pressedButtons != 0 || s.ignoredButtons != platform.PointerButtonsPrimary {
				t.Fatalf("retireMouseHeld did not transfer debt: pressed=%#x ignored=%#x", s.pressedButtons, s.ignoredButtons)
			}

			targetH := h2
			if tc.reactivate {
				w1.Activate()
				s.pointerEvent(0, []uintptr{3, 5, fixed(10), fixed(10)})
				targetH = h1
			} else {
				s.pointerEvent(0, []uintptr{3, 6, fixed(10), fixed(10)})
			}
			targetH.pointers = nil
			s.pointerEvent(3, []uintptr{4, 20, 0x110, 0})
			if len(targetH.pointers) != 0 || s.ignoredButtons != 0 || s.pressedButtons != 0 {
				t.Fatalf("orphan Up leaked after %s: ptrs=%+v pressed=%#x ignored=%#x",
					tc.name, targetH.pointers, s.pressedButtons, s.ignoredButtons)
			}
		})
	}
}

func TestKeyboardVisibleInputFenceAndRepeatStop(t *testing.T) {
	h1, h2 := &retireSpyHandler{}, &retireSpyHandler{}
	w1 := &window{handler: h1, width: 200, height: 150, initialSent: true}
	w2 := &window{handler: h2, width: 200, height: 150, initialSent: true}
	p, s := newDirectTestPlatform(map[uintptr]*window{5: w1, 6: w2})
	p.input.x = newMockXKB()
	s.keyboard = 301
	s.state = 1
	s.keymap = 1
	s.compose = 0
	s.repeatRate = time.Hour
	s.repeatDelay = time.Hour
	defer s.stopRepeat()

	// Hidden window enter keeps same binding without FocusChanged, clears different binding.
	w1.hidden = true
	s.focused = w1
	s.keyboardEvent(1, []uintptr{1, 5, 0})
	if s.focused != w1 {
		t.Fatalf("hidden same-window enter dropped focus: %v", s.focused)
	}
	s.focused = w2
	s.keyboardEvent(1, []uintptr{2, 5, 0})
	if s.focused != nil {
		t.Fatalf("hidden different-window enter did not clear old focus: %v", s.focused)
	}
	// Stopped platform ignores keyboard enter, key down, and repeat ticks without leaking timers.
	s.focused = nil
	prevOrder := s.serial.order
	p.advanceLifecycle(lifecycleShuttingDown)
	s.keyboardEvent(1, []uintptr{3, 6, 0})
	p.lifecycle.Store(uint32(lifecycleActive))
	if s.focused != nil || s.serial.order != prevOrder {
		t.Fatalf("stopped enter mutated focus/serial: focused=%v order=%d/%d", s.focused, s.serial.order, prevOrder)
	}
	s.focused = w2
	s.timer = nil
	prevEpoch := s.repeatEpoch
	prevOrder = s.serial.order
	p.advanceLifecycle(lifecycleShuttingDown)
	s.keyboardEvent(3, []uintptr{31, 10, 30, 1})
	if s.serial.order != prevOrder || s.timer != nil || s.repeatEpoch != prevEpoch || len(h2.keys) != 0 {
		p.lifecycle.Store(uint32(lifecycleActive))
		t.Fatalf("stopped key down mutated state: order=%d/%d timer=%v epoch=%d/%d keys=%+v",
			s.serial.order, prevOrder, s.timer, s.repeatEpoch, prevEpoch, h2.keys)
	}
	s.repeatKey = 38
	s.repeatEpoch = 11
	s.timer = time.AfterFunc(time.Hour, func() {})
	s.repeatTick(11, time.Time{})
	p.lifecycle.Store(uint32(lifecycleActive))
	if s.timer != nil || s.repeatEpoch == 11 || len(h2.keys) != 0 {
		t.Fatalf("stopped repeatTick did not stop repeat: timer=%v epoch=%d keys=%+v", s.timer, s.repeatEpoch, h2.keys)
	}

	// Hidden window blocks key down serial/repeat/Key/Text, while release still stops repeat.
	s.focused = w1
	s.timer = nil
	s.repeatEpoch = 4
	prevOrder = s.serial.order
	s.keyboardEvent(3, []uintptr{4, 10, 30, 1})
	if s.serial.order != prevOrder || s.timer != nil || s.repeatEpoch != 4 || len(h1.keys) != 0 || len(h1.texts) != 0 {
		t.Fatalf("hidden key down leaked: order=%d/%d timer=%v epoch=%d keys=%+v texts=%v",
			s.serial.order, prevOrder, s.timer, s.repeatEpoch, h1.keys, h1.texts)
	}
	s.repeatKey = 38
	s.timer = time.AfterFunc(time.Hour, func() {})
	s.keyboardEvent(3, []uintptr{5, 11, 30, 0})
	if s.timer != nil || s.repeatEpoch == 4 {
		t.Fatalf("release on hidden window did not stop repeat: timer=%v epoch=%d", s.timer, s.repeatEpoch)
	}

	// repeatTick stops immediately when window is hidden.
	s.repeatKey = 38
	s.repeatEpoch = 7
	s.timer = time.AfterFunc(time.Hour, func() {})
	s.repeatTick(7, time.Time{})
	if s.timer != nil || s.repeatEpoch == 7 || len(h1.keys) != 0 {
		t.Fatalf("repeatTick fired on hidden window: timer=%v epoch=%d keys=%+v", s.timer, s.repeatEpoch, h1.keys)
	}

	// Key callback calling Hide blocks fallback Text and stops post-key repeat scheduling.
	w1.hidden = false
	s.repeatKey = 38
	s.repeatEpoch = 9
	s.timer = nil
	h1.onKey = func(platform.KeyEvent) bool {
		w1.hidden = true
		return false
	}
	s.repeatTick(9, time.Time{})
	if len(h1.keys) != 1 || len(h1.texts) != 0 || s.timer != nil || s.repeatEpoch == 9 {
		t.Fatalf("Key hide did not block fallback Text and stop repeat: keys=%+v texts=%v timer=%v epoch=%d",
			h1.keys, h1.texts, s.timer, s.repeatEpoch)
	}

	// Positive control: visible window emits fallback Text when Key returns false.
	w1.hidden = false
	h1.keys, h1.texts = nil, nil
	h1.onKey = nil
	s.key(38, true, false, time.Time{})
	if len(h1.keys) != 1 || !slices.Equal(h1.texts, []string{"a"}) {
		t.Fatalf("visible key did not emit fallback Text: keys=%+v texts=%v", h1.keys, h1.texts)
	}
}

func TestCursorReplayOnActivateAndRegionAtGuards(t *testing.T) {
	p, w, h, s, cursorReqs := newMotionTestHarness(t, 9)
	w.initialSent = true
	ptrFn := registeredListener(t, p, s.pointer)

	// Enter establishes initial default cursor.
	ptrFn(0, []uintptr{1, w.surface, 20 * 256, 20 * 256})
	if s.appliedShape != shapeDefault || len(*cursorReqs) != 1 {
		t.Fatalf("initial enter cursor wrong: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}

	// SetCursor while hidden clears appliedShape with zero wire request; Activate replays the new cursor.
	*cursorReqs = nil
	w.Hide()
	w.SetCursor(platform.CursorPointer)
	if s.appliedShape != 0 || len(*cursorReqs) != 0 {
		t.Fatalf("hidden SetCursor sent request or kept shape: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}
	w.Activate()
	if s.appliedShape != shapePointer || len(*cursorReqs) != 1 || (*cursorReqs)[0][1] != uintptr(shapePointer) {
		t.Fatalf("Activate did not replay pending cursor: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}

	// SetCursor during retireWindow replays after retire completes normally.
	*cursorReqs = nil
	s.pressedButtons = platform.PointerButtonsPrimary
	replayed := false
	h.onPointer = func(e platform.PointerEvent) {
		if e.Phase == platform.PointerCancel && !replayed {
			replayed = true
			w.Activate()
			w.SetCursor(platform.CursorText)
			if len(*cursorReqs) != 0 || s.appliedShape != 0 {
				t.Fatalf("SetCursor during retiringInput emitted early request: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
			}
		}
	}
	w.Hide()
	if s.appliedShape != shapeText || len(*cursorReqs) != 1 || (*cursorReqs)[0][1] != uintptr(shapeText) {
		t.Fatalf("retireWindow exit did not replay cursor: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}
	h.onPointer = nil

	// WindowRegionAt hiding the window drops stale cursor request and clears appliedShape.
	s.xPos, s.yPos = 99, 40 // right resize edge
	*cursorReqs = nil
	spy := &retireSpyHandler{}
	w.handler = spy
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		w.hidden = true
		return platform.WindowRegionClient
	}
	s.applyCursor()
	if s.appliedShape != 0 || len(*cursorReqs) != 0 {
		t.Fatalf("WindowRegionAt hide leaked cursor request: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}

	// WindowRegionAt dropping wl_pointer capability drops stale cursor request without theme fallback.
	w.hidden = false
	p.reportedCursorFailure = false
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		s.capabilities(0)
		return platform.WindowRegionClient
	}
	s.applyCursor()
	if len(*cursorReqs) != 0 || p.reportedCursorFailure {
		t.Fatalf("WindowRegionAt capabilities(0) leaked cursor request or theme fallback: reqs=%v failure=%v", *cursorReqs, p.reportedCursorFailure)
	}

	// WindowRegionAt stopping platform or clearing s.pointed with active cursorDevice drops stale request.
	s.pointer = 3
	s.cursorDevice = 17
	s.pointed = w
	s.xPos, s.yPos = 99, 40
	s.appliedShape = 0
	*cursorReqs = nil
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		p.advanceLifecycle(lifecycleShuttingDown)
		return platform.WindowRegionClient
	}
	s.applyCursor()
	p.lifecycle.Store(uint32(lifecycleActive))
	if len(*cursorReqs) != 0 || s.appliedShape != 0 {
		t.Fatalf("WindowRegionAt shutdown leaked cursor request: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		s.pointed = nil
		return platform.WindowRegionClient
	}
	s.applyCursor()
	s.pointed = w
	if len(*cursorReqs) != 0 || s.appliedShape != 0 {
		t.Fatalf("WindowRegionAt focus change leaked cursor request: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}

	// WindowRegionAt returning non-client/move clears edge and reads updated w.cursor.
	s.xPos, s.yPos = 99, 40
	s.appliedShape = 0
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		w.cursor = platform.CursorPointer
		return platform.WindowRegionClose
	}
	s.applyCursor()
	if s.appliedShape != shapePointer || len(*cursorReqs) != 1 || (*cursorReqs)[0][1] != uintptr(shapePointer) {
		t.Fatalf("WindowRegionAt Close did not clear resize edge and apply updated cursor: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}

	// WindowRegionAt returning client recomputes resize edge (both keeping east edge and dropping edge when maximized).
	*cursorReqs = nil
	s.appliedShape = 0
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		return platform.WindowRegionClient
	}
	s.applyCursor()
	if s.appliedShape != shapeEast || len(*cursorReqs) != 1 || (*cursorReqs)[0][1] != uintptr(shapeEast) {
		t.Fatalf("WindowRegionAt Client did not apply east resize cursor: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}
	*cursorReqs = nil
	s.appliedShape = 0
	spy.onRegionAt = func(float32, float32) platform.WindowRegion {
		w.current.maximized = true
		return platform.WindowRegionClient
	}
	s.applyCursor()
	w.current.maximized = false
	if s.appliedShape != shapePointer || len(*cursorReqs) != 1 || (*cursorReqs)[0][1] != uintptr(shapePointer) {
		t.Fatalf("WindowRegionAt maximize did not recompute resize edge: shape=%d reqs=%v", s.appliedShape, *cursorReqs)
	}

	// SetCursor on window with nil platform does not panic.
	bare := &window{}
	bare.SetCursor(platform.CursorText)
	if bare.cursor != platform.CursorText {
		t.Fatalf("bare SetCursor did not store cursor: %v", bare.cursor)
	}
}
