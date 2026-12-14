package ui

import (
	"fmt"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Modifiers is a set of held modifier keys.
type Modifiers uint8

// Modifier keys. ModCmd is the macOS Command key; the "mod" prefix of key
// strings means ModCmd on macOS and ModCtrl elsewhere.
const (
	ModShift Modifiers = 1 << iota
	ModCtrl
	ModAlt
	ModCmd
)

// KeyName is a normalized key name: a single lower-case printable
// character ("a", "1", "/", "ß"), the unshifted one for punctuation, or one
// of the named keys below.
type KeyName string

// Named keys. Printable keys have no constants: use the character itself.
const (
	KeyEnter     KeyName = "enter"
	KeyEscape    KeyName = "escape"
	KeyTab       KeyName = "tab"
	KeyBackspace KeyName = "backspace"
	KeyDelete    KeyName = "delete" // forward delete
	KeyInsert    KeyName = "insert" // not on Mac keyboards
	KeySpace     KeyName = "space"
	KeyLeft      KeyName = "left"
	KeyRight     KeyName = "right"
	KeyUp        KeyName = "up"
	KeyDown      KeyName = "down"
	KeyHome      KeyName = "home"
	KeyEnd       KeyName = "end"
	KeyPageUp    KeyName = "pageup"
	KeyPageDown  KeyName = "pagedown"
	KeyMenu      KeyName = "menu" // context-menu key of PC keyboards
	KeyF1        KeyName = "f1"
	KeyF2        KeyName = "f2"
	KeyF3        KeyName = "f3"
	KeyF4        KeyName = "f4"
	KeyF5        KeyName = "f5"
	KeyF6        KeyName = "f6"
	KeyF7        KeyName = "f7"
	KeyF8        KeyName = "f8"
	KeyF9        KeyName = "f9"
	KeyF10       KeyName = "f10"
	KeyF11       KeyName = "f11"
	KeyF12       KeyName = "f12"
)

// namedKeys holds the named keys and their display labels (macOS, other).
var namedKeys = map[KeyName][2]string{
	KeyEnter: {"↩", "Enter"}, KeyEscape: {"⎋", "Esc"}, KeyTab: {"⇥", "Tab"},
	KeyBackspace: {"⌫", "Backspace"}, KeyDelete: {"⌦", "Delete"}, KeyInsert: {"Insert", "Insert"},
	KeySpace: {"Space", "Space"}, KeyLeft: {"←", "Left"}, KeyRight: {"→", "Right"},
	KeyUp: {"↑", "Up"}, KeyDown: {"↓", "Down"}, KeyHome: {"↖", "Home"}, KeyEnd: {"↘", "End"},
	KeyPageUp: {"⇞", "PgUp"}, KeyPageDown: {"⇟", "PgDn"}, KeyMenu: {"Menu", "Menu"},
	KeyF1: {"F1", "F1"}, KeyF2: {"F2", "F2"}, KeyF3: {"F3", "F3"}, KeyF4: {"F4", "F4"},
	KeyF5: {"F5", "F5"}, KeyF6: {"F6", "F6"}, KeyF7: {"F7", "F7"}, KeyF8: {"F8", "F8"},
	KeyF9: {"F9", "F9"}, KeyF10: {"F10", "F10"}, KeyF11: {"F11", "F11"}, KeyF12: {"F12", "F12"},
}

// validKey reports whether k is a key name that platforms report: a named
// key or a single printable, non-space, lower-case character.
func validKey(k KeyName) bool {
	if _, ok := namedKeys[k]; ok {
		return true
	}
	r, size := utf8.DecodeRuneInString(string(k))
	return size > 0 && size == len(k) && r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) && unicode.ToLower(r) == r
}

// KeyEvent is a key press. Key is a normalized name (see KeyName).
type KeyEvent struct {
	Key    KeyName   // normalized key name
	Text   string    // characters the key produces, if any
	Mods   Modifiers // modifiers held
	Repeat bool      // auto-repeat while the key is held
}

// Keystroke returns the key and modifiers of e.
func (e KeyEvent) Keystroke() Keystroke { return Keystroke{Mods: e.Mods, Key: e.Key} }

