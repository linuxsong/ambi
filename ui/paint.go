package ui

import (
	"maps"
	"math"

	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

func toSceneColor(c Color, opacity float32) scene.Color {
	return scene.Color{R: c.R, G: c.G, B: c.B, A: c.A * opacity}
}

// scaleStyleRadii scales already-sanitized Style.radii (non-negative, non-NaN)
// by k, skipping ScaleRadii on the common square-corner or 1x paths.
func scaleStyleRadii(radii [4]float32, k float32) [4]float32 {
	if radii == ([4]float32{}) || k == 1 {
		return radii
	}
	return scene.ScaleRadii(radii, k)
}

func (b *builder) phys(r Rect) scene.Rect {
	s := b.scale
	return scene.Rect{X: r.X * s, Y: r.Y * s, W: r.Width * s, H: r.Height * s}
}

// logical converts a physical scene rect back to logical pixels.
func (b *builder) logical(r scene.Rect) Rect {
	s := b.scale
	return Rect{r.X / s, r.Y / s, r.W / s, r.H / s}
}

func (b *builder) effectiveTextColor(n *node) Color {
	if b.hasDynTextColor {
		return b.dynTextColor
	}
	return b.f.effectiveTextColor(n)
}

func (b *builder) paint() {
	prevTh := b.th
	rootTh := b.f.effectiveRootTheme(b.th)
	b.th = rootTh
	defer func() { b.th = prevTh }()
	b.w.beginValueGroup(b.w.values.canvases)
	b.w.beginCanvasImages()
	b.f.webShots = nil
	b.f.controlMotions = nil
	b.f.resetPaintDynForPaint()
	b.hasDynTextColor, b.dynTextColor = false, Color{}
	b.prepareFocusRings()
	b.prepareScrollbars()
	sc := &scene.Scene{}
	w, h := b.w.bufferWidth, b.w.bufferHeight
	if w == 0 || h == 0 {
		w = int(math.Ceil(float64(b.f.width * b.scale)))
		h = int(math.Ceil(float64(b.f.height * b.scale)))
	}
	sc.Reset(w, h, toSceneColor(b.th.Background, 1))
	b.f.scene = sc
	b.markForced()
	defer b.unmarkForced()
	defer b.trimPaths()
	b.groupAlpha = 1
	b.paintNode(sc, b.f.root, 1)
	// Lifted subtrees can lift their own descendants: they are appended
	// while this loop runs.
	for i := 0; !b.styleEffectRestart && i < len(b.lifted); i++ {
		l := b.lifted[i]
		b.lifting = l.n
		b.hasDynTextColor, b.dynTextColor = l.hasDynTextColor, l.dynTextColor
		if l.th != nil {
			b.th = l.th
		} else {
			b.th = rootTh
		}
		sc.SetTransform(scene.Identity.Translate(l.shift.X*b.scale, l.shift.Y*b.scale))
		b.paintNode(sc, l.n, l.opacity)
	}
	b.th = rootTh
	sc.SetTransform(scene.Identity)
	b.lifting = nil
	b.hasDynTextColor, b.dynTextColor = false, Color{}
	if b.styleEffectRestart {
		return
	}
	b.paintDragIndicator(sc)
	b.paintDragGhost(sc)
	b.paintColumnDragIndicator(sc)
	if b.f.repainted && !b.paintNeedsRebuild {
		b.checkRepaintBindingBoundaries()
	}
	if b.w.debugLayout != 0 && !b.paintNeedsRebuild {
		b.paintDebugLayout(sc)
	}
}

func (b *builder) checkRepaintBindingBoundaries() {
	f, prev := b.f, b.w.presented
	// Repaints share the same static nodes. Compare after paint so a skipped
	// binding that no longer overrides its static scale is detected too.
	if len(f.hosts) != 0 && !maps.Equal(f.hostScaleOverrides(), prev.hostScaleOverrides()) {
		b.paintNeedsRebuild, b.paintRebuildReason = true, fallbackStyle
		return
	}
	// A zero scale or a changed clip may skip a previously painted child.
	// Its missing override restores the static value, just as on a full build.
	if prev != nil && prev.paintDyn != nil {
		for n, zero := range prev.paintDyn.zeroOpacity {
			if f.opacityZero(n) != zero && f.opacityAffectsSemanticsOrHost(n) {
				b.paintNeedsRebuild = true
				b.paintRebuildReason = fallbackStyle
				return
			}
		}
	}
	if len(f.textColorLayers) > 0 && (f.hasDynTextColors() || prev != nil && prev.hasDynTextColors()) {
		for root, boundary := range f.textColorLayers {
			if !boundary.inherited {
				continue
			}
			if _, set := f.declaredTextColor(root); set {
				continue
			}
			if p := f.parent(root); p != nil && f.effectiveTextColor(p) != boundary.base {
				b.paintNeedsRebuild = true
				b.paintRebuildReason = fallbackTextColor
				return
			}
		}
	}
}

type groupState struct {
	alpha     float32
	quads     int
	images    int
	masks     int
	gradMasks int
	glyphs    int
	clips     int
}

// pushGroup paints n's subtree in a compositing layer with opacity alpha,
// scaled by scale and rotated by rotation about the EffectOrigin of s, n's
// style; popGroup ends the layer with what pushGroup returns. The layer's
// bounds are left to the clip: PopLayer shrinks them to what the subtree
// draws, focus ring and motion included.
func (b *builder) pushGroup(sc *scene.Scene, n *node, s *Style, alpha, scale, rotation float32) groupState {
	o := effectPoint(n.bounds, s)
	saved := groupState{
		alpha:     b.groupAlpha,
		quads:     len(sc.Quads),
		images:    len(sc.Images),
		masks:     len(sc.Masks),
		gradMasks: len(sc.GradMasks),
		glyphs:    len(sc.Glyphs),
		clips:     len(sc.Clips),
	}
	sc.PushLayer(scene.Layer{Opacity: alpha, Scale: scale, Rotation: rotation,
		Origin: scene.Point{X: o.X * b.scale, Y: o.Y * b.scale}})
	b.groupAlpha *= alpha
	return saved
}

// popGroup ends the layer of pushGroup.
func (b *builder) popGroup(sc *scene.Scene, saved groupState) {
	if b.exitDepth > 0 {
		dq := len(sc.Quads) - saved.quads
		di := len(sc.Images) - saved.images
		dm := len(sc.Masks) - saved.masks
		dgm := len(sc.GradMasks) - saved.gradMasks
		dg := len(sc.Glyphs) - saved.glyphs
		singleQuad := dq == 1 && di == 0 && dm == 0 && dgm == 0 && dg == 0
		singleImage := dq == 0 && di == 1 && dm == 0 && dgm == 0 && dg == 0
		clipped := len(sc.Clips) != saved.clips+1
		if dq+di+dm+dgm+dg > 0 && (clipped || !singleQuad && !singleImage) {
			// A fractional replay can make disjoint pixel footprints overlap.
			// Preserve compositing and outer clips in recorded groups.
			_ = sc.Pos()
		}
	}
	sc.PopLayer()
	b.groupAlpha = saved.alpha
}

// effectMoving reports whether n's ScaleEffect or RotationEffect is actively
// moving in a transition (not merely resting during a Style.Delay).
func (b *builder) effectMoving(n *node) bool {
	return b.f.movingEffects[n]
}

// paintDragIndicator draws the active drop insertion line or target highlight
// box before the drag ghost overlay.
func (b *builder) paintDragIndicator(sc *scene.Scene) {
	d := b.w.interact.dnd
	if !d.isActiveInternal() || !d.indicator.active {
		return
	}
	ind := d.indicator
	bar := ind.rect
	if bar.Empty() {
		return
	}
	if !ind.clip.Empty() {
		sc.PushClip(b.phys(ind.clip))
		defer sc.PopClip()
	}
	accent := b.th.Accent
	switch ind.kind {
	case indicatorNone:
		return
	case indicatorLine:
		sc.AddQuad(scene.Quad{Bounds: b.phys(bar), Fill: toSceneColor(accent, 1)})
		if !ind.startDot {
			return
		}
		const dotSize float32 = 6
		dot := Rect{X: bar.X + (bar.Width-dotSize)/2, Y: bar.Y - dotSize/2, Width: dotSize, Height: dotSize}
		if !ind.vertical {
			dot = Rect{X: bar.X - dotSize/2, Y: bar.Y + (bar.Height-dotSize)/2, Width: dotSize, Height: dotSize}
		}
		sc.AddQuad(scene.Quad{Bounds: b.phys(dot), Fill: toSceneColor(accent, 1), Radii: scene.UniformRadii(pillRadius)})
	case indicatorRing:
		sc.AddQuad(scene.Quad{
			Bounds:      b.phys(bar),
			Fill:        toSceneColor(accent, 0.12),
			BorderColor: toSceneColor(accent, 1),
			BorderWidth: 2 * b.scale,
		})
	}
}

// paintDragGhost draws the dragged element again under the pointer, lifted
// by a shadow and at 90% opacity whatever its DraggingStyle. When a drag
// preview snapshot is set and either the source left the frame or multiple
// items are dragged, it draws a capsule preview with an item count badge.
func (b *builder) paintDragGhost(sc *scene.Scene) {
	d := b.w.interact.dnd
	if !d.isActiveInternal() {
		return
	}
	g := b.ghost
	if d.preview != nil && (g.node == nil || g.opacity <= 0 || d.preview.count > 1) {
		b.paintDragPreviewCapsule(sc, d)
		return
	}
	if g.node == nil || g.opacity <= 0 {
		return
	}
	r := b.phys(b.f.dragPreview)
	ls := b.scale * g.node.zoom
	sc.AddShadow(scene.Shadow{Bounds: r, Radii: scaleStyleRadii(g.node.style.radii, ls), Blur: 16 * ls,
		Spread: -2 * ls, Color: scene.Color{A: 0.25}})
	sc.CopyTranslated(g.from, g.to, r.X-g.origin.X, r.Y-g.origin.Y, 0.9/g.opacity)
}

func (b *builder) layoutCapsuleLine(s string, size float32, weight text.Weight, maxW float32) (*text.Paragraph, float32) {
	if s == "" || b.fonts == nil {
		return nil, 0
	}
	st := text.Style{Size: size * b.scale, Weight: weight, Scale: b.scale, Family: b.th.FontFamily.id.String()}
	opt := text.LayoutOptions{MaxLines: 1}
	if maxW > 0 {
		opt.Ellipsis, opt.MaxWidth = true, maxW*b.scale
	}
	para := b.fonts.Layout(s, st, opt)
	if len(para.Lines) == 0 {
		return para, 0
	}
	return para, para.Lines[0].Width / b.scale
}

func (b *builder) paintDragPreviewCapsule(sc *scene.Scene, d *dndState) {
	preview := d.preview
	if preview == nil {
		return
	}
	fontSize := b.th.FontSize
	if fontSize <= 0 {
		fontSize = 14
	}
	countText := ""
	if preview.count > 1 || preview.label == "" {
		countText = b.appStrings().DragItemsCount(max(1, preview.count))
	}
	labelPara, labelW := b.layoutCapsuleLine(preview.label, fontSize, text.WeightMedium, 220)
	badgeSize := max(11, fontSize-2)
	badgePara, badgeW := b.layoutCapsuleLine(countText, badgeSize, text.WeightSemiBold, 0)
	const padX, padY, badgePadX float32 = 10, 6, 6
	var gap, badgeTotal float32
	if countText != "" {
		badgeTotal = badgeW + badgePadX*2
		if preview.label != "" {
			gap = 6
		}
	}
	textH := fontSize * 1.4
	if labelPara != nil && labelPara.LineHeight > 0 {
		textH = max(textH, labelPara.LineHeight/b.scale)
	}
	origin := d.previewOrigin(d.last)
	rect := Rect{X: origin.X, Y: origin.Y, Width: padX*2 + labelW + gap + badgeTotal, Height: padY*2 + textH}
	r := b.phys(rect)
	rad := b.th.Radius
	if rad <= 0 {
		rad = 6
	}
	radii := scene.UniformRadii(rad * b.scale)
	sc.AddShadow(scene.Shadow{Bounds: r, Radii: radii, Blur: 14 * b.scale, Spread: -2 * b.scale, Color: scene.Color{A: 0.22}})
	sc.AddQuad(scene.Quad{
		Bounds:      r,
		Fill:        toSceneColor(b.th.Surface, 0.94),
		BorderColor: toSceneColor(b.th.Border, 0.94),
		BorderWidth: b.scale,
		Radii:       radii,
	})
	x := origin.X + padX
	if labelPara != nil && len(labelPara.Lines) > 0 {
		baseline := r.Y + (r.H-labelPara.LineHeight)/2 + labelPara.Baseline
		b.addGlyphs(sc, &labelPara.Lines[0], x*b.scale, baseline, fontSize*b.scale, 1, toSceneColor(b.th.Text, 0.96))
		x += labelW + gap
	}
	if badgePara != nil && len(badgePara.Lines) > 0 {
		badgeRect := Rect{X: x, Y: origin.Y + padY - 1, Width: badgeTotal, Height: textH + 2}
		sc.AddQuad(scene.Quad{Bounds: b.phys(badgeRect), Fill: toSceneColor(b.th.AccentFill, 1), Radii: scene.UniformRadii(pillRadius)})
		br := b.phys(badgeRect)
		baseline := br.Y + (br.H-badgePara.LineHeight)/2 + badgePara.Baseline
		b.addGlyphs(sc, &badgePara.Lines[0], (badgeRect.X+badgePadX)*b.scale, baseline, badgeSize*b.scale, 1, toSceneColor(b.th.AccentText, 1))
	}
}

type paintNodeDyn struct {
	animOpacity  float32
	scale, rot   float32
	effectMoving bool
	hasDyn       bool
	hasElev      bool
	elevDynBg    bool
}

func (b *builder) paintNode(sc *scene.Scene, n *node, opacity float32) {
	if b.styleEffectRestart {
		return
	}
	if frameMetricsEnabled && !b.uncull {
		b.w.metricCount(metricPainted, 1)
	}
	if n.isHidden() {
		return
	}
	if len(b.f.themeScopes) > 0 {
		if scopedTh, ok := b.f.themeScopes[n.nodeBuild]; ok && b.th != scopedTh {
			prevTh := b.th
			b.th = scopedTh
			b.paintNodeBody(sc, n, opacity)
			b.th = prevTh
			return
		}
	}
	b.paintNodeBody(sc, n, opacity)
}

func (b *builder) paintNodeBody(sc *scene.Scene, n *node, opacity float32) {
	var styleBuf Style
	s := &n.style
	if b.f.paintOverrides != nil {
		if override, ok := b.f.paintOverrides[n]; ok {
			styleBuf = override
			s = &styleBuf
		}
	}
	// Style lengths are in layout units: k converts them to window pixels
	// under ContentTransforms, ls to physical pixels.
	k := n.zoom
	ls := b.scale * k
	fx, moving := b.f.motionOf(n)
	if fx.lift && n != b.lifting {
		// Gliding to a new parent: painted after everything, outside the
		// clips and layers of both parents.
		b.lifted = append(b.lifted, liftedNode{n, opacity * b.groupAlpha, b.f.window(n).shift, b.dynTextColor, b.hasDynTextColor, b.th})
		return
	}
	var restoreTextColor, savedHasTextColor bool
	var savedTextColor Color
	dyn := paintNodeDyn{animOpacity: -1, scale: 1}
	if n.hasPaintBindings() {
		restoreTextColor = true
		savedHasTextColor, savedTextColor = b.hasDynTextColor, b.dynTextColor
		var ok bool
		dyn, ok = b.applyPaintBindings(n, s, &styleBuf)
		if !ok {
			b.hasDynTextColor, b.dynTextColor = savedHasTextColor, savedTextColor
			return
		}
		s = &styleBuf
	} else if b.hasDynTextColor {
		restoreTextColor = true
		savedHasTextColor, savedTextColor = true, b.dynTextColor
		if len(b.f.textColorLayers) > 0 {
			if boundary, ok := b.f.textColorLayers[n]; ok && !boundary.inherited {
				b.hasDynTextColor = false
			}
		}
		if b.hasDynTextColor && len(b.f.themeScopes) > 0 && b.f.themeScopes[n.nodeBuild] != nil {
			b.hasDynTextColor = false
		}
		if b.hasDynTextColor && s.set[0]&sTextColor != 0 {
			b.hasDynTextColor = false
		}
	}
	// Opacity fades the subtree as a composited group; opacity from
	// enclosing lifted parents or scrim fades still scales direct draws.
	own := float32(1)
	switch {
	case dyn.animOpacity >= 0:
		own = dyn.animOpacity
	case n.fading:
		own = n.fade
	case s.set[0]&sOpacity != 0:
		own = s.opacity
	}
	group := own
	fadeScrim := moving && n.layer != nil && n.layer.scrim
	if moving && !fadeScrim {
		group *= fx.alpha
	}
	if opacity <= 0 || group <= 0 {
		if restoreTextColor {
			b.hasDynTextColor, b.dynTextColor = savedHasTextColor, savedTextColor
		}
		return
	}
	// Most nodes have no ScaleEffect or RotationEffect: effect spares them
	// the tests below.
	effect := s.set[0]&(sScaleEffect|sRotationEffect) != 0
	es, er := float32(1), float32(0)
	if effect {
		if dyn.hasDyn {
			es, er = dyn.scale, dyn.rot
		} else {
			es, er = s.effectTransform()
		}
		if !(es > 0) {
			if restoreTextColor {
				b.hasDynTextColor, b.dynTextColor = savedHasTextColor, savedTextColor
			}
			return
		}
		if er != 0 && n.order&orderForced == 0 && !dyn.hasDyn && !b.cullRect(sc).overlaps(n.ink) {
			// Inside a rotated layer the clip is the bounding box of the
			// inverse-rotated clip, which reaches past it: the subtree would
			// add primitives that never show, even when its ink misses the
			// clip.
			if restoreTextColor {
				b.hasDynTextColor, b.dynTextColor = savedHasTextColor, savedTextColor
			}
			return
		}
		if es != 1 || er != 0 {
			b.effected++
			defer func() { b.effected-- }()
		}
	}
	if s.set[0]&sExit != 0 && n.id != "" {
		r := b.recordExit(sc, n, fx, moving)
		defer b.endExit(sc, n, r)
	}
	if fx.moves() {
		saved := b.beginFx(sc, n, fx)
		defer b.endFx(sc, n, saved)
	}
	// After beginFx: layers and effects scale about the painted box.
	if ms := fx.scale; group < 1 || ms != 0 || er != 0 || es != 1 && (dyn.effectMoving || b.effectMoving(n)) {
		if ms == 0 {
			ms = 1
		}
		saved := b.pushGroup(sc, n, s, group, ms*es, er)
		defer b.popGroup(sc, saved)
	} else if es != 1 {
		// A static ScaleEffect draws at its size: glyphs stay sharp.
		xf := sc.Transform()
		o := effectPoint(n.bounds, s)
		t := xf.ScaleAbout(es, scene.Point{X: o.X * b.scale, Y: o.Y * b.scale})
		if !t.Valid() {
			if restoreTextColor {
				b.hasDynTextColor, b.dynTextColor = savedHasTextColor, savedTextColor
			}
			return
		}
		sc.SetTransform(t)
		defer sc.SetTransform(xf)
	}
	if d := b.w.interact.dnd; d != nil && d.active && !d.external && n.id == d.src {
		b.ghost.node, b.ghost.from, b.ghost.opacity = n, sc.Pos(), opacity
		b.ghost.origin = sc.Transform().Apply(scene.Point{X: n.bounds.X * b.scale, Y: n.bounds.Y * b.scale})
		// The source mark protects its own layer. Share the exit recording
		// guard for groups opened and closed entirely inside the drag range.
		b.exitDepth++
		defer func() {
			b.exitDepth--
			b.ghost.to = sc.Pos()
		}()
	}
	if n.private && !b.redacting {
		// An invisible placeholder above the subtree; Agent screenshots
		// for sessions below Sensitive make it opaque (Scene.Redacted).
		// Registered after the drag ghost's mark, so the ghost copies it.
		b.redacting = true
		defer func() {
			b.redacting = false
			if b.styleEffectRestart {
				return
			}
			sc.AddQuad(scene.Quad{Bounds: b.phys(n.bounds), Fill: toSceneColor(b.th.Text, 0),
				Radii: scaleStyleRadii(n.style.radii, ls), Redact: true})
		}()
	}
	if n.decoration == decorationSwitchTrack {
		b.paintSwitchTrack(sc, n, opacity)
	} else if n.decoration == decorationGNOMECaptionButton {
		b.paintGNOMECaptionBackground(sc, n, s, opacity)
	} else if n.decoration == decorationWindowBorder {
		sc.AddQuad(scene.Quad{
			Bounds:      scene.Rect{W: float32(sc.Width), H: float32(sc.Height)},
			BorderColor: toSceneColor(b.th.Border, opacity),
			BorderWidth: 1,
		})
	} else if n.up != nil { // the window background is the scene clear color
		if (dyn.hasDyn && dyn.hasElev) || s.set[1]&sElevation != 0 {
			b.paintElevatedNode(sc, n, s, dyn, fadeScrim, fx.alpha, ls, opacity)
		} else {
			fill := s.bg
			if s.set[0]&(sBg|sDefaultBg) == 0 {
				fill = Transparent
			}
			if fadeScrim {
				fill.A *= fx.alpha
			}
			if s.set[1]&sShadow != 0 {
				if sh := s.shadowValue(); sh.Color.A > 0 {
					b.emitBoxShadow(sc, n, s.radii, sh, ls, opacity)
				}
			}
			if !uniformEdges(s.borderW) {
				b.paintEdgeBorder(sc, n, s, fill, opacity)
			} else if fill.A > 0 || (s.borderW[0] > 0 && s.borderC.A > 0 && s.set[0]&sBorderC != 0) {
				sc.AddQuad(scene.Quad{
					Bounds:      b.phys(n.bounds),
					Fill:        toSceneColor(fill, opacity),
					BorderColor: toSceneColor(s.borderC, opacity),
					BorderWidth: s.borderW[0] * ls,
					Radii:       scaleStyleRadii(s.radii, ls),
				})
			}
		}
	}
	if (b.transformed > 0 || b.effected > 0) && (n.kind == kindWebView || n.kind == kindTextField && !isEditor(n)) {
		if b.transformed > 0 {
			b.errorf("%s is inside a ContentTransform, which cannot hold a WebView or a text field other than an Editor",
				describeNode(n))
		} else {
			b.errorf("%s is inside a ScaleEffect or RotationEffect, which cannot hold a WebView or a text field other than an Editor",
				describeNode(n))
		}
	}
	clip := n.style.overflowX != overflowVisible || n.style.overflowY != overflowVisible
	if clip && n.kind == kindText {
		b.clipInsideBorder(sc, n, n.paddingBox())
	}
	switch n.kind {
	case kindText:
		b.paintText(sc, n, s.underline, opacity, clip)
	case kindTextField:
		if n.tf.multiline {
			b.paintArea(sc, n, opacity)
		} else {
			b.paintField(sc, n, opacity)
		}
	case kindCaptionIcon:
		b.paintCaptionIcon(sc, n, opacity)
	case kindIcon:
		b.paintIcon(sc, n, opacity)
	case kindWebView:
		b.paintWebView(sc, n, opacity)
	case kindImage:
		var snap imageLiveSnapshot
		if b.w.verify != nil && !b.w.rechecking {
			snap = verifyPureValue(b.w, "imagePaint", func() imageLiveSnapshot {
				rgba, key, ver := n.img.snapshot()
				return imageLiveSnapshot{rgba: rgba, key: key, version: ver}
			})
		} else {
			rgba, key, ver := n.img.snapshot()
			snap = imageLiveSnapshot{rgba: rgba, key: key, version: ver}
		}
		if rgba := snap.rgba; rgba != nil {
			key, ver := snap.key, snap.version
			box := n.contentBox()
			w, h := rgba.Rect.Dx(), rgba.Rect.Dy()
			dst := fitRect(box, w, h, n.fit)
			outer := n.normalizedOuterRadii(s)
			bw := s.borderW[0] * k
			var innerR, imgRadii [4]float32
			for i, r := range outer {
				innerR[i] = max(0, r-bw)
				imgRadii[i] = innerR[i] * b.scale
			}
			img := scene.Image{Bounds: b.phys(dst), Src: rgba, Key: key, Version: ver, Radii: imgRadii, Opacity: opacity}
			concentricClip := outer != ([4]float32{}) && (!radiiFitBox(innerR, dst) || dst != n.paddingBox())
			if !uniformEdges(s.borderW) || n.fit == FitCover && dst != box || concentricClip {
				// Clip to the exact concentric inner border contour when the
				// image overflows, borders are nonuniform, padding/fit shifts the
				// box, or large asymmetric inner radii would be re-clamped on dst.
				b.clipInsideBorder(sc, n, box)
				img.Radii = [4]float32{}
				sc.AddImage(img)
				sc.PopClip()
			} else {
				sc.AddImage(img)
			}
		}
	}
	if n.canvas != nil {
		b.paintCanvas(sc, n, opacity)
	}
	if clip && n.kind != kindText {
		b.clipInsideBorder(sc, n, n.paddingBox())
	}
	if n.ind != nil {
		b.paintIndicator(sc, n, opacity)
	}
	if n.transform.Scale != 0 {
		// Glides inside are relative to the content (layoutTarget): they
		// do not include those of the ancestors.
		flip := b.flip
		b.transformed, b.flip = b.transformed+1, Point{}
		defer func() { b.transformed, b.flip = b.transformed-1, flip }()
	}
	// A plain scroll container's children and ghosts are in its content
	// space: its offset moves them (ADR-096).
	xf, shift := sc.Transform(), n.scrollShift()
	shifted := xf
	if shift != (Point{}) {
		shifted = xf.Translate(shift.X*b.scale, shift.Y*b.scale)
		sc.SetTransform(shifted)
	}
	paintedPopups := n.up == nil && len(b.ghosts[""]) > 0 && b.paintPopupStack(sc, n, opacity)
	if !paintedPopups && len(n.children) > 0 {
		b.paintChildren(sc, n, opacity)
	}
	sc.SetTransform(xf)
	if !b.styleEffectRestart {
		if n.decoration == decorationTabIndicator {
			b.paintTabIndicator(sc, n, opacity) // in n's own space
		}
		if b.ghosts != nil {
			sc.SetTransform(shifted)
			b.paintGhosts(sc, n)
			sc.SetTransform(xf)
		}
		if n.scrollable {
			b.paintScrollbars(sc, n, opacity)
		}
	}
	if clip {
		sc.PopClip()
	}
	if !b.styleEffectRestart && (b.f.focusRings.shown != (focusRingIDs{}) || b.f.focusRings.fading != nil) && n.id != "" {
		b.paintFocusRing(sc, n, s, opacity)
	}
	if restoreTextColor {
		b.hasDynTextColor, b.dynTextColor = savedHasTextColor, savedTextColor
	}
}

// layoutText lays out a text node's plain or rich text.
func (b *builder) layoutText(n *node, st text.Style, opt text.LayoutOptions) *text.Paragraph {
	return layoutNodeTextWithScale(b.fonts, b.scale, b.effectiveTextScale(), n.nodeBuild, st, opt)
}

func layoutNodeTextWithScale(fonts *text.FontSystem, scale, textScale float32, n *nodeBuild, st text.Style, opt text.LayoutOptions) *text.Paragraph {
	if len(n.spans) > 0 {
		return fonts.LayoutRuns(n.text, richRunsWithScale(n.spans, n.ts, scale, textScale), st, opt)
	}
	return fonts.Layout(n.text, st, opt)
}

// paragraph lays out a text node's text for its final content width (in
// layout units: ContentTransforms draw the paragraph scaled).
func (b *builder) textWrapWidth(n *node) float32 {
	tree := b.tree
	if tree == nil && b.w != nil && b.w.hasPresentedLayout(n) {
		tree = b.w.tree
	}
	if tree != nil && ((n.slot != nil && n.slot.tree == tree && n.slot.lid == n.lid) ||
		(tree == b.tree && b.w != nil && b.w.verifying() && n.born != 0)) {
		if sz := tree.UnroundedSize(n.lid); sz.Width > 0 || sz.Height > 0 {
			l, _, r, _ := n.contentInsets()
			return max(sz.Width-l-r, 1/b.scale)
		}
	}
	return max(n.layoutContent(b.scale).Width, 1/b.scale)
}

func (b *builder) paragraphForWidth(n *node, wrapW float32) *text.Paragraph {
	// Use the same unrounded content width (minimum 1 physical pixel) as
	// textLeaf.Measure so line breaking never diverges after pixel snapping.
	st, opt := b.textOptions(n.ts, wrapW)
	return b.layoutText(n, st, opt)
}

func (b *builder) paragraph(n *node) *text.Paragraph {
	return b.paragraphForWidth(n, b.textWrapWidth(n))
}

func (b *builder) setNodeParagraph(n *node, wrapW float32) *text.Paragraph {
	p := b.paragraphForWidth(n, wrapW)
	n.para, n.paraWrapW = p, wrapW
	return p
}

func (b *builder) paintText(sc *scene.Scene, n *node, underline UnderlineStyle, opacity float32, clipped bool) {
	// A shared node keeps its paragraph: its width and text are unchanged.
	p := n.para
	if p == nil {
		wrapW := b.textWrapWidth(n)
		p = b.paragraphForWidth(n, wrapW)
		// Indicator repaints share nodes with an already presented frame.
		if !b.f.repainted {
			n.para, n.paraWrapW = p, wrapW
		}
	}
	cb, k := n.contentBox(), n.zoom
	ox, oy := cb.X*b.scale, cb.Y*b.scale
	var boxUnion scene.Rect
	var paintedBoxes, didLayer bool
	if len(n.spans) > 0 {
		boxUnion, paintedBoxes, didLayer = b.paintRichBoxes(sc, n, p, cb, ox, oy, k, opacity)
	}
	color := toSceneColor(b.effectiveTextColor(n), opacity)
	var sa, sb int
	var selectionColor scene.Color
	if n.selectable && n.id == b.w.selectionOwner {
		// Read selection on every paint, including immutable-node repaint frames.
		if sel := b.w.retainedTextSelection(n); sel != nil {
			sa, sb = sel.selRange()
			if sb != sa {
				selection := b.th.Selection
				if (n.id != b.w.focus || !b.w.winActive.value) && b.th.SelectionInactive != (Color{}) {
					selection = b.th.SelectionInactive
				}
				selectionColor = toSceneColor(selection, opacity)
			}
		}
	}
	addSelection := func(line *text.Line, lx float32) {
		if sb > sa && line.End > sa && line.Start < sb {
			for _, e := range line.RangeExtents(max(sa, line.Start), min(sb, line.End)) {
				sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: lx + k*e.Left, Y: oy + k*line.Top(), W: k * (e.Right - e.Left), H: k * line.Height},
					Fill: selectionColor})
			}
		}
	}
	if len(n.spans) > 0 && sb > sa {
		for i := range p.Lines {
			addSelection(&p.Lines[i], ox+lineOffset(n, cb.Width*b.scale, k*p.Lines[i].Width, p.Lines[i].RightToLeft))
		}
	}
	scaledSize := b.scaledFontSize(n.ts)
	for i := range p.Lines {
		line := &p.Lines[i]
		lx := ox + lineOffset(n, cb.Width*b.scale, k*line.Width, line.RightToLeft)
		if len(n.spans) == 0 {
			addSelection(line, lx)
		}
		baseline := oy + k*line.Baseline
		if len(n.spans) > 0 {
			b.paintRichLine(sc, n, line, lx, baseline, k, opacity, underline)
			continue
		}
		b.addGlyphs(sc, line, lx, baseline, scaledSize, k, color)
		if underline != UnderlineNone && !greeked(sc, k*scaledSize) {
			addTextUnderline(sc, line, line.Glyphs, lx, baseline, k, underline, color)
		}
	}
	if b.redacting && paintedBoxes {
		redactBounds := boxUnion
		if clipped {
			redactBounds = b.phys(n.paddingBox())
		}
		if xf := sc.Transform(); xf != scene.Identity {
			sc.SetTransform(scene.Identity)
			sc.AddQuad(scene.Quad{Bounds: xf.Rect(redactBounds).Inset(-1), Fill: toSceneColor(b.th.Text, 0), Redact: true})
			sc.SetTransform(xf)
		} else {
			sc.AddQuad(scene.Quad{Bounds: redactBounds.Inset(-1), Fill: toSceneColor(b.th.Text, 0), Redact: true})
		}
	}
	if didLayer {
		sc.PopLayer()
	}
}

