package calendar

import (
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestSegmentEngineEraseBelowLowerBoundDoesNotWriteDraft(t *testing.T) {
	t.Parallel()

	mode := segmentAppliedMode{twelve: true, amText: "AM", pmText: "PM"}
	adapter := segmentAdapter{
		fromISO: func(string, segmentAppliedMode) segmentDraft { return segmentDraft{} },
		partBounds: func(cldr.DateField, segmentAppliedMode) (lo, hi, digits int) {
			return 1, 12, 2
		},
		evaluate: func(_ segmentConfig, _ segmentFieldState, exposeIncomplete bool) evaluation {
			reason := invalidNone
			if exposeIncomplete {
				reason = invalidIncomplete
			}
			return evaluation{outcome: outcomeIncomplete, invalidReason: reason}
		},
	}
	cfg := segmentConfig{
		dates:  cldr.DateLocale("en-US"),
		tokens: dateformat.ParseSegmentPattern("hh:mm"),
		mode:   mode,
	}
	eng := newSegmentEngine(adapter, cfg)
	eng.state.Set(segmentFieldState{
		activeBuf:   activeBuffer{part: cldr.Hour, text: "00"},
		appliedMode: mode,
	})

	eng.erase(nil, cfg, cldr.Hour, false)
	got := eng.state.Peek()
	if got.draft[cldr.Hour].set {
		t.Fatalf("erase leaving '0' below lo=1 wrote draft=%+v, want unset", got.draft[cldr.Hour])
	}
	if got.activeBuf != (activeBuffer{part: cldr.Hour, text: "0"}) {
		t.Fatalf("erase leaving '0' activeBuf = %+v, want {Hour 0}", got.activeBuf)
	}
}

func TestSegmentDisplayTextAllZeroYearEcho(t *testing.T) {
	t.Parallel()

	dates := cldr.DateLocale("en-US")
	yearTok := dateformat.SegmentToken{Part: cldr.Year, Width: 4}
	state := segmentFieldState{
		activeBuf: activeBuffer{part: cldr.Year, text: "0000"},
	}
	if got := segmentDisplayText(dates, yearTok, state, 1, 4); got != "0000" {
		t.Fatalf("segmentDisplayText(0000 year) = %q, want 0000", got)
	}
	// 24h Hour "0" (lo=0, set=true) formats canonically as "00" so visual/AX/root agree.
	hour24Tok := dateformat.SegmentToken{Part: cldr.Hour, Width: 2}
	h24State := segmentFieldState{
		draft:     segmentDraft{cldr.Hour: {number: 0, set: true}},
		activeBuf: activeBuffer{part: cldr.Hour, text: "0"},
	}
	if got := segmentDisplayText(dates, hour24Tok, h24State, 0, 2); got != "00" {
		t.Fatalf("segmentDisplayText(24h hour 0) = %q, want 00", got)
	}
	// 12h Hour leading-zero fallback copy (lo=1, digits=2, set=true) echoes unresolved "0".
	hour12Tok := dateformat.SegmentToken{Part: cldr.Hour, Width: 1}
	h12State := segmentFieldState{
		draft:     segmentDraft{cldr.Hour: {number: 5, set: true}},
		activeBuf: activeBuffer{part: cldr.Hour, text: "0"},
	}
	if got := segmentDisplayText(dates, hour12Tok, h12State, 1, 2); got != "0" {
		t.Fatalf("segmentDisplayText(12h leading-zero fallback) = %q, want 0", got)
	}
	if lo, hi, digits := timePartBounds(cldr.Year, segmentAppliedMode{}); lo != 0 || hi != 0 || digits != 0 {
		t.Fatalf("timePartBounds(Year) = (%d,%d,%d), want (0,0,0)", lo, hi, digits)
	}
}

func TestSegmentEngineSameValuePasteAndSetPartClearEnterRepeat(t *testing.T) {
	t.Parallel()

	dates := cldr.DateLocale("en-US")
	mode := segmentAppliedMode{twelve: false}
	cfg := segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(cldr.Time24)),
		mode:     mode,
		external: "01:30:00",
	}
	beforeEdits := 0
	eng := newSegmentEngine(segmentAdapter{
		fromISO:    timeFromISO,
		parsePaste: parsePasteTime,
		partBounds: timePartBounds,
		evaluate: func(_ segmentConfig, _ segmentFieldState, _ bool) evaluation {
			return evaluation{outcome: outcomeValid, canonicalWire: "01:30:00"}
		},
		onBeforeAcceptEdit: func(*core.Cx) { beforeEdits++ },
	}, cfg)

	dummyCx := &core.Cx{}
	enterKey := core.KeyEvent{Key: core.KeyEnter}.Keystroke()
	// Direct same-value paste (bypassing keyDown) must clear enterRepeat and invoke onBeforeAcceptEdit
	// before next==cur early return.
	eng.enterRepeat = enterRepeatState{key: enterKey, consumed: true, valid: true}
	if !eng.paste(dummyCx, cfg, "01:30") {
		t.Fatal("same-value paste returned false")
	}
	if eng.enterRepeat.valid {
		t.Fatal("same-value paste did not invalidate enterRepeat before next==cur early return")
	}
	if beforeEdits != 1 {
		t.Fatalf("same-value paste onBeforeAcceptEdit count = %d, want 1", beforeEdits)
	}

	// Direct same-value setPart (bypassing keyDown) must also clear enterRepeat and invoke onBeforeAcceptEdit
	// before next==cur early return.
	eng.enterRepeat = enterRepeatState{key: enterKey, consumed: true, valid: true}
	if !eng.setPart(dummyCx, cfg, cldr.Hour, 1) {
		t.Fatal("same-value setPart returned false")
	}
	if eng.enterRepeat.valid {
		t.Fatal("same-value setPart did not invalidate enterRepeat before next==cur early return")
	}
	if beforeEdits != 2 {
		t.Fatalf("same-value setPart onBeforeAcceptEdit count = %d, want 2", beforeEdits)
	}
}

