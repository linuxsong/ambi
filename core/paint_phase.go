package core

import (
	"math"

	"github.com/linuxsong/ambi/internal/scene"
)

type renderBridge struct {
	buffers     [2]*scene.Scene
	front       int
	width       float32
	height      float32
	scale       float32
	visualStale bool
}

func newRenderBridge(w, h, scale float32) renderBridge {
	return renderBridge{
		buffers:     [2]*scene.Scene{{}, {}},
		width:       w,
		height:      h,
		scale:       scale,
		visualStale: true,
	}
}

func (rb *renderBridge) workBuffer() *scene.Scene {
	return rb.buffers[1-rb.front]
}

func (rb *renderBridge) presentedScene() *scene.Scene {
	return rb.buffers[rb.front]
}

func (rb *renderBridge) swap() {
	rb.front = 1 - rb.front
	rb.visualStale = false
}

func (p *framePipeline) runPaintPhase(root *RenderNode, th *Theme) {
	if root == nil {
		return
	}
	if root.dirty&(dirtyPaint|subDirtyPaint) == 0 && !p.render.visualStale {
		return
	}
	scale := p.render.scale
	if !(scale > 0) || !isFinite(scale) {
		scale = 1
	}
	physW := int(math.Round(float64(p.render.width) * float64(scale)))
	physH := int(math.Round(float64(p.render.height) * float64(scale)))
	sc := p.render.workBuffer()
	clearColor := toSceneColor(th.Background.Resolve(th))
	sc.Reset(physW, physH, clearColor)
	sc.SetTransform(scene.Transform{Scale: scale})
	viewport := Rect{Width: p.render.width, Height: p.render.height}
	p.paintNode(sc, root, th, 1, viewport, scale)
	p.render.swap()
	p.counters.Paints++
	p.clearPaintDirty(root)
}

func (p *framePipeline) paintNode(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32) {
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden != 0 {
		return
	}
	if n.flags&flagErrorBoundary != 0 && n.cold != nil && n.cold.boundary != nil {
		p.paintErrorBoundary(sc, n, th, parentOpacity, viewport, scale)
		return
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.paintNode(sc, ch, th, parentOpacity, viewport, scale)
		}
		return
	}
	effOpacity := parentOpacity * n.opacity
	if effOpacity <= 0 {
		return
	}
	if !viewport.Empty() && !n.inkBounds.Empty() && n.inkBounds.Intersect(viewport).Empty() {
		return
	}
	nodeTheme := th
	if n.cold != nil && n.cold.theme != nil && n.cold.theme.hasTheme {
		nodeTheme = n.cold.theme.themePtr
	}
	if p.tree.beforePaintNode != nil {
		p.tree.beforePaintNode(sc, n)
	}
	pushedLayer := false
	if n.opacity < 1 {
		sc.PushLayer(scene.Layer{Bounds: toSceneRect(n.bounds), Opacity: n.opacity})
		pushedLayer = true
	}
	rs, isResolved := n.effectiveResolvedStyle()
	radii := resolvedRadii(rs, n.effectiveLayoutDir())
	pushedClip := false
	if n.flags&flagClips != 0 {
		if hasPositiveRadius(radii) {
			sc.PushRoundedClip(toSceneRect(n.bounds), radii)
		} else {
			sc.PushClip(toSceneRect(n.bounds))
		}
		pushedClip = true
	}
	if rs != nil {
		p.paintNodeBox(sc, n, rs, isResolved, nodeTheme, radii)
	}
	if n.kind == kindText {
		p.paintTextNode(sc, n, nodeTheme, scale)
	}
	for _, ch := range n.children {
		p.paintNode(sc, ch, nodeTheme, effOpacity, viewport, scale)
	}
	if pushedClip {
		sc.PopClip()
	}
	if pushedLayer {
		sc.PopLayer()
	}
}

func (p *framePipeline) paintErrorBoundary(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32) {
	b := n.cold.boundary
	origBounds := n.bounds
	wasTight := n.flags&flagTightBox != 0
	for round := 0; round <= maxErrorRecoveryRounds; round++ {
		m := sc.Mark()
		panicVal := p.paintBoundaryChildren(sc, n, th, parentOpacity, viewport, scale)
		if panicVal == nil {
			sc.ReleaseMark(m)
			return
		}
		sc.Rewind(m)
		if isUncatchablePanic(panicVal) {
			panic(panicVal)
		}
		err := recoveredToError(panicVal)
		if b.failed || round >= maxErrorRecoveryRounds || b.recoveryRounds >= maxErrorRecoveryRounds {
			if b.failed {
				panic(boundaryDoubleError{original: b.err, fallback: err})
			}
			panic(err)
		}
		p.recoverBoundaryFromError(n, err, p.render.width, p.render.height, scale)
		p.runLayoutPhase(n, origBounds.Width, origBounds.Height, scale, true)
		p.runSummaryPhase(n, viewport, true)
		if !wasTight {
			m2 := sc.Mark()
			sc.PushClip(toSceneRect(origBounds))
			fbPanic := p.paintBoundaryChildren(sc, n, th, parentOpacity, origBounds, scale)
			sc.PopClip()
			if fbPanic != nil {
				sc.Rewind(m2)
				if isUncatchablePanic(fbPanic) {
					panic(fbPanic)
				}
				panic(boundaryDoubleError{original: err, fallback: recoveredToError(fbPanic)})
			}
			if n.bounds.Width != origBounds.Width || n.bounds.Height != origBounds.Height {
				p.tree.markDirty(n, dirtyLayout|dirtySummary)
				p.keepLayoutDirtyAfterPaint = true
			}
			sc.ReleaseMark(m2)
			return
		}
	}
}

