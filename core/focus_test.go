package core

import (
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
)

func mustMouseDown(hc *headlessCore, x, y float32, btn PointerButton) {
	mask, _ := btn.Mask()
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseDown,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(btn),
		Buttons:   uint8(mask),
		PositionX: x,
		PositionY: y,
	})
}

func mustMouseUp(hc *headlessCore, x, y float32, btn PointerButton) {
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseUp,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(btn),
		Buttons:   0,
		PositionX: x,
		PositionY: y,
	})
}

func TestCxFocusAPIAndGuards(t *testing.T) {
	t.Parallel()

	var nilCx *Cx
	var nilRef *Ref
	if nilCx.App() != nil || nilCx.FocusedNode() != 0 || nilCx.FocusVisible() {
		t.Fatal("nil Cx focus accessors must return zero values")
	}
	nilCx.Focus(1)
	nilCx.Blur()
	nilRef.Focus(nilCx)

	// No-window Cx records error on app without panicking.
	bareApp := NewApp()
	defer bareApp.closeApp()
	var bareErrs []error
	bareApp.OnError(func(err error) { bareErrs = append(bareErrs, err) })
	bareCx := newCx(bareApp)
	if bareCx.App() != bareApp || bareCx.FocusedNode() != 0 || bareCx.FocusVisible() {
		t.Fatal("bare Cx App/FocusedNode/FocusVisible mismatch")
	}
	bareCx.Focus(packNodeID(1, 0))
	if len(bareErrs) != 1 || !errors.Is(bareErrs[0], errNoWindowForFocus) {
		t.Fatalf("bare Cx.Focus errors = %v, want errNoWindowForFocus", bareErrs)
	}

	// Verify protected phases reject FocusedNode and FocusVisible.
	var phaseErrs []string
	checkedBuild := false
	refA := NewRef()
	refB := NewRef()
	showB := NewState(false)
	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if !checkedBuild {
				checkedBuild = true
				for _, op := range []struct {
					name string
					fn   func()
				}{
					{"FocusedNode", func() { _ = cx.FocusedNode() }},
					{"FocusVisible", func() { _ = cx.FocusVisible() }},
				} {
					func() {
						defer func() {
							if r := recover(); r == nil {
								t.Errorf("expected lifecyclePhaseError for %s during Build", op.name)
							} else if _, ok := r.(lifecyclePhaseError); !ok {
								t.Errorf("%s during Build panic = %T (%v), want lifecyclePhaseError", op.name, r, r)
							} else {
								phaseErrs = append(phaseErrs, op.name)
							}
						}()
						op.fn()
					}()
				}
			}
			children := []Element{
				Div().Ref(refA).Focusable(true).Style(NewStyle().Width(60).Height(30).Build()).ID("a"),
			}
			if showB.Get(cx) {
				children = append(children, Div().Ref(refB).Focusable(true).Style(NewStyle().Width(60).Height(30).Build()).ID("b"))
			}
			return Column(children...)
		}),
	})
	defer hc.Close()
	if len(phaseErrs) != 2 {
		t.Fatalf("expected 2 Build phase rejections, got %v", phaseErrs)
	}

	// VerifyReadOnly rejects focus queries as well.
	hc.app.withPhase(phaseVerifyReadOnly, func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected lifecyclePhaseError for FocusedNode in VerifyReadOnly")
			}
		}()
		_ = hc.win.pipeline.tree.baseCx().FocusedNode()
	})
	hc.app.withPhase(phaseVerifyReadOnly, func() {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected lifecyclePhaseError for FocusVisible in VerifyReadOnly")
			}
		}()
		_ = hc.win.pipeline.tree.baseCx().FocusVisible()
	})

	// Valid programmatic focus + 2-frame settle (ADR-100 §12 Q7).
	baseCx := hc.win.pipeline.tree.baseCx()
	if baseCx.App() != hc.app {
		t.Fatal("baseCx.App() mismatch")
	}
	refA.Focus(baseCx)
	// Before frame runs, committed focus is still 0.
	if baseCx.FocusedNode() != 0 || baseCx.FocusVisible() {
		t.Fatalf("focus committed before Frame: node=%d visible=%v", baseCx.FocusedNode(), baseCx.FocusVisible())
	}
	hc.Frame() // Frame 1 settles focus and dirties style/paint/summary.
	if baseCx.FocusedNode() != refA.NodeID() || !baseCx.FocusVisible() {
		t.Fatalf("after frame 1 focus=(%d,%v), want (%d,true)", baseCx.FocusedNode(), baseCx.FocusVisible(), refA.NodeID())
	}
	hc.Frame() // Frame 2 renders focus ring cleanly.
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("after frame 2 VerifyIncremental = %v", err)
	}

	// Invalid targets (0, nil Ref, Headless.Focus(0), stale/unowned target) record error and preserve current focus.
	errBefore := len(hc.Errors())
	baseCx.Focus(0)
	nilRef.Focus(baseCx)
	hc.Focus(0)
	if len(hc.Errors()) != errBefore+3 {
		t.Fatalf("invalid focus errors len = %d, want %d: %v", len(hc.Errors()), errBefore+3, hc.Errors())
	}
	if baseCx.FocusedNode() != refA.NodeID() {
		t.Fatalf("invalid focus cleared current focus: got %d want %d", baseCx.FocusedNode(), refA.NodeID())
	}

	// Unbound ref resolved during commit reports error and preserves existing focus.
	unbound := NewRef()
	unbound.Focus(baseCx)
	hc.Settle()
	if baseCx.FocusedNode() != refA.NodeID() {
		t.Fatalf("unbound Ref.Focus altered focus: got %d want %d", baseCx.FocusedNode(), refA.NodeID())
	}
	if !strings.Contains(hc.Errors()[len(hc.Errors())-1].Error(), errInvalidFocusTarget.Error()) {
		t.Fatalf("expected errInvalidFocusTarget, got %v", hc.Errors())
	}

	// Non-focusable node target reports error and preserves existing focus.
	nonFocus := hc.win.pipeline.tree.rootNode().id
	baseCx.Focus(nonFocus)
	hc.Settle()
	if baseCx.FocusedNode() != refA.NodeID() {
		t.Fatalf("non-focusable target altered focus: got %d want %d", baseCx.FocusedNode(), refA.NodeID())
	}

	// Same-frame mount + Ref.Focus(cx) resolves after commitRefs (D054).
	showB.Set(true)
	refB.Focus(baseCx)
	hc.Settle()
	if baseCx.FocusedNode() != refB.NodeID() || !baseCx.FocusVisible() {
		t.Fatalf("same-frame Ref.Focus got (%d,%v), want (%d,true)", baseCx.FocusedNode(), baseCx.FocusVisible(), refB.NodeID())
	}

	// Blur explicitly clears focus and visibility.
	baseCx.Blur()
	hc.Settle()
	if baseCx.FocusedNode() != 0 || baseCx.FocusVisible() {
		t.Fatalf("after Blur focus=(%d,%v), want (0,false)", baseCx.FocusedNode(), baseCx.FocusVisible())
	}
}

type focusEffectComp struct {
	ref     *Ref
	trigger ReadSource[bool]
}

func (c *focusEffectComp) Build(*Cx) Element {
	return Div().Ref(c.ref).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()).ID("eff-target")
}

