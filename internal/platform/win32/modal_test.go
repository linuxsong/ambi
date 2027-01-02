package win32

import (
	"math"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWin32WindowStylesAndTitleBarControls(t *testing.T) {
	cases := []struct {
		name         string
		kind         platform.WindowKind
		resizable    bool
		wantMinBox   bool
		wantMaxBox   bool
		wantThick    bool
		wantToolEx   bool
		wantControls []platform.WindowControl
	}{
		{
			name:         "regular resizable",
			kind:         platform.WindowKindRegular,
			resizable:    true,
			wantMinBox:   true,
			wantMaxBox:   true,
			wantThick:    true,
			wantControls: []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose},
		},
		{
			name:         "regular fixed",
			kind:         platform.WindowKindRegular,
			resizable:    false,
			wantMinBox:   true,
			wantControls: []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlClose},
		},
		{
			name:         "dialog resizable",
			kind:         platform.WindowKindDialog,
			resizable:    true,
			wantThick:    true,
			wantControls: []platform.WindowControl{platform.WindowControlClose},
		},
		{
			name:         "dialog fixed",
			kind:         platform.WindowKindDialog,
			resizable:    false,
			wantControls: []platform.WindowControl{platform.WindowControlClose},
		},
		{
			name:         "utility resizable",
			kind:         platform.WindowKindUtility,
			resizable:    true,
			wantThick:    true,
			wantToolEx:   true,
			wantControls: []platform.WindowControl{platform.WindowControlClose},
		},
		{
			name:         "utility fixed",
			kind:         platform.WindowKindUtility,
			resizable:    false,
			wantToolEx:   true,
			wantControls: []platform.WindowControl{platform.WindowControlClose},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			style, exStyle := win32WindowStyles(tc.kind, tc.resizable)
			if got := style&wsMinimizeBox != 0; got != tc.wantMinBox {
				t.Errorf("wsMinimizeBox = %v, want %v (style=%#x)", got, tc.wantMinBox, style)
			}
			if got := style&wsMaximizeBox != 0; got != tc.wantMaxBox {
				t.Errorf("wsMaximizeBox = %v, want %v (style=%#x)", got, tc.wantMaxBox, style)
			}
			if got := style&wsThickFrame != 0; got != tc.wantThick {
				t.Errorf("wsThickFrame = %v, want %v (style=%#x)", got, tc.wantThick, style)
			}
			if got := exStyle&wsExToolWindow != 0; got != tc.wantToolEx {
				t.Errorf("wsExToolWindow = %v, want %v (exStyle=%#x)", got, tc.wantToolEx, exStyle)
			}
			controls := win32TitleBarControlsForStyle(style)
			if !slices.Equal(controls, tc.wantControls) {
				t.Errorf("controls = %v, want %v", controls, tc.wantControls)
			}
		})
	}
}

