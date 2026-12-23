//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"errors"
	"fmt"
	"image"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

func TestRuntimeBindSymbolsCoversAllFieldsAndDegradesCleanly(t *testing.T) {
	r := &Runtime{
		libGLib:    1,
		libGObject: 2,
		libGIO:     3,
		libWPE:     4,
		wpePath:    "/fake/libWPEWebKit-2.0.so.1",
	}
	syms := r.symbolBindings()

	// Verify every function field in Runtime is covered by symbolBindings().
	rtVal := reflect.ValueOf(r).Elem()
	var funcFieldCount int
	for i := range rtVal.NumField() {
		if rtVal.Field(i).Kind() == reflect.Func {
			funcFieldCount++
		}
	}
	if len(syms) != funcFieldCount {
		t.Fatalf("symbolBindings() covers %d symbols, but Runtime has %d func fields", len(syms), funcFieldCount)
	}

	// Verify missing symbols across GLib, GObject, GIO, WPEPlatform, WPEWebKit, and JSC
	// (including zero-address results) are all collected without invoking register.
	missingSet := map[string]bool{
		"g_main_context_acquire":            true,
		"g_type_parent":                     true,
		"g_cancellable_new":                 true,
		"wpe_view_get_type":                 true,
		"webkit_website_data_manager_clear": true,
		"jsc_value_to_json":                 true,
	}
	registerCalls := 0
	missing := bindRuntimeSymbols(
		syms,
		func(_ uintptr, name string) (uintptr, error) {
			if missingSet[name] {
				return 0, errors.New("symbol not found")
			}
			if name == "g_free" {
				return 0, nil
			}
			return 0x1000, nil
		},
		func(_ any, _ uintptr) {
			registerCalls++
		},
	)
	if registerCalls != 0 {
		t.Fatalf("register was called %d times despite missing symbols", registerCalls)
	}
	if len(missing) != len(missingSet)+1 {
		t.Fatalf("missing = %v, want %d entries", missing, len(missingSet)+1)
	}
	for want := range missingSet {
		if !slices.Contains(missing, want) {
			t.Fatalf("missing %v did not report %q", missing, want)
		}
	}
	if !slices.Contains(missing, "g_free") {
		t.Fatalf("missing %v did not treat addr==0 as missing", missing)
	}

	// Full success path resolves each symbol once via dlsym and passes its resolved
	// address directly to register without repeating dlsym.
	dlsymCalls := 0
	wantAddrs := make([]uintptr, len(syms))
	gotAddrs := make([]uintptr, 0, len(syms))
	if got := bindRuntimeSymbols(
		syms,
		func(_ uintptr, _ string) (uintptr, error) {
			addr := uintptr(0x1000 + dlsymCalls*8)
			wantAddrs[dlsymCalls] = addr
			dlsymCalls++
			return addr, nil
		},
		func(_ any, addr uintptr) {
			gotAddrs = append(gotAddrs, addr)
		},
	); len(got) != 0 {
		t.Fatalf("unexpected missing symbols on full pass: %v", got)
	}
	if dlsymCalls != len(syms) || !slices.Equal(gotAddrs, wantAddrs) {
		t.Fatalf("dlsymCalls=%d len(gotAddrs)=%d len(syms)=%d", dlsymCalls, len(gotAddrs), len(syms))
	}

	// Exercise real purego.Dlsym against a real loaded shared object (e.g. libc)
	// when available to prove no panic occurs on missing WPE/GLib symbols.
	if libc, _, err := openFirst([]string{"libc.so.6", "libc.so"}); err == nil {
		defer func() { _ = purego.Dlclose(libc) }()
		probe := &Runtime{libGLib: libc, libGObject: libc, libGIO: libc, libWPE: libc, wpePath: "libc"}
		if got := bindRuntimeSymbols(probe.symbolBindings(), purego.Dlsym, purego.RegisterFunc); len(got) == 0 {
			t.Fatal("expected missing WPE/GLib symbols when binding against libc")
		}
	}

	// Missing WPE library path degrades cleanly to platform.ErrUnsupported even on
	// hosts where system libWPEWebKit-2.0.so.1 is installed.
	t.Setenv("AMBI_WPE_LIB", "/nonexistent/libWPEWebKit-2.0.so.1")
	if _, err := openRuntime(); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("openRuntime() missing lib err = %v, want ErrUnsupported", err)
	}
}

