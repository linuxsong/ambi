package core

import (
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type barrierProbeComp struct {
	onMount   func(cx *Cx)
	onUnmount func()
	build     func(cx *Cx) Element
}

func (c *barrierProbeComp) Build(cx *Cx) Element {
	if c.build != nil {
		return c.build(cx)
	}
	return Div()
}

func (c *barrierProbeComp) OnMount(cx *Cx) {
	if c.onMount != nil {
		c.onMount(cx)
	}
}

func (c *barrierProbeComp) OnUnmount() {
	if c.onUnmount != nil {
		c.onUnmount()
	}
}

// Covers steady-state 0 allocs/op invariant across:
//  1. Idle clean frame;
//  2. Real dirty paint-style frame genuinely traversing executeFramePipeline, frameReactiveTx,
//     Phase 2/4, commitFramePublish, commitFrameReactiveTx, and drainCommitLifecycle alongside
//     mounted Effect, reactive primitives, live Overlay, and live VirtualScroll;
//  3. Active frameReactiveTx clean commit with sameDepSet reconcile/virtual-row nodeSubLog,
//     all reactive primitive clean reads, 3-layer commit barrier check, and commitEffectDrain reuse.
func TestEffectCommitBarrierSteadyFrameZeroAllocs(t *testing.T) {
	if unsafe.Sizeof(threadGuard{}) != 0 {
		t.Skip("steady-state 0-alloc guard runs under !ambi_dev && !race builds")
	}
	envKey := NewEnvironmentKey("steady")
	bgColorA := RGB(0x202020)
	bgColorB := RGB(0x304050)
	bgState := NewState(bgColorA)
	tick := NewState(0)
	selSrc := NewState(1)
	sel := NewSelector(func(rc ReadContext) int { return selSrc.Get(rc) })
	comp := NewComputed(func(rc ReadContext) int { return selSrc.Get(rc) * 2 })
	tracker := NewReadTracker()
	anim := &Animated[float32]{}
	var effRuns int
	ovOpen := NewState(true)
	var propsRef ReadSource[int]

	root := WithTheme(LightTheme(),
		WithEnvironment(envKey, "steady-v",
			Column(
				MountWith(42, func(ic *InitContext, props ReadSource[int]) *barrierProbeComp {
					propsRef = props
					Effect(ic, func(cx *Cx) func() {
						_ = props.Get(cx)
						_ = ReadEnvironment(cx, envKey)
						_ = sel.Is(cx, 1)
						effRuns++
						return nil
					})
					return &barrierProbeComp{
						build: func(cx *Cx) Element {
							_ = props.Get(cx)
							_ = ReadEnvironment(cx, envKey)
							_ = cx.Theme()
							_ = sel.Is(cx, 1)
							_ = comp.Get(cx)
							_ = tracker.Version(cx)
							anim.AnimateTo(cx, 1, Timing{duration: -1})
							_ = tick.Get(cx)
							return Div().
								Style(NewStyle().Width(60).Height(20).Build()).
								Paint(PaintBindings{Background: bgState})
						},
					}
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						if !ovOpen.Get(cx) {
							return nil
						}
						return Div().Style(NewStyle().Width(30).Height(20).Build())
					},
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  3,
					ItemExtent: 20,
					BuildItem: func(_ *VirtualScrollContext, i int) Element {
						return Div().ID("steady-vs-" + strconv.Itoa(i)).Style(NewStyle().Width(80).Height(20).Build())
					},
				}).ID("steady-vs").Style(vsBoxStyle(100, 60)),
			),
		),
	)

	hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
		Root:                 root,
		Width:                200,
		Height:               140,
		ManualClock:          true,
		VerifyIncremental:    false,
		VerifyIncrementalSet: true,
	})
	defer hc.Close()
	tracker.Replace(newCx(hc.app), func(rc ReadContext) { _ = selSrc.Get(rc) })
	hc.Settle()

	// Warm both dirty paint frames and idle frames so scene double-buffers, reactiveTx logs,
	// dynamicStyleCold, and scratch slices are primed.
	for i := range 4 {
		if i%2 == 0 {
			bgState.Set(bgColorB)
		} else {
			bgState.Set(bgColorA)
		}
		hc.Frame()
	}
	hc.Frame()

	runsBefore := effRuns
	idleAllocs := testing.AllocsPerRun(20, func() {
		hc.Frame()
	})
	if effRuns != runsBefore {
		t.Fatalf("idle steady frame unexpectedly re-ran Effect: %d -> %d", runsBefore, effRuns)
	}
	if idleAllocs != 0 {
		t.Fatalf("idle steady frame allocs/op = %v, want 0", idleAllocs)
	}

	// Stage 2: Dirty steady frame genuinely traversing executeFramePipeline, beginFrameReactiveTx,
	// Phase 2 PaintBindings (sameDepSet), Phase 4 Paint, commitFramePublish, commitFrameReactiveTx,
	// and drainCommitLifecycle while live Overlay & VirtualScroll are mounted.
	const dirtyRuns = 20
	toggle := false
	paintsBefore := hc.win.pipeline.counters.Paints
	dirtyFrameAllocs := testing.AllocsPerRun(dirtyRuns, func() {
		toggle = !toggle
		if toggle {
			bgState.Set(bgColorB)
		} else {
			bgState.Set(bgColorA)
		}
		hc.Frame()
	})
	if effRuns != runsBefore {
		t.Fatalf("dirty paint steady frame unexpectedly re-ran Effect: %d -> %d", runsBefore, effRuns)
	}
	if hc.win.pipeline.counters.Paints-paintsBefore < dirtyRuns {
		t.Fatalf("dirty steady frame short-circuited: paints=+%d, want >= %d",
			hc.win.pipeline.counters.Paints-paintsBefore, dirtyRuns)
	}
	if dirtyFrameAllocs != 0 {
		t.Fatalf("dirty steady frame through executeFramePipeline/reactiveTx allocs/op = %v, want 0", dirtyFrameAllocs)
	}

	// Stage 3: Active frameReactiveTx + sameDepSet reconcile/virtual-row nodeSubLog +
	// clean reads across all reactive primitives + 3-layer commit barrier + commitEffectDrain reuse.
	tree := hc.win.pipeline.tree
	var compNode *RenderNode
	var findComp func(n *RenderNode)
	findComp = func(n *RenderNode) {
		if n == nil || compNode != nil {
			return
		}
		if n.kind == kindComponent && n.cold != nil && n.cold.buildSub != nil {
			compNode = n
			return
		}
		for _, ch := range n.children {
			findComp(ch)
		}
	}
	findComp(tree.rootNode())
	if compNode == nil {
		t.Fatal("steady component node not found")
	}
	vsID, err := tree.lookupByID("steady-vs")
	if err != nil {
		t.Fatalf("steady-vs not found: %v", err)
	}
	vsNode := tree.arena.resolve(vsID)
	compSub := compNode.cold.buildSub
	rowSub := vsNode.virtualCold().mountedRows[0].rowSub
	nodeCx := tree.buildNodeCx(compNode, tree.baseCx())
	nodeCx.now = hc.win.currentNow()
	if nodeCx.theme == nil {
		nodeCx.theme = hc.app.Theme()
	}
	readCx := *nodeCx

	// Stage 3a: Clean read-only sameDepSet commit must NOT record entries in nodeSubLog
	// (preserving Plan A recovery invariants) and must stay strictly 0 allocs/op.
	runCleanTxStep := func() int {
		tree.beginFrameReactiveTx()
		readCx.readTarget = compSub.beginRecord()
		_ = propsRef.Get(&readCx)
		_ = ReadEnvironment(&readCx, envKey)
		_ = readCx.Theme()
		_ = sel.Is(&readCx, 1)
		_ = comp.Get(&readCx)
		_ = tracker.Version(&readCx)
		anim.AnimateTo(&readCx, 1, Timing{duration: -1})
		_ = tick.Get(&readCx)
		compSub.commitRecord()

		rowSub.beginRecord()
		rowSub.commitRecord()

		logged := len(tree.reactiveTx.nodeSubLog.entries)
		_ = tree.hasPendingCommitBarrier()
		tree.commitFrameReactiveTx()
		return logged
	}
	// Stage 3b: Declarative write caller tracking (pushBuildSub + recordDeclarativeWriteCaller)
	// must also stay strictly 0 allocs/op on steady commits.
	runWriteCallerTxStep := func() int {
		tree.beginFrameReactiveTx()
		tx1, prev1 := tree.pushBuildSub(compSub)
		tx1.recordDeclarativeWriteCaller()
		popBuildSub(tx1, prev1)
		tx2, prev2 := tree.pushBuildSub(rowSub)
		tx2.recordDeclarativeWriteCaller()
		popBuildSub(tx2, prev2)
		logged := len(tree.reactiveTx.nodeSubLog.entries)
		tree.commitFrameReactiveTx()
		return logged
	}
	hc.app.withBuildPhase(tree, func() {
		if got := runCleanTxStep(); got != 0 {
			t.Fatalf("clean read-only sameDepSet polluted nodeSubLog with %d entries, want 0", got)
		}
		cleanTxAllocs := testing.AllocsPerRun(50, func() {
			if runCleanTxStep() != 0 {
				panic("unexpected nodeSubLog entry on clean read-only step")
			}
		})
		if cleanTxAllocs != 0 {
			t.Fatalf("clean reactiveTx + sameDepSet + barrier check allocs/op = %v, want 0", cleanTxAllocs)
		}
		if got := runWriteCallerTxStep(); got != 2 {
			t.Fatalf("declarative write caller tracking recorded %d entries, want 2", got)
		}
		callerTxAllocs := testing.AllocsPerRun(50, func() {
			if runWriteCallerTxStep() != 2 {
				panic("unexpected declarative write caller entry count")
			}
		})
		if callerTxAllocs != 0 {
			t.Fatalf("declarative write caller reactiveTx allocs/op = %v, want 0", callerTxAllocs)
		}
	})
}

// Covers PONR gate: pre-PONR panic rolls back all reactive state, while post-PONR panic
// (including B.1+ or OnMount after commitFramePublish) never rolls back published reactive state.
func TestFramePublishPostPONRPanicNeverRollsBackReactiveState(t *testing.T) {
	t.Parallel()
	t.Run("pre_ponr_hook_rolls_back_reactive_state", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		var capturedProps ReadSource[int]
		var effSeen []int

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				v := phase.Get(cx)
				return MountWith(v, func(ic *InitContext, props ReadSource[int]) *barrierProbeComp {
					capturedProps = props
					Effect(ic, func(ecx *Cx) func() {
						effSeen = append(effSeen, props.Get(ecx))
						return nil
					})
					return &barrierProbeComp{
						build: func(bcx *Cx) Element {
							return Text(strconv.Itoa(props.Get(bcx)))
						},
					}
				})
			}),
		})
		defer hc.Close()
		if capturedProps.Peek() != 0 || !slices.Equal(effSeen, []int{0}) {
			t.Fatalf("initial state unexpected: props=%d eff=%v", capturedProps.Peek(), effSeen)
		}

		pipe := hc.win.pipeline
		phase.Set(7)
		pipe.beforePublishStepHook = func(step int) {
			if step == 4 {
				panic("pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "pre-ponr-boom" {
			t.Fatalf("caught = %v, want pre-ponr-boom", caught)
		}
		if capturedProps.Peek() != 0 {
			t.Fatalf("pre-PONR panic leaked propsSlot = %d, want rolled back 0", capturedProps.Peek())
		}
		if !slices.Equal(effSeen, []int{0}) {
			t.Fatalf("pre-PONR panic ran candidate Effect: %v", effSeen)
		}

		hc.Frame()
		if capturedProps.Peek() != 7 || !slices.Equal(effSeen, []int{0, 7}) {
			t.Fatalf("recovery frame mismatch: props=%d eff=%v", capturedProps.Peek(), effSeen)
		}
	})

	t.Run("post_ponr_mount_panic_and_direct_unwind_guard_keep_committed_state", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		showBoom := NewState(false)
		var capturedProps ReadSource[int]

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				v := phase.Get(cx)
				children := []Element{
					MountWith(v, func(_ *InitContext, props ReadSource[int]) *barrierProbeComp {
						capturedProps = props
						return &barrierProbeComp{
							build: func(bcx *Cx) Element {
								return Text(strconv.Itoa(props.Get(bcx)))
							},
						}
					}),
				}
				if showBoom.Get(cx) {
					children = append(children, Mount(func(*InitContext) *barrierProbeComp {
						return &barrierProbeComp{
							onMount: func(*Cx) { panic("post-ponr-mount-boom") },
						}
					}))
				}
				return Column(children...)
			}),
		})
		defer hc.Close()

		phase.Set(9)
		showBoom.Set(true)
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		if caught != "post-ponr-mount-boom" {
			t.Fatalf("caught = %v, want post-ponr-mount-boom", caught)
		}
		if capturedProps.Peek() != 9 {
			t.Fatalf("post-PONR panic rolled back propsSlot to %d, want committed 9", capturedProps.Peek())
		}
		if hc.app.activeReactiveTx != nil || hc.win.pipeline.tree.reactiveTx.active {
			t.Fatal("reactiveTx must be inactive after PONR")
		}

		// Direct white-box verification of commitFramePublish PONR latch + unwindPresentFailure early return.
		pipe := hc.win.pipeline
		ps := capturedProps.(*propsSlot[int])
		pipe.tree.beginFrameReactiveTx()
		ps.updateInReconcile(11)
		st := presentRestartState{
			width:     160,
			height:    100,
			scale:     1,
			baseTheme: hc.app.Theme(),
			baseDir:   LayoutDirectionLeftToRight,
		}
		pipe.commitFramePublish(pipe.tree.rootNode(), &st, false)
		if !st.ponrReached || pipe.tree.reactiveTx.active || hc.app.activeReactiveTx != nil {
			t.Fatalf("commitFramePublish did not latch PONR: ponr=%v txActive=%v appTx=%v",
				st.ponrReached, pipe.tree.reactiveTx.active, hc.app.activeReactiveTx)
		}
		pipe.unwindPresentFailure(&st)
		if ps.Peek() != 11 {
			t.Fatalf("unwindPresentFailure after ponrReached=true mutated propsSlot to %d, want 11", ps.Peek())
		}
	})

	t.Run("post_ponr_panic_between_scene_swap_and_id_swap_keeps_committed_state", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		anim := &Animated[float32]{}
		var capturedProps ReadSource[int]

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			ManualClock:          true,
			VerifyIncremental:    false,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				v := phase.Get(cx)
				return MountWith(v, func(_ *InitContext, props ReadSource[int]) *barrierProbeComp {
					capturedProps = props
					return &barrierProbeComp{
						build: func(bcx *Cx) Element {
							p := props.Get(bcx)
							if p == 7 {
								anim.AnimateTo(bcx, 55, Timing{duration: -1})
							} else {
								anim.AnimateTo(bcx, 5, Timing{duration: -1})
							}
							return Text(strconv.Itoa(p))
						},
					}
				})
			}),
		})
		defer hc.Close()
		hc.Settle()

		pipe := hc.win.pipeline
		paintsBefore := hc.Counters().Paints
		pipe.beforePublishStepHook = func(step int) {
			if step == 5 {
				panic("post-b1-pre-b2-boom")
			}
		}
		phase.Set(7)
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "post-b1-pre-b2-boom" {
			t.Fatalf("caught = %v, want post-b1-pre-b2-boom", caught)
		}
		if hc.Counters().Paints != paintsBefore+1 {
			t.Fatalf("B.1 render.swap did not complete before step 5 panic: paints %d -> %d",
				paintsBefore, hc.Counters().Paints)
		}
		if capturedProps.Peek() != 7 || anim.targetRaw != 55 {
			t.Fatalf("post-PONR panic between B.1 and B.2 rolled back committed state: props=%d animTarget=%v",
				capturedProps.Peek(), anim.targetRaw)
		}
		if hc.app.activeReactiveTx != nil || pipe.tree.reactiveTx.active {
			t.Fatal("reactiveTx must stay committed and inactive after B.1 swap panic")
		}
	})
}

