package ui

import (
	"fmt"
	"math"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type coreOnlyPrefPlatform struct {
	platform.Platform
	dark    bool
	motion  platform.MotionMode
	dbl     time.Duration
	changed func()
}

func (p *coreOnlyPrefPlatform) DarkAppearance() bool           { return p.dark }
func (p *coreOnlyPrefPlatform) WatchAppearance(changed func()) { p.changed = changed }
func (p *coreOnlyPrefPlatform) MotionMode(force bool) platform.MotionMode {
	if force {
		return platform.MotionWithoutMovement
	}
	return p.motion
}
func (p *coreOnlyPrefPlatform) DoubleClickInterval() time.Duration { return p.dbl }

type sourcePrefPlatform struct {
	platform.Platform
	snap    platform.SystemPreferencesSnapshot
	changed func()
}

func (p *sourcePrefPlatform) DarkAppearance() bool                                  { return p.snap.Dark }
func (p *sourcePrefPlatform) WatchAppearance(func())                                {}
func (p *sourcePrefPlatform) MotionMode(bool) platform.MotionMode                   { return p.snap.MotionMode }
func (p *sourcePrefPlatform) DoubleClickInterval() time.Duration                    { return p.snap.DoubleClickInterval }
func (p *sourcePrefPlatform) SystemPreferences() platform.SystemPreferencesSnapshot { return p.snap }
func (p *sourcePrefPlatform) WatchSystemPreferences(changed func())                 { p.changed = changed }

func TestSystemPreferencesNormalization(t *testing.T) {
	nan32 := float32(math.NaN())
	inf32 := float32(math.Inf(1))

	got := normalizeSystemPreferences(SystemPreferences{
		Appearance:          Appearance(99),
		AccentColor:         Color{R: -0.5, G: 2.0, B: nan32, A: 0.25},
		HasAccentColor:      true,
		TextScale:           nan32,
		DoubleClickInterval: 10 * time.Millisecond,
		DragThreshold:       inf32,
		CaretBlinkInterval:  -5 * time.Millisecond,
	})
	if got.Appearance != AppearanceLight {
		t.Errorf("invalid appearance = %v, want light", got.Appearance)
	}
	if !got.HasAccentColor || got.AccentColor != (Color{R: 0, G: 1, B: 0, A: 1}) {
		t.Errorf("normalized accent = (%+v, has=%v)", got.AccentColor, got.HasAccentColor)
	}
	if got.TextScale != 1.0 {
		t.Errorf("NaN TextScale = %v, want 1.0", got.TextScale)
	}
	if got.DoubleClickInterval != 100*time.Millisecond {
		t.Errorf("clamped low DoubleClickInterval = %v, want 100ms", got.DoubleClickInterval)
	}
	if got.DragThreshold != 4.0 {
		t.Errorf("Inf DragThreshold = %v, want 4.0", got.DragThreshold)
	}
	if got.CaretBlinkInterval != 0 {
		t.Errorf("negative CaretBlinkInterval = %v, want 0 (steady)", got.CaretBlinkInterval)
	}

	hi := normalizeSystemPreferences(SystemPreferences{
		AccentColor:         Color{R: 0.3, G: 0.5, B: 0.7, A: 1},
		HasAccentColor:      false,
		TextScale:           9.0,
		DoubleClickInterval: 8 * time.Second,
		DragThreshold:       200,
		CaretBlinkInterval:  12 * time.Second,
	})
	if hi.AccentColor != (Color{}) || hi.TextScale != 4.0 || hi.DoubleClickInterval != 2*time.Second ||
		hi.DragThreshold != 64.0 || hi.CaretBlinkInterval != 5*time.Second {
		t.Errorf("upper clamp mismatch: %+v", hi)
	}

	low := normalizeSystemPreferences(SystemPreferences{
		TextScale:          0.1,
		DragThreshold:      0.2,
		CaretBlinkInterval: 20 * time.Millisecond,
	})
	if low.TextScale != 0.5 || low.DragThreshold != 1.0 || low.CaretBlinkInterval != 100*time.Millisecond {
		t.Errorf("lower clamp mismatch: %+v", low)
	}

	fromSnap := snapshotToPreferences(platform.SystemPreferencesSnapshot{
		Dark:                true,
		AccentRGBA:          [4]float32{0.2, 0.4, 0.8, 0.5},
		HasAccent:           true,
		MotionMode:          platform.MotionWithoutMovement,
		TextScale:           1.25,
		DoubleClickInterval: 0,
		DragThreshold:       6,
		CaretBlinkInterval:  -1,
		HasFullKeyboard:     false,
		FullKeyboardAccess:  false,
	})
	if fromSnap.Appearance != AppearanceDark || !fromSnap.ReducedMotion ||
		fromSnap.CaretBlinkInterval != defaultCaretBlinkInterval ||
		!fromSnap.FullKeyboardAccess || fromSnap.DoubleClickInterval != 500*time.Millisecond ||
		fromSnap.AccentColor != (Color{R: 0.2, G: 0.4, B: 0.8, A: 1}) {
		t.Errorf("snapshotToPreferences mismatch: %+v", fromSnap)
	}
	fkaOff := snapshotToPreferences(platform.SystemPreferencesSnapshot{
		HasFullKeyboard:    true,
		FullKeyboardAccess: false,
		CaretBlinkInterval: 0,
	})
	if fkaOff.FullKeyboardAccess || fkaOff.CaretBlinkInterval != 0 {
		t.Errorf("explicit macOS FKA false / steady blink mismatch: %+v", fkaOff)
	}
}

func TestSystemPreferencesPlatformFallbackAndSource(t *testing.T) {
	core := &coreOnlyPrefPlatform{dark: false, motion: platform.MotionFull, dbl: 320 * time.Millisecond}
	a := newApp(core, nil)
	a.watchSystemPreferences()
	if got := a.SystemPreferences(); got.Appearance != AppearanceLight || got.DoubleClickInterval != 320*time.Millisecond ||
		got.TextScale != 1.0 || got.DragThreshold != 4.0 || !got.FullKeyboardAccess {
		t.Fatalf("core fallback initial prefs = %+v", got)
	}
	changes := 0
	a.OnSystemPreferencesChange(func(SystemPreferences) { changes++ })
	core.dark = true
	core.motion = platform.MotionWithoutMovement
	core.changed()
	if changes != 1 || a.SystemPreferences().Appearance != AppearanceDark || !a.ReducedMotion() ||
		a.theme.Background != DarkTheme().Background {
		t.Fatalf("core fallback update failed: changes=%d prefs=%+v reduced=%v themeBg=%v",
			changes, a.SystemPreferences(), a.ReducedMotion(), a.theme.Background)
	}

	srcPlat := &sourcePrefPlatform{
		snap: platform.SystemPreferencesSnapshot{
			Dark:                true,
			AccentRGBA:          [4]float32{0.9, 0.2, 0.3, 1},
			HasAccent:           true,
			MotionMode:          platform.MotionInstant,
			HighContrast:        true,
			TextScale:           1.5,
			DoubleClickInterval: 280 * time.Millisecond,
			DragThreshold:       9,
			CaretBlinkInterval:  0,
			HasFullKeyboard:     true,
			FullKeyboardAccess:  false,
			ScreenReaderActive:  true,
		},
	}
	a2 := newApp(srcPlat, nil)
	a2.watchSystemPreferences()
	p2 := a2.SystemPreferences()
	if p2.Appearance != AppearanceDark || !p2.HasAccentColor || !p2.HighContrast ||
		p2.TextScale != 1.5 || p2.DoubleClickInterval != 280*time.Millisecond ||
		p2.DragThreshold != 9 || p2.CaretBlinkInterval != 0 || p2.FullKeyboardAccess || !p2.ScreenReaderActive {
		t.Fatalf("SystemPreferencesSource initial read = %+v", p2)
	}
}

func TestSystemPreferencesSingleFieldInvalidationAndZeroBuildPaint(t *testing.T) {
	var buildsA, buildsB, buildsC, deriveComputes int

	vA := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			buildsA++
		}
		return Text(fmt.Sprintf("hc:%v", cx.HighContrast())).ID("a-txt")
	})
	vB := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			buildsB++
		}
		return Text(fmt.Sprintf("ts:%.2f", cx.TextScale())).ID("b-txt")
	})

	// Build a single app root containing A, B, and unsubscribed C with BgFrom + Derive.
	var accentCard *Derived[string]
	var appPtr *App
	var root View
	root = newView(func(cx *Cx) Element {
		if appPtr == nil {
			appPtr = cx.App()
			accentSrc := appPtr.PreferenceSources().AccentColor
			accentCard = Derive(func(at ReadContext) string {
				deriveComputes++
				c := accentSrc.Get(at)
				return fmt.Sprintf("accent:%.2f,%.2f", c.R, c.A)
			})
		}
		sources := appPtr.PreferenceSources()
		vC := Div().ID("c").Child(
			Div().ID("c-swatch").Size(32).BackgroundFrom(sources.AccentColor),
			TextFrom(accentCard).ID("c-derived"),
		)
		if !cx.w.rechecking {
			buildsC++
		}
		return Div().ID("root").Column().Child(
			Embed(vA),
			Embed(vB),
			vC,
		)
	})

	buildsA, buildsB, buildsC, deriveComputes = 0, 0, 0, 0
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })
	// Lock theme so HighContrast/AccentColor changes isolate per-field invalidation cleanly.
	h.Run(func(a *App) { a.SetTheme(LightTheme()) })
	noErrors(t, h)

	a0, b0, c0, d0 := buildsA, buildsB, buildsC, deriveComputes

	// 1. Changing unsubscribed fields (ReducedTransparency, BoldText, ScreenReaderActive) causes 0 rebuilds.
	h.SetSystemPreferences(SystemPreferences{
		Appearance:          AppearanceLight,
		ReducedTransparency: true,
		BoldText:            true,
		ScreenReaderActive:  true,
		TextScale:           1.0,
	})
	noErrors(t, h)
	if !verifyNotify && (buildsA != a0 || buildsB != b0 || buildsC != c0 || deriveComputes != d0) {
		t.Fatalf("unrelated preference change caused rebuilds: A=%d->%d B=%d->%d C=%d->%d D=%d->%d",
			a0, buildsA, b0, buildsB, c0, buildsC, d0, deriveComputes)
	}

	// 2. Changing HighContrast invalidates ONLY vA.
	h.SetSystemPreferences(SystemPreferences{
		Appearance:   AppearanceLight,
		HighContrast: true,
		TextScale:    1.0,
	})
	noErrors(t, h)
	if !verifyNotify && (buildsA != a0+1 || buildsB != b0 || buildsC != c0) {
		t.Fatalf("HighContrast should rebuild only vA: A=%d->%d B=%d->%d C=%d->%d",
			a0, buildsA, b0, buildsB, c0, buildsC)
	}

	// 3. Changing AccentColor updates BgFrom + Derive/TextFrom with ZERO Render rebuilds of C/vA/vB.
	a1 := buildsA
	redAccent := RGB(0xe02030)
	h.SetSystemPreferences(SystemPreferences{
		Appearance:     AppearanceLight,
		HighContrast:   true,
		HasAccentColor: true,
		AccentColor:    redAccent,
		TextScale:      1.0,
	})
	noErrors(t, h)
	if !verifyNotify && (buildsA != a1 || buildsB != b0 || buildsC != c0) {
		t.Fatalf("AccentColor reactive BgFrom/TextFrom triggered unexpected Render rebuilds: A=%d->%d B=%d->%d C=%d->%d",
			a1, buildsA, b0, buildsB, c0, buildsC)
	}
	if deriveComputes <= d0 {
		t.Fatalf("Derive reading AccentColor did not recompute: %d -> %d", d0, deriveComputes)
	}
	var foundAccentQuad bool
	wantQuadFill := toSceneColor(redAccent, 1)
	h.do(func() {
		for _, q := range h.w.presented.scene.Quads {
			if q.Fill == wantQuadFill {
				foundAccentQuad = true
				break
			}
		}
	})
	if !foundAccentQuad {
		t.Fatalf("BgFrom(AccentColor) painted quads did not include %v", wantQuadFill)
	}
	if n := presentedNode(h, "root/c/c-derived"); n == nil || n.text != fmt.Sprintf("accent:%.2f,1.00", redAccent.R) {
		t.Fatalf("TextFrom(Derive(AccentColor)) text = %q", n.text)
	}
}