func TestEffectFocusUsesWindowContext(t *testing.T) {
	t.Parallel()

	ref := NewRef()
	trigger := NewState(false)
	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Mount(func(ic *InitContext) *focusEffectComp {
			c := &focusEffectComp{ref: ref, trigger: trigger}
			Effect(ic, func(cx *Cx) func() {
				if trigger.Get(cx) {
					ref.Focus(cx)
				}
				return nil
			})
			return c
		}),
	})
	defer hc.Close()

	trigger.Set(true)
	hc.Settle()
	if hc.FocusedNode() != uint64(ref.NodeID()) || !hc.FocusVisible() {
		t.Fatalf("component Effect Ref.Focus failed: got (%d,%v), want (%d,true)", hc.FocusedNode(), hc.FocusVisible(), ref.NodeID())
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental = %v", err)
	}
}

func TestPointerDefaultFocusAndGuards(t *testing.T) {
	t.Parallel()

	var (
		interceptDown  bool
		enterSetsFocus bool
		clickOverrides bool
		refA           = NewRef()
		refB           = NewRef()
		refNonFocus    = NewRef()
	)
	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		Width:  300,
		Height: 200,
		Root: Column(
			Div().Ref(refA).Focusable(true).Style(NewStyle().Width(80).Height(40).Build()).
				OnPointer(func(cx *Cx, ev PointerEvent) bool {
					if enterSetsFocus && ev.Phase == PointerEnter {
						refB.Focus(cx)
					}
					if interceptDown && ev.Phase == PointerDown {
						return true
					}
					return false
				}).
				OnClick(func(cx *Cx) {
					if clickOverrides {
						refB.Focus(cx)
					}
				}).ID("a"),
			Div().Ref(refB).Focusable(true).Style(NewStyle().Width(80).Height(40).Build()).
				OnPointer(func(_ *Cx, ev PointerEvent) bool {
					if interceptDown && ev.Phase == PointerDown {
						return true
					}
					return false
				}).ID("b"),
			Div().Ref(refNonFocus).Style(NewStyle().Width(80).Height(40).Build()).ID("nf"),
		),
	})
	defer hc.Close()

	// 1. Primary click focuses with focusVisible=false.
	mustMouseDown(hc, 20, 20, PointerButtonPrimary)
	mustMouseUp(hc, 20, 20, PointerButtonPrimary)
	hc.Settle()
	if hc.FocusedNode() != uint64(refA.NodeID()) || hc.FocusVisible() {
		t.Fatalf("pointer focus = (%d,%v), want (%d,false)", hc.FocusedNode(), hc.FocusVisible(), refA.NodeID())
	}

	// 2. Clicking same focused node with visible=false is a no-op (pendingSeq unchanged).
	seqBefore := hc.win.focus.pendingSeq
	mustMouseDown(hc, 20, 20, PointerButtonPrimary)
	mustMouseUp(hc, 20, 20, PointerButtonPrimary)
	if hc.win.focus.pendingSeq != seqBefore {
		t.Fatalf("redundant pointer click bumped pendingSeq: %d -> %d", seqBefore, hc.win.focus.pendingSeq)
	}

	// 3. Secondary button click does not change focus.
	mustMouseDown(hc, 20, 60, PointerButtonSecondary)
	mustMouseUp(hc, 20, 60, PointerButtonSecondary)
	hc.Settle()
	if hc.FocusedNode() != uint64(refA.NodeID()) {
		t.Fatalf("secondary click moved focus to %d", hc.FocusedNode())
	}

	// 4. Handled PointerDown prevents default pointer focus change.
	interceptDown = true
	mustMouseDown(hc, 20, 60, PointerButtonPrimary)
	mustMouseUp(hc, 20, 60, PointerButtonPrimary)
	hc.Settle()
	interceptDown = false
	if hc.FocusedNode() != uint64(refA.NodeID()) {
		t.Fatalf("handled PointerDown should not move focus, got %d", hc.FocusedNode())
	}

	// 5. Clicking blank/non-focusable area blurs focus.
	mustMouseDown(hc, 20, 100, PointerButtonPrimary)
	mustMouseUp(hc, 20, 100, PointerButtonPrimary)
	hc.Settle()
	if hc.FocusedNode() != 0 || hc.FocusVisible() {
		t.Fatalf("blank click did not blur: (%d,%v)", hc.FocusedNode(), hc.FocusVisible())
	}

	// 6. Redundant blank click is a no-op.
	seqBefore = hc.win.focus.pendingSeq
	mustMouseDown(hc, 20, 100, PointerButtonPrimary)
	mustMouseUp(hc, 20, 100, PointerButtonPrimary)
	if hc.win.focus.pendingSeq != seqBefore {
		t.Fatalf("redundant blank click bumped pendingSeq: %d -> %d", seqBefore, hc.win.focus.pendingSeq)
	}

	// 7. PointerEnter setting focus must not be overwritten by handleDown (seqBefore guard).
	enterSetsFocus = true
	mustMouseDown(hc, 20, 20, PointerButtonPrimary)
	mustMouseUp(hc, 20, 20, PointerButtonPrimary)
	hc.Settle()
	enterSetsFocus = false
	if hc.FocusedNode() != uint64(refB.NodeID()) || !hc.FocusVisible() {
		t.Fatalf("PointerEnter focus was overwritten: got (%d,%v), want (%d,true)", hc.FocusedNode(), hc.FocusVisible(), refB.NodeID())
	}

	// 8. OnClick overriding pointer focus wins with visible=true.
	clickOverrides = true
	mustMouseDown(hc, 20, 20, PointerButtonPrimary)
	mustMouseUp(hc, 20, 20, PointerButtonPrimary)
	hc.Settle()
	clickOverrides = false
	if hc.FocusedNode() != uint64(refB.NodeID()) || !hc.FocusVisible() {
		t.Fatalf("OnClick override failed: got (%d,%v), want (%d,true)", hc.FocusedNode(), hc.FocusVisible(), refB.NodeID())
	}

	// 9. Multi-button chord (prevButtons != 0) does not move focus.
	mustMouseDown(hc, 20, 20, PointerButtonSecondary)
	hc.SendPointer(corebridge.PointerInput{
		Phase:     corebridge.PointerPhaseDown,
		Type:      corebridge.PointerTypeMouse,
		Primary:   true,
		Button:    uint8(PointerButtonPrimary),
		Buttons:   uint8(PointerButtonsSecondary | PointerButtonsPrimary),
		PositionX: 20,
		PositionY: 20,
	})
	mustMouseUp(hc, 20, 20, PointerButtonPrimary)
	mustMouseUp(hc, 20, 20, PointerButtonSecondary)
	hc.Settle()
	if hc.FocusedNode() != uint64(refB.NodeID()) {
		t.Fatalf("chord primary down moved focus to %d", hc.FocusedNode())
	}
}

