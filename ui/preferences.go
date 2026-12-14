package ui

import (
	"math"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	defaultTextScale    float32 = 1.0
	minAllowedTextScale float32 = 0.5
	maxAllowedTextScale float32 = 4.0

	defaultDragThreshold float32 = 4.0
	minDragThreshold     float32 = 1.0
	maxDragThreshold     float32 = 64.0

	defaultCaretBlinkInterval = 530 * time.Millisecond
	minCaretBlinkInterval     = 100 * time.Millisecond
	maxCaretBlinkInterval     = 5 * time.Second

	minDoubleClickInterval = 100 * time.Millisecond
	maxDoubleClickInterval = 2 * time.Second
)

// SystemPreferences holds the normalized snapshot of host system preferences
// and accessibility settings read by the UI runtime.
type SystemPreferences struct {
	// Visual and accessibility settings
	Appearance          Appearance // AppearanceLight or AppearanceDark
	AccentColor         Color      // normalized sRGB accent color when HasAccentColor is true
	HasAccentColor      bool
	ReducedMotion       bool // raw OS preference (effective value via App.ReducedMotion / Cx.ReducedMotion)
	ReducedTransparency bool
	HighContrast        bool
	ForcedColors        bool
	BoldText            bool
	TextScale           float32 // raw OS user font scale factor (> 0; 1.0 is default)

	// Interaction and assistive technology settings
	DoubleClickInterval time.Duration // max interval between clicks (> 0; default 500ms)
	DragThreshold       float32       // logical px distance before press becomes drag (> 0; default 4)
	CaretBlinkInterval  time.Duration // half-period of caret blink; 0 means steady (do not blink)
	FullKeyboardAccess  bool          // whether Tab reaches all focusable controls (macOS setting; true on other desktops)
	ScreenReaderActive  bool          // whether a screen reader or active assistive client is running
}

// SystemPreferenceSources exposes read-only reactive ReadSource[T] handles
// for each observable system preference field, usable directly in Derive,
// BackgroundFrom, TextColorFrom, and TextFrom without requiring *Cx.
type SystemPreferenceSources struct {
	Appearance          ReadSource[Appearance]
	AccentColor         ReadSource[Color] // Color.A == 0 when HasAccentColor is false
	ReducedMotion       ReadSource[bool]  // effective reduced motion
	ReducedTransparency ReadSource[bool]
	HighContrast        ReadSource[bool]
	ForcedColors        ReadSource[bool]
	BoldText            ReadSource[bool]
	TextScale           ReadSource[float32] // effective text scale after SetTextScaleRange
	FullKeyboardAccess  ReadSource[bool]    // effective full keyboard access
	ScreenReaderActive  ReadSource[bool]
}

type appPrefValues struct {
	appearance          Value[Appearance]
	accentColor         Value[Color]
	reducedMotion       Value[bool]
	reducedTransparency Value[bool]
	highContrast        Value[bool]
	forcedColors        Value[bool]
	boldText            Value[bool]
	textScale           Value[float32]
	fullKeyboardAccess  Value[bool]
	screenReaderActive  Value[bool]
}

func defaultSystemPreferences() SystemPreferences {
	return SystemPreferences{
		Appearance:          AppearanceLight,
		TextScale:           defaultTextScale,
		DoubleClickInterval: platform.DefaultDoubleClickInterval,
		DragThreshold:       defaultDragThreshold,
		CaretBlinkInterval:  defaultCaretBlinkInterval,
		FullKeyboardAccess:  true,
	}
}

func normUnitComponent(v float32) float32 {
	if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}

func clampDuration(d, minD, maxD time.Duration) time.Duration {
	if d < minD {
		return minD
	}
	if d > maxD {
		return maxD
	}
	return d
}

func clampPreferenceFloat(v, minV, maxV float32) float32 {
	if v < minV {
		return minV
	}
	if v > maxV {
		return maxV
	}
	return v
}

