//go:build !linux || android

package text

func fontconfigFallbackAvailable() bool { return false }

func fcFontSortQuery(fcFallbackQuery) ([]fcFallbackCandidate, bool) {
	return nil, false
}