// paintRichLine keeps readable runs together so their decorations are
// painted last. Bars need their own run size, even on a mixed-size line.
func (b *builder) paintRichLine(sc *scene.Scene, n *node, line *text.Line, x, baseline, k, opacity float32, underline UnderlineStyle) {
	for gs := line.Glyphs; len(gs) > 0; {
		size := gs[0].Size
		tiny := greeked(sc, k*size)
		end := 1
		for end < len(gs) && (gs[end].Size == size || !tiny && !greeked(sc, k*gs[end].Size)) {
			end++
		}
		part := *line
		part.Glyphs = gs[:end]
		if !tiny && end != len(line.Glyphs) {
			// A single run's underline uses the line's cached glyph bounds.
			part.GlyphLeft, part.GlyphRight = gs[0].X, gs[0].X
			for _, g := range part.Glyphs {
				part.GlyphLeft = min(part.GlyphLeft, g.X)
				part.GlyphRight = max(part.GlyphRight, g.X, g.X+g.Advance)
			}
		}
		b.addRichGlyphs(sc, n, &part, x, baseline, size, k, opacity, underline)
		gs = gs[end:]
	}
}

// lineOffset is the horizontal alignment offset of a line (physical px).
// Start and End follow the direction of the line's paragraph: a
// right-to-left paragraph starts on the right.
func lineOffset(n *node, width, lineWidth float32, rightToLeft bool) float32 {
	switch n.ts.align {
	case Center:
		return (width - lineWidth) / 2
	case End:
		if rightToLeft {
			return 0
		}
		return width - lineWidth
	}
	if rightToLeft {
		return width - lineWidth
	}
	return 0
}

