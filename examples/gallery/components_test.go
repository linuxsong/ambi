package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestRatingComponent(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must(t, w.Click("gallery/nav/components"))
	const pg = "gallery/page/components/"
	summary := func() string { return w.Find(pg + "summary").Label }

	// Click the fourth star of the food rating.
	stars := w.Find(pg + "food/stars")
	if stars == nil {
		t.Fatal("no food/stars")
	}
	b := stars.Bounds
	w.ClickAt(b[0]+3.5*starSize, b[1]+b[3]/2)
	if got := summary(); got != "Food 4, service 0" {
		t.Fatalf("after click: %q", got)
	}
	if got := w.Find(pg + "food").Value; got != "4 of 5" {
		t.Fatalf("food value %q", got)
	}

	// Hovering previews on the rating's own child view only: the page
	// that owns the value is not re-rendered.
	must(t, w.Hover(pg+"summary")) // leave the food rating first
	before := w.Renders()
	must(t, w.Hover(pg+"service/stars"))
	if got := w.Find(pg + "service/value").Label; got != "3/5" {
		t.Fatalf("hover preview %q", got)
	}
	if n := w.Renders() - before; n != 1 {
		t.Fatalf("hover rendered %d views, want 1", n)
	}
	if got := summary(); got != "Food 4, service 0" {
		t.Fatalf("hover changed the value: %q", got)
	}

	// Keyboard and Agent action on the focused rating; the other rating
	// keeps its own state.
	w.Focus(pg + "service")
	must(t, w.Press("end"))
	must(t, w.Press("left"))
	if got := summary(); got != "Food 4, service 4" {
		t.Fatalf("after keys: %q", got)
	}
	must(t, w.Dispatch(rateAction.With(2)))
	if got := summary(); got != "Food 4, service 2" {
		t.Fatalf("after action: %q", got)
	}
	if err := w.Dispatch(rateAction.With(9)); err == nil {
		t.Fatal("rating 9 accepted")
	}
}
