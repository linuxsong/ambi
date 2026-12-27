package accesskit

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

// scrollList is a scroll container whose rows keep the same AXNode
// versions at every offset, as the UI publishes them (ADR-096).
type scrollList struct {
	viewport platform.AXNode
	rows     []*platform.AXNode
	axis     int
}

const (
	scrollLeft, scrollTop       = 20, 30
	scrollWidth, scrollHeight   = 160, 100
	scrollWindow, scrollWindowH = 320, 240
)

// newScrollList lays rows of the given sizes out along axis. Each row
// holds a label that overflows it, so its own bounds clip the label.
func newScrollList(axis int, sizes []float32) *scrollList {
	l := &scrollList{axis: axis, viewport: platform.AXNode{ID: "list", Role: "scrollarea", Label: "Rows", Checked: -1,
		X: scrollLeft, Y: scrollTop, W: scrollWidth, H: scrollHeight}}
	var at float32
	for i, size := range sizes {
		r := &platform.AXNode{ID: fmt.Sprintf("list/row%d", i), Role: "button", Label: fmt.Sprintf("Row %d", i), Checked: -1,
			X: scrollLeft, Y: scrollTop + at, W: scrollWidth, H: size}
		if axis == 0 {
			r.X, r.Y, r.W, r.H = scrollLeft+at, scrollTop, size, scrollHeight
		}
		r.Children = []*platform.AXNode{{Role: "statictext", Label: "Detail", Checked: -1, X: r.X + 2, Y: r.Y + 2, W: r.W + 10, H: r.H + 10}}
		l.rows = append(l.rows, r)
		at += size
	}
	return l
}

func (l *scrollList) length() float32 {
	last := l.rows[len(l.rows)-1]
	if l.axis == 0 {
		return last.X + last.W - scrollLeft
	}
	return last.Y + last.H - scrollTop
}

// at returns the tree scrolled by offset along the list's axis and by
// cross along the other one.
func (l *scrollList) at(offset, cross float32) *platform.AXNode {
	v := l.viewport
	v.Scroller, v.Children = true, l.rows
	v.ShiftX, v.ShiftY = -cross, -offset
	if l.axis == 0 {
		v.ShiftX, v.ShiftY = -offset, -cross
	}
	return &platform.AXNode{Role: "window", W: scrollWindow, H: scrollWindowH, Checked: -1, Children: []*platform.AXNode{&v}}
}

// mappedByPath returns every mapped node by its path of child indices, without
// its IDs, so that two mappers of the same tree compare.
type normScrollNode struct {
	n               node
	labelledByPath  []string
	describedByPath []string
}

func mappedByPath(m *mapper) map[string]normScrollNode {
	paths := map[uint64]string{}
	var collect func(id uint64, path string)
	collect = func(id uint64, path string) {
		paths[id] = path
		for i, c := range m.byID[id].node.children {
			collect(c, fmt.Sprintf("%s/%d", path, i))
		}
	}
	collect(rootID, "")
	out := map[string]normScrollNode{}
	for id, path := range paths {
		n := m.byID[id].node
		var lp, dp []string
		for _, tid := range n.labelledBy {
			lp = append(lp, paths[tid])
		}
		for _, tid := range n.describedBy {
			dp = append(dp, paths[tid])
		}
		n.id, n.children, n.activeDescendant, n.labelledBy, n.describedBy = 0, nil, 0, nil, nil
		out[path] = normScrollNode{n: n, labelledByPath: lp, describedByPath: dp}
	}
	return out
}

func requireFullVisitResultWith(t *testing.T, m *mapper, tree *platform.AXNode, labelAsValue bool, step string) {
	t.Helper()
	var fresh mapper
	if labelAsValue {
		fresh.updateWindows(tree, nil)
	} else {
		fresh.update(tree, nil)
	}
	got, want := mappedByPath(m), mappedByPath(&fresh)
	if len(got) != len(want) || len(m.byID) != len(fresh.byID) {
		t.Fatalf("%s: %d nodes (%d entries), full visit %d (%d entries)", step, len(got), len(m.byID), len(want), len(fresh.byID))
	}
	for path, w := range want {
		g, ok := got[path]
		if !ok || !sameNode(g.n, w.n) || !slices.Equal(g.labelledByPath, w.labelledByPath) || !slices.Equal(g.describedByPath, w.describedByPath) {
			t.Fatalf("%s: node %q = %+v, full visit %+v", step, path, g, w)
		}
	}
}

// requireFullVisitResult fails unless m maps the tree as a fresh mapper's
// full visit does.
func requireFullVisitResult(t *testing.T, m *mapper, tree *platform.AXNode, step string) {
	t.Helper()
	requireFullVisitResultWith(t, m, tree, false, step)
}

