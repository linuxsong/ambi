package core

import (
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
		OnSetValue(func(*Cx, string) {}).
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
					OnSetValue(func(*Cx, string) {}).Build(),
					Div().ID("pwd-edit"),
				),
				WithSemantics(NewSemantics().Role(RoleTextField).Secure(true).ReadOnly(true).Value("hunter2").
					OnSetValue(func(*Cx, string) {}).Build(),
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
