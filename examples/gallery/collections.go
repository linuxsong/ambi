package main

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"runtime"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/ui"
)

type fileEntry struct {
	name, kind string
	size       int // KB
	note       string
}

type treeNode struct {
	name     string
	children []*treeNode
}

type treeTableEntry struct {
	key      string
	name     string
	kind     string
	size     int
	modified string
	owner    string
	children []*treeTableEntry
}

type printTile struct {
	name  string
	image *ui.ImageData
}

// localPrints makes a set of landscape prints once, so the gallery works offline.
func localPrints() []printTile {
	var prints []printTile
	for season, palette := range []string{"Alpine", "Copper", "Jade", "Plum"} {
		for variation, name := range []string{"Dawn", "Peak", "Valley", "Ridge", "Lake", "Pass", "Field", "Grove"} {
			pixels := image.NewRGBA(image.Rect(0, 0, 100, 56))
			ink := [...]color.RGBA{{44, 95, 158, 255}, {155, 77, 48, 255}, {42, 112, 91, 255}, {118, 68, 133, 255}}[season]
			for x := range 100 {
				phase := float64(variation) + float64(x)/21
				horizon := 24 + int(8*math.Cos(phase))
				foreground := 38 + int(6*math.Sin(phase*1.8))
				for y := range 56 {
					shade := color.RGBA{238, 219, 182, 255}
					switch {
					case y >= foreground:
						shade = color.RGBA{ink.R / 2, ink.G / 2, ink.B / 2, 255}
					case y >= horizon:
						shade = ink
					case (x-18-variation*8)*(x-18-variation*8)+(y-15)*(y-15) < 36:
						shade = color.RGBA{255, 247, 209, 255}
					}
					pixels.SetRGBA(x, y, shade)
				}
			}
			prints = append(prints, printTile{name: palette + " " + name, image: ui.NewImage(pixels)})
		}
	}
	return prints
}

// collectionsPage shows multiple selection in a List, a Table and a Tree
// (D1045), row context menus and text fields in rows.
type collectionsPage struct {
	fruits    []string
	fruitSel  ui.Selection
	files     []fileEntry
	fileSel   ui.Selection
	roots     []*treeNode
	expanded  map[string]bool
	treeSel   ui.Selection
	ttRoots   []*treeTableEntry
	ttOpen    map[string]bool
	ttSel     ui.Selection
	ttSorts   []ui.TableSort
	prints    []printTile
	printSel  ui.Selection
	printGrid ui.Ref
	status    string
}

