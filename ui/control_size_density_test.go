package ui

import (
	"reflect"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestControlSizeBitLayoutAndZeroBloat(t *testing.T) {
	if sControlSize != 1<<16 {
		t.Fatalf("sControlSize = %#x, want bit 16 (1<<16)", sControlSize)
	}
	var s Style
	s.ControlSize(ControlSizeCompact)
	if s.set[0] != 0 || s.set[1] != sControlSize {
		t.Fatalf("Style.ControlSize set words = [%#x, %#x], want [0, %#x]", s.set[0], s.set[1], sControlSize)
	}
	if got := s.controlSizeValue(); got != ControlSizeCompact {
		t.Fatalf("controlSizeValue() = %v, want Compact", got)
	}
	// Invalid values normalize to ControlSizeInherit and canonicalize layoutRare.
	var cleared Style
	cleared.ControlSize(ControlSize(99))
	if cleared.controlSizeValue() != ControlSizeInherit {
		t.Fatalf("invalid ControlSize normalized to %v, want Inherit", cleared.controlSizeValue())
	}
	var explicitInherit Style
	explicitInherit.ControlSize(ControlSizeInherit)
	if cleared != explicitInherit {
		t.Fatal("normalized invalid ControlSize does not equal explicit ControlSizeInherit")
	}

	// Style.apply merges sControlSize with existing layoutRare fields and clears back cleanly.
	var base Style
	base.PaddingStart(10).ControlSize(ControlSizeLarge)
	var override Style
	override.ControlSize(ControlSizeCompact)
	base.apply(&override)
	if base.controlSizeValue() != ControlSizeCompact || base.layoutRareValues().paddingLogical[0] != 10 {
		t.Fatalf("Style.apply lost layoutRare fields: size=%v padStart=%v", base.controlSizeValue(), base.layoutRareValues().paddingLogical[0])
	}
	base.apply(&explicitInherit)
	if base.controlSizeValue() != ControlSizeInherit || base.layoutRareValues().paddingLogical[0] != 10 {
		t.Fatalf("Style.apply inherit failed: size=%v padStart=%v", base.controlSizeValue(), base.layoutRareValues().paddingLogical[0])
	}

	if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
		if unsafe.Sizeof(Style{}) != 312 || unsafe.Sizeof(layoutRareStyle{}) != 88 ||
			unsafe.Sizeof(DivElement{}) != 992 || unsafe.Sizeof(node{}) != 232 ||
			unsafe.Sizeof(nodeBuild{}) != 872 || unsafe.Sizeof(TextElement{}) != 600 {
			t.Fatalf("unexpected hot struct size change: Style=%d layoutRare=%d Div=%d node=%d nodeBuild=%d Text=%d",
				unsafe.Sizeof(Style{}), unsafe.Sizeof(layoutRareStyle{}), unsafe.Sizeof(DivElement{}),
				unsafe.Sizeof(node{}), unsafe.Sizeof(nodeBuild{}), unsafe.Sizeof(TextElement{}))
		}
	}
}

