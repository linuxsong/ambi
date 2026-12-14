package main

import (
	"testing"
	"time"

	"github.com/linuxsong/ambi/ui"
)

func TestGallerySelectableTextMenu(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{
		Width: 920, Height: 680, LayoutDirection: ui.LayoutDirectionLeftToRight, ManualClock: true,
	})
	defer w.Close()
	must(t, w.Click("gallery/nav/text"))
	const demo = "gallery/page/text/selectable/"
	const textMenu = demo + "value/menu"
	value := w.Find(demo + "value")
	if value == nil {
		t.Fatal("selectable text example is missing")
	}
	x, y, height := value.Bounds[0], value.Bounds[1], value.Bounds[3]
	w.ClickAt(x+12, y+height*3/4)
	if w.Find(textMenu) != nil {
		t.Fatal("single click opened the menu before confirmation")
	}
	w.Advance(time.Second)
	menu := w.Find(textMenu)
	if menu == nil || menu.Bounds[0] != x || menu.Bounds[1] < y+height || menu.Bounds[1] > y+height+5 {
		t.Fatalf("expected menu at the bottom of the second line, value %v, menu %+v", value.Bounds, menu)
	}
	must(t, w.Press("escape"))
	if w.Find(textMenu) != nil || w.Focused() != demo+"value" {
		t.Fatalf("escape did not close the menu and restore text focus, focus %q", w.Focused())
	}

	must(t, w.RightClick(demo+"value"))
	if copyItem := w.Find(demo + "menu/copy"); copyItem == nil || copyItem.Label != "Copy text" {
		t.Fatalf("right-click item %+v", copyItem)
	}
	must(t, w.Press("down"))
	must(t, w.Press("enter"))
	if w.Find(demo+"menu") != nil || w.Clipboard() != selectableSample {
		t.Fatalf("copy did not close the menu and copy the example text, clipboard %q", w.Clipboard())
	}
	must(t, w.DoubleClick(demo+"value"))
	w.Advance(time.Second)
	if w.Find(textMenu) != nil {
		t.Fatal("double click opened the menu")
	}
	if errs := w.Errors(); len(errs) != 0 {
		t.Fatal(errs)
	}
}
