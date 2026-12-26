package web

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const defaultWebDragThreshold float32 = 4.0

// webPrefsState holds the single authoritative Web system preferences snapshot
// and its UI-thread watchers (SSOT row 1).
type webPrefsState struct {
	dark                bool
	reducedMotion       bool
	highContrast        bool
	forcedColors        bool
	reducedTransparency bool
	textScale           float32

	appearanceWatch func()
	prefsWatch      func()
}

func newWebPrefsState() webPrefsState {
	return webPrefsState{textScale: 1.0}
}

func (s *webPrefsState) motionMode(forceReduction bool) platform.MotionMode {
	if forceReduction || s.reducedMotion {
		return platform.MotionWithoutMovement
	}
	return platform.MotionFull
}

func (s *webPrefsState) snapshot() platform.SystemPreferencesSnapshot {
	scale := s.textScale
	if scale <= 0 {
		scale = 1.0
	}
	return platform.SystemPreferencesSnapshot{
		Dark:                s.dark,
		MotionMode:          s.motionMode(false),
		ReducedTransparency: s.reducedTransparency,
		HighContrast:        s.highContrast,
		ForcedColors:        s.forcedColors,
		TextScale:           scale,
		DoubleClickInterval: platform.DefaultDoubleClickInterval,
		DragThreshold:       defaultWebDragThreshold,
		CaretBlinkInterval:  -1,
		FullKeyboardAccess:  true,
		HasFullKeyboard:     false,
	}
}

func (s *webPrefsState) applyInitial(dark, reducedMotion bool, packet []byte) {
	if len(packet) > 0 {
		if msg, err := DecodeSystemPrefsPacket(packet); err == nil {
			s.dark = msg.Dark
			s.reducedMotion = msg.ReducedMotion
			s.highContrast = msg.HighContrast
			s.forcedColors = msg.ForcedColors
			s.reducedTransparency = msg.ReducedTransparency
			s.textScale = msg.TextScale
			return
		}
	}
	s.dark = dark
	s.reducedMotion = reducedMotion
	s.textScale = 1.0
}

func (s *webPrefsState) applyAppearance(dark, reducedMotion bool) (appearChanged, prefsChanged bool) {
	if dark == s.dark && reducedMotion == s.reducedMotion {
		return false, false
	}
	s.dark = dark
	s.reducedMotion = reducedMotion
	return true, true
}

func (s *webPrefsState) applySystemPrefs(msg ControlMessage) (appearChanged, prefsChanged bool) {
	appearChanged = msg.Dark != s.dark || msg.ReducedMotion != s.reducedMotion
	prefsChanged = appearChanged ||
		msg.HighContrast != s.highContrast ||
		msg.ForcedColors != s.forcedColors ||
		msg.ReducedTransparency != s.reducedTransparency ||
		msg.TextScale != s.textScale
	if !prefsChanged {
		return false, false
	}
	s.dark = msg.Dark
	s.reducedMotion = msg.ReducedMotion
	s.highContrast = msg.HighContrast
	s.forcedColors = msg.ForcedColors
	s.reducedTransparency = msg.ReducedTransparency
	s.textScale = msg.TextScale
	return appearChanged, prefsChanged
}

// notify invokes appearanceWatch (if dark or reducedMotion changed) and then
// re-reads prefsWatch (if any preference field changed) so re-entrant updates
// or Quit() inside the first callback are honored.
func (s *webPrefsState) notify(appearChanged, prefsChanged bool, isQuitting func() bool) {
	if appearChanged && !isQuitting() && s.appearanceWatch != nil {
		fn := s.appearanceWatch
		fn()
	}
	if prefsChanged && !isQuitting() && s.prefsWatch != nil {
		fn := s.prefsWatch
		fn()
	}
}

func (s *webPrefsState) clearWatchers() {
	s.appearanceWatch = nil
	s.prefsWatch = nil
}

// webLocaleState holds the single authoritative Web locale, date, and number
// formatting snapshot plus its UI-thread watcher (SSOT row 2).
//
// LocaleWatcher listens to window.languagechange and re-samples on focus and
// visibilitychange(visible) with byte-level diffing (zero timers).
type webLocaleState struct {
	languages      []string
	regionalFormat string
	datePrefs      platform.DatePreferences
	numberPrefs    platform.NumberPreferences
	localeWatch    func()
}

func weekdayPtrEqual(a, b *time.Weekday) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func cloneWeekdayPtr(p *time.Weekday) *time.Weekday {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func datePrefsFromWire(w webLocaleWire) platform.DatePreferences {
	var first *time.Weekday
	if w.FirstWeekday >= 1 && w.FirstWeekday <= 7 {
		wd := time.Weekday(w.FirstWeekday - 1)
		first = &wd
	}
	return platform.DatePreferences{
		FirstWeekday: first,
		HourCycle:    w.HourCycle,
	}
}

func numberPrefsFromWire(w webLocaleWire) platform.NumberPreferences {
	return platform.NumberPreferences{
		DecimalSeparator:  w.DecimalSep,
		GroupingSeparator: w.GroupingSep,
		Grouping: platform.NumberGrouping{
			Kind:       w.GroupingKind,
			Sizes:      w.GroupingSizes,
			Count:      w.GroupingCount,
			RepeatLast: w.GroupingRepeatLast,
		},
	}
}

func (s *webLocaleState) systemLocale() platform.LocaleSnapshot {
	return platform.LocaleSnapshot{
		Languages:      platform.CloneStrings(s.languages),
		RegionalFormat: s.regionalFormat,
	}
}

func (s *webLocaleState) datePreferences() platform.DatePreferences {
	return platform.DatePreferences{
		FirstWeekday: cloneWeekdayPtr(s.datePrefs.FirstWeekday),
		HourCycle:    s.datePrefs.HourCycle,
	}
}

func (s *webLocaleState) numberPreferences() platform.NumberPreferences {
	return s.numberPrefs
}

func (s *webLocaleState) applyInitial(packet []byte) {
	if len(packet) == 0 {
		return
	}
	msg, err := DecodeLocalePacket(packet)
	if err != nil || msg.Locale == nil {
		return
	}
	s.applyLocale(*msg.Locale)
}

func (s *webLocaleState) applyLocale(w webLocaleWire) bool {
	nextDate := datePrefsFromWire(w)
	nextNum := numberPrefsFromWire(w)
	changed := !slices.Equal(s.languages, w.Languages) ||
		s.regionalFormat != w.RegionalFormat ||
		s.datePrefs.HourCycle != nextDate.HourCycle ||
		!weekdayPtrEqual(s.datePrefs.FirstWeekday, nextDate.FirstWeekday) ||
		s.numberPrefs != nextNum
	if !changed {
		return false
	}
	s.languages = platform.CloneStrings(w.Languages)
	s.regionalFormat = w.RegionalFormat
	s.datePrefs = nextDate
	s.numberPrefs = nextNum
	return true
}

func (s *webLocaleState) notify(changed bool, isQuitting func() bool) {
	if changed && !isQuitting() && s.localeWatch != nil {
		fn := s.localeWatch
		fn()
	}
}

func (s *webLocaleState) clearWatchers() {
	s.localeWatch = nil
}
