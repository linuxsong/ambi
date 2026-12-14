// Kanban is a kanban board built with ambi: columns of cards with drag and
// drop, keyboard moves, undo/redo, a modal editor and a simulated background
// sync that persists to JSON.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	path := flag.String("file", "", "JSON file to store the board in (empty: memory only)")
	every := flag.Duration("sync", 2*time.Second, "background sync interval (0 disables)")
	flag.Parse()
	board, err := NewBoard(*path, *every)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		board.setup(app)
		app.OpenWindow(ui.WindowOptions{Title: "Kanban", Width: 960, Height: 640, MinWidth: 640, MinHeight: 400}, board)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if err != nil || board.syncErr != "" {
		os.Exit(1)
	}
}

// setup installs the menus; their Keys are also the keyboard shortcuts.
// Focused text fields keep their editing keys (mod-z, alt-arrows, delete).
// The Card items act on the focused card.
func (b *Board) setup(app *ui.App) {
	// On macOS logout Run may never return. Flush on the UI thread here.
	app.OnQuit(func() {
		b.Stop()
		if err := b.sync(); err != nil {
			fmt.Fprintln(os.Stderr, b.status())
		}
	})
	app.SetMenus(ui.Menu{Title: "Board", Items: []ui.MenuItem{
		{Title: "Undo", Keys: "mod-z", Action: Undo},
		{Title: "Redo", Keys: "mod-shift-z", Action: Redo},
		{Separator: true},
		{Title: "Sync Now", Keys: "mod-s", Action: SyncNow},
		{Title: "Toggle Dark Mode", Keys: "mod-shift-d", Action: ToggleDark},
	}}, ui.Menu{Title: "Card", Items: []ui.MenuItem{
		{Title: "Move Left", Keys: "alt-left", Action: MoveFocusedLeft},
		{Title: "Move Right", Keys: "alt-right", Action: MoveFocusedRight},
		{Title: "Move Up", Keys: "alt-up", Action: MoveFocusedUp},
		{Title: "Move Down", Keys: "alt-down", Action: MoveFocusedDown},
		{Separator: true},
		{Title: "Delete", Keys: "delete", Action: DeleteFocused},
	}})
	app.BindKeys(ui.Key("backspace", DeleteFocused))
}