// cldrUniqueDayPeriodLocales lists one representative tag per unique (AM, PM)
// pair across all 891 locales in internal/cldr/date_locale_gen.go (57 groups).
var cldrUniqueDayPeriodLocales = []string{
	"af", "ak", "am", "ar", "as", "az", "bg", "bs", "chr", "cs", "cv", "dsb",
	"el", "en-ca", "fa", "fi", "fr-cm", "ga", "gd", "ha", "hsb", "hu", "ig",
	"is", "ja", "kk-af", "ko", "ky", "lo", "lt", "lv", "mk", "mn", "ms", "my",
	"ne", "nn", "pcm", "ps", "sd", "si", "so", "sq", "sr-ba", "sr-latn-ba",
	"sv", "sv-fi", "tk", "tr", "uk", "uz", "vi", "yo", "yo-bj", "yue", "yue-cn",
	"yue-hant-cn",
}

func TestSegmentEngineAll57CLDRDayPeriodPairs(t *testing.T) {
	t.Parallel()

	seen := make(map[[2]string]struct{}, len(cldrUniqueDayPeriodLocales))
	for _, tag := range cldrUniqueDayPeriodLocales {
		dates := cldr.DateLocale(tag)
		amWord := dates.DayPeriod(false)
		pmWord := dates.DayPeriod(true)
		pair := [2]string{amWord, pmWord}
		if _, dup := seen[pair]; dup {
			t.Fatalf("duplicate CLDR pair for %s: %q", tag, pair)
		}
		seen[pair] = struct{}{}

		for _, stripped := range []bool{false, true} {
			for side, word := range []string{amWord, pmWord} {
				wantPick := side + 1
				oppositePick := 2 - side
				inputWord := word
				if stripped {
					inputWord = stripPeriodPunctSpace(word)
				}
				var picks []int
				mode := segmentAppliedMode{twelve: true, amText: amWord, pmText: pmWord}
				adapter := segmentAdapter{
					fromISO: func(string, segmentAppliedMode) segmentDraft { return segmentDraft{} },
					partBounds: func(cldr.DateField, segmentAppliedMode) (lo, hi, digits int) {
						return 1, 2, 1
					},
					evaluate: func(_ segmentConfig, state segmentFieldState, _ bool) evaluation {
						if p := state.draft[cldr.Period]; p.set {
							picks = append(picks, p.number)
						}
						return evaluation{outcome: outcomeIncomplete}
					},
				}
				cfg := segmentConfig{
					dates:  dates,
					tokens: dateformat.ParseSegmentPattern(dates.Pattern(cldr.Time12)),
					mode:   mode,
				}
				eng := newSegmentEngine(adapter, cfg)
				for _, r := range inputWord {
					eng.typeText(nil, cfg, cldr.Period, string(r))
				}
				eng.handleEnter(nil, cfg, core.KeyEvent{Key: core.KeyEnter})
				got := eng.state.Peek().draft[cldr.Period]
				if !got.set || got.number != wantPick {
					t.Fatalf("locale=%s stripped=%v input=%q got=%+v want=%d (am=%q pm=%q)",
						tag, stripped, inputWord, got, wantPick, amWord, pmWord)
				}
				for _, p := range picks {
					if p == oppositePick {
						t.Fatalf("locale=%s stripped=%v input=%q transiently picked opposite side %d (picks=%v, am=%q pm=%q)",
							tag, stripped, inputWord, oppositePick, picks, amWord, pmWord)
					}
				}
			}
		}
	}
	if len(seen) != 57 {
		t.Fatalf("tested %d unique CLDR (AM, PM) pairs, want 57", len(seen))
	}
}