// Covers unified batch-mount Effect ordering, OnMount mutating UI state without tearing old Effects,
// order-preserving panic return ([deferredInBatch] + [tail]), and synchronous bare commitMount.
func TestEffectCommitBarrierBatchMountOrderingAndPanicReturn(t *testing.T) {
	t.Parallel()
	t.Run("batch_mount_siblings_effects_run_after_all_mounts_and_on_errors", func(t *testing.T) {
		t.Parallel()
		shared := NewState(0)
		var events []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						events = append(events, "effA:"+strconv.Itoa(shared.Get(cx)))
						return nil
					})
					return &barrierProbeComp{
						onMount: func(*Cx) { events = append(events, "mountA") },
					}
				}),
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						events = append(events, "effB:"+strconv.Itoa(shared.Get(cx)))
						return nil
					})
					return &barrierProbeComp{
						onMount: func(*Cx) {
							events = append(events, "mountB")
							shared.Set(1)
						},
					}
				}),
				ErrorBoundary(
					func(*Cx) Element { panic("boundary-init-err") },
					func(error, func()) Element { return Text("fb") },
				).OnError(func(error) { events = append(events, "onError") }),
			),
		})
		defer hc.Close()

		want := []string{"mountA", "mountB", "onError", "effA:1", "effB:1"}
		if !slices.Equal(events, want) {
			t.Fatalf("batch mount order = %v, want %v", events, want)
		}
	})

	t.Run("on_mount_ui_write_defers_existing_effect_to_next_commit", func(t *testing.T) {
		t.Parallel()
		showNew := NewState(false)
		uiVal := NewState(0)
		var oldEffSeen []int
		var buildSeen []int

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						oldEffSeen = append(oldEffSeen, uiVal.Get(cx))
						return nil
					})
					return &barrierProbeComp{
						build: func(cx *Cx) Element {
							v := uiVal.Get(cx)
							if !cx.app.isVerifyReadOnly() {
								buildSeen = append(buildSeen, v)
							}
							return Text(strconv.Itoa(v))
						},
					}
				}),
				Func(func(cx *Cx) Element {
					if !showNew.Get(cx) {
						return Div()
					}
					return Mount(func(*InitContext) *barrierProbeComp {
						return &barrierProbeComp{
							onMount: func(*Cx) { uiVal.Set(2) },
						}
					})
				}),
			),
		})
		defer hc.Close()
		oldEffSeen = nil
		buildSeen = nil

		showNew.Set(true)
		hc.Frame()
		// Old Effect must NOT tear by observing uiVal=2 before Build commits uiVal=2.
		if len(oldEffSeen) != 0 {
			t.Fatalf("existing Effect tore during mount frame: oldEffSeen=%v", oldEffSeen)
		}

		hc.Frame()
		if !slices.Equal(buildSeen, []int{2}) || !slices.Equal(oldEffSeen, []int{2}) {
			t.Fatalf("next frame mismatch: buildSeen=%v oldEffSeen=%v", buildSeen, oldEffSeen)
		}
	})

	t.Run("mount_initial_effect_flushes_pending_selector_and_defers_across_frames", func(t *testing.T) {
		t.Parallel()
		showGroup := NewState(false)
		selSrc := NewState(0)
		uiSel := NewSelector(func(rc ReadContext) int { return selSrc.Get(rc) })
		uiSecond := NewState(0)
		uiCommittedSel := false
		uiCommittedSecond := 0
		type obs struct {
			selVal       int
			secondVal    int
			committedSel bool
			committedSec int
		}
		var effObserved []obs

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Column(
				// UI subscribes ONLY to uiSel.Is and uiSecond (never selSrc directly).
				Func(func(cx *Cx) Element {
					matched := uiSel.Is(cx, 1)
					sec := uiSecond.Get(cx)
					if !cx.app.isVerifyReadOnly() {
						uiCommittedSel = matched
						uiCommittedSecond = sec
					}
					return Text(strconv.FormatBool(matched) + ":" + strconv.Itoa(sec))
				}),
				Func(func(cx *Cx) Element {
					if !showGroup.Get(cx) {
						return Div()
					}
					return Column(
						Mount(func(ic *InitContext) *barrierProbeComp {
							Effect(ic, func(ecx *Cx) func() {
								effObserved = append(effObserved, obs{
									selVal:       selSrc.Get(ecx),
									secondVal:    uiSecond.Get(ecx),
									committedSel: uiCommittedSel,
									committedSec: uiCommittedSecond,
								})
								return nil
							})
							return &barrierProbeComp{}
						}),
						Mount(func(*InitContext) *barrierProbeComp {
							return &barrierProbeComp{
								onMount: func(*Cx) {
									selSrc.Set(1)
								},
							}
						}),
					)
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		// Frame 1: Mount sibling group; B.OnMount writes selSrc=1 (pendingSel).
		// Initial Effect A must flush pendingSel, detect the Selector-backed UI barrier, and defer.
		showGroup.Set(true)
		hc.Frame()
		if len(effObserved) != 0 {
			t.Fatalf("newly activated initial Effect tore on mount frame: observed=%+v", effObserved)
		}

		// Frame 2: Commits uiSel=true, while a postEvent dirties uiSecond=1 before Effect A runs.
		// Because initial Effect A has never run once yet, it must defer again rather than tearing.
		hc.win.pipeline.enqueuePostEvent(func() {
			uiSecond.Set(1)
		})
		hc.Frame()
		if len(effObserved) != 0 {
			t.Fatalf("unrun parked initial Effect tore on second frame: observed=%+v", effObserved)
		}

		// Frame 3: Commits uiSecond=1, then drains initial Effect A cleanly with consistent UI.
		hc.Frame()
		want := []obs{{selVal: 1, secondVal: 1, committedSel: true, committedSec: 1}}
		if !slices.Equal(effObserved, want) {
			t.Fatalf("initial Effect observed=%+v, want %+v", effObserved, want)
		}
	})

	t.Run("panic_in_commit_batch_preserves_deferred_then_tail_order", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		var order []string
		panicB := true
		mkEff := func(fn func()) *effectNode {
			slot := &componentSlot{ownerTree: tree, ownerNodeID: tree.root}
			return &effectNode{
				app:       app,
				scope:     slot,
				state:     computedDirty,
				activated: true,
				queueKind: effQueueTreeCommit,
				fn: func(*Cx) func() {
					fn()
					return nil
				},
			}
		}

		effA := mkEff(func() { order = append(order, "A") })
		effB := mkEff(func() {
			order = append(order, "B")
			if panicB {
				panic("batch-b-boom")
			}
		})
		effC := mkEff(func() { order = append(order, "C") })
		effOther := mkEff(func() { order = append(order, "O") })
		effOther.queueKind = effQueueNone

		// Pre-mark A deferred via deferToNextCommit after takeCommitEffectBatch resets it,
		// by putting it into a running drain directly: [A(deferred), B(panic), C(tail)] + pending[O].
		tree.pendingCommitEffects = []*effectNode{effA, effB, effC}
		var caught any
		app.withPhase(phaseDraining, func() {
			defer func() { caught = recover() }()
			drain := tree.beginCommitEffectDrain()
			drain.attach()
			completed := false
			defer drain.finish(&completed)
			// Simulate A being deferred by peer mutation before its turn, and O parked later.
			effA.deferToNextCommit = true
			tree.parkCommitEffect(effOther)
			tree.runCommitEffectBatch(drain, tree.baseCx())
			completed = true
		})
		if caught != "batch-b-boom" {
			t.Fatalf("caught = %v, want batch-b-boom", caught)
		}
		if !slices.Equal(order, []string{"B"}) {
			t.Fatalf("first pass order = %v, want [B]", order)
		}

		// Next drain must execute strictly in original order: [A, C, O] and NOT re-run B.
		order = nil
		panicB = false
		app.withPhase(phaseDraining, func() {
			tree.drainTreeCommitEffects(tree.baseCx())
		})
		if !slices.Equal(order, []string{"A", "C", "O"}) {
			t.Fatalf("post-panic drain order = %v, want [A C O]", order)
		}
	})

	t.Run("bare_slot_commit_mount_remains_synchronous", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		ran := 0
		slot := &componentSlot{}
		Effect(newCx(app).withScope(slot), func(*Cx) func() {
			ran++
			return nil
		})
		slot.commitMount(newCx(app))
		if ran != 1 {
			t.Fatalf("bare commitMount ran=%d, want 1 synchronous run", ran)
		}
	})

	t.Run("post_events_run_before_commit_effects_preserving_frame_causality", func(t *testing.T) {
		t.Parallel()
		propVal := NewState(1)
		widthVal := NewState(float32(60))
		focusRef := NewRef()
		var events []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				p := propVal.Get(cx)
				w := widthVal.Get(cx)
				return Column(
					MountWith(p, func(ic *InitContext, props ReadSource[int]) *barrierProbeComp {
						Effect(ic, func(ecx *Cx) func() {
							v := props.Get(ecx)
							events = append(events, "eff:"+strconv.Itoa(v))
							return nil
						})
						return &barrierProbeComp{
							build: func(bcx *Cx) Element {
								return Text(strconv.Itoa(props.Get(bcx)))
							},
						}
					}),
					Div().
						Ref(focusRef).
						Focusable(true).
						Style(NewStyle().Width(w).Height(30).Build()).
						OnSizeChange(func(_ *Cx, sz Size) {
							events = append(events, "size:"+strconv.Itoa(int(sz.Width)))
						}).
						OnFocus(func(*Cx) {
							events = append(events, "focus")
						}),
				)
			}),
		})
		defer hc.Close()
		hc.Settle()
		events = nil

		// Trigger props update (Effect), size change (OnSizeChange), and focus (OnFocus) in the same frame.
		propVal.Set(2)
		widthVal.Set(120)
		hc.Focus(uint64(focusRef.NodeID()))
		hc.Frame()

		// Both Frame N DOM post-events (OnSizeChange, OnFocus) MUST run before Frame N's Effect.
		want := []string{"size:120", "focus", "eff:2"}
		if !slices.Equal(events, want) {
			t.Fatalf("postEvents vs commit Effect order = %v, want %v", events, want)
		}
	})

	t.Run("post_events_ui_state_write_defers_mounted_effect_to_next_commit", func(t *testing.T) {
		t.Parallel()
		uiVal := NewState(0)
		otherTrigger := NewState(0)
		focusRef := NewRef()
		var effSeen []int
		var buildSeen []int
		writeOnFocus := false

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  180,
			Height: 100,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = otherTrigger.Get(cx)
						effSeen = append(effSeen, uiVal.Get(cx))
						return nil
					})
					return &barrierProbeComp{
						build: func(cx *Cx) Element {
							_ = otherTrigger.Get(cx)
							v := uiVal.Get(cx)
							if !cx.app.isVerifyReadOnly() {
								buildSeen = append(buildSeen, v)
							}
							return Text(strconv.Itoa(v))
						},
					}
				}),
				Div().
					Ref(focusRef).
					Focusable(true).
					Style(NewStyle().Width(60).Height(30).Build()).
					OnFocus(func(*Cx) {
						if writeOnFocus {
							uiVal.Set(2)
						}
					}),
			),
		})
		defer hc.Close()
		hc.Settle()
		effSeen = nil
		buildSeen = nil

		// Path A (drainCommitLifecycle): Effect is already in drain.batch (via otherTrigger),
		// and OnFocus mutates uiVal=2 before runCommitEffectBatch runs -> deferToNextCommit must
		// park the Effect so it does NOT observe unpublished uiVal=2 in Frame 1.
		writeOnFocus = true
		otherTrigger.Set(1)
		hc.Focus(uint64(focusRef.NodeID()))
		hc.Frame()
		if len(effSeen) != 0 {
			t.Fatalf("mounted Effect tore on OnFocus UI state write in Frame 1: effSeen=%v", effSeen)
		}
		if !slices.Equal(buildSeen, []int{0}) {
			t.Fatalf("Frame 1 buildSeen = %v, want [0]", buildSeen)
		}
		if !hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatal("deferred mounted Effect was lost after OnFocus UI write")
		}

		// Frame 2 commits uiVal=2 and then drains the deferred Effect observing 2.
		buildSeen = nil
		hc.Frame()
		if !slices.Equal(buildSeen, []int{2}) || !slices.Equal(effSeen, []int{2}) {
			t.Fatalf("Frame 2 after OnFocus defer mismatch: buildSeen=%v effSeen=%v", buildSeen, effSeen)
		}

		// Path B (Check->Clean runBatchedFrameWork): a pending postEvent dirties UI before
		// hasDrainableCommitEffects is checked, blocking a parked Effect until the next frame commits.
		effSeen = nil
		buildSeen = nil
		tree := hc.win.pipeline.tree
		eff := tree.rootNode().children[0].cold.comp.effects[0]
		eff.state = computedDirty
		tree.parkCommitEffect(eff)
		hc.win.pipeline.enqueuePostEvent(func() { uiVal.Set(3) })

		hc.win.pipeline.runBatchedFrameWork(hc.app, false)
		if len(effSeen) != 0 {
			t.Fatalf("Check->Clean path failed to block parked Effect after postEvent UI write: effSeen=%v", effSeen)
		}
		hc.Frame()
		if !slices.Equal(buildSeen, []int{3}) || !slices.Equal(effSeen, []int{3}) {
			t.Fatalf("next frame after Check->Clean postEvent block mismatch: buildSeen=%v effSeen=%v", buildSeen, effSeen)
		}
	})

	t.Run("post_events_panic_preserves_full_commit_effect_batch_in_order", func(t *testing.T) {
		t.Parallel()
		focusRef := NewRef()
		trigger := NewState(0)
		var order []string
		panicOnFocus := false

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  180,
			Height: 100,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						if trigger.Get(cx) > 0 {
							order = append(order, "E1")
						}
						return nil
					})
					Effect(ic, func(cx *Cx) func() {
						if trigger.Get(cx) > 0 {
							order = append(order, "E2")
						}
						return nil
					})
					return &barrierProbeComp{
						build: func(cx *Cx) Element {
							return Text(strconv.Itoa(trigger.Get(cx)))
						},
					}
				}),
				Div().
					Ref(focusRef).
					Focusable(true).
					Style(NewStyle().Width(60).Height(30).Build()).
					OnFocus(func(*Cx) {
						if panicOnFocus {
							panic("post-event-focus-boom")
						}
					}),
			),
		})
		defer hc.Close()
		hc.Settle()
		order = nil

		// Both E1 and E2 are in the commit batch when OnFocus panics during drainPostEvents.
		panicOnFocus = true
		trigger.Set(1)
		hc.Focus(uint64(focusRef.NodeID()))
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		panicOnFocus = false
		if caught != "post-event-focus-boom" {
			t.Fatalf("caught = %v, want post-event-focus-boom", caught)
		}
		if len(order) != 0 {
			t.Fatalf("commit Effects ran despite earlier postEvent panic: order=%v", order)
		}

		// All Effects in the batch must be returned in strict [E1, E2] order and run on recovery.
		tree := hc.win.pipeline.tree
		effs := tree.rootNode().children[0].cold.comp.effects
		if len(tree.pendingCommitEffects) != 2 || tree.pendingCommitEffects[0] != effs[0] || tree.pendingCommitEffects[1] != effs[1] {
			t.Fatalf("pendingCommitEffects after postEvent panic = %v, want [E1, E2]", tree.pendingCommitEffects)
		}
		hc.Settle()
		if !slices.Equal(order, []string{"E1", "E2"}) {
			t.Fatalf("recovered commit Effect order after postEvent panic = %v, want [E1 E2]", order)
		}
	})
}

// Covers pure props-only frames (no mount/unmount), barrier-free re-enqueue reset before run,
// and pre-frame App/TreeCommit entries never downgrading to FrameCandidate on failed frame rollback.
func TestEffectCommitBarrierQueueTransitionsAndPurePropsFrame(t *testing.T) {
	t.Parallel()
	t.Run("pure_props_update_frame_drains_frame_candidate_effects", func(t *testing.T) {
		t.Parallel()
		val := NewState(1)
		var effSeen []int

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				return MountWith(val.Get(cx), func(ic *InitContext, props ReadSource[int]) *barrierProbeComp {
					Effect(ic, func(ecx *Cx) func() {
						effSeen = append(effSeen, props.Get(ecx))
						return nil
					})
					return &barrierProbeComp{
						build: func(*Cx) Element { return Div() },
					}
				})
			}),
		})
		defer hc.Close()
		effSeen = nil

		// Only propsSlot updates; zero mounts/unmounts/postEvents.
		val.Set(2)
		hc.Frame()
		if !slices.Equal(effSeen, []int{2}) {
			t.Fatalf("pure props frame missed candidate Effect drain: effSeen=%v", effSeen)
		}
	})

	t.Run("pre_frame_app_and_tree_commit_effects_never_downgrade_to_frame_candidate", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		slot := &componentSlot{ownerTree: tree, ownerNodeID: tree.root}
		effApp := &effectNode{
			app:       app,
			scope:     slot,
			state:     computedCheck,
			activated: true,
			queueKind: effQueueApp,
			fn:        func(*Cx) func() { return nil },
		}
		app.pendingEffects = append(app.pendingEffects, effApp)

		effParked := &effectNode{
			app:       app,
			scope:     slot,
			state:     computedCheck,
			activated: true,
			queueKind: effQueueTreeCommit,
			fn:        func(*Cx) func() { return nil },
		}
		tree.pendingCommitEffects = append(tree.pendingCommitEffects, effParked)

		effFresh := &effectNode{
			app:       app,
			scope:     slot,
			state:     computedClean,
			activated: true,
			queueKind: effQueueNone,
			fn:        func(*Cx) func() { return nil },
		}

		// Simulate failed frame mutation touching all three effects.
		tree.beginFrameReactiveTx()
		tree.enqueueFrameCandidateEffect(effApp, true)
		tree.enqueueFrameCandidateEffect(effParked, true)
		tree.enqueueFrameCandidateEffect(effFresh, true)

		if effApp.queueKind != effQueueTreeCommit {
			t.Fatalf("pre-frame App effect downgraded to %v, want effQueueTreeCommit", effApp.queueKind)
		}
		if effParked.queueKind != effQueueTreeCommit {
			t.Fatalf("pre-frame TreeCommit effect downgraded to %v, want effQueueTreeCommit", effParked.queueKind)
		}
		if effFresh.queueKind != effQueueFrameCandidate {
			t.Fatalf("fresh in-frame effect queueKind = %v, want effQueueFrameCandidate", effFresh.queueKind)
		}

		// Roll back failed frame: pre-frame queues and states must be restored intact, fresh dropped.
		tree.rollbackFrameReactiveTx()
		if effApp.queueKind != effQueueApp || effApp.state != computedCheck || !slices.Contains(app.pendingEffects, pendingReaction(effApp)) {
			t.Fatalf("pre-frame App effect lost after rollback: kind=%v state=%v inApp=%v",
				effApp.queueKind, effApp.state, slices.Contains(app.pendingEffects, pendingReaction(effApp)))
		}
		if slices.Contains(tree.pendingCommitEffects, effApp) {
			t.Fatal("rolled-back App effect must be compacted out of pendingCommitEffects")
		}
		if effParked.queueKind != effQueueTreeCommit || effParked.state != computedCheck || !slices.Contains(tree.pendingCommitEffects, effParked) {
			t.Fatalf("pre-frame TreeCommit effect lost after rollback: kind=%v state=%v inTree=%v",
				effParked.queueKind, effParked.state, slices.Contains(tree.pendingCommitEffects, effParked))
		}
		if effFresh.queueKind != effQueueNone || effFresh.state != computedClean || len(tree.frameCandidateEffects) != 0 {
			t.Fatalf("fresh candidate effect not cleanly discarded: kind=%v state=%v len=%d",
				effFresh.queueKind, effFresh.state, len(tree.frameCandidateEffects))
		}
	})

	t.Run("barrier_free_re_enqueue_during_mount_clears_queue_kind_before_run", func(t *testing.T) {
		t.Parallel()
		bgSrc := NewState(0)
		showTrigger := NewState(false)
		var effRuns int

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = bgSrc.Get(cx)
						effRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
				Func(func(cx *Cx) Element {
					if !showTrigger.Get(cx) {
						return Div()
					}
					return Mount(func(*InitContext) *barrierProbeComp {
						return &barrierProbeComp{
							onMount: func(*Cx) {
								// Window has no commit barrier after commit, so this re-enqueues the
								// already-taken Effect as effQueueApp; runCommitEffectBatch must clear it to None.
								bgSrc.Set(2)
							},
						}
					})
				}),
			),
		})
		defer hc.Close()
		effRuns = 0

		hc.app.Batch(func() {
			bgSrc.Set(1)
			showTrigger.Set(true)
		})
		hc.Frame()
		hc.app.drainPost()
		if effRuns == 0 {
			t.Fatal("expected Effect to run after commit")
		}
		runsAfter := effRuns
		// Subsequent mutation must still notify (not wedged with stale effQueueApp).
		bgSrc.Set(3)
		hc.app.drainPost()
		if effRuns != runsAfter+1 {
			t.Fatalf("Effect wedged after barrier-free re-enqueue: runs %d -> %d", runsAfter, effRuns)
		}
	})
}

// Covers orthogonal Overlay and VirtualScroll commit barriers (Layer 1 vs Layer 2,
// inactive/rejected overlay buildSub exclusion, hidden theme non-starvation, and
// abandoned specDirty with vsDirty==0 non-blocking).
func TestEffectCommitBarrierOverlayAndVirtualScrollOrthogonal(t *testing.T) {
	t.Parallel()
	t.Run("hidden_window_layer1_blocks_overlay_and_vs_build_but_not_theme_style", func(t *testing.T) {
		t.Parallel()
		ovTick := NewState(0)
		vsTick := NewState(0)
		bgTick := NewState(0)
		var bgRuns int

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = bgTick.Get(cx)
						bgRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						return Text(strconv.Itoa(ovTick.Get(cx)))
					},
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 20,
					BuildItem: func(vc *VirtualScrollContext, i int) Element {
						return Text(strconv.Itoa(vsTick.Get(vc) + i))
					},
				}).Style(vsBoxStyle(100, 50)),
			),
		})
		defer hc.Close()
		hc.Settle()

		// Hide window: Layer 2 (style/layout) is paused, Layer 1 remains active.
		hc.win.hidden = true
		bgRuns = 0

		// Theme change only leaves Layer 2 style dirt -> background Effect must NOT starve.
		hc.app.SetTheme(DarkTheme())
		bgTick.Set(1)
		hc.app.drainPost()
		if bgRuns != 1 {
			t.Fatalf("hidden window theme style dirt starved background Effect: bgRuns=%d, want 1", bgRuns)
		}

		// Overlay Build dirt -> Layer 1b blocks mounted Effect until Show + commit.
		ovTick.Set(1)
		bgTick.Set(2)
		hc.app.drainPost()
		if bgRuns != 1 {
			t.Fatalf("hidden window Layer 1b failed to block Effect on overlay build dirt: bgRuns=%d", bgRuns)
		}
		hc.win.hidden = false
		hc.Settle()
		if bgRuns != 2 {
			t.Fatalf("Effect did not drain after showing and committing overlay: bgRuns=%d, want 2", bgRuns)
		}

		// VirtualScroll row Build dirt -> Layer 1c blocks mounted Effect until Show + commit.
		hc.win.hidden = true
		vsTick.Set(1)
		bgTick.Set(3)
		hc.app.drainPost()
		if bgRuns != 2 {
			t.Fatalf("hidden window Layer 1c failed to block Effect on VS row build dirt: bgRuns=%d", bgRuns)
		}
		hc.win.hidden = false
		hc.Settle()
		if bgRuns != 3 {
			t.Fatalf("Effect did not drain after showing and committing VS row: bgRuns=%d, want 3", bgRuns)
		}
	})

	t.Run("inactive_overlay_with_dirty_buildsub_does_not_false_block_on_visual_overlay_dirt", func(t *testing.T) {
		t.Parallel()
		closedOpen := NewState(true)
		bgTick := NewState(0)
		var bgRuns int

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = bgTick.Get(cx)
						bgRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 10},
					Content: func(cx *Cx) Element {
						if !closedOpen.Get(cx) {
							return nil
						}
						return Text("closing-ov")
					},
				}),
				Overlay(OverlaySpec{
					Position: &Point{X: 40, Y: 40},
					Content:  func(*Cx) Element { return Text("active-ov") },
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		// Close first overlay so its state becomes overlayInactive with buildSub.state == computedDirty.
		closedOpen.Set(false)
		hc.Settle()
		tree := hc.win.pipeline.tree
		var inactiveOv, activeOv *RenderNode
		for _, id := range tree.overlayHostIDs {
			n := tree.arena.resolve(id)
			ov := n.overlayCold()
			switch ov.state {
			case overlayInactive:
				inactiveOv = n
			case overlayActive:
				activeOv = n
			case overlayRejected:
			}
		}
		if inactiveOv == nil || activeOv == nil {
			t.Fatalf("expected one inactive and one active overlay host, got inactive=%v active=%v", inactiveOv, activeOv)
		}
		if inactiveOv.cold == nil || inactiveOv.cold.buildSub == nil || inactiveOv.cold.buildSub.state != computedDirty {
			t.Fatalf("expected inactive overlay buildSub.state == computedDirty")
		}

		// Mark only visual paint dirt on the active overlay (sets root subDirtyOverlay).
		activeOv.overlayCold().ovDirty |= ovDirtyPaint
		tree.markOverlaySubDirty(activeOv)
		if tree.hasPendingCommitBarrier() {
			t.Fatal("visual-only overlay dirt with coexisting inactive overlay must not trigger commit barrier")
		}
		bgRuns = 0
		bgTick.Set(1)
		hc.app.drainPost()
		if bgRuns != 1 {
			t.Fatalf("background Effect falsely blocked by inactive overlay buildSub: bgRuns=%d", bgRuns)
		}
	})

	t.Run("abandoned_spec_dirty_with_zero_vs_dirty_does_not_starve_hidden_background_effect", func(t *testing.T) {
		t.Parallel()
		bgTick := NewState(0)
		var bgRuns int
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  200,
			Height: 140,
			Root: Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = bgTick.Get(cx)
						bgRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 20,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				}).ID("abandoned-vs").Style(vsBoxStyle(80, 40)),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 20,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				}).ID("style-dirty-vs").Style(vsBoxStyle(80, 40)),
			),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		abandonedID, _ := tree.lookupByID("abandoned-vs")
		styleDirtyID, _ := tree.lookupByID("style-dirty-vs")
		abandonedNode := tree.arena.resolve(abandonedID)
		styleDirtyNode := tree.arena.resolve(styleDirtyID)

		// Simulate depth/rounds-exceeded abandoned VS (specDirty=true, vsDirty=0) alongside
		// an unrelated style/layout-dirty VS in a hidden window.
		abandonedNode.virtualCold().specDirty = true
		abandonedNode.virtualCold().vsDirty = 0
		tree.markVirtualScrollDirty(styleDirtyNode, 0, vsDirtyStyleLayout)
		hc.win.hidden = true

		if tree.hasPendingCommitBarrier() {
			t.Fatal("Layer 1c must check only vsDirty&vsDirtyBuild!=0, not abandoned vc.specDirty")
		}
		bgRuns = 0
		bgTick.Set(1)
		hc.app.drainPost()
		if bgRuns != 1 {
			t.Fatalf("background Effect starved by abandoned specDirty: bgRuns=%d, want 1", bgRuns)
		}
	})
}

