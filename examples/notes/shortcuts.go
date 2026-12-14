package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

// OpenShortcuts shows the keyboard shortcuts panel.
var OpenShortcuts = ui.NewAction("notes.shortcuts", ui.Interact)

// commands are the menu commands whose shortcuts the user can change.
var commands = []struct {
	title  string
	action ui.ActionCall
	keys   string // default shortcut
	role   ui.MenuItemRole
}{
	{title: "New Note", action: NewNote, keys: "mod-n"},
	{title: "Search", action: FocusSearch, keys: "mod-f"},
	{title: "Keyboard Shortcuts…", action: OpenShortcuts, keys: "mod-,", role: ui.MenuItemRoleSettings},
}

// shortcuts is the state of the keyboard shortcuts panel.
type shortcuts struct {
	keys      []ui.Keystroke // per command; zero when unassigned
	open      bool
	recording int // index of the command being recorded, -1 when none
	message   string
	recorder  ui.Ref
}

// defaultKeys returns the default shortcuts. TestShortcutSettings checks
// that they parse; one that did not would stay unassigned.
func defaultKeys() []ui.Keystroke {
	keys := make([]ui.Keystroke, len(commands))
	for i, c := range commands {
		keys[i], _ = ui.ParseKeystroke(c.keys)
	}
	return keys
}

// Menus returns the menu bar with the current shortcuts.
func (n *Notes) Menus() []ui.Menu {
	items := make([]ui.MenuItem, len(commands))
	for i, c := range commands {
		items[i] = ui.MenuItem{Title: c.title, Keys: n.sc.keys[i].String(), Action: c.action, Role: c.role}
	}
	return []ui.Menu{{Title: "Notes", Items: items}}
}

// record takes the keystroke recorded for command i: Escape cancels,
// Backspace removes the shortcut, a keystroke that is already taken is
// refused, and one that the framework also uses in some places is
// accepted with a note.
func (n *Notes) record(cx *ui.Cx, i int, k ui.Keystroke) {
	sc := &n.sc
	sc.recording = -1
	sc.message = ""
	switch k {
	case ui.Keystroke{Key: ui.KeyEscape}:
		return
	case ui.Keystroke{Key: ui.KeyBackspace}:
		k = ui.Keystroke{}
	}
	app := cx.App()
	old := sc.keys[i]
	sc.keys[i] = k
	app.SetMenus(n.Menus()...)
	if k == (ui.Keystroke{}) {
		return
	}
	var others []string
	for _, u := range app.KeyUses(k) {
		switch {
		case u.Builtin != "":
			others = append(others, u.Builtin)
		case u.Action == nil || u.Action.Name() != commands[i].action.Name():
			others = append(others, u.Menu)
		}
	}
	if slices.Contains(app.KeyConflicts(), k) {
		sc.keys[i] = old
		app.SetMenus(n.Menus()...)
		sc.message = fmt.Sprintf("%s is already used by %s.", app.KeystrokeLabel(k), strings.Join(others, ", "))
		return
	}
	if len(others) > 0 {
		slices.Sort(others)
		sc.message = fmt.Sprintf("%s is also used for %s where that applies.", app.KeystrokeLabel(k), strings.Join(slices.Compact(others), ", "))
	}
}

func (n *Notes) shortcutsPanel(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	sc := &n.sc
	rows := ui.Div().ID("rows").Column().Gap(6)
	for i, c := range commands {
		row := ui.Div().ID(fmt.Sprint("row", i)).Row().Gap(10).AlignItems(ui.Center).
			Child(ui.Text(c.title).Grow(1))
		if sc.recording == i {
			row.Child(ui.Div().ID("recorder").Width(170).Height(28).PaddingX(8).Radius(6).
				Border(2, th.Accent).AlignItems(ui.Center).Ref(&sc.recorder).
				Label("Press a shortcut").
				RecordKeys(func(cx *ui.Cx, k ui.Keystroke) { n.record(cx, i, k) }).
				Child(ui.Text("Press keys… (Esc cancels)").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)))
		} else {
			label := cx.App().KeystrokeLabel(sc.keys[i])
			if label == "" {
				label = "None"
			}
			row.Child(ui.Text(label).ID("keys").Width(80)).
				Child(ui.Button("change", "Change").OnClick(func(cx *ui.Cx) {
					sc.recording, sc.message = i, ""
					sc.recorder.Focus(cx)
				}))
		}
		rows.Child(row)
	}
	return ui.Overlay("shortcuts").
		OnKeyDown(func(cx *ui.Cx, e ui.KeyEvent) bool {
			if e.Key == ui.KeyEscape {
				sc.open = false
				return true
			}
			return false
		}).
		Child(ui.Div().Column().Gap(14).Padding(20).Width(420).Background(th.Surface).Radius(10).Shadow(ui.BoxShadow{Offset: ui.Point{Y: 12}, Blur: 32, Color: ui.RGBA(0x000000, 0.22)}).
			Child(ui.Text("Keyboard Shortcuts").TextRole(ui.TextRoleTitle)).
			Child(rows).
			Child(ui.Text(sc.message).ID("message").TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)).
			Child(ui.Div().Row().Gap(8).JustifyContent(ui.End).
				Child(ui.Button("reset", "Reset to Defaults").OnClick(func(cx *ui.Cx) {
					sc.keys, sc.recording, sc.message = defaultKeys(), -1, ""
					cx.App().SetMenus(n.Menus()...)
				})).
				Child(ui.Button("done", "Done").Primary().OnClick(func(cx *ui.Cx) {
					sc.open, sc.recording = false, -1
				}))))
}
