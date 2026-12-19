package ui

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestThemeTokensDefaultsAndPropagation(t *testing.T) {
	// 1. Default light and dark themes must expose the exact baseline values so
	// existing controls preserve their default appearance.
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run("defaults/"+tc.name, func(t *testing.T) {
			if tc.th.RadiusSmall != 4 || tc.th.Radius != 6 || tc.th.RadiusLarge != 8 || tc.th.RadiusExtraLarge != 12 {
				t.Errorf("radii = small:%g med:%g large:%g xl:%g, want 4/6/8/12",
					tc.th.RadiusSmall, tc.th.Radius, tc.th.RadiusLarge, tc.th.RadiusExtraLarge)
			}
			if tc.th.Scrim != RGBA(0x000000, 0.35) {
				t.Errorf("Scrim = %v, want RGBA(0, 0.35)", tc.th.Scrim)
			}
			if tc.th.Knob != White {
				t.Errorf("Knob = %v, want White", tc.th.Knob)
			}
		})
	}

	// 2. Custom theme tokens propagate to every built-in control mapped in ADR-057 §4.3.
	custom := LightTheme()
	custom.RadiusSmall = 2
	custom.Radius = 5
	custom.RadiusLarge = 11
	custom.RadiusExtraLarge = 19
	custom.Scrim = RGBA(0x112233, 0.6)
	custom.Knob = RGB(0xffaa00)
	overrideBg := RGBA(0x445566, 0.8)

	t.Run("controls_and_overlays", func(t *testing.T) {
		var openDialog, openSheet, openOverlay, overrideOverlay bool
		openDialog = true
		v := newView(func(*Cx) Element {
			root := Div().ID("root").Column().Gap(4).Padding(4).Child(
				Button("tip", "Tip").Tooltip("Helpful hint"),
				Checkbox("cb", false).Mixed(true).Text("Mixed"),
				Checkbox("sw", true).Switch().Text("Switch"),
				RadioGroup("rg", "a").Child(Radio("rad", "a").Text("Opt")),
				Slider("sl", 0.5, 0, 1),
				RangeSlider("rsl", 0.2, 0.8, 0, 1),
				ProgressBar(0.4).ID("prog"),
				InfoBar("ib", InfoBarInformational).Title("Note").OnClose(func(*Cx) {}),
				Tabs("tabs", "a").Add(Tab("a", "One")).OnClose(func(*Cx, string) {}),
				Segmented("seg", "a").Option("a", "A").Option("b", "B"),
				DateField("df", DateOf(2026, time.December, 3)),
				Calendar("cal", DateOf(2026, time.December, 3)),
				ColorPicker("cp", RGB(0x336699)).Swatches(ColorSwatch{Color: RGB(0xff0000)}).Alpha(true),
				ColorField("cf", RGB(0x336699)).OnClear(func(*Cx) {}),
			)
			if openDialog {
				root.Child(Dialog("dlg").Title("Modal").Content(Text("Body")).Confirm("OK", nil))
			}
			if openSheet {
				root.Child(Sheet("sh").Edge(SheetEdgeEnd).Modal(true).Title("Panel").OnDismiss(func(*Cx) {}).Child(Text("Sheet")))
			}
			if openOverlay {
				ov := Overlay("ov").Child(Text("Behind"))
				if overrideOverlay {
					ov.Background(overrideBg)
				}
				root.Child(ov)
			}
			return root
		})
		h := NewHeadless(v, HeadlessOptions{Width: 900, Height: 900, ManualClock: true, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(custom) })
		noErrors(t, h)

		small := scene.UniformRadii(custom.RadiusSmall)
		xl := scene.UniformRadii(custom.RadiusExtraLarge)

		// Dialog card uses RadiusExtraLarge and dialog scrim uses Scrim.
		dlg := presentedNode(h, "root/dlg")
		if dlg == nil || dlg.style.radii != xl {
			t.Fatalf("Dialog card radii = %v, want %v", dlg, xl)
		}
		var dlgScrimBg Color
		h.do(func() {
			if scrim := h.w.presented.parent(dlg); scrim != nil {
				dlgScrimBg = scrim.style.bg
			}
		})
		if dlgScrimBg != custom.Scrim {
			t.Fatalf("Dialog scrim bg = %v, want %v", dlgScrimBg, custom.Scrim)
		}

		// Close dialog so interactive controls & tooltip can be inspected, and test Sheet.
		update(h, v, func() { openDialog = false; openSheet = true })
		noErrors(t, h)
		shClose := presentedNode(h, "root/sh/close")
		if shClose == nil || shClose.style.radii != small {
			t.Fatalf("Sheet close button radii = %v, want %v", shClose, small)
		}
		var shScrimBg Color
		h.do(func() {
			if shNode := h.w.presented.byID.get("root/sh"); shNode != nil {
				if scrim := h.w.presented.parent(shNode); scrim != nil {
					shScrimBg = scrim.style.bg
				}
			}
		})
		if shScrimBg != custom.Scrim {
			t.Fatalf("Sheet scrim bg = %v, want Theme.Scrim %v", shScrimBg, custom.Scrim)
		}

		// Test Overlay(id) default Scrim and caller .Bg(...) override.
		update(h, v, func() { openSheet = false; openOverlay = true; overrideOverlay = false })
		noErrors(t, h)
		if ov := presentedNode(h, "root/ov"); ov == nil || ov.style.bg != custom.Scrim {
			t.Fatalf("Overlay default bg = %v, want Theme.Scrim %v", ov, custom.Scrim)
		}
		update(h, v, func() { overrideOverlay = true })
		noErrors(t, h)
		if ov := presentedNode(h, "root/ov"); ov == nil || ov.style.bg != overrideBg {
			t.Fatalf("Overlay .Bg override = %v, want %v", ov, overrideBg)
		}
		update(h, v, func() { openOverlay = false })
		noErrors(t, h)

		// Checkbox box uses RadiusSmall; mixed bar uses +Inf pill (normalizes to half height = 1).
		cb := presentedNode(h, "root/cb")
		if cb == nil || len(cb.children) == 0 || cb.children[0].style.radii != small {
			t.Fatalf("Checkbox box radii = %+v, want %v", cb, small)
		}
		bar := cb.children[0].children[0]
		if got := scene.NormalizeRadii(scene.Rect{W: bar.bounds.Width, H: bar.bounds.Height}, bar.style.radii); got != scene.UniformRadii(1) {
			t.Fatalf("Checkbox mixed bar normalized radii = %v, want 1", got)
		}

		// Switch knob uses Theme.Knob and pill radii.
		h.do(func() {
			foundKnob := false
			for _, q := range h.w.presented.scene.Quads {
				if q.Fill == toSceneColor(custom.Knob, 1) && q.Bounds.H == 14 &&
					scene.NormalizeRadii(q.Bounds, q.Radii) == scene.UniformRadii(7) {
					foundKnob = true
					break
				}
			}
			if !foundKnob {
				t.Errorf("Switch thumb quad did not use Theme.Knob=%v with pill radius 7", custom.Knob)
			}
		})

		// Slider and RangeSlider knobs use Theme.Knob and pill radii.
		sl := presentedNode(h, "root/sl")
		if sl == nil || len(sl.children) < 2 || sl.children[1].style.bg != custom.Knob ||
			!math.IsInf(float64(sl.children[1].style.radii[0]), 1) {
			t.Fatalf("Slider knob = %+v, want Knob color and +Inf radius", sl)
		}
		rsl := presentedNode(h, "root/rsl")
		if rsl == nil || len(rsl.children) < 4 || rsl.children[1].style.bg != custom.Knob || rsl.children[3].style.bg != custom.Knob {
			t.Fatalf("RangeSlider knobs did not use Theme.Knob")
		}

		// InfoBar close button, Tab close button, Segmented option, DateSegments box use RadiusSmall.
		if n := presentedNode(h, "root/ib/close"); n == nil || n.style.radii != small {
			t.Fatalf("InfoBar close radii = %+v, want %v", n, small)
		}
		if n := presentedNode(h, "root/tabs/a/close"); n == nil || n.style.radii != small {
			t.Fatalf("Tab close radii = %+v, want %v", n, small)
		}
		if n := presentedNode(h, "root/seg/a"); n == nil || n.style.radii != small {
			t.Fatalf("Segmented option radii = %+v, want %v", n, small)
		}
		df := presentedNode(h, "root/df")
		if df == nil || len(df.children) == 0 || df.children[0].style.radii != small {
			t.Fatalf("DateSegments field radii = %+v, want %v", df, small)
		}

		// ColorField swatch/clear and ColorPicker swatches/SV frame use RadiusSmall;
		// colorThumb keeps high-contrast White + dark border!
		if n := presentedNode(h, "root/cf/swatch"); n == nil || n.style.radii != small {
			t.Fatalf("ColorField swatch radii = %+v, want %v", n, small)
		}
		if n := presentedNode(h, "root/cf/clear"); n == nil || n.style.radii != small {
			t.Fatalf("ColorField clear button radii = %+v, want %v", n, small)
		}
		if n := presentedNode(h, "root/cp/swatches/swatch-0"); n == nil || n.style.radii != small {
			t.Fatalf("ColorPicker preset swatch radii = %+v, want %v", n, small)
		}
		area := presentedNode(h, "root/cp/area")
		if area == nil || len(area.children) < 2 {
			t.Fatal("ColorPicker area missing children")
		}
		if area.children[0].style.radii != small {
			t.Fatalf("ColorPicker SV image frame radii = %v, want %v", area.children[0].style.radii, small)
		}
		thumb := area.children[1].children[1].children[1]
		if thumb.style.bg != White || thumb.style.borderC != RGBA(0x000000, 0.45) {
			t.Fatalf("ColorPicker colorThumb bg=%v border=%v, must keep high-contrast White + RGBA(0,0.45)",
				thumb.style.bg, thumb.style.borderC)
		}

		// Progress, Radio, Calendar day cell use +Inf pill/circle radii.
		if prog := presentedNode(h, "root/prog"); prog == nil || !math.IsInf(float64(prog.style.radii[0]), 1) {
			t.Fatalf("Progress track radii = %+v, want +Inf", prog)
		}
		if rad := presentedNode(h, "root/rg/rad"); rad == nil || len(rad.children) == 0 || !math.IsInf(float64(rad.children[0].style.radii[0]), 1) {
			t.Fatalf("Radio dot radii = %+v, want +Inf", rad)
		}
		if day := presentedNode(h, "root/cal/grid/2026-12-03"); day == nil || !math.IsInf(float64(day.style.radii[0]), 1) {
			t.Fatalf("Calendar day cell radii = %+v, want +Inf", day)
		}

		// Tooltip uses RadiusSmall.
		must(t, h.Hover("root/tip"))
		h.Advance(time.Second)
		noErrors(t, h)
		h.do(func() {
			foundTip := false
			for _, c := range h.w.presented.root.children {
				if c.layer != nil && c.style.bg == custom.Text {
					if c.style.radii != small {
						t.Errorf("Tooltip radii = %v, want %v", c.style.radii, small)
					}
					foundTip = true
				}
			}
			if !foundTip {
				t.Error("Tooltip layer did not appear")
			}
		})

		// Toast uses RadiusLarge for card, RadiusSmall for action/close, +Inf for mark dot.
		h.do(func() {
			(&Cx{w: h.w, view: v}).Toast(Toast{Text: "Saved", Action: "Undo", OnAction: func(*Cx) {}, Duration: -1})
		})
		noErrors(t, h)
		h.do(func() {
			if len(h.w.presented.toasts) == 0 {
				t.Error("Toast missing")
				return
			}
			tc := h.w.presented.toasts[0]
			if tc.style.radii != scene.UniformRadii(custom.RadiusLarge) {
				t.Errorf("Toast card radii = %v, want %v", tc.style.radii, scene.UniformRadii(custom.RadiusLarge))
			}
			if !math.IsInf(float64(tc.children[0].style.radii[0]), 1) {
				t.Errorf("Toast mark dot radii = %v, want +Inf", tc.children[0].style.radii)
			}
			if act := h.w.presented.byID.get(tc.id + "/action"); act == nil || act.style.radii != small {
				t.Errorf("Toast action radii = %+v, want %v", act, small)
			}
			if cls := h.w.presented.byID.get(tc.id + "/close"); cls == nil || cls.style.radii != small {
				t.Errorf("Toast close radii = %+v, want %v", cls, small)
			}
		})
	})

	// 3. WebView dialog card and HostSpec.CutoutRadius follow Theme.RadiusLarge.
	t.Run("webview_dialog_cutout_radius", func(t *testing.T) {
		v := newView(func(*Cx) Element {
			return Div().ID("root").SizeFull().Child(WebView("wv").Width(360).Height(240).URL("https://example.com"))
		})
		h := NewHeadless(v, HeadlessOptions{Width: 640, Height: 480, verifyIncremental: true})
		defer h.Close()
		h.Run(func(a *App) { a.SetTheme(custom) })
		h.emitHostEvent("root/wv", webDialogEvent(platform.WebViewDialogAlert, 1))
		noErrors(t, h)
		card := presentedNode(h, "root/wv/dialog")
		if card == nil || card.style.radii != scene.UniformRadii(custom.RadiusLarge) {
			t.Fatalf("WebView dialog card radii = %+v, want %v", card, scene.UniformRadii(custom.RadiusLarge))
		}
		spec, ok := h.hostSpec("root/wv")
		if !ok || spec.CutoutRadius != custom.RadiusLarge {
			t.Fatalf("WebView CutoutRadius = %v (ok=%v), want %v", spec.CutoutRadius, ok, custom.RadiusLarge)
		}

		// P1-2 regression: +Inf and oversized Theme.RadiusLarge must normalize CutoutRadius
		// to a finite radius matching the rendered dialog card (never passing +Inf to Win32).
		for _, large := range []float32{float32(math.Inf(1)), 10000} {
			over := custom
			over.RadiusLarge = large
			h.Run(func(a *App) { a.SetTheme(over) })
			noErrors(t, h)
			card := presentedNode(h, "root/wv/dialog")
			want := card.normalizedOuterRadii(&card.style)[0]
			spec, ok := h.hostSpec("root/wv")
			if !ok || !finite(spec.CutoutRadius) || spec.CutoutRadius <= 0 || spec.CutoutRadius != want {
				t.Fatalf("RadiusLarge=%v: WebView CutoutRadius = %v (ok=%v), want finite normalized %v",
					large, spec.CutoutRadius, ok, want)
			}
		}
	})
}