func TestControlSizeTiersAndStandardControls(t *testing.T) {
	type tierExpect struct {
		name     string
		size     ControlSize
		height   float32
		font     float32
		btnPadX  float32
		subPadX  float32
		radius   float32
		cbSize   float32
		swWidth  float32
		swHeight float32
	}
	cases := []tierExpect{
		{"compact", ControlSizeCompact, 24, 12, 8, 6, 4, 14, 28, 16},
		{"regular", ControlSizeRegular, 30, 14, 12, 8, 6, 16, 32, 18},
		{"inherit", ControlSizeInherit, 30, 14, 12, 8, 6, 16, 32, 18},
		{"large", ControlSizeLarge, 38, 15, 16, 10, 8, 18, 36, 20},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Gap(4).ControlSize(tc.size).Child(
					Button("btn", "Save"),
					Button("sub", "Subtle").Subtle(),
					Button("ico", "").Icon(IconCheck).Label("OK"),
					TextField("tf", "hello"),
					SearchField("sf", "query"),
					SelectStrings("sel", []string{"One", "Two"}).SelectedKey("One"),
					Combobox("cb", "val", []string{"val", "val2"}),
					NumberField("num", 42),
					DateField("df", DateOf(2026, time.December, 19)),
					TimeField("tm", TimeOf(10, 30, 0)),
					DateRangeField("drf", DateRange{Start: DateOf(2026, time.December, 1), End: DateOf(2026, time.December, 5)}),
					ColorField("cf", RGB(0x2266cc)),
					Segmented("seg", "a").Option("a", "Alpha").Option("b", "Beta"),
					Tabs("tabs", "t1").Tab("t1", "Tab 1").Tab("t2", "Tab 2"),
					Disclosure("disc", "More", false).Content(Text("Body")),
					Checkbox("chk", true).Text("Accept"),
					Checkbox("sw", true).Switch().Text("Enable"),
					RadioGroup("rg", 0).Child(Radio("r0", 0).Text("First")),
					TextArea("ta", "multi"),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 900, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			h.do(func() {
				f := h.w.presented
				btn := f.byID.get("root/btn")
				if btn.bounds.Height != tc.height || btn.ts.size != tc.font || btn.style.padding[3] != tc.btnPadX || btn.style.radii[0] != tc.radius {
					t.Errorf("btn: h=%g font=%g padX=%g r=%g, want h=%g font=%g padX=%g r=%g",
						btn.bounds.Height, btn.ts.size, btn.style.padding[3], btn.style.radii[0],
						tc.height, tc.font, tc.btnPadX, tc.radius)
				}
				sub := f.byID.get("root/sub")
				if sub.bounds.Height != tc.height || sub.style.padding[3] != tc.subPadX {
					t.Errorf("subtle btn: h=%g padX=%g, want h=%g padX=%g", sub.bounds.Height, sub.style.padding[3], tc.height, tc.subPadX)
				}
				ico := f.byID.get("root/ico")
				if ico.bounds.Width != tc.height || ico.bounds.Height != tc.height {
					t.Errorf("icon btn: %gx%g, want %gx%g", ico.bounds.Width, ico.bounds.Height, tc.height, tc.height)
				}
				for _, id := range []string{"root/tf", "root/sf", "root/sel", "root/cb", "root/cf", "root/seg"} {
					n := f.byID.get(id)
					if n.bounds.Height != tc.height || n.ts.size != tc.font || n.style.radii[0] != tc.radius {
						t.Errorf("%s: h=%g font=%g r=%g, want h=%g font=%g r=%g", id, n.bounds.Height, n.ts.size, n.style.radii[0], tc.height, tc.font, tc.radius)
					}
				}
				num := f.byID.get("root/num")
				numRow := f.parent(num)
				if numRow.bounds.Height != tc.height || num.ts.size != tc.font {
					t.Errorf("num: rowH=%g font=%g, want h=%g font=%g", numRow.bounds.Height, num.ts.size, tc.height, tc.font)
				}
				for _, id := range []string{"root/df", "root/tm", "root/drf"} {
					n := f.byID.get(id)
					if n.bounds.Height != tc.height || n.ts.size != tc.font {
						t.Errorf("%s: h=%g font=%g, want h=%g font=%g", id, n.bounds.Height, n.ts.size, tc.height, tc.font)
					}
				}
				tabs := f.byID.get("root/tabs")
				if tabs.bounds.Height != tc.height+2 || tabs.ts.size != tc.font {
					t.Errorf("tabs: h=%g font=%g, want h=%g font=%g", tabs.bounds.Height, tabs.ts.size, tc.height+2, tc.font)
				}
				discTitle := f.byID.get("root/disc/title")
				if discTitle.bounds.Height != tc.height || discTitle.ts.size != tc.font {
					t.Errorf("disclosure title: h=%g font=%g, want h=%g font=%g", discTitle.bounds.Height, discTitle.ts.size, tc.height, tc.font)
				}
				chk := f.byID.get("root/chk")
				if chk.ts.size != tc.font || chk.children[0].bounds.Width != tc.cbSize || chk.children[0].bounds.Height != tc.cbSize {
					t.Errorf("checkbox: font=%g box=%gx%g, want font=%g box=%gx%g",
						chk.ts.size, chk.children[0].bounds.Width, chk.children[0].bounds.Height, tc.font, tc.cbSize, tc.cbSize)
				}
				sw := f.byID.get("root/sw")
				if sw.ts.size != tc.font || sw.children[0].bounds.Width != tc.swWidth || sw.children[0].bounds.Height != tc.swHeight {
					t.Errorf("switch: font=%g track=%gx%g, want font=%g track=%gx%g",
						sw.ts.size, sw.children[0].bounds.Width, sw.children[0].bounds.Height, tc.font, tc.swWidth, tc.swHeight)
				}
				r0 := f.byID.get("root/rg/r0")
				if r0.ts.size != tc.font || r0.children[0].bounds.Width != tc.cbSize {
					t.Errorf("radio: font=%g dot=%g, want font=%g dot=%g", r0.ts.size, r0.children[0].bounds.Width, tc.font, tc.cbSize)
				}
				ta := f.byID.get("root/ta")
				if ta.ts.size != tc.font || ta.style.radii[0] != tc.radius {
					t.Errorf("textarea: font=%g r=%g, want font=%g r=%g", ta.ts.size, ta.style.radii[0], tc.font, tc.radius)
				}
			})
		})
	}
}

