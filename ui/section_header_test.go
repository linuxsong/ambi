package ui

import (
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/agent"
)

func TestSectionHeaderSemanticsAndStyle(t *testing.T) { inModes(t, testSectionHeaderSemanticsAndStyle) }

func testSectionHeaderSemanticsAndStyle(t *testing.T, headless func(*testing.T, View) *Headless) {
	customMargin := false
	customColor := false
	v := newView(func(cx *Cx) Element {
		h1 := SectionHeader("Account").ID("h1")
		h2 := SectionHeader("Security").ID("h2")
		if customMargin {
			h2.MarginTop(24)
		}
		if customColor {
			h2.TextColor(RGB(0x123456)).FontSize(18).Label("Security settings")
		}
		return Div().ID("root").Column().Padding(16).Child(
			h1,
			Text("First field").ID("f1"),
			h2,
			Text("Second field").ID("f2"),
		)
	})
	h := headless(t, v)

	check := func(id, wantLabel string, wantColor Color, wantSize float32, wantWeight Weight) {
		t.Helper()
		sn := h.Find("root/" + id)
		if sn == nil || sn.Role != string(RoleHeading) || sn.Label != wantLabel || sn.Level != 0 || len(sn.Children) != 0 {
			t.Fatalf("%s semantic node = %+v, want role=%q label=%q level=0 children=0", id, sn, RoleHeading, wantLabel)
		}
		var n *node
		h.do(func() { n = h.w.presented.byID.get("root/" + id) })
		if n == nil || len(n.children) != 1 {
			t.Fatalf("%s node = %+v", id, n)
		}
		txt := n.children[0]
		if !txt.labelText || txt.ts.color != wantColor || txt.ts.size != wantSize || txt.ts.weight != wantWeight {
			t.Fatalf("%s text style = (labelText=%v color=%v size=%v weight=%v), want (true %v %v %v)",
				id, txt.labelText, txt.ts.color, txt.ts.size, txt.ts.weight, wantColor, wantSize, wantWeight)
		}
	}

	light := LightTheme()
	check("h1", "Account", light.TextMuted, light.FontSize, Bold)
	check("h2", "Security", light.TextMuted, light.FontSize, Bold)

	// Top spacing separates SectionHeader from the preceding item.
	f1, h2 := h.Find("root/f1"), h.Find("root/h2")
	if gap := h2.Bounds[1] - (f1.Bounds[1] + f1.Bounds[3]); gap != 12 {
		t.Fatalf("top spacing before h2 = %v, want 12", gap)
	}

	// Theme switch updates muted color and font size.
	custom := LightTheme()
	custom.TextMuted = RGB(0xabcdef)
	custom.FontSize = 16
	h.Run(func(a *App) { a.SetTheme(custom) })
	check("h1", "Account", custom.TextMuted, 16, Bold)

	// Explicit chained overrides take precedence over preset defaults.
	update(h, v, func() { customMargin, customColor = true, true })
	check("h2", "Security settings", RGB(0x123456), 18, Bold)
	f1, h2 = h.Find("root/f1"), h.Find("root/h2")
	if gap := h2.Bounds[1] - (f1.Bounds[1] + f1.Bounds[3]); gap != 24 {
		t.Fatalf("overridden top spacing before h2 = %v, want 24", gap)
	}
	noErrors(t, h)
}

func TestSectionHeaderRTLAlignment(t *testing.T) {
	var leftX, rightX float32
	for _, dir := range []LayoutDirection{LayoutDirectionLeftToRight, LayoutDirectionRightToLeft} {
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Width(300).LayoutDirection(dir).Child(
				SectionHeader("Account").ID("h"),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 320, Height: 120, verifyIncremental: true})
		var box, textBox Rect
		h.do(func() {
			n := h.w.presented.byID.get("root/h")
			box = n.bounds
			textBox = n.children[0].bounds
		})
		h.Close()
		if dir == LayoutDirectionLeftToRight {
			leftX = textBox.X
			if textBox.X != box.X {
				t.Fatalf("LTR text X=%v, want header X=%v", textBox.X, box.X)
			}
		} else {
			rightX = textBox.X + textBox.Width
			if absDiff(rightX, box.X+box.Width) > 0.5 || textBox.X <= leftX {
				t.Fatalf("RTL text %+v inside header %+v (LTR X=%v)", textBox, box, leftX)
			}
		}
	}
}