func TestCrossWindowNodeIDAndRefOwnership(t *testing.T) {
	t.Parallel()

	app := NewApp()
	defer app.closeApp()

	shared := NewRef()
	w1 := newOracleHeadless(t, corebridge.HeadlessConfig{
		App:  app,
		Root: Div().Ref(shared).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()).ID("w1"),
	})
	id1 := shared.NodeID()
	if id1 == 0 || shared.ownerTree != w1.win.pipeline.tree {
		t.Fatalf("w1 ref binding mismatch: id=%d owner=%p", id1, shared.ownerTree)
	}

	// Cross-window duplicate *Ref caught by ErrorBoundary and verified by oracle.
	var caughtErr error
	w2 := newOracleHeadless(t, corebridge.HeadlessConfig{
		App: app,
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div().Ref(shared).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()).ID("w2-dup")
			},
			func(err error, _ func()) Element {
				caughtErr = err
				return Text("dup-caught").ID("fb")
			},
		),
	})
	if !errors.Is(caughtErr, errDuplicateRef) {
		t.Fatalf("cross-window duplicate *Ref err = %v, want errDuplicateRef", caughtErr)
	}
	if shared.NodeID() != id1 || shared.ownerTree != w1.win.pipeline.tree {
		t.Fatalf("failed cross-window mount corrupted w1 Ref: (%d,%p)", shared.NodeID(), shared.ownerTree)
	}
	if err := w2.VerifyIncremental(); err != nil {
		t.Fatalf("w2 VerifyIncremental = %v", err)
	}

	// Distinct NodeIDs across windows (globalNodeGen never collides).
	fbNode := w2.win.pipeline.tree.rootNode()
	if fbNode.id == id1 || nodeGeneration(fbNode.id) == nodeGeneration(id1) {
		t.Fatalf("cross-window NodeID generation collided: w1=%d w2=%d", id1, fbNode.id)
	}
	w2.Close()
	if shared.NodeID() != id1 || shared.ownerTree != w1.win.pipeline.tree {
		t.Fatalf("w2.Close disturbed w1 Ref: got (%d,%p) want (%d,%p)", shared.NodeID(), shared.ownerTree, id1, w1.win.pipeline.tree)
	}

	// Closing w1 releases shared Ref so w3 can legally take ownership.
	w1.Close()
	if shared.NodeID() != 0 || shared.ownerTree != nil {
		t.Fatalf("w1.Close left Ref bound: (%d,%p)", shared.NodeID(), shared.ownerTree)
	}
	w3 := newOracleHeadless(t, corebridge.HeadlessConfig{
		App:  app,
		Root: Div().Ref(shared).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()).ID("w3"),
	})
	defer w3.Close()
	if shared.NodeID() == 0 || shared.NodeID() == id1 || shared.ownerTree != w3.win.pipeline.tree {
		t.Fatalf("w3 takeover failed: id=%d old=%d owner=%p", shared.NodeID(), id1, shared.ownerTree)
	}
	if err := w3.VerifyIncremental(); err != nil {
		t.Fatalf("w3 VerifyIncremental = %v", err)
	}
}

func TestSameTreeDuplicateRefRollbackAndTakeover(t *testing.T) {
	t.Parallel()

	t.Run("clean_subtree_conflict_and_globalkey_no_dirty_write", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		gk := NewGlobalKey()
		triggerDup := NewState(false)
		var caught error
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				// Clean subtree holding ref.
				Func(func(*Cx) Element {
					return Div().Ref(ref).Style(NewStyle().Width(10).Height(10).Build()).ID("clean")
				}),
				ErrorBoundary(
					func(cx *Cx) Element {
						if !triggerDup.Get(cx) {
							return Text("ok")
						}
						return GlobalKeyed(gk, Div().Ref(ref).Style(NewStyle().Width(10).Height(10).Build()).ID("conflict"))
					},
					func(err error, _ func()) Element {
						caught = err
						return Text("fb")
					},
				),
			),
		})
		defer hc.Close()
		origID := ref.NodeID()
		triggerDup.Set(true)
		hc.Settle()
		if !errors.Is(caught, errDuplicateRef) {
			t.Fatalf("caught = %v, want errDuplicateRef", caught)
		}
		if ref.NodeID() != origID {
			t.Fatalf("ref mutated by rejected conflict: got %d want %d", ref.NodeID(), origID)
		}
		if _, leaked := hc.win.pipeline.tree.globalKeys[scopedGlobalKey{key: gk}]; leaked {
			t.Fatal("applyNodeCommon wrote GlobalKey before Ref conflict pre-check")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental = %v", err)
		}
	})

	t.Run("same_frame_unmount_and_takeover_legal", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		toggle := NewState(false)
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !toggle.Get(cx) {
					return Div().Key("first").Ref(ref).Focusable(true).Style(NewStyle().Width(20).Height(20).Build())
				}
				return Div().Key("second").Ref(ref).Focusable(true).Style(NewStyle().Width(20).Height(20).Build())
			}),
		})
		defer hc.Close()
		firstID := ref.NodeID()
		toggle.Set(true)
		hc.Settle()
		if ref.NodeID() == 0 || ref.NodeID() == firstID {
			t.Fatalf("takeover failed: first=%d second=%d", firstID, ref.NodeID())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental = %v", err)
		}
	})

	t.Run("rollback_boundary_releases_ref_for_fallback", func(t *testing.T) {
		t.Parallel()
		sharedInEB := NewRef()
		triggerFail := NewState(false)
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					if !triggerFail.Get(cx) {
						return Text("idle")
					}
					return Column(
						Div().Ref(sharedInEB).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("pre-panic"),
						Fail(errors.New("sibling-boom")),
					)
				},
				func(error, func()) Element {
					return Div().Ref(sharedInEB).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("fb-takeover")
				},
			),
		})
		defer hc.Close()
		triggerFail.Set(true)
		hc.Settle()
		if sharedInEB.NodeID() == 0 {
			t.Fatal("fallback failed to reclaim rolled-back Ref")
		}
		if got := findNodeByID(hc.win.pipeline.tree.rootNode(), "fb-takeover"); got == nil || got.id != sharedInEB.NodeID() {
			t.Fatalf("sharedInEB bound to wrong node: got=%v want fb-takeover", sharedInEB.NodeID())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental = %v", err)
		}
	})

	t.Run("paint_fallback_failure_prunes_dead_refs", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		fbRef := NewRef()
		liveRef := NewRef()
		app := NewApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		root := Column(
			Div().Ref(liveRef).Style(NewStyle().Width(20).Height(20).Build()).ID("live-sib"),
			ErrorBoundary(
				func(*Cx) Element {
					return Div().Ref(ref).Style(NewStyle().Width(40).Height(20).Build()).ID("boom-paint")
				},
				func(error, func()) Element {
					return Div().Ref(fbRef).Style(NewStyle().Width(40).Height(20).Build()).ID("bad-fb")
				},
			),
		)
		pipe.runSyncFrame(root, 200, 100, 1)
		if ref.NodeID() == 0 || liveRef.NodeID() == 0 {
			t.Fatalf("expected initial refs bound: ref=%d liveRef=%d", ref.NodeID(), liveRef.NodeID())
		}
		liveID := liveRef.NodeID()
		boomNode := findNodeByID(tree.rootNode(), "boom-paint")
		tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n == boomNode || n.cold != nil && n.cold.explicitID == "bad-fb" {
				panic("paint-boom")
			}
		}
		tree.markDirty(boomNode, dirtyPaint)
		func() {
			defer func() { _ = recover() }()
			pipe.runSyncFrame(root, 200, 100, 1)
		}()
		// After failed paint fallback, pruneDeadRefs must release ref and fbRef while preserving liveRef.
		if ref.NodeID() != 0 || ref.ownerTree != nil {
			t.Fatalf("failed paint fallback left dead Ref bound: (%d,%p)", ref.NodeID(), ref.ownerTree)
		}
		if fbRef.NodeID() != 0 || fbRef.ownerTree != nil {
			t.Fatalf("failed paint fallback left dead fbRef bound: (%d,%p)", fbRef.NodeID(), fbRef.ownerTree)
		}
		if liveRef.NodeID() != liveID || liveRef.ownerTree != tree {
			t.Fatalf("pruneDeadRefs corrupted sibling liveRef: got (%d,%p) want (%d,%p)", liveRef.NodeID(), liveRef.ownerTree, liveID, tree)
		}
	})
}

