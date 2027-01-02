package platform

import (
	"math"
	"testing"
)

func TestClampPlacement(t *testing.T) {
	primary := DisplayInfo{
		ID:            "disp-primary",
		Name:          "Primary Display",
		Primary:       true,
		Bounds:        Rect{X: 0, Y: 0, W: 1920, H: 1080},
		HasBounds:     true,
		WorkArea:      Rect{X: 0, Y: 28, W: 1920, H: 1012}, // top menu bar + bottom dock
		HasWorkArea:   true,
		Scale:         2,
		RefreshRateHz: 120,
		HDR:           true,
	}
	secondaryLeft := DisplayInfo{
		ID:            "disp-left",
		Name:          "Left Monitor",
		Bounds:        Rect{X: -1440, Y: 0, W: 1440, H: 900},
		HasBounds:     true,
		WorkArea:      Rect{X: -1440, Y: 40, W: 1440, H: 860}, // top taskbar
		HasWorkArea:   true,
		Scale:         1,
		RefreshRateHz: 60,
	}
	compact := DisplayInfo{
		ID:            "disp-small",
		Name:          "Compact Display",
		Primary:       true,
		Bounds:        Rect{X: 0, Y: 0, W: 1024, H: 768},
		HasBounds:     true,
		WorkArea:      Rect{X: 64, Y: 0, W: 960, H: 720}, // left dock + bottom bar
		HasWorkArea:   true,
		Scale:         1.5,
		RefreshRateHz: 60,
	}
	waylandOutput := DisplayInfo{
		ID:            "DP-1",
		Name:          "Wayland Output",
		Bounds:        Rect{X: 0, Y: 0, W: 1280, H: 720},
		HasBounds:     false,
		WorkArea:      Rect{X: 0, Y: 0, W: 1280, H: 720},
		HasWorkArea:   false,
		Scale:         2,
		RefreshRateHz: 144,
	}
	boundsOnlyDisplay := DisplayInfo{
		ID:            "bounds-only",
		Primary:       true,
		Bounds:        Rect{X: 0, Y: 0, W: 1280, H: 720},
		HasBounds:     true,
		WorkArea:      Rect{X: 0, Y: 0, W: 1280, H: 720},
		HasWorkArea:   false,
		Scale:         1,
		RefreshRateHz: 60,
	}
	frame := FrameInsets{Left: 8, Top: 32, Right: 8, Bottom: 8}

	tests := []struct {
		name     string
		saved    SavedPlacement
		displays []DisplayInfo
		want     ClampedPlacement
	}{
		{
			name: "in-bounds primary display preserves size and position",
			saved: SavedPlacement{
				ContentWidth: 800, ContentHeight: 600,
				MinWidth: 400, MinHeight: 300,
				MaxWidth: 1600, MaxHeight: 1000,
				HasPosition: true, X: 200, Y: 100,
				DisplayID: "disp-primary", DisplayBounds: primary.Bounds,
				Frame: frame,
			},
			displays: []DisplayInfo{primary, secondaryLeft},
			want: ClampedPlacement{
				ContentWidth: 800, ContentHeight: 600,
				HasPosition: true, X: 200, Y: 100,
				DisplayIndex: 0,
			},
		},
		{
			name: "min and max limits clamp size with max<min raised to min",
			saved: SavedPlacement{
				ContentWidth: 300, ContentHeight: 900,
				MinWidth: 500, MinHeight: 400,
				MaxWidth: 450, MaxHeight: 700, // MaxWidth < MinWidth -> effective 500
				HasPosition: true, X: 100, Y: 100,
				DisplayID: "disp-primary",
			},
			displays: []DisplayInfo{primary},
			want: ClampedPlacement{
				ContentWidth: 500, ContentHeight: 700,
				HasPosition: true, X: 100, Y: 100,
				DisplayIndex: 0,
			},
		},
		{
			name: "negative and non-finite limits treated as unset",
			saved: SavedPlacement{
				ContentWidth: 900, ContentHeight: 500,
				MinWidth: -10, MinHeight: float32(math.NaN()),
				MaxWidth: -5, MaxHeight: float32(math.Inf(1)),
				HasPosition: true, X: 50, Y: 50,
				DisplayID: "disp-primary",
			},
			displays: []DisplayInfo{primary},
			want: ClampedPlacement{
				ContentWidth: 900, ContentHeight: 500,
				HasPosition: true, X: 50, Y: 50,
				DisplayIndex: 0,
			},
		},
		{
			name: "size larger than work area minus frame shrinks to fit",
			saved: SavedPlacement{
				ContentWidth: 1200, ContentHeight: 900,
				MinWidth: 400, MinHeight: 300,
				HasPosition: true, X: 100, Y: 50,
				DisplayID: "disp-small",
				Frame:     frame, // fw=16, fh=40 -> avail 944x680
			},
			displays: []DisplayInfo{compact},
			want: ClampedPlacement{
				ContentWidth: 944, ContentHeight: 680,
				HasPosition: true, X: 64, Y: 0,
				DisplayIndex: 0,
			},
		},
		{
			name: "title bar off top and right edges shifts into work area",
			saved: SavedPlacement{
				ContentWidth: 600, ContentHeight: 400,
				HasPosition: true, X: 1700, Y: -20, // above menu bar and past right edge
				DisplayID: "disp-primary",
				Frame:     frame, // outer 616x440
			},
			displays: []DisplayInfo{primary},
			want: ClampedPlacement{
				ContentWidth: 600, ContentHeight: 400,
				HasPosition: true, X: 1920 - 616, Y: 28,
				DisplayIndex: 0,
			},
		},
		{
			name: "bottom and left overflow shifts into negative-coordinate secondary display",
			saved: SavedPlacement{
				ContentWidth: 700, ContentHeight: 500,
				HasPosition: true, X: -1500, Y: 600,
				DisplayID: "disp-left",
				Frame:     frame, // outer 716x540; workArea X[-1440..0], Y[40..900]
			},
			displays: []DisplayInfo{primary, secondaryLeft},
			want: ClampedPlacement{
				ContentWidth: 700, ContentHeight: 500,
				HasPosition: true, X: -1440, Y: 900 - 540,
				DisplayIndex: 1,
			},
		},
		{
			name: "ID changed falls back to matching display bounds",
			saved: SavedPlacement{
				ContentWidth: 600, ContentHeight: 400,
				HasPosition: true, X: -1200, Y: 20, // above top taskbar -> shifts to 40
				DisplayID:     "stale-uuid",
				DisplayBounds: secondaryLeft.Bounds,
				Frame:         frame,
			},
			displays: []DisplayInfo{primary, secondaryLeft},
			want: ClampedPlacement{
				ContentWidth: 600, ContentHeight: 400,
				HasPosition: true, X: -1200, Y: 40,
				DisplayIndex: 1,
			},
		},
		{
			name: "unplugged display drops position and clamps size to primary work area",
			saved: SavedPlacement{
				ContentWidth: 1400, ContentHeight: 900,
				MinWidth: 320, MinHeight: 240,
				HasPosition: true, X: 2500, Y: 200,
				DisplayID:     "disp-unplugged",
				DisplayBounds: Rect{X: 1920, Y: 0, W: 2560, H: 1440},
				Frame:         frame, // compact workArea 960x720 -> avail 944x680
			},
			displays: []DisplayInfo{secondaryLeft, compact},
			want: ClampedPlacement{
				ContentWidth: 944, ContentHeight: 680,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: -1,
			},
		},
		{
			name: "no displays available (Wayland/Web/mobile) clamps only min/max and drops position",
			saved: SavedPlacement{
				ContentWidth: 2000, ContentHeight: 200,
				MinWidth: 400, MinHeight: 300,
				MaxWidth: 1600, MaxHeight: 1200,
				HasPosition: true, X: 120, Y: 80,
				DisplayID: "disp-primary",
			},
			displays: nil,
			want: ClampedPlacement{
				ContentWidth: 1600, ContentHeight: 300,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: -1,
			},
		},
		{
			name: "non-finite saved position drops position while keeping display match",
			saved: SavedPlacement{
				ContentWidth: 640, ContentHeight: 480,
				HasPosition: true, X: float32(math.NaN()), Y: 100,
				DisplayID: "disp-primary",
			},
			displays: []DisplayInfo{primary},
			want: ClampedPlacement{
				ContentWidth: 640, ContentHeight: 480,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: 0,
			},
		},
		{
			name: "min size exceeding small work area still shrinks into work area",
			saved: SavedPlacement{
				ContentWidth: 500, ContentHeight: 400,
				MinWidth: 1200, MinHeight: 900,
				HasPosition: true, X: 100, Y: 100,
				DisplayID: "disp-small",
				Frame:     frame, // avail 944x680
			},
			displays: []DisplayInfo{compact},
			want: ClampedPlacement{
				ContentWidth: 944, ContentHeight: 680,
				HasPosition: true, X: 64, Y: 0,
				DisplayIndex: 0,
			},
		},
		{
			name: "displays without HasWorkArea (Wayland topology) clamp only min/max and drop position",
			saved: SavedPlacement{
				ContentWidth: 1600, ContentHeight: 200,
				MinWidth: 400, MinHeight: 300,
				MaxWidth: 1500, MaxHeight: 1000,
				HasPosition: true, X: 120, Y: 80,
				DisplayID:     "DP-1",
				DisplayBounds: Rect{X: 0, Y: 0, W: 1280, H: 720},
			},
			displays: []DisplayInfo{waylandOutput, boundsOnlyDisplay},
			want: ClampedPlacement{
				ContentWidth: 1500, ContentHeight: 300,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: -1,
			},
		},
		{
			name: "display ID takes precedence over matching bounds on another display",
			saved: SavedPlacement{
				ContentWidth: 600, ContentHeight: 400,
				HasPosition: true, X: -1300, Y: 100,
				DisplayID:     "disp-left",
				DisplayBounds: primary.Bounds, // stale bounds matching primary, ID matches secondaryLeft
				Frame:         frame,
			},
			displays: []DisplayInfo{primary, secondaryLeft},
			want: ClampedPlacement{
				ContentWidth: 600, ContentHeight: 400,
				HasPosition: true, X: -1300, Y: 100,
				DisplayIndex: 1,
			},
		},
		{
			name: "saved ID without HasWorkArea falls back to bounds or primary",
			saved: SavedPlacement{
				ContentWidth: 1500, ContentHeight: 900,
				HasPosition: true, X: 100, Y: 100,
				DisplayID:     "DP-1",
				DisplayBounds: Rect{X: 9999, Y: 9999, W: 800, H: 600},
				Frame:         frame,
			},
			displays: []DisplayInfo{waylandOutput, compact},
			want: ClampedPlacement{
				ContentWidth: 944, ContentHeight: 680,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: -1,
			},
		},
		{
			name: "unplugged display clamps to primary even when non-primary appears first",
			saved: SavedPlacement{
				ContentWidth: 1300, ContentHeight: 800,
				HasPosition: true, X: 2500, Y: 100,
				DisplayID:     "gone",
				DisplayBounds: Rect{X: 2000, Y: 0, W: 2560, H: 1440},
				Frame:         frame,
			},
			displays: []DisplayInfo{secondaryLeft, compact}, // compact is Primary
			want: ClampedPlacement{
				ContentWidth: 944, ContentHeight: 680,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: -1,
			},
		},
		{
			name: "work area smaller than frame insets clamps content to zero and drops position",
			saved: SavedPlacement{
				ContentWidth: 500, ContentHeight: 400,
				HasPosition: true, X: 20, Y: 10,
				DisplayID: "tiny",
				Frame:     FrameInsets{Left: 20, Top: 50, Right: 20, Bottom: 20}, // 40x70
			},
			displays: []DisplayInfo{{
				ID: "tiny", Primary: true,
				Bounds: Rect{X: 0, Y: 0, W: 30, H: 40}, HasBounds: true,
				WorkArea: Rect{X: 5, Y: 5, W: 20, H: 30}, HasWorkArea: true,
			}},
			want: ClampedPlacement{
				ContentWidth: 0, ContentHeight: 0,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: 0,
			},
		},
		{
			name: "zero positive available space when work equals frame drops position",
			saved: SavedPlacement{
				ContentWidth: 200, ContentHeight: 100,
				HasPosition: true, X: 10, Y: 10,
				DisplayID: "exact",
				Frame:     FrameInsets{Left: 20, Top: 30, Right: 20, Bottom: 10}, // 40x40
			},
			displays: []DisplayInfo{{
				ID: "exact", Primary: true,
				Bounds: Rect{X: 0, Y: 0, W: 40, H: 40}, HasBounds: true,
				WorkArea: Rect{X: 0, Y: 0, W: 40, H: 40}, HasWorkArea: true,
			}},
			want: ClampedPlacement{
				ContentWidth: 0, ContentHeight: 0,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: 0,
			},
		},
		{
			name: "display ID match ignores entries with empty bounds while fallback still uses work area",
			saved: SavedPlacement{
				ContentWidth: 1400, ContentHeight: 900,
				HasPosition: true, X: 50, Y: 50,
				DisplayID:     "no-bounds",
				DisplayBounds: Rect{X: 0, Y: 0, W: 1920, H: 1080},
			},
			displays: []DisplayInfo{
				{ID: "no-bounds", Primary: true, WorkArea: Rect{X: 0, Y: 24, W: 1000, H: 700}, HasWorkArea: true},
			},
			want: ClampedPlacement{
				ContentWidth: 1000, ContentHeight: 700,
				HasPosition: false, X: 0, Y: 0,
				DisplayIndex: -1,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClampPlacement(tc.saved, tc.displays)
			if got != tc.want {
				t.Fatalf("ClampPlacement() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestClampMinToWorkAreaAndPickDisplay(t *testing.T) {
	work := Rect{X: 100, Y: 40, W: 800, H: 600}
	insets := FrameInsets{Left: 10, Top: 30, Right: 10, Bottom: 10}

	// hasWork == false keeps min sizes untouched.
	if w, h := ClampMinToWorkArea(1400, 900, work, false, insets); w != 1400 || h != 900 {
		t.Fatalf("hasWork=false ClampMinToWorkArea = (%v,%v), want (1400,900)", w, h)
	}
	// Invalid/empty work keeps min sizes untouched.
	if w, h := ClampMinToWorkArea(1400, 900, Rect{W: 0, H: 600}, true, insets); w != 1400 || h != 900 {
		t.Fatalf("empty work ClampMinToWorkArea = (%v,%v), want (1400,900)", w, h)
	}
	// Non-zero min sizes > avail work shrink to avail (800-20=780, 600-40=560); zero axis stays 0.
	if w, h := ClampMinToWorkArea(1400, 0, work, true, insets); w != 780 || h != 0 {
		t.Fatalf("single-axis ClampMinToWorkArea = (%v,%v), want (780,0)", w, h)
	}
	// Tiny work < frame insets clamps non-zero min to at least 1 instead of 0 (unset).
	if w, h := ClampMinToWorkArea(500, 400, Rect{X: 0, Y: 0, W: 10, H: 20}, true, insets); w != 1 || h != 1 {
		t.Fatalf("work < frameInsets ClampMinToWorkArea = (%v,%v), want (1,1)", w, h)
	}

	// PickDisplayForRect: empty displays returns -1.
	if idx := PickDisplayForRect(Rect{X: 0, Y: 0, W: 100, H: 100}, nil, true); idx != -1 {
		t.Fatalf("empty displays PickDisplayForRect = %d, want -1", idx)
	}
	displays := []DisplayInfo{
		{ID: "left", Bounds: Rect{X: 0, Y: 0, W: 1000, H: 800}, HasBounds: true},
		{ID: "main", Primary: true, Bounds: Rect{X: 1000, Y: 0, W: 1200, H: 900}, HasBounds: true},
	}
	// Center inside left selects 0; partial edge overlap selects largest intersection.
	if idx := PickDisplayForRect(Rect{X: 900, Y: 100, W: 400, H: 200}, displays, false); idx != 1 {
		t.Fatalf("overlap tiebreak PickDisplayForRect = %d, want 1", idx)
	}
	// Zero intersection returns -1 when fallbackPrimary is false, and Primary (1) when true.
	if idx := PickDisplayForRect(Rect{X: 5000, Y: 5000, W: 300, H: 200}, displays, false); idx != -1 {
		t.Fatalf("zero overlap without fallback = %d, want -1", idx)
	}
	if idx := PickDisplayForRect(Rect{X: 5000, Y: 5000, W: 300, H: 200}, displays, true); idx != 1 {
		t.Fatalf("zero overlap with fallbackPrimary = %d, want 1 (Primary)", idx)
	}
	// NaN / +/-Inf limits sanitize to 0 regardless of hasWork.
	nan32, inf32 := float32(math.NaN()), float32(math.Inf(1))
	if w, h := ClampMinToWorkArea(nan32, inf32, work, false, insets); w != 0 || h != 0 {
		t.Fatalf("NaN/Inf !hasWork ClampMinToWorkArea = (%v,%v), want (0,0)", w, h)
	}
	if w, h := ClampMinToWorkArea(nan32, float32(math.Inf(-1)), work, true, insets); w != 0 || h != 0 {
		t.Fatalf("NaN/-Inf hasWork ClampMinToWorkArea = (%v,%v), want (0,0)", w, h)
	}

	// 66-B hidden creation pre-clamp baseline: once truncated on create, a larger
	// screen at Activate does not re-expand, while a smaller screen shrinks further.
	created := ClampPlacement(SavedPlacement{
		ContentWidth: 1200, ContentHeight: 900, HasPosition: false, Frame: insets,
	}, []DisplayInfo{{
		ID: "small", Primary: true,
		Bounds: Rect{X: 0, Y: 0, W: 1000, H: 700}, HasBounds: true,
		WorkArea: Rect{X: 0, Y: 0, W: 1000, H: 700}, HasWorkArea: true,
	}})
	if created.ContentWidth != 980 || created.ContentHeight != 660 {
		t.Fatalf("66-B created size = (%v,%v), want (980,660)", created.ContentWidth, created.ContentHeight)
	}
	grown := ClampPlacement(SavedPlacement{
		ContentWidth: created.ContentWidth, ContentHeight: created.ContentHeight,
		HasPosition: true, X: 100, Y: 100, DisplayID: "large", Frame: insets,
	}, []DisplayInfo{{
		ID: "large", Primary: true,
		Bounds: Rect{X: 0, Y: 0, W: 1920, H: 1080}, HasBounds: true,
		WorkArea: Rect{X: 0, Y: 0, W: 1920, H: 1080}, HasWorkArea: true,
	}})
	if grown.ContentWidth != 980 || grown.ContentHeight != 660 {
		t.Fatalf("66-B grown screen re-expanded size = (%v,%v), want (980,660)", grown.ContentWidth, grown.ContentHeight)
	}
	shrunk := ClampPlacement(SavedPlacement{
		ContentWidth: created.ContentWidth, ContentHeight: created.ContentHeight,
		HasPosition: true, X: 400, Y: 300, DisplayID: "tiny", Frame: insets,
	}, []DisplayInfo{{
		ID: "tiny", Primary: true,
		Bounds: Rect{X: 0, Y: 0, W: 800, H: 600}, HasBounds: true,
		WorkArea: Rect{X: 0, Y: 0, W: 800, H: 600}, HasWorkArea: true,
	}})
	if shrunk.ContentWidth != 780 || shrunk.ContentHeight != 560 || shrunk.X != 0 || shrunk.Y != 0 {
		t.Fatalf("66-B shrunk screen = %+v, want 780x560 at (0,0)", shrunk)
	}

	// Fallback when no display has Primary==true picks index 0.
	noPrimary := []DisplayInfo{{ID: "a", Bounds: Rect{X: 0, Y: 0, W: 800, H: 600}, HasBounds: true}}
	if idx := PickDisplayForRect(Rect{X: 3000, Y: 0, W: 200, H: 200}, noPrimary, true); idx != 0 {
		t.Fatalf("fallbackPrimary without Primary flag = %d, want 0", idx)
	}
}

func TestPickDisplayForRectHalfOpenAndTieBreaks(t *testing.T) {
	// Center exactly on the vertical seam (x=1000) belongs to the right half-open display.
	seam := []DisplayInfo{
		{ID: "a-left", Bounds: Rect{X: 0, Y: 0, W: 1000, H: 800}, HasBounds: true},
		{ID: "b-right", Bounds: Rect{X: 1000, Y: 0, W: 1000, H: 800}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 800, Y: 100, W: 400, H: 200}, seam, false); idx != 1 {
		t.Fatalf("vertical seam center = %d, want 1 (half-open right)", idx)
	}
	// Reversing slice order must still pick b-right on the seam.
	seamRev := []DisplayInfo{seam[1], seam[0]}
	if idx := PickDisplayForRect(Rect{X: 800, Y: 100, W: 400, H: 200}, seamRev, false); idx != 0 {
		t.Fatalf("reversed vertical seam center = %d, want 0 (half-open right)", idx)
	}

	// Center exactly on the bottom-right seam belongs to the bottom-right quadrant.
	quad := []DisplayInfo{
		{ID: "q0", Bounds: Rect{X: 0, Y: 0, W: 1000, H: 500}, HasBounds: true},
		{ID: "q1", Bounds: Rect{X: 1000, Y: 500, W: 1000, H: 500}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 900, Y: 400, W: 200, H: 200}, quad, false); idx != 1 {
		t.Fatalf("corner seam center = %d, want 1", idx)
	}

	// Overlapping displays with equal area prefer Primary regardless of slice order.
	overlapPrimary := []DisplayInfo{
		{ID: "a", Primary: false, Bounds: Rect{X: 0, Y: 0, W: 1000, H: 800}, HasBounds: true},
		{ID: "z", Primary: true, Bounds: Rect{X: 0, Y: 0, W: 1000, H: 800}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 100, Y: 100, W: 200, H: 200}, overlapPrimary, false); idx != 1 {
		t.Fatalf("overlap primary tiebreak = %d, want 1", idx)
	}

	// Overlapping non-primary displays with equal area prefer canonical ID lexicographic order.
	overlapID := []DisplayInfo{
		{ID: "DP-2", Bounds: Rect{X: 0, Y: 0, W: 1000, H: 800}, HasBounds: true},
		{ID: "DP-1", Bounds: Rect{X: 0, Y: 0, W: 1000, H: 800}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 100, Y: 100, W: 200, H: 200}, overlapID, false); idx != 1 {
		t.Fatalf("overlap ID tiebreak = %d, want 1 (DP-1)", idx)
	}

	// Center containment wins over larger area on another overlapping display.
	overlapArea := []DisplayInfo{
		{ID: "big", Bounds: Rect{X: 0, Y: 0, W: 180, H: 300}, HasBounds: true},
		{ID: "small", Bounds: Rect{X: 180, Y: 100, W: 40, H: 100}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 100, Y: 100, W: 200, H: 100}, overlapArea, false); idx != 1 {
		t.Fatalf("center containment should beat larger overlap: got %d, want 1", idx)
	}

	// Equal-area overlap without center containment (center in gap) breaks ties by Primary then ID.
	gap := []DisplayInfo{
		{ID: "b", Bounds: Rect{X: 0, Y: 0, W: 100, H: 100}, HasBounds: true},
		{ID: "a", Bounds: Rect{X: 200, Y: 0, W: 100, H: 100}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 50, Y: 0, W: 200, H: 100}, gap, false); idx != 1 {
		t.Fatalf("gap equal-overlap ID tiebreak = %d, want 1 (a)", idx)
	}
	gap[0].Primary = true
	if idx := PickDisplayForRect(Rect{X: 50, Y: 0, W: 200, H: 100}, gap, false); idx != 0 {
		t.Fatalf("gap equal-overlap Primary tiebreak = %d, want 0 (primary)", idx)
	}
	// Non-empty ID beats empty ID when otherwise tied.
	emptyID := []DisplayInfo{
		{ID: "", Bounds: Rect{X: 0, Y: 0, W: 100, H: 100}, HasBounds: true},
		{ID: "x", Bounds: Rect{X: 200, Y: 0, W: 100, H: 100}, HasBounds: true},
	}
	if idx := PickDisplayForRect(Rect{X: 50, Y: 0, W: 200, H: 100}, emptyID, false); idx != 1 {
		t.Fatalf("non-empty ID tiebreak = %d, want 1", idx)
	}
}

func TestNormalizeDisplays(t *testing.T) {
	nan32, inf32 := float32(math.NaN()), float32(math.Inf(1))
	got := NormalizeDisplays([]DisplayInfo{
		{ID: "", Name: "ignored"},
		{
			ID:            "DP-1",
			Name:          "Main",
			Primary:       true,
			Bounds:        Rect{X: 0, Y: 0, W: 1920, H: 1080},
			HasBounds:     true,
			WorkArea:      Rect{X: 0, Y: 24, W: 1920, H: 1056},
			HasWorkArea:   true,
			Scale:         0,
			RefreshRateHz: -60,
		},
		{
			ID:   "DP-1",
			Name: "Duplicate ignored",
		},
		{
			ID:            "DP-2",
			Primary:       true, // second primary normalized to false
			Bounds:        Rect{X: 100, Y: 200, W: 1280, H: 720},
			HasBounds:     false,
			WorkArea:      Rect{X: 10, Y: 10, W: 100, H: 100},
			HasWorkArea:   false,
			Scale:         nan32,
			RefreshRateHz: inf32,
		},
		{
			ID:          "DP-3",
			Bounds:      Rect{X: 0, Y: 0, W: inf32, H: 720},
			HasBounds:   true,
			WorkArea:    Rect{X: 0, Y: 0, W: 0, H: 720},
			HasWorkArea: true,
			Scale:       1.5,
		},
	})
	if len(got) != 3 {
		t.Fatalf("len(NormalizeDisplays) = %d, want 3: %+v", len(got), got)
	}
	if got[0].ID != "DP-1" || !got[0].Primary || got[0].Scale != 1 || got[0].RefreshRateHz != 0 {
		t.Fatalf("got[0] = %+v", got[0])
	}
	if got[1].ID != "DP-2" || got[1].Primary || got[1].Bounds != (Rect{W: 1280, H: 720}) || got[1].WorkArea != got[1].Bounds || got[1].Scale != 1 || got[1].RefreshRateHz != 0 {
		t.Fatalf("got[1] = %+v", got[1])
	}
	if got[2].ID != "DP-3" || got[2].HasBounds || got[2].HasWorkArea || got[2].Bounds != (Rect{W: 0, H: 720}) || got[2].WorkArea != got[2].Bounds || got[2].Scale != 1.5 {
		t.Fatalf("got[2] = %+v", got[2])
	}
	noBoundsWithWork := NormalizeDisplays([]DisplayInfo{{
		ID:          "NB-1",
		Bounds:      Rect{X: 10, Y: 20, W: 1280, H: 720},
		HasBounds:   false,
		WorkArea:    Rect{X: 10, Y: 44, W: 1280, H: 696},
		HasWorkArea: true,
		Scale:       1,
	}})
	if len(noBoundsWithWork) != 1 || noBoundsWithWork[0].HasBounds || noBoundsWithWork[0].HasWorkArea ||
		noBoundsWithWork[0].Bounds != (Rect{W: 1280, H: 720}) || noBoundsWithWork[0].WorkArea != noBoundsWithWork[0].Bounds {
		t.Fatalf("noBoundsWithWork = %+v, want HasWorkArea cleared and WorkArea==Bounds", noBoundsWithWork)
	}
	if NormalizeDisplays(nil) != nil {
		t.Fatal("NormalizeDisplays(nil) should return nil")
	}
	if NormalizeDisplays([]DisplayInfo{{ID: ""}}) != nil {
		t.Fatal("NormalizeDisplays with only empty ID should return nil")
	}
}

func TestNormalizeDisplayColorCapabilities(t *testing.T) {
	for _, tc := range []struct {
		name  string
		gamut ColorGamut
		want  ColorGamut
	}{
		{"srgb", ColorGamutSRGB, ColorGamutSRGB},
		{"display_p3", ColorGamutDisplayP3, ColorGamutDisplayP3},
		{"rec2020", ColorGamutRec2020, ColorGamutRec2020},
		{"out_of_range", ColorGamut(255), ColorGamutSRGB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := NormalizeDisplayInfo(DisplayInfo{ID: "display", ColorGamut: tc.gamut})
			if !ok || got.ColorGamut != tc.want {
				t.Fatalf("NormalizeDisplayInfo gamut=(%v, %v), want %v", got.ColorGamut, ok, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name     string
		headroom float32
		want     float32
	}{
		{"zero", 0, 1},
		{"negative", -1, 1},
		{"below_one", 0.5, 1},
		{"nan", float32(math.NaN()), 1},
		{"positive_inf", float32(math.Inf(1)), 1},
		{"negative_inf", float32(math.Inf(-1)), 1},
		{"one", 1, 1},
		{"four", 4, 4},
	} {
		t.Run("headroom/"+tc.name, func(t *testing.T) {
			got, ok := NormalizeDisplayInfo(DisplayInfo{ID: "display", HDRHeadroom: tc.headroom})
			if !ok || got.HDRHeadroom != tc.want {
				t.Fatalf("NormalizeDisplayInfo headroom=(%v, %v), want %v", got.HDRHeadroom, ok, tc.want)
			}
		})
	}

	for _, tc := range []struct {
		name string
		nits float32
		want float32
	}{
		{"negative", -1, 0},
		{"nan", float32(math.NaN()), 0},
		{"positive_inf", float32(math.Inf(1)), 0},
		{"negative_inf", float32(math.Inf(-1)), 0},
		{"unknown", 0, 0},
		{"reported", 240, 240},
	} {
		t.Run("sdr_white/"+tc.name, func(t *testing.T) {
			got, ok := NormalizeDisplayInfo(DisplayInfo{ID: "display", SDRWhiteNits: tc.nits})
			if !ok || got.SDRWhiteNits != tc.want {
				t.Fatalf("NormalizeDisplayInfo SDRWhiteNits=(%v, %v), want %v", got.SDRWhiteNits, ok, tc.want)
			}
		})
	}
}

func TestColorGamutString(t *testing.T) {
	for _, tc := range []struct {
		gamut ColorGamut
		want  string
	}{
		{ColorGamutSRGB, "srgb"},
		{ColorGamutDisplayP3, "display-p3"},
		{ColorGamutRec2020, "rec2020"},
		{ColorGamut(99), "unknown"},
	} {
		if got := tc.gamut.String(); got != tc.want {
			t.Errorf("ColorGamut(%d).String() = %q, want %q", tc.gamut, got, tc.want)
		}
	}
}
