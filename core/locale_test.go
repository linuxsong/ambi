package core

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

type fakeLocalePlatform struct {
	sysEnvRichPlatform
	locale         platform.LocaleSnapshot
	datePrefs      platform.DatePreferences
	numberPrefs    platform.NumberPreferences
	watchLocale    func()
	localeDetachN  int
	localeWatchSet bool
}

func (f *fakeLocalePlatform) SystemLocale() platform.LocaleSnapshot {
	return f.locale.Clone()
}

func (f *fakeLocalePlatform) WatchLocale(fn func()) {
	f.watchLocale = fn
	if fn == nil {
		f.localeDetachN++
		return
	}
	f.localeWatchSet = true
}

func (f *fakeLocalePlatform) DatePreferences() platform.DatePreferences {
	return f.datePrefs
}

func (f *fakeLocalePlatform) NumberPreferences() platform.NumberPreferences {
	return f.numberPrefs
}

func TestLocalePairingAutoDirHeadlessSeedAndCallbackIsolation(t *testing.T) {
	t.Run("regional_pairing_WithRegionalFormat_separators_grouping_and_linux_LC_NUMERIC", func(t *testing.T) {
		wed := time.Wednesday
		invalidWD := time.Weekday(99)
		pat32 := platform.NumberGrouping{
			Kind:       platform.NumberGroupingPattern,
			Sizes:      [8]uint8{3, 2},
			Count:      2,
			RepeatLast: true,
		}
		pat4 := platform.NumberGrouping{
			Kind:       platform.NumberGroupingPattern,
			Sizes:      [8]uint8{4},
			Count:      1,
			RepeatLast: true,
		}

		// OS-paired locale with custom separators, custom grouping, date prefs.
		base := Locale{
			Languages:            []string{"en-US", "de-DE"},
			RegionalFormat:       "de-DE",
			FirstWeekday:         &wed,
			HourCycle:            HourCycle12,
			DecimalSeparator:     ";",
			GroupingSeparator:    "'",
			sourceRegionalFormat: "de-DE",
			hasNumberSource:      true,
			numberGrouping:       pat4,
		}
		if got := base.ResolvedFirstWeekday(); got != time.Wednesday {
			t.Fatalf("ResolvedFirstWeekday = %v, want Wednesday", got)
		}
		if got := base.ResolvedHourCycle(); got != HourCycle12 {
			t.Fatalf("ResolvedHourCycle = %v, want HourCycle12", got)
		}
		if got := base.ResolvedDecimalSeparator(); got != ";" {
			t.Fatalf("ResolvedDecimalSeparator = %q, want ;", got)
		}
		if got := base.ResolvedGroupingSeparator(); got != "'" {
			t.Fatalf("ResolvedGroupingSeparator = %q, want '", got)
		}
		if nf := base.resolveNumberFormat(); nf.groupingPattern != pat4 {
			t.Fatalf("groupingPattern = %+v, want %+v", nf.groupingPattern, pat4)
		}

		// Direct RegionalFormat mutation drops OS number settings (separators + grouping),
		// while keeping FirstWeekday and HourCycle.
		mutated := base.clone()
		mutated.RegionalFormat = "en-US"
		if mutated.ResolvedFirstWeekday() != time.Wednesday || mutated.ResolvedHourCycle() != HourCycle12 {
			t.Fatalf("direct RegionalFormat mutation should keep date prefs: wd=%v hc=%v",
				mutated.ResolvedFirstWeekday(), mutated.ResolvedHourCycle())
		}
		if mutated.ResolvedDecimalSeparator() != "." || mutated.ResolvedGroupingSeparator() != "," {
			t.Fatalf("direct RegionalFormat mutation did not drop OS number separators: dec=%q grp=%q",
				mutated.ResolvedDecimalSeparator(), mutated.ResolvedGroupingSeparator())
		}
		if nf := mutated.resolveNumberFormat(); nf.groupingPattern == pat4 {
			t.Fatalf("direct RegionalFormat mutation did not drop OS grouping pattern: %+v", nf.groupingPattern)
		}

		// WithRegionalFormat clears all overrides and pairing fields and deep-copies Languages.
		switched := base.WithRegionalFormat("en-IN")
		switched.Languages[0] = "fr-FR"
		if base.Languages[0] != "en-US" {
			t.Fatal("WithRegionalFormat aliased Languages slice")
		}
		if switched.FirstWeekday != nil || switched.HourCycle != HourCycleDefault ||
			switched.DecimalSeparator != "" || switched.GroupingSeparator != "" ||
			switched.hasNumberSource || switched.sourceRegionalFormat != "" ||
			switched.numberFormatRegion != "" || switched.numberGrouping != (platform.NumberGrouping{}) {
			t.Fatalf("WithRegionalFormat left stale fields: %+v", switched)
		}
		if switched.ResolvedDecimalSeparator() != "." || switched.ResolvedGroupingSeparator() != "," {
			t.Fatalf("en-IN separators = (%q, %q), want (., ,)",
				switched.ResolvedDecimalSeparator(), switched.ResolvedGroupingSeparator())
		}
		if nf := switched.resolveNumberFormat(); !nf.cldrThreeTwo || nf.groupingPattern != pat32 {
			t.Fatalf("en-IN CLDR 3-2 grouping mismatch: %+v", nf)
		}

		// Overriding en-IN with a different valid grouping clears cldrThreeTwo; matching keeps it; disabled clears it.
		inPat4 := switched
		inPat4.numberGrouping = pat4
		if nf := inPat4.resolveNumberFormat(); nf.cldrThreeTwo || nf.groupingPattern != pat4 {
			t.Fatalf("en-IN custom pat4 = %+v", nf)
		}
		inSame := switched
		inSame.numberGrouping = pat32
		if nf := inSame.resolveNumberFormat(); !nf.cldrThreeTwo || nf.groupingPattern != pat32 {
			t.Fatalf("en-IN matching pat32 = %+v", nf)
		}
		inDisabled := switched
		inDisabled.numberGrouping = platform.NumberGrouping{Kind: platform.NumberGroupingDisabled}
		if nf := inDisabled.resolveNumberFormat(); nf.cldrThreeTwo || nf.groupingPattern.Kind != platform.NumberGroupingDisabled {
			t.Fatalf("en-IN disabled grouping = %+v", nf)
		}
		// Invalid grouping patterns fall back to CLDR.
		for _, bad := range []platform.NumberGrouping{
			{Kind: platform.NumberGroupingUnset, Count: 1, Sizes: [8]uint8{3}},
			{Kind: platform.NumberGroupingPattern, Count: 0},
			{Kind: platform.NumberGroupingPattern, Count: 9, Sizes: [8]uint8{3, 3, 3, 3, 3, 3, 3, 3}},
			{Kind: platform.NumberGroupingPattern, Count: 1, Sizes: [8]uint8{0}},
			{Kind: platform.NumberGroupingPattern, Count: 1, Sizes: [8]uint8{10}},
		} {
			if validNumberGrouping(bad) {
				t.Fatalf("validNumberGrouping(%+v) = true, want false", bad)
			}
			loc := switched
			loc.numberGrouping = bad
			if nf := loc.resolveNumberFormat(); nf.groupingPattern != pat32 {
				t.Fatalf("invalid grouping %+v did not fall back to CLDR: got %+v", bad, nf.groupingPattern)
			}
		}

		// Invalid FirstWeekday and HourCycle fall back to regional defaults.
		badDate := Locale{RegionalFormat: "en-US", FirstWeekday: &invalidWD, HourCycle: HourCycle(99)}
		if badDate.ResolvedFirstWeekday() != time.Sunday || badDate.ResolvedHourCycle() != HourCycle12 {
			t.Fatalf("en-US fallback date prefs = (%v, %v), want (Sunday, HourCycle12)",
				badDate.ResolvedFirstWeekday(), badDate.ResolvedHourCycle())
		}
		unknownLoc := Locale{RegionalFormat: "xx-UNKNOWN"}
		if unknownLoc.ResolvedFirstWeekday() != time.Monday || unknownLoc.ResolvedHourCycle() != HourCycle24 {
			t.Fatalf("unknown region fallback = (%v, %v), want (Monday, HourCycle24)",
				unknownLoc.ResolvedFirstWeekday(), unknownLoc.ResolvedHourCycle())
		}

		// Separator validation and dec==grp collision fallback.
		invalidDecs := []string{"", "\xff", "abcd", "1", "\n", "+", "-", "\u2212", "\uff0b", "\uff0d", "\u200e", "\u200f", "\u061c", " ", "\u00a0", "\u066c"}
		for _, sep := range invalidDecs {
			if validNumberSeparator(sep, false) {
				t.Fatalf("validNumberSeparator(%q, false) = true, want false", sep)
			}
		}
		if !validNumberSeparator("\u066b", false) {
			t.Fatal("U+066B should be allowed as decimal separator")
		}
		if validNumberSeparator("\u066b", true) {
			t.Fatal("U+066B must be rejected as grouping separator")
		}
		if !validNumberSeparator(" ", true) || !validNumberSeparator("\u00a0", true) || !validNumberSeparator("\u066c", true) {
			t.Fatal("spaces and U+066C should be allowed as grouping separators")
		}
		colliding := Locale{RegionalFormat: "de-DE", DecimalSeparator: ".", GroupingSeparator: "."}
		if colliding.ResolvedDecimalSeparator() != "," || colliding.ResolvedGroupingSeparator() != "." {
			t.Fatalf("dec==grp collision did not fall back to de-DE CLDR: dec=%q grp=%q",
				colliding.ResolvedDecimalSeparator(), colliding.ResolvedGroupingSeparator())
		}

		// Linux LC_NUMERIC=C sentinel overrides RegionalFormat (de-DE -> "." and ","),
		// and direct RegionalFormat mutation drops the LC_NUMERIC override.
		linuxC := readLinuxEnvLocale([]string{"de-DE"}, func(k string) string {
			switch k {
			case "LC_TIME":
				return "de_DE.UTF-8"
			case "LC_NUMERIC":
				return "C"
			default:
				return ""
			}
		})
		if linuxC.RegionalFormat != "de-DE" || linuxC.numberFormatRegion != "C" || !linuxC.hasNumberSource {
			t.Fatalf("readLinuxEnvLocale(LC_TIME=de_DE, LC_NUMERIC=C) = %+v", linuxC)
		}
		if linuxC.ResolvedDecimalSeparator() != "." || linuxC.ResolvedGroupingSeparator() != "," {
			t.Fatalf("LC_NUMERIC=C separators = (%q, %q), want (., ,)",
				linuxC.ResolvedDecimalSeparator(), linuxC.ResolvedGroupingSeparator())
		}
		linuxCMut := linuxC.clone()
		linuxCMut.RegionalFormat = "fr-FR"
		if linuxCMut.ResolvedDecimalSeparator() != "," {
			t.Fatalf("direct RegionalFormat mutation did not drop LC_NUMERIC=C: got %q", linuxCMut.ResolvedDecimalSeparator())
		}
		// LC_ALL=C gives empty RegionalFormat and does not set sentinel.
		linuxAllC := readLinuxEnvLocale(nil, func(k string) string {
			if k == "LC_ALL" {
				return "C"
			}
			return ""
		})
		if linuxAllC.hasNumberSource || linuxAllC.numberFormatRegion != "" {
			t.Fatalf("LC_ALL=C unexpectedly set number source: %+v", linuxAllC)
		}
		// Unset LC_NUMERIC leaves hasNumberSource false.
		linuxUnset := readLinuxEnvLocale([]string{"de-DE"}, func(string) string { return "" })
		if linuxUnset.hasNumberSource {
			t.Fatalf("unset env unexpectedly set hasNumberSource: %+v", linuxUnset)
		}
	})

	t.Run("callback_isolation_platform_watch_coalesce_deep_copy_offline_and_close_freeze", func(t *testing.T) {
		app := NewApp()
		var cbCalls []Locale
		app.OnSystemLocaleChange(func(l Locale) {
			// Mutate callback snapshot to prove deep-copy isolation.
			if len(l.Languages) > 0 {
				l.Languages[0] = "mutated-in-cb"
			}
			if l.FirstWeekday != nil {
				*l.FirstWeekday = time.Saturday
			}
			cbCalls = append(cbCalls, l)
		})

		mon := time.Monday
		p1 := &fakeLocalePlatform{
			locale: platform.LocaleSnapshot{
				Languages:      []string{"de-DE"},
				RegionalFormat: "de-DE",
			},
			datePrefs: platform.DatePreferences{
				FirstWeekday: &mon,
				HourCycle:    24,
			},
			numberPrefs: platform.NumberPreferences{
				DecimalSeparator:  ",",
				GroupingSeparator: ".",
				Grouping: platform.NumberGrouping{
					Kind:       platform.NumberGroupingPattern,
					Sizes:      [8]uint8{3},
					Count:      1,
					RepeatLast: true,
				},
			},
		}
		app.attachPlatform(p1)
		if len(cbCalls) != 0 {
			t.Fatalf("initial attachPlatform fired OnSystemLocaleChange: %v", cbCalls)
		}
		if !p1.localeWatchSet {
			t.Fatal("attachPlatform did not install WatchLocale")
		}

		// Deep-copy isolation on SystemLocale() and LocaleSource().Peek().
		gotSys := app.SystemLocale()
		gotSys.Languages[0] = "tampered-sys"
		*gotSys.FirstWeekday = time.Friday
		if app.SystemLocale().Languages[0] != "de-DE" || *app.SystemLocale().FirstWeekday != time.Monday {
			t.Fatalf("SystemLocale() aliased internal state: %+v", app.SystemLocale())
		}
		gotSrc := app.LocaleSource().Peek()
		gotSrc.Languages[0] = "tampered-src"
		*gotSrc.FirstWeekday = time.Thursday
		if app.LocaleSource().Peek().Languages[0] != "de-DE" || *app.LocaleSource().Peek().FirstWeekday != time.Monday {
			t.Fatalf("LocaleSource().Peek() aliased internal state: %+v", app.LocaleSource().Peek())
		}

		// SetLocale / ClearLocaleOverride NEVER invoke OnSystemLocaleChange, and deep-copy caller input.
		callerLangs := []string{"fr-FR"}
		callerWD := time.Tuesday
		app.SetLocale(Locale{Languages: callerLangs, RegionalFormat: "fr-FR", FirstWeekday: &callerWD})
		callerLangs[0] = "tampered-caller"
		callerWD = time.Sunday
		if len(cbCalls) != 0 {
			t.Fatalf("SetLocale fired OnSystemLocaleChange: %v", cbCalls)
		}
		if eff := app.LocaleSource().Peek(); eff.Languages[0] != "fr-FR" || *eff.FirstWeekday != time.Tuesday {
			t.Fatalf("SetLocale aliased caller input: %+v", eff)
		}
		if app.SystemLocale().RegionalFormat != "de-DE" {
			t.Fatalf("SetLocale mutated SystemLocale: %+v", app.SystemLocale())
		}

		// Platform WatchLocale fires OnSystemLocaleChange while SetLocale override stays active.
		sun := time.Sunday
		p1.locale = platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"}
		p1.datePrefs = platform.DatePreferences{FirstWeekday: &sun, HourCycle: 12}
		p1.numberPrefs = platform.NumberPreferences{DecimalSeparator: ".", GroupingSeparator: ","}
		p1.watchLocale()
		if len(cbCalls) != 1 {
			t.Fatalf("WatchLocale callback count = %d, want 1", len(cbCalls))
		}
		if app.SystemLocale().Languages[0] != "en-US" || *app.SystemLocale().FirstWeekday != time.Sunday {
			t.Fatalf("callback mutation corrupted SystemLocale: %+v", app.SystemLocale())
		}
		if app.LocaleSource().Peek().RegionalFormat != "fr-FR" {
			t.Fatalf("WatchLocale overwrote active SetLocale override: %+v", app.LocaleSource().Peek())
		}

		// ClearLocaleOverride reveals latest SystemLocale without firing OnSystemLocaleChange.
		app.ClearLocaleOverride()
		if len(cbCalls) != 1 {
			t.Fatalf("ClearLocaleOverride fired OnSystemLocaleChange: count=%d", len(cbCalls))
		}
		if app.LocaleSource().Peek().RegionalFormat != "en-US" {
			t.Fatalf("ClearLocaleOverride did not restore en-US: %+v", app.LocaleSource().Peek())
		}

		// Batch coalescing delivers only the latest snapshot.
		app.Batch(func() {
			app.applySystemLocale(Locale{Languages: []string{"es-ES"}, RegionalFormat: "es-ES"})
			app.applySystemLocale(Locale{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"})
			if len(cbCalls) != 1 {
				t.Fatalf("Batch fired OnSystemLocaleChange prematurely: count=%d", len(cbCalls))
			}
		})
		app.drainPost()
		if len(cbCalls) != 2 {
			t.Fatalf("Batch coalesced callback count = %d, want 2", len(cbCalls))
		}
		if app.SystemLocale().RegionalFormat != "ja-JP" || cbCalls[1].RegionalFormat != "ja-JP" {
			t.Fatalf("Batch delivered stale locale: cb=%+v sys=%+v", cbCalls[1], app.SystemLocale())
		}

		// Nil and offline Cx.Locale() return cloned values without subscribing.
		var nilCx *Cx
		if !localeEqual(nilCx.Locale(), Locale{}) {
			t.Fatalf("nil Cx.Locale() = %+v, want zero", nilCx.Locale())
		}
		offlineCx := &Cx{app: app, offline: &offlineNodeCtx{}}
		offLoc := offlineCx.Locale()
		if offLoc.RegionalFormat != "ja-JP" {
			t.Fatalf("offline Cx.Locale() = %+v, want ja-JP", offLoc)
		}
		offLoc.Languages[0] = "tampered-offline"
		if app.LocaleSource().Peek().Languages[0] != "ja-JP" {
			t.Fatal("offline Cx.Locale() aliased internal Languages")
		}

		// Close app: unbinds WatchLocale(nil), clears callback, freezes snapshots, and makes writes no-op.
		app.closeApp()
		if p1.localeDetachN == 0 {
			t.Fatal("closeApp did not call WatchLocale(nil)")
		}
		app.SetLocale(Locale{Languages: []string{"ko-KR"}, RegionalFormat: "ko-KR"})
		app.ClearLocaleOverride()
		app.OnSystemLocaleChange(func(Locale) { t.Error("callback set after close ran") })
		app.applySystemLocale(Locale{Languages: []string{"ko-KR"}, RegionalFormat: "ko-KR"})
		app.SetLayoutDirection(LayoutDirectionRightToLeft)
		if app.SystemLocale().RegionalFormat != "ja-JP" || app.LocaleSource().Peek().RegionalFormat != "ja-JP" {
			t.Fatalf("closed app locale was not frozen: sys=%+v src=%+v",
				app.SystemLocale(), app.LocaleSource().Peek())
		}

		// Cold-closed app returns constLocaleSource without allocating sysEnv.
		coldClosed := NewApp()
		coldClosed.closeApp()
		coldSrc := coldClosed.LocaleSource()
		if coldClosed.sysEnv.Load() != nil {
			t.Fatal("LocaleSource on cold-closed app allocated sysEnv")
		}
		if !localeEqual(coldSrc.Peek(), Locale{}) || !localeEqual(coldClosed.SystemLocale(), Locale{}) {
			t.Fatal("cold-closed app returned non-zero locale")
		}
	})

	t.Run("headless_deterministic_seed_reentrant_close_and_auto_RTL_vs_WithLocale", func(t *testing.T) {
		// Owned App (NewHeadless equivalent) seeds en-US deterministically.
		var observed Locale
		hcOwned := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  80,
			Height: 40,
			Root: Func(func(cx *Cx) Element {
				observed = cx.Locale()
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			}),
		})
		defer hcOwned.Close()
		if !slices.Equal(hcOwned.app.SystemLocale().Languages, []string{"en-US"}) ||
			hcOwned.app.SystemLocale().RegionalFormat != "en-US" ||
			observed.RegionalFormat != "en-US" {
			t.Fatalf("owned headless seed mismatch: sys=%+v cx=%+v", hcOwned.app.SystemLocale(), observed)
		}

		// Shared App (NewHeadlessApp equivalent) seeds en-US without firing OnSystemLocaleChange,
		// and cfg.Locale="ar" (dev.WithLocale) is shaping-only (does not flip auto RTL).
		sharedApp := NewApp()
		defer sharedApp.closeApp()
		cbCount := 0
		sharedApp.OnSystemLocaleChange(func(Locale) { cbCount++ })
		hcShaping := newHeadlessCore(corebridge.HeadlessConfig{
			App:    sharedApp,
			Width:  80,
			Height: 40,
			Locale: "ar",
			Root: Func(func(cx *Cx) Element {
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			}),
		})
		defer hcShaping.Close()
		if cbCount != 0 {
			t.Fatalf("headless seed fired OnSystemLocaleChange: %d", cbCount)
		}
		if sharedApp.SystemLocale().RegionalFormat != "en-US" || !slices.Equal(sharedApp.SystemLocale().Languages, []string{"en-US"}) {
			t.Fatalf("WithLocale(ar) mutated SystemLocale: %+v", sharedApp.SystemLocale())
		}
		if sharedApp.LayoutDirection() != LayoutDirectionLeftToRight {
			t.Fatalf("WithLocale(ar) flipped auto RTL: got %v, want LTR", sharedApp.LayoutDirection())
		}

		// applySystemLocale(ar-EG) flips automatic LayoutDirection to RTL; explicit LTR overrides; Automatic resumes.
		sharedApp.applySystemLocale(Locale{Languages: []string{"ar-EG"}, RegionalFormat: "ar-EG"})
		if cbCount != 1 {
			t.Fatalf("applySystemLocale(ar-EG) callback count = %d, want 1", cbCount)
		}
		if sharedApp.LayoutDirection() != LayoutDirectionRightToLeft {
			t.Fatalf("ar-EG auto direction = %v, want RTL", sharedApp.LayoutDirection())
		}
		sharedApp.SetLayoutDirection(LayoutDirectionLeftToRight)
		if sharedApp.LayoutDirection() != LayoutDirectionLeftToRight {
			t.Fatalf("explicit LTR override failed: got %v", sharedApp.LayoutDirection())
		}
		sharedApp.SetLayoutDirection(LayoutDirection(99))
		if sharedApp.LayoutDirection() != LayoutDirectionRightToLeft {
			t.Fatalf("out-of-range dir should normalize to Automatic (RTL): got %v", sharedApp.LayoutDirection())
		}
		sharedApp.SetLocale(Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US"})
		if sharedApp.LayoutDirection() != LayoutDirectionLeftToRight {
			t.Fatalf("SetLocale(en-US) did not flip auto direction to LTR: got %v", sharedApp.LayoutDirection())
		}
		sharedApp.ClearLocaleOverride()
		if sharedApp.LayoutDirection() != LayoutDirectionRightToLeft {
			t.Fatalf("ClearLocaleOverride did not restore ar-EG auto RTL: got %v", sharedApp.LayoutDirection())
		}

		// Pre-seeded SetLocale override before newHeadlessCore preserves override while seeding en-US SystemLocale,
		// and exercises idempotent SetLocale/ClearLocaleOverride early-return guards.
		preOverrideApp := NewApp()
		defer preOverrideApp.closeApp()
		frLoc := Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR"}
		preOverrideApp.SetLocale(frLoc)
		var preObs Locale
		hcPreOverride := newHeadlessCore(corebridge.HeadlessConfig{
			App:    preOverrideApp,
			Width:  80,
			Height: 40,
			Root: Func(func(cx *Cx) Element {
				preObs = cx.Locale()
				return Div().Style(NewStyle().Width(80).Height(40).Build())
			}),
		})
		defer hcPreOverride.Close()
		if !slices.Equal(preOverrideApp.SystemLocale().Languages, []string{"en-US"}) || preOverrideApp.SystemLocale().RegionalFormat != "en-US" {
			t.Fatalf("pre-override headless seed SystemLocale = %+v, want en-US", preOverrideApp.SystemLocale())
		}
		if preObs.RegionalFormat != "fr-FR" || preOverrideApp.LocaleSource().Peek().RegionalFormat != "fr-FR" {
			t.Fatalf("pre-override effective locale drifted: cx=%+v peek=%+v", preObs, preOverrideApp.LocaleSource().Peek())
		}
		wakes := 0
		hcPreOverride.win.setOnNeedsFrame(func() { wakes++ })
		// Repeat identical override -> early return (no wake).
		preOverrideApp.SetLocale(frLoc)
		if wakes != 0 {
			t.Fatalf("identical SetLocale woke window %d times", wakes)
		}
		preOverrideApp.ClearLocaleOverride()
		if preOverrideApp.LocaleSource().Peek().RegionalFormat != "en-US" {
			t.Fatalf("ClearLocaleOverride failed to restore en-US: %+v", preOverrideApp.LocaleSource().Peek())
		}
		wakes = 0
		// Clear when no override is set -> early return (no wake).
		preOverrideApp.ClearLocaleOverride()
		// SetLocale equal to current SystemLocale -> effective unchanged early return (no wake).
		preOverrideApp.SetLocale(defaultHeadlessLocale())
		// ClearLocaleOverride equal to current SystemLocale -> effective unchanged early return (no wake).
		preOverrideApp.ClearLocaleOverride()
		if wakes != 0 {
			t.Fatalf("idempotent SetLocale/ClearLocaleOverride woke window %d times", wakes)
		}

		// Reentrant close during ensureHeadlessSystemLocaleSeeded panics errAppClosed with 0 leaked windows.
		reentrantApp := NewApp()
		reentrantApp.postHook = reentrantApp.drainPost
		locSrc := reentrantApp.LocaleSource()
		eff := Effect(&Cx{app: reentrantApp, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if locSrc.Get(cx).RegionalFormat == "en-US" {
				reentrantApp.closeApp()
			}
			return nil
		})
		defer eff.Dispose()
		reentrantApp.drainPost()
		pv := expectPanic(t, "reentrant close during headless locale seed", func() {
			_ = newHeadlessCore(corebridge.HeadlessConfig{
				App:    reentrantApp,
				Width:  80,
				Height: 40,
				Root:   Div().Style(NewStyle().Width(80).Height(40).Build()),
			})
		})
		if err, ok := pv.(error); !ok || !errors.Is(err, errAppClosed) {
			t.Fatalf("reentrant close panic = %#v, want %#v", pv, errAppClosed)
		}
		if len(reentrantApp.windows) != 0 {
			t.Fatalf("reentrant close leaked %d windows", len(reentrantApp.windows))
		}
	})
}

func TestLocaleFontLanguagesMultiWindowAndPreferredRTL(t *testing.T) {
	t.Run("preferred_RTL_matrix", func(t *testing.T) {
		cases := []struct {
			langs   []string
			wantRTL bool
		}{
			{[]string{"az-Arab"}, true},
			{[]string{"az-Latn"}, false},
			{[]string{"he"}, true},
			{[]string{"ar-EG"}, true},
			{[]string{"en-US", "ar-EG"}, false},
			{[]string{"fa-IR", "en-US"}, true},
			{nil, false},
			{[]string{""}, false},
		}
		app := NewApp()
		defer app.closeApp()
		for _, tc := range cases {
			if got := text.PreferredRightToLeft(tc.langs); got != tc.wantRTL {
				t.Fatalf("text.PreferredRightToLeft(%v) = %v, want %v", tc.langs, got, tc.wantRTL)
			}
			wantDir := LayoutDirectionLeftToRight
			if tc.wantRTL {
				wantDir = LayoutDirectionRightToLeft
			}
			if got := directionForLanguages(tc.langs); got != wantDir {
				t.Fatalf("directionForLanguages(%v) = %v, want %v", tc.langs, got, wantDir)
			}
			app.SetLocale(Locale{Languages: tc.langs})
			if got := app.LayoutDirection(); got != wantDir {
				t.Fatalf("App.LayoutDirection() for %v = %v, want %v", tc.langs, got, wantDir)
			}
		}
	})

	t.Run("multi_window_font_languages_inheritance_zero_renders_and_oracle", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()

		var renders1, renders2 int
		makeRoot := func(counter *int) Element {
			return Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() {
					*counter++
				}
				return Div().Style(NewStyle().Width(180).Height(60).Build()).Children(
					Text("直骨海 12345").Style(NewStyle().FontSize(14).Build()),
				)
			})
		}

		hc1 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  180,
			Height: 60,
			Root:   makeRoot(&renders1),
		})
		defer hc1.Close()
		hc2 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  180,
			Height: 60,
			Root:   makeRoot(&renders2),
		})
		defer hc2.Close()

		gen1 := hc1.win.pipeline.fonts.Generation()
		gen2 := hc2.win.pipeline.fonts.Generation()
		baseR1, baseR2 := renders1, renders2

		// Switching effective locale updates FontSystem.SetLanguages across all live windows
		// without re-running component Build functions (Renders == 0).
		app.SetLocale(Locale{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"})
		if hc1.win.pipeline.fonts.Generation() <= gen1 || hc2.win.pipeline.fonts.Generation() <= gen2 {
			t.Fatalf("font generation did not advance: w1 %d->%d, w2 %d->%d",
				gen1, hc1.win.pipeline.fonts.Generation(), gen2, hc2.win.pipeline.fonts.Generation())
		}
		hc1.Frame()
		hc2.Frame()
		if renders1 != baseR1 || renders2 != baseR2 {
			t.Fatalf("locale font language switch re-ran Build: r1 %d->%d, r2 %d->%d",
				baseR1, renders1, baseR2, renders2)
		}
		if err := hc1.VerifyIncremental(); err != nil {
			t.Fatalf("hc1 VerifyIncremental after ja-JP: %v", err)
		}
		if err := hc2.VerifyIncremental(); err != nil {
			t.Fatalf("hc2 VerifyIncremental after ja-JP: %v", err)
		}

		// A new window on the shared App with cfg.Locale == "" inherits the active effective languages (ja-JP).
		var renders3 int
		hc3 := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  180,
			Height: 60,
			Root:   makeRoot(&renders3),
		})
		defer hc3.Close()
		gen3 := hc3.win.pipeline.fonts.Generation()
		if hc3.win.pipeline.fonts.SetLanguages([]string{"ja-JP"}) {
			t.Fatal("new shared-App window did not inherit active effective languages (ja-JP)")
		}
		if hc3.win.pipeline.fonts.Generation() != gen3 {
			t.Fatalf("redundant SetLanguages(ja-JP) bumped generation: %d -> %d", gen3, hc3.win.pipeline.fonts.Generation())
		}

		// Clearing override and switching system locale (zh-Hant -> ar-EG) updates all windows
		// and flips auto RTL cleanly with 0 incremental oracle drift.
		gen1, gen2, gen3 = hc1.win.pipeline.fonts.Generation(), hc2.win.pipeline.fonts.Generation(), hc3.win.pipeline.fonts.Generation()
		baseR3 := renders3
		app.ClearLocaleOverride()
		app.applySystemLocale(Locale{Languages: []string{"zh-Hant"}, RegionalFormat: "zh-Hant"})
		if hc1.win.pipeline.fonts.Generation() <= gen1 || hc2.win.pipeline.fonts.Generation() <= gen2 || hc3.win.pipeline.fonts.Generation() <= gen3 {
			t.Fatalf("zh-Hant did not advance all window font generations: %d/%d/%d",
				hc1.win.pipeline.fonts.Generation(), hc2.win.pipeline.fonts.Generation(), hc3.win.pipeline.fonts.Generation())
		}
		hc1.Frame()
		hc2.Frame()
		hc3.Frame()
		if renders1 != baseR1 || renders2 != baseR2 || renders3 != baseR3 {
			t.Fatalf("zh-Hant switch re-ran Build: r1 %d->%d, r2 %d->%d, r3 %d->%d",
				baseR1, renders1, baseR2, renders2, baseR3, renders3)
		}

		gen1, gen2, gen3 = hc1.win.pipeline.fonts.Generation(), hc2.win.pipeline.fonts.Generation(), hc3.win.pipeline.fonts.Generation()
		app.applySystemLocale(Locale{Languages: []string{"ar-EG"}, RegionalFormat: "ar-EG"})
		if app.LayoutDirection() != LayoutDirectionRightToLeft {
			t.Fatalf("ar-EG did not flip App.LayoutDirection to RTL: %v", app.LayoutDirection())
		}
		if hc1.win.pipeline.fonts.Generation() <= gen1 || hc2.win.pipeline.fonts.Generation() <= gen2 || hc3.win.pipeline.fonts.Generation() <= gen3 {
			t.Fatalf("ar-EG did not advance all window font generations: %d/%d/%d",
				hc1.win.pipeline.fonts.Generation(), hc2.win.pipeline.fonts.Generation(), hc3.win.pipeline.fonts.Generation())
		}
		hc1.Frame()
		hc2.Frame()
		hc3.Frame()
		if renders1 != baseR1 || renders2 != baseR2 || renders3 != baseR3 {
			t.Fatalf("ar-EG switch re-ran Build: r1 %d->%d, r2 %d->%d, r3 %d->%d",
				baseR1, renders1, baseR2, renders2, baseR3, renders3)
		}
		for idx, hc := range []*headlessCore{hc1, hc2, hc3} {
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("hc%d VerifyIncremental after ar-EG: %v", idx+1, err)
			}
		}
	})

	t.Run("bridge_codec_valid_invalid_enums_and_headless_guards", func(t *testing.T) {
		// EncodeLocale handles Locale, *Locale, typed-nil *Locale, nil, and invalid enums.
		var nilLocPtr *Locale
		if got := encodeLocaleToBridgeDTO(nil); got.RegionalFormat != "" {
			t.Fatalf("encodeLocaleToBridgeDTO(nil) = %+v", got)
		}
		if got := encodeLocaleToBridgeDTO(nilLocPtr); got.RegionalFormat != "" {
			t.Fatalf("encodeLocaleToBridgeDTO(nil *Locale) = %+v", got)
		}
		if got := encodeLocaleToBridgeDTO("bad"); got.RegionalFormat != "" {
			t.Fatalf("encodeLocaleToBridgeDTO(bad) = %+v", got)
		}
		thu := time.Thursday
		valid8 := platform.NumberGrouping{
			Kind:       platform.NumberGroupingPattern,
			Sizes:      [8]uint8{3, 2, 1, 2, 3, 2, 1, 9},
			Count:      8,
			RepeatLast: true,
		}
		src := Locale{
			Languages:            []string{"de-DE"},
			RegionalFormat:       "de-DE",
			FirstWeekday:         &thu,
			HourCycle:            HourCycle24,
			DecimalSeparator:     ",",
			GroupingSeparator:    ".",
			sourceRegionalFormat: "de-DE",
			numberFormatRegion:   "C",
			hasNumberSource:      true,
			numberGrouping:       valid8,
		}
		dto := encodeLocaleToBridgeDTO(&src)
		if round := decodeLocaleFromBridgeDTO(dto); !localeEqual(round, src) {
			t.Fatalf("bridge round-trip mismatch: got %+v, want %+v", round, src)
		}
		// Disabled grouping and invalid grouping encode safely.
		dis := Locale{HourCycle: HourCycle12, numberGrouping: platform.NumberGrouping{Kind: platform.NumberGroupingDisabled}}
		if dec := decodeLocaleFromBridgeDTO(encodeLocaleToBridgeDTO(dis)); dec.HourCycle != HourCycle12 || dec.numberGrouping.Kind != platform.NumberGroupingDisabled {
			t.Fatalf("disabled grouping round-trip = %+v", dec)
		}
		badEnc := Locale{HourCycle: HourCycle(99), numberGrouping: platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Count: 9}}
		if dec := decodeLocaleFromBridgeDTO(encodeLocaleToBridgeDTO(badEnc)); dec.HourCycle != HourCycleDefault || dec.numberGrouping.Kind != platform.NumberGroupingUnset {
			t.Fatalf("invalid enum encode fallback = %+v", dec)
		}
		// Invalid DTO enums decode safely without panicking.
		for _, badDTO := range []corebridge.LocaleDTO{
			{HourCycle: 99, NumberGrouping: corebridge.NumberGroupingDTO{Kind: 99}},
			{NumberGrouping: corebridge.NumberGroupingDTO{Kind: corebridge.NumberGroupingPattern, Count: 9, Sizes: [8]uint8{3, 3, 3, 3, 3, 3, 3, 3}}},
			{NumberGrouping: corebridge.NumberGroupingDTO{Kind: corebridge.NumberGroupingPattern, Count: 2, Sizes: [8]uint8{3, 0}}},
			{NumberGrouping: corebridge.NumberGroupingDTO{Kind: corebridge.NumberGroupingPattern, Count: 2, Sizes: [8]uint8{9, 10}}},
		} {
			dec := decodeLocaleFromBridgeDTO(badDTO)
			if dec.HourCycle != HourCycleDefault || dec.numberGrouping.Kind != platform.NumberGroupingUnset {
				t.Fatalf("decodeLocaleFromBridgeDTO(%+v) = %+v", badDTO, dec)
			}
		}
		// Appearance=99 falls back to AppearanceLight.
		prefs := decodeSystemPreferencesFromBridgeDTO(corebridge.SystemPreferencesDTO{Appearance: 99})
		if prefs.Appearance != AppearanceLight || prefs.ReducedMotion {
			t.Fatalf("Appearance=99 decode = (%v, reducedMotion=%v), want (Light, false)", prefs.Appearance, prefs.ReducedMotion)
		}
		// Nil and closed headlessCore guards.
		var nilHC *headlessCore
		nilHC.SetSystemPreferences(corebridge.SystemPreferencesDTO{Appearance: corebridge.AppearanceDark})
		nilHC.SetSystemLocale(corebridge.LocaleDTO{RegionalFormat: "fr-FR"})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  80,
			Height: 40,
			Root:   Div().Style(NewStyle().Width(80).Height(40).Build()),
		})
		hc.SetSystemPreferences(corebridge.SystemPreferencesDTO{
			Appearance:     corebridge.AppearanceDark,
			AccentRGBA:     [4]float32{0.1, 0.4, 0.9, 1.0},
			HasAccentColor: true,
			ReducedMotion:  true,
		})
		if sp := hc.app.SystemPreferences(); sp.Appearance != AppearanceDark || !sp.HasAccentColor || !hc.app.ReducedMotion() {
			t.Fatalf("live headlessCore.SetSystemPreferences mismatch: %+v rm=%v", sp, hc.app.ReducedMotion())
		}
		hc.SetSystemLocale(corebridge.LocaleDTO{
			Languages:         []string{"de-DE"},
			RegionalFormat:    "de-DE",
			DecimalSeparator:  ";",
			GroupingSeparator: "'",
		})
		if loc := hc.app.SystemLocale(); !loc.hasNumberSource || loc.sourceRegionalFormat != "de-DE" || loc.ResolvedDecimalSeparator() != ";" {
			t.Fatalf("live headlessCore.SetSystemLocale did not auto-pair manual separators: %+v", loc)
		}
		hc.Close()
		hc.SetSystemPreferences(corebridge.SystemPreferencesDTO{Appearance: corebridge.AppearanceLight})
		hc.SetSystemLocale(corebridge.LocaleDTO{RegionalFormat: "fr-FR"})
		if hc.app.SystemPreferences().Appearance != AppearanceDark || hc.app.SystemLocale().RegionalFormat != "de-DE" {
			t.Fatalf("closed headlessCore accepted system env writes: prefs=%+v loc=%+v",
				hc.app.SystemPreferences(), hc.app.SystemLocale())
		}
	})
}

