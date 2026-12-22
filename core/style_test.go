package core

import (
	"fmt"
	"math"
	"sync"
	"testing"
	"time"
)

func TestStyleBuilderStatesAndGuards(t *testing.T) {
	if !NewStyle().Build().IsZero() {
		t.Fatal("empty NewStyle().Build() must be zero")
	}
	if !StyleWhen(false, NewStyle().Padding(4).Build()).IsZero() {
		t.Fatal("StyleWhen(false) must return zero Style")
	}
	if StyleWhen(true, NewStyle().Padding(4).Build()).IsZero() {
		t.Fatal("StyleWhen(true) must return original Style")
	}

	// Empty state callback must not allocate or attach states table.
	emptyHover := NewStyle().Padding(4).HoverFunc(func(*StyleBuilder) {}).Hover(Style{}).HoverFunc(nil).Build()
	if emptyHover.spec == nil || emptyHover.spec.states != nil {
		t.Fatal("empty hover callbacks must keep spec.states nil")
	}

	// Left-to-right mixing: Hover(s1).HoverFunc(fn2) and HoverFunc(fn1).Hover(s2).
	s1 := NewStyle().Background(RGB(0x111111)).Opacity(0.5).Build()
	s2 := NewStyle().Background(RGB(0x222222)).Build()
	mixed1 := NewStyle().Hover(s1).HoverFunc(func(s *StyleBuilder) {
		s.TextColor(ColorAccent)
	}).Build()
	if mixed1.spec.states.hover.resolveBg(nil) != RGB(0x111111).Resolve(nil) ||
		mixed1.spec.states.hover.opacity != 0.5 ||
		mixed1.spec.states.hover.resolveTextColor(LightTheme()) != ColorAccent.Resolve(LightTheme()) {
		t.Fatalf("Hover.HoverFunc merge mismatch: %+v", mixed1.spec.states.hover)
	}

	mixed2 := NewStyle().HoverFunc(func(s *StyleBuilder) {
		s.Background(RGB(0x111111)).Opacity(0.4)
	}).Hover(s2).Build()
	if mixed2.spec.states.hover.resolveBg(nil) != RGB(0x222222).Resolve(nil) ||
		mixed2.spec.states.hover.opacity != 0.4 {
		t.Fatalf("HoverFunc.Hover merge mismatch: %+v", mixed2.spec.states.hover)
	}

	// No-op HoverFunc on an already built builder must not clone spec.
	reuse := NewStyle().Hover(s1)
	built := reuse.Build()
	sameAfterNoop := reuse.HoverFunc(func(*StyleBuilder) {}).Build()
	if built.spec != sameAfterNoop.spec {
		t.Fatal("no-op HoverFunc after Build should not trigger COW clone")
	}

	// Mutating after Build triggers COW so built stays immutable.
	mutated := reuse.Padding(12).Build()
	if built.spec == mutated.spec || built.spec.core.padding[0] != 0 || mutated.spec.core.padding[0] != 12 {
		t.Fatal("COW clone after Build failed")
	}

	// All 6 state methods and *Func variants.
	allStates := NewStyle().
		Focus(s1).FocusFunc(func(s *StyleBuilder) { s.BorderColor(ColorFocus) }).
		Active(s1).ActiveFunc(func(s *StyleBuilder) { s.ScaleEffect(0.96) }).
		Disabled(s1).DisabledFunc(func(s *StyleBuilder) { s.Opacity(0.4) }).
		Dragging(s1).DraggingFunc(func(s *StyleBuilder) { s.Cursor(CursorGrabbing) }).
		DragOver(s1).DragOverFunc(func(s *StyleBuilder) { s.BorderWidth(2) }).
		Build()
	st := allStates.spec.states
	if st == nil || st.focus == nil || st.active == nil || st.disabled == nil || st.dragging == nil || st.dragOver == nil {
		t.Fatal("expected all interaction state slots to be populated")
	}

	// RotationEffect uses radians consistently.
	rot := NewStyle().RotationEffect(float32(math.Pi / 2)).Build()
	if _, r := rot.spec.core.effects().scale, rot.spec.core.effects().rotation; !almostEqual(r, float32(math.Pi/2), 1e-6) {
		t.Fatalf("RotationEffect radians = %v, want pi/2", r)
	}

	// Defense checks: Build, state methods, Apply(withStates) forbidden inside *Func; retained pointer sealed.
	expectPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s: expected panic", name)
			}
		}()
		fn()
	}

	var leaked *StyleBuilder
	NewStyle().HoverFunc(func(s *StyleBuilder) {
		leaked = s
		expectPanic("Build inside HoverFunc", func() { _ = s.Build() })
		expectPanic("Hover inside HoverFunc", func() { s.Hover(s1) })
		expectPanic("HoverFunc inside HoverFunc", func() { s.HoverFunc(func(*StyleBuilder) {}) })
		expectPanic("Apply with states inside HoverFunc", func() { s.Apply(mixed1) })
		// Applying pure core Style inside *Func is allowed.
		s.Apply(s2)
	})
	expectPanic("use sealed sub-builder after return", func() { leaked.Opacity(0.5) })
	if leaked.active != nil {
		t.Fatal("sealed sub-builder active pointer must be cleared on return")
	}
	expectPanic("nil StyleBuilder", func() { var nilB *StyleBuilder; nilB.Padding(4) })

	// 1. Clearing the sole property in HoverFunc after Build removes the state slot
	//    (yielding zero Style{} when core is empty) without mutating the built Style.
	monoBuilder := NewStyle().HoverFunc(func(s *StyleBuilder) { s.Mono() })
	monoBuilt := monoBuilder.Build()
	if monoBuilt.IsZero() || monoBuilt.spec.states == nil || monoBuilt.spec.states.hover == nil {
		t.Fatal("expected mono hover state slot")
	}
	cleared := monoBuilder.HoverFunc(func(s *StyleBuilder) {
		s.FontFamily(FontFamily{})
	}).Build()
	if !cleared.IsZero() {
		t.Fatalf("expected clearing sole hover property to yield zero Style{}, got %+v", cleared)
	}
	if monoBuilt.spec.states == nil || monoBuilt.spec.states.hover == nil || monoBuilt.spec.states.hover.set[1]&sFontFamily == 0 {
		t.Fatal("clearing after Build mutated previously built Style")
	}

	// 2. Re-entrant access to parent StyleBuilder during *Func is forbidden;
	//    recovering inside the callback keeps flagEditingState set until return.
	reParent := NewStyle().HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x010203)) })
	reParent.HoverFunc(func(s *StyleBuilder) {
		expectPanic("re-entrant parent HoverFunc", func() {
			reParent.HoverFunc(func(inner *StyleBuilder) { inner.Padding(2) })
		})
		// After recovering once inside the callback, parent must still be locked.
		expectPanic("re-entrant parent Padding after recover", func() { reParent.Padding(4) })
		expectPanic("re-entrant parent Hover", func() { reParent.Hover(s1) })
		expectPanic("re-entrant parent Apply", func() { reParent.Apply(s2) })
		expectPanic("re-entrant parent Build", func() { _ = reParent.Build() })
		s.TextColor(ColorAccent)
	})
	reParentBuilt := reParent.Build()
	if reParentBuilt.spec.states.hover.resolveBg(nil) != RGB(0x010203).Resolve(nil) ||
		reParentBuilt.spec.states.hover.resolveTextColor(LightTheme()) != ColorAccent.Resolve(LightTheme()) ||
		reParentBuilt.spec.core.set[0]&sPadding != 0 {
		t.Fatalf("unexpected state after guarded callback: %+v", reParentBuilt.spec.states.hover)
	}

	// 3. Partial write to sub followed by panic (recovered outside) must discard
	//    the partial write, preserve prior snapshots, and reset flagEditingState.
	snap := reParent.Build()
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic to propagate from HoverFunc")
			}
		}()
		reParent.HoverFunc(func(s *StyleBuilder) {
			s.Background(RGB(0xdeadbe))
			reParent.Padding(8) // triggers re-entrant panic mid-callback
		})
	}()
	afterPanic := reParent.Build()
	if afterPanic.spec != snap.spec ||
		afterPanic.spec.states.hover.resolveBg(nil) != RGB(0x010203).Resolve(nil) ||
		snap.spec.states.hover.resolveBg(nil) != RGB(0x010203).Resolve(nil) {
		t.Fatal("partial write leaked or snapshot mutated after recovered panic")
	}
	// Parent builder must be usable again after outer recover.
	resumed := reParent.Padding(10).HoverFunc(func(s *StyleBuilder) {
		s.Background(RGB(0x040506))
	}).Build()
	if resumed.spec.core.padding[0] != 10 ||
		resumed.spec.states.hover.resolveBg(nil) != RGB(0x040506).Resolve(nil) ||
		snap.spec.core.padding[0] != 0 ||
		snap.spec.states.hover.resolveBg(nil) != RGB(0x010203).Resolve(nil) {
		t.Fatal("parent builder did not recover cleanly or mutated prior snapshot")
	}

	// 4. sub.Apply(Style{}) must not trigger COW or clone spec.
	applyNoop := NewStyle().Hover(s1)
	applyBuilt := applyNoop.Build()
	var copiedFlag bool
	var origPtr *resolvedStyle
	applyNoop.HoverFunc(func(s *StyleBuilder) {
		origPtr = s.active
		s.Apply(Style{})
		copiedFlag = s.flags&flagCopyActive != 0
		if s.active != origPtr {
			t.Fatal("sub.Apply(Style{}) unexpectedly cloned sub.active")
		}
	})
	if !copiedFlag || applyNoop.Build().spec != applyBuilt.spec {
		t.Fatal("sub.Apply(Style{}) unexpectedly cleared flagCopyActive or cloned spec")
	}

	// 5. Top-level Apply merges state tables and preserves COW immutability after Build.
	stateSrc := NewStyle().
		Padding(6).
		HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x112233)) }).
		FocusFunc(func(s *StyleBuilder) { s.BorderColor(ColorFocus) }).
		Build()
	dstB := NewStyle().Apply(stateSrc)
	dstBuilt := dstB.Build()
	dstMut := dstB.Apply(NewStyle().HoverFunc(func(s *StyleBuilder) { s.Opacity(0.2) }).Build()).Build()
	if dstBuilt.spec == dstMut.spec ||
		dstBuilt.spec.states.hover.set[0]&sOpacity != 0 ||
		dstMut.spec.states.hover.opacity != 0.2 ||
		dstMut.spec.states.focus == nil {
		t.Fatal("mergeStateTable or post-Build COW failed")
	}
}

