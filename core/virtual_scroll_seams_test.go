package core

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func makeTransientRowCx(win *Window, live bool) (*Cx, *ctxLiveness) {
	tok := &ctxLiveness{}
	tok.live.Store(live)
	base := win.pipeline.tree.baseCx()
	rowCx := *base
	rowCx.scope = nil
	rowCx.liveness = tok
	return &rowCx, tok
}

func assertCrossAppPanic(t *testing.T, label string, fn func()) {
	t.Helper()
	var caught any
	func() {
		defer func() {
			caught = recover()
		}()
		fn()
	}()
	if caught == nil {
		t.Fatalf("%s: expected cross-app panic, got nil", label)
	}
	lpe, ok := caught.(lifecyclePhaseError)
	if !ok || !strings.Contains(lpe.phase, "cross-app") {
		t.Fatalf("%s: panic = %T(%v), want lifecyclePhaseError with cross-app", label, caught, caught)
	}
}

func assertPhasePanic(t *testing.T, label string, fn func()) {
	t.Helper()
	var caught any
	func() {
		defer func() {
			caught = recover()
		}()
		fn()
	}()
	if _, ok := caught.(lifecyclePhaseError); !ok {
		t.Fatalf("%s: panic = %T(%v), want lifecyclePhaseError", label, caught, caught)
	}
}

func assertNoPanic(t *testing.T, label string, fn func()) {
	t.Helper()
	var caught any
	func() {
		defer func() {
			caught = recover()
		}()
		fn()
	}()
	if caught != nil {
		t.Fatalf("%s: unexpected panic %T(%v)", label, caught, caught)
	}
}

