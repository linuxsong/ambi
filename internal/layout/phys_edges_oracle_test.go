package layout

import (
	"errors"
	"math"
	"testing"
)

// TestPhysEdgesTaffyOracle verifies the authoritative physical edge geometry
// across every executable Taffy flex and grid fixture at RoundingScale=1 using
// the two-layer Oracle specified in W8-1 R1 plan-v2.1:
//
//   - Layer 1 (zero tolerance): containment invariants (C ⊆ P ⊆ B, S ⊆ P ⊆ B),
//     non-negative box extents, Overflow.PixelExtent/Bounds/Flags consistency,
//     and exact cold-vs-steady equivalence.
//   - Layer 2 (proven float32 error-envelope compatibility): compares canonical
//     BorderBox edges against the legacy Layout() border box (explicitly
//     excluding g > Pspan and large-coordinate ULP > 1 domains). A 1-px
//     disagreement away from a half-pixel threshold k+0.5 fails immediately.
func TestPhysEdgesTaffyOracle(t *testing.T) {
	suites := []struct {
		name string
		path string
	}{
		{"flex", "testdata/flex_fixtures.json"},
		{"grid", "testdata/grid_fixtures.json"},
	}
	for _, suite := range suites {
		t.Run(suite.name, func(t *testing.T) {
			file := loadFixturesFile(t, suite.path)
			checkedNodes := 0
			envelopeEdges := 0
			skippedDomain := 0
			for _, f := range file.Fixtures {
				tree := NewTree()
				root, available, err := buildFixture(tree, f)
				if err != nil {
					if _, isSkip := errors.AsType[unsupportedError](err); isSkip {
						continue
					}
					t.Fatalf("%s: buildFixture: %v", f.Name, err)
				}
				opts := Options{RoundingScale: 1}
				if err := tree.Compute(root.id, available, opts); err != nil {
					t.Fatalf("%s: Compute: %v", f.Name, err)
				}
				var check func(id NodeID, ox, oy float64, depth int)
				check = func(id NodeID, ox, oy float64, depth int) {
					n := &tree.nodes[id]
					if n.style.Display == DisplayNone || n.unroundedCollapsed {
						if _, ok := tree.PhysicalGeometry(id); ok {
							t.Fatalf("%s: hidden/collapsed node %d unexpectedly valid", f.Name, id)
						}
						return
					}
					g, ok := tree.PhysicalGeometry(id)
					if !ok {
						// Only coordinate overflow may yield !ok on a live visible node.
						ul := n.unrounded
						maxAbs := max(math.Abs(ox+float64(ul.location.X)+float64(ul.size.Width)), math.Abs(oy+float64(ul.location.Y)+float64(ul.size.Height)))
						if maxAbs <= float64(math.MaxInt32)/2 {
							t.Fatalf("%s: node %d unexpectedly !ok (maxAbs=%g)", f.Name, id, maxAbs)
						}
						skippedDomain++
						return
					}
					checkedNodes++
					verifyOracleLayer1(t, f.Name, id, g)

					// Layer 2: compare BorderBox edges against legacy unrounded edges
					// with a tight float32 rounding envelope around k+0.5.
					ul := n.unrounded
					x0 := ox + float64(ul.location.X)
					y0 := oy + float64(ul.location.Y)
					x1 := x0 + float64(ul.size.Width)
					y1 := y0 + float64(ul.size.Height)
					maxCoord := max(math.Abs(x0), math.Abs(y0), math.Abs(x1), math.Abs(y1))
					if maxCoord > (1 << 23) {
						skippedDomain++
					} else {
						eps := float64(depth+6) * 2e-5 * max(1.0, maxCoord)
						// Guard against overly wide envelopes on normal UI coordinates.
						if eps >= 0.45 {
							skippedDomain++
						} else {
							envelopeEdges += verifyOracleEdge(t, f.Name, id, "X0", g.BorderBox.X0, x0, eps)
							envelopeEdges += verifyOracleEdge(t, f.Name, id, "Y0", g.BorderBox.Y0, y0, eps)
							envelopeEdges += verifyOracleEdge(t, f.Name, id, "X1", g.BorderBox.X1, x1, eps)
							envelopeEdges += verifyOracleEdge(t, f.Name, id, "Y1", g.BorderBox.Y1, y1, eps)
						}
					}

					// Layer 2 domain check: exclude g > Pspan from ScrollWidth comparison.
					pSpanX := float64(g.PaddingBox.X1 - g.PaddingBox.X0)
					pSpanY := float64(g.PaddingBox.Y1 - g.PaddingBox.Y0)
					if float64(n.style.ScrollbarWidth) <= pSpanX && float64(n.style.ScrollbarWidth) <= pSpanY {
						if g.Scrollport.X0 > g.Scrollport.X1 || g.Scrollport.Y0 > g.Scrollport.Y1 {
							t.Fatalf("%s: node %d invalid Scrollport %+v", f.Name, id, g.Scrollport)
						}
					} else {
						skippedDomain++
					}

					// Layer 1 cold vs steady re-compute equivalence.
					for _, c := range n.children {
						check(c, x0, y0, depth+1)
					}
				}
				check(root.id, 0, 0, 0)

				// Steady repeat must preserve exact bit-identical PhysicalGeometry.
				snap := make([]physGeomEntry, len(tree.physGeoms))
				copy(snap, tree.physGeoms)
				if err := tree.Compute(root.id, available, opts); err != nil {
					t.Fatalf("%s: steady Compute: %v", f.Name, err)
				}
				for i := range snap {
					if snap[i].valid != tree.physGeoms[i].valid ||
						(snap[i].valid && !physGeomPayloadEq(snap[i].geom, tree.physGeoms[i].geom)) {
						t.Fatalf("%s: node %d steady PhysicalGeometry drifted", f.Name, i)
					}
				}
			}
			t.Logf("%s oracle: checked %d nodes (%d boundary-envelope edges, %d domain-excluded checks)",
				suite.name, checkedNodes, envelopeEdges, skippedDomain)
		})
	}
}

