package widgets_test

import (
	"image"
	"math"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

func listKey(s string) string                          { return s }
func listRow(_ *core.Cx, _ int, s string) core.Element { return core.Text(s).ID("cell-" + s) }

func listHost(t *testing.T, el core.Element, height float32) *dev.Headless {
	t.Helper()
	h := dev.NewHeadless(el, dev.WithSize(240, height), dev.WithVerifyIncremental(true), dev.WithManualClock())
	t.Cleanup(h.Close)
	t.Cleanup(func() {
		if err := h.VerifyIncremental(); err != nil {
			t.Errorf("incremental verification: %v", err)
		}
		if errs := h.Errors(); len(errs) > 0 {
			t.Errorf("headless errors: %v", errs)
		}
	})
	return h
}

func listNode(t *testing.T, h *dev.Headless) core.SemNode {
	t.Helper()
	n, ok := h.Find("list")
	if !ok {
		t.Fatal("list missing from semantic tree")
	}
	return n
}

func focusList(t *testing.T, h *dev.Headless) {
	t.Helper()
	id := listNode(t, h).NodeID()
	h.Focus(id)
	h.Settle()
	if h.FocusedNode() != id {
		t.Fatal("list root did not take focus")
	}
}

func listClick(t *testing.T, h *dev.Headless, s string, mods core.Modifiers) {
	t.Helper()
	info, err := dev.Inspect(h, "cell-"+s)
	if err != nil {
		t.Fatal(err)
	}
	ev := core.PointerEvent{Type: core.PointerMouse, PointerID: core.MousePointerID, Position: info.Bounds.Center(), Button: core.PointerButtonPrimary, Modifiers: mods}
	ev.Phase = core.PointerDown
	h.SendPointer(ev)
	ev.Phase = core.PointerUp
	h.SendPointer(ev)
	h.Settle()
}

func listPrimary(t *testing.T) core.Modifiers {
	t.Helper()
	key, err := core.ParseKeystroke("mod-a")
	if err != nil {
		t.Fatal(err)
	}
	return key.Modifiers
}

func listFocusPixel(img *image.RGBA, x, y int) bool {
	if !image.Pt(x, y).In(img.Bounds()) {
		return false
	}
	off := img.PixOffset(x, y)
	r, g, b, a := img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3]
	return a == 255 && r >= 250 && g <= 2 && b >= 165 && b <= 175
}

func listRequireRowFocusRing(t *testing.T, h *dev.Headless, rowIndex int) {
	t.Helper()
	row := listNode(t, h).Child(rowIndex)
	if row.Selected() {
		t.Fatalf("row %d unexpectedly has selection highlight", rowIndex)
	}
	if listNode(t, h).ActiveDescendantID() != row.ID() {
		t.Fatalf("active descendant=%q want row %q", listNode(t, h).ActiveDescendantID(), row.ID())
	}
	info, err := dev.Inspect(h, "list-row-"+strconv.Itoa(rowIndex))
	if err != nil {
		t.Fatal(err)
	}
	if info.Style.Background.A != 0 {
		t.Fatalf("row %d background=%+v, want no selection highlight", rowIndex, info.Style.Background)
	}
	img, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	bounds := image.Rect(int(info.Bounds.X), int(info.Bounds.Y), int(info.Bounds.X+info.Bounds.Width), int(info.Bounds.Y+info.Bounds.Height))
	midY := int(info.Bounds.Y + info.Bounds.Height/2)
	foundLeft := false
	for y := midY - 2; y <= midY+2; y++ {
		for x := bounds.Min.X; x < min(bounds.Min.X+5, bounds.Max.X); x++ {
			foundLeft = foundLeft || listFocusPixel(img, x, y)
		}
	}
	if !foundLeft {
		t.Fatalf("row %d has no visible left focus ring; bounds=%v", rowIndex, bounds)
	}
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			if listFocusPixel(img, x, y) && !image.Pt(x, y).In(bounds) {
				t.Fatalf("focus ring painted outside active row %d at (%d,%d); bounds=%v", rowIndex, x, y, bounds)
			}
		}
	}
}

type listMutatingSource struct {
	*core.List[string]
	beforePeekLen func()
}

func (s *listMutatingSource) PeekLen() int {
	if s.beforePeekLen != nil {
		mutate := s.beforePeekLen
		s.beforePeekLen = nil
		mutate()
	}
	return s.List.PeekLen()
}

