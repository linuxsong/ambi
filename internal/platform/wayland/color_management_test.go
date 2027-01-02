package wayland

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

var ciePrimariesSRGB = cieTriangle{
	{0.64, 0.33},
	{0.30, 0.60},
	{0.15, 0.06},
}

func scalePrimaries(t cieTriangle) wlColorPrimaries {
	return wlColorPrimaries{
		rx:    int32(math.Round(t[0].x * ciePrimariesScale)),
		ry:    int32(math.Round(t[0].y * ciePrimariesScale)),
		gx:    int32(math.Round(t[1].x * ciePrimariesScale)),
		gy:    int32(math.Round(t[1].y * ciePrimariesScale)),
		bx:    int32(math.Round(t[2].x * ciePrimariesScale)),
		by:    int32(math.Round(t[2].y * ciePrimariesScale)),
		valid: true,
	}
}

func shrinkTriangleAboutCentroid(t cieTriangle, areaFraction float64) cieTriangle {
	cx := (t[0].x + t[1].x + t[2].x) / 3.0
	cy := (t[0].y + t[1].y + t[2].y) / 3.0
	k := math.Sqrt(areaFraction)
	return cieTriangle{
		{cx + k*(t[0].x-cx), cy + k*(t[0].y-cy)},
		{cx + k*(t[1].x-cx), cy + k*(t[1].y-cy)},
		{cx + k*(t[2].x-cx), cy + k*(t[2].y-cy)},
	}
}

func TestDeriveOutputColorStateGamutAndFallback(t *testing.T) {
	adobeRGB := cieTriangle{{0.64, 0.33}, {0.21, 0.71}, {0.15, 0.06}}
	cwP3 := cieTriangle{ciePrimariesDisplayP3[0], ciePrimariesDisplayP3[2], ciePrimariesDisplayP3[1]}
	disjoint := cieTriangle{{0.01, 0.01}, {0.02, 0.01}, {0.01, 0.02}}
	degenerateCollinear := wlColorPrimaries{
		rx: 100_000, ry: 100_000,
		gx: 200_000, gy: 200_000,
		bx: 300_000, by: 300_000,
		valid: true,
	}

	cases := []struct {
		name string
		info wlImageDescriptionInfo
		want platform.ColorGamut
	}{
		{
			name: "target_rec2020_beats_srgb_container_and_named",
			info: wlImageDescriptionInfo{
				targetPrimaries:  scalePrimaries(ciePrimariesRec2020),
				primaries:        scalePrimaries(ciePrimariesSRGB),
				primariesNamed:   wpPrimariesSRGB,
				hasPrimariesName: true,
			},
			want: platform.ColorGamutRec2020,
		},
		{
			name: "target_display_p3",
			info: wlImageDescriptionInfo{
				targetPrimaries: scalePrimaries(ciePrimariesDisplayP3),
			},
			want: platform.ColorGamutDisplayP3,
		},
		{
			name: "target_92pct_p3_passes_threshold",
			info: wlImageDescriptionInfo{
				targetPrimaries: scalePrimaries(shrinkTriangleAboutCentroid(ciePrimariesDisplayP3, 0.92)),
			},
			want: platform.ColorGamutDisplayP3,
		},
		{
			name: "target_88pct_p3_falls_to_srgb",
			info: wlImageDescriptionInfo{
				targetPrimaries: scalePrimaries(shrinkTriangleAboutCentroid(ciePrimariesDisplayP3, 0.88)),
			},
			want: platform.ColorGamutSRGB,
		},
		{
			name: "target_srgb_does_not_fallback_to_rec2020_container",
			info: wlImageDescriptionInfo{
				targetPrimaries:  scalePrimaries(ciePrimariesSRGB),
				primaries:        scalePrimaries(ciePrimariesRec2020),
				primariesNamed:   wpPrimariesBT2020,
				hasPrimariesName: true,
			},
			want: platform.ColorGamutSRGB,
		},
		{
			name: "target_adobe_rgb_below_90pct_p3",
			info: wlImageDescriptionInfo{
				targetPrimaries: scalePrimaries(adobeRGB),
			},
			want: platform.ColorGamutSRGB,
		},
		{
			name: "target_cw_winding_normalized_to_p3",
			info: wlImageDescriptionInfo{
				targetPrimaries: scalePrimaries(cwP3),
			},
			want: platform.ColorGamutDisplayP3,
		},
		{
			name: "target_disjoint_triangle_is_srgb",
			info: wlImageDescriptionInfo{
				targetPrimaries: scalePrimaries(disjoint),
			},
			want: platform.ColorGamutSRGB,
		},
		{
			name: "degenerate_target_falls_back_to_primaries_p3",
			info: wlImageDescriptionInfo{
				targetPrimaries: degenerateCollinear,
				primaries:       scalePrimaries(ciePrimariesDisplayP3),
			},
			want: platform.ColorGamutDisplayP3,
		},
		{
			name: "missing_target_uses_primaries_rec2020",
			info: wlImageDescriptionInfo{
				primaries: scalePrimaries(ciePrimariesRec2020),
			},
			want: platform.ColorGamutRec2020,
		},
		{
			name: "fallback_named_bt2020",
			info: wlImageDescriptionInfo{
				primariesNamed:   wpPrimariesBT2020,
				hasPrimariesName: true,
			},
			want: platform.ColorGamutRec2020,
		},
		{
			name: "fallback_named_dci_p3",
			info: wlImageDescriptionInfo{
				primariesNamed:   wpPrimariesDCIP3,
				hasPrimariesName: true,
			},
			want: platform.ColorGamutDisplayP3,
		},
		{
			name: "fallback_named_display_p3",
			info: wlImageDescriptionInfo{
				primariesNamed:   wpPrimariesDisplayP3,
				hasPrimariesName: true,
			},
			want: platform.ColorGamutDisplayP3,
		},
		{
			name: "fallback_named_srgb_and_other",
			info: wlImageDescriptionInfo{
				primariesNamed:   wpPrimariesSRGB,
				hasPrimariesName: true,
			},
			want: platform.ColorGamutSRGB,
		},
		{
			name: "icc_only_falls_back_to_srgb",
			// ICC profiles are not parsed; payloads without primaries fall back to sRGB.
			info: wlImageDescriptionInfo{},
			want: platform.ColorGamutSRGB,
		},
		{
			name: "empty_info_defaults_to_srgb",
			info: wlImageDescriptionInfo{},
			want: platform.ColorGamutSRGB,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := deriveOutputColorState(tc.info)
			if got.gamut != tc.want {
				t.Fatalf("deriveOutputColorState gamut = %v, want %v", got.gamut, tc.want)
			}
		})
	}
}

