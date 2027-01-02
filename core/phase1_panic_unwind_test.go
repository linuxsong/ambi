package core

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
)

func countLiveArenaNodes(t *treeStore) int {
	n := 0
	t.arena.forEachLive(func(*RenderNode) {
		n++
	})
	return n
}

func assertTreeSingleParentInvariant(t *testing.T, tree *treeStore) {
	t.Helper()
	root := tree.rootNode()
	if root == nil {
		return
	}
	if root.parentPtr != nil {
		t.Fatalf("root %d has non-nil parentPtr %v", root.id, root.parentPtr)
	}
	seen := make(map[NodeID]*RenderNode)
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil {
			return
		}
		if n.flags&flagDead != 0 {
			t.Fatalf("live tree reached dead node %d", n.id)
		}
		if prevParent, dup := seen[n.id]; dup {
			t.Fatalf("live tree DAG violation: node %d reachable under both %v and %v", n.id, prevParent, n.parentPtr)
		}
		seen[n.id] = n.parentPtr
		for _, ch := range n.children {
			if ch == nil {
				continue
			}
			if ch.parentPtr != n {
				t.Fatalf("parentPtr mismatch: child %d has parentPtr=%v, want %v", ch.id, ch.parentPtr, n)
			}
			walk(ch)
		}
	}
	walk(root)
}

func waitForCondition(t *testing.T, pred func() bool) {
	t.Helper()
	const timeout = 2 * time.Second
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if pred() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func expectPanicString(t *testing.T, want string, fn func()) {
	t.Helper()
	got := expectErrorBoundaryPanic(t, fn)
	if got != want {
		t.Fatalf("panic value = %#v, want %q", got, want)
	}
}

func TestPhase1PanicUnwind_UpdateFramePendingMountRecovery(t *testing.T) {
	t.Parallel()

	showNewChild := NewState(false)
	panicB := NewState(false)

	var mountCount, unmountCount, effectRuns, effectCleanups atomic.Int32
	var resFetches, resDisposes atomic.Int32
	var handleCallbackRuns atomic.Int32
	var capturedHandle *Handle
	var childNodeID NodeID
	var childSlot *componentSlot

	root := Row(
		Func(func(cx *Cx) Element {
			if !showNewChild.Get(cx) {
				return Text("initial-a").ID("initial-a")
			}
			return Mount(func(ic *InitContext) *probeComp {
				Effect(ic, func(*Cx) func() {
					effectRuns.Add(1)
					return func() {
						effectCleanups.Add(1)
					}
				})
				_ = NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(_ ResourceContext, k int) (int, error) {
						resFetches.Add(1)
						return k * 10, nil
					},
					WithDispose(func(int) {
						resDisposes.Add(1)
					}),
				)
				return &probeComp{
					name: "new-child",
					mountFn: func(mcx *Cx) {
						mountCount.Add(1)
						capturedHandle = mcx.Handle()
					},
					unmountFn: func() {
						unmountCount.Add(1)
					},
					buildFn: func(*Cx) Element {
						return Text("new-child").ID("new-child")
					},
				}
			}).ID("new-child-comp")
		}),
		Func(func(cx *Cx) Element {
			if panicB.Get(cx) {
				panic("sibling-b-boom")
			}
			return Text("ok-b").ID("ok-b")
		}),
	)

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                240,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root:                 root,
	})
	pipe := hc.win.pipeline

	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("frame 1 VerifyIncremental: %v", err)
	}

	// Frame 2: siblingA mounts NewChild in-place, then siblingB panics without ErrorBoundary.
	showNewChild.Set(true)
	panicB.Set(true)
	expectPanicString(t, "sibling-b-boom", hc.Frame)

	// NewChild must remain live and queued for mount, with zero lifecycle execution on the failed frame.
	if mountCount.Load() != 0 || effectRuns.Load() != 0 || resFetches.Load() != 0 || unmountCount.Load() != 0 {
		t.Fatalf("failed frame ran lifecycle hooks: mount=%d effect=%d res=%d unmount=%d",
			mountCount.Load(), effectRuns.Load(), resFetches.Load(), unmountCount.Load())
	}
	assertTreeSingleParentInvariant(t, pipe.tree)
	newComp := findNodeByID(pipe.tree.rootNode(), "new-child-comp")
	if newComp == nil || newComp.cold == nil || newComp.cold.comp == nil {
		t.Fatalf("expected reachable new-child-comp node after unwind")
	}
	childNodeID = newComp.id
	childSlot = newComp.cold.comp
	if newComp.flags&flagMounted != 0 || childSlot.mounted {
		t.Fatalf("new-child-comp mounted prematurely on failed frame: flags=%v slot.mounted=%v", newComp.flags, childSlot.mounted)
	}
	if len(pipe.lifecycle.pendingMount) != 1 || pipe.lifecycle.pendingMount[0] != childNodeID {
		t.Fatalf("lifecycle.pendingMount = %v, want [%d]", pipe.lifecycle.pendingMount, childNodeID)
	}

	// Frame 2b: a second consecutive panic must not duplicate pendingMount or drop NewChild.
	expectPanicString(t, "sibling-b-boom", hc.Frame)
	if len(pipe.lifecycle.pendingMount) != 1 || pipe.lifecycle.pendingMount[0] != childNodeID {
		t.Fatalf("after 2nd panic lifecycle.pendingMount = %v, want [%d]", pipe.lifecycle.pendingMount, childNodeID)
	}
	if mountCount.Load() != 0 {
		t.Fatalf("mountCount after 2nd failed frame = %d, want 0", mountCount.Load())
	}

	// Frame 3: siblingB recovers; NewChild must mount automatically and become fully active.
	panicB.Set(false)
	hc.Frame()
	if err := pipe.lastVerifyErr; err != nil {
		t.Fatalf("recovery frame online VerifyIncremental: %v", err)
	}
	if mountCount.Load() != 1 || effectRuns.Load() != 1 {
		t.Fatalf("after recovery: mount=%d effect=%d, want 1/1", mountCount.Load(), effectRuns.Load())
	}
	if newComp.flags&flagMounted == 0 || !childSlot.mounted {
		t.Fatalf("new-child-comp not marked mounted after recovery: flags=%v slot.mounted=%v", newComp.flags, childSlot.mounted)
	}
	waitForCondition(t, func() bool {
		return resFetches.Load() == 1
	})
	// Verify Cx.Handle works because slot.mounted is now true (no zombie component).
	if capturedHandle == nil {
		t.Fatalf("OnMount did not capture Cx.Handle")
	}
	if !capturedHandle.Update(func(*Cx) { handleCallbackRuns.Add(1) }) {
		t.Fatalf("Handle.Update returned false for recovered component")
	}
	// Drain the async Resource completion and Handle.Update callback until settled, then verify Oracle.
	waitForCondition(t, func() bool {
		hc.Frame()
		return handleCallbackRuns.Load() == 1 && !hc.app.isBusyOrPending()
	})
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("settled recovery VerifyIncremental: %v", err)
	}

	hc.Close()
	if unmountCount.Load() != 1 || effectCleanups.Load() != 1 || resDisposes.Load() != 1 {
		t.Fatalf("after Close: unmount=%d effectCleanup=%d resDispose=%d, want 1/1/1",
			unmountCount.Load(), effectCleanups.Load(), resDisposes.Load())
	}
	if pipe.tree.arena.liveCount != 0 {
		t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
	}
}

