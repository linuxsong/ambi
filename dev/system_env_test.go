package dev_test

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func TestHeadlessSystemEnvBlackBox(t *testing.T) {
	t.Run("SetSystemPreferences_accent_normalization_reduced_motion_and_no_forced_frame", func(t *testing.T) {
		// Nil Headless is a safe no-op.
		var nilH *dev.Headless
		nilH.SetSystemPreferences(core.SystemPreferences{Appearance: core.AppearanceDark})
		nilH.SetSystemLocale(core.Locale{RegionalFormat: "fr-FR"})

		var (
			gotAppearance    core.Appearance
			gotAccent        core.Color
			gotHasAccent     bool
			gotReducedMotion bool
			gotBold          bool
			gotScale         float32
			gotHighContrast  bool
			gotForcedColors  bool
			gotReducedTrans  bool
			gotScreenReader  bool
			gotFKA           bool
		)
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			gotAppearance = cx.Appearance()
			gotAccent, gotHasAccent = cx.AccentColor()
			gotReducedMotion = cx.ReducedMotion()
			gotBold = cx.BoldText()
			gotScale = cx.TextScale()
			gotHighContrast = cx.HighContrast()
			gotForcedColors = cx.ForcedColors()
			gotReducedTrans = cx.ReducedTransparency()
			gotScreenReader = cx.ScreenReaderActive()
			gotFKA = cx.FullKeyboardAccess()
			return core.Div().Style(core.NewStyle().Width(200).Height(80).Build())
		}), dev.WithSize(200, 80))
		defer h.Close()

		var cbPrefs []core.SystemPreferences
		h.App().OnSystemPreferencesChange(func(p core.SystemPreferences) {
			cbPrefs = append(cbPrefs, p)
		})

		rendersBefore := h.Counters().Renders

		// Semantic AccentColor clears HasAccentColor and zeroes AccentColor.
		h.SetSystemPreferences(core.SystemPreferences{
			Appearance:          core.AppearanceDark,
			AccentColor:         core.ColorAccent,
			HasAccentColor:      true,
			ReducedMotion:       true,
			ReducedTransparency: true,
			HighContrast:        true,
			ForcedColors:        true,
			BoldText:            true,
			TextScale:           1.5,
			DoubleClickInterval: 450 * time.Millisecond,
			DragThreshold:       8,
			CaretBlinkInterval:  600 * time.Millisecond,
			FullKeyboardAccess:  false,
			ScreenReaderActive:  true,
		})
		if h.Counters().Renders != rendersBefore {
			t.Fatalf("SetSystemPreferences forced Frame(): renders %d -> %d", rendersBefore, h.Counters().Renders)
		}
		if sp := h.App().SystemPreferences(); sp.HasAccentColor || sp.AccentColor != (core.Color{}) {
			t.Fatalf("semantic AccentColor was not cleared: %+v", sp)
		}
		if !h.App().ReducedMotion() {
			t.Fatal("ReducedMotion=true did not set App.ReducedMotion()")
		}
		h.Frame()
		if gotAppearance != core.AppearanceDark || gotHasAccent || gotAccent != (core.Color{}) ||
			!gotReducedMotion || !gotBold || gotScale != 1.5 ||
			!gotHighContrast || !gotForcedColors || !gotReducedTrans || !gotScreenReader || gotFKA {
			t.Fatalf("Cx prefs mismatch after semantic accent: app=%v accent=(%v,%v) rm=%v bold=%v scale=%v hc=%v fc=%v rt=%v sr=%v fka=%v",
				gotAppearance, gotAccent, gotHasAccent, gotReducedMotion, gotBold, gotScale,
				gotHighContrast, gotForcedColors, gotReducedTrans, gotScreenReader, gotFKA)
		}

		// Transparent AccentColor clears HasAccentColor and zeroes AccentColor; ReducedMotion=false maps to MotionFull.
		h.SetSystemPreferences(core.SystemPreferences{
			Appearance:         core.AppearanceLight,
			AccentColor:        core.RGBA(0x225588, 0),
			HasAccentColor:     true,
			ReducedMotion:      false,
			FullKeyboardAccess: true,
		})
		if sp := h.App().SystemPreferences(); sp.HasAccentColor || sp.AccentColor != (core.Color{}) {
			t.Fatalf("transparent AccentColor was not cleared: %+v", sp)
		}
		if h.App().ReducedMotion() {
			t.Fatal("ReducedMotion=false did not map back to MotionFull")
		}
		h.Frame()
		if gotAppearance != core.AppearanceLight || gotHasAccent || gotReducedMotion || !gotFKA {
			t.Fatalf("Cx prefs mismatch after transparent accent: app=%v hasAccent=%v rm=%v fka=%v",
				gotAppearance, gotHasAccent, gotReducedMotion, gotFKA)
		}

		// Translucent literal AccentColor normalizes to opaque sRGB literal.
		h.SetSystemPreferences(core.SystemPreferences{
			Appearance:     core.AppearanceDark,
			AccentColor:    core.RGBA(0x1a73e8, 0.4),
			HasAccentColor: true,
		})
		h.Frame()
		wantAccent := core.Hex("#1a73e8").Resolve(nil)
		if !gotHasAccent || gotAccent.Resolve(nil) != wantAccent {
			t.Fatalf("literal AccentColor = (%+v, %v), want (%+v, true)", gotAccent.Resolve(nil), gotHasAccent, wantAccent)
		}
		if len(cbPrefs) != 3 {
			t.Fatalf("OnSystemPreferencesChange count = %d, want 3", len(cbPrefs))
		}
	})

	t.Run("SetSystemLocale_lossless_round_trip_LC_NUMERIC_C_grouping_and_FirstWeekday", func(t *testing.T) {
		// Construct a core.Locale carrying unexported LC_NUMERIC=C sentinel and custom
		// NumberGrouping via corebridge, then round-trip it through public dev.Headless.SetSystemLocale.
		seedHandle := corebridge.NewHeadless(corebridge.HeadlessConfig{
			Width:  100,
			Height: 40,
			Root:   core.Div().Style(core.NewStyle().Width(100).Height(40).Build()),
		})
		defer seedHandle.Close()
		seedApp := seedHandle.App().(*core.App)

		wed := time.Wednesday
		wantGrouping := corebridge.NumberGroupingDTO{
			Kind:       corebridge.NumberGroupingPattern,
			Sizes:      [8]uint8{4, 2},
			Count:      2,
			RepeatLast: true,
		}
		seedHandle.SetSystemLocale(corebridge.LocaleDTO{
			Languages:            []string{"de-DE", "en-US"},
			RegionalFormat:       "de-DE",
			FirstWeekday:         &wed,
			HourCycle:            corebridge.HourCycle24,
			SourceRegionalFormat: "de-DE",
			NumberFormatRegion:   "C",
			HasNumberSource:      true,
			NumberGrouping:       wantGrouping,
		})
		seededLocale := seedApp.SystemLocale()

		var observed core.Locale
		h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
			observed = cx.Locale()
			return core.Div().Style(core.NewStyle().Width(100).Height(40).Build())
		}), dev.WithSize(100, 40))
		defer h.Close()

		rendersBefore := h.Counters().Renders
		h.SetSystemLocale(seededLocale)
		if h.Counters().Renders != rendersBefore {
			t.Fatalf("SetSystemLocale forced Frame(): renders %d -> %d", rendersBefore, h.Counters().Renders)
		}
		h.Frame()

		// Verify LC_NUMERIC=C overrides de-DE separators ("." and ","), FirstWeekday preserved,
		// and all 10 DTO fields survived losslessly through dev -> corebridge -> core.
		if observed.RegionalFormat != "de-DE" ||
			observed.ResolvedFirstWeekday() != time.Wednesday ||
			observed.ResolvedHourCycle() != core.HourCycle24 ||
			observed.ResolvedDecimalSeparator() != "." ||
			observed.ResolvedGroupingSeparator() != "," {
			t.Fatalf("lossless round-trip locale resolved wrong: %+v", observed)
		}
		encoded := corebridge.EncodeLocale(h.App().SystemLocale())
		if !slices.Equal(encoded.Languages, []string{"de-DE", "en-US"}) ||
			encoded.SourceRegionalFormat != "de-DE" ||
			encoded.NumberFormatRegion != "C" ||
			!encoded.HasNumberSource ||
			encoded.NumberGrouping != wantGrouping ||
			encoded.FirstWeekday == nil || *encoded.FirstWeekday != time.Wednesday {
			t.Fatalf("lossless DTO mismatch after dev.SetSystemLocale: %+v", encoded)
		}
		// Direct RegionalFormat mutation drops the preserved LC_NUMERIC=C override.
		mutated := observed
		mutated.RegionalFormat = "fr-FR"
		if mutated.ResolvedDecimalSeparator() != "," {
			t.Fatalf("direct RegionalFormat mutation did not drop LC_NUMERIC=C: got %q", mutated.ResolvedDecimalSeparator())
		}

		// Manual separators without OS source auto-pair with RegionalFormat.
		h.SetSystemLocale(core.Locale{
			Languages:         []string{"de-DE"},
			RegionalFormat:    "de-DE",
			DecimalSeparator:  ";",
			GroupingSeparator: "'",
		})
		manual := h.App().SystemLocale()
		if manual.ResolvedDecimalSeparator() != ";" || manual.ResolvedGroupingSeparator() != "'" {
			t.Fatalf("manual separators not applied: dec=%q grp=%q",
				manual.ResolvedDecimalSeparator(), manual.ResolvedGroupingSeparator())
		}
		manualMut := manual
		manualMut.RegionalFormat = "en-US"
		if manualMut.ResolvedDecimalSeparator() != "." || manualMut.ResolvedGroupingSeparator() != "," {
			t.Fatalf("manual separators were not auto-paired with RegionalFormat: dec=%q grp=%q",
				manualMut.ResolvedDecimalSeparator(), manualMut.ResolvedGroupingSeparator())
		}
	})

	t.Run("owned_and_shared_app_seed_WithLocale_shaping_only_and_FKA_FocusOrder", func(t *testing.T) {
		// Owned App seeds en-US deterministically.
		hOwned := dev.NewHeadless(core.Div().Style(core.NewStyle().Width(100).Height(40).Build()), dev.WithSize(100, 40))
		defer hOwned.Close()
		if !slices.Equal(hOwned.App().SystemLocale().Languages, []string{"en-US"}) ||
			hOwned.App().SystemLocale().RegionalFormat != "en-US" {
			t.Fatalf("owned App seed = %+v, want en-US", hOwned.App().SystemLocale())
		}

		// Shared App seeds en-US; WithLocale("ar") is shaping-only (does not flip auto RTL).
		shared := core.NewApp()
		editState := core.NewTextFieldState("edit")
		hShared := dev.NewHeadlessApp(
			shared,
			dev.WithRoot(core.Div().Style(core.NewStyle().Width(240).Height(120).Build()).Children(
				core.EditableText(core.EditableTextSpec{
					State:      editState,
					LineLimits: core.SingleLine(),
				}).ID("input").Style(core.NewStyle().Width(100).Height(28).Build()),
				core.WithSemantics(
					core.NewSemantics().Role(core.RoleButton).Build(),
					core.Div().ID("btn").Focusable(true).Style(core.NewStyle().Width(80).Height(28).Build()),
				),
			)),
			dev.WithSize(240, 120),
			dev.WithLocale("ar"),
		)
		defer hShared.Close()

		if shared.SystemLocale().RegionalFormat != "en-US" || shared.LayoutDirection() != core.LayoutDirectionLeftToRight {
			t.Fatalf("WithLocale(ar) must stay shaping-only: locale=%+v dir=%v",
				shared.SystemLocale(), shared.LayoutDirection())
		}
		hShared.SetSystemLocale(core.Locale{Languages: []string{"ar-EG"}, RegionalFormat: "ar-EG"})
		if shared.LayoutDirection() != core.LayoutDirectionRightToLeft {
			t.Fatalf("SetSystemLocale(ar-EG) did not flip auto RTL: %v", shared.LayoutDirection())
		}

		// FKA syncs FocusOrder(): default FKA=true includes both input and button; FKA=false keeps only input.
		inputInfo, err := dev.Inspect(hShared, "input")
		if err != nil {
			t.Fatalf("Inspect(input): %v", err)
		}
		btnInfo, err := dev.Inspect(hShared, "btn")
		if err != nil {
			t.Fatalf("Inspect(btn): %v", err)
		}
		if got := hShared.FocusOrder(); !slices.Equal(got, []core.NodeID{inputInfo.NodeID, btnInfo.NodeID}) {
			t.Fatalf("default FKA=true FocusOrder() = %v, want [%v %v]", got, inputInfo.NodeID, btnInfo.NodeID)
		}
		hShared.SetSystemPreferences(core.SystemPreferences{FullKeyboardAccess: false})
		if got := hShared.FocusOrder(); !slices.Equal(got, []core.NodeID{inputInfo.NodeID}) {
			t.Fatalf("FKA=false FocusOrder() = %v, want [%v]", got, inputInfo.NodeID)
		}
		hShared.SetSystemPreferences(core.SystemPreferences{FullKeyboardAccess: true})
		if got := hShared.FocusOrder(); !slices.Equal(got, []core.NodeID{inputInfo.NodeID, btnInfo.NodeID}) {
			t.Fatalf("FKA=true restored FocusOrder() = %v, want [%v %v]", got, inputInfo.NodeID, btnInfo.NodeID)
		}
	})
}
