package cldr

import "github.com/linuxsong/ambi/internal/localedata"

// NumberFormat is a source-compatible alias for localedata.NumberFormat, which
// holds the CLDR latn decimal formatting symbols and grouping pattern for a locale.
type NumberFormat = localedata.NumberFormat

// NumberSymbols returns the CLDR latn decimal symbols and grouping parameters
// for regionalFormat. Missing tags fall back through parent tags, then to "en".
func NumberSymbols(regionalFormat string) NumberFormat {
	return localedata.NumberSymbols(regionalFormat)
}