func newCollectionsPage() *collectionsPage {
	dir := func(name string, children ...*treeNode) *treeNode { return &treeNode{name: name, children: children} }
	leaf := func(name string) *treeNode { return &treeNode{name: name} }
	file := func(name, kind string, size int) fileEntry { return fileEntry{name: name, kind: kind, size: size} }
	return &collectionsPage{
		prints: localPrints(),
		fruits: []string{"Apple", "Apricot", "Avocado", "Banana", "Blackberry", "Blueberry", "Cherry", "Coconut",
			"Cranberry", "Date", "Fig", "Grape", "Grapefruit", "Guava", "Kiwi", "Lemon", "Lime", "Lychee", "Mango",
			"Melon", "Nectarine", "Orange", "Papaya", "Peach", "Pear", "Pineapple", "Plum", "Raspberry", "Strawberry"},
		files: []fileEntry{
			file("budget.xlsx", "Spreadsheet", 48), file("cover.png", "Image", 912), file("draft.md", "Text", 6),
			file("invoice.pdf", "PDF", 120), file("logo.svg", "Image", 14), file("notes.txt", "Text", 2),
			file("photo.jpg", "Image", 2400), file("report.pdf", "PDF", 340), file("slides.key", "Presentation", 5100),
			file("todo.md", "Text", 1),
		},
		roots: []*treeNode{
			dir("docs", dir("adr", leaf("ADR-001.md"), leaf("ADR-002.md"), leaf("ADR-009.md")), leaf("GUIDE.md"), leaf("STATUS.md")),
			dir("ui", dir("layout", leaf("flex.go"), leaf("grid.go")), leaf("selection.go"), leaf("tree.go"), leaf("widgets.go")),
			dir("examples", dir("gallery", leaf("gallery.go"), leaf("forms.go")), dir("todo", leaf("todo.go"))),
			leaf("go.mod"), leaf("README.md"),
		},
		expanded: map[string]bool{"docs": true},
		ttRoots: []*treeTableEntry{
			{
				key: "core", name: "core", kind: "Folder", size: 420, modified: "2026-12-18", owner: "platform",
				children: []*treeTableEntry{
					{key: "core-layout", name: "layout.go", kind: "Go", size: 120, modified: "2026-12-18", owner: "platform"},
					{key: "core-paint", name: "paint.go", kind: "Go", size: 185, modified: "2026-12-17", owner: "graphics"},
					{key: "core-tree", name: "treetable.go", kind: "Go", size: 115, modified: "2026-12-19", owner: "widgets"},
				},
			},
			{
				key: "docs-dir", name: "docs", kind: "Folder", size: 96, modified: "2026-12-15", owner: "docs",
				children: []*treeTableEntry{
					{key: "docs-guide", name: "GUIDE.md", kind: "Markdown", size: 64, modified: "2026-12-14", owner: "docs"},
					{key: "docs-notes", name: "NOTES.md", kind: "Markdown", size: 32, modified: "2026-12-15", owner: "docs"},
				},
			},
			{key: "mod-file", name: "go.mod", kind: "Module", size: 4, modified: "2026-12-10", owner: "build"},
		},
		ttOpen: map[string]bool{"core": true},
		ttSorts: []ui.TableSort{
			{ColumnID: "name"},
		},
		status: "Double-click or press Enter to open an item.",
	}
}

// summary describes the selected keys of a collection.
func summary(sel *ui.Selection) string {
	switch keys := sel.Keys(); len(keys) {
	case 0:
		return "Nothing selected"
	case 1, 2, 3:
		return "Selected: " + strings.Join(keys, ", ")
	default:
		return fmt.Sprintf("%d selected", len(keys))
	}
}

