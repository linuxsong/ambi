package x11

import (
	"encoding/binary"
	"testing"
	"time"
)

// xsetting is one entry for encodeXSettings: Value is an int32, a string or
// a [4]uint16 color.
type xsetting struct {
	Name  string
	Value any
}

type byteOrder interface {
	binary.ByteOrder
	binary.AppendByteOrder
}

// encodeXSettings builds an _XSETTINGS_SETTINGS value as a manager would.
func encodeXSettings(order byteOrder, settings ...xsetting) []byte {
	pad := func(b []byte) []byte {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		return b
	}
	b := []byte{0, 0, 0, 0}
	if order == binary.BigEndian {
		b[0] = 1
	}
	b = order.AppendUint32(b, 7) // serial
	b = order.AppendUint32(b, uint32(len(settings)))
	for _, s := range settings {
		var typ byte
		switch s.Value.(type) {
		case string:
			typ = 1
		case [4]uint16:
			typ = 2
		}
		b = append(b, typ, 0)
		b = order.AppendUint16(b, uint16(len(s.Name)))
		b = pad(append(b, s.Name...))
		b = order.AppendUint32(b, 3) // last-change serial
		switch v := s.Value.(type) {
		case int32:
			b = order.AppendUint32(b, uint32(v))
		case string:
			b = order.AppendUint32(b, uint32(len(v)))
			b = pad(append(b, v...))
		case [4]uint16:
			for _, c := range v {
				b = order.AppendUint16(b, c)
			}
		}
	}
	return b
}

func TestXSettingsString(t *testing.T) {
	for _, order := range []byteOrder{binary.LittleEndian, binary.BigEndian} {
		data := encodeXSettings(order,
			xsetting{"Xft/DPI", int32(98304)},
			xsetting{"Gtk/CursorThemeName", "Adwaita"},
			xsetting{"Gtk/ColorPalette", [4]uint16{1, 2, 3, 4}},
			xsetting{"Net/ThemeName", "Adwaita-dark"},
		)
		if v, ok := xsettingsString(data, "Net/ThemeName"); !ok || v != "Adwaita-dark" {
			t.Errorf("%v: Net/ThemeName = %q, %v", order, v, ok)
		}
		if _, ok := xsettingsString(data, "Xft/DPI"); ok {
			t.Errorf("%v: integer setting reported as string", order)
		}
		if _, ok := xsettingsString(data, "Missing"); ok {
			t.Errorf("%v: missing setting found", order)
		}
		// Truncation anywhere never panics and never finds the last value
		// (which ends the data without padding).
		for n := range len(data) {
			if v, ok := xsettingsString(data[:n], "Net/ThemeName"); ok {
				t.Errorf("%v: truncated to %d found %q", order, n, v)
			}
		}
	}
	if _, ok := xsettingsString([]byte{2, 0, 0, 0, 0, 0, 0, 0, 1, 0, 0, 0}, "x"); ok {
		t.Error("bad byte order accepted")
	}
}

func TestDarkSettings(t *testing.T) {
	for theme, want := range map[string]bool{
		"Adwaita-dark": true, "Breeze-Dark": true, "Yaru-dark": true, "Arc-Dark": true,
		"Adwaita": false, "Yaru": false, "": false,
	} {
		if got := darkSettings(encodeXSettings(binary.LittleEndian, xsetting{"Net/ThemeName", theme})); got != want {
			t.Errorf("theme %q: dark = %v", theme, got)
		}
	}
	if darkSettings(nil) {
		t.Error("no settings: dark")
	}
}

func TestAnimationsDisabled(t *testing.T) {
	for _, order := range []byteOrder{binary.LittleEndian, binary.BigEndian} {
		for _, tt := range []struct {
			value any
			want  bool
		}{{int32(0), true}, {int32(1), false}, {int32(-1), false}, {"0", false}} {
			data := encodeXSettings(order, xsetting{"Net/ThemeName", "Adwaita"},
				xsetting{"Gtk/EnableAnimations", tt.value})
			if got := animationsDisabled(data); got != tt.want {
				t.Errorf("%v %T(%v): animationsDisabled = %v, want %v", order, tt.value, tt.value, got, tt.want)
			}
			for n := range len(data) {
				if animationsDisabled(data[:n]) {
					t.Errorf("%v: truncated to %d disabled animations", order, n)
				}
			}
		}
		if animationsDisabled(encodeXSettings(order, xsetting{"Xft/Antialias", int32(0)})) {
			t.Errorf("%v: missing setting disabled animations", order)
		}
	}
}

