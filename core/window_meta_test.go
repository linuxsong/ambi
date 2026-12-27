package core

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

type fakeMetaPlat struct {
	fakeCursorPlat
	state     platform.WindowState
	setSizes  []Size
	setLimits [][4]float32
	titles    []string
}

func newFakeMetaPlat() *fakeMetaPlat {
	return &fakeMetaPlat{
		fakeCursorPlat: *newFakeCursorPlat(),
		state:          platform.WindowStateNormal,
	}
}

func (f *fakeMetaPlat) SetTitle(title string) {
	f.title = title
	f.titles = append(f.titles, title)
}

func (f *fakeMetaPlat) SetSize(w, h float32) {
	f.setSizes = append(f.setSizes, Size{Width: w, Height: h})
}

func (f *fakeMetaPlat) NormalSize() (width, height float32) { return f.width, f.height }
func (f *fakeMetaPlat) State() platform.WindowState         { return f.state }
func (f *fakeMetaPlat) SetMaximized(bool)                   {}
func (f *fakeMetaPlat) SetFullScreen(bool)                  {}
func (f *fakeMetaPlat) Placement() string                   { return "" }

func (f *fakeMetaPlat) SetSizeLimits(minW, minH, maxW, maxH float32) {
	f.setLimits = append(f.setLimits, [4]float32{minW, minH, maxW, maxH})
}

