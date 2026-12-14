//go:build darwin && !ios && arm64

package darwin

import (
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// TestGUIWatchLocale posts NSCurrentLocaleDidChangeNotification, as
// Foundation does after a region change, from the main thread and from
// another thread; both reach the function on the main thread. Changing the
// user's region is left to the manual retest.
func TestGUIWatchLocale(t *testing.T) {
	requireGUI(t)
	var calls atomic.Int32
	onMain(t, func() {
		gui.WatchLocale(func() {
			if !isMainThread() {
				panic("locale change reported off the main thread")
			}
			calls.Add(1)
		})
		gui.WatchLocale(func() { // only the last function is called
			if !isMainThread() {
				panic("locale change reported off the main thread")
			}
			calls.Add(1)
		})
	})
	defer onMain(t, func() { gui.WatchLocale(nil) })
	post := func() {
		withPool(func() {
			center := send(class("NSNotificationCenter"), "defaultCenter")
			send(center, "postNotificationName:object:", nsCurrentLocaleDidChange, objc.ID(0))
		})
	}
	onMain(t, post)
	waitFor(t, "change posted on the main thread", 5*time.Second, func() bool { return calls.Load() >= 1 })
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // the autorelease pool stays on one thread
		defer runtime.UnlockOSThread()
		post()
	}()
	<-done
	waitFor(t, "change posted on another thread", 5*time.Second, func() bool { return calls.Load() >= 2 })
	onMain(t, func() {}) // drain
	if n := calls.Load(); n != 2 {
		t.Errorf("%d calls, want 2", n)
	}
}

// TestDatePreferencesFromAppleLocaleAndPrefs verifies CoreFoundation regional
// date preference resolution in an unpackaged (no-.lproj) binary: AppleLocale
// drives CFLocaleCreate and calendar construction without calling
// CFLocaleCopyCurrent, and system override keys control weekday and hour cycle.
func TestDatePreferencesFromAppleLocaleAndPrefs(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	cf, err := purego.Dlopen(pathCF, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var cfRetain func(uintptr) uintptr
	purego.RegisterLibFunc(&cfRetain, cf, "CFRetain")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	withPool(func() {
		makeDict := func(entries map[string]int64) objc.ID {
			dict := send(class("NSMutableDictionary"), "dictionaryWithCapacity:", uint64(len(entries)))
			for k, v := range entries {
				num := send(class("NSNumber"), "numberWithLongLong:", v)
				send(dict, "setObject:forKey:", num, nsString(k))
			}
			return dict
		}
		boolObj := func(v bool) objc.ID {
			return send(class("NSNumber"), "numberWithBool:", v)
		}
		runCase := func(name string, prefs map[string]objc.ID, fallbackID string, wantWeekday *time.Weekday, wantHour uint8) {
			t.Helper()
			fallbackCalled := false
			got := datePreferencesWith(
				func(key string) uintptr {
					v, ok := prefs[key]
					if !ok || v == 0 {
						return 0
					}
					return cfRetain(uintptr(v))
				},
				func() uintptr {
					fallbackCalled = true
					if fallbackID == "" {
						return 0
					}
					return cfLocaleCreate(0, uintptr(nsString(fallbackID)))
				},
			)
			if _, hasAppleLocale := prefs["AppleLocale"]; hasAppleLocale && fallbackCalled {
				t.Errorf("%s: fallback CFLocaleCopyCurrent called despite AppleLocale being present", name)
			}
			if (got.FirstWeekday == nil) != (wantWeekday == nil) ||
				(wantWeekday != nil && *got.FirstWeekday != *wantWeekday) {
				t.Errorf("%s: FirstWeekday = %v, want %v", name, got.FirstWeekday, wantWeekday)
			}
			if got.HourCycle != wantHour {
				t.Errorf("%s: HourCycle = %d, want %d", name, got.HourCycle, wantHour)
			}
		}

		sun := time.Sunday
		mon := time.Monday
		tue := time.Tuesday
		fri := time.Friday

		// AppleLocale sets defaults even if CFLocaleCopyCurrent would return en_US.
		runCase("zh_CN defaults", map[string]objc.ID{"AppleLocale": nsString("zh_CN")}, "en_US", &sun, 24)
		runCase("de_DE defaults", map[string]objc.ID{"AppleLocale": nsString("de_DE")}, "en_US", &mon, 24)
		runCase("en_US defaults", map[string]objc.ID{"AppleLocale": nsString("en_US")}, "de_DE", &sun, 12)
		runCase("keywords override", map[string]objc.ID{"AppleLocale": nsString("en_US@fw=mon;hours=h23")}, "en_US", &mon, 24)

		// AppleFirstWeekday dictionary and Force24/Force12 preference keys override region defaults.
		runCase("force weekday and 24h on en_US", map[string]objc.ID{
			"AppleLocale":             nsString("en_US"),
			"AppleFirstWeekday":       makeDict(map[string]int64{"gregorian": 6}),
			"AppleICUForce24HourTime": boolObj(true),
		}, "", &fri, 24)
		runCase("force 12h and calendar-specific weekday", map[string]objc.ID{
			"AppleLocale":             nsString("zh-Hans_CN@calendar=chinese"),
			"AppleFirstWeekday":       makeDict(map[string]int64{"chinese": 3, "gregorian": 2}),
			"AppleICUForce12HourTime": boolObj(true),
		}, "", &tue, 12)
		runCase("explicit false force flags keep locale defaults", map[string]objc.ID{
			"AppleLocale":             nsString("de_DE"),
			"AppleICUForce24HourTime": boolObj(false),
			"AppleICUForce12HourTime": boolObj(false),
		}, "", &mon, 24)
		runCase("missing AppleLocale falls back", map[string]objc.ID{}, "de_DE", &mon, 24)

		// Real system read in the unpackaged no-.lproj test binary matches AppleLocale.
		realPrefs := datePreferencesWith(readGlobalPref, nil)
		if out, err := exec.Command("defaults", "read", "-g", "AppleLocale").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
			if realPrefs.FirstWeekday == nil || realPrefs.HourCycle == 0 {
				t.Errorf("real global DatePreferences missing values: %+v", realPrefs)
			}
		}
		_ = unsafe.Sizeof(realPrefs)
	})
}

