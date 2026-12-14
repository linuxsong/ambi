package ui

import (
	"errors"
	"fmt"
	"math"
	"math/rand"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func assertFirstLineMidlineAligned(t *testing.T, ctrl *node, boxH, scale float32, expectBoxMargin, expectTextMargin bool) {
	t.Helper()
	if ctrl == nil || len(ctrl.children) < 2 {
		t.Fatalf("wrapped control %v missing indicator/text children", ctrl)
	}
	box, txt := ctrl.children[0], ctrl.children[1]
	if box.bounds.Height != boxH {
		t.Fatalf("%s indicator height = %g, want %g", ctrl.id, box.bounds.Height, boxH)
	}
	if txt.para == nil || len(txt.para.Lines) == 0 {
		t.Fatalf("%s text has no shaped lines", ctrl.id)
	}
	if got := box.style.margin[0] > 0; got != expectBoxMargin {
		t.Fatalf("%s box marginTop = %g (expect > 0: %v)", ctrl.id, box.style.margin[0], expectBoxMargin)
	}
	if got := txt.style.margin[0] > 0; got != expectTextMargin {
		t.Fatalf("%s text marginTop = %g (expect > 0: %v)", ctrl.id, txt.style.margin[0], expectTextMargin)
	}
	boxCenter := box.bounds.Y + box.bounds.Height/2
	line0 := txt.para.Lines[0]
	line0Center := txt.bounds.Y + (line0.Top()+line0.Height/2)/scale
	tol := 1.0/scale + 0.02
	if diff := math.Abs(float64(boxCenter - line0Center)); diff > float64(tol) {
		t.Fatalf("%s midline mismatch: boxCenter=%g line0Center=%g diff=%g tol=%g (box=%v txt=%v)",
			ctrl.id, boxCenter, line0Center, diff, tol, box.bounds, txt.bounds)
	}
}

func TestADR061Stage2StructSizesAndWrapClamp(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 {
		if got := unsafe.Sizeof(CheckboxElement{}); got != 592 {
			t.Fatalf("CheckboxElement size = %d, want 592", got)
		}
		// base(536) + value(8) + text(16) + content(16) = 576B with zero interior/tail padding,
		// so wrap(bool)+wrapLines(int32) requires one 8B slot -> 584B.
		if got := unsafe.Sizeof(RadioElement[int]{}); got != 584 {
			t.Fatalf("RadioElement[int] size = %d, want 584", got)
		}
	}
	if got := clampWrapLines(nil); got != 0 {
		t.Fatalf("clampWrapLines(nil) = %d, want 0", got)
	}
	if got := clampWrapLines([]int{0}); got != 0 {
		t.Fatalf("clampWrapLines([0]) = %d, want 0", got)
	}
	if got := clampWrapLines([]int{-5}); got != 0 {
		t.Fatalf("clampWrapLines([-5]) = %d, want 0", got)
	}
	if got := clampWrapLines([]int{3}); got != 3 {
		t.Fatalf("clampWrapLines([3]) = %d, want 3", got)
	}
	if got := clampWrapLines([]int{math.MaxInt32 + 10}); got != math.MaxInt32 {
		t.Fatalf("clampWrapLines(>MaxInt32) = %d, want %d", got, math.MaxInt32)
	}
}

func TestADR061Stage2CheckboxAndSwitchWrap(t *testing.T) {
	longLabel := "Automatically synchronize workspace preferences across connected devices when online"

	for _, scale := range []float32{1, 2} {
		t.Run(fmt.Sprintf("scale=%g", scale), func(t *testing.T) {
			invalid := true
			v := newView(func(*Cx) Element {
				return Div().ID("root").Column().Gap(8).Width(200).Child(
					// Default single-line controls stay truncated and centered.
					Checkbox("cb-default", true).Text(longLabel),
					Checkbox("sw-default", false).Switch().Text(longLabel),

					// Unbounded wrap, zero/negative wrap, and positive MaxLines.
					Checkbox("cb-wrap", true).Text(longLabel).Wrap().Invalid(invalid),
					Checkbox("cb-wrap0", false).Text(longLabel).Wrap(0),
					Checkbox("cb-wrapneg", false).Text(longLabel).Wrap(-3),
					Checkbox("cb-max2", false).Text(longLabel).Wrap(2),
					Checkbox("cb-reset-max", false).Text(longLabel).Wrap(2).Wrap(),
					Checkbox("cb-self-max1", false).Text(longLabel).MaxLines(1).Wrap(),
					Checkbox("cb-self-max1-zero", false).Text(longLabel).MaxLines(1).Wrap(0),
					Checkbox("sw-wrap", true).Switch().Text(longLabel).Wrap().Invalid(invalid),

					// Ancestor Truncate/MaxLines must not override Wrap().
					Div().Truncate().MaxLines(1).Child(
						Checkbox("cb-ancestor", false).Text(longLabel).Wrap(),
					),
					// Explicit AlignItems(Center) or Column() overrides default Start alignment without extra indicator margin.
					Checkbox("cb-center", false).Text(longLabel).FontSize(28).Wrap().AlignItems(Center),
					Checkbox("cb-col", false).Text(longLabel).FontSize(28).Wrap().Column(),

					// Large and small font sizes (plus explicit LineHeight).
					Checkbox("cb-large", true).Text(longLabel).FontSize(28).Wrap(),
					Checkbox("cb-lh", false).Text(longLabel).FontSize(22).LineHeight(1.6).Wrap(),
					Checkbox("sw-large", true).Switch().Text(longLabel).FontSize(26).Wrap(),
					Checkbox("cb-small", false).Text(longLabel).FontSize(8).Wrap(),
					Checkbox("sw-small", true).Switch().Text(longLabel).FontSize(8).Wrap(),

					// RTL large and small wrapped controls.
					Checkbox("cb-rtl-large", true).LayoutDirection(LayoutDirectionRightToLeft).
						Text(longLabel).FontSize(24).Wrap(),
					Checkbox("cb-rtl-small", false).LayoutDirection(LayoutDirectionRightToLeft).
						Text(longLabel).FontSize(8).Wrap(),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 1200, Scale: scale, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			cbDef := presentedNode(h, "root/cb-default")
			swDef := presentedNode(h, "root/sw-default")
			if cbDef.style.alignItems != Center || !cbDef.children[1].ts.truncate || len(cbDef.children[1].para.Lines) != 1 {
				t.Fatalf("default checkbox changed: align=%v truncate=%v lines=%d",
					cbDef.style.alignItems, cbDef.children[1].ts.truncate, len(cbDef.children[1].para.Lines))
			}
			if swDef.style.alignItems != Center || !swDef.children[1].ts.truncate || len(swDef.children[1].para.Lines) != 1 {
				t.Fatalf("default switch changed: align=%v truncate=%v lines=%d",
					swDef.style.alignItems, swDef.children[1].ts.truncate, len(swDef.children[1].para.Lines))
			}

			for _, id := range []string{"root/cb-wrap", "root/cb-wrap0", "root/cb-wrapneg", "root/cb-reset-max", "root/cb-self-max1", "root/cb-self-max1-zero", "root/cb-ancestor"} {
				n := presentedNode(h, id)
				txt := n.children[1]
				if n.style.alignItems != Start || txt.ts.truncate || txt.ts.maxLines != 0 ||
					len(txt.para.Lines) <= 2 || txt.para.Truncated || n.bounds.Height <= cbDef.bounds.Height {
					t.Fatalf("%s did not wrap unboundedly: align=%v trunc=%v maxLines=%d lines=%d truncated=%v h=%g",
						id, n.style.alignItems, txt.ts.truncate, txt.ts.maxLines, len(txt.para.Lines), txt.para.Truncated, n.bounds.Height)
				}
				if got := h.Find(id).Label; got != longLabel {
					t.Fatalf("%s semantic Label = %q, want full %q", id, got, longLabel)
				}
			}

			cbMax2 := presentedNode(h, "root/cb-max2")
			if txt := cbMax2.children[1]; txt.ts.truncate || txt.ts.maxLines != 2 || len(txt.para.Lines) != 2 || !txt.para.Truncated {
				t.Fatalf("cb-max2 lines=%d maxLines=%d trunc=%v shapedTrunc=%v",
					len(txt.para.Lines), txt.ts.maxLines, txt.ts.truncate, txt.para.Truncated)
			}
			if got := h.Find("root/cb-max2").Label; got != longLabel {
				t.Fatalf("cb-max2 semantic Label = %q, want full %q", got, longLabel)
			}

			var th *Theme
			h.do(func() { th = h.w.app.theme })
			if got := presentedNode(h, "root/cb-wrap").children[0].style.borderC; got != th.Danger {
				t.Fatalf("invalid wrapped checkbox border = %v, want %v", got, th.Danger)
			}
			if got := presentedNode(h, "root/sw-wrap").children[0].style.borderC; got != th.Danger {
				t.Fatalf("invalid wrapped switch border = %v, want %v", got, th.Danger)
			}

			if cbCenter := presentedNode(h, "root/cb-center"); cbCenter.style.alignItems != Center || cbCenter.children[0].style.margin[0] != 0 {
				t.Fatalf("explicit AlignItems(Center) got align=%v marginTop=%g", cbCenter.style.alignItems, cbCenter.children[0].style.margin[0])
			}
			if cbCol := presentedNode(h, "root/cb-col"); cbCol.style.direction != dirColumn || cbCol.children[0].style.margin[0] != 0 {
				t.Fatalf("explicit Column() got dir=%v marginTop=%g", cbCol.style.direction, cbCol.children[0].style.margin[0])
			}

			// Default / large font sizes offset the indicator box when lineHeight > boxH,
			// and small font sizes (or default 14pt Switch where lineHeight < 18) offset the text.
			assertFirstLineMidlineAligned(t, presentedNode(h, "root/cb-large"), 16, scale, true, false)
			assertFirstLineMidlineAligned(t, presentedNode(h, "root/cb-lh"), 16, scale, true, false)
			assertFirstLineMidlineAligned(t, presentedNode(h, "root/sw-large"), 18, scale, true, false)
			assertFirstLineMidlineAligned(t, presentedNode(h, "root/cb-small"), 16, scale, false, true)
			assertFirstLineMidlineAligned(t, presentedNode(h, "root/sw-small"), 18, scale, false, true)
			cbWrap := presentedNode(h, "root/cb-wrap")
			cbLineH := cbWrap.children[1].para.Lines[0].Height / scale
			assertFirstLineMidlineAligned(t, cbWrap, 16, scale, cbLineH > 16, cbLineH < 16)
			swWrap := presentedNode(h, "root/sw-wrap")
			swLineH := swWrap.children[1].para.Lines[0].Height / scale
			assertFirstLineMidlineAligned(t, swWrap, 18, scale, swLineH > 18, swLineH < 18)

			// Verify RTL horizontal mirroring alongside first-line alignment.
			for _, tc := range []struct {
				id      string
				boxTop  bool
				textTop bool
			}{
				{"root/cb-rtl-large", true, false},
				{"root/cb-rtl-small", false, true},
			} {
				n := presentedNode(h, tc.id)
				assertFirstLineMidlineAligned(t, n, 16, scale, tc.boxTop, tc.textTop)
				if n.children[0].bounds.X < n.children[1].bounds.X+n.children[1].bounds.Width-0.5 {
					t.Fatalf("%s RTL indicator not right of text: box=%v txt=%v",
						tc.id, n.children[0].bounds, n.children[1].bounds)
				}
			}
		})
	}
}

func TestADR061Stage2RadioWrapAndContentIgnore(t *testing.T) {
	longLabel := "Receive weekly release summaries and critical security bulletins via email"
	selected := 0
	withContent := true
	invalid := true

	v := newView(func(*Cx) Element {
		card := Radio("card", 3).Text(longLabel).Wrap(2)
		if withContent {
			card.Content(Row(Div().ID("dot-marker").Size(8).Background(blue), Text("Custom Card").ID("custom-text")).Gap(6).ID("custom-row"))
		}
		return Div().ID("root").Column().Width(190).Child(
			RadioGroup("rg", selected).Label("Notifications").Invalid(invalid).
				OnSelect(func(_ *Cx, val int) { selected = val }).
				Child(
					Radio("def", 0).Text(longLabel),
					Radio("wrap", 1).Text(longLabel).Wrap(),
					Radio("max2", 2).Text(longLabel).Wrap(2),
					Radio("self-max1", 7).Text(longLabel).MaxLines(1).Wrap(),
					Radio("self-max1-zero", 8).Text(longLabel).MaxLines(1).Wrap(0),
					card,
					Radio("large", 4).Text(longLabel).FontSize(26).Wrap(),
					Radio("small", 5).Text(longLabel).FontSize(8).Wrap(),
					Radio("rtl-small", 6).LayoutDirection(LayoutDirectionRightToLeft).Text(longLabel).FontSize(8).Wrap(),
				),
			Div().Truncate().MaxLines(1).Child(
				RadioGroup("rg-anc", 0).Label("Ancestor constrained").Child(
					Radio("wrap", 0).Text(longLabel).Wrap(),
				),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 240, Height: 1200, Scale: 2, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	def := presentedNode(h, "root/rg/def")
	if def.style.alignItems != Center || !def.children[1].ts.truncate || len(def.children[1].para.Lines) != 1 {
		t.Fatalf("default radio changed: align=%v trunc=%v lines=%d",
			def.style.alignItems, def.children[1].ts.truncate, len(def.children[1].para.Lines))
	}

	for _, id := range []string{"root/rg/wrap", "root/rg/self-max1", "root/rg/self-max1-zero", "root/rg-anc/wrap"} {
		wrap := presentedNode(h, id)
		if txt := wrap.children[1]; wrap.style.alignItems != Start || txt.ts.truncate || txt.ts.maxLines != 0 || len(txt.para.Lines) <= 2 || txt.para.Truncated {
			t.Fatalf("%s wrapped radio failed: align=%v trunc=%v maxLines=%d lines=%d shapedTrunc=%v",
				id, wrap.style.alignItems, txt.ts.truncate, txt.ts.maxLines, len(txt.para.Lines), txt.para.Truncated)
		}
	}
	wrap := presentedNode(h, "root/rg/wrap")
	max2 := presentedNode(h, "root/rg/max2")
	if txt := max2.children[1]; txt.ts.maxLines != 2 || len(txt.para.Lines) != 2 || !txt.para.Truncated {
		t.Fatalf("max2 radio failed: maxLines=%d lines=%d trunc=%v", txt.ts.maxLines, len(txt.para.Lines), txt.para.Truncated)
	}
	if got := h.Find("root/rg/max2").Label; got != longLabel {
		t.Fatalf("wrapped radio Label = %q, want full %q", got, longLabel)
	}

	var th *Theme
	h.do(func() { th = h.w.app.theme })
	if got := wrap.children[0].style.borderC; got != th.Danger {
		t.Fatalf("invalid wrapped radio border = %v, want %v", got, th.Danger)
	}

	assertFirstLineMidlineAligned(t, presentedNode(h, "root/rg/large"), 16, 2, true, false)
	assertFirstLineMidlineAligned(t, presentedNode(h, "root/rg/small"), 16, 2, false, true)
	rtlSmall := presentedNode(h, "root/rg/rtl-small")
	assertFirstLineMidlineAligned(t, rtlSmall, 16, 2, false, true)
	if rtlSmall.children[0].bounds.X < rtlSmall.children[1].bounds.X+rtlSmall.children[1].bounds.Width-0.5 {
		t.Fatalf("rtl-small radio indicator not right of text: dot=%v txt=%v",
			rtlSmall.children[0].bounds, rtlSmall.children[1].bounds)
	}

	// Radio.Content must ignore Wrap while preserving full semantic label.
	card := presentedNode(h, "root/rg/card")
	if len(card.children) != 1 || card.children[0].id != "root/rg/card/custom-row" || card.style.alignItems == Start {
		t.Fatalf("Content radio did not ignore Wrap: children=%d id=%q align=%v",
			len(card.children), card.children[0].id, card.style.alignItems)
	}
	if got := h.Find("root/rg/card").Label; got != longLabel {
		t.Fatalf("Content radio Label = %q, want full %q", got, longLabel)
	}

	// Clearing Content restores dot + wrapped text with MaxLines(2).
	update(h, v, func() { withContent = false })
	noErrors(t, h)
	card = presentedNode(h, "root/rg/card")
	if len(card.children) != 2 || card.style.alignItems != Start ||
		card.children[1].ts.maxLines != 2 || len(card.children[1].para.Lines) != 2 || !card.children[1].para.Truncated {
		t.Fatalf("clearing Content did not re-enable Wrap(2): children=%d align=%v", len(card.children), card.style.alignItems)
	}
}

// TestADR061Stage2WrapRenderedPixels is the screenshot regression of
// ADR-061 §8: the GPU picture shows one line for the default label, wrapped
// lines (at most two for Wrap(2)) otherwise, and each indicator placed on the
// first line as the single-line control places it on its only line. It skips
// without a GPU renderer (set AMBI_WGPU_LIB).
func TestADR061Stage2WrapRenderedPixels(t *testing.T) {
	const scale = 2.0
	th := LightTheme()
	// Lowercase letters without ascenders or descenders keep a blank gap
	// between the ink of consecutive lines.
	label := "maze curves over narrow sea zones as summer wears on"
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(12).Padding(12).Width(220).Background(th.Background).Child(
			Checkbox("single", true).Text(label),
			Checkbox("wrap", true).Text(label).Wrap(),
			Checkbox("max2", true).Text(label).Wrap(2),
			// Lines taller than the indicator need its top margin.
			Checkbox("large-single", true).Text(label).FontSize(24),
			Checkbox("large", true).Text(label).FontSize(24).Wrap(),
			Checkbox("switch-single", true).Switch().Text(label).FontSize(24),
			Checkbox("switch", true).Switch().Text(label).FontSize(24).Wrap(),
			RadioGroup("group-single", 0).Child(Radio("radio", 0).Text(label).FontSize(24)),
			RadioGroup("group", 0).Child(Radio("radio", 0).Text(label).FontSize(24).Wrap()),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 260, Height: 860, Scale: scale})
	defer h.Close()
	noErrors(t, h)
	img, err := h.Screenshot()
	if errors.Is(err, ErrNoRenderer) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	bg := th.Background
	bgRGB := [3]int{int(bg.R*255 + 0.5), int(bg.G*255 + 0.5), int(bg.B*255 + 0.5)}
	inked := func(x, y int) bool {
		c := img.RGBAAt(x, y)
		for i, v := range [3]int{int(c.R), int(c.G), int(c.B)} {
			if d := v - bgRGB[i]; d > 40 || d < -40 {
				return true
			}
		}
		return false
	}
	// bands returns the runs of physical rows inside b that have ink.
	bands := func(b Rect) [][2]int {
		x0, x1 := int(math.Floor(float64(b.X*scale))), int(math.Ceil(float64((b.X+b.Width)*scale)))
		y0, y1 := int(math.Floor(float64(b.Y*scale))), int(math.Ceil(float64((b.Y+b.Height)*scale)))
		var out [][2]int
		for y := y0; y < y1; y++ {
			row := false
			for x := x0; x < x1 && !row; x++ {
				row = inked(x, y)
			}
			switch {
			case row && len(out) > 0 && out[len(out)-1][1] == y:
				out[len(out)-1][1] = y + 1
			case row:
				out = append(out, [2]int{y, y + 1})
			}
		}
		return out
	}
	center := func(b [2]int) float64 { return float64(b[0]+b[1]) / 2 / scale }
	// offset measures the control's label lines and how far its indicator's
	// ink center lies from the ink center of the first line.
	offset := func(id string) (lines int, off float64) {
		t.Helper()
		ctrl := presentedNode(h, id)
		if ctrl == nil || len(ctrl.children) < 2 {
			t.Fatalf("%s: missing indicator and label", id)
		}
		box, text := bands(ctrl.children[0].bounds), bands(ctrl.children[1].bounds)
		if len(box) == 0 || len(text) == 0 {
			t.Fatalf("%s: indicator ink %v, label ink %v", id, box, text)
		}
		return len(text), center([2]int{box[0][0], box[len(box)-1][1]}) - center(text[0])
	}

	for _, tc := range []struct {
		id, single         string
		minLines, maxLines int
	}{
		{"root/wrap", "root/single", 3, 99},
		{"root/max2", "root/single", 2, 2},
		{"root/large", "root/large-single", 3, 99},
		{"root/switch", "root/switch-single", 3, 99},
		{"root/group/radio", "root/group-single/radio", 3, 99},
	} {
		lines, off := offset(tc.id)
		singleLines, want := offset(tc.single)
		if singleLines != 1 {
			t.Fatalf("%s: default label drew %d lines, want 1", tc.single, singleLines)
		}
		if lines < tc.minLines || lines > tc.maxLines {
			t.Fatalf("%s: label drew %d lines, want %d..%d", tc.id, lines, tc.minLines, tc.maxLines)
		}
		if math.Abs(off-want) > 1 {
			t.Fatalf("%s: indicator is %.2f px from the first line's center, single line %.2f", tc.id, off, want)
		}
	}
}

func TestADR061Stage2TabsDeleteAndFocusRecovery(t *testing.T) {
	t.Run("first, middle and last close with the recommended neighbor rule", func(t *testing.T) {
		for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
			t.Run(fmt.Sprintf("rtl=%v", dir == LayoutDirectionRightToLeft), func(t *testing.T) {
				tabs := []string{"a", "b", "c", "d"}
				selected := "b"
				var closed, selects []string
				v := newView(func(*Cx) Element {
					bar := Tabs("tabs", selected).Width(240).
						OnSelect(func(_ *Cx, key string) { selects = append(selects, key); selected = key }).
						OnClose(func(_ *Cx, key string) {
							closed = append(closed, key)
							idx := slices.Index(tabs, key)
							tabs = slices.Delete(tabs, idx, idx+1)
							if key == selected {
								// The tab that followed it, else the one before it.
								selected = ""
								if len(tabs) > 0 {
									selected = tabs[min(idx, len(tabs)-1)]
								}
							}
						})
					for _, k := range tabs {
						bar.Tab(k, "Tab "+strings.ToUpper(k)+" title")
					}
					return Div().ID("root").Column().Child(
						Button("before", "Before"),
						bar,
						Button("after", "After"),
					)
				})
				h := NewHeadless(v, HeadlessOptions{
					Width: 360, Height: 200, LayoutDirection: dir, verifyIncremental: true,
				})
				defer h.Close()
				check := func(step string, wantClosed []string, wantSelected, wantFocus string) {
					t.Helper()
					if !slices.Equal(closed, wantClosed) || selected != wantSelected || h.Focused() != wantFocus {
						t.Fatalf("%s: closed=%v selected=%q focus=%q, want %v %q %q",
							step, closed, selected, h.Focused(), wantClosed, wantSelected, wantFocus)
					}
					if wantSelected != "" && !h.Find("root/tabs/"+wantSelected).Selected {
						t.Fatalf("%s: tab %q not marked Selected", step, wantSelected)
					}
					h.do(func() {
						if wantFocus != "" && !h.w.focusVisible {
							t.Fatalf("%s: keyboard close left focusVisible false", step)
						}
						if h.w.tabClose != (tabCloseRecord{}) {
							t.Fatalf("%s: close record not consumed: %+v", step, h.w.tabClose)
						}
					})
				}

				// A pointer click focuses the bar without the focus ring; Delete shows it.
				must(t, h.Click("root/tabs/b"))
				must(t, h.Press("delete"))
				check("middle", []string{"b"}, "c", "root/tabs")
				must(t, h.Press("home"))
				must(t, h.Press("delete"))
				check("first", []string{"b", "a"}, "c", "root/tabs")
				must(t, h.Press("end"))
				must(t, h.Press("delete"))
				check("last", []string{"b", "a", "d"}, "c", "root/tabs")
				if !slices.Equal(selects, []string{"a", "d"}) {
					t.Fatalf("OnSelect calls = %v, want only the Home and End presses", selects)
				}

				// Backspace closes on macOS only; closing the last tab leaves an
				// empty bar, so the focus moves to the next control.
				must(t, h.Press("backspace"))
				if runtime.GOOS == "darwin" {
					check("macOS Backspace", []string{"b", "a", "d", "c"}, "", "root/after")
				} else {
					check("Backspace elsewhere", []string{"b", "a", "d"}, "c", "root/tabs")
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("Tabs never selects by itself", func(t *testing.T) {
		for _, pointer := range []bool{false, true} {
			t.Run(fmt.Sprintf("pointer=%v", pointer), func(t *testing.T) {
				tabs := []string{"a", "b", "c"}
				selected := "b"
				var selects []string
				v := newView(func(*Cx) Element {
					bar := Tabs("tabs", selected).
						OnSelect(func(_ *Cx, key string) { selects = append(selects, key); selected = key }).
						OnClose(func(_ *Cx, key string) {
							tabs = slices.DeleteFunc(tabs, func(k string) bool { return k == key })
						})
					for _, k := range tabs {
						bar.Tab(k, k)
					}
					return Div().ID("root").Column().Child(bar, Button("after", "After"))
				})
				h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 120, verifyIncremental: true})
				defer h.Close()

				h.Focus("root/tabs")
				if pointer {
					must(t, h.Click("root/tabs/b/close"))
				} else {
					must(t, h.Press("delete"))
				}
				if len(selects) != 0 || selected != "b" || h.Focused() != "root/tabs" {
					t.Fatalf("close without app selection: selects=%v selected=%q focus=%q", selects, selected, h.Focused())
				}
				for _, k := range tabs {
					if h.Find("root/tabs/" + k).Selected {
						t.Fatalf("tab %q selected without OnSelect", k)
					}
				}
				// The bar stays usable: Delete has no selected tab to close and
				// Right selects the first tab.
				must(t, h.Press("delete"))
				must(t, h.Press("right"))
				if !slices.Equal(tabs, []string{"a", "c"}) || !slices.Equal(selects, []string{"a"}) {
					t.Fatalf("bar after close: tabs=%v selects=%v", tabs, selects)
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("empty or unmounted bar falls back after then before then clears", func(t *testing.T) {
		for _, unmount := range []bool{false, true} {
			t.Run(fmt.Sprintf("unmount=%v", unmount), func(t *testing.T) {
				tabs := []string{"only"}
				selected := "only"
				hasBefore, hasAfter, disableAfter := true, true, false
				v := newView(func(*Cx) Element {
					col := Div().ID("root").Column().Gap(4)
					if hasBefore {
						col.Child(Button("before", "Before"))
					}
					if !unmount || len(tabs) > 0 {
						bar := Tabs("tabs", selected).
							OnSelect(func(_ *Cx, key string) { selected = key }).
							OnClose(func(_ *Cx, key string) {
								tabs = slices.DeleteFunc(tabs, func(k string) bool { return k == key })
								if len(tabs) == 0 {
									selected = ""
								}
							})
						for _, k := range tabs {
							bar.Tab(k, "Only")
						}
						col.Child(bar)
					}
					if hasAfter {
						col.Child(Button("after", "After").Disabled(disableAfter))
					}
					return col
				})
				h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
				defer h.Close()

				// 1. Both before and after present -> moves focus to "after".
				h.Focus("root/tabs")
				must(t, h.Press("delete"))
				if h.Focused() != "root/after" {
					t.Fatalf("empty/unmount with after: focus=%q, want root/after", h.Focused())
				}
				h.do(func() {
					if !h.w.focusVisible {
						t.Fatal("recovered focus to after without focusVisible")
					}
				})

				// 2. After disabled -> skips after and moves to "before".
				update(h, v, func() {
					tabs, selected, disableAfter = []string{"only"}, "only", true
				})
				h.Focus("root/tabs")
				must(t, h.Press("delete"))
				if h.Focused() != "root/before" {
					t.Fatalf("empty/unmount with disabled after: focus=%q, want root/before", h.Focused())
				}

				// 3. No after button at all -> falls back to "before".
				update(h, v, func() {
					tabs, selected, hasAfter, disableAfter = []string{"only"}, "only", false, false
				})
				h.Focus("root/tabs")
				must(t, h.Press("delete"))
				if h.Focused() != "root/before" {
					t.Fatalf("empty/unmount without after: focus=%q, want root/before", h.Focused())
				}

				// 4. Neither before nor after -> safely clears focus without dangling ID.
				update(h, v, func() {
					tabs, selected, hasBefore = []string{"only"}, "only", false
				})
				h.Focus("root/tabs")
				must(t, h.Press("delete"))
				if h.Focused() != "" {
					t.Fatalf("empty/unmount alone: focus=%q, want \"\"", h.Focused())
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("intercepted close and guards never hijack input", func(t *testing.T) {
		tabs := []string{"pinned", "disabled", "open"}
		selected := "open"
		intercept := true
		query := "hello"
		barDisabled := false
		withClose := true
		var closes []string

		v := newView(func(*Cx) Element {
			bar := Tabs("tabs", selected).Disabled(barDisabled).
				OnSelect(func(_ *Cx, key string) { selected = key }).
				Add(
					Tab("pinned", "Pinned").Closable(false),
					Tab("disabled", "Disabled").Disabled(true),
					Tab("open", "Open"),
				)
			if !slices.Contains(tabs, "open") {
				bar = Tabs("tabs", selected).Disabled(barDisabled).
					OnSelect(func(_ *Cx, key string) { selected = key }).
					Add(Tab("pinned", "Pinned").Closable(false), Tab("disabled", "Disabled").Disabled(true))
			}
			if withClose {
				bar.OnClose(func(_ *Cx, key string) {
					closes = append(closes, key)
					if !intercept {
						tabs = slices.DeleteFunc(tabs, func(k string) bool { return k == key })
						selected = "pinned"
					}
				})
			}
			return Div().ID("root").Column().Gap(8).Child(
				bar,
				Div().ID("panel").Role(RoleTabPanel).Child(
					TextField("input", query).OnChange(func(_ *Cx, s string) { query = s }),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
		defer h.Close()

		// TextField focused in panel: Delete and Backspace edit text, never close tab.
		h.Focus("root/panel/input")
		must(t, h.Press("backspace"))
		must(t, h.Press("left"))
		must(t, h.Press("delete"))
		if query != "hel" || len(closes) != 0 {
			t.Fatalf("panel input hijacked: query=%q closes=%v", query, closes)
		}

		// Modifier keys must not close tabs.
		h.Focus("root/tabs")
		for _, chord := range []string{"shift-delete", "alt-delete", "ctrl-delete"} {
			must(t, h.Press(chord))
		}
		if len(closes) != 0 {
			t.Fatalf("modifier chord triggered close: %v", closes)
		}

		// Intercepted close keeps focus and selection untouched.
		must(t, h.Press("delete"))
		if len(closes) != 1 || selected != "open" || h.Focused() != "root/tabs" || h.Find("root/tabs/open") == nil {
			t.Fatalf("intercepted close changed state: closes=%v sel=%q focus=%q", closes, selected, h.Focused())
		}

		// Pinned, disabled tab, disabled bar, and missing OnClose do not trigger OnClose.
		update(h, v, func() { selected = "pinned" })
		must(t, h.Press("delete"))
		update(h, v, func() { selected = "disabled" })
		must(t, h.Press("delete"))
		update(h, v, func() { selected, barDisabled = "open", true })
		must(t, h.Press("delete"))
		update(h, v, func() { barDisabled, withClose = false, false })
		must(t, h.Press("delete"))
		if len(closes) != 1 {
			t.Fatalf("unclosable/disabled state triggered close: %v", closes)
		}

		// Allow close now and verify clean close.
		update(h, v, func() { withClose, intercept = true, false })
		h.Focus("root/tabs")
		must(t, h.Press("delete"))
		if len(closes) != 2 || selected != "pinned" || h.Find("root/tabs/open") != nil {
			t.Fatalf("allowed close failed: closes=%v sel=%q", closes, selected)
		}
		noErrors(t, h)
	})

	t.Run("popover and toolbar unmount recovery", func(t *testing.T) {
		open := true
		tabs := []string{"one"}
		var trigger Ref
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().Child(
				Button("trig", "Open").Ref(&trigger).OnClick(func(*Cx) { open = true }),
				Button("after", "After"),
			)
			if open {
				bar := Tabs("tabs", "one").OnClose(func(_ *Cx, key string) {
					tabs = nil
					open = false
				})
				for _, k := range tabs {
					bar.Tab(k, "One")
				}
				col.Child(Popover("pop").Label("Tabs popup").Trigger(&trigger).
					OnDismiss(func(*Cx) { open = false }).Content(bar))
			}
			return col
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/pop/tabs")
		must(t, h.Press("delete"))
		if open || h.Focused() != "root/trig" {
			t.Fatalf("popover close focus = %q (open=%v), want root/trig", h.Focused(), open)
		}

		// Toolbar containing Tabs falls back within the same toolbar when Tabs unmounts.
		tbTabs := []string{"t1"}
		v2 := newView(func(*Cx) Element {
			tb := Toolbar("tb").Label("Tools").Child(Button("b1", "B1"))
			if len(tbTabs) > 0 {
				tb.Child(Tabs("tabs", "t1").Tab("t1", "T1").OnClose(func(*Cx, string) { tbTabs = nil }))
			}
			tb.Child(Button("b2", "B2"))
			return Div().ID("root").Column().Child(tb)
		})
		h2 := NewHeadless(v2, HeadlessOptions{Width: 400, Height: 120, verifyIncremental: true})
		defer h2.Close()

		h2.Focus("root/tb/tabs")
		must(t, h2.Press("delete"))
		if h2.Focused() != "root/tb/b2" && h2.Focused() != "root/tb/b1" {
			t.Fatalf("toolbar unmount focus = %q, want toolbar item", h2.Focused())
		}
		noErrors(t, h)
		noErrors(t, h2)
	})
}

func TestADR061Stage2IncrementalNotifyAndReuse(t *testing.T) {
	t.Run("wrap toggling preserves sibling view and memo reuse", func(t *testing.T) {
		wrap := false
		maxLines := 0
		fontSize := float32(14)
		checked := false
		radioVal := 0
		staticTick := 0

		sibling := newView(func(*Cx) Element {
			return Memo("memo", func(*Cx) Element {
				return Div().ID("box").Child(Text("Stable").ID("lbl"))
			})
		})
		controls := newView(func(*Cx) Element {
			cb := Checkbox("cb", checked).Text("Long wrapped checkbox label for incremental reuse").
				FontSize(fontSize).OnToggle(func(_ *Cx, v bool) { checked = v })
			sw := Checkbox("sw", checked).Switch().Text("Long wrapped switch label").
				FontSize(fontSize).OnToggle(func(_ *Cx, v bool) { checked = v })
			r0 := Radio("r0", 0).Text("First long wrapped radio option").FontSize(fontSize)
			r1 := Radio("r1", 1).Text("Second long wrapped radio option").FontSize(fontSize)
			if wrap {
				if maxLines > 0 {
					cb.Wrap(maxLines)
					sw.Wrap(maxLines)
					r0.Wrap(maxLines)
					r1.Wrap(maxLines)
				} else {
					cb.Wrap()
					sw.Wrap()
					r0.Wrap()
					r1.Wrap()
				}
			}
			return Div().ID("ctrls").Column().Width(180).Gap(6).Child(
				cb, sw,
				RadioGroup("rg", radioVal).OnSelect(func(_ *Cx, v int) { radioVal = v }).Child(r0, r1),
			)
		})
		root := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Embed(sibling),
				Embed(controls),
				Text(fmt.Sprint(staticTick)).ID("tick"),
			)
		})
		h := NewHeadless(root, HeadlessOptions{
			Width: 260, Height: 420, verifyIncremental: true, verifyNotify: true,
		})
		defer h.Close()

		var sibOut uint64
		h.do(func() { sibOut = h.w.views[sibling].output })
		for _, fn := range []func(){
			func() { wrap = true },
			func() { maxLines = 2 },
			func() { fontSize = 24 },
			func() { fontSize = 8 },
			func() { wrap, maxLines, fontSize = false, 0, 14 },
		} {
			var reusedBefore int
			h.do(func() { reusedBefore = h.w.reusedViews })
			update(h, controls, fn)
			h.do(func() {
				if h.w.views[sibling].output != sibOut || h.w.reusedViews == reusedBefore {
					t.Fatalf("sibling view was not reused on wrap change (reused %d -> %d)", reusedBefore, h.w.reusedViews)
				}
			})
		}

		// Updating controls' sibling memo test via root re-render reuses controls view.
		var ctrlOut uint64
		h.do(func() { ctrlOut = h.w.views[controls].output })
		update(h, root, func() { staticTick++ })
		h.do(func() {
			if h.w.views[controls].output != ctrlOut {
				t.Fatal("root update unnecessarily re-rendered controls view")
			}
		})
		noErrors(t, h)
		if errs := notifyErrors(h); len(errs) != 0 {
			t.Fatalf("unexpected verifyNotify errors: %v", errs)
		}
	})
}

// TestIncrementalRandomWrapAndTabsDelete drives random Wrap toggles and
// Tabs Delete closes under verifyIncremental and verifyNotify; it runs in the
// fuzz tiers (AMBI_INCREMENTAL_STEPS).
func TestIncrementalRandomWrapAndTabsDelete(t *testing.T) {
	rng := rand.New(rand.NewSource(20261204))
	steps := incrementalSteps(t, 250)

	tabs := []string{"t1", "t2", "t3", "t4"}
	selected := "t1"
	nextID := 5
	wrap := true
	maxLines := 2
	intercept := false
	checked := false
	rtl := false
	showTabs := true

	v := newView(func(*Cx) Element {
		dir := LayoutDirectionLeftToRight
		if rtl {
			dir = LayoutDirectionRightToLeft
		}
		col := Div().ID("root").LayoutDirection(dir).Column().Width(200).Gap(6).Child(
			Button("before", "Before"),
		)
		if showTabs {
			bar := Tabs("tabs", selected).
				OnSelect(func(_ *Cx, key string) { selected = key }).
				OnClose(func(_ *Cx, key string) {
					if intercept {
						return
					}
					idx := slices.Index(tabs, key)
					if idx >= 0 {
						tabs = slices.Delete(tabs, idx, idx+1)
					}
					if key == selected {
						selected = ""
						if len(tabs) > 0 && rng.Intn(2) == 0 {
							selected = tabs[min(idx, len(tabs)-1)]
						}
					}
				})
			for i, k := range tabs {
				tab := Tab(k, "Tab "+k)
				if i%3 == 2 {
					tab.Disabled(true)
				}
				if i%4 == 3 {
					tab.Closable(false)
				}
				bar.Add(tab)
			}
			col.Child(bar)
		}
		cb := Checkbox("cb", checked).Text("Long checkbox option wrapping in random fuzz").
			OnToggle(func(_ *Cx, val bool) { checked = val })
		if wrap {
			cb.Wrap(maxLines)
		}
		col.Child(cb, Button("after", "After"))
		return col
	})
	h := NewHeadless(v, HeadlessOptions{
		Width: 260, Height: 420, verifyIncremental: true, verifyNotify: true,
	})
	defer h.Close()

	for range steps {
		switch rng.Intn(9) {
		case 0:
			h.Focus("root/tabs")
		case 1:
			must(t, h.Press("delete"))
		case 2:
			must(t, h.Press("right"))
		case 3:
			must(t, h.Press("left"))
		case 4:
			update(h, v, func() {
				key := fmt.Sprintf("t%d", nextID)
				nextID++
				tabs = append(tabs, key)
				if selected == "" {
					selected = key
				}
				showTabs = true
			})
		case 5:
			update(h, v, func() {
				wrap = !wrap
				maxLines = rng.Intn(4) - 1
			})
		case 6:
			update(h, v, func() { intercept = !intercept })
		case 7:
			update(h, v, func() { rtl = !rtl })
		case 8:
			update(h, v, func() {
				showTabs = !showTabs
				if showTabs && len(tabs) == 0 {
					key := fmt.Sprintf("t%d", nextID)
					nextID++
					tabs = []string{key}
					selected = key
				}
			})
		}
		// Never leave a dangling focus ID.
		if f := h.Focused(); f != "" {
			n := presentedNode(h, f)
			if n == nil || !n.focusable || n.hidden || n.disabled {
				t.Fatalf("dangling or unfocusable focus %q: %+v", f, n)
			}
		}
	}
	noErrors(t, h)
	if errs := notifyErrors(h); len(errs) != 0 {
		t.Fatalf("verifyNotify errors in random sequence: %v", errs)
	}
}

func TestADR061Stage2TabsModalCloseRecovery(t *testing.T) {
	runModalCases := func(t *testing.T, kind string) {
		t.Helper()
		t.Run("closing modal restores opener focus", func(t *testing.T) {
			open := false
			tabs := []string{"only"}
			v := newView(func(*Cx) Element {
				col := Div().ID("root").Column().Child(
					Button("opener", "Open Modal").OnClick(func(*Cx) {
						open = true
						tabs = []string{"only"}
					}),
					Button("bg-after", "BG After"),
				)
				if open {
					bar := Tabs("tabs", "only").OnClose(func(*Cx, string) {
						tabs = nil
						open = false
					})
					for _, k := range tabs {
						bar.Tab(k, "Only")
					}
					switch kind {
					case "dialog":
						col.Child(Dialog("modal").Title("Tabs").
							OnDismiss(func(*Cx) { open = false }).
							Content(Div().Column().Child(bar)))
					case "overlay":
						col.Child(Overlay("modal").Modal().Column().Child(bar))
					case "sheet":
						col.Child(Sheet("modal").Modal(true).Title("Tabs").
							OnDismiss(func(*Cx) { open = false }).
							Child(bar))
					}
				}
				return col
			})
			h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: true})
			defer h.Close()

			h.Focus("root/opener")
			must(t, h.Press("enter"))
			if !open {
				t.Fatalf("%s did not open", kind)
			}
			tabsID := "root/modal/body/tabs"
			if kind == "overlay" {
				tabsID = "root/modal/tabs"
			}
			h.Focus(tabsID)
			must(t, h.Press("delete"))
			if open || h.Focused() != "root/opener" {
				t.Fatalf("%s modal close focus = %q (open=%v), want root/opener", kind, h.Focused(), open)
			}
			noErrors(t, h)
		})

		t.Run("keeping modal recovers focus inside modal", func(t *testing.T) {
			for _, afterDisabled := range []bool{false, true} {
				for _, confirmDisabled := range []bool{false, true} {
					if kind != "dialog" && confirmDisabled {
						continue
					}
					tabs := []string{"only"}
					v := newView(func(*Cx) Element {
						bodyChildren := []Element{
							Button("m-before", "Before"),
						}
						if len(tabs) > 0 {
							bodyChildren = append(bodyChildren, Tabs("tabs", "only").
								Tab("only", "Only").
								OnClose(func(*Cx, string) { tabs = nil }))
						}
						afterBtn := Button("m-after", "After")
						if afterDisabled {
							afterBtn.Disabled(true)
						}
						bodyChildren = append(bodyChildren, afterBtn)

						col := Div().ID("root").Column().Child(Button("bg", "BG"))
						body := Div().Column().Child(bodyChildren...)
						switch kind {
						case "dialog":
							col.Child(Dialog("modal").Title("Tabs").
								Confirm("Done", nil).ConfirmDisabled(confirmDisabled).
								Content(body))
						case "overlay":
							col.Child(Overlay("modal").Modal().Column().Child(body))
						case "sheet":
							col.Child(Sheet("modal").Modal(true).Title("Tabs").Child(bodyChildren...))
						}
						return col
					})
					h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 360, verifyIncremental: true})

					tabsID := "root/modal/body/tabs"
					want := "root/modal/body/m-after"
					if afterDisabled {
						if kind == "dialog" && !confirmDisabled {
							want = "root/modal/confirm"
						} else {
							want = "root/modal/body/m-before"
						}
					}
					if kind == "overlay" {
						tabsID = "root/modal/tabs"
						want = "root/modal/m-after"
						if afterDisabled {
							want = "root/modal/m-before"
						}
					}
					h.Focus(tabsID)
					must(t, h.Press("delete"))
					if got := h.Focused(); got != want {
						h.Close()
						t.Fatalf("%s inside modal (afterDisabled=%v confirmDisabled=%v) focus = %q, want %q",
							kind, afterDisabled, confirmDisabled, got, want)
					}
					noErrors(t, h)
					h.Close()
				}
			}
		})
	}

	for _, kind := range []string{"dialog", "overlay", "sheet"} {
		t.Run(kind, func(t *testing.T) { runModalCases(t, kind) })
	}
}

func TestADR061Stage2TabsP2EdgeCases(t *testing.T) {
	t.Run("toolbar empties tabs without unmounting recovers within toolbar", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			first bool
			want  string
		}{
			{"middle item falls back to the previous item", false, "root/tb/b1"},
			{"leading item moves to the next item", true, "root/tb/new"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tabs := []string{"t1"}
				v := newView(func(*Cx) Element {
					bar := Tabs("tabs", "t1").OnClose(func(*Cx, string) { tabs = nil })
					for _, k := range tabs {
						bar.Tab(k, "T1")
					}
					tb := Toolbar("tb").Label("Tools")
					if tc.first {
						tb.Child(bar.Grow(1), Button("new", "New"))
					} else {
						tb.Child(Button("b1", "B1"), bar, Button("b2", "B2"))
					}
					return Div().ID("root").Column().Child(tb, Button("outside", "Outside"))
				})
				h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 160, verifyIncremental: true})
				defer h.Close()

				h.Focus("root/tb/tabs")
				must(t, h.Press("delete"))
				if got := h.Focused(); got != tc.want {
					t.Fatalf("empty tabs inside toolbar focus = %q, want %q", got, tc.want)
				}
				noErrors(t, h)
			})
		}
	})

	t.Run("OnClose without OnSelect handles close and empty fallback", func(t *testing.T) {
		tabs := []string{"a", "b"}
		sel := "a"
		v := newView(func(*Cx) Element {
			bar := Tabs("tabs", sel).OnClose(func(_ *Cx, key string) {
				tabs = slices.DeleteFunc(tabs, func(k string) bool { return k == key })
				if key == sel && len(tabs) > 0 {
					sel = tabs[0]
				}
			})
			for _, k := range tabs {
				bar.Tab(k, "Tab "+k)
			}
			return Div().ID("root").Column().Child(bar, Button("after", "After"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 140, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/tabs")
		must(t, h.Press("delete"))
		if !slices.Equal(tabs, []string{"b"}) || h.Focused() != "root/tabs" {
			t.Fatalf("first close without OnSelect: tabs=%v focus=%q", tabs, h.Focused())
		}
		must(t, h.Press("delete"))
		if len(tabs) != 0 || h.Focused() != "root/after" {
			t.Fatalf("last close without OnSelect: tabs=%v focus=%q, want root/after", tabs, h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("anonymous tabs with scoped parent does not trigger on parent focus", func(t *testing.T) {
		closed := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Div().ID("panel").Focusable().Child(
					Tabs("", "a").Tab("a", "A").OnClose(func(*Cx, string) { closed++ }),
				),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 140, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/panel")
		if h.Focused() != "root/panel" {
			t.Fatalf("parent focus = %q, want root/panel", h.Focused())
		}
		must(t, h.Press("delete"))
		if closed != 0 {
			t.Fatalf("parent focus triggered anonymous Tabs OnClose %d times", closed)
		}
		for _, err := range h.Errors() {
			if !strings.Contains(err.Error(), `scroll container tablist under "root/panel" needs an ID`) {
				t.Fatalf("unexpected frame error: %v", err)
			}
		}
	})

	t.Run("sibling TextField handles Delete without bubbling to Tabs", func(t *testing.T) {
		text := "abc"
		closed := 0
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Tabs("tabs", "a").Tab("a", "A").OnClose(func(*Cx, string) { closed++ }),
				TextField("tf", text).OnChange(func(_ *Cx, val string) { text = val }),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 160, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/tf")
		must(t, h.Press("home"))
		must(t, h.Press("delete"))
		if closed != 0 || text != "bc" {
			t.Fatalf("TextField Delete: closed=%d text=%q, want 0, \"bc\"", closed, text)
		}
		noErrors(t, h)
	})
}

func TestADR061Stage2TabsHiddenPopoverRecovery(t *testing.T) {
	for _, nestedDiv := range []bool{false, true} {
		name := fmt.Sprintf("nestedHiddenWrapper=%v", nestedDiv)
		t.Run(name, func(t *testing.T) {
			open := true
			tabs := []string{"only"}
			var trigger Ref
			v := newView(func(*Cx) Element {
				host := Div().ID("host")
				if !open && !nestedDiv {
					host.Hidden(true)
				}
				bar := Tabs("tabs", "only").OnClose(func(*Cx, string) {
					tabs = nil
					open = false
				})
				for _, k := range tabs {
					bar.Tab(k, "Only")
				}
				pop := Popover("pop").Label("Hidden Popover").Trigger(&trigger).
					OnDismiss(func(*Cx) { open = false }).
					Content(bar)
				// Keep Popover mounted inside host even while hidden on close.
				if nestedDiv {
					wrap := Div()
					if !open {
						wrap.Hidden(true)
					}
					host.Child(wrap.Child(pop))
				} else {
					host.Child(pop)
				}

				return Div().ID("root").Column().Child(
					Button("trig", "Open").Ref(&trigger).OnClick(func(*Cx) {
						open = true
						tabs = []string{"only"}
					}),
					host,
					Button("after", "After"),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 240, verifyIncremental: true})
			defer h.Close()

			h.Focus("root/host/pop/tabs")
			if h.Focused() != "root/host/pop/tabs" {
				t.Fatalf("initial focus = %q, want root/host/pop/tabs", h.Focused())
			}
			must(t, h.Press("delete"))
			if open || h.Focused() != "root/trig" {
				t.Fatalf("hidden popover close focus = %q (open=%v), want root/trig", h.Focused(), open)
			}
			noErrors(t, h)
		})
	}
}

func TestADR061Stage2TabsCloseRecordLifetime(t *testing.T) {
	t.Run("focus leaving the bar drops the record", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").Column().Child(
				Tabs("tabs", "a").Tab("a", "A").OnClose(func(*Cx, string) {}),
				Button("after", "After"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 120, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/tabs")
		h.do(func() {
			if !h.w.key(platform.KeyEvent{Down: true, Key: string(KeyDelete)}) {
				t.Fatal("Delete not handled")
			}
			if h.w.tabClose.tabsID != "root/tabs" {
				t.Fatalf("Delete recorded %+v", h.w.tabClose)
			}
			h.w.setFocus("root/after", true)
			if h.w.tabClose != (tabCloseRecord{}) {
				t.Fatalf("focus move kept the record %+v", h.w.tabClose)
			}
		})
		h.Settle()
		if h.Focused() != "root/after" {
			t.Fatalf("focus = %q, want root/after", h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("application focus request wins", func(t *testing.T) {
		tabs := []string{"only"}
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column().Child(Button("before", "Before"))
			if len(tabs) > 0 {
				col.Child(Tabs("tabs", "only").Tab("only", "Only").OnClose(func(cx *Cx, _ string) {
					tabs = nil
					cx.Focus("root/new")
				}))
			} else {
				col.Child(Button("new", "New tab"))
			}
			return col.Child(Button("after", "After"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 160, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/tabs")
		must(t, h.Press("delete"))
		if h.Focused() != "root/new" {
			t.Fatalf("focus = %q, want the application's root/new", h.Focused())
		}
		noErrors(t, h)
	})

	t.Run("record is consumed by the next commit", func(t *testing.T) {
		tabs := []string{"a"}
		v := newView(func(*Cx) Element {
			col := Div().ID("root").Column()
			if len(tabs) > 0 {
				bar := Tabs("tabs", "a").OnClose(func(*Cx, string) {}) // the application keeps the tab
				for _, k := range tabs {
					bar.Tab(k, k)
				}
				col.Child(bar)
			}
			return col.Child(Button("after", "After"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 360, Height: 120, verifyIncremental: true})
		defer h.Close()

		h.Focus("root/tabs")
		must(t, h.Press("delete"))
		if h.Focused() != "root/tabs" {
			t.Fatalf("intercepted close moved focus to %q", h.Focused())
		}
		// A later removal is not a keyboard close: the focus is lost as for
		// any removed element.
		update(h, v, func() { tabs = nil })
		if h.Focused() != "" {
			t.Fatalf("later removal focus = %q, want none", h.Focused())
		}
		noErrors(t, h)
	})
}
