package ui

import (
	"errors"
	"fmt"
	"image"
	"math/rand"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func pinnedTestCols(w float32) []*TableColumn[tableRow] {
	return []*TableColumn[tableRow]{
		TextCol("id", "ID", func(r tableRow) string { return r.name }).Width(w).Pin(ColumnPinStart),
		TextCol("c1", "Col1", func(r tableRow) string { return "one-" + r.name }).Width(w),
		TextCol("c2", "Col2", func(r tableRow) string { return "two-" + r.name }).Width(w),
		TextCol("c3", "Col3", func(r tableRow) string { return "three-" + r.name }).Width(w),
		TextCol("act", "Act", func(r tableRow) string { return "go" }).Width(w).Pin(ColumnPinEnd),
	}
}

func scrollTableX(t *testing.T, h *Headless, x float32) {
	t.Helper()
	h.do(func() {
		if h.w.presented == nil {
			t.Fatalf("no presented frame before scroll (errors: %v)", h.Errors())
		}
		n := h.w.presented.byID.get("t")
		if n == nil {
			t.Fatalf("missing table %q", "t")
		}
		st := h.w.state("t")
		st.setScrollX(clampf(x, n.scrollMin.X, n.scrollMax.X))
		h.w.markDirty()
		h.w.produceFrame(true)
	})
}

func pinnedWindowBounds(t *testing.T, h *Headless, id string) Rect {
	t.Helper()
	var r Rect
	h.do(func() {
		n := h.w.presented.byID.get(id)
		if n == nil {
			t.Fatalf("missing node %q", id)
		}
		r = h.w.presented.windowBounds(n)
	})
	return r
}

func capturePinnedScreenshot(t *testing.T, h *Headless) *image.RGBA {
	t.Helper()
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		if os.Getenv("AMBI_REQUIRE_GPU") != "" {
			t.Fatalf("AMBI_REQUIRE_GPU is set, but GPU renderer unavailable: %v", err)
		}
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("offscreen GPU screenshot failed: %v", err)
	}
	return img
}

func colorDiffMax(a, b [3]uint8) int {
	abs := func(x, y uint8) int {
		if x > y {
			return int(x - y)
		}
		return int(y - x)
	}
	return max(abs(a[0], b[0]), max(abs(a[1], b[1]), abs(a[2], b[2])))
}

func colorToRGB8(c Color) [3]uint8 {
	toByte := func(v float32) uint8 {
		v = clampf(v, 0, 1)
		return uint8(v*255 + 0.5)
	}
	return [3]uint8{toByte(c.R), toByte(c.G), toByte(c.B)}
}

func TestTablePinnedColumnsLTRAndRTL(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir := LayoutDirectionLeftToRight
			if rtl {
				dir = LayoutDirectionRightToLeft
			}
			const colW = 80
			const vpW = 300
			h := NewHeadless(newView(func(*Cx) Element {
				return Table("t", Slice(multiColRows(5), tableKey), pinnedTestCols(colW)...).
					Width(vpW).Height(160).RowHeight(24).LayoutDirection(dir)
			}), HeadlessOptions{Width: vpW + 20, Height: 180, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()

			// Column order is [id(start), c1, c2, c3, act(end)]; total width 400, overflow 100.
			if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"id", "c1", "c2", "c3", "act"}) {
				t.Fatalf("column order = %v", got)
			}
			tbBox := pinnedWindowBounds(t, h, "t")
			wantStartX := tbBox.X
			wantEndX := tbBox.X + tbBox.Width - colW
			if rtl {
				wantStartX = tbBox.X + tbBox.Width - colW
				wantEndX = tbBox.X
			}
			var minX, maxX float32
			h.do(func() {
				n := h.w.presented.byID.get("t")
				minX, maxX = n.scrollMin.X, n.scrollMax.X
			})
			for _, sx := range []float32{minX, (minX + maxX) / 2, maxX} {
				scrollTableX(t, h, sx)
				for _, prefix := range []string{"t/header/", "t/rows/item0/", "t/rows/item2/"} {
					sb := pinnedWindowBounds(t, h, prefix+"id")
					eb := pinnedWindowBounds(t, h, prefix+"act")
					if !near(sb.X, wantStartX) || !near(sb.Width, colW) {
						t.Fatalf("sx=%v %sid bounds=%v, want x=%v w=%v", sx, prefix, sb, wantStartX, colW)
					}
					if !near(eb.X, wantEndX) || !near(eb.Width, colW) {
						t.Fatalf("sx=%v %sact bounds=%v, want x=%v w=%v", sx, prefix, eb, wantEndX, colW)
					}
				}
				// Verify single RoleTable -> [header, rows -> [row -> cells]] semantics stay intact.
				tbl := h.Find("t")
				if tbl == nil || tbl.Role != string(RoleTable) || len(tbl.Children) != 2 {
					t.Fatalf("table semantics broken: %+v", tbl)
				}
				if row := h.Find("t/rows/item0"); row == nil || row.Role != string(RoleRow) || len(row.Children) != 5 {
					t.Fatalf("row semantics broken: %+v", row)
				}
				var pin *tablePinLayout
				h.do(func() {
					hdr := h.w.presented.byID.get("t/header")
					pin = h.w.presented.tablePins[hdr.nodeBuild]
				})
				if pin == nil || pin.suspended {
					t.Fatalf("expected active pin layout at sx=%v, got %+v", sx, pin)
				}
				wantStartEdge := sx > minX+0.01
				wantEndEdge := sx < maxX-0.01
				if rtl {
					wantStartEdge = sx < maxX-0.01
					wantEndEdge = sx > minX+0.01
				}
				if pin.showStartEdge != wantStartEdge || pin.showEndEdge != wantEndEdge {
					t.Fatalf("sx=%v (min=%v max=%v pin=%+v) edge flags = (%v, %v), want (%v, %v)",
						sx, minX, maxX, pin, pin.showStartEdge, pin.showEndEdge, wantStartEdge, wantEndEdge)
				}
			}
			noErrors(t, h)
		})
	}
}

