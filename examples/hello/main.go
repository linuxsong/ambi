// Hello shows a single line of text in a window.
package main

import (
	"fmt"
	"os"

	"github.com/linuxsong/ambi/ui"
)

// Hello greets the world.
type Hello struct{}

// Render describes the greeting.
func (h *Hello) Render(cx *ui.Cx) ui.Element {
	return ui.Div().AlignItems(ui.Center).JustifyContent(ui.Center).
		Child(ui.Text("Hello, World!").TextRole(ui.TextRoleDisplay))
}

func main() {
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Hello", Width: 360, Height: 240}, &Hello{})
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
