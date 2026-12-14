// The packaged fixture checks its console attachment and the DPI awareness
// from its manifest before opening a window. The VM test drives it through
// standard pipes with AMBI_AGENT=stdio.
package main

import (
	"fmt"
	"log"
	"os"

	"github.com/linuxsong/ambi/ui"
	"golang.org/x/sys/windows"
)

type view struct{}

func (view) Render(*ui.Cx) ui.Element {
	return ui.Div().Child(ui.Text("Packaged window").ID("greeting").FontSize(28))
}

func main() {
	console, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	if console != 0 {
		log.Fatal("GUI executable started with a console")
	}
	// The platform sets per-monitor V2 itself when ui.Run starts it, so only
	// the manifest can have set the awareness this early.
	user32 := windows.NewLazySystemDLL("user32.dll")
	awareness, _, _ := user32.NewProc("GetDpiAwarenessContextForProcess").Call(uintptr(windows.CurrentProcess()))
	const perMonitorV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2
	if equal, _, _ := user32.NewProc("AreDpiAwarenessContextsEqual").Call(awareness, perMonitorV2); equal == 0 {
		log.Fatalf("manifest did not make the process per-monitor V2 DPI aware (context %#x)", awareness)
	}
	err := ui.Run(ui.AppOptions{}, func(app *ui.App) {
		title := fmt.Sprintf("Ambi packaged fixture %d", os.Getpid())
		app.OpenWindow(ui.WindowOptions{Title: title, Width: 320, Height: 160}, view{})
	})
	if err != nil {
		log.Fatal(err)
	}
}