func TestTablePinnedNarrowViewportSuspendAndResume(t *testing.T) {
	// startW = 80, endW = 80; threshold vpW = 80 + 80 + 80 = 240.
	vpW := float32(240)
	v := newView(func(*Cx) Element {
		return Table("t", Slice(multiColRows(3), tableKey), pinnedTestCols(80)...).
			Width(vpW).Height(140).RowHeight(24)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 160, verifyIncremental: true})
	defer h.Close()

	pinState := func() *tablePinLayout {
		var pin *tablePinLayout
		h.do(func() {
			hdr := h.w.presented.byID.get("t/header")
			pin = h.w.presented.tablePins[hdr.nodeBuild]
		})
		return pin
	}

	// Exactly 80px center band stays active.
	scrollTableX(t, h, 50)
	if p := pinState(); p == nil || p.suspended {
		t.Fatalf("at vpW=240 (exact 80px center), expected active pins, got %+v", p)
	}
	if x := pinnedWindowBounds(t, h, "t/header/id").X; !near(x, 0) {
		t.Fatalf("active pinned start x=%v, want 0", x)
	}

	// Shrink to 239px (79px center band): pinning suspends and all columns scroll together.
	update(h, v, func() { vpW = 239 })
	scrollTableX(t, h, 50)
	if p := pinState(); p == nil || !p.suspended {
		t.Fatalf("at vpW=239 (79px center), expected suspended pins, got %+v", p)
	}
	if x := pinnedWindowBounds(t, h, "t/header/id").X; !near(x, -50) {
		t.Fatalf("suspended start header x=%v, want -50", x)
	}
	if x := pinnedWindowBounds(t, h, "t/header/act").X; !near(x, 320-50) {
		t.Fatalf("suspended end header x=%v, want 270", x)
	}

	// Expand back to 260px: pinning resumes automatically.
	update(h, v, func() { vpW = 260 })
	if p := pinState(); p == nil || p.suspended {
		t.Fatalf("at vpW=260, expected pins resumed, got %+v", p)
	}
	if x := pinnedWindowBounds(t, h, "t/header/id").X; !near(x, 0) {
		t.Fatalf("resumed start header x=%v, want 0", x)
	}
	if x := pinnedWindowBounds(t, h, "t/header/act").X; !near(x, 180) {
		t.Fatalf("resumed end header x=%v, want 180", x)
	}
	noErrors(t, h)
}

func TestTablePinnedHitPriorityAndResizeGuard(t *testing.T) {
	var clicked []string
	var resized []string
	h := NewHeadless(newView(func(*Cx) Element {
		return Table("t", Slice(multiColRows(3), tableKey), pinnedTestCols(80)...).
			Width(280).Height(140).RowHeight(24).
			OnCellClick(func(_ *Cx, row int, colID string) {
				clicked = append(clicked, fmt.Sprintf("%d:%s", row, colID))
			}).
			OnColumnResize(func(_ *Cx, colID string, _ float32) {
				resized = append(resized, colID)
			})
	}), HeadlessOptions{Width: 300, Height: 160, verifyIncremental: true})
	defer h.Close()

	// Scroll halfway so center column "c1" slides directly underneath start column "id"
	// and center column "c3" slides underneath end column "act".
	scrollTableX(t, h, 60)

	idBox := pinnedWindowBounds(t, h, "t/rows/item0/id")
	actBox := pinnedWindowBounds(t, h, "t/rows/item0/act")
	h.ClickAt(idBox.X+idBox.Width/2, idBox.Y+idBox.Height/2)
	h.ClickAt(actBox.X+actBox.Width/2, actBox.Y+actBox.Height/2)
	if !slices.Equal(clicked, []string{"0:id", "0:act"}) {
		t.Fatalf("clicks on overlapped pinned cells = %v, want [0:id 0:act]", clicked)
	}

	// Clicking the visible center band hits the center column.
	c2Box := pinnedWindowBounds(t, h, "t/rows/item0/c2")
	centerX := clampf(c2Box.X+c2Box.Width/2, 85, 195)
	h.ClickAt(centerX, c2Box.Y+c2Box.Height/2)
	if len(clicked) != 3 || clicked[2] != "0:c2" {
		t.Fatalf("click in center band = %v, want 0:c2", clicked)
	}

	// Verify the resize handle of the occluded right edge of "c1" cannot be grabbed
	// through the pinned "id" column, while "id"'s own handle still resizes "id".
	idHdr := pinnedWindowBounds(t, h, "t/header/id")
	h.Drag(idHdr.X+idHdr.Width-2, idHdr.Y+idHdr.Height/2, idHdr.X+idHdr.Width+10, idHdr.Y+idHdr.Height/2)
	if len(resized) == 0 || resized[len(resized)-1] != "id" {
		t.Fatalf("expected resize of pinned column id, got %v", resized)
	}
	noErrors(t, h)
}

