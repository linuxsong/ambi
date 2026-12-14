package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func colorAreaPoint(t *testing.T, h *Headless, id string, s, v float32) Point {
	t.Helper()
	b := mustBounds(t, h, id)
	x := b.X + colorThumbPad + s*(b.Width-colorThumbSize)
	y := b.Y + colorThumbPad + (1-v)*(b.Height-colorThumbSize)
	return Point{X: x, Y: y}
}

func colorBarPoint(t *testing.T, h *Headless, id string, frac float32, rtl bool) Point {
	t.Helper()
	b := mustBounds(t, h, id)
	if rtl {
		frac = 1 - frac
	}
	x := b.X + colorThumbPad + frac*(b.Width-colorThumbSize)
	y := b.Y + b.Height/2
	return Point{X: x, Y: y}
}

func TestColorPickerDefaultsAndDragLifecycle(t *testing.T) {
	inModes(t, testColorPickerDefaultsAndDragLifecycle)
}

func testColorPickerDefaultsAndDragLifecycle(t *testing.T, headless func(*testing.T, View) *Headless) {
	col := RGBA(0x336699, 0.4)
	var changes []Color
	var ends []Color
	v := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorPicker("p", col).
				OnChange(func(_ *Cx, next Color) {
					col = next
					changes = append(changes, next)
				}).
				OnChangeEnd(func(_ *Cx, next Color) {
					ends = append(ends, next)
				}),
		)
	})
	h := headless(t, v)

	if h.Find("p/alpha") != nil {
		t.Fatal("default ColorPicker should hide alpha bar when Alpha(false)")
	}
	if hex := h.Find("p/hex"); hex == nil || hex.Value != "#336699" {
		t.Fatalf("default hex value = %+v, want #336699", hex)
	}
	if !colorNear(col, RGBA(0x336699, 0.4), 1.0/255) {
		t.Fatalf("col mutated before interaction: %+v", col)
	}

	// Drag on the 2D SV plane: Press+Move only fire OnChange, Release fires OnChangeEnd once.
	p0 := colorAreaPoint(t, h, "p/area", 0.25, 0.8)
	p1 := colorAreaPoint(t, h, "p/area", 0.85, 0.5)
	h.PressAt(p0.X, p0.Y)
	h.MoveAt(p1.X, p1.Y)
	if len(changes) < 2 || len(ends) != 0 {
		t.Fatalf("during drag: changes=%d ends=%d, want >=2 changes and 0 ends", len(changes), len(ends))
	}
	h.ReleaseAt(p1.X, p1.Y)
	if len(ends) != 1 || col != ends[0] {
		t.Fatalf("after release: ends=%v col=%v", ends, col)
	}
	if col.A != 1 {
		t.Fatalf("Alpha(false) emitted alpha %v, want 1", col.A)
	}

	// Alpha(true) exposes the alpha slider and 8-digit hex formatting.
	var alphaVal = RGBA(0x112233, 0.5)
	va := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorPicker("pa", alphaVal).Alpha(true).
				OnChange(func(_ *Cx, next Color) { alphaVal = next }),
		)
	})
	ha := headless(t, va)
	if ha.Find("pa/alpha") == nil {
		t.Fatal("Alpha(true) ColorPicker did not render pa/alpha slider")
	}
	if hex := ha.Find("pa/hex"); hex == nil || hex.Value != "#11223380" {
		t.Fatalf("Alpha(true) hex = %+v, want #11223380", hex)
	}
	// Drag alpha slider to 25%.
	ap := colorBarPoint(t, ha, "pa/alpha", 0.25, false)
	ac := colorBarPoint(t, ha, "pa/alpha", 0.50, false)
	ha.Drag(ac.X, ac.Y, ap.X, ap.Y)
	if math.Abs(float64(alphaVal.A-0.25)) > 0.02 {
		t.Fatalf("alpha after drag = %v, want ~0.25", alphaVal.A)
	}
}

func TestColorPickerBlackWhitePreservesHue(t *testing.T) {
	inModes(t, testColorPickerBlackWhitePreservesHue)
}

func testColorPickerBlackWhitePreservesHue(t *testing.T, headless func(*testing.T, View) *Headless) {
	const wantHue = float32(210)
	col := HSV(wantHue, 0.8, 0.9)
	v := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorPicker("p", col).OnChange(func(_ *Cx, next Color) { col = next }),
		)
	})
	h := headless(t, v)

	// Move Brightness to 0 (pure black), then restore Brightness back up.
	blackPt := colorAreaPoint(t, h, "p/area", 0.8, 0)
	midPt := colorAreaPoint(t, h, "p/area", 0.8, 0.6)
	h.Drag(midPt.X, midPt.Y, blackPt.X, blackPt.Y)
	if col != Black {
		t.Fatalf("bottom edge = %+v, want Black", col)
	}
	h.Drag(blackPt.X, blackPt.Y, midPt.X, midPt.Y)
	gotHue, _, _ := col.HSV()
	if math.Abs(float64(gotHue-wantHue)) > 2 {
		t.Fatalf("hue after returning from black = %v, want ~%v", gotHue, wantHue)
	}

	// Move Saturation to 0 (pure white at top-left), then drag back right.
	whitePt := colorAreaPoint(t, h, "p/area", 0, 1)
	topRight := colorAreaPoint(t, h, "p/area", 0.75, 1)
	h.Drag(topRight.X, topRight.Y, whitePt.X, whitePt.Y)
	if col != White {
		t.Fatalf("top-left = %+v, want White", col)
	}
	h.Drag(whitePt.X, whitePt.Y, topRight.X, topRight.Y)
	gotHue, _, _ = col.HSV()
	if math.Abs(float64(gotHue-wantHue)) > 2 {
		t.Fatalf("hue after returning from white = %v, want ~%v", gotHue, wantHue)
	}

	// External update to achromatic color while mounted preserves internal hue too.
	update(h, v, func() { col = RGB(0x808080) })
	h.Focus("p/area")
	must(t, h.Press("right"))
	gotHue, _, _ = col.HSV()
	if math.Abs(float64(gotHue-wantHue)) > 2 {
		t.Fatalf("hue after external Gray update = %v, want ~%v", gotHue, wantHue)
	}
}

func TestColorPickerKeyboardRTLAndInkBounds(t *testing.T) {
	inModes(t, testColorPickerKeyboardRTLAndInkBounds)
}

