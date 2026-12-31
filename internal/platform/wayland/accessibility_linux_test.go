//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"bytes"
	"errors"
	"log"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/platform/accesskit"
	"github.com/linuxsong/ambi/internal/platform/atspi"
)

type stubAnnouncement struct {
	message   string
	assertive bool
}

type stubAccessibilityAdapter struct {
	publishes     bool
	roots         []*platform.AXNode
	focused       []bool
	announcements []stubAnnouncement
	clearCalls    int
	updates       int
	closed        int
}

func (a *stubAccessibilityAdapter) Publishes() bool            { return a.publishes }
func (a *stubAccessibilityAdapter) SetRoot(r *platform.AXNode) { a.roots = append(a.roots, r) }
func (a *stubAccessibilityAdapter) SetFocused(v bool)          { a.focused = append(a.focused, v) }
func (a *stubAccessibilityAdapter) Announce(message string, assertive bool) {
	a.announcements = append(a.announcements, stubAnnouncement{message: message, assertive: assertive})
}
func (a *stubAccessibilityAdapter) ClearAnnouncements() {
	a.clearCalls++
	a.announcements = nil
}
func (a *stubAccessibilityAdapter) Update() { a.updates++ }
func (a *stubAccessibilityAdapter) Close()  { a.closed++ }

type accessibilityHandler struct {
	platform.Handler
	frames     int
	focus      []bool
	visibility []bool
	closed     int
	pubChanges int
	notifyPub  bool
	lastResize [3]float32
	onFrame    func()
}

func (h *accessibilityHandler) Frame(platform.FrameInfo) {
	h.frames++
	if h.onFrame != nil {
		h.onFrame()
	}
}
func (h *accessibilityHandler) FocusChanged(v bool)      { h.focus = append(h.focus, v) }
func (h *accessibilityHandler) VisibilityChanged(v bool) { h.visibility = append(h.visibility, v) }
func (h *accessibilityHandler) Closed()                  { h.closed++ }
func (h *accessibilityHandler) Resized(w, ht, s float32) { h.lastResize = [3]float32{w, ht, s} }
func (h *accessibilityHandler) AccessibilityPublicationChanged() {
	h.pubChanges++
}

type accessibilityFallbackHandler struct {
	platform.Handler
	frames int
}

func (h *accessibilityFallbackHandler) Frame(platform.FrameInfo) { h.frames++ }

func testWaylandPlatform() *Platform {
	return &Platform{
		client: &client{
			marshal:      func(uintptr, uint32, *wlInterface, uint32, uint32, *uintptr) uintptr { return 0 },
			destroyProxy: func(uintptr) {},
			version:      func(uintptr) uint32 { return 6 },
		},
		outputs: make(map[uintptr]*output),
		windows: make(map[uintptr]*window),
		proxies: make(map[uintptr]struct{}),
		tokens:  make(map[uintptr]uintptr),
		input:   &input{seats: make(map[uint32]*inputSeat)},
	}
}

func TestWaylandAccessibilityOptOutAndMissingLibrary(t *testing.T) {
	t.Setenv("AMBI_A11Y", "")
	t.Setenv("AMBI_ACCESSKIT", "0")
	t.Setenv("AMBI_ATSPI_NATIVE", "")
	w := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
	w.initAccessibility()
	if w.accessibility != nil || w.PublishesAccessibility() {
		t.Fatal("AMBI_ACCESSKIT=0 initialized accessibility")
	}

	t.Setenv("AMBI_ACCESSKIT", "")
	t.Setenv("AMBI_ATSPI_NATIVE", "")
	t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing.so"))
	w2 := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
	w2.initAccessibility()
	if w2.accessibility != nil || w2.PublishesAccessibility() {
		t.Fatal("missing library initialized accessibility")
	}

	// AMBI_ACCESSKIT=0 overrides AMBI_ATSPI_NATIVE=1.
	t.Setenv("AMBI_ACCESSKIT", "0")
	t.Setenv("AMBI_ATSPI_NATIVE", "1")
	w3 := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
	w3.initAccessibility()
	if w3.accessibility != nil || w3.PublishesAccessibility() {
		t.Fatal("AMBI_ACCESSKIT=0 did not override AMBI_ATSPI_NATIVE=1")
	}

	// AMBI_ATSPI_NATIVE=1 initializes *atspi.WindowAdapter without libaccesskit.so.
	t.Setenv("AMBI_ACCESSKIT", "")
	t.Setenv("AMBI_ACCESSKIT_LIB", filepath.Join(t.TempDir(), "missing.so"))
	t.Setenv("AMBI_ATSPI_NATIVE", "1")
	w4 := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
	w4.initAccessibility()
	if w4.accessibility == nil || w4.accessibility.adapter == nil {
		t.Fatal("AMBI_ATSPI_NATIVE=1 failed to initialize native adapter")
	}
	if _, ok := w4.accessibility.adapter.(*atspi.WindowAdapter); !ok {
		t.Fatalf("AMBI_ATSPI_NATIVE=1 adapter type = %T, want *atspi.WindowAdapter", w4.accessibility.adapter)
	}
	w4.closeAccessibility()
}

