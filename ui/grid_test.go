package ui

import (
	"fmt"
	"math"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unique"
	"unsafe"

	"github.com/linuxsong/ambi/internal/layout"
)

func assertClose(t *testing.T, name string, got, want, tol float32) {
	t.Helper()
	if diff := float32(math.Abs(float64(got - want))); diff > tol {
		t.Fatalf("%s = %v, want %v (diff %v > %v)", name, got, want, diff, tol)
	}
}

func TestGridFormLayout(t *testing.T) {
	colName := RGB(0x221101)
	colField := RGB(0x221102)
	colLong := RGB(0x221103)
	colEmail := RGB(0x221104)

	for _, scale := range []float32{1, 1.5, 2} {
		t.Run(fmt.Sprintf("scale=%g", scale), func(t *testing.T) {
			nameVal := "Ada"
			emailVal := "ada@example.com"
			notesVal := "Line 1\nLine 2"
			v := newView(func(*Cx) Element {
				return Grid(
					Text("Name").ID("lbl-name").FontSize(12).TextColor(colName),
					TextField("name", nameVal).OnChange(func(_ *Cx, s string) { nameVal = s }).FontSize(14).TextColor(colField),
					Text("Email Address").ID("lbl-email").FontSize(16).Bold().TextColor(colLong),
					TextField("email", emailVal).OnChange(func(_ *Cx, s string) { emailVal = s }).Height(42).FontSize(14).TextColor(colEmail),
					Text("Notes").ID("lbl-notes").AlignSelf(Start),
					TextArea("notes", notesVal).OnChange(func(_ *Cx, s string) { notesVal = s }).Rows(3),
					Row(
						Button("cancel", "Cancel"),
						Button("save", "Save").Primary(),
					).ID("actions").Gap(8).GridColumn(1).JustifySelf(End),
				).ID("form").
					GridColumns(TrackMaxContent, TrackFraction(1)).
					GapX(12).GapY(8).
					AlignItems(Baseline).
					Padding(16)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 360, Scale: scale, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			var (
				form, lblName, nameField, lblEmail, emailField, lblNotes, notesArea, actions *node
			)
			h.do(func() {
				byID := h.w.presented.byID
				form = byID.get("form")
				lblName = byID.get("form/lbl-name")
				nameField = byID.get("form/name")
				lblEmail = byID.get("form/lbl-email")
				emailField = byID.get("form/email")
				lblNotes = byID.get("form/lbl-notes")
				notesArea = byID.get("form/notes")
				actions = byID.get("form/actions")
			})

			// Column 0 shares the widest label's max-content width; default JustifyItems stretches
			// shorter labels to the shared column width (wider than "Name"'s own text width).
			if lblName.bounds.Width != lblEmail.bounds.Width {
				t.Fatalf("expected col 0 labels to share column width: Name=%v Email=%v", lblName.bounds.Width, lblEmail.bounds.Width)
			}
			if lblEmail.bounds.Width <= lblName.para.Width/scale+10 {
				t.Fatalf("expected shared col 0 width (%v) to exceed 'Name' text width (%v)", lblEmail.bounds.Width, lblName.para.Width/scale)
			}
			col1X := form.contentBox().X + lblEmail.bounds.Width + 12
			assertClose(t, "name field X", nameField.bounds.X, col1X, 1)
			assertClose(t, "email field X", emailField.bounds.X, col1X, 1)
			assertClose(t, "notes area X", notesArea.bounds.X, col1X, 1)
			// Column 1 stretches to the form content right edge.
			contentRight := form.contentBox().X + form.contentBox().Width
			assertClose(t, "name field right", nameField.bounds.X+nameField.bounds.Width, contentRight, 1)
			assertClose(t, "email field right", emailField.bounds.X+emailField.bounds.Width, contentRight, 1)

			// Baseline alignment within row 0 and row 1.
			assertBaselinesClose(t, "row0 glyph", baselineGlyphY(t, h, colName), baselineGlyphY(t, h, colField), 1.0)
			assertBaselinesClose(t, "row0 para", baselineOfNode(t, h, "form/lbl-name"), baselineOfNode(t, h, "form/name"), 1.0)
			assertBaselinesClose(t, "row1 glyph", baselineGlyphY(t, h, colLong), baselineGlyphY(t, h, colEmail), 1.0)
			assertBaselinesClose(t, "row1 para", baselineOfNode(t, h, "form/lbl-email"), baselineOfNode(t, h, "form/email"), 1.0)

			// AlignSelf(Start) keeps Notes top-aligned with the TextArea border top.
			assertClose(t, "notes label Y", lblNotes.bounds.Y, notesArea.bounds.Y, 1)

			// Action row placed in column 1 and right-aligned via JustifySelf(End).
			if actions.bounds.X < col1X-1 {
				t.Fatalf("actions X=%v before column 1 (%v)", actions.bounds.X, col1X)
			}
			assertClose(t, "actions right", actions.bounds.X+actions.bounds.Width, contentRight, 1)
			if actions.bounds.Y < notesArea.bounds.Y+notesArea.bounds.Height+7 {
				t.Fatalf("actions Y=%v did not advance below notes (%v+%v)", actions.bounds.Y, notesArea.bounds.Y, notesArea.bounds.Height)
			}
		})
	}
}

func TestGridSpan(t *testing.T) {
	clicked := ""
	v := newView(func(*Cx) Element {
		g := Grid(
			Div().ID("header").GridColumn(0).GridColumnSpan(3).Height(30),
			Div().ID("sidebar").GridColumn(0).GridRow(1).GridRowSpan(2),
			Div().ID("main").GridColumn(1).GridColumnSpan(2).GridRow(1).Height(40),
			Div().ID("foot-a").GridColumn(1).GridRow(2).Height(50),
			Div().ID("foot-b").GridColumn(2).GridRow(2).Height(50),
			// Auto-placed span-2 item lands on row 3, columns 0..1.
			Div().ID("auto-span").GridColumnSpan(2).Height(24),
			// Overlapping cell (row 3, col 2): second child draws on top and hits first (ADR-058 §4.6).
			Div().ID("overlap-back").Label("Back").GridColumn(2).GridRow(3).Height(24).
				OnClick(func(*Cx) { clicked = "back" }),
			Div().ID("overlap-front").Label("Front").GridColumn(2).GridRow(3).Height(24).
				OnClick(func(*Cx) { clicked = "front" }),
		).ID("grid").
			GridColumns(TrackFixed(100), TrackFixed(120), TrackFixed(80)).
			GapX(10).GapY(8)
		return Div().Column().AlignItems(Start).Child(g)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var header, sidebar, mainB, footA, footB, autoSpan, back, front Rect
	h.do(func() {
		byID := h.w.presented.byID
		header = byID.get("grid/header").bounds
		sidebar = byID.get("grid/sidebar").bounds
		mainB = byID.get("grid/main").bounds
		footA = byID.get("grid/foot-a").bounds
		footB = byID.get("grid/foot-b").bounds
		autoSpan = byID.get("grid/auto-span").bounds
		back = byID.get("grid/overlap-back").bounds
		front = byID.get("grid/overlap-front").bounds
	})

	// Total width = 100 + 10 + 120 + 10 + 80 = 320.
	assertClose(t, "header.Width", header.Width, 320, 0.5)
	assertClose(t, "sidebar.X", sidebar.X, 0, 0.5)
	assertClose(t, "sidebar.Y", sidebar.Y, 38, 0.5)           // 30 + 8
	assertClose(t, "sidebar.Height", sidebar.Height, 98, 0.5) // 40 + 8 + 50
	assertClose(t, "main.X", mainB.X, 110, 0.5)               // 100 + 10
	assertClose(t, "main.Width", mainB.Width, 210, 0.5)       // 120 + 10 + 80
	assertClose(t, "footA.X", footA.X, 110, 0.5)
	assertClose(t, "footA.Y", footA.Y, 86, 0.5) // 30 + 8 + 40 + 8
	assertClose(t, "footB.X", footB.X, 240, 0.5)
	assertClose(t, "autoSpan.X", autoSpan.X, 0, 0.5)
	assertClose(t, "autoSpan.Width", autoSpan.Width, 230, 0.5) // 100 + 10 + 120
	assertClose(t, "autoSpan.Y", autoSpan.Y, 144, 0.5)         // 86 + 50 + 8
	if back != front {
		t.Fatalf("overlapping items have different bounds: back=%+v front=%+v", back, front)
	}

	// Clicking the overlapping cell hits the later sibling ("front").
	frontSem := h.Find("grid/overlap-front")
	if frontSem == nil {
		t.Fatal("overlap-front missing from semantics")
	}
	h.ClickAt(frontSem.Bounds[0]+frontSem.Bounds[2]/2, frontSem.Bounds[1]+frontSem.Bounds[3]/2)
	if clicked != "front" {
		t.Fatalf("overlap click hit %q, want \"front\"", clicked)
	}
}

func TestGridRightToLeft(t *testing.T) {
	v := newView(func(*Cx) Element {
		g := Grid(
			Button("b0", "Col0").GridColumn(0).GridRow(0).Width(40),
			Button("b1", "Col1").GridColumn(1).GridRow(0).Width(40).JustifySelf(End),
			Button("b2", "Col2").GridColumn(2).GridRow(0).Width(40),
			Button("span01", "Span01").GridColumn(0).GridColumnSpan(2).GridRow(1).JustifySelf(Stretch),
		).ID("grid").
			GridColumns(TrackFixed(100), TrackFixed(100), TrackFixed(100)).
			GapX(10).GapY(8).
			JustifyItems(Start).
			Width(320)
		return Div().Column().AlignItems(Start).Child(g)
	})
	h := NewHeadless(v, HeadlessOptions{
		Width: 400, Height: 240, LayoutDirection: LayoutDirectionRightToLeft, verifyIncremental: true,
	})
	defer h.Close()
	noErrors(t, h)

	var gridB, b0, b1, b2, span Rect
	h.do(func() {
		byID := h.w.presented.byID
		gridB = byID.get("grid").bounds
		b0 = byID.get("grid/b0").bounds
		b1 = byID.get("grid/b1").bounds
		b2 = byID.get("grid/b2").bounds
		span = byID.get("grid/span01").bounds
	})

	// Relative to grid.X: col 0 is 220..320 (Start aligns right -> +280),
	// col 1 is 110..210 (End aligns left -> +110), col 2 is 0..100 (Start -> +60).
	assertClose(t, "RTL b0.X", b0.X-gridB.X, 280, 0.5)
	assertClose(t, "RTL b1.X", b1.X-gridB.X, 110, 0.5)
	assertClose(t, "RTL b2.X", b2.X-gridB.X, 60, 0.5)
	// Span of columns 0..1 extends leftward across +110..+320 (width 210).
	assertClose(t, "RTL span.X", span.X-gridB.X, 110, 0.5)
	assertClose(t, "RTL span.Width", span.Width, 210, 0.5)

	// Tab focus and semantic order stay in source declaration order.
	wantOrder := []string{"grid/b0", "grid/b1", "grid/b2", "grid/span01"}
	for _, want := range wantOrder {
		if err := h.Press("tab"); err != nil {
			t.Fatalf("tab: %v", err)
		}
		if got := h.Focused(); got != want {
			t.Fatalf("focused = %q, want %q", got, want)
		}
	}
}

func TestGridStyleSetters(t *testing.T) {
	t.Run("declaration_bits_and_rare_size", func(t *testing.T) {
		if unsafe.Sizeof(uintptr(0)) == 8 {
			if got := unsafe.Sizeof(layoutRareStyle{}); got != 88 {
				t.Fatalf("unsafe.Sizeof(layoutRareStyle{}) = %d, want 88", got)
			}
		}
		if sGridBits&(1<<16) != 0 {
			t.Fatal("sGridBits encroached on bit 16 (reserved for ADR-074 sControlSize)")
		}
		if sGridBits&^set1LayoutBandMask != 0 {
			t.Fatalf("sGridBits (%#x) escaped layout band (%#x)", sGridBits, set1LayoutBandMask)
		}
		wantBits := []struct {
			name string
			bit  uint64
			pos  uint
		}{
			{"sGridColumns", sGridColumns, 17},
			{"sGridRows", sGridRows, 18},
			{"sGridColumn", sGridColumn, 19},
			{"sGridRow", sGridRow, 20},
			{"sGridColumnSpan", sGridColumnSpan, 21},
			{"sGridRowSpan", sGridRowSpan, 22},
			{"sJustifyItems", sJustifyItems, 23},
			{"sJustifySelf", sJustifySelf, 24},
			{"sGridAutoRows", sGridAutoRows, 25},
			{"sGridAutoFlow", sGridAutoFlow, 26},
			{"sGridAutoColumns", sGridAutoColumns, 27},
		}
		for _, tc := range wantBits {
			if tc.bit != 1<<tc.pos {
				t.Errorf("%s = %#x, want 1<<%d", tc.name, tc.bit, tc.pos)
			}
		}
		// Zero-value setters must not intern layoutRare handles.
		var s Style
		s.GridColumnAuto().GridRowAuto().GridAutoFlow(GridAutoFlowRow).GridAutoRows(TrackAuto).GridAutoColumns(TrackAuto).GridColumns().GridRows()
		if s.layoutRare != (unique.Handle[layoutRareStyle]{}) {
			t.Fatal("default/auto grid declarations unexpectedly interned layoutRare handle")
		}
	})

	t.Run("track_comparability_and_zero_normalization", func(t *testing.T) {
		negZero := float32(math.Copysign(0, -1))
		if (GridTrack{}) != TrackAuto {
			t.Fatal("zero GridTrack != TrackAuto")
		}
		if TrackFixed(0) != TrackFixed(negZero) {
			t.Fatal("TrackFixed(-0.0) != TrackFixed(0)")
		}
		if TrackPercent(0) != TrackPercent(negZero) {
			t.Fatal("TrackPercent(-0.0) != TrackPercent(0)")
		}
		if TrackFraction(0) != TrackFraction(negZero) {
			t.Fatal("TrackFraction(-0.0) != TrackFraction(0)")
		}
		if TrackFitContent(0) != TrackFitContent(negZero) {
			t.Fatal("TrackFitContent(-0.0) != TrackFitContent(0)")
		}
		if TrackRepeat(2, TrackFixed(50), TrackFraction(1)) != TrackRepeat(2, TrackFixed(50), TrackFraction(1)) {
			t.Fatal("identical TrackRepeat values did not compare equal")
		}
		if TrackRepeatAutoFill(TrackFixed(100)) == TrackRepeatAutoFit(TrackFixed(100)) {
			t.Fatal("AutoFill and AutoFit should not compare equal")
		}
		// Invalid tracks containing NaN remain comparable (no NaN retained in float fields).
		nanTrack := TrackFixed(float32(math.NaN()))
		if nanTrack != nanTrack { //nolint:gocritic // dupSubExpr: intentionally tests reflexivity after NaN sanitization
			t.Fatal("invalid NaN track failed self-equality")
		}
	})

	t.Run("container_vs_item_method_surfaces", func(t *testing.T) {
		containerMethods := []string{
			"Grid", "GridColumns", "GridRows", "GridColumnCount",
			"GridAutoRows", "GridAutoColumns", "GridAutoFlow", "JustifyItems",
		}
		itemMethods := []string{
			"GridColumn", "GridRow", "GridColumnAuto", "GridRowAuto",
			"GridColumnSpan", "GridRowSpan", "JustifySelf",
		}
		divType := reflect.TypeOf((*DivElement)(nil))
		textType := reflect.TypeOf((*TextElement)(nil))
		btnType := reflect.TypeOf((*ButtonElement)(nil))
		gvType := reflect.TypeOf((*GridViewElement[int])(nil))
		for _, m := range containerMethods {
			if _, ok := divType.MethodByName(m); !ok {
				t.Errorf("DivElement missing container method %s", m)
			}
			for _, other := range []reflect.Type{textType, btnType, gvType} {
				if _, ok := other.MethodByName(m); ok {
					t.Errorf("%s unexpectedly exposes container method %s", other, m)
				}
			}
		}
		for _, m := range itemMethods {
			for _, typ := range []reflect.Type{divType, textType, btnType, gvType} {
				if _, ok := typ.MethodByName(m); !ok {
					t.Errorf("%s missing item method %s", typ, m)
				}
			}
		}
	})

	t.Run("mutual_exclusion_overrides_and_tracks", func(t *testing.T) {
		// Last direction call wins (Grid <-> Row/Column).
		var s Style
		s.Grid().Row()
		if s.direction != dirRow {
			t.Fatalf("Grid().Row() direction = %v, want dirRow", s.direction)
		}
		s.Column().Grid()
		if s.direction != dirGrid {
			t.Fatalf("Column().Grid() direction = %v, want dirGrid", s.direction)
		}

		// Style.apply overrides for GridColumnAuto / GridRowAuto / GridAutoFlow / GridAutoRows / GridColumns.
		var base Style
		base.Grid().
			GridColumns(TrackFixed(50), TrackFixed(60)).
			GridRows(TrackFixed(20)).
			GridAutoRows(TrackFixed(40)).
			GridAutoColumns(TrackFixed(80)).
			GridAutoFlow(GridAutoFlowColumnDense).
			JustifyItems(End).
			GridColumn(2).
			GridRow(3).
			GridColumnSpan(4).
			GridRowSpan(5).
			JustifySelf(Center)

		var over Style
		over.GridColumns().
			GridRows().
			GridAutoRows(TrackAuto).
			GridAutoColumns(TrackAuto).
			GridAutoFlow(GridAutoFlowRow).
			JustifyItems(Start).
			GridColumnAuto().
			GridRowAuto().
			GridColumnSpan(1).
			GridRowSpan(1).
			JustifySelf(End)

		merged := base
		merged.apply(&over)
		lv := merged.layoutRareValues()
		if !lv.gridColumns.IsEmpty() || !lv.gridRows.IsEmpty() ||
			!lv.gridAutoRows.IsEmpty() || !lv.gridAutoColumns.IsEmpty() ||
			lv.gridAutoFlow != GridAutoFlowRow || lv.justifyItems != Start ||
			lv.gridColumn != 0 || lv.gridRow != 0 ||
			lv.gridColumnSpan != 1 || lv.gridRowSpan != 1 || lv.justifySelf != End {
			t.Fatalf("merged layoutRareStyle mismatch: %+v", lv)
		}

		// Hidden(true) takes precedence over Grid().
		hiddenGrid := Style{}
		hiddenGrid.Grid().Hidden(true)
		if ls := toLayoutStyle(&hiddenGrid, LayoutDirectionLeftToRight); ls.Display != layout.DisplayNone {
			t.Fatalf("hidden grid Display = %v, want DisplayNone", ls.Display)
		}
	})

	t.Run("track_primitives_and_repeat_layout", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Column(
				// GridColumnCount(3): equal 100px columns even with wide content in col 0.
				Grid(
					Div().ID("eq0").Height(20).Child(Div().Width(200).Height(10)),
					Div().ID("eq1").Height(20),
					Div().ID("eq2").Height(20),
				).ID("equal").GridColumnCount(3).Width(300),
				// TrackRepeat + TrackPercent + TrackFitContent + TrackMinMax.
				// Use wrappable text in TrackFitContent(80) so min-content < 80 < max-content.
				Grid(
					Div().ID("p0").Height(20),
					Div().ID("p1").Height(20),
					Text("one two three four five six seven eight").ID("p2"),
					Div().ID("p3").Height(20),
				).ID("mixed").GridColumns(
					TrackRepeat(2, TrackPercent(20)),
					TrackFitContent(80),
					TrackMinMax(TrackFixed(40), TrackFraction(1)),
				).Width(300),
				// TrackRepeatAutoFill vs TrackRepeatAutoFit with 2 items in 320px (3 x 100px tracks fit).
				Grid(
					Div().ID("afill0").Height(20),
					Div().ID("afill1").Height(20),
				).ID("autofill").GridColumns(TrackRepeatAutoFill(TrackMinMax(TrackFixed(100), TrackFraction(1)))).Width(320),
				Grid(
					Div().ID("afit0").Height(20),
					Div().ID("afit1").Height(20),
				).ID("autofit").GridColumns(TrackRepeatAutoFit(TrackMinMax(TrackFixed(100), TrackFraction(1)))).Width(320),
				// JustifyItems(Baseline) and JustifySelf(Baseline) behave as Start.
				Grid(
					Div().ID("jb0").Width(30).Height(20),
					Div().ID("jb1").Width(30).Height(20).JustifySelf(Baseline),
				).ID("jbase").GridColumns(TrackFixed(100), TrackFixed(100)).JustifyItems(Baseline).Width(200),
			).ID("root").AlignItems(Start).Gap(4)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		var eq0, eq1, eq2, p0, p1, p2, p3, afill0, afit0, afit1, jb0, jb1 Rect
		h.do(func() {
			byID := h.w.presented.byID
			eq0 = byID.get("root/equal/eq0").bounds
			eq1 = byID.get("root/equal/eq1").bounds
			eq2 = byID.get("root/equal/eq2").bounds
			p0 = byID.get("root/mixed/p0").bounds
			p1 = byID.get("root/mixed/p1").bounds
			p2 = byID.get("root/mixed/p2").bounds
			p3 = byID.get("root/mixed/p3").bounds
			afill0 = byID.get("root/autofill/afill0").bounds
			afit0 = byID.get("root/autofit/afit0").bounds
			afit1 = byID.get("root/autofit/afit1").bounds
			jb0 = byID.get("root/jbase/jb0").bounds
			jb1 = byID.get("root/jbase/jb1").bounds
		})

		assertClose(t, "eq0.Width", eq0.Width, 100, 0.5)
		assertClose(t, "eq1.Width", eq1.Width, 100, 0.5)
		assertClose(t, "eq2.Width", eq2.Width, 100, 0.5)

		assertClose(t, "p0.Width", p0.Width, 60, 0.5)  // 20% of 300
		assertClose(t, "p1.Width", p1.Width, 60, 0.5)  // 20% of 300
		assertClose(t, "p2.Width", p2.Width, 80, 0.5)  // fit-content(80)
		assertClose(t, "p3.Width", p3.Width, 100, 0.5) // 1fr remaining

		// auto-fill keeps empty 3rd track -> each item gets 320/3 = ~106.67px.
		assertClose(t, "afill0.Width", afill0.Width, 320.0/3.0, 1.0)
		// auto-fit collapses empty 3rd track -> 2 items split 320px -> 160px each.
		assertClose(t, "afit0.Width", afit0.Width, 160, 1.0)
		assertClose(t, "afit1.Width", afit1.Width, 160, 1.0)

		// JustifyItems(Baseline) & JustifySelf(Baseline) align to Start (X=0, X=100).
		assertClose(t, "jb0.X", jb0.X, 0, 0.5)
		assertClose(t, "jb1.X", jb1.X, 100, 0.5)
	})

	t.Run("sameBase_equal_value_different_bits", func(t *testing.T) {
		cases := []struct {
			name string
			a, b *DivElement
		}{
			{"GridColumnAuto", Div().ID("x"), Div().ID("x").GridColumnAuto()},
			{"GridRowAuto", Div().ID("x"), Div().ID("x").GridRowAuto()},
			{"GridAutoFlowRow", Div().ID("x"), Div().ID("x").GridAutoFlow(GridAutoFlowRow)},
			{"GridAutoRowsAuto", Div().ID("x"), Div().ID("x").GridAutoRows(TrackAuto)},
			{"GridAutoColumnsAuto", Div().ID("x"), Div().ID("x").GridAutoColumns(TrackAuto)},
			{"GridColumnsEmpty", Div().ID("x"), Div().ID("x").GridColumns()},
			{"GridRowsEmpty", Div().ID("x"), Div().ID("x").GridRows()},
		}
		for _, tc := range cases {
			if tc.a.style.layoutRare != tc.b.style.layoutRare {
				t.Fatalf("%s: test expects identical zero layoutRare handles", tc.name)
			}
			if sameBase(&tc.a.base, &tc.b.base) {
				t.Errorf("%s: sameBase returned true for equal values with different declaration bits", tc.name)
			}
		}

		// End-to-end incremental check: switching between GridColumn(1) and GridColumnAuto()
		// inside a memoized grid container must rebuild and reposition without stale reuse.
		useAuto := false
		v := newView(func(*Cx) Element {
			item := Div().ID("item").Height(20)
			if useAuto {
				item.GridColumnAuto()
			} else {
				item.GridColumn(1)
			}
			return Grid(item).ID("g").GridColumns(TrackFixed(100), TrackFixed(100)).Width(200)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)
		assertClose(t, "col1 X", presentedNode(h, "g/item").bounds.X, 100, 0.5)
		update(h, v, func() { useAuto = true })
		noErrors(t, h)
		assertClose(t, "auto col X", presentedNode(h, "g/item").bounds.X, 0, 0.5)
	})
}

func TestGridAutoRows(t *testing.T) {
	overrideToAuto := false
	v := newView(func(*Cx) Element {
		g := Grid(
			Div().ID("r0").Child(Text("Row 0")),
			Div().ID("r1").Child(Text("Row 1")),
			Div().ID("r2").Child(Text("Row 2")),
		).ID("grid").
			GridColumns(TrackFixed(160)).
			GridRows(TrackFixed(28)).
			GridAutoRows(TrackFixed(44))
		if overrideToAuto {
			g.GridAutoRows(TrackAuto)
		}
		return Div().Column().AlignItems(Start).Child(g)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var r0, r1, r2 Rect
	h.do(func() {
		byID := h.w.presented.byID
		r0, r1, r2 = byID.get("grid/r0").bounds, byID.get("grid/r1").bounds, byID.get("grid/r2").bounds
	})
	// Row 0 uses explicit GridRows(28); implicit rows 1 & 2 use GridAutoRows(44).
	assertClose(t, "r0.Height", r0.Height, 28, 0.5)
	assertClose(t, "r1.Height", r1.Height, 44, 0.5)
	assertClose(t, "r2.Height", r2.Height, 44, 0.5)

	update(h, v, func() { overrideToAuto = true })
	noErrors(t, h)
	h.do(func() {
		byID := h.w.presented.byID
		r0, r1 = byID.get("grid/r0").bounds, byID.get("grid/r1").bounds
	})
	// Explicit row 0 remains 28; implicit rows shrink to content height (< 44).
	assertClose(t, "r0.Height after override", r0.Height, 28, 0.5)
	if r1.Height >= 40 {
		t.Fatalf("implicit row 1 did not revert to TrackAuto: height=%v", r1.Height)
	}
}

func TestGridAutoColumns(t *testing.T) {
	overrideToAuto := false
	v := newView(func(*Cx) Element {
		g := Grid(
			Div().ID("c0").Height(24).Child(Text("A")),
			Div().ID("c1").Height(24).Child(Text("B")),
			Div().ID("c2").Height(24).Child(Text("C")),
		).ID("grid").
			GridRows(TrackFixed(24)).
			GridColumns(TrackFixed(50)).
			GridAutoColumns(TrackFixed(90)).
			GridAutoFlow(GridAutoFlowColumn)
		if overrideToAuto {
			g.GridAutoColumns(TrackAuto)
		}
		return Div().Column().AlignItems(Start).Child(g)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 120, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var c0, c1, c2 Rect
	h.do(func() {
		byID := h.w.presented.byID
		c0, c1, c2 = byID.get("grid/c0").bounds, byID.get("grid/c1").bounds, byID.get("grid/c2").bounds
	})
	// Column 0 uses explicit GridColumns(50); implicit columns 1 & 2 use GridAutoColumns(90).
	assertClose(t, "c0.Width", c0.Width, 50, 0.5)
	assertClose(t, "c1.Width", c1.Width, 90, 0.5)
	assertClose(t, "c2.Width", c2.Width, 90, 0.5)

	update(h, v, func() { overrideToAuto = true })
	noErrors(t, h)
	h.do(func() {
		byID := h.w.presented.byID
		c0, c1 = byID.get("grid/c0").bounds, byID.get("grid/c1").bounds
	})
	assertClose(t, "c0.Width after override", c0.Width, 50, 0.5)
	if c1.Width >= 60 {
		t.Fatalf("implicit col 1 did not revert to TrackAuto: width=%v", c1.Width)
	}
}

func TestGridAutoFlow(t *testing.T) {
	for _, flow := range []GridAutoFlow{
		GridAutoFlowRow,
		GridAutoFlowColumn,
		GridAutoFlowRowDense,
		GridAutoFlowColumnDense,
	} {
		t.Run(fmt.Sprintf("flow=%d", flow), func(t *testing.T) {
			v := newView(func(*Cx) Element {
				if flow == GridAutoFlowRow || flow == GridAutoFlowRowDense {
					// 3-column grid: item A takes col 0; item B spans 2 cols (col 1..2);
					// item C spans 2 cols (row 1 col 0..1); item D is 1x1.
					// Actually force a gap on row 0 col 0 by putting item 0 at col 1,
					// item 1 spans 2 (cannot fit row 0 -> row 1 col 0..1),
					// item 2 (1x1): sparse -> row 1 col 2, dense -> backfills row 0 col 0!
					return Grid(
						Button("a", "A").GridColumn(1).GridColumnSpan(2),
						Button("b", "B").GridColumnSpan(2),
						Button("c", "C"),
					).ID("grid").
						GridColumns(TrackFixed(80), TrackFixed(80), TrackFixed(80)).
						GridAutoRows(TrackFixed(32)).
						GridAutoFlow(flow).
						Width(240)
				}
				// Column flow in a 3-row grid: item A at row 1 span 2 (col 0 row 1..2),
				// item B spans 2 rows (col 1 row 0..1), item C (1x1):
				// sparse -> col 1 row 2, dense -> backfills col 0 row 0!
				return Grid(
					Button("a", "A").GridRow(1).GridRowSpan(2),
					Button("b", "B").GridRowSpan(2),
					Button("c", "C"),
				).ID("grid").
					GridRows(TrackFixed(32), TrackFixed(32), TrackFixed(32)).
					GridAutoColumns(TrackFixed(80)).
					GridAutoFlow(flow).
					Height(96)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			var c Rect
			h.do(func() {
				c = h.w.presented.byID.get("grid/c").bounds
			})
			switch flow {
			case GridAutoFlowRow:
				// Sparse row: B sits at row 1 col 0..1, C lands at row 1 col 2 (x=160, y=32).
				assertClose(t, "row sparse c.X", c.X, 160, 0.5)
				assertClose(t, "row sparse c.Y", c.Y, 32, 0.5)
			case GridAutoFlowRowDense:
				// Dense row: C backfills row 0 col 0 (x=0, y=0).
				assertClose(t, "row dense c.X", c.X, 0, 0.5)
				assertClose(t, "row dense c.Y", c.Y, 0, 0.5)
			case GridAutoFlowColumn:
				// Sparse column: B sits at col 1 row 0..1, C lands at col 1 row 2 (x=80, y=64).
				assertClose(t, "col sparse c.X", c.X, 80, 0.5)
				assertClose(t, "col sparse c.Y", c.Y, 64, 0.5)
			case GridAutoFlowColumnDense:
				// Dense column: C backfills col 0 row 0 (x=0, y=0).
				assertClose(t, "col dense c.X", c.X, 0, 0.5)
				assertClose(t, "col dense c.Y", c.Y, 0, 0.5)
			}

			// Keyboard Tab order and semantic tree stay in source order even under Dense backfill.
			wantIDs := []string{"grid/a", "grid/b", "grid/c"}
			for _, want := range wantIDs {
				if err := h.Press("tab"); err != nil {
					t.Fatalf("tab: %v", err)
				}
				if got := h.Focused(); got != want {
					t.Fatalf("flow=%d: tab focus = %q, want %q (source order)", flow, got, want)
				}
			}
			var semIDs []string
			h.Tree().Walk(func(n *SemNode) {
				if n.Role == string(RoleButton) {
					semIDs = append(semIDs, n.ID)
				}
			})
			if strings.Join(semIDs, ",") != strings.Join(wantIDs, ",") {
				t.Fatalf("flow=%d: semantic order = %v, want %v", flow, semIDs, wantIDs)
			}
		})
	}
}

func TestGridValidationErrors(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	negInf := float32(math.Inf(-1))

	invalidCases := []struct {
		name string
		el   func() Element
	}{
		// Category 1: GridAutoRows / GridAutoColumns reject TrackRepeat*.
		{"auto_rows_repeat_count", func() Element {
			return Grid(Div()).GridAutoRows(TrackRepeat(2, TrackFixed(20)))
		}},
		{"auto_rows_repeat_autofill", func() Element {
			return Grid(Div()).GridAutoRows(TrackRepeatAutoFill(TrackFixed(20)))
		}},
		{"auto_rows_repeat_autofit", func() Element {
			return Grid(Div()).GridAutoRows(TrackRepeatAutoFit(TrackFixed(20)))
		}},
		{"auto_cols_repeat_count", func() Element {
			return Grid(Div()).GridAutoColumns(TrackRepeat(2, TrackFixed(20)))
		}},
		{"auto_cols_repeat_autofill", func() Element {
			return Grid(Div()).GridAutoColumns(TrackRepeatAutoFill(TrackFixed(20)))
		}},
		{"auto_cols_invalid_track", func() Element {
			return Grid(Div()).GridAutoColumns(TrackFixed(-10))
		}},

		// Category 2: TrackRepeatAutoFill / AutoFit reject empty, nested repeat, and tracks without fixed/percent component.
		{"autofill_empty", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill())
		}},
		{"autofit_empty", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFit())
		}},
		{"autofill_nested_repeat", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackRepeat(2, TrackFixed(50))))
		}},
		{"autofit_nested_autofill", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFit(TrackRepeatAutoFill(TrackFixed(50))))
		}},
		{"autofill_auto_track", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackAuto))
		}},
		{"autofill_fraction_track", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackFraction(1)))
		}},
		{"autofill_mincontent_track", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackMinContent))
		}},
		{"autofill_maxcontent_track", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackMaxContent))
		}},
		{"autofill_fitcontent_track", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackFitContent(100)))
		}},
		{"autofill_minmax_no_fixed", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackMinMax(TrackAuto, TrackFraction(1))))
		}},
		{"autofit_invalid_inner", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFit(TrackFixed(-5)))
		}},

		// Category 3: same axis rejects multiple auto-repeats or mixing auto-repeat with non-fixed tracks.
		{"axis_two_autofill", func() Element {
			return Grid(Div()).GridColumns(TrackRepeatAutoFill(TrackFixed(50)), TrackRepeatAutoFill(TrackFixed(60)))
		}},
		{"axis_autofill_and_autofit", func() Element {
			return Grid(Div()).GridRows(TrackRepeatAutoFill(TrackFixed(40)), TrackRepeatAutoFit(TrackFixed(40)))
		}},
		{"axis_autofill_with_fraction", func() Element {
			return Grid(Div()).GridColumns(TrackFraction(1), TrackRepeatAutoFill(TrackFixed(80)))
		}},
		{"axis_autofit_with_auto", func() Element {
			return Grid(Div()).GridColumns(TrackAuto, TrackRepeatAutoFit(TrackFixed(80)))
		}},
		{"axis_autofill_with_fitcontent", func() Element {
			return Grid(Div()).GridColumns(TrackFitContent(100), TrackRepeatAutoFill(TrackFixed(80)))
		}},
		{"axis_autofill_with_repeat_containing_auto", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(2, TrackAuto), TrackRepeatAutoFill(TrackFixed(80)))
		}},

		// Category 4: TrackMinMax validates min/max kinds, finite/non-negative bounds, no nested repeat/minmax, and same-unit min <= max.
		{"minmax_fraction_min", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFraction(1), TrackFixed(100)))
		}},
		{"minmax_fitcontent_min", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFitContent(50), TrackFixed(100)))
		}},
		{"minmax_fitcontent_max", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFixed(50), TrackFitContent(100)))
		}},
		{"minmax_nested_min", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackMinMax(TrackFixed(10), TrackFixed(20)), TrackFixed(100)))
		}},
		{"minmax_nested_max", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFixed(10), TrackMinMax(TrackFixed(20), TrackFixed(100))))
		}},
		{"minmax_repeat_min", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackRepeat(2, TrackFixed(10)), TrackFixed(100)))
		}},
		{"minmax_repeat_max", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFixed(10), TrackRepeatAutoFill(TrackFixed(50))))
		}},
		{"minmax_nan_min", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFixed(nan), TrackFixed(100)))
		}},
		{"minmax_neg_max", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFixed(10), TrackFixed(-1)))
		}},
		{"minmax_fixed_min_gt_max", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackFixed(200), TrackFixed(100)))
		}},
		{"minmax_percent_min_gt_max", func() Element {
			return Grid(Div()).GridColumns(TrackMinMax(TrackPercent(60), TrackPercent(40)))
		}},

		// Category 5: TrackRepeat / GridColumnCount positive int, GridColumn / GridRow < 0, Span <= 0, maxGridTracks(10000), invalid scalars & flow.
		{"repeat_count_zero", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(0, TrackFixed(50)))
		}},
		{"repeat_count_neg", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(-2, TrackFixed(50)))
		}},
		{"repeat_empty", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(2))
		}},
		{"repeat_nested", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(2, TrackRepeat(2, TrackFixed(10))))
		}},
		{"repeat_exceeds_max_tracks", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(5001, TrackFixed(10), TrackFixed(10)))
		}},
		{"column_count_zero", func() Element {
			return Grid(Div()).GridColumnCount(0)
		}},
		{"column_count_neg", func() Element {
			return Grid(Div()).GridColumnCount(-3)
		}},
		{"column_count_exceeds_max", func() Element {
			return Grid(Div()).GridColumnCount(layout.MaxGridTracks + 1)
		}},
		{"axis_sum_exceeds_max", func() Element {
			return Grid(Div()).GridColumns(TrackRepeat(6000, TrackFixed(10)), TrackRepeat(5000, TrackFixed(10)))
		}},
		{"grid_column_negative", func() Element {
			return Grid(Div().GridColumn(-1))
		}},
		{"grid_column_over_max", func() Element {
			return Grid(Div().GridColumn(layout.MaxGridTracks))
		}},
		{"grid_row_negative", func() Element {
			return Grid(Text("x").GridRow(-1))
		}},
		{"grid_row_over_max", func() Element {
			return Grid(Text("x").GridRow(layout.MaxGridTracks))
		}},
		{"grid_col_span_zero", func() Element {
			return Grid(Div().GridColumnSpan(0))
		}},
		{"grid_col_span_neg", func() Element {
			return Grid(Div().GridColumnSpan(-2))
		}},
		{"grid_col_span_over_max", func() Element {
			return Grid(Div().GridColumnSpan(layout.MaxGridTracks + 1))
		}},
		{"grid_row_span_zero", func() Element {
			return Grid(Div().GridRowSpan(0))
		}},
		{"grid_row_span_over_max", func() Element {
			return Grid(Div().GridRowSpan(layout.MaxGridTracks + 1))
		}},
		{"track_fixed_neg", func() Element {
			return Grid(Div()).GridColumns(TrackFixed(-1))
		}},
		{"track_fixed_inf", func() Element {
			return Grid(Div()).GridColumns(TrackFixed(inf))
		}},
		{"track_percent_neg", func() Element {
			return Grid(Div()).GridColumns(TrackPercent(-5))
		}},
		{"track_percent_nan", func() Element {
			return Grid(Div()).GridColumns(TrackPercent(nan))
		}},
		{"track_fraction_neg", func() Element {
			return Grid(Div()).GridColumns(TrackFraction(-0.5))
		}},
		{"track_fraction_neginf", func() Element {
			return Grid(Div()).GridColumns(TrackFraction(negInf))
		}},
		{"track_fitcontent_neg", func() Element {
			return Grid(Div()).GridColumns(TrackFitContent(-1))
		}},
		{"track_fitcontent_nan", func() Element {
			return Grid(Div()).GridColumns(TrackFitContent(nan))
		}},
		{"invalid_auto_flow", func() Element {
			return Grid(Div()).GridAutoFlow(GridAutoFlow(99))
		}},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeadless(newView(func(*Cx) Element { return tc.el() }), HeadlessOptions{Width: 320, Height: 200})
			defer h.Close()
			if errs := h.Errors(); len(errs) == 0 {
				t.Fatalf("%s: expected frame build error, got none", tc.name)
			}
		})
	}

	// Valid combinations at the boundary must succeed and invalid->valid recovery must work.
	t.Run("valid_boundaries_and_recovery", func(t *testing.T) {
		broken := true
		v := newView(func(*Cx) Element {
			if broken {
				return Grid(Div().ID("a").GridColumn(-1)).ID("g").GridColumnCount(2)
			}
			return Grid(
				Div().ID("a").GridColumn(0).GridRow(0).Height(20),
				Div().ID("b").Height(20),
			).ID("g").GridColumns(
				TrackFixed(60),
				TrackRepeat(2, TrackPercent(10)),
				TrackRepeatAutoFill(TrackMinMax(TrackFixed(80), TrackFraction(1))),
				TrackMinMax(TrackFixed(40), TrackFixed(40)),
				TrackMinMax(TrackPercent(10), TrackPercent(10)),
				TrackMinMax(TrackFixed(20), TrackPercent(15)),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200})
		defer h.Close()
		if errs := h.Errors(); len(errs) == 0 {
			t.Fatal("expected build error while broken=true")
		}
		update(h, v, func() { broken = false })
		// Wait for clean frame after recovery (h.Errors accumulates prior errors, so check direct build).
		h.do(func() {
			if h.w.presented == nil || h.w.presented.byID.get("g/a") == nil {
				t.Fatal("window failed to recover after fixing invalid grid style")
			}
		})

		// Intrinsic keyword bounds in TrackMinMax are valid when not paired with auto-repeat.
		h2 := NewHeadless(newView(func(*Cx) Element {
			return Grid(Div(), Div(), Div()).GridColumns(
				TrackMinMax(TrackMinContent, TrackMaxContent),
				TrackMinMax(TrackMaxContent, TrackAuto),
				TrackMinMax(TrackAuto, TrackMinContent),
			)
		}), HeadlessOptions{Width: 300, Height: 120})
		defer h2.Close()
		noErrors(t, h2)
	})
}

