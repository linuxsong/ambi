package cldr

import "testing"

func TestNumberSymbols(t *testing.T) {
	for _, tc := range []struct {
		tag  string
		want NumberFormat
	}{
		{"en", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"en-US", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"en-IN", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 2, MinimumGroupingDigits: 1}},
		{"de", NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"de-DE", NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"de-AT", NumberFormat{Decimal: ",", Grouping: "\u00a0", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"de-CH", NumberFormat{Decimal: ".", Grouping: "'", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"fr", NumberFormat{Decimal: ",", Grouping: "\u202f", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"fr-FR", NumberFormat{Decimal: ",", Grouping: "\u202f", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"fr-CA", NumberFormat{Decimal: ",", Grouping: "\u00a0", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"hi", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 2, MinimumGroupingDigits: 1}},
		{"hi-IN", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 2, MinimumGroupingDigits: 1}},
		{"es-ES", NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 2}},
		{"es-419", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"ar-EG", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"ar-LB", NumberFormat{Decimal: ",", Grouping: ".", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"qaa-ZZ", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
		{"", NumberFormat{Decimal: ".", Grouping: ",", PrimaryGroup: 3, SecondaryGroup: 3, MinimumGroupingDigits: 1}},
	} {
		if got := NumberSymbols(tc.tag); got != tc.want {
			t.Errorf("NumberSymbols(%q) = %+v, want %+v", tc.tag, got, tc.want)
		}
	}
}
