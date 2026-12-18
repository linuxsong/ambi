package x11

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestX11PlacementCodecAndDisplays(t *testing.T) {
	saved := x11SavedPlacement{
		x:       1960,
		y:       84,
		w:       640,
		h:       480,
		output:  "DP-1 Main",
		monitor: x11Rect{x: 1920, y: 0, width: 2560, height: 1440},
		scale:   2,
	}
	saved.frame.Left = 4
	saved.frame.Right = 4
	saved.frame.Top = 28
	saved.frame.Bottom = 6

	enc := encodeX11Placement(saved)
	if enc == "" {
		t.Fatal("encodeX11Placement returned empty string")
	}
	dec, ok := decodeX11Placement(enc)
	if !ok {
		t.Fatalf("decodeX11Placement(%q) failed", enc)
	}
	if dec.x != saved.x || dec.y != saved.y || dec.w != saved.w || dec.h != saved.h ||
		dec.frame != saved.frame || dec.output != saved.output || dec.monitor != saved.monitor || dec.scale != saved.scale {
		t.Fatalf("decoded = %+v, want %+v", dec, saved)
	}

	for _, bad := range []string{
		"",
		"darwin:v1 x=10 y=20 w=400 h=300",
		"win32:v1 x=10 y=20 w=400 h=300",
		"x11:v2 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=1",
		"x11:v1 x=10 y=20 w=0 h=300 fl=0 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=1",
		"x11:v1 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 mx=0 my=0 mw=0 mh=1080 s=1",
		"x11:v1 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=0",
		"x11:v1 x=10 y=20 w=400 h=300 fl=-1 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=1",
		"x11:v1 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 out=*** mx=0 my=0 mw=1920 mh=1080 s=1",
		"x11:v1 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=NaN",
	} {
		if _, ok := decodeX11Placement(bad); ok {
			t.Errorf("decodeX11Placement(%q) succeeded, want false", bad)
		}
	}

	// Reject invalid inputs in encodeX11Placement.
	invalid := saved
	invalid.scale = float32(math.NaN())
	if got := encodeX11Placement(invalid); got != "" {
		t.Errorf("encodeX11Placement(NaN scale) = %q, want empty", got)
	}

	// Displays without EWMH _NET_WORKAREA must yield nil.
	crtcs := []crtcRate{
		{x: 0, y: 0, width: 1920, height: 1080, outputName: "HDMI-1", primary: true},
		{x: 1920, y: 0, width: 2560, height: 1440, outputName: "DP-1", primary: false},
	}
	if got := x11BuildDisplays(crtcs, nil); got != nil {
		t.Fatalf("x11BuildDisplays(nil workarea) = %+v, want nil", got)
	}

	// Global _NET_WORKAREA top strut (32px top panel across virtual root).
	workarea := x11Rect{x: 0, y: 32, width: 4480, height: 1408}
	displays := x11BuildDisplays(crtcs, &workarea)
	if len(displays) != 2 {
		t.Fatalf("len(displays) = %d, want 2: %+v", len(displays), displays)
	}
	if !displays[0].primary || displays[0].work != (x11Rect{x: 0, y: 32, width: 1920, height: 1048}) {
		t.Fatalf("display 0 = %+v", displays[0])
	}
	if displays[1].primary || displays[1].work != (x11Rect{x: 1920, y: 32, width: 2560, height: 1408}) {
		t.Fatalf("display 1 = %+v", displays[1])
	}

	// Fallback single display when RandR CRTC list is empty must not invent monitor bounds.
	fallback := x11BuildDisplays(nil, &x11Rect{x: 0, y: 24, width: 1280, height: 776})
	if len(fallback) != 1 || !fallback[0].primary || !fallback[0].bounds.empty() || fallback[0].work.height != 776 {
		t.Fatalf("empty CRTC fallback = %+v, want empty bounds and work height 776", fallback)
	}
	fallbackInfos := x11DisplayInfoList(fallback, 1)
	if fallbackInfos[0].HasBounds || !fallbackInfos[0].HasWorkArea {
		t.Fatalf("empty CRTC DisplayInfo = %+v, want HasBounds=false HasWorkArea=true", fallbackInfos[0])
	}

	// _NET_WORKAREA unsigned desktop index guard (including 0xffffffff sticky/all-desktops sentinel).
	multiDeskVals := []uint64{0, 24, 1920, 1056, 10, 40, 1600, 860}
	if r := parseX11NetWorkArea(multiDeskVals, 1); r == nil || *r != (x11Rect{x: 10, y: 40, width: 1600, height: 860}) {
		t.Fatalf("parseX11NetWorkArea(desktop=1) = %+v", r)
	}
	for _, oobIdx := range []uint64{2, 0xffffffff, ^uint64(0)} {
		r := parseX11NetWorkArea(multiDeskVals, oobIdx)
		if r == nil || *r != (x11Rect{x: 0, y: 24, width: 1920, height: 1056}) {
			t.Fatalf("parseX11NetWorkArea(desktop=%#x) = %+v, want desktop 0 fallback", oobIdx, r)
		}
	}
	if r := parseX11NetWorkArea([]uint64{0, 0, 100}, 0xffffffff); r != nil {
		t.Fatalf("short _NET_WORKAREA = %+v, want nil", r)
	}

	// Frame extent capacity boundary (512 allowed/clamped, 513 saturated on encode & rejected on decode).
	maxExtSaved := saved
	maxExtSaved.frame = platform.FrameInsets{Left: 512, Right: 512, Top: 512, Bottom: 512}
	maxEnc := encodeX11Placement(maxExtSaved)
	if maxDec, ok := decodeX11Placement(maxEnc); !ok || maxDec.frame.Left != 512 || maxDec.frame.Bottom != 512 {
		t.Fatalf("512 frame extent round-trip failed: ok=%v dec=%+v", ok, maxDec)
	}
	overExtSaved := saved
	overExtSaved.frame = platform.FrameInsets{Left: 513, Right: 513, Top: 513, Bottom: 513}
	overEnc := encodeX11Placement(overExtSaved)
	if overDec, ok := decodeX11Placement(overEnc); !ok || overDec.frame.Left != 512 || overDec.frame.Top != 512 {
		t.Fatalf("513 frame extent encode should saturate at 512: ok=%v dec=%+v", ok, overDec)
	}
	if _, ok := decodeX11Placement("x11:v1 x=10 y=20 w=400 h=300 fl=513 fr=0 ft=0 fb=0 mx=0 my=0 mw=1920 mh=1080 s=1"); ok {
		t.Error("decodeX11Placement accepted fl=513, want false")
	}

	// Numeric boundaries: physical() NaN/<=1/+Inf/32767, intersect() int64 overflow, decode mx+mw overflow.
	if got := physical(float32(math.NaN()), 2); got != 1 {
		t.Fatalf("physical(NaN) = %d, want 1", got)
	}
	if got := physical(float32(math.Inf(1)), 2); got != 32767 {
		t.Fatalf("physical(+Inf) = %d, want 32767", got)
	}
	if got := physical(40000, 2); got != 32767 {
		t.Fatalf("physical(40000) = %d, want 32767", got)
	}
	if r, ok := (x11Rect{x: 2147483600, y: 0, width: 200, height: 100}).intersect(x11Rect{x: 2147483610, y: 10, width: 100, height: 50}); !ok || r.width != 100 || r.height != 50 {
		t.Fatalf("extreme intersect wrapped int32: (%+v, %v)", r, ok)
	}
	for _, ov := range []string{
		"x11:v1 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 mx=2147483600 my=0 mw=200 mh=1080 s=1",
		"x11:v1 x=10 y=20 w=400 h=300 fl=0 fr=0 ft=0 fb=0 mx=0 my=2147483600 mw=1920 mh=200 s=1",
	} {
		if _, ok := decodeX11Placement(ov); ok {
			t.Errorf("decodeX11Placement accepted monitor int32 overflow %q", ov)
		}
	}
}

