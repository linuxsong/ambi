package core

import (
	"os"
	"runtime"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/localedata"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

// HourCycle is the clock convention used for displaying time of day.
type HourCycle uint8

const (
	// HourCycleDefault selects the regional default clock convention.
	HourCycleDefault HourCycle = iota
	// HourCycle12 displays 1-12 with a day period.
	HourCycle12
	// HourCycle24 displays 0-23.
	HourCycle24
)

// Locale describes the user's preferred UI languages and regional formatting
// settings. Languages choose UI translations and automatic layout direction;
// RegionalFormat chooses date, time, and number formatting defaults.
type Locale struct {
	// Languages lists preferred BCP 47 language tags, most preferred first.
	Languages []string
	// RegionalFormat is the BCP 47 locale for date, time, and number defaults.
	RegionalFormat string
	// FirstWeekday is the system's first day of the week, or nil for the regional default.
	FirstWeekday *time.Weekday
	// HourCycle is the system's clock convention; HourCycleDefault uses the regional default.
	HourCycle HourCycle
	// DecimalSeparator is the system's decimal separator, or "" for the regional default.
	DecimalSeparator string
	// GroupingSeparator is the system's digit grouping separator, or "" for the regional default.
	GroupingSeparator string

	sourceRegionalFormat string
	numberFormatRegion   string
	hasNumberSource      bool
	numberGrouping       platform.NumberGrouping
}

func defaultHeadlessLocale() Locale {
	return Locale{
		Languages:      []string{"en-US"},
		RegionalFormat: "en-US",
	}
}

// WithRegionalFormat returns a copy with RegionalFormat set to tag and clears
// derived regional overrides (FirstWeekday, HourCycle, DecimalSeparator,
// GroupingSeparator, and cached OS number metadata) so they resolve for tag.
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

// ResolvedFirstWeekday returns FirstWeekday when valid, otherwise the regional
// default from CLDR data (unknown regions default to Monday).
func (l Locale) ResolvedFirstWeekday() time.Weekday {
	if l.FirstWeekday != nil && *l.FirstWeekday >= time.Sunday && *l.FirstWeekday <= time.Saturday {
		return *l.FirstWeekday
	}
	return localedata.FirstWeekday(l.RegionalFormat)
}

// ResolvedHourCycle returns HourCycle when explicitly set to 12 or 24,
// otherwise the regional default (unknown regions default to HourCycle24).
func (l Locale) ResolvedHourCycle() HourCycle {
	if l.HourCycle == HourCycle12 || l.HourCycle == HourCycle24 {
		return l.HourCycle
	}
	if localedata.HourCycle(l.RegionalFormat) == 12 {
		return HourCycle12
	}
	return HourCycle24
}

// ResolvedDecimalSeparator returns DecimalSeparator when valid and paired with
// RegionalFormat, otherwise the regional default; never "".
func (l Locale) ResolvedDecimalSeparator() string {
	return l.resolveNumberFormat().decimal
}

// ResolvedGroupingSeparator returns GroupingSeparator when valid and paired
// with RegionalFormat, otherwise the regional default; never "".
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
	base := localedata.NumberSymbols(tag)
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
	pat, cldrThreeTwo := resolveGroupingPattern(base, cldrPat, patOverride)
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

func resolveGroupingPattern(
	base localedata.NumberFormat,
	cldrPat platform.NumberGrouping,
	override platform.NumberGrouping,
) (platform.NumberGrouping, bool) {
	cldrThreeTwo := base.PrimaryGroup == 3 && base.SecondaryGroup == 2
	if override.Kind == platform.NumberGroupingDisabled {
		return override, false
	}
	if validNumberGrouping(override) {
		if cldrThreeTwo && override != cldrPat {
			cldrThreeTwo = false
		}
		return override, cldrThreeTwo
	}
	return cldrPat, cldrThreeTwo
}

func cldrGroupingPattern(base localedata.NumberFormat) platform.NumberGrouping {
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

func isDisallowedNumberSeparatorRune(r rune, allowSpace bool) bool {
	if unicode.IsDigit(r) || unicode.IsControl(r) {
		return true
	}
	switch r {
	case '+', '-', '\u2212', '\uff0b', '\uff0d', '\u200e', '\u200f', '\u061c':
		return true
	}
	if allowSpace {
		return r == '\u066b'
	}
	return unicode.IsSpace(r) || r == '\u066c'
}

func validNumberSeparator(s string, allowSpace bool) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 3 {
		return false
	}
	for _, r := range s {
		if isDisallowedNumberSeparatorRune(r, allowSpace) {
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

func weekdaysEqual(a, b *time.Weekday) bool {
	if a == b {
		return true
	}
	return a != nil && b != nil && *a == *b
}

func localeEqual(a, b Locale) bool {
	return a.RegionalFormat == b.RegionalFormat &&
		a.HourCycle == b.HourCycle &&
		a.DecimalSeparator == b.DecimalSeparator &&
		a.GroupingSeparator == b.GroupingSeparator &&
		a.sourceRegionalFormat == b.sourceRegionalFormat &&
		a.numberFormatRegion == b.numberFormatRegion &&
		a.hasNumberSource == b.hasNumberSource &&
		a.numberGrouping == b.numberGrouping &&
		weekdaysEqual(a.FirstWeekday, b.FirstWeekday) &&
		slices.Equal(a.Languages, b.Languages)
}

func applyNumericFormatOverride(l Locale, num string, set bool) Locale {
	if !set {
		return l
	}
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
	l := Locale{
		Languages:      slices.Clone(langs),
		RegionalFormat: text.EnvRegionalFormat(getenv),
	}
	num, set := text.EnvNumericFormat(getenv)
	return applyNumericFormatOverride(l, num, set)
}

func readSystemLocale() Locale {
	if runtime.GOOS == "linux" {
		return readLinuxEnvLocale(text.SystemLanguages(), os.Getenv)
	}
	return Locale{
		Languages:      text.SystemLanguages(),
		RegionalFormat: text.SystemRegionalFormat(),
	}
}

func applyDatePreferences(plat platform.Platform, l Locale) Locale {
	reader, ok := plat.(platform.LocaleDatePreferences)
	if !ok {
		return l
	}
	dp := reader.DatePreferences()
	l.FirstWeekday = nil
	if dp.FirstWeekday != nil {
		wd := *dp.FirstWeekday
		l.FirstWeekday = &wd
	}
	l.HourCycle = HourCycleDefault
	switch dp.HourCycle {
	case 12:
		l.HourCycle = HourCycle12
	case 24:
		l.HourCycle = HourCycle24
	}
	return l
}

func applyNumberPreferences(plat platform.Platform, l Locale) Locale {
	reader, ok := plat.(platform.LocaleNumberPreferences)
	if !ok {
		return l
	}
	np := reader.NumberPreferences()
	l.DecimalSeparator = np.DecimalSeparator
	l.GroupingSeparator = np.GroupingSeparator
	l.numberGrouping = np.Grouping
	l.sourceRegionalFormat = l.RegionalFormat
	l.hasNumberSource = true
	return l
}

func readPlatformLocale(plat platform.Platform) Locale {
	var l Locale
	if src, ok := plat.(platform.LocaleSource); ok {
		snap := src.SystemLocale()
		l = Locale{
			Languages:      slices.Clone(snap.Languages),
			RegionalFormat: snap.RegionalFormat,
		}
	} else {
		l = readSystemLocale()
	}
	l = applyDatePreferences(plat, l)
	return normalizeLocale(applyNumberPreferences(plat, l))
}

func directionForLanguages(languages []string) LayoutDirection {
	if text.PreferredRightToLeft(languages) {
		return LayoutDirectionRightToLeft
	}
	return LayoutDirectionLeftToRight
}

type readOnlyLocaleSource struct {
	state *CustomState[Locale]
}

func (s readOnlyLocaleSource) isNilSource() bool { return s.state == nil }
func (readOnlyLocaleSource) isStableSource()     {}
func (s readOnlyLocaleSource) readSource(fc FrameClock) Locale {
	return s.Get(fc)
}

func (s readOnlyLocaleSource) Get(rc ReadContext) Locale {
	if s.state == nil {
		return Locale{}
	}
	return s.state.Get(rc).clone()
}

func (s readOnlyLocaleSource) Peek() Locale {
	if s.state == nil {
		return Locale{}
	}
	return s.state.Peek().clone()
}

type constLocaleSource struct {
	owner *App
}

func (constLocaleSource) isNilSource() bool { return false }
func (constLocaleSource) isStableSource()   {}
func (s constLocaleSource) readSource(fc FrameClock) Locale {
	return s.Get(fc)
}

func (s constLocaleSource) Get(rc ReadContext) Locale {
	checkClosedSourceRead(s.owner, rc, "LocaleSource.Get")
	return Locale{}
}

func (s constLocaleSource) Peek() Locale {
	checkPeekAllowed(s.owner, "LocaleSource.Peek")
	return Locale{}
}

func (a *App) storedSystemLocale() Locale {
	if a == nil {
		return Locale{}
	}
	if env := a.sysEnv.Load(); env != nil {
		return env.sysLocale
	}
	return Locale{}
}

func (a *App) effectiveLocale() Locale {
	if a == nil {
		return Locale{}
	}
	env := a.sysEnv.Load()
	if env == nil {
		return Locale{}
	}
	if env.localeOverride != nil {
		return *env.localeOverride
	}
	return env.sysLocale
}

func (a *App) syncEffectiveLocaleInBatch(env *appSystemEnv) {
	eff := a.effectiveLocale()
	prevDir := a.effectiveLayoutDir()
	env.autoDir = directionForLanguages(eff.Languages)
	env.localeSource.Set(eff.clone())
	if a.effectiveLayoutDir() != prevDir && len(a.windows) > 0 {
		for _, w := range slices.Clone(a.windows) {
			w.onAppLayoutDirectionChanged()
		}
	}
}

func (a *App) syncEffectiveLocaleAndFontsInBatch(env *appSystemEnv, prevEffLangs []string) {
	a.syncEffectiveLocaleInBatch(env)
	if !slices.Equal(a.effectiveLocale().Languages, prevEffLangs) {
		a.syncEffectiveLocaleFonts()
	}
}

func (a *App) syncEffectiveLocaleFonts() {
	if a == nil || !a.canAcceptWindow() || len(a.windows) == 0 {
		return
	}
	langs := a.effectiveLocale().Languages
	for _, w := range slices.Clone(a.windows) {
		if w == nil || w.closed || w.fonts == nil {
			continue
		}
		if w.fonts.SetLanguages(langs) {
			w.invalidateTextLayoutForPreferencesDirty()
		}
	}
}

func (a *App) readPlatformLocaleChangeForOS(p platform.Platform, goos string) Locale {
	if _, hasSource := p.(platform.LocaleSource); hasSource || goos != "linux" {
		return readPlatformLocale(p)
	}
	return normalizeLocale(applyNumberPreferences(p, applyDatePreferences(p, a.storedSystemLocale().clone())))
}

func (a *App) onPlatformLocaleChanged(p platform.Platform, epoch uint64) {
	next := a.readPlatformLocaleChangeForOS(p, runtime.GOOS)
	if !a.isCurrentPlatformToken(p, epoch) {
		return
	}
	a.applySystemLocale(next)
}

func (a *App) applySystemLocale(next Locale) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.applySystemLocale")
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	next = normalizeLocale(next)
	prevSys := env.sysLocale
	prevEff := a.effectiveLocale()
	env.sysLocale = next
	env.localeSeeded = true

	effChanged := !localeEqual(a.effectiveLocale(), prevEff)
	sysChanged := !localeEqual(next, prevSys)
	if !effChanged && !sysChanged {
		return
	}
	normalReturn := false
	defer func() {
		if normalReturn {
			return
		}
		orig := recover()
		cleanupPanic := a.finishSystemOutboxOnUnwindCollectPanic(env)
		if finalPanic := mergePanic(orig, cleanupPanic); finalPanic != nil {
			panic(finalPanic)
		}
	}()
	a.Batch(func() {
		if effChanged {
			a.syncEffectiveLocaleAndFontsInBatch(env, prevEff.Languages)
		}
		if sysChanged {
			env.localeNotifyDirty = true
		}
	})
	if effChanged && a.canAcceptWindow() {
		a.wakeVisibleLiveWindows()
	}
	normalReturn = true
	if a.canAcceptWindow() {
		a.flushOrScheduleSystemOutboxes()
	}
}

func (a *App) ensureHeadlessSystemLocaleSeeded() {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.ensureHeadlessSystemLocaleSeeded")
	if !a.canAcceptWindow() || a.plat != nil {
		return
	}
	env := a.ensureSysEnv()
	if env == nil || env.localeSeeded {
		return
	}
	seed := defaultHeadlessLocale()
	env.sysLocale = seed
	env.localeSeeded = true
	if env.localeOverride != nil {
		return
	}
	eff := seed.clone()
	if len(a.windows) == 0 {
		env.autoDir = directionForLanguages(eff.Languages)
		env.localeSource.Set(eff)
		return
	}
	a.Batch(func() {
		a.syncEffectiveLocaleInBatch(env)
		a.syncEffectiveLocaleFonts()
	})
	a.wakeVisibleLiveWindows()
}

// SystemLocale returns a deep copy of the latest host system locale snapshot.
// UI-thread-only; returns a zero Locale when a is nil or unseeded.
func (a *App) SystemLocale() Locale {
	if a != nil {
		a.checkUIThread("App.SystemLocale")
		checkNotDisposing(a, "App.SystemLocale")
	}
	return a.storedSystemLocale().clone()
}

// OnSystemLocaleChange sets a UI-thread callback invoked when SystemLocale
// changes. App-level SetLocale / ClearLocaleOverride overrides never invoke fn.
// Passing nil removes the callback.
func (a *App) OnSystemLocaleChange(fn func(Locale)) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.OnSystemLocaleChange")
	if !a.canAcceptWindow() {
		return
	}
	if fn == nil && a.sysEnv.Load() == nil {
		return
	}
	if env := a.ensureSysEnv(); env != nil {
		env.onLocale = fn
	}
}

func (a *App) localeSourceForRead() ReadSource[Locale] {
	if a == nil {
		return constLocaleSource{}
	}
	if env := a.sysEnv.Load(); env != nil {
		return readOnlyLocaleSource{state: &env.localeSource}
	}
	if a.isVerifyReadOnly() || !a.canAcceptWindow() {
		return constLocaleSource{owner: a}
	}
	env := a.ensureSysEnv()
	if env == nil {
		return constLocaleSource{owner: a}
	}
	return readOnlyLocaleSource{state: &env.localeSource}
}

// LocaleSource returns a reactive ReadSource for the effective application
// locale (app override when set, otherwise SystemLocale). UI-thread-only.
func (a *App) LocaleSource() ReadSource[Locale] {
	if a != nil {
		a.checkUIThread("App.LocaleSource")
		checkNotDisposing(a, "App.LocaleSource")
	}
	return a.localeSourceForRead()
}

// SetLocale overrides the effective application locale without mutating
// SystemLocale or invoking OnSystemLocaleChange.
func (a *App) SetLocale(locale Locale) {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.SetLocale")
	if !a.canAcceptWindow() {
		return
	}
	env := a.ensureSysEnv()
	if env == nil {
		return
	}
	next := normalizeLocale(locale)
	if env.localeOverride != nil && localeEqual(*env.localeOverride, next) {
		return
	}
	prevEff := a.effectiveLocale()
	env.localeOverride = &next
	if localeEqual(a.effectiveLocale(), prevEff) {
		return
	}
	a.Batch(func() {
		a.syncEffectiveLocaleAndFontsInBatch(env, prevEff.Languages)
	})
	a.wakeVisibleLiveWindows()
}

// ClearLocaleOverride removes any App.SetLocale override and resumes following
// SystemLocale without invoking OnSystemLocaleChange.
func (a *App) ClearLocaleOverride() {
	if a == nil {
		return
	}
	checkWriteAllowed(a, "App.ClearLocaleOverride")
	if !a.canAcceptWindow() {
		return
	}
	env := a.sysEnv.Load()
	if env == nil || env.localeOverride == nil {
		return
	}
	prevEff := a.effectiveLocale()
	env.localeOverride = nil
	if localeEqual(a.effectiveLocale(), prevEff) {
		return
	}
	a.Batch(func() {
		a.syncEffectiveLocaleAndFontsInBatch(env, prevEff.Languages)
	})
	a.wakeVisibleLiveWindows()
}

// Locale returns a deep copy of the effective application locale and subscribes
// cx when live. Offline reads return the current effective locale without
// subscribing.
func (cx *Cx) Locale() Locale {
	app, offline := cx.prepareEnvRead("Cx.Locale")
	if app == nil {
		return Locale{}
	}
	if offline {
		return app.effectiveLocale().clone()
	}
	return app.localeSourceForRead().Get(cx)
}

func encodeHourCycleToBridge(hc HourCycle) uint8 {
	switch hc {
	case HourCycle12:
		return corebridge.HourCycle12
	case HourCycle24:
		return corebridge.HourCycle24
	default:
		return corebridge.HourCycleDefault
	}
}

func decodeHourCycleFromBridge(v uint8) HourCycle {
	switch v {
	case corebridge.HourCycle12:
		return HourCycle12
	case corebridge.HourCycle24:
		return HourCycle24
	default:
		return HourCycleDefault
	}
}

func encodeGroupingToBridge(g platform.NumberGrouping) corebridge.NumberGroupingDTO {
	switch g.Kind {
	case platform.NumberGroupingDisabled:
		return corebridge.NumberGroupingDTO{Kind: corebridge.NumberGroupingDisabled}
	case platform.NumberGroupingPattern:
		if !validNumberGrouping(g) {
			return corebridge.NumberGroupingDTO{}
		}
		var sizes [8]uint8
		copy(sizes[:g.Count], g.Sizes[:g.Count])
		return corebridge.NumberGroupingDTO{
			Kind:       corebridge.NumberGroupingPattern,
			Sizes:      sizes,
			Count:      g.Count,
			RepeatLast: g.RepeatLast,
		}
	default:
		return corebridge.NumberGroupingDTO{}
	}
}

func decodeGroupingFromBridge(dto corebridge.NumberGroupingDTO) platform.NumberGrouping {
	switch dto.Kind {
	case corebridge.NumberGroupingDisabled:
		return platform.NumberGrouping{Kind: platform.NumberGroupingDisabled}
	case corebridge.NumberGroupingPattern:
		if dto.Count == 0 || int(dto.Count) > len(dto.Sizes) {
			return platform.NumberGrouping{}
		}
		var sizes [8]uint8
		copy(sizes[:dto.Count], dto.Sizes[:dto.Count])
		g := platform.NumberGrouping{
			Kind:       platform.NumberGroupingPattern,
			Sizes:      sizes,
			Count:      dto.Count,
			RepeatLast: dto.RepeatLast,
		}
		if !validNumberGrouping(g) {
			return platform.NumberGrouping{}
		}
		return g
	default:
		return platform.NumberGrouping{}
	}
}

func encodeLocaleToBridgeDTO(locale any) corebridge.LocaleDTO {
	var loc Locale
	switch v := locale.(type) {
	case Locale:
		loc = v.clone()
	case *Locale:
		if v == nil {
			return corebridge.LocaleDTO{}
		}
		loc = v.clone()
	default:
		return corebridge.LocaleDTO{}
	}
	return corebridge.LocaleDTO{
		Languages:            loc.Languages,
		RegionalFormat:       loc.RegionalFormat,
		FirstWeekday:         loc.FirstWeekday,
		HourCycle:            encodeHourCycleToBridge(loc.HourCycle),
		DecimalSeparator:     loc.DecimalSeparator,
		GroupingSeparator:    loc.GroupingSeparator,
		SourceRegionalFormat: loc.sourceRegionalFormat,
		NumberFormatRegion:   loc.numberFormatRegion,
		HasNumberSource:      loc.hasNumberSource,
		NumberGrouping:       encodeGroupingToBridge(loc.numberGrouping),
	}
}

func decodeLocaleFromBridgeDTO(dto corebridge.LocaleDTO) Locale {
	loc := Locale{
		Languages:            slices.Clone(dto.Languages),
		RegionalFormat:       dto.RegionalFormat,
		HourCycle:            decodeHourCycleFromBridge(dto.HourCycle),
		DecimalSeparator:     dto.DecimalSeparator,
		GroupingSeparator:    dto.GroupingSeparator,
		sourceRegionalFormat: dto.SourceRegionalFormat,
		numberFormatRegion:   dto.NumberFormatRegion,
		hasNumberSource:      dto.HasNumberSource,
		numberGrouping:       decodeGroupingFromBridge(dto.NumberGrouping),
	}
	if dto.FirstWeekday != nil {
		wd := *dto.FirstWeekday
		loc.FirstWeekday = &wd
	}
	return loc
}

func pairManualLocaleSeparators(loc Locale) Locale {
	if !loc.hasNumberSource && (loc.DecimalSeparator != "" || loc.GroupingSeparator != "") {
		loc.sourceRegionalFormat = loc.RegionalFormat
		loc.hasNumberSource = true
	}
	return loc
}

func normalizeLocale(loc Locale) Locale {
	return pairManualLocaleSeparators(loc.clone())
}