// TestVirtualScrollD4720FourEntryContracts locks the 4 centralized transient-context
// guards under D4720 and standard nil-scope/phase contracts:
//  1. rowCx.Handle() returns inert &Handle{} (both live and expired; still enforces cross-app/disposal).
//  2. Expired transient Cx.Task / Cx.After are inert no-ops (never fall back to window owner 0),
//     while live BuildItem Cx.Task / Cx.After keep standard phaseBuild lifecyclePhaseError panic.
//  3. Reactive read entries guard via isTransientReadContext (keeping original app for cross-app/UI checks,
//     disabling subscriptions on expired contexts without mutating caches).
//  4. BuildItem defer marks liveness expired before clearing readTarget=nil.
func TestVirtualScrollD4720FourEntryContracts(t *testing.T) {
	hcA := newHeadlessCore(corebridge.HeadlessConfig{
		Root:                 Div(),
		Width:                200,
		Height:               120,
		Scale:                2,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hcA.Close()
	appB := NewApp()

	expiredCx, _ := makeTransientRowCx(hcA.win, false)
	liveCx, tok := makeTransientRowCx(hcA.win, true)
	defer tok.live.Store(false)

	// Entry 1: Both live and expired transient rowCx.Handle() return inert &Handle{}.
	for _, tc := range []struct {
		name string
		cx   *Cx
	}{{"live", liveCx}, {"expired", expiredCx}} {
		h := tc.cx.Handle()
		if h == nil || h.win != nil || h.Update(func(*Cx) {}) {
			t.Fatalf("%s transient rowCx.Handle() must return inert handle, got %+v", tc.name, h)
		}
		appB.Batch(func() {
			assertCrossAppPanic(t, tc.name+"-Handle", func() { _ = tc.cx.Handle() })
		})
	}

	// Entry 2: Expired transient Task / After are no-ops and NEVER fall back to window owner 0;
	// live BuildItem Task / After keep standard phaseBuild panic!
	for _, ph := range []framePhase{phaseIdle, phaseBuild} {
		prev := hcA.app.phase
		hcA.app.phase = ph
		assertNoPanic(t, "expired-Task", func() {
			expiredCx.Task("k", func(TaskContext) func(*Cx) { return nil })
		})
		var th TimerHandle
		assertNoPanic(t, "expired-After", func() {
			th = expiredCx.After(time.Millisecond, func(*Cx) {})
		})
		if th.win != nil || len(hcA.win.async.tasks) != 0 {
			t.Fatalf("phase=%v: expired Task/After leaked to window owner 0: th=%+v tasks=%d", ph, th, len(hcA.win.async.tasks))
		}
		hcA.app.phase = prev
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-crossApp-Task", func() {
			expiredCx.Task("k", func(TaskContext) func(*Cx) { return nil })
		})
		assertCrossAppPanic(t, "expired-crossApp-After", func() {
			_ = expiredCx.After(time.Millisecond, func(*Cx) {})
		})
	})
	prevPhase := hcA.app.phase
	hcA.app.phase = phaseBuild
	assertPhasePanic(t, "live-BuildItem-Task-phaseBuild", func() {
		liveCx.Task("live-k", func(TaskContext) func(*Cx) { return nil })
	})
	assertPhasePanic(t, "live-BuildItem-After-phaseBuild", func() {
		_ = liveCx.After(time.Millisecond, func(*Cx) {})
	})
	hcA.app.phase = prevPhase

	// Entry 3: Read entries guard expired/live transient contexts via isTransientReadContext
	// without subscribing on expired contexts and without mutating Computed/Selector/Tracker caches or versions.
	src := NewState(7)
	comp := NewComputed(func(rc ReadContext) int { return src.Get(rc) * 2 })
	sel := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
	var tracker ReadTracker
	baseCxA := hcA.win.pipeline.tree.baseCx()
	// Prime comp, sel, and tracker on a live App context so caches/versions are established.
	if got := comp.Get(baseCxA); got != 14 {
		t.Fatalf("primed comp.Get = %d, want 14", got)
	}
	if !sel.Is(baseCxA, 7) {
		t.Fatal("primed sel.Is(7) = false, want true")
	}
	tracker.Track(baseCxA, func(rc ReadContext) { _ = src.Get(rc) })
	compVerBefore := comp.core.version
	compValBefore := comp.value
	selActiveBefore := sel.activeKey
	trackerVerBefore := tracker.version

	// Mutate src so comp/sel/tracker become stale, then attach an active readRecorder to expiredCx.
	src.Set(9)
	var expRec readRecorder
	expRec.readScope = true
	expiredCx.readTarget = &expRec
	defer func() { expiredCx.readTarget = nil }()

	if got := src.Get(expiredCx); got != 9 {
		t.Fatalf("src.Get(expiredCx) = %d, want 9", got)
	}
	if got := comp.Get(expiredCx); got != 18 {
		t.Fatalf("comp.Get(expiredCx) = %d, want 18", got)
	}
	if !sel.Is(expiredCx, 9) {
		t.Fatal("sel.Is(expiredCx, 9) = false, want true")
	}
	if ver := tracker.Version(expiredCx); ver != trackerVerBefore+1 {
		t.Fatalf("tracker.Version(expiredCx) = %d, want %d (read-only bumped view without mutating tracker.version)", ver, trackerVerBefore+1)
	}
	if len(expRec.reads) != 0 {
		t.Fatalf("expiredCx read must record 0 subscriptions even with live readRecorder, got %d", len(expRec.reads))
	}
	if comp.core.version != compVerBefore || comp.value != compValBefore {
		t.Fatalf("expiredCx read mutated Computed cache/version: ver %d->%d val %d->%d",
			compVerBefore, comp.core.version, compValBefore, comp.value)
	}
	if sel.activeKey != selActiveBefore {
		t.Fatalf("expiredCx read mutated Selector activeKey: %d -> %d", selActiveBefore, sel.activeKey)
	}
	if tracker.version != trackerVerBefore {
		t.Fatalf("expiredCx read mutated ReadTracker version: %d -> %d", trackerVerBefore, tracker.version)
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-State.Get", func() { _ = src.Get(expiredCx) })
		assertCrossAppPanic(t, "expired-Computed.Get", func() { _ = comp.Get(expiredCx) })
		assertCrossAppPanic(t, "expired-Selector.Is", func() { _ = sel.Is(expiredCx, 9) })
		assertCrossAppPanic(t, "expired-Tracker.Version", func() { _ = tracker.Version(expiredCx) })
	})

	// Entry 4: BuildItem defer marks liveness expired before clearing readTarget=nil.
	var capturedRowCx *Cx
	hcB := newHeadlessCore(corebridge.HeadlessConfig{
		Root: VirtualScroll(VirtualScrollSpec{
			Axis:       ScrollAxisVertical,
			ItemCount:  1,
			ItemExtent: 24,
			BuildItem: func(vc *VirtualScrollContext, _ int) Element {
				capturedRowCx = vc.Cx()
				if capturedRowCx.readTarget == nil || capturedRowCx.isExpired() {
					t.Error("live BuildItem rowCx must have non-nil readTarget and live liveness")
				}
				return Div().ID("d4720-row")
			},
		}).Style(vsBoxStyle(100, 40)),
		Width:                120,
		Height:               60,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
	})
	defer hcB.Close()
	if capturedRowCx == nil || !capturedRowCx.isExpired() || capturedRowCx.readTarget != nil {
		t.Fatalf("post-BuildItem rowCx must be expired with readTarget==nil, got cx=%v expired=%v readTarget=%v",
			capturedRowCx != nil, capturedRowCx != nil && capturedRowCx.isExpired(), capturedRowCx != nil && capturedRowCx.readTarget != nil)
	}

	// Non-expired Cx with scope == nil preserves the original panic.
	nonExp := *hcA.win.pipeline.tree.baseCx()
	nonExp.scope = nil
	nonExp.liveness = nil
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		nonExp.registerScopeResource(&effectNode{})
	}()
	if gotPanic != "core: Cx has no active component scope" {
		t.Fatalf("non-expired nil-scope panic = %v, want scope panic", gotPanic)
	}

	// VirtualScrollContext live/expired cross-App and nil-check seams.
	var nilVC *VirtualScrollContext
	if !isNilReadContext(nilVC) {
		t.Fatal("isNilReadContext((*VirtualScrollContext)(nil)) must be true")
	}
	vcTok := &ctxLiveness{}
	vcTok.live.Store(true)
	vcCold := newVirtualScrollCold()
	vcCold.itemCount = 3
	vcCold.itemExtent = 20
	vcCtx := &VirtualScrollContext{
		app:          hcA.app,
		cx:           liveCx,
		vc:           vcCold,
		viewport:     Size{Width: 100, Height: 60},
		scale:        2,
		scrollOffset: Point{Y: 12},
		liveness:     vcTok,
	}
	st := NewState(7)
	if got := st.Get(vcCtx); got != 7 {
		t.Fatalf("live VirtualScrollContext State.Get = %d, want 7", got)
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "live-vc-Viewport", func() { _ = vcCtx.Viewport() })
		assertCrossAppPanic(t, "live-vc-State.Get", func() { _ = st.Get(vcCtx) })
	})
	vcTok.live.Store(false)
	if vcCtx.Cx() != nil || vcCtx.Viewport() != (Size{}) || vcCtx.Scale() != 0 || vcCtx.ScrollOffset() != (Point{}) {
		t.Fatal("expired VirtualScrollContext getters must return zero values")
	}
	if ext, ok := vcCtx.ItemExtent(0); ext != 0 || ok {
		t.Fatal("expired VirtualScrollContext.ItemExtent must return (0, false)")
	}
	appB.Batch(func() {
		assertCrossAppPanic(t, "expired-vc-Cx", func() { _ = vcCtx.Cx() })
		assertCrossAppPanic(t, "expired-vc-State.Get", func() { _ = st.Get(vcCtx) })
	})
}

