package core

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type oracleTestWaiterHook struct {
	resolves int
}

func (h *oracleTestWaiterHook) OnWindowAdded(any)    {}
func (h *oracleTestWaiterHook) OnWindowRemoved(any)  {}
func (h *oracleTestWaiterHook) OnAppClosing()        {}
func (h *oracleTestWaiterHook) OnResolveWaiters(any) { h.resolves++ }

type oracleCompProbe struct {
	buildCount *int
	buildFn    func(cx *Cx) Element
}

func (c *oracleCompProbe) Build(cx *Cx) Element {
	if c.buildCount != nil {
		*c.buildCount++
	}
	return c.buildFn(cx)
}

type oracleValueComp struct {
	id int
	fn func()
}

func (c oracleValueComp) Build(*Cx) Element {
	return Text(fmt.Sprintf("val-%d", c.id))
}

type oracleCardProps struct {
	title string
	onTap func()
}

type oracleConfigPtr struct {
	N     int
	OnTap func()
}

type oracleSelfNoFunc struct {
	Val  int
	Next *oracleSelfNoFunc
}

type oracleSelfWithFunc struct {
	Val  int
	Next *oracleSelfWithFunc
	Fn   func()
}

type oracleUncompStruct struct {
	_    int
	vals []int
	sub  *oracleUncompStruct
}

func newOracleHeadless(t *testing.T, cfg corebridge.HeadlessConfig) *headlessCore {
	t.Helper()
	if !cfg.VerifyIncrementalSet {
		cfg.VerifyIncrementalSet = true
		cfg.VerifyIncremental = true
	}
	return newTestHeadless(t, cfg)
}

func mustOracleMismatch(t *testing.T, label string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected oracleMismatchError, got nil", label)
	}
	if _, ok := errors.AsType[oracleMismatchError](err); !ok {
		t.Fatalf("%s: got %T (%v), want oracleMismatchError", label, err, err)
	}
}

