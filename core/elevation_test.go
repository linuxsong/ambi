package core

import (
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestElevationVisualConstantsAndFormulasGolden(t *testing.T) {
	t.Parallel()

	// Golden 3-tier light/dark shadow, tonalLift, and highlight alpha tables.
	wantLight := [4]BoxShadow{
		ElevationNone:     {},
		ElevationRaised:   {Offset: Point{Y: 1}, Blur: 2, Spread: 0, Color: RGBA(0x000000, 0.12)},
		ElevationFloating: {Offset: Point{Y: 4}, Blur: 12, Spread: 0, Color: RGBA(0x000000, 0.16)},
		ElevationModal:    {Offset: Point{Y: 12}, Blur: 32, Spread: 0, Color: RGBA(0x000000, 0.22)},
	}
	wantDark := [4]BoxShadow{
		ElevationNone:     {},
		ElevationRaised:   {Offset: Point{Y: 1}, Blur: 4, Spread: 0, Color: RGBA(0x000000, 0.38)},
		ElevationFloating: {Offset: Point{Y: 5}, Blur: 16, Spread: 0, Color: RGBA(0x000000, 0.46)},
		ElevationModal:    {Offset: Point{Y: 12}, Blur: 36, Spread: 0, Color: RGBA(0x000000, 0.55)},
	}
	wantLift := [4]float32{0, 0.02, 0.04, 0.06}
	wantHL := [4]float32{0, 0.08, 0.10, 0.12}

	for _, lvl := range []Elevation{ElevationNone, ElevationRaised, ElevationFloating, ElevationModal} {
		if got := elevationLightShadow(lvl); got != wantLight[lvl] {
			t.Errorf("lightShadow(%d) = %+v, want %+v", lvl, got, wantLight[lvl])
		}
		if got := elevationDarkShadow(lvl); got != wantDark[lvl] {
			t.Errorf("darkShadow(%d) = %+v, want %+v", lvl, got, wantDark[lvl])
		}
		if got := elevationTonalLift(lvl); got != wantLift[lvl] {
			t.Errorf("tonalLift(%d) = %v, want %v", lvl, got, wantLift[lvl])
		}
		if got := elevationHighlightAlpha(lvl); got != wantHL[lvl] {
			t.Errorf("highlightAlpha(%d) = %v, want %v", lvl, got, wantHL[lvl])
		}
	}

	// Out-of-range elevation falls back safely to index 0 (ElevationNone).
	if elevationLightShadow(Elevation(99)) != (BoxShadow{}) ||
		elevationDarkShadow(Elevation(99)) != (BoxShadow{}) ||
		elevationTonalLift(Elevation(99)) != 0 ||
		elevationHighlightAlpha(Elevation(99)) != 0 {
		t.Fatal("out-of-range Elevation must map to zero values")
	}

	// tonalLift exact sRGB straight-alpha formula and no-op edges.
	base := ResolvedColor{R: 0.2, G: 0.4, B: 0.6, A: 0.8}
	if got := tonalLift(base, 0); got != base {
		t.Fatalf("tonalLift(amount=0) = %+v, want %+v", got, base)
	}
	if got := tonalLift(ResolvedColor{R: 0.2, G: 0.4, B: 0.6, A: 0}, 0.06); got.A != 0 || got.R != 0.2 {
		t.Fatalf("tonalLift(alpha=0) = %+v", got)
	}
	lifted := tonalLift(base, 0.06)
	if !almostEqual(lifted.R, 0.2+0.8*0.06, 1e-6) ||
		!almostEqual(lifted.G, 0.4+0.6*0.06, 1e-6) ||
		!almostEqual(lifted.B, 0.6+0.4*0.06, 1e-6) ||
		lifted.A != base.A {
		t.Fatalf("tonalLift(0.06) = %+v", lifted)
	}

	// nil safety on resolveElevation.
	if got := resolveElevation(nil, nil); got != (resolvedElevation{}) {
		t.Fatalf("resolveElevation(nil, nil) = %+v, want zero", got)
	}
}

func TestResolveElevationThreeTierSurfacesAndStaticSemanticShadow(t *testing.T) {
	t.Parallel()
	light := LightTheme()
	dark := DarkTheme()

	// 1. Three-tier precedence: explicit Background > Elevation surface > DefaultBackground.
	defOnly := NewStyle().DefaultBackground(RGB(0x112233)).Build().spec.core
	eDefOnly := resolveElevation(&defOnly, light)
	if !eDefOnly.bgSet || eDefOnly.bg != RGB(0x112233).Resolve(light) || eDefOnly.shadowSet || eDefOnly.innerBorderW != 0 {
		t.Fatalf("DefaultBackground only mismatch: %+v", eDefOnly)
	}

	// Elevation wins over DefaultBackground; dark DefaultBackground must NOT flip light theme into dark elevation.
	defPlusElev := NewStyle().DefaultBackground(Black).Elevation(ElevationFloating).Build().spec.core
	eDefElev := resolveElevation(&defPlusElev, light)
	if eDefElev.dark || !eDefElev.bgSet || eDefElev.bg != light.Surface.Resolve(light) ||
		eDefElev.shadow != elevationLightShadow(ElevationFloating) || eDefElev.innerBorderW != 0 {
		t.Fatalf("DefaultBackground(Black)+Elevation on light theme mismatch: %+v", eDefElev)
	}

	// Bright DefaultBackground must NOT flip dark theme into light elevation.
	whiteDefElev := NewStyle().DefaultBackground(White).Elevation(ElevationModal).Build().spec.core
	eWhiteDefDark := resolveElevation(&whiteDefElev, dark)
	wantDarkModalSurf := tonalLift(dark.Surface.Resolve(dark), 0.06)
	if !eWhiteDefDark.dark || eWhiteDefDark.bg != wantDarkModalSurf ||
		eWhiteDefDark.shadow != elevationDarkShadow(ElevationModal) ||
		eWhiteDefDark.innerBorderW != 1 || !eWhiteDefDark.precompositeHighlight ||
		!almostEqual(eWhiteDefDark.innerBorder.A, 0.12, 1e-6) {
		t.Fatalf("DefaultBackground(White)+Elevation on dark theme mismatch: %+v", eWhiteDefDark)
	}

	// Explicit translucent Background blends over baseSurf for dark classification.
	translucentDark := NewStyle().Background(RGBA(0x000000, 0.9)).Elevation(ElevationRaised).Build().spec.core
	eTransDark := resolveElevation(&translucentDark, light)
	if !eTransDark.dark || eTransDark.bg != RGBA(0x000000, 0.9).Resolve(light) ||
		eTransDark.shadow != elevationDarkShadow(ElevationRaised) || eTransDark.innerBorderW != 1 {
		t.Fatalf("translucent dark Background + Elevation mismatch: %+v", eTransDark)
	}

	// Explicit Transparent Background preserves transparent fill while classifying against baseSurf.
	transBgElev := NewStyle().Background(Transparent).Elevation(ElevationFloating).Build().spec.core
	eTransBgDark := resolveElevation(&transBgElev, dark)
	if !eTransBgDark.bgSet || eTransBgDark.bg.A != 0 || !eTransBgDark.dark ||
		eTransBgDark.shadow != elevationDarkShadow(ElevationFloating) || eTransBgDark.innerBorderW != 1 {
		t.Fatalf("Background(Transparent)+Elevation on dark mismatch: %+v", eTransBgDark)
	}

	// 2. DE-3=A1: resolveElevation reads th.SurfaceColor(Surface1) without altering ColorSurface.
	customS1 := LightTheme()
	customS1.Surfaces[Surface1] = RGB(0x11151d)
	elevOnly := NewStyle().Elevation(ElevationFloating).Build().spec.core
	eS1 := resolveElevation(&elevOnly, customS1)
	if !eS1.dark || eS1.bg != tonalLift(RGB(0x11151d).Resolve(customS1), 0.04) ||
		eS1.shadow != elevationDarkShadow(ElevationFloating) {
		t.Fatalf("DE-3=A1 Surfaces[1] elevation mismatch: %+v", eS1)
	}
	if got := ColorSurface.Resolve(customS1); got != customS1.Surface.Resolve(customS1) {
		t.Fatalf("DE-3=A1: ColorSurface must stay bound to Theme.Surface, got %+v", got)
	}

	// Translucent Surface composited over Background; zero Surface falls back to Background; both zero -> opaque white.
	semiSurfTheme := LightTheme()
	semiSurfTheme.Background = RGB(0x101010)
	semiSurfTheme.Surface = RGBA(0x000000, 0.5)
	if eSemi := resolveElevation(&elevOnly, semiSurfTheme); !eSemi.dark || eSemi.bg.A != 1 {
		t.Fatalf("translucent Surface base composite mismatch: %+v", eSemi)
	}
	zeroSurfTheme := LightTheme()
	zeroSurfTheme.Background = RGB(0x101010)
	zeroSurfTheme.Surface = Transparent
	if eZeroSurf := resolveElevation(&elevOnly, zeroSurfTheme); !eZeroSurf.dark {
		t.Fatalf("zero Surface fallback to dark Background mismatch: %+v", eZeroSurf)
	}
	allZeroTheme := LightTheme()
	allZeroTheme.Background = Transparent
	allZeroTheme.Surface = Transparent
	if eAllZero := resolveElevation(&elevOnly, allZeroTheme); eAllZero.dark || eAllZero.bg != White.Resolve(nil) {
		t.Fatalf("zero Background+Surface fallback to white mismatch: %+v", eAllZero)
	}

	// 3. Static semantic shadow (isResolved == false) is materialized against effective theme.
	semSh := NewStyle().Elevation(ElevationModal).Shadow(BoxShadow{
		Offset: Point{Y: 3}, Blur: 8, Color: ColorAccent,
	}).Build().spec.core
	eSemSh := resolveElevation(&semSh, dark)
	if eSemSh.shadow.Color.IsSemantic() || !eSemSh.shadowSet ||
		eSemSh.shadowColor != dark.Accent.Resolve(dark) {
		t.Fatalf("static semantic shadow not materialized: %+v", eSemSh)
	}

	// Explicit empty Shadow(BoxShadow{}) clears default shadow while keeping surface and highlight.
	clearSh := NewStyle().Elevation(ElevationModal).Shadow(BoxShadow{}).Build().spec.core
	eClearSh := resolveElevation(&clearSh, dark)
	if eClearSh.shadowSet || eClearSh.bg != wantDarkModalSurf || eClearSh.innerBorderW != 1 {
		t.Fatalf("Elevation+Shadow({}) mismatch: %+v", eClearSh)
	}

	// 4. paintCompatible with DefaultBackground, explicit Background removal, and HighContrast.
	defA := NewStyle().DefaultBackground(RGB(0x111111)).Build().spec.core
	defB := NewStyle().DefaultBackground(RGB(0xeeeeee)).Build().spec.core
	if !paintCompatible(&defA, &defB, light) {
		t.Fatal("DefaultBackground-only changes without Elevation must stay paintCompatible")
	}
	ePlain := NewStyle().Elevation(ElevationFloating).Build().spec.core
	eLightBg := NewStyle().Elevation(ElevationFloating).Background(White).Build().spec.core
	if paintCompatible(&ePlain, &eLightBg, dark) {
		t.Fatal("Elevation crossing dark->light by adding explicit White bg in dark theme must NOT be paintCompatible")
	}
	if !paintCompatible(&ePlain, &eLightBg, light) {
		t.Fatal("Elevation staying light->light in light theme should remain paintCompatible")
	}
	hcTheme := LightTheme()
	hcTheme.HighContrast = true
	eDarkBg := NewStyle().Elevation(ElevationFloating).Background(Black).Build().spec.core
	if !paintCompatible(&eLightBg, &eDarkBg, hcTheme) {
		t.Fatal("HighContrast disables default shadows so bg change stays paintCompatible")
	}
}

func renderElevationScene(app *App, root Element, w, h float32) (*scene.Scene, *treeStore) {
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	pipe.runSyncFrame(root, w, h, 1)
	return pipe.render.presentedScene(), tree
}

func TestResolveElevationHighContrastPathsAndSceneShadows(t *testing.T) {
	t.Parallel()

	// 1. All 5 paths of firstOpaqueResolved under HighContrast.
	elevStyle := NewStyle().Elevation(ElevationFloating).Build().spec.core
	hcPrimaryOpaque := LightTheme()
	hcPrimaryOpaque.HighContrast = true
	hcPrimaryOpaque.BorderStrong = RGB(0x000000)
	hcPrimaryOpaque.Border = RGB(0x444444)
	if e := resolveElevation(&elevStyle, hcPrimaryOpaque); e.innerBorderW != 1 || e.precompositeHighlight || e.innerBorder != Black.Resolve(nil) || e.shadowSet {
		t.Fatalf("HC primary opaque mismatch: %+v", e)
	}

	hcFallbackOpaque := LightTheme()
	hcFallbackOpaque.HighContrast = true
	hcFallbackOpaque.BorderStrong = RGBA(0x000000, 0.5)
	hcFallbackOpaque.Border = RGB(0x223344)
	if e := resolveElevation(&elevStyle, hcFallbackOpaque); e.innerBorderW != 1 || e.precompositeHighlight || e.innerBorder != RGB(0x223344).Resolve(nil) {
		t.Fatalf("HC fallback opaque mismatch: %+v", e)
	}

	hcBothSemi := LightTheme()
	hcBothSemi.HighContrast = true
	hcBothSemi.BorderStrong = RGBA(0x112233, 0.5)
	hcBothSemi.Border = RGBA(0x445566, 0.4)
	if e := resolveElevation(&elevStyle, hcBothSemi); e.innerBorderW != 1 || !e.precompositeHighlight || e.innerBorder != RGBA(0x112233, 0.5).Resolve(nil) {
		t.Fatalf("HC both translucent mismatch: %+v", e)
	}

	hcFallbackSemi := LightTheme()
	hcFallbackSemi.HighContrast = true
	hcFallbackSemi.BorderStrong = Transparent
	hcFallbackSemi.Border = RGBA(0x445566, 0.5)
	if e := resolveElevation(&elevStyle, hcFallbackSemi); e.innerBorderW != 1 || !e.precompositeHighlight || e.innerBorder != RGBA(0x445566, 0.5).Resolve(nil) {
		t.Fatalf("HC fallback translucent mismatch: %+v", e)
	}

	hcAllZero := LightTheme()
	hcAllZero.HighContrast = true
	hcAllZero.BorderStrong = Transparent
	hcAllZero.Border = Transparent
	if e := resolveElevation(&elevStyle, hcAllZero); e.innerBorderW != 0 || e.innerBorder != (ResolvedColor{}) {
		t.Fatalf("HC both transparent mismatch: %+v", e)
	}

	// 2. Scene shadow counts and 0 px layout delta across Dark, Light, and HighContrast themes.
	// Black-box raster pixel assertions for Elevation (tonalLift, precomposited highlight,
	// shadow pixels, transparent background + HC, and Sheet border suppression) live in
	// dev/elevation_screenshot_test.go per ADR-128 Q3 (core tests must not import swrender).
	cardStyle := NewStyle().Absolute().Left(40).Top(30).Width(80).Height(50).Elevation(ElevationModal).Build()
	buildCard := func() Element {
		return Div().Style(NewStyle().Width(200).Height(140).Build()).Child(
			Div().ID("card").Style(cardStyle),
		)
	}

	appDark := NewApp()
	appDark.SetTheme(DarkTheme())
	scDark, treeDark := renderElevationScene(appDark, buildCard(), 200, 140)
	darkBounds := findNodeByID(treeDark.rootNode(), "card").bounds
	if len(scDark.Shadows) != 1 {
		t.Fatalf("dark Modal scene shadows = %d, want 1", len(scDark.Shadows))
	}

	appLight := NewApp()
	appLight.SetTheme(LightTheme())
	scLight, treeLight := renderElevationScene(appLight, buildCard(), 200, 140)
	if got := findNodeByID(treeLight.rootNode(), "card").bounds; got != darkBounds {
		t.Fatalf("light vs dark card layout jitter: light=%+v dark=%+v", got, darkBounds)
	}
	if len(scLight.Shadows) != 1 {
		t.Fatalf("light Modal scene shadows = %d, want 1", len(scLight.Shadows))
	}

	appHC := NewApp()
	hc := LightTheme()
	hc.HighContrast = true
	hc.BorderStrong = RGB(0xff0000)
	appHC.SetTheme(hc)
	scHC, treeHC := renderElevationScene(appHC, buildCard(), 200, 140)
	if got := findNodeByID(treeHC.rootNode(), "card").bounds; got != darkBounds {
		t.Fatalf("HC vs dark card layout jitter: hc=%+v dark=%+v", got, darkBounds)
	}
	if len(scHC.Shadows) != 0 {
		t.Fatalf("HC must emit 0 shadows, got %d", len(scHC.Shadows))
	}
}

func TestElevationStaticNodeInsideWithThemeLuminanceCrossAndColdNil(t *testing.T) {
	t.Parallel()

	// App theme is Light, but subtree is wrapped in WithTheme(Dark).
	// Switching a static Elevation(Floating) node from implicit dark surface to explicit White
	// crosses 0.2 luminance ONLY under the effective Dark theme (not under app.Theme() Light!).
	// reconcile.go:1503 must use nodeEffectiveTheme so dirtySummary is set and inkBounds shrinks.
	app := NewApp()
	app.SetTheme(LightTheme())
	dark := DarkTheme()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)

	sImplicit := NewStyle().Width(100).Height(40).Elevation(ElevationFloating).Build()
	sExplicitLight := NewStyle().Width(100).Height(40).Elevation(ElevationFloating).Background(White).Build()

	useExplicit := NewState(false)
	root := WithTheme(dark,
		Func(func(cx *Cx) Element {
			st := sImplicit
			if useExplicit.Get(cx) {
				st = sExplicitLight
			}
			// Keep an outer container so the elevated node stays a pure static Div with cold == nil
			// (explicit ID lives on the wrapper so the elevated child itself has cold == nil).
			return Div().ID("holder").Child(
				Div().Style(st),
			)
		}),
	)

	pipe.runSyncFrame(root, 300, 200, 1)
	elevNode := findNodeByID(tree.rootNode(), "holder").children[0]
	if elevNode.cold != nil {
		t.Fatal("static Elevation Div must keep cold == nil on initial frame")
	}
	wantDarkInk := elevNode.bounds.Union(shadowExtentRect(elevNode.bounds, elevationDarkShadow(ElevationFloating)))
	if elevNode.inkBounds != wantDarkInk {
		t.Fatalf("initial dark inkBounds = %+v, want %+v", elevNode.inkBounds, wantDarkInk)
	}
	if elevNode.flags&flagOpaque == 0 {
		t.Fatal("opaque static Elevation Div without radius must set flagOpaque")
	}

	// Switch to explicit White background inside WithTheme(Dark): shadow shrinks from dark Floating (blur 16, y 5)
	// to light Floating (blur 12, y 4).
	useExplicit.Set(true)
	tree.runRoot(root, false)
	if elevNode.dirty&dirtySummary == 0 {
		t.Fatal("reconcile must mark dirtySummary when static Elevation crosses 0.2 under WithTheme")
	}
	pipe.runSyncFrame(root, 300, 200, 1)
	if elevNode.cold != nil {
		t.Fatal("static Elevation Div must keep cold == nil after style switch")
	}
	wantLightInk := elevNode.bounds.Union(shadowExtentRect(elevNode.bounds, elevationLightShadow(ElevationFloating)))
	if elevNode.inkBounds != wantLightInk {
		t.Fatalf("updated light inkBounds = %+v, want %+v", elevNode.inkBounds, wantLightInk)
	}
	if wantDarkInk == wantLightInk {
		t.Fatal("test setup bug: dark and light Floating inkBounds should differ")
	}
}

