package main

import (
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestLandscapePrintGridRightToLeft(t *testing.T) {
	page := newCollectionsPage()
	h := ui.NewHeadless(page, ui.HeadlessOptions{Width: 720, Height: 1250, LayoutDirection: ui.LayoutDirectionRightToLeft})
	defer h.Close()
	const id = "collections/prints/"
	a, b := h.Find(id+page.prints[0].name), h.Find(id+page.prints[1].name)
	if a == nil || b == nil || a.Bounds[0] <= b.Bounds[0] {
		t.Fatalf("first two RTL print tiles: %+v, %+v", a, b)
	}
	h.ClickAt(a.Bounds[0]+a.Bounds[2]/2, a.Bounds[1]+a.Bounds[3]/2)
	if err := h.Press("shift-left"); err != nil {
		t.Fatal(err)
	}
	if page.printSel.Len() != 2 || !page.printSel.Has(page.prints[0].name) || !page.printSel.Has(page.prints[1].name) {
		t.Fatalf("RTL print selection %v", page.printSel.Keys())
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