func TestIncrementalOracleDetectsInjectedDrift(t *testing.T) {
	t.Parallel()

	t.Run("whitebox_mutations", func(t *testing.T) {
		t.Parallel()
		stA := NewState(RGB(0x112233))
		stB := NewState(RGB(0x112233))
		hoverStyle := NewStyle().Width(60).Height(30).Background(RGB(0x202020)).
			Hover(NewStyle().Background(RGB(0x993300)).Build()).
			Build()
		plainStyle := NewStyle().Width(60).Height(30).Background(RGB(0x101010)).Build()
		altStyle := NewStyle().Width(60).Height(30).Background(RGB(0x444444)).Build()

		cases := []struct {
			name   string
			root   Element
			mutate func(hc *headlessCore)
		}{
			{
				name: "tamper_bounds",
				root: Div().Style(plainStyle).ID("box"),
				mutate: func(hc *headlessCore) {
					n := findNodeByID(hc.win.pipeline.tree.rootNode(), "box")
					n.bounds.Width += 5
				},
			},
			{
				name: "tamper_text_content",
				root: Text("hello").ID("txt"),
				mutate: func(hc *headlessCore) {
					n := findNodeByID(hc.win.pipeline.tree.rootNode(), "txt")
					n.cold.text.content = "drifted"
				},
			},
			{
				name: "stale_declared_style",
				root: Div().Style(plainStyle).ID("sbox"),
				mutate: func(hc *headlessCore) {
					n := findNodeByID(hc.win.pipeline.tree.rootNode(), "sbox")
					n.declaredStyle = altStyle
				},
			},
			{
				name: "hover_flag_without_dirty_style",
				root: Div().Style(hoverStyle).ID("hbox"),
				mutate: func(hc *headlessCore) {
					n := findNodeByID(hc.win.pipeline.tree.rootNode(), "hbox")
					n.flags |= flagHasHover
				},
			},
			{
				name: "transparent_host_opacity",
				root: Func(func(*Cx) Element { return Div().Style(plainStyle) }),
				mutate: func(hc *headlessCore) {
					hc.win.pipeline.tree.rootNode().opacity = 0.5
				},
			},
			{
				name: "transparent_host_content_size",
				root: Func(func(*Cx) Element { return Div().Style(plainStyle) }),
				mutate: func(hc *headlessCore) {
					hc.win.pipeline.tree.rootNode().contentSize.Width = 99
				},
			},
			{
				name: "transparent_host_arena_flags_dir",
				root: Func(func(*Cx) Element { return Div().Style(plainStyle) }),
				mutate: func(hc *headlessCore) {
					hc.win.pipeline.tree.rootNode().setEffectiveLayoutDir(LayoutDirectionRightToLeft)
				},
			},
			{
				name: "swap_same_value_paint_state_source",
				root: Div().Style(plainStyle).Paint(PaintBindings{Background: stA}).ID("pbox"),
				mutate: func(hc *headlessCore) {
					n := findNodeByID(hc.win.pipeline.tree.rootNode(), "pbox")
					n.cold.paintBindings.Background = stB
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				hc := newOracleHeadless(t, corebridge.HeadlessConfig{Root: tc.root})
				defer hc.Close()
				if err := hc.VerifyIncremental(); err != nil {
					t.Fatalf("clean VerifyIncremental() = %v, want nil", err)
				}
				tc.mutate(hc)
				mustOracleMismatch(t, tc.name+" VerifyIncremental", hc.VerifyIncremental())
				hc.Frame()
				mustOracleMismatch(t, tc.name+" idle Frame", hc.win.pipeline.lastVerifyErr)
				if errs := hc.Errors(); len(errs) == 0 {
					t.Fatalf("%s: expected Errors() to include lastVerifyErr", tc.name)
				}
			})
		}
	})

	t.Run("external_var_and_func_props_drift_idle_check", func(t *testing.T) {
		t.Parallel()
		extLabel := "v1"
		app := NewApp()
		waiter := &oracleTestWaiterHook{}
		detach, err := corebridge.AppBridge(app).AttachAgentHook(waiter)
		if err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}
		defer detach()

		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			App:         app,
			ManualClock: true,
			Root: Func(func(*Cx) Element {
				return Text(extLabel).ID("ext")
			}),
		})
		defer hc.Close()
		hc.win.pipeline.manualClock = false
		fixedTime := time.Unix(100, 0).UTC()
		hc.win.pipeline.now = fixedTime
		countersBefore := hc.Counters()
		resolvesBefore := waiter.resolves

		extLabel = "v2"
		mustOracleMismatch(t, "external var VerifyIncremental", hc.VerifyIncremental())
		hc.Frame()
		mustOracleMismatch(t, "external var idle Frame", hc.win.pipeline.lastVerifyErr)
		if hc.Counters() != countersBefore {
			t.Fatalf("idle Frame mutated counters: before=%+v after=%+v", countersBefore, hc.Counters())
		}
		if !hc.win.pipeline.now.Equal(fixedTime) {
			t.Fatalf("idle Frame mutated pipeline.now: got=%v want=%v", hc.win.pipeline.now, fixedTime)
		}
		if waiter.resolves != resolvesBefore {
			t.Fatalf("idle Frame woke OnResolveWaiters: %d -> %d", resolvesBefore, waiter.resolves)
		}

		// Close preserves lastVerifyErr idempotently.
		hc.Close()
		e1 := hc.Errors()
		e2 := hc.Errors()
		if len(e1) != 1 || len(e2) != 1 || e1[0].Error() != e2[0].Error() {
			t.Fatalf("closed Errors() snapshot mismatch: %v vs %v", e1, e2)
		}

		// MountWith containing a Func prop capturing drifting external state.
		extProp := "p1"
		hcFunc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(*Cx) Element {
				return MountWith(struct{ render func() Element }{
					render: func() Element { return Text(extProp) },
				}, func(_ *InitContext, props ReadSource[struct{ render func() Element }]) *oracleCompProbe {
					return &oracleCompProbe{
						buildFn: func(cx *Cx) Element {
							return props.Get(cx).render()
						},
					}
				})
			}),
		})
		defer hcFunc.Close()
		if err := hcFunc.VerifyIncremental(); err != nil {
			t.Fatalf("clean func-props VerifyIncremental() = %v", err)
		}
		extProp = "p2"
		mustOracleMismatch(t, "func-props VerifyIncremental", hcFunc.VerifyIncremental())
		hcFunc.Frame()
		mustOracleMismatch(t, "func-props idle Frame", hcFunc.win.pipeline.lastVerifyErr)
	})

	t.Run("pending_work_gates_and_no_selector_flush", func(t *testing.T) {
		t.Parallel()
		// Root reads Computed backed by Selector; mutating upstream moves rootSub to computedCheck.
		base := NewState(1)
		sel := NewSelector(func(rc ReadContext) int { return base.Get(rc) })
		compRuns := 0
		derived := NewComputed(func(rc ReadContext) bool {
			compRuns++
			return sel.Is(rc, 2)
		})
		hc := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Func(func(cx *Cx) Element {
				return Text(fmt.Sprintf("%v", derived.Get(cx))).ID("sel")
			}),
		})
		defer hc.Close()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("settled VerifyIncremental() = %v", err)
		}
		runsBefore := compRuns
		hc.app.Batch(func() {
			base.Set(2)
			if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
				t.Fatalf("inside Batch VerifyIncremental() = %v, want pending work", err)
			}
		})
		if hc.win.pipeline.tree.rootNode().cold.buildSub.state != computedCheck {
			t.Fatalf("expected func buildSub in computedCheck, got %v", hc.win.pipeline.tree.rootNode().cold.buildSub.state)
		}
		// Verify pending root.dirty|buildSub check does not execute Computed or flush selector.
		runsCheck := compRuns
		stateBefore := hc.win.pipeline.tree.rootNode().cold.buildSub.state
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("pending VerifyIncremental() = %v, want pending work", err)
		}
		if compRuns != runsCheck || hc.win.pipeline.tree.rootNode().cold.buildSub.state != stateBefore {
			t.Fatalf("VerifyIncremental flushed reactive graph: runs %d->%d state %v->%v",
				runsCheck, compRuns, stateBefore, hc.win.pipeline.tree.rootNode().cold.buildSub.state)
		}
		hc.Frame()
		if compRuns == runsBefore {
			t.Fatal("expected Computed to run on settle Frame")
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("after settle VerifyIncremental() = %v", err)
		}

		// Force rootSub to computedCheck directly without flushing selectors.
		hc.win.pipeline.tree.rootSub.state = computedCheck
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("computedCheck VerifyIncremental() = %v, want pending work", err)
		}
		hc.win.pipeline.tree.rootSub.state = computedClean

		// Pending postEvents.
		hc.win.pipeline.enqueuePostEvent(func() {})
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("postEvents VerifyIncremental() = %v, want pending work", err)
		}
		hc.Frame()
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("after postEvents VerifyIncremental() = %v", err)
		}

		// Inside Effect callback on its own headless handle.
		effTrigger := NewState(0)
		var ownEffErr error
		var hcEff *headlessCore
		hcEff = newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: Mount(func(ic *InitContext) *oracleCompProbe {
				Effect(ic, func(cx *Cx) func() {
					if effTrigger.Get(cx) == 1 {
						ownEffErr = hcEff.VerifyIncremental()
					}
					return nil
				})
				return &oracleCompProbe{buildFn: func(*Cx) Element { return Div() }}
			}),
		})
		defer hcEff.Close()
		hc.app.pendingEffects = append(hc.app.pendingEffects, &effectNode{})
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("pendingEffects VerifyIncremental() = %v, want pending work", err)
		}
		hc.app.pendingEffects = nil
		hc.app.pendingSel = append(hc.app.pendingSel, &selectorCore{})
		if err := hc.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("pendingSel VerifyIncremental() = %v, want pending work", err)
		}
		hc.app.pendingSel = nil
		effTrigger.Set(1)
		hcEff.Frame()
		if !errors.Is(ownEffErr, errVerifyIncrementalPendingWork) {
			t.Fatalf("inside Effect VerifyIncremental() = %v, want pending work", ownEffErr)
		}

		// Re-entrant call inside reference Build.
		var reenterErr error
		var hcRe *headlessCore
		hcRe = newOracleHeadless(t, corebridge.HeadlessConfig{
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
			Root: Func(func(cx *Cx) Element {
				if IsVerifyReadOnly(cx) {
					reenterErr = hcRe.VerifyIncremental()
				}
				return Div()
			}),
		})
		defer hcRe.Close()
		if err := hcRe.VerifyIncremental(); err != nil {
			t.Fatalf("reenter test VerifyIncremental() = %v", err)
		}
		if !errors.Is(reenterErr, errVerifyIncrementalPendingWork) {
			t.Fatalf("reentrant VerifyIncremental() = %v, want pending work", reenterErr)
		}

		// Non-window visual root Phase 4a fallback stays unsettled until next Frame.
		hcNW := newOracleHeadless(t, corebridge.HeadlessConfig{
			VerifyIncrementalSet: true,
			VerifyIncremental:    false,
			Root: Div(
				ErrorBoundary(
					func(*Cx) Element { return Div().Style(NewStyle().Width(40).Height(20).Build()).ID("nw-b") },
					func(error, func()) Element { return Div().Style(NewStyle().Width(80).Height(40).Build()) },
				),
			),
		})
		defer hcNW.Close()
		hcNW.win.pipeline.tree.beforePaintNode = func(_ *scene.Scene, n *RenderNode) {
			if n.cold != nil && n.cold.explicitID == "nw-b" {
				panic("nw-p4")
			}
		}
		hcNW.win.pipeline.render.visualStale = true
		hcNW.Frame()
		if err := hcNW.VerifyIncremental(); !errors.Is(err, errVerifyIncrementalPendingWork) {
			t.Fatalf("unsettled non-window fallback VerifyIncremental() = %v, want pending work", err)
		}
		hcNW.win.pipeline.tree.beforePaintNode = nil
		hcNW.Frame()
		if err := hcNW.VerifyIncremental(); err != nil {
			t.Fatalf("settled non-window fallback VerifyIncremental() = %v", err)
		}
	})

	t.Run("peek_forbidden_in_build_and_computed", func(t *testing.T) {
		t.Parallel()
		s := NewState(1)
		l := NewList(1, 2)
		app := NewApp()
		_ = s.Get(&Cx{app: app})
		_ = l.Len(&Cx{app: app})

		app.withPhase(phaseBuild, func() {
			if pv := expectErrorBoundaryPanic(t, func() { _ = s.Peek() }); !isUncatchablePanic(pv) {
				t.Fatalf("State.Peek in phaseBuild got %T (%v)", pv, pv)
			}
			if pv := expectErrorBoundaryPanic(t, func() { _ = l.PeekLen() }); !isUncatchablePanic(pv) {
				t.Fatalf("List.PeekLen in phaseBuild got %T (%v)", pv, pv)
			}
		})
		app.withPhase(phaseComputed, func() {
			if pv := expectErrorBoundaryPanic(t, func() { _ = s.Peek() }); !isUncatchablePanic(pv) {
				t.Fatalf("State.Peek in phaseComputed got %T (%v)", pv, pv)
			}
			if pv := expectErrorBoundaryPanic(t, func() { _ = l.PeekLen() }); !isUncatchablePanic(pv) {
				t.Fatalf("List.PeekLen in phaseComputed got %T (%v)", pv, pv)
			}
		})
	})
}

