package main

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

// All GPU errors match ErrNoRenderer, including failures after startup.
func rendererUnavailable(err error) bool {
	if gpu, ok := errors.AsType[*ui.GPUError](err); ok {
		return gpu.Stage == ui.GPUStageLibrary || gpu.Stage == ui.GPUStageAdapter || gpu.Stage == ui.GPUStageDevice
	}
	return errors.Is(err, ui.ErrNoRenderer)
}

func TestRendererUnavailable(t *testing.T) {
	for _, tc := range []struct {
		err  error
		skip bool
	}{
		{ui.ErrNoRenderer, true},
		{&ui.GPUError{Stage: ui.GPUStageLibrary}, true},
		{&ui.GPUError{Stage: ui.GPUStageAdapter}, true},
		{&ui.GPUError{Stage: ui.GPUStageDevice}, true},
		{&ui.GPUError{Stage: ui.GPUStageSurface}, false},
		{&ui.GPUError{Stage: ui.GPUStageDeviceLost}, false},
		{errors.New("no presented frame"), false},
	} {
		if got := rendererUnavailable(fmt.Errorf("screenshot: %w", tc.err)); got != tc.skip {
			t.Errorf("%v: skip = %v, want %v", tc.err, got, tc.skip)
		}
	}
}

func screenshot(t *testing.T, w *ui.Headless) *image.RGBA {
	t.Helper()
	img, err := w.Screenshot()
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
	if rendererUnavailable(err) {
		t.Skip(err)
	}
	must(t, err)
	return img
}

func capture(t *testing.T, w *ui.Headless, name string) {
	t.Helper()
	w.Settle()
	img := screenshot(t, w)
	if dir := os.Getenv("AMBI_SCREENSHOT_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "gallery-"+name+".png"))
		must(t, err)
		defer f.Close()
		must(t, png.Encode(f, img))
	}
}

// TestScreenshot renders every section and optionally writes PNGs for review.
func TestScreenshot(t *testing.T) {
	g := NewGallery()
	w := ui.NewHeadless(g, ui.HeadlessOptions{Width: 920, Height: 680, Scale: 2, SystemFonts: true})
	defer w.Close()
	visit := func(page string) {
		t.Helper()
		id := "gallery/nav/" + page
		w.Focus(id) // Reveal entries below the fold before hit testing.
		must(t, w.Click(id))
		if n := w.Find(id); n == nil || !n.Selected {
			t.Fatalf("page %s was not selected", page)
		}
	}
	for _, page := range g.sections {
		visit(page.id)
		capture(t, w, page.id)
	}
	// The View menu with its Zoom submenu open.
	visit("visuals")
	must(t, w.Click("gallery/page/visuals/view"))
	must(t, w.Hover("gallery/page/visuals/view/menu/zoom"))
	capture(t, w, "menu")
}

// TestScreenshotIconsGrid renders all built-in icons and RTL aliases together.
func TestScreenshotIconsGrid(t *testing.T) {
	w := ui.NewHeadless(newIconsPage(), ui.HeadlessOptions{Width: 960, Height: 1600, Scale: 2, SystemFonts: true})
	defer w.Close()
	capture(t, w, "icons-grid")
}