func TestListSelectionAndSemantics(t *testing.T) {
	t.Parallel()
	items := []string{"header", "a", "b", "off", "c", "d"}
	var changes []widgets.Selection
	var activated []string
	el := widgets.List(items, listKey, listRow).ID("list").Label("Labels").RowHeight(30).Gap(2).Dividers(true).
		SectionHeaders(func(i int) bool { return i == 0 }).ItemDisabled(func(i int) bool { return i == 3 }).
		SelectionMode(widgets.SelectionModeMultiple).DefaultSelection(widgets.SelectionOf("b")).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { changes = append(changes, s) }).
		OnActivate(func(_ *core.Cx, _ int, item string) { activated = append(activated, item) }).Element()
	items[1] = "changed"
	h := listHost(t, el, 240)
	n := listNode(t, h)
	if count, ok := n.Count(); !ok || count != 5 || n.Role() != core.RoleList || !n.Multiselectable() || n.Label() != "Labels" || n.ActiveDescendantID() == "" {
		t.Fatalf("list count=%d, role=%q, multi=%v, label=%q, active=%q", count, n.Role(), n.Multiselectable(), n.Label(), n.ActiveDescendantID())
	}
	if _, ok := n.Child(0).Index(); ok || n.Child(0).Role() != core.RoleHeading {
		t.Fatal("header must be an unnumbered heading")
	}
	for i := 1; i < len(items); i++ {
		r := n.Child(i)
		if index, ok := r.Index(); !ok || index != i-1 || r.Role() != core.RoleRow || r.Selected() != (i == 2) || r.Disabled() != (i == 3) {
			t.Fatalf("row %d: index=%d role=%s selected=%v disabled=%v", i, index, r.Role(), r.Selected(), r.Disabled())
		}
		for _, action := range []string{"select", "deselect", "activate"} {
			if r.HasAction(action) != (i != 3) {
				t.Errorf("row %d actions=%v", i, slices.Collect(r.Actions()))
			}
		}
	}
	check := func(keys ...string) {
		t.Helper()
		if len(changes) == 0 || !changes[len(changes)-1].Equal(widgets.SelectionOf(keys...)) {
			t.Fatalf("changes=%v want %v", changes, keys)
		}
	}
	listClick(t, h, "header", 0)
	listClick(t, h, "off", 0)
	if len(changes) > 0 {
		t.Fatal("header or disabled row selected")
	}
	listClick(t, h, "a", 0)
	check("a")
	listClick(t, h, "c", listPrimary(t))
	check("a", "c")
	listClick(t, h, "a", core.ModifierShift)
	check("a", "b", "c")
	focusList(t, h)
	h.Press(core.KeyDown)
	check("b")
	h.Press(core.KeyDown, core.ModifierShift)
	check("b", "c")
	h.Press(core.KeySpace)
	check("b")
	h.Press("a", listPrimary(t))
	check("a", "b", "c", "d")
	h.Press(core.KeyEnter)
	for _, item := range []string{"header", "off", "d"} {
		if err := h.DoubleClick("cell-" + item); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(activated, []string{"c", "d"}) {
		t.Fatalf("activated=%v", activated)
	}
}

func TestListSourceRangeAndReorder(t *testing.T) {
	t.Parallel()
	source := core.NewList("a", "b", "c", "d", "e")
	var got widgets.Selection
	var active string
	el := widgets.ListFrom(source, listKey, listRow).ID("list").SelectionMode(widgets.SelectionModeMultiple).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { got = s }).
		OnActivate(func(_ *core.Cx, _ int, s string) { active = s }).Element()
	h := listHost(t, el, 300)
	focusList(t, h)
	h.Press(core.KeyDown)
	h.Press(core.KeyDown, core.ModifierShift)
	if !got.Equal(widgets.SelectionOf("b", "c")) {
		t.Fatalf("initial range=%v", got)
	}
	source.Replace([]string{"e", "c", "d", "b", "a"})
	h.Settle()
	h.Press(core.KeyEnter)
	if active != "c" {
		t.Fatalf("active after reorder=%q", active)
	}
	h.Press(core.KeyUp, core.ModifierShift)
	if !got.Equal(widgets.SelectionOf("e", "c", "d", "b")) {
		t.Fatal("anchor did not follow its key")
	}
	source.Splice(3, 1)
	h.Settle()
	h.Press(core.KeyDown, core.ModifierShift)
	if !got.Equal(widgets.SelectionOf("e", "c")) {
		t.Fatal("lost anchor must fall back to previous active row")
	}
	h.Press(core.KeyEnd, core.ModifierShift)
	if got.IsInverted() || got.Count(4) != 4 {
		t.Fatal("a full range must still be an explicit inclusion")
	}
	h.Press("a", listPrimary(t))
	if !got.IsAll() {
		t.Fatal("unfiltered select all must be inverted")
	}
	source.Splice(4, 0, "new")
	h.Settle()
	if !listNode(t, h).Child(4).Selected() {
		t.Fatal("new row missing from all selection")
	}
}

func TestListSourceClickResolvesKeyAfterMutation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		replacement []string
		want        widgets.Selection
	}{
		{name: "removed", replacement: []string{"a"}, want: widgets.SelectionNone()},
		{name: "reordered", replacement: []string{"b", "a"}, want: widgets.SelectionOf("b")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := core.NewList("a", "b")
			var got widgets.Selection
			el := widgets.ListFrom(source, listKey, func(_ *core.Cx, _ int, s string) core.Element {
				return core.Div(core.Text(s)).ID("cell-" + s).OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
					if s == "b" && ev.Phase == core.PointerUp {
						source.Replace(tc.replacement)
					}
					return false
				})
			}).ID("list").SelectionMode(widgets.SelectionModeMultiple).
				OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { got = s }).Element()
			h := listHost(t, el, 120)
			listClick(t, h, "b", 0)
			if !got.Equal(tc.want) {
				t.Fatalf("selection=%v want %v", got, tc.want)
			}
		})
	}
}