func TestIncrementalOracleMountWithAndIdentity(t *testing.T) {
	t.Parallel()

	// MountWith init calls props.Peek() and props.Get(nil); after init, ownerApp is bound for PaintBindings/verify.
	bgProp := NewState(RGB(0x114488))
	var initPeek, initGetNil int
	hcInit := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			c := bgProp.Get(cx)
			return MountWith(c, func(_ *InitContext, props ReadSource[Color]) *oracleCompProbe {
				_ = props.Peek()
				_ = props.Get(nil)
				initPeek++
				initGetNil++
				return &oracleCompProbe{
					buildFn: func(*Cx) Element {
						return Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
							Background: props,
						})
					},
				}
			})
		}),
	})
	defer hcInit.Close()
	if initPeek != 1 || initGetNil != 1 {
		t.Fatalf("expected 1 init, got peek=%d getNil=%d", initPeek, initGetNil)
	}
	bgProp.Set(RGB(0x884411))
	hcInit.Frame()
	if err := hcInit.VerifyIncremental(); err != nil {
		t.Fatalf("MountWith PaintBindings VerifyIncremental() = %v", err)
	}

	// Callback props, pointer props, pointer-with-callback props, inline Computed PaintBindings, and ReadTracker.
	tick := NewState(0)
	noop := func() {}
	hcProps := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			v := tick.Get(cx)
			card := oracleCardProps{title: "fixed", onTap: func() { _ = v }}
			cfgPtr := &oracleConfigPtr{N: 1}
			cfgFn := &oracleConfigPtr{N: 1, OnTap: noop}
			return Column(
				MountWith(card, func(_ *InitContext, props ReadSource[oracleCardProps]) *oracleCompProbe {
					tr := NewReadTracker()
					return &oracleCompProbe{
						buildFn: func(bcx *Cx) Element {
							var title string
							tr.Replace(bcx, func(rc ReadContext) {
								title = props.Get(rc).title
							})
							_ = tr.Version(bcx)
							return Text(title)
						},
					}
				}),
				MountWith(cfgPtr, func(_ *InitContext, props ReadSource[*oracleConfigPtr]) *oracleCompProbe {
					tr := NewReadTracker()
					return &oracleCompProbe{
						buildFn: func(bcx *Cx) Element {
							var n int
							tr.Replace(bcx, func(rc ReadContext) {
								n = props.Get(rc).N
							})
							_ = tr.Version(bcx)
							return Text(fmt.Sprintf("ptr-%d", n))
						},
					}
				}),
				MountWith(cfgFn, func(_ *InitContext, props ReadSource[*oracleConfigPtr]) *oracleCompProbe {
					tr := NewReadTracker()
					return &oracleCompProbe{
						buildFn: func(bcx *Cx) Element {
							var n int
							tr.Replace(bcx, func(rc ReadContext) {
								n = props.Get(rc).N
							})
							_ = tr.Version(bcx)
							return Text(fmt.Sprintf("ptrfn-%d", n))
						},
					}
				}),
				Div().Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{
					Background: NewComputed(func(rc ReadContext) Color {
						if tick.Get(rc)%2 == 0 {
							return RGB(0x223344)
						}
						return RGB(0x443322)
					}),
				}),
				Mount(func(*InitContext) oracleValueComp {
					return oracleValueComp{id: 7, fn: noop}
				}),
			)
		}),
	})
	defer hcProps.Close()
	tick.Set(1)
	hcProps.Frame()
	hcProps.Frame()
	if err := hcProps.VerifyIncremental(); err != nil {
		t.Fatalf("ADR-129 props/value-comp VerifyIncremental() = %v", err)
	}

	// Self-referential types with and without func fields must not stack overflow.
	noFnA := &oracleSelfNoFunc{Val: 1}
	noFnA.Next = noFnA
	withFnA := &oracleSelfWithFunc{Val: 1, Fn: noop}
	withFnA.Next = withFnA
	if typeMayContainFunc(reflect.TypeFor[*oracleSelfNoFunc](), nil) {
		t.Fatal("oracleSelfNoFunc must report false")
	}
	if !typeMayContainFunc(reflect.TypeFor[*oracleSelfWithFunc](), nil) {
		t.Fatal("oracleSelfWithFunc must report true")
	}
	if valueContainsNonNilFunc(reflect.ValueOf(noFnA), nil) {
		t.Fatal("noFnA must not contain non-nil func")
	}
	if !valueContainsNonNilFunc(reflect.ValueOf(withFnA), nil) {
		t.Fatal("withFnA must contain non-nil func")
	}

	// propsSlot.Get/Peek override lookup, nil-Cx fallback, clearing checks, and revert delete.
	ps := newPropsSlot(10)
	app := NewApp()
	ps.src.ownerApp = app
	vrc := &verifyReadContext{app: app}
	vrc.checks = map[depNode]any{&sourceCore{}: 1}
	applyPropsOverride(ps, 20, false, vrc)
	if len(vrc.checks) != 0 {
		t.Fatal("expected vrc.checks cleared when override changed")
	}
	app.withVerifyReadOnly(vrc, func() {
		if got := ps.Get(nil); got != 20 {
			t.Fatalf("ps.Get(nil) = %d, want 20", got)
		}
		if got := ps.Get(&Cx{app: nil}); got != 20 {
			t.Fatalf("ps.Get(&Cx{app:nil}) = %d, want 20", got)
		}
		if got := ps.Peek(); got != 20 {
			t.Fatalf("ps.Peek() = %d, want 20", got)
		}
		if got := ps.depPeekVersionReadOnly(vrc); got != ps.src.version+1 {
			t.Fatalf("depPeekVersionReadOnly = %d, want %d", got, ps.src.version+1)
		}
		// Override back to original value removes entry from propsOverrides.
		applyPropsOverride(ps, 10, false, vrc)
		if _, ok := vrc.propsOverrides[ps]; ok {
			t.Fatal("expected reverted override deleted from propsOverrides")
		}
	})
	// Check withVerifyReadOnly preserves existing outer verifyCtx when vrc==nil and rejects writable Computed.
	app.withVerifyReadOnly(vrc, func() {
		app.withVerifyReadOnly(nil, func() {
			if app.verifyCtx != vrc {
				t.Fatal("withVerifyReadOnly(nil) replaced outer verifyCtx")
			}
		})
	})
	app.computedDepth = 1
	if pv := expectErrorBoundaryPanic(t, func() { app.withVerifyReadOnly(nil, func() {}) }); !isUncatchablePanic(pv) {
		t.Fatalf("withVerifyReadOnly inside writable Computed got %T (%v)", pv, pv)
	}
	app.computedDepth = 0

	// ResetKey(new(int)) produces zero false positives while value change triggers reset.
	resetVal := 1
	ebTick := NewState(0)
	ebFail := true
	hcRK := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			_ = ebTick.Get(cx)
			return ErrorBoundary(
				func(*Cx) Element {
					if ebFail {
						return Fail(errors.New("rk-ptr"))
					}
					return Text("rk-ok").ID("rk-ok")
				},
				func(error, func()) Element { return Text("rk-fb").ID("rk-fb") },
			).ResetKey(new(resetVal))
		}),
	})
	defer hcRK.Close()
	ebTick.Set(1)
	hcRK.Frame()
	if _, err := hcRK.Inspect("rk-fb"); err != nil {
		t.Fatalf("expected boundary to stay failed for equal *int ResetKey: %v", err)
	}
	ebFail = false
	resetVal = 2
	ebTick.Set(2)
	hcRK.Frame()
	if _, err := hcRK.Inspect("rk-ok"); err != nil {
		t.Fatalf("expected boundary to recover for changed *int ResetKey: %v", err)
	}
}