func TestX11ResolveRestorePlacement(t *testing.T) {
	displays := []x11Display{
		{
			name:    "HDMI-1",
			primary: true,
			bounds:  x11Rect{x: 0, y: 0, width: 1920, height: 1080},
			work:    x11Rect{x: 0, y: 32, width: 1920, height: 1048},
		},
		{
			name:    "DP-1",
			primary: false,
			bounds:  x11Rect{x: 1920, y: 0, width: 1600, height: 900},
			work:    x11Rect{x: 1920, y: 32, width: 1600, height: 868},
		},
	}

	// 1. Out-of-bounds window on secondary output is clamped inside DP-1 workarea,
	//    keeping room for SSD _NET_FRAME_EXTENTS.
	savedOutOfBounds := encodeX11Placement(x11SavedPlacement{
		x:       3400, // exceeds right edge when width + frame > 120
		y:       10,   // above workarea top strut (32)
		w:       500,
		h:       400,
		frame:   platform.FrameInsets{Left: 4, Right: 4, Top: 28, Bottom: 6},
		output:  "DP-1",
		monitor: displays[1].bounds,
		scale:   1,
	})
	plan := x11ResolveRestorePlacement(savedOutOfBounds, 500, 400, 200, 150, 0, 0, false, 1, displays, nil)
	if !plan.hasPosition {
		t.Fatal("expected hasPosition=true on matched secondary output")
	}
	wantX := int32(1920 + 1600 - (500 + 8))
	wantY := int32(32)
	if plan.outerX != wantX || plan.outerY != wantY || plan.physW != 500 || plan.physH != 400 {
		t.Fatalf("clamped secondary plan = %+v, want outer=(%d,%d) size=(500,400)", plan, wantX, wantY)
	}

	// 2. Output renamed (empty/changed name), matched by saved monitor bounds + scale change (1x -> 2x).
	savedBoundsOnly := encodeX11Placement(x11SavedPlacement{
		x:       2020, // 100px into DP-1 @ 1x
		y:       100,
		w:       300,
		h:       200,
		output:  "DP-1-RENAMED",
		monitor: displays[1].bounds,
		scale:   1,
	})
	scaledPlan := x11ResolveRestorePlacement(savedBoundsOnly, 300, 200, 0, 0, 0, 0, true, 2, displays, nil)
	if !scaledPlan.hasPosition {
		t.Fatal("expected fallback match by monitor bounds")
	}
	// At scale 2, logical 300x200 => physical 600x400; 100px rel @1x => 200px @2x => x=1920+200=2120, y=200.
	if scaledPlan.outerX != 2120 || scaledPlan.outerY != 200 || scaledPlan.physW != 600 || scaledPlan.physH != 400 {
		t.Fatalf("scaled fallback plan = %+v, want outer=(2120,200) size=(600,400)", scaledPlan)
	}

	// 3. Unplugged secondary display: drop position (hasPosition=false) and clamp size to primary workarea.
	onlyPrimary := displays[:1]
	unplugged := x11ResolveRestorePlacement(savedOutOfBounds, 2500, 1600, 200, 150, 0, 0, false, 1, onlyPrimary, nil)
	if unplugged.hasPosition {
		t.Fatalf("expected hasPosition=false when secondary unplugged, got %+v", unplugged)
	}
	if unplugged.physW != 1920-8 || unplugged.physH != 1048-34 {
		t.Fatalf("unplugged clamped size = (%d,%d), want (%d,%d)", unplugged.physW, unplugged.physH, 1920-8, 1048-34)
	}

	// 4. Without EWMH displays (no WM / no _NET_WORKAREA), restore size limits only and drop position.
	noWM := x11ResolveRestorePlacement(savedOutOfBounds, 900, 700, 200, 150, 640, 480, false, 1, nil, nil)
	if noWM.hasPosition || noWM.physW != 640 || noWM.physH != 480 {
		t.Fatalf("noWM plan = %+v, want hasPosition=false size=(640,480)", noWM)
	}

	// 5. Fallback _NET_WORKAREA-only display without RandR bounds clamps size and drops position.
	noRandRDisplays := x11BuildDisplays(nil, &x11Rect{x: 0, y: 24, width: 1000, height: 700})
	noRandRPlan := x11ResolveRestorePlacement(savedBoundsOnly, 1400, 900, 200, 150, 0, 0, false, 1, noRandRDisplays, nil)
	if noRandRPlan.hasPosition || noRandRPlan.physW != 1000 || noRandRPlan.physH != 700 {
		t.Fatalf("no-RandR plan = %+v, want hasPosition=false size=(1000,700)", noRandRPlan)
	}

	// 6. MinWidth/MinHeight exceeding work area are clamped down for WM_NORMAL_HINTS so OS/WM does not force overflow.
	work := x11Rect{x: 0, y: 32, width: 900, height: 700}
	frame := platform.FrameInsets{Left: 10, Right: 10, Top: 30, Bottom: 10} // avail 880x660
	minW, minH, maxW, maxH := x11ClampHintsToWorkArea(1200, 800, 1600, 1200, work, frame, false)
	if minW != 880 || minH != 660 || maxW != 1600 || maxH != 1200 {
		t.Fatalf("resizable x11ClampHintsToWorkArea = (%d,%d,%d,%d), want (880,660,1600,1200)", minW, minH, maxW, maxH)
	}
	fMinW, fMinH, fMaxW, fMaxH := x11ClampHintsToWorkArea(1200, 800, 1200, 800, work, frame, true)
	if fMinW != 880 || fMinH != 660 || fMaxW != 880 || fMaxH != 660 {
		t.Fatalf("fixed x11ClampHintsToWorkArea = (%d,%d,%d,%d), want (880,660,880,660)", fMinW, fMinH, fMaxW, fMaxH)
	}

	// Display picker resolves center match, overlap tiebreak, and primary fallback.
	if idx := x11PickBestDisplayIndex(x11Rect{x: 2000, y: 100, width: 400, height: 300}, displays); idx != 1 {
		t.Fatalf("x11PickBestDisplayIndex center = %d, want 1", idx)
	}
	if idx := x11PickBestDisplayIndex(x11Rect{x: 9000, y: 9000, width: 400, height: 300}, displays); idx != 0 {
		t.Fatalf("x11PickBestDisplayIndex fallback = %d, want 0", idx)
	}

	// liveFrame != nil (including valid all-zero frame) overrides historical saved.frame.
	zeroLive := platform.FrameInsets{}
	liveZeroPlan := x11ResolveRestorePlacement(savedOutOfBounds, 2500, 1600, 200, 150, 0, 0, false, 1, displays, &zeroLive)
	if liveZeroPlan.physW != 1600 || liveZeroPlan.physH != 868 || liveZeroPlan.frame != zeroLive {
		t.Fatalf("live all-zero frame did not override saved frame: %+v", liveZeroPlan)
	}

	// <1 physical px content drops hasPosition.
	tinyWork := []x11Display{{
		name: "HDMI-1", primary: true,
		bounds: x11Rect{x: 0, y: 0, width: 8, height: 34},
		work:   x11Rect{x: 0, y: 0, width: 8, height: 34},
	}}
	if tinyPlan := x11ResolveRestorePlacement(savedOutOfBounds, 500, 400, 0, 0, 0, 0, false, 1, tinyWork, nil); tinyPlan.hasPosition {
		t.Fatalf("<1px content should drop hasPosition: %+v", tinyPlan)
	}

	// ConfigureWindow INT16 overflow boundary drops outer position cleanly.
	wideDisp := []x11Display{{
		name: "WIDE", primary: true,
		bounds: x11Rect{x: 32000, y: 0, width: 2000, height: 1000},
		work:   x11Rect{x: 32000, y: 0, width: 2000, height: 1000},
	}}
	savedWide := encodeX11Placement(x11SavedPlacement{
		x: 33000, y: 100, w: 300, h: 200, output: "WIDE", monitor: wideDisp[0].bounds, scale: 1,
	})
	if widePlan := x11ResolveRestorePlacement(savedWide, 300, 200, 0, 0, 0, 0, true, 1, wideDisp, nil); widePlan.hasPosition {
		t.Fatalf("INT16 > 32767 outer position should be dropped: %+v", widePlan)
	}

	// 66-B hidden creation pre-clamp baseline: larger display does not re-expand, smaller shrinks further.
	smallDisp := []x11Display{{
		name: "HDMI-1", primary: true,
		bounds: x11Rect{x: 0, y: 0, width: 900, height: 600},
		work:   x11Rect{x: 0, y: 32, width: 900, height: 568},
	}}
	hidCreated := x11ResolveRestorePlacement("", 1200, 900, 200, 150, 0, 0, false, 1, smallDisp, nil)
	if hidCreated.physW != 900 || hidCreated.physH != 568 {
		t.Fatalf("66-B hidden created = %+v, want 900x568", hidCreated)
	}
	savedPrimary := encodeX11Placement(x11SavedPlacement{
		x: 100, y: 100, w: 300, h: 200, frame: frame, output: "HDMI-1", monitor: displays[0].bounds, scale: 1,
	})
	hidGrownPrimary := x11ResolveRestorePlacement(savedPrimary, hidCreated.clampedW, hidCreated.clampedH, 200, 150, 0, 0, false, 1, displays[:1], nil)
	if hidGrownPrimary.physW != 900 || hidGrownPrimary.physH != 568 || !hidGrownPrimary.hasPosition {
		t.Fatalf("66-B grown display should preserve truncated size: %+v", hidGrownPrimary)
	}
	smallerDisp := []x11Display{{
		name: "HDMI-1", primary: true,
		bounds: x11Rect{x: 0, y: 0, width: 700, height: 500},
		work:   x11Rect{x: 0, y: 32, width: 700, height: 468},
	}}
	hidShrunk := x11ResolveRestorePlacement(savedPrimary, hidCreated.clampedW, hidCreated.clampedH, 200, 150, 0, 0, false, 1, smallerDisp, nil)
	if hidShrunk.physW != 700-20 || hidShrunk.physH != 468-40 || !hidShrunk.hasPosition {
		t.Fatalf("66-B smaller display should shrink further: %+v", hidShrunk)
	}
}