func TestListSourceSemanticActionsResolveKeyAfterMutation(t *testing.T) {
	t.Parallel()
	for _, action := range []string{"select", "select-multiple", "activate", "activate-callback"} {
		for _, tc := range []struct {
			name        string
			replacement []string
			removed     bool
		}{
			{name: "removed", replacement: []string{"a"}, removed: true},
			{name: "reordered", replacement: []string{"b", "a"}},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				source := &listMutatingSource{List: core.NewList("a", "b")}
				var got widgets.Selection
				var activated []string
				builder := widgets.ListFrom(source, listKey, listRow).ID("list").SelectionMode(widgets.SelectionModeSingle).
					OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { got = s })
				switch action {
				case "select-multiple":
					builder.SelectionMode(widgets.SelectionModeMultiple)
				case "activate-callback":
					builder.OnActivate(func(_ *core.Cx, i int, s string) { activated = append(activated, strconv.Itoa(i)+":"+s) })
				}
				h := listHost(t, builder.Element(), 120)
				row := listNode(t, h).Child(1).ID()
				source.beforePeekLen = func() { source.Replace(tc.replacement) }
				op := action
				switch action {
				case "select-multiple":
					op = "select"
				case "activate-callback":
					op = "activate"
				}
				if !h.PerformAction(row, op, "") {
					t.Fatalf("%s action was not dispatched", op)
				}
				h.Settle()
				switch action {
				case "activate-callback":
					want := []string{"0:b"}
					if tc.removed {
						want = nil
					}
					if !slices.Equal(activated, want) {
						t.Fatalf("activated=%v want %v", activated, want)
					}
				default:
					want := widgets.SelectionOf("b")
					if tc.removed {
						want = widgets.SelectionNone()
					}
					if !got.Equal(want) {
						t.Fatalf("selection=%v want %v", got, want)
					}
				}
			})
		}
	}
}

func TestListSourceContextMenuResolvesKeyAfterMutation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		replacement []string
		removed     bool
	}{
		{name: "removed", replacement: []string{"a"}, removed: true},
		{name: "reordered", replacement: []string{"b", "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			source := &listMutatingSource{List: core.NewList("a", "b")}
			var menus []string
			el := widgets.ListFrom(source, listKey, func(_ *core.Cx, _ int, s string) core.Element {
				return core.Div(core.Text(s)).ID("cell-" + s).Focusable(true)
			}).ID("list").OnItemContextMenu(func(_ *core.Cx, i int, s string, _ core.ContextMenuEvent) bool {
				menus = append(menus, strconv.Itoa(i)+":"+s)
				return true
			}).Element()
			h := listHost(t, el, 120)
			row := listNode(t, h).Child(1).ID()
			source.beforePeekLen = func() { source.Replace(tc.replacement) }
			handled := h.PerformAction(row, "context_menu", "")
			h.Settle()
			if handled == tc.removed {
				t.Fatalf("handled=%v removed=%v", handled, tc.removed)
			}
			want := []string{"0:b"}
			if tc.removed {
				want = nil
			}
			if !slices.Equal(menus, want) {
				t.Fatalf("menus=%v want %v", menus, want)
			}
			if !tc.removed {
				cell, err := dev.Inspect(h, "cell-a")
				if err != nil {
					t.Fatal(err)
				}
				h.Focus(cell.NodeID)
				h.Settle()
				h.Press(core.KeyMenu)
				h.Settle()
				want = append(want, "0:b")
				if !slices.Equal(menus, want) {
					t.Fatalf("keyboard row menu did not bubble to the list: %v", menus)
				}
			}
		})
	}
}

func TestListTypeahead(t *testing.T) {
	t.Parallel()
	var active string
	el := widgets.List([]string{"start", "bad header", "bad disabled", "blue", "b red", "b rose", "青"}, listKey, listRow).
		ID("list").SectionHeaders(func(i int) bool { return i == 1 }).ItemDisabled(func(i int) bool { return i == 2 }).
		Typeahead(listKey).OnActivate(func(_ *core.Cx, _ int, s string) { active = s }).Element()
	h := listHost(t, el, 360)
	focusList(t, h)
	check := func(want string) {
		t.Helper()
		h.Press(core.KeyEnter)
		if active != want {
			t.Fatalf("active=%q want %q", active, want)
		}
	}
	h.Press("b", core.ModifierAlt)
	h.Press(core.KeySpace)
	check("start")
	h.Press("b", core.ModifierShift)
	check("blue")
	h.Press("b")
	check("b red")
	h.Press(core.KeySpace)
	h.Advance(900 * time.Millisecond)
	h.Press("r")
	h.Advance(200 * time.Millisecond)
	h.Press("o")
	check("b rose")
	h.Advance(time.Second)
	h.SendKey(core.KeyEvent{Key: "q", Text: "青"})
	h.Settle()
	check("青")
	h.Press("z")
	check("青")
}

func TestListActiveDescendantFocusRing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		build func() *widgets.ListElement[string]
		run   func(*testing.T, *dev.Headless)
	}{
		{
			name: "selection none",
			build: func() *widgets.ListElement[string] {
				return widgets.List([]string{"a", "b", "c"}, listKey, listRow).Typeahead(listKey)
			},
			run: func(t *testing.T, h *dev.Headless) {
				t.Helper()
				listRequireRowFocusRing(t, h, 0)
				h.Press(core.KeyDown)
			},
		},
		{
			name: "canceled selection",
			build: func() *widgets.ListElement[string] {
				return widgets.List([]string{"a", "b", "c"}, listKey, listRow).
					SelectionMode(widgets.SelectionModeMultiple).DefaultSelection(widgets.SelectionOf("a"))
			},
			run: func(t *testing.T, h *dev.Headless) {
				t.Helper()
				h.Press(core.KeySpace, listPrimary(t))
				listRequireRowFocusRing(t, h, 0)
				h.Press(core.KeyDown)
				h.Press(core.KeySpace, listPrimary(t))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := *core.LightTheme()
			th.Focus = core.RGB(0xff00aa)
			el := tc.build().ID("list").RowHeight(24).Element()
			h := listHost(t, core.WithTheme(&th, el), 96)
			focusList(t, h)
			tc.run(t, h)
			listRequireRowFocusRing(t, h, 1)
		})
	}
}

