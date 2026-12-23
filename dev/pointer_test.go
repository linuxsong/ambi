package dev_test

import (
	"math"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/core"
	"github.com/linuxsong/ambi/dev"
)

func TestHeadlessHitTest(t *testing.T) {
	t.Parallel()

	var nilHeadless *dev.Headless
	if id, ok := nilHeadless.HitTest(core.Point{X: 10, Y: 10}); id != 0 || ok {
		t.Fatalf("nil Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}
	var zeroHeadless dev.Headless
	if id, ok := zeroHeadless.HitTest(core.Point{X: 10, Y: 10}); id != 0 || ok {
		t.Fatalf("zero Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}

	empty := dev.NewHeadless(nil, dev.WithSize(100, 100))
	defer empty.Close()
	if id, ok := empty.HitTest(core.Point{X: 10, Y: 10}); id != 0 || ok {
		t.Fatalf("empty Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}

	childRef := core.NewRef()
	ghostRef := core.NewRef()
	disRef := core.NewRef()
	rootRef := core.NewRef()

	root := core.Div(
		core.Div(
			core.Func(func(*core.Cx) core.Element {
				return core.Div().Ref(childRef).Style(core.NewStyle().Absolute().Left(0).Top(0).Width(80).Height(80).Build())
			}),
		).Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(80).OverflowHidden().Radius(20).Build()),
		core.Div().Ref(ghostRef).Style(core.NewStyle().Absolute().Left(110).Top(10).Width(40).Height(40).Opacity(0).Build()),
		core.Div().Ref(disRef).Style(core.NewStyle().Absolute().Left(110).Top(60).Width(40).Height(40).Build()).Disabled(true),
		core.Func(func(*core.Cx) core.Element { return nil }),
	).Ref(rootRef).Style(core.NewStyle().Width(200).Height(150).Build())

	h := dev.NewHeadless(root, dev.WithSize(200, 150))
	defer h.Close()

	// Rounded clip corner misses child and hits root; interior hits visual child inside Func host.
	if id, ok := h.HitTest(core.Point{X: 11, Y: 11}); !ok || id != rootRef.NodeID() {
		t.Fatalf("corner HitTest = (%d, %v), want root (%d, true)", id, ok, rootRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 50, Y: 50}); !ok || id != childRef.NodeID() {
		t.Fatalf("interior HitTest = (%d, %v), want child (%d, true)", id, ok, childRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 130, Y: 30}); !ok || id != ghostRef.NodeID() {
		t.Fatalf("opacity 0 HitTest = (%d, %v), want ghost (%d, true)", id, ok, ghostRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 130, Y: 80}); !ok || id != disRef.NodeID() {
		t.Fatalf("disabled HitTest = (%d, %v), want disabled (%d, true)", id, ok, disRef.NodeID())
	}
	if id, ok := h.HitTest(core.Point{X: 250, Y: 50}); id != 0 || ok {
		t.Fatalf("out-of-viewport HitTest = (%d, %v), want (0, false)", id, ok)
	}
	for _, pt := range []core.Point{
		{X: float32(math.NaN()), Y: 50},
		{X: 50, Y: float32(math.NaN())},
		{X: float32(math.Inf(1)), Y: 50},
		{X: 50, Y: float32(math.Inf(-1))},
	} {
		if id, ok := h.HitTest(pt); id != 0 || ok {
			t.Fatalf("non-finite HitTest(%+v) = (%d, %v), want (0, false)", pt, id, ok)
		}
	}

	h.Close()
	if id, ok := h.HitTest(core.Point{X: 50, Y: 50}); id != 0 || ok {
		t.Fatalf("closed Headless.HitTest = (%d, %v), want (0, false)", id, ok)
	}
}

func TestHeadlessPointerDrivers(t *testing.T) {
	t.Parallel()

	// Table-driven nil, zero-value, and closed guards across all 9 methods.
	var nilHeadless *dev.Headless
	var zeroHeadless dev.Headless
	closedHeadless := dev.NewHeadless(core.Div().ID("btn"), dev.WithSize(100, 100))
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
			tc.h.SendPointer(core.PointerEvent{Phase: core.PointerMove})
			tc.h.ClickAt(core.Point{X: 10, Y: 10})
			tc.h.LeaveWindow()
			tc.h.SetWindowActive(false)
			if err := tc.h.Click("btn"); err == nil {
				t.Fatalf("%s Click must return error", tc.name)
			}
			if err := tc.h.ClickPath("btn"); err == nil {
				t.Fatalf("%s ClickPath must return error", tc.name)
			}
			if err := tc.h.DoubleClick("btn"); err == nil {
				t.Fatalf("%s DoubleClick must return error", tc.name)
			}
			if err := tc.h.Hover("btn"); err == nil {
				t.Fatalf("%s Hover must return error", tc.name)
			}
			if err := tc.h.HoverPath("btn"); err == nil {
				t.Fatalf("%s HoverPath must return error", tc.name)
			}
		})
	}

	clicks := 0
	dbls := 0
	capLost := 0
	var events []core.PointerEvent
	btnRef := core.NewRef()
	root := core.Div(
		core.Div().ID("btn").Ref(btnRef).Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(40).Build()).
			OnClick(func(*core.Cx) { clicks++ }).
			OnDoubleClick(func(*core.Cx) { dbls++ }).
			OnPointer(func(cx *core.Cx, ev core.PointerEvent) bool {
				events = append(events, ev)
				if ev.Phase == core.PointerDown && ev.Type == core.PointerMouse && ev.Button == core.PointerButtonPrimary && ev.Modifiers == core.ModifierCommand {
					cx.CapturePointer(btnRef.NodeID(), ev.PointerID, func(*core.Cx) { capLost++ })
				}
				return false
			}),
		core.Div().ID("hidden").Style(core.NewStyle().Absolute().Left(10).Top(60).Width(80).Height(40).Hidden(true).Build()),
		core.Div(
			core.Div().ID("clipped").Style(core.NewStyle().Absolute().Left(200).Top(200).Width(40).Height(40).Build()),
		).Style(core.NewStyle().Absolute().Left(100).Top(10).Width(40).Height(40).OverflowHidden().Build()),
	).Style(core.NewStyle().Width(200).Height(150).Build())

	h := dev.NewHeadless(root, dev.WithSize(200, 150), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	t.Cleanup(h.Close)

	// SendPointer must not auto-run Frame().
	c0 := h.Counters()
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: 20, Y: 20}})
	if c1 := h.Counters(); c1 != c0 {
		t.Fatalf("SendPointer ran frame: %+v -> %+v", c0, c1)
	}
	// Invalid enums rejected cleanly.
	events = nil
	h.SendPointer(core.PointerEvent{Phase: core.PointerPhase(99), Type: core.PointerMouse, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerType(99), Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Button: core.PointerButton(99), Position: core.Point{X: 20, Y: 20}})
	// PointerEnter is rejected by core normalization while exercising bridge mapping.
	h.SendPointer(core.PointerEvent{Phase: core.PointerEnter, Type: core.PointerMouse, Position: core.Point{X: 20, Y: 20}})
	if len(events) != 0 {
		t.Fatalf("invalid enums delivered events: %+v", events)
	}

	// Clipped-out visible target hits visibleTargetCenter error across all 5 lookup methods without Frame().
	clippedInfo, err := dev.Inspect(h, "clipped")
	if err != nil {
		t.Fatalf("Inspect(clipped): %v", err)
	}
	if clippedInfo.Hidden || clippedInfo.VisibleRect.Width != 0 {
		t.Fatalf("expected visible-but-clipped target, got %+v", clippedInfo)
	}
	cBefore := h.Counters()
	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"Click", func() error { return h.Click("clipped") }},
		{"ClickPath", func() error { return h.ClickPath(clippedInfo.Path) }},
		{"DoubleClick", func() error { return h.DoubleClick("clipped") }},
		{"Hover", func() error { return h.Hover("clipped") }},
		{"HoverPath", func() error { return h.HoverPath(clippedInfo.Path) }},
	} {
		err := tc.fn()
		if err == nil || !strings.Contains(err.Error(), "not visible") {
			t.Fatalf("%s(clipped) = %v, want error containing 'not visible'", tc.name, err)
		}
	}
	if cAfter := h.Counters(); cAfter != cBefore {
		t.Fatalf("failing target lookup ran frame: %+v -> %+v", cBefore, cAfter)
	}

	// Forward bridge coverage: Touch, Pen, all 5 buttons, all 5 Buttons bits, all 4 Modifiers.
	allBtns := core.PointerButtonsPrimary | core.PointerButtonsSecondary | core.PointerButtonsMiddle | core.PointerButtonsBack | core.PointerButtonsForward
	allMods := core.ModifierShift | core.ModifierControl | core.ModifierAlt | core.ModifierCommand
	pos := core.Point{X: 30, Y: 30}
	events = nil
	cBridge0 := h.Counters()
	buttons := []core.PointerButton{
		core.PointerButtonPrimary,
		core.PointerButtonSecondary,
		core.PointerButtonMiddle,
		core.PointerButtonBack,
		core.PointerButtonForward,
	}
	for _, b := range buttons {
		h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: b, Buttons: allBtns, Modifiers: allMods, Position: pos})
	}
	var lastDown core.PointerEvent
	for _, ev := range events {
		if ev.Phase == core.PointerDown {
			lastDown = ev
		}
	}
	if lastDown.Buttons != allBtns || lastDown.Modifiers != allMods {
		t.Fatalf("bridge forward mask mismatch: buttons=%#x mods=%#x, want %#x/%#x", lastDown.Buttons, lastDown.Modifiers, allBtns, allMods)
	}
	for _, b := range buttons {
		h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: b, Position: pos})
	}
	events = nil
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerTouch, PointerID: 1, Position: pos})
	h.SendPointer(core.PointerEvent{Phase: core.PointerUp, Type: core.PointerTouch, PointerID: 1, Position: pos})
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerPen, PointerID: 2, Position: pos})
	var sawTouch, sawPen bool
	for _, ev := range events {
		if ev.Type == core.PointerTouch {
			sawTouch = true
		}
		if ev.Type == core.PointerPen {
			sawPen = true
		}
	}
	if !sawTouch || !sawPen {
		t.Fatalf("expected Touch and Pen through bridge: touch=%v pen=%v", sawTouch, sawPen)
	}
	if cBridge1 := h.Counters(); cBridge1 != cBridge0 {
		t.Fatalf("SendPointer batch ran frame: %+v -> %+v", cBridge0, cBridge1)
	}

	// Individual driver checks with isolated counters.
	info, err := dev.Inspect(h, "btn")
	if err != nil {
		t.Fatalf("Inspect(btn): %v", err)
	}
	h.LeaveWindow()
	if err := h.Hover("btn"); err != nil {
		t.Fatalf("Hover(btn): %v", err)
	}
	h.LeaveWindow()
	if err := h.HoverPath(info.Path); err != nil {
		t.Fatalf("HoverPath: %v", err)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	if err := h.Click("btn"); err != nil {
		t.Fatalf("Click(btn): %v", err)
	}
	if clicks != 1 || dbls != 0 {
		t.Fatalf("Click(btn): clicks=%d dbls=%d, want 1/0", clicks, dbls)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	if err := h.ClickPath(info.Path); err != nil {
		t.Fatalf("ClickPath: %v", err)
	}
	if clicks != 1 || dbls != 0 {
		t.Fatalf("ClickPath: clicks=%d dbls=%d, want 1/0", clicks, dbls)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	h.ClickAt(core.Point{X: 30, Y: 30})
	if clicks != 1 || dbls != 0 {
		t.Fatalf("ClickAt: clicks=%d dbls=%d, want 1/0", clicks, dbls)
	}
	h.LeaveWindow()
	clicks, dbls = 0, 0
	if err := h.DoubleClick("btn"); err != nil {
		t.Fatalf("DoubleClick(btn): %v", err)
	}
	if clicks != 2 || dbls != 1 {
		t.Fatalf("DoubleClick(btn): clicks=%d dbls=%d, want 2/1", clicks, dbls)
	}

	// SetWindowActive(false) retires active capture synchronously without running Frame().
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, PointerID: core.MousePointerID, Button: core.PointerButtonPrimary, Modifiers: core.ModifierCommand, Position: pos})
	cAct0 := h.Counters()
	h.SetWindowActive(false)
	if capLost != 1 {
		t.Fatalf("SetWindowActive(false) capLost = %d, want 1", capLost)
	}
	if cAct1 := h.Counters(); cAct1 != cAct0 {
		t.Fatalf("SetWindowActive(false) ran frame: %+v -> %+v", cAct0, cAct1)
	}
	h.SetWindowActive(true)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}
}
