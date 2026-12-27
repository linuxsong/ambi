package core

import (
	"maps"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestAppBindKeysAndSetKeyBindings(t *testing.T) {
	t.Parallel()
	var nilApp *App
	if err := nilApp.BindKeys(Key("mod-a", NewAction("a", Read))); err != nil {
		t.Fatalf("nil App.BindKeys err = %v", err)
	}
	if err := nilApp.SetKeyBindings(Key("mod-a", NewAction("a", Read))); err != nil {
		t.Fatalf("nil App.SetKeyBindings err = %v", err)
	}
	if got := nilApp.KeyBindings(); len(got) != 0 {
		t.Fatalf("nil App.KeyBindings = %v", got)
	}
	if got := nilApp.KeyUses(Keystroke{Modifiers: modKey(), Key: "a"}); len(got) != 2 || got[0].Builtin != "text editing" || got[1].Builtin != "selectable text" {
		t.Fatalf("nil App.KeyUses = %+v, want builtin text editing + selectable text", got)
	}
	if got := nilApp.KeyConflicts(); len(got) != 0 {
		t.Fatalf("nil App.KeyConflicts = %v", got)
	}

	app := NewApp()
	open1 := NewAction("file.open", Read)
	open2 := NewAction("file.open", Mutate) // conflicting descriptor
	save := NewAction("file.save", Mutate)
	closeAct := NewAction("file.close", Interact)

	// Partial commit: invalid & batch-conflicting entries fail without dropping valid ones.
	err := app.BindKeys(
		Key("mod-o", open1),
		Key("bad--key", save),
		Key("shift-o", open2),
		Key("mod-s", save),
	)
	if err == nil || !strings.Contains(err.Error(), "bad modifier") || !strings.Contains(err.Error(), "conflicting definitions") {
		t.Fatalf("expected joined parse + conflict errors, got %v", err)
	}
	if len(app.errLedger.entries) != 2 {
		t.Fatalf("expected 2 diagnostics, got %v", app.errLedger.entries)
	}
	if uses := app.KeyBindings(); len(uses) != 2 || uses[0].Action != open1 || uses[1].Action != save {
		t.Fatalf("BindKeys partial commit mismatch: %+v", uses)
	}
	if app.resolveAction("file.open", actionSkip{}) != open1.meta || app.resolveAction("file.save", actionSkip{}) != save.meta {
		t.Fatal("bindings source did not register valid actions")
	}

	// BindKeys appends and rejects conflicts against existing bindings.
	if err := app.BindKeys(Key("ctrl-o", open2)); err == nil {
		t.Fatal("BindKeys should reject conflict against existing binding")
	}

	// SetKeyBindings replaces bindings and skips old bindings source during conflict check.
	if err := app.SetKeyBindings(Key("mod-o", open2), Key("mod-w", closeAct)); err != nil {
		t.Fatalf("SetKeyBindings replacing with open2 should succeed: %v", err)
	}
	if uses := app.KeyBindings(); len(uses) != 2 || uses[0].Action != open2 || uses[1].Action != closeAct {
		t.Fatalf("SetKeyBindings result mismatch: %+v", uses)
	}
	if app.resolveAction("file.save", actionSkip{}) != nil {
		t.Fatal("old binding action file.save should be removed from active registry")
	}
	if app.resolveAction("file.open", actionSkip{}) != open2.meta {
		t.Fatal("replaced binding action file.open should resolve to open2")
	}

	// SetKeyBindings with empty slice clears both bindings and bindings action source.
	if err := app.SetKeyBindings(); err != nil {
		t.Fatalf("SetKeyBindings() err = %v", err)
	}
	if len(app.KeyBindings()) != 0 || app.resolveAction("file.open", actionSkip{}) != nil || app.resolveAction("file.close", actionSkip{}) != nil {
		t.Fatal("empty SetKeyBindings must clear bindings and active binding actions")
	}
}

func TestKeyUsesAndConflictsAcrossPlatforms(t *testing.T) {
	t.Parallel()
	a1 := NewAction("a1", Interact)
	a2 := NewAction("a2", Interact)
	a3 := NewAction("a3", Interact)

	// Verify exact dispatch order on darwin: webViewExit -> early -> app -> late -> system.
	tabCtrl := Keystroke{Modifiers: ModifierControl, Key: KeyTab}
	appBindings := []KeyBinding{
		tabCtrl.Bind(a1),
		(Keystroke{Key: KeyEscape}).Bind(a2),
		(Keystroke{Key: KeyEscape}).Bind(a3),
		(Keystroke{Modifiers: ModifierAlt, Key: KeyF4}).Bind(a1),
	}

	uses := keyUsesForBindings(appBindings, Keystroke{Key: KeyEscape}, "darwin", true)
	if len(uses) != 4 ||
		uses[0].Builtin != "close popup" ||
		uses[1].Action != a2 ||
		uses[2].Action != a3 ||
		uses[3].Builtin != "unfocus" {
		t.Fatalf("Escape KeyUses order mismatch: %+v", uses)
	}

	ctrlTabUses := keyUsesForBindings(appBindings, tabCtrl, "linux", false)
	if len(ctrlTabUses) != 2 || ctrlTabUses[0].Builtin != webViewExitUse || ctrlTabUses[1].Action != a1 {
		t.Fatalf("Ctrl+Tab KeyUses order mismatch: %+v", ctrlTabUses)
	}

	ctrlShiftTab := Keystroke{Modifiers: ModifierControl | ModifierShift, Key: KeyTab}
	if !webViewExitKey(ctrlShiftTab) {
		t.Fatal("webViewExitKey must recognize Ctrl+Shift+Tab")
	}
	ctrlShiftTabBindings := []KeyBinding{ctrlShiftTab.Bind(a2)}
	ctrlShiftTabUses := keyUsesForBindings(ctrlShiftTabBindings, ctrlShiftTab, "darwin", true)
	if len(ctrlShiftTabUses) != 2 || ctrlShiftTabUses[0].Builtin != webViewExitUse || ctrlShiftTabUses[1].Action != a2 {
		t.Fatalf("Ctrl+Shift+Tab KeyUses order mismatch: %+v", ctrlShiftTabUses)
	}
	if got := keyConflictsForBindings(ctrlShiftTabBindings, "darwin", true); !slices.Equal(got, []Keystroke{ctrlShiftTab}) {
		t.Fatalf("Ctrl+Shift+Tab KeyConflicts = %+v, want [%+v]", got, ctrlShiftTab)
	}

	// Windows includes Alt+F4 / Alt+Space system keys and Control+arrow grid keys.
	winSysUses := keyUsesForBindings(appBindings, Keystroke{Modifiers: ModifierAlt, Key: KeyF4}, "windows", false)
	if len(winSysUses) != 2 || winSysUses[0].Action != a1 || winSysUses[1].Builtin != "Windows: close window" {
		t.Fatalf("Windows Alt+F4 KeyUses mismatch: %+v", winSysUses)
	}
	winConflicts := keyConflictsForBindings(appBindings, "windows", false)
	wantWinConflicts := []Keystroke{
		tabCtrl,
		{Key: KeyEscape},
		{Modifiers: ModifierAlt, Key: KeyF4},
	}
	if !slices.Equal(winConflicts, wantWinConflicts) {
		t.Fatalf("Windows conflicts = %+v, want %+v", winConflicts, wantWinConflicts)
	}

	// Duplicate Escape bound 3 times is reported only once; early/late alone do not conflict.
	dupBindings := []KeyBinding{
		(Keystroke{Key: KeyEnter}).Bind(a1),
		(Keystroke{Key: KeyEscape}).Bind(a1),
		(Keystroke{Key: KeyEscape}).Bind(a2),
		(Keystroke{Key: KeyEscape}).Bind(a3),
	}
	gotDup := keyConflictsForBindings(dupBindings, "darwin", true)
	if !slices.Equal(gotDup, []Keystroke{{Key: KeyEscape}}) {
		t.Fatalf("duplicate conflicts = %+v, want [escape]", gotDup)
	}

	// Ensure macTextKeys=false vs true and linux/windows grid keys are both exercised.
	macEarly, _, macSys := builtinKeysForOS("darwin", true)
	if len(macSys) != 0 {
		t.Fatalf("darwin must have no Windows system keys, got %+v", macSys)
	}
	if !hasBuiltinKey(macEarly, "text editing", ModifierAlt, KeyPageUp) {
		t.Fatal("darwin macText=true missing Alt+PageUp text editing")
	}
	for _, k := range []KeyName{KeyLeft, KeyRight, KeyUp, KeyDown} {
		if !hasBuiltinKey(macEarly, "text editing", ModifierCommand, k) ||
			!hasBuiltinKey(macEarly, "text editing", ModifierCommand|ModifierShift, k) {
			t.Fatalf("darwin macText=true missing Command+(Shift+)%s text editing", k)
		}
	}
	if !hasBuiltinKey(macEarly, "text editing", ModifierCommand, KeyBackspace) ||
		!hasBuiltinKey(macEarly, "text editing", ModifierCommand, KeyDelete) {
		t.Fatal("darwin macText=true missing Command+Backspace/Delete text editing")
	}
	if hasBuiltinKey(macEarly, "grid navigation and cell interaction", ModifierControl, KeyLeft) {
		t.Fatal("darwin must not include Control+Left grid key")
	}

	linuxEarly, _, linuxSys := builtinKeysForOS("linux", false)
	if len(linuxSys) != 0 {
		t.Fatalf("linux must have no Windows system keys, got %+v", linuxSys)
	}
	if !hasBuiltinKey(linuxEarly, "text editing", ModifierControl, KeyHome) ||
		!hasBuiltinKey(linuxEarly, "text editing", ModifierControl, "y") ||
		!hasBuiltinKey(linuxEarly, "grid navigation and cell interaction", ModifierControl, KeyLeft) {
		t.Fatal("linux macText=false missing expected Control text/grid keys")
	}
	for _, k := range []KeyName{KeyLeft, KeyRight, KeyUp, KeyDown, KeyBackspace, KeyDelete} {
		if hasBuiltinKey(linuxEarly, "text editing", ModifierCommand, k) {
			t.Fatalf("linux macText=false must not include Command+%s text editing", k)
		}
	}
	for _, k := range []KeyName{KeyLeft, KeyRight, KeyUp, KeyDown} {
		if hasBuiltinKey(linuxEarly, "text editing", ModifierCommand|ModifierShift, k) {
			t.Fatalf("linux macText=false must not include Command+Shift+%s text editing", k)
		}
	}

	_, _, winSys := builtinKeysForOS("windows", false)
	if len(winSys) != 2 {
		t.Fatalf("windows system keys len = %d, want 2", len(winSys))
	}

	// Cover App.KeyUses, PreviewKeyBindings.KeyUses, and App.KeyConflicts wrappers directly,
	// including darwin-only Command+Arrow / Command+Backspace / Command+Delete text editing parity.
	app := NewApp()
	if err := app.BindKeys(tabCtrl.Bind(a1), (Keystroke{Key: KeyEscape}).Bind(a2)); err != nil {
		t.Fatalf("BindKeys err = %v", err)
	}
	if len(app.KeyUses(tabCtrl)) != 2 {
		t.Fatalf("App.KeyUses(Ctrl+Tab) mismatch: %+v", app.KeyUses(tabCtrl))
	}
	if !slices.Equal(app.KeyConflicts(), []Keystroke{tabCtrl}) {
		t.Fatalf("App.KeyConflicts mismatch: %+v", app.KeyConflicts())
	}
	preview := app.PreviewKeyBindings(tabCtrl.Bind(a1))
	wantMacCmd := runtime.GOOS == "darwin"
	for _, ks := range []Keystroke{
		{Modifiers: ModifierCommand, Key: KeyLeft},
		{Modifiers: ModifierCommand, Key: KeyRight},
		{Modifiers: ModifierCommand, Key: KeyUp},
		{Modifiers: ModifierCommand, Key: KeyDown},
		{Modifiers: ModifierCommand | ModifierShift, Key: KeyUp},
		{Modifiers: ModifierCommand | ModifierShift, Key: KeyDown},
		{Modifiers: ModifierCommand, Key: KeyBackspace},
		{Modifiers: ModifierCommand, Key: KeyDelete},
	} {
		if got := hasBuiltinKey(app.KeyUses(ks), "text editing", ks.Modifiers, ks.Key); got != wantMacCmd {
			t.Fatalf("App.KeyUses(%+v) text editing = %v, want %v (GOOS=%s)", ks, got, wantMacCmd, runtime.GOOS)
		}
		if got := hasBuiltinKey(preview.KeyUses(ks), "text editing", ks.Modifiers, ks.Key); got != wantMacCmd {
			t.Fatalf("PreviewKeyBindings.KeyUses(%+v) text editing = %v, want %v (GOOS=%s)", ks, got, wantMacCmd, runtime.GOOS)
		}
		if !hasBuiltinKey(keyUsesForBindings(nil, ks, "darwin", true), "text editing", ks.Modifiers, ks.Key) {
			t.Fatalf("keyUsesForBindings(darwin, %+v) missing text editing", ks)
		}
		if hasBuiltinKey(keyUsesForBindings(nil, ks, "linux", false), "text editing", ks.Modifiers, ks.Key) {
			t.Fatalf("keyUsesForBindings(linux, %+v) unexpectedly has text editing", ks)
		}
	}
}

func hasBuiltinKey(list []KeyUse, builtin string, mods Modifiers, key KeyName) bool {
	want := KeyUse{Keys: Keystroke{Modifiers: mods, Key: key}, Builtin: builtin}
	return slices.Contains(list, want)
}

func TestPreviewKeyBindingsReplacementAndZeroSideEffects(t *testing.T) {
	t.Parallel()
	// Nil *App and nil *KeymapPreview are safe.
	var nilPreview *KeymapPreview
	if len(nilPreview.KeyBindings()) != 0 || len(nilPreview.KeyConflicts()) != 0 {
		t.Fatal("nil *KeymapPreview must return empty slices")
	}
	if got := nilPreview.KeyUses(Keystroke{Key: KeyEnter}); len(got) == 0 {
		t.Fatal("nil *KeymapPreview.KeyUses should still return builtin uses")
	}

	var nilApp *App
	a1 := NewAction("doc.open", Read)
	a2 := NewAction("doc.open", Mutate)
	pNil := nilApp.PreviewKeyBindings(Key("mod-o", a1), Key("bad--k", a1), Key("shift-o", a2))
	if uses := pNil.KeyBindings(); len(uses) != 1 || uses[0].Action != a1 {
		t.Fatalf("nil App preview mismatch: %+v", uses)
	}

	// Fresh App with nil registries must stay completely unallocated after PreviewKeyBindings.
	fresh := NewApp()
	freshPreview := fresh.PreviewKeyBindings(Key("mod-o", a1), Key("bad--key", a1))
	if len(freshPreview.KeyBindings()) != 1 {
		t.Fatalf("fresh preview bindings mismatch: %+v", freshPreview.KeyBindings())
	}
	if fresh.actions != nil || fresh.bindings != nil || fresh.actionHandlers != nil || len(fresh.errLedger.entries) != 0 {
		t.Fatalf("PreviewKeyBindings mutated fresh App: actions=%v bindings=%v handlers=%v diags=%v",
			fresh.actions, fresh.bindings, fresh.actionHandlers, fresh.errLedger.entries)
	}

	app := NewApp()
	reg := NewAction("doc.reg", Read)
	regConflict := NewAction("doc.reg", Mutate)
	app.RegisterActions(reg)
	if err := app.BindKeys(Key("mod-o", a1)); err != nil {
		t.Fatalf("BindKeys err = %v", err)
	}
	beforeBindings := slices.Clone(app.bindings)
	beforeRegistered := maps.Clone(app.actions.registered)
	beforeActionBindings := maps.Clone(app.actions.bindings)
	beforeActive := maps.Clone(app.actions.active)
	beforeHandlers := maps.Clone(app.actionHandlers)
	beforeDiags := slices.Clone(app.errLedger.entries)

	// Allowed in Build and VerifyReadOnly phases without mutating app state.
	for _, phase := range []framePhase{phaseBuild, phaseVerifyReadOnly} {
		app.phase = phase
		preview := app.PreviewKeyBindings(
			Key("mod-o", a2), // allowed: replaces old bindings source
			Key("ctrl-tab", a2),
			Key("mod-r", regConflict), // rejected: conflicts with RegisterActions
			Key("bad--key", a2),       // rejected: malformed keystroke
		)
		if got := preview.KeyBindings(); len(got) != 2 || got[0].Action != a2 || got[1].Action != a2 {
			t.Fatalf("phase %s preview bindings mismatch: %+v", phase, got)
		}
		if got := preview.KeyUses(Keystroke{Modifiers: ModifierControl, Key: KeyTab}); len(got) != 2 {
			t.Fatalf("phase %s preview KeyUses mismatch: %+v", phase, got)
		}
		wantConflict := []Keystroke{{Modifiers: ModifierControl, Key: KeyTab}}
		if got := preview.KeyConflicts(); !slices.Equal(got, wantConflict) {
			t.Fatalf("phase %s preview KeyConflicts = %+v, want %+v", phase, got, wantConflict)
		}
	}
	app.phase = phaseIdle

	// Confirm zero side effects across the full app snapshot.
	if !slices.Equal(app.bindings, beforeBindings) {
		t.Fatalf("PreviewKeyBindings mutated app.bindings: got %+v want %+v", app.bindings, beforeBindings)
	}
	if !maps.Equal(app.actions.registered, beforeRegistered) ||
		!maps.Equal(app.actions.bindings, beforeActionBindings) ||
		!maps.Equal(app.actions.active, beforeActive) {
		t.Fatal("PreviewKeyBindings mutated app.actions maps")
	}
	if len(app.actionHandlers) != len(beforeHandlers) {
		t.Fatalf("PreviewKeyBindings mutated app.actionHandlers: got %v want %v", app.actionHandlers, beforeHandlers)
	}
	if !slices.Equal(app.errLedger.entries, beforeDiags) {
		t.Fatalf("PreviewKeyBindings mutated diagnostics: got %v want %v", app.errLedger.entries, beforeDiags)
	}
	if app.resolveAction("doc.reg", actionSkip{}) != reg.meta {
		t.Fatal("PreviewKeyBindings altered doc.reg resolution")
	}
	if app.resolveAction("doc.open", actionSkip{}) != a1.meta {
		t.Fatal("PreviewKeyBindings altered doc.open resolution")
	}
}