// Keystroke is a key with modifiers, such as Command-Shift-K. Mods are the
// modifiers as pressed: "mod" in keystroke strings becomes ModCmd on macOS
// and ModCtrl elsewhere. The zero Keystroke means no keystroke.
type Keystroke struct {
	Mods Modifiers
	Key  KeyName
}

// ParseKeystroke parses a keystroke such as "mod-k", "mod-shift-z",
// "shift-tab", "ctrl--" (Control and the minus key) or "f5". Modifiers are
// mod (Command on macOS, Control elsewhere), ctrl (control), alt (option),
// shift and cmd (command, super); the key is a named key or a single
// printable character, case-insensitively. Write the unshifted character
// with shift ("shift-/", not "?"): keys are named as if unshifted.
func ParseKeystroke(s string) (Keystroke, error) {
	k, err := parseKeystroke(s)
	if err != nil {
		return Keystroke{}, fmt.Errorf("ui: %w", err)
	}
	return k, nil
}

// parseKeystroke is ParseKeystroke with errors not yet prefixed by "ui: ".
func parseKeystroke(s string) (Keystroke, error) {
	var k Keystroke
	in := strings.ToLower(strings.TrimSpace(s))
	var key, mods string
	switch {
	case in == "-":
		key = "-"
	case strings.HasSuffix(in, "--"): // "ctrl--" is the minus key
		key, mods = "-", strings.TrimSuffix(in, "--")
	default:
		i := strings.LastIndex(in, "-")
		key = in[i+1:]
		if i >= 0 {
			mods = in[:i]
		}
	}
	if mods != "" {
		for _, p := range strings.Split(mods, "-") {
			m, ok := parseModifier(p)
			if !ok {
				return Keystroke{}, fmt.Errorf("bad modifier %q in keystroke %q", p, s)
			}
			k.Mods |= m
		}
	}
	k.Key = KeyName(key)
	if validKey(k.Key) {
		return k, nil
	}
	if _, ok := parseModifier(key); ok || key == "" {
		return Keystroke{}, fmt.Errorf("keystroke %q has no key", s)
	}
	return Keystroke{}, fmt.Errorf("unknown key %q in keystroke %q", key, s)
}

func parseModifier(s string) (Modifiers, bool) {
	switch s {
	case "mod":
		return modKey(), true
	case "shift":
		return ModShift, true
	case "ctrl", "control":
		return ModCtrl, true
	case "alt", "option":
		return ModAlt, true
	case "cmd", "command", "super":
		return ModCmd, true
	}
	return 0, false
}

// check reports whether k can be bound: a valid key and known modifiers.
func (k Keystroke) check() error {
	if k.Mods&^(ModShift|ModCtrl|ModAlt|ModCmd) != 0 {
		return fmt.Errorf("keystroke has unknown modifiers %#x", uint8(k.Mods))
	}
	switch {
	case k.Key == "":
		return fmt.Errorf("keystroke has no key")
	case !validKey(k.Key):
		return fmt.Errorf("unknown key %q", string(k.Key))
	}
	return nil
}

// String returns the portable form that ParseKeystroke reads back:
// modifiers in the order mod, ctrl, alt, shift, cmd, with the platform's
// primary modifier written as "mod" ("mod-shift-k" for Command-Shift-K on
// macOS and Control-Shift-K elsewhere). The zero Keystroke gives "".
func (k Keystroke) String() string {
	if k.Key == "" {
		return ""
	}
	var parts []string
	mods := k.Mods
	if p := modKey(); mods&p != 0 {
		parts = append(parts, "mod")
		mods &^= p
	}
	for _, m := range []struct {
		mod  Modifiers
		name string
	}{{ModCtrl, "ctrl"}, {ModAlt, "alt"}, {ModShift, "shift"}, {ModCmd, "cmd"}} {
		if mods&m.mod != 0 {
			parts = append(parts, m.name)
		}
	}
	return strings.Join(append(parts, string(k.Key)), "-")
}

