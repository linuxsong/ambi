package ui

import (
	"math"
	"reflect"
	"testing"
)

func TestTextRoleScaleFormula(t *testing.T) {
	cases := []struct {
		name   string
		base   float32
		role   TextRole
		size   float32
		weight Weight
		lh     float32
		ok     bool
	}{
		{"inherit", 14, TextRoleInherit, 0, 0, 0, false},
		{"invalid", 14, TextRole(99), 0, 0, 0, false},
		{"display_14", 14, TextRoleDisplay, 28, Bold, 1.2, true},
		{"titleLarge_14", 14, TextRoleTitleLarge, 22, Bold, 1.25, true},
		{"title_14", 14, TextRoleTitle, 18, Bold, 1.3, true},
		{"headline_14", 14, TextRoleHeadline, 16, Semibold, 1.35, true},
		{"bodyStrong_14", 14, TextRoleBodyStrong, 14, Semibold, 0, true},
		{"body_14", 14, TextRoleBody, 14, Regular, 0, true},
		{"caption_14", 14, TextRoleCaption, 12, Regular, 1.3, true},
		{"caption_13_clamped_11", 13, TextRoleCaption, 11, Regular, 1.3, true},
		{"caption_12_clamped_11", 12, TextRoleCaption, 11, Regular, 1.3, true},
		{"caption_small_base_10", 10, TextRoleCaption, 10, Regular, 1.3, true},
		{"title_18", 18, TextRoleTitle, 22, Bold, 1.3, true},
		{"caption_18", 18, TextRoleCaption, 16, Regular, 1.3, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			th := Theme{FontSize: tc.base}
			sz, wt, lh, ok := resolveTextRole(tc.role, &th)
			if ok != tc.ok || sz != tc.size || wt != tc.weight || lh != tc.lh {
				t.Fatalf("resolveTextRole(%v, %.0f) = (%.2f, %v, %.2f, %v), want (%.2f, %v, %.2f, %v)",
					tc.role, tc.base, sz, wt, lh, ok, tc.size, tc.weight, tc.lh, tc.ok)
			}
		})
	}
	if BodyStrongWeight := Semibold; BodyStrongWeight != 600 {
		t.Fatalf("Semibold = %d, want 600", BodyStrongWeight)
	}
	if sz, wt, lh, ok := resolveTextRole(TextRoleBody, nil); !ok || sz != 14 || wt != Regular || lh != 0 {
		t.Fatalf("nil theme fallback mismatch: (%v, %v, %v, %v)", sz, wt, lh, ok)
	}
	badNaN := Theme{FontSize: float32(math.NaN())}
	if sz, _, _, ok := resolveTextRole(TextRoleTitle, &badNaN); !ok || sz != 18 {
		t.Fatalf("NaN FontSize fallback mismatch: sz=%v ok=%v", sz, ok)
	}

	var s Style
	s.TextRole(TextRole(250))
	if s.textRole != TextRoleInherit || s.set[1]&sTextRole == 0 {
		t.Fatalf("out-of-range TextRole sanitized to (%v, set1=%#x), want (Inherit, sTextRole set)", s.textRole, s.set[1])
	}
}

