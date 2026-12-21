package linuxwpe

import (
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// WPE modifier bitmask values (WPEModifiers in wpe/WPEEvent.h).
const (
	wpeModCtrl    uint32 = 1 << 0
	wpeModShift   uint32 = 1 << 1
	wpeModAlt     uint32 = 1 << 2
	wpeModMeta    uint32 = 1 << 3
	wpeModButton1 uint32 = 1 << 8
	wpeModButton2 uint32 = 1 << 9
	wpeModButton3 uint32 = 1 << 10
)

// WPE pointer button constants (wpe/WPEEvent.h and X11/Wayland mouse button numbers).
const (
	wpeButtonPrimary   uint32 = 1
	wpeButtonMiddle    uint32 = 2
	wpeButtonSecondary uint32 = 3
	wpeButtonBack      uint32 = 8
	wpeButtonForward   uint32 = 9
)

// MapCursorName maps CSS / XCursor cursor names delivered by
// WPEViewClass.set_cursor_from_name to platform.Cursor.
func MapCursorName(name string) platform.Cursor {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "pointer", "hand", "hand1", "hand2":
		return platform.CursorPointer
	case "text", "vertical-text", "xterm", "ibeam":
		return platform.CursorText
	case "ew-resize", "col-resize", "e-resize", "w-resize", "sb_h_double_arrow", "left_side", "right_side":
		return platform.CursorResizeEW
	case "ns-resize", "row-resize", "n-resize", "s-resize", "sb_v_double_arrow", "top_side", "bottom_side":
		return platform.CursorResizeNS
	case "grab", "openhand":
		return platform.CursorGrab
	case "grabbing", "closedhand", "move", "all-scroll", "fleur":
		return platform.CursorGrabbing
	default:
		return platform.CursorDefault
	}
}

// MapButton converts platform.PointerButton to WPE button numbers (1=primary,
// 2=middle, 3=secondary, 8=back, 9=forward, 0=none).
func MapButton(b platform.PointerButton) uint32 {
	switch b {
	case platform.PointerButtonPrimary:
		return wpeButtonPrimary
	case platform.PointerButtonMiddle:
		return wpeButtonMiddle
	case platform.PointerButtonSecondary:
		return wpeButtonSecondary
	case platform.PointerButtonBack:
		return wpeButtonBack
	case platform.PointerButtonForward:
		return wpeButtonForward
	default:
		return 0
	}
}

// ButtonModifierBit returns the WPEModifiers pointer-button mask bit for b.
func ButtonModifierBit(b platform.PointerButton) uint32 {
	switch b {
	case platform.PointerButtonPrimary:
		return wpeModButton1
	case platform.PointerButtonMiddle:
		return wpeModButton2
	case platform.PointerButtonSecondary:
		return wpeModButton3
	default:
		return 0
	}
}

// ButtonModifierMask derives the WPEModifiers pointer-button mask bits from held.
func ButtonModifierMask(held platform.PointerButtons) uint32 {
	var out uint32
	if held.Has(platform.PointerButtonPrimary) {
		out |= wpeModButton1
	}
	if held.Has(platform.PointerButtonMiddle) {
		out |= wpeModButton2
	}
	if held.Has(platform.PointerButtonSecondary) {
		out |= wpeModButton3
	}
	return out
}

// MapModifiers converts platform.Modifiers and held WPE pointer button bits into WPEModifiers.
func MapModifiers(mods platform.Modifiers, buttonBits uint32) uint32 {
	var out uint32
	if mods&platform.ModCtrl != 0 {
		out |= wpeModCtrl
	}
	if mods&platform.ModShift != 0 {
		out |= wpeModShift
	}
	if mods&platform.ModAlt != 0 {
		out |= wpeModAlt
	}
	if mods&platform.ModCmd != 0 {
		out |= wpeModMeta
	}
	return out | buttonBits
}

// ScrollDeltas converts a platform.ScrollEvent (where positive DY scrolls down)
// into WPEEventScroll parameters (where negative dy scrolls down).
func ScrollDeltas(ev platform.ScrollEvent) (dx, dy float64, precise, isStop bool) {
	isStop = ev.Phase == platform.ScrollEnd || ev.Phase == platform.ScrollMomentumEnd
	// platform.ScrollEvent carries logical pixel deltas for both wheels and
	// touchpads; passing precise=true instructs WPE to apply pixel deltas directly.
	return -float64(ev.DX), -float64(ev.DY), true, isStop
}

// OriginFromURL derives the serialized security origin ("http://host[:port]" or
// "https://host[:port]", stripping default ports, or "null" for opaque/non-HTTP
// origins) matching darwin's webOrigin formatting.
func OriginFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "null"
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if (scheme != "http" && scheme != "https") || host == "" {
		return "null"
	}
	port := u.Port()
	if port != "" && !(scheme == "http" && port == "80") && !(scheme == "https" && port == "443") {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return "null"
		}
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

type keySpec struct {
	keyval  uint32 // X11 / WPE keysym
	keycode uint32 // XKB keycode (Linux evdev + 8)
}