func TestPreferencesHighContrastElevation(t *testing.T) {
	h := headless(t, newView(func(*Cx) Element {
		return Div().Padding(12).Child(Div().ID("card").Size(80).Elevation(ElevationModal))
	}))
	checkElevation := func(path string, hc bool) {
		h.do(func() {
			f, th := h.w.presented, h.app.theme
			if th.HighContrast != hc || (len(f.scene.Shadows) == 0) != hc {
				t.Errorf("%s: high contrast=%v, theme flag=%v shadows=%d", path, hc, th.HighContrast, len(f.scene.Shadows))
			}
			if hc {
				q, ok := findNodeQuad(f.scene, f.byID.get("card").bounds, h.w.scale)
				if !ok || q.BorderWidth != 1 || Color(q.BorderColor) != th.BorderStrong {
					t.Errorf("%s: missing 1 px strong outline: %+v", path, q)
				}
			}
		})
		noErrors(t, h)
	}
	for _, prefs := range []SystemPreferences{
		{HighContrast: true},
		{Appearance: AppearanceDark, ForcedColors: true},
		{},
	} {
		hc := prefs.HighContrast || prefs.ForcedColors
		if got := ThemeForPreferences(prefs).HighContrast; got != hc {
			t.Fatalf("ThemeForPreferences(%+v).HighContrast = %v, want %v", prefs, got, hc)
		}
		h.SetSystemPreferences(prefs)
		checkElevation("system preferences", hc)
		h.Run(func(a *App) { a.SetTheme(LightTheme()) })
		checkElevation("custom theme", false)
		h.Run(func(a *App) { a.SetTheme(nil) })
		checkElevation("SetTheme(nil)", hc)
	}
}

