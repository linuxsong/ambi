//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"bytes"
	"errors"
	"image"
	"log"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"github.com/linuxsong/ambi/internal/platform/atspi"
	"github.com/linuxsong/ambi/internal/platform/linuxdesktop"
)

func TestX11AccessibilityBounds(t *testing.T) {
	requireX11(t)
	t.Setenv("AMBI_A11Y", "")
	t.Setenv("AMBI_ACCESSKIT", "0")
	runHarness(t, func(h *harness) {
		xlib, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW|purego.RTLD_LOCAL)
		if err != nil {
			h.fatalf("load Xlib: %v", err)
		}
		defer purego.Dlclose(xlib)
		var reparent func(uintptr, uint64, uint64, int32, int32) int32
		var move func(uintptr, uint64, int32, int32) int32
		purego.RegisterLibFunc(&reparent, xlib, "XReparentWindow")
		purego.RegisterLibFunc(&move, xlib, "XMoveWindow")
		w := h.open(platform.WindowOptions{Width: 120, Height: 80}, &recorder{})
		tx := h.tx
		var attr xSetWindowAttributes
		parent := tx.x.createWindow(tx.dpy, tx.root, -50, 30, 320, 200, 0, 0, classInputOut, 0, 0, &attr)
		defer func() {
			h.do(w.Close)
			tx.x.destroyWindow(tx.dpy, parent)
			tx.sync()
		}()
		tx.x.mapWindow(tx.dpy, parent)
		reparent(tx.dpy, w.id, parent, 5, 7)
		tx.sync()
		check := func(x, y int, margin [4]int) {
			h.do(func() {
				inner := image.Rect(x, y, x+int(w.currentSize.w), y+int(w.currentSize.h))
				outer := image.Rect(inner.Min.X-margin[0], inner.Min.Y-margin[2], inner.Max.X+margin[1], inner.Max.Y+margin[3])
				gotOuter, gotInner, ok := w.accessibilityBounds()
				if !ok || gotOuter != outer || gotInner != inner {
					t.Errorf("got outer %v, inner %v, ok=%v, want %v and %v", gotOuter, gotInner, ok, outer, inner)
				}
			})
		}
		check(-45, 37, [4]int{})
		extents := [...]uint64{2, 3, 5, 7} // Xlib represents CARDINAL values as unsigned long.
		atom := tx.x.internAtom(tx.dpy, "_NET_FRAME_EXTENTS", 0)
		tx.x.changeProperty(tx.dpy, w.id, atom, xaCardinal, 32, propModeReplace, (*byte)(unsafe.Pointer(&extents[0])), int32(len(extents)))
		tx.sync()
		check(-45, 37, [4]int{2, 3, 5, 7})
		move(tx.dpy, w.id, 14, -2)
		tx.sync()
		check(-36, 28, [4]int{2, 3, 5, 7})
	})
}

func TestX11AnnounceGatingZeroAllocs(t *testing.T) {
	noAX := &window{}
	if res := noAX.Announce("NoAX", false); res != platform.AnnounceUnsupported {
		t.Fatalf("no-adapter Announce = %v, want AnnounceUnsupported", res)
	}
	inactive := &window{accessibility: &windowAccessibility{adapter: &accesskit.UnixAdapter{}}}
	allocs := testing.AllocsPerRun(100, func() {
		if res := inactive.Announce("Muted", false); res != platform.AnnounceNoListener {
			t.Fatalf("inactive gate Announce = %v, want AnnounceNoListener", res)
		}
	})
	if allocs != 0 {
		t.Fatalf("inactive gate allocs = %v, want 0", allocs)
	}
	inactive.publishAccessibility = true
	allocsPub := testing.AllocsPerRun(100, func() {
		if res := inactive.Announce("MutedWithStaleFlag", false); res != platform.AnnounceNoListener {
			t.Fatalf("adapter-inactive gate Announce = %v, want AnnounceNoListener", res)
		}
	})
	if allocsPub != 0 {
		t.Fatalf("adapter-inactive gate allocs = %v, want 0", allocsPub)
	}
	inactive.hidden = true
	if res := inactive.Announce("Hidden", true); res != platform.AnnounceNoListener {
		t.Fatalf("hidden gate Announce = %v, want AnnounceNoListener", res)
	}
	inactive.clearAccessibilityAnnouncements()
	noAX.clearAccessibilityAnnouncements()
}

