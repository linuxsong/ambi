//go:build ambi_metrics && !ambi_layoutcheck

package layout

import "testing"

// TestBaselineChain counts work on a cold tree (ADR-110 §7.1). A measurement
// callback alone misses repeated evaluations of whole subtrees.
func TestBaselineChain(t *testing.T) {
	for _, kind := range []string{"fixed", "implicit-auto", "grid-flex"} {
		t.Run(kind, func(t *testing.T) {
			var previous uint32
			for _, depth := range []int{5, 10, 20, 30} {
				tree := NewTree()
				leaf := DefaultStyle()
				leaf.Size = lengthSize(100, 20)
				bottom := tree.NewLeaf(leaf, nil)
				root := bottom
				leaf.Size.Width = Length(1)
				for i := 1; i <= depth; i++ {
					s := DefaultStyle()
					s.Size = lengthSize(float32(100+i), 20)
					s.AlignItems = AlignItemsBaseline
					if kind != "grid-flex" || i%2 == 1 {
						s.Display = DisplayGrid
						s.GridTemplateColumns = NewGridTemplateTracks(
							GridTemplateSingle(TrackLength(float32(99+i))),
							GridTemplateSingle(TrackLength(1)),
						)
						if kind == "fixed" {
							s.GridTemplateRows = NewGridTemplateTracks(GridTemplateSingle(TrackLength(20)))
						}
					}
					root = tree.NewNode(s, root, tree.NewLeaf(leaf, nil))
				}

				tree.startStats()
				mustCompute(t, tree, root, definiteAvailable(float32(100+depth), 20), Options{})
				var sizes, requests, hits uint32
				for id := range NodeID(tree.Len()) {
					s := tree.nodeStats(id)
					if n := s.layoutRuns - s.layoutHits; n != 1 {
						t.Fatalf("depth %d node %d: %d full evaluations, want 1", depth, id, n)
					}
					sizes += s.sizeRuns - s.sizeHits
					requests += s.baselineRuns
					hits += s.baselineHits
				}
				misses := requests - hits
				t.Logf("depth %d: %d layouts, %d sizes, %d baseline requests (%d hits, %d misses)", depth, tree.Len(), sizes, requests, hits, misses)
				if got := tree.Layout(bottom).Size; got.Width != 100 || got.Height != 20 {
					t.Fatalf("depth %d: bottom leaf size %v, want 100x20", depth, got)
				}
				queries := sizes + misses
				if kind != "grid-flex" && (depth == 10 || depth == 20) && queries > 2*previous+4 {
					t.Fatalf("depth %d: %d queries evaluated, want <= %d", depth, queries, 2*previous+4)
				}
				previous = queries
				if kind == "fixed" {
					if requests != 0 || tree.baselines != nil {
						t.Fatalf("depth %d: fixed tracks preflighted baselines", depth)
					}
					continue
				}
				memo := &tree.baselines.memo
				if misses == 0 || int(misses) != len(memo.entries) {
					t.Fatalf("depth %d: %d baseline misses for %d records", depth, misses, len(memo.entries))
				}
				for id, head := range memo.heads {
					for i := head; i != 0; {
						e := &memo.entries[i-1]
						in := e.input.unpack()
						if memo.find(NodeID(id), &in) != e {
							t.Fatalf("depth %d: duplicate baseline evaluation for node %d", depth, id)
						}
						i = e.next
					}
				}
			}
		})
	}
}
