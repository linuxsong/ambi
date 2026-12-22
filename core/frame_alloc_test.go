//go:build !ambi_dev && !race

package core

import "testing"

func TestPaintBindingsSteadyFrameZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	bg := NewState(RGB(0x112233))
	alt := RGB(0x445566)
	base := RGB(0x112233)
	rootEl := Div().Style(NewStyle().Width(100).Height(40).Build()).Paint(PaintBindings{
		Background: bg,
	})

	// Warm both double-buffered scenes and subscription backing storage.
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	bg.Set(alt)
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	bg.Set(base)
	pipe.runSyncFrame(rootEl, 400, 300, 1)

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	toggle := false
	allocs := testing.AllocsPerRun(100, func() {
		toggle = !toggle
		if toggle {
			bg.Set(alt)
		} else {
			bg.Set(base)
		}
		pipe.runSyncFrame(rootEl, 400, 300, 1)
	})
	if allocs != 0 {
		t.Fatalf("PaintBindings paint-only frame allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during paint-only frame: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during paint-only frame: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during PaintBindings updates: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
}

func TestHoverPaintOnlyZeroAllocs(t *testing.T) {
	app := NewApp()
	tree := newTreeStore(app)
	pipe := newFramePipeline(tree, nil)
	hoverStyle := NewStyle().Width(120).Height(36).Background(RGB(0x202020)).
		Hover(NewStyle().Background(RGB(0x804020)).Build()).
		Build()
	rootEl := Div().Style(hoverStyle)

	// Warm both scene buffers and lazy dynamicStyleCold allocation.
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	root := tree.rootNode()
	root.flags |= flagHasHover
	tree.markDirty(root, dirtyStyle)
	pipe.runSyncFrame(rootEl, 400, 300, 1)
	root.flags &^= flagHasHover
	tree.markDirty(root, dirtyStyle)
	pipe.runSyncFrame(rootEl, 400, 300, 1)

	rendersBefore := pipe.counters.Renders
	layoutsBefore := pipe.counters.Layouts
	paintsBefore := pipe.counters.Paints
	hovered := false
	allocs := testing.AllocsPerRun(100, func() {
		hovered = !hovered
		if hovered {
			root.flags |= flagHasHover
		} else {
			root.flags &^= flagHasHover
		}
		tree.markDirty(root, dirtyStyle)
		pipe.runSyncFrame(rootEl, 400, 300, 1)
	})
	if allocs != 0 {
		t.Fatalf("hover paint-only toggle allocated %v allocs/op, want 0", allocs)
	}
	if pipe.counters.Renders != rendersBefore {
		t.Fatalf("Renders incremented during hover toggle: %d -> %d", rendersBefore, pipe.counters.Renders)
	}
	if pipe.counters.Layouts != layoutsBefore {
		t.Fatalf("Layouts incremented during hover toggle: %d -> %d", layoutsBefore, pipe.counters.Layouts)
	}
	if pipe.counters.Paints <= paintsBefore {
		t.Fatalf("expected Paints to advance during hover toggle: %d -> %d", paintsBefore, pipe.counters.Paints)
	}
}
