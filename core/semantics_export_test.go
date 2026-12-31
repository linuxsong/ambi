package core

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
)

func TestSemNodeHandleIteratorsAndString(t *testing.T) {
	t.Parallel()

	// Zero SemNode and nil SemanticTree are completely safe.
	var zero SemNode
	if zero.Valid() || zero.NodeID() != 0 || zero.ID() != "" || zero.Role() != RoleNone ||
		zero.Label() != "" || zero.Value() != "" || zero.ValueText() != "" ||
		zero.Description() != "" || zero.Placeholder() != "" ||
		zero.Bounds() != (Rect{}) || zero.Checked() != TriStateUnset ||
		zero.HasPopup() != PopupNone || zero.ActiveDescendantID() != "" ||
		zero.Orientation() != OrientationUnset || zero.SortDirection() != SortNone ||
		zero.Live() != LiveUnset || zero.LiveAtomic() || zero.Level() != 0 ||
		zero.Disabled() || zero.ReadOnly() || zero.Required() || zero.Invalid() ||
		zero.Focused() || zero.Selected() || zero.Secure() || zero.Modal() ||
		zero.Busy() || zero.Private() || zero.Multiselectable() ||
		zero.ActionCount() != 0 || zero.Action(0) != "" || zero.HasAction("activate") ||
		zero.ChildCount() != 0 || zero.Child(0).Valid() || zero.String() != "" {
		t.Fatal("zero SemNode returned unexpected non-zero value")
	}
	if _, _, ok := zero.Range(); ok {
		t.Fatal("zero SemNode.Range must be false")
	}
	if _, ok := zero.Expanded(); ok {
		t.Fatal("zero SemNode.Expanded must be false")
	}
	if _, ok := zero.Index(); ok {
		t.Fatal("zero SemNode.Index must be false")
	}
	if _, ok := zero.Count(); ok {
		t.Fatal("zero SemNode.Count must be false")
	}
	if _, ok := zero.RowIndex(); ok {
		t.Fatal("zero SemNode.RowIndex must be false")
	}
	if _, ok := zero.ColumnIndex(); ok {
		t.Fatal("zero SemNode.ColumnIndex must be false")
	}
	if _, ok := zero.RowCount(); ok {
		t.Fatal("zero SemNode.RowCount must be false")
	}
	if _, ok := zero.ColumnCount(); ok {
		t.Fatal("zero SemNode.ColumnCount must be false")
	}
	if _, ok := zero.Find("anything"); ok {
		t.Fatal("zero SemNode.Find must be false")
	}
	for range zero.Actions() {
		t.Fatal("zero SemNode.Actions must yield nothing")
	}
	for range zero.Children() {
		t.Fatal("zero SemNode.Children must yield nothing")
	}
	for range zero.Descendants() {
		t.Fatal("zero SemNode.Descendants must yield nothing")
	}
	var nilTree *SemanticTree
	if nilTree.Root().Valid() || nilTree.Rev() != 0 || nilTree.String() != "" || nilTree.Redacted() != nil {
		t.Fatal("nil SemanticTree returned unexpected non-zero value")
	}
	if _, ok := nilTree.Find("x"); ok {
		t.Fatal("nil SemanticTree.Find must be false")
	}

	optRef := NewRef()
	fullSem := NewSemantics().
		Role(RoleComboBox).
		Label("Search").
		Value("go").
		ValueText("Go language").
		Description("Filter items").
		Placeholder("Type...").
		Range(0, 10).
		Checked(TriStateMixed).
		Expanded(true).
		HasPopup(PopupListbox).
		ActiveDescendant(optRef).
		Orientation(OrientationVertical).
		SortDirection(SortAscending).
		Live(LivePolite).
		LiveAtomic(true).
		Level(2).
		Required(true).
		Invalid(true).
		Selected(true).
		Modal(true).
		Multiselectable(true).
		Index(1).
		Count(4).
		RowIndex(2).
		ColumnIndex(3).
		RowCount(5).
		ColumnCount(6).
		OnActivate(func(*Cx) {}).
		OnSetValue(func(*Cx, string) bool { return true }).
		OnIncrement(func(*Cx) {}).
		OnDecrement(func(*Cx) {}).
		OnExpand(func(*Cx, bool) {}).
		Build()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:  320,
		Height: 240,
		Root: Column(
			WithSemantics(fullSem, OnContextMenu(func(*Cx, ContextMenuEvent) bool { return true },
				Div().ID("combo").Focusable(true).Private().Style(NewStyle().Width(120).Height(30).Build()),
			)),
			WithSemantics(NewSemantics().Role(RoleOption).Label("OptA").Build(),
				Div().ID("opt-a").Ref(optRef).Style(NewStyle().Width(100).Height(24).Build()),
			),
		),
	})
	defer hc.Close()

	st := hc.win.pipeline.tree.sem.tree
	if st == nil || st.Root().Role() != RoleWindow || st.Rev() == 0 {
		t.Fatalf("unexpected SemanticTree root/rev: %+v", st)
	}
	if _, ok := st.Find(""); ok {
		t.Fatal("SemanticTree.Find(\"\") must always return false")
	}
	if _, ok := st.Root().Find(""); ok {
		t.Fatal("SemNode.Find(\"\") must always return false")
	}
	combo, ok := st.Find("combo")
	if !ok || !combo.Valid() || !combo.NodeID().Valid() || combo.ID() != "combo" {
		t.Fatalf("Find(combo) failed: ok=%v", ok)
	}
	if bySub, ok2 := st.Root().Find("combo"); !ok2 || bySub != combo {
		t.Fatalf("Root().Find(combo) mismatch: %v", ok2)
	}
	if selfFound, okSelf := combo.Find("combo"); !okSelf || selfFound != combo {
		t.Fatal("combo.Find(combo) must find self")
	}
	if combo.Role() != RoleComboBox || combo.Label() != "Search" || combo.Value() != "go" ||
		combo.ValueText() != "Go language" || combo.Description() != "Filter items" ||
		combo.Placeholder() != "Type..." || combo.ActiveDescendantID() != "opt-a" ||
		combo.Checked() != TriStateMixed || combo.HasPopup() != PopupListbox ||
		combo.Orientation() != OrientationVertical || combo.SortDirection() != SortAscending ||
		combo.Live() != LivePolite || !combo.LiveAtomic() || combo.Level() != 2 ||
		!combo.Required() || !combo.Invalid() || !combo.Selected() || !combo.Modal() ||
		!combo.Multiselectable() || !combo.Private() || combo.Disabled() || combo.ReadOnly() ||
		combo.Focused() || combo.Secure() || combo.Busy() {
		t.Fatalf("combo scalar/flag mismatch: %s", combo.String())
	}
	if minV, maxV, okR := combo.Range(); !okR || minV != 0 || maxV != 10 {
		t.Fatalf("Range = (%v,%v,%v)", minV, maxV, okR)
	}
	if exp, okE := combo.Expanded(); !okE || !exp {
		t.Fatalf("Expanded = (%v,%v)", exp, okE)
	}
	if v, okI := combo.Index(); !okI || v != 1 {
		t.Fatalf("Index = (%d,%v)", v, okI)
	}
	if v, okC := combo.Count(); !okC || v != 4 {
		t.Fatalf("Count = (%d,%v)", v, okC)
	}
	if v, okRI := combo.RowIndex(); !okRI || v != 2 {
		t.Fatalf("RowIndex = (%d,%v)", v, okRI)
	}
	if v, okCI := combo.ColumnIndex(); !okCI || v != 3 {
		t.Fatalf("ColumnIndex = (%d,%v)", v, okCI)
	}
	if v, okRC := combo.RowCount(); !okRC || v != 5 {
		t.Fatalf("RowCount = (%d,%v)", v, okRC)
	}
	if v, okCC := combo.ColumnCount(); !okCC || v != 6 {
		t.Fatalf("ColumnCount = (%d,%v)", v, okCC)
	}
	if combo.Bounds().Width != 120 || combo.Bounds().Height != 30 {
		t.Fatalf("combo Bounds = %+v", combo.Bounds())
	}

	// Actions indexing, bounds checks, HasAction, and early-break iter.Seq.
	if combo.ActionCount() != 8 || combo.Action(-1) != "" || combo.Action(99) != "" ||
		!combo.HasAction("activate") || !combo.HasAction("context_menu") || combo.HasAction("toggle") || combo.HasAction("unknown") {
		t.Fatalf("combo actions mismatch: count=%d first=%q", combo.ActionCount(), combo.Action(0))
	}
	var firstTwoActs []string
	for a := range combo.Actions() {
		firstTwoActs = append(firstTwoActs, a)
		if len(firstTwoActs) == 2 {
			break
		}
	}
	if !slices.Equal(firstTwoActs, []string{"activate", "focus"}) {
		t.Fatalf("early-break Actions() = %v, want [activate focus]", firstTwoActs)
	}

	// Children / Descendants indexing and early break.
	root := st.Root()
	if root.ChildCount() != 2 || root.Child(-1).Valid() || root.Child(99).Valid() || root.Child(0) != combo {
		t.Fatalf("root children mismatch: count=%d", root.ChildCount())
	}
	childVisits := 0
	for range root.Children() {
		childVisits++
		break
	}
	if childVisits != 1 {
		t.Fatalf("Children early break visited %d", childVisits)
	}
	descVisits := 0
	for range root.Descendants() {
		descVisits++
		break
	}
	if descVisits != 1 {
		t.Fatalf("Descendants early break visited %d", descVisits)
	}
	if !strings.Contains(st.String(), "combobox#combo") || !strings.Contains(combo.String(), "private") {
		t.Fatalf("String() output missing expected tokens: %s", st.String())
	}
}

func TestSemanticTreePointerSharingBoundsRevAndActiveDescendant(t *testing.T) {
	t.Parallel()

	leftLabel := NewState("Left-1")
	leftW := NewState(float32(80))
	targetID := NewState("opt-1")
	targetHidden := NewState(false)
	targetMounted := NewState(true)
	useSecondRef := NewState(false)
	showOvTarget := NewState(false)
	refA := NewRef()
	refB := NewRef()

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			curRef := refA
			if useSecondRef.Get(cx) {
				curRef = refB
			}
			var targetEl Element
			if targetMounted.Get(cx) {
				st := NewStyle().Width(60).Height(20)
				if targetHidden.Get(cx) {
					st.Hidden(true)
				}
				targetEl = WithSemantics(NewSemantics().Role(RoleOption).Label("Opt").Build(),
					Div().ID(targetID.Get(cx)).Ref(refA).Style(st.Build()),
				)
			}
			var ovEl Element
			if showOvTarget.Get(cx) {
				ovEl = Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 100},
					Content: func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleOption).Label("OvOpt").Build(),
							Div().ID("ov-opt").Ref(refB).Style(NewStyle().Width(60).Height(20).Build()),
						)
					},
				})
			}
			return Column(
				// Left sibling changes label & width.
				WithSemantics(NewSemantics().Role(RoleButton).Label(leftLabel.Get(cx)).Build(),
					Div().ID("left").Style(NewStyle().Width(leftW.Get(cx)).Height(30).Build()),
				),
				// Right sibling is completely unchanged; must share SemNode and *AXNode pointers.
				WithSemantics(NewSemantics().Role(RoleButton).Label("Right").Build(),
					Div().ID("right").Style(NewStyle().Width(80).Height(30).Build()),
				),
				// Nested ActiveDescendant inside un-dirty anonymous container + transparent Func host.
				Div(
					Func(func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(curRef).Build(),
							Div().ID("combo-ad").Style(NewStyle().Width(80).Height(24).Build()),
						)
					}),
				),
				targetEl,
				ovEl,
			)
		}),
	})
	defer hc.Close()

	// Enable AX export before mutation to test both SemNode and *platform.AXNode pointer sharing.
	ax1 := hc.win.pipeline.tree.ensureAXExported()
	st1 := hc.win.pipeline.tree.sem.tree
	oldRight, _ := st1.Find("right")
	var oldRightAX *platform.AXNode
	for _, ch := range ax1.Children {
		if ch.ID == "right" {
			oldRightAX = ch
		}
	}
	if oldRightAX == nil {
		t.Fatal("missing right AXNode")
	}
	rev1 := st1.Rev()

	// 1. Mutate left label -> right sibling shares SemNode and *AXNode pointers; old snapshot immutable; Rev increments.
	leftLabel.Set("Left-2")
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after label change: %v", err)
	}
	st2 := hc.win.pipeline.tree.sem.tree
	if st2.Rev() != rev1+1 {
		t.Fatalf("Rev after label change = %d, want %d", st2.Rev(), rev1+1)
	}
	if oldLeft, _ := st1.Find("left"); oldLeft.Label() != "Left-1" {
		t.Fatalf("old SemanticTree snapshot mutated: %q", oldLeft.Label())
	}
	newRight, _ := st2.Find("right")
	if newRight != oldRight {
		t.Fatal("unchanged right sibling did not share SemNode pointer")
	}
	ax2 := hc.win.pipeline.tree.sem.axRoot
	var newRightAX *platform.AXNode
	for _, ch := range ax2.Children {
		if ch.ID == "right" {
			newRightAX = ch
		}
	}
	if newRightAX != oldRightAX {
		t.Fatal("unchanged right sibling did not share *platform.AXNode pointer")
	}

	// 2. Pure bounds change keeps Rev constant while updating Bounds and axHash.
	revBeforeBounds := st2.Rev()
	axHashBefore := hc.win.pipeline.tree.sem.axHash
	leftW.Set(140)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after bounds change: %v", err)
	}
	st3 := hc.win.pipeline.tree.sem.tree
	if st3.Rev() != revBeforeBounds {
		t.Fatalf("pure Bounds change bumped Rev: %d -> %d", revBeforeBounds, st3.Rev())
	}
	if leftN, _ := st3.Find("left"); leftN.Bounds().Width != 140 {
		t.Fatalf("left Bounds.Width = %v, want 140", leftN.Bounds().Width)
	}
	if hc.win.pipeline.tree.sem.axHash == axHashBefore {
		t.Fatal("pure Bounds change must update axHash")
	}

	// 3. ActiveDescendant nested in clean container penetrates on target ID rename, hide, unmount, and cross-overlay Ref swap.
	if ad, _ := st3.Find("combo-ad"); ad.ActiveDescendantID() != "opt-1" {
		t.Fatalf("initial ActiveDescendantID = %q, want opt-1", ad.ActiveDescendantID())
	}
	targetID.Set("opt-renamed")
	hc.Settle()
	if ad, _ := hc.win.pipeline.tree.sem.tree.Find("combo-ad"); ad.ActiveDescendantID() != "opt-renamed" {
		t.Fatalf("renamed target ActiveDescendantID = %q, want opt-renamed", ad.ActiveDescendantID())
	}
	targetHidden.Set(true)
	hc.Settle()
	if ad, _ := hc.win.pipeline.tree.sem.tree.Find("combo-ad"); ad.ActiveDescendantID() != "" {
		t.Fatalf("hidden target ActiveDescendantID = %q, want empty", ad.ActiveDescendantID())
	}
	targetHidden.Set(false)
	hc.Settle()
	targetMounted.Set(false)
	hc.Settle()
	if ad, _ := hc.win.pipeline.tree.sem.tree.Find("combo-ad"); ad.ActiveDescendantID() != "" {
		t.Fatalf("unmounted target ActiveDescendantID = %q, want empty", ad.ActiveDescendantID())
	}
	showOvTarget.Set(true)
	useSecondRef.Set(true)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after cross-overlay ActiveDescendant: %v", err)
	}
	if ad, _ := hc.win.pipeline.tree.sem.tree.Find("combo-ad"); ad.ActiveDescendantID() != "ov-opt" {
		t.Fatalf("cross-overlay ActiveDescendantID = %q, want ov-opt", ad.ActiveDescendantID())
	}
}