func normalizeSystemPreferences(p SystemPreferences) SystemPreferences {
	if p.Appearance != AppearanceDark {
		p.Appearance = AppearanceLight
	}
	if p.HasAccentColor {
		p.AccentColor = Color{
			R: normUnitComponent(p.AccentColor.R),
			G: normUnitComponent(p.AccentColor.G),
			B: normUnitComponent(p.AccentColor.B),
			A: 1,
		}
	} else {
		p.AccentColor = Color{}
	}
	if math.IsNaN(float64(p.TextScale)) || math.IsInf(float64(p.TextScale), 0) || p.TextScale <= 0 {
		p.TextScale = defaultTextScale
	} else {
		p.TextScale = clampPreferenceFloat(p.TextScale, minAllowedTextScale, maxAllowedTextScale)
	}
	if p.DoubleClickInterval <= 0 {
		p.DoubleClickInterval = platform.DefaultDoubleClickInterval
	} else {
		p.DoubleClickInterval = clampDuration(p.DoubleClickInterval, minDoubleClickInterval, maxDoubleClickInterval)
	}
	if math.IsNaN(float64(p.DragThreshold)) || math.IsInf(float64(p.DragThreshold), 0) || p.DragThreshold <= 0 {
		p.DragThreshold = defaultDragThreshold
	} else {
		p.DragThreshold = clampPreferenceFloat(p.DragThreshold, minDragThreshold, maxDragThreshold)
	}
	if p.CaretBlinkInterval <= 0 {
		p.CaretBlinkInterval = 0
	} else {
		p.CaretBlinkInterval = clampDuration(p.CaretBlinkInterval, minCaretBlinkInterval, maxCaretBlinkInterval)
	}
	return p
}

func snapshotToPreferences(s platform.SystemPreferencesSnapshot) SystemPreferences {
	ap := AppearanceLight
	if s.Dark {
		ap = AppearanceDark
	}
	caret := s.CaretBlinkInterval
	if caret < 0 {
		caret = defaultCaretBlinkInterval
	}
	fka := true
	if s.HasFullKeyboard {
		fka = s.FullKeyboardAccess
	}
	return normalizeSystemPreferences(SystemPreferences{
		Appearance:          ap,
		AccentColor:         Color{R: s.AccentRGBA[0], G: s.AccentRGBA[1], B: s.AccentRGBA[2], A: 1},
		HasAccentColor:      s.HasAccent,
		ReducedMotion:       s.MotionMode != platform.MotionFull,
		ReducedTransparency: s.ReducedTransparency,
		HighContrast:        s.HighContrast,
		ForcedColors:        s.ForcedColors,
		BoldText:            s.BoldText,
		TextScale:           s.TextScale,
		DoubleClickInterval: s.DoubleClickInterval,
		DragThreshold:       s.DragThreshold,
		CaretBlinkInterval:  caret,
		FullKeyboardAccess:  fka,
		ScreenReaderActive:  s.ScreenReaderActive,
	})
}

func readStartupTextScaleFactor(plat platform.Platform) float32 {
	if baseSrc, ok := plat.(platform.TextScaleBaselineSource); ok {
		if s := baseSrc.StartupTextScaleFactor(); s > 0 && !math.IsNaN(float64(s)) && !math.IsInf(float64(s), 0) {
			return s
		}
	}
	return defaultTextScale
}

func readPlatformHighContrastPalette(plat platform.Platform) platform.SystemHighContrastColors {
	if palSrc, ok := plat.(platform.SystemHighContrastPaletteSource); ok {
		return palSrc.HighContrastColors()
	}
	return platform.SystemHighContrastColors{}
}

func readPlatformPreferences(plat platform.Platform) (SystemPreferences, platform.MotionMode) {
	if plat == nil {
		return defaultSystemPreferences(), platform.MotionFull
	}
	if src, ok := plat.(platform.SystemPreferencesSource); ok {
		snap := src.SystemPreferences()
		return snapshotToPreferences(snap), snap.MotionMode
	}
	ap := AppearanceLight
	if plat.DarkAppearance() {
		ap = AppearanceDark
	}
	motion := plat.MotionMode(false)
	p := normalizeSystemPreferences(SystemPreferences{
		Appearance:          ap,
		ReducedMotion:       motion != platform.MotionFull,
		TextScale:           defaultTextScale,
		DoubleClickInterval: plat.DoubleClickInterval(),
		DragThreshold:       defaultDragThreshold,
		CaretBlinkInterval:  defaultCaretBlinkInterval,
		FullKeyboardAccess:  true,
	})
	return p, motion
}

func effectiveAccentColor(p SystemPreferences) Color {
	if p.HasAccentColor {
		return p.AccentColor
	}
	return Color{}
}

func bindPrefValue[T any](v *Value[T], d *valueDomain, initial T) {
	v.value = initial
	if d != nil {
		v.source.app.Store(d)
	}
}