// visited counts the entries the last update visited.
func visited(m *mapper) int {
	n := 0
	for _, e := range m.byID {
		if e.generation == m.generation {
			n++
		}
	}
	return n
}

func TestScrollEdgeVisitMatchesFullVisit(t *testing.T) {
	for axis, name := range []string{"horizontal", "vertical"} {
		t.Run(name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(96, uint64(axis)))
			sizes := make([]float32, 400)
			for i := range sizes {
				sizes[i] = 5 + float32(rng.IntN(280))/8
			}
			l := newScrollList(axis, sizes)
			limit := l.length() - scrollHeight
			if axis == 0 {
				limit = l.length() - scrollWidth
			}
			var m mapper
			var offset, cross float32
			m.update(l.at(offset, cross), nil)
			for step := range 300 {
				switch k := rng.IntN(10); {
				case k < 6: // a wheel step, possibly fractional
					offset += float32(rng.IntN(161)-80) / 4
				case k < 8: // a jump past the viewport merges the bands
					offset += float32(rng.IntN(4001) - 2000)
				case k < 9: // the clip moves along both axes
					offset += 3
					cross = float32(rng.IntN(5))
				}
				offset = min(max(offset, 0), limit)
				tree := l.at(offset, cross)
				m.update(tree, nil)
				requireFullVisitResult(t, &m, tree, fmt.Sprintf("step %d offset %v cross %v", step, offset, cross))
			}
		})
	}
}