func TestIncrementalOracleGlobalKeyAndBoundary(t *testing.T) {
	t.Parallel()

	// 1. GlobalKey carrying unkeyed subtree (Component + Hover + prevBounds + failed ErrorBoundary) migrates with 1 init.
	gk := NewGlobalKey()
	moved := NewState(false)
	inits := 0
	hcMig := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			sub := Div(
				Mount(func(*InitContext) *oracleCompProbe {
					inits++
					return &oracleCompProbe{buildFn: func(*Cx) Element { return Text("kid") }}
				}),
				ErrorBoundary(
					func(*Cx) Element { return Fail(errors.New("inner-err")) },
					func(error, func()) Element { return Text("inner-fb") },
				),
			).GlobalKey(gk).Style(NewStyle().Width(50).Height(30).Hover(NewStyle().Background(RGB(0x553311)).Build()).Build()).ID("mig")
			if !moved.Get(cx) {
				return Div(sub)
			}
			return Column(Text("hdr"), sub)
		}),
	})
	defer hcMig.Close()
	migNode := findNodeByID(hcMig.win.pipeline.tree.rootNode(), "mig")
	migNode.flags |= flagHasHover
	hcMig.win.pipeline.tree.markDirty(migNode, dirtyStyle)
	hcMig.Frame()
	moved.Set(true)
	hcMig.Frame()
	if inits != 1 {
		t.Fatalf("GlobalKey migration re-initialized child: inits=%d, want 1", inits)
	}
	if err := hcMig.VerifyIncremental(); err != nil {
		t.Fatalf("GlobalKey migration VerifyIncremental() = %v", err)
	}

	// 2. symmetric_migration: surviving GK rescued by fallback / right sibling after Fail.
	symGK := NewGlobalKey()
	symFail := NewState(false)
	symInits := 0
	hcSym := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			f := symFail.Get(cx)
			return ErrorBoundary(
				func(*Cx) Element {
					if f {
						return Fail(errors.New("sym-boom"))
					}
					return Div(
						Mount(func(*InitContext) *oracleCompProbe {
							symInits++
							return &oracleCompProbe{buildFn: func(*Cx) Element { return Text("sym") }}
						}).GlobalKey(symGK),
					)
				},
				func(error, func()) Element {
					return Mount(func(*InitContext) *oracleCompProbe {
						symInits++
						return &oracleCompProbe{buildFn: func(*Cx) Element { return Text("sym-rescued") }}
					}).GlobalKey(symGK)
				},
			)
		}),
	})
	defer hcSym.Close()
	symFail.Set(true)
	hcSym.Frame()
	if symInits != 1 {
		t.Fatalf("symmetric_migration re-initialized GK: inits=%d want 1", symInits)
	}

	// 3. New GK created inside build then Fail then reused in fallback hits tombstone errDuplicateGlobalKey.
	dupGK := NewGlobalKey()
	dupFail := NewState(false)
	var outerErr error
	hcDupGK := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return ErrorBoundary(
					func(bcx *Cx) Element {
						if !dupFail.Get(bcx) {
							return Text("ok")
						}
						return Column(
							Div().GlobalKey(dupGK),
							Fail(errors.New("after-gk")),
						)
					},
					func(error, func()) Element {
						return Div().GlobalKey(dupGK)
					},
				)
			},
			func(err error, _ func()) Element {
				outerErr = err
				return Text("outer-caught")
			},
		),
	})
	defer hcDupGK.Close()
	dupFail.Set(true)
	hcDupGK.Frame()
	if !errors.Is(outerErr, errDuplicateGlobalKey) {
		t.Fatalf("expected errDuplicateGlobalKey tombstone, got %v", outerErr)
	}

	// 4. Adding/removing ResetKey(nil), retry() reusing fallback component, and non-EB parent replacement.
	hasRK := NewState(false)
	failBody := true
	var retryFn func()
	hcRKNil := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			eb := ErrorBoundary(
				func(*Cx) Element {
					if failBody {
						return Fail(errors.New("rk-nil"))
					}
					return Text("recovered").ID("rec-nil")
				},
				func(_ error, retry func()) Element {
					return Func(func(bcx *Cx) Element {
						if !IsVerifyReadOnly(bcx) {
							retryFn = retry
						}
						return Mount(func(*InitContext) *oracleCompProbe {
							return &oracleCompProbe{buildFn: func(*Cx) Element { return Text("fb-comp") }}
						})
					})
				},
			)
			if hasRK.Get(cx) {
				eb = eb.ResetKey(nil)
			}
			return eb
		}),
	})
	defer hcRKNil.Close()
	failBody = false
	hasRK.Set(true)
	hcRKNil.Frame()
	if _, err := hcRKNil.Inspect("rec-nil"); err != nil {
		t.Fatalf("adding ResetKey(nil) did not reset boundary: %v", err)
	}
	failBody = true
	hasRK.Set(false)
	hcRKNil.Frame()
	failBody = false
	hcRKNil.Run(func(any) { retryFn() })
	if _, err := hcRKNil.Inspect("rec-nil"); err != nil {
		t.Fatalf("retry() did not recover boundary: %v", err)
	}

	// 5. Mount(init) panic recorded on tape with 0 duplicate init() calls; lifecyclePhaseError is not recorded.
	initBoomCount := 0
	hcInitPanic := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(*Cx) Element {
				return Div(Mount(func(*InitContext) *oracleCompProbe {
					initBoomCount++
					panic("init-boom")
				}))
			},
			func(err error, _ func()) Element {
				return Text(err.Error()).ID("init-fb")
			},
		),
	})
	defer hcInitPanic.Close()
	if initBoomCount != 1 {
		t.Fatalf("Mount init panic called init %d times, want 1", initBoomCount)
	}
	lpeTape := newVerifyBuildTape()
	lpeTree := newTreeStore(NewApp())
	lpeSt := newPhase1State(lpeTree)
	lpeSt.oracle = &frameOracleRun{tape: lpeTape}
	pvLPE := expectErrorBoundaryPanic(t, func() {
		_ = lpeTree.createSlotRecordingOracle(lpeSt, Mount(func(*InitContext) *oracleCompProbe {
			panic(lifecyclePhaseError{op: "test", phase: "Build"})
		}), GlobalKey{}, "p", reflect.TypeFor[*oracleCompProbe](), nil)
	})
	if !isUncatchablePanic(pvLPE) || lpeTape.unconsumedSummary() != "" {
		t.Fatalf("lifecyclePhaseError init panic: pv=%v summary=%q", pvLPE, lpeTape.unconsumedSummary())
	}

	// Non-ErrorBoundary parent component replacement and ErrorBoundary nested Div(Mount(Child)) failure.
	swapComp := NewState(false)
	hcSwap := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			if !swapComp.Get(cx) {
				return Mount(func(*InitContext) *oracleCompProbe {
					return &oracleCompProbe{buildFn: func(*Cx) Element {
						return Div(Text("A")).Style(NewStyle().Width(30).Height(20).Build()).ID("sw-a")
					}}
				})
			}
			return Mount(func(*InitContext) oracleValueComp {
				return oracleValueComp{id: 99}
			})
		}),
	})
	defer hcSwap.Close()
	swA := findNodeByID(hcSwap.win.pipeline.tree.rootNode(), "sw-a")
	swA.flags |= flagHasHover
	swA.prevBounds = Rect{X: 5, Y: 5, Width: 30, Height: 20}
	swapComp.Set(true)
	hcSwap.Frame()
	if err := hcSwap.VerifyIncremental(); err != nil {
		t.Fatalf("component swap VerifyIncremental() = %v", err)
	}

	deepFail := NewState(false)
	hcDeepEB := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: ErrorBoundary(
			func(cx *Cx) Element {
				f := deepFail.Get(cx)
				return Div(Mount(func(*InitContext) *oracleCompProbe {
					return &oracleCompProbe{buildFn: func(*Cx) Element {
						if f {
							return Fail(errors.New("deep-child-boom"))
						}
						return Div(Text("alive")).Style(NewStyle().Width(20).Height(20).Build()).ID("eb-kid")
					}}
				}))
			},
			func(error, func()) Element { return Text("deep-fb").ID("deep-fb") },
		),
	})
	defer hcDeepEB.Close()
	ebKid := findNodeByID(hcDeepEB.win.pipeline.tree.rootNode(), "eb-kid")
	ebKid.flags |= flagHasHover
	ebKid.prevBounds = Rect{X: 2, Y: 2, Width: 20, Height: 20}
	deepFail.Set(true)
	hcDeepEB.Frame()
	if err := hcDeepEB.VerifyIncremental(); err != nil {
		t.Fatalf("deep EB failure VerifyIncremental() = %v", err)
	}

	// 6. oracleMismatchError penetrates ErrorBoundary (direct and wrapped).
	if !isUncatchablePanic(oracleMismatchError{msg: "direct"}) {
		t.Fatal("oracleMismatchError must be uncatchable")
	}
	if !isUncatchablePanic(fmt.Errorf("wrapped: %w", oracleMismatchError{msg: "inner"})) {
		t.Fatal("wrapped oracleMismatchError must be uncatchable")
	}
	pv := expectErrorBoundaryPanic(t, func() {
		h := newOracleHeadless(t, corebridge.HeadlessConfig{
			Root: ErrorBoundary(
				func(*Cx) Element { panic(oracleMismatchError{msg: "escape"}) },
				func(error, func()) Element { return Text("must-not-catch") },
			),
		})
		h.Close()
	})
	if !isUncatchablePanic(pv) {
		t.Fatalf("ErrorBoundary swallowed oracleMismatchError: %T (%v)", pv, pv)
	}
}