func TestListSectionHeadersSizes(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 || frameMetricsEnabled {
		t.Skip("size guard targets normal 64-bit builds")
	}
	// Relax low-frequency listSpec upper bound per D3160/D3341 while keeping
	// per-row structs (rowMeasure and builtRow) strictly locked.
	if s, rm, br := unsafe.Sizeof(listSpec{}), unsafe.Sizeof(rowMeasure{}), unsafe.Sizeof(builtRow{}); s > 256 || rm != 24 || br != 32 {
		t.Fatalf("listSpec/rowMeasure/builtRow sizes = %d/%d/%d, want <=256/24/32", s, rm, br)
	}
}

type sectionListRow struct {
	key    string
	label  string
	header bool
}

func TestListSectionHeadersNavigationAndSingleSelect(t *testing.T) {
	inModesWith(t, HeadlessOptions{ManualClock: true}, testListSectionHeadersNavigationAndSingleSelect)
}

func testListSectionHeadersNavigationAndSingleSelect(t *testing.T, headless func(*testing.T, View) *Headless) {
	// Starts with a header, includes adjacent headers (empty group), ends with a header.
	rows := []sectionListRow{
		{key: "h0", label: "Top", header: true},
		{key: "a", label: "Alpha"},
		{key: "h1", label: "Empty", header: true},
		{key: "h2", label: "Second", header: true},
		{key: "b", label: "Beta"},
		{key: "c", label: "Charlie"},
		{key: "d", label: "Delta"},
		{key: "h3", label: "Third", header: true},
		{key: "e", label: "Echo"},
		{key: "f", label: "Foxtrot"},
		{key: "h4", label: "Tail", header: true},
	}
	selected := -1
	activated := []int{}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(rows, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				if r.header {
					return SectionHeader(r.label)
				}
				return Text(r.label)
			}).
				SectionHeaders(func(i int) bool { return rows[i].header }).
				Selected(selected).
				OnSelect(func(cx *Cx, i int) { selected = i }).
				OnActivate(func(cx *Cx, i int) { activated = append(activated, i) }).
				Typeahead(func(r sectionListRow) string { return r.label }).
				RowHeight(28).Height(140),
		)
	})
	h := headless(t, v)

	// Semantics: list Count counts only ordinary rows (6); headers are RoleHeading with no Index/Level/actions;
	// ordinary rows have 0-based Index skipping headers.
	l := h.Find("root/list")
	if l == nil || l.Count == nil || *l.Count != 6 {
		t.Fatalf("list = %+v, want Count=6", l)
	}
	h0 := h.Find("root/list/h0")
	if h0 == nil || h0.Role != string(RoleHeading) || h0.Label != "Top" || h0.Index != nil || h0.Level != 0 ||
		len(h0.Children) != 0 || len(h0.Actions) != 0 {
		t.Fatalf("header semantics = %+v", h0)
	}
	wantRows := []struct {
		key string
		idx int
	}{{"a", 0}, {"b", 1}, {"c", 2}, {"d", 3}}
	for _, w := range wantRows {
		rn := h.Find("root/list/" + w.key)
		if rn == nil || rn.Role != string(RoleRow) || rn.Index == nil || *rn.Index != w.idx {
			t.Fatalf("row %s = %+v, want index %d", w.key, rn, w.idx)
		}
	}

	// Clicking or double-clicking a header neither selects nor activates nor moves focus.
	must(t, h.Click("root/list/h0"))
	must(t, h.DoubleClick("root/list/h0"))
	if selected != -1 || len(activated) != 0 {
		t.Fatalf("header click/doubleclick altered state: selected=%d activated=%v", selected, activated)
	}

	// Focus list: Down from -1 goes to first ordinary row (index 1, "a").
	wFocus := func() {
		t.Helper()
		h.Focus("root/list")
	}
	wFocus()
	must(t, h.Press("down"))
	if selected != 1 {
		t.Fatalf("down from -1 selected %d, want 1", selected)
	}
	// ActiveDescendantID maps model index 1 -> "root/list/a" (not "root/list/b" which has semantic Index 1!).
	if ln := findAX(presentAX(t, h), "root/list"); ln == nil || ln.ActiveDescendantID != "root/list/a" {
		t.Fatalf("ActiveDescendantID = %+v, want root/list/a", ln)
	}

	// Down skips adjacent headers h1, h2 and lands on "b" (index 4).
	must(t, h.Press("down"))
	if selected != 4 {
		t.Fatalf("down past adjacent headers selected %d, want 4", selected)
	}
	// Up skips back to "a" (index 1); Up again stays on "a" instead of landing on h0.
	must(t, h.Press("up"))
	if selected != 1 {
		t.Fatalf("up past adjacent headers selected %d, want 1", selected)
	}
	must(t, h.Press("up"))
	if selected != 1 {
		t.Fatalf("up at first ordinary row selected %d, want 1", selected)
	}

	// End skips trailing header h4 and selects "f" (index 9).
	must(t, h.Press("end"))
	if selected != 9 {
		t.Fatalf("end selected %d, want 9", selected)
	}
	// Down at last ordinary row stays at 9.
	must(t, h.Press("down"))
	if selected != 9 {
		t.Fatalf("down at last ordinary row selected %d, want 9", selected)
	}
	// Home skips leading header h0 and selects "a" (index 1).
	must(t, h.Press("home"))
	if selected != 1 {
		t.Fatalf("home selected %d, want 1", selected)
	}

	// PageDown from index 1 (page = 5-1 = 4 -> 5 "c"); then from 5 (+4 -> 9 "f");
	// PageUp from index 5 (5-4 = 1 "a"); test landing directly on a header:
	// From index 4 ("b"), page=4 -> 4+4=8 ("e"), and from 4 pageup -> 4-4=0 (header h0) -> reverses to 1 ("a").
	must(t, h.Click("root/list/b")) // selected = 4
	must(t, h.Press("pageup"))
	if selected != 1 {
		t.Fatalf("pageup landing on h0 selected %d, want 1", selected)
	}
	// Jump to 4 then pagedown to 7 (h3) if page=3 -> adjust height or jump from index 1 with page=4 -> index 5, then jump via click to 3+4=7.
	// Typeahead: "t" matches "Top"/"Third"/"Tail" only if headers weren't skipped -> must not match any header!
	must(t, h.Press("t"))
	if selected != 1 {
		t.Fatalf("typeahead 't' matched a header! selected=%d", selected)
	}
	// Advance past typeaheadDelay so 'e' starts a fresh prefix.
	h.Advance(2 * time.Second)
	must(t, h.Press("e")) // matches "Echo" (index 8), not "Empty" (h1)
	if selected != 8 {
		t.Fatalf("typeahead 'e' selected %d, want 8 (Echo)", selected)
	}
	must(t, h.Press("enter"))
	if !slices.Equal(activated, []int{8}) {
		t.Fatalf("enter activated %v, want [8]", activated)
	}

	// PageDown landing on header h3 (index 7): page=4 from index 3 ("b" is 4; let's select 4? 4-1? Wait: height 140 / 28 = 5 -> page = 4).
	// From index 1, pagedown goes to 5 ("c"); from index 5, wait: let's click index 1, then typeahead "s" (no match), instead click index 4?
	// Actually index 6 ("d") + 4 = 10 (h4): nearestItem(10, +1) fails forward and reverses to 9 ("f")!
	must(t, h.Click("root/list/d"))
	if selected != 6 {
		t.Fatalf("click d selected %d, want 6", selected)
	}
	must(t, h.Press("pagedown"))
	if selected != 9 {
		t.Fatalf("pagedown landing on h4 selected %d, want 9", selected)
	}
	noErrors(t, h)
}