func testColorPickerKeyboardRTLAndInkBounds(t *testing.T, headless func(*testing.T, View) *Headless) {
	col := HSV(120, 0.5, 0.5)
	var ends int
	v := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorPicker("p", col).Alpha(true).
				OnChange(func(_ *Cx, next Color) { col = next }).
				OnChangeEnd(func(_ *Cx, _ Color) { ends++ }),
		)
	})
	h := headless(t, v)
	h.Focus("p/area")

	must(t, h.Press("right")) // S: 0.50 -> 0.51
	must(t, h.Press("up"))    // V: 0.50 -> 0.51
	_, s, val := col.HSV()
	if math.Abs(float64(s-0.51)) > 0.015 || math.Abs(float64(val-0.51)) > 0.015 {
		t.Fatalf("1%% key steps gave S=%v V=%v, want ~0.51, ~0.51", s, val)
	}
	must(t, h.Press("shift-right")) // S +0.10
	must(t, h.Press("shift-up"))    // V +0.10
	_, s, val = col.HSV()
	if math.Abs(float64(s-0.61)) > 0.015 || math.Abs(float64(val-0.61)) > 0.015 {
		t.Fatalf("shift 10%% key steps gave S=%v V=%v, want ~0.61, ~0.61", s, val)
	}
	must(t, h.Press("pageup"))
	must(t, h.Press("home")) // S -> 0
	_, s, val = col.HSV()
	if s > 0.01 || math.Abs(float64(val-0.71)) > 0.02 {
		t.Fatalf("pageup+home gave S=%v V=%v, want S=0 V~0.71", s, val)
	}
	must(t, h.Press("end")) // S -> 1
	_, s, _ = col.HSV()
	if s < 0.99 {
		t.Fatalf("end key gave S=%v, want 1", s)
	}
	if ends == 0 {
		t.Fatal("keyboard edits should emit OnChangeEnd")
	}

	// Hue bar keyboard steps.
	h.Focus("p/hue")
	must(t, h.Press("shift-right")) // 120 -> 135
	hue, _, _ := col.HSV()
	if math.Abs(float64(hue-135)) > 1 {
		t.Fatalf("hue after shift-right = %v, want 135", hue)
	}
	must(t, h.Press("end"))
	if n := h.Find("p/hue"); n == nil || n.ValueText != "359°" {
		t.Fatalf("hue after end = %+v, want 359°", n)
	}

	// Alpha bar keyboard steps.
	h.Focus("p/alpha")
	must(t, h.Press("shift-left"))
	if math.Abs(float64(col.A-0.90)) > 0.015 {
		t.Fatalf("alpha after shift-left = %v, want ~0.90", col.A)
	}
	must(t, h.Press("home"))
	if col.A != 0 {
		t.Fatalf("alpha after home = %v, want 0", col.A)
	}

	// Geometry: verify SV area and bar thumb pads keep reticles and all child ink strictly inside parent ownInk.
	areaB := mustBounds(t, h, "p/area")
	var inkErr string
	h.do(func() {
		var checkSubtree func(parent string, outer Rect, outerInk hitExtent, n *node)
		checkSubtree = func(parent string, outer Rect, outerInk hitExtent, n *node) {
			if inkErr != "" {
				return
			}
			b := n.bounds
			if b.X < outer.X-0.5 || b.Y < outer.Y-0.5 || b.X+b.Width > outer.X+outer.Width+0.5 || b.Y+b.Height > outer.Y+outer.Height+0.5 {
				inkErr = fmt.Sprintf("%s descendant id=%q bounds %+v escape parent bounds %+v", parent, n.id, b, outer)
				return
			}
			ink := n.ownInk(h.w.scale)
			if ink.x0 < outerInk.x0-0.5 || ink.y0 < outerInk.y0-0.5 || ink.x1 > outerInk.x1+0.5 || ink.y1 > outerInk.y1+0.5 {
				inkErr = fmt.Sprintf("%s descendant id=%q ownInk %+v escapes parent ownInk %+v", parent, n.id, ink, outerInk)
				return
			}
			for _, child := range n.children {
				checkSubtree(parent, outer, outerInk, child)
			}
		}
		if n := h.w.presented.byID.get("p/area"); n == nil {
			inkErr = "missing p/area node"
		} else {
			if len(n.children) == 0 || math.Abs(float64(n.children[0].bounds.Height-(colorAreaHeight-colorThumbSize))) > 1 {
				inkErr = fmt.Sprintf("p/area image height = %v, want %d", n.children[0].bounds.Height, colorAreaHeight-colorThumbSize)
			}
			checkSubtree("p/area", areaB, n.ownInk(h.w.scale), n)
		}
		for _, id := range []string{"p/hue", "p/alpha"} {
			bar := h.w.presented.byID.get(id)
			if bar == nil {
				inkErr = "missing " + id
				break
			}
			if len(bar.children) == 0 || math.Abs(float64(bar.children[0].bounds.Height-(colorBarHeight-4))) > 1 {
				inkErr = fmt.Sprintf("%s image height = %v, want %d", id, bar.children[0].bounds.Height, colorBarHeight-4)
				break
			}
			checkSubtree(id, bar.bounds, bar.ownInk(h.w.scale), bar)
		}
	})
	if inkErr != "" {
		t.Fatal(inkErr)
	}

	// RTL: SV area keeps left=0 -> right=1 saturation (visual direction), while Hue mirrors.
	rtlCol := HSV(180, 0.5, 0.8)
	vRTL := newView(func(*Cx) Element {
		return Div().LayoutDirection(LayoutDirectionRightToLeft).Padding(16).Child(
			ColorPicker("pr", rtlCol).OnChange(func(_ *Cx, next Color) { rtlCol = next }),
		)
	})
	hRTL := headless(t, vRTL)
	hRTL.Focus("pr/area")
	must(t, hRTL.Press("shift-right"))
	_, sRTL, _ := rtlCol.HSV()
	if sRTL <= 0.55 {
		t.Fatalf("RTL SV right key did not increase visual saturation: S=%v", sRTL)
	}
	hRTL.Focus("pr/hue")
	must(t, hRTL.Press("shift-right")) // RTL logical left => decrease hue
	hVal, _, _ := rtlCol.HSV()
	if math.Abs(float64(hVal-165)) > 1 {
		t.Fatalf("RTL hue shift-right = %v, want ~165", hVal)
	}
}

func TestColorPickerPhysicalThumbPositions(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			rtl := dir == LayoutDirectionRightToLeft
			col := HSV(90, 0.25, 0.75)
			col.A = 0.25
			h := headless(t, newView(func(*Cx) Element {
				return Div().LayoutDirection(dir).Child(ColorPicker("p", col).Alpha(true).
					ShowInputs(false).OnChange(func(_ *Cx, c Color) { col = c }))
			}))
			check := func(id string, want Point) {
				t.Helper()
				f := h.w.presented
				row := f.byID.get(id).children[1]
				if id == "p/area" {
					row = row.children[1]
				}
				got := f.windowBounds(row.children[1]).Center()
				if math.Abs(float64(got.X-want.X)) > 1 || math.Abs(float64(got.Y-want.Y)) > 1 {
					t.Fatalf("rtl=%v %s thumb = %v, want %v", rtl, id, got, want)
				}
			}
			check("p/area", colorAreaPoint(t, h, "p/area", 0.25, 0.75))
			white := colorAreaPoint(t, h, "p/area", 0, 1)
			h.ClickAt(white.X, white.Y)
			check("p/area", white)
			if col.R != 1 || col.G != 1 || col.B != 1 {
				t.Fatalf("rtl=%v top left color = %v, want white", rtl, col)
			}
			sv := colorAreaPoint(t, h, "p/area", 0.75, 0.5)
			h.Drag(white.X, white.Y, sv.X, sv.Y)
			check("p/area", sv)
			for _, id := range []string{"p/hue", "p/alpha"} {
				start := colorBarPoint(t, h, id, 0.25, rtl)
				check(id, start)
				end := colorBarPoint(t, h, id, 0.75, rtl)
				h.ClickAt(end.X, end.Y)
				check(id, end)
				h.Drag(end.X, end.Y, start.X, start.Y)
				check(id, start)
				h.Drag(start.X, start.Y, end.X, end.Y)
				check(id, end)
			}
			want := HSV(270, 0.75, 0.5)
			want.A = 0.75
			if !colorNear(col, want, 0.01) {
				t.Fatalf("rtl=%v selected %v, want %v", rtl, col, want)
			}
			noErrors(t, h)
		}
	})
}