func TestX11CenterFrameOverParent(t *testing.T) {
	work := x11Rect{x: 0, y: 32, width: 1920, height: 1048}
	parent := x11Rect{x: 400, y: 200, width: 800, height: 600}
	if got := x11CenterFrameOverParent(parent, work, 300, 200); got != (x11Point{x: 650, y: 400}) {
		t.Fatalf("centered = %+v, want {650, 400}", got)
	}

	// Clamp top-left against work area top strut and left edge.
	topLeftParent := x11Rect{x: 10, y: 40, width: 120, height: 80}
	if got := x11CenterFrameOverParent(topLeftParent, work, 400, 300); got != (x11Point{x: 0, y: 32}) {
		t.Fatalf("clamped top-left = %+v, want {0, 32}", got)
	}

	// Clamp bottom-right against work area bounds.
	botRightParent := x11Rect{x: 1800, y: 980, width: 120, height: 100}
	if got := x11CenterFrameOverParent(botRightParent, work, 400, 300); got != (x11Point{x: 1520, y: 780}) {
		t.Fatalf("clamped bottom-right = %+v, want {1520, 780}", got)
	}

	// Oversized child aligns to work area origin.
	if got := x11CenterFrameOverParent(botRightParent, work, 2200, 1200); got != (x11Point{x: 0, y: 32}) {
		t.Fatalf("oversized clamp = %+v, want {0, 32}", got)
	}

	// Multi-monitor negative/offset work area.
	secondWork := x11Rect{x: 1920, y: 24, width: 2560, height: 1416}
	secondParent := x11Rect{x: 2000, y: 100, width: 500, height: 400}
	if got := x11CenterFrameOverParent(secondParent, secondWork, 200, 100); got != (x11Point{x: 2150, y: 250}) {
		t.Fatalf("secondary monitor center = %+v, want {2150, 250}", got)
	}

	// Empty work area performs pure centering without clamping.
	if got := x11CenterFrameOverParent(topLeftParent, x11Rect{}, 400, 300); got != (x11Point{x: -130, y: -70}) {
		t.Fatalf("empty workarea center = %+v, want {-130, -70}", got)
	}
}