func TestListSectionHeadersPageLandsOnInteriorHeader(t *testing.T) {
	// Viewport 120 / 30 = 4 rows -> page = 3.
	// Index 1 + 3 = 4 (header); forward finds 5 ("e").
	// Index 6 - 3 = 3 (header); backward finds 2 ("b").
	rows := []sectionListRow{
		{key: "h0", label: "H0", header: true},
		{key: "a", label: "A"},
		{key: "b", label: "B"},
		{key: "h1", label: "H1", header: true},
		{key: "h2", label: "H2", header: true},
		{key: "e", label: "E"},
		{key: "f", label: "F"},
	}
	selected := 1
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(rows, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				if r.header {
					return SectionHeader(r.label)
				}
				return Text(r.label)
			}).SectionHeaders(func(i int) bool { return rows[i].header }).
				Selected(selected).OnSelect(func(cx *Cx, i int) { selected = i }).
				RowHeight(30).Height(120),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 160, verifyIncremental: true})
	defer h.Close()

	h.Focus("root/list")
	must(t, h.Press("pagedown")) // 1 + 3 = 4 (h2), same dir +1 -> 5 ("e")
	if selected != 5 {
		t.Fatalf("pagedown onto interior header selected %d, want 5", selected)
	}
	must(t, h.Press("down")) // 6 ("f")
	if selected != 6 {
		t.Fatalf("down selected %d, want 6", selected)
	}
	must(t, h.Press("pageup")) // 6 - 3 = 3 (h1), same dir -1 -> 2 ("b")
	if selected != 2 {
		t.Fatalf("pageup onto interior header selected %d, want 2", selected)
	}
	noErrors(t, h)
}

