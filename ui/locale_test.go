package ui

import (
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

type localeProbe struct {
	renders int
	format  string
}

func (v *localeProbe) Render(cx *Cx) Element {
	v.renders++
	v.format = cx.App().SystemLocale().RegionalFormat
	return Text(v.format)
}

func TestSystemLocaleHeadless(t *testing.T) {
	v := &localeProbe{}
	w := NewHeadless(v, HeadlessOptions{})
	defer w.Close()
	var seen []Locale
	w.Run(func(app *App) {
		l := app.SystemLocale()
		if !l.equal(headlessLocale) {
			t.Errorf("headless default locale = %+v", l)
		}
		l.Languages[0] = "xx" // a copy
		app.OnSystemLocaleChange(func(l Locale) {
			seen = append(seen, l.clone())
			l.Languages = append(l.Languages[:0], "yy") // a copy
		})
	})
	w.Settle()
	if v.format != "en-US" {
		t.Fatalf("rendered format %q", v.format)
	}
	british := Locale{Languages: []string{"en-GB", "de"}, RegionalFormat: "en-GB"}
	w.SetSystemLocale(british)
	if v.format != "en-GB" {
		t.Errorf("rendered format %q after the change", v.format)
	}
	renders := v.renders
	w.SetSystemLocale(Locale{Languages: []string{"en-GB", "de"}, RegionalFormat: "en-GB"}) // unchanged
	if v.renders != renders {
		t.Errorf("unchanged locale re-rendered %d times", v.renders-renders)
	}
	// A reordered language list is a change even when the format is not.
	w.SetSystemLocale(Locale{Languages: []string{"de", "en-GB"}, RegionalFormat: "en-GB"})
	if v.renders == renders {
		t.Error("language change did not re-render")
	}
	british.Languages[0] = "fr" // SetSystemLocale copied it
	var got Locale
	w.Run(func(app *App) { got = app.SystemLocale() })
	if want := []string{"de", "en-GB"}; !slices.Equal(got.Languages, want) || got.RegionalFormat != "en-GB" {
		t.Errorf("SystemLocale = %+v", got)
	}
	if len(seen) != 2 || seen[0].Languages[0] != "en-GB" || seen[1].Languages[0] != "de" {
		t.Errorf("callbacks %+v", seen)
	}
}

func TestLocaleDateDefaults(t *testing.T) {
	for _, tt := range []struct {
		tag     string
		weekday time.Weekday
		cycle   HourCycle
	}{
		{"de-DE", time.Monday, HourCycle24},
		{"en-US", time.Sunday, HourCycle12},
		{"ar-AE", time.Monday, HourCycle12},
		{"zh-TW", time.Sunday, HourCycle12},
		{"qaa-ZZ", time.Monday, HourCycle24},
		{"en-ZZ", time.Monday, HourCycle24},
		{"", time.Monday, HourCycle24},
	} {
		t.Run(tt.tag, func(t *testing.T) {
			l := Locale{RegionalFormat: tt.tag}
			if got := l.ResolvedFirstWeekday(); got != tt.weekday {
				t.Errorf("ResolvedFirstWeekday = %s, want %s", got, tt.weekday)
			}
			if got := l.ResolvedHourCycle(); got != tt.cycle {
				t.Errorf("ResolvedHourCycle = %v, want %v", got, tt.cycle)
			}
		})
	}
}

func TestLocaleDatePreferenceChanges(t *testing.T) {
	v := &localeProbe{}
	h := NewHeadless(v, HeadlessOptions{})
	defer h.Close()

	var seen []Locale
	h.Run(func(app *App) {
		l := app.SystemLocale()
		if l.ResolvedFirstWeekday() != time.Sunday || l.ResolvedHourCycle() != HourCycle12 {
			t.Errorf("unexpected headless defaults: %+v", l)
		}
		app.OnSystemLocaleChange(func(l Locale) {
			seen = append(seen, l.clone())
			if l.FirstWeekday != nil {
				*l.FirstWeekday = time.Friday
			}
		})
	})
	oldRenders := v.renders
	weekday := time.Wednesday
	l := headlessLocale
	l.FirstWeekday = &weekday
	h.SetSystemLocale(l)
	if got := v.renders; got == oldRenders {
		t.Error("weekday change did not re-render")
	}
	oldRenders = v.renders
	h.SetSystemLocale(l.clone())
	if got := v.renders; got != oldRenders {
		t.Error("equal weekday at a different address re-rendered")
	}
	l.HourCycle = HourCycle24
	h.SetSystemLocale(l)
	if got := v.renders; got == oldRenders {
		t.Error("hour cycle change did not re-render")
	}

	weekday = time.Saturday
	h.Run(func(app *App) {
		l := app.SystemLocale()
		if l.ResolvedFirstWeekday() != time.Wednesday || l.ResolvedHourCycle() != HourCycle24 {
			t.Errorf("unexpected preferences after editing snapshots: %+v", l)
		}
		*l.FirstWeekday = time.Tuesday
		if got := app.SystemLocale().ResolvedFirstWeekday(); got != time.Wednesday {
			t.Errorf("mutating SystemLocale changed the app's weekday to %s", got)
		}
	})
	h.SetSystemLocale(headlessLocale)
	if len(seen) != 3 || seen[0].ResolvedFirstWeekday() != time.Wednesday ||
		seen[1].HourCycle != HourCycle24 || seen[2].FirstWeekday != nil ||
		seen[2].HourCycle != HourCycleDefault {
		t.Errorf("callbacks %+v", seen)
	}
}

func TestLocaleNumberFormatAndWithRegionalFormat(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) == 8 && !frameMetricsEnabled {
		if got := unsafe.Sizeof(NumberFieldElement{}); got != 600 {
			t.Fatalf("NumberFieldElement size = %d, want 600", got)
		}
	}

	// Default regional defaults via CLDR.
	for _, tc := range []struct {
		tag      string
		dec, grp string
	}{
		{"en-US", ".", ","},
		{"de-DE", ",", "."},
		{"de-CH", ".", "'"},
		{"fr-FR", ",", "\u202f"},
		{"hi-IN", ".", ","},
		{"ar-EG", ".", ","},
		{"qaa-ZZ", ".", ","},
		{"", ".", ","},
	} {
		l := Locale{RegionalFormat: tc.tag}
		if dec, grp := l.ResolvedDecimalSeparator(), l.ResolvedGroupingSeparator(); dec != tc.dec || grp != tc.grp {
			t.Errorf("%q: resolved (%q, %q), want (%q, %q)", tc.tag, dec, grp, tc.dec, tc.grp)
		}
	}

	// Valid overrides and space preservation.
	custom := Locale{RegionalFormat: "en-US", DecimalSeparator: ";", GroupingSeparator: "\u00a0"}
	if custom.ResolvedDecimalSeparator() != ";" || custom.ResolvedGroupingSeparator() != "\u00a0" {
		t.Fatalf("custom overrides = (%q, %q)", custom.ResolvedDecimalSeparator(), custom.ResolvedGroupingSeparator())
	}
	multi := Locale{RegionalFormat: "en-US", DecimalSeparator: ":::", GroupingSeparator: "   "}
	if multi.ResolvedDecimalSeparator() != ":::" || multi.ResolvedGroupingSeparator() != "   " {
		t.Fatalf("3-rune overrides = (%q, %q)", multi.ResolvedDecimalSeparator(), multi.ResolvedGroupingSeparator())
	}

	// Invalid overrides fall back to CLDR; matching decimal & grouping fall back together.
	for _, tc := range []struct {
		name string
		l    Locale
		dec  string
		grp  string
	}{
		{"empty", Locale{RegionalFormat: "de-DE"}, ",", "."},
		{"decimal too long", Locale{RegionalFormat: "de-DE", DecimalSeparator: "abcd"}, ",", "."},
		{"grouping too long", Locale{RegionalFormat: "de-DE", GroupingSeparator: "abcd"}, ",", "."},
		{"decimal digit", Locale{RegionalFormat: "de-DE", DecimalSeparator: "1"}, ",", "."},
		{"decimal unicode digit", Locale{RegionalFormat: "de-DE", DecimalSeparator: "١"}, ",", "."},
		{"grouping digit", Locale{RegionalFormat: "de-DE", GroupingSeparator: "9"}, ",", "."},
		{"decimal plus/minus", Locale{RegionalFormat: "de-DE", DecimalSeparator: "+"}, ",", "."},
		{"grouping unicode minus", Locale{RegionalFormat: "de-DE", GroupingSeparator: "\u2212"}, ",", "."},
		{"decimal space", Locale{RegionalFormat: "de-DE", DecimalSeparator: " "}, ",", "."},
		{"decimal control", Locale{RegionalFormat: "de-DE", DecimalSeparator: "\n"}, ",", "."},
		{"decimal invalid utf8", Locale{RegionalFormat: "de-DE", DecimalSeparator: "\xff"}, ",", "."},
		{"decimal arabic grouping alias", Locale{RegionalFormat: "en-US", DecimalSeparator: "\u066c"}, ".", ","},
		{"decimal multi-rune with arabic grouping alias", Locale{RegionalFormat: "en-US", DecimalSeparator: ":\u066c"}, ".", ","},
		{"grouping arabic decimal alias", Locale{RegionalFormat: "en-US", GroupingSeparator: "\u066b"}, ".", ","},
		{"grouping multi-rune with arabic decimal alias", Locale{RegionalFormat: "en-US", GroupingSeparator: "\u066b "}, ".", ","},
		{"same as CLDR grouping falls back both", Locale{RegionalFormat: "en-US", DecimalSeparator: ","}, ".", ","},
		{"both equal custom falls back both", Locale{RegionalFormat: "de-DE", DecimalSeparator: ";", GroupingSeparator: ";"}, ",", "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if dec, grp := tc.l.ResolvedDecimalSeparator(), tc.l.ResolvedGroupingSeparator(); dec != tc.dec || grp != tc.grp {
				t.Errorf("got (%q, %q), want (%q, %q)", dec, grp, tc.dec, tc.grp)
			}
		})
	}

	// WithRegionalFormat clears all derived overrides and clones Languages.
	wd := time.Monday
	sourced := Locale{
		Languages:            []string{"en-US"},
		RegionalFormat:       "en-US",
		FirstWeekday:         &wd,
		HourCycle:            HourCycle12,
		DecimalSeparator:     ";",
		GroupingSeparator:    "_",
		sourceRegionalFormat: "en-US",
		numberFormatRegion:   "de-DE",
		hasNumberSource:      true,
		numberGrouping:       platform.NumberGrouping{Kind: platform.NumberGroupingDisabled},
	}
	// Linux LC_NUMERIC style isolation: date stays en-US while numbers use de-DE.
	if sourced.ResolvedFirstWeekday() != time.Monday || sourced.ResolvedDecimalSeparator() != ";" {
		t.Fatalf("unexpected sourced locale resolution: %+v", sourced)
	}
	linuxOnly := Locale{
		Languages:            []string{"en-US"},
		RegionalFormat:       "en-US",
		sourceRegionalFormat: "en-US",
		numberFormatRegion:   "de-DE",
		hasNumberSource:      true,
	}
	if linuxOnly.ResolvedFirstWeekday() != time.Sunday || linuxOnly.ResolvedHourCycle() != HourCycle12 ||
		linuxOnly.ResolvedDecimalSeparator() != "," || linuxOnly.ResolvedGroupingSeparator() != "." {
		t.Fatalf("Linux LC_NUMERIC isolation failed: weekday=%v hour=%v dec=%q grp=%q",
			linuxOnly.ResolvedFirstWeekday(), linuxOnly.ResolvedHourCycle(),
			linuxOnly.ResolvedDecimalSeparator(), linuxOnly.ResolvedGroupingSeparator())
	}

	// Direct struct copy mutating RegionalFormat without WithRegionalFormat ignores stale OS metadata.
	staleCopy := sourced
	staleCopy.RegionalFormat = "de-CH"
	if dec, grp := staleCopy.ResolvedDecimalSeparator(), staleCopy.ResolvedGroupingSeparator(); dec != "." || grp != "'" {
		t.Fatalf("stale copied RegionalFormat leaked old separators: (%q, %q)", dec, grp)
	}
	if nf := staleCopy.resolveNumberFormat(); nf.groupingPattern.Kind != platform.NumberGroupingPattern || nf.groupingPattern.Sizes[0] != 3 {
		t.Fatalf("stale copied RegionalFormat leaked old grouping pattern: %+v", nf.groupingPattern)
	}

	// WithRegionalFormat clears everything and detaches Languages slice.
	derived := sourced.WithRegionalFormat("fr-FR")
	derived.Languages[0] = "fr-FR"
	if sourced.Languages[0] != "en-US" {
		t.Fatal("WithRegionalFormat aliased Languages slice")
	}
	if derived.FirstWeekday != nil || derived.HourCycle != HourCycleDefault ||
		derived.DecimalSeparator != "" || derived.GroupingSeparator != "" ||
		derived.hasNumberSource || derived.numberFormatRegion != "" || derived.sourceRegionalFormat != "" ||
		derived.numberGrouping != (platform.NumberGrouping{}) {
		t.Fatalf("WithRegionalFormat left derived fields: %+v", derived)
	}
	if dec, grp := derived.ResolvedDecimalSeparator(), derived.ResolvedGroupingSeparator(); dec != "," || grp != "\u202f" {
		t.Fatalf("derived fr-FR resolved (%q, %q), want (\",\", \"\\u202f\")", dec, grp)
	}
	if derived.equal(sourced) || !derived.equal(derived.clone()) {
		t.Fatal("Locale.equal mismatch")
	}
}

