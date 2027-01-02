package widgets_test

import (
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
	"github.com/linuxsong/ambi/widgets"
)

type treeItem struct {
	key        string
	label      string
	children   []*treeItem
	forceGroup bool
}

func itemNode(key string, children ...*treeItem) *treeItem {
	return &treeItem{key: key, label: key, children: children}
}

func itemLabeled(key, label string, children ...*treeItem) *treeItem {
	return &treeItem{key: key, label: label, children: children}
}

type countingTreeModel struct {
	roots         []*treeItem
	rootsCalls    int
	childrenCalls int
	childrenByKey map[string]int
}

func newCountingModel(roots ...*treeItem) *countingTreeModel {
	return &countingTreeModel{
		roots:         roots,
		childrenByKey: make(map[string]int),
	}
}

func (m *countingTreeModel) Roots() []*treeItem {
	m.rootsCalls++
	return m.roots
}

func (m *countingTreeModel) Children(item *treeItem) []*treeItem {
	m.childrenCalls++
	if m.childrenByKey != nil {
		m.childrenByKey[item.key]++
	}
	return item.children
}

func (m *countingTreeModel) HasChildren(item *treeItem) bool {
	return item.forceGroup || len(item.children) > 0
}

func (m *countingTreeModel) Key(item *treeItem) string {
	return item.key
}

func treeRowText(_ *core.Cx, item *treeItem) core.Element {
	return core.Text(item.label).ID("cell-" + item.key)
}

type treeHostConfig struct {
	headlessOpts []dev.HeadlessOption
	allowErrors  bool
}

type treeHostOption func(*treeHostConfig)

func withHeadlessOpt(opt dev.HeadlessOption) treeHostOption {
	return func(c *treeHostConfig) {
		c.headlessOpts = append(c.headlessOpts, opt)
	}
}

func allowHeadlessErrors() treeHostOption {
	return func(c *treeHostConfig) {
		c.allowErrors = true
	}
}

// treeHost is the single headless harness wrapper for tree tests. It inherits
// AMBI_VERIFY_INCREMENTAL without hardcoding WithVerifyIncremental(true).
func treeHost(t *testing.T, el core.Element, height float32, opts ...treeHostOption) *dev.Headless {
	t.Helper()
	var cfg treeHostConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	allOpts := make([]dev.HeadlessOption, 0, len(cfg.headlessOpts)+2)
	allOpts = append(allOpts, dev.WithSize(240, height), dev.WithManualClock())
	allOpts = append(allOpts, cfg.headlessOpts...)
	h := dev.NewHeadless(el, allOpts...)
	t.Cleanup(h.Close)
	t.Cleanup(func() {
		if err := h.VerifyIncremental(); err != nil {
			t.Errorf("incremental verification: %v", err)
		}
		if !cfg.allowErrors {
			if errs := h.Errors(); len(errs) > 0 {
				t.Errorf("headless errors: %v", errs)
			}
		}
	})
	return h
}

func treeRootNode(t *testing.T, h *dev.Headless) core.SemNode {
	t.Helper()
	n, ok := h.Find("tree")
	if !ok {
		t.Fatal("tree missing from semantic tree")
	}
	return n
}

func focusTree(t *testing.T, h *dev.Headless) {
	t.Helper()
	id := treeRootNode(t, h).NodeID()
	h.Focus(id)
	h.Settle()
	if h.FocusedNode() != id {
		t.Fatal("tree root did not take focus")
	}
}

func treeClickID(t *testing.T, h *dev.Headless, id string, mods core.Modifiers) {
	t.Helper()
	info, err := dev.Inspect(h, id)
	if err != nil {
		t.Fatalf("inspect %q: %v", id, err)
	}
	ev := core.PointerEvent{
		Type:      core.PointerMouse,
		PointerID: core.MousePointerID,
		Position:  info.Bounds.Center(),
		Button:    core.PointerButtonPrimary,
		Modifiers: mods,
	}
	ev.Phase = core.PointerDown
	h.SendPointer(ev)
	ev.Phase = core.PointerUp
	h.SendPointer(ev)
	h.Settle()
}

func treePrimaryMod(t *testing.T) core.Modifiers {
	t.Helper()
	stroke, err := core.ParseKeystroke("mod-a")
	if err != nil {
		t.Fatal(err)
	}
	return stroke.Modifiers
}

func treeRowSemID(rawKey string) string {
	esc := func(s string) string {
		s = strings.ReplaceAll(s, "%", "%25")
		s = strings.ReplaceAll(s, "/", "%2F")
		return s
	}
	return "%k" + esc(rawKey) + "/" + esc("tree-row-"+rawKey)
}

func treeFocusPixel(img *image.RGBA, x, y int) bool {
	if !image.Pt(x, y).In(img.Bounds()) {
		return false
	}
	off := img.PixOffset(x, y)
	r, g, b, a := img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3]
	return a == 255 && r >= 250 && g <= 2 && b >= 165 && b <= 175
}

func treeRequireRowFocusRing(t *testing.T, h *dev.Headless, rawKey string) {
	t.Helper()
	semID := treeRowSemID(rawKey)
	row, ok := h.Find(semID)
	if !ok {
		t.Fatalf("row %q missing from semantic tree", semID)
	}
	if treeRootNode(t, h).ActiveDescendantID() != row.ID() {
		t.Fatalf("active descendant=%q want %q", treeRootNode(t, h).ActiveDescendantID(), row.ID())
	}
	info, err := dev.Inspect(h, "tree-row-"+rawKey)
	if err != nil {
		t.Fatal(err)
	}
	img, err := h.Screenshot()
	if err != nil {
		t.Fatal(err)
	}
	bounds := image.Rect(
		int(info.Bounds.X),
		int(info.Bounds.Y),
		int(info.Bounds.X+info.Bounds.Width),
		int(info.Bounds.Y+info.Bounds.Height),
	)
	midY := int(info.Bounds.Y + info.Bounds.Height/2)
	foundLeft := false
	for y := midY - 2; y <= midY+2; y++ {
		for x := bounds.Min.X; x < min(bounds.Min.X+5, bounds.Max.X); x++ {
			foundLeft = foundLeft || treeFocusPixel(img, x, y)
		}
	}
	if !foundLeft {
		t.Fatalf("row %q has no visible left focus ring; bounds=%v", rawKey, bounds)
	}
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if treeFocusPixel(img, x, y) && !image.Pt(x, y).In(bounds) {
				t.Fatalf("focus ring painted outside active row %q at (%d,%d); bounds=%v", rawKey, x, y, bounds)
			}
		}
	}
}

func TestTreeExpansionAndLazyChildren(t *testing.T) {
	t.Parallel()

	t.Run("lazy_children_not_called_when_collapsed", func(t *testing.T) {
		t.Parallel()
		// Verify exact single initial flatten without incremental-oracle replay.
		mExact := newCountingModel(
			itemNode("a", itemNode("a1"), itemNode("a2")),
			itemNode("b", itemNode("b1")),
		)
		hExact := treeHost(t, widgets.Tree(mExact, treeRowText).ID("tree").RowHeight(28).Element(),
			200, withHeadlessOpt(dev.WithVerifyIncremental(false)))
		if c := hExact.Counters(); c.Renders != 1 {
			t.Fatalf("first frame renders=%d want 1", c.Renders)
		}
		if mExact.rootsCalls != 1 || mExact.childrenCalls != 0 {
			t.Fatalf("initial flatten calls: roots=%d children=%d want (1,0)", mExact.rootsCalls, mExact.childrenCalls)
		}
		// First frame must already be settled without calling Settle.
		if err := hExact.VerifyIncremental(); err != nil {
			t.Fatalf("first frame unsettled: %v", err)
		}
		if root := treeRootNode(t, hExact); root.ActiveDescendantID() != treeRowSemID("a") {
			t.Fatalf("initial active=%q want %q", root.ActiveDescendantID(), treeRowSemID("a"))
		}

		// Standard harness (inherits AMBI_VERIFY_INCREMENTAL): collapsed children never queried.
		m := newCountingModel(
			itemNode("a", itemNode("a1"), itemNode("a2")),
			itemNode("b", itemNode("b1")),
		)
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).Element(), 200)
		if m.childrenCalls != 0 {
			t.Fatalf("collapsed tree called Children %d times, want 0", m.childrenCalls)
		}
		treeClickID(t, h, "tree-disclosure-a", 0)
		if m.childrenByKey["a"] == 0 || m.childrenByKey["b"] != 0 {
			t.Fatalf("after expand a: childrenByKey=%v want a>0,b=0", m.childrenByKey)
		}
		if count, ok := treeRootNode(t, h).Count(); !ok || count != 4 {
			t.Fatalf("count=%d,%v want 4,true", count, ok)
		}
	})

	t.Run("static_tree_first_frame_settled_zero_cursor", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("a", itemNode("a1")),
			itemNode("b"),
		)
		el := widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			Expanded(func(k string) bool { return k == "a" }).Element()
		h := treeHost(t, el, 200)
		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("static tree first frame unsettled: %v", err)
		}
		if c := h.Counters(); c.Renders != 1 {
			t.Fatalf("static tree first frame renders=%d want 1", c.Renders)
		}
		root := treeRootNode(t, h)
		if root.ActiveDescendantID() != "" {
			t.Fatalf("static tree active=%q want empty", root.ActiveDescendantID())
		}
		if root.HasAction("focus") {
			t.Fatal("static tree must not be focusable by default")
		}
	})

	t.Run("tree_of_shallow_copy_and_default_expanded", func(t *testing.T) {
		t.Parallel()
		roots := []*treeItem{
			itemNode("a", itemNode("a1")),
			itemNode("b", itemNode("b1")),
		}
		model := widgets.TreeOf(roots, func(it *treeItem) string { return it.key }, func(it *treeItem) []*treeItem { return it.children })
		roots[0] = itemNode("mutated")

		// Verify DefaultExpanded freezes the caller's slice before Element() mounts.
		initialKeys := []string{"a"}
		defBuilder := widgets.Tree(model, treeRowText).ID("tree").RowHeight(28).DefaultExpanded(initialKeys...)
		initialKeys[0] = "b"
		hFrozen := treeHost(t, defBuilder.Element(), 200)
		if _, ok := hFrozen.Find(treeRowSemID("a1")); !ok {
			t.Fatal("mutating DefaultExpanded slice before Element() collapsed a")
		}
		if _, ok := hFrozen.Find(treeRowSemID("b1")); ok {
			t.Fatal("mutating DefaultExpanded slice before Element() expanded b")
		}

		defExp := core.NewState("a")
		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.Tree(model, treeRowText).ID("tree").RowHeight(28).
				DefaultExpanded(defExp.Get(cx)).Element()
		}), 200)
		if count, _ := treeRootNode(t, h).Count(); count != 3 {
			t.Fatalf("count=%d want 3 (a, a1, b)", count)
		}
		// Mutating DefaultExpanded on re-render must not reset uncontrolled expansion.
		defExp.Set("b")
		h.Settle()
		if _, ok := h.Find(treeRowSemID("a1")); !ok {
			t.Fatal("DefaultExpanded change unexpectedly collapsed a")
		}
		if _, ok := h.Find(treeRowSemID("b1")); ok {
			t.Fatal("DefaultExpanded change unexpectedly expanded b")
		}
	})

	t.Run("controlled_accept_reject_and_revert_uncontrolled", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("a", itemNode("a1")),
			itemNode("b", itemNode("b1")),
		)
		controlled := core.NewState(true)
		accept := core.NewState(false)
		openA := core.NewState(true)
		var proposals []string

		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			tr := widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
				OnExpand(func(_ *core.Cx, key string, open bool) {
					proposals = append(proposals, fmt.Sprintf("%s=%v", key, open))
					if accept.Get(nil) && key == "a" {
						openA.Set(open)
					}
				})
			if controlled.Get(cx) {
				isOpenA := openA.Get(cx)
				tr.Expanded(func(k string) bool { return k == "a" && isOpenA })
			} else {
				tr.Expanded(nil)
			}
			return tr.Element()
		}), 200)

		// Controlled reject: proposal fired, projection unchanged.
		treeClickID(t, h, "tree-disclosure-a", 0)
		if len(proposals) != 1 || proposals[0] != "a=false" {
			t.Fatalf("proposals=%v want [a=false]", proposals)
		}
		if _, ok := h.Find(treeRowSemID("a1")); !ok {
			t.Fatal("rejected collapse hid child a1")
		}

		// Controlled accept: proposal updates projection.
		accept.Set(true)
		h.Settle()
		treeClickID(t, h, "tree-disclosure-a", 0)
		if _, ok := h.Find(treeRowSemID("a1")); ok {
			t.Fatal("accepted collapse kept child a1 visible")
		}

		// Passing Expanded(nil) reverts to uncontrolled mode.
		controlled.Set(false)
		h.Settle()
		treeClickID(t, h, "tree-disclosure-b", 0)
		if _, ok := h.Find(treeRowSemID("b1")); !ok {
			t.Fatal("Expanded(nil) failed to restore uncontrolled expansion")
		}
	})

	t.Run("empty_expanded_branch_safe", func(t *testing.T) {
		t.Parallel()
		emptyBranch := &treeItem{key: "empty", label: "empty", forceGroup: true}
		m := newCountingModel(emptyBranch, itemNode("leaf"))
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			DefaultExpanded("empty").Element(), 160)
		focusTree(t, h)
		h.Press(core.KeyRight)
		if root := treeRootNode(t, h); root.ActiveDescendantID() != treeRowSemID("empty") {
			t.Fatalf("Right on empty expanded branch moved active to %q", root.ActiveDescendantID())
		}
		h.Press(core.KeyLeft)
		n, ok := h.Find(treeRowSemID("empty"))
		if !ok {
			t.Fatal("empty branch missing")
		}
		if exp, has := n.Expanded(); !has || exp {
			t.Fatalf("empty branch expanded=%v,%v want false,true", exp, has)
		}
	})
}