func TestScrollEdgeVisitSkipsSettledRows(t *testing.T) {
	sizes := make([]float32, 1000)
	for i := range sizes {
		sizes[i] = 20
	}
	l := newScrollList(1, sizes)
	var m mapper
	m.update(l.at(0, 0), nil)
	if got, want := visited(&m), 2+2*len(sizes); got != want {
		t.Fatalf("first update visited %d entries, want %d", got, want)
	}
	for _, offset := range []float32{7.5, 15, 22.875, 30, 37.5, 30.25} {
		tree := l.at(offset, 0)
		u := m.update(tree, nil)
		// The window, the container, and the rows meeting either band
		// with their labels: a band narrower than a row meets two rows.
		if got := visited(&m); got > 2+2*4 {
			t.Errorf("offset %v visited %d entries", offset, got)
		}
		requireFullVisitResult(t, &m, tree, fmt.Sprintf("offset %v", offset))
		if u.nodes[len(u.nodes)-1].id != m.id("list") {
			t.Errorf("offset %v: container not published last: %+v", offset, u.nodes)
		}
	}

	// Case 1: Pure DescribedBy (1 external target "ext-desc" + 1000 rows).
	t.Run("described_by_1000_rows", func(t *testing.T) {
		desc := &platform.AXNode{ID: "ext-desc", Role: "statictext", Label: "Row Help", Checked: -1}
		l1 := newScrollList(1, sizes)
		for _, r := range l1.rows {
			r.Description = "Row Help"
			r.DescribedByIDs = []string{"ext-desc"}
			r.DescFromRelation = true
		}
		mk := func(off float32) *platform.AXNode {
			v := l1.viewport
			v.Scroller, v.Children, v.ShiftY = true, l1.rows, -off
			return &platform.AXNode{Role: "window", W: scrollWindow, H: scrollWindowH, Checked: -1, Children: []*platform.AXNode{desc, &v}}
		}
		var m1 mapper
		m1.updateWindows(mk(0), nil)
		for _, off := range []float32{7.5, 15, 22.875} {
			tr := mk(off)
			u := m1.updateWindows(tr, nil)
			if got := visited(&m1); got > 3+2*4 {
				t.Errorf("offset %v visited %d", off, got)
			}
			if m1.rel.lastResolved > 4 {
				t.Errorf("offset %v lastResolved=%d > 4", off, m1.rel.lastResolved)
			}
			requireFullVisitResultWith(t, &m1, tr, true, fmt.Sprintf("desc off=%v", off))
			if u.nodes[len(u.nodes)-1].id != m1.id("list") {
				t.Errorf("offset %v: list not last", off)
			}
		}
	})

	// Case 2: Persistent LabelledBy (2 external targets: 999 rows -> ext-a, row500 -> ext-b).
	t.Run("labelled_by_two_targets_1000_rows", func(t *testing.T) {
		extA := &platform.AXNode{ID: "ext-a", Role: "statictext", Label: "Label A", Checked: -1}
		extB := &platform.AXNode{ID: "ext-b", Role: "statictext", Label: "Label B", Checked: -1}
		l2 := newScrollList(1, sizes)
		for i, r := range l2.rows {
			if i == 500 {
				r.Label = "Label B"
				r.LabelledByIDs = []string{"ext-b"}
			} else {
				r.Label = "Label A"
				r.LabelledByIDs = []string{"ext-a"}
			}
			r.LabelFromRelation = true
		}
		listNode := l2.viewport
		listNode.Scroller, listNode.Children = true, l2.rows
		mk := func(ext ...*platform.AXNode) *platform.AXNode {
			kids := append(slices.Clone(ext), &listNode)
			return &platform.AXNode{Role: "window", W: scrollWindow, H: scrollWindowH, Checked: -1, Children: kids}
		}
		var m2 mapper
		m2.updateWindows(mk(extA, extB), nil)
		if got, want := visited(&m2), 4+2*len(sizes); got != want || m2.rel.lastResolved != len(sizes) {
			t.Fatalf("initial visited=%d (want %d) lastResolved=%d", got, want, m2.rel.lastResolved)
		}
		listNode.ShiftY = -7.5
		tr := mk(extA, extB)
		m2.updateWindows(tr, nil)
		if got := visited(&m2); got > 4+2*4 || m2.rel.lastResolved > 4 {
			t.Fatalf("scroll visited=%d lastResolved=%d", got, m2.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m2, tr, true, "case2 scroll")
		// 2-A: Reuse listNode and rename/remove/reappear ext-b.
		extB2 := *extB
		extB2.Label = "Label B2"
		trRen := mk(extA, &extB2)
		u2Ren := m2.updateWindows(trRen, nil)
		if visited(&m2) != 4 || m2.rel.lastResolved != 1 {
			t.Fatalf("2-A rename visited=%d lastResolved=%d, want 4/1", visited(&m2), m2.rel.lastResolved)
		}
		row500Hits := 0
		for _, n := range u2Ren.nodes {
			if n.id == m2.id("list/row500") {
				row500Hits++
			}
		}
		if row500Hits != 1 {
			t.Fatalf("2-A rename: row500 appeared %d times in update.nodes, want 1", row500Hits)
		}
		requireFullVisitResultWith(t, &m2, trRen, true, "2-A rename")
		trRm := mk(extA)
		m2.updateWindows(trRm, nil)
		if visited(&m2) != 3 || m2.rel.lastResolved != 1 {
			t.Fatalf("2-A remove visited=%d lastResolved=%d, want 3/1", visited(&m2), m2.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m2, trRm, true, "2-A remove")
		trRe := mk(extA, extB)
		m2.updateWindows(trRe, nil)
		if visited(&m2) != 4 || m2.rel.lastResolved != 1 {
			t.Fatalf("2-A restore visited=%d lastResolved=%d, want 4/1", visited(&m2), m2.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m2, trRe, true, "2-A restore")
		// 2-B: Immutable rebuild of row500 + list.Children slice.
		nextRows := slices.Clone(l2.rows)
		row500b := *nextRows[500]
		row500b.Label = "Label B2"
		nextRows[500] = &row500b
		listNode2 := listNode
		listNode2.Children = nextRows
		tr2B := &platform.AXNode{Role: "window", W: scrollWindow, H: scrollWindowH, Checked: -1, Children: []*platform.AXNode{extA, &extB2, &listNode2}}
		m2.updateWindows(tr2B, nil)
		if visited(&m2) != 4+1000+1 || m2.rel.lastResolved != 1 {
			t.Fatalf("2-B visited=%d lastResolved=%d, want 1005/1", visited(&m2), m2.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m2, tr2B, true, "2-B")
	})

	// Case 3: 1000-host shared target "ext-shared".
	t.Run("shared_target_1000_hosts", func(t *testing.T) {
		shared := &platform.AXNode{ID: "ext-shared", Role: "statictext", Label: "Shared", Checked: -1}
		l3 := newScrollList(1, sizes)
		for _, r := range l3.rows {
			r.Label = "Shared"
			r.LabelledByIDs = []string{"ext-shared"}
			r.LabelFromRelation = true
		}
		listNode := l3.viewport
		listNode.Scroller, listNode.Children = true, l3.rows
		mk := func(ext ...*platform.AXNode) *platform.AXNode {
			kids := append(slices.Clone(ext), &listNode)
			return &platform.AXNode{Role: "window", W: scrollWindow, H: scrollWindowH, Checked: -1, Children: kids}
		}
		var m3 mapper
		m3.updateWindows(mk(shared), nil)
		listNode.ShiftY = -7.5
		trScr := mk(shared)
		m3.updateWindows(trScr, nil)
		if visited(&m3) > 3+2*4 || m3.rel.lastResolved > 4 {
			t.Fatalf("case3 scroll visited=%d lastResolved=%d", visited(&m3), m3.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m3, trScr, true, "case3 scroll")
		shared2 := *shared
		shared2.Label = "Shared2"
		trRen := mk(&shared2)
		u3Ren := m3.updateWindows(trRen, nil)
		if visited(&m3) != 3 || m3.rel.lastResolved != 1000 {
			t.Fatalf("case3 rename visited=%d lastResolved=%d, want 3/1000", visited(&m3), m3.rel.lastResolved)
		}
		for i := range sizes {
			hostID := m3.id(fmt.Sprintf("list/row%d", i))
			hits := 0
			for _, n := range u3Ren.nodes {
				if n.id == hostID {
					hits++
				}
			}
			if hits != 1 {
				t.Fatalf("case3 rename: row%d appeared %d times in update.nodes, want 1", i, hits)
			}
		}
		requireFullVisitResultWith(t, &m3, trRen, true, "case3 rename")
		trRm := mk()
		m3.updateWindows(trRm, nil)
		if visited(&m3) != 2 || m3.rel.lastResolved != 1000 {
			t.Fatalf("case3 remove visited=%d lastResolved=%d, want 2/1000", visited(&m3), m3.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m3, trRm, true, "case3 remove")
		trRe := mk(shared)
		m3.updateWindows(trRe, nil)
		if visited(&m3) != 3 || m3.rel.lastResolved != 1000 {
			t.Fatalf("case3 restore visited=%d lastResolved=%d, want 3/1000", visited(&m3), m3.rel.lastResolved)
		}
		requireFullVisitResultWith(t, &m3, trRe, true, "case3 restore")
	})
}

func TestScrollEdgeVisitFallsBack(t *testing.T) {
	sizes := make([]float32, 50)
	for i := range sizes {
		sizes[i] = 20
	}
	for _, tc := range []struct {
		name          string
		before, after func(l *scrollList)
	}{
		{name: "unsorted starts", before: func(l *scrollList) {
			l.rows[10], l.rows[11] = l.rows[11], l.rows[10]
		}},
		{name: "unsorted ends", before: func(l *scrollList) {
			l.rows[10].H = 45
		}},
		{name: "rows changed", after: func(l *scrollList) {
			l.rows = append(l.rows[:len(l.rows):len(l.rows)], &platform.AXNode{ID: "list/extra", Role: "button", Label: "Extra", Checked: -1,
				X: scrollLeft, Y: scrollTop + 1000, W: scrollWidth, H: 20})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newScrollList(1, sizes)
			if tc.before != nil {
				tc.before(l)
			}
			var m mapper
			m.update(l.at(0, 0), nil)
			if tc.after != nil {
				tc.after(l)
			}
			tree := l.at(5, 0)
			m.update(tree, nil)
			// A full visit reaches every row; rows whose bounds did not
			// change skip their labels.
			if got, want := visited(&m), 2+len(l.rows); got < want {
				t.Errorf("visited %d entries, want a full visit of at least %d", got, want)
			}
			requireFullVisitResult(t, &m, tree, tc.name)
		})
	}
}

func TestScrollEdgeVisitKeepsFocus(t *testing.T) {
	sizes := make([]float32, 100)
	for i := range sizes {
		sizes[i] = 20
	}
	l := newScrollList(1, sizes)
	focused := *l.rows[80]
	focused.Focused = true
	l.rows[80] = &focused
	var m mapper
	if u := m.update(l.at(0, 0), nil); u.focus != m.id("list/row80") {
		t.Fatalf("focus = %d, want row 80", u.focus)
	}
	// The edge-only visit skips the focused row, then reaches it.
	for _, offset := range []float32{7.5, 1530, 1560} {
		if u := m.update(l.at(offset, 0), nil); u.focus != m.id("list/row80") {
			t.Fatalf("offset %v: focus = %d, want row 80", offset, u.focus)
		}
	}
}

func TestScrollNestedContainers(t *testing.T) {
	sizes := make([]float32, 60)
	for i := range sizes {
		sizes[i] = 20
	}
	l := newScrollList(1, sizes)
	inner := newScrollList(0, []float32{50, 50, 50, 50, 50})
	// The inner container scrolls on its own row.
	row := *l.rows[3]
	nested := inner.viewport
	nested.ID, nested.X, nested.Y, nested.H = "inner", row.X, row.Y, row.H
	nested.Scroller, nested.ShiftX = true, -35
	for _, r := range inner.rows {
		moved := *r
		moved.ID, moved.Y, moved.H, moved.Children = "inner/"+r.ID, row.Y, row.H, nil
		nested.Children = append(nested.Children, &moved)
	}
	row.Children = []*platform.AXNode{&nested}
	l.rows[3] = &row
	var m mapper
	m.update(l.at(0, 0), nil)
	for _, offset := range []float32{5, 50, 60.5, 75, 300, 10} {
		tree := l.at(offset, 0)
		m.update(tree, nil)
		requireFullVisitResult(t, &m, tree, fmt.Sprintf("offset %v", offset))
	}
}
