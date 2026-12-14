//go:build darwin && !ios && arm64

package darwin

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// With SetKeyCapture on, key equivalents reach Handler.Key instead of the
// main menu: NSApplication offers them to the key window's views before
// the menu bar, so the application's items and the standard ones (Close
// Window, Hide) do not fire. Events go through -[NSApplication sendEvent:]
// to exercise AppKit's real routing.
func TestGUIKeyCaptureTakesMenuKeys(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{consumeKeys: true}
	w := openWindow(t, platform.WindowOptions{Title: "ambi key capture", Width: 240, Height: 120}, rec)
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	var fired []string
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{
			{Title: "App", Role: platform.MenuRoleApplication, Items: []platform.MenuItem{
				{Title: "Hide", Key: "mod-h", Role: platform.MenuItemRoleHide},
			}},
			{Title: "File", Items: []platform.MenuItem{
				{ID: "k", Title: "K", Key: "mod-k"},
				{ID: "u", Title: "Disabled", Key: "mod-u", Disabled: true},
				{ID: "shift-n", Title: "Shift N", Key: "mod-shift-n"},
			}},
			{Title: "Window", Role: platform.MenuRoleWindow, Items: []platform.MenuItem{
				{Title: "Close Window", Key: "mod-w", Role: platform.MenuItemRoleCloseWindow},
			}},
		}, func(id string) { fired = append(fired, id) })
		w.Activate()
		send(w.nsWindow, "makeFirstResponder:", w.view)
	})
	deadline := time.Now().Add(3 * time.Second)
	for {
		var key bool
		onMain(t, func() { key = send(gui.nsApp, "keyWindow") == w.nsWindow })
		if key {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("test window did not become the key window")
		}
		time.Sleep(20 * time.Millisecond)
	}
	type press struct {
		code  uint16
		chars string
		flags uint64
	}
	cmdK := press{40, "k", flagCommand}
	cmdU := press{32, "u", flagCommand}
	cmdShiftN := press{45, "N", flagCommand | flagShift}
	cmdW := press{13, "w", flagCommand}
	cmdH := press{4, "h", flagCommand}
	send1 := func(p press) {
		onMain(t, func() {
			send(gui.nsApp, "sendEvent:", keyEvent(t, w, evKeyDown, p.code, p.chars, p.flags, false))
		})
	}
	takeKeys := func() (keys []platform.KeyEvent) {
		rec.get(func() { keys, rec.keys = rec.keys, nil })
		return keys
	}

	send1(cmdK)
	send1(cmdU)
	if len(fired) != 1 || fired[0] != "k" || len(takeKeys()) != 0 {
		t.Fatalf("without capture: menu fired %v", fired)
	}

	onMain(t, func() { w.SetKeyCapture(true) })
	for _, p := range []press{cmdK, cmdU, cmdShiftN, cmdW, cmdH} {
		send1(p)
	}
	want := []platform.KeyEvent{
		{Down: true, Key: "k", Mods: platform.ModCmd},
		{Down: true, Key: "u", Mods: platform.ModCmd},
		{Down: true, Key: "n", Text: "N", Mods: platform.ModCmd | platform.ModShift},
		{Down: true, Key: "w", Text: "w", Mods: platform.ModCmd},
		{Down: true, Key: "h", Text: "h", Mods: platform.ModCmd},
	}
	got := takeKeys()
	if len(fired) != 1 || len(got) != len(want) {
		t.Fatalf("with capture: menu fired %v, keys %+v", fired, got)
	}
	for i := range want {
		if got[i].Key != want[i].Key || got[i].Mods != want[i].Mods || !got[i].Down {
			t.Errorf("key %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	var visible, hidden bool
	onMain(t, func() {
		visible = sendBool(w.nsWindow, "isVisible")
		hidden = sendBool(gui.nsApp, "isHidden")
	})
	if !visible || hidden {
		t.Fatalf("Close Window or Hide ran while capturing: visible %v, app hidden %v", visible, hidden)
	}

	onMain(t, func() { w.SetKeyCapture(false) })
	send1(cmdK)
	if len(fired) != 2 || fired[1] != "k" || len(takeKeys()) != 0 {
		t.Fatalf("after capture: menu fired %v", fired)
	}
}

// A disabled menu key equivalent is still consumed before reaching the
// focused text field's view.
func TestGUIDisabledMenuKeyWithTextFocus(t *testing.T) {
	requireVisibleGUI(t)
	rec := &recorder{doc: &fakeDoc{text: "Unchanged", caret: len("Unchanged"), x: 20, y: 40}}
	w := openWindow(t, platform.WindowOptions{Title: "ambi disabled menu shortcut"}, rec)
	defer onMain(t, func() { gui.SetMenus(nil, nil) })
	onMain(t, func() { w.Activate() })
	waitFor(t, "key window", 3*time.Second, func() bool {
		var ready bool
		onMain(t, func() { ready = send(gui.nsApp, "keyWindow") == w.nsWindow })
		return ready
	})
	onMain(t, func() {
		gui.SetMenus([]platform.Menu{{Title: "Tasks", Items: []platform.MenuItem{
			{ID: "clear", Title: "Clear Completed…", Key: "mod-shift-backspace", Disabled: true},
		}}}, func(id string) { t.Errorf("disabled item dispatched %q", id) })
		w.SetTextInput(&platform.TextInput{ID: "new", X: 20, Y: 40, W: 200, H: 24, Text: "Unchanged"})
		if send(w.nsWindow, "firstResponder") != w.view || !w.ime.drawn {
			t.Error("focused field view did not receive text focus")
			return
		}
		mainMenu := send(gui.nsApp, "mainMenu")
		tasks := send(send(mainMenu, "itemAtIndex:", int64(0)), "submenu")
		item := send(tasks, "itemAtIndex:", int64(0))
		send(tasks, "update")
		if sendBool(item, "isEnabled") || goString(send(item, "keyEquivalent")) != "\x7f" ||
			uint64(send(item, "keyEquivalentModifierMask")) != flagCommand|flagShift {
			t.Error("Clear Completed is missing its disabled Backspace key equivalent")
		}
		// The Backspace hardware key produces U+007F in the AppKit event.
		event := keyEvent(t, w, evKeyDown, 51, "\x7f", flagCommand|flagShift, false)
		if !sendBool(mainMenu, "performKeyEquivalent:", event) {
			t.Error("disabled Clear Completed shortcut was not consumed")
		}
		send(gui.nsApp, "sendEvent:", event)
		if got := rec.doc.text; got != "Unchanged" {
			t.Errorf("disabled shortcut changed focused text to %q", got)
		}
	})
}
