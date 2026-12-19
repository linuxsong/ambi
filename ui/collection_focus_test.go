package ui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/agent"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestCollectionSemanticFocus(t *testing.T) {
	for _, kind := range []string{"list", "table", "tree"} {
		for _, mode := range []string{"activate-only", "single", "multiple"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
					testCollectionSemanticFocus(t, headless, kind, mode)
				})
			})
		}
	}
}

func testCollectionSemanticFocus(t *testing.T, headless func(*testing.T, View) *Headless, kind, mode string) {
	items := []string{"alpha", "beta", "gamma"}
	key := func(s string) string { return s }
	var selection Selection
	single, note, opened := -1, "", ""
	disabled := false
	selection.Set("alpha", "gamma")
	var selectIndex func(*Cx, int)
	var selectKey func(*Cx, string)
	var multi *Selection
	switch mode {
	case "single":
		selectIndex = func(_ *Cx, index int) { single = index }
		selectKey = func(_ *Cx, key string) { single = slices.Index(items, key) }
	case "multiple":
		multi = &selection
	}
	openKey := func(_ *Cx, key string) { opened = key }
	openIndex := func(cx *Cx, index int) { openKey(cx, items[index]) }
	h := headless(t, newView(func(*Cx) Element {
		var collection Element
		switch kind {
		case "list":
			collection = List("items", Slice(items, key), func(_ *Cx, item string, _ int) Element { return Text(item) }).
				Width(320).Height(140).Selected(single).OnSelect(selectIndex).Selection(multi).OnActivate(openIndex)
		case "table":
			collection = Table("items", Slice(items, key), TextCol("name", "Name", key),
				Col("note", "Note", func(*Cx, string, int) Element {
					return TextField("text", note).OnChange(func(_ *Cx, s string) { note = s })
				})).
				Height(150).Selected(single).OnSelect(selectIndex).Selection(multi).OnActivate(openIndex)
		case "tree":
			var selected string
			if single >= 0 {
				selected = items[single]
			}
			collection = Tree("items", TreeOf(items, key, func(string) []string { return nil }),
				func(_ *Cx, item string) Element { return Text(item) }).Width(320).Height(140).
				Selected(selected).OnSelect(selectKey).Selection(multi).OnActivate(openKey)
		}
		return Div().Column().Child(Button("before", "Before"), Div().Disabled(disabled).Child(collection))
	}))
	rows := "items"
	if kind == "table" {
		rows += "/rows"
	}
	beta := rows + "/beta"
	alpha := rows + "/alpha"
	gamma := rows + "/gamma"
	target := beta
	if kind == "table" {
		target += "/name"
	}
	axFocus := func(id string) {
		h.do(func() { (*platformHandler)(h.w).AXAction(id, "focus") })
	}
	assertRow := func(id string) {
		t.Helper()
		if n := h.Find(id); n == nil || n.Selected != (mode != "activate-only") {
			t.Fatalf("row %s selection: %+v", id, n)
		}
		axRoot := presentAX(t, h)
		if mode == "activate-only" {
			if n := findAX(axRoot, id); n == nil || !n.Focused {
				t.Fatalf("activation-only row %s AX focus: %+v", id, n)
			}
		} else {
			if c := findAX(axRoot, rows); c == nil || !c.Focused || c.ActiveDescendantID != id {
				t.Fatalf("selectable collection %s AX active descendant: got %+v, want %q", rows, c, id)
			}
		}
	}
	if mode == "activate-only" {
		assertCursor := func(id string, index int) {
			t.Helper()
			if n := h.Find(id); n == nil || n.Selected {
				t.Fatalf("row %s selection: %+v", id, n)
			}
			h.do(func() {
				f := h.w.presented
				if got := f.byID.get(rows).list.cursorRow; got != index {
					t.Errorf("cursor row %d, want %d", got, index)
				}
				if got := f.focusRings.shown; got != (focusRingIDs{cursor: id}) {
					t.Errorf("focus rings %+v, want just %q", got, id)
				}
			})
		}
		h.Focus("before")
		must(t, h.Press("tab"))
		if h.Focused() != rows {
			t.Fatalf("Tab focused %q, want %q", h.Focused(), rows)
		}
		must(t, h.Press("down"))
		assertCursor(alpha, 0)
		must(t, h.Press("enter"))
		if opened != "alpha" {
			t.Fatalf("Tab, Down, Enter opened %q", opened)
		}
		opened = ""
		h.Focus("before")
		must(t, h.Click(target))
		assertCursor(beta, 1)
		if h.Focused() != rows || opened != "" {
			t.Fatalf("click focused %q, opened %q", h.Focused(), opened)
		}
		must(t, h.Press("enter"))
		if opened != "beta" {
			t.Fatalf("Enter after click opened %q", opened)
		}
		h.Focus("before")
		must(t, h.DoubleClick(gamma))
		assertCursor(gamma, 2)
		if h.Focused() != rows || opened != "gamma" {
			t.Fatalf("double click focused %q, opened %q", h.Focused(), opened)
		}
		opened = ""
	}
	for _, id := range []string{beta, target} {
		n := h.Find(id)
		if n == nil || !slices.Contains(n.Actions, agent.OpFocus) {
			t.Fatalf("focus action on %s: %+v", id, n)
		}
		if slices.Contains(n.Actions, agent.OpSelect) != (id == beta && mode != "activate-only") {
			t.Fatalf("select action on %s: %v", id, n.Actions)
		}
	}
	if target != beta && slices.Contains(findAX(presentAX(t, h), target).Actions, "press") {
		t.Fatal("a passive table cell published a press action")
	}
	axFocus(beta)
	assertRow(beta)
	if h.Focused() != rows || opened != "" {
		t.Fatalf("row focused %q, opened %q", h.Focused(), opened)
	}
	if mode == "multiple" && !slices.Equal(selection.Keys(), []string{"beta"}) {
		t.Fatalf("focus did not select only beta: %v", selection.Keys())
	}
	must(t, h.Press("enter"))
	if opened != "beta" {
		t.Fatalf("Enter opened %q", opened)
	}
	must(t, h.Press("down"))
	assertRow(gamma)
	must(t, h.Press("enter"))
	if opened != "gamma" {
		t.Fatalf("Down, Enter opened %q", opened)
	}
	axFocus(target)
	assertRow(beta)
	must(t, h.Press("enter"))
	if opened != "beta" {
		t.Fatalf("Enter after focusing %s opened %q", target, opened)
	}

	c := hello(t, h, agent.CapInteract)
	agentTarget := alpha
	if kind == "table" {
		agentTarget += "/name"
	}
	_, err := c.Act(agent.ActParams{Rev: h.Rev(), Target: agentTarget, Op: agent.OpFocus})
	must(t, err)
	assertRow(alpha)
	must(t, h.Press("enter"))
	if opened != "alpha" {
		t.Fatalf("Enter after Agent focus opened %q", opened)
	}
	if mode == "activate-only" {
		h.do(func() {
			items = []string{"gamma", "beta", "alpha"}
			h.w.invalidate(h.w.root)
		})
		assertRow(alpha)
		opened = ""
		must(t, h.Press("enter"))
		if opened != "alpha" {
			t.Fatalf("Enter after reordering opened %q", opened)
		}
	}

	if kind == "table" {
		id := beta + "/note/text"
		axFocus(id)
		h.Type("memo")
		if h.Focused() != id || note != "memo" || opened != "alpha" {
			t.Fatalf("editor focus %q, text %q, opened %q", h.Focused(), note, opened)
		}
		if n := h.Find(alpha); n.Selected != (mode != "activate-only") {
			t.Fatalf("editor changed row selection: %+v", n)
		}
		if c := findAX(presentAX(t, h), rows); c == nil || c.Focused || c.ActiveDescendantID != "" {
			t.Fatalf("table rows kept active descendant while row editor had focus: %+v", c)
		}
	}

	if mode == "multiple" {
		// Re-focus via alpha, Shift+Down selects beta too and moves ActiveDescendantID to beta,
		// then Ctrl/Cmd+Space deselects beta while keeping ActiveDescendantID on the cursor row.
		axFocus(alpha)
		assertRow(alpha)
		must(t, h.Press("shift-down"))
		if c := findAX(presentAX(t, h), rows); c == nil || c.ActiveDescendantID != beta {
			t.Fatalf("multi-select Shift+Down active descendant = %+v, want %q", c, beta)
		}
		must(t, h.Press("space"))
		if c := findAX(presentAX(t, h), rows); c == nil || c.ActiveDescendantID != beta {
			t.Fatalf("multi-select Space deselect active descendant = %+v, want %q", c, beta)
		}
	}

	h.Focus("before")
	if mode != "activate-only" {
		if c := findAX(presentAX(t, h), rows); c == nil || c.Focused || c.ActiveDescendantID != "" {
			t.Fatalf("unfocused collection kept active descendant: %+v", c)
		}
	}
	h.do(func() { disabled = true; h.w.invalidate(h.w.root) })
	if n := h.Find(target); n == nil || !n.Disabled || slices.Contains(n.Actions, agent.OpFocus) {
		t.Fatalf("disabled focus target: %+v", n)
	}
	axFocus(target)
	if h.Focused() != "before" {
		t.Fatalf("disabled item changed focus to %q", h.Focused())
	}
	noErrors(t, h)
}

// Enter on a button or clickable text in a selectable list's row runs that
// control, not the list's activation of the current row.
func TestListRowControlKeepsEnter(t *testing.T) {
	var log []string
	selected := 0
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().Column().Child(
			List("items", Slice([]string{"alpha", "beta"}, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
				return Div().Row().Child(
					Button("button", "Button").OnClick(func(*Cx) { log = append(log, "button "+s) }),
					Text("value "+s).ID("value").Selectable().OnClick(func(*Cx, TextClickEvent) { log = append(log, "text "+s) }),
				)
			}).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }).
				OnActivate(func(_ *Cx, i int) { log = append(log, "open "+strconv.Itoa(i)) }).Grow(1))
	}), HeadlessOptions{Width: 400, Height: 200})
	t.Cleanup(h.Close)
	for _, id := range []string{"items/alpha/button", "items/beta/value"} {
		h.Focus(id)
		must(t, h.Press("enter"))
	}
	h.Focus("items")
	must(t, h.Press("enter"))
	if want := []string{"button alpha", "text beta", "open 0"}; !slices.Equal(log, want) {
		t.Fatalf("Enter ran %q, want %q", log, want)
	}
	noErrors(t, h)
}

