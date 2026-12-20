//go:build !(windows && (amd64 || arm64))

package text

// dwFontFallback is the DirectWrite system font fallback engine on Windows;
// other platforms have none.
type dwFontFallback struct{}

func newDWFontFallback() *dwFontFallback { return nil }

func (*dwFontFallback) close() {}

func (*dwFontFallback) mapCharacters(dwFallbackQuery) (dwFallbackResult, bool) {
	return dwFallbackResult{}, false
}