func TestWindowMetaTitleLimitsAndADR066StateContract(t *testing.T) {
	t.Run("window_state_string_and_normalize", func(t *testing.T) {
		cases := []struct {
			st   WindowState
			want string
		}{
			{WindowStateNormal, "Normal"},
			{WindowStateMaximized, "Maximized"},
			{WindowStateFullScreen, "FullScreen"},
			{WindowStateMinimized, "Minimized"},
			{WindowState(99), "WindowState(unknown)"},
		}
		for _, tc := range cases {
			if got := tc.st.String(); got != tc.want {
				t.Fatalf("WindowState(%d).String() = %q, want %q", tc.st, got, tc.want)
			}
		}
		if normalizeWindowState(uint8(WindowStateFullScreen)) != WindowStateFullScreen {
			t.Fatal("normalizeWindowState valid value mismatch")
		}
		if normalizeWindowState(99) != WindowStateNormal {
			t.Fatal("normalizeWindowState out-of-range must fall back to Normal")
		}
	})

	t.Run("headless_title_size_limits_and_strict_adr066_state", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 400, 300)
		defer hc.Close()
		w := hc.win

		// Initial getters.
		if w.Title() != "" || w.Size() != (Size{Width: 400, Height: 300}) || w.Scale() != 1 {
			t.Fatalf("initial meta: title=%q size=%+v scale=%v", w.Title(), w.Size(), w.Scale())
		}
		if w.MinSize() != (Size{}) || w.MaxSize() != (Size{}) {
			t.Fatalf("initial limits: min=%+v max=%+v", w.MinSize(), w.MaxSize())
		}

		// SetTitle update and same-value idempotency.
		w.SetTitle("Editor")
		w.SetTitle("Editor")
		if w.Title() != "Editor" {
			t.Fatalf("Title() = %q, want Editor", w.Title())
		}

		// SetSizeLimits normalizes invalid/inverted values and clamps current Normal viewport.
		nan := float32(math.NaN())
		w.SetSizeLimits(Size{Width: 500, Height: -10}, Size{Width: 450, Height: nan})
		// minW=500, minH=0, maxW=500 (raised to minW), maxH=0.
		if w.MinSize() != (Size{Width: 500, Height: 0}) || w.MaxSize() != (Size{Width: 500, Height: 0}) {
			t.Fatalf("normalized limits: min=%+v max=%+v", w.MinSize(), w.MaxSize())
		}
		if w.Size() != (Size{Width: 500, Height: 300}) {
			t.Fatalf("Normal viewport after tightening minW = %+v, want {500 300}", w.Size())
		}
		// Idempotent SetSizeLimits is no-op.
		w.SetSizeLimits(Size{Width: 500, Height: 0}, Size{Width: 500, Height: 0})

		// SetMinSize and SetMaxSize preserve the other bound.
		w.SetMinSize(Size{Width: 200, Height: 150})
		w.SetMaxSize(Size{Width: 600, Height: 400})
		if w.MinSize() != (Size{Width: 200, Height: 150}) || w.MaxSize() != (Size{Width: 600, Height: 400}) {
			t.Fatalf("SetMin/MaxSize: min=%+v max=%+v", w.MinSize(), w.MaxSize())
		}

		// SetSize ignores non-positive/non-finite dimensions as a whole; clamps valid Normal size.
		w.SetSize(Size{Width: nan, Height: 250})
		w.SetSize(Size{Width: 300, Height: 0})
		w.SetSize(Size{Width: -1, Height: 250})
		if w.Size() != (Size{Width: 500, Height: 300}) {
			t.Fatalf("invalid SetSize mutated viewport: %+v", w.Size())
		}
		w.SetSize(Size{Width: 900, Height: 100}) // clamps to {600, 150}
		if w.Size() != (Size{Width: 600, Height: 150}) {
			t.Fatalf("clamped SetSize = %+v, want {600 150}", w.Size())
		}
		// Same-size SetSize is no-op.
		w.SetSize(Size{Width: 600, Height: 150})

		// Strict ADR-066 §4.8: SetWindowState changes label ONLY, never mutates viewport,
		// and never caches/restores a synthetic normal size!
		w.setHeadlessWindowState(WindowState(99)) // out-of-range ignored
		if w.meta.headlessState != WindowStateNormal {
			t.Fatalf("out-of-range state mutated headlessState to %v", w.meta.headlessState)
		}
		w.setHeadlessWindowState(WindowStateMaximized)
		// Non-Normal SetSize and SetSizeLimits do NOT mutate current viewport.
		w.SetSize(Size{Width: 350, Height: 250})
		if w.Size() != (Size{Width: 600, Height: 150}) {
			t.Fatalf("Maximized SetSize mutated viewport: %+v", w.Size())
		}
		w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 400, Height: 300})
		if w.Size() != (Size{Width: 600, Height: 150}) {
			t.Fatalf("Maximized SetSizeLimits mutated viewport: %+v", w.Size())
		}
		// External Resize changes viewport to 1280x720 while Maximized; returning to Normal keeps 1280x720!
		hc.Resize(1280, 720, 2)
		if w.Size() != (Size{Width: 1280, Height: 720}) || w.Scale() != 2 {
			t.Fatalf("after Maximized Resize: size=%+v scale=%v", w.Size(), w.Scale())
		}
		w.setHeadlessWindowState(WindowStateNormal)
		if w.Size() != (Size{Width: 1280, Height: 720}) {
			t.Fatalf("ADR-066 violation: returning to Normal altered viewport to %+v, want {1280 720}", w.Size())
		}

		// applyHeadlessViewportSize rejects nil pipeline / invalid dims.
		if (&Window{}).applyHeadlessViewportSize(100, 100) {
			t.Fatal("nil pipeline applyHeadlessViewportSize must return false")
		}
		if w.applyHeadlessViewportSize(0, 100) {
			t.Fatal("zero width applyHeadlessViewportSize must return false")
		}
	})

	t.Run("platform_dispatch_solely_by_plat_non_nil", func(t *testing.T) {
		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 400, 300)
		defer hc.Close()
		w := hc.win

		// 1. Plain platform.Window (without GeometryWindow or SizeLimitsWindow):
		//    w.plat != nil routes SetTitle to plat, currentWindowState returns Normal,
		//    SetSize / SetSizeLimits do NOT mutate headless viewport.
		plain := newFakeCursorPlat()
		w.plat = plain
		w.SetTitle("PlainPlat")
		if plain.title != "PlainPlat" {
			t.Fatalf("plain plat title = %q, want PlainPlat", plain.title)
		}
		w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 200, Height: 200})
		w.SetSize(Size{Width: 150, Height: 150})
		if w.Size() != (Size{Width: 400, Height: 300}) {
			t.Fatalf("plain plat SetSize/Limits unexpectedly mutated headless viewport: %+v", w.Size())
		}

		// 2. Full GeometryWindow + SizeLimitsWindow fake (even with w.headless == true!).
		fp := newFakeMetaPlat()
		w.plat = fp
		w.SetTitle("FullPlat")
		if len(fp.titles) != 1 || fp.titles[0] != "FullPlat" {
			t.Fatalf("FullPlat titles = %+v", fp.titles)
		}
		w.SetSizeLimits(Size{Width: 200, Height: 150}, Size{Width: 500, Height: 400})
		if len(fp.setLimits) != 1 || fp.setLimits[0] != [4]float32{200, 150, 500, 400} {
			t.Fatalf("SizeLimitsWindow.SetSizeLimits = %+v", fp.setLimits)
		}
		w.SetSize(Size{Width: 800, Height: 100}) // clamped to {500, 150}
		if len(fp.setSizes) != 1 || fp.setSizes[0] != (Size{Width: 500, Height: 150}) {
			t.Fatalf("GeometryWindow.SetSize = %+v, want [{500 150}]", fp.setSizes)
		}
		// Maximized GeometryWindow suppresses SetSize.
		fp.state = platform.WindowStateMaximized
		w.SetSize(Size{Width: 300, Height: 300})
		if len(fp.setSizes) != 1 {
			t.Fatalf("Maximized GeometryWindow should ignore SetSize, got %+v", fp.setSizes)
		}
	})

	t.Run("nil_and_closed_window_safe_zero_getters_and_noop_setters", func(t *testing.T) {
		var nilW *Window
		nilW.SetTitle("x")
		nilW.SetMinSize(Size{Width: 10, Height: 10})
		nilW.SetMaxSize(Size{Width: 20, Height: 20})
		nilW.SetSizeLimits(Size{Width: 10, Height: 10}, Size{Width: 20, Height: 20})
		nilW.SetSize(Size{Width: 15, Height: 15})
		nilW.setHeadlessWindowState(WindowStateMaximized)
		if nilW.Title() != "" || nilW.Size() != (Size{}) || nilW.Scale() != 1 || nilW.MinSize() != (Size{}) || nilW.MaxSize() != (Size{}) {
			t.Fatalf("nil Window getters violated zero contract")
		}

		hc := newPointerTestHeadless(t, Div().Style(NewStyle().Width(100).Height(80).Build()), 400, 300)
		w := hc.win
		w.SetTitle("BeforeClose")
		w.SetSizeLimits(Size{Width: 100, Height: 100}, Size{Width: 600, Height: 500})
		hc.Close()

		w.SetTitle("AfterClose")
		w.SetMinSize(Size{Width: 50, Height: 50})
		w.SetMaxSize(Size{Width: 700, Height: 700})
		w.SetSizeLimits(Size{Width: 50, Height: 50}, Size{Width: 700, Height: 700})
		w.SetSize(Size{Width: 300, Height: 200})
		w.setHeadlessWindowState(WindowStateFullScreen)
		if w.Title() != "" || w.Size() != (Size{}) || w.Scale() != 1 || w.MinSize() != (Size{}) || w.MaxSize() != (Size{}) {
			t.Fatalf("closed Window getters: title=%q size=%+v scale=%v min=%+v max=%+v",
				w.Title(), w.Size(), w.Scale(), w.MinSize(), w.MaxSize())
		}
	})
}