func TestWPELibraryCandidatesOverrideAndOpenRuntimeDlclose(t *testing.T) {
	// Non-empty AMBI_WPE_LIB is the sole candidate (no system fallback).
	t.Setenv("AMBI_WPE_LIB", "/custom/override/libWPEWebKit-2.0.so.1")
	if got := wpeLibraryCandidates(); !slices.Equal(got, []string{"/custom/override/libWPEWebKit-2.0.so.1"}) {
		t.Fatalf("wpeLibraryCandidates() with override = %v", got)
	}

	// Empty AMBI_WPE_LIB uses bundled-relative and system SONAME fallbacks.
	t.Setenv("AMBI_WPE_LIB", "")
	cands := wpeLibraryCandidates()
	if !slices.Contains(cands, "libWPEWebKit-2.0.so.1") || !slices.Contains(cands, "libWPEWebKit-2.0.so") {
		t.Fatalf("wpeLibraryCandidates() default = %v, missing standard SONAMEs", cands)
	}

	// 1. Failing to open libWPEWebKit fails fast without opening GLib/GObject/GIO or leaking handles.
	t.Setenv("AMBI_WPE_LIB", "/missing/libWPEWebKit-2.0.so.1")
	var opened, closed []string
	_, err := openRuntimeWith(
		func(path string, _ int) (uintptr, error) {
			opened = append(opened, path)
			return 0, errors.New("not found")
		},
		func(h uintptr) error {
			closed = append(closed, "unexpected")
			return nil
		},
		func(uintptr, string) (uintptr, error) { return 0x1, nil },
		func(any, uintptr) {},
	)
	if !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("missing WPE err = %v, want ErrUnsupported", err)
	}
	if !slices.Equal(opened, []string{"/missing/libWPEWebKit-2.0.so.1"}) || len(closed) != 0 {
		t.Fatalf("fail-fast open mismatch: opened=%v closed=%v", opened, closed)
	}

	// 2. Partial failures (GLib, GObject, GIO, or missing symbol) dlclose every opened handle in reverse order.
	const (
		hWPE     uintptr = 0x10
		hGLib    uintptr = 0x20
		hGObject uintptr = 0x30
		hGIO     uintptr = 0x40
	)
	handleNames := map[uintptr]string{
		hWPE:     "wpe",
		hGLib:    "glib",
		hGObject: "gobject",
		hGIO:     "gio",
	}
	failCases := []struct {
		name       string
		failPrefix string
		failSym    string
		wantClosed []uintptr
	}{
		{
			name:       "glib_open_fail",
			failPrefix: "libglib-2.0",
			wantClosed: []uintptr{hWPE},
		},
		{
			name:       "gobject_open_fail",
			failPrefix: "libgobject-2.0",
			wantClosed: []uintptr{hGLib, hWPE},
		},
		{
			name:       "gio_open_fail",
			failPrefix: "libgio-2.0",
			wantClosed: []uintptr{hGObject, hGLib, hWPE},
		},
		{
			name:       "symbol_check_fail",
			failSym:    "wpe_view_set_visible",
			wantClosed: []uintptr{hGIO, hGObject, hGLib, hWPE},
		},
	}
	t.Setenv("AMBI_WPE_LIB", "/present/libWPEWebKit-2.0.so.1")
	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			var gotClosed []uintptr
			regCalls := 0
			_, err := openRuntimeWith(
				func(path string, _ int) (uintptr, error) {
					if tc.failPrefix != "" && strings.HasPrefix(path, tc.failPrefix) {
						return 0, errors.New("open failed")
					}
					switch {
					case path == "/present/libWPEWebKit-2.0.so.1":
						return hWPE, nil
					case strings.HasPrefix(path, "libglib-2.0"):
						return hGLib, nil
					case strings.HasPrefix(path, "libgobject-2.0"):
						return hGObject, nil
					case strings.HasPrefix(path, "libgio-2.0"):
						return hGIO, nil
					default:
						return 0, errors.New("unexpected candidate")
					}
				},
				func(h uintptr) error {
					gotClosed = append(gotClosed, h)
					return nil
				},
				func(_ uintptr, name string) (uintptr, error) {
					if tc.failSym != "" && name == tc.failSym {
						return 0, errors.New("missing sym")
					}
					return 0x5000, nil
				},
				func(any, uintptr) {
					regCalls++
				},
			)
			if !errors.Is(err, platform.ErrUnsupported) {
				t.Fatalf("err = %v, want ErrUnsupported", err)
			}
			if regCalls != 0 {
				t.Fatalf("register called %d times on failed open", regCalls)
			}
			if !slices.Equal(gotClosed, tc.wantClosed) {
				t.Fatalf("closed handles = %v (%v), want %v", gotClosed, handleNames, tc.wantClosed)
			}
		})
	}

	// 3. Version gate rejects runtimes below 2.54.3 (or major != 2) and dlcloses
	// every opened handle in reverse order, while accepting 2.54.3+.
	const (
		addrMajor uintptr = 0x7001
		addrMinor uintptr = 0x7002
		addrMicro uintptr = 0x7003
	)
	openMock := func(path string, _ int) (uintptr, error) {
		switch {
		case path == "/present/libWPEWebKit-2.0.so.1":
			return hWPE, nil
		case strings.HasPrefix(path, "libglib-2.0"):
			return hGLib, nil
		case strings.HasPrefix(path, "libgobject-2.0"):
			return hGObject, nil
		case strings.HasPrefix(path, "libgio-2.0"):
			return hGIO, nil
		default:
			return 0, errors.New("unexpected candidate")
		}
	}
	for _, tc := range []struct {
		name              string
		major, minor, mic uint32
		skipBindVersion   bool
		wantOK            bool
	}{
		{name: "2.48.3_rejected", major: 2, minor: 48, mic: 3, wantOK: false},
		{name: "2.54.0_rejected", major: 2, minor: 54, mic: 0, wantOK: false},
		{name: "2.54.2_rejected", major: 2, minor: 54, mic: 2, wantOK: false},
		{name: "3.0.0_rejected", major: 3, minor: 0, mic: 0, wantOK: false},
		{name: "unbound_version_rejected", skipBindVersion: true, wantOK: false},
		{name: "2.54.3_accepted", major: 2, minor: 54, mic: 3, wantOK: true},
		{name: "2.54.4_accepted", major: 2, minor: 54, mic: 4, wantOK: true},
		{name: "2.56.0_accepted", major: 2, minor: 56, mic: 0, wantOK: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var closed []uintptr
			dlsymCount := 0
			regCount := 0
			rt, err := openRuntimeWith(
				openMock,
				func(h uintptr) error {
					closed = append(closed, h)
					return nil
				},
				func(_ uintptr, name string) (uintptr, error) {
					dlsymCount++
					switch name {
					case "webkit_get_major_version":
						return addrMajor, nil
					case "webkit_get_minor_version":
						return addrMinor, nil
					case "webkit_get_micro_version":
						return addrMicro, nil
					default:
						return uintptr(0x9000 + dlsymCount), nil
					}
				},
				func(fptr any, addr uintptr) {
					regCount++
					if tc.skipBindVersion {
						return
					}
					fnPtr, ok := fptr.(*func() uint32)
					if !ok {
						return
					}
					switch addr {
					case addrMajor:
						*fnPtr = func() uint32 { return tc.major }
					case addrMinor:
						*fnPtr = func() uint32 { return tc.minor }
					case addrMicro:
						*fnPtr = func() uint32 { return tc.mic }
					}
				},
			)
			if tc.wantOK {
				if err != nil {
					t.Fatalf("openRuntimeWith(%s) err = %v", tc.name, err)
				}
				if len(closed) != 0 {
					t.Fatalf("unexpected dlclose on success: %v", closed)
				}
				if dlsymCount != len(rt.symbolBindings()) || regCount != dlsymCount {
					t.Fatalf("dlsym=%d reg=%d syms=%d", dlsymCount, regCount, len(rt.symbolBindings()))
				}
				return
			}
			if !errors.Is(err, platform.ErrUnsupported) {
				t.Fatalf("openRuntimeWith(%s) err = %v, want ErrUnsupported", tc.name, err)
			}
			wantClosed := []uintptr{hGIO, hGObject, hGLib, hWPE}
			if !slices.Equal(closed, wantClosed) {
				t.Fatalf("closed handles = %v, want %v", closed, wantClosed)
			}
			if !tc.skipBindVersion {
				var verErr *unsupportedVersionError
				if !errors.As(err, &verErr) {
					t.Fatalf("err = %v, want *unsupportedVersionError", err)
				}
				wantVer := fmt.Sprintf("%d.%d.%d", tc.major, tc.minor, tc.mic)
				if verErr.version() != wantVer {
					t.Fatalf("verErr.version() = %q, want %q", verErr.version(), wantVer)
				}
				if !strings.Contains(err.Error(), "/present/libWPEWebKit-2.0.so.1") ||
					!strings.Contains(err.Error(), wantVer) {
					t.Fatalf("error %q missing library path or version %q", err.Error(), wantVer)
				}
			}
		})
	}
	if err := (*Runtime)(nil).validateVersion(); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("nil Runtime validateVersion() = %v, want ErrUnsupported", err)
	}
}

