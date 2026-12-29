package core

import (
	"math"
	"slices"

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

func pointInNodeRoundedAndClips(t *treeStore, target *RenderNode, winPos Point, scale float32) (contentPt Point, inside bool) {
	if t == nil || target == nil {
		return Point{}, false
	}
	var chainBuf [nodeChainStackCap]*RenderNode
	path, has25D := appendSameLayerChain(chainBuf[:0], target)
	if len(path) == 0 {
		return Point{}, false
	}
	if has25D {
		return pointInNodeRoundedAndClips25D(path, winPos, scale)
	}
	s := normalizeScale(scale)
	curPt := winPos
	for _, cur := range slices.Backward(path) {
		if cur != target {
			if cur.flags&flagClips != 0 && !hitInnerClip(cur, curPt) {
				return Point{}, false
			}
			if cur.flags&flagScrollable != 0 {
				if sc := cur.scrollCold(); sc != nil {
					curPt = curPt.Add(sc.presentedScrollShift(s))
				}
			}
			continue
		}
		rs, _ := cur.effectiveResolvedStyle()
		radii := resolvedRadii(rs, cur.effectiveLayoutDir())
		if !pointInRoundedRect(cur.bounds, radii, curPt) {
			return curPt, false
		}
		return curPt, true
	}
	return curPt, false
}

func pointInNodeRoundedAndClips25D(path []*RenderNode, winPos Point, scale float32) (Point, bool) {
	top := path[len(path)-1]
	phys := newPhysEffectState(layerRootViewport(top), scale)
	curPt := winPos
	for i, cur := range slices.Backward(path) {
		es, er, effActive := nodeVisualEffect(cur)
		var ok bool
		phys, _, ok = phys.stepNode(cur, nodeHasLiveMovingScale(cur))
		if !ok || (effActive && cur.hitExtent.Empty()) {
			return Point{}, false
		}
		if effActive {
			curPt, ok = unmapPointByEffect(cur, es, er, curPt)
			if !ok {
				return Point{}, false
			}
		}
		if i == 0 {
			break
		}
		if cur.flags&flagClips != 0 && !hitInnerClip(cur, curPt) {
			return Point{}, false
		}
		phys, ok = phys.stepScroll(cur)
		if !ok {
			return Point{}, false
		}
		if cur.flags&flagScrollable != 0 {
			if sc := cur.scrollCold(); sc != nil {
				curPt = curPt.Add(sc.presentedScrollShift(phys.basePhys))
			}
		}
	}
	target := path[0]
	rs, _ := target.effectiveResolvedStyle()
	radii := resolvedRadii(rs, target.effectiveLayoutDir())
	if !pointInRoundedRect(target.bounds, radii, curPt) {
		return curPt, false
	}
	return curPt, true
}

func textParticipantVisibleContentBox(t *treeStore, part *RenderNode, scale float32) (Rect, bool, bool) {
	var chainBuf [nodeChainStackCap]*RenderNode
	chain, has25D := appendSameLayerChain(chainBuf[:0], part)
	if len(chain) == 0 {
		return Rect{}, false, false
	}
	if has25D {
		clip, okClip := computeNodeLocalClip25D(chain, scale, nodeHasLiveMovingScale)
		if !okClip {
			return Rect{}, true, false
		}
		vis := part.bounds.Intersect(clip)
		if vis.Empty() {
			return Rect{}, true, false
		}
		return vis, true, true
	}
	visWin := nodeWindowVisibleRect(t, part)
	if visWin.Empty() {
		return Rect{}, false, false
	}
	shift := nodeScrollShiftFromAncestors(t, part, scale)
	return shiftRect(visWin, shift.X, shift.Y), false, true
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

func hitTestTextNodeLines(
	p *framePipeline,
	n *RenderNode,
	contentPt Point,
	visContentBox Rect,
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
	scale = normalizeScale(scale)
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	if len(para.Lines) == 0 {
		dy = axisDist(contentPt.Y, visContentBox.Y, visContentBox.Y+visContentBox.Height)
		dx = axisDist(contentPt.X, visContentBox.X, visContentBox.X+visContentBox.Width)
		clamped := Point{
			X: clampFloat32(contentPt.X, visContentBox.X, visContentBox.X+visContentBox.Width),
			Y: clampFloat32(contentPt.Y, visContentBox.Y, visContentBox.Y+visContentBox.Height),
		}
		return 0, text.AffinityStrong, false, dy, dx, clamped, true
	}
	bestDY := float32(math.Inf(1))
	bestDX := float32(math.Inf(1))
	bestLineIdx := -1
	var bestOriginX, bestLineTop, bestLineW, bestLineH float32
	for li := range para.Lines {
		line := &para.Lines[li]
		originX, lineTop, lineH, _ := richLineMetrics(tc, line, contentX, contentY, availW, invScale)
		lineW := line.Width * invScale
		lineRect := Rect{X: originX, Y: lineTop, Width: max(lineW, 1), Height: max(lineH, 1)}
		if !visContentBox.Empty() && lineRect.Intersect(visContentBox).Empty() {
			continue
		}
		curDY := axisDist(contentPt.Y, lineTop, lineTop+lineH)
		curDX := axisDist(contentPt.X, originX, originX+lineW)
		if curDY < bestDY || (curDY == bestDY && curDX < bestDX) {
			bestDY = curDY
			bestDX = curDX
			bestLineIdx = li
			bestOriginX = originX
			bestLineTop = lineTop
			bestLineW = lineW
			bestLineH = lineH
		}
	}
	if bestLineIdx < 0 {
		return 0, text.AffinityStrong, false, 0, 0, Point{}, false
	}
	line := &para.Lines[bestLineIdx]
	lineLocalPhysX := (contentPt.X - bestOriginX) * scale
	off, aff := line.IndexAtX(lineLocalPhysX)
	aff, softLineEnd = normalizeSoftWrapLineEnd(para, bestLineIdx, off, aff)
	clamped := Point{
		X: clampFloat32(contentPt.X, bestOriginX, bestOriginX+bestLineW),
		Y: clampFloat32(contentPt.Y, bestLineTop, bestLineTop+bestLineH),
	}
	return off, aff, softLineEnd, bestDY, bestDX, clamped, true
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

func (p *framePipeline) hitTestScopeParticipants(scopeRoot *RenderNode, winPos Point) textLineHitResult {
	if p == nil || p.tree == nil || scopeRoot == nil {
		return textLineHitResult{}
	}
	t := p.tree
	parts := p.cachedScopeParticipants(scopeRoot, nil)
	if len(parts) == 0 {
		return textLineHitResult{}
	}
	scale := normalizeScale(t.presentedScale)

	// Pass 1: direct hit inside a participant's rounded bounds and all ancestor clips.
	for _, part := range parts {
		contentPt, inside := pointInNodeRoundedAndClips(t, part, winPos, scale)
		if !inside {
			continue
		}
		visContent, _, okVis := textParticipantVisibleContentBox(t, part, scale)
		if !okVis {
			continue
		}
		if off, aff, softEnd, _, _, _, ok := hitTestTextNodeLines(p, part, contentPt, visContent, scale); ok {
			return textLineHitResult{node: part, offset: off, affinity: aff, softLineEnd: softEnd, found: true}
		}
	}

	// Pass 2: continuous nearest visible line projection across gaps and margins.
	bestDY := float32(math.Inf(1))
	bestDX := float32(math.Inf(1))
	var best textLineHitResult
	for _, part := range parts {
		visContent, has25D, okVis := textParticipantVisibleContentBox(t, part, scale)
		if !okVis {
			continue
		}
		var contentPt Point
		if has25D {
			var okPt bool
			contentPt, okPt = windowToNodeHitPoint(t, part, winPos)
			if !okPt {
				continue
			}
		} else {
			contentPt = winPos.Add(nodeScrollShiftFromAncestors(t, part, scale))
		}
		off, aff, softEnd, dy, dx, clampedPt, ok := hitTestTextNodeLines(p, part, contentPt, visContent, scale)
		if !ok {
			continue
		}
		if has25D {
			winClamped, okProj := nodeSameLayerAffine2D(t, part).apply(clampedPt)
			if !okProj {
				continue
			}
			dy = float32(math.Abs(float64(winPos.Y - winClamped.Y)))
			dx = float32(math.Abs(float64(winPos.X - winClamped.X)))
		}
		if !best.found || dy < bestDY || (dy == bestDY && dx < bestDX) {
			bestDY = dy
			bestDX = dx
			best = textLineHitResult{node: part, offset: off, affinity: aff, softLineEnd: softEnd, found: true}
		}
	}
	return best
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

func (p *framePipeline) readOnlyCaretWindowX(n *RenderNode, off int, aff text.Affinity, softLineEnd bool) float32 {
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
	if nodeChainHas25D(n) {
		xf := nodeSameLayerAffine2D(p.tree, n)
		if xf.b == 0 && xf.c == 0 && xf.a > 0 && isFinite64(xf.a) && isFinite64(xf.tx) {
			return float32(xf.a*float64(caretContentX) + xf.tx)
		}
	}
	return caretContentX - nodeScrollShiftFromAncestors(p.tree, n, scale).X
}

func (p *framePipeline) readOnlyLineOffsetAtWindowX(n *RenderNode, lineIdx int, goalWinX float32) (int, text.Affinity, bool) {
	scale := normalizeScale(p.tree.presentedScale)
	p.ensureTextParagraphForBounds(n, scale)
	tc := n.cold.text
	if tc.para == nil || lineIdx < 0 || lineIdx >= len(tc.para.Lines) {
		return 0, text.AffinityStrong, false
	}
	invScale := 1 / scale
	contentX, contentY, availW := textContentBox(n)
	goalContentX := goalWinX + nodeScrollShiftFromAncestors(p.tree, n, scale).X
	if nodeChainHas25D(n) {
		xf := nodeSameLayerAffine2D(p.tree, n)
		if xf.b == 0 && xf.c == 0 && xf.a > 0 && isFinite64(xf.a) && isFinite64(xf.tx) {
			goalContentX = float32((float64(goalWinX) - xf.tx) / xf.a)
		}
	}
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
	goalWinX float32,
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
			nextOff, nextAff, nextSoftEnd := p.readOnlyLineOffsetAtWindowX(cur, nextLine, goalWinX)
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
	nextOff, nextAff, nextSoftEnd := p.readOnlyLineOffsetAtWindowX(target, lineIdx, goalWinX)
	return nextIdx, nextOff, nextAff, nextSoftEnd
}