func TestTablePinnedRevealScrollTargetAvoidsPins(t *testing.T) {
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir := LayoutDirectionLeftToRight
			if rtl {
				dir = LayoutDirectionRightToLeft
			}
			const colW = 80
			const vpW = 280
			// start=80, end=80 -> center viewport width = 120.
			h := NewHeadless(newView(func(*Cx) Element {
				return Table("t", Slice(multiColRows(2), tableKey), pinnedTestCols(colW)...).
					Width(vpW).Height(140).RowHeight(24).LayoutDirection(dir).
					OnCellClick(func(*Cx, int, string) {})
			}), HeadlessOptions{Width: vpW + 20, Height: 160, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()

			// Focusing a pinned cell must not horizontally scroll the table.
			var sx0 float32
			h.do(func() { sx0 = h.w.states["t"].scroll.X })
			h.Focus("t/rows/item0/act")
			h.do(func() { h.w.produceFrame(true) })
			var sxPinned float32
			h.do(func() { sxPinned = h.w.states["t"].scroll.X })
			if !near(sxPinned, sx0) {
				t.Fatalf("focusing pinned cell scrolled X: %v -> %v", sx0, sxPinned)
			}

			tbBox := pinnedWindowBounds(t, h, "t")
			bandLeft, bandRight := tbBox.X+colW, tbBox.X+tbBox.Width-colW

			// Focusing hidden center column "c3" must scroll it completely into the
			// unpinned middle band.
			h.Focus("t/rows/item0/c3")
			h.do(func() { h.w.produceFrame(true) })
			c3 := pinnedWindowBounds(t, h, "t/rows/item0/c3")
			if c3.X < bandLeft-0.5 || c3.X+c3.Width > bandRight+0.5 {
				t.Fatalf("focused c3 %v not fully inside unpinned band [%v, %v]", c3, bandLeft, bandRight)
			}

			// Focusing center column "c1" afterward must reveal it without sliding under the start/end pins.
			h.Focus("t/rows/item0/c1")
			h.do(func() { h.w.produceFrame(true) })
			c1 := pinnedWindowBounds(t, h, "t/rows/item0/c1")
			if c1.X < bandLeft-0.5 || c1.X+c1.Width > bandRight+0.5 {
				t.Fatalf("focused c1 %v not fully inside unpinned band [%v, %v]", c1, bandLeft, bandRight)
			}
			noErrors(t, h)
		})
	}
}

func TestTablePinnedMenuControlledAndZoneReorder(t *testing.T) {
	var pinEvents []string
	var orderEvents [][]string
	var controlledPins map[string]ColumnPin
	h := NewHeadless(newView(func(*Cx) Element {
		tb := Table("t", Slice(multiColRows(2), tableKey),
			TextCol("a", "A", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinStart),
			TextCol("b", "B", func(r tableRow) string { return r.name }).Width(80),
			TextCol("c", "C", func(r tableRow) string { return r.name }).Width(80),
			TextCol("d", "D", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinEnd),
		).Width(300).Height(140).RowHeight(24).
			ReorderableColumns(true).
			ColumnMenu(true).
			OnColumnPinChange(func(_ *Cx, id string, pin ColumnPin) {
				pinEvents = append(pinEvents, fmt.Sprintf("%s=%d", id, pin))
			}).
			OnColumnOrderChange(func(_ *Cx, ids []string) {
				orderEvents = append(orderEvents, ids)
			})
		if controlledPins != nil {
			tb.ColumnPins(controlledPins)
		}
		return tb
	}), HeadlessOptions{Width: 340, Height: 420, verifyIncremental: true})
	defer h.Close()

	// Customize pin menu labels via ui.Strings.
	custom := DefaultStrings()
	custom.PinToStart = "Fix Start"
	custom.PinToEnd = "Fix End"
	custom.Unpin = "Release"
	h.Run(func(a *App) { a.SetStrings(custom) })

	// Cross-zone drag ("b" onto "a") must be blocked with no order callback or indicator.
	pb := pinnedWindowBounds(t, h, "t/header/b").Center()
	pa := pinnedWindowBounds(t, h, "t/header/a")
	h.Drag(pb.X, pb.Y, pa.X+10, pa.Y+pa.Height/2)
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c", "d"}) || len(orderEvents) != 0 {
		t.Fatalf("cross-zone drag mutated order: %v events=%v", got, orderEvents)
	}

	// Alt+Left on "b" stops at the pinned start boundary.
	h.Focus("t/header/b")
	must(t, h.Press("alt-left"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Fatalf("Alt+Left crossed pin boundary: %v", got)
	}
	// Alt+Right on "b" moves within center zone to [a, c, b, d].
	must(t, h.Press("alt-right"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "c", "b", "d"}) {
		t.Fatalf("Alt+Right within center zone = %v, want [a c b d]", got)
	}

	// Verify localized menu items and disabled state on pinned-start column "a".
	must(t, h.RightClick("t/header/a"))
	menuA := "t/header/a/menu"
	if n := h.Find(menuA + "/pin-start"); n == nil || n.Label != "Fix Start" || !n.Disabled {
		t.Fatalf("pin-start item = %+v", n)
	}
	if n := h.Find(menuA + "/pin-end"); n == nil || n.Label != "Fix End" || n.Disabled {
		t.Fatalf("pin-end item = %+v", n)
	}
	if n := h.Find(menuA + "/unpin"); n == nil || n.Label != "Release" || n.Disabled {
		t.Fatalf("unpin item = %+v", n)
	}
	if n := h.Find(menuA + "/move-right"); n == nil || !n.Disabled {
		t.Fatalf("move-right at pinned start boundary should be disabled: %+v", n)
	}
	must(t, h.Click(menuA+"/pin-end"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"c", "b", "a", "d"}) {
		t.Fatalf("after pinning a to end = %v, want [c b a d]", got)
	}

	// ResetColumns restores default pins (a=start, d=end) and notifies OnColumnPinChange.
	must(t, h.RightClick("t/header/a"))
	must(t, h.Click(menuA+"/reset-columns"))
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Fatalf("after reset order = %v, want [a b c d]", got)
	}
	if !slices.Equal(pinEvents, []string{"a=2", "a=1"}) {
		t.Fatalf("pinEvents = %v, want [a=2 a=1]", pinEvents)
	}

	// Controlled ColumnPins overrides default Pin (including explicit ColumnPinNone).
	h.do(func() {
		controlledPins = map[string]ColumnPin{"a": ColumnPinNone, "c": ColumnPinStart}
		h.w.invalidate(h.w.root)
	})
	if got := columnIDsInOrder(t, h, "t"); !slices.Equal(got, []string{"c", "a", "b", "d"}) {
		t.Fatalf("controlled pins order = %v, want [c a b d]", got)
	}
	noErrors(t, h)
}

