package core

import (
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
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
		EnterTiming(Timing{}.Duration(-time.Second).Delay(-time.Millisecond).Ease(EaseIn)).
		ExitTiming(Timing{}.Duration(time.Second).Delay(time.Millisecond).Ease(Spring)).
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
	if bad := TrackMinMax(TrackPercent(60), TrackPercent(20)); bad.errMsg() == "" || !strings.Contains(bad.errMsg(), "60%") || !strings.Contains(bad.errMsg(), "20%") || strings.Contains(bad.errMsg(), "6000%") {
		t.Fatalf("TrackMinMax(60%%, 20%%) err = %q, want 60%% and 20%% without 6000%%", bad.errMsg())
	}
	if bad := TrackMinMax(TrackPercent(1e37), TrackPercent(5e36)); bad.errMsg() == "" || strings.Contains(bad.errMsg(), "+Inf%") {
		t.Fatalf("TrackMinMax(1e37%%, 5e36%%) err = %q, must not overflow to +Inf%%", bad.errMsg())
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
		Shadow(BoxShadow{Blur: 4, Color: ColorScrim.ScaleAlpha(0.5)}).
		Elevation(ElevationRaised).RadiusTopStart(2).
		ScaleEffect(1.1).RotationEffect(0.2).EffectOrigin(0.2, 0.3).
		EnterTiming(Timing{}.Duration(100 * time.Millisecond)).
		ExitTiming(Timing{}.Duration(150 * time.Millisecond)).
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
		Shadow(BoxShadow{Blur: 8, Color: ColorDanger.WithAlpha(0.4)}).
		Elevation(ElevationModal).RadiusBottomEnd(6).
		ScaleEffect(0.9).RotationEffect(0.5).EffectOrigin(0.5, 0.5).
		EnterTiming(Timing{}.Duration(200 * time.Millisecond)).
		ExitTiming(Timing{}.Duration(250 * time.Millisecond)).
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
	if merged.layoutRareValues().gridColumn != 3 {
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

func TestShadowExtentRectExtremeClampAndUnionInvariant(t *testing.T) {
	t.Parallel()
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	// sanitizeBoxShadow clamps Offset/Spread to [-1e6, 1e6] and Blur to [0, 1e6].
	hi := NewStyle().Shadow(BoxShadow{
		Offset: Point{X: 1e38, Y: -1e38},
		Blur:   1e38,
		Spread: 1e38,
		Color:  Black,
	}).Build().spec.core.resolveShadow(nil)
	if hi.Offset.X != maxShadowMetric || hi.Offset.Y != -maxShadowMetric ||
		hi.Blur != maxShadowMetric || hi.Spread != maxShadowMetric {
		t.Fatalf("positive/negative extreme BoxShadow clamp mismatch: %+v", hi)
	}

	lo := NewStyle().Shadow(BoxShadow{
		Offset: Point{X: nan, Y: posInf},
		Blur:   -5,
		Spread: -1e38,
		Color:  Black,
	}).Build().spec.core.resolveShadow(nil)
	if lo.Offset != (Point{}) || lo.Blur != 0 || lo.Spread != -maxShadowMetric {
		t.Fatalf("NaN/negative BoxShadow clamp mismatch: %+v", lo)
	}

	infBlur := NewStyle().Shadow(BoxShadow{Blur: posInf, Spread: negInf, Color: Black}).Build().spec.core.resolveShadow(nil)
	if infBlur.Blur != 0 || infBlur.Spread != 0 {
		t.Fatalf("non-finite Blur/Spread mismatch: %+v", infBlur)
	}

	// Non-finite input bounds return empty Rect{}.
	if got := shadowExtentRect(Rect{X: nan, Y: 0, Width: 10, Height: 10}, hi); got != (Rect{}) {
		t.Fatalf("non-finite bounds shadowExtentRect = %+v, want zero", got)
	}
	// Non-finite shadow or overly negative spread collapsing box returns empty Rect{}.
	if got := shadowExtentRect(Rect{Width: 10, Height: 10}, BoxShadow{Blur: posInf}); got != (Rect{}) {
		t.Fatalf("+Inf shadow shadowExtentRect = %+v, want zero", got)
	}
	if got := shadowExtentRect(Rect{Width: 10, Height: 10}, BoxShadow{Spread: -50}); got != (Rect{}) {
		t.Fatalf("collapsed shadow shadowExtentRect = %+v, want zero", got)
	}

	// Large coordinates clamp both sides to [-1e18, 1e18] and remain finite under Union/Intersect.
	huge := Rect{X: -2e18, Y: -2e18, Width: 4e18, Height: 4e18}
	clamped := shadowExtentRect(huge, BoxShadow{Blur: 10, Spread: 5})
	if !isFinite(clamped.X) || !isFinite(clamped.Y) || !isFinite(clamped.Width) || !isFinite(clamped.Height) {
		t.Fatalf("clamped shadowExtentRect is non-finite: %+v", clamped)
	}
	if clamped.X != float32(-maxShadowExtentCoord) || clamped.Y != float32(-maxShadowExtentCoord) ||
		clamped.Width != float32(2*maxShadowExtentCoord) || clamped.Height != float32(2*maxShadowExtentCoord) {
		t.Fatalf("clamped shadowExtentRect bounds = %+v", clamped)
	}
	normal := Rect{X: 10, Y: 20, Width: 100, Height: 50}
	unioned := normal.Union(clamped)
	intersected := normal.Intersect(clamped)
	if !isFinite(unioned.Width) || !isFinite(unioned.Height) || intersected != normal {
		t.Fatalf("Union/Intersect after clamp invalid: union=%+v inter=%+v", unioned, intersected)
	}

	// Box completely beyond +maxShadowExtentCoord collapses to empty after clamping,
	// and node bounds Union still preserves n.bounds.
	farRight := Rect{X: 2e18, Y: 0, Width: 100, Height: 50}
	if got := shadowExtentRect(farRight, BoxShadow{Blur: 4}); got != (Rect{}) {
		t.Fatalf("out-of-range collapsed shadowExtentRect = %+v, want zero", got)
	}
	if keep := farRight.Union(shadowExtentRect(farRight, BoxShadow{Blur: 4})); keep != farRight {
		t.Fatalf("Union fallback failed to preserve node bounds: got %+v want %+v", keep, farRight)
	}
}

func TestStyleBuilderNonNegativeSanitizationAndSignedPreservation(t *testing.T) {
	t.Parallel()
	nan := float32(math.NaN())
	posInf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))
	negZero := float32(math.Copysign(0, -1))

	assertPlusZero := func(label string, v float32) {
		t.Helper()
		if v != 0 || math.Signbit(float64(v)) {
			t.Fatalf("%s = %v, want +0", label, v)
		}
	}

	// All 27 non-negative setters tested in non-overlapping independent groups so
	// no setter silently overwrites another before assertion (D3612 anti-false-green).
	for _, bad := range []float32{-12, negZero, nan, posInf, negInf} {
		// Group 1: Gap(bad).
		gAll := &NewStyle().Gap(bad).Build().spec.core
		assertPlusZero("Gap.gapX", gAll.gapX)
		assertPlusZero("Gap.gapY", gAll.gapY)
		if gAll.set[0]&(sGapX|sGapY) != (sGapX | sGapY) {
			t.Fatalf("bad=%v Gap dropped bits: %x", bad, gAll.set[0])
		}

		// Group 2: GapX(bad) and GapY(bad).
		gXY := &NewStyle().GapX(bad).GapY(bad).Build().spec.core
		assertPlusZero("GapX", gXY.gapX)
		assertPlusZero("GapY", gXY.gapY)
		if gXY.set[0]&(sGapX|sGapY) != (sGapX | sGapY) {
			t.Fatalf("bad=%v GapX/GapY dropped bits: %x", bad, gXY.set[0])
		}

		// Group 3: Padding(bad).
		pAll := &NewStyle().Padding(bad).Build().spec.core
		for i, p := range pAll.padding {
			assertPlusZero(fmt.Sprintf("Padding[%d]", i), p)
		}
		if pAll.set[0]&sPadding != sPadding {
			t.Fatalf("bad=%v Padding dropped bits: %x", bad, pAll.set[0])
		}

		// Group 4: PaddingX(bad) and PaddingY(bad).
		pXY := &NewStyle().PaddingX(bad).PaddingY(bad).Build().spec.core
		for i, p := range pXY.padding {
			assertPlusZero(fmt.Sprintf("PaddingXY[%d]", i), p)
		}
		if pXY.set[0]&sPadding != sPadding {
			t.Fatalf("bad=%v PaddingX/PaddingY dropped bits: %x", bad, pXY.set[0])
		}

		// Group 5: PaddingTop/Right/Bottom/Left/Start/End(bad).
		pSides := &NewStyle().
			PaddingTop(bad).PaddingRight(bad).PaddingBottom(bad).PaddingLeft(bad).
			PaddingStart(bad).PaddingEnd(bad).
			Build().spec.core
		for i, p := range pSides.padding {
			assertPlusZero(fmt.Sprintf("PaddingSide[%d]", i), p)
		}
		pLR := pSides.layoutRareValues()
		assertPlusZero("PaddingStart", pLR.paddingLogical[0])
		assertPlusZero("PaddingEnd", pLR.paddingLogical[1])
		if pSides.set[0]&sPadding != sPadding || pSides.set[1]&(sPadStart|sPadEnd) != (sPadStart|sPadEnd) {
			t.Fatalf("bad=%v Padding sides dropped bits: %x %x", bad, pSides.set[0], pSides.set[1])
		}

		// Group 6: Width(bad) and Height(bad).
		wh := &NewStyle().Width(bad).Height(bad).Build().spec.core
		if wh.width.kind != lenPx || wh.height.kind != lenPx {
			t.Fatalf("bad=%v Width/Height kind mismatch: %+v %+v", bad, wh.width, wh.height)
		}
		assertPlusZero("Width", wh.width.v)
		assertPlusZero("Height", wh.height.v)
		if wh.set[0]&(sWidth|sHeight) != (sWidth | sHeight) {
			t.Fatalf("bad=%v Width/Height dropped bits: %x", bad, wh.set[0])
		}

		// Group 7: Size(bad).
		sz := &NewStyle().Size(bad).Build().spec.core
		if sz.width.kind != lenPx || sz.height.kind != lenPx {
			t.Fatalf("bad=%v Size kind mismatch: %+v %+v", bad, sz.width, sz.height)
		}
		assertPlusZero("Size.width", sz.width.v)
		assertPlusZero("Size.height", sz.height.v)
		if sz.set[0]&(sWidth|sHeight) != (sWidth | sHeight) {
			t.Fatalf("bad=%v Size dropped bits: %x", bad, sz.set[0])
		}

		// Group 8: WidthPercent(bad) and HeightPercent(bad).
		whPct := &NewStyle().WidthPercent(bad).HeightPercent(bad).Build().spec.core
		if whPct.width.kind != lenPercent || whPct.height.kind != lenPercent {
			t.Fatalf("bad=%v WidthPercent/HeightPercent kind mismatch: %+v %+v", bad, whPct.width, whPct.height)
		}
		assertPlusZero("WidthPercent", whPct.width.v)
		assertPlusZero("HeightPercent", whPct.height.v)
		if whPct.set[0]&(sWidth|sHeight) != (sWidth | sHeight) {
			t.Fatalf("bad=%v WidthPercent/HeightPercent dropped bits: %x", bad, whPct.set[0])
		}

		// Group 9: Orthogonal remaining non-negative setters.
		orth := &NewStyle().
			MinWidth(bad).MinHeight(bad).MaxWidth(bad).MaxHeight(bad).
			Grow(bad).Shrink(bad).Basis(bad).
			FontSize(bad).LineHeight(bad).MaxLines(-3).
			Build().spec.core
		for _, lv := range []length{orth.minW, orth.minH, orth.maxW, orth.maxH, orth.basis} {
			if lv.kind != lenPx {
				t.Fatalf("bad=%v min/max/basis kind mismatch: %+v", bad, lv)
			}
			assertPlusZero("min/max/basis", lv.v)
		}
		assertPlusZero("Grow", orth.grow)
		assertPlusZero("Shrink", orth.shrink)
		assertPlusZero("FontSize", orth.fontSize)
		assertPlusZero("LineHeight", orth.lineHeight)
		if orth.maxLines != 0 {
			t.Fatalf("bad=%v MaxLines(-3) = %d, want 0", bad, orth.maxLines)
		}
		wantOrth := sMinW | sMinH | sMaxW | sMaxH | sGrow | sShrink | sBasis | sFontSize | sLineHeight | sMaxLines
		if orth.set[0]&wantOrth != wantOrth {
			t.Fatalf("bad=%v orthogonal non-neg setters dropped bits: %x", bad, orth.set[0])
		}
	}

	// Explicit 0 sentinels retain declaration bits.
	zeroSentinels := NewStyle().FontSize(0).LineHeight(0).Grow(0).Shrink(0).MaxLines(0).Build()
	zc := &zeroSentinels.spec.core
	if zc.set[0]&(sFontSize|sLineHeight|sGrow|sShrink|sMaxLines) != (sFontSize | sLineHeight | sGrow | sShrink | sMaxLines) {
		t.Fatalf("zero sentinels dropped declaration bits: %x", zc.set[0])
	}

	// Signed properties tested in non-overlapping independent groups + pill Radius(+Inf).
	mAll := &NewStyle().Margin(-4).Build().spec.core
	if mAll.margin != [4]float32{-4, -4, -4, -4} {
		t.Fatalf("Margin(-4) altered: %+v", mAll.margin)
	}
	mXY := &NewStyle().MarginX(-6).MarginY(-8).Build().spec.core
	if mXY.margin != [4]float32{-8, -6, -8, -6} {
		t.Fatalf("MarginX/MarginY altered: %+v", mXY.margin)
	}
	mSides := &NewStyle().
		MarginTop(-1).MarginRight(-2).MarginBottom(-3).MarginLeft(-4).
		MarginStart(-5).MarginEnd(-7).
		Build().spec.core
	if mSides.margin != [4]float32{-1, -2, -3, -4} || mSides.layoutRareValues().marginLogical != [2]float32{-5, -7} {
		t.Fatalf("signed margin sides altered: %+v %+v", mSides.margin, mSides.layoutRareValues().marginLogical)
	}

	inAll := &NewStyle().Inset(-10).Build().spec.core
	for i, lv := range inAll.inset {
		if lv.kind != lenPx || lv.v != -10 {
			t.Fatalf("Inset(-10)[%d] = %+v", i, lv)
		}
	}
	inSides := &NewStyle().
		Top(-11).Right(-12).Bottom(-13).Left(-14).
		InsetStart(-15).InsetEnd(-16).
		Build().spec.core
	ilr := inSides.layoutRareValues()
	if inSides.inset[0].v != -11 || inSides.inset[1].v != -12 || inSides.inset[2].v != -13 || inSides.inset[3].v != -14 ||
		ilr.insetLogical[0].v != -15 || ilr.insetLogical[1].v != -16 {
		t.Fatalf("signed inset sides altered: %+v %+v", inSides.inset, ilr.insetLogical)
	}

	signedPct := &NewStyle().TopPercent(-10).RightPercent(-20).BottomPercent(-30).LeftPercent(-40).
		InsetStartPercent(-50).InsetEndPercent(-60).Build().spec.core
	plr := signedPct.layoutRareValues()
	if signedPct.inset[0].v != -10 || signedPct.inset[1].v != -20 || signedPct.inset[2].v != -30 || signedPct.inset[3].v != -40 ||
		plr.insetLogical[0].v != -50 || plr.insetLogical[1].v != -60 {
		t.Fatalf("signed percent insets altered: %+v %+v", signedPct.inset, plr.insetLogical)
	}

	rotPill := &NewStyle().RotationEffect(-0.75).Radius(posInf).Build().spec.core
	if rotPill.effects().rotation != -0.75 || !math.IsInf(float64(rotPill.radii[0]), 1) {
		t.Fatalf("signed rotation or +Inf pill radius altered: rot=%v r=%v", rotPill.effects().rotation, rotPill.radii[0])
	}
}

func TestDefaultBackgroundMutualExclusionAndPrecedence(t *testing.T) {
	t.Parallel()
	th := LightTheme()
	red := RGB(0xcc2222)
	blue := RGB(0x2244cc)
	green := RGB(0x22aa44)

	assertExclusive := func(name string, rs *resolvedStyle, wantBit uint64, wantColor Color) {
		t.Helper()
		if rs.set[0]&(sBg|sDefaultBg) == (sBg | sDefaultBg) {
			t.Fatalf("%s: sBg and sDefaultBg are both set", name)
		}
		if rs.set[0]&(sBg|sDefaultBg) != wantBit {
			t.Fatalf("%s: bg bits = %x, want %x", name, rs.set[0]&(sBg|sDefaultBg), wantBit)
		}
		if got, want := rs.resolveBg(th), wantColor.Resolve(th); got != want {
			t.Fatalf("%s: resolveBg = %+v, want %+v", name, got, want)
		}
	}

	// Direct builder call orderings.
	assertExclusive("Bg.DefaultBg", &NewStyle().Background(red).DefaultBackground(blue).Build().spec.core, sBg, red)
	assertExclusive("BgTransparent.DefaultBg", &NewStyle().Background(Transparent).DefaultBackground(blue).Build().spec.core, sBg, Transparent)
	assertExclusive("DefaultBg.Bg", &NewStyle().DefaultBackground(blue).Background(red).Build().spec.core, sBg, red)
	assertExclusive("DefaultBg.BgTransparent", &NewStyle().DefaultBackground(blue).Background(Transparent).Build().spec.core, sBg, Transparent)
	assertExclusive("DefaultBg.DefaultBg", &NewStyle().DefaultBackground(blue).DefaultBackground(green).Build().spec.core, sDefaultBg, green)
	assertExclusive("DefaultBgSemantic", &NewStyle().DefaultBackground(ColorSurface).Build().spec.core, sDefaultBg, ColorSurface)

	// Two-way StyleBuilder.Apply merges.
	sExplicit := NewStyle().Background(red).Build()
	sExplicitTrans := NewStyle().Background(Transparent).Build()
	sDefBlue := NewStyle().DefaultBackground(blue).Build()
	sDefGreen := NewStyle().DefaultBackground(green).Build()

	assertExclusive("Apply(Bg, DefaultBg)", &NewStyle().Apply(sExplicit, sDefBlue).Build().spec.core, sBg, red)
	assertExclusive("Apply(BgTransparent, DefaultBg)", &NewStyle().Apply(sExplicitTrans, sDefBlue).Build().spec.core, sBg, Transparent)
	assertExclusive("Apply(DefaultBg, Bg)", &NewStyle().Apply(sDefBlue, sExplicit).Build().spec.core, sBg, red)
	assertExclusive("Apply(DefaultBg, DefaultBg)", &NewStyle().Apply(sDefBlue, sDefGreen).Build().spec.core, sDefaultBg, green)

	// PaintBindings.Background overrides DefaultBackground and clears sDefaultBg.
	var dyn resolvedStyle
	dyn.apply(&sDefBlue.spec.core)
	bgState := NewState(ColorAccent)
	app := newApp()
	cx := newCx(app)
	evalPaintBindings(cx, th, PaintBindings{Background: bgState}, &dyn)
	assertExclusive("PaintBindings over DefaultBg", &dyn, sBg, ColorAccent)
}

func TestFontSizeZeroAndNegativeResetAcrossAllFourInheritancePaths(t *testing.T) {
	t.Parallel()

	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)

	nestedTheme := LightTheme()
	nestedTheme.FontSize = 20
	sig := NewState(0)
	bgSig := NewState(ColorSurface)
	editState := NewTextFieldState("hello")

	buildTree := func(resetSize float32) Element {
		resetStyle := NewStyle().FontSize(resetSize).Build()
		dynResetStyle := NewStyle().FontSize(resetSize).HoverFunc(func(s *StyleBuilder) {
			s.Background(ColorSurfaceHover)
		}).Build()
		return Div().ID("parent").Style(NewStyle().FontSize(24).Build()).Child(
			Column(
				// 1. Static path (resolveStaticNodeStyle) + nested WithTheme + Text/EditableText/Canvas consumers.
				Div().ID("static-reset").Style(resetStyle).Child(
					Column(
						Text("base-static").ID("txt-static-base"),
						EditableText(EditableTextSpec{State: editState}).ID("edit-static-base"),
						Canvas(func(*Painter) {}).ID("canvas-static-base").Style(NewStyle().Size(20).Build()),
						WithTheme(nestedTheme,
							Text("nested-static").ID("txt-static-nested"),
						),
					),
				),
				// 2. Dynamic path (resolveDynamicNodeStyle) + PaintBindings (tests both full resolve & paintSub short-circuit).
				Div().ID("dyn-reset").Style(dynResetStyle).Paint(PaintBindings{
					Background: bgSig,
				}).Child(
					Column(
						Text("base-dyn").ID("txt-dyn-base"),
						WithTheme(nestedTheme,
							Text("nested-dyn").ID("txt-dyn-nested"),
						),
					),
				),
				// 3. Clean ancestor path (inheritFromCleanNode): parent stays clean while inner child updates.
				Div().ID("clean-reset").Style(resetStyle).Child(
					Func(func(cx *Cx) Element {
						v := sig.Get(cx)
						return Column(
							Text(fmt.Sprintf("clean-%d", v)).ID("txt-clean-base"),
							WithTheme(nestedTheme,
								Text(fmt.Sprintf("clean-nested-%d", v)).ID("txt-clean-nested"),
							),
						)
					}),
				),
			),
		)
	}

	for _, tc := range []struct {
		name string
		size float32
	}{
		{"zero", 0},
		{"negative", -8},
		{"nan", float32(math.NaN())},
	} {
		root := buildTree(tc.size)
		pipe.runSyncFrame(root, 400, 300, 1)

		checkSizes := func(stage string) {
			t.Helper()
			if got := findNodeByID(tree.rootNode(), "txt-static-base").cold.text.fontSize; got != defaultFontSize {
				t.Fatalf("%s/%s: static text fontSize = %v, want %v", tc.name, stage, got, defaultFontSize)
			}
			if got := findNodeByID(tree.rootNode(), "edit-static-base").cold.editable.fontSize; got != defaultFontSize {
				t.Fatalf("%s/%s: editable fontSize = %v, want %v", tc.name, stage, got, defaultFontSize)
			}
			if got := findNodeByID(tree.rootNode(), "canvas-static-base").cold.canvas.textStyle.fontSize; got != defaultFontSize {
				t.Fatalf("%s/%s: canvas fontSize = %v, want %v", tc.name, stage, got, defaultFontSize)
			}
			if got := findNodeByID(tree.rootNode(), "txt-static-nested").cold.text.fontSize; got != 20 {
				t.Fatalf("%s/%s: static nested WithTheme fontSize = %v, want 20 (hasExplicitFontSize must be cleared)", tc.name, stage, got)
			}
			if got := findNodeByID(tree.rootNode(), "txt-dyn-base").cold.text.fontSize; got != defaultFontSize {
				t.Fatalf("%s/%s: dyn text fontSize = %v, want %v", tc.name, stage, got, defaultFontSize)
			}
			if got := findNodeByID(tree.rootNode(), "txt-dyn-nested").cold.text.fontSize; got != 20 {
				t.Fatalf("%s/%s: dyn nested WithTheme fontSize = %v, want 20", tc.name, stage, got)
			}
			if got := findNodeByID(tree.rootNode(), "txt-clean-base").cold.text.fontSize; got != defaultFontSize {
				t.Fatalf("%s/%s: clean-ancestor text fontSize = %v, want %v", tc.name, stage, got, defaultFontSize)
			}
			if got := findNodeByID(tree.rootNode(), "txt-clean-nested").cold.text.fontSize; got != 20 {
				t.Fatalf("%s/%s: clean-ancestor nested WithTheme fontSize = %v, want 20", tc.name, stage, got)
			}
		}

		checkSizes("initial")

		// Stage 2 (inheritFromCleanNode): keep clean-reset clean (subDirtyStyle only, no dirtyStyle),
		// poison target descendant fontSize to 999, mark them dirtyStyle, and run Phase 2 directly
		// so recomputation must flow through inheritFromCleanNode and restore 14/20.
		sig.Set(sig.Peek() + 1)
		tree.runRoot(root, false)
		cleanAncestor := findNodeByID(tree.rootNode(), "clean-reset")
		cleanBaseTxt := findNodeByID(tree.rootNode(), "txt-clean-base")
		cleanNestedTxt := findNodeByID(tree.rootNode(), "txt-clean-nested")
		cleanBaseTxt.cold.text.fontSize = 999
		cleanNestedTxt.cold.text.fontSize = 999
		tree.markDirty(cleanBaseTxt, dirtyStyle)
		tree.markDirty(cleanNestedTxt, dirtyStyle)
		if cleanAncestor.dirty&dirtyStyle != 0 || cleanAncestor.dirty&subDirtyStyle == 0 {
			t.Fatalf("%s/stage2: clean-reset must have subDirtyStyle only, got dirty=%v", tc.name, cleanAncestor.dirty)
		}
		pipe.runStylePhase(tree.rootNode(), app.Theme(), LayoutDirectionLeftToRight, false)
		checkSizes("after-clean-ancestor")

		// Stage 3 (resolveDynamicNodeStyle paintSub check-only short-circuit): poison descendant
		// fontSize to 999, mark dynNode + target descendants dirtyStyle with paintSub in computedCheck,
		// and verify short-circuit returns reset inherited ctx that restores descendants to 14/20.
		dynNode := findNodeByID(tree.rootNode(), "dyn-reset")
		if dynNode == nil || dynNode.cold == nil || dynNode.cold.dynStyle == nil || dynNode.cold.dynStyle.paintSub == nil {
			t.Fatalf("%s: expected dynamic node with paintSub", tc.name)
		}
		dynBaseTxt := findNodeByID(tree.rootNode(), "txt-dyn-base")
		dynNestedTxt := findNodeByID(tree.rootNode(), "txt-dyn-nested")
		dynBaseTxt.cold.text.fontSize = 999
		dynNestedTxt.cold.text.fontSize = 999
		dynNode.cold.dynStyle.paintSub.state = computedCheck
		tree.markDirty(dynNode, dirtyStyle)
		tree.markDirty(dynBaseTxt, dirtyStyle)
		tree.markDirty(dynNestedTxt, dirtyStyle)
		pipe.runStylePhase(tree.rootNode(), app.Theme(), LayoutDirectionLeftToRight, false)
		if dynNode.cold.dynStyle.paintSub.state != computedClean {
			t.Fatalf("%s/stage3: paintSub did not settle via check-only short-circuit (state=%v)", tc.name, dynNode.cold.dynStyle.paintSub.state)
		}
		checkSizes("after-paintsub-shortcircuit")
	}
}