func TestOverlayScrolling(t *testing.T) {
	for _, order := range []byteOrder{binary.LittleEndian, binary.BigEndian} {
		for _, tc := range []struct {
			value any
			want  bool
		}{{int32(0), false}, {int32(1), true}, {int32(2), false}, {int32(-1), false}, {"1", false}} {
			data := encodeXSettings(order, xsetting{"Gtk/EnableAnimations", int32(0)}, xsetting{"Gtk/OverlayScrolling", tc.value})
			if got := overlayScrolling(data); got != tc.want {
				t.Errorf("%v %T(%v): overlayScrolling = %v, want %v", order, tc.value, tc.value, got, tc.want)
			}
			for n := range len(data) {
				if overlayScrolling(data[:n]) {
					t.Errorf("%v: truncated to %d enabled overlay scrolling", order, n)
				}
			}
		}
		if overlayScrolling(encodeXSettings(order, xsetting{"Gtk/EnableAnimations", int32(1)})) {
			t.Errorf("%v: missing scrollbar setting enabled overlay scrolling", order)
		}
	}
	if overlayScrolling(nil) {
		t.Fatal("no settings manager enabled overlay scrolling")
	}
}

func TestXSettingsSystemPreferencesParsing(t *testing.T) {
	// D3161 guard: pure HiDPI Xft/DPI without Gdk/WindowScalingFactor must NOT
	// fabricate TextScale.
	hidpiOnly := encodeXSettings(binary.LittleEndian, xsetting{"Xft/DPI", int32(196608)})
	if ts, ok := xsettingsTextScale(hidpiOnly); ok || ts != 0 {
		t.Fatalf("pure HiDPI Xft/DPI without Gdk/WindowScalingFactor returned (%v, %v), want (0, false)", ts, ok)
	}

	// Scaled desktop with Gdk/WindowScalingFactor=2 and Xft/DPI=245760 (240 DPI) yields 1.25.
	scaled := encodeXSettings(binary.LittleEndian,
		xsetting{"Gdk/WindowScalingFactor", int32(2)},
		xsetting{"Xft/DPI", int32(245760)},
		xsetting{"Net/ThemeName", "Adwaita-HighContrast-Dark"},
		xsetting{"Net/CursorBlink", int32(1)},
		xsetting{"Net/CursorBlinkTime", int32(1200)},
		xsetting{"Net/DoubleClickTime", int32(350)},
		xsetting{"Net/DndDragThreshold", int32(10)},
	)
	if !highContrastSettings(scaled) || !darkSettings(scaled) {
		t.Fatal("expected high contrast and dark theme from Net/ThemeName")
	}
	if ts, ok := xsettingsTextScale(scaled); !ok || ts != 1.25 {
		t.Fatalf("xsettingsTextScale = (%v, %v), want (1.25, true)", ts, ok)
	}
	if blink, ok := xsettingsCaretBlink(scaled); !ok || blink != 600*time.Millisecond {
		t.Fatalf("xsettingsCaretBlink = (%v, %v), want (600ms, true)", blink, ok)
	}
	if dbl := xsettingsDoubleClickInterval(scaled); dbl != 350*time.Millisecond {
		t.Fatalf("xsettingsDoubleClickInterval = %v, want 350ms", dbl)
	}
	if drag := xsettingsDragThreshold(scaled); drag != 10 {
		t.Fatalf("xsettingsDragThreshold = %v, want 10", drag)
	}

	steady := encodeXSettings(binary.BigEndian,
		xsetting{"Net/CursorBlink", int32(0)},
		xsetting{"Net/CursorBlinkTime", int32(1200)},
	)
	if blink, ok := xsettingsCaretBlink(steady); !ok || blink != 0 {
		t.Fatalf("CursorBlink=0 returned (%v, %v), want (0, true)", blink, ok)
	}
}

