package main

import (
	"runtime"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestShortcutSettings(t *testing.T) {
	n, w := open(t, "")
	menus := n.Menus()
	if got := menus[0].Items[2]; got.Role != ui.MenuItemRoleSettings || got.Title != "Keyboard Shortcuts…" {
		t.Fatalf("shortcut settings menu item = %+v", got)
	}
	w.Run(func(app *ui.App) { must(t, app.SetMenus(menus...)) })
	key := func(s string) ui.Keystroke {
		k, err := ui.ParseKeystroke(s)
		must(t, err)
		return k
	}
	change := func(i int) {
		t.Helper()
		must(t, w.Click("notes/shortcuts/rows/row"+string(rune('0'+i))+"/change"))
		if got := w.Focused(); got != "notes/shortcuts/rows/row"+string(rune('0'+i))+"/recorder" {
			t.Fatalf("recorder not focused: %q", got)
		}
	}
	message := func() string { return w.Find("notes/shortcuts/message").Label }

	must(t, w.Press("mod-,"))
	if w.Find("notes/shortcuts") == nil {
		t.Fatal("mod-, did not open the panel")
	}
	// Record a new shortcut for New Note; the menu follows.
	change(0)
	must(t, w.Press("mod-shift-n"))
	if n.sc.keys[0] != key("mod-shift-n") || n.sc.recording != -1 || message() != "" {
		t.Fatalf("recorded %v, recording %d, message %q", n.sc.keys[0], n.sc.recording, message())
	}
	// A keystroke that another command uses is refused.
	change(1)
	must(t, w.Press("mod-shift-n"))
	if n.sc.keys[1] != key("mod-f") || !strings.Contains(message(), "already used by Notes > New Note") {
		t.Fatalf("conflict accepted: %v, message %q", n.sc.keys[1], message())
	}
	// One the framework uses in text fields is accepted with a note.
	change(1)
	must(t, w.Press("mod-a"))
	if n.sc.keys[1] != key("mod-a") || !strings.Contains(message(), "text editing") {
		t.Fatalf("mod-a: %v, message %q", n.sc.keys[1], message())
	}
	if runtime.GOOS == "darwin" {
		change(1)
		must(t, w.Press("mod-q"))
		if n.sc.keys[1] != key("mod-a") || !strings.Contains(message(), "macOS menu: Quit") {
			t.Fatalf("mod-q: %v, message %q", n.sc.keys[1], message())
		}
	}
	// Escape cancels, Backspace removes the shortcut.
	change(2)
	must(t, w.Press("escape"))
	if n.sc.keys[2] != key("mod-,") || n.sc.recording != -1 || w.Find("notes/shortcuts") == nil {
		t.Fatal("escape did not just cancel recording")
	}
	change(1)
	must(t, w.Press("backspace"))
	if n.sc.keys[1] != (ui.Keystroke{}) || w.Find("notes/shortcuts/rows/row1/keys").Label != "None" {
		t.Fatalf("backspace: %v", n.sc.keys[1])
	}
	must(t, w.Press("escape"))
	if w.Find("notes/shortcuts") != nil {
		t.Fatal("escape did not close the panel")
	}
	// The new shortcut runs New Note; the old one does nothing now.
	must(t, w.Press("mod-n"))
	if len(n.notes) != 0 {
		t.Fatal("old shortcut still bound")
	}
	must(t, w.Press("mod-shift-n"))
	if len(n.notes) != 1 {
		t.Fatal("new shortcut not bound")
	}
	must(t, w.Press("mod-,"))
	must(t, w.Click("notes/shortcuts/reset"))
	if n.sc.keys[0] != key("mod-n") || n.sc.keys[1] != key("mod-f") {
		t.Fatalf("reset: %v", n.sc.keys)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
