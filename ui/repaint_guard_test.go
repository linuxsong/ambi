package ui

import (
	"fmt"
	"reflect"
	"testing"
	"unique"

	"github.com/linuxsong/ambi/internal/layout"
)

// paintStyleFields is the audited field inventory. A nonzero paintBit is the
// explicit repaint allowlist; every other field must force a full build.
// Keep this table and the contributor rules in docs/ARCHITECTURE.md section 5
// current when adding a Style field. Mutators deliberately do not set bits.
var paintStyleFields = []struct {
	name     string
	paintBit uint64
	change   func(*Style)
}{
	{"set", 0, func(s *Style) { s.set = [2]uint64{sScrollbarVisibility, 1} }},
	{"layoutDirection", 0, func(s *Style) { s.layoutDirection = LayoutDirectionRightToLeft }},
	{"hidden", 0, func(s *Style) { s.hidden = true }},
	{"direction", 0, func(s *Style) { s.direction = dirColumn }},
	{"wrap", 0, func(s *Style) { s.wrap = true }},
	{"gapX", 0, func(s *Style) { s.gapX = 1 }},
	{"gapY", 0, func(s *Style) { s.gapY = 1 }},
	{"padding", 0, func(s *Style) { s.padding[0] = 1 }},
	{"margin", 0, func(s *Style) { s.margin[0] = 1 }},
	{"width", 0, func(s *Style) { s.width = px(1) }},
	{"height", 0, func(s *Style) { s.height = px(1) }},
	{"minW", 0, func(s *Style) { s.minW = px(1) }},
	{"minH", 0, func(s *Style) { s.minH = px(1) }},
	{"maxW", 0, func(s *Style) { s.maxW = px(1) }},
	{"maxH", 0, func(s *Style) { s.maxH = px(1) }},
	{"grow", 0, func(s *Style) { s.grow = 1 }},
	{"shrink", 0, func(s *Style) { s.shrink = 1 }},
	{"basis", 0, func(s *Style) { s.basis = px(1) }},
	{"alignItems", 0, func(s *Style) { s.alignItems = Center }},
	{"alignSelf", 0, func(s *Style) { s.alignSelf = Center }},
	{"alignCont", 0, func(s *Style) { s.alignCont = Center }},
	{"justify", 0, func(s *Style) { s.justify = Center }},
	{"absolute", 0, func(s *Style) { s.absolute = true }},
	{"inset", 0, func(s *Style) { s.inset[0] = px(1) }},
	{"overflowX", 0, func(s *Style) { s.overflowX = overflowHidden }},
	{"overflowY", 0, func(s *Style) { s.overflowY = overflowHidden }},
	{"scrollbarVisibility", 0, func(s *Style) { s.scrollbarVisibility = 1 }},
	{"bg", sBg, func(s *Style) { s.bg = RGB(0x2468ac) }},
	{"borderW", 0, func(s *Style) { s.borderW[0] = 1 }},
	{"borderC", sBorderC, func(s *Style) { s.borderC = RGB(0x2468ac) }},
	{"radii", 0, func(s *Style) { s.radii[0] = 1 }},
	{"opacity", 0, func(s *Style) { s.opacity = 0.5 }},
	{"textColor", sTextColor, func(s *Style) { s.textColor = RGB(0x2468ac) }},
	{"fontSize", 0, func(s *Style) { s.fontSize = 20 }},
	{"weight", 0, func(s *Style) { s.weight = Bold }},
	{"fontFamily", 0, func(s *Style) { s.fontFamily = FontFamilies(FontSerif).id }},
	{"textAlign", 0, func(s *Style) { s.textAlign = Center }},
	{"lineHeight", 0, func(s *Style) { s.lineHeight = 2 }},
	{"maxLines", 0, func(s *Style) { s.maxLines = 2 }},
	{"truncate", 0, func(s *Style) { s.truncate = true }},
	{"cursor", sCursor, func(s *Style) { s.cursor = CursorPointer }},
	{"underline", sUnderline, func(s *Style) { s.underline = UnderlineDashed }},
	{"overflowWrap", 0, func(s *Style) { s.overflowWrap = OverflowWrapAnywhere }},
	{"textScaleFixed", 0, func(s *Style) { s.textScaleFixed = true }},
	{"textRole", 0, func(s *Style) { s.textRole = TextRoleTitle }},
	{"transition", 0, func(s *Style) { s.transition = 1 }},
	{"delay", 0, func(s *Style) { s.delay = 1 }},
	{"ease", 0, func(s *Style) { s.ease = linearPreset }},
	{"motion", 0, func(s *Style) {
		s.motion = unique.Make(motionStyle{effect: effectStyle{originX: 1}, enterMotion: Motion{X: 1}, layoutKey: "other"})
	}},
	{"layoutRare", 0, func(s *Style) { s.layoutRare = unique.Make(layoutRareStyle{paddingLogical: [2]float32{1, 0}}) }},
	{"paintRare", 0, func(s *Style) { s.paintRare = unique.Make(paintRareStyle{shadow: BoxShadow{Blur: 1}}) }},
	{"lang", 0, func(s *Style) { s.lang = internLang("ja") }},
}