func TestADR100FocusRecoveryAndSnapshotRetention(t *testing.T) {
	t.Parallel()

	// Unit test recoverSequentialNeighbor branches including >16 map cutover and empty target.
	t.Run("sequential_neighbor_matrix", func(t *testing.T) {
		t.Parallel()
		if got := recoverSequentialNeighbor([]NodeID{1, 2, 3}, nil, 2); got != 0 {
			t.Fatalf("empty curOrder = %d, want 0", got)
		}
		if got := recoverSequentialNeighbor([]NodeID{1, 2}, []NodeID{5, 6}, 99); got != 5 {
			t.Fatalf("missing lost = %d, want 5", got)
		}
		if got := recoverSequentialNeighbor([]NodeID{1, 2, 3}, []NodeID{1, 3}, 2); got != 3 {
			t.Fatalf("middle removed = %d, want 3", got)
		}
		if got := recoverSequentialNeighbor([]NodeID{1, 2, 3}, []NodeID{1, 2}, 3); got != 2 {
			t.Fatalf("tail removed = %d, want 2", got)
		}
		if got := recoverSequentialNeighbor([]NodeID{1, 2, 3}, []NodeID{2, 3}, 1); got != 2 {
			t.Fatalf("head removed = %d, want 2", got)
		}
		// >16 items exercises the map-backed lookup path.
		var prev, cur []NodeID
		for i := 1; i <= 20; i++ {
			id := NodeID(i)
			prev = append(prev, id)
			if i != 12 {
				cur = append(cur, id)
			}
		}
		if got := recoverSequentialNeighbor(prev, cur, 12); got != 13 {
			t.Fatalf("map-cutover neighbor = %d, want 13", got)
		}
	})

	// Phase 1 removal, Phase 2 hide/disable, focusVisible preservation, and empty fallback.
	t.Run("phase1_and_phase2_recovery", func(t *testing.T) {
		t.Parallel()
		show2 := NewState(true)
		hide1 := NewState(false)
		disable3 := NewState(false)
		showAll := NewState(true)
		r1, r2, r3 := NewRef(), NewRef(), NewRef()
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				if !showAll.Get(cx) {
					return Div().Style(NewStyle().Width(20).Height(20).Build())
				}
				var kids []Element
				s1 := NewStyle().Width(20).Height(20)
				if hide1.Get(cx) {
					s1 = s1.Hidden(true)
				}
				kids = append(kids, Div().Key("1").Ref(r1).Focusable(true).Style(s1.Build()))
				if show2.Get(cx) {
					kids = append(kids, Div().Key("2").Ref(r2).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()))
				}
				kids = append(kids, Div().Key("3").Ref(r3).Focusable(true).Disabled(disable3.Get(cx)).Style(NewStyle().Width(20).Height(20).Build()))
				return Column(kids...)
			}),
		})
		defer hc.Close()

		// Focus item 2 with visible=true, then remove item 2 in Phase 1 -> recovers item 3 keeping visible=true.
		hc.Focus(uint64(r2.NodeID()))
		hc.Settle()
		show2.Set(false)
		hc.Settle()
		if hc.FocusedNode() != uint64(r3.NodeID()) || !hc.FocusVisible() {
			t.Fatalf("after Phase 1 remove focus=(%d,%v), want (%d,true)", hc.FocusedNode(), hc.FocusVisible(), r3.NodeID())
		}

		// Disable item 3 in Phase 2 -> recovers predecessor item 1 keeping visible=true.
		disable3.Set(true)
		hc.Settle()
		if hc.FocusedNode() != uint64(r1.NodeID()) || !hc.FocusVisible() {
			t.Fatalf("after Phase 2 disable focus=(%d,%v), want (%d,true)", hc.FocusedNode(), hc.FocusVisible(), r1.NodeID())
		}

		// Hide item 1 via Phase 2 style with visible=false -> no tab stops left, clears both nodeID and visible.
		mustMouseDown(hc, 5, 5, PointerButtonPrimary)
		mustMouseUp(hc, 5, 5, PointerButtonPrimary)
		hc.Settle()
		hide1.Set(true)
		hc.Settle()
		if hc.FocusedNode() != 0 || hc.FocusVisible() {
			t.Fatalf("after hiding last focusable node focus=(%d,%v), want (0,false)", hc.FocusedNode(), hc.FocusVisible())
		}

		// Restore, focus, then clear whole tree.
		hide1.Set(false)
		hc.Settle()
		hc.Focus(uint64(r1.NodeID()))
		hc.Settle()
		showAll.Set(false)
		hc.Settle()
		if hc.FocusedNode() != 0 || hc.FocusVisible() {
			t.Fatalf("empty tree focus=(%d,%v), want (0,false)", hc.FocusedNode(), hc.FocusVisible())
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental = %v", err)
		}
	})

	// recoverBoundarySingle with nested boundary bubbling and panic snapshot retention.
	t.Run("nested_boundary_and_panic_snapshot_retention", func(t *testing.T) {
		t.Parallel()
		failInner := NewState(false)
		failOuter := false
		rBefore, rInner, rOuter := NewRef(), NewRef(), NewRef()
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(
				Div().Ref(rBefore).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("before"),
				ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element {
								return Div().Ref(rInner).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if failInner.Get(rc) {
											panic("inner-boom")
										}
										return RGB(0x111111)
									}),
								}).ID("inner")
							},
							func(error, func()) Element {
								if failOuter {
									panic("inner-fb-boom")
								}
								return Div().Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("inner-fb")
							},
						)
					},
					func(error, func()) Element {
						return Div().Ref(rOuter).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("outer-fb")
					},
				),
			),
		})
		defer hc.Close()
		hc.Focus(uint64(rInner.NodeID()))
		hc.Settle()

		failOuter = true
		failInner.Set(true)
		hc.Settle()
		if rOuter.NodeID() == 0 {
			t.Fatal("outer fallback did not mount rOuter")
		}
		if hc.FocusedNode() != uint64(rOuter.NodeID()) || !hc.FocusVisible() {
			t.Fatalf("nested boundary recovery focus=(%d,%v), want (%d,true)", hc.FocusedNode(), hc.FocusVisible(), rOuter.NodeID())
		}
		if rInner.NodeID() != 0 || rInner.ownerTree != nil {
			t.Fatalf("dead inner Ref stayed bound: (%d,%p)", rInner.NodeID(), rInner.ownerTree)
		}

		// Test panic snapshot retention with 3 stops [A, B, C]: focus C, hide C reactively in
		// the panicking frame so retry recovers predecessor B (not curOrder[0] == A).
		rA, rB, rC := NewRef(), NewRef(), NewRef()
		hideC := NewState(false)
		shouldThrow := true
		hc2 := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				sC := NewStyle().Width(20).Height(20)
				if hideC.Get(cx) {
					sC = sC.Hidden(true)
				}
				return Column(
					Div().Ref(rA).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("rtA"),
					Div().Ref(rB).Focusable(true).Style(NewStyle().Width(20).Height(20).Build()).ID("rtB"),
					Div().Ref(rC).Focusable(true).Style(sC.Build()).Paint(PaintBindings{
						Background: NewComputed(func(rc ReadContext) Color {
							if hideC.Get(rc) && shouldThrow {
								shouldThrow = false
								panic("transient-boom")
							}
							return RGB(0x222222)
						}),
					}).ID("rtC"),
				)
			}),
		})
		defer hc2.Close()
		hc2.Focus(uint64(rC.NodeID()))
		hc2.Settle()
		hideC.Set(true)
		func() {
			defer func() { _ = recover() }()
			hc2.Frame()
		}()
		if !hc2.win.focus.snap.hasSnapshot {
			t.Fatal("frame panic must retain tabOrder snapshot for retry")
		}
		hc2.Settle()
		if hc2.FocusedNode() != uint64(rB.NodeID()) {
			t.Fatalf("retry after panic recovered %d, want predecessor B (%d) instead of A (%d)", hc2.FocusedNode(), rB.NodeID(), rA.NodeID())
		}
	})

	// prevTabOrder > 256 cap release path.
	t.Run("prev_tab_order_cap_release", func(t *testing.T) {
		t.Parallel()
		kids := make([]Element, 260)
		refs := make([]*Ref, 260)
		for i := range kids {
			refs[i] = NewRef()
			kids[i] = Div().Ref(refs[i]).Focusable(true).Style(NewStyle().Width(2).Height(2).Build())
		}
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Column(kids...),
		})
		defer hc.Close()
		hc.Focus(uint64(refs[0].NodeID()))
		// Frame 1 runs Phase 1/2 snapshot? Trigger a Phase 2 style dirty with focus set so snapshot grows > 256 before settle releases it.
		hc.Frame()
		target := hc.win.pipeline.tree.arena.resolve(refs[0].NodeID())
		hc.win.pipeline.tree.markDirty(target, dirtyStyle)
		hc.win.ensurePreFrameFocusSnapshot(hc.win.pipeline.tree)
		if cap(hc.win.focus.snap.tabOrder) <= maxPrevTabOrderRetain {
			t.Fatalf("expected tabOrder cap > %d before settle, got %d", maxPrevTabOrderRetain, cap(hc.win.focus.snap.tabOrder))
		}
		hc.Settle()
		if hc.win.focus.snap.tabOrder != nil {
			t.Fatal("expected tabOrder released when cap > 256")
		}
	})
}

