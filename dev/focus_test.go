package dev_test

import (
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessFocusZeroFrameAndSettle(t *testing.T) {
	t.Parallel()

	// Nil and zero-value safety.
	var nilH *dev.Headless
	var zeroH dev.Headless
	for _, h := range []*dev.Headless{nilH, &zeroH} {
		h.Focus(1)
		h.Blur()
		h.Settle()
		if h.FocusedNode() != 0 || h.FocusVisible() {
			t.Fatal("nil/zero Headless must return zero focus state")
		}
	}

	refA := core.NewRef()
	refB := core.NewRef()
	h := dev.NewHeadless(
		core.Column(
			core.Div().Ref(refA).Focusable(true).Style(core.NewStyle().Width(60).Height(30).Build()).ID("a"),
			core.Div().Ref(refB).Focusable(true).Style(core.NewStyle().Width(60).Height(30).Build()).ID("b"),
		),
		dev.WithSize(200, 120),
	)
	defer h.Close()

	// Settled Settle() executes 0 frames.
	before := h.Counters()
	h.Settle()
	if h.Counters() != before {
		t.Fatalf("settled Settle() ran frames: before=%+v after=%+v", before, h.Counters())
	}

	// Focus is 0-frame (does not auto-run Frame); same-frame Focus(a); Focus(b) uses last-write-wins.
	h.Focus(refA.NodeID())
	h.Focus(refB.NodeID())
	if h.Counters() != before || h.FocusedNode() != 0 {
		t.Fatalf("Headless.Focus ran frame unexpectedly: counters=%+v focused=%d", h.Counters(), h.FocusedNode())
	}
	h.Frame()
	if h.FocusedNode() != refB.NodeID() || !h.FocusVisible() {
		t.Fatalf("after Frame focus=(%d,%v), want (%d,true)", h.FocusedNode(), h.FocusVisible(), refB.NodeID())
	}
	h.Settle()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental = %v", err)
	}

	// Blur is also 0-frame.
	cBeforeBlur := h.Counters()
	h.Blur()
	if h.Counters() != cBeforeBlur || h.FocusedNode() != refB.NodeID() {
		t.Fatalf("Headless.Blur ran frame unexpectedly: counters=%+v focused=%d", h.Counters(), h.FocusedNode())
	}
	h.Settle()
	if h.FocusedNode() != 0 || h.FocusVisible() {
		t.Fatalf("after Settle post-Blur focus=(%d,%v), want (0,false)", h.FocusedNode(), h.FocusVisible())
	}

	// Inactive window with pending input does not spin Settle().
	h.SetWindowActive(false)
	cInactive := h.Counters()
	h.Settle()
	if h.Counters() != cInactive {
		t.Fatalf("inactive Settle() spun: before=%+v after=%+v", cInactive, h.Counters())
	}
	h.SetWindowActive(true)
}

func TestInspectFocusableAndFocusedDoNotPenetrateHost(t *testing.T) {
	t.Parallel()

	refInner := core.NewRef()
	h := dev.NewHeadless(
		core.WithID("host", core.Func(func(*core.Cx) core.Element {
			return core.Div().Ref(refInner).Focusable(true).Style(core.NewStyle().Width(50).Height(30).Build()).ID("inner")
		})),
		dev.WithSize(200, 120),
	)
	defer h.Close()

	h.Focus(refInner.NodeID())
	h.Settle()

	inner, err := dev.Inspect(h, "inner")
	if err != nil {
		t.Fatalf("Inspect(inner) = %v", err)
	}
	if !inner.Focusable || !inner.Focused {
		t.Fatalf("inner InspectInfo = {Focusable:%v Focused:%v}, want {true true}", inner.Focusable, inner.Focused)
	}

	host, err := dev.Inspect(h, "host")
	if err != nil {
		t.Fatalf("Inspect(host) = %v", err)
	}
	if host.Focusable || host.Focused {
		t.Fatalf("transparent host must not report child focus flags: {Focusable:%v Focused:%v}", host.Focusable, host.Focused)
	}
}

