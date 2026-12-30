package win32

import "testing"

func TestUIAAnnounceParams(t *testing.T) {
	cases := []struct {
		name      string
		assertive bool
		wantKind  int32
		wantProc  int32
		wantActID string
		wantLive  int32
	}{
		{
			name:      "polite",
			assertive: false,
			wantKind:  uiaNotificationKindActionCompleted,
			wantProc:  uiaNotificationProcessingCurrentThenMostRecent,
			wantActID: uiaAnnounceActivityID,
			wantLive:  uiaLiveSettingPolite,
		},
		{
			name:      "assertive",
			assertive: true,
			wantKind:  uiaNotificationKindActionCompleted,
			wantProc:  uiaNotificationProcessingImportantMostRecent,
			wantActID: uiaAnnounceActivityID,
			wantLive:  uiaLiveSettingAssertive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			kind, proc, actID := uiaNotificationParams(tc.assertive)
			if kind != tc.wantKind || proc != tc.wantProc || actID != tc.wantActID {
				t.Fatalf("uiaNotificationParams(%v) = (%d, %d, %q), want (%d, %d, %q)",
					tc.assertive, kind, proc, actID, tc.wantKind, tc.wantProc, tc.wantActID)
			}
			if got := uiaLiveSettingForAssertive(tc.assertive); got != tc.wantLive {
				t.Fatalf("uiaLiveSettingForAssertive(%v) = %d, want %d", tc.assertive, got, tc.wantLive)
			}
		})
	}
}

