package core

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type sliceErr []string

func (e sliceErr) Error() string { return strings.Join(e, ",") }

type mockResource struct {
	activated int
	disposed  int
}

func (r *mockResource) activate(*Cx) { r.activated++ }
func (r *mockResource) dispose()     { r.disposed++ }

func expectErrorBoundaryPanic(t *testing.T, fn func()) any {
	t.Helper()
	var got any
	func() {
		defer func() { got = recover() }()
		fn()
	}()
	if got == nil {
		t.Fatal("expected panic, got nil")
	}
	return got
}

func collectErrorChain(err error) []error {
	if err == nil {
		return nil
	}
	var out []error
	var walk func(e error)
	walk = func(e error) {
		if e == nil {
			return
		}
		out = append(out, e)
		if u, ok := e.(interface{ Unwrap() []error }); ok {
			for _, sub := range u.Unwrap() {
				walk(sub)
			}
			return
		}
		if sub := errors.Unwrap(e); sub != nil {
			walk(sub)
		}
	}
	walk(err)
	return out
}

func hasErrorInChain(err, target error) bool {
	return slices.ContainsFunc(collectErrorChain(err), func(e error) bool {
		if e == nil || target == nil {
			return false
		}
		return e.Error() == target.Error()
	})
}

func findFirstKind(n *RenderNode, kind nodeKind) *RenderNode {
	if n == nil {
		return nil
	}
	if n.kind == kind {
		return n
	}
	for _, ch := range n.children {
		if got := findFirstKind(ch, kind); got != nil {
			return got
		}
	}
	return nil
}

func findNodeByID(n *RenderNode, id string) *RenderNode {
	if n == nil {
		return nil
	}
	if n.cold != nil && n.cold.explicitID == id {
		return n
	}
	for _, ch := range n.children {
		if got := findNodeByID(ch, id); got != nil {
			return got
		}
	}
	return nil
}

func sceneActiveMarkID(sc *scene.Scene) uint64 {
	return reflect.ValueOf(sc).Elem().FieldByName("activeMarkID").Uint()
}

func TestErrorBoundaryPhase1BasicsAndNilSlots(t *testing.T) {
	t.Parallel()

	// Nil receiver guards on fluent methods.
	var nilEB *ErrorBoundaryElement
	if nilEB.ResetKey(1) != nil || nilEB.OnError(func(error) {}) != nil ||
		nilEB.Key("k") != nil || nilEB.GlobalKey(NewGlobalKey()) != nil || nilEB.ID("id") != nil {
		t.Fatal("nil ErrorBoundaryElement methods must return nil")
	}
	if Fail(nil) != emptySlotSingleton {
		t.Fatal("Fail(nil) must return emptySlotSingleton")
	}

	// Fail(err) inside container and build panic both transition to fallback.
	boom := errors.New("phase1-boom")
	var gotErr error
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div(Text("ok"), Fail(boom))
			},
			func(err error, _ func()) Element {
				gotErr = err
				return Text("fallback-ui").ID("fb")
			},
		).Key("eb-k").ID("eb-id"),
	})
	defer hc.Close()
	if ebInfo, err := hc.Inspect("eb-id"); err != nil || ebInfo.Key != "eb-k" {
		t.Fatalf("eb-id inspect = %+v err=%v", ebInfo, err)
	}
	if gotErr == nil || gotErr.Error() != boom.Error() {
		t.Fatalf("fallback err = %v, want %v", gotErr, boom)
	}
	info, err := hc.Inspect("fb")
	if err != nil || info.Text == nil || info.Text.Content != "fallback-ui" {
		t.Fatalf("fallback inspect = %+v, err=%v", info, err)
	}

	// Nil build / nil fallback act as empty slots and unsubscribe old build deps.
	oldState := NewState(1)
	useNilFallback := NewState(false)
	buildCalls := 0
	hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: Func(func(cx *Cx) Element {
			var fb func(error, func()) Element
			if !useNilFallback.Get(cx) {
				fb = func(error, func()) Element { return Text("fb") }
			}
			return ErrorBoundary(
				func(bcx *Cx) Element {
					buildCalls++
					v := oldState.Get(bcx)
					if v == 2 {
						panic("build-panic")
					}
					return Text(fmt.Sprintf("v=%d", v)).ID("body")
				},
				fb,
			)
		}),
	})
	defer hc2.Close()
	if buildCalls != 1 {
		t.Fatalf("initial buildCalls = %d, want 1", buildCalls)
	}
	// Transition to nil fallback: old body removed, children empty, and oldState unsubscribed.
	useNilFallback.Set(true)
	oldState.Set(2)
	hc2.Frame()
	ebNode2 := findFirstKind(hc2.win.pipeline.tree.rootNode(), kindErrorBoundary)
	if ebNode2 == nil || len(ebNode2.children) != 0 {
		t.Fatalf("expected empty children after nil fallback, got %+v", ebNode2)
	}
	if _, err := hc2.Inspect("body"); err == nil {
		t.Fatal("expected old body to be cleared on fallback transition")
	}
	bcBefore := buildCalls
	oldState.Set(3)
	hc2.Frame()
	if buildCalls != bcBefore {
		t.Fatalf("oldState mutation woke failed boundary build: %d -> %d", bcBefore, buildCalls)
	}

	// Healthy boundary (!b.failed) switching to build == nil clears old child, unsubscribes deps, and stays clean.
	nilBodyState := NewState(1)
	useNilBuild := NewState(false)
	nilBodyRuns := 0
	hcNilBuild := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if useNilBuild.Get(cx) {
				return ErrorBoundary(nil, func(error, func()) Element { return Text("unused") })
			}
			return ErrorBoundary(
				func(bcx *Cx) Element {
					nilBodyRuns++
					return Text(fmt.Sprintf("alive-%d", nilBodyState.Get(bcx))).ID("alive")
				},
				func(error, func()) Element { return Text("unused") },
			)
		}),
	})
	defer hcNilBuild.Close()
	if _, err := hcNilBuild.Inspect("alive"); err != nil {
		t.Fatalf("expected alive node initially: %v", err)
	}
	useNilBuild.Set(true)
	hcNilBuild.Frame()
	ebNil := findFirstKind(hcNilBuild.win.pipeline.tree.rootNode(), kindErrorBoundary)
	if ebNil == nil || len(ebNil.children) != 0 {
		t.Fatalf("expected empty children after nil build, got %+v", ebNil)
	}
	if _, err := hcNilBuild.Inspect("alive"); err == nil {
		t.Fatal("expected alive node to be unmounted after nil build")
	}
	runsBeforeNil := nilBodyRuns
	nilBodyState.Set(2)
	hcNilBuild.Frame()
	if nilBodyRuns != runsBeforeNil {
		t.Fatalf("nilBodyState mutation woke nil build boundary: %d -> %d", runsBeforeNil, nilBodyRuns)
	}
	if hcNilBuild.win.pipeline.hasFrameWork() {
		t.Fatal("expected clean frame after switching to nil build")
	}

	// Parent closure update must not freeze boundary fallback.
	label := NewState("first")
	hc3 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			lbl := label.Get(cx)
			return ErrorBoundary(
				func(*Cx) Element { return Fail(boom) },
				func(error, func()) Element { return Text(lbl).ID("lbl") },
			)
		}),
	})
	defer hc3.Close()
	label.Set("second")
	hc3.Frame()
	info3, err := hc3.Inspect("lbl")
	if err != nil || info3.Text == nil || info3.Text.Content != "second" {
		t.Fatalf("updated parent closure did not refresh fallback: %+v err=%v", info3, err)
	}

	// Migrating a failed ErrorBoundary across WithEnvironment re-runs fallback scope Effect with new env.
	envKey := NewEnvironmentKey("default")
	ebGK := NewGlobalKey()
	move := NewState(false)
	var seenEnvs []string
	var effRuns int
	envChild := Mount(func(ic *InitContext) *probeComp {
		Effect(ic, func(cx *Cx) func() {
			effRuns++
			seenEnvs = append(seenEnvs, ReadEnvironment(cx, envKey))
			return nil
		})
		return &probeComp{
			buildFn: func(cx *Cx) Element {
				return Text(ReadEnvironment(cx, envKey)).ID("env-text")
			},
		}
	})
	hc4 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			eb := ErrorBoundary(
				func(*Cx) Element { return Fail(boom) },
				func(error, func()) Element { return envChild },
			).GlobalKey(ebGK)
			if !move.Get(cx) {
				return WithEnvironment(envKey, "env-A", Div(eb))
			}
			return WithEnvironment(envKey, "env-B", Column(Text("header"), eb))
		}),
	})
	defer hc4.Close()
	if !slices.Equal(seenEnvs, []string{"env-A"}) {
		t.Fatalf("initial seenEnvs = %v, want [env-A]", seenEnvs)
	}
	move.Set(true)
	hc4.Frame()
	if effRuns < 2 || seenEnvs[len(seenEnvs)-1] != "env-B" {
		t.Fatalf("migrated failed boundary fallback effect did not re-run with env-B: runs=%d seen=%v", effRuns, seenEnvs)
	}
	info4, err := hc4.Inspect("env-text")
	if err != nil || info4.Text == nil || info4.Text.Content != "env-B" {
		t.Fatalf("migrated fallback text = %+v err=%v, want env-B", info4, err)
	}
}

func TestErrorBoundaryComputedCheckOnlyPanics(t *testing.T) {
	t.Parallel()

	// Case A: !b.failed, build reads Computed, frame 2 triggers check-only panic.
	srcA := NewState(1)
	compA := NewComputed(func(rc ReadContext) int {
		v := srcA.Get(rc)
		if v == 2 {
			panic("computed-build-boom")
		}
		return v
	})
	var errA error
	hcA := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(cx *Cx) Element { return Text(fmt.Sprintf("%d", compA.Get(cx))) },
			func(err error, _ func()) Element {
				errA = err
				return Text("recovered-A").ID("fbA")
			},
		),
	})
	defer hcA.Close()
	srcA.Set(2)
	hcA.Frame()
	if errA == nil || !strings.Contains(errA.Error(), "computed-build-boom") {
		t.Fatalf("Case A err = %v, want computed-build-boom", errA)
	}
	if info, err := hcA.Inspect("fbA"); err != nil || info.Text.Content != "recovered-A" {
		t.Fatalf("Case A inspect = %+v err=%v", info, err)
	}

	// Case B: b.failed, fallback buildSub reads Computed, frame 2 triggers check-only panic ->
	// rolls back old fallback and throws single-layer boundaryDoubleError.
	origB := errors.New("orig-B")
	var gotB error
	srcB := NewState(1)
	compB := NewComputed(func(rc ReadContext) int {
		v := srcB.Get(rc)
		if v == 2 {
			panic("computed-fb-boom")
		}
		return v
	})
	appB := NewApp()
	treeB := newTreeStore(appB)
	pipeB := newFramePipeline(treeB, nil)
	rootElB := ErrorBoundary(
		func(*Cx) Element {
			return ErrorBoundary(
				func(*Cx) Element { return Fail(origB) },
				func(error, func()) Element { return Text("fb-old").ID("fb-old") },
			)
		},
		func(err error, _ func()) Element {
			gotB = err
			return Text("outer-B")
		},
	)
	pipeB.runSyncFrame(rootElB, 200, 100, 1)
	innerEB := findFirstKind(treeB.rootNode().children[0], kindErrorBoundary)
	if innerEB == nil {
		t.Fatal("missing inner error boundary")
	}
	innerEB.boundaryCold().fallback = func(error, func()) Element {
		return Text("new-fb-should-not-run")
	}
	// Subscribe innerEB.buildSub to compB so srcB.Set(2) places buildSub in computedCheck.
	rec := innerEB.cold.buildSub.beginRecord()
	rec.record(&compB.core)
	_ = compB.Get(&computedContext{app: appB})
	innerEB.cold.buildSub.commitRecord()
	srcB.Set(2)
	// Clear dirtyReconcile on innerEB while keeping subDirtyReconcile on root so boundarySubNeedsRun runs.
	innerEB.dirty &^= dirtyReconcile
	treeB.rootNode().dirty |= subDirtyReconcile
	pipeB.runSyncFrame(rootElB, 200, 100, 1)
	var dbe boundaryDoubleError
	if !errors.As(gotB, &dbe) {
		t.Fatalf("expected boundaryDoubleError, got %T: %v", gotB, gotB)
	}
	if !errors.Is(dbe.original, origB) || !strings.Contains(dbe.fallback.Error(), "computed-fb-boom") {
		t.Fatalf("unexpected double error chain: original=%v fallback=%v", dbe.original, dbe.fallback)
	}
	if _, nested := errors.AsType[boundaryDoubleError](dbe.fallback); nested {
		t.Fatalf("fallback double-wrapped inner error: %v", gotB)
	}

	// Case B2: without outer boundary, boundarySubNeedsRun clears innerEB.children on rollback and reclaims arena on commit.
	srcB2 := NewState(1)
	compB2 := NewComputed(func(rc ReadContext) int {
		v := srcB2.Get(rc)
		if v == 2 {
			panic("computed-fb-b2")
		}
		return v
	})
	appB2 := NewApp()
	treeB2 := newTreeStore(appB2)
	pipeB2 := newFramePipeline(treeB2, nil)
	rootElB2 := ErrorBoundary(
		func(*Cx) Element { return Fail(origB) },
		func(error, func()) Element { return Text("fb-b2") },
	)
	pipeB2.runSyncFrame(rootElB2, 200, 100, 1)
	ebB2 := treeB2.rootNode()
	recB2 := ebB2.cold.buildSub.beginRecord()
	recB2.record(&compB2.core)
	_ = compB2.Get(&computedContext{app: appB2})
	ebB2.cold.buildSub.commitRecord()
	srcB2.Set(2)
	ebB2.dirty &^= dirtyReconcile
	ebB2.dirty |= subDirtyReconcile
	pvB2 := expectErrorBoundaryPanic(t, func() { pipeB2.runSyncFrame(rootElB2, 200, 100, 1) })
	var dbeB2 boundaryDoubleError
	if errB2, ok := pvB2.(error); !ok || !errors.As(errB2, &dbeB2) {
		t.Fatalf("expected boundaryDoubleError without outer boundary, got %T (%v)", pvB2, pvB2)
	}
	if len(ebB2.children) != 0 {
		t.Fatalf("boundarySubNeedsRun failed to clear children on rollback: len=%d", len(ebB2.children))
	}

	srcB3 := NewState(1)
	compB3 := NewComputed(func(rc ReadContext) int {
		v := srcB3.Get(rc)
		if v == 2 {
			panic("computed-fb-b3")
		}
		return v
	})
	appB3 := NewApp()
	treeB3 := newTreeStore(appB3)
	pipeB3 := newFramePipeline(treeB3, nil)
	rootElB3 := ErrorBoundary(
		func(*Cx) Element { return Fail(origB) },
		func(error, func()) Element { return Text("fb-b3") },
	)
	pipeB3.runSyncFrame(rootElB3, 200, 100, 1)
	ebB3 := treeB3.rootNode()
	recB3 := ebB3.cold.buildSub.beginRecord()
	recB3.record(&compB3.core)
	_ = compB3.Get(&computedContext{app: appB3})
	ebB3.cold.buildSub.commitRecord()
	srcB3.Set(2)
	ebB3.dirty &^= dirtyReconcile
	stB3 := newPhase1State(treeB3)
	_ = expectErrorBoundaryPanic(t, func() {
		treeB3.reconcileExistingBoundary(stB3, ebB3, ebB3.boundaryCold(), treeB3.baseCx(), "", ColorText, nil)
	})
	treeB3.finalizeDetached(stB3)
	commitReconcileLifecycle(treeB3, stB3, treeB3.baseCx())
	if treeB3.arena.liveCount != 1 {
		t.Fatalf("boundarySubNeedsRun detach did not reclaim old fallback child: liveCount=%d want 1", treeB3.arena.liveCount)
	}

	// Case C: Phase 2 PaintBindings reads Computed, frame 2 triggers check-only panic in paintSubNeedsRunSafe.
	srcC := NewState(1)
	compC := NewComputed(func(rc ReadContext) Color {
		v := srcC.Get(rc)
		if v == 2 {
			panic("computed-paint-boom")
		}
		return RGB(0x112233)
	})
	var errC error
	hcC := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div().Style(NewStyle().Width(50).Height(20).Build()).Paint(PaintBindings{
					Background: compC,
				})
			},
			func(err error, _ func()) Element {
				errC = err
				return Text("recovered-C").ID("fbC")
			},
		),
	})
	defer hcC.Close()
	srcC.Set(2)
	hcC.Frame()
	if errC == nil || !strings.Contains(errC.Error(), "computed-paint-boom") {
		t.Fatalf("Case C err = %v, want computed-paint-boom", errC)
	}
}