func TestPhase1PanicUnwind_SyncFramePendingMountRecovery(t *testing.T) {
	t.Parallel()

	showNewChild := NewState(false)
	panicB := NewState(false)
	var mountCount, unmountCount int

	root := Row(
		Func(func(cx *Cx) Element {
			if !showNewChild.Get(cx) {
				return Text("init")
			}
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name:      "sync-child",
					mountFn:   func(*Cx) { mountCount++ },
					unmountFn: func() { unmountCount++ },
				}
			})
		}),
		Func(func(cx *Cx) Element {
			if panicB.Get(cx) {
				panic("sync-b-boom")
			}
			return Text("ok")
		}),
	)

	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)
	pipe.runSyncFrame(root, 200, 100, 1)

	showNewChild.Set(true)
	panicB.Set(true)
	expectPanicString(t, "sync-b-boom", func() {
		pipe.runSyncFrame(root, 200, 100, 1)
	})
	if mountCount != 0 || len(pipe.lifecycle.pendingMount) != 1 {
		t.Fatalf("after sync panic: mount=%d pendingMount=%d, want 0/1", mountCount, len(pipe.lifecycle.pendingMount))
	}

	panicB.Set(false)
	pipe.runSyncFrame(root, 200, 100, 1)
	if mountCount != 1 || unmountCount != 0 {
		t.Fatalf("after sync recovery: mount=%d unmount=%d, want 1/0", mountCount, unmountCount)
	}
}

