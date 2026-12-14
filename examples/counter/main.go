// Counter is the smallest ambi application.
package main

import (
	"fmt"
	"os"

	"github.com/linuxsong/ambi/ui"
)

// Counter counts button presses.
type Counter struct{ count int }

// Render describes the counter UI.
func (c *Counter) Render(cx *ui.Cx) ui.Element {
	return ui.Div().Column().Gap(12).Padding(24).AlignItems(ui.Center).JustifyContent(ui.Center).
		Child(ui.Text(fmt.Sprintf("Count: %d", c.count)).TextRole(ui.TextRoleDisplay)).
		Child(ui.Div().Row().Gap(8).
			Child(ui.Button("dec", "−").OnClick(func(cx *ui.Cx) { c.count-- })).
			Child(ui.Button("inc", "Increment").Primary().OnClick(func(cx *ui.Cx) { c.count++ })))
}

func main() {
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.OpenWindow(ui.WindowOptions{Title: "Counter", Width: 360, Height: 240}, &Counter{})
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
