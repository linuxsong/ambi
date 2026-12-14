// Package hover is the hover and focus load of
// docs/adr/草案-性能测量与剖析.md §4 (D1173). It has two windows:
//
//   - hover-tree: an expanded tree of 3,000 nested rows (30 projects of 9
//     folders of 10 files), all built, in a scroll container. Rows
//     highlight on hover, so a pointer sweeping across the tree or a wheel
//     turning under a still pointer changes the hovered row every few
//     events;
//   - focus-form: a settings form of 40 tab stops (text fields, pickers,
//     checkboxes, switches, a radio group, sliders, text areas and
//     buttons) taller than its window, so Tab and Shift+Tab move the focus
//     ring and scroll the focused control into view.
//
// The loads do not change by themselves; a driver moves the pointer, turns
// the wheel and presses keys with platform input.
package hover

import (
	"fmt"
	"math/rand/v2"
	"strconv"

	"github.com/linuxsong/ambi/ui"
)

// The tree's shape, and the logical size of the hover-tree window.
const (
	Projects       = 30
	FoldersPer     = 9
	FilesPer       = 10
	TreeRows       = Projects * (1 + FoldersPer*(1+FilesPer))
	TreeWidth      = 900
	TreeHeight     = 800
	treeRowHeight  = 24
	treeIndent     = 16
	treeRowPadding = 8
)

type treeNode struct {
	label, detail string
	color         uint8
	children      []treeNode
}

var (
	words = [...]string{"alpha", "amber", "atlas", "birch", "cedar", "cobalt", "delta", "ember",
		"fable", "garnet", "harbor", "indigo", "juniper", "kestrel", "lumen", "maple",
		"nectar", "onyx", "pepper", "quartz", "raven", "sable", "tundra", "umber"}
	folders = [...]string{"cmd", "internal", "docs", "assets", "scripts", "testdata", "api", "web", "vendor"}
	exts    = [...]string{".go", ".md", ".json", ".png", ".yaml", ".ts", ".css", ".txt"}
	colors  = [...]ui.Color{ui.RGB(0x2f6fde), ui.RGB(0x15803d), ui.RGB(0xc2410c), ui.RGB(0x9333ea),
		ui.RGB(0x0f766e), ui.RGB(0xa16207), ui.RGB(0xc8382c), ui.RGB(0x4b5563)}
)

// Tree is the window content of hover-tree.
type Tree struct {
	roots []treeNode
}

// NewTree returns hover-tree with names generated from seed.
func NewTree(seed uint64) *Tree {
	r := rand.New(rand.NewPCG(seed, 0x74726565))
	t := &Tree{roots: make([]treeNode, Projects)}
	for p := range t.roots {
		project := treeNode{
			label:    words[r.IntN(len(words))] + "-" + words[r.IntN(len(words))],
			detail:   strconv.Itoa(FoldersPer*FilesPer) + " files",
			children: make([]treeNode, FoldersPer),
		}
		for f := range project.children {
			folder := treeNode{label: folders[f], detail: strconv.Itoa(FilesPer) + " files",
				children: make([]treeNode, FilesPer)}
			for i := range folder.children {
				e := r.IntN(len(exts))
				folder.children[i] = treeNode{
					label:  words[r.IntN(len(words))] + "_" + strconv.Itoa(i) + exts[e],
					detail: strconv.Itoa(1+r.IntN(900)) + " KB",
					color:  uint8(e),
				}
			}
			project.children[f] = folder
		}
		t.roots[p] = project
	}
	return t
}

// Name returns the load's name, as internal/cmd/load knows it.
func (*Tree) Name() string { return "hover-tree" }

// Summary describes what the load showed.
func (*Tree) Summary() string { return fmt.Sprintf("hover-tree: %d rows", TreeRows) }

// RowID returns the full ID of a row: project p, folder f (or -1 for the
// project's row) and file i (or -1 for the folder's row).
func RowID(p, f, i int) string {
	id := "tree/n" + strconv.Itoa(p)
	if f >= 0 {
		id += "/n" + strconv.Itoa(f)
		if i >= 0 {
			id += "/n" + strconv.Itoa(i)
		}
	}
	return id + "/row"
}

// Render describes the window: a header and the tree, whose full ID is
// "tree". Each tree item's ID is "n" and its position among its siblings;
// its row's ID is "row" (see RowID).
func (t *Tree) Render(cx *ui.Cx) ui.Element {
	th := cx.Theme()
	hover := func(s *ui.Style) { s.Background(th.SurfaceHover) }
	tree := ui.Div().ID("tree").Role(ui.RoleTree).Label("Workspace").Column().OverflowYScroll().Grow(1).PaddingY(4)
	for i := range t.roots {
		tree.Child(item(th, hover, &t.roots[i], 0, i))
	}
	return ui.Div().Column().Background(th.Surface).
		Child(ui.Div().ID("header").Row().AlignItems(ui.Center).Gap(10).PaddingX(12).Height(40).Shrink(0).
			Background(th.Background).BorderBottomWidth(1).BorderColor(th.Border).
			Child(ui.Text("Workspace").Bold()).
			Child(ui.Text(strconv.Itoa(TreeRows) + " items").TextColor(th.TextMuted))).
		Child(tree)
}

func item(th *ui.Theme, hover func(*ui.Style), n *treeNode, depth, index int) ui.Element {
	row := ui.Div().ID("row").Row().AlignItems(ui.Center).Gap(6).Height(treeRowHeight).Shrink(0).
		PaddingLeft(float32(treeRowPadding + depth*treeIndent)).PaddingRight(12).HoverStyle(hover)
	if n.children != nil {
		row.Child(ui.Icon(ui.IconChevronDown).Size(12).Shrink(0).TextColor(th.TextMuted)).
			Child(ui.Icon(ui.IconFolderOpen).Size(14).Shrink(0).TextColor(colors[3]))
	} else {
		row.Child(ui.Div().Width(12).Shrink(0)).
			Child(ui.Icon(ui.IconFile).Size(14).Shrink(0).TextColor(colors[n.color]))
	}
	row.Child(ui.Text(n.label).Truncate().Grow(1)).
		Child(ui.Text(n.detail).TextColor(th.TextMuted).Shrink(0))
	node := ui.Div().ID("n" + strconv.Itoa(index)).Role(ui.RoleTreeItem).Label(n.label).Column().Child(row)
	if n.children == nil {
		return node
	}
	group := ui.Div().Role(ui.RoleGroup).Column()
	for i := range n.children {
		group.Child(item(th, hover, &n.children[i], depth+1, i))
	}
	return node.Expanded(true).Child(group)
}
