package dev_test

import (
	"slices"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessKeyAndFocusOrder(t *testing.T) {
	t.Parallel()

	// Nil, zero-value, and closed guards.
	var nilHeadless *dev.Headless
	var zeroHeadless dev.Headless
	closedHeadless := dev.NewHeadless(core.Div().Focusable(true), dev.WithSize(100, 100))
	closedHeadless.Close()
	for _, tc := range []struct {
		name string
		h    *dev.Headless
	}{
		{name: "nil", h: nilHeadless},
		{name: "zero", h: &zeroHeadless},
		{name: "closed", h: closedHeadless},
	} {
		t.Run("guard_"+tc.name, func(t *testing.T) {
			t.Parallel()
			tc.h.SendKey(core.KeyEvent{Key: "a"})
			tc.h.Press(core.KeyEnter, core.ModifierShift)
			if got := tc.h.FocusOrder(); got != nil {
				t.Fatalf("%s FocusOrder() = %v, want nil", tc.name, got)
			}
		})
	}

	var keys []core.KeyEvent
	r1, r2, rHidden, rDisabled := core.NewRef(), core.NewRef(), core.NewRef(), core.NewRef()
	count := core.NewState(0)
	root := core.Func(func(cx *core.Cx) core.Element {
		_ = count.Get(cx)
		return core.Div(
			core.Div().ID("a").Ref(r1).Focusable(true).Style(core.NewStyle().Width(40).Height(30).Build()).
				OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
					keys = append(keys, ev)
					count.Set(count.Peek() + 1)
					return true
				}),
			core.Div().ID("hidden").Ref(rHidden).Focusable(true).Style(core.NewStyle().Width(40).Height(30).Hidden(true).Build()),
			core.Div().ID("disabled").Ref(rDisabled).Focusable(true).Disabled(true).Style(core.NewStyle().Width(40).Height(30).Build()),
			core.Div().ID("b").Ref(r2).Focusable(true).Style(core.NewStyle().Width(40).Height(30).Build()),
		).Style(core.NewStyle().Width(100).Height(100).Build())
	})

	h := dev.NewHeadless(root, dev.WithSize(100, 100), dev.WithManualClock())
	t.Cleanup(h.Close)

	// FocusOrder does not run frames, skips hidden/disabled, and returns an independent copy.
	c0 := h.Counters()
	order := h.FocusOrder()
	if h.Counters() != c0 {
		t.Fatalf("FocusOrder ran frame: %+v -> %+v", c0, h.Counters())
	}
	wantOrder := []core.NodeID{r1.NodeID(), r2.NodeID()}
	if !slices.Equal(order, wantOrder) {
		t.Fatalf("FocusOrder() = %v, want %v", order, wantOrder)
	}
	order[0] = 999999
	if got := h.FocusOrder(); !slices.Equal(got, wantOrder) {
		t.Fatalf("mutating FocusOrder copy affected internal state: %v", got)
	}

	// Press(KeyTab) focuses first stop and settles without running redundant frames.
	h.Press(core.KeyTab)
	if h.FocusedNode() != r1.NodeID() || !h.FocusVisible() {
		t.Fatalf("after Press(Tab) focus=(%d, %v), want (%d, true)", h.FocusedNode(), h.FocusVisible(), r1.NodeID())
	}

	// SendKey injects raw key with 0 auto frames and ignores caller Target.
	keys = nil
	cBeforeSend := h.Counters()
	h.SendKey(core.KeyEvent{Key: "x", Text: "x", Modifiers: core.ModifierAlt, Repeat: true, Target: 12345})
	if h.Counters() != cBeforeSend {
		t.Fatalf("SendKey ran frame: %+v -> %+v", cBeforeSend, h.Counters())
	}
	if len(keys) != 1 || keys[0].Target != r1.NodeID() || keys[0].Text != "x" || keys[0].Modifiers != core.ModifierAlt || !keys[0].Repeat {
		t.Fatalf("SendKey delivered = %+v", keys)
	}

	// SendKey left count dirty with 0 auto frames; Press("s") runs 1 ADR-092 logical
	// flush render for the prior change, triggers OnKeyDown again, and Settle() runs
	// 1 full render+paint.
	keys = nil
	cBeforePress := h.Counters()
	h.Press("s", core.ModifierControl, core.ModifierShift)
	if len(keys) != 1 || keys[0].Modifiers != core.ModifierControl|core.ModifierShift || keys[0].Key != "s" {
		t.Fatalf("Press variadic mods delivered = %+v", keys)
	}
	if got := h.Counters(); got.Renders != cBeforePress.Renders+2 || got.Paints != cBeforePress.Paints+1 {
		t.Fatalf("Press after dirty SendKey counters: %+v -> %+v, want Renders+2/Paints+1", cBeforePress, got)
	}
	// A clean Press("t") triggers exactly 1 settle render+paint.
	cClean := h.Counters()
	h.Press("t")
	if got := h.Counters(); got.Renders != cClean.Renders+1 || got.Paints != cClean.Paints+1 {
		t.Fatalf("clean Press counters: %+v -> %+v, want Renders+1/Paints+1", cClean, got)
	}

	// Calling Press inside a non-settleable context (OnKeyDown callback) panics.
	var hPanic *dev.Headless
	hPanic = dev.NewHeadless(
		core.Div().Focusable(true).Style(core.NewStyle().Width(40).Height(30).Build()).
			OnKeyDown(func(_ *core.Cx, ev core.KeyEvent) bool {
				if ev.Key == "a" {
					hPanic.Press("b")
				}
				return ev.Key == "a"
			}),
		dev.WithSize(80, 60),
	)
	t.Cleanup(hPanic.Close)
	hPanic.Press(core.KeyTab)
	func() {
		defer func() {
			r := recover()
			if r == nil || toErrString(r) != "core: Window.Settle is forbidden during non-settleable context" {
				t.Fatalf("Press from non-settleable OnKeyDown context panic = %#v", r)
			}
		}()
		hPanic.SendKey(core.KeyEvent{Key: "a"})
	}()
}
