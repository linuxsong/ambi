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