func TestIncrementalOracleUncomparableAndCycles(t *testing.T) {
	t.Parallel()

	// 1. MountWith[[]int, C] + ReadTracker across initial, update, idle, and skipped sibling frames.
	sliceState := NewCustomState([]int{1, 2}, slices.Equal)
	sibState := NewState(0)
	hcSlice := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Column(
			Func(func(cx *Cx) Element {
				s := slices.Clone(sliceState.Get(cx))
				return MountWith(s, func(_ *InitContext, props ReadSource[[]int]) *oracleCompProbe {
					tr := NewReadTracker()
					return &oracleCompProbe{
						buildFn: func(bcx *Cx) Element {
							var n int
							tr.Replace(bcx, func(rc ReadContext) {
								n = len(props.Get(rc))
							})
							_ = tr.Version(bcx)
							return Text(fmt.Sprintf("len=%d", n))
						},
					}
				})
			}),
			Func(func(cx *Cx) Element { return Text(fmt.Sprintf("sib=%d", sibState.Get(cx))) }),
		),
	})
	defer hcSlice.Close()
	sliceState.Set([]int{1, 2, 3})
	hcSlice.Frame()
	hcSlice.Frame()
	sibState.Set(1)
	hcSlice.Frame()
	if err := hcSlice.VerifyIncremental(); err != nil {
		t.Fatalf("uncomparable slice props VerifyIncremental() = %v", err)
	}

	// 2. Failed ErrorBoundary with uncomparable ResetKey (both normal path and GlobalKey path forcedResets).
	rkTick := NewState(0)
	rkVals := []int{1}
	ebGK := NewGlobalKey()
	hcEB := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			_ = rkTick.Get(cx)
			keyA := struct{ s []int }{s: slices.Clone(rkVals)}
			keyB := struct{ s []int }{s: slices.Clone(rkVals)}
			return Column(
				ErrorBoundary(
					func(*Cx) Element { return Fail(errors.New("uncomp-path")) },
					func(error, func()) Element { return Text("fb-path") },
				).ResetKey(keyA),
				ErrorBoundary(
					func(*Cx) Element { return Fail(errors.New("uncomp-gk")) },
					func(error, func()) Element { return Text("fb-gk") },
				).GlobalKey(ebGK).ResetKey(keyB),
			)
		}),
	})
	defer hcEB.Close()
	rkTick.Set(1)
	hcEB.Frame()
	if err := hcEB.VerifyIncremental(); err != nil {
		t.Fatalf("forcedResets VerifyIncremental() = %v", err)
	}

	// 3. oracleValuesEqual cycles, nil vs empty slice/map, funcs, chans, unsafe pointers, NaNs, blank fields.
	var nilSlice []int
	emptySlice := []int{}
	if oracleValuesEqual(nilSlice, emptySlice) {
		t.Fatal("nil slice must not equal empty slice")
	}
	if !oracleValuesEqual(emptySlice, []int{}) {
		t.Fatal("empty slices must be equal")
	}
	var nilMap map[string]int
	emptyMap := map[string]int{}
	if oracleValuesEqual(nilMap, emptyMap) {
		t.Fatal("nil map must not equal empty map")
	}
	if !oracleValuesEqual(emptyMap, map[string]int{}) {
		t.Fatal("empty maps must be equal")
	}
	if oracleValuesEqual(map[string][]int{"a": {1}}, map[string][]int{"a": {2}}) {
		t.Fatal("map value mismatch must be unequal")
	}
	if !oracleValuesEqual(map[string][]int{"a": {1}}, map[string][]int{"a": {1}}) {
		t.Fatal("equal maps with slice values must be equal")
	}
	if oracleValuesEqual([]int{1}, []int{2}) {
		t.Fatal("different slice contents must be unequal")
	}
	u1 := &oracleUncompStruct{vals: []int{1}}
	u1.sub = u1
	u2 := &oracleUncompStruct{vals: []int{1}}
	u2.sub = u2
	if !oracleValuesEqual(u1, u2) {
		t.Fatal("cyclic equal structs must compare equal without stack overflow")
	}
	var ch1, ch2 = make(chan int), make(chan int)
	if oracleValuesEqual(ch1, ch2) || !oracleValuesEqual(ch1, ch1) {
		t.Fatal("chan equality mismatch")
	}
	var x, y int
	if oracleValuesEqual(unsafe.Pointer(&x), unsafe.Pointer(&y)) {
		t.Fatal("distinct unsafe pointers must be unequal")
	}
	if !oracleValuesEqual(math.NaN(), math.NaN()) || !oracleValuesEqual(complex(math.NaN(), 1), complex(math.NaN(), 1)) {
		t.Fatal("NaN equality mismatch")
	}
	if oracleValuesEqual(func() {}, (func())(nil)) || !oracleValuesEqual(func() {}, func() {}) {
		t.Fatal("func nilness equality mismatch")
	}
	if !oracleValuesEqual([1][]int{{1}}, [1][]int{{1}}) || oracleValuesEqual([1][]int{{1}}, [1][]int{{2}}) {
		t.Fatal("array equality mismatch")
	}
	type ifaceBox struct {
		x any
	}
	if !oracleValuesEqual(ifaceBox{x: []int{1}}, ifaceBox{x: []int{1}}) {
		t.Fatal("interface box equal failed")
	}
	if oracleValuesEqual(ifaceBox{x: []int{1}}, ifaceBox{x: []int{2}}) {
		t.Fatal("interface box unequal failed")
	}
	if oracleValuesEqual(ifaceBox{x: nil}, ifaceBox{x: 1}) {
		t.Fatal("interface nil vs non-nil failed")
	}
	if !typeMayContainFunc(reflect.TypeFor[map[string]func()](), nil) {
		t.Fatal("map[string]func() must report may contain func")
	}
	noop := func() {}
	if !valueContainsNonNilFunc(reflect.ValueOf(struct {
		m map[string]any
		s []func()
	}{
		m: map[string]any{"k": noop},
	}), nil) {
		t.Fatal("map/interface containing func must return true")
	}
	if !valueContainsNonNilFunc(reflect.ValueOf([]func(){noop}), nil) {
		t.Fatal("slice containing func must return true")
	}
	if valueContainsNonNilFunc(reflect.ValueOf([]func(){nil}), nil) {
		t.Fatal("slice containing nil func must return false")
	}
	if valueContainsNonNilFunc(reflect.ValueOf(map[string]func(){"k": nil}), nil) {
		t.Fatal("map containing nil func must return false")
	}
	// Check pointer cycle in oraclePointerEqual with distinct addresses and equal content.
	cycA := &oracleSelfNoFunc{Val: 3}
	cycA.Next = cycA
	cycB := &oracleSelfNoFunc{Val: 3}
	cycB.Next = cycB
	if !oracleValuesEqual(cycA, cycB) {
		t.Fatal("distinct cyclic pointers with equal content must compare equal")
	}
	// Exercise propsSlot depNode forwarding methods.
	fwdPS := newPropsSlot(1)
	var fwdDep depNode = fwdPS
	if fwdDep.depOwner() != nil || fwdDep.depIsStale() || fwdDep.depHasDrift(nil, false) {
		t.Fatal("unexpected fresh propsSlot depNode state")
	}
	fwdApp := NewApp()
	fwdDep.depBind(fwdApp, "test")
	var foundApp *App
	var seenDep map[depNode]struct{}
	fwdDep.depCollectApp(&foundApp, "test", &seenDep)
	if foundApp != fwdApp {
		t.Fatalf("propsSlot depCollectApp = %v, want %v", foundApp, fwdApp)
	}
	fwdDep.depValidateOwner(fwdApp, "test", seenDep)
	fwdDep.depAssignOwner(fwdApp, seenDep)
	fwdDep.depPull(nil, "", fwdApp, nil)
	_ = fwdDep.depVersion()

	// 4. Interface MountWith[any, C](nil, ...) + Computed/Selector/PaintBindings and custom env key.
	envKey := NewCustomEnvironmentKey[[]string](nil, slices.Equal)
	ifaceState := NewCustomState[any](nil, valuesEqual)
	hcIface := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			v := ifaceState.Get(cx)
			return WithEnvironment(envKey, []string{"x", "y"},
				MountWith(v, func(_ *InitContext, props ReadSource[any]) *oracleCompProbe {
					c := NewCustomComputed(valuesEqual, func(rc ReadContext) any { return props.Get(rc) })
					return &oracleCompProbe{
						buildFn: func(bcx *Cx) Element {
							env := ReadEnvironment(bcx, envKey)
							return Text(fmt.Sprintf("%v-%d", c.Get(bcx), len(env)))
						},
					}
				}),
			)
		}),
	})
	defer hcIface.Close()
	ifaceState.Set(42)
	hcIface.Frame()
	ifaceState.Set(nil)
	hcIface.Frame()
	if err := hcIface.VerifyIncremental(); err != nil {
		t.Fatalf("interface nil props VerifyIncremental() = %v", err)
	}
}