func newAppPrefValues(a *App) *appPrefValues {
	pv := new(appPrefValues)
	d := a.valueDomain()
	p := a.normalizedStoredPreferences()
	bindPrefValue(&pv.appearance, d, p.Appearance)
	bindPrefValue(&pv.accentColor, d, effectiveAccentColor(p))
	bindPrefValue(&pv.reducedMotion, d, a.ReducedMotion())
	bindPrefValue(&pv.reducedTransparency, d, p.ReducedTransparency)
	bindPrefValue(&pv.highContrast, d, p.HighContrast)
	bindPrefValue(&pv.forcedColors, d, p.ForcedColors)
	bindPrefValue(&pv.boldText, d, p.BoldText)
	bindPrefValue(&pv.textScale, d, a.effectiveTextScale())
	bindPrefValue(&pv.fullKeyboardAccess, d, a.effectiveFullKeyboardAccess())
	bindPrefValue(&pv.screenReaderActive, d, p.ScreenReaderActive)
	return pv
}

func (a *App) ensurePrefValues() *appPrefValues {
	if a.prefValues == nil {
		a.prefValues = newAppPrefValues(a)
	}
	return a.prefValues
}

func (pv *appPrefValues) sources() SystemPreferenceSources {
	return SystemPreferenceSources{
		Appearance:          readOnlyValue[Appearance]{v: &pv.appearance},
		AccentColor:         readOnlyValue[Color]{v: &pv.accentColor},
		ReducedMotion:       readOnlyValue[bool]{v: &pv.reducedMotion},
		ReducedTransparency: readOnlyValue[bool]{v: &pv.reducedTransparency},
		HighContrast:        readOnlyValue[bool]{v: &pv.highContrast},
		ForcedColors:        readOnlyValue[bool]{v: &pv.forcedColors},
		BoldText:            readOnlyValue[bool]{v: &pv.boldText},
		TextScale:           readOnlyValue[float32]{v: &pv.textScale},
		FullKeyboardAccess:  readOnlyValue[bool]{v: &pv.fullKeyboardAccess},
		ScreenReaderActive:  readOnlyValue[bool]{v: &pv.screenReaderActive},
	}
}

func preparePrefUpdate[T comparable](v *Value[T], d *valueDomain, next T) bool {
	if v.source.app.Load() == nil && d != nil {
		v.source.app.Store(d)
	}
	if !v.source.canWrite() || v.value == next {
		return false
	}
	v.value = next
	return true
}

func (pv *appPrefValues) prepareAll(a *App) uint16 {
	d := a.valueDomain()
	p := a.normalizedStoredPreferences()
	var dirty uint16
	if preparePrefUpdate(&pv.appearance, d, p.Appearance) {
		dirty |= 1 << 0
	}
	if preparePrefUpdate(&pv.accentColor, d, effectiveAccentColor(p)) {
		dirty |= 1 << 1
	}
	if preparePrefUpdate(&pv.reducedMotion, d, a.ReducedMotion()) {
		dirty |= 1 << 2
	}
	if preparePrefUpdate(&pv.reducedTransparency, d, p.ReducedTransparency) {
		dirty |= 1 << 3
	}
	if preparePrefUpdate(&pv.highContrast, d, p.HighContrast) {
		dirty |= 1 << 4
	}
	if preparePrefUpdate(&pv.forcedColors, d, p.ForcedColors) {
		dirty |= 1 << 5
	}
	if preparePrefUpdate(&pv.boldText, d, p.BoldText) {
		dirty |= 1 << 6
	}
	if preparePrefUpdate(&pv.textScale, d, a.effectiveTextScale()) {
		dirty |= 1 << 7
	}
	if preparePrefUpdate(&pv.fullKeyboardAccess, d, a.effectiveFullKeyboardAccess()) {
		dirty |= 1 << 8
	}
	if preparePrefUpdate(&pv.screenReaderActive, d, p.ScreenReaderActive) {
		dirty |= 1 << 9
	}
	return dirty
}

func (pv *appPrefValues) notifyAll(dirty uint16) {
	if dirty == 0 {
		return
	}
	if dirty&(1<<0) != 0 {
		pv.appearance.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<1) != 0 {
		pv.accentColor.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<2) != 0 {
		pv.reducedMotion.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<3) != 0 {
		pv.reducedTransparency.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<4) != 0 {
		pv.highContrast.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<5) != 0 {
		pv.forcedColors.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<6) != 0 {
		pv.boldText.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<7) != 0 {
		pv.textScale.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<8) != 0 {
		pv.fullKeyboardAccess.source.changedWithCause(causeSystemPreferences)
	}
	if dirty&(1<<9) != 0 {
		pv.screenReaderActive.source.changedWithCause(causeSystemPreferences)
	}
}