func TestElevationStaticWithZeroShadowThemeSwitchDirtyPaintOnly(t *testing.T) {
	t.Parallel()

	app := NewApp()
	app.SetTheme(LightTheme())
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)

	sNoShadow := NewStyle().Width(80).Height(40).Elevation(ElevationModal).Shadow(BoxShadow{}).Build()
	sDefaultShadow := NewStyle().Width(80).Height(40).Elevation(ElevationModal).Build()
	root := Column(
		Div().ID("wrap-noshadow").Child(Div().Style(sNoShadow)),
		Div().ID("wrap-default").Child(Div().Style(sDefaultShadow)),
	)

	pipe.runSyncFrame(root, 300, 200, 1)
	noShNode := findNodeByID(tree.rootNode(), "wrap-noshadow").children[0]
	defShNode := findNodeByID(tree.rootNode(), "wrap-default").children[0]
	if noShNode.cold != nil || defShNode.cold != nil {
		t.Fatal("static Elevation nodes must keep cold == nil")
	}
	if noShNode.inkBounds != noShNode.bounds {
		t.Fatalf("zero-shadow Elevation inkBounds = %+v, want bounds %+v", noShNode.inkBounds, noShNode.bounds)
	}

	// Switch App theme to Dark and run ONLY Phase 2 (runStylePhase) to inspect dirty flags precisely.
	dark := DarkTheme()
	app.SetTheme(dark)
	tree.rootNode().addInhDirtyMask(inhTheme)
	pipe.runStylePhase(tree.rootNode(), dark, LayoutDirectionLeftToRight, false)

	if noShNode.dirty&dirtyPaint == 0 {
		t.Fatal("Elevation+Shadow({}) must mark dirtyPaint on theme switch")
	}
	if noShNode.dirty&dirtySummary != 0 {
		t.Fatal("Elevation+Shadow({}) must NOT mark redundant dirtySummary on theme switch")
	}
	if defShNode.dirty&(dirtyPaint|dirtySummary) != (dirtyPaint | dirtySummary) {
		t.Fatalf("Elevation without explicit Shadow must mark dirtyPaint|dirtySummary on theme switch, got %v", defShNode.dirty)
	}

	// Finish the frame and verify inkBounds & cold == nil.
	pipe.runSyncFrame(root, 300, 200, 1)
	if noShNode.cold != nil || defShNode.cold != nil {
		t.Fatal("static Elevation nodes became non-nil cold after theme switch")
	}
	if noShNode.inkBounds != noShNode.bounds {
		t.Fatalf("zero-shadow Elevation inkBounds after Dark = %+v, want %+v", noShNode.inkBounds, noShNode.bounds)
	}
	wantDarkModalInk := defShNode.bounds.Union(shadowExtentRect(defShNode.bounds, elevationDarkShadow(ElevationModal)))
	if defShNode.inkBounds != wantDarkModalInk {
		t.Fatalf("default-shadow Elevation inkBounds after Dark = %+v, want %+v", defShNode.inkBounds, wantDarkModalInk)
	}
}

