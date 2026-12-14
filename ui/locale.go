package ui

import (
	"runtime"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/cldr"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// Locale is the user's language and regional settings. The
// languages choose the language of the UI; the regional format chooses how
// dates, times and numbers are written. Users set them separately, so an
// English UI with German formats is common.
type Locale struct {
	// Languages are the preferred languages as BCP 47 tags ("zh-Hans-CN",
	// "en-US"), most preferred first; empty when unknown. An app picks the
	// first one it has translations for.
	Languages []string
	// RegionalFormat is the locale for formatting dates, times and numbers
	// as a BCP 47 tag ("en-GB"); "" when unknown.
	RegionalFormat string
	// FirstWeekday is the system's first day of the week. Nil uses the
	// default for RegionalFormat.
	FirstWeekday *time.Weekday
	// HourCycle is the system's clock convention. HourCycleDefault uses
	// the default for RegionalFormat.
	HourCycle HourCycle
	// DecimalSeparator is the system's decimal separator ("," in de-DE).
	// "" uses the default for RegionalFormat.
	DecimalSeparator string
	// GroupingSeparator is the system's digit grouping separator ("." in
	// de-DE). "" uses the default for RegionalFormat.
	GroupingSeparator string

	sourceRegionalFormat string
	numberFormatRegion   string
	hasNumberSource      bool
	numberGrouping       platform.NumberGrouping
}

// HourCycle is the clock convention used for displaying time of day.
type HourCycle uint8

const (
	HourCycleDefault HourCycle = iota // use the regional default
	HourCycle12                       // 1–12 with a day period
	HourCycle24                       // 0–23
)

// ResolvedFirstWeekday returns the system setting when specified, otherwise
// the regional default. An unknown region defaults to Monday.
func (l Locale) ResolvedFirstWeekday() time.Weekday {
	if l.FirstWeekday != nil && *l.FirstWeekday >= time.Sunday && *l.FirstWeekday <= time.Saturday {
		return *l.FirstWeekday
	}
	return cldr.FirstWeekday(l.RegionalFormat)
}

// ResolvedHourCycle returns the system setting when specified, otherwise
// the regional default. An unknown region defaults to HourCycle24.
func (l Locale) ResolvedHourCycle() HourCycle {
	switch l.HourCycle {
	case HourCycle12, HourCycle24:
		return l.HourCycle
	}
	if cldr.HourCycle(l.RegionalFormat) == 12 {
		return HourCycle12
	}
	return HourCycle24
}

// WithRegionalFormat returns a copy with RegionalFormat set to tag and clears
// all derived regional overrides (FirstWeekday, HourCycle, DecimalSeparator,
// GroupingSeparator, and cached OS number metadata) so they resolve for the
// new region.
func (l Locale) WithRegionalFormat(tag string) Locale {
	l = l.clone()
	l.RegionalFormat = tag
	l.FirstWeekday = nil
	l.HourCycle = HourCycleDefault
	l.DecimalSeparator = ""
	l.GroupingSeparator = ""
	l.sourceRegionalFormat = ""
	l.numberFormatRegion = ""
	l.hasNumberSource = false
	l.numberGrouping = platform.NumberGrouping{}
	return l
}

// ResolvedDecimalSeparator returns DecimalSeparator when valid, else the
// regional default; never "".
func (l Locale) ResolvedDecimalSeparator() string {
	return l.resolveNumberFormat().decimal
}

// ResolvedGroupingSeparator returns GroupingSeparator when valid, else the
// regional default; never "".
func (l Locale) ResolvedGroupingSeparator() string {
	return l.resolveNumberFormat().grouping
}

type numberFormat struct {
	decimal         string
	grouping        string
	groupingPattern platform.NumberGrouping
	minGrouping     uint8
	cldrThreeTwo    bool
}

func (l Locale) resolveNumberFormat() numberFormat {
	tag := l.RegionalFormat
	var decOverride, grpOverride string
	var patOverride platform.NumberGrouping
	if !l.hasNumberSource || l.RegionalFormat == l.sourceRegionalFormat {
		decOverride = l.DecimalSeparator
		grpOverride = l.GroupingSeparator
		patOverride = l.numberGrouping
		if l.numberFormatRegion != "" {
			tag = l.numberFormatRegion
		}
	}
	base := cldr.NumberSymbols(tag)
	dec := base.Decimal
	if validNumberSeparator(decOverride, false) {
		dec = decOverride
	}
	grp := base.Grouping
	if validNumberSeparator(grpOverride, true) {
		grp = grpOverride
	}
	if dec == grp {
		dec = base.Decimal
		grp = base.Grouping
	}
	cldrPat := cldrGroupingPattern(base)
	pat := cldrPat
	cldrThreeTwo := base.PrimaryGroup == 3 && base.SecondaryGroup == 2
	if patOverride.Kind == platform.NumberGroupingDisabled {
		pat = patOverride
		cldrThreeTwo = false
	} else if validNumberGrouping(patOverride) {
		pat = patOverride
		if cldrThreeTwo && patOverride != cldrPat {
			cldrThreeTwo = false
		}
	}
	minGrp := base.MinimumGroupingDigits
	if minGrp == 0 {
		minGrp = 1
	}
	return numberFormat{
		decimal:         dec,
		grouping:        grp,
		groupingPattern: pat,
		minGrouping:     minGrp,
		cldrThreeTwo:    cldrThreeTwo,
	}
}

func cldrGroupingPattern(base cldr.NumberFormat) platform.NumberGrouping {
	primary := base.PrimaryGroup
	if primary == 0 {
		primary = 3
	}
	pat := platform.NumberGrouping{
		Kind:       platform.NumberGroupingPattern,
		Sizes:      [8]uint8{primary},
		Count:      1,
		RepeatLast: true,
	}
	if base.SecondaryGroup > 0 && base.SecondaryGroup != primary {
		pat.Sizes[1] = base.SecondaryGroup
		pat.Count = 2
	}
	return pat
}

func validNumberGrouping(g platform.NumberGrouping) bool {
	if g.Kind != platform.NumberGroupingPattern || g.Count == 0 || int(g.Count) > len(g.Sizes) {
		return false
	}
	for i := range int(g.Count) {
		if g.Sizes[i] == 0 || g.Sizes[i] > 9 {
			return false
		}
	}
	return true
}

func validNumberSeparator(s string, allowSpace bool) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 3 {
		return false
	}
	for _, r := range s {
		if unicode.IsDigit(r) || unicode.IsControl(r) {
			return false
		}
		switch r {
		case '+', '-', '\u2212', '\uff0b', '\uff0d', '\u200e', '\u200f', '\u061c':
			return false
		}
		// Preserve ADR-062 §4.2 unconditional role aliases: U+066B is always a
		// decimal alias (never grouping), and U+066C/spaces are grouping aliases
		// (never decimal).
		if allowSpace {
			if r == '\u066b' {
				return false
			}
		} else if unicode.IsSpace(r) || r == '\u066c' {
			return false
		}
	}
	return true
}