func TestControlSizeInheritanceOverrideViewMemoAndLayers(t *testing.T) {
	outerSize := ControlSizeCompact
	popOpen := true
	dlgOpen := false
	childBuilds := 0

	childView := newView(func(cx *Cx) Element {
		return Div().ID("child").Row().Gap(4).Child(
			Button("inherited", "Inherited"),
			Button("override-reg", "Regular").ControlSize(ControlSizeRegular),
			Button("override-lg", "Large").ControlSize(ControlSizeLarge),
			Button("explicit-inh", "Inherit").ControlSize(ControlSizeInherit),
			incrementalViewProbe(&childBuilds),
		)
	})

	root := newView(func(cx *Cx) Element {
		box := Div().ID("root").Column().Gap(6).ControlSize(outerSize).Child(
			Embed(childView),
			Memo("m", func(cx *Cx) Element {
				return Button("memo-btn", "Memo")
			}),
			WithTheme(DarkTheme(), func(*Cx) Element { return Button("themed-btn", "Themed") }),
			Div().ID("plain-memo").Child(Text("static").ID("st")),
			Anchored(Div().ID("anc-box").Child(Button("anc-btn", "Anchored"))).Position(200, 10),
			Popover("pop").Hidden(!popOpen).Content(Button("pop-btn", "InPopover")),
			Button("menu-btn", "Menu").Menu(
				MenuItem{ID: "m1", Title: "Item 1"},
				MenuItem{ID: "sub", Title: "More", Items: []MenuItem{{ID: "s1", Title: "Sub 1"}}},
			),
			SelectStrings("sel", []string{"Alpha", "Beta"}).SelectedKey("Alpha").Searchable(),
			Combobox("combo", "a", []string{"alpha", "apricot"}),
			DateField("df", DateOf(2026, time.December, 19)),
			ColorField("cf", RGB(0x336699)),
			Toolbar("tb").Width(90).Child(
				Button("tb1", "Long Action One"),
				Button("tb2", "Long Action Two"),
			),
		)
		if dlgOpen {
			box.Child(Dialog("dlg").Title("Confirm").Confirm("OK", nil))
		}
		return box
	})

	h := NewHeadless(root, HeadlessOptions{Width: 640, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkHeight := func(id string, want float32) {
		t.Helper()
		n := presentedNode(h, id)
		if n == nil {
			t.Fatalf("missing node %q", id)
		}
		if n.bounds.Height != want {
			t.Fatalf("%s height = %g, want %g", id, n.bounds.Height, want)
		}
	}

	// Compact root propagates through child View, Memo, WithTheme, Anchored, and Popover.
	checkHeight("root/child/inherited", 24)
	checkHeight("root/child/override-reg", 30)
	checkHeight("root/child/override-lg", 38)
	checkHeight("root/child/explicit-inh", 24)
	checkHeight("root/memo-btn", 24)
	checkHeight("root/themed-btn", 24)
	checkHeight("root/anc-box/anc-btn", 24)
	checkHeight("root/pop/pop-btn", 24)

	// Button.Menu popup inherits Compact (row height 24, font 12).
	if err := h.Click("root/menu-btn"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		item := h.w.presented.byID.get("root/menu-btn/menu/m1")
		if item == nil || item.bounds.Height != 24 || item.ts.size != 12 {
			t.Errorf("compact menu item = %+v, want h=24 font=12", item)
		}
	})
	h.Press("escape")

	// Select dropdown search field and option rows inherit Compact.
	if err := h.Click("root/sel"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		opt := h.w.presented.byID.get("root/sel/options/o0")
		srch := h.w.presented.byID.get("root/sel/search")
		var optFont float32
		if opt != nil {
			optFont = opt.ts.size
			if len(opt.children) > 0 {
				optFont = opt.children[0].ts.size
			}
		}
		if opt == nil || opt.bounds.Height != 24 || optFont != 12 {
			t.Errorf("compact select option = %+v (font=%g), want h=24 font=12", opt, optFont)
		}
		if srch == nil || srch.bounds.Height != 24 || srch.ts.size != 12 {
			t.Errorf("compact select search = %+v, want h=24 font=12", srch)
		}
	})
	h.Press("escape")

	// Combobox suggestion popup inherits Compact.
	h.Focus("root/combo")
	h.Press("down")
	noErrors(t, h)
	h.do(func() {
		row := h.w.presented.byID.get("root/combo/suggestions/0")
		if row == nil || row.bounds.Height != 24 || row.ts.size != 12 {
			t.Errorf("compact combobox row = %+v, want h=24 font=12", row)
		}
	})
	h.Press("escape")

	// DateField calendar popup inherits Compact.
	if err := h.Click("root/df/choose-date"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		calTitle := h.w.presented.byID.get("root/df/calendar-dialog/calendar/month")
		if calTitle == nil || calTitle.bounds.Height != 24 || calTitle.ts.size != 12 {
			t.Errorf("compact date popup calendar month = %+v, want h=24 font=12", calTitle)
		}
	})
	h.Press("escape")

	// ColorField popup inherits Compact.
	if err := h.Click("root/cf"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		hex := h.w.presented.byID.get("root/cf/popover/picker/hex")
		if hex == nil || hex.bounds.Height != 24 || hex.ts.size != 12 {
			t.Errorf("compact color popup hex = %+v, want h=24 font=12", hex)
		}
	})
	h.Press("escape")

	// Toolbar overflow menu inherits Compact.
	if err := h.Click("root/tb/overflow"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		ovItem := h.w.presented.byID.get("root/tb/overflow/menu/tb2")
		if ovItem == nil || ovItem.bounds.Height != 24 || ovItem.ts.size != 12 {
			t.Errorf("compact toolbar overflow item = %+v, want h=24 font=12", ovItem)
		}
	})
	h.Press("escape")

	// Switch outer ControlSize from Compact -> Large and open Dialog: cached views & memos invalidate cleanly.
	prevBuilds := childBuilds
	prevPlain := presentedNode(h, "root/plain-memo")
	update(h, root, func() {
		outerSize = ControlSizeLarge
		dlgOpen = true
	})
	noErrors(t, h)
	if childBuilds <= prevBuilds {
		t.Fatalf("ControlSize change did not rebuild childView: builds %d -> %d", prevBuilds, childBuilds)
	}
	if presentedNode(h, "root/plain-memo") == prevPlain {
		t.Fatal("ControlSize change did not invalidate element memo")
	}
	checkHeight("root/child/inherited", 38)
	checkHeight("root/child/override-reg", 30)
	checkHeight("root/child/explicit-inh", 38)
	checkHeight("root/memo-btn", 38)
	checkHeight("root/themed-btn", 38)
	checkHeight("root/anc-box/anc-btn", 38)
	checkHeight("root/pop/pop-btn", 38)
	checkHeight("root/dlg/confirm", 38)

	// Re-rendering root with unchanged ControlSize reuses childView, Memo, and element memo.
	prevBuilds = childBuilds
	prevChildBtn := presentedNode(h, "root/child/inherited")
	prevMemoBtn := presentedNode(h, "root/memo-btn")
	prevPlain = presentedNode(h, "root/plain-memo")
	var prevReusedViews, prevReusedElems int
	h.do(func() {
		prevReusedViews, prevReusedElems = h.w.reusedViews, h.w.reusedElems
	})
	update(h, root, func() { dlgOpen = false })
	noErrors(t, h)
	if childBuilds != prevBuilds {
		t.Fatalf("unchanged ControlSize rebuilt childView: builds %d -> %d", prevBuilds, childBuilds)
	}
	if presentedNode(h, "root/child/inherited") != prevChildBtn {
		t.Fatal("unchanged ControlSize did not reuse childView subtree")
	}
	if presentedNode(h, "root/memo-btn") != prevMemoBtn {
		t.Fatal("unchanged ControlSize did not reuse Memo subtree")
	}
	if presentedNode(h, "root/plain-memo") != prevPlain {
		t.Fatal("unchanged ControlSize did not reuse element memo")
	}
	var afterReusedViews, afterReusedElems int
	h.do(func() {
		afterReusedViews, afterReusedElems = h.w.reusedViews, h.w.reusedElems
	})
	if afterReusedViews <= prevReusedViews || afterReusedElems <= prevReusedElems {
		t.Fatalf("expected reuse counters to grow: views %d->%d elems %d->%d",
			prevReusedViews, afterReusedViews, prevReusedElems, afterReusedElems)
	}
}

