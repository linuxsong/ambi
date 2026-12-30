package core

import (
	"slices"

	"github.com/linuxsong/ambi/internal/scene"
)

// eventGeometryNode projects a transparent host node (Component, Func,
// ErrorBoundary) to its first visual descendant, returning nil for empty hosts.
func eventGeometryNode(n *RenderNode) *RenderNode {
	if n == nil {
		return nil
	}
	if !n.isTransparentHost() {
		return n
	}
	return firstVisualChild(n)
}

// nodeVisualUnionBounds computes the union of live, visible, non-overlay visual
// descendant bounds in the same content coordinate space as n.
func nodeVisualUnionBounds(n *RenderNode) Rect {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
		return Rect{}
	}
	if !n.isTransparentHost() {
		if n.opacity <= 0 {
			return Rect{}
		}
		return n.bounds
	}
	var out Rect
	for _, ch := range n.children {
		r := nodeVisualUnionBounds(ch)
		if !r.Empty() {
			out = out.Union(r)
		}
	}
	return out
}

// nodeVisualUnionWindowRect computes the union of window-space visible rectangles
// across all live, visible, non-overlay visual roots of n, respecting scroll
// offsets and ancestor clips independently for each visual root.
func nodeVisualUnionWindowRect(tree *treeStore, n *RenderNode) Rect {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
		return Rect{}
	}
	if !n.isTransparentHost() {
		if n.opacity <= 0 {
			return Rect{}
		}
		return nodeWindowVisibleRect(tree, n)
	}
	var out Rect
	for _, ch := range n.children {
		r := nodeVisualUnionWindowRect(tree, ch)
		if !r.Empty() {
			out = out.Union(r)
		}
	}
	return out
}

func (w *Window) hitTest(pt Point) (NodeID, bool) {
	if w == nil || w.closed || w.pipeline == nil || w.pipeline.tree == nil || !isFinite(pt.X) || !isFinite(pt.Y) {
		return 0, false
	}
	n := hitTestTree(w.pipeline.tree, pt)
	if n == nil {
		return 0, false
	}
	return n.id, true
}

func hitTestTree(t *treeStore, pt Point) *RenderNode {
	if t == nil {
		return nil
	}
	scale := normalizeScale(t.presentedScale)
	escapeModal, escapeCloseBtn := activeFaultEscapeCloseNode(t)
	if escapeCloseBtn != nil && !nodeBlockedByOverlay(t, escapeModal) {
		if hit := hitTestNode(t, escapeCloseBtn, pt, newPhysEffectState(layerRootViewport(escapeCloseBtn), scale)); hit != nil {
			return hit
		}
	}
	for _, id := range slices.Backward(t.overlays) {
		ovNode := t.arena.resolve(id)
		if ovNode == nil || ovNode.flags&(flagDead|flagHidden) != 0 || nodeBlockedByOverlay(t, ovNode) {
			if id == t.activeModalID {
				return nil
			}
			continue
		}
		children := ovNode.children
		if ovNode == escapeModal && escapeCloseBtn != nil {
			children = overlayContentChildren(ovNode)
		}
		for _, ch := range slices.Backward(children) {
			if hit := hitTestNode(t, ch, pt, newPhysEffectState(ovNode.clipRect, scale)); hit != nil {
				return hit
			}
		}
		if id == t.activeModalID {
			return nil
		}
	}
	if activeModalNode(t) != nil {
		return nil
	}
	root := t.rootNode()
	return hitTestNode(t, root, pt, newPhysEffectState(layerRootViewport(root), scale))
}

func hitTestNode(t *treeStore, n *RenderNode, pt Point, phys physEffectState) *RenderNode {
	if n == nil || n.flags&(flagDead|flagHidden|flagIgnorePointer) != 0 || n.isOverlayHost() {
		return nil
	}
	// Prune using both subtree hitExtent and inherited parent clipRect so
	// viewport-outside points and clipped ancestor-outside points are rejected
	// without excluding a node's own border box or in-viewport overflow children.
	if !n.hitExtent.Contains(pt) || !n.clipRect.Contains(pt) {
		return nil
	}
	nextPhys, _, ok := phys.stepNode(n, nodeHasLiveMovingScale(n))
	if !ok {
		return nil
	}
	if es, er, effActive := nodeVisualEffect(n); effActive {
		pt, ok = unmapPointByEffect(n, es, er, pt)
		if !ok {
			return nil
		}
	}
	if len(n.children) > 0 && (n.flags&flagClips == 0 || hitInnerClip(n, pt)) {
		if hit := hitTestNodeChildren(t, n, pt, nextPhys); hit != nil {
			return hit
		}
	}
	if n.isTransparentHost() {
		return nil
	}
	if n.kind == kindTextLink {
		if n.cold != nil && n.cold.textLink != nil && pointInRects(n.cold.textLink.hits, pt) {
			return n
		}
		return nil
	}
	// Opacity(0) and flagDisabled nodes remain hit-testable and occlude siblings below.
	rs, _ := n.effectiveResolvedStyle()
	radii := resolvedRadii(rs, n.effectiveLayoutDir())
	if pointInRoundedRect(n.bounds, radii, pt) {
		return n
	}
	return nil
}