func TestErrorBoundaryOnErrorVerifyOnlyAndSyncArena(t *testing.T) {
	t.Parallel()

	// 1. OnError fires once in phaseDraining across runFrame and runSyncFrame (including fallback==nil and root==nil).
	app1 := NewApp()
	var runFramePhase framePhase
	var seen []error
	boom := errors.New("onerror-boom")
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		App: app1,
		Root: ErrorBoundary(
			func(*Cx) Element { return Fail(boom) },
			nil,
		).OnError(func(err error) {
			runFramePhase = app1.phase
			seen = append(seen, err)
		}),
	})
	t.Cleanup(hc.Close)
	if len(seen) != 1 || !errors.Is(seen[0], boom) || runFramePhase != phaseDraining {
		t.Fatalf("runFrame OnError seen=%v phase=%v, want [%v] phaseDraining", seen, runFramePhase, boom)
	}
	// Trigger second frame with no change: OnError must not fire again.
	hc.Frame()
	if len(seen) != 1 {
		t.Fatalf("OnError fired more than once: %d", len(seen))
	}

	// Verify OnError fires once in phaseDraining for Phase 2, Phase 3a, and Phase 4a recoveries.
	for _, phase := range []string{"phase2", "phase3a", "phase4a"} {
		t.Run("on_error_"+phase, func(t *testing.T) {
			t.Parallel()
			ap := NewApp()
			var gotPhase framePhase
			var count int
			var gotErr error
			failP2 := NewState(false)
			h := newTestHeadless(t, corebridge.HeadlessConfig{
				App:                  ap,
				VerifyIncrementalSet: phase == "phase3a" || phase == "phase4a",
				VerifyIncremental:    false,
				Root: ErrorBoundary(
					func(*Cx) Element {
						if phase == "phase2" {
							return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if failP2.Get(rc) {
										panic("oe-p2")
									}
									return RGB(0x111111)
								}),
							})
						}
						if phase == "phase3a" {
							return Text("oe-t").ID("oe-t")
						}
						return Div().Style(NewStyle().Width(20).Height(20).Build()).ID("oe-d")
					},
					func(error, func()) Element { return Text("oe-fb") },
				).OnError(func(err error) {
					gotPhase = ap.phase
					gotErr = err
					count++
				}),
			})
			defer h.Close()
			switch phase {
			case "phase2":
				failP2.Set(true)
			case "phase3a":
				tn := findNodeByID(h.win.pipeline.tree.rootNode(), "oe-t")
				h.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
					if id == tn.id {
						panic("oe-p3a")
					}
					return layout.Size[float32]{}, false
				}
				h.win.pipeline.tree.layout.MarkDirty(tn.layoutID)
				h.win.pipeline.tree.markDirty(tn, dirtyLayout)
			case "phase4a":
				dn := findNodeByID(h.win.pipeline.tree.rootNode(), "oe-d")
				h.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
					if n == dn {
						panic("oe-p4a")
					}
				}
				h.win.pipeline.render.visualStale = true
			}
			h.Frame()
			if count != 1 || gotPhase != phaseDraining || gotErr == nil {
				t.Fatalf("%s OnError count=%d phase=%v err=%v, want 1 phaseDraining non-nil", phase, count, gotPhase, gotErr)
			}
			h.Frame()
			if count != 1 {
				t.Fatalf("%s OnError fired more than once: %d", phase, count)
			}
		})
	}

	// Verify phaseDraining via runSyncFrame including root==nil exit.
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	var syncPhase framePhase
	var syncCount int
	pipe.runSyncFrame(ErrorBoundary(
		func(*Cx) Element { return Fail(boom) },
		nil,
	).OnError(func(error) {
		syncPhase = app.phase
		syncCount++
	}), 200, 100, 1)
	if syncCount != 1 || syncPhase != phaseDraining {
		t.Fatalf("runSyncFrame OnError count=%d phase=%v, want 1 phaseDraining", syncCount, syncPhase)
	}
	var emptyRootPhase framePhase
	var emptyRootCount int
	pipeEmpty := newFramePipeline(newTreeStore(app), nil)
	pipeEmpty.enqueueBoundaryError(func(error) {
		emptyRootPhase = app.phase
		emptyRootCount++
	}, boom)
	pipeEmpty.runSyncFrame(nil, 200, 100, 1)
	if emptyRootCount != 1 || emptyRootPhase != phaseDraining {
		t.Fatalf("runSyncFrame root==nil OnError count=%d phase=%v, want 1 phaseDraining", emptyRootCount, emptyRootPhase)
	}

	// runSyncFrame unmounting plain Div/Text strictly reclaims arena.liveCount.
	showTree := NewState(true)
	rootEl := Func(func(cx *Cx) Element {
		if !showTree.Get(cx) {
			return nil
		}
		return Div(Text("a"), Text("b"), Div(Text("c")))
	})
	pipe.runSyncFrame(rootEl, 200, 100, 1)
	if tree.arena.liveCount == 0 {
		t.Fatal("expected non-zero liveCount before unmount")
	}
	showTree.Set(false)
	pipe.runSyncFrame(rootEl, 200, 100, 1)
	// Only the persistent root Func node remains alive; all 5 Div/Text descendants were reclaimed.
	if tree.arena.liveCount != 1 {
		t.Fatalf("arena.liveCount leaked after runSyncFrame unmount: got %d, want 1", tree.arena.liveCount)
	}
	tree.rootSub.state = computedDirty
	pipe.runSyncFrame(nil, 200, 100, 1)
	if tree.arena.liveCount != 0 {
		t.Fatalf("arena.liveCount leaked after root unmount to nil: %d", tree.arena.liveCount)
	}

	// 2. verifyOnly pipeline under phaseVerifyReadOnly never mutates app.phase and never invokes OnError.
	refApp := NewApp()
	refTree := newVerifyTreeStore(refApp)
	refPipe := newVerifyFramePipeline(refTree, nil)
	verifyOnErrCalls := 0
	verifyMounts := 0
	verifyUnmounts := 0
	propUpdates := NewState(1)
	refRoot := ErrorBoundary(
		func(cx *Cx) Element {
			return MountWith(propUpdates.Get(cx), func(*InitContext, ReadSource[int]) *probeComp {
				return &probeComp{
					mountFn:   func(*Cx) { verifyMounts++ },
					unmountFn: func() { verifyUnmounts++ },
					buildFn:   func(*Cx) Element { return Fail(boom) },
				}
			})
		},
		func(error, func()) Element { return Text("verify-fb") },
	).OnError(func(error) { verifyOnErrCalls++ })

	refApp.withPhase(phaseVerifyReadOnly, func() {
		refPipe.runSyncFrame(refRoot, 200, 100, 1)
		if refApp.phase != phaseVerifyReadOnly {
			t.Fatalf("app.phase mutated to %v during verifyOnly recovery", refApp.phase)
		}
	})
	if verifyOnErrCalls != 0 || verifyMounts != 0 || verifyUnmounts != 0 {
		t.Fatalf("verifyOnly ran side effects: onErr=%d mount=%d unmount=%d", verifyOnErrCalls, verifyMounts, verifyUnmounts)
	}
	if refTree.arena.liveCount != 2 {
		t.Fatalf("verifyOnly Phase 1 rollback leaked arena nodes: liveCount=%d want 2", refTree.arena.liveCount)
	}

	// Verify verifyOnly reclaims private refTree.arena nodes when Phase 1 unmounts via st.pendingUnmount.
	refTreeU := newVerifyTreeStore(refApp)
	refPipeU := newVerifyFramePipeline(refTreeU, nil)
	refApp.withPhase(phaseVerifyReadOnly, func() {
		refPipeU.runSyncFrame(Div(Text("a"), Text("b")).Key("k1"), 200, 100, 1)
		if refTreeU.arena.liveCount != 3 {
			t.Fatalf("verifyOnly initial liveCount = %d, want 3", refTreeU.arena.liveCount)
		}
		refTreeU.rootSub.state = computedDirty
		refPipeU.runSyncFrame(Text("c").Key("k2"), 200, 100, 1)
		if refApp.phase != phaseVerifyReadOnly {
			t.Fatalf("app.phase mutated to %v during verifyOnly unmount", refApp.phase)
		}
	})
	if refTreeU.rootNode() == nil || refTreeU.rootNode().cold.text == nil || refTreeU.rootNode().cold.text.content != "c" {
		t.Fatalf("verifyOnly unmount did not replace root with Text(c)")
	}
	if refTreeU.arena.liveCount != 1 {
		t.Fatalf("verifyOnly failed to reclaim unmounted nodes from private refTree.arena: liveCount=%d want 1", refTreeU.arena.liveCount)
	}

	// Verify verifyOnly Phase 2 and Phase 4a recoveries never invoke OnError and never mutate app.phase.
	for _, vp := range []string{"phase2", "phase4a"} {
		t.Run("verify_only_"+vp, func(t *testing.T) {
			t.Parallel()
			va := NewApp()
			vt := newVerifyTreeStore(va)
			vpipe := newVerifyFramePipeline(vt, nil)
			onErrs := 0
			failNow := false
			var fbPhase framePhase
			vroot := ErrorBoundary(
				func(*Cx) Element {
					if vp == "phase2" {
						return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
							Background: NewComputed(func(ReadContext) Color {
								if failNow {
									panic("vo-p2")
								}
								return RGB(0x222222)
							}),
						})
					}
					return Div().Style(NewStyle().Width(20).Height(20).Build()).ID("vo-d")
				},
				func(error, func()) Element {
					fbPhase = va.phase
					return Mount(func(*InitContext) *probeComp {
						return &probeComp{buildFn: func(*Cx) Element { return Text("vo-fb").ID("vo-fb") }}
					})
				},
			).OnError(func(error) { onErrs++ })
			va.withPhase(phaseVerifyReadOnly, func() {
				vpipe.runSyncFrame(vroot, 200, 100, 1)
			})
			if vp == "phase2" {
				failNow = true
				vt.markDirty(findFirstKind(vt.rootNode(), kindDiv), dirtyStyle)
			} else {
				dn := findNodeByID(vt.rootNode(), "vo-d")
				vt.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
					if n == dn {
						panic("vo-p4a")
					}
				}
				vpipe.render.visualStale = true
			}
			va.withPhase(phaseVerifyReadOnly, func() {
				vpipe.runSyncFrame(vroot, 200, 100, 1)
				if va.phase != phaseVerifyReadOnly {
					t.Fatalf("app.phase mutated to %v during verifyOnly %s recovery", va.phase, vp)
				}
			})
			if fbPhase != phaseVerifyReadOnly {
				t.Fatalf("verifyOnly %s fallback phase = %v, want phaseVerifyReadOnly", vp, fbPhase)
			}
			if onErrs != 0 || len(vpipe.lifecycle.pendingOnError) != 0 || len(vpipe.lifecycle.pendingMount) != 0 {
				t.Fatalf("verifyOnly %s leaked lifecycle: onErrs=%d pendingOnError=%d pendingMount=%d", vp, onErrs, len(vpipe.lifecycle.pendingOnError), len(vpipe.lifecycle.pendingMount))
			}
			if findNodeByID(vt.rootNode(), "vo-fb") == nil {
				t.Fatalf("verifyOnly %s did not transition to fallback", vp)
			}
		})
	}

	// Verify verifyOnly skip path in reconcileComponent avoids updateSlotProps and scheduleMigratedScopeEffects.
	refTree2 := newVerifyTreeStore(refApp)
	refPipe2 := newVerifyFramePipeline(refTree2, nil)
	compGK := NewGlobalKey()
	var effCount int
	var compNode *RenderNode
	var oldParent *RenderNode
	mkComp := func(p int) Element {
		return MountWith(p, func(ic *InitContext, props ReadSource[int]) *probeComp {
			Effect(ic, func(*Cx) func() {
				effCount++
				return nil
			})
			return &probeComp{buildFn: func(cx *Cx) Element { return Text(fmt.Sprintf("%d", props.Get(cx))) }}
		}).GlobalKey(compGK)
	}
	refApp.withPhase(phaseVerifyReadOnly, func() {
		refPipe2.runSyncFrame(Div(mkComp(1)).Key("p1"), 200, 100, 1)
		compNode = findFirstKind(refTree2.rootNode(), kindComponent)
		oldParent = compNode.parentPtr
		compNode.cold.comp.effects[0].activated = true
		compNode.cold.comp.effects[0].readsScope = true
		compNode.cold.comp.effects[0].state = computedClean
		refTree2.rootSub.state = computedDirty
		refPipe2.runSyncFrame(Column(Text("x"), mkComp(2)).Key("p2"), 200, 100, 1)
		refTree2.scheduleMigratedScopeEffects(compNode)
	})
	if compNode == nil || compNode.parentPtr == oldParent {
		t.Fatal("expected GlobalKey component to migrate to a different parent")
	}
	if len(refApp.pendingEffects) != 0 || effCount != 0 {
		t.Fatalf("verifyOnly mutated pendingEffects=%d effCount=%d", len(refApp.pendingEffects), effCount)
	}
	if compNode.cold.comp.effects[0].state == computedDirty {
		t.Fatal("verifyOnly scheduleMigratedScopeEffects marked effect dirty")
	}
	if got := compNode.cold.comp.propsSlot.(*propsSlot[int]).value; got != 1 {
		t.Fatalf("verifyOnly mutated propsSlot to %d, want 1", got)
	}
}