// paintLayoutRareFields is the audited field inventory for layoutRareStyle.
// Every field affects layout and is excluded from the repaint allowlist.
var paintLayoutRareFields = []struct {
	name   string
	change func(*layoutRareStyle)
}{
	{"paddingLogical", func(r *layoutRareStyle) { r.paddingLogical[0] = 4 }},
	{"marginLogical", func(r *layoutRareStyle) { r.marginLogical[0] = 4 }},
	{"borderLogical", func(r *layoutRareStyle) { r.borderLogical[0] = 2 }},
	{"insetLogical", func(r *layoutRareStyle) { r.insetLogical[0] = px(4) }},
	{"gridColumns", func(r *layoutRareStyle) {
		r.gridColumns = buildGridTemplateTracks("GridColumns", []GridTrack{TrackFixed(80)})
	}},
	{"gridRows", func(r *layoutRareStyle) {
		r.gridRows = buildGridTemplateTracks("GridRows", []GridTrack{TrackFixed(40)})
	}},
	{"gridAutoRows", func(r *layoutRareStyle) { r.gridAutoRows = buildGridAutoTrack("GridAutoRows", TrackFixed(32)) }},
	{"gridAutoColumns", func(r *layoutRareStyle) { r.gridAutoColumns = buildGridAutoTrack("GridAutoColumns", TrackFixed(64)) }},
	{"gridColumn", func(r *layoutRareStyle) { r.gridColumn = encodeGridLine(1) }},
	{"gridRow", func(r *layoutRareStyle) { r.gridRow = encodeGridLine(1) }},
	{"gridColumnSpan", func(r *layoutRareStyle) { r.gridColumnSpan = encodeGridSpan(2) }},
	{"gridRowSpan", func(r *layoutRareStyle) { r.gridRowSpan = encodeGridSpan(2) }},
	{"gridAutoFlow", func(r *layoutRareStyle) { r.gridAutoFlow = GridAutoFlowColumn }},
	{"justifyItems", func(r *layoutRareStyle) { r.justifyItems = End }},
	{"justifySelf", func(r *layoutRareStyle) { r.justifySelf = Center }},
	{"controlSize", func(r *layoutRareStyle) { r.controlSize = ControlSizeCompact }},
}