func TestTreeSelectionAndModAVisibleOnly(t *testing.T) {
	t.Parallel()

	t.Run("mod_a_visible_only_and_preserves_ancestors", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("a", itemNode("a1"), itemNode("a2")),
			itemNode("b", itemNode("b1")),
			itemNode("disabled"),
		)
		var lastSel widgets.Selection
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			DefaultExpanded("a").
			SelectionMode(widgets.SelectionModeMultiple).
			ItemDisabled(func(it *treeItem) bool { return it.key == "disabled" }).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { lastSel = sel }).
			Element(), 240)

		focusTree(t, h)
		// Move active cursor to a1 (index 1, ancestor path = ["a"]).
		h.Press(core.KeyDown)
		if treeRootNode(t, h).ActiveDescendantID() != treeRowSemID("a1") {
			t.Fatalf("active=%q want a1", treeRootNode(t, h).ActiveDescendantID())
		}

		// Mod+A selects only currently expanded visible enabled rows.
		h.Press("a", treePrimaryMod(t))
		if lastSel.IsInverted() || lastSel.IsAll() {
			t.Fatalf("Mod+A must not return inverted/SelectionAll: inverted=%v all=%v", lastSel.IsInverted(), lastSel.IsAll())
		}
		want := widgets.SelectionOf("a", "a1", "a2", "b")
		if !lastSel.Equal(want) {
			t.Fatalf("Mod+A selection=%v want %v", slices.Collect(lastSel.Keys()), slices.Collect(want.Keys()))
		}
		if lastSel.Contains("b1") || lastSel.Contains("disabled") {
			t.Fatal("Mod+A included collapsed child or disabled row")
		}

		// Expanding b later leaves b1 unselected.
		treeClickID(t, h, "tree-disclosure-b", 0)
		b1, ok := h.Find(treeRowSemID("b1"))
		if !ok || b1.Selected() {
			t.Fatalf("newly expanded b1 ok=%v selected=%v want true,false", ok, b1.Selected())
		}

		// Collapsing a must still fall back to a because Mod+A preserved activeAncestors.
		treeClickID(t, h, "tree-disclosure-a", 0)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("after Mod+A and collapse a, active=%q want a", got)
		}
	})

	t.Run("single_default_normalization_and_modifiers", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(itemNode("a"), itemNode("b"), itemNode("off"), itemNode("c"))
		hSingle := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeSingle).
			DefaultSelection(widgets.SelectionOf("b", "c")).Element(), 200)
		bNode, _ := hSingle.Find(treeRowSemID("b"))
		cNode, _ := hSingle.Find(treeRowSemID("c"))
		if !bNode.Selected() || cNode.Selected() {
			t.Fatalf("single mode normalization: b=%v c=%v want true,false", bNode.Selected(), cNode.Selected())
		}

		var got widgets.Selection
		hMulti := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeMultiple).
			ItemDisabled(func(it *treeItem) bool { return it.key == "off" }).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { got = sel }).Element(), 200)
		treeClickID(t, hMulti, "cell-a", 0)
		treeClickID(t, hMulti, "cell-c", core.ModifierShift)
		if !got.Equal(widgets.SelectionOf("a", "b", "c")) {
			t.Fatalf("Shift+Click range=%v want [a b c]", slices.Collect(got.Keys()))
		}
		treeClickID(t, hMulti, "cell-b", treePrimaryMod(t))
		if !got.Equal(widgets.SelectionOf("a", "c")) {
			t.Fatalf("Mod+Click toggle=%v want [a c]", slices.Collect(got.Keys()))
		}
	})

	t.Run("empty_and_all_disabled_mod_a", func(t *testing.T) {
		t.Parallel()
		var got widgets.Selection
		changes := 0
		hEmpty := treeHost(t, widgets.Tree[*treeItem](nil, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeMultiple).
			DefaultSelection(widgets.SelectionOf("stale")).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { changes++; got = sel }).Element(), 160)
		focusTree(t, hEmpty)
		if treeRootNode(t, hEmpty).ActiveDescendantID() != "" {
			t.Fatal("empty tree must have no active descendant")
		}
		hEmpty.Press("a", treePrimaryMod(t))
		if changes != 1 || !got.IsEmpty() {
			t.Fatalf("empty Mod+A: changes=%d empty=%v want 1,true", changes, got.IsEmpty())
		}

		m := newCountingModel(itemNode("x"), itemNode("y"))
		var gotDis widgets.Selection
		hDis := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeMultiple).
			DefaultSelection(widgets.SelectionOf("stale")).
			ItemDisabled(func(*treeItem) bool { return true }).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { gotDis = sel }).Element(), 160)
		focusTree(t, hDis)
		if treeRootNode(t, hDis).ActiveDescendantID() != "" {
			t.Fatal("all-disabled tree must have no active descendant")
		}
		hDis.Press("a", treePrimaryMod(t))
		if !gotDis.IsEmpty() {
			t.Fatalf("all-disabled Mod+A produced non-empty selection: %v", slices.Collect(gotDis.Keys()))
		}
	})

	t.Run("on_key_down_mod_a_escape_and_controlled_selection_all", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(itemNode("a", itemNode("a1")), itemNode("b"))
		selState := core.NewState(widgets.SelectionNone())
		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
				SelectionMode(widgets.SelectionModeMultiple).
				Selection(selState.Get(cx)).
				OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					if ev.Key == "a" && ev.Modifiers == treePrimaryMod(t) {
						selState.Set(widgets.SelectionAll())
						return true
					}
					return false
				}).Element()
		}), 160)
		focusTree(t, h)
		h.Press("a", treePrimaryMod(t))
		if !selState.Peek().IsAll() {
			t.Fatal("OnKeyDown escape hatch did not set SelectionAll")
		}
		aNode, _ := h.Find(treeRowSemID("a"))
		bNode, _ := h.Find(treeRowSemID("b"))
		if !aNode.Selected() || !bNode.Selected() {
			t.Fatalf("controlled SelectionAll rows selected=(%v,%v) want true,true", aNode.Selected(), bNode.Selected())
		}
	})

	t.Run("empty_key_first_row_shift_anchor_starts_at_active", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemLabeled("", "empty-key"),
			itemLabeled("b", "row-b"),
			itemLabeled("c", "row-c"),
		)
		var got widgets.Selection
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeMultiple).
			DefaultSelection(widgets.SelectionOf("b")).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { got = sel }).Element(), 160)
		focusTree(t, h)
		// Initial active is "b" (index 1) with unset anchorHint (-1); Shift+Down must anchor at "b", not row 0 ("").
		h.Press(core.KeyDown, core.ModifierShift)
		want := widgets.SelectionOf("b", "c")
		if !got.Equal(want) {
			t.Fatalf("Shift+Down selection=%v want %v (must not include row 0 empty key)", slices.Collect(got.Keys()), slices.Collect(want.Keys()))
		}
	})
}