func TestPhase1PanicUnwind_UpdateFramePendingMountRemovedNextFrame(t *testing.T) {
	t.Parallel()

	showNewChild := NewState(false)
	panicB := NewState(false)

	var mountCount, unmountCount, effectRuns, resFetches atomic.Int32
	var capturedSlot *componentSlot

	root := Row(
		Func(func(cx *Cx) Element {
			if !showNewChild.Get(cx) {
				return Text("empty-a")
			}
			return Mount(func(ic *InitContext) *probeComp {
				Effect(ic, func(*Cx) func() {
					effectRuns.Add(1)
					return nil
				})
				_ = NewResource(
					ic,
					func(ReadContext) (int, bool) { return 1, true },
					func(_ ResourceContext, k int) (int, error) {
						resFetches.Add(1)
						return k, nil
					},
				)
				return &probeComp{
					name:      "ephemeral-child",
					mountFn:   func(*Cx) { mountCount.Add(1) },
					unmountFn: func() { unmountCount.Add(1) },
					buildFn:   func(*Cx) Element { return Text("ephemeral") },
				}
			}).ID("ephemeral-comp")
		}),
		Func(func(cx *Cx) Element {
			if panicB.Get(cx) {
				panic("remove-next-frame-boom")
			}
			return Text("ok-b")
		}),
	)

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root:                 root,
	})
	pipe := hc.win.pipeline

	showNewChild.Set(true)
	panicB.Set(true)
	expectPanicString(t, "remove-next-frame-boom", hc.Frame)

	compNode := findNodeByID(pipe.tree.rootNode(), "ephemeral-comp")
	if compNode == nil || compNode.cold == nil || compNode.cold.comp == nil {
		t.Fatalf("expected reachable ephemeral-comp after panic frame")
	}
	capturedSlot = compNode.cold.comp

	// Next frame removes NewChild before it was ever mounted while siblingB recovers.
	showNewChild.Set(false)
	panicB.Set(false)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after removing pendingMount child: %v", err)
	}
	if mountCount.Load() != 0 || unmountCount.Load() != 0 || effectRuns.Load() != 0 || resFetches.Load() != 0 {
		t.Fatalf("removed unmounted child ran hooks: mount=%d unmount=%d effect=%d res=%d",
			mountCount.Load(), unmountCount.Load(), effectRuns.Load(), resFetches.Load())
	}
	if !capturedSlot.discarded || capturedSlot.mounted || capturedSlot.unmounted {
		t.Fatalf("slot state = (discarded=%v mounted=%v unmounted=%v), want (true, false, false)",
			capturedSlot.discarded, capturedSlot.mounted, capturedSlot.unmounted)
	}
	if len(pipe.lifecycle.pendingMount) != 0 || len(pipe.lifecycle.discardSlots) != 0 || len(pipe.lifecycle.unmountSlots) != 0 {
		t.Fatalf("lifecycle queues not drained: mount=%d discard=%d unmount=%d",
			len(pipe.lifecycle.pendingMount), len(pipe.lifecycle.discardSlots), len(pipe.lifecycle.unmountSlots))
	}

	hc.Close()
	if pipe.tree.arena.liveCount != 0 {
		t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
	}
}

func TestPhase1PanicUnwind_FirstFrameOrphanNewNodesCleaned(t *testing.T) {
	t.Parallel()

	gk := NewGlobalKey()
	panicB := NewState(true)
	editState := NewTextFieldState("")
	var mountA, unmountA, mountB, unmountB, effectA int

	root := Row(
		Mount(func(ic *InitContext) *probeComp {
			Effect(ic, func(*Cx) func() {
				effectA++
				return nil
			})
			return &probeComp{
				name:      "first-a",
				mountFn:   func(*Cx) { mountA++ },
				unmountFn: func() { unmountA++ },
				buildFn: func(*Cx) Element {
					return Column(
						Div().GlobalKey(gk).ID("orphan-a"),
						EditableText(EditableTextSpec{State: editState}),
						Overlay(OverlaySpec{
							Content: func(*Cx) Element { return Text("ov") },
						}),
					)
				},
			}
		}),
		Mount(func(*InitContext) *probeComp {
			return &probeComp{
				name:      "first-b",
				mountFn:   func(*Cx) { mountB++ },
				unmountFn: func() { unmountB++ },
				buildFn: func(cx *Cx) Element {
					if panicB.Get(cx) {
						panic("first-frame-b-boom")
					}
					return Text("first-b-ok").ID("first-b-ok")
				},
			}
		}),
	)

	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	pipe.rootEl = root
	pipe.viewWidth = 240
	pipe.viewHeight = 120
	pipe.viewScale = 1
	pipe.verifyIncremental = true

	// Frame 1 panics before Row.children or tree.root is assigned; every allocated node is unreachable.
	expectPanicString(t, "first-frame-b-boom", pipe.runFrame)

	if tree.root != 0 {
		t.Fatalf("tree.root = %d, want 0 after first-frame panic", tree.root)
	}
	if live := countLiveArenaNodes(tree); live != 0 {
		t.Fatalf("first-frame panic left %d live orphan arena nodes, want 0", live)
	}
	if len(tree.globalKeys) != 0 {
		t.Fatalf("first-frame panic leaked globalKeys: %v", tree.globalKeys)
	}
	if tree.overlayHostCount != 0 || tree.editableNodeCount != 0 {
		t.Fatalf("first-frame panic leaked host counters: overlay=%d editable=%d",
			tree.overlayHostCount, tree.editableNodeCount)
	}
	if len(pipe.lifecycle.pendingMount) != 0 {
		t.Fatalf("unreachable first-frame components leaked into pendingMount: %v", pipe.lifecycle.pendingMount)
	}
	if len(pipe.lifecycle.discardSlots) != 2 || len(pipe.lifecycle.unmountSlots) != 0 {
		t.Fatalf("first-frame panic slot staging: discard=%d unmount=%d, want 2/0",
			len(pipe.lifecycle.discardSlots), len(pipe.lifecycle.unmountSlots))
	}
	if mountA != 0 || unmountA != 0 || mountB != 0 || unmountB != 0 || effectA != 0 {
		t.Fatalf("first-frame panic ran lifecycle hooks: mountA=%d unmountA=%d mountB=%d unmountB=%d effectA=%d",
			mountA, unmountA, mountB, unmountB, effectA)
	}
	if _, err := tree.lookupByID("orphan-a"); err == nil {
		t.Fatalf("idIndex resolved orphan-a after first-frame panic")
	}

	// Frame 2 recovers cleanly and mounts each component exactly once.
	panicB.Set(false)
	pipe.runFrame()
	if err := pipe.lastVerifyErr; err != nil {
		t.Fatalf("first-frame recovery VerifyIncremental: %v", err)
	}
	if mountA != 1 || mountB != 1 || effectA != 1 || unmountA != 0 || unmountB != 0 {
		t.Fatalf("after first-frame recovery: mountA=%d mountB=%d effectA=%d unmountA=%d unmountB=%d",
			mountA, mountB, effectA, unmountA, unmountB)
	}
	if _, err := tree.lookupByID("orphan-a"); err != nil {
		t.Fatalf("lookupByID(orphan-a) after recovery failed: %v", err)
	}
	if len(tree.globalKeys) != 1 {
		t.Fatalf("globalKeys len after recovery = %d, want 1", len(tree.globalKeys))
	}
}

