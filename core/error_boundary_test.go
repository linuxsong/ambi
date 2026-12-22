package core

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
)

func TestErrorBoundaryAllPhasesAndSceneRewind(t *testing.T) {
	// Phase 1 panic + OnError once + ResetKey (NaN and uncomparable struct) + retry.
	t.Run("phase1_resetkey_retry_onerror", func(t *testing.T) {
		boom := errors.New("boom-phase1")
		shouldFail := NewState(true)
		resetKey := NewCustomState[any](math.NaN(), func(a, b any) bool { return false })
		var onErrCalls int
		var retryFn func()
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Func(func(cx *Cx) Element {
				return ErrorBoundary(
					func(bcx *Cx) Element {
						if shouldFail.Get(bcx) {
							return Fail(boom)
						}
						return Text("recovered").ID("ok")
					},
					func(err error, retry func()) Element {
						retryFn = retry
						return Text("fallback: " + err.Error()).ID("fb")
					},
				).ResetKey(resetKey.Get(cx)).OnError(func(err error) {
					onErrCalls++
				})
			}),
		))
		defer hc.Close()

		if onErrCalls != 1 {
			t.Fatalf("OnError calls = %d, want 1", onErrCalls)
		}
		if _, err := hc.Inspect("fb"); err != nil {
			t.Fatalf("expected fallback node: %v", err)
		}
		// Same NaN resetKey must NOT exit error state.
		hc.Run(func(any) { resetKey.Set(math.NaN()) })
		if _, err := hc.Inspect("fb"); err != nil {
			t.Fatalf("NaN==NaN should keep boundary in error state: %v", err)
		}
		// Uncomparable struct resetKey must NOT panic and DOES exit error state.
		shouldFail.Set(false)
		hc.Run(func(any) { resetKey.Set(struct{ s []int }{s: []int{1}}) })
		if _, err := hc.Inspect("ok"); err != nil {
			t.Fatalf("uncomparable ResetKey change did not recover: %v", err)
		}
		// Trigger error again and recover via retry().
		hc.Run(func(any) { shouldFail.Set(true) })
		if onErrCalls != 2 {
			t.Fatalf("OnError calls after second failure = %d, want 2", onErrCalls)
		}
		hc.Run(func(any) {
			shouldFail.Set(false)
			retryFn()
		})
		if _, err := hc.Inspect("ok"); err != nil {
			t.Fatalf("retry() did not recover: %v", err)
		}
	})

	// Phase 3a Leaf.Measure panic recovery.
	t.Run("phase3a_measure_panic", func(t *testing.T) {
		var caught error
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Column(
				ErrorBoundary(
					func(*Cx) Element { return Text("measure-me").ID("mleaf") },
					func(err error, _ func()) Element {
						caught = err
						return Text("measure-fb").ID("mfb")
					},
				),
			),
		))
		defer hc.Close()

		info, err := hc.Inspect("mleaf")
		if err != nil {
			t.Fatalf("Inspect(mleaf): %v", err)
		}
		targetID := NodeID(info.NodeID)
		hc.win.pipeline.tree.leafMeasureHook = func(id NodeID, _ layout.Size[float32], _ layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			if id == targetID {
				panic("measure explosion")
			}
			return layout.Size[float32]{}, false
		}
		n := hc.win.pipeline.tree.resolve(targetID)
		hc.win.pipeline.tree.layout.MarkDirty(n.layoutID)
		hc.win.pipeline.tree.markDirty(n, dirtyLayout)
		hc.Frame()
		if caught == nil || !strings.Contains(caught.Error(), "measure explosion") {
			t.Fatalf("caught = %v, want measure explosion", caught)
		}
		if _, err := hc.Inspect("mfb"); err != nil {
			t.Fatalf("missing fallback after measure panic: %v", err)
		}
	})

	// Phase 4a Paint panic with dirty Transform/Clip/Layer verifies sc.Rewind(m).
	t.Run("phase4a_paint_panic_rewinds_scene", func(t *testing.T) {
		var caught error
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Column(
				Div().ID("before").Style(NewStyle().Width(50).Height(20).Background(RGB(0x112233)).Build()),
				ErrorBoundary(
					func(*Cx) Element {
						return Div().ID("boom-paint").Style(NewStyle().Width(80).Height(30).Background(RGB(0x445566)).Build())
					},
					func(err error, _ func()) Element {
						caught = err
						return Div().ID("paint-fb").Style(NewStyle().Width(120).Height(60).Background(RGB(0xaa0000)).Build())
					},
				),
				Div().ID("after").Style(NewStyle().Width(50).Height(20).Background(RGB(0x778899)).Build()),
			),
		))
		defer hc.Close()

		info, err := hc.Inspect("boom-paint")
		if err != nil {
			t.Fatalf("Inspect(boom-paint): %v", err)
		}
		boomID := NodeID(info.NodeID)
		hc.win.pipeline.tree.beforePaintNode = func(sc *scene.Scene, n *RenderNode) {
			if n.id == boomID {
				sc.SetTransform(scene.Transform{Scale: 3, X: 99, Y: 77})
				sc.PushClip(scene.Rect{X: 1, Y: 1, W: 2, H: 2})
				sc.PushLayer(scene.Layer{Bounds: scene.Rect{X: 0, Y: 0, W: 10, H: 10}, Opacity: 0.5})
				panic("paint explosion")
			}
		}
		hc.win.pipeline.render.visualStale = true
		hc.Frame()

		if caught == nil || !strings.Contains(caught.Error(), "paint explosion") {
			t.Fatalf("caught = %v, want paint explosion", caught)
		}
		sc := hc.win.pipeline.render.presentedScene()
		if sc.ClipDepth() != 0 || sc.LayerDepth() != 0 {
			t.Fatalf("scene stacks leaked after Rewind: clipDepth=%d layerDepth=%d", sc.ClipDepth(), sc.LayerDepth())
		}
		if xf := sc.Transform(); xf != (scene.Transform{Scale: 1}) {
			t.Fatalf("scene transform leaked after Rewind: %+v", xf)
		}
		// Non-tight boundary fallback had different height (60 vs 30), so next-frame dirtyLayout must be set.
		if !hc.win.pipeline.keepLayoutDirtyAfterPaint {
			t.Fatal("expected non-tight fallback size change to schedule next-frame layout")
		}
		hc.win.pipeline.tree.beforePaintNode = nil
		hc.Frame()
		fbInfo, err := hc.Inspect("paint-fb")
		if err != nil || fbInfo.Bounds.Height != 60 {
			t.Fatalf("after follow-up layout fallback = %+v, %v", fbInfo, err)
		}
	})
}

