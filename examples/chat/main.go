// Chat is a chat client built with ambi against a simulated in-process
// server: a searchable conversation sidebar with unread counts, a message
// list that sticks to the bottom, a multi-line composer, conversations in
// their own windows and a Settings window that applies to all windows.
package main

import (
	"fmt"
	"os"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	c := NewChat(DefaultServer(), time.Now)
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		c.Setup(app, app.OpenWindow(c.MainOptions(), c.main))
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
