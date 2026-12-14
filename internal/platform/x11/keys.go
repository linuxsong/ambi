package x11

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// X11 modifier state bits (X.h).
const (
	stateShift   = 1 << 0
	stateControl = 1 << 2
	stateMod1    = 1 << 3 // Alt on standard keymaps
	stateMod4    = 1 << 6 // Super
)

// modifiersFromState maps an X event state to platform modifiers. Super maps
// to ModCmd ("cmd"/"super" in ui keystrokes); Lock, Num Lock and AltGr are
// not shortcut modifiers and are ignored.
func modifiersFromState(state uint32) platform.Modifiers {
	var m platform.Modifiers
	if state&stateShift != 0 {
		m |= platform.ModShift
	}
	if state&stateControl != 0 {
		m |= platform.ModCtrl
	}
	if state&stateMod1 != 0 {
		m |= platform.ModAlt
	}
	if state&stateMod4 != 0 {
		m |= platform.ModCmd
	}
	return m
}

// Keysyms (keysymdef.h) that need explicit handling.
const (
	xkBackSpace   = 0xff08
	xkTab         = 0xff09
	xkReturn      = 0xff0d
	xkEscape      = 0xff1b
	xkDelete      = 0xffff
	xkHome        = 0xff50
	xkLeft        = 0xff51
	xkUp          = 0xff52
	xkRight       = 0xff53
	xkDown        = 0xff54
	xkPageUp      = 0xff55
	xkPageDown    = 0xff56
	xkEnd         = 0xff57
	xkInsert      = 0xff63
	xkMenu        = 0xff67
	xkISOLeftTab  = 0xfe20
	xkKPSpace     = 0xff80
	xkKPTab       = 0xff89
	xkKPEnter     = 0xff8d
	xkKPHome      = 0xff95
	xkKPLeft      = 0xff96
	xkKPUp        = 0xff97
	xkKPRight     = 0xff98
	xkKPDown      = 0xff99
	xkKPPageUp    = 0xff9a
	xkKPPageDown  = 0xff9b
	xkKPEnd       = 0xff9c
	xkKPInsert    = 0xff9e
	xkKPDelete    = 0xff9f
	xkKPMultiply  = 0xffaa
	xkKPAdd       = 0xffab
	xkKPSeparator = 0xffac
	xkKPSubtract  = 0xffad
	xkKPDecimal   = 0xffae
	xkKPDivide    = 0xffaf
	xkKP0         = 0xffb0
	xkKP9         = 0xffb9
	xkKPEqual     = 0xffbd
	xkF1          = 0xffbe
	xkF12         = 0xffc9
)

var specialKeyNames = map[uint32]string{
	xkBackSpace: "backspace", xkTab: "tab", xkISOLeftTab: "tab", xkKPTab: "tab",
	xkReturn: "enter", xkKPEnter: "enter", xkEscape: "escape",
	xkDelete: "delete", xkKPDelete: "delete", xkInsert: "insert", xkKPInsert: "insert",
	xkHome: "home", xkKPHome: "home", xkEnd: "end", xkKPEnd: "end",
	xkLeft: "left", xkKPLeft: "left", xkRight: "right", xkKPRight: "right",
	xkUp: "up", xkKPUp: "up", xkDown: "down", xkKPDown: "down",
	xkPageUp: "pageup", xkKPPageUp: "pageup", xkPageDown: "pagedown", xkKPPageDown: "pagedown",
	xkKPSpace: "space", xkMenu: "menu",
}

// keypadRunes are the characters of keypad keysyms that produce text.
var keypadRunes = map[uint32]rune{
	xkKPSpace: ' ', xkKPMultiply: '*', xkKPAdd: '+', xkKPSeparator: ',',
	xkKPSubtract: '-', xkKPDecimal: '.', xkKPDivide: '/', xkKPEqual: '=',
}

func isKeypadKeysym(sym uint32) bool { return sym >= 0xff80 && sym <= 0xffbd }

// isModifierKeysym reports keys that only change modifier or lock state.
// They produce no KeyEvent; their effect is visible in event Mods.
func isModifierKeysym(sym uint32) bool {
	return (sym >= 0xffe1 && sym <= 0xffee) || // Shift, Control, Caps/Shift Lock, Meta, Alt, Super, Hyper
		sym == 0xff7e || sym == 0xff7f || // Mode_switch, Num_Lock
		(sym >= 0xfe01 && sym <= 0xfe13) // ISO_Lock .. ISO_Level5_Lock, group shifts
}

// keysymRune returns the character a keysym stands for, or 0.
func keysymRune(sym uint32) rune {
	switch {
	case sym >= 0x20 && sym <= 0x7e, sym >= 0xa0 && sym <= 0xff:
		return rune(sym) // ASCII and Latin-1 keysyms equal their code points
	case sym >= 0x01000100 && sym <= 0x0110ffff:
		return rune(sym - 0x01000000) // Unicode keysyms
	case sym >= xkKP0 && sym <= xkKP9:
		return rune('0' + sym - xkKP0)
	}
	return keypadRunes[sym]
}

// keysymName returns the normalized KeyEvent name of a single keysym.
func keysymName(sym uint32) string {
	if n, ok := specialKeyNames[sym]; ok {
		return n
	}
	if sym >= xkF1 && sym <= xkF12 {
		return "f" + strconv.Itoa(int(sym-xkF1+1))
	}
	r := keysymRune(sym)
	if r == ' ' {
		return "space"
	}
	if r == 0 || !unicode.IsPrint(r) {
		return ""
	}
	return string(unicode.ToLower(r))
}

// keyName names a key from the active layout's unshifted keysym
// (so shift-1 is "1") and the effective keysym after
// modifiers. Keypad keys use the effective keysym so Num Lock is honored.
func keyName(base, effective uint32) string {
	if isKeypadKeysym(base) && isKeypadKeysym(effective) {
		base = effective
	}
	if n := keysymName(base); n != "" {
		return n
	}
	return keysymName(effective)
}

// nameFromText derives a key name from produced text when the keysym is
// unknown (e.g. legacy non-Latin keysyms): the lower-cased single character.
func nameFromText(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 || size != len(text) || r == utf8.RuneError || !unicode.IsPrint(r) || unicode.IsSpace(r) {
		return ""
	}
	return string(unicode.ToLower(r))
}

func isControlRune(r rune) bool { return r < 0x20 || (r >= 0x7f && r < 0xa0) }

// sanitizeText drops control characters (Return's "\r", Ctrl-letter codes,
// Delete, ...) so only insertable text reaches KeyEvent.Text and
// Handler.Text. Invalid UTF-8 becomes U+FFFD.
func sanitizeText(s string) string {
	clean := utf8.ValidString(s)
	for _, r := range s {
		if isControlRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isControlRune(r) {
			return -1
		}
		return r
	}, s)
}