func TestColorPickerFormatsInputsAndEscape(t *testing.T) {
	inModes(t, testColorPickerFormatsInputsAndEscape)
}

func testColorPickerFormatsInputsAndEscape(t *testing.T, headless func(*testing.T, View) *Headless) {
	col := RGB(0x336699)
	var changes int
	v := newView(func(*Cx) Element {
		return Div().Column().Gap(8).Child(
			ColorPicker("p", col).Alpha(true).
				OnChange(func(_ *Cx, next Color) {
					col = next
					changes++
				}),
			Button("outside", "Outside"),
		)
	})
	h := headless(t, v)

	// Invalid hex marks border & semantics invalid without emitting OnChange;
	// Escape restores the previous canonical hex and clears invalid state.
	h.Focus("p/hex")
	must(t, h.Press("mod-a"))
	h.Type("#zzzzzz")
	must(t, h.Press("enter"))
	if changes != 0 {
		t.Fatalf("invalid hex emitted OnChange: %d", changes)
	}
	if hex := h.Find("p/hex"); hex == nil || !hex.Invalid {
		t.Fatalf("invalid hex node = %+v, want Invalid=true", hex)
	}
	must(t, h.Press("escape"))
	if hex := h.Find("p/hex"); hex == nil || hex.Invalid || hex.Value != "#336699ff" {
		t.Fatalf("after Escape hex = %+v, want valid #336699ff", hex)
	}

	// Short hex submits on blur as well as Enter.
	must(t, h.Press("mod-a"))
	h.Type("#0f8")
	h.Focus("outside")
	if !colorNear(col, RGB(0x00ff88), 1.0/255) {
		t.Fatalf("blur commit #0f8 gave %+v, want #00FF88", col)
	}

	// Cycle format: Hex -> RGB -> HSL -> HSV -> Hex.
	must(t, h.Click("p/format"))
	if h.Find("p/r") == nil || h.Find("p/g") == nil || h.Find("p/b") == nil || h.Find("p/a") == nil {
		t.Fatal("RGB format missing channel inputs")
	}
	h.Focus("p/r")
	must(t, h.Press("pageup")) // +10 in NumberField
	if col.R == 0 {
		t.Fatalf("editing RGB R channel did not update color: %+v", col)
	}

	must(t, h.Click("p/format"))
	if h.Find("p/h") == nil || h.Find("p/s") == nil || h.Find("p/l") == nil || h.Find("p/a") == nil {
		t.Fatal("HSL format missing channel inputs")
	}
	must(t, h.Click("p/format"))
	if h.Find("p/h") == nil || h.Find("p/s") == nil || h.Find("p/v") == nil || h.Find("p/a") == nil {
		t.Fatal("HSV format missing channel inputs")
	}
	must(t, h.Click("p/format"))
	if h.Find("p/hex") == nil {
		t.Fatal("format button did not wrap back to Hex")
	}
}

func TestColorFieldEscapeClearsInvalidHex(t *testing.T) {
	col := RGB(0x3366ff)
	var changes int
	h := headless(t, newView(func(*Cx) Element {
		return ColorField("cf", col).Alpha(true).OnChange(func(_ *Cx, c Color) {
			col = c
			changes++
		})
	}))
	const id = "cf/popover/picker/hex"
	must(t, h.Click("cf"))
	h.Focus(id)
	for _, draft := range []string{"#11223380", "#zzzzzz"} {
		must(t, h.Press("mod-a"))
		h.Type(draft)
		must(t, h.Press("enter"))
	}
	if n := h.Find(id); n == nil || !n.Invalid {
		t.Fatalf("expected invalid hex, got %+v", n)
	}
	must(t, h.Press("escape"))
	if h.Find("cf/popover") != nil || h.Focused() != "cf" {
		t.Fatal("Escape did not close the picker and return focus")
	}
	must(t, h.Click("cf"))
	if n := h.Find(id); n == nil || n.Invalid || n.Value != "#11223380" || changes != 1 {
		t.Fatalf("reopened hex = %+v, changes = %d, want valid #11223380 and one change", n, changes)
	}
	noErrors(t, h)
}

func TestColorPickerAndFieldInvalidFormat(t *testing.T) {
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Child(
			ColorField("cf", RGB(0x123456)).Format(ColorInputFormat(255)),
			ColorPicker("p", RGB(0x123456)).Format(ColorInputFormat(99)),
		)
	}), HeadlessOptions{Width: 480, Height: 640})
	defer h.Close()
	must(t, h.Click("cf"))
	for _, id := range []string{"p", "cf/popover/picker"} {
		if n := h.Find(id + "/hex"); n == nil || n.Value != "#123456" {
			t.Fatalf("%s: expected Hex input, got %+v", id, n)
		}
	}
	must(t, h.Click("cf/popover/picker/format"))
	if h.Find("cf/popover/picker/r") == nil {
		t.Fatal("format toggle did not advance from Hex to RGB")
	}
	noErrors(t, h)
}

func TestColorPickerHSLChannelPrecision(t *testing.T) {
	for _, tc := range []struct {
		channel, input string
		initial, want  Color
	}{
		{"h", "120", RGB(0x020000), RGB(0x000200)},
		{"s", "70", HSLA(47.25, 0.632, 0.416, 0.5), HSLA(47.25, 0.7, 0.416, 0.5)},
		{"l", "70", HSLA(47.25, 0.632, 0.416, 0.5), HSLA(47.25, 0.632, 0.7, 0.5)},
	} {
		t.Run(tc.channel, func(t *testing.T) {
			col := tc.initial
			h := headless(t, newView(func(*Cx) Element {
				return ColorPicker("p", col).Format(ColorFormatHSL).Alpha(true).
					OnChange(func(_ *Cx, c Color) { col = c })
			}))
			h.Focus("p/" + tc.channel)
			must(t, h.Press("mod-a"))
			h.Type(tc.input)
			must(t, h.Press("enter"))
			if !colorNear(col, tc.want, 1e-6) {
				t.Fatalf("edited color = %+v, want %+v", col, tc.want)
			}
			noErrors(t, h)
		})
	}
}

