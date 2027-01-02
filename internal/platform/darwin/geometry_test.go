package darwin

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowMaxSizeDarwinHelpers(t *testing.T) {
	t.Run("coupled contentMaxSize single and dual axes", func(t *testing.T) {
		w, h, ok := macContentMaxSize(0, 0)
		if ok || w != macMaxContentExtent || h != macMaxContentExtent {
			t.Fatalf("unset: got (%v, %v, %v), want (%v, %v, false)", w, h, ok, macMaxContentExtent, macMaxContentExtent)
		}

		w, h, ok = macContentMaxSize(640, 0)
		if !ok || w != 640 || h != macMaxContentExtent {
			t.Fatalf("width-only: got (%v, %v, %v), want (640, %v, true)", w, h, ok, macMaxContentExtent)
		}

		w, h, ok = macContentMaxSize(0, 480)
		if !ok || w != macMaxContentExtent || h != 480 {
			t.Fatalf("height-only: got (%v, %v, %v), want (%v, 480, true)", w, h, ok, macMaxContentExtent)
		}

		w, h, ok = macContentMaxSize(900, 700)
		if !ok || w != 900 || h != 700 {
			t.Fatalf("both: got (%v, %v, %v), want (900, 700, true)", w, h, ok)
		}
	})

	t.Run("initial geometry normalization and Max<Min", func(t *testing.T) {
		w, h, minW, minH, maxW, maxH := macNormalizeInitialWindowGeometry(platform.WindowOptions{
			Width:     1000,
			Height:    200,
			MinWidth:  500,
			MaxWidth:  300, // Max < Min raises Max to 500
			MinHeight: 150,
			MaxHeight: 400,
		})
		if minW != 500 || maxW != 500 || minH != 150 || maxH != 400 {
			t.Fatalf("limits = (%v,%v,%v,%v), want (500,150,500,400)", minW, minH, maxW, maxH)
		}
		if w != 500 || h != 200 {
			t.Fatalf("clamped initial size = %vx%v, want 500x200", w, h)
		}

		w, h, minW, minH, maxW, maxH = macNormalizeInitialWindowGeometry(platform.WindowOptions{
			Width:    float32(math.NaN()),
			Height:   -10,
			MaxWidth: 550,
		})
		if minW != 0 || minH != 0 || maxW != 550 || maxH != 0 {
			t.Fatalf("single-axis limits = (%v,%v,%v,%v), want (0,0,550,0)", minW, minH, maxW, maxH)
		}
		if w != 550 || h != 600 {
			t.Fatalf("defaulted and clamped size = %vx%v, want 550x600", w, h)
		}
	})

	t.Run("SetSize preserves visual top-left in Cocoa bottom-left space", func(t *testing.T) {
		cur := nsRect{Origin: nsPoint{X: 120, Y: 300}, Size: nsSize{W: 400, H: 328}}
		got := macFrameKeepingTopLeft(cur, nsSize{W: 520, H: 428})
		want := nsRect{Origin: nsPoint{X: 120, Y: 200}, Size: nsSize{W: 520, H: 428}}
		if got != want {
			t.Fatalf("frame = %+v, want %+v", got, want)
		}
		if got.Origin.Y+got.Size.H != cur.Origin.Y+cur.Size.H {
			t.Fatalf("top edge shifted from %v to %v", cur.Origin.Y+cur.Size.H, got.Origin.Y+got.Size.H)
		}
	})

	t.Run("macClampedZoomFrame clamps inside screen visibleFrame", func(t *testing.T) {
		vis := nsRect{Origin: nsPoint{X: 50, Y: 40}, Size: nsSize{W: 1200, H: 800}}
		// Target fills visibleFrame.
		full := macClampedZoomFrame(nsRect{Origin: nsPoint{X: 200, Y: 200}, Size: nsSize{W: 400, H: 300}}, vis, vis.Size)
		if full != vis {
			t.Fatalf("full visible zoom = %+v, want %+v", full, vis)
		}
		// Constrained target near bottom-right stays clamped inside visibleFrame.
		cur := nsRect{Origin: nsPoint{X: 900, Y: 100}, Size: nsSize{W: 300, H: 200}}
		part := macClampedZoomFrame(cur, vis, nsSize{W: 500, H: 400})
		if part.Origin.X != 750 || part.Origin.Y != 40 || part.Size.W != 500 || part.Size.H != 400 {
			t.Fatalf("clamped zoom = %+v, want origin (750,40) size (500,400)", part)
		}
	})

	t.Run("macCenterFrameOverParent centers over parent and clamps to work area", func(t *testing.T) {
		work := nsRect{Origin: nsPoint{X: 0, Y: 40}, Size: nsSize{W: 1440, H: 860}}
		parent := nsRect{Origin: nsPoint{X: 300, Y: 200}, Size: nsSize{W: 800, H: 500}}
		centered := macCenterFrameOverParent(parent, nsSize{W: 300, H: 200}, work)
		if centered.Origin.X != 550 || centered.Origin.Y != 350 || centered.Size != (nsSize{W: 300, H: 200}) {
			t.Fatalf("centered = %+v, want origin (550,350) size (300,200)", centered)
		}

		// Parent partially off bottom-left edge of work area: child clamps inside work area.
		edgeParent := nsRect{Origin: nsPoint{X: -120, Y: -60}, Size: nsSize{W: 200, H: 200}}
		clampedBL := macCenterFrameOverParent(edgeParent, nsSize{W: 320, H: 220}, work)
		if clampedBL.Origin.X != 0 || clampedBL.Origin.Y != 40 {
			t.Fatalf("bottom-left clamp = %+v, want origin (0,40)", clampedBL)
		}

		// Parent near top-right edge of work area: child clamps against maxX/maxY.
		trParent := nsRect{Origin: nsPoint{X: 1300, Y: 780}, Size: nsSize{W: 400, H: 300}}
		clampedTR := macCenterFrameOverParent(trParent, nsSize{W: 300, H: 200}, work)
		if clampedTR.Origin.X != 1140 || clampedTR.Origin.Y != 700 {
			t.Fatalf("top-right clamp = %+v, want origin (1140,700)", clampedTR)
		}

		// Child larger than work area anchors to work area origin without negative wrap.
		oversized := macCenterFrameOverParent(trParent, nsSize{W: 1800, H: 1000}, work)
		if oversized.Origin.X != 0 || oversized.Origin.Y != 40 || oversized.Size != (nsSize{W: 1800, H: 1000}) {
			t.Fatalf("oversized clamp = %+v, want origin (0,40) size (1800,1000)", oversized)
		}
	})
}

func TestResolveMacDisplayColorCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name              string
		canP3             bool
		potentialHeadroom float64
		currentHeadroom   float64
		wantGamut         platform.ColorGamut
		wantHDR           bool
		wantHeadroom      float32
	}{
		{"potential_hdr_before_edr_active", true, 4, 1, platform.ColorGamutDisplayP3, true, 1},
		{"sdr_display", false, 1, 1, platform.ColorGamutSRGB, false, 1},
		{"potential_and_current_hdr", true, 8, 2.5, platform.ColorGamutDisplayP3, true, 2.5},
		{"current_hdr_only", false, 1, 4, platform.ColorGamutSRGB, true, 4},
		{"nan_potential_and_current", true, math.NaN(), math.NaN(), platform.ColorGamutDisplayP3, false, 1},
		{"infinite_potential", false, math.Inf(1), 1, platform.ColorGamutSRGB, false, 1},
		{"infinite_current", false, 1, math.Inf(1), platform.ColorGamutSRGB, false, 1},
		{"negative_infinite_potential", false, math.Inf(-1), 1, platform.ColorGamutSRGB, false, 1},
		{"negative_infinite_current", false, 1, math.Inf(-1), platform.ColorGamutSRGB, false, 1},
		{"potential_above_float32", false, 1e40, 1, platform.ColorGamutSRGB, false, 1},
		{"current_above_float32", false, 1, 1e40, platform.ColorGamutSRGB, false, 1},
		{"negative_values", false, -1, -2, platform.ColorGamutSRGB, false, 1},
		{"zero_current", false, 0, 0, platform.ColorGamutSRGB, false, 1},
		{"below_one_current", false, 1, 0.5, platform.ColorGamutSRGB, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gamut, hdr, headroom := resolveMacDisplayColorCapabilities(tc.canP3, tc.potentialHeadroom, tc.currentHeadroom)
			if gamut != tc.wantGamut || hdr != tc.wantHDR || headroom != tc.wantHeadroom {
				t.Fatalf("resolveMacDisplayColorCapabilities() = (%v, %v, %v), want (%v, %v, %v)", gamut, hdr, headroom, tc.wantGamut, tc.wantHDR, tc.wantHeadroom)
			}
		})
	}
}