func TestOverlaySemanticsIsolationOrderAndScope(t *testing.T) {
	t.Parallel()

	t.Run("ovDirtySemantics_cuts_off_subDirtyOverlay", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  400,
			Height: 300,
			Root: Column(
				Div().ID("main-btn").Style(NewStyle().Width(80).Height(30).Build()),
				Overlay(OverlaySpec{
					Position: &Point{X: 20, Y: 50},
					Content: func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleButton).Label("OvLabel1").Build(),
							Div().ID("ov-btn").Style(NewStyle().Width(80).Height(30).Build()),
						)
					},
				}),
			),
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		ovBtnID := tree.ids.semNodeByID["ov-btn"]
		ovBtn := tree.arena.resolve(ovBtnID)
		layoutsBefore := hc.Counters().Layouts

		// Directly mutate semantics label and mark dirtySemantics inside active overlay.
		ovBtn.cold.semantics.spec.label = "OvLabel2"
		tree.markDirty(ovBtn, dirtySemantics)
		if root := tree.rootNode(); root.dirty&subDirtyOverlay != 0 {
			t.Fatal("dirtySemantics inside overlay must NOT bubble subDirtyOverlay to main root")
		}
		if !tree.hasDirtyOverlaySemantics() {
			t.Fatal("expected hasDirtyOverlaySemantics() == true")
		}

		hc.Frame()
		if hc.Counters().Layouts != layoutsBefore {
			t.Fatalf("pure semantic update inside overlay triggered layout: %d -> %d", layoutsBefore, hc.Counters().Layouts)
		}
		if tree.hasDirtyOverlaySemantics() {
			t.Fatal("Phase 4b must clear ovDirtySemantics")
		}
		if sn, ok := tree.sem.tree.Find("ov-btn"); !ok || sn.Label() != "OvLabel2" {
			t.Fatalf("exported overlay label = (%v, %q), want OvLabel2", ok, sn.Label())
		}
	})

	t.Run("pure_order_swap_empty_visroot_host_id_and_scope", func(t *testing.T) {
		t.Parallel()
		swapped := NewState(false)
		hideVisRoot := NewState(false)
		showOverlays := NewState(true)
		hideHost := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			AllowDuplicateIDs:    true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				if !showOverlays.Get(cx) {
					return Div().ID("only-main")
				}
				ovA := WithID("host", WithScopeID("ov-scope", Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(ovCx *Cx) Element {
						st := NewStyle().Width(60).Height(20)
						if hideVisRoot.Get(ovCx) {
							st.Hidden(true)
						}
						return WithSemantics(NewSemantics().Role(RoleButton).Label("A").Build(),
							Div().ID("item").Style(st.Build()),
						)
					},
				})))
				ovB := WithScopeID("ov-scope", Overlay(OverlaySpec{
					Position: &Point{X: 100, Y: 10},
					Content: func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleButton).Label("B").Build(),
							Div().ID("item").Style(NewStyle().Width(60).Height(20).Build()),
						)
					},
				}))
				var hiddenHostOv Element
				if hideHost.Get(cx) {
					hiddenHostOv = Div().Style(NewStyle().Hidden(true).Build()).Children(
						Overlay(OverlaySpec{
							Position: &Point{X: 200, Y: 10},
							Content: func(*Cx) Element {
								return Div().ID("never-visible")
							},
						}),
					)
				}
				if swapped.Get(cx) {
					return Column(Div().ID("host"), ovB, ovA, hiddenHostOv)
				}
				return Column(Div().ID("host"), ovA, ovB, hiddenHostOv)
			}),
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		// Overlay host carrying .ID("host") must never enter Track B or steal main tree's bare "host".
		if sn, ok := tree.sem.tree.Find("host"); !ok || tree.arena.resolve(sn.NodeID()).isOverlayHost() {
			t.Fatal("Track B must exclude kindOverlay host itself")
		}
		// computeOverlayInheritedScope includes ovNode's own WithScopeID("ov-scope").
		first, ok1 := tree.sem.tree.Find("ov-scope/item")
		second, ok2 := tree.sem.tree.Find("ov-scope/item#2")
		if !ok1 || !ok2 || first.Label() != "A" || second.Label() != "B" {
			t.Fatalf("initial overlay order: first=(%v,%q) second=(%v,%q)", ok1, first.Label(), ok2, second.Label())
		}

		// Pure overlay reorder [A, B] -> [B, A] flips Track B IDs and RoleWindow child order.
		swapped.Set(true)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after overlay swap: %v", err)
		}
		first, _ = tree.sem.tree.Find("ov-scope/item")
		second, _ = tree.sem.tree.Find("ov-scope/item#2")
		if first.Label() != "B" || second.Label() != "A" {
			t.Fatalf("reordered overlay IDs failed to flip: first=%q second=%q", first.Label(), second.Label())
		}

		// Hiding overlay content hits visRoot == nil (clearOverlaySubtreeBounds + ovDirtySemantics).
		hideVisRoot.Set(true)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after empty visRoot: %v", err)
		}
		if _, ok := tree.sem.tree.Find("ov-scope/item#2"); ok {
			t.Fatal("hidden overlay visRoot must disappear from SemanticTree")
		}
		hideVisRoot.Set(false)
		hc.Settle()

		// Hidden inactive overlay host must ignore ovDirtySemantics writes and settle cleanly.
		hideHost.Set(true)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental with hidden overlay host: %v", err)
		}
		root := tree.rootNode()
		hiddenContainer := root.children[len(root.children)-1]
		if hiddenOv := hiddenContainer.children[0]; hiddenOv.isOverlayHost() {
			tree.markSemanticsDirtyOnly(hiddenOv)
			if hiddenOv.overlayCold().ovDirty&ovDirtySemantics != 0 {
				t.Fatal("inactive/hidden overlay host must not record ovDirtySemantics")
			}
		}

		// Removing all overlays hits publishOverlayOrder empty branch and converges.
		showOverlays.Set(false)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after clearing overlays: %v", err)
		}
		if _, ok := tree.sem.tree.Find("ov-scope/item"); ok {
			t.Fatal("removed overlay entries must not remain in SemanticTree")
		}
	})
}

func TestDualTrackIDIndexAndBidirectionalDiff(t *testing.T) {
	t.Parallel()

	stealID := NewState(false)
	scopeName := NewState("s1")
	excludeChild := NewState(false)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		AllowDuplicateIDs:    true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			var thief Element
			if stealID.Get(cx) {
				thief = Div().ID("del").Style(NewStyle().Width(20).Height(20).Build())
			}
			wrapSem := NewSemantics().Role(RoleGroup).ExcludeDescendants(excludeChild.Get(cx)).Build()
			return Column(
				thief,
				Div().ID("del").Style(NewStyle().Width(20).Height(20).Build()),
				Div().ID("del#2").Style(NewStyle().Width(20).Height(20).Build()),
				Div().ID("ghost").Style(NewStyle().Width(30).Height(30).Opacity(0).Build()),
				WithScopeID(scopeName.Get(cx), Div().ID("scoped")),
				Each([]string{"a/b", "100%"}, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
					return Text(s).ID("row")
				}),
				WithSemantics(wrapSem, Div().ID("box").Children(Div().ID("inner-alive"))),
			)
		}),
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	// Track A keeps "ghost" (Opacity 0) for Inspect/HitTest, while Track B excludes it.
	if _, err := tree.lookupByID("ghost"); err != nil {
		t.Fatalf("Track A must retain Opacity(0) ghost node: %v", err)
	}
	if _, ok := tree.sem.tree.Find("ghost"); ok {
		t.Fatal("Track B / SemanticTree must exclude Opacity(0) ghost node")
	}
	// Each row escaping '/' -> '%2F' and '%' -> '%25'.
	if _, ok := tree.sem.tree.Find("a%2Fb/row"); !ok {
		t.Fatal("expected escaped Each ID a%2Fb/row")
	}
	if _, ok := tree.sem.tree.Find("100%25/row"); !ok {
		t.Fatal("expected escaped Each ID 100%25/row")
	}

	// Distant sibling steals "del", pushing existing "del" past literal "del#2" to "del#3".
	stealID.Set(true)
	scopeName.Set("s2")
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after steal + scope rename: %v", err)
	}
	if _, ok := tree.sem.tree.Find("del#3"); !ok {
		t.Fatal("expected disambiguated del#3 dodging literal del#2")
	}
	if _, ok := tree.sem.tree.Find("s2/scoped"); !ok {
		t.Fatal("expected updated scope ID s2/scoped")
	}

	// ExcludeDescendants removes still-alive "inner-alive" from Track B (hits reverse bidirectional diff branch).
	excludeChild.Set(true)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after ExcludeDescendants reverse diff: %v", err)
	}
	if _, ok := tree.sem.tree.Find("inner-alive"); ok {
		t.Fatal("inner-alive must be excluded after ExcludeDescendants(true)")
	}
	// Re-enable to verify zero stale cache on splice/restore.
	excludeChild.Set(false)
	hc.Settle()
	if _, ok := tree.sem.tree.Find("inner-alive"); !ok {
		t.Fatal("inner-alive must reappear after ExcludeDescendants(false)")
	}
}

func TestClearPrunedSemanticsDirtyCollectTextAndLiveRegions(t *testing.T) {
	t.Parallel()

	hideSpliced := NewState(false)
	btnText := NewState("Save")
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			splicedStyle := NewStyle()
			if hideSpliced.Get(cx) {
				splicedStyle.Hidden(true)
			}
			return Column(
				// Opacity(0) main container hosting an active Overlay: semPruneLocal must NOT prune overlay.
				Div().Style(NewStyle().Opacity(0).Build()).Children(
					Div().ID("pruned-local"),
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content: func(*Cx) Element {
							return WithSemantics(NewSemantics().Role(RoleButton).Label("StillAlive").Build(), Div().ID("ov-alive"))
						},
					}),
				),
				// Anonymous spliced container hidden then restored.
				Div().Style(splicedStyle.Build()).Children(
					Div(WithSemantics(NewSemantics().Role(RoleButton).Label("Nested").Build(), Div().ID("spliced-child"))),
				),
				// collectText multi-part, transparent Func child, explicit Text Label override, private lift, boundaries, ExcludeDescendants, and inLabelScope.
				// Fixed width/height ensures mutating anonymous child text marks only subDirtySemantics (not dirtySemantics) on btn-collect.
				WithSemantics(NewSemantics().Role(RoleButton).Build(), Div().ID("btn-collect").Style(NewStyle().Width(240).Height(30).Build()).Children(
					Func(func(innerCx *Cx) Element { return Text(btnText.Get(innerCx)) }),
					WithSemantics(NewSemantics().Label("Override").Build(), Text("RawIgnored")),
					Text("Secret").Private(),
					Text("Hidden").Style(NewStyle().Hidden(true).Build()),
					Text("ZeroOp").Style(NewStyle().Opacity(0).Build()),
					WithSemantics(NewSemantics().Hidden(true).Build(), Text("SemHidden")),
					WithSemantics(NewSemantics().Role(RoleParagraph).Build(), Text("DocBoundary")),
					WithSemantics(NewSemantics().ExcludeDescendants(true).Build(), Div(Text("ExcludedChild"))),
					Overlay(OverlaySpec{
						Position: &Point{X: 200, Y: 10},
						Content:  func(*Cx) Element { return Text("OverlayTextNotCollected") },
					}),
					Text("NamedChild").ID("named-inside-btn"),
				)),
				// Live regions: RoleStatus default polite, RoleAlert default assertive, LiveOff blocks assertive, LiveAtomic propagates.
				WithSemantics(NewSemantics().Role(RoleStatus).Build(), Div().ID("st-live")),
				WithSemantics(NewSemantics().Role(RoleAlert).LiveAtomic(true).Build(), Div().ID("al-live")),
				WithSemantics(NewSemantics().Role(RoleAlert).Live(LiveOff).Build(), Div().ID("al-off")),
			)
		}),
	})
	defer hc.Close()

	st := hc.win.pipeline.tree.sem.tree
	if _, ok := st.Find("pruned-local"); ok {
		t.Fatal("Opacity(0) node must be pruned")
	}
	if ovAlive, ok := st.Find("ov-alive"); !ok || ovAlive.Label() != "StillAlive" {
		t.Fatalf("active overlay under Opacity(0) host must survive semPruneLocal: ok=%v", ok)
	}
	btn, ok := st.Find("btn-collect")
	if !ok {
		t.Fatal("missing btn-collect")
	}
	if btn.Label() != "Save Override Secret NamedChild" {
		t.Fatalf("collectText label = %q, want %q", btn.Label(), "Save Override Secret NamedChild")
	}
	if !btn.Private() {
		t.Fatal("private descendant text must lift Private() onto collecting button")
	}
	// Anonymous text children inside button are suppressed by inLabelScope, while named text & document boundary remain.
	foundNamed, foundDoc := false, false
	for d := range btn.Descendants() {
		if d.ID() == "named-inside-btn" {
			foundNamed = true
		}
		if d.Role() == RoleParagraph {
			foundDoc = true
		}
		if d.Role() == RoleText && d.ID() == "" && (d.Label() == "Save" || d.Label() == "Secret") {
			t.Fatalf("inLabelScope leaked anonymous label text child: %q", d.Label())
		}
	}
	if !foundNamed || !foundDoc {
		t.Fatalf("expected named child (%v) and document boundary (%v) inside btn-collect", foundNamed, foundDoc)
	}

	// Mutating anonymous text inside fixed-size button updates collected Label via subDirtySemantics (hits nodeUsesCollectText).
	btnText.Set("Done")
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after collected text change: %v", err)
	}
	if b2, _ := hc.win.pipeline.tree.sem.tree.Find("btn-collect"); b2.Label() != "Done Override Secret NamedChild" {
		t.Fatalf("updated collectText label = %q, want %q", b2.Label(), "Done Override Secret NamedChild")
	}

	// Live region defaults and LiveOff blocking.
	if n, _ := st.Find("st-live"); n.Live() != LivePolite {
		t.Fatalf("RoleStatus default live = %v, want LivePolite", n.Live())
	}
	if n, _ := st.Find("al-live"); n.Live() != LiveAssertive || !n.LiveAtomic() {
		t.Fatalf("RoleAlert live/atomic = (%v,%v), want (LiveAssertive,true)", n.Live(), n.LiveAtomic())
	}
	if n, _ := st.Find("al-off"); n.Live() != LiveOff {
		t.Fatalf("RoleAlert+LiveOff = %v, want LiveOff", n.Live())
	}

	// Hide spliced container then restore; verify zero stale cache and clean Settle.
	hideSpliced.Set(true)
	hc.Settle()
	if _, ok := hc.win.pipeline.tree.sem.tree.Find("spliced-child"); ok {
		t.Fatal("hidden spliced child must be pruned")
	}
	hideSpliced.Set(false)
	hc.Settle()
	if _, ok := hc.win.pipeline.tree.sem.tree.Find("spliced-child"); !ok {
		t.Fatal("restored spliced child must reappear")
	}
}

func TestPrivacyRedactedThreeTracksErrorBoundaryAndEnsureAX(t *testing.T) {
	t.Parallel()

	leftLabel := NewState("Pub-1")
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			return Column(
				WithSemantics(NewSemantics().Role(RoleButton).Label(leftLabel.Get(cx)).Build(), Div().ID("pub-left")),
				WithSemantics(NewSemantics().Role(RoleButton).Label("PubRight").Build(), Div().ID("pub-right")),
				WithSemantics(NewSemantics().
					Role(RoleSlider).
					Label("BankBalance").
					Value("9999").
					ValueText("$9,999").
					Description("SecretDesc").
					Placeholder("SecretPH").
					Range(0, 10000).
					Build(),
					Div().ID("priv").Private(),
				),
				WithSemantics(NewSemantics().Role(RoleWebView).Value("https://secret.example/token").Build(), Div().ID("wv")),
				WithSemantics(NewSemantics().Role(RoleTextField).Secure(true).Value("hunter2").ValueText("•••••••").
					OnSetValue(func(*Cx, string) bool { return true }).Build(),
					Div().ID("pwd-edit"),
				),
				WithSemantics(NewSemantics().Role(RoleTextField).Secure(true).ReadOnly(true).Value("hunter2").
					OnSetValue(func(*Cx, string) bool { return true }).Build(),
					Div().ID("pwd-ro"),
				),
				// ErrorBoundary fallback under Private ancestor marks flagRedacted & tc.redacted;
				// collectText must NOT leak redacted text into parent button's Label.
				Div().Private().Children(
					ErrorBoundary(
						func(*Cx) Element { panic("boom") },
						func(error, func()) Element {
							return WithSemantics(NewSemantics().Role(RoleButton).Build(),
								Div().ID("err-btn").Children(Text("PII-Fallback-Text")),
							)
						},
					),
				),
			)
		}),
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	// 1. VerifyReadOnly ensureAXExported performs temporary projection with ZERO writes to tree.sem.
	if tree.sem.axEnabled || tree.sem.axRoot != nil || tree.sem.axHash != 0 {
		t.Fatal("AX export must start disabled")
	}
	var roAX *platform.AXNode
	hc.app.withVerifyReadOnly(&verifyReadContext{app: hc.app}, func() {
		roAX = tree.ensureAXExported()
	})
	if roAX == nil || tree.sem.axEnabled || tree.sem.axRoot != nil || tree.sem.axHash != 0 {
		t.Fatal("VerifyReadOnly ensureAXExported must return projection without mutating tree.sem")
	}

	// 2. Normal ensureAXExported enables AX, backfills axRoot + axHash, preserves normal Private content,
	//    and immediately shares unchanged right sibling *AXNode on the next frame.
	ax1 := tree.ensureAXExported()
	if !tree.sem.axEnabled || tree.sem.axRoot == nil || tree.sem.axHash == 0 {
		t.Fatal("ensureAXExported failed to backfill axEnabled/axRoot/axHash")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after ensureAXExported: %v", err)
	}
	findAX := func(root *platform.AXNode, id string) *platform.AXNode {
		var walk func(*platform.AXNode) *platform.AXNode
		walk = func(n *platform.AXNode) *platform.AXNode {
			if n == nil {
				return nil
			}
			if n.ID == id {
				return n
			}
			for _, c := range n.Children {
				if f := walk(c); f != nil {
					return f
				}
			}
			return nil
		}
		return walk(root)
	}

	// Native OS screen reader AXNode MUST retain normal Private content (ADR-004:73).
	privAX := findAX(ax1, "priv")
	if privAX == nil || privAX.Label != "BankBalance" || privAX.Value != "9999" || privAX.Min == nil || *privAX.Max != 10000 {
		t.Fatalf("native AXNode must preserve normal Private content: %+v", privAX)
	}
	// Secure clears Value/ValueText in both SemanticTree and AXNode; editable Secure keeps "set_value", readOnly Secure drops it.
	pwdEditAX := findAX(ax1, "pwd-edit")
	pwdEditSem, _ := tree.sem.tree.Find("pwd-edit")
	if !pwdEditSem.Secure() || pwdEditSem.Value() != "" || pwdEditSem.ValueText() != "" || !pwdEditSem.HasAction("set_value") {
		t.Fatalf("editable Secure SemNode mismatch: val=%q vt=%q acts=%v", pwdEditSem.Value(), pwdEditSem.ValueText(), pwdEditSem.HasAction("set_value"))
	}
	if pwdEditAX == nil || !pwdEditAX.Secure || pwdEditAX.Value != "" || pwdEditAX.ValueText != "" || !slices.Contains(pwdEditAX.Actions, "set_value") {
		t.Fatalf("editable Secure AXNode mismatch: %+v", pwdEditAX)
	}
	pwdRoAX := findAX(ax1, "pwd-ro")
	if pwdRoAX == nil || !pwdRoAX.ReadOnly || slices.Contains(pwdRoAX.Actions, "set_value") {
		t.Fatalf("readOnly Secure AXNode must drop set_value: %+v", pwdRoAX)
	}
	// ErrorBoundary flagRedacted / tc.redacted must not leak into parent button Label in SemanticTree or AXNode.
	errBtnSem, _ := tree.sem.tree.Find("err-btn")
	errBtnAX := findAX(ax1, "err-btn")
	if errBtnSem.Label() != "" || errBtnAX == nil || errBtnAX.Label != "" {
		t.Fatalf("redacted ErrorBoundary fallback text leaked: sem=%q ax=%+v", errBtnSem.Label(), errBtnAX)
	}

	// 3. SemanticTree.Redacted() redacts Private & RoleWebView with independent byID and pointer-shared public sibling; safe under -race.
	st := tree.sem.tree
	origPubRight, _ := st.Find("pub-right")
	var wg sync.WaitGroup
	results := make([]*SemanticTree, 8)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rt := st.Redacted()
			results[idx] = rt
			_, _ = rt.Find("priv")
			_, _ = rt.Find("wv")
		}(i)
	}
	wg.Wait()
	rt := results[0]
	for i := 1; i < len(results); i++ {
		if results[i] != rt {
			t.Fatal("concurrent Redacted() returned distinct instances")
		}
	}
	if rt.Redacted() != rt {
		t.Fatal("Redacted().Redacted() must be idempotent")
	}
	redPriv, okP := rt.Find("priv")
	if !okP || !redPriv.Private() || redPriv.Label() != "" || redPriv.Value() != "" || redPriv.ValueText() != "" || redPriv.Description() != "" || redPriv.Placeholder() != "" {
		t.Fatalf("Redacted().Find(priv) leaked private data: %+v", redPriv.String())
	}
	if _, _, hasR := redPriv.Range(); hasR {
		t.Fatal("Redacted() must clear Private Range")
	}
	redWV, okW := rt.Find("wv")
	if !okW || redWV.Value() != "" {
		t.Fatalf("Redacted().Find(wv) leaked WebView value: %q", redWV.Value())
	}
	if redPubRight, _ := rt.Find("pub-right"); redPubRight != origPubRight {
		t.Fatal("Redacted() must share unchanged non-private sibling by pointer")
	}

	// WebView-only tree (no Private nodes) still sets needsRedaction == true.
	hcWV := newHeadlessCore(corebridge.HeadlessConfig{
		Root: WithSemantics(NewSemantics().Role(RoleWebView).Value("https://wv.local").Build(), Div().ID("wv-only")),
	})
	defer hcWV.Close()
	if got, _ := hcWV.win.pipeline.tree.sem.tree.Redacted().Find("wv-only"); got.Value() != "" {
		t.Fatalf("WebView-only Redacted() failed to clear Value: %q", got.Value())
	}

	// Fully anonymous tree (zero explicit IDs) with Private node exercises collectSemTreeNeedsRedaction.
	hcAnonPriv := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Column(
			Text("Public"),
			WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateFalse).Build(), Div()),
			WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateTrue).Build(), Div()),
			WithSemantics(NewSemantics().Role(RoleCheckbox).Checked(TriStateMixed).Build(), Div()),
			Text("HiddenSecret").Private(),
		),
	})
	defer hcAnonPriv.Close()
	if axAnon := hcAnonPriv.win.pipeline.tree.ensureAXExported(); axAnon == nil || len(axAnon.Children) != 5 ||
		axAnon.Children[1].Checked != 0 || axAnon.Children[2].Checked != 1 || axAnon.Children[3].Checked != 2 {
		t.Fatalf("anonymous TriState AXChecked mismatch: %+v", axAnon)
	}
	anonRed := hcAnonPriv.win.pipeline.tree.sem.tree.Redacted()
	if anonRed.Root().Child(4).Label() != "" || !anonRed.Root().Child(4).Private() {
		t.Fatalf("anonymous private node not redacted: %s", anonRed.Root().Child(4).String())
	}

	// Next frame after ensureAXExported backfills cache -> pub-right *AXNode is immediately pointer-shared.
	oldPubRightAX := findAX(ax1, "pub-right")
	leftLabel.Set("Pub-2")
	hc.Settle()
	if newPubRightAX := findAX(hc.win.pipeline.tree.sem.axRoot, "pub-right"); newPubRightAX != oldPubRightAX {
		t.Fatal("backfilled AX cache did not share unchanged sibling *platform.AXNode on next frame")
	}
}