func TestListSemanticActions(t *testing.T) {
	t.Parallel()
	for _, mode := range []widgets.SelectionMode{widgets.SelectionModeSingle, widgets.SelectionModeMultiple} {
		var got widgets.Selection
		var activated string
		el := widgets.List([]string{"a", "b", "c"}, listKey, listRow).ID("list").SelectionMode(mode).
			DefaultSelection(widgets.SelectionOf("b", "a")).
			OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { got = s }).
			OnActivate(func(_ *core.Cx, _ int, s string) { activated = s }).Element()
		h := listHost(t, el, 180)
		n := listNode(t, h)
		multi := mode == widgets.SelectionModeMultiple
		if !n.Child(0).Selected() || n.Child(1).Selected() != multi {
			t.Fatal("initial selection not normalized")
		}
		target := n.Child(2).ID()
		if !h.PerformAction(target, "select", "") {
			t.Fatal("semantic select unavailable")
		}
		h.Settle()
		if multi {
			if !got.Equal(widgets.SelectionOf("a", "b", "c")) || !h.PerformAction(n.Child(0).ID(), "deselect", "") {
				t.Fatal("multi select or deselect failed")
			}
			h.Settle()
			if !got.Equal(widgets.SelectionOf("b", "c")) {
				t.Fatal("deselect lost other selections")
			}
		} else if !got.Equal(widgets.SelectionOf("c")) || h.PerformAction(target, "deselect", "") {
			t.Fatal("single select must replace and disallow deselect")
		}
		if !h.PerformAction(target, "activate", "") || activated != "c" {
			t.Fatal("semantic activation failed")
		}
	}
}

func TestListDisabledRowPreservesControlledSelection(t *testing.T) {
	t.Parallel()
	changes := 0
	h := listHost(t, widgets.List([]string{"a", "b", "c"}, listKey, listRow).ID("list").
		SelectionMode(widgets.SelectionModeMultiple).Selection(widgets.SelectionOf("b")).
		ItemDisabled(func(i int) bool { return i == 1 }).
		OnSelectionChange(func(*core.Cx, widgets.Selection) { changes++ }).Element(), 180)
	row := listNode(t, h).Child(1)
	if !row.Selected() || !row.Disabled() {
		t.Fatalf("disabled controlled row selected=%v disabled=%v", row.Selected(), row.Disabled())
	}
	for _, action := range []string{"select", "deselect", "activate"} {
		if row.HasAction(action) {
			t.Errorf("disabled row unexpectedly has %q action", action)
		}
	}
	info, err := dev.Inspect(h, "list-row-1")
	if err != nil {
		t.Fatal(err)
	}
	if want := core.ColorSelection.Resolve(core.LightTheme()); info.Style.Background != want {
		t.Fatalf("disabled selected row background=%+v want %+v", info.Style.Background, want)
	}
	listClick(t, h, "b", 0)
	if changes != 0 {
		t.Fatalf("disabled row proposed %d selection changes", changes)
	}
}

func TestListCanceledPointerThenSemanticActivateIgnoresModifiers(t *testing.T) {
	t.Parallel()
	var got widgets.Selection
	h := listHost(t, core.Div(widgets.List([]string{"a", "b"}, listKey, listRow).ID("list").
		SelectionMode(widgets.SelectionModeMultiple).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { got = s }).Element()).
		OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool { return ev.Phase == core.PointerUp }).
		Style(core.NewStyle().Width(240).Height(120).Build()), 120)
	info, err := dev.Inspect(h, "cell-a")
	if err != nil {
		t.Fatal(err)
	}
	ev := core.PointerEvent{
		Type: core.PointerMouse, PointerID: core.MousePointerID, Position: info.Bounds.Center(),
		Button: core.PointerButtonPrimary, Modifiers: core.ModifierShift,
	}
	ev.Phase = core.PointerDown
	h.SendPointer(ev)
	ev.Phase = core.PointerUp
	h.SendPointer(ev)
	h.Settle()
	if !got.IsEmpty() {
		t.Fatalf("canceled click changed selection to %v", got)
	}
	rowB := listNode(t, h).Child(1).ID()
	if !h.PerformAction(rowB, "activate", "") {
		t.Fatal("semantic activate unavailable")
	}
	h.Settle()
	if !got.Equal(widgets.SelectionOf("b")) {
		t.Fatalf("semantic activate after canceled click selected %v, want only b", got)
	}

	ev.Phase = core.PointerDown
	ev.Button = core.PointerButtonPrimary
	ev.Position = info.Bounds.Center()
	h.SendPointer(ev)
	ev.Phase = core.PointerCancel
	h.SendPointer(ev)
	h.Settle()
	if !got.Equal(widgets.SelectionOf("b")) {
		t.Fatalf("explicit pointer cancel changed selection to %v", got)
	}
}

