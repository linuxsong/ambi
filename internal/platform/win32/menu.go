package win32

import (
	"math"
	"strings"

	"github.com/linuxsong/ambi/internal/platform"
)

// menuDefinition owns the command IDs and callback for one SetMenus call.
// Windows share this immutable description, but build separate HMENUs.
type menuDefinition struct {
	items    []menuEntry
	ids      []string // indexed by command minus one
	onSelect func(string)
}

type menuEntry struct {
	title    string
	flags    uintptr
	radio    bool
	command  uintptr
	children []menuEntry
}

const (
	mfGrayed    = 0x1
	mfChecked   = 0x8
	mfPopup     = 0x10
	mfSeparator = 0x800

	miimState   = 0x1
	miimID      = 0x2
	miimSubmenu = 0x4
	miimString  = 0x40
	miimFType   = 0x100

	mftString     = 0x0
	mftRadioCheck = 0x200
	mftSeparator  = 0x800

	mfsGrayed  = 0x3
	mfsChecked = 0x8
)

func menuTitle(title, keyLabel string) string {
	title = strings.ReplaceAll(title, "&", "&&")
	if keyLabel != "" {
		title += "\t" + keyLabel
	}
	return title
}

func newMenuDefinition(menus []platform.Menu, onSelect func(string)) *menuDefinition {
	if len(menus) == 0 {
		return nil
	}
	d := &menuDefinition{onSelect: onSelect}
	for _, m := range menus {
		d.items = append(d.items, menuEntry{
			title: menuTitle(m.Title, ""), flags: mfPopup,
			children: menuEntries(m.Items, &d.ids, math.MaxUint16),
		})
	}
	return d
}

// menuEntries assigns commands in display order. WM_COMMAND carries 16
// bits; TrackPopupMenuEx returns the tray command directly as a UINT.
func menuEntries(items []platform.MenuItem, ids *[]string, limit int) []menuEntry {
	entries := make([]menuEntry, len(items))
	for i, item := range items {
		e := &entries[i]
		if item.Separator {
			e.flags = mfSeparator
			continue
		}
		label := item.KeyLabel
		if item.Items != nil {
			label = ""
		}
		e.title = menuTitle(item.Title, label)
		if item.Checked {
			e.flags |= mfChecked
		}
		if item.Disabled {
			e.flags |= mfGrayed
		}
		switch {
		case item.Items != nil:
			e.flags |= mfPopup
			e.children = menuEntries(item.Items, ids, limit)
		case len(*ids) < limit:
			if item.Kind == platform.MenuItemRadio {
				e.radio = true
			}
			*ids = append(*ids, item.ID)
			e.command = uintptr(len(*ids))
		default:
			if item.Kind == platform.MenuItemRadio {
				e.radio = true
			}
			e.flags |= mfGrayed
		}
	}
	return entries
}