func TestControlSizeExplicitOverridesAndTextRolePriority(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(6).TextRole(TextRoleDisplay).ControlSize(ControlSizeCompact).Child(
			Button("explicit-geom", "Geom").Height(44).PaddingX(22).Radius(12),
			Button("explicit-font", "Font").FontSize(20),
			Button("explicit-role", "Role").TextRole(TextRoleHeadline),
			Button("hover-role", "HoverRole").HoverStyle(func(s *Style) { s.TextRole(TextRoleTitle) }),
			Button("hover-font", "HoverFont").HoverStyle(func(s *Style) { s.FontSize(19) }),
			Button("hover-clear", "HoverClear").TextRole(TextRoleTitle).HoverStyle(func(s *Style) { s.TextRole(TextRoleInherit) }),
			Div().ID("hover-density").HoverStyle(func(s *Style) { s.ControlSize(ControlSizeLarge) }).Child(
				Button("child-btn", "Dynamic"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 420, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		g := f.byID.get("root/explicit-geom")
		if g.bounds.Height != 44 || g.style.padding[3] != 22 || g.style.radii[0] != 12 {
			t.Errorf("explicit geometry overridden: h=%g padX=%g r=%g", g.bounds.Height, g.style.padding[3], g.style.radii[0])
		}
		if ef := f.byID.get("root/explicit-font"); ef.ts.size != 20 {
			t.Errorf("explicit FontSize = %g, want 20", ef.ts.size)
		}
		if er := f.byID.get("root/explicit-role"); er.ts.size != 16 || er.ts.weight != Semibold {
			t.Errorf("explicit TextRoleHeadline = %+v, want size=16 Semibold", er.ts)
		}
		if hr := f.byID.get("root/hover-role"); hr.ts.size != 12 || hr.ts.weight != Regular {
			t.Errorf("unhovered hover-role = %+v, want Compact 12 Regular", hr.ts)
		}
		if hc := f.byID.get("root/hover-clear"); hc.ts.size != 18 || hc.ts.weight != Bold {
			t.Errorf("unhovered hover-clear = %+v, want Title 18 Bold", hc.ts)
		}
		if hd := f.byID.get("root/hover-density/child-btn"); hd.bounds.Height != 24 {
			t.Errorf("unhovered hover-density child = %g, want 24", hd.bounds.Height)
		}
	})

	// Hover active TextRole overrides Compact font size.
	if err := h.Hover("root/hover-role"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		hr := h.w.presented.byID.get("root/hover-role")
		if hr.ts.size != 18 || hr.ts.weight != Bold {
			t.Errorf("hovered hover-role = %+v, want Title 18 Bold", hr.ts)
		}
	})

	// Hover active FontSize overrides Compact font size.
	if err := h.Hover("root/hover-font"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		hf := h.w.presented.byID.get("root/hover-font")
		if hf.ts.size != 19 {
			t.Errorf("hovered hover-font = %g, want 19", hf.ts.size)
		}
	})

	// Hover TextRoleInherit clears static Title and restores Compact body defaults (not Display).
	if err := h.Hover("root/hover-clear"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		hc := h.w.presented.byID.get("root/hover-clear")
		if hc.ts.size != 12 || hc.ts.weight != Regular {
			t.Errorf("hovered hover-clear = %+v, want Compact 12 Regular", hc.ts)
		}
	})

	// Hover state style setting ControlSize(Large) triggers full build and scales child button.
	if err := h.Hover("root/hover-density"); err != nil {
		t.Fatal(err)
	}
	noErrors(t, h)
	h.do(func() {
		hd := h.w.presented.byID.get("root/hover-density/child-btn")
		if hd.bounds.Height != 38 || hd.ts.size != 15 {
			t.Errorf("hovered hover-density child: h=%g font=%g, want h=38 font=15", hd.bounds.Height, hd.ts.size)
		}
	})
}

