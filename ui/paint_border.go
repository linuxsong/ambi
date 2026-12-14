package ui

import "github.com/linuxsong/ambi/internal/scene"

func uniformEdges(w [4]float32) bool {
	return w[0] == w[1] && w[0] == w[2] && w[0] == w[3]
}

func scaledEdges(w [4]float32, scale float32) [4]float32 {
	for i := range w {
		w[i] *= scale
	}
	return w
}

// paintEdgeBorder draws the fill and ring together, including when either
// is translucent. Uniform borders keep the original quad path.
func (b *builder) paintEdgeBorder(sc *scene.Scene, n *node, s *Style, fill Color, opacity float32) {
	if fill.A == 0 && s.borderC.A == 0 {
		return
	}
	k := n.zoom * b.scale
	sc.AddBorderQuad(scene.Quad{Bounds: b.phys(n.bounds), Radii: scene.ScaleRadii(s.radii, k),
		Fill: toSceneColor(fill, opacity), BorderColor: toSceneColor(s.borderC, opacity)}, scaledEdges(s.borderW, k))
}

// radiiFitBox reports whether four window-coordinate corner radii satisfy CSS
// corner-overlap on box without needing secondary scaling.
func radiiFitBox(r [4]float32, box Rect) bool {
	return r[0]+r[1] <= box.Width && r[2]+r[3] <= box.Width &&
		r[0]+r[3] <= box.Height && r[1]+r[2] <= box.Height
}

// clipInsideBorder applies the same concentric inner contour as the border fill,
// accounting for any additional insets (such as padding) between n.bounds and inner.
func (b *builder) clipInsideBorder(sc *scene.Scene, n *node, inner Rect) {
	outer := n.normalizedOuterRadii(&n.style)
	if outer == ([4]float32{}) || inner.Empty() {
		sc.PushClip(b.phys(inner))
		return
	}
	insets := [4]float32{
		max(0, inner.Y-n.bounds.Y),
		max(0, (n.bounds.X+n.bounds.Width)-(inner.X+inner.Width)),
		max(0, (n.bounds.Y+n.bounds.Height)-(inner.Y+inner.Height)),
		max(0, inner.X-n.bounds.X),
	}
	if insets == ([4]float32{}) {
		sc.PushRoundedClip(b.phys(inner), scene.ScaleRadii(outer, b.scale))
		return
	}
	sc.PushInsetClip(b.phys(inner), scene.ScaleRadii(outer, b.scale), scaledEdges(insets, b.scale))
}

// normalizedOuterRadii returns n's four outer corner radii in window
// coordinates (scaled by n.zoom and CSS-normalized against n.bounds).
func (n *node) normalizedOuterRadii(s *Style) [4]float32 {
	if s.radii == ([4]float32{}) {
		return [4]float32{}
	}
	return scene.NormalizeRadii(
		scene.Rect{W: n.bounds.Width, H: n.bounds.Height},
		scene.ScaleRadii(s.radii, n.zoom),
	)
}

// hitOuterRounded reports whether p lies within n's normalized rounded outer
// contour, using CSS four-corner-box evaluation so large asymmetric corners
// stay continuous across box midlines.
func (n *node) hitOuterRounded(p Point) bool {
	nr := n.normalizedOuterRadii(&n.style)
	if nr == ([4]float32{}) {
		return true
	}
	return pointInRoundedRect(p, n.bounds, nr)
}

// hitInnerRounded reports whether p lies within the inner contour of n's
// rounded border box (paddingBox clipped by the four corner ellipses).
func (n *node) hitInnerRounded(p Point) bool {
	return pointInRoundedInner(p, n.bounds, n.normalizedOuterRadii(&n.style), scaledEdges(n.style.borderW, n.zoom))
}

// pointInRoundedRect reports whether p lies inside r masked by the four
// already-normalized corner radii (top-left, top-right, bottom-right,
// bottom-left). All four corner boxes are tested independently (never via a
// midline pt < half split).
func pointInRoundedRect(p Point, r Rect, nr [4]float32) bool {
	if !r.Contains(p) {
		return false
	}
	px, py := float64(p.X-r.X), float64(p.Y-r.Y)
	w, h := float64(r.Width), float64(r.Height)
	if rad := float64(nr[0]); rad > 0 && px < rad && py < rad {
		dx, dy := rad-px, rad-py
		if dx*dx+dy*dy > rad*rad {
			return false
		}
	}
	if rad := float64(nr[1]); rad > 0 && px > w-rad && py < rad {
		dx, dy := px-(w-rad), rad-py
		if dx*dx+dy*dy > rad*rad {
			return false
		}
	}
	if rad := float64(nr[2]); rad > 0 && px > w-rad && py > h-rad {
		dx, dy := px-(w-rad), py-(h-rad)
		if dx*dx+dy*dy > rad*rad {
			return false
		}
	}
	if rad := float64(nr[3]); rad > 0 && px < rad && py > h-rad {
		dx, dy := rad-px, py-(h-rad)
		if dx*dx+dy*dy > rad*rad {
			return false
		}
	}
	return true
}

func inEllipseCorner(tx, ty, rx, ry float64) bool {
	if rx > 0 && ry > 0 && tx > 0 && ty > 0 {
		qx, qy := tx/rx, ty/ry
		return qx*qx+qy*qy <= 1
	}
	return true
}

// pointInRoundedInner reports whether p lies inside the inner border contour
// of outer with CSS-normalized corner radii nr and border widths w (top, right,
// bottom, left).
func pointInRoundedInner(p Point, outer Rect, nr [4]float32, w [4]float32) bool {
	px, py := float64(p.X-outer.X), float64(p.Y-outer.Y)
	startX, startY := float64(w[3]), float64(w[0])
	endX, endY := float64(outer.Width)-float64(w[1]), float64(outer.Height)-float64(w[2])
	if endX <= startX || endY <= startY {
		return false
	}
	if px < startX || px >= endX || py < startY || py >= endY {
		return false
	}
	if nr == ([4]float32{}) {
		return true
	}
	ow, oh := float64(outer.Width), float64(outer.Height)
	r0, r1, r2, r3 := float64(nr[0]), float64(nr[1]), float64(nr[2]), float64(nr[3])
	if !inEllipseCorner(r0-px, r0-py, r0-float64(w[3]), r0-float64(w[0])) {
		return false
	}
	if !inEllipseCorner(px-(ow-r1), r1-py, r1-float64(w[1]), r1-float64(w[0])) {
		return false
	}
	if !inEllipseCorner(px-(ow-r2), py-(oh-r2), r2-float64(w[1]), r2-float64(w[2])) {
		return false
	}
	if !inEllipseCorner(r3-px, py-(oh-r3), r3-float64(w[3]), r3-float64(w[2])) {
		return false
	}
	return true
}
