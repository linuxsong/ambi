// Query is a log search box modelled on Tencent CLS and welog's query
// editor: "search | SQL" in a ui.Editor with syntax highlighting, and
// completion of history, fields, operators, field values (from a simulated
// server), SQL keywords and functions.
package main

import (
	"fmt"
	"os"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	q := NewQuery()
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		q.setDark(app, app.SystemPreferences().Appearance == ui.AppearanceDark)
		app.OnSystemPreferencesChange(func(p ui.SystemPreferences) { q.setDark(app, p.Appearance == ui.AppearanceDark) })
		app.OpenWindow(ui.WindowOptions{Title: "Log Search", Width: 900, Height: 520, MinWidth: 520, MinHeight: 300}, q)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