func TestFocusRingGeometryAndThemeLinkage(t *testing.T) {
	t.Parallel()

	ref := NewRef()
	app := NewApp()
	defer app.closeApp()
	th := LightTheme()
	th.Focus = RGB(0x1166FF)
	app.SetTheme(th)

	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  200,
		Height: 100,
		Root: Div().Style(NewStyle().Width(100).Height(60).Build()).Children(
			Div().Ref(ref).Focusable(true).Style(NewStyle().Width(50).Height(30).Radius(6).RadiusTopRight(0).Opacity(0.8).OverflowHidden().Build()).ID("ring-target").Children(
				Div().Style(NewStyle().Width(10).Height(10).Background(RGB(0x00AA44)).Build()),
			),
		),
	})
	defer hc.Close()

	hc.Focus(uint64(ref.NodeID()))
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental with focus ring = %v", err)
	}

	sc := hc.win.pipeline.render.presentedScene()
	if len(sc.Quads) < 2 {
		t.Fatalf("expected child quad + focus ring quad in presented scene, got %d", len(sc.Quads))
	}
	ring := sc.Quads[len(sc.Quads)-1]
	wantRadii := [4]float32{8, 0, 8, 8}
	if ring.Radii != wantRadii {
		t.Fatalf("focus ring radii = %v, want %v", ring.Radii, wantRadii)
	}
	if ring.BorderWidth != focusRingWidth {
		t.Fatalf("focus ring border width = %v, want %v", ring.BorderWidth, focusRingWidth)
	}
	wantBorder := toSceneColor(th.Focus.Resolve(th))
	if ring.BorderColor != wantBorder {
		t.Fatalf("focus ring border color = %+v, want %+v", ring.BorderColor, wantBorder)
	}
	target := hc.win.pipeline.tree.arena.resolve(ref.NodeID())
	wantInk := target.inkBounds
	if wantInk.Width < target.bounds.Width+2*focusRingWidth {
		t.Fatalf("inkBounds %+v did not expand for focus ring around %+v", wantInk, target.bounds)
	}
	if target.sub&subHasFocus == 0 || hc.win.pipeline.tree.rootNode().below&subHasFocus == 0 {
		t.Fatalf("subHasFocus missing: target.sub=%#x root.below=%#x", target.sub, hc.win.pipeline.tree.rootNode().below)
	}
	// Focus ring must be emitted after PopClip (restoring the outer clip) and before CmdLayerEnd.
	clipCmdCount, popClipIdx, lastQuadIdx, lastLayerEndIdx := 0, -1, -1, -1
	for i, cmd := range sc.Cmds {
		switch cmd.Kind {
		case scene.CmdClip:
			clipCmdCount++
			if clipCmdCount == 2 {
				popClipIdx = i
			}
		case scene.CmdQuads:
			lastQuadIdx = i
		case scene.CmdLayerEnd:
			lastLayerEndIdx = i
		}
	}
	if popClipIdx < 0 || lastQuadIdx <= popClipIdx || lastLayerEndIdx <= lastQuadIdx {
		t.Fatalf("expected focus ring CmdQuads after PopClip (idx=%d) and before CmdLayerEnd (idx=%d), got quad=%d cmds=%+v", popClipIdx, lastLayerEndIdx, lastQuadIdx, sc.Cmds)
	}

	// Setting Theme.Focus alpha to 0 propagates via inhTheme (dirtyPaint|dirtySummary) and hides ring.
	thTransparent := *th
	thTransparent.Focus = RGBA(0, 0)
	app.SetTheme(&thTransparent)
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after transparent Focus theme = %v", err)
	}
	sc2 := hc.win.pipeline.render.presentedScene()
	if len(sc2.Quads) != 1 {
		t.Fatalf("expected only child quad when Theme.Focus alpha=0, got %d", len(sc2.Quads))
	}
}

