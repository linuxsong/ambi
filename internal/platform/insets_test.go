package platform

import "testing"

type fakeLimitsAndInsetsWindow struct {
	minW, minH, maxW, maxH float32
	insets                 WindowInsets
}

func (f *fakeLimitsAndInsetsWindow) SetSizeLimits(minW, minH, maxW, maxH float32) {
	f.minW, f.minH, f.maxW, f.maxH = NormalizeSizeLimits(minW, minH, maxW, maxH)
}

func (f *fakeLimitsAndInsetsWindow) WindowInsets() WindowInsets {
	return f.insets
}

type fakeInsetsHandler struct {
	got []WindowInsets
}

func (h *fakeInsetsHandler) InsetsChanged(insets WindowInsets) {
	h.got = append(h.got, insets)
}

func TestPlatformInsetsAndSizeLimitsContracts(t *testing.T) {
	var slw SizeLimitsWindow = &fakeLimitsAndInsetsWindow{}
	slw.SetSizeLimits(300, 200, 250, 400)
	fw := slw.(*fakeLimitsAndInsetsWindow)
	if fw.minW != 300 || fw.minH != 200 || fw.maxW != 300 || fw.maxH != 400 {
		t.Fatalf("normalized size limits = (%v, %v, %v, %v), want (300, 200, 300, 400)", fw.minW, fw.minH, fw.maxW, fw.maxH)
	}

	want := WindowInsets{
		SafeArea: EdgeInsets{Top: 44, Right: 8, Bottom: 34, Left: 8},
		Keyboard: EdgeInsets{Bottom: 260},
	}
	fw.insets = want
	var src WindowInsetsSource = fw
	if got := src.WindowInsets(); got != want {
		t.Fatalf("WindowInsets() = %+v, want %+v", got, want)
	}

	var handler InsetsHandler = &fakeInsetsHandler{}
	handler.InsetsChanged(want)
	fh := handler.(*fakeInsetsHandler)
	if len(fh.got) != 1 || fh.got[0] != want {
		t.Fatalf("InsetsChanged got %+v, want [%+v]", fh.got, want)
	}
}
