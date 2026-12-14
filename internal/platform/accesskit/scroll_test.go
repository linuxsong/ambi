package accesskit

import (
	"fmt"
	"math/rand/v2"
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
func mappedByPath(m *mapper) map[string]node {
	out := map[string]node{}
	var walk func(id uint64, path string)
	walk = func(id uint64, path string) {
		n := m.byID[id].node
		for i, c := range n.children {
			walk(c, fmt.Sprintf("%s/%d", path, i))
		}
		n.id, n.children, n.activeDescendant = 0, nil, 0
		out[path] = n
	}
	walk(rootID, "")
	return out
}

// requireFullVisitResult fails unless m maps the tree as a fresh mapper's
// full visit does.
func requireFullVisitResult(t *testing.T, m *mapper, tree *platform.AXNode, step string) {
	t.Helper()
	var fresh mapper
	fresh.update(tree, nil)
	got, want := mappedByPath(m), mappedByPath(&fresh)
	if len(got) != len(want) || len(m.byID) != len(fresh.byID) {
		t.Fatalf("%s: %d nodes (%d entries), full visit %d (%d entries)", step, len(got), len(m.byID), len(want), len(fresh.byID))
	}
	for path, w := range want {
		if g, ok := got[path]; !ok || !sameNode(g, w) {
			t.Fatalf("%s: node %q = %+v, full visit %+v", step, path, g, w)
		}
	}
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