func TestPhase1PanicUnwind_UpdateFrameDetachedRootsUnmountAndClose(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		recoverNextFrm bool
	}{
		{name: "recover_next_frame", recoverNextFrm: true},
		{name: "close_without_recovery_frame", recoverNextFrm: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			keepOld := NewState(true)
			panicB := NewState(false)

			var mountCount, unmountCount, effectCleanups, resCancelled atomic.Int32
			resStarted := make(chan struct{}, 1)

			root := Row(
				Func(func(cx *Cx) Element {
					if !keepOld.Get(cx) {
						return Text("removed-old")
					}
					return Mount(func(ic *InitContext) *probeComp {
						Effect(ic, func(*Cx) func() {
							return func() {
								effectCleanups.Add(1)
							}
						})
						_ = NewResource(
							ic,
							func(ReadContext) (int, bool) { return 1, true },
							func(ctx ResourceContext, _ int) (int, error) {
								select {
								case resStarted <- struct{}{}:
								default:
								}
								<-ctx.Done()
								resCancelled.Add(1)
								return 0, ctx.Err()
							},
						)
						return &probeComp{
							name:      "old-comp",
							mountFn:   func(*Cx) { mountCount.Add(1) },
							unmountFn: func() { unmountCount.Add(1) },
							buildFn:   func(*Cx) Element { return Text("old-body").ID("old-body") },
						}
					}).ID("old-comp")
				}),
				Func(func(cx *Cx) Element {
					if panicB.Get(cx) {
						panic("detached-b-boom")
					}
					return Text("ok-b")
				}),
			)

			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				Width:                240,
				Height:               120,
				VerifyIncremental:    true,
				VerifyIncrementalSet: true,
				Root:                 root,
			})
			pipe := hc.win.pipeline

			select {
			case <-resStarted:
			case <-time.After(2 * time.Second):
				t.Fatalf("resource did not start on initial mount")
			}
			oldNode := findNodeByID(pipe.tree.rootNode(), "old-comp")
			if oldNode == nil {
				t.Fatalf("old-comp not found after frame 1")
			}

			// Frame 2: siblingA detaches old-comp, then siblingB panics.
			keepOld.Set(false)
			panicB.Set(true)
			expectPanicString(t, "detached-b-boom", hc.Frame)

			// User unmount callbacks must not run on the panicking frame (do not mask original panic).
			if unmountCount.Load() != 0 || effectCleanups.Load() != 0 || resCancelled.Load() != 0 {
				t.Fatalf("unmount callbacks ran during panic unwind: unmount=%d cleanup=%d resCancel=%d",
					unmountCount.Load(), effectCleanups.Load(), resCancelled.Load())
			}
			if oldNode.flags&flagDead == 0 {
				t.Fatalf("detached old-comp not marked dead on unwind")
			}
			if len(pipe.lifecycle.unmountSlots) != 1 {
				t.Fatalf("lifecycle.unmountSlots len = %d, want 1", len(pipe.lifecycle.unmountSlots))
			}

			if tc.recoverNextFrm {
				panicB.Set(false)
				hc.Frame()
				if err := pipe.lastVerifyErr; err != nil {
					t.Fatalf("online VerifyIncremental after recovery: %v", err)
				}
				if unmountCount.Load() != 1 || effectCleanups.Load() != 1 {
					t.Fatalf("after recovery: unmount=%d cleanup=%d, want 1/1", unmountCount.Load(), effectCleanups.Load())
				}
				waitForCondition(t, func() bool {
					hc.Frame()
					return resCancelled.Load() == 1 && !hc.app.isBusyOrPending()
				})
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("settled VerifyIncremental after recovery: %v", err)
				}
				hc.Close()
			} else {
				hc.Close()
				if unmountCount.Load() != 1 || effectCleanups.Load() != 1 {
					t.Fatalf("after Close without recovery: unmount=%d cleanup=%d, want 1/1", unmountCount.Load(), effectCleanups.Load())
				}
				waitForCondition(t, func() bool {
					return resCancelled.Load() == 1
				})
			}

			// Verify exact-once unmount and zero arena leaks.
			if mountCount.Load() != 1 || unmountCount.Load() != 1 || effectCleanups.Load() != 1 {
				t.Fatalf("final lifecycle counts: mount=%d unmount=%d cleanup=%d, want 1/1/1",
					mountCount.Load(), unmountCount.Load(), effectCleanups.Load())
			}
			if pipe.tree.arena.liveCount != 0 {
				t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
			}
		})
	}
}