func TestGridToolbarOverflow(t *testing.T) {
	t.Run("horizontal_toolbar_in_multi_cell_grid", func(t *testing.T) {
		gridW := float32(360)
		v := newView(func(*Cx) Element {
			return Grid(
				Div().ID("side").Width(120).Height(32),
				Toolbar("tb").Label("Actions").Child(
					Button("b0", "Open").OnClick(func(*Cx) {}),
					Button("b1", "Save").OnClick(func(*Cx) {}),
					Button("b2", "Export").OnClick(func(*Cx) {}),
					Button("b3", "Share").OnClick(func(*Cx) {}),
					Button("b4", "Settings").OnClick(func(*Cx) {}),
				),
				// Extra row siblings whose widths must NOT be subtracted from tb's cell budget.
				Div().ID("card0").Width(120).Height(40),
				Div().ID("card1").Width(200).Height(40),
			).ID("grid").
				GridColumns(TrackFixed(120), TrackMinMax(TrackFixed(0), TrackFraction(1))).
				GapX(10).GapY(8).
				Width(gridW)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 240, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		// Cell 1 width is 360 - 120 - 10 = 230px: some buttons fit, later ones overflow.
		if h.Find("grid/tb/b0") == nil {
			t.Fatal("first toolbar button was erroneously overflowed (other grid cells subtracted from budget)")
		}
		if h.Find("grid/tb/overflow") == nil {
			t.Fatal("expected toolbar overflow button in 230px grid cell")
		}
		if h.Find("grid/tb/b4") != nil {
			t.Fatal("last toolbar button should overflow in 230px grid cell")
		}

		// Widening the grid expands cell 1 to 470px -> all buttons return and overflow disappears.
		update(h, v, func() { gridW = 600 })
		noErrors(t, h)
		if h.Find("grid/tb/overflow") != nil {
			t.Fatal("overflow button remained after grid column widened")
		}
		for i := range 5 {
			id := fmt.Sprintf("grid/tb/b%d", i)
			if h.Find(id) == nil {
				t.Fatalf("button %s did not return after grid column widened", id)
			}
		}
	})

	t.Run("vertical_toolbar_in_grid", func(t *testing.T) {
		rowH := float32(100)
		v := newView(func(*Cx) Element {
			return Grid(
				Toolbar("vtb").Vertical().Label("Tools").Child(
					Button("t0", "A").Height(32).OnClick(func(*Cx) {}),
					Button("t1", "B").Height(32).OnClick(func(*Cx) {}),
					Button("t2", "C").Height(32).OnClick(func(*Cx) {}),
					Button("t3", "D").Height(32).OnClick(func(*Cx) {}),
				),
				Div().ID("other").Height(100),
				Div().ID("below0").Height(80),
				Div().ID("below1").Height(80),
			).ID("grid").
				GridColumns(TrackFixed(60), TrackFixed(120)).
				GridRows(TrackFixed(rowH), TrackFixed(80)).
				Gap(8)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 360, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		noErrors(t, h)

		if h.Find("grid/vtb/t0") == nil || h.Find("grid/vtb/overflow") == nil {
			t.Fatalf("vertical toolbar in 100px grid row: t0=%v overflow=%v",
				h.Find("grid/vtb/t0") != nil, h.Find("grid/vtb/overflow") != nil)
		}
		update(h, v, func() { rowH = 220 })
		noErrors(t, h)
		if h.Find("grid/vtb/overflow") != nil || h.Find("grid/vtb/t3") == nil {
			t.Fatal("vertical toolbar did not recover after grid row grew")
		}
	})

	t.Run("toLayoutStyle_preserves_grid_fields", func(t *testing.T) {
		styleOf := func(fn func(*Style)) layout.Style {
			var s Style
			fn(&s)
			return toLayoutStyle(&s, LayoutDirectionLeftToRight)
		}
		base := styleOf(func(s *Style) { s.Grid() })
		variants := []struct {
			name string
			fn   func(*Style)
		}{
			{"GridColumns", func(s *Style) { s.Grid().GridColumns(TrackFixed(50)) }},
			{"GridColumnsDiff", func(s *Style) { s.Grid().GridColumns(TrackFixed(80)) }},
			{"GridRows", func(s *Style) { s.Grid().GridRows(TrackFixed(30)) }},
			{"GridAutoRows", func(s *Style) { s.Grid().GridAutoRows(TrackFixed(24)) }},
			{"GridAutoColumns", func(s *Style) { s.Grid().GridAutoColumns(TrackFixed(40)) }},
			{"GridAutoFlow", func(s *Style) { s.Grid().GridAutoFlow(GridAutoFlowColumn) }},
			{"JustifyItems", func(s *Style) { s.Grid().JustifyItems(End) }},
			{"GridColumn", func(s *Style) { s.Grid().GridColumn(1) }},
			{"GridColumnDiff", func(s *Style) { s.Grid().GridColumn(2) }},
			{"GridRow", func(s *Style) { s.Grid().GridRow(1) }},
			{"GridColumnSpan", func(s *Style) { s.Grid().GridColumnSpan(2) }},
			{"GridRowSpan", func(s *Style) { s.Grid().GridRowSpan(2) }},
			{"JustifySelf", func(s *Style) { s.Grid().JustifySelf(Center) }},
		}
		got := make([]layout.Style, len(variants))
		for i, tc := range variants {
			got[i] = styleOf(tc.fn)
			if reflect.DeepEqual(got[i], base) {
				t.Errorf("toLayoutStyle(%s) matched base style unexpectedly", tc.name)
			}
			for j := range i {
				if reflect.DeepEqual(got[i], got[j]) {
					t.Errorf("toLayoutStyle(%s) matched %s unexpectedly", tc.name, variants[j].name)
				}
			}
		}
	})
}

// TestGridTrackInlineCapBoundary exercises the inline stack capacity threshold
// (gridTrackInlineCap = 8) at cap and cap+1 across direct tracks, TrackRepeat,
// TrackRepeatAutoFill, and cross-frame reuse.
func TestGridTrackInlineCapBoundary(t *testing.T) {
	makeFixed := func(n int, w float32) []GridTrack {
		out := make([]GridTrack, n)
		for i := range out {
			out[i] = TrackFixed(w + float32(i))
		}
		return out
	}

	useSlow := false
	v := newView(func(*Cx) Element {
		count := gridTrackInlineCap
		if useSlow {
			count = gridTrackInlineCap + 1
		}
		direct := Grid().ID("direct").GridColumns(makeFixed(count, 20)...)
		for i := range count {
			direct.Child(Div().ID(fmt.Sprintf("d%d", i)).Height(12))
		}
		rep := Grid().ID("rep").GridColumns(TrackRepeat(2, makeFixed(count, 10)...))
		for i := range count * 2 {
			rep.Child(Div().ID(fmt.Sprintf("r%d", i)).Height(12))
		}
		autoFill := Grid().ID("af").GridColumns(TrackRepeatAutoFill(makeFixed(count, 15)...)).Width(400)
		for i := range count {
			autoFill.Child(Div().ID(fmt.Sprintf("a%d", i)).Height(12))
		}
		return Column(direct, rep, autoFill).ID("root").Gap(4)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	check := func(count int) {
		t.Helper()
		dw := make([]float32, count)
		rw := make([]float32, count*2)
		aw := make([]float32, count)
		h.do(func() {
			byID := h.w.presented.byID
			for i := range count {
				dw[i] = byID.get(fmt.Sprintf("root/direct/d%d", i)).bounds.Width
				rw[i] = byID.get(fmt.Sprintf("root/rep/r%d", i)).bounds.Width
				rw[count+i] = byID.get(fmt.Sprintf("root/rep/r%d", count+i)).bounds.Width
				aw[i] = byID.get(fmt.Sprintf("root/af/a%d", i)).bounds.Width
			}
		})
		for i := range count {
			assertClose(t, fmt.Sprintf("direct[%d].Width", i), dw[i], 20+float32(i), 0.5)
			assertClose(t, fmt.Sprintf("rep[%d].Width", i), rw[i], 10+float32(i), 0.5)
			assertClose(t, fmt.Sprintf("rep2[%d].Width", i), rw[count+i], 10+float32(i), 0.5)
			assertClose(t, fmt.Sprintf("af[%d].Width", i), aw[i], 15+float32(i), 0.5)
		}
	}

	// Inline fast path (cap == 8).
	check(gridTrackInlineCap)
	// Heap slow path (cap + 1 == 9) across incremental frame update.
	update(h, v, func() { useSlow = true })
	noErrors(t, h)
	check(gridTrackInlineCap + 1)
	// Return to inline path to verify cross-frame transition.
	update(h, v, func() { useSlow = false })
	noErrors(t, h)
	check(gridTrackInlineCap)
}

// BenchmarkGridFormFrame measures full frame rebuild of a 200-row × 2-column
// baseline-aligned grid form (ADR-058 §6).
func BenchmarkGridFormFrame(b *testing.B) {
	const rows = 200
	labels := make([]string, rows)
	values := make([]string, rows)
	ids := make([]string, rows)
	for i := range rows {
		labels[i] = fmt.Sprintf("Field label %d", i)
		values[i] = fmt.Sprintf("value-%d", i)
		ids[i] = fmt.Sprintf("f%d", i)
	}
	v := newView(func(*Cx) Element {
		g := Grid().ID("form").
			GridColumns(TrackMaxContent, TrackFraction(1)).
			GapX(12).GapY(8).
			AlignItems(Baseline)
		for i := range rows {
			g.Child(
				Text(labels[i]),
				TextField(ids[i], values[i]),
			)
		}
		return Div().ID("scroll").Column().OverflowYScroll().Grow(1).Child(g)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		h.do(func() {
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

// BenchmarkGridFormLabel measures updating a single label in a 200-row × 2-column
// baseline-aligned grid form (ADR-058 §6).
func BenchmarkGridFormLabel(b *testing.B) {
	const rows = 200
	labels := make([]string, rows)
	labelIDs := make([]string, rows)
	valIDs := make([]string, rows)
	values := make([]string, rows)
	for i := range rows {
		labels[i] = fmt.Sprintf("Field label %d", i)
		labelIDs[i] = fmt.Sprintf("l%d", i)
		valIDs[i] = fmt.Sprintf("v%d", i)
		values[i] = fmt.Sprintf("Value entry %d", i)
	}
	tick := 0
	v := newView(func(*Cx) Element {
		g := Grid().ID("form").
			GridColumns(TrackMaxContent, TrackFraction(1)).
			GapX(12).GapY(8).
			AlignItems(Baseline)
		for i := range rows {
			lbl := labels[i]
			if i == 5 {
				lbl = fmt.Sprintf("Field label tick %d", tick)
			}
			g.Child(
				Text(lbl).ID(labelIDs[i]),
				Div().ID(valIDs[i]).PaddingX(8).PaddingY(4).Border(1, RGB(0xcccccc)).Radius(4).
					Child(Text(values[i])),
			)
		}
		return Div().ID("scroll").Column().OverflowYScroll().Grow(1).Child(g)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 800, Height: 600})
	defer h.Close()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		tick++
		h.do(func() {
			h.w.invalidate(v)
			h.w.produceFrame(true)
		})
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}