func TestStyleBuilderSanitizesNonFiniteAndCoversSetters(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	ninf := float32(math.Inf(-1))

	s := NewStyle().
		Hidden(false).
		Row().Column().RowReverse().ColumnReverse().Grid().
		GridColumns(TrackFixed(100), TrackPercent(50), TrackFraction(1), TrackFitContent(200), TrackMinContent, TrackMaxContent, TrackAuto, TrackMinMax(TrackFixed(10), TrackFraction(1)), TrackRepeat(2, TrackFixed(20))).
		GridRows(TrackRepeatAutoFill(TrackFixed(40))).
		GridColumnCount(3).
		GridAutoRows(TrackFixed(24)).
		GridAutoColumns(TrackPercent(25)).
		GridAutoFlow(GridAutoFlowRowDense).
		JustifyItems(Center).
		GridColumn(1).GridRow(2).GridColumnAuto().GridRowAuto().
		GridColumnSpan(2).GridRowSpan(3).JustifySelf(End).
		LayoutDirection(LayoutDirectionRightToLeft).
		ControlSize(ControlSizeCompact).ControlSize(ControlSize(99)).
		FlexWrap().
		Gap(nan).GapX(inf).GapY(ninf).
		Padding(nan).PaddingX(4).PaddingY(6).PaddingTop(1).PaddingRight(2).PaddingBottom(3).PaddingLeft(4).
		PaddingStart(nan).PaddingEnd(inf).
		Margin(inf).MarginX(2).MarginY(3).MarginTop(1).MarginRight(2).MarginBottom(3).MarginLeft(4).
		MarginStart(ninf).MarginEnd(nan).
		Width(nan).Height(inf).WidthAuto().HeightAuto().Size(10).
		WidthPercent(nan).HeightPercent(50).WidthFull().HeightFull().SizeFull().
		MinWidth(nan).MinHeight(inf).MaxWidth(ninf).MaxHeight(100).MaxWidthNone().MaxHeightNone().
		Grow(nan).Shrink(inf).Basis(ninf).Flex1().
		AlignItems(Center).AlignSelf(Start).AlignContent(SpaceBetween).JustifyContent(SpaceEvenly).
		Absolute().Inset(nan).Top(1).Right(2).Bottom(3).Left(4).
		TopPercent(nan).RightPercent(10).BottomPercent(20).LeftPercent(30).
		InsetStart(nan).InsetStartPercent(inf).InsetEnd(ninf).InsetEndPercent(nan).
		OverflowHidden().OverflowXScroll().OverflowYScroll().OverflowScroll().
		ScrollbarVisibility(ScrollbarVisibilityVisible).ScrollbarVisibility(ScrollbarVisibility(99)).
		Background(ColorSurface).Border(nan, ColorBorder).
		BorderWidth(ninf).BorderTopWidth(nan).BorderRightWidth(inf).BorderBottomWidth(-1).BorderLeftWidth(2).
		BorderStartWidth(nan).BorderEndWidth(-5).
		Radius(nan).Radius(inf).RadiusTopLeft(-2).RadiusTopRight(4).RadiusBottomRight(6).RadiusBottomLeft(8).
		RadiusTopStart(nan).RadiusTopEnd(2).RadiusBottomEnd(3).RadiusBottomStart(4).
		Opacity(nan).ScaleEffect(nan).RotationEffect(inf).EffectOrigin(nan, ninf).
		TextColor(ColorText).FontSize(nan).FontWeight(Semibold).Bold().
		FontFamily(FontFamilies("Inter", FontSansSerif)).FontFamily(FontFamily{}).Mono().
		OverflowWrap(OverflowWrapAnywhere).OverflowWrap(OverflowWrap(99)).
		TextScaleFixed(true).TextRole(TextRoleHeadline).TextRole(TextRole(99)).
		TextAlign(Center).LineHeight(nan).MaxLines(2).Truncate().
		Lang("zh-Hans").Underline(UnderlineSolid).Cursor(CursorPointer).
		Transition(-time.Second).Transition(200 * time.Millisecond).
		Delay(-time.Second).Delay(50 * time.Millisecond).
		Ease(CubicBezier(0.2, 0.8, 0.4, 1.1)).Ease(EaseInOut).Ease(SpringBounce(0.3)).Ease(Linear).
		EnterTiming(Timing{Duration: -time.Second, Delay: -time.Millisecond, Easing: EaseIn}).
		ExitTiming(Timing{Duration: time.Second, Delay: time.Millisecond, Easing: Spring}).
		AnimateLayout().AnimateLayoutAs("card-1").
		Enter(Motion{Opacity: nan, X: inf, Y: ninf, Scale: -1}).
		Exit(Fade).
		Shadow(BoxShadow{Offset: Point{X: nan, Y: inf}, Blur: -5, Spread: ninf, Color: ColorDanger.WithAlpha(0.5)}).
		Elevation(ElevationFloating).Elevation(Elevation(99)).
		Build()

	core := &s.spec.core
	if !isFinite(core.gapX) || !isFinite(core.gapY) || !isFinite(core.opacity) || !isFinite(core.fontSize) || !isFinite(core.lineHeight) {
		t.Fatal("non-finite values leaked into resolvedStyle")
	}
	if core.radii[1] != 4 || core.radii[2] != 6 || core.radii[3] != 8 || core.radii[0] != 0 {
		t.Fatalf("radii sanitization mismatch: %+v", core.radii)
	}
	if core.borderW[3] != 2 || core.borderW[0] != 0 || core.borderW[1] != 0 || core.borderW[2] != 0 {
		t.Fatalf("borderW sanitization mismatch: %+v", core.borderW)
	}
	if sh := core.resolveShadow(DarkTheme()); sh.Blur != 0 || sh.Spread != 0 || sh.Offset != (Point{}) || sh.Color.IsSemantic() {
		t.Fatalf("resolveShadow mismatch: %+v", sh)
	}
	if sc := core.effects(); sc.scale != 1 || sc.rotation != 0 || sc.originX != 0.5 || sc.originY != 0.5 {
		t.Fatalf("effect sanitization mismatch: %+v", sc)
	}
	if core.fontFamily.String() != FontMonospace || core.lang.String() != "zh-Hans" {
		t.Fatalf("interned strings mismatch: font=%q lang=%q", core.fontFamily.String(), core.lang.String())
	}

	// Materialize all color tokens + shadow color.
	dark := DarkTheme()
	core.resolveColorTokens(dark)
	if core.colorTokens != 0 {
		t.Fatalf("colorTokens = %d, want 0 after resolveColorTokens", core.colorTokens)
	}
	if core.bg != dark.Surface.Resolve(dark) || core.borderC != dark.Border.Resolve(dark) || core.textColor != dark.Text.Resolve(dark) {
		t.Fatal("hot color slots were not materialized against dark theme")
	}
	if core.paintRareValues().shadow.Color.IsSemantic() {
		t.Fatal("shadow.Color must be materialized after resolveColorTokens")
	}

	// Preset specs must be non-nil and valid.
	if rowSpec.core.direction != dirRow || colSpec.core.direction != dirColumn || gridSpec.core.direction != dirGrid {
		t.Fatal("preset container specs mismatch")
	}
}