func TestGUIDatePreferencesNoLproj(t *testing.T) {
	requireGUI(t)
	var prefs platform.DatePreferences
	onMain(t, func() {
		prefs = gui.DatePreferences()
	})
	if prefs.FirstWeekday != nil && (*prefs.FirstWeekday < time.Sunday || *prefs.FirstWeekday > time.Saturday) {
		t.Errorf("invalid FirstWeekday: %v", *prefs.FirstWeekday)
	}
	if prefs.HourCycle != 0 && prefs.HourCycle != 12 && prefs.HourCycle != 24 {
		t.Errorf("invalid HourCycle: %d", prefs.HourCycle)
	}
}

func TestNumberPreferencesFromAppleLocaleAndPrefs(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatal(err)
	}
	cf, err := purego.Dlopen(pathCF, purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	var cfRetain func(uintptr) uintptr
	purego.RegisterLibFunc(&cfRetain, cf, "CFRetain")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	withPool(func() {
		makeStringDict := func(entries map[string]string) objc.ID {
			dict := send(class("NSMutableDictionary"), "dictionaryWithCapacity:", uint64(len(entries)))
			for k, v := range entries {
				send(dict, "setObject:forKey:", nsString(v), nsString(k))
			}
			return dict
		}

		p3 := platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Sizes: [8]uint8{3}, Count: 1, RepeatLast: true}
		p32 := platform.NumberGrouping{Kind: platform.NumberGroupingPattern, Sizes: [8]uint8{3, 2}, Count: 2, RepeatLast: true}

		for _, tc := range []struct {
			name         string
			prefs        map[string]objc.ID
			want         platform.NumberPreferences
			altGroupSeps []string
		}{
			{
				name:  "en_US",
				prefs: map[string]objc.ID{"AppleLocale": nsString("en_US")},
				want:  platform.NumberPreferences{DecimalSeparator: ".", GroupingSeparator: ",", Grouping: p3},
			},
			{
				name:  "de_DE",
				prefs: map[string]objc.ID{"AppleLocale": nsString("de_DE")},
				want:  platform.NumberPreferences{DecimalSeparator: ",", GroupingSeparator: ".", Grouping: p3},
			},
			{
				name:  "de_CH",
				prefs: map[string]objc.ID{"AppleLocale": nsString("de_CH")},
				// CLDR/ICU on macOS 15 reports U+2019 (’) for de_CH while newer
				// macOS CLDR updates report ASCII apostrophe (').
				want:         platform.NumberPreferences{DecimalSeparator: ".", GroupingSeparator: "'", Grouping: p3},
				altGroupSeps: []string{"\u2019"},
			},
			{
				name:  "fr_FR",
				prefs: map[string]objc.ID{"AppleLocale": nsString("fr_FR")},
				want:  platform.NumberPreferences{DecimalSeparator: ",", GroupingSeparator: "\u202f", Grouping: p3},
			},
			{
				name:  "hi_IN",
				prefs: map[string]objc.ID{"AppleLocale": nsString("hi_IN")},
				want:  platform.NumberPreferences{DecimalSeparator: ".", GroupingSeparator: ",", Grouping: p32},
			},
			{
				name:  "ar_EG forces latn",
				prefs: map[string]objc.ID{"AppleLocale": nsString("ar_EG@calendar=islamic;numbers=arab")},
				want:  platform.NumberPreferences{DecimalSeparator: ".", GroupingSeparator: ",", Grouping: p3},
			},
			{
				name: "AppleICUNumberSymbols overrides both",
				prefs: map[string]objc.ID{
					"AppleLocale":           nsString("en_US"),
					"AppleICUNumberSymbols": makeStringDict(map[string]string{"0": ",", "1": " "}),
				},
				want: platform.NumberPreferences{DecimalSeparator: ",", GroupingSeparator: " ", Grouping: p3},
			},
			{
				name: "AppleICUNumberSymbols partial decimal only",
				prefs: map[string]objc.ID{
					"AppleLocale":           nsString("de_DE"),
					"AppleICUNumberSymbols": makeStringDict(map[string]string{"0": ";"}),
				},
				want: platform.NumberPreferences{DecimalSeparator: ";", GroupingSeparator: ".", Grouping: p3},
			},
			{
				name: "missing AppleLocale never falls back to CFLocaleCopyCurrent",
				prefs: map[string]objc.ID{
					"AppleICUNumberSymbols": makeStringDict(map[string]string{"1": "\u00a0"}),
				},
				want: platform.NumberPreferences{GroupingSeparator: "\u00a0"},
			},
		} {
			got := numberPreferencesWith(func(key string) uintptr {
				v, ok := tc.prefs[key]
				if !ok || v == 0 {
					return 0
				}
				return cfRetain(uintptr(v))
			})
			matched := got == tc.want
			if !matched && len(tc.altGroupSeps) > 0 {
				for _, alt := range tc.altGroupSeps {
					cand := tc.want
					cand.GroupingSeparator = alt
					if got == cand {
						matched = true
						break
					}
				}
			}
			if !matched {
				t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
			}
		}

		// Real global read must not crash and returns valid non-empty separators when AppleLocale is set.
		realPrefs := numberPreferencesWith(readGlobalPref)
		if out, err := exec.Command("defaults", "read", "-g", "AppleLocale").Output(); err == nil && strings.TrimSpace(string(out)) != "" {
			if realPrefs.DecimalSeparator == "" || realPrefs.GroupingSeparator == "" {
				t.Errorf("real global NumberPreferences missing separators: %+v", realPrefs)
			}
		}
	})
}