func TestListControlledAndMenus(t *testing.T) {
	t.Parallel()
	selected := core.NewState(widgets.SelectionOf("b"))
	disabled := core.NewState(false)
	var proposed []widgets.Selection
	var menus []string
	activations := 0
	h := listHost(t, core.Func(func(cx *core.Cx) core.Element {
		return widgets.List([]string{"a", "b", "c"}, listKey, listRow).ID("list").SelectionMode(widgets.SelectionModeSingle).
			DefaultSelection(widgets.SelectionOf("c")).Selection(selected.Get(cx)).Disabled(disabled.Get(cx)).
			OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { proposed = append(proposed, s) }).
			OnActivate(func(*core.Cx, int, string) { activations++ }).
			OnItemContextMenu(func(_ *core.Cx, _ int, s string, ev core.ContextMenuEvent) bool {
				menus = append(menus, s)
				return ev.Source == core.ContextMenuKeyboard
			}).OnContextMenu(func(*core.Cx, core.ContextMenuEvent) bool { menus = append(menus, "container"); return true }).Element()
	}), 180)
	focusList(t, h)
	if err := h.RightClick("cell-c"); err != nil {
		t.Fatal(err)
	}
	h.Press(core.KeyF10, core.ModifierShift)
	h.Press(core.KeyMenu)
	if !slices.Equal(menus, []string{"c", "container", "b", "b"}) || len(proposed) != 0 {
		t.Fatalf("menu order=%v changes=%v", menus, proposed)
	}
	listClick(t, h, "a", 0)
	if len(proposed) != 1 || !proposed[0].Equal(widgets.SelectionOf("a")) || !listNode(t, h).Child(1).Selected() {
		t.Fatal("selection changed before owner accepted")
	}
	selected.Set(proposed[0])
	h.Settle()
	if !listNode(t, h).Child(0).Selected() {
		t.Fatal("accepted selection not reflected")
	}
	h.Advance(time.Second)
	listClick(t, h, "a", 0)
	disabled.Set(true)
	h.Settle()
	if !listNode(t, h).Disabled() {
		t.Fatal("list not disabled")
	}
	if err := h.DoubleClick("cell-b"); err != nil {
		t.Fatal(err)
	}
	h.Press(core.KeyDown)
	h.Press(core.KeyEnter)
	if len(proposed) != 1 || activations != 0 {
		t.Fatalf("disabled input: %d props, %d acts", len(proposed), activations)
	}
}

func TestListVirtualNavigation(t *testing.T) {
	t.Parallel()
	items := make([]string, 10000)
	for i := range items {
		items[i] = strconv.Itoa(i)
	}
	ctrl := core.NewScrollController()
	ref := core.NewRef()
	var changes []widgets.Selection
	var activated, scrolls int
	block := true
	el := widgets.List(items, listKey, listRow).ID("list").Ref(ref).RowHeight(18).Gap(2).Overscan(1).
		Controller(ctrl).ScrollbarVisibility(core.ScrollbarVisibilityHidden).ScrollChain(core.ScrollChainContain).
		StickToBottom(false).OnScroll(func(*core.Cx, core.ScrollInfo) { scrolls++ }).
		SelectionMode(widgets.SelectionModeMultiple).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { changes = append(changes, s) }).
		OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool { return block && ev.Key == core.KeyDown }).
		OnActivate(func(*core.Cx, int, string) { activated++ }).Element()
	h := listHost(t, el, 100)
	n := listNode(t, h)
	if ctrl.NodeID() != ref.NodeID() || ctrl.NodeID() != n.NodeID() || ctrl.Info().ContentSize.Height != 200000 || n.ChildCount() > 8 {
		t.Fatalf("unexpected virtual host: %+v children=%d", ctrl.Info(), n.ChildCount())
	}
	focusList(t, h)
	h.Press(core.KeyDown)
	for _, key := range []core.KeyName{core.KeyHome, core.KeyEnd, core.KeyEnter, core.KeySpace, "a"} {
		ev := core.KeyEvent{Key: key, Repeat: true}
		if key == "a" {
			ev.Modifiers = listPrimary(t)
		}
		h.SendKey(ev)
		h.Settle()
	}
	if len(changes) != 0 || activated != 0 {
		t.Fatal("consumed or repeated discrete key dispatched")
	}
	block = false
	step := func(key core.KeyName, repeat bool, want string) {
		t.Helper()
		h.SendKey(core.KeyEvent{Key: key, Repeat: repeat})
		h.Settle()
		if len(changes) == 0 || !changes[len(changes)-1].Equal(widgets.SelectionOf(want)) {
			t.Fatalf("key %s want %s, changes=%v", key, want, changes)
		}
	}
	step(core.KeyDown, true, "1")
	step(core.KeyPageDown, true, "6")
	step(core.KeyPageUp, true, "1")
	step(core.KeyEnd, false, "9999")
	if !ctrl.Info().AtBottom() || scrolls == 0 || listNode(t, h).ActiveDescendantID() == "" {
		t.Fatalf("end did not scroll into view: %+v", ctrl.Info())
	}
	step(core.KeyUp, true, "9998")
	step(core.KeyHome, false, "0")
	if !ctrl.Info().AtTop() {
		t.Fatal("home did not scroll to top")
	}
	if listPrimary(t) != core.ModifierCommand {
		count := len(changes)
		before := listNode(t, h).ActiveDescendantID()
		h.Press(core.KeyDown, core.ModifierControl)
		if len(changes) != count || listNode(t, h).ActiveDescendantID() == before {
			t.Fatal("Ctrl+Down must move only focus")
		}
	}
}