func TestColorPickerRoundedHueWraps(t *testing.T) {
	for _, mode := range []ColorInputFormat{ColorFormatHSL, ColorFormatHSV} {
		h := headless(t, newView(func(*Cx) Element {
			return ColorPicker("p", RGB(0xff0001)).Format(mode)
		}))
		if n := h.Find("p/h"); n == nil || n.Value != "0" {
			t.Errorf("%s hue = %+v, want 0", mode.label(), n)
		}
		noErrors(t, h)
	}
}

func TestColorPickerPreviewSwatchesAndConstraints(t *testing.T) {
	inModes(t, testColorPickerPreviewSwatchesAndConstraints)
}

func testColorPickerPreviewSwatchesAndConstraints(t *testing.T, headless func(*testing.T, View) *Headless) {
	initial := RGB(0x2255aa)
	col := initial
	swatches := []ColorSwatch{
		{Color: RGB(0xff0000), Label: "Alert"},
		{Color: RGB(0x00ff00)},
		{Color: RGB(0xff0000)}, // duplicate color must still get a unique ID
	}
	readOnly, disabled := false, false
	var changes, ends int
	v := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorPicker("p", col).
				Swatches(swatches...).
				ReadOnly(readOnly).
				Disabled(disabled).
				OnChange(func(_ *Cx, next Color) {
					col = next
					changes++
				}).
				OnChangeEnd(func(_ *Cx, _ Color) {
					ends++
				}),
		)
	})
	h := headless(t, v)

	// Select swatch 0 and verify Selected state + callbacks.
	must(t, h.Click("p/swatches/swatch-0"))
	if col != RGB(0xff0000) || changes != 1 || ends != 1 {
		t.Fatalf("after swatch-0: col=%v changes=%d ends=%d", col, changes, ends)
	}
	if sw0, sw2 := h.Find("p/swatches/swatch-0"), h.Find("p/swatches/swatch-2"); sw0 == nil || sw2 == nil || !sw0.Selected || !sw2.Selected || sw0.Label != "Alert" {
		t.Fatalf("swatch nodes unexpected: sw0=%+v sw2=%+v", sw0, sw2)
	}

	// Click previous-color preview half to restore initial color.
	must(t, h.Click("p/preview/origin"))
	if !colorNear(col, initial, 1.0/255) || ends != 2 {
		t.Fatalf("after origin restore: col=%+v want %+v, ends=%d", col, initial, ends)
	}

	// ReadOnly blocks edits across area, hue, swatches, and hex.
	before := col
	beforeChanges := changes
	update(h, v, func() { readOnly = true })
	h.Focus("p/area")
	must(t, h.Press("right"))
	h.Focus("p/hue")
	must(t, h.Press("right"))
	must(t, h.Click("p/swatches/swatch-1"))
	if col != before || changes != beforeChanges {
		t.Fatalf("ReadOnly allowed modification: col=%+v changes=%d->%d", col, beforeChanges, changes)
	}

	// ShowInputs(false) & ShowPreview(false) hide sections cleanly.
	h2 := headless(t, newView(func(*Cx) Element {
		return ColorPicker("min", col).ShowInputs(false).ShowPreview(false).Format(ColorFormatRGB)
	}))
	if h2.Find("min/preview") != nil || h2.Find("min/format") != nil {
		t.Fatal("ShowInputs(false)/ShowPreview(false) left preview or inputs visible")
	}
}

func TestColorFieldPopoverClearCompactAndAgent(t *testing.T) {
	for _, verify := range []bool{false, true} {
		name := "plain"
		if verify {
			name = "verify"
		}
		t.Run(name, func(t *testing.T) {
			testColorFieldPopoverClearCompactAndAgent(t, func(t *testing.T, v View) *Headless {
				t.Helper()
				h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 640, verifyIncremental: verify})
				t.Cleanup(h.Close)
				return h
			})
		})
	}
}