func TestTablePinnedWrapAndContentTransform(t *testing.T) {
	rows := []tableRow{
		{name: "short", size: 1},
		{name: "tall", size: 2},
	}
	var tr Transform
	h := NewHeadless(newView(func(*Cx) Element {
		tb := Table("t", Slice(rows, tableKey),
			TextCol("id", "ID", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinStart),
			TextCol("body", "Body", func(r tableRow) string {
				if r.name == "tall" {
					return strings.Repeat("wrapped text line ", 12)
				}
				return "one"
			}).Width(100).Wrap(0),
			TextCol("extra", "Extra", func(r tableRow) string { return strconv.Itoa(r.size) }).Width(120),
			TextCol("end", "End", func(r tableRow) string { return "ok" }).Width(80).Pin(ColumnPinEnd),
		).Width(280).Height(220).RowHeight(24)
		if tr.Scale == 0 {
			return tb
		}
		return Div().SizeFull().OverflowHidden().ContentTransform(tr).Child(tb)
	}), HeadlessOptions{Width: 420, Height: 300, verifyIncremental: true})
	defer h.Close()

	checkHeights := func(label string) {
		t.Helper()
		rb := pinnedWindowBounds(t, h, "t/rows/tall")
		sb := pinnedWindowBounds(t, h, "t/rows/tall/id")
		eb := pinnedWindowBounds(t, h, "t/rows/tall/end")
		if rb.Height <= 40 || !near(sb.Height, rb.Height) || !near(eb.Height, rb.Height) {
			t.Fatalf("%s: wrapped row height mismatch row=%v start=%v end=%v", label, rb, sb, eb)
		}
	}

	scrollTableX(t, h, 50)
	checkHeights("scale=1")

	for _, scale := range []float32{2, 0.5} {
		h.do(func() {
			tr = Transform{Scale: scale}
			h.w.invalidate(h.w.root)
		})
		scrollTableX(t, h, 60)
		checkHeights(fmt.Sprintf("scale=%g", scale))
		noErrors(t, h)
	}
}

func TestTablePinnedNoOverflowAndEqualValues(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element {
		return Table("t", Slice(multiColRows(2), tableKey), pinnedTestCols(60)...).
			Width(400).Height(120).RowHeight(24)
	}), HeadlessOptions{Width: 420, Height: 140, verifyIncremental: true})
	defer h.Close()

	// Total width 300 <= viewport 400: end column stays adjacent to center columns (no gap jump).
	actX := pinnedWindowBounds(t, h, "t/header/act").X
	if !near(actX, 240) {
		t.Fatalf("no-overflow pinned end column jumped to x=%v, want 240", actX)
	}
	var p *tablePinLayout
	h.do(func() {
		hdr := h.w.presented.byID.get("t/header")
		p = h.w.presented.tablePins[hdr.nodeBuild]
	})
	if p == nil || p.hasOverflow || p.showStartEdge || p.showEndEdge {
		t.Fatalf("unexpected pin layout without overflow: %+v", p)
	}
	if !p.equalValues(p) || p.equalValues(nil) {
		t.Fatal("tablePinLayout.equalValues sanity check failed")
	}
	noErrors(t, h)
}

