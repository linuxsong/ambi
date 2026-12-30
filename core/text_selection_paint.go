package core

import (
	"math"
	"slices"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// --- Content coordinate geometry, clip checks, and continuous hit-testing ---

func nodeScrollShiftFromAncestors(t *treeStore, n *RenderNode, scale float32) Point {
	if t == nil || n == nil {
		return Point{}
	}
	s := normalizeScale(scale)
	var shift Point
	for cur := n.parentPtr; cur != nil && !cur.isOverlayHost(); cur = cur.parentPtr {
		if cur.flags&flagScrollable != 0 {
			if sc := cur.scrollCold(); sc != nil {
				shift = shift.Add(sc.presentedScrollShift(s))
			}
		}
	}
	return shift
}

func chainHasActivePinnedRow(chain []*RenderNode) bool {
	for i := 1; i < len(chain); i++ {
		if isPinnedRowActive(chain[i]) {
			return true
		}
	}
	return false
}

func textParticipantVisibleContentBox(t *treeStore, chain []*RenderNode, has25D bool, scale float32) (visBox, clipBox Rect, ok bool) {
	if len(chain) == 0 {
		return Rect{}, Rect{}, false
	}
	part := chain[0]
	partBox := part.bounds
	selfClips := part.flags&flagClips != 0
	if selfClips {
		rs, _ := part.effectiveResolvedStyle()
		partBox = paddingBoxRect(part.bounds, resolvedBorderWidths(rs, part.effectiveLayoutDir()))
	}
	if has25D || chainHasActivePinnedRow(chain) {
		clip, okClip := computeNodeLocalClip25D(t, chain, scale, nodeHasLiveMovingScale)
		if !okClip {
			return Rect{}, Rect{}, false
		}
		vis := partBox.Intersect(clip)
		if vis.Empty() {
			return Rect{}, Rect{}, false
		}
		if selfClips {
			clip = vis
		}
		return vis, clip, true
	}
	boundsWin, okBounds := nodeWindowBounds(t, part)
	if !okBounds {
		return Rect{}, Rect{}, false
	}
	clipWin := nodeWindowClipRect(t, part)
	visWin := boundsWin.Intersect(clipWin)
	if visWin.Empty() {
		return Rect{}, Rect{}, false
	}
	shift := nodeScrollShiftFromAncestors(t, part, scale)
	clip := shiftRect(clipWin, shift.X, shift.Y)
	vis := shiftRect(visWin, shift.X, shift.Y).Intersect(partBox)
	if vis.Empty() {
		return Rect{}, Rect{}, false
	}
	if selfClips {
		clip = vis
	}
	return vis, clip, true
}

func chainNeedsSegmentClip(chain []*RenderNode, has25D bool) bool {
	if has25D {
		return true
	}
	for _, cur := range chain {
		if cur.flags&flagClips == 0 {
			continue
		}
		rs, _ := cur.effectiveResolvedStyle()
		if hasPositiveRadius(resolvedRadii(rs, cur.effectiveLayoutDir())) {
			return true
		}
	}
	return false
}

func clipSegmentByNodeClip(n *RenderNode, ptA, ptB Point, t0, t1 float64) (float64, float64, bool) {
	if n.flags&flagClips == 0 {
		return t0, t1, true
	}
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	return clipSegmentToInsetRoundedRect(n.bounds, resolvedBorderWidths(rs, dir), resolvedRadii(rs, dir), ptA, ptB, t0, t1)
}

func mapSegmentByNodeEffect(n *RenderNode, ptA, ptB Point) (Point, Point, bool) {
	es, er, effActive := nodeVisualEffect(n)
	if !effActive {
		return ptA, ptB, true
	}
	var okA, okB bool
	ptA, okA = mapPointByEffect(n, es, er, ptA)
	ptB, okB = mapPointByEffect(n, es, er, ptB)
	return ptA, ptB, okA && okB
}

func collectPinnedBaseXFX(t *treeStore, chain []*RenderNode, scale float32, buf []float32) []float32 {
	var out []float32
	if len(chain) <= len(buf) {
		out = buf[:len(chain)]
	} else {
		out = make([]float32, len(chain))
	}
	s := normalizeScale(scale)
	var baseXFX float32
	for i, cur := range slices.Backward(chain) {
		out[i] = baseXFX
		if i == 0 {
			continue
		}
		if isPinnedRowActive(cur) {
			if m := computePinnedRowMetricsWithBaseX(t, cur, s, baseXFX); m.active {
				baseXFX = m.zoneNextXF(pinnedChildZone(cur, chain[i-1]))
			}
			continue
		}
		if cur.flags&flagScrollable != 0 {
			if sc := cur.scrollCold(); sc != nil {
				snapX, _ := sc.snappedPhysicalShift(s)
				baseXFX -= snapX
			}
		}
	}
	return out
}

func stepClipSegmentThroughPinnedRow(
	t *treeStore,
	row, child *RenderNode,
	scale, baseXFX float32,
	ptA, ptB Point,
	t0, t1 float64,
) (Point, Point, float64, float64, bool) {
	m := computePinnedRowMetricsWithBaseX(t, row, scale, baseXFX)
	if !m.active {
		return ptA, ptB, t0, t1, true
	}
	zone := pinnedChildZone(row, child)
	if zone == pinnedZoneCenter {
		if m.centerClipRight <= m.centerClipLeft {
			return Point{}, Point{}, 0, 0, false
		}
		dx := float64(ptB.X) - float64(ptA.X)
		var ok bool
		if t0, t1, ok = clipLinearLE(float64(m.centerClipLeft)-float64(ptA.X), -dx, t0, t1); !ok {
			return Point{}, Point{}, 0, 0, false
		}
		if t0, t1, ok = clipLinearLE(float64(ptA.X)-float64(m.centerClipRight), dx, t0, t1); !ok {
			return Point{}, Point{}, 0, 0, false
		}
		return ptA, ptB, t0, t1, true
	}
	dx := m.zoneLogicalDx(zone)
	ptA.X += dx
	ptB.X += dx
	return ptA, ptB, t0, t1, true
}

func clipLineSegmentByClips(t *treeStore, chain []*RenderNode, scale float32, left, right, y float32) (float32, float32, bool) {
	if len(chain) == 0 {
		return 0, 0, false
	}
	var baseXFXBuf [nodeChainStackCap]float32
	var baseXFX []float32
	if chainHasActivePinnedRow(chain) {
		baseXFX = collectPinnedBaseXFX(t, chain, scale, baseXFXBuf[:])
	}
	s := normalizeScale(scale)
	t0, t1 := 0.0, 1.0
	ptA := Point{X: left, Y: y}
	ptB := Point{X: right, Y: y}
	var ok bool
	for i, cur := range chain {
		if i > 0 && baseXFX != nil && isPinnedRowActive(cur) {
			ptA, ptB, t0, t1, ok = stepClipSegmentThroughPinnedRow(t, cur, chain[i-1], s, baseXFX[i], ptA, ptB, t0, t1)
			if !ok {
				return 0, 0, false
			}
		} else if i > 0 && cur.flags&flagScrollable != 0 {
			if sc := cur.scrollCold(); sc != nil {
				sh := sc.presentedScrollShift(s)
				ptA = ptA.Sub(sh)
				ptB = ptB.Sub(sh)
			}
		}
		if t0, t1, ok = clipSegmentByNodeClip(cur, ptA, ptB, t0, t1); !ok {
			return 0, 0, false
		}
		if ptA, ptB, ok = mapSegmentByNodeEffect(cur, ptA, ptB); !ok {
			return 0, 0, false
		}
	}
	vp := layerRootViewport(chain[len(chain)-1])
	if vp.Empty() {
		return 0, 0, false
	}
	if t0, t1, ok = clipSegmentToInsetRoundedRect(vp, [4]float32{}, [4]float32{}, ptA, ptB, t0, t1); !ok {
		return 0, 0, false
	}
	span := float64(right - left)
	return float32(float64(left) + t0*span), float32(float64(left) + t1*span), true
}

type insetRoundedBox struct {
	sx, sy, ex, ey float64
	rxTL, ryTL     float64
	rxTR, ryTR     float64
	rxBR, ryBR     float64
	rxBL, ryBL     float64
}

func makeInsetRoundedBox(outerBounds Rect, borderW, radii [4]float32) (insetRoundedBox, bool) {
	inner := paddingBoxRect(outerBounds, borderW)
	if inner.Empty() {
		return insetRoundedBox{}, false
	}
	outerRadii := scene.NormalizeRadii(toSceneRect(outerBounds), radii)
	top, right, bottom, left := float64(borderW[0]), float64(borderW[1]), float64(borderW[2]), float64(borderW[3])
	r0, r1, r2, r3 := float64(outerRadii[0]), float64(outerRadii[1]), float64(outerRadii[2]), float64(outerRadii[3])
	return insetRoundedBox{
		sx:   float64(outerBounds.X) + left,
		sy:   float64(outerBounds.Y) + top,
		ex:   float64(outerBounds.X) + float64(outerBounds.Width) - right,
		ey:   float64(outerBounds.Y) + float64(outerBounds.Height) - bottom,
		rxTL: r0 - left, ryTL: r0 - top,
		rxTR: r1 - right, ryTR: r1 - top,
		rxBR: r2 - right, ryBR: r2 - bottom,
		rxBL: r3 - left, ryBL: r3 - bottom,
	}, true
}

func clipSegmentToInsetRoundedRect(outerBounds Rect, borderW, radii [4]float32, a, b Point, t0, t1 float64) (float64, float64, bool) {
	box, ok := makeInsetRoundedBox(outerBounds, borderW, radii)
	if !ok {
		return 0, 0, false
	}
	if a.Y == b.Y {
		return clipHorizontalSegmentToInsetRounded(box, float64(a.X), float64(b.X), float64(a.Y), t0, t1)
	}
	return clipGeneralSegmentToInsetRounded(box, float64(a.X), float64(a.Y), float64(b.X), float64(b.Y), t0, t1)
}

func cornerHorizontalInset(distFromCornerCenter, rx, ry float64) float64 {
	if rx <= 0 || ry <= 0 || distFromCornerCenter <= 0 {
		return 0
	}
	u := distFromCornerCenter / ry
	if u >= 1 {
		return rx
	}
	return rx * (1 - math.Sqrt(1-u*u))
}

func clipHorizontalSegmentToInsetRounded(box insetRoundedBox, ax, bx, y, t0, t1 float64) (float64, float64, bool) {
	if y < box.sy || y > box.ey {
		return 0, 0, false
	}
	minX := box.sx + max(
		cornerHorizontalInset(box.sy+box.ryTL-y, box.rxTL, box.ryTL),
		cornerHorizontalInset(y-(box.ey-box.ryBL), box.rxBL, box.ryBL),
	)
	maxX := box.ex - max(
		cornerHorizontalInset(box.sy+box.ryTR-y, box.rxTR, box.ryTR),
		cornerHorizontalInset(y-(box.ey-box.ryBR), box.rxBR, box.ryBR),
	)
	if minX > maxX {
		return 0, 0, false
	}
	dx := bx - ax
	if dx == 0 {
		return t0, t1, ax >= minX && ax <= maxX
	}
	if dx > 0 {
		t0 = max(t0, (minX-ax)/dx)
		t1 = min(t1, (maxX-ax)/dx)
	} else {
		t0 = max(t0, (maxX-ax)/dx)
		t1 = min(t1, (minX-ax)/dx)
	}
	return t0, t1, t0 <= t1
}

func clipLinearLE(a0, da, lo, hi float64) (float64, float64, bool) {
	if da == 0 {
		return lo, hi, a0 <= 0
	}
	root := -a0 / da
	if da > 0 {
		hi = min(hi, root)
	} else {
		lo = max(lo, root)
	}
	return lo, hi, lo <= hi
}

func clipLinearPositive(c0, dc, lo, hi float64) (float64, float64, bool) {
	if dc == 0 {
		return lo, hi, c0 > 0
	}
	root := -c0 / dc
	if dc > 0 {
		lo = max(lo, root)
	} else {
		hi = min(hi, root)
	}
	return lo, hi, lo < hi
}

func excludeCornerSubinterval(t0, t1, q0, q1 float64) (float64, float64, bool) {
	if q0 <= t0 && q1 >= t1 {
		return 0, 0, false
	}
	if q0 <= t0 {
		return q1, t1, q1 <= t1
	}
	return t0, q0, t0 <= q0
}

func clipSegmentToCornerQuadrant(ax, ay, dx, dy, cx, cy, rx, ry, signX, signY, t0, t1 float64) (float64, float64, bool) {
	if rx <= 0 || ry <= 0 {
		return t0, t1, true
	}
	if t0 == t1 {
		u := signX * (ax + t0*dx - cx) / rx
		v := signY * (ay + t0*dy - cy) / ry
		if u > 0 && v > 0 && u*u+v*v > 1 {
			return 0, 0, false
		}
		return t0, t1, true
	}
	q0, q1, ok := clipLinearPositive(signX*(ax-cx), signX*dx, t0, t1)
	if !ok {
		return t0, t1, true
	}
	q0, q1, ok = clipLinearPositive(signY*(ay-cy), signY*dy, q0, q1)
	if !ok {
		return t0, t1, true
	}
	span := q1 - q0
	uq := signX * (ax + q0*dx - cx) / rx
	vq := signY * (ay + q0*dy - cy) / ry
	duw := signX * (dx * span) / rx
	dvw := signY * (dy * span) / ry
	qa := duw*duw + dvw*dvw
	if qa == 0 {
		if uq*uq+vq*vq > 1 {
			return excludeCornerSubinterval(t0, t1, q0, q1)
		}
		return t0, t1, true
	}
	qb := uq*duw + vq*dvw
	qc := uq*uq + vq*vq - 1
	disc := qb*qb - qa*qc
	if disc < 0 {
		return excludeCornerSubinterval(t0, t1, q0, q1)
	}
	sq := math.Sqrt(disc)
	w0, w1 := (-qb-sq)/qa, (-qb+sq)/qa
	if w1 < 0 || w0 > 1 {
		return excludeCornerSubinterval(t0, t1, q0, q1)
	}
	if q0 <= t0 && w0 > 0 {
		t0 = max(t0, q0+w0*span)
	}
	if q1 >= t1 && w1 < 1 {
		t1 = min(t1, q0+w1*span)
	}
	return t0, t1, t0 <= t1
}

func clipGeneralSegmentToInsetRounded(box insetRoundedBox, ax, ay, bx, by, t0, t1 float64) (float64, float64, bool) {
	dx, dy := bx-ax, by-ay
	var ok bool
	if t0, t1, ok = clipLinearLE(box.sx-ax, -dx, t0, t1); !ok {
		return 0, 0, false
	}
	if t0, t1, ok = clipLinearLE(ax-box.ex, dx, t0, t1); !ok {
		return 0, 0, false
	}
	if t0, t1, ok = clipLinearLE(box.sy-ay, -dy, t0, t1); !ok {
		return 0, 0, false
	}
	if t0, t1, ok = clipLinearLE(ay-box.ey, dy, t0, t1); !ok {
		return 0, 0, false
	}
	if t0, t1, ok = clipSegmentToCornerQuadrant(ax, ay, dx, dy, box.sx+box.rxTL, box.sy+box.ryTL, box.rxTL, box.ryTL, -1, -1, t0, t1); !ok {
		return 0, 0, false
	}
	if t0, t1, ok = clipSegmentToCornerQuadrant(ax, ay, dx, dy, box.ex-box.rxTR, box.sy+box.ryTR, box.rxTR, box.ryTR, 1, -1, t0, t1); !ok {
		return 0, 0, false
	}
	if t0, t1, ok = clipSegmentToCornerQuadrant(ax, ay, dx, dy, box.ex-box.rxBR, box.ey-box.ryBR, box.rxBR, box.ryBR, 1, 1, t0, t1); !ok {
		return 0, 0, false
	}
	return clipSegmentToCornerQuadrant(ax, ay, dx, dy, box.sx+box.rxBL, box.ey-box.ryBL, box.rxBL, box.ryBL, -1, 1, t0, t1)
}

func clampFloat32(v, lo, hi float32) float32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func textSelectionLineRectsInContentCoords(n *RenderNode, sa, sb int, scale float32, dst []Rect) []Rect {
	if n == nil || n.cold == nil || n.cold.text == nil || sa >= sb {
		return dst
	}
	tc := n.cold.text
	if tc.para == nil || tc.redacted {
		return dst
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	var extBuf [8]text.Extent
	for li := range tc.para.Lines {
		line := &tc.para.Lines[li]
		if line.End <= sa || line.Start >= sb {
			continue
		}
		ls := max(sa, line.Start)
		le := min(sb, line.End)
		if ls >= le {
			continue
		}
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		exts := line.AppendRangeExtents(extBuf[:0], ls, le)
		for _, ex := range exts {
			w := (ex.Right - ex.Left) * invScale
			if w <= 0 || lineH <= 0 {
				continue
			}
			dst = append(dst, Rect{
				X:      originX + ex.Left*invScale,
				Y:      lineTop,
				Width:  w,
				Height: lineH,
			})
		}
	}
	return dst
}

type textLineHitResult struct {
	node        *RenderNode
	offset      int
	affinity    text.Affinity
	softLineEnd bool
	found       bool
}

func clipLineBoxToVisible(
	t *treeStore,
	originX, lineTop, lineW, lineH float32,
	clipContentBox Rect,
	chain []*RenderNode,
	needSegmentClip bool,
	directHit bool,
	contentPtY float32,
	scale float32,
) (visLeft, visRight, clipLeft, clipRight, visTop, visBottom float32, ok bool) {
	if lineH <= 0 {
		return 0, 0, 0, 0, 0, 0, false
	}
	visTop = max(lineTop, clipContentBox.Y)
	visBottom = min(lineTop+lineH, clipContentBox.Y+clipContentBox.Height)
	if visTop >= visBottom {
		return 0, 0, 0, 0, 0, 0, false
	}
	clipLeft, clipRight = clipContentBox.X, clipContentBox.X+clipContentBox.Width
	if needSegmentClip {
		sampleY := (visTop + visBottom) * 0.5
		if directHit && contentPtY >= visTop && contentPtY <= visBottom {
			sampleY = contentPtY
		}
		clipLeft, clipRight, ok = clipLineSegmentByClips(t, chain, scale, clipLeft, clipRight, sampleY)
		if !ok {
			return 0, 0, 0, 0, 0, 0, false
		}
	}
	if lineW > 0 {
		visLeft = max(originX, clipLeft)
		visRight = min(originX+lineW, clipRight)
		if visLeft >= visRight {
			return 0, 0, 0, 0, 0, 0, false
		}
	} else {
		if originX < clipLeft || originX > clipRight {
			return 0, 0, 0, 0, 0, 0, false
		}
		visLeft, visRight = originX, originX
	}
	return visLeft, visRight, clipLeft, clipRight, visTop, visBottom, true
}

func hitTestTextNodeLines(
	p *framePipeline,
	n *RenderNode,
	chain []*RenderNode,
	needSegmentClip bool,
	directHit bool,
	contentPt Point,
	visContentBox, clipContentBox Rect,
	scale float32,
) (offset int, affinity text.Affinity, softLineEnd bool, dy, dx float32, clampedPt Point, ok bool) {
	if n == nil || n.cold == nil || n.cold.text == nil || n.cold.text.redacted {
		return 0, text.AffinityStrong, false, 0, 0, Point{}, false
	}
	tc := n.cold.text
	if tc.para == nil {
		p.ensureTextParagraphForBounds(n, scale)
	}
	para := tc.para
	if para == nil {
		return 0, text.AffinityStrong, false, 0, 0, Point{}, false
	}
	var t *treeStore
	if p != nil {
		t = p.tree
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	if len(para.Lines) == 0 {
		visLeft, visRight := visContentBox.X, visContentBox.X+visContentBox.Width
		visTop, visBottom := visContentBox.Y, visContentBox.Y+visContentBox.Height
		if needSegmentClip {
			sampleY := (visTop + visBottom) * 0.5
			if directHit && contentPt.Y >= visTop && contentPt.Y <= visBottom {
				sampleY = contentPt.Y
			}
			var okSeg bool
			visLeft, visRight, okSeg = clipLineSegmentByClips(t, chain, scale, visLeft, visRight, sampleY)
			if !okSeg {
				return 0, text.AffinityStrong, false, 0, 0, Point{}, false
			}
		}
		dy = axisDist(contentPt.Y, visTop, visBottom)
		dx = axisDist(contentPt.X, visLeft, visRight)
		clamped := Point{
			X: clampFloat32(contentPt.X, visLeft, visRight),
			Y: clampFloat32(contentPt.Y, visTop, visBottom),
		}
		return 0, text.AffinityStrong, false, dy, dx, clamped, true
	}
	bestDY := float32(math.Inf(1))
	bestDX := float32(math.Inf(1))
	bestLineIdx := -1
	var bestOriginX, bestVisLeft, bestVisRight, bestClipLeft, bestClipRight, bestVisTop, bestVisBottom float32
	for li := range para.Lines {
		line := &para.Lines[li]
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		lineW := line.Width * invScale
		visLeft, visRight, clipLeft, clipRight, visTop, visBottom, okLine := clipLineBoxToVisible(t, originX, lineTop, lineW, lineH, clipContentBox, chain, needSegmentClip, directHit, contentPt.Y, scale)
		if !okLine {
			continue
		}
		curDY := axisDist(contentPt.Y, visTop, visBottom)
		curDX := axisDist(contentPt.X, visLeft, visRight)
		if curDY < bestDY || (curDY == bestDY && curDX < bestDX) {
			bestDY = curDY
			bestDX = curDX
			bestLineIdx = li
			bestOriginX = originX
			bestVisLeft = visLeft
			bestVisRight = visRight
			bestClipLeft = clipLeft
			bestClipRight = clipRight
			bestVisTop = visTop
			bestVisBottom = visBottom
		}
	}
	if bestLineIdx < 0 {
		return 0, text.AffinityStrong, false, 0, 0, Point{}, false
	}
	line := &para.Lines[bestLineIdx]
	clampedX := clampFloat32(contentPt.X, bestVisLeft, bestVisRight)
	clampedY := clampFloat32(contentPt.Y, bestVisTop, bestVisBottom)
	hitX := clampFloat32(contentPt.X, bestClipLeft, bestClipRight)
	lineLocalPhysX := (hitX - bestOriginX) * scale
	off, aff := line.IndexAtX(lineLocalPhysX)
	aff, softLineEnd = normalizeSoftWrapLineEnd(para, bestLineIdx, off, aff)
	return off, aff, softLineEnd, bestDY, bestDX, Point{X: clampedX, Y: clampedY}, true
}

// normalizeSoftWrapLineEnd classifies whether (lineIdx, off, aff) lands at a
// soft-wrapped line end (nextLine.Start == line.End). When the final grapheme
// follows the paragraph direction (Before and Strong share the same X), Strong
// is normalized to Before. When a mixed-BiDi final grapheme opposes paragraph
// direction (Before X != Strong X), Strong is preserved so CaretXAffinity stays
// at the clicked outer edge while softLineEnd=true keeps ownership on lineIdx.
func normalizeSoftWrapLineEnd(para *text.Paragraph, lineIdx, off int, aff text.Affinity) (text.Affinity, bool) {
	if para == nil || lineIdx < 0 || lineIdx+1 >= len(para.Lines) {
		return aff, false
	}
	line := &para.Lines[lineIdx]
	if off != line.End || para.Lines[lineIdx+1].Start != line.End {
		return aff, false
	}
	if aff == text.AffinityStrong &&
		line.CaretXAffinity(line.End, text.AffinityBefore) == line.CaretXAffinity(line.End, text.AffinityStrong) {
		return text.AffinityBefore, true
	}
	return aff, true
}

func axisDist(v, lo, hi float32) float32 {
	if v < lo {
		return lo - v
	}
	if v > hi {
		return v - hi
	}
	return 0
}

func tryDirectHitTextParticipant(
	p *framePipeline,
	part *RenderNode,
	chain []*RenderNode,
	has25D, hasXf bool,
	winPos Point,
	scale float32,
	requireInLineBox, skipBoundsCheck bool,
) (textLineHitResult, bool) {
	if len(chain) == 0 || !layerRootViewport(chain[len(chain)-1]).Contains(winPos) {
		return textLineHitResult{}, false
	}
	t := p.tree
	contentPt, okPt := mapWindowPointToNode(t, part, winPos, true)
	if !okPt {
		return textLineHitResult{}, false
	}
	if !skipBoundsCheck {
		rs, _ := part.effectiveResolvedStyle()
		radii := resolvedRadii(rs, part.effectiveLayoutDir())
		if !pointInRoundedRect(part.bounds, radii, contentPt) {
			return textLineHitResult{}, false
		}
	}
	visContent, clipContent, okVis := textParticipantVisibleContentBox(t, chain, hasXf, scale)
	if !okVis {
		return textLineHitResult{}, false
	}
	needSegClip := chainNeedsSegmentClip(chain, has25D)
	off, aff, softEnd, dy, dx, _, ok := hitTestTextNodeLines(p, part, chain, needSegClip, true, contentPt, visContent, clipContent, scale)
	if !ok {
		return textLineHitResult{}, false
	}
	if requireInLineBox && (dy != 0 || dx != 0) {
		return textLineHitResult{}, false
	}
	return textLineHitResult{node: part, offset: off, affinity: aff, softLineEnd: softEnd, found: true}, true
}

func projectParticipantNearestLine(
	p *framePipeline,
	part *RenderNode,
	chain []*RenderNode,
	has25D, hasXf bool,
	winPos Point,
	scale float32,
) (res textLineHitResult, dy, dx float32, ok bool) {
	t := p.tree
	visContent, clipContent, okVis := textParticipantVisibleContentBox(t, chain, hasXf, scale)
	if !okVis {
		return textLineHitResult{}, 0, 0, false
	}
	var contentPt Point
	if hasXf {
		var okPt bool
		contentPt, okPt = windowToNodeHitPoint(t, part, winPos)
		if !okPt {
			return textLineHitResult{}, 0, 0, false
		}
	} else {
		contentPt = winPos.Add(nodeScrollShiftFromAncestors(t, part, scale))
	}
	needSegClip := chainNeedsSegmentClip(chain, has25D)
	off, aff, softEnd, dy, dx, clampedPt, okLine := hitTestTextNodeLines(p, part, chain, needSegClip, false, contentPt, visContent, clipContent, scale)
	if !okLine {
		return textLineHitResult{}, 0, 0, false
	}
	if hasXf {
		winClamped, okProj := computeNodeSameLayerAffine2D(t, chain, scale).apply(clampedPt)
		if !okProj {
			return textLineHitResult{}, 0, 0, false
		}
		dy = float32(math.Abs(float64(winPos.Y - winClamped.Y)))
		dx = float32(math.Abs(float64(winPos.X - winClamped.X)))
	}
	return textLineHitResult{node: part, offset: off, affinity: aff, softLineEnd: softEnd, found: true}, dy, dx, true
}

func (p *framePipeline) hitTestScopeParticipantsPass2(parts []*RenderNode, winPos Point, scale float32) textLineHitResult {
	var chainBuf [nodeChainStackCap]*RenderNode
	bestDY := float32(math.Inf(1))
	bestDX := float32(math.Inf(1))
	var best textLineHitResult
	for _, part := range parts {
		chain, has25D := appendSameLayerChain(chainBuf[:0], part)
		hasXf := has25D || chainHasActivePinnedRow(chain)
		res, dy, dx, ok := projectParticipantNearestLine(p, part, chain, has25D, hasXf, winPos, scale)
		if !ok {
			continue
		}
		if !best.found || dy < bestDY || (dy == bestDY && dx < bestDX) {
			bestDY = dy
			bestDX = dx
			best = res
		}
	}
	return best
}

func (p *framePipeline) hitTestScopeParticipants(scopeRoot *RenderNode, winPos Point) textLineHitResult {
	if p == nil || p.tree == nil || scopeRoot == nil || !isFinite(winPos.X) || !isFinite(winPos.Y) {
		return textLineHitResult{}
	}
	var partBuf [selectionParticipantsInlineCap]*RenderNode
	parts := collectScopeParticipants(p.tree, scopeRoot, partBuf[:0])
	return p.hitTestScopeParticipantsWithParts(scopeRoot, parts, winPos)
}

func (p *framePipeline) hitTestScopeParticipantsWithParts(scopeRoot *RenderNode, parts []*RenderNode, winPos Point) textLineHitResult {
	if p == nil || p.tree == nil || scopeRoot == nil || len(parts) == 0 || !isFinite(winPos.X) || !isFinite(winPos.Y) {
		return textLineHitResult{}
	}
	t := p.tree
	scale := normalizeScale(t.presentedScale)

	// Pass 1A: visual topmost direct hit via hitTestTree (covers overlays, PinnedRow
	// End->Start->Center + centerClip, 2.5D, scroll, and textLink.hits).
	var chainBuf [nodeChainStackCap]*RenderNode
	rawHit := hitTestTree(t, winPos)
	fromLink := rawHit != nil && rawHit.kind == kindTextLink
	if fromLink {
		rawHit = rawHit.parentPtr
	}
	if rawHit != nil && rawHit.kind == kindText && slices.Contains(parts, rawHit) {
		chain, has25D := appendSameLayerChain(chainBuf[:0], rawHit)
		hasXf := has25D || chainHasActivePinnedRow(chain)
		if res, ok := tryDirectHitTextParticipant(p, rawHit, chain, has25D, hasXf, winPos, scale, false, fromLink); ok {
			return res
		}
		// Never fall through to Pass 1B and hit a covered participant beneath a topmost
		// text participant (e.g. click in its self-clipping border band); project onto
		// rawHit's own nearest visible line first, falling back to Pass 2 only if empty.
		if res, _, _, ok := projectParticipantNearestLine(p, rawHit, chain, has25D, hasXf, winPos, scale); ok {
			return res
		}
		return p.hitTestScopeParticipantsPass2(parts, winPos, scale)
	}

	// Pass 1B: fallback direct hit in reverse paint order when an intervening
	// SelectionExcluded/plain Div overlays a visible text line (e.g. tall rounded
	// corner text); requires exact clipped line-box containment (dy == 0 && dx == 0).
	for _, part := range slices.Backward(parts) {
		chain, has25D := appendSameLayerChain(chainBuf[:0], part)
		hasXf := has25D || chainHasActivePinnedRow(chain)
		if res, ok := tryDirectHitTextParticipant(p, part, chain, has25D, hasXf, winPos, scale, true, false); ok {
			return res
		}
	}

	// Pass 2: continuous nearest visible line projection across gaps and margins.
	return p.hitTestScopeParticipantsPass2(parts, winPos, scale)
}

// --- Soft-line geometry for semantic scroll reveal and keyboard navigation ---

func textSoftLineIndexForOffset(para *text.Paragraph, offset int, affinity text.Affinity, softLineEnd bool) int {
	if para == nil || len(para.Lines) == 0 {
		return -1
	}
	for i := range para.Lines {
		line := &para.Lines[i]
		if offset < line.Start || offset < line.End {
			return i
		}
		if offset == line.End {
			isHardBreakEnd := i+1 < len(para.Lines) && para.Lines[i+1].Start > line.End
			if isHardBreakEnd || affinity == text.AffinityBefore || softLineEnd || i == len(para.Lines)-1 {
				return i
			}
		}
	}
	return len(para.Lines) - 1
}

func (p *framePipeline) textOffsetLineRectInContentCoords(
	n *RenderNode,
	offset int,
	affinity text.Affinity,
	softLineEnd bool,
	scale float32,
) (Rect, bool) {
	if p == nil || n == nil || n.kind != kindText || n.cold == nil || n.cold.text == nil {
		return Rect{}, false
	}
	tc := n.cold.text
	if tc.redacted {
		return Rect{}, false
	}
	scale = normalizeScale(scale)
	invScale := 1 / scale
	p.ensureTextParagraphForBounds(n, scale)
	contentX, contentY, availW := textContentBox(n)
	if tc.para == nil || len(tc.para.Lines) == 0 {
		lineH := fallbackEmptyTextLineHeight(p, n, tc, scale)
		return Rect{X: contentX, Y: contentY, Width: 0, Height: lineH}, true
	}
	offset = max(0, min(offset, len(tc.content)))
	li := textSoftLineIndexForOffset(tc.para, offset, affinity, softLineEnd)
	line := &tc.para.Lines[li]
	originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
	cx := line.CaretXAffinity(offset, affinity) * invScale
	if lineH <= 0 {
		lineH = fallbackEmptyTextLineHeight(p, n, tc, scale)
	}
	return Rect{X: originX + cx, Y: lineTop, Width: 0, Height: lineH}, true
}

func fallbackEmptyTextLineHeight(p *framePipeline, n *RenderNode, tc *textCold, scale float32) float32 {
	env := p.textLayoutEnv(tc.textScaleFixed)
	if tc.lineHeight > 0 && isFinite(tc.lineHeight) && tc.fontSize > 0 && isFinite(tc.fontSize) {
		return effectiveNodeFontSize(tc.fontSize, env) * tc.lineHeight
	}
	if p != nil && p.fonts != nil {
		rtl := n.effectiveLayoutDir() == LayoutDirectionRightToLeft
		m := p.fonts.Metrics(tc.buildTextStyle(scale, rtl, env))
		if m.LineHeight > 0 {
			return m.LineHeight / normalizeScale(scale)
		}
	}
	if n.bounds.Height > 0 {
		return n.bounds.Height
	}
	if tc.fontSize > 0 && isFinite(tc.fontSize) {
		return effectiveNodeFontSize(tc.fontSize, env)
	}
	return defaultFontSize
}

func (p *framePipeline) readOnlyLineEdge(n *RenderNode, off int, aff text.Affinity, softLineEnd, end bool) (int, text.Affinity, bool) {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	if tc.para == nil || len(tc.para.Lines) == 0 {
		if end {
			return len(tc.content), text.AffinityStrong, false
		}
		return 0, text.AffinityStrong, false
	}
	li := textSoftLineIndexForOffset(tc.para, max(0, min(off, len(tc.content))), aff, softLineEnd)
	line := &tc.para.Lines[li]
	if end {
		if li+1 < len(tc.para.Lines) && tc.para.Lines[li+1].Start == line.End {
			endAff, softEnd := normalizeSoftWrapLineEnd(tc.para, li, line.End, text.AffinityStrong)
			return line.End, endAff, softEnd
		}
		return line.End, text.AffinityStrong, false
	}
	return line.Start, text.AffinityStrong, false
}

func readOnlyFlowXShift(t *treeStore, n *RenderNode) float32 {
	if t == nil || n == nil {
		return 0
	}
	return shiftRectToWindowCoords(t, n, n.bounds).X - n.bounds.X
}

func (p *framePipeline) readOnlyCaretFlowX(n *RenderNode, off int, aff text.Affinity, softLineEnd bool) float32 {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	contentX, contentY, availW := textContentBox(n)
	caretContentX := contentX
	if tc.para != nil && len(tc.para.Lines) > 0 {
		invScale := 1 / scale
		li := textSoftLineIndexForOffset(tc.para, max(0, min(off, len(tc.content))), aff, softLineEnd)
		line := &tc.para.Lines[li]
		originX, _, _, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		caretContentX = originX + line.CaretXAffinity(off, aff)*invScale
	}
	return caretContentX + readOnlyFlowXShift(p.tree, n)
}

func (p *framePipeline) readOnlyLineOffsetAtFlowX(n *RenderNode, lineIdx int, goalFlowX float32) (int, text.Affinity, bool) {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	if tc.para == nil || lineIdx < 0 || lineIdx >= len(tc.para.Lines) {
		return 0, text.AffinityStrong, false
	}
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	goalContentX := goalFlowX - readOnlyFlowXShift(p.tree, n)
	line := &tc.para.Lines[lineIdx]
	originX, _, _, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
	off, aff := line.IndexAtX((goalContentX - originX) * scale)
	aff, softEnd := normalizeSoftWrapLineEnd(tc.para, lineIdx, off, aff)
	return off, aff, softEnd
}

func (p *framePipeline) stepReadOnlyVerticalLine(
	parts []*RenderNode,
	idx, off int,
	aff text.Affinity,
	softLineEnd bool,
	goalFlowX float32,
	dir int,
) (int, int, text.Affinity, bool) {
	scale := normalizeScale(p.tree.presentedScale)
	cur := parts[idx]
	p.ensureTextParagraphForBounds(cur, scale)
	tc := cur.cold.text
	if tc.para != nil && len(tc.para.Lines) > 0 {
		li := textSoftLineIndexForOffset(tc.para, max(0, min(off, len(tc.content))), aff, softLineEnd)
		nextLine := li + dir
		if nextLine >= 0 && nextLine < len(tc.para.Lines) {
			nextOff, nextAff, nextSoftEnd := p.readOnlyLineOffsetAtFlowX(cur, nextLine, goalFlowX)
			return idx, nextOff, nextAff, nextSoftEnd
		}
	}
	nextIdx := nextNonEmptySelectionParticipant(parts, idx, dir)
	if nextIdx < 0 {
		if dir < 0 {
			return idx, 0, text.AffinityStrong, false
		}
		return idx, len(tc.content), text.AffinityStrong, false
	}
	target := parts[nextIdx]
	p.ensureTextParagraphForBounds(target, scale)
	targetTC := target.cold.text
	if targetTC.para == nil || len(targetTC.para.Lines) == 0 {
		return nextIdx, 0, text.AffinityStrong, false
	}
	lineIdx := 0
	if dir < 0 {
		lineIdx = len(targetTC.para.Lines) - 1
	}
	nextOff, nextAff, nextSoftEnd := p.readOnlyLineOffsetAtFlowX(target, lineIdx, goalFlowX)
	return nextIdx, nextOff, nextAff, nextSoftEnd
}