func TestHeadlessSettleRejectsNonSettleableContextsAndBoundsSelfExciting(t *testing.T) {
	t.Parallel()

	assertPanicsSettle := func(name string, fn func()) {
		t.Helper()
		defer func() {
			r := recover()
			if r == nil {
				t.Fatalf("%s: expected Settle() panic", name)
			}
			if !strings.Contains(toErrString(r), "forbidden") {
				t.Fatalf("%s: unexpected panic %v", name, r)
			}
		}()
		fn()
	}

	var verifyErrInPointer error
	h := dev.NewHeadless(
		core.Div().Focusable(true).Style(core.NewStyle().Width(80).Height(40).Build()).
			OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
				return false
			}).ID("btn"),
		dev.WithSize(100, 100),
	)
	defer h.Close()

	// 1. Inside Batch.
	h.App().Batch(func() {
		assertPanicsSettle("Batch", func() { h.Settle() })
	})

	// 2. Inside OnError.
	h.App().OnError(func(error) {
		assertPanicsSettle("OnError", func() { h.Settle() })
	})
	h.Focus(0) // triggers OnError synchronously while idle.
	h.App().OnError(nil)

	// 3. Inside Effect / drainPost callback.
	effTrigger := core.NewState(false)
	var hEff *dev.Headless
	hEff = dev.NewHeadless(
		core.Mount(func(ic *core.InitContext) *effectSettleComp {
			core.Effect(ic, func(cx *core.Cx) func() {
				if effTrigger.Get(cx) {
					assertPanicsSettle("Effect/drainPost", func() { hEff.Settle() })
				}
				return nil
			})
			return &effectSettleComp{}
		}),
		dev.WithSize(40, 40),
	)
	defer hEff.Close()
	effTrigger.Set(true)
	hEff.Frame()

	// 4. Inside OnPointer (also verify VerifyIncremental still rejects with pending work).
	var hPtr *dev.Headless
	hPtr = dev.NewHeadless(
		core.Div().Style(core.NewStyle().Width(80).Height(40).Build()).
			OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
				if ev.Phase == core.PointerDown {
					verifyErrInPointer = hPtr.VerifyIncremental()
					assertPanicsSettle("OnPointer", func() { hPtr.Settle() })
				}
				return true
			}).ID("pbtn"),
		dev.WithSize(100, 100),
	)
	defer hPtr.Close()
	hPtr.SendPointer(core.PointerEvent{
		Phase:    core.PointerDown,
		Type:     core.PointerMouse,
		Primary:  true,
		Button:   core.PointerButtonPrimary,
		Buttons:  core.PointerButtonsPrimary,
		Position: core.Point{X: 10, Y: 10},
	})
	if verifyErrInPointer == nil {
		t.Fatal("VerifyIncremental inside OnPointer must return pending-work error")
	}

	// 5. Self-exciting loop stops at 64 frames and records diagnostic error.
	flip := core.NewState(false)
	hLoop := dev.NewHeadless(
		core.Func(func(cx *core.Cx) core.Element {
			cur := flip.Get(cx)
			return core.Keyed(boolKey(cur), core.Mount(func(*core.InitContext) *flipComp {
				return &flipComp{state: flip, next: !cur}
			}))
		}),
		dev.WithSize(40, 40),
	)
	defer hLoop.Close()
	hLoop.Settle()
	found := false
	for _, err := range hLoop.Errors() {
		if strings.Contains(err.Error(), "Settle exceeded maximum of 64 frames") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected 64-frame Settle diagnostic, got %v", hLoop.Errors())
	}
}

type unmountCloseComp struct {
	onUnmount func()
}

func (c *unmountCloseComp) Build(*core.Cx) core.Element {
	return core.Div().Style(core.NewStyle().Width(20).Height(20).Build())
}

func (c *unmountCloseComp) OnUnmount() {
	if c.onUnmount != nil {
		c.onUnmount()
	}
}

func TestHeadlessCloseSnapshotDuplicateIDsAndUnmountReentry(t *testing.T) {
	t.Parallel()

	showChild := core.NewState(true)
	var h *dev.Headless
	var errsDuringUnmount []error
	unmountOrder := make([]string, 0, 2)

	h = dev.NewHeadless(
		core.Column(
			core.Div().ID("dup").Style(core.NewStyle().Width(10).Height(10).Build()),
			core.Div().ID("dup").Style(core.NewStyle().Width(10).Height(10).Build()),
			core.Func(func(cx *core.Cx) core.Element {
				if !showChild.Get(cx) {
					return nil
				}
				return core.Column(
					core.Mount(func(*core.InitContext) *unmountCloseComp {
						return &unmountCloseComp{
							onUnmount: func() {
								unmountOrder = append(unmountOrder, "first")
								// Re-enter Close during drainingUnmounts; snapshot must defer until batch finishes.
								h.Close()
								// Record an error on the still-alive shared app during unmount (not yet frozen).
								errsDuringUnmount = h.Errors()
							},
						}
					}),
					core.Mount(func(*core.InitContext) *unmountCloseComp {
						return &unmountCloseComp{
							onUnmount: func() {
								unmountOrder = append(unmountOrder, "second")
							},
						}
					}),
				)
			}),
		),
		dev.WithSize(100, 100),
	)

	showChild.Set(false)
	h.Frame()

	if len(unmountOrder) != 2 || unmountOrder[0] != "second" || unmountOrder[1] != "first" {
		t.Fatalf("unmountOrder = %v, want [second first]", unmountOrder)
	}
	hasDup := func(list []error) bool {
		for _, err := range list {
			if strings.Contains(err.Error(), `duplicate id "dup"`) {
				return true
			}
		}
		return false
	}
	if !hasDup(errsDuringUnmount) {
		t.Fatalf("Errors() during unmount missing duplicate id: %v", errsDuringUnmount)
	}
	if !hasDup(h.Errors()) {
		t.Fatalf("frozen Errors() snapshot after reentrant Close missing duplicate id: %v", h.Errors())
	}
	// Closing twice is idempotent.
	h.Close()
	if !hasDup(h.Errors()) {
		t.Fatalf("second Close lost snapshot: %v", h.Errors())
	}
}

type effectSettleComp struct{}

func (*effectSettleComp) Build(*core.Cx) core.Element {
	return core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
}

type flipComp struct {
	state *core.State[bool]
	next  bool
}

func (*flipComp) Build(*core.Cx) core.Element {
	return core.Div().Style(core.NewStyle().Width(10).Height(10).Build())
}

func (c *flipComp) OnMount(*core.Cx) {
	c.state.Set(c.next)
}

func boolKey(v bool) string {
	if v {
		return "t"
	}
	return "f"
}

func toErrString(r any) string {
	if err, ok := r.(error); ok {
		return err.Error()
	}
	if s, ok := r.(string); ok {
		return s
	}
	return ""
}