func TestInstallCursorHookSafetyBounds(t *testing.T) {
	callbacks.ensureInit()
	callbacks.mu.Lock()
	origPrevCursor := callbacks.prevCursorVFunc
	callbacks.mu.Unlock()
	t.Cleanup(func() {
		callbacks.mu.Lock()
		callbacks.prevCursorVFunc = origPrevCursor
		callbacks.mu.Unlock()
	})
	ptrSize := unsafe.Sizeof(uintptr(0))

	const (
		fakeViewType     uintptr = 0x101
		fakeHeadlessType uintptr = 0x102
		sentinel         uintptr = 0xdeadbeefcafebabe
	)

	makeRuntime := func(major, minor uint32, viewParent, headlessParent uintptr, gobjSize, viewSize, headlessSize uint32, slots []uintptr) (*Runtime, []uintptr, *int) {
		buf := make([]uintptr, len(slots))
		copy(buf, slots)
		unrefCount := 0
		r := &Runtime{
			webkitGetMajorVersion: func() uint32 { return major },
			webkitGetMinorVersion: func() uint32 { return minor },
			wpeViewType:           func() uintptr { return fakeViewType },
			wpeViewHeadlessType:   func() uintptr { return fakeHeadlessType },
			gTypeParent: func(gt uintptr) uintptr {
				switch gt {
				case fakeViewType:
					return viewParent
				case fakeHeadlessType:
					return headlessParent
				default:
					return 0
				}
			},
			gTypeQuery: func(gt uintptr, q *GTypeQuery) {
				switch gt {
				case gTypeObject:
					*q = GTypeQuery{Type: gTypeObject, ClassSize: gobjSize}
				case fakeViewType:
					*q = GTypeQuery{Type: fakeViewType, ClassSize: viewSize}
				case fakeHeadlessType:
					*q = GTypeQuery{Type: fakeHeadlessType, ClassSize: headlessSize}
				default:
					*q = GTypeQuery{}
				}
			},
			gTypeClassRef: func(gt uintptr) uintptr {
				if gt != fakeHeadlessType {
					return 0
				}
				return uintptr(unsafe.Pointer(&buf[0]))
			},
			gTypeClassUnref: func(uintptr) { unrefCount++ },
		}
		return r, buf, &unrefCount
	}

	gobjBytes := uint32(2 * ptrSize)
	viewBytes := uint32(7 * ptrSize) // GObject (2) + 5 WPEView slots (0..4)
	baseSlots := []uintptr{
		0x1, 0x2, // GObjectClass
		0x10, 0x11, 0x12, 0x13, 0x4242, // WPEViewClass (slot 4 = 0x4242)
		sentinel, // trailing guard word beyond class end
	}

	// 1. Valid WPE 2.54 layout installs hook in slot 4 without touching sentinel.
	rOK, bufOK, _ := makeRuntime(2, 54, gTypeObject, fakeViewType, gobjBytes, viewBytes, viewBytes, baseSlots)
	rOK.installCursorHook()
	if !rOK.cursorHookInstalled {
		t.Fatal("expected valid 2.54 layout to install cursor hook")
	}
	if bufOK[2+4] != callbacks.trampCursorVFunc || bufOK[7] != sentinel {
		t.Fatalf("unexpected vtable patch: slot=%#x sentinel=%#x", bufOK[6], bufOK[7])
	}
	callbacks.mu.Lock()
	prev := callbacks.prevCursorVFunc
	callbacks.mu.Unlock()
	if prev != 0x4242 {
		t.Fatalf("prevCursorVFunc = %#x, want 0x4242", prev)
	}

	// 2. Truncated headless class size skips safely without writing out of bounds.
	shortSlots := []uintptr{0x1, 0x2, 0x10, 0x11, 0x12, 0x13, sentinel}
	rShort, bufShort, _ := makeRuntime(2, 54, gTypeObject, fakeViewType, gobjBytes, viewBytes, uint32(6*ptrSize), shortSlots)
	rShort.installCursorHook()
	if rShort.cursorHookInstalled || bufShort[6] != sentinel {
		t.Fatalf("truncated headless class patched out of bounds: installed=%v sentinel=%#x", rShort.cursorHookInstalled, bufShort[6])
	}

	// 3. Unsupported major/minor versions degrade safely.
	for _, ver := range [][2]uint32{{2, 48}, {3, 0}} {
		rVer, bufVer, _ := makeRuntime(ver[0], ver[1], gTypeObject, fakeViewType, gobjBytes, viewBytes, viewBytes, baseSlots)
		rVer.installCursorHook()
		if rVer.cursorHookInstalled || bufVer[6] != 0x4242 {
			t.Fatalf("version %d.%d unexpectedly patched vtable", ver[0], ver[1])
		}
	}

	// 4. Unexpected parent chain degrades safely.
	rHier, bufHier, _ := makeRuntime(2, 54, 0x999, fakeViewType, gobjBytes, viewBytes, viewBytes, baseSlots)
	rHier.installCursorHook()
	if rHier.cursorHookInstalled || bufHier[6] != 0x4242 {
		t.Fatal("unexpected class hierarchy still patched vtable")
	}

	// 5. Re-hooking an already-patched slot does not overwrite prevCursorVFunc with trampCursorVFunc.
	alreadyPatched := []uintptr{0x1, 0x2, 0x10, 0x11, 0x12, 0x13, callbacks.trampCursorVFunc, sentinel}
	rDup, _, unrefDup := makeRuntime(2, 54, gTypeObject, fakeViewType, gobjBytes, viewBytes, viewBytes, alreadyPatched)
	rDup.installCursorHook()
	callbacks.mu.Lock()
	prevAfterDup := callbacks.prevCursorVFunc
	callbacks.mu.Unlock()
	if prevAfterDup == callbacks.trampCursorVFunc || prevAfterDup != 0x4242 || *unrefDup != 1 {
		t.Fatalf("duplicate hook mismatch: prev=%#x unref=%d", prevAfterDup, *unrefDup)
	}
}

func TestHostSnapshotZeroRegionAndSyncScale(t *testing.T) {
	var scaleCalls []float64
	var visibleCalls []int32
	var focusInCalls, focusOutCalls int
	rt := &Runtime{
		wpeToplevelScaleChanged: func(tl uintptr, sc float64) {
			if tl != 0xabc {
				t.Fatalf("unexpected toplevel %#x", tl)
			}
			scaleCalls = append(scaleCalls, sc)
		},
		wpeToplevelResize: func(uintptr, int32, int32) int32 { return 1 },
		wpeViewSetVisible: func(view uintptr, visible int32) {
			if view != 0xdef {
				t.Fatalf("unexpected wpeView %#x", view)
			}
			visibleCalls = append(visibleCalls, visible)
		},
		wpeViewFocusIn: func(view uintptr) {
			if view != 0xdef {
				t.Fatalf("unexpected wpeView %#x", view)
			}
			focusInCalls++
		},
		wpeViewFocusOut: func(view uintptr) {
			if view != 0xdef {
				t.Fatalf("unexpected wpeView %#x", view)
			}
			focusOutCalls++
		},
	}
	mgr := NewManager(func(fn func()) { fn() })
	mgr.available = true
	mgr.rt = rt
	wh := mgr.NewWindowHosts(WindowCallbacks{
		Scale: func() float32 { return 1 },
		Live:  func() bool { return true },
	})

	h := &webViewHost{
		wh:       wh,
		mgr:      mgr,
		rt:       rt,
		wpeView:  0xdef,
		toplevel: 0xabc,
		scale:    1,
		width:    400,
		height:   300,
	}
	wh.hosts = map[string]*webViewHost{"wv": h}

	// Fractional layout geometry updates width/height rounded, while HostSnapshot
	// preserves zero Region so ui keeps exact layout box and .Radius(...).
	h.sync(platform.HostSpec{
		ID:    "wv",
		Kind:  platform.HostWebView,
		Rect:  platform.Rect{W: 399.6, H: 299.4},
		Clip:  platform.Rect{W: 399.6, H: 299.4},
		Mode:  platform.HostLive,
		Focus: true,
	}, 1)
	src := make([]byte, 400*300*4)
	h.frames.CopyFrom(src, 400, 300, 400*4, PixelFormatRGBA8888)
	snap := wh.HostSnapshot("wv")
	if _, ok := snap.Pixels.(*image.RGBA); !ok {
		t.Fatalf("HostSnapshot Pixels = %T, want *image.RGBA", snap.Pixels)
	}
	if snap.Region != (platform.Rect{}) {
		t.Fatalf("HostSnapshot Region = %+v, want zero rect for rounded-corner preservation", snap.Region)
	}

	// SyncScale propagates scale changes even when logical HostSpec stays identical.
	wh.SyncScale(2)
	wh.SyncScale(2) // idempotent when unchanged
	wh.SyncScale(1.5)
	wh.SyncScale(1)
	wantScales := []float64{2, 1.5, 1}
	if !slices.Equal(scaleCalls, wantScales) {
		t.Fatalf("wpe_toplevel_scale_changed calls = %v, want %v", scaleCalls, wantScales)
	}

	// Transitioning to HostHidden syncs visibility off and focus out cleanly.
	h.sync(platform.HostSpec{
		ID:   "wv",
		Kind: platform.HostWebView,
		Rect: platform.Rect{W: 399.6, H: 299.4},
		Mode: platform.HostHidden,
	}, 1)
	if !slices.Equal(visibleCalls, []int32{1, 0}) || focusInCalls != 1 || focusOutCalls != 1 {
		t.Fatalf("visible=%v focusIn=%d focusOut=%d", visibleCalls, focusInCalls, focusOutCalls)
	}
}