func TestSemanticsR1RegressionsAndBranchCoverage(t *testing.T) {
	t.Parallel()

	t.Run("P1_1_anonymous_live_container_is_label_boundary", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: WithSemantics(NewSemantics().Role(RoleButton).Build(),
				Div().ID("outer-btn").Children(
					Text("ClickMe"),
					WithSemantics(NewSemantics().Live(LivePolite).Build(),
						Div(Text("LiveStatus")),
					),
				),
			),
		})
		defer hc.Close()

		btn, ok := hc.win.pipeline.tree.sem.tree.Find("outer-btn")
		if !ok {
			t.Fatal("missing outer-btn")
		}
		if btn.Label() != "ClickMe" {
			t.Fatalf("P1-1: button absorbed anonymous live container text: label=%q, want ClickMe", btn.Label())
		}
		foundLive, foundLiveText := false, false
		for d := range btn.Descendants() {
			if d.Live() == LivePolite && d.Role() == RoleGroup {
				foundLive = true
				for ch := range d.Children() {
					if ch.Role() == RoleText && ch.Label() == "LiveStatus" {
						foundLiveText = true
					}
				}
			}
		}
		if !foundLive || !foundLiveText {
			t.Fatalf("P1-1: anonymous live region lost its text (foundLive=%v foundLiveText=%v): %s", foundLive, foundLiveText, btn.String())
		}
	})

	t.Run("P1_2_zero_value_significant_semantics_toggle_oracle", func(t *testing.T) {
		t.Parallel()
		mode := NewState(0) // 0: Hidden(false) [spliced], 1: Hidden(false)+ReadOnly(false) [exported], 2: Description("") [exported]
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var sem Semantics
				switch mode.Get(cx) {
				case 0:
					sem = NewSemantics().Hidden(false).Build()
				case 1:
					sem = NewSemantics().Hidden(false).ReadOnly(false).Build()
				default:
					sem = NewSemantics().Description("").Build()
				}
				return Column(
					WithSemantics(sem, Div(Text("Leaf"))),
				)
			}),
		})
		defer hc.Close()

		// Mode 0: Hidden(false) has no significant semantics -> Div is spliced, Text("Leaf") is direct child of RoleWindow.
		if hc.win.pipeline.tree.sem.tree.Root().Child(0).Role() != RoleText {
			t.Fatalf("mode 0 expected spliced RoleText, got %q", hc.win.pipeline.tree.sem.tree.Root().Child(0).Role())
		}
		// Mode 0 -> 1: Hidden(false) -> Hidden(false).ReadOnly(false) must mark dirtySemantics & export RoleGroup.
		mode.Set(1)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-2 mode 0->1 VerifyIncremental: %v", err)
		}
		if hc.win.pipeline.tree.sem.tree.Root().Child(0).Role() != RoleGroup {
			t.Fatalf("mode 1 expected exported RoleGroup, got %q", hc.win.pipeline.tree.sem.tree.Root().Child(0).Role())
		}
		// Mode 1 -> 0: back to spliced.
		mode.Set(0)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-2 mode 1->0 VerifyIncremental: %v", err)
		}
		if hc.win.pipeline.tree.sem.tree.Root().Child(0).Role() != RoleText {
			t.Fatalf("mode 0 restored expected RoleText, got %q", hc.win.pipeline.tree.sem.tree.Root().Child(0).Role())
		}
		// Mode 0 -> 2: Hidden(false) -> Description("") exports RoleGroup.
		mode.Set(2)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-2 mode 0->2 VerifyIncremental: %v", err)
		}
		if hc.win.pipeline.tree.sem.tree.Root().Child(0).Role() != RoleGroup {
			t.Fatalf("mode 2 expected exported RoleGroup, got %q", hc.win.pipeline.tree.sem.tree.Root().Child(0).Role())
		}
	})

	t.Run("P1_3_overlay_transparent_host_bounds_dirty_semantics", func(t *testing.T) {
		t.Parallel()
		posX := NewState(float32(20))
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				x := posX.Get(cx)
				return Column(
					Overlay(OverlaySpec{
						Position: &Point{X: x, Y: 30},
						Content: func(*Cx) Element {
							return WithID("ov-dlg-host", WithSemantics(
								NewSemantics().Role(RoleDialog).Label("MovedDialog").ExcludeDescendants(true).Build(),
								Func(func(*Cx) Element {
									return Div().Style(NewStyle().Width(90).Height(40).Build())
								}),
							))
						},
					}),
				)
			}),
		})
		defer hc.Close()

		dlg1, ok := hc.win.pipeline.tree.sem.tree.Find("ov-dlg-host")
		if !ok || dlg1.Bounds().X != 20 {
			t.Fatalf("initial ov-dlg-host bounds = (%v, %+v), want X=20", ok, dlg1.Bounds())
		}
		posX.Set(150)
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("P1-3 VerifyIncremental after overlay host move: %v", err)
		}
		dlg2, _ := hc.win.pipeline.tree.sem.tree.Find("ov-dlg-host")
		if dlg2.Bounds().X != 150 {
			t.Fatalf("P1-3 updated ov-dlg-host bounds.X = %v, want 150", dlg2.Bounds().X)
		}
	})

	t.Run("P1_4_passthrough_flip_empty_root_skipPaint_and_empty_resize", func(t *testing.T) {
		t.Parallel()
		// 1. Dynamic PassThrough flip hits overlay.go:539-541 t.sem.dirty = true.
		pt := NewState(true)
		hcPT := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Overlay(OverlaySpec{
						Position:    &Point{X: 10, Y: 10},
						PassThrough: pt.Get(cx),
						Content: func(*Cx) Element {
							return Div().ID("pt-focus").Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
						},
					}),
				)
			}),
		})
		defer hcPT.Close()

		if n, _ := hcPT.win.pipeline.tree.sem.tree.Find("pt-focus"); n.HasAction("focus") {
			t.Fatal("PassThrough=true must suppress focus action")
		}
		pt.Set(false)
		hcPT.Settle()
		if err := hcPT.VerifyIncremental(); err != nil {
			t.Fatalf("PassThrough true->false VerifyIncremental: %v", err)
		}
		if n, _ := hcPT.win.pipeline.tree.sem.tree.Find("pt-focus"); !n.HasAction("focus") {
			t.Fatal("PassThrough=false must restore focus action")
		}
		pt.Set(true)
		hcPT.Settle()
		if err := hcPT.VerifyIncremental(); err != nil {
			t.Fatalf("PassThrough false->true VerifyIncremental: %v", err)
		}
		if n, _ := hcPT.win.pipeline.tree.sem.tree.Find("pt-focus"); n.HasAction("focus") {
			t.Fatal("PassThrough=true again must suppress focus action")
		}

		// 2. Non-empty root -> true nil root during skipPaint (PointerDown) + empty root Resize.
		//    Replacing pipeline.rootEl with nil and dirtying rootSub drives tree.root == 0 (overlay_phase.go:302).
		hcEmpty := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 Div().ID("non-empty").Style(NewStyle().Width(100).Height(40).Build()),
		})
		defer hcEmpty.Close()

		if _, ok := hcEmpty.win.pipeline.tree.sem.tree.Find("non-empty"); !ok {
			t.Fatal("expected initial non-empty node")
		}
		hcEmpty.win.pipeline.rootEl = nil
		hcEmpty.win.pipeline.tree.rootSub.state = computedDirty
		// Discrete PointerDown flushes logical tree with skipPaint=true (hits overlay_phase.go root==nil + skipPaint).
		hcEmpty.win.sendPointer(PointerEvent{
			Phase:     PointerDown,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Button:    PointerButtonPrimary,
			Buttons:   PointerButtonsPrimary,
			Position:  Point{X: 10, Y: 10},
		})
		if hcEmpty.win.pipeline.tree.rootNode() != nil {
			t.Fatal("expected true nil root after skipPaint transition")
		}
		if !hcEmpty.win.pipeline.tree.sem.dirty {
			t.Fatal("skipPaint transition to nil root must leave sem.dirty == true")
		}
		// Committed SemanticTree still reflects pre-skipPaint snapshot until full frame runs.
		if _, ok := hcEmpty.win.pipeline.tree.sem.tree.Find("non-empty"); !ok {
			t.Fatal("skipPaint must not overwrite committed SemanticTree before Phase 4b")
		}
		hcEmpty.win.sendPointer(PointerEvent{
			Phase:     PointerUp,
			Type:      PointerMouse,
			PointerID: MousePointerID,
			Button:    PointerButtonPrimary,
			Position:  Point{X: 10, Y: 10},
		})
		hcEmpty.Settle()
		if err := hcEmpty.VerifyIncremental(); err != nil {
			t.Fatalf("empty root after skipPaint VerifyIncremental: %v", err)
		}
		if hcEmpty.win.pipeline.tree.sem.tree.Root().ChildCount() != 0 {
			t.Fatalf("empty root childCount = %d, want 0", hcEmpty.win.pipeline.tree.sem.tree.Root().ChildCount())
		}

		// 3. Resize on empty root updates RoleWindow bounds via sem.dirty = true (headless.go:698-702).
		hcEmpty.Resize(800, 600, 1)
		if err := hcEmpty.VerifyIncremental(); err != nil {
			t.Fatalf("empty root Resize VerifyIncremental: %v", err)
		}
		gotB := hcEmpty.win.pipeline.tree.sem.tree.Root().Bounds()
		if gotB != (Rect{Width: 800, Height: 600}) {
			t.Fatalf("empty root Resize bounds = %+v, want 800x600", gotB)
		}
	})
}

func findAXByID(n *platform.AXNode, id string) *platform.AXNode {
	if n == nil || id == "" {
		return nil
	}
	if n.ID == id {
		return n
	}
	for _, ch := range n.Children {
		if found := findAXByID(ch, id); found != nil {
			return found
		}
	}
	return nil
}

func findSemByLabel(n SemNode, label string) (SemNode, bool) {
	if !n.Valid() {
		return SemNode{}, false
	}
	if n.Label() == label {
		return n, true
	}
	for d := range n.Descendants() {
		if d.Label() == label {
			return d, true
		}
	}
	return SemNode{}, false
}

func TestRedactSemNodeRareCOWDoesNotMutateOriginalAndPreservesGridCoords(t *testing.T) {
	t.Parallel()

	anonRef := NewRef()
	root := Column(
		// Private node with Range + zero-valued grid coordinates + Level.
		WithSemantics(
			NewSemantics().
				Role(RoleGridCell).
				Label("Secret cell").
				Value("top-secret").
				Description("Private desc").
				Placeholder("Private ph").
				Range(1, 10).
				Index(0).
				Count(5).
				RowIndex(0).
				ColumnIndex(0).
				RowCount(3).
				ColumnCount(4).
				Level(2).
				Build(),
			Div().ID("priv-grid").Private(),
		),
		// Private node with Range only (no coords, level == 0) must collapse rare to nil after redaction.
		WithSemantics(
			NewSemantics().Role(RoleSlider).Label("Secret slider").Range(2, 8).Build(),
			Div().ID("priv-range-only").Private(),
		),
		// Private node without any rare fields (rare == nil).
		WithSemantics(
			NewSemantics().Role(RoleTextField).Label("Secret input").Value("pwd").Build(),
			Div().ID("priv-no-rare").Private(),
		),
		// ActiveDescendant host pointing to an anonymous option so anonAXIDByNode is populated.
		WithSemantics(
			NewSemantics().Role(RoleComboBox).ActiveDescendant(anonRef).Build(),
			Div().ID("combo"),
		),
		WithSemantics(
			NewSemantics().Role(RoleOption).Label("AnonOpt").Build(),
			Div().Ref(anonRef),
		),
	)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	orig := hc.win.pipeline.tree.sem.tree
	if orig == nil || len(orig.anonAXIDByNode) != 1 {
		t.Fatalf("expected 1 anonAXIDByNode entry, got %+v", orig.anonAXIDByNode)
	}
	red := orig.Redacted()
	if red == orig {
		t.Fatal("expected Redacted() to return distinct redacted SemanticTree")
	}
	if !maps.Equal(red.anonAXIDByNode, orig.anonAXIDByNode) {
		t.Fatalf("Redacted() failed to preserve anonAXIDByNode: red=%+v orig=%+v", red.anonAXIDByNode, orig.anonAXIDByNode)
	}

	// Original node rare must remain unmutated.
	origGrid, ok := orig.Find("priv-grid")
	if !ok {
		t.Fatal("missing priv-grid in original tree")
	}
	if minV, maxV, has := origGrid.Range(); !has || minV != 1 || maxV != 10 {
		t.Fatalf("original priv-grid Range mutated: (%v, %v, %v)", minV, maxV, has)
	}

	// Redacted grid cell must strip range + text while preserving 0-valued Index/RowIndex/ColumnIndex + Level.
	redGrid, ok := red.Find("priv-grid")
	if !ok {
		t.Fatal("missing priv-grid in redacted tree")
	}
	if redGrid.n.rare == origGrid.n.rare {
		t.Fatal("COW violation: redacted priv-grid shares rare pointer with original")
	}
	if _, _, has := redGrid.Range(); has {
		t.Fatal("redacted priv-grid must clear Range")
	}
	if redGrid.Label() != "" || redGrid.Value() != "" || redGrid.Description() != "" || redGrid.Placeholder() != "" {
		t.Fatal("redacted priv-grid must clear sensitive strings")
	}
	if idx, ok := redGrid.Index(); !ok || idx != 0 {
		t.Fatalf("redacted Index() = (%d, %v), want (0, true)", idx, ok)
	}
	if cnt, ok := redGrid.Count(); !ok || cnt != 5 {
		t.Fatalf("redacted Count() = (%d, %v), want (5, true)", cnt, ok)
	}
	if rIdx, ok := redGrid.RowIndex(); !ok || rIdx != 0 {
		t.Fatalf("redacted RowIndex() = (%d, %v), want (0, true)", rIdx, ok)
	}
	if cIdx, ok := redGrid.ColumnIndex(); !ok || cIdx != 0 {
		t.Fatalf("redacted ColumnIndex() = (%d, %v), want (0, true)", cIdx, ok)
	}
	if rCnt, ok := redGrid.RowCount(); !ok || rCnt != 3 {
		t.Fatalf("redacted RowCount() = (%d, %v), want (3, true)", rCnt, ok)
	}
	if cCnt, ok := redGrid.ColumnCount(); !ok || cCnt != 4 {
		t.Fatalf("redacted ColumnCount() = (%d, %v), want (4, true)", cCnt, ok)
	}
	if redGrid.Level() != 2 {
		t.Fatalf("redacted Level() = %d, want 2", redGrid.Level())
	}

	// Range-only private node must drop rare to nil after redaction without mutating original.
	origRange, _ := orig.Find("priv-range-only")
	redRange, _ := red.Find("priv-range-only")
	if minV, maxV, has := origRange.Range(); !has || minV != 2 || maxV != 8 {
		t.Fatalf("original priv-range-only Range mutated: (%v, %v, %v)", minV, maxV, has)
	}
	if _, _, has := redRange.Range(); has || redRange.n.rare != nil {
		t.Fatalf("redacted priv-range-only must have nil rare, got rare=%+v has=%v", redRange.n.rare, has)
	}

	// Nil-rare private node stays nil-rare safely.
	redNoRare, _ := red.Find("priv-no-rare")
	if redNoRare.n.rare != nil || redNoRare.Value() != "" {
		t.Fatalf("redacted priv-no-rare unexpected state: rare=%+v val=%q", redNoRare.n.rare, redNoRare.Value())
	}

	// Build-time flagRedacted via ErrorBoundary fallback under Private ancestor:
	// Range-only node drops rare to nil; Range+Index(0) clears Range while preserving Index(0).
	ebRoot := Div().Private().Children(
		ErrorBoundary(
			func(*Cx) Element { panic("boom-redact") },
			func(error, func()) Element {
				return Column(
					WithSemantics(
						NewSemantics().Role(RoleSlider).Label("EB-RangeOnly").Range(5, 15).Build(),
						Div().ID("eb-range-only"),
					),
					WithSemantics(
						NewSemantics().Role(RoleGridCell).Label("EB-RangeAndIdx0").Range(5, 15).Index(0).Build(),
						Div().ID("eb-range-idx0"),
					),
				)
			},
		),
	)
	hcEB := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 ebRoot,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcEB.Close()

	ebTree := hcEB.win.pipeline.tree.sem.tree
	ebRangeOnly, ok := ebTree.Find("eb-range-only")
	if !ok {
		t.Fatal("missing eb-range-only in ErrorBoundary fallback")
	}
	if _, _, has := ebRangeOnly.Range(); has || ebRangeOnly.n.rare != nil || ebRangeOnly.Label() != "" {
		t.Fatalf("flagRedacted range-only node must clear Range/Label and nil rare: has=%v rare=%+v label=%q",
			has, ebRangeOnly.n.rare, ebRangeOnly.Label())
	}
	ebRangeIdx, ok := ebTree.Find("eb-range-idx0")
	if !ok {
		t.Fatal("missing eb-range-idx0 in ErrorBoundary fallback")
	}
	if _, _, has := ebRangeIdx.Range(); has {
		t.Fatal("flagRedacted Range+Index(0) node must clear Range")
	}
	if idx, ok := ebRangeIdx.Index(); !ok || idx != 0 || ebRangeIdx.n.rare == nil {
		t.Fatalf("flagRedacted Range+Index(0) node must preserve Index(0): idx=(%d,%v) rare=%+v", idx, ok, ebRangeIdx.n.rare)
	}
}

