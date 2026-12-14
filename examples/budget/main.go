// Budget is a personal expense tracker built with ambi: validated form,
// filterable list, edit dialog, summary bars and JSON persistence.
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
		def = filepath.Join(dir, "ambi-budget", "expenses.json")
	}
	path := flag.String("file", def, "JSON file to store expenses in (empty: memory only)")
	flag.Parse()
	b, err := NewBudget(*path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	err = ui.Run(ui.AppOptions{}, func(app *ui.App) {
		setup(app)
		app.OpenWindow(ui.WindowOptions{Title: "Budget", Width: 900, Height: 640, MinWidth: 680, MinHeight: 420}, b)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
