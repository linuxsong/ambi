//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestCursorShapeUsesPointerEnterSerial(t *testing.T) {
	var requests [][2]uintptr
	p := &Platform{client: &client{
		version: func(uintptr) uint32 { return 1 },
		marshal: func(proxy uintptr, op uint32, _ *wlInterface, _, _ uint32, args *uintptr) uintptr {
			if proxy != 17 || op != 1 {
				t.Fatalf("unexpected cursor request %d on %d", op, proxy)
			}
			requests = append(requests, *(*[2]uintptr)(unsafe.Pointer(args)))
			return 0
		},
	}}
	h := &windowRegionRecorder{}
	w := &window{p: p, handler: h, current: wlConfigureState{csd: true}, width: 100, height: 80, options: platform.WindowOptions{Resizable: true}}
	p.windows = map[uintptr]*window{5: w}
	p.input = &input{p: p, seats: make(map[uint32]*inputSeat)}
	s := &inputSeat{input: p.input, pointer: 3}
	s.cursorDevice = 17
	p.input.seats[1] = s
	w.SetCursor(platform.CursorText)
	s.pointerEvent(0, []uintptr{42, 5, 50 * 256, 40 * 256})
	w.SetCursor(platform.CursorGrab)
	s.pointerEvent(2, []uintptr{0, 99 * 256, 79 * 256})
	s.pointerEvent(2, []uintptr{0, 98 * 256, 79 * 256})
	s.pointerEvent(1, []uintptr{43, 5})
	w.SetCursor(platform.CursorPointer)
	s.pointerEvent(0, []uintptr{44, 5, 50 * 256, 40 * 256})
	want := [][2]uintptr{{42, 9}, {42, 16}, {42, 23}, {44, 4}}
	if !slices.Equal(requests, want) {
		t.Fatalf("cursor requests = %v, want %v", requests, want)
	}
}

func TestCursorThemePriorityAndScale(t *testing.T) {
	p := &Platform{}
	t.Setenv("XCURSOR_THEME", "")
	t.Setenv("XCURSOR_SIZE", "")
	if got := p.cursorTheme(1.5); got != (cursorThemeKey{"default", 36}) {
		t.Fatalf("default at 1.5x = %+v", got)
	}
	p.settings.CursorTheme, p.settings.CursorSize = "portal", 32
	if got := p.cursorTheme(1.25); got != (cursorThemeKey{"portal", 40}) {
		t.Fatalf("portal at 1.25x = %+v", got)
	}
	t.Setenv("XCURSOR_THEME", "override")
	t.Setenv("XCURSOR_SIZE", "20")
	if got := p.cursorTheme(1.5); got != (cursorThemeKey{"override", 30}) {
		t.Fatalf("environment at 1.5x = %+v", got)
	}
}