func TestWebViewHostMockNilGuardsAndEvalLifecycle(t *testing.T) {
	callbacks.ensureInit()

	// 1. Hosts with zero native handles or nil/partial Runtime hooks never nil-deref.
	mgr := NewManager(nil)
	mgr.available = true
	wh := mgr.NewWindowHosts(WindowCallbacks{
		Scale: func() float32 { return 1 },
		Live:  func() bool { return true },
	})
	var gotScale float64
	wh.AddTestScaleHost("scale-only", 1, func(sc float64) { gotScale = sc })
	wh.SyncScale(2)
	if gotScale != 2 {
		t.Fatalf("AddTestScaleHost gotScale = %v, want 2", gotScale)
	}

	sparseHosts := []*webViewHost{
		wh.hosts["scale-only"],
		{wh: wh, mgr: mgr, rt: &Runtime{}, scale: 1},
		{wh: wh, mgr: mgr, rt: nil, wpeView: 0x1, toplevel: 0x2, wv: 0x3, ucm: 0x4, scale: 1},
	}
	for _, h := range sparseHosts {
		h.sync(platform.HostSpec{
			ID:    "sparse",
			Kind:  platform.HostWebView,
			Rect:  platform.Rect{W: 120, H: 80},
			Clip:  platform.Rect{W: 120, H: 80},
			Mode:  platform.HostLive,
			Focus: true,
		}, 1.5)
		h.sync(platform.HostSpec{
			ID:   "sparse",
			Kind: platform.HostWebView,
			Mode: platform.HostHidden,
		}, 1.5)
		h.connectSignals()
		h.onBufferRendered(0x10)
		h.onNotifyURI()
		h.onNotifyTitle()
		_ = h.onDecidePolicy(0x10, webkitPolicyDecisionNavigationAction)
		_ = h.onCreate(0x10)
		h.onScriptMessage(0x10, false)
		_ = h.onScriptDialog(0x10)
		_ = h.onFileChooser(0x10)
		h.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 5, Y: 5})
		h.scroll(platform.ScrollEvent{X: 5, Y: 5, DY: 10})
		h.key(platform.KeyEvent{Down: true, Key: "a", Text: "a"})
		_ = h.navigate("https://example.com")
		h.back()
		_ = h.reload()
		h.eval("1+1", 1)
		h.leaveFocus(1)
		h.destroy()
	}

	// 2. destroy() clears pendingEvals & callback table without posting dead errors,
	// whereas onProcessTerminated posts error events for pending non-zero ReqIDs.
	var evs []platform.WebViewEvent
	whEv := mgr.NewWindowHosts(WindowCallbacks{
		Live: func() bool { return true },
		Handler: func() platform.Handler {
			return &testEvalHandler{onEvent: func(e platform.WebViewEvent) { evs = append(evs, e) }}
		},
	})
	hDestroy := &webViewHost{wh: whEv, mgr: mgr, rt: &Runtime{}, pendingEvals: map[uintptr]uint64{}}
	callbacks.mu.Lock()
	idDestroy := callbacks.allocIDLocked()
	hDestroy.pendingEvals[idDestroy] = 42
	callbacks.evalAsyncHandlers[idDestroy] = func(uintptr, uintptr) {}
	callbacks.mu.Unlock()
	t.Cleanup(func() {
		callbacks.mu.Lock()
		delete(callbacks.evalAsyncHandlers, idDestroy)
		callbacks.mu.Unlock()
	})

	hDestroy.destroy()
	if len(hDestroy.pendingEvals) != 0 || len(evs) != 0 {
		t.Fatalf("destroy posted/retained pending evals: pending=%d events=%+v", len(hDestroy.pendingEvals), evs)
	}
	callbacks.mu.Lock()
	_, leakedDestroy := callbacks.evalAsyncHandlers[idDestroy]
	callbacks.mu.Unlock()
	if leakedDestroy {
		t.Fatal("destroy leaked evalAsyncHandlers entry")
	}

	hTerm := &webViewHost{wh: whEv, mgr: mgr, rt: &Runtime{}, pendingEvals: map[uintptr]uint64{}}
	callbacks.mu.Lock()
	idTerm := callbacks.allocIDLocked()
	idInternal := callbacks.allocIDLocked()
	hTerm.pendingEvals[idTerm] = 99
	hTerm.pendingEvals[idInternal] = 0
	callbacks.evalAsyncHandlers[idTerm] = func(uintptr, uintptr) {}
	callbacks.evalAsyncHandlers[idInternal] = func(uintptr, uintptr) {}
	callbacks.mu.Unlock()
	t.Cleanup(func() {
		callbacks.mu.Lock()
		delete(callbacks.evalAsyncHandlers, idTerm)
		delete(callbacks.evalAsyncHandlers, idInternal)
		callbacks.mu.Unlock()
	})

	hTerm.onProcessTerminated(0)
	if len(hTerm.pendingEvals) != 0 {
		t.Fatalf("onProcessTerminated retained pendingEvals: %v", hTerm.pendingEvals)
	}
	if len(evs) != 2 || evs[0].Kind != platform.WebViewEventEval || evs[0].ReqID != 99 || evs[0].Err == nil || evs[1].Kind != platform.WebViewEventTerminated {
		t.Fatalf("onProcessTerminated events = %+v, want Eval(99, err) + Terminated", evs)
	}

	// 3. Monotonic timestamp clamps negative deltas and masks to 31 bits.
	if got := wpeTimestampSince(time.Now().Add(time.Minute)); got != 0 {
		t.Fatalf("wpeTimestampSince(future) = %d, want 0", got)
	}
	t1 := wpeTimestamp()
	t2 := wpeTimestamp()
	if t2 < t1 || t2 > 0x7fffffff {
		t.Fatalf("non-monotonic or out-of-range wpeTimestamp: t1=%d t2=%d", t1, t2)
	}
	if got := wpeTimestampSince(time.Now().Add(-time.Duration((1<<31)+50) * time.Millisecond)); got > 0x7fffffff {
		t.Fatalf("wpeTimestampSince mask failed: %#x", got)
	}
}

type testEvalHandler struct {
	platform.Handler
	onEvent func(platform.WebViewEvent)
}

func (h *testEvalHandler) HostEvent(_ string, ev any) {
	if wv, ok := ev.(platform.WebViewEvent); ok && h.onEvent != nil {
		h.onEvent(wv)
	}
}