func TestPaintCompatibleFieldGuard(t *testing.T) {
	typ := reflect.TypeFor[Style]()
	covered := make(map[string]bool)
	var allowedBits uint64
	for _, rule := range paintStyleFields {
		if covered[rule.name] {
			t.Fatalf("duplicate Style field %q in paintStyleFields", rule.name)
		}
		covered[rule.name] = true
		allowedBits |= rule.paintBit
		t.Run(rule.name, func(t *testing.T) {
			if _, ok := typ.FieldByName(rule.name); !ok {
				t.Fatalf("stale Style field %q in paintStyleFields", rule.name)
			}
			a, b := Style{}, Style{}
			rule.change(&b)
			av, bv := reflect.ValueOf(a), reflect.ValueOf(b)
			for i := range typ.NumField() {
				if changed := !av.Field(i).Equal(bv.Field(i)); changed != (typ.Field(i).Name == rule.name) {
					t.Fatalf("mutator for %s must change only that field; mismatch at %s", rule.name, typ.Field(i).Name)
				}
			}
			want := rule.paintBit != 0
			if paintCompatible(a, b) != want || paintCompatible(b, a) != want {
				t.Errorf("paintCompatible(%s) disagrees with paintStyleFields allowlist (want %v)", rule.name, want)
			}
		})
	}
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; !covered[name] {
			t.Errorf("Style.%s is missing from paintStyleFields; update ui/repaint_guard_test.go and docs/ARCHITECTURE.md section 5", name)
		}
	}
	// Exercise every bit in both declaration words, including currently unused
	// bits: new declarations must default to a full build, independently of
	// their stored value.
	for i := range 64 {
		bit := uint64(1) << i
		a := Style{}
		b0 := Style{set: [2]uint64{bit, 0}}
		want := allowedBits&bit != 0
		if paintCompatible(a, b0) != want || paintCompatible(b0, a) != want {
			t.Errorf("Style.set[0] bit %d disagrees with paintStyleFields allowlist (want %v)", i, want)
		}
		b1 := Style{set: [2]uint64{0, bit}}
		if paintCompatible(a, b1) || paintCompatible(b1, a) {
			t.Errorf("Style.set[1] bit %d allowed a repaint", i)
		}
	}
}

func TestPaintCompatibleLayoutRareFieldGuard(t *testing.T) {
	typ := reflect.TypeFor[layoutRareStyle]()
	covered := make(map[string]bool)
	for _, rule := range paintLayoutRareFields {
		if covered[rule.name] {
			t.Fatalf("duplicate layoutRareStyle field %q in paintLayoutRareFields", rule.name)
		}
		covered[rule.name] = true
		t.Run(rule.name, func(t *testing.T) {
			if _, ok := typ.FieldByName(rule.name); !ok {
				t.Fatalf("stale layoutRareStyle field %q in paintLayoutRareFields", rule.name)
			}
			var aRare, bRare layoutRareStyle
			rule.change(&bRare)
			av, bv := reflect.ValueOf(aRare), reflect.ValueOf(bRare)
			for i := range typ.NumField() {
				if changed := !av.Field(i).Equal(bv.Field(i)); changed != (typ.Field(i).Name == rule.name) {
					t.Fatalf("mutator for layoutRareStyle.%s must change only that field; mismatch at %s", rule.name, typ.Field(i).Name)
				}
			}
			a, b := Style{}, Style{layoutRare: unique.Make(bRare)}
			if paintCompatible(a, b) || paintCompatible(b, a) {
				t.Errorf("paintCompatible(layoutRare.%s) allowed a repaint", rule.name)
			}
		})
	}
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; !covered[name] {
			t.Errorf("layoutRareStyle.%s is missing from paintLayoutRareFields; update ui/repaint_guard_test.go", name)
		}
	}

	// Probe dirGrid direction transition and every grid Style setter.
	dirA, dirB := Style{direction: dirRow}, Style{direction: dirGrid}
	if paintCompatible(dirA, dirB) || paintCompatible(dirB, dirA) {
		t.Error("paintCompatible(dirRow, dirGrid) allowed a repaint")
	}
	setters := []struct {
		name  string
		apply func(*Style)
	}{
		{"Grid", func(s *Style) { s.Grid() }},
		{"GridColumns", func(s *Style) { s.GridColumns(TrackFixed(100)) }},
		{"GridRows", func(s *Style) { s.GridRows(TrackFixed(40)) }},
		{"GridColumnCount", func(s *Style) { s.GridColumnCount(2) }},
		{"GridAutoRows", func(s *Style) { s.GridAutoRows(TrackFixed(32)) }},
		{"GridAutoColumns", func(s *Style) { s.GridAutoColumns(TrackFixed(64)) }},
		{"GridAutoFlow", func(s *Style) { s.GridAutoFlow(GridAutoFlowColumn) }},
		{"GridAutoFlowDefault", func(s *Style) { s.GridAutoFlow(GridAutoFlowRow) }},
		{"JustifyItems", func(s *Style) { s.JustifyItems(End) }},
		{"GridColumn", func(s *Style) { s.GridColumn(1) }},
		{"GridRow", func(s *Style) { s.GridRow(1) }},
		{"GridColumnAuto", func(s *Style) { s.GridColumnAuto() }},
		{"GridRowAuto", func(s *Style) { s.GridRowAuto() }},
		{"GridColumnSpan", func(s *Style) { s.GridColumnSpan(2) }},
		{"GridRowSpan", func(s *Style) { s.GridRowSpan(2) }},
		{"JustifySelf", func(s *Style) { s.JustifySelf(Center) }},
		{"ControlSizeInherit", func(s *Style) { s.ControlSize(ControlSizeInherit) }},
		{"ControlSizeCompact", func(s *Style) { s.ControlSize(ControlSizeCompact) }},
		{"ControlSizeRegular", func(s *Style) { s.ControlSize(ControlSizeRegular) }},
		{"ControlSizeLarge", func(s *Style) { s.ControlSize(ControlSizeLarge) }},
	}
	for _, tc := range setters {
		var a, b Style
		tc.apply(&b)
		if paintCompatible(a, b) || paintCompatible(b, a) {
			t.Errorf("grid setter %s allowed a repaint", tc.name)
		}
	}
	// Ensure layout import is verified via a zero/non-zero track check.
	if layout.MaxGridTracks != 10000 {
		t.Fatalf("MaxGridTracks = %d, want 10000", layout.MaxGridTracks)
	}
}