func (p *collectionsPage) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	card := func(title string, children ...ui.Element) *ui.DivElement {
		return ui.Div().Column().Gap(12).Padding(16).Background(th.Surface).Border(1, th.Border).Radius(10).
			Child(ui.Text(title).TextRole(ui.TextRoleHeadline)).Child(children...)
	}
	muted := func(id, text string) ui.Element {
		return ui.Text(text).ID(id).TextRole(ui.TextRoleCaption).TextColor(th.TextMuted)
	}

	fruits := ui.List("fruits", ui.Slice(p.fruits, func(s string) string { return s }),
		func(cx *ui.Cx, s string, _ int) ui.Element {
			return ui.Div().ID("item").Row().AlignItems(ui.Center).PaddingX(12).HeightFull().
				ContextMenu(func(cx *ui.Cx) []ui.MenuItem { return p.fruitMenu(s) }).
				Child(ui.Text(s))
		}).
		Label("Fruits").RowHeight(28).Height(300).Border(1, th.Border).Radius(8).Background(th.Background).
		Selection(&p.fruitSel).Typeahead(func(s string) string { return s }).
		OnActivate(func(cx *ui.Cx, i int) { p.status = "Opened " + p.fruits[i] })

	files := ui.Table("files", ui.Slice(p.files, func(f fileEntry) string { return f.name }),
		ui.TextCol("name", "Name", func(f fileEntry) string { return f.name }).MinWidth(120),
		ui.TextCol("kind", "Kind", func(f fileEntry) string { return f.kind }),
		ui.TextCol("size", "Size", func(f fileEntry) string { return fmt.Sprintf("%d KB", f.size) }).Align(ui.End).Width(80),
		ui.Col("note", "Note", func(cx *ui.Cx, f fileEntry, i int) ui.Element {
			return ui.TextField("text", p.files[i].note).OnChange(func(_ *ui.Cx, s string) { p.files[i].note = s }).Label("Note for " + f.name).Placeholder("Add a note").
				Grow(1).Height(th.ControlHeight - 6)
		}).MinWidth(180)).
		Label("Files").Height(240).Border(1, th.Border).Radius(8).Background(th.Background).
		Selection(&p.fileSel).Typeahead(func(f fileEntry) string { return f.name }).
		OnActivate(func(cx *ui.Cx, i int) { p.status = "Opened " + p.files[i].name }).
		RowContextMenu(func(cx *ui.Cx, f fileEntry, _ int) []ui.MenuItem { return p.fileMenu(f.name) })

	model := ui.TreeOf(p.roots, func(n *treeNode) string { return n.name }, func(n *treeNode) []*treeNode { return n.children })
	tree := ui.Tree("project", model, func(cx *ui.Cx, n *treeNode) ui.Element {
		icon := ui.IconFile
		if n.children != nil {
			icon = ui.IconFolder
		}
		return ui.Div().Row().Gap(6).AlignItems(ui.Center).HeightFull().
			Child(ui.Div().TextColor(th.TextMuted).Child(ui.Icon(icon))).
			Child(ui.Text(n.name))
	}).
		Label("Project").RowHeight(28).Height(300).Border(1, th.Border).Radius(8).Background(th.Background).
		Expanded(func(key string) bool { return p.expanded[key] }).
		OnExpand(func(cx *ui.Cx, key string, open bool) { p.expanded[key] = open }).
		Selection(&p.treeSel).Typeahead(func(n *treeNode) string { return n.name }).
		OnActivate(func(cx *ui.Cx, key string) { p.status = "Opened " + key })

	ttModel := ui.TreeOf(p.ttRoots, func(e *treeTableEntry) string { return e.key }, func(e *treeTableEntry) []*treeTableEntry { return e.children })
	treeFiles := ui.TreeTable("tree-files", ttModel,
		ui.TextCol("name", "Name", func(e *treeTableEntry) string { return e.name }).MinWidth(160).Pin(ui.ColumnPinStart).Sortable(),
		ui.TextCol("kind", "Kind", func(e *treeTableEntry) string { return e.kind }).Width(90).Sortable(),
		ui.TextCol("size", "Size", func(e *treeTableEntry) string { return fmt.Sprintf("%d KB", e.size) }).Align(ui.End).Width(84).Sortable(),
		ui.TextCol("modified", "Modified", func(e *treeTableEntry) string { return e.modified }).Width(110).Sortable(),
		ui.TextCol("owner", "Owner", func(e *treeTableEntry) string { return e.owner }).Width(96).Pin(ui.ColumnPinEnd)).
		Label("Project tree table").RowHeight(28).Height(220).
		Border(1, th.Border).Radius(8).Background(th.Background).
		Expanded(func(key string) bool { return p.ttOpen[key] }).
		OnExpand(func(_ *ui.Cx, key string, open bool) { p.ttOpen[key] = open }).
		Selection(&p.ttSel).Typeahead(func(e *treeTableEntry) string { return e.name }).
		Sort(p.ttSorts...).OnSort(func(_ *ui.Cx, next []ui.TableSort) { p.ttSorts = next }).
		ReorderableColumns(true).ColumnMenu(true).
		OnActivate(func(_ *ui.Cx, key string) { p.status = "Opened " + key })

	printName := func(p printTile) string { return p.name }
	prints := ui.GridView("prints", ui.Slice(p.prints, printName), func(cx *ui.Cx, tile printTile, _ int) ui.Element {
		return ui.Div().Column().Padding(4).Gap(2).
			Child(ui.Image(tile.image).Height(56).WidthFull().Fit(ui.FitCover), ui.Text(tile.name).TextRole(ui.TextRoleCaption))
	}).Label("Landscape prints").CellLabel(printName).Typeahead(printName).
		CellSize(112, 84).Gap(4).Height(190).Selection(&p.printSel).Ref(&p.printGrid).
		OnActivate(func(cx *ui.Cx, i int) { p.status = "Opened " + p.prints[i].name })

	expand, collapse := "Right", "Left"
	if cx.LayoutDirection() == ui.LayoutDirectionRightToLeft {
		expand, collapse = collapse, expand
	}
	return ui.Div().ID("collections").Column().Gap(16).
		Child(ui.Div().Row().Gap(16).
			Child(card("List", fruits, muted("fruits-status", summary(&p.fruitSel))).Grow(1).Basis(0)).
			Child(card("Tree", tree, muted("tree-status", summary(&p.treeSel)),
				muted("tree-help", fmt.Sprintf("%s expands or moves to the first child, %s collapses or moves to the parent, * expands the siblings.", expand, collapse))).
				Grow(1).Basis(0))).
		Child(card("Table", files, muted("files-status", summary(&p.fileSel)),
			muted("files-help", "Keys typed in a note, such as Space or "+modName()+"-A, edit the note, not the selection."))).
		Child(card("Landscape prints", prints, ui.Div().Row().Gap(8).Child(
			ui.Button("first-print", "First print").OnClick(func(cx *ui.Cx) {
				p.printGrid.ScrollToIndex(cx, 0, ui.ScrollOptions{Smooth: true})
			}),
			ui.Button("last-print", "Last print").OnClick(func(cx *ui.Cx) {
				p.printGrid.ScrollToIndex(cx, len(p.prints)-1, ui.ScrollOptions{Smooth: true})
			})), muted("prints-status", summary(&p.printSel)))).
		Child(card("Keys",
			muted("keys", fmt.Sprintf("Click selects a row, %[1]s-click adds or removes one, Shift-click and Shift-arrows select a range, "+
				"Space toggles the row with the focus ring, %[1]s-A selects all. Right-click a fruit or a file, or press Shift-F10, for its menu.",
				modName())),
			ui.Text(p.status).ID("status"))).
		Child(card("TreeTable", treeFiles, muted("tree-files-status", summary(&p.ttSel)),
			muted("tree-files-help", "Pinned Name/Owner columns, Shift-click multi-sort, Alt+Left/Right reorder, and right-click header menu.")))
}