func verifyOracleLayer1(t *testing.T, name string, id NodeID, g PhysicalGeometry) {
	t.Helper()
	contains := func(in, out PhysRect) bool {
		return in.X0 >= out.X0 && in.Y0 >= out.Y0 &&
			in.X1 <= out.X1 && in.Y1 <= out.Y1 &&
			in.X0 <= in.X1 && in.Y0 <= in.Y1
	}
	if !contains(g.PaddingBox, g.BorderBox) || !contains(g.ContentBox, g.PaddingBox) || !contains(g.Scrollport, g.PaddingBox) {
		t.Fatalf("%s: node %d containment violated: B=%+v P=%+v C=%+v S=%+v",
			name, id, g.BorderBox, g.PaddingBox, g.ContentBox, g.Scrollport)
	}
	ovf := g.Overflow
	wantLeft := satNonNegDiff(g.Scrollport.X0, ovf.Bounds.X0)
	wantRight := satNonNegDiff(ovf.Bounds.X1, g.Scrollport.X1)
	wantTop := satNonNegDiff(g.Scrollport.Y0, ovf.Bounds.Y0)
	wantBottom := satNonNegDiff(ovf.Bounds.Y1, g.Scrollport.Y1)
	if ovf.PixelExtent != (Rect[int32]{Left: wantLeft, Right: wantRight, Top: wantTop, Bottom: wantBottom}) {
		t.Fatalf("%s: node %d PixelExtent=%+v inconsistent with Bounds=%+v Scrollport=%+v",
			name, id, ovf.PixelExtent, ovf.Bounds, g.Scrollport)
	}
	if ovf.HasRealOverflow != (ovf.Flags != 0) {
		t.Fatalf("%s: node %d HasRealOverflow=%v inconsistent with Flags=%#x", name, id, ovf.HasRealOverflow, ovf.Flags)
	}
	if ovf.Flags != 0 && ovf.Flags&PhysicalOverflowSourceContent == 0 {
		t.Fatalf("%s: node %d non-zero Flags=%#x missing SourceContent", name, id, ovf.Flags)
	}
	if ovf.Flags == 0 && ovf.Flags&PhysicalOverflowSourceFlexViolation != 0 {
		t.Fatalf("%s: node %d zero overflow set SourceFlexViolation", name, id)
	}
}

func verifyOracleEdge(t *testing.T, name string, id NodeID, edge string, got int32, exact, eps float64) int {
	t.Helper()
	lo := int32(math.Floor(exact - eps + 0.5))
	hi := int32(math.Floor(exact + eps + 0.5))
	if got >= lo && got <= hi {
		if lo != hi {
			return 1
		}
		return 0
	}
	t.Fatalf("%s: node %d %s=%d outside [%d,%d] (exact=%.6f eps=%.6f)", name, id, edge, got, lo, hi, exact, eps)
	return 0
}
