package main

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestGalleryImageSources(t *testing.T) {
	gallery := NewGallery()
	w := ui.NewHeadless(gallery, ui.HeadlessOptions{Width: 920, Height: 1100})
	defer w.Close()
	must(t, w.Click("gallery/nav/visuals"))
	w.Settle()
	const panel = "gallery/page/visuals/image-sources/"
	checkImage := func(label string) {
		t.Helper()
		w.Settle()
		n := w.Find(panel + "preview")
		if n == nil || n.Role != string(ui.RoleImage) || n.Label != label || n.Bounds[2] != 192 || n.Bounds[3] != 128 {
			t.Fatalf("preview %q: %+v", label, n)
		}
	}
	checkImage("Embedded tiles")
	n := w.Find(panel + "density")
	if n == nil || n.Role != string(ui.RoleImage) || n.Bounds[2] != 96 || n.Bounds[3] != 64 {
		t.Fatalf("2× natural size: %+v", n)
	}
	must(t, w.Click(panel+"bytes"))
	checkImage("Encoded stripes")

	must(t, w.Click(panel+"fetcher"))
	checkImage("Custom fetched stripes")

	// Tests run from this package rather than the repository root.
	// ImageFile is intentionally unsupported on js/wasm (returns ui.ErrUnsupported).
	if runtime.GOOS != "js" {
		path, err := filepath.Abs(galleryTilesImage)
		must(t, err)
		must(t, w.Click(panel+"path"))
		must(t, w.Press("mod-a"))
		w.Type(path)
		must(t, w.Click(panel+"file"))
		checkImage("Local image")
	}

	must(t, w.Click(panel+"fail"))
	w.Settle()
	const retry = panel + "preview/retry"
	if w.Find(retry) == nil {
		t.Fatal("missing Retry button in the failed preview")
	}
	w.Focus(panel + "open-preview")
	must(t, w.Press("tab"))
	if got := w.Focused(); got != retry {
		t.Fatalf("Tab focused %q, want %q", got, retry)
	}
	must(t, w.Press("enter"))
	checkImage("Retry demo image")
	if w.Find(retry) != nil {
		t.Fatal("Retry was still mounted after the image loaded")
	}
	if errors := w.Errors(); len(errors) != 0 {
		t.Fatal(errors)
	}
}
