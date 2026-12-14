//go:build darwin && !ios && arm64

package darwin

import (
	"strings"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

var _ platform.LocaleWatcher = (*app)(nil)
var _ platform.LocaleDatePreferences = (*app)(nil)
var _ platform.LocaleNumberPreferences = (*app)(nil)

const (
	cfNumberSInt64Type            = 4
	cfNumberFormatterDecimalStyle = 1
)

var (
	cfPreferencesCopyAppValue                   func(key, app uintptr) uintptr
	cfLocaleCreate                              func(alloc, id uintptr) uintptr
	cfLocaleCopyCurrent                         func() uintptr
	cfLocaleGetValue                            func(locale, key uintptr) uintptr
	cfCalendarCreateWithIdentifier              func(alloc, id uintptr) uintptr
	cfCalendarSetLocale                         func(cal, locale uintptr)
	cfCalendarGetFirstWeekday                   func(uintptr) int64
	cfDateFormatterCreateDateFormatFromTemplate func(allocator uintptr, template objc.ID, options uint64, locale uintptr) objc.ID
	cfNumberFormatterCreate                     func(alloc, locale uintptr, style int64) uintptr
	cfNumberFormatterCopyProperty               func(formatter, key uintptr) uintptr
	cfGetTypeID                                 func(uintptr) uintptr
	cfStringGetTypeID                           func() uintptr
	cfDictionaryGetTypeID                       func() uintptr
	cfDictionaryGetValue                        func(dict, key uintptr) uintptr
	cfNumberGetTypeID                           func() uintptr
	cfNumberGetValue                            func(num uintptr, theType int, val unsafe.Pointer) bool
	cfBooleanGetTypeID                          func() uintptr
	cfBooleanGetValue                           func(uintptr) bool
	cfLocaleRelease                             func(uintptr)

	cfPreferencesCurrentApplication        uintptr
	cfLocaleCalendarIdentifier             uintptr
	cfGregorianCalendar                    uintptr
	cfNumberFormatterDecimalSeparator      uintptr
	cfNumberFormatterGroupingSeparator     uintptr
	cfNumberFormatterUseGroupingSeparator  uintptr
	cfNumberFormatterGroupingSize          uintptr
	cfNumberFormatterSecondaryGroupingSize uintptr
)

func bindDatePreferences(cf uintptr) error {
	purego.RegisterLibFunc(&cfPreferencesCopyAppValue, cf, "CFPreferencesCopyAppValue")
	purego.RegisterLibFunc(&cfLocaleCreate, cf, "CFLocaleCreate")
	purego.RegisterLibFunc(&cfLocaleCopyCurrent, cf, "CFLocaleCopyCurrent")
	purego.RegisterLibFunc(&cfLocaleGetValue, cf, "CFLocaleGetValue")
	purego.RegisterLibFunc(&cfCalendarCreateWithIdentifier, cf, "CFCalendarCreateWithIdentifier")
	purego.RegisterLibFunc(&cfCalendarSetLocale, cf, "CFCalendarSetLocale")
	purego.RegisterLibFunc(&cfCalendarGetFirstWeekday, cf, "CFCalendarGetFirstWeekday")
	purego.RegisterLibFunc(&cfDateFormatterCreateDateFormatFromTemplate, cf, "CFDateFormatterCreateDateFormatFromTemplate")
	purego.RegisterLibFunc(&cfNumberFormatterCreate, cf, "CFNumberFormatterCreate")
	purego.RegisterLibFunc(&cfNumberFormatterCopyProperty, cf, "CFNumberFormatterCopyProperty")
	purego.RegisterLibFunc(&cfGetTypeID, cf, "CFGetTypeID")
	purego.RegisterLibFunc(&cfStringGetTypeID, cf, "CFStringGetTypeID")
	purego.RegisterLibFunc(&cfDictionaryGetTypeID, cf, "CFDictionaryGetTypeID")
	purego.RegisterLibFunc(&cfDictionaryGetValue, cf, "CFDictionaryGetValue")
	purego.RegisterLibFunc(&cfNumberGetTypeID, cf, "CFNumberGetTypeID")
	purego.RegisterLibFunc(&cfNumberGetValue, cf, "CFNumberGetValue")
	purego.RegisterLibFunc(&cfBooleanGetTypeID, cf, "CFBooleanGetTypeID")
	purego.RegisterLibFunc(&cfBooleanGetValue, cf, "CFBooleanGetValue")
	purego.RegisterLibFunc(&cfLocaleRelease, cf, "CFRelease")

	var err error
	if cfPreferencesCurrentApplication, err = loadPointer(cf, "kCFPreferencesCurrentApplication"); err != nil {
		return err
	}
	if cfLocaleCalendarIdentifier, err = loadPointer(cf, "kCFLocaleCalendarIdentifier"); err != nil {
		return err
	}
	if cfGregorianCalendar, err = loadPointer(cf, "kCFGregorianCalendar"); err != nil {
		return err
	}
	if cfNumberFormatterDecimalSeparator, err = loadPointer(cf, "kCFNumberFormatterDecimalSeparator"); err != nil {
		return err
	}
	if cfNumberFormatterGroupingSeparator, err = loadPointer(cf, "kCFNumberFormatterGroupingSeparator"); err != nil {
		return err
	}
	if cfNumberFormatterUseGroupingSeparator, err = loadPointer(cf, "kCFNumberFormatterUseGroupingSeparator"); err != nil {
		return err
	}
	if cfNumberFormatterGroupingSize, err = loadPointer(cf, "kCFNumberFormatterGroupingSize"); err != nil {
		return err
	}
	if cfNumberFormatterSecondaryGroupingSize, err = loadPointer(cf, "kCFNumberFormatterSecondaryGroupingSize"); err != nil {
		return err
	}
	return nil
}

// DatePreferences reads the user's regional date/time preferences from
// AppleLocale and the domain preferences rather than CFLocaleCopyCurrent
// (whose language follows the main bundle's .lproj localizations; ADR-025 §3.3).
func (a *app) DatePreferences() platform.DatePreferences {
	assertMain("DatePreferences")
	return datePreferencesWith(readGlobalPref, cfLocaleCopyCurrent)
}

func readGlobalPref(key string) uintptr {
	if cfPreferencesCopyAppValue == nil || cfPreferencesCurrentApplication == 0 {
		return 0
	}
	return cfPreferencesCopyAppValue(uintptr(nsString(key)), cfPreferencesCurrentApplication)
}

func datePreferencesWith(readPref func(string) uintptr, fallbackLocale func() uintptr) (prefs platform.DatePreferences) {
	withPool(func() {
		var locale uintptr
		if v := readPref("AppleLocale"); v != 0 {
			if cfGetTypeID(v) == cfStringGetTypeID() && goString(objc.ID(v)) != "" {
				locale = cfLocaleCreate(0, v)
			}
			cfLocaleRelease(v)
		}
		if locale == 0 && fallbackLocale != nil {
			locale = fallbackLocale()
		}
		if locale != 0 {
			defer cfLocaleRelease(locale)
		}

		calID := cfGregorianCalendar
		if locale != 0 {
			if id := cfLocaleGetValue(locale, cfLocaleCalendarIdentifier); id != 0 && cfGetTypeID(id) == cfStringGetTypeID() {
				calID = id
			}
		}

		if weekday, ok := firstWeekdayFromPref(readPref, calID); ok {
			prefs.FirstWeekday = new(weekday)
		} else if locale != 0 && calID != 0 {
			if cal := cfCalendarCreateWithIdentifier(0, calID); cal != 0 {
				cfCalendarSetLocale(cal, locale)
				day := cfCalendarGetFirstWeekday(cal)
				cfLocaleRelease(cal)
				if day >= 1 && day <= 7 {
					prefs.FirstWeekday = new(time.Weekday(day - 1)) // CoreFoundation numbers Sunday from 1.
				}
			}
		}

		switch {
		case boolPref(readPref, "AppleICUForce24HourTime"):
			prefs.HourCycle = 24
		case boolPref(readPref, "AppleICUForce12HourTime"):
			prefs.HourCycle = 12
		case locale != 0:
			pattern := cfDateFormatterCreateDateFormatFromTemplate(0, nsString("j"), 0, locale)
			if pattern != 0 {
				prefs.HourCycle = platform.HourCycleFromPattern(goString(pattern))
				cfLocaleRelease(uintptr(pattern))
			}
		}
	})
	return prefs
}

func firstWeekdayFromPref(readPref func(string) uintptr, calID uintptr) (time.Weekday, bool) {
	dict := readPref("AppleFirstWeekday")
	if dict == 0 {
		return 0, false
	}
	defer cfLocaleRelease(dict)
	if cfGetTypeID(dict) != cfDictionaryGetTypeID() {
		return 0, false
	}
	val := uintptr(0)
	if calID != 0 {
		val = cfDictionaryGetValue(dict, calID)
	}
	if val == 0 && cfGregorianCalendar != 0 && calID != cfGregorianCalendar {
		val = cfDictionaryGetValue(dict, cfGregorianCalendar)
	}
	if val == 0 || cfGetTypeID(val) != cfNumberGetTypeID() {
		return 0, false
	}
	var day int64
	if !cfNumberGetValue(val, cfNumberSInt64Type, unsafe.Pointer(&day)) || day < 1 || day > 7 {
		return 0, false
	}
	return time.Weekday(day - 1), true
}

// NumberPreferences reads the user's decimal/grouping separators and grouping
// pattern from AppleLocale (without calling CFLocaleCopyCurrent) and
// overlays global AppleICUNumberSymbols["0"] / ["1"] overrides (ADR-062).
func (a *app) NumberPreferences() platform.NumberPreferences {
	assertMain("NumberPreferences")
	return numberPreferencesWith(readGlobalPref)
}

func numberPreferencesWith(readPref func(string) uintptr) (prefs platform.NumberPreferences) {
	withPool(func() {
		var locale uintptr
		if v := readPref("AppleLocale"); v != 0 {
			if cfGetTypeID(v) == cfStringGetTypeID() {
				if id := goString(objc.ID(v)); id != "" {
					locale = cfLocaleCreate(0, uintptr(nsString(appleLocaleWithLatnNumbers(id))))
				}
			}
			cfLocaleRelease(v)
		}
		if locale != 0 {
			defer cfLocaleRelease(locale)
			if fmt := cfNumberFormatterCreate(0, locale, cfNumberFormatterDecimalStyle); fmt != 0 {
				defer cfLocaleRelease(fmt)
				if s := cfFormatterString(fmt, cfNumberFormatterDecimalSeparator); s != "" {
					prefs.DecimalSeparator = s
				}
				if s := cfFormatterString(fmt, cfNumberFormatterGroupingSeparator); s != "" {
					prefs.GroupingSeparator = s
				}
				if useGrp, ok := cfFormatterBool(fmt, cfNumberFormatterUseGroupingSeparator); ok && !useGrp {
					prefs.Grouping = platform.NumberGrouping{Kind: platform.NumberGroupingDisabled}
				} else if g1, ok1 := cfFormatterInt64(fmt, cfNumberFormatterGroupingSize); ok1 && g1 > 0 && g1 <= 255 {
					prefs.Grouping = platform.NumberGrouping{
						Kind:       platform.NumberGroupingPattern,
						Sizes:      [8]uint8{uint8(g1)},
						Count:      1,
						RepeatLast: true,
					}
					if g2, ok2 := cfFormatterInt64(fmt, cfNumberFormatterSecondaryGroupingSize); ok2 && g2 > 0 && g2 <= 255 && g2 != g1 {
						prefs.Grouping.Sizes[1] = uint8(g2)
						prefs.Grouping.Count = 2
					}
				}
			}
		}

		if dict := readPref("AppleICUNumberSymbols"); dict != 0 {
			if cfGetTypeID(dict) == cfDictionaryGetTypeID() {
				if s, ok := cfDictString(dict, "0"); ok && s != "" {
					prefs.DecimalSeparator = s
				}
				if s, ok := cfDictString(dict, "1"); ok && s != "" {
					prefs.GroupingSeparator = s
				}
			}
			cfLocaleRelease(dict)
		}
	})
	return prefs
}

func appleLocaleWithLatnNumbers(id string) string {
	base, kw, hasAt := strings.Cut(id, "@")
	if !hasAt || kw == "" {
		return base + "@numbers=latn"
	}
	var kept []string
	for _, part := range strings.Split(kw, ";") {
		if part == "" || strings.HasPrefix(part, "numbers=") {
			continue
		}
		kept = append(kept, part)
	}
	kept = append(kept, "numbers=latn")
	return base + "@" + strings.Join(kept, ";")
}

func cfFormatterString(fmt, key uintptr) string {
	if key == 0 {
		return ""
	}
	v := cfNumberFormatterCopyProperty(fmt, key)
	if v == 0 {
		return ""
	}
	defer cfLocaleRelease(v)
	if cfGetTypeID(v) != cfStringGetTypeID() {
		return ""
	}
	return goString(objc.ID(v))
}

func cfFormatterBool(fmt, key uintptr) (bool, bool) {
	if key == 0 {
		return false, false
	}
	v := cfNumberFormatterCopyProperty(fmt, key)
	if v == 0 {
		return false, false
	}
	defer cfLocaleRelease(v)
	switch cfGetTypeID(v) {
	case cfBooleanGetTypeID():
		return cfBooleanGetValue(v), true
	case cfNumberGetTypeID():
		var n int64
		if cfNumberGetValue(v, cfNumberSInt64Type, unsafe.Pointer(&n)) {
			return n != 0, true
		}
	}
	return false, false
}

func cfFormatterInt64(fmt, key uintptr) (int64, bool) {
	if key == 0 {
		return 0, false
	}
	v := cfNumberFormatterCopyProperty(fmt, key)
	if v == 0 {
		return 0, false
	}
	defer cfLocaleRelease(v)
	if cfGetTypeID(v) != cfNumberGetTypeID() {
		return 0, false
	}
	var n int64
	if !cfNumberGetValue(v, cfNumberSInt64Type, unsafe.Pointer(&n)) {
		return 0, false
	}
	return n, true
}

func cfDictString(dict uintptr, key string) (string, bool) {
	val := cfDictionaryGetValue(dict, uintptr(nsString(key)))
	if val == 0 || cfGetTypeID(val) != cfStringGetTypeID() {
		return "", false
	}
	return goString(objc.ID(val)), true
}

func boolPref(readPref func(string) uintptr, key string) bool {
	v := readPref(key)
	if v == 0 {
		return false
	}
	defer cfLocaleRelease(v)
	switch cfGetTypeID(v) {
	case cfBooleanGetTypeID():
		return cfBooleanGetValue(v)
	case cfNumberGetTypeID():
		var n int64
		return cfNumberGetValue(v, cfNumberSInt64Type, unsafe.Pointer(&n)) && n != 0
	}
	return false
}

// WatchLocale implements platform.LocaleWatcher with
// NSCurrentLocaleDidChangeNotification, which Foundation posts when the
// user's region or formats change. The observer is the application
// delegate. Foundation may post from any thread, so the function runs from
// the posted queue.
func (a *app) WatchLocale(changed func()) {
	assertMain("WatchLocale")
	a.localeChanged = changed
	if a.observingLocale {
		return
	}
	a.observingLocale = true
	withPool(func() {
		center := send(class("NSNotificationCenter"), "defaultCenter")
		send(center, "addObserver:selector:name:object:", a.delegate, sel("currentLocaleDidChange:"), nsCurrentLocaleDidChange, objc.ID(0))
	})
}

func (a *app) reportLocaleChange() {
	if fn := a.localeChanged; fn != nil {
		fn()
	}
}