func TestX11GNOMEStartupFontScaleDivisorAndUnscaledDPI(t *testing.T) {
	// 1. Desktop identification: GNOME matches; KDE/XFCE/MATE/i3 do not.
	for _, tc := range []struct {
		xdg, session string
		want         bool
	}{
		{"GNOME", "", true},
		{"ubuntu:GNOME", "ubuntu", true},
		{"pop:GNOME", "", true},
		{"GNOME-Flashback:GNOME", "", true},
		{"", "gnome", true},
		{"", "gnome-xorg", true},
		{"KDE", "", false},
		{"XFCE", "", false},
		{"MATE", "", false},
		{"i3", "", false},
		{"i3", "gnome", false},
		{"", "plasma", false},
		{"", "xfce", false},
		{"", "mate", false},
		{"", "i3", false},
	} {
		if got := isX11GNOMEDesktop(tc.xdg, tc.session); got != tc.want {
			t.Errorf("isX11GNOMEDesktop(%q, %q) = %v, want %v", tc.xdg, tc.session, got, tc.want)
		}
	}

	// 2. scaleAndDPIFromResources parses 240 DPI as scale 2.5.
	if scale, dpi, ok := scaleAndDPIFromResources("Xft.dpi:\t240\n"); !ok || scale != 2.5 || dpi != 240 {
		t.Fatalf("scaleAndDPIFromResources(240) = (%v, %v, %v), want (2.5, 240, true)", scale, dpi, ok)
	}
	if scale, dpi, ok := scaleAndDPIFromResources(""); ok || scale != 1 || dpi != 0 {
		t.Fatalf("scaleAndDPIFromResources(\"\") = (%v, %v, %v), want (1, 0, false)", scale, dpi, ok)
	}

	// 3. xsettingsTextScale prefers Gdk/UnscaledDPI = U / (96*1024), falling back
	// to Xft/DPI when UnscaledDPI is absent.
	gnomeStart := encodeXSettings(binary.LittleEndian,
		xsetting{"Gdk/WindowScalingFactor", int32(2)},
		xsetting{"Gdk/UnscaledDPI", int32(122880)}, // 120 * 1024 -> 1.25
		xsetting{"Xft/DPI", int32(245760)},         // 240 * 1024
	)
	if ts, ok := xsettingsTextScale(gnomeStart); !ok || ts != 1.25 {
		t.Fatalf("xsettingsTextScale(GNOME start) = (%v, %v), want (1.25, true)", ts, ok)
	}
	gnomePrefersUnscaled := encodeXSettings(binary.LittleEndian,
		xsetting{"Gdk/WindowScalingFactor", int32(2)},
		xsetting{"Gdk/UnscaledDPI", int32(122880)}, // U/98304 = 1.25 wins over Xft/DPI=196608
		xsetting{"Xft/DPI", int32(196608)},
	)
	if ts, ok := xsettingsTextScale(gnomePrefersUnscaled); !ok || ts != 1.25 {
		t.Fatalf("xsettingsTextScale(U precedence) = (%v, %v), want (1.25, true)", ts, ok)
	}
	gnomeHot1 := encodeXSettings(binary.LittleEndian,
		xsetting{"Gdk/WindowScalingFactor", int32(2)},
		xsetting{"Gdk/UnscaledDPI", int32(98304)}, // 96 * 1024 -> 1.0
		xsetting{"Xft/DPI", int32(196608)},
	)
	if ts, ok := xsettingsTextScale(gnomeHot1); !ok || ts != 1.0 {
		t.Fatalf("xsettingsTextScale(GNOME hot 1.0) = (%v, %v), want (1.0, true)", ts, ok)
	}

	// 4. Startup divisor B = R / (96 * W): GNOME 240 DPI with W=2 gives B=1.25.
	if b := startupFontScaleDivisor(true, 240, true, gnomeStart); b != 1.25 {
		t.Fatalf("GNOME 240 DPI startupFontScaleDivisor = %v, want 1.25", b)
	}
	// Non-GNOME desktops (KDE, XFCE, MATE, i3) must never apply GNOME divisor (B=1).
	if b := startupFontScaleDivisor(false, 240, true, gnomeStart); b != 1 {
		t.Fatalf("non-GNOME startupFontScaleDivisor = %v, want 1", b)
	}
	// Pure HiDPI without Gdk/WindowScalingFactor or without RESOURCE_MANAGER Xft.dpi -> B=1.
	noWinScale := encodeXSettings(binary.LittleEndian, xsetting{"Xft/DPI", int32(245760)})
	if b := startupFontScaleDivisor(true, 240, true, noWinScale); b != 1 {
		t.Fatalf("missing WindowScalingFactor startupFontScaleDivisor = %v, want 1", b)
	}
	if b := startupFontScaleDivisor(true, 0, false, gnomeStart); b != 1 {
		t.Fatalf("missing RESOURCE_MANAGER Xft.dpi startupFontScaleDivisor = %v, want 1", b)
	}
	if b := startupFontScaleDivisor(true, 240, true, nil); b != 1 {
		t.Fatalf("missing startup XSETTINGS property divisor = %v, want 1", b)
	}
}
