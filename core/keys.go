package core

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

// KeyName is a normalized key name: a single lower-case printable character
// (such as "a", "1", or "/"), unshifted for punctuation, or one of the named
// keys below.
type KeyName string

// Named key constants. Printable keys use their lower-case character string.
const (
	KeyEnter     KeyName = "enter"
	KeyEscape    KeyName = "escape"
	KeyTab       KeyName = "tab"
	KeyBackspace KeyName = "backspace"
	KeyDelete    KeyName = "delete" // forward delete
	KeyInsert    KeyName = "insert"
	KeySpace     KeyName = "space"
	KeyLeft      KeyName = "left"
	KeyRight     KeyName = "right"
	KeyUp        KeyName = "up"
	KeyDown      KeyName = "down"
	KeyHome      KeyName = "home"
	KeyEnd       KeyName = "end"
	KeyPageUp    KeyName = "pageup"
	KeyPageDown  KeyName = "pagedown"
	KeyMenu      KeyName = "menu"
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

var namedKeys = map[KeyName]struct{}{
	KeyEnter: {}, KeyEscape: {}, KeyTab: {}, KeyBackspace: {},
	KeyDelete: {}, KeyInsert: {}, KeySpace: {},
	KeyLeft: {}, KeyRight: {}, KeyUp: {}, KeyDown: {},
	KeyHome: {}, KeyEnd: {}, KeyPageUp: {}, KeyPageDown: {},
	KeyMenu: {},
	KeyF1:   {}, KeyF2: {}, KeyF3: {}, KeyF4: {}, KeyF5: {}, KeyF6: {},
	KeyF7: {}, KeyF8: {}, KeyF9: {}, KeyF10: {}, KeyF11: {}, KeyF12: {},
}

func validKey(k KeyName) bool {
	if _, ok := namedKeys[k]; ok {
		return true
	}
	r, size := utf8.DecodeRuneInString(string(k))
	return size > 0 && size == len(k) && r != utf8.RuneError &&
		unicode.IsPrint(r) && !unicode.IsSpace(r) && unicode.ToLower(r) == r
}

// KeyEvent describes a key press delivered along the active dispatch path.
// Target is the NodeID currently receiving the event as it bubbles.
type KeyEvent struct {
	Key       KeyName
	Text      string
	Modifiers Modifiers
	Repeat    bool
	Target    NodeID
}

// Keystroke returns the normalized key and held modifiers of e.
func (e KeyEvent) Keystroke() Keystroke {
	return Keystroke{Modifiers: e.Modifiers, Key: e.Key}
}

// KeyHandler handles a KeyEvent and returns true to stop propagation.
type KeyHandler func(cx *Cx, ev KeyEvent) bool

// Keystroke pairs a normalized key name with held modifiers.
// The zero Keystroke represents no keystroke.
type Keystroke struct {
	Modifiers Modifiers
	Key       KeyName
}

// ParseKeystroke parses a keystroke string such as "mod-k", "mod-shift-z",
// "shift-tab", "ctrl--" (Control and minus), or "f5".
func ParseKeystroke(s string) (Keystroke, error) {
	k, err := parseKeystrokeForOS(s, runtime.GOOS)
	if err != nil {
		return Keystroke{}, fmt.Errorf("core: %w", err)
	}
	return k, nil
}

func parseKeystroke(s string) (Keystroke, error) {
	return parseKeystrokeForOS(s, runtime.GOOS)
}

func parseKeystrokeForOS(s, goos string) (Keystroke, error) {
	trimmed := strings.TrimSpace(s)
	var mods, key string
	hasMods := false
	switch {
	case trimmed == "-":
		key = "-"
	case strings.HasSuffix(trimmed, "--"):
		key = "-"
		mods = strings.TrimSuffix(trimmed, "--")
		hasMods = true
	default:
		if before, after, ok := strings.CutLast(trimmed, "-"); ok {
			mods = before
			key = after
			hasMods = true
		} else {
			key = trimmed
		}
	}

	var k Keystroke
	if hasMods {
		// SplitSeq preserves empty segments so "--", "-a", and "ctrl--a" fail.
		for part := range strings.SplitSeq(mods, "-") {
			m, ok := parseModifierForOS(strings.ToLower(part), goos)
			if !ok {
				return Keystroke{}, fmt.Errorf("bad modifier %q in keystroke %q", part, s)
			}
			k.Modifiers |= m
		}
	}

	lowerKey := strings.ToLower(key)
	if _, ok := namedKeys[KeyName(lowerKey)]; ok {
		k.Key = KeyName(lowerKey)
		return k, nil
	}
	// Decode the original key string before case folding so single runes like 'İ'
	// stay one rune via unicode.ToLower rather than expanding under strings.ToLower.
	if r, size := utf8.DecodeRuneInString(key); size > 0 && size == len(key) &&
		r != utf8.RuneError && unicode.IsPrint(r) && !unicode.IsSpace(r) {
		k.Key = KeyName(string(unicode.ToLower(r)))
		return k, nil
	}
	if _, ok := parseModifierForOS(lowerKey, goos); ok || key == "" {
		return Keystroke{}, fmt.Errorf("keystroke %q has no key", s)
	}
	return Keystroke{}, fmt.Errorf("unknown key %q in keystroke %q", key, s)
}

func parseModifierForOS(s, goos string) (Modifiers, bool) {
	switch s {
	case "mod":
		return modKeyForOS(goos), true
	case "shift":
		return ModifierShift, true
	case "ctrl", "control":
		return ModifierControl, true
	case "alt", "option":
		return ModifierAlt, true
	case "cmd", "command", "super":
		return ModifierCommand, true
	default:
		return ModifierNone, false
	}
}

func (k Keystroke) check() error {
	if k.Modifiers&^modifierKnownMask != 0 {
		return fmt.Errorf("keystroke has unknown modifiers %#x", uint8(k.Modifiers))
	}
	switch {
	case k.Key == "":
		return errors.New("keystroke has no key")
	case !validKey(k.Key):
		return fmt.Errorf("unknown key %q", string(k.Key))
	default:
		return nil
	}
}

// String returns the portable form accepted by ParseKeystroke with modifiers in
// canonical order (mod, ctrl, alt, shift, cmd). The zero Keystroke returns "".
func (k Keystroke) String() string {
	return k.stringForOS(runtime.GOOS)
}

func (k Keystroke) stringForOS(goos string) string {
	if k.Key == "" {
		return ""
	}
	parts := make([]string, 0, 6)
	mods := k.Modifiers
	if primary := modKeyForOS(goos); mods&primary != 0 {
		parts = append(parts, "mod")
		mods &^= primary
	}
	for _, entry := range [...]struct {
		mod  Modifiers
		name string
	}{
		{ModifierControl, "ctrl"},
		{ModifierAlt, "alt"},
		{ModifierShift, "shift"},
		{ModifierCommand, "cmd"},
	} {
		if mods&entry.mod != 0 {
			parts = append(parts, entry.name)
		}
	}
	parts = append(parts, string(k.Key))
	return strings.Join(parts, "-")
}

// MarshalText implements encoding.TextMarshaler using String.
func (k Keystroke) MarshalText() ([]byte, error) {
	return []byte(k.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler using ParseKeystroke.
// Empty text decodes to the zero Keystroke without error.
func (k *Keystroke) UnmarshalText(text []byte) error {
	if len(text) == 0 {
		*k = Keystroke{}
		return nil
	}
	parsed, err := ParseKeystroke(string(text))
	if err != nil {
		return err
	}
	*k = parsed
	return nil
}

// Bind pairs k with call as a KeyBinding.
func (k Keystroke) Bind(call ActionCall) KeyBinding {
	return KeyBinding{keys: k, call: call}
}

// KeyBinding maps a normalized Keystroke to an ActionCall.
type KeyBinding struct {
	keys Keystroke
	call ActionCall
	err  error
}

// Keystroke returns the bound keystroke (zero if parsing failed).
func (b KeyBinding) Keystroke() Keystroke { return b.keys }

// Action returns the bound action call.
func (b KeyBinding) Action() ActionCall { return b.call }

func (b KeyBinding) validate() error {
	switch {
	case b.err != nil:
		return b.err
	case b.call == nil || b.call.actionMeta() == nil:
		return fmt.Errorf("core: key binding %q has no action", b.keys.String())
	case b.call.actionMeta().name == "":
		return fmt.Errorf("core: key binding %q: action has no name", b.keys.String())
	}
	if err := b.keys.check(); err != nil {
		return fmt.Errorf("core: key binding for %s: %w", b.call.Name(), err)
	}
	return nil
}

// Key parses keys and binds the resulting keystroke to call.
// Malformed keystrokes retain their error so App.BindKeys, App.SetKeyBindings,
// and App.PreviewKeyBindings can report or filter them cleanly.
func Key(keys string, call ActionCall) KeyBinding {
	k, err := parseKeystroke(keys)
	if err != nil {
		what := "key binding"
		if !isEmptyActionCall(call) {
			what += " for " + call.Name()
		}
		return KeyBinding{call: call, err: fmt.Errorf("core: %s: %w", what, err)}
	}
	return KeyBinding{keys: k, call: call}
}

func modKey() Modifiers {
	return modKeyForOS(runtime.GOOS)
}

func modKeyForOS(goos string) Modifiers {
	if goos == "darwin" {
		return ModifierCommand
	}
	return ModifierControl
}

func wordModForOS(goos string) Modifiers {
	if goos == "darwin" {
		return ModifierAlt
	}
	return ModifierControl
}
