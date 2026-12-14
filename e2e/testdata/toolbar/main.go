// Command toolbar is the cross-platform real-window e2e fixture for ADR-065
// stage 3 (dynamic overflow on window resize, overflow menu interaction,
// orientation semantics, and RTL layout mirroring).
package main

import (
	"fmt"
	"log"
	"os"
	"runtime"

	"github.com/linuxsong/ambi/ui"
)

var control = ui.NewActionOf[string]("toolbar.control", ui.Mutate)

type view struct {
	rtl          bool
	bold         bool
	mode         int
	pinClicks    int
	exportClicks int
	penClicks    int
}

func isWaylandSession() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if backend := os.Getenv("AMBI_WINDOW_BACKEND"); backend == "wayland" {
		return true
	} else if backend == "x11" {
		return false
	}
	hasWayland := os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("WAYLAND_SOCKET") != ""
	return hasWayland && os.Getenv("DISPLAY") == ""
}

func (v *view) Render(cx *ui.Cx) ui.Element {
	size := cx.WindowSize()
	dir := ui.LayoutDirectionLeftToRight
	if v.rtl {
		dir = ui.LayoutDirectionRightToLeft
	}
	modeName := "List"
	if v.mode == 1 {
		modeName = "Grid"
	}

	return ui.Div().ID("root").Column().WidthFull().HeightFull().Padding(12).Gap(12).
		LayoutDirection(dir).
		Child(
			ui.Toolbar("tb").Label("Editor toolbar").WidthFull().Child(
				ui.ToolbarItem(ui.Button("pin", "Create new").Icon(ui.IconPlus).OnClick(func(*ui.Cx) {
					v.pinClicks++
				})).Pin(),
				ui.Button("bold", "Bold emphasis").Checked(v.bold).OnToggle(func(_ *ui.Cx, on bool) {
					v.bold = on
				}),
				ui.Divider(),
				ui.Button("export", "Export file").OnClick(func(*ui.Cx) {
					v.exportClicks++
				}),
				ui.ToolbarItem(
					ui.RadioGroup("mode", v.mode).Row().Label("View mode").
						OnSelect(func(_ *ui.Cx, m int) { v.mode = m }).
						Child(
							ui.Radio("list", 0).Text("List"),
							ui.Radio("grid", 1).Text("Grid"),
						),
				).Priority(ui.ToolbarPriorityLow).Overflow(
					ui.MenuRadioGroup("mode", v.mode).
						Item(0, ui.MenuItem{ID: "list", Title: "List"}).
						Item(1, ui.MenuItem{ID: "grid", Title: "Grid"}).
						OnSelect(func(_ *ui.Cx, m int) { v.mode = m }),
				),
			),
			ui.Toolbar("tb-vert").Vertical().Label("Drawing tools").Width(110).Child(
				ui.Button("pen", "Pen").OnClick(func(*ui.Cx) { v.penClicks++ }),
				ui.Divider(),
				ui.Button("erase", "Erase").OnClick(func(*ui.Cx) {}),
			),
			ui.Text(fmt.Sprintf("w=%.0f bold=%v mode=%s pin=%d export=%d pen=%d rtl=%v",
				size.Width, v.bold, modeName, v.pinClicks, v.exportClicks, v.penClicks, v.rtl)).ID("status"),
			ui.Text(fmt.Sprintf("%.0fx%.0f", size.Width, size.Height)).ID("win-size"),
		)
}

func main() {
	v := &view{}
	title := fmt.Sprintf("Ambi Toolbar E2E %d", os.Getpid())
	wayland := isWaylandSession()
	initWidth := float32(660)
	if wayland {
		// On Wayland headless compositors without client-initiated resize,
		// start narrow and toggle maximized state between narrow (245) and wide (output width).
		initWidth = 245
	}

	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		win := app.OpenWindow(ui.WindowOptions{
			Title:     title,
			Width:     initWidth,
			Height:    420,
			MinWidth:  200,
			MinHeight: 300,
		}, v)

		app.On(control.Handle(func(cx *ui.Cx, cmd string) error {
			switch cmd {
			case "wide":
				if wayland {
					if win.Size().Width < 500 {
						win.ToggleMaximize()
					}
				} else {
					return resizeNativeWindow(title, win.Size().Width, 660, 420)
				}
			case "narrow":
				if wayland {
					if win.Size().Width >= 500 {
						win.ToggleMaximize()
					}
				} else {
					return resizeNativeWindow(title, win.Size().Width, 245, 420)
				}
			case "ltr":
				v.rtl = false
				cx.NotifyView(v)
			case "rtl":
				v.rtl = true
				cx.NotifyView(v)
			default:
				return fmt.Errorf("unknown toolbar control %q", cmd)
			}
			return nil
		}))
	})
	if err != nil {
		log.Fatal(err)
	}
}