func TestErrorBoundaryResetKeyAndRetry(t *testing.T) {
	t.Parallel()

	// NaN -> NaN stays failed (tick forces reconcileErrorBoundary to run valuesEqual); uncomparable struct exits error state without panic.
	failNow := true
	rk := NewState[any](math.NaN())
	tick := NewState(0)
	buildCount := 0
	hc := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			_ = tick.Get(cx)
			key := rk.Get(cx)
			return ErrorBoundary(
				func(*Cx) Element {
					buildCount++
					if failNow {
						return Fail(errors.New("rk-boom"))
					}
					return Text("ok").ID("ok")
				},
				func(error, func()) Element { return Text("fb").ID("fb") },
			).ResetKey(key)
		}),
	})
	defer hc.Close()
	if _, err := hc.Inspect("fb"); err != nil {
		t.Fatalf("expected fallback initially, err=%v", err)
	}
	beforeNaN := buildCount
	rk.Set(math.NaN())
	tick.Set(1)
	hc.Frame()
	if buildCount != beforeNaN {
		t.Fatalf("NaN->NaN resetKey should not exit error state: %d -> %d", beforeNaN, buildCount)
	}
	if _, err := hc.Inspect("fb"); err != nil {
		t.Fatalf("expected boundary to stay in error state after NaN->NaN: %v", err)
	}
	// Switch to uncomparable struct: must not panic and must exit error state.
	failNow = false
	rk.Set(struct{ s []int }{s: []int{1}})
	hc.Frame()
	if _, err := hc.Inspect("ok"); err != nil {
		t.Fatalf("expected recovery after uncomparable ResetKey, err=%v", err)
	}

	// retry() forbidden during Build, Style/Paint, Measure (leafMeasureHook), and Paint (beforePaintNode).
	var savedRetry func()
	shouldFail := true
	hcR := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element {
				if shouldFail {
					return Fail(errors.New("retry-boom"))
				}
				return Text("recovered").ID("rec")
			},
			func(_ error, retry func()) Element {
				savedRetry = retry
				return Text("fb").ID("fb")
			},
		),
	})
	defer hcR.Close()
	appR := hcR.app
	for _, ph := range []framePhase{phaseBuild, phaseStyle, phasePaint, phaseMeasure} {
		appR.withPhase(ph, func() {
			pv := expectErrorBoundaryPanic(t, savedRetry)
			if !isUncatchablePanic(pv) {
				t.Fatalf("retry during %v panicked with %T (%v), want lifecyclePhaseError", ph, pv, pv)
			}
		})
	}
	// retry() inside beforePaintNode and leafMeasureHook must propagate unswallowed.
	hcR.win.pipeline.tree.beforePaintNode = func(*scene.Scene, *RenderNode) {
		savedRetry()
	}
	hcR.win.pipeline.render.visualStale = true
	pvPaint := expectErrorBoundaryPanic(t, hcR.Frame)
	if !isUncatchablePanic(pvPaint) {
		t.Fatalf("retry in beforePaintNode was swallowed or wrong type: %T (%v)", pvPaint, pvPaint)
	}
	hcR.win.pipeline.tree.beforePaintNode = nil

	fbNode := findFirstKind(hcR.win.pipeline.tree.rootNode(), kindText)
	hcR.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		if id == fbNode.id {
			savedRetry()
		}
		return layout.Size[float32]{}, false
	}
	hcR.win.pipeline.tree.layout.MarkDirty(fbNode.layoutID)
	hcR.win.pipeline.tree.markDirty(fbNode, dirtyLayout)
	pvMeas := expectErrorBoundaryPanic(t, hcR.Frame)
	if !isUncatchablePanic(pvMeas) {
		t.Fatalf("retry in leafMeasureHook was swallowed or wrong type: %T (%v)", pvMeas, pvMeas)
	}
	hcR.win.pipeline.tree.leafMeasureHook = nil

	// Real Build (Func/Component) and PaintBindings callbacks calling retry() must propagate lifecyclePhaseError.
	for _, tc := range []struct {
		name string
		root Element
	}{
		{
			name: "func_build",
			root: ErrorBoundary(
				func(*Cx) Element { return Func(func(*Cx) Element { savedRetry(); return Text("x") }) },
				func(error, func()) Element { return Text("must-not-catch") },
			),
		},
		{
			name: "component_build",
			root: ErrorBoundary(
				func(*Cx) Element {
					return Mount(func(*InitContext) *probeComp {
						return &probeComp{buildFn: func(*Cx) Element { savedRetry(); return Text("x") }}
					})
				},
				func(error, func()) Element { return Text("must-not-catch") },
			),
		},
		{
			name: "paint_bindings",
			root: ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
						Background: NewComputed(func(ReadContext) Color {
							savedRetry()
							return RGB(0x111111)
						}),
					})
				},
				func(error, func()) Element { return Text("must-not-catch") },
			),
		},
	} {
		pv := expectErrorBoundaryPanic(t, func() {
			h := newHeadlessCore(corebridge.HeadlessConfig{App: appR, Root: tc.root})
			h.Close()
		})
		if !isUncatchablePanic(pv) {
			t.Fatalf("retry in real %s panicked with %T (%v), want lifecyclePhaseError", tc.name, pv, pv)
		}
	}

	// 4-frame fail -> retry -> fail -> retry cycle without any other state mutation.
	for round := range 2 {
		shouldFail = false
		hcR.Run(func(any) { savedRetry() })
		if _, err := hcR.Inspect("rec"); err != nil {
			t.Fatalf("round %d expected recovered node after retry, err=%v", round, err)
		}
		// Calling retry while healthy is a no-op.
		savedRetry()
		if round == 0 {
			shouldFail = true
			root := hcR.win.pipeline.tree.rootNode()
			hcR.win.pipeline.tree.markDirty(root, dirtyReconcile)
			hcR.Frame()
			if _, err := hcR.Inspect("fb"); err != nil {
				t.Fatalf("round %d expected fallback after second failure, err=%v", round, err)
			}
		}
	}
	// retry() after Close is an idempotent no-op.
	hcR.Close()
	savedRetry()
}

func TestErrorBoundaryComponentLifecycleAndCleanup(t *testing.T) {
	t.Parallel()

	// Init(ic) panic mid-way discards registered Effect and Resource with 0 commitMount and 0 arena leak.
	res := &mockResource{}
	var initEff EffectHandle
	var cleaned int
	hcInit := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Mount(func(ic *InitContext) *probeComp {
					ic.registerScopeResource(res)
					initEff = Effect(ic, func(*Cx) func() {
						return func() { cleaned++ }
					})
					panic("init-boom")
				})
			},
			func(error, func()) Element { return Text("init-fb") },
		),
	})
	t.Cleanup(hcInit.Close)
	if initEff.node == nil || !initEff.node.disposed {
		t.Fatalf("expected Init panic effect handle to be disposed: %+v", initEff.node)
	}
	if res.activated != 0 || cleaned != 0 {
		t.Fatalf("unexpected Init panic side effects: activated=%d cleaned=%d", res.activated, cleaned)
	}
	// Only ErrorBoundary + Text("init-fb") should remain live.
	if hcInit.win.pipeline.tree.arena.liveCount != 2 {
		t.Fatalf("arena.liveCount = %d, want 2", hcInit.win.pipeline.tree.arena.liveCount)
	}

	// Build panic mid-way discards uncommitted slot with 0 commitMount.
	buildRes := &mockResource{}
	var buildEff EffectHandle
	buildMounts := 0
	hcBuild := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Mount(func(ic *InitContext) *probeComp {
					ic.registerScopeResource(buildRes)
					buildEff = Effect(ic, func(*Cx) func() { return nil })
					return &probeComp{
						mountFn: func(*Cx) { buildMounts++ },
						buildFn: func(*Cx) Element { panic("comp-build-boom") },
					}
				})
			},
			func(error, func()) Element { return Text("build-fb") },
		),
	})
	t.Cleanup(hcBuild.Close)
	if buildEff.node == nil || !buildEff.node.disposed {
		t.Fatalf("expected Build panic effect handle to be disposed: %+v", buildEff.node)
	}
	if buildMounts != 0 || buildRes.activated != 0 {
		t.Fatalf("unexpected Build panic side effects: mounts=%d activated=%d", buildMounts, buildRes.activated)
	}
	if hcBuild.win.pipeline.tree.arena.liveCount != 2 {
		t.Fatalf("arena.liveCount = %d, want 2", hcBuild.win.pipeline.tree.arena.liveCount)
	}

	// Already mounted components unmount in reverse post-order LIFO when boundary fails in Phase 1/2/3a/4a.
	for _, phase := range []string{"phase1", "phase2", "phase3a", "phase4a"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			var order []string
			mkProbe := func(name string, child Element) Element {
				return Mount(func(ic *InitContext) *probeComp {
					Effect(ic, func(*Cx) func() {
						return func() { order = append(order, "eff:"+name) }
					})
					return &probeComp{
						unmountFn: func() { order = append(order, "unmount:"+name) },
						buildFn:   func(*Cx) Element { return child },
					}
				})
			}
			failP1 := NewState(false)
			failP2 := NewState(false)
			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				VerifyIncrementalSet: phase == "phase3a" || phase == "phase4a",
				VerifyIncremental:    false,
				Root: ErrorBoundary(
					func(cx *Cx) Element {
						if failP1.Get(cx) {
							return Fail(errors.New("p1-fail"))
						}
						return mkProbe("parent", Column(
							mkProbe("A", Text("A").ID("tA")),
							mkProbe("B", Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(rc ReadContext) Color {
									if failP2.Get(rc) {
										panic("p2-fail")
									}
									return RGB(0x111111)
								}),
							}).ID("pB")),
						))
					},
					func(error, func()) Element { return Text("fb") },
				),
			})
			defer hc.Close()
			switch phase {
			case "phase1":
				failP1.Set(true)
			case "phase2":
				failP2.Set(true)
			case "phase3a":
				tA := findNodeByID(hc.win.pipeline.tree.rootNode(), "tA")
				hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
					if id == tA.id {
						panic("p3a-fail")
					}
					return layout.Size[float32]{}, false
				}
				hc.win.pipeline.tree.layout.MarkDirty(tA.layoutID)
				hc.win.pipeline.tree.markDirty(tA, dirtyLayout)
			case "phase4a":
				pB := findNodeByID(hc.win.pipeline.tree.rootNode(), "pB")
				hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
					if n == pB {
						panic("p4a-fail")
					}
				}
				hc.win.pipeline.render.visualStale = true
			}
			hc.Frame()
			want := []string{"eff:B", "unmount:B", "eff:A", "unmount:A", "eff:parent", "unmount:parent"}
			if !slices.Equal(order, want) {
				t.Fatalf("%s unmount order = %v, want %v", phase, order, want)
			}
		})
	}
}

