//go:build linux && !android && (amd64 || arm64)

package inputinject

import (
	"testing"
	"unsafe"
)

func TestChooseXWindow(t *testing.T) {
	var attrs xWindowAttributes
	if unsafe.Sizeof(attrs) != 136 || unsafe.Offsetof(attrs.mapState) != 92 {
		t.Fatal("XWindowAttributes layout does not match Xlib LP64")
	}
	visible := xCandidate{1, 0, false, "app", isViewable}
	hidden := xCandidate{2, 0, false, "app", 0}
	other := xCandidate{3, 0, false, "app", isViewable}
	target := xCandidate{4, 42, true, "app", isViewable}
	foreign := xCandidate{5, 7, true, "app", isViewable}
	for _, tc := range []struct {
		name     string
		windows  []xCandidate
		title    string
		fallback bool
		want     uint64
		err      error
	}{
		{"only visible", []xCandidate{hidden, visible}, "", true, 1, nil},
		{"same title", []xCandidate{visible, other}, "app", true, 0, errAmbiguous},
		{"hidden parent", []xCandidate{{6, 42, true, "app", 1}}, "", true, 0, ErrNoWindow},
		{"prefer PID", []xCandidate{visible, other, foreign, target}, "app", true, 4, nil},
		{"foreign PID", []xCandidate{foreign}, "app", true, 0, ErrNoWindow},
		{"wrong title", []xCandidate{target}, "other", true, 0, ErrNoWindow},
		{"shared display", []xCandidate{visible}, "app", false, 0, ErrNoWindow},
		{"shared with PID", []xCandidate{visible, target}, "", false, 4, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := chooseXWindow(tc.windows, 42, tc.title, tc.fallback)
			if got != tc.want || err != tc.err {
				t.Fatalf("window = %d, %v; want %d, %v", got, err, tc.want, tc.err)
			}
		})
	}
}

func TestX11TitleFallback(t *testing.T) {
	for _, key := range []string{"WAYLAND_DISPLAY", "WAYLAND_SOCKET", "AMBI_X11_TESTS", "AMBI_LOAD_TESTS", "AMBI_WPE_GUI_STRICT", "XAUTHORITY"} {
		t.Setenv(key, "")
	}
	t.Setenv("DISPLAY", ":97")
	t.Setenv("AMBI_WINDOW_BACKEND", "x11")
	t.Setenv("AMBI_GUI_TESTS", "1")
	check := func(want bool, wantErr error) {
		t.Helper()
		if got, err := x11TitleFallback(); got != want || err != wantErr {
			t.Fatalf("title fallback = %t, %v; want %t, %v", got, err, want, wantErr)
		}
	}
	check(false, nil)
	t.Setenv("AMBI_LOAD_TESTS", "1")
	check(false, nil)
	t.Setenv("XAUTHORITY", "/tmp/xvfb-run.test/Xauthority")
	check(true, nil)
	t.Setenv("AMBI_LOAD_TESTS", "")
	t.Setenv("AMBI_WPE_GUI_STRICT", "1")
	check(true, nil)
	t.Setenv("AMBI_WPE_GUI_STRICT", "")
	t.Setenv("AMBI_X11_TESTS", "1")
	t.Setenv("AMBI_WINDOW_BACKEND", "auto")
	check(true, nil)
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	check(false, nil)
	t.Setenv("AMBI_WINDOW_BACKEND", "wayland")
	check(false, ErrUnsupported)
	t.Setenv("AMBI_WINDOW_BACKEND", "x11")
	t.Setenv("WAYLAND_DISPLAY", "")
	t.Setenv("WAYLAND_SOCKET", "4")
	check(false, nil)
	t.Setenv("AMBI_WINDOW_BACKEND", "auto")
	t.Setenv("DISPLAY", "")
	check(false, ErrUnsupported)
}