// Covers VirtualScroll three hard vsDirty invariants, non-VS descendant bubble,
// nested VS scroll offset bubble, resolvePostLayoutLogicalWork early-exit floor,
// FIFO projection failure, restored migration vsDirtyBuild, and Oracle tampering checks.
func TestVirtualScrollDirtyInvariantRoundsExceededAndFIFOFailure(t *testing.T) {
	t.Parallel()
	t.Run("non_vs_descendant_bubble_nested_scroll_bubble_and_oracle_invariants", func(t *testing.T) {
		t.Parallel()
		innerCtrl := NewScrollController()
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 120,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return Column(
						Div().ID("plain-desc").Style(NewStyle().Width(100).Height(20).Build()),
						VirtualScroll(VirtualScrollSpec{
							Axis:       ScrollAxisVertical,
							Controller: innerCtrl,
							ItemCount:  10,
							ItemExtent: 20,
							BuildItem: func(_ *VirtualScrollContext, i int) Element {
								return Div().ID("inner-row-" + strconv.Itoa(i)).Style(NewStyle().Width(80).Height(20).Build())
							},
						}).ID("inner-vs").Style(vsBoxStyle(120, 80)),
					)
				},
			}).ID("outer-vs").Style(vsBoxStyle(200, 140)),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		outerID, _ := tree.lookupByID("outer-vs")
		innerID, _ := tree.lookupByID("inner-vs")
		plainID, _ := tree.lookupByID("plain-desc")
		outerNode := tree.arena.resolve(outerID)
		innerNode := tree.arena.resolve(innerID)
		plainNode := tree.arena.resolve(plainID)

		// 1. Non-VS descendant dirtyPostLayout bubble via absorbVirtualScrollBubble sets vsDirtyStyleLayout.
		tree.markDirty(plainNode, dirtyPostLayout)
		if outerNode.virtualCold().vsDirty&vsDirtyStyleLayout == 0 {
			t.Fatalf("non-VS descendant post-layout bubble missed outer vsDirtyStyleLayout: %#x", outerNode.virtualCold().vsDirty)
		}
		if !tree.hasPendingCommitBarrier() {
			t.Fatal("visible window must enforce Layer 2c barrier for bubbled vsDirtyStyleLayout")
		}
		clearAllPostLayoutDirtyInScope(tree.rootNode(), false)
		if outerNode.virtualCold().vsDirty != 0 {
			t.Fatalf("clearAllPostLayoutDirtyInScope left stale vsDirty=%#x", outerNode.virtualCold().vsDirty)
		}

		// 2. Nested inner VS scroll offset bubble via markScrollOffsetDirty sets outer vsDirtyStyleLayout.
		tree.markScrollOffsetDirty(innerNode)
		if innerNode.virtualCold().vsDirty&vsDirtyStyleLayout == 0 || outerNode.virtualCold().vsDirty&vsDirtyStyleLayout == 0 {
			t.Fatalf("nested VS scroll offset bubble missed vsDirtyStyleLayout: inner=%#x outer=%#x",
				innerNode.virtualCold().vsDirty, outerNode.virtualCold().vsDirty)
		}

		// 3. resolvePostLayoutLogicalWork early-exit floor preserves third invariant on outer VS.
		outerNode.dirty &^= dirtyPostLayout
		outerNode.virtualCold().vsDirty = vsDirtyBuild
		if !resolvePostLayoutLogicalWork(tree, outerNode) {
			t.Fatal("expected resolvePostLayoutLogicalWork to detect dirty inner VS")
		}
		if outerNode.dirty&subDirtyPostLayout != 0 && outerNode.virtualCold().vsDirty == 0 {
			t.Fatal("resolvePostLayoutLogicalWork early return violated subDirtyPostLayout => vsDirty!=0")
		}
		if err := verifyVirtualScrollDirtyInvariants("outer", outerNode, outerNode.virtualCold()); err != nil {
			t.Fatalf("outer VS invariant failed: %v", err)
		}
		hc.Settle()

		// 4. Oracle verifyVirtualScrollDirtyInvariants catches all 3 invariant violations on live & truncated VS.
		origDirty := outerNode.dirty
		origVS := outerNode.virtualCold().vsDirty
		// Violation 1: dirty==0 but vsDirty!=0.
		outerNode.dirty &^= dirtyPostLayout | subDirtyPostLayout
		outerNode.virtualCold().vsDirty = vsDirtyBuild
		if err := verifyVirtualScrollDirtyInvariants("v1", outerNode, outerNode.virtualCold()); err == nil {
			t.Fatal("expected violation 1 error")
		}
		// Violation 2: dirtyPostLayout set but vsDirty==0.
		outerNode.dirty = dirtyPostLayout
		outerNode.virtualCold().vsDirty = 0
		if err := verifyVirtualScrollDirtyInvariants("v2", outerNode, outerNode.virtualCold()); err == nil {
			t.Fatal("expected violation 2 error")
		}
		// Violation 3: subDirtyPostLayout set but vsDirty==0 (including truncated host path).
		outerNode.dirty = subDirtyPostLayout
		outerNode.virtualCold().vsDirty = 0
		if err := verifyVirtualScrollDirtyInvariants("v3", outerNode, outerNode.virtualCold()); err == nil {
			t.Fatal("expected violation 3 error")
		}
		mv := collectOracleTreeView(tree)
		me := mv.entries[mv.order[0]]
		refCopy := *outerNode
		refCold := *outerNode.cold
		refVC := *outerNode.virtualCold()
		refCold.virtual = &refVC
		refCopy.cold = &refCold
		re := me
		re.node = &refCopy
		refCopy.dirty = subDirtyPostLayout
		refVC.vsDirty = vsDirtyStyleLayout
		if err := compareTruncatedVSHost("trunc", tree, tree, me, re, nil, false); err == nil || !strings.Contains(err.Error(), "(main)") {
			t.Fatalf("expected compareTruncatedVSHost main-side invariant error, got %v", err)
		}
		// Violation 3 on ref side: main valid, ref has subDirtyPostLayout!=0 with vsDirty==0.
		outerNode.dirty = subDirtyPostLayout
		outerNode.virtualCold().vsDirty = vsDirtyStyleLayout
		refCopy.dirty = subDirtyPostLayout
		refVC.vsDirty = 0
		if err := compareTruncatedVSHost("trunc", tree, tree, me, re, nil, false); err == nil || !strings.Contains(err.Error(), "(ref)") {
			t.Fatalf("expected compareTruncatedVSHost ref-side invariant error, got %v", err)
		}
		outerNode.dirty = origDirty
		outerNode.virtualCold().vsDirty = origVS

		// 5. FIFO projection failure path (markPostLayoutSubDirtyPath) sets vsDirtyBuild on self and vsDirtyStyleLayout on ancestor.
		markPostLayoutSubDirtyPath(innerNode, nil)
		if innerNode.virtualCold().vsDirty&vsDirtyBuild == 0 {
			t.Fatalf("markPostLayoutSubDirtyPath missed inner vsDirtyBuild: %#x", innerNode.virtualCold().vsDirty)
		}
		if outerNode.virtualCold().vsDirty&vsDirtyStyleLayout == 0 {
			t.Fatalf("markPostLayoutSubDirtyPath missed outer vsDirtyStyleLayout: %#x", outerNode.virtualCold().vsDirty)
		}
		hc.Settle()

		// 6. markRestoredSubtreeReconcileDirty sets specDirty and vsDirtyBuild atomically.
		tree.markRestoredSubtreeReconcileDirty(outerNode)
		if !outerNode.virtualCold().specDirty || outerNode.virtualCold().vsDirty&vsDirtyBuild == 0 {
			t.Fatalf("markRestoredSubtreeReconcileDirty missed vsDirtyBuild: spec=%v vsDirty=%#x",
				outerNode.virtualCold().specDirty, outerNode.virtualCold().vsDirty)
		}
		hc.Settle()
	})

	t.Run("resolve_post_layout_child_needs_run_panic_preserves_vs_dirty_invariants", func(t *testing.T) {
		t.Parallel()
		boomSrc := NewState(0)
		shouldPanic := false
		boomComp := NewComputed(func(rc ReadContext) int {
			v := boomSrc.Get(rc)
			if shouldPanic {
				panic("inner-vs-needs-run-boom")
			}
			return v
		})

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 120,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					return VirtualScroll(VirtualScrollSpec{
						Axis:       ScrollAxisVertical,
						ItemCount:  1,
						ItemExtent: 20,
						BuildItem: func(vc *VirtualScrollContext, _ int) Element {
							return Text(strconv.Itoa(boomComp.Get(vc)))
						},
					}).ID("panic-inner-vs").Style(vsBoxStyle(120, 60))
				},
			}).ID("panic-outer-vs").Style(vsBoxStyle(200, 140)),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		outerID, _ := tree.lookupByID("panic-outer-vs")
		innerID, _ := tree.lookupByID("panic-inner-vs")
		outerNode := tree.arena.resolve(outerID)
		innerNode := tree.arena.resolve(innerID)

		// Dirty boomComp without running a frame so inner rowSub is in computedCheck and
		// calling rowSub.needsRun evaluates boomComp and panics inside child traversal.
		shouldPanic = true
		boomSrc.Set(1)

		// Leave outerNode with only subDirtyPostLayout + vsDirtyBuild (no dirtyPostLayout,
		// no vsDirtyStyleLayout) so premature clearing of vsDirtyBuild before child traversal
		// would leave subDirtyPostLayout != 0 with vsDirty == 0 on panic.
		outerNode.dirty &^= dirtyPostLayout
		outerNode.dirty |= subDirtyPostLayout
		outerNode.virtualCold().vsDirty = vsDirtyBuild
		innerNode.dirty &^= dirtyPostLayout
		innerNode.dirty |= subDirtyPostLayout
		innerNode.virtualCold().vsDirty = vsDirtyBuild

		var caught any
		func() {
			defer func() { caught = recover() }()
			_ = resolvePostLayoutLogicalWork(tree, outerNode)
		}()
		if caught != "inner-vs-needs-run-boom" {
			t.Fatalf("caught = %v, want inner-vs-needs-run-boom", caught)
		}
		if outerNode.virtualCold().vsDirty&vsDirtyBuild == 0 {
			t.Fatalf("outer vsDirtyBuild was prematurely cleared before child panic: vsDirty=%#x",
				outerNode.virtualCold().vsDirty)
		}
		if err := verifyVirtualScrollDirtyInvariants("outer-after-panic", outerNode, outerNode.virtualCold()); err != nil {
			t.Fatalf("outer VS invariant violated after child needsRun panic: %v", err)
		}
		if err := verifyVirtualScrollDirtyInvariants("inner-after-panic", innerNode, innerNode.virtualCold()); err != nil {
			t.Fatalf("inner VS invariant violated after child needsRun panic: %v", err)
		}

		shouldPanic = false
		hc.Settle()
	})
}

// Covers end-to-end Zero-Tear controlled ColorPicker-style component updating State + Theme +
// WithEnvironment + propsSlot in one frame with single consistent Effect execution.
func TestColorPickerControlledEffectZeroTear(t *testing.T) {
	t.Parallel()
	type hsv struct{ h, s, v int }
	paletteKey := NewEnvironmentKey("light-palette")
	colorState := NewState(hsv{10, 50, 80})
	useDark := NewState(false)
	type observation struct {
		prop    hsv
		ext     hsv
		palette string
		dark    bool
	}
	var seen []observation

	hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			cur := colorState.Get(cx)
			dark := useDark.Get(cx)
			th := LightTheme()
			pal := "light-palette"
			if dark {
				th = DarkTheme()
				pal = "dark-palette"
			}
			return WithTheme(th,
				WithEnvironment(paletteKey, pal,
					MountWith(cur, func(ic *InitContext, prop ReadSource[hsv]) *barrierProbeComp {
						Effect(ic, func(ecx *Cx) func() {
							seen = append(seen, observation{
								prop:    prop.Get(ecx),
								ext:     colorState.Get(ecx),
								palette: ReadEnvironment(ecx, paletteKey),
								dark:    *ecx.Theme() == *DarkTheme(),
							})
							return nil
						})
						return &barrierProbeComp{
							build: func(bcx *Cx) Element {
								p := prop.Get(bcx)
								return Text(strconv.Itoa(p.h) + ":" + ReadEnvironment(bcx, paletteKey))
							},
						}
					}),
				),
			)
		}),
	})
	defer hc.Close()
	seen = nil

	hc.app.Batch(func() {
		colorState.Set(hsv{240, 90, 100})
		useDark.Set(true)
	})
	hc.Settle()

	if len(seen) != 1 {
		t.Fatalf("expected single tear-free Effect run, got %d: %+v", len(seen), seen)
	}
	want := observation{prop: hsv{240, 90, 100}, ext: hsv{240, 90, 100}, palette: "dark-palette", dark: true}
	if seen[0] != want {
		t.Fatalf("Effect observed torn state %+v, want %+v", seen[0], want)
	}
}

