package core

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/themecalc"
)

type stubWinDragThreshold struct {
	platform.Window
	threshold float32
}

func (w *stubWinDragThreshold) DragThreshold() float32 { return w.threshold }

func withRole(role SemanticRole, el Element) Element {
	return WithSemantics(NewSemantics().Role(role).Build(), el)
}

func TestPreferencesNormalizeThemeForPrefsColdSetThemeAndScaleRange(t *testing.T) {
	t.Run("normalize_and_snapshot_bounds", func(t *testing.T) {
		nan32 := float32(math.NaN())
		infPos := float32(math.Inf(1))
		infNeg := float32(math.Inf(-1))

		// Semantic accent is cleared; invalid appearance falls back to Light; non-finite/negative scales reset.
		got := normalizeSystemPreferences(SystemPreferences{
			Appearance:          Appearance(99),
			HasAccentColor:      true,
			AccentColor:         ColorAccent,
			TextScale:           nan32,
			DoubleClickInterval: 20 * time.Millisecond,
			DragThreshold:       infPos,
			CaretBlinkInterval:  -5 * time.Millisecond,
		})
		if got.Appearance != AppearanceLight ||
			got.HasAccentColor ||
			got.AccentColor != (Color{}) ||
			got.TextScale != 1.0 ||
			got.DoubleClickInterval != platform.MinDoubleClickInterval ||
			got.DragThreshold != 4.0 ||
			got.CaretBlinkInterval != 0 {
			t.Fatalf("normalized semantic/nan prefs = %+v", got)
		}

		// Transparent literal accent is cleared; translucent literal accent becomes opaque.
		gotTrans := normalizeSystemPreferences(SystemPreferences{
			Appearance:          AppearanceDark,
			HasAccentColor:      true,
			AccentColor:         RGBA(0x2563eb, 0),
			TextScale:           0.1,
			DoubleClickInterval: 10 * time.Second,
			DragThreshold:       0.2,
			CaretBlinkInterval:  20 * time.Millisecond,
		})
		if gotTrans.HasAccentColor || gotTrans.AccentColor != (Color{}) ||
			gotTrans.TextScale != 0.5 ||
			gotTrans.DoubleClickInterval != platform.MaxDoubleClickInterval ||
			gotTrans.DragThreshold != 1.0 ||
			gotTrans.CaretBlinkInterval != minCaretBlinkInterval {
			t.Fatalf("normalized transparent/low prefs = %+v", gotTrans)
		}

		gotHigh := normalizeSystemPreferences(SystemPreferences{
			HasAccentColor:     true,
			AccentColor:        RGBA(0x10b981, 0.35),
			TextScale:          9.0,
			DragThreshold:      99.0,
			CaretBlinkInterval: 12 * time.Second,
		})
		if !gotHigh.HasAccentColor || gotHigh.AccentColor.Resolve(nil).A != 1 ||
			gotHigh.TextScale != 4.0 ||
			gotHigh.DragThreshold != 64.0 ||
			gotHigh.CaretBlinkInterval != maxCaretBlinkInterval {
			t.Fatalf("normalized translucent/high prefs = %+v", gotHigh)
		}

		// HasAccentColor == false always clears AccentColor.
		gotNoAccent := normalizeSystemPreferences(SystemPreferences{
			HasAccentColor: false,
			AccentColor:    RGB(0x112233),
			TextScale:      infNeg,
			DragThreshold:  nan32,
		})
		if gotNoAccent.AccentColor != (Color{}) || gotNoAccent.TextScale != 1.0 || gotNoAccent.DragThreshold != 4.0 {
			t.Fatalf("normalized no-accent prefs = %+v", gotNoAccent)
		}

		// Platform snapshot: CaretBlinkInterval < 0 defaults to 530ms; !HasFullKeyboard defaults to true; NaN accent alpha cleared.
		snapPrefs := snapshotToPreferences(platform.SystemPreferencesSnapshot{
			Dark:               true,
			HasAccent:          true,
			AccentRGBA:         [4]float32{0.5, 0.5, 0.5, nan32},
			MotionMode:         platform.MotionWithoutMovement,
			CaretBlinkInterval: -1,
			HasFullKeyboard:    false,
			FullKeyboardAccess: false,
		})
		if snapPrefs.Appearance != AppearanceDark ||
			snapPrefs.HasAccentColor ||
			!snapPrefs.ReducedMotion ||
			snapPrefs.CaretBlinkInterval != defaultCaretBlinkInterval ||
			!snapPrefs.FullKeyboardAccess {
			t.Fatalf("snapshotToPreferences unknown FKA/negative caret = %+v", snapPrefs)
		}

		snapFKAOff := snapshotToPreferences(platform.SystemPreferencesSnapshot{
			CaretBlinkInterval: 0,
			HasFullKeyboard:    true,
			FullKeyboardAccess: false,
		})
		if snapFKAOff.CaretBlinkInterval != 0 || snapFKAOff.FullKeyboardAccess {
			t.Fatalf("snapshotToPreferences steady caret + explicit FKA=false = %+v", snapFKAOff)
		}
	})

	t.Run("ThemeForPreferences_AAA_contrast", func(t *testing.T) {
		for _, prefs := range []SystemPreferences{
			{Appearance: AppearanceLight, HighContrast: true},
			{Appearance: AppearanceDark, HighContrast: true},
			{Appearance: AppearanceLight, ForcedColors: true, HasAccentColor: true, AccentColor: RGB(0xfacc15)},
			{Appearance: AppearanceDark, ForcedColors: true, HasAccentColor: true, AccentColor: RGB(0x2563eb)},
		} {
			th := ThemeForPreferences(prefs)
			if !th.HighContrast {
				t.Fatalf("ThemeForPreferences(%+v).HighContrast = false, want true", prefs)
			}
			accentBg := themecalc.ContrastRatio(rgbaToThemeCalc(th.Accent.Resolve(th)), rgbaToThemeCalc(th.Background.Resolve(th)))
			accentTxtFill := themecalc.ContrastRatio(rgbaToThemeCalc(th.AccentText.Resolve(th)), rgbaToThemeCalc(th.AccentFill.Resolve(th)))
			if accentBg < 7.0 || accentTxtFill < 7.0 {
				t.Fatalf("ThemeForPreferences(%+v) AAA contrast failed: accent/bg=%.2f text/fill=%.2f", prefs, accentBg, accentTxtFill)
			}
		}
	})

	t.Run("cold_SetTheme_locks_customTheme_and_nil_restores_and_wakes", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		wakes := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  80,
			Height: 40,
			Root: Func(func(cx *Cx) Element {
				_ = cx.Theme()
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			}),
		})
		defer hc.Close()
		hc.Frame()
		hc.win.setOnNeedsFrame(func() { wakes++ })

		// Cold SetTheme(LightTheme()) equals initial light theme, yet MUST lock customTheme=true before early return.
		app.SetTheme(LightTheme())
		if !app.sysEnv.Load().customTheme {
			t.Fatal("cold SetTheme(LightTheme()) did not lock customTheme")
		}
		dark := defaultSystemPreferences()
		dark.Appearance = AppearanceDark
		app.applySystemPreferences(dark, true)
		if *app.Theme() != *LightTheme() {
			t.Fatal("OS dark preference overwrote locked customTheme")
		}

		// SetTheme(nil) unlocks customTheme, restores Dark ThemeForPreferences, and wakes visible live windows.
		wakes = 0
		app.SetTheme(nil)
		if app.sysEnv.Load().customTheme {
			t.Fatal("SetTheme(nil) did not clear customTheme")
		}
		if *app.Theme() != *ThemeForPreferences(dark) {
			t.Fatal("SetTheme(nil) did not restore ThemeForPreferences(Dark)")
		}
		if wakes == 0 {
			t.Fatal("SetTheme(nil) did not wake visible live window")
		}
	})

	t.Run("SetTextScaleRange_D4477_full_matrix", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		nan32 := float32(math.NaN())
		infPos := float32(math.Inf(1))
		infNeg := float32(math.Inf(-1))

		// Cold reset with default bounds is a no-op without allocating sysEnv.
		app.SetTextScaleRange(0, 0)
		if app.sysEnv.Load() != nil {
			t.Fatal("cold SetTextScaleRange(0, 0) should not allocate sysEnv")
		}

		prefs := defaultSystemPreferences()
		prefs.TextScale = 2.0
		app.applySystemPreferences(prefs, false)

		checkRange := func(minIn, maxIn, wantLo, wantHi, wantEff float32) {
			t.Helper()
			app.SetTextScaleRange(minIn, maxIn)
			env := app.sysEnv.Load()
			if env.textScaleMin != wantLo || env.textScaleMax != wantHi || app.effectiveTextScale() != wantEff ||
				app.PreferenceSources().TextScale.Peek() != wantEff {
				t.Fatalf("SetTextScaleRange(%v,%v) => range=[%v,%v] eff=%v src=%v, want [%v,%v] eff=%v",
					minIn, maxIn, env.textScaleMin, env.textScaleMax, app.effectiveTextScale(),
					app.PreferenceSources().TextScale.Peek(), wantLo, wantHi, wantEff)
			}
		}

		// One-sided 0 keeps default bound on that side.
		checkRange(0, 1.5, 0.5, 1.5, 1.5)
		checkRange(1.0, 0, 1.0, 4.0, 2.0)
		checkRange(0.1, 0.2, 0.5, 0.5, 0.5)
		checkRange(0, 0.2, 0.5, 0.5, 0.5)
		checkRange(8, 0, 4.0, 4.0, 4.0)
		checkRange(5, 8, 4.0, 4.0, 4.0)
		checkRange(1, 1, 1.0, 1.0, 1.0)
		checkRange(1.25, 1.75, 1.25, 1.75, 1.75)

		// Invalid combinations are no-ops and preserve [1.25, 1.75].
		for _, bad := range [][2]float32{
			{-1, 2},
			{1, -2},
			{2, 1},
			{nan32, 2},
			{1, nan32},
			{infPos, 2},
			{1, infNeg},
		} {
			checkRange(bad[0], bad[1], 1.25, 1.75, 1.75)
		}

		// Both <= 0 reset to [0.5, 4.0]: (0,0), (-1,0), (0,-1), (-2,-1).
		for _, reset := range [][2]float32{
			{0, 0},
			{-1, 0},
			{0, -1},
			{-2, -1},
		} {
			checkRange(1.25, 1.75, 1.25, 1.75, 1.75)
			checkRange(reset[0], reset[1], 0.5, 4.0, 2.0)
		}
	})

	t.Run("offline_Cx_zero_subscription_and_nil_Cx_defaults", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		prefs := SystemPreferences{
			Appearance:          AppearanceDark,
			HasAccentColor:      true,
			AccentColor:         RGB(0x3366cc),
			ReducedMotion:       true,
			ReducedTransparency: true,
			HighContrast:        true,
			ForcedColors:        true,
			BoldText:            true,
			TextScale:           1.8,
			DoubleClickInterval: 450 * time.Millisecond,
			DragThreshold:       6,
			CaretBlinkInterval:  600 * time.Millisecond,
			FullKeyboardAccess:  false,
			ScreenReaderActive:  true,
		}
		app.applySystemPreferences(prefs, false)
		app.SetTextScaleRange(0.5, 1.5)

		offCx := &Cx{app: app, offline: &offlineNodeCtx{targetID: 1}}
		if offCx.Appearance() != AppearanceDark ||
			!offCx.ReducedMotion() ||
			!offCx.ReducedTransparency() ||
			!offCx.HighContrast() ||
			!offCx.ForcedColors() ||
			!offCx.BoldText() ||
			offCx.TextScale() != 1.5 ||
			offCx.FullKeyboardAccess() ||
			!offCx.ScreenReaderActive() {
			t.Fatal("offline Cx returned wrong preference values")
		}
		if col, ok := offCx.AccentColor(); !ok || col != prefs.AccentColor {
			t.Fatalf("offline Cx.AccentColor() = (%+v, %v), want (%+v, true)", col, ok, prefs.AccentColor)
		}
		// Zero subscriptions must have been recorded across all 10 prefSources.
		ps := &app.sysEnv.Load().prefSources
		for name, n := range map[string]int{
			"appearance":          ps.appearance.src.subs.len(),
			"accentColor":         ps.accentColor.src.subs.len(),
			"reducedMotion":       ps.reducedMotion.src.subs.len(),
			"reducedTransparency": ps.reducedTransparency.src.subs.len(),
			"highContrast":        ps.highContrast.src.subs.len(),
			"forcedColors":        ps.forcedColors.src.subs.len(),
			"boldText":            ps.boldText.src.subs.len(),
			"textScale":           ps.textScale.src.subs.len(),
			"fullKeyboardAccess":  ps.fullKeyboardAccess.src.subs.len(),
			"screenReaderActive":  ps.screenReaderActive.src.subs.len(),
		} {
			if n != 0 {
				t.Fatalf("offline Cx subscribed to %s (subs=%d)", name, n)
			}
		}

		// Nil Cx returns safe defaults for all 10 methods.
		var nilCx *Cx
		if col, ok := nilCx.AccentColor(); ok || col != (Color{}) ||
			nilCx.Appearance() != AppearanceLight ||
			nilCx.ReducedMotion() ||
			nilCx.ReducedTransparency() ||
			nilCx.HighContrast() ||
			nilCx.ForcedColors() ||
			nilCx.BoldText() ||
			nilCx.TextScale() != 1.0 ||
			!nilCx.FullKeyboardAccess() ||
			nilCx.ScreenReaderActive() {
			t.Fatal("nil Cx returned unexpected preference defaults")
		}
	})
}

