// Notes is a two-pane note-taking app built with ambi: searchable list,
// resizable sidebar, context menus, confirm dialog, multi-line editor and
// changeable keyboard shortcuts.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	def := ""
	if dir, err := os.UserConfigDir(); err == nil {
		def = filepath.Join(dir, "ambi-notes", "notes.json")
	}
	path := flag.String("file", def, "JSON file to store notes in (empty: memory only)")
	flag.Parse()
	notes, err := NewNotes(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.SetMenus(notes.Menus()...)
		app.OpenWindow(ui.WindowOptions{Title: "Notes", Width: 900, Height: 620, MinWidth: 600, MinHeight: 400}, notes)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
