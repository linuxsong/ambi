package ui

import (
	"github.com/linuxsong/ambi/internal/scene"
	"math"
	"testing"
	"time"
	"unique"
	"unsafe"
)

func TestStyleSizesAndBands(t *testing.T) {
	t.Logf("sizes (ptr=%dB): Style=%d textStyle=%d Div=%d motion=%d layoutRare=%d paintRare=%d",
		unsafe.Sizeof(uintptr(0)), unsafe.Sizeof(Style{}), unsafe.Sizeof(textStyle{}),
		unsafe.Sizeof(DivElement{}), unsafe.Sizeof(motionStyle{}),
		unsafe.Sizeof(layoutRareStyle{}), unsafe.Sizeof(paintRareStyle{}))
	if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
		checks := []struct {
			name string
			got  uintptr
			want uintptr
		}{
			{"Style", unsafe.Sizeof(Style{}), 312},
			{"textStyle", unsafe.Sizeof(textStyle{}), 48},
			{"DivElement", unsafe.Sizeof(DivElement{}), 992},                       // ADR-057 (+16B radii); 992+8=1000B <= 1024B class
			{"TextElement", unsafe.Sizeof(TextElement{}), 600},                     // 600+8=608B <= 640B class
			{"SelectElement[string]", unsafe.Sizeof(SelectElement[string]{}), 600}, // 600+8=608B <= 640B class
			{"CheckboxElement", unsafe.Sizeof(CheckboxElement{}), 592},
			{"ButtonElement", unsafe.Sizeof(ButtonElement{}), 632}, // 632+8=640B exact fit in 640B class
			{"ImageElement", unsafe.Sizeof(ImageElement{}), 560},
			{"IconElement", unsafe.Sizeof(IconElement{}), 568}, // 568+8=576B exact fit in 576B class
			{"nodeBuild", unsafe.Sizeof(nodeBuild{}), 872},     // 872+8=880B <= 896B class
			{"node", unsafe.Sizeof(node{}), 232},
			{"motionStyle", unsafe.Sizeof(motionStyle{}), 120},
			{"layoutRareStyle", unsafe.Sizeof(layoutRareStyle{}), 88}, // ADR-052 (40) + ADR-058 grid fields (48)
			{"paintRareStyle", unsafe.Sizeof(paintRareStyle{}), 52},   // ADR-052 (32) + ADR-057 radiiLogical (16) + ADR-101 elevation (1+3pad)
			{"Theme", unsafe.Sizeof(Theme{}), 512},                    // HighContrast fits in existing padding
		}
		for _, c := range checks {
			if c.got != c.want {
				t.Errorf("%s size = %d, want %d", c.name, c.got, c.want)
			}
		}
		// Verify exact offsets of hot text core and interaction core before cold handles
		// (2 B padding at 274..275 reserved; 2 B trailing padding before motion at 288).
		if off := unsafe.Offsetof(Style{}.motion); off != 288 {
			t.Errorf("Style.motion offset = %d, want 288", off)
		}
		if off := unsafe.Offsetof(Style{}.fontFamily); off != 268 {
			t.Errorf("Style.fontFamily offset = %d, want 268", off)
		}
		if off := unsafe.Offsetof(Style{}.overflowWrap); off != 273 {
			t.Errorf("Style.overflowWrap offset = %d, want 273", off)
		}
		if off := unsafe.Offsetof(Style{}.textScaleFixed); off != 274 {
			t.Errorf("Style.textScaleFixed offset = %d, want 274", off)
		}
		if off := unsafe.Offsetof(Style{}.textRole); off != 275 {
			t.Errorf("Style.textRole offset = %d, want 275", off)
		}
		if off := unsafe.Offsetof(Style{}.ease); off != 285 {
			t.Errorf("Style.ease offset = %d, want 285 (2 B trailing padding preserved)", off)
		}
	}

	// Verify set[1] themed bands are strictly disjoint and shift-contiguous
	// invariants used in apply/resolveEdges hold.
	if sLogicalEdges&^set1EdgesBandMask != 0 || sBorderSides&^set1EdgesBandMask != 0 {
		t.Fatalf("edges constants escape edges band: logical=%#x border=%#x", sLogicalEdges, sBorderSides)
	}
	if sLogicalEdges&sBorderSides != 0 {
		t.Fatal("logical edges and physical border sides overlap")
	}
	if sGridBits&^set1LayoutBandMask != 0 || sGridBits&(1<<16) != 0 {
		t.Fatalf("grid constants escape bits 17..31 of layout band: %#x", sGridBits)
	}
	if paintRareBits&^set1PaintBandMask != 0 || sRadiusPhys&^set1PaintBandMask != 0 || sRadiusLogical&^set1PaintBandMask != 0 {
		t.Fatalf("paint constants escape paint band: rare=%#x phys=%#x logical=%#x", paintRareBits, sRadiusPhys, sRadiusLogical)
	}
	// ADR-057 bit reservation: strictly bits 33..40, and paintRareBits must NOT contain sRadiusPhys.
	if got := sRadiusPhys | sRadiusLogical; got != uint64(0xff)<<33 {
		t.Fatalf("radius bits = %#x, want bits 33..40 (%#x)", got, uint64(0xff)<<33)
	}
	if paintRareBits&sRadiusPhys != 0 {
		t.Fatalf("paintRareBits (%#x) must not include physical radius bits (%#x)", paintRareBits, sRadiusPhys)
	}
	if sRadiusPhys&sRadiusLogical != 0 || sShadow&(sRadiusPhys|sRadiusLogical) != 0 || sElevation&(sShadow|sRadiusPhys|sRadiusLogical) != 0 {
		t.Fatal("paint band bits overlap")
	}
	if sElevation != uint64(1)<<47 {
		t.Fatalf("sElevation = %#x, want bit 47 (%#x)", sElevation, uint64(1)<<47)
	}
	if paintRareBits != (sShadow | sRadiusLogical | sElevation) {
		t.Fatalf("paintRareBits = %#x, want %#x", paintRareBits, sShadow|sRadiusLogical|sElevation)
	}
	if textRareBits&^set1TextBandMask != 0 {
		t.Fatalf("text constants escape text band: %#x", textRareBits)
	}
	if sFontFamily != uint64(1)<<48 || sOverflowWrap != uint64(1)<<49 || sTextScaleFixed != uint64(1)<<50 || sTextRole != uint64(1)<<51 {
		t.Fatalf("text band bits = [%#x %#x %#x %#x], want bits 48..51", sFontFamily, sOverflowWrap, sTextScaleFixed, sTextRole)
	}
	if textRareBits != (sFontFamily | sOverflowWrap | sTextScaleFixed | sTextRole) {
		t.Fatalf("textRareBits = %#x, want %#x", textRareBits, sFontFamily|sOverflowWrap|sTextScaleFixed|sTextRole)
	}
	for i := range 4 {
		if (sBorderTop<<i)&sBorderSides == 0 {
			t.Fatalf("sBorderTop<<%d missing from sBorderSides", i)
		}
		if (sRadiusTopLeft<<i)&sRadiusPhys == 0 {
			t.Fatalf("sRadiusTopLeft<<%d missing from sRadiusPhys", i)
		}
		if (sRadiusTopStart<<i)&sRadiusLogical == 0 {
			t.Fatalf("sRadiusTopStart<<%d missing from sRadiusLogical", i)
		}
	}
	for i := range 2 {
		if (sPadStart<<i)&sLogicalEdges == 0 || (sMarStart<<i)&sLogicalEdges == 0 ||
			(sBorderStart<<i)&sLogicalEdges == 0 || (sInsetStart<<i)&sLogicalEdges == 0 {
			t.Fatalf("start/end bits not contiguous at i=%d", i)
		}
	}
}