func TestPhase1PanicUnwind_GlobalKeyMigrationAndReachableDetachedSafety(t *testing.T) {
	t.Parallel()

	t.Run("m1_detached_then_migrated_to_live_sibling_not_killed", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		inB := NewState(false)
		panicC := NewState(false)
		var mounts, unmounts int

		makeTarget := func() Element {
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name:      "gk-target",
					mountFn:   func(*Cx) { mounts++ },
					unmountFn: func() { unmounts++ },
					buildFn:   func(*Cx) Element { return Text("gk-target").ID("gk-target") },
				}
			}).GlobalKey(gk).ID("gk-node")
		}

		root := Row(
			Func(func(cx *Cx) Element {
				if inB.Get(cx) {
					return Text("a-empty")
				}
				return makeTarget()
			}),
			Func(func(cx *Cx) Element {
				if !inB.Get(cx) {
					return Text("b-empty")
				}
				return makeTarget()
			}),
			Func(func(cx *Cx) Element {
				if panicC.Get(cx) {
					panic("m1-c-boom")
				}
				return Text("c-ok")
			}),
		)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		targetNode := findNodeByID(pipe.tree.rootNode(), "gk-node")
		if targetNode == nil {
			t.Fatalf("gk-node missing after frame 1")
		}

		// CompA detaches target (into st.detachedRoots), CompB migrates target into live tree, CompC panics.
		inB.Set(true)
		panicC.Set(true)
		expectPanicString(t, "m1-c-boom", hc.Frame)

		assertTreeSingleParentInvariant(t, pipe.tree)
		if targetNode.flags&flagDead != 0 {
			t.Fatalf("reachable migrated targetNode was falsely killed during unwind")
		}
		if len(pipe.lifecycle.unmountSlots) != 0 || unmounts != 0 {
			t.Fatalf("reachable targetNode scheduled for unmount: queue=%d unmounts=%d",
				len(pipe.lifecycle.unmountSlots), unmounts)
		}
		if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != targetNode.id {
			t.Fatalf("globalKeys[gk] = %d, want %d", gotID, targetNode.id)
		}

		panicC.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("M1 recovery VerifyIncremental: %v", err)
		}
		if mounts != 1 || unmounts != 0 {
			t.Fatalf("M1 after recovery: mounts=%d unmounts=%d, want 1/0", mounts, unmounts)
		}
		hc.Close()
		if unmounts != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("M1 after Close: unmounts=%d liveCount=%d, want 1/0", unmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("m1_detached_wrapper_spares_migrated_child_and_unmounts_sibling", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		inB := NewState(false)
		panicC := NewState(false)
		var targetMounts, targetUnmounts, sibUnmounts int

		makeTarget := func() Element {
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name:      "gk-inner",
					mountFn:   func(*Cx) { targetMounts++ },
					unmountFn: func() { targetUnmounts++ },
					buildFn:   func(*Cx) Element { return Text("gk-inner") },
				}
			}).GlobalKey(gk).ID("gk-inner")
		}

		root := Row(
			Func(func(cx *Cx) Element {
				if inB.Get(cx) {
					return Text("a-empty")
				}
				return Column(
					Mount(func(*InitContext) *probeComp {
						return &probeComp{
							name:      "old-sib",
							unmountFn: func() { sibUnmounts++ },
						}
					}),
					makeTarget(),
				)
			}),
			Func(func(cx *Cx) Element {
				if !inB.Get(cx) {
					return Text("b-empty")
				}
				return makeTarget()
			}),
			Func(func(cx *Cx) Element {
				if panicC.Get(cx) {
					panic("wrapper-c-boom")
				}
				return Text("c-ok")
			}),
		)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline

		inB.Set(true)
		panicC.Set(true)
		expectPanicString(t, "wrapper-c-boom", hc.Frame)

		assertTreeSingleParentInvariant(t, pipe.tree)
		if len(pipe.lifecycle.unmountSlots) != 1 {
			t.Fatalf("unmountSlots len = %d, want 1 (only old-sib)", len(pipe.lifecycle.unmountSlots))
		}

		panicC.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("wrapper recovery VerifyIncremental: %v", err)
		}
		if sibUnmounts != 1 || targetMounts != 1 || targetUnmounts != 0 {
			t.Fatalf("after recovery: sibUnmounts=%d targetMounts=%d targetUnmounts=%d, want 1/1/0",
				sibUnmounts, targetMounts, targetUnmounts)
		}
		hc.Close()
		if targetUnmounts != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("after Close: targetUnmounts=%d liveCount=%d, want 1/0", targetUnmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("m2_migrated_to_left_before_right_old_parent_visited", func(t *testing.T) {
		t.Parallel()
		for _, closeEarly := range []bool{false, true} {
			name := "recover"
			if closeEarly {
				name = "close_without_recovery"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				gk := NewGlobalKey()
				inLeft := NewState(false)
				panicMid := NewState(false)
				var mounts, unmounts int

				makeTarget := func() Element {
					return Mount(func(*InitContext) *probeComp {
						return &probeComp{
							name:      "m2-target",
							mountFn:   func(*Cx) { mounts++ },
							unmountFn: func() { unmounts++ },
							buildFn:   func(*Cx) Element { return Text("m2-target") },
						}
					}).GlobalKey(gk).ID("m2-node")
				}

				root := Row(
					Func(func(cx *Cx) Element {
						if !inLeft.Get(cx) {
							return Text("left-empty")
						}
						return makeTarget()
					}),
					Func(func(cx *Cx) Element {
						if panicMid.Get(cx) {
							panic("m2-mid-boom")
						}
						return Text("mid-ok")
					}),
					Func(func(cx *Cx) Element {
						if inLeft.Get(cx) {
							return Column(Text("right-kept").ID("right-kept"))
						}
						return Column(Text("right-kept").ID("right-kept"), makeTarget())
					}),
				)

				hc := newTestHeadless(t, corebridge.HeadlessConfig{
					Width:                240,
					Height:               120,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
					Root:                 root,
				})
				pipe := hc.win.pipeline

				// Left migrates target first, mid panics before right removes old slot.
				inLeft.Set(true)
				panicMid.Set(true)
				expectPanicString(t, "m2-mid-boom", hc.Frame)

				// Live tree must already be strictly single-parent (no DAG duplicate ref),
				// and the old parent's remaining sibling must stay intact.
				assertTreeSingleParentInvariant(t, pipe.tree)
				if findNodeByID(pipe.tree.rootNode(), "right-kept") == nil {
					t.Fatalf("M2 unwind dropped unrelated sibling right-kept from old parent")
				}
				if unmounts != 0 || len(pipe.lifecycle.unmountSlots) != 0 {
					t.Fatalf("M2 unwind falsely unmounted target: unmounts=%d queue=%d",
						unmounts, len(pipe.lifecycle.unmountSlots))
				}

				if !closeEarly {
					panicMid.Set(false)
					hc.Frame()
					if err := hc.VerifyIncremental(); err != nil {
						t.Fatalf("M2 recovery VerifyIncremental: %v", err)
					}
					if mounts != 1 || unmounts != 0 {
						t.Fatalf("M2 after recovery: mounts=%d unmounts=%d, want 1/0", mounts, unmounts)
					}
				}

				hc.Close()
				if mounts != 1 || unmounts != 1 || pipe.tree.arena.liveCount != 0 {
					t.Fatalf("M2 after Close: mounts=%d unmounts=%d liveCount=%d, want 1/1/0",
						mounts, unmounts, pipe.tree.arena.liveCount)
				}
			})
		}
	})

	t.Run("m3_orphan_new_parent_steals_global_key_then_sibling_panics", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		moveToNewParent := NewState(false)
		panicSecond := NewState(false)
		var mounts, unmounts int

		makeTarget := func() Element {
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name:      "m3-target",
					mountFn:   func(*Cx) { mounts++ },
					unmountFn: func() { unmounts++ },
					buildFn:   func(*Cx) Element { return Text("m3-target") },
				}
			}).GlobalKey(gk).ID("m3-node")
		}

		root := Func(func(cx *Cx) Element {
			if !moveToNewParent.Get(cx) {
				return Row(
					Text("placeholder"),
					Div(makeTarget()).ID("old-box"),
				)
			}
			// First child is a brand-new uncommitted Div container wrapping target,
			// followed by a panicking sibling before Row.children is updated.
			return Row(
				Div(makeTarget()).ID("new-box"),
				Func(func(cx *Cx) Element {
					if panicSecond.Get(cx) {
						panic("m3-sibling-boom")
					}
					return Text("second-ok")
				}),
			)
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		oldBox := findNodeByID(pipe.tree.rootNode(), "old-box")
		targetNode := findNodeByID(pipe.tree.rootNode(), "m3-node")
		if oldBox == nil || targetNode == nil {
			t.Fatalf("missing old-box or m3-node after frame 1")
		}

		moveToNewParent.Set(true)
		panicSecond.Set(true)
		expectPanicString(t, "m3-sibling-boom", hc.Frame)

		// Orphan new-box must be marked dead while targetNode remains alive under old-box.
		assertTreeSingleParentInvariant(t, pipe.tree)
		if targetNode.flags&flagDead != 0 {
			t.Fatalf("M3 targetNode was falsely killed")
		}
		if targetNode.parentPtr != oldBox {
			t.Fatalf("M3 targetNode.parentPtr = %v, want restored oldBox %v", targetNode.parentPtr, oldBox)
		}
		if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != targetNode.id {
			t.Fatalf("M3 globalKeys[gk] = %d, want %d", gotID, targetNode.id)
		}

		panicSecond.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("M3 recovery VerifyIncremental: %v", err)
		}
		if mounts != 1 || unmounts != 0 {
			t.Fatalf("M3 after recovery: mounts=%d unmounts=%d, want 1/0", mounts, unmounts)
		}
		hc.Close()
		if unmounts != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("M3 after Close: unmounts=%d liveCount=%d, want 1/0", unmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("orphan_type_conflict_restores_live_global_key_entry", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		trigger := NewState(false)

		root := Func(func(cx *Cx) Element {
			if !trigger.Get(cx) {
				return Row(
					Text("left"),
					Text("live-gk").GlobalKey(gk).ID("live-gk"),
				)
			}
			// Different concrete kind (Div vs Text) overwrites t.globalKeys[gk], then panics before attaching.
			return Row(
				Div().GlobalKey(gk),
				Func(func(*Cx) Element { panic("type-conflict-boom") }),
			)
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		liveText := findNodeByID(pipe.tree.rootNode(), "live-gk")
		if liveText == nil {
			t.Fatalf("live-gk missing after frame 1")
		}

		trigger.Set(true)
		expectPanicString(t, "type-conflict-boom", hc.Frame)

		assertTreeSingleParentInvariant(t, pipe.tree)
		if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != liveText.id {
			t.Fatalf("globalKeys[gk] = %d, want restored liveText.id %d", gotID, liveText.id)
		}

		trigger.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("recovery VerifyIncremental after orphan globalKey conflict: %v", err)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})

	t.Run("root_global_key_wrapped_by_orphan_restores_nil_parent", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		initialRoot := Div(Text("root-body")).GlobalKey(gk).ID("gk-root")
		wrappedRoot := Column(
			Div(Text("root-body")).GlobalKey(gk).ID("gk-root"),
			Func(func(*Cx) Element { panic("wrap-root-boom") }),
		)

		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(initialRoot, 200, 100, 1)
		origRoot := tree.rootNode()
		if origRoot == nil || origRoot.cold == nil || origRoot.cold.explicitID != "gk-root" {
			t.Fatalf("gk-root not set as rootNode after frame 1")
		}

		// Force root rebuild with wrappedRoot so orphan Column steals origRoot.parentPtr before panicking.
		tree.rootSub.state = computedDirty
		expectPanicString(t, "wrap-root-boom", func() {
			pipe.runSyncFrame(wrappedRoot, 200, 100, 1)
		})

		assertTreeSingleParentInvariant(t, tree)
		if origRoot.flags&flagDead != 0 || origRoot.parentPtr != nil {
			t.Fatalf("gk-root corrupted: dead=%v parentPtr=%v", origRoot.flags&flagDead != 0, origRoot.parentPtr)
		}
		if gotID := tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != origRoot.id {
			t.Fatalf("globalKeys[gk] = %d, want %d", gotID, origRoot.id)
		}
	})

	t.Run("m2_static_root_container_marks_rootSub_dirty", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)

		frame1 := Row(
			Div().ID("left-box"),
			Text("mid"),
			Div(Text("right-kept"), Div().GlobalKey(gk).ID("static-gk")).ID("right-box"),
		)
		pipe.runSyncFrame(frame1, 200, 100, 1)

		// Frame 2: left-box steals static-gk (in-place Div children updated), mid panics before right-box runs.
		frame2 := Row(
			Div(Div().GlobalKey(gk).ID("static-gk")).ID("left-box"),
			Func(func(*Cx) Element { panic("static-m2-boom") }),
			Div(Text("right-kept")).ID("right-box"),
		)
		tree.rootSub.state = computedDirty
		expectPanicString(t, "static-m2-boom", func() {
			pipe.runSyncFrame(frame2, 200, 100, 1)
		})

		assertTreeSingleParentInvariant(t, tree)
		if tree.rootSub.state != computedDirty {
			t.Fatalf("rootSub.state = %v, want computedDirty after static container M2 strip", tree.rootSub.state)
		}
	})
}

