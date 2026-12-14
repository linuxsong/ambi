// Command traypanel runs ui.Run with zero normal windows and a single ui.Tray
// configured with a static popup panel, for Wayland compositor reopen tests.
package main

import (
	"flag"
	"image"
	"image/color"
	"log"

	"github.com/linuxsong/ambi/ui"
)

var quitAction = ui.NewAction("traypanel.quit", ui.Mutate)

func trayIcon() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 36, 36))
	for y := range 36 {
		for x := range 36 {
			if dx, dy := x-18, y-18; dx*dx+dy*dy <= 14*14 {
				img.Set(x, y, color.Black)
			}
		}
	}
	return img
}

type panelView struct{}

func (*panelView) Render(*ui.Cx) ui.Element {
	return ui.Div().ID("panel").Width(320).Height(420).
		Background(ui.RGB(0x264073)).
		Padding(16).
		Child(ui.Text("Tray Panel").ID("title").TextColor(ui.RGB(0xffffff)))
}

func main() {
	withCallback := flag.Bool("with-on-open-change", false, "attach OnOpenChange callback to TrayPanelOptions")
	flag.Parse()

	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		app.SetQuitOnLastWindowClosed(false)
		app.On(quitAction.Handle(func(*ui.Cx) error {
			app.Quit()
			return nil
		}))

		panelOpts := &ui.TrayPanelOptions{
			Width:  320,
			Height: 420,
			Root:   &panelView{},
		}
		if *withCallback {
			panelOpts.OnOpenChange = func(open bool) {
				log.Printf("traypanel: on_open_change open=%v", open)
			}
		}

		if _, err := app.NewTray(ui.TrayOptions{
			Icon:     trayIcon(),
			Template: true,
			Tooltip:  "ambi traypanel e2e",
			Panel:    panelOpts,
		}); err != nil {
			log.Fatalf("NewTray: %v", err)
		}
	})
	if err != nil {
		log.Fatal(err)
	}
}