// Covers failed-frame rollback across all 9 reactive primitives: propsSlot, WithEnvironment (+ parent relink),
// WithTheme, Computed (fn panic cache retention + ownerApp revert + ABA), cold/unbound Selector (stack pre-capture
// + attachBucket), ReadTracker (Replace/Track/mergeDeps/Reset/pull), Animated (AnimateTo/Keyframes/Loop/OnSettled +
// settle timer cancel/reschedule), resourceSourceSub, and cross-window/unbound Effect multi-tree compaction.
func TestFailedFrameRollbackAllReactivePrimitives(t *testing.T) {
	t.Parallel()
	t.Run("env_theme_computed_selector_tracker_animated_resource_and_cross_window_effects", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		envA := NewEnvironmentKey("default-a")
		envB := NewEnvironmentKey("default-b")
		phase := NewState(0)
		compEvalCount := 0
		var compSrc ReadSource[int]
		var cachedComp *Computed[int]
		coldSelSrc := NewState(0)
		coldSel := NewSelector(func(rc ReadContext) int { return coldSelSrc.Get(rc) })
		unboundComp := NewComputed(func(rc ReadContext) int {
			if phase.Get(rc) == 1 {
				panic("unbound-comp-boom")
			}
			return phase.Get(rc) * 10
		})
		tracker := NewReadTracker()
		unboundTracker := NewReadTracker()
		animMove := &Animated[float32]{}
		animKeyframes := &Animated[float32]{}
		animLoop := &Animated[float32]{}
		settleFired := 0

		// Sibling window with a mounted Effect that subscribes to a shared State touched indirectly,
		// plus an unbound Effect whose state is touched during the failing frame.
		otherEffRuns := 0
		unboundEffRuns := 0
		sharedCrossSrc := NewState(0)
		otherHC := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			App:    app,
			Width:  100,
			Height: 60,
			Root: Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					_ = sharedCrossSrc.Get(cx)
					otherEffRuns++
					return nil
				})
				return &barrierProbeComp{}
			}),
		})
		defer otherHC.Close()
		unboundSlot := &componentSlot{}
		unboundEffH := Effect(newCx(app).withScope(unboundSlot), func(cx *Cx) func() {
			_ = sharedCrossSrc.Get(cx)
			unboundEffRuns++
			return nil
		})
		unboundSlot.commitMount(newCx(app))
		defer unboundEffH.Dispose()

		var resSub *resourceSourceSub
		var envEffRuns int
		var themeEffRuns int
		var propComp *propsSlot[int]

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                220,
			Height:               140,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				p := phase.Get(cx)
				th := LightTheme()
				envVal := "a-0"
				if p == 1 {
					th = DarkTheme()
					envVal = "a-1"
				}
				inner := MountWith(p, func(ic *InitContext, prop ReadSource[int]) *barrierProbeComp {
					compSrc = prop
					propComp = prop.(*propsSlot[int])
					cachedComp = NewComputed(func(rc ReadContext) int {
						compEvalCount++
						v := prop.Get(rc)
						if v == 1 {
							panic("cached-comp-fn-boom")
						}
						return v + 100
					})
					Effect(ic, func(ecx *Cx) func() {
						_ = ReadEnvironment(ecx, envA)
						envEffRuns++
						return nil
					})
					Effect(ic, func(ecx *Cx) func() {
						_ = ecx.Theme()
						themeEffRuns++
						return nil
					})
					return &barrierProbeComp{
						build: func(bcx *Cx) Element {
							cur := prop.Get(bcx)
							_ = ReadEnvironment(bcx, envA)
							_ = bcx.Theme()
							if cur == 0 {
								tracker.Replace(bcx, func(rc ReadContext) { _ = prop.Get(rc) })
								animMove.AnimateTo(bcx, 10, Timing{duration: 100 * time.Millisecond})
								animMove.OnSettled(func(*Cx) { settleFired++ })
								animKeyframes.AnimateTo(bcx, 5, Timing{})
								animLoop.Loop(bcx, Timing{duration: 50 * time.Millisecond}, 1, 2)
							}
							if cur == 1 {
								// Exercise all 9 primitives during the failing frame before panicking.
								_ = coldSel.Is(bcx, 0)
								tracker.Track(bcx, func(rc ReadContext) { _ = coldSelSrc.Get(rc) })
								tracker.Reset()
								unboundTracker.Reset()
								animMove.AnimateTo(bcx, 99, Timing{duration: 200 * time.Millisecond})
								animMove.OnSettled(func(*Cx) { settleFired += 100 })
								animKeyframes.Keyframes(bcx, Timing{duration: 80 * time.Millisecond}, 1, 2, 3)
								animLoop.Loop(bcx, Timing{duration: 40 * time.Millisecond}, 9, 8)
								if resSub != nil {
									resSub.markDirtyOrCheck(true)
								}
								// Trigger cross-window & unbound effect state recording inside active tx.
								if otherTree := otherHC.win.pipeline.tree; otherTree != nil {
									otherEffNode := otherTree.rootNode().cold.comp.effects[0]
									otherEffNode.onInvalidate(&notifyPass{app: app}, true)
								}
								unboundEffH.node.onInvalidate(&notifyPass{app: app}, true)
								// Trigger cachedComp fn panic + unboundComp fn panic (caught locally, then sibling panics).
								func() {
									defer func() { _ = recover() }()
									_ = cachedComp.Get(bcx)
								}()
								func() {
									defer func() { _ = recover() }()
									_ = unboundComp.Get(bcx)
								}()
								panic("failing-frame-boom")
							}
							return Text(strconv.Itoa(cur))
						},
					}
				})
				if p == 1 {
					return WithTheme(th, WithEnvironment(envB, "b-1", WithEnvironment(envA, envVal, inner)))
				}
				return WithTheme(th, WithEnvironment(envA, envVal, inner))
			}),
		})
		defer hc.Close()
		hc.Settle()

		// Prime cachedComp in idle phase so it is Clean + hasValue=true before the failing frame.
		if got := cachedComp.Peek(); got != 100 {
			t.Fatalf("primed cachedComp = %d, want 100", got)
		}
		// Prepare a live resourceSourceSub to verify rollback restoration.
		resSub = &resourceSourceSub{app: app, state: computedClean, queued: false}

		// Record pre-failure baselines.
		evalsBefore := compEvalCount
		envRunsBefore := envEffRuns
		themeRunsBefore := themeEffRuns
		otherRunsBefore := otherEffRuns
		unboundRunsBefore := unboundEffRuns
		prevTrackerVer := tracker.version
		prevTrackerDeps := len(tracker.deps)
		prevAnimMoveTarget := animMove.targetRaw
		prevAnimMoveGen := animMove.settleGen
		prevAnimKFTarget := animKeyframes.targetRaw
		prevAnimLoopTarget := animLoop.targetRaw
		if prevAnimMoveGen == 0 {
			t.Fatal("expected initial animMove settle timer to be armed")
		}

		// Trigger failing frame -> pre-PONR unwind rolls back all 9 primitives.
		phase.Set(1)
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		if caught != "failing-frame-boom" {
			t.Fatalf("caught = %v, want failing-frame-boom", caught)
		}

		// Verify every primitive rolled back cleanly.
		if propComp.Peek() != 0 {
			t.Fatalf("propsSlot leaked %d, want 0", propComp.Peek())
		}
		if coldSel.sel.core.ownerApp != nil || coldSel.sel.core.hasValue || coldSel.hasBroadcast {
			t.Fatalf("cold Selector leaked state after rollback: owner=%v hasVal=%v hasBcast=%v",
				coldSel.sel.core.ownerApp, coldSel.sel.core.hasValue, coldSel.hasBroadcast)
		}
		if unboundComp.core.ownerApp != nil || unboundComp.core.hasValue {
			t.Fatalf("unbound Computed leaked ownerApp/hasValue after fn panic rollback: owner=%v hasVal=%v",
				unboundComp.core.ownerApp, unboundComp.core.hasValue)
		}
		// cachedComp retained pre-frame cache without recomputing fn!
		evalsAfterFail := compEvalCount
		if got := cachedComp.Peek(); got != 100 || compEvalCount != evalsAfterFail {
			t.Fatalf("cachedComp after rollback = %d (evals %d->%d), want cached 100 with 0 recompute",
				got, evalsAfterFail, compEvalCount)
		}
		if evalsAfterFail != evalsBefore+1 {
			t.Fatalf("expected exactly 1 failed-frame eval before rollback, got %d->%d", evalsBefore, evalsAfterFail)
		}
		if tracker.version != prevTrackerVer || len(tracker.deps) != prevTrackerDeps {
			t.Fatalf("ReadTracker leaked after rollback: ver=%d/%d deps=%d/%d",
				tracker.version, prevTrackerVer, len(tracker.deps), prevTrackerDeps)
		}
		if animMove.targetRaw != prevAnimMoveTarget || animMove.settleGen == 0 {
			t.Fatalf("Animated.AnimateTo/OnSettled leaked after rollback: target=%v gen=%d",
				animMove.targetRaw, animMove.settleGen)
		}
		if animKeyframes.targetRaw != prevAnimKFTarget || len(animKeyframes.keysRaw) != 0 {
			t.Fatalf("Animated.Keyframes leaked after rollback: target=%v keys=%v", animKeyframes.targetRaw, animKeyframes.keysRaw)
		}
		if animLoop.targetRaw != prevAnimLoopTarget || !animLoop.loop {
			t.Fatalf("Animated.Loop leaked after rollback: target=%v loop=%v", animLoop.targetRaw, animLoop.loop)
		}
		if resSub.state != computedClean || resSub.queued {
			t.Fatalf("resourceSourceSub leaked after rollback: state=%v queued=%v", resSub.state, resSub.queued)
		}
		// Zero spurious Effect wakes on env/theme/cross-window/unbound effects.
		app.drainPost()
		if envEffRuns != envRunsBefore || themeEffRuns != themeRunsBefore ||
			otherEffRuns != otherRunsBefore || unboundEffRuns != unboundRunsBefore {
			t.Fatalf("spurious Effect wake after rollback: env=%d->%d theme=%d->%d other=%d->%d unbound=%d->%d",
				envRunsBefore, envEffRuns, themeRunsBefore, themeEffRuns,
				otherRunsBefore, otherEffRuns, unboundRunsBefore, unboundEffRuns)
		}
		_ = compSrc

		// Recover back to phase 0, then verify restored settle timer fires original callback (not rolled-back +100).
		phase.Set(0)
		hc.Advance(150 * time.Millisecond)
		if settleFired != 1 {
			t.Fatalf("restored Animated settle timer fired=%d, want 1 (rolled-back callback must not run)", settleFired)
		}
		hc.Settle()
	})

	t.Run("hot_selector_invalidate_then_pull_rollback_and_large_tracker_dep_index_restore", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()

		// 1. Hot Selector subscribed to propsSlot: invalidation records selectorCore first,
		//    then pull upgrades the entry with value snap; rollback compacts pendingSel and
		//    notifies active buckets silently without waking Effects.
		phase := NewState(0)
		shadowEnvKey := NewEnvironmentKey("ancestor-default")
		var hotSel *Selector[int]
		var propSlotRef *propsSlot[int]
		var hotSelEffRuns int
		var subEnvBuilds int

		// 2. ReadTracker with > linearDepCap (10) deps: pull/Reset rollback rebuilds depIndex map.
		const manyDeps = linearDepCap + 2
		manyStates := make([]*State[int], manyDeps)
		for i := range manyDeps {
			manyStates[i] = NewState(i)
		}
		bigTracker := NewReadTracker()

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			App:                  app,
			Width:                180,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: WithEnvironment(shadowEnvKey, "anc-val",
				Func(func(cx *Cx) Element {
					p := phase.Get(cx)
					child := MountWith(p, func(ic *InitContext, prop ReadSource[int]) *barrierProbeComp {
						propSlotRef = prop.(*propsSlot[int])
						hotSel = NewSelector(func(rc ReadContext) int { return prop.Get(rc) })
						Effect(ic, func(ecx *Cx) func() {
							_ = hotSel.Is(ecx, 0)
							hotSelEffRuns++
							return nil
						})
						return &barrierProbeComp{
							build: func(bcx *Cx) Element {
								if !bcx.app.isVerifyReadOnly() {
									subEnvBuilds++
								}
								_ = ReadEnvironment(bcx, shadowEnvKey)
								_ = bcx.Theme()
								_ = hotSel.Is(bcx, 0)
								if prop.Get(bcx) == 1 {
									// Pull bigTracker after mutating state, then reset, then panic.
									_ = bigTracker.Version(bcx)
									bigTracker.Reset()
									panic("hot-sel-tracker-boom")
								}
								return Text("ok")
							},
						}
					})
					if p == 1 {
						// Shadow ancestor env and theme on child during failing frame.
						return WithTheme(DarkTheme(), WithEnvironment(shadowEnvKey, "shadowed", child))
					}
					return child
				}),
			),
		})
		defer hc.Close()
		bigTracker.Replace(newCx(app), func(rc ReadContext) {
			for _, st := range manyStates {
				_ = st.Get(rc)
			}
		})
		hc.Settle()

		// Bump one dep in bigTracker so bigTracker.Version(bcx) inside failing frame enters pull->changed path.
		manyStates[0].Set(99)
		effBefore := hotSelEffRuns
		phase.Set(1)
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		if caught != "hot-sel-tracker-boom" {
			t.Fatalf("caught = %v, want hot-sel-tracker-boom", caught)
		}
		if propSlotRef.Peek() != 0 || hotSel.activeKey != 0 || hotSel.sel.queued || len(app.pendingSel) != 0 {
			t.Fatalf("hot Selector rollback leaked state: prop=%d key=%d queued=%v pendingSel=%d",
				propSlotRef.Peek(), hotSel.activeKey, hotSel.sel.queued, len(app.pendingSel))
		}
		if len(bigTracker.deps) != manyDeps || bigTracker.depIndex == nil || len(bigTracker.depIndex) != manyDeps {
			t.Fatalf("big ReadTracker depIndex not rebuilt on rollback: deps=%d idx=%d",
				len(bigTracker.deps), len(bigTracker.depIndex))
		}
		app.drainPost()
		if hotSelEffRuns != effBefore {
			t.Fatalf("rollback woke hot Selector Effect: %d -> %d", effBefore, hotSelEffRuns)
		}
		phase.Set(0)
		hc.Settle()
	})

	t.Run("cold_selector_first_bind_during_eval_and_run_present_stages_with_restart_rollback", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		src := NewState(1)
		// Cold unbound Selector evaluated via ReadTracker.Replace inside active frame tx.
		coldSel := NewSelector(func(rc ReadContext) int { return src.Get(rc) })
		rt := NewReadTracker()

		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		// Exercise runPresentStagesWithRestart rollback path on pre-PONR panic via beforePaintNode.
		pipe.runSyncFrame(Text("paint-host"), 100, 80, 1)
		st := presentRestartState{
			forceStyleAndLayout: true,
			width:               100,
			height:              80,
			scale:               1,
			baseTheme:           app.Theme(),
			baseDir:             LayoutDirectionLeftToRight,
		}
		tree.beforePaintNode = func(*scene.Scene, *RenderNode) {
			rt.Replace(newCx(app), func(trc ReadContext) {
				_ = coldSel.Is(trc, 1)
			})
			panic("present-stage-boom")
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			tree.markDirty(tree.rootNode(), dirtyPaint)
			pipe.runPresentStagesWithRestart(&st)
		}()
		tree.beforePaintNode = nil
		if caught != "present-stage-boom" {
			t.Fatalf("caught = %v, want present-stage-boom", caught)
		}
		if coldSel.sel.core.ownerApp != nil || coldSel.sel.core.hasValue || coldSel.hasBroadcast || coldSel.sel.activeSubs != 0 {
			t.Fatalf("cold Selector leaked after present-stage rollback: owner=%v hasVal=%v hasBcast=%v subs=%d",
				coldSel.sel.core.ownerApp, coldSel.sel.core.hasValue, coldSel.hasBroadcast, coldSel.sel.activeSubs)
		}
		if rt.ownerApp != nil || len(rt.deps) != 0 {
			t.Fatalf("ReadTracker leaked after present-stage rollback: owner=%v deps=%d", rt.ownerApp, len(rt.deps))
		}
	})

	t.Run("cold_animated_invalid_target_early_return_rolls_back_owner_app", func(t *testing.T) {
		t.Parallel()
		trigger := NewState(false)
		animToNaN := &Animated[float32]{}
		animKeyframesInf := &Animated[float32]{}
		animLoopNaN := &Animated[float32]{}

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  140,
			Height: 80,
			Root: Func(func(cx *Cx) Element {
				if trigger.Get(cx) {
					animToNaN.AnimateTo(cx, float32(math.NaN()), Timing{})
					animKeyframesInf.Keyframes(cx, Timing{}, 1, float32(math.Inf(1)))
					animLoopNaN.Loop(cx, Timing{}, 0, float32(math.NaN()))
				}
				return Div()
			}),
		})
		defer hc.Close()
		hc.Settle()

		pipe := hc.win.pipeline
		trigger.Set(true)
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("animated-invalid-target-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "animated-invalid-target-boom" {
			t.Fatalf("caught = %v, want animated-invalid-target-boom", caught)
		}
		if animToNaN.src.ownerApp != nil {
			t.Fatalf("AnimateTo(NaN) leaked ownerApp on pre-PONR rollback: %v", animToNaN.src.ownerApp)
		}
		if animKeyframesInf.src.ownerApp != nil {
			t.Fatalf("Keyframes(Inf) leaked ownerApp on pre-PONR rollback: %v", animKeyframesInf.src.ownerApp)
		}
		if animLoopNaN.src.ownerApp != nil {
			t.Fatalf("Loop(NaN) leaked ownerApp on pre-PONR rollback: %v", animLoopNaN.src.ownerApp)
		}

		// Verify rolled-back cold Animated instances can cleanly bind to another App.
		otherApp := NewApp()
		defer otherApp.closeApp()
		otherCx := newCx(otherApp)
		otherApp.withPhase(phaseBuild, func() {
			animToNaN.AnimateTo(otherCx, 5, Timing{})
			animKeyframesInf.Keyframes(otherCx, Timing{}, 1, 2)
			animLoopNaN.Loop(otherCx, Timing{}, 1, 2)
		})
		if animToNaN.src.ownerApp != otherApp || animKeyframesInf.src.ownerApp != otherApp || animLoopNaN.src.ownerApp != otherApp {
			t.Fatal("rolled-back cold Animated instances failed to bind to another App")
		}
		trigger.Set(false)
		hc.Settle()
	})
}