func assertCollectionRowsOrderedAndUnique(t *testing.T, h *Headless, rowsID string) {
	t.Helper()
	var prev int
	seen := make(map[string]bool)
	h.do(func() {
		col := h.w.presented.byID.get(rowsID)
		if col == nil || col.list == nil || len(col.children) == 0 {
			t.Fatalf("collection %q missing or has no content node", rowsID)
		}
		rows := col.children[0].children
		prev = -1
		for i, r := range rows {
			if r.attrs == nil {
				t.Fatalf("%s child %d has nil attrs", rowsID, i)
			}
			idx := r.attrs.index
			if idx <= prev {
				t.Fatalf("%s row order not strictly increasing at %d: %d <= %d", rowsID, i, idx, prev)
			}
			prev = idx
			if r.id != "" {
				if seen[r.id] {
					t.Fatalf("%s duplicate row ID %q", rowsID, r.id)
				}
				seen[r.id] = true
			}
			if got := placedListRow(col, idx); got != r {
				t.Fatalf("%s placedListRow(%d) = %v, want %v", rowsID, idx, got, r)
			}
		}
	})
}

func assertFocusClippedInSemantics(t *testing.T, h *Headless, rowsID, targetID string) {
	t.Helper()
	if got := h.Focused(); got != targetID {
		t.Fatalf("focused = %q, want %q", got, targetID)
	}
	sem := h.Find(targetID)
	if sem == nil || !sem.Focused {
		t.Fatalf("semantic node %q missing or not focused: %+v", targetID, sem)
	}
	h.do(func() {
		f := h.w.presented
		n := f.byID.get(targetID)
		if n == nil {
			t.Fatalf("presented node %q missing", targetID)
		}
		if visible := n.bounds.Intersect(n.clip); !visible.Empty() {
			t.Fatalf("offscreen focused node %q should be clipped, bounds=%v clip=%v visible=%v",
				targetID, n.bounds, n.clip, visible)
		}
		if hit := f.hitTest(n.bounds.Center()); hit == n {
			t.Fatalf("offscreen focused node %q must not be hit-testable", targetID)
		}
		if col := f.byID.get(rowsID); col != nil && col.list != nil && len(col.children) > 0 {
			for _, r := range col.children[0].children {
				if placed := placedListRow(col, r.attrs.index); placed != r {
					t.Fatalf("placedListRow(%d) mismatch", r.attrs.index)
				}
			}
		}
	})
}

func TestCollectionPinsFocusedRow(t *testing.T) {
	modes := []string{"list-fixed", "list-estimated", "list-reverse", "list-headers", "table", "tree"}
	for _, kind := range modes {
		t.Run(kind, func(t *testing.T) {
			inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
				testCollectionPinsFocusedRow(t, headless, kind)
			})
		})
	}
}

func testCollectionPinsFocusedRow(t *testing.T, headless func(*testing.T, View) *Headless, kind string) {
	const count = 50
	items := make([]string, count)
	for i := range count {
		items[i] = fmt.Sprintf("item%02d", i)
	}
	key := func(s string) string { return s }
	selected := 0
	var selectedKey string
	tallRow2 := false
	expanded := map[string]bool{"group": true}
	var v View
	v = newView(func(*Cx) Element {
		var col Element
		switch kind {
		case "list-fixed", "list-estimated", "list-reverse", "list-headers":
			l := List("items", Slice(items, key), func(_ *Cx, item string, i int) Element {
				if kind == "list-headers" && i == 0 {
					return SectionHeader("Header").Child(Button("headbtn", "All"))
				}
				h := float32(25)
				if kind == "list-estimated" {
					h = float32(22 + i%4*6)
					if i == 2 && tallRow2 {
						h = 60
					}
				}
				row := Div().Row().Height(h).Child(
					Button("edit", item),
					Button("extra", "Extra"),
				)
				return row
			}).Width(300).Height(100).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i })
			switch kind {
			case "list-estimated":
				l.EstimatedRowHeight(25)
			case "list-reverse":
				l.RowHeight(25).ColumnReverse()
			case "list-headers":
				l.RowHeight(25).SectionHeaders(func(i int) bool { return i == 0 })
			default:
				l.RowHeight(25)
			}
			col = l
		case "table":
			col = Table("items", Slice(items, key),
				TextCol("name", "Name", key).MinWidth(100),
				Col("action", "Action", func(*Cx, string, int) Element {
					return Button("edit", "Edit")
				}).Width(120),
			).Width(200).Height(125).RowHeight(25).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }).
				OnCellClick(func(*Cx, int, string) {})
		case "tree":
			children := func(item string) []string {
				if item == "group" {
					return items[1:]
				}
				return nil
			}
			roots := []string{"group"}
			items[0] = "group"
			col = Tree("items", TreeOf(roots, key, children), func(_ *Cx, item string) Element {
				return Div().Row().Child(Button("edit", item))
			}).Width(300).Height(100).RowHeight(25).
				Expanded(func(k string) bool { return expanded[k] }).
				OnExpand(func(_ *Cx, k string, open bool) { expanded[k] = open }).
				Selected(selectedKey).OnSelect(func(_ *Cx, k string) { selectedKey = k })
		}
		return Div().ID("root").Column().Child(
			Button("before", "Before"),
			col,
			// Same prefix with a longer name must never match focusedCollectionRow.
			Button("items2", "Sibling"),
		)
	})

	h := headless(t, v)
	rowsID := "root/items"
	rowSuffix := "/edit"
	if kind == "table" {
		rowsID = "root/items/rows"
		rowSuffix = "/action/edit"
	}
	rowID := func(i int) string { return rowsID + "/" + items[i] }
	targetID := func(i int) string { return rowID(i) + rowSuffix }
	scrollTo := func(i int) {
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex(rowsID, i, ScrollOptions{}) })
	}

	// 1. Focus an item near the top and scroll to the bottom (pinned < first).
	topTarget := targetID(2)
	h.Focus(topTarget)
	if h.Focused() != topTarget {
		t.Fatalf("initial focus = %q, want %q", h.Focused(), topTarget)
	}
	scrollTo(count - 1)
	assertFocusClippedInSemantics(t, h, rowsID, topTarget)
	assertCollectionRowsOrderedAndUnique(t, h, rowsID)
	if h.Find(rowID(3)) != nil {
		t.Fatalf("non-focused offscreen row %q should remain virtualized out", rowID(3))
	}

	// Estimated height changes on the pinned offscreen row must not steal anchor.
	if kind == "list-estimated" {
		beforeAnchorTop := mustBounds(t, h, rowID(count-1)).Y
		update(h, v, func() { tallRow2 = true })
		afterAnchorTop := mustBounds(t, h, rowID(count-1)).Y
		if absDiff(beforeAnchorTop, afterAnchorTop) > 1 {
			t.Fatalf("offscreen pinned row height change shifted bottom row: %v -> %v", beforeAnchorTop, afterAnchorTop)
		}
		assertFocusClippedInSemantics(t, h, rowsID, topTarget)
	}

	// Table cell itself focusable via OnCellClick + horizontal scroll.
	if kind == "table" {
		cellID := rowID(2) + "/name"
		scrollTo(2)
		h.Focus(cellID)
		scrollTo(count - 1)
		assertFocusClippedInSemantics(t, h, rowsID, cellID)
		h.do(func() { h.w.state("root/items").setScrollX(20); h.w.markDirty() })
		assertFocusClippedInSemantics(t, h, rowsID, cellID)
		scrollTo(2)
		h.Focus(topTarget)
		scrollTo(count - 1)
	}

	// 2. Scroll back into view: no duplicate row build / ID error.
	scrollTo(2)
	assertCollectionRowsOrderedAndUnique(t, h, rowsID)
	if h.Focused() != topTarget {
		t.Fatalf("focus after scroll back = %q, want %q", h.Focused(), topTarget)
	}
	h.do(func() {
		n := h.w.presented.byID.get(topTarget)
		if n == nil || n.bounds.Intersect(n.clip).Empty() {
			t.Fatalf("returned row %q should be visible in viewport: node=%v", topTarget, n)
		}
	})

	// 3. Reorder model while pinned offscreen (hint mismatch falls back to full scan).
	scrollTo(count - 1)
	assertFocusClippedInSemantics(t, h, rowsID, topTarget)
	if kind == "list-fixed" || kind == "table" {
		update(h, v, func() { items[2], items[4] = items[4], items[2] })
		assertFocusClippedInSemantics(t, h, rowsID, rowsID+"/"+items[4]+rowSuffix)
		assertCollectionRowsOrderedAndUnique(t, h, rowsID)
		update(h, v, func() { items[2], items[4] = items[4], items[2] })
	}

	// 4. Focus near the bottom and scroll to the top (pinned > last).
	scrollTo(count - 1)
	botTarget := targetID(count - 3)
	h.Focus(botTarget)
	scrollTo(0)
	assertFocusClippedInSemantics(t, h, rowsID, botTarget)
	assertCollectionRowsOrderedAndUnique(t, h, rowsID)
	if h.Find(rowID(count-4)) != nil {
		t.Fatalf("non-focused offscreen row %q should remain virtualized out", rowID(count-4))
	}
	scrollTo(count - 3)
	assertCollectionRowsOrderedAndUnique(t, h, rowsID)
	if h.Focused() != botTarget {
		t.Fatalf("focus after scroll back to bottom = %q, want %q", h.Focused(), botTarget)
	}

	// 5. SectionHeader control pinned offscreen keeps itemCount & setIndex accurate.
	if kind == "list-headers" {
		scrollTo(0)
		headBtn := rowsID + "/" + items[0] + "/headbtn"
		h.Focus(headBtn)
		scrollTo(count - 1)
		assertFocusClippedInSemantics(t, h, rowsID, headBtn)
		assertCollectionRowsOrderedAndUnique(t, h, rowsID)
		listNode := h.Find(rowsID)
		lastRow := h.Find(rowID(count - 1))
		if listNode == nil || listNode.Count == nil || *listNode.Count != count-1 {
			t.Fatalf("list-headers count = %+v, want %d", listNode, count-1)
		}
		if lastRow == nil || lastRow.Index == nil || *lastRow.Index != count-2 {
			t.Fatalf("list-headers lastRow index = %+v, want %d", lastRow, count-2)
		}
	}

	// 6. Focus moves away -> offscreen pinned row is unpinned and discarded.
	scrollTo(0)
	h.Focus("root/before")
	if h.Find(rowID(count-3)) != nil {
		t.Fatalf("row %q remained built after focus left collection", rowID(count-3))
	}
	if h.Find(rowID(0)) == nil {
		t.Fatalf("visible row %q missing", rowID(0))
	}
	// Sibling with same ID prefix must never pin a row.
	h.Focus("root/items2")
	if h.Find(rowID(count-3)) != nil {
		t.Fatalf("sibling focus pinned row %q", rowID(count-3))
	}
	noErrors(t, h)
}