func TestAnonymousActiveDescendantCommittedAliasAndIncrementalCache(t *testing.T) {
	t.Run("zero conflict uses bare base alias, lazy ensureAXExported, SemNode.ID stays empty, and removal clears cache", func(t *testing.T) {
		optRef := NewRef()
		attachAD := NewState(true)
		root := Func(func(cx *Cx) Element {
			cb := NewSemantics().Role(RoleComboBox)
			if attachAD.Get(cx) {
				cb = cb.ActiveDescendant(optRef)
			}
			return Column(
				WithSemantics(cb.Build(), Div().ID("combo")),
				WithSemantics(NewSemantics().Role(RoleOption).Label("OptA").Build(), Div().Ref(optRef)),
			)
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		if tree.sem.axEnabled || tree.sem.axRoot != nil {
			t.Fatal("expected lazy AX export initially disabled")
		}
		optNodeID := tree.refs[optRef]
		wantAlias := anonActiveDescPrefix + tree.ids.pathByID[optNodeID]
		if strings.HasSuffix(wantAlias, "#2") {
			t.Fatalf("unexpected #2 suffix on zero-conflict path %q", wantAlias)
		}

		combo, ok := tree.sem.tree.Find("combo")
		if !ok || combo.ActiveDescendantID() != wantAlias {
			t.Fatalf("combo.ActiveDescendantID() = %q, want %q", combo.ActiveDescendantID(), wantAlias)
		}
		optSem, ok := findSemByLabel(tree.sem.tree.Root(), "OptA")
		if !ok || optSem.ID() != "" {
			t.Fatalf("anonymous target SemNode.ID() = %q, want empty", optSem.ID())
		}
		if _, found := tree.sem.tree.Find(wantAlias); found {
			t.Fatal("SemanticTree.Find must not index anonymous AX alias")
		}

		// Lazy ensureAXExported projects the committed anonAXIDByNode alias onto AXNode.ID.
		axRoot := tree.ensureAXExported()
		axOpt := findAXByID(axRoot, wantAlias)
		axCombo := findAXByID(axRoot, "combo")
		if axOpt == nil || axOpt.Label != "OptA" || axCombo == nil || axCombo.ActiveDescendantID != wantAlias {
			t.Fatalf("lazy AX projection mismatch: axOpt=%+v axCombo=%+v", axOpt, axCombo)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after lazy AX: %v", err)
		}

		// Detaching ActiveDescendant removes the alias and clears AXNode.ID in sem.cache.
		attachAD.Set(false)
		hc.Frame()
		if len(tree.sem.anonAXIDByNode) != 0 {
			t.Fatalf("expected empty anonAXIDByNode after detach, got %+v", tree.sem.anonAXIDByNode)
		}
		if findAXByID(tree.sem.axRoot, wantAlias) != nil {
			t.Fatal("stale anonymous AXNode.ID remained in axRoot after ActiveDescendant detach")
		}
	})

	t.Run("shared anon target deduplicates across multiple hosts and unrelated export reuses prevAnon map", func(t *testing.T) {
		optRef := NewRef()
		btnLabel := NewState("Before")
		root := Func(func(cx *Cx) Element {
			return Column(
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(optRef).Build(), Div().ID("host-a")),
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(optRef).Build(), Div().ID("host-b")),
				WithSemantics(NewSemantics().Role(RoleOption).Label("SharedOpt").Build(), Div().Ref(optRef)),
				WithSemantics(NewSemantics().Role(RoleButton).Label(btnLabel.Get(cx)).Build(), Div().ID("unrelated-btn")),
			)
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		_ = tree.ensureAXExported()
		if len(tree.sem.tree.anonAXIDByNode) != 1 {
			t.Fatalf("expected deduplicated 1 anon target, got %+v", tree.sem.tree.anonAXIDByNode)
		}
		hostA, _ := tree.sem.tree.Find("host-a")
		hostB, _ := tree.sem.tree.Find("host-b")
		if hostA.ActiveDescendantID() == "" || hostA.ActiveDescendantID() != hostB.ActiveDescendantID() {
			t.Fatalf("shared hosts alias mismatch: a=%q b=%q", hostA.ActiveDescendantID(), hostB.ActiveDescendantID())
		}
		alias := hostA.ActiveDescendantID()
		optSemBefore, _ := findSemByLabel(tree.sem.tree.Root(), "SharedOpt")
		optAXBefore := findAXByID(tree.sem.axRoot, alias)

		// Mutate an unrelated button's label: Phase 4b runs normally, hits maps.Equal(prevAnon, nextAnon) == true,
		// reuses prevAnon, and keeps the cached anonymous target SemNode & AXNode pointers intact.
		btnLabel.Set("After")
		hc.Frame()
		optSemAfter, _ := findSemByLabel(tree.sem.tree.Root(), "SharedOpt")
		optAXAfter := findAXByID(tree.sem.axRoot, alias)
		if optSemAfter != optSemBefore || optAXAfter != optAXBefore {
			t.Fatal("unrelated semantic export invalidated unchanged anonymous target cache")
		}
		btn, _ := tree.sem.tree.Find("unrelated-btn")
		if btn.Label() != "After" {
			t.Fatalf("unrelated button label = %q, want After", btn.Label())
		}
	})

	t.Run("explicit ID collision plus anon siblings div and div#2 resolve deterministically in O(K)", func(t *testing.T) {
		ref1, ref2 := NewRef(), NewRef()
		// End-to-end collision against explicit IDs matching both base and base#2 under full Oracle.
		root := Column(
			WithSemantics(NewSemantics().Role(RoleOption).Label("Anon1").Build(), Div().Ref(ref1)),
			WithSemantics(NewSemantics().Role(RoleOption).Label("Anon2").Build(), Div().Ref(ref2)),
			WithSemantics(NewSemantics().Role(RoleButton).Label("Collider1").Build(), Div().ID(anonActiveDescPrefix+"~div[1]")),
			WithSemantics(NewSemantics().Role(RoleButton).Label("Collider2").Build(), Div().ID(anonActiveDescPrefix+"~div[1]#2")),
			WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(ref1).Build(), Div().ID("host1")),
			WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(ref2).Build(), Div().ID("host2")),
		)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		axRoot := tree.ensureAXExported()
		p1 := tree.ids.pathByID[tree.refs[ref1]]
		p2 := tree.ids.pathByID[tree.refs[ref2]]
		if p1 != "~div[1]" || p2 != "~div[2]" {
			t.Fatalf("unexpected Track A paths: p1=%q p2=%q", p1, p2)
		}
		host1, _ := tree.sem.tree.Find("host1")
		host2, _ := tree.sem.tree.Find("host2")
		want1 := anonActiveDescPrefix + "~div[1]#3"
		want2 := anonActiveDescPrefix + "~div[2]"
		if host1.ActiveDescendantID() != want1 {
			t.Fatalf("host1.ActiveDescendantID() = %q, want %q", host1.ActiveDescendantID(), want1)
		}
		if host2.ActiveDescendantID() != want2 {
			t.Fatalf("host2.ActiveDescendantID() = %q, want %q", host2.ActiveDescendantID(), want2)
		}
		if findAXByID(axRoot, anonActiveDescPrefix+"~div[1]") == nil ||
			findAXByID(axRoot, anonActiveDescPrefix+"~div[1]#2") == nil ||
			findAXByID(axRoot, want1) == nil ||
			findAXByID(axRoot, want2) == nil {
			t.Fatal("expected explicit colliders and both anonymous aliases in AX tree")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("collision VerifyIncremental: %v", err)
		}

		// Oracle paired-binding negative test: swapping two anonymous targets' AXNode.IDs must return mismatch.
		if err := verifyAXIDUniquenessAndAnonTargets(tree.sem.tree.root, axRoot, tree.sem.tree.anonAXIDByNode); err != nil {
			t.Fatalf("valid paired tree failed verifyAXIDUniquenessAndAnonTargets: %v", err)
		}
		ax1 := findAXByID(axRoot, want1)
		ax2 := findAXByID(axRoot, want2)
		ax1.ID, ax2.ID = ax2.ID, ax1.ID
		swapErr := verifyAXIDUniquenessAndAnonTargets(tree.sem.tree.root, axRoot, tree.sem.tree.anonAXIDByNode)
		ax1.ID, ax2.ID = ax2.ID, ax1.ID
		if swapErr == nil {
			t.Fatal("swapping two anonymous targets' AXNode.IDs must fail paired Oracle check")
		}

		// Deterministic O(K) reservedBase + taken skip check when two anonymous paths are "div" and "div#2"
		// and an explicit ID occupies "__ambi_ad:div".
		id1, id2 := tree.refs[ref1], tree.refs[ref2]
		origP1, origP2 := tree.ids.pathByID[id1], tree.ids.pathByID[id2]
		tree.ids.pathByID[id1] = "div"
		tree.ids.pathByID[id2] = "div#2"
		tree.ids.semNodeByID[anonActiveDescPrefix+"div"] = tree.ids.semNodeByID["host1"]
		gotMap := computeAnonRelationAliasMap(tree)
		delete(tree.ids.semNodeByID, anonActiveDescPrefix+"div")
		tree.ids.pathByID[id1], tree.ids.pathByID[id2] = origP1, origP2
		if gotMap[id1] != anonActiveDescPrefix+"div#3" || gotMap[id2] != anonActiveDescPrefix+"div#2" {
			t.Fatalf("reservedBase collision resolution = (%q, %q), want (%q, %q)",
				gotMap[id1], gotMap[id2], anonActiveDescPrefix+"div#3", anonActiveDescPrefix+"div#2")
		}
	})

	t.Run("upstream rebuildIDIndex before Phase 4b breaks early return via idIndex.rev and steady hover is 0 alloc", func(t *testing.T) {
		refA := NewRef()
		swapped := NewState(false)
		hoverStyle := NewStyle().Width(80).Height(24).
			HoverFunc(func(s *StyleBuilder) { s.Background(RGB(0x224466)) }).Build()

		root := Func(func(cx *Cx) Element {
			optA := WithSemantics(NewSemantics().Role(RoleOption).Label("A").Build(), Div().Key("kA").Ref(refA))
			optB := WithSemantics(NewSemantics().Role(RoleOption).Label("B").Build(), Div().Key("kB"))
			var list Element
			if swapped.Get(cx) {
				list = Column(optB, optA)
			} else {
				list = Column(optA, optB)
			}
			return Column(
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refA).Build(), Div().ID("combo")),
				list,
				Div().ID("hover-box").Style(hoverStyle),
			)
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                300,
			Height:               200,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		_ = tree.ensureAXExported()
		combo1, _ := tree.sem.tree.Find("combo")
		aliasBefore := combo1.ActiveDescendantID()
		if aliasBefore == "" {
			t.Fatal("expected initial anonymous alias")
		}

		// Reorder keyed anonymous siblings: upstream runSyncFrame/executeFramePipeline calls rebuildIDIndex()
		// clearing ids.dirty BEFORE runSemanticsExportPhase, so idIndex.rev != lastIDRev must trigger recompute.
		swapped.Set(true)
		hc.Frame()
		combo2, _ := tree.sem.tree.Find("combo")
		aliasAfter := combo2.ActiveDescendantID()
		if aliasAfter == "" || aliasAfter == aliasBefore {
			t.Fatalf("anonymous sibling reorder failed to refresh alias: before=%q after=%q", aliasBefore, aliasAfter)
		}
		if axTarget := findAXByID(tree.sem.axRoot, aliasAfter); axTarget == nil || axTarget.Label != "A" {
			t.Fatalf("reordered target AXNode missing or stale: %+v", axTarget)
		}

		// Steady-state pure hover paint frame must hit early return with 0 allocs in runSemanticsExportPhase.
		hoverNode := tree.arena.resolve(tree.ids.semNodeByID["hover-box"])
		if hoverNode == nil {
			t.Fatal("missing hover-box node")
		}
		pipe := hc.win.pipeline
		allocs := testing.AllocsPerRun(50, func() {
			hoverNode.flags ^= flagHasHover
			tree.markDirty(hoverNode, dirtyPaint)
			pipe.runSemanticsExportPhase(tree.rootNode(), 300, 200, false)
		})
		if allocs != 0 {
			t.Fatalf("steady hover paint runSemanticsExportPhase allocated %.1f allocs/op, want 0", allocs)
		}
	})

	t.Run("visibility pruning, self ExcludeDescendants, Button text absorption, and Overlay independent layer", func(t *testing.T) {
		// Case 1: hidden host (style Hidden / semHidden / Opacity(0)) must not create ghost alias.
		for _, tc := range []struct {
			name string
			wrap func(Element) Element
		}{
			{"style Hidden", func(el Element) Element { return Div(el).Style(NewStyle().Hidden(true).Build()) }},
			{"semHidden", func(el Element) Element {
				return WithSemantics(NewSemantics().Hidden(true).Build(), Div(el))
			}},
			{"opacity zero", func(el Element) Element { return Div(el).Style(NewStyle().Opacity(0).Build()) }},
		} {
			t.Run("hidden host "+tc.name, func(t *testing.T) {
				targetRef := NewRef()
				root := Column(
					tc.wrap(WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(targetRef).Build(), Div().ID("hid-host"))),
					WithSemantics(NewSemantics().Role(RoleOption).Label("VisibleOpt").Build(), Div().Ref(targetRef)),
				)
				hc := newHeadlessCore(corebridge.HeadlessConfig{
					Width:                300,
					Height:               200,
					Root:                 root,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
				})
				defer hc.Close()
				_ = hc.win.pipeline.tree.ensureAXExported()
				if len(hc.win.pipeline.tree.sem.tree.anonAXIDByNode) != 0 {
					t.Fatalf("hidden host created ghost alias: %+v", hc.win.pipeline.tree.sem.tree.anonAXIDByNode)
				}
			})
		}

		// Case 2: target pruned by ancestor semHidden/opacity==0/ExcludeDescendants vs self ExcludeDescendants allowed vs Button text absorbed.
		refAncSemHidden := NewRef()
		refAncOpZero := NewRef()
		refAncExcl := NewRef()
		refSelfExcl := NewRef()
		refBtnText := NewRef()
		refOvOpt := NewRef()
		showOv := NewState(true)

		root := Func(func(cx *Cx) Element {
			var ov Element
			if showOv.Get(cx) {
				ov = Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(*Cx) Element {
						return WithSemantics(NewSemantics().Role(RoleOption).Label("OvAnonOpt").Build(), Div().Ref(refOvOpt))
					},
				})
			}
			return Column(
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refAncSemHidden).Build(), Div().ID("h-semhid")),
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refAncOpZero).Build(), Div().ID("h-op0")),
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refAncExcl).Build(), Div().ID("h-ancexcl")),
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refSelfExcl).Build(), Div().ID("h-selfexcl")),
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refBtnText).Build(), Div().ID("h-btntxt")),
				WithSemantics(NewSemantics().Role(RoleComboBox).ActiveDescendant(refOvOpt).Build(), Div().ID("h-ov")),

				WithSemantics(NewSemantics().Hidden(true).Build(), Div(
					WithSemantics(NewSemantics().Role(RoleOption).Label("T1").Build(), Div().Ref(refAncSemHidden)),
				)),
				Div(
					WithSemantics(NewSemantics().Role(RoleOption).Label("T2").Build(), Div().Ref(refAncOpZero)),
					// Overlay hosted under opacity==0 parent starts an independent layer!
					ov,
				).Style(NewStyle().Opacity(0).Build()),
				WithSemantics(NewSemantics().Role(RoleGroup).ExcludeDescendants(true).Build(), Div(
					WithSemantics(NewSemantics().Role(RoleOption).Label("T3").Build(), Div().Ref(refAncExcl)),
				)),
				WithSemantics(NewSemantics().Role(RoleOption).Label("SelfExclOpt").ExcludeDescendants(true).Build(),
					Div(Text("pruned-child")).Ref(refSelfExcl),
				),
				WithSemantics(NewSemantics().Role(RoleButton).Build(), Div(
					Text("Absorbed").Ref(refBtnText),
				)),
			)
		})

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                400,
			Height:               300,
			Root:                 root,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
		})
		defer hc.Close()

		tree := hc.win.pipeline.tree
		_ = tree.ensureAXExported()
		for _, id := range []string{"h-semhid", "h-op0", "h-ancexcl", "h-btntxt"} {
			n, _ := tree.sem.tree.Find(id)
			if n.ActiveDescendantID() != "" {
				t.Fatalf("%s must have empty ActiveDescendantID, got %q", id, n.ActiveDescendantID())
			}
		}
		hSelfExcl, _ := tree.sem.tree.Find("h-selfexcl")
		hOv, _ := tree.sem.tree.Find("h-ov")
		if hSelfExcl.ActiveDescendantID() == "" {
			t.Fatal("target with own ExcludeDescendants(true) must receive anonymous alias")
		}
		if hOv.ActiveDescendantID() == "" {
			t.Fatal("overlay anonymous option under opacity==0 parent must receive anonymous alias")
		}
		if len(tree.sem.tree.anonAXIDByNode) != 2 {
			t.Fatalf("expected exactly 2 anonAXIDByNode entries, got %+v", tree.sem.tree.anonAXIDByNode)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental with active overlay: %v", err)
		}

		// Close overlay: overlay alias must disappear cleanly.
		showOv.Set(false)
		hc.Frame()
		hOvClosed, _ := tree.sem.tree.Find("h-ov")
		if hOvClosed.ActiveDescendantID() != "" || len(tree.sem.tree.anonAXIDByNode) != 1 {
			t.Fatalf("closing overlay left stale alias: ad=%q map=%+v", hOvClosed.ActiveDescendantID(), tree.sem.tree.anonAXIDByNode)
		}
	})
}