// menuTargets returns the keys a row's context menu acts on: the selection
// when the row is selected, else the row alone. what names them.
func menuTargets(sel *ui.Selection, key, noun string) (targets []string, what string) {
	if !sel.Has(key) {
		return []string{key}, key
	}
	targets = sel.Keys()
	if len(targets) == 1 {
		return targets, key
	}
	return targets, fmt.Sprintf("%d %s", len(targets), noun)
}

// fileMenu returns the context menu of the file named name.
func (p *collectionsPage) fileMenu(name string) []ui.MenuItem {
	targets, what := menuTargets(&p.fileSel, name, "files")
	return []ui.MenuItem{
		{ID: "open", Title: "Open " + what, OnSelect: func(cx *ui.Cx) { p.status = "Opened " + strings.Join(targets, ", ") }},
		{ID: "clear-note", Title: "Clear the note of " + what, OnSelect: func(cx *ui.Cx) {
			for i := range p.files {
				if slices.Contains(targets, p.files[i].name) {
					p.files[i].note = ""
				}
			}
			p.status = "Cleared the note of " + strings.Join(targets, ", ")
		}},
	}
}

// fruitMenu returns the context menu of fruit s.
func (p *collectionsPage) fruitMenu(s string) []ui.MenuItem {
	targets, what := menuTargets(&p.fruitSel, s, "fruits")
	return []ui.MenuItem{
		{ID: "open", Title: "Open " + what, OnSelect: func(cx *ui.Cx) { p.status = "Opened " + strings.Join(targets, ", ") }},
		ui.MenuSeparator,
		{ID: "remove", Title: "Remove " + what, OnSelect: func(cx *ui.Cx) {
			p.fruits = slices.DeleteFunc(p.fruits, func(f string) bool { return slices.Contains(targets, f) })
			p.fruitSel.Remove(targets...)
			p.status = "Removed " + strings.Join(targets, ", ")
		}},
	}
}

// modName names the primary modifier key.
func modName() string {
	if runtime.GOOS == "darwin" {
		return "Cmd"
	}
	return "Ctrl"
}
