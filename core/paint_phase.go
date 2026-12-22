package core

import (
	"math"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

type renderBridge struct {
	buffers     [2]*scene.Scene
	front       int
	visualStale bool
}

func newRenderBridge() renderBridge {
	return renderBridge{
		buffers:     [2]*scene.Scene{{}, {}},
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

type framePipeline struct {
	tree          *treeStore
	layoutScratch []layout.NodeID
	fonts         *text.FontSystem
	render        renderBridge
	counters      corebridge.FrameCounters
	paintRC       paintReadCtx
	styleScratch  resolvedStyle
	layoutScale   float32
	lastWidth     float32
	lastHeight    float32
	lastScale     float32
}

func newFramePipeline(tree *treeStore, fonts *text.FontSystem) *framePipeline {
	if tree == nil {
		tree = newTreeStore(NewApp())
	}
	if tree.layout == nil {
		tree.layout = layout.NewTree()
	}
	if fonts == nil {
		fs, err := text.NewFontSystem(text.Options{System: false})
		if err != nil {
			panic(err)
		}
		fonts = fs
	}
	return &framePipeline{
		tree:   tree,
		fonts:  fonts,
		render: newRenderBridge(),
	}
}

func (p *framePipeline) runSyncFrame(rootEl Element, width, height, scale float32) {
	if p == nil || p.tree == nil {
		return
	}
	scale = normalizeScale(scale)
	app := p.tree.app
	root := p.tree.rootNode()
	if root == nil || p.tree.rootSub.needsRun(app) || root.dirty&(dirtyReconcile|subDirtyReconcile) != 0 {
		p.tree.runRoot(rootEl, false)
		p.counters.Renders++
		root = p.tree.rootNode()
	}
	if root == nil {
		return
	}
	if width != p.lastWidth || height != p.lastHeight || scale != p.lastScale {
		p.render.visualStale = true
	}
	th := app.Theme()
	dir := app.LayoutDirection()
	p.runStylePhase(root, th, dir, false)
	p.runLayoutPhase(root, width, height, scale, false)
	viewport := Rect{Width: width, Height: height}
	p.runSummaryPhase(root, th, viewport, false)
	p.runPaintPhase(root, th, width, height, scale)
	commitPrevBounds(root)
}

func (p *framePipeline) runPaintPhase(root *RenderNode, th *Theme, width, height, scale float32) {
	if root == nil {
		return
	}
	if root.dirty&(dirtyPaint|subDirtyPaint) == 0 && !p.render.visualStale {
		return
	}
	scale = normalizeScale(scale)
	physW := int(math.Round(float64(width) * float64(scale)))
	physH := int(math.Round(float64(height) * float64(scale)))
	sc := p.render.workBuffer()
	clearColor := toSceneColor(th.Background.Resolve(th))
	sc.Reset(physW, physH, clearColor)
	sc.SetTransform(scene.Transform{Scale: scale})
	viewport := Rect{Width: width, Height: height}
	p.paintNode(sc, root, th, 1, viewport, scale)
	p.render.swap()
	p.counters.Paints++
	clearPaintDirty(root)
}

func (p *framePipeline) paintNode(sc *scene.Scene, n *RenderNode, th *Theme, parentOpacity float32, viewport Rect, scale float32) {
	if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden != 0 {
		return
	}
	// Resolve nodeTheme before transparent-host recursion so WithTheme(dark, Mount(...))
	// and WithTheme(dark, Func(...)) pass the overridden theme to descendants.
	nodeTheme := th
	if ov := n.themeOverride(); ov != nil {
		nodeTheme = ov
	}
	if n.isTransparentHost() {
		for _, ch := range n.children {
			p.paintNode(sc, ch, nodeTheme, parentOpacity, viewport, scale)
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
	pushedLayer := false
	if n.opacity < 1 {
		// Pass Scale: 1 and empty Bounds for unclipped translucent nodes so
		// PopLayer shrinks tightly around drawn ink including overflowing shadows.
		var layerBounds scene.Rect
		if n.flags&flagClips != 0 {
			layerBounds = toSceneRect(n.bounds)
		}
		sc.PushLayer(scene.Layer{Bounds: layerBounds, Opacity: n.opacity, Scale: 1})
		pushedLayer = true
	}
	rs, isResolved := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	radii := resolvedRadii(rs, dir)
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
		p.paintNodeBox(sc, n, rs, isResolved, nodeTheme, dir, radii)
	}
	if n.kind == kindText {
		p.paintTextNode(sc, n, scale)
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

func (p *framePipeline) paintNodeBox(sc *scene.Scene, n *RenderNode, rs *resolvedStyle, isResolved bool, th *Theme, dir LayoutDirection, radii [4]float32) {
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
	borderW := resolvedBorderWidths(rs, dir)
	hasBorder := borderW[0] > 0 || borderW[1] > 0 || borderW[2] > 0 || borderW[3] > 0
	var borderC ResolvedColor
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
	}
	if !hasBorder || allEqual4(borderW) {
		q.BorderWidth = borderW[0]
		sc.AddQuad(q)
		return
	}
	sc.AddBorderQuad(q, borderW)
}

func (p *framePipeline) paintTextNode(sc *scene.Scene, n *RenderNode, scale float32) {
	if n.cold == nil || n.cold.text == nil {
		return
	}
	tc := n.cold.text
	scale = normalizeScale(scale)
	rs, _ := n.effectiveResolvedStyle()
	dir := n.effectiveLayoutDir()
	pad := resolvedPadding(rs, dir)
	border := resolvedBorderWidths(rs, dir)
	contentX := n.bounds.X + pad[3] + border[3]
	contentY := n.bounds.Y + pad[0] + border[0]
	contentW := n.bounds.Width - pad[3] - pad[1] - border[3] - border[1]
	if tc.para == nil {
		p.layoutTextForWidth(n, contentW, scale)
	}
	if tc.para == nil {
		return
	}
	col := toSceneColor(tc.color)
	if col.A <= 0 {
		return
	}
	invScale := 1 / scale
	availW := max(contentW, 0)
	for i := range tc.para.Lines {
		line := &tc.para.Lines[i]
		lineW := line.Width * invScale
		originX := contentX + alignedLineOffsetX(availW, lineW, tc.textAlign, line.RightToLeft)
		baseY := contentY + line.Baseline*invScale
		if len(line.Glyphs) > 0 {
			buf := sc.GlyphBufferN(len(line.Glyphs))
			for _, g := range line.Glyphs {
				buf = append(buf, scene.Glyph{
					Key: scene.GlyphKey{
						Face:  g.Face,
						Glyph: g.ID,
						Size:  g.Size * invScale,
					},
					X:     originX + g.X*invScale,
					Y:     baseY + g.Y*invScale,
					Color: col,
				})
			}
			sc.AddGlyphs(buf)
		}
		if tc.underline != UnderlineNone && lineW > 0 {
			paintTextUnderline(sc, originX, baseY, lineW, tc.fontSize, tc.underline, col)
		}
	}
}

func alignedLineOffsetX(availW, lineW float32, align Align, rtl bool) float32 {
	rem := availW - lineW
	if rem <= 0 {
		return 0
	}
	switch align {
	case Center:
		return rem * 0.5
	case End:
		if rtl {
			return 0
		}
		return rem
	default:
		if rtl {
			return rem
		}
		return 0
	}
}

func paintTextUnderline(sc *scene.Scene, x, baseY, width, fontSize float32, style UnderlineStyle, col scene.Color) {
	if fontSize <= 0 || !isFinite(fontSize) {
		fontSize = defaultFontSize
	}
	thickness := max(1, fontSize/14)
	y := baseY + max(1.5, fontSize*0.12)
	switch style {
	case UnderlineSolid:
		sc.AddQuad(scene.Quad{
			Bounds: scene.Rect{X: x, Y: y, W: width, H: thickness},
			Fill:   col,
		})
	case UnderlineDotted:
		step := thickness * 2.5
		for dx := float32(0); dx < width; dx += step {
			segW := min(thickness, width-dx)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x + dx, Y: y, W: segW, H: thickness},
				Fill:   col,
			})
		}
	case UnderlineDashed:
		dash := thickness * 4
		gap := thickness * 2
		for dx := float32(0); dx < width; dx += dash + gap {
			segW := min(dash, width-dx)
			sc.AddQuad(scene.Quad{
				Bounds: scene.Rect{X: x + dx, Y: y, W: segW, H: thickness},
				Fill:   col,
			})
		}
	case UnderlineNone:
	default:
	}
}

func clearPaintDirty(n *RenderNode) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	n.dirty &^= dirtyPaint | subDirtyPaint
	for _, ch := range n.children {
		clearPaintDirty(ch)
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