func TestListSourceExtentAndEmpty(t *testing.T) {
	t.Parallel()
	source := core.NewList[string]()
	ctrl := core.NewScrollController()
	ref := core.NewRef()
	height := float32(24)
	el := widgets.ListFrom(source, listKey, listRow).ID("list").Ref(ref).Controller(ctrl).
		RowHeight(10).RowHeightAt(func(i int) float32 {
		if i == 0 {
			return height
		}
		return 20
	}).Gap(3).DataVersion(0).
		Empty(core.Text("No items").ID("empty")).Focusable(true).Role(core.RoleGroup).
		Private().Paint(core.PaintBindings{}).Style(core.NewStyle().Height(80).Build()).Key("k").GlobalKey(core.NewGlobalKey()).Element()
	h := listHost(t, el, 180)
	focusList(t, h)
	n := listNode(t, h)
	if _, ok := h.Find("empty"); !ok || n.NodeID() != ref.NodeID() || !n.Private() || n.Role() != core.RoleGroup || ctrl.Attached() {
		t.Fatal("empty identity or content lost")
	}
	source.Replace([]string{"a", "b", "c", "d", "e"})
	h.Settle()
	if ctrl.Info().ContentSize.Height != 119 || ctrl.NodeID() != ref.NodeID() || !listNode(t, h).Private() {
		t.Fatalf("wrong initial extent or host: %+v", ctrl.Info())
	}
	height = 36
	source.Set(0, "z")
	h.Settle()
	if _, err := dev.Inspect(h, "cell-z"); err != nil || ctrl.Info().ContentSize.Height != 131 {
		t.Fatalf("content set failed to refresh extent: %+v", ctrl.Info())
	}
	focusList(t, h)
	h.Press(core.KeyDown)
	if ctrl.Offset().Y <= 0 {
		t.Fatal("static focusable list swallowed native scrolling")
	}
	source.Replace(nil)
	h.Settle()
	if _, ok := h.Find("empty"); !ok || ctrl.Attached() {
		t.Fatal("empty slot not restored")
	}
}

func TestListStaticAndFocus(t *testing.T) {
	t.Parallel()
	ctrl := core.NewScrollController()
	el := widgets.List([]string{"a", "b"}, listKey, listRow).ID("list").ScopeID("scope").Controller(ctrl).
		SelectionMode(99).RowHeight(float32(math.NaN())).Gap(float32(math.Inf(1))).Element()
	h := listHost(t, el, 150)
	n, ok := h.Find("scope/list")
	if !ok || n.Child(0).Role() != core.RoleListItem || n.HasAction("focus") || ctrl.Info().ContentSize.Height <= 0 {
		t.Fatal("static role, default height or focus mismatch")
	}
}

func TestListNilBuilder(t *testing.T) {
	t.Parallel()
	var e *widgets.ListElement[string]
	if e.RowHeight(1).RowHeightAt(nil).DataVersion(1).Overscan(1).StickToBottom(true).
		Controller(nil).ScrollbarVisibility(core.ScrollbarVisibilityHidden).ScrollChain(core.ScrollChainContain).
		OnScroll(nil).SelectionMode(widgets.SelectionModeSingle).Selection(widgets.SelectionAll()).
		DefaultSelection(widgets.SelectionNone()).OnSelectionChange(nil).SectionHeaders(nil).ItemDisabled(nil).
		Dividers(true).Gap(1).Empty(nil).Focusable(true).Typeahead(nil).OnActivate(nil).OnKeyDown(nil).
		OnContextMenu(nil).OnItemContextMenu(nil).Role(core.RoleList).Label("").Disabled(true).
		Style().Paint(core.PaintBindings{}).Ref(nil).Private().ID("").ScopeID("").Key("").GlobalKey(core.GlobalKey{}).Element() != nil {
		t.Fatal("nil builder must stay nil")
	}
}

func TestListFocusAndPinnedChild(t *testing.T) {
	t.Parallel()
	child := core.NewRef()
	presses, activations, changes := 0, 0, 0
	items := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	el := widgets.List(items, listKey, func(_ *core.Cx, i int, s string) core.Element {
		switch i {
		case 0:
			return core.Div(core.Text(s)).Ref(child).Focusable(true).OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool { return ev.Key == core.KeyDown })
		case 1:
			return widgets.Button(s).ID("button").OnClick(func(*core.Cx) { presses++ }).Element()
		default:
			return core.Text(s)
		}
	}).ID("list").RowHeight(30).SelectionMode(widgets.SelectionModeSingle).Typeahead(listKey).
		OnActivate(func(*core.Cx, int, string) { activations++ }).
		OnSelectionChange(func(*core.Cx, widgets.Selection) { changes++ }).Element()
	h := listHost(t, el, 90)
	button, err := dev.Inspect(h, "button")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(button.NodeID)
	h.Settle()
	h.Press(core.KeyEnter)
	if presses != 1 {
		t.Fatal("button did not receive enter")
	}
	id := child.NodeID()
	h.Focus(id)
	h.Settle()
	for _, key := range []core.KeyName{core.KeyDown, core.KeyEnter, core.KeySpace, "b"} {
		h.Press(key)
	}
	if activations != 0 || changes != 0 || h.FocusedNode() != id {
		t.Fatal("list intercepted child input")
	}
	h.Press(core.KeyEnd)
	if changes != 0 || h.FocusedNode() != id || child.NodeID() != id || listNode(t, h).ActiveDescendantID() == "" {
		t.Fatal("focused child not pinned or unconsumed End failed to scroll")
	}
}