func TestTextRoleInheritanceAndOverrides(t *testing.T) {
	root := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Div().ID("titleBox").TextRole(TextRoleTitle).TextColor(RGB(0x112233)).Child(
				Text("title").ID("inheritedTitle"),
				Text("sizeAndWeight").ID("childSizeAndWeight").FontSize(22).FontWeight(Light),
				Text("lightWeightOnly").ID("childWeightOnly").FontWeight(Light),
				Icon(IconCheck).ID("titleIcon"),
				Text("monoTitle").ID("childMono").Mono(),
			),
			Div().ID("captionBox").TextRole(TextRoleCaption).Child(
				Text("capBold").ID("capBold").Bold(),
			),
			Div().ID("overrideParent").FontSize(20).Bold().LineHeight(2.0).Child(
				Text("captionReset").ID("captionChild").TextRole(TextRoleCaption),
			),
			Div().ID("orderA").FontWeight(Light).TextRole(TextRoleTitle).Child(Text("a").ID("orderAText")),
			Div().ID("orderB").TextRole(TextRoleTitle).FontWeight(Light).Child(Text("b").ID("orderBText")),
			Div().ID("orderSizeA").FontSize(25).LineHeight(1.7).TextRole(TextRoleHeadline).Child(Text("sa").ID("orderSizeAText")),
			Div().ID("orderSizeB").TextRole(TextRoleHeadline).LineHeight(1.7).FontSize(25).Child(Text("sb").ID("orderSizeBText")),
			Div().ID("headingBox").TextRole(TextRoleDisplay).Child(Text("kpi").ID("plainDisplayText")),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		inherited := f.byID.get("root/titleBox/inheritedTitle")
		if inherited.ts.size != 18 || inherited.ts.weight != Bold || inherited.ts.lineHeight != 1.3 {
			t.Fatalf("inherited Title mismatch: %+v", inherited.ts)
		}
		if inherited.ts.color != RGB(0x112233) {
			t.Fatalf("TextRole tampered color: got %+v", inherited.ts.color)
		}

		sizeWeight := f.byID.get("root/titleBox/childSizeAndWeight")
		if sizeWeight.ts.size != 22 || sizeWeight.ts.weight != Light || sizeWeight.ts.lineHeight != 1.3 {
			t.Fatalf("child FontSize+FontWeight should preserve parent role lineHeight: %+v", sizeWeight.ts)
		}

		lightOnly := f.byID.get("root/titleBox/childWeightOnly")
		if lightOnly.ts.size != 18 || lightOnly.ts.weight != Light || lightOnly.ts.lineHeight != 1.3 {
			t.Fatalf("child FontWeight(Light) under Bold role should override weight only: %+v", lightOnly.ts)
		}

		capBold := f.byID.get("root/captionBox/capBold")
		if capBold.ts.size != 12 || capBold.ts.weight != Bold || capBold.ts.lineHeight != 1.3 {
			t.Fatalf("child Bold under Caption role should override weight only: %+v", capBold.ts)
		}

		icon := f.byID.get("root/titleBox/titleIcon")
		if icon.ts.size != 18 {
			t.Fatalf("Icon under TextRoleTitle size = %v, want 18", icon.ts.size)
		}

		mono := f.byID.get("root/titleBox/childMono")
		if mono.ts.size != 18 || mono.ts.family != monoFamilyID() {
			t.Fatalf("Mono under TextRoleTitle mismatch: size=%v fam=%v", mono.ts.size, mono.ts.family)
		}

		caption := f.byID.get("root/overrideParent/captionChild")
		if caption.ts.size != 12 || caption.ts.weight != Regular || caption.ts.lineHeight != 1.3 {
			t.Fatalf("child TextRoleCaption did not replace parent trio cleanly: %+v", caption.ts)
		}

		a := f.byID.get("root/orderA/orderAText")
		b := f.byID.get("root/orderB/orderBText")
		if a.ts != b.ts || a.ts.size != 18 || a.ts.weight != Light || a.ts.lineHeight != 1.3 {
			t.Fatalf("order-independence failed for FontWeight+TextRole: a=%+v b=%+v", a.ts, b.ts)
		}

		sa := f.byID.get("root/orderSizeA/orderSizeAText")
		sb := f.byID.get("root/orderSizeB/orderSizeBText")
		if sa.ts != sb.ts || sa.ts.size != 25 || sa.ts.weight != Semibold || sa.ts.lineHeight != 1.7 {
			t.Fatalf("order-independence failed for FontSize+LineHeight+TextRole: sa=%+v sb=%+v", sa.ts, sb.ts)
		}

		disp := f.byID.get("root/headingBox/plainDisplayText")
		if disp.role == RoleHeading || disp.ts.size != 28 {
			t.Fatalf("TextRoleDisplay must not inject RoleHeading: role=%v size=%v", disp.role, disp.ts.size)
		}
	})
}

