package ui

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/agent"
)

func TestGridViewAgentSemantics(t *testing.T) { inModes(t, testGridViewAgentSemantics) }

func testGridViewAgentSemantics(t *testing.T, headless func(*testing.T, View) *Headless) {
	items := gridTestItems(7)
	sel := Selection{anchor: items[1], cursor: "list-only"}
	sel.Set(items[1])
	changes, opened := 0, -1
	width := float32(150)
	disabled := false
	v := newView(func(*Cx) Element {
		return Div().Disabled(disabled).Child(GridView("grid", gridTestModel(items), func(_ *Cx, key string, i int) Element {
			switch i {
			case 0:
				return Text("private caption").Private()
			case 1:
				return Button("save", "Save").OnClick(func(*Cx) {})
			}
			return Text(key)
		}).Label("Photos").CellSize(50, 40).Width(width).Height(100).Selection(&sel).
			OnSelectionChange(func(*Cx) { changes++ }).OnActivate(func(_ *Cx, i int) { opened = i }))
	})
	h := headless(t, v)
	interact := hello(t, h, agent.CapInteract)
	act := func(c *agent.Client, id, op string) error {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: op})
		return err
	}
	observe := func() *agent.ObserveResult {
		t.Helper()
		r, err := interact.Observe(agent.ObserveParams{})
		must(t, err)
		return &r
	}
	checkFocus := func(id string) {
		t.Helper()
		o := observe()
		if o.Focus != id || o.Tree.Find(id) == nil || !o.Tree.Find(id).Focused {
			t.Fatalf("observe focus %q; wanted %q", o.Focus, id)
		}
		var count int
		var walk func(*SemNode)
		walk = func(n *SemNode) {
			if n.Focused {
				count++
			}
			for _, c := range n.Children {
				walk(c)
			}
		}
		walk(o.Tree)
		if count != 1 {
			t.Fatalf("published %d focus targets", count)
		}
		var axFocused []string
		ax := presentAX(t, h)
		for _, target := range []string{"grid", "grid/item00", "grid/item01", "grid/item02", "grid/item03", "grid/item01/save"} {
			if p := findAX(ax, target); p != nil && p.Focused {
				axFocused = append(axFocused, target)
			}
		}
		if !slices.Equal(axFocused, []string{id}) {
			t.Fatalf("AX focus %v; wanted %q", axFocused, id)
		}
	}
	old := h.Find("grid")
	if old == nil || old.Role != "grid" || *old.Count != 7 || *old.ColumnCount != 3 || *old.RowCount != 3 || !old.Multiselectable ||
		len(old.Children) != 3 || len(old.Children[2].Children) != 1 {
		t.Fatalf("initial grid %+v", old)
	}
	for row, r := range old.Children {
		if r.Role != "row" || r.ID != "" || r.Index != nil || *r.RowIndex != row {
			t.Fatalf("row %d: %+v", row, r)
		}
		for col, cell := range r.Children {
			if cell.Role != "gridcell" || *cell.RowIndex != row || *cell.ColumnIndex != col || *cell.Index != row*3+col ||
				!slices.Contains(cell.Actions, agent.OpFocus) || !slices.Contains(cell.Actions, agent.OpDeselect) {
				t.Fatalf("cell %d/%d: %+v", row, col, cell)
			}
		}
	}
	gridAX := findAX(presentAX(t, h), "grid")
	if !gridAX.GridView || !gridAX.Multiselectable || *gridAX.RowCount != 3 || *gridAX.ColumnCount != 3 ||
		!gridAX.Children[0].Children[0].GridView || *gridAX.Children[0].Children[0].RowIndex != 0 {
		t.Fatalf("AX collection metadata %+v", gridAX)
	}
	private := observe().Tree.Find("grid/item00")
	data, err := json.Marshal(private)
	must(t, err)
	if private == nil || !private.Private || *private.Index != 0 || *private.RowIndex != 0 || *private.ColumnIndex != 0 ||
		strings.Contains(string(data), "private caption") || old.Find(private.ID).Label != "private caption" {
		t.Fatalf("private cell %s", data)
	}
	must(t, act(interact, "grid/item02", agent.OpFocus))
	checkFocus("grid/item02")
	if !slices.Equal(sel.Keys(), []string{items[1]}) || sel.anchor != items[1] {
		t.Fatalf("focus changed selection %+v", sel)
	}
	for range 2 {
		must(t, act(interact, "grid/item03", agent.OpSelect))
	}
	checkFocus("grid/item02")
	if !sel.Has(items[3]) || changes != 1 || sel.anchor != items[1] || sel.cursor != "list-only" {
		t.Fatalf("select changed focus state: changes %d, selection %+v", changes, sel)
	}
	for range 2 {
		must(t, act(interact, "grid/item03", agent.OpDeselect))
	}
	if sel.Has(items[3]) || changes != 2 || sel.anchor != items[1] {
		t.Fatalf("deselect changed anchor or repeated: %+v", sel)
	}
	if err := act(interact, "grid/item03", agent.OpActivate); agent.ErrorCode(err) != agent.ErrDenied {
		t.Fatalf("open with interact: %v", err)
	}
	must(t, act(hello(t, h, agent.CapMutate), "grid/item03", agent.OpActivate))
	if opened != 3 || changes != 2 {
		t.Fatalf("opened %d, selection changes %d", opened, changes)
	}
	axAction(h, "grid/item01", "press")
	if opened != 1 || changes != 2 {
		t.Fatalf("AX opened %d, selection changes %d", opened, changes)
	}
	axAction(h, "grid/item03", "focus")
	checkFocus("grid/item03")
	must(t, act(interact, "grid/item01/save", agent.OpFocus))
	checkFocus("grid/item01/save")
	must(t, h.Press("f2"))
	checkFocus("grid/item01")
	before := h.Rev()
	update(h, v, func() { width = 100 })
	if now := h.Find("grid"); *now.ColumnCount != 2 || *now.RowCount != 4 || *now.Find("grid/item02").RowIndex != 1 ||
		*old.ColumnCount != 3 || *old.Find("grid/item02").RowIndex != 0 || h.Rev() == before {
		t.Fatalf("reflow changed old geometry or failed to revise the new geometry")
	}
	if _, err := interact.Act(agent.ActParams{Rev: before, Target: "grid/item00", Op: agent.OpFocus}); agent.ErrorCode(err) != agent.ErrStale {
		t.Fatalf("stale: %v", err)
	}
	update(h, v, func() { disabled = true })
	if err := act(interact, "grid/item00", agent.OpFocus); agent.ErrorCode(err) != agent.ErrDisabled {
		t.Fatalf("disabled: %v", err)
	}
	update(h, v, func() { items = nil; disabled = false })
	empty := h.Find("grid")
	if *empty.Count != 0 || *empty.RowCount != 0 || *empty.ColumnCount != 2 || len(empty.Children) != 0 {
		t.Fatalf("empty grid %+v", empty)
	}
	h.Focus("grid")
	checkFocus("grid")
	noErrors(t, h)
}