func TestListUnfocusedRootDoesNotNavigate(t *testing.T) {
	t.Parallel()
	changes, bubbled := 0, 0
	el := core.OnKeyDown(func(_ *core.Cx, _ core.KeyEvent) bool {
		bubbled++
		return true
	}, widgets.List([]string{"a", "b", "c"}, listKey, listRow).ID("list").
		SelectionMode(widgets.SelectionModeMultiple).DefaultSelection(widgets.SelectionOf("a")).Typeahead(listKey).
		OnSelectionChange(func(*core.Cx, widgets.Selection) { changes++ }).Element())
	h := listHost(t, el, 120)
	if h.FocusedNode() != 0 {
		t.Fatal("test requires an unfocused root")
	}
	before := listNode(t, h).ActiveDescendantID()
	for _, key := range []core.KeyName{core.KeyDown, core.KeyEnd, "b"} {
		h.Press(key)
		if h.FocusedNode() != 0 || changes != 0 || listNode(t, h).ActiveDescendantID() != before ||
			!listNode(t, h).Child(0).Selected() || listNode(t, h).Child(1).Selected() {
			t.Fatalf("unfocused %q changed list state: focus=%d changes=%d active=%q", key, h.FocusedNode(), changes, listNode(t, h).ActiveDescendantID())
		}
	}
	if bubbled != 3 {
		t.Fatalf("unfocused keys consumed by list: bubbled=%d want 3", bubbled)
	}
}

func TestListFocusedChildDoesNotNavigate(t *testing.T) {
	t.Parallel()
	changes, bubbled := 0, 0
	el := core.OnKeyDown(func(_ *core.Cx, _ core.KeyEvent) bool {
		bubbled++
		return true
	}, widgets.List([]string{"a", "b", "c"}, listKey, func(_ *core.Cx, i int, s string) core.Element {
		if i == 0 {
			return core.Div(core.Text(s)).ID("focused-list-child").Focusable(true)
		}
		return core.Text(s)
	}).ID("list").SelectionMode(widgets.SelectionModeSingle).Typeahead(listKey).
		OnSelectionChange(func(*core.Cx, widgets.Selection) { changes++ }).Element())
	h := listHost(t, el, 120)
	child, err := dev.Inspect(h, "focused-list-child")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(child.NodeID)
	h.Settle()
	before := listNode(t, h).ActiveDescendantID()
	h.Press(core.KeyDown)
	if h.FocusedNode() != child.NodeID || changes != 0 || listNode(t, h).ActiveDescendantID() != before {
		t.Fatalf("child KeyDown hijacked: focus=%d changes=%d active=%q want %q", h.FocusedNode(), changes, listNode(t, h).ActiveDescendantID(), before)
	}
	if bubbled != 1 {
		t.Fatalf("child KeyDown consumed by list: bubbled=%d want 1", bubbled)
	}
}

func TestListSelectAllHonorsFocusedChild(t *testing.T) {
	t.Parallel()
	source := core.NewList("a", "b")
	var got widgets.Selection
	changes, bubbled := 0, 0
	el := core.Div(widgets.ListFrom(source, listKey, func(_ *core.Cx, i int, s string) core.Element {
		if i == 0 {
			return core.Div(core.Text(s)).ID("select-all-child").Focusable(true)
		}
		return core.Text(s)
	}).ID("list").SelectionMode(widgets.SelectionModeMultiple).
		Empty(core.Div(core.Text("empty")).ID("empty-select-all-child").Focusable(true)).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { changes++; got = s }).Element()).
		OnKeyDown(func(_ *core.Cx, _ core.KeyEvent) bool { bubbled++; return false }).
		Style(core.NewStyle().Width(240).Height(120).Build())
	h := listHost(t, el, 120)
	child, err := dev.Inspect(h, "select-all-child")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(child.NodeID)
	h.Settle()
	h.Press("a", listPrimary(t))
	if changes != 0 || bubbled != 1 || h.FocusedNode() != child.NodeID {
		t.Fatalf("child select-all: changes=%d bubbled=%d focus=%d want %d", changes, bubbled, h.FocusedNode(), child.NodeID)
	}
	focusList(t, h)
	h.Press("a", listPrimary(t))
	if changes != 1 || !got.Equal(widgets.SelectionAll()) || bubbled != 1 {
		t.Fatalf("root select-all: changes=%d selection=%v bubbled=%d", changes, got, bubbled)
	}
	if err := h.Click("select-all-child"); err != nil {
		t.Fatal(err)
	}
	h.Settle()
	if changes != 2 || !got.Equal(widgets.SelectionOf("a")) {
		t.Fatalf("reset selection: changes=%d selection=%v", changes, got)
	}
	source.Replace(nil)
	h.Settle()
	emptyChild, err := dev.Inspect(h, "empty-select-all-child")
	if err != nil {
		t.Fatal(err)
	}
	h.Focus(emptyChild.NodeID)
	h.Settle()
	h.Press("a", listPrimary(t))
	if changes != 2 || bubbled != 2 || h.FocusedNode() != emptyChild.NodeID {
		t.Fatalf("empty child select-all: changes=%d bubbled=%d focus=%d", changes, bubbled, h.FocusedNode())
	}
	focusList(t, h)
	h.Press("a", listPrimary(t))
	if changes != 3 || !got.Equal(widgets.SelectionAll()) || bubbled != 2 {
		t.Fatalf("empty root select-all: changes=%d selection=%v bubbled=%d", changes, got, bubbled)
	}
	source.Replace([]string{"a"})
	h.Settle()
	if !listNode(t, h).Child(0).Selected() {
		t.Fatal("new item was not selected by the empty-state select-all")
	}
}