func TestPaintCompatibleAndShadowThreshold(t *testing.T) {
	light := LightTheme()
	dark := DarkTheme()

	a := NewStyle().Background(ColorSurface).BorderColor(ColorBorder).TextColor(ColorText).Build().spec.core
	b := NewStyle().Background(light.Surface).BorderColor(RGB(0xff0000)).TextColor(RGB(0x00ff00)).Cursor(CursorPointer).Underline(UnderlineDashed).Build().spec.core
	if !paintCompatible(&a, &b, light) {
		t.Fatal("pure color/cursor/underline changes ignoring colorTokens must remain paintCompatible")
	}
	if !paintCompatible(nil, nil, light) || paintCompatible(&a, nil, light) {
		t.Fatal("nil paintCompatible check failed")
	}

	// Crossing 0.2 relative luminance threshold with Elevation must return false to recompute inkBounds.
	elevLight := NewStyle().Elevation(ElevationFloating).Background(ColorSurface).Build().spec.core
	elevDark := NewStyle().Elevation(ElevationFloating).Background(RGB(0x111111)).Build().spec.core
	if paintCompatible(&elevLight, &elevDark, light) {
		t.Fatal("Elevation crossing 0.2 luminance threshold must not be paintCompatible")
	}
	elevSame := NewStyle().Elevation(ElevationFloating).Background(RGB(0xf0f0f0)).Build().spec.core
	if !paintCompatible(&elevLight, &elevSame, light) {
		t.Fatal("Elevation staying on light side should remain paintCompatible")
	}
	if !paintCompatible(&elevDark, &elevDark, dark) {
		t.Fatal("identical elevated style must be paintCompatible")
	}

	// Non-paint attribute change breaks paintCompatible.
	pad := NewStyle().Background(ColorSurface).Padding(8).Build().spec.core
	if paintCompatible(&a, &pad, light) {
		t.Fatal("layout property change must break paintCompatible")
	}

	// Semantic shadow color matches materialized literal shadow in the same theme.
	shSem := NewStyle().Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 6, Color: ColorDanger.ScaleAlpha(0.5)}).Build().spec.core
	shLit := NewStyle().Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 6, Color: dark.Danger.ScaleAlpha(0.5).Resolve(dark).Color()}).Build().spec.core
	if !paintCompatible(&shSem, &shLit, dark) {
		t.Fatal("matching semantic and literal shadows must be paintCompatible")
	}
	shDiffColor := NewStyle().Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 6, Color: ColorAccent}).Build().spec.core
	if paintCompatible(&shSem, &shDiffColor, dark) {
		t.Fatal("different shadow colors must not be paintCompatible")
	}
	shDiffBlur := NewStyle().Shadow(BoxShadow{Offset: Point{Y: 2}, Blur: 12, Color: dark.Danger.ScaleAlpha(0.5).Resolve(dark).Color()}).Build().spec.core
	if paintCompatible(&shSem, &shDiffBlur, dark) {
		t.Fatal("different shadow blur must not be paintCompatible")
	}
	// nil safety on resolveColorTokens.
	var nilStyle *resolvedStyle
	nilStyle.resolveColorTokens(dark)
}

