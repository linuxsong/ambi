// Todo is a complete to-do list application built with ambi.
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
		def = filepath.Join(dir, "ambi-todo", "todos.json")
	}
	path := flag.String("file", def, "JSON file to store tasks in (empty: memory only)")
	flag.Parse()
	todos, err := NewTodos(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		todos.setMenus(app)
		app.OpenWindow(ui.WindowOptions{Title: "Todos", Width: 560, Height: 640, MinWidth: 420, MinHeight: 360}, todos)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// setMenus publishes the current filter and task command availability.
func (t *Todos) setMenus(app *ui.App) error {
	return app.SetMenus(ui.Menu{Title: "Tasks", Items: []ui.MenuItem{
		{Title: "New Task", Keys: "mod-n", Action: FocusNew},
		{Title: "Mark All Complete", Action: ToggleAll},
		{Title: "Show", ID: "show", Items: []ui.MenuItem{
			ui.MenuRadioGroup("filter", t.filter).
				Item(FilterAll, ui.MenuItem{ID: FilterAll, Title: "All", Keys: "mod-1"}).
				Item(FilterActive, ui.MenuItem{ID: FilterActive, Title: "Active", Keys: "mod-2"}).
				Item(FilterCompleted, ui.MenuItem{ID: FilterCompleted, Title: "Completed", Keys: "mod-3"}).
				Action(SetFilter),
		}},
		{Separator: true},
		{Title: "Clear Completed…", Keys: "mod-shift-backspace", Action: ConfirmClear, Disabled: t.remaining() == len(t.items)},
	}})
}