func TestStyleDeclaredZeroAndHandleApply(t *testing.T) {
	// Explicit zero declarations keep zero rare handles when field zero value
	// equals declared zero, while staying distinct via set bits.
	var zeroDecl Style
	zeroDecl.PaddingStart(0).MarginEnd(0).BorderStartWidth(0).
		Shadow(BoxShadow{}).Elevation(ElevationNone).Enter(Motion{}).Exit(Motion{}).AnimateLayoutAs("")
	if zeroDecl.layoutRare != (unique.Handle[layoutRareStyle]{}) ||
		zeroDecl.paintRare != (unique.Handle[paintRareStyle]{}) ||
		zeroDecl.motion != (unique.Handle[motionStyle]{}) {
		t.Fatal("zero-valued rare declarations allocated non-zero handles")
	}
	if zeroDecl == (Style{}) {
		t.Fatal("zero-valued rare declarations lost distinction from undeclared Style")
	}

	// InsetStart(0) encodes lenPx(0) != lenAuto, so it interns px(0) and overrides
	// prior non-zero values rather than reverting to lenAuto.
	var insetZero Style
	insetZero.InsetStart(0)
	if insetZero.layoutRare == (unique.Handle[layoutRareStyle]{}) || insetZero.layoutRareValues().insetLogical[0] != px(0) {
		t.Fatalf("InsetStart(0) must store px(0), got %+v", insetZero.layoutRareValues())
	}

	// Fast-path: applying into an empty handle copies the source handle directly.
	var dst, src Style
	src.PaddingStart(8).InsetEndPercent(25).Shadow(shadowMdPreset).Elevation(ElevationFloating).Enter(Motion{Y: 6}).AnimateLayoutAs("card")
	dst.apply(&src)
	if dst.layoutRare != src.layoutRare || dst.paintRare != src.paintRare || dst.motion != src.motion {
		t.Fatal("apply fast-path failed to share identical rare handles")
	}
	if dst != src {
		t.Fatal("applied copy disagrees with single source")
	}

	// Merging two non-empty orthogonal rare handles keeps untouched fields of dst.
	var base, ref Style
	base.PaddingStart(12).Shadow(shadowMdPreset).Elevation(ElevationRaised).Enter(Motion{Y: 8}).ScaleEffect(0.8).AnimateLayoutAs("item")
	ref.MarginEnd(16).BorderEndWidth(3).InsetStart(4).Elevation(ElevationModal).Exit(Fade).EnterTiming(Timing{Duration: 250 * time.Millisecond})
	base.apply(&ref)
	if base.layoutRareValues().paddingLogical[0] != 12 || base.layoutRareValues().marginLogical[1] != 16 ||
		base.layoutRareValues().borderLogical[1] != 3 || base.layoutRareValues().insetLogical[0] != px(4) {
		t.Fatalf("merged layoutRare mismatch: %+v", base.layoutRareValues())
	}
	if base.shadowValue() == (BoxShadow{}) || base.elevationValue() != ElevationModal || base.enterMotion() != (Motion{Y: 8}) ||
		base.exitMotion() != Fade || base.layoutKeyValue() != "item" ||
		base.motionValues().effect.scale != 0.8 || base.motionValues().enter.Duration != 250*time.Millisecond {
		t.Fatalf("merged motion/shadow/elevation mismatch: motion=%+v shadow=%+v elev=%v", base.motionValues(), base.shadowValue(), base.elevationValue())
	}

	// Explicit zero values in refinement overwrite previous non-zero rare values
	// and release handles back to zero when everything clears (excluding InsetStart(0)
	// tested separately above because px(0) != lenAuto).
	var clearRef Style
	clearRef.PaddingStart(0).MarginEnd(0).
		Shadow(BoxShadow{}).Elevation(ElevationNone).
		Enter(Motion{}).Exit(Motion{}).ScaleEffect(0).AnimateLayoutAs("").EnterTiming(Timing{})
	var baseZeroClear Style
	baseZeroClear.PaddingStart(12).MarginEnd(16).Shadow(shadowMdPreset).Elevation(ElevationFloating).Enter(Motion{Y: 8}).ScaleEffect(0.8).AnimateLayoutAs("item").
		EnterTiming(Timing{Duration: 250 * time.Millisecond})
	baseZeroClear.apply(&clearRef)
	if baseZeroClear.layoutRare != (unique.Handle[layoutRareStyle]{}) ||
		baseZeroClear.paintRare != (unique.Handle[paintRareStyle]{}) ||
		baseZeroClear.motion != (unique.Handle[motionStyle]{}) {
		t.Fatalf("clearing rare values left non-zero handles: layout=%v paint=%v motion=%v",
			baseZeroClear.layoutRare, baseZeroClear.paintRare, baseZeroClear.motion)
	}
	if baseZeroClear.set[1]&sShadow == 0 || baseZeroClear.set[1]&sElevation == 0 || baseZeroClear.set[1]&sPadStart == 0 ||
		baseZeroClear.set[0]&sEnter == 0 || baseZeroClear.set[0]&sLayoutKey == 0 {
		t.Fatal("clearing rare values lost declaration bits")
	}

	// Also verify InsetStart(0) overwrites a prior non-zero InsetStart(4) via slow path.
	var insetZeroRef Style
	insetZeroRef.InsetStart(0)
	base.apply(&insetZeroRef)
	if base.layoutRareValues().insetLogical[0] != px(0) {
		t.Fatalf("InsetStart(0) refinement failed to override InsetStart(4): %+v", base.layoutRareValues())
	}
}