func TestLinuxNumericLocaleCAndPOSIX(t *testing.T) {
	envs := []struct {
		name      string
		env       map[string]string
		wantReg   string
		wantFirst time.Weekday
		wantCycle HourCycle
	}{
		{
			name:      "LC_TIME de_DE + LC_NUMERIC C",
			env:       map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": "C"},
			wantReg:   "de-DE",
			wantFirst: time.Monday,
			wantCycle: HourCycle24,
		},
		{
			name:      "LC_TIME de_DE + LC_NUMERIC POSIX",
			env:       map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": "POSIX"},
			wantReg:   "de-DE",
			wantFirst: time.Monday,
			wantCycle: HourCycle24,
		},
		{
			name:      "LC_TIME de_DE + LC_NUMERIC C.UTF-8",
			env:       map[string]string{"LC_TIME": "de_DE.UTF-8", "LC_NUMERIC": "C.UTF-8"},
			wantReg:   "de-DE",
			wantFirst: time.Monday,
			wantCycle: HourCycle24,
		},
		{
			name:      "LC_TIME fr_FR + blank LC_NUMERIC + LANG C",
			env:       map[string]string{"LC_TIME": "fr_FR.UTF-8", "LC_NUMERIC": " ", "LANG": "C"},
			wantReg:   "fr-FR",
			wantFirst: time.Monday,
			wantCycle: HourCycle24,
		},
		{
			name:      "LC_ALL C overrides LC_TIME de_DE",
			env:       map[string]string{"LC_ALL": "C", "LC_TIME": "de_DE.UTF-8"},
			wantReg:   "",
			wantFirst: time.Monday,
			wantCycle: HourCycle24,
		},
	}

	for _, tc := range envs {
		t.Run(tc.name, func(t *testing.T) {
			l := readLinuxEnvLocale([]string{"en-US"}, func(k string) string { return tc.env[k] })
			if l.RegionalFormat != tc.wantReg {
				t.Fatalf("RegionalFormat = %q, want %q", l.RegionalFormat, tc.wantReg)
			}
			if got := l.ResolvedFirstWeekday(); got != tc.wantFirst {
				t.Fatalf("ResolvedFirstWeekday = %v, want %v", got, tc.wantFirst)
			}
			if got := l.ResolvedHourCycle(); got != tc.wantCycle {
				t.Fatalf("ResolvedHourCycle = %v, want %v", got, tc.wantCycle)
			}
			if dec, grp := l.ResolvedDecimalSeparator(), l.ResolvedGroupingSeparator(); dec != "." || grp != "," {
				t.Fatalf("resolved separators = (%q, %q), want (\".\", \",\")", dec, grp)
			}

			val := 1.5
			changes := 0
			h := NewHeadless(newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					NumberField("n", val).Precision(3).Width(200).
						OnChange(func(_ *Cx, v float64) { val = v; changes++ }),
				)
			}), HeadlessOptions{})
			defer h.Close()

			h.SetSystemLocale(l)
			if txt, _, _ := h.FieldText("root/n"); txt != "1.500" {
				t.Fatalf("display = %q, want \"1.500\"", txt)
			}

			before := changes
			h.Focus("root/n")
			must(t, h.Press("mod-a"))
			h.Type("2.75")
			must(t, h.Press("enter"))
			if val != 2.75 || changes != before+1 {
				t.Fatalf("\"2.75\" parsed as val=%v changes=%d, want 2.75 (+1)", val, changes-before)
			}

			// Differing value with 3 fractional digits exercises real parseLocaleNumber
			// (no text==expected short-circuit) and must parse as 3.5, not de-DE 3500.
			must(t, h.Press("mod-a"))
			h.Type("3.500")
			must(t, h.Press("enter"))
			if val != 3.5 || changes != before+2 {
				t.Fatalf("\"3.500\" parsed as val=%v changes=%d, want 3.5 (+2)", val, changes-before)
			}

			// Comma as misplaced decimal under C/POSIX must be rejected, not read as 1.5.
			must(t, h.Press("mod-a"))
			h.Type("1,5")
			must(t, h.Press("enter"))
			if val != 3.5 || changes != before+2 {
				t.Fatalf("\"1,5\" unexpectedly accepted as %v (changes=%d)", val, changes-before)
			}

			// Grouping with comma remains valid under default/POSIX fallback.
			must(t, h.Press("mod-a"))
			h.Type("1,234.5")
			must(t, h.Press("enter"))
			if val != 1234.5 || changes != before+3 {
				t.Fatalf("\"1,234.5\" parsed as val=%v changes=%d, want 1234.5 (+3)", val, changes-before)
			}
		})
	}

	// Struct copy changing RegionalFormat without WithRegionalFormat clears C/POSIX override.
	enWithC := readLinuxEnvLocale([]string{"en-US"}, func(k string) string {
		return map[string]string{"LC_TIME": "en_US.UTF-8", "LC_NUMERIC": "C"}[k]
	})
	copied := enWithC
	copied.RegionalFormat = "de-DE"
	if dec := copied.ResolvedDecimalSeparator(); dec != "," {
		t.Fatalf("struct copy changed RegionalFormat leaked C override: dec=%q", dec)
	}

	// End-to-end verification of readSystemLocale on real Linux hosts.
	if runtime.GOOS == "linux" {
		t.Setenv("LC_ALL", "")
		t.Setenv("LC_TIME", "de_DE.UTF-8")
		t.Setenv("LC_NUMERIC", "C")
		sysLoc := readSystemLocale()
		if sysLoc.RegionalFormat != "de-DE" || sysLoc.ResolvedDecimalSeparator() != "." {
			t.Fatalf("Linux readSystemLocale() = %+v (dec=%q)", sysLoc, sysLoc.ResolvedDecimalSeparator())
		}
	}
}

func TestHeadlessSystemLocaleSeparatorsFollowRegion(t *testing.T) {
	region := "" // "" keeps the system's RegionalFormat
	h := NewHeadless(newView(func(cx *Cx) Element {
		l := cx.App().SystemLocale()
		if region != "" {
			l.RegionalFormat = region
		}
		return Div().ID("root").Column().Child(NumberField("n", 1.5).Precision(1).Locale(l))
	}), HeadlessOptions{})
	defer h.Close()

	h.SetSystemLocale(Locale{Languages: []string{"de-DE"}, RegionalFormat: "de-DE", DecimalSeparator: ";"})
	if txt, _, _ := h.FieldText("root/n"); txt != "1;5" {
		t.Fatalf("system separator: text = %q, want \"1;5\"", txt)
	}
	// As on the platforms, a copy whose RegionalFormat changed drops the
	// system's separators and uses the new region's.
	region = "fr-FR"
	h.do(func() { h.w.invalidate(h.w.root) })
	h.Settle()
	if txt, _, _ := h.FieldText("root/n"); txt != "1,5" {
		t.Fatalf("changed RegionalFormat: text = %q, want \"1,5\"", txt)
	}
	noErrors(t, h)
}
