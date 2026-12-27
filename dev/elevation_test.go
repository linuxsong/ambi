package dev_test

import (
	"math"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func almostEqual(a, b, eps float32) bool {
	return math.Abs(float64(a-b)) <= float64(eps)
}

func colorAlmostEqual(a, b core.ResolvedColor, eps float32) bool {
	return almostEqual(a.R, b.R, eps) &&
		almostEqual(a.G, b.G, eps) &&
		almostEqual(a.B, b.B, eps) &&
		almostEqual(a.A, b.A, eps)
}

func expectedTonalLift(base core.ResolvedColor, amount float32) core.ResolvedColor {
	return core.ResolvedColor{
		R: base.R + (1-base.R)*amount,
		G: base.G + (1-base.G)*amount,
		B: base.B + (1-base.B)*amount,
		A: base.A,
	}
}

func TestElevationBlackBoxInspectOpaqueAndZeroLayoutJitter(t *testing.T) {
	t.Parallel()

	anchorRef := core.NewRef()
	explicitBg := core.RGB(0x224466)

	root := core.Column(
		core.Div().Ref(anchorRef).ID("modal-card").Style(
			core.NewStyle().Width(140).Height(60).Elevation(core.ElevationModal).Build(),
		),
		core.Div().ID("flat-default-bg").Style(
			core.NewStyle().Width(140).Height(40).DefaultBackground(core.ColorSurface).Elevation(core.ElevationNone).Build(),
		),
		core.Div().ID("explicit-bg-floating").Style(
			core.NewStyle().Width(140).Height(40).Background(explicitBg).Elevation(core.ElevationFloating).Build(),
		),
		core.Overlay(core.OverlaySpec{
			AnchorRef: anchorRef,
			Placement: core.OverlayBelow,
			Gap:       6,
			Content: func(*core.Cx) core.Element {
				return core.Div().ID("overlay-floating").Style(
					core.NewStyle().Width(120).Height(48).Elevation(core.ElevationFloating).Build(),
				)
			},
		}),
	)

	h := dev.NewHeadless(
		root,
		dev.WithSize(400, 300),
		dev.WithVerifyIncremental(true),
	)
	defer h.Close()

	ids := []string{"modal-card", "flat-default-bg", "explicit-bg-floating", "overlay-floating"}
	initialBounds := make(map[string]core.Rect, len(ids))
	for _, id := range ids {
		info, err := dev.Inspect(h, id)
		if err != nil {
			t.Fatalf("initial Inspect(%s): %v", id, err)
		}
		initialBounds[id] = info.Bounds
	}

	light := core.LightTheme()
	dark := core.DarkTheme()
	hc := core.LightTheme()
	hc.HighContrast = true

	cases := []struct {
		name      string
		theme     *core.Theme
		wantModal core.ResolvedColor
		wantOv    core.ResolvedColor
	}{
		{
			name:      "Light",
			theme:     light,
			wantModal: light.Surface.Resolve(light),
			wantOv:    light.Surface.Resolve(light),
		},
		{
			name:      "Dark",
			theme:     dark,
			wantModal: expectedTonalLift(dark.Surface.Resolve(dark), 0.06),
			wantOv:    expectedTonalLift(dark.Surface.Resolve(dark), 0.04),
		},
		{
			name:      "HighContrast",
			theme:     hc,
			wantModal: hc.Surface.Resolve(hc),
			wantOv:    hc.Surface.Resolve(hc),
		},
		{
			name:      "BackToLight",
			theme:     light,
			wantModal: light.Surface.Resolve(light),
			wantOv:    light.Surface.Resolve(light),
		},
	}

	for _, tc := range cases {
		h.Run(func(app *core.App) {
			app.SetTheme(tc.theme)
		})
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("%s: VerifyIncremental: %v", tc.name, err)
		}
		if errs := h.Errors(); len(errs) != 0 {
			t.Fatalf("%s: unexpected headless errors: %v", tc.name, errs)
		}

		// Verify 0 px layout jitter and zero inner-border pollution into BorderWidths.
		for _, id := range ids {
			info, err := dev.Inspect(h, id)
			if err != nil {
				t.Fatalf("%s: Inspect(%s): %v", tc.name, id, err)
			}
			if info.Bounds != initialBounds[id] {
				t.Fatalf("%s/%s: layout jitter bounds=%+v want=%+v", tc.name, id, info.Bounds, initialBounds[id])
			}
			if info.Style.BorderWidths != ([4]float32{}) {
				t.Fatalf("%s/%s: visual inner border polluted Inspect.BorderWidths: %+v", tc.name, id, info.Style.BorderWidths)
			}
		}

		modalInfo, _ := dev.Inspect(h, "modal-card")
		if !colorAlmostEqual(modalInfo.Style.Background, tc.wantModal, 1e-5) {
			t.Fatalf("%s/modal-card: bg = %+v, want %+v", tc.name, modalInfo.Style.Background, tc.wantModal)
		}
		if modalInfo.Style.Elevation != core.ElevationModal {
			t.Fatalf("%s/modal-card: elevation = %v, want Modal", tc.name, modalInfo.Style.Elevation)
		}

		flatInfo, _ := dev.Inspect(h, "flat-default-bg")
		if flatInfo.Style.Background != tc.theme.Surface.Resolve(tc.theme) {
			t.Fatalf("%s/flat-default-bg: bg = %+v, want %+v", tc.name, flatInfo.Style.Background, tc.theme.Surface.Resolve(tc.theme))
		}

		expInfo, _ := dev.Inspect(h, "explicit-bg-floating")
		if expInfo.Style.Background != explicitBg.Resolve(tc.theme) {
			t.Fatalf("%s/explicit-bg-floating: bg = %+v, want %+v", tc.name, expInfo.Style.Background, explicitBg.Resolve(tc.theme))
		}

		ovInfo, _ := dev.Inspect(h, "overlay-floating")
		if !colorAlmostEqual(ovInfo.Style.Background, tc.wantOv, 1e-5) {
			t.Fatalf("%s/overlay-floating: bg = %+v, want %+v", tc.name, ovInfo.Style.Background, tc.wantOv)
		}
	}
}
