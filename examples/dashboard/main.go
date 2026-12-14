// Dashboard is a service monitoring dashboard built with the chart package:
// metric cards with sparklines, a brushable request rate chart, latency
// percentiles, a status code donut that filters, errors by endpoint and a
// log volume histogram composed from layers. Data is generated from a fixed
// seed: one point per minute for the last hour.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	d := NewDashboard(Generate(time.Now().Truncate(time.Minute), 42))
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		setup(app)
		app.OpenWindow(ui.WindowOptions{Title: "Dashboard", Width: 1280, Height: 900, MinWidth: 900, MinHeight: 600}, d)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// setup installs the menus; their Keys are also the keyboard shortcuts.
func setup(app *ui.App) {
	app.SetMenus(ui.Menu{Title: "View", Items: []ui.MenuItem{
		{Title: "Reset Zoom", Keys: "mod-0", Action: ResetZoom},
		{Title: "Clear Status Filter", Keys: "mod-shift-backspace", Action: FilterStatus.With("")},
	}})
}