// Covers nodeSubLog dependency set and Selector bucket topology rollback:
// branch switch [P,X]->[Y,coldSel], hot Selector bucket swap zero wasZero thrash,
// commitRecordMergeOnPanic rollback, and dead orphan subscriber non-resurrection.
func TestFailedFrameRollbackNodeSubscriberDepsAndSelectorBuckets(t *testing.T) {
	t.Parallel()
	t.Run("branch_switch_and_cold_hot_selector_buckets_restore_cleanly", func(t *testing.T) {
		t.Parallel()
		toggle := NewState(false)
		stateX := NewState(10)
		stateY := NewState(20)
		coldSelSrc := NewState(1)
		coldSel := NewSelector(func(rc ReadContext) int { return coldSelSrc.Get(rc) })
		hotSelSrc := NewState(1)
		hotSel := NewSelector(func(rc ReadContext) int { return hotSelSrc.Get(rc) })
		buildsA := 0
		lastSeenX := 0

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                200,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				// Keep hotSel active across the frame with a second bucket reader or swap on A itself.
				MountWith(0, func(_ *InitContext, _ ReadSource[int]) *barrierProbeComp {
					return &barrierProbeComp{
						build: func(cx *Cx) Element {
							if !cx.app.isVerifyReadOnly() {
								buildsA++
							}
							if !toggle.Get(cx) {
								v := stateX.Get(cx)
								if !cx.app.isVerifyReadOnly() {
									lastSeenX = v
								}
								_ = hotSel.Is(cx, 1)
								return Text("A-old:" + strconv.Itoa(v))
							}
							_ = stateY.Get(cx)
							_ = coldSel.Is(cx, 1)
							_ = hotSel.Is(cx, 2)
							return Text("A-new")
						},
					}
				}),
				Func(func(cx *Cx) Element {
					if toggle.Get(cx) {
						panic("sibling-b-boom")
					}
					return Text("B-ok")
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		if coldSel.sel.activeSubs != 0 || coldSel.sel.core.active {
			t.Fatalf("coldSel should start inactive: subs=%d active=%v", coldSel.sel.activeSubs, coldSel.sel.core.active)
		}
		if hotSel.sel.activeSubs != 1 || !hotSel.sel.core.active {
			t.Fatalf("hotSel should start active with 1 sub: subs=%d active=%v", hotSel.sel.activeSubs, hotSel.sel.core.active)
		}

		// Failing frame: A commits branch [Y, coldSel(1), hotSel(2)], then sibling B panics.
		toggle.Set(true)
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		if caught != "sibling-b-boom" {
			t.Fatalf("caught = %v, want sibling-b-boom", caught)
		}

		// Cold Selector bucket added by failed frame must be fully detached (activeSubs==0, active==false).
		if coldSel.sel.activeSubs != 0 || coldSel.sel.core.active {
			t.Fatalf("coldSel leaked bucket after nodeSubLog rollback: subs=%d active=%v",
				coldSel.sel.activeSubs, coldSel.sel.core.active)
		}
		// Hot Selector bucket must stay active on bucket(1) with bucket(2) detached.
		if hotSel.sel.activeSubs != 1 || !hotSel.sel.core.active || hotSel.lookupBucketNormalized(2, false) != nil {
			t.Fatalf("hotSel bucket topology corrupt after rollback: subs=%d active=%v b2=%v",
				hotSel.sel.activeSubs, hotSel.sel.core.active, hotSel.lookupBucketNormalized(2, false))
		}

		// Recovery frame back to toggle=false, then mutate stateX: A MUST still wake!
		toggle.Set(false)
		hc.Settle()
		buildsBeforeX := buildsA
		stateX.Set(99)
		hc.Settle()
		if buildsA <= buildsBeforeX || lastSeenX != 99 {
			t.Fatalf("A lost stateX subscription after rollback: builds=%d->%d lastSeenX=%d",
				buildsBeforeX, buildsA, lastSeenX)
		}
	})

	t.Run("merge_on_panic_and_dead_orphan_subscriber_rollback", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		depOld := NewState(1)
		depNew := NewState(2)
		depOrphan := NewState(3)

		// Live subscriber merging a new dep on panic.
		rootNode := tree.rootNode()
		liveSub := &nodeSubscriber{tree: tree, nodeID: rootNode.id, kind: subReconcile, state: computedClean}
		rootNode.ensureCold().buildSub = liveSub
		rec := liveSub.beginRecord()
		rec.record(&depOld.src)
		liveSub.commitRecord()

		// Orphan dead node subscriber that records deps during the failing frame.
		orphanNode := tree.arena.alloc()
		orphanNode.kind = kindFunc
		orphanSub := &nodeSubscriber{tree: tree, nodeID: orphanNode.id, kind: subReconcile, state: computedClean}
		orphanNode.ensureCold().buildSub = orphanSub

		tree.beginFrameReactiveTx()
		rec2 := liveSub.beginRecord()
		rec2.record(&depNew.src)
		liveSub.commitRecordMergeOnPanic()

		recOrphan := orphanSub.beginRecord()
		recOrphan.record(&depOrphan.src)
		orphanSub.commitRecord()
		// Kill orphan before rollback so isLiveTrackedNodeSub returns false.
		markNodeDead(tree, orphanNode)

		tree.rollbackFrameReactiveTx()
		if len(liveSub.deps) != 1 || liveSub.deps[0].dep != &depOld.src {
			t.Fatalf("commitRecordMergeOnPanic not rolled back: deps=%v", liveSub.deps)
		}
		if depNew.src.subs.len() != 0 {
			t.Fatalf("depNew leaked subscriber after merge-on-panic rollback: subs=%d", depNew.src.subs.len())
		}
		if len(orphanSub.deps) != 0 || depOrphan.src.subs.len() != 0 {
			t.Fatalf("dead orphan subscriber resurrected deps: orphanDeps=%d depSubs=%d",
				len(orphanSub.deps), depOrphan.src.subs.len())
		}
	})
}

// Covers nested ErrorBoundary (inner catch + outer success preserving Computed recompute contract,
// inner catch + outer failure rolling back), plus VirtualScroll row and Overlay content panic rollback.
func TestFailedFrameRollbackNestedBoundaryVirtualScrollAndOverlay(t *testing.T) {
	t.Parallel()
	t.Run("inner_boundary_recovery_preserves_computed_recompute_on_commit", func(t *testing.T) {
		t.Parallel()
		src := NewState(1)
		failComp := NewState(false)
		compRuns := 0
		comp := NewComputed(func(rc ReadContext) int {
			compRuns++
			v := src.Get(rc)
			if failComp.Get(rc) {
				panic("inner-comp-boom")
			}
			return v * 10
		})

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                180,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					return Text(strconv.Itoa(comp.Get(cx)))
				},
				func(error, func()) Element { return Text("inner-fb") },
			),
		})
		defer hc.Close()
		hc.Settle()

		// Trigger Computed panic caught by inner ErrorBoundary -> frame commits cleanly,
		// and Computed must stay recomputable (not stuck returning stale cached value 10).
		hc.app.Batch(func() {
			src.Set(2)
			failComp.Set(true)
		})
		hc.Settle()

		failComp.Set(false)
		hc.Settle()
		if got := comp.Peek(); got != 20 {
			t.Fatalf("Computed after ErrorBoundary recovery = %d, want 20", got)
		}
	})

	t.Run("virtual_scroll_row_and_overlay_mutations_roll_back_on_uncaught_frame_panic", func(t *testing.T) {
		t.Parallel()
		trigger := NewState(false)
		vsTracker := NewReadTracker()
		ovTracker := NewReadTracker()
		ovSrc := NewState(1)
		vsSrc := NewState(1)

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               160,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 24,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						if trigger.Get(vc) {
							vsTracker.Track(vc, func(rc ReadContext) { _ = vsSrc.Get(rc) })
						}
						return Text("vs-row")
					},
				}).Style(vsBoxStyle(120, 40)),
				Overlay(OverlaySpec{
					Position: &Point{X: 10, Y: 50},
					Content: func(cx *Cx) Element {
						if trigger.Get(cx) {
							ovTracker.Track(cx, func(rc ReadContext) { _ = ovSrc.Get(rc) })
						}
						return Text("ov-body")
					},
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		pipe := hc.win.pipeline
		trigger.Set(true)
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("vs-ov-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "vs-ov-pre-ponr-boom" {
			t.Fatalf("caught = %v, want vs-ov-pre-ponr-boom", caught)
		}
		if len(vsTracker.deps) != 0 || len(ovTracker.deps) != 0 {
			t.Fatalf("VS/Overlay ReadTrackers leaked deps on pre-PONR rollback: vs=%d ov=%d",
				len(vsTracker.deps), len(ovTracker.deps))
		}
		trigger.Set(false)
		hc.Settle()
	})

	t.Run("zero_dep_virtual_scroll_row_props_env_theme_rollback_recovers_on_next_frame", func(t *testing.T) {
		t.Parallel()
		envKey := NewEnvironmentKey("vs-zero-dep-env")
		gen := 1
		buildItemCalls := 0
		var observedProp int
		var observedEnv string
		var observedDark bool
		var childPropsSlot *propsSlot[int]

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               120,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: VirtualScroll(VirtualScrollSpec{
				Axis:       ScrollAxisVertical,
				ItemCount:  1,
				ItemExtent: 40,
				BuildItem: func(_ *VirtualScrollContext, _ int) Element {
					// Zero reactive dependencies: reads only external Go state.
					buildItemCalls++
					th := LightTheme()
					envVal := "v1"
					if gen == 2 {
						th = DarkTheme()
						envVal = "v2"
					}
					return WithTheme(th,
						WithEnvironment(envKey, envVal,
							MountWith(gen, func(_ *InitContext, props ReadSource[int]) *barrierProbeComp {
								if ps, ok := props.(*propsSlot[int]); ok {
									childPropsSlot = ps
								}
								return &barrierProbeComp{
									build: func(cx *Cx) Element {
										p := props.Get(cx)
										e := ReadEnvironment(cx, envKey)
										dark := *cx.Theme() == *DarkTheme()
										if !cx.app.isVerifyReadOnly() {
											observedProp = p
											observedEnv = e
											observedDark = dark
										}
										return Text(strconv.Itoa(p) + ":" + e)
									},
								}
							}),
						),
					)
				},
			}).ID("zero-dep-vs").Style(vsBoxStyle(200, 80)),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		vsID, err := tree.lookupByID("zero-dep-vs")
		if err != nil {
			t.Fatalf("zero-dep-vs node not found: %v", err)
		}
		vsNode := tree.arena.resolve(vsID)
		vc := vsNode.virtualCold()
		if len(vc.mountedRows) != 1 || vc.mountedRows[0].rowSub == nil {
			t.Fatalf("expected 1 mounted row with rowSub, got %+v", vc.mountedRows)
		}
		if len(vc.mountedRows[0].rowSub.deps) != 0 {
			t.Fatalf("expected 0-dep virtual scroll row, got %d deps", len(vc.mountedRows[0].rowSub.deps))
		}
		if observedProp != 1 || observedEnv != "v1" || observedDark {
			t.Fatalf("initial row observation = (%d, %q, dark=%v), want (1, v1, false)",
				observedProp, observedEnv, observedDark)
		}

		// Mutate external gen=2 and dirty the VS container so commitVirtualScrollStep1 rebuilds
		// the 0-dep row (hitting sameDepSet==true) and updates propsSlot/WithEnvironment/WithTheme,
		// then panic pre-PONR after commitVirtualScrollStep1 has already cleared specDirty.
		gen = 2
		vc.specDirty = true
		tree.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)

		pipe := hc.win.pipeline
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("vs-zero-dep-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "vs-zero-dep-pre-ponr-boom" {
			t.Fatalf("caught = %v, want vs-zero-dep-pre-ponr-boom", caught)
		}
		if childPropsSlot == nil || childPropsSlot.Peek() != 1 {
			t.Fatalf("propsSlot was not rolled back to 1: %v", childPropsSlot)
		}
		if vc.mountedRows[0].rowSub.state != computedDirty {
			t.Fatalf("0-dep rowSub was not marked computedDirty on rollback: state=%v", vc.mountedRows[0].rowSub.state)
		}
		if vc.vsDirty&vsDirtyBuild == 0 || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("VS container not dirty for recovery rebuild: vsDirty=%#x dirty=%#x", vc.vsDirty, vsNode.dirty)
		}

		// Recovery frame without touching specDirty or DataVersion: BuildItem must re-run
		// and refresh propsSlot, WithEnvironment, and WithTheme cleanly.
		callsBeforeRecovery := buildItemCalls
		hc.Settle()
		if buildItemCalls <= callsBeforeRecovery {
			t.Fatalf("recovery frame did not re-run 0-dep BuildItem: calls %d -> %d", callsBeforeRecovery, buildItemCalls)
		}
		if observedProp != 2 || observedEnv != "v2" || !observedDark {
			t.Fatalf("recovery row observation = (%d, %q, dark=%v), want (2, v2, true)",
				observedProp, observedEnv, observedDark)
		}

		// Also verify markVirtualScrollRowOwnerDirty fallback when rowNodeID is not in mountedRows.
		vc.specDirty = false
		vsNode.dirty &^= dirtyPostLayout | subDirtyPostLayout
		vc.vsDirty = 0
		tree.markVirtualScrollRowOwnerDirty(vsNode, NodeID(999999))
		if !vc.specDirty || vc.vsDirty&vsDirtyBuild == 0 || vsNode.dirty&dirtyPostLayout == 0 {
			t.Fatalf("markVirtualScrollRowOwnerDirty fallback failed: specDirty=%v vsDirty=%#x dirty=%#x",
				vc.specDirty, vc.vsDirty, vsNode.dirty)
		}
		hc.Settle()
	})

	t.Run("same_dep_caller_declarative_animated_and_tracker_rollback_recovers_on_next_frame", func(t *testing.T) {
		t.Parallel()
		phase := NewState(0)
		depA := NewState(1)
		depB := NewState(2)
		anim := &Animated[float32]{}
		rt := NewReadTracker()

		callerBuilds := 0
		var observedAnim float32
		var observedTrackerVer uint64

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                180,
			Height:               100,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				// Caller reads only phase (sameDepSet==true across phase 0->1) and declaratively
				// writes anim and rt without ever reading anim or rt itself.
				Func(func(cx *Cx) Element {
					p := phase.Get(cx)
					if !cx.app.isVerifyReadOnly() {
						callerBuilds++
					}
					if p == 0 {
						anim.AnimateTo(cx, 10, Timing{duration: -1})
						rt.Replace(cx, func(rc ReadContext) { _ = depA.Get(rc) })
					} else {
						anim.AnimateTo(cx, 90, Timing{duration: -1})
						rt.Replace(cx, func(rc ReadContext) { _ = depB.Get(rc) })
					}
					return Div()
				}),
				// Separate Observer reads anim and rt.
				Func(func(cx *Cx) Element {
					v := anim.Value(cx)
					ver := rt.Version(cx)
					if !cx.app.isVerifyReadOnly() {
						observedAnim = v
						observedTrackerVer = ver
					}
					return Text(strconv.Itoa(int(v)) + ":" + strconv.FormatUint(ver, 10))
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		if observedAnim != 10 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("initial state mismatch: anim=%v depASubs=%d depBSubs=%d",
				observedAnim, depA.src.subs.len(), depB.src.subs.len())
		}
		verBefore := observedTrackerVer
		callerNode := hc.win.pipeline.tree.rootNode().children[0]

		// Trigger phase=1 so Caller runs with identical dep set [phase], mutates anim and rt,
		// and then hits pre-PONR panic.
		phase.Set(1)
		pipe := hc.win.pipeline
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("same-dep-caller-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "same-dep-caller-pre-ponr-boom" {
			t.Fatalf("caught = %v, want same-dep-caller-pre-ponr-boom", caught)
		}
		if anim.targetRaw != 10 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("rollback failed to restore anim/rt: target=%v depASubs=%d depBSubs=%d",
				anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		if callerNode.cold == nil || callerNode.cold.buildSub == nil || callerNode.cold.buildSub.state != computedDirty {
			t.Fatal("sameDepSet caller buildSub was not marked computedDirty on rollback")
		}

		// Recovery frame without touching phase: Caller must re-run and drive anim=90 & rt->depB.
		buildsBefore := callerBuilds
		hc.Settle()
		if callerBuilds <= buildsBefore {
			t.Fatalf("recovery frame did not re-run sameDepSet caller: builds %d -> %d", buildsBefore, callerBuilds)
		}
		if observedAnim != 90 || anim.targetRaw != 90 || depA.src.subs.len() != 0 || depB.src.subs.len() != 1 {
			t.Fatalf("recovery failed to restore target state: observed=%v target=%v depA=%d depB=%d",
				observedAnim, anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		// Mutating depB must now advance rt.Version and notify Observer, confirming rt re-tracked depB.
		depB.Set(20)
		hc.Settle()
		if observedTrackerVer <= verBefore {
			t.Fatalf("ReadTracker did not advance version on depB write after recovery: %d -> %d",
				verBefore, observedTrackerVer)
		}

		// Also cover same-frame upgrade from recordNodeSubSameDeps -> recordNodeSub (depsChanged=true).
		tree := hc.win.pipeline.tree
		tree.beginFrameReactiveTx()
		tx := tree.activeReactiveTx()
		sub := callerNode.cold.buildSub
		tx.recordNodeSubSameDeps(sub)
		tx.recordNodeSub(sub)
		idx, found := tx.nodeSubLog.find(sub)
		if !found || !tx.nodeSubLog.entries[idx].depsChanged || len(tx.nodeSubLog.entries[idx].prevDeps) != len(sub.deps) {
			t.Fatalf("sameDepSet -> depsChanged upgrade failed: found=%v entry=%+v", found, tx.nodeSubLog.entries[idx])
		}
		tree.commitFrameReactiveTx()
	})

	t.Run("zero_dep_virtual_scroll_row_declarative_animated_and_tracker_rollback_recovers", func(t *testing.T) {
		t.Parallel()
		depA := NewState(1)
		depB := NewState(2)
		anim := &Animated[float32]{}
		rt := NewReadTracker()
		gen := 1
		buildItemCalls := 0
		var observedAnim float32

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(vc *VirtualScrollContext, _ int) Element {
						// Zero reactive dependencies: declaratively writes anim & rt without reading them.
						buildItemCalls++
						if gen == 1 {
							anim.AnimateTo(vc.cx, 10, Timing{duration: -1})
							rt.Replace(vc, func(rc ReadContext) { _ = depA.Get(rc) })
						} else {
							anim.AnimateTo(vc.cx, 80, Timing{duration: -1})
							rt.Replace(vc, func(rc ReadContext) { _ = depB.Get(rc) })
						}
						return Div().Style(NewStyle().Width(80).Height(30).Build())
					},
				}).ID("vs-decl-write").Style(vsBoxStyle(180, 60)),
				Func(func(cx *Cx) Element {
					v := anim.Value(cx)
					_ = rt.Version(cx)
					if !cx.app.isVerifyReadOnly() {
						observedAnim = v
					}
					return Div()
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		vsID, err := tree.lookupByID("vs-decl-write")
		if err != nil {
			t.Fatalf("vs-decl-write not found: %v", err)
		}
		vsNode := tree.arena.resolve(vsID)
		vc := vsNode.virtualCold()
		if observedAnim != 10 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("initial VS declarative write state mismatch: anim=%v depA=%d depB=%d",
				observedAnim, depA.src.subs.len(), depB.src.subs.len())
		}

		// Rebuild the 0-dep row with gen=2, then panic pre-PONR after commitVirtualScrollStep1.
		gen = 2
		vc.specDirty = true
		tree.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)
		pipe := hc.win.pipeline
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("vs-decl-write-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "vs-decl-write-pre-ponr-boom" {
			t.Fatalf("caught = %v, want vs-decl-write-pre-ponr-boom", caught)
		}
		if anim.targetRaw != 10 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("VS declarative write rollback failed: target=%v depA=%d depB=%d",
				anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		if vc.mountedRows[0].rowSub.state != computedDirty {
			t.Fatalf("VS rowSub was not marked computedDirty on rollback: state=%v", vc.mountedRows[0].rowSub.state)
		}

		callsBefore := buildItemCalls
		hc.Settle()
		if buildItemCalls <= callsBefore {
			t.Fatalf("recovery frame did not re-run 0-dep VS BuildItem: calls %d -> %d", callsBefore, buildItemCalls)
		}
		if observedAnim != 80 || anim.targetRaw != 80 || depA.src.subs.len() != 0 || depB.src.subs.len() != 1 {
			t.Fatalf("recovery frame failed to restore VS declarative targets: anim=%v target=%v depA=%d depB=%d",
				observedAnim, anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
	})

	t.Run("each_row_declarative_write_recovers_root_and_tracker_pull_never_dirties_clean_caller", func(t *testing.T) {
		t.Parallel()
		list := NewList(1)
		depA := NewState(1)
		depB := NewState(2)
		anim := &Animated[float32]{}
		rt := NewReadTracker()
		pullSrc := NewState(10)
		pullRT := NewReadTracker()

		eachRowBuilds := 0
		cleanReaderBuilds := 0
		var observedAnim float32

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                180,
			Height:               100,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				EachList(list, func(v int) string { return "item" }, func(cx *Cx, _ int, v int) Element {
					if !cx.app.isVerifyReadOnly() {
						eachRowBuilds++
					}
					if v == 1 {
						anim.AnimateTo(cx, 15, Timing{duration: -1})
						rt.Replace(cx, func(rc ReadContext) { _ = depA.Get(rc) })
					} else {
						anim.AnimateTo(cx, 75, Timing{duration: -1})
						rt.Replace(cx, func(rc ReadContext) { _ = depB.Get(rc) })
					}
					return Div()
				}),
				Func(func(cx *Cx) Element {
					v := anim.Value(cx)
					_ = rt.Version(cx)
					if !cx.app.isVerifyReadOnly() {
						observedAnim = v
					}
					return Text(strconv.Itoa(int(v)))
				}),
				// Pure reader calling pullRT.Version (which invokes recordTrackerPull, never recordTrackerWrite).
				Func(func(cx *Cx) Element {
					if !cx.app.isVerifyReadOnly() {
						cleanReaderBuilds++
					}
					return Text(strconv.FormatUint(pullRT.Version(cx), 10))
				}),
			),
		})
		defer hc.Close()
		pullRT.Replace(newCx(hc.app), func(rc ReadContext) { _ = pullSrc.Get(rc) })
		hc.Settle()

		// Confirm recordTrackerPull never enlists currentBuildSub in nodeSubLog.
		tree := hc.win.pipeline.tree
		cleanNode := tree.rootNode().children[2]
		pullSrc.Set(11)
		tree.beginFrameReactiveTx()
		tx, prev := tree.pushBuildSub(cleanNode.cold.buildSub)
		_ = pullRT.Version(newCx(hc.app))
		popBuildSub(tx, prev)
		if len(tree.reactiveTx.nodeSubLog.entries) != 0 {
			t.Fatalf("recordTrackerPull unexpectedly enlisted buildSub in nodeSubLog: len=%d",
				len(tree.reactiveTx.nodeSubLog.entries))
		}
		tree.commitFrameReactiveTx()
		hc.Settle()

		// Now mutate list -> 2 so root-scoped EachList row declaratively writes anim & rt, then panic pre-PONR.
		list.Set(0, 2)
		pipe := hc.win.pipeline
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("each-row-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "each-row-pre-ponr-boom" {
			t.Fatalf("caught = %v, want each-row-pre-ponr-boom", caught)
		}
		if anim.targetRaw != 15 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("EachList declarative write rollback failed: target=%v depA=%d depB=%d",
				anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		if tree.rootSub.state != computedDirty {
			t.Fatalf("rootSub owning EachList was not marked computedDirty on rollback: state=%v", tree.rootSub.state)
		}

		eachBefore := eachRowBuilds
		cleanBefore := cleanReaderBuilds
		hc.Settle()
		if eachRowBuilds <= eachBefore {
			t.Fatalf("recovery frame did not re-run EachList row: builds %d -> %d", eachBefore, eachRowBuilds)
		}
		if observedAnim != 75 || anim.targetRaw != 75 || depA.src.subs.len() != 0 || depB.src.subs.len() != 1 {
			t.Fatalf("recovery frame failed to restore EachList declarative targets: anim=%v target=%v depA=%d depB=%d",
				observedAnim, anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		_ = cleanBefore
	})

	t.Run("virtual_scroll_row_direct_each_declarative_write_rollback_recovers", func(t *testing.T) {
		t.Parallel()
		items := []int{1}
		depA := NewState(1)
		depB := NewState(2)
		anim := &Animated[float32]{}
		rt := NewReadTracker()
		gen := 1
		eachBuilds := 0
		var observedAnim float32

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						// Direct Each child inside a 0-dep VirtualScroll row declaratively writes anim & rt
						// during reconcileSingleRoot (after invokeVirtualBuildItem has already returned).
						return Column(
							Each(items, func(v int) string { return "vs-each-row-" + strconv.Itoa(v) }, func(cx *Cx, _ int, _ int) Element {
								if !cx.app.isVerifyReadOnly() {
									eachBuilds++
								}
								if gen == 1 {
									anim.AnimateTo(cx, 12, Timing{duration: -1})
									rt.Replace(cx, func(rc ReadContext) { _ = depA.Get(rc) })
								} else {
									anim.AnimateTo(cx, 84, Timing{duration: -1})
									rt.Replace(cx, func(rc ReadContext) { _ = depB.Get(rc) })
								}
								return Div().Style(NewStyle().Width(80).Height(30).Build())
							}),
						)
					},
				}).ID("vs-direct-each").Style(vsBoxStyle(180, 60)),
				Func(func(cx *Cx) Element {
					v := anim.Value(cx)
					_ = rt.Version(cx)
					if !cx.app.isVerifyReadOnly() {
						observedAnim = v
					}
					return Div()
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		vsID, err := tree.lookupByID("vs-direct-each")
		if err != nil {
			t.Fatalf("vs-direct-each not found: %v", err)
		}
		vsNode := tree.arena.resolve(vsID)
		vc := vsNode.virtualCold()
		if observedAnim != 12 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("initial VS direct Each state mismatch: anim=%v depA=%d depB=%d",
				observedAnim, depA.src.subs.len(), depB.src.subs.len())
		}

		// Rebuild the 0-dep row with gen=2, then panic pre-PONR after commitVirtualScrollStep1.
		gen = 2
		vc.specDirty = true
		tree.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)
		pipe := hc.win.pipeline
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("vs-direct-each-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "vs-direct-each-pre-ponr-boom" {
			t.Fatalf("caught = %v, want vs-direct-each-pre-ponr-boom", caught)
		}
		if anim.targetRaw != 12 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("VS direct Each rollback failed: target=%v depA=%d depB=%d",
				anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		if vc.mountedRows[0].rowSub.state != computedDirty {
			t.Fatalf("VS rowSub owning direct Each was not marked computedDirty on rollback: state=%v",
				vc.mountedRows[0].rowSub.state)
		}

		buildsBefore := eachBuilds
		hc.Settle()
		if eachBuilds <= buildsBefore {
			t.Fatalf("recovery frame did not re-run VS direct Each row: builds %d -> %d", buildsBefore, eachBuilds)
		}
		if observedAnim != 84 || anim.targetRaw != 84 || depA.src.subs.len() != 0 || depB.src.subs.len() != 1 {
			t.Fatalf("recovery frame failed to restore VS direct Each targets: anim=%v target=%v depA=%d depB=%d",
				observedAnim, anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
	})

	t.Run("virtual_scroll_row_direct_each_list_declarative_write_rollback_recovers", func(t *testing.T) {
		t.Parallel()
		list := NewList(1)
		depA := NewState(1)
		depB := NewState(2)
		anim := &Animated[float32]{}
		rt := NewReadTracker()
		gen := 1
		eachListBuilds := 0
		var observedAnim float32

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                220,
			Height:               120,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  1,
					ItemExtent: 30,
					BuildItem: func(_ *VirtualScrollContext, _ int) Element {
						return Column(
							EachList(list, func(v int) string { return "vs-each-list-" + strconv.Itoa(v) }, func(cx *Cx, _ int, _ int) Element {
								if !cx.app.isVerifyReadOnly() {
									eachListBuilds++
								}
								if gen == 1 {
									anim.AnimateTo(cx, 16, Timing{duration: -1})
									rt.Replace(cx, func(rc ReadContext) { _ = depA.Get(rc) })
								} else {
									anim.AnimateTo(cx, 92, Timing{duration: -1})
									rt.Replace(cx, func(rc ReadContext) { _ = depB.Get(rc) })
								}
								return Div().Style(NewStyle().Width(80).Height(30).Build())
							}),
						)
					},
				}).ID("vs-direct-each-list").Style(vsBoxStyle(180, 60)),
				Func(func(cx *Cx) Element {
					v := anim.Value(cx)
					_ = rt.Version(cx)
					if !cx.app.isVerifyReadOnly() {
						observedAnim = v
					}
					return Div()
				}),
			),
		})
		defer hc.Close()
		hc.Settle()

		tree := hc.win.pipeline.tree
		vsID, err := tree.lookupByID("vs-direct-each-list")
		if err != nil {
			t.Fatalf("vs-direct-each-list not found: %v", err)
		}
		vsNode := tree.arena.resolve(vsID)
		vc := vsNode.virtualCold()
		if observedAnim != 16 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("initial VS direct EachList state mismatch: anim=%v depA=%d depB=%d",
				observedAnim, depA.src.subs.len(), depB.src.subs.len())
		}

		// Rebuild the 0-dep row with gen=2, then panic pre-PONR after commitVirtualScrollStep1.
		gen = 2
		vc.specDirty = true
		tree.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)
		pipe := hc.win.pipeline
		pipe.beforePublishStepHook = func(step int) {
			if step == 3 {
				panic("vs-direct-each-list-pre-ponr-boom")
			}
		}
		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if caught != "vs-direct-each-list-pre-ponr-boom" {
			t.Fatalf("caught = %v, want vs-direct-each-list-pre-ponr-boom", caught)
		}
		if anim.targetRaw != 16 || depA.src.subs.len() != 1 || depB.src.subs.len() != 0 {
			t.Fatalf("VS direct EachList rollback failed: target=%v depA=%d depB=%d",
				anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
		if vc.mountedRows[0].rowSub.state != computedDirty {
			t.Fatalf("VS rowSub owning direct EachList was not marked computedDirty on rollback: state=%v",
				vc.mountedRows[0].rowSub.state)
		}

		buildsBefore := eachListBuilds
		hc.Settle()
		if eachListBuilds <= buildsBefore {
			t.Fatalf("recovery frame did not re-run VS direct EachList row: builds %d -> %d", buildsBefore, eachListBuilds)
		}
		if observedAnim != 92 || anim.targetRaw != 92 || depA.src.subs.len() != 0 || depB.src.subs.len() != 1 {
			t.Fatalf("recovery frame failed to restore VS direct EachList targets: anim=%v target=%v depA=%d depB=%d",
				observedAnim, anim.targetRaw, depA.src.subs.len(), depB.src.subs.len())
		}
	})
}