func TestTablePinnedOffscreenGPUPixels(t *testing.T) {
	brightRed := RGB(0xff0000)
	selected := -1
	dir := LayoutDirectionLeftToRight
	wrapTall := false
	h := NewHeadless(newView(func(*Cx) Element {
		cols := []*TableColumn[tableRow]{
			TextCol("id", "ID", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinStart),
			Col("c1", "C1", func(_ *Cx, r tableRow, _ int) Element {
				return Div().SizeFull().Background(brightRed)
			}).Width(100),
			Col("c2", "C2", func(_ *Cx, r tableRow, _ int) Element {
				el := Div().SizeFull().Background(brightRed)
				if wrapTall && r.name == "item0" {
					el.Child(Text(strings.Repeat("wrap ", 10)).OverflowWrap(OverflowWrapAnywhere))
				}
				return el
			}).Width(100).Wrap(0),
			Col("c3", "C3", func(_ *Cx, r tableRow, _ int) Element {
				return Div().SizeFull().Background(brightRed)
			}).Width(100),
			TextCol("act", "Act", func(r tableRow) string { return "" }).Width(80).Pin(ColumnPinEnd),
		}
		return Table("t", Slice(multiColRows(12), tableKey), cols...).
			Width(300).Height(160).RowHeight(28).
			LayoutDirection(dir).
			Selected(selected).
			OnSelect(func(*Cx, int) {})
	}), HeadlessOptions{Width: 320, Height: 180, Scale: 1, LayoutDirection: dir, verifyIncremental: true})
	defer h.Close()

	th := h.App().theme
	surfaceRGB := colorToRGB8(th.Surface)
	borderRGB := colorToRGB8(th.Border)
	hoverRGB := colorToRGB8(th.SurfaceHover)
	selectedRGB := colorToRGB8(blendColorOver(th.Selection, th.Surface))

	checkPixel := func(img *image.RGBA, x, y int, want [3]uint8, label string) {
		t.Helper()
		got := testPixelRGB8(img, x, y)
		if d := colorDiffMax(got, want); d > 4 {
			t.Fatalf("%s at (%d,%d) = %v, want %v (diff=%d)", label, x, y, got, want, d)
		}
	}
	checkNoRed := func(img *image.RGBA, box Rect, label string) {
		t.Helper()
		y := int(box.Y + box.Height/2)
		for x := int(box.X) + 4; x < int(box.X+box.Width)-4; x += 6 {
			c := testPixelRGB8(img, x, y)
			if c[0] > 200 && c[1] < 60 && c[2] < 60 {
				t.Fatalf("%s bled bright red through pinned cell at (%d,%d): %v", label, x, y, c)
			}
		}
	}

	// At scrollX == 0 (LTR): start separator absent, end separator present.
	scrollTableX(t, h, 0)
	img0 := capturePinnedScreenshot(t, h)
	row0 := pinnedWindowBounds(t, h, "t/rows/item0")
	sampleY := int(row0.Y + row0.Height - 4)
	checkPixel(img0, 79, sampleY, surfaceRGB, "LTR sx=0 start edge has no divider")
	checkPixel(img0, 220, sampleY, borderRGB, "LTR sx=0 end edge has divider")
	checkNoRed(img0, pinnedWindowBounds(t, h, "t/rows/item0/id"), "LTR sx=0 start cell")
	checkNoRed(img0, pinnedWindowBounds(t, h, "t/rows/item0/act"), "LTR sx=0 end cell")

	// At scrollX == 80 (mid scroll): both separators appear, zero red bleed-through.
	scrollTableX(t, h, 80)
	imgMid := capturePinnedScreenshot(t, h)
	checkPixel(imgMid, 79, sampleY, borderRGB, "LTR sx=80 start edge has divider")
	checkPixel(imgMid, 220, sampleY, borderRGB, "LTR sx=80 end edge has divider")
	checkNoRed(imgMid, pinnedWindowBounds(t, h, "t/rows/item0/id"), "LTR sx=80 start cell")
	checkNoRed(imgMid, pinnedWindowBounds(t, h, "t/rows/item0/act"), "LTR sx=80 end cell")
	checkPixel(imgMid, 68, sampleY, surfaceRGB, "LTR sx=80 start cell opaque surface")
	checkPixel(imgMid, 232, sampleY, surfaceRGB, "LTR sx=80 end cell opaque surface")

	// Selected row uses composited opaque Selection color over Surface with zero red bleed.
	h.do(func() { selected = 0; h.w.invalidate(h.w.root); h.w.produceFrame(true) })
	imgSel := capturePinnedScreenshot(t, h)
	checkPixel(imgSel, 68, sampleY, selectedRGB, "selected start cell background")
	checkPixel(imgSel, 232, sampleY, selectedRGB, "selected end cell background")
	checkNoRed(imgSel, pinnedWindowBounds(t, h, "t/rows/item0/id"), "selected start cell")

	// Hovered unselected row uses SurfaceHover with zero red bleed and hits paint-only repaint.
	h.do(func() { selected = -1; h.w.invalidate(h.w.root); h.w.produceFrame(true) })
	row1 := pinnedWindowBounds(t, h, "t/rows/item1")
	rendersBeforeHover := h.Renders()
	h.MoveAt(150, row1.Y+row1.Height/2)
	var repainted bool
	h.do(func() { repainted = h.w.presented.repainted })
	if h.Renders() != rendersBeforeHover || !repainted {
		t.Fatalf("row hover did not take paint-only repaint: renders %d->%d repainted=%v", rendersBeforeHover, h.Renders(), repainted)
	}
	imgHover := capturePinnedScreenshot(t, h)
	hoverY := int(row1.Y + row1.Height - 4)
	checkPixel(imgHover, 68, hoverY, hoverRGB, "hovered start cell background")
	checkPixel(imgHover, 232, hoverY, hoverRGB, "hovered end cell background")
	checkNoRed(imgHover, pinnedWindowBounds(t, h, "t/rows/item1/id"), "hovered start cell")

	// Vertical scroll inside rows keeps pinned cells opaque and dividers intact.
	h.MoveAt(310, 170)
	h.do(func() {
		st := h.w.state("t/rows")
		st.setScrollY(56)
		h.w.markDirty()
		h.w.produceFrame(true)
	})
	imgVScroll := capturePinnedScreenshot(t, h)
	rowV := pinnedWindowBounds(t, h, "t/rows/item3")
	vY := int(rowV.Y + rowV.Height/2)
	checkPixel(imgVScroll, 79, vY, borderRGB, "vertically scrolled start divider")
	checkPixel(imgVScroll, 220, vY, borderRGB, "vertically scrolled end divider")
	checkNoRed(imgVScroll, pinnedWindowBounds(t, h, "t/rows/item3/id"), "vertically scrolled start cell")
	checkNoRed(imgVScroll, pinnedWindowBounds(t, h, "t/rows/item3/act"), "vertically scrolled end cell")
	h.do(func() {
		st := h.w.state("t/rows")
		st.setScrollY(0)
		h.w.markDirty()
		h.w.produceFrame(true)
	})

	// Wrap tall row: move pointer off the rows first, then verify bottom of pinned cell remains opaque and separator spans full height.
	h.MoveAt(310, 170)
	h.do(func() { wrapTall = true; h.w.invalidate(h.w.root); h.w.produceFrame(true) })
	imgWrap := capturePinnedScreenshot(t, h)
	tallRow := pinnedWindowBounds(t, h, "t/rows/item0")
	tallBottomY := int(tallRow.Y + tallRow.Height - 3)
	checkPixel(imgWrap, 79, tallBottomY, borderRGB, "wrapped row start divider reaches bottom")
	checkPixel(imgWrap, 68, tallBottomY, surfaceRGB, "wrapped row start cell opaque at bottom")
	checkNoRed(imgWrap, pinnedWindowBounds(t, h, "t/rows/item0/id"), "wrapped row start cell")

	// RTL mirrored edges and zero bleed at sx=0 and sx=-80.
	h.do(func() {
		dir = LayoutDirectionRightToLeft
		wrapTall = false
		h.Window().SetLayoutDirection(dir)
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	scrollTableX(t, h, 0)
	imgRTL := capturePinnedScreenshot(t, h)
	rtlTb := pinnedWindowBounds(t, h, "t")
	rtlRow0 := pinnedWindowBounds(t, h, "t/rows/item0")
	rtlY := int(rtlRow0.Y + rtlRow0.Height - 4)
	rtlStartInnerX := int(rtlTb.X + rtlTb.Width - 80)
	rtlEndInnerX := int(rtlTb.X + 79)
	// In RTL at sx=0: start sits on the right (no divider on its inner edge), end sits on the left (divider present).
	checkPixel(imgRTL, rtlStartInnerX, rtlY, surfaceRGB, "RTL sx=0 start edge has no divider")
	checkPixel(imgRTL, rtlEndInnerX, rtlY, borderRGB, "RTL sx=0 end edge has divider")
	checkNoRed(imgRTL, pinnedWindowBounds(t, h, "t/rows/item0/id"), "RTL sx=0 start cell")
	checkNoRed(imgRTL, pinnedWindowBounds(t, h, "t/rows/item0/act"), "RTL sx=0 end cell")

	// In RTL at sx=-80: both start and end dividers appear.
	scrollTableX(t, h, -80)
	imgRTLMid := capturePinnedScreenshot(t, h)
	checkPixel(imgRTLMid, rtlStartInnerX, rtlY, borderRGB, "RTL sx=-80 start edge has divider")
	checkPixel(imgRTLMid, rtlEndInnerX, rtlY, borderRGB, "RTL sx=-80 end edge has divider")
	checkNoRed(imgRTLMid, pinnedWindowBounds(t, h, "t/rows/item0/id"), "RTL sx=-80 start cell")
	checkNoRed(imgRTLMid, pinnedWindowBounds(t, h, "t/rows/item0/act"), "RTL sx=-80 end cell")
	noErrors(t, h)
}

func testIncrementalTablePinsWithSteps(t *testing.T, seed int64, steps int) {
	t.Helper()
	rng := rand.New(rand.NewSource(seed))
	allIDs := []string{"a", "b", "c", "d", "e"}
	var controlledPins map[string]ColumnPin
	var order []string
	var hidden []string
	wrap := false
	rtl := false
	vpW := float32(300)
	selected := -1
	scale := float32(1)
	v := newView(func(*Cx) Element {
		dir := LayoutDirectionLeftToRight
		if rtl {
			dir = LayoutDirectionRightToLeft
		}
		body := TextCol("c", "C", func(r tableRow) string {
			if wrap {
				return strings.Repeat(r.name+" wrap ", 6)
			}
			return r.name
		}).Width(90)
		if wrap {
			body.Wrap(2)
		}
		tb := Table("t", Slice(multiColRows(12), tableKey),
			TextCol("a", "A", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinStart).Sortable(),
			TextCol("b", "B", func(r tableRow) string { return strconv.Itoa(r.size) }).Width(80),
			body,
			TextCol("d", "D", func(r tableRow) string { return "mid" }).Width(90),
			TextCol("e", "E", func(r tableRow) string { return "end" }).Width(80).Pin(ColumnPinEnd),
		).Width(vpW).Height(150).RowHeight(24).
			LayoutDirection(dir).
			Selected(selected).
			ReorderableColumns(true).
			ColumnMenu(true).
			OnSelect(func(_ *Cx, i int) { selected = i }).
			OnCellClick(func(*Cx, int, string) {}).
			OnSort(func(*Cx, []TableSort) {})
		if controlledPins != nil {
			tb.ColumnPins(controlledPins)
		}
		if order != nil {
			tb.ColumnOrder(order)
		}
		if hidden != nil {
			tb.HiddenColumns(hidden)
		}
		if scale == 1 {
			return tb
		}
		return Div().SizeFull().OverflowHidden().ContentTransform(Transform{Scale: scale}).Child(tb)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	pinChoices := []ColumnPin{ColumnPinNone, ColumnPinStart, ColumnPinEnd}
	widths := []float32{220, 240, 280, 320, 520}
	scales := []float32{1, 1, 1, 0.5, 1.5}

	for step := range steps {
		switch rng.Intn(9) {
		case 0:
			h.do(func() {
				if rng.Intn(3) == 0 {
					controlledPins = nil
				} else {
					next := make(map[string]ColumnPin, len(allIDs))
					for _, id := range allIDs {
						if rng.Intn(2) == 0 {
							next[id] = pinChoices[rng.Intn(len(pinChoices))]
						}
					}
					controlledPins = next
				}
				h.w.invalidate(v)
			})
		case 1:
			h.do(func() {
				vpW = widths[rng.Intn(len(widths))]
				scale = scales[rng.Intn(len(scales))]
				h.w.invalidate(v)
			})
		case 2:
			h.do(func() {
				n := h.w.presented.byID.get("t")
				if n != nil && n.scrollMax.X > n.scrollMin.X {
					frac := float32(rng.Intn(5)) / 4
					st := h.w.state("t")
					st.setScrollX(n.scrollMin.X + (n.scrollMax.X-n.scrollMin.X)*frac)
					h.w.markDirty()
				}
			})
		case 3:
			h.do(func() {
				rtl = !rtl
				h.Window().SetLayoutDirection(map[bool]LayoutDirection{false: LayoutDirectionLeftToRight, true: LayoutDirectionRightToLeft}[rtl])
				h.w.invalidate(v)
			})
		case 4:
			h.do(func() {
				wrap = rng.Intn(2) == 0
				selected = rng.Intn(4) - 1
				h.w.invalidate(v)
			})
		case 5:
			h.do(func() {
				perm := slices.Clone(allIDs)
				rng.Shuffle(len(perm), func(i, j int) { perm[i], perm[j] = perm[j], perm[i] })
				if rng.Intn(3) == 0 {
					order = nil
				} else {
					order = perm
				}
				if rng.Intn(3) == 0 {
					hidden = nil
				} else {
					var hids []string
					for _, id := range allIDs {
						if rng.Intn(3) == 0 {
							hids = append(hids, id)
						}
					}
					hidden = hids
				}
				h.w.invalidate(v)
			})
		case 6:
			ids := columnIDsInOrder(t, h, "t")
			if len(ids) > 0 {
				pick := ids[rng.Intn(len(ids))]
				menuID := "t/header/" + pick + "/menu"
				if err := h.RightClick("t/header/" + pick); err == nil {
					choices := []string{"pin-start", "pin-end", "unpin", "reset-columns"}
					itemID := menuID + "/" + choices[rng.Intn(len(choices))]
					if n := h.Find(itemID); n != nil && !n.Disabled {
						_ = h.Click(itemID)
					} else {
						_ = h.Press("escape")
					}
				}
			}
		case 7:
			ids := columnIDsInOrder(t, h, "t")
			if len(ids) > 0 {
				pick := ids[rng.Intn(len(ids))]
				b := pinnedWindowBounds(t, h, "t/header/"+pick)
				h.MoveAt(b.X+b.Width/2, b.Y+b.Height+12)
				h.ClickAt(clampf(b.X+b.Width/2, 10, vpW-10), b.Y+b.Height+12)
			}
		case 8:
			ids := columnIDsInOrder(t, h, "t")
			if len(ids) >= 2 {
				src := pinnedWindowBounds(t, h, "t/header/"+ids[rng.Intn(len(ids))]).Center()
				dst := pinnedWindowBounds(t, h, "t/header/"+ids[rng.Intn(len(ids))])
				h.Drag(src.X, src.Y, dst.X+dst.Width/2, dst.Y+dst.Height/2)
			}
		}
		h.do(func() { h.w.produceFrame(true) })
		if errs := h.Errors(); len(errs) > 0 {
			t.Fatalf("step %d (seed=%d): %v", step, seed, errs[0])
		}
	}
}

func TestTablePinnedUnpinAllDefaultAndReset(t *testing.T) {
	var pinEvents []string
	var controlledPins map[string]ColumnPin
	h := NewHeadless(newView(func(*Cx) Element {
		tb := Table("t", Slice(multiColRows(2), tableKey),
			TextCol("a", "A", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinStart),
			TextCol("b", "B", func(r tableRow) string { return r.name }).Width(80),
			TextCol("c", "C", func(r tableRow) string { return r.name }).Width(80),
		).Width(200).Height(140).RowHeight(24).
			ColumnMenu(true).
			OnColumnPinChange(func(_ *Cx, id string, pin ColumnPin) {
				pinEvents = append(pinEvents, fmt.Sprintf("%s=%d", id, pin))
			})
		if controlledPins != nil {
			tb.ColumnPins(controlledPins)
		}
		return tb
	}), HeadlessOptions{Width: 320, Height: 380, verifyIncremental: true})
	defer h.Close()

	// Unpin the only default pinned column through ColumnMenu.
	must(t, h.RightClick("t/header/a"))
	menuA := "t/header/a/menu"
	must(t, h.Click(menuA+"/unpin"))

	// Reopening the menu must reflect ColumnPinNone (Pin to Start enabled, Unpin disabled).
	must(t, h.RightClick("t/header/a"))
	if n := h.Find(menuA + "/pin-start"); n == nil || n.Disabled {
		t.Fatalf("after unpinning all default pins, pin-start = %+v, want enabled", n)
	}
	if n := h.Find(menuA + "/unpin"); n == nil || !n.Disabled {
		t.Fatalf("after unpinning all default pins, unpin = %+v, want disabled", n)
	}

	// ResetColumns must restore default ColumnPinStart and emit OnColumnPinChange.
	must(t, h.Click(menuA+"/reset-columns"))
	if !slices.Equal(pinEvents, []string{"a=0", "a=1"}) {
		t.Fatalf("pinEvents = %v, want [a=0 a=1]", pinEvents)
	}
	must(t, h.RightClick("t/header/a"))
	if n := h.Find(menuA + "/pin-start"); n == nil || !n.Disabled {
		t.Fatalf("after reset, pin-start = %+v, want disabled", n)
	}
	must(t, h.Press("escape"))

	// Controlled ColumnPins clearing the only default pin must match the same menu state.
	h.do(func() {
		controlledPins = map[string]ColumnPin{"a": ColumnPinNone}
		h.w.invalidate(h.w.root)
		h.w.produceFrame(true)
	})
	must(t, h.RightClick("t/header/a"))
	if n := h.Find(menuA + "/pin-start"); n == nil || n.Disabled {
		t.Fatalf("controlled unpin-all pin-start = %+v, want enabled", n)
	}
	if n := h.Find(menuA + "/unpin"); n == nil || !n.Disabled {
		t.Fatalf("controlled unpin-all unpin = %+v, want disabled", n)
	}
	noErrors(t, h)
}

func TestTablePinnedWithPaddingAndBorder(t *testing.T) {
	const padX = float32(16)
	const borderW = float32(2)
	const colW = float32(80)
	// startW + endW + 80 = 240; with horizontal padding+border = 36, outer width 276 stays active and 275 suspends.
	for _, rtl := range []bool{false, true} {
		t.Run(directionName(rtl), func(t *testing.T) {
			dir := LayoutDirectionLeftToRight
			if rtl {
				dir = LayoutDirectionRightToLeft
			}
			width := float32(276)
			v := newView(func(*Cx) Element {
				return Table("t", Slice(multiColRows(3), tableKey), pinnedTestCols(colW)...).
					Width(width).Height(140).RowHeight(24).
					PaddingX(padX).Border(borderW, RGB(0x444444)).
					LayoutDirection(dir).
					OnCellClick(func(*Cx, int, string) {})
			})
			h := NewHeadless(v, HeadlessOptions{Width: 340, Height: 180, LayoutDirection: dir, verifyIncremental: true})
			defer h.Close()

			var pin *tablePinLayout
			var contentBox Rect
			var scrollX float32
			h.do(func() {
				tbl := h.w.presented.byID.get("t")
				hdr := h.w.presented.byID.get("t/header")
				pin = h.w.presented.tablePins[hdr.nodeBuild]
				contentBox = tbl.contentBox()
				scrollX = tbl.scroll.X
			})
			if pin == nil || pin.suspended {
				t.Fatalf("at outer width=276 (content=240), expected active pins, got %+v", pin)
			}
			wantCenterX := contentBox.X + colW + scrollX
			if !near(pin.centerClip.X, wantCenterX) || !near(pin.centerClip.Width, colW) {
				t.Fatalf("centerClip = %v, want x=%v w=%v (contentBox=%v)", pin.centerClip, wantCenterX, colW, contentBox)
			}

			// Focusing a hidden middle column must reveal it strictly within contentBox minus pinned widths.
			h.Focus("t/rows/item0/c3")
			h.do(func() { h.w.produceFrame(true) })
			c3 := pinnedWindowBounds(t, h, "t/rows/item0/c3")
			bandLeft, bandRight := contentBox.X+colW, contentBox.X+contentBox.Width-colW
			if c3.X < bandLeft-0.5 || c3.X+c3.Width > bandRight+0.5 {
				t.Fatalf("focused c3 %v not inside padded unpinned band [%v, %v]", c3, bandLeft, bandRight)
			}

			// Shrinking outer width by 1px drops content width to 239 and suspends pinning.
			update(h, v, func() { width = 275 })
			h.do(func() {
				hdr := h.w.presented.byID.get("t/header")
				pin = h.w.presented.tablePins[hdr.nodeBuild]
			})
			if pin == nil || !pin.suspended {
				t.Fatalf("at outer width=275 (content=239), expected suspended pins, got %+v", pin)
			}
			noErrors(t, h)
		})
	}
}

func TestTablePinnedOuterScaleEffect(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().SizeFull().ScaleEffect(0.5).Child(
			Table("t", Slice(multiColRows(4), tableKey),
				TextCol("id", "ID", func(tableRow) string { return "" }).Width(80).Pin(ColumnPinStart),
				TextCol("c1", "C1", func(r tableRow) string { return "one-" + r.name }).Width(100),
				TextCol("c2", "C2", func(r tableRow) string { return "two-" + r.name }).Width(100),
				TextCol("c3", "C3", func(r tableRow) string { return "three-" + r.name }).Width(100),
				TextCol("act", "Act", func(tableRow) string { return "" }).Width(80).Pin(ColumnPinEnd),
			).Width(280).Height(160).RowHeight(24),
		)
	}), HeadlessOptions{Width: 420, Height: 260, verifyIncremental: true})
	defer h.Close()

	for _, sx := range []float32{0, 60, 120, 200} {
		scrollTableX(t, h, sx)
		noErrors(t, h)
	}
}

func TestTablePinnedNestedReveal(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element {
		return Table("outer", Slice([]tableRow{{name: "r0", size: 1}}, tableKey),
			TextCol("oid", "OID", func(r tableRow) string { return r.name }).Width(80).Pin(ColumnPinStart),
			TextCol("o1", "O1", func(r tableRow) string { return "pad" }).Width(160),
			Col("nested", "Nested", func(_ *Cx, _ tableRow, _ int) Element {
				return Table("inner", Slice([]tableRow{{name: "i0", size: 1}}, tableKey),
					TextCol("iid", "IID", func(r tableRow) string { return r.name }).Width(60).Pin(ColumnPinStart),
					TextCol("i1", "I1", func(r tableRow) string { return "val" }).Width(120),
					TextCol("iend", "IEND", func(r tableRow) string { return "end" }).Width(60).Pin(ColumnPinEnd),
				).Width(200).Height(60).RowHeight(24).OnCellClick(func(*Cx, int, string) {})
			}).Width(220),
			TextCol("oend", "OEND", func(r tableRow) string { return "end" }).Width(80).Pin(ColumnPinEnd),
		).Width(280).Height(120).RowHeight(72)
	}), HeadlessOptions{Width: 320, Height: 160, verifyIncremental: true})
	defer h.Close()

	// Focusing the inner table's pinned cell must still scroll the outer table
	// horizontally to reveal the outer table's center column.
	var beforeX float32
	h.do(func() { beforeX = h.w.states["outer"].scroll.X })
	h.Focus("outer/rows/r0/nested/inner/rows/i0/iid")
	h.do(func() { h.w.produceFrame(true) })
	var afterX float32
	h.do(func() { afterX = h.w.states["outer"].scroll.X })
	if afterX <= beforeX {
		t.Fatalf("outer table did not scroll to reveal nested pinned cell: before=%v after=%v", beforeX, afterX)
	}
	noErrors(t, h)
}