// formatKeystrokeLabel formats k for display using s outside macOS (such as
// "Ctrl+Shift+K") and standard symbols ("⇧⌘K") on macOS.
func formatKeystrokeLabel(k Keystroke, s *Strings, mac bool) string {
	if k.Key == "" {
		return ""
	}
	if s == nil {
		s = &defaultStringsValue
	}
	if mac {
		key := strings.ToUpper(string(k.Key))
		if nm, ok := namedKeys[k.Key]; ok {
			key = nm[0]
		}
		var b strings.Builder
		for _, m := range []struct {
			mod Modifiers
			sym string
		}{{ModCtrl, "⌃"}, {ModAlt, "⌥"}, {ModShift, "⇧"}, {ModCmd, "⌘"}} {
			if k.Mods&m.mod != 0 {
				b.WriteString(m.sym)
			}
		}
		b.WriteString(key)
		return b.String()
	}
	key := s.KeyNames[k.Key]
	if key == "" {
		if nm, ok := namedKeys[k.Key]; ok {
			key = nm[1]
		} else {
			key = strings.ToUpper(string(k.Key))
		}
	}
	var b strings.Builder
	for _, m := range []struct {
		mod   Modifiers
		label string
	}{
		{ModCtrl, s.ModifierControl},
		{ModAlt, s.ModifierAlt},
		{ModShift, s.ModifierShift},
		{ModCmd, s.ModifierSuper},
	} {
		if k.Mods&m.mod != 0 {
			b.WriteString(m.label)
			b.WriteByte('+')
		}
	}
	b.WriteString(key)
	return b.String()
}

// MarshalText implements encoding.TextMarshaler with String.
func (k Keystroke) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler with ParseKeystroke;
// empty text gives the zero Keystroke.
func (k *Keystroke) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*k = Keystroke{}
		return nil
	}
	v, err := ParseKeystroke(string(text))
	if err != nil {
		return err
	}
	*k = v
	return nil
}

// Bind binds k to call. A binding with an unknown key or modifiers, or
// without an action, never fires: App.BindKeys and SetKeyBindings report it.
func (k Keystroke) Bind(call ActionCall) KeyBinding { return KeyBinding{keys: k, call: call} }

// KeyBinding maps a keystroke to an action.
type KeyBinding struct {
	keys Keystroke
	call ActionCall
	err  error // the keystroke string did not parse (Key)
}

// Keystroke returns the bound keystroke (zero if it did not parse).
func (b KeyBinding) Keystroke() Keystroke { return b.keys }

// Action returns the bound action.
func (b KeyBinding) Action() ActionCall { return b.call }

// validate reports why b can never fire, or nil.
func (b KeyBinding) validate() error {
	switch {
	case b.err != nil:
		return b.err
	case b.call == nil:
		return fmt.Errorf("ui: key binding %q has no action", b.keys.String())
	}
	if err := b.keys.check(); err != nil {
		return fmt.Errorf("ui: key binding for %s: %w", b.call.Name(), err)
	}
	return nil
}

// Key binds a keystroke such as "mod-n", "shift-tab" or "enter" to call
// (see ParseKeystroke). A malformed keystroke or unknown key gives a
// binding that never fires: App.BindKeys and SetKeyBindings report it.
func Key(keys string, call ActionCall) KeyBinding {
	k, err := parseKeystroke(keys)
	if err != nil {
		what := "key binding"
		if call != nil {
			what += " for " + call.Name()
		}
		return KeyBinding{call: call, err: fmt.Errorf("ui: %s: %w", what, err)}
	}
	return KeyBinding{keys: k, call: call}
}

// modKey is the platform's primary shortcut modifier.
func modKey() Modifiers {
	if runtime.GOOS == "darwin" {
		return ModCmd
	}
	return ModCtrl
}

// macTextKeys selects the macOS text key bindings (NSStandardKeyBindings)
// for Home and End: they scroll to the text's ends without moving the
// caret, and with Shift select to there. Elsewhere they move the caret to
// the line's ends, and Control-Home and Control-End to the text's ends.
// Tests switch it.
var macTextKeys = runtime.GOOS == "darwin"

// wordMod is the modifier of word-wise caret movement and deletion
// (Option on macOS, Control elsewhere).
func wordMod() Modifiers {
	if runtime.GOOS == "darwin" {
		return ModAlt
	}
	return ModCtrl
}
