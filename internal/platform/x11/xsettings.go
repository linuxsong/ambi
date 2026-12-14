package x11

import (
	"encoding/binary"
	"math"
	"strings"
	"time"
)

// xsettingsValue looks up a setting of the requested type in the value of
// an _XSETTINGS_SETTINGS property (XSETTINGS specification 0.5):
//
//	CARD8 byte-order (0 LSB first, 1 MSB first), 3 unused, CARD32 serial,
//	CARD32 count, then per setting: CARD8 type (0 integer, 1 string,
//	2 color), 1 unused, CARD16 name length, name padded to 4, CARD32
//	last-change serial and the value (INT32; CARD32 length + bytes padded
//	to 4; 4 x CARD16).
//
// Invalid or missing values return nil.
func xsettingsValue(data []byte, name string, kind byte) (binary.ByteOrder, []byte) {
	if len(data) < 12 {
		return nil, nil
	}
	var order binary.ByteOrder
	switch data[0] {
	case 0:
		order = binary.LittleEndian
	case 1:
		order = binary.BigEndian
	default:
		return nil, nil
	}
	pad := func(n int) int { return (n + 3) &^ 3 }
	count := order.Uint32(data[8:])
	off := 12
	for range count {
		if len(data)-off < 4 {
			return nil, nil
		}
		typ := data[off]
		nameLen := int(order.Uint16(data[off+2:]))
		off += 4
		if pad(nameLen)+4 > len(data)-off {
			return nil, nil
		}
		match := typ == kind && string(data[off:off+nameLen]) == name
		off += pad(nameLen) + 4 // name and last-change serial
		var size int
		switch typ {
		case 0: // integer
			size = 4
		case 1: // string
			if len(data)-off < 4 {
				return nil, nil
			}
			size = int(order.Uint32(data[off:]))
			off += 4
		case 2: // color
			size = 8
		default:
			return nil, nil
		}
		if size < 0 || pad(size) < size || pad(size) > len(data)-off {
			return nil, nil
		}
		if match {
			return order, data[off : off+size]
		}
		off += pad(size)
	}
	return nil, nil
}

func xsettingsString(data []byte, name string) (string, bool) {
	_, value := xsettingsValue(data, name, 1)
	return string(value), value != nil
}

// darkSettings reports whether an _XSETTINGS_SETTINGS value selects a dark
// theme: Net/ThemeName names one ("Adwaita-dark", "Yaru-dark", "Breeze-Dark"
// ...). XSETTINGS has no standard color-scheme key; GNOME's color-scheme
// preference is only published through the desktop portal on D-Bus.
func darkSettings(data []byte) bool {
	theme, _ := xsettingsString(data, "Net/ThemeName")
	return strings.Contains(strings.ToLower(theme), "dark")
}

// animationsDisabled reads GTK's X11 animation preference. Only an
// explicitly disabled integer setting turns animations off.
func animationsDisabled(data []byte) bool {
	order, value := xsettingsValue(data, "Gtk/EnableAnimations", 0)
	return value != nil && order.Uint32(value) == 0
}

// overlayScrolling reports the opt-in GTK X11 preference. Missing or
// invalid settings leave ambi's scrollbars visible.
func overlayScrolling(data []byte) bool {
	order, value := xsettingsValue(data, "Gtk/OverlayScrolling", 0)
	return value != nil && order.Uint32(value) == 1
}

func xsettingsInt(data []byte, name string) (int32, bool) {
	order, value := xsettingsValue(data, name, 0)
	if value == nil {
		return 0, false
	}
	return int32(order.Uint32(value)), true
}

func highContrastSettings(data []byte) bool {
	theme, _ := xsettingsString(data, "Net/ThemeName")
	return strings.Contains(strings.ToLower(theme), "highcontrast")
}

func isX11GNOMEDesktop(xdgCurrentDesktop, desktopSession string) bool {
	for _, part := range strings.Split(xdgCurrentDesktop, ":") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		low := strings.ToLower(tok)
		if low == "gnome" || strings.HasPrefix(low, "gnome-") {
			return true
		}
	}
	if strings.TrimSpace(xdgCurrentDesktop) == "" {
		low := strings.ToLower(strings.TrimSpace(desktopSession))
		return low == "gnome" || strings.HasPrefix(low, "gnome-")
	}
	return false
}

// startupFontScaleDivisor extracts GNOME's startup font scale B = R / (96 * W)
// that RESOURCE_MANAGER Xft.dpi already baked into p.scale at process launch,
// reading only from the single startup XSETTINGS owner's property snapshot.
// Non-GNOME sessions and incomplete/implausible values return 1 so pure HiDPI
// desktops (KDE, XFCE, MATE, i3) are never misadjusted.
func startupFontScaleDivisor(isGNOME bool, resDPI float64, hasResDPI bool, startData []byte) float32 {
	if !isGNOME || !hasResDPI || !(resDPI > 0) || len(startData) == 0 {
		return 1
	}
	winScale, okWin := xsettingsInt(startData, "Gdk/WindowScalingFactor")
	if !okWin || winScale <= 0 {
		return 1
	}
	unscaledDPI, okUnscaled := xsettingsInt(startData, "Gdk/UnscaledDPI")
	xftDPI, okDPI := xsettingsInt(startData, "Xft/DPI")
	if (!okUnscaled || unscaledDPI <= 0) && (!okDPI || xftDPI <= 0) {
		return 1
	}
	b := float32((resDPI / 96.0) / float64(winScale))
	if math.IsNaN(float64(b)) || math.IsInf(float64(b), 0) || b < 0.5 || b > 4.0 {
		return 1
	}
	return b
}

// xsettingsTextScale prefers GNOME's Gdk/UnscaledDPI = U / (96*1024), falling
// back to (Xft/DPI / (96*1024)) / WindowScalingFactor when and only when both
// Gdk/WindowScalingFactor and Xft/DPI are published (D3161). Pure HiDPI
// configurations without Gdk/WindowScalingFactor must not divide Xft/DPI by
// display scale.
func xsettingsTextScale(data []byte) (float32, bool) {
	if unscaledDPI, ok := xsettingsInt(data, "Gdk/UnscaledDPI"); ok && unscaledDPI > 0 {
		scale := float32(float64(unscaledDPI) / (96.0 * 1024.0))
		if scale > 0 {
			return scale, true
		}
	}
	winScale, okWin := xsettingsInt(data, "Gdk/WindowScalingFactor")
	xftDPI, okDPI := xsettingsInt(data, "Xft/DPI")
	if !okWin || !okDPI || winScale <= 0 || xftDPI <= 0 {
		return 0, false
	}
	dpi := float64(xftDPI) / 1024.0
	scale := float32((dpi / 96.0) / float64(winScale))
	if !(scale > 0) {
		return 0, false
	}
	return scale, true
}

func xsettingsCaretBlink(data []byte) (time.Duration, bool) {
	blink, hasBlink := xsettingsInt(data, "Net/CursorBlink")
	ms, hasTime := xsettingsInt(data, "Net/CursorBlinkTime")
	if hasBlink && blink == 0 {
		return 0, true
	}
	if hasTime && ms > 0 && (!hasBlink || blink != 0) {
		return time.Duration(ms) * time.Millisecond / 2, true
	}
	return 0, false
}

func xsettingsDoubleClickInterval(data []byte) time.Duration {
	if ms, ok := xsettingsInt(data, "Net/DoubleClickTime"); ok && ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return 0
}

func xsettingsDragThreshold(data []byte) float32 {
	if px, ok := xsettingsInt(data, "Net/DndDragThreshold"); ok && px > 0 {
		return float32(px)
	}
	return 0
}