func TestWaylandAccessibilityEnvPrecedence(t *testing.T) {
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
			w := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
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
			w.closeAccessibility()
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
		w := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
		w.initAccessibility()
		if w.accessibility == nil || w.accessibility.adapter == nil {
			t.Fatal("AMBI_ATSPI_NATIVE=1 + AMBI_ACCESSKIT=1 did not initialize native adapter")
		}
		if _, ok := w.accessibility.adapter.(*atspi.WindowAdapter); !ok {
			t.Fatalf("adapter type = %T, want *atspi.WindowAdapter", w.accessibility.adapter)
		}
		w.closeAccessibility()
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
				wantLogText: "wayland: AccessKit unavailable: " + accesskit.ErrDisabled.Error(),
			},
			{
				name:        "explicit_accesskit_overrides_native_0_disabled_by_bundle",
				accessKit:   "1",
				nativeATSPI: "0",
				bundledOff:  true,
				wantLogText: "wayland: AccessKit unavailable: " + accesskit.ErrDisabled.Error(),
			},
			{
				name:        "explicit_accesskit_load_error",
				accessKit:   "1",
				loadErr:     errors.New("synthetic missing so"),
				wantLogText: "wayland: AccessKit unavailable: synthetic missing so",
			},
			{
				name:       "default_disabled_by_bundle_silent",
				bundledOff: true,
			},
			{
				name:        "default_load_error_logs_once",
				loadErr:     errors.New("synthetic default missing so"),
				wantLogText: "wayland: AccessKit unavailable: synthetic default missing so",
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
					w := &window{p: testWaylandPlatform(), handler: &accessibilityHandler{}}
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

func TestWaylandAccessibilityPublicationTitleAndLifecycle(t *testing.T) {
	for _, csd := range []bool{false, true} {
		name := "ssd"
		if csd {
			name = "csd"
		}
		t.Run(name, func(t *testing.T) {
			p := testWaylandPlatform()
			h := &accessibilityHandler{}
			adapter := &stubAccessibilityAdapter{}
			w := &window{
				p: p, handler: h, title: "Initial title", current: wlConfigureState{csd: csd},
				focused: true, width: 400, height: 300, scale: 1,
				accessibility: &windowAccessibility{adapter: adapter},
			}
			w.pacing.configure(time.Unix(0, 0), false)

			// Gate closed: SetAccessibility and frames must be no-ops.
			shared := &platform.AXNode{Role: "window", W: 400, H: 300, Checked: -1}
			w.SetAccessibility(shared)
			w.RequestFrame()
			w.tick(time.Unix(0, 0))
			if len(adapter.roots) != 0 || adapter.updates != 0 || h.frames != 1 {
				t.Fatalf("closed gate published: roots=%d updates=%d frames=%d", len(adapter.roots), adapter.updates, h.frames)
			}

			// Gate opens: notifies handler and syncs existing focus.
			adapter.publishes = true
			w.accessibilityPublicationChanged()
			if !w.PublishesAccessibility() || h.pubChanges != 1 || !slices.Equal(adapter.focused, []bool{true}) {
				t.Fatalf("open gate state: publishes=%v pubChanges=%d focused=%v", w.PublishesAccessibility(), h.pubChanges, adapter.focused)
			}

			// SetAccessibility copies the root to attach the title without mutating the shared tree.
			w.SetAccessibility(shared)
			if shared.Label != "" {
				t.Fatalf("shared AXNode mutated: label=%q", shared.Label)
			}
			if len(adapter.roots) != 1 || adapter.roots[0].Label != "Initial title" {
				t.Fatalf("staged root = %+v", adapter.roots)
			}

			// Frame end calls Update while publishing.
			w.RequestFrame()
			w.tick(time.Unix(1, 0))
			if adapter.updates != 1 {
				t.Fatalf("frame end updates = %d, want 1", adapter.updates)
			}

			// SetTitle re-stages with the new title and requests a frame; same title is a no-op.
			w.SetTitle("Initial title")
			if len(adapter.roots) != 1 || w.pacing.pending {
				t.Fatalf("unchanged title re-staged: roots=%d pending=%v", len(adapter.roots), w.pacing.pending)
			}
			w.SetTitle("Renamed title")
			if len(adapter.roots) != 2 || adapter.roots[1].Label != "Renamed title" || !w.pacing.pending {
				t.Fatalf("rename did not restage and request frame: roots=%d pending=%v", len(adapter.roots), w.pacing.pending)
			}
			w.tick(time.Unix(2, 0))
			if adapter.updates != 2 {
				t.Fatalf("rename frame updates = %d, want 2", adapter.updates)
			}

			// Gate closes: clears staged root and stops updates.
			adapter.publishes = false
			w.accessibilityPublicationChanged()
			if w.PublishesAccessibility() || w.accessibility.root != nil || h.pubChanges != 2 {
				t.Fatalf("close gate retained state: publishes=%v root=%v pubChanges=%d", w.PublishesAccessibility(), w.accessibility.root, h.pubChanges)
			}
			w.SetTitle("After close")
			w.RequestFrame()
			w.tick(time.Unix(3, 0))
			if len(adapter.roots) != 2 || adapter.updates != 2 {
				t.Fatalf("closed gate updated after rename: roots=%d updates=%d", len(adapter.roots), adapter.updates)
			}

			// Closing window tears down the adapter.
			w.Close()
			if adapter.closed != 1 || w.accessibility != nil || w.PublishesAccessibility() || h.closed != 1 {
				t.Fatalf("close did not tear down accessibility: closed=%d state=%v publishes=%v", adapter.closed, w.accessibility, w.PublishesAccessibility())
			}
		})
	}
}

func TestWaylandAccessibilityFallbackRequestFrame(t *testing.T) {
	p := testWaylandPlatform()
	h := &accessibilityFallbackHandler{}
	adapter := &stubAccessibilityAdapter{publishes: true}
	w := &window{
		p: p, handler: h,
		accessibility: &windowAccessibility{adapter: adapter},
	}
	w.accessibilityPublicationChanged()
	if !w.PublishesAccessibility() || !w.pacing.pending {
		t.Fatalf("fallback handler did not request frame: publishes=%v pending=%v", w.PublishesAccessibility(), w.pacing.pending)
	}
}

func TestWaylandAccessibilityMultiSeatFocusAndVisibility(t *testing.T) {
	p := testWaylandPlatform()
	h := &accessibilityHandler{}
	adapter := &stubAccessibilityAdapter{publishes: true}
	w := &window{
		p: p, handler: h, width: 320, height: 240, scale: 1,
		publishAccessibility: true,
		accessibility:        &windowAccessibility{adapter: adapter},
	}
	s1 := &inputSeat{input: p.input}
	s2 := &inputSeat{input: p.input}
	p.input.seats[1] = s1
	p.input.seats[2] = s2

	s1.focus(w)
	s2.focus(w) // Second seat on same window must not duplicate focus change.
	s1.focus(nil)
	s2.focus(nil)
	if !slices.Equal(h.focus, []bool{true, false}) || !slices.Equal(adapter.focused, []bool{true, false}) {
		t.Fatalf("multi-seat focus mismatch: handler=%v adapter=%v", h.focus, adapter.focused)
	}

	// Hiding drops published focus immediately; Activate restores it while still focused.
	s1.focus(w)
	w.Hide()
	w.Activate()
	if !slices.Equal(adapter.focused, []bool{true, false, true, false, true}) {
		t.Fatalf("hide/activate focus = %v, want [true false true false true]", adapter.focused)
	}
}

func TestWaylandAccessibilityLogicalScaleAndOccludedLogicalFrames(t *testing.T) {
	p := testWaylandPlatform()
	h := &accessibilityHandler{}
	adapter := &stubAccessibilityAdapter{publishes: true}
	w := &window{
		p: p, handler: h, title: "Scale check",
		width: 500, height: 340, scale: 1, fractional: 1, scale120: 120,
		outputs:              map[uintptr]bool{},
		publishAccessibility: true,
		accessibility:        &windowAccessibility{adapter: adapter},
	}

	// Logical coordinates stay unscaled across 1.0, 1.25, 1.5 and 2.0 changes.
	button := &platform.AXNode{ID: "btn", Role: "button", X: 24, Y: 62, W: 110, H: 34, Checked: -1}
	root := &platform.AXNode{Role: "window", W: 500, H: 340, Checked: -1, Children: []*platform.AXNode{button}}
	for _, tc := range []struct {
		scale120 int32
		want     float32
	}{{120, 1}, {150, 1.25}, {180, 1.5}, {240, 2}} {
		w.scale120 = tc.scale120
		w.updateSize()
		if w.scale != tc.want {
			t.Fatalf("scale = %v, want %v", w.scale, tc.want)
		}
		w.SetAccessibility(root)
		got := adapter.roots[len(adapter.roots)-1]
		if got.W != 500 || got.H != 340 || got.Children[0].X != 24 || got.Children[0].Y != 62 ||
			got.Children[0].W != 110 || got.Children[0].H != 34 {
			t.Fatalf("scale %v distorted logical bounds: %+v / %+v", tc.want, got, got.Children[0])
		}
	}

	// While occluded (before initial configure), logical frames still flush AX updates.
	if !w.Occluded() {
		t.Fatal("expected unconfigured window to report Occluded")
	}
	w.RequestFrame()
	w.tick(time.Now().Add(logicalInterval + time.Millisecond))
	if h.frames != 1 || adapter.updates != 1 {
		t.Fatalf("occluded logical frame did not update AX: frames=%d updates=%d", h.frames, adapter.updates)
	}

	// Closing the window inside Handler.Frame must not dereference a nil adapter.
	h.onFrame = func() { w.Close() }
	w.RequestFrame()
	w.tick(time.Now().Add(logicalInterval + time.Millisecond))
	if adapter.closed != 1 || adapter.updates != 1 {
		t.Fatalf("frame-time close called Update after Close: closed=%d updates=%d", adapter.closed, adapter.updates)
	}
}

func TestWaylandClosedGateZeroAllocs(t *testing.T) {
	w := &window{title: "Idle"}
	root := &platform.AXNode{Role: "window", Checked: -1}
	allocs := testing.AllocsPerRun(200, func() {
		if w.PublishesAccessibility() {
			t.Fatal("unexpected publication")
		}
		w.SetAccessibility(root)
	})
	if allocs != 0 {
		t.Fatalf("closed gate allocated %.2f times per call, want 0", allocs)
	}
}

func TestWaylandAnnounceGatingAndDispatch(t *testing.T) {
	noAX := &window{title: "NoAX"}
	if res := noAX.Announce("Hi", false); res != platform.AnnounceUnsupported {
		t.Fatalf("no-adapter Announce = %v, want AnnounceUnsupported", res)
	}

	adapter := &stubAccessibilityAdapter{}
	w := &window{
		p:             testWaylandPlatform(),
		handler:       &accessibilityHandler{},
		accessibility: &windowAccessibility{adapter: adapter},
	}

	// Gate closed: zero-allocation skip.
	allocs := testing.AllocsPerRun(100, func() {
		if res := w.Announce("Muted", false); res != platform.AnnounceNoListener {
			t.Fatalf("closed gate Announce = %v, want AnnounceNoListener", res)
		}
	})
	if allocs != 0 || len(adapter.announcements) != 0 {
		t.Fatalf("closed gate allocs=%v calls=%d", allocs, len(adapter.announcements))
	}

	// Gate opens: forwards to adapter.
	adapter.publishes = true
	w.accessibilityPublicationChanged()
	if res := w.Announce("Saved", true); res != platform.AnnounceDelivered {
		t.Fatalf("open gate Announce = %v, want AnnounceDelivered", res)
	}
	if len(adapter.announcements) != 1 || adapter.announcements[0] != (stubAnnouncement{"Saved", true}) {
		t.Fatalf("adapter announcements = %+v", adapter.announcements)
	}

	// Hidden or closed window skips.
	w.hidden = true
	if res := w.Announce("Hidden", false); res != platform.AnnounceNoListener {
		t.Fatalf("hidden Announce = %v, want AnnounceNoListener", res)
	}
	// Calling Hide() immediately discards any pre-root queued announcement.
	if len(adapter.announcements) != 1 {
		t.Fatalf("pre-hide announcements = %+v", adapter.announcements)
	}
	w.hidden, w.closed = false, false
	w.Hide()
	if !w.hidden || adapter.clearCalls == 0 || len(adapter.announcements) != 0 {
		t.Fatalf("Hide did not clear pending announcements: hidden=%v clearCalls=%d left=%+v",
			w.hidden, adapter.clearCalls, adapter.announcements)
	}
	w.hidden, w.closed = false, true
	if res := w.Announce("Closed", false); res != platform.AnnounceNoListener {
		t.Fatalf("closed Announce = %v, want AnnounceNoListener", res)
	}
	if len(adapter.announcements) != 0 {
		t.Fatalf("closed leaked calls: %+v", adapter.announcements)
	}
}