func TestManagerCloseCancelsPendingClearWebsiteData(t *testing.T) {
	callbacks.ensureInit()
	t.Setenv("XDG_DATA_HOME", "/data")
	t.Setenv("XDG_CACHE_HOME", "/cache")

	var nextCancel uintptr = 0x500
	var canceled []uintptr
	var unreffed []uintptr
	var clearedIDs []uintptr
	finishCalls := 0
	sessions := 0

	rt := &Runtime{
		webkitNetworkSessionNew: func(data, cache string) uintptr {
			sessions++
			if data != "/data/com.example.app/wpe/data" || cache != "/cache/com.example.app/wpe/cache" {
				t.Fatalf("wrong owner on windowless clear: %q, %q", data, cache)
			}
			return 0x10
		},
		webkitNetworkSessionGetDataManager: func(session uintptr) uintptr {
			if session != 0x10 {
				t.Fatalf("clearing unexpected session %#x", session)
			}
			return 0x20
		},
		gCancellableNew: func() uintptr {
			nextCancel++
			return nextCancel
		},
		gCancellableCancel: func(c uintptr) { canceled = append(canceled, c) },
		gObjectUnref:       func(o uintptr) { unreffed = append(unreffed, o) },
		webkitWebsiteDataManagerClear: func(_ uintptr, _ uint32, _ int64, _ uintptr, _ uintptr, userData uintptr) {
			clearedIDs = append(clearedIDs, userData)
		},
		webkitWebsiteDataManagerClearFinish: func(uintptr, uintptr, **GError) int32 {
			finishCalls++
			return 1
		},
	}

	ops := &fakeGLibOps{timeoutMs: -1}
	bridge := NewGLibPpollBridge(ops, 1)
	bridge.poll = func([]unix.PollFd, *unix.Timespec) (int, error) { return 0, nil }

	mgr := NewManager(nil)
	setup := mgr.NewWindowHosts(WindowCallbacks{})
	if err := setup.HostCommand("", platform.AppIdentity{ID: " com.example.app "}); err != nil {
		t.Fatal(err)
	}
	if err := setup.HostCommand("", platform.AppIdentity{ID: "other"}); err == nil {
		t.Fatal("accepted reassignment of storage owner")
	}
	setup.Close()
	mgr.probed = true
	mgr.available = true
	mgr.rt = rt
	mgr.bridge = bridge

	var results []error
	mgr.ClearWebsiteData(func(err error) { results = append(results, err) })
	mgr.ClearWebsiteData(func(err error) { results = append(results, err) })
	if session, err := mgr.persistentSession(); err != nil || session != 0x10 || sessions != 1 {
		t.Fatalf("shared session = %#x, %v, opened %d times", session, err, sessions)
	}

	if !mgr.Active() || len(clearedIDs) != 2 || len(mgr.pendingClears) != 2 {
		t.Fatalf("expected 2 active pending ClearWebsiteData ops, active=%v cleared=%v", mgr.Active(), clearedIDs)
	}

	mgr.Close()

	if mgr.Active() || mgr.Bridge() != nil || mgr.pendingOps != 0 || len(mgr.pendingClears) != 0 {
		t.Fatalf("Manager.Close left active/pending state: active=%v bridge=%v ops=%d clears=%d", mgr.Active(), mgr.Bridge(), mgr.pendingOps, len(mgr.pendingClears))
	}
	if ops.acquireCalls != 1 || ops.releaseCalls != 1 {
		t.Fatalf("Manager.Close GLib cleanup pump mismatch: acquire=%d release=%d, want 1 each", ops.acquireCalls, ops.releaseCalls)
	}
	if len(results) != 2 {
		t.Fatalf("ClearWebsiteData callbacks = %d, want 2", len(results))
	}
	for i, err := range results {
		if !errors.Is(err, platform.ErrCanceled) {
			t.Fatalf("result[%d] = %v, want ErrCanceled", i, err)
		}
	}
	if len(canceled) != 2 || !slices.Equal(unreffed, []uintptr{0x501, 0x502, 0x10}) {
		t.Fatalf("canceled=%v unreffed=%v, want two clears then one session release", canceled, unreffed)
	}

	callbacks.mu.Lock()
	for _, id := range clearedIDs {
		if _, leaked := callbacks.clearAsyncHandlers[id]; leaked {
			callbacks.mu.Unlock()
			t.Fatalf("clearAsyncHandlers leaked callback id %d after Close", id)
		}
	}
	callbacks.mu.Unlock()

	// Late GLib callback firing for a canceled ID must be a harmless no-op.
	purego.SyscallN(callbacks.trampClearAsync, 0x20, 0x30, clearedIDs[0])
	if finishCalls != 0 || len(results) != 2 {
		t.Fatalf("late callback ran after Close: finishCalls=%d results=%d", finishCalls, len(results))
	}
}

