package localedata_test

import (
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/localedata"
)

func TestNormalizeTagNumberSymbolsAndPreferences(t *testing.T) {
	t.Run("normalize_tag", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{"", ""},
			{"   ", ""},
			{" en_US.UTF-8 ", "en-us"},
			{"de_DE@calendar=gregorian", "de-de"},
			{"zh_Hant_TW.UTF-8@numbers=latn", "zh-hant-tw"},
			{"FR-CA", "fr-ca"},
		}
		for _, tc := range cases {
			if got := localedata.NormalizeTag(tc.in); got != tc.want {
				t.Errorf("NormalizeTag(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("preferences", func(t *testing.T) {
		cases := []struct {
			tag       string
			wantDay   time.Weekday
			wantCycle int
		}{
			// Explicit 2-letter regions.
			{"de-DE", time.Monday, 24},
			{"en-US", time.Sunday, 12},
			// Explicit 3-digit UN M.49 regions.
			{"es-419", time.Monday, 12},
			{"en-001", time.Monday, 12},
			// 4-letter script hitting likelyTerritories.
			{"zh-Hant", time.Sunday, 12},
			{"en-Shaw", time.Monday, 24},
			// 4-letter script missing likelyTerritories, falling back to language likely territory ("en" -> "us").
			{"en-Zzzz", time.Sunday, 12},
			// Both script and language missing likelyTerritories, falling back to world ("001").
			{"qaa-Latn", time.Monday, 24},
			// Language+region specific hour cycle overrides via findTerritory(lang+"-"+region).
			{"ar-001", time.Monday, 12},
			{"af-za", time.Sunday, 24},
			// Unknown region falls back to world ("001") via territoryOrWorld.
			{"en-ZZ", time.Monday, 24},
			// Invalid characters in region/subtag hit between(...) == false.
			{"en-1a", time.Sunday, 12},
			{"en-12a", time.Sunday, 12},
			// Underscore, charset, and keyword modifiers.
			{" de_DE.UTF-8@calendar=iso8601 ", time.Monday, 24},
		}
		for _, tc := range cases {
			if got := localedata.FirstWeekday(tc.tag); got != tc.wantDay {
				t.Errorf("FirstWeekday(%q) = %v, want %v", tc.tag, got, tc.wantDay)
			}
			if got := localedata.HourCycle(tc.tag); got != tc.wantCycle {
				t.Errorf("HourCycle(%q) = %d, want %d", tc.tag, got, tc.wantCycle)
			}
		}
	})

	t.Run("number_symbols", func(t *testing.T) {
		en := localedata.NumberSymbols("en")
		cases := []struct {
			tag  string
			want localedata.NumberFormat
		}{
			{"", en},
			{"en", en},
			{"qaa", en},
			{"qaa-ZZ", en},
			{"de-CH", localedata.NumberFormat{Decimal: ".", Grouping: "'", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"de-CH-x-foo", localedata.NumberFormat{Decimal: ".", Grouping: "'", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"es-ES", localedata.NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 2}},
			{"en-IN", localedata.NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 2, MinimumGroupingDigits: 1}},
			{"fr-FR", localedata.NumberFormat{Decimal: ",", Grouping: "\u202f", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			// Boundary coverage for normalizeASCIITagInto stack buffer [64]byte:
			// exact cap (64), cap+1 (65 -> slow path), underscore/suffix, non-ASCII,
			// trailing Unicode whitespace before '.', and missing parent.
			{"de-DE-x-" + strings.Repeat("a", 56), localedata.NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"de-DE-x-" + strings.Repeat("a", 57), localedata.NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"de_DE.UTF-8@numbers=latn", localedata.NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"DE-é", localedata.NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"de-CH\u3000.UTF-8", localedata.NumberFormat{Decimal: ".", Grouping: "'", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"DE-CH" + strings.Repeat(" ", 59) + ".UTF-8", localedata.NumberFormat{Decimal: ".", Grouping: "'", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"DE-CH" + strings.Repeat(" ", 60) + ".UTF-8", localedata.NumberFormat{Decimal: ".", Grouping: "'", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
			{"qaa-ZZ-X-" + strings.Repeat("A", 55), en},
			{"qaa-ZZ-X-" + strings.Repeat("A", 56), en},
		}
		for _, tc := range cases {
			got := localedata.NumberSymbols(tc.tag)
			if got != tc.want {
				t.Errorf("NumberSymbols(%q) = %+v, want %+v", tc.tag, got, tc.want)
			}
			// Algebraic equivalence with NormalizeTag on every case (fast, 64/65B, non-ASCII).
			wantNorm := localedata.NumberSymbols(localedata.NormalizeTag(tc.tag))
			if got != wantNorm {
				t.Errorf("NumberSymbols(%q) = %+v diverged from NumberSymbols(NormalizeTag) = %+v", tc.tag, got, wantNorm)
			}
		}
	})
}