func TestListSectionHeadersMultipleSelectionAndAgent(t *testing.T) {
	inModes(t, testListSectionHeadersMultipleSelectionAndAgent)
}

func testListSectionHeadersMultipleSelectionAndAgent(t *testing.T, headless func(*testing.T, View) *Headless) {
	rows := []sectionListRow{
		{key: "h0", label: "Header 0", header: true},
		{key: "a", label: "Alpha"},
		{key: "h1", label: "Header 1", header: true},
		{key: "b", label: "Beta"},
		{key: "c", label: "Charlie"},
		{key: "h2", label: "Header 2", header: true},
	}
	var sel Selection
	changes := 0
	menu := ""
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("files", Slice(rows, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				if r.header {
					return SectionHeader(r.label)
				}
				return Div().ID("c").Child(Text(r.label)).OnContextMenu(func(cx *Cx, x, y float32) { menu = r.key })
			}).
				SectionHeaders(func(i int) bool { return rows[i].header }).
				Selection(&sel).OnSelectionChange(func(cx *Cx) { changes++ }).
				RowHeight(28).Height(220),
		)
	})
	h := headless(t, v)

	want := func(what string, keys ...string) {
		t.Helper()
		if got := sel.Keys(); !slices.Equal(got, keys) {
			t.Fatalf("%s: selection %v, want %v", what, got, keys)
		}
		for _, r := range rows {
			node := h.Find("root/files/" + r.key)
			if r.header {
				if node.Selected {
					t.Fatalf("%s: header %s marked selected", what, r.key)
				}
			} else if node.Selected != slices.Contains(keys, r.key) {
				t.Fatalf("%s: row %s selected=%v, want %v", what, r.key, node.Selected, slices.Contains(keys, r.key))
			}
		}
	}

	// Click header: no selection, no cursor move, no change callback.
	must(t, h.Click("root/files/h0"))
	want("click header")
	if changes != 0 {
		t.Fatalf("changes = %d after clicking header", changes)
	}

	// Space from no cursor picks first ordinary row ("a").
	h.Focus("root/files")
	must(t, h.Press("space"))
	want("space from -1", "a")

	// Shift+Down skips h1 and selects a..b without h1.
	must(t, h.Press("shift-down"))
	want("shift-down across header", "a", "b")

	// Shift+Click from a to c skips h1.
	must(t, h.Click("root/files/a"))
	must(t, h.ClickWith("root/files/c", ModShift))
	want("shift-click across header", "a", "b", "c")

	// Shift+Click on header does nothing.
	must(t, h.ClickWith("root/files/h2", ModShift))
	want("shift-click on header", "a", "b", "c")

	// Mod+Click on header does nothing; Mod+Click on "b" removes it.
	must(t, h.ClickWith("root/files/h1", modKey()))
	must(t, h.ClickWith("root/files/b", modKey()))
	want("mod-click", "a", "c")

	// Mod+A selects only ordinary rows.
	must(t, h.Press("mod-a"))
	want("select all", "a", "b", "c")

	// Shift-F10 opens context menu of cursor row ("b" after mod-click? No, anchor/cursor stayed on "b" after mod-click).
	must(t, h.Press("shift-f10"))
	if menu != "b" {
		t.Fatalf("context menu = %q, want b", menu)
	}

	// Agent: select, deselect, activate, focus fail on header with bad_request; select/deselect work on ordinary rows.
	c, rev := agentHello(t, h, agent.CapInteract)
	for _, op := range []string{agent.OpSelect, agent.OpDeselect, agent.OpActivate, agent.OpFocus} {
		_, err := c.Act(agent.ActParams{Rev: rev, Target: "root/files/h1", Op: op})
		if agent.ErrorCode(err) != agent.ErrBadRequest {
			t.Fatalf("agent %s on header: err=%v, want bad_request", op, err)
		}
	}
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/files/a", Op: agent.OpDeselect}); err != nil {
		t.Fatal(err)
	}
	want("agent deselect a", "b", "c")
	rev = h.Rev()
	if _, err := c.Act(agent.ActParams{Rev: rev, Target: "root/files/a", Op: agent.OpSelect}); err != nil {
		t.Fatal(err)
	}
	want("agent select a", "a", "b", "c")

	if runtime.GOOS != "darwin" {
		// Ctrl+Down moves cursor without selecting, skipping header.
		must(t, h.Click("root/files/a"))
		must(t, h.Press("ctrl-down"))
		want("ctrl-down", "a")
		must(t, h.Press("ctrl-space"))
		want("ctrl-space", "a", "b")
	}
	noErrors(t, h)
}

