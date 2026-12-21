package ui

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestToolbarGPUPixels(t *testing.T) {
	toRGB := func(c Color) [3]uint8 {
		return [3]uint8{quantize8(c.R), quantize8(c.G), quantize8(c.B)}
	}
	rgbColor := func(c [3]uint8) Color {
		return Color{R: float32(c[0]) / 255, G: float32(c[1]) / 255, B: float32(c[2]) / 255, A: 1}
	}
	blendOver := func(fg, bg Color) [3]uint8 {
		return toRGB(blendColorOver(fg, bg))
	}
	maxDiff := func(a, b [3]uint8) int {
		best := 0
		for i := range 3 {
			d := int(a[i]) - int(b[i])
			if d < 0 {
				d = -d
			}
			if d > best {
				best = d
			}
		}
		return best
	}
	closeRGB := func(a, b [3]uint8, tol int) bool {
		return maxDiff(a, b) <= tol
	}

	const scale = 2.0
	for _, tc := range []struct {
		name     string
		theme    *Theme
		darkMode bool
	}{
		{"light", LightTheme(), false},
		{"dark", DarkTheme(), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.theme
			copyChecked := false
			exportCount := 0

			makeBar := func(id string, dir LayoutDirection) *ToolbarElement {
				return Toolbar(id).Label(id).LayoutDirection(dir).Child(
					Button("new", "New").Icon(IconPlus).OnClick(func(*Cx) {}),
					Button("bold", "Bold").Checked(true).OnToggle(func(*Cx, bool) {}),
					Divider(),
					Button("save", "Save").Primary().OnClick(func(*Cx) {}),
					Button("dis", "Locked").Disabled(true),
				)
			}
			makeMirrorBar := func(id string, dir LayoutDirection) *ToolbarElement {
				return Toolbar(id).Label(id).Width(280).LayoutDirection(dir).Child(
					Button("alpha", "Alpha").Icon(IconPlus).OnClick(func(*Cx) {}),
					Divider(),
					Button("beta", "Beta").OnClick(func(*Cx) {}),
				)
			}
			makeNarrowBar := func(id string, dir LayoutDirection) *ToolbarElement {
				return Toolbar(id).Label(id).LayoutDirection(dir).Child(
					ToolbarItem(Button("pin", "Pin").Icon(IconPlus).OnClick(func(*Cx) {})).Pin(),
					Button("cut", "Cut").OnClick(func(*Cx) {}),
					Divider(),
					Button("copy", "Copy").Checked(copyChecked).OnToggle(func(_ *Cx, on bool) { copyChecked = on }),
					Button("export", "Export").OnClick(func(*Cx) { exportCount++ }),
				)
			}

			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(10).Padding(12).SizeFull().Background(th.Background).Child(
					Div().ID("top").Row().Gap(10).AlignItems(Center).Child(
						Button("form-btn", "Form").OnClick(func(*Cx) {}),
						Button("subtle-btn", "Subtle").Subtle().OnClick(func(*Cx) {}),
					),
					makeBar("tb-ltr", LayoutDirectionLeftToRight),
					Div().Row().Gap(16).AlignItems(Start).Child(
						Toolbar("tb-vert").Vertical().Label("Tools").Width(96).Background(th.Background).Child(
							Button("pen", "Pen").Icon(IconEdit).OnClick(func(*Cx) {}),
							Divider(),
							Button("erase", "Erase").OnClick(func(*Cx) {}),
						),
						Div().Column().Gap(8).Child(
							makeMirrorBar("mirror-ltr", LayoutDirectionLeftToRight),
							makeMirrorBar("mirror-rtl", LayoutDirectionRightToLeft),
							Div().ID("narrow-ltr-host").Width(112).Child(
								makeNarrowBar("tb-narrow-ltr", LayoutDirectionLeftToRight),
							),
							Div().ID("narrow-rtl-host").Width(112).LayoutDirection(LayoutDirectionRightToLeft).Child(
								makeNarrowBar("tb-narrow-rtl", LayoutDirectionRightToLeft),
							),
						),
					),
				)
			})

			h := NewHeadless(v, HeadlessOptions{Width: 560, Height: 440, Scale: scale, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			if tc.darkMode {
				h.Run(func(a *App) { a.SetTheme(th) })
				h.Advance(time.Second)
			}
			noErrors(t, h)

			snap := func() (func(px, py int) [3]uint8, func(lx, ly float32) [3]uint8) {
				t.Helper()
				img, err := h.Screenshot()
				if errors.Is(err, ErrNoRenderer) {
					t.Skip(err)
				}
				if err != nil {
					t.Fatal(err)
				}
				atPhys := func(px, py int) [3]uint8 {
					c := img.RGBAAt(px, py)
					return [3]uint8{c.R, c.G, c.B}
				}
				return atPhys, func(lx, ly float32) [3]uint8 {
					return atPhys(int(math.Round(float64(lx)*scale)), int(math.Round(float64(ly)*scale)))
				}
			}

			scanBox := func(atPhys func(int, int) [3]uint8, b Rect, ref [3]uint8, minDiff int) (hits, peak int, bestRGB [3]uint8) {
				x0 := int(math.Floor(float64(b.X) * scale))
				y0 := int(math.Floor(float64(b.Y) * scale))
				x1 := int(math.Ceil(float64(b.X+b.Width) * scale))
				y1 := int(math.Ceil(float64(b.Y+b.Height) * scale))
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						px := atPhys(x, y)
						d := maxDiff(px, ref)
						if d > peak {
							peak = d
							bestRGB = px
						}
						if d >= minDiff {
							hits++
						}
					}
				}
				return hits, peak, bestRGB
			}

			halfInk := func(atPhys func(int, int) [3]uint8, b Rect, ref [3]uint8) (left, right int) {
				x0 := int(math.Floor(float64(b.X) * scale))
				y0 := int(math.Floor(float64(b.Y) * scale))
				x1 := int(math.Ceil(float64(b.X+b.Width) * scale))
				y1 := int(math.Ceil(float64(b.Y+b.Height) * scale))
				midX := (x0 + x1) / 2
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						if maxDiff(atPhys(x, y), ref) >= 20 {
							if x < midX {
								left++
							} else {
								right++
							}
						}
					}
				}
				return left, right
			}

			bgWant := toRGB(th.Background)
			surfWant := toRGB(th.Surface)
			borderWant := blendOver(th.Border, th.Background)
			selWant := blendOver(th.Selection, th.Background)
			hoverWant := blendOver(th.SurfaceHover, th.Background)
			accentWant := toRGB(th.AccentFill)

			atPhys, atLog := snap()

			// 1. Subtle vs standard button, Checked, Primary, Disabled, and text contrast.
			formBtn := presentedNode(h, "root/top/form-btn")
			subtleBtn := presentedNode(h, "root/top/subtle-btn")
			newBtn := presentedNode(h, "root/tb-ltr/new")
			boldBtn := presentedNode(h, "root/tb-ltr/bold")
			saveBtn := presentedNode(h, "root/tb-ltr/save")
			disBtn := presentedNode(h, "root/tb-ltr/dis")

			formPad := atLog(formBtn.bounds.X+4, formBtn.bounds.Y+formBtn.bounds.Height/2)
			if !closeRGB(formPad, surfWant, 3) {
				t.Errorf("standard form button interior = %v, want Surface %v", formPad, surfWant)
			}
			for _, pair := range []struct {
				name string
				n    *node
			}{
				{"standalone subtle", subtleBtn},
				{"toolbar new", newBtn},
			} {
				interior := atLog(pair.n.bounds.X+3, pair.n.bounds.Y+pair.n.bounds.Height/2)
				if !closeRGB(interior, bgWant, 3) {
					t.Errorf("%s idle interior = %v, want Background %v (borderless transparent)", pair.name, interior, bgWant)
				}
				topEdge := atLog(pair.n.bounds.X+pair.n.bounds.Width/2, pair.n.bounds.Y+0.5)
				if !closeRGB(topEdge, bgWant, 3) {
					t.Errorf("%s top edge = %v, want Background %v (no border)", pair.name, topEdge, bgWant)
				}
			}

			newText := newBtn.children[len(newBtn.children)-1]
			newHits, newPeak, newInkRGB := scanBox(atPhys, newText.bounds, bgWant, 25)
			if newHits < 20 {
				t.Errorf("toolbar subtle button text rendered only %d ink pixels (want >= 20)", newHits)
			}
			if ratio := contrastRatio(rgbColor(newInkRGB), rgbColor(bgWant)); ratio < 4.5 {
				t.Errorf("toolbar subtle button text WCAG contrast = %.2f < 4.5 (ink=%v bg=%v)", ratio, newInkRGB, bgWant)
			}

			boldInterior := atLog(boldBtn.bounds.X+3, boldBtn.bounds.Y+boldBtn.bounds.Height/2)
			if !closeRGB(boldInterior, selWant, 4) {
				t.Errorf("checked toolbar button interior = %v, want blended Selection %v", boldInterior, selWant)
			}
			boldText := boldBtn.children[0]
			boldHits, _, boldInkRGB := scanBox(atPhys, boldText.bounds, selWant, 25)
			if boldHits < 20 {
				t.Errorf("checked toolbar button text rendered only %d ink pixels", boldHits)
			}
			if ratio := contrastRatio(rgbColor(boldInkRGB), rgbColor(selWant)); ratio < 4.5 {
				t.Errorf("checked toolbar button text WCAG contrast = %.2f < 4.5 (ink=%v sel=%v)", ratio, boldInkRGB, selWant)
			}

			saveInterior := atLog(saveBtn.bounds.X+4, saveBtn.bounds.Y+saveBtn.bounds.Height/2)
			if !closeRGB(saveInterior, accentWant, 3) {
				t.Errorf("primary toolbar button interior = %v, want Accent %v", saveInterior, accentWant)
			}
			saveHits, _, saveInkRGB := scanBox(atPhys, saveBtn.children[0].bounds, accentWant, 25)
			if saveHits < 20 || maxDiff(saveInkRGB, toRGB(th.AccentText)) > 35 {
				t.Errorf("primary toolbar button text hits=%d rgb=%v, want >=20 near %v", saveHits, saveInkRGB, toRGB(th.AccentText))
			}

			_, disPeak, _ := scanBox(atPhys, disBtn.children[0].bounds, bgWant, 10)
			if disPeak == 0 || disPeak > int(float64(newPeak)*0.72) {
				t.Errorf("disabled button contrast peak = %d, want <= 0.72 * enabled peak %d", disPeak, newPeak)
			}

			// Hover state transitions Subtle button background to SurfaceHover and reverts on leave.
			must(t, h.Hover("root/tb-ltr/new"))
			h.Advance(time.Second)
			_, atLogHover := snap()
			hoverGot := atLogHover(newBtn.bounds.X+3, newBtn.bounds.Y+newBtn.bounds.Height/2)
			if !closeRGB(hoverGot, hoverWant, 4) {
				t.Errorf("hovered toolbar button interior = %v, want blended SurfaceHover %v", hoverGot, hoverWant)
			}
			h.do(func() { h.w.pointer(platform.PointerEvent{Phase: platform.PointerMove, X: 1, Y: 1}) })
			h.Focus("root/tb-ltr/new")
			h.Advance(time.Second)
			atPhysFocus, atLogFocus := snap()
			unhoveredGot := atLogFocus(newBtn.bounds.X+3, newBtn.bounds.Y+newBtn.bounds.Height/2)
			if !closeRGB(unhoveredGot, bgWant, 3) {
				t.Errorf("unhovered toolbar button interior = %v, want Background %v", unhoveredGot, bgWant)
			}
			focusWant := blendOver(th.Focus, th.Background)
			ringHits := 0
			fx0 := int(math.Floor(float64(newBtn.bounds.X-3) * scale))
			fx1 := int(math.Ceil(float64(newBtn.bounds.X+newBtn.bounds.Width+3) * scale))
			fy0 := max(0, int(math.Floor(float64(newBtn.bounds.Y-3)*scale)))
			fy1 := int(math.Ceil(float64(newBtn.bounds.Y) * scale))
			for y := fy0; y < fy1; y++ {
				for x := max(0, fx0); x < fx1; x++ {
					px := atPhysFocus(x, y)
					if maxDiff(px, bgWant) >= 18 && maxDiff(px, focusWant) <= 35 {
						ringHits++
					}
				}
			}
			if ringHits < 25 {
				t.Errorf("focused toolbar button ring hits = %d, want >= 25 (focusWant=%v)", ringHits, focusWant)
			}

			// 2. Vertical toolbar & horizontal Divider vs horizontal toolbar vertical Divider.
			tbLTR := presentedNode(h, "root/tb-ltr")
			hDiv := tbLTR.children[2]
			if hDiv.bounds.Width != 1 || hDiv.bounds.Height < 20 {
				t.Fatalf("horizontal toolbar divider bounds = %+v, want 1x>=20", hDiv.bounds)
			}
			hDivGot := atLog(hDiv.bounds.X+0.5, hDiv.bounds.Y+hDiv.bounds.Height/2)
			if !closeRGB(hDivGot, borderWant, 4) {
				t.Errorf("horizontal toolbar vertical divider pixel = %v, want %v", hDivGot, borderWant)
			}

			tbVert := presentedNode(h, "root/tb-vert")
			vPen, vDiv, vErase := tbVert.children[0], tbVert.children[1], tbVert.children[2]
			if vPen.bounds.Y+vPen.bounds.Height >= vDiv.bounds.Y || vDiv.bounds.Y+vDiv.bounds.Height >= vErase.bounds.Y {
				t.Fatalf("vertical toolbar child order wrong: pen=%v div=%v erase=%v", vPen.bounds, vDiv.bounds, vErase.bounds)
			}
			if vDiv.bounds.Height != 1 || vDiv.bounds.Width < 80 {
				t.Fatalf("vertical toolbar divider bounds = %+v, want >=80x1", vDiv.bounds)
			}
			for _, frac := range []float32{0.15, 0.5, 0.85} {
				px := atLog(vDiv.bounds.X+vDiv.bounds.Width*frac, vDiv.bounds.Y+0.5)
				if !closeRGB(px, borderWant, 4) {
					t.Errorf("vertical toolbar horizontal divider at frac=%.2f = %v, want %v", frac, px, borderWant)
				}
			}
			aboveDiv := atLog(vDiv.bounds.X+vDiv.bounds.Width/2, vDiv.bounds.Y-2)
			belowDiv := atLog(vDiv.bounds.X+vDiv.bounds.Width/2, vDiv.bounds.Y+2.5)
			if !closeRGB(aboveDiv, bgWant, 3) || !closeRGB(belowDiv, bgWant, 3) {
				t.Errorf("vertical toolbar divider neighbors = (%v, %v), want Background %v", aboveDiv, belowDiv, bgWant)
			}

			// 3. LTR / RTL mirror geometry & pixel ink distribution.
			mLTR := presentedNode(h, "root/mirror-ltr")
			mRTL := presentedNode(h, "root/mirror-rtl")
			ltrAlpha, ltrDiv, ltrBeta := mLTR.children[0], mLTR.children[1], mLTR.children[2]
			rtlAlpha, rtlDiv, rtlBeta := mRTL.children[0], mRTL.children[1], mRTL.children[2]
			if ltrAlpha.bounds.X >= ltrDiv.bounds.X || ltrDiv.bounds.X >= ltrBeta.bounds.X {
				t.Fatalf("LTR mirror bar order wrong: alpha=%v div=%v beta=%v", ltrAlpha.bounds, ltrDiv.bounds, ltrBeta.bounds)
			}
			if rtlBeta.bounds.X >= rtlDiv.bounds.X || rtlDiv.bounds.X >= rtlAlpha.bounds.X {
				t.Fatalf("RTL mirror bar order wrong: beta=%v div=%v alpha=%v", rtlBeta.bounds, rtlDiv.bounds, rtlAlpha.bounds)
			}
			// Icon+text button Alpha: icon flips from left side (LTR) to right side (RTL).
			if ltrAlpha.children[0].bounds.X >= ltrAlpha.children[1].bounds.X {
				t.Fatalf("LTR alpha icon %v should sit left of text %v", ltrAlpha.children[0].bounds, ltrAlpha.children[1].bounds)
			}
			if rtlAlpha.children[0].bounds.X <= rtlAlpha.children[1].bounds.X {
				t.Fatalf("RTL alpha icon %v should sit right of text %v", rtlAlpha.children[0].bounds, rtlAlpha.children[1].bounds)
			}
			ltrIconHits, _, _ := scanBox(atPhys, ltrAlpha.children[0].bounds, bgWant, 20)
			rtlIconHits, _, _ := scanBox(atPhys, rtlAlpha.children[0].bounds, bgWant, 20)
			if ltrIconHits < 15 || rtlIconHits < 15 {
				t.Errorf("mirrored button icon pixels ltr=%d rtl=%d (want >= 15)", ltrIconHits, rtlIconHits)
			}
			// Whole bar pixel ink distribution flips across the horizontal midpoint.
			ltrBarL, ltrBarR := halfInk(atPhys, mLTR.bounds, bgWant)
			rtlBarL, rtlBarR := halfInk(atPhys, mRTL.bounds, bgWant)
			if ltrBarL == 0 || ltrBarL <= ltrBarR*2 {
				t.Errorf("LTR mirror bar ink left=%d right=%d, want left > right*2", ltrBarL, ltrBarR)
			}
			if rtlBarR == 0 || rtlBarR <= rtlBarL*2 {
				t.Errorf("RTL mirror bar ink left=%d right=%d, want right > left*2", rtlBarL, rtlBarR)
			}
			// Narrow RTL overflow button sits at physical left edge while LTR overflow sits at physical right edge.
			nLTRPin := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/pin")
			nLTROv := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/overflow")
			nRTLPin := presentedNode(h, "root/narrow-rtl-host/tb-narrow-rtl/pin")
			nRTLOv := presentedNode(h, "root/narrow-rtl-host/tb-narrow-rtl/overflow")
			if nLTROv == nil || nRTLOv == nil || nLTRPin == nil || nRTLPin == nil {
				t.Fatalf("missing narrow toolbar nodes: ltr(%v,%v) rtl(%v,%v)", nLTRPin, nLTROv, nRTLPin, nRTLOv)
			}
			if nLTROv.bounds.X <= nLTRPin.bounds.X {
				t.Fatalf("LTR narrow overflow %v should sit right of pin %v", nLTROv.bounds, nLTRPin.bounds)
			}
			if nRTLOv.bounds.X >= nRTLPin.bounds.X {
				t.Fatalf("RTL narrow overflow %v should sit left of pin %v", nRTLOv.bounds, nRTLPin.bounds)
			}
			ltrOvHits, _, _ := scanBox(atPhys, nLTROv.bounds, bgWant, 20)
			rtlOvHits, _, _ := scanBox(atPhys, nRTLOv.bounds, bgWant, 20)
			if ltrOvHits < 10 || rtlOvHits < 10 {
				t.Errorf("overflow button IconMore ink hits ltr=%d rtl=%d, want >= 10", ltrOvHits, rtlOvHits)
			}
			// Hover overflow button to verify subtle hover fill.
			must(t, h.Hover("root/narrow-ltr-host/tb-narrow-ltr/overflow"))
			h.Advance(time.Second)
			_, atLogOvHover := snap()
			ovHoverGot := atLogOvHover(nLTROv.bounds.X+3, nLTROv.bounds.Y+3)
			if !closeRGB(ovHoverGot, hoverWant, 4) {
				t.Errorf("hovered overflow button corner = %v, want SurfaceHover %v", ovHoverGot, hoverWant)
			}

			// 4. Open overflow menu and verify popup card surface, border, shadow, item ink, separator, and toggle check mark.
			closedPhys, _ := snap()
			must(t, h.Click("root/narrow-ltr-host/tb-narrow-ltr/overflow"))
			h.Advance(time.Second)
			noErrors(t, h)
			openPhys, atLogOpen := snap()

			menuNode := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/overflow/menu")
			cutItem := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/overflow/menu/cut")
			copyItem := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/overflow/menu/copy")
			exportItem := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/overflow/menu/export")
			if menuNode == nil || cutItem == nil || copyItem == nil || exportItem == nil {
				t.Fatalf("overflow menu items missing: menu=%v cut=%v copy=%v export=%v", menuNode, cutItem, copyItem, exportItem)
			}
			checkBoxFor := func(item *node) Rect {
				return Rect{
					X: item.bounds.X + 8, Y: item.bounds.Y + 4,
					Width: 18, Height: item.bounds.Height - 8,
				}
			}
			uncheckedRect := checkBoxFor(copyItem)
			uncheckedHits, _, _ := scanBox(openPhys, uncheckedRect, surfWant, 25)
			if uncheckedHits >= 4 {
				t.Errorf("unchecked overflow menu item rendered unexpected %d check-mark pixels in %v", uncheckedHits, uncheckedRect)
			}
			menuPad := atLogOpen(menuNode.bounds.X+menuNode.bounds.Width-10, menuNode.bounds.Y+2.5)
			if !closeRGB(menuPad, surfWant, 4) {
				t.Errorf("overflow menu padding = %v, want Surface %v", menuPad, surfWant)
			}
			edgeHits, _, _ := scanBox(openPhys, Rect{
				X: menuNode.bounds.X + menuNode.bounds.Width/2 - 12, Y: menuNode.bounds.Y,
				Width: 24, Height: 1.5,
			}, surfWant, 6)
			if edgeHits < 10 {
				t.Errorf("overflow menu top border barely visible: hits=%d", edgeHits)
			}
			if !tc.darkMode {
				shadowHits := 0
				sx0 := int(math.Floor(float64(menuNode.bounds.X+12) * scale))
				sx1 := int(math.Ceil(float64(menuNode.bounds.X+menuNode.bounds.Width-12) * scale))
				sy0 := int(math.Floor(float64(menuNode.bounds.Y+menuNode.bounds.Height+1.5) * scale))
				sy1 := int(math.Ceil(float64(menuNode.bounds.Y+menuNode.bounds.Height+5) * scale))
				for y := sy0; y < sy1; y++ {
					for x := sx0; x < sx1; x++ {
						if maxDiff(openPhys(x, y), closedPhys(x, y)) >= 4 {
							shadowHits++
						}
					}
				}
				if shadowHits < 15 {
					t.Errorf("light theme overflow menu shadow diff hits=%d, want >= 15", shadowHits)
				}
			}
			for _, mi := range []struct {
				name string
				n    *node
			}{
				{"cut", cutItem},
				{"copy", copyItem},
				{"export", exportItem},
			} {
				hits, _, _ := scanBox(openPhys, mi.n.bounds, surfWant, 25)
				if hits < 15 {
					t.Errorf("overflow menu item %q rendered only %d ink pixels", mi.name, hits)
				}
			}
			// Projected Divider became a MenuSeparator between cut and copy.
			sepBand := Rect{
				X: cutItem.bounds.X + 8, Y: cutItem.bounds.Y + cutItem.bounds.Height,
				Width: cutItem.bounds.Width - 16, Height: copyItem.bounds.Y - (cutItem.bounds.Y + cutItem.bounds.Height),
			}
			sepHits, _, _ := scanBox(openPhys, sepBand, surfWant, 6)
			if sepHits < 30 {
				t.Errorf("overflow menu separator rendered only %d pixels in %v", sepHits, sepBand)
			}

			// Toggle hidden Copy item inside overflow menu, reopen menu, and verify check mark renders.
			must(t, h.Click("root/narrow-ltr-host/tb-narrow-ltr/overflow/menu/copy"))
			h.Advance(time.Second)
			if !copyChecked {
				t.Fatal("clicking overflow menu Copy item did not toggle copyChecked")
			}
			must(t, h.Click("root/narrow-ltr-host/tb-narrow-ltr/overflow"))
			h.Advance(time.Second)
			reopenPhys, _ := snap()
			copyReopen := presentedNode(h, "root/narrow-ltr-host/tb-narrow-ltr/overflow/menu/copy")
			checkBoxRect := checkBoxFor(copyReopen)
			checkHits, _, _ := scanBox(reopenPhys, checkBoxRect, surfWant, 25)
			if checkHits < 10 {
				t.Errorf("checked overflow menu item rendered only %d check-mark pixels in %v", checkHits, checkBoxRect)
			}
		})
	}
}