func TestTreeKeyboardNavigationAndRTL(t *testing.T) {
	t.Parallel()

	t.Run("vertical_horizontal_and_skip_disabled", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("a", itemNode("a_off"), itemNode("a1")),
			itemNode("b"),
			itemNode("c"),
			itemNode("d"),
			itemNode("e"),
		)
		var activated []string
		var gotSel widgets.Selection
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(30).
			SelectionMode(widgets.SelectionModeMultiple).
			ItemDisabled(func(it *treeItem) bool { return it.key == "a_off" }).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { gotSel = sel }).
			OnActivate(func(_ *core.Cx, key string, _ *treeItem) { activated = append(activated, key) }).
			Element(), 90)
		focusTree(t, h)

		// Right expands a; second Right enters first enabled descendant a1 (skipping a_off).
		h.Press(core.KeyRight)
		if _, ok := h.Find(treeRowSemID("a1")); !ok {
			t.Fatal("Right did not expand a")
		}
		h.Press(core.KeyRight)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a1") {
			t.Fatalf("Right on open branch active=%q want a1", got)
		}
		// Right on leaf stays on a1.
		h.Press(core.KeyRight)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a1") {
			t.Fatalf("Right on leaf moved active to %q", got)
		}
		// Left on leaf jumps to parent a; second Left collapses a.
		h.Press(core.KeyLeft)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("Left on leaf active=%q want a", got)
		}
		h.Press(core.KeyLeft)
		if _, ok := h.Find(treeRowSemID("a1")); ok {
			t.Fatal("Left did not collapse a")
		}

		// End / Home (with repeat eaten) / PageDown / PageUp / Up / Down / Space / Enter.
		h.Press(core.KeyEnd)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("e") {
			t.Fatalf("End active=%q want e", got)
		}
		h.SendKey(core.KeyEvent{Key: core.KeyHome, Repeat: true})
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("e") {
			t.Fatalf("repeat Home moved active to %q", got)
		}
		h.Press(core.KeyHome)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("Home active=%q want a", got)
		}
		// PageDown / PageUp exact page step (viewport 90 / rowHeight 30 = 3 rows).
		h.Press(core.KeyPageDown)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("d") {
			t.Fatalf("PageDown active=%q want d", got)
		}
		h.Press(core.KeyPageUp)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("PageUp active=%q want a", got)
		}
		if treePrimaryMod(t) != core.ModifierCommand {
			// On non-macOS platforms, Ctrl+Arrow moves focus cursor without altering selection.
			selBefore := gotSel
			h.Press(core.KeyDown, core.ModifierControl)
			if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("b") {
				t.Fatalf("Ctrl+Down active=%q want b", got)
			}
			if !gotSel.Equal(selBefore) {
				t.Fatalf("Ctrl+Down altered selection: got %v want %v", gotSel, selBefore)
			}
			h.Press(core.KeyHome)
		}
		h.Press(core.KeyDown)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("b") {
			t.Fatalf("Down active=%q want b", got)
		}
		h.Press(core.KeyUp)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("Up active=%q want a", got)
		}
		h.SendKey(core.KeyEvent{Key: core.KeySpace, Repeat: true})
		h.Settle()
		h.Press(core.KeySpace)
		if gotSel.Contains("a") {
			t.Fatal("Space toggle failed to deselect a")
		}
		h.Press(core.KeySpace)
		if !gotSel.Contains("a") {
			t.Fatal("Space toggle failed to reselect a")
		}
		h.Press(core.KeyEnter)
		if !slices.Equal(activated, []string{"a"}) {
			t.Fatalf("activated=%v want [a]", activated)
		}

		// PageDown / PageUp clamping across contiguous disabled rows.
		mClamp := newCountingModel(
			itemNode("first"),
			itemNode("off1"),
			itemNode("off2"),
			itemNode("off3"),
			itemNode("last"),
		)
		hClamp := treeHost(t, widgets.Tree(mClamp, treeRowText).ID("tree").RowHeight(30).
			ItemDisabled(func(it *treeItem) bool { return strings.HasPrefix(it.key, "off") }).
			Element(), 60)
		focusTree(t, hClamp)
		hClamp.Press(core.KeyPageDown)
		if got := treeRootNode(t, hClamp).ActiveDescendantID(); got != treeRowSemID("last") {
			t.Fatalf("PageDown across disabled active=%q want last", got)
		}
		hClamp.Press(core.KeyPageUp)
		if got := treeRootNode(t, hClamp).ActiveDescendantID(); got != treeRowSemID("first") {
			t.Fatalf("PageUp across disabled active=%q want first", got)
		}
	})

	t.Run("rtl_mirrored_keys_and_indent", func(t *testing.T) {
		t.Parallel()
		bgStyle := core.NewStyle().Background(core.RGB(0xffffff)).Build()
		mLTR := newCountingModel(itemNode("root", itemNode("child")))
		hLTR := treeHost(t, widgets.Tree(mLTR, treeRowText).ID("tree").RowHeight(28).Indent(20).
			Style(bgStyle).Element(), 160)
		m := newCountingModel(itemNode("root", itemNode("child")))
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).Indent(20).
			Style(bgStyle).Element(), 160, withHeadlessOpt(dev.WithDirection(core.LayoutDirectionRightToLeft)))

		// Verify collapsed disclosure chevron points right in LTR (tip right of wings)
		// and mirrors to point left in RTL (tip left of wings).
		chevronTipVsWingsX := func(hh *dev.Headless, id string) (midX, wingX float64, ink int) {
			info, err := dev.Inspect(hh, id)
			if err != nil {
				t.Fatal(err)
			}
			img, err := hh.Screenshot()
			if err != nil {
				t.Fatal(err)
			}
			x0, y0 := int(info.Bounds.X), int(info.Bounds.Y)
			x1, y1 := int(info.Bounds.X+info.Bounds.Width), int(info.Bounds.Y+info.Bounds.Height)
			midY := (y0 + y1) / 2
			var midSum, wingSum float64
			var midCnt, wingCnt int
			for y := max(0, y0); y < min(img.Bounds().Dy(), y1); y++ {
				for x := max(0, x0); x < min(img.Bounds().Dx(), x1); x++ {
					off := img.PixOffset(x, y)
					if img.Pix[off] < 240 || img.Pix[off+1] < 240 || img.Pix[off+2] < 240 {
						ink++
						dx := float64(x - x0)
						if y >= midY-1 && y <= midY+1 {
							midSum += dx
							midCnt++
						} else {
							wingSum += dx
							wingCnt++
						}
					}
				}
			}
			if midCnt > 0 {
				midX = midSum / float64(midCnt)
			}
			if wingCnt > 0 {
				wingX = wingSum / float64(wingCnt)
			}
			return midX, wingX, ink
		}
		ltrMidX, ltrWingX, ltrInk := chevronTipVsWingsX(hLTR, "tree-disclosure-root")
		rtlMidX, rtlWingX, rtlInk := chevronTipVsWingsX(h, "tree-disclosure-root")
		if ltrInk == 0 || rtlInk == 0 {
			t.Fatalf("collapsed disclosure chevron rendered no ink: ltr=%d rtl=%d", ltrInk, rtlInk)
		}
		if !(ltrMidX > ltrWingX) {
			t.Fatalf("LTR collapsed chevron should point right (midX=%v > wingX=%v)", ltrMidX, ltrWingX)
		}
		if !(rtlMidX < rtlWingX) {
			t.Fatalf("RTL collapsed chevron should point left (midX=%v < wingX=%v)", rtlMidX, rtlWingX)
		}

		focusTree(t, h)
		// In RTL, Left expands and moves to child; Right collapses/moves to parent.
		h.Press(core.KeyLeft)
		if _, ok := h.Find(treeRowSemID("child")); !ok {
			t.Fatal("RTL Left did not expand root")
		}
		rootCell, err := dev.Inspect(h, "cell-root")
		if err != nil {
			t.Fatal(err)
		}
		childCell, err := dev.Inspect(h, "cell-child")
		if err != nil {
			t.Fatal(err)
		}
		rootRight := rootCell.Bounds.X + rootCell.Bounds.Width
		childRight := childCell.Bounds.X + childCell.Bounds.Width
		if rootRight-childRight < 19 || rootRight-childRight > 21 {
			t.Fatalf("RTL indent delta=%v want ~20 (rootRight=%v childRight=%v)", rootRight-childRight, rootRight, childRight)
		}
		h.Press(core.KeyLeft)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("child") {
			t.Fatalf("RTL Left did not move to child: %q", got)
		}
		h.Press(core.KeyRight)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("root") {
			t.Fatalf("RTL Right did not move back to root: %q", got)
		}
		h.Press(core.KeyRight)
		if _, ok := h.Find(treeRowSemID("child")); ok {
			t.Fatal("RTL Right did not collapse root")
		}
	})

	t.Run("asterisk_expand_siblings_all_inputs_and_heap_spill", func(t *testing.T) {
		t.Parallel()
		// 16 top-level branches fill inlineExpandBatchCap (16).
		// Under branch "p0", 18 child branches exceed inlineExpandBatchCap (16) and exercise both spill allocation and append.
		subBranches := make([]*treeItem, 18)
		for i := range subBranches {
			k := fmt.Sprintf("sub-%02d", i)
			subBranches[i] = itemNode(k, itemNode(k+"-leaf"))
		}
		roots := make([]*treeItem, 16)
		roots[0] = itemNode("p0", subBranches...)
		for i := 1; i < len(roots); i++ {
			k := fmt.Sprintf("p%d", i)
			roots[i] = itemNode(k, itemNode(k+"-leaf"))
		}
		m := newCountingModel(roots...)
		var expanded []string
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(24).
			Typeahead(func(it *treeItem) string { return "*" + it.key }).
			OnExpand(func(_ *core.Cx, key string, open bool) {
				if open {
					expanded = append(expanded, key)
				}
			}).Element(), 300)
		focusTree(t, h)

		// Repeat "*" is consumed and must not trigger typeahead.
		h.SendKey(core.KeyEvent{Key: "*", Repeat: true})
		h.Settle()
		if len(expanded) != 0 {
			t.Fatalf("repeat * expanded %v", expanded)
		}

		// 1. h.Press("*") (Key:"*", Text:"") expands all 16 top-level branches (inline cap = 16).
		h.Press("*")
		if len(expanded) != 16 {
			t.Fatalf("top-level * expanded %d branches, want 16", len(expanded))
		}
		if treeRootNode(t, h).ActiveDescendantID() != treeRowSemID("p0") {
			t.Fatal("* leaked into Typeahead and moved active cursor")
		}

		// Move into sub-00, then press main-keyboard Shift+8 (Key:"8", Text:"*", ModifierShift)
		// to expand all 18 child branches (triggers heap spill > 16 and subsequent append).
		h.Press(core.KeyRight)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("sub-00") {
			t.Fatalf("active=%q want sub-00", got)
		}
		expanded = nil
		h.SendKey(core.KeyEvent{Key: "8", Text: "*", Modifiers: core.ModifierShift})
		h.Settle()
		if len(expanded) != 18 {
			t.Fatalf("child Shift+8 (*) expanded %d branches, want 18", len(expanded))
		}
		// 16 roots + 15 root leaves + 18 subs + 18 sub leaves = 67.
		if cnt, _ := treeRootNode(t, h).Count(); cnt != 67 {
			t.Fatalf("total count=%d want 67 after 18 child branches expanded", cnt)
		}
		// Pressing "*" again when all siblings are already open is a no-op.
		expanded = nil
		h.Press("*")
		if len(expanded) != 0 {
			t.Fatalf("idempotent * expanded %v", expanded)
		}

		// 3. Numpad "*" (Key:"*", Text:"*") on a fresh tree also works with Typeahead enabled.
		m2 := newCountingModel(itemNode("x", itemNode("x1")), itemNode("y", itemNode("y1")))
		h2 := treeHost(t, widgets.Tree(m2, treeRowText).ID("tree").RowHeight(24).
			Typeahead(func(it *treeItem) string { return "*" + it.key }).Element(), 200)
		focusTree(t, h2)
		h2.SendKey(core.KeyEvent{Key: "*", Text: "*"})
		h2.Settle()
		if cnt, _ := treeRootNode(t, h2).Count(); cnt != 4 {
			t.Fatalf("numpad * count=%d want 4", cnt)
		}
	})

	t.Run("typeahead_timeout_and_focus_isolation", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemLabeled("a", "Alpha"),
			itemLabeled("b", "Beta"),
			itemLabeled("c", "Blue"),
		)
		bubbled := 0
		h := treeHost(t, core.OnKeyDown(func(_ *core.Cx, _ core.KeyEvent) bool {
			bubbled++
			return true
		}, widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
			if it.key == "a" {
				return core.Div(core.Text(it.label)).ID("inner-child").Focusable(true)
			}
			return core.Text(it.label)
		}).ID("tree").RowHeight(28).Typeahead(func(it *treeItem) string { return it.label }).Element()), 200)

		// Unfocused root ignores keyboard.
		h.Press(core.KeyDown)
		if treeRootNode(t, h).ActiveDescendantID() != treeRowSemID("a") {
			t.Fatal("unfocused tree handled KeyDown")
		}

		// Focused child inside row must not have keys hijacked by tree.
		child, err := dev.Inspect(h, "inner-child")
		if err != nil {
			t.Fatal(err)
		}
		h.Focus(child.NodeID)
		h.Settle()
		bubbled = 0
		h.Press(core.KeyDown)
		if bubbled != 1 || h.FocusedNode() != child.NodeID {
			t.Fatalf("focused child KeyDown hijacked: bubbled=%d focus=%d", bubbled, h.FocusedNode())
		}

		// Focused root typeahead + 1s reset timeout.
		focusTree(t, h)
		h.Press("b")
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("b") {
			t.Fatalf("typeahead 'b' active=%q want b", got)
		}
		h.Press("l")
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("c") {
			t.Fatalf("typeahead 'bl' active=%q want c", got)
		}
		h.Advance(time.Second)
		h.Press("a")
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("after 1s reset, typeahead 'a' active=%q want a", got)
		}
	})
}

