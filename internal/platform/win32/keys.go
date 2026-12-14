package win32

import (
	"strconv"
	"unicode"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

// Virtual-key codes (WinUser.h) that need explicit handling.
const (
	vkBack      = 0x08
	vkTab       = 0x09
	vkClear     = 0x0c
	vkReturn    = 0x0d
	vkShift     = 0x10
	vkControl   = 0x11
	vkMenu      = 0x12 // Alt
	vkPause     = 0x13
	vkCapital   = 0x14
	vkEscape    = 0x1b
	vkSpace     = 0x20
	vkPrior     = 0x21
	vkNext      = 0x22
	vkEnd       = 0x23
	vkHome      = 0x24
	vkLeft      = 0x25
	vkUp        = 0x26
	vkRight     = 0x27
	vkDown      = 0x28
	vkInsert    = 0x2d
	vkDelete    = 0x2e
	vkLWin      = 0x5b
	vkRWin      = 0x5c
	vkApps      = 0x5d
	vkNumpad0   = 0x60
	vkNumpad9   = 0x69
	vkMultiply  = 0x6a
	vkAdd       = 0x6b
	vkSeparator = 0x6c
	vkSubtract  = 0x6d
	vkDecimal   = 0x6e
	vkDivide    = 0x6f
	vkF1        = 0x70
	vkF4        = 0x73
	vkF10       = 0x79
	vkF12       = 0x7b
	vkNumLock   = 0x90
	vkScroll    = 0x91
	vkLShift    = 0xa0
	vkRShift    = 0xa1
	vkLControl  = 0xa2
	vkRControl  = 0xa3
	vkLMenu     = 0xa4
	vkRMenu     = 0xa5
	vkProcess   = 0xe5 // the key went to the input method
	vkPacket    = 0xe7 // a character injected by SendInput(KEYEVENTF_UNICODE)
)

var vkNames = map[uint32]string{
	vkBack: "backspace", vkTab: "tab", vkReturn: "enter", vkEscape: "escape",
	vkSpace: "space", vkPrior: "pageup", vkNext: "pagedown", vkEnd: "end", vkHome: "home",
	vkLeft: "left", vkUp: "up", vkRight: "right", vkDown: "down",
	vkInsert: "insert", vkDelete: "delete", vkApps: "menu",
	vkMultiply: "*", vkAdd: "+", vkSeparator: ",", vkSubtract: "-", vkDecimal: ".", vkDivide: "/",
}

// isModifierVK reports keys that only change modifier or lock state. They
// produce no KeyEvent; their effect is visible in event Mods.
func isModifierVK(vk uint32) bool {
	switch vk {
	case vkShift, vkControl, vkMenu, vkCapital, vkLWin, vkRWin, vkNumLock, vkScroll,
		vkLShift, vkRShift, vkLControl, vkRControl, vkLMenu, vkRMenu:
		return true
	}
	return false
}

// keyName returns the normalized KeyEvent name of virtual key vk. Letters
// and digits come from the virtual key, so shortcuts keep their names on
// any layout (as Windows applications do); keypad keys name the digit or
// operator they type with Num Lock on and the navigation key otherwise.
// Other keys are named by the unshifted character they type, which toChar
// returns (MapVirtualKeyW with MAPVK_VK_TO_CHAR: upper-case letters, bit
// 31 set for dead keys, 0 for none).
func keyName(vk uint32, toChar func(vk uint32) uint32) string {
	if n, ok := vkNames[vk]; ok {
		return n
	}
	switch {
	case vk >= 'A' && vk <= 'Z':
		return string(rune(vk - 'A' + 'a'))
	case vk >= '0' && vk <= '9':
		return string(rune(vk))
	case vk >= vkNumpad0 && vk <= vkNumpad9:
		return string(rune(vk - vkNumpad0 + '0'))
	case vk >= vkF1 && vk <= vkF12:
		return "f" + strconv.Itoa(int(vk-vkF1+1))
	case vk == vkProcess || vk == vkPacket || isModifierVK(vk):
		return ""
	}
	if toChar == nil {
		return ""
	}
	r := rune(toChar(vk) & 0xffff)
	if r == ' ' {
		return "space"
	}
	if r == 0 || !unicode.IsPrint(r) {
		return ""
	}
	return string(unicode.ToLower(r))
}

// nameFromText derives a key name from produced text when the virtual key
// has none: the lower-cased single character.
func nameFromText(text string) string {
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 || size != len(text) || r == utf8.RuneError || !unicode.IsPrint(r) || unicode.IsSpace(r) {
		return ""
	}
	return string(unicode.ToLower(r))
}

// modifiers maps the keyboard state to platform modifiers; down reports
// whether a virtual key is held (GetKeyState). The Windows keys map to
// ModCmd ("cmd"/"super" in ui keystrokes). AltGr arrives as right Alt
// plus a synthesized left Ctrl; while altGr is set those two do not count,
// so AltGr+key types text instead of looking like Ctrl+Alt+key.
func modifiers(down func(vk uint32) bool, altGr bool) platform.Modifiers {
	var m platform.Modifiers
	if down(vkShift) {
		m |= platform.ModShift
	}
	if altGr {
		if down(vkRControl) {
			m |= platform.ModCtrl
		}
		if down(vkLMenu) {
			m |= platform.ModAlt
		}
	} else {
		if down(vkControl) {
			m |= platform.ModCtrl
		}
		if down(vkMenu) {
			m |= platform.ModAlt
		}
	}
	if down(vkLWin) || down(vkRWin) {
		m |= platform.ModCmd
	}
	return m
}