func TestDefensiveNilAndTypeBoundsGuards(t *testing.T) {
	// 1. Nil and sparse *Runtime GLibPollOps methods degrade safely without nil-deref.
	var nilRT *Runtime
	var prio, timeout int32
	if nilRT.Acquire(1) || nilRT.Prepare(1, &prio) || nilRT.Query(1, 0, &timeout, nil, 0) != 0 || nilRT.Check(1, 0, nil, 0) {
		t.Fatal("nil *Runtime GLibPollOps did not return zero values")
	}
	nilRT.Dispatch(1)
	nilRT.Release(1)

	emptyRT := &Runtime{}
	if emptyRT.Acquire(1) || emptyRT.Prepare(1, &prio) || emptyRT.Query(1, 0, &timeout, nil, 0) != 0 || emptyRT.Check(1, 0, nil, 0) {
		t.Fatal("empty *Runtime GLibPollOps did not return zero values")
	}
	emptyRT.Dispatch(1)
	emptyRT.Release(1)

	// 2. Zero-value Manager lazily allocates windows map on NewWindowHosts, and
	//    NewTestManager (probed/available with rt==nil) rejects createHost cleanly.
	var zeroMgr Manager
	whZero := zeroMgr.NewWindowHosts(WindowCallbacks{})
	if len(zeroMgr.windows) != 1 {
		t.Fatalf("zero-value Manager.NewWindowHosts windows len = %d, want 1", len(zeroMgr.windows))
	}
	whZero.Close()
	zeroMgr.Close()

	var loadErrs []error
	testMgr := NewTestManager(func(fn func()) { fn() }, &fakeGLibOps{timeoutMs: -1})
	whTest := testMgr.NewWindowHosts(WindowCallbacks{
		Live:  func() bool { return true },
		Scale: func() float32 { return float32(math.Inf(1)) },
		Handler: func() platform.Handler {
			return &testEvalHandler{onEvent: func(ev platform.WebViewEvent) {
				if ev.Kind == platform.WebViewEventLoad && ev.Err != nil {
					loadErrs = append(loadErrs, ev.Err)
				}
			}}
		},
	})
	whTest.SyncHosts([]platform.HostSpec{{
		ID:   "no-rt",
		Kind: platform.HostWebView,
		Rect: platform.Rect{W: 100, H: 80},
		Mode: platform.HostLive,
	}})
	if len(loadErrs) != 1 || !errors.Is(loadErrs[0], platform.ErrUnsupported) {
		t.Fatalf("NewTestManager SyncHosts loadErrs = %v, want [ErrUnsupported]", loadErrs)
	}
	whTest.hosts = map[string]*webViewHost{"nil-entry": nil}
	whTest.SyncScale(2)
	whTest.Close()

	// 3. onDecidePolicy and onCreate guard zero C handles (action/req/resp == 0)
	//    instead of passing NULL into downstream WebKit getters.
	downstreamCalls := 0
	ignored := 0
	used := 0
	policyRT := &Runtime{
		webkitPolicyDecisionUse:             func(uintptr) { used++ },
		webkitPolicyDecisionIgnore:          func(uintptr) { ignored++ },
		webkitNavPolicyDecisionGetAction:    func(uintptr) uintptr { return 0 },
		webkitRespPolicyDecisionIsMainFrame: func(uintptr) int32 { return 1 },
		webkitRespPolicyDecisionGetResponse: func(uintptr) uintptr { return 0 },
		webkitRespPolicyDecisionIsMIMESupp:  func(uintptr) int32 { return 1 },
		webkitNavActionGetRequest: func(action uintptr) uintptr {
			if action == 0 {
				downstreamCalls++
			}
			return 0
		},
		webkitURIRequestGetURI: func(req uintptr) uintptr {
			if req == 0 {
				downstreamCalls++
			}
			return 0
		},
		webkitURIResponseGetURI: func(resp uintptr) uintptr {
			if resp == 0 {
				downstreamCalls++
			}
			return 0
		},
	}
	hPolicy := &webViewHost{rt: policyRT, wv: 0x10}
	if !hPolicy.onDecidePolicy(0x1, webkitPolicyDecisionNavigationAction) ||
		!hPolicy.onDecidePolicy(0x2, webkitPolicyDecisionNewWindowAction) ||
		!hPolicy.onDecidePolicy(0x3, webkitPolicyDecisionResponse) {
		t.Fatal("onDecidePolicy returned false on handled policy types with zero handles")
	}
	if hPolicy.onCreate(0x4) != 0 {
		t.Fatal("onCreate returned non-zero with zero request")
	}
	// Also cover non-zero action returning zero req.
	policyRT.webkitNavPolicyDecisionGetAction = func(uintptr) uintptr { return 0x99 }
	if !hPolicy.onDecidePolicy(0x5, webkitPolicyDecisionNavigationAction) ||
		!hPolicy.onDecidePolicy(0x6, webkitPolicyDecisionNewWindowAction) {
		t.Fatal("onDecidePolicy returned false on zero req")
	}
	if downstreamCalls != 0 || used != 0 || ignored != 5 {
		t.Fatalf("null-handle policy guard mismatch: downstreamCalls=%d used=%d ignored=%d", downstreamCalls, used, ignored)
	}

	// 4. Scale / geometry NaN/Inf/overflow bounds and onBufferRendered guards.
	var scales []float64
	var resizes [][2]int32
	var pixelBuf [16]byte
	var bufW, bufH int32
	var bufByteLen uintptr
	var bufSHMType, bufDMAType uintptr
	var bufSHMFmt uint32
	boundsRT := &Runtime{
		wpeToplevelScaleChanged: func(_ uintptr, sc float64) { scales = append(scales, sc) },
		wpeToplevelResize:       func(_ uintptr, w, h int32) int32 { resizes = append(resizes, [2]int32{w, h}); return 1 },
		wpeBufferGetWidth:       func(uintptr) int32 { return bufW },
		wpeBufferGetHeight:      func(uintptr) int32 { return bufH },
		wpeBufferImportToPixels: func(uintptr, **GError) uintptr { return 0x77 },
		gBytesGetData: func(_ uintptr, sz *uintptr) uintptr {
			*sz = bufByteLen
			return uintptr(unsafe.Pointer(&pixelBuf[0]))
		},
		gTypeCheckInstanceIsA: func(_ uintptr, iface uintptr) int32 {
			if iface == 0 {
				t.Fatal("gTypeCheckInstanceIsA called with zero GType")
			}
			if iface == bufSHMType {
				return 1
			}
			return 0
		},
		wpeBufferSHMGetType:    func() uintptr { return bufSHMType },
		wpeBufferSHMGetFormat:  func(uintptr) uint32 { return bufSHMFmt },
		wpeBufferDMABufGetType: func() uintptr { return bufDMAType },
	}
	hBounds := &webViewHost{rt: boundsRT, toplevel: 0xabc, scale: 1, visible: true}
	hBounds.applyScale(float32(math.NaN()))
	hBounds.applyScale(float32(math.Inf(1)))
	hBounds.applyScale(float32(math.Inf(-1)))
	hBounds.applyScale(0)
	if len(scales) != 0 || hBounds.scale != 1 {
		t.Fatalf("invalid scales mutated host: scales=%v host.scale=%v", scales, hBounds.scale)
	}
	hBounds.applyScale(2)
	hBounds.applyScale(float32(math.NaN()))
	if !slices.Equal(scales, []float64{2, 1}) || hBounds.scale != 1 {
		t.Fatalf("NaN fallback scale mismatch: scales=%v host.scale=%v", scales, hBounds.scale)
	}

	// Non-finite or > MaxInt32 geometry dimensions must be ignored without calling resize.
	for _, rect := range []platform.Rect{
		{W: float32(math.NaN()), H: 100},
		{W: 100, H: float32(math.Inf(1))},
		{W: float32(math.Inf(-1)), H: 100},
		{W: 1e20, H: 100},
		{W: 0, H: 100},
	} {
		hBounds.applyGeometry(platform.HostSpec{Rect: rect}, 1)
	}
	if len(resizes) != 0 {
		t.Fatalf("invalid geometry triggered resize: %v", resizes)
	}
	hBounds.applyGeometry(platform.HostSpec{Rect: platform.Rect{W: 320.4, H: 200.6}}, 1)
	if !slices.Equal(resizes, [][2]int32{{320, 201}}) {
		t.Fatalf("valid geometry resizes = %v, want [[320 201]]", resizes)
	}

	// onBufferRendered rejects dimension multiplication overflow (w*4*ht > math.MaxInt),
	// oversized byteLen (> math.MaxInt), truncated buffers (byteLen < w*ht*4), and
	// unrecognized buffer subtypes (zero GTypes never passed to gTypeCheckInstanceIsA).
	bufW, bufH, bufByteLen, bufSHMType, bufDMAType, bufSHMFmt = math.MaxInt32, math.MaxInt32, 16, 0x1, 0x2, wpePixelFormatARGB8888
	hBounds.onBufferRendered(0x10)
	bufW, bufH, bufByteLen, bufSHMType, bufDMAType, bufSHMFmt = 2, 2, ^uintptr(0), 0x1, 0x2, wpePixelFormatARGB8888
	hBounds.onBufferRendered(0x10)
	bufW, bufH, bufByteLen, bufSHMType, bufDMAType, bufSHMFmt = 2, 2, 15, 0x1, 0x2, wpePixelFormatARGB8888
	hBounds.onBufferRendered(0x10)
	bufW, bufH, bufByteLen, bufSHMType, bufDMAType, bufSHMFmt = 2, 2, 16, 0, 0, wpePixelFormatARGB8888
	hBounds.onBufferRendered(0x10)
	if img, ver := hBounds.frames.Front(); img != nil || ver != 0 {
		t.Fatalf("invalid onBufferRendered calls produced frame: (%v, %d)", img, ver)
	}
	// Valid 2x2 ARGB8888 SHM buffer commits cleanly.
	bufW, bufH, bufByteLen, bufSHMType, bufDMAType, bufSHMFmt = 2, 2, 16, 0x1, 0x2, wpePixelFormatARGB8888
	hBounds.onBufferRendered(0x10)
	if img, ver := hBounds.frames.Front(); img == nil || ver != 1 {
		t.Fatalf("valid onBufferRendered after overflow guards = (%v, %d), want non-nil ver 1", img, ver)
	}
}