func (p *framePipeline) paintBoundaryChildren(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32) (caught any) {
	defer func() {
		if r := recover(); r != nil {
			caught = r
		}
	}()
	for _, ch := range n.children {
		p.paintNode(sc, ch, th, parentOpacity, viewport, scale)
	}
	return nil
}

func (p *framePipeline) paintNodeBox(sc *scene.Scene, n *RenderNode, rs *resolvedStyle, isResolved bool, th *Theme, radii [4]float32) {
	if rs.set[1]&sShadow != 0 {
		sh := rs.paintRareValues().shadow
		scCol := sh.Color.Resolve(th)
		if scCol.A > 0 {
			sc.AddShadow(scene.Shadow{
				Bounds: toSceneRect(Rect{
					X:      n.bounds.X + sh.Offset.X,
					Y:      n.bounds.Y + sh.Offset.Y,
					Width:  n.bounds.Width,
					Height: n.bounds.Height,
				}),
				Radii:  radii,
				Blur:   sh.Blur,
				Spread: sh.Spread,
				Color:  toSceneColor(scCol),
			})
		}
	}
	var bg ResolvedColor
	if rs.set[0]&(sBg|sDefaultBg) != 0 {
		if isResolved {
			bg = rs.bg
		} else {
			bg = rs.resolveBg(th)
		}
	}
	var borderC ResolvedColor
	hasBorder := rs.set[1]&sBorderSides != 0 && (rs.borderW[0] > 0 || rs.borderW[1] > 0 || rs.borderW[2] > 0 || rs.borderW[3] > 0)
	if hasBorder {
		if isResolved {
			borderC = rs.borderC
		} else {
			borderC = rs.resolveBorderColor(th)
		}
	}
	if bg.A <= 0 && (!hasBorder || borderC.A <= 0) {
		return
	}
	q := scene.Quad{
		Bounds:      toSceneRect(n.bounds),
		Fill:        toSceneColor(bg),
		BorderColor: toSceneColor(borderC),
		Radii:       radii,
		Redact:      n.flags&flagRedacted != 0,
	}
	if !hasBorder || allEqual4(rs.borderW) {
		q.BorderWidth = rs.borderW[0]
		sc.AddQuad(q)
		return
	}
	sc.AddBorderQuad(q, rs.borderW)
}

func (p *framePipeline) paintTextNode(sc *scene.Scene, n *RenderNode, th *Theme, scale float32) {
	if n.cold == nil || n.cold.text == nil {
		return
	}
	tc := n.cold.text
	if tc.redacted || tc.para == nil {
		return
	}
	col := toSceneColor(tc.color)
	if col.A <= 0 {
		_ = th
		return
	}
	invScale := float32(1)
	if scale > 0 && isFinite(scale) {
		invScale = 1 / scale
	}
	for i := range tc.para.Lines {
		line := &tc.para.Lines[i]
		if len(line.Glyphs) == 0 {
			continue
		}
		buf := sc.GlyphBufferN(len(line.Glyphs))
		baseY := n.bounds.Y + line.Baseline*invScale
		for _, g := range line.Glyphs {
			buf = append(buf, scene.Glyph{
				Key: scene.GlyphKey{
					Face:  g.Face,
					Glyph: g.ID,
					Size:  g.Size * invScale,
				},
				X:     n.bounds.X + g.X*invScale,
				Y:     baseY + g.Y*invScale,
				Color: col,
			})
		}
		sc.AddGlyphs(buf)
	}
}

func (p *framePipeline) clearPaintDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.dirty &^= dirtyPaint | subDirtyPaint
	for _, ch := range n.children {
		p.clearPaintDirty(ch)
	}
}

func resolvedRadii(rs *resolvedStyle, dir LayoutDirection) [4]float32 {
	if rs == nil {
		return [4]float32{}
	}
	r := rs.radii
	if rs.set[1]&sRadiusLogical == 0 {
		return r
	}
	lr := rs.paintRareValues().radiiLogical
	rtl := dir == LayoutDirectionRightToLeft
	if rs.set[1]&sRadiusTopStart != 0 {
		if rtl {
			r[1] = lr[0]
		} else {
			r[0] = lr[0]
		}
	}
	if rs.set[1]&sRadiusTopEnd != 0 {
		if rtl {
			r[0] = lr[1]
		} else {
			r[1] = lr[1]
		}
	}
	if rs.set[1]&sRadiusBottomEnd != 0 {
		if rtl {
			r[3] = lr[2]
		} else {
			r[2] = lr[2]
		}
	}
	if rs.set[1]&sRadiusBottomStart != 0 {
		if rtl {
			r[2] = lr[3]
		} else {
			r[3] = lr[3]
		}
	}
	return r
}

func hasPositiveRadius(r [4]float32) bool {
	return r[0] > 0 || r[1] > 0 || r[2] > 0 || r[3] > 0
}

func allEqual4(a [4]float32) bool {
	return a[0] == a[1] && a[1] == a[2] && a[2] == a[3]
}

func toSceneColor(c ResolvedColor) scene.Color {
	return scene.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

func toSceneRect(r Rect) scene.Rect {
	return scene.Rect{X: r.X, Y: r.Y, W: r.Width, H: r.Height}
}