func TestErrorBoundaryUncatchableFailFastAndNesting(t *testing.T) {
	t.Parallel()

	// Default Fail-Fast without enclosing ErrorBoundary.
	pv := expectErrorBoundaryPanic(t, func() {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: Fail(errors.New("root-fail")),
		})
		hc.Close()
	})
	if err, ok := pv.(error); !ok || err.Error() != "root-fail" {
		t.Fatalf("root Fail-Fast panic = %T (%v), want root-fail", pv, pv)
	}

	// Wrapped lifecyclePhaseError propagates even from inside fallback.
	lpe := lifecyclePhaseError{op: "State.Set", phase: "Build"}
	wrappedLPE := fmt.Errorf("wrapped: %w", lpe)
	pvLPE := expectErrorBoundaryPanic(t, func() {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element { return Fail(errors.New("orig")) },
				func(error, func()) Element { panic(wrappedLPE) },
			),
		})
		hc.Close()
	})
	if !isUncatchablePanic(pvLPE) {
		t.Fatalf("wrapped lifecyclePhaseError was swallowed: %T (%v)", pvLPE, pvLPE)
	}

	// Uncomparable custom error sliceErr in boundaryDoubleError must never panic.
	var gotSliceErr error
	hcSlice := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { return Fail(sliceErr{"a", "b"}) },
					func(error, func()) Element { return Fail(sliceErr{"c", "d"}) },
				)
			},
			func(err error, _ func()) Element {
				gotSliceErr = err
				return Text("ok")
			},
		),
	})
	defer hcSlice.Close()
	var dbe boundaryDoubleError
	if !errors.As(gotSliceErr, &dbe) || len(dbe.Unwrap()) != 2 || !strings.Contains(dbe.Error(), "a,b") || !strings.Contains(dbe.Error(), "c,d") {
		t.Fatalf("unexpected sliceErr double error: %v", gotSliceErr)
	}

	// Three sibling independent boundaries failing in Phase 1 do not cascade into each other.
	var sibErrs [3]error
	hcSib := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			ErrorBoundary(func(*Cx) Element { return Fail(errors.New("s0")) }, func(err error, _ func()) Element { sibErrs[0] = err; return Text("f0") }),
			ErrorBoundary(func(*Cx) Element { return Fail(errors.New("s1")) }, func(err error, _ func()) Element { sibErrs[1] = err; return Text("f1") }),
			ErrorBoundary(func(*Cx) Element { return Fail(errors.New("s2")) }, func(err error, _ func()) Element { sibErrs[2] = err; return Text("f2") }),
		),
	})
	defer hcSib.Close()
	for i := range 3 {
		want := fmt.Sprintf("s%d", i)
		if sibErrs[i] == nil || sibErrs[i].Error() != want {
			t.Fatalf("sibling[%d] err = %v, want %s", i, sibErrs[i], want)
		}
	}

	// Nested dirty fallback re-failing in reconcileExistingNode does not double-wrap.
	innerErr := errors.New("inner-orig")
	innerFbErr := errors.New("inner-fb")
	var outerGot error
	fbTrigger := NewState(false)
	hcNested := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { return Fail(innerErr) },
					func(error, func()) Element {
						return Func(func(cx *Cx) Element {
							if fbTrigger.Get(cx) {
								return Fail(innerFbErr)
							}
							return Text("inner-fb-ok")
						})
					},
				)
			},
			func(err error, _ func()) Element {
				outerGot = err
				return Text("outer-ok")
			},
		),
	})
	defer hcNested.Close()
	fbTrigger.Set(true)
	hcNested.Frame()
	if !hasErrorInChain(outerGot, innerErr) || !hasErrorInChain(outerGot, innerFbErr) {
		t.Fatalf("missing inner chain in outerGot: %v", outerGot)
	}
	// Trigger direct dirty fallback re-run on innerEB itself.
	var outerGot2 error
	fbFail2 := false
	hcNested2 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { return Fail(innerErr) },
					func(error, func()) Element {
						if fbFail2 {
							return Fail(innerFbErr)
						}
						return Text("inner-ok-2")
					},
				)
			},
			func(err error, _ func()) Element {
				outerGot2 = err
				return Text("outer-ok-2")
			},
		),
	})
	defer hcNested2.Close()
	fbFail2 = true
	innerEB2 := findFirstKind(hcNested2.win.pipeline.tree.rootNode().children[0], kindErrorBoundary)
	hcNested2.win.pipeline.tree.markDirty(innerEB2, dirtyReconcile)
	hcNested2.Frame()
	var dbe2 boundaryDoubleError
	if !errors.As(outerGot2, &dbe2) || dbe2.original.Error() != innerErr.Error() || dbe2.fallback.Error() != innerFbErr.Error() {
		t.Fatalf("direct dirty fallback re-fail wrapped wrongly: %T %v", outerGot2, outerGot2)
	}

	// Healthy inner ErrorBoundary inside outer fallback recovers in place in Phase 4a AND releases mark m2.
	var markAfterInner uint64
	var capturedScene *scene.Scene
	innerP4Err := errors.New("inner-p4-leaf")
	failOuterP4 := false
	hcP4Nested := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element { return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("outer-body") },
			func(error, func()) Element {
				return Column(
					ErrorBoundary(
						func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("inner-body") },
						func(error, func()) Element { return Text("inner-fb").ID("inner-fb") },
					),
					Div().Style(NewStyle().Width(20).Height(10).Build()).ID("after-inner"),
				)
			},
		),
	})
	defer hcP4Nested.Close()
	hcP4Nested.win.pipeline.tree.beforePaintNode = func(sc *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "outer-body" && failOuterP4 {
			failOuterP4 = false
			panic("outer-p4-boom")
		}
		if n.cold != nil && n.cold.explicitID == "inner-body" {
			panic(innerP4Err)
		}
		if n.cold != nil && n.cold.explicitID == "after-inner" {
			capturedScene = sc
			markAfterInner = sceneActiveMarkID(sc)
		}
	}
	failOuterP4 = true
	hcP4Nested.win.pipeline.render.visualStale = true
	hcP4Nested.Frame()
	if capturedScene == nil || markAfterInner == 0 {
		t.Fatalf("expected after-inner node to paint inside outer fallback mark")
	}
	// After paint finishes, outer mark must also have been released cleanly.
	if got := sceneActiveMarkID(capturedScene); got != 0 {
		t.Fatalf("scene activeMarkID leaked after frame: %d", got)
	}

	// Inner ErrorBoundary failing during Phase 4a Compute escalates to outer with single-layer wrapping (no duplicate outer err).
	outerP4Err := errors.New("outer-orig")
	midFbP3Err := errors.New("mid-fb-p3")
	var topGot error
	triggerTop := false
	hcEsc := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("mid-body") },
					func(error, func()) Element { return Text("mid-fb").ID("mid-fb") },
				)
			},
			func(err error, _ func()) Element {
				topGot = err
				return Text("top-fb").ID("top-fb")
			},
		),
	})
	defer hcEsc.Close()
	hcEsc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if triggerTop && n.cold != nil && n.cold.explicitID == "mid-body" {
			panic(outerP4Err)
		}
	}
	hcEsc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		n := hcEsc.win.pipeline.tree.arena.resolve(id)
		if n != nil && n.cold != nil && n.cold.explicitID == "mid-fb" {
			panic(midFbP3Err)
		}
		return layout.Size[float32]{}, false
	}
	triggerTop = true
	hcEsc.win.pipeline.render.visualStale = true
	hcEsc.Frame()
	if !hasErrorInChain(topGot, outerP4Err) || !hasErrorInChain(topGot, midFbP3Err) {
		t.Fatalf("escalated Phase 4a error missing chain: %v", topGot)
	}
	countOuter := 0
	for _, e := range collectErrorChain(topGot) {
		if e.Error() == outerP4Err.Error() {
			countOuter++
		}
	}
	if countOuter != 1 {
		t.Fatalf("outerP4Err appeared %d times in chain, want 1: %v", countOuter, topGot)
	}
	if _, err := hcEsc.Inspect("top-fb"); err != nil {
		t.Fatalf("expected top-fb after escalation: %v", err)
	}

	// 3-layer Phase 4a escalation (mid + deep consume both recovery rounds) fails fast at top.
	hcEsc3 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element { return Div().Style(NewStyle().Width(100).Height(60).Build()).ID("mid3-body") },
					func(error, func()) Element {
						return Div(
							ErrorBoundary(
								func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("deep3-body") },
								func(error, func()) Element { return Text("deep3-fb").ID("deep3-fb") },
							),
						)
					},
				)
			},
			func(error, func()) Element { return Text("top3-never") },
		),
	})
	defer hcEsc3.Close()
	hcEsc3.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && (n.cold.explicitID == "mid3-body" || n.cold.explicitID == "deep3-body") {
			panic(outerP4Err)
		}
	}
	hcEsc3.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		n := hcEsc3.win.pipeline.tree.arena.resolve(id)
		if n != nil && n.cold != nil && n.cold.explicitID == "deep3-fb" {
			panic(midFbP3Err)
		}
		return layout.Size[float32]{}, false
	}
	hcEsc3.win.pipeline.render.visualStale = true
	pvEsc3 := expectErrorBoundaryPanic(t, hcEsc3.Frame)
	if err, ok := pvEsc3.(error); !ok || !hasErrorInChain(err, outerP4Err) || !hasErrorInChain(err, midFbP3Err) {
		t.Fatalf("3-layer Phase 4a cap+1 panic = %v, want full chain", pvEsc3)
	}
}

func TestErrorBoundaryGlobalKeyFiveCases(t *testing.T) {
	t.Parallel()

	// Case 1 & 2: Left sibling L migrates direct or deep child X out of failing right EB_R; X survives and right sibling Y runs.
	for _, deep := range []bool{false, true} {
		name := "direct"
		if deep {
			name = "deep"
		}
		t.Run("migrate_out_"+name, func(t *testing.T) {
			t.Parallel()
			gk := NewGlobalKey()
			migrated := NewState(false)
			unmounted := false
			yBuilt := false
			mkX := func() Element {
				return Mount(func(*InitContext) *probeComp {
					return &probeComp{
						unmountFn: func() { unmounted = true },
						buildFn:   func(*Cx) Element { return Text("X").ID("x-node") },
					}
				}).GlobalKey(gk)
			}
			hc := newTestHeadless(t, corebridge.HeadlessConfig{
				Root: Func(func(cx *Cx) Element {
					m := migrated.Get(cx)
					var left Element
					if m {
						left = Div(mkX()).ID("L")
					} else {
						left = Div().ID("L")
					}
					right := ErrorBoundary(
						func(*Cx) Element {
							if m {
								return Fail(errors.New("eb-r-fail"))
							}
							if deep {
								return Div(mkX()).ID("mid")
							}
							return mkX()
						},
						func(error, func()) Element { return Text("fb-r") },
					)
					y := Func(func(*Cx) Element {
						yBuilt = true
						return Text("Y").ID("y-node")
					})
					return Column(left, right, y)
				}),
			})
			defer hc.Close()
			yBuilt = false
			migrated.Set(true)
			hc.Frame()
			if unmounted {
				t.Fatal("migrated GlobalKey node X was wrongly unmounted")
			}
			if !yBuilt {
				t.Fatal("right sibling Y did not build")
			}
			if _, err := hc.Inspect("x-node"); err != nil {
				t.Fatalf("X missing after migration: %v", err)
			}
		})
	}

	// Case 3: Left EB_L claims X then fails -> tombstone prevents right sibling R from reclaiming X.
	t.Run("tombstone_blocks_right", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		trigger := NewState(false)
		var rootErr error
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					tr := trigger.Get(cx)
					return Column(
						ErrorBoundary(
							func(*Cx) Element {
								child := Text("X").GlobalKey(gk)
								if tr {
									return Div(child, Fail(errors.New("left-boom")))
								}
								return Div()
							},
							func(error, func()) Element { return Text("left-fb") },
						),
						Div(func() Element {
							if tr {
								return Text("X-stolen").GlobalKey(gk)
							}
							return nil
						}()),
					)
				},
				func(err error, _ func()) Element {
					rootErr = err
					return Text("root-caught")
				},
			),
		})
		defer hc.Close()
		trigger.Set(true)
		hc.Frame()
		if !errors.Is(rootErr, errDuplicateGlobalKey) {
			t.Fatalf("expected errDuplicateGlobalKey from tombstone, got %v", rootErr)
		}
	})

	// Case 4: Symmetric migration: left EB_L fails without touching old X, right sibling R legally migrates X.
	t.Run("symmetric_migration", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		move := NewState(false)
		unmounted := false
		mkX := func() Element {
			return Mount(func(*InitContext) *probeComp {
				return &probeComp{
					unmountFn: func() { unmounted = true },
					buildFn:   func(*Cx) Element { return Text("X").ID("sym-x") },
				}
			}).GlobalKey(gk)
		}
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				m := move.Get(cx)
				left := ErrorBoundary(
					func(*Cx) Element {
						if m {
							return Fail(errors.New("left-untouched-fail"))
						}
						return mkX()
					},
					func(error, func()) Element { return Text("sym-fb") },
				)
				var right Element
				if m {
					right = Div(mkX()).ID("R")
				} else {
					right = Div().ID("R")
				}
				return Column(left, right)
			}),
		})
		defer hc.Close()
		move.Set(true)
		hc.Frame()
		if unmounted {
			t.Fatal("untouched GlobalKey X was wrongly unmounted instead of migrating to R")
		}
		if _, err := hc.Inspect("sym-x"); err != nil {
			t.Fatalf("sym-x missing in R: %v", err)
		}
	})

	// Case 5: Clean skipped ErrorBoundary in markExistingActive intercepts duplicate GlobalKey.
	t.Run("clean_skip_duplicate_gk", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		var caught error
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element { return Text("clean-x").GlobalKey(gk) },
				func(err error, _ func()) Element {
					caught = err
					return Text("clean-fb")
				},
			),
		})
		defer hc.Close()
		eb := hc.win.pipeline.tree.rootNode()
		st := newPhase1State(hc.win.pipeline.tree)
		st.onBoundaryError = hc.win.pipeline.enqueueBoundaryError
		st.seenGlobalKeys[gk] = NodeID(999999) // force conflict
		hc.win.pipeline.tree.markExistingActive(st, eb, "")
		if !errors.Is(caught, errDuplicateGlobalKey) {
			t.Fatalf("markExistingActive did not catch dup GlobalKey: %v", caught)
		}
	})

	// Case 6: Fallback in Phase 2/3a/4a attempting to steal live external GlobalKey is blocked as boundaryDoubleError.
	t.Run("fallback_cannot_steal_external_gk", func(t *testing.T) {
		t.Parallel()
		gk := NewGlobalKey()
		failP2 := NewState(false)
		var outerErr error
		hc := newTestHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Text("ext").GlobalKey(gk).ID("ext"),
						ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
									Background: NewComputed(func(rc ReadContext) Color {
										if failP2.Get(rc) {
											panic("p2-steal-trigger")
										}
										return RGB(0x222222)
									}),
								})
							},
							func(error, func()) Element {
								return Text("stolen").GlobalKey(gk)
							},
						),
					)
				},
				func(err error, _ func()) Element {
					outerErr = err
					return Text("outer-safe")
				},
			),
		})
		defer hc.Close()
		failP2.Set(true)
		hc.Frame()
		var dbe boundaryDoubleError
		if !errors.As(outerErr, &dbe) || !errors.Is(dbe.fallback, errDuplicateGlobalKey) {
			t.Fatalf("expected boundaryDoubleError wrapping errDuplicateGlobalKey, got %v", outerErr)
		}
	})
}