// Covers dynamic recheck in runEffectBatch, reverse-order Batch writes without racing,
// and runEffectBatch panic unwinding keeping only effQueueApp entries.
func TestEffectCommitBarrierDynamicRecheckAndCrossWindow(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()

	sharedA := NewState(0)
	sharedB := NewState(0)
	var log []string

	// Window 1 has an Effect that dirties Window 2's UI state during runEffectBatch.
	win1 := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  120,
		Height: 80,
		Root: Mount(func(ic *InitContext) *barrierProbeComp {
			Effect(ic, func(cx *Cx) func() {
				if sharedA.Get(cx) > 0 {
					log = append(log, "win1-eff")
					sharedB.Set(1)
				}
				return nil
			})
			return &barrierProbeComp{}
		}),
	})
	defer win1.Close()

	win2 := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
		App:    app,
		Width:  120,
		Height: 80,
		Root: Mount(func(ic *InitContext) *barrierProbeComp {
			Effect(ic, func(cx *Cx) func() {
				v := sharedB.Get(cx)
				if v > 0 {
					log = append(log, "win2-eff:"+strconv.Itoa(v))
				}
				return nil
			})
			return &barrierProbeComp{
				build: func(cx *Cx) Element {
					v := sharedB.Get(cx)
					if v > 0 && !cx.app.isVerifyReadOnly() {
						log = append(log, "win2-build:"+strconv.Itoa(v))
					}
					return Text(strconv.Itoa(v))
				},
			}
		}),
	})
	defer win2.Close()
	win1.Settle()
	win2.Settle()
	log = nil

	// Reverse-order Batch writes: sharedA triggers win1-eff which dirties win2's UI;
	// win2-eff in the same App batch must dynamically recheck and park until win2 commits!
	app.Batch(func() {
		sharedA.Set(1)
	})
	app.drainPost()
	if !slices.Equal(log, []string{"win1-eff"}) {
		t.Fatalf("win2 Effect tore before win2 Frame commit: log=%v", log)
	}
	win2.Frame()
	if !slices.Equal(log, []string{"win1-eff", "win2-build:1", "win2-eff:1"}) {
		t.Fatalf("expected win2-build before win2-eff, got %v", log)
	}

	// Verify runEffectBatch panic unwinding keeps only effQueueApp entries and skips migrated/disposed items,
	// plus non-frame invalidateTreeEffect and close-time clearEffectsOnClose cleanup.
	tree2 := win2.win.pipeline.tree
	var postPanic []string
	slot2 := &componentSlot{ownerTree: tree2, ownerNodeID: tree2.root}
	panicEff := &effectNode{
		app:       app,
		scope:     slot2,
		state:     computedDirty,
		activated: true,
		queueKind: effQueueApp,
		fn: func(*Cx) func() {
			panic("app-batch-boom")
		},
	}
	parkedInMidBatch := &effectNode{
		app:       app,
		scope:     slot2,
		state:     computedDirty,
		activated: true,
		queueKind: effQueueTreeCommit,
		fn: func(*Cx) func() {
			postPanic = append(postPanic, "parked")
			return nil
		},
	}
	survivingAppEff := &effectNode{
		app:       app,
		scope:     &componentSlot{},
		state:     computedDirty,
		activated: true,
		queueKind: effQueueApp,
		fn: func(*Cx) func() {
			postPanic = append(postPanic, "app-tail")
			return nil
		},
	}
	var caught any
	func() {
		defer func() { caught = recover() }()
		app.runEffectBatch([]pendingReaction{panicEff, parkedInMidBatch, survivingAppEff}, newCx(app))
	}()
	if caught != "app-batch-boom" {
		t.Fatalf("runEffectBatch panic = %v, want app-batch-boom", caught)
	}
	if !slices.Contains(app.pendingEffects, pendingReaction(survivingAppEff)) {
		t.Fatal("surviving effQueueApp entry missing from app.pendingEffects after panic")
	}
	if slices.Contains(app.pendingEffects, pendingReaction(parkedInMidBatch)) {
		t.Fatal("migrated effQueueTreeCommit entry must not be re-added to app.pendingEffects")
	}
	app.drainPost()
	if !slices.Equal(postPanic, []string{"app-tail"}) {
		t.Fatalf("post-panic app batch ran %v, want [app-tail]", postPanic)
	}

	// Non-frame invalidateTreeEffect enqueues cleanly; close clears parked and candidate slices.
	parkedInMidBatch.queueKind = effQueueNone
	tree2.invalidateTreeEffect(parkedInMidBatch)
	tree2.parkCommitEffect(parkedInMidBatch)
	candEff := &effectNode{app: app, scope: slot2, state: computedDirty, activated: true, queueKind: effQueueFrameCandidate}
	tree2.frameCandidateEffects = append(tree2.frameCandidateEffects, candEff)
	win2.Close()
	if parkedInMidBatch.queueKind != effQueueNone || candEff.queueKind != effQueueNone {
		t.Fatalf("clearEffectsOnClose left non-None queueKind: parked=%v cand=%v",
			parkedInMidBatch.queueKind, candEff.queueKind)
	}
}

// Covers independent peer running this frame, direct / Computed->Selector / Computed->ReadTracker->Selector /
// multi-bucket Selector peers deferring cleanly, and maxEffectFlushDepth never clearing effQueueTreeCommit.
func TestEffectCommitBarrierPeerDeferIndirectSelectorAndDepthLimit(t *testing.T) {
	t.Parallel()
	t.Run("independent_vs_indirect_selector_peer_defer", func(t *testing.T) {
		t.Parallel()
		peerTrigger := NewState(0)
		indepTrigger := NewState(0)
		selState := NewState(0)
		sel := NewSelector(func(rc ReadContext) int { return selState.Get(rc) })
		compOverSel := NewComputed(func(rc ReadContext) bool { return sel.Is(rc, 1) || sel.Is(rc, 2) })
		rt := NewReadTracker()
		compOverRT := NewComputed(func(rc ReadContext) uint64 { return rt.Version(rc) })

		var indepRuns, directSelRuns, indirectCompRuns, indirectRTRuns int
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  180,
			Height: 100,
			Root: Column(
				// Trigger UI Build on selState so writing selState in peer 1 erects Layer 1a barrier.
				Func(func(cx *Cx) Element { return Text(strconv.Itoa(selState.Get(cx))) }),
				Mount(func(ic *InitContext) *barrierProbeComp {
					// Peer 1: mutates selState inside commit Effect batch.
					Effect(ic, func(cx *Cx) func() {
						if peerTrigger.Get(cx) == 1 {
							selState.Set(1)
						}
						return nil
					})
					// Peer 2: independent Effect must still run this frame.
					Effect(ic, func(cx *Cx) func() {
						_ = indepTrigger.Get(cx)
						indepRuns++
						return nil
					})
					// Peer 3: direct Selector reader -> deferred.
					Effect(ic, func(cx *Cx) func() {
						_ = sel.Is(cx, 1)
						directSelRuns++
						return nil
					})
					// Peer 4: Computed -> multi-bucket Selector -> deferred.
					Effect(ic, func(cx *Cx) func() {
						_ = compOverSel.Get(cx)
						indirectCompRuns++
						return nil
					})
					// Peer 5: Computed -> ReadTracker -> Selector -> deferred.
					Effect(ic, func(cx *Cx) func() {
						_ = compOverRT.Get(cx)
						indirectRTRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
			),
		})
		defer hc.Close()
		rt.Replace(newCx(hc.app), func(rc ReadContext) { _ = sel.Is(rc, 1) })
		hc.Settle()

		indepRuns, directSelRuns, indirectCompRuns, indirectRTRuns = 0, 0, 0, 0
		// Park all 5 peers in exact order [Peer1, Peer2, Peer3, Peer4, Peer5] so Peer 1
		// mutates selState and raises the commit barrier BEFORE Peers 3/4/5 execute.
		hc.app.Batch(func() {
			peerTrigger.Set(1)
			indepTrigger.Set(1)
		})
		effs := hc.win.pipeline.tree.rootNode().children[1].cold.comp.effects
		for _, eff := range effs {
			eff.state = computedDirty
			hc.win.pipeline.tree.parkCommitEffect(eff)
		}
		// Frame 1 commits peerTrigger=1 & indepTrigger=1; Peer 1 sets selState=1 (barrier up);
		// Peer 2 runs immediately; Peers 3/4/5 see stale selector dep and defer to Frame 2!
		hc.Frame()
		if indepRuns != 1 {
			t.Fatalf("independent peer did not run in frame 1: indepRuns=%d", indepRuns)
		}
		if directSelRuns != 0 || indirectCompRuns != 0 || indirectRTRuns != 0 {
			t.Fatalf("selector-dependent peers tore in frame 1: direct=%d comp=%d rt=%d",
				directSelRuns, indirectCompRuns, indirectRTRuns)
		}
		// Frame 2 commits selState=1 and drains deferred Peers 3/4/5 cleanly.
		hc.Frame()
		if directSelRuns != 1 || indirectCompRuns != 1 || indirectRTRuns != 1 {
			t.Fatalf("deferred selector peers did not drain in frame 2: direct=%d comp=%d rt=%d",
				directSelRuns, indirectCompRuns, indirectRTRuns)
		}
	})

	t.Run("effect_flush_depth_limit_preserves_tree_commit_parked_effects", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		var gotErr error
		app.OnError(func(err error) { gotErr = err })

		loopSrc := NewState(0)
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		slot := &componentSlot{ownerTree: tree, ownerNodeID: tree.root}
		parkedRuns := 0
		parkedEff := &effectNode{
			app:       app,
			scope:     slot,
			state:     computedDirty,
			activated: true,
			queueKind: effQueueNone,
			fn: func(*Cx) func() {
				parkedRuns++
				return nil
			},
		}
		tree.parkCommitEffect(parkedEff)

		unboundSlot := &componentSlot{}
		loopH := Effect(newCx(app).withScope(unboundSlot), func(cx *Cx) func() {
			v := loopSrc.Get(cx)
			if v > 0 && v < 100 {
				loopSrc.Set(v + 1)
			}
			return nil
		})
		unboundSlot.commitMount(newCx(app))
		defer loopH.Dispose()

		loopSrc.Set(1)
		app.drainPost()
		if gotErr == nil || !strings.Contains(gotErr.Error(), "depth exceeded") {
			t.Fatalf("expected depth exceeded error, got %v", gotErr)
		}
		if parkedEff.queueKind != effQueueTreeCommit || !tree.hasPendingCommitEffects() {
			t.Fatalf("clearPendingEffectsAndSelectors corrupted parked tree effect: kind=%v pending=%v",
				parkedEff.queueKind, tree.hasPendingCommitEffects())
		}
		app.withPhase(phaseDraining, func() { tree.drainTreeCommitEffects(tree.baseCx()) })
		if parkedRuns != 1 {
			t.Fatalf("parked tree effect failed to run after depth limit recovery: runs=%d", parkedRuns)
		}
	})

	t.Run("commit_batch_selector_write_erects_real_ui_barrier_and_never_starves_background_peer", func(t *testing.T) {
		t.Parallel()
		trigger := NewState(0)
		selState := NewState(0)
		uiSel := NewSelector(func(rc ReadContext) int { return selState.Get(rc) })

		bgTrigger := NewState(0)
		bgState := NewState(0)
		bgSel := NewSelector(func(rc ReadContext) int { return bgState.Get(rc) })

		var trace []string
		var bgPeerVals []bool
		var detachedBgVals []bool

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  180,
			Height: 100,
			Root: Column(
				// UI reads ONLY uiSel.Is (never selState directly), so selState.Set inside a commit
				// Effect batch initially parks uiSel in pendingSel without yet dirtying the UI.
				Func(func(cx *Cx) Element {
					matched := uiSel.Is(cx, 1)
					if !cx.app.isVerifyReadOnly() {
						trace = append(trace, "ui:"+strconv.FormatBool(matched))
					}
					return Text(strconv.FormatBool(matched))
				}),
				Mount(func(ic *InitContext) *barrierProbeComp {
					// E1: mutates selState inside the commit Effect batch.
					Effect(ic, func(cx *Cx) func() {
						if trigger.Get(cx) == 1 {
							trace = append(trace, "E1-write")
							selState.Set(1)
						}
						return nil
					})
					// E2: reads selState directly; must be blocked until UI publishes uiSel.Is(1)==true.
					Effect(ic, func(cx *Cx) func() {
						v := selState.Get(cx)
						trace = append(trace, "E2:"+strconv.Itoa(v))
						return nil
					})
					// E3: reads uiSel.Is(1); must also be blocked until next frame commit.
					Effect(ic, func(cx *Cx) func() {
						m := uiSel.Is(cx, 1)
						trace = append(trace, "E3:"+strconv.FormatBool(m))
						return nil
					})
					return &barrierProbeComp{}
				}),
				Mount(func(ic *InitContext) *barrierProbeComp {
					// Background E1: writes bgState whose Selector has zero UI subscribers.
					Effect(ic, func(cx *Cx) func() {
						if bgTrigger.Get(cx) == 1 {
							bgState.Set(1)
						}
						return nil
					})
					// Background E2: reads bgSel; must NOT be starved because bgSel dirties no UI.
					Effect(ic, func(cx *Cx) func() {
						bgPeerVals = append(bgPeerVals, bgSel.Is(cx, 1))
						return nil
					})
					return &barrierProbeComp{}
				}),
			),
		})
		defer hc.Close()

		// Pure detached App-level background Effect subscribing to bgSel.
		bgSlot := &componentSlot{}
		bgH := Effect(newCx(hc.app).withScope(bgSlot), func(cx *Cx) func() {
			detachedBgVals = append(detachedBgVals, bgSel.Is(cx, 1))
			return nil
		})
		bgSlot.commitMount(newCx(hc.app))
		defer bgH.Dispose()

		hc.Settle()
		trace = nil
		bgPeerVals = nil
		detachedBgVals = nil

		// Part 1: Selector with UI subscriber erects real Layer 1 barrier before E2/E3 decide.
		tree := hc.win.pipeline.tree
		uiMountEffs := tree.rootNode().children[1].cold.comp.effects
		hc.app.Batch(func() {
			trigger.Set(1)
		})
		for _, eff := range uiMountEffs {
			eff.state = computedDirty
			tree.parkCommitEffect(eff)
		}
		// Frame 1 commits trigger=1; E1 writes selState=1; flushPendingSelectorsOnly dirties UI;
		// E2 and E3 MUST NOT run in Frame 1 (never observe unpublished selState=1 / uiSel=true).
		hc.Frame()
		if !slices.Equal(trace, []string{"E1-write"}) {
			t.Fatalf("E2/E3 tore before Frame 2 published Selector UI: trace=%v", trace)
		}
		// Frame 2 commits ui:true first, then drains deferred E2 and E3 (both strictly after ui:true).
		hc.Frame()
		if len(trace) != 4 || trace[0] != "E1-write" || trace[1] != "ui:true" ||
			!slices.Contains(trace[2:], "E2:1") || !slices.Contains(trace[2:], "E3:true") {
			t.Fatalf("post-commit trace = %v, want [E1-write ui:true {E2:1, E3:true}]", trace)
		}

		// Part 2: Selector with zero UI subscribers must NOT stall sibling or detached background Effects.
		bgMountEffs := tree.rootNode().children[2].cold.comp.effects
		hc.app.Batch(func() {
			bgTrigger.Set(1)
		})
		for _, eff := range bgMountEffs {
			eff.state = computedDirty
			tree.parkCommitEffect(eff)
		}
		hc.Frame()
		hc.app.drainPost()
		if !slices.Equal(bgPeerVals, []bool{true}) {
			t.Fatalf("background sibling Effect was starved by UI-less pendingSel: got %v, want [true]", bgPeerVals)
		}
		if !slices.Equal(detachedBgVals, []bool{true}) {
			t.Fatalf("detached background Effect did not observe bgSel=true: got %v, want [true]", detachedBgVals)
		}
	})

	t.Run("commit_batch_selector_flush_panic_preserves_current_batch_item", func(t *testing.T) {
		t.Parallel()
		boomVal := NewState(0)
		boomSel := NewSelector(func(rc ReadContext) int {
			v := boomVal.Get(rc)
			if v == 1 {
				panic("selector-flush-boom")
			}
			return v
		})
		var order []string
		armed := false
		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  140,
			Height: 80,
			Root: Column(
				Func(func(cx *Cx) Element {
					_ = boomSel.Is(cx, 2)
					return Div()
				}),
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						if armed && boomVal.Peek() == 0 {
							order = append(order, "E1")
							boomVal.Set(1)
						}
						return nil
					})
					Effect(ic, func(cx *Cx) func() {
						if armed {
							order = append(order, "E2")
						}
						return nil
					})
					Effect(ic, func(cx *Cx) func() {
						if armed {
							order = append(order, "E3")
						}
						return nil
					})
					return &barrierProbeComp{}
				}),
			),
		})
		defer hc.Close()
		hc.Settle()
		order = nil
		armed = true

		tree := hc.win.pipeline.tree
		effs := tree.rootNode().children[1].cold.comp.effects
		for _, eff := range effs {
			eff.state = computedDirty
			tree.parkCommitEffect(eff)
		}

		var caught any
		func() {
			defer func() { caught = recover() }()
			hc.app.withPhase(phaseDraining, func() {
				tree.drainTreeCommitEffects(tree.baseCx())
			})
		}()
		if caught != "selector-flush-boom" {
			t.Fatalf("caught = %v, want selector-flush-boom", caught)
		}
		if !slices.Equal(order, []string{"E1"}) {
			t.Fatalf("unexpected execution before selector flush panic: order=%v", order)
		}
		// E2 (batch[i]) and E3 (batch[i+1]) must both be preserved in order on pendingCommitEffects.
		if len(tree.pendingCommitEffects) != 2 || tree.pendingCommitEffects[0] != effs[1] || tree.pendingCommitEffects[1] != effs[2] {
			t.Fatalf("pendingCommitEffects after selector flush panic = %v, want [E2, E3]", tree.pendingCommitEffects)
		}

		// Recover selector source and drain again: E2 and E3 must run in order.
		boomVal.Set(0)
		hc.Settle()
		if !slices.Equal(order, []string{"E1", "E2", "E3"}) {
			t.Fatalf("recovered batch order = %v, want [E1, E2, E3]", order)
		}
	})
}