func TestControlSizeWithTextScaleNoClipping(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).Child(
			Div().ID("compact").Row().Gap(4).ControlSize(ControlSizeCompact).Child(
				Button("btn", "Compact Button"),
				TextField("tf", "Compact Field"),
				SelectStrings("sel", []string{"Compact Option"}).SelectedKey("Compact Option"),
			),
			Div().ID("regular").Row().Gap(4).ControlSize(ControlSizeRegular).Child(
				Button("btn", "Regular Button"),
			),
			Div().ID("large").Row().Gap(4).ControlSize(ControlSizeLarge).Child(
				Button("btn", "Large Button"),
			),
			Div().ID("fixed").Row().Gap(4).ControlSize(ControlSizeCompact).TextScaleFixed(true).Child(
				Button("btn", "Fixed Compact"),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 480, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	h.SetSystemPreferences(SystemPreferences{TextScale: 2.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)

	h.do(func() {
		f := h.w.presented
		if got := f.byID.get("root/compact/btn").bounds.Height; got < 48 {
			t.Errorf("compact button at TextScale=2.0 height = %g, want >= 48", got)
		}
		if got := f.byID.get("root/regular/btn").bounds.Height; got < 60 {
			t.Errorf("regular button at TextScale=2.0 height = %g, want >= 60", got)
		}
		if got := f.byID.get("root/large/btn").bounds.Height; got < 76 {
			t.Errorf("large button at TextScale=2.0 height = %g, want >= 76", got)
		}
		if got := f.byID.get("root/fixed/btn").bounds.Height; got != 24 {
			t.Errorf("TextScaleFixed compact button height = %g, want 24", got)
		}
		// Ensure text paragraphs fit inside their control content boxes without clipping.
		for _, id := range []string{"root/compact/btn", "root/regular/btn", "root/large/btn"} {
			btn := f.byID.get(id)
			lbl := btn.children[0]
			if lbl.para == nil {
				t.Errorf("%s missing laid-out text paragraph", id)
				continue
			}
			if paraH := lbl.para.Height / h.w.scale; paraH > btn.contentBox().Height+0.5 {
				t.Errorf("%s text clipped: paraH=%g > contentH=%g", id, paraH, btn.contentBox().Height)
			}
		}
	})
}

func TestControlSizeStylegenCoverage(t *testing.T) {
	wantSig := reflect.TypeFor[func(ControlSize)]()
	elements := []any{
		&Style{},
		&DivElement{},
		&TextElement{},
		&ButtonElement{},
		&CheckboxElement{},
		&TextFieldElement{},
		&SearchFieldElement{},
		&TextAreaElement{},
		&EditorElement{},
		&SelectElement[string]{},
		&NumberFieldElement{},
		&ComboboxElement{},
		&DateFieldElement{},
		&TimeFieldElement{},
		&DateRangeFieldElement{},
		&ColorPickerElement{},
		&ColorFieldElement{},
		&SegmentedElement{},
		&TabsElement{},
		&DisclosureElement{},
		&FieldElement{},
		&CalendarElement{},
		&FormElement{},
		&GroupBoxElement{},
		&CardElement{},
	}
	for _, el := range elements {
		rt := reflect.TypeOf(el)
		m, ok := rt.MethodByName("ControlSize")
		if !ok {
			t.Errorf("%s missing ControlSize method", rt)
			continue
		}
		if m.Type.NumIn() != 2 || m.Type.In(1) != wantSig.In(0) || m.Type.NumOut() != 1 || m.Type.Out(0) != rt {
			t.Errorf("%s.ControlSize signature = %s, want func(ControlSize) %s", rt, m.Type, rt)
		}
	}
}

func TestControlSizeHoverInheritRestoresAncestor(t *testing.T) {
	gbDisabled := false
	root := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(8).ControlSize(ControlSizeCompact).Child(
			Form("frm").ControlSize(ControlSizeLarge).
				HoverStyle(func(s *Style) { s.ControlSize(ControlSizeInherit) }).
				Child(Button("frm-btn", "FormBtn")),
			Div().ID("gb-host").Disabled(gbDisabled).Child(
				GroupBox("GB").ControlSize(ControlSizeLarge).
					DisabledStyle(func(s *Style) { s.ControlSize(ControlSizeInherit) }).
					Child(Button("gb-btn", "GBBtn")),
			),
			Card().ID("crd").ControlSize(ControlSizeLarge).
				HoverStyle(func(s *Style) { s.ControlSize(ControlSizeInherit) }).
				Child(Button("crd-btn", "CardBtn")),
			RadioGroup("rg", 0).ControlSize(ControlSizeLarge).
				HoverStyle(func(s *Style) { s.ControlSize(ControlSizeInherit) }).
				Child(Radio("r0", 0).Text("Choice")),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 480, Height: 600, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	checkBtn := func(id string, wantH, wantFont float32) {
		t.Helper()
		n := presentedNode(h, id)
		if n == nil || n.bounds.Height != wantH || n.ts.size != wantFont {
			t.Fatalf("%s = %+v, want h=%g font=%g", id, n, wantH, wantFont)
		}
	}
	checkRadio := func(wantDot, wantFont float32) {
		t.Helper()
		var gotDot, gotFont float32
		var rgSz ControlSize
		var rgHov bool
		h.do(func() {
			f := h.w.presented
			if rg := f.byID.get("root/rg"); rg != nil {
				rgSz = rg.style.controlSizeValue()
			}
			if st := h.w.states["root/rg"]; st != nil {
				rgHov = st.hovered
			}
			r := f.byID.get("root/rg/r0")
			if r != nil && len(r.children) > 0 {
				gotDot, gotFont = r.children[0].bounds.Width, r.ts.size
			}
		})
		if gotDot != wantDot || gotFont != wantFont {
			t.Fatalf("radio dot=%g font=%g (rgSz=%v rgHov=%v), want %g/%g", gotDot, gotFont, rgSz, rgHov, wantDot, wantFont)
		}
	}

	// Initially all four containers override outer Compact to Large.
	checkBtn("root/frm/frm-btn", 38, 15)
	checkBtn("root/gb-host/gb-btn", 38, 15)
	checkBtn("root/crd/crd-btn", 38, 15)
	checkRadio(18, 15)

	// Hovering Form resets ControlSize back to outer Compact.
	must(t, h.Hover("root/frm"))
	noErrors(t, h)
	checkBtn("root/frm/frm-btn", 24, 12)
	h.HoverAt(479, 599)
	noErrors(t, h)
	checkBtn("root/frm/frm-btn", 38, 15)

	// Active DisabledStyle on GroupBox (which has no ID) resets ControlSize back to outer Compact.
	update(h, root, func() { gbDisabled = true })
	noErrors(t, h)
	checkBtn("root/gb-host/gb-btn", 24, 12)

	// Hovering Card resets ControlSize back to outer Compact.
	must(t, h.Hover("root/crd"))
	noErrors(t, h)
	checkBtn("root/crd/crd-btn", 24, 12)
	h.HoverAt(479, 599)
	noErrors(t, h)
	checkBtn("root/crd/crd-btn", 38, 15)

	// Hovering RadioGroup resets ControlSize back to outer Compact.
	must(t, h.Hover("root/rg"))
	noErrors(t, h)
	checkRadio(14, 12)
}

func TestControlSizeCalendarAndRangeCalendar(t *testing.T) {
	cases := []struct {
		name   string
		size   ControlSize
		navH   float32
		cell   float32
		font   float32
		radius float32
	}{
		{"compact", ControlSizeCompact, 24, 24, 12, 4},
		{"regular", ControlSizeRegular, 30, 30, 14, 6},
		{"large", ControlSizeLarge, 38, 38, 15, 8},
	}
	day := DateOf(2026, time.December, 15)
	rng := DateRange{Start: DateOf(2026, time.December, 5), End: DateOf(2026, time.December, 12)}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Gap(8).Child(
					Calendar("cal", day).ControlSize(tc.size),
					RangeCalendar("rc", rng).Months(1).ControlSize(tc.size),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 760, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)
			h.do(func() {
				f := h.w.presented
				cal := f.byID.get("root/cal")
				calPrev := f.byID.get("root/cal/previous")
				calMonth := f.byID.get("root/cal/month")
				calDay := f.byID.get("root/cal/grid/2026-12-15")
				if cal.style.radii[0] != tc.radius || cal.ts.size != tc.font {
					t.Errorf("Calendar root r=%g font=%g, want %g/%g", cal.style.radii[0], cal.ts.size, tc.radius, tc.font)
				}
				if calPrev.bounds.Height != tc.navH || calPrev.bounds.Width != tc.cell {
					t.Errorf("Calendar prev = %gx%g, want %gx%g", calPrev.bounds.Width, calPrev.bounds.Height, tc.cell, tc.navH)
				}
				if calMonth.bounds.Height != tc.navH || calMonth.ts.size != tc.font {
					t.Errorf("Calendar month h=%g font=%g, want %g/%g", calMonth.bounds.Height, calMonth.ts.size, tc.navH, tc.font)
				}
				if calDay.bounds.Width != tc.cell || calDay.bounds.Height != tc.cell {
					t.Errorf("Calendar day cell = %gx%g, want %gx%g", calDay.bounds.Width, calDay.bounds.Height, tc.cell, tc.cell)
				}
				rc := f.byID.get("root/rc")
				rcPrev := f.byID.get("root/rc/previous")
				rcMonth := f.byID.get("root/rc/month")
				rcDay := f.byID.get("root/rc/grid/2026-12-05")
				if rc.style.radii[0] != tc.radius || rc.ts.size != tc.font {
					t.Errorf("RangeCalendar root r=%g font=%g, want %g/%g", rc.style.radii[0], rc.ts.size, tc.radius, tc.font)
				}
				if rcPrev.bounds.Height != tc.navH || rcPrev.bounds.Width != tc.cell {
					t.Errorf("RangeCalendar prev = %gx%g, want %gx%g", rcPrev.bounds.Width, rcPrev.bounds.Height, tc.cell, tc.navH)
				}
				if rcMonth.bounds.Height != tc.navH || rcMonth.ts.size != tc.font {
					t.Errorf("RangeCalendar month h=%g font=%g, want %g/%g", rcMonth.bounds.Height, rcMonth.ts.size, tc.navH, tc.font)
				}
				if rcDay.bounds.Width != tc.cell || rcDay.bounds.Height != tc.cell {
					t.Errorf("RangeCalendar day cell = %gx%g, want %gx%g", rcDay.bounds.Width, rcDay.bounds.Height, tc.cell, tc.cell)
				}
			})
		})
	}
}