func TestStyleResolveEdgesAndMotionOnly(t *testing.T) {
	// Setting only sShadow in set[1] skips logical-edge resolution.
	var shadowOnly Style
	shadowOnly.PaddingLeft(9).Shadow(shadowSmPreset)
	shadowOnly.resolveEdges(LayoutDirectionRightToLeft, LayoutDirectionRightToLeft)
	if shadowOnly.padding != ([4]float32{0, 0, 0, 9}) {
		t.Fatalf("shadowOnly padding mutated = %v", shadowOnly.padding)
	}

	// Mixed RTL box in LTR parent resolves physical box edges and insets without
	// dropping logical declarations or rewriting layoutRare.
	var mixed Style
	mixed.PaddingStart(10).MarginEnd(6).BorderStartWidth(2).InsetStart(14).Shadow(shadowLgPreset).Elevation(ElevationModal).
		Enter(Fade).Exit(Motion{X: 12}).AnimateLayoutAs("row").
		ScaleEffect(0.9).Opacity(0.5).Transition(150 * time.Millisecond)
	beforeHandle := mixed.layoutRare
	mixed.resolveEdges(LayoutDirectionRightToLeft, LayoutDirectionLeftToRight)
	if mixed.padding[1] != 10 || mixed.margin[3] != 6 || mixed.borderW[1] != 2 || mixed.inset[3] != px(14) {
		t.Fatalf("resolved RTL box / LTR parent mismatch: pad=%v mar=%v border=%v inset=%v",
			mixed.padding, mixed.margin, mixed.borderW, mixed.inset)
	}
	if mixed.layoutRare != beforeHandle || mixed.set[1]&sLogicalEdges != sPadStart|sMarEnd|sBorderStart|sInsetStart {
		t.Fatal("resolveEdges mutated logical declarations")
	}

	// motionOnly clears set[1], layoutRare, paintRare, non-motion bits and
	// strips ScaleEffect from motion handle while preserving Enter/Exit/layoutKey.
	mixed.Delay(50 * time.Millisecond)
	got := mixed.motionOnly()
	var wantPure Style
	wantPure.Transition(150 * time.Millisecond).Delay(50 * time.Millisecond).Enter(Fade).Exit(Motion{X: 12}).AnimateLayoutAs("row")
	want := wantPure.motionOnly()
	if got != want {
		t.Fatalf("motionOnly mismatch:\ngot:  set=%#x motion=%+v layoutRare=%v paintRare=%v\nwant: set=%#x motion=%+v",
			got.set, got.motionValues(), got.layoutRare, got.paintRare, want.set, want.motionValues())
	}
}