func TestUIAAnnounceStateLifecycle(t *testing.T) {
	var st uiaAnnounceState
	if st.hasPending() || st.fallbackSlotActive() {
		t.Fatalf("zero state should be idle: %+v", st)
	}
	if got := st.planFallbackStep(); got != uiaFallbackNone {
		t.Fatalf("empty planFallbackStep = %d, want %d", got, uiaFallbackNone)
	}
	if _, ok := st.pop(); ok {
		t.Fatal("empty pop should return false")
	}

	// Empty messages are ignored.
	st.enqueue("", false)
	if st.hasPending() {
		t.Fatal("empty message must not enqueue")
	}

	// Enqueue two identical messages and verify the full single-step state machine:
	// Attach -> EmitName -> EmitLive -> EmitRegion -> ClearName -> ClearLive ->
	// EmitName -> EmitLive -> EmitRegion.
	st.enqueue("Saved", false)
	st.enqueue("Saved", true)
	if !st.hasPending() {
		t.Fatal("expected pending after enqueue")
	}
	if got := st.planFallbackStep(); got != uiaFallbackAttach {
		t.Fatalf("plan without slot = %d, want attach", got)
	}

	slot := &uiaNodeRecord{runtimeID: 42, props: uiaLiveFallbackProps("", uiaLiveSettingOff)}
	st.liveFallbackSlot = slot
	if !st.fallbackSlotActive() {
		t.Fatal("expected active fallback slot")
	}
	if got := st.planFallbackStep(); got != uiaFallbackEmitName {
		t.Fatalf("first step = %d, want emitName", got)
	}
	slot.props.name = "Saved"
	if got := st.planFallbackStep(); got != uiaFallbackEmitLive {
		t.Fatalf("second step = %d, want emitLive", got)
	}
	slot.props.liveSetting = uiaLiveSettingPolite
	if got := st.planFallbackStep(); got != uiaFallbackEmitRegion {
		t.Fatalf("third step = %d, want emitRegion", got)
	}
	item, ok := st.pop()
	if !ok || item.message != "Saved" || item.assertive {
		t.Fatalf("first pop = (%+v, %v), want Saved polite", item, ok)
	}
	st.lastFallbackMsg = item.message

	// Duplicate message steps through ClearName -> ClearLive before re-emitting.
	if got := st.planFallbackStep(); got != uiaFallbackClearName {
		t.Fatalf("duplicate step 1 = %d, want clearName", got)
	}
	slot.props.name = ""
	if got := st.planFallbackStep(); got != uiaFallbackClearLive {
		t.Fatalf("duplicate step 2 = %d, want clearLive", got)
	}
	slot.props.liveSetting = uiaLiveSettingOff
	// Even if lastFallbackMsg were still stale after both props cleared, plan advances to EmitName.
	if got := st.planFallbackStep(); got != uiaFallbackEmitName {
		t.Fatalf("duplicate post-clear with stale lastFallbackMsg = %d, want emitName", got)
	}
	st.lastFallbackMsg = ""
	slot.props.name = "Saved"
	if got := st.planFallbackStep(); got != uiaFallbackEmitLive {
		t.Fatalf("duplicate step 4 = %d, want emitLive", got)
	}
	slot.props.liveSetting = uiaLiveSettingAssertive
	if got := st.planFallbackStep(); got != uiaFallbackEmitRegion {
		t.Fatalf("duplicate step 5 = %d, want emitRegion", got)
	}
	item, ok = st.pop()
	if !ok || item.message != "Saved" || !item.assertive {
		t.Fatalf("second pop = (%+v, %v), want Saved assertive", item, ok)
	}
	if st.hasPending() {
		t.Fatal("queue should be empty after popping both items")
	}

	// pendingRemovedRID keeps hasPending true until flushed.
	st.pendingRemovedRID = 42
	if !st.hasPending() {
		t.Fatal("pendingRemovedRID must keep hasPending true")
	}
	st.pendingRemovedRID = 0
	st.enqueue("Pending", false)
	gen0 := st.clearGen
	st.clearQueue()
	if st.clearGen != gen0+1 {
		t.Fatalf("clearQueue gen = %d, want %d", st.clearGen, gen0+1)
	}
	st.clearQueue() // idempotent on empty queue, still advances clearGen
	if st.clearGen != gen0+2 {
		t.Fatalf("empty clearQueue gen = %d, want %d", st.clearGen, gen0+2)
	}
	if st.hasPending() {
		t.Fatal("clearQueue should empty queue")
	}

	// pushFront ignores empty messages and restores ordering ahead of later items.
	st.pushFront(uiaAnnouncement{message: "", assertive: true})
	if st.hasPending() {
		t.Fatal("empty pushFront must not enqueue")
	}
	st.enqueue("Second", false)
	st.pushFront(uiaAnnouncement{message: "First", assertive: true})
	first, ok := st.pop()
	if !ok || first.message != "First" || !first.assertive {
		t.Fatalf("pushFront first pop = (%+v, %v), want First assertive", first, ok)
	}
	second, ok := st.pop()
	if !ok || second.message != "Second" || second.assertive {
		t.Fatalf("pushFront second pop = (%+v, %v), want Second polite", second, ok)
	}

	// Primary fallback transition respects clearGen and keeps forceFallback sticky.
	var primary uiaAnnounceState
	if primary.canUsePrimary(false) || !primary.canUsePrimary(true) {
		t.Fatalf("initial canUsePrimary unexpected: false=%v true=%v", primary.canUsePrimary(false), primary.canUsePrimary(true))
	}
	primary.enqueue("B", false)
	staleGen := primary.clearGen
	primary.clearQueue()
	primary.handlePrimaryNotImpl(uiaAnnouncement{message: "Stale", assertive: true}, staleGen)
	if primary.canUsePrimary(true) || primary.hasPending() {
		t.Fatalf("handlePrimaryNotImpl with stale gen unexpected: canUse=%v pending=%v", primary.canUsePrimary(true), primary.hasPending())
	}
	primary.enqueue("Later", false)
	primary.handlePrimaryNotImpl(uiaAnnouncement{message: "Requeue", assertive: true}, primary.clearGen)
	if primary.canUsePrimary(true) {
		t.Fatal("forceFallback must stay sticky after handlePrimaryNotImpl")
	}
	requeued, ok := primary.pop()
	if !ok || requeued.message != "Requeue" || !requeued.assertive {
		t.Fatalf("requeued item = (%+v, %v), want Requeue assertive", requeued, ok)
	}
	later, ok := primary.pop()
	if !ok || later.message != "Later" || later.assertive {
		t.Fatalf("following item = (%+v, %v), want Later polite", later, ok)
	}

	// Retired slot is reported inactive.
	slot.retired = true
	if st.fallbackSlotActive() {
		t.Fatal("retired slot must not be active")
	}
}

func TestUIALiveFallbackProps(t *testing.T) {
	props := uiaLiveFallbackProps("Build done", uiaLiveSettingPolite)
	if props.controlType != uiaControlTypeGroup || props.ariaRole != "status" {
		t.Fatalf("unexpected fallback role/type: %+v", props)
	}
	if !props.isControl || !props.isContent || !props.offscreen {
		t.Fatalf("fallback must be control+content offscreen: control=%v content=%v offscreen=%v",
			props.isControl, props.isContent, props.offscreen)
	}
	if props.isFocusable {
		t.Fatal("fallback must not be focusable")
	}
	if v := props.lookup(uiaPropIsControlElement, 1234, true, true, false); v.kind != uiaPropBool || !v.b {
		t.Fatalf("IsControlElement = %+v, want true", v)
	}
	if v := props.lookup(uiaPropIsContentElement, 1234, true, true, false); v.kind != uiaPropBool || !v.b {
		t.Fatalf("IsContentElement = %+v, want true", v)
	}
	if v := props.lookup(uiaPropLiveSetting, 1234, false, false, false); v.kind != uiaPropI4 || v.i4 != uiaLiveSettingPolite {
		t.Fatalf("LiveSetting = %+v, want %d", v, uiaLiveSettingPolite)
	}
	if v := props.lookup(uiaPropName, 1234, false, false, false); v.kind != uiaPropBSTR || v.str != "Build done" {
		t.Fatalf("Name = %+v, want %q", v, "Build done")
	}
	off := uiaLiveFallbackProps("", uiaLiveSettingOff)
	if v := off.lookup(uiaPropName, 1234, false, false, false); v.kind != uiaPropEmpty {
		t.Fatalf("cleared Name = %+v, want empty", v)
	}
	if v := off.lookup(uiaPropLiveSetting, 1234, false, false, false); v.kind != uiaPropI4 || v.i4 != uiaLiveSettingOff {
		t.Fatalf("cleared LiveSetting = %+v, want off", v)
	}
}

