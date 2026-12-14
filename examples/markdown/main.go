// Markdown is a small Markdown viewer: headings, paragraphs with bold,
// italic, code and links, lists, block quotes, code blocks and rules,
// rendered with ui.Rich. Usage: markdown [file.md]
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	flag.Parse()
	v := NewViewer()
	if flag.NArg() == 1 {
		if err := v.Load(flag.Arg(0)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.SetMenus(ui.Menu{Title: "File", Items: []ui.MenuItem{{Title: "Open…", Keys: "mod-o", Action: OpenFile}}})
		app.OpenWindow(ui.WindowOptions{Title: "Markdown", Width: 820, Height: 760, MinWidth: 420, MinHeight: 300}, v)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
