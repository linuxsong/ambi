package dev_test

import (
	"math"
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

	var nilHeadless *dev.Headless
	var zeroHeadless dev.Headless
	nilHeadless.SendPointer(core.PointerEvent{Phase: core.PointerMove})
	nilHeadless.ClickAt(core.Point{X: 10, Y: 10})
	nilHeadless.LeaveWindow()
	nilHeadless.SetWindowActive(false)
	if err := nilHeadless.Click("btn"); err == nil {
		t.Fatal("nil Click must return error")
	}
	if err := nilHeadless.ClickPath("btn"); err == nil {
		t.Fatal("nil ClickPath must return error")
	}
	if err := nilHeadless.DoubleClick("btn"); err == nil {
		t.Fatal("nil DoubleClick must return error")
	}
	if err := nilHeadless.Hover("btn"); err == nil {
		t.Fatal("nil Hover must return error")
	}
	if err := zeroHeadless.HoverPath("btn"); err == nil {
		t.Fatal("zero HoverPath must return error")
	}

	clicks := 0
	dbls := 0
	var phases []core.PointerPhase
	root := core.Div(
		core.Div().ID("btn").Style(core.NewStyle().Absolute().Left(10).Top(10).Width(80).Height(40).Build()).
			OnClick(func(*core.Cx) { clicks++ }).
			OnDoubleClick(func(*core.Cx) { dbls++ }).
			OnPointer(func(_ *core.Cx, ev core.PointerEvent) bool {
				phases = append(phases, ev.Phase)
				return false
			}),
		core.Div().ID("hidden").Style(core.NewStyle().Absolute().Left(10).Top(60).Width(80).Height(40).Hidden(true).Build()),
	).Style(core.NewStyle().Width(200).Height(150).Build())

	h := dev.NewHeadless(root, dev.WithSize(200, 150), dev.WithManualClock(), dev.WithVerifyIncremental(true))
	defer h.Close()

	// SendPointer must not auto-run Frame().
	c0 := h.Counters()
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerMouse, PointerID: core.MousePointerID, Position: core.Point{X: 20, Y: 20}})
	if c1 := h.Counters(); c1 != c0 {
		t.Fatalf("SendPointer ran frame: %+v -> %+v", c0, c1)
	}
	// Invalid enums rejected cleanly.
	phases = nil
	h.SendPointer(core.PointerEvent{Phase: core.PointerPhase(99), Type: core.PointerMouse, Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerMove, Type: core.PointerType(99), Position: core.Point{X: 20, Y: 20}})
	h.SendPointer(core.PointerEvent{Phase: core.PointerDown, Type: core.PointerMouse, Button: core.PointerButton(99), Position: core.Point{X: 20, Y: 20}})
	if len(phases) != 0 {
		t.Fatalf("invalid enums delivered phases: %v", phases)
	}

	// Hidden target returns error without running Frame().
	cBefore := h.Counters()
	if err := h.Click("hidden"); err == nil {
		t.Fatal("Click(hidden) must return error")
	}
	if err := h.Hover("hidden"); err == nil {
		t.Fatal("Hover(hidden) must return error")
	}
	if err := h.DoubleClick("hidden"); err == nil {
		t.Fatal("DoubleClick(hidden) must return error")
	}
	if cAfter := h.Counters(); cAfter != cBefore {
		t.Fatalf("failing target lookup ran frame: %+v -> %+v", cBefore, cAfter)
	}

	// Exercise Hover, HoverPath, Click, ClickPath, ClickAt, DoubleClick, LeaveWindow, SetWindowActive.
	info, err := dev.Inspect(h, "btn")
	if err != nil {
		t.Fatalf("Inspect(btn): %v", err)
	}
	if err := h.Hover("btn"); err != nil {
		t.Fatalf("Hover(btn): %v", err)
	}
	if err := h.HoverPath(info.Path); err != nil {
		t.Fatalf("HoverPath: %v", err)
	}
	if err := h.Click("btn"); err != nil {
		t.Fatalf("Click(btn): %v", err)
	}
	if err := h.ClickPath(info.Path); err != nil {
		t.Fatalf("ClickPath: %v", err)
	}
	h.ClickAt(core.Point{X: 30, Y: 30})
	if err := h.DoubleClick("btn"); err != nil {
		t.Fatalf("DoubleClick(btn): %v", err)
	}
	if clicks < 3 || dbls < 1 {
		t.Fatalf("clicks=%d dbls=%d, want clicks>=3 dbls>=1", clicks, dbls)
	}
	h.LeaveWindow()
	h.SetWindowActive(false)
	h.SetWindowActive(true)
	h.Frame()
	if err := h.VerifyIncremental(); err != nil {
		t.Fatalf("VerifyIncremental: %v", err)
	}

	h.Close()
	if err := h.Click("btn"); err == nil {
		t.Fatal("closed Click must return error")
	}
}