func TestOnBufferRenderedTightRowsAndPixelFormats(t *testing.T) {
	const (
		shmGType uintptr = 0x101
		dmaGType uintptr = 0x102
		bufSHM   uintptr = 0x201
		bufDMA   uintptr = 0x202
		bufOther uintptr = 0x203
	)

	var (
		evs             []platform.WebViewEvent
		bufW, bufH      int32
		shmFmt          uint32
		dmaFmt          uint32
		pixelData       []byte
		byteLenOverride uintptr
		importRet       uintptr
		importErr       *GError
		importCalls     int
		shmFmtCalls     int
		dmaFmtCalls     int
		errFreeCalls    int
	)

	rt := &Runtime{
		wpeBufferGetWidth:  func(uintptr) int32 { return bufW },
		wpeBufferGetHeight: func(uintptr) int32 { return bufH },
		gTypeCheckInstanceIsA: func(inst, iface uintptr) int32 {
			if iface == 0 {
				t.Fatal("gTypeCheckInstanceIsA called with zero GType")
			}
			switch {
			case inst == bufSHM && iface == shmGType:
				return 1
			case inst == bufDMA && iface == dmaGType:
				return 1
			default:
				return 0
			}
		},
		wpeBufferSHMGetType: func() uintptr { return shmGType },
		wpeBufferSHMGetFormat: func(inst uintptr) uint32 {
			if inst != bufSHM {
				t.Fatalf("wpe_buffer_shm_get_format called on non-SHM instance %#x", inst)
			}
			shmFmtCalls++
			return shmFmt
		},
		wpeBufferDMABufGetType: func() uintptr { return dmaGType },
		wpeBufferDMABufGetFormat: func(inst uintptr) uint32 {
			if inst != bufDMA {
				t.Fatalf("wpe_buffer_dma_buf_get_format called on non-DMABuf instance %#x", inst)
			}
			dmaFmtCalls++
			return dmaFmt
		},
		wpeBufferImportToPixels: func(_ uintptr, gerr **GError) uintptr {
			importCalls++
			if importErr != nil && gerr != nil {
				*gerr = importErr
			}
			return importRet
		},
		gBytesGetData: func(_ uintptr, sz *uintptr) uintptr {
			if byteLenOverride != 0 {
				*sz = byteLenOverride
			} else {
				*sz = uintptr(len(pixelData))
			}
			if len(pixelData) == 0 {
				return 0
			}
			return uintptr(unsafe.Pointer(&pixelData[0]))
		},
		gErrorFree: func(uintptr) { errFreeCalls++ },
	}

	mgr := NewManager(nil)
	wh := mgr.NewWindowHosts(WindowCallbacks{
		Post:  func(fn func()) { fn() },
		Scale: func() float32 { return 1 },
		Live:  func() bool { return true },
		Handler: func() platform.Handler {
			return &testEvalHandler{onEvent: func(e platform.WebViewEvent) { evs = append(evs, e) }}
		},
	})
	h := &webViewHost{
		wh:      wh,
		mgr:     mgr,
		rt:      rt,
		spec:    platform.HostSpec{ID: "web", Kind: platform.HostWebView},
		visible: true,
	}

	checkRGBA := func(t *testing.T, img *image.RGBA, x, y int, r, g, b, a uint8) {
		t.Helper()
		got := img.RGBAAt(x, y)
		if got.R != r || got.G != g || got.B != b || got.A != a {
			t.Fatalf("pixel(%d,%d) = %+v, want {%d %d %d %d}", x, y, got, r, g, b, a)
		}
	}

	// 1. WPE 2.54.3+ SHM tight-row regression: 2x2 buffer returns 16 tightly packed bytes
	// even when the underlying SHM allocation originally had padded stride (e.g. 12).
	// Both rows must arrive intact with a single WebViewEventFrame.
	bufW, bufH = 2, 2
	shmFmt = wpePixelFormatARGB8888
	importRet, importErr, byteLenOverride = 0x77, nil, 0
	pixelData = []byte{
		// Row 0 (BGRA): (255,10,20,255), (30,240,40,180)
		20, 10, 255, 255, 40, 240, 30, 180,
		// Row 1 (BGRA): (50,60,230,128), (128,64,32,255)
		230, 60, 50, 128, 32, 64, 128, 255,
	}
	h.onBufferRendered(bufSHM)
	if len(evs) != 1 || evs[0].Kind != platform.WebViewEventFrame {
		t.Fatalf("SHM tight frame events = %+v, want 1 WebViewEventFrame", evs)
	}
	if importCalls != 1 || shmFmtCalls != 1 || dmaFmtCalls != 0 {
		t.Fatalf("call counts = import:%d shmFmt:%d dmaFmt:%d, want 1,1,0", importCalls, shmFmtCalls, dmaFmtCalls)
	}
	snap := h.snapshot()
	img, ok := snap.Pixels.(*image.RGBA)
	if !ok || img.Rect != image.Rect(0, 0, 2, 2) || img.Stride != 8 {
		t.Fatalf("SHM snapshot = %T %+v, want 2x2 *image.RGBA stride 8", snap.Pixels, img)
	}
	checkRGBA(t, img, 0, 0, 255, 10, 20, 255)
	checkRGBA(t, img, 1, 0, 30, 240, 40, 180)
	checkRGBA(t, img, 0, 1, 50, 60, 230, 128)
	checkRGBA(t, img, 1, 1, 128, 64, 32, 255)

	// 2. WPEBufferDMABuf ARGB8888 preserves premultiplied alpha across both rows.
	evs = nil
	dmaFmt = drmFormatARGB8888
	pixelData = []byte{
		// Row 0 (BGRA): (100,50,25,120), (10,20,30,200)
		25, 50, 100, 120, 30, 20, 10, 200,
		// Row 1 (BGRA): (200,150,100,64), (1,2,3,255)
		100, 150, 200, 64, 3, 2, 1, 255,
	}
	h.onBufferRendered(bufDMA)
	if len(evs) != 1 || evs[0].Kind != platform.WebViewEventFrame {
		t.Fatalf("DMABuf ARGB events = %+v, want 1 WebViewEventFrame", evs)
	}
	if dmaFmtCalls != 1 || shmFmtCalls != 1 {
		t.Fatalf("format getter counts = shm:%d dma:%d, want 1,1", shmFmtCalls, dmaFmtCalls)
	}
	img = h.snapshot().Pixels.(*image.RGBA)
	checkRGBA(t, img, 0, 0, 100, 50, 25, 120)
	checkRGBA(t, img, 1, 0, 10, 20, 30, 200)
	checkRGBA(t, img, 0, 1, 200, 150, 100, 64)
	checkRGBA(t, img, 1, 1, 1, 2, 3, 255)

	// 3. WPEBufferDMABuf XRGB8888 (3x2 odd width covering SWAR + 4-byte tail)
	// forces output alpha to 0xFF even when the X byte is 0x00.
	evs = nil
	bufW, bufH = 3, 2
	dmaFmt = drmFormatXRGB8888
	pixelData = []byte{
		// Row 0 (BGRX): X bytes are 0x00, 0x33, 0x00
		10, 20, 30, 0x00, 40, 50, 60, 0x33, 70, 80, 90, 0x00,
		// Row 1 (BGRX): X bytes are 0x7f, 0x00, 0x01
		110, 120, 130, 0x7f, 140, 150, 160, 0x00, 170, 180, 190, 0x01,
	}
	h.onBufferRendered(bufDMA)
	if len(evs) != 1 || evs[0].Kind != platform.WebViewEventFrame {
		t.Fatalf("DMABuf XRGB events = %+v, want 1 WebViewEventFrame", evs)
	}
	img = h.snapshot().Pixels.(*image.RGBA)
	if img.Rect != image.Rect(0, 0, 3, 2) || img.Stride != 12 {
		t.Fatalf("DMABuf XRGB rect/stride = %v / %d, want 3x2 / 12", img.Rect, img.Stride)
	}
	checkRGBA(t, img, 0, 0, 30, 20, 10, 255)
	checkRGBA(t, img, 1, 0, 60, 50, 40, 255)
	checkRGBA(t, img, 2, 0, 90, 80, 70, 255)
	checkRGBA(t, img, 0, 1, 130, 120, 110, 255)
	checkRGBA(t, img, 1, 1, 160, 150, 140, 255)
	checkRGBA(t, img, 2, 1, 190, 180, 170, 255)
	_, verBeforeFailures := h.frames.Front()

	// 4. Failure / unsupported cases must neither advance frame version nor emit WebViewEventFrame.
	// Unsupported formats & subtypes must fail before calling wpe_buffer_import_to_pixels.
	evs = nil
	importsBefore := importCalls

	bufW, bufH = 2, 2
	shmFmt = 99 // unknown WPEPixelFormat
	h.onBufferRendered(bufSHM)

	dmaFmt = 'N' | 'V'<<8 | '1'<<16 | '2'<<24 // unsupported DRM FourCC
	h.onBufferRendered(bufDMA)

	h.onBufferRendered(bufOther) // unknown WPEBuffer subtype

	// Missing format getter bindings must also reject safely before import_to_pixels.
	savedSHMFmt := rt.wpeBufferSHMGetFormat
	rt.wpeBufferSHMGetFormat = nil
	h.onBufferRendered(bufSHM)
	rt.wpeBufferSHMGetFormat = savedSHMFmt

	savedDMAFmt := rt.wpeBufferDMABufGetFormat
	rt.wpeBufferDMABufGetFormat = nil
	h.onBufferRendered(bufDMA)
	rt.wpeBufferDMABufGetFormat = savedDMAFmt

	if importCalls != importsBefore {
		t.Fatalf("unsupported format/subtype still called wpe_buffer_import_to_pixels (%d -> %d)", importsBefore, importCalls)
	}

	// GError, null GBytes, empty data, and truncated tight buffer emit no frame event.
	shmFmt = wpePixelFormatARGB8888
	gerrVal := GError{Domain: 1, Code: 7}
	importErr, importRet = &gerrVal, 0
	h.onBufferRendered(bufSHM)
	if errFreeCalls != 1 {
		t.Fatalf("gErrorFree calls = %d, want 1", errFreeCalls)
	}

	importErr, importRet = nil, 0
	h.onBufferRendered(bufSHM)

	importRet = 0x77
	pixelData = nil
	byteLenOverride = 0
	h.onBufferRendered(bufSHM)

	pixelData = make([]byte, 15) // 2x2 needs 16 bytes
	byteLenOverride = 15
	h.onBufferRendered(bufSHM)

	if len(evs) != 0 {
		t.Fatalf("failure paths emitted unexpected events: %+v", evs)
	}
	if _, verAfter := h.frames.Front(); verAfter != verBeforeFailures {
		t.Fatalf("failure paths mutated frame version: %d -> %d", verBeforeFailures, verAfter)
	}
}