func TestListBoundaries(t *testing.T) {
	t.Parallel()
	items := []string{"head", "a", "b", "off"}
	var got widgets.Selection
	h := listHost(t, widgets.List(items, listKey, listRow).ID("list").RowHeight(25).
		SectionHeaders(func(i int) bool { return i == 0 }).ItemDisabled(func(i int) bool { return i == 3 }).
		SelectionMode(widgets.SelectionModeMultiple).DefaultSelection(widgets.SelectionOf("gone")).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { got = s }).Element(), 150)
	focusList(t, h)
	h.Press(core.KeyUp)
	h.Press(core.KeyPageDown, core.ModifierShift)
	if !got.Equal(widgets.SelectionOf("a", "b")) {
		t.Fatal("missing active key must fall back to the first selectable row")
	}
	h.Press(core.KeyDown)
	h.Press(core.KeyPageUp)
	if !got.Equal(widgets.SelectionOf("a")) {
		t.Fatal("page up did not clamp to first selectable row")
	}
	empty := listHost(t, widgets.List(items, listKey, listRow).ID("list").SelectionMode(widgets.SelectionModeSingle).
		DefaultSelection(widgets.SelectionAll()).ItemDisabled(func(int) bool { return true }).
		OnSelectionChange(func(*core.Cx, widgets.Selection) { t.Fatal("selected disabled item") }).Element(), 160)
	focusList(t, empty)
	empty.Press(core.KeyDown)
	empty.Press(core.KeySpace)
	if listNode(t, empty).ActiveDescendantID() != "" {
		t.Fatal("disabled rows should not become active")
	}
}

func TestListDuplicateKeys(t *testing.T) {
	t.Parallel()
	var active int
	el := widgets.List([]string{"a", "b", "c"}, func(string) string { return "same" }, listRow).
		ID("list").OnActivate(func(_ *core.Cx, i int, _ string) { active = i }).Element()
	// VirtualScroll reports duplicate keys and assigns temporary row identities.
	h := dev.NewHeadless(el, dev.WithVerifyIncremental(true), dev.WithSize(200, 160))
	defer h.Close()
	focusList(t, h)
	h.Press(core.KeyDown)
	h.Press(core.KeyEnter)
	n := listNode(t, h)
	if active != 1 || n.Child(1).Role() != core.RoleRow || n.ActiveDescendantID() != n.Child(1).ID() {
		t.Fatal("duplicate key lost active index")
	}
	if err := h.VerifyIncremental(); err != nil {
		t.Fatal(err)
	}
}

func TestListDefaultAndUnmount(t *testing.T) {
	t.Parallel()
	show := core.NewState(true)
	initial := core.NewState(widgets.SelectionOf("a"))
	h := listHost(t, core.Func(func(cx *core.Cx) core.Element {
		if !show.Get(cx) {
			return core.Text("done")
		}
		return widgets.List([]string{"a", "b"}, listKey, listRow).ID("list").
			SelectionMode(widgets.SelectionModeSingle).DefaultSelection(initial.Get(cx)).
			Typeahead(listKey).Focusable(false).Element()
	}), 120)
	initial.Set(widgets.SelectionOf("b"))
	h.Settle()
	if n := listNode(t, h); !n.Child(0).Selected() || n.HasAction("focus") {
		t.Fatal("default was reapplied or focus override ignored")
	}
	listClick(t, h, "b", 0)
	if !listNode(t, h).Child(1).Selected() {
		t.Fatal("pointer selection requires no keyboard focus")
	}
	show.Set(false)
	h.Settle()
}

func TestListTypeaheadUnmount(t *testing.T) {
	t.Parallel()
	show := core.NewState(true)
	h := listHost(t, core.Func(func(cx *core.Cx) core.Element {
		if !show.Get(cx) {
			return core.Text("done")
		}
		return widgets.List([]string{"a", "b"}, listKey, listRow).ID("list").Typeahead(listKey).Element()
	}), 120)
	focusList(t, h)
	h.SendKey(core.KeyEvent{Key: "a", Text: "ab"})
	h.Settle()
	h.Press("b")
	if n := listNode(t, h); n.ActiveDescendantID() != n.Child(1).ID() {
		t.Fatal("multi-character input should not start a prefix")
	}
	show.Set(false)
	h.Settle()
	h.Advance(time.Second)
}

func TestListSelectAllSkipsKeyScan(t *testing.T) {
	t.Parallel()
	items := make([]string, 2000)
	for i := range items {
		items[i] = strconv.Itoa(i)
	}
	reads := 0
	var got widgets.Selection
	atChange := -1
	el := widgets.List(items, func(s string) string { reads++; return s }, listRow).
		ID("list").SelectionMode(widgets.SelectionModeMultiple).
		DefaultSelection(widgets.SelectionOf("missing")).
		OnSelectionChange(func(_ *core.Cx, s widgets.Selection) { atChange = reads; got = s }).Element()
	h := listHost(t, el, 90)
	focusList(t, h)
	reads = 0
	h.Press("a", listPrimary(t))
	if !got.IsAll() || atChange != 0 {
		t.Fatalf("select all read %d keys before notification", atChange)
	}
}