func TestTextRoleDefaultLayerCleanupAndStateInherit(t *testing.T) {
	firstChildNode := func(n *node, name string) *node {
		t.Helper()
		if n == nil || len(n.children) == 0 {
			t.Fatalf("%s missing child node: %+v", name, n)
		}
		return n.children[0]
	}
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Gap(4).Child(
			Button("btnCap", "Small").TextRole(TextRoleCaption),
			Button("btnOrder", "TitleBold").FontWeight(Light).TextRole(TextRoleTitle),
			Button("btnHover", "HoverRole").HoverStyle(func(s *Style) {
				s.TextRole(TextRoleTitle)
			}),
			Button("btnCallerFont", "KeepSize").FontSize(22).HoverStyle(func(s *Style) {
				s.TextRole(TextRoleCaption)
			}),
			Div().TextRole(TextRoleDisplay).Row().Gap(6).Child(
				Text("Display").ID("clearDisplayProbe"),
				Button("clearBtn", "Clear").TextRole(TextRoleTitle).HoverStyle(func(s *Style) {
					s.TextRole(TextRoleInherit)
				}),
			),
			SectionHeader("Header").ID("sec").TextRole(TextRoleCaption),
			Div().ID("outer").Column().Gap(4).TextRole(TextRoleTitle).Child(
				Div().ID("nestedDiv").TextRole(TextRoleDisplay).HoverStyle(func(s *Style) {
					s.TextRole(TextRoleInherit)
				}).Child(
					Text("inside").ID("nestedChildText"),
				),
				Text("leaf").ID("hoverTextInherit").TextRole(TextRoleDisplay).HoverStyle(func(s *Style) {
					s.TextRole(TextRoleInherit)
				}),
			),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkStatic := func() {
		h.do(func() {
			f := h.w.presented
			btnCapText := firstChildNode(f.byID.get("root/btnCap"), "btnCap")
			if btnCapText.ts.size != 12 || btnCapText.ts.weight != Regular || btnCapText.ts.lineHeight != 1.3 {
				t.Fatalf("Button.TextRole(Caption) leaked defaults: %+v", btnCapText.ts)
			}
			btnOrderText := firstChildNode(f.byID.get("root/btnOrder"), "btnOrder")
			if btnOrderText.ts.size != 18 || btnOrderText.ts.weight != Light || btnOrderText.ts.lineHeight != 1.3 {
				t.Fatalf("Button.FontWeight(Light).TextRole(Title) mismatch: %+v", btnOrderText.ts)
			}
			clearProbe := f.byID.get("root/clearDisplayProbe")
			if clearProbe == nil || clearProbe.ts.size != 28 || clearProbe.ts.weight != Bold || clearProbe.ts.lineHeight != 1.2 {
				t.Fatalf("clearDisplayProbe mismatch: %+v", clearProbe)
			}
			clearBtnText := firstChildNode(f.byID.get("root/clearBtn"), "clearBtn")
			if clearBtnText.ts.size != 18 || clearBtnText.ts.weight != Bold || clearBtnText.ts.lineHeight != 1.3 {
				t.Fatalf("static clearBtn mismatch: %+v", clearBtnText.ts)
			}
			secNode := firstChildNode(f.byID.get("root/sec"), "sec")
			if secNode.ts.size != 12 || secNode.ts.weight != Regular || secNode.ts.lineHeight != 1.3 {
				t.Fatalf("SectionHeader.TextRole(Caption) leaked preset font/weight: %+v", secNode.ts)
			}
			nestedChild := f.byID.get("root/outer/nestedDiv/nestedChildText")
			if nestedChild.ts.size != 28 {
				t.Fatalf("static nestedDiv child size = %v, want 28", nestedChild.ts.size)
			}
			leaf := f.byID.get("root/outer/hoverTextInherit")
			if leaf.ts.size != 28 {
				t.Fatalf("static hoverTextInherit size = %v, want 28", leaf.ts.size)
			}
		})
	}
	checkStatic()

	// Hover Button with TextRole in HoverStyle: clears defaults FontSize cleanly.
	b := windowBoundsOf(h, "root/btnHover")
	h.MoveAt(b.X+b.Width/2, b.Y+b.Height/2)
	noErrors(t, h)
	h.do(func() {
		lbl := firstChildNode(h.w.presented.byID.get("root/btnHover"), "btnHover")
		if lbl.ts.size != 18 || lbl.ts.weight != Bold || lbl.ts.lineHeight != 1.3 {
			t.Fatalf("hovered btnHover label mismatch: %+v", lbl.ts)
		}
	})

	// Hover Button with caller explicit FontSize(22) + hovered TextRole(Caption): keeps 22.
	bc := windowBoundsOf(h, "root/btnCallerFont")
	h.MoveAt(bc.X+bc.Width/2, bc.Y+bc.Height/2)
	noErrors(t, h)
	h.do(func() {
		lbl := firstChildNode(h.w.presented.byID.get("root/btnCallerFont"), "btnCallerFont")
		if lbl.ts.size != 22 || lbl.ts.weight != Regular || lbl.ts.lineHeight != 1.3 {
			t.Fatalf("hovered btnCallerFont should keep caller FontSize(22): %+v", lbl.ts)
		}
	})

	// Hover nested Div with TextRole(TextRoleInherit): clears lower Display role and inherits outer Title.
	bn := windowBoundsOf(h, "root/outer/nestedDiv")
	h.MoveAt(bn.X+bn.Width/2, bn.Y+bn.Height/2)
	noErrors(t, h)
	h.do(func() {
		child := h.w.presented.byID.get("root/outer/nestedDiv/nestedChildText")
		if child.ts.size != 18 || child.ts.weight != Bold || child.ts.lineHeight != 1.3 {
			t.Fatalf("hovered nestedDiv with TextRoleInherit should inherit outer Title: %+v", child.ts)
		}
	})

	// Hover TextElement with TextRole(TextRoleInherit): clears static Display and inherits outer Title.
	bl := windowBoundsOf(h, "root/outer/hoverTextInherit")
	h.MoveAt(bl.X+bl.Width/2, bl.Y+bl.Height/2)
	noErrors(t, h)
	h.do(func() {
		leaf := h.w.presented.byID.get("root/outer/hoverTextInherit")
		if leaf.ts.size != 18 || leaf.ts.weight != Bold || leaf.ts.lineHeight != 1.3 {
			t.Fatalf("hovered hoverTextInherit with TextRoleInherit should inherit outer Title: %+v", leaf.ts)
		}
	})

	// Hover Button with TextRole(TextRoleInherit) inside a TextRoleDisplay parent:
	// clears Title and restores Button's body default layer (14 Regular 0), not Display (28).
	bcl := windowBoundsOf(h, "root/clearBtn")
	h.MoveAt(bcl.X+bcl.Width/2, bcl.Y+bcl.Height/2)
	noErrors(t, h)
	h.do(func() {
		lbl := firstChildNode(h.w.presented.byID.get("root/clearBtn"), "clearBtn")
		if lbl.ts.size != 14 || lbl.ts.weight != Regular || lbl.ts.lineHeight != 0 {
			t.Fatalf("hovered clearBtn with TextRoleInherit under Display parent should restore Button default layer: %+v", lbl.ts)
		}
	})

	// Leave hover -> reverts cleanly.
	h.MoveAt(399, 399)
	noErrors(t, h)
	checkStatic()
}

func TestTextRoleStylegenSkipMatrix(t *testing.T) {
	allowed := []any{
		&DivElement{},
		&TextElement{},
		&ButtonElement{},
		&CheckboxElement{},
		&TextFieldElement{},
		&SearchFieldElement{},
		&TextAreaElement{},
		&EditorElement{},
		&SelectElement[string]{},
		&RadioElement[int]{},
		&RadioGroupElement[int]{},
		&TabsElement{},
		&SegmentedElement{},
		&DisclosureElement{},
		&NumberFieldElement{},
		&ComboboxElement{},
		&DateFieldElement{},
		&TimeFieldElement{},
		&RangeCalendarElement{},
		&DateRangeFieldElement{},
		&ColorPickerElement{},
		&ColorFieldElement{},
		&DialogElement{},
		&PopoverElement{},
		&SheetElement{},
		&ToolbarElement{},
		&InfoBarElement{},
		&FieldElement{},
	}
	skipped := []any{
		&ListElement[int]{},
		&GridViewElement[int]{},
		&TableElement[int]{},
		&TreeElement[int]{},
		&TreeTableElement[int]{},
		&SplitElement{},
		&ImageElement{},
		&IconElement{},
		&SpinnerElement{},
		&ProgressElement{},
		&SliderElement{},
		&RangeSliderElement{},
		&WebViewElement{},
	}
	for _, sample := range allowed {
		rt := reflect.TypeOf(sample)
		if _, ok := rt.MethodByName("TextRole"); !ok {
			t.Errorf("%s must expose TextRole method in stage 1", rt)
		}
	}
	for _, sample := range skipped {
		rt := reflect.TypeOf(sample)
		if _, ok := rt.MethodByName("TextRole"); ok {
			t.Errorf("%s must skip TextRole method in stage 1", rt)
		}
	}
}

func TestTextRoleToolbarInheritanceAndOverflowReflow(t *testing.T) {
	// 1) Ancestor and Toolbar hover TextRole changes must propagate effective
	//    fontSize / fontWeight / lineHeight onto Toolbar and trigger layout overflow.
	parentRole := TextRoleCaption
	hoverToolbar := false
	vEnv := newView(func(*Cx) Element {
		tb := Toolbar("tb").Child(
			ToolbarItem(Div().PaddingX(6).Child(Text("AlphaItem"))).Overflow(MenuItem{Title: "Alpha"}),
			ToolbarItem(Div().PaddingX(6).Child(Text("BetaItem"))).Overflow(MenuItem{Title: "Beta"}),
			ToolbarItem(Div().PaddingX(6).Child(Text("GammaItem"))).Overflow(MenuItem{Title: "Gamma"}),
		).Width(240)
		if hoverToolbar {
			tb.HoverStyle(func(s *Style) {
				s.TextRole(TextRoleDisplay)
			})
		}
		return Div().ID("root").TextRole(parentRole).Child(tb)
	})
	hEnv := NewHeadless(vEnv, HeadlessOptions{Width: 320, Height: 120, verifyIncremental: true})
	defer hEnv.Close()
	noErrors(t, hEnv)

	hEnv.do(func() {
		tb := hEnv.w.presented.byID.get("root/tb")
		if tb == nil || tb.ts.size != 12 || tb.ts.weight != Regular || tb.ts.lineHeight != 1.3 {
			t.Fatalf("initial Caption toolbar ts mismatch: tb=%v", tb)
		}
	})

	// Switch ancestor TextRole from Caption to Title: must recompute effective typography.
	update(hEnv, vEnv, func() { parentRole = TextRoleTitle })
	noErrors(t, hEnv)
	hEnv.do(func() {
		tb := hEnv.w.presented.byID.get("root/tb")
		if tb == nil || tb.ts.size != 18 || tb.ts.weight != Bold || tb.ts.lineHeight != 1.3 {
			t.Fatalf("after ancestor Title toolbar ts mismatch: tb=%v", tb)
		}
	})

	// Switch Toolbar HoverStyle dynamically to Display and hover over it.
	update(hEnv, vEnv, func() { hoverToolbar = true })
	noErrors(t, hEnv)
	bt := windowBoundsOf(hEnv, "root/tb")
	hEnv.MoveAt(bt.X+bt.Width/2, bt.Y+bt.Height/2)
	noErrors(t, hEnv)
	hEnv.do(func() {
		tb := hEnv.w.presented.byID.get("root/tb")
		if tb == nil || tb.ts.size != 28 || tb.ts.weight != Bold || tb.ts.lineHeight != 1.2 {
			t.Fatalf("hovered Display toolbar ts mismatch: tb=%v", tb)
		}
	})
	if hEnv.Find("root/tb/overflow") == nil {
		t.Fatalf("expected hovered Display toolbar to overflow within 240px width")
	}

	// 2) Collapsed custom ToolbarItem(Div(...)) reflows back to primary bar when its
	//    internal TextRole shrinks, and re-collapses when expanded again.
	customRole := TextRoleDisplay
	vCustom := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Toolbar("tb").Child(
				ToolbarItem(Button("pin", "Ok")).Pin(),
				ToolbarItem(
					Div().ID("custom").Child(
						Text("CUSTOM").ID("lbl").TextRole(customRole),
					),
				).Overflow(MenuItem{Title: "Custom"}),
			).Width(160),
		)
	})
	hCustom := NewHeadless(vCustom, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
	defer hCustom.Close()
	noErrors(t, hCustom)

	if hCustom.Find("root/tb/custom") != nil || hCustom.Find("root/tb/overflow") == nil {
		t.Fatalf("expected Display custom item to collapse into overflow menu: custom=%v ov=%v",
			hCustom.Find("root/tb/custom"), hCustom.Find("root/tb/overflow"))
	}
	hCustom.do(func() {
		lbl := hCustom.w.presented.byID.get("root/tb/custom/lbl")
		if lbl == nil || lbl.ts.size != 28 {
			t.Fatalf("initial Display custom label ts mismatch: lbl=%v", lbl)
		}
	})

	// Shrink custom collapsed item's TextRole to Caption: layout overflow reflows it onto bar.
	update(hCustom, vCustom, func() { customRole = TextRoleCaption })
	noErrors(t, hCustom)
	if hCustom.Find("root/tb/custom") == nil || hCustom.Find("root/tb/overflow") != nil {
		t.Fatalf("expected shrunk custom item to reflow back to primary bar: custom=%v ov=%v",
			hCustom.Find("root/tb/custom"), hCustom.Find("root/tb/overflow"))
	}
	if customEl := hCustom.Find("root/tb/custom"); customEl == nil || customEl.Bounds[2] <= 0 {
		t.Fatalf("expected positive primary bar width for Caption custom item: %v", customEl)
	}
	hCustom.do(func() {
		lbl := hCustom.w.presented.byID.get("root/tb/custom/lbl")
		if lbl == nil || lbl.ts.size != 12 {
			t.Fatalf("shrunk Caption custom label ts mismatch: lbl=%v", lbl)
		}
	})

	// Expand back to Display -> collapses cleanly again.
	update(hCustom, vCustom, func() { customRole = TextRoleDisplay })
	noErrors(t, hCustom)
	if hCustom.Find("root/tb/custom") != nil || hCustom.Find("root/tb/overflow") == nil {
		t.Fatalf("expected re-expanded custom item to collapse again: custom=%v ov=%v",
			hCustom.Find("root/tb/custom"), hCustom.Find("root/tb/overflow"))
	}

	// 3) Fixed Toolbar.FontSize(14) + collapsed TextRole descendant: SetTheme shrink must still reflow.
	vTheme := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Toolbar("tb").FontSize(14).Width(155).Child(
				ToolbarItem(Button("pin", "Ok")).Pin(),
				ToolbarItem(
					Div().ID("themeCustom").Child(
						Text("CUSTOM").ID("lbl").TextRole(TextRoleDisplay),
					),
				).Overflow(MenuItem{Title: "ThemeCustom"}),
			),
		)
	})
	hTheme := NewHeadless(vTheme, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
	defer hTheme.Close()
	hTheme.Run(func(a *App) {
		th := LightTheme()
		th.FontSize = 20
		a.SetTheme(th)
	})
	noErrors(t, hTheme)
	hTheme.do(func() {
		tb := hTheme.w.presented.byID.get("root/tb")
		lbl := hTheme.w.presented.byID.get("root/tb/themeCustom/lbl")
		if tb == nil || tb.ts.size != 14 || lbl == nil || lbl.ts.size != 40 {
			t.Fatalf("initial theme-font toolbar ts mismatch: tb=%v lbl=%v", tb, lbl)
		}
	})
	if hTheme.Find("root/tb/themeCustom") != nil || hTheme.Find("root/tb/overflow") == nil {
		t.Fatalf("expected 40px Display item under Theme.FontSize=20 to collapse: custom=%v ov=%v",
			hTheme.Find("root/tb/themeCustom"), hTheme.Find("root/tb/overflow"))
	}
	hTheme.Run(func(a *App) {
		th := LightTheme()
		th.FontSize = 10
		a.SetTheme(th)
	})
	noErrors(t, hTheme)
	hTheme.do(func() {
		lbl := hTheme.w.presented.byID.get("root/tb/themeCustom/lbl")
		if lbl == nil || lbl.ts.size != 20 {
			t.Fatalf("after SetTheme(10) custom label ts mismatch: lbl=%v", lbl)
		}
	})
	if hTheme.Find("root/tb/themeCustom") == nil || hTheme.Find("root/tb/overflow") != nil {
		t.Fatalf("expected 20px Display item under Theme.FontSize=10 to reflow onto bar: custom=%v ov=%v",
			hTheme.Find("root/tb/themeCustom"), hTheme.Find("root/tb/overflow"))
	}

	// 4) Collapsed built-in control (Checkbox) mutating TextRole triggers reflow.
	cbRole := TextRoleDisplay
	vCtrl := newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Toolbar("tb").Width(135).Child(
				ToolbarItem(Button("pin", "Ok")).Pin(),
				ToolbarItem(Checkbox("cb", false).Text("Option").TextRole(cbRole)).
					Overflow(MenuItem{Title: "Opt"}),
			),
		)
	})
	hCtrl := NewHeadless(vCtrl, HeadlessOptions{Width: 240, Height: 120, verifyIncremental: true})
	defer hCtrl.Close()
	noErrors(t, hCtrl)
	if hCtrl.Find("root/tb/cb") != nil || hCtrl.Find("root/tb/overflow") == nil {
		t.Fatalf("expected Display Checkbox item to collapse initially: cb=%v ov=%v",
			hCtrl.Find("root/tb/cb"), hCtrl.Find("root/tb/overflow"))
	}
	update(hCtrl, vCtrl, func() { cbRole = TextRoleCaption })
	noErrors(t, hCtrl)
	if hCtrl.Find("root/tb/cb") == nil || hCtrl.Find("root/tb/overflow") != nil {
		t.Fatalf("expected Caption Checkbox item to reflow onto bar: cb=%v ov=%v",
			hCtrl.Find("root/tb/cb"), hCtrl.Find("root/tb/overflow"))
	}
}