func TestWindowStateDarwinHelpers(t *testing.T) {
	t.Run("phase and restoreFrame state precedence ignores isZoomed", func(t *testing.T) {
		cases := []struct {
			min        bool
			phase      darwinGeometryPhase
			hasRestore bool
			want       platform.WindowState
		}{
			{false, phaseIdle, false, platform.WindowStateNormal},
			{false, phaseIdle, true, platform.WindowStateMaximized},
			{false, phaseEnteringFullScreen, false, platform.WindowStateNormal},
			{false, phaseEnteringFullScreen, true, platform.WindowStateMaximized},
			{false, phaseFullScreen, false, platform.WindowStateFullScreen},
			{false, phaseFullScreen, true, platform.WindowStateFullScreen},
			{false, phaseExitingFullScreen, false, platform.WindowStateFullScreen},
			{false, phaseRestoringAfterExit, true, platform.WindowStateFullScreen},
			{true, phaseIdle, false, platform.WindowStateMinimized},
			{true, phaseIdle, true, platform.WindowStateMinimized},
			{true, phaseFullScreen, true, platform.WindowStateMinimized},
		}
		for _, tc := range cases {
			if got := macStateFromPhase(tc.min, tc.phase, tc.hasRestore); got != tc.want {
				t.Errorf("macStateFromPhase(%v,%v,%v) = %v, want %v", tc.min, tc.phase, tc.hasRestore, got, tc.want)
			}
		}
	})

	t.Run("initial state filtering", func(t *testing.T) {
		if got := macNormalizeInitialState(platform.WindowOptions{Resizable: true, State: platform.WindowStateMaximized}); got != platform.WindowStateMaximized {
			t.Fatalf("regular resizable maximized = %v", got)
		}
		if got := macNormalizeInitialState(platform.WindowOptions{Resizable: true, State: platform.WindowStateMinimized}); got != platform.WindowStateNormal {
			t.Fatalf("minimized must not restore, got %v", got)
		}
		if got := macNormalizeInitialState(platform.WindowOptions{Resizable: false, State: platform.WindowStateMaximized}); got != platform.WindowStateNormal {
			t.Fatalf("fixed-size maximized = %v, want Normal", got)
		}
		if got := macNormalizeInitialState(platform.WindowOptions{Resizable: true, Kind: platform.WindowKindDialog, State: platform.WindowStateFullScreen}); got != platform.WindowStateNormal {
			t.Fatalf("dialog fullscreen = %v, want Normal", got)
		}
	})

	t.Run("directional maximize plan handles zoom direction conflicts and in-place hits", func(t *testing.T) {
		small := nsRect{Origin: nsPoint{X: 100, Y: 200}, Size: nsSize{W: 400, H: 300}}
		std := nsRect{Origin: nsPoint{X: 50, Y: 40}, Size: nsSize{W: 1200, H: 800}}

		// Normal -> Maximized when native isZoomed is false: use native zoom:.
		mode, target, nextRestore := macPlanDirectionalMaximize(true, false, false, small, std, optionalRect{})
		if mode != zoomModeNative || target != std || !nextRestore.valid || nextRestore.rect != small {
			t.Fatalf("normal->max = (%v, %+v, %+v), want native->std restoring small", mode, target, nextRestore)
		}

		// Normal -> Maximized when already at standard frame (even with native isZoomed == true): establish in-place.
		mode, target, nextRestore = macPlanDirectionalMaximize(true, true, false, std, std, optionalRect{})
		if mode != zoomModeInPlace || target != std || !nextRestore.valid || nextRestore.rect != std {
			t.Fatalf("at-std normal->max = (%v, %+v, %+v), want inPlace", mode, target, nextRestore)
		}

		// Normal -> Maximized with native isZoomed == true conflict at non-standard frame: use direct frame.
		nearStd := nsRect{Origin: nsPoint{X: 120, Y: 80}, Size: nsSize{W: 800, H: 600}}
		mode, target, _ = macPlanDirectionalMaximize(true, true, false, nearStd, std, optionalRect{})
		if mode != zoomModeDirectFrame || target != std {
			t.Fatalf("conflict normal->max = (%v, %+v), want directFrame->std", mode, target)
		}

		// Maximized -> Normal when native isZoomed == false (e.g. post-fullscreen direct restore): direct frame.
		restore := optionalRect{rect: small, valid: true}
		mode, target, nextRestore = macPlanDirectionalMaximize(false, false, false, std, std, restore)
		if mode != zoomModeDirectFrame || target != small || nextRestore.valid {
			t.Fatalf("max->normal without native zoom = (%v, %+v, %+v), want directFrame->small", mode, target, nextRestore)
		}

		// Maximized -> Normal when cur == restoreFrame (established in-place): in-place clear.
		mode, target, nextRestore = macPlanDirectionalMaximize(false, true, false, std, std, optionalRect{rect: std, valid: true})
		if mode != zoomModeInPlace || target != std || nextRestore.valid {
			t.Fatalf("max->normal in-place = (%v, %+v, %+v), want inPlace", mode, target, nextRestore)
		}

		// Wrong-direction native zoom delegate check vetoes shrinking back to stale user frame.
		if macCheckNativeZoomDirection(true, std, small, std) {
			t.Fatalf("macCheckNativeZoomDirection allowed shrink during maximize")
		}
		if !macCheckNativeZoomDirection(true, small, std, std) {
			t.Fatalf("macCheckNativeZoomDirection rejected valid maximize")
		}
		if macCheckNativeZoomDirection(false, std, nearStd, small) {
			t.Fatalf("macCheckNativeZoomDirection allowed unmaximize to mismatched frame")
		}
		if !macCheckNativeZoomDirection(false, std, small, small) {
			t.Fatalf("macCheckNativeZoomDirection rejected valid unmaximize")
		}
	})

	t.Run("full-screen didEnter action resolution", func(t *testing.T) {
		exitNow, next := macShouldExitAfterDidEnter(pendingExitFullScreen)
		if !exitNow || next != pendingNone {
			t.Fatalf("entered with ExitFullScreen = (%v, %v), want (true, none)", exitNow, next)
		}
		exitNow, next = macShouldExitAfterDidEnter(pendingMaximize)
		if !exitNow || next != pendingMaximize {
			t.Fatalf("entered with Maximize = (%v, %v), want (true, maximize)", exitNow, next)
		}
		exitNow, next = macShouldExitAfterDidEnter(pendingUnmaximize)
		if !exitNow || next != pendingUnmaximize {
			t.Fatalf("entered with Unmaximize = (%v, %v), want (true, unmaximize)", exitNow, next)
		}
		exitNow, next = macShouldExitAfterDidEnter(pendingHide)
		if !exitNow || next != pendingHide {
			t.Fatalf("entered with Hide = (%v, %v), want (true, hide)", exitNow, next)
		}
		exitNow, next = macShouldExitAfterDidEnter(pendingEnterFullScreen)
		if exitNow || next != pendingNone {
			t.Fatalf("entered with EnterFullScreen = (%v, %v), want (false, none)", exitNow, next)
		}
	})

	t.Run("live resize size delta ignores move-only or scale-only", func(t *testing.T) {
		if macLiveResizeChangedSize(nsSize{W: 400, H: 300}, nsSize{W: 400, H: 300}) {
			t.Fatalf("identical size flagged as resize")
		}
		if !macLiveResizeChangedSize(nsSize{W: 400, H: 300}, nsSize{W: 420, H: 300}) {
			t.Fatalf("real width drag not detected")
		}
	})

	t.Run("first-show scope isolates tokens and cancellation", func(t *testing.T) {
		var s darwinFirstShowScope
		if s.isActive() || s.matches(0) || s.matches(1) {
			t.Fatalf("zero scope reported active: %+v", s)
		}
		tok1 := s.begin()
		if !s.isActive() || !s.matches(tok1) || s.matches(0) {
			t.Fatalf("first begin mismatch: tok1=%d scope=%+v", tok1, s)
		}
		s.cancel()
		if s.isActive() || s.matches(tok1) {
			t.Fatalf("cancel left scope active: tok1=%d scope=%+v", tok1, s)
		}
		tok2 := s.begin()
		if tok2 == tok1 || !s.matches(tok2) || s.matches(tok1) {
			t.Fatalf("re-entered scope reused or matched stale token: tok1=%d tok2=%d scope=%+v", tok1, tok2, s)
		}
		s.end(tok1)
		if !s.isActive() || !s.matches(tok2) {
			t.Fatalf("stale end cleared active token: tok1=%d tok2=%d scope=%+v", tok1, tok2, s)
		}
		s.end(tok2)
		if s.isActive() || s.matches(tok2) {
			t.Fatalf("matching end left scope active: tok2=%d scope=%+v", tok2, s)
		}
	})
}