func TestWidthAutoAndHeightAuto(t *testing.T) {
	// 1. WidthAuto / HeightAuto override fixed/percent default dimensions back to content-sized auto.
	autoMode := false
	v := newView(func(*Cx) Element {
		btn := Button("btn", "OK")
		if autoMode {
			btn.HeightAuto().WidthAuto()
		} else {
			btn.Width(200).Height(60)
		}
		box := Div().ID("box").WidthFull().Height(100).Child(Div().Size(32))
		if autoMode {
			box.WidthAuto().HeightAuto()
		}
		return Div().ID("root").Column().AlignItems(Start).Child(btn, box)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	if b := presentedNode(h, "root/btn").bounds; b.Width != 200 || b.Height != 60 {
		t.Fatalf("explicit button bounds = %v, want 200x60", b)
	}
	if b := presentedNode(h, "root/box").bounds; b.Width != 400 || b.Height != 100 {
		t.Fatalf("explicit box bounds = %v, want 400x100", b)
	}

	update(h, v, func() { autoMode = true })
	noErrors(t, h)
	if b := presentedNode(h, "root/box").bounds; b.Width != 32 || b.Height != 32 {
		t.Fatalf("auto box bounds = %v, want 32x32 (content size)", b)
	}
	// Button default ControlHeight (30) is cleared by HeightAuto(), shrinking to content + padding.
	if b := presentedNode(h, "root/btn").bounds; b.Width >= 200 || b.Height >= 60 {
		t.Fatalf("auto button bounds = %v, want smaller than 200x60", b)
	}

	// 2. D3326 Q7 guard: WidthAuto() / HeightAuto() must NOT clear default MinWidth / MinHeight
	// or Tab's default MaxWidth(220).
	defaults := &Style{}
	defaults.MinWidth(100).MinHeight(50).Width(200).Height(80)
	d := &DivElement{defaults: defaults}
	d.style.WidthAuto().HeightAuto()
	got := resolveDivStyle(d, nil, false, LightTheme(), divStyleState{}, evaluateTestDivStyle)
	if got.width.kind != lenAuto || got.height.kind != lenAuto {
		t.Fatalf("WidthAuto/HeightAuto did not set lenAuto: w=%+v h=%+v", got.width, got.height)
	}
	if got.minW != px(100) || got.minH != px(50) {
		t.Fatalf("WidthAuto/HeightAuto wrongly cleared default minW/minH: minW=%+v minH=%+v", got.minW, got.minH)
	}

	// Tab with WidthAuto() must preserve default MaxWidth(220).
	longLabel := strings.Repeat("VeryLongTabTitle ", 20)
	tabView := newView(func(*Cx) Element {
		return Div().WidthFull().Child(
			Tabs("tabs", "a").
				Add(Tab("a", longLabel)).
				TabStyle(PartStyle{Base: func(s *Style) { s.WidthAuto() }}),
		)
	})
	th := NewHeadless(tabView, HeadlessOptions{Width: 600, Height: 100, verifyIncremental: true})
	defer th.Close()
	noErrors(t, th)
	if w := presentedNode(th, "tabs/a").bounds.Width; w > 220 {
		t.Fatalf("Tab with WidthAuto() escaped default MaxWidth(220): width=%g", w)
	}
}

func TestMaxWidthNoneAndMaxHeightNone(t *testing.T) {
	// 1. Dialog with MaxWidthNone() / MaxHeightNone() can exceed bound-32.
	unbounded := false
	dlgView := newView(func(*Cx) Element {
		d := Dialog("dlg").Title("Wide").Width(500).Height(380).Content(Text("Body")).Confirm("OK", nil)
		if unbounded {
			d.MaxWidthNone().MaxHeightNone()
		}
		return Div().ID("root").SizeFull().Child(d)
	})
	h := NewHeadless(dlgView, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	if b := presentedNode(h, "root/dlg").bounds; b.Width > 368 || b.Height > 268 {
		t.Fatalf("clamped dialog bounds = %v, want <= 368x268 (bound-32)", b)
	}
	update(h, dlgView, func() { unbounded = true })
	noErrors(t, h)
	if b := presentedNode(h, "root/dlg").bounds; b.Width != 500 || b.Height != 380 {
		t.Fatalf("MaxWidthNone/MaxHeightNone dialog bounds = %v, want 500x380", b)
	}

	// 2. Tab with MaxWidthNone() removes the default 220 limit without setting fixed Width.
	longLabel := strings.Repeat("VeryLongTabTitle ", 10)
	tabView := newView(func(*Cx) Element {
		return Div().WidthFull().Child(
			Tabs("tabs", "a").
				Add(Tab("a", longLabel)).
				TabStyle(PartStyle{Base: func(s *Style) { s.MaxWidthNone() }}),
		)
	})
	th := NewHeadless(tabView, HeadlessOptions{Width: 800, Height: 100, verifyIncremental: true})
	defer th.Close()
	noErrors(t, th)
	if w := presentedNode(th, "tabs/a").bounds.Width; w <= 220 {
		t.Fatalf("Tab with MaxWidthNone() stayed clamped at %g, want > 220", w)
	}

	// 3. MaxWidthNone/MaxHeightNone must NOT clamp default MinWidth/MinHeight to 0.
	defaults := &Style{}
	defaults.MinWidth(100).MinHeight(60).MaxWidth(200).MaxHeight(120)
	d := &DivElement{defaults: defaults}
	d.style.MaxWidthNone().MaxHeightNone()
	got := resolveDivStyle(d, nil, false, LightTheme(), divStyleState{}, evaluateTestDivStyle)
	if got.maxW.kind != lenAuto || got.maxH.kind != lenAuto || got.minW != px(100) || got.minH != px(60) {
		t.Fatalf("MaxWidthNone/MaxHeightNone resolved = maxW:%+v maxH:%+v minW:%+v minH:%+v",
			got.maxW, got.maxH, got.minW, got.minH)
	}

	// 4. Sheet with MaxWidthNone() / MaxHeightNone() unlocks slideDistance beyond effMax.
	shH := Sheet("sh_h").Edge(SheetEdgeEnd).MaxSize(240).Width(360).MaxWidthNone().Child(Text("Wide sheet"))
	if dist := shH.slideDistance(true, 240, 0, 240, 500); dist != 360 {
		t.Fatalf("horizontal Sheet MaxWidthNone slideDistance = %v, want 360", dist)
	}
	shV := Sheet("sh_v").Edge(SheetEdgeBottom).MaxSize(180).Height(280).MaxHeightNone().Child(Text("Tall sheet"))
	if dist := shV.slideDistance(false, 180, 0, 180, 400); dist != 280 {
		t.Fatalf("vertical Sheet MaxHeightNone slideDistance = %v, want 280", dist)
	}
	// Clamped to axisBound when resolved exceeds viewport.
	shBig := Sheet("sh_big").Edge(SheetEdgeEnd).MaxSize(240).Width(700).MaxWidthNone()
	if dist := shBig.slideDistance(true, 240, 0, 240, 500); dist != 500 {
		t.Fatalf("horizontal Sheet MaxWidthNone clamped to axisBound = %v, want 500", dist)
	}

	// 5. MaxWidth(+Inf) and MaxHeight(+Inf) remain layout errors mentioning MaxWidthNone / MaxHeightNone.
	inf := float32(math.Inf(1))
	for _, tc := range []struct {
		name string
		el   func() Element
		want string
	}{
		{"max_width_inf", func() Element { return Div().MaxWidth(inf) }, "MaxWidthNone"},
		{"max_height_inf", func() Element { return Div().MaxHeight(inf) }, "MaxHeightNone"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			eh := NewHeadless(newView(func(*Cx) Element { return tc.el() }), HeadlessOptions{Width: 200, Height: 100})
			defer eh.Close()
			errs := eh.Errors()
			if len(errs) == 0 || !strings.Contains(errs[0].Error(), tc.want) {
				t.Fatalf("%s errors = %v, want error mentioning %q", tc.name, errs, tc.want)
			}
		})
	}
}

func TestContrastRatioHelper(t *testing.T) {
	t.Parallel()
	if got := contrastRatio(Black, White); math.Abs(got-21.0) > 1e-6 {
		t.Fatalf("contrastRatio(Black, White) = %v, want 21", got)
	}
	if got := contrastRatio(RGB(0x2864cc), RGB(0x2864cc)); math.Abs(got-1.0) > 1e-6 {
		t.Fatalf("contrastRatio(same, same) = %v, want 1", got)
	}
	if got := contrastRatio(RGBA(0x000000, 0), White); math.Abs(got-1.0) > 1e-6 {
		t.Fatalf("contrastRatio(transparent, White) = %v, want 1", got)
	}
	halfWhite := RGBA(0xffffff, 0.5)
	expected := contrastRatio(blendColorOver(halfWhite, Black), Black)
	if got := contrastRatio(halfWhite, Black); math.Abs(got-expected) > 1e-6 {
		t.Fatalf("contrastRatio(halfWhite, Black) = %v, want %v", got, expected)
	}
	// Translucent overlay compositing keeps Text readable over Selection on both themes.
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		for _, base := range []struct {
			name string
			bg   Color
		}{
			{"background", tc.th.Background},
			{"surface", tc.th.Surface},
		} {
			sel := blendColorOver(tc.th.Selection, base.bg)
			if got := contrastRatio(tc.th.Text, sel); got < 4.5 {
				t.Fatalf("%s Text over %s+Selection contrast = %.2f < 4.5", tc.name, base.name, got)
			}
		}
	}
}

func TestHighContrastSystemAccentStates(t *testing.T) {
	for _, ap := range []Appearance{AppearanceLight, AppearanceDark} {
		for _, forced := range []bool{false, true} {
			for _, accent := range []Color{White, RGB(0xfffdf0), RGB(0xffff00), Black, RGB(0x007aff)} {
				th := ThemeForPreferences(SystemPreferences{
					Appearance: ap, HighContrast: !forced, ForcedColors: forced,
					HasAccentColor: true, AccentColor: accent,
				})
				for _, bg := range []Color{th.Surface, th.Background} {
					if contrastRatio(th.Selection, bg) < 3 || contrastRatio(th.AccentFill, bg) < 3 {
						t.Errorf("appearance=%v forced=%v accent=%v: selection %.2f, fill %.2f, want >= 3",
							ap, forced, accent, contrastRatio(th.Selection, bg), contrastRatio(th.AccentFill, bg))
					}
				}
				if !selectionContrastOK(th, th.Selection) || contrastRatio(th.AccentText, th.AccentFill) < 7 {
					t.Errorf("appearance=%v forced=%v accent=%v: unreadable text on selection or fill", ap, forced, accent)
				}
			}
		}
	}
}

func TestDarkThemeLinkContrastOnElevatedSurfaces(t *testing.T) {
	for _, th := range []*Theme{
		DarkTheme(),
		ThemeForPreferences(SystemPreferences{Appearance: AppearanceDark, HasAccentColor: true, AccentColor: Black}),
	} {
		backgrounds := []Color{th.Background, th.Surface}
		for _, level := range []Elevation{ElevationRaised, ElevationFloating, ElevationModal} {
			backgrounds = append(backgrounds, resolveElevation((&Style{}).Elevation(level), th, false).bg)
		}
		for _, bg := range backgrounds {
			if r := contrastRatio(th.Accent, bg); r < 4.5 {
				t.Errorf("link %v on %v: contrast %.2f, want >= 4.5", th.Accent, bg, r)
			}
		}
	}
}

func TestThemeWCAGAAContrastAndFillRoleSeparation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		th   *Theme
	}{
		{"light", LightTheme()},
		{"dark", DarkTheme()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := tc.th
			fgColors := []struct {
				name  string
				color Color
			}{
				{"Text", th.Text},
				{"TextMuted", th.TextMuted},
				{"Accent", th.Accent},
				{"linkHover", linkHoverColor(th)},
				{"Danger", th.Danger},
				{"Success", th.Success},
				{"Warning", th.Warning},
			}
			for _, bg := range []struct {
				name  string
				color Color
			}{
				{"Background", th.Background},
				{"Surface", th.Surface},
			} {
				for _, fg := range fgColors {
					if r := contrastRatio(fg.color, bg.color); r < 4.5 {
						t.Errorf("%s/%s on %s contrast = %.2f < 4.5 (fg=%v bg=%v)",
							tc.name, fg.name, bg.name, r, fg.color, bg.color)
					}
				}
			}

			for _, bg := range []struct {
				name  string
				color Color
			}{
				{"SurfaceHover", th.SurfaceHover},
				{"SurfaceActive", th.SurfaceActive},
			} {
				for _, fg := range []struct {
					name  string
					color Color
				}{
					{"Text", th.Text},
					{"Danger", th.Danger},
				} {
					if r := contrastRatio(fg.color, bg.color); r < 4.5 {
						t.Errorf("%s/%s on %s contrast = %.2f < 4.5 (fg=%v bg=%v)",
							tc.name, fg.name, bg.name, r, fg.color, bg.color)
					}
				}
			}

			for _, surface := range []struct {
				name  string
				color Color
			}{
				{"Background", th.Background},
				{"Surface", th.Surface},
			} {
				selBg := blendColorOver(th.Selection, surface.color)
				if r := contrastRatio(th.Text, selBg); r < 4.5 {
					t.Errorf("%s/Text on Selection/%s contrast = %.2f < 4.5", tc.name, surface.name, r)
				}
				baseSurface := blendColorOver(th.Surface, th.Background)
				for _, alpha := range []float32{0.12, 0.16} {
					dangerTint := blendColorOver(th.Danger.WithAlpha(alpha), surface.color)
					if r := contrastRatio(th.Danger, dangerTint); r < 4.5 {
						t.Errorf("%s/Danger on Danger@%.2f/%s contrast = %.2f < 4.5",
							tc.name, alpha, surface.name, r)
					}
					dangerChecked := blendColorOver(th.Danger.WithAlpha(alpha), baseSurface)
					overSel := blendColorOver(dangerChecked, selBg)
					if r := contrastRatio(th.Danger, overSel); r < 4.5 {
						t.Errorf("%s/Danger on checked Danger@%.2f over Selection/%s contrast = %.2f < 4.5",
							tc.name, alpha, surface.name, r)
					}
				}
			}

			solidPairs := []struct {
				name   string
				fg, bg Color
			}{
				{"AccentText/AccentFill", th.AccentText, th.AccentFill},
				{"AccentText/AccentHover", th.AccentText, th.AccentHover},
				{"AccentText/AccentActive", th.AccentText, th.AccentActive},
				{"DangerText/DangerFill", th.DangerText, th.DangerFill},
				{"DangerText/DangerHover", th.DangerText, th.DangerHover},
				{"DangerText/DangerActive", th.DangerText, th.DangerActive},
				{"White/SuccessFill", White, th.SuccessFill},
				{"White/WarningFill", White, th.WarningFill},
			}
			for _, p := range solidPairs {
				if r := contrastRatio(p.fg, p.bg); r < 4.5 {
					t.Errorf("%s/%s contrast = %.2f < 4.5 (fg=%v bg=%v)",
						tc.name, p.name, r, p.fg, p.bg)
				}
			}
		})
	}
}