func TestIncrementalOracleCanonicalPaths(t *testing.T) {
	t.Parallel()

	// Keyed reorder, empty key, delimiter keys, duplicate keys, and mixed compTypes.
	phase := NewState(0)
	list := NewList("a", "b")
	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			p := phase.Get(cx)
			kA := Mount(func(*InitContext) *oracleCompProbe {
				return &oracleCompProbe{buildFn: func(*Cx) Element { return Text("A") }}
			}).Key("dup")
			kB := Mount(func(*InitContext) oracleValueComp { return oracleValueComp{id: 2} }).Key("dup")
			var children []Element
			switch p {
			case 0:
				children = []Element{
					Keyed("", Text("empty")),
					Keyed("a:f1", Text("colon")),
					Keyed("a#occ2", Text("occ")),
					Keyed("x", Text("x0")),
					Keyed("x", Text("x1")),
					kA,
					kB,
				}
			case 1:
				children = []Element{
					Keyed("a#occ2", Text("occ")),
					Keyed("a:f1", Text("colon")),
					Keyed("", Text("empty")),
					Keyed("x", Text("x0")),
					Keyed("x", Text("x1")),
					kB,
					kA,
				}
			default:
				children = []Element{
					Keyed("a:f1", Text("colon")),
					Keyed("dup", Text("new-front")),
					kB,
				}
			}
			children = append(children, EachList(list, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
				return Text(s)
			}))
			return Column(children...)
		}),
	})
	defer hc.Close()
	phase.Set(1)
	list.Splice(0, 0, "head")
	hc.Frame()
	phase.Set(2)
	list.Replace([]string{"z", "head", "a"})
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("canonical paths VerifyIncremental() = %v", err)
	}

	// Verify strict injectivity of delimiter keys and duplicate occurrence suffix placement.
	kColon := formatCanonicalSegment(kindDiv, 0, 0, "a:f1", true, 0)
	kFlow := formatCanonicalSegment(kindDiv, 0, 1, "", false, 0)
	kOccLit := formatCanonicalSegment(kindDiv, 0, 0, "a#occ2", true, 0)
	kOccDup := formatCanonicalSegment(kindDiv, 0, 0, "a", true, 2)
	if kColon == kFlow || kOccLit == kOccDup {
		t.Fatalf("canonical path collision: %q vs %q, %q vs %q", kColon, kFlow, kOccLit, kOccDup)
	}

	// Partial incremental entry anchors rootPath and canonicalPathOfNode handles deep and detached nodes.
	tree := newTreeStore(NewApp())
	pipe := newFramePipeline(tree, nil)
	pipe.verifyIncremental = true
	rootEl := Column(Keyed("dup", Text("one")), Keyed("dup", Text("two")))
	pipe.runSyncFrame(rootEl, 200, 100, 1)
	if pipe.lastVerifyErr != nil {
		t.Fatalf("runSyncFrame verify err: %v", pipe.lastVerifyErr)
	}
	second := tree.rootNode().children[1]
	if got := canonicalPathOfNode(second); got != "div@0/text@k#occ1=dup" {
		t.Fatalf("canonicalPathOfNode(second) = %q, want div@0/text@k#occ1=dup", got)
	}
	detached := &RenderNode{kind: kindDiv, parentPtr: tree.rootNode()}
	if got := canonicalPathOfNode(detached); got == "" {
		t.Fatal("canonicalPathOfNode(detached) returned empty")
	}

	// Prepending a duplicate-keyed sibling while a trailing reused component builds a deep new child.
	prepend := NewState(false)
	deepOpen := NewState(false)
	deepInits := 0
	hcPrepend := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			trailing := Mount(func(*InitContext) *oracleCompProbe {
				return &oracleCompProbe{
					buildFn: func(bcx *Cx) Element {
						if !deepOpen.Get(bcx) {
							return Div(Text("closed"))
						}
						return Div(Mount(func(*InitContext) *oracleCompProbe {
							deepInits++
							return &oracleCompProbe{buildFn: func(*Cx) Element { return Text("deep-new") }}
						}))
					},
				}
			}).Key("dup")
			if !prepend.Get(cx) {
				return Column(trailing)
			}
			return Column(
				Mount(func(*InitContext) oracleValueComp { return oracleValueComp{id: 1} }).Key("dup"),
				trailing,
			)
		}),
	})
	defer hcPrepend.Close()
	prepend.Set(true)
	deepOpen.Set(true)
	hcPrepend.Frame()
	if deepInits != 1 {
		t.Fatalf("deep child init count = %d, want 1", deepInits)
	}
	if err := hcPrepend.VerifyIncremental(); err != nil {
		t.Fatalf("prepend dup + deep new VerifyIncremental() = %v", err)
	}

	// Partial incremental entry on keyed root anchors rootPath properly.
	keyedLeaf := NewState("v0")
	hcKeyedRoot := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Keyed("root-k", Column(
			Mount(func(*InitContext) *oracleCompProbe {
				return &oracleCompProbe{buildFn: func(cx *Cx) Element {
					return Text(keyedLeaf.Get(cx))
				}}
			}),
		)),
	})
	defer hcKeyedRoot.Close()
	keyedLeaf.Set("v1")
	hcKeyedRoot.Frame()
	if err := hcKeyedRoot.VerifyIncremental(); err != nil {
		t.Fatalf("keyed root partial update VerifyIncremental() = %v", err)
	}
}

func TestIncrementalOracleRefsTextEmptyAndErrors(t *testing.T) {
	t.Parallel()

	// Duplicate *Ref binding in same frame, static anonymous Div with flags/prevBounds, and hidden Text.
	ref := NewRef()
	hide := NewState(false)
	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Func(func(cx *Cx) Element {
			h := hide.Get(cx)
			s := NewStyle().Width(40).Height(20)
			if h {
				s = s.Hidden(true)
			}
			return Column(
				Div().Ref(ref).Style(NewStyle().Width(10).Height(10).Build()),
				Div().Ref(ref).Style(NewStyle().Width(10).Height(10).Build()),
				Div(),
				Text("secret-hidden").Style(s.Build()).ID("ht"),
			)
		}),
	})
	defer hc.Close()
	anon := hc.win.pipeline.tree.rootNode().children[0].children[2]
	anon.flags |= flagHasHover | flagOwnDisabled
	anon.prevBounds = Rect{X: 1, Y: 2, Width: 3, Height: 4}
	hc.win.pipeline.tree.markDirty(anon, dirtyStyle)
	hc.Frame()
	hide.Set(true)
	hc.Frame()
	if err := hc.VerifyIncremental(); err != nil {
		t.Fatalf("refs/hidden/anon VerifyIncremental() = %v", err)
	}

	// Empty root clears nodeErrors.
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	pipe.verifyIncremental = true
	tree.nodeErrors = []error{errors.New("layout: node 1: old")}
	pipe.runSyncFrame(nil, 200, 100, 1)
	if len(tree.nodeErrors) != 0 || pipe.lastVerifyErr != nil {
		t.Fatalf("empty root nodeErrors=%v lastVerifyErr=%v", tree.nodeErrors, pipe.lastVerifyErr)
	}

	// normalizeLayoutNodeError translates mismatched layout.NodeIDs to CanonicalPaths.
	mPaths := map[layout.NodeID]string{5: "div@0/text@0"}
	rPaths := map[layout.NodeID]string{2: "div@0/text@0"}
	if err := compareNodeErrors(
		[]error{errors.New("layout: node 5: bad")},
		[]error{errors.New("layout: node 2: bad")},
		mPaths,
		rPaths,
	); err != nil {
		t.Fatalf("normalized layout error mismatch: %v", err)
	}
	if err := compareNodeErrors(
		[]error{errors.New("layout: node 5: bad")},
		[]error{errors.New("layout: node 2: other")},
		mPaths,
		rPaths,
	); err == nil {
		t.Fatal("expected mismatch for distinct layout errors")
	}

	// Retaining layout nodeErrors across a paint-only frame that skips Phase 3a.
	bgPaint := NewState(RGB(0x112233))
	hcRet := newOracleHeadless(t, corebridge.HeadlessConfig{
		Root: Div(Text("err")).Style(NewStyle().Width(20).Height(20).Build()).Paint(PaintBindings{Background: bgPaint}),
	})
	defer hcRet.Close()
	// Force a synthetic layout error that both main (retained) and reference (recomputed) compare cleanly when normalized.
	if err := compareNodeErrors(
		[]error{errors.New("layout: node 1: test")},
		[]error{errors.New("layout: node 99: test")},
		map[layout.NodeID]string{1: "div@0"},
		map[layout.NodeID]string{99: "div@0"},
	); err != nil {
		t.Fatalf("expected matching normalized error across IDs: %v", err)
	}
	bgPaint.Set(RGB(0x334455))
	hcRet.Frame()
	if err := hcRet.VerifyIncremental(); err != nil {
		t.Fatalf("paint-only frame VerifyIncremental() = %v", err)
	}
}