func TestPaintBindingsAndZeroReflectionNilGuard(t *testing.T) {
	var nilColor *State[Color]
	var nilFloat *State[float32]
	if !(PaintBindings{
		Background:     nilColor,
		BorderColor:    nilColor,
		TextColor:      nilColor,
		Opacity:        nilFloat,
		ScaleEffect:    nilFloat,
		RotationEffect: nilFloat,
	}).isEmpty() {
		t.Fatal("PaintBindings with typed-nil sources must report isEmpty")
	}

	// Must not panic when evaluating typed-nil sources.
	var dst resolvedStyle
	evalPaintBindings(nil, DarkTheme(), PaintBindings{
		Background:     nilColor,
		BorderColor:    nilColor,
		TextColor:      nilColor,
		Opacity:        nilFloat,
		ScaleEffect:    nilFloat,
		RotationEffect: nilFloat,
	}, &dst)
	if dst.set != ([2]uint64{}) {
		t.Fatal("typed-nil PaintBindings must not mutate dst")
	}

	bg := NewState(ColorAccent)
	bc := NewState(ColorBorder)
	tc := NewState(ColorText)
	op := NewState(float32(0.75))
	sc := NewState(float32(1.25))
	rot := NewState(float32(math.Pi / 4))
	dark := DarkTheme()
	app := newApp()
	cx := newCx(app)

	evalPaintBindings(cx, dark, PaintBindings{
		Background:     bg,
		BorderColor:    bc,
		TextColor:      tc,
		Opacity:        op,
		ScaleEffect:    sc,
		RotationEffect: rot,
		Style: func(_ FrameClock, s *PaintStyleBuilder) {
			s.Background(ColorDanger).BorderColor(ColorSuccess).TextColor(ColorWarning).
				Opacity(0.5).ScaleEffect(0.8).RotationEffect(float32(math.Pi / 3)).Underline(UnderlineDotted)
		},
	}, &dst)

	if dst.colorTokens != 0 {
		t.Fatalf("evalPaintBindings left unmaterialized colorTokens=%d", dst.colorTokens)
	}
	if dst.bg != ColorDanger.Resolve(dark) || dst.borderC != ColorSuccess.Resolve(dark) || dst.textColor != ColorWarning.Resolve(dark) {
		t.Fatal("PaintBindings.Style colors did not override and materialize")
	}
	if dst.opacity != 0.5 || dst.underline != UnderlineDotted {
		t.Fatalf("PaintBindings opacity/underline mismatch: %v %v", dst.opacity, dst.underline)
	}
	if ef := dst.effects(); ef.scale != 0.8 || !almostEqual(ef.rotation, float32(math.Pi/3), 1e-6) {
		t.Fatalf("PaintBindings effects mismatch: %+v", ef)
	}
	evalPaintBindings(cx, dark, PaintBindings{}, nil)
}