func TestTreeCollapseFocusFallbackAndSelectionRetention(t *testing.T) {
	t.Parallel()

	t.Run("uncontrolled_collapse_grandparent_scroll_and_retention", func(t *testing.T) {
		t.Parallel()
		// Place 4 top roots above grandparent "a" (row 4, y=120) and 10 bottom roots below so that
		// even after collapsing "a", total height (15*30=450) exceeds viewport (90) and maxY (360)
		// cannot clamp offset back to "a". Overscan(12) keeps "a" mounted offscreen for direct collapse.
		roots := make([]*treeItem, 0, 15)
		for i := range 4 {
			roots = append(roots, itemNode(fmt.Sprintf("top-%d", i)))
		}
		kids := make([]*treeItem, 8)
		for i := range kids {
			kids[i] = itemNode(fmt.Sprintf("a-%d", i))
		}
		kids[7] = itemNode("a-7", itemNode("grandchild"))
		roots = append(roots, itemNode("a", kids...))
		for i := range 10 {
			roots = append(roots, itemNode(fmt.Sprintf("bot-%d", i)))
		}
		m := newCountingModel(roots...)
		ctrl := core.NewScrollController()
		var lastSel widgets.Selection

		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(30).
			Overscan(12).
			Controller(ctrl).
			DefaultExpanded("a", "a-7").
			SelectionMode(widgets.SelectionModeMultiple).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { lastSel = sel }).
			Element(), 90)
		focusTree(t, h)

		// Navigate to grandchild (row 13, y=390); viewport scrolls down past "a" (row 4, y=120).
		for range 13 {
			h.Press(core.KeyDown)
		}
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("grandchild") {
			t.Fatalf("active=%q want grandchild", got)
		}
		offsetBefore := ctrl.Info().Offset.Y
		if offsetBefore < 300 {
			t.Fatalf("expected viewport scrolled past row a (y=120), offset=%v", offsetBefore)
		}
		if !lastSel.Contains("grandchild") {
			t.Fatal("grandchild not selected before collapse")
		}

		// Collapse grandparent "a" directly while scrolled away; ScrollToIndex must actively scroll back to "a".
		if !h.PerformAction(treeRowSemID("a"), "collapse", "") {
			t.Fatal("PerformAction collapse on overscanned ancestor a failed")
		}
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("after collapsing grandparent, active=%q want a", got)
		}
		offsetAfter := ctrl.Info().Offset.Y
		// Post-collapse maxScrollY = 15*30 - 90 = 360 >= offsetBefore, so only ScrollToIndex moves offset back to y=120.
		if offsetAfter >= offsetBefore || offsetAfter > 120 || offsetAfter < 60 {
			t.Fatalf("ScrollToIndex did not bring row a (y=120) into view: offset %v -> %v", offsetBefore, offsetAfter)
		}
		if !lastSel.Contains("grandchild") {
			t.Fatal("collapse cleared hidden grandchild selection")
		}

		// Re-expanding "a" restores grandchild selection and keeps active on "a" (no resurrection).
		treeClickID(t, h, "tree-disclosure-a", 0)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a") {
			t.Fatalf("re-expand resurrected active=%q want a", got)
		}
		for range 9 {
			h.Press(core.KeyDown)
		}
		gc, ok := h.Find(treeRowSemID("grandchild"))
		if !ok || !gc.Selected() {
			t.Fatalf("re-expanded grandchild ok=%v selected=%v want true,true", ok, gc.Selected())
		}
	})

	t.Run("controlled_collapse_first_frame_direct_to_ancestor_not_selected_sibling", func(t *testing.T) {
		t.Parallel()
		// Active is A/a6 (row 10, y=300), while S (row 11) is selected and visible.
		// 4 top roots + A + S + 9 bottom roots keep post-collapse height (15*30=450, maxY=360)
		// strictly above pre-collapse scroll offset so only ScrollToIndex moves offset back to A (y=120).
		roots := make([]*treeItem, 0, 15)
		for i := range 4 {
			roots = append(roots, itemNode(fmt.Sprintf("top-%d", i)))
		}
		kids := make([]*treeItem, 6)
		for i := range kids {
			kids[i] = itemNode(fmt.Sprintf("a%d", i+1))
		}
		roots = append(roots, itemNode("A", kids...), itemNode("S"))
		for i := range 9 {
			roots = append(roots, itemNode(fmt.Sprintf("bot-%d", i)))
		}
		m := newCountingModel(roots...)
		ctrl := core.NewScrollController()
		openA := core.NewState(true)
		sel := widgets.SelectionOf("S")

		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			isOpen := openA.Get(cx)
			return widgets.Tree(m, treeRowText).ID("tree").RowHeight(30).
				Overscan(10).
				Controller(ctrl).
				SelectionMode(widgets.SelectionModeMultiple).
				Selection(sel).
				Expanded(func(k string) bool { return k == "A" && isOpen }).
				OnExpand(func(_ *core.Cx, k string, want bool) {
					if k == "A" {
						openA.Set(want)
					}
				}).Element()
		}), 90)
		focusTree(t, h)
		// Move active down to A/a6 (row 10, y=300; scrolls A at y=120 offscreen).
		h.Press(core.KeyHome)
		for range 10 {
			h.Press(core.KeyDown)
		}
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("a6") {
			t.Fatalf("setup active=%q want a6", got)
		}
		offsetBefore := ctrl.Info().Offset.Y
		if offsetBefore < 210 {
			t.Fatalf("setup expected A (y=120) scrolled offscreen, offset=%v", offsetBefore)
		}

		// Controlled collapse of A: inspect immediately after single Frame().
		openA.Set(false)
		h.Frame()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("A") {
			t.Fatalf("first frame after controlled collapse active=%q want A (must never jump to S)", got)
		}
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("A") {
			t.Fatalf("settled active=%q want A", got)
		}
		offsetAfter := ctrl.Info().Offset.Y
		if offsetAfter >= offsetBefore || offsetAfter > 120 || offsetAfter < 60 {
			t.Fatalf("controlled collapse ScrollToIndex did not bring A (y=120) into view: offset %v -> %v", offsetBefore, offsetAfter)
		}
		// Re-expanding A keeps active on A.
		openA.Set(true)
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("A") {
			t.Fatalf("re-expand moved active to %q want A", got)
		}
	})

	t.Run("external_collapse_skips_disabled_parent_to_grandparent", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("gp", itemNode("p_disabled", itemNode("leaf"))),
			itemNode("other"),
		)
		openParent := core.NewState(true)
		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			pOpen := openParent.Get(cx)
			return widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
				SelectionMode(widgets.SelectionModeSingle).
				ItemDisabled(func(it *treeItem) bool { return it.key == "p_disabled" }).
				Expanded(func(k string) bool {
					return k == "gp" || (k == "p_disabled" && pOpen)
				}).Element()
		}), 160)
		focusTree(t, h)
		h.Press(core.KeyDown) // skips p_disabled, lands on leaf
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("leaf") {
			t.Fatalf("active=%q want leaf", got)
		}
		// External silent collapse of disabled parent skips p_disabled and falls back to gp.
		openParent.Set(false)
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("gp") {
			t.Fatalf("fallback active=%q want gp", got)
		}
	})

	t.Run("reparent_updates_ancestors_without_scroll", func(t *testing.T) {
		t.Parallel()
		modelState := core.NewState(newCountingModel(
			itemNode("A", itemNode("D")),
			itemNode("B"),
		))
		openB := core.NewState(true)
		ctrl := core.NewScrollController()
		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			bOpen := openB.Get(cx)
			return widgets.Tree(modelState.Get(cx), treeRowText).ID("tree").RowHeight(28).
				Controller(ctrl).
				SelectionMode(widgets.SelectionModeSingle).
				Expanded(func(k string) bool {
					return k == "A" || (k == "B" && bOpen)
				}).Element()
		}), 200)
		focusTree(t, h)
		h.Press(core.KeyDown) // active = D under A
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("D") {
			t.Fatalf("active=%q want D", got)
		}

		// Reparent D from A/D to expanded B/D; active remains D, ancestors silently update to [B].
		modelState.Set(newCountingModel(
			itemNode("A"),
			itemNode("B", itemNode("D")),
		))
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("D") {
			t.Fatalf("after reparent active=%q want D", got)
		}
		if ctrl.Info().Offset.Y != 0 {
			t.Fatalf("reparent unexpectedly scrolled to %v", ctrl.Info().Offset.Y)
		}

		// Collapsing B now falls back accurately to B (not A).
		openB.Set(false)
		h.Settle()
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("B") {
			t.Fatalf("after collapsing new parent B, active=%q want B", got)
		}
	})

	t.Run("active_hint_shift_causes_zero_redundant_frame", func(t *testing.T) {
		t.Parallel()
		modelState := core.NewState(newCountingModel(itemNode("A"), itemNode("B")))
		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.Tree(modelState.Get(cx), treeRowText).ID("tree").RowHeight(28).Element()
		}), 160)
		focusTree(t, h)
		h.Press(core.KeyDown) // active = B at index 1
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("B") {
			t.Fatalf("active=%q want B", got)
		}

		before := h.Counters().Renders
		// Insert Z before A; B shifts from index 1 to index 2 with identical ancestor path (nil).
		modelState.Set(newCountingModel(itemNode("Z"), itemNode("A"), itemNode("B")))
		h.Settle()
		after := h.Counters().Renders
		if after-before != 1 {
			t.Fatalf("pure activeHint shift triggered %d renders, want 1", after-before)
		}
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("B") {
			t.Fatalf("active=%q want B", got)
		}
	})

	t.Run("static_tree_zero_scroll_and_interactive_downgrade_clears_cursor", func(t *testing.T) {
		t.Parallel()
		kids := make([]*treeItem, 10)
		for i := range kids {
			kids[i] = itemNode(fmt.Sprintf("r-%d", i))
		}
		m := newCountingModel(append([]*treeItem{itemNode("top", itemNode("top-1"))}, kids...)...)
		ctrl := core.NewScrollController()
		openTop := core.NewState(true)
		interactive := core.NewState(false)

		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			topOpen := openTop.Get(cx)
			tr := widgets.Tree(m, treeRowText).ID("tree").RowHeight(30).
				Controller(ctrl).
				Expanded(func(k string) bool { return k == "top" && topOpen })
			if interactive.Get(cx) {
				tr.SelectionMode(widgets.SelectionModeSingle)
			}
			return tr.Element()
		}), 90)

		// Static tree: scroll down, then externally collapse row 0 -> offset stays, 1 render, no active.
		h.Window().Run(func(cx *core.Cx) { ctrl.ScrollToY(cx, 120, core.ScrollOptions{}) })
		h.Settle()
		offsetBefore := ctrl.Info().Offset.Y
		rendersBefore := h.Counters().Renders
		openTop.Set(false)
		h.Settle()
		if ctrl.Info().Offset.Y != offsetBefore {
			t.Fatalf("static tree scroll changed: %v -> %v", offsetBefore, ctrl.Info().Offset.Y)
		}
		if h.Counters().Renders-rendersBefore != 1 {
			t.Fatalf("static tree collapse renders delta=%d want 1", h.Counters().Renders-rendersBefore)
		}
		if treeRootNode(t, h).ActiveDescendantID() != "" {
			t.Fatal("static tree gained active descendant")
		}

		// Upgrade to interactive and activate a visible row in viewport, then downgrade back to static -> clears cursor without scrolling.
		interactive.Set(true)
		h.Settle()
		treeClickID(t, h, "cell-r-4", 0)
		if got := treeRootNode(t, h).ActiveDescendantID(); got != treeRowSemID("r-4") {
			t.Fatalf("interactive tree active=%q want r-4", got)
		}
		offsetBefore = ctrl.Info().Offset.Y
		interactive.Set(false)
		h.Settle()
		if treeRootNode(t, h).ActiveDescendantID() != "" {
			t.Fatal("downgraded static tree retained active descendant")
		}
		if ctrl.Info().Offset.Y != offsetBefore {
			t.Fatalf("downgrade to static scrolled: %v -> %v", offsetBefore, ctrl.Info().Offset.Y)
		}
	})

	t.Run("hidden_anchor_shift_fallback_and_empty_recovery", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("a", itemNode("a1")),
			itemNode("b"),
			itemNode("c"),
		)
		var lastSel widgets.Selection
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			DefaultExpanded("a").
			SelectionMode(widgets.SelectionModeMultiple).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { lastSel = sel }).
			Element(), 200)
		// Anchor on a1, then collapse a so anchorKey is hidden and active falls back to a.
		treeClickID(t, h, "cell-a1", 0)
		treeClickID(t, h, "tree-disclosure-a", 0)
		// Shift+Click on c falls back anchor -> active (a) -> target (c).
		treeClickID(t, h, "cell-c", core.ModifierShift)
		want := widgets.SelectionOf("a", "b", "c")
		if !lastSel.Equal(want) {
			t.Fatalf("hidden anchor Shift+Click=%v want %v", slices.Collect(lastSel.Keys()), slices.Collect(want.Keys()))
		}

		// Non-empty -> empty -> non-empty clears cursor cleanly and recovers without spurious scroll.
		modelState := core.NewState(newCountingModel(itemNode("x"), itemNode("y")))
		ctrl := core.NewScrollController()
		h2 := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.Tree(modelState.Get(cx), treeRowText).ID("tree").RowHeight(28).
				Controller(ctrl).Element()
		}), 160)
		modelState.Set(newCountingModel())
		h2.Settle()
		if treeRootNode(t, h2).ActiveDescendantID() != "" {
			t.Fatal("empty tree kept stale active descendant")
		}
		modelState.Set(newCountingModel(itemNode("p"), itemNode("q")))
		h2.Settle()
		if got := treeRootNode(t, h2).ActiveDescendantID(); got != treeRowSemID("p") {
			t.Fatalf("recovered active=%q want p", got)
		}
		if ctrl.Info().Offset.Y != 0 {
			t.Fatalf("recovery scrolled to %v", ctrl.Info().Offset.Y)
		}
	})
}