// normalizedStoredPreferences handles zero-valued &App{} test structs that were
// not constructed through newApp cleanly without needing an extra App flag.
func (a *App) normalizedStoredPreferences() SystemPreferences {
	if a == nil || a.sysPrefs.TextScale <= 0 {
		return defaultSystemPreferences()
	}
	return a.sysPrefs
}

// SystemPreferences returns the latest normalized host system preferences.
// Before App.SetTheme(custom) is called (or after App.SetTheme(nil)), the
// application's default theme automatically follows ThemeForPreferences.
func (a *App) SystemPreferences() SystemPreferences {
	return a.normalizedStoredPreferences()
}

// OnSystemPreferencesChange sets a UI-thread callback invoked when any field
// of App.SystemPreferences changes (nil removes the callback).
func (a *App) OnSystemPreferencesChange(fn func(SystemPreferences)) {
	a.onSysPrefs = fn
}

// PreferenceSources returns read-only reactive sources for system preferences.
func (a *App) PreferenceSources() SystemPreferenceSources {
	return a.ensurePrefValues().sources()
}

func (a *App) markWindowsDirty() {
	a.eachRuntime(func(w *windowRuntime) {
		w.markDirty()
	})
}

func (a *App) invalidateDrawnTitleBars() {
	a.eachRuntime(func(w *windowRuntime) {
		if w.titleBar != nil && (w.titleBar.standardHeight > 0 || len(w.titleBar.drawn[0])+len(w.titleBar.drawn[1]) > 0) {
			w.layoutVersion++
		}
	})
}

func (a *App) watchSystemPreferences() {
	if a.plat == nil {
		return
	}
	a.sysPrefsWatched = true
	if !(a.startupTextScale > 0) {
		a.startupTextScale = readStartupTextScaleFactor(a.plat)
	}
	syncFromPlatform := func(notify bool) {
		p, motion := readPlatformPreferences(a.plat)
		hc := readPlatformHighContrastPalette(a.plat)
		a.applySystemPreferences(p, motion, hc, notify)
	}
	if src, ok := a.plat.(platform.SystemPreferencesSource); ok {
		src.WatchSystemPreferences(func() {
			defer a.leaveUIThread(a.enterUIThread())
			if idleProbeEnabled {
				idleProbeRecordExternal(idleExtSystemPref)
			}
			syncFromPlatform(true)
		})
		syncFromPlatform(false)
		return
	}
	a.plat.WatchAppearance(func() {
		defer a.leaveUIThread(a.enterUIThread())
		if idleProbeEnabled {
			idleProbeRecordExternal(idleExtSystemPref)
		}
		syncFromPlatform(true)
	})
	syncFromPlatform(false)
}

func (a *App) applySystemPreferences(next SystemPreferences, nextMotion platform.MotionMode, nextHC platform.SystemHighContrastColors, notify bool) {
	prevPrefs := a.normalizedStoredPreferences()
	prevMotionMode := a.motionMode()
	prevLayoutScale := a.effectiveLayoutTextScale()
	prevHCColors := a.hcColors
	prevHCRunning := prevPrefs.HighContrast || prevPrefs.ForcedColors

	a.sysPrefs = next
	a.systemMotion = nextMotion
	a.hcColors = nextHC

	pv := a.ensurePrefValues()
	dirty := pv.prepareAll(a)

	themeChanged := false
	if !a.customTheme {
		nextTheme := normalizeTheme(ThemeForPreferences(next))
		if !themesEqual(a.theme, nextTheme) {
			a.theme = nextTheme
			themeChanged = true
		}
	}

	nextMotionMode := a.motionMode()
	if nextMotionMode != prevMotionMode {
		a.handleMotionModeTransition(prevMotionMode, nextMotionMode)
	}

	hcNow := next.HighContrast || next.ForcedColors
	hcTitleBarChanged := hcNow != prevHCRunning || nextHC != prevHCColors
	if hcTitleBarChanged {
		a.invalidateDrawnTitleBars()
	}

	if themeChanged || a.effectiveLayoutTextScale() != prevLayoutScale || hcTitleBarChanged {
		a.markWindowsDirty()
	}

	pv.notifyAll(dirty)

	if notify && next != prevPrefs && a.onSysPrefs != nil {
		a.onSysPrefs(next)
	}
}

