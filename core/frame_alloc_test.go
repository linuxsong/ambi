//go:build !ambi_dev && !race

package core

import "testing"

func TestPaintBindingsZeroReconcileZeroLayoutZeroAllocs(t *testing.T) {
	bg := NewState(RGB(0x224466))
	op := NewState(float32(0.8))
	baseStyle := NewStyle().Width(120).Height(48).Build()
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Div().ID("target").Style(baseStyle).Paint(PaintBindings{
			Background: bg,
			Opacity:    op,
		}),
	))
	defer hc.Close()

	// Warm up one paint-only frame so double-buffered Scene slices reach steady capacity.
	bg.Set(RGB(0x335577))
	hc.Frame()

	before := hc.Counters()
	toggle := false
	allocs := testing.AllocsPerRun(50, func() {
		toggle = !toggle
		if toggle {
			bg.Set(RGB(0x446688))
		} else {
			bg.Set(RGB(0x224466))
		}
		hc.Frame()
	})
	after := hc.Counters()
	if after.Renders != before.Renders {
		t.Fatalf("Renders changed: %d -> %d, want 0 Reconcile", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("Layouts changed: %d -> %d, want 0 Layout", before.Layouts, after.Layouts)
	}
	// testing.AllocsPerRun executes 1 warmup iteration plus 50 measured iterations.
	if after.Paints != before.Paints+51 {
		t.Fatalf("Paints = %d, want %d", after.Paints, before.Paints+51)
	}
	if allocs != 0 {
		t.Fatalf("paint-only frame allocs/op = %v, want 0", allocs)
	}

	// Non-zero-crossing opacity change stays paint-only; crossing zero triggers layout.
	c1 := hc.Counters()
	op.Set(0.4)
	hc.Frame()
	c2 := hc.Counters()
	if c2.Renders != c1.Renders || c2.Layouts != c1.Layouts || c2.Paints != c1.Paints+1 {
		t.Fatalf("non-zero opacity delta counters: %+v -> %+v", c1, c2)
	}
	op.Set(0)
	hc.Frame()
	c3 := hc.Counters()
	if c3.Layouts != c2.Layouts+1 {
		t.Fatalf("opacity crossing zero should relayout: %+v -> %+v", c2, c3)
	}
}

func TestHoverStateFlipZeroReconcileZeroLayoutZeroAllocs(t *testing.T) {
	hoverStyle := NewStyle().Width(100).Height(32).
		Background(RGB(0x111111)).
		HoverFunc(func(s *StyleBuilder) {
			s.Background(RGB(0x336699))
		}).Build()
	hc := newHeadlessCore(newDefaultTestHeadlessConfig(
		Div().ID("hover-box").Style(hoverStyle),
	))
	defer hc.Close()

	node := hc.win.pipeline.tree.rootNode()
	if node == nil {
		t.Fatal("root node is nil")
	}

	// Warm up both hover and non-hover buffers.
	node.flags |= flagHasHover
	hc.win.pipeline.tree.markDirty(node, dirtyStyle)
	hc.Frame()
	node.flags &^= flagHasHover
	hc.win.pipeline.tree.markDirty(node, dirtyStyle)
	hc.Frame()

	before := hc.Counters()
	hovered := false
	allocs := testing.AllocsPerRun(50, func() {
		hovered = !hovered
		if hovered {
			node.flags |= flagHasHover
		} else {
			node.flags &^= flagHasHover
		}
		hc.win.pipeline.tree.markDirty(node, dirtyStyle)
		hc.Frame()
	})
	after := hc.Counters()
	if after.Renders != before.Renders {
		t.Fatalf("hover Renders changed: %d -> %d, want 0", before.Renders, after.Renders)
	}
	if after.Layouts != before.Layouts {
		t.Fatalf("hover Layouts changed: %d -> %d, want 0", before.Layouts, after.Layouts)
	}
	// testing.AllocsPerRun executes 1 warmup iteration plus 50 measured iterations.
	if after.Paints != before.Paints+51 {
		t.Fatalf("hover Paints = %d, want %d", after.Paints, before.Paints+51)
	}
	if allocs != 0 {
		t.Fatalf("hover frame allocs/op = %v, want 0", allocs)
	}
}