func TestPartStyleMatrixAndComponentStyles(t *testing.T) {
	scopeBase := NewStyle().Padding(4).Background(RGB(0x010101)).
		HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x101010)) }).
		DisabledFunc(func(s *StyleBuilder) { s.Opacity(0.3) }).
		Build()
	instBase := NewStyle().Padding(8).
		HoverFunc(func(s *StyleBuilder) { s.TextColor(RGB(0x202020)) }).
		Build()
	scopeSel := NewStyle().Background(RGB(0x303030)).
		HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x404040)) }).
		Build()
	instSel := NewStyle().BorderWidth(1).
		FocusFunc(func(s *StyleBuilder) { s.BorderColor(ColorFocus) }).
		ActiveFunc(func(s *StyleBuilder) { s.ScaleEffect(0.98) }).
		DraggingFunc(func(s *StyleBuilder) { s.Cursor(CursorGrabbing) }).
		DragOverFunc(func(s *StyleBuilder) { s.BorderColor(ColorAccent) }).
		Build()

	scope := PartStyle{Base: scopeBase, Selected: scopeSel}
	inst := PartStyle{Base: instBase, Selected: instSel}

	// Tabs selected tab: skips Base.Hover while keeping Selected.Hover, and skips Disabled when PartSkipDisabled is set.
	res := PreparePartStyle(scope, inst, PartSelected|PartNoSelectedBaseHover|PartSkipDisabled)
	if res.IsZero() {
		t.Fatal("expected non-zero merged PartStyle")
	}
	if res.spec.core.padding[0] != 8 || res.spec.core.resolveBg(nil) != RGB(0x303030).Resolve(nil) || res.spec.core.borderW[0] != 1 {
		t.Fatalf("PartStyle core precedence mismatch: %+v", res.spec.core)
	}
	if res.spec.states.hover == nil || res.spec.states.hover.resolveBg(nil) != RGB(0x404040).Resolve(nil) {
		t.Fatal("Selected.Hover must be kept")
	}
	if res.spec.states.hover.set[0]&sTextColor != 0 {
		t.Fatal("inst.Base.Hover must be skipped under PartNoSelectedBaseHover")
	}
	if res.spec.states.disabled != nil {
		t.Fatal("Disabled must be skipped under PartSkipDisabled")
	}
	if res.spec.states.focus == nil || res.spec.states.active == nil || res.spec.states.dragging == nil || res.spec.states.dragOver == nil {
		t.Fatal("expected remaining interaction states to merge")
	}

	// Checked < Selected < Highlighted precedence.
	chk := NewStyle().Background(RGB(0xaaaaaa)).Build()
	hl := NewStyle().Background(RGB(0xbbbbbb)).Build()
	layered := PreparePartStyle(
		PartStyle{Base: scopeBase, Checked: chk, Selected: scopeSel, Highlighted: hl},
		PartStyle{},
		PartChecked|PartSelected|PartHighlighted,
	)
	if layered.spec.core.resolveBg(nil) != RGB(0xbbbbbb).Resolve(nil) {
		t.Fatal("Highlighted must override Selected and Checked")
	}

	// ComponentStyles immutability handle and nil safety.
	var nilCS *ComponentStyles
	if !nilCS.Options().Tooltip.IsZero() {
		t.Fatal("nil ComponentStyles.Options() must return zero")
	}
	opts := ComponentStylesOptions{
		Tooltip:     scopeBase,
		Tab:         scope,
		CheckboxBox: inst,
	}
	cs := NewComponentStyles(opts)
	got := cs.Options()
	if got.Tooltip.spec != scopeBase.spec || got.Tab.Base.spec != scopeBase.spec || got.CheckboxBox.Base.spec != instBase.spec {
		t.Fatal("ComponentStyles.Options() mismatch")
	}
}

