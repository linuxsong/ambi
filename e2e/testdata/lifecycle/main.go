// Command lifecycle is the e2e fixture for hiding windows and quitting
// (ADR-011). It keeps running without windows. Agents drive it through
// named actions; OnQuit writes the file given as the first argument.
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"log"
	"os"

	"github.com/linuxsong/ambi/ui"
)

var (
	show      = ui.NewAction("lifecycle.show", ui.Interact)
	hide      = ui.NewAction("lifecycle.hide", ui.Interact)
	closeWin  = ui.NewAction("lifecycle.close", ui.Mutate)
	openWin   = ui.NewAction("lifecycle.open", ui.Mutate)
	bump      = ui.NewAction("lifecycle.bump", ui.Mutate)
	allowQuit = ui.NewAction("lifecycle.allow_quit", ui.Mutate)
	quit      = ui.NewAction("lifecycle.quit", ui.Mutate)
	pin       = ui.NewAction("lifecycle.pin", ui.Mutate)
)

type view struct {
	count   int
	status  string
	tray    string
	name    string
	canQuit bool
	pinned  bool
}

func (v *view) Render(*ui.Cx) ui.Element {
	return ui.Div().ID("fixture").Column().Padding(10).Gap(5).
		Child(ui.Text(fmt.Sprintf("count: %d", v.count)).ID("count")).
		Child(ui.Text("status: " + v.status).ID("status")).
		Child(ui.Text("tray: " + v.tray).ID("tray")).
		Child(ui.TextField("name", v.name).OnChange(func(_ *ui.Cx, s string) { v.name = s }).Width(200))
}

// trayIcon is a filled circle for a template image.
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

func (v *view) trayMenu() []ui.MenuItem {
	return []ui.MenuItem{
		{Title: "Show", Action: show},
		ui.MenuCheckboxItem(v.pinned, ui.MenuItem{Title: "Pinned", Action: pin}),
		ui.MenuSeparator,
		{Title: "Quit", Action: quit},
	}
}

func main() {
	hiddenCap := flag.String("hidden-cap", "", "hidden window agent capability: read, interact, mutate")
	flag.Parse()
	if flag.NArg() < 1 {
		log.Fatal("usage: lifecycle [-hidden-cap=read|interact|mutate] <marker-file>")
	}
	marker := flag.Arg(0)
	v := &view{}
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		switch *hiddenCap {
		case "":
			// Keep the framework default (ui.Read).
		case "read":
			app.SetAgentHiddenWindowCapability(ui.Read)
		case "interact":
			app.SetAgentHiddenWindowCapability(ui.Interact)
		case "mutate":
			app.SetAgentHiddenWindowCapability(ui.Mutate)
		default:
			log.Fatalf("unknown -hidden-cap %q", *hiddenCap)
		}
		var main *ui.Window
		open := func() {
			main = app.OpenWindow(ui.WindowOptions{Title: "Lifecycle", Width: 320, Height: 200,
				OnCloseRequest: func(cx *ui.Cx) bool { cx.Window().Hide(); return false },
			}, v)
		}
		app.SetQuitOnLastWindowClosed(false)
		open()
		tray, err := app.NewTray(ui.TrayOptions{Icon: trayIcon(), Template: true, Tooltip: "ambi lifecycle",
			Menu: v.trayMenu(), OnActivate: func() { main.Activate() }})
		switch {
		case err != nil:
			v.tray = "error " + err.Error()
		case app.TrayAvailable():
			v.tray = "on"
		default:
			v.tray = "unavailable"
		}
		app.OnTrayAvailableChange(func(available bool) { v.tray = fmt.Sprint("available ", available) })
		app.On(pin.Handle(func(*ui.Cx) error {
			v.pinned = !v.pinned
			if tray != nil {
				return tray.SetMenu(v.trayMenu())
			}
			return nil
		}))
		app.On(show.Handle(func(*ui.Cx) error { main.Activate(); return nil }))
		app.On(hide.Handle(func(*ui.Cx) error { main.Hide(); return nil }))
		app.On(closeWin.Handle(func(*ui.Cx) error { main.Close(); return nil }))
		app.On(openWin.Handle(func(cx *ui.Cx) error {
			if cx.Window() != nil {
				return fmt.Errorf("open: a window is open")
			}
			open()
			return nil
		}))
		app.On(bump.Handle(func(*ui.Cx) error { v.count++; return nil }))
		app.On(allowQuit.Handle(func(*ui.Cx) error { v.canQuit = true; return nil }))
		app.On(quit.Handle(func(*ui.Cx) error { app.RequestQuit(); return nil }))
		app.OnQuitRequest(func() bool {
			if !v.canQuit {
				v.status = "quit refused"
			}
			return v.canQuit
		})
		app.OnActivation(func(ev ui.ActivationEvent) {
			if ev.Kind == ui.ActivationReopen {
				main.Activate()
			}
		})
		app.OnQuit(func() {
			if err := os.WriteFile(marker, []byte(fmt.Sprintf("quit with count %d, visible %v", v.count, main.Visible())), 0o600); err != nil {
				log.Print(err)
			}
		})
	})
	if err != nil {
		log.Fatal(err)
	}
}