func TestStyleRareZeroAllocs(t *testing.T) {
	// Warm up canonical handles first.
	warm := func() Style {
		var s Style
		s.PaddingStart(8).MarginEnd(4).BorderStartWidth(1).InsetStart(10).
			Shadow(shadowMdPreset).Elevation(ElevationFloating).Enter(Fade).Exit(Fade).Ease(Spring).AnimateLayoutAs("row")
		return s
	}
	warmDst := warm()
	var ref Style
	ref.MarginStart(12).ExitTiming(Timing{Duration: 200 * time.Millisecond})
	warmDst.apply(&ref)
	_ = warmDst.motionOnly()

	if allocs := testing.AllocsPerRun(100, func() {
		s := warm()
		var dst Style
		dst.apply(&s)
		dst.apply(&ref)
		_ = dst.motionOnly()
	}); allocs != 0 {
		t.Fatalf("canonicalized style handles allocated %v times, want 0", allocs)
	}

	// High-cardinality virtualized row positioning must stay hot with 0 allocs
	// and never touch set[1].
	if allocs := testing.AllocsPerRun(100, func() {
		for i := range 50 {
			var s Style
			s.Absolute().Left(0).Right(0).Top(float32(i) * 37.5)
			if s.set[1] != 0 {
				t.Fatalf("virtualized positioning touched set[1]: %#x", s.set[1])
			}
		}
	}); allocs != 0 {
		t.Fatalf("virtualized row positioning allocated %v times, want 0", allocs)
	}

	// Physical corner radii must stay completely hot: zero paintRare handle and 0 allocs.
	if allocs := testing.AllocsPerRun(100, func() {
		var dst, src Style
		src.Radius(6).RadiusTopLeft(12).RadiusBottomRight(2)
		if src.paintRare != (unique.Handle[paintRareStyle]{}) {
			t.Fatal("physical radii allocated paintRare handle")
		}
		dst.apply(&src)
		if dst.paintRare != (unique.Handle[paintRareStyle]{}) {
			t.Fatal("apply physical radii allocated paintRare handle")
		}
	}); allocs != 0 {
		t.Fatalf("physical corner radii allocated %v times, want 0", allocs)
	}
}