func TestStyleChainOverflowAndInternerSlowPaths(t *testing.T) {
	// styleChain cap=2 fast path and >=3 overflow slow path.
	s1 := NewStyle().PaddingTop(1).Build()
	s2 := NewStyle().PaddingRight(2).Build()
	s3 := NewStyle().PaddingBottom(3).Build()
	s4 := NewStyle().PaddingLeft(4).Build()

	var c, same, diff styleChain
	c.appendStyle(Style{})
	c.appendStyle(s1)
	if c.s0 != s1.spec || c.s1 != nil || c.more != nil {
		t.Fatal("styleChain must skip empty Style and avoid holes")
	}
	c.appendStyle(s2)
	c.appendStyle(s3)
	c.appendStyle(s4)
	if c.more == nil || len(*c.more) != 2 {
		t.Fatalf("expected more slice of len 2, got %v", c.more)
	}
	same.appendSpec(s1.spec)
	same.appendSpec(s2.spec)
	same.appendSpec(s3.spec)
	same.appendSpec(s4.spec)
	diff.appendSpec(s1.spec)
	diff.appendSpec(s2.spec)
	diff.appendSpec(s3.spec)
	diff.appendSpec(s1.spec)

	if !c.equal(same) || c.equal(diff) {
		t.Fatal("styleChain.equal mismatch on overflow path")
	}
	emptySlice := []*styleSpec{}
	emptyWithPtr := styleChain{s0: s1.spec, more: &emptySlice}
	emptyWithNil := styleChain{s0: s1.spec}
	if !emptyWithPtr.equal(emptyWithNil) {
		t.Fatal("styleChain.equal must treat nil and empty more slice identically")
	}
	var nilChain *styleChain
	var dst resolvedStyle
	nilChain.foldCore(&dst)
	withNilElem := []*styleSpec{s3.spec, nil, s4.spec}
	cNilElem := styleChain{s0: s1.spec, s1: s2.spec, more: &withNilElem}
	cNilElem.foldCore(&dst)
	if dst.padding != [4]float32{1, 2, 3, 4} {
		t.Fatalf("styleChain.foldCore with nil elem = %+v, want [1 2 3 4]", dst.padding)
	}

	// familyInterner cap / cap+1 overflow returns 0.
	fi := newFamilyInterner(5)
	id5 := fi.intern("custom-five")
	if id5 == 0 || fi.lookup(id5) != "custom-five" {
		t.Fatalf("expected 5th entry to intern, got id=%d", id5)
	}
	if fi.intern("custom-five") != id5 {
		t.Fatal("repeated intern must return existing id")
	}
	if overflow := fi.intern("custom-six"); overflow != 0 {
		t.Fatalf("expected familyInterner overflow to return 0, got %d", overflow)
	}
	if fi.intern("") != 0 || fi.lookup(0) != "" || fi.lookup(99) != "" {
		t.Fatal("familyInterner boundary lookup mismatch")
	}

	// langInterner cap / cap+1 overflow returns 0.
	li := newLangInterner(2)
	l1 := li.intern("en")
	l2 := li.intern("ja")
	if l1 == 0 || l2 == 0 || li.intern("en") != l1 || li.lookup(l2) != "ja" {
		t.Fatal("langInterner basic intern/lookup failed")
	}
	if overflow := li.intern("ko"); overflow != 0 {
		t.Fatalf("expected langInterner overflow to return 0, got %d", overflow)
	}
	if li.intern("") != 0 || li.lookup(0) != "" || li.lookup(99) != "" {
		t.Fatal("langInterner boundary lookup mismatch")
	}
}