func testColorFieldPopoverClearCompactAndAgent(t *testing.T, headless func(*testing.T, View) *Headless) {
	col := Transparent
	unset := true
	alpha := false
	compact := false
	readOnly := false
	var clears, changes, ends int

	v := newView(func(*Cx) Element {
		return Div().Padding(16).Column().Gap(8).Child(
			ColorField("cf", col).
				Label("Accent").
				Placeholder("No accent").
				Alpha(alpha).
				Unset(unset).
				Compact(compact).
				ReadOnly(readOnly).
				Swatches(ColorSwatch{Color: RGB(0x2563eb), Label: "Blue"}).
				OnChange(func(_ *Cx, next Color) {
					col = next
					unset = false
					changes++
				}).
				OnChangeEnd(func(_ *Cx, _ Color) {
					ends++
				}).
				OnClear(func(*Cx) {
					unset = true
					col = Transparent
					clears++
				}),
			Button("after", "After"),
		)
	})
	h := headless(t, v)

	// Unset exposes empty Value, placeholder ValueText, and hides clear button.
	n := h.Find("cf")
	if n == nil || n.Role != string(RoleColorWell) || n.HasPopup != "dialog" || n.Value != "" || n.ValueText != "No accent" || n.Expanded == nil || *n.Expanded {
		t.Fatalf("initial unset ColorField semantic = %+v", n)
	}
	if h.Find("cf/clear") != nil {
		t.Fatal("unset ColorField should not render clear button")
	}

	// Unset vs transparent black with Alpha(true).
	update(h, v, func() {
		alpha = true
		unset = false
		col = Transparent
	})
	if n := h.Find("cf"); n == nil || n.Value != "#00000000" {
		t.Fatalf("transparent black ColorField value = %+v, want #00000000", n)
	}
	if h.Find("cf/clear") == nil {
		t.Fatal("set ColorField with OnClear should expose cf/clear")
	}

	// Open popover with Alt+Down; focus moves into popover picker.
	h.Focus("cf")
	must(t, h.Press("alt-down"))
	if n := h.Find("cf"); n == nil || n.Expanded == nil || !*n.Expanded || h.Find("cf/popover") == nil {
		t.Fatalf("popover did not open via Alt+Down: cf=%+v", h.Find("cf"))
	}
	if !onOrIn(h.Focused(), "cf/popover") {
		t.Fatalf("FocusOnOpen did not move focus into popover: %q", h.Focused())
	}

	// Selecting a swatch updates color; Escape closes popover and restores focus to cf.
	must(t, h.Click("cf/popover/picker/swatches/swatch-0"))
	if col != RGB(0x2563eb) || unset || changes == 0 || ends == 0 {
		t.Fatalf("popover swatch click: col=%+v unset=%v changes=%d ends=%d", col, unset, changes, ends)
	}
	must(t, h.Press("escape"))
	if h.Find("cf/popover") != nil || h.Focused() != "cf" {
		t.Fatalf("Escape close failed: popover=%v focused=%q", h.Find("cf/popover"), h.Focused())
	}

	// Re-open via click, re-click trigger toggles closed without re-opening.
	must(t, h.Click("cf"))
	if h.Find("cf/popover") == nil {
		t.Fatal("click did not open popover")
	}
	must(t, h.Click("cf"))
	if h.Find("cf/popover") != nil {
		t.Fatal("clicking open trigger did not close popover")
	}

	// Open popover and click popover's Clear button.
	must(t, h.Click("cf"))
	if h.Find("cf/popover/clear") == nil {
		t.Fatal("open popover missing cf/popover/clear button")
	}
	must(t, h.Click("cf/popover/clear"))
	if !unset || clears != 1 || h.Find("cf/popover") != nil {
		t.Fatalf("popover clear: unset=%v clears=%d popover=%v", unset, clears, h.Find("cf/popover"))
	}

	// Agent set_value: set #11223344, reject invalid, clear with "".
	c, rev := agentHello(t, h, agent.CapMutate)
	mustAgent := func(val any) error {
		raw, err := json.Marshal(val)
		if err != nil {
			t.Fatal(err)
		}
		res, err := c.Act(agent.ActParams{Rev: rev, Target: "cf", Op: agent.OpSetValue, Value: json.RawMessage(raw)})
		if err == nil {
			rev = res.Rev
		}
		return err
	}
	if err := mustAgent("#11223344"); err != nil {
		t.Fatalf("agent set_value #11223344 failed: %v", err)
	}
	if !colorNear(col, RGBA(0x112233, float32(0x44)/255), 1.0/255) || unset {
		t.Fatalf("after agent set_value: col=%+v unset=%v", col, unset)
	}
	// Clicking field trailing cf/clear while closed clears without opening popover.
	must(t, h.Click("cf/clear"))
	if !unset || clears != 2 || h.Find("cf/popover") != nil {
		t.Fatalf("field cf/clear: unset=%v clears=%d popover=%v", unset, clears, h.Find("cf/popover"))
	}
	rev = h.Rev()
	if err := mustAgent("#0f8"); err != nil || !colorNear(col, RGB(0x00ff88), 1.0/255) {
		t.Fatalf("agent set_value #0f8: err=%v col=%+v", err, col)
	}
	if err := mustAgent("not-a-color"); err == nil {
		t.Fatal("agent set_value accepted invalid color string")
	}
	if err := mustAgent(""); err != nil || !unset || clears != 3 {
		t.Fatalf("agent set_value empty string clear: err=%v unset=%v clears=%d", err, unset, clears)
	}

	// Compact mode renders square swatch trigger only (no inline clear icon or chevron).
	update(h, v, func() {
		compact = true
		alpha = false
		unset = false
		col = RGB(0x445566)
	})
	if b := mustBounds(t, h, "cf"); math.Abs(float64(b.Width-28)) > 1 || math.Abs(float64(b.Height-28)) > 1 {
		t.Fatalf("compact ColorField bounds = %+v, want ~28x28", b)
	}
	if h.Find("cf/clear") != nil {
		t.Fatal("compact ColorField should not render inline cf/clear button")
	}
	rev = h.Rev()
	// Alpha(false) must reject non-ff alpha in Agent set_value.
	if err := mustAgent("#11223380"); err == nil {
		t.Fatal("Alpha(false) ColorField accepted translucent agent hex")
	}

	// ReadOnly blocks agent set_value and opening popover.
	update(h, v, func() { readOnly = true })
	rev = h.Rev()
	if err := mustAgent("#abcdef"); err == nil {
		t.Fatal("ReadOnly ColorField accepted agent set_value")
	}
	must(t, h.Click("cf"))
	if h.Find("cf/popover") != nil {
		t.Fatal("ReadOnly ColorField opened popover on click")
	}
}