var namedKeySpecs = map[string]keySpec{
	"backspace": {0xff08, 22},
	"tab":       {0xff09, 23},
	"enter":     {0xff0d, 36},
	"escape":    {0xff1b, 9},
	"space":     {0x0020, 65},
	"delete":    {0xffff, 119},
	"insert":    {0xff63, 118},
	"home":      {0xff50, 110},
	"end":       {0xff57, 115},
	"pageup":    {0xff55, 112},
	"pagedown":  {0xff56, 117},
	"left":      {0xff51, 113},
	"up":        {0xff52, 111},
	"right":     {0xff53, 114},
	"down":      {0xff54, 116},
	"menu":      {0xff67, 135},
	"shift":     {0xffe1, 50},
	"ctrl":      {0xffe3, 37},
	"alt":       {0xffe9, 64},
	"cmd":       {0xffeb, 133},
	"capslock":  {0xffe5, 66},
	"f1":        {0xffbe, 67},
	"f2":        {0xffbf, 68},
	"f3":        {0xffc0, 69},
	"f4":        {0xffc1, 70},
	"f5":        {0xffc2, 71},
	"f6":        {0xffc3, 72},
	"f7":        {0xffc4, 73},
	"f8":        {0xffc5, 74},
	"f9":        {0xffc6, 75},
	"f10":       {0xffc7, 76},
	"f11":       {0xffc8, 95},
	"f12":       {0xffc9, 96},
}

// US-QWERTY XKB keycodes (evdev + 8) for ASCII unshifted keys.
var asciiKeycodes = map[byte]uint32{
	'1': 10, '2': 11, '3': 12, '4': 13, '5': 14,
	'6': 15, '7': 16, '8': 17, '9': 18, '0': 19,
	'-': 20, '=': 21,
	'q': 24, 'w': 25, 'e': 26, 'r': 27, 't': 28,
	'y': 29, 'u': 30, 'i': 31, 'o': 32, 'p': 33,
	'[': 34, ']': 35,
	'a': 38, 's': 39, 'd': 40, 'f': 41, 'g': 42,
	'h': 43, 'j': 44, 'k': 45, 'l': 46, ';': 47, '\'': 48, '`': 49,
	'\\': 51,
	'z':  52, 'x': 53, 'c': 54, 'v': 55, 'b': 56,
	'n': 57, 'm': 58, ',': 59, '.': 60, '/': 61,
	' ': 65,
}

// MapKeyToKeysym maps a normalized platform.KeyEvent to an X11/WPE keysym and
// XKB hardware keycode. Returns ok=false if the event has no representable key.
func MapKeyToKeysym(key, text string, mods platform.Modifiers) (keyval, keycode uint32, ok bool) {
	if spec, found := namedKeySpecs[key]; found {
		kv := spec.keyval
		// Shift+Tab uses ISO_Left_Tab in XKB/WPE.
		if key == "tab" && mods&platform.ModShift != 0 {
			kv = 0xfe20
		}
		return kv, spec.keycode, true
	}

	// Derive hardware keycode from unshifted ASCII key name when available.
	if len(key) == 1 {
		b := key[0]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		keycode = asciiKeycodes[b]
	}

	// Prefer produced printable text for the keysym so Shift+letter / Shift+digit /
	// non-US keyboard layouts produce the exact character in DOM inputs.
	if text != "" {
		r, n := utf8.DecodeRuneInString(text)
		if n == len(text) && r != utf8.RuneError && r >= 0x20 {
			return runeToKeysym(r), keycode, true
		}
	}

	if len(key) == 1 {
		r := rune(key[0])
		if r >= 0x20 && r <= 0x7e {
			if mods&platform.ModShift != 0 && r >= 'a' && r <= 'z' {
				r = unicode.ToUpper(r)
			}
			return uint32(r), keycode, true
		}
	}

	if r, n := utf8.DecodeRuneInString(key); n == len(key) && r != utf8.RuneError && r >= 0x20 {
		return runeToKeysym(r), keycode, true
	}
	return 0, 0, false
}

func runeToKeysym(r rune) uint32 {
	if r >= 0x20 && r <= 0x7e {
		return uint32(r)
	}
	if r >= 0xa0 && r <= 0xff {
		return uint32(r)
	}
	// X11 Unicode keysym convention: 0x01000000 | Unicode code point.
	return 0x01000000 | uint32(r)
}

// UTF8ByteToRuneOffset converts a byte offset in s to a clamped Unicode rune
// index for WebKitInputMethodContext::get_preedit.
func UTF8ByteToRuneOffset(s string, byteOff int) uint32 {
	if byteOff <= 0 {
		return 0
	}
	if byteOff >= len(s) {
		return uint32(utf8.RuneCountInString(s))
	}
	for byteOff > 0 && !utf8.RuneStart(s[byteOff]) {
		byteOff--
	}
	return uint32(utf8.RuneCountInString(s[:byteOff]))
}

// IsPasteKey reports whether ev is a standard Linux paste key chord (Ctrl+V or
// Shift+Insert) on key press so external clipboard text is synced into WPE
// immediately before WebKit handles the paste.
func IsPasteKey(ev platform.KeyEvent) bool {
	if !ev.Down {
		return false
	}
	k := strings.ToLower(ev.Key)
	if k == "v" && ev.Mods == platform.ModCtrl {
		return true
	}
	if k == "insert" && ev.Mods == platform.ModShift {
		return true
	}
	return false
}

// CleanMenuMnemonic strips GTK/WebKit accelerator underscores ("_Copy" -> "Copy",
// "__literal" -> "_literal") for display in ambi's self-drawn popup menus.
func CleanMenuMnemonic(s string) string {
	if !strings.ContainsRune(s, '_') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '_' {
			if i+1 < len(s) && s[i+1] == '_' {
				b.WriteByte('_')
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