// addGlyphs adds a line's glyphs, skipping lines and glyphs outside the
// current clip so long texts in scrolled or clipped boxes stay cheap. The
// margin of two font sizes covers ascenders, descenders and overhangs.
// Glyphs are drawn at their own size (Glyph.Size; size when unset), times
// k, the zoom of ContentTransforms around the text (the line was laid out
// unscaled); lines smaller than greekSize are drawn as a bar.
func (b *builder) addGlyphs(sc *scene.Scene, line *text.Line, x, baseline, size, k float32, color scene.Color) {
	clip := sc.CurrentClip()
	m := 2 * k * max(size, line.Ascent+line.Descent)
	if clip.Empty() || baseline+m < clip.Y || baseline-m > clip.Y+clip.H || len(line.Glyphs) == 0 {
		return
	}
	ss := sc.Transform().Scale // a static ScaleEffect's
	if greeked(sc, k*size) {
		g0, g1 := line.Glyphs[0], line.Glyphs[len(line.Glyphs)-1]
		x0, x1 := x+k*g0.X, x+k*(g1.X+g1.Advance)
		c := color
		c.A *= 0.5 // a bar is denser than the glyphs it stands for
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x0, Y: baseline - 0.5*k*size, W: x1 - x0, H: 0.4 * k * size}, Fill: c})
		return
	}
	gs := sc.GlyphBufferN(len(line.Glyphs)) // in sc's spare capacity
	for i, g := range line.Glyphs {
		if gx := x + k*g.X; gx+m < clip.X || gx-m > clip.X+clip.W {
			continue
		}
		size := size
		if g.Size > 0 {
			size = g.Size
		}
		size *= k
		switch b.fonts.ColorFormat(g.Face) {
		case text.ColorBitmap:
			// Emoji: a color bitmap drawn as an image, ignoring the text
			// color but not its opacity.
			// Rasterized at the scene's scale, which the bounds undo.
			if cg, ok := b.fonts.ColorGlyph(g.Face, g.ID, size*ss); ok {
				sc.AddGlyphs(gs) // the glyphs before it, in drawing order
				gs = nil
				sc.AddImage(scene.Image{
					Bounds: scene.Rect{X: x + k*g.X + cg.X/ss, Y: baseline + k*g.Y + cg.Y/ss, W: cg.W / ss, H: cg.H / ss},
					Src:    cg.Image, Key: cg.Key, Opacity: color.A,
				})
				continue
			}
		case text.ColorLayers:
			if layers := b.fonts.GlyphLayers(g.Face, g.ID); len(layers) != 0 {
				sc.AddGlyphs(gs)
				gs = nil
				for _, layer := range layers {
					sc.AddGlyph(scene.Glyph{
						Key:   scene.GlyphKey{Face: g.Face, Glyph: uint32(layer.Glyph), Size: size},
						X:     x + k*g.X,
						Y:     baseline + k*g.Y,
						Color: layer.Color(color),
					})
				}
				continue
			}
		}
		if len(gs) == cap(gs) {
			if len(gs) > 0 {
				sc.AddGlyphs(gs)
			}
			gs = sc.GlyphBufferN(len(line.Glyphs) - i)
		}
		gs = append(gs, scene.Glyph{
			Key:   scene.GlyphKey{Face: g.Face, Glyph: g.ID, Size: size},
			X:     x + k*g.X,
			Y:     baseline + k*g.Y,
			Color: color,
		})
	}
	sc.AddGlyphs(gs)
}

