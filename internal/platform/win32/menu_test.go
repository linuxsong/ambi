package win32

import (
	"math"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestMenuDefinition(t *testing.T) {
	menus := []platform.Menu{
		{Title: "File & more", Items: []platform.MenuItem{
			{Title: "Save && exit", KeyLabel: "Ctrl+Shift+S", ID: "save"},
			{Separator: true},
			{Title: "Tools", Items: []platform.MenuItem{{Title: "Refresh", KeyLabel: "F5", ID: "refresh"}}},
			{Title: "Wrap", ID: "wrap", Kind: platform.MenuItemCheckbox, Checked: true},
			{Title: "Grid", ID: "grid", Kind: platform.MenuItemCheckbox},
			{Title: "All", ID: "all", Kind: platform.MenuItemRadio, Checked: true},
			{Title: "Active", ID: "active", Kind: platform.MenuItemRadio},
		}},
		{Title: "Edit", Items: []platform.MenuItem{{Title: "Delete", ID: "delete"}}},
		{Title: "Help", Items: []platform.MenuItem{{Title: "About", ID: "about", Role: platform.MenuItemRoleAbout}}},
	}
	d := newMenuDefinition(menus, nil)
	menus[0].Items[0].ID = "changed"
	if !slices.Equal(d.ids, []string{"save", "refresh", "wrap", "grid", "all", "active", "delete", "about"}) {
		t.Fatalf("command table %q", d.ids)
	}
	file, edit, help := d.items[0], d.items[1], d.items[2]
	if file.title != "File && more" || file.flags != mfPopup {
		t.Errorf("File entry %+v", file)
	}
	save, sep, sub := file.children[0], file.children[1], file.children[2]
	if save.title != "Save &&&& exit\tCtrl+Shift+S" || save.command != 1 || save.radio || sep.flags != mfSeparator || sep.command != 0 {
		t.Errorf("save %+v, separator %+v", save, sep)
	}
	wrap, grid, all, active := file.children[3], file.children[4], file.children[5], file.children[6]
	if wrap.flags&mfChecked == 0 || wrap.radio || grid.flags&mfChecked != 0 || grid.radio {
		t.Errorf("checkbox entries: wrap=%+v grid=%+v", wrap, grid)
	}
	if all.flags&mfChecked == 0 || !all.radio || active.flags&mfChecked != 0 || !active.radio {
		t.Errorf("radio entries: all=%+v active=%+v", all, active)
	}
	if sub.children[0].title != "Refresh\tF5" || sub.children[0].command != 2 || edit.children[0].command != 7 {
		t.Errorf("Tools %+v, Edit %+v", sub, edit)
	}
	if about := help.children[0]; about.title != "About" || about.command != 8 || about.flags != 0 || about.radio {
		t.Errorf("About role should be an ordinary HMENU item: %+v", about)
	}
	if newMenuDefinition(nil, nil) != nil {
		t.Error("empty SetMenus kept a definition")
	}
}

func TestMenuCommandLimit(t *testing.T) {
	var ids []string
	entries := menuEntries([]platform.MenuItem{{ID: "first"}, {ID: "overflow"}}, &ids, 1)
	if !slices.Equal(ids, []string{"first"}) || entries[1].flags&mfGrayed == 0 || entries[1].command != 0 {
		t.Errorf("overflow reused a command: entries %+v, ids %q", entries, ids)
	}
}

func TestTrayMenuKeyLabels(t *testing.T) {
	items := []platform.MenuItem{
		{ID: "show", Title: "Show & Hide", KeyLabel: "Ctrl+H"},
		{Separator: true, KeyLabel: "Ctrl+Ignored"},
		{ID: "off", Title: "Disabled", KeyLabel: "Ctrl+U", Disabled: true},
		{ID: "more", Title: "More", KeyLabel: "Ctrl+P", Items: []platform.MenuItem{
			{ID: "more/sub", Title: "Sub", KeyLabel: "Ctrl+S"},
		}},
		{ID: "quit", Title: "Quit", KeyLabel: "Ctrl+Q"},
	}
	var ids []string
	entries := menuEntries(items, &ids, math.MaxInt)
	if !slices.Equal(ids, []string{"show", "off", "more/sub", "quit"}) {
		t.Fatalf("ids = %q", ids)
	}
	if entries[0].title != "Show && Hide\tCtrl+H" || entries[0].command != 1 {
		t.Errorf("show entry = %+v", entries[0])
	}
	if entries[1].flags != mfSeparator {
		t.Errorf("separator entry = %+v", entries[1])
	}
	if entries[2].title != "Disabled\tCtrl+U" || entries[2].flags&mfGrayed == 0 {
		t.Errorf("disabled entry = %+v", entries[2])
	}
	if entries[3].title != "More" || entries[3].flags&mfPopup == 0 {
		t.Errorf("submenu parent should ignore KeyLabel: %+v", entries[3])
	}
	if len(entries[3].children) != 1 || entries[3].children[0].title != "Sub\tCtrl+S" || entries[3].children[0].command != 3 {
		t.Errorf("submenu leaf entry = %+v", entries[3].children)
	}
	if entries[4].title != "Quit\tCtrl+Q" || entries[4].command != 4 {
		t.Errorf("quit entry = %+v", entries[4])
	}
}