func TestControlSizeSliderAndRangeSliderGeometryAndDrag(t *testing.T) {
	cases := []struct {
		name  string
		size  ControlSize
		knob  float32
		cross float32
	}{
		{"compact", ControlSizeCompact, 14, 18},
		{"regular", ControlSizeRegular, 16, 20},
		{"large", ControlSizeLarge, 18, 24},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			val := float32(25)
			start, end := float32(20), float32(80)
			v := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Gap(12).Padding(10).ControlSize(tc.size).Child(
					Slider("sld", val, 0, 100).Width(200+tc.knob).OnChange(func(_ *Cx, x float32) { val = x }),
					RangeSlider("rs", start, end, 0, 100).Width(200+tc.knob).OnChange(func(_ *Cx, a, b float32) { start, end = a, b }),
				)
			})
			h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
			defer h.Close()
			noErrors(t, h)

			var sldRect, rsRect Rect
			h.do(func() {
				f := h.w.presented
				sld := f.byID.get("root/sld")
				sldRect = sld.bounds
				knob := sld.children[1]
				if sld.bounds.Height != tc.cross || knob.bounds.Width != tc.knob || knob.bounds.Height != tc.knob {
					t.Errorf("Slider cross=%g knob=%gx%g, want %g / %gx%g", sld.bounds.Height, knob.bounds.Width, knob.bounds.Height, tc.cross, tc.knob, tc.knob)
				}
				rs := f.byID.get("root/rs")
				rsRect = rs.bounds
				stThumb := f.byID.get("root/rs/start")
				enThumb := f.byID.get("root/rs/end")
				if rs.bounds.Height != tc.cross || stThumb.bounds.Width != tc.knob || enThumb.bounds.Width != tc.knob {
					t.Errorf("RangeSlider cross=%g thumbs=%g/%g, want %g / %g", rs.bounds.Height, stThumb.bounds.Width, enThumb.bounds.Width, tc.cross, tc.knob)
				}
				if enThumb.style.margin[3] != -tc.knob {
					t.Errorf("RangeSlider end thumb marginStart=%g, want %g", enThumb.style.margin[3], -tc.knob)
				}
			})

			// Drag Slider to 0%, 50%, 100% along track span = 200.
			dragSliderTo := func(r Rect, frac float32) {
				x := r.X + tc.knob/2 + frac*200
				y := r.Y + r.Height/2
				h.do(func() {
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: x, Y: y, Button: platform.ButtonLeft, Clicks: 1})
					h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: x, Y: y, Button: platform.ButtonLeft, Clicks: 1})
				})
			}
			for _, want := range []float32{0, 50, 100} {
				dragSliderTo(sldRect, want/100)
				if absDiff(val, want) > 0.5 {
					t.Fatalf("Slider drag to %g%% got %g", want, val)
				}
			}

			// Drag RangeSlider start thumb to 0% and end thumb to 100%.
			dragSliderTo(rsRect, 0)
			if absDiff(start, 0) > 0.5 {
				t.Fatalf("RangeSlider start drag to 0%% got %g", start)
			}
			dragSliderTo(rsRect, 1)
			if absDiff(end, 100) > 0.5 {
				t.Fatalf("RangeSlider end drag to 100%% got %g", end)
			}
		})
	}
}