func TestTreePointerDisclosureAndDoubleClick(t *testing.T) {
	t.Parallel()

	t.Run("disclosure_click_isolated_and_repeat_row_click_zero_rerender", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(itemNode("a", itemNode("a1")), itemNode("b"))
		var selChanges int
		var activations int
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeSingle).
			OnSelectionChange(func(*core.Cx, widgets.Selection) { selChanges++ }).
			OnActivate(func(*core.Cx, string, *treeItem) { activations++ }).
			Element(), 200)

		// Click disclosure chevron: expands without touching selection or activation.
		treeClickID(t, h, "tree-disclosure-a", 0)
		if selChanges != 0 || activations != 0 {
			t.Fatalf("disclosure click triggered selChanges=%d activations=%d", selChanges, activations)
		}
		if _, ok := h.Find(treeRowSemID("a1")); !ok {
			t.Fatal("disclosure click did not expand a")
		}

		// Click non-root child a1 to select it; repeating click on same selected non-root row
		// must not trigger a redundant re-render (*treeKeyPath dedup).
		treeClickID(t, h, "cell-a1", 0)
		if selChanges != 1 {
			t.Fatalf("selChanges=%d want 1", selChanges)
		}
		rendersBefore := h.Counters().Renders
		treeClickID(t, h, "cell-a1", 0)
		if h.Counters().Renders != rendersBefore {
			t.Fatalf("repeat click on selected non-root row triggered %d redundant renders", h.Counters().Renders-rendersBefore)
		}
	})

	t.Run("pointer_cancel_clears_mods", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(itemNode("a", itemNode("a1")), itemNode("b"), itemNode("c"))
		var lastSel widgets.Selection
		swallowUp := false
		el := core.Div(widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeMultiple).
			OnSelectionChange(func(_ *core.Cx, sel widgets.Selection) { lastSel = sel }).Element()).
			OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
				return swallowUp && ev.Phase == core.PointerUp
			}).
			Style(core.NewStyle().SizeFull().Build())
		h := treeHost(t, el, 200)

		// Establish anchor on row "a".
		treeClickID(t, h, "cell-a", 0)
		if !lastSel.Equal(widgets.SelectionOf("a")) {
			t.Fatalf("initial selection=%v want [a]", slices.Collect(lastSel.Keys()))
		}
		infoC, err := dev.Inspect(h, "cell-c")
		if err != nil {
			t.Fatal(err)
		}

		// Dirty lastPointerMods with Shift via a swallowed PointerUp on row "c" (OnClick does not fire).
		swallowUp = true
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerDown, Position: infoC.Bounds.Center(),
			Button: core.PointerButtonPrimary, Modifiers: core.ModifierShift,
		})
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerUp, Position: infoC.Bounds.Center(),
			Button: core.PointerButtonPrimary, Modifiers: core.ModifierShift,
		})
		h.Settle()
		if !lastSel.Equal(widgets.SelectionOf("a")) {
			t.Fatalf("swallowed PointerUp altered selection: %v", slices.Collect(lastSel.Keys()))
		}

		// Explicit PointerCancel on row "c" clears lastPointerMods without altering selection.
		swallowUp = false
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerDown, Position: infoC.Bounds.Center(),
			Button: core.PointerButtonPrimary, Modifiers: core.ModifierShift,
		})
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerCancel, Position: infoC.Bounds.Center(),
			Button: core.PointerButtonPrimary, Modifiers: core.ModifierShift,
		})
		h.Settle()
		if !lastSel.Equal(widgets.SelectionOf("a")) {
			t.Fatalf("PointerCancel altered selection: %v", slices.Collect(lastSel.Keys()))
		}

		// Subsequent plain pointer click on "c" selects only "c" (no stale Shift range a..c).
		treeClickID(t, h, "cell-c", 0)
		if !lastSel.Equal(widgets.SelectionOf("c")) {
			t.Fatalf("stale Shift leaked after PointerCancel: sel=%v want [c]", slices.Collect(lastSel.Keys()))
		}
	})

	t.Run("double_click_expand_and_activate", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(itemNode("dir", itemNode("file")))
		var activated []string

		// ExpandOnDoubleClick(false): double-clicking branch activates it.
		h1 := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			ExpandOnDoubleClick(false).
			OnActivate(func(_ *core.Cx, key string, _ *treeItem) { activated = append(activated, key) }).
			Element(), 160)
		if err := h1.DoubleClick("cell-dir"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(activated, []string{"dir"}) {
			t.Fatalf("ExpandOnDoubleClick(false) activated=%v want [dir]", activated)
		}
		if _, ok := h1.Find(treeRowSemID("file")); ok {
			t.Fatal("ExpandOnDoubleClick(false) expanded branch")
		}

		// ExpandOnDoubleClick(true) with OnActivate != nil: branch toggles, leaf activates.
		activated = nil
		h2 := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			ExpandOnDoubleClick(true).
			OnActivate(func(_ *core.Cx, key string, _ *treeItem) { activated = append(activated, key) }).
			Element(), 160)
		if err := h2.DoubleClick("cell-dir"); err != nil {
			t.Fatal(err)
		}
		if _, ok := h2.Find(treeRowSemID("file")); !ok || len(activated) != 0 {
			t.Fatalf("ExpandOnDoubleClick(true) branch: expanded=%v activated=%v", ok, activated)
		}
		if err := h2.DoubleClick("cell-file"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(activated, []string{"file"}) {
			t.Fatalf("ExpandOnDoubleClick(true) leaf activated=%v want [file]", activated)
		}

		// ExpandOnDoubleClick(true) with OnActivate == nil still binds double click on branches.
		h3 := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			ExpandOnDoubleClick(true).Element(), 160)
		if err := h3.DoubleClick("cell-dir"); err != nil {
			t.Fatal(err)
		}
		if _, ok := h3.Find(treeRowSemID("file")); !ok {
			t.Fatal("ExpandOnDoubleClick(true) without OnActivate did not expand branch")
		}
	})

	t.Run("context_menu_pointer_and_keyboard_bubble", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(itemNode("a"), itemNode("b"))
		var events []string
		selChanges := 0
		h := treeHost(t, widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
			if it.key == "b" {
				return core.Div(core.Text(it.label).ID("cell-" + it.key)).ID("row-child-b").Focusable(true)
			}
			return core.Text(it.label).ID("cell-" + it.key)
		}).ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeSingle).
			OnSelectionChange(func(*core.Cx, widgets.Selection) { selChanges++ }).
			OnItemContextMenu(func(_ *core.Cx, key string, _ *treeItem, ev core.ContextMenuEvent) bool {
				events = append(events, fmt.Sprintf("item:%s:%d", key, ev.Source))
				return key == "a"
			}).
			OnContextMenu(func(_ *core.Cx, ev core.ContextMenuEvent) bool {
				events = append(events, fmt.Sprintf("root:%d", ev.Source))
				return true
			}).Element(), 160)

		// Pointer right-click on row a is consumed by itemMenu; on row b bubbles to root onMenu.
		infoA, err := dev.Inspect(h, "cell-a")
		if err != nil {
			t.Fatal(err)
		}
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerDown, Position: infoA.Bounds.Center(), Button: core.PointerButtonSecondary,
		})
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerUp, Position: infoA.Bounds.Center(), Button: core.PointerButtonSecondary,
		})
		h.Settle()

		infoB, err := dev.Inspect(h, "cell-b")
		if err != nil {
			t.Fatal(err)
		}
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerDown, Position: infoB.Bounds.Center(), Button: core.PointerButtonSecondary,
		})
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerUp, Position: infoB.Bounds.Center(), Button: core.PointerButtonSecondary,
		})
		h.Settle()

		// Keyboard Shift+F10 on focused child inside row "b" bubbles through row "b"'s
		// OnContextMenu (which returns false for ContextMenuKeyboard) to root, which
		// dispatches on active row ("a").
		childB, err := dev.Inspect(h, "row-child-b")
		if err != nil {
			t.Fatal(err)
		}
		h.Focus(childB.NodeID)
		h.Settle()
		h.Press(core.KeyF10, core.ModifierShift)

		// Move active cursor to "b" (without selecting via keyboard), then focus child inside "b"
		// and press Shift+F10: row "b" bubbles keyboard source to root, itemMenu("b") declines,
		// and root falls back to OnContextMenu.
		focusTree(t, h)
		h.Press(core.KeyDown)
		selChangesBeforeKbd := selChanges
		h.Focus(childB.NodeID)
		h.Settle()
		h.Press(core.KeyF10, core.ModifierShift)

		if selChanges != selChangesBeforeKbd {
			t.Fatalf("keyboard context menu changed selection: %d -> %d", selChangesBeforeKbd, selChanges)
		}
		want := []string{
			fmt.Sprintf("item:a:%d", core.ContextMenuPointer),
			fmt.Sprintf("item:b:%d", core.ContextMenuPointer),
			fmt.Sprintf("root:%d", core.ContextMenuPointer),
			fmt.Sprintf("item:a:%d", core.ContextMenuKeyboard),
			fmt.Sprintf("item:b:%d", core.ContextMenuKeyboard),
			fmt.Sprintf("root:%d", core.ContextMenuKeyboard),
		}
		if !slices.Equal(events, want) {
			t.Fatalf("context menu events=%v want %v", events, want)
		}
	})
}

func TestTreeSemanticsActiveDescendantAndAgentActions(t *testing.T) {
	t.Parallel()

	t.Run("semantics_attributes_and_track_a_vs_track_b_raw_key", func(t *testing.T) {
		t.Parallel()
		rawKey := "src/ui/100%"
		m := newCountingModel(
			itemLabeled(rawKey, "percent", itemNode("child-a"), itemNode("child-b")),
			itemNode("leaf"),
		)
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").Label("Files").RowHeight(28).
			SelectionMode(widgets.SelectionModeMultiple).Element(), 200)

		root := treeRootNode(t, h)
		if root.Role() != core.RoleTree || root.Label() != "Files" || !root.Multiselectable() {
			t.Fatalf("root role=%q label=%q multi=%v", root.Role(), root.Label(), root.Multiselectable())
		}
		if cnt, ok := root.Count(); !ok || cnt != 2 {
			t.Fatalf("root count=%d,%v want 2,true", cnt, ok)
		}

		// Track A bare ID lookup returns unescaped ExplicitID and canonical Path with %k row scope.
		wantPath := treeRowSemID(rawKey)
		if wantPath != "%ksrc%2Fui%2F100%25/tree-row-src%2Fui%2F100%25" {
			t.Fatalf("unexpected canonical path %q", wantPath)
		}
		if strings.Contains(wantPath, "%252F") || strings.Contains(wantPath, "%2525") {
			t.Fatalf("double-escaped path %q", wantPath)
		}
		info, err := dev.Inspect(h, "tree-row-"+rawKey)
		if err != nil {
			t.Fatalf("Track A Inspect bare ID failed: %v", err)
		}
		if info.ExplicitID != "tree-row-"+rawKey || info.Path != wantPath {
			t.Fatalf("Track A info ExplicitID=%q Path=%q want (%q, %q)", info.ExplicitID, info.Path, "tree-row-"+rawKey, wantPath)
		}
		pathInfo, err := dev.InspectPath(h, wantPath)
		if err != nil || pathInfo.NodeID != info.NodeID {
			t.Fatalf("Track A InspectPath failed: err=%v nodeID=%d want %d", err, pathInfo.NodeID, info.NodeID)
		}

		// Negative path: Track B SemanticTree.Find must NOT match bare ID without row scope prefix.
		if _, ok := h.Find("tree-row-" + rawKey); ok {
			t.Fatal("Track B Find unexpectedly matched bare ID without row scope prefix")
		}
		rowSem, ok := h.Find(wantPath)
		if !ok {
			t.Fatalf("Track B Find(%q) failed", wantPath)
		}
		if rowSem.Role() != core.RoleTreeItem || rowSem.Level() != 1 {
			t.Fatalf("row role=%q level=%d want treeitem,1", rowSem.Role(), rowSem.Level())
		}
		if idx, ok := rowSem.Index(); !ok || idx != 0 {
			t.Fatalf("row index=%d,%v want 0,true", idx, ok)
		}
		if cnt, ok := rowSem.Count(); !ok || cnt != 2 {
			t.Fatalf("row setCount=%d,%v want 2,true", cnt, ok)
		}
		if exp, ok := rowSem.Expanded(); !ok || exp {
			t.Fatalf("branch expanded=%v,%v want false,true", exp, ok)
		}
		leafSem, ok := h.Find(treeRowSemID("leaf"))
		if !ok {
			t.Fatal("leaf missing")
		}
		if _, hasExp := leafSem.Expanded(); hasExp {
			t.Fatal("leaf node must not declare Expanded")
		}

		// Agent PerformAction expand / select / deselect / activate / collapse full cycle.
		if !h.PerformAction(wantPath, "expand", "") {
			t.Fatal("PerformAction expand failed")
		}
		h.Settle()
		c1, ok := h.Find(treeRowSemID("child-a"))
		if !ok || c1.Level() != 2 {
			t.Fatalf("child-a ok=%v level=%d want true,2", ok, c1.Level())
		}
		if idx, _ := c1.Index(); idx != 0 {
			t.Fatalf("child-a index=%d want 0", idx)
		}
		if cnt, _ := c1.Count(); cnt != 2 {
			t.Fatalf("child-a count=%d want 2", cnt)
		}
		if !h.PerformAction(c1.ID(), "select", "") {
			t.Fatal("PerformAction select failed")
		}
		h.Settle()
		c1, _ = h.Find(c1.ID())
		if !c1.Selected() {
			t.Fatal("select action did not mark child-a selected")
		}
		if !h.PerformAction(c1.ID(), "deselect", "") {
			t.Fatal("PerformAction deselect failed")
		}
		h.Settle()
		c1, _ = h.Find(c1.ID())
		if c1.Selected() {
			t.Fatal("deselect action did not unselect child-a")
		}
		if !h.PerformAction(wantPath, "collapse", "") {
			t.Fatal("PerformAction collapse failed")
		}
		h.Settle()
		if _, ok := h.Find(treeRowSemID("child-a")); ok {
			t.Fatal("collapse action did not hide child-a")
		}

		// Single-selection semantic select & OnActivate semantic activate.
		var semActivated []string
		hSingle := treeHost(t, widgets.Tree(newCountingModel(itemNode("s1"), itemNode("s2")), treeRowText).
			ID("tree").RowHeight(28).
			SelectionMode(widgets.SelectionModeSingle).
			OnActivate(func(_ *core.Cx, key string, _ *treeItem) { semActivated = append(semActivated, key) }).
			Element(), 160)
		s2ID := treeRowSemID("s2")
		if !hSingle.PerformAction(s2ID, "select", "") {
			t.Fatal("single-mode PerformAction select failed")
		}
		hSingle.Settle()
		s2Node, _ := hSingle.Find(s2ID)
		if !s2Node.Selected() {
			t.Fatal("single-mode select did not mark s2 selected")
		}
		if !hSingle.PerformAction(s2ID, "activate", "") {
			t.Fatal("PerformAction activate failed")
		}
		hSingle.Settle()
		if !slices.Equal(semActivated, []string{"s2"}) {
			t.Fatalf("semantic activate=%v want [s2]", semActivated)
		}
	})

	t.Run("controlled_readonly_static_vs_interactive_expand_actions", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("closed", itemNode("c1")),
			itemNode("open", itemNode("o1")),
		)

		// Pure read-only static tree (hasAct == false): Expanded present, no expand/collapse actions.
		hStatic := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			Expanded(func(k string) bool { return k == "open" }).Element(), 200)
		closedStatic, ok := hStatic.Find(treeRowSemID("closed"))
		if !ok {
			t.Fatal("static closed branch missing")
		}
		if exp, has := closedStatic.Expanded(); !has || exp {
			t.Fatalf("static closed expanded=%v,%v want false,true", exp, has)
		}
		if closedStatic.HasAction("expand") || closedStatic.HasAction("collapse") {
			t.Fatalf("static read-only branch exposed bogus expand/collapse actions: %v", slices.Collect(closedStatic.Actions()))
		}
		if hStatic.PerformAction(closedStatic.ID(), "expand", "") {
			t.Fatal("PerformAction expand unexpectedly succeeded on static read-only branch")
		}

		// Controlled read-only interactive tree (hasAct == true): no-op OnExpand intercepts
		// activate fallback. Invoke opposite actions (expand on closed, collapse on open) to
		// penetrate core's idempotency guard and exercise the no-op handler directly.
		activations := 0
		selChanges := 0
		hInter := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			Expanded(func(k string) bool { return k == "open" }).
			SelectionMode(widgets.SelectionModeSingle).
			OnSelectionChange(func(*core.Cx, widgets.Selection) { selChanges++ }).
			OnActivate(func(*core.Cx, string, *treeItem) { activations++ }).
			Element(), 200)
		if !hInter.PerformAction(treeRowSemID("closed"), "expand", "") {
			t.Fatal("controlled read-only interactive expand did not route to no-op OnExpand")
		}
		if !hInter.PerformAction(treeRowSemID("open"), "collapse", "") {
			t.Fatal("controlled read-only interactive collapse did not route to no-op OnExpand")
		}
		hInter.Settle()
		if activations != 0 || selChanges != 0 {
			t.Fatalf("no-op OnExpand leaked into activate=%d or selection=%d", activations, selChanges)
		}
	})

	t.Run("active_descendant_focus_ring_pixels", func(t *testing.T) {
		t.Parallel()
		th := *core.LightTheme()
		th.Focus = core.RGB(0xff00aa)
		th.Background = core.RGB(0xffffff)
		m := newCountingModel(itemNode("a"), itemNode("b"))
		el := core.WithTheme(&th, widgets.Tree(m, treeRowText).ID("tree").RowHeight(30).
			Style(core.NewStyle().Background(core.RGB(0xffffff)).Build()).Element())
		h := treeHost(t, el, 100)
		focusTree(t, h)
		treeRequireRowFocusRing(t, h, "a")
		h.Press(core.KeyDown)
		treeRequireRowFocusRing(t, h, "b")
	})
}