// SetReducedMotionOverride forces reduced or full motion within this
// application, overriding the system preference until ClearReducedMotionOverride.
func (a *App) SetReducedMotionOverride(reduced bool) {
	before := a.motionMode()
	if reduced {
		a.motionPref = 1
	} else {
		a.motionPref = -1
	}
	a.motionModeChanged(before)
}

// ClearReducedMotionOverride clears any application motion override and
// resumes following the system preference.
func (a *App) ClearReducedMotionOverride() {
	before := a.motionMode()
	a.motionPref = 0
	a.motionModeChanged(before)
}

// SetFullKeyboardAccessOverride forces whether Tab reaches non-text controls,
// overriding the host platform preference until ClearFullKeyboardAccessOverride.
func (a *App) SetFullKeyboardAccessOverride(enabled bool) {
	if enabled {
		a.fkaPref = 1
	} else {
		a.fkaPref = -1
	}
	a.syncPrefValues()
}

// ClearFullKeyboardAccessOverride clears any application FullKeyboardAccess
// override and resumes following the system preference.
func (a *App) ClearFullKeyboardAccessOverride() {
	a.fkaPref = 0
	a.syncPrefValues()
}

func (a *App) effectiveFullKeyboardAccess() bool {
	if a == nil {
		return true
	}
	switch a.fkaPref {
	case 1:
		return true
	case -1:
		return false
	default:
		return a.normalizedStoredPreferences().FullKeyboardAccess
	}
}

// SetTextScaleRange clamps the effective TextScale applied to text layout and
// Cx.MeasureText (for example SetTextScaleRange(1.0, 1.5), or (1.0, 1.0) to
// lock text scaling at 1.0). Passing min <= 0 && max <= 0 restores [0.5, 4.0].
func (a *App) SetTextScaleRange(min, max float32) {
	prevLayoutScale := a.effectiveLayoutTextScale()
	minBad := min <= 0 || math.IsNaN(float64(min)) || math.IsInf(float64(min), 0)
	maxBad := max <= 0 || math.IsNaN(float64(max)) || math.IsInf(float64(max), 0)
	if minBad && maxBad {
		a.textScaleMin = 0
		a.textScaleMax = 0
	} else {
		lo := minAllowedTextScale
		if !minBad {
			lo = clampPreferenceFloat(min, minAllowedTextScale, maxAllowedTextScale)
		}
		hi := maxAllowedTextScale
		if !maxBad {
			hi = clampPreferenceFloat(max, minAllowedTextScale, maxAllowedTextScale)
		}
		if hi < lo {
			hi = lo
		}
		a.textScaleMin = lo
		a.textScaleMax = hi
	}
	pv := a.ensurePrefValues()
	dirty := pv.prepareAll(a)
	if a.effectiveLayoutTextScale() != prevLayoutScale {
		a.markWindowsDirty()
	}
	pv.notifyAll(dirty)
}

func (a *App) startupTextScaleFactor() float32 {
	if a == nil || !(a.startupTextScale > 0) {
		return defaultTextScale
	}
	return a.startupTextScale
}

func (a *App) effectiveLayoutTextScale() float32 {
	e := a.effectiveTextScale()
	b := a.startupTextScaleFactor()
	if b == 1 {
		return e
	}
	// Divide out frozen startup GNOME Xft.dpi inflation without re-clamping to
	// [min, max] so SetTextScaleRange(1, 1) yields true 1.0x glyphs.
	if s := e / b; s > 0 && !math.IsNaN(float64(s)) && !math.IsInf(float64(s), 0) {
		return s
	}
	return defaultTextScale
}

func (w *windowRuntime) presentedTextScale() float32 {
	if w == nil {
		return defaultTextScale
	}
	if w.presented != nil && w.presented.textScale > 0 {
		return w.presented.textScale
	}
	return w.app.effectiveLayoutTextScale()
}

func (a *App) effectiveTextScale() float32 {
	if a == nil {
		return defaultTextScale
	}
	raw := a.normalizedStoredPreferences().TextScale
	lo, hi := minAllowedTextScale, maxAllowedTextScale
	if a.textScaleMin > 0 {
		lo = a.textScaleMin
	}
	if a.textScaleMax > 0 {
		hi = a.textScaleMax
	}
	if hi < lo {
		hi = lo
	}
	return clampPreferenceFloat(raw, lo, hi)
}