func TestIncrementalOracleUnitCoverageBranches(t *testing.T) {
	t.Parallel()

	// Verify tape unconsumed summaries and consume mismatches.
	gk := NewGlobalKey()
	tape := newVerifyBuildTape()
	tape.recordComponent(GlobalKey{}, "p", oracleCompEntry{compType: reflect.TypeFor[int]()})
	if s := tape.unconsumedSummary(); !strings.Contains(s, "path") {
		t.Fatalf("unconsumed path summary = %q", s)
	}
	tapeGK := newVerifyBuildTape()
	tapeGK.recordComponent(gk, "", oracleCompEntry{compType: reflect.TypeFor[int]()})
	if s := tapeGK.unconsumedSummary(); !strings.Contains(s, "globalKey") {
		t.Fatalf("unconsumed gk summary = %q", s)
	}
	tapeFRPath := newVerifyBuildTape()
	tapeFRPath.recordForcedReset(GlobalKey{}, "p")
	if s := tapeFRPath.unconsumedSummary(); !strings.Contains(s, "forced reset") {
		t.Fatalf("unconsumed forcedReset path summary = %q", s)
	}
	if !tapeFRPath.consumeForcedReset(GlobalKey{}, "p") || tapeFRPath.consumeForcedReset(GlobalKey{}, "p") {
		t.Fatal("consumeForcedReset path accounting mismatch")
	}
	tapeFRGK := newVerifyBuildTape()
	tapeFRGK.recordForcedReset(gk, "")
	if s := tapeFRGK.unconsumedSummary(); !strings.Contains(s, "forced reset") {
		t.Fatalf("unconsumed forcedReset gk summary = %q", s)
	}
	if !tapeFRGK.consumeForcedReset(gk, "") || tapeFRGK.consumeForcedReset(gk, "") {
		t.Fatal("consumeForcedReset gk accounting mismatch")
	}
	if _, ok := consumeOracleCompEntry(tape, GlobalKey{}, "p", reflect.TypeFor[string](), nil); ok {
		t.Fatal("expected type mismatch in consumeOracleCompEntry")
	}

	// Verify compare helpers catch origin, stableSourceIdentity, text cache, scene, and idIndex drift.
	slotA := &componentSlot{}
	slotB := &componentSlot{}
	mn := &RenderNode{kind: kindComponent, cold: &nodeCold{comp: slotA}}
	rn := &RenderNode{kind: kindComponent, cold: &nodeCold{comp: slotB}}
	if err := compareNodeComponent("c", mn, rn, nil); err == nil {
		t.Fatal("expected component origin mismatch")
	}

	sa := NewState(RGB(0x111111))
	sb := NewState(RGB(0x111111))
	if sameOracleSource[Color](sa, sb) || !sameOracleSource[Color](sa, sa) {
		t.Fatal("stableSourceIdentity check failed")
	}
	ca := NewComputed(func(ReadContext) Color { return RGB(0x111111) })
	cb := NewComputed(func(ReadContext) Color { return RGB(0x111111) })
	if !sameOracleSource[Color](ca, cb) {
		t.Fatal("non-stable Computed sources must not fail identity comparison")
	}

	pa := &text.Paragraph{Width: 10, Lines: []text.Line{{Width: 10, Glyphs: []text.Glyph{{ID: 1}}}}}
	pb := &text.Paragraph{Width: 10, Lines: []text.Line{{Width: 10, Glyphs: []text.Glyph{{ID: 2}}}}}
	if paragraphsEqual(pa, pb) || !paragraphsEqual(pa, pa) {
		t.Fatal("paragraphsEqual check failed")
	}

	var s1, s2 scene.Scene
	s1.Reset(10, 10, scene.Color{A: 1})
	s2.Reset(10, 10, scene.Color{A: 1})
	s1.AddBorderQuad(scene.Quad{Bounds: scene.Rect{W: 10, H: 10}, BorderColor: scene.Color{A: 1}}, [4]float32{1, 2, 3, 4})
	s2.AddBorderQuad(scene.Quad{Bounds: scene.Rect{W: 10, H: 10}, BorderColor: scene.Color{A: 1}}, [4]float32{1, 2, 3, 5})
	if err := scenesEqual(&s1, &s2); err == nil {
		t.Fatal("expected BorderWidths scene mismatch")
	}

	s1.Reset(10, 10, scene.Color{A: 1})
	s2.Reset(20, 10, scene.Color{A: 1})
	if err := scenesEqual(&s1, &s2); err == nil {
		t.Fatal("expected header scene mismatch")
	}

	s1.Reset(10, 10, scene.Color{A: 1})
	s2.Reset(10, 10, scene.Color{A: 1})
	s1.PushClip(scene.Rect{W: 5, H: 5})
	if err := scenesEqual(&s1, &s2); err == nil {
		t.Fatal("expected non-zero clip depth mismatch")
	}
	s1.PopClip()

	if err := compareIDMap("m", map[string]NodeID{"a": 1}, map[string]NodeID{"a": 2}, map[NodeID]NodeID{1: 3}); err == nil {
		t.Fatal("expected compareIDMap mismatch")
	}
	if err := compareIDSliceMap("s", map[string][]NodeID{"a": {1}}, map[string][]NodeID{"a": {2}}, map[NodeID]NodeID{1: 3}); err == nil {
		t.Fatal("expected compareIDSliceMap mismatch")
	}

	// Cover additional compareNode* mismatch branches for thoroughness.
	if err := compareNodeHot("h", &RenderNode{kind: kindDiv}, &RenderNode{kind: kindText}, 0, 0); err == nil {
		t.Fatal("expected kind mismatch")
	}
	if err := compareNodeHot("h", &RenderNode{opacity: 1}, &RenderNode{opacity: 0.5}, 0, 0); err == nil {
		t.Fatal("expected opacity mismatch")
	}
	if err := compareNodeHot("h", &RenderNode{sub: 1}, &RenderNode{sub: 2}, 0, 0); err == nil {
		t.Fatal("expected summary mismatch")
	}
	if err := compareNodeIdentityAndScopes("id", &RenderNode{cold: &nodeCold{explicitID: "a"}}, &RenderNode{cold: &nodeCold{explicitID: "b"}}, nil, nil, map[*Ref]NodeID{}); err == nil {
		t.Fatal("expected explicitID mismatch")
	}
	if err := compareNodeIdentityAndScopes("env", &RenderNode{cold: &nodeCold{envScopes: []nodeEnvScope{{scope: &envScope{keyID: 1, val: 1}}}}}, &RenderNode{cold: &nodeCold{envScopes: []nodeEnvScope{{scope: &envScope{keyID: 1, val: 2}}}}}, nil, nil, map[*Ref]NodeID{}); err == nil {
		t.Fatal("expected envScope value mismatch")
	}
	if err := compareNodeEachMap("e", &RenderNode{cold: &nodeCold{eachMap: map[eachSlotKey]*eachState{{slotIndex: 0}: {rows: map[string]NodeID{"a": 1}}}}}, &RenderNode{}, map[NodeID]NodeID{}); err == nil {
		t.Fatal("expected eachMap len mismatch")
	}
	if err := compareNodeStyles("st", &RenderNode{}, &RenderNode{}, LightTheme(), DarkTheme()); err == nil {
		t.Fatal("expected theme mismatch")
	}
	if err := compareNodeText("tx", &RenderNode{cold: &nodeCold{text: &textCold{content: "a"}}}, &RenderNode{cold: &nodeCold{text: &textCold{content: "b"}}}); err == nil {
		t.Fatal("expected text content mismatch")
	}
	if err := compareNodeText("tx", &RenderNode{cold: &nodeCold{text: &textCold{content: "a", lastScale: 1}}}, &RenderNode{cold: &nodeCold{text: &textCold{content: "a", lastScale: 2}}}); err == nil {
		t.Fatal("expected text cache mismatch")
	}
	if err := compareNodeBoundary("eb", &RenderNode{kind: kindErrorBoundary, cold: &nodeCold{boundary: &errorBoundaryCold{failed: true, err: errors.New("a")}}}, &RenderNode{kind: kindErrorBoundary, cold: &nodeCold{boundary: &errorBoundaryCold{failed: true, err: errors.New("b")}}}); err == nil {
		t.Fatal("expected boundary err mismatch")
	}
	if !styleSpecEqual(nil, nil) || styleSpecEqual(&styleSpec{}, nil) {
		t.Fatal("styleSpecEqual nil handling failed")
	}
	if styleChainValueEqual(styleChain{s0: &styleSpec{}}, styleChain{}) {
		t.Fatal("styleChainValueEqual mismatch failed")
	}
	if err := compareRenderBridges(&renderBridge{hasPresented: true}, &renderBridge{hasPresented: false}); err == nil {
		t.Fatal("expected hasPresented mismatch")
	}
	if err := compareNodeErrors([]error{errors.New("a")}, nil, nil, nil); err == nil {
		t.Fatal("expected nodeErrors len mismatch")
	}
	mt := newTreeStore(NewApp())
	rt := newTreeStore(NewApp())
	mt.ids.dirty = true
	if err := compareTreesAndScenes(newFramePipeline(mt, nil), newFramePipeline(rt, nil), nil); err == nil {
		t.Fatal("expected dirty main idIndex mismatch")
	}
	mt.ids.dirty = false
	rt.ids.dirty = true
	if err := compareTreesAndScenes(newFramePipeline(mt, nil), newFramePipeline(rt, nil), nil); err == nil {
		t.Fatal("expected dirty ref idIndex mismatch")
	}
	mt.ids.duplicateErrors = []error{errors.New("dup1")}
	rt.ids.duplicateErrors = []error{errors.New("dup2")}
	rt.ids.dirty = false
	if err := compareIDIndex(mt, rt, oracleTreeView{}, oracleTreeView{}, nil); err == nil {
		t.Fatal("expected duplicateErrors mismatch")
	}
}