func TestSixSolidControlsUseAccentFillNotAccent(t *testing.T) {
	custom := DarkTheme()
	custom.Accent = RGB(0x66aaff)
	custom.AccentFill = RGB(0x1144aa)
	custom.Danger = RGB(0xff8888)
	custom.DangerFill = RGB(0xaa1122)
	custom.DangerHover = RGB(0xcc2233)

	day := DateOf(2026, time.May, 12)
	endDay := DateOf(2026, time.May, 14)

	v := newView(func(*Cx) Element {
		return Div().ID("root").Row().Gap(16).Child(
			Div().Column().Gap(6).Child(
				Button("btn", "Primary").Primary(),
				Checkbox("cb", true).Text("Checked"),
				Checkbox("cb-mix", false).Mixed(true).Text("Mixed"),
				Checkbox("sw", true).Switch().Text("Switch"),
				RadioGroup("rg", "a").Child(Radio("rad", "a").Text("Radio")),
				Segmented("seg", "a").Option("a", "A").Option("b", "B"),
				Rich(Span("Visit "), Span("docs").Link(func(*Cx) {})).ID("rich"),
			),
			Div().Column().Gap(6).Child(
				Calendar("cal", day),
				RangeCalendar("rc", DateRangeOf(day, endDay)),
				RangeCalendar("rc-warn", DateRangeOf(day, endDay)).MaxSpan(3),
			),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 1100, Height: 1000, verifyIncremental: true})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(custom) })
	noErrors(t, h)

	if bg := presentedNode(h, "root/btn").style.bg; bg != custom.AccentFill {
		t.Errorf("Button.Primary bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/cb").children[0].style.bg; bg != custom.AccentFill {
		t.Errorf("Checkbox checked bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/cb-mix").children[0].style.bg; bg != custom.AccentFill {
		t.Errorf("Checkbox mixed bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/sw").children[0].style.bg; bg != custom.AccentFill {
		t.Errorf("Switch on track bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/rg/rad").children[0].style.bg; bg != custom.AccentFill {
		t.Errorf("Radio checked dot bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/seg/a").style.bg; bg != custom.AccentFill {
		t.Errorf("Segmented selected bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/cal/grid/2026-05-12").style.bg; bg != custom.AccentFill {
		t.Errorf("Calendar selected cell bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}
	if bg := presentedNode(h, "root/rc/grid/2026-05-12").style.bg; bg != custom.AccentFill {
		t.Errorf("RangeCalendar endpoint bg = %v, want AccentFill %v", bg, custom.AccentFill)
	}

	must(t, h.Click("root/rc-warn/grid/2026-05-12"))
	must(t, h.Hover("root/rc-warn/grid/2026-05-20"))
	if warnCell := presentedNode(h, "root/rc-warn/grid/2026-05-12"); warnCell.style.bg != custom.DangerFill || warnCell.ts.color != custom.DangerText {
		t.Errorf("RangeCalendar spanWarn endpoint = (bg:%v, text:%v), want (%v, %v)", warnCell.style.bg, warnCell.ts.color, custom.DangerFill, custom.DangerText)
	}

	must(t, h.Hover("root/rich/link0"))
	h.do(func() {
		f := h.w.presented
		b := &builder{w: h.w, f: f, th: custom}
		if got := b.spanColor(f.byID.get("root/rich"), 1, 1); got == toSceneColor(custom.AccentHover, 1) || got != toSceneColor(linkHoverColor(custom), 1) {
			t.Errorf("hovered Rich link color = %+v, want linkHoverColor %+v (not AccentHover %+v)",
				got, toSceneColor(linkHoverColor(custom), 1), toSceneColor(custom.AccentHover, 1))
		}
	})
}