func TestSegmentEngineStructAndAllocBudget(t *testing.T) {
	t.Logf("struct sizes: segmentValue=%d activeBuffer=%d segmentAppliedMode=%d segmentFieldState=%d segmentEngine=%d",
		unsafe.Sizeof(segmentValue{}),
		unsafe.Sizeof(activeBuffer{}),
		unsafe.Sizeof(segmentAppliedMode{}),
		unsafe.Sizeof(segmentFieldState{}),
		unsafe.Sizeof(segmentEngine{}),
	)

	forbidden := []string{
		"synced", "hasSynced", "baseState", "rev", "typed", "typing", "edit",
		"settledDraftRev", "cachedDay",
	}
	for _, st := range []reflect.Type{
		reflect.TypeFor[segmentEngine](),
		reflect.TypeFor[segmentFieldState](),
		reflect.TypeFor[segmentValue](),
	} {
		for field := range st.Fields() {
			for _, bad := range forbidden {
				if strings.EqualFold(field.Name, bad) {
					t.Fatalf("%s contains forbidden field %s", st.Name(), field.Name)
				}
			}
		}
	}

	dates := cldr.DateLocale("en-US")
	mode := segmentAppliedMode{twelve: true, amText: dates.DayPeriod(false), pmText: dates.DayPeriod(true)}
	cfg := segmentConfig{
		dates:    dates,
		tokens:   dateformat.ParseSegmentPattern(dates.Pattern(cldr.Time12)),
		mode:     mode,
		external: "14:30:00",
	}
	eng := newSegmentEngine(segmentAdapter{
		fromISO:    timeFromISO,
		partBounds: timePartBounds,
		evaluate:   func(segmentConfig, segmentFieldState, bool) evaluation { return evaluation{outcome: outcomeValid} },
	}, cfg)
	state := eng.state.Peek()

	if allocs := testing.AllocsPerRun(100, func() {
		if eng.isPending(state, cfg) {
			panic("clean state reported pending")
		}
	}); allocs != 0 {
		t.Fatalf("isPending allocations = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		s := inspectVisibleDraft(cfg, state, timePartBounds)
		if s.setCount != 3 || s.needed != 3 || s.anyUnresolved {
			panic("unexpected visible draft summary")
		}
	}); allocs != 0 {
		t.Fatalf("inspectVisibleDraft allocations = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		reconciled := eng.reconcileConfig(state, cfg)
		if reconciled != state {
			panic("unchanged reconcileConfig mutated state")
		}
	}); allocs != 0 {
		t.Fatalf("reconcileConfig fast-path allocations = %v, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(100, func() {
		var buf [8]byte
		_ = dateformat.AppendNumber(buf[:0], 2026, 4)
	}); allocs != 0 {
		t.Fatalf("AppendNumber allocations = %v, want 0", allocs)
	}
}

