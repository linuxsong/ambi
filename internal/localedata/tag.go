// Package localedata provides lightweight, standard-library-only CLDR 49
// regional lookup tables (likely territories, first weekday, preferred hour
// cycle, and latn number symbols) decoupled from the larger calendar name
// tables in internal/cldr.
package localedata

import "strings"

// NormalizeTag canonicalizes a locale identifier for table lookups: it trims
// surrounding whitespace, strips optional "@..." keywords and ".charset"
// suffixes, replaces underscores with hyphens, and lowercases ASCII letters.
func NormalizeTag(regionalFormat string) string {
	tag := strings.TrimSpace(regionalFormat)
	if i := strings.IndexAny(tag, "@."); i >= 0 {
		tag = strings.TrimSpace(tag[:i])
	}
	tag = strings.ReplaceAll(tag, "_", "-")
	return strings.ToLower(tag)
}