var paintRareStyleFields = []struct {
	name   string
	change func(*paintRareStyle)
}{
	{"shadow", func(p *paintRareStyle) { p.shadow = BoxShadow{Blur: 1} }},
	{"radiiLogical", func(p *paintRareStyle) { p.radiiLogical[0] = 4 }},
	{"elevation", func(p *paintRareStyle) { p.elevation = ElevationRaised }},
}

func TestPaintCompatiblePaintRareFieldGuard(t *testing.T) {
	typ := reflect.TypeFor[paintRareStyle]()
	covered := make(map[string]bool)
	for _, rule := range paintRareStyleFields {
		if covered[rule.name] {
			t.Fatalf("duplicate paintRareStyle field %q", rule.name)
		}
		covered[rule.name] = true
		t.Run(rule.name, func(t *testing.T) {
			if _, ok := typ.FieldByName(rule.name); !ok {
				t.Fatalf("stale paintRareStyle field %q", rule.name)
			}
			var aRare, bRare paintRareStyle
			rule.change(&bRare)
			av, bv := reflect.ValueOf(aRare), reflect.ValueOf(bRare)
			for i := range typ.NumField() {
				if changed := !av.Field(i).Equal(bv.Field(i)); changed != (typ.Field(i).Name == rule.name) {
					t.Fatalf("mutator for paintRareStyle.%s must change only that field; mismatch at %s", rule.name, typ.Field(i).Name)
				}
			}
			a, b := Style{}, Style{paintRare: unique.Make(bRare)}
			if paintCompatible(a, b) || paintCompatible(b, a) {
				t.Errorf("paintCompatible(paintRare.%s) allowed a repaint", rule.name)
			}
		})
	}
	for i := range typ.NumField() {
		if name := typ.Field(i).Name; !covered[name] {
			t.Errorf("paintRareStyle.%s is missing from paintRareStyleFields; update ui/repaint_guard_test.go", name)
		}
	}

	setters := []struct {
		name  string
		apply func(*Style)
	}{
		{"Radius", func(s *Style) { s.Radius(6) }},
		{"RadiusTopLeft", func(s *Style) { s.RadiusTopLeft(6) }},
		{"RadiusTopRight", func(s *Style) { s.RadiusTopRight(6) }},
		{"RadiusBottomRight", func(s *Style) { s.RadiusBottomRight(6) }},
		{"RadiusBottomLeft", func(s *Style) { s.RadiusBottomLeft(6) }},
		{"RadiusTopStart", func(s *Style) { s.RadiusTopStart(6) }},
		{"RadiusTopEnd", func(s *Style) { s.RadiusTopEnd(6) }},
		{"RadiusBottomEnd", func(s *Style) { s.RadiusBottomEnd(6) }},
		{"RadiusBottomStart", func(s *Style) { s.RadiusBottomStart(6) }},
		{"ElevationNone", func(s *Style) { s.Elevation(ElevationNone) }},
		{"ElevationRaised", func(s *Style) { s.Elevation(ElevationRaised) }},
		{"ElevationFloating", func(s *Style) { s.Elevation(ElevationFloating) }},
		{"ElevationModal", func(s *Style) { s.Elevation(ElevationModal) }},
		{"DefaultBg", func(s *Style) { s.defaultBg(White) }},
		{"WidthAuto", func(s *Style) { s.WidthAuto() }},
		{"HeightAuto", func(s *Style) { s.HeightAuto() }},
		{"MaxWidthNone", func(s *Style) { s.MaxWidthNone() }},
		{"MaxHeightNone", func(s *Style) { s.MaxHeightNone() }},
	}
	for _, tc := range setters {
		var a, b Style
		tc.apply(&b)
		if paintCompatible(a, b) || paintCompatible(b, a) {
			t.Errorf("setter %s allowed a repaint", tc.name)
		}
	}
}