// Covers Check->Clean parked-effect drain with strict Oracle-before-drain order in
// runFrameWithTimerBudget and prepareLogicalFlush (both full-idle and visualStale skipPaint modes).
func TestEffectCommitBarrierCheckToCleanDrainsParkedWithOracleOrder(t *testing.T) {
	t.Parallel()
	t.Run("run_frame_with_timer_budget_drains_parked_after_check_to_clean_oracle", func(t *testing.T) {
		t.Parallel()
		toggle := NewState(0)
		even := NewComputed(func(rc ReadContext) bool { return toggle.Get(rc)%2 == 0 })
		bgSrc := NewState(0)
		bgRuns := 0

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				Each([]int{0}, func(int) string { return "root-even" }, func(cx *Cx, _, _ int) Element {
					if even.Get(cx) {
						return Text("even")
					}
					return Text("odd")
				}),
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = bgSrc.Get(cx)
						bgRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
			),
		})
		defer hc.Close()
		hc.Settle()
		bgRuns = 0

		// Mutate toggle 0 -> 2 (even stays true: Check->Clean) + bgSrc=1 in one Batch.
		// rootSub/buildSub is Check -> barrier parks bg Effect -> Frame resolves Check->Clean,
		// runs idle Oracle FIRST, then drains parked bg Effect cleanly!
		hc.app.Batch(func() {
			toggle.Set(2)
			bgSrc.Set(1)
		})
		hc.app.drainPost()
		hc.Frame()
		if bgRuns != 1 {
			t.Fatalf("Check->Clean frame did not drain parked Effect: bgRuns=%d", bgRuns)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("Check->Clean Oracle failed: %v", err)
		}
	})

	t.Run("prepare_logical_flush_drains_parked_in_idle_and_visual_stale_modes", func(t *testing.T) {
		t.Parallel()
		for _, visualStale := range []bool{false, true} {
			name := "full_idle_skip_paint_false"
			if visualStale {
				name = "visual_stale_skip_paint_true"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				bgSrc := NewState(0)
				labelSrc := NewState("a")
				bgRuns := 0
				hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
					Width:                160,
					Height:               100,
					VerifyIncremental:    true,
					VerifyIncrementalSet: true,
					Root: Mount(func(ic *InitContext) *barrierProbeComp {
						Effect(ic, func(cx *Cx) func() {
							_ = bgSrc.Get(cx)
							bgRuns++
							return nil
						})
						return &barrierProbeComp{
							build: func(bcx *Cx) Element {
								return Div(Text(labelSrc.Get(bcx))).Style(NewStyle().Width(100).Height(60).Build())
							},
						}
					}),
				})
				defer hc.Close()
				hc.Settle()

				if visualStale {
					// Produce genuine visualStale via a real skipPaint=true discrete input flush.
					labelSrc.Set("b")
					hc.SendPointer(corebridge.PointerInput{
						Phase:     corebridge.PointerPhaseDown,
						Type:      corebridge.PointerTypeMouse,
						Primary:   true,
						Button:    corebridge.PointerButtonPrimary,
						Buttons:   corebridge.PointerButtonsPrimary,
						PointerID: int(MousePointerID),
						PositionX: 10,
						PositionY: 10,
					})
					if !hc.win.pipeline.render.visualStale {
						t.Fatal("expected prior discrete flush to leave visualStale=true")
					}
				}
				bgRuns = 0

				tree := hc.win.pipeline.tree
				eff := tree.rootNode().cold.comp.effects[0]
				eff.state = computedDirty
				tree.parkCommitEffect(eff)

				hc.SendPointer(corebridge.PointerInput{
					Phase:     corebridge.PointerPhaseDown,
					Type:      corebridge.PointerTypeMouse,
					Primary:   true,
					Button:    corebridge.PointerButtonPrimary,
					Buttons:   corebridge.PointerButtonsPrimary,
					PointerID: int(MousePointerID),
					PositionX: 20,
					PositionY: 20,
				})
				if bgRuns != 1 {
					t.Fatalf("prepareLogicalFlush(%s) did not drain parked Effect: bgRuns=%d", name, bgRuns)
				}
				if hc.win.pipeline.lastVerifyErr != nil {
					t.Fatalf("prepareLogicalFlush(%s) Oracle error: %v", name, hc.win.pipeline.lastVerifyErr)
				}
			})
		}
	})

	t.Run("check_to_clean_post_event_selector_write_blocks_parked_effect", func(t *testing.T) {
		t.Parallel()
		toggle := NewState(0)
		even := NewComputed(func(rc ReadContext) bool { return toggle.Get(rc)%2 == 0 })
		selSrc := NewState(0)
		uiSel := NewSelector(func(rc ReadContext) int { return selSrc.Get(rc) })
		bgSrc := NewState(0)
		uiMatched := false
		type obs struct {
			selVal  int
			matched bool
		}
		var effSeen []obs
		effComp := Mount(func(ic *InitContext) *barrierProbeComp {
			Effect(ic, func(ecx *Cx) func() {
				_ = bgSrc.Get(ecx)
				effSeen = append(effSeen, obs{selVal: selSrc.Get(ecx), matched: uiMatched})
				return nil
			})
			return &barrierProbeComp{}
		})

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:                160,
			Height:               100,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Column(
				Each([]int{0}, func(int) string { return "root-even-sel" }, func(cx *Cx, _, _ int) Element {
					matched := uiSel.Is(cx, 1)
					isEven := even.Get(cx)
					if !cx.app.isVerifyReadOnly() {
						uiMatched = matched
					}
					if isEven && matched {
						return Text("even-1")
					}
					return Text("even-0")
				}),
				effComp,
			),
		})
		defer hc.Close()
		hc.Settle()
		effSeen = nil

		// Trigger rootSub Check->Clean (toggle 0->2) while parking bgSrc Effect and queuing a postEvent
		// that writes selSrc=1 (leaving uiSel pending in app.pendingSel inside runBatchedFrameWork).
		hc.app.Batch(func() {
			toggle.Set(2)
			bgSrc.Set(1)
		})
		hc.app.drainPost()
		hc.win.pipeline.enqueuePostEvent(func() {
			selSrc.Set(1)
		})

		// Frame 1 takes Check->Clean path (needFrame == false -> runBatchedFrameWork(app, false)):
		// drainPostEvents writes selSrc=1, flushPendingSelectorsOnly dirties Selector-backed rootSub,
		// and the parked Effect must be blocked until Frame 2 commits.
		hc.Frame()
		if len(effSeen) != 0 {
			t.Fatalf("Check->Clean path tore parked Effect across pending Selector UI update: effSeen=%+v", effSeen)
		}

		// Frame 2 commits uiMatched=true, then drains parked Effect cleanly.
		hc.Frame()
		want := []obs{{selVal: 1, matched: true}}
		if !slices.Equal(effSeen, want) {
			t.Fatalf("Frame 2 Effect observed=%+v, want %+v", effSeen, want)
		}
	})
}

func TestEffectCommitBarrierPostEventBudgetDispatchDepthAndExternalDragOrder(t *testing.T) {
	t.Parallel()
	t.Run("commit_lifecycle_post_event_budget_cap_defers_and_preserves_effects", func(t *testing.T) {
		t.Parallel()
		show := NewState(false)
		postsRan := 0
		effRuns := 0
		var order []string
		var hc *headlessCore

		hc = newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div()
				}
				return Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(*Cx) func() {
						effRuns++
						order = append(order, "eff")
						return nil
					})
					return &barrierProbeComp{
						onMount: func(*Cx) {
							for i := range maxPostCommitEventsPerBatch + 4 {
								idx := i + 1
								hc.win.pipeline.enqueuePostEvent(func() {
									postsRan++
									if idx == maxPostCommitEventsPerBatch+4 {
										order = append(order, "post-last")
									}
								})
							}
						},
					}
				})
			}),
		})
		defer hc.Close()
		hc.Settle()

		// Frame 1: OnMount enqueues 260 postEvents; drainPostEvents stops at 256, leaving 4 queued.
		// drainCommitLifecycle must NOT run the initial Effect; it must return it to pendingCommitEffects.
		show.Set(true)
		hc.Frame()
		if postsRan != maxPostCommitEventsPerBatch || effRuns != 0 || !hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatalf("after capped commit frame: postsRan=%d effRuns=%d pendingEff=%v",
				postsRan, effRuns, hc.win.pipeline.tree.hasPendingCommitEffects())
		}

		// Frame 2: Idle runBatchedFrameWork drains remaining 4 postEvents, then runs the preserved Effect.
		hc.Frame()
		if postsRan != maxPostCommitEventsPerBatch+4 || effRuns != 1 {
			t.Fatalf("after tail drain frame: postsRan=%d effRuns=%d", postsRan, effRuns)
		}
		if !slices.Equal(order, []string{"post-last", "eff"}) {
			t.Fatalf("order = %v, want [post-last eff]", order)
		}
	})

	t.Run("idle_and_commit_paths_defer_effects_while_dispatch_depth_blocks_post_events", func(t *testing.T) {
		t.Parallel()
		tick := NewState(0)
		effRuns := 0
		var order []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					_ = tick.Get(cx)
					effRuns++
					order = append(order, "eff")
					return nil
				})
				return &barrierProbeComp{
					build: func(cx *Cx) Element {
						return Text(strconv.Itoa(tick.Get(cx)))
					},
				}
			}),
		})
		defer hc.Close()
		hc.Settle()
		effRuns = 0
		order = nil

		// 1. Commit path with dispatchDepth > 0 and queued postEvent must park Effect instead of running it.
		hc.win.pipeline.enqueuePostEvent(func() {
			order = append(order, "post-commit")
		})
		tick.Set(1)
		hc.win.input.dispatchDepth = 1
		hc.Frame()
		if effRuns != 0 || !hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatalf("commit path ran Effect while dispatchDepth>0 blocked postEvents: effRuns=%d pending=%v",
				effRuns, hc.win.pipeline.tree.hasPendingCommitEffects())
		}

		// 2. Idle path with dispatchDepth > 0 and remaining postEvent must also hold parked Effect.
		hc.win.pipeline.runBatchedFrameWork(hc.app, false)
		if effRuns != 0 || !hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatalf("idle path ran Effect while dispatchDepth>0 blocked postEvents: effRuns=%d pending=%v",
				effRuns, hc.win.pipeline.tree.hasPendingCommitEffects())
		}

		// 3. Clearing dispatchDepth lets the next frame run postEvent strictly before Effect.
		hc.win.input.dispatchDepth = 0
		hc.Frame()
		if effRuns != 1 || !slices.Equal(order, []string{"post-commit", "eff"}) {
			t.Fatalf("post-recovery order=%v effRuns=%d, want [post-commit eff] / 1", order, effRuns)
		}
	})

	t.Run("external_drag_dispatch_drains_post_events_before_parked_effects", func(t *testing.T) {
		t.Parallel()
		bgSrc := NewState(0)
		var order []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					_ = bgSrc.Get(cx)
					order = append(order, "eff")
					return nil
				})
				return &barrierProbeComp{
					build: func(*Cx) Element {
						return Div().ID("ext-zone").
							Style(NewStyle().Width(100).Height(80).Build()).
							OnExternalDragOver(func(*Cx, ExternalDropEvent) DropOperation {
								return DropCopy
							}).
							OnExternalDrop(DataFormatText, func(*Cx, ExternalDropEvent) bool {
								return true
							})
					},
				}
			}),
		})
		defer hc.Close()
		hc.Settle()
		order = nil

		// Case A: Queued postEvent + parked commit Effect with no logical dirty work.
		// beginExternalDragDispatch must run postEvent strictly before the parked Effect.
		tree := hc.win.pipeline.tree
		eff := tree.rootNode().cold.comp.effects[0]
		eff.state = computedDirty
		tree.parkCommitEffect(eff)
		hc.win.pipeline.enqueuePostEvent(func() {
			order = append(order, "post")
		})
		if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropCopy {
			t.Fatalf("DragExternalAt op = %v, want DropCopy", DropOperation(op))
		}
		if !slices.Equal(order, []string{"post", "eff"}) {
			t.Fatalf("external drag order = %v, want [post eff]", order)
		}

		// Case B: Queued postEvent hides window while an Effect is parked.
		// prepareLogicalFlush must not run the parked Effect before postEvent hides the window.
		order = nil
		eff.state = computedDirty
		tree.parkCommitEffect(eff)
		hc.win.pipeline.enqueuePostEvent(func() {
			order = append(order, "hide-post")
			hc.win.hide()
		})
		if op := hc.DragExternalAt(20, 20, uint16(DataFormatText), uint8(DropCopy), true); DropOperation(op) != DropNone {
			t.Fatalf("hidden DragExternalAt op = %v, want DropNone", DropOperation(op))
		}
		if !slices.Equal(order, []string{"hide-post"}) {
			t.Fatalf("parked Effect ran before hide postEvent: order=%v", order)
		}

		// Case C: Pending Selector write during Batch reaches prepareLogicalFlush.
		// prepareLogicalFlush must flush pendingSel, detect Selector-backed UI dirtiness, and commit UI before Effect.
		hc.win.show()
		hc.Settle()
		selSrc := NewState(0)
		uiSel := NewSelector(func(rc ReadContext) int { return selSrc.Get(rc) })
		uiMatched := false
		var selOrder []string
		hcSel := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Column(
				Func(func(cx *Cx) Element {
					m := uiSel.Is(cx, 1)
					if !cx.app.isVerifyReadOnly() {
						uiMatched = m
					}
					return Div().Style(NewStyle().Width(100).Height(60).Build())
				}),
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(ecx *Cx) func() {
						v := selSrc.Get(ecx)
						selOrder = append(selOrder, strconv.Itoa(v)+":"+strconv.FormatBool(uiMatched))
						return nil
					})
					return &barrierProbeComp{}
				}),
			),
		})
		defer hcSel.Close()
		hcSel.Settle()
		selOrder = nil

		hcSel.app.Batch(func() {
			selSrc.Set(1)
			selEff := hcSel.win.pipeline.tree.rootNode().children[1].cold.comp.effects[0]
			selEff.state = computedDirty
			hcSel.win.pipeline.tree.parkCommitEffect(selEff)
			if !hcSel.win.prepareLogicalFlush(pendingInput{kind: inputKindNone}, false) {
				t.Fatal("prepareLogicalFlush returned false")
			}
		})
		if !slices.Equal(selOrder, []string{"1:true"}) {
			t.Fatalf("prepareLogicalFlush with pendingSel tore Effect: selOrder=%v, want [1:true]", selOrder)
		}
	})

	t.Run("post_event_budget_cap_blocks_background_effect_until_tail_drains", func(t *testing.T) {
		t.Parallel()
		bgSrc := NewState(0)
		postsRan := 0
		bgRuns := 0
		var order []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					v := bgSrc.Get(cx)
					if v > 0 {
						bgRuns++
						order = append(order, "bg-eff:"+strconv.Itoa(v))
					}
					return nil
				})
				return &barrierProbeComp{}
			}),
		})
		defer hc.Close()
		hc.Settle()

		// Queue 260 postEvents (> maxPostCommitEventsPerBatch): first postEvent mutates a UI-free
		// background State read by a mounted tree Effect. That Effect must NOT outrun the tail 4 postEvents
		// via drainAppWork() at the end of Frame 1.
		for i := range maxPostCommitEventsPerBatch + 4 {
			idx := i + 1
			hc.win.pipeline.enqueuePostEvent(func() {
				postsRan++
				if idx == 1 {
					order = append(order, "post-first")
					bgSrc.Set(1)
				}
				if idx == maxPostCommitEventsPerBatch+4 {
					order = append(order, "post-last")
				}
			})
		}

		hc.Frame()
		if postsRan != maxPostCommitEventsPerBatch || bgRuns != 0 || !hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatalf("background Effect outran capped postEvents: postsRan=%d bgRuns=%d pending=%v order=%v",
				postsRan, bgRuns, hc.win.pipeline.tree.hasPendingCommitEffects(), order)
		}

		hc.Frame()
		if postsRan != maxPostCommitEventsPerBatch+4 || bgRuns != 1 {
			t.Fatalf("tail drain did not run preserved background Effect: postsRan=%d bgRuns=%d", postsRan, bgRuns)
		}
		if !slices.Equal(order, []string{"post-first", "post-last", "bg-eff:1"}) {
			t.Fatalf("order = %v, want [post-first post-last bg-eff:1]", order)
		}
	})

	t.Run("dispatch_depth_blocks_background_effect_across_enqueue_and_app_batch_until_post_events_drain", func(t *testing.T) {
		t.Parallel()
		bgSrcA := NewState(0)
		bgSrcB := NewState(0)
		gateSrc := NewState(0)
		var order []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					if v := bgSrcA.Get(cx); v > 0 {
						order = append(order, "bgA")
					}
					return nil
				})
				Effect(ic, func(cx *Cx) func() {
					if v := bgSrcB.Get(cx); v > 0 {
						order = append(order, "bgB")
					}
					return nil
				})
				return &barrierProbeComp{}
			}),
		})
		defer hc.Close()
		hc.Settle()

		// Path A (enqueueEffectNode): with dispatchDepth > 0 and a queued postEvent, mutating UI-free
		// bgSrcA must park bgA in pendingCommitEffects instead of letting drainAppWork run it early.
		hc.win.pipeline.enqueuePostEvent(func() {
			order = append(order, "post-a")
		})
		hc.win.input.dispatchDepth = 1
		bgSrcA.Set(1)
		_ = hc.win.drainAppWork()
		hc.Frame()
		if len(order) != 0 {
			t.Fatalf("enqueueEffectNode ran background Effect before postEvent under dispatchDepth>0: order=%v", order)
		}

		// Clear Path A cleanly.
		hc.win.input.dispatchDepth = 0
		hc.Frame()
		if !slices.Equal(order, []string{"post-a", "bgA"}) {
			t.Fatalf("Path A order = %v, want [post-a bgA]", order)
		}
		order = nil

		// Path B (runEffectBatch): enqueue unbound gateEff before mounted bgB while no postEvents exist;
		// when gateEff runs inside runEffectBatch, it enqueues a window postEvent under dispatchDepth=1.
		// runEffectBatch must then see hasPendingCommitOrPostBarrier() == true for bgB and park it.
		unboundSlot := &componentSlot{}
		gateH := Effect(newCx(hc.app).withScope(unboundSlot), func(cx *Cx) func() {
			if gateSrc.Get(cx) > 0 {
				hc.win.input.dispatchDepth = 1
				hc.win.pipeline.enqueuePostEvent(func() {
					order = append(order, "post-b")
				})
				order = append(order, "gate")
			}
			return nil
		})
		unboundSlot.commitMount(newCx(hc.app))
		defer gateH.Dispose()

		hc.app.Batch(func() {
			gateSrc.Set(1)
			bgSrcB.Set(1)
		})
		_ = hc.win.drainAppWork()
		if !slices.Equal(order, []string{"gate"}) {
			t.Fatalf("runEffectBatch ran bgB before newly queued postEvent: order=%v", order)
		}
		hc.win.input.dispatchDepth = 0
		hc.Frame()
		if !slices.Equal(order, []string{"gate", "post-b", "bgB"}) {
			t.Fatalf("Path B order = %v, want [gate post-b bgB]", order)
		}
	})

	t.Run("paused_hidden_window_drains_parked_background_effect_after_flush_post_events", func(t *testing.T) {
		t.Parallel()
		bgSrc := NewState(0)
		var order []string

		hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
			Width:  160,
			Height: 100,
			Root: Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					if bgSrc.Get(cx) > 0 {
						order = append(order, "bg-eff")
					}
					return nil
				})
				return &barrierProbeComp{}
			}),
		})
		defer hc.Close()
		hc.Settle()

		// Hide window so isFrameLinkPaused() == true (no OS VSync frame drives commit drains).
		hc.win.hide()
		hc.Settle()
		if !hc.win.isFrameLinkPaused() {
			t.Fatal("expected hidden window to report isFrameLinkPaused() == true")
		}

		// Queue two postEvents: post-1 writes UI-free bgSrc while post-2 is still pending (so bg-eff parks);
		// once flushPostEventsIfSafe empties postEvents, drainPostEvents must schedule a microtask that
		// drains bg-eff via drainAppWork() without waiting for a Frame().
		hc.win.pipeline.enqueuePostEvent(func() {
			order = append(order, "post-1")
			bgSrc.Set(1)
		})
		hc.win.pipeline.enqueuePostEvent(func() {
			order = append(order, "post-2")
		})
		hc.win.flushPostEventsIfSafe()
		if !slices.Equal(order, []string{"post-1", "post-2"}) {
			t.Fatalf("after flushPostEventsIfSafe order = %v, want [post-1 post-2]", order)
		}
		if !hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatal("expected bg-eff to be parked while post-2 was still queued")
		}

		// Drain app microtasks only (no Frame()): parked bg-eff must execute without starving.
		if !hc.win.drainAppWork() {
			t.Fatal("drainAppWork returned false on live hidden window")
		}
		if !slices.Equal(order, []string{"post-1", "post-2", "bg-eff"}) {
			t.Fatalf("paused hidden window starved parked background Effect: order=%v", order)
		}
		if hc.win.pipeline.tree.hasPendingCommitEffects() {
			t.Fatal("pendingCommitEffects remained non-empty after paused hidden window microtask drain")
		}
	})
}

