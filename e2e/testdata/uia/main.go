// Command uia is a deterministic e2e fixture for Windows UI Automation
// (ADR-031 stage 2). It exposes a focused set of interactive ambi widgets
// so an out-of-process COM UIA3 client can inspect roles, names, values,
// states, bounds, focus, password masking, and reverse pattern actions.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/linuxsong/ambi/e2e/uiafixture"
	"github.com/linuxsong/ambi/ui"
)

func main() {
	view := uiafixture.NewView()
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		title := fmt.Sprintf("Ambi UIA fixture %d", os.Getpid())
		win := app.OpenWindow(ui.WindowOptions{
			Title:  title,
			Width:  uiafixture.Width,
			Height: uiafixture.Height,
		}, view)
		win.Activate()
		app.On(uiafixture.ActivateAction.Handle(func(*ui.Cx) error {
			win.Activate()
			return nil
		}))
	})
	if err != nil {
		log.Fatal(err)
	}
}
