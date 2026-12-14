//go:build windows

package win32

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type openingFocusHandler struct {
	platform.Handler
	changed func(bool)
}

func (h openingFocusHandler) FocusChanged(focused bool) { h.changed(focused) }

func TestOpeningFocusWaitsForWindowOwner(t *testing.T) {
	for _, tc := range []struct {
		name       string
		duringShow bool
		beforePost func(*window)
		want       []bool
	}{
		{"CreateWindowExW", false, nil, []bool{true}},
		{"ShowWindow", true, nil, []bool{true}},
		{"lost", true, func(w *window) { w.handle(wmKillFocus, 0, 0) }, nil},
		{"closed", true, func(w *window) { w.closed = true }, nil},
		{"repeated", true, func(w *window) { w.handle(wmSetFocus, 0, 0) }, []bool{true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &plat{}
			var owner *window
			var got []bool
			h := openingFocusHandler{changed: func(focused bool) {
				if owner == nil {
					t.Fatal("focus callback before the caller acquired the window")
				}
				got = append(got, focused)
			}}
			w := &window{p: p, h: h, opening: true, ready: tc.duringShow}
			w.handle(wmSetFocus, 0, 0)
			p.runPosted() // A nested loop during ShowWindow must not deliver focus.
			w.ready = true
			w.finishOpening()
			owner = w
			if tc.beforePost != nil {
				tc.beforePost(w)
			}
			p.runPosted()
			if !slices.Equal(got, tc.want) {
				t.Fatalf("focus callbacks = %v, want %v", got, tc.want)
			}
		})
	}
}