func TestFocusRingStyleSuppressesRingInkAndPrivateRedaction(t *testing.T) {
	t.Parallel()

	hideRing := NewState(true)
	overrideShow := NewState(false)
	boxRef := NewRef()
	edState := NewTextFieldState("secret")
	edHide := NewState(false)
	edRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                240,
		Height:               160,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			styles := []Style{NewStyle().Width(100).Height(30).Background(ColorSurface).Build()}
			if hideRing.Get(cx) {
				styles = append(styles, NewStyle().FocusRing(FocusRingNone).Build())
			}
			if overrideShow.Get(cx) {
				styles = append(styles, NewStyle().FocusRing(FocusRingAuto).Build())
			}
			edStyle := NewStyle().Width(100).Height(30).Build()
			if edHide.Get(cx) {
				edStyle = NewStyle().Width(100).Height(30).FocusRing(FocusRingNone).Build()
			}
			return Column(
				Div().ID("box").Ref(boxRef).Focusable(true).Private().Style(styles...),
				EditableText(EditableTextSpec{State: edState}).ID("ed").Ref(edRef).Style(edStyle),
			)
		}),
	})
	defer hc.Close()

	// Keyboard Tab focuses "box" and turns focusVisible=true.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Frame()
	tree := hc.win.pipeline.tree
	boxNode := tree.arena.resolve(boxRef.NodeID())
	if boxNode == nil || boxNode.flags&flagHasFocus == 0 || !hc.win.focus.focusVisible {
		t.Fatalf("box must stay focusable with FocusRing(false): node=%v focusVisible=%v", boxNode, hc.win.focus.focusVisible)
	}
	if boxNode.inkBounds != boxNode.bounds {
		t.Fatalf("FocusRing(false) expanded inkBounds: ink=%+v bounds=%+v", boxNode.inkBounds, boxNode.bounds)
	}
	scHidden := hc.win.pipeline.render.presentedScene()
	wantExpanded := toSceneRect(expandRect(boxNode.bounds, focusRingWidth))
	for _, q := range scHidden.Quads {
		if q.Bounds == wantExpanded {
			t.Fatalf("FocusRing(false) emitted expanded focus-ring or private mask quad: %+v", q)
		}
	}

	// Override with FocusRing(true): restores ring quad, expanded inkBounds, and private rounded mask quad.
	overrideShow.Set(true)
	hc.Frame()
	if boxNode.inkBounds == boxNode.bounds {
		t.Fatalf("FocusRing(true) override did not expand inkBounds: %+v", boxNode.inkBounds)
	}
	scShown := hc.win.pipeline.render.presentedScene()
	foundRingQuad := false
	foundPrivateMaskQuad := false
	for _, q := range scShown.Quads {
		if q.Bounds == wantExpanded && q.BorderWidth == focusRingWidth {
			foundRingQuad = true
		}
		if q.Bounds == wantExpanded && q.BorderWidth == 0 && q.Fill == (scene.Color{}) {
			foundPrivateMaskQuad = true
		}
	}
	if !foundRingQuad || !foundPrivateMaskQuad {
		t.Fatalf("FocusRing(true) override missing ring/private mask quads: ring=%v mask=%v", foundRingQuad, foundPrivateMaskQuad)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after FocusRing toggle failed: %v", err)
	}

	// Tab moves to EditableText: default has focus ring, explicit FocusRing(false) suppresses it.
	hc.win.sendKey(KeyEvent{Key: KeyTab})
	hc.Frame()
	edNode := tree.arena.resolve(edRef.NodeID())
	if edNode == nil || edNode.flags&flagHasFocus == 0 {
		t.Fatal("Tab did not advance focus from FocusRing(false) node to EditableText")
	}
	if !focusRingVisibleFor(tree, hc.win.focus.nodeID, hc.win.focus.focusVisible, edNode, hc.app.Theme()) {
		t.Fatal("EditableText must show focus ring by default")
	}
	edHide.Set(true)
	hc.Frame()
	if focusRingVisibleFor(tree, hc.win.focus.nodeID, hc.win.focus.focusVisible, edNode, hc.app.Theme()) {
		t.Fatal("EditableText with FocusRing(FocusRingNone) must hide focus ring")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after EditableText FocusRing(false) failed: %v", err)
	}
}

func TestDivExcludeFocusSubtreeAndModalIsolation(t *testing.T) {
	t.Parallel()

	app := NewApp()
	exclude := NewState(false)
	showModal := NewState(false)
	showNonModal := NewState(true)
	compTick := NewState(0)
	compBg := NewComputed(func(rc ReadContext) Color {
		_ = compTick.Get(rc)
		return RGB(0x222222)
	})
	paintStyleCalls := 0

	btnOuterRef := NewRef()
	btnInnerRef := NewRef()
	btnDeepRef := NewRef()
	btnModalRef := NewRef()
	btnNonModalRef := NewRef()
	paintExHostRef := NewRef()
	paintDeepRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                260,
		Height:               240,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			ex := exclude.Get(cx)
			var modalContent, nonModalContent func(*Cx) Element
			if showModal.Get(cx) {
				modalContent = func(*Cx) Element {
					return Div().ID("modal-btn").Ref(btnModalRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
				}
			}
			if showNonModal.Get(cx) {
				nonModalContent = func(*Cx) Element {
					return Div().ID("nonmodal-btn").Ref(btnNonModalRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build())
				}
			}
			return Column(
				Div().ID("outer-btn").Ref(btnOuterRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
				Column(
					Div().ID("inner-btn").Ref(btnInnerRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
					Div().ID("deep-wrap").Style(NewStyle().Width(80).Height(40).Build()).Child(
						Div().ID("deep-btn").Ref(btnDeepRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
					),
					Overlay(OverlaySpec{
						Position: &Point{X: 140, Y: 10},
						Content:  nonModalContent,
					}),
					Overlay(OverlaySpec{
						Modal:   true,
						Content: modalContent,
					}),
				).ID("ex-host").ExcludeFocus(ex).Style(NewStyle().Width(120).Height(120).Build()),
				// Independent paintSub host outside ex-host so inCtx.focusExcluded is false while
				// outCtx.focusExcluded becomes true when ex==true (100% mutation-proof short-circuit test).
				Div().ID("paint-ex-host").Ref(paintExHostRef).ExcludeFocus(ex).
					Style(NewStyle().Width(80).Height(40).Build()).
					Paint(PaintBindings{
						Background: compBg,
						Style: func(_ FrameClock, _ *PaintStyleBuilder) {
							if !app.isVerifyReadOnly() {
								paintStyleCalls++
							}
						},
					}).
					Child(
						Div().ID("paint-deep-btn").Ref(paintDeepRef).Focusable(true).Style(NewStyle().Width(40).Height(20).Build()),
					),
			)
		}),
	})
	defer hc.Close()
	if paintStyleCalls < 1 {
		t.Fatalf("expected initial frame to run PaintBindings.Style at least once, got %d", paintStyleCalls)
	}

	tree := hc.win.pipeline.tree
	// Focus inner-btn first, then enable ExcludeFocus(true) -> focus migrates away,
	// inner/deep/non-modal are excluded from tab stops, Ref.Focus, and semActFocus.
	hc.win.requestFocusRef(btnInnerRef)
	hc.Frame()
	if hc.win.focus.nodeID != btnInnerRef.NodeID() {
		t.Fatal("initial focus on inner-btn failed")
	}

	exclude.Set(true)
	hc.Frame()
	if hc.win.focus.nodeID == btnInnerRef.NodeID() {
		t.Fatal("ExcludeFocus(true) must evict focus from excluded subtree")
	}
	stops := collectAllTabStops(tree, tree.rootNode(), nil)
	if len(stops) != 1 || stops[0] != btnOuterRef.NodeID() {
		t.Fatalf("tab stops with ExcludeFocus(true) = %v, want only [outer=%d]", stops, btnOuterRef.NodeID())
	}
	if hc.win.performSemanticAction("deep-btn", "focus", "") {
		t.Fatal("semActFocus must reject focus-excluded node")
	}
	hc.win.requestFocusRef(btnDeepRef)
	hc.Frame()
	if hc.win.focus.nodeID == btnDeepRef.NodeID() {
		t.Fatal("programmatic Ref.Focus must reject focus-excluded node")
	}

	// Hit paintSub short-circuit (resolveDynamicNodeStyle -> inheritFromCleanNode) on paint-ex-host
	// where inCtx.focusExcluded == false -> outCtx.focusExcluded == true, forcing paint-deep-btn
	// to re-resolve and actively consume outCtx while proving evalPaintBindings did NOT re-run.
	pNode := tree.arena.resolve(paintExHostRef.NodeID())
	if pNode == nil || pNode.cold == nil || pNode.cold.dynStyle == nil || pNode.cold.dynStyle.paintSub == nil {
		t.Fatalf("expected paint-ex-host paintSub node, got %+v", pNode)
	}
	paintDeepNode := tree.arena.resolve(paintDeepRef.NodeID())
	if paintDeepNode == nil {
		t.Fatal("expected paint-deep-btn node")
	}
	beforeCalls := paintStyleCalls
	paintDeepNode.flags &^= flagFocusExcluded
	tree.markDirty(paintDeepNode, dirtyStyle)
	pNode.cold.dynStyle.paintSub.state = computedCheck
	tree.markDirty(pNode, dirtyStyle)
	hc.Frame()
	if pNode.cold.dynStyle.paintSub.state != computedClean {
		t.Fatalf("expected paintSub short-circuit to settle computedClean, got %v", pNode.cold.dynStyle.paintSub.state)
	}
	if paintStyleCalls != beforeCalls {
		t.Fatalf("paintSub short-circuit unexpectedly fell back to full evalPaintBindings: calls %d -> %d", beforeCalls, paintStyleCalls)
	}
	if paintDeepNode.flags&flagFocusExcluded == 0 {
		t.Fatal("paintSub short-circuit dropped inherited focusExcluded")
	}
	if hc.win.performSemanticAction("paint-deep-btn", "focus", "") {
		t.Fatal("semActFocus must reject focus-excluded paint-deep-btn after paintSub short-circuit")
	}

	// Modal overlay inside ExcludeFocus(true) host is isolated and focusable!
	showModal.Set(true)
	hc.Frame()
	modalStops := collectAllTabStops(tree, tree.rootNode(), nil)
	if len(modalStops) != 1 || modalStops[0] != btnModalRef.NodeID() {
		t.Fatalf("modal inside ExcludeFocus host tab stops = %v, want [modal=%d]", modalStops, btnModalRef.NodeID())
	}
	hc.win.requestFocusRef(btnModalRef)
	hc.Settle()
	if hc.win.focus.nodeID != btnModalRef.NodeID() {
		t.Fatal("modal button inside ExcludeFocus host must be focusable")
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental with ExcludeFocus + Modal failed: %v", err)
	}

	// Close modal, re-enable focus -> all buttons return to tab stops.
	showModal.Set(false)
	exclude.Set(false)
	hc.Settle()
	restoredStops := collectAllTabStops(tree, tree.rootNode(), nil)
	if len(restoredStops) != 5 {
		t.Fatalf("restored tab stops len = %d, want 5 (%v)", len(restoredStops), restoredStops)
	}
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after restoring ExcludeFocus failed: %v", err)
	}
}