func TestControlSizePopupsTextScaleFixedAndTextRoleIsolation(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Gap(6).ControlSize(ControlSizeCompact).TextScaleFixed(true).Child(
			Combobox("combo", "a", []string{"alpha", "apricot"}),
			Button("menu-btn", "Menu").Menu(MenuItem{ID: "m1", Title: "Item 1"}),
			Editor("ed", "hi").Height(60).Complete(func(_ *Cx, r *CompletionRequest) {
				r.Show([]Completion{{Label: "hello"}})
			}),
			Text("clickable text").ID("txt-menu").AlignSelf(Start).Selectable().Menu(func(*Cx) []MenuItem {
				return []MenuItem{{ID: "tm1", Title: "Copy"}}
			}),
			Text("selectable text").ID("txt-sel").Selectable(),
			Toolbar("tb").Width(90).Child(
				Button("tb1", "Long One"),
				Button("tb2", "Long Two"),
			),
			WebView("wv").Size(160).URL("https://example.com"),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 720, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	h.SetSystemPreferences(SystemPreferences{TextScale: 2.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)

	// 1. Combobox suggestion row stays Compact (24px, not 48px).
	h.Focus("root/combo")
	h.Press("down")
	noErrors(t, h)
	if n := presentedNode(h, "root/combo/suggestions/0"); n == nil || n.bounds.Height != 24 {
		t.Fatalf("TextScaleFixed Combobox row = %+v, want h=24", n)
	}
	h.Press("escape")

	// 2. Button.Menu popup row stays Compact (24px).
	must(t, h.Click("root/menu-btn"))
	noErrors(t, h)
	if n := presentedNode(h, "root/menu-btn/menu/m1"); n == nil || n.bounds.Height != 24 {
		t.Fatalf("TextScaleFixed Button.Menu item = %+v, want h=24", n)
	}
	h.Press("escape")

	// 3. Editor completion row stays Compact (20px, font 12).
	h.Focus("root/ed")
	noErrors(t, h)
	if n := presentedNode(h, "root/ed/completions/0"); n == nil || n.bounds.Height != 20 || n.ts.size != 12 {
		t.Fatalf("TextScaleFixed Editor completion row = %+v, want h=20 font=12", n)
	}
	h.Press("escape")

	// 4. Text.Menu popup row stays Compact (24px).
	must(t, h.Click("root/txt-menu"))
	h.Advance(platform.DefaultDoubleClickInterval + time.Millisecond)
	noErrors(t, h)
	if n := presentedNode(h, "root/txt-menu/menu/tm1"); n == nil || n.bounds.Height != 24 {
		t.Fatalf("TextScaleFixed Text.Menu item = %+v, want h=24", n)
	}
	h.Press("escape")

	// 5. Built-in selectable text context menu inherits Compact + TextScaleFixed (24px).
	var selCenter Point
	h.do(func() {
		selCenter = h.w.presented.byID.get("root/txt-sel").bounds.Center()
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerDown, X: selCenter.X, Y: selCenter.Y, Button: platform.ButtonRight, Clicks: 1})
		h.w.pointer(platform.PointerEvent{Kind: platform.PointerUp, X: selCenter.X, Y: selCenter.Y, Button: platform.ButtonRight, Clicks: 1})
	})
	noErrors(t, h)
	h.do(func() {
		menu := h.w.presented.byID.get("root/txt-sel/menu")
		if menu == nil || len(menu.children) == 0 || menu.children[0].bounds.Height != 24 || menu.ts.size != 12 {
			t.Errorf("TextScaleFixed selectable text menu = %+v, want item h=24 font=12", menu)
		}
	})
	h.Press("escape")

	// 6. Toolbar overflow button and menu inherit Compact + TextScaleFixed (24px).
	if ovBtn := presentedNode(h, "root/tb/overflow"); ovBtn == nil || ovBtn.bounds.Height != 24 {
		t.Fatalf("TextScaleFixed Toolbar overflow button = %+v, want h=24", ovBtn)
	}
	must(t, h.Click("root/tb/overflow"))
	noErrors(t, h)
	if n := presentedNode(h, "root/tb/overflow/menu/tb2"); n == nil || n.bounds.Height != 24 {
		t.Fatalf("TextScaleFixed Toolbar overflow item = %+v, want h=24", n)
	}
	h.Press("escape")

	// 7. WebView option popup inherits Compact + TextScaleFixed (24px, font 12).
	h.Focus("root/wv")
	h.emitHostEvent("root/wv", platform.WebViewEvent{
		Kind:  platform.WebViewEventOptionMenu,
		ReqID: 1,
		OptionMenu: &platform.WebViewOptionMenu{
			Anchor: platform.Rect{X: 8, Y: 8, W: 120, H: 24},
			Items: []platform.WebViewOptionItem{
				{Label: "Group", Group: true},
				{Label: "Apple"},
			},
		},
	})
	h.nextFrame()
	noErrors(t, h)
	if n := presentedNode(h, "root/wv/options/opt1"); n == nil || n.bounds.Height != 24 || n.ts.size != 12 {
		t.Fatalf("TextScaleFixed WebView option item = %+v, want h=24 font=12", n)
	}
	h.Press("escape")

	// DateRangeField and ColorField popups under TextRoleTitle do not leak 18px Bold
	// and scale across Compact/Regular/Large; ColorField.Compact swatch & chevron scale too.
	for _, tc := range []struct {
		name       string
		size       ControlSize
		wantFont   float32
		wantSwatch float32
	}{
		{"compact", ControlSizeCompact, 12, 22},
		{"regular", ControlSizeRegular, 14, 28},
		{"large", ControlSizeLarge, 15, 36},
	} {
		t.Run("textrole-"+tc.name, func(t *testing.T) {
			rng := DateRange{Start: DateOf(2026, time.December, 1), End: DateOf(2026, time.December, 5)}
			v2 := newView(func(cx *Cx) Element {
				return Div().ID("root").Column().Gap(8).TextRole(TextRoleTitle).ControlSize(tc.size).Child(
					DateRangeField("drf", rng),
					ColorField("cf", RGB(0x336699)),
					ColorField("cf-compact", RGB(0x336699)).Compact(true),
				)
			})
			h2 := NewHeadless(v2, HeadlessOptions{Width: 640, Height: 600, verifyIncremental: true})
			defer h2.Close()
			noErrors(t, h2)

			if sw := presentedNode(h2, "root/cf-compact"); sw == nil || sw.bounds.Width != tc.wantSwatch || sw.bounds.Height != tc.wantSwatch {
				t.Fatalf("ColorField.Compact = %+v, want %gx%g", sw, tc.wantSwatch, tc.wantSwatch)
			}
			if ch := presentedNode(h2, "root/cf/chevron"); ch == nil || ch.ts.size != tc.wantFont {
				t.Fatalf("ColorField chevron = %+v, want font=%g", ch, tc.wantFont)
			}

			must(t, h2.Click("root/drf/choose-range"))
			noErrors(t, h2)
			h2.do(func() {
				pop := h2.w.presented.byID.get("root/drf/popover")
				if pop == nil || pop.ts.size != tc.wantFont || pop.ts.weight != Regular {
					t.Errorf("DateRangeField popup ts = %+v, want %g Regular", pop, tc.wantFont)
				}
			})
			h2.Press("escape")

			must(t, h2.Click("root/cf"))
			noErrors(t, h2)
			h2.do(func() {
				pop := h2.w.presented.byID.get("root/cf/popover")
				if pop == nil || pop.ts.size != tc.wantFont || pop.ts.weight != Regular {
					t.Errorf("ColorField popup ts = %+v, want %g Regular", pop, tc.wantFont)
				}
			})
			h2.Press("escape")
		})
	}
}