func TestCollectionLostFocusRecovery(t *testing.T) {
	for _, kind := range []string{"list", "table", "tree", "gridview"} {
		t.Run(kind, func(t *testing.T) {
			inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
				testCollectionLostFocusRecovery(t, headless, kind)
			})
		})
	}
}

func testCollectionLostFocusRecovery(t *testing.T, headless func(*testing.T, View) *Headless, kind string) {
	for _, loss := range []string{"remove-control", "hide-control", "disable-control", "remove-row", "offscreen-remove"} {
		t.Run(loss, func(t *testing.T) {
			items := make([]string, 30)
			for i := range items {
				items[i] = fmt.Sprintf("r%02d", i)
			}
			key := func(s string) string { return s }
			hideCtrl, disableCtrl, removeCtrl := false, false, false
			expanded := map[string]bool{"r00": true}
			selected := 0
			selectedKey := "r01"
			var v View
			v = newView(func(*Cx) Element {
				buildControl := func(item string) Element {
					if item == "r01" && removeCtrl {
						return Text("gone")
					}
					btn := Button("btn", item)
					if item == "r01" {
						btn.Hidden(hideCtrl).Disabled(disableCtrl)
					}
					return btn
				}
				switch kind {
				case "list":
					return Div().ID("root").Child(List("items", Slice(items, key), func(_ *Cx, item string, _ int) Element {
						return buildControl(item)
					}).Width(240).Height(100).RowHeight(25).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }))
				case "table":
					return Div().ID("root").Child(Table("items", Slice(items, key),
						Col("c", "C", func(_ *Cx, item string, _ int) Element { return buildControl(item) }).Width(200),
					).Width(240).Height(125).RowHeight(25).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }))
				case "tree":
					children := func(item string) []string {
						if item == "r00" {
							return items[1:]
						}
						return nil
					}
					return Div().ID("root").Child(Tree("items", TreeOf([]string{"r00"}, key, children), func(_ *Cx, item string) Element {
						return buildControl(item)
					}).Width(240).Height(100).RowHeight(25).
						Expanded(func(k string) bool { return expanded[k] }).
						OnExpand(func(_ *Cx, k string, open bool) { expanded[k] = open }).
						Selected(selectedKey).OnSelect(func(_ *Cx, k string) { selectedKey = k }))
				default:
					return Div().ID("root").Child(GridView("items", Slice(items, key), func(_ *Cx, item string, _ int) Element {
						return buildControl(item)
					}).Width(240).Height(100).CellSize(240, 25).Selected(selected).OnSelect(func(_ *Cx, i int) { selected = i }))
				}
			})
			h := headless(t, v)
			colID := "root/items"
			if kind == "table" {
				colID = "root/items/rows"
			}
			target := colID + "/r01/btn"
			if kind == "table" {
				target = colID + "/r01/c/btn"
			}
			h.Focus(target)
			if h.Focused() != target {
				t.Fatalf("focus = %q, want %q", h.Focused(), target)
			}
			if loss == "offscreen-remove" {
				h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex(colID, len(items)-1, ScrollOptions{}) })
				if h.Focused() != target || h.Find(target) == nil {
					t.Fatalf("offscreen focus lost before mutation: %q", h.Focused())
				}
			}
			update(h, v, func() {
				switch loss {
				case "remove-control", "offscreen-remove":
					removeCtrl = true
				case "hide-control":
					hideCtrl = true
				case "disable-control":
					disableCtrl = true
				case "remove-row":
					if kind == "tree" {
						expanded["r00"] = false
					} else {
						items = slices.Delete(items, 1, 2)
					}
				}
			})
			if got := h.Focused(); got != colID {
				t.Fatalf("recovered focus = %q, want %q", got, colID)
			}
			semID := colID
			if kind == "gridview" {
				if loss == "remove-row" {
					semID = colID + "/r00"
				} else {
					semID = colID + "/r01"
				}
			}
			if sem := h.Find(semID); sem == nil || !sem.Focused {
				t.Fatalf("collection %q semantic focus (%s) = %+v", colID, semID, sem)
			}
			if loss == "offscreen-remove" {
				if kind == "gridview" {
					// Returning focus to the GridView scrolls the active cell (r01) back into view.
					if h.Find(target) != nil || h.Find(colID+"/r29") != nil {
						t.Fatalf("gridview offscreen recovery did not scroll back cleanly")
					}
				} else if h.Find(colID+"/r01") != nil {
					t.Fatalf("offscreen row r01 remained built after focus recovered to %q", colID)
				}
			}
			if kind == "gridview" {
				h.do(func() {
					if st := h.w.presented.byID.get(colID).list.grid.state; st.editing {
						t.Fatal("GridView editing remained true after recovery")
					}
				})
			}
			noErrors(t, h)
		})
	}
}

func TestCollectionFocusRecoveryEdgeCases(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		// 1. Non-focusable inner collection skips to focusable outer collection;
		// non-focusable standalone collection clears focus (stage 1).
		t.Run("non-focusable-and-nested", func(t *testing.T) {
			removeInner, removeStandalone := false, false
			var v View
			v = newView(func(*Cx) Element {
				outer := List("outer", Slice([]string{"o0"}, func(s string) string { return s }), func(_ *Cx, _ string, _ int) Element {
					return List("inner", Slice([]string{"i0"}, func(s string) string { return s }), func(_ *Cx, _ string, _ int) Element {
						if removeInner {
							return Text("done")
						}
						return Button("btn", "Inner")
					}).Width(200).Height(40).RowHeight(25) // non-focusable
				}).Width(240).Height(80).RowHeight(50).Focusable()
				standalone := List("alone", Slice([]string{"a0"}, func(s string) string { return s }), func(_ *Cx, _ string, _ int) Element {
					if removeStandalone {
						return Text("done")
					}
					return Button("btn", "Alone")
				}).Width(240).Height(60).RowHeight(30) // non-focusable
				return Div().ID("root").Column().Child(outer, standalone)
			})
			h := headless(t, v)
			h.Focus("root/outer/o0/inner/i0/btn")
			update(h, v, func() { removeInner = true })
			if got := h.Focused(); got != "root/outer" {
				t.Fatalf("nested recovery = %q, want root/outer", got)
			}
			h.Focus("root/alone/a0/btn")
			update(h, v, func() { removeStandalone = true })
			if got := h.Focused(); got != "" {
				t.Fatalf("non-focusable standalone recovery = %q, want empty", got)
			}
			noErrors(t, h)
		})

		// 2. Disabling/hiding a focused collection itself or a cell inside a
		// Table without row focusability clears focus cleanly (stage 1).
		t.Run("collection-self-and-table-cell-only", func(t *testing.T) {
			disableList, removeCell := false, false
			var v View
			v = newView(func(*Cx) Element {
				rows := []string{"r0"}
				if removeCell {
					rows = nil
				}
				return Div().ID("root").Column().Child(
					Div().Disabled(disableList).Child(
						List("items", Slice([]string{"a"}, func(s string) string { return s }), func(_ *Cx, s string, _ int) Element {
							return Text(s)
						}).Width(200).Height(60).RowHeight(25).Focusable(),
					),
					Table("tbl", Slice(rows, func(s string) string { return s }),
						TextCol("c", "C", func(s string) string { return s }).Width(120),
					).Width(200).Height(80).RowHeight(25).OnCellClick(func(*Cx, int, string) {}),
				)
			})
			h := headless(t, v)
			h.Focus("root/items")
			update(h, v, func() { disableList = true })
			if got := h.Focused(); got != "" {
				t.Fatalf("disabled collection focus = %q, want empty", got)
			}
			h.Focus("root/tbl/rows/r0/c")
			if h.Focused() != "root/tbl/rows/r0/c" {
				t.Fatalf("cell focus = %q", h.Focused())
			}
			update(h, v, func() { removeCell = true })
			if got := h.Focused(); got != "" {
				t.Fatalf("non-focusable table rows recovered focus to %q, want empty", got)
			}
			noErrors(t, h)
		})

		// 3. IME composition inside a pinned row survives offscreen scroll,
		// and ends cleanly if the field is removed.
		t.Run("composing-row-pinned-and-removed", func(t *testing.T) {
			items := make([]string, 30)
			for i := range items {
				items[i] = fmt.Sprintf("r%02d", i)
			}
			val := ""
			removeField := false
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Child(
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
						if i == 1 && !removeField {
							return TextField("tf", val).OnChange(func(_ *Cx, s string) { val = s })
						}
						return Text(item)
					}).Width(240).Height(100).RowHeight(25).Focusable(),
				)
			})
			h := headless(t, v)
			h.Focus("root/items/r01/tf")
			h.do(func() { h.w.preeditInput("ni", 2) })
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 25, ScrollOptions{}) })
			if h.Focused() != "root/items/r01/tf" || !h.w.composing {
				t.Fatalf("offscreen scroll broke composition: focus=%q composing=%v", h.Focused(), h.w.composing)
			}
			update(h, v, func() { removeField = true })
			if h.Focused() != "root/items" || h.w.composing {
				t.Fatalf("removed composing row: focus=%q composing=%v", h.Focused(), h.w.composing)
			}
			noErrors(t, h)
		})

		// 4. Programmatic focus to an offscreen row before render pins it and
		// scrolls it into view on commit.
		t.Run("programmatic-focus-offscreen-row", func(t *testing.T) {
			items := make([]string, 40)
			for i := range items {
				items[i] = fmt.Sprintf("r%02d", i)
			}
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Button("jump", "Jump").OnClick(func(cx *Cx) {
						cx.Focus("root/items/r35/btn")
					}),
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
						return Button("btn", item)
					}).Width(240).Height(100).RowHeight(25).Focusable(),
				)
			})
			h := headless(t, v)
			must(t, h.Click("root/jump"))
			if h.Focused() != "root/items/r35/btn" {
				t.Fatalf("programmatic focus = %q", h.Focused())
			}
			h.do(func() {
				n := h.w.presented.byID.get("root/items/r35/btn")
				if n == nil || n.bounds.Intersect(n.clip).Empty() {
					t.Fatalf("programmatically focused row should have scrolled into view: %v", n)
				}
			})
			noErrors(t, h)
		})

		// 5. Flipping ColumnReverse while scrolled past the new end yields last < -1
		// on the first build pass; unpinned lists (pinned == -1) must not build index -1,
		// and pinned row 0 must still build cleanly once.
		t.Run("reverse-toggle-negative-window", func(t *testing.T) {
			items := make([]string, 30)
			for i := range items {
				items[i] = fmt.Sprintf("r%02d", i)
			}
			reverse := false
			v := newView(func(*Cx) Element {
				l := List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
					return Button("btn", item)
				}).Width(240).Height(100).RowHeight(25).Focusable()
				if reverse {
					l.ColumnReverse()
				}
				return Div().ID("root").Child(l)
			})
			h := headless(t, v)
			h.Focus("root/items")
			must(t, h.Scroll("root/items", 300))
			update(h, v, func() { reverse = true })
			noErrors(t, h)
			assertCollectionRowsOrderedAndUnique(t, h, "root/items")

			update(h, v, func() { reverse = false })
			h.Focus("root/items/r00/btn")
			must(t, h.Scroll("root/items", 300))
			update(h, v, func() { reverse = true })
			if got := h.Focused(); got != "root/items/r00/btn" {
				t.Fatalf("pinned focus after reverse toggle = %q", got)
			}
			noErrors(t, h)
			assertCollectionRowsOrderedAndUnique(t, h, "root/items")
		})
	})
}