func TestVirtualScrollSeamDeferredBoundariesHostIDAndPhases(t *testing.T) {
	// 1. advanceNodeIDScope anti-spoofing (%i, %k, %t vs literal "%i42" -> "%25i42").
	sInt := advanceNodeIDScope(idScope{}, &nodeCold{virtualRowKind: vRowInt, virtualRowIdx: 42})
	sKey := advanceNodeIDScope(idScope{}, &nodeCold{virtualRowKind: vRowKey, virtualRowKey: "a/b%c"})
	sTmp := advanceNodeIDScope(idScope{}, &nodeCold{virtualRowKind: vRowTempIdx, virtualRowIdx: 7})
	sLit := advanceNodeIDScope(idScope{}, &nodeCold{scopeIDs: []string{"%i42"}})
	if sInt.prefix != "%i42" || sTmp.prefix != "%t7" || sLit.prefix != "%25i42" {
		t.Fatalf("scope prefixes: int=%q tmp=%q lit=%q", sInt.prefix, sTmp.prefix, sLit.prefix)
	}
	if sKey.prefix != "%k"+EscapePathSegment("a/b%c") {
		t.Fatalf("key scope prefix = %q", sKey.prefix)
	}
	if sInt.prefix == sLit.prefix {
		t.Fatal("literal scopeID must not spoof %i segment")
	}

	// 2. Reconcile VirtualScroll, scrollbar normalization, Phase 2 style caching, Phase 3a bounds/contentSize protection.
	ctrl := NewScrollController()
	showVS := NewState(true)
	axisState := NewState(ScrollAxisBoth)
	sbVis := NewState(ScrollbarVisibilityAutomatic)
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if !showVS.Get(cx) {
				return Div()
			}
			return VirtualScroll(VirtualScrollSpec{
				Axis:       axisState.Get(cx),
				Controller: ctrl,
				ScrollbarX: sbVis.Get(cx),
				ScrollbarY: sbVis.Get(cx),
				ItemCount:  10,
				ItemExtent: 20,
				Overscan:   999,
				BuildItem:  func(*VirtualScrollContext, int) Element { return Div() },
			}).Style(NewStyle().Width(120).Height(80).Padding(4).Build())
		}),
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
	})
	defer hc.Close()
	hc.Frame()

	tree := hc.win.pipeline.tree
	if len(tree.virtualScrollIDs) != 1 {
		t.Fatalf("len(virtualScrollIDs) = %d, want 1", len(tree.virtualScrollIDs))
	}
	vsNode := tree.rootNode().children[0]
	if vsNode == nil || vsNode.kind != kindVirtualScroll || !vsNode.isDeferredReconcileHost() {
		t.Fatalf("root = %+v, want kindVirtualScroll deferred host", vsNode)
	}
	vc := vsNode.virtualCold()
	sc := vsNode.scrollCold()
	if vc == nil || sc == nil {
		t.Fatal("expected non-nil virtualCold and scrollCold")
	}
	if !vc.rawAxisInvalid || sc.axis != ScrollAxisVertical || vc.overscan != maxVirtualOverscan {
		t.Fatalf("axis/overscan = (%v, %v, %d), want (true, Vertical, %d)", vc.rawAxisInvalid, sc.axis, vc.overscan, maxVirtualOverscan)
	}
	if vsNode.flags&flagClips == 0 || vsNode.flags&flagScrollable == 0 || sc.canScrollX || !sc.canScrollY {
		t.Fatalf("flags/scroll = (%#x, %v, %v)", vsNode.flags, sc.canScrollX, sc.canScrollY)
	}
	if !vc.hasInheritedCtx {
		t.Fatal("Phase 2 resolveStyleNode must cache vc.inheritedCtx")
	}
	if defaultSemanticRole(kindVirtualScroll) != RoleGroup {
		t.Fatal("defaultSemanticRole(kindVirtualScroll) must be RoleGroup")
	}
	rs, isRes := vsNode.effectiveResolvedStyle()
	inspStyle := buildInspectStyle(vsNode, rs, isRes, hc.app.Theme())
	if inspStyle.OverflowX != corebridge.OverflowHidden || inspStyle.OverflowY != corebridge.OverflowScroll {
		t.Fatalf("inspect overflow = (%v, %v)", inspStyle.OverflowX, inspStyle.OverflowY)
	}

	// Verify placeNode and nodeSelfSummaryBounds do not overwrite n.contentSize on kindVirtualScroll.
	sentinelContent := Size{Width: 112, Height: 200}
	vsNode.contentSize = sentinelContent
	hc.win.pipeline.placeNode(vsNode, 0, 0, 1, false)
	_, _ = hc.win.pipeline.nodeSelfSummaryBounds(vsNode, hc.app.Theme())
	if vsNode.contentSize != sentinelContent {
		t.Fatalf("contentSize overwritten to %+v, want %+v", vsNode.contentSize, sentinelContent)
	}

	// Verify M1.4c scrollbar visibility change triggers dirtyPaint.
	vsNode.dirty = 0
	sbVis.Set(ScrollbarVisibilityVisible)
	hc.Frame()
	if sc.scrollbarY != ScrollbarVisibilityVisible {
		t.Fatalf("scrollbarY = %v, want ScrollbarVisibilityVisible", sc.scrollbarY)
	}

	// Verify resetLayoutIDs invalidates placed snapshot and sets dirtyPostLayout.
	vc.hasPlacedWindow = true
	vsNode.dirty = 0
	resetLayoutIDs(tree, vsNode)
	if vc.hasPlacedWindow || vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatalf("resetLayoutIDs: hasPlaced=%v dirty=%#x", vc.hasPlacedWindow, vsNode.dirty)
	}

	// Verify setSubtreeCollapsed stops at kindVirtualScroll and marks dirtyPostLayout.
	vsNode.dirty = 0
	hc.win.pipeline.setSubtreeCollapsed(vsNode, true)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatal("setSubtreeCollapsed must mark dirtyPostLayout on kindVirtualScroll")
	}
	hc.win.pipeline.setSubtreeCollapsed(vsNode, false)

	// Verify applyNodeCommon writes 3-field virtual row identity and scopedGlobalKey.hostID isolates slots.
	gk := NewGlobalKey()
	shellNode := tree.arena.alloc()
	shellNode.kind = kindDiv
	rowNode := tree.arena.alloc()
	rowNode.kind = kindDiv
	rowNode.parentPtr = vsNode
	vsNode.children = []*RenderNode{rowNode}

	st := newPhase1State(tree)
	tree.applyNodeCommon(st, shellNode, reconcileContext{
		meta: elemMeta{globalKey: gk},
	}, nil, false, false, false, nil, false)
	stRow := newPhase1State(tree)
	tree.applyNodeCommon(stRow, rowNode, reconcileContext{
		parent:         vsNode,
		slotIndex:      0,
		virtualRowKind: vRowKey,
		virtualRowIdx:  5,
		virtualRowKey:  "row-5",
		meta:           elemMeta{globalKey: gk},
	}, nil, false, false, false, nil, false)
	if tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}] != shellNode.id {
		t.Fatal("shell globalKey slot (hostID=0) overwritten")
	}
	if tree.globalKeys[scopedGlobalKey{hostID: vsNode.id, key: gk}] != rowNode.id {
		t.Fatal("virtual row globalKey slot (hostID=vsNode.id) missing")
	}
	if rowNode.cold.virtualRowKind != vRowKey || rowNode.cold.virtualRowIdx != 5 || rowNode.cold.virtualRowKey != "row-5" {
		t.Fatalf("row identity = (%d, %d, %q)", rowNode.cold.virtualRowKind, rowNode.cold.virtualRowIdx, rowNode.cold.virtualRowKey)
	}

	// Verify markDirty absorption: pure check-only vs hard dirty + kept paint flag.
	vsNode.dirty = 0
	tree.markDirty(rowNode, subDirtyReconcile|dirtyPaint)
	if vsNode.dirty&dirtyPostLayout != 0 || vsNode.dirty&subDirtyPostLayout == 0 || vsNode.dirty&subDirtyPaint == 0 {
		t.Fatalf("check-only bubble on vsNode = %#x, want subDirtyPostLayout|subDirtyPaint without dirtyPostLayout", vsNode.dirty)
	}
	vsNode.dirty = 0
	tree.markDirty(rowNode, dirtyStyle)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatalf("hard style bubble on vsNode = %#x, want dirtyPostLayout", vsNode.dirty)
	}

	// Verify markScrollOffsetDirty and subVirtualRow subscriber routing.
	vsNode.dirty = 0
	tree.markScrollOffsetDirty(vsNode)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatal("markScrollOffsetDirty on kindVirtualScroll must set dirtyPostLayout")
	}
	vsNode.dirty = 0
	sub := &nodeSubscriber{tree: tree, nodeID: vsNode.id, kind: subVirtualRow}
	sub.onInvalidate(nil, false)
	if vsNode.dirty&dirtyPostLayout != 0 || vsNode.dirty&subDirtyPostLayout == 0 {
		t.Fatalf("subVirtualRow check-only dirty = %#x", vsNode.dirty)
	}
	sub.onInvalidate(nil, true)
	if vsNode.dirty&dirtyPostLayout == 0 {
		t.Fatalf("subVirtualRow hard dirty = %#x", vsNode.dirty)
	}

	// Clean up synthetic test nodes and verify unmount shrinks len(virtualScrollIDs) to 0.
	markNodeDead(tree, shellNode)
	vsNode.children = nil
	markNodeDead(tree, rowNode)
	showVS.Set(false)
	hc.Frame()
	if len(tree.virtualScrollIDs) != 0 {
		t.Fatalf("len(virtualScrollIDs) after unmount = %d, want 0", len(tree.virtualScrollIDs))
	}
}