type stubNoBoundsAdapter struct{}

func (stubNoBoundsAdapter) Publishes() bool          { return true }
func (stubNoBoundsAdapter) SetRoot(*platform.AXNode) {}
func (stubNoBoundsAdapter) SetFocused(bool)          {}
func (stubNoBoundsAdapter) Announce(string, bool)    {}
func (stubNoBoundsAdapter) ClearAnnouncements()      {}
func (stubNoBoundsAdapter) Update()                  {}
func (stubNoBoundsAdapter) Close()                   {}

type stubBoundsAdapter struct {
	stubNoBoundsAdapter
	calls int
	outer image.Rectangle
	inner image.Rectangle
}

func (a *stubBoundsAdapter) SetWindowBounds(outer, inner image.Rectangle) {
	a.calls++
	a.outer = outer
	a.inner = inner
}

var (
	_ linuxdesktop.AccessibilityAdapter = stubNoBoundsAdapter{}
	_ linuxdesktop.BoundsAdapter        = (*stubBoundsAdapter)(nil)
)

func TestX11AccessibilityBoundsAdapter(t *testing.T) {
	// Nil and closed guards must stay safe no-ops without panicking.
	(&window{}).accessibilityPublicationChanged()
	(&window{closed: true, accessibility: &windowAccessibility{adapter: stubNoBoundsAdapter{}}}).accessibilityPublicationChanged()
	(&window{}).syncAccessibilityBounds()
	(&window{closed: true, publishAccessibility: true, accessibility: &windowAccessibility{adapter: stubNoBoundsAdapter{}, boundsDirty: true}}).syncAccessibilityBounds()

	// AMBI_ACCESSKIT=0 overrides AMBI_ATSPI_NATIVE=1; AMBI_ATSPI_NATIVE=1 needs no .so.
	t.Setenv("AMBI_A11Y", "")
	t.Setenv("AMBI_ACCESSKIT", "0")
	t.Setenv("AMBI_ATSPI_NATIVE", "1")
	wOptOut := &window{p: &plat{scale: 1}, h: &recorder{}}
	wOptOut.initAccessibility()
	if wOptOut.accessibility != nil {
		t.Fatal("AMBI_ACCESSKIT=0 did not override AMBI_ATSPI_NATIVE=1")
	}
	t.Setenv("AMBI_ACCESSKIT", "")
	t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing.so"))
	t.Setenv("AMBI_ATSPI_NATIVE", "1")
	wNative := &window{p: &plat{scale: 1}, h: &recorder{}}
	wNative.initAccessibility()
	if wNative.accessibility == nil || wNative.accessibility.adapter == nil {
		t.Fatal("AMBI_ATSPI_NATIVE=1 failed to initialize native adapter on X11")
	}
	if _, ok := wNative.accessibility.adapter.(*atspi.WindowAdapter); !ok {
		t.Fatalf("AMBI_ATSPI_NATIVE=1 X11 adapter type = %T, want *atspi.WindowAdapter", wNative.accessibility.adapter)
	}
	wNative.accessibility.adapter.Close()
	wNative.accessibility = nil

	noBounds := &window{
		publishAccessibility: true,
		accessibility: &windowAccessibility{
			adapter:     stubNoBoundsAdapter{},
			boundsDirty: true,
		},
	}
	noBounds.syncAccessibilityBounds()
	if noBounds.accessibility.boundsDirty {
		t.Fatal("adapter without BoundsAdapter should clear boundsDirty")
	}

	requireX11(t)
	t.Setenv("AMBI_ACCESSKIT", "0")
	runHarness(t, func(h *harness) {
		w := h.open(platform.WindowOptions{Width: 100, Height: 60}, &recorder{})
		defer h.do(w.Close)
		ba := &stubBoundsAdapter{}
		h.do(func() {
			w.publishAccessibility = true
			w.accessibility = &windowAccessibility{adapter: ba, boundsDirty: true}
			// Stub translateCoordinates to return 0 (unmapped/cross-screen) without emitting an X BadWindow error.
			origTranslate := h.tx.x.translateCoordinates
			h.tx.x.translateCoordinates = func(uintptr, uint64, uint64, int32, int32, *int32, *int32, *uint64) int32 {
				return 0
			}
			w.syncAccessibilityBounds()
			h.tx.x.translateCoordinates = origTranslate
			if !w.accessibility.boundsDirty || ba.calls != 0 {
				t.Errorf("failed accessibilityBounds cleared dirty=%v calls=%d", w.accessibility.boundsDirty, ba.calls)
			}
			w.syncAccessibilityBounds()
			if w.accessibility.boundsDirty || ba.calls != 1 {
				t.Errorf("valid accessibilityBounds dirty=%v calls=%d, want false and 1", w.accessibility.boundsDirty, ba.calls)
			}
			if ba.inner.Dx() != int(w.currentSize.w) || ba.inner.Dy() != int(w.currentSize.h) {
				t.Errorf("SetWindowBounds inner=%v size=%+v", ba.inner, w.currentSize)
			}
		})
	})
}