func TestFocusCollectionPinnedRowRefocusAndRepaint(t *testing.T) {
	items := make([]string, 30)
	for i := range items {
		items[i] = fmt.Sprintf("r%02d", i)
	}
	var boxBg Value[Color]
	boxBg.Set(RGB(0x112233))
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Column().Child(
			Div().Row().Child(
				Div().ID("hover").Size(40).
					Background(RGB(0x000000)).
					HoverStyle(func(s *Style) { s.Background(RGB(0xff0000)) }).
					Transition(120*time.Millisecond),
				Div().ID("bound").Size(40).BackgroundFrom(&boxBg),
			),
			List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
				return Button("btn", item)
			}).Width(240).Height(100).RowHeight(25).Focusable(),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	noErrors(t, h)

	// Pointer-focus row 1 (focusVisible == false), then scroll far offscreen.
	must(t, h.Click("root/items/r01/btn"))
	if h.Focused() != "root/items/r01/btn" {
		t.Fatalf("click focus = %q", h.Focused())
	}
	h.do(func() {
		if h.w.focusVisible {
			t.Fatal("pointer focus unexpectedly showed focus ring")
		}
		(&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 25, ScrollOptions{})
	})
	var pinned *node
	h.do(func() { pinned = h.w.presented.byID.get("root/items/r01/btn") })
	if pinned == nil || !pinned.bounds.Intersect(pinned.clip).Empty() {
		t.Fatalf("r01 should be pinned offscreen and clipped: %v", pinned)
	}

	// Refocusing the same offscreen element via keyboard/programmatic Focus must
	// schedule a frame, show the focus ring, scroll it back into view, and consume revealFocus.
	h.do(func() { (&Cx{w: h.w, view: v}).Focus("root/items/r01/btn") })
	h.do(func() {
		if h.w.revealFocus || !h.w.focusVisible {
			t.Fatalf("after refocus: revealFocus=%v focusVisible=%v", h.w.revealFocus, h.w.focusVisible)
		}
		n := h.w.presented.byID.get("root/items/r01/btn")
		if n == nil || n.bounds.Intersect(n.clip).Empty() {
			t.Fatalf("refocused row did not scroll back into view: %v", n)
		}
	})

	// Refocusing while already visible and keyboard-focused must still flush revealFocus
	// immediately so a subsequent ScrollToIndex is never yanked back, and tryPaintFrame stays unblocked.
	h.Focus("root/items/r01/btn")
	h.do(func() {
		if h.w.revealFocus {
			t.Fatal("revealFocus remained pending after visible refocus")
		}
		(&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 25, ScrollOptions{})
	})
	h.do(func() {
		n := h.w.presented.byID.get("root/items/r01/btn")
		if n == nil || !n.bounds.Intersect(n.clip).Empty() {
			t.Fatalf("subsequent ScrollToIndex was pulled back after same-ID Focus: %v", n)
		}
	})

	// Same-ID refocus while visible must not leave revealFocus blocking light repaint (canPaintFrame).
	h.Focus("root/items/r01/btn")
	h.Focus("root/items/r01/btn") // already visible and keyboard-focused
	h.do(func() {
		if !h.w.canPaintFrame() {
			t.Fatalf("canPaintFrame() = false after visible same-ID refocus (revealFocus=%v)", h.w.revealFocus)
		}
	})
	must(t, h.Hover("root/hover"))
	h.Advance(32 * time.Millisecond)
	var renders0, layouts0 int
	var hasColorTargets bool
	h.do(func() {
		hasColorTargets = len(h.w.presented.colorTargets) > 0
		renders0, layouts0 = h.w.renders, h.w.layouts
	})
	if !hasColorTargets {
		t.Fatal("expected active colorTargets during hover transition")
	}
	h.Focus("root/items/r01/btn")
	h.do(func() {
		if !h.w.canPaintFrame() {
			t.Fatalf("canPaintFrame() = false after refocus during colorTargets (revealFocus=%v)", h.w.revealFocus)
		}
		renders0, layouts0 = h.w.renders, h.w.layouts
	})
	h.do(func() { boxBg.Set(RGB(0xabcdef)) })
	h.Advance(32 * time.Millisecond)
	h.do(func() {
		if !h.w.presented.repainted || h.w.renders != renders0 || h.w.layouts != layouts0 {
			t.Fatalf("same-ID refocus blocked tryPaintFrame: repainted=%v renders=%d->%d layouts=%d->%d revealFocus=%v",
				h.w.presented.repainted, renders0, h.w.renders, layouts0, h.w.layouts, h.w.revealFocus)
		}
	})
	noErrors(t, h)
}

func TestFocusCollectionScopeBoundaryStopsRecovery(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("popover-in-row-dismiss-and-item-loss", func(t *testing.T) {
			items := []string{"r00", "r01", "r02"}
			popOpen := false
			dropItemA := false
			var trigRef Ref
			v := newView(func(*Cx) Element {
				var pop Element
				if popOpen {
					var a Element
					if !dropItemA {
						a = Button("item-a", "Action A")
					}
					pop = Popover("pop").Label("Row Menu").Trigger(&trigRef).FocusOnOpen(true).
						OnDismiss(func(*Cx) { popOpen = false }).
						Content(Div().Column().Gap(4).Child(a, Button("item-b", "Action B")))
				}
				return Div().ID("root").Column().Gap(8).Child(
					Button("outside", "Outside").Width(100),
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
						if item == "r01" {
							return Div().Row().Gap(4).Child(
								Button("trig", "Open").Ref(&trigRef).OnClick(func(*Cx) { popOpen = true }),
								pop,
							)
						}
						return Button("btn", item)
					}).Width(260).Height(120).RowHeight(32).Focusable(),
				)
			})
			h := headless(t, v)

			// 1. Open row popover and verify the layer boundary node is present.
			h.Focus("root/items/r01/trig")
			pressKeys(t, h, "enter")
			if !popOpen || h.Focused() != "root/items/r01/pop/item-a" {
				t.Fatalf("popover open = %v focus = %q", popOpen, h.Focused())
			}
			h.do(func() {
				p := h.w.presented.byID.get("root/items/r01/pop")
				if p == nil || p.layer == nil {
					t.Fatalf("expected layer boundary on popover node, got %v", p)
				}
			})

			// 2. Removing the focused item inside the popover must NOT escape to the outer List.
			update(h, v, func() { dropItemA = true })
			if got := h.Focused(); got == "root/items" || got != "" {
				t.Fatalf("focus after popover item loss = %q, must not recover to outer collection root/items", got)
			}

			// 3. Re-focus item-b inside popover, click outside backdrop (D057): must dismiss without jumping to outer List.
			h.Focus("root/items/r01/pop/item-b")
			if h.Focused() != "root/items/r01/pop/item-b" {
				t.Fatalf("refocus item-b = %q", h.Focused())
			}
			h.ClickAt(380, 350)
			if popOpen {
				t.Fatal("backdrop click did not dismiss popover")
			}
			if got := h.Focused(); got != "" {
				t.Fatalf("backdrop dismiss focus = %q, want empty (D057)", got)
			}

			// 4. Esc inside row popover still returns focus to the row trigger rather than the outer List.
			update(h, v, func() { dropItemA = false })
			h.Focus("root/items/r01/trig")
			pressKeys(t, h, "enter")
			if !popOpen || h.Focused() != "root/items/r01/pop/item-a" {
				t.Fatalf("reopen popover focus = %q", h.Focused())
			}
			pressKeys(t, h, "escape")
			if popOpen || h.Focused() != "root/items/r01/trig" {
				t.Fatalf("Esc focus = %q (popOpen=%v), want root/items/r01/trig", h.Focused(), popOpen)
			}
			noErrors(t, h)
		})

		t.Run("modal-dialog-and-nested-list-in-row-layer", func(t *testing.T) {
			items := []string{"r00", "r01", "r02"}
			innerItems := []string{"in0", "in1"}
			dlgOpen, popOpen := false, false
			dropDlgBtn, dropInnerBtn := false, false
			var popTrig Ref
			v := newView(func(*Cx) Element {
				var dlg Element
				if dlgOpen {
					var btn Element
					if !dropDlgBtn {
						btn = Button("dlg-btn", "Confirm")
					}
					dlg = Dialog("dlg").Title("Row Dialog").Content(Div().Child(btn))
				}
				var pop Element
				if popOpen {
					pop = Popover("pop").Label("Inner List Popover").Trigger(&popTrig).FocusOnOpen(true).
						OnDismiss(func(*Cx) { popOpen = false }).
						Content(List("inner", Slice(innerItems, func(s string) string { return s }), func(_ *Cx, it string, _ int) Element {
							if it == "in0" && dropInnerBtn {
								return Text(it)
							}
							return Button("btn", it)
						}).Width(180).Height(80).RowHeight(28).Focusable())
				}
				return Div().ID("root").Column().Child(
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
						if item == "r01" {
							return Div().Row().Gap(4).Child(
								Button("trig", "Open").Ref(&popTrig).OnClick(func(*Cx) { popOpen = true }),
								dlg,
								pop,
							)
						}
						return Button("btn", item)
					}).Width(260).Height(120).RowHeight(32).Focusable(),
				)
			})
			h := headless(t, v)

			// Modal inside a row: losing its sole button must stop at the modal boundary, never outer List.
			update(h, v, func() { dlgOpen = true })
			h.do(func() {
				if h.w.presented.modal == nil || !h.w.presented.modal.modal {
					t.Fatalf("expected active modal node, got %v", h.w.presented.modal)
				}
			})
			h.Focus("root/items/r01/dlg/body/dlg-btn")
			if h.Focused() != "root/items/r01/dlg/body/dlg-btn" {
				t.Fatalf("modal focus = %q", h.Focused())
			}
			update(h, v, func() { dropDlgBtn = true })
			if got := h.Focused(); got == "root/items" || got != "" {
				t.Fatalf("modal focus after losing button = %q, must not cross modal into root/items", got)
			}

			// Nested List inside a row Popover still recovers to the inner List within the same layer.
			update(h, v, func() { dlgOpen = false; popOpen = true })
			h.Focus("root/items/r01/pop/inner/in0/btn")
			if h.Focused() != "root/items/r01/pop/inner/in0/btn" {
				t.Fatalf("inner list focus = %q", h.Focused())
			}
			update(h, v, func() { dropInnerBtn = true })
			if got := h.Focused(); got != "root/items/r01/pop/inner" {
				t.Fatalf("inner list lost focus = %q, want root/items/r01/pop/inner", got)
			}
			noErrors(t, h)
		})
	})
}