func TestSystemPreferencesDefaultThemeAutoFollowAndWCAG(t *testing.T) {
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Background(cx.Theme().Background).Child(
			Text("hello").ID("txt"),
			Button("btn", "Go").Primary(),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Starts Light automatically.
	if bg := h.App().theme.Background; bg != LightTheme().Background {
		t.Fatalf("initial auto theme bg = %v, want LightTheme", bg)
	}

	// Switches to Dark automatically without SetTheme.
	h.SetSystemPreferences(SystemPreferences{Appearance: AppearanceDark})
	noErrors(t, h)
	if bg := h.App().theme.Background; bg != DarkTheme().Background {
		t.Fatalf("auto dark bg = %v, want DarkTheme", bg)
	}

	// Custom theme locks out system updates.
	custom := LightTheme()
	custom.Background = RGB(0x112233)
	h.Run(func(a *App) { a.SetTheme(custom) })
	h.SetSystemPreferences(SystemPreferences{Appearance: AppearanceLight, HighContrast: true})
	noErrors(t, h)
	if bg := h.App().theme.Background; bg != custom.Background {
		t.Fatalf("custom theme was overwritten: got %v, want %v", bg, custom.Background)
	}

	// SetTheme(nil) restores auto-following immediately.
	h.Run(func(a *App) { a.SetTheme(nil) })
	noErrors(t, h)
	if h.App().theme.BorderStrong != RGB(0x000000) || h.App().theme.Background != RGB(0xffffff) {
		t.Fatalf("SetTheme(nil) did not restore high-contrast light theme: bg=%v border=%v",
			h.App().theme.Background, h.App().theme.BorderStrong)
	}

	// WCAG 2.2 AA contrast gate across extreme OS accent colors x Light/Dark x HC/ForcedColors.
	accents := []Color{
		RGB(0x000000), RGB(0xffffff), RGB(0xffd60a), RGB(0x00ffff),
		RGB(0xff2d20), RGB(0x007aff), RGB(0x6b21a8), RGB(0x808080),
		RGB(0x22c55e), RGB(0xf97316),
	}
	for _, ap := range []Appearance{AppearanceLight, AppearanceDark} {
		for _, hc := range []bool{false, true} {
			for _, fc := range []bool{false, true} {
				for _, acc := range accents {
					p := SystemPreferences{
						Appearance:     ap,
						HasAccentColor: true,
						AccentColor:    acc,
						HighContrast:   hc,
						ForcedColors:   fc,
					}
					th := ThemeForPreferences(p)
					for _, bg := range []Color{th.Background, th.Surface} {
						for _, fg := range []struct {
							name string
							c    Color
						}{
							{"Text", th.Text},
							{"TextMuted", th.TextMuted},
							{"Accent", th.Accent},
							{"linkHover", linkHoverColor(th)},
							{"Danger", th.Danger},
							{"Success", th.Success},
							{"Warning", th.Warning},
						} {
							if r := contrastRatio(fg.c, bg); r < 4.5 {
								t.Fatalf("ap=%v hc=%v fc=%v acc=%v: %s contrast=%.2f < 4.5", ap, hc, fc, acc, fg.name, r)
							}
						}
						selBg := blendColorOver(th.Selection, bg)
						if r := contrastRatio(th.Text, selBg); r < 4.5 {
							t.Fatalf("ap=%v hc=%v acc=%v: Text over Selection contrast=%.2f < 4.5", ap, hc, acc, r)
						}
						baseSurface := blendColorOver(th.Surface, th.Background)
						for _, alpha := range []float32{0.12, 0.16} {
							dangerChecked := blendColorOver(th.Danger.WithAlpha(alpha), baseSurface)
							overSel := blendColorOver(dangerChecked, selBg)
							if r := contrastRatio(th.Danger, overSel); r < 4.5 {
								t.Fatalf("ap=%v hc=%v acc=%v: Danger over Selection contrast=%.2f < 4.5", ap, hc, acc, r)
							}
						}
					}
					for _, pair := range []struct {
						name   string
						fg, bg Color
					}{
						{"AccentText/AccentFill", th.AccentText, th.AccentFill},
						{"AccentText/AccentHover", th.AccentText, th.AccentHover},
						{"AccentText/AccentActive", th.AccentText, th.AccentActive},
						{"DangerText/DangerFill", th.DangerText, th.DangerFill},
					} {
						if r := contrastRatio(pair.fg, pair.bg); r < 4.5 {
							t.Fatalf("ap=%v hc=%v acc=%v: %s contrast=%.2f < 4.5", ap, hc, acc, pair.name, r)
						}
					}
				}
			}
		}
	}
}

func TestTextScaleLayoutControlsRichAndExemptions(t *testing.T) {
	var renderCount int
	var canvasMeasuredAt1, canvasMeasuredAt2 float32
	var canvasSrcScale float32
	listItems := Slice([]string{"Row Alpha", "Row Beta"}, func(s string) string { return s })
	selIdx := 0

	root := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renderCount++
		}
		textScaleSrc := cx.App().PreferenceSources().TextScale
		return Div().ID("root").Column().AlignItems(Start).Gap(4).Padding(8).Child(
			Text("Scalable").ID("plain"),
			Rich(Span("Base "), Span("Large").FontSize(20)).ID("rich"),
			Button("btn", "Action"),
			TextField("tf", "Hello"),
			SelectStrings("sel", []string{"One", "Two"}).SelectedKey([]string{"One", "Two"}[selIdx]).OnSelect(func(_ *Cx, _ string, item string) {
				selIdx = slices.Index([]string{"One", "Two"}, item)
			}),
			Segmented("seg", "a").Option("a", "First").Option("b", "Second"),
			NumberField("num", 42),
			DateField("df", DateOf(2026, time.May, 12)),
			DateRangeField("drf", DateRange{Start: DateOf(2026, time.May, 1), End: DateOf(2026, time.May, 9)}),
			ColorField("cf", RGB(0x2864cc)),
			Icon(IconSearch).ID("ico"),
			Canvas(func(p *Painter) {
				ts := textScaleSrc.Get(p)
				canvasSrcScale = ts
				w, _ := p.MeasureText("CanvasLabel", TextStyle{Size: 12})
				if ts == 1 {
					canvasMeasuredAt1 = w
				} else {
					canvasMeasuredAt2 = w
				}
				p.DrawText(0, 0, "CanvasLabel", TextStyle{Size: 12})
			}).ID("cv").Width(120).Height(24),
			Div().ID("fixed-box").Column().TextScaleFixed(true).Child(
				Text("Fixed").ID("fixed-txt"),
				Button("fixed-btn", "FixedBtn"),
				DateField("fixed-df", DateOf(2026, time.May, 12)),
				WithTheme(DarkTheme(), func(*Cx) Element {
					return Text("FixedInWithTheme").ID("fixed-themed")
				}),
				Div().TextScaleFixed(false).Child(
					Text("UnfixedChild").ID("unfixed-txt"),
				),
			),
			List("lst", listItems, func(_ *Cx, s string, _ int) Element {
				return Text(s).ID("ltxt")
			}).EstimatedRowHeight(20).Width(200).Height(100),
		)
	})

	h := NewHeadless(root, HeadlessOptions{Width: 600, Height: 800, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })
	if !verifyNotify && renderCount != 1 {
		t.Fatalf("initial renderCount = %d, want 1", renderCount)
	}

	// Baseline TextScale == 1.0 preserves ControlHeight == 30 across built-in controls.
	for _, id := range []string{"root/btn", "root/tf", "root/sel", "root/seg", "root/num", "root/cf"} {
		if b := presentedNode(h, id).bounds; b.Height != 30 {
			t.Fatalf("%s height at TextScale=1.0 = %v, want 30", id, b.Height)
		}
	}
	basePlainH := presentedNode(h, "root/plain").bounds.Height
	baseRichH := presentedNode(h, "root/rich").bounds.Height
	baseIconSz := presentedNode(h, "root/ico").bounds
	var baseFixedParaH, baseThemedFixedParaH float32
	h.do(func() {
		baseFixedParaH = h.w.presented.byID.get("root/fixed-box/fixed-txt").para.Height
		baseThemedFixedParaH = h.w.presented.byID.get("root/fixed-box/fixed-themed").para.Height
	})
	baseDateSegW := presentedNode(h, "root/df/year").bounds.Width
	baseFixedDateSegW := presentedNode(h, "root/fixed-box/fixed-df/year").bounds.Width
	var baseListRowH float32
	h.do(func() {
		baseListRowH = h.w.presented.byID.get("root/lst").list.rows.h[0]
	})

	// Increase TextScale to 2.0: unsubscribed root Render must NOT be re-invoked!
	h.SetSystemPreferences(SystemPreferences{TextScale: 2.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	if !verifyNotify && renderCount != 1 {
		t.Fatalf("unsubscribed root Render ran on TextScale change: renderCount=%d", renderCount)
	}

	// n.ts.size remains logical (unscaled), while visual paragraphs and controls expand without clipping.
	h.do(func() {
		pn := h.w.presented.byID.get("root/plain")
		if pn.ts.size != LightTheme().FontSize {
			t.Fatalf("n.ts.size mutated to %v, want logical %v", pn.ts.size, LightTheme().FontSize)
		}
		if pn.para != nil && pn.bounds.Height+0.5 < pn.para.Height/h.w.scale {
			t.Fatalf("text clipped: node height %v < paragraph height %v", pn.bounds.Height, pn.para.Height/h.w.scale)
		}
	})
	h2Height := presentedNode(h, "root/plain").bounds.Height
	if h2Height <= basePlainH*1.5 {
		t.Fatalf("Text height did not scale at 2.0: base=%v now=%v", basePlainH, h2Height)
	}
	if r2 := presentedNode(h, "root/rich").bounds.Height; r2 <= baseRichH*1.5 {
		t.Fatalf("Rich height did not scale at 2.0: base=%v now=%v", baseRichH, r2)
	}
	for _, id := range []string{"root/btn", "root/tf", "root/sel", "root/num", "root/cf"} {
		if b := presentedNode(h, id).bounds; b.Height <= 30 {
			t.Fatalf("%s height at TextScale=2.0 = %v, want > 30 (MinHeight)", id, b.Height)
		}
	}
	if w2 := presentedNode(h, "root/df/year").bounds.Width; w2 <= baseDateSegW*1.5 {
		t.Fatalf("DateField year segment width did not scale: base=%v now=%v", baseDateSegW, w2)
	}
	var listRowH2 float32
	h.do(func() {
		listRowH2 = h.w.presented.byID.get("root/lst").list.rows.h[0]
	})
	if listRowH2 <= baseListRowH*1.5 {
		t.Fatalf("List row height did not re-measure at TextScale=2.0: base=%v now=%v", baseListRowH, listRowH2)
	}

	// Exemptions: Icon (dimensions stay unscaled even as sibling rows push Y), Canvas custom Painter text, and TextScaleFixed subtrees.
	if ico := presentedNode(h, "root/ico").bounds; ico.Width != baseIconSz.Width || ico.Height != baseIconSz.Height {
		t.Fatalf("Icon size changed at TextScale=2.0: %vx%v -> %vx%v", baseIconSz.Width, baseIconSz.Height, ico.Width, ico.Height)
	}
	if canvasSrcScale != 2.0 || canvasMeasuredAt1 == 0 || canvasMeasuredAt2 != canvasMeasuredAt1 {
		t.Fatalf("Canvas Painter.MeasureText was affected by TextScale: src=%v 1.0=%v 2.0=%v", canvasSrcScale, canvasMeasuredAt1, canvasMeasuredAt2)
	}
	var fixedParaH2, themedFixedParaH2, unfixedParaH2 float32
	h.do(func() {
		fixedParaH2 = h.w.presented.byID.get("root/fixed-box/fixed-txt").para.Height
		themedFixedParaH2 = h.w.presented.byID.get("root/fixed-box/fixed-themed").para.Height
		unfixedParaH2 = h.w.presented.byID.get("root/fixed-box/unfixed-txt").para.Height
	})
	if fixedParaH2 != baseFixedParaH {
		t.Fatalf("TextScaleFixed(true) text scaled: para.Height %v -> %v", baseFixedParaH, fixedParaH2)
	}
	if themedFixedParaH2 != baseThemedFixedParaH {
		t.Fatalf("TextScaleFixed(true) inside WithTheme scaled: para.Height %v -> %v", baseThemedFixedParaH, themedFixedParaH2)
	}
	if fb := presentedNode(h, "root/fixed-box/fixed-btn").bounds.Height; fb != 30 {
		t.Fatalf("TextScaleFixed(true) Button height = %v, want 30", fb)
	}
	if fdw := presentedNode(h, "root/fixed-box/fixed-df/year").bounds.Width; fdw != baseFixedDateSegW {
		t.Fatalf("TextScaleFixed(true) DateField segment width changed: %v -> %v", baseFixedDateSegW, fdw)
	}
	// Nested TextScaleFixed(false) inside fixed ancestor scales again.
	if unfixedParaH2 <= baseFixedParaH*1.5 {
		t.Fatalf("nested TextScaleFixed(false) did not opt back in: para.Height %v vs fixed %v", unfixedParaH2, baseFixedParaH)
	}

	// App.SetTextScaleRange clamps effective scale and preserves raw SystemPreferences().TextScale.
	h.Run(func(a *App) { a.SetTextScaleRange(1.0, 1.5) })
	h.Settle()
	noErrors(t, h)
	if raw := h.App().SystemPreferences().TextScale; raw != 2.0 {
		t.Fatalf("raw SystemPreferences.TextScale = %v, want 2.0", raw)
	}
	h15 := presentedNode(h, "root/plain").bounds.Height
	if h15 <= basePlainH || h15 >= h2Height {
		t.Fatalf("1.5 clamped height %v not strictly between 1.0 (%v) and 2.0 (%v)", h15, basePlainH, h2Height)
	}
	h.Run(func(a *App) { a.SetTextScaleRange(1.0, 1.0) })
	h.Settle()
	noErrors(t, h)
	if lockedH := presentedNode(h, "root/plain").bounds.Height; lockedH != basePlainH {
		t.Fatalf("SetTextScaleRange(1.0, 1.0) height = %v, want baseline %v", lockedH, basePlainH)
	}
	h.Run(func(a *App) { a.SetTextScaleRange(0, 0) })
	h.Settle()
	noErrors(t, h)
}

func TestMeasureTextFollowsTextScaleAndSubscribes(t *testing.T) {
	var measured Size
	var renders int
	v := newView(func(cx *Cx) Element {
		renders++
		measured = cx.MeasureText("Hello world", TextStyle{Size: 16})
		return Div().ID("root").Width(measured.Width).Height(measured.Height)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	m1 := measured
	r1 := renders

	h.SetSystemPreferences(SystemPreferences{TextScale: 1.5, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	if renders <= r1 {
		t.Fatalf("Cx.MeasureText did not subscribe to TextScale changes (renders=%d -> %d)", r1, renders)
	}
	if measured.Width <= m1.Width*1.2 || measured.Height <= m1.Height*1.2 {
		t.Fatalf("MeasureText did not scale at 1.5x: 1.0=%+v 1.5=%+v", m1, measured)
	}
}

func TestSystemPreferencesInteractionsDragDoubleClickAndFKA(t *testing.T) {
	// 1. DragThreshold dynamic behavior.
	dropped := 0
	clicked := 0
	dragView := newView(func(*Cx) Element {
		return Div().ID("root").Row().Width(200).Height(200).Child(
			Div().ID("box").Width(60).Height(60).Draggable("item").
				OnClick(func(*Cx) { clicked++ }),
			Div().ID("drop").Width(100).Height(100).OnDrop(func(*Cx, DropEvent) { dropped++ }),
		)
	})
	hDrag := NewHeadless(dragView, HeadlessOptions{Width: 200, Height: 200, ManualClock: true, verifyIncremental: true})
	defer hDrag.Close()
	hDrag.SetSystemPreferences(SystemPreferences{DragThreshold: 20, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	hDrag.PressAt(30, 30)
	hDrag.MoveAt(40, 30) // 10px < 20px threshold -> click, not drag
	var dragActive bool
	hDrag.do(func() { dragActive = hDrag.w.interact.dnd != nil && hDrag.w.interact.dnd.active })
	if dragActive {
		t.Fatal("10px move activated drag under DragThreshold=20")
	}
	hDrag.ReleaseAt(40, 30)
	if dropped != 0 || clicked != 1 {
		t.Fatalf("10px move under threshold 20: dropped=%d clicked=%d, want 0, 1", dropped, clicked)
	}
	hDrag.PressAt(30, 30)
	hDrag.MoveAt(55, 30) // 25px > 20px -> drag starts
	hDrag.do(func() { dragActive = hDrag.w.interact.dnd != nil && hDrag.w.interact.dnd.active })
	if !dragActive {
		t.Fatal("25px move over threshold 20 did not activate drag")
	}
	hDrag.MoveAt(90, 30)
	hDrag.ReleaseAt(90, 30)
	if dropped != 1 {
		t.Fatalf("drag released over drop target: dropped=%d, want 1", dropped)
	}
	noErrors(t, hDrag)

	// 2. DoubleClickInterval dynamic behavior (Selectable.OnClick wait timer follows App.doubleClickInterval).
	textClicks := 0
	selView := newView(func(*Cx) Element {
		return Div().ID("root").Width(200).Height(100).Child(
			Text("word second").ID("t").Selectable().OnClick(func(*Cx, TextClickEvent) { textClicks++ }),
		)
	})
	hDbl := NewHeadless(selView, HeadlessOptions{Width: 200, Height: 100, ManualClock: true, verifyIncremental: true})
	defer hDbl.Close()
	hDbl.SetSystemPreferences(SystemPreferences{DoubleClickInterval: 200 * time.Millisecond, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	hDbl.ClickAt(12, 10)
	hDbl.Advance(150 * time.Millisecond)
	if textClicks != 0 {
		t.Fatalf("Text OnClick fired too early (150ms < 200ms): clicks=%d", textClicks)
	}
	hDbl.Advance(60 * time.Millisecond) // total 210ms > 200ms
	if textClicks != 1 {
		t.Fatalf("Text OnClick did not fire after DoubleClickInterval=200ms: clicks=%d", textClicks)
	}
	hDbl.SetSystemPreferences(SystemPreferences{DoubleClickInterval: 400 * time.Millisecond, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	hDbl.ClickAt(12, 10)
	hDbl.Advance(250 * time.Millisecond) // < 400ms -> still waiting
	if textClicks != 1 {
		t.Fatalf("Text OnClick fired before updated DoubleClickInterval=400ms (at 250ms): clicks=%d", textClicks)
	}
	hDbl.Advance(160 * time.Millisecond) // total 410ms > 400ms
	if textClicks != 2 {
		t.Fatalf("Text OnClick did not fire after updated DoubleClickInterval=400ms: clicks=%d", textClicks)
	}
	noErrors(t, hDbl)

	// 3. FullKeyboardAccess filtering on Tab navigation + override/clear.
	lstItems := Slice([]string{"Item1"}, func(s string) string { return s })
	fkaView := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			TextField("tf1", "a"),
			Button("btn", "B"),
			Checkbox("cb", false).Text("C"),
			SelectStrings("sel", []string{"X"}).SelectedKey("X"),
			NumberField("num", 1),
			DateField("df", DateOf(2026, time.May, 12)),
			List("lst", lstItems, func(_ *Cx, s string, _ int) Element { return Text(s) }).EstimatedRowHeight(20).Focusable().Height(40),
		)
	})
	hFKA := NewHeadless(fkaView, HeadlessOptions{Width: 400, Height: 500, verifyIncremental: true})
	defer hFKA.Close()

	// Disable FullKeyboardAccess: Tab skips Button, Checkbox, Select, and DateField calendar button.
	hFKA.SetSystemPreferences(SystemPreferences{FullKeyboardAccess: false, CaretBlinkInterval: 530 * time.Millisecond})
	hFKA.Focus("root/tf1")
	var partialOrder []string
	for range 8 {
		must(t, hFKA.Press("tab"))
		partialOrder = append(partialOrder, hFKA.Focused())
	}
	for _, f := range partialOrder {
		if f == "root/btn" || f == "root/cb" || f == "root/sel" || f == "root/df/"+datePopupButton {
			t.Fatalf("Tab reached excluded control %q when FullKeyboardAccess=false: order=%v", f, partialOrder)
		}
	}
	if hFKA.Focused() == "" {
		t.Fatal("Tab lost focus under FullKeyboardAccess=false")
	}
	// If focus sits on a button, Tab advances forward to next text input (not jumping backward), Shift-Tab goes backward.
	hFKA.Focus("root/btn")
	must(t, hFKA.Press("tab"))
	if got := hFKA.Focused(); got != "root/num" {
		t.Fatalf("Tab from Button with FKA=false focused %q, want root/num", got)
	}
	hFKA.Focus("root/btn")
	must(t, hFKA.Press("shift-tab"))
	if got := hFKA.Focused(); got != "root/tf1" {
		t.Fatalf("Shift-Tab from Button with FKA=false focused %q, want root/tf1", got)
	}

	// Override to true reaches Button again; Clear restores false.
	hFKA.Run(func(a *App) { a.SetFullKeyboardAccessOverride(true) })
	hFKA.Focus("root/tf1")
	must(t, hFKA.Press("tab"))
	if got := hFKA.Focused(); got != "root/btn" {
		t.Fatalf("Tab with FKA override=true focused %q, want root/btn", got)
	}
	hFKA.Run(func(a *App) { a.ClearFullKeyboardAccessOverride() })
	hFKA.Focus("root/tf1")
	must(t, hFKA.Press("tab"))
	if got := hFKA.Focused(); got == "root/btn" {
		t.Fatalf("Tab after ClearFullKeyboardAccessOverride still reached Button: %q", got)
	}
	noErrors(t, hFKA)
}

func BenchmarkSystemPreferencesSingleFieldInvalidation(b *testing.B) {
	accentCard := newView(func(cx *Cx) Element {
		sources := cx.App().PreferenceSources()
		return Div().ID("accent").Width(48).Height(24).BackgroundFrom(sources.AccentColor)
	})
	hcView := newView(func(cx *Cx) Element {
		return Text(fmt.Sprintf("hc:%v", cx.HighContrast())).ID("hc-lbl")
	})
	var staticViews []View
	for i := range 40 {
		idx := i
		staticViews = append(staticViews, newView(func(*Cx) Element {
			return Div().ID(fmt.Sprintf("s%d", idx)).Child(Text("static"))
		}))
	}
	root := newView(func(*Cx) Element {
		col := Div().ID("root").Column().Child(Embed(accentCard), Embed(hcView))
		for _, el := range staticViews {
			col.Child(Embed(el))
		}
		return col
	})

	h := NewHeadless(root, HeadlessOptions{Width: 600, Height: 600})
	defer h.Close()
	h.Run(func(a *App) { a.SetTheme(LightTheme()) })
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}

	b.ReportAllocs()
	runtime.GC()
	b.ResetTimer()
	for i := range b.N {
		p := SystemPreferences{
			Appearance:     AppearanceLight,
			HighContrast:   i%2 == 1,
			HasAccentColor: true,
			AccentColor:    RGB(0x2864cc),
			TextScale:      1.0,
		}
		h.do(func() {
			h.app.applySystemPreferences(normalizeSystemPreferences(p), platform.MotionFull, platform.SystemHighContrastColors{}, false)
		})
		h.Settle()
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) != 0 {
		b.Fatal(errs)
	}
}

type mockBaselineAndHCPalettePlatform struct {
	sourcePrefPlatform
	app          *App
	startupScale float32
	hcPalette    platform.SystemHighContrastColors
}

func (p *mockBaselineAndHCPalettePlatform) Post(fn func()) {
	if p.app == nil {
		return
	}
	p.app.mu.Lock()
	p.app.queue = append(p.app.queue, fn)
	p.app.mu.Unlock()
	if p.app.wake != nil {
		select {
		case p.app.wake <- struct{}{}:
		default:
		}
	}
}

func (p *mockBaselineAndHCPalettePlatform) StartupTextScaleFactor() float32 { return p.startupScale }
func (p *mockBaselineAndHCPalettePlatform) HighContrastColors() platform.SystemHighContrastColors {
	return p.hcPalette
}
func (*mockBaselineAndHCPalettePlatform) Quit() {}

func TestX11StartupTextScaleOffsetPreservesCxAndRescalesLayout(t *testing.T) {
	// Baseline 1.0x un-offset window at Scale=2.5 (reference comparison).
	refView := newView(func(cx *Cx) Element {
		sz := cx.MeasureText("Reference Line", TextStyle{Size: 16})
		return Div().ID("root").Column().Child(
			Text("Sample Text").ID("txt"),
			Div().ID("m").Width(sz.Width).Height(sz.Height),
		)
	})
	hRef := NewHeadless(refView, HeadlessOptions{Width: 400, Height: 200, Scale: 2.5, verifyIncremental: true})
	defer hRef.Close()
	refTxtH := presentedNode(hRef, "root/txt").bounds.Height
	refMeasureW := presentedNode(hRef, "root/m").bounds.Width

	// GNOME X11 startup at 240 DPI (Scale=2.5, B=1.25, OS E=1.25):
	// Cx.TextScale reports 1.25 while layoutTextScale = 1.25/1.25 = 1.0 matches hRef.
	plat := &mockBaselineAndHCPalettePlatform{
		sourcePrefPlatform: sourcePrefPlatform{
			snap: platform.SystemPreferencesSnapshot{
				TextScale:           1.25,
				DoubleClickInterval: platform.DefaultDoubleClickInterval,
				DragThreshold:       4,
				CaretBlinkInterval:  -1,
			},
		},
		startupScale: 1.25,
	}
	var gotCxTS, gotMeasuredW float32
	var renders int
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renders++
		}
		gotCxTS = cx.TextScale()
		sz := cx.MeasureText("Reference Line", TextStyle{Size: 16})
		gotMeasuredW = sz.Width
		return Div().ID("root").Column().Child(
			Text("Sample Text").ID("txt"),
			Div().ID("m").Width(sz.Width).Height(sz.Height),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 200, Scale: 2.5, verifyIncremental: true})
	defer func() {
		h.do(func() { h.app.plat = nil })
		h.Close()
	}()
	h.do(func() {
		plat.app = h.app
		h.app.plat = plat
		h.app.startupTextScale = 0
		h.app.watchSystemPreferences()
	})
	h.Settle()
	noErrors(t, h)

	if gotCxTS != 1.25 || h.App().SystemPreferences().TextScale != 1.25 {
		t.Fatalf("Cx.TextScale=%v sysPrefs=%v, want 1.25", gotCxTS, h.App().SystemPreferences().TextScale)
	}
	if h.App().effectiveLayoutTextScale() != 1.0 {
		t.Fatalf("effectiveLayoutTextScale = %v, want 1.0 (1.25/1.25)", h.App().effectiveLayoutTextScale())
	}
	if got := presentedNode(h, "root/txt").bounds.Height; math.Abs(float64(got-refTxtH)) > 0.5 {
		t.Fatalf("offset startup text height = %v, want ~%v (1.0x reference)", got, refTxtH)
	}
	if math.Abs(float64(gotMeasuredW-refMeasureW)) > 0.5 {
		t.Fatalf("offset startup MeasureText width = %v, want ~%v", gotMeasuredW, refMeasureW)
	}

	// Hot-switch OS TextScale down to 1.0 while startup B=1.25 stays frozen:
	// Cx.TextScale -> 1.0, layoutTextScale -> 0.8, rendered glyphs shrink.
	rBefore := renders
	h.do(func() {
		plat.snap.TextScale = 1.0
		plat.changed()
	})
	h.Settle()
	noErrors(t, h)
	if gotCxTS != 1.0 || renders <= rBefore {
		t.Fatalf("hot-switch TextScale=1.0: cxTS=%v renders=%d->%d", gotCxTS, rBefore, renders)
	}
	if got := h.App().effectiveLayoutTextScale(); math.Abs(float64(got-0.8)) > 1e-5 {
		t.Fatalf("hot-switched effectiveLayoutTextScale = %v, want 0.8", got)
	}
	if hotH := presentedNode(h, "root/txt").bounds.Height; hotH >= refTxtH*0.92 {
		t.Fatalf("hot-switch 1.0/1.25 did not shrink glyphs: hotH=%v refH=%v", hotH, refTxtH)
	}

	// Restore E=1.25 and clamp SetTextScaleRange(1.0, 1.0):
	// Cx.TextScale becomes 1.0 while layoutTextScale = 1.0/1.25 = 0.8 (not re-clamped up to 1.0!).
	h.do(func() {
		plat.snap.TextScale = 1.25
		plat.changed()
		h.app.SetTextScaleRange(1.0, 1.0)
	})
	h.Settle()
	noErrors(t, h)
	if gotCxTS != 1.0 {
		t.Fatalf("SetTextScaleRange(1,1) Cx.TextScale = %v, want 1.0", gotCxTS)
	}
	if got := h.App().effectiveLayoutTextScale(); math.Abs(float64(got-0.8)) > 1e-5 {
		t.Fatalf("SetTextScaleRange(1,1) layoutTextScale = %v, want 0.8 (no post-division clamp)", got)
	}
}

func TestWaylandStandardTitleBarBandClampingAndEllipsis(t *testing.T) {
	checkTitleFit := func(t *testing.T, h *Headless, wantEllipsis bool) {
		t.Helper()
		var okFound bool
		h.do(func() {
			f := h.w.presented
			bar := f.byID.get(windowControlsScope + "/title-bar")
			if bar == nil {
				t.Fatal("missing standard title-bar node")
			}
			wantBarH := float32(math.Floor(float64(platform.LinuxTitleBarStandardHeight*h.w.scale+0.5))) / h.w.scale
			if bar.bounds.Height != wantBarH {
				t.Fatalf("title-bar height = %v, want %v", bar.bounds.Height, wantBarH)
			}
			if len(bar.children) != 1 {
				t.Fatalf("expected 1 visible title child, got %d", len(bar.children))
			}
			lbl := bar.children[0]
			if !lbl.ts.fixedTextScale {
				t.Fatal("title label missing TextScaleFixed(true)")
			}
			if lbl.ts.size > 21 {
				t.Fatalf("title label logical size = %v, want <= 21", lbl.ts.size)
			}
			if lbl.bounds.Y < 4 || lbl.bounds.Y+lbl.bounds.Height > 43 {
				t.Fatalf("title line box [%v, %v] escaped [4, 43]", lbl.bounds.Y, lbl.bounds.Y+lbl.bounds.Height)
			}
			if lbl.para == nil || len(lbl.para.Lines) != 1 {
				t.Fatalf("title para invalid: %+v", lbl.para)
			}
			penY := lbl.bounds.Y*h.w.scale + lbl.para.Lines[0].Baseline
			absTop, absBot, hasInk := titleLineVerticalInk(h.app.fonts, &lbl.para.Lines[0], lbl.ts.size*h.w.scale, penY, h.w.scale)
			if !hasInk {
				t.Fatal("expected rasterized title ink")
			}
			if absTop < 4 || absBot > 43 {
				t.Fatalf("title glyph ink [%v, %v] escaped [4, 43]", absTop, absBot)
			}
			if wantEllipsis {
				// Truncated string stopped before full title length.
				if lbl.para.Lines[0].End >= len(h.w.title) {
					t.Fatalf("expected horizontal ellipsis truncation on %q (End=%d)", h.w.title, lbl.para.Lines[0].End)
				}
			}
			okFound = true
		})
		if !okFound {
			t.Fatal("title check did not complete")
		}
	}

	probe := &standardTitleBarProbe{
		height: platform.LinuxTitleBarStandardHeight,
		headlessTitleBar: headlessTitleBar{
			controlStyle: platform.WindowControlStyleGNOME, mirrorDirection: true,
			right: []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose},
		},
	}
	h := NewHeadless(newView(func(*Cx) Element { return Div().ID("body").SizeFull() }),
		HeadlessOptions{Width: 260, Height: 200, TitleBar: TitleBarOverlay, verifyIncremental: true})
	defer h.Close()
	h.do(func() {
		h.Window().SetTitle("Ågjpqy Very Long Wayland Standard Title Bar With Fallback 文字")
		h.w.setTitleBar(probe)
	})
	h.Settle()
	checkTitleFit(t, h, true)

	// Extreme TextScale=2.0 still stays clamped <=21px and inside [4, 43].
	h.SetSystemPreferences(SystemPreferences{TextScale: 2.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	checkTitleFit(t, h, true)

	// Large custom theme font (28px) still shrinks cleanly so ink stays in [4, 43].
	bigTh := LightTheme()
	bigTh.FontSize = 28
	h.Run(func(a *App) { a.SetTheme(bigTh) })
	h.Settle()
	checkTitleFit(t, h, true)
	h.Run(func(a *App) { a.SetTheme(nil) })
	h.Settle()

	// TextScale=1.5 at 156px keeps ellipsis without false omission from +1px slack,
	// and at 150px keeps single-glyph title "I" even when availW < ellipsisW.
	h.SetSystemPreferences(SystemPreferences{TextScale: 1.5, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	h.Resize(156, 200, 1)
	noErrors(t, h)
	checkTitleFit(t, h, true)

	h.do(func() { h.Window().SetTitle("I") })
	h.Resize(150, 200, 1)
	noErrors(t, h)
	checkTitleFit(t, h, false)

	// Fractional 125% scaling with tall glyphs stays inside GPU pixel-snapped [4, 43].
	h.do(func() { h.Window().SetTitle("Ågjpqy Very Long Wayland Standard Title Bar With Fallback 文字") })
	h.Resize(260, 200, 1.25)
	noErrors(t, h)
	checkTitleFit(t, h, true)
	h.Run(func(a *App) { a.SetTheme(bigTh) })
	h.Settle()
	checkTitleFit(t, h, true)
	h.Run(func(a *App) { a.SetTheme(nil) })

	// Too narrow even for "…": omits visible title cleanly without panic or overflow.
	h.Resize(132, 200, 1) // right buttons occupy 3*38+12=126 -> availW <= 0/6px (< ellipsis)
	noErrors(t, h)
	h.do(func() {
		bar := h.w.presented.byID.get(windowControlsScope + "/title-bar")
		if bar == nil || len(bar.children) != 0 {
			t.Fatalf("too-narrow title bar should omit visible title: children=%v", len(bar.children))
		}
	})
}

func TestWindowsCaptionButtonsHighContrastPaletteAndRefresh(t *testing.T) {
	pal1 := platform.SystemHighContrastColors{
		Active:        true,
		ButtonFace:    [4]float32{0.06, 0.06, 0.06, 1},
		ButtonText:    [4]float32{1, 1, 1, 1},
		Highlight:     [4]float32{0.1, 0.92, 1, 1},
		HighlightText: [4]float32{0, 0, 0, 1},
	}
	pal2 := platform.SystemHighContrastColors{
		Active:        true,
		ButtonFace:    [4]float32{0.14, 0.14, 0.14, 1},
		ButtonText:    [4]float32{1, 0.95, 0.2, 1},
		Highlight:     [4]float32{0.95, 0.2, 0.85, 1},
		HighlightText: [4]float32{0, 0, 0, 1},
	}
	plat := &mockBaselineAndHCPalettePlatform{
		sourcePrefPlatform: sourcePrefPlatform{
			snap: platform.SystemPreferencesSnapshot{
				HighContrast:        true,
				ForcedColors:        true,
				TextScale:           1.0,
				DoubleClickInterval: platform.DefaultDoubleClickInterval,
				DragThreshold:       4,
				CaretBlinkInterval:  -1,
			},
		},
		hcPalette: pal1,
	}
	sim := &headlessTitleBar{
		controlStyle: platform.WindowControlStyleWindows11,
		right:        []platform.WindowControl{platform.WindowControlMinimize, platform.WindowControlMaximize, platform.WindowControlClose},
	}
	h := NewHeadless(newView(func(*Cx) Element { return Div().SizeFull() }), HeadlessOptions{
		Width: 360, Height: 200, TitleBar: TitleBarOverlay,
		TitleBarArea: TitleBarArea{Height: 32}, titleBar: sim, verifyIncremental: true,
	})
	defer func() {
		h.do(func() { h.app.plat = nil })
		h.Close()
	}()
	h.do(func() {
		h.w.setActive(true)
		plat.app = h.app
		h.app.plat = plat
		h.app.watchSystemPreferences()
	})
	h.Settle()

	scope := windowControlsScope + "/window-controls-right/"
	checkButtonScene := func(id string, wantBg, wantFg, forbiddenBg [4]float32) {
		t.Helper()
		var okBg, okFg, sawBad bool
		h.do(func() {
			btn := h.w.presented.byID.get(scope + id)
			if btn == nil {
				t.Fatalf("missing caption button %s", id)
			}
			wantB := toSceneColor(Color{R: wantBg[0], G: wantBg[1], B: wantBg[2], A: 1}, 1)
			wantF := toSceneColor(Color{R: wantFg[0], G: wantFg[1], B: wantFg[2], A: 1}, 1)
			badB := toSceneColor(Color{R: forbiddenBg[0], G: forbiddenBg[1], B: forbiddenBg[2], A: 1}, 1)
			for _, q := range h.w.presented.scene.Quads {
				if q.Bounds.X == btn.bounds.X && q.Bounds.W == btn.bounds.Width {
					if q.Fill == wantB {
						okBg = true
					}
					if q.Fill == badB {
						sawBad = true
					}
				}
			}
			for _, g := range h.w.presented.scene.Glyphs {
				if g.X >= btn.bounds.X && g.X <= btn.bounds.X+btn.bounds.Width && g.Color == wantF {
					okFg = true
				}
			}
		})
		if sawBad {
			t.Fatalf("%s painted forbidden DangerFill %v in HighContrast", id, forbiddenBg)
		}
		if !okBg || !okFg {
			t.Fatalf("%s color mismatch: bg=%v (ok=%v) fg=%v (ok=%v)", id, wantBg, okBg, wantFg, okFg)
		}
	}

	danger := [4]float32{RGB(0xc42b1c).R, RGB(0xc42b1c).G, RGB(0xc42b1c).B, 1}
	sysPrefCalls := 0
	h.App().OnSystemPreferencesChange(func(SystemPreferences) { sysPrefCalls++ })
	checkButtonScene("close", pal1.ButtonFace, pal1.ButtonText, danger)

	// Unfocused Windows high-contrast caption buttons keep opaque BTNTEXT (A == 1).
	h.do(func() { h.w.setActive(false) })
	h.Settle()
	checkButtonScene("close", pal1.ButtonFace, pal1.ButtonText, danger)
	h.do(func() { h.w.setActive(true) })
	h.Settle()

	pClose, err := h.center(scope + "close")
	if err != nil {
		t.Fatal(err)
	}
	h.HoverAt(pClose.X, pClose.Y)
	checkButtonScene("close", pal1.Highlight, pal1.HighlightText, danger)

	h.PressAt(pClose.X, pClose.Y)
	checkButtonScene("close", pal1.Highlight, pal1.HighlightText, danger)
	// Move off close before releasing so the window stays open for palette swap.
	h.MoveAt(0, 150)
	h.ReleaseAt(0, 150)

	pMin, err := h.center(scope + "minimize")
	if err != nil {
		t.Fatal(err)
	}
	checkButtonScene("minimize", pal1.ButtonFace, pal1.ButtonText, danger)
	h.HoverAt(pMin.X, pMin.Y)
	checkButtonScene("minimize", pal1.Highlight, pal1.HighlightText, danger)
	h.PressAt(pMin.X, pMin.Y)
	checkButtonScene("minimize", pal1.Highlight, pal1.HighlightText, danger)
	h.ReleaseAt(pMin.X, pMin.Y)

	// Lock a custom theme AND keep boolean HighContrast/ForcedColors unchanged;
	// changing ONLY the OS GetSysColor palette must still refresh drawn caption buttons.
	custom := LightTheme()
	custom.Background = RGB(0x223344)
	h.Run(func(a *App) { a.SetTheme(custom) })
	h.Settle()

	h.do(func() {
		plat.hcPalette = pal2
		plat.changed()
	})
	h.Settle()
	if h.App().theme.Background != custom.Background {
		t.Fatalf("custom theme was replaced on palette update: %v", h.App().theme.Background)
	}
	h.MoveAt(0, 150) // unhover
	checkButtonScene("close", pal2.ButtonFace, pal2.ButtonText, danger)
	h.HoverAt(pClose.X, pClose.Y)
	checkButtonScene("close", pal2.Highlight, pal2.HighlightText, danger)
	if sysPrefCalls != 0 {
		t.Fatalf("private high-contrast palette change fired OnSystemPreferencesChange %d times, want 0", sysPrefCalls)
	}
}

func TestAutoThemeAccentChangeDoesNotRerunTextScaleReaders(t *testing.T) {
	var renderTS, renderTheme, memoTSBuilds, memoThemeBuilds int
	vTS := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renderTS++
		}
		return Text(fmt.Sprintf("ts:%.2f", cx.TextScale())).ID("vts-txt")
	})
	var seenAccentFill Color
	vTheme := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renderTheme++
		}
		seenAccentFill = cx.Theme().AccentFill
		return Div().ID("vth-box").Size(16).Background(seenAccentFill)
	})
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Embed(vTS),
			Embed(vTheme),
			Memo("m-ts", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoTSBuilds++
				}
				return Text(fmt.Sprintf("memo-ts:%.2f", cx.TextScale())).ID("memo-ts-txt")
			}),
			Memo("m-th", func(cx *Cx) Element {
				if !cx.w.rechecking {
					memoThemeBuilds++
				}
				return Div().ID("memo-theme-box").Size(16).Background(cx.Theme().AccentFill)
			}),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 400, Height: 300, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })

	ts0, th0, mTS0, mTh0 := renderTS, renderTheme, memoTSBuilds, memoThemeBuilds
	accent0 := seenAccentFill

	// Auto-following theme (NO SetTheme) receives a new OS accent color:
	// theme-reading view & Memo update, while Cx.TextScale()-only View.Render and Memo.Build run 0 times.
	h.SetSystemPreferences(SystemPreferences{
		Appearance:     AppearanceLight,
		HasAccentColor: true,
		AccentColor:    RGB(0xd9383a),
		TextScale:      1.0,
	})
	noErrors(t, h)
	if !verifyNotify {
		if renderTS != ts0 {
			t.Fatalf("Cx.TextScale() View.Render reran on accent change: %d -> %d", ts0, renderTS)
		}
		if memoTSBuilds != mTS0 {
			t.Fatalf("Cx.TextScale() Memo.Build reran on accent change: %d -> %d", mTS0, memoTSBuilds)
		}
		if renderTheme != th0+1 || memoThemeBuilds != mTh0+1 {
			t.Fatalf("Theme readers did not rerun once: vTheme=%d->%d memoTheme=%d->%d", th0, renderTheme, mTh0, memoThemeBuilds)
		}
	}
	if seenAccentFill == accent0 {
		t.Fatal("auto-followed theme AccentFill did not update on OS AccentColor change")
	}
}