func TestDeriveOutputColorStateLuminanceAndHDR(t *testing.T) {
	cases := []struct {
		name         string
		info         wlImageDescriptionInfo
		wantHDR      bool
		wantHeadroom float32
		wantSDRWhite float32
	}{
		{
			name: "sdr_equal_max_and_reference",
			info: wlImageDescriptionInfo{
				maxLum:        80,
				referenceLum:  80,
				hasLuminances: true,
				targetMaxLum:  80,
				hasTargetLum:  true,
			},
			wantHDR:      false,
			wantHeadroom: 1.0,
			wantSDRWhite: 80,
		},
		{
			name: "hdr_prefers_target_max_lum",
			info: wlImageDescriptionInfo{
				maxLum:        10000,
				referenceLum:  203,
				hasLuminances: true,
				targetMaxLum:  1000,
				hasTargetLum:  true,
			},
			wantHDR:      true,
			wantHeadroom: float32(1000.0 / 203.0),
			wantSDRWhite: 203,
		},
		{
			name: "hdr_falls_back_to_luminances_max_when_target_zero",
			info: wlImageDescriptionInfo{
				maxLum:        800,
				referenceLum:  200,
				hasLuminances: true,
				targetMaxLum:  0,
				hasTargetLum:  true,
			},
			wantHDR:      true,
			wantHeadroom: 4.0,
			wantSDRWhite: 200,
		},
		{
			name: "reference_zero_disables_hdr",
			info: wlImageDescriptionInfo{
				maxLum:        1000,
				referenceLum:  0,
				hasLuminances: true,
				targetMaxLum:  1000,
				hasTargetLum:  true,
			},
			wantHDR:      false,
			wantHeadroom: 1.0,
			wantSDRWhite: 0,
		},
		{
			name: "target_below_reference_clamps_to_sdr",
			info: wlImageDescriptionInfo{
				maxLum:        1000,
				referenceLum:  203,
				hasLuminances: true,
				targetMaxLum:  180,
				hasTargetLum:  true,
			},
			wantHDR:      false,
			wantHeadroom: 1.0,
			wantSDRWhite: 203,
		},
		{
			name: "float32_rounding_to_one_keeps_sdr",
			info: wlImageDescriptionInfo{
				maxLum:        (1 << 28) + 1,
				referenceLum:  1 << 28,
				hasLuminances: true,
			},
			wantHDR:      false,
			wantHeadroom: 1.0,
			wantSDRWhite: float32(1 << 28),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := deriveOutputColorState(tc.info)
			if got.hdr != tc.wantHDR || got.sdrWhiteNits != tc.wantSDRWhite ||
				math.Abs(float64(got.hdrHeadroom-tc.wantHeadroom)) > 1e-6 {
				t.Fatalf("got (hdr=%v headroom=%v sdr=%v), want (hdr=%v headroom=%v sdr=%v)",
					got.hdr, got.hdrHeadroom, got.sdrWhiteNits, tc.wantHDR, tc.wantHeadroom, tc.wantSDRWhite)
			}
		})
	}
}