func TestListRowAtAndVirtualWindowBounds(t *testing.T) {
	if first, last := virtualRowWindow(0, 0, 0); first != 0 || last != -1 {
		t.Fatalf("count=0 window = (%d, %d), want (0, -1)", first, last)
	}
	if first, last := virtualRowWindow(math.MinInt, math.MinInt, 10); first != 0 || last != -1 {
		t.Fatalf("MinInt window wrapped: (%d, %d), want (0, -1)", first, last)
	}
	if first, last := virtualRowWindow(math.MinInt, 3, 10); first != 0 || last != 5 {
		t.Fatalf("(MinInt, 3) window = (%d, %d), want (0, 5)", first, last)
	}
	if first, last := virtualRowWindow(5, math.MaxInt, 10); first != 3 || last != 9 {
		t.Fatalf("(5, MaxInt) window = (%d, %d), want (3, 9)", first, last)
	}
	if first, last := virtualRowWindow(math.MaxInt, math.MaxInt, 10); first <= last || last != 9 {
		t.Fatalf("(MaxInt, MaxInt) window = (%d, %d), want empty with last=9", first, last)
	}

	s := listSpec{n: 50, rowH: 20}
	for _, tc := range []struct {
		name string
		spec listSpec
		y    float32
		want int
	}{
		{"huge-neg", s, -1e30, -3},
		{"neg-inf", s, float32(math.Inf(-1)), -3},
		{"nan", s, float32(math.NaN()), -3},
		{"huge-pos", s, 1e30, 52},
		{"pos-inf", s, float32(math.Inf(1)), 52},
		{"tiny-rowh-pos", listSpec{n: 50, rowH: 1e-9}, 100, 52},
		{"tiny-rowh-neg", listSpec{n: 50, rowH: 1e-9}, -100, -3},
		{"maxint-1-normal", listSpec{n: math.MaxInt - 1, rowH: 20}, 100, 5},
		{"maxint-1-inf", listSpec{n: math.MaxInt - 1, rowH: 20}, float32(math.Inf(1)), math.MaxInt},
		{"maxint-normal", listSpec{n: math.MaxInt, rowH: 20}, 100, 5},
		{"maxint-inf", listSpec{n: math.MaxInt, rowH: 20}, float32(math.Inf(1)), math.MaxInt},
		{"maxint-neg", listSpec{n: math.MaxInt, rowH: 20}, -1e30, -3},
	} {
		if got := tc.spec.rowAt(tc.y); got != tc.want {
			t.Fatalf("%s: rowAt(%v) = %d, want %d", tc.name, tc.y, got, tc.want)
		}
	}
	for _, n := range []int{math.MaxInt - 1, math.MaxInt} {
		ms := listSpec{n: n, rowH: 20}
		if f, l := virtualRowWindow(ms.rowAt(0), ms.rowAt(80), ms.n); f != 0 || l != 6 {
			t.Fatalf("Len=%d top window = (%d, %d), want (0, 6)", n, f, l)
		}
		if f, l := virtualRowWindow(ms.rowAt(float32(math.Inf(1))), ms.rowAt(float32(math.Inf(1))), ms.n); f != math.MaxInt-2 || l != n-1 {
			t.Fatalf("Len=%d end window = (%d, %d), want (%d, %d)", n, f, l, math.MaxInt-2, n-1)
		}
		hm := NewHeadless(newView(func(*Cx) Element {
			return Div().ID("root").Child(
				List("items", maxRowsModel{n: n}, func(_ *Cx, item string, _ int) Element {
					return Text(item)
				}).Width(200).Height(80).RowHeight(20),
			)
		}), HeadlessOptions{Width: 240, Height: 120, ManualClock: true, verifyIncremental: true})
		if hm.Find("root/items/r0") == nil {
			hm.Close()
			t.Fatalf("Len=%d failed to build top rows", n)
		}
		noErrors(t, hm)
		hm.Close()
	}
	top, bottom := s.rowAt(-1e30), s.rowAt(-1e30+100)
	if first, last := virtualRowWindow(top, bottom, s.n); first <= last {
		t.Fatalf("huge negative scroll built non-empty window (%d, %d) from (%d, %d)", first, last, top, bottom)
	}

	// Render a tiny-RowHeight List with an extreme scroll offset to ensure runtime build never wraps.
	items := make([]string, 20)
	for i := range items {
		items[i] = fmt.Sprintf("r%02d", i)
	}
	h := NewHeadless(newView(func(*Cx) Element {
		return Div().ID("root").Child(
			List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
				return Text(item)
			}).Width(200).Height(80).RowHeight(1e-9),
		)
	}), HeadlessOptions{Width: 240, Height: 120, ManualClock: true, verifyIncremental: true})
	defer h.Close()
	must(t, h.Scroll("root/items", -1e12))
	noErrors(t, h)
	assertCollectionRowsOrderedAndUnique(t, h, "root/items")
}

func TestFocusCollectionOffscreenPinnedRowClipsOverflow(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := make([]string, 30)
		for i := range items {
			items[i] = fmt.Sprintf("r%02d", i)
		}
		topClicks, trapClicks := 0, 0
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("root").Child(
				List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
					if i == 28 {
						// Position a child far above row 28's bounds (spanning y=0 when scrolled to top);
						// only offscreen pinned rows clip overflow so it cannot intercept viewport clicks.
						return Div().Width(200).Height(25).Child(
							Button("btn", item),
							Button("trap", "Trap").Absolute().Left(0).Top(-700).Width(200).Height(80).
								OnClick(func(*Cx) { trapClicks++ }),
						)
					}
					return Button("btn", item).OnClick(func(*Cx) {
						if i == 0 {
							topClicks++
						}
					})
				}).Width(240).Height(100).RowHeight(25).Focusable(),
			)
		})
		h := headless(t, v)

		// While row 28 is visible in the viewport, its overflow is left unclipped.
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 28, ScrollOptions{}) })
		h.Focus("root/items/r28/btn")
		h.do(func() {
			r28 := h.w.presented.byID.get("root/items/r28")
			if r28 == nil || r28.style.overflowX == overflowHidden || r28.style.overflowY == overflowHidden {
				t.Fatalf("visible row 28 unexpectedly clipped: %+v", r28)
			}
		})

		// Scroll back to row 0: row 28 is pinned offscreen and built after [first..last],
		// so only OverflowHidden prevents its overflowing trap button from intercepting r00 clicks.
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 0, ScrollOptions{}) })
		h.do(func() {
			r28 := h.w.presented.byID.get("root/items/r28")
			r00 := h.w.presented.byID.get("root/items/r00")
			if r28 == nil || r28.style.overflowX != overflowHidden || r28.style.overflowY != overflowHidden {
				t.Fatalf("pinned offscreen row 28 not clipped: %+v", r28)
			}
			if r00 == nil || r00.style.overflowY == overflowHidden {
				t.Fatalf("visible row 00 should remain unclipped: %+v", r00)
			}
		})
		r00Sem := h.Find("root/items/r00/btn")
		if r00Sem == nil {
			t.Fatal("missing r00/btn semantics")
		}
		h.ClickAt(r00Sem.Bounds[0]+r00Sem.Bounds[2]/2, r00Sem.Bounds[1]+r00Sem.Bounds[3]/2)
		if trapClicks != 0 || topClicks != 1 {
			t.Fatalf("clicks after offscreen pin: topClicks=%d trapClicks=%d, want 1 and 0", topClicks, trapClicks)
		}
		noErrors(t, h)
	})
}

func TestFocusCollectionSameIDRefocusFastPath(t *testing.T) {
	items := make([]string, 30)
	for i := range items {
		items[i] = fmt.Sprintf("r%02d", i)
	}
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Child(
			List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
				return Button("btn", item)
			}).Width(240).Height(100).RowHeight(25).Focusable(),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 280, Height: 140, ManualClock: true, verifyIncremental: true})
	defer h.Close()

	// Keyboard-focus visible row 1, then refocus the exact same visible ID again:
	// must resolve synchronously with 0 full rebuilds and 0 extra presented frames.
	h.Focus("root/items/r01/btn")
	var layouts0, renders0 int
	var pass0, gen0 uint64
	h.do(func() {
		pass0, layouts0, renders0 = h.w.passSeq, h.w.layouts, h.w.renders
		gen0 = h.w.presented.gen
	})
	h.Focus("root/items/r01/btn")
	h.Advance(32 * time.Millisecond)
	h.do(func() {
		if h.w.passSeq != pass0 || h.w.layouts != layouts0 || h.w.renders != renders0 || h.w.presented.gen != gen0 {
			t.Fatalf("visible same-ID refocus rebuilt/committed unexpectedly: pass=%d->%d layouts=%d->%d renders=%d->%d gen=%d->%d",
				pass0, h.w.passSeq, layouts0, h.w.layouts, renders0, h.w.renders, gen0, h.w.presented.gen)
		}
		if h.w.revealFocus || !h.w.canPaintFrame() {
			t.Fatalf("after visible refocus: revealFocus=%v canPaintFrame=%v", h.w.revealFocus, h.w.canPaintFrame())
		}
	})

	// Scroll row 1 offscreen while it already has focusVisible == true, then refocus the same ID:
	// fast path must detect scroll change, dirty the frame, and scroll it back into view.
	must(t, h.Scroll("root/items", 600))
	h.do(func() {
		n := h.w.presented.byID.get("root/items/r01/btn")
		if n == nil || !n.bounds.Intersect(n.clip).Empty() {
			t.Fatalf("expected r01 offscreen after manual scroll, got %v", n)
		}
	})
	h.Focus("root/items/r01/btn")
	h.do(func() {
		n := h.w.presented.byID.get("root/items/r01/btn")
		if n == nil || n.bounds.Intersect(n.clip).Empty() {
			t.Fatalf("refocus after manual scroll did not scroll r01 back into view: %v", n)
		}
	})
	noErrors(t, h)

	// Padding exceeding Height yields vp <= 0 so first > last+1; pinned row must still build at most once.
	var vPad View
	vPad = newView(func(*Cx) Element {
		return Div().ID("root").Child(
			List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
				return Button("btn", item)
			}).Width(240).Height(80).PaddingY(60).RowHeight(25).Focusable(),
		)
	})
	hPad := NewHeadless(vPad, HeadlessOptions{Width: 280, Height: 140, ManualClock: true, verifyIncremental: true})
	defer hPad.Close()
	hPad.Focus("root/items/r02/btn")
	must(t, hPad.Scroll("root/items", 300))
	assertCollectionRowsOrderedAndUnique(t, hPad, "root/items")
	if got := hPad.Focused(); got != "root/items/r02/btn" {
		t.Fatalf("pinned focus under negative vp = %q", got)
	}
	noErrors(t, hPad)
}