func TestX11AccessibilityEnvPrecedence(t *testing.T) {
	missingLib := filepath.Join(t.TempDir(), "missing.so")
	cases := []struct {
		name      string
		a11y      string
		accessKit string
		native    string
		wantNil   bool
	}{
		{name: "a11y_0_alone", a11y: "0", wantNil: true},
		{name: "a11y_0_overrides_native_1", a11y: "0", native: "1", wantNil: true},
		{name: "a11y_0_overrides_accesskit_1", a11y: "0", accessKit: "1", wantNil: true},
		{name: "a11y_0_overrides_native_and_accesskit_1", a11y: "0", accessKit: "1", native: "1", wantNil: true},
		{name: "accesskit_0_compat_overrides_native_1", accessKit: "0", native: "1", wantNil: true},
		{name: "a11y_1_keeps_accesskit_0_compat", a11y: "1", accessKit: "0", native: "1", wantNil: true},
		{name: "a11y_1_allows_native_1", a11y: "1", native: "1", wantNil: false},
		{name: "default_missing_lib_does_not_flip_to_native", wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AMBI_A11Y", tc.a11y)
			t.Setenv("AMBI_ACCESSKIT", tc.accessKit)
			t.Setenv("AMBI_ATSPI_NATIVE", tc.native)
			t.Setenv("AMBI_ACCESSKIT_LIB", missingLib)
			w := &window{p: &plat{scale: 1}, h: &recorder{}}
			w.initAccessibility()
			if tc.wantNil {
				if w.accessibility != nil || w.PublishesAccessibility() {
					t.Fatalf("got adapter=%v publishes=%v, want nil/false", w.accessibility, w.PublishesAccessibility())
				}
				w.SetAccessibility(&platform.AXNode{Role: "window"})
				if got := w.Announce("Muted", false); got != platform.AnnounceUnsupported {
					t.Fatalf("Announce = %v, want AnnounceUnsupported", got)
				}
				return
			}
			if w.accessibility == nil || w.accessibility.adapter == nil {
				t.Fatal("expected *atspi.WindowAdapter, got nil")
			}
			if _, ok := w.accessibility.adapter.(*atspi.WindowAdapter); !ok {
				t.Fatalf("adapter type = %T, want *atspi.WindowAdapter", w.accessibility.adapter)
			}
			w.accessibility.adapter.Close()
			w.accessibility = nil
		})
	}

	t.Run("native_1_overrides_accesskit_1_and_skips_bundle_load", func(t *testing.T) {
		origDisabled := accessKitDisabledByBundle
		origLoad := loadAccessKitLibrary
		t.Cleanup(func() {
			accessKitDisabledByBundle = origDisabled
			loadAccessKitLibrary = origLoad
		})
		disabledCalls, loadCalls := 0, 0
		accessKitDisabledByBundle = func() bool {
			disabledCalls++
			return true
		}
		loadAccessKitLibrary = func() (*accesskit.Library, error) {
			loadCalls++
			return nil, errors.New("should not be called")
		}
		t.Setenv("AMBI_A11Y", "")
		t.Setenv("AMBI_ACCESSKIT", "1")
		t.Setenv("AMBI_ATSPI_NATIVE", "1")
		w := &window{p: &plat{scale: 1}, h: &recorder{}}
		w.initAccessibility()
		if w.accessibility == nil || w.accessibility.adapter == nil {
			t.Fatal("AMBI_ATSPI_NATIVE=1 + AMBI_ACCESSKIT=1 did not initialize native adapter")
		}
		if _, ok := w.accessibility.adapter.(*atspi.WindowAdapter); !ok {
			t.Fatalf("adapter type = %T, want *atspi.WindowAdapter", w.accessibility.adapter)
		}
		w.accessibility.adapter.Close()
		w.accessibility = nil
		if disabledCalls != 0 || loadCalls != 0 {
			t.Fatalf("native AT-SPI path called AccessKit hooks: disabled=%d load=%d", disabledCalls, loadCalls)
		}
	})

	t.Run("accesskit_1_fail_closed_and_logs_once", func(t *testing.T) {
		cases := []struct {
			name        string
			accessKit   string
			nativeATSPI string
			bundledOff  bool
			loadErr     error
			wantLogText string
		}{
			{
				name:        "explicit_accesskit_disabled_by_bundle",
				accessKit:   "1",
				bundledOff:  true,
				wantLogText: "x11: AccessKit unavailable: " + accesskit.ErrDisabled.Error(),
			},
			{
				name:        "explicit_accesskit_overrides_native_0_disabled_by_bundle",
				accessKit:   "1",
				nativeATSPI: "0",
				bundledOff:  true,
				wantLogText: "x11: AccessKit unavailable: " + accesskit.ErrDisabled.Error(),
			},
			{
				name:        "explicit_accesskit_load_error",
				accessKit:   "1",
				loadErr:     errors.New("synthetic missing so"),
				wantLogText: "x11: AccessKit unavailable: synthetic missing so",
			},
			{
				name:       "default_disabled_by_bundle_silent",
				bundledOff: true,
			},
			{
				name:        "default_load_error_logs_once",
				loadErr:     errors.New("synthetic default missing so"),
				wantLogText: "x11: AccessKit unavailable: synthetic default missing so",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				origDisabled := accessKitDisabledByBundle
				origLoad := loadAccessKitLibrary
				origLogOut := log.Writer()
				accessKitUnavailable = sync.Once{}
				var logBuf bytes.Buffer
				log.SetOutput(&logBuf)
				t.Cleanup(func() {
					accessKitDisabledByBundle = origDisabled
					loadAccessKitLibrary = origLoad
					log.SetOutput(origLogOut)
					accessKitUnavailable = sync.Once{}
				})
				loadCalls := 0
				accessKitDisabledByBundle = func() bool { return tc.bundledOff }
				loadAccessKitLibrary = func() (*accesskit.Library, error) {
					loadCalls++
					return nil, tc.loadErr
				}
				t.Setenv("AMBI_A11Y", "")
				t.Setenv("AMBI_ACCESSKIT", tc.accessKit)
				t.Setenv("AMBI_ATSPI_NATIVE", tc.nativeATSPI)

				for range 2 {
					w := &window{p: &plat{scale: 1}, h: &recorder{}}
					w.initAccessibility()
					if w.accessibility != nil || w.PublishesAccessibility() {
						t.Fatalf("expected fail-closed nil adapter, got adapter=%v publishes=%v", w.accessibility, w.PublishesAccessibility())
					}
				}
				wantLoadCalls := 2
				if tc.bundledOff {
					wantLoadCalls = 0
				}
				if loadCalls != wantLoadCalls {
					t.Fatalf("loadCalls = %d, want %d", loadCalls, wantLoadCalls)
				}
				logged := logBuf.String()
				if tc.wantLogText == "" {
					if logged != "" {
						t.Fatalf("expected silent disabled-by-bundle default, got log %q", logged)
					}
					return
				}
				if count := strings.Count(logged, tc.wantLogText); count != 1 {
					t.Fatalf("log count for %q = %d, want 1; full log=%q", tc.wantLogText, count, logged)
				}
			})
		}
	})
}
