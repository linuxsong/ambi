package win32

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32PointerButtonMapping(t *testing.T) {
	cases := []struct {
		msg    uint32
		wParam uintptr
		want   platform.PointerButton
		ok     bool
	}{
		{wmLButtonDown, 0, platform.PointerButtonPrimary, true},
		{wmLButtonUp, 0, platform.PointerButtonPrimary, true},
		{wmRButtonDown, 0, platform.PointerButtonSecondary, true},
		{wmRButtonUp, 0, platform.PointerButtonSecondary, true},
		{wmMButtonDown, 0, platform.PointerButtonMiddle, true},
		{wmMButtonUp, 0, platform.PointerButtonMiddle, true},
		{wmXButtonDown, uintptr(xbutton1) << 16, platform.PointerButtonBack, true},
		{wmXButtonUp, uintptr(xbutton1) << 16, platform.PointerButtonBack, true},
		{wmXButtonDown, uintptr(xbutton2) << 16, platform.PointerButtonForward, true},
		{wmXButtonUp, uintptr(xbutton2) << 16, platform.PointerButtonForward, true},
		{wmNCXButtonDown, uintptr(xbutton1) << 16, platform.PointerButtonBack, true},
		{wmNCXButtonUp, uintptr(xbutton2) << 16, platform.PointerButtonForward, true},
		{wmXButtonDown, 0, platform.PointerButtonNone, false},
		{wmXButtonDown, uintptr(3) << 16, platform.PointerButtonNone, false},
		{wmMouseMove, 0, platform.PointerButtonNone, false},
	}
	for _, tc := range cases {
		got, ok := win32PointerButton(tc.msg, tc.wParam)
		if ok != tc.ok || got != tc.want {
			t.Errorf("win32PointerButton(%#x, %#x) = (%v, %v), want (%v, %v)",
				tc.msg, tc.wParam, got, ok, tc.want, tc.ok)
		}
	}
}