func TestFocusCollectionRovingActionGroupPrecedence(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("row-toolbar-and-segmented-keep-focus-on-item-loss", func(t *testing.T) {
			items := []string{"r00", "r01", "r02"}
			dropB, disableA, disableS2 := false, false, false
			segKeys := []string{"s1"}
			v := newView(func(*Cx) Element {
				return Div().ID("root").Child(
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
						if item != "r01" {
							return Button("btn", item)
						}
						tb := Toolbar("tb").Label("Row Actions").Child(Button("a", "A").Disabled(disableA))
						if !dropB {
							tb.Child(Button("b", "B"))
						}
						tb.Child(Button("c", "C"))
						seg := Segmented("seg", "").Label("Row Filters").SelectedKeys(segKeys).
							OnToggle(func(*Cx, string, bool) {}).
							Add(
								Segment("s1", "S1"),
								Segment("s2", "S2").Disabled(disableS2),
								Segment("s3", "S3"),
							)
						return Div().Row().Gap(6).Child(tb, seg)
					}).Width(420).Height(120).RowHeight(36).Focusable(),
				)
			})
			h := headless(t, v)

			// Removing/disabling a focused button inside an inner Toolbar recovers inside the Toolbar, not outer List.
			h.Focus("root/items/r01/tb/b")
			if h.Focused() != "root/items/r01/tb/b" {
				t.Fatalf("tb/b focus = %q", h.Focused())
			}
			update(h, v, func() { dropB = true })
			if got := h.Focused(); got != "root/items/r01/tb/a" {
				t.Fatalf("after removing tb/b focus = %q, want root/items/r01/tb/a", got)
			}
			update(h, v, func() { disableA = true })
			if got := h.Focused(); got != "root/items/r01/tb/c" {
				t.Fatalf("after disabling tb/a focus = %q, want root/items/r01/tb/c", got)
			}

			// Disabling a focused option inside a multi-select Segmented recovers inside Segmented, not outer List.
			h.Focus("root/items/r01/seg/s2")
			if h.Focused() != "root/items/r01/seg/s2" {
				t.Fatalf("seg/s2 focus = %q", h.Focused())
			}
			update(h, v, func() { disableS2 = true })
			if got := h.Focused(); got != "root/items/r01/seg/s1" {
				t.Fatalf("after disabling seg/s2 focus = %q, want root/items/r01/seg/s1", got)
			}
			noErrors(t, h)
		})

		t.Run("row-roving-group-or-row-gone-falls-back-to-outer-list", func(t *testing.T) {
			items := []string{"r00", "r01", "r02"}
			hideToolbar, hideSeg := false, false
			segKeys := []string{"s1"}
			v := newView(func(*Cx) Element {
				return Div().ID("root").Child(
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
						row := Div().Row().Gap(6)
						if item == "r00" {
							row.Child(Toolbar("tb").Label("Row0").Child(Button("a", "A0"), Button("b", "B0")))
							return row
						}
						if item == "r01" {
							if !hideToolbar {
								row.Child(Toolbar("tb").Label("Row1").Child(Button("a", "A1"), Button("b", "B1")))
							}
							if !hideSeg {
								row.Child(Segmented("seg", "").Label("Filters1").SelectedKeys(segKeys).
									OnToggle(func(*Cx, string, bool) {}).
									Add(Segment("s1", "S1"), Segment("s2", "S2")))
							}
							return row
						}
						return Button("btn", item)
					}).Width(420).Height(120).RowHeight(36).Focusable(),
				)
			})
			h := headless(t, v)

			// Removing the entire inner Toolbar falls back to the enclosing List.
			h.Focus("root/items/r01/tb/a")
			update(h, v, func() { hideToolbar = true })
			if got := h.Focused(); got != "root/items" {
				t.Fatalf("after removing row toolbar focus = %q, want root/items", got)
			}

			// Removing the entire inner multi-select Segmented falls back to the enclosing List.
			h.Focus("root/items/r01/seg/s1")
			update(h, v, func() { hideSeg = true })
			if got := h.Focused(); got != "root/items" {
				t.Fatalf("after removing row segmented focus = %q, want root/items", got)
			}

			// Deleting the entire row hosting a Toolbar item falls back to the enclosing List.
			h.Focus("root/items/r00/tb/a")
			update(h, v, func() { items = items[1:] })
			if got := h.Focused(); got != "root/items" {
				t.Fatalf("after deleting row hosting toolbar focus = %q, want root/items", got)
			}
			noErrors(t, h)
		})

		t.Run("toolbar-containing-list-prefers-inner-list", func(t *testing.T) {
			items := []string{"r00", "r01", "r02"}
			dropRowBtn, dropList := false, false
			v := newView(func(*Cx) Element {
				tb := Toolbar("tb").Label("Host Toolbar").Child(Button("lead", "Lead"))
				if !dropList {
					tb.Child(
						List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
							if item == "r01" && dropRowBtn {
								return Text(item)
							}
							return Button("btn", item)
						}).Width(200).Height(96).RowHeight(28).Focusable(),
					)
				}
				tb.Child(Button("tail", "Tail"))
				return Div().ID("root").Child(tb)
			})
			h := headless(t, v)

			// Losing a row control inside a List nested inside a Toolbar recovers to the inner List, not outer Toolbar.
			h.Focus("root/tb/items/r01/btn")
			if h.Focused() != "root/tb/items/r01/btn" {
				t.Fatalf("nested list btn focus = %q", h.Focused())
			}
			update(h, v, func() { dropRowBtn = true })
			if got := h.Focused(); got != "root/tb/items" {
				t.Fatalf("after dropping nested list btn focus = %q, want root/tb/items", got)
			}

			// Only when the entire nested List disappears does recovery continue to the enclosing Toolbar.
			update(h, v, func() { dropList = true })
			if got := h.Focused(); got != "root/tb/lead" {
				t.Fatalf("after dropping entire nested list focus = %q, want root/tb/lead", got)
			}
			noErrors(t, h)
		})
	})
}

func TestFocusCollectionOffscreenPinnedOverflowToolbarPreservesFocus(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("synthetic-pinned-row-overflow-keeps-toolbar-focus", func(t *testing.T) {
			items := make([]string, 30)
			for i := range items {
				items[i] = fmt.Sprintf("r%02d", i)
			}
			tbClicks := 0
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Child(
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
						if i == 2 {
							return Div().Width(280).Height(25).Child(
								Toolbar("tb").Label("Overflow Row Toolbar").Absolute().Left(0).Top(30).Width(200).Height(24).
									Child(Button("a", "Action A").OnClick(func(*Cx) { tbClicks++ }), Button("b", "Action B").OnClick(func(*Cx) { tbClicks++ })),
							)
						}
						if i == 4 {
							// Overflows upward over earlier row 3 (lower Z-order) so pointer h.Click hits directly.
							return Div().Width(280).Height(25).Child(
								Toolbar("tb").Label("Up Overflow Row Toolbar").Absolute().Left(100).Top(-20).Width(160).Height(24).
									Child(Button("a", "Up A").OnClick(func(*Cx) { tbClicks++ }), Button("b", "Up B")),
							)
						}
						return Div().Row().Child(Button("btn", item).Width(80))
					}).Width(280).Height(100).RowHeight(25).Focusable(),
				)
			})
			h := headless(t, v)

			// 1. Top(30) overflows r02's 25px bounds inside the 100px List viewport:
			// scroll far offscreen so r02 is pinned with synthetic OverflowHidden(); focus must survive.
			h.Focus("root/items/r02/tb/a")
			if h.Focused() != "root/items/r02/tb/a" {
				t.Fatalf("initial toolbar focus = %q", h.Focused())
			}
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 25, ScrollOptions{}) })
			h.Advance(32 * time.Millisecond)
			if got := h.Focused(); got != "root/items/r02/tb/a" {
				t.Fatalf("offscreen scroll cleared Top(30) overflow toolbar focus to %q", got)
			}
			h.do(func() {
				r02 := h.w.presented.byID.get("root/items/r02")
				btn := h.w.presented.byID.get("root/items/r02/tb/a")
				if r02 == nil || r02.style.overflowX != overflowHidden || r02.style.overflowY != overflowHidden {
					t.Fatalf("r02 should stay pinned offscreen with synthetic OverflowHidden: %+v", r02)
				}
				if btn == nil || h.w.presented.toolbarItemClipped(btn) {
					t.Fatalf("toolbarItemClipped falsely treated synthetic pinned row clip as permanent: %v", btn)
				}
			})
			// Scroll back to row 2 and verify the overflowing toolbar remains keyboard-interactive (Right -> b, Enter).
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 2, ScrollOptions{}) })
			pressKeys(t, h, "right", "enter")
			if h.Focused() != "root/items/r02/tb/b" || tbClicks != 1 {
				t.Fatalf("after scroll back to r02: focus=%q clicks=%d, want r02/tb/b and 1", h.Focused(), tbClicks)
			}

			// 2. Top(-20) on r04 overflows upward over r03 (built earlier): preserves focus offscreen and accepts h.Click on return.
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 1, ScrollOptions{}) })
			h.Focus("root/items/r04/tb/a")
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 25, ScrollOptions{}) })
			h.Advance(32 * time.Millisecond)
			if got := h.Focused(); got != "root/items/r04/tb/a" {
				t.Fatalf("offscreen scroll cleared Top(-20) overflow toolbar focus to %q", got)
			}
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 1, ScrollOptions{}) })
			must(t, h.Click("root/items/r04/tb/a"))
			if tbClicks != 2 {
				t.Fatalf("tbClicks after clicking r04/tb/a = %d, want 2", tbClicks)
			}
			noErrors(t, h)
		})

		t.Run("real-row-overflow-hidden-still-relocates-toolbar-focus", func(t *testing.T) {
			items := make([]string, 30)
			for i := range items {
				items[i] = fmt.Sprintf("r%02d", i)
			}
			v := newView(func(*Cx) Element {
				return Div().ID("root").Child(
					List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
						if i == 2 {
							return Div().Width(240).Height(25).OverflowHidden().Child(
								Toolbar("tb").Label("Real Clipped Toolbar").Height(24).
									Child(Button("a", "A"), Button("b", "B").Absolute().Left(0).Top(40)),
							)
						}
						return Button("btn", item)
					}).Width(280).Height(100).RowHeight(25).Focusable(),
				)
			})
			h := headless(t, v)
			h.Focus("root/items/r02/tb/b")
			if got := h.Focused(); got != "root/items/r02/tb/a" {
				t.Fatalf("real OverflowHidden container failed to relocate clipped toolbar focus: got %q", got)
			}
			noErrors(t, h)
		})
	})
}