func TestRoleTooltipLabelBoundary(t *testing.T) {
	t.Parallel()

	root := WithSemantics(NewSemantics().Role(RoleButton).Build(),
		Div(
			Text("Save"),
			WithSemantics(NewSemantics().Role(RoleTooltip).Build(),
				Div().ID("tip").Child(Text("Shortcut Ctrl+S")),
			),
		).ID("save-btn"),
	)

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	btn, ok := tree.sem.tree.Find("save-btn")
	if !ok {
		t.Fatal("missing save-btn")
	}
	if btn.Label() != "Save" {
		t.Fatalf("Button.Label() = %q, want %q (RoleTooltip must stop collectText)", btn.Label(), "Save")
	}

	tip, ok := tree.sem.tree.Find("tip")
	if !ok {
		t.Fatal("missing tooltip node")
	}
	if tip.Role() != RoleTooltip {
		t.Fatalf("tip.Role() = %q, want %q", tip.Role(), RoleTooltip)
	}
	// RoleTooltip is not a label-text control role, so its own Label stays empty while its child Text exports.
	if tip.Label() != "" {
		t.Fatalf("RoleTooltip must not absorb child text into Label, got %q", tip.Label())
	}
	if tip.ChildCount() != 1 || tip.Child(0).Role() != RoleText || tip.Child(0).Label() != "Shortcut Ctrl+S" {
		t.Fatalf("RoleTooltip must reset inLabelScope and export child Text, got children=%d", tip.ChildCount())
	}
}