func TestListSectionHeadersAllHeaders(t *testing.T) {
	rows := []sectionListRow{
		{key: "h0", label: "Header 0", header: true},
		{key: "h1", label: "Header 1", header: true},
	}
	selected := -1
	var sel Selection
	for _, multi := range []bool{false, true} {
		v := newView(func(cx *Cx) Element {
			l := List("list", Slice(rows, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				return SectionHeader(r.label)
			}).SectionHeaders(func(i int) bool { return rows[i].header }).
				Typeahead(func(r sectionListRow) string { return r.label }).
				Height(120)
			if multi {
				l.Selection(&sel)
			} else {
				l.Selected(selected).OnSelect(func(cx *Cx, i int) { selected = i })
			}
			return Div().ID("root").Column().Child(l)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 160, verifyIncremental: true})
		if ln := h.Find("root/list"); ln == nil || ln.Count == nil || *ln.Count != 0 {
			t.Fatalf("all-header list Count = %+v, want 0", ln)
		}
		h.Focus("root/list")
		for _, k := range []string{"down", "up", "home", "end", "pageup", "pagedown", "space", "mod-a"} {
			_ = h.Press(k)
		}
		_ = h.Press("h")
		if selected != -1 || sel.Len() != 0 {
			t.Fatalf("multi=%v: all-header selection changed (%d / %v)", multi, selected, sel.Keys())
		}
		noErrors(t, h)
		h.Close()
	}
}

func TestListSectionHeadersActivationOnlyAndColumnReverse(t *testing.T) {
	// Activation-only list skips headers and never focuses a header row.
	rows := []sectionListRow{
		{key: "h0", label: "H0", header: true},
		{key: "a", label: "Alpha"},
		{key: "h1", label: "H1", header: true},
		{key: "b", label: "Beta"},
	}
	activated := []string{}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(rows, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				if r.header {
					return SectionHeader(r.label)
				}
				return Text(r.label)
			}).SectionHeaders(func(i int) bool { return rows[i].header }).
				OnActivate(func(cx *Cx, i int) { activated = append(activated, rows[i].key) }).
				RowHeight(30).Height(140),
		)
	})
	h := NewHeadless(v, HeadlessOptions{Width: 300, Height: 180, verifyIncremental: true})
	defer h.Close()
	h.Focus("root/list")
	must(t, h.Press("down"))
	must(t, h.Press("down"))
	must(t, h.Press("enter"))
	if !slices.Equal(activated, []string{"b"}) {
		t.Fatalf("activated = %v, want [b]", activated)
	}
	// Clicking a header does not move the activation cursor.
	must(t, h.Click("root/list/h0"))
	must(t, h.Press("enter"))
	if !slices.Equal(activated, []string{"b", "b"}) {
		t.Fatalf("after header click, activated = %v, want [b b]", activated)
	}

	// ColumnReverse skips headers along visual directions.
	revSelected := -1
	rv := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(rows, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				if r.header {
					return SectionHeader(r.label)
				}
				return Text(r.label)
			}).SectionHeaders(func(i int) bool { return rows[i].header }).
				Selected(revSelected).OnSelect(func(cx *Cx, i int) { revSelected = i }).
				ColumnReverse().RowHeight(30).Height(140),
		)
	})
	rh := NewHeadless(rv, HeadlessOptions{Width: 300, Height: 180, verifyIncremental: true})
	defer rh.Close()
	rh.Focus("root/list")
	must(t, rh.Press("up")) // in ColumnReverse, Up advances model index -> first ordinary row (1)
	if revSelected != 1 {
		t.Fatalf("ColumnReverse up selected %d, want 1", revSelected)
	}
	must(t, rh.Press("up")) // skips h1 -> 3
	if revSelected != 3 {
		t.Fatalf("ColumnReverse second up selected %d, want 3", revSelected)
	}
	must(t, rh.Press("home")) // top of screen = last ordinary row (3)
	if revSelected != 3 {
		t.Fatalf("ColumnReverse home selected %d, want 3", revSelected)
	}
	must(t, rh.Press("end")) // bottom of screen = first ordinary row (1)
	if revSelected != 1 {
		t.Fatalf("ColumnReverse end selected %d, want 1", revSelected)
	}
	noErrors(t, h)
	noErrors(t, rh)
}