func TestStyleFocusRingAndTextRoleShorthand(t *testing.T) {
	t.Parallel()

	t.Run("FocusRing_bits_merge_override_and_paintCompatible", func(t *testing.T) {
		t.Parallel()
		th := LightTheme()
		base := NewStyle().Background(ColorSurface).Build()
		hidden := NewStyle().FocusRing(FocusRingNone).Build()
		shown := NewStyle().FocusRing(FocusRingAuto).Build()
		within := NewStyle().FocusRing(FocusRingWithin).Build()
		invalid := NewStyle().FocusRing(FocusRingMode(99)).Build()
		withShadowHidden := NewStyle().Shadow(BoxShadow{Blur: 4, Color: ColorBorder}).FocusRing(FocusRingNone).Build()

		if base.spec.core.focusRingMode() != FocusRingAuto {
			t.Fatal("default style must resolve to FocusRingAuto")
		}
		if hidden.spec.core.focusRingMode() != FocusRingNone {
			t.Fatal("FocusRing(FocusRingNone) must set FocusRingNone")
		}
		if shown.spec.core.focusRingMode() != FocusRingAuto || shown.spec.core.set[1]&sFocusRing == 0 {
			t.Fatal("FocusRing(FocusRingAuto) must set sFocusRing with FocusRingAuto")
		}
		if within.spec.core.focusRingMode() != FocusRingWithin {
			t.Fatal("FocusRing(FocusRingWithin) must set FocusRingWithin")
		}
		if invalid.spec.core.focusRingMode() != FocusRingAuto {
			t.Fatal("out-of-range FocusRingMode must normalize to FocusRingAuto")
		}
		if paintCompatible(&base.spec.core, &hidden.spec.core, th) {
			t.Fatal("FocusRing change must not be paintCompatible (must trigger dirtySummary for inkBounds)")
		}
		if paintCompatible(&hidden.spec.core, &shown.spec.core, th) {
			t.Fatal("FocusRingNone->FocusRingAuto must not be paintCompatible")
		}
		if paintCompatible(&hidden.spec.core, &within.spec.core, th) {
			t.Fatal("FocusRingNone->FocusRingWithin must not be paintCompatible")
		}

		// Layer override: FocusRingNone followed by FocusRingAuto restores ring while preserving shadow.
		merged := NewStyle().Apply(withShadowHidden).Apply(shown).Build()
		if merged.spec.core.focusRingMode() != FocusRingAuto {
			t.Fatal("later FocusRingAuto must override earlier FocusRingNone")
		}
		if merged.spec.core.paintRareValues().shadow.Blur != 4 {
			t.Fatalf("FocusRingAuto override clobbered shadow: %+v", merged.spec.core.paintRareValues().shadow)
		}

		// Static Div with FocusRingNone stays cold == nil.
		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div().Style(hidden), 200, 100, 1)
		if root := tree.rootNode(); root == nil || root.cold != nil {
			t.Fatalf("static Div().Style(FocusRing(FocusRingNone)) must keep cold == nil, got %+v", root)
		}
	})

	t.Run("TextRole_CSS_shorthand_merge_and_associativity", func(t *testing.T) {
		t.Parallel()
		// 1. Same builder: FontSize/LineHeight/FontWeight cleared by subsequent non-inherit TextRole.
		s1 := NewStyle().FontSize(22).LineHeight(2.0).FontWeight(Bold).TextRole(TextRoleBody).Build()
		c1 := &s1.spec.core
		if c1.textRole != TextRoleBody || c1.set[0]&(sFontSize|sLineHeight|sWeight) != 0 || c1.fontSize != 0 || c1.lineHeight != 0 || c1.weight != 0 {
			t.Fatalf("same-builder TextRole did not clear earlier font props: set0=%#x fs=%v lh=%v w=%v", c1.set[0], c1.fontSize, c1.lineHeight, c1.weight)
		}

		// 2. Subsequent explicit overrides after TextRole take effect.
		s2 := NewStyle().FontSize(22).TextRole(TextRoleCaption).FontSize(11).FontWeight(Semibold).Build()
		c2 := &s2.spec.core
		if c2.textRole != TextRoleCaption || c2.set[0]&(sFontSize|sWeight) != (sFontSize|sWeight) || c2.set[0]&sLineHeight != 0 || c2.fontSize != 11 || c2.weight != Semibold {
			t.Fatalf("post-TextRole overrides failed: set0=%#x fs=%v w=%v", c2.set[0], c2.fontSize, c2.weight)
		}

		// 3. Associativity: NewStyle().Apply(base).TextRole(r) == merging .Style(base) then .Style(roleLayer).
		base := NewStyle().FontSize(24).LineHeight(1.8).FontWeight(Bold).Build()
		roleLayer := NewStyle().TextRole(TextRoleTitle).LineHeight(1.3).Build()
		viaApply := NewStyle().Apply(base).Apply(roleLayer).Build()
		viaChain := NewStyle().Apply(base).TextRole(TextRoleTitle).LineHeight(1.3).Build()
		if viaApply.spec.core != viaChain.spec.core {
			t.Fatalf("TextRole merge associativity broken:\napply=%+v\nchain=%+v", viaApply.spec.core, viaChain.spec.core)
		}
		if viaApply.spec.core.set[0]&(sFontSize|sWeight) != 0 || viaApply.spec.core.set[0]&sLineHeight == 0 || viaApply.spec.core.lineHeight != 1.3 {
			t.Fatalf("TextRole cross-layer clear + override mismatch: set0=%#x lh=%v", viaApply.spec.core.set[0], viaApply.spec.core.lineHeight)
		}

		// 4. TextRoleInherit and out-of-range TextRole do NOT clear earlier font props.
		sInherit := NewStyle().FontSize(19).LineHeight(1.5).FontWeight(Medium).TextRole(TextRoleInherit).Build()
		sOOB := NewStyle().FontSize(19).LineHeight(1.5).FontWeight(Medium).TextRole(TextRole(99)).Build()
		for label, rs := range map[string]*resolvedStyle{"inherit": &sInherit.spec.core, "oob": &sOOB.spec.core} {
			if rs.textRole != TextRoleInherit || rs.fontSize != 19 || rs.lineHeight != 1.5 || rs.weight != Medium {
				t.Fatalf("%s unexpectedly cleared font props: role=%v fs=%v lh=%v w=%v", label, rs.textRole, rs.fontSize, rs.lineHeight, rs.weight)
			}
		}
		// Cross-layer TextRoleInherit also preserves base font props.
		inheritLayer := NewStyle().TextRole(TextRoleInherit).Build()
		mergedInherit := NewStyle().Apply(base).Apply(inheritLayer).Build()
		if mergedInherit.spec.core.fontSize != 24 || mergedInherit.spec.core.lineHeight != 1.8 || mergedInherit.spec.core.weight != Bold {
			t.Fatalf("cross-layer TextRoleInherit cleared base font props: %+v", mergedInherit.spec.core)
		}

		// 5. End-to-end incremental Oracle verification on live TextRole override.
		overrideRole := NewState(false)
		app := NewApp()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                200,
			Height:               80,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				if overrideRole.Get(cx) {
					return Text("hello").Style(base, NewStyle().TextRole(TextRoleCaption).Build())
				}
				return Text("hello").Style(base)
			}),
		})
		defer hc.Close()
		txt := hc.win.pipeline.tree.rootNode().children[0]
		if txt.cold.text.fontSize != 24 {
			t.Fatalf("initial fontSize = %v, want 24", txt.cold.text.fontSize)
		}
		overrideRole.Set(true)
		hc.Frame()
		wantCaptionSize, _, _ := app.Theme().ResolveTextRole(TextRoleCaption)
		if txt.cold.text.fontSize != wantCaptionSize {
			t.Fatalf("TextRoleCaption fontSize = %v, want %v", txt.cold.text.fontSize, wantCaptionSize)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after TextRole shorthand switch failed: %v", err)
		}
	})
}