func TestWin32CenterRectOverParent(t *testing.T) {
	work := rect{0, 0, 1920, 1040}

	t.Run("centers directly inside parent anchor", func(t *testing.T) {
		anchor := rect{400, 200, 1200, 800}
		got := win32CenterRectOverParent(400, 200, anchor, true, work)
		want := rect{600, 400, 1000, 600}
		if got != want {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("clamps centered rect into work area when parent overhangs", func(t *testing.T) {
		anchor := rect{-200, -100, 200, 300}
		got := win32CenterRectOverParent(500, 400, anchor, true, work)
		want := rect{0, 0, 500, 400}
		if got != want {
			t.Fatalf("top-left clamp = %+v, want %+v", got, want)
		}

		anchorBR := rect{1700, 850, 2300, 1300}
		gotBR := win32CenterRectOverParent(500, 400, anchorBR, true, work)
		wantBR := rect{1420, 640, 1920, 1040}
		if gotBR != wantBR {
			t.Fatalf("bottom-right clamp = %+v, want %+v", gotBR, wantBR)
		}
	})

	t.Run("oversized child keeps top-left inside work area", func(t *testing.T) {
		anchor := rect{400, 200, 1200, 800}
		got := win32CenterRectOverParent(2400, 1400, anchor, true, work)
		want := rect{0, 0, 2400, 1400}
		if got != want {
			t.Fatalf("oversized = %+v, want %+v", got, want)
		}
	})

	t.Run("falls back to work area without valid anchor", func(t *testing.T) {
		got := win32CenterRectOverParent(400, 200, rect{}, false, work)
		want := rect{760, 420, 1160, 620}
		if got != want {
			t.Fatalf("work fallback = %+v, want %+v", got, want)
		}
		gotEmpty := win32CenterRectOverParent(400, 200, rect{100, 100, 100, 100}, true, work)
		if gotEmpty != want {
			t.Fatalf("empty anchor fallback = %+v, want %+v", gotEmpty, want)
		}
	})

	t.Run("overflow safe with extreme anchor bounds", func(t *testing.T) {
		extremeWork := rect{math.MaxInt32 - 1000, math.MaxInt32 - 1000, math.MaxInt32, math.MaxInt32}
		anchor := rect{math.MaxInt32 - 600, math.MaxInt32 - 600, math.MaxInt32 - 100, math.MaxInt32 - 100}
		got := win32CenterRectOverParent(200, 200, anchor, true, extremeWork)
		if got.left < extremeWork.left || got.top < extremeWork.top || got.right > extremeWork.right || got.bottom > extremeWork.bottom {
			t.Fatalf("extreme work clamping out of bounds: %+v not in %+v", got, extremeWork)
		}
	})
}

func TestWin32ResolveParentCenteredPlan(t *testing.T) {
	secondary := win32Display{
		device: `\\.\DISPLAY2`,
		bounds: rect{2000, 0, 3920, 1080},
		work:   rect{2000, 0, 3920, 1040},
		dpi:    144, // 150%
	}
	outerAtDPI := func(physW, physH int32, dpi uint32) rect {
		scale := int32(dpi / 96)
		if dpi == 144 {
			return rect{-12, -48, physW + 12, physH + 12} // 24x60 total NC chrome
		}
		return rect{-8 * scale, -32 * scale, physW + 8*scale, physH + 8*scale}
	}

	t.Run("pre-scales and centers on parent monitor DPI", func(t *testing.T) {
		anchor := rect{2400, 200, 3400, 800}
		plan := win32ResolveParentCenteredPlan(400, 200, 0, 0, 0, 0, secondary, anchor, true, 96, outerAtDPI)
		if !plan.hasPosition || plan.targetDPI != 144 {
			t.Fatalf("plan = %+v, want hasPosition=true and targetDPI=144", plan)
		}
		// 400x200 at 144 DPI = 600x300 physical client + 24x60 frame = 624x360 outer.
		if plan.outerRect.width() != 624 || plan.outerRect.height() != 360 {
			t.Fatalf("outer size = %dx%d, want 624x360", plan.outerRect.width(), plan.outerRect.height())
		}
		want := rect{2588, 320, 3212, 680}
		if plan.outerRect != want {
			t.Fatalf("outerRect = %+v, want %+v", plan.outerRect, want)
		}
	})

	t.Run("shrinks oversized dialog to fit target monitor work area", func(t *testing.T) {
		anchor := rect{2400, 200, 3400, 800}
		plan := win32ResolveParentCenteredPlan(2000, 1000, 0, 0, 0, 0, secondary, anchor, true, 96, outerAtDPI)
		if plan.outerRect.width() > secondary.work.width() || plan.outerRect.height() > secondary.work.height() {
			t.Fatalf("outerRect %+v exceeds work %+v", plan.outerRect, secondary.work)
		}
		if plan.outerRect.left < secondary.work.left || plan.outerRect.top < secondary.work.top {
			t.Fatalf("outerRect %+v starts before work %+v", plan.outerRect, secondary.work)
		}
	})

	t.Run("falls back cleanly when display DPI is zero", func(t *testing.T) {
		zeroDPI := win32Display{bounds: rect{0, 0, 1280, 720}, work: rect{0, 0, 1280, 680}, dpi: 0}
		plan := win32ResolveParentCenteredPlan(300, 200, 0, 0, 0, 0, zeroDPI, rect{}, false, 120, nil)
		if plan.targetDPI != 120 {
			t.Fatalf("targetDPI = %d, want fallback 120", plan.targetDPI)
		}
		plan96 := win32ResolveParentCenteredPlan(300, 200, 0, 0, 0, 0, zeroDPI, rect{}, false, 0, nil)
		if plan96.targetDPI != 96 {
			t.Fatalf("targetDPI = %d, want default 96", plan96.targetDPI)
		}
	})

	t.Run("clamps content size to min and max limits", func(t *testing.T) {
		anchor := rect{2400, 200, 3400, 800}
		plan := win32ResolveParentCenteredPlan(100, 900, 240, 160, 500, 400, secondary, anchor, true, 96, outerAtDPI)
		if plan.clampedW != 240 || plan.clampedH != 400 {
			t.Fatalf("clamped = %vx%v, want 240x400", plan.clampedW, plan.clampedH)
		}
	})
}

func TestWin32ParentPlacementTarget(t *testing.T) {
	displays := []win32Display{
		{
			device:  `\\.\DISPLAY1`,
			primary: true,
			bounds:  rect{0, 0, 1920, 1080},
			work:    rect{0, 0, 1920, 1040},
			dpi:     96,
		},
		{
			device: `\\.\DISPLAY2`,
			bounds: rect{1920, 0, 3840, 1080},
			work:   rect{1920, 40, 3840, 1080},
			dpi:    144,
		},
	}

	t.Run("resolves secondary monitor and converts workspace rect to screen coords", func(t *testing.T) {
		// Workspace coordinates shift by -(work.top - bounds.top) = -40 on DISPLAY2.
		wsPos := rect{2100, 100, 2900, 600}
		mon, anchor, ok := win32ParentPlacementTarget(wsPos, displays, 96)
		if !ok {
			t.Fatal("win32ParentPlacementTarget returned ok=false")
		}
		if mon.device != `\\.\DISPLAY2` || mon.dpi != 144 {
			t.Fatalf("mon = %+v, want DISPLAY2 at 144 DPI", mon)
		}
		wantAnchor := rect{2100, 140, 2900, 640}
		if anchor != wantAnchor {
			t.Fatalf("anchor = %+v, want %+v", anchor, wantAnchor)
		}
	})

	t.Run("rejects empty rect or empty displays and falls back zero DPI", func(t *testing.T) {
		if _, _, ok := win32ParentPlacementTarget(rect{10, 10, 10, 20}, displays, 96); ok {
			t.Fatal("empty rect unexpectedly succeeded")
		}
		if _, _, ok := win32ParentPlacementTarget(rect{0, 0, 400, 300}, nil, 96); ok {
			t.Fatal("empty displays unexpectedly succeeded")
		}
		zeroDPI := []win32Display{{device: `\\.\DISPLAY1`, primary: true, bounds: rect{0, 0, 1280, 720}, work: rect{0, 0, 1280, 680}}}
		mon, _, ok := win32ParentPlacementTarget(rect{100, 100, 500, 400}, zeroDPI, 120)
		if !ok || mon.dpi != 120 {
			t.Fatalf("fallback DPI = (%+v, %v), want 120", mon, ok)
		}
		mon96, _, ok := win32ParentPlacementTarget(rect{100, 100, 500, 400}, zeroDPI, 0)
		if !ok || mon96.dpi != 96 {
			t.Fatalf("default DPI = (%+v, %v), want 96", mon96, ok)
		}
	})
}

func win32CursorLParam(hit int16, msg uint32) uintptr {
	return uintptr(msg)<<16 | uintptr(uint16(hit))
}

func TestWin32ShouldBounceModalCursor(t *testing.T) {
	cases := []struct {
		name              string
		modalBlocked      bool
		ownedDialogActive bool
		lParam            uintptr
		want              bool
	}{
		{"blocked client left down", true, false, win32CursorLParam(htError, wmLButtonDown), true},
		{"blocked non-client left down", true, false, win32CursorLParam(htError, wmNCLButtonDown), true},
		{"blocked non-client left double click", true, false, win32CursorLParam(htError, wmNCLButtonDblClk), true},
		{"not modal blocked", false, false, win32CursorLParam(htError, wmLButtonDown), false},
		{"native file dialog active on branch", true, true, win32CursorLParam(htError, wmLButtonDown), false},
		{"native file dialog suppresses nc double click", true, true, win32CursorLParam(htError, wmNCLButtonDblClk), false},
		{"hit client instead of error", true, false, win32CursorLParam(1, wmLButtonDown), false},
		{"mouse move on disabled window", true, false, win32CursorLParam(htError, 0x0200), false},
		{"right button down ignored", true, false, win32CursorLParam(htError, 0x0204), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := win32ShouldBounceModalCursor(tc.modalBlocked, tc.ownedDialogActive, tc.lParam); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestWin32ShouldApplyDeferredInitialState(t *testing.T) {
	cases := []struct {
		name         string
		phase        win32GeometryPhase
		isForeground bool
		canMax       bool
		iconic       bool
		inSizeMove   bool
		want         bool
	}{
		{"fullscreen_iconic", win32PhasePendingFullScreen, true, true, true, false, false},
		{"maximized_iconic", win32PhasePendingMaximized, true, true, true, false, false},
		{"fullscreen_background", win32PhasePendingFullScreen, false, false, false, true, true},
		{"fullscreen_foreground", win32PhasePendingFullScreen, true, true, false, false, true},
		{"maximized_foreground_ready", win32PhasePendingMaximized, true, true, false, false, true},
		{"maximized_background_blocked", win32PhasePendingMaximized, false, true, false, false, false},
		{"maximized_cannot_max", win32PhasePendingMaximized, true, false, false, false, false},
		{"maximized_in_size_move", win32PhasePendingMaximized, true, true, false, true, false},
		{"idle_phase", win32PhaseIdle, true, true, false, false, false},
		{"fullscreen_active_phase", win32PhaseFullScreen, true, true, false, false, false},
		{"initializing_phase", win32PhaseInitializing, true, true, false, false, false},
		{"initializing_pending_max_phase", win32PhaseInitializingPendingMaximized, true, true, false, false, false},
		{"initializing_pending_fs_phase", win32PhaseInitializingPendingFullScreen, true, true, false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := win32ShouldApplyDeferredInitialState(tc.phase, tc.isForeground, tc.canMax, tc.iconic, tc.inSizeMove); got != tc.want {
				t.Fatalf("win32ShouldApplyDeferredInitialState(%v, fg=%v, canMax=%v, iconic=%v, inSizeMove=%v) = %v, want %v",
					tc.phase, tc.isForeground, tc.canMax, tc.iconic, tc.inSizeMove, got, tc.want)
			}
		})
	}
}

func TestWin32FirstShowAndPendingCancelStates(t *testing.T) {
	// isInitializing and suppressingCallbacks cover all three initializing variants.
	for _, p := range []win32GeometryPhase{
		win32PhaseInitializing,
		win32PhaseInitializingPendingMaximized,
		win32PhaseInitializingPendingFullScreen,
	} {
		if !p.isInitializing() || !p.suppressingCallbacks() {
			t.Fatalf("state %v must report isInitializing=true and suppressingCallbacks=true", p)
		}
	}
	if win32PhaseIdle.isInitializing() || win32PhasePendingMaximized.isInitializing() || win32PhaseFullScreen.isInitializing() {
		t.Fatal("non-initializing state unexpectedly reported isInitializing=true")
	}

	// Begin/restore round-trips with and without callback cancellation/override.
	beginCases := []struct {
		prev, want win32GeometryPhase
	}{
		{win32PhaseFullScreen, win32PhaseFullScreen},
		{win32PhasePendingMaximized, win32PhaseInitializingPendingMaximized},
		{win32PhasePendingFullScreen, win32PhaseInitializingPendingFullScreen},
		{win32PhaseIdle, win32PhaseInitializing},
		{win32PhasePendingReenterFullScreen, win32PhaseInitializing},
	}
	for _, tc := range beginCases {
		if got := win32BeginFirstShowPhase(tc.prev); got != tc.want {
			t.Fatalf("win32BeginFirstShowPhase(%v) = %v, want %v", tc.prev, got, tc.want)
		}
	}

	restoreCases := []struct {
		name            string
		cur, prev, want win32GeometryPhase
	}{
		{"keep_pending_max", win32PhaseInitializingPendingMaximized, win32PhasePendingMaximized, win32PhasePendingMaximized},
		{"keep_pending_fs", win32PhaseInitializingPendingFullScreen, win32PhasePendingFullScreen, win32PhasePendingFullScreen},
		{"canceled_pending_max", win32PhaseInitializing, win32PhasePendingMaximized, win32PhaseIdle},
		{"canceled_pending_fs", win32PhaseInitializing, win32PhasePendingFullScreen, win32PhaseIdle},
		{"unchanged_idle", win32PhaseInitializing, win32PhaseIdle, win32PhaseIdle},
		{"unchanged_pending_reenter", win32PhaseInitializing, win32PhasePendingReenterFullScreen, win32PhasePendingReenterFullScreen},
		{"entered_fullscreen_during_show", win32PhaseFullScreen, win32PhasePendingMaximized, win32PhaseFullScreen},
	}
	for _, tc := range restoreCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := win32RestoreFirstShowPhase(tc.cur, tc.prev); got != tc.want {
				t.Fatalf("win32RestoreFirstShowPhase(%v, %v) = %v, want %v", tc.cur, tc.prev, got, tc.want)
			}
		})
	}

	// Pure pending cancel transitions for SetMaximized(false), SetMaximized(true), SetFullScreen(false).
	if got := win32CancelPendingOnUnmaximize(win32PhasePendingMaximized); got != win32PhaseIdle {
		t.Fatalf("unmaximize PendingMaximized = %v, want Idle", got)
	}
	if got := win32CancelPendingOnUnmaximize(win32PhasePendingReenterFullScreen); got != win32PhaseIdle {
		t.Fatalf("unmaximize PendingReenterFullScreen = %v, want Idle", got)
	}
	if got := win32CancelPendingOnUnmaximize(win32PhaseInitializingPendingMaximized); got != win32PhaseInitializing {
		t.Fatalf("unmaximize InitializingPendingMaximized = %v, want Initializing", got)
	}
	if got := win32CancelPendingOnUnmaximize(win32PhasePendingFullScreen); got != win32PhasePendingFullScreen {
		t.Fatalf("unmaximize must preserve PendingFullScreen, got %v", got)
	}

	for _, p := range []win32GeometryPhase{win32PhasePendingReenterFullScreen, win32PhasePendingMaximized, win32PhasePendingFullScreen} {
		if got := win32CancelPendingOnMaximize(p); got != win32PhaseIdle {
			t.Fatalf("maximize %v = %v, want Idle", p, got)
		}
	}
	for _, p := range []win32GeometryPhase{win32PhaseInitializingPendingMaximized, win32PhaseInitializingPendingFullScreen} {
		if got := win32CancelPendingOnMaximize(p); got != win32PhaseInitializing {
			t.Fatalf("maximize %v = %v, want Initializing", p, got)
		}
	}
	if got := win32CancelPendingOnMaximize(win32PhaseFullScreen); got != win32PhaseFullScreen {
		t.Fatalf("maximize FullScreen = %v, want FullScreen", got)
	}

	if next, ok := win32CancelPendingOnExitFullScreen(win32PhaseExitingReenterFullScreen); !ok || next != win32PhaseExitingFullScreen {
		t.Fatalf("exitFS ExitingReenterFullScreen = (%v, %v), want (ExitingFullScreen, true)", next, ok)
	}
	if next, ok := win32CancelPendingOnExitFullScreen(win32PhasePendingFullScreen); !ok || next != win32PhaseIdle {
		t.Fatalf("exitFS PendingFullScreen = (%v, %v), want (Idle, true)", next, ok)
	}
	if next, ok := win32CancelPendingOnExitFullScreen(win32PhasePendingReenterFullScreen); !ok || next != win32PhaseIdle {
		t.Fatalf("exitFS PendingReenterFullScreen = (%v, %v), want (Idle, true)", next, ok)
	}
	if next, ok := win32CancelPendingOnExitFullScreen(win32PhaseInitializingPendingFullScreen); !ok || next != win32PhaseInitializing {
		t.Fatalf("exitFS InitializingPendingFullScreen = (%v, %v), want (Initializing, true)", next, ok)
	}
	if next, ok := win32CancelPendingOnExitFullScreen(win32PhaseFullScreen); ok || next != win32PhaseFullScreen {
		t.Fatalf("exitFS FullScreen = (%v, %v), want (FullScreen, false)", next, ok)
	}
}

func TestWin32PointerPopNextTerminalEventResumeAndZeroAlloc(t *testing.T) {
	// Verify cancelMods + cancelModsValid fit strictly inside the existing padding hole
	// after touchPrimaryActive (+0 B on both 32-bit and 64-bit).
	gap := unsafe.Offsetof(win32PointerState{}.touchClicks) - unsafe.Offsetof(win32PointerState{}.touchPrimaryActive)
	if want := unsafe.Alignof(clickCounter{}); gap != want {
		t.Fatalf("win32PointerState padding hole broken: gap=%d, want %d (+0 B)", gap, want)
	}

	var s win32PointerState
	s.touchPrimaryActive = true
	s.entries = []win32PointerEntry{
		{osID: 1, pointerID: 11, typ: platform.PointerTouch, primary: true, inContact: true, buttons: platform.PointerButtonsPrimary},
		{osID: 2, pointerID: 12, typ: platform.PointerTouch, primary: false, inContact: true, buttons: platform.PointerButtonsPrimary},
		{osID: 3, pointerID: 13, typ: platform.PointerPen, primary: true, inContact: false},
	}

	// Step 1: pop first contact's Cancel; freezes ModShift snapshot while leaving entry[0] queued for Leave.
	ev1, ok := s.popNextTerminalEvent(platform.ModShift)
	if !ok || ev1.PointerID != 11 || ev1.Phase != platform.PointerCancel || ev1.Mods != platform.ModShift {
		t.Fatalf("step 1 = (%+v, %v), want pointer 11 Cancel with ModShift", ev1, ok)
	}
	if len(s.entries) != 3 || s.entries[0].isContact() || !s.touchPrimaryActive || !s.cancelModsValid || s.cancelMods != platform.ModShift {
		t.Fatalf("state after step 1 mismatch: len=%d contact0=%v touchPrimary=%v modsValid=%v mods=%v",
			len(s.entries), s.entries[0].isContact(), s.touchPrimaryActive, s.cancelModsValid, s.cancelMods)
	}

	// Step 2 (simulating retry after panic while OS modifiers changed to ModAlt|ModCtrl):
	// emits Leave for pointer 11 keeping frozen ModShift snapshot, never re-emits Cancel.
	ev2, ok := s.popNextTerminalEvent(platform.ModAlt | platform.ModCtrl)
	if !ok || ev2.PointerID != 11 || ev2.Phase != platform.PointerLeave || ev2.Mods != platform.ModShift {
		t.Fatalf("step 2 = (%+v, %v), want pointer 11 Leave with frozen ModShift", ev2, ok)
	}
	// Step 3: Cancel for pointer 12 keeps frozen ModShift and clears touchPrimaryActive.
	ev3, ok := s.popNextTerminalEvent(platform.ModCtrl)
	if !ok || ev3.PointerID != 12 || ev3.Phase != platform.PointerCancel || ev3.Mods != platform.ModShift || s.touchPrimaryActive {
		t.Fatalf("step 3 = (%+v, %v, touchPrimary=%v), want pointer 12 Cancel(ModShift) and touchPrimary=false",
			ev3, ok, s.touchPrimaryActive)
	}
	// Step 4: Leave for pointer 12 keeps frozen ModShift.
	ev4, ok := s.popNextTerminalEvent(0)
	if !ok || ev4.PointerID != 12 || ev4.Phase != platform.PointerLeave || ev4.Mods != platform.ModShift {
		t.Fatalf("step 4 = (%+v, %v), want pointer 12 Leave(ModShift)", ev4, ok)
	}
	// Step 5: Hovering pen emits Leave with frozen ModShift and clears cancelModsValid on last entry removal.
	ev5, ok := s.popNextTerminalEvent(0)
	if !ok || ev5.PointerID != 13 || ev5.Phase != platform.PointerLeave || ev5.Mods != platform.ModShift || s.cancelModsValid {
		t.Fatalf("step 5 = (%+v, %v, modsValid=%v), want pointer 13 Leave(ModShift) and modsValid=false",
			ev5, ok, s.cancelModsValid)
	}
	// Step 6: Empty returns false and keeps cancelModsValid cleared.
	if _, ok := s.popNextTerminalEvent(platform.ModAlt); ok || len(s.entries) != 0 || s.cancelModsValid {
		t.Fatalf("step 6 expected empty state: ok=%v len=%d modsValid=%v", ok, len(s.entries), s.cancelModsValid)
	}

	// Next independent cancel batch captures fresh modifier snapshot (ModAlt).
	s.entries = []win32PointerEntry{{osID: 4, pointerID: 14, typ: platform.PointerPen, primary: true, inContact: false}}
	evFresh, ok := s.popNextTerminalEvent(platform.ModAlt)
	if !ok || evFresh.PointerID != 14 || evFresh.Phase != platform.PointerLeave || evFresh.Mods != platform.ModAlt || s.cancelModsValid {
		t.Fatalf("fresh batch = (%+v, %v, modsValid=%v), want pointer 14 Leave(ModAlt) and modsValid=false",
			evFresh, ok, s.cancelModsValid)
	}

	// Zero-allocation invariant for popNextTerminalEvent.
	s.entries = make([]win32PointerEntry, 0, 2)
	allocs := testing.AllocsPerRun(20, func() {
		s.entries = append(s.entries[:0],
			win32PointerEntry{osID: 1, pointerID: 1, typ: platform.PointerTouch, primary: true, inContact: true},
		)
		s.touchPrimaryActive = true
		for {
			if _, ok := s.popNextTerminalEvent(0); !ok {
				break
			}
		}
	})
	if allocs != 0 {
		t.Fatalf("popNextTerminalEvent allocated %v times, want 0", allocs)
	}
}

func TestWin32NonActivatingShowCmdRecoverAndPendingLeave(t *testing.T) {
	if got := win32NonActivatingShowCmd(false); got != swShowNoActivate {
		t.Fatalf("win32NonActivatingShowCmd(false) = %d, want %d (SW_SHOWNOACTIVATE)", got, swShowNoActivate)
	}
	if got := win32NonActivatingShowCmd(true); got != swShowMinNoActive {
		t.Fatalf("win32NonActivatingShowCmd(true) = %d, want %d (SW_SHOWMINNOACTIVE)", got, swShowMinNoActive)
	}

	// win32CallRecover / win32MergePanic cover nil, normal, and panic preservation.
	if got := win32CallRecover(nil); got != nil {
		t.Fatalf("win32CallRecover(nil) = %v, want nil", got)
	}
	if got := win32CallRecover(func() {}); got != nil {
		t.Fatalf("win32CallRecover(noop) = %v, want nil", got)
	}
	if got := win32CallRecover(func() { panic("boom_first") }); got != "boom_first" {
		t.Fatalf("win32CallRecover(panic) = %v, want boom_first", got)
	}
	if got := win32MergePanic("first", "second"); got != "first" {
		t.Fatalf("win32MergePanic(first, second) = %v, want first", got)
	}
	if got := win32MergePanic(nil, "second"); got != "second" {
		t.Fatalf("win32MergePanic(nil, second) = %v, want second", got)
	}

	// consumePendingLeave consumes half-retired entry once, rejects active contact / 0 / already-drained IDs.
	var s win32PointerState
	if s.consumePendingLeave(0) {
		t.Fatal("consumePendingLeave(0) must return false")
	}
	ti := testTouchInfo(1, pointerFlagInContact, 100, touchMaskNone, 0, 10, 20, rect{})
	bd := s.handleTouch(&ti, win32PointerInput{msg: wmPointerDown, clientPt: point{x: 10, y: 20}, scale: 1})
	pid := bd.events[0].PointerID
	if s.consumePendingLeave(pid) {
		t.Fatal("consumePendingLeave must not remove an active in-contact pointer")
	}
	bu := s.handleTouch(&ti, win32PointerInput{msg: wmPointerUp, clientPt: point{x: 10, y: 20}, scale: 1})
	if bu.pendingLeaveID != pid || !s.hasActive(1) || s.hasActiveContact(1) {
		t.Fatalf("touchUp half-retire state mismatch: pending=%d active=%v contact=%v",
			bu.pendingLeaveID, s.hasActive(1), s.hasActiveContact(1))
	}
	// If popNextTerminalEvent consumes the half-retired Leave first (e.g. reentrant Close/SetModalBlocked),
	// consumePendingLeave returns false so dispatchPointerBatch suppresses duplicate Leave.
	ev, ok := s.popNextTerminalEvent(0)
	if !ok || ev.Phase != platform.PointerLeave || ev.PointerID != pid {
		t.Fatalf("popNextTerminalEvent on half-retired touch = (%+v, %v), want Leave(%d)", ev, ok, pid)
	}
	if s.consumePendingLeave(pid) {
		t.Fatal("consumePendingLeave must return false after popNextTerminalEvent already drained entry")
	}

	// consumePendingLeave must also reject a live hovering pen (leaving == false && !isContact()).
	penHover := testPenInfo(77, pointerFlagInRange, penFlagNone, penMaskNone, 0, 0, 0, 0, pointerChangeNone, 300)
	hoverRes := s.stepPen(&penHover, win32PointerInput{msg: wmPointerEnter, clientPt: point{x: 5, y: 5}, scale: 1})
	if hoverRes.batch.n != 1 || s.consumePendingLeave(hoverRes.batch.events[0].PointerID) || !s.hasActive(77) {
		t.Fatalf("consumePendingLeave must not remove live hovering pen: res=%+v active=%v", hoverRes.batch, s.hasActive(77))
	}
}