func TestPhase1PanicUnwind_InnerBoundaryAndVerifyOnlyIsolation(t *testing.T) {
	t.Parallel()

	t.Run("inner_boundary_recovers_then_outer_sibling_panics", func(t *testing.T) {
		t.Parallel()
		failInner := NewState(false)
		panicOuter := NewState(false)

		var oldUnmounts, fbMounts, fbUnmounts, onErrCalls int

		root := Row(
			ErrorBoundary(
				func(cx *Cx) Element {
					if failInner.Get(cx) {
						panic(errors.New("inner-boom"))
					}
					return Mount(func(*InitContext) *probeComp {
						return &probeComp{
							name:      "inner-old",
							unmountFn: func() { oldUnmounts++ },
						}
					})
				},
				func(error, func()) Element {
					return Mount(func(*InitContext) *probeComp {
						return &probeComp{
							name:      "inner-fb",
							mountFn:   func(*Cx) { fbMounts++ },
							unmountFn: func() { fbUnmounts++ },
							buildFn:   func(*Cx) Element { return Text("inner-fb").ID("inner-fb") },
						}
					})
				},
			).OnError(func(error) { onErrCalls++ }),
			Func(func(cx *Cx) Element {
				if panicOuter.Get(cx) {
					panic("outer-sibling-boom")
				}
				return Text("outer-ok")
			}),
		)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline

		// Inner ErrorBoundary catches its panic and mounts fallback; outer sibling panics uncaught.
		failInner.Set(true)
		panicOuter.Set(true)
		expectPanicString(t, "outer-sibling-boom", hc.Frame)

		if oldUnmounts != 0 || fbMounts != 0 {
			t.Fatalf("callbacks ran on failed frame: oldUnmounts=%d fbMounts=%d", oldUnmounts, fbMounts)
		}
		if len(pipe.lifecycle.unmountSlots) != 1 || len(pipe.lifecycle.pendingMount) != 1 {
			t.Fatalf("staged queues after unwind: unmount=%d mount=%d, want 1/1",
				len(pipe.lifecycle.unmountSlots), len(pipe.lifecycle.pendingMount))
		}

		panicOuter.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("recovery VerifyIncremental: %v", err)
		}
		if oldUnmounts != 1 || fbMounts != 1 || onErrCalls != 1 {
			t.Fatalf("after recovery: oldUnmounts=%d fbMounts=%d onErrCalls=%d, want 1/1/1",
				oldUnmounts, fbMounts, onErrCalls)
		}
		hc.Close()
		if fbUnmounts != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("after Close: fbUnmounts=%d liveCount=%d, want 1/0", fbUnmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("verify_only_pipeline_never_pollutes_lifecycle_queues", func(t *testing.T) {
		t.Parallel()
		showNew := NewState(false)
		panicB := NewState(false)
		root := Row(
			Func(func(cx *Cx) Element {
				if !showNew.Get(cx) {
					return Mount(func(*InitContext) *probeComp {
						return &probeComp{name: "v-old"}
					}).Key("v-old").ID("v-old")
				}
				return Mount(func(*InitContext) *probeComp {
					return &probeComp{name: "v-new"}
				}).Key("v-new").ID("v-new")
			}),
			Func(func(cx *Cx) Element {
				if panicB.Get(cx) {
					panic("verify-only-boom")
				}
				return Text("ok")
			}),
		)

		refPipe := newVerifyFramePipeline(nil, nil)
		refPipe.runSyncFrame(root, 200, 100, 1)
		oldNode := findNodeByID(refPipe.tree.rootNode(), "v-old")
		if oldNode == nil {
			t.Fatalf("v-old missing after frame 1")
		}

		showNew.Set(true)
		panicB.Set(true)
		// Verify arenas intentionally skip external depSubscribe, so mark rootSub dirty to trigger Phase 1.
		refPipe.tree.rootSub.state = computedDirty
		expectPanicString(t, "verify-only-boom", func() {
			refPipe.runSyncFrame(root, 200, 100, 1)
		})

		if oldNode.flags&flagDead == 0 {
			t.Fatalf("verifyOnly unwind did not mark detached v-old dead")
		}
		if findNodeByID(refPipe.tree.rootNode(), "v-new") == nil {
			t.Fatalf("verifyOnly unwind did not keep reachable v-new live")
		}
		if len(refPipe.lifecycle.pendingMount) != 0 ||
			len(refPipe.lifecycle.unmountSlots) != 0 ||
			len(refPipe.lifecycle.discardSlots) != 0 {
			t.Fatalf("verifyOnly polluted lifecycle queues: mount=%d unmount=%d discard=%d",
				len(refPipe.lifecycle.pendingMount),
				len(refPipe.lifecycle.unmountSlots),
				len(refPipe.lifecycle.discardSlots))
		}
	})

	t.Run("tree_runRoot_without_pipeline_cleans_orphans", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		tree := newTreeStore(NewApp())
		root := Row(
			Div().GlobalKey(gk),
			Func(func(*Cx) Element { panic("bare-tree-boom") }),
		)
		expectPanicString(t, "bare-tree-boom", func() {
			tree.runRoot(root, true)
		})
		if live := countLiveArenaNodes(tree); live != 0 {
			t.Fatalf("bare treeStore left %d live orphan nodes, want 0", live)
		}
		if len(tree.globalKeys) != 0 {
			t.Fatalf("bare treeStore leaked globalKeys: %v", tree.globalKeys)
		}
	})
}