func TestErrorBoundaryContextInheritanceSiblingsAndPrivate(t *testing.T) {
	t.Parallel()

	// 1. DarkTheme + Environment + RTL window direction preserved across Phase 2, Phase 3a, and Phase 4a recoveries.
	envKey := NewEnvironmentKey("default")
	for _, phase := range []string{"phase2", "phase3a", "phase4a"} {
		app := NewApp()
		tree := newTreeStore(app)
		tree.windowDir = LayoutDirectionRightToLeft
		pipe := newFramePipeline(tree, nil)
		var fbTheme *Theme
		var fbEnv string
		var fbDir LayoutDirection
		failP2 := NewState(false)
		rootEl := WithTheme(DarkTheme(), WithEnvironment(envKey, "secret-env", Div(
			ErrorBoundary(
				func(*Cx) Element {
					if phase == "phase2" {
						return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
							Background: NewComputed(func(rc ReadContext) Color {
								if failP2.Get(rc) {
									panic("ctx-boom-p2")
								}
								return RGB(0x333333)
							}),
						})
					}
					if phase == "phase3a" {
						return Text("ctx-t").ID("ctx-t")
					}
					return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("ctx-d")
				},
				func(error, func()) Element {
					return Func(func(cx *Cx) Element {
						fbTheme = cx.Theme()
						fbEnv = ReadEnvironment(cx, envKey)
						fbDir = cx.LayoutDirection()
						return Text("secret-text").ID("ctx-fb")
					})
				},
			),
		).Private()))
		pipe.runSyncFrame(rootEl, 300, 120, 1)
		switch phase {
		case "phase2":
			failP2.Set(true)
		case "phase3a":
			tn := findNodeByID(tree.rootNode(), "ctx-t")
			tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
				if id == tn.id {
					panic("ctx-boom-p3a")
				}
				return layout.Size[float32]{}, false
			}
			tree.layout.MarkDirty(tn.layoutID)
			tree.markDirty(tn, dirtyLayout)
		case "phase4a":
			dn := findNodeByID(tree.rootNode(), "ctx-d")
			tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
				if n == dn {
					panic("ctx-boom-p4a")
				}
			}
			pipe.render.visualStale = true
		}
		pipe.runSyncFrame(rootEl, 300, 120, 1)
		if fbTheme == nil || *fbTheme != *DarkTheme() || fbEnv != "secret-env" || fbDir != LayoutDirectionRightToLeft {
			t.Fatalf("%s context lost on recovery: themeDark=%v env=%q dir=%v", phase, fbTheme != nil && *fbTheme == *DarkTheme(), fbEnv, fbDir)
		}
		ctxText := findNodeByID(tree.rootNode(), "ctx-fb")
		if ctxText == nil || ctxText.flags&flagRedacted == 0 || !ctxText.cold.text.redacted {
			t.Fatalf("%s expected fallback text under Private to be redacted: %+v", phase, ctxText)
		}
	}

	// 2. Phase 2 sibling protection: switching to DarkTheme gives BranchC new theme color after recovery.
	failMid := false
	hcSib := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: Column(
			Text("A").ID("branchA"),
			ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
						Background: NewComputed(func(ReadContext) Color {
							if failMid {
								panic("mid-theme-boom")
							}
							return RGB(0x111111)
						}),
					})
				},
				func(error, func()) Element { return Text("mid-fb") },
			),
			Text("C").ID("branchC"),
		),
	})
	defer hcSib.Close()
	failMid = true
	midNode := findFirstKind(hcSib.win.pipeline.tree.rootNode().children[1], kindDiv)
	if sub := midNode.paintSubscriber(); sub != nil {
		sub.state = computedDirty
	}
	hcSib.Run(func(a any) {
		a.(*App).SetTheme(DarkTheme())
	})
	branchC := findNodeByID(hcSib.win.pipeline.tree.rootNode(), "branchC")
	wantDarkText := ColorText.Resolve(DarkTheme())
	if branchC == nil || branchC.cold.text.color != wantDarkText {
		t.Fatalf("BranchC text color = %+v, want dark theme %+v", branchC.cold.text.color, wantDarkText)
	}

	// 3. Private redaction split: bare Text, non-empty box Quad.Redact, ordinary Text(""), and un-redacting via retry.
	var retryPriv func()
	privFail := true
	hcPriv := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: Column(
			Text("").ID("ordinary-empty"),
			ErrorBoundary(
				func(*Cx) Element {
					if privFail {
						return Fail(errors.New("priv-boom"))
					}
					return Text("visible-again").ID("unredacted")
				},
				func(_ error, retry func()) Element {
					retryPriv = retry
					return Column(
						Text("secret").Private().ID("bare-secret"),
						Div(Text("inner-secret")).Private().Style(NewStyle().Width(100).Height(24).Build()).ID("box-secret"),
						Text("sized-secret").Private().Style(NewStyle().Width(100).Height(24).Build()).ID("sized-secret"),
					).Style(NewStyle().AlignItems(Start).Build())
				},
			),
		),
	})
	defer hcPriv.Close()

	// Bare Text("secret").Private(): redacted, empty Inspect content, zero glyphs, 0x0 size, empty baselines.
	bareInfo, err := hcPriv.Inspect("bare-secret")
	if err != nil || bareInfo.Text == nil || !bareInfo.Text.Redacted || bareInfo.Text.Content != "" {
		t.Fatalf("bare-secret inspect = %+v err=%v", bareInfo, err)
	}
	bareNode := findNodeByID(hcPriv.win.pipeline.tree.rootNode(), "bare-secret")
	if bareNode.flags&flagRedacted == 0 || !bareNode.cold.text.redacted {
		t.Fatal("bare-secret missing flagRedacted or tc.redacted")
	}
	if bareNode.bounds.Width != 0 || bareNode.bounds.Height != 0 {
		t.Fatalf("bare-secret bounds = %+v, want 0x0", bareNode.bounds)
	}
	if bl := bareNode.cold.text.leaf.Baselines(layout.Size[float32]{Width: 100, Height: 24}); bl != (layout.LeafBaselines{}) {
		t.Fatalf("bare-secret baselines = %+v, want empty", bl)
	}

	// Ordinary non-redacted Text("") keeps non-zero line height.
	emptyNode := findNodeByID(hcPriv.win.pipeline.tree.rootNode(), "ordinary-empty")
	if emptyNode.bounds.Height <= 0 {
		t.Fatalf("ordinary empty Text height = %v, want > 0", emptyNode.bounds.Height)
	}

	// Scene must have zero glyphs and emit Quad{Redact: true} for non-empty Private boxes.
	sc := hcPriv.win.pipeline.render.presentedScene()
	if len(sc.Glyphs) != 0 {
		t.Fatalf("redacted fallback leaked %d glyphs into Scene", len(sc.Glyphs))
	}
	redactQuads := 0
	for _, q := range sc.Quads {
		if q.Redact {
			redactQuads++
		}
	}
	if redactQuads < 2 {
		t.Fatalf("expected >= 2 Redact quads (box + sized text), got %d", redactQuads)
	}

	// Exiting error state via retry lifts redaction and restores non-zero text width.
	privFail = false
	hcPriv.Run(func(any) { retryPriv() })
	unredInfo, err := hcPriv.Inspect("unredacted")
	if err != nil || unredInfo.Text == nil || unredInfo.Text.Redacted || unredInfo.Text.Content != "visible-again" {
		t.Fatalf("unredacted inspect = %+v err=%v", unredInfo, err)
	}
	if unredInfo.Bounds.Width <= 0 {
		t.Fatalf("unredacted width = %v, want > 0", unredInfo.Bounds.Width)
	}

	// 4. Existing Text node redaction flip & remeasure when exiting error state via retry (same NodeID).
	var retryFlip func()
	flipFail := true
	hcFlip1 := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: Div(
			ErrorBoundary(
				func(*Cx) Element {
					if flipFail {
						return Fail(errors.New("flip-boom"))
					}
					return Column(Text("secret").ID("reuse-t")).Style(NewStyle().AlignItems(Start).Build())
				},
				func(_ error, retry func()) Element {
					retryFlip = retry
					return Column(Text("secret").ID("reuse-t")).Style(NewStyle().AlignItems(Start).Build())
				},
			),
		).Private(),
	})
	defer hcFlip1.Close()
	tBefore := findNodeByID(hcFlip1.win.pipeline.tree.rootNode(), "reuse-t")
	if tBefore == nil || tBefore.flags&flagRedacted == 0 || !tBefore.cold.text.redacted || tBefore.bounds.Width != 0 {
		t.Fatalf("expected reused text to start redacted with 0 width: %+v", tBefore)
	}
	flipID := tBefore.id
	flipFail = false
	hcFlip1.Run(func(any) { retryFlip() })
	tAfter := findNodeByID(hcFlip1.win.pipeline.tree.rootNode(), "reuse-t")
	if tAfter == nil || tAfter.id != flipID || tAfter.flags&flagRedacted != 0 || tAfter.cold.text.redacted || tAfter.bounds.Width <= 0 {
		t.Fatalf("expected same NodeID %d unredacted with width > 0 after retry: %+v", flipID, tAfter)
	}

	// 5. Dynamic removal of ancestor .Private() while staying in error state clears tc.redacted and Quad.Redact (same NodeID).
	isPriv := NewState(true)
	hcFlip2 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			inner := Div(
				ErrorBoundary(
					func(*Cx) Element { return Fail(errors.New("stay-failed")) },
					func(error, func()) Element {
						return Column(
							Text("secret").ID("dyn-t"),
							Div().Style(NewStyle().Width(80).Height(20).Build()).ID("dyn-d"),
						).Style(NewStyle().AlignItems(Start).Build())
					},
				),
			)
			if isPriv.Get(cx) {
				inner.Private()
			}
			return inner
		}),
	})
	defer hcFlip2.Close()
	dtBefore := findNodeByID(hcFlip2.win.pipeline.tree.rootNode(), "dyn-t")
	ddBefore := findNodeByID(hcFlip2.win.pipeline.tree.rootNode(), "dyn-d")
	if dtBefore == nil || !dtBefore.cold.text.redacted || dtBefore.bounds.Width != 0 || ddBefore.flags&flagRedacted == 0 {
		t.Fatalf("expected initial redacted state: t=%+v d=%+v", dtBefore, ddBefore)
	}
	dtID, ddID := dtBefore.id, ddBefore.id
	isPriv.Set(false)
	hcFlip2.Frame()
	dtAfter := findNodeByID(hcFlip2.win.pipeline.tree.rootNode(), "dyn-t")
	ddAfter := findNodeByID(hcFlip2.win.pipeline.tree.rootNode(), "dyn-d")
	if dtAfter == nil || dtAfter.id != dtID || dtAfter.cold.text.redacted || dtAfter.bounds.Width <= 0 {
		t.Fatalf("expected same Text NodeID %d unredacted after removing Private: %+v", dtID, dtAfter)
	}
	if ddAfter == nil || ddAfter.id != ddID || ddAfter.flags&flagRedacted != 0 {
		t.Fatalf("expected same Div NodeID %d unredacted after removing Private: %+v", ddID, ddAfter)
	}
	for _, q := range hcFlip2.win.pipeline.render.presentedScene().Quads {
		if q.Redact {
			t.Fatalf("unexpected remaining Redact quad after removing Private: %+v", q)
		}
	}
}