func TestDivExcludeFocusNonModalOverlayDoesNotHijackSameFrameFocusOnOpen(t *testing.T) {
	t.Parallel()

	showOverlays := NewState(false)
	normalBtnRef := NewRef()
	excludedBtnRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                260,
		Height:               180,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			var normalContent, excludedContent func(*Cx) Element
			if showOverlays.Get(cx) {
				normalContent = func(*Cx) Element {
					return Div().ID("normal-ov-btn").Ref(normalBtnRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
				}
				excludedContent = func(*Cx) Element {
					return Div().ID("excluded-ov-btn").Ref(excludedBtnRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
				}
			}
			return Column(
				Overlay(OverlaySpec{
					Position:    &Point{X: 10, Y: 10},
					FocusOnOpen: true,
					Content:     normalContent,
				}),
				Div(
					Overlay(OverlaySpec{
						Position:    &Point{X: 100, Y: 10},
						FocusOnOpen: true,
						Content:     excludedContent,
					}),
				).ExcludeFocus(true).Style(NewStyle().Width(80).Height(40).Build()),
			)
		}),
	})
	defer hc.Close()

	showOverlays.Set(true)
	hc.Frame()
	if len(hc.win.pipeline.tree.overlays) != 2 {
		t.Fatalf("expected 2 active overlays, got %d", len(hc.win.pipeline.tree.overlays))
	}
	if len(hc.win.focus.overlayStack) != 1 {
		t.Fatalf("overlayStack len = %d, want 1 (excluded non-modal must not enter stack)", len(hc.win.focus.overlayStack))
	}
	if hc.win.focus.nodeID != normalBtnRef.NodeID() {
		t.Fatalf("focus nodeID = %d, want normal-ov-btn %d", hc.win.focus.nodeID, normalBtnRef.NodeID())
	}
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}

func TestDivExcludeFocusNonModalOverlayClearTriggersFocusOnOpen(t *testing.T) {
	t.Parallel()

	exclude := NewState(true)
	mountHost := NewState(true)
	outerBtnRef := NewRef()
	ovBtnRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                260,
		Height:               180,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			var host Element
			if mountHost.Get(cx) {
				host = Div(
					Overlay(OverlaySpec{
						Position:    &Point{X: 100, Y: 10},
						FocusOnOpen: true,
						Content: func(*Cx) Element {
							return Div().ID("ov-btn").Ref(ovBtnRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build())
						},
					}),
				).ExcludeFocus(exclude.Get(cx)).Style(NewStyle().Width(80).Height(40).Build())
			}
			return Column(
				Div().ID("outer-btn").Ref(outerBtnRef).Focusable(true).Style(NewStyle().Width(50).Height(20).Build()),
				host,
			)
		}),
	})
	defer hc.Close()

	if len(hc.win.pipeline.tree.overlays) != 1 || len(hc.win.focus.overlayStack) != 0 {
		t.Fatalf("initial active=%d stack=%d, want 1/0", len(hc.win.pipeline.tree.overlays), len(hc.win.focus.overlayStack))
	}
	if hc.win.focus.nodeID == ovBtnRef.NodeID() {
		t.Fatal("excluded non-modal overlay must not trigger FocusOnOpen while ExcludeFocus(true)")
	}

	exclude.Set(false)
	hc.Frame()
	if len(hc.win.focus.overlayStack) != 1 {
		t.Fatalf("overlayStack len after clearing ExcludeFocus = %d, want 1", len(hc.win.focus.overlayStack))
	}
	if hc.win.focus.nodeID != ovBtnRef.NodeID() {
		t.Fatalf("focus after clearing ExcludeFocus = %d, want ov-btn %d", hc.win.focus.nodeID, ovBtnRef.NodeID())
	}
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after clearing ExcludeFocus failed: %v", err)
	}

	// Unmounting the host prunes the dead overlay ID cleanly from overlayStack.
	mountHost.Set(false)
	hc.Frame()
	if len(hc.win.focus.overlayStack) != 0 {
		t.Fatalf("overlayStack len after unmount = %d, want 0", len(hc.win.focus.overlayStack))
	}
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after unmount failed: %v", err)
	}
}

