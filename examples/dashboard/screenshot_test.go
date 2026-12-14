package main

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// TestScreenshot writes dashboard PNGs to $AMBI_SCREENSHOT_DIR for visual
// review: the whole hour with a tooltip, and a zoomed, filtered state.
func TestScreenshot(t *testing.T) {
	dir := os.Getenv("AMBI_SCREENSHOT_DIR")
	d := NewDashboard(testMetrics())
	w := ui.NewHeadless(d, ui.HeadlessOptions{Width: 1280, Height: 940, Scale: 2, SystemFonts: true})
	defer w.Close()
	shot := func(name string) {
		t.Helper()
		img, err := w.Screenshot()
		if errs := w.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
		if gpu, ok := errors.AsType[*ui.GPUError](err); errors.Is(err, ui.ErrNoRenderer) &&
			(!ok || gpu.Stage == ui.GPUStageLibrary || gpu.Stage == ui.GPUStageAdapter || gpu.Stage == ui.GPUStageDevice) {
			t.Skip(err)
		}
		must(t, err)
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name))
		must(t, err)
		defer f.Close()
		must(t, png.Encode(f, img))
	}

	// Hover a bucket of the log histogram during the incident to show the
	// custom tooltip.
	b := w.Find("dash/logs/plot").Bounds
	w.HoverAt(b[0]+b[2]*0.72, b[1]+b[3]*0.5)
	shot("dashboard.png")

	// Zoom to the incident and filter 5xx.
	brush(t, w, "dash/qps", 0.55, 0.85)
	must(t, w.Dispatch(FilterStatus.With("5xx")))
	l := w.Find("dash/latency/plot").Bounds
	w.HoverAt(l[0]+l[2]*0.5, l[1]+l[3]*0.5)
	shot("dashboard-zoomed.png")

	w.Run(func(app *ui.App) { app.SetTheme(ui.DarkTheme()) })
	w.LeaveWindow()
	shot("dashboard-dark.png")
}