func TestErrorBoundaryPhase3aPhase4aAndRoots(t *testing.T) {
	t.Parallel()

	// 1. Phase 4a beforePaintNode panic after dirty Transform/PushClip/PushLayer rewinds cleanly.
	failPaint := true
	hcRewind := newTestHeadless(t, corebridge.HeadlessConfig{
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: Column(
			Div().Style(NewStyle().Width(50).Height(20).Background(RGB(0x111111)).Build()),
			ErrorBoundary(
				func(*Cx) Element {
					return Div().Style(NewStyle().Width(80).Height(30).Background(RGB(0x222222)).Build()).ID("dirty-paint")
				},
				func(error, func()) Element {
					return Div().Style(NewStyle().Width(60).Height(20).Background(RGB(0x00aa00)).Build()).ID("rewound-fb")
				},
			),
		),
	})
	t.Cleanup(hcRewind.Close)
	hcRewind.win.pipeline.tree.beforePaintNode = func(sc *scene.Scene, n *RenderNode) {
		if failPaint && n.cold != nil && n.cold.explicitID == "dirty-paint" {
			failPaint = false
			sc.SetTransform(scene.Transform{Scale: 7})
			sc.PushClip(scene.Rect{X: 0, Y: 0, W: 5, H: 5})
			sc.PushLayer(scene.Layer{Opacity: 0.25, Scale: 1})
			panic("dirty-scene-boom")
		}
	}
	hcRewind.win.pipeline.render.visualStale = true
	hcRewind.Frame()
	sc := hcRewind.win.pipeline.render.presentedScene()
	if sc.ClipDepth() != 0 || sc.LayerDepth() != 0 || sc.Transform().Scale != 1 {
		t.Fatalf("scene not rewound cleanly: clip=%d layer=%d scale=%v", sc.ClipDepth(), sc.LayerDepth(), sc.Transform().Scale)
	}

	// 2. Window visual root (direct AND Mount/Func wrapped) in runFrame and runSyncFrame finishes in 1 frame.
	for _, wrapped := range []bool{false, true} {
		for _, syncMode := range []bool{false, true} {
			name := fmt.Sprintf("wrapped=%v_sync=%v", wrapped, syncMode)
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				mkRoot := func() Element {
					eb := ErrorBoundary(
						func(*Cx) Element {
							return Div().Style(NewStyle().Width(100).Height(50).Background(RGB(0x222222)).Build()).ID("wr-body")
						},
						func(error, func()) Element {
							return Div().Style(NewStyle().WidthPercent(100).HeightPercent(100).Background(RGB(0x008800)).Build()).ID("wr-fb")
						},
					)
					if wrapped {
						return Func(func(*Cx) Element { return eb })
					}
					return eb
				}
				var pipe *framePipeline
				if syncMode {
					app := NewApp()
					tree := newTreeStore(app)
					pipe = newFramePipeline(tree, nil)
					pipe.viewWidth, pipe.viewHeight, pipe.viewScale = 320, 240, 2
					rootEl := mkRoot()
					pipe.runSyncFrame(rootEl, 320, 240, 2)
					pipe.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
						if n.cold != nil && n.cold.explicitID == "wr-body" {
							panic("wr-paint-boom")
						}
					}
					pipe.render.visualStale = true
					pipe.runSyncFrame(rootEl, 320, 240, 2)
				} else {
					hc := newTestHeadless(t, corebridge.HeadlessConfig{
						Width:                320,
						Height:               240,
						Scale:                2,
						Root:                 mkRoot(),
						VerifyIncrementalSet: true,
						VerifyIncremental:    false,
					})
					defer hc.Close()
					pipe = hc.win.pipeline
					pipe.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
						if n.cold != nil && n.cold.explicitID == "wr-body" {
							panic("wr-paint-boom")
						}
					}
					pipe.render.visualStale = true
					hc.Frame()
				}
				if pipe.hasFrameWork() {
					t.Fatal("window visual root must finish in same frame with hasFrameWork() == false")
				}
				wrFB := findNodeByID(pipe.tree.rootNode(), "wr-fb")
				if wrFB == nil || wrFB.bounds.Width != 320 || wrFB.bounds.Height != 240 {
					t.Fatalf("window root fallback bounds = %+v, want 320x240", wrFB)
				}
			})
		}
	}

	// Window visual root with nested non-window EB_inner failing in paint keeps EB_inner dirty for next frame.
	hcInnerDirty := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element { return Div().Style(NewStyle().Width(300).Height(200).Build()).ID("wr2-body") },
			func(error, func()) Element {
				return Div(
					ErrorBoundary(
						func(*Cx) Element { return Div().Style(NewStyle().Width(50).Height(20).Build()).ID("wr2-inner") },
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(120).Height(60).Build()).ID("wr2-inner-fb")
						},
					),
				)
			},
		),
	})
	t.Cleanup(hcInnerDirty.Close)
	hcInnerDirty.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "wr2-body" {
			panic("wr2-boom")
		}
		if n.cold != nil && n.cold.explicitID == "wr2-inner" {
			panic("wr2-inner-boom")
		}
	}
	hcInnerDirty.win.pipeline.render.visualStale = true
	hcInnerDirty.Frame()
	rootInnerDirty := hcInnerDirty.win.pipeline.tree.rootNode()
	innerEBDirty := findFirstKind(rootInnerDirty.children[0], kindErrorBoundary)
	if rootInnerDirty.dirty&subDirtyLayout == 0 || rootInnerDirty.dirty&subDirtyPaint == 0 {
		t.Fatalf("root lost subDirty bits from nested EB_inner paint recovery: dirty=%#x", rootInnerDirty.dirty)
	}
	if innerEBDirty == nil || innerEBDirty.dirty&dirtyLayout == 0 || innerEBDirty.dirty&dirtyPaint == 0 {
		t.Fatalf("innerEB lost dirtyLayout|dirtyPaint after window root cleanup: %+v", innerEBDirty)
	}
	if !hcInnerDirty.win.pipeline.hasFrameWork() {
		t.Fatal("nested non-window EB_inner dirty flags must survive window visual root cleanup")
	}
	hcInnerDirty.Frame()
	innerFBInfo, err := hcInnerDirty.Inspect("wr2-inner-fb")
	if err != nil || innerFBInfo.Bounds.Width != 120 || innerFBInfo.Bounds.Height != 60 {
		t.Fatalf("expected wr2-inner-fb relayout to 120x60 on frame 2, got %+v err=%v", innerFBInfo, err)
	}
	if hcInnerDirty.win.pipeline.hasFrameWork() {
		t.Fatal("expected clean frame after nested EB_inner frame 2 relayout")
	}

	// 0x0 viewport and fallback == nil on window visual root do not loop dirty.
	appZero := NewApp()
	treeZero := newTreeStore(appZero)
	pipeZero := newFramePipeline(treeZero, nil)
	rootZero := ErrorBoundary(
		func(*Cx) Element { return Div().ID("z-body") },
		nil,
	)
	pipeZero.runSyncFrame(rootZero, 0, 0, 1)
	pipeZero.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "z-body" {
			panic("z-boom")
		}
	}
	pipeZero.render.visualStale = true
	pipeZero.runSyncFrame(rootZero, 0, 0, 1)
	if pipeZero.hasFrameWork() {
		t.Fatal("0x0 window visual root with nil fallback must not stay dirty")
	}

	// 3. Non-window visual root (vp != nil) with partial overlap: origClip=50x40, targetRect=80x30 -> fbClip={40,30,50,30}.
	hcNonWin := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                300,
		Height:               200,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: Div(
			Div().Style(NewStyle().Width(300).Height(30).Build()).ID("nw-top"),
			Row(
				Div().Style(NewStyle().Width(40).Height(30).Build()).ID("nw-left"),
				Div(
					ErrorBoundary(
						func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(30).Shrink(0).Build()).ID("nw-body") },
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(180).Height(90).Shrink(0).Background(RGB(0x00aa00)).Build()).ID("nw-fb")
						},
					),
				).Style(NewStyle().Width(50).Height(40).OverflowHidden().Build()).ID("nw-clip"),
			),
		).Style(NewStyle().Column().Build()),
	})
	t.Cleanup(hcNonWin.Close)
	pipeNW := hcNonWin.win.pipeline
	origW, origH := pipeNW.lastWidth, pipeNW.lastHeight
	topBounds := findNodeByID(pipeNW.tree.rootNode(), "nw-top").bounds
	leftBounds := findNodeByID(pipeNW.tree.rootNode(), "nw-left").bounds
	pipeNW.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "nw-body" {
			panic("nw-boom")
		}
	}
	pipeNW.render.visualStale = true
	hcNonWin.Frame()
	if !pipeNW.hasFrameWork() {
		t.Fatal("non-window visual root must stay dirty for next frame relayout")
	}
	if pipeNW.lastWidth != origW || pipeNW.lastHeight != origH {
		t.Fatalf("non-window recovery mutated lastWidth/Height: %v/%v -> %v/%v", origW, origH, pipeNW.lastWidth, pipeNW.lastHeight)
	}
	nwFB := findNodeByID(pipeNW.tree.rootNode(), "nw-fb")
	wantClip := Rect{X: 40, Y: 30, Width: 50, Height: 30}
	if nwFB == nil || nwFB.clipRect != wantClip {
		t.Fatalf("non-window fallback clipRect = %+v, want %+v", nwFB, wantClip)
	}
	foundClip := false
	for _, cl := range pipeNW.render.presentedScene().Clips {
		if cl.Rect == toSceneRect(wantClip) {
			foundClip = true
			break
		}
	}
	if !foundClip {
		t.Fatalf("expected Scene.Clips to push fbClip %+v, got %+v", wantClip, pipeNW.render.presentedScene().Clips)
	}
	hcNonWin.Frame()
	if nwFB.bounds.Width != 180 || nwFB.bounds.Height != 90 {
		t.Fatalf("expected nw-fb relayout to 180x90 on frame 2, got %+v", nwFB.bounds)
	}
	if got := findNodeByID(pipeNW.tree.rootNode(), "nw-top").bounds; got != topBounds {
		t.Fatalf("top sibling moved: %+v -> %+v", topBounds, got)
	}
	if got := findNodeByID(pipeNW.tree.rootNode(), "nw-left").bounds; got != leftBounds {
		t.Fatalf("left sibling moved: %+v -> %+v", leftBounds, got)
	}
	if pipeNW.hasFrameWork() {
		t.Fatal("expected clean frame after non-window next-frame relayout")
	}

	// Non-window visual root 0x0 degenerate box and offscreen fbClip.Empty() recovery.
	hcDegen := newTestHeadless(t, corebridge.HeadlessConfig{
		Width: 100, Height: 100,
		Root: Div(
			ErrorBoundary(
				func(*Cx) Element { return Div().Style(NewStyle().Width(0).Height(0).Build()).ID("dz-body") },
				func(error, func()) Element { return Text("dz-fb") },
			),
		),
	})
	t.Cleanup(hcDegen.Close)
	dzEB := findFirstKind(hcDegen.win.pipeline.tree.rootNode(), kindErrorBoundary)
	dzEB.bounds = Rect{}
	dzEB.clipRect = Rect{}
	_ = hcDegen.win.pipeline.runFallbackInPaintTx(
		hcDegen.win.pipeline.render.workBuffer(),
		dzEB,
		errors.New("dz"),
		LightTheme(),
		1,
		Rect{Width: 100, Height: 100},
		1,
		Rect{},
		Rect{},
		nil,
	)
	if !hcDegen.win.pipeline.hasFrameWork() {
		t.Fatal("0x0 non-window fallback must remain dirty for next frame")
	}

	// 4. Phase 4a runFallbackInPaint failure cleans up uncommitted fallback children via defer.
	hcAbort := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               100,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div(
					ErrorBoundary(
						func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("ab-body") },
						func(error, func()) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(ReadContext) Color { panic("ab-p2-fail") }),
							})
						},
					),
				)
			},
			func(error, func()) Element { return Text("ab-outer-fb") },
		),
	})
	t.Cleanup(hcAbort.Close)
	hcAbort.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "ab-body" {
			panic("ab-p4-boom")
		}
	}
	hcAbort.win.pipeline.render.visualStale = true
	hcAbort.Frame()
	if hcAbort.win.pipeline.tree.arena.liveCount != 2 {
		t.Fatalf("aborted runFallbackInPaint leaked nodes: liveCount=%d want 2", hcAbort.win.pipeline.tree.arena.liveCount)
	}

	// 4a. Isolated Step 2 (PaintBindings panic) rollback without outer ErrorBoundary, verified BEFORE Close().
	hcIsoA := newTestHeadless(t, corebridge.HeadlessConfig{
		Width: 200, Height: 100,
		Root: ErrorBoundary(
			func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("iso-a-body") },
			func(error, func()) Element {
				return Mount(func(ic *InitContext) *probeComp {
					Effect(ic, func(*Cx) func() { return nil })
					return &probeComp{
						buildFn: func(*Cx) Element {
							return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
								Background: NewComputed(func(ReadContext) Color { panic("iso-a-p2") }),
							})
						},
					}
				})
			},
		),
	})
	pipeIsoA := hcIsoA.win.pipeline
	ebIsoA := pipeIsoA.tree.rootNode()
	pipeIsoA.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "iso-a-body" {
			panic("iso-a-p4")
		}
	}
	pipeIsoA.render.visualStale = true
	_ = expectErrorBoundaryPanic(t, hcIsoA.Frame)
	if len(ebIsoA.children) != 0 {
		t.Fatalf("isoA failed to clear eb.children before Close: len=%d", len(ebIsoA.children))
	}
	if len(pipeIsoA.lifecycle.pendingMount) != 1 {
		t.Fatalf("isoA pendingMount len = %d, want 1", len(pipeIsoA.lifecycle.pendingMount))
	}
	rawIsoA := pipeIsoA.tree.arena.resolveRaw(pipeIsoA.lifecycle.pendingMount[0])
	if rawIsoA == nil || rawIsoA.flags&flagDead == 0 {
		t.Fatalf("isoA uncommitted fallback node not marked dead before Close: %+v", rawIsoA)
	}
	if len(pipeIsoA.lifecycle.discardSlots) != 1 || len(pipeIsoA.lifecycle.unmountSlots) != 0 {
		t.Fatalf("isoA slot counts discard=%d unmount=%d, want 1/0", len(pipeIsoA.lifecycle.discardSlots), len(pipeIsoA.lifecycle.unmountSlots))
	}
	hcIsoA.Close()
	if pipeIsoA.tree.arena.liveCount != 0 {
		t.Fatalf("isoA arena leaked after Close: liveCount=%d", pipeIsoA.tree.arena.liveCount)
	}

	// 4b. Isolated Step 4 (container child fallback paint panic) removes fbLID from vp before Close().
	hcIsoB := newTestHeadless(t, corebridge.HeadlessConfig{
		Width: 200, Height: 100,
		Root: Column(
			ErrorBoundary(
				func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("iso-b-body") },
				func(error, func()) Element { return Text("iso-b-fb").ID("iso-b-fb") },
			),
		).ID("iso-b-vp"),
	})
	pipeIsoB := hcIsoB.win.pipeline
	vpIsoB := findNodeByID(pipeIsoB.tree.rootNode(), "iso-b-vp")
	ebIsoB := findFirstKind(vpIsoB, kindErrorBoundary)
	pipeIsoB.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "iso-b-body" {
			panic("iso-b-p4")
		}
		if n.cold != nil && n.cold.explicitID == "iso-b-fb" {
			panic("iso-b-fb-p4")
		}
	}
	pipeIsoB.render.visualStale = true
	_ = expectErrorBoundaryPanic(t, hcIsoB.Frame)
	if len(ebIsoB.children) != 0 {
		t.Fatalf("isoB failed to clear eb.children before Close: len=%d", len(ebIsoB.children))
	}
	if pipeIsoB.tree.layout.Len() != 1 {
		t.Fatalf("isoB layout.Len() = %d, want 1 (only vp)", pipeIsoB.tree.layout.Len())
	}
	if err := pipeIsoB.tree.layout.Compute(
		vpIsoB.layoutID,
		layout.Size[layout.AvailableSpace]{Width: layout.Definite(200), Height: layout.Definite(100)},
		layout.Options{RoundingScale: 1},
	); err != nil {
		t.Fatalf("isoB parent layout.Compute failed after rollback: %v", err)
	}
	hcIsoB.Close()

	// 5. Phase 4a HiDPI (scale=2) local Compute/Measure failure resets layout tree cleanly for outer recovery.
	hcHiDPI := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               120,
		Scale:                2,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div(
					ErrorBoundary(
						func(*Cx) Element { return Div().Style(NewStyle().Width(60).Height(30).Build()).ID("hd-body") },
						func(error, func()) Element { return Text("hd-fb").ID("hd-fb") },
					),
				)
			},
			func(error, func()) Element { return Text("hd-outer-fb").ID("hd-outer-fb") },
		),
	})
	t.Cleanup(hcHiDPI.Close)
	hcHiDPI.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "hd-body" {
			panic("hd-paint-boom")
		}
	}
	hcHiDPI.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		n := hcHiDPI.win.pipeline.tree.arena.resolve(id)
		if n != nil && n.cold != nil && n.cold.explicitID == "hd-fb" {
			panic("hd-measure-boom")
		}
		return layout.Size[float32]{}, false
	}
	hcHiDPI.win.pipeline.render.visualStale = true
	hcHiDPI.Frame()
	if _, err := hcHiDPI.Inspect("hd-outer-fb"); err != nil {
		t.Fatalf("HiDPI outer recovery failed: %v", err)
	}

	// 6. computeFallbackLayoutScoped recovers healthy inner boundary in place AND restarts Compute cleanly.
	hcScopedOK := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root: ErrorBoundary(
			func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(30).Build()).ID("sc-body") },
			func(error, func()) Element {
				return Div(
					ErrorBoundary(
						func(*Cx) Element { return Text("inner-meas").ID("sc-inner-meas") },
						func(error, func()) Element { return Text("inner-recovered").ID("sc-inner-fb") },
					),
				)
			},
		),
	})
	t.Cleanup(hcScopedOK.Close)
	hcScopedOK.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
		if n.cold != nil && n.cold.explicitID == "sc-body" {
			panic("sc-paint-boom")
		}
	}
	hcScopedOK.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		n := hcScopedOK.win.pipeline.tree.arena.resolve(id)
		if n != nil && n.cold != nil && n.cold.explicitID == "sc-inner-meas" {
			panic("sc-inner-measure-boom")
		}
		return layout.Size[float32]{}, false
	}
	hcScopedOK.win.pipeline.render.visualStale = true
	hcScopedOK.Frame()
	if _, err := hcScopedOK.Inspect("sc-inner-fb"); err != nil {
		t.Fatalf("computeFallbackLayoutScoped failed to recover inner boundary in place: %v", err)
	}

	// 7. Offscreen non-window fallback (non-empty origBounds, disjoint origClip -> fbClip.Empty()).
	hcOff := newTestHeadless(t, corebridge.HeadlessConfig{
		Width: 100, Height: 100,
		Root: Div(
			ErrorBoundary(
				func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()) },
				func(error, func()) Element { return Text("offscreen-fb") },
			),
		),
	})
	t.Cleanup(hcOff.Close)
	offEB := findFirstKind(hcOff.win.pipeline.tree.rootNode(), kindErrorBoundary)
	offErr := hcOff.win.pipeline.runFallbackInPaintTx(
		hcOff.win.pipeline.render.workBuffer(),
		offEB,
		errors.New("offscreen"),
		LightTheme(),
		1,
		Rect{Width: 100, Height: 100},
		1,
		Rect{X: 200, Y: 200, Width: 40, Height: 20},
		Rect{X: 0, Y: 0, Width: 100, Height: 100},
		nil,
	)
	if offErr != nil {
		t.Fatalf("offscreen runFallbackInPaint error: %v", offErr)
	}
	if !hcOff.win.pipeline.hasFrameWork() {
		t.Fatal("offscreen non-window fallback must remain dirty for next frame")
	}

	// 8. computeFallbackLayoutScoped hitting maxErrorRecoveryRounds returns collectFailedAncestors chain.
	hcScopedCap := newTestHeadless(t, corebridge.HeadlessConfig{
		Width: 200, Height: 120,
		Root: ErrorBoundary(
			func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(30).Build()) },
			func(error, func()) Element {
				return Div(
					ErrorBoundary(
						func(*Cx) Element { return Text("cap-meas").ID("cap-meas") },
						func(error, func()) Element { return Text("never") },
					),
				)
			},
		),
	})
	t.Cleanup(hcScopedCap.Close)
	capEB := findFirstKind(hcScopedCap.win.pipeline.tree.rootNode(), kindErrorBoundary)
	hcScopedCap.win.pipeline.frameRecoveryRounds = maxErrorRecoveryRounds
	hcScopedCap.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		n := hcScopedCap.win.pipeline.tree.arena.resolve(id)
		if n != nil && n.cold != nil && n.cold.explicitID == "cap-meas" {
			panic("cap-meas-boom")
		}
		return layout.Size[float32]{}, false
	}
	capErr := hcScopedCap.win.pipeline.runFallbackInPaintTx(
		hcScopedCap.win.pipeline.render.workBuffer(),
		capEB,
		errors.New("cap-outer-orig"),
		LightTheme(),
		1,
		Rect{Width: 200, Height: 120},
		1,
		Rect{Width: 200, Height: 120},
		Rect{Width: 200, Height: 120},
		nil,
	)
	if capErr == nil || !strings.Contains(capErr.Error(), "cap-outer-orig") || !strings.Contains(capErr.Error(), "cap-meas-boom") {
		t.Fatalf("computeFallbackLayoutScoped cap+1 err = %v, want full chain", capErr)
	}

	// 9. computeFallbackLayoutScoped non-panic compErr wraps original error cleanly.
	hcCompErr := newTestHeadless(t, corebridge.HeadlessConfig{
		Width: 200, Height: 120,
		Root: ErrorBoundary(
			func(*Cx) Element { return Div().Style(NewStyle().Width(80).Height(30).Build()) },
			func(error, func()) Element { return Text("comp-err-fb") },
		),
	})
	t.Cleanup(hcCompErr.Close)
	compEB := findFirstKind(hcCompErr.win.pipeline.tree.rootNode(), kindErrorBoundary)
	hcCompErr.win.pipeline.tree.layout.MarkDirty(invalidLayoutID)
	compErr := hcCompErr.win.pipeline.runFallbackInPaintTx(
		hcCompErr.win.pipeline.render.workBuffer(),
		compEB,
		errors.New("comp-outer-orig"),
		LightTheme(),
		1,
		Rect{Width: 200, Height: 120},
		1,
		Rect{Width: 200, Height: 120},
		Rect{Width: 200, Height: 120},
		nil,
	)
	var compDBE boundaryDoubleError
	if !errors.As(compErr, &compDBE) || !strings.Contains(compErr.Error(), "comp-outer-orig") || !strings.Contains(compErr.Error(), "does not exist") {
		t.Fatalf("expected boundaryDoubleError wrapping layout compErr, got %v", compErr)
	}

	// 10. leafMeasureHook handled==true overrides measured size, and textLeaf.Baselines panic wraps as phaseErrorPanic.
	hcLeaf := newTestHeadless(t, corebridge.HeadlessConfig{
		Width:                200,
		Height:               120,
		VerifyIncrementalSet: true,
		VerifyIncremental:    false,
		Root:                 Column(Text("custom").ID("leaf-custom")).Style(NewStyle().AlignItems(Start).Build()),
	})
	t.Cleanup(hcLeaf.Close)
	leafNode := findNodeByID(hcLeaf.win.pipeline.tree.rootNode(), "leaf-custom")
	hcLeaf.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		if id == leafNode.id {
			return layout.Size[float32]{Width: 77, Height: 33}, true
		}
		return layout.Size[float32]{}, false
	}
	hcLeaf.win.pipeline.tree.layout.MarkDirty(leafNode.layoutID)
	hcLeaf.win.pipeline.tree.markDirty(leafNode, dirtyLayout)
	hcLeaf.Frame()
	if leafNode.bounds.Width != 77 || leafNode.bounds.Height != 33 {
		t.Fatalf("leafMeasureHook handled=true bounds = %+v, want 77x33", leafNode.bounds)
	}
	origFonts := hcLeaf.win.pipeline.fonts
	hcLeaf.win.pipeline.fonts = &text.FontSystem{}
	leafNode.cold.text.para = nil
	pvBase := expectErrorBoundaryPanic(t, func() {
		defer func() { hcLeaf.win.pipeline.fonts = origFonts }()
		_ = leafNode.cold.text.leaf.Baselines(layout.Size[float32]{Width: 50, Height: 20})
	})
	if _, ok := pvBase.(phaseErrorPanic); !ok {
		t.Fatalf("textLeaf.Baselines panic = %T (%v), want phaseErrorPanic", pvBase, pvBase)
	}
}