func TestIncrementalRandomChanges(t *testing.T) {
	t.Parallel()

	steps := 500
	if raw := os.Getenv("AMBI_INCREMENTAL_STEPS"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			t.Fatalf("invalid AMBI_INCREMENTAL_STEPS=%q", raw)
		}
		steps = parsed
	}

	rng := rand.New(rand.NewPCG(0x127a4, 0x20261223))
	envKey := NewEnvironmentKey("default")
	showWhen := NewState(true)
	branch := NewState(true)
	useDark := NewState(false)
	envVal := NewState("e0")
	moveGK := NewState(0)
	priv := NewState(false)
	ebFail := NewState(false)
	ebReset := NewState(0)
	propVal := NewState(1)
	paintCol := NewState(RGB(0x2266aa))
	items := NewList("k0", "k1", "k2")
	gk := NewGlobalKey()
	var savedRetry func()

	hoverStyle := NewStyle().Width(48).Height(20).
		Background(ColorSurface).
		Hover(NewStyle().Background(RGB(0x884400)).Build()).
		Focus(NewStyle().Border(1, RGB(0x00aaff)).Build()).
		Active(NewStyle().Opacity(0.8).Build()).
		Disabled(NewStyle().Opacity(0.4).Build()).
		Build()

	mkMoved := func() Element {
		return Div(
			Mount(func(*InitContext) *oracleCompProbe {
				return &oracleCompProbe{buildFn: func(cx *Cx) Element {
					return Text(ReadEnvironment(cx, envKey))
				}}
			}),
		).GlobalKey(gk).Style(hoverStyle).ID("gk-node")
	}

	root := Func(func(cx *Cx) Element {
		var th *Theme
		if useDark.Get(cx) {
			th = DarkTheme()
		} else {
			th = LightTheme()
		}
		ev := envVal.Get(cx)
		mv := moveGK.Get(cx)
		pv := propVal.Get(cx)
		failing := ebFail.Get(cx)
		rk := ebReset.Get(cx)
		nItems := min(items.Len(cx), 4)
		itemsSlice := make([]string, nItems)
		for i := range nItems {
			itemsSlice[i] = items.At(cx, i)
		}
		body := Column(
			When(showWhen.Get(cx), Text("when")),
			WhenFunc(showWhen.Get(cx), func() Element { return Text("when-func") }),
			IfElse(branch.Get(cx), Text("then"), Text("else")),
			IfElseFunc(branch.Get(cx),
				func() Element { return Text("then-fn") },
				func() Element { return Text("else-fn") },
			),
			Fragment(
				MountWith(oracleCardProps{title: fmt.Sprintf("p%d", pv), onTap: func() {}}, func(_ *InitContext, props ReadSource[oracleCardProps]) *oracleCompProbe {
					return &oracleCompProbe{
						buildFn: func(bcx *Cx) Element {
							return Text(props.Get(bcx).title)
						},
					}
				}),
				Div().Style(hoverStyle).Paint(PaintBindings{Background: paintCol}).ID("paint-box"),
			),
			Each(itemsSlice, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
				return Text("e:" + s)
			}),
			EachList(items, func(s string) string { return s }, func(_ *Cx, _ int, s string) Element {
				return Text("el:" + s)
			}),
			ErrorBoundary(
				func(*Cx) Element {
					if failing {
						return Fail(errors.New("fuzz-fail"))
					}
					return Text("eb-ok")
				},
				func(_ error, retry func()) Element {
					return Func(func(bcx *Cx) Element {
						if !IsVerifyReadOnly(bcx) {
							savedRetry = retry
						}
						return Text("eb-fb")
					})
				},
			).ResetKey(rk),
		)
		if mv == 0 {
			body = Column(body, mkMoved())
		} else {
			body = Row(mkMoved(), body)
		}
		el := WithEnvironment(envKey, ev, WithTheme(th, body))
		if priv.Get(cx) {
			el = Div(el).Private()
		}
		return el
	})

	hc := newOracleHeadless(t, corebridge.HeadlessConfig{
		Width:  360,
		Height: 240,
		Scale:  1,
		Root:   root,
	})
	defer hc.Close()

	nextID := 3
	for step := range steps {
		switch rng.IntN(14) {
		case 0:
			showWhen.Set(rng.IntN(2) == 0)
		case 1:
			branch.Set(rng.IntN(2) == 0)
		case 2:
			useDark.Set(rng.IntN(2) == 0)
		case 3:
			envVal.Set(fmt.Sprintf("e%d", rng.IntN(4)))
		case 4:
			moveGK.Set(rng.IntN(2))
		case 5:
			priv.Set(rng.IntN(2) == 0)
		case 6:
			ebFail.Set(rng.IntN(3) == 0)
		case 7:
			if savedRetry != nil && rng.IntN(2) == 0 {
				ebFail.Set(false)
				hc.Run(func(any) { savedRetry() })
				continue
			}
			ebReset.Set(rng.IntN(5))
		case 8:
			propVal.Set(rng.IntN(6))
		case 9:
			colors := []Color{RGB(0x2266aa), RGB(0xaa4422), RGB(0x228844), ColorAccent}
			paintCol.Set(colors[rng.IntN(len(colors))])
		case 10:
			n := items.PeekLen()
			switch rng.IntN(3) {
			case 0:
				key := fmt.Sprintf("k%d", nextID)
				nextID++
				pos := 0
				if n > 0 {
					pos = rng.IntN(n + 1)
				}
				items.Splice(pos, 0, key)
			case 1:
				if n > 0 {
					items.Splice(rng.IntN(n), 1)
				}
			case 2:
				if n > 0 {
					key := fmt.Sprintf("k%d", nextID)
					nextID++
					items.Set(rng.IntN(n), key)
				}
			}
			if items.PeekLen() > 8 {
				items.Replace([]string{"k0", fmt.Sprintf("k%d", nextID)})
				nextID++
			}
		case 11:
			if node := findNodeByID(hc.win.pipeline.tree.rootNode(), "paint-box"); node != nil {
				flags := []nodeFlags{flagHasHover, flagHasFocus, flagHasActive, flagOwnDisabled}
				node.flags ^= flags[rng.IntN(len(flags))]
				hc.win.pipeline.tree.markDirty(node, dirtyStyle)
			}
		case 12:
			w := float32(240 + rng.IntN(240))
			h := float32(180 + rng.IntN(200))
			sc := float32(1 + rng.IntN(2))
			hc.Resize(w, h, sc)
			if err := hc.VerifyIncremental(); err != nil {
				t.Fatalf("step %d resize VerifyIncremental mismatch: %v", step, err)
			}
			continue
		case 13:
			hc.Frame()
		}
		hc.Frame()
		if err := hc.win.pipeline.lastVerifyErr; err != nil {
			t.Fatalf("step %d frame verify mismatch: %v", step, err)
		}
		if err := hc.VerifyIncremental(); err != nil {
			t.Fatalf("step %d explicit VerifyIncremental mismatch: %v", step, err)
		}
	}
}
