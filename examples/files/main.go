// Files is a read-only file browser built with ambi: a lazily listed folder
// tree, a sortable and filterable virtual list of entries, and a preview of
// images and text files. Listing and decoding run on goroutines.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	home, _ := os.UserHomeDir()
	root := flag.String("root", home, "folder shown at the top of the tree")
	flag.Parse()
	abs, err := filepath.Abs(*root)
	if err == nil {
		var info os.FileInfo
		if info, err = os.Stat(abs); err == nil && !info.IsDir() {
			err = fmt.Errorf("%s is not a folder", abs)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "files:", err)
		os.Exit(2)
	}
	b := NewBrowser(abs)
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		setup(app)
		app.OpenWindow(ui.WindowOptions{Title: "Files — " + abs, Width: 1180, Height: 720, MinWidth: 760, MinHeight: 420}, b)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// setup installs the menu bar; its Keys are also the shortcuts.
func setup(app *ui.App) {
	app.SetMenus(ui.Menu{Title: "Go", Items: []ui.MenuItem{
		{Title: "Go Up", Keys: "mod-up", Action: GoUp},
		{Title: "Refresh", Keys: "mod-r", Action: Refresh},
		{Separator: true},
		{Title: "Toggle Hidden Files", Keys: "mod-shift-.", Action: ToggleHidden},
	}})
}