func TestFocusCollectionCxFocusSameIDWithSubsequentScrollToIndex(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := make([]string, 30)
		for i := range items {
			items[i] = fmt.Sprintf("r%02d", i)
		}
		bump := 0
		reverseOrder := false
		var v View
		v = newView(func(*Cx) Element {
			return Div().ID("root").Child(
				List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
					return Button("btn", fmt.Sprintf("%s-%d", item, bump)).OnClick(func(cx *Cx) {
						if i == 2 {
							bump++
							if reverseOrder {
								cx.ScrollToIndex("root/items", 25, ScrollOptions{})
								cx.Focus("root/items/r02/btn")
							} else {
								cx.Focus("root/items/r02/btn")
								cx.ScrollToIndex("root/items", 25, ScrollOptions{})
							}
						}
					})
				}).Width(240).Height(100).RowHeight(25).Focusable(),
			)
		})
		h := headless(t, v)

		// 1. Keyboard-focused r02/btn: pressing Enter calls cx.Focus(sameID) then cx.ScrollToIndex(25);
		// commit still validates focusAsked while row 25 stays scrolled into view.
		h.Focus("root/items/r02/btn")
		pressKeys(t, h, "enter")
		if got := h.Focused(); got != "root/items/r02/btn" {
			t.Fatalf("after Enter focus = %q", got)
		}
		h.do(func() {
			r25 := h.w.presented.byID.get("root/items/r25/btn")
			r02 := h.w.presented.byID.get("root/items/r02/btn")
			if r25 == nil || r25.bounds.Intersect(r25.clip).Empty() {
				t.Fatalf("row 25 was pulled back out of view by earlier Cx.Focus(sameID): %v", r25)
			}
			if r02 == nil || !r02.bounds.Intersect(r02.clip).Empty() {
				t.Fatalf("row 02 should remain pinned offscreen: %v", r02)
			}
			if h.w.revealFocus || h.w.focusAsked != "" || len(h.w.scrollCommands) != 0 {
				t.Fatalf("pending focus/scroll state leaked: reveal=%v asked=%q cmds=%d", h.w.revealFocus, h.w.focusAsked, len(h.w.scrollCommands))
			}
		})

		// 2. Pointer click (!wasVisible + needsFrame) on r02/btn -> cx.Focus(sameID) then cx.ScrollToIndex(25).
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 2, ScrollOptions{}) })
		must(t, h.Click("root/items/r02/btn"))
		if h.Focused() != "root/items/r02/btn" {
			t.Fatalf("after pointer click focus = %q", h.Focused())
		}
		h.do(func() {
			r25 := h.w.presented.byID.get("root/items/r25/btn")
			if r25 == nil || r25.bounds.Intersect(r25.clip).Empty() || !h.w.focusVisible {
				t.Fatalf("pointer click + cx.Focus + ScrollToIndex failed: r25=%v focusVisible=%v", r25, h.w.focusVisible)
			}
		})

		// 3. Reverse order (ScrollToIndex(25) before cx.Focus(sameID)): later cx.Focus reveals r02 back into view.
		reverseOrder = true
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/items", 2, ScrollOptions{}) })
		pressKeys(t, h, "enter")
		h.do(func() {
			r02 := h.w.presented.byID.get("root/items/r02/btn")
			if r02 == nil || r02.bounds.Intersect(r02.clip).Empty() {
				t.Fatalf("later cx.Focus(sameID) should override earlier ScrollToIndex(25): %v", r02)
			}
		})
		noErrors(t, h)
	})

	// Commit validation for cx.Focus("missing") followed by ScrollToIndex must still report OnError.
	items := make([]string, 30)
	for i := range items {
		items[i] = fmt.Sprintf("r%02d", i)
	}
	var v View
	v = newView(func(*Cx) Element {
		return Div().ID("root").Child(
			Button("bad", "Bad").OnClick(func(cx *Cx) {
				cx.Focus("root/items/missing/btn")
				cx.ScrollToIndex("root/items", 25, ScrollOptions{})
			}),
			List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
				return Button("btn", item)
			}).Width(240).Height(100).RowHeight(25).Focusable(),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 220, ManualClock: true})
	defer h.Close()
	must(t, h.Click("root/bad"))
	if len(h.Errors()) == 0 {
		t.Fatal("expected cx.Focus(missing) commit validation error")
	}
}

type maxRowsModel struct{ n int }

func (m maxRowsModel) Len() int         { return m.n }
func (m maxRowsModel) Key(i int) string { return fmt.Sprintf("r%d", i) }
func (m maxRowsModel) Item(i int) string {
	return m.Key(i)
}

func TestFocusCollectionRefFocusRebindDoesNotScrollOldContainer(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := make([]string, 30)
		for i := range items {
			items[i] = fmt.Sprintf("r%02d", i)
		}
		useB := false
		entryFocus := ""
		var targetRef Ref
		v := newView(func(*Cx) Element {
			return Div().ID("root").Row().Gap(8).Child(
				List("a", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
					btn := Button("btn", item)
					if i == 1 {
						btn.OnClick(func(cx *Cx) {
							entryFocus = cx.FocusedID()
							targetRef.Focus(cx)
							useB = true
						})
						if !useB {
							btn.Ref(&targetRef)
						}
					}
					return btn
				}).Width(160).Height(100).RowHeight(25).Focusable(),
				List("b", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, i int) Element {
					btn := Button("btn", item)
					if i == 1 && useB {
						btn.Ref(&targetRef)
					}
					return btn
				}).Width(160).Height(100).RowHeight(25).Focusable(),
			)
		})
		h := headless(t, v)

		// Focus r01 inside List A, then scroll A offscreen so r01 in A is pinned.
		h.Focus("root/a/r01/btn")
		h.do(func() { (&Cx{w: h.w, view: v}).ScrollToIndex("root/a", 25, ScrollOptions{}) })
		var scrollA0 float32
		h.do(func() {
			scrollA0 = h.w.presented.byID.get("root/a").scroll.Y
			r01 := h.w.presented.byID.get("root/a/r01/btn")
			if scrollA0 <= 0 || r01 == nil || !r01.bounds.Intersect(r01.clip).Empty() {
				t.Fatalf("expected List A scrolled away with r01 pinned: scrollA=%v r01=%v", scrollA0, r01)
			}
		})

		// Enter activates the focused offscreen button without stealing focus first:
		// targetRef.Focus(cx) hits the same-ID refocus path while ref rebinds to B/r01/btn.
		// Old container A must NOT scroll back to r01, while focus lands on B/r01/btn.
		pressKeys(t, h, "enter")
		if entryFocus != "root/a/r01/btn" {
			t.Fatalf("entryFocus = %q, want root/a/r01/btn", entryFocus)
		}
		if got := h.Focused(); got != "root/b/r01/btn" {
			t.Fatalf("rebound Ref focus = %q, want root/b/r01/btn", got)
		}
		h.do(func() {
			scrollA1 := h.w.presented.byID.get("root/a").scroll.Y
			if scrollA1 != scrollA0 {
				t.Fatalf("old container A scrolled from %v to %v on Ref rebind", scrollA0, scrollA1)
			}
		})
		noErrors(t, h)
	})
}

func TestFocusCollectionSameIDFocusDoesNotBreakPageDown(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		items := make([]string, 40)
		for i := range items {
			items[i] = fmt.Sprintf("r%02d", i)
		}
		sawFocus := ""
		v := newView(func(*Cx) Element {
			return Div().ID("root").Child(
				List("items", Slice(items, func(s string) string { return s }), func(_ *Cx, item string, _ int) Element {
					return Text(item)
				}).Width(240).Height(100).RowHeight(25).Focusable().
					OnKeyDown(func(cx *Cx, e KeyEvent) bool {
						if e.Key == KeyPageDown {
							sawFocus = cx.FocusedID()
							cx.Focus(sawFocus)
						}
						return false
					}),
			)
		})
		h := headless(t, v)

		// Scroll focusable selection-less List to Y=300 and focus the List itself.
		must(t, h.Scroll("root/items", 300))
		h.Focus("root/items")
		h.do(func() {
			if y := h.w.presented.byID.get("root/items").scroll.Y; y != 300 {
				t.Fatalf("initial scroll.Y = %v, want 300", y)
			}
		})

		// PageDown invokes cx.Focus(cx.FocusedID()) (queueing keyboard scrollCommandReveal with y=0)
		// and returns false; keyboardScrollTarget must ignore reveal commands and advance 300 -> 390.
		pressKeys(t, h, "pagedown")
		if sawFocus != "root/items" {
			t.Fatalf("OnKeyDown saw focus = %q, want root/items", sawFocus)
		}
		h.Advance(2 * time.Second)
		h.do(func() {
			y := h.w.presented.byID.get("root/items").scroll.Y
			if y != 390 {
				t.Fatalf("after PageDown scroll.Y = %v, want 390 (must not jump back to 90)", y)
			}
		})

		// Active w.scrollMotions holding a keyboard scrollCommandReveal (y=0) must also be skipped
		// by keyboardScrollTarget so subsequent PageDown advances 390 -> 480 instead of reverting to 90.
		h.do(func() {
			n := h.w.presented.byID.get("root/items")
			h.w.scrollMotions = map[string]scrollMotion{
				"root/items": {kind: scrollCommandReveal, keyboard: true, reveal: "root/items", slot: n.slot},
			}
			got, fromKb := h.w.keyboardScrollTarget(n)
			if fromKb || got.Y != 390 {
				t.Fatalf("keyboardScrollTarget with active reveal motion = (%v, %v), want (390, false)", got, fromKb)
			}
		})
		pressKeys(t, h, "pagedown")
		h.Advance(2 * time.Second)
		h.do(func() {
			if y := h.w.presented.byID.get("root/items").scroll.Y; y != 480 {
				t.Fatalf("after PageDown with active reveal motion scroll.Y = %v, want 480", y)
			}
		})
		noErrors(t, h)
	})
}