func TestSegmentEnginePeriodLocaleAndEnterRepeat(t *testing.T) {
	t.Parallel()

	ak := cldr.DateLocale("ak")
	ja := cldr.DateLocale("ja-JP")
	en := cldr.DateLocale("en-US")

	// Exact match resolves immediately; legal prefix stays in raw; untranslatable clears.
	exactState := segmentFieldState{
		activeBuf: activeBuffer{part: cldr.Period, text: "am"},
	}
	if got := reconcilePeriodLocale(exactState, en); !got.draft[cldr.Period].set || got.draft[cldr.Period].number != 1 || got.activeBuf.text != "" {
		t.Fatalf("exact locale match got %+v, want AM set with empty activeBuf", got)
	}

	prefixState := segmentFieldState{
		activeBuf: activeBuffer{part: cldr.Period, text: "a"},
	}
	if got := reconcilePeriodLocale(prefixState, ak); got.draft[cldr.Period].set || got.draft[cldr.Period].raw != "a" || got.activeBuf.text != "" {
		t.Fatalf("prefix locale match got %+v, want raw='a'", got)
	}

	dropState := segmentFieldState{
		draft: segmentDraft{cldr.Period: {raw: "午"}},
	}
	if got := reconcilePeriodLocale(dropState, en); got.draft[cldr.Period] != (segmentValue{}) {
		t.Fatalf("untranslatable locale drop got %+v, want empty Period", got.draft[cldr.Period])
	}

	// Selected period keeps value and drops stale continuation buffer on locale change.
	selectedState := segmentFieldState{
		draft:     segmentDraft{cldr.Period: {number: 2, set: true}},
		activeBuf: activeBuffer{part: cldr.Period, text: "pm"},
	}
	if got := reconcilePeriodLocale(selectedState, ja); !got.draft[cldr.Period].set || got.draft[cldr.Period].number != 2 || got.activeBuf.text != "" {
		t.Fatalf("selected period locale switch got %+v, want PM with cleared activeBuf", got)
	}

	// Enter repeat cursor stays valid for identical keystroke and clears on invalidation.
	cfg := segmentConfig{
		dates:  en,
		tokens: dateformat.ParseSegmentPattern(en.Pattern(cldr.Time24)),
	}
	eng := newSegmentEngine(segmentAdapter{
		fromISO:    timeFromISO,
		partBounds: timePartBounds,
		evaluate: func(_ segmentConfig, _ segmentFieldState, exposeIncomplete bool) evaluation {
			reason := invalidNone
			if exposeIncomplete {
				reason = invalidIncomplete
			}
			return evaluation{outcome: outcomeIncomplete, invalidReason: reason}
		},
	}, cfg)
	eng.typeText(nil, cfg, cldr.Hour, "1")
	enterEv := core.KeyEvent{Key: core.KeyEnter}
	if !eng.handleEnter(nil, cfg, enterEv) {
		t.Fatal("plain Enter on dirty draft must consume")
	}
	repeatEv := core.KeyEvent{Key: core.KeyEnter, Repeat: true}
	if !eng.handleEnter(nil, cfg, repeatEv) {
		t.Fatal("Enter repeat with identical keystroke must preserve consumed=true")
	}
	eng.invalidateEnterRepeat()
	if eng.handleEnter(nil, cfg, repeatEv) {
		t.Fatal("Enter repeat after invalidation must not reuse stale consumed=true")
	}

	// Verify leaveSegmentToButton flushes unresolved input without evaluating, and
	// settlePopupOpen exposes Incomplete while formatting visible draft consistently.
	evalCalls := 0
	btnEng := newSegmentEngine(segmentAdapter{
		fromISO:    timeFromISO,
		partBounds: timePartBounds,
		evaluate: func(_ segmentConfig, _ segmentFieldState, exposeIncomplete bool) evaluation {
			evalCalls++
			reason := invalidNone
			if exposeIncomplete {
				reason = invalidIncomplete
			}
			return evaluation{outcome: outcomeIncomplete, invalidReason: reason}
		},
	}, cfg)
	btnEng.typeText(nil, cfg, cldr.Hour, "1")
	btnEng.leaveSegmentToButton(cfg)
	if evalCalls != 0 {
		t.Fatalf("leaveSegmentToButton evaluated %d times, want 0", evalCalls)
	}
	if display := formatSegmentDisplayDraft(en, cfg.tokens, btnEng.state.Peek(), timePartBounds); display == "" {
		t.Fatal("formatSegmentDisplayDraft returned empty string for partial time draft")
	}
	btnEng.settlePopupOpen(nil, cfg)
	if evalCalls != 1 || btnEng.state.Peek().invalidReason != invalidIncomplete {
		t.Fatalf("settlePopupOpen evalCalls=%d reason=%v, want 1 and invalidIncomplete", evalCalls, btnEng.state.Peek().invalidReason)
	}
}