func TestTreeDisabledNodesCycleAndDuplicateKeys(t *testing.T) {
	t.Parallel()

	t.Run("disabled_tree_and_item_isolation", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("a", itemNode("a1")),
			itemNode("b"),
		)
		changes := 0
		hDis := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			Disabled(true).
			SelectionMode(widgets.SelectionModeSingle).
			OnSelectionChange(func(*core.Cx, widgets.Selection) { changes++ }).Element(), 160)
		rootDis := treeRootNode(t, hDis)
		if !rootDis.Disabled() || rootDis.ActiveDescendantID() != "" {
			t.Fatalf("disabled tree root: disabled=%v active=%q want true,\"\"", rootDis.Disabled(), rootDis.ActiveDescendantID())
		}
		treeClickID(t, hDis, "tree-disclosure-a", 0)
		treeClickID(t, hDis, "cell-b", 0)
		if changes != 0 {
			t.Fatalf("disabled tree changed selection: %d", changes)
		}
		if _, ok := hDis.Find(treeRowSemID("a1")); ok {
			t.Fatal("disabled tree expanded branch")
		}

		// Dynamic disable clears active cursor while preserving selection, then re-enabling restores active.
		treeDisabled := core.NewState(false)
		hDyn := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			return widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
				Disabled(treeDisabled.Get(cx)).
				SelectionMode(widgets.SelectionModeSingle).
				DefaultSelection(widgets.SelectionOf("b")).
				Element()
		}), 160)
		if got := treeRootNode(t, hDyn).ActiveDescendantID(); got != treeRowSemID("b") {
			t.Fatalf("enabled initial active=%q want b", got)
		}
		treeDisabled.Set(true)
		hDyn.Settle()
		if got := treeRootNode(t, hDyn).ActiveDescendantID(); got != "" {
			t.Fatalf("dynamically disabled tree kept active=%q want empty", got)
		}
		bDis, ok := hDyn.Find(treeRowSemID("b"))
		if !ok || !bDis.Selected() {
			t.Fatalf("dynamically disabled tree lost selection on b: ok=%v selected=%v", ok, bDis.Selected())
		}
		treeDisabled.Set(false)
		hDyn.Settle()
		if got := treeRootNode(t, hDyn).ActiveDescendantID(); got != treeRowSemID("b") {
			t.Fatalf("re-enabled tree did not restore active=%q want b", got)
		}
		bRestored, ok := hDyn.Find(treeRowSemID("b"))
		if !ok || !bRestored.Selected() {
			t.Fatalf("re-enabled tree lost selection on b: ok=%v selected=%v", ok, bRestored.Selected())
		}

		// Enabled child under expanded disabled parent can navigate; Left skips disabled parent to grandparent.
		// Disabled row exposes Disabled()==true and rejects expand/select/activate semantic actions.
		m2 := newCountingModel(itemNode("gp", itemNode("p_off", itemNode("child"))))
		h2 := treeHost(t, widgets.Tree(m2, treeRowText).ID("tree").RowHeight(28).
			DefaultExpanded("gp", "p_off").
			SelectionMode(widgets.SelectionModeMultiple).
			ItemDisabled(func(it *treeItem) bool { return it.key == "p_off" }).Element(), 160)
		pOffID := treeRowSemID("p_off")
		pOffSem, ok := h2.Find(pOffID)
		if !ok || !pOffSem.Disabled() {
			t.Fatalf("disabled item sem: ok=%v disabled=%v want true,true", ok, pOffSem.Disabled())
		}
		for _, act := range []string{"expand", "collapse", "select", "activate"} {
			if pOffSem.HasAction(act) || h2.PerformAction(pOffID, act, "") {
				t.Fatalf("disabled item accepted semantic action %q", act)
			}
		}
		focusTree(t, h2)
		h2.Press(core.KeyDown)
		if got := treeRootNode(t, h2).ActiveDescendantID(); got != treeRowSemID("child") {
			t.Fatalf("Down skipped to %q want child", got)
		}
		h2.Press(core.KeyLeft)
		if got := treeRootNode(t, h2).ActiveDescendantID(); got != treeRowSemID("gp") {
			t.Fatalf("Left did not skip disabled parent: got %q want gp", got)
		}
	})

	t.Run("ancestor_depth_32_33_34_heap_spill_and_cycle_guard", func(t *testing.T) {
		t.Parallel()
		buildChain := func(depth int, backToRoot bool) *countingTreeModel {
			nodes := make([]*treeItem, depth)
			for i := range depth {
				nodes[i] = itemNode(fmt.Sprintf("n%d", i+1))
			}
			for i := 0; i < depth-1; i++ {
				nodes[i].children = []*treeItem{nodes[i+1]}
			}
			if backToRoot {
				nodes[depth-1].children = []*treeItem{nodes[0]}
			}
			return newCountingModel(nodes[0])
		}
		allOpen := func(string) bool { return true }

		// Depth 32 (31 ancestors, strictly within inline cap).
		h32 := treeHost(t, widgets.Tree(buildChain(32, false), treeRowText).ID("tree").RowHeight(20).
			Expanded(allOpen).Element(), 160)
		if cnt, _ := treeRootNode(t, h32).Count(); cnt != 32 {
			t.Fatalf("depth 32 count=%d want 32", cnt)
		}

		// Depth 33 (32 ancestors, fills inlineAncestorCap=32 exactly without spilling).
		h33 := treeHost(t, widgets.Tree(buildChain(33, false), treeRowText).ID("tree").RowHeight(20).
			Expanded(allOpen).Element(), 160)
		if cnt, _ := treeRootNode(t, h33).Count(); cnt != 33 {
			t.Fatalf("depth 33 count=%d want 33", cnt)
		}

		// Depth 34 with cycle back to root (33 ancestors -> spills inlineAncestorCap to heap map and truncates cycle).
		h34 := treeHost(t, widgets.Tree(buildChain(34, true), treeRowText).ID("tree").RowHeight(20).
			Expanded(allOpen).Element(), 160)
		if cnt, _ := treeRootNode(t, h34).Count(); cnt != 34 {
			t.Fatalf("depth 34 cyclic count=%d want 34", cnt)
		}
	})

	t.Run("depth_cap_256_exits_before_children_and_empty_key_cycle", func(t *testing.T) {
		t.Parallel()
		// Build a 260-deep chain; depth 256 must stop before calling Children(n256).
		nodes := make([]*treeItem, 260)
		for i := range nodes {
			nodes[i] = itemNode(fmt.Sprintf("d%d", i+1))
		}
		for i := 0; i < len(nodes)-1; i++ {
			nodes[i].children = []*treeItem{nodes[i+1]}
		}
		m := newCountingModel(nodes[0])
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(20).
			Expanded(func(string) bool { return true }).Element(), 160)
		if cnt, _ := treeRootNode(t, h).Count(); cnt != 256 {
			t.Fatalf("depth cap count=%d want 256", cnt)
		}
		if calls := m.childrenByKey["d256"]; calls != 0 {
			t.Fatalf("depth 256 called Children() %d times, want 0 (must exit before Children)", calls)
		}

		// Empty-key self cycle stops cleanly at depth 256 with incremental verification enabled
		// and only expected duplicate-key diagnostics.
		emptySelf := itemLabeled("", "empty-self")
		emptySelf.children = []*treeItem{emptySelf}
		mEmpty := newCountingModel(emptySelf)
		hEmpty := treeHost(t, widgets.Tree(mEmpty, func(_ *core.Cx, it *treeItem) core.Element {
			return core.Text(it.label)
		}).ID("tree").RowHeight(20).
			Expanded(func(string) bool { return true }).Element(),
			160, allowHeadlessErrors())
		if cnt, _ := treeRootNode(t, hEmpty).Count(); cnt != 256 {
			t.Fatalf("empty-key cycle count=%d want 256", cnt)
		}
		foundEmptyDup := false
		for _, err := range hEmpty.Errors() {
			if strings.Contains(err.Error(), "duplicate key") {
				foundEmptyDup = true
			} else {
				t.Errorf("unexpected headless error in empty-key cycle: %v", err)
			}
		}
		if !foundEmptyDup {
			t.Fatalf("expected duplicate key diagnostic in empty-key cycle, got %v", hEmpty.Errors())
		}

		// Verify exact single-pass Children call count (255, zero calls at depth 256) without oracle replay.
		mEmptyExact := newCountingModel(emptySelf)
		hEmptyExact := treeHost(t, widgets.Tree(mEmptyExact, func(_ *core.Cx, it *treeItem) core.Element {
			return core.Text(it.label)
		}).ID("tree").RowHeight(20).
			Expanded(func(string) bool { return true }).Element(),
			160, allowHeadlessErrors(), withHeadlessOpt(dev.WithVerifyIncremental(false)))
		if mEmptyExact.childrenCalls != 255 {
			t.Fatalf("empty-key cycle Children calls=%d want 255", mEmptyExact.childrenCalls)
		}
		for _, err := range hEmptyExact.Errors() {
			if !strings.Contains(err.Error(), "duplicate key") {
				t.Errorf("unexpected headless error in exact empty-key cycle: %v", err)
			}
		}
	})

	t.Run("self_cross_cycle_and_contiguous_sibling_setcount", func(t *testing.T) {
		t.Parallel()
		// Parent has children [childA, parent(cycle), childB].
		// Cycle truncation must yield contiguous (Index, Count) = (0, 2) and (1, 2) with no gap.
		childA := itemNode("childA")
		childB := itemNode("childB")
		parent := itemNode("parent")
		parent.children = []*treeItem{childA, parent, childB}

		// Cross-generation cycle: x -> y -> z -> x.
		x := itemNode("x")
		y := itemNode("y")
		z := itemNode("z")
		x.children = []*treeItem{y}
		y.children = []*treeItem{z}
		z.children = []*treeItem{x}

		m := newCountingModel(parent, x)
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(24).
			Expanded(func(string) bool { return true }).Element(), 240)
		if cnt, _ := treeRootNode(t, h).Count(); cnt != 6 {
			t.Fatalf("cyclic tree visible count=%d want 6", cnt)
		}
		semA, ok := h.Find(treeRowSemID("childA"))
		if !ok {
			t.Fatal("childA missing")
		}
		semB, ok := h.Find(treeRowSemID("childB"))
		if !ok {
			t.Fatal("childB missing")
		}
		idxA, _ := semA.Index()
		cntA, _ := semA.Count()
		idxB, _ := semB.Index()
		cntB, _ := semB.Count()
		if idxA != 0 || cntA != 2 || idxB != 1 || cntB != 2 {
			t.Fatalf("after cycle truncation: childA=(%d/%d) childB=(%d/%d) want (0/2),(1/2)", idxA, cntA, idxB, cntB)
		}
	})

	t.Run("duplicate_keys_safe_navigation", func(t *testing.T) {
		t.Parallel()
		// Cover both sibling duplicate keys ("dup") and cross-branch duplicate keys ("shared").
		m := newCountingModel(
			itemLabeled("dup", "first", itemLabeled("shared", "shared-from-first")),
			itemLabeled("dup", "second", itemLabeled("shared", "shared-from-second")),
		)
		var activated []string
		h := treeHost(t, widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
			return core.Text(it.label)
		}).ID("tree").RowHeight(28).
			DefaultExpanded("dup").
			OnActivate(func(_ *core.Cx, _ string, it *treeItem) { activated = append(activated, it.label) }).
			Element(), 240, allowHeadlessErrors())

		if err := h.VerifyIncremental(); err != nil {
			t.Fatalf("duplicate key VerifyIncremental: %v", err)
		}
		errs := h.Errors()
		foundDup := false
		for _, err := range errs {
			if strings.Contains(err.Error(), "duplicate key") {
				foundDup = true
			} else {
				t.Errorf("unexpected headless error: %v", err)
			}
		}
		if !foundDup {
			t.Fatalf("expected duplicate key diagnostic, got %v", errs)
		}

		// Visible rows: [0]=first(dup), [1]=shared-from-first(shared), [2]=second(dup), [3]=shared-from-second(shared).
		focusTree(t, h)
		h.Press(core.KeyDown)
		h.Press(core.KeyDown)
		h.Press(core.KeyEnter)
		h.Press(core.KeyDown)
		h.Press(core.KeyEnter)
		if !slices.Equal(activated, []string{"second", "shared-from-second"}) {
			t.Fatalf("duplicate key activations=%v want [second shared-from-second]", activated)
		}
	})
}