func TestPaintAllowlistExactFrames(t *testing.T) {
	for _, rule := range paintStyleFields {
		if rule.paintBit == 0 {
			continue
		}
		for _, declared := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/declared=%v", rule.name, declared), func(t *testing.T) {
				root := newView(func(*Cx) Element {
					hover := func(s *Style) { rule.change(s); s.set[0] |= rule.paintBit }
					var target interface {
						Element
						styleRef() *Style
					}
					if rule.paintBit == sUnderline {
						target = Text("underline probe").ID("target").Width(120).HoverStyle(hover)
					} else {
						target = Div().ID("target").Width(120).Height(50).BorderWidth(1).
							HoverStyle(hover).Child(Text("inherited").ID("text"))
					}
					if declared {
						target.styleRef().set[0] |= rule.paintBit
					}
					return Div().ID("root").Column().Child(target)
				})
				h := NewHeadless(root, HeadlessOptions{Width: 200, Height: 100, verifyIncremental: true})
				defer h.Close()
				noErrors(t, h)
				var before *frame
				var snapshot repaintFrameSnapshot
				var layouts, renders int
				h.do(func() {
					before, layouts, renders = h.w.presented, h.w.layouts, h.w.renders
					snapshot = snapshotRepaintFrame(before)
				})
				for _, hovered := range []bool{true, false} {
					h.do(func() {
						h.w.state("root/target").setHovered(hovered)
						h.w.markPaintState("root/target")
					})
					assertStateRepaint(t, h, true) // also checks the exact full-build oracle
					h.do(func() {
						f := h.w.presented
						assertRepaintSnapshot(t, snapshot)
						if h.w.layouts != layouts || h.w.renders != renders || f.semHash != before.semHash || f.axHash != before.axHash {
							t.Error("allowed paint change rebuilt, laid out, or changed semantic hashes")
						}
						before.byID.each(func(id string, old *node) {
							if n := f.byID.get(id); n != old || n.bounds != old.bounds {
								t.Errorf("allowed paint change replaced node or bounds: %s", id)
							}
						})
						want := before.byID.get("root/target").style
						if hovered {
							rule.change(&want)
							want.set[0] |= rule.paintBit
						}
						n := f.byID.get("root/target")
						got := n.style
						if override, ok := f.paintOverrides[n]; ok {
							got = override
						}
						if got != want {
							t.Error("repaint lost the allowed field or its declaration bit")
						}
					})
				}
			})
		}
	}
}