func TestVirtualScrollMergeEditableTextSeams(t *testing.T) {
	t.Run("virtual_scroll_clips_without_explicit_css_overflow", func(t *testing.T) {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: 20,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						return Div(Text(strconv.Itoa(idx)))
					},
				}).ID("vs-static").Style(NewStyle().Width(180).Height(60).Build()),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  10,
					ItemExtent: 20,
					BuildItem: func(_ *VirtualScrollContext, idx int) Element {
						return Div(Text(strconv.Itoa(idx)))
					},
				}).ID("vs-dyn").Style(NewStyle().Width(180).Height(60).Hover(NewStyle().Opacity(0.9).Build()).Build()),
			).Style(NewStyle().Width(200).Height(140).Build()),
			Width:                200,
			Height:               140,
			VerifyIncrementalSet: true,
			VerifyIncremental:    true,
		})
		defer hc.Close()
		for _, idStr := range []string{"vs-static", "vs-dyn"} {
			id, err := hc.liveTree().lookupByID(idStr)
			if err != nil {
				t.Fatalf("missing %s: %v", idStr, err)
			}
			n := hc.liveTree().arena.resolve(id)
			if n == nil || n.flags&flagClips == 0 {
				t.Fatalf("%s missing flagClips without explicit CSS overflow", idStr)
			}
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("multiline_editable_typing_with_overlay_virtual_scroll_fast_path_and_oracle", func(t *testing.T) {
		edState := NewTextFieldState(makeNumberedLines(40))
		ovCtrl := NewScrollController()
		ovBuilds := 0
		ovPos := Point{X: 210, Y: 10}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				EditableText(EditableTextSpec{
					State:      edState,
					LineLimits: MultiLine(2, 3),
				}).ID("main-ed").Style(NewStyle().Width(180).Height(60).Build()),
				Overlay(OverlaySpec{
					Position: &ovPos,
					Content: func(_ *Cx) Element {
						return VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							ItemCount:  100,
							ItemExtent: 30,
							Controller: ovCtrl,
							BuildItem: func(vc *VirtualScrollContext, idx int) Element {
								if !IsVerifyReadOnly(vc) {
									ovBuilds++
								}
								return Div(Text(strconv.Itoa(idx)))
							},
						}).ID("ov-vs").Style(NewStyle().Width(160).Height(90).Build())
					},
				}),
			).Style(NewStyle().Width(400).Height(200).Build()),
			Width:                400,
			Height:               200,
			VerifyIncrementalSet: true,
			VerifyIncremental:    true,
		})
		defer hc.Close()

		edID, err := hc.liveTree().lookupByID("main-ed")
		if err != nil {
			t.Fatalf("missing main-ed: %v", err)
		}
		edNode := hc.liveTree().arena.resolve(edID)
		hc.Focus(uint64(edID))
		hc.Frame()

		// Type at the end of the 40-line editable to enqueue scrollCmdRevealEditableCaret.
		// Overlay VirtualScroll must remain on the fast path with 0 row rebuilds and full Oracle parity.
		edState.SetSelection(CollapsedSelection(len(edState.text)))
		hc.Frame()
		ovBuildsBefore := ovBuilds
		hc.SendText("!")
		hc.Frame()
		if edNode.scrollCold().offset.Y <= 0 {
			t.Fatalf("expected caret reveal scroll offset > 0, got %v", edNode.scrollCold().offset)
		}
		if ovBuilds != ovBuildsBefore {
			t.Fatalf("typing in main EditableText broke Overlay VirtualScroll fast path: ovBuilds %d -> %d", ovBuildsBefore, ovBuilds)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("Oracle mismatch after editable reveal + overlay fast path: %v", err)
		}

		// Same frame: ScrollController command on Overlay VirtualScroll + caret reveal on EditableText.
		// preprojectScrollCommandContainers and hasUnconsumed must ignore scrollCmdRevealEditableCaret.
		hc.SendText("\nnext")
		hc.Run(func(any) {
			ovCtrl.ScrollTo(hc.win.pipeline.tree.baseCx(), Point{Y: 120}, ScrollOptions{})
		})
		if ovCtrl.Offset().Y != 120 {
			t.Fatalf("overlay VirtualScroll offset = %v, want 120", ovCtrl.Offset())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("Oracle mismatch after combined VirtualScroll cmd + editable reveal: %v", err)
		}
	})

	t.Run("overlay_257_virtual_scroll_overflow_with_same_frame_editable_caret_reveal", func(t *testing.T) {
		edState := NewTextFieldState(makeNumberedLines(40))
		showOverflow := NewState(false)
		built256 := 0
		ovPos := Point{X: 10, Y: 10}
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Div(
				Overlay(OverlaySpec{
					Position: &ovPos,
					Content: func(cx *Cx) Element {
						ed := EditableText(EditableTextSpec{
							State:      edState,
							LineLimits: MultiLine(2, 3),
						}).ID("ov-ed").Style(NewStyle().Width(180).Height(60).Build())
						if !showOverflow.Get(cx) {
							return Div(ed).Style(NewStyle().Width(220).Height(180).Build())
						}
						kids := make([]Element, 0, 258)
						kids = append(kids, ed)
						for i := range 257 {
							idx := i
							kids = append(kids, VirtualScroll(VirtualScrollSpec{
								Axis:       ScrollAxisVertical,
								ItemCount:  1,
								ItemExtent: 10,
								BuildItem: func(vc *VirtualScrollContext, _ int) Element {
									if idx == 256 && !IsVerifyReadOnly(vc) {
										built256++
									}
									return Div()
								},
							}).Style(NewStyle().Width(100).Height(10).Build()))
						}
						return Div(kids...).Style(NewStyle().Width(220).Height(180).Build())
					},
				}),
			).Style(NewStyle().Width(300).Height(240).Build()),
			Width:                300,
			Height:               240,
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
		})
		defer hc.Close()

		edID, err := hc.liveTree().lookupByID("ov-ed")
		if err != nil {
			t.Fatalf("missing ov-ed: %v", err)
		}
		edNode := hc.liveTree().arena.resolve(edID)
		hc.Focus(uint64(edID))
		hc.Frame()
		if edNode.scrollCold().offset.Y != 0 {
			t.Fatalf("initial overlay editable offset = %v, want 0", edNode.scrollCold().offset)
		}

		// Trigger 257 VirtualScroll siblings (>256 overflow) AND editable caret reveal inside the same Overlay frame.
		edState.SetSelection(CollapsedSelection(len(edState.text)))
		hc.Frame()
		if edNode.scrollCold().offset.Y != 0 {
			t.Fatalf("offset before typing = %v, want 0", edNode.scrollCold().offset)
		}
		hc.SendText("!")
		hc.Run(func(any) {
			showOverflow.Set(true)
		})
		if edNode.scrollCold().offset.Y <= 0 {
			t.Fatalf("expected overlay editable caret reveal offset > 0, got %v", edNode.scrollCold().offset)
		}
		if built256 != 0 {
			t.Fatalf("257th VirtualScroll in Overlay unexpectedly built in frame 1: built256=%d", built256)
		}
		if !hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("hasUnsettledFrameWork() must remain true when Overlay VirtualScroll overflow coincides with editable caret reveal")
		}
		ovNode := enclosingOverlay(edNode)
		if ovNode == nil || ovNode.overlayCold() == nil || ovNode.overlayCold().ovDirty&ovDirtyPostLayout == 0 {
			t.Fatal("settleOverlayEditableReveal must preserve ovDirtyPostLayout while overlayHasPendingPostLayout is true")
		}
		if hc.liveTree().rootNode().dirty&subDirtyOverlay == 0 {
			t.Fatal("processEditableCaretReveals must restore subDirtyOverlay on root via restorePendingOverlayPostLayoutSubDirty")
		}

		// Next frame must converge the 257th VirtualScroll and settle frame work cleanly.
		hc.Frame()
		if built256 != 1 {
			t.Fatalf("257th VirtualScroll did not converge on next frame: built256=%d", built256)
		}
		if hc.win.pipeline.hasUnsettledFrameWork() {
			t.Fatal("hasUnsettledFrameWork() must be false after 257th VirtualScroll converges")
		}
		if ovNode.overlayCold().ovDirty&ovDirtyPostLayout != 0 {
			t.Fatalf("ovDirtyPostLayout not cleared after convergence: %#x", ovNode.overlayCold().ovDirty)
		}
		if hc.liveTree().rootNode().dirty&subDirtyOverlay != 0 {
			t.Fatalf("root subDirtyOverlay not cleared after convergence: %#x", hc.liveTree().rootNode().dirty)
		}
	})
}