func TestColorPickerContentTransformCulls(t *testing.T) {
	var tr Transform
	col := HSV(30, 0.7, 0.8)
	v := newView(func(*Cx) Element {
		return Div().SizeFull().Child(
			Div().ID("vp").Width(320).Height(260).Shrink(0).OverflowHidden().
				ContentTransform(tr).Child(
				ColorPicker("p", col).Alpha(true).ShowInputs(false).
					Swatches(ColorSwatch{Color: RGB(0xff0000)}).
					OnChange(func(_ *Cx, next Color) { col = next }),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 340, ManualClock: true, verifyIncremental: true})
	t.Cleanup(h.Close)

	for _, scale := range []float32{2.5, 0.4} {
		for d := float32(-700); d <= 400; d += 35 {
			for _, xy := range [][2]float32{{d, 0}, {0, d}} {
				update(h, v, func() { tr = Transform{Scale: scale, X: xy[0], Y: xy[1]} })
				if errs := h.Errors(); len(errs) > 0 {
					t.Fatalf("scale=%g xy=%v: %v", scale, xy, errs[0])
				}
			}
		}
	}
}

func TestColorPickerAndFieldStateNoLeak500(t *testing.T) {
	gen := 0
	showPicker := true
	col := RGB(0x4488cc)
	v := newView(func(*Cx) Element {
		root := Div().ID("root").Padding(16).Column().Gap(8)
		if showPicker {
			root.Child(ColorPicker("p-"+strconv.Itoa(gen), col).Alpha(true))
		} else {
			root.Child(ColorField("cf-"+strconv.Itoa(gen), col).Alpha(true))
		}
		return root
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 480, ManualClock: true})
	defer h.Close()

	for i := range 500 {
		update(h, v, func() {
			gen = i
			showPicker = i%2 == 0
			col = HSV(float32((i*37)%360), 0.75, 0.85)
		})
		if !showPicker {
			must(t, h.Click("root/cf-"+strconv.Itoa(i)))
		}
	}
	var stale int
	h.do(func() {
		for id := range h.w.states {
			if strings.HasPrefix(id, "root/p-") || strings.HasPrefix(id, "root/cf-") {
				if !strings.HasPrefix(id, "root/p-"+strconv.Itoa(gen)) &&
					!strings.HasPrefix(id, "root/cf-"+strconv.Itoa(gen)) {
					stale++
				}
			}
		}
	})
	if stale != 0 {
		t.Fatalf("retained %d stale picker/field states after 500 mount/destroy cycles", stale)
	}
}

func BenchmarkColorPickerDrag(b *testing.B) {
	options := HeadlessOptions{Width: 400, Height: 480, ManualClock: true}
	b.Run("SVDrag", func(b *testing.B) {
		col := HSV(200, 0.5, 0.5)
		v := newView(func(*Cx) Element {
			return ColorPicker("p", col).Alpha(true).OnChange(func(_ *Cx, next Color) { col = next })
		})
		h := NewHeadless(v, options)
		defer h.Close()
		bounds, err := h.bounds("p/area")
		if err != nil {
			b.Fatal(err)
		}
		startX := bounds.X + colorThumbPad + 0.1*(bounds.Width-colorThumbSize)
		endX := bounds.X + colorThumbPad + 0.9*(bounds.Width-colorThumbSize)
		y := bounds.Y + bounds.Height/2
		h.PressAt(startX, y)
		benchmarkDateFrames(b, func(i int) {
			f := float32(i%64) / 63
			h.MoveAt(startX+f*(endX-startX), y)
		})
		h.ReleaseAt(endX, y)
	})
	b.Run("HueDrag", func(b *testing.B) {
		col := HSV(0, 0.8, 0.9)
		v := newView(func(*Cx) Element {
			return ColorPicker("p", col).Alpha(true).OnChange(func(_ *Cx, next Color) { col = next })
		})
		h := NewHeadless(v, options)
		defer h.Close()
		bounds, err := h.bounds("p/hue")
		if err != nil {
			b.Fatal(err)
		}
		startX := bounds.X + colorThumbPad
		span := bounds.Width - colorThumbSize
		y := bounds.Y + bounds.Height/2
		h.PressAt(startX, y)
		benchmarkDateFrames(b, func(i int) {
			f := float32(i%60) / 59
			h.MoveAt(startX+f*span, y)
		})
		h.ReleaseAt(startX+span, y)
	})
}

func TestColorPickerDragCancelAndInterruptedPopover(t *testing.T) {
	inModes(t, testColorPickerDragCancelAndInterruptedPopover)
}

func testColorPickerDragCancelAndInterruptedPopover(t *testing.T, headless func(*testing.T, View) *Headless) {
	initial := HSV(90, 0.7, 0.8)
	col := initial
	var changes, ends int
	v := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorPicker("p", col).
				Alpha(true).
				OnChange(func(_ *Cx, next Color) {
					col = next
					changes++
				}).
				OnChangeEnd(func(_ *Cx, _ Color) {
					ends++
				}),
		)
	})
	h := headless(t, v)

	// Unexpected/future cancel phases must not mutate color or emit changes.
	var missing bool
	h.do(func() {
		for _, id := range []string{"p/area", "p/hue", "p/alpha"} {
			n := h.w.presented.byID.get(id)
			if n == nil || n.onDrag == nil {
				missing = true
				return
			}
			n.onDrag(h.w.nodeContext(n), DragEvent{
				Phase:  DragPhase(99),
				LocalX: 120,
				LocalY: 40,
				Width:  200,
				Height: 200,
			})
		}
	})
	if missing {
		t.Fatal("missing onDrag handler on p/area, p/hue, or p/alpha")
	}
	if !colorNear(col, initial, 1.0/255) || changes != 0 || ends != 0 {
		t.Fatalf("unexpected DragPhase mutated state: col=%+v changes=%d ends=%d", col, changes, ends)
	}

	// Normal drag afterwards must still work cleanly without any stuck state.
	hp0 := colorBarPoint(t, h, "p/hue", 0.25, false)
	hp1 := colorBarPoint(t, h, "p/hue", 0.75, false)
	h.Drag(hp0.X, hp0.Y, hp1.X, hp1.Y)
	gotHue, _, _ := col.HSV()
	if math.Abs(float64(gotHue-270)) > 5 || changes == 0 || ends != 1 {
		t.Fatalf("drag after ignored phase failed: hue=%v changes=%d ends=%d", gotHue, changes, ends)
	}

	// Closing a ColorField popover with Escape mid-drag must clean up safely without locking future drags.
	fCol := HSV(30, 0.75, 0.85)
	var fChanges, fEnds int
	fv := newView(func(*Cx) Element {
		return Div().Padding(16).Child(
			ColorField("cf", fCol).
				Alpha(true).
				OnChange(func(_ *Cx, next Color) {
					fCol = next
					fChanges++
				}).
				OnChangeEnd(func(_ *Cx, _ Color) {
					fEnds++
				}),
		)
	})
	fh := headless(t, fv)

	must(t, fh.Click("cf"))
	if fh.Find("cf/popover") == nil {
		t.Fatal("cf/popover did not open")
	}
	sPt := colorBarPoint(t, fh, "cf/popover/picker/hue", 0.1, false)
	mPt := colorBarPoint(t, fh, "cf/popover/picker/hue", 0.5, false)
	fh.PressAt(sPt.X, sPt.Y)
	fh.MoveAt(mPt.X, mPt.Y)
	if fEnds != 0 {
		t.Fatalf("during hue drag before Escape: fEnds=%d, want 0", fEnds)
	}

	// Escape closes cf/popover during hue drag, cancelling capture and emitting DragCancel
	// without triggering OnChangeEnd while preserving the already-delivered color.
	must(t, fh.Press("escape"))
	if fh.Find("cf/popover") != nil {
		t.Fatal("Escape did not close cf/popover during active drag")
	}
	var captureAfterEscape string
	fh.do(func() { captureAfterEscape = fh.w.activeCaptureID() })
	if captureAfterEscape != "" || fEnds != 0 {
		t.Fatalf("after Escape close mid-drag: capture=%q fEnds=%d, want empty capture and 0 DragEnd/commit", captureAfterEscape, fEnds)
	}
	colAfterEscape := fCol
	changesAfterEscape := fChanges

	// The delayed physical pointer release must now be a no-op on the closed popover.
	fh.ReleaseAt(mPt.X, mPt.Y)
	if fCol != colAfterEscape || fChanges != changesAfterEscape || fEnds != 0 {
		t.Fatalf("post-escape release mutated closed popover state: col=%+v->%+v changes=%d->%d ends=%d",
			colAfterEscape, fCol, changesAfterEscape, fChanges, fEnds)
	}

	// Re-open popover and verify slider dragging remains completely responsive.
	must(t, fh.Click("cf"))
	if fh.Find("cf/popover") == nil {
		t.Fatal("cf/popover failed to reopen after interrupted drag")
	}
	r0 := colorBarPoint(t, fh, "cf/popover/picker/hue", 0.5, false)
	r1 := colorBarPoint(t, fh, "cf/popover/picker/hue", 0.8, false)
	fh.Drag(r0.X, r0.Y, r1.X, r1.Y)
	reHue, _, _ := fCol.HSV()
	if math.Abs(float64(reHue-288)) > 6 || fEnds != 1 {
		t.Fatalf("drag after reopened popover failed: hue=%v ends=%d", reHue, fEnds)
	}
}