func TestErrorBoundaryRedlines(t *testing.T) {
	// 1. Fail(nil) is a no-op emptySlotSingleton.
	if Fail(nil) != emptySlotSingleton {
		t.Fatal("Fail(nil) must return emptySlotSingleton")
	}

	// 2. Uncaught without outer boundary fails fast via panic.
	t.Run("no_boundary_fail_fast", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected fail-fast panic without outer ErrorBoundary")
			}
		}()
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(Fail(errors.New("fatal"))))
		hc.Close()
	})

	// 3. lifecyclePhaseError is NEVER swallowed by ErrorBoundary.
	t.Run("never_swallow_lifecycle_phase_error", func(t *testing.T) {
		s := NewState(0)
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("expected lifecyclePhaseError to escape ErrorBoundary")
			}
			if !isUncatchablePanic(r) {
				t.Fatalf("expected lifecyclePhaseError, got %T (%v)", r, r)
			}
		}()
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Func(func(cx *Cx) Element {
				_ = s.Get(cx)
				return ErrorBoundary(
					func(*Cx) Element {
						s.Set(1) // illegal write in Build
						return Text("never")
					},
					func(error, func()) Element { return Text("must-not-catch") },
				)
			}),
		))
		hc.Close()
	})

	// 4. Fallback secondary crash wraps both original and fallback errors.
	t.Run("fallback_double_error", func(t *testing.T) {
		origErr := errors.New("orig-err")
		fbErr := errors.New("fb-err")
		defer func() {
			r := recover()
			err, ok := r.(error)
			if !ok {
				t.Fatalf("expected double error, got %T (%v)", r, r)
			}
			if !errors.Is(err, origErr) || !errors.Is(err, fbErr) {
				t.Fatalf("double error missing cause: %v", err)
			}
		}()
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			ErrorBoundary(
				func(*Cx) Element { return Fail(origErr) },
				func(error, func()) Element { panic(fbErr) },
			),
		))
		hc.Close()
	})

	// 5. Private() boundary redacts fallback InspectText.
	t.Run("private_redacts_fallback", func(t *testing.T) {
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Div(
				ErrorBoundary(
					func(*Cx) Element { return Fail(errors.New("secret-token-123")) },
					func(err error, _ func()) Element { return Text(err.Error()).ID("secret-fb") },
				),
			).Private(),
		))
		defer hc.Close()
		info, err := hc.Inspect("secret-fb")
		if err != nil {
			t.Fatalf("Inspect(secret-fb): %v", err)
		}
		if !info.Private || info.Text == nil || !info.Text.Redacted || info.Text.Content != "" {
			t.Fatalf("Private fallback leaked error text: %+v text=%+v", info, info.Text)
		}
	})

	// 6. Directional GlobalKey protection:
	// Case A: crashing source inside ErrorBoundary while node legitimately moved to live sibling -> stays alive!
	t.Run("global_key_source_boundary_crash_keeps_alive", func(t *testing.T) {
		gk := NewGlobalKey()
		move := NewState(false)
		var inst *statefulItem
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Func(func(cx *Cx) Element {
				node := GlobalKeyed(gk, Mount(func(*InitContext) *statefulItem {
					inst = &statefulItem{id: "gk-node", state: NewState(1)}
					return inst
				}))
				if move.Get(cx) {
					return Column(
						ErrorBoundary(
							func(*Cx) Element { return Fail(errors.New("src-crash")) },
							func(error, func()) Element { return Text("src-fb") },
						),
						Div(node).ID("external-dst"),
					)
				}
				return Column(
					ErrorBoundary(
						func(*Cx) Element { return Div(node).ID("src") },
						func(error, func()) Element { return Text("src-fb") },
					),
					Div().ID("external-dst"),
				)
			}),
		))
		defer hc.Close()
		hc.Run(func(any) { move.Set(true) })
		if inst.unmount != 0 {
			t.Fatalf("migrated GlobalKey node was wrongly unmounted: unmount=%d", inst.unmount)
		}
		if _, err := hc.Inspect("gk-node"); err != nil {
			t.Fatalf("migrated GlobalKey node missing: %v", err)
		}
	})

	// Case B: crashing receiver inside ErrorBoundary while old parent abandoned node -> unmounts cleanly!
	t.Run("global_key_receiver_boundary_crash_unmounts", func(t *testing.T) {
		gk := NewGlobalKey()
		move := NewState(false)
		var inst *statefulItem
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			Func(func(cx *Cx) Element {
				node := GlobalKeyed(gk, Mount(func(*InitContext) *statefulItem {
					inst = &statefulItem{id: "gk-recv", state: NewState(1)}
					return inst
				}))
				if move.Get(cx) {
					return Column(
						Div().ID("old-parent"),
						ErrorBoundary(
							func(*Cx) Element { return Column(node, Fail(errors.New("recv-crash"))) },
							func(error, func()) Element { return Text("recv-fb") },
						),
					)
				}
				return Column(
					Div(node).ID("old-parent"),
					Div().ID("dst"),
				)
			}),
		))
		defer hc.Close()
		hc.Run(func(any) { move.Set(true) })
		if inst.unmount != 1 {
			t.Fatalf("abandoned GlobalKey node inside crashing receiver leaked: unmount=%d, want 1", inst.unmount)
		}
	})

	// 7. Uncommitted fragment (flagMounted == 0) never fires OnUnmount.
	t.Run("uncommitted_component_zero_unmount", func(t *testing.T) {
		var ghost *statefulItem
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			ErrorBoundary(
				func(*Cx) Element {
					return Column(
						Mount(func(*InitContext) *statefulItem {
							ghost = &statefulItem{id: "ghost", state: NewState(0)}
							return ghost
						}),
						Fail(errors.New("abort-first-frame")),
					)
				},
				func(error, func()) Element { return Text("fb") },
			),
		))
		defer hc.Close()
		if ghost != nil && (ghost.mounted != 0 || ghost.unmount != 0) {
			t.Fatalf("uncommitted component ran lifecycle: mounted=%d unmount=%d", ghost.mounted, ghost.unmount)
		}
	})

	// 8. maxErrorRecoveryRounds boundary: Phase 3a repeated failure past cap fails fast.
	t.Run("phase3a_exceeds_max_recovery_rounds", func(t *testing.T) {
		defer func() {
			if r := recover(); r == nil {
				t.Fatal("expected fail-fast panic when Phase 3a recovery exceeds maxErrorRecoveryRounds")
			}
		}()
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(
			ErrorBoundary(
				func(*Cx) Element {
					return ErrorBoundary(
						func(*Cx) Element {
							return ErrorBoundary(
								func(*Cx) Element { return Text("a").ID("pa") },
								func(error, func()) Element { return Text("fb1").ID("pfb1") },
							)
						},
						func(error, func()) Element { return Text("fb2").ID("pfb2") },
					)
				},
				func(error, func()) Element { return Text("fb3").ID("pfb3") },
			),
		))
		defer hc.Close()
		hc.win.pipeline.tree.leafMeasureHook = func(NodeID, layout.Size[float32], layout.Size[layout.AvailableSpace]) (layout.Size[float32], bool) {
			panic("infinite measure loop")
		}
		info, _ := hc.Inspect("pa")
		n := hc.win.pipeline.tree.resolve(NodeID(info.NodeID))
		hc.win.pipeline.tree.layout.MarkDirty(n.layoutID)
		hc.win.pipeline.tree.markDirty(n, dirtyLayout)
		hc.Frame()
	})

	// 9. maxErrorRecoveryRounds boundary: Phase 4a fallback paint panic raises double error (tight and non-tight).
	t.Run("phase4a_fallback_paint_panic_double_error", func(t *testing.T) {
		t.Run("tight", func(t *testing.T) {
			defer func() {
				r := recover()
				var dbl boundaryDoubleError
				if err, ok := r.(error); !ok || !errors.As(err, &dbl) {
					t.Fatalf("expected boundaryDoubleError, got %T (%v)", r, r)
				}
			}()
			hc := newHeadlessCore(newDefaultTestHeadlessConfig(
				ErrorBoundary(
					func(*Cx) Element { return Div().ID("orig-p4").Style(NewStyle().Width(40).Height(20).Build()) },
					func(error, func()) Element { return Div().ID("fb-p4").Style(NewStyle().Width(40).Height(20).Build()) },
				),
			))
			defer hc.Close()
			hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
				if n.explicitID() == "orig-p4" || n.explicitID() == "fb-p4" {
					panic("paint always fails")
				}
			}
			hc.win.pipeline.render.visualStale = true
			hc.Frame()
		})
		t.Run("non_tight_rewinds_m2", func(t *testing.T) {
			defer func() {
				r := recover()
				var dbl boundaryDoubleError
				if err, ok := r.(error); !ok || !errors.As(err, &dbl) {
					t.Fatalf("expected boundaryDoubleError, got %T (%v)", r, r)
				}
			}()
			hc := newHeadlessCore(newDefaultTestHeadlessConfig(
				Column(
					ErrorBoundary(
						func(*Cx) Element { return Div().ID("orig-nt").Style(NewStyle().Width(40).Height(20).Build()) },
						func(error, func()) Element { return Div().ID("fb-nt").Style(NewStyle().Width(60).Height(30).Build()) },
					),
				),
			))
			defer hc.Close()
			hc.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
				if n.explicitID() == "orig-nt" || n.explicitID() == "fb-nt" {
					panic("non-tight paint always fails")
				}
			}
			hc.win.pipeline.render.visualStale = true
			hc.Frame()
		})
	})

	// 10. maxFlowDepth cap / cap+1 boundary caught by ErrorBoundary.
	t.Run("max_flow_depth_boundary", func(t *testing.T) {
		wrapBranchDepth := func(depth int, inner Element) Element {
			cur := inner
			for range depth {
				cur = IfElse(true, cur, nil)
			}
			return cur
		}
		hcOK := newHeadlessCore(newDefaultTestHeadlessConfig(
			ErrorBoundary(
				func(*Cx) Element { return wrapBranchDepth(maxFlowDepth, Text("ok").ID("deep-ok")) },
				func(error, func()) Element { return Text("bad").ID("deep-bad") },
			),
		))
		defer hcOK.Close()
		if _, err := hcOK.Inspect("deep-ok"); err != nil {
			t.Fatalf("depth==maxFlowDepth should succeed: %v", err)
		}

		var caught error
		hcOver := newHeadlessCore(newDefaultTestHeadlessConfig(
			ErrorBoundary(
				func(*Cx) Element { return wrapBranchDepth(maxFlowDepth+1, Text("ok").ID("deep-ok")) },
				func(err error, _ func()) Element {
					caught = err
					return Text("bad").ID("deep-bad")
				},
			),
		))
		defer hcOver.Close()
		if !errors.Is(caught, errMaxFlowDepthExceeded) {
			t.Fatalf("depth==maxFlowDepth+1 err = %v, want errMaxFlowDepthExceeded", caught)
		}
	})

	// 11. maxPostCommitEventsPerBatch cap / cap+1 boundary.
	t.Run("post_commit_batch_cap_boundary", func(t *testing.T) {
		hc := newHeadlessCore(newDefaultTestHeadlessConfig(Div().ID("root")))
		defer hc.Close()
		ran := 0
		for range maxPostCommitEventsPerBatch + 3 {
			hc.win.pipeline.lifecycle.postEvents = append(hc.win.pipeline.lifecycle.postEvents, func() {
				ran++
			})
		}
		hc.win.pipeline.drainPostEvents()
		if ran != maxPostCommitEventsPerBatch {
			t.Fatalf("first batch ran %d events, want %d", ran, maxPostCommitEventsPerBatch)
		}
		if rem := len(hc.win.pipeline.lifecycle.postEvents); rem != 3 {
			t.Fatalf("remaining queued events = %d, want 3", rem)
		}
		hc.win.pipeline.drainPostEvents()
		if ran != maxPostCommitEventsPerBatch+3 {
			t.Fatalf("second batch total ran %d events, want %d", ran, maxPostCommitEventsPerBatch+3)
		}
	})
}