func TestErrorBoundaryRecoveryRoundCaps(t *testing.T) {
	t.Parallel()

	// 1. Nested 3-layer Phase 1 explicit cascade: 2 recovery attempts fail, 3rd hits maxErrorRecoveryRounds and fails fast.
	e3 := errors.New("e3")
	fb3 := errors.New("fb3")
	fb2 := errors.New("fb2")
	pv3 := expectErrorBoundaryPanic(t, func() {
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { return Fail(e3) },
								func(error, func()) Element { return Fail(fb3) },
							)
						},
						func(error, func()) Element { return Fail(fb2) },
					)
				},
				func(error, func()) Element { return Text("eb1-should-not-run") },
			),
		})
		hc.Close()
	})
	err3, ok := pv3.(error)
	if !ok || !hasErrorInChain(err3, e3) || !hasErrorInChain(err3, fb3) || !hasErrorInChain(err3, fb2) {
		t.Fatalf("3-layer Phase 1 cascade panic = %v, want chain with e3/fb3/fb2", pv3)
	}

	// 2. Single-frame Phase 2: 2 recoveries succeed, 3rd (cap+1) fails fast with collectFailedAncestors chain.
	s2 := NewState(false)
	var mkP2Boom func(n int, err error) Element
	mkP2Boom = func(n int, err error) Element {
		return ErrorBoundary(
			func(*Cx) Element {
				return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
					Background: NewComputed(func(rc ReadContext) Color {
						if s2.Get(rc) {
							panic(err)
						}
						return RGB(0x111111)
					}),
				})
			},
			func(error, func()) Element {
				if n <= 1 {
					return Text("ok-2")
				}
				return mkP2Boom(n-1, fmt.Errorf("p2-round-%d", n-1))
			},
		)
	}
	// Exactly 2 rounds succeed.
	hc2 := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: mkP2Boom(2, errors.New("p2-round-2")),
	})
	defer hc2.Close()
	s2.Set(true)
	hc2.Frame()
	if hc2.win.pipeline.frameRecoveryRounds != maxErrorRecoveryRounds {
		t.Fatalf("frameRecoveryRounds = %d, want %d", hc2.win.pipeline.frameRecoveryRounds, maxErrorRecoveryRounds)
	}
	// 3rd round hits cap+1 and fails fast with full chain.
	s3 := NewState(false)
	var mkP2Boom3 func(n int) Element
	mkP2Boom3 = func(n int) Element {
		return ErrorBoundary(
			func(*Cx) Element {
				return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
					Background: NewComputed(func(rc ReadContext) Color {
						if s3.Get(rc) {
							panic(fmt.Sprintf("p2-cap-%d", n))
						}
						return RGB(0x111111)
					}),
				})
			},
			func(error, func()) Element {
				if n <= 1 {
					return Text("never")
				}
				return mkP2Boom3(n - 1)
			},
		)
	}
	hc3 := newTestHeadless(t, corebridge.HeadlessConfig{Root: mkP2Boom3(3)})
	defer hc3.Close()
	s3.Set(true)
	pvP2 := expectErrorBoundaryPanic(t, hc3.Frame)
	if err, ok := pvP2.(error); !ok || !strings.Contains(err.Error(), "p2-cap-3") || !strings.Contains(err.Error(), "p2-cap-2") || !strings.Contains(err.Error(), "p2-cap-1") {
		t.Fatalf("Phase 2 cap+1 panic = %v, want full chain p2-cap-3/2/1", pvP2)
	}

	// 3. Single-frame Phase 3a: 3rd recovery hits cap+1 and fails fast.
	var mkP3Boom func(n int) Element
	mkP3Boom = func(n int) Element {
		return ErrorBoundary(
			func(*Cx) Element { return Text("m").ID(fmt.Sprintf("m%d", n)) },
			func(error, func()) Element {
				if n <= 1 {
					return Text("never")
				}
				return mkP3Boom(n - 1)
			},
		)
	}
	hcP3 := newTestHeadless(t, corebridge.HeadlessConfig{Root: mkP3Boom(3)})
	defer hcP3.Close()
	hcP3.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
		n := hcP3.win.pipeline.tree.arena.resolve(id)
		if n != nil && n.cold != nil && strings.HasPrefix(n.cold.explicitID, "m") {
			panic("p3-" + n.cold.explicitID)
		}
		return layout.Size[float32]{}, false
	}
	m3 := findNodeByID(hcP3.win.pipeline.tree.rootNode(), "m3")
	hcP3.win.pipeline.tree.layout.MarkDirty(m3.layoutID)
	hcP3.win.pipeline.tree.markDirty(m3, dirtyLayout)
	pvP3 := expectErrorBoundaryPanic(t, hcP3.Frame)
	if err, ok := pvP3.(error); !ok || !strings.Contains(err.Error(), "p3-m3") || !strings.Contains(err.Error(), "p3-m2") || !strings.Contains(err.Error(), "p3-m1") {
		t.Fatalf("Phase 3a cap+1 panic = %v, want full chain p3-m3/m2/m1", pvP3)
	}

	// 4. Cross-stage total cap: after 2 recoveries in Phase 2, 2nd fallback failing in Phase 1 inherits cascadeDepth==2 and fails fast.
	sCross := NewState(false)
	crossErr := errors.New("cross-phase1-boom")
	hcCross := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
					Background: NewComputed(func(rc ReadContext) Color {
						if sCross.Get(rc) {
							panic("cross-p2-1")
						}
						return RGB(0x111111)
					}),
				})
			},
			func(error, func()) Element {
				return ErrorBoundary(
					func(*Cx) Element {
						return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
							Background: NewComputed(func(rc ReadContext) Color {
								if sCross.Get(rc) {
									panic("cross-p2-2")
								}
								return RGB(0x222222)
							}),
						})
					},
					func(error, func()) Element {
						return ErrorBoundary(
							func(*Cx) Element { return Fail(crossErr) },
							func(error, func()) Element { return Text("must-not-catch") },
						)
					},
				)
			},
		),
	})
	defer hcCross.Close()
	sCross.Set(true)
	pvCross := expectErrorBoundaryPanic(t, hcCross.Frame)
	if err, ok := pvCross.(error); !ok || !strings.Contains(err.Error(), crossErr.Error()) {
		t.Fatalf("cross-stage cap panic = %v, want %v", pvCross, crossErr)
	}

	// 5. Already-failed inner boundary passthrough does NOT consume outer cascadeDepth budget.
	// EB_outer (round 2) <- EB_mid (round 1) <- EB_inner (already failed, passthrough).
	ptFail := NewState(false)
	ptInnerOrig := errors.New("pt-inner-orig")
	ptInnerFbBoom := errors.New("pt-inner-fb-boom")
	ptMidFbBoom := errors.New("pt-mid-fb-boom")
	var outerErr error
	hcPass := newTestHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(*Cx) Element {
						return ErrorBoundary(
							func(*Cx) Element { return Fail(ptInnerOrig) },
							func(error, func()) Element {
								return Func(func(cx *Cx) Element {
									if ptFail.Get(cx) {
										return Fail(ptInnerFbBoom)
									}
									return Text("pt-inner-ok")
								})
							},
						)
					},
					func(error, func()) Element { return Fail(ptMidFbBoom) },
				)
			},
			func(err error, _ func()) Element {
				outerErr = err
				return Text("outer-recovered").ID("pt-outer-ok")
			},
		),
	})
	defer hcPass.Close()
	ptFail.Set(true)
	hcPass.Frame()
	if !errors.Is(outerErr, ptInnerOrig) || !errors.Is(outerErr, ptInnerFbBoom) || !errors.Is(outerErr, ptMidFbBoom) {
		t.Fatalf("unexpected passthrough outerErr chain: %v", outerErr)
	}
	if info, err := hcPass.Inspect("pt-outer-ok"); err != nil || info.Text.Content != "outer-recovered" {
		t.Fatalf("failed inner passthrough consumed cascadeDepth budget: %+v err=%v", info, err)
	}
}