func TestListSectionHeadersVariableHeightAndRemap(t *testing.T) {
	inModes(t, testListSectionHeadersVariableHeightAndRemap)
}

func testListSectionHeadersVariableHeightAndRemap(t *testing.T, headless func(*testing.T, View) *Headless) {
	type item struct {
		key    string
		header bool
		tall   bool
	}
	var items []item
	for i := range 30 {
		if i%5 == 0 {
			items = append(items, item{key: fmt.Sprintf("k%d", i), header: true})
		} else {
			items = append(items, item{key: fmt.Sprintf("k%d", i), tall: i%2 == 0})
		}
	}
	v := newView(func(cx *Cx) Element {
		return Div().ID("root").Column().Child(
			List("list", Slice(items, func(it item) string { return it.key }), func(cx *Cx, it item, i int) Element {
				if it.header {
					return SectionHeader("Group " + it.key).Height(22)
				}
				h := float32(36)
				if it.tall {
					h = 54
				}
				return Div().Height(h).Child(Text(it.key))
			}).SectionHeaders(func(i int) bool { return items[i].header }).
				EstimatedRowHeight(40).Height(180),
		)
	})
	h := headless(t, v)

	checkCovered := func(step string) {
		t.Helper()
		list := h.Find("root/list")
		type box struct {
			idx  int
			y, h float32
		}
		var boxes []box
		for _, c := range list.Children {
			n := strings.TrimPrefix(c.ID, "root/list/k")
			idx, _ := strconv.Atoi(n)
			boxes = append(boxes, box{idx, c.Bounds[1], c.Bounds[3]})
		}
		slices.SortFunc(boxes, func(a, b box) int { return int(a.y - b.y) })
		for k := 1; k < len(boxes); k++ {
			if absDiff(boxes[k].y, boxes[k-1].y+boxes[k-1].h) > 0.5 {
				t.Fatalf("%s: gap/overlap between %d and %d: %+v", step, boxes[k-1].idx, boxes[k].idx, boxes)
			}
		}
		for _, b := range boxes {
			wantH := float32(36)
			if items[b.idx].header {
				wantH = 22
			} else if items[b.idx].tall {
				wantH = 54
			}
			if absDiff(b.h, wantH) > 0.5 {
				t.Fatalf("%s: row %d height=%v, want %v", step, b.idx, b.h, wantH)
			}
		}
	}

	checkCovered("initial")
	must(t, h.Scroll("root/list", 250))
	checkCovered("after scroll")

	// Flip a visible row's header identity (keeping the same key and total length):
	// rowHeights.remap must invalidate its cached measurement and re-measure.
	update(h, v, func() {
		items[6].header = true
		items[5].header = false
	})
	checkCovered("after header role swap")
	noErrors(t, h)
}

