// Command wayland exercises two independently animated native windows. The
// same executable also supplies the fixed workload for both Linux backends.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"

	"github.com/linuxsong/ambi/ui"
)

var control = ui.NewActionOf[string]("fixture.control", ui.Mutate)

type view struct {
	title  string
	ticks  int
	value  int
	stopAt int
}

func (v *view) Render(cx *ui.Cx) ui.Element {
	v.ticks++
	if v.stopAt > 0 && v.ticks >= v.stopAt {
		cx.App().Post(cx.App().Quit)
	} else {
		cx.RequestAnimationFrame()
	}
	size := cx.WindowSize()
	return ui.Div().ID("fixture").Column().WidthFull().HeightFull().
		Child(ui.Text(v.title)).
		Child(ui.Text(fmt.Sprintf("tick %d", v.ticks)).ID("tick")).
		Child(ui.Text(fmt.Sprint(v.value)).ID("value")).
		Child(ui.Text(fmt.Sprintf("%.0fx%.0f", size.Width, size.Height)).ID("size"))
}

func main() {
	frames := flag.Int("frames", 0, "quit after this many renders of the primary window")
	deferPeer := flag.Bool("defer-peer", false, "open the peer on the fixture's open-peer action")
	flag.Parse()
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		primary := &view{title: "WSI target", stopAt: *frames}
		app.OpenWindow(ui.WindowOptions{Title: primary.title, Width: 300, Height: 240}, primary)
		if *frames > 0 {
			return
		}
		peer := &view{title: "WSI peer"}
		var w *ui.Window
		openPeer := func() {
			if w == nil {
				w = app.OpenWindow(ui.WindowOptions{Title: peer.title, Width: 180, Height: 120}, peer)
			}
		}
		if !*deferPeer {
			openPeer()
		}
		app.On(control.Handle(func(cx *ui.Cx, action string) error {
			switch action {
			case "open-peer":
				openPeer()
			case "increment":
				primary.value++
				cx.NotifyView(primary)
			case "cover", "uncover":
				if w == nil {
					return fmt.Errorf("peer window is not open")
				}
				w.ToggleMaximize()
			case "minimize":
				cx.Window().Minimize()
			case "choose":
				app.OpenFiles(context.Background(), ui.OpenFileOptions{Title: "Ambi chooser test"}, func(files []ui.FileHandle, err error) {
					for _, f := range files {
						_ = f.Close()
					}
					if err != nil {
						log.Print(err)
					}
				})
			default:
				return fmt.Errorf("unknown fixture action %q", action)
			}
			return nil
		}))
	})
	if err != nil {
		log.Fatal(err)
	}
}
