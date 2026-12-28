package core

import (
	"errors"
	"runtime"
)

// KeyUse describes one use of a Keystroke by an application binding, menu item,
// or framework built-in shortcut.
type KeyUse struct {
	Keys    Keystroke
	Action  ActionCall
	Menu    string
	Builtin string
}

// KeymapPreview is an immutable snapshot produced by App.PreviewKeyBindings.
// All query methods are safe on a nil receiver.
type KeymapPreview struct {
	bindings []KeyBinding
}

// KeyBindings returns the previewed bindings in declaration order.
func (p *KeymapPreview) KeyBindings() []KeyUse {
	if p == nil {
		return []KeyUse{}
	}
	return keyBindingsUses(p.bindings)
}

// KeyUses returns every use of k against the previewed bindings in dispatch order.
func (p *KeymapPreview) KeyUses(k Keystroke) []KeyUse {
	var bindings []KeyBinding
	if p != nil {
		bindings = p.bindings
	}
	return keyUsesForBindings(bindings, k, runtime.GOOS, runtime.GOOS == "darwin")
}

// KeyConflicts returns keystrokes conflicting within the previewed bindings or
// with reserved WebView exit and platform system shortcuts.
func (p *KeymapPreview) KeyConflicts() []Keystroke {
	var bindings []KeyBinding
	if p != nil {
		bindings = p.bindings
	}
	return keyConflictsForBindings(bindings, runtime.GOOS, runtime.GOOS == "darwin")
}

// BindKeys appends valid global key bindings and records errors for invalid or
// conflicting entries without aborting valid ones.
func (a *App) BindKeys(bindings ...KeyBinding) error {
	if a == nil {
		return nil
	}
	checkWriteAllowed(a, "App.BindKeys")
	return a.applyBindings(bindings, false)
}

// SetKeyBindings replaces the application's global key bindings with the valid
// subset of bindings and records errors for invalid or conflicting entries.
func (a *App) SetKeyBindings(bindings ...KeyBinding) error {
	if a == nil {
		return nil
	}
	checkWriteAllowed(a, "App.SetKeyBindings")
	return a.applyBindings(bindings, true)
}

func (a *App) applyBindings(bindings []KeyBinding, replace bool) error {
	valid, metas, errs := a.validBindings(bindings, replace)
	if replace {
		a.bindings = valid
	} else {
		a.bindings = append(a.bindings, valid...)
	}
	a.syncBindingsActions(metas, replace)
	for _, err := range errs {
		a.recordAppError(err)
	}
	return errors.Join(errs...)
}

func (a *App) validBindings(bindings []KeyBinding, replace bool) ([]KeyBinding, map[string]*actionMeta, []error) {
	valid := make([]KeyBinding, 0, len(bindings))
	seen := make(map[string]*actionMeta, len(bindings))
	var errs []error
	for _, b := range bindings {
		if err := b.validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := a.checkScopedAction(b.call.actionMeta(), actionSkip{bindings: replace}, seen); err != nil {
			errs = append(errs, err)
			continue
		}
		valid = append(valid, b)
	}
	if len(seen) == 0 {
		seen = nil
	}
	return valid, seen, errs
}

// KeyBindings returns the application's registered key bindings in source order.
func (a *App) KeyBindings() []KeyUse {
	if a == nil {
		return []KeyUse{}
	}
	a.checkUIThread("App.KeyBindings")
	checkNotDisposing(a, "App.KeyBindings")
	return keyBindingsUses(a.bindings)
}

// KeyUses returns every use of k in dispatch order: WebView exit keys, early
// framework keys, application bindings, late framework defaults, and platform
// system keys.
func (a *App) KeyUses(k Keystroke) []KeyUse {
	var bindings []KeyBinding
	if a != nil {
		a.checkUIThread("App.KeyUses")
		checkNotDisposing(a, "App.KeyUses")
		bindings = a.bindings
	}
	return keyUsesForBindings(bindings, k, runtime.GOOS, runtime.GOOS == "darwin")
}

// KeyConflicts returns keystrokes used by more than one application binding or
// conflicting with WebView exit or platform system shortcuts, deduplicated in
// order of first conflict. Sharing early or late framework defaults is allowed.
func (a *App) KeyConflicts() []Keystroke {
	var bindings []KeyBinding
	if a != nil {
		a.checkUIThread("App.KeyConflicts")
		checkNotDisposing(a, "App.KeyConflicts")
		bindings = a.bindings
	}
	return keyConflictsForBindings(bindings, runtime.GOOS, runtime.GOOS == "darwin")
}

// PreviewKeyBindings validates bindings as a full replacement candidate set
// using the same read-only rules as SetKeyBindings without mutating a.
func (a *App) PreviewKeyBindings(bindings ...KeyBinding) *KeymapPreview {
	if a != nil {
		a.checkUIThread("App.PreviewKeyBindings")
		checkNotDisposing(a, "App.PreviewKeyBindings")
	}
	valid, _, _ := a.validBindings(bindings, true)
	return &KeymapPreview{bindings: valid}
}

func keyBindingsUses(bindings []KeyBinding) []KeyUse {
	out := make([]KeyUse, 0, len(bindings))
	for _, b := range bindings {
		out = append(out, KeyUse{Keys: b.keys, Action: b.call})
	}
	return out
}

const webViewExitUse = "leave WebView"

func webViewExitKey(k Keystroke) bool {
	return k.Key == KeyTab && (k.Modifiers == ModifierControl || k.Modifiers == ModifierControl|ModifierShift)
}

func appendMatchingKeyUses(dst, src []KeyUse, k Keystroke) []KeyUse {
	for _, u := range src {
		if u.Keys == k {
			dst = append(dst, u)
		}
	}
	return dst
}