func TestMacPlacementCodecAndClamp(t *testing.T) {
	t.Run("encode and decode round-trip with special ID and unknown fields", func(t *testing.T) {
		orig := macSavedPlacement{
			X:             -1200.5,
			Y:             48.25,
			W:             800,
			H:             628,
			DisplayID:     "UUID 1234-ABCD/+=?",
			DisplayBounds: platform.Rect{X: -1440, Y: 0, W: 1440, H: 900},
		}
		enc := encodeMacPlacement(orig)
		if enc == "" {
			t.Fatal("encodeMacPlacement returned empty")
		}
		got, ok := decodeMacPlacement(enc)
		if !ok || got != orig {
			t.Fatalf("decodeMacPlacement(%q) = (%+v, %v), want (%+v, true)", enc, got, ok, orig)
		}
		// Unknown trailing fields are ignored.
		got2, ok2 := decodeMacPlacement(enc + " future=123")
		if !ok2 || got2 != orig {
			t.Fatalf("unknown field decode = (%+v, %v), want (%+v, true)", got2, ok2, orig)
		}
	})

	t.Run("rejects foreign backend tags, wrong versions and malformed payloads", func(t *testing.T) {
		bad := []string{
			"",
			"win32:v1 l=0 t=0 r=800 b=600 dev=QQ mx=0 my=0 mw=1920 mh=1080 dpi=96",
			"x11:v1 x=0 y=0 w=800 h=600 fl=0 fr=0 ft=0 fb=0 out=ZHA mx=0 my=0 mw=1920 mh=1080 s=1",
			"darwin:v2 x=0 y=0 w=800 h=600 dx=0 dy=0 dw=1920 dh=1080",
			"darwin:v1 x=NaN y=0 w=800 h=600 dx=0 dy=0 dw=1920 dh=1080",
			"darwin:v1 x=0 y=0 w=0 h=600 dx=0 dy=0 dw=1920 dh=1080",
			"darwin:v1 x=0 y=0 w=800 h=-10 dx=0 dy=0 dw=1920 dh=1080",
			"darwin:v1 x=0 y=0 w=800 h=600 dx=0 dy=0 dw=0 dh=1080",
			"darwin:v1 x=0 y=0 w=800 h=600 did=***bad*** dx=0 dy=0 dw=1920 dh=1080",
			"darwin:v1 x=0 y=0 w=800",
		}
		for _, s := range bad {
			if got, ok := decodeMacPlacement(s); ok {
				t.Errorf("decodeMacPlacement(%q) unexpectedly succeeded: %+v", s, got)
			}
		}
	})

	t.Run("frame insets and multi-screen clamp scenarios", func(t *testing.T) {
		insets := macFrameInsets(
			nsRect{Origin: nsPoint{X: 0, Y: 0}, Size: nsSize{W: 200, H: 228}},
			nsRect{Origin: nsPoint{X: 0, Y: 0}, Size: nsSize{W: 200, H: 200}},
		)
		if insets != (platform.FrameInsets{Top: 28}) {
			t.Fatalf("standard frame insets = %+v, want {Top: 28}", insets)
		}
		overlayInsets := macFrameInsets(
			nsRect{Origin: nsPoint{X: 0, Y: 0}, Size: nsSize{W: 200, H: 200}},
			nsRect{Origin: nsPoint{X: 0, Y: 0}, Size: nsSize{W: 200, H: 200}},
		)
		if overlayInsets != (platform.FrameInsets{}) {
			t.Fatalf("overlay frame insets = %+v, want zero", overlayInsets)
		}

		retina := platform.DisplayInfo{
			ID: "uuid-retina", Primary: true,
			Bounds: platform.Rect{X: 0, Y: 0, W: 1512, H: 982}, HasBounds: true,
			WorkArea: platform.Rect{X: 0, Y: 38, W: 1512, H: 874}, HasWorkArea: true,
			Scale: 2,
		}
		external := platform.DisplayInfo{
			ID:     "uuid-ext",
			Bounds: platform.Rect{X: 1512, Y: -200, W: 1920, H: 1080}, HasBounds: true,
			WorkArea: platform.Rect{X: 1512, Y: -175, W: 1920, H: 1055}, HasWorkArea: true,
			Scale: 1,
		}
		displays := []platform.DisplayInfo{retina, external}

		// Restore onto non-Retina negative-Y external monitor clamped inside its workArea.
		savedExt := encodeMacPlacement(macSavedPlacement{
			X: 3100, Y: -250, W: 600, H: 428,
			DisplayID: "uuid-ext", DisplayBounds: external.Bounds,
		})
		gotExt := macResolveRestorePlacement(savedExt, 600, 400, 300, 200, 0, 0, insets, displays)
		if !gotExt.HasPosition || gotExt.DisplayIndex != 1 || gotExt.X != 1512+1920-600 || gotExt.Y != -175 {
			t.Fatalf("external clamp = %+v, want X=%v Y=%v idx=1", gotExt, 1512+1920-600, -175)
		}

		// Changed UUID falls back to DisplayBounds match.
		staleID := encodeMacPlacement(macSavedPlacement{
			X: 1600, Y: 100, W: 500, H: 428,
			DisplayID: "uuid-old", DisplayBounds: external.Bounds,
		})
		gotBounds := macResolveRestorePlacement(staleID, 500, 400, 0, 0, 0, 0, insets, displays)
		if !gotBounds.HasPosition || gotBounds.DisplayIndex != 1 || gotBounds.X != 1600 || gotBounds.Y != 100 {
			t.Fatalf("bounds fallback = %+v, want X=1600 Y=100 idx=1", gotBounds)
		}

		// Unplugged external monitor drops position and shrinks oversized window to primary work area.
		gotUnplugged := macResolveRestorePlacement(savedExt, 1800, 1000, 300, 200, 0, 0, insets, []platform.DisplayInfo{retina})
		if gotUnplugged.HasPosition || gotUnplugged.DisplayIndex != -1 ||
			gotUnplugged.ContentWidth != 1512 || gotUnplugged.ContentHeight != 874-28 {
			t.Fatalf("unplugged fallback = %+v, want 1512x%v HasPosition=false", gotUnplugged, 874-28)
		}

		// Foreign backend placement drops position and preserves size clamping.
		gotForeign := macResolveRestorePlacement("win32:v1 l=0 t=0 r=800 b=600 dev=QQ mx=0 my=0 mw=1920 mh=1080 dpi=96",
			700, 500, 300, 200, 650, 450, insets, displays)
		if gotForeign.HasPosition || gotForeign.ContentWidth != 650 || gotForeign.ContentHeight != 450 {
			t.Fatalf("foreign placement = %+v, want 650x450 HasPosition=false", gotForeign)
		}

		// Screen index picker selects best overlap and falls back to primary.
		if idx := macPickScreenIndex(platform.Rect{X: 1600, Y: -100, W: 400, H: 300}, displays, true); idx != 1 {
			t.Fatalf("macPickScreenIndex external = %d, want 1", idx)
		}
		if idx := macPickScreenIndex(platform.Rect{X: 9999, Y: 9999, W: 400, H: 300}, displays, true); idx != 0 {
			t.Fatalf("macPickScreenIndex offscreen fallback = %d, want 0", idx)
		}

		// MinSize > WorkArea constrains native min size hints below work area minus insets.
		effW, effH := platform.ClampMinToWorkArea(2000, 1200, external.WorkArea, external.HasWorkArea, insets)
		if effW != 1920 || effH != 1055-28 {
			t.Fatalf("ClampMinToWorkArea = (%v,%v), want (1920,%v)", effW, effH, 1055-28)
		}

		// Non-normal placement refresh after unplugging external monitor preserves external UUID
		// instead of wrongly overwriting with primary UUID.
		if gotKeep := macResolveRefreshPlacement(
			platform.Rect{X: 1600, Y: 50, W: 600, H: 428},
			false, savedExt, -1, []platform.DisplayInfo{retina},
		); gotKeep != savedExt {
			t.Fatalf("maximized/fullscreen unplugged refresh = %q, want preserved %q", gotKeep, savedExt)
		}
		// Non-intersecting non-normal refresh with empty previous placement drops instead of picking primary.
		if gotDrop := macResolveRefreshPlacement(
			platform.Rect{X: 3000, Y: 50, W: 600, H: 428},
			false, "", -1, []platform.DisplayInfo{retina},
		); gotDrop != "" {
			t.Fatalf("non-intersecting non-normal empty prev = %q, want empty", gotDrop)
		}
		// macResolveRefreshPlacementValue validates next and rejects invalid values without allocation.
		prevVal, okPrev := decodeMacPlacement(savedExt)
		if !okPrev {
			t.Fatalf("decodeMacPlacement(savedExt) failed")
		}
		nanRect := platform.Rect{X: float32(math.NaN()), Y: 50, W: 600, H: 428}
		if _, ok := macResolveRefreshPlacementValue(nanRect, true, prevVal, true, 0, displays); ok {
			t.Fatal("expected NaN outer rect to be rejected")
		}
		zeroSizeRect := platform.Rect{X: 10, Y: 20, W: 0, H: 400}
		if _, ok := macResolveRefreshPlacementValue(zeroSizeRect, true, prevVal, true, 0, displays); ok {
			t.Fatal("expected zero width outer rect to be rejected")
		}
		badDisplays := []platform.DisplayInfo{{ID: "bad", Bounds: platform.Rect{X: 0, Y: 0, W: -10, H: 100}}}
		if _, ok := macResolveRefreshPlacementValue(platform.Rect{X: 10, Y: 20, W: 300, H: 200}, true, prevVal, true, 0, badDisplays); ok {
			t.Fatal("expected invalid display bounds to be rejected")
		}
		if kept, ok := macResolveRefreshPlacementValue(nanRect, false, prevVal, true, -1, displays); !ok || kept != prevVal {
			t.Fatalf("expected valid prev to be preserved on non-normal refresh: got (%+v, %v)", kept, ok)
		}
		allocs := testing.AllocsPerRun(100, func() {
			_, _ = macResolveRefreshPlacementValue(platform.Rect{X: 10, Y: 20, W: 300, H: 200}, true, prevVal, true, 0, displays)
		})
		if allocs != 0 {
			t.Fatalf("macResolveRefreshPlacementValue allocated %.2f times per run, want 0", allocs)
		}

		// Tiny work area leaving < 1 logical point content drops HasPosition.
		tinyDisp := []platform.DisplayInfo{{
			ID: "uuid-tiny", Primary: true,
			Bounds: platform.Rect{X: 0, Y: 0, W: 100, H: 100}, HasBounds: true,
			WorkArea: platform.Rect{X: 0, Y: 0, W: 10, H: 28}, HasWorkArea: true,
		}}
		if gotTiny := macResolveRestorePlacement(savedExt, 500, 400, 0, 0, 0, 0, insets, tinyDisp); gotTiny.HasPosition {
			t.Fatalf("<1pt content height should drop HasPosition: %+v", gotTiny)
		}

		// 66-B hidden creation pre-clamp baseline: growing monitor at Activate keeps truncated size;
		// shrinking monitor shrinks further.
		smallDisplays := []platform.DisplayInfo{{
			ID: "uuid-small", Primary: true,
			Bounds: platform.Rect{X: 0, Y: 0, W: 900, H: 600}, HasBounds: true,
			WorkArea: platform.Rect{X: 0, Y: 0, W: 900, H: 600}, HasWorkArea: true,
		}}
		createdHid := macResolveRestorePlacement("", 1200, 900, 200, 150, 0, 0, insets, smallDisplays)
		if createdHid.ContentWidth != 900 || createdHid.ContentHeight != 600-28 {
			t.Fatalf("66-B hidden created size = %+v, want 900x%v", createdHid, 600-28)
		}
		grownHid := macResolveRestorePlacement(savedExt, createdHid.ContentWidth, createdHid.ContentHeight, 200, 150, 0, 0, insets, displays)
		if grownHid.ContentWidth != 900 || grownHid.ContentHeight != 600-28 {
			t.Fatalf("66-B grown screen should preserve truncated size: %+v", grownHid)
		}
		tinierDisplays := []platform.DisplayInfo{{
			ID: "uuid-ext", Primary: true,
			Bounds: platform.Rect{X: 0, Y: 0, W: 700, H: 500}, HasBounds: true,
			WorkArea: platform.Rect{X: 0, Y: 0, W: 700, H: 500}, HasWorkArea: true,
		}}
		shrunkHid := macResolveRestorePlacement(savedExt, createdHid.ContentWidth, createdHid.ContentHeight, 200, 150, 0, 0, insets, tinierDisplays)
		if shrunkHid.ContentWidth != 700 || shrunkHid.ContentHeight != 500-28 || !shrunkHid.HasPosition {
			t.Fatalf("66-B smaller screen should shrink further and clamp position: %+v", shrunkHid)
		}
	})
}