func TestSemanticsFlagBitOwnershipAndHighBitHashOracle(t *testing.T) {
	t.Parallel()

	// Nil receiver safety on new SemanticsBuilder methods.
	var nilBuilder *SemanticsBuilder
	if nilBuilder.Editable(true) != nil || nilBuilder.HighlightableSuggestion(true) != nil || nilBuilder.GridView(true) != nil {
		t.Fatal("nil SemanticsBuilder mutators must return nil")
	}

	// Copy-on-write after Build + outer override in WithSemantics.
	b := NewSemantics().Role(RoleComboBox).Editable(true)
	s1 := b.Build()
	s2 := b.Editable(false).HighlightableSuggestion(true).GridView(true).Build()
	if !s1.spec.editable || s1.spec.highlightableSuggestion || s1.spec.gridView {
		t.Fatal("SemanticsBuilder COW violated for new flags")
	}
	if s2.spec.editable || !s2.spec.highlightableSuggestion || !s2.spec.gridView {
		t.Fatal("SemanticsBuilder post-Build mutation mismatch")
	}

	editableSt := NewState(false)
	suggSt := NewState(false)
	gridSt := NewState(false)

	root := Func(func(cx *Cx) Element {
		inner := NewSemantics().Role(RoleOption).Editable(true).HighlightableSuggestion(true).GridView(true).Build()
		outer := NewSemantics().
			Editable(editableSt.Get(cx)).
			HighlightableSuggestion(suggSt.Get(cx)).
			GridView(gridSt.Get(cx)).
			Build()
		return WithSemantics(outer, WithSemantics(inner, Div().ID("flags-node")))
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	_ = tree.ensureAXExported()

	checkFlags := func(wantEditable, wantSugg, wantGrid bool) (uint64, uint64, uint64) {
		t.Helper()
		sn, ok := tree.sem.tree.Find("flags-node")
		if !ok {
			t.Fatal("missing flags-node")
		}
		if sn.Editable() != wantEditable || sn.Multiline() || sn.HighlightableSuggestion() != wantSugg || sn.GridView() != wantGrid {
			t.Fatalf("SemNode flags=(ed=%v ml=%v hs=%v gv=%v), want (%v, false, %v, %v)",
				sn.Editable(), sn.Multiline(), sn.HighlightableSuggestion(), sn.GridView(),
				wantEditable, wantSugg, wantGrid)
		}
		ax := findAXByID(tree.sem.axRoot, "flags-node")
		if ax == nil || ax.Editable != wantEditable || ax.Multiline || ax.HighlightableSuggestion != wantSugg || ax.GridView != wantGrid || ax.Scroller {
			t.Fatalf("AXNode flags mismatch: %+v", ax)
		}
		bridge := projectAXToBridge(ax)
		if bridge.Editable != wantEditable || bridge.Multiline || bridge.HighlightableSuggestion != wantSugg || bridge.GridView != wantGrid || bridge.Scroller {
			t.Fatalf("AccessibilityNode bridge flags mismatch: %+v", bridge)
		}
		return tree.sem.semHash, tree.sem.axHash, tree.sem.tree.Rev()
	}

	sh0, ah0, rev0 := checkFlags(false, false, false)

	// Toggle bit 13 (Editable), bit 16 (HighlightableSuggestion), bit 17 (GridView):
	// each must alter both semHash and axHash and bump Rev (proving uint32 hashing without 16-bit truncation).
	editableSt.Set(true)
	hc.Frame()
	sh1, ah1, rev1 := checkFlags(true, false, false)
	if sh1 == sh0 || ah1 == ah0 || rev1 <= rev0 {
		t.Fatalf("Editable toggle failed to update hashes/rev: sem=%x/%x ax=%x/%x rev=%d/%d", sh0, sh1, ah0, ah1, rev0, rev1)
	}

	suggSt.Set(true)
	hc.Frame()
	sh2, ah2, rev2 := checkFlags(true, true, false)
	if sh2 == sh1 || ah2 == ah1 || rev2 <= rev1 {
		t.Fatalf("HighlightableSuggestion (bit 16) toggle failed to update hashes/rev: sem=%x/%x ax=%x/%x rev=%d/%d", sh1, sh2, ah1, ah2, rev1, rev2)
	}

	gridSt.Set(true)
	hc.Frame()
	sh3, ah3, rev3 := checkFlags(true, true, true)
	if sh3 == sh2 || ah3 == ah2 || rev3 <= rev2 {
		t.Fatalf("GridView (bit 17) toggle failed to update hashes/rev: sem=%x/%x ax=%x/%x rev=%d/%d", sh2, sh3, ah2, ah3, rev2, rev3)
	}

	// Verify semFlagScroller (bit 15) is excluded from computeSemHash yet included in computeAXHash,
	// computeAXHashStandalone, and buildAXNodeWithChildren.
	baseSN := &semNode{nodeID: 7, id: "sc", role: RoleScrollArea, flags: semFlagEditable}
	scrollSN := &semNode{nodeID: 7, id: "sc", role: RoleScrollArea, flags: semFlagEditable | semFlagScroller}
	var sb semBuilder
	if sb.computeSemHash(baseSN, nil) != sb.computeSemHash(scrollSN, nil) {
		t.Fatal("computeSemHash must mask out semFlagScroller")
	}
	baseAXH := sb.computeAXHash(baseSN, nil)
	scrollAXH := sb.computeAXHash(scrollSN, nil)
	if baseAXH == scrollAXH {
		t.Fatal("computeAXHash must include semFlagScroller")
	}
	standaloneH, _ := computeAXHashStandalone(nil, scrollSN, nil, nil)
	if standaloneH != scrollAXH {
		t.Fatalf("computeAXHashStandalone (0x%x) != computeAXHash (0x%x)", standaloneH, scrollAXH)
	}
	axScroll := buildAXNodeWithChildren(scrollSN, nil, nil)
	if !axScroll.Scroller || !axScroll.Editable {
		t.Fatalf("buildAXNodeWithChildren failed to map Scroller/Editable: %+v", axScroll)
	}
}

func TestSemanticsRelationsDerivationAndPrecedence(t *testing.T) {
	lblRef, descRef, paraRef, grpRef, bareDivRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	emptyLblRef, privRef := NewRef(), NewRef()
	root := Column(
		Text("Email").Ref(lblRef),
		Text("Enter work email").Ref(descRef),
		WithSemantics(NewSemantics().Role(RoleParagraph).Build(), Div().Ref(paraRef).Children(Text("Required"))),
		WithSemantics(NewSemantics().Role(RoleGroup).Build(), Row(Text("Org"), WithSemantics(NewSemantics().Hidden(true).Build(), Text(" *"))).Ref(grpRef)),
		Div().Ref(bareDivRef),
		WithSemantics(NewSemantics().Label("").Build(), Text("Ignored").Ref(emptyLblRef)),
		WithSemantics(NewSemantics().Label("Secret Name").Build(), Div().ID("priv-src").Private().Ref(privRef)),
		// Explicit Label("") / Description("") win over relations.
		WithSemantics(NewSemantics().Role(RoleTextField).Label("").Description("").LabelledBy(lblRef).DescribedBy(descRef).Build(), Div().ID("explicit-empty")),
		// Paragraph/group/bare-div/empty-label targets.
		WithSemantics(NewSemantics().Role(RoleTextField).LabelledBy(paraRef, bareDivRef, emptyLblRef).DescribedBy(grpRef).Build(), Div().ID("container-host")),
		// Landmark link host tested via white-box applySemNodeTextAndProps below.
		// Landmark region exposed via relation-derived label.
		WithSemantics(NewSemantics().Role(RoleRegion).LabelledBy(lblRef).Build(), Div().ID("region-rel")),
		// Direct TextLink target as label source.
		WithSemantics(NewSemantics().Role(RoleTextField).LabelledBy(privRef).Build(), Div().ID("priv-host")),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	axRoot := tree.ensureAXExported()
	st := tree.sem.tree

	ee, _ := st.Find("explicit-empty")
	if ee.Label() != "" || ee.Description() != "" || ee.LabelledByIDCount() != 1 || ee.DescribedByIDCount() != 1 {
		t.Fatalf("explicit empty override failed: label=%q desc=%q lbl=%d desc=%d", ee.Label(), ee.Description(), ee.LabelledByIDCount(), ee.DescribedByIDCount())
	}
	eeAX := findAXByID(axRoot, "explicit-empty")
	if eeAX == nil || eeAX.LabelFromRelation || eeAX.DescFromRelation {
		t.Fatalf("explicit empty AX flags wrong: %+v", eeAX)
	}

	ch, _ := st.Find("container-host")
	if ch.Label() != "Required" || ch.Description() != "Org" || ch.LabelledByIDCount() != 2 || ch.DescribedByIDCount() != 1 {
		t.Fatalf("container-host unexpected: label=%q desc=%q lbl=%d desc=%d", ch.Label(), ch.Description(), ch.LabelledByIDCount(), ch.DescribedByIDCount())
	}
	chAX := findAXByID(axRoot, "container-host")
	if chAX == nil || !chAX.LabelFromRelation || !chAX.DescFromRelation {
		t.Fatalf("container-host AX relation flags missing: %+v", chAX)
	}
	bridge := projectAXToBridge(chAX)
	if !slices.Equal(bridge.LabelledBy, chAX.LabelledByIDs) || !slices.Equal(bridge.DescribedBy, chAX.DescribedByIDs) {
		t.Fatalf("projectAXToBridge failed to copy relation IDs")
	}
	if len(bridge.LabelledBy) > 0 {
		bridge.LabelledBy[0] = "mutated"
		if chAX.LabelledByIDs[0] == "mutated" {
			t.Fatal("projectAXToBridge did not clone LabelledBy")
		}
	}

	// TextLink href preserved symmetrically with explicit Value(...) override (4 combinations).
	linkRN := &RenderNode{kind: kindTextLink, cold: &nodeCold{textLink: &textLinkCold{label: "OldLabel", href: "https://a.example"}}}
	relDocs := &resolvedHostRel{labelledByIDs: []string{"docs"}, derivedLabel: "Docs", derivedLabelPriv: true}
	var sn1, sn2, sn3, sn4 semNode
	applySemNodeTextAndProps(&sn1, linkRN, nil, RoleLink, relDocs)
	if sn1.label != "Docs" || sn1.value != "https://a.example" || sn1.flags&(semFlagLabelFromRelation|semFlagLabelDerivedPrivate) != (semFlagLabelFromRelation|semFlagLabelDerivedPrivate) {
		t.Fatalf("link-rel-href = (%q, %q, %#x)", sn1.label, sn1.value, sn1.flags)
	}
	specVal := NewSemantics().Value("custom-val").Build().spec
	applySemNodeTextAndProps(&sn2, linkRN, specVal, RoleLink, relDocs)
	if sn2.label != "Docs" || sn2.value != "custom-val" {
		t.Fatalf("link-rel-val = (%q, %q)", sn2.label, sn2.value)
	}
	applySemNodeTextAndProps(&sn3, linkRN, nil, RoleLink, nil)
	if sn3.label != "OldLabel" || sn3.value != "https://a.example" {
		t.Fatalf("link-plain = (%q, %q)", sn3.label, sn3.value)
	}
	applySemNodeTextAndProps(&sn4, linkRN, specVal, RoleLink, nil)
	if sn4.label != "OldLabel" || sn4.value != "custom-val" {
		t.Fatalf("link-plain-val = (%q, %q)", sn4.label, sn4.value)
	}

	rg, _ := st.Find("region-rel")
	if rg.Role() != RoleRegion || rg.Label() != "Email" {
		t.Fatalf("region-rel = (%v, %q)", rg.Role(), rg.Label())
	}

	// TextLink as target of extractDirectRelationText (both public and private).
	if txt, priv := extractDirectRelationText(linkRN); txt != "OldLabel" || priv {
		t.Fatalf("extractDirectRelationText(linkRN) = (%q, %v), want (OldLabel, false)", txt, priv)
	}
	privLinkRN := &RenderNode{kind: kindTextLink, flags: flagPrivate, cold: &nodeCold{textLink: &textLinkCold{label: "SecretLink", href: "https://s.example"}}}
	if txt, priv := extractDirectRelationText(privLinkRN); txt != "SecretLink" || !priv {
		t.Fatalf("extractDirectRelationText(privLinkRN) = (%q, %v), want (SecretLink, true)", txt, priv)
	}

	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestSemNodeRelationsMatchRedactedAndEdgeCases(t *testing.T) {
	t.Parallel()

	// Exercise every single-condition branch of nodeIsSemRedacted (D3612).
	if nodeIsSemRedacted(nil) {
		t.Fatal("nil node must not be redacted")
	}
	if !nodeIsSemRedacted(&RenderNode{flags: flagRedacted}) {
		t.Fatal("flagRedacted node must be redacted")
	}
	if nodeIsSemRedacted(&RenderNode{kind: kindDiv}) {
		t.Fatal("plain div must not be redacted")
	}
	if nodeIsSemRedacted(&RenderNode{kind: kindText}) {
		t.Fatal("text without cold must not be redacted")
	}
	if nodeIsSemRedacted(&RenderNode{kind: kindText, cold: &nodeCold{}}) {
		t.Fatal("text without textCold must not be redacted")
	}
	if nodeIsSemRedacted(&RenderNode{kind: kindText, cold: &nodeCold{text: &textCold{redacted: false}}}) {
		t.Fatal("unredacted text must not be redacted")
	}
	if !nodeIsSemRedacted(&RenderNode{kind: kindText, cold: &nodeCold{text: &textCold{redacted: true}}}) {
		t.Fatal("redacted text must be redacted")
	}
	if extractDirectRelationTextNil, _ := extractDirectRelationText(nil); extractDirectRelationTextNil != "" {
		t.Fatal("nil extractDirectRelationText must return empty")
	}
	if txt, _ := extractDirectRelationText(&RenderNode{kind: kindTextLink}); txt != "" {
		t.Fatal("empty textLink must return empty")
	}
	if txt, _ := extractDirectRelationText(&RenderNode{kind: kindDiv}); txt != "" {
		t.Fatal("empty div must return empty")
	}
	if txt, _ := extractDirectRelationText(&RenderNode{kind: kindText}); txt != "" {
		t.Fatal("empty text must return empty")
	}

	// Exercise every single-condition guard in semNodeMatchesFullRedaction (15 branches).
	if semNodeMatchesFullRedaction(nil) {
		t.Fatal("nil must return false")
	}
	if !semNodeMatchesFullRedaction(&semNode{}) {
		t.Fatal("clean redacted node with nil rare must match")
	}
	if !semNodeMatchesFullRedaction(&semNode{present: semHasIndex, rare: &semNodeRare{index: 1}}) {
		t.Fatal("redacted node preserving index rare must match")
	}
	badRedacted := []*semNode{
		{label: "x"},
		{value: "x"},
		{valueText: "x"},
		{description: "x"},
		{placeholder: "x"},
		{present: semHasRange},
		{flags: semFlagLabelFromRelation},
		{rare: &semNodeRare{}}, // empty rare shell
		{present: semHasIndex, rare: &semNodeRare{minVal: 1}},
		{present: semHasIndex, rare: &semNodeRare{maxVal: 1}},
		{present: semHasIndex, rare: &semNodeRare{inlineSemantics: []InlineSemanticSpan{{Start: 0, End: 1, Role: SpanRoleCode}}}},
		{present: semHasIndex, rare: &semNodeRare{labelledByIDs: []string{"a"}}},
		{present: semHasIndex, rare: &semNodeRare{describedByIDs: []string{"b"}}},
	}
	for i, sn := range badRedacted {
		if semNodeMatchesFullRedaction(sn) {
			t.Fatalf("badRedacted[%d] unexpectedly matched full redaction", i)
		}
	}

	// Exercise every single-condition guard in semNodeRelationsMatch.
	if !semNodeRelationsMatch(&semNode{}, true, false, false, nil) {
		t.Fatal("hostRedacted clean node must match")
	}
	if semNodeRelationsMatch(nil, false, false, false, &resolvedHostRel{}) {
		t.Fatal("nil cachedSem must return false")
	}
	if semNodeRelationsMatch(&semNode{}, false, false, false, nil) {
		t.Fatal("nil rel must return false")
	}
	if semNodeRelationsMatch(&semNode{present: semHasLabelledBy}, false, false, false, &resolvedHostRel{}) {
		t.Fatal("labelledBy presence mismatch must return false")
	}
	if semNodeRelationsMatch(&semNode{present: semHasDescribedBy}, false, false, false, &resolvedHostRel{}) {
		t.Fatal("describedBy presence mismatch must return false")
	}
	relLbl := &resolvedHostRel{labelledByIDs: []string{"a"}, derivedLabel: "L", derivedLabelPriv: true}
	relDesc := &resolvedHostRel{describedByIDs: []string{"b"}, derivedDesc: "D", derivedDescPriv: true}
	if semNodeRelationsMatch(&semNode{present: semHasLabelledBy, rare: &semNodeRare{labelledByIDs: []string{"z"}}}, false, false, false, relLbl) {
		t.Fatal("labelledBy ID mismatch must return false")
	}
	if semNodeRelationsMatch(&semNode{present: semHasDescribedBy, rare: &semNodeRare{describedByIDs: []string{"z"}}}, false, false, false, relDesc) {
		t.Fatal("describedBy ID mismatch must return false")
	}
	if semNodeRelationsMatch(&semNode{present: semHasLabelledBy, rare: &semNodeRare{labelledByIDs: []string{"a"}}}, false, false, false, relLbl) {
		t.Fatal("flags mismatch must return false")
	}
	matchLbl := &semNode{
		present: semHasLabelledBy,
		label:   "L",
		flags:   semFlagLabelFromRelation | semFlagLabelDerivedPrivate,
		rare:    &semNodeRare{labelledByIDs: []string{"a"}},
	}
	if !semNodeRelationsMatch(matchLbl, false, false, false, relLbl) {
		t.Fatal("matching labelledBy node failed")
	}
	badLblText := *matchLbl
	badLblText.label = "Wrong"
	if semNodeRelationsMatch(&badLblText, false, false, false, relLbl) {
		t.Fatal("mismatched derivedLabel must return false")
	}
	matchDesc := &semNode{
		present:     semHasDescribedBy,
		description: "D",
		flags:       semFlagDescFromRelation | semFlagDescDerivedPrivate,
		rare:        &semNodeRare{describedByIDs: []string{"b"}},
	}
	if !semNodeRelationsMatch(matchDesc, false, false, false, relDesc) {
		t.Fatal("matching describedBy node failed")
	}
	badDescText := *matchDesc
	badDescText.description = "Wrong"
	if semNodeRelationsMatch(&badDescText, false, false, false, relDesc) {
		t.Fatal("mismatched derivedDesc must return false")
	}

	// Ensure semNodeNeedsRedaction handles nil and derived private flags.
	if semNodeNeedsRedaction(nil) {
		t.Fatal("nil semNode must not need redaction")
	}
	if !semNodeNeedsRedaction(&semNode{flags: semFlagLabelDerivedPrivate}) {
		t.Fatal("semFlagLabelDerivedPrivate must need redaction")
	}
	if !semNodeNeedsRedaction(&semNode{flags: semFlagDescDerivedPrivate}) {
		t.Fatal("semFlagDescDerivedPrivate must need redaction")
	}
}

func TestSemanticsRelationsAnonCrossSubtreeAndOverlay(t *testing.T) {
	sharedOptRef, relOnlyRef, ovLblRef := NewRef(), NewRef(), NewRef()
	ovOpen := NewState(true)
	root := Func(func(cx *Cx) Element {
		kids := []Element{
			WithSemantics(NewSemantics().Role(RoleOption).Label("OptA").Build(), Div().Ref(sharedOptRef)),
			Text("HelpOnly").Ref(relOnlyRef),
			// Explicit IDs intentionally carrying both prefixes must never collide with anon aliases.
			WithSemantics(NewSemantics().Role(RoleButton).Label("ColliderAD").Build(), Div().ID(anonActiveDescPrefix+"~div[1]")),
			WithSemantics(NewSemantics().Role(RoleButton).Label("ColliderRel").Build(), Div().ID(anonRelationPrefix+"~text[1]")),
			WithSemantics(
				NewSemantics().Role(RoleComboBox).ActiveDescendant(sharedOptRef).LabelledBy(sharedOptRef).DescribedBy(relOnlyRef).Build(),
				Div().ID("main-host"),
			),
		}
		if ovOpen.Get(cx) {
			kids = append(kids, Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 100},
				Content: func(*Cx) Element {
					return WithSemantics(
						NewSemantics().Role(RoleTextField).LabelledBy(relOnlyRef).DescribedBy(ovLblRef).Build(),
						Div().ID("ov-host"),
					)
				},
			}))
		}
		kids = append(kids, Text("OverlayDesc").Ref(ovLblRef))
		return Column(kids...)
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	st := tree.sem.tree
	host, _ := st.Find("main-host")
	adAlias := host.ActiveDescendantID()
	if !strings.HasPrefix(adAlias, anonActiveDescPrefix) {
		t.Fatalf("expected Pass 1 __ambi_ad: alias, got %q", adAlias)
	}
	if host.LabelledByID(0) != adAlias {
		t.Fatalf("Pass 2 must reuse Pass 1 alias %q, got %q", adAlias, host.LabelledByID(0))
	}
	relAlias := host.DescribedByID(0)
	if !strings.HasPrefix(relAlias, anonRelationPrefix) {
		t.Fatalf("expected Pass 2 __ambi_rel: alias, got %q", relAlias)
	}
	if _, collides := st.Find(adAlias); collides {
		t.Fatalf("Pass 1 alias %q collided with st.byID", adAlias)
	}
	if _, collides := st.Find(relAlias); collides {
		t.Fatalf("Pass 2 alias %q collided with st.byID", relAlias)
	}
	ovHost, ok := st.Find("ov-host")
	if !ok || ovHost.Label() != "HelpOnly" || ovHost.Description() != "OverlayDesc" {
		t.Fatalf("overlay cross-subtree host = (%v, %q, %q)", ok, ovHost.Label(), ovHost.Description())
	}
	// Closing overlay retires cross-layer host cleanly.
	ovOpen.Set(false)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after overlay close: %v", err)
	}
}

func TestSemanticsRelationsCycleSelfAndRedaction(t *testing.T) {
	refA, refB, redHostRef, redTargetRef, privLblRef, privDescRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	redTarget := WithSemantics(NewSemantics().Label("HiddenRed").Build(), Div().ID("red-tgt").Ref(redTargetRef))
	root := Column(
		// Mutual cycle A <-> B + self-reference on A; terminates one-hop.
		WithSemantics(NewSemantics().Role(RoleTextField).LabelledBy(refA, refB).Build(), Div().ID("cyc-a").Ref(refA)),
		WithSemantics(NewSemantics().Role(RoleTextField).LabelledBy(refA).Build(), Div().ID("cyc-b").Ref(refB)),
		// Redacted host clears relation IDs, flags, and anon aliases.
		WithSemantics(NewSemantics().Role(RoleTextField).LabelledBy(redTargetRef).Build(), Div().ID("red-host").Ref(redHostRef)),
		redTarget,
		// Private source label/description -> D4478 A'-3 field-precise redaction without flipping host Private().
		WithSemantics(NewSemantics().Label("SecretLabel").Build(), Div().ID("p-lbl").Private().Ref(privLblRef)),
		WithSemantics(NewSemantics().Label("SecretDesc").Build(), Div().ID("p-desc").Private().Ref(privDescRef)),
		WithSemantics(
			NewSemantics().Role(RoleTextField).Value("PublicValue").LabelledBy(privLblRef).DescribedBy(privDescRef).Build(),
			Div().ID("derived-host"),
		),
		// WebView with derived private label still clears Value on Redacted().
		WithSemantics(NewSemantics().Role(RoleWebView).Value("https://wv.example").LabelledBy(privLblRef).Build(), Div().ID("wv-derived")),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	tree := hc.win.pipeline.tree
	// Mark red-host and red-tgt as flagRedacted and re-export.
	redHostRN := tree.arena.resolve(tree.refs[redHostRef])
	redHostRN.flags |= flagRedacted
	redTargetRN := tree.arena.resolve(tree.refs[redTargetRef])
	redTargetRN.flags |= flagRedacted
	tree.markDirty(redHostRN, dirtySemantics)
	tree.markDirty(redTargetRN, dirtySemantics)
	hc.win.pipeline.runSemanticsExportPhase(tree.rootNode(), 400, 300, true)

	st := tree.sem.tree
	cycA, _ := st.Find("cyc-a")
	if cycA.LabelledByIDCount() != 1 || cycA.LabelledByID(0) != "cyc-b" || cycA.Label() != "" {
		t.Fatalf("cyc-a unexpected: count=%d id=%q label=%q", cycA.LabelledByIDCount(), cycA.LabelledByID(0), cycA.Label())
	}
	redHost, _ := st.Find("red-host")
	if redHost.LabelledByIDCount() != 0 || redHost.Label() != "" {
		t.Fatalf("red-host leaked relations or label: count=%d label=%q", redHost.LabelledByIDCount(), redHost.Label())
	}
	// D4478 A'-3: derived host keeps Private() == false, Redacted() clears only derived text.
	dh, _ := st.Find("derived-host")
	if dh.Private() {
		t.Fatal("derived-host must NOT flip Private() per D4478 A'-3")
	}
	if dh.Label() != "SecretLabel" || dh.Description() != "SecretDesc" || dh.Value() != "PublicValue" {
		t.Fatalf("unredacted derived-host wrong: label=%q desc=%q val=%q", dh.Label(), dh.Description(), dh.Value())
	}
	redTree := st.Redacted()
	rdh, _ := redTree.Find("derived-host")
	if rdh.Label() != "" || rdh.Description() != "" || rdh.Value() != "PublicValue" || rdh.Private() {
		t.Fatalf("Redacted derived-host wrong: label=%q desc=%q val=%q priv=%v", rdh.Label(), rdh.Description(), rdh.Value(), rdh.Private())
	}
	if rdh.LabelledByIDCount() != 1 || rdh.DescribedByIDCount() != 1 {
		t.Fatalf("Redacted must preserve structural relation IDs: lbl=%d desc=%d", rdh.LabelledByIDCount(), rdh.DescribedByIDCount())
	}
	rwv, _ := redTree.Find("wv-derived")
	if rwv.Label() != "" || rwv.Value() != "" {
		t.Fatalf("Redacted webview leaked label or value: label=%q val=%q", rwv.Label(), rwv.Value())
	}
	if err := verifyRelationAndAnonInvariants(tree, st, tree.sem.axRoot, true); err != nil {
		t.Fatalf("verifyRelationAndAnonInvariants failed: %v", err)
	}
}

func TestProjectSemNodeRelationsAndPrefixPublicID(t *testing.T) {
	anonLblRef, anonDescRef, pubADRef, pubRelRef, privLblRef := NewRef(), NewRef(), NewRef(), NewRef(), NewRef()
	step := NewState(0)
	root := Func(func(cx *Cx) Element {
		var hostSem Semantics
		if step.Get(cx) == 0 {
			hostSem = NewSemantics().Role(RoleTextField).
				LabelledBy(anonLblRef, pubADRef, privLblRef).
				DescribedBy(anonDescRef, pubRelRef).
				Build()
		} else {
			hostSem = NewSemantics().Role(RoleTextField).Build()
		}
		return Column(
			Text("AnonL").Ref(anonLblRef),
			Text("AnonD").Ref(anonDescRef),
			WithSemantics(NewSemantics().Label("PubAD").Build(), Div().ID(anonActiveDescPrefix+"public").Ref(pubADRef)),
			WithSemantics(NewSemantics().Label("PubRel").Build(), Div().ID(anonRelationPrefix+"public").Ref(pubRelRef)),
			WithSemantics(NewSemantics().Label("PrivSrc").Build(), Div().ID("priv-lbl").Private().Ref(privLblRef)),
			WithSemantics(hostSem, Div().ID("host")),
		)
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{Width: 300, Height: 200, Root: root})
	defer hc.Close()

	// Guard paths.
	projectSemNodeRelations(nil, nil, nil)
	projectSemNodeRelations(&semNode{}, nil, nil)
	var snap corebridge.AgentNodeSnapshot
	st := hc.win.pipeline.tree.sem.tree
	host, _ := st.Find("host")
	projectSemNodeRelations(host.n, st.byID, &snap)
	if !slices.Equal(snap.LabelledBy, []string{anonActiveDescPrefix + "public", "priv-lbl"}) {
		t.Fatalf("LabelledBy = %#v, want explicit prefixed public IDs without anon alias", snap.LabelledBy)
	}
	if !slices.Equal(snap.DescribedBy, []string{anonRelationPrefix + "public"}) {
		t.Fatalf("DescribedBy = %#v, want explicit prefixed public ID", snap.DescribedBy)
	}
	if !snap.LabelDerivedPrivate || snap.DescriptionDerivedPrivate {
		t.Fatalf("provenance flags wrong: lblPriv=%v descPriv=%v", snap.LabelDerivedPrivate, snap.DescriptionDerivedPrivate)
	}

	// Second frame clears relations on the exact same dst snapshot (unconditional overwrite).
	step.Set(1)
	hc.Frame()
	st2 := hc.win.pipeline.tree.sem.tree
	host2, _ := st2.Find("host")
	projectSemNodeRelations(host2.n, st2.byID, &snap)
	if snap.LabelledBy != nil || snap.DescribedBy != nil || snap.LabelDerivedPrivate || snap.DescriptionDerivedPrivate {
		t.Fatalf("projectSemNodeRelations failed to overwrite previous snapshot: %+v", snap)
	}
}

func TestVerifyIncrementalRelationOracleMismatches(t *testing.T) {
	lblRef, descRef, anonRef, adRef := NewRef(), NewRef(), NewRef(), NewRef()
	root := Column(
		Text("PubL").ID("pub-l").Ref(lblRef),
		Text("PubD").ID("pub-d").Ref(descRef),
		Text("AnonT").Ref(anonRef),
		WithSemantics(NewSemantics().Role(RoleOption).Label("Opt").Build(), Div().Ref(adRef)),
		WithSemantics(
			NewSemantics().Role(RoleComboBox).
				ActiveDescendant(adRef).
				LabelledBy(lblRef, anonRef).
				DescribedBy(descRef).
				Build(),
			Div().ID("host"),
		),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	tree := hc.win.pipeline.tree
	axRoot := tree.ensureAXExported()
	st := tree.sem.tree
	host, _ := st.Find("host")
	hostRN := tree.arena.resolve(host.n.nodeID)

	// 1. compareNodeSemantics mismatch paths.
	fakeRN := *hostRN
	fakeCold := *hostRN.cold
	fakeSem := *hostRN.cold.semantics
	fakeSem.spec.labelledBy = makeSemRefList([]*Ref{descRef})
	fakeCold.semantics = &fakeSem
	fakeRN.cold = &fakeCold
	idMap := map[NodeID]NodeID{hostRN.id: hostRN.id, tree.refs[lblRef]: tree.refs[lblRef], tree.refs[descRef]: tree.refs[descRef], tree.refs[anonRef]: tree.refs[anonRef], tree.refs[adRef]: tree.refs[adRef]}
	if compareNodeSemantics("host", tree, tree, hostRN, &fakeRN, idMap) == nil {
		t.Fatal("expected labelledBy refs mismatch")
	}
	fakeSem2 := *hostRN.cold.semantics
	fakeSem2.spec.describedBy = makeSemRefList([]*Ref{lblRef})
	fakeCold.semantics = &fakeSem2
	if compareNodeSemantics("host", tree, tree, hostRN, &fakeRN, idMap) == nil {
		t.Fatal("expected describedBy refs mismatch")
	}
	// Same refs but different target mapping in refTree.
	refTree := newTreeStore(NewApp())
	refTree.refs = map[*Ref]NodeID{lblRef: 99, anonRef: 98, descRef: tree.refs[descRef]}
	if compareNodeSemantics("host", tree, refTree, hostRN, hostRN, idMap) == nil {
		t.Fatal("expected labelledBy targets mismatch")
	}
	refTree2 := newTreeStore(NewApp())
	refTree2.refs = map[*Ref]NodeID{lblRef: tree.refs[lblRef], anonRef: tree.refs[anonRef], descRef: 97}
	if compareNodeSemantics("host", tree, refTree2, hostRN, hostRN, idMap) == nil {
		t.Fatal("expected describedBy targets mismatch")
	}

	// 2. compareRelationHosts mismatch paths.
	mHosts := map[NodeID]struct{}{10: {}}
	if compareRelationHosts(mHosts, nil, map[NodeID]NodeID{10: 10}) == nil {
		t.Fatal("expected len mismatch")
	}
	if compareRelationHosts(mHosts, map[NodeID]struct{}{10: {}}, nil) == nil {
		t.Fatal("expected missing mainToRef mismatch")
	}
	if compareRelationHosts(mHosts, map[NodeID]struct{}{20: {}}, map[NodeID]NodeID{10: 10}) == nil {
		t.Fatal("expected missing ref node mismatch")
	}

	// 3. checkHostExternalRelations & verifyAnonAliasMap mismatch paths.
	origLbl := slices.Clone(host.n.rare.labelledByIDs)
	origDesc := slices.Clone(host.n.rare.describedByIDs)
	host.n.rare.labelledByIDs = []string{"wrong"}
	if verifyRelationAndAnonInvariants(tree, st, axRoot, true) == nil {
		t.Fatal("expected labelledByIDs mismatch")
	}
	host.n.rare.labelledByIDs = origLbl
	host.n.rare.describedByIDs = []string{"wrong"}
	if verifyRelationAndAnonInvariants(tree, st, axRoot, true) == nil {
		t.Fatal("expected describedByIDs mismatch")
	}
	host.n.rare.describedByIDs = origDesc

	// Redacted host retaining relation IDs.
	hostRN.flags |= flagRedacted
	if verifyRelationAndAnonInvariants(tree, st, axRoot, true) == nil {
		t.Fatal("expected redacted host retaining relation IDs mismatch")
	}
	hostRN.flags &^= flagRedacted

	// Prefix mismatch and st.byID collision in verifyAnonAliasMap.
	anonNID := tree.refs[anonRef]
	origAlias := st.anonAXIDByNode[anonNID]
	st.anonAXIDByNode[anonNID] = "bad_prefix"
	exported := map[NodeID]*semNode{anonNID: {nodeID: anonNID}}
	if verifyAnonAliasMap(st, exported, nil, map[NodeID]struct{}{anonNID: {}}) == nil {
		t.Fatal("expected bad prefix mismatch")
	}
	st.anonAXIDByNode[anonNID] = "pub-l"
	if verifyAnonAliasMap(st, exported, nil, map[NodeID]struct{}{anonNID: {}}) == nil {
		t.Fatal("expected st.byID collision mismatch")
	}
	st.anonAXIDByNode[anonNID] = origAlias

	// 4. compareSemNodeFields & compareAXNodeFields mismatches.
	otherSem := *host.n
	otherRare := *host.n.rare
	otherRare.labelledByIDs = []string{"diff"}
	otherSem.rare = &otherRare
	if compareSemNodeFields("host", host.n, &otherSem) == nil {
		t.Fatal("expected semNode labelledByIDs mismatch")
	}
	otherRare2 := *host.n.rare
	otherRare2.describedByIDs = []string{"diff"}
	otherSem.rare = &otherRare2
	if compareSemNodeFields("host", host.n, &otherSem) == nil {
		t.Fatal("expected semNode describedByIDs mismatch")
	}
	hostAX := findAXByID(axRoot, "host")
	otherAX := *hostAX
	otherAX.LabelFromRelation = !hostAX.LabelFromRelation
	if compareAXNodeFields("host", hostAX, &otherAX) == nil {
		t.Fatal("expected axNode LabelFromRelation mismatch")
	}
	otherAX2 := *hostAX
	otherAX2.LabelledByIDs = []string{"diff"}
	if compareAXNodeFields("host", hostAX, &otherAX2) == nil {
		t.Fatal("expected axNode LabelledByIDs mismatch")
	}
}

func TestSemanticsRelationsStableReexportPointerReuse(t *testing.T) {
	lblRef := NewRef()
	tick := NewState(0)
	root := Func(func(cx *Cx) Element {
		return Column(
			Text("StableLabel").Ref(lblRef),
			WithSemantics(NewSemantics().Role(RoleTextField).LabelledBy(lblRef).Build(), Div().ID("host")),
			Text("Tick "+string(rune('0'+tick.Get(cx)))).ID("tick"),
		)
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	h0, _ := hc.win.pipeline.tree.sem.tree.Find("host")
	tick.Set(1)
	hc.Frame()
	h1, _ := hc.win.pipeline.tree.sem.tree.Find("host")
	if h0 != h1 {
		t.Fatal("unchanged relation host pointer must be reused across unrelated sibling updates")
	}
}

func TestSemanticsRelationsCachePropagation(t *testing.T) {
	extLblRef, adOptRef := NewRef(), NewRef()
	extLabel := NewState("Initial")
	adLabel := NewState("Opt1")
	unrelated := NewState(0)

	adOptPresent := NewState(true)
	root := Func(func(cx *Cx) Element {
		// Unsemantic nested Div/Row wrappers force propagation through buildSplicedOut (Codex P1-1).
		wrappedRelHost := Div(Row(
			WithSemantics(
				NewSemantics().Role(RoleTextField).LabelledBy(extLblRef).Build(),
				Div().ID("wrapped-rel-host"),
			),
		))
		wrappedADHost := Div(Row(
			WithSemantics(
				NewSemantics().Role(RoleComboBox).ActiveDescendant(adOptRef).Build(),
				Div().ID("wrapped-ad-host"),
			),
		))
		var lblEl Element
		if extLabel.Get(cx) != "" {
			lblEl = Text(extLabel.Get(cx)).Ref(extLblRef)
		}
		var adOptEl Element
		if adOptPresent.Get(cx) {
			adOptEl = WithSemantics(NewSemantics().Role(RoleOption).Label(adLabel.Get(cx)).Build(), Div().ID("ad-opt").Ref(adOptRef))
		}
		return Column(
			lblEl,
			adOptEl,
			wrappedRelHost,
			wrappedADHost,
			Text("U "+string(rune('0'+unrelated.Get(cx)))).ID("u"),
		)
	})

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                400,
		Height:               300,
		Root:                 root,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()

	st0 := hc.win.pipeline.tree.sem.tree
	rh0, _ := st0.Find("wrapped-rel-host")
	if rh0.Label() != "Initial" {
		t.Fatalf("initial wrapped-rel-host label = %q, want Initial", rh0.Label())
	}
	adh0, _ := st0.Find("wrapped-ad-host")
	if adh0.ActiveDescendantID() != "ad-opt" {
		t.Fatalf("initial wrapped-ad-host ad = %q, want ad-opt", adh0.ActiveDescendantID())
	}

	// External relation target rename propagates through unsemantic wrapper chain.
	extLabel.Set("Renamed")
	hc.Frame()
	rh1, _ := hc.win.pipeline.tree.sem.tree.Find("wrapped-rel-host")
	if rh1.Label() != "Renamed" {
		t.Fatalf("after rename wrapped-rel-host label = %q, want Renamed", rh1.Label())
	}

	// External relation target removal clears relation ID and derived label.
	extLabel.Set("")
	hc.Frame()
	rh2, _ := hc.win.pipeline.tree.sem.tree.Find("wrapped-rel-host")
	if rh2.Label() != "" || rh2.LabelledByIDCount() != 0 {
		t.Fatalf("after removal wrapped-rel-host = (%q, %d), want empty/0", rh2.Label(), rh2.LabelledByIDCount())
	}

	// External relation target restoration rebinds cleanly.
	extLabel.Set("Restored")
	hc.Frame()
	rh3, _ := hc.win.pipeline.tree.sem.tree.Find("wrapped-rel-host")
	if rh3.Label() != "Restored" || rh3.LabelledByIDCount() != 1 {
		t.Fatalf("after restore wrapped-rel-host = (%q, %d), want Restored/1", rh3.Label(), rh3.LabelledByIDCount())
	}

	// ActiveDescendant-only subtree retains hasActiveDesc propagation independently:
	// remove target -> clears ActiveDescendantID, restore target -> rebinds.
	adLabel.Set("Opt2")
	unrelated.Set(1)
	hc.Frame()
	adh1, _ := hc.win.pipeline.tree.sem.tree.Find("wrapped-ad-host")
	if adh1.ActiveDescendantID() != "ad-opt" {
		t.Fatalf("after opt update wrapped-ad-host ad = %q, want ad-opt", adh1.ActiveDescendantID())
	}
	adOptPresent.Set(false)
	hc.Frame()
	adh2, _ := hc.win.pipeline.tree.sem.tree.Find("wrapped-ad-host")
	if adh2.ActiveDescendantID() != "" {
		t.Fatalf("after ad-opt removal wrapped-ad-host ad = %q, want empty", adh2.ActiveDescendantID())
	}
	adOptPresent.Set(true)
	hc.Frame()
	adh3, _ := hc.win.pipeline.tree.sem.tree.Find("wrapped-ad-host")
	if adh3.ActiveDescendantID() != "ad-opt" {
		t.Fatalf("after ad-opt restore wrapped-ad-host ad = %q, want ad-opt", adh3.ActiveDescendantID())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}

func TestSemanticsRelationsExtraGuardsAndExports(t *testing.T) {
	// appendAnonTarget empty path, assignAnonAliases tie-break + semNodeByID collision, resolveRefListTargets empty axID.
	tStore := newTreeStore(NewApp())
	tr1, tr2, tr3 := NewRef(), NewRef(), NewRef()
	root := Column(
		Text("T1").Ref(tr1),
		Text("T2").Ref(tr2),
		Text("T3").Ref(tr3),
	)
	hc := newHeadlessCore(corebridge.HeadlessConfig{Width: 300, Height: 200, Root: root})
	defer hc.Close()
	tree := hc.win.pipeline.tree
	n1 := tree.arena.resolve(tree.refs[tr1])
	n2 := tree.arena.resolve(tree.refs[tr2])
	n3 := tree.arena.resolve(tree.refs[tr3])
	var seen map[NodeID]struct{}
	var dst []anonRelationTarget
	origP1 := tree.ids.pathByID[n1.id]
	tree.ids.pathByID[n1.id] = ""
	appendAnonTarget(tree, n1, &seen, &dst)
	tree.ids.pathByID[n1.id] = origP1
	if len(dst) != 0 {
		t.Fatal("empty path target should be skipped")
	}
	// assignAnonAliases tie-break on identical path + semNodeByID collision loop.
	taken := make(map[string]struct{})
	nextAnon := make(map[NodeID]string)
	tree.ids.semNodeByID[anonRelationPrefix+"same"] = n3.id
	tree.ids.semNodeByID[anonRelationPrefix+"same#2"] = n3.id
	assignAnonAliases(tree, []anonRelationTarget{
		{id: n2.id, path: "same"},
		{id: n1.id, path: "same"},
	}, anonRelationPrefix, taken, nextAnon)
	delete(tree.ids.semNodeByID, anonRelationPrefix+"same")
	delete(tree.ids.semNodeByID, anonRelationPrefix+"same#2")
	if nextAnon[n1.id] != anonRelationPrefix+"same#3" || nextAnon[n2.id] != anonRelationPrefix+"same#4" {
		t.Fatalf("assignAnonAliases tie-break/collision = (%q, %q)", nextAnon[n1.id], nextAnon[n2.id])
	}
	// resolveRefListTargets skips target with empty semID and missing anonMap entry.
	rAnon := NewRef()
	tree.refs[rAnon] = n1.id
	list := makeSemRefList([]*Ref{rAnon})
	var resMap map[NodeID]resolvedRelTarget
	resolveRefListTargets(tree, n2.id, &list, nil, &resMap)
	if len(resMap) != 0 {
		t.Fatalf("expected missing axID target skipped, got %+v", resMap)
	}

	// compareSemanticExports mismatch branches (core/verify_incremental.go:2684..2699).
	makePipe := func() *framePipeline {
		app := NewApp()
		ts := newTreeStore(app)
		fp := newFramePipeline(ts, nil)
		ts.sem.tree = &SemanticTree{root: &semNode{role: RoleWindow}, byID: map[string]*semNode{}}
		return fp
	}
	pMain, pRef := makePipe(), makePipe()
	pMain.tree.sem.tree.needsRedaction = true
	if compareSemanticExports(pMain, pRef, nil) == nil {
		t.Fatal("expected needsRedaction mismatch")
	}
	pMain, pRef = makePipe(), makePipe()
	pMain.tree.sem.tree.root.role = RoleGroup
	if compareSemanticExports(pMain, pRef, nil) == nil {
		t.Fatal("expected compareSemNodeTrees mismatch")
	}
	pMain, pRef = makePipe(), makePipe()
	pMain.tree.sem.tree.byID["a"] = &semNode{nodeID: 1, id: "a"}
	if compareSemanticExports(pMain, pRef, nil) == nil {
		t.Fatal("expected compareSemByID mismatch")
	}
	pMain, pRef = makePipe(), makePipe()
	pMain.tree.sem.tree.anonAXIDByNode = map[NodeID]string{1: anonRelationPrefix + "x"}
	if compareSemanticExports(pMain, pRef, nil) == nil {
		t.Fatal("expected compareAnonAXIDMaps mismatch")
	}
	pMain, pRef = makePipe(), makePipe()
	pMain.tree.sem.relationHosts = map[NodeID]struct{}{1: {}}
	if compareSemanticExports(pMain, pRef, nil) == nil {
		t.Fatal("expected compareRelationHosts mismatch")
	}
	pMain, pRef = makePipe(), makePipe()
	pMain.tree.sem.tree.anonAXIDByNode = map[NodeID]string{999: anonRelationPrefix + "ghost"}
	pRef.tree.sem.tree.anonAXIDByNode = map[NodeID]string{999: anonRelationPrefix + "ghost"}
	if compareSemanticExports(pMain, pRef, map[NodeID]NodeID{999: 999}) == nil {
		t.Fatal("expected verifyRelationAndAnonInvariants mismatch")
	}
	pMain, pRef = makePipe(), makePipe()
	pMain.tree.sem.semHash = 1
	pRef.tree.sem.semHash = 2
	if compareSemanticExports(pMain, pRef, nil) == nil {
		t.Fatal("expected semHash mismatch")
	}

	// expectedRelationIDs empty/dup skip, verifyAnonAliasMap extra branches, verifyRelationAndAnonInvariants AX mismatch.
	r1 := NewRef()
	tStore.refs = map[*Ref]NodeID{r1: n1.id}
	dupList := makeSemRefList([]*Ref{r1})
	exported := map[NodeID]*semNode{n1.id: {nodeID: n1.id, id: ""}}
	if got := expectedRelationIDs(tStore, &SemanticTree{}, exported, n2.id, &dupList, nil, map[NodeID]struct{}{}); len(got) != 0 {
		t.Fatalf("expected empty id skipped, got %v", got)
	}
	badAnonSt := &SemanticTree{anonAXIDByNode: map[NodeID]string{1: anonRelationPrefix + "a", 2: anonRelationPrefix + "b"}}
	if verifyAnonAliasMap(badAnonSt, nil, map[NodeID]struct{}{1: {}}, nil) == nil {
		t.Fatal("expected anonAXIDByNode len mismatch")
	}
	ghostSt := &SemanticTree{anonAXIDByNode: map[NodeID]string{1: anonRelationPrefix + "a"}}
	if verifyAnonAliasMap(ghostSt, nil, map[NodeID]struct{}{2: {}}, nil) == nil {
		t.Fatal("expected ghost anonAXIDByNode mismatch")
	}
	missingExportSt := &SemanticTree{anonAXIDByNode: map[NodeID]string{1: anonRelationPrefix + "a"}}
	if verifyAnonAliasMap(missingExportSt, map[NodeID]*semNode{}, nil, map[NodeID]struct{}{1: {}}) == nil {
		t.Fatal("expected missing exported node mismatch")
	}
	nonAnonSt := &SemanticTree{anonAXIDByNode: map[NodeID]string{1: anonRelationPrefix + "a"}}
	if verifyAnonAliasMap(nonAnonSt, map[NodeID]*semNode{1: {nodeID: 1, id: "explicit"}}, nil, map[NodeID]struct{}{1: {}}) == nil {
		t.Fatal("expected non-anonymous node mismatch")
	}
	badPrefixSt := &SemanticTree{anonAXIDByNode: map[NodeID]string{1: "bad_prefix"}}
	if verifyAnonAliasMap(badPrefixSt, map[NodeID]*semNode{1: {nodeID: 1}}, nil, map[NodeID]struct{}{1: {}}) == nil {
		t.Fatal("expected bad prefix mismatch")
	}
	collideSt := &SemanticTree{
		byID:           map[string]*semNode{anonRelationPrefix + "a": {nodeID: 2}},
		anonAXIDByNode: map[NodeID]string{1: anonRelationPrefix + "a"},
	}
	if verifyAnonAliasMap(collideSt, map[NodeID]*semNode{1: {nodeID: 1}}, nil, map[NodeID]struct{}{1: {}}) == nil {
		t.Fatal("expected byID collision mismatch")
	}
	badAXSt := &SemanticTree{root: &semNode{role: RoleWindow}}
	if verifyRelationAndAnonInvariants(tree, badAXSt, &platform.AXNode{ID: "wrong-root"}, true) == nil {
		t.Fatal("expected verifyAXIDUniquenessAndAnonTargets mismatch")
	}
}

func TestSemanticsTextLinkValuePresenceThreeFrames(t *testing.T) {
	// 1. Keyed element toggled unset -> Value("") -> unset through real Frame() + VerifyIncremental().
	mode := NewState(0)
	keyedRoot := Func(func(cx *Cx) Element {
		sb := NewSemantics().Role(RoleLink).Label("Docs")
		if mode.Get(cx) == 1 {
			sb.Value("")
		}
		return Column(WithSemantics(sb.Build(), Div().Key("k-link").ID("k-link")))
	})
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                300,
		Height:               120,
		Root:                 keyedRoot,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	for _, next := range []int{1, 2} {
		mode.Set(next)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("mode %d VerifyIncremental failed: %v", next, err)
		}
	}

	// 2. Real keyed kindTextLink toggling unset Value -> explicit Value("") -> unset Value
	// must flip dirtySemantics and refresh both SemNode.Value and AXNode.Value (href -> "" -> href).
	const href = "https://docs.example/guide"
	richRoot := Column(Rich(Span("Docs").Href(href)).ID("rich-link"))
	hcLink := newHeadlessCore(corebridge.HeadlessConfig{
		Width:  300,
		Height: 120,
		Root:   richRoot,
	})
	defer hcLink.Close()

	tree := hcLink.win.pipeline.tree
	parent := tree.arena.resolve(tree.ids.semNodeByID["rich-link"])
	if parent == nil || len(parent.children) != 1 || parent.children[0].kind != kindTextLink {
		t.Fatalf("expected single kindTextLink child under rich-link, got %+v", parent)
	}
	linkNode := parent.children[0]
	linkCold := linkNode.ensureCold()
	exportAndFind := func() (SemNode, *platform.AXNode) {
		t.Helper()
		hcLink.win.pipeline.runSemanticsExportPhase(tree.rootNode(), 300, 120, true)
		var foundSem SemNode
		for d := range tree.sem.tree.Root().Descendants() {
			if d.NodeID() == linkNode.id {
				foundSem = d
				break
			}
		}
		if !foundSem.Valid() {
			t.Fatal("missing exported kindTextLink SemNode")
		}
		var walkAX func(*platform.AXNode) *platform.AXNode
		walkAX = func(n *platform.AXNode) *platform.AXNode {
			if n == nil {
				return nil
			}
			if n.ID == foundSem.ID() && n.Role == "link" {
				return n
			}
			for _, ch := range n.Children {
				if hit := walkAX(ch); hit != nil {
					return hit
				}
			}
			return nil
		}
		ax := walkAX(tree.sem.axRoot)
		if ax == nil {
			t.Fatal("missing exported kindTextLink AXNode")
		}
		return foundSem, ax
	}

	// Frame 1: unset Value -> falls back to href.
	syncNodeSemantics(tree, linkNode, linkCold, NewSemantics().Role(RoleLink).Build().spec)
	s0, ax0 := exportAndFind()
	if s0.Value() != href || ax0.Value != href {
		t.Fatalf("frame 1 (unset Value) got sem=%q ax=%q, want %q", s0.Value(), ax0.Value, href)
	}

	// Frame 2: explicit Value("") -> must mark dirtySemantics and emit empty Value.
	syncNodeSemantics(tree, linkNode, linkCold, NewSemantics().Role(RoleLink).Value("").Build().spec)
	if linkNode.dirty&dirtySemantics == 0 {
		t.Fatal(`frame 2 (unset -> Value("")) did not mark dirtySemantics`)
	}
	s1, ax1 := exportAndFind()
	if s1.Value() != "" || ax1.Value != "" {
		t.Fatalf(`frame 2 (explicit Value("")) got sem=%q ax=%q, want empty`, s1.Value(), ax1.Value)
	}

	// Frame 3: unset Value again -> must mark dirtySemantics and restore href.
	syncNodeSemantics(tree, linkNode, linkCold, NewSemantics().Role(RoleLink).Build().spec)
	if linkNode.dirty&dirtySemantics == 0 {
		t.Fatal(`frame 3 (Value("") -> unset) did not mark dirtySemantics`)
	}
	s2, ax2 := exportAndFind()
	if s2.Value() != href || ax2.Value != href {
		t.Fatalf("frame 3 (restored unset Value) got sem=%q ax=%q, want %q", s2.Value(), ax2.Value, href)
	}
}

func TestSemanticsPresentationalDescendantsInvariants(t *testing.T) {
	t.Parallel()

	// Exercise nil guards on new helpers (D3612).
	if nodeSemPresentationalDescendants(nil) || nodeSemPrunesDescendants(nil) || nodeUsesPresentationalCollectText(nil) {
		t.Fatal("nil node helpers must return false")
	}
	if nodeUsesPresentationalCollectText(&RenderNode{}) || nodeSemPrunesDescendants(&RenderNode{}) {
		t.Fatal("cold-nil node helpers must return false")
	}

	t.Run("invariant1_exclude_descendants_takes_precedence", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  240,
			Height: 160,
			Root: Column(
				WithSemantics(
					NewSemantics().Role(RoleGroup).PresentationalDescendants(true).ExcludeDescendants(true).Build(),
					Div().ID("both-group").Child(
						Div().ID("both-child").Child(Text("ShouldNotCollect")),
					),
				),
				WithSemantics(
					NewSemantics().Role(RoleRadio).PresentationalDescendants(true).ExcludeDescendants(true).Build(),
					Div().ID("both-radio").Child(
						Text("RadioHiddenText"),
					),
				),
			),
		})
		defer hc.Close()

		st := hc.win.pipeline.tree.sem.tree
		grp, ok := st.Find("both-group")
		if !ok || grp.Label() != "" || grp.ChildCount() != 0 {
			t.Fatalf("both-group got ok=%v label=%q children=%d, want ok, empty label, 0 children",
				ok, grp.Label(), grp.ChildCount())
		}
		if _, found := st.Find("both-child"); found {
			t.Fatal("both-child must be pruned when ExcludeDescendants and PresentationalDescendants are both set")
		}
		rad, ok := st.Find("both-radio")
		if !ok || rad.Label() != "" || rad.ChildCount() != 0 {
			t.Fatalf("both-radio got ok=%v label=%q children=%d, want ok, empty label, 0 children",
				ok, rad.Label(), rad.ChildCount())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("invariant2_non_control_collect_text_cache_invalidation_and_toggle_lifecycle", func(t *testing.T) {
		t.Parallel()
		dynText := NewState("Initial")
		presentational := NewState(true)
		attachSem := NewState(true)
		explicitLabel := NewState("")
		hasExplicit := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  240,
			Height: 160,
			Root: Func(func(cx *Cx) Element {
				inner := Div().ID("host").Style(NewStyle().Width(180).Height(40).Build()).Child(
					Div().ID("inner-child").Child(Text(dynText.Get(cx))),
				)
				if !attachSem.Get(cx) {
					return inner
				}
				sb := NewSemantics().Role(RoleGroup).PresentationalDescendants(presentational.Get(cx))
				if hasExplicit.Get(cx) {
					sb.Label(explicitLabel.Get(cx))
				}
				return WithSemantics(sb.Build(), inner)
			}),
		})
		defer hc.Close()

		// Frame 1: PresentationalDescendants(true) prunes inner-child and derives "Initial" on RoleGroup.
		st := hc.win.pipeline.tree.sem.tree
		host, ok := st.Find("host")
		if !ok || host.Label() != "Initial" || host.ChildCount() != 0 {
			t.Fatalf("frame 1 host: ok=%v label=%q children=%d", ok, host.Label(), host.ChildCount())
		}
		if _, found := st.Find("inner-child"); found {
			t.Fatal("frame 1 inner-child must be pruned")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 1 VerifyIncremental: %v", err)
		}

		// Frame 2: Mutating descendant text inside fixed-size host must invalidate host's semantic cache via subDirtySemantics.
		dynText.Set("Updated")
		hc.Frame()
		host, _ = hc.win.pipeline.tree.sem.tree.Find("host")
		if got := host.Label(); got != "Updated" {
			t.Fatalf("frame 2 host label = %q, want %q", got, "Updated")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 2 VerifyIncremental: %v", err)
		}

		// Frame 3: Explicit Label("") suppresses collectText even under PresentationalDescendants(true).
		hasExplicit.Set(true)
		explicitLabel.Set("")
		hc.Frame()
		host, _ = hc.win.pipeline.tree.sem.tree.Find("host")
		if got := host.Label(); got != "" {
			t.Fatalf("frame 3 explicit empty label got %q, want empty", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 3 VerifyIncremental: %v", err)
		}

		// Frame 4: Clear explicit label, turn PresentationalDescendants(false) -> inner-child reappears in Track B.
		hasExplicit.Set(false)
		presentational.Set(false)
		hc.Frame()
		st = hc.win.pipeline.tree.sem.tree
		if _, found := st.Find("inner-child"); !found {
			t.Fatal("frame 4 inner-child must reappear after PresentationalDescendants(false)")
		}
		host, _ = st.Find("host")
		if got := host.Label(); got != "" {
			t.Fatalf("frame 4 non-presentational RoleGroup label = %q, want empty", got)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 4 VerifyIncremental: %v", err)
		}

		// Frame 5: Re-enable PresentationalDescendants(true), then detach WithSemantics entirely (exercises nextRaw==nil visChanged).
		presentational.Set(true)
		hc.Frame()
		if _, found := hc.win.pipeline.tree.sem.tree.Find("inner-child"); found {
			t.Fatal("frame 5a inner-child must be pruned again")
		}
		attachSem.Set(false)
		hc.Frame()
		if _, found := hc.win.pipeline.tree.sem.tree.Find("inner-child"); !found {
			t.Fatal("frame 5b inner-child must reappear after detaching WithSemantics")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 5b VerifyIncremental: %v", err)
		}
	})

	t.Run("invariant3_skips_label_boundaries_while_respecting_visibility_redaction_overlay_and_exclude", func(t *testing.T) {
		t.Parallel()
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: WithSemantics(
				NewSemantics().Role(RoleRadio).PresentationalDescendants(true).Build(),
				Div().ID("rich-radio").Style(NewStyle().Width(260).Height(120).Build()).Children(
					WithSemantics(NewSemantics().Role(RoleParagraph).Build(), Div(Text("ParaText"))),
					WithSemantics(NewSemantics().Role(RoleListItem).Build(), Div(Text("ItemText"))),
					WithSemantics(NewSemantics().Role(RoleStatus).Build(), Div(Text("StatusText"))),
					WithSemantics(NewSemantics().Live(LivePolite).Build(), Div(Text("LiveText"))),
					Text("PrivText").Private(),
					// Must still be skipped:
					WithSemantics(NewSemantics().Hidden(true).Build(), Text("SemHiddenText")),
					Div().Style(NewStyle().Hidden(true).Build()).Child(Text("DisplayNoneText")),
					Div().Style(NewStyle().Opacity(0).Build()).Child(Text("ZeroOpacityText")),
					Div().Private().Child(
						ErrorBoundary(
							func(*Cx) Element { panic("boom") },
							func(error, func()) Element { return Text("RedactedText") },
						),
					),
					WithSemantics(NewSemantics().ExcludeDescendants(true).Build(), Div(Text("SubExcludedText"))),
					Rich(Span("LinkText").Href("https://example.com")),
					Overlay(OverlaySpec{
						Position: &Point{X: 10, Y: 10},
						Content:  func(*Cx) Element { return Div().ID("ov-indep").Child(Text("OverlayText")) },
					}),
				),
			),
		})
		defer hc.Close()

		st := hc.win.pipeline.tree.sem.tree
		rad, ok := st.Find("rich-radio")
		if !ok {
			t.Fatal("rich-radio must be exported")
		}
		want := "ParaText ItemText StatusText LiveText PrivText LinkText"
		if rad.Label() != want {
			t.Fatalf("rich-radio Label = %q, want %q", rad.Label(), want)
		}
		if !rad.Private() {
			t.Fatal("rich-radio must lift Private() from collected private descendant text")
		}
		if rad.ChildCount() != 0 {
			t.Fatalf("rich-radio must prune all same-layer descendants, got %d children", rad.ChildCount())
		}
		// Independent overlay layer remains exported.
		if _, found := st.Find("ov-indep"); !found {
			t.Fatal("independent Overlay child must remain exported")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental: %v", err)
		}
	})

	t.Run("invariant4_relation_target_boundaries_and_host_as_relation_target", func(t *testing.T) {
		t.Parallel()
		hostRef := NewRef()
		prunedChildRef := NewRef()
		activePrunedRef := NewRef()
		hostText := NewState("Plan Pro")

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:  300,
			Height: 200,
			Root: Func(func(cx *Cx) Element {
				return Column(
					WithSemantics(
						NewSemantics().Role(RoleGroup).PresentationalDescendants(true).Build(),
						Div().ID("pres-host").Ref(hostRef).Children(
							WithSemantics(NewSemantics().Role(RoleParagraph).Build(),
								Div().ID("pruned-lbl").Ref(prunedChildRef).Child(Text(hostText.Get(cx)))),
							WithSemantics(NewSemantics().Role(RoleOption).Build(),
								Div().ID("pruned-opt").Ref(activePrunedRef).Child(Text("Monthly"))),
						),
					),
					// Host referencing pruned descendant targets: must be dropped from LabelledBy/DescribedBy/ActiveDescendant.
					WithSemantics(
						NewSemantics().Role(RoleButton).
							LabelledBy(prunedChildRef).
							DescribedBy(prunedChildRef).
							ActiveDescendant(activePrunedRef).Build(),
						Div().ID("ref-pruned").Style(NewStyle().Width(80).Height(30).Build()),
					),
					// Host referencing pres-host itself: must resolve pres-host and extract presentational text via collectText.
					WithSemantics(
						NewSemantics().Role(RoleButton).LabelledBy(hostRef).Build(),
						Div().ID("ref-host-lbl").Style(NewStyle().Width(80).Height(30).Build()),
					),
					WithSemantics(
						NewSemantics().Role(RoleButton).Label("Subscribe").DescribedBy(hostRef).Build(),
						Div().ID("ref-host-desc").Style(NewStyle().Width(80).Height(30).Build()),
					),
				)
			}),
		})
		defer hc.Close()

		st := hc.win.pipeline.tree.sem.tree
		if _, found := st.Find("pruned-lbl"); found {
			t.Fatal("strict descendant pruned-lbl must not exist in Track B")
		}
		if _, found := st.Find("pruned-opt"); found {
			t.Fatal("strict descendant pruned-opt must not exist in Track B")
		}
		refPruned, ok := st.Find("ref-pruned")
		if !ok {
			t.Fatal("ref-pruned must be exported")
		}
		if refPruned.LabelledByIDCount() != 0 || refPruned.DescribedByIDCount() != 0 || refPruned.ActiveDescendantID() != "" {
			t.Fatalf("pruned descendants leaked into relations: lb=%d db=%d ad=%q",
				refPruned.LabelledByIDCount(), refPruned.DescribedByIDCount(), refPruned.ActiveDescendantID())
		}

		refHostLbl, _ := st.Find("ref-host-lbl")
		if got := refHostLbl.Label(); got != "Plan Pro Monthly" {
			t.Fatalf("ref-host-lbl derived label = %q, want %q", got, "Plan Pro Monthly")
		}
		if refHostLbl.LabelledByIDCount() != 1 || refHostLbl.LabelledByID(0) != "pres-host" {
			t.Fatalf("ref-host-lbl LabelledByIDs count=%d id0=%q, want [pres-host]",
				refHostLbl.LabelledByIDCount(), refHostLbl.LabelledByID(0))
		}
		refHostDesc, _ := st.Find("ref-host-desc")
		if got := refHostDesc.Description(); got != "Plan Pro Monthly" {
			t.Fatalf("ref-host-desc derived description = %q, want %q", got, "Plan Pro Monthly")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 1 VerifyIncremental: %v", err)
		}

		// Updating descendant text under pres-host propagates to both pres-host and relation hosts.
		hostText.Set("Plan Max")
		hc.Frame()
		st = hc.win.pipeline.tree.sem.tree
		presHost, _ := st.Find("pres-host")
		if got := presHost.Label(); got != "Plan Max Monthly" {
			t.Fatalf("frame 2 pres-host label = %q, want %q", got, "Plan Max Monthly")
		}
		refHostLbl, _ = st.Find("ref-host-lbl")
		if got := refHostLbl.Label(); got != "Plan Max Monthly" {
			t.Fatalf("frame 2 ref-host-lbl label = %q, want %q", got, "Plan Max Monthly")
		}
		refHostDesc, _ = st.Find("ref-host-desc")
		if got := refHostDesc.Description(); got != "Plan Max Monthly" {
			t.Fatalf("frame 2 ref-host-desc description = %q, want %q", got, "Plan Max Monthly")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("frame 2 VerifyIncremental: %v", err)
		}
	})
}

func TestSemanticsDisabledExportAndAXNodeContract(t *testing.T) {
	t.Parallel()

	sampleAct := NewAction("sem.dis.named", Read)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:  300,
		Height: 200,
		Root: Column(
			WithSemantics(
				NewSemantics().Role(RoleButton).Disabled(true).OnActivate(func(*Cx) {}).Build(),
				Div().ID("sem-dis-focus").Focusable(true).Action(sampleAct).
					On(sampleAct.Handle(func(*Cx) error { return nil })).
					Style(NewStyle().Width(80).Height(24).Build()),
			),
			WithSemantics(
				NewSemantics().Role(RoleButton).Disabled(true).OnActivate(func(*Cx) {}).Build(),
				Div().ID("sem-dis-nofocus").Style(NewStyle().Width(80).Height(24).Build()),
			),
			WithSemantics(
				NewSemantics().Role(RoleButton).Disabled(false).OnActivate(func(*Cx) {}).Build(),
				Div().ID("phys-dis").Disabled(true).Focusable(true).
					On(sampleAct.Handle(func(*Cx) error { return nil })).
					Style(NewStyle().Width(80).Height(24).Build()),
			),
			WithSemantics(
				NewSemantics().Role(RoleButton).Disabled(true).OnActivate(func(*Cx) {}).Build(),
				Div().ID("both-dis").Disabled(true).Focusable(true).
					Style(NewStyle().Width(80).Height(24).Build()),
			),
		),
	})
	defer hc.Close()

	st := hc.win.pipeline.tree.sem.tree
	axRoot := hc.win.pipeline.tree.ensureAXExported()
	findAX := func(id string) *platform.AXNode {
		var walk func(*platform.AXNode) *platform.AXNode
		walk = func(n *platform.AXNode) *platform.AXNode {
			if n == nil {
				return nil
			}
			if n.ID == id {
				return n
			}
			for _, ch := range n.Children {
				if hit := walk(ch); hit != nil {
					return hit
				}
			}
			return nil
		}
		return walk(axRoot)
	}

	cases := []struct {
		id       string
		wantDis  bool
		wantPhys bool
		wantFoc  bool
	}{
		{"sem-dis-focus", true, false, true},
		{"sem-dis-nofocus", true, false, false},
		{"phys-dis", true, true, false},
		{"both-dis", true, true, false},
	}
	for _, tc := range cases {
		sn, ok := st.Find(tc.id)
		if !ok {
			t.Fatalf("missing SemNode %q", tc.id)
		}
		ax := findAX(tc.id)
		if ax == nil {
			t.Fatalf("missing AXNode %q", tc.id)
		}
		if sn.Disabled() != tc.wantDis || ax.Disabled != tc.wantDis {
			t.Fatalf("%s disabled mismatch: sem=%v ax=%v want=%v", tc.id, sn.Disabled(), ax.Disabled, tc.wantDis)
		}
		if semNodePhysDisabled(sn) != tc.wantPhys {
			t.Fatalf("%s physDisabled = %v, want %v", tc.id, semNodePhysDisabled(sn), tc.wantPhys)
		}
		if sn.HasAction("focus") != tc.wantFoc || slices.Contains(ax.Actions, "focus") != tc.wantFoc {
			t.Fatalf("%s focus mismatch: sem=%v ax=%v want=%v", tc.id, sn.HasAction("focus"), slices.Contains(ax.Actions, "focus"), tc.wantFoc)
		}
		namedCount := 0
		if sn.n != nil && sn.n.rare != nil {
			namedCount = len(sn.n.rare.namedActions)
		}
		if sn.HasAction("activate") || slices.Contains(ax.Actions, "press") || namedCount != 0 {
			t.Fatalf("%s leaked non-focus action: actions=%v named=%d", tc.id, ax.Actions, namedCount)
		}
	}
}