func TestSegmentEngineReentrantSaveAndEnterRepeat(t *testing.T) {
	t.Parallel()

	en := cldr.DateLocale("en-US")
	cfg := segmentConfig{
		dates:    en,
		tokens:   dateformat.ParseSegmentPattern(en.Pattern(cldr.Time24)),
		external: "10:30:00",
	}
	var eng segmentEngine
	var drafts []bool
	reentered := false
	eng = newSegmentEngine(segmentAdapter{
		fromISO:    timeFromISO,
		partBounds: timePartBounds,
		resolveConfig: func(*core.Cx) segmentConfig {
			return cfg
		},
		evaluate: func(c segmentConfig, s segmentFieldState, expose bool) evaluation {
			sum := inspectVisibleDraft(c, s, timePartBounds)
			if sum.setCount == 0 && !sum.anyUnresolved {
				return evaluation{outcome: outcomeEmpty}
			}
			if sum.anyUnresolved || sum.setCount != sum.needed {
				reason := invalidNone
				if expose {
					reason = invalidIncomplete
				}
				return evaluation{outcome: outcomeIncomplete, invalidReason: reason}
			}
			clock := draftTimeOfDay(s.draft, false, false)
			return evaluation{outcome: outcomeValid, canonicalWire: clock.String()}
		},
		onCommit: func(cx *core.Cx, _ string) {
			if !reentered {
				reentered = true
				// Same-stack reentrant non-Enter edit makes draft dirty again and must
				// both invalidate enterRepeat and suppress outer stale OnDraftChange(false).
				eng.erase(cx, cfg, cldr.Minute, true)
			}
		},
		onDraftChange: func(_ *core.Cx, pending bool) {
			drafts = append(drafts, pending)
		},
	}, cfg)

	dummyCx := &core.Cx{}
	// Make draft dirty (Hour="1" -> pending=true).
	eng.typeText(dummyCx, cfg, cldr.Hour, "1")
	if len(drafts) != 1 || !drafts[0] {
		t.Fatalf("after dirty edit drafts=%v, want [true]", drafts)
	}
	// Plain Enter commits 01:30:00; onCommit synchronously reenters erase(Minute, clearAll):
	// 1. enterRepeat written before settle is invalidated by reentrant erase and NOT overwritten back to valid=true.
	// 2. publishPending re-reads final pending=true and suppresses stale false.
	enterEv := core.KeyEvent{Key: core.KeyEnter}
	if !eng.handleEnter(dummyCx, cfg, enterEv) {
		t.Fatal("plain Enter on dirty draft must consume")
	}
	if eng.enterRepeat.valid {
		t.Fatalf("reentrant non-Enter edit inside Enter onCommit must invalidate enterRepeat: %+v", eng.enterRepeat)
	}
	if len(drafts) != 1 || !drafts[0] || !eng.lastNotifiedPending {
		t.Fatalf("same-stack reentrant dirty edit emitted stale false: drafts=%v cursor=%v", drafts, eng.lastNotifiedPending)
	}

	// Same-stack reentrant test for Date adapter as well: OnChange step making draft dirty
	// suppresses stale false and clears enterRepeat.
	dateCfg := segmentConfig{
		dates:    en,
		tokens:   dateformat.ParseSegmentPattern(en.Pattern(cldr.NumericDate)),
		external: "2026-05-10",
	}
	var dateEng segmentEngine
	var dateDrafts []bool
	dateReentered := false
	dateEng = newSegmentEngine(segmentAdapter{
		fromISO:    dateFromISO,
		partBounds: datePartBounds,
		resolveConfig: func(*core.Cx) segmentConfig {
			return dateCfg
		},
		evaluate: func(c segmentConfig, s segmentFieldState, expose bool) evaluation {
			return evaluateDateDraft(c, s, Date{}, Date{}, nil, expose)
		},
		onCommit: func(cx *core.Cx, _ string) {
			if !dateReentered {
				dateReentered = true
				dateEng.erase(cx, dateCfg, cldr.Year, true)
			}
		},
		onDraftChange: func(_ *core.Cx, pending bool) {
			dateDrafts = append(dateDrafts, pending)
		},
	}, dateCfg)
	dateEng.typeText(dummyCx, dateCfg, cldr.Day, "2")
	if !dateEng.handleEnter(dummyCx, dateCfg, enterEv) {
		t.Fatal("Date plain Enter on dirty draft must consume")
	}
	if dateEng.enterRepeat.valid {
		t.Fatalf("Date reentrant erase inside Enter onCommit did not clear enterRepeat: %+v", dateEng.enterRepeat)
	}
	if len(dateDrafts) != 1 || !dateDrafts[0] || !dateEng.lastNotifiedPending {
		t.Fatalf("Date same-stack reentrant dirty edit emitted stale false: drafts=%v cursor=%v", dateDrafts, dateEng.lastNotifiedPending)
	}

	// Cross-segment activeBuf flush inside erase preserves other segment's unresolved raw.
	crossEng := newSegmentEngine(segmentAdapter{
		fromISO:    dateFromISO,
		partBounds: datePartBounds,
		evaluate: func(c segmentConfig, s segmentFieldState, expose bool) evaluation {
			return evaluateDateDraft(c, s, Date{}, Date{}, nil, expose)
		},
	}, dateCfg)
	crossEng.typeText(nil, dateCfg, cldr.Year, "202")
	crossEng.erase(nil, dateCfg, cldr.Day, true)
	if got := crossEng.state.Peek(); got.draft[cldr.Year].raw != "202" || got.draft[cldr.Day].set {
		t.Fatalf("cross-segment erase state = %+v, want year raw='202' and day cleared", got)
	}

	// Cover remaining engine helper branches: exact PM match, raw period flush/erase,
	// non-period raw erase, focusless erase clearing activeBuf, and empty-draft root ValueText.
	if pick, ok := exactPeriodMatch(en, "pm"); !ok || pick != 2 {
		t.Fatalf("exactPeriodMatch(pm) = (%d, %v), want (2, true)", pick, ok)
	}
	if am, pm := matchPeriodPrefix(en, ""); am || pm {
		t.Fatalf("matchPeriodPrefix empty = (%v,%v), want (false,false)", am, pm)
	}
	if am, pm := matchPeriodPrefix(en, "..."); am || pm {
		t.Fatalf("matchPeriodPrefix punct-only = (%v,%v), want (false,false)", am, pm)
	}
	if pick, ok := exactPeriodMatch(en, ""); ok || pick != 0 {
		t.Fatalf("exactPeriodMatch empty = (%d,%v)", pick, ok)
	}
	rawPeriodState := segmentFieldState{draft: segmentDraft{cldr.Period: {raw: "pm"}}}
	if got := eraseSourceText(rawPeriodState, cldr.Period, rawPeriodState.draft[cldr.Period], false); got != "pm" {
		t.Fatalf("eraseSourceText(raw Period) = %q, want pm", got)
	}
	flushed := eng.flushActiveBuffer(rawPeriodState, segmentConfig{dates: en}, true)
	if !flushed.draft[cldr.Period].set || flushed.draft[cldr.Period].number != 2 {
		t.Fatalf("flushActiveBuffer(raw Period pm) = %+v, want PM set", flushed.draft[cldr.Period])
	}
	rawNumState := segmentFieldState{draft: segmentDraft{cldr.Hour: {raw: "0"}}}
	if got := eraseSourceText(rawNumState, cldr.Hour, rawNumState.draft[cldr.Hour], false); got != "0" {
		t.Fatalf("eraseSourceText(raw Hour) = %q, want 0", got)
	}
	if got := eraseSourceText(segmentFieldState{}, cldr.Hour, segmentValue{}, false); got != "" {
		t.Fatalf("eraseSourceText(empty Hour) = %q, want empty", got)
	}
	if got := formatFieldRootValueText(&eng, cfg, segmentFieldState{invalidReason: invalidIncomplete}, "Incomplete time"); got != "Incomplete time" {
		t.Fatalf("empty-draft invalid root ValueText = %q, want Incomplete time", got)
	}
	// Focusless erase (cx==nil) commits shorter digit and clears activeBuf since focus cannot be verified.
	focusless := newSegmentEngine(segmentAdapter{
		fromISO:    timeFromISO,
		partBounds: timePartBounds,
		evaluate: func(_ segmentConfig, s segmentFieldState, _ bool) evaluation {
			clock := draftTimeOfDay(s.draft, false, false)
			return evaluation{outcome: outcomeValid, canonicalWire: clock.String()}
		},
	}, segmentConfig{dates: en, tokens: cfg.tokens, external: "15:30:00"})
	focusless.erase(nil, cfg, cldr.Hour, false)
	if got := focusless.state.Peek(); got.committed != "01:30:00" || got.activeBuf.text != "" {
		t.Fatalf("focusless erase got committed=%q activeBuf=%+v, want 01:30:00 and empty activeBuf", got.committed, got.activeBuf)
	}
}