func TestTreeVariableHeightDataVersionAndRowStyle(t *testing.T) {
	t.Parallel()

	t.Run("variable_height_data_version_invalidation_and_zero_rescan", func(t *testing.T) {
		t.Parallel()
		emptyBranch := &treeItem{key: "empty", label: "empty", forceGroup: true}
		m := newCountingModel(
			itemNode("a", itemNode("a1"), itemNode("a2")),
			itemNode("b", itemNode("b1"), itemNode("b2")),
			emptyBranch,
			itemNode("fallback"),
		)
		controlled := core.NewState(true)
		openKey := core.NewState("a")
		version := core.NewState(uint64(1))
		gap := core.NewState(float32(0))
		baseRowH := core.NewState(float32(28))
		ctrlSize := core.NewState(core.ControlSizeRegular)
		selState := core.NewState(widgets.SelectionOf("a"))
		heightCalls := 0
		rowHeightAt := func(it *treeItem) float32 {
			heightCalls++
			switch it.key {
			case "a1", "a2":
				return 20
			case "b1", "b2":
				return 50
			case "fallback":
				return 0 // uses resolved base rowHeight
			default:
				return 30
			}
		}

		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			okKey := openKey.Get(cx)
			tr := widgets.Tree(m, treeRowText).ID("tree").
				RowHeight(baseRowH.Get(cx)).
				RowHeightAt(rowHeightAt).
				DataVersion(version.Get(cx)).
				Gap(gap.Get(cx)).
				SelectionMode(widgets.SelectionModeSingle).
				Selection(selState.Get(cx))
			if controlled.Get(cx) {
				tr.Expanded(func(k string) bool { return k == okKey })
			}
			return core.WithControlSize(ctrlSize.Get(cx), tr.Element())
		}), 400)

		// 1. Controlled equal-count swap (collapse a [2 kids], expand b [2 kids]) with fixed DataVersion=1.
		before := heightCalls
		openKey.Set("b")
		h.Settle()
		if heightCalls <= before {
			t.Fatal("equal-count controlled swap failed to rescan RowHeightAt")
		}
		b1Info, err := dev.Inspect(h, "tree-row-b1")
		if err != nil {
			t.Fatal(err)
		}
		if b1Info.Bounds.Height != 50 {
			t.Fatalf("b1 height=%v want 50", b1Info.Bounds.Height)
		}

		// 2. Controlled selection change with unchanged projection and geometry -> 0 RowHeightAt rescans.
		before = heightCalls
		selState.Set(widgets.SelectionOf("b"))
		h.Settle()
		if heightCalls != before {
			t.Fatalf("unchanged projection selection update rescanned RowHeightAt %d times", heightCalls-before)
		}

		// 3. Expanding an empty branch (HasChildren==true, Children==nil) -> 0 RowHeightAt rescans,
		// while Expanded semantic state still updates.
		openKey.Set("none")
		h.Settle()
		before = heightCalls
		openKey.Set("empty")
		h.Settle()
		if heightCalls != before {
			t.Fatalf("expanding empty branch rescanned RowHeightAt %d times, want 0", heightCalls-before)
		}
		emptySem, ok := h.Find(treeRowSemID("empty"))
		if !ok {
			t.Fatal("empty branch missing")
		}
		if exp, has := emptySem.Expanded(); !has || !exp {
			t.Fatalf("empty branch expanded=%v,%v want true,true", exp, has)
		}

		// 4. Changing Gap alone with fixed nonzero DataVersion triggers rescan and shifts row positions.
		before = heightCalls
		gap.Set(6)
		h.Settle()
		if heightCalls <= before {
			t.Fatal("Gap change failed to invalidate variable-height cache")
		}
		aInfo, err := dev.Inspect(h, "tree-row-a")
		if err != nil {
			t.Fatal(err)
		}
		bInfo, err := dev.Inspect(h, "tree-row-b")
		if err != nil {
			t.Fatal(err)
		}
		if bInfo.Bounds.Y-aInfo.Bounds.Y != 36 {
			t.Fatalf("row pitch with Gap=6 is %v, want 36", bInfo.Bounds.Y-aInfo.Bounds.Y)
		}

		// 5. Changing fallback RowHeight alone with fixed nonzero DataVersion triggers rescan.
		before = heightCalls
		baseRowH.Set(42)
		h.Settle()
		if heightCalls <= before {
			t.Fatal("RowHeight change failed to invalidate variable-height cache")
		}
		fbInfo, err := dev.Inspect(h, "tree-row-fallback")
		if err != nil {
			t.Fatal(err)
		}
		if fbInfo.Bounds.Height != 48 { // 42 + gap 6
			t.Fatalf("fallback row height=%v want 48", fbInfo.Bounds.Height)
		}

		// 6. Changing ControlSize when RowHeight<=0 triggers rescan and updates fallback height.
		baseRowH.Set(0)
		h.Settle()
		regFallback, err := dev.Inspect(h, "tree-row-fallback")
		if err != nil {
			t.Fatal(err)
		}
		before = heightCalls
		ctrlSize.Set(core.ControlSizeLarge)
		h.Settle()
		if heightCalls <= before {
			t.Fatal("ControlSize change failed to invalidate variable-height cache")
		}
		largeFallback, err := dev.Inspect(h, "tree-row-fallback")
		if err != nil {
			t.Fatal(err)
		}
		if largeFallback.Bounds.Height <= regFallback.Bounds.Height {
			t.Fatalf("ControlSizeLarge fallback height=%v did not exceed Regular height=%v",
				largeFallback.Bounds.Height, regFallback.Bounds.Height)
		}

		// 7. Incrementing DataVersion on identical projection triggers rescan.
		before = heightCalls
		version.Set(2)
		h.Settle()
		if heightCalls <= before {
			t.Fatal("DataVersion increment failed to rescan RowHeightAt")
		}

		// 8. Switching controlled -> uncontrolled and expanding locally triggers rescan.
		controlled.Set(false)
		h.Settle()
		before = heightCalls
		treeClickID(t, h, "tree-disclosure-a", 0)
		if heightCalls <= before {
			t.Fatal("uncontrolled expand failed to rescan RowHeightAt")
		}
	})

	t.Run("row_style_part_states_and_layout_alignment", func(t *testing.T) {
		t.Parallel()
		m := newCountingModel(
			itemNode("branch", itemNode("child")),
			itemNode("leaf"),
			itemNode("normal"),
			itemNode("off"),
		)
		baseBg := core.RGB(0x112233)
		hoverBg := core.RGB(0x445566)
		selBg := core.RGB(0x224466)
		hiBg := core.RGB(0x336699)
		part := core.PartStyle{
			Base: core.NewStyle().Background(baseBg).HoverFunc(func(s *core.StyleBuilder) {
				s.Background(hoverBg)
			}).Build(),
			Selected:    core.NewStyle().Background(selBg).Build(),
			Highlighted: core.NewStyle().Background(hiBg).Build(),
		}
		h := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(30).
			SelectionMode(widgets.SelectionModeMultiple).
			DefaultSelection(widgets.SelectionOf("branch", "leaf")).
			ItemDisabled(func(it *treeItem) bool { return it.key == "off" }).
			Dividers(true).Gap(4).RowStyle(part).Element(), 200)

		th := core.LightTheme()
		// Active selected row "branch" gets Highlighted; inactive selected row "leaf" gets Selected;
		// unselected row "normal" gets Base.
		brInfo, err := dev.Inspect(h, "tree-row-branch")
		if err != nil {
			t.Fatal(err)
		}
		leafInfo, err := dev.Inspect(h, "tree-row-leaf")
		if err != nil {
			t.Fatal(err)
		}
		normInfo, err := dev.Inspect(h, "tree-row-normal")
		if err != nil {
			t.Fatal(err)
		}
		if brInfo.Style.Background != hiBg.Resolve(th) {
			t.Fatalf("active selected row bg=%+v want Highlighted %+v", brInfo.Style.Background, hiBg.Resolve(th))
		}
		if leafInfo.Style.Background != selBg.Resolve(th) {
			t.Fatalf("inactive selected row bg=%+v want Selected %+v", leafInfo.Style.Background, selBg.Resolve(th))
		}
		if normInfo.Style.Background != baseBg.Resolve(th) {
			t.Fatalf("unselected row bg=%+v want Base %+v", normInfo.Style.Background, baseBg.Resolve(th))
		}
		if brInfo.Style.BorderWidths[2] != 1 {
			t.Fatalf("divider bottom border=%v want 1", brInfo.Style.BorderWidths[2])
		}

		// Hovering inactive selected row "leaf" suppresses Base.Hover (PartNoSelectedBaseHover).
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerMove, Position: leafInfo.Bounds.Center(),
		})
		h.Settle()
		leafHovered, err := dev.Inspect(h, "tree-row-leaf")
		if err != nil {
			t.Fatal(err)
		}
		if leafHovered.Style.Background != selBg.Resolve(th) {
			t.Fatalf("hovered selected row bg=%+v want Selected %+v (Base.Hover must be suppressed)", leafHovered.Style.Background, selBg.Resolve(th))
		}

		// Hovering unselected enabled row "normal" activates Base.Hover.
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerMove, Position: normInfo.Bounds.Center(),
		})
		h.Settle()
		normHovered, err := dev.Inspect(h, "tree-row-normal")
		if err != nil {
			t.Fatal(err)
		}
		if normHovered.Style.Background != hoverBg.Resolve(th) {
			t.Fatalf("hovered normal row bg=%+v want Hover %+v", normHovered.Style.Background, hoverBg.Resolve(th))
		}

		// Hovering disabled row "off" skips hover (PartSkipHoverActive).
		offInfo, err := dev.Inspect(h, "tree-row-off")
		if err != nil {
			t.Fatal(err)
		}
		h.SendPointer(core.PointerEvent{
			Type: core.PointerMouse, PointerID: core.MousePointerID,
			Phase: core.PointerMove, Position: offInfo.Bounds.Center(),
		})
		h.Settle()
		offHovered, err := dev.Inspect(h, "tree-row-off")
		if err != nil {
			t.Fatal(err)
		}
		if offHovered.Style.Background != baseBg.Resolve(th) {
			t.Fatalf("hovered disabled row bg=%+v want Base %+v", offHovered.Style.Background, baseBg.Resolve(th))
		}

		// Branch and leaf content left edges must align pixel-identically at the same level.
		brCell, err := dev.Inspect(h, "cell-branch")
		if err != nil {
			t.Fatal(err)
		}
		leafCell, err := dev.Inspect(h, "cell-leaf")
		if err != nil {
			t.Fatal(err)
		}
		if brCell.Bounds.X != leafCell.Bounds.X {
			t.Fatalf("same-level alignment mismatch: branch cell X=%v leaf cell X=%v", brCell.Bounds.X, leafCell.Bounds.X)
		}

		// Explicit Indent(0) yields zero horizontal offset for child rows.
		hZero := treeHost(t, widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
			DefaultExpanded("branch").Indent(0).Element(), 200)
		pCell, err := dev.Inspect(hZero, "cell-branch")
		if err != nil {
			t.Fatal(err)
		}
		cCell, err := dev.Inspect(hZero, "cell-child")
		if err != nil {
			t.Fatal(err)
		}
		if pCell.Bounds.X != cCell.Bounds.X {
			t.Fatalf("Indent(0) shifted child X: parent=%v child=%v", pCell.Bounds.X, cCell.Bounds.X)
		}
	})

	t.Run("empty_slot_focus_delegate_and_pin_focused", func(t *testing.T) {
		t.Parallel()
		// Empty slot toggle between empty and non-empty.
		modelState := core.NewState(newCountingModel())
		treeRef := core.NewRef()
		hostRef := core.NewRef()
		h := treeHost(t, core.Div(core.Func(func(cx *core.Cx) core.Element {
			return widgets.Tree(modelState.Get(cx), treeRowText).ID("tree").Ref(treeRef).RowHeight(28).
				Empty(core.Text("No items").ID("empty-msg")).Element()
		})).Ref(hostRef).FocusDelegate(treeRef).Style(core.NewStyle().SizeFull().Build()), 160)
		if _, err := dev.Inspect(h, "empty-msg"); err != nil {
			t.Fatalf("empty slot missing: %v", err)
		}
		h.Focus(hostRef.NodeID())
		h.Settle()
		if h.FocusedNode() != treeRef.NodeID() {
			t.Fatalf("FocusDelegate did not route to tree root: got %d want %d", h.FocusedNode(), treeRef.NodeID())
		}
		modelState.Set(newCountingModel(itemNode("one")))
		h.Settle()
		if _, err := dev.Inspect(h, "cell-one"); err != nil {
			t.Fatalf("non-empty row missing after switching from empty: %v", err)
		}

		// PinFocused keeps focused child alive while scrolled out, then cleanly unmounts when ancestor collapses.
		kids := make([]*treeItem, 12)
		for i := range kids {
			kids[i] = itemNode(fmt.Sprintf("k%d", i))
		}
		mPin := newCountingModel(itemNode("group", kids...))
		ctrl := core.NewScrollController()
		openGroup := core.NewState(true)
		hPin := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			gOpen := openGroup.Get(cx)
			return widgets.Tree(mPin, func(_ *core.Cx, it *treeItem) core.Element {
				if it.key == "k0" {
					return core.Div(core.Text(it.label)).ID("pin-btn").Focusable(true)
				}
				return core.Text(it.label)
			}).ID("tree").RowHeight(30).Controller(ctrl).
				Expanded(func(k string) bool { return k == "group" && gOpen }).Element()
		}), 90)
		btn, err := dev.Inspect(hPin, "pin-btn")
		if err != nil {
			t.Fatal(err)
		}
		hPin.Focus(btn.NodeID)
		hPin.Settle()
		hPin.Window().Run(func(cx *core.Cx) { ctrl.ScrollToY(cx, 300, core.ScrollOptions{}) })
		hPin.Settle()
		if hPin.FocusedNode() != btn.NodeID {
			t.Fatalf("PinFocused lost focus on scroll out: got %d want %d", hPin.FocusedNode(), btn.NodeID)
		}
		openGroup.Set(false)
		hPin.Settle()
		if hPin.FocusedNode() == btn.NodeID {
			t.Fatal("collapsing ancestor did not unmount pinned focused child")
		}
	})
}

