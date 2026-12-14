package hover

import (
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/uibridge"
	"github.com/linuxsong/ambi/ui"
)

// BenchmarkHover measures a frame of each hover and focus load:
//
//   - tree/sweep: the pointer moves one row down or up the tree, so the
//     hovered row changes;
//   - tree/scroll: a precise scroll of one row under a still pointer, so
//     rows pass under it;
//   - tree/scroll-off: the same scroll with the pointer over the header, so
//     no hovered row changes and the tree's build is kept (D3500);
//   - form/tab: Tab moves the focus to the next stop, scrolling it into
//     view and wrapping at the end.
//
// builds/op counts the view builds per step (not Render calls), the probe
// for ADR-095's "no rebuild of the target view".
func BenchmarkHover(b *testing.B) {
	tree := NewTree(1)
	b.Run("tree/sweep", func(b *testing.B) {
		h := ui.NewHeadless(tree, ui.HeadlessOptions{Width: TreeWidth, Height: TreeHeight, ManualClock: true})
		defer h.Close()
		// Rows between the header and the window's bottom edge.
		const top, bottom = 40 + treeRowHeight/2, TreeHeight - treeRowHeight/2
		y, dy := float32(top), float32(treeRowHeight)
		step := func() {
			if y+dy < top || y+dy > bottom {
				dy = -dy
			}
			y += dy
			h.HoverAt(TreeWidth/3, y)
		}
		bench(b, h, step)
	})
	treeScroll := func(pointerY float32) func(*testing.B) {
		return func(b *testing.B) {
			h := ui.NewHeadless(tree, ui.HeadlessOptions{Width: TreeWidth, Height: TreeHeight, ManualClock: true})
			defer h.Close()
			h.HoverAt(TreeWidth/2, pointerY)
			span := float32(TreeRows*treeRowHeight - TreeHeight)
			pos, dy := float32(0), float32(treeRowHeight)
			step := func() {
				if pos+dy < 0 || pos+dy > span {
					dy = -dy
				}
				pos += dy
				if err := h.Scroll("tree", dy); err != nil {
					b.Fatal(err)
				}
			}
			bench(b, h, step)
		}
	}
	b.Run("tree/scroll", treeScroll(TreeHeight/2))
	// The header is 40 px tall and has no hover style.
	b.Run("tree/scroll-off", treeScroll(20))
	b.Run("form/tab", func(b *testing.B) {
		h := ui.NewHeadless(NewForm(), ui.HeadlessOptions{Width: FormWidth, Height: FormHeight, ManualClock: true})
		defer h.Close()
		bench(b, h, func() {
			if err := h.Press("tab"); err != nil {
				b.Fatal(err)
			}
		})
	})
}

func bench(b *testing.B, h *ui.Headless, step func()) {
	for range 60 {
		step()
	}
	b.ReportAllocs()
	builds := uibridge.ViewBuilds(h)
	runtime.GC()
	b.ResetTimer()
	for range b.N {
		step()
	}
	b.StopTimer()
	if errs := h.Errors(); len(errs) > 0 {
		b.Fatal(errs)
	}
	if builds < 0 {
		b.Fatal("no view build probe")
	}
	b.ReportMetric(float64(uibridge.ViewBuilds(h)-builds)/float64(b.N), "builds/op")
}

func TestHoverTree(t *testing.T) {
	h := ui.NewHeadless(NewTree(2), ui.HeadlessOptions{Width: TreeWidth, Height: TreeHeight, ManualClock: true})
	defer h.Close()
	tree := h.Find("tree")
	if tree == nil {
		t.Fatal("no tree")
	}
	items, expanded := 0, 0
	tree.Walk(func(n *ui.SemNode) {
		if n.Role == string(ui.RoleTreeItem) {
			items++
			if n.Expanded != nil && *n.Expanded {
				expanded++
			}
		}
	})
	if items != TreeRows || expanded != Projects*(1+FoldersPer) {
		t.Fatalf("%d tree items, %d expanded; want %d and %d", items, expanded, TreeRows, Projects*(1+FoldersPer))
	}
	// The rows follow each other in preorder, indented by depth.
	rowAt := func(p, f, i int) [4]float32 {
		t.Helper()
		n := h.Find(RowID(p, f, i))
		if n == nil {
			t.Fatalf("no row %s", RowID(p, f, i))
		}
		return n.Bounds
	}
	first := rowAt(0, -1, -1)
	if first[1] != tree.Bounds[1]+4 || first[3] != treeRowHeight {
		t.Fatalf("first row at %v, want y %v and height %d", first, tree.Bounds[1]+4, treeRowHeight)
	}
	last := rowAt(Projects-1, FoldersPer-1, FilesPer-1)
	if want := first[1] + float32((TreeRows-1)*treeRowHeight); last[1] != want {
		t.Errorf("last row at y %v, want %v", last[1], want)
	}
	if err := h.Scroll("tree", 10*treeRowHeight); err != nil {
		t.Fatal(err)
	}
	if got := rowAt(0, 0, 0); got[1] != first[1]+2*treeRowHeight-10*treeRowHeight {
		t.Errorf("after scrolling 10 rows the third row is at y %v, want %v", got[1], first[1]-8*treeRowHeight)
	}
	h.HoverAt(TreeWidth/3, TreeHeight/2)
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}

// TestFocusForm checks that Tab visits every stop once, in order, scrolling
// each into view, and wraps; and that Shift+Tab goes back the same way.
func TestFocusForm(t *testing.T) {
	h := ui.NewHeadless(NewForm(), ui.HeadlessOptions{Width: FormWidth, Height: FormHeight, ManualClock: true})
	defer h.Close()
	visible := func(id string) {
		t.Helper()
		n := h.Find(id)
		if n == nil {
			t.Fatalf("no focused element %q", id)
		}
		if b := n.Bounds; b[1] < 0 || b[1]+b[3] > FormHeight {
			t.Errorf("focused %s at %v is not in the window", id, b)
		}
	}
	var order []string
	seen := map[string]bool{}
	for range FormStops {
		if err := h.Press("tab"); err != nil {
			t.Fatal(err)
		}
		id := h.Focused()
		if seen[id] {
			t.Fatalf("Tab visited %s twice, after %v", id, order)
		}
		seen[id] = true
		order = append(order, id)
		visible(id)
	}
	if order[0] != "form/name" || order[FormStops-1] != "form/button-3" {
		t.Errorf("Tab went from %s to %s, want form/name to form/button-3", order[0], order[FormStops-1])
	}
	if err := h.Press("tab"); err != nil {
		t.Fatal(err)
	}
	if got := h.Focused(); got != order[0] {
		t.Errorf("Tab after the last stop focused %s, want %s", got, order[0])
	}
	visible(order[0])
	for i := FormStops - 1; i >= 0; i-- {
		if err := h.Press("shift-tab"); err != nil {
			t.Fatal(err)
		}
		if got := h.Focused(); got != order[i] {
			t.Fatalf("Shift+Tab focused %s, want %s", got, order[i])
		}
		visible(order[i])
	}
	if errs := h.Errors(); len(errs) > 0 {
		t.Fatal(errs)
	}
}