func TestStyleTransitionAndDelayNormalization(t *testing.T) {
	var negTrans, zeroTrans, omit Style
	negTrans.Transition(-5 * time.Millisecond)
	zeroTrans.Transition(0)
	if negTrans != zeroTrans {
		t.Fatalf("Transition(-5ms) != Transition(0): %+v vs %+v", negTrans, zeroTrans)
	}
	if negTrans.transition != 0 || math.Signbit(float64(negTrans.transition)) {
		t.Fatalf("Transition(-5ms) stored %v, want +0", negTrans.transition)
	}
	if negTrans == omit || negTrans.set[0]&sTransition == 0 {
		t.Fatal("Transition(0) lost sTransition distinction from undeclared Style")
	}

	var negDelay, zeroDelay Style
	negDelay.Delay(-5 * time.Millisecond)
	zeroDelay.Delay(0)
	if negDelay != zeroDelay {
		t.Fatalf("Delay(-5ms) != Delay(0): %+v vs %+v", negDelay, zeroDelay)
	}
	if negDelay.delay != 0 || math.Signbit(float64(negDelay.delay)) {
		t.Fatalf("Delay(-5ms) stored %v, want +0", negDelay.delay)
	}
	if negDelay == omit || negDelay.set[0]&sDelay == 0 {
		t.Fatal("Delay(0) lost sDelay distinction from undeclared Style")
	}

	for _, d := range []time.Duration{
		120 * time.Millisecond,
		150 * time.Millisecond,
		200 * time.Millisecond,
		300 * time.Millisecond,
		time.Second,
	} {
		var s Style
		s.Transition(d).Delay(d)
		if got := seconds(s.transition); got != d {
			t.Fatalf("Transition(%v) round-tripped as %v", d, got)
		}
		if got := seconds(s.delay); got != d {
			t.Fatalf("Delay(%v) round-tripped as %v", d, got)
		}
	}
}