func TestTextRoleTextStyleMeasurementAndCanvas(t *testing.T) {
	var cxDispSize, cxDispNoLH, cxCapSize, cxOverrideSize, cxBadSize Size
	var cxNaNSize, cxInfSize Size
	var pDispW, pDispH, pDispNoLHH float32
	var pOverrideW, pOverrideH, pExplicit22W, pExplicit22H float32
	var pBadW, pTitleW, pZeroRoleW, pExplicit15W, pCapH, pInheritedH, pInvalidRoleW float32
	var cxInvalidRole Size
	var drawn bool

	v := newView(func(cx *Cx) Element {
		cxDispSize = cx.MeasureText("Alpha\nBeta", TextStyle{Role: TextRoleDisplay})
		cxDispNoLH = cx.MeasureText("Alpha\nBeta", TextStyle{Size: 28, Bold: true})
		cxCapSize = cx.MeasureText("Alpha\nBeta", TextStyle{Role: TextRoleCaption})
		cxOverrideSize = cx.MeasureText("Alpha", TextStyle{Role: TextRoleCaption, Size: 22, Bold: true})
		cxBadSize = cx.MeasureText("Alpha", TextStyle{Role: TextRoleTitle, Size: -5})
		cxNaNSize = cx.MeasureText("Alpha", TextStyle{Role: TextRoleTitle, Size: float32(math.NaN())})
		cxInfSize = cx.MeasureText("Alpha", TextStyle{Role: TextRoleTitle, Size: float32(math.Inf(1))})
		cxInvalidRole = cx.MeasureText("Alpha", TextStyle{Role: TextRole(99)})

		return Div().ID("root").Child(
			Canvas(func(p *Painter) {
				pDispW, pDispH = p.MeasureText("Alpha\nBeta", TextStyle{Role: TextRoleDisplay})
				_, pDispNoLHH = p.MeasureText("Alpha\nBeta", TextStyle{Size: 28, Bold: true})
				pOverrideW, pOverrideH = p.MeasureText("Alpha", TextStyle{Role: TextRoleCaption, Size: 22, Bold: true})
				pExplicit22W, pExplicit22H = p.MeasureText("Alpha", TextStyle{Size: 22, Bold: true})
				pBadW, _ = p.MeasureText("Alpha", TextStyle{Role: TextRoleTitle, Size: -3})
				pTitleW, _ = p.MeasureText("Alpha", TextStyle{Role: TextRoleTitle})
				pZeroRoleW, _ = p.MeasureText("Alpha", TextStyle{})
				pExplicit15W, _ = p.MeasureText("Alpha", TextStyle{Size: 15})
				_, pCapH = p.MeasureText("Alpha\nBeta", TextStyle{Role: TextRoleCaption})
				_, pInheritedH = p.MeasureText("Alpha\nBeta", TextStyle{Role: TextRoleCaption, Size: float32(math.NaN())})
				pInvalidRoleW, _ = p.MeasureText("Alpha", TextStyle{Role: TextRole(99)})

				p.DrawText(4, 4, "Alpha\nBeta", TextStyle{Role: TextRoleTitle, Color: RGB(0x112233)})
				drawn = true
			}).ID("cv").Width(300).Height(200).FontSize(15),
		)
	})

	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 240, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if !drawn {
		t.Fatal("Canvas paint callback did not run")
	}
	// Cx.MeasureText multi-line Display has explicit lineHeight 1.2 (28 * 1.2 = 33.6 per line)
	if !(cxDispSize.Width > 0 && cxDispSize.Width == cxDispNoLH.Width) {
		t.Fatalf("Display width mismatch: role=%+v explicit=%+v", cxDispSize, cxDispNoLH)
	}
	if cxDispSize.Height == cxDispNoLH.Height || cxDispSize.Height <= cxCapSize.Height {
		t.Fatalf("Display multi-line height should honor role lineHeight and exceed Caption: disp=%+v noLH=%+v cap=%+v",
			cxDispSize, cxDispNoLH, cxCapSize)
	}
	// Finite positive Size + Bold override Caption's size/weight while preserving Caption's lineHeight (1.3 * 22 = 28.6).
	h.do(func() {
		cx := &Cx{w: h.w}
		wantTitle := cx.MeasureText("Alpha", TextStyle{Role: TextRoleTitle})
		explicit22 := cx.MeasureText("Alpha", TextStyle{Size: 22, Bold: true})
		if cxOverrideSize.Width != explicit22.Width || cxOverrideSize.Height <= explicit22.Height {
			t.Fatalf("Cx.MeasureText Role+Size+Bold override = %+v, want width=%v and role lineHeight > %v",
				cxOverrideSize, explicit22.Width, explicit22.Height)
		}
		if math.Abs(float64(cxOverrideSize.Height-22*1.3)) > 0.01 {
			t.Fatalf("Cx.MeasureText Role+Size+Bold height = %v, want ~%v", cxOverrideSize.Height, float32(22*1.3))
		}
		if cxBadSize != wantTitle || cxNaNSize != wantTitle || cxInfSize != wantTitle {
			t.Fatalf("non-finite/non-positive Size tampered Role size: bad=%+v nan=%+v inf=%+v want=%+v",
				cxBadSize, cxNaNSize, cxInfSize, wantTitle)
		}
		wantZeroRole := cx.MeasureText("Alpha", TextStyle{})
		if cxInvalidRole != wantZeroRole {
			t.Fatalf("out-of-range Role in Cx.MeasureText = %+v, want %+v", cxInvalidRole, wantZeroRole)
		}
	})

	// Theme.FontSize = +Inf / 0 / -5 fallback consistency between zero Role and TextRoleBody in Cx.MeasureText.
	for _, badFont := range []float32{float32(math.Inf(1)), 0, -5} {
		h.Run(func(a *App) {
			th := LightTheme()
			th.FontSize = badFont
			a.SetTheme(th)
		})
		noErrors(t, h)
		h.do(func() {
			cx := &Cx{w: h.w}
			gotZero := cx.MeasureText("Alpha", TextStyle{})
			gotBody := cx.MeasureText("Alpha", TextStyle{Role: TextRoleBody})
			got14 := cx.MeasureText("Alpha", TextStyle{Size: 14})
			if gotZero != got14 || gotBody != got14 {
				t.Fatalf("Theme.FontSize=%v fallback mismatch: zero=%+v body=%+v want14=%+v",
					badFont, gotZero, gotBody, got14)
			}
		})
	}

	// Painter keeps logical pixels & applies LayoutOptions.LineHeight.
	if !(pDispW > 0 && pDispH != pDispNoLHH) {
		t.Fatalf("Painter.MeasureText multi-line Display should honor role lineHeight: disp=(%v,%v) noLH=%v",
			pDispW, pDispH, pDispNoLHH)
	}
	if pOverrideW != pExplicit22W || pOverrideH <= pExplicit22H || math.Abs(float64(pOverrideH-22*1.3)) > 0.01 {
		t.Fatalf("Painter Role+Size+Bold override mismatch: got=(%v,%v) explicit22=(%v,%v)",
			pOverrideW, pOverrideH, pExplicit22W, pExplicit22H)
	}
	if pBadW != pTitleW {
		t.Fatalf("Painter non-positive Size tampered Role width: got=%v want=%v", pBadW, pTitleW)
	}
	if pZeroRoleW != pExplicit15W || pInvalidRoleW != pZeroRoleW {
		t.Fatalf("Painter zero/invalid Role should inherit canvas fontSize 15: zero=%v invalid=%v want=%v",
			pZeroRoleW, pInvalidRoleW, pExplicit15W)
	}
	if !(pInheritedH > 0 && pInheritedH == pCapH) {
		t.Fatalf("Painter multi-line Caption NaN-guarded height invalid: got=%v want=%v", pInheritedH, pCapH)
	}
}
