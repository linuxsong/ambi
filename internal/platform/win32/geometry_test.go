package win32

import (
	"math"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowMaxSizeWin32Helpers(t *testing.T) {
	// Simulated non-client frame extents: 16px width, 39px height.
	fakeOuter := func(physW, physH int32) rect {
		return rect{0, 0, physW + 16, physH + 39}
	}

	t.Run("single axis MaxWidth leaves maxTrackSize.y untouched", func(t *testing.T) {
		mmi := minMaxInfo{
			minTrackSize: point{136, 39},
			maxTrackSize: point{3840, 2160},
		}
		win32ApplyMinMaxTrackBounds(&mmi, false, 0, 0, 500, 0, 1.5, 400, rect{}, fakeOuter)
		if mmi.maxTrackSize.x != physical(500, 1.5)+16 {
			t.Fatalf("maxTrackSize.x = %d, want %d", mmi.maxTrackSize.x, physical(500, 1.5)+16)
		}
		if mmi.maxTrackSize.y != 2160 {
			t.Fatalf("maxTrackSize.y = %d, want untouched 2160", mmi.maxTrackSize.y)
		}
	})

	t.Run("single axis MaxHeight leaves maxTrackSize.x untouched", func(t *testing.T) {
		mmi := minMaxInfo{
			minTrackSize: point{136, 39},
			maxTrackSize: point{3840, 2160},
		}
		win32ApplyMinMaxTrackBounds(&mmi, false, 0, 0, 0, 400, 2.0, 600, rect{}, fakeOuter)
		if mmi.maxTrackSize.x != 3840 {
			t.Fatalf("maxTrackSize.x = %d, want untouched 3840", mmi.maxTrackSize.x)
		}
		if mmi.maxTrackSize.y != physical(400, 2.0)+39 {
			t.Fatalf("maxTrackSize.y = %d, want %d", mmi.maxTrackSize.y, physical(400, 2.0)+39)
		}
	})

	t.Run("fullScreen relaxes maxTrackSize while keeping minTrackSize", func(t *testing.T) {
		mmi := minMaxInfo{
			minTrackSize: point{136, 39},
			maxTrackSize: point{3840, 2160},
		}
		win32ApplyMinMaxTrackBounds(&mmi, true, 200, 150, 500, 400, 1.0, 400, rect{}, fakeOuter)
		if mmi.minTrackSize != (point{216, 189}) {
			t.Fatalf("minTrackSize = %+v, want {216, 189}", mmi.minTrackSize)
		}
		if mmi.maxTrackSize != (point{3840, 2160}) {
			t.Fatalf("fullScreen modified maxTrackSize to %+v, want {3840, 2160}", mmi.maxTrackSize)
		}
	})

	t.Run("MinWidth/MinHeight exceeding work area clamps minTrackSize inside work area", func(t *testing.T) {
		mmi := minMaxInfo{
			minTrackSize: point{136, 39},
			maxTrackSize: point{3840, 2160},
		}
		win32ApplyMinMaxTrackBounds(&mmi, false, 2000, 1400, 0, 0, 1.0, 400, rect{0, 40, 1280, 760}, fakeOuter)
		if mmi.minTrackSize != (point{1280, 720}) {
			t.Fatalf("minTrackSize over workArea = %+v, want {1280, 720}", mmi.minTrackSize)
		}
	})

	t.Run("initial normalization clamps and raises Max<Min", func(t *testing.T) {
		w, h, minW, minH, maxW, maxH := win32NormalizeInitialWindowGeometry(platform.WindowOptions{
			Width:     900,
			Height:    float32(math.NaN()),
			MinWidth:  500,
			MaxWidth:  350, // Max < Min raises Max to 500
			MaxHeight: 450,
		})
		if minW != 500 || minH != 0 || maxW != 500 || maxH != 450 {
			t.Fatalf("limits = (%v,%v,%v,%v), want (500,0,500,450)", minW, minH, maxW, maxH)
		}
		if w != 500 || h != 450 {
			t.Fatalf("clamped initial size = %vx%v, want 500x450", w, h)
		}
	})
}

func TestWindowStateWin32Helpers(t *testing.T) {
	t.Run("WINDOWPLACEMENT ABI size", func(t *testing.T) {
		if got := unsafe.Sizeof(windowPlacement{}); got != 44 {
			t.Fatalf("sizeof(WINDOWPLACEMENT) = %d, want 44", got)
		}
	})

	t.Run("state precedence Minimized > FullScreen > Maximized > Normal", func(t *testing.T) {
		cases := []struct {
			min, fs, zoom bool
			want          platform.WindowState
		}{
			{false, false, false, platform.WindowStateNormal},
			{false, false, true, platform.WindowStateMaximized},
			{false, true, false, platform.WindowStateFullScreen},
			{false, true, true, platform.WindowStateFullScreen},
			{true, false, false, platform.WindowStateMinimized},
			{true, false, true, platform.WindowStateMinimized},
			{true, true, false, platform.WindowStateMinimized},
			{true, true, true, platform.WindowStateMinimized},
		}
		for _, tc := range cases {
			if got := win32StateFromFlags(tc.min, tc.fs, tc.zoom); got != tc.want {
				t.Errorf("win32StateFromFlags(%v,%v,%v) = %v, want %v", tc.min, tc.fs, tc.zoom, got, tc.want)
			}
		}
	})

	t.Run("initial state filtering", func(t *testing.T) {
		if got := win32NormalizeInitialState(platform.WindowOptions{Resizable: false, State: platform.WindowStateMaximized}); got != platform.WindowStateNormal {
			t.Fatalf("fixed maximized = %v, want Normal", got)
		}
		if got := win32NormalizeInitialState(platform.WindowOptions{Resizable: false, State: platform.WindowStateFullScreen}); got != platform.WindowStateFullScreen {
			t.Fatalf("fixed fullscreen = %v, want FullScreen", got)
		}
		if got := win32NormalizeInitialState(platform.WindowOptions{Resizable: true, Kind: platform.WindowKindDialog, State: platform.WindowStateFullScreen}); got != platform.WindowStateNormal {
			t.Fatalf("dialog fullscreen = %v, want Normal", got)
		}
		if got := win32NormalizeInitialState(platform.WindowOptions{Resizable: true, State: platform.WindowStateMinimized}); got != platform.WindowStateNormal {
			t.Fatalf("minimized initial = %v, want Normal", got)
		}
	})

	t.Run("borderless full-screen style and placement restore", func(t *testing.T) {
		const wsVisible = 0x10000000
		saved := uintptr(wsOverlappedWindow | wsVisible | wsMaximize)
		fs := win32FullScreenStyle(saved)
		if fs&(wsOverlappedWindow|wsMaximize) != 0 {
			t.Fatalf("full-screen style %#x still has frame/maximize bits", fs)
		}
		if fs&wsVisible == 0 {
			t.Fatalf("full-screen style %#x lost WS_VISIBLE", fs)
		}

		orig := windowPlacement{
			flags:          wpfRestoreToMaximized,
			showCmd:        swShowMaximized,
			normalPosition: rect{100, 100, 900, 700},
		}
		toNorm := win32ExitFullScreenPlacement(orig, false)
		if toNorm.showCmd != swShowNoActivate || toNorm.flags&wpfRestoreToMaximized != 0 || toNorm.normalPosition != orig.normalPosition {
			t.Fatalf("exit to normal placement = %+v", toNorm)
		}
		toMax := win32ExitFullScreenPlacement(orig, true)
		if toMax.showCmd != swShowMaximized || toMax.normalPosition != orig.normalPosition {
			t.Fatalf("exit to maximized placement = %+v", toMax)
		}
	})

	t.Run("orthogonal geometry phase, pending action, and init scope invariants", func(t *testing.T) {
		phaseCases := []struct {
			name          string
			phase         win32GeometryPhase
			fullScreen    bool
			styleActive   bool
			exiting       bool
			transitioning bool
		}{
			{"idle", win32PhaseIdle, false, false, false, false},
			{"entering_fullscreen", win32PhaseEnteringFullScreen, false, true, false, true},
			{"fullscreen", win32PhaseFullScreen, true, true, false, false},
			{"exiting_fullscreen", win32PhaseExitingFullScreen, false, false, true, true},
		}
		for _, tc := range phaseCases {
			if tc.phase.isFullScreen() != tc.fullScreen ||
				tc.phase.fullScreenStyleActive() != tc.styleActive ||
				tc.phase.exitingFullScreen() != tc.exiting ||
				tc.phase.isFullScreenTransition() != tc.transitioning {
				t.Errorf("phase %s predicates = (fs=%v style=%v exit=%v trans=%v), want (%v,%v,%v,%v)",
					tc.name,
					tc.phase.isFullScreen(), tc.phase.fullScreenStyleActive(),
					tc.phase.exitingFullScreen(), tc.phase.isFullScreenTransition(),
					tc.fullScreen, tc.styleActive, tc.exiting, tc.transitioning)
			}
		}

		pendingCases := []struct {
			state platform.WindowState
			want  win32PendingGeometryAction
		}{
			{platform.WindowStateNormal, win32PendingNone},
			{platform.WindowStateMinimized, win32PendingNone},
			{platform.WindowStateMaximized, win32PendingMaximized},
			{platform.WindowStateFullScreen, win32PendingFullScreen},
		}
		for _, tc := range pendingCases {
			if got := win32InitialPendingAction(tc.state); got != tc.want {
				t.Errorf("win32InitialPendingAction(%v) = %v, want %v", tc.state, got, tc.want)
			}
		}

		var scope win32GeomInitScope
		if scope.isActive() || scope.matches(0) || scope.matches(1) {
			t.Fatalf("zero scope reported active: %+v", scope)
		}
		scope.end(0)
		scope.end(1)
		scope.cancel()
		if scope.isActive() {
			t.Fatalf("noop end/cancel activated zero scope: %+v", scope)
		}

		tok1 := scope.begin()
		if tok1 == 0 || !scope.isActive() || !scope.matches(tok1) || scope.matches(0) || scope.matches(tok1+1) {
			t.Fatalf("first begin mismatch: tok1=%d scope=%+v", tok1, scope)
		}
		scope.cancel()
		if scope.isActive() || scope.matches(tok1) {
			t.Fatalf("cancel left scope active: tok1=%d scope=%+v", tok1, scope)
		}

		tok2 := scope.begin()
		if tok2 == 0 || tok2 == tok1 || !scope.isActive() || !scope.matches(tok2) || scope.matches(tok1) {
			t.Fatalf("re-entered scope reused or matched stale token: tok1=%d tok2=%d scope=%+v", tok1, tok2, scope)
		}
		scope.end(0)
		scope.end(tok1)
		if !scope.isActive() || !scope.matches(tok2) {
			t.Fatalf("stale end cleared active token: tok1=%d tok2=%d scope=%+v", tok1, tok2, scope)
		}
		scope.end(tok2)
		if scope.isActive() || scope.matches(tok2) {
			t.Fatalf("matching end left scope active: tok2=%d scope=%+v", tok2, scope)
		}
		scope.end(tok2)
		if scope.isActive() {
			t.Fatalf("duplicate end mutated inactive scope: %+v", scope)
		}

		// Re-entering begin without cancel supersedes the outer token without allowing stale end to clobber it.
		tokOuter := scope.begin()
		tokInner := scope.begin()
		if tokInner == tokOuter || scope.matches(tokOuter) || !scope.matches(tokInner) {
			t.Fatalf("nested begin token isolation failed: outer=%d inner=%d scope=%+v", tokOuter, tokInner, scope)
		}
		scope.end(tokOuter)
		if !scope.isActive() || !scope.matches(tokInner) {
			t.Fatalf("outer end cleared inner token: outer=%d inner=%d scope=%+v", tokOuter, tokInner, scope)
		}
		scope.end(tokInner)
		if scope.isActive() {
			t.Fatalf("inner end left scope active: %+v", scope)
		}

		// Deferred end unwinds cleanly on panic and never clears a superseding token.
		func() {
			defer func() { _ = recover() }()
			tokPanic := scope.begin()
			defer scope.end(tokPanic)
			panic("synthetic init abort")
		}()
		if scope.isActive() {
			t.Fatalf("panic defer left scope active: %+v", scope)
		}

		var tokSurvivor uint64
		func() {
			defer func() { _ = recover() }()
			tokStale := scope.begin()
			defer scope.end(tokStale)
			tokSurvivor = scope.begin()
			panic("synthetic nested abort")
		}()
		if !scope.isActive() || !scope.matches(tokSurvivor) {
			t.Fatalf("panic defer clobbered superseding token: survivor=%d scope=%+v", tokSurvivor, scope)
		}
		scope.end(tokSurvivor)
		if scope.isActive() {
			t.Fatalf("cleanup end left scope active: %+v", scope)
		}

		var empty win32SavedRestore
		if empty.hasPlacement() || empty.wasMaximized() {
			t.Fatalf("zero win32SavedRestore reported valid placement/maximized")
		}
		saved := win32SavedRestore{
			style:     wsOverlappedWindow | wsMaximize,
			placement: windowPlacement{length: uint32(unsafe.Sizeof(windowPlacement{}))},
		}
		if !saved.hasPlacement() || !saved.wasMaximized() {
			t.Fatalf("populated win32SavedRestore failed hasPlacement/wasMaximized")
		}
	})
}

func TestWin32PlacementCodecAndMixedDPIClamp(t *testing.T) {
	// Simulated non-client extents scaled with DPI (at 96 DPI: 16x39; at 192 DPI: 32x78).
	fakeOuterAtDPI := func(physW, physH int32, dpi uint32) rect {
		s := scaleForDPI(dpi)
		return rect{
			left:   -physical(8, s),
			top:    -physical(31, s),
			right:  physW + physical(8, s),
			bottom: physH + physical(8, s),
		}
	}

	t.Run("encode and decode round-trip with unknown trailing fields", func(t *testing.T) {
		orig := win32SavedPlacement{
			normal:  rect{left: -1800, top: 80, right: -1000, bottom: 680},
			device:  `\\.\DISPLAY2`,
			monitor: rect{left: -1920, top: 0, right: 0, bottom: 1080},
			dpi:     144,
		}
		enc := encodeWin32Placement(orig)
		if enc == "" {
			t.Fatal("encodeWin32Placement returned empty")
		}
		got, ok := decodeWin32Placement(enc)
		if !ok || got != orig {
			t.Fatalf("decodeWin32Placement(%q) = (%+v, %v), want (%+v, true)", enc, got, ok, orig)
		}
		got2, ok2 := decodeWin32Placement(enc + " future=42")
		if !ok2 || got2 != orig {
			t.Fatalf("unknown field decode = (%+v, %v), want (%+v, true)", got2, ok2, orig)
		}
	})

	t.Run("rejects foreign tags, invalid DPI and malformed fields", func(t *testing.T) {
		bad := []string{
			"",
			"darwin:v1 x=0 y=0 w=800 h=600 dx=0 dy=0 dw=1920 dh=1080",
			"x11:v1 x=0 y=0 w=800 h=600 fl=0 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=1",
			"win32:v2 l=0 t=0 r=800 b=600 mx=0 my=0 mw=1920 mh=1080 dpi=96",
			"win32:v1 l=100 t=0 r=100 b=600 mx=0 my=0 mw=1920 mh=1080 dpi=96",
			"win32:v1 l=0 t=200 r=800 b=100 mx=0 my=0 mw=1920 mh=1080 dpi=96",
			"win32:v1 l=0 t=0 r=800 b=600 mx=0 my=0 mw=0 mh=1080 dpi=96",
			"win32:v1 l=0 t=0 r=800 b=600 mx=0 my=0 mw=1920 mh=1080 dpi=0",
			"win32:v1 l=0 t=0 r=800 b=600 dev=***bad*** mx=0 my=0 mw=1920 mh=1080 dpi=96",
		}
		for _, s := range bad {
			if got, ok := decodeWin32Placement(s); ok {
				t.Errorf("decodeWin32Placement(%q) unexpectedly succeeded: %+v", s, got)
			}
		}
	})

	t.Run("workspace/screen coordinate conversion and mixed DPI multi-monitor clamp", func(t *testing.T) {
		primary96 := win32Display{
			device:  `\\.\DISPLAY1`,
			primary: true,
			bounds:  rect{0, 0, 1920, 1080},
			work:    rect{0, 40, 1920, 1040}, // top taskbar 40px at 100%
			dpi:     96,
		}
		secondary192 := win32Display{
			device: `\\.\DISPLAY2`,
			bounds: rect{1920, 0, 5760, 2160},  // 3840x2160 @ 200%
			work:   rect{1920, 80, 5760, 2160}, // top taskbar 80px at 200%
			dpi:    192,
		}
		displays := []win32Display{primary96, secondary192}

		// Window saved on DISPLAY1 at 100% DPI (screen top-left 100, 120 -> workspace 100, 80).
		monBounds := primary96.bounds
		monWork := primary96.work
		screenRect := rect{100, 120, 916, 759}
		wsRect := win32ScreenToWorkspace(screenRect, monBounds, monWork)
		if wsRect != (rect{100, 80, 916, 719}) {
			t.Fatalf("win32ScreenToWorkspace = %+v, want {100 80 916 719}", wsRect)
		}
		if back := win32WorkspaceToScreen(wsRect, monBounds, monWork); back != screenRect {
			t.Fatalf("win32WorkspaceToScreen = %+v, want %+v", back, screenRect)
		}

		// Same monitor changes DPI from 96 -> 192 (top taskbar grows to 80px):
		// logical size stays 800x600 (physical 1600x1200 + 32x78 frame) and relative offset scales 2x from work.top.
		savedAt96 := encodeWin32Placement(win32SavedPlacement{
			normal:  wsRect,
			device:  `\\.\DISPLAY1`,
			monitor: monBounds,
			dpi:     96,
		})
		primary192 := win32Display{
			device:  `\\.\DISPLAY1`,
			primary: true,
			bounds:  rect{0, 0, 3840, 2160},
			work:    rect{0, 80, 3840, 2160},
			dpi:     192,
		}
		planScaled := win32ResolveRestorePlacement(savedAt96, 800, 600, 300, 200, 0, 0,
			[]win32Display{primary192}, 96, fakeOuterAtDPI)
		if !planScaled.hasPosition || planScaled.targetDPI != 192 {
			t.Fatalf("DPI scale plan = %+v, want hasPosition=true targetDPI=192", planScaled)
		}
		// Original relative to work origin was (100, 80); at 2x -> (200, 160) + work.top(80) -> (200, 240).
		if planScaled.outerRect.left != 200 || planScaled.outerRect.top != 240 ||
			planScaled.outerRect.width() != 1600+32 || planScaled.outerRect.height() != 1200+78 {
			t.Fatalf("DPI scaled outerRect = %+v, want left=200 top=240 size=1632x1278", planScaled.outerRect)
		}

		// Saved on secondary 200% display, clamped when moved slightly past right/top edge.
		savedSec := encodeWin32Placement(win32SavedPlacement{
			normal:  rect{left: 5500, top: -40, right: 6332, bottom: 598},
			device:  `\\.\DISPLAY2`,
			monitor: secondary192.bounds,
			dpi:     192,
		})
		planSec := win32ResolveRestorePlacement(savedSec, 600, 400, 300, 200, 0, 0,
			displays, 96, fakeOuterAtDPI)
		if !planSec.hasPosition || planSec.targetDPI != 192 ||
			planSec.outerRect.right != secondary192.work.right || planSec.outerRect.top != secondary192.work.top {
			t.Fatalf("secondary clamp = %+v, want pinned to work top/right of DISPLAY2", planSec)
		}

		// Secondary display unplugged -> drops position, clamps oversized window to primary 96-DPI work area.
		planUnplugged := win32ResolveRestorePlacement(savedSec, 2200, 1300, 300, 200, 0, 0,
			[]win32Display{primary96}, 96, fakeOuterAtDPI)
		if planUnplugged.hasPosition || planUnplugged.targetDPI != 96 ||
			planUnplugged.clampedW != 1920-16 || planUnplugged.clampedH != 1000-39 {
			t.Fatalf("unplugged fallback = %+v, want hasPosition=false size=%vx%v",
				planUnplugged, 1920-16, 1000-39)
		}

		// Device name changed (e.g. DISPLAY2 -> DISPLAY3) falls back to monitor bounds match.
		savedRenamed := encodeWin32Placement(win32SavedPlacement{
			normal:  rect{left: 2100, top: 100, right: 2900, bottom: 700},
			device:  `\\.\DISPLAY_OLD`,
			monitor: secondary192.bounds,
			dpi:     192,
		})
		planRenamed := win32ResolveRestorePlacement(savedRenamed, 500, 400, 0, 0, 0, 0,
			displays, 96, fakeOuterAtDPI)
		if !planRenamed.hasPosition || planRenamed.outerRect.left != 2100 || planRenamed.outerRect.top != 180 {
			t.Fatalf("renamed display bounds fallback = %+v, want left=2100 top=180", planRenamed)
		}

		// Workspace rect display picker matches secondary monitor even with taskbar offset.
		if idx := win32BestDisplayIndexForWorkspaceRect(rect{left: 2200, top: 100, right: 2800, bottom: 500}, displays); idx != 1 {
			t.Fatalf("win32BestDisplayIndexForWorkspaceRect = %d, want 1", idx)
		}

		// Overflow protection rejects int32 wrapped bounds/normal rects on decode.
		for _, overflowPayload := range []string{
			"win32:v1 l=-2147483648 t=0 r=100 b=300 mx=0 my=0 mw=1920 mh=1080 dpi=96",
			"win32:v1 l=10 t=20 r=410 b=320 mx=2147483600 my=0 mw=200 mh=1080 dpi=96",
		} {
			if _, ok := decodeWin32Placement(overflowPayload); ok {
				t.Errorf("decodeWin32Placement accepted overflow payload %q", overflowPayload)
			}
		}

		// Wrapped multi-row menu re-measurement shrinks content height inside target work area.
		tinyWork := rect{left: 1920, top: 80, right: 2720, bottom: 880} // 800x800 work
		// Suppose 500x760 content grew an extra 24px menu wrap row -> outer 516x840 > work height 800.
		newW, newH, shrunk, fits := win32FitMeasuredToWorkArea(250, 380, 516, 840, tinyWork, 2)
		if !shrunk || !fits || newW != 250 || newH >= 380 || physical(newH, 2)+80 > tinyWork.height() {
			t.Fatalf("win32FitMeasuredToWorkArea wrapped menu = (%v,%v, shrunk=%v, fits=%v)", newW, newH, shrunk, fits)
		}

		// Left-taskbar cross-edge maximize/fullscreen retains captured secondary monitor even after unplug.
		leftTaskbarDisplays := []win32Display{
			{device: `\\.\DISPLAY1`, primary: true, bounds: rect{0, 0, 1920, 1080}, work: rect{100, 0, 1920, 1080}, dpi: 96},
			{device: `\\.\DISPLAY2`, primary: false, bounds: rect{1920, 0, 3840, 1080}, work: rect{1920, 0, 3840, 1080}, dpi: 192},
		}
		edgeNorm := rect{left: 1860, top: 40, right: 2460, bottom: 540} // inside DISPLAY2 work, overlaps DISPLAY1 in raw workspace coords
		prevLeftSec := encodeWin32Placement(win32SavedPlacement{
			normal:  edgeNorm,
			device:  `\\.\DISPLAY2`,
			monitor: leftTaskbarDisplays[1].bounds,
			dpi:     192,
		})
		gotNonNormal, ok := win32ResolveRefreshDisplay(edgeNorm, false, prevLeftSec, "", rect{}, leftTaskbarDisplays[:1])
		if !ok || gotNonNormal.device != `\\.\DISPLAY2` || gotNonNormal.dpi != 192 {
			t.Fatalf("non-normal left-taskbar cross-edge unplugged = (%+v, %v), want DISPLAY2 @192", gotNonNormal, ok)
		}

		// physical() sanitizes NaN / -Inf / +Inf / huge values below int32 overflow.
		if got := physical(float32(math.NaN()), 2); got != 1 {
			t.Fatalf("physical(NaN) = %d, want 1", got)
		}
		if got := physical(float32(math.Inf(-1)), 2); got != 1 {
			t.Fatalf("physical(-Inf) = %d, want 1", got)
		}
		if got := physical(float32(math.Inf(1)), 2); got != 1<<24 {
			t.Fatalf("physical(+Inf) = %d, want %d", got, 1<<24)
		}
		if got := physical(1e9, 2); got != 1<<24 {
			t.Fatalf("physical(1e9) = %d, want %d", got, 1<<24)
		}

		// int64 protection on workspace/screen shift & ClampOriginToWorkArea under int32 extremes.
		extMon := rect{left: math.MinInt32 + 100, top: 0, right: math.MinInt32 + 2000, bottom: 1080}
		extWork := rect{left: math.MinInt32 + 180, top: 40, right: math.MinInt32 + 2000, bottom: 1080}
		extWS := win32ScreenToWorkspace(rect{left: math.MinInt32 + 200, top: 80, right: math.MinInt32 + 800, bottom: 580}, extMon, extWork)
		if back := win32WorkspaceToScreen(extWS, extMon, extWork); back.left != math.MinInt32+200 || back.top != 80 {
			t.Fatalf("extreme int32 workspace round-trip wrapped: %+v", back)
		}
		ox, oy := win32ClampOriginToWorkArea(math.MaxInt32-10, 100, 800, 600, rect{left: 0, top: 0, right: 1920, bottom: 1080})
		if ox != 1920-800 || oy != 100 {
			t.Fatalf("win32ClampOriginToWorkArea extreme ox = (%d,%d), want (1120,100)", ox, oy)
		}

		// < 1px client area drops fitsWork and hasPosition.
		if _, _, _, fits0 := win32FitMeasuredToWorkArea(200, 200, 216, 280, rect{left: 0, top: 0, right: 16, bottom: 500}, 1); fits0 {
			t.Fatal("win32FitMeasuredToWorkArea expected fitsWork=false when work.width == extraW (0px client)")
		}
		zeroClientDisp := []win32Display{{device: `\\.\DISPLAY1`, primary: true, bounds: rect{0, 0, 16, 40}, work: rect{0, 0, 16, 40}, dpi: 96}}
		zeroPlan := win32ResolveRestorePlacement(savedAt96, 200, 200, 0, 0, 0, 0, zeroClientDisp, 96, fakeOuterAtDPI)
		if zeroPlan.hasPosition {
			t.Fatalf("<1px client plan kept hasPosition=true: %+v", zeroPlan)
		}

		// 66-B hidden creation pre-clamp baseline: larger display does not un-truncate, smaller shrinks further.
		smallW := []win32Display{{device: `\\.\DISPLAY1`, primary: true, bounds: rect{0, 0, 900, 600}, work: rect{0, 0, 900, 600}, dpi: 96}}
		hidCreate := win32ResolveRestorePlacement("", 1400, 1000, 200, 150, 0, 0, smallW, 96, fakeOuterAtDPI)
		if hidCreate.clampedW != 900-16 || hidCreate.clampedH != 600-39 {
			t.Fatalf("66-B hidden created = %vx%v, want %vx%v", hidCreate.clampedW, hidCreate.clampedH, 900-16, 600-39)
		}
		hidGrow := win32ResolveRestorePlacement(savedAt96, hidCreate.clampedW, hidCreate.clampedH, 200, 150, 0, 0, []win32Display{primary192}, 96, fakeOuterAtDPI)
		if hidGrow.clampedW != hidCreate.clampedW || hidGrow.clampedH != hidCreate.clampedH {
			t.Fatalf("66-B grown screen un-truncated = %+v, want %vx%v", hidGrow, hidCreate.clampedW, hidCreate.clampedH)
		}
		tinyW := []win32Display{{device: `\\.\DISPLAY1`, primary: true, bounds: rect{0, 0, 700, 500}, work: rect{0, 0, 700, 500}, dpi: 96}}
		hidShrink := win32ResolveRestorePlacement(savedAt96, hidCreate.clampedW, hidCreate.clampedH, 200, 150, 0, 0, tinyW, 96, fakeOuterAtDPI)
		if hidShrink.clampedW != 700-16 || hidShrink.clampedH != 500-39 {
			t.Fatalf("66-B smaller screen = %+v, want %vx%v", hidShrink, 700-16, 500-39)
		}

		// Width clamp causing menu wrapping re-samples outer insets at clamped width and shrinks clampedH.
		menuWrapOuter := func(physW, physH int32, dpi uint32) rect {
			s := scaleForDPI(dpi)
			extraBottom := physical(8, s)
			if physW <= 1000 {
				extraBottom += physical(60, s) // multi-row menu wrap once clamped narrower
			}
			return rect{
				left:   -physical(8, s),
				top:    -physical(31, s),
				right:  physW + physical(8, s),
				bottom: physH + extraBottom,
			}
		}
		wrapWork := []win32Display{{device: `\\.\DISPLAY1`, primary: true, bounds: rect{0, 0, 900, 700}, work: rect{0, 0, 900, 700}, dpi: 96}}
		wrapPlan := win32ResolveRestorePlacement("", 1400, 700, 200, 150, 0, 0, wrapWork, 96, menuWrapOuter)
		if wrapPlan.clampedW != 900-16 || wrapPlan.clampedH != 700-(31+8+60) {
			t.Fatalf("menu-wrap secondary re-sample = %+v, want %vx%v", wrapPlan, 900-16, 700-(31+8+60))
		}

		// Cross-DPI hidden baseline (P1-3 boundary): when targetDPI != fallbackDPI while HWND remains hidden
		// on the primary monitor, AdjustWindowRectExForDpi evaluates single-row non-client insets at targetDPI
		// without mixing DPI coordinates; native multi-row menu wrapping re-clamps after first Activate moves HWND.
		hidCrossDPI := win32ResolveRestorePlacement(savedSec, 1400, 1000, 200, 150, 0, 0, displays, 96, fakeOuterAtDPI)
		if hidCrossDPI.targetDPI != 192 || hidCrossDPI.clampedW != 1400 || hidCrossDPI.clampedH != 1000 {
			t.Fatalf("cross-DPI hidden plan = %+v, want targetDPI=192 and unclipped 1400x1000", hidCrossDPI)
		}
		smallCrossDPI := []win32Display{{
			device:  `\\.\DISPLAY2`,
			primary: true,
			bounds:  rect{0, 0, 1600, 1000},
			work:    rect{0, 0, 1600, 1000},
			dpi:     192,
		}}
		// Work area 1600x1000 @200% DPI (scale 2): fakeOuterAtDPI adds 32x78 outer frame -> 1568x922 physical -> 784x461 logical.
		hidCrossSmall := win32ResolveRestorePlacement(savedSec, 1200, 900, 200, 150, 0, 0, smallCrossDPI, 96, fakeOuterAtDPI)
		if hidCrossSmall.targetDPI != 192 || hidCrossSmall.clampedW != 784 || hidCrossSmall.clampedH != 461 {
			t.Fatalf("cross-DPI clamped hidden plan = %+v, want targetDPI=192 size=784x461", hidCrossSmall)
		}
	})
}
