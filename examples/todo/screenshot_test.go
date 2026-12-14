package main

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// TestScreenshot writes todo.png to $AMBI_SCREENSHOT_DIR for visual review.
func TestScreenshot(t *testing.T) {
	dir := os.Getenv("AMBI_SCREENSHOT_DIR")
	todos, _ := NewTodos("")
	w := ui.NewHeadless(todos, ui.HeadlessOptions{Width: 560, Height: 640, Scale: 2, SystemFonts: true})
	defer w.Close()
	for _, s := range []string{"Buy milk", "Write the quarterly report for the team", "Call mom", "整理房间"} {
		must(t, w.Click("todo/new"))
		w.Type(s)
		must(t, w.Press("enter"))
	}
	must(t, w.Click("todo/items/1/done"))
	must(t, w.Hover("todo/items/2/edit"))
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
	f, err := os.Create(filepath.Join(dir, "todo.png"))
	must(t, err)
	defer f.Close()
	must(t, png.Encode(f, img))
}