func TestColorPickerAndFieldUseAppStrings(t *testing.T) {
	col := RGBA(0x336699, 0.5)
	fmtMode := ColorFormatRGB
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			ColorPicker("cp", col).Alpha(true).Format(fmtMode).
				Swatches(ColorSwatch{Color: RGB(0x112233)}).
				OnChange(func(_ *Cx, c Color) { col = c }),
			ColorField("cfunset", Color{}).Unset(true),
			ColorField("cfset", col).OnClear(func(*Cx) {}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 640, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkPicker := func(
		groupLbl, areaLbl, areaVal, hueLbl, hueVal, alphaLbl, alphaVal,
		origLbl, fmtLbl, swatchesLbl, ch0Lbl, ch1Lbl, ch2Lbl, ch3Lbl,
		unsetVal, clearLbl string,
	) {
		t.Helper()
		tree := h.Tree()
		if n := tree.Find("root/cp"); n == nil || n.Label != groupLbl {
			t.Fatalf("picker group = %+v, want Label %q", n, groupLbl)
		}
		if n := tree.Find("root/cp/area"); n == nil || n.Label != areaLbl || n.ValueText != areaVal {
			t.Fatalf("picker area = %+v, want Label %q ValueText %q", n, areaLbl, areaVal)
		}
		if n := tree.Find("root/cp/hue"); n == nil || n.Label != hueLbl || n.ValueText != hueVal {
			t.Fatalf("picker hue = %+v, want Label %q ValueText %q", n, hueLbl, hueVal)
		}
		if n := tree.Find("root/cp/alpha"); n == nil || n.Label != alphaLbl || n.ValueText != alphaVal {
			t.Fatalf("picker alpha = %+v, want Label %q ValueText %q", n, alphaLbl, alphaVal)
		}
		if n := tree.Find("root/cp/preview/origin"); n == nil || n.Label != origLbl {
			t.Fatalf("picker origin = %+v, want Label %q", n, origLbl)
		}
		if n := tree.Find("root/cp/format"); n == nil || n.Label != fmtLbl {
			t.Fatalf("picker format = %+v, want Label %q", n, fmtLbl)
		}
		if n := tree.Find("root/cp/swatches"); n == nil || n.Label != swatchesLbl {
			t.Fatalf("picker swatches = %+v, want Label %q", n, swatchesLbl)
		}
		for _, pair := range [][2]string{{"r", ch0Lbl}, {"g", ch1Lbl}, {"b", ch2Lbl}, {"a", ch3Lbl}} {
			if n := tree.Find("root/cp/" + pair[0]); n == nil || n.Label != pair[1] {
				t.Fatalf("picker channel %s = %+v, want Label %q", pair[0], n, pair[1])
			}
		}
		if n := tree.Find("root/cfunset"); n == nil || n.ValueText != unsetVal {
			t.Fatalf("unset colorfield = %+v, want ValueText %q", n, unsetVal)
		}
		if n := tree.Find("root/cfset/clear"); n == nil || n.Label != clearLbl {
			t.Fatalf("colorfield clear = %+v, want Label %q", n, clearLbl)
		}
	}

	checkPicker(
		"Color picker", "Color saturation and brightness", "Saturation 67%, Brightness 60%, #33669980",
		"Hue", "210°", "Alpha", "50%", "Restore previous color", "Color format: RGB", "Color swatches",
		"Red", "Green", "Blue", "Alpha", "None", "Clear color",
	)

	custom := testCustomStrings()
	h.Run(func(a *App) { a.SetStrings(custom) })
	checkPicker(
		custom.ColorPicker, custom.ColorArea, custom.ColorSaturationBrightness(67, 60, "#33669980"),
		custom.ColorHue, custom.Degrees(210), custom.ColorAlpha, "50%", custom.ColorRestorePrevious,
		custom.ColorFormat("RGB"), custom.ColorSwatches,
		custom.ColorRed, custom.ColorGreen, custom.ColorBlue, custom.ColorAlpha,
		custom.ColorNone, custom.ClearColor,
	)

	// Switch ColorPicker to Hex / HSL / HSV and open ColorField popover under custom Strings.
	update(h, v, func() { fmtMode = ColorFormatHex })
	if n := h.Tree().Find("root/cp/hex"); n == nil || n.Label != custom.ColorHex {
		t.Fatalf("hex input = %+v, want Label %q", n, custom.ColorHex)
	}
	update(h, v, func() { fmtMode = ColorFormatHSL })
	if n := h.Tree().Find("root/cp/l"); n == nil || n.Label != custom.ColorLightness {
		t.Fatalf("hsl lightness = %+v, want Label %q", n, custom.ColorLightness)
	}
	update(h, v, func() { fmtMode = ColorFormatHSV })
	for _, pair := range [][2]string{{"h", custom.ColorHue}, {"s", custom.ColorSaturation}, {"v", custom.ColorBrightness}} {
		if n := h.Tree().Find("root/cp/" + pair[0]); n == nil || n.Label != pair[1] {
			t.Fatalf("hsv %s = %+v, want Label %q", pair[0], n, pair[1])
		}
	}

	must(t, h.Click("root/cfset"))
	tree := h.Tree()
	if pop := tree.Find("root/cfset/popover"); pop == nil || pop.Label != custom.ChooseColor {
		t.Fatalf("colorfield popover = %+v, want Label %q", pop, custom.ChooseColor)
	}
	if clr := tree.Find("root/cfset/popover/clear"); clr == nil || clr.Label != custom.Clear {
		t.Fatalf("colorfield popover clear = %+v, want Label %q", clr, custom.Clear)
	}

	h.Run(func(a *App) { a.SetStrings(Strings{}) })
	tree = h.Tree()
	if pop := tree.Find("root/cfset/popover"); pop == nil || pop.Label != "Choose color" {
		t.Fatalf("reset popover = %+v, want Label %q", pop, "Choose color")
	}
	if clr := tree.Find("root/cfset/popover/clear"); clr == nil || clr.Label != "Clear" {
		t.Fatalf("reset popover clear = %+v, want Label %q", clr, "Clear")
	}
	noErrors(t, h)
}

func TestColorPickerAndFieldStylegenMethods(t *testing.T) {
	col := RGB(0x336699)
	customBorder := RGB(0x2244AA)
	customBg := RGB(0xEEEEEE)
	hoverBorder := RGB(0xCC5500)
	hoverBg := RGB(0xDDEEFF)
	var bgVal Value[Color]
	bgVal.Set(customBg)
	var cpRef, cfRef Ref

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Padding(0).Gap(0).Child(
			ColorPicker("cp", col).
				Width(320).Margin(12).
				BorderColor(customBorder).Background(customBg).
				HoverStyle(func(s *Style) { s.BorderColor(hoverBorder) }).
				Ref(&cpRef),
			ColorField("cf", col).
				Width(210).Margin(10).
				BorderColor(customBorder).BackgroundFrom(&bgVal).
				HoverStyle(func(s *Style) { s.Background(hoverBg) }).
				Private().
				Ref(&cfRef),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 640, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	cpBounds := mustBounds(t, h, "root/cp")
	if cpBounds.Width != 320 || cpBounds.X != 12 || cpBounds.Y != 12 {
		t.Fatalf("ColorPicker bounds = %+v, want X=12 Y=12 Width=320", cpBounds)
	}
	cfBounds := mustBounds(t, h, "root/cf")
	if cfBounds.Width != 210 || cfBounds.X != 10 {
		t.Fatalf("ColorField bounds = %+v, want X=10 Width=210", cfBounds)
	}

	if cpRef.ID() != "root/cp" {
		t.Fatalf("cpRef.ID() = %q, want %q", cpRef.ID(), "root/cp")
	}
	if cfRef.ID() != "root/cf" {
		t.Fatalf("cfRef.ID() = %q, want %q", cfRef.ID(), "root/cf")
	}

	cpNode := presentedNode(h, "root/cp")
	if cpNode.style.borderC != customBorder || cpNode.style.bg != customBg {
		t.Fatalf("ColorPicker style = border:%v bg:%v, want border:%v bg:%v",
			cpNode.style.borderC, cpNode.style.bg, customBorder, customBg)
	}
	cfNode := presentedNode(h, "root/cf")
	if cfNode.style.borderC != customBorder {
		t.Fatalf("ColorField border = %v, want %v", cfNode.style.borderC, customBorder)
	}

	// Verify Ref.Focus works on ColorField.
	h.Run(func(a *App) {
		w := h.w
		cfRef.Focus(&Cx{w: w, view: v})
	})
	if h.Focused() != "root/cf" {
		t.Fatalf("focused = %q, want %q", h.Focused(), "root/cf")
	}

	// Verify HoverStyle applies to both ColorPicker and ColorField.
	h.MoveAt(cpBounds.X+2, cpBounds.Y+2)
	var scale float32
	h.do(func() { scale = h.w.presented.scale })
	wantCPBorder := toSceneColor(hoverBorder, 1)
	foundCPHover := false
	for _, q := range quadsIn(h, "root/cp") {
		if q.Bounds == (scene.Rect{X: cpBounds.X * scale, Y: cpBounds.Y * scale, W: cpBounds.Width * scale, H: cpBounds.Height * scale}) &&
			q.BorderWidth > 0 && q.BorderColor == wantCPBorder {
			foundCPHover = true
			break
		}
	}
	if !foundCPHover {
		t.Fatalf("ColorPicker HoverStyle border color %v not emitted on hover", hoverBorder)
	}

	h.MoveAt(cfBounds.X+cfBounds.Width/2, cfBounds.Y+cfBounds.Height/2)
	wantCFBg := toSceneColor(hoverBg, 1)
	foundCFHover := false
	for _, q := range quadsIn(h, "root/cf") {
		if q.Bounds == (scene.Rect{X: cfBounds.X * scale, Y: cfBounds.Y * scale, W: cfBounds.Width * scale, H: cfBounds.Height * scale}) &&
			q.Fill == wantCFBg {
			foundCFHover = true
			break
		}
	}
	if !foundCFHover {
		t.Fatalf("ColorField HoverStyle bg color %v not emitted on hover", hoverBg)
	}
}

func TestColorFieldInvalidAndFieldError(t *testing.T) {
	clean := ColorField("clean", RGB(0x112233))
	allocs := testing.AllocsPerRun(100, func() {
		clean.Invalid(false)
	})
	if allocs != 0 {
		t.Fatalf("ColorField().Invalid(false) allocs = %v, want 0", allocs)
	}
	if clean.sem != nil {
		t.Fatal("ColorField().Invalid(false) unexpectedly allocated semAttrs")
	}
	clean.Invalid(true)
	if !clean.isInvalid() {
		t.Fatal("ColorField().Invalid(true) did not record invalid state")
	}
	clean.Invalid(false)
	if clean.isInvalid() {
		t.Fatal("ColorField().Invalid(false) did not clear invalid state")
	}

	col := RGB(0x336699)
	customBorder := RGB(0x112299)
	invalidFlag := true
	fieldErr := "Invalid color"

	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(8).Padding(8).Width(420).Height(420).Child(
			ColorField("cf-standalone", col).Label("Standalone").Invalid(invalidFlag),
			ColorField("cf-compact", col).Label("Compact").Compact(true).Invalid(invalidFlag),
			ColorField("cf-override", col).Label("Override").Invalid(true).BorderColor(customBorder),
			Field("Accent", ColorField("cf-field-err", col).Invalid(false)).Error(fieldErr),
			Field("Border", ColorField("cf-field-ctrl", col).Invalid(invalidFlag)),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 460, Height: 460, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	var th *Theme
	h.do(func() { th = h.w.app.theme })
	dangerSC := toSceneColor(th.Danger, 1)
	accentSC := toSceneColor(th.Accent, 1)
	borderSC := toSceneColor(th.Border, 1)
	customSC := toSceneColor(customBorder, 1)

	assertNodeBorderQuad := func(id string, want, forbid scene.Color) {
		t.Helper()
		var nBounds Rect
		var scale float32
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n == nil {
				t.Fatalf("missing node %q", id)
			}
			nBounds = n.bounds
			scale = h.w.presented.scale
		})
		wantRect := scene.Rect{
			X: nBounds.X * scale, Y: nBounds.Y * scale,
			W: nBounds.Width * scale, H: nBounds.Height * scale,
		}
		foundWant := false
		for _, q := range quadsIn(h, id) {
			if q.Bounds != wantRect || q.BorderWidth == 0 {
				continue
			}
			if q.BorderColor == forbid {
				t.Fatalf("%s unexpectedly drew forbidden border color %+v (quad=%+v)", id, forbid, q)
			}
			if q.BorderColor == want {
				foundWant = true
			}
		}
		if !foundWant {
			t.Fatalf("%s did not draw expected border quad %+v at %+v", id, want, wantRect)
		}
	}

	captureAX := func() *platform.AXNode {
		var p axWindow
		h.do(func() {
			w := h.w
			w.plat, w.surface = &p, &countingSurface{}
			defer func() { w.plat, w.surface, w.needsFrame = nil, nil, false }()
			w.invalidate(v)
			w.produceFrame(true)
		})
		return p.trees[0]
	}

	axRoot := captureAX()
	for _, id := range []string{"root/cf-standalone", "root/cf-compact", "root/cf-override", "root/cf-field-err", "root/cf-field-ctrl"} {
		sn := h.Find(id)
		if sn == nil || !sn.Invalid {
			t.Fatalf("%s semantic Invalid = %v, want true (%+v)", id, sn != nil && sn.Invalid, sn)
		}
		ax := findAX(axRoot, id)
		if ax == nil || !ax.Invalid {
			t.Fatalf("%s AX Invalid = %v, want true (%+v)", id, ax != nil && ax.Invalid, ax)
		}
	}
	if sn := h.Find("root/cf-field-err"); sn == nil || sn.Description != "Invalid color" {
		t.Fatalf("cf-field-err Description = %+v, want %q", sn, "Invalid color")
	}

	for _, id := range []string{"root/cf-standalone", "root/cf-compact", "root/cf-field-err", "root/cf-field-ctrl"} {
		assertNodeBorderQuad(id, dangerSC, accentSC)
		h.Focus(id)
		assertNodeBorderQuad(id, dangerSC, accentSC)
	}
	assertNodeBorderQuad("root/cf-override", customSC, dangerSC)

	// Clearing Field.Error and invalidFlag restores normal borders and clears semantic Invalid.
	h.Focus("")
	update(h, v, func() {
		invalidFlag = false
		fieldErr = ""
	})
	axRoot = captureAX()
	for _, id := range []string{"root/cf-standalone", "root/cf-compact", "root/cf-field-err", "root/cf-field-ctrl"} {
		sn := h.Find(id)
		if sn == nil || sn.Invalid {
			t.Fatalf("after clear: %s semantic Invalid = %v, want false (%+v)", id, sn != nil && sn.Invalid, sn)
		}
		ax := findAX(axRoot, id)
		if ax == nil || ax.Invalid {
			t.Fatalf("after clear: %s AX Invalid = %v, want false", id, ax != nil && ax.Invalid)
		}
		assertNodeBorderQuad(id, borderSC, dangerSC)
	}
}