func TestInternersConcurrentRace(t *testing.T) {
	fi := newFamilyInterner(12)
	li := newLangInterner(8)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 20 {
				fam := fmt.Sprintf("font-%d-%d", worker%4, i%10)
				id := fi.intern(fam)
				if id != 0 && fi.lookup(id) != fam {
					t.Errorf("family lookup mismatch for id=%d", id)
				}
				tag := fmt.Sprintf("l-%d-%d", worker%4, i%10)
				lid := li.intern(tag)
				if lid != 0 && li.lookup(lid) != tag {
					t.Errorf("lang lookup mismatch for id=%d", lid)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestEasingAndGridErrorBranches(t *testing.T) {
	if CubicBezier(float32(math.NaN()), 0, 1, 1) != EaseOut {
		t.Fatal("CubicBezier NaN must fall back to EaseOut")
	}
	if SpringBounce(float32(math.Inf(1))) != SpringBounce(0) {
		t.Fatal("SpringBounce +Inf must treat bounce as 0")
	}
	if SpringBounce(5) != SpringBounce(0.9) || SpringBounce(-1) != SpringBounce(0) {
		t.Fatal("SpringBounce clamp mismatch")
	}
	if EaseOut.preset() != easeOutPreset || CubicBezier(0.1, 0.2, 0.3, 0.4).preset() != easeCustom {
		t.Fatal("Easing.preset mismatch")
	}

	// Grid invalid and overflow branches.
	if bad := TrackFixed(-1); bad.errMsg() == "" {
		t.Fatal("TrackFixed(-1) should be invalid")
	}
	if bad := TrackPercent(-1); bad.errMsg() == "" {
		t.Fatal("TrackPercent(-1) should be invalid")
	}
	if bad := TrackFraction(-1); bad.errMsg() == "" {
		t.Fatal("TrackFraction(-1) should be invalid")
	}
	if bad := TrackFitContent(-1); bad.errMsg() == "" {
		t.Fatal("TrackFitContent(-1) should be invalid")
	}
	if bad := TrackMinMax(TrackFraction(1), TrackFixed(10)); bad.errMsg() == "" {
		t.Fatal("TrackMinMax with fraction min should be invalid")
	}
	if bad := TrackMinMax(TrackFixed(20), TrackFixed(10)); bad.errMsg() == "" {
		t.Fatal("TrackMinMax with min > max should be invalid")
	}
	if bad := TrackRepeat(0, TrackFixed(10)); bad.errMsg() == "" {
		t.Fatal("TrackRepeat(0) should be invalid")
	}
	if bad := TrackRepeatAutoFit(TrackFraction(1)); bad.errMsg() == "" {
		t.Fatal("TrackRepeatAutoFit(fr) should be invalid")
	}
	if list := buildGridTemplateTracks("GridColumns", []GridTrack{
		TrackRepeatAutoFill(TrackFixed(10)),
		TrackRepeatAutoFit(TrackFixed(10)),
	}); list.Error() == "" {
		t.Fatal("two auto-repeats should fail")
	}
	if list := buildGridColumnCount(0); list.Error() == "" {
		t.Fatal("GridColumnCount(0) should fail")
	}
	if list := buildGridAutoTrack("GridAutoRows", TrackRepeat(2, TrackFixed(10))); list.Error() == "" {
		t.Fatal("GridAutoRows with repeat should fail")
	}
	if encodeGridLine(-1) != gridPlacementInvalid || encodeGridSpan(0) != gridPlacementInvalid {
		t.Fatal("grid placement validation mismatch")
	}
	// Overflow > gridTrackInlineCap (8).
	many := make([]GridTrack, 10)
	for i := range many {
		many[i] = TrackFixed(float32(i + 10))
	}
	if list := buildGridTemplateTracks("GridColumns", many); list.Error() != "" {
		t.Fatalf("10 valid fixed tracks failed: %s", list.Error())
	}
	if bad := TrackRepeat(1, many...); bad.errMsg() != "" {
		t.Fatalf("repeat of 10 valid fixed tracks failed: %s", bad.errMsg())
	}
	// subStack boundary: cap = gridTrackInlineCap (8) and cap+1 (9).
	if list := buildGridTemplateTracks("GridColumns", []GridTrack{TrackRepeat(1, many[:gridTrackInlineCap]...)}); list.Error() != "" || list.IsEmpty() {
		t.Fatalf("repeat of %d tracks failed: err=%q empty=%v", gridTrackInlineCap, list.Error(), list.IsEmpty())
	}
	if list := buildGridTemplateTracks("GridColumns", []GridTrack{TrackRepeat(1, many[:gridTrackInlineCap+1]...)}); list.Error() != "" || list.IsEmpty() {
		t.Fatalf("repeat of %d tracks failed: err=%q empty=%v", gridTrackInlineCap+1, list.Error(), list.IsEmpty())
	}
}

func TestResolvedStyleApplyMergesRareAndMotionGroups(t *testing.T) {
	dark := DarkTheme()
	base := NewStyle().
		Hidden(false).Row().FlexWrap().Gap(4).Padding(2).Margin(1).
		Width(100).Height(50).MinWidth(20).MinHeight(10).MaxWidth(200).MaxHeight(100).
		Grow(1).Shrink(0).Basis(10).
		AlignItems(Start).AlignSelf(Center).AlignContent(SpaceAround).JustifyContent(SpaceBetween).
		Absolute().Inset(4).OverflowHidden().ScrollbarVisibilityX(ScrollbarVisibilityHidden).
		LayoutDirection(LayoutDirectionLeftToRight).
		Background(ColorSurface).Border(1, ColorBorder).Radius(4).Opacity(0.8).
		TextColor(ColorText).FontSize(14).FontWeight(Regular).TextAlign(Start).
		LineHeight(1.2).MaxLines(2).Truncate().Underline(UnderlineSolid).
		Cursor(CursorDefault).Transition(100*time.Millisecond).Delay(10*time.Millisecond).
		Ease(EaseIn).Lang("en").
		FontFamily(FontFamilies(FontSansSerif)).OverflowWrap(OverflowWrapNormal).
		TextScaleFixed(false).TextRole(TextRoleBody).
		PaddingStart(4).MarginStart(2).BorderStartWidth(1).InsetStart(3).
		GridColumns(TrackFixed(50)).GridRows(TrackFixed(30)).
		GridAutoRows(TrackAuto).GridAutoColumns(TrackAuto).
		GridColumn(0).GridRow(0).GridColumnSpan(1).GridRowSpan(1).
		GridAutoFlow(GridAutoFlowRow).JustifyItems(Start).JustifySelf(Start).
		ControlSize(ControlSizeRegular).
		Shadow(BoxShadow{Blur: 4, Color: ColorScrim.ScaleAlpha(0.5)}).
		Elevation(ElevationRaised).RadiusTopStart(2).
		ScaleEffect(1.1).RotationEffect(0.2).EffectOrigin(0.2, 0.3).
		EnterTiming(Timing{Duration: 100 * time.Millisecond}).
		ExitTiming(Timing{Duration: 150 * time.Millisecond}).
		Enter(Motion{Opacity: 0, Y: 4}).Exit(Fade).AnimateLayoutAs("item-a").
		Build()

	override := NewStyle().
		Hidden(true).Column().FlexWrap().GapX(8).GapY(12).PaddingTop(6).MarginBottom(5).
		Width(120).Height(60).MinWidth(30).MinHeight(15).MaxWidth(240).MaxHeight(120).
		Grow(2).Shrink(1).Basis(20).
		AlignItems(Center).AlignSelf(End).AlignContent(SpaceEvenly).JustifyContent(Center).
		Absolute().Top(8).OverflowScroll().ScrollbarVisibilityY(ScrollbarVisibilityVisible).
		LayoutDirection(LayoutDirectionRightToLeft).
		Background(RGB(0x123456)).BorderColor(ColorDanger.WithAlpha(0.5)).BorderTopWidth(2).
		RadiusTopLeft(8).Opacity(0.5).
		TextColor(ColorAccent.ScaleAlpha(0.7)).FontSize(16).FontWeight(Bold).TextAlign(End).
		LineHeight(1.5).MaxLines(4).Truncate().Underline(UnderlineDashed).
		Cursor(CursorPointer).Transition(200*time.Millisecond).Delay(20*time.Millisecond).
		Ease(CubicBezier(0.2, 0.3, 0.4, 0.5)).Lang("ja").
		FontFamily(FontFamilies(FontMonospace)).OverflowWrap(OverflowWrapBreakWord).
		TextScaleFixed(true).TextRole(TextRoleTitle).
		PaddingEnd(9).MarginEnd(7).BorderEndWidth(3).InsetEnd(6).
		GridColumns(TrackFraction(1)).GridRows(TrackFraction(2)).
		GridAutoRows(TrackFixed(20)).GridAutoColumns(TrackFixed(40)).
		GridColumn(2).GridRow(3).GridColumnSpan(2).GridRowSpan(2).
		GridAutoFlow(GridAutoFlowColumnDense).JustifyItems(End).JustifySelf(Center).
		ControlSize(ControlSizeLarge).
		Shadow(BoxShadow{Blur: 8, Color: ColorDanger.WithAlpha(0.4)}).
		Elevation(ElevationModal).RadiusBottomEnd(6).
		ScaleEffect(0.9).RotationEffect(0.5).EffectOrigin(0.5, 0.5).
		EnterTiming(Timing{Duration: 200 * time.Millisecond}).
		ExitTiming(Timing{Duration: 250 * time.Millisecond}).
		Enter(Motion{Opacity: 0.2, X: 8}).Exit(Motion{Y: -4}).AnimateLayoutAs("item-b").
		Build()

	merged := base.spec.core
	merged.apply(&override.spec.core)

	// Literal background must clear bg token slot from base's ColorSurface.
	if merged.colorTokens.get(colorTokenSlotBg) != colorTokenLiteral {
		t.Fatalf("literal background override left stale bg token: %d", merged.colorTokens.get(colorTokenSlotBg))
	}
	if merged.resolveBg(dark) != RGB(0x123456).Resolve(dark) {
		t.Fatalf("merged bg mismatch: %+v", merged.resolveBg(dark))
	}
	if !almostEqual(merged.resolveBorderColor(dark).A, 0.5, 1e-6) {
		t.Fatalf("merged borderC WithAlpha mismatch: %+v", merged.resolveBorderColor(dark))
	}
	if !almostEqual(merged.resolveTextColor(dark).A, dark.Accent.Resolve(dark).A*0.7, 1e-6) {
		t.Fatalf("merged textColor ScaleAlpha mismatch: %+v", merged.resolveTextColor(dark))
	}
	if merged.padding != [4]float32{6, 2, 2, 2} || merged.margin != [4]float32{1, 1, 5, 1} {
		t.Fatalf("merged box sides mismatch: pad=%+v mar=%+v", merged.padding, merged.margin)
	}
	if merged.layoutRareValues().gridColumn != 3 || merged.layoutRareValues().controlSize != ControlSizeLarge {
		t.Fatalf("merged layoutRare mismatch: %+v", merged.layoutRareValues())
	}
	if merged.paintRareValues().elevation != ElevationModal || merged.paintRareValues().radiiLogical[2] != 6 {
		t.Fatalf("merged paintRare mismatch: %+v", merged.paintRareValues())
	}
	if merged.motionValues().layoutKey != "item-b" || merged.effects().rotation != 0.5 {
		t.Fatalf("merged motion mismatch: %+v", merged.motionValues())
	}

	// Verify sDefaultBg never overrides an explicit sBg.
	var defStyle resolvedStyle
	defStyle.bg, _ = encodeColorSlot(RGB(0xabcdef))
	defStyle.set[0] = sDefaultBg
	merged.apply(&defStyle)
	if merged.resolveBg(dark) != RGB(0x123456).Resolve(dark) {
		t.Fatal("sDefaultBg must not overwrite explicit sBg")
	}
	var empty resolvedStyle
	empty.apply(&defStyle)
	if empty.resolveBg(dark) != RGB(0xabcdef).Resolve(dark) {
		t.Fatal("sDefaultBg should fill unset background")
	}

	// Canonical sentinel invariants for semantic colors inside resolvedStyle.
	var sem resolvedStyle
	sem.setBg(ColorDanger.WithAlpha(0.3))
	if sem.bg.G != 0 || sem.bg.B != 0 || sem.bg.R != 1 || !almostEqual(sem.bg.A, 0.3, 1e-6) {
		t.Fatalf("WithAlpha sentinel mismatch: %+v", sem.bg)
	}
	sem.setBorderColor(ColorBorder.ScaleAlpha(0.6))
	if sem.borderC.G != 0 || sem.borderC.B != 0 || sem.borderC.R != 2 || !almostEqual(sem.borderC.A, 0.6, 1e-6) {
		t.Fatalf("ScaleAlpha sentinel mismatch: %+v", sem.borderC)
	}
	sem.setTextColor(ColorText)
	if sem.textColor != (ResolvedColor{}) {
		t.Fatalf("keep-alpha sentinel mismatch: %+v", sem.textColor)
	}
}