func TestControlSizeMinHeightOverridesRadioGroupAndSquareTheme(t *testing.T) {
	// 1. Explicit MinHeight(48) on single-line controls holds across all 3 tiers;
	// MinHeight(0) clears defaults on Checkbox and DateField.
	for _, sz := range []ControlSize{ControlSizeCompact, ControlSizeRegular, ControlSizeLarge} {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Gap(4).ControlSize(sz).Child(
				Button("btn", "Tall").MinHeight(48),
				TextField("tf", "Tall").MinHeight(48),
				SelectStrings("sel", []string{"Tall"}).SelectedKey("Tall").MinHeight(48),
				Checkbox("chk", true).Text("Zero").MinHeight(0),
				DateField("df", DateOf(2026, time.December, 19)).MinHeight(0),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 480, Height: 400, verifyIncremental: true})
		noErrors(t, h)
		for _, id := range []string{"root/btn", "root/tf", "root/sel"} {
			if n := presentedNode(h, id); n == nil || n.bounds.Height != 48 {
				t.Errorf("size=%v %s height = %+v, want 48", sz, id, n)
			}
		}
		h.do(func() {
			if chk := h.w.presented.byID.get("root/chk"); chk.style.set[0]&sMinH != 0 && chk.style.minH.v != 0 {
				t.Errorf("Checkbox MinHeight(0) not respected: %+v", chk.style.minH)
			}
			if df := h.w.presented.byID.get("root/df"); df.style.set[0]&sMinH != 0 && df.style.minH.v != 0 {
				t.Errorf("DateField MinHeight(0) not respected: %+v", df.style.minH)
			}
		})
		h.Close()
	}

	// 2. RadioGroup does not mutate caller defaults, preserves TextRoleTitle inheritance,
	// and updates descendant Radio font size across an intermediate density container.
	rg := RadioGroup("rg", 0).TextRole(TextRoleTitle).Child(
		Radio("r-title", 0).Text("Title Radio"),
		Div().ID("inner-compact").ControlSize(ControlSizeCompact).Child(
			Radio("r-compact", 1).Text("Compact Radio"),
		),
	)
	vRadio := newView(func(cx *Cx) Element { return Div().ID("root").Column().Child(rg) })
	hRadio := NewHeadless(vRadio, HeadlessOptions{Width: 400, Height: 240, verifyIncremental: true})
	defer hRadio.Close()
	noErrors(t, hRadio)
	if rg.div.defaults != nil {
		t.Fatal("RadioGroup build mutated caller g.div.defaults")
	}
	hRadio.do(func() {
		f := hRadio.w.presented
		if rt := f.byID.get("root/rg/r-title"); rt.ts.size != 18 || rt.ts.weight != Bold {
			t.Errorf("RadioGroup TextRoleTitle radio ts = %+v, want 18 Bold", rt.ts)
		}
		if rc := f.byID.get("root/rg/inner-compact/r-compact"); rc.ts.size != 12 {
			t.Errorf("Radio across intermediate Compact Div font = %g, want 12", rc.ts.size)
		}
	})

	// 3. Square/small-radius themes preserve Radius 0 and 2 under Compact without bumping to 4.
	for _, r := range []float32{0, 2} {
		th := LightTheme()
		th.Radius = r
		m := effectiveMetrics(th, ControlSizeCompact, 1)
		if m.radius != r {
			t.Fatalf("theme Radius=%g under Compact got %g, want %g", r, m.radius, r)
		}
	}
}