func hitTestNodeChildren(t *treeStore, n *RenderNode, pt Point, nextPhys physEffectState) *RenderNode {
	childPhys, ok := nextPhys.stepScroll(n)
	if !ok {
		return nil
	}
	if isPinnedRowActive(n) {
		return hitTestPinnedRow(t, n, pt, childPhys)
	}
	childPt := pt
	if n.flags&flagScrollable != 0 {
		if sc := n.scrollCold(); sc != nil {
			childPt = childPt.Add(sc.presentedScrollShift(childPhys.basePhys))
		}
	}
	for _, ch := range slices.Backward(n.children) {
		if hit := hitTestNode(t, ch, childPt, childPhys); hit != nil {
			return hit
		}
	}
	return nil
}

// pointInRoundedRect reports whether pt lies inside bounds rounded by CSS-normalized
// corner radii (TL, TR, BR, BL), testing all four corner boxes independently in
// float64 without midline splits.
func pointInRoundedRect(bounds Rect, radii [4]float32, pt Point) bool {
	if !bounds.Contains(pt) {
		return false
	}
	if !hasPositiveRadius(radii) {
		return true
	}
	nr := scene.NormalizeRadii(toSceneRect(bounds), radii)
	lx := float64(pt.X) - float64(bounds.X)
	ly := float64(pt.Y) - float64(bounds.Y)
	w := float64(bounds.Width)
	h := float64(bounds.Height)
	if r := float64(nr[0]); r > 0 && lx < r && ly < r {
		dx, dy := r-lx, r-ly
		if dx*dx+dy*dy > r*r {
			return false
		}
	}
	if r := float64(nr[1]); r > 0 && lx > w-r && ly < r {
		dx, dy := lx-(w-r), r-ly
		if dx*dx+dy*dy > r*r {
			return false
		}
	}
	if r := float64(nr[2]); r > 0 && lx > w-r && ly > h-r {
		dx, dy := lx-(w-r), ly-(h-r)
		if dx*dx+dy*dy > r*r {
			return false
		}
	}
	if r := float64(nr[3]); r > 0 && lx < r && ly > h-r {
		dx, dy := r-lx, ly-(h-r)
		if dx*dx+dy*dy > r*r {
			return false
		}
	}
	return true
}

func insideCornerEllipse(towardX, towardY, rx, ry float64) bool {
	if rx <= 0 || ry <= 0 || towardX <= 0 || towardY <= 0 {
		return true
	}
	nx, ny := towardX/rx, towardY/ry
	return nx*nx+ny*ny <= 1
}

// hitInnerClip matches Scene's PushClip / PushRoundedClip / PushInsetClip math
// (aligned with internal/gpu/pipeline.go:126-194): inner border ellipses keep
// outer corner centers fixed on n.bounds and shrink each semi-axis by the
// adjacent border width, evaluating all four corner boxes independently in float64.
func pointInInsetRoundedClip(outerBounds Rect, borderW, radii [4]float32, pt Point) bool {
	inner := paddingBoxRect(outerBounds, borderW)
	if !inner.Contains(pt) {
		return false
	}
	if !hasPositiveRadius(radii) {
		return true
	}
	if borderW == ([4]float32{}) {
		return pointInRoundedRect(inner, radii, pt)
	}
	outerRadii := scene.NormalizeRadii(toSceneRect(outerBounds), radii)
	top, right, bottom, left := float64(borderW[0]), float64(borderW[1]), float64(borderW[2]), float64(borderW[3])
	sx := float64(outerBounds.X) + left
	sy := float64(outerBounds.Y) + top
	ex := float64(outerBounds.X) + float64(outerBounds.Width) - right
	ey := float64(outerBounds.Y) + float64(outerBounds.Height) - bottom
	px, py := float64(pt.X), float64(pt.Y)
	r0, r1, r2, r3 := float64(outerRadii[0]), float64(outerRadii[1]), float64(outerRadii[2]), float64(outerRadii[3])

	rxTL, ryTL := r0-left, r0-top
	if !insideCornerEllipse(sx-px+rxTL, sy-py+ryTL, rxTL, ryTL) {
		return false
	}
	rxTR, ryTR := r1-right, r1-top
	if !insideCornerEllipse(px-ex+rxTR, sy-py+ryTR, rxTR, ryTR) {
		return false
	}
	rxBR, ryBR := r2-right, r2-bottom
	if !insideCornerEllipse(px-ex+rxBR, py-ey+ryBR, rxBR, ryBR) {
		return false
	}
	rxBL, ryBL := r3-left, r3-bottom
	return insideCornerEllipse(sx-px+rxBL, py-ey+ryBL, rxBL, ryBL)
}

func hitInnerClip(n *RenderNode, pt Point) bool {
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	return pointInInsetRoundedClip(n.bounds, resolvedBorderWidths(rs, dir), resolvedRadii(rs, dir), pt)
}