func TestDivExcludeFocusNonModalOverlaySetPrunesStackRespectingRestoreFocusAndVisibility(t *testing.T) {
	t.Parallel()

	t.Run("restore_focus_false_recovers_sequential_neighbor_not_trigger", func(t *testing.T) {
		t.Parallel()
		exclude := NewState(false)
		trigRef := NewRef()
		afterRef := NewRef()
		ovBtnRef := NewRef()

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               180,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				return Column(
					Div().ID("trig-btn").Ref(trigRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					Div(
						Overlay(OverlaySpec{
							Position:     &Point{X: 120, Y: 10},
							TriggerRef:   trigRef,
							FocusOnOpen:  false,
							RestoreFocus: false,
							Content: func(*Cx) Element {
								return Div().ID("ov-btn").Ref(ovBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
							},
						}),
					).ExcludeFocus(exclude.Get(cx)).Style(NewStyle().Width(80).Height(30).Build()),
					Div().ID("after-btn").Ref(afterRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
				)
			}),
		})
		defer hc.Close()

		hc.win.requestFocusRef(ovBtnRef)
		hc.Frame()
		if hc.win.focus.nodeID != ovBtnRef.NodeID() || len(hc.win.focus.overlayStack) != 1 {
			t.Fatalf("pre-exclude focus=%d stack=%d, want ovBtn=%d/1", hc.win.focus.nodeID, len(hc.win.focus.overlayStack), ovBtnRef.NodeID())
		}

		exclude.Set(true)
		hc.Frame()
		if len(hc.win.focus.overlayStack) != 0 {
			t.Fatalf("overlayStack len after ExcludeFocus(true) = %d, want 0", len(hc.win.focus.overlayStack))
		}
		if hc.win.focus.nodeID != afterRef.NodeID() {
			t.Fatalf("RestoreFocus=false fallback focus = %d, want sequential neighbor after-btn %d (not trigger %d)",
				hc.win.focus.nodeID, afterRef.NodeID(), trigRef.NodeID())
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})

	t.Run("restore_focus_true_preserves_return_visible_false_after_tab_inside_overlay", func(t *testing.T) {
		t.Parallel()
		exclude := NewState(false)
		showOv := NewState(false)
		trigRef := NewRef()
		ovBtn1Ref := NewRef()
		ovBtn2Ref := NewRef()

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               180,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				var ovContent func(*Cx) Element
				if showOv.Get(cx) {
					ovContent = func(*Cx) Element {
						return Column(
							Div().ID("ov-btn-1").Ref(ovBtn1Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
							Div().ID("ov-btn-2").Ref(ovBtn2Ref).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
						)
					}
				}
				return Column(
					Div().ID("trig-btn").Ref(trigRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
					Div(
						Overlay(OverlaySpec{
							Position:     &Point{X: 120, Y: 10},
							TriggerRef:   trigRef,
							FocusOnOpen:  true,
							RestoreFocus: true,
							Content:      ovContent,
						}),
					).ExcludeFocus(exclude.Get(cx)).Style(NewStyle().Width(80).Height(30).Build()),
				)
			}),
		})
		defer hc.Close()

		mustMouseDown(hc, 10, 10, PointerButtonPrimary)
		mustMouseUp(hc, 10, 10, PointerButtonPrimary)
		hc.Frame()
		if hc.win.focus.nodeID != trigRef.NodeID() || hc.win.focus.focusVisible {
			t.Fatalf("pointer focus on trig-btn: node=%d visible=%v, want %d/false",
				hc.win.focus.nodeID, hc.win.focus.focusVisible, trigRef.NodeID())
		}

		showOv.Set(true)
		hc.Frame()
		if hc.win.focus.nodeID != ovBtn1Ref.NodeID() || len(hc.win.focus.overlayStack) != 1 || hc.win.focus.overlayStack[0].returnVisible {
			t.Fatalf("overlay open state: focus=%d stack=%+v", hc.win.focus.nodeID, hc.win.focus.overlayStack)
		}

		hc.win.sendKey(KeyEvent{Key: KeyTab})
		hc.Frame()
		if hc.win.focus.nodeID != ovBtn2Ref.NodeID() || !hc.win.focus.focusVisible {
			t.Fatalf("after Tab inside overlay: focus=%d visible=%v, want %d/true",
				hc.win.focus.nodeID, hc.win.focus.focusVisible, ovBtn2Ref.NodeID())
		}

		exclude.Set(true)
		hc.Frame()
		if len(hc.win.focus.overlayStack) != 0 {
			t.Fatalf("overlayStack len after ExcludeFocus(true) = %d, want 0", len(hc.win.focus.overlayStack))
		}
		if hc.win.focus.nodeID != trigRef.NodeID() || hc.win.focus.focusVisible {
			t.Fatalf("RestoreFocus=true after ExcludeFocus(true): focus=%d visible=%v, want trig=%d/false",
				hc.win.focus.nodeID, hc.win.focus.focusVisible, trigRef.NodeID())
		}
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental failed: %v", err)
		}
	})
}

func TestDivExcludeFocusModalAttachedOverlayRetainsL4ActionRouting(t *testing.T) {
	t.Parallel()

	app := NewApp()
	actAppBound := NewAction("ef.modal.attached.app", Mutate)
	actChainHop := NewAction("ef.modal.attached.hop", Mutate)
	appHits, hopHits := 0, 0
	app.On(actAppBound.Handle(func(*Cx) error {
		appHits++
		return nil
	}))
	if err := app.BindKeys(Key("ctrl-k", actAppBound), Key("ctrl-h", actChainHop)); err != nil {
		t.Fatalf("BindKeys: %v", err)
	}

	modalBtnRef := NewRef()
	exAnchorRef := NewRef()
	childOvBtnRef := NewRef()

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                260,
		Height:               180,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Div(
			Overlay(OverlaySpec{
				Modal:       true,
				FocusOnOpen: true,
				Content: func(*Cx) Element {
					return Column(
						Div().ID("modal-btn").Ref(modalBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build()),
						Div(
							Overlay(OverlaySpec{
								Position: &Point{X: 120, Y: 10},
								Content: func(*Cx) Element {
									return Div(
										Div().ID("ex-anchor").Ref(exAnchorRef).Action(actAppBound).Style(NewStyle().Width(40).Height(20).Build()),
									).On(actChainHop.Handle(func(*Cx) error {
										hopHits++
										return nil
									})).Style(NewStyle().Width(60).Height(30).Build())
								},
							}),
						).ExcludeFocus(true).Style(NewStyle().Width(80).Height(30).Build()),
						Overlay(OverlaySpec{
							AnchorRef: exAnchorRef,
							Content: func(*Cx) Element {
								return Div().ID("child-ov-btn").Ref(childOvBtnRef).Focusable(true).Style(NewStyle().Width(60).Height(20).Build())
							},
						}),
					).Style(NewStyle().Width(100).Height(100).Build())
				},
			}),
		).Style(NewStyle().Width(200).Height(140).Build()),
	})
	defer hc.Close()

	if got := len(hc.win.pipeline.tree.overlays); got != 3 {
		t.Fatalf("active overlays = %d, want 3", got)
	}
	if got := len(hc.win.focus.overlayStack); got != 2 {
		t.Fatalf("overlayStack len = %d, want 2 (modal + non-excluded child, excluding focus-excluded attached overlay)", got)
	}

	// 1. Focus inside modal: modalScopeHasActionBinding must still see Action binding on focus-excluded attached overlay.
	hc.win.requestFocusRef(modalBtnRef)
	hc.Frame()
	hc.win.sendKey(KeyEvent{Key: "k", Modifiers: ModifierControl})
	if appHits != 1 {
		t.Fatalf("L4 app action via focus-excluded attached overlay binding hits = %d, want 1", appHits)
	}

	// 2. Focus inside non-excluded child overlay anchored to focus-excluded attached overlay:
	// dispatchAttachedOverlayChain must still hop through the focus-excluded attached overlay's handler.
	hc.win.requestFocusRef(childOvBtnRef)
	hc.Frame()
	hc.win.sendKey(KeyEvent{Key: "h", Modifiers: ModifierControl})
	if hopHits != 1 {
		t.Fatalf("L4 attached overlay chain hop through focus-excluded overlay hits = %d, want 1", hopHits)
	}
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental failed: %v", err)
	}
}
