package main

import (
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/ui"
)

func TestCollectionsPage(t *testing.T) {
	w := ui.NewHeadless(NewGallery(), ui.HeadlessOptions{Width: 920, Height: 680})
	defer w.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	status := func(id, want string) {
		t.Helper()
		if got := w.Find("gallery/page/collections/" + id).Label; got != want {
			t.Fatalf("%s = %q, want %q", id, got, want)
		}
	}
	mod := ui.ModCtrl
	if runtime.GOOS == "darwin" {
		mod = ui.ModCmd
	}
	const pg = "gallery/page/collections/"
	must(w.Click("gallery/nav/collections"))
	for _, id := range []string{"fruits", "files/rows", "project"} {
		if n := w.Find(pg + id); n == nil || !n.Multiselectable {
			t.Fatalf("%s: want a multiselectable collection, got %+v", id, n)
		}
	}

	// List: toggle-click, then the context menu acts on the selection.
	must(w.Click(pg + "fruits/Apricot"))
	must(w.ClickWith(pg+"fruits/Cherry", mod))
	status("fruits-status", "Selected: Apricot, Cherry")
	must(w.Press("shift-f10"))
	must(w.Click(pg + "fruits/Cherry/item/menu/remove"))
	status("fruits-status", "Nothing selected")
	status("status", "Removed Apricot, Cherry")
	if w.Find(pg+"fruits/Apricot") != nil || w.Find(pg+"fruits/Cherry") != nil {
		t.Fatal("rows not removed")
	}

	// Tree: expand with the arrow, select two items, open one.
	must(w.Click(pg + "project/adr/disclosure"))
	if n := w.Find(pg + "project/ADR-001.md"); n == nil || n.Level != 3 {
		t.Fatalf("ADR-001.md %+v", n)
	}
	must(w.Click(pg + "project/GUIDE.md"))
	must(w.ClickWith(pg+"project/ADR-002.md", mod))
	status("tree-status", "Selected: ADR-002.md, GUIDE.md")
	must(w.Press("enter"))
	status("status", "Opened ADR-002.md")

	// Table: a range, then select all.
	must(w.Scroll("gallery/page", 400))
	must(w.Click(pg + "files/rows/cover.png/name"))
	must(w.ClickWith(pg+"files/rows/logo.svg/name", ui.ModShift))
	status("files-status", "4 selected")
	must(w.Press("mod-a"))
	status("files-status", "10 selected")

	// Keys typed in a row's note are the note's.
	must(w.Click(pg + "files/rows/cover.png/name"))
	note := pg + "files/rows/draft.md/note/text"
	if n := w.Find(note); n == nil || n.Role != "textfield" || n.Label != "Note for draft.md" {
		t.Fatalf("note %+v", n)
	}
	must(w.Click(note))
	w.Type("to do")
	must(w.Press("mod-a"))
	must(w.Press("space"))
	if got := w.Find(note).Value; got != " " {
		t.Fatalf("note %q", got)
	}
	status("files-status", "Selected: cover.png")

	// The row menu of a selected file acts on the selection.
	must(w.Click(pg + "files/rows/draft.md/name"))
	must(w.ClickWith(pg+"files/rows/invoice.pdf/name", mod))
	must(w.Press("shift-f10"))
	must(w.Click(pg + "files/rows/invoice.pdf/name/menu/clear-note"))
	status("status", "Cleared the note of draft.md, invoice.pdf")
	if got := w.Find(note).Value; got != "" {
		t.Fatalf("note after clearing %q", got)
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

func TestLandscapePrintGrid(t *testing.T) {
	page := newCollectionsPage()
	w := ui.NewHeadless(page, ui.HeadlessOptions{Width: 720, Height: 1250})
	defer w.Close()
	const grid = "collections/prints"
	cell := func(i int) string { return grid + "/" + page.prints[i].name }
	columns := func() int {
		n := w.Find(grid)
		if n == nil || n.Role != "grid" || n.ColumnCount == nil {
			t.Fatalf("missing print grid dimensions: %+v", n)
		}
		return *n.ColumnCount
	}
	wide := columns()
	if wide < 2 {
		t.Fatalf("wide gallery has %d columns", wide)
	}
	if err := w.Click(cell(0)); err != nil {
		t.Fatal(err)
	}
	if err := w.Press("shift-down"); err != nil {
		t.Fatal(err)
	}
	if got := page.printSel.Len(); got != wide+1 {
		t.Fatalf("range selected %d, want %d", got, wide+1)
	}
	w.Resize(380, 1250, 1)
	if narrow := columns(); narrow >= wide {
		t.Fatalf("narrow columns %d, wide %d", narrow, wide)
	}
	if err := w.Scroll(grid, 10000); err != nil {
		t.Fatal(err)
	}
	if w.Find(cell(0)) != nil {
		t.Fatal("first print still built at end")
	}
	if err := w.Scroll(grid, -10000); err != nil {
		t.Fatal(err)
	}
	if n := w.Find(cell(wide)); n == nil || !n.Selected || !n.Focused {
		t.Fatalf("restored print: %+v", n)
	}
	w.Resize(720, 1250, 1)
	if got := columns(); got != wide {
		t.Fatalf("restored columns %d, want %d", got, wide)
	}
	for _, trip := range []struct {
		button string
		index  int
	}{{"last-print", len(page.prints) - 1}, {"first-print", 0}} {
		if err := w.Click("collections/" + trip.button); err != nil {
			t.Fatal(err)
		}
		n := w.Find(cell(trip.index))
		g := w.Find(grid)
		if n == nil || n.Bounds[1] < g.Bounds[1] || n.Bounds[1]+n.Bounds[3] > g.Bounds[1]+g.Bounds[3] {
			t.Fatalf("%s did not reveal print %d", trip.button, trip.index)
		}
	}

}

func TestGalleryTreeTable(t *testing.T) {
	page := newCollectionsPage()
	w := ui.NewHeadless(page, ui.HeadlessOptions{Width: 720, Height: 1700})
	defer w.Close()
	const tt = "collections/tree-files"
	root := w.Find(tt)
	if root == nil || root.Role != string(ui.RoleTreeGrid) || !root.Multiselectable {
		t.Fatalf("tree-files root = %+v, want multiselectable treegrid", root)
	}
	if err := w.Click(tt + "/rows/docs-dir/name/disclosure"); err != nil {
		t.Fatal(err)
	}
	if w.Find(tt+"/rows/docs-guide") == nil {
		t.Fatal("docs-dir did not expand")
	}
	if err := w.ClickWith(tt+"/header/size", ui.ModShift); err != nil {
		t.Fatal(err)
	}
	if got := w.Find(tt + "/header/size").SortDirection; got != "ascending" {
		t.Fatalf("size SortDirection = %q, want ascending", got)
	}
	if err := w.Click(tt + "/header/kind"); err != nil {
		t.Fatal(err)
	}
	if err := w.Press("shift-f10"); err != nil {
		t.Fatal(err)
	}
	if w.Find(tt+"/header/kind/menu/col-kind") == nil {
		t.Fatal("missing column visibility menu item for kind")
	}
	if errs := w.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
