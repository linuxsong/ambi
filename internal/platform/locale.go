package platform

// LocaleSnapshot describes the user's ordered preferred BCP 47 language tags
// and regional formatting locale identifier.
type LocaleSnapshot struct {
	Languages      []string
	RegionalFormat string
}

// Clone returns a deep copy of s so callers cannot mutate platform storage.
func (s LocaleSnapshot) Clone() LocaleSnapshot {
	return LocaleSnapshot{
		Languages:      CloneStrings(s.Languages),
		RegionalFormat: s.RegionalFormat,
	}
}

// LocaleSource is optionally implemented by a Platform that exposes the host
// user's preferred languages and regional format identifier. Called on the UI
// thread.
//
// Tier-1 platform contracts (D1200):
//   - macOS: NSLocale.preferredLanguages and NSLocale.currentLocale identifier.
//   - Windows: GetUserPreferredUILanguages and GetUserDefaultLocaleName.
//   - Linux (X11/Wayland): LANGUAGE / LC_MESSAGES and LC_ALL / LANG / LC_TIME.
//   - Android: LocaleList.getDefault() and Locale.getDefault(Category.FORMAT).
//   - iOS: NSLocale.preferredLanguages and NSLocale.currentLocale identifier.
//   - Web: navigator.languages (falling back to navigator.language) and
//     Intl.DateTimeFormat().resolvedOptions().locale, refreshed on
//     languagechange, focus, and visibilitychange(visible).
type LocaleSource interface {
	SystemLocale() LocaleSnapshot
}