func keyUsesForBindings(bindings []KeyBinding, k Keystroke, goos string, macText bool) []KeyUse {
	early, late, system := builtinKeysForOS(goos, macText)
	var out []KeyUse
	if webViewExitKey(k) {
		out = append(out, KeyUse{Keys: k, Builtin: webViewExitUse})
	}
	out = appendMatchingKeyUses(out, early, k)
	for _, b := range bindings {
		if b.keys == k {
			out = append(out, KeyUse{Keys: b.keys, Action: b.call})
		}
	}
	out = appendMatchingKeyUses(out, late, k)
	out = appendMatchingKeyUses(out, system, k)
	return out
}

func keyConflictsForBindings(bindings []KeyBinding, goos string, macText bool) []Keystroke {
	_, _, system := builtinKeysForOS(goos, macText)
	count := map[Keystroke]int{
		{Key: KeyTab, Modifiers: ModifierControl}:                 1,
		{Key: KeyTab, Modifiers: ModifierControl | ModifierShift}: 1,
	}
	for _, u := range system {
		count[u.Keys] = 1
	}
	var out []Keystroke
	for _, b := range bindings {
		count[b.keys]++
		if count[b.keys] == 2 {
			out = append(out, b.keys)
		}
	}
	return out
}

func appendBuiltinKeys(list *[]KeyUse, builtin string, mods Modifiers, keys ...KeyName) {
	for _, k := range keys {
		*list = append(*list, KeyUse{Keys: Keystroke{Modifiers: mods, Key: k}, Builtin: builtin})
	}
}

func builtinKeysForOS(goos string, macText bool) (early, late, system []KeyUse) {
	mod, word := modKeyForOS(goos), wordModForOS(goos)

	appendBuiltinKeys(&early, "close popup", ModifierNone, KeyEscape)

	const edit = "text editing"
	moves := []KeyName{KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd}
	for _, m := range [...]Modifiers{ModifierNone, ModifierShift} {
		appendBuiltinKeys(&early, edit, m, moves...)
		appendBuiltinKeys(&early, edit, m, KeyBackspace, KeyDelete)
		appendBuiltinKeys(&early, edit, word|m, KeyLeft, KeyRight)
		appendBuiltinKeys(&early, edit, m, KeyPageUp, KeyPageDown)
		if macText {
			appendBuiltinKeys(&early, edit, ModifierCommand|m, KeyLeft, KeyRight, KeyUp, KeyDown)
			appendBuiltinKeys(&early, edit, ModifierAlt|m, KeyPageUp, KeyPageDown)
		} else {
			appendBuiltinKeys(&early, edit, ModifierControl|m, KeyHome, KeyEnd)
		}
	}
	appendBuiltinKeys(&early, edit, word, KeyBackspace, KeyDelete)
	if macText {
		appendBuiltinKeys(&early, edit, ModifierCommand, KeyBackspace, KeyDelete)
	}
	appendBuiltinKeys(&early, edit, ModifierNone, KeyEnter)
	appendBuiltinKeys(&early, edit, mod, KeyEnter, "a", "c", "x", "v", "z")
	appendBuiltinKeys(&early, edit, mod|ModifierShift, "z")
	if mod == ModifierControl {
		appendBuiltinKeys(&early, edit, ModifierControl, "y")
	}

	appendBuiltinKeys(&early, "completion", ModifierControl, KeySpace)
	appendBuiltinKeys(&early, "completion", ModifierNone, KeyPageUp, KeyPageDown)
	appendBuiltinKeys(&early, "selectable text", mod, "a", "c")
	appendBuiltinKeys(&early, "list, table, tabs, slider and menu keys", ModifierNone,
		KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyPageUp, KeyPageDown, KeyEnter, KeySpace)

	const grid = "grid navigation and cell interaction"
	appendBuiltinKeys(&early, grid, ModifierNone, KeyF2, KeyTab)
	appendBuiltinKeys(&early, grid, ModifierShift,
		KeyTab, KeySpace, KeyLeft, KeyRight, KeyUp, KeyDown, KeyHome, KeyEnd, KeyPageUp, KeyPageDown)
	appendBuiltinKeys(&early, grid, ModifierControl, KeyHome, KeyEnd, KeySpace)
	appendBuiltinKeys(&early, grid, ModifierControl|ModifierShift, KeyHome, KeyEnd)
	if goos == "windows" || goos == "linux" {
		appendBuiltinKeys(&early, grid, ModifierControl, KeyLeft, KeyRight, KeyUp, KeyDown, KeyPageUp, KeyPageDown)
		appendBuiltinKeys(&early, grid, ModifierControl|ModifierShift, KeyLeft, KeyRight, KeyUp, KeyDown, KeyPageUp, KeyPageDown)
	}
	appendBuiltinKeys(&early, "activate", ModifierNone, KeyEnter, KeySpace)

	appendBuiltinKeys(&late, "focus navigation", ModifierNone, KeyTab)
	appendBuiltinKeys(&late, "focus navigation", ModifierShift, KeyTab)
	appendBuiltinKeys(&late, "unfocus", ModifierNone, KeyEscape)
	appendBuiltinKeys(&late, "application menu bar", ModifierNone, KeyF10)
	appendBuiltinKeys(&late, "context menu", ModifierShift, KeyF10)
	appendBuiltinKeys(&late, "context menu", ModifierNone, KeyMenu)
	appendBuiltinKeys(&late, "scrolling", ModifierNone, KeyUp, KeyDown, KeyPageUp, KeyPageDown, KeyHome, KeyEnd)

	if goos == "windows" {
		appendBuiltinKeys(&system, "Windows: close window", ModifierAlt, KeyF4)
		appendBuiltinKeys(&system, "Windows: window menu", ModifierAlt, KeySpace)
	}
	return early, late, system
}