// greekSize is the font size in physical pixels below which zoomed out
// text is drawn as bars: its glyphs would be unreadable and cost as much.
const greekSize = 2

// greeked reports whether text of size, in physical pixels before sc's
// transform, is drawn as bars.
func greeked(sc *scene.Scene, size float32) bool { return size*sc.Transform().Scale < greekSize }

func (b *builder) paintField(sc *scene.Scene, n *node, opacity float32) {
	cb := n.fieldBox()
	focused := b.w.focus == n.id && n.id != ""
	ed := b.w.fieldEdit(n)
	value, color := n.value, b.effectiveTextColor(n)
	pre, preStart, caret := "", 0, 0
	if focused && ed != nil {
		value, caret = ed.text, ed.caret
		if p, pc := b.w.preeditIn(n); p != "" {
			pre = p
			value, preStart, caret = withPreedit(ed, p, pc)
		}
	}
	// at maps an offset of value to the drawn text: a secure field draws
	// bullets (the composition too), never the text itself.
	value, at, placeholder := fieldShown(n, value)
	if placeholder {
		color = b.th.TextMuted
	}
	p := b.fieldLayout(n, value)
	if !b.f.repainted {
		n.para = p
		if pre != "" {
			n.para = nil // laid out with the composition; editing maps offsets into ed.text
		}
	}
	if len(p.Lines) == 0 {
		return
	}
	line := &p.Lines[0]
	clip := n.paddingBox()
	if n.role == RoleSearchBox {
		clip = clip.Intersect(cb)
	}
	b.clipInsideBorder(sc, n, clip)
	defer sc.PopClip()
	baseline := cb.Y*b.scale + (cb.Height*b.scale-p.LineHeight)/2 + p.Baseline
	width, scroll, aff := cb.Width*b.scale, float32(0), text.AffinityStrong
	if focused && ed != nil {
		switch {
		case pre != "":
			aff = text.AffinityBefore // the caret follows the composition
		case !placeholder && !n.tf.secure:
			aff = ed.affinity
		}
		ed.ensureVisible(line, at(caret), aff, width)
		scroll = ed.scrollX
	}
	ox := cb.X*b.scale + fieldOrigin(line, width, scroll)
	if focused && ed != nil {
		if ed.hasSelection() && pre == "" {
			a, c := ed.selRange()
			for _, e := range line.RangeExtents(at(a), at(c)) {
				r := scene.Rect{X: ox + e.Left, Y: baseline - p.Baseline, W: e.Right - e.Left, H: p.LineHeight}
				sc.AddQuad(scene.Quad{Bounds: r, Fill: toSceneColor(b.th.Selection, opacity)})
			}
		}
	}
	scaledSize := b.scaledFontSize(n.ts)
	b.addGlyphs(sc, line, ox, baseline, scaledSize, 1, toSceneColor(color, opacity))
	if pre != "" {
		b.paintPreeditLine(sc, line, at(preStart), at(preStart+len(pre)), ox, baseline, scaledSize, 1, toSceneColor(color, opacity))
	}
	if focused && ed != nil && !n.disabled {
		cx := ox + line.CaretXAffinity(at(caret), aff) // the start edge before a placeholder
		r := scene.Rect{X: float32(math.Round(float64(cx))), Y: baseline - p.Baseline, W: max(1, b.scale), H: p.LineHeight}
		if !ed.hasSelection() || pre != "" {
			// A selection shows no insertion point, as in NSTextView and
			// browsers; the input method still places itself at it.
			sc.AddQuad(scene.Quad{Bounds: r, Fill: toSceneColor(b.effectiveTextColor(n), opacity)})
		}
		if !b.f.repainted {
			n.caret = b.logical(r)
		}
	}
}

// paintPreeditLine underlines the part [a, b) of line that holds the input
// method's composition (physical px; baseline is the line's baseline; k
// scales the line as in addGlyphs).
func (b *builder) paintPreeditLine(sc *scene.Scene, line *text.Line, a, c int, x, baseline, size, k float32, col scene.Color) {
	a, c = max(a, line.Start), min(c, line.End)
	if c <= a {
		return
	}
	size *= k
	for _, e := range line.RangeExtents(a, c) {
		if e.Right > e.Left {
			sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: x + k*e.Left, Y: baseline + size*0.12, W: k * (e.Right - e.Left), H: max(1, size/14)}, Fill: col})
		}
	}
}