type linuxDateOnlyPlatform struct {
	stubPlainPlatform
	dp platform.DatePreferences
}

func (p *linuxDateOnlyPlatform) DatePreferences() platform.DatePreferences { return p.dp }

type linuxDateAndNumberPlatform struct {
	linuxDateOnlyPlatform
	np platform.NumberPreferences
}

func (p *linuxDateAndNumberPlatform) NumberPreferences() platform.NumberPreferences { return p.np }

func TestLocaleR1UnwindSeedPS1FontGateAndEdgeAssertions(t *testing.T) {
	t.Run("U_P1_1_applySystemLocale_and_SetLocale_batch_exit_panic_syncs_fonts_and_delivers_outbox", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		app.postHook = app.drainPost
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 80,
			Root:   Text("Hello").ID("loc-txt"),
		})
		defer hc.Close()
		var seen []Locale
		app.OnSystemLocaleChange(func(l Locale) { seen = append(seen, l) })

		panicTarget := "ja-JP"
		eff := Effect(&Cx{app: app, scope: &componentSlot{mounted: true}}, func(cx *Cx) func() {
			if l := app.LocaleSource().Get(cx); len(l.Languages) > 0 && l.Languages[0] == panicTarget {
				panicTarget = ""
				panic("locale-batch-effect-boom")
			}
			return nil
		})
		defer eff.Dispose()
		app.drainPost()

		gen0 := hc.win.pipeline.fonts.Generation()
		pv := expectPanic(t, "applySystemLocale batch-exit effect panic", func() {
			app.applySystemLocale(Locale{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"})
		})
		if pv != "locale-batch-effect-boom" {
			t.Fatalf("panic = %v, want locale-batch-effect-boom", pv)
		}
		if hc.win.pipeline.fonts.Generation() <= gen0 {
			t.Fatalf("applySystemLocale did not sync shared fonts before Batch-exit panic: %d <= %d", hc.win.pipeline.fonts.Generation(), gen0)
		}
		if len(seen) != 0 {
			t.Fatalf("applySystemLocale outbox reentered during unwind: %+v", seen)
		}
		app.drainPost()
		if len(seen) != 1 || seen[0].RegionalFormat != "ja-JP" {
			t.Fatalf("drainPost after applySystemLocale unwind missed snapshot: %+v", seen)
		}

		panicTarget = "ko-KR"
		gen1 := hc.win.pipeline.fonts.Generation()
		pv = expectPanic(t, "SetLocale batch-exit effect panic", func() {
			app.SetLocale(Locale{Languages: []string{"ko-KR"}, RegionalFormat: "ko-KR"})
		})
		if pv != "locale-batch-effect-boom" {
			t.Fatalf("SetLocale panic = %v, want locale-batch-effect-boom", pv)
		}
		if hc.win.pipeline.fonts.Generation() <= gen1 {
			t.Fatalf("SetLocale did not sync shared fonts before Batch-exit panic: %d <= %d", hc.win.pipeline.fonts.Generation(), gen1)
		}
		if hc.win.pipeline.fonts.SetLanguages([]string{"ko-KR"}) {
			t.Fatal("shared fonts did not contain ko-KR after SetLocale batch-exit panic")
		}
	})

	t.Run("U_P1_patch_smell_1_headless_seed_bumps_version_for_inactive_Computed_ReadTracker_and_existing_windows", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		src := app.LocaleSource()
		comp := NewComputed(func(rc ReadContext) string {
			return src.Get(rc).RegionalFormat
		})
		tr := NewReadTracker()
		tr.Track(nil, func(rc ReadContext) {
			_ = src.Get(rc)
		})
		if got := comp.Peek(); got != "" {
			t.Fatalf("pre-seed Computed.Peek() = %q, want empty", got)
		}
		v0 := tr.Version(nil)

		var firstFrameRegion string
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  120,
			Height: 60,
			Root: Func(func(cx *Cx) Element {
				if !cx.app.isVerifyReadOnly() && firstFrameRegion == "" {
					firstFrameRegion = src.Get(cx).RegionalFormat
				}
				return Div()
			}),
		})
		defer hc.Close()

		if got := comp.Peek(); got != "en-US" {
			t.Fatalf("post-seed inactive Computed.Peek() = %q, want en-US", got)
		}
		if v1 := tr.Version(nil); v1 <= v0 {
			t.Fatalf("post-seed inactive ReadTracker version did not bump: %d -> %d", v0, v1)
		}
		if firstFrameRegion != "en-US" {
			t.Fatalf("first-frame LocaleSource.Get(cx) = %q, want en-US", firstFrameRegion)
		}

		// Cover len(a.windows) > 0 branch of ensureHeadlessSystemLocaleSeeded.
		appWithWin := NewApp()
		defer appWithWin.closeApp()
		fs, err := text.NewFontSystem(text.Options{})
		if err != nil {
			t.Fatalf("NewFontSystem: %v", err)
		}
		appWithWin.fonts.sys = fs
		preWin := &Window{app: appWithWin}
		appWithWin.windows = append(appWithWin.windows, preWin)
		preGen := fs.Generation()
		appWithWin.ensureHeadlessSystemLocaleSeeded()
		if fs.Generation() <= preGen {
			t.Fatalf("ensureHeadlessSystemLocaleSeeded with existing window did not sync fonts: %d -> %d", preGen, fs.Generation())
		}
		if appWithWin.LocaleSource().Peek().RegionalFormat != "en-US" {
			t.Fatalf("existing-window seed locale = %+v, want en-US", appWithWin.LocaleSource().Peek())
		}
	})

	t.Run("U_P2_1_non_Languages_updates_preserve_WithLocale_and_U_P2_4_edges", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  160,
			Height: 80,
			Locale: "ar",
			Root:   Text("Hello").ID("wl-txt"),
		})
		defer hc.Close()

		genBefore := hc.win.pipeline.fonts.Generation()
		// Non-Languages updates across applySystemLocale, SetLocale, ClearLocaleOverride, and attachPlatform
		// must NOT clobber per-window WithLocale("ar").
		app.applySystemLocale(Locale{Languages: []string{"en-US"}, RegionalFormat: "en-GB", HourCycle: HourCycle24})
		app.SetLocale(Locale{Languages: []string{"en-US"}, RegionalFormat: "en-CA", HourCycle: HourCycle12})
		app.ClearLocaleOverride()
		app.attachPlatform(&sysEnvRichPlatform{
			locSnap: platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-AU"},
		})
		if hc.win.pipeline.fonts.Generation() != genBefore {
			t.Fatalf("non-Languages locale update clobbered WithLocale(ar) font generation: %d -> %d", genBefore, hc.win.pipeline.fonts.Generation())
		}
		if hc.win.pipeline.fonts.SetLanguages([]string{"ar"}) {
			t.Fatal("non-Languages locale update clobbered per-window WithLocale(ar)")
		}

		// Actual Languages change DOES sync window fonts.
		app.SetLocale(Locale{Languages: []string{"ja-JP"}, RegionalFormat: "ja-JP"})
		if hc.win.pipeline.fonts.Generation() <= genBefore || hc.win.pipeline.fonts.SetLanguages([]string{"ja-JP"}) {
			t.Fatalf("Languages change did not update fonts to ja-JP: gen=%d->%d", genBefore, hc.win.pipeline.fonts.Generation())
		}
		app.ClearLocaleOverride()

		// U-P2-4: &time.Sunday vs nil on "de-DE" (CLDR default Monday).
		sun := time.Sunday
		deNil := Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE"}
		deSun := Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE", FirstWeekday: &sun}
		if deNil.ResolvedFirstWeekday() != time.Monday {
			t.Fatalf("de-DE nil FirstWeekday = %v, want Monday", deNil.ResolvedFirstWeekday())
		}
		if deSun.ResolvedFirstWeekday() != time.Sunday {
			t.Fatalf("de-DE &Sunday FirstWeekday = %v, want Sunday", deSun.ResolvedFirstWeekday())
		}
		if localeEqual(deNil, deSun) {
			t.Fatal("localeEqual treated nil and &time.Sunday as equal")
		}

		// U-P2-4: post-call input mutation does not alias stored Locale in SetLocale or applySystemLocale.
		wdIn := time.Wednesday
		inLoc := Locale{Languages: []string{"fr-FR"}, RegionalFormat: "fr-FR", FirstWeekday: &wdIn}
		app.applySystemLocale(inLoc)
		inLoc.Languages[0] = "MUTATED"
		wdIn = time.Friday
		sysGot := app.SystemLocale()
		if !slices.Equal(sysGot.Languages, []string{"fr-FR"}) || sysGot.FirstWeekday == nil || *sysGot.FirstWeekday != time.Wednesday {
			t.Fatalf("applySystemLocale aliased caller input: %+v", sysGot)
		}
		wdSet := time.Thursday
		setLoc := Locale{Languages: []string{"es-ES"}, RegionalFormat: "es-ES", FirstWeekday: &wdSet}
		app.SetLocale(setLoc)
		setLoc.Languages[0] = "MUTATED"
		wdSet = time.Saturday
		effGot := app.LocaleSource().Peek()
		if !slices.Equal(effGot.Languages, []string{"es-ES"}) || effGot.FirstWeekday == nil || *effGot.FirstWeekday != time.Thursday {
			t.Fatalf("SetLocale aliased caller input: %+v", effGot)
		}

		// R-P1-1 Linux non-LocaleSource fallback path coverage.
		sunPtr := time.Sunday
		datePlat := &linuxDateOnlyPlatform{dp: platform.DatePreferences{FirstWeekday: &sunPtr, HourCycle: 24}}
		gotLinux := app.readPlatformLocaleChangeForOS(datePlat, "linux")
		if gotLinux.RegionalFormat != "fr-FR" || gotLinux.FirstWeekday == nil || *gotLinux.FirstWeekday != time.Sunday || gotLinux.HourCycle != HourCycle24 {
			t.Fatalf("linux date-only fallback mismatch: %+v", gotLinux)
		}
		dateNumPlat := &linuxDateAndNumberPlatform{
			np: platform.NumberPreferences{
				DecimalSeparator:  ",",
				GroupingSeparator: "'",
			},
		}
		dateNumPlat.dp = platform.DatePreferences{FirstWeekday: &sunPtr, HourCycle: 24}
		gotLinuxNum := app.readPlatformLocaleChangeForOS(dateNumPlat, "linux")
		if gotLinuxNum.RegionalFormat != "fr-FR" || gotLinuxNum.ResolvedDecimalSeparator() != "," || gotLinuxNum.ResolvedGroupingSeparator() != "'" {
			t.Fatalf("linux date+number fallback mismatch: %+v", gotLinuxNum)
		}
		mutLinux := gotLinuxNum
		mutLinux.RegionalFormat = "en-US"
		if mutLinux.ResolvedDecimalSeparator() != "." || mutLinux.ResolvedGroupingSeparator() != "," {
			t.Fatalf("linux fallback separators were not paired to fr-FR: dec=%q grp=%q", mutLinux.ResolvedDecimalSeparator(), mutLinux.ResolvedGroupingSeparator())
		}
	})

	t.Run("P1_5_SetLocale_and_headless_SetSystemLocale_separator_pairing_parity", func(t *testing.T) {
		manual := Locale{
			Languages:         []string{"de-DE"},
			RegionalFormat:    "de-DE",
			DecimalSeparator:  ",",
			GroupingSeparator: ".",
		}
		appSet := NewApp()
		defer appSet.closeApp()
		appSet.SetLocale(manual)
		fromSet := appSet.LocaleSource().Peek()

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  80,
			Height: 40,
			Root:   Div().Style(NewStyle().Width(80).Height(40).Build()),
		})
		defer hc.Close()
		hc.SetSystemLocale(corebridge.LocaleDTO{
			Languages:         []string{"de-DE"},
			RegionalFormat:    "de-DE",
			DecimalSeparator:  ",",
			GroupingSeparator: ".",
		})
		fromHeadless := hc.app.LocaleSource().Peek()

		if fromSet.ResolvedDecimalSeparator() != "," || fromSet.ResolvedGroupingSeparator() != "." ||
			fromHeadless.ResolvedDecimalSeparator() != "," || fromHeadless.ResolvedGroupingSeparator() != "." {
			t.Fatalf("paired de-DE separators mismatch: set=(%q,%q) headless=(%q,%q)",
				fromSet.ResolvedDecimalSeparator(), fromSet.ResolvedGroupingSeparator(),
				fromHeadless.ResolvedDecimalSeparator(), fromHeadless.ResolvedGroupingSeparator())
		}

		mutSet := fromSet
		mutSet.RegionalFormat = "en-US"
		mutHeadless := fromHeadless
		mutHeadless.RegionalFormat = "en-US"
		viaHelper := fromSet.WithRegionalFormat("en-US")

		wantDec := viaHelper.ResolvedDecimalSeparator()
		wantGrp := viaHelper.ResolvedGroupingSeparator()
		wantNF := viaHelper.resolveNumberFormat()
		if mutSet.ResolvedDecimalSeparator() != wantDec || mutSet.ResolvedGroupingSeparator() != wantGrp ||
			mutSet.resolveNumberFormat() != wantNF {
			t.Fatalf("App.SetLocale mutated RegionalFormat diverged from WithRegionalFormat: got=%+v want=%+v",
				mutSet.resolveNumberFormat(), wantNF)
		}
		if mutHeadless.ResolvedDecimalSeparator() != wantDec || mutHeadless.ResolvedGroupingSeparator() != wantGrp ||
			mutHeadless.resolveNumberFormat() != wantNF {
			t.Fatalf("headless SetSystemLocale mutated RegionalFormat diverged from WithRegionalFormat: got=%+v want=%+v",
				mutHeadless.resolveNumberFormat(), wantNF)
		}
	})
}
