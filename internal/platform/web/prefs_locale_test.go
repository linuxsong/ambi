package web

import (
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWebPrefsStateBaselineAndSelectiveWatchers(t *testing.T) {
	s := newWebPrefsState()
	base := s.snapshot()
	if base.TextScale != 1.0 || base.CaretBlinkInterval != -1 ||
		base.DoubleClickInterval != platform.DefaultDoubleClickInterval ||
		base.DragThreshold != 4.0 || !base.FullKeyboardAccess || base.HasFullKeyboard {
		t.Fatalf("unexpected safe baseline: %+v", base)
	}

	appearCalls := 0
	prefsCalls := 0
	quitting := false
	s.appearanceWatch = func() { appearCalls++ }
	s.prefsWatch = func() { prefsCalls++ }

	// applyInitial prefers prefsPacket and emits zero spurious notifications.
	initPkt := EncodeSystemPrefs(ControlMessage{
		Dark:                true,
		ReducedMotion:       false,
		HighContrast:        true,
		ForcedColors:        false,
		ReducedTransparency: true,
		TextScale:           1.25,
	})
	s.applyInitial(false, true, initPkt)
	got := s.snapshot()
	if !got.Dark || got.MotionMode != platform.MotionFull || !got.HighContrast || !got.ReducedTransparency || got.TextScale != 1.25 {
		t.Fatalf("applyInitial(prefsPacket) mismatch: %+v", got)
	}
	if appearCalls != 0 || prefsCalls != 0 {
		t.Fatalf("applyInitial fired watchers: appear=%d prefs=%d", appearCalls, prefsCalls)
	}

	// Fallback to legacy booleans when packet is absent/corrupt.
	legacy := newWebPrefsState()
	legacy.applyInitial(true, true, []byte{MsgSystemPrefs, 0xff})
	if !legacy.dark || !legacy.reducedMotion || legacy.textScale != 1.0 {
		t.Fatalf("legacy initial fallback mismatch: %+v", legacy)
	}

	// HighContrast / ForcedColors change fires ONLY WatchSystemPreferences, 0 appearance calls.
	hcMsg := ControlMessage{
		Type:                MsgSystemPrefs,
		Dark:                true,
		ReducedMotion:       false,
		HighContrast:        true,
		ForcedColors:        true,
		ReducedTransparency: true,
		TextScale:           1.25,
	}
	ac, pc := s.applySystemPrefs(hcMsg)
	if ac || !pc {
		t.Fatalf("expected ac=false pc=true, got ac=%t pc=%t", ac, pc)
	}
	s.notify(ac, pc, func() bool { return quitting })
	if appearCalls != 0 || prefsCalls != 1 {
		t.Fatalf("HighContrast/ForcedColors notified wrong watchers: appear=%d prefs=%d", appearCalls, prefsCalls)
	}

	// Duplicate snapshot emits nothing.
	ac, pc = s.applySystemPrefs(hcMsg)
	if ac || pc {
		t.Fatalf("duplicate prefs reported change: ac=%t pc=%t", ac, pc)
	}

	// Re-entrancy: appearanceWatch replacing prefsWatch sees the new callback; Quit suppresses second callback.
	replacementCalls := 0
	s.appearanceWatch = func() {
		appearCalls++
		s.prefsWatch = func() { replacementCalls++ }
	}
	ac, pc = s.applyAppearance(false, true)
	s.notify(ac, pc, func() bool { return quitting })
	if appearCalls != 1 || prefsCalls != 1 || replacementCalls != 1 {
		t.Fatalf("re-read prefsWatch failed: appear=%d prefs=%d repl=%d", appearCalls, prefsCalls, replacementCalls)
	}
	// Duplicate legacy appearance is ignored.
	if ac2, pc2 := s.applyAppearance(false, true); ac2 || pc2 {
		t.Fatalf("duplicate appearance reported change: %t %t", ac2, pc2)
	}

	// Quit during appearanceWatch suppresses prefsWatch.
	s.appearanceWatch = func() {
		appearCalls++
		quitting = true
	}
	ac, pc = s.applyAppearance(true, true)
	s.notify(ac, pc, func() bool { return quitting })
	if replacementCalls != 1 {
		t.Fatalf("prefsWatch ran after Quit: replacementCalls=%d", replacementCalls)
	}

	s.textScale = 0
	if s.snapshot().TextScale != 1.0 {
		t.Fatalf("zero textScale did not fall back to 1.0")
	}
	s.clearWatchers()
	if s.appearanceWatch != nil || s.prefsWatch != nil {
		t.Fatal("clearWatchers left watchers set")
	}
}

func TestWebLocaleStateInitCopyIsolationAndWatchers(t *testing.T) {
	var s webLocaleState
	calls := 0
	s.localeWatch = func() { calls++ }

	pkt := EncodeLocale(webLocaleWire{
		HourCycle:          12,
		FirstWeekday:       1, // Sunday
		GroupingKind:       platform.NumberGroupingPattern,
		GroupingCount:      2,
		GroupingRepeatLast: true,
		GroupingSizes:      [8]uint8{3, 2},
		RegionalFormat:     "en-IN",
		DecimalSep:         ".",
		GroupingSep:        ",",
		Languages:          []string{"en-IN", "en-US"},
	})
	s.applyInitial(pkt)
	if calls != 0 {
		t.Fatalf("applyInitial fired locale watcher: %d", calls)
	}
	s.applyInitial([]byte{MsgLocale, 0}) // invalid ignored

	loc := s.systemLocale()
	loc.Languages[0] = "mutated"
	if !slices.Equal(s.systemLocale().Languages, []string{"en-IN", "en-US"}) {
		t.Fatal("SystemLocale did not isolate Languages copy")
	}
	dp := s.datePreferences()
	if dp.FirstWeekday == nil || *dp.FirstWeekday != time.Sunday || dp.HourCycle != 12 {
		t.Fatalf("unexpected datePrefs: %+v", dp)
	}
	*dp.FirstWeekday = time.Friday
	if *s.datePreferences().FirstWeekday != time.Sunday {
		t.Fatal("DatePreferences did not isolate FirstWeekday pointer")
	}
	np := s.numberPreferences()
	if np.DecimalSeparator != "." || np.GroupingSeparator != "," || np.Grouping.Count != 2 || !np.Grouping.RepeatLast {
		t.Fatalf("unexpected numberPrefs: %+v", np)
	}

	// Identical update does not notify.
	if s.applyLocale(webLocaleWire{
		HourCycle:          12,
		FirstWeekday:       1,
		GroupingKind:       platform.NumberGroupingPattern,
		GroupingCount:      2,
		GroupingRepeatLast: true,
		GroupingSizes:      [8]uint8{3, 2},
		RegionalFormat:     "en-IN",
		DecimalSep:         ".",
		GroupingSep:        ",",
		Languages:          []string{"en-IN", "en-US"},
	}) {
		t.Fatal("identical locale reported change")
	}

	// Changing FirstWeekday from Sunday to nil notifies once.
	changed := s.applyLocale(webLocaleWire{
		HourCycle:      12,
		FirstWeekday:   0,
		RegionalFormat: "en-IN",
		Languages:      []string{"en-IN", "en-US"},
	})
	if !changed {
		t.Fatal("expected weekday nil transition to report change")
	}
	s.notify(changed, func() bool { return false })
	if calls != 1 || s.datePreferences().FirstWeekday != nil {
		t.Fatalf("locale notify failed: calls=%d fw=%v", calls, s.datePreferences().FirstWeekday)
	}
	s.notify(true, func() bool { return true })
	if calls != 1 {
		t.Fatal("locale notify fired while quitting")
	}
	s.clearWatchers()
	if s.localeWatch != nil {
		t.Fatal("clearWatchers left localeWatch set")
	}
}