func TestGridViewUnpublishedFocus(t *testing.T) {
	items := gridTestItems(1000)
	v := newView(func(*Cx) Element {
		return GridView("grid", gridTestModel(items), gridTestText).CellSize(50, 40).Width(100).Height(80)
	})
	h := headless(t, v)
	c := hello(t, h, agent.CapInteract)
	act := func(id, op string) error {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: id, Op: op})
		return err
	}
	must(t, act("grid/item01", agent.OpFocus))
	if n := h.Find("grid/item01"); !n.Focused || slices.Contains(n.Actions, agent.OpSelect) || slices.Contains(n.Actions, agent.OpActivate) {
		t.Fatalf("nonselectable cell %+v", n)
	}
	if err := act("grid/item01", agent.OpActivate); agent.ErrorCode(err) != agent.ErrBadRequest {
		t.Fatalf("open nonselectable: %v", err)
	}
	show := func(i int) { h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("grid", i, ScrollOptions{}) }) }
	focus := func(want string) {
		t.Helper()
		r, err := c.Observe(agent.ObserveParams{})
		must(t, err)
		if r.Focus != want || !r.Tree.Find(want).Focused || !findAX(presentAX(t, h), want).Focused {
			t.Fatalf("effective focus %q, want %q", r.Focus, want)
		}
	}
	show(900)
	focus("grid")
	if err := act("grid/item01", agent.OpFocus); agent.ErrorCode(err) != agent.ErrNotFound {
		t.Fatalf("unpublished id: %v", err)
	}
	show(1)
	focus("grid/item01")
	noErrors(t, h)
}

func TestGridViewAgentSingleSelection(t *testing.T) {
	selected, changes := -1, 0
	v := newView(func(*Cx) Element {
		return GridView("grid", gridTestModel(gridTestItems(4)), gridTestText).Selected(selected).
			OnSelect(func(_ *Cx, index int) { selected, changes = index, changes+1 })
	})
	h := headless(t, v)
	c := hello(t, h, agent.CapInteract)
	act := func(target, op string) error {
		_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: target, Op: op})
		return err
	}
	must(t, act("grid/item01", agent.OpFocus))
	for range 2 {
		must(t, act("grid/item00", agent.OpSelect))
	}
	if changes != 1 || selected != 0 || !h.Find("grid/item01").Focused {
		t.Fatalf("single selection %d, changes %d, focus %q", selected, changes, h.Focused())
	}
	if err := act("grid/item00", agent.OpDeselect); agent.ErrorCode(err) != agent.ErrBadRequest || slices.Contains(h.Find("grid/item00").Actions, agent.OpDeselect) {
		t.Fatalf("deselect available for single selection: %v", err)
	}
	must(t, act("grid/item02", agent.OpActivate))
	if changes != 2 || selected != 2 || !h.Find("grid/item02").Focused {
		t.Fatalf("click fallback: selected %d, changes %d", selected, changes)
	}
	axAction(h, "grid/item00", "press")
	if changes != 3 || selected != 0 {
		t.Fatalf("AX fallback: selected %d, changes %d", selected, changes)
	}
}