// #28: TestM14fErrorBoundaryFallbackAndRestartMatrix verifies ADR-127:20 Layer-1 local
// fault isolation across Phase 1/2/3/4a (including resetLayoutTreeForRecovery + resetLayoutIDs),
// window-root ErrorBoundary fallback hitting clearWindowRootFallbackDirty, repeated same-frame
// restarts keeping styleTx clean, overlay build rollback, and Plan-A behavior when an active
// overlay rebuilds and a pre-PONR raw panic follows.
func TestM14fErrorBoundaryFallbackAndRestartMatrix(t *testing.T) {
	t.Parallel()

	t.Run("phase_1_2_4a_and_window_root_fallback_isolation", func(t *testing.T) {
		t.Parallel()
		failP1 := NewState(false)
		failP2 := NewState(false)
		failP4 := NewState(false)
		failRoot := NewState(false)

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                240,
			Height:               160,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: ErrorBoundary(
				func(cx *Cx) Element {
					if failRoot.Get(cx) {
						panic(errors.New("root build fail"))
					}
					return Column(
						ErrorBoundary(
							func(cx1 *Cx) Element {
								if failP1.Get(cx1) {
									panic(errors.New("phase1 fail"))
								}
								return Div().Style(NewStyle().Width(40).Height(20).Build())
							},
							func(_ error, _ func()) Element {
								return Div(Text("p1-fb")).ID("p1-fb").Style(NewStyle().Width(40).Height(20).Build())
							},
						),
						ErrorBoundary(
							func(*Cx) Element {
								return Div().Style(NewStyle().Width(40).Height(20).Build()).Paint(PaintBindings{
									Style: func(at FrameClock, s *PaintStyleBuilder) {
										if failP2.Get(at) {
											panic(errors.New("phase2 paintBindings fail"))
										}
										s.Background(RGB(0x2266aa))
									},
								})
							},
							func(_ error, _ func()) Element {
								return Div(Text("p2-fb")).ID("p2-fb").Style(NewStyle().Width(40).Height(20).Build())
							},
						),
						ErrorBoundary(
							func(*Cx) Element {
								return Canvas(func(p *Painter) {
									if failP4.Get(p) {
										panic(errors.New("phase4 canvas fail"))
									}
									p.FillRect(0, 0, 20, 20, RGB(0x22aa66))
								}).Style(NewStyle().Width(40).Height(20).Build())
							},
							func(_ error, _ func()) Element {
								return Div(Text("p4-fb")).ID("p4-fb").Style(NewStyle().Width(40).Height(20).Build())
							},
						),
					)
				},
				func(_ error, _ func()) Element {
					return Div(Text("root-fb")).ID("root-fb").Style(NewStyle().Width(100).Height(30).Build())
				},
			),
		})
		defer hc.Close()
		hc.Settle()

		failP1.Set(true)
		failP2.Set(true)
		failP4.Set(true)
		hc.Settle()
		for _, id := range []string{"p1-fb", "p2-fb", "p4-fb"} {
			if _, err := hc.Inspect(id); err != nil {
				t.Fatalf("expected fallback %q mounted: %v", id, err)
			}
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after multi-phase fallback: %v", err)
		}

		// Window-root ErrorBoundary fallback hits clearWindowRootFallbackDirty.
		failRoot.Set(true)
		hc.Settle()
		if _, err := hc.Inspect("root-fb"); err != nil {
			t.Fatalf("expected root-fb mounted: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after root fallback: %v", err)
		}
	})

	t.Run("active_overlay_rebuild_plus_isolated_boundary_and_pre_PONR_raw_panic", func(t *testing.T) {
		t.Parallel()
		ovVer := NewState(0)
		failSide := NewState(false)
		var ovAnim Animated[float32]

		hc := newHeadlessCore(corebridge.HeadlessConfig{
			Width:                240,
			Height:               160,
			ManualClock:          true,
			VerifyIncremental:    true,
			VerifyIncrementalSet: true,
			Root: Func(func(cx *Cx) Element {
				v := ovVer.Get(cx)
				return Column(
					ErrorBoundary(
						func(cx1 *Cx) Element {
							if failSide.Get(cx1) {
								panic(errors.New("isolated side failure"))
							}
							return Div().ID("side-ok").Style(NewStyle().Width(40).Height(20).Build())
						},
						func(_ error, _ func()) Element {
							return Div(Text("side-fb")).ID("side-fb").Style(NewStyle().Width(40).Height(20).Build())
						},
					),
					Overlay(OverlaySpec{
						Content: func(ocx *Cx) Element {
							if v > 0 {
								ovAnim.AnimateTo(ocx, 1, Timing{}.Duration(200*time.Millisecond))
							}
							_ = ovAnim.Value(ocx)
							id := "ov-v0"
							if v > 0 {
								id = "ov-v1"
							}
							return Div().ID(id).Style(
								NewStyle().Width(50).Height(25).
									Background(RGB(0x224488)).
									Transition(200 * time.Millisecond).Build(),
							)
						},
					}),
				)
			}),
		})
		defer hc.Close()
		hc.Settle()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("initial VerifyIncremental: %v", err)
		}

		// Trigger Layer-1 isolated boundary failure + active overlay rebuild + pre-PONR raw panic.
		pipe := hc.pipeline()
		paintsBefore := pipe.counters.Paints
		animRecBefore := len(pipe.tree.anim.reconcileIDs)
		failSide.Set(true)
		ovVer.Set(1)
		pipe.beforePublishStepHook = func(step int) {
			if step == 2 {
				panic("raw pre-PONR panic after Layer-1 boundary isolation & overlay rebuild")
			}
		}
		panicked := false
		func() {
			defer func() {
				if recover() != nil {
					panicked = true
				}
			}()
			hc.Frame()
		}()
		pipe.beforePublishStepHook = nil
		if !panicked {
			t.Fatal("expected pre-PONR raw panic")
		}
		// Layer-2 publish surface & live t.anim stay untouched before PONR.
		if pipe.counters.Paints != paintsBefore || len(pipe.tree.anim.reconcileIDs) != animRecBefore {
			t.Fatalf("Layer-2 mutated before PONR: paints=%d->%d animRec=%d->%d",
				paintsBefore, pipe.counters.Paints, animRecBefore, len(pipe.tree.anim.reconcileIDs))
		}
		// Next clean frame publishes both the Layer-1 isolated fallback AND the live rebuilt overlay cleanly.
		hc.Settle()
		if _, err := hc.Inspect("side-fb"); err != nil {
			t.Fatalf("Layer-1 isolated fallback must stay isolated after recovery: %v", err)
		}
		if _, err := hc.Inspect("ov-v1"); err != nil {
			t.Fatalf("rebuilt live overlay child must converge on recovery: %v", err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("VerifyIncremental after recovery: %v", err)
		}
	})
}

func TestOverlaySameFrameDeactivateThenRestartReactivateGlobalKeyAndSub(t *testing.T) {
	t.Parallel()
	gk := NewGlobalKey()
	anchorRef := NewRef()
	ovChildRef := NewRef()
	dropAnchorAndFail := NewState(false)
	label := NewState("v1")
	ovBuilds := 0

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                320,
		Height:               200,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Column(
			ErrorBoundary(
				func(cx *Cx) Element {
					fail := dropAnchorAndFail.Get(cx)
					var anchor Element
					if !fail {
						anchor = Div().Ref(anchorRef).ID("normal-anchor").Style(NewStyle().Width(60).Height(24).Build())
					}
					return Column(
						anchor,
						Canvas(func(p *Painter) {
							if fail {
								panic(errors.New("trigger same-frame restart to fallback anchor"))
							}
							p.FillRect(0, 0, 20, 20, testRGB(0.2, 0.6, 0.8))
						}).Style(NewStyle().Width(20).Height(20).Build()),
					)
				},
				func(_ error, _ func()) Element {
					return Column(
						Div().Ref(anchorRef).ID("fallback-anchor").Style(NewStyle().Width(60).Height(24).Build()),
						Overlay(OverlaySpec{}),
					)
				},
			),
			Overlay(OverlaySpec{
				AnchorRef: anchorRef,
				Content: func(ocx *Cx) Element {
					ovBuilds++
					return Div(Text(label.Get(ocx)).ID("ov-gk-text")).
						GlobalKey(gk).
						Ref(ovChildRef).
						ID("ov-gk-node").
						Style(NewStyle().Width(80).Height(28).Build())
				},
			}),
		),
	})
	defer hc.Close()
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}
	firstChild := resolveNodeByRef(hc, ovChildRef)
	if firstChild == nil || firstChild.flags&flagDead != 0 {
		t.Fatal("initial overlay child with GlobalKey must be live")
	}
	firstChildID := firstChild.id
	buildsBeforeRestart := ovBuilds

	// Frame 2: Phase 1 drops anchor in normal branch -> first Phase 3c deactivates overlay eagerly ->
	// Canvas panics in Phase 4a -> ErrorBoundary switches to fallback restoring anchorRef ->
	// same-frame restart reactivates the SAME ovNode cleanly without UAF or cleared buildSub deps.
	dropAnchorAndFail.Set(true)
	hc.Frame()
	if err := hc.pipeline().lastVerifyErr; err != nil {
		t.Fatalf("same-frame restart frame Oracle error: %v", err)
	}
	if ovBuilds <= buildsBeforeRestart {
		t.Fatalf("expected same-frame deactivate+reactivate rebuild of overlay, builds %d -> %d", buildsBeforeRestart, ovBuilds)
	}
	liveChild := resolveNodeByRef(hc, ovChildRef)
	if liveChild == nil {
		t.Fatal("reactivated overlay child missing after same-frame restart")
	}
	if liveChild.id == firstChildID {
		t.Fatalf("expected eagerly unmounted GlobalKey child %d to be replaced by fresh node, got same ID", firstChildID)
	}
	if liveChild.flags&flagDead != 0 {
		t.Fatal("reactivated overlay child must NOT have flagDead after PONR commit")
	}
	if liveChild.layoutID == invalidLayoutID {
		t.Fatal("reactivated overlay child must have valid layoutID")
	}
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-restart VerifyIncremental: %v", err)
	}
	info, err := hc.Inspect("ov-gk-text")
	if err != nil || info.Text == nil || info.Text.Content != "v1" {
		t.Fatalf("reactivated overlay text = (%+v, %v), want v1", info, err)
	}

	// Subsequent State update MUST still trigger overlay buildSub cleanly (deps not wiped by B.5).
	buildsBefore := ovBuilds
	label.Set("v2")
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-update VerifyIncremental: %v", err)
	}
	if ovBuilds <= buildsBefore {
		t.Fatalf("overlay buildSub lost label dependency after same-frame restart: builds %d -> %d", buildsBefore, ovBuilds)
	}
	info, err = hc.Inspect("ov-gk-text")
	if err != nil || info.Text == nil || info.Text.Content != "v2" {
		t.Fatalf("updated overlay text = (%+v, %v), want v2", info, err)
	}
}

func TestForceDismissOverlayPrePONRPanicDoesNotLeakAnimReconcileID(t *testing.T) {
	t.Parallel()
	ovOpen := NewState(true)
	var ovAnim Animated[float32]

	hc := newHeadlessCore(corebridge.HeadlessConfig{
		Width:                320,
		Height:               200,
		ManualClock:          true,
		VerifyIncremental:    true,
		VerifyIncrementalSet: true,
		Root: Func(func(cx *Cx) Element {
			var content func(*Cx) Element
			if ovOpen.Get(cx) {
				content = func(ocx *Cx) Element {
					ovAnim.AnimateTo(ocx, 100, Timing{}.Duration(300*time.Millisecond).Ease(Linear))
					_ = ovAnim.Value(ocx)
					return Div().ID("ov-anim-body").Style(NewStyle().Width(60).Height(30).Build())
				}
			}
			return Overlay(OverlaySpec{Content: content})
		}),
	})
	defer hc.Close()
	hc.Settle()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("initial VerifyIncremental: %v", err)
	}
	pipe := hc.pipeline()
	if len(pipe.tree.anim.reconcileIDs) != 1 || !hc.win.animating() {
		t.Fatalf("expected 1 active overlay anim reconcileID before dismiss, got len=%d animating=%v",
			len(pipe.tree.anim.reconcileIDs), hc.win.animating())
	}

	// Dismiss overlay and inject pre-PONR raw panic at step 2: rollbackOverlayPublishTx must
	// clear the deactivated overlay's reconcileID immediately so animating() never stalls/leaks.
	ovOpen.Set(false)
	pipe.beforePublishStepHook = func(s int) {
		if s == 2 {
			panic("pre-PONR panic after overlay deactivation")
		}
	}
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		hc.Frame()
	}()
	pipe.beforePublishStepHook = nil
	if !panicked {
		t.Fatal("expected pre-PONR panic")
	}
	if len(pipe.tree.anim.reconcileIDs) != 0 || hc.win.animating() {
		t.Fatalf("deactivated overlay leaked anim reconcileID across pre-PONR rollback: len=%d animating=%v",
			len(pipe.tree.anim.reconcileIDs), hc.win.animating())
	}

	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("post-recovery VerifyIncremental: %v", err)
	}
}