func TestWPEPointerCancelClearsState(t *testing.T) {
	type moveEv struct {
		kind uint32
		mods uint32
	}
	var moves []moveEv
	var buttons []uint32
	rt := &Runtime{
		wpeEventPointerMoveNew: func(kind uint32, _ uintptr, _ uint32, _ uint32, mods uint32, _, _, _, _ float64) uintptr {
			moves = append(moves, moveEv{kind: kind, mods: mods})
			return 0x101
		},
		wpeEventPointerButtonNew: func(_ uint32, _ uintptr, _ uint32, _ uint32, _ uint32, btn uint32, _, _ float64, _ uint32) uintptr {
			buttons = append(buttons, btn)
			return 0x102
		},
		wpeViewEvent:  func(uintptr, uintptr) {},
		wpeEventUnref: func(uintptr) {},
	}
	h := &webViewHost{rt: rt, wpeView: 0x200}

	if h.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 10, Y: 20, Button: platform.PointerButtonNone, Clicks: 1}) {
		t.Fatal("PointerButtonNone down should be rejected")
	}
	if h.pointer(platform.PointerEvent{Phase: platform.PointerUp, X: 10, Y: 20, Button: platform.PointerButtonNone, Clicks: 1}) {
		t.Fatal("PointerButtonNone up should be rejected")
	}
	if !h.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 10, Y: 20, Button: platform.PointerButtonPrimary, Clicks: 1}) {
		t.Fatal("primary down rejected")
	}
	if !h.pointer(platform.PointerEvent{Phase: platform.PointerDown, X: 10, Y: 20, Button: platform.PointerButtonBack, Clicks: 1}) {
		t.Fatal("back down rejected")
	}
	if h.heldButtons != (platform.PointerButtonsPrimary|platform.PointerButtonsBack) || !h.pointerInside {
		t.Fatalf("after downs: held=%#x inside=%v", h.heldButtons, h.pointerInside)
	}
	if len(buttons) != 2 || buttons[0] != wpeButtonPrimary || buttons[1] != wpeButtonBack {
		t.Fatalf("buttons sent to WPE = %v, want [%d %d]", buttons, wpeButtonPrimary, wpeButtonBack)
	}

	// Single-button cancel of Back keeps Primary held and does not emit Leave.
	if !h.pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonBack}) {
		t.Fatal("back PointerCancel rejected")
	}
	if h.heldButtons != platform.PointerButtonsPrimary || !h.pointerInside {
		t.Fatalf("back cancel disturbed primary: held=%#x inside=%v", h.heldButtons, h.pointerInside)
	}
	if moves[len(moves)-1].kind == wpeEventPointerLeave {
		t.Fatalf("back cancel unexpectedly left view: moves=%+v", moves)
	}

	if !h.pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone}) {
		t.Fatal("whole-stream PointerCancel rejected")
	}
	if h.heldButtons != 0 || h.pointerInside {
		t.Fatalf("cancel left state held=%#x inside=%v", h.heldButtons, h.pointerInside)
	}
	if n := len(moves); n == 0 || moves[n-1].kind != wpeEventPointerLeave || moves[n-1].mods != 0 {
		t.Fatalf("cancel moves = %+v, want final PointerLeave with 0 mods", moves)
	}

	// Hovering with no held button: single-button cancel must not emit Leave.
	moves = nil
	if !h.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 12, Y: 22}) {
		t.Fatal("hover move rejected")
	}
	if !h.pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonBack}) {
		t.Fatal("hover single-button cancel rejected")
	}
	if !h.pointerInside || moves[len(moves)-1].kind == wpeEventPointerLeave {
		t.Fatalf("hover single-button cancel left view: inside=%v moves=%+v", h.pointerInside, moves)
	}

	// Whole-stream cancel clears pointerInside even when move callback is nil.
	h.rt.wpeEventPointerMoveNew = nil
	if !h.pointer(platform.PointerEvent{Phase: platform.PointerCancel, Button: platform.PointerButtonNone}) {
		t.Fatal("nil-callback whole-stream cancel rejected")
	}
	if h.pointerInside || h.heldButtons != 0 {
		t.Fatalf("nil-callback cancel left inside=%v held=%#x", h.pointerInside, h.heldButtons)
	}
}