func TestScaledControlsLayoutDateMinHeightAndDialogTextScaleFixed(t *testing.T) {
	items := Slice([]string{"Alpha", "Beta", "Gamma"}, func(s string) string { return s })
	tblCols := []*TableColumn[string]{TextCol("col", "Name", func(s string) string { return s })}
	root := newView(func(*Cx) Element {
		return Div().ID("root").Column().AlignItems(Start).Gap(4).Padding(8).Child(
			NumberField("num", 12),
			NumberField("num-w", 12).Width(164),
			Table("tbl", items, tblCols...).Width(200).Height(120),
			Table("tbl-rh", items, tblCols...).RowHeight(44).Width(200).Height(120),
			List("lst", items, func(_ *Cx, s string, _ int) Element { return Text(s) }).Width(200).Height(100),
			List("lst-rh", items, func(_ *Cx, s string, _ int) Element { return Text(s) }).RowHeight(44).Width(200).Height(100),
			Calendar("cal", DateOf(2026, time.May, 12)),
			RangeCalendar("rcal", DateRange{Start: DateOf(2026, time.May, 1), End: DateOf(2026, time.May, 5)}),
			DateField("df-pad", DateOf(2026, time.May, 12)).PaddingY(12),
			TimeField("tf-pad", TimeOf(10, 30, 0)).PaddingY(12),
			DateRangeField("drf-pad", DateRange{Start: DateOf(2026, time.May, 1), End: DateOf(2026, time.May, 5)}).PaddingY(12),
			Div().ID("fixed-host").TextScaleFixed(true).Child(
				Dialog("dlg").Title("Title").TextScaleFixed(false).Message("Body").
					Confirm("Confirm", func(*Cx) {}).Cancel("Cancel", func(*Cx) {}),
			),
		)
	})
	h := NewHeadless(root, HeadlessOptions{Width: 900, Height: 900, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// 1.0x regression guard: PaddingY(12) on DateField/TimeField/DateRangeField expands beyond ControlHeight (30).
	for _, id := range []string{"root/df-pad", "root/tf-pad", "root/drf-pad"} {
		if bh := presentedNode(h, id).bounds.Height; bh <= 30 {
			t.Fatalf("%s PaddingY(12) at 1.0x height = %v, want > 30 (MinHeight)", id, bh)
		}
	}
	numberOuterWidth := func(id string) float32 {
		var w float32
		h.do(func() {
			n := h.w.presented.byID.get(id)
			if n == nil {
				t.Fatalf("missing number field node %s", id)
			}
			p := h.w.presented.parent(n)
			if p == nil {
				t.Fatalf("missing outer container for %s", id)
			}
			w = p.bounds.Width
		})
		return w
	}
	if nw := numberOuterWidth("root/num"); nw != 120 {
		t.Fatalf("NumberField default width at 1.0x = %v, want 120", nw)
	}
	baseCalDayW := presentedNode(h, "root/cal/grid/2026-05-12").bounds.Width
	if baseCalDayW != 30 {
		t.Fatalf("Calendar day cell at 1.0x = %v, want 30", baseCalDayW)
	}
	baseRCalW := presentedNode(h, "root/rcal").bounds.Width
	baseDlgBtnH := presentedNode(h, "root/fixed-host/dlg/confirm").bounds.Height

	// 1.5x verification: defaults scale proportionally while explicit overrides stay untouched.
	h.SetSystemPreferences(SystemPreferences{TextScale: 1.5, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	if nw := numberOuterWidth("root/num"); nw != 180 {
		t.Fatalf("NumberField default width at 1.5x = %v, want 180", nw)
	}
	if nw := numberOuterWidth("root/num-w"); nw != 164 {
		t.Fatalf("NumberField explicit width at 1.5x = %v, want 164", nw)
	}
	if hdrH := presentedNode(h, "root/tbl/header").bounds.Height; hdrH != 45 {
		t.Fatalf("Table default header height at 1.5x = %v, want 45", hdrH)
	}
	if rhHdr := presentedNode(h, "root/tbl-rh/header").bounds.Height; rhHdr != 44 {
		t.Fatalf("Table explicit RowHeight at 1.5x = %v, want 44", rhHdr)
	}
	var listRowH, explListRowH float32
	h.do(func() {
		listRowH = h.w.presented.byID.get("root/lst").list.rowH
		explListRowH = h.w.presented.byID.get("root/lst-rh").list.rowH
	})
	if listRowH != 48 || explListRowH != 44 {
		t.Fatalf("List rowH at 1.5x: default=%v explicit=%v, want 48, 44", listRowH, explListRowH)
	}
	if calW := presentedNode(h, "root/cal/grid/2026-05-12").bounds.Width; calW != 45 {
		t.Fatalf("Calendar cellSize at 1.5x = %v, want 45", calW)
	}
	if rcalW := presentedNode(h, "root/rcal").bounds.Width; rcalW <= baseRCalW*1.3 {
		t.Fatalf("RangeCalendar did not scale cellSize: base=%v now=%v", baseRCalW, rcalW)
	}
	if dlgBtnH := presentedNode(h, "root/fixed-host/dlg/confirm").bounds.Height; dlgBtnH <= baseDlgBtnH*1.3 {
		t.Fatalf("Dialog.TextScaleFixed(false) confirm button did not scale: %v -> %v", baseDlgBtnH, dlgBtnH)
	}
}

func TestDoubleClickClampVirtualListUnfixedRowAndTextAreaPresentedScale(t *testing.T) {
	// 1. DoubleClickInterval bounds [100ms, 2s].
	plat := &customIntervalPlatform{interval: 50 * time.Millisecond}
	a := newApp(plat, nil)
	if got := a.doubleClickInterval(); got != 100*time.Millisecond {
		t.Fatalf("low DoubleClickInterval clamp = %v, want 100ms", got)
	}
	plat.interval = 5 * time.Second
	if got := a.doubleClickInterval(); got != 2*time.Second {
		t.Fatalf("high DoubleClickInterval clamp = %v, want 2s", got)
	}

	// 2. Virtual fixed List with a TextScaleFixed(false) row invalidates cached row heights;
	// TextArea IME/TextLines/editBlocks match presented TextScale=2.0.
	rows := Slice([]string{"OptIn Line"}, func(s string) string { return s })
	taVal := "First line\nSecond line\nThird line"
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			List("vl", rows, func(_ *Cx, s string, _ int) Element {
				return Div().TextScaleFixed(false).Child(Text(s))
			}).TextScaleFixed(true).EstimatedRowHeight(20).Width(200).Height(80),
			TextArea("ta", taVal).Rows(4).Width(240),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, verifyIncremental: true})
	defer h.Close()

	var vlRowH1 float32
	h.do(func() { vlRowH1 = h.w.presented.byID.get("root/vl").list.rows.h[0] })

	h.Focus("root/ta")
	var imeH1 float32
	h.do(func() {
		_, _, _, imeH1, _ = h.w.imeRect(0, 1)
	})

	h.SetSystemPreferences(SystemPreferences{TextScale: 2.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)

	var vlRowH2, imeH2, axLineH2 float32
	h.do(func() {
		vlRowH2 = h.w.presented.byID.get("root/vl").list.rows.h[0]
		_, _, _, imeH2, _ = h.w.imeRect(0, 1)
		ax, ok := (*platformHandler)(h.w).TextLines("root/ta")
		if !ok || ax.Source == nil || ax.Source.Count == 0 {
			t.Fatalf("TextLines missing for TextArea: ok=%v source=%+v", ok, ax.Source)
		}
		axLineH2 = ax.Source.At(0).Height
	})
	if vlRowH2 <= vlRowH1*1.5 {
		t.Fatalf("virtual fixed List with TextScaleFixed(false) row kept stale rowH: %v -> %v", vlRowH1, vlRowH2)
	}
	if imeH2 <= imeH1*1.5 || axLineH2 <= imeH1*1.5 {
		t.Fatalf("TextArea IME/AX line heights did not use presented TextScale=2.0: ime=%v->%v ax=%v", imeH1, imeH2, axLineH2)
	}
}

type watchRaceSourcePlatform struct {
	sourcePrefPlatform
}

func (p *watchRaceSourcePlatform) WatchSystemPreferences(changed func()) {
	p.changed = changed
	p.snap.TextScale = 1.5
}

type watchRaceCorePlatform struct {
	coreOnlyPrefPlatform
}

func (p *watchRaceCorePlatform) WatchAppearance(changed func()) {
	p.changed = changed
	p.dark = true
}

func TestStartupSystemPreferencesWatchBeforeInitialSync(t *testing.T) {
	// If the OS mutates preferences while WatchSystemPreferences / WatchAppearance registers
	// its dedup baseline without emitting a redundant callback, startup initial sync after
	// watch registration still picks up the latest snapshot instead of getting stuck.
	srcPlat := &watchRaceSourcePlatform{
		sourcePrefPlatform: sourcePrefPlatform{
			snap: platform.SystemPreferencesSnapshot{TextScale: 1.0, DragThreshold: 4, CaretBlinkInterval: -1},
		},
	}
	a1 := newApp(srcPlat, nil)
	a1.watchSystemPreferences()
	if got := a1.SystemPreferences().TextScale; got != 1.5 {
		t.Fatalf("SystemPreferencesSource startup TextScale = %v, want 1.5", got)
	}

	corePlat := &watchRaceCorePlatform{}
	a2 := newApp(corePlat, nil)
	a2.watchSystemPreferences()
	if got := a2.SystemPreferences().Appearance; got != AppearanceDark {
		t.Fatalf("WatchAppearance fallback startup Appearance = %v, want Dark", got)
	}
}

func TestSingleLineControlHeightAndTableFixedTextScale(t *testing.T) {
	tblCols := []*TableColumn[string]{TextCol("col", "Name", func(s string) string { return s })}
	rows := Slice([]string{"Alpha", "Beta"}, func(s string) string { return s })
	var renders, btnHoverClicks int
	var hoverStyleLayout bool
	v := newView(func(cx *Cx) Element {
		if !cx.w.rechecking {
			renders++
		}
		_ = cx.TextScale()
		return Div().ID("root").Column().Gap(4).Child(
			// 1. Default Row (AlignItems=Stretch) keeps single-line controls at ControlHeight (30).
			Div().ID("row-guard").Row().Height(120).Shrink(0).Child(
				TextField("tf-row", "a").Width(80),
				Button("btn-row", "a"),
				SelectStrings("sel-row", []string{"a"}).SelectedKey("a"),
				Segmented("seg-row", "a").Option("a", "Égy"),
				NumberField("num-row", 1),
				ColorField("cf-row", RGB(0x112233)),
			),
			// 2. Table inside Div().TextScaleFixed(true) stays unscaled unless child overrides false.
			Div().ID("tbl-fixed-host").TextScaleFixed(true).Child(
				Table("tbl-fixed", rows, tblCols...).Height(90),
				Table("tbl-unfixed", rows, tblCols...).TextScaleFixed(false).Height(90),
			),
			// 3. Large FontSize(80) expands all 7 single-line controls cleanly without clipping.
			TextField("tf-big", "Égy").FontSize(80),
			Div().ID("inh-host").FontSize(80).Child(TextField("tf-inh", "Égy")),
			WithTheme(func() *Theme { th := LightTheme(); th.FontSize = 80; return th }(), func(*Cx) Element {
				return Div().ID("th-host").Child(TextField("tf-th", "Égy"))
			}),
			TextField("tf-expl", "Égy").FontSize(80).Height(50),
			TextField("tf-small-lh", "Égy").FontSize(40).LineHeight(0.5),
			TextField("tf-def", "abc"),
			Button("btn-big", "Égy").FontSize(80),
			Button("btn-def", "abc"),
			SelectStrings("sel-big", []string{"Égy"}).SelectedKey("Égy").FontSize(80),
			SelectStrings("sel-def", []string{"abc"}).SelectedKey("abc"),
			Segmented("seg-big", "a").Option("a", "Égy").FontSize(80),
			Segmented("seg-def", "a").Option("a", "abc"),
			NumberField("num-big", 1).Border(2, RGB(0xff0000)).FontSize(80),
			NumberField("num-def", 1),
			ColorField("cf-big", RGB(0x112233)).FontSize(80),
			ColorField("cf-def", RGB(0x112233)),
			SearchField("sf-big", "Égy").FontSize(80),
			// 4. Hover fast-path vs layout hover on large-font Button.
			Button("btn-hover-fast", "Égy").FontSize(80).OnClick(func(*Cx) { btnHoverClicks++ }),
			Button("btn-hover-layout", "Égy").FontSize(80).HoverStyle(func(s *Style) {
				if !hoverStyleLayout {
					return
				}
				s.Height(200)
			}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 960, Height: 2200, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)
	var verifyNotify bool
	h.do(func() { verifyNotify = h.w.verifyNotify })

	for _, id := range []string{"tf-row", "btn-row", "sel-row", "seg-row", "cf-row"} {
		if got := presentedNode(h, "root/row-guard/"+id).bounds.Height; got != 30 {
			t.Fatalf("Row-stretched control %s height = %v, want 30", id, got)
		}
	}
	var numRowOuterH float32
	h.do(func() {
		nf := h.w.presented.byID.get("root/row-guard/num-row")
		numRowOuterH = h.w.presented.parent(nf).bounds.Height
	})
	if numRowOuterH != 30 {
		t.Fatalf("Row-stretched NumberField outer height = %v, want 30", numRowOuterH)
	}

	// Switch TextScale -> 1.5 and check Table, all 7 large-font controls, NumberField Border(2), SearchField icon.
	h.SetSystemPreferences(SystemPreferences{TextScale: 1.5, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)

	if fh := presentedNode(h, "root/tbl-fixed-host/tbl-fixed/header").bounds.Height; fh != 30 {
		t.Fatalf("Table inside TextScaleFixed(true) header height at 1.5x = %v, want 30", fh)
	}
	if uh := presentedNode(h, "root/tbl-fixed-host/tbl-unfixed/header").bounds.Height; uh != 45 {
		t.Fatalf("Table.TextScaleFixed(false) header height at 1.5x = %v, want 45", uh)
	}
	for _, id := range []string{"tf-def", "btn-def", "sel-def", "seg-def", "cf-def"} {
		if got := presentedNode(h, "root/"+id).bounds.Height; got != 45 {
			t.Fatalf("default control %s height at 1.5x = %v, want 45", id, got)
		}
	}
	if got := presentedNode(h, "root/inh-host/tf-inh").bounds.Height; got != 45 {
		t.Fatalf("TextField inside Div.FontSize(80) isolated at ControlHeight*1.5 = %v, want 45", got)
	}
	for _, id := range []string{"tf-big", "btn-big", "sel-big", "seg-big", "cf-big", "sf-big", "th-host/tf-th"} {
		if got := presentedNode(h, "root/"+id).bounds.Height; got <= 120 {
			t.Fatalf("FontSize(80) control %s height at 1.5x = %v, want > 120", id, got)
		}
	}
	tfBigH15 := presentedNode(h, "root/tf-big").bounds.Height

	// Multiplier hot-switch: 1.5 -> 2.0 -> 1.0 dynamically adjusts both default and FontSize(80) heights.
	h.SetSystemPreferences(SystemPreferences{TextScale: 2.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	if got := presentedNode(h, "root/tf-def").bounds.Height; got != 60 {
		t.Fatalf("default TextField height at 2.0x = %v, want 60", got)
	}
	if got := presentedNode(h, "root/tf-big").bounds.Height; got <= tfBigH15 {
		t.Fatalf("FontSize(80) TextField height at 2.0x = %v, want > %v (1.5x)", got, tfBigH15)
	}
	h.SetSystemPreferences(SystemPreferences{TextScale: 1.0, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	if got := presentedNode(h, "root/tf-def").bounds.Height; got != 30 {
		t.Fatalf("default TextField height restored to 1.0x = %v, want 30", got)
	}
	if got := presentedNode(h, "root/tf-big").bounds.Height; got >= tfBigH15 {
		t.Fatalf("FontSize(80) TextField height restored to 1.0x = %v, want < %v (1.5x)", got, tfBigH15)
	}
	h.SetSystemPreferences(SystemPreferences{TextScale: 1.5, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	if got := presentedNode(h, "root/tf-expl").bounds.Height; got != 50 {
		t.Fatalf("explicit Height(50) on FontSize(80) TextField = %v, want 50", got)
	}
	if got := presentedNode(h, "root/tf-small-lh").bounds.Height; got <= 60 {
		t.Fatalf("single-line TextField with LineHeight(0.5) at 40*1.5 = %v, want > 60 (natural metrics)", got)
	}
	var numOuterH, numInnerH, wantNumLineH, sfClearW, sfClearIconW float32
	h.do(func() {
		nf := h.w.presented.byID.get("root/num-big")
		outer := h.w.presented.parent(nf)
		numOuterH = outer.bounds.Height
		numInnerH = nf.bounds.Height
		st, _ := textOptionsWithScale(h.w.scale, h.app.effectiveLayoutTextScale(), nf.ts, 0)
		wantNumLineH = h.app.fonts.Metrics(st).LineHeight / h.w.scale

		clearBtn := h.w.presented.byID.get("root/sf-big/clear")
		sfClearW = clearBtn.bounds.Width
		if len(clearBtn.children) > 0 {
			sfClearIconW = clearBtn.children[0].bounds.Width
		}
	})
	if numOuterH < wantNumLineH+6 || numInnerH != numOuterH-4 {
		t.Fatalf("NumberField Border(2).FontSize(80): outer=%v inner=%v wantOuter>=%v", numOuterH, numInnerH, wantNumLineH+6)
	}
	if sfClearW != 22 || sfClearIconW > LightTheme().FontSize+1 {
		t.Fatalf("SearchField FontSize(80) clear button=%v iconW=%v, want 22 and <=%v", sfClearW, sfClearIconW, LightTheme().FontSize)
	}

	// Verify pure-color Hover on FontSize(80) Button stays on repaint fast-path (0 rebuilds),
	// while layout HoverStyle falls back to 200 and restores cleanly on leave.
	rendersBefore := renders
	btnFastBefore := presentedNode(h, "root/btn-hover-fast")
	btnFastH := btnFastBefore.bounds.Height
	must(t, h.Hover("root/btn-hover-fast"))
	noErrors(t, h)
	if !verifyNotify && (renders != rendersBefore || presentedNode(h, "root/btn-hover-fast") != btnFastBefore) {
		t.Fatalf("pure-color hover on FontSize(80) Button triggered rebuild: renders %d->%d", rendersBefore, renders)
	}
	if got := presentedNode(h, "root/btn-hover-fast").bounds.Height; got != btnFastH {
		t.Fatalf("hovered FontSize(80) Button height changed: %v -> %v", btnFastH, got)
	}

	hoverStyleLayout = true
	layoutBtnH0 := presentedNode(h, "root/btn-hover-layout").bounds.Height
	must(t, h.Hover("root/btn-hover-layout"))
	noErrors(t, h)
	if got := presentedNode(h, "root/btn-hover-layout").bounds.Height; got != 200 {
		t.Fatalf("layout HoverStyle Height(200) = %v, want 200", got)
	}
	must(t, h.Hover("root/tf-def"))
	noErrors(t, h)
	if got := presentedNode(h, "root/btn-hover-layout").bounds.Height; got != layoutBtnH0 {
		t.Fatalf("unhover restore height = %v, want %v", got, layoutBtnH0)
	}
	_ = btnHoverClicks
}

func TestCalendarNavigationButtonHeightAtCustomControlHeightAndScale(t *testing.T) {
	v := newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Calendar("cal", DateOf(2026, time.May, 12)),
			RangeCalendar("rcal", DateRange{Start: DateOf(2026, time.May, 1), End: DateOf(2026, time.May, 5)}),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 600, Height: 900, verifyIncremental: true})
	defer h.Close()

	thSmall := LightTheme()
	thSmall.ControlHeight = 24
	h.Run(func(a *App) { a.SetTheme(thSmall) })
	h.Settle()
	noErrors(t, h)

	if dayW := presentedNode(h, "root/cal/grid/2026-05-12").bounds.Width; dayW != 30 {
		t.Fatalf("Calendar day cell at ControlHeight=24 = %v, want 30", dayW)
	}
	for _, id := range []string{"root/cal/previous", "root/cal/next", "root/rcal/previous", "root/rcal/next"} {
		b := presentedNode(h, id).bounds
		if b.Width != 30 || b.Height != 24 {
			t.Fatalf("%s at ControlHeight=24, 1.0x = %vx%v, want 30x24", id, b.Width, b.Height)
		}
	}

	h.Run(func(a *App) { a.SetTheme(nil) })
	h.SetSystemPreferences(SystemPreferences{TextScale: 1.5, FullKeyboardAccess: true, CaretBlinkInterval: 530 * time.Millisecond})
	noErrors(t, h)
	for _, id := range []string{"root/cal/previous", "root/cal/next", "root/rcal/previous", "root/rcal/next"} {
		b := presentedNode(h, id).bounds
		if b.Width != 45 || b.Height != 45 {
			t.Fatalf("%s at ControlHeight=30, 1.5x = %vx%v, want 45x45", id, b.Width, b.Height)
		}
	}
}