func TestCIEPolygonClippingSixVertexAndZeroAllocs(t *testing.T) {
	// Star-of-David intersection of two rotated equilateral triangles produces
	// the maximum possible 6-vertex convex intersection with exact area 2/3.
	up := cieTriangle{{0.5, 0.5 + 0.2}, {0.5 - 0.1732050808, 0.5 - 0.1}, {0.5 + 0.1732050808, 0.5 - 0.1}}
	down := cieTriangle{{0.5, 0.5 - 0.2}, {0.5 + 0.1732050808, 0.5 + 0.1}, {0.5 - 0.1732050808, 0.5 + 0.1}}
	cov := cieGamutCoverage(up, down)
	if math.Abs(cov-(2.0/3.0)) > 1e-6 {
		t.Fatalf("6-vertex star intersection coverage = %v, want 2/3", cov)
	}

	// Cover cieIntersect clamp guards and clipPolygonByHalfPlane buffer capacity / dedup guards.
	if pt := cieIntersect(cieXY{0, 0}, cieXY{1, 0}, -1, -2); pt.x != 0 {
		t.Fatalf("cieIntersect negative-t clamp = %+v, want x=0", pt)
	}
	if pt := cieIntersect(cieXY{0, 0}, cieXY{1, 0}, 2, 1); pt.x != 1 {
		t.Fatalf("cieIntersect >1-t clamp = %+v, want x=1", pt)
	}
	// Shared vertex on the clipping boundary exercises duplicate-point suppression.
	shared := []cieXY{{0, 0}, {1, 0}, {0, 1}}
	var smallBuf [2]cieXY
	if n := clipPolygonByHalfPlane(shared, cieXY{0, 0}, cieXY{1, 0}, smallBuf[:]); n != 2 {
		t.Fatalf("bounded dst clip count = %d, want 2", n)
	}
	var dedupBuf [6]cieXY
	if n := clipPolygonByHalfPlane([]cieXY{{0, 0}, {0, 0}, {1, 0}, {0, 1}}, cieXY{0, 0}, cieXY{1, 0}, dedupBuf[:]); n != 3 {
		t.Fatalf("dedup clip count = %d, want 3", n)
	}

	// Zero heap allocations on gamut classification and full color derivation.
	info := wlImageDescriptionInfo{
		targetPrimaries: scalePrimaries(ciePrimariesDisplayP3),
		maxLum:          1000,
		referenceLum:    200,
		hasLuminances:   true,
		targetMaxLum:    600,
		hasTargetLum:    true,
	}
	allocs := testing.AllocsPerRun(100, func() {
		st := deriveOutputColorState(info)
		if st.gamut != platform.ColorGamutDisplayP3 || !st.hdr {
			t.Fatal("unexpected derivation result")
		}
	})
	if allocs != 0 {
		t.Fatalf("deriveOutputColorState allocated %v times/op, want 0", allocs)
	}
}

func TestWLOutputEntryColorCommitDomain(t *testing.T) {
	e := newWLOutputEntry(12, 4, 1)
	e.applyName("DP-P3")
	e.applyMode(1, 2560, 1440, 120000)
	e.commitWL()

	d0, ok := e.displayInfo()
	if !ok || d0.ColorGamut != platform.ColorGamutSRGB || d0.HDR || d0.HDRHeadroom != 1.0 || d0.SDRWhiteNits != 0 {
		t.Fatalf("default displayInfo color = %+v", d0)
	}

	// Staging wl_output scale without wl_output.done must not leak on commitColor.
	e.applyScale(3)
	p3HDR := wlOutputColorState{
		gamut:        platform.ColorGamutDisplayP3,
		hdr:          true,
		hdrHeadroom:  3.0,
		sdrWhiteNits: 200,
	}
	if !e.commitColor(p3HDR) {
		t.Fatal("first commitColor should report changed")
	}
	if e.commitColor(p3HDR) {
		t.Fatal("identical commitColor should be idempotent")
	}
	d1, ok := e.displayInfo()
	if !ok || d1.Scale != 1 || d1.ColorGamut != platform.ColorGamutDisplayP3 || !d1.HDR || d1.HDRHeadroom != 3.0 || d1.SDRWhiteNits != 200 {
		t.Fatalf("post-commitColor displayInfo = %+v", d1)
	}
}