func TestTreeNilBuilderInvalidParamsAndUnmount(t *testing.T) {
	t.Parallel()

	t.Run("nil_builder_and_invalid_params", func(t *testing.T) {
		t.Parallel()
		var nilTree *widgets.TreeElement[string]
		if got := nilTree.
			RowHeight(20).
			RowHeightAt(func(string) float32 { return 20 }).
			DataVersion(1).
			Overscan(2).
			Indent(8).
			Controller(nil).
			ScrollbarVisibility(core.ScrollbarVisibilityAutomatic).
			ScrollChain(core.ScrollChainContain).
			OnScroll(nil).
			Expanded(nil).
			DefaultExpanded("a").
			OnExpand(nil).
			ExpandOnDoubleClick(true).
			SelectionMode(widgets.SelectionModeSingle).
			Selection(widgets.SelectionNone()).
			DefaultSelection(widgets.SelectionNone()).
			OnSelectionChange(nil).
			ItemDisabled(nil).
			Dividers(true).
			Gap(4).
			Empty(nil).
			RowStyle(core.PartStyle{}).
			Focusable(true).
			Typeahead(nil).
			OnActivate(nil).
			OnKeyDown(nil).
			OnContextMenu(nil).
			OnItemContextMenu(nil).
			Role(core.RoleTree).
			Label("nil").
			Disabled(true).
			Style(core.Style{}).
			Paint(core.PaintBindings{}).
			Ref(nil).
			Private().
			ID("nil").
			ScopeID("s").
			Key("k").
			GlobalKey(core.GlobalKey{}).
			Element(); got != nil {
			t.Fatalf("nil TreeElement.Element()=%v want nil", got)
		}

		// TreeOf with nil key/children, nil row renderer, invalid float params, unknown SelectionMode.
		nan := float32(math.NaN())
		inf := float32(math.Inf(1))
		negInf := float32(math.Inf(-1))
		model := widgets.TreeOf([]string{"a"}, nil, nil)
		el := widgets.Tree(model, nil).ID("tree").
			RowHeight(nan).
			RowHeightAt(func(string) float32 { return negInf }).
			Indent(inf).
			Gap(-5).
			SelectionMode(widgets.SelectionMode(99)).
			Element()
		h := treeHost(t, el, 160)
		if cnt, ok := treeRootNode(t, h).Count(); !ok || cnt != 1 {
			t.Fatalf("degraded tree count=%d,%v want 1,true", cnt, ok)
		}

		// Exercise remaining builder identity/scroll/visual options on a live tree.
		var scrolledY float32
		scrolled := false
		gk := core.NewGlobalKey()
		live := widgets.Tree(newCountingModel(
			itemNode("x0"), itemNode("x1"), itemNode("x2"), itemNode("x3"), itemNode("x4"),
		), treeRowText).
			ID("tree").
			ScopeID("sc").
			Key("tree-k").
			GlobalKey(gk).
			Role(core.RoleTree).
			Overscan(3).
			ScrollbarVisibility(core.ScrollbarVisibilityAutomatic).
			ScrollChain(core.ScrollChainContain).
			OnScroll(func(_ *core.Cx, info core.ScrollInfo) {
				scrolled = true
				scrolledY = info.Offset.Y
			}).
			Paint(core.PaintBindings{}).
			Private().
			Focusable(false).
			RowHeight(30).
			Element()
		hLive := treeHost(t, live, 50)
		hLive.Scroll(50, 25, 0, 20)
		rootLive, ok := hLive.Find("sc/tree")
		if !ok || rootLive.HasAction("focus") {
			t.Fatalf("scoped non-focusable tree ok=%v focusable=%v", ok, rootLive.HasAction("focus"))
		}
		if !scrolled || scrolledY <= 0 {
			t.Fatalf("OnScroll not invoked with positive offset: scrolled=%v y=%v", scrolled, scrolledY)
		}
	})

	t.Run("unmount_cleans_typeahead_timer", func(t *testing.T) {
		t.Parallel()
		show := core.NewState(true)
		m := newCountingModel(itemNode("alpha"), itemNode("beta"))
		h := treeHost(t, core.Func(func(cx *core.Cx) core.Element {
			if !show.Get(cx) {
				return core.Text("gone")
			}
			return widgets.Tree(m, treeRowText).ID("tree").RowHeight(28).
				Typeahead(func(it *treeItem) string { return it.label }).Element()
		}), 160)
		focusTree(t, h)
		h.Press("b")
		show.Set(false)
		h.Settle()
		h.Advance(time.Second)
	})
}

func makeBenchmarkTreeModel() *countingTreeModel {
	const total = 10000
	roots := make([]*treeItem, 100)
	perRoot := total/100 - 1
	for i := range roots {
		kids := make([]*treeItem, perRoot)
		for j := range kids {
			kids[j] = itemNode(fmt.Sprintf("r%d-c%d", i, j))
		}
		roots[i] = itemNode(fmt.Sprintf("r%d", i), kids...)
	}
	return newCountingModel(roots...)
}

func BenchmarkTreeFlatten10k(b *testing.B) {
	m := makeBenchmarkTreeModel()
	openAll := core.NewState(false)
	h := dev.NewHeadless(core.Func(func(cx *core.Cx) core.Element {
		open := openAll.Get(cx)
		return widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
			return core.Text(it.label)
		}).ID("tree").RowHeight(28).Expanded(func(string) bool { return open }).Element()
	}), dev.WithSize(320, 480), dev.WithManualClock(), dev.WithVerifyIncremental(false))
	defer h.Close()

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		openAll.Set(i%2 == 0)
		h.Frame()
	}
}

func BenchmarkTreeSteadyScroll10k(b *testing.B) {
	m := makeBenchmarkTreeModel()
	h := dev.NewHeadless(widgets.Tree(m, func(_ *core.Cx, it *treeItem) core.Element {
		return core.Text(it.label)
	}).ID("tree").RowHeight(28).Expanded(func(string) bool { return true }).Element(),
		dev.WithSize(320, 480), dev.WithManualClock(), dev.WithVerifyIncremental(false))
	defer h.Close()

	// Warm scene double buffer.
	for range 3 {
		h.SendWheel(core.WheelEvent{Position: core.Point{X: 160, Y: 240}, Delta: core.Point{Y: 6}})
		h.Frame()
		h.SendWheel(core.WheelEvent{Position: core.Point{X: 160, Y: 240}, Delta: core.Point{Y: -6}})
		h.Frame()
	}

	b.ReportAllocs()
	b.ResetTimer()
	var step float32 = 4
	for range b.N {
		h.SendWheel(core.WheelEvent{Position: core.Point{X: 160, Y: 240}, Delta: core.Point{Y: step}})
		h.Frame()
		step = -step
	}
}
