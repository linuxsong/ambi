package localedata

import (
	"slices"
	"strings"
)

//go:generate python3 -B ../gen/number_locale.py

// NumberFormat holds the CLDR latn decimal formatting symbols and grouping
// pattern for a locale.
type NumberFormat struct {
	Decimal               string
	Grouping              string
	PrimaryGroup          uint8
	SecondaryGroup        uint8
	MinimumGroupingDigits uint8
}

type numberLocaleProfile struct {
	tag     string
	profile uint8
}

// NumberSymbols returns the CLDR latn decimal symbols and grouping parameters
// for regionalFormat. Missing tags fall back through parent tags, then to "en".
func NumberSymbols(regionalFormat string) NumberFormat {
	tag := NormalizeTag(regionalFormat)
	for tag != "" {
		index, ok := slices.BinarySearchFunc(numberLocales[:], tag, func(entry numberLocaleProfile, key string) int {
			return strings.Compare(entry.tag, key)
		})
		if ok {
			return numberProfiles[numberLocales[index].profile]
		}
		end := strings.LastIndexByte(tag, '-')
		if end < 0 {
			break
		}
		tag = tag[:end]
	}
	return numberProfiles[defaultNumberProfile]
}