func TestListSectionHeadersLargeStableZeroAlloc(t *testing.T) {
	t.Setenv("AMBI_VERIFY_INCREMENTAL", "")
	t.Setenv("AMBI_VERIFY_NOTIFY", "")

	const total = 10000
	items := make([]sectionListRow, total)
	for i := range total {
		if i%50 == 0 {
			items[i] = sectionListRow{key: fmt.Sprintf("h%d", i), label: fmt.Sprintf("Group %d", i), header: true}
		} else {
			items[i] = sectionListRow{key: fmt.Sprintf("r%d", i), label: fmt.Sprintf("Row %d", i)}
		}
	}
	isHeader := func(i int) bool { return items[i].header }
	spec := &listSpec{n: total, isHeader: isHeader, itemCount: total - total/50}
	if got := testing.AllocsPerRun(100, func() {
		_ = spec.isHeaderRow(123)
		_ = spec.count()
		_ = spec.itemIndex(501)
		_ = spec.firstItem(0)
		_ = spec.lastItem(total - 1)
		_ = spec.nearestItem(total/2, 1)
	}); got != 0 {
		t.Fatalf("listSpec section header helpers allocated %v per run, want 0", got)
	}

	// Idle frames on a 10,000-row SectionHeaders list produce 0 frames and 0 allocations;
	// paint-state repaints allocate identically to a 100-row list (0 list rebuilds);
	// full list rebuilds add 0 allocations from scanning 10,000 rows in isHeader.
	measureHoverRepaints := func(n int) (allocs float64, renders, layouts int) {
		selected := 1
		v := newView(func(cx *Cx) Element {
			return Div().ID("root").Column().Child(
				Button("btn", "Hover"),
				List("list", Slice(items[:n], func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
					if r.header {
						return SectionHeader(r.label)
					}
					return Text(r.label)
				}).SectionHeaders(isHeader).
					Selected(selected).OnSelect(func(cx *Cx, i int) { selected = i }).
					RowHeight(28).Height(300),
			)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400, ManualClock: true})
		defer h.Close()

		must(t, h.Hover("root/btn"))
		h.Advance(time.Second) // finish button hover color transition
		noErrors(t, h)

		// Idle advance produces 0 allocations.
		var idleAllocs float64
		h.do(func() {
			idleAllocs = testing.AllocsPerRun(10, func() {
				if h.w.needsFrame {
					t.Fatal("idle window unexpectedly needs frame")
				}
			})
		})
		if idleAllocs != 0 {
			t.Fatalf("idle check (%d rows) made %v allocations, want 0", n, idleAllocs)
		}

		h.do(func() {
			r0, l0 := h.w.renders, h.w.layouts
			allocs = testing.AllocsPerRun(20, func() {
				h.w.markPaintState("root/btn")
				h.w.produceFrame(true)
			})
			renders = h.w.renders - r0
			layouts = h.w.layouts - l0
		})
		return allocs, renders, layouts
	}

	smallAllocs, smallRenders, smallLayouts := measureHoverRepaints(100)
	largeAllocs, largeRenders, largeLayouts := measureHoverRepaints(total)
	if smallRenders != 0 || smallLayouts != 0 || largeRenders != 0 || largeLayouts != 0 {
		t.Fatalf("paint-state frames rebuilt or laid out: small=(%d,%d) large=(%d,%d)",
			smallRenders, smallLayouts, largeRenders, largeLayouts)
	}
	if smallAllocs != largeAllocs {
		t.Fatalf("10k-row hover repaint allocs (%v) != 100-row (%v)", largeAllocs, smallAllocs)
	}

	// Full rebuild of a 10,000-row list with SectionHeaders (all ordinary rows in viewport)
	// must make the exact same number of allocations as without SectionHeaders.
	measureFullBuild := func(withHeaders bool) float64 {
		plainItems := make([]sectionListRow, total)
		for i := range total {
			plainItems[i] = sectionListRow{key: fmt.Sprintf("r%d", i), label: fmt.Sprintf("Row %d", i)}
		}
		var v View
		v = newView(func(cx *Cx) Element {
			l := List("list", Slice(plainItems, func(r sectionListRow) string { return r.key }), func(cx *Cx, r sectionListRow, i int) Element {
				return Text(r.label)
			}).RowHeight(28).Height(300)
			if withHeaders {
				l.SectionHeaders(func(i int) bool { return false })
			}
			return Div().ID("root").Column().Child(l)
		})
		h := NewHeadless(v, HeadlessOptions{Width: 400, Height: 400})
		defer h.Close()
		var allocs float64
		h.do(func() {
			// Warm up once before measuring.
			h.w.invalidate(v)
			h.w.produceFrame(true)
			allocs = testing.AllocsPerRun(10, func() {
				h.w.invalidate(v)
				h.w.produceFrame(true)
			})
		})
		return allocs
	}
	noHdrAllocs := measureFullBuild(false)
	withHdrAllocs := measureFullBuild(true)
	if withHdrAllocs > noHdrAllocs {
		t.Fatalf("10k-row full build with SectionHeaders allocated %v vs %v without", withHdrAllocs, noHdrAllocs)
	}
}