func (l Locale) clone() Locale {
	l.Languages = slices.Clone(l.Languages)
	if l.FirstWeekday != nil {
		weekday := *l.FirstWeekday
		l.FirstWeekday = &weekday
	}
	return l
}

func (l Locale) equal(o Locale) bool {
	return l.RegionalFormat == o.RegionalFormat && l.HourCycle == o.HourCycle &&
		l.DecimalSeparator == o.DecimalSeparator && l.GroupingSeparator == o.GroupingSeparator &&
		l.sourceRegionalFormat == o.sourceRegionalFormat &&
		l.numberFormatRegion == o.numberFormatRegion &&
		l.hasNumberSource == o.hasNumberSource &&
		l.numberGrouping == o.numberGrouping &&
		(l.FirstWeekday == o.FirstWeekday ||
			l.FirstWeekday != nil && o.FirstWeekday != nil && *l.FirstWeekday == *o.FirstWeekday) &&
		slices.Equal(l.Languages, o.Languages)
}

// SystemLocale reports the system's language and regional settings.
//
// On macOS the languages are the preferred languages and the regional
// format is the Region setting (AppleLocale); DecimalSeparator and
// GroupingSeparator are the Region's symbols for Latin digits
// (CFNumberFormatter) with the custom symbols of System Settings
// (AppleICUNumberSymbols) applied. On Windows they are the preferred display
// languages, the user default locale, and LOCALE_SDECIMAL and
// LOCALE_STHOUSAND including the user's changes (digit grouping follows
// LOCALE_SGROUPING). On Linux the languages come from LANGUAGE, LC_ALL,
// LC_MESSAGES and LANG and the regional format from the first set of
// LC_ALL, LC_TIME, LC_NUMERIC and LANG; the separators are empty and numbers
// follow the first set of LC_ALL, LC_NUMERIC and LANG instead, which may
// differ from RegionalFormat (C and POSIX give "." and ","). In headless
// tests it is the value set with Headless.SetSystemLocale (default en-US for
// both, no separators).
//
// Tags are reduced to language[-Script][-REGION], without extensions or
// variants. FirstWeekday, HourCycle, DecimalSeparator and GroupingSeparator
// hold separate settings when known; ResolvedFirstWeekday, ResolvedHourCycle,
// ResolvedDecimalSeparator and ResolvedGroupingSeparator supply regional
// defaults. To use another regional format, call WithRegionalFormat, which
// also clears those four fields; when RegionalFormat of the result is
// changed directly instead, the system's number settings (separators, digit
// grouping, and LC_NUMERIC on Linux) no longer apply, but FirstWeekday and
// HourCycle are kept.
// The script is kept as the system gives it, so one setting can appear
// as "zh-Hans-CN" and "zh-CN"; match tags with golang.org/x/text/language
// rather than comparing strings.
// The result is a copy the caller may keep and modify.
func (a *App) SystemLocale() Locale { return a.locale.clone() }

