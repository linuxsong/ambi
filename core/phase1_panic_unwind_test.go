package core

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/scene"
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
	if len(tree.overlayHostIDs) != 0 || tree.editableNodeCount != 0 {
		t.Fatalf("first-frame panic leaked host counters: overlay=%d editable=%d",
			len(tree.overlayHostIDs), tree.editableNodeCount)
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

type unwindSentinelPanic struct {
	tag string
}

// Covers two-pass topology convergence, nested orphan steal + live strip subDirty
// re-propagation, and root GlobalKey restoration followed by verified recovery.
func TestPhase1PanicUnwind_NestedTopologySubDirtyAndRootRecovery(t *testing.T) {
	t.Parallel()

	t.Run("nested_orphan_steal_and_live_strip_repropagates_subdirty", func(t *testing.T) {
		t.Parallel()
		gkOuter := NewGlobalKey()
		gkInner := NewGlobalKey()
		mutate := NewState(false)
		panicSibling := NewState(false)
		var innerInits, innerUnmounts int

		makeInner := func() Element {
			return Mount(func(*InitContext) *probeComp {
				innerInits++
				return &probeComp{
					name:      "nested-inner",
					unmountFn: func() { innerUnmounts++ },
					buildFn:   func(*Cx) Element { return Text("nested-inner").ID("nested-inner") },
				}
			}).GlobalKey(gkInner).ID("nested-inner-comp")
		}

		root := Row(
			Func(func(cx *Cx) Element {
				if !mutate.Get(cx) {
					return Text("live-dest-empty")
				}
				// Live destination steals gkInner directly into an already-attached Func slot.
				return makeInner()
			}),
			Func(func(cx *Cx) Element {
				if !mutate.Get(cx) {
					return Div(
						Div(
							Text("outer-label").ID("outer-label"),
							makeInner(),
						).GlobalKey(gkOuter).ID("outer-box"),
					).ID("old-outer-host")
				}
				// Uncommitted orphan Column steals gkOuter and updates its style/child,
				// then the trailing sibling panics before this Func commits.
				return Column(
					Div(
						Div(
							Text("outer-label-updated").ID("outer-label"),
						).GlobalKey(gkOuter).ID("outer-box").Style(NewStyle().Padding(8).Build()),
					).ID("orphan-stealer"),
					Func(func(cx *Cx) Element {
						if panicSibling.Get(cx) {
							panic("nested-topo-boom")
						}
						return Text("recovered-tail").ID("recovered-tail")
					}),
				)
			}),
		)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               140,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		oldHost := findNodeByID(pipe.tree.rootNode(), "old-outer-host")
		outerBox := findNodeByID(pipe.tree.rootNode(), "outer-box")
		if oldHost == nil || outerBox == nil {
			t.Fatalf("missing old-outer-host or outer-box after frame 1")
		}

		// Frame 2: live Func0 steals gkInner (M2), orphan steals gkOuter (M3), then sibling panics.
		mutate.Set(true)
		panicSibling.Set(true)
		expectPanicString(t, "nested-topo-boom", hc.Frame)

		assertTreeSingleParentInvariant(t, pipe.tree)
		if outerBox.parentPtr != oldHost {
			t.Fatalf("outerBox.parentPtr = %v, want restored oldHost %v", outerBox.parentPtr, oldHost)
		}
		if oldHost.dirty&subDirtyLayout == 0 || pipe.tree.rootNode().dirty&subDirtyLayout == 0 {
			t.Fatalf("subDirtyLayout not re-propagated after restore: oldHost=%v root=%v",
				oldHost.dirty, pipe.tree.rootNode().dirty)
		}
		if outerBox.inhDirtyMask() != inhAll {
			t.Fatalf("outerBox inhDirtyMask = %v, want inhAll", outerBox.inhDirtyMask())
		}

		// Frame 3: recover and confirm Oracle verification and intact component state.
		panicSibling.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after nested topology recovery: %v", err)
		}
		if innerInits != 1 || innerUnmounts != 0 {
			t.Fatalf("inner lifecycle after recovery: inits=%d unmounts=%d, want 1/0", innerInits, innerUnmounts)
		}
		hc.Close()
		if innerUnmounts != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("after Close: innerUnmounts=%d liveCount=%d, want 1/0", innerUnmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("root_global_key_orphan_wrap_recovery_verifies_and_renders", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		frame1 := Div(Text("root-v1").ID("root-txt")).GlobalKey(gk).ID("gk-root")
		frame2Panic := Column(
			Div(Text("root-v2").ID("root-txt")).GlobalKey(gk).ID("gk-root").Style(NewStyle().Padding(4).Build()),
			Func(func(*Cx) Element { panic("root-wrap-verify-boom") }),
		)
		frame3Recover := Column(
			Div(Text("root-v3").ID("root-txt")).GlobalKey(gk).ID("gk-root").Style(NewStyle().Padding(6).Build()),
			Text("sibling-ok").ID("sibling-ok"),
		)

		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)
		pipe.verifyIncremental = true
		pipe.runSyncFrame(frame1, 240, 120, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("frame 1 VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		origRoot := tree.rootNode()
		if origRoot == nil {
			t.Fatalf("origRoot missing after frame 1")
		}

		tree.rootSub.state = computedDirty
		expectPanicString(t, "root-wrap-verify-boom", func() {
			pipe.runSyncFrame(frame2Panic, 240, 120, 1)
		})

		assertTreeSingleParentInvariant(t, tree)
		if origRoot.parentPtr != nil || tree.rootSub.state != computedDirty {
			t.Fatalf("root restore invariant failed: parentPtr=%v rootSub=%v", origRoot.parentPtr, tree.rootSub.state)
		}
		const wantDirty = dirtyStyle | dirtyLayout | dirtyPaint | dirtySemantics | dirtySummary
		if origRoot.dirty&wantDirty != wantDirty {
			t.Fatalf("restored root dirty = %v, missing bits from %v", origRoot.dirty, wantDirty)
		}

		pipe.runSyncFrame(frame3Recover, 240, 120, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("frame 3 recovery VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		if got := findNodeByID(tree.rootNode(), "gk-root"); got != origRoot {
			t.Fatalf("gk-root was not preserved across root wrap recovery: got=%v want=%v", got, origRoot)
		}
		if findNodeByID(tree.rootNode(), "sibling-ok") == nil {
			t.Fatalf("sibling-ok missing after root wrap recovery")
		}
	})

	t.Run("static_parent_container_recovers_after_stale_child_strip", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)
		pipe.verifyIncremental = true

		frame1 := Row(
			Div().ID("left-box"),
			Text("mid"),
			Div(Text("right-kept").ID("right-kept"), Div().GlobalKey(gk).ID("static-gk")).ID("right-box"),
		)
		pipe.runSyncFrame(frame1, 240, 120, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("frame 1 VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		origGKNode := findNodeByID(tree.rootNode(), "static-gk")

		frame2Panic := Row(
			Div(Div().GlobalKey(gk).ID("static-gk")).ID("left-box"),
			Func(func(*Cx) Element { panic("static-strip-boom") }),
			Div(Text("right-kept").ID("right-kept")).ID("right-box"),
		)
		tree.rootSub.state = computedDirty
		expectPanicString(t, "static-strip-boom", func() {
			pipe.runSyncFrame(frame2Panic, 240, 120, 1)
		})
		assertTreeSingleParentInvariant(t, tree)

		frame3Recover := Row(
			Div(Div().GlobalKey(gk).ID("static-gk")).ID("left-box"),
			Text("mid-recovered").ID("mid-recovered"),
			Div(Text("right-kept").ID("right-kept")).ID("right-box"),
		)
		pipe.runSyncFrame(frame3Recover, 240, 120, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("frame 3 recovery VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		if got := findNodeByID(tree.rootNode(), "static-gk"); got != origGKNode {
			t.Fatalf("static-gk node not preserved on recovery: got=%v want=%v", got, origGKNode)
		}
	})
}

// Covers cross-kind live GlobalKey conflict unwind: pre-existing owner keeps
// t.globalKeys and component state when the newcomer conflict is reverted, while
// unresolved conflicts still fail on retry.
func TestPhase1PanicUnwind_CrossKindGlobalKeyConflictPreservesOwner(t *testing.T) {
	t.Parallel()

	gk := NewGlobalKey()
	injectConflict := NewState(false)
	var oldInits, oldMounts, oldUnmounts int

	root := Row(
		Func(func(cx *Cx) Element {
			if !injectConflict.Get(cx) {
				return Text("left-idle")
			}
			// Concrete kind Div conflicts with the pre-existing Component holding gk.
			return Div().GlobalKey(gk).ID("conflict-div")
		}),
		Func(func(*Cx) Element {
			return Mount(func(*InitContext) *probeComp {
				oldInits++
				return &probeComp{
					name:      "preexisting-gk-comp",
					mountFn:   func(*Cx) { oldMounts++ },
					unmountFn: func() { oldUnmounts++ },
					buildFn:   func(*Cx) Element { return Text("preexisting-body").ID("preexisting-body") },
				}
			}).GlobalKey(gk).ID("old-gk-comp")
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
	oldComp := findNodeByID(pipe.tree.rootNode(), "old-gk-comp")
	if oldComp == nil {
		t.Fatalf("old-gk-comp missing after frame 1")
	}

	// Frame 2: Func0 attaches conflict-div with gk and overwrites t.globalKeys,
	// then clean Func1 triggers errDuplicateGlobalKey.
	injectConflict.Set(true)
	expectPanicIs(t, errDuplicateGlobalKey, hc.Frame)

	// Pre-existing owner must reclaim t.globalKeys[gk], and retrying without fixing still fails.
	if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != oldComp.id {
		t.Fatalf("globalKeys[gk] = %d, want pre-existing oldComp.id %d", gotID, oldComp.id)
	}
	expectPanicIs(t, errDuplicateGlobalKey, hc.Frame)
	if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != oldComp.id {
		t.Fatalf("after retry globalKeys[gk] = %d, want oldComp.id %d", gotID, oldComp.id)
	}

	// Frame 3: revert the conflicting newcomer; old component and globalKey remain intact.
	injectConflict.Set(false)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after reverting cross-kind GlobalKey conflict: %v", err)
	}
	if oldInits != 1 || oldMounts != 1 || oldUnmounts != 0 {
		t.Fatalf("old component recreated or unmounted: inits=%d mounts=%d unmounts=%d, want 1/1/0",
			oldInits, oldMounts, oldUnmounts)
	}
	if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != oldComp.id {
		t.Fatalf("after revert globalKeys[gk] = %d, want oldComp.id %d", gotID, oldComp.id)
	}
	hc.Close()
	if oldUnmounts != 1 || pipe.tree.arena.liveCount != 0 {
		t.Fatalf("after Close: oldUnmounts=%d liveCount=%d, want 1/0", oldUnmounts, pipe.tree.arena.liveCount)
	}
}

// Covers unreachable orphan ErrorBoundary panic recovery followed by outer sibling
// panic: zero ghost OnError callbacks leak into pipeline.lifecycle.pendingOnError.
func TestPhase1PanicUnwind_OrphanErrorBoundarySuppressesGhostOnError(t *testing.T) {
	t.Parallel()

	t.Run("first_frame_unattached_boundary", func(t *testing.T) {
		t.Parallel()
		panicOuter := NewState(true)
		var ghostErrs int

		root := Row(
			ErrorBoundary(
				func(*Cx) Element { panic(errors.New("orphan-inner-err")) },
				func(error, func()) Element { return Text("orphan-fb") },
			).OnError(func(error) { ghostErrs++ }),
			Func(func(cx *Cx) Element {
				if panicOuter.Get(cx) {
					panic("first-frame-outer-boom")
				}
				return Text("outer-ok")
			}),
		)

		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)
		pipe.rootEl = root
		pipe.viewWidth = 240
		pipe.viewHeight = 120
		pipe.viewScale = 1
		pipe.verifyIncremental = true

		expectPanicString(t, "first-frame-outer-boom", pipe.runFrame)
		if ghostErrs != 0 || len(pipe.lifecycle.pendingOnError) != 0 {
			t.Fatalf("orphan first-frame boundary leaked OnError: calls=%d queued=%d",
				ghostErrs, len(pipe.lifecycle.pendingOnError))
		}
		if live := countLiveArenaNodes(tree); live != 0 {
			t.Fatalf("orphan first-frame boundary left %d live arena nodes", live)
		}

		// Recovery frame commits the live ErrorBoundary and invokes OnError exactly once.
		panicOuter.Set(false)
		pipe.runFrame()
		if pipe.lastVerifyErr != nil {
			t.Fatalf("recovery VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		if ghostErrs != 1 {
			t.Fatalf("after recovery live boundary OnError calls = %d, want 1", ghostErrs)
		}
	})

	t.Run("update_frame_uncommitted_container_boundary", func(t *testing.T) {
		t.Parallel()
		showOrphan := NewState(false)
		var ghostErrs int

		root := Func(func(cx *Cx) Element {
			if !showOrphan.Get(cx) {
				return Row(Text("base").ID("base"))
			}
			// Row itself is committed on Frame 1, but its new child list is never committed
			// because the second sibling panics before Row.children is updated.
			return Row(
				ErrorBoundary(
					func(*Cx) Element { panic(errors.New("uncommitted-inner-err")) },
					func(error, func()) Element { return Text("uncommitted-fb") },
				).OnError(func(error) { ghostErrs++ }),
				Func(func(*Cx) Element { panic("uncommitted-outer-boom") }),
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

		showOrphan.Set(true)
		expectPanicString(t, "uncommitted-outer-boom", hc.Frame)
		if ghostErrs != 0 || len(pipe.lifecycle.pendingOnError) != 0 {
			t.Fatalf("uncommitted orphan boundary leaked OnError: calls=%d queued=%d",
				ghostErrs, len(pipe.lifecycle.pendingOnError))
		}

		// Revert to base state; ghost OnError must never fire on the recovery frame.
		showOrphan.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("recovery VerifyIncremental: %v", err)
		}
		if ghostErrs != 0 {
			t.Fatalf("ghost OnError fired on recovery frame: %d", ghostErrs)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})
}

// Covers staging Each nextRows per container so sibling panics never tear
// parent.cold.eachMap from parent.children, including inline-cap=4 and cap+1=5 slow path.
func TestPhase1PanicUnwind_EachStagingAndOverflowSlowPath(t *testing.T) {
	t.Parallel()

	t.Run("each_sibling_panic_preserves_each_map_and_row_component_state", func(t *testing.T) {
		t.Parallel()
		listMode := NewState(0) // 0=["a","b"], 1=["b","c"], 2=empty
		panicSibling := NewState(false)
		inits := make(map[string]int)
		unmounts := make(map[string]int)

		root := Func(func(cx *Cx) Element {
			var list []string
			switch listMode.Get(cx) {
			case 0:
				list = []string{"a", "b"}
			case 1:
				list = []string{"b", "c"}
			default:
				list = nil
			}
			return Column(
				Each(list, func(k string) string { return k }, func(_ *Cx, _ int, k string) Element {
					return Mount(func(*InitContext) *probeComp {
						inits[k]++
						return &probeComp{
							name:      "row-" + k,
							unmountFn: func() { unmounts[k]++ },
							buildFn:   func(*Cx) Element { return Text("item-" + k).ID("item-" + k) },
						}
					}).ID("row-comp-" + k)
				}),
				Func(func(cx *Cx) Element {
					if panicSibling.Get(cx) {
						panic("each-sibling-boom")
					}
					return Text("tail-ok")
				}),
			).ID("each-col")
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		col := findNodeByID(pipe.tree.rootNode(), "each-col")
		rowA := findNodeByID(pipe.tree.rootNode(), "row-comp-a")
		rowB := findNodeByID(pipe.tree.rootNode(), "row-comp-b")
		if col == nil || rowA == nil || rowB == nil {
			t.Fatalf("missing each-col or initial rows after frame 1")
		}

		// Frame 2a: replace list with ["b", "c"] then panic on trailing sibling.
		listMode.Set(1)
		panicSibling.Set(true)
		expectPanicString(t, "each-sibling-boom", hc.Frame)

		// eachMap must still map "a" and "b" to the surviving committed row nodes.
		if col.cold == nil || len(col.cold.eachMap) != 1 {
			t.Fatalf("eachMap corrupted after partial-list panic: %v", col.cold)
		}
		for _, es := range col.cold.eachMap {
			if es.rows["a"] != rowA.id || es.rows["b"] != rowB.id || len(es.rows) != 2 {
				t.Fatalf("eachMap rows torn by sibling panic: got=%v want a=%d b=%d", es.rows, rowA.id, rowB.id)
			}
		}

		// Frame 2b: empty list (count==0) then panic on trailing sibling must also keep eachMap intact.
		listMode.Set(2)
		expectPanicString(t, "each-sibling-boom", hc.Frame)
		for _, es := range col.cold.eachMap {
			if es.rows["a"] != rowA.id || es.rows["b"] != rowB.id || len(es.rows) != 2 {
				t.Fatalf("empty Each tore eachMap on sibling panic: got=%v want a=%d b=%d", es.rows, rowA.id, rowB.id)
			}
		}

		// Frame 3: restore ["a", "b"] and recover; both rows keep identity and state without remount.
		listMode.Set(0)
		panicSibling.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Each recovery: %v", err)
		}
		if findNodeByID(pipe.tree.rootNode(), "row-comp-a") != rowA ||
			findNodeByID(pipe.tree.rootNode(), "row-comp-b") != rowB {
			t.Fatalf("Each rows were recreated instead of preserved across sibling panic")
		}
		if inits["a"] != 1 || inits["b"] != 1 || unmounts["a"] != 0 || unmounts["b"] != 0 {
			t.Fatalf("unexpected row lifecycle: inits=%v unmounts=%v", inits, unmounts)
		}
		hc.Close()
		if unmounts["a"] != 1 || unmounts["b"] != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("after Close: unmounts=%v liveCount=%d", unmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("first_each_sibling_panic_does_not_pollute_empty_each_map", func(t *testing.T) {
		t.Parallel()
		addEach := NewState(false)
		root := Func(func(cx *Cx) Element {
			if !addEach.Get(cx) {
				return Column(Text("plain")).ID("plain-col")
			}
			return Column(
				Each([]string{"x"}, func(k string) string { return k }, func(_ *Cx, _ int, k string) Element {
					return Text(k)
				}),
				Func(func(*Cx) Element { panic("first-each-boom") }),
			).ID("plain-col")
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		col := findNodeByID(pipe.tree.rootNode(), "plain-col")

		addEach.Set(true)
		expectPanicString(t, "first-each-boom", hc.Frame)
		if col.cold != nil && len(col.cold.eachMap) != 0 {
			t.Fatalf("uncommitted Each polluted empty eachMap: %v", col.cold.eachMap)
		}
		hc.Close()
	})

	// Boundary test for eachCommitList inline cap (4) and cap+1 (5) spill slow path.
	t.Run("five_each_blocks_inline_cap_and_spill_slow_path", func(t *testing.T) {
		t.Parallel()
		blockCount := NewState(4)
		panicTail := NewState(false)
		var inits int

		makeBlock := func(prefix string) Element {
			return Each([]string{prefix + "1"}, func(k string) string { return k }, func(_ *Cx, _ int, k string) Element {
				return Mount(func(*InitContext) *probeComp {
					inits++
					return &probeComp{name: k, buildFn: func(*Cx) Element { return Text(k).ID("txt-" + k) }}
				}).ID("comp-" + k)
			})
		}

		root := Func(func(cx *Cx) Element {
			n := blockCount.Get(cx)
			children := make([]Element, 0, n+1)
			prefixes := []string{"b0-", "b1-", "b2-", "b3-", "b4-"}
			for i := range n {
				children = append(children, makeBlock(prefixes[i]))
			}
			children = append(children, Func(func(cx *Cx) Element {
				if panicTail.Get(cx) {
					panic("five-each-tail-boom")
				}
				return Text("tail")
			}))
			return Column(children...).ID("multi-each-col")
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               200,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		col := findNodeByID(pipe.tree.rootNode(), "multi-each-col")
		if col == nil || col.cold == nil || len(col.cold.eachMap) != 4 {
			t.Fatalf("cap=4 eachMap len = %d, want 4", len(col.cold.eachMap))
		}

		// Grow to cap+1 (5) while trailing sibling panics: eachMap stays at 4 committed slots.
		blockCount.Set(5)
		panicTail.Set(true)
		expectPanicString(t, "five-each-tail-boom", hc.Frame)
		if len(col.cold.eachMap) != 4 {
			t.Fatalf("cap+1 panic polluted eachMap len = %d, want 4", len(col.cold.eachMap))
		}

		// Recover: commits all 5 blocks through inline[0..3] + extra[0] slow path.
		panicTail.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after cap+1=5 commit: %v", err)
		}
		if len(col.cold.eachMap) != 5 {
			t.Fatalf("cap+1=5 committed eachMap len = %d, want 5", len(col.cold.eachMap))
		}
		if findNodeByID(pipe.tree.rootNode(), "comp-b4-1") == nil {
			t.Fatalf("5th Each block component missing after slow-path commit")
		}
		// Reuse across an additional frame without remounting any of the 5 rows.
		initsAfterCommit := inits
		pipe.tree.rootSub.state = computedDirty
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental on reuse frame: %v", err)
		}
		if inits != initsAfterCommit {
			t.Fatalf("rows remounted on cap+1 reuse frame: before=%d after=%d", initsAfterCommit, inits)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})
}

// Covers pruning dead TextFieldState hosts and dep subscriptions on both pipeline
// unwindPresentFailure and bare treeStore.runRoot panic unwind.
func TestPhase1PanicUnwind_PrunesDeadEditableHostsAndBareTreeBindings(t *testing.T) {
	t.Parallel()

	t.Run("pipeline_unwind_prunes_detached_editable_subscriptions", func(t *testing.T) {
		t.Parallel()
		editState := NewTextFieldState("hello")
		keepEditable := NewState(true)
		panicB := NewState(false)

		root := Row(
			Func(func(cx *Cx) Element {
				if !keepEditable.Get(cx) {
					return Text("replaced-editable").ID("replaced-editable")
				}
				return EditableText(EditableTextSpec{State: editState}).ID("ed-node")
			}),
			Func(func(cx *Cx) Element {
				if panicB.Get(cx) {
					panic("editable-detach-boom")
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

		if _, hosted := pipe.tree.textFieldHosts[editState]; !hosted {
			t.Fatalf("editState not registered in textFieldHosts after frame 1")
		}
		if editState.textDep.src.subs.len() == 0 || editState.selDep.src.subs.len() == 0 {
			t.Fatalf("expected active textDep/selDep subscriptions after frame 1")
		}

		// Frame 2: replace EditableText with Text, then panic on sibling B.
		keepEditable.Set(false)
		panicB.Set(true)
		expectPanicString(t, "editable-detach-boom", hc.Frame)

		// Dead host entry and dep subscriptions must be cleared immediately on unwind.
		if _, hosted := pipe.tree.textFieldHosts[editState]; hosted {
			t.Fatalf("stale editState still present in tree.textFieldHosts after unwind")
		}
		if got := editState.textDep.src.subs.len(); got != 0 {
			t.Fatalf("stale textDep subscribers = %d after unwind, want 0", got)
		}
		if got := editState.selDep.src.subs.len(); got != 0 {
			t.Fatalf("stale selDep subscribers = %d after unwind, want 0", got)
		}

		// Mutating editState after unwind must remain safe and recovery must verify cleanly.
		editState.SetText("mutated-after-detach")
		panicB.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after editable detach recovery: %v", err)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})

	t.Run("bare_tree_runRoot_prunes_dead_refs_editable_and_scroll_controllers", func(t *testing.T) {
		t.Parallel()
		ref := NewRef()
		editState := NewTextFieldState("bare")
		scrollCtrl := NewScrollController()
		keep := NewState(true)
		panicB := NewState(false)

		root := Row(
			Func(func(cx *Cx) Element {
				if !keep.Get(cx) {
					return Text("detached")
				}
				return Column(
					Div().Ref(ref),
					EditableText(EditableTextSpec{State: editState}),
					ScrollView(ScrollViewSpec{Controller: scrollCtrl, Child: Text("s")}),
				)
			}),
			Func(func(cx *Cx) Element {
				if panicB.Get(cx) {
					panic("bare-bindings-boom")
				}
				return Text("ok")
			}),
		)

		tree := newTreeStore(NewApp())
		tree.runRoot(root, true)
		if len(tree.refs) != 1 || len(tree.textFieldHosts) != 1 || len(tree.scrollControllers) != 1 {
			t.Fatalf("initial bare bindings unexpected: refs=%d text=%d scroll=%d",
				len(tree.refs), len(tree.textFieldHosts), len(tree.scrollControllers))
		}

		keep.Set(false)
		panicB.Set(true)
		expectPanicString(t, "bare-bindings-boom", func() {
			tree.runRoot(root, false)
		})

		if len(tree.refs) != 0 || len(tree.textFieldHosts) != 0 || len(tree.scrollControllers) != 0 {
			t.Fatalf("bare runRoot unwind leaked bindings: refs=%d text=%d scroll=%d",
				len(tree.refs), len(tree.textFieldHosts), len(tree.scrollControllers))
		}
		if editState.textDep.src.subs.len() != 0 || editState.selDep.src.subs.len() != 0 {
			t.Fatalf("bare runRoot unwind leaked editState subs: text=%d sel=%d",
				editState.textDep.src.subs.len(), editState.selDep.src.subs.len())
		}
	})
}

// Covers pointer sentinel panic identity, App phase/activeBuildTree restoration,
// Oracle reference-tree isolation, and committed Overlay/VirtualScroll detachment.
func TestPhase1PanicUnwind_SentinelIdentityOracleAndDeferredHosts(t *testing.T) {
	t.Parallel()

	t.Run("sentinel_pointer_panic_identity_and_app_phase_restored", func(t *testing.T) {
		t.Parallel()
		sentinel := &unwindSentinelPanic{tag: "exact-pointer-identity"}
		fail := NewState(false)
		root := Row(
			Func(func(cx *Cx) Element {
				if fail.Get(cx) {
					return Text("updated-left")
				}
				return Text("init-left")
			}),
			Func(func(cx *Cx) Element {
				if fail.Get(cx) {
					panic(sentinel)
				}
				return Text("ok-right")
			}),
		)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 100,
			Root:   root,
		})
		t.Cleanup(hc.Close)

		fail.Set(true)
		got := expectErrorBoundaryPanic(t, hc.Frame)
		if got != sentinel {
			t.Fatalf("panic identity changed: got %#v (%p), want exact sentinel %p", got, got, sentinel)
		}
		if ph := hc.app.effectivePhase(); ph != phaseIdle {
			t.Fatalf("app.effectivePhase() = %v after unwind, want phaseIdle", ph)
		}
		if hc.app.motion.activeBuildTree != nil {
			t.Fatalf("app.motion.activeBuildTree = %v after unwind, want nil", hc.app.motion.activeBuildTree)
		}
	})

	t.Run("oracle_reference_tree_sibling_panic_leaves_main_tree_untouched", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		root := Row(
			Div().GlobalKey(gk).ID("main-gk"),
			Text("main-ok").ID("main-ok"),
		)
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 100,
			Root:   root,
		})
		t.Cleanup(hc.Close)

		mainPipe := hc.win.pipeline
		mainTree := mainPipe.tree
		mainGKBefore := mainTree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]
		mainLiveBefore := countLiveArenaNodes(mainTree)

		refTree := clonePreFrameTree(mainTree)
		refPipe := newVerifyFramePipeline(refTree, nil)
		refBaseCx := refTree.baseCx()
		refRoot := Row(
			ErrorBoundary(
				func(*Cx) Element { panic(errors.New("oracle-eb-err")) },
				func(error, func()) Element { return Text("oracle-fb") },
			).OnError(func(error) {
				t.Errorf("verifyOnly oracle reference tree must never invoke OnError")
			}),
			Func(func(*Cx) Element { panic("oracle-ref-sibling-boom") }),
		)

		expectPanicString(t, "oracle-ref-sibling-boom", func() {
			refTree.runRootPhase1WithOracle(refRoot, refBaseCx, true, refPipe.enqueueBoundaryError, nil, false)
		})

		if mainTree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}] != mainGKBefore {
			t.Fatalf("mainTree.globalKeys mutated by reference-tree panic unwind")
		}
		if countLiveArenaNodes(mainTree) != mainLiveBefore {
			t.Fatalf("mainTree live node count changed: got=%d want=%d", countLiveArenaNodes(mainTree), mainLiveBefore)
		}
		if len(mainPipe.lifecycle.pendingMount) != 0 ||
			len(mainPipe.lifecycle.unmountSlots) != 0 ||
			len(mainPipe.lifecycle.discardSlots) != 0 ||
			len(mainPipe.lifecycle.pendingOnError) != 0 {
			t.Fatalf("mainPipe.lifecycle polluted by reference-tree unwind: %+v", mainPipe.lifecycle)
		}
		if len(refPipe.lifecycle.pendingOnError) != 0 {
			t.Fatalf("refPipe.lifecycle.pendingOnError = %d, want 0", len(refPipe.lifecycle.pendingOnError))
		}
	})

	t.Run("committed_overlay_and_virtual_scroll_detach_recover_and_verify", func(t *testing.T) {
		t.Parallel()
		keepHosts := NewState(true)
		panicB := NewState(false)
		var ovUnmounts, vsRowUnmounts int

		root := Row(
			Func(func(cx *Cx) Element {
				if !keepHosts.Get(cx) {
					return Text("hosts-removed").ID("hosts-removed")
				}
				return Column(
					Overlay(OverlaySpec{
						Content: func(*Cx) Element {
							return Mount(func(*InitContext) *probeComp {
								return &probeComp{
									name:      "ov-child",
									unmountFn: func() { ovUnmounts++ },
									buildFn:   func(*Cx) Element { return Text("ov-body").ID("ov-body") },
								}
							})
						},
					}),
					VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  2,
						ItemExtent: 24,
						BuildItem: func(_ *VirtualScrollContext, idx int) Element {
							return Mount(func(*InitContext) *probeComp {
								return &probeComp{
									name:      "vs-row",
									unmountFn: func() { vsRowUnmounts++ },
									buildFn:   func(*Cx) Element { return Text("vs-row") },
								}
							})
						},
					}).Style(NewStyle().Width(120).Height(60).Build()),
				)
			}),
			Func(func(cx *Cx) Element {
				if panicB.Get(cx) {
					panic("deferred-host-detach-boom")
				}
				return Text("ok-b")
			}),
		)

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               140,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline

		if len(pipe.tree.overlayHostIDs) != 1 || len(pipe.tree.overlays) != 1 || len(pipe.tree.virtualScrollIDs) != 1 {
			t.Fatalf("frame 1 hosts unexpected: ovCount=%d overlays=%d vsCount=%d",
				len(pipe.tree.overlayHostIDs), len(pipe.tree.overlays), len(pipe.tree.virtualScrollIDs))
		}

		// Frame 2: detach both committed Overlay and VirtualScroll, then panic on sibling B.
		keepHosts.Set(false)
		panicB.Set(true)
		expectPanicString(t, "deferred-host-detach-boom", hc.Frame)

		if ovUnmounts != 0 || vsRowUnmounts != 0 {
			t.Fatalf("deferred host unmount callbacks ran during unwind: ov=%d vs=%d", ovUnmounts, vsRowUnmounts)
		}
		if len(pipe.tree.overlayHostIDs) != 0 || len(pipe.tree.overlays) != 0 || len(pipe.tree.virtualScrollIDs) != 0 {
			t.Fatalf("deferred host counters leaked on unwind: ovCount=%d overlays=%d vsCount=%d",
				len(pipe.tree.overlayHostIDs), len(pipe.tree.overlays), len(pipe.tree.virtualScrollIDs))
		}

		// Frame 3: recover; all detached overlay/virtual-scroll components unmount once and Oracle passes.
		panicB.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after Overlay/VirtualScroll detach recovery: %v", err)
		}
		if ovUnmounts != 1 || vsRowUnmounts < 1 {
			t.Fatalf("after recovery unmounts: ov=%d vsRows=%d, want ov=1 and vsRows>=1", ovUnmounts, vsRowUnmounts)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})
}

type conflictCompAlpha struct {
	unmountFn func()
}

func (c *conflictCompAlpha) Build(*Cx) Element {
	return Text("alpha-body").ID("alpha-body")
}

func (c *conflictCompAlpha) OnUnmount() {
	if c.unmountFn != nil {
		c.unmountFn()
	}
}

type conflictCompBeta struct {
	unmountFn func()
}

func (c *conflictCompBeta) Build(*Cx) Element {
	return Text("beta-body").ID("beta-body")
}

func (c *conflictCompBeta) OnUnmount() {
	if c.unmountFn != nil {
		c.unmountFn()
	}
}

// Covers dirtying the declaring parent owner (node.parentPtr) for conflicting
// concrete Component nodes sharing a GlobalKey so removing the original owner
// on recovery re-registers the surviving component in both headless Oracle and
// bare treeStore paths.
func TestPhase1PanicUnwind_CrossComponentGlobalKeyConflictRebuildsDeclaringParent(t *testing.T) {
	t.Parallel()

	t.Run("headless_verified_recovery", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		mountAlpha := NewState(false)
		keepBeta := NewState(true)
		panicMid := NewState(false)
		var alphaUnmounts, betaUnmounts int

		root := Row(
			Func(func(cx *Cx) Element {
				if !mountAlpha.Get(cx) {
					return Text("slot-0-empty")
				}
				return Mount(func(*InitContext) *conflictCompAlpha {
					return &conflictCompAlpha{unmountFn: func() { alphaUnmounts++ }}
				}).GlobalKey(gk).ID("comp-alpha")
			}),
			Func(func(cx *Cx) Element {
				if panicMid.Get(cx) {
					panic("cross-comp-mid-boom")
				}
				return Text("mid-ok")
			}),
			Func(func(cx *Cx) Element {
				if !keepBeta.Get(cx) {
					return Text("beta-removed")
				}
				return Mount(func(*InitContext) *conflictCompBeta {
					return &conflictCompBeta{unmountFn: func() { betaUnmounts++ }}
				}).GlobalKey(gk).ID("comp-beta")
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
		compBeta := findNodeByID(pipe.tree.rootNode(), "comp-beta")
		if compBeta == nil {
			t.Fatalf("comp-beta missing after frame 1")
		}

		// Frame 2: Func0 attaches conflictCompAlpha with gk, then mid sibling panics
		// before Func2 runs; both concrete components coexist with the same GlobalKey.
		mountAlpha.Set(true)
		panicMid.Set(true)
		expectPanicString(t, "cross-comp-mid-boom", hc.Frame)

		compAlpha := findNodeByID(pipe.tree.rootNode(), "comp-alpha")
		if compAlpha == nil {
			t.Fatalf("comp-alpha missing after frame 2 unwind")
		}
		if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != compBeta.id {
			t.Fatalf("globalKeys[gk] after unwind = %d, want pre-existing compBeta.id %d", gotID, compBeta.id)
		}

		// Frame 3: Panicker recovers and Func2 legally removes compBeta while Func0's
		// own State did not change; Func0 must still rebuild to re-register compAlpha.
		panicMid.Set(false)
		keepBeta.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after cross-component GlobalKey recovery: %v", err)
		}
		recoveredAlpha := findNodeByID(pipe.tree.rootNode(), "comp-alpha")
		if recoveredAlpha == nil {
			t.Fatalf("comp-alpha missing after recovery")
		}
		if gotID := pipe.tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != recoveredAlpha.id {
			t.Fatalf("globalKeys[gk] after recovery = %d, want recoveredAlpha.id %d", gotID, recoveredAlpha.id)
		}
		if betaUnmounts != 1 || alphaUnmounts != 0 {
			t.Fatalf("after recovery unmounts: alpha=%d beta=%d, want 0/1", alphaUnmounts, betaUnmounts)
		}
		hc.Close()
		if alphaUnmounts != 1 || pipe.tree.arena.liveCount != 0 {
			t.Fatalf("after Close: alphaUnmounts=%d liveCount=%d, want 1/0", alphaUnmounts, pipe.tree.arena.liveCount)
		}
	})

	t.Run("bare_tree_runRoot_recovery", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		mountAlpha := NewState(false)
		keepBeta := NewState(true)
		panicMid := NewState(false)

		root := Row(
			Func(func(cx *Cx) Element {
				if !mountAlpha.Get(cx) {
					return Text("slot-0-empty")
				}
				return Mount(func(*InitContext) *conflictCompAlpha {
					return &conflictCompAlpha{}
				}).GlobalKey(gk).ID("comp-alpha")
			}),
			Func(func(cx *Cx) Element {
				if panicMid.Get(cx) {
					panic("bare-cross-comp-mid-boom")
				}
				return Text("mid-ok")
			}),
			Func(func(cx *Cx) Element {
				if !keepBeta.Get(cx) {
					return Text("beta-removed")
				}
				return Mount(func(*InitContext) *conflictCompBeta {
					return &conflictCompBeta{}
				}).GlobalKey(gk).ID("comp-beta")
			}),
		)

		tree := newTreeStore(NewApp())
		tree.runRoot(root, false)
		compBeta := findNodeByID(tree.rootNode(), "comp-beta")
		if compBeta == nil {
			t.Fatalf("comp-beta missing after frame 1")
		}

		mountAlpha.Set(true)
		panicMid.Set(true)
		expectPanicString(t, "bare-cross-comp-mid-boom", func() {
			tree.runRoot(root, false)
		})
		compAlpha := findNodeByID(tree.rootNode(), "comp-alpha")
		if compAlpha == nil {
			t.Fatalf("comp-alpha missing after frame 2 unwind")
		}

		panicMid.Set(false)
		keepBeta.Set(false)
		tree.runRoot(root, false)
		recoveredAlpha := findNodeByID(tree.rootNode(), "comp-alpha")
		if recoveredAlpha == nil {
			t.Fatalf("comp-alpha missing after bare tree recovery")
		}
		if gotID := tree.globalKeys[scopedGlobalKey{hostID: 0, key: gk}]; gotID != recoveredAlpha.id {
			t.Fatalf("bare tree globalKeys[gk] after recovery = %d, want recoveredAlpha.id %d", gotID, recoveredAlpha.id)
		}
	})
}

// Covers truncating st.pendingBoundaryErrors when an outer ErrorBoundary rolls
// back an inner boundary during normal frame completion.
func TestPhase1PanicUnwind_OuterBoundaryRollbackTruncatesInnerOnError(t *testing.T) {
	t.Parallel()

	t.Run("body_sibling_failure_truncates_inner_boundary_error", func(t *testing.T) {
		t.Parallel()
		var onInner, onOuter int

		root := ErrorBoundary(
			func(*Cx) Element {
				return Row(
					ErrorBoundary(
						func(*Cx) Element { panic(errors.New("inner-captured-err")) },
						func(error, func()) Element { return Text("inner-fb") },
					).OnError(func(error) { onInner++ }),
					Func(func(*Cx) Element { panic(errors.New("outer-sibling-err")) }),
				)
			},
			func(error, func()) Element { return Text("outer-fb").ID("outer-fb") },
		).OnError(func(error) { onOuter++ })

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		t.Cleanup(hc.Close)

		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after outer rollback: %v", err)
		}
		if onInner != 0 || onOuter != 1 {
			t.Fatalf("OnError counts: inner=%d outer=%d, want 0/1", onInner, onOuter)
		}
		if _, err := hc.Inspect("outer-fb"); err != nil {
			t.Fatalf("expected outer-fb rendered: %v", err)
		}
	})

	t.Run("fallback_failure_truncates_nested_boundary_error", func(t *testing.T) {
		t.Parallel()
		var onDeep, onMid, onOuter int

		root := ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { panic(errors.New("mid-body-err")) },
					func(error, func()) Element {
						return Row(
							ErrorBoundary(
								func(*Cx) Element { panic(errors.New("deep-fb-err")) },
								func(error, func()) Element { return Text("deep-fb") },
							).OnError(func(error) { onDeep++ }),
							Func(func(*Cx) Element { panic(errors.New("mid-fb-boom")) }),
						)
					},
				).OnError(func(error) { onMid++ })
			},
			func(error, func()) Element { return Text("outer-fb-2").ID("outer-fb-2") },
		).OnError(func(error) { onOuter++ })

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                240,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		t.Cleanup(hc.Close)

		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after nested fallback rollback: %v", err)
		}
		if onDeep != 0 || onMid != 0 || onOuter != 1 {
			t.Fatalf("OnError counts: deep=%d mid=%d outer=%d, want 0/0/1", onDeep, onMid, onOuter)
		}
	})
}

// Covers preserving the real ErrorBoundary nodeID across VirtualScroll Step 1 -> Step 2
// so an outer boundary recovering in Step 2 suppresses the dead inner boundary's OnError.
func TestPhase1PanicUnwind_VirtualScrollStep2OuterBoundarySuppressesDeadInnerOnError(t *testing.T) {
	t.Parallel()

	var onInner, onOuter int

	root := VirtualScroll(VirtualScrollSpec{
		Axis:       ScrollAxisVertical,
		ItemCount:  1,
		ItemExtent: 40,
		BuildItem: func(_ *VirtualScrollContext, _ int) Element {
			return ErrorBoundary(
				func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element { panic(errors.New("vs-step1-inner-err")) },
						func(error, func()) Element {
							// Trigger a Step 2 style panic on the inner fallback so the outer
							// boundary recovers and unmounts the inner boundary before drain.
							return Div().Style(NewStyle().Width(80).Height(24).Build()).Paint(PaintBindings{
								Background: NewComputed(func(ReadContext) Color {
									panic(errors.New("vs-step2-style-err"))
								}),
							})
						},
					).OnError(func(error) { onInner++ })
				},
				func(error, func()) Element {
					return Text("vs-outer-fb").ID("vs-outer-fb")
				},
			).OnError(func(error) { onOuter++ })
		},
	}).Style(NewStyle().Width(200).Height(80).Build())

	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                220,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root:                 root,
	})
	t.Cleanup(hc.Close)

	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental after VirtualScroll Step 2 outer recovery: %v", err)
	}
	if onInner != 0 || onOuter != 1 {
		t.Fatalf("VirtualScroll nested OnError counts: inner=%d outer=%d, want 0/1", onInner, onOuter)
	}
	if _, err := hc.Inspect("vs-outer-fb"); err != nil {
		t.Fatalf("expected vs-outer-fb rendered: %v", err)
	}
}

// Covers preserving committed TextFieldState hosts and subscriptions when a live
// EditableText swaps S1 -> S2 and a pre-PONR Paint fallback failure or
// VirtualScroll uncatchable panic unwinds the frame.
func TestPhase1PanicUnwind_LiveEditableSwapPreservedAcrossPrePONRFaults(t *testing.T) {
	t.Parallel()

	t.Run("paint_fallback_failure_preserves_committed_editable_state", func(t *testing.T) {
		t.Parallel()
		s1 := NewTextFieldState("first")
		s2 := NewTextFieldState("second")
		swapped := NewState(false)
		resetEpoch := NewState(0)

		root := Row(
			Func(func(cx *Cx) Element {
				st := s1
				if swapped.Get(cx) {
					st = s2
				}
				return EditableText(EditableTextSpec{State: st}).ID("swap-ed")
			}),
			Func(func(cx *Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("paint-fault-body")
					},
					func(error, func()) Element {
						return Text("paint-fault-fb").ID("paint-fault-fb")
					},
				).ResetKey(resetEpoch.Get(cx))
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
		edNode := findNodeByID(pipe.tree.rootNode(), "swap-ed")
		if edNode == nil || edNode.cold == nil || edNode.cold.editable == nil {
			t.Fatalf("swap-ed missing after frame 1")
		}
		origEntry := pipe.tree.textFieldHosts[s1]
		if origEntry.nodeID != edNode.id || edNode.cold.editable.committedState != s1 {
			t.Fatalf("frame 1 editable host mismatch: entry=%+v committed=%p", origEntry, edNode.cold.editable.committedState)
		}

		// Frame 2: swap live EditableText to s2 in Phase 1, then fail both body and fallback
		// during Paint so runFallbackInPaintTx defer runs before PONR.
		pipe.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && (n.cold.explicitID == "paint-fault-body" || n.cold.explicitID == "paint-fault-fb") {
				panic("paint-fallback-boom")
			}
		}
		swapped.Set(true)
		_ = expectErrorBoundaryPanic(t, hc.Frame)

		// Pre-PONR unwind must preserve committed s1 mapping, committedState, and subscriptions.
		if got := pipe.tree.textFieldHosts[s1]; got != origEntry {
			t.Fatalf("paint fallback unwind mutated textFieldHosts[s1]: got=%+v want=%+v", got, origEntry)
		}
		if edNode.cold.editable.committedState != s1 {
			t.Fatalf("paint fallback unwind cleared committedState: got=%p want=%p", edNode.cold.editable.committedState, s1)
		}
		if s1.textDep.src.subs.len() != 1 || s1.selDep.src.subs.len() != 1 {
			t.Fatalf("s1 subscriptions lost on paint fallback unwind: text=%d sel=%d",
				s1.textDep.src.subs.len(), s1.selDep.src.subs.len())
		}
		if s2.textDep.src.subs.len() != 0 || s2.selDep.src.subs.len() != 0 {
			t.Fatalf("s2 subscribed prematurely before PONR: text=%d sel=%d",
				s2.textDep.src.subs.len(), s2.selDep.src.subs.len())
		}

		// Frame 3: clear fault hook and reset boundary so recovery commits cleanly to s2.
		pipe.tree.beforePaintNode = nil
		resetEpoch.Set(1)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after paint fallback recovery: %v", err)
		}
		if _, hasS1 := pipe.tree.textFieldHosts[s1]; hasS1 {
			t.Fatalf("s1 still present in textFieldHosts after recovery")
		}
		if pipe.tree.textFieldHosts[s2].nodeID != edNode.id || edNode.cold.editable.committedState != s2 {
			t.Fatalf("recovery did not commit s2 host: entry=%+v committed=%p",
				pipe.tree.textFieldHosts[s2], edNode.cold.editable.committedState)
		}
		if s1.textDep.src.subs.len() != 0 || s1.selDep.src.subs.len() != 0 ||
			s2.textDep.src.subs.len() != 1 || s2.selDep.src.subs.len() != 1 {
			t.Fatalf("unexpected subscriptions after recovery: s1=(%d,%d) s2=(%d,%d)",
				s1.textDep.src.subs.len(), s1.selDep.src.subs.len(),
				s2.textDep.src.subs.len(), s2.selDep.src.subs.len())
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})

	t.Run("virtual_scroll_uncatchable_panic_preserves_committed_editable_state", func(t *testing.T) {
		t.Parallel()
		s1 := NewTextFieldState("vs-first")
		s2 := NewTextFieldState("vs-second")
		swapped := NewState(false)
		vsVersion := NewState(uint64(1))
		tripUncatchable := false

		root := Row(
			Func(func(cx *Cx) Element {
				st := s1
				if swapped.Get(cx) {
					st = s2
				}
				return EditableText(EditableTextSpec{State: st}).ID("vs-swap-ed")
			}),
			Func(func(cx *Cx) Element {
				ver := vsVersion.Get(cx)
				return VirtualScroll(VirtualScrollSpec{
					Axis:        ScrollAxisVertical,
					ItemCount:   1,
					ItemExtent:  24,
					DataVersion: ver,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						if tripUncatchable {
							// Writing an app-bound State during Build triggers an uncatchable lifecyclePhaseError.
							vsVersion.Set(99)
						}
						return Text("vs-item")
					},
				}).Style(NewStyle().Width(100).Height(60).Build())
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
		edNode := findNodeByID(pipe.tree.rootNode(), "vs-swap-ed")
		if edNode == nil || edNode.cold == nil || edNode.cold.editable == nil {
			t.Fatalf("vs-swap-ed missing after frame 1")
		}
		origEntry := pipe.tree.textFieldHosts[s1]
		if origEntry.nodeID != edNode.id || edNode.cold.editable.committedState != s1 {
			t.Fatalf("frame 1 editable host mismatch: entry=%+v committed=%p", origEntry, edNode.cold.editable.committedState)
		}

		// Frame 2: swap live EditableText to s2 in Phase 1, then trigger an uncatchable
		// panic inside VirtualScroll Step 1 (hits finalizeContainerEscapeRecovery uncatchable path).
		tripUncatchable = true
		swapped.Set(true)
		vsVersion.Set(2)
		caught := expectErrorBoundaryPanic(t, hc.Frame)
		if !isUncatchablePanic(caught) {
			t.Fatalf("expected uncatchable panic, got %T (%v)", caught, caught)
		}

		if got := pipe.tree.textFieldHosts[s1]; got != origEntry {
			t.Fatalf("virtual scroll uncatchable unwind mutated textFieldHosts[s1]: got=%+v want=%+v", got, origEntry)
		}
		if edNode.cold.editable.committedState != s1 {
			t.Fatalf("virtual scroll uncatchable unwind cleared committedState: got=%p want=%p",
				edNode.cold.editable.committedState, s1)
		}
		if s1.textDep.src.subs.len() != 1 || s1.selDep.src.subs.len() != 1 {
			t.Fatalf("s1 subscriptions lost on virtual scroll unwind: text=%d sel=%d",
				s1.textDep.src.subs.len(), s1.selDep.src.subs.len())
		}
		if s2.textDep.src.subs.len() != 0 || s2.selDep.src.subs.len() != 0 {
			t.Fatalf("s2 subscribed prematurely before PONR: text=%d sel=%d",
				s2.textDep.src.subs.len(), s2.selDep.src.subs.len())
		}

		// Frame 3: disarm fault and recover cleanly to s2.
		tripUncatchable = false
		vsVersion.Set(3)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after virtual scroll uncatchable recovery: %v", err)
		}
		if _, hasS1 := pipe.tree.textFieldHosts[s1]; hasS1 {
			t.Fatalf("s1 still present in textFieldHosts after recovery")
		}
		if pipe.tree.textFieldHosts[s2].nodeID != edNode.id || edNode.cold.editable.committedState != s2 {
			t.Fatalf("recovery did not commit s2 host: entry=%+v committed=%p",
				pipe.tree.textFieldHosts[s2], edNode.cold.editable.committedState)
		}
		if s1.textDep.src.subs.len() != 0 || s1.selDep.src.subs.len() != 0 ||
			s2.textDep.src.subs.len() != 1 || s2.selDep.src.subs.len() != 1 {
			t.Fatalf("unexpected subscriptions after recovery: s1=(%d,%d) s2=(%d,%d)",
				s1.textDep.src.subs.len(), s1.selDep.src.subs.len(),
				s2.textDep.src.subs.len(), s2.selDep.src.subs.len())
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})
}

// Covers invalidating same-layer buildSub/dirtyReconcile, scope-reading Effects,
// and deferred reconcile hosts (Overlay/VirtualScroll) when a GlobalKey node or
// root has its parentPtr restored after a failed cross-scope migration.
func TestPhase1PanicUnwind_RestoredMigrationInvalidatesSubtreeScopesAndDeferredHosts(t *testing.T) {
	t.Parallel()

	t.Run("top_level_component_restored_across_env_and_theme", func(t *testing.T) {
		t.Parallel()
		envKey := NewEnvironmentKey("default")
		gk := NewGlobalKey()
		attemptMove := NewState(false)
		envA := NewState("env-A-1")
		themeA := NewState(LightTheme())
		darkTh := DarkTheme()

		var lastBuildEnv string
		var lastBuildThemeDark bool
		var lastEffectEnv string
		var effectRuns int

		makeMigratingComp := func() Element {
			return Mount(func(ic *InitContext) *probeComp {
				Effect(ic, func(ecx *Cx) func() {
					effectRuns++
					lastEffectEnv = ReadEnvironment(ecx, envKey)
					return nil
				})
				return &probeComp{
					name: "env-comp",
					buildFn: func(bcx *Cx) Element {
						v := ReadEnvironment(bcx, envKey)
						th := bcx.Theme()
						lastBuildEnv = v
						lastBuildThemeDark = th != nil && th.Background == darkTh.Background
						label := v + "|light"
						if lastBuildThemeDark {
							label = v + "|dark"
						}
						return Text(label).ID("env-comp-label")
					},
				}
			}).GlobalKey(gk).ID("env-comp")
		}

		root := Func(func(cx *Cx) Element {
			if !attemptMove.Get(cx) {
				return Row(
					Text("left-idle"),
					WithTheme(themeA.Get(cx), WithEnvironment(envKey, envA.Get(cx), Div(makeMigratingComp()).ID("box-a"))),
				)
			}
			// Uncommitted orphan Div under a different Environment and Theme steals gk,
			// completes Build + commitRecord against envB/darkTh, then sibling panics.
			return Row(
				WithTheme(darkTh, WithEnvironment(envKey, "env-B-orphan", Div(makeMigratingComp()).ID("box-b"))),
				Func(func(*Cx) Element { panic("env-move-boom") }),
			)
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		compNode := findNodeByID(pipe.tree.rootNode(), "env-comp")
		if compNode == nil || compNode.cold == nil || compNode.cold.buildSub == nil {
			t.Fatalf("env-comp missing after frame 1")
		}
		if lastBuildEnv != "env-A-1" || lastBuildThemeDark || lastEffectEnv != "env-A-1" {
			t.Fatalf("frame 1 scope mismatch: buildEnv=%q dark=%v effectEnv=%q",
				lastBuildEnv, lastBuildThemeDark, lastEffectEnv)
		}

		// Frame 2: migrate comp into uncommitted BoxB (env-B-orphan / darkTh), then panic.
		attemptMove.Set(true)
		expectPanicString(t, "env-move-boom", hc.Frame)

		// During failed frame Build saw env-B-orphan, but unwind must restore parentPtr to
		// BoxA and mark buildSub/dirtyReconcile dirty so recovery frame re-reads BoxA.
		if lastBuildEnv != "env-B-orphan" || !lastBuildThemeDark {
			t.Fatalf("expected failed frame to have built under BoxB scope, got env=%q dark=%v",
				lastBuildEnv, lastBuildThemeDark)
		}
		if compNode.dirty&dirtyReconcile == 0 || compNode.cold.buildSub.state != computedDirty {
			t.Fatalf("restored component not invalidated: dirty=%v subState=%v",
				compNode.dirty, compNode.cold.buildSub.state)
		}

		// Frame 3: recover under BoxA; component and scope Effect must re-read env-A-1 / light.
		attemptMove.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after restored env/theme recovery: %v", err)
		}
		if lastBuildEnv != "env-A-1" || lastBuildThemeDark || lastEffectEnv != "env-A-1" {
			t.Fatalf("recovery stayed on stale BoxB scope: buildEnv=%q dark=%v effectEnv=%q",
				lastBuildEnv, lastBuildThemeDark, lastEffectEnv)
		}

		// Frame 4: mutate BoxA's Environment and Theme; component must react (not stuck on dead BoxB deps).
		effectRunsBefore := effectRuns
		envA.Set("env-A-2")
		themeA.Set(darkTh)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after subsequent BoxA scope mutation: %v", err)
		}
		if lastBuildEnv != "env-A-2" || !lastBuildThemeDark || lastEffectEnv != "env-A-2" || effectRuns <= effectRunsBefore {
			t.Fatalf("BoxA scope mutation not observed: buildEnv=%q dark=%v effectEnv=%q effectRuns=%d->%d",
				lastBuildEnv, lastBuildThemeDark, lastEffectEnv, effectRunsBefore, effectRuns)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})

	t.Run("deep_descendant_component_and_func_in_restored_container", func(t *testing.T) {
		t.Parallel()
		envKey := NewEnvironmentKey("default")
		gk := NewGlobalKey()
		attemptMove := NewState(false)
		envA := NewState("deep-A-1")

		var deepCompEnv, deepFuncEnv string

		makeContainer := func() Element {
			return Div(
				Div(
					Func(func(fcx *Cx) Element {
						deepFuncEnv = ReadEnvironment(fcx, envKey)
						return Mount(func(*InitContext) *probeComp {
							return &probeComp{
								name: "deep-comp",
								buildFn: func(bcx *Cx) Element {
									deepCompEnv = ReadEnvironment(bcx, envKey)
									return Text(deepFuncEnv + "/" + deepCompEnv).ID("deep-text")
								},
							}
						}).ID("deep-comp")
					}),
				),
			).GlobalKey(gk).ID("migrated-container")
		}

		root := Func(func(cx *Cx) Element {
			if !attemptMove.Get(cx) {
				return Row(
					Text("left"),
					WithEnvironment(envKey, envA.Get(cx), Div(makeContainer()).ID("box-a")),
				)
			}
			return Row(
				WithEnvironment(envKey, "deep-B-orphan", Div(makeContainer()).ID("box-b")),
				Func(func(*Cx) Element { panic("deep-move-boom") }),
			)
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline

		attemptMove.Set(true)
		expectPanicString(t, "deep-move-boom", hc.Frame)
		if deepCompEnv != "deep-B-orphan" || deepFuncEnv != "deep-B-orphan" {
			t.Fatalf("expected failed frame deep build under BoxB, got func=%q comp=%q", deepFuncEnv, deepCompEnv)
		}

		// Recover back to BoxA: both deep Func and deep Component must re-read deep-A-1.
		attemptMove.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after deep restored container recovery: %v", err)
		}
		if deepCompEnv != "deep-A-1" || deepFuncEnv != "deep-A-1" {
			t.Fatalf("deep descendants stayed on stale BoxB env: func=%q comp=%q", deepFuncEnv, deepCompEnv)
		}

		// Mutate BoxA env again to verify deep subscriptions point to BoxA.
		envA.Set("deep-A-2")
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after BoxA env update: %v", err)
		}
		if deepCompEnv != "deep-A-2" || deepFuncEnv != "deep-A-2" {
			t.Fatalf("deep descendants missed BoxA env update: func=%q comp=%q", deepFuncEnv, deepCompEnv)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})

	t.Run("root_global_key_restored_across_env_wrapper", func(t *testing.T) {
		t.Parallel()
		envKey := NewEnvironmentKey("root-default")
		gk := NewGlobalKey()
		var seenEnv string

		makeRootComp := func() Element {
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					name: "gk-root-comp",
					buildFn: func(bcx *Cx) Element {
						seenEnv = ReadEnvironment(bcx, envKey)
						return Text(seenEnv).ID("gk-root-text")
					},
				}
			}).GlobalKey(gk).ID("gk-root-comp")
		}

		frame1Root := makeRootComp()
		frame2WrappedPanic := WithEnvironment(envKey, "wrapped-orphan-env", Column(
			makeRootComp(),
			Func(func(*Cx) Element { panic("root-env-wrap-boom") }),
		))

		tree := newTreeStore(NewApp())
		pipe := newFramePipeline(tree, nil)
		pipe.verifyIncremental = true
		pipe.runSyncFrame(frame1Root, 240, 120, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("frame 1 VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		origRoot := tree.rootNode()
		if seenEnv != "root-default" {
			t.Fatalf("frame 1 seenEnv = %q, want root-default", seenEnv)
		}

		// Frame 2: wrap root in uncommitted WithEnvironment Column, then panic.
		tree.rootSub.state = computedDirty
		expectPanicString(t, "root-env-wrap-boom", func() {
			pipe.runSyncFrame(frame2WrappedPanic, 240, 120, 1)
		})
		if seenEnv != "wrapped-orphan-env" {
			t.Fatalf("expected failed frame to build under wrapped env, got %q", seenEnv)
		}
		if origRoot.parentPtr != nil || origRoot.dirty&dirtyReconcile == 0 || origRoot.cold.buildSub.state != computedDirty {
			t.Fatalf("restored root not properly invalidated: parent=%v dirty=%v sub=%v",
				origRoot.parentPtr, origRoot.dirty, origRoot.cold.buildSub.state)
		}

		// Frame 3: recover with original root; must re-read root-default and pass Oracle.
		pipe.runSyncFrame(frame1Root, 240, 120, 1)
		if pipe.lastVerifyErr != nil {
			t.Fatalf("frame 3 recovery VerifyIncremental: %v", pipe.lastVerifyErr)
		}
		if seenEnv != "root-default" {
			t.Fatalf("restored root kept stale wrapped env %q, want root-default", seenEnv)
		}
	})

	t.Run("restored_subtree_marks_nested_overlay_and_virtual_scroll_and_stops", func(t *testing.T) {
		t.Parallel()
		envKey := NewEnvironmentKey("default")
		gk := NewGlobalKey()
		attemptMove := NewState(false)
		var lastOvEnv, lastVsEnv string

		makeDeferredContainer := func() Element {
			return Column(
				WithID("nested-ov", Overlay(OverlaySpec{
					Content: func(ocx *Cx) Element {
						return Mount(func(*InitContext) *probeComp {
							return &probeComp{
								name: "ov-inner",
								buildFn: func(bcx *Cx) Element {
									lastOvEnv = ReadEnvironment(bcx, envKey)
									return Text("ov:" + lastOvEnv).ID("ov-env-text")
								},
							}
						}).ID("ov-inner-comp")
					},
				})),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 24,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						return Mount(func(*InitContext) *probeComp {
							return &probeComp{
								name: "vs-inner",
								buildFn: func(bcx *Cx) Element {
									lastVsEnv = ReadEnvironment(bcx, envKey)
									return Text("vs:" + lastVsEnv).ID("vs-env-text")
								},
							}
						}).ID("vs-inner-comp")
					},
				}).Style(NewStyle().Width(120).Height(40).Build()).ID("nested-vs"),
			).GlobalKey(gk).ID("deferred-gk-box")
		}

		root := Func(func(cx *Cx) Element {
			if !attemptMove.Get(cx) {
				return Row(
					Text("left"),
					WithEnvironment(envKey, "env-A", Div(makeDeferredContainer()).ID("box-a")),
				)
			}
			return Row(
				WithEnvironment(envKey, "env-B", Div(makeDeferredContainer()).ID("box-b")),
				Func(func(*Cx) Element { panic("deferred-move-boom") }),
			)
		})

		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Width:                260,
			Height:               140,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root:                 root,
		})
		pipe := hc.win.pipeline
		ovNode := findNodeByID(pipe.tree.rootNode(), "nested-ov")
		vsNode := findNodeByID(pipe.tree.rootNode(), "nested-vs")
		ovInner := findNodeByID(pipe.tree.rootNode(), "ov-inner-comp")
		vsInner := findNodeByID(pipe.tree.rootNode(), "vs-inner-comp")
		if ovNode == nil || vsNode == nil || ovInner == nil || vsInner == nil {
			t.Fatalf("missing nested deferred hosts or children after frame 1: ov=%v vs=%v ovIn=%v vsIn=%v",
				ovNode, vsNode, ovInner, vsInner)
		}

		// Frame 2: migrate container into uncommitted BoxB (env-B), then panic.
		attemptMove.Set(true)
		expectPanicString(t, "deferred-move-boom", hc.Frame)

		// Overlay and VirtualScroll hosts must be marked dirty, while traversal must stop
		// at their deferred boundaries without dirtying inner component buildSubs directly.
		ovCold := ovNode.overlayCold()
		vsCold := vsNode.virtualCold()
		if ovCold == nil || !ovCold.pendingParentMigrated || ovCold.ovDirty&ovDirtyContent == 0 || ovNode.dirty&subDirtyOverlay == 0 {
			t.Fatalf("nested overlay host not marked dirty on restore: pending=%v ovDirty=%v dirty=%v",
				ovCold.pendingParentMigrated, ovCold.ovDirty, ovNode.dirty)
		}
		if vsCold == nil || !vsCold.specDirty || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("nested virtual scroll host not marked dirty on restore: specDirty=%v dirty=%v",
				vsCold.specDirty, vsNode.dirty)
		}
		if ovInner.cold.buildSub.state == computedDirty {
			t.Fatalf("markRestoredSubtreeReconcileDirty crossed Overlay deferred boundary into ov-inner-comp")
		}
		if vsInner.cold.buildSub.state == computedDirty {
			t.Fatalf("markRestoredSubtreeReconcileDirty crossed VirtualScroll deferred boundary into vs-inner-comp")
		}

		// Frame 3: recover under BoxA; both deferred hosts re-evaluate under env-A and pass Oracle.
		attemptMove.Set(false)
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after deferred host restore recovery: %v", err)
		}
		if lastOvEnv != "env-A" || lastVsEnv != "env-A" {
			t.Fatalf("deferred hosts did not restore env-A: ov=%q vs=%q", lastOvEnv, lastVsEnv)
		}
		hc.Close()
		if pipe.tree.arena.liveCount != 0 {
			t.Fatalf("arena leaked after Close: liveCount=%d", pipe.tree.arena.liveCount)
		}
	})
}