func TestInteractionPrefsFKASharedPredicatePhaseGuardsAndHotStructs(t *testing.T) {
	t.Run("dragThreshold_3_sites_win32_override_and_doubleClickInterval", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		dragStarts := 0
		menuCalls := 0
		dblClicks := 0
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:         app,
			Width:       200,
			Height:      120,
			ManualClock: true,
			Root: Div().Style(NewStyle().Width(200).Height(120).Build()).
				OnDrag(func(_ *Cx, ev DragEvent) {
					if ev.Phase == DragStart {
						dragStarts++
					}
				}).
				OnContextMenu(func(_ *Cx, _ ContextMenuEvent) bool {
					menuCalls++
					return true
				}).
				OnDoubleClick(func(*Cx) {
					dblClicks++
				}),
		})
		defer hc.Close()
		hc.Frame()
		win := hc.win
		win.input.contextMenuPolicy = contextMenuOnUp

		// Set DragThreshold=20 and DoubleClickInterval=150ms.
		prefs := defaultSystemPreferences()
		prefs.DragThreshold = 20
		prefs.DoubleClickInterval = 150 * time.Millisecond
		app.applySystemPreferences(prefs, false)

		// Site 1: OnDrag ignores 10px move, starts on 21px move.
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 30, Y: 20}})
		if dragStarts != 0 {
			t.Fatalf("drag started below 20px threshold (moved 10px): starts=%d", dragStarts)
		}
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 41, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 41, Y: 20}})
		if dragStarts != 1 {
			t.Fatalf("drag did not start at 21px: starts=%d", dragStarts)
		}

		// Site 2 (Move) & Site 3 (Up): secondary context menu under 20px fires; Move >= 20px cancels; direct Up jump >= 20px cancels.
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 35, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 35, Y: 20}})
		if menuCalls != 1 {
			t.Fatalf("secondary click within 20px threshold: menuCalls=%d, want 1", menuCalls)
		}
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerMove, Type: PointerMouse, PointerID: MousePointerID, Position: Point{X: 41, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		if menuCalls != 1 {
			t.Fatalf("secondary move >= 20px failed to cancel pending context menu: menuCalls=%d", menuCalls)
		}
		win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 20, Y: 20}})
		win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonSecondary, Position: Point{X: 41, Y: 20}})
		if menuCalls != 1 {
			t.Fatalf("direct Up jump >= 20px failed to cancel context menu: menuCalls=%d", menuCalls)
		}

		// Win32 window-level DragThreshold() override takes precedence and clamps to [1, 64].
		win.plat = &stubWinDragThreshold{threshold: 80}
		if got := win.dragThresholdSq(); got != 64*64 {
			t.Fatalf("clamped window DragThreshold() sq = %v, want 4096", got)
		}
		win.plat = &stubWinDragThreshold{threshold: 10}
		if got := win.dragThresholdSq(); got != 100 {
			t.Fatalf("window DragThreshold() sq = %v, want 100", got)
		}
		win.plat = &stubWinDragThreshold{threshold: float32(math.NaN())}
		if got := win.dragThresholdSq(); got != 400 {
			t.Fatalf("NaN window DragThreshold() did not fall back to app 20^2=400: got %v", got)
		}
		win.plat = nil

		// DoubleClickInterval: 200ms gap exceeds 150ms -> 0 double-clicks; raise to 800ms -> 600ms gap fires double-click.
		clickAt := func() {
			win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}})
			win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 50, Y: 50}})
		}
		clickAt()
		hc.Advance(200 * time.Millisecond)
		clickAt()
		if dblClicks != 0 {
			t.Fatalf("200ms gap fired double-click under 150ms interval: %d", dblClicks)
		}
		prefs.DoubleClickInterval = 800 * time.Millisecond
		app.applySystemPreferences(prefs, false)
		hc.Advance(time.Second)
		clickAt()
		hc.Advance(600 * time.Millisecond)
		clickAt()
		if dblClicks != 1 {
			t.Fatalf("600ms gap failed to fire double-click under 800ms interval: %d", dblClicks)
		}
	})

	t.Run("FKA_shared_3_step_predicate_roles_containers_overlay_and_click_step", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		// Default FullKeyboardAccess is true.
		if !app.SystemPreferences().FullKeyboardAccess || !app.PreferenceSources().FullKeyboardAccess.Peek() {
			t.Fatal("default FullKeyboardAccess must be true")
		}

		// Verify all 13+6 unconditional exempt roles, editable vs non-editable RoleComboBox (ADR-086:166),
		// 11 blocked roles, and 5 non-collection vs 6 collection containers.
		exemptRoles := []SemanticRole{
			RoleTextField, RoleSearchBox, RoleSpinButton,
			RoleDateField, RoleTimeField, RoleDateRangeField, RoleWebView,
			RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid, RoleGrid,
			RoleListItem, RoleRow, RoleOption, RoleTreeItem, RoleGridCell, RoleCell,
		}
		blockedRoles := []SemanticRole{
			RoleButton, RoleCheckbox, RoleSwitch, RoleRadio, RoleSlider,
			RoleLink, RoleColorWell, RoleTab,
			RoleMenuItem, RoleMenuItemCheckbox, RoleMenuItemRadio,
		}
		blockedContainers := []SemanticRole{
			RoleTabList, RoleToolbar, RoleRadioGroup, RoleMenu, RoleMenuBar,
		}
		exemptContainers := []SemanticRole{
			RoleList, RoleListBox, RoleTable, RoleTree, RoleTreeGrid, RoleGrid,
		}

		var children []Element
		exemptRefs := make([]*Ref, 0, len(exemptRoles)+len(exemptContainers)+1)
		blockedRefs := make([]*Ref, 0, len(blockedRoles)+len(blockedContainers)+3)

		edRef := NewRef()
		exemptRefs = append(exemptRefs, edRef)
		children = append(children, EditableText(EditableTextSpec{State: NewTextFieldState("hi")}).Ref(edRef).Style(NewStyle().Width(40).Height(12).Build()))

		for i, role := range exemptRoles {
			ref := NewRef()
			exemptRefs = append(exemptRefs, ref)
			children = append(children, withRole(role, Div().Key(fmt.Sprintf("ex-%d", i)).Ref(ref).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())))
		}
		// RoleComboBox is exempt only when semantically Editable(true); default/Editable(false) stay blocked
		// even inside collection containers (RoleList/RoleTable).
		comboEditRef := NewRef()
		exemptRefs = append(exemptRefs, comboEditRef)
		children = append(children, WithSemantics(NewSemantics().Role(RoleComboBox).Editable(true).Build(),
			Div().Key("combo-edit").Ref(comboEditRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())))
		comboDefaultRef := NewRef()
		comboNonEditRef := NewRef()
		comboInListRef := NewRef()
		comboInTableRef := NewRef()
		blockedRefs = append(blockedRefs, comboDefaultRef, comboNonEditRef, comboInListRef, comboInTableRef)
		children = append(children,
			WithSemantics(NewSemantics().Role(RoleComboBox).Build(),
				Div().Key("combo-def").Ref(comboDefaultRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())),
			WithSemantics(NewSemantics().Role(RoleComboBox).Editable(false).Build(),
				Div().Key("combo-ro").Ref(comboNonEditRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())),
			withRole(RoleList, Div(
				WithSemantics(NewSemantics().Role(RoleComboBox).Build(),
					Div().Key("combo-list").Ref(comboInListRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())),
			)),
			withRole(RoleTable, Div(
				WithSemantics(NewSemantics().Role(RoleComboBox).Editable(false).Build(),
					Div().Key("combo-table").Ref(comboInTableRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())),
			)),
		)
		for i, role := range blockedRoles {
			ref := NewRef()
			blockedRefs = append(blockedRefs, ref)
			children = append(children, withRole(role, Div().Key(fmt.Sprintf("bl-%d", i)).Ref(ref).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())))
		}
		// Button inside RoleList / RoleRow must remain blocked (step 2 beats step 3).
		btnInListRef := NewRef()
		blockedRefs = append(blockedRefs, btnInListRef)
		children = append(children, withRole(RoleList, Div(
			withRole(RoleRow, Div(
				withRole(RoleButton, Div().Ref(btnInListRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())),
			)),
		)))

		// Anonymous focusable Div inside each of the 6 collection containers is exempt.
		for i, role := range exemptContainers {
			ref := NewRef()
			exemptRefs = append(exemptRefs, ref)
			children = append(children, withRole(role, Div(
				Div().Key(fmt.Sprintf("ec-%d", i)).Ref(ref).Focusable(true).Style(NewStyle().Width(10).Height(10).Build()),
			)))
		}
		// Anonymous focusable Div inside each of the 5 non-collection containers (even nested inside RoleList) is blocked.
		for i, role := range blockedContainers {
			ref := NewRef()
			selfListRef := NewRef()
			selfTableRef := NewRef()
			blockedRefs = append(blockedRefs, ref, selfListRef, selfTableRef)
			children = append(children, withRole(RoleList, Div(
				withRole(role, Div().Key(fmt.Sprintf("bcs-list-%d", i)).Ref(selfListRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build()).Children(
					Div().Key(fmt.Sprintf("bc-%d", i)).Ref(ref).Focusable(true).Style(NewStyle().Width(10).Height(10).Build()),
				)),
			)))
			children = append(children, withRole(RoleTable, Div(
				withRole(role, Div().Key(fmt.Sprintf("bcs-table-%d", i)).Ref(selfTableRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())),
			)))
		}
		// Rich text link (kindTextLink) is blocked.
		children = append(children, Rich(Span("go").Link(func(*Cx) {})).Style(NewStyle().Width(40).Height(16).Build()))
		// Anonymous focusable Div inside Overlay hosted under RoleList must NOT inherit RoleList exemption across overlay boundary.
		ovAnonRef := NewRef()
		blockedRefs = append(blockedRefs, ovAnonRef)
		children = append(children, withRole(RoleList, Div(
			Overlay(OverlaySpec{
				Position: &Point{X: 0, Y: 0},
				Content: func(*Cx) Element {
					return Div().Ref(ovAnonRef).Focusable(true).Style(NewStyle().Width(10).Height(10).Build())
				},
			}),
		)))

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  400,
			Height: 400,
			Root:   Div(children...).Style(NewStyle().Width(400).Height(400).Build()),
		})
		defer hc.Close()
		hc.Frame()

		allOrder := hc.FocusOrder()
		if len(allOrder) <= 32 {
			t.Fatalf("expected >32 total tab stops for stack-buffer spill test, got %d", len(allOrder))
		}

		app.SetFullKeyboardAccessOverride(false)
		fkaOrder := hc.FocusOrder()
		wantExempt := make([]uint64, len(exemptRefs))
		for idx, ref := range exemptRefs {
			wantExempt[idx] = uint64(ref.NodeID())
		}
		if !slices.Equal(fkaOrder, wantExempt) {
			t.Fatalf("FocusOrder(FKA=false) len=%d got=%v want=%v", len(fkaOrder), fkaOrder, wantExempt)
		}
		for _, bRef := range blockedRefs {
			if slices.Contains(fkaOrder, uint64(bRef.NodeID())) {
				t.Fatalf("blocked node %d leaked into FocusOrder(FKA=false)", bRef.NodeID())
			}
		}

		// Clear override restores FullKeyboardAccess == true.
		app.ClearFullKeyboardAccessOverride()
		if !slices.Equal(hc.FocusOrder(), allOrder) {
			t.Fatal("ClearFullKeyboardAccessOverride did not restore full FocusOrder")
		}

		// Tab traversal under FKA=false visits Editable(true) RoleComboBox and skips default/Editable(false) RoleComboBox.
		appCombo := NewApp()
		defer appCombo.closeApp()
		appCombo.SetFullKeyboardAccessOverride(false)
		cStart, cDefault, cEdit, cReadOnly, cEnd := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hcCombo := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appCombo,
			Width:  320,
			Height: 60,
			Root: Row(
				withRole(RoleTextField, Div().Ref(cStart).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())),
				WithSemantics(NewSemantics().Role(RoleComboBox).Build(), Div().Ref(cDefault).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())),
				WithSemantics(NewSemantics().Role(RoleComboBox).Editable(true).Build(), Div().Ref(cEdit).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())),
				WithSemantics(NewSemantics().Role(RoleComboBox).Editable(false).Build(), Div().Ref(cReadOnly).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())),
				withRole(RoleTextField, Div().Ref(cEnd).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())),
			).Style(NewStyle().Width(320).Height(60).Build()),
		})
		defer hcCombo.Close()
		hcCombo.Frame()
		for _, want := range []NodeID{cStart.NodeID(), cEdit.NodeID(), cEnd.NodeID()} {
			hcCombo.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
			hcCombo.Settle()
			if hcCombo.FocusedNode() != uint64(want) {
				t.Fatalf("RoleComboBox FKA=false Tab focused %d, want %d", hcCombo.FocusedNode(), want)
			}
		}
	})

	t.Run("FKA_31_32_33_stack_spill_and_click_button_tab_step", func(t *testing.T) {
		for _, count := range []int{31, 32, 33} {
			app := NewApp()
			refs := make([]*Ref, count)
			els := make([]Element, count)
			for idx := range count {
				refs[idx] = NewRef()
				role := RoleButton
				if idx%2 == 0 {
					role = RoleTextField
				}
				els[idx] = withRole(role, Div().Key(fmt.Sprintf("n-%d", idx)).Ref(refs[idx]).Focusable(true).
					Style(NewStyle().Width(10).Height(10).Build()))
			}
			hc := newHeadlessCore(corebridge.HeadlessConfig{
				App:    app,
				Width:  400,
				Height: 100,
				Root:   Row(els...).Style(NewStyle().Width(400).Height(100).Build()),
			})
			hc.Frame()
			if got := len(hc.FocusOrder()); got != count {
				t.Fatalf("count=%d FKA=true FocusOrder len=%d", count, got)
			}
			app.SetFullKeyboardAccessOverride(false)
			wantCount := (count + 1) / 2
			order := hc.FocusOrder()
			if len(order) != wantCount {
				t.Fatalf("count=%d FKA=false FocusOrder len=%d, want %d", count, len(order), wantCount)
			}
			// Tab from nothing enters first eligible stop, Shift+Tab wraps to last eligible stop.
			hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
			hc.Settle()
			if hc.FocusedNode() != uint64(refs[0].NodeID()) {
				t.Fatalf("count=%d Tab focused %d, want %d", count, hc.FocusedNode(), refs[0].NodeID())
			}
			hc.SendKey(corebridge.KeyInput{Key: string(KeyTab), Modifiers: uint8(ModifierShift)})
			hc.Settle()
			lastEligible := refs[(wantCount-1)*2].NodeID()
			if hc.FocusedNode() != uint64(lastEligible) {
				t.Fatalf("count=%d Shift+Tab focused %d, want %d", count, hc.FocusedNode(), lastEligible)
			}
			hc.Close()
			app.closeApp()
		}

		// Click Button between InputA and InputB while FKA=false, then Tab -> InputB and Shift+Tab -> InputA.
		app := NewApp()
		defer app.closeApp()
		app.SetFullKeyboardAccessOverride(false)
		refA, refBtn, refB := NewRef(), NewRef(), NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  300,
			Height: 60,
			Root: Row(
				withRole(RoleTextField, Div().Ref(refA).Focusable(true).Style(NewStyle().Width(80).Height(40).Build())),
				withRole(RoleButton, Div().Ref(refBtn).Focusable(true).Style(NewStyle().Width(80).Height(40).Build())),
				withRole(RoleTextField, Div().Ref(refB).Focusable(true).Style(NewStyle().Width(80).Height(40).Build())),
			).Style(NewStyle().Width(300).Height(60).Build()),
		})
		defer hc.Close()
		hc.Frame()

		clickBtn := func() {
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 20}})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: Point{X: 120, Y: 20}})
		}
		clickBtn()
		hc.Settle()
		if hc.FocusedNode() != uint64(refBtn.NodeID()) {
			t.Fatalf("clicking button focused %d, want %d", hc.FocusedNode(), refBtn.NodeID())
		}
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		if hc.FocusedNode() != uint64(refB.NodeID()) {
			t.Fatalf("Tab after clicking button focused %d, want InputB %d", hc.FocusedNode(), refB.NodeID())
		}
		clickBtn()
		hc.Settle()
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab), Modifiers: uint8(ModifierShift)})
		hc.Settle()
		if hc.FocusedNode() != uint64(refA.NodeID()) {
			t.Fatalf("Shift+Tab after clicking button focused %d, want InputA %d", hc.FocusedNode(), refA.NodeID())
		}
	})

	t.Run("FKA_roving_group_fallback_and_pure_toolbar_skip", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		beforeRef := NewRef()
		row1Ref := NewRef()
		inlineBtnRef := NewRef()
		row2Ref := NewRef()
		afterRef := NewRef()
		tbBtn1Ref := NewRef()
		tbBtn2Ref := NewRef()
		scanBtnRef := NewRef()
		scanHiddenRowRef := NewRef()
		scanNestedCellRef := NewRef()
		scanFallbackRowRef := NewRef()
		emptyRovingRef := NewRef()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  400,
			Height: 360,
			Root: Div().Style(NewStyle().Column().Width(400).Height(360).Build()).Children(
				withRole(RoleTextField, Div().Ref(beforeRef).Focusable(true).Style(NewStyle().Width(120).Height(24).Build())),
				RovingGroup(RovingOptions{Orientation: RovingVertical},
					withRole(RoleList, Div().Style(NewStyle().Column().Width(200).Height(80).Build()).Children(
						withRole(RoleListItem, Div().Ref(row1Ref).Focusable(true).Style(NewStyle().Row().Width(200).Height(32).Build()).Children(
							withRole(RoleButton, Div().Ref(inlineBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
						)),
						withRole(RoleListItem, Div().Ref(row2Ref).Focusable(true).Style(NewStyle().Width(200).Height(32).Build())),
					)),
				),
				RovingGroup(RovingOptions{Orientation: RovingHorizontal},
					withRole(RoleToolbar, Div().Focusable(true).Style(NewStyle().Row().Width(200).Height(32).Build()).Children(
						withRole(RoleButton, Div().Ref(tbBtn1Ref).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
						withRole(RoleButton, Div().Ref(tbBtn2Ref).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
					)),
				),
				RovingGroup(RovingOptions{Orientation: RovingVertical},
					withRole(RoleList, Div().Style(NewStyle().Column().Width(200).Height(120).Build()).Children(
						withRole(RoleListItem, Div().Style(NewStyle().Width(200).Height(24).Build()).Children(
							withRole(RoleButton, Div().Ref(scanBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())),
						)),
						withRole(RoleListItem, Div().Ref(scanHiddenRowRef).Focusable(true).Style(NewStyle().Hidden(true).Width(200).Height(20).Build())),
						RovingGroup(RovingOptions{Orientation: RovingHorizontal},
							withRole(RoleToolbar, Div().Style(NewStyle().Row().Width(200).Height(20).Build()).Children(
								withRole(RoleButton, Div().Focusable(true).Style(NewStyle().Width(50).Height(18).Build())),
							)),
						),
						RovingGroup(RovingOptions{Orientation: RovingHorizontal},
							withRole(RoleRow, Div().Style(NewStyle().Row().Width(200).Height(20).Build()).Children(
								withRole(RoleCell, Div().Ref(scanNestedCellRef).Focusable(true).Style(NewStyle().Width(50).Height(18).Build())),
							)),
						),
						withRole(RoleListItem, Div().Ref(scanFallbackRowRef).Focusable(true).Style(NewStyle().Width(200).Height(20).Build())),
					)),
				),
				RovingGroup(RovingOptions{Orientation: RovingVertical},
					Div().Ref(emptyRovingRef).Style(NewStyle().Width(40).Height(10).Build()),
				),
				withRole(RoleTextField, Div().Ref(afterRef).Focusable(true).Style(NewStyle().Width(120).Height(24).Build())),
			),
		})
		defer hc.Close()
		hc.Frame()

		clickNode := func(targetRef *Ref) {
			t.Helper()
			target := hc.win.pipeline.tree.arena.resolve(targetRef.NodeID())
			if target == nil {
				t.Fatalf("missing node for ref %v", targetRef.NodeID())
			}
			winBounds, ok := nodeWindowBounds(hc.win.pipeline.tree, target)
			if !ok {
				t.Fatalf("missing window bounds for node %d", target.id)
			}
			pos := Point{X: winBounds.X + winBounds.Width/2, Y: winBounds.Y + winBounds.Height/2}
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
			hc.Settle()
		}

		clickNode(inlineBtnRef)
		if hc.FocusedNode() != uint64(inlineBtnRef.NodeID()) {
			t.Fatalf("clicking inline RoleButton focused %d, want %d", hc.FocusedNode(), inlineBtnRef.NodeID())
		}
		clickNode(scanBtnRef)
		if hc.FocusedNode() != uint64(scanBtnRef.NodeID()) {
			t.Fatalf("clicking scan inline RoleButton focused %d, want %d", hc.FocusedNode(), scanBtnRef.NodeID())
		}
		clickNode(beforeRef)
		if hc.FocusedNode() != uint64(beforeRef.NodeID()) {
			t.Fatalf("clicking before field focused %d, want %d", hc.FocusedNode(), beforeRef.NodeID())
		}

		app.SetFullKeyboardAccessOverride(false)
		wantOrder := []uint64{
			uint64(beforeRef.NodeID()),
			uint64(row1Ref.NodeID()),
			uint64(scanNestedCellRef.NodeID()),
			uint64(afterRef.NodeID()),
		}
		if gotOrder := hc.FocusOrder(); !slices.Equal(gotOrder, wantOrder) {
			t.Fatalf("FocusOrder(FKA=false) = %v, want %v", gotOrder, wantOrder)
		}

		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		if hc.FocusedNode() != uint64(row1Ref.NodeID()) {
			t.Fatalf("Tab from beforeRef focused %d, want row1 %d", hc.FocusedNode(), row1Ref.NodeID())
		}
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		if hc.FocusedNode() != uint64(scanNestedCellRef.NodeID()) {
			t.Fatalf("Tab past row1 focused %d, want scanNestedCell %d", hc.FocusedNode(), scanNestedCellRef.NodeID())
		}
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		if hc.FocusedNode() != uint64(afterRef.NodeID()) {
			t.Fatalf("Tab past scan list focused %d, want afterRef %d", hc.FocusedNode(), afterRef.NodeID())
		}

		clickNode(inlineBtnRef)
		clickNode(afterRef)
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab), Modifiers: uint8(ModifierShift)})
		hc.Settle()
		if hc.FocusedNode() != uint64(scanNestedCellRef.NodeID()) {
			t.Fatalf("Shift+Tab from afterRef focused %d, want scanNestedCell %d", hc.FocusedNode(), scanNestedCellRef.NodeID())
		}
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab), Modifiers: uint8(ModifierShift)})
		hc.Settle()
		if hc.FocusedNode() != uint64(row1Ref.NodeID()) {
			t.Fatalf("Shift+Tab into row1 list focused %d, want row1 %d", hc.FocusedNode(), row1Ref.NodeID())
		}

		tree := hc.win.pipeline.tree
		if got := resolveTabStopForFKA(tree, 0); got != 0 {
			t.Fatalf("resolveTabStopForFKA(0) = %d, want 0", got)
		}
		emptyGroup := tree.arena.resolve(emptyRovingRef.NodeID())
		if got := rovingStopForFKA(tree, emptyGroup); got != nil {
			t.Fatalf("rovingStopForFKA(empty) = %v, want nil", got)
		}

		app2 := NewApp()
		defer app2.closeApp()
		app2.SetFullKeyboardAccessOverride(false)
		btnOnlyRowRef := NewRef()
		plainRowRef := NewRef()
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app2,
			Width:  240,
			Height: 120,
			Root: RovingGroup(RovingOptions{Orientation: RovingVertical},
				withRole(RoleList, Div().Style(NewStyle().Column().Width(200).Height(80).Build()).Children(
					withRole(RoleListItem, Div().Style(NewStyle().Width(200).Height(24).Build()).Children(
						withRole(RoleButton, Div().Ref(btnOnlyRowRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())),
					)),
					withRole(RoleListItem, Div().Ref(plainRowRef).Focusable(true).Style(NewStyle().Width(200).Height(24).Build())),
				)),
			),
		})
		defer hc2.Close()
		hc2.Frame()
		btnNode := hc2.win.pipeline.tree.arena.resolve(btnOnlyRowRef.NodeID())
		winBounds, _ := nodeWindowBounds(hc2.win.pipeline.tree, btnNode)
		pos := Point{X: winBounds.X + 10, Y: winBounds.Y + 10}
		hc2.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
		hc2.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
		hc2.Settle()
		if got := hc2.FocusOrder(); !slices.Equal(got, []uint64{uint64(plainRowRef.NodeID())}) {
			t.Fatalf("document-order plain row fallback FocusOrder = %v, want [%d]", got, plainRowRef.NodeID())
		}

		// Pure RoleToolbar window under FKA=false has no eligible Tab stops -> KeyTab is a clean no-op.
		appTB := NewApp()
		defer appTB.closeApp()
		appTB.SetFullKeyboardAccessOverride(false)
		tbGroupRef := NewRef()
		hcTB := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appTB,
			Width:  200,
			Height: 60,
			Root: RovingGroup(RovingOptions{Orientation: RovingHorizontal},
				withRole(RoleToolbar, Div().Ref(tbGroupRef).Focusable(true).Style(NewStyle().Row().Width(200).Height(40).Build()).Children(
					withRole(RoleButton, Div().Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
					withRole(RoleButton, Div().Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
				)),
			),
		})
		defer hcTB.Close()
		hcTB.Frame()
		// Focusable RoleToolbar itself makes stop == g inside rovingStopForFKA (exemptRovingAncestor node == g arm).
		tbGroupNode := hcTB.win.pipeline.tree.arena.resolve(tbGroupRef.NodeID())
		if got := rovingStopForFKA(hcTB.win.pipeline.tree, tbGroupNode); got != nil {
			t.Fatalf("rovingStopForFKA(focusable toolbar stop==g) = %v, want nil", got)
		}
		hcTB.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hcTB.Settle()
		if hcTB.FocusedNode() != 0 {
			t.Fatalf("KeyTab on pure RoleToolbar under FKA=false focused %d, want 0", hcTB.FocusedNode())
		}

		// Empty Tab traversal (0 focusable nodes) hits len(stops) == 0 early return cleanly.
		appEmpty := NewApp()
		defer appEmpty.closeApp()
		appEmpty.SetFullKeyboardAccessOverride(false)
		hcEmpty := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appEmpty,
			Width:  120,
			Height: 60,
			Root:   Div().Style(NewStyle().Width(120).Height(60).Build()),
		})
		defer hcEmpty.Close()
		hcEmpty.Frame()
		hcEmpty.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hcEmpty.Settle()
		if hcEmpty.FocusedNode() != 0 || len(hcEmpty.FocusOrder()) != 0 {
			t.Fatalf("empty Tab traversal focused=%d order=%v, want 0/[]", hcEmpty.FocusedNode(), hcEmpty.FocusOrder())
		}

		// Unresolved roving ownership in findFocusedTabStopIndex returns -1 when stops exclude the focused node's group.
		if idx := findFocusedTabStopIndex(tree, []NodeID{afterRef.NodeID()}, row1Ref.NodeID()); idx != -1 {
			t.Fatalf("findFocusedTabStopIndex unresolved roving ownership = %d, want -1", idx)
		}
		if idx := findFocusedTabStopIndex(tree, []NodeID{afterRef.NodeID()}, beforeRef.NodeID()); idx != -1 {
			t.Fatalf("findFocusedTabStopIndex non-roving miss = %d, want -1", idx)
		}
	})

	t.Run("FKA_lost_focus_and_roving_recovery", func(t *testing.T) {
		// 1. Removing focused A in [A(text), B(button), C(text)] under FKA=false restores C (never B).
		app := NewApp()
		defer app.closeApp()
		app.SetFullKeyboardAccessOverride(false)
		showA := NewState(true)
		refA, refB, refC := NewRef(), NewRef(), NewRef()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  300,
			Height: 80,
			Root: Func(func(cx *Cx) Element {
				var kids []Element
				if showA.Get(cx) {
					kids = append(kids, withRole(RoleTextField, Div().Key("a").Ref(refA).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())))
				}
				kids = append(kids,
					withRole(RoleButton, Div().Key("b").Ref(refB).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())),
					withRole(RoleTextField, Div().Key("c").Ref(refC).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())),
				)
				return Row(kids...).Style(NewStyle().Width(300).Height(80).Build())
			}),
		})
		defer hc.Close()
		hc.Frame()
		// Shift+Tab from unfocused window under FKA=false enters last eligible stop C (hits anchorIdx<0 reverse arm).
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab), Modifiers: uint8(ModifierShift)})
		hc.Settle()
		if hc.FocusedNode() != uint64(refC.NodeID()) {
			t.Fatalf("initial Shift+Tab from unfocused focused %d, want C %d", hc.FocusedNode(), refC.NodeID())
		}
		// Tab wraps from C to A.
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		if hc.FocusedNode() != uint64(refA.NodeID()) {
			t.Fatalf("Tab wrap focused %d, want A %d", hc.FocusedNode(), refA.NodeID())
		}
		showA.Set(false)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("FKA=false lost-focus recovery VerifyIncremental: %v", err)
		}
		if hc.FocusedNode() != uint64(refC.NodeID()) {
			t.Fatalf("removing focused A under FKA=false restored %d (B=%d), want C %d",
				hc.FocusedNode(), refB.NodeID(), refC.NodeID())
		}

		// 2. Same recovery inside an Overlay under FKA=false restores C (never B).
		appOv := NewApp()
		defer appOv.closeApp()
		appOv.SetFullKeyboardAccessOverride(false)
		showOvA := NewState(true)
		ovRefA, ovRefB, ovRefC := NewRef(), NewRef(), NewRef()
		hcOv := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appOv,
			Width:  300,
			Height: 160,
			Root: Div().Style(NewStyle().Width(300).Height(160).Build()).Children(
				Overlay(OverlaySpec{
					AnchorRect: &Rect{X: 10, Y: 10, Width: 40, Height: 20},
					Placement:  OverlayBelow,
					Content: func(cx *Cx) Element {
						var kids []Element
						if showOvA.Get(cx) {
							kids = append(kids, withRole(RoleTextField, Div().Key("ova").Ref(ovRefA).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())))
						}
						kids = append(kids,
							withRole(RoleButton, Div().Key("ovb").Ref(ovRefB).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
							withRole(RoleTextField, Div().Key("ovc").Ref(ovRefC).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
						)
						return Row(kids...).Style(NewStyle().Width(220).Height(40).Build())
					},
				}),
			),
		})
		defer hcOv.Close()
		hcOv.Frame()
		hcOv.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hcOv.Settle()
		if hcOv.FocusedNode() != uint64(ovRefA.NodeID()) {
			t.Fatalf("overlay Tab focused %d, want ovA %d", hcOv.FocusedNode(), ovRefA.NodeID())
		}
		showOvA.Set(false)
		hcOv.Settle()
		if err := hcOv.VerifyIncremental(); err != nil {
			t.Fatalf("overlay FKA=false recovery VerifyIncremental: %v", err)
		}
		if hcOv.FocusedNode() != uint64(ovRefC.NodeID()) {
			t.Fatalf("overlay removing focused ovA under FKA=false restored %d (ovB=%d), want ovC %d",
				hcOv.FocusedNode(), ovRefB.NodeID(), ovRefC.NodeID())
		}

		// 3. Roving arrow keys under FKA=false + deleting focused roving slots restores exempt ancestor or next eligible slot.
		appRov := NewApp()
		defer appRov.closeApp()
		appRov.SetFullKeyboardAccessOverride(false)
		showInlineBtn := NewState(true)
		showRow1 := NewState(true)
		showNested := NewState(true)
		row1Ref := NewRef()
		inlineBtnRef := NewRef()
		midBtnRef := NewRef()
		row2Ref := NewRef()
		nestedCellRef := NewRef()
		hcRov := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appRov,
			Width:  300,
			Height: 240,
			Root: Func(func(cx *Cx) Element {
				var items []Element
				if showRow1.Get(cx) {
					var row1Kids []Element
					if showInlineBtn.Get(cx) {
						row1Kids = append(row1Kids, withRole(RoleButton, Div().Key("inline-btn").Ref(inlineBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())))
					}
					items = append(items, withRole(RoleListItem, Div().Key("row1").Ref(row1Ref).Focusable(true).Style(NewStyle().Row().Width(200).Height(28).Build()).Children(row1Kids...)))
				}
				items = append(items,
					withRole(RoleButton, Div().Key("mid-btn").Ref(midBtnRef).Focusable(true).Style(NewStyle().Width(80).Height(24).Build())),
					withRole(RoleListItem, Div().Key("row2").Ref(row2Ref).Focusable(true).Style(NewStyle().Width(200).Height(28).Build())),
				)
				if showNested.Get(cx) {
					items = append(items, RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						withRole(RoleRow, Div().Key("nested-row").Style(NewStyle().Row().Width(200).Height(28).Build()).Children(
							withRole(RoleCell, Div().Key("nested-cell").Ref(nestedCellRef).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
						)),
					))
				}
				return RovingGroup(RovingOptions{Orientation: RovingVertical},
					withRole(RoleList, Div().Style(NewStyle().Column().Width(220).Height(200).Build()).Children(items...)),
				)
			}),
		})
		defer hcRov.Close()
		hcRov.Frame()
		// Tab enters row1; Down arrow moves to non-exempt child inlineBtn.
		hcRov.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hcRov.Settle()
		if hcRov.FocusedNode() != uint64(row1Ref.NodeID()) {
			t.Fatalf("roving Tab focused %d, want row1 %d", hcRov.FocusedNode(), row1Ref.NodeID())
		}
		hcRov.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
		hcRov.Settle()
		if hcRov.FocusedNode() != uint64(inlineBtnRef.NodeID()) {
			t.Fatalf("roving KeyDown under FKA=false focused %d, want inlineBtn %d", hcRov.FocusedNode(), inlineBtnRef.NodeID())
		}
		// Deleting focused inlineBtn restores exempt ancestor row1 (never midBtn).
		showInlineBtn.Set(false)
		hcRov.Settle()
		if err := hcRov.VerifyIncremental(); err != nil {
			t.Fatalf("roving inlineBtn delete VerifyIncremental: %v", err)
		}
		if hcRov.FocusedNode() != uint64(row1Ref.NodeID()) {
			t.Fatalf("deleting inlineBtn restored %d, want exempt ancestor row1 %d", hcRov.FocusedNode(), row1Ref.NodeID())
		}
		// Deleting focused row1 skips non-exempt midBtn and restores eligible row2.
		showRow1.Set(false)
		hcRov.Settle()
		if err := hcRov.VerifyIncremental(); err != nil {
			t.Fatalf("roving row1 delete VerifyIncremental: %v", err)
		}
		if hcRov.FocusedNode() != uint64(row2Ref.NodeID()) {
			t.Fatalf("deleting row1 restored %d (midBtn=%d), want row2 %d",
				hcRov.FocusedNode(), midBtnRef.NodeID(), row2Ref.NodeID())
		}
		// Arrow down to nested roving cell, then delete nested roving group -> restores row2 (never midBtn).
		hcRov.SendKey(corebridge.KeyInput{Key: string(KeyDown)})
		hcRov.Settle()
		if hcRov.FocusedNode() != uint64(nestedCellRef.NodeID()) {
			t.Fatalf("roving KeyDown to nested cell focused %d, want %d", hcRov.FocusedNode(), nestedCellRef.NodeID())
		}
		showNested.Set(false)
		hcRov.Settle()
		if err := hcRov.VerifyIncremental(); err != nil {
			t.Fatalf("roving nested delete VerifyIncremental: %v", err)
		}
		if hcRov.FocusedNode() != uint64(row2Ref.NodeID()) {
			t.Fatalf("deleting nested roving group restored %d (midBtn=%d), want row2 %d",
				hcRov.FocusedNode(), midBtnRef.NodeID(), row2Ref.NodeID())
		}

		// 4. R3 P1-2: FKA=false removing focused non-exempt control preserves its position sentinel
		// across main tree (middle & end), overlay (middle & end), mixed roving group, and nested non-exempt subgroup.
		clickRefCenter := func(hc *headlessCore, ref *Ref) {
			t.Helper()
			n := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
			if n == nil {
				t.Fatalf("missing node for ref %v", ref.NodeID())
			}
			b, ok := nodeWindowBounds(hc.win.pipeline.tree, n)
			if !ok {
				t.Fatalf("missing bounds for node %d", n.id)
			}
			pos := Point{X: b.X + b.Width/2, Y: b.Y + b.Height/2}
			hc.win.sendPointer(PointerEvent{Phase: PointerDown, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
			hc.win.sendPointer(PointerEvent{Phase: PointerUp, Type: PointerMouse, PointerID: MousePointerID, Button: PointerButtonPrimary, Position: pos})
			hc.Settle()
		}

		// 4a. Main tree: [input0, input1, midBtn(focused), input2, endBtn(focused)]
		appMainSent := NewApp()
		defer appMainSent.closeApp()
		appMainSent.SetFullKeyboardAccessOverride(false)
		showMidBtn := NewState(true)
		showEndBtn := NewState(true)
		mIn0, mIn1, mMidBtn, mIn2, mEndBtn := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hcMainSent := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appMainSent,
			Width:  420,
			Height: 80,
			Root: Func(func(cx *Cx) Element {
				kids := []Element{
					withRole(RoleTextField, Div().Key("in0").Ref(mIn0).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())),
					withRole(RoleTextField, Div().Key("in1").Ref(mIn1).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())),
				}
				if showMidBtn.Get(cx) {
					kids = append(kids, withRole(RoleButton, Div().Key("mid-btn").Ref(mMidBtn).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())))
				}
				kids = append(kids, withRole(RoleTextField, Div().Key("in2").Ref(mIn2).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())))
				if showEndBtn.Get(cx) {
					kids = append(kids, withRole(RoleButton, Div().Key("end-btn").Ref(mEndBtn).Focusable(true).Style(NewStyle().Width(60).Height(30).Build())))
				}
				return Row(kids...).Style(NewStyle().Width(420).Height(80).Build())
			}),
		})
		defer hcMainSent.Close()
		hcMainSent.Frame()
		clickRefCenter(hcMainSent, mMidBtn)
		if hcMainSent.FocusedNode() != uint64(mMidBtn.NodeID()) {
			t.Fatalf("main sentinel click midBtn focused %d, want %d", hcMainSent.FocusedNode(), mMidBtn.NodeID())
		}
		showMidBtn.Set(false)
		hcMainSent.Settle()
		if err := hcMainSent.VerifyIncremental(); err != nil {
			t.Fatalf("main sentinel middle remove VerifyIncremental: %v", err)
		}
		if hcMainSent.FocusedNode() != uint64(mIn2.NodeID()) {
			t.Fatalf("main removing focused midBtn under FKA=false restored %d (in0=%d), want successor in2 %d",
				hcMainSent.FocusedNode(), mIn0.NodeID(), mIn2.NodeID())
		}
		clickRefCenter(hcMainSent, mEndBtn)
		showEndBtn.Set(false)
		hcMainSent.Settle()
		if err := hcMainSent.VerifyIncremental(); err != nil {
			t.Fatalf("main sentinel end remove VerifyIncremental: %v", err)
		}
		if hcMainSent.FocusedNode() != uint64(mIn2.NodeID()) {
			t.Fatalf("main removing trailing focused endBtn under FKA=false restored %d, want predecessor in2 %d",
				hcMainSent.FocusedNode(), mIn2.NodeID())
		}

		// 4b. Overlay: [ovIn0, ovIn1, ovMidBtn(focused), ovIn2, ovEndBtn(focused)]
		appOvSent := NewApp()
		defer appOvSent.closeApp()
		appOvSent.SetFullKeyboardAccessOverride(false)
		showOvMidBtn := NewState(true)
		showOvEndBtn := NewState(true)
		ovIn0, ovIn1, ovMidBtn, ovIn2, ovEndBtn := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hcOvSent := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appOvSent,
			Width:  420,
			Height: 160,
			Root: Div().Style(NewStyle().Width(420).Height(160).Build()).Children(
				Overlay(OverlaySpec{
					AnchorRect: &Rect{X: 10, Y: 10, Width: 40, Height: 20},
					Placement:  OverlayBelow,
					Content: func(cx *Cx) Element {
						kids := []Element{
							withRole(RoleTextField, Div().Key("ov-in0").Ref(ovIn0).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
							withRole(RoleTextField, Div().Key("ov-in1").Ref(ovIn1).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
						}
						if showOvMidBtn.Get(cx) {
							kids = append(kids, withRole(RoleButton, Div().Key("ov-mid-btn").Ref(ovMidBtn).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())))
						}
						kids = append(kids, withRole(RoleTextField, Div().Key("ov-in2").Ref(ovIn2).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())))
						if showOvEndBtn.Get(cx) {
							kids = append(kids, withRole(RoleButton, Div().Key("ov-end-btn").Ref(ovEndBtn).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())))
						}
						return Row(kids...).Style(NewStyle().Width(340).Height(40).Build())
					},
				}),
			),
		})
		defer hcOvSent.Close()
		hcOvSent.Frame()
		clickRefCenter(hcOvSent, ovMidBtn)
		showOvMidBtn.Set(false)
		hcOvSent.Settle()
		if err := hcOvSent.VerifyIncremental(); err != nil {
			t.Fatalf("overlay sentinel middle remove VerifyIncremental: %v", err)
		}
		if hcOvSent.FocusedNode() != uint64(ovIn2.NodeID()) {
			t.Fatalf("overlay removing focused ovMidBtn under FKA=false restored %d (ovIn0=%d), want ovIn2 %d",
				hcOvSent.FocusedNode(), ovIn0.NodeID(), ovIn2.NodeID())
		}
		clickRefCenter(hcOvSent, ovEndBtn)
		showOvEndBtn.Set(false)
		hcOvSent.Settle()
		if err := hcOvSent.VerifyIncremental(); err != nil {
			t.Fatalf("overlay sentinel end remove VerifyIncremental: %v", err)
		}
		if hcOvSent.FocusedNode() != uint64(ovIn2.NodeID()) {
			t.Fatalf("overlay removing trailing focused ovEndBtn under FKA=false restored %d, want ovIn2 %d",
				hcOvSent.FocusedNode(), ovIn2.NodeID())
		}

		// 4c. Mixed RovingGroup: [row0, row1, midBtn(focused), subToolbar(tbBtn), row2]
		appRovSent := NewApp()
		defer appRovSent.closeApp()
		appRovSent.SetFullKeyboardAccessOverride(false)
		showRovMidBtn := NewState(true)
		showRovSubTB := NewState(true)
		rRow0, rRow1, rMidBtn, rSubTBBtn, rRow2 := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
		hcRovSent := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appRovSent,
			Width:  300,
			Height: 260,
			Root: Func(func(cx *Cx) Element {
				items := []Element{
					withRole(RoleListItem, Div().Key("r0").Ref(rRow0).Focusable(true).Style(NewStyle().Width(200).Height(28).Build())),
					withRole(RoleListItem, Div().Key("r1").Ref(rRow1).Focusable(true).Style(NewStyle().Width(200).Height(28).Build())),
				}
				if showRovMidBtn.Get(cx) {
					items = append(items, withRole(RoleButton, Div().Key("r-mid").Ref(rMidBtn).Focusable(true).Style(NewStyle().Width(80).Height(24).Build())))
				}
				if showRovSubTB.Get(cx) {
					items = append(items, RovingGroup(RovingOptions{Orientation: RovingHorizontal},
						withRole(RoleToolbar, Div().Key("r-subtb").Style(NewStyle().Row().Width(160).Height(24).Build()).Children(
							withRole(RoleButton, Div().Key("r-subtb-btn").Ref(rSubTBBtn).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())),
						)),
					))
				}
				items = append(items, withRole(RoleListItem, Div().Key("r2").Ref(rRow2).Focusable(true).Style(NewStyle().Width(200).Height(28).Build())))
				return RovingGroup(RovingOptions{Orientation: RovingVertical},
					withRole(RoleList, Div().Style(NewStyle().Column().Width(220).Height(220).Build()).Children(items...)),
				)
			}),
		})
		defer hcRovSent.Close()
		hcRovSent.Frame()
		clickRefCenter(hcRovSent, rMidBtn)
		showRovMidBtn.Set(false)
		hcRovSent.Settle()
		if err := hcRovSent.VerifyIncremental(); err != nil {
			t.Fatalf("roving midBtn sentinel remove VerifyIncremental: %v", err)
		}
		if hcRovSent.FocusedNode() != uint64(rRow2.NodeID()) {
			t.Fatalf("roving removing focused midBtn under FKA=false restored %d (row0=%d), want row2 %d",
				hcRovSent.FocusedNode(), rRow0.NodeID(), rRow2.NodeID())
		}
		clickRefCenter(hcRovSent, rSubTBBtn)
		showRovSubTB.Set(false)
		hcRovSent.Settle()
		if err := hcRovSent.VerifyIncremental(); err != nil {
			t.Fatalf("roving nested non-exempt subgroup remove VerifyIncremental: %v", err)
		}
		if hcRovSent.FocusedNode() != uint64(rRow2.NodeID()) {
			t.Fatalf("roving removing focused nested toolbar subgroup under FKA=false restored %d (row0=%d), want row2 %d",
				hcRovSent.FocusedNode(), rRow0.NodeID(), rRow2.NodeID())
		}

		// 5. R3 P2-1: rovingStopForFKAWithLookup checks direct active subgroup before falling back to outer first slot.
		appSub := NewApp()
		defer appSub.closeApp()
		appSub.SetFullKeyboardAccessOverride(false)
		subBefore := NewRef()
		subRow0 := NewRef()
		subRow1Btn := NewRef()
		subRow1Cell := NewRef()
		subTBBtn := NewRef()
		hcSub := newHeadlessCore(corebridge.HeadlessConfig{
			App:    appSub,
			Width:  320,
			Height: 220,
			Root: Div().Style(NewStyle().Column().Width(320).Height(220).Build()).Children(
				withRole(RoleTextField, Div().Ref(subBefore).Focusable(true).Style(NewStyle().Width(120).Height(24).Build())),
				RovingGroup(RovingOptions{Orientation: RovingVertical},
					withRole(RoleList, Div().Style(NewStyle().Column().Width(240).Height(160).Build()).Children(
						withRole(RoleListItem, Div().Ref(subRow0).Focusable(true).Style(NewStyle().Width(200).Height(28).Build())),
						RovingGroup(RovingOptions{Orientation: RovingHorizontal},
							withRole(RoleRow, Div().Style(NewStyle().Row().Width(200).Height(28).Build()).Children(
								withRole(RoleButton, Div().Ref(subRow1Btn).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
								withRole(RoleCell, Div().Ref(subRow1Cell).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
							)),
						),
						RovingGroup(RovingOptions{Orientation: RovingHorizontal},
							withRole(RoleToolbar, Div().Style(NewStyle().Row().Width(200).Height(28).Build()).Children(
								withRole(RoleButton, Div().Ref(subTBBtn).Focusable(true).Style(NewStyle().Width(60).Height(24).Build())),
							)),
						),
					)),
				),
			),
		})
		defer hcSub.Close()
		hcSub.Frame()
		// Focus non-exempt button inside nested exempt-capable subgroup -> Tab from subBefore lands on subRow1Cell (not subRow0).
		clickRefCenter(hcSub, subRow1Btn)
		clickRefCenter(hcSub, subBefore)
		hcSub.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hcSub.Settle()
		if hcSub.FocusedNode() != uint64(subRow1Cell.NodeID()) {
			t.Fatalf("Tab into outer roving group with lastFocused in mixed subgroup focused %d (row0=%d), want subRow1Cell %d",
				hcSub.FocusedNode(), subRow0.NodeID(), subRow1Cell.NodeID())
		}
		// Focus non-exempt button inside pure-button subgroup -> subgroup has no FKA stop -> falls back to outer subRow0.
		clickRefCenter(hcSub, subTBBtn)
		clickRefCenter(hcSub, subBefore)
		hcSub.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hcSub.Settle()
		if hcSub.FocusedNode() != uint64(subRow0.NodeID()) {
			t.Fatalf("Tab into outer roving group with lastFocused in pure-toolbar subgroup focused %d, want outer subRow0 %d",
				hcSub.FocusedNode(), subRow0.NodeID())
		}
	})

	t.Run("live_override_matrix_ReducedMotion_and_FullKeyboardAccess", func(t *testing.T) {
		// Nil receiver guards.
		var nilApp *App
		if got := readPlatformPreferences(nil); got != defaultSystemPreferences() {
			t.Fatalf("readPlatformPreferences(nil) = %+v, want default", got)
		}
		if !nilApp.effectiveFullKeyboardAccess() {
			t.Fatal("nil App effectiveFullKeyboardAccess = false, want true")
		}
		coldCheck := NewApp()
		if !coldCheck.effectiveFullKeyboardAccess() {
			t.Fatal("cold App effectiveFullKeyboardAccess = false, want true")
		}
		coldCheck.closeApp()
		nilApp.SetReducedMotionOverride(true)
		nilApp.ClearReducedMotionOverride()
		nilApp.SetFullKeyboardAccessOverride(true)
		nilApp.ClearFullKeyboardAccessOverride()

		app := NewApp()
		defer app.closeApp()
		cbCalls := 0
		app.OnSystemPreferencesChange(func(SystemPreferences) { cbCalls++ })
		plat := &sysEnvRichPlatform{
			snap: platform.SystemPreferencesSnapshot{
				MotionMode:         platform.MotionFull,
				FullKeyboardAccess: false,
				HasFullKeyboard:    true,
			},
		}
		app.attachPlatform(plat)

		refText1, refBtn, refText2 := NewRef(), NewRef(), NewRef()
		var seenMotion []bool
		var seenFKA []bool
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  300,
			Height: 80,
			Root: Func(func(cx *Cx) Element {
				rm := cx.ReducedMotion()
				fka := cx.FullKeyboardAccess()
				if !cx.app.isVerifyReadOnly() {
					seenMotion = append(seenMotion, rm)
					seenFKA = append(seenFKA, fka)
				}
				return Row(
					withRole(RoleTextField, Div().Ref(refText1).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())),
					withRole(RoleButton, Div().Ref(refBtn).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())),
					withRole(RoleTextField, Div().Ref(refText2).Focusable(true).Style(NewStyle().Width(80).Height(30).Build())),
				).Style(NewStyle().Width(300).Height(80).Build())
			}),
		})
		defer hc.Close()
		hc.Frame()
		wakes := 0
		hc.win.setOnNeedsFrame(func() { wakes++ })

		// --- ReducedMotion matrix ---
		// OS MotionFull -> SetReducedMotionOverride(false) keeps effective false (no wake, 0 callbacks).
		cbCalls, wakes = 0, 0
		app.SetReducedMotionOverride(false)
		app.SetReducedMotionOverride(false) // repeat same mode no-op
		if app.ReducedMotion() || app.PreferenceSources().ReducedMotion.Peek() || wakes != 0 || cbCalls != 0 {
			t.Fatalf("SetReducedMotionOverride(false) on MotionFull: rm=%v wakes=%d cb=%d", app.ReducedMotion(), wakes, cbCalls)
		}
		// OS switches to MotionWithoutMovement -> effective stays false, raw SystemPreferences().ReducedMotion == true.
		plat.mu.Lock()
		plat.snap.MotionMode = platform.MotionWithoutMovement
		plat.mu.Unlock()
		plat.firePrefsWatcher()
		app.drainPost()
		if app.ReducedMotion() || !app.SystemPreferences().ReducedMotion || app.PreferenceSources().ReducedMotion.Peek() {
			t.Fatalf("OS MotionWithoutMovement under force-false override: eff=%v raw=%v src=%v",
				app.ReducedMotion(), app.SystemPreferences().ReducedMotion, app.PreferenceSources().ReducedMotion.Peek())
		}
		// ClearReducedMotionOverride() flips effective to true, notifies reactive source, wakes live window, 0 OnSystemPreferencesChange.
		cbCalls, wakes = 0, 0
		app.ClearReducedMotionOverride()
		hc.Frame()
		if !app.ReducedMotion() || !app.PreferenceSources().ReducedMotion.Peek() || wakes == 0 || cbCalls != 0 || !seenMotion[len(seenMotion)-1] {
			t.Fatalf("ClearReducedMotionOverride flip failed: eff=%v src=%v wakes=%d cb=%d seen=%v",
				app.ReducedMotion(), app.PreferenceSources().ReducedMotion.Peek(), wakes, cbCalls, seenMotion)
		}
		// Repeat ClearReducedMotionOverride() -> idempotent no-op.
		wakes = 0
		app.ClearReducedMotionOverride()
		if wakes != 0 {
			t.Fatalf("repeat ClearReducedMotionOverride woke window %d times", wakes)
		}
		// OS back to MotionFull -> SetReducedMotionOverride(true) flips to true + repeat no-op + ClearReducedMotionOverride() back to false.
		plat.mu.Lock()
		plat.snap.MotionMode = platform.MotionFull
		plat.mu.Unlock()
		plat.firePrefsWatcher()
		app.drainPost()
		cbCalls, wakes = 0, 0
		app.SetReducedMotionOverride(true)
		hc.Frame()
		if !app.ReducedMotion() || !app.PreferenceSources().ReducedMotion.Peek() || wakes == 0 || cbCalls != 0 {
			t.Fatalf("SetReducedMotionOverride(true) failed: eff=%v wakes=%d cb=%d", app.ReducedMotion(), wakes, cbCalls)
		}
		wakes = 0
		app.SetReducedMotionOverride(true) // idempotent no-op
		if wakes != 0 {
			t.Fatalf("repeat SetReducedMotionOverride(true) woke window %d times", wakes)
		}
		// OS switches to MotionWithoutMovement while overrideForceTrue -> ClearReducedMotionOverride() effective stays true (early return).
		plat.mu.Lock()
		plat.snap.MotionMode = platform.MotionWithoutMovement
		plat.mu.Unlock()
		plat.firePrefsWatcher()
		app.drainPost()
		cbCalls, wakes = 0, 0
		app.ClearReducedMotionOverride()
		if !app.ReducedMotion() || wakes != 0 || cbCalls != 0 {
			t.Fatalf("ClearReducedMotionOverride matching OS true: eff=%v wakes=%d cb=%d", app.ReducedMotion(), wakes, cbCalls)
		}

		// --- FullKeyboardAccess matrix ---
		wantNoBtn := []uint64{uint64(refText1.NodeID()), uint64(refText2.NodeID())}
		wantWithBtn := []uint64{uint64(refText1.NodeID()), uint64(refBtn.NodeID()), uint64(refText2.NodeID())}
		if got := hc.FocusOrder(); !slices.Equal(got, wantNoBtn) {
			t.Fatalf("OS FKA=false FocusOrder = %v, want %v", got, wantNoBtn)
		}
		// SetFullKeyboardAccessOverride(false) while OS FKA=false -> effective unchanged early return; Clear also unchanged early return.
		cbCalls, wakes = 0, 0
		app.SetFullKeyboardAccessOverride(false)
		app.ClearFullKeyboardAccessOverride()
		app.ClearFullKeyboardAccessOverride() // followSystem no-op
		if wakes != 0 || cbCalls != 0 {
			t.Fatalf("idempotent FKA override/clear woke window: wakes=%d cb=%d", wakes, cbCalls)
		}
		// SetFullKeyboardAccessOverride(true) flips effective to true, wakes window, 0 callbacks, FocusOrder & Tab include RoleButton.
		cbCalls, wakes = 0, 0
		app.SetFullKeyboardAccessOverride(true)
		hc.Frame()
		if !app.effectiveFullKeyboardAccess() || !app.PreferenceSources().FullKeyboardAccess.Peek() || wakes == 0 || cbCalls != 0 || !seenFKA[len(seenFKA)-1] {
			t.Fatalf("SetFullKeyboardAccessOverride(true) failed: eff=%v wakes=%d cb=%d seen=%v",
				app.effectiveFullKeyboardAccess(), wakes, cbCalls, seenFKA)
		}
		if got := hc.FocusOrder(); !slices.Equal(got, wantWithBtn) {
			t.Fatalf("FKA override=true FocusOrder = %v, want %v", got, wantWithBtn)
		}
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		hc.SendKey(corebridge.KeyInput{Key: string(KeyTab)})
		hc.Settle()
		if hc.FocusedNode() != uint64(refBtn.NodeID()) {
			t.Fatalf("Tab under FKA override=true focused %d, want RoleButton %d", hc.FocusedNode(), refBtn.NodeID())
		}
		wakes = 0
		app.SetFullKeyboardAccessOverride(true) // repeat no-op
		if wakes != 0 {
			t.Fatalf("repeat SetFullKeyboardAccessOverride(true) woke window %d times", wakes)
		}
		// ClearFullKeyboardAccessOverride() restores false, wakes window, 0 callbacks, FocusOrder excludes RoleButton.
		cbCalls, wakes = 0, 0
		app.ClearFullKeyboardAccessOverride()
		hc.Frame()
		if app.effectiveFullKeyboardAccess() || app.PreferenceSources().FullKeyboardAccess.Peek() || wakes == 0 || cbCalls != 0 || seenFKA[len(seenFKA)-1] {
			t.Fatalf("ClearFullKeyboardAccessOverride failed: eff=%v wakes=%d cb=%d seen=%v",
				app.effectiveFullKeyboardAccess(), wakes, cbCalls, seenFKA)
		}
		if got := hc.FocusOrder(); !slices.Equal(got, wantNoBtn) {
			t.Fatalf("after ClearFullKeyboardAccessOverride FocusOrder = %v, want %v", got, wantNoBtn)
		}
	})

	t.Run("phase_and_cross_thread_guards_and_hot_struct_sizes", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		for _, phase := range []framePhase{phaseBuild, phaseStyle, phaseMeasure, phasePaint, phaseVerifyReadOnly, phaseDisposing} {
			app.withPhase(phase, func() {
				expectPanic(t, "SetReducedMotionOverride/"+phase.String(), func() { app.SetReducedMotionOverride(true) })
				expectPanic(t, "ClearReducedMotionOverride/"+phase.String(), func() { app.ClearReducedMotionOverride() })
				expectPanic(t, "SetFullKeyboardAccessOverride/"+phase.String(), func() { app.SetFullKeyboardAccessOverride(false) })
				expectPanic(t, "ClearFullKeyboardAccessOverride/"+phase.String(), func() { app.ClearFullKeyboardAccessOverride() })
				expectPanic(t, "SetTextScaleRange/"+phase.String(), func() { app.SetTextScaleRange(1, 2) })
				expectPanic(t, "OnSystemPreferencesChange/"+phase.String(), func() { app.OnSystemPreferencesChange(nil) })
				expectPanic(t, "SetTheme/"+phase.String(), func() { app.SetTheme(DarkTheme()) })
			})
		}
		app.withPhase(phaseDisposing, func() {
			expectPanic(t, "SystemPreferences/disposing", func() { _ = app.SystemPreferences() })
			expectPanic(t, "PreferenceSources/disposing", func() { _ = app.PreferenceSources() })
			expectPanic(t, "ReducedMotion/disposing", func() { _ = app.ReducedMotion() })
		})

		if unsafe.Sizeof(threadGuard{}) > 0 {
			setters := []struct {
				op string
				fn func()
			}{
				{"App.SetReducedMotionOverride", func() { app.SetReducedMotionOverride(true) }},
				{"App.ClearReducedMotionOverride", func() { app.ClearReducedMotionOverride() }},
				{"App.SetFullKeyboardAccessOverride", func() { app.SetFullKeyboardAccessOverride(false) }},
				{"App.ClearFullKeyboardAccessOverride", func() { app.ClearFullKeyboardAccessOverride() }},
				{"App.SetTextScaleRange", func() { app.SetTextScaleRange(1, 2) }},
				{"App.OnSystemPreferencesChange", func() { app.OnSystemPreferencesChange(nil) }},
				{"App.SetTheme", func() { app.SetTheme(DarkTheme()) }},
			}
			var wg sync.WaitGroup
			for _, tc := range setters {
				wg.Go(func() {
					var pv any
					func() {
						defer func() { pv = recover() }()
						tc.fn()
					}()
					want := lifecyclePhaseError{op: tc.op, phase: "non-UI thread"}
					if pv != want {
						t.Errorf("cross-thread %s panic = %#v, want %#v", tc.op, pv, want)
					}
				})
			}
			wg.Wait()
		}

		// Hot struct exact 0-byte growth assertions (64-bit).
		if unsafe.Sizeof(uintptr(0)) == 8 {
			if got := unsafe.Sizeof(RenderNode{}); got != 168 {
				t.Fatalf("sizeof(RenderNode) = %d, want 168", got)
			}
			if got := typePtrData(reflect.TypeFor[RenderNode]()); got != 32 {
				t.Fatalf("ptrdata(RenderNode) = %d, want 32", got)
			}
			if got := unsafe.Sizeof(semNode{}); got != 200 {
				t.Fatalf("sizeof(semNode) = %d, want 200", got)
			}
			if got := typePtrData(reflect.TypeFor[semNode]()); got != 184 {
				t.Fatalf("ptrdata(semNode) = %d, want 184", got)
			}
			if got := unsafe.Sizeof(TextSpan{}); got != 56 {
				t.Fatalf("sizeof(TextSpan) = %d, want 56", got)
			}
			if got := typePtrData(reflect.TypeFor[TextSpan]()); got != 24 {
				t.Fatalf("ptrdata(TextSpan) = %d, want 24", got)
			}
			if got := unsafe.Sizeof(DivElement{}); got != 144 {
				t.Fatalf("sizeof(DivElement) = %d, want 144", got)
			}
			if got := unsafe.Sizeof(resolvedStyle{}); got != 312 {
				t.Fatalf("sizeof(resolvedStyle) = %d, want 312", got)
			}
			if got := unsafe.Sizeof(Color{}); got != 20 {
				t.Fatalf("sizeof(Color) = %d, want 20", got)
			}
			if got := unsafe.Sizeof(ResolvedColor{}); got != 16 {
				t.Fatalf("sizeof(ResolvedColor) = %d, want 16", got)
			}
		}
	})
}