func TestFocusCollectionHiddenOrBlurredRevealDropped(t *testing.T) {
	inModes(t, func(t *testing.T, headless func(*testing.T, View) *Headless) {
		t.Run("hide-and-blur-drop-keyboard-reveal-without-dormant-scroll", func(t *testing.T) {
			hideCur := false
			withEarlierScroll := true
			moveToOther := false
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Button("other", "Other"),
					Div().ID("scroller").Width(240).Height(100).OverflowYScroll().Column().Child(
						Button("cur", "Current").Height(30).Shrink(0).Hidden(hideCur).OnClick(func(cx *Cx) {
							if withEarlierScroll {
								cx.ScrollTo("root/scroller", 500, ScrollOptions{})
							}
							cx.Focus("root/scroller/cur")
							if moveToOther {
								cx.Focus("root/other")
								return
							}
							hideCur = true
						}),
						Div().Height(700).Shrink(0),
					),
				)
			})
			h := headless(t, v)

			// 1. Scroll away from cur, trigger Enter: ScrollTo(500) -> Focus(cur) -> cur Hidden(true).
			// Hidden reveal must be dropped so ScrollTo(500) survives and no dormant motion lingers.
			h.Focus("root/scroller/cur")
			must(t, h.Scroll("root/scroller", 400))
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 400 {
					t.Fatalf("after Scroll(400) scroll.Y = %v, want 400", y)
				}
			})
			pressKeys(t, h, "enter")
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 500 {
					t.Fatalf("earlier ScrollTo(500) overwritten by hidden focus reveal: scroll.Y = %v", y)
				}
				if len(h.w.scrollMotions) != 0 {
					t.Fatalf("dormant scrollMotions lingered after hiding focused target: %+v", h.w.scrollMotions)
				}
			})
			// Unhiding cur later must NOT pull the scroll container back to Y=0.
			update(h, v, func() { hideCur = false })
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 500 {
					t.Fatalf("unhiding cur pulled scroll back to %v, want 500", y)
				}
			})

			// 2. Same without an earlier ScrollTo: hiding focused target at Y=400 drops reveal;
			// unhiding later keeps scroll at Y=400.
			withEarlierScroll = false
			h.Focus("root/scroller/cur")
			must(t, h.Scroll("root/scroller", 400))
			pressKeys(t, h, "enter")
			h.do(func() {
				if len(h.w.scrollMotions) != 0 {
					t.Fatalf("unexpected dormant motion without earlier scroll: %+v", h.w.scrollMotions)
				}
			})
			update(h, v, func() { hideCur = false })
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 400 {
					t.Fatalf("unhiding cur without earlier scroll pulled Y to %v, want 400", y)
				}
			})

			// 3. Handler calls cx.Focus(cur) then moves focus to another target outside scroller:
			// stale keyboard reveal on cur is dropped and scroller stays at Y=400.
			moveToOther = true
			h.Focus("root/scroller/cur")
			if got := h.Focused(); got != "root/scroller/cur" {
				t.Fatalf("before Step 3 enter: focus = %q, errs=%v", got, h.Errors())
			}
			must(t, h.Scroll("root/scroller", 400))
			pressKeys(t, h, "enter")
			if got := h.Focused(); got != "root/other" {
				t.Fatalf("focus = %q, want root/other (errs=%v)", got, h.Errors())
			}
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 400 {
					t.Fatalf("moved focus still scrolled old container to %v, want 400", y)
				}
				if len(h.w.scrollMotions) != 0 {
					t.Fatalf("unexpected scrollMotions after focus moved away: %+v", h.w.scrollMotions)
				}
			})
			if errs := h.Errors(); len(errs) != 2 || !strings.Contains(errs[0].Error(), "cannot take focus") || !strings.Contains(errs[1].Error(), "cannot take focus") {
				t.Fatalf("errors = %v, want 2 cx.Focus hidden-target validation errors", errs)
			}
		})

		t.Run("external-scrollIntoView-keeps-dormant-while-hidden-contract", func(t *testing.T) {
			hideTarget := true
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Child(
					Div().ID("scroller").Width(240).Height(100).OverflowYScroll().Column().Child(
						Div().Height(500).Shrink(0),
						Button("target", "Target").Height(30).Shrink(0).Hidden(hideTarget),
						Div().Height(200).Shrink(0),
					),
				)
			})
			h := headless(t, v)
			h.do(func() { (&Cx{w: h.w, view: v}).ScrollIntoView("root/scroller/target", ScrollOptions{}) })
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 0 {
					t.Fatalf("hidden external ScrollIntoView unexpectedly scrolled to %v", y)
				}
			})
			update(h, v, func() { hideTarget = false })
			h.do(func() {
				n := h.w.presented.byID.get("root/scroller/target")
				if n == nil || n.bounds.Intersect(n.clip).Empty() {
					t.Fatalf("unhidden target was not revealed by dormant ScrollIntoView: %v", n)
				}
			})
			noErrors(t, h)
		})

		t.Run("resolve-drops-hidden-and-blurred-keyboard-reveal-motion", func(t *testing.T) {
			hideCur := false
			var v View
			v = newView(func(*Cx) Element {
				return Div().ID("root").Column().Child(
					Button("other", "Other"),
					Div().ID("scroller").Width(240).Height(100).OverflowYScroll().Column().Child(
						Button("cur", "Current").Height(30).Shrink(0).Hidden(hideCur),
						Div().Height(700).Shrink(0),
					),
				)
			})
			h := headless(t, v)

			// 1. Pre-existing keyboard reveal motion targeting cur while cur is hidden on resolve
			// must be dropped directly in resolve (not retained as dormant with settled != nil).
			h.Focus("root/scroller/cur")
			must(t, h.Scroll("root/scroller", 400))
			h.do(func() {
				cur := h.w.presented.byID.get("root/scroller/cur")
				scr := h.w.presented.byID.get("root/scroller")
				h.w.scrollMotions = map[string]scrollMotion{
					"root/scroller": {
						kind: scrollCommandReveal, keyboard: true, reveal: "root/scroller/cur",
						leaf: cur.slot, slot: scr.slot, settled: &scrollSettlement{target: "root/scroller"},
					},
				}
			})
			update(h, v, func() { hideCur = true })
			h.do(func() {
				if len(h.w.scrollMotions) != 0 {
					t.Fatalf("resolve kept dormant motion for hidden keyboard reveal: %+v", h.w.scrollMotions)
				}
			})
			update(h, v, func() { hideCur = false })
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 400 {
					t.Fatalf("unhiding cur after resolve drop pulled scroll to %v, want 400", y)
				}
			})

			// 2. Pre-existing keyboard reveal motion targeting cur while focus moved to root/other
			// must be discarded in resolve (m.reveal != w.focus), leaving scroll at Y=400.
			h.Focus("root/scroller/cur")
			must(t, h.Scroll("root/scroller", 400))
			h.do(func() {
				cur := h.w.presented.byID.get("root/scroller/cur")
				scr := h.w.presented.byID.get("root/scroller")
				h.w.scrollMotions = map[string]scrollMotion{
					"root/scroller": {
						kind: scrollCommandReveal, keyboard: true, reveal: "root/scroller/cur",
						leaf: cur.slot, slot: scr.slot, settled: &scrollSettlement{target: "root/scroller"},
					},
				}
			})
			h.Focus("root/other")
			h.do(func() {
				if y := h.w.presented.byID.get("root/scroller").scroll.Y; y != 400 {
					t.Fatalf("resolve did not drop blurred keyboard reveal: scroll.Y = %v, want 400", y)
				}
				if len(h.w.scrollMotions) != 0 {
					t.Fatalf("resolve kept blurred keyboard reveal motion: %+v", h.w.scrollMotions)
				}
			})
			noErrors(t, h)
		})
	})
}

func TestFocusCollectionMultiLinePagingAccumulatesCaret(t *testing.T) {
	original := macTextKeys
	defer func() { macTextKeys = original }()
	for _, mac := range []bool{false, true} {
		name := "WindowsAndLinux"
		if mac {
			name = "macOS"
		}
		t.Run(name, func(t *testing.T) {
			macTextKeys = mac
			value := strings.Repeat("one row of text\n", 120)
			root := newView(func(*Cx) Element {
				return Div().ID("root").Child(
					TextArea("area", value).Width(180).Height(100),
				)
			})
			h := NewHeadless(root, HeadlessOptions{Width: 220, Height: 140, ManualClock: true, verifyIncremental: true})
			defer h.Close()
			h.Focus("root/area")
			h.do(func() { h.w.selectText(0, 0) })

			var mods Modifiers
			if mac {
				mods = ModAlt
			}
			var y1, y2 float32
			h.do(func() {
				n := h.w.presented.byID.get("root/area")
				ed := h.w.fieldEdit(n)
				if !h.w.areaKey(n, ed, KeyEvent{Key: KeyPageDown, Mods: mods}, platform.EditCommandNone) {
					t.Fatal("first PageDown not handled by areaKey")
				}
				if len(h.w.scrollCommands) != 1 || h.w.scrollCommands[0].kind != scrollCommandCaret {
					t.Fatalf("after 1st PageDown scrollCommands = %+v", h.w.scrollCommands)
				}
				y1 = h.w.scrollCommands[0].y
				if y1 < 50 {
					t.Fatalf("first page target too small: %v", y1)
				}
				if !h.w.areaKey(n, ed, KeyEvent{Key: KeyPageDown, Mods: mods}, platform.EditCommandNone) {
					t.Fatal("second PageDown not handled by areaKey")
				}
				if len(h.w.scrollCommands) != 2 || h.w.scrollCommands[1].kind != scrollCommandCaret {
					t.Fatalf("after 2nd PageDown scrollCommands = %+v", h.w.scrollCommands)
				}
				y2 = h.w.scrollCommands[1].y
				if y2 < y1+50 {
					t.Fatalf("second PageDown did not accumulate over uncommitted scrollCommandCaret: y1=%v y2=%v", y1, y2)
				}
			})
			h.Advance(time.Second)
			h.do(func() {
				n := h.w.presented.byID.get("root/area")
				if n.scroll.Y < y1+50 {
					t.Fatalf("committed two-page TextArea scroll.Y = %v, want >= %v (y2=%v)", n.scroll.Y, y1+50, y2)
				}
				// Active scrollMotions holding scrollCommandCaret must also remain readable by keyboardScrollTarget.
				h.w.scrollMotions = map[string]scrollMotion{
					"root/area": {kind: scrollCommandCaret, keyboard: true, y: y2 + y1, slot: n.slot},
				}
				got, fromKb := h.w.keyboardScrollTarget(n)
				if !fromKb || got.Y != y2+y1 {
					t.Fatalf("keyboardScrollTarget with active scrollCommandCaret = (%v, %v), want (%v, true)", got, fromKb, y2+y1)
				}
				h.w.scrollMotions = nil
			})
			noErrors(t, h)
		})
	}
}