func TestStyleShadowClear(t *testing.T) {
	var s Style
	s.Shadow(shadowLgPreset)
	if s.shadowValue() != shadowLgPreset || s.paintRare == (unique.Handle[paintRareStyle]{}) {
		t.Fatalf("Shadow(shadowLgPreset) state mismatch: shadow=%+v paintRare=%v", s.shadowValue(), s.paintRare)
	}

	// Clearing via zero BoxShadow removes paintRare storage while keeping sShadow set.
	s.Shadow(BoxShadow{})
	if s.shadowValue() != (BoxShadow{}) {
		t.Fatalf("after Shadow(BoxShadow{}), shadowValue = %+v, want zero", s.shadowValue())
	}
	if s.set[1]&sShadow == 0 {
		t.Fatal("after Shadow(BoxShadow{}), sShadow bit cleared, want set")
	}
	if s.paintRare != (unique.Handle[paintRareStyle]{}) {
		t.Fatalf("after Shadow(BoxShadow{}), paintRare handle = %v, want zero", s.paintRare)
	}

	// Applying a cleared style over a shadowed base style overrides the shadow.
	var base, override Style
	base.Shadow(shadowMdPreset)
	override.Shadow(BoxShadow{})
	base.apply(&override)
	if base.shadowValue() != (BoxShadow{}) || base.set[1]&sShadow == 0 || base.paintRare != (unique.Handle[paintRareStyle]{}) {
		t.Fatalf("apply cleared shadow mismatch: shadow=%+v sShadow=%v paintRare=%v",
			base.shadowValue(), base.set[1]&sShadow != 0, base.paintRare)
	}

	// End-to-end render: Shadow(BoxShadow{}) suppresses scene shadows and restores ownInk to node bounds.
	clearShadow := false
	v := newView(func(cx *Cx) Element {
		card := Div().ID("card").Width(60).Height(40).Background(White).Shadow(shadowLgPreset)
		if clearShadow {
			card.Shadow(BoxShadow{})
		}
		return Div().SizeFull().Child(card)
	})
	h := headless(t, v)
	h.Resize(200, 120, 1)
	noErrors(t, h)

	captureCard := func() (sc scene.Scene, ink hitExtent, bounds Rect, st Style) {
		h.do(func() {
			sc = *h.w.presented.scene.Clone()
			n := h.w.presented.byID.get("card")
			if n == nil {
				t.Fatal("card node missing")
			}
			ink = n.ownInk(h.w.scale)
			bounds = n.bounds
			st = n.style
		})
		return
	}

	shadowedScene, shadowedInk, shadowedBounds, _ := captureCard()
	if len(shadowedScene.Shadows) != 1 {
		t.Fatalf("initial Shadows count = %d, want 1", len(shadowedScene.Shadows))
	}
	wantPlainInk := hitExtent{shadowedBounds.X - 1, shadowedBounds.Y - 1, shadowedBounds.X + shadowedBounds.Width + 1, shadowedBounds.Y + shadowedBounds.Height + 1}
	if shadowedInk.x0 >= wantPlainInk.x0 || shadowedInk.y1 <= wantPlainInk.y1 {
		t.Fatalf("shadowed ownInk %+v did not expand beyond plain ink %+v", shadowedInk, wantPlainInk)
	}

	update(h, v, func() { clearShadow = true })
	noErrors(t, h)

	clearedScene, clearedInk, clearedBounds, clearedStyle := captureCard()
	if clearedStyle.shadowValue() != (BoxShadow{}) || clearedStyle.set[1]&sShadow == 0 || clearedStyle.paintRare != (unique.Handle[paintRareStyle]{}) {
		t.Fatalf("cleared node style mismatch: shadow=%+v sShadow=%v paintRare=%v",
			clearedStyle.shadowValue(), clearedStyle.set[1]&sShadow != 0, clearedStyle.paintRare)
	}
	if len(clearedScene.Shadows) != 0 {
		t.Fatalf("cleared Shadows count = %d, want 0", len(clearedScene.Shadows))
	}
	wantClearedInk := hitExtent{clearedBounds.X - 1, clearedBounds.Y - 1, clearedBounds.X + clearedBounds.Width + 1, clearedBounds.Y + clearedBounds.Height + 1}
	if clearedInk != wantClearedInk {
		t.Fatalf("cleared ownInk = %+v, want plain ink %+v", clearedInk, wantClearedInk)
	}
}