func TestElevationDynamicAndOverlayThemeSwitchOracle(t *testing.T) {
	t.Parallel()

	anchorRef := NewRef()
	dynStyle := NewStyle().Width(90).Height(40).Elevation(ElevationFloating).
		HoverFunc(func(s *StyleBuilder) { s.BorderColor(ColorFocus) }).
		Build()
	dynZeroShadow := NewStyle().Width(90).Height(40).Elevation(ElevationFloating).Shadow(BoxShadow{}).
		HoverFunc(func(s *StyleBuilder) { s.BorderColor(ColorFocus) }).
		Build()
	ovCardStyle := NewStyle().Width(100).Height(50).Elevation(ElevationModal).Build()
	ovDynCardStyle := NewStyle().Width(100).Height(50).Elevation(ElevationFloating).
		HoverFunc(func(s *StyleBuilder) { s.Cursor(CursorPointer) }).
		Build()

	root := Column(
		Div().Ref(anchorRef).ID("dyn-elev").Style(dynStyle),
		Div().ID("dyn-elev-zero-shadow").Style(dynZeroShadow),
		Overlay(OverlaySpec{
			AnchorRef: anchorRef,
			Placement: OverlayBelow,
			Gap:       4,
			Content: func(*Cx) Element {
				return Column(
					Div().ID("ov-static-elev").Style(ovCardStyle),
					Div().ID("ov-dyn-elev").Style(ovDynCardStyle),
				)
			},
		}),
	)

	app := NewApp()
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:                  app,
		Root:                 root,
		Width:                400,
		Height:               300,
		Scale:                1,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	checkTheme := func(name string, th *Theme) {
		t.Helper()
		app.SetTheme(th)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("%s: VerifyIncremental failed: %v", name, err)
		}
		dynNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "dyn-elev")
		dynZeroNode := findNodeByID(hc.win.pipeline.tree.rootNode(), "dyn-elev-zero-shadow")
		ovStatic := findNodeByID(hc.win.pipeline.tree.rootNode(), "ov-static-elev")
		ovDyn := findNodeByID(hc.win.pipeline.tree.rootNode(), "ov-dyn-elev")
		if dynNode == nil || dynZeroNode == nil || ovStatic == nil || ovDyn == nil {
			t.Fatalf("%s: missing expected elevation nodes", name)
		}
		if dynZeroNode.inkBounds != dynZeroNode.bounds {
			t.Fatalf("%s: dyn-elev-zero-shadow inkBounds = %+v, want bounds %+v", name, dynZeroNode.inkBounds, dynZeroNode.bounds)
		}
		var wantFloat, wantModal BoxShadow
		if !th.HighContrast {
			if relativeLuminance(th.SurfaceColor(Surface1).Resolve(th)) < elevationDarkLuminanceThreshold {
				wantFloat = elevationDarkShadow(ElevationFloating)
				wantModal = elevationDarkShadow(ElevationModal)
			} else {
				wantFloat = elevationLightShadow(ElevationFloating)
				wantModal = elevationLightShadow(ElevationModal)
			}
		}
		wantDynInk := dynNode.bounds
		if wantFloat.Color.Resolve(th).A > 0 {
			wantDynInk = wantDynInk.Union(shadowExtentRect(dynNode.bounds, wantFloat))
		}
		if dynNode.inkBounds != wantDynInk {
			t.Fatalf("%s: dyn-elev inkBounds = %+v, want %+v", name, dynNode.inkBounds, wantDynInk)
		}
		wantOvStaticInk := ovStatic.bounds
		if wantModal.Color.Resolve(th).A > 0 {
			wantOvStaticInk = wantOvStaticInk.Union(shadowExtentRect(ovStatic.bounds, wantModal))
		}
		if ovStatic.inkBounds != wantOvStaticInk {
			t.Fatalf("%s: ov-static-elev inkBounds = %+v, want %+v", name, ovStatic.inkBounds, wantOvStaticInk)
		}
		wantOvDynInk := ovDyn.bounds
		if wantFloat.Color.Resolve(th).A > 0 {
			wantOvDynInk = wantOvDynInk.Union(shadowExtentRect(ovDyn.bounds, wantFloat))
		}
		if ovDyn.inkBounds != wantOvDynInk {
			t.Fatalf("%s: ov-dyn-elev inkBounds = %+v, want %+v", name, ovDyn.inkBounds, wantOvDynInk)
		}
	}

	hcTheme := LightTheme()
	hcTheme.HighContrast = true
	checkTheme("Light", LightTheme())
	checkTheme("Dark", DarkTheme())
	checkTheme("HighContrast", hcTheme)
	checkTheme("BackToLight", LightTheme())
}