func TestUIANavigateWithTrailingSlot(t *testing.T) {
	emptyTree := newUIATree()
	slot := &uiaNodeRecord{
		key:       uiaNodeKey{parentRuntimeID: uiaLiveFallbackParentKey, childIndex: 1},
		runtimeID: 1,
		parent:    emptyTree.root,
	}
	cases := []struct {
		name string
		tree *uiaTree
		slot *uiaNodeRecord
		rec  *uiaNodeRecord
		dir  int32
		want *uiaNodeRecord
	}{
		{"nil tree", nil, slot, emptyTree.root, uiaNavFirstChild, nil},
		{"nil rec", &emptyTree, slot, nil, uiaNavFirstChild, nil},
		{"empty root first child", &emptyTree, slot, emptyTree.root, uiaNavFirstChild, slot},
		{"empty root last child", &emptyTree, slot, emptyTree.root, uiaNavLastChild, slot},
		{"empty root slot parent", &emptyTree, slot, slot, uiaNavParent, emptyTree.root},
		{"empty root slot prev", &emptyTree, slot, slot, uiaNavPreviousSibling, nil},
		{"empty root slot next", &emptyTree, slot, slot, uiaNavNextSibling, nil},
		{"empty root slot first child", &emptyTree, slot, slot, uiaNavFirstChild, nil},
		{"empty root slot last child", &emptyTree, slot, slot, uiaNavLastChild, nil},
		{"invalid dir", &emptyTree, slot, slot, 99, nil},
		{"inactive nil slot", &emptyTree, nil, emptyTree.root, uiaNavFirstChild, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := uiaNavigateWithTrailingSlot(tc.tree, tc.slot, tc.rec, tc.dir); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}

	tree := newUIATree()
	c1 := tree.allocNode(uiaNodeKey{id: "c1"})
	c2 := tree.allocNode(uiaNodeKey{id: "c2"})
	c1.parent, c2.parent = tree.root, tree.root
	tree.root.children = []*uiaNodeRecord{c1, c2}
	g := tree.allocNode(uiaNodeKey{id: "g"})
	g.parent = c1
	c1.children = []*uiaNodeRecord{g}
	tail := &uiaNodeRecord{
		key:       uiaNodeKey{parentRuntimeID: uiaLiveFallbackParentKey, childIndex: 9},
		runtimeID: 9,
		parent:    tree.root,
	}

	populatedCases := []struct {
		name string
		rec  *uiaNodeRecord
		dir  int32
		want *uiaNodeRecord
	}{
		{"root first stays c1", tree.root, uiaNavFirstChild, c1},
		{"root last is slot", tree.root, uiaNavLastChild, tail},
		{"c1 first stays g", c1, uiaNavFirstChild, g},
		{"c1 last stays g", c1, uiaNavLastChild, g},
		{"c1 next is c2", c1, uiaNavNextSibling, c2},
		{"c2 next is slot", c2, uiaNavNextSibling, tail},
		{"slot prev is c2", tail, uiaNavPreviousSibling, c2},
		{"slot parent is root", tail, uiaNavParent, tree.root},
		{"c2 parent stays root", c2, uiaNavParent, tree.root},
		{"grandchild next stays nil", g, uiaNavNextSibling, nil},
		{"grandchild parent stays c1", g, uiaNavParent, c1},
	}
	for _, tc := range populatedCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := uiaNavigateWithTrailingSlot(&tree, tail, tc.rec, tc.dir); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}

	tail.retired = true
	if got := uiaNavigateWithTrailingSlot(&tree, tail, tree.root, uiaNavLastChild); got != c2 {
		t.Fatalf("retired slot root LastChild = %v, want c2", got)
	}
	if got := uiaNavigateWithTrailingSlot(&tree, tail, c2, uiaNavNextSibling); got != nil {
		t.Fatalf("retired slot c2 NextSibling = %v, want nil", got)
	}
	if len(tree.root.children) != 2 || tree.root.children[1] != c2 {
		t.Fatalf("tree.root.children mutated: %+v", tree.root.children)
	}
}