// Covers Agent pump no-spin when parked Effect is blocked by commit barrier in hidden window,
// and quiescent convergence once the barrier clears.
func TestEffectCommitBarrierAgentPumpQuiescentAndBarrierNoSpin(t *testing.T) {
	t.Parallel()
	app := NewApp()
	defer app.closeApp()
	ovTick := NewState(0)
	bgTick := NewState(0)
	bgRuns := 0

	hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
		App:                  app,
		Width:                180,
		Height:               120,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Column(
			Mount(func(ic *InitContext) *barrierProbeComp {
				Effect(ic, func(cx *Cx) func() {
					_ = bgTick.Get(cx)
					bgRuns++
					return nil
				})
				return &barrierProbeComp{}
			}),
			Overlay(OverlaySpec{
				Position: &Point{X: 10, Y: 10},
				Content: func(cx *Cx) Element {
					return Text(strconv.Itoa(ovTick.Get(cx)))
				},
			}),
		),
	})
	defer hc.Close()
	hc.Settle()

	tree := hc.win.pipeline.tree
	// Create a state where a parked Effect exists and Layer 1a barrier is up while hasFrameWork() is false:
	// e.g. simulating paused/hidden barrier with an active build-dirty overlay whose folded flag is absent
	// or simply inFrameMutation / clean frame with parked effect.
	// First verify: parked Effect WITHOUT barrier drains via pumpWindowOnceForAgent and returns progressed=true,
	// then converges to progressed=false!
	bgRuns = 0
	eff := tree.rootNode().children[0].cold.comp.effects[0]
	eff.state = computedDirty
	tree.parkCommitEffect(eff)
	if !hc.win.pumpWindowOnceForAgent(app) {
		t.Fatal("pumpWindowOnceForAgent must report progressed=true when draining unblocked parked Effect")
	}
	if bgRuns != 1 {
		t.Fatalf("pumpWindowOnceForAgent did not drain parked Effect: bgRuns=%d", bgRuns)
	}
	if hc.win.pumpWindowOnceForAgent(app) {
		t.Fatal("pumpWindowOnceForAgent must converge to progressed=false once drained")
	}

	// Second verify: when a commit barrier IS active and hasFrameWork()==false (e.g. activeBuildTree set),
	// neither pumpWindowOnceForAgent nor flushWindowForAgent may spin or claim progress.
	eff.state = computedDirty
	tree.parkCommitEffect(eff)
	app.motion.activeBuildTree = tree
	if hc.win.pumpWindowOnceForAgent(app) {
		app.motion.activeBuildTree = nil
		t.Fatal("pumpWindowOnceForAgent spun/claimed progress while commit barrier blocked parked Effect")
	}
	hc.win.flushDiscreteInputForAgent()
	app.motion.activeBuildTree = nil
	if bgRuns != 1 {
		t.Fatalf("blocked parked Effect ran while barrier was active: bgRuns=%d", bgRuns)
	}

	// Release barrier -> flushWindowForAgent drains cleanly and converges!
	hc.win.flushDiscreteInputForAgent()
	if bgRuns != 2 || tree.hasPendingCommitEffects() {
		t.Fatalf("flushWindowForAgent did not drain parked Effect after barrier cleared: bgRuns=%d pending=%v",
			bgRuns, tree.hasPendingCommitEffects())
	}
}

// Covers Phase 2/3-only frame (baseCx == nil && len(mount) == 0) synthesizing baseCx to drain parked Effects.
func TestEffectCommitBarrierStyleOnlyFrameDrainsParkedWithNilBaseCx(t *testing.T) {
	t.Parallel()
	bgSrc := NewState(0)
	var observedTheme *Theme
	effRuns := 0

	hc := newTestCoreWithConfig(t, corebridge.HeadlessConfig{
		Width:                160,
		Height:               100,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Mount(func(ic *InitContext) *barrierProbeComp {
			Effect(ic, func(cx *Cx) func() {
				_ = bgSrc.Get(cx)
				observedTheme = cx.Theme()
				effRuns++
				return nil
			})
			return &barrierProbeComp{
				build: func(*Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(40).Background(ColorSurface).Build())
				},
			}
		}),
	})
	defer hc.Close()
	hc.Settle()
	effRuns = 0
	observedTheme = nil

	// Theme switch marks only Phase 2 dirtyStyle (zero Phase 1 build -> baseCx == nil, len(mount) == 0),
	// parking the Effect until Phase 2/3 commits, then synthesizing baseCx to drain it.
	hc.app.Batch(func() {
		hc.app.SetTheme(DarkTheme())
		bgSrc.Set(1)
	})
	hc.app.drainPost()
	if effRuns != 0 {
		t.Fatalf("visible window Effect ran before style-only frame committed: effRuns=%d", effRuns)
	}
	hc.Frame()
	if effRuns != 1 || observedTheme == nil || *observedTheme != *DarkTheme() {
		t.Fatalf("style-only frame failed to drain parked Effect with synthesized baseCx: runs=%d theme=%+v",
			effRuns, observedTheme)
	}
}

// Covers three-state host paused semantics (bare treeStore without pipeline vs windowless framePipeline
// vs real/headless window), runRoot ID rebuild & panic rollback, and activeReactiveTx drain panic guard.
func TestEffectCommitBarrierBareTreeAndHeadlessPipelineModes(t *testing.T) {
	t.Parallel()
	t.Run("bare_tree_without_pipeline_enforces_layer1_skips_layer2", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		bgSrc := NewState(0)
		bgRuns := 0

		tree.runRoot(
			Column(
				Mount(func(ic *InitContext) *barrierProbeComp {
					Effect(ic, func(cx *Cx) func() {
						_ = bgSrc.Get(cx)
						bgRuns++
						return nil
					})
					return &barrierProbeComp{}
				}),
				VirtualScroll(VirtualScrollSpec{
					Axis:       ScrollAxisVertical,
					ItemCount:  2,
					ItemExtent: 20,
					BuildItem:  func(_ *VirtualScrollContext, _ int) Element { return Div() },
				}).ID("bare-vs"),
			).ID("bare-root"),
			true,
		)
		if tree.ids.dirty {
			t.Fatal("runRoot must leave ids.dirty == false")
		}
		if _, err := tree.lookupByID("bare-root"); err != nil {
			t.Fatalf("runRoot failed to index bare-root: %v", err)
		}

		// Initial mount had bare-vs with vsDirtyBuild (Layer 1c), so the initial Effect was deferred.
		if bgRuns != 0 || !tree.hasPendingCommitEffects() {
			t.Fatalf("bare treeStore failed to defer initial Effect on Layer 1c vsDirtyBuild: bgRuns=%d pending=%v",
				bgRuns, tree.hasPendingCommitEffects())
		}

		// Clear initial VS build dirt so only Layer 2 style/layout dirt remains.
		vsID, _ := tree.lookupByID("bare-vs")
		vsNode := tree.arena.resolve(vsID)
		clearAllPostLayoutDirtyInScope(tree.rootNode(), false)
		tree.markDirty(tree.rootNode(), dirtyStyle|dirtyLayout)
		tree.markVirtualScrollDirty(vsNode, 0, vsDirtyStyleLayout)

		// Bare tree (pipeline == nil) has paused == true -> Layer 2 does NOT block mounted Effect.
		if tree.hasPendingCommitBarrier() {
			t.Fatal("bare treeStore (pipeline==nil) must skip Layer 2 style/layout barrier")
		}
		app.withPhase(phaseDraining, func() { tree.drainTreeCommitEffects(tree.baseCx()) })
		if bgRuns != 1 {
			t.Fatalf("bare treeStore blocked initial Effect on Layer 2 dirt: bgRuns=%d", bgRuns)
		}
		bgRuns = 0
		bgSrc.Set(1)
		app.drainPost()
		if bgRuns != 1 {
			t.Fatalf("bare treeStore blocked Effect on Layer 2 dirt: bgRuns=%d", bgRuns)
		}

		// Layer 1 (VS vsDirtyBuild / ids.dirty) MUST block even on bare treeStore.
		tree.markVirtualScrollDirty(vsNode, 0, vsDirtyBuild)
		if !tree.hasPendingCommitBarrier() {
			t.Fatal("bare treeStore must enforce Layer 1c vsDirtyBuild barrier")
		}
		clearAllPostLayoutDirtyInScope(tree.rootNode(), false)
		tree.ids.dirty = true
		if !tree.hasPendingCommitBarrier() {
			t.Fatal("bare treeStore must enforce Layer 1a ids.dirty barrier")
		}
	})

	t.Run("windowless_pipeline_enforces_both_layer1_and_layer2", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		bgSrc := NewState(0)
		bgRuns := 0

		el := Mount(func(ic *InitContext) *barrierProbeComp {
			Effect(ic, func(cx *Cx) func() {
				_ = bgSrc.Get(cx)
				bgRuns++
				return nil
			})
			return &barrierProbeComp{
				build: func(*Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(40).Background(ColorSurface).Build())
				},
			}
		})
		pipe.runSyncFrame(el, 120, 80, 1)
		bgRuns = 0

		// Windowless pipeline (pipeline != nil && win == nil) has paused == false: Layer 2 blocks until runSyncFrame.
		app.Batch(func() {
			tree.onThemeChanged()
			bgSrc.Set(1)
		})
		app.drainPost()
		if bgRuns != 0 {
			t.Fatalf("windowless pipeline failed to enforce Layer 2 barrier: bgRuns=%d", bgRuns)
		}
		pipe.runSyncFrame(el, 120, 80, 1)
		if bgRuns != 1 {
			t.Fatalf("windowless pipeline did not drain parked Effect on runSyncFrame: bgRuns=%d", bgRuns)
		}
	})

	t.Run("run_root_panic_rollback_and_active_tx_drain_panic_guards", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		phase := NewState(0)
		var propRef ReadSource[int]

		rootEl := Func(func(cx *Cx) Element {
			v := phase.Get(cx)
			return Column(
				MountWith(v, func(_ *InitContext, prop ReadSource[int]) *barrierProbeComp {
					propRef = prop
					return &barrierProbeComp{
						build: func(bcx *Cx) Element { return Text(strconv.Itoa(prop.Get(bcx))) },
					}
				}),
				Func(func(*Cx) Element {
					if v == 1 {
						panic("run-root-boom")
					}
					return Div()
				}),
			)
		})
		tree.runRoot(rootEl, true)
		phase.Set(1)
		var caught any
		func() {
			defer func() { caught = recover() }()
			tree.runRoot(rootEl, false)
		}()
		if caught != "run-root-boom" {
			t.Fatalf("caught = %v, want run-root-boom", caught)
		}
		if propRef.Peek() != 0 {
			t.Fatalf("runRoot panic leaked propsSlot=%d, want 0", propRef.Peek())
		}

		// Defensive panic when entering drain paths with an uncommitted activeReactiveTx.
		tree.beginFrameReactiveTx()
		defer tree.commitFrameReactiveTx()

		assertPanicsWith := func(label string, fn func()) {
			t.Helper()
			var r any
			func() {
				defer func() { r = recover() }()
				fn()
			}()
			if r == nil || !strings.Contains(errors.New(strings.TrimSpace(toStringAny(r))).Error(), "frame reactive tx") {
				t.Fatalf("%s panic = %v, want frame reactive tx assertion", label, r)
			}
		}

		slot := &componentSlot{ownerTree: tree, ownerNodeID: tree.root}
		eff := &effectNode{app: app, scope: slot, state: computedDirty, activated: true, fn: func(*Cx) func() { return nil }}
		tree.parkCommitEffect(eff)

		assertPanicsWith("drainCommitLifecycle", func() {
			pipe.drainCommitLifecycle(nil, nil, nil, nil, tree.baseCx(), false)
		})
		assertPanicsWith("commitReconcileLifecycle", func() {
			commitReconcileLifecycle(tree, newPhase1State(tree), tree.baseCx())
		})
		assertPanicsWith("drainTreeCommitEffects", func() {
			app.withPhase(phaseDraining, func() {
				tree.drainTreeCommitEffects(tree.baseCx())
			})
		})
	})
}

func toStringAny(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case error:
		return x.Error()
	default:
		return ""
	}
}

// Covers inline-cap (8) -> map slow-path (9) transitions, duplicate-key idempotency,
// cross-frame buffer reuse, and full rollback across all 11 tx logs and effectSeenSet.
func TestFrameReactiveTxAndSelectorDepSlowPathCapAndReuse(t *testing.T) {
	t.Parallel()
	t.Run("all_eleven_tx_logs_cap_overflow_overwrite_and_reuse", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		const count = reactiveTxInlineCap + 1 // 9: exercises inline cap=8 and map spill at cap+1=9.
		props := make([]*propsSlot[int], count)
		envNodes := make([]*RenderNode, count)
		envScopes := make([]*envScope, count)
		themeNodes := make([]*RenderNode, count)
		compSrcs := make([]*State[int], count)
		comps := make([]*Computed[int], count)
		sels := make([]*Selector[int], count)
		trackers := make([]*ReadTracker, count)
		anims := make([]*Animated[float32], count)
		resSubs := make([]*resourceSourceSub, count)
		effs := make([]*effectNode, count)
		nodeSubs := make([]*nodeSubscriber, count)

		envKey := NewEnvironmentKey("slow")
		for i := range count {
			props[i] = newPropsSlot(i)
			props[i].src.ownerApp = app

			en := tree.arena.alloc()
			en.kind = kindDiv
			en.parentPtr = tree.rootNode()
			sc := &envScope{keyID: envKey.id, val: "init", dep: &sourceCore{ownerApp: app}}
			en.ensureCold().envScopes = []nodeEnvScope{{scope: sc, equal: func(a, b any) bool { return a == b }}}
			envNodes[i] = en
			envScopes[i] = sc

			tn := tree.arena.alloc()
			tn.kind = kindDiv
			tn.parentPtr = tree.rootNode()
			tn.ensureCold().theme = &themeScopeCold{override: LightTheme(), dep: &sourceCore{ownerApp: app}}
			themeNodes[i] = tn

			src := NewState(i)
			compSrcs[i] = src
			comps[i] = NewComputed(func(rc ReadContext) int { return src.Get(rc) })
			sels[i] = NewSelector(func(rc ReadContext) int { return src.Get(rc) })
			trackers[i] = NewReadTracker()
			trackers[i].Replace(newCx(app), func(rc ReadContext) { _ = src.Get(rc) })

			anims[i] = &Animated[float32]{targetRaw: float32(i)}
			anims[i].src.ownerApp = app

			resSubs[i] = &resourceSourceSub{app: app, state: computedClean}

			slot := &componentSlot{ownerTree: tree, ownerNodeID: tree.root}
			effs[i] = &effectNode{app: app, scope: slot, state: computedClean, activated: true, queueKind: effQueueNone}

			nsNode := tree.arena.alloc()
			nsNode.kind = kindFunc
			nsNode.parentPtr = tree.rootNode()
			ns := &nodeSubscriber{tree: tree, nodeID: nsNode.id, kind: subReconcile, state: computedClean}
			nsNode.ensureCold().buildSub = ns
			rec := ns.beginRecord()
			rec.record(&src.src)
			ns.commitRecord()
			nodeSubs[i] = ns
		}

		// Run two rounds: round 0 hits inline->map spill (cap=8 -> cap+1=9),
		// round 1 exercises cross-frame map reuse + rollback!
		for round := range 2 {
			tree.beginFrameReactiveTx()
			tx := &tree.reactiveTx
			for i := range count {
				// Record twice per item to exercise both fresh insert and duplicate-key overwrite guard.
				for rep := range 2 {
					props[i].updateInReconcile(100 + i + rep)
					tx.recordEnvScope(envNodes[i])
					envScopes[i].val = "mut"
					tx.recordEnvParent(envScopes[i])
					envScopes[i].parent = envScopes[(i+1)%count]
					tx.recordThemeScope(themeNodes[i])
					themeNodes[i].cold.theme.override = DarkTheme()
					_ = comps[i].Get(newCx(app))
					_ = sels[i].Is(newCx(app), i)
					trackers[i].Reset()
					anims[i].AnimateTo(newCx(app), float32(200+i+rep), Timing{})
					resSubs[i].markDirtyOrCheck(true)
					tx.recordEffectState(effs[i])
					effs[i].state = computedDirty
					rec := nodeSubs[i].beginRecord()
					rec.record(&compSrcs[(i+1)%count].src)
					nodeSubs[i].commitRecord()
				}
			}
			// Verify all 11 logs spilled into map index cleanly.
			if tx.propsLog.index == nil || tx.envLog.index == nil || tx.envParentLog.index == nil ||
				tx.themeLog.index == nil || tx.computedLog.index == nil || tx.selectorLog.index == nil ||
				tx.trackerLog.index == nil || tx.animatedLog.index == nil || tx.resourceLog.index == nil ||
				tx.effectStateLog.index == nil || tx.nodeSubLog.index == nil {
				t.Fatalf("round %d: expected all 11 tx logs to spill into map at cap+1=%d", round, count)
			}
			if round == 0 {
				tree.rollbackFrameReactiveTx()
				for i := range count {
					if props[i].Peek() != i {
						t.Fatalf("props[%d] = %d, want %d", i, props[i].Peek(), i)
					}
					if envScopes[i].val != "init" || envScopes[i].parent != nil {
						t.Fatalf("env[%d] not restored: val=%v parent=%v", i, envScopes[i].val, envScopes[i].parent)
					}
					if *themeNodes[i].cold.theme.override != *LightTheme() {
						t.Fatalf("theme[%d] not restored", i)
					}
					if comps[i].core.hasValue || sels[i].sel.core.hasValue {
						t.Fatalf("computed/selector[%d] not restored", i)
					}
					if len(trackers[i].deps) != 1 {
						t.Fatalf("tracker[%d] deps = %d, want 1", i, len(trackers[i].deps))
					}
					if anims[i].targetRaw != float32(i) {
						t.Fatalf("anim[%d] = %v, want %v", i, anims[i].targetRaw, float32(i))
					}
					if resSubs[i].state != computedClean || effs[i].state != computedClean {
						t.Fatalf("res/eff[%d] not restored", i)
					}
					if len(nodeSubs[i].deps) != 1 || nodeSubs[i].deps[0].dep != &compSrcs[i].src {
						t.Fatalf("nodeSub[%d] deps not restored", i)
					}
				}
			} else {
				tree.commitFrameReactiveTx()
				if len(tx.propsLog.entries) != 0 || len(tx.nodeSubLog.entries) != 0 {
					t.Fatal("commitFrameReactiveTx did not clear tx entries")
				}
			}
		}
	})

	t.Run("effect_seen_set_slow_path_cap_and_overflow", func(t *testing.T) {
		t.Parallel()
		app := NewApp()
		defer app.closeApp()
		tree := newTreeStore(app)
		pipe := newFramePipeline(tree, nil)
		pipe.runSyncFrame(Div(), 100, 80, 1)

		// effectSeenSet: 10 effects in commitEffectDrain panic unwind spills inline[8] -> map cleanly.
		slot := &componentSlot{ownerTree: tree, ownerNodeID: tree.root}
		const nEffs = 10
		nodes := make([]*effectNode, nEffs)
		for i := range nEffs {
			idx := i
			nodes[i] = &effectNode{
				app:       app,
				scope:     slot,
				state:     computedDirty,
				activated: true,
				queueKind: effQueueTreeCommit,
				fn: func(*Cx) func() {
					if idx == 0 {
						panic("spill-panic")
					}
					return nil
				},
			}
		}
		tree.pendingCommitEffects = append(tree.pendingCommitEffects, nodes...)
		var caught any
		app.withPhase(phaseDraining, func() {
			defer func() { caught = recover() }()
			drain := tree.beginCommitEffectDrain()
			drain.attach()
			completed := false
			defer drain.finish(&completed)
			// Duplicate entry into pendingCommitEffects before panic to exercise map duplicate hit.
			tree.parkCommitEffect(nodes[nEffs-1])
			tree.runCommitEffectBatch(drain, tree.baseCx())
			completed = true
		})
		if caught != "spill-panic" {
			t.Fatalf("caught = %v, want spill-panic", caught)
		}
		if len(tree.pendingCommitEffects) != nEffs-1 {
			t.Fatalf("pendingCommitEffects len after spill panic = %d, want %d", len(tree.pendingCommitEffects), nEffs-1)
		}
		// Verify host paused check for hidden/closed/realWindowHost visibility branches.
		win := &Window{host: &realWindowHost{platVisible: false}}
		if !win.isFrameLinkPaused() {
			t.Fatal("expected platVisible=false window to report frame link paused")
		}
		win.host.platVisible = true
		if win.isFrameLinkPaused() {
			t.Fatal("expected visible non-occluded window to report frame link active")
		}
		win.closed = true
		if !win.isFrameLinkPaused() {
			t.Fatal("expected closed window to report frame link paused")
		}
		_ = platform.MotionFull
	})
}
