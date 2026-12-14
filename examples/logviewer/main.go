// Logviewer opens large log files with filtering, search and a virtual list.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/linuxsong/ambi/ui"
)

func main() {
	generate := flag.Int("generate", 0, "show N synthetic log lines instead of a file")
	flag.Parse()
	v := NewViewer()
	switch {
	case *generate > 0:
		l, err := Index(fmt.Sprintf("synthetic-%d.log", *generate), Generate(*generate), nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		v.SetLog(l)
		v.visible, _ = l.Filter(Query{}, nil)
	case flag.NArg() == 1:
		l, err := Load(flag.Arg(0), nil)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		v.SetLog(l)
		v.visible, _ = l.Filter(Query{}, nil)
	}
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.BindKeys(ui.Key("mod-c", CopySelected))
		app.SetMenus(ui.Menu{Title: "File", Items: []ui.MenuItem{
			{Title: "Open…", Keys: "mod-o", Action: OpenFile},
			{Title: "Find", Keys: "mod-f", Action: FocusSearch},
		}})
		app.OpenWindow(ui.WindowOptions{Title: "Log Viewer", Width: 1100, Height: 720, MinWidth: 640, MinHeight: 400}, v)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