// OnSystemLocaleChange sets the function run on the UI thread after the
// system's languages, regional format, first weekday, hour cycle, or number
// separators changed (nil: none). Afterwards all windows re-render, so views
// that read SystemLocale in Render follow without a callback. macOS and
// Windows report changes. On Linux the language and format tags come from the
// startup environment, and GNOME reports weekday and hour cycle changes via
// the desktop portal.
func (a *App) OnSystemLocaleChange(fn func(Locale)) { a.onLocale = fn }

func applyNumericFormatOverride(l Locale, num string, set bool) Locale {
	if !set {
		return l
	}
	// Preserve an explicit POSIX/C LC_NUMERIC (num == "") via sentinel "C"
	// so it overrides RegionalFormat instead of falling back to LC_TIME.
	if num == "" {
		if l.RegionalFormat == "" {
			return l
		}
		num = "C"
	}
	if num != l.RegionalFormat {
		l.numberFormatRegion = num
		l.sourceRegionalFormat = l.RegionalFormat
		l.hasNumberSource = true
	}
	return l
}

func readLinuxEnvLocale(langs []string, getenv func(string) string) Locale {
	l := Locale{Languages: langs, RegionalFormat: text.EnvRegionalFormat(getenv)}
	num, set := text.EnvNumericFormat(getenv)
	return applyNumericFormatOverride(l, num, set)
}

func readSystemLocale() Locale {
	l := Locale{Languages: text.SystemLanguages(), RegionalFormat: text.SystemRegionalFormat()}
	if runtime.GOOS == "linux" {
		num, set := text.SystemNumericFormat()
		l = applyNumericFormatOverride(l, num, set)
	}
	return l
}

func (a *App) withDatePreferences(l Locale) Locale {
	if reader, ok := a.plat.(platform.LocaleDatePreferences); ok {
		p := reader.DatePreferences()
		l.FirstWeekday = p.FirstWeekday
		l.HourCycle = HourCycleDefault
		switch p.HourCycle {
		case 12:
			l.HourCycle = HourCycle12
		case 24:
			l.HourCycle = HourCycle24
		}
	}
	return l
}

func (a *App) withNumberPreferences(l Locale) Locale {
	if reader, ok := a.plat.(platform.LocaleNumberPreferences); ok {
		p := reader.NumberPreferences()
		l.DecimalSeparator = p.DecimalSeparator
		l.GroupingSeparator = p.GroupingSeparator
		l.numberGrouping = p.Grouping
		l.sourceRegionalFormat = l.RegionalFormat
		l.hasNumberSource = true
	}
	return l
}

// watchLocale reads the system locale and follows its changes.
func (a *App) watchLocale() {
	a.locale = a.withNumberPreferences(a.withDatePreferences(readSystemLocale()))
	a.autoDirection = directionForLanguages(a.locale.Languages)
	if w, ok := a.plat.(platform.LocaleWatcher); ok {
		w.WatchLocale(func() {
			defer a.leaveUIThread(a.enterUIThread())
			if idleProbeEnabled {
				idleProbeRecordExternal(idleExtSystemPref)
			}
			l := a.locale
			if runtime.GOOS != "linux" {
				l = readSystemLocale()
			}
			l = a.withDatePreferences(l)
			if runtime.GOOS != "linux" {
				l = a.withNumberPreferences(l)
			}
			a.setLocale(l)
		})
	}
}

func (a *App) setLocale(l Locale) {
	a.refreshCalendarZone()
	if l.equal(a.locale) {
		return
	}
	if !slices.Equal(l.Languages, a.locale.Languages) {
		a.autoDirection = directionForLanguages(l.Languages)
	}
	a.locale = l
	a.envGen++
	if a.onLocale != nil {
		a.onLocale(l.clone())
	}
	a.rerenderWindows()
}

// headlessLocale is the system locale of headless tests until
// SetSystemLocale changes it.
var headlessLocale = Locale{Languages: []string{"en-US"}, RegionalFormat: "en-US"}

// SetSystemLocale simulates a change of the system's language and regional
// settings: when l differs from the current value it runs the
// OnSystemLocaleChange function and re-renders all windows, then waits for
// the resulting frames. Tags are used as given; DecimalSeparator and
// GroupingSeparator, when set, act as the system's custom separators.
func (h *Headless) SetSystemLocale(l Locale) {
	l = l.clone()
	if !l.hasNumberSource && (l.DecimalSeparator != "" || l.GroupingSeparator != "") {
		// Pair them with RegionalFormat as the platforms do, so a copy whose
		// RegionalFormat is changed drops them (see App.SystemLocale).
		l.sourceRegionalFormat, l.hasNumberSource = l.RegionalFormat, true
	}
	h.do(func() { h.app.setLocale(l) })
	h.Settle()
}

func directionForLanguages(languages []string) LayoutDirection {
	if text.PreferredRightToLeft(languages) {
		return LayoutDirectionRightToLeft
	}
	return LayoutDirectionLeftToRight
}
