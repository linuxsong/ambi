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
