package platform

import "time"

const (
	// MinDoubleClickInterval and MaxDoubleClickInterval bound host double-click intervals.
	MinDoubleClickInterval = 100 * time.Millisecond
	MaxDoubleClickInterval = 2 * time.Second
)

// ClampDoubleClickInterval returns d clamped to [100ms, 2s], falling back to
// DefaultDoubleClickInterval when d <= 0.
func ClampDoubleClickInterval(d time.Duration) time.Duration {
	if d <= 0 {
		return DefaultDoubleClickInterval
	}
	if d < MinDoubleClickInterval {
		return MinDoubleClickInterval
	}
	if d > MaxDoubleClickInterval {
		return MaxDoubleClickInterval
	}
	return d
}

// SystemHighContrastColors holds OS-provided high-contrast color tokens for
// OS-integrated controls (normalized sRGB RGBA).
type SystemHighContrastColors struct {
	Active        bool
	ButtonFace    [4]float32
	ButtonText    [4]float32
	Highlight     [4]float32
	HighlightText [4]float32
}

// SystemPreferencesSnapshot holds raw platform preference values read from the
// host OS before UI-level normalization and clamping.
type SystemPreferencesSnapshot struct {
	Dark                bool
	AccentRGBA          [4]float32
	HasAccent           bool
	MotionMode          MotionMode
	ReducedTransparency bool
	HighContrast        bool
	ForcedColors        bool
	BoldText            bool
	TextScale           float32
	DoubleClickInterval time.Duration
	DragThreshold       float32
	CaretBlinkInterval  time.Duration // < 0 means unknown (use default); 0 means steady
	FullKeyboardAccess  bool
	HasFullKeyboard     bool // false on platforms that do not expose this setting (defaults to true)
	ScreenReaderActive  bool
}

// SystemPreferencesSource is optionally implemented by Platform backends that
// provide system preferences and change notifications beyond core appearance
// and motion mode. Backends implementing WatchSystemPreferences must invoke
// changed on the UI thread.
type SystemPreferencesSource interface {
	SystemPreferences() SystemPreferencesSnapshot
	WatchSystemPreferences(changed func())
}

// SystemHighContrastPaletteSource may be implemented by Platform backends that
// expose host high-contrast system colors (such as Windows GetSysColor).
type SystemHighContrastPaletteSource interface {
	HighContrastColors() SystemHighContrastColors
}

// TextScaleBaselineSource may be implemented by Platform backends whose startup
// display scale already baked in the desktop font magnification (such as X11 GNOME
// Xft.dpi). The UI runtime divides effective text scale by StartupTextScaleFactor
// so text layout, controls, Cx.TextScale, and PreferenceSources().TextScale all
// share the same relative logical-coordinate factor E/B, while
// App.SystemPreferences().TextScale preserves the raw OS reading (D4675).
type TextScaleBaselineSource interface {
	StartupTextScaleFactor() float32
}
