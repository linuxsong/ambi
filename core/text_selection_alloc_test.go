//go:build !ambi_dev && !race

package core

import (
	"fmt"
	"testing"
)

func TestReadOnlySelectionInlineCap32ZeroEscape(t *testing.T) {
	children := make([]Element, selectionParticipantsInlineCap)
	for i := range children {
		children[i] = Text(fmt.Sprintf("Item%02d", i)).ID(fmt.Sprintf("alloc_p_%02d", i)).
			Style(NewStyle().Width(80).Height(16).Build())
	}
	hc := newROSelHC(
		SelectionScope(Column(children...).ID("alloc_scope_32")),
		160, float32(selectionParticipantsInlineCap*16+20), 1, false,
	)
	defer hc.Close()

	scope := roLookupNode(t, hc, "alloc_scope_32")
	tree := hc.win.pipeline.tree
	first := roLookupNode(t, hc, "alloc_p_00")
	probePt := Point{X: first.bounds.X + 8, Y: first.bounds.Y + 8}

	// Warm paragraph shaping so steady-state hit-testing does not measure first-frame shaping.
	_ = hc.win.pipeline.hitTestScopeParticipants(scope, probePt)

	var partSink int
	if allocs := testing.AllocsPerRun(50, func() {
		var buf [selectionParticipantsInlineCap]*RenderNode
		parts := collectScopeParticipants(tree, scope, buf[:0])
		partSink += len(parts)
	}); allocs != 0 {
		t.Fatalf("collectScopeParticipants(32) allocated %v/op, want 0 (sink=%d)", allocs, partSink)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		hit := hc.win.pipeline.hitTestScopeParticipants(scope, probePt)
		if hit.found {
			partSink++
		}
	}); allocs != 0 {
		t.Fatalf("hitTestScopeParticipants(32) allocated %v/op, want 0 (sink=%d)", allocs, partSink)
	}
}
