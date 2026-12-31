package calendar

import (
	"testing"

	"github.com/linuxsong/ambi/calendar/internal/dateformat"
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/cldr"
)

func TestSegmentEngineEraseBelowLowerBoundDoesNotWriteDraft(t *testing.T) {
	t.Parallel()

	adapter := segmentAdapter{
		fromISO: func(string, bool) segmentDraft { return segmentDraft{} },
		partBounds: func(cldr.DateField, bool) (lo, hi, digits int) {
			return 1, 12, 2
		},
		convertMode: func(state segmentFieldState, nextTwelve bool) segmentFieldState {
			state.twelve = nextTwelve
			return state
		},
		evaluate: func(_ *core.Cx, state segmentFieldState, _, _ int, _ bool) segmentFieldState {
			return state
		},
		canEdit: func() bool { return true },
	}
	cfg := segmentConfig{
		dates:  cldr.DateLocale("en-US"),
		tokens: dateformat.ParseSegmentPattern("hh:mm"),
		twelve: true,
	}
	eng := newSegmentEngine(adapter, cfg)
	eng.save(segmentFieldState{
		typing: true,
		edit:   cldr.Hour,
		typed:  "00",
		twelve: true,
	})

	eng.erase(nil, cfg, cldr.Hour, false)
	got := eng.state.Peek()
	if got.draft[cldr.Hour].set {
		t.Fatalf("erase leaving '0' below lo=1 wrote draft=%+v, want unset", got.draft[cldr.Hour])
	}
	if !got.typing || got.edit != cldr.Hour || got.typed != "0" {
		t.Fatalf("erase leaving '0' state = {typing:%v edit:%v typed:%q}, want {true hour 0}", got.typing, got.edit, got.typed)
	}
}

func TestSegmentDisplayTextAllZeroYearEcho(t *testing.T) {
	t.Parallel()

	dates := cldr.DateLocale("en-US")
	yearTok := dateformat.SegmentToken{Part: cldr.Year, Width: 4}
	state := segmentFieldState{
		typing: true,
		edit:   cldr.Year,
		typed:  "0000",
	}
	if got := segmentDisplayText(dates, yearTok, state); got != "0000" {
		t.Fatalf("segmentDisplayText(0000 year) = %q, want 0000", got)
	}
	// Even with a previously set numeric value, all-zero pending input stays echoed verbatim.
	state.draft.set(cldr.Year, 2026)
	if got := segmentDisplayText(dates, yearTok, state); got != "0000" {
		t.Fatalf("segmentDisplayText(0000 year over set draft) = %q, want 0000", got)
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
				adapter := segmentAdapter{
					fromISO: func(string, bool) segmentDraft { return segmentDraft{} },
					partBounds: func(cldr.DateField, bool) (lo, hi, digits int) {
						return 1, 2, 1
					},
					convertMode: func(state segmentFieldState, nextTwelve bool) segmentFieldState {
						state.twelve = nextTwelve
						return state
					},
					evaluate: func(_ *core.Cx, state segmentFieldState, _, _ int, _ bool) segmentFieldState {
						if p := state.draft[cldr.Period]; p.set {
							picks = append(picks, p.number)
						}
						return state
					},
					canEdit: func() bool { return true },
				}
				cfg := segmentConfig{
					dates:  dates,
					tokens: dateformat.ParseSegmentPattern(dates.Pattern(cldr.Time12)),
					twelve: true,
				}
				eng := newSegmentEngine(adapter, cfg)
				for _, r := range inputWord {
					eng.typeText(nil, cfg, cldr.Period, string(r))
				}
				eng.commitOnEnter(nil, cfg)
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
