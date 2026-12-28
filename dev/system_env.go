package dev

import (
	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/internal/corebridge"
)

func toBridgeAppearance(a core.Appearance) uint8 {
	switch a {
	case core.AppearanceDark:
		return corebridge.AppearanceDark
	default:
		return corebridge.AppearanceLight
	}
}

func toBridgeSystemPreferencesDTO(p core.SystemPreferences) corebridge.SystemPreferencesDTO {
	hasAccent := p.HasAccentColor
	var accentRGBA [4]float32
	if hasAccent {
		if p.AccentColor.IsSemantic() {
			hasAccent = false
		} else {
			rc := p.AccentColor.Resolve(nil)
			accentRGBA = [4]float32{rc.R, rc.G, rc.B, rc.A}
		}
	}
	return corebridge.SystemPreferencesDTO{
		Appearance:          toBridgeAppearance(p.Appearance),
		AccentRGBA:          accentRGBA,
		HasAccentColor:      hasAccent,
		ReducedMotion:       p.ReducedMotion,
		ReducedTransparency: p.ReducedTransparency,
		HighContrast:        p.HighContrast,
		ForcedColors:        p.ForcedColors,
		BoldText:            p.BoldText,
		TextScale:           p.TextScale,
		DoubleClickInterval: p.DoubleClickInterval,
		DragThreshold:       p.DragThreshold,
		CaretBlinkInterval:  p.CaretBlinkInterval,
		FullKeyboardAccess:  p.FullKeyboardAccess,
		ScreenReaderActive:  p.ScreenReaderActive,
	}
}

// SetSystemPreferences injects host system preferences into the headless App
// without forcing a frame render. Semantic or transparent accent colors clear
// HasAccentColor; ReducedMotion maps deterministically to MotionFull or
// MotionWithoutMovement.
func (h *Headless) SetSystemPreferences(p core.SystemPreferences) {
	if h.isNil() {
		return
	}
	h.handle.SetSystemPreferences(toBridgeSystemPreferencesDTO(p))
}

// SetSystemLocale injects a host system locale into the headless App without
// forcing a frame render. Unexported regional pairing and digit-grouping
// metadata are preserved losslessly across the bridge; manual separators
// without an OS source pair with RegionalFormat.
func (h *Headless) SetSystemLocale(l core.Locale) {
	if h.isNil() {
		return
	}
	h.handle.SetSystemLocale(corebridge.EncodeLocale(l))
}
