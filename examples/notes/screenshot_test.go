package main

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// TestScreenshot writes notes.png and notes-shortcuts.png (the shortcuts
// panel while recording) to $AMBI_SCREENSHOT_DIR for visual review.
func TestScreenshot(t *testing.T) {
	dir := os.Getenv("AMBI_SCREENSHOT_DIR")
	n, _ := NewNotes("")
	w := ui.NewHeadless(n, ui.HeadlessOptions{Width: 900, Height: 620, Scale: 2, SystemFonts: true})
	defer w.Close()
	for _, s := range []struct{ title, body string }{
		{"Groceries", "milk\neggs\n面包"},
		{"Ideas", "A notes app written with ambi: TextArea, List, Select, Overlay and context menus."},
		{"Meeting 11/10", "Agenda:\n1. Review ambi\n2. Ship it"},
	} {
		must(t, w.Click("notes/sidebar/new"))
		must(t, w.Press("mod-a"))
		w.Type(s.title)
		must(t, w.Click(n.bodyField.ID()))
		w.Type(s.body)
	}
	must(t, w.Click("notes/sidebar/list/2/item"))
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
	shot("notes.png")
	must(t, w.Click("notes/sidebar/shortcuts"))
	must(t, w.Click("notes/shortcuts/rows/row1/change"))
	must(t, w.Press("mod-a"))
	must(t, w.Click("notes/shortcuts/rows/row0/change"))
	shot("notes-shortcuts.png")
}
