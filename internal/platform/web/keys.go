package web

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/platform"
)

var namedKeys = map[string]string{
	" ":           "space",
	"Enter":       "enter",
	"Escape":      "escape",
	"Esc":         "escape",
	"Tab":         "tab",
	"Backspace":   "backspace",
	"Delete":      "delete",
	"Del":         "delete",
	"Insert":      "insert",
	"ArrowLeft":   "left",
	"Left":        "left",
	"ArrowRight":  "right",
	"Right":       "right",
	"ArrowUp":     "up",
	"Up":          "up",
	"ArrowDown":   "down",
	"Down":        "down",
	"Home":        "home",
	"End":         "end",
	"PageUp":      "pageup",
	"PageDown":    "pagedown",
	"ContextMenu": "menu",
	"F1":          "f1",
	"F2":          "f2",
	"F3":          "f3",
	"F4":          "f4",
	"F5":          "f5",
	"F6":          "f6",
	"F7":          "f7",
	"F8":          "f8",
	"F9":          "f9",
	"F10":         "f10",
	"F11":         "f11",
	"F12":         "f12",
}

var numpadOperators = map[string]string{
	"NumpadEnter":    "enter",
	"NumpadAdd":      "+",
	"NumpadSubtract": "-",
	"NumpadMultiply": "*",
	"NumpadDivide":   "/",
}

var ansiCodePunctuation = map[string]string{
	"Minus":         "-",
	"Equal":         "=",
	"BracketLeft":   "[",
	"BracketRight":  "]",
	"Backslash":     "\\",
	"IntlBackslash": "\\",
	"Semicolon":     ";",
	"Quote":         "'",
	"Backquote":     "`",
	"Comma":         ",",
	"Period":        ".",
	"Slash":         "/",
	"NumpadDecimal": ".",
}

var ignoredKeys = map[string]bool{
	"Process":      true,
	"Dead":         true,
	"Unidentified": true,
	"Clear":        true,
	"Shift":        true,
	"Control":      true,
	"Alt":          true,
	"Meta":         true,
	"AltGraph":     true,
	"CapsLock":     true,
	"NumLock":      true,
	"ScrollLock":   true,
	"OS":           true,
	"F13":          true,
	"F14":          true,
	"F15":          true,
	"F16":          true,
	"F17":          true,
	"F18":          true,
	"F19":          true,
	"F20":          true,
	"F21":          true,
	"F22":          true,
	"F23":          true,
	"F24":          true,
}

func isControlRune(r rune) bool {
	return r < 0x20 || (r >= 0x7f && r < 0xa0)
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func lowerASCIIByte(b byte) string {
	if b >= 'A' && b <= 'Z' {
		b += 'a' - 'A'
	}
	return string(b)
}

func keyText(rawKey string) string {
	if rawKey == "" {
		return ""
	}
	r, size := utf8.DecodeRuneInString(rawKey)
	if size != len(rawKey) || isControlRune(r) {
		return ""
	}
	return rawKey
}

func keyFromCode(code string) string {
	if len(code) == 4 && strings.HasPrefix(code, "Key") && code[3] >= 'A' && code[3] <= 'Z' {
		return lowerASCIIByte(code[3])
	}
	if len(code) == 6 && strings.HasPrefix(code, "Digit") && code[5] >= '0' && code[5] <= '9' {
		return string(code[5])
	}
	if len(code) == 7 && strings.HasPrefix(code, "Numpad") && code[6] >= '0' && code[6] <= '9' {
		return string(code[6])
	}
	return ansiCodePunctuation[code]
}

func normalizeKeyName(rawKey, code string, mods platform.Modifiers, isMac, altGraph bool) string {
	if name, ok := namedKeys[rawKey]; ok {
		return name
	}
	if op, ok := numpadOperators[code]; ok {
		return op
	}
	if len(rawKey) == 1 && rawKey[0] >= 0x21 && rawKey[0] <= 0x7e {
		b := rawKey[0]
		if isASCIILetter(b) {
			if !(isMac && mods&platform.ModAlt != 0) {
				return lowerASCIIByte(b)
			}
		} else if mods&(platform.ModShift|platform.ModAlt) == 0 && !altGraph {
			return rawKey
		}
	}
	return keyFromCode(code)
}

// shortcutLetter mirrors host.mjs shortcutLetter so Dvorak unshifted
// punctuation (such as Mod+;) never diverges between browser preventDefault
// and Go KeyEvent.Key routing.
func shortcutLetter(rawKey, code string, mods platform.Modifiers, isMac, altGraph bool) string {
	if rawKey == "Spacebar" {
		rawKey = " "
	}
	if len(rawKey) == 1 && rawKey[0] >= 0x21 && rawKey[0] <= 0x7e {
		b := rawKey[0]
		if isASCIILetter(b) {
			if !(isMac && mods&platform.ModAlt != 0) {
				return lowerASCIIByte(b)
			}
		} else if mods&(platform.ModShift|platform.ModAlt) == 0 && !altGraph {
			return ""
		}
	}
	if len(code) == 4 && strings.HasPrefix(code, "Key") && code[3] >= 'A' && code[3] <= 'Z' {
		return lowerASCIIByte(code[3])
	}
	return ""
}

func textInputCandidate(text string, mods platform.Modifiers, isMac bool) bool {
	if text == "" {
		return false
	}
	mask := platform.ModCtrl | platform.ModAlt | platform.ModCmd
	if isMac {
		mask = platform.ModCtrl | platform.ModCmd
	}
	return mods&mask == 0
}

// translateKey converts a decoded MsgKey wire message into a platform.KeyEvent.
// It returns ok == false for composing keys, isolated modifiers, lock keys,
// Clear, F13..F24, and keys that yield neither a normalized name nor text.
func translateKey(msg ControlMessage, at time.Time) (platform.KeyEvent, bool) {
	if msg.KeyComposing || ignoredKeys[msg.Key] {
		return platform.KeyEvent{}, false
	}
	mods := msg.Mods
	if msg.KeyAltGraph {
		mods &^= platform.ModCtrl | platform.ModAlt
	}
	rawKey := msg.Key
	if rawKey == "Spacebar" {
		rawKey = " "
	}
	var text string
	if msg.KeyDown {
		text = keyText(rawKey)
	}
	normKey := normalizeKeyName(rawKey, msg.KeyCode, mods, msg.KeyIsMac, msg.KeyAltGraph)
	if normKey == "" && text == "" {
		return platform.KeyEvent{}, false
	}
	return platform.KeyEvent{
		Down:               msg.KeyDown,
		Key:                normKey,
		Text:               text,
		Mods:               mods,
		Repeat:             msg.KeyRepeat,
		TextInputCandidate: textInputCandidate(text, mods, msg.KeyIsMac),
		Time:               at,
	}, true
}
