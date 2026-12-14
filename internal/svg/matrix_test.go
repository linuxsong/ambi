package svg

import (
	"image"
	"math"
	"testing"
)

func TestSVGSimilarityScaleAndDashPhase(t *testing.T) {
	for _, s := range []float64{1e-200, 1e-12, 1, 1e200} {
		m := matrix{0, s, s, 0, 0, 0}
		if scale, ok := m.uniformScale(); !ok || scale != s || m.isSingular() {
			t.Fatalf("reflected scale %g rejected", s)
		}
		if inv, ok := m.invert(); !ok || math.Abs(inv[1]*s-1) > 1e-14 {
			t.Fatalf("inverse for scale %g = %v, ok=%v", s, inv, ok)
		}
		m[2] = 0
		if _, ok := m.uniformScale(); ok || !m.isSingular() {
			t.Fatalf("singular matrix %v accepted", m)
		}
	}
	// A small vertical stretch must not change horizontal dash lengths.
	var g geometry
	g.moveTo(0, 0)
	g.lineTo(100000, 0)
	leaf := shapeLeaf{strokeWidth: 2, strokeDash: []float64{1000, 1000}}
	m := matrix{1, 0, 0, 1.00008, 0, 0}
	sh := strokeShape(&g, &leaf, m, image.Rect(0, -2, 100000, 2))
	if sh == nil || sh.Polygons() != 50 {
		t.Fatal("missing horizontal dashes")
	}
	if got := sh.Polygon(49)[0].X; math.Abs(got-98000) > 1e-6 {
		t.Fatalf("last dash starts at %g, want 98000", got)
	}
}

func TestSVGLocalStrokeGeometry(t *testing.T) {
	src := `<svg viewBox="0 0 64 64" fill="none" stroke="black">
  <path transform="translate(16 16) rotate(45)" stroke-width="16" stroke-linecap="square" d="M0 0L0 0"/>
  <path transform="translate(0 40) scale(50000 80000)" stroke-width=".00004" d="M0 0 Q.0005 .000125 .001 0"/>
</svg>`
	v, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	mask := v.RasterizeTemplate(64, 64, false)
	if mask == nil || mask.AlphaAt(25, 16).A == 0 || mask.AlphaAt(23, 23).A != 0 {
		t.Fatal("zero-length square cap did not rotate with the path")
	}
	if mask.AlphaAt(25, 45).A == 0 || mask.AlphaAt(25, 40).A != 0 {
		t.Fatal("high-zoom curve flattened to its chord")
	}
}