func (a *App) syncPrefValues() {
	pv := a.ensurePrefValues()
	dirty := pv.prepareAll(a)
	pv.notifyAll(dirty)
}

func (a *App) dragThreshold() float32 {
	if a == nil || a.sysPrefs.DragThreshold <= 0 {
		return defaultDragThreshold
	}
	return a.sysPrefs.DragThreshold
}

func (a *App) caretBlinkInterval() time.Duration {
	if a == nil || a.sysPrefs.TextScale <= 0 {
		return defaultCaretBlinkInterval
	}
	return a.sysPrefs.CaretBlinkInterval
}

func (a *App) doubleClickInterval() time.Duration {
	if a == nil {
		return platform.DefaultDoubleClickInterval
	}
	if a.plat != nil {
		if _, hasSource := a.plat.(platform.SystemPreferencesSource); !hasSource || !a.sysPrefsWatched {
			return platform.ClampDoubleClickInterval(a.plat.DoubleClickInterval())
		}
	}
	return platform.ClampDoubleClickInterval(a.sysPrefs.DoubleClickInterval)
}

// SetSystemPreferences simulates a host system preference change in headless
// tests, applies any subscribed updates, and settles pending frames.
func (h *Headless) SetSystemPreferences(p SystemPreferences) {
	h.do(func() {
		norm := normalizeSystemPreferences(p)
		motion := platform.MotionFull
		if norm.ReducedMotion {
			motion = platform.MotionInstant
		}
		h.app.applySystemPreferences(norm, motion, readPlatformHighContrastPalette(h.app.plat), true)
	})
	h.Settle()
}

// Appearance returns the system light/dark preference and subscribes the
// current view, component, or builder to changes.
func (cx *Cx) Appearance() Appearance {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return AppearanceLight
	}
	return cx.w.app.PreferenceSources().Appearance.Get(cx)
}

// AccentColor returns the normalized system accent color and whether one is
// set, subscribing the current reader to changes.
func (cx *Cx) AccentColor() (Color, bool) {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return Color{}, false
	}
	c := cx.w.app.PreferenceSources().AccentColor.Get(cx)
	return c, c.A > 0
}

// ReducedMotion returns the application's effective reduced-motion preference
// and subscribes the current reader to changes.
func (cx *Cx) ReducedMotion() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return false
	}
	return cx.w.app.PreferenceSources().ReducedMotion.Get(cx)
}

// ReducedTransparency returns the system reduced-transparency preference and
// subscribes the current reader to changes.
func (cx *Cx) ReducedTransparency() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return false
	}
	return cx.w.app.PreferenceSources().ReducedTransparency.Get(cx)
}

// HighContrast returns the system high-contrast preference and subscribes the
// current reader to changes.
func (cx *Cx) HighContrast() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return false
	}
	return cx.w.app.PreferenceSources().HighContrast.Get(cx)
}

// ForcedColors returns whether the system forces a restricted color palette
// and subscribes the current reader to changes.
func (cx *Cx) ForcedColors() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return false
	}
	return cx.w.app.PreferenceSources().ForcedColors.Get(cx)
}

// BoldText returns the system bold-text accessibility setting and subscribes
// the current reader to changes.
func (cx *Cx) BoldText() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return false
	}
	return cx.w.app.PreferenceSources().BoldText.Get(cx)
}

// TextScale returns the effective user font scaling factor (respecting
// App.SetTextScaleRange) and subscribes the current reader to changes.
func (cx *Cx) TextScale() float32 {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return defaultTextScale
	}
	return cx.w.app.PreferenceSources().TextScale.Get(cx)
}

// FullKeyboardAccess returns whether Tab reaches all focusable controls and
// subscribes the current reader to changes.
func (cx *Cx) FullKeyboardAccess() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return true
	}
	return cx.w.app.PreferenceSources().FullKeyboardAccess.Get(cx)
}

// ScreenReaderActive returns whether a host screen reader or active assistive
// client is running and subscribes the current reader to changes.
func (cx *Cx) ScreenReaderActive() bool {
	if cx == nil || cx.w == nil || cx.w.app == nil {
		return false
	}
	return cx.w.app.PreferenceSources().ScreenReaderActive.Get(cx)
}
