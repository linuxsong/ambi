package ui

import (
	"reflect"
	"time"
)

// paintBindingAllowed lists the style bits permitted inside PaintStyle
// callbacks and dynamic paint-phase bindings.
const paintBindingAllowed = sBg | sBorderC | sTextColor | sUnderline | sOpacity | sScaleEffect | sRotationEffect

const (
	paintMaskBg uint8 = 1 << iota
	paintMaskBorderC
	paintMaskTextColor
	paintMaskUnderline
	paintMaskOpacity
	paintMaskScaleEffect
	paintMaskRotationEffect
)

func packPaintMask(set uint64) uint8 {
	var m uint8
	if set&sBg != 0 {
		m |= paintMaskBg
	}
	if set&sBorderC != 0 {
		m |= paintMaskBorderC
	}
	if set&sTextColor != 0 {
		m |= paintMaskTextColor
	}
	if set&sUnderline != 0 {
		m |= paintMaskUnderline
	}
	if set&sOpacity != 0 {
		m |= paintMaskOpacity
	}
	if set&sScaleEffect != 0 {
		m |= paintMaskScaleEffect
	}
	if set&sRotationEffect != 0 {
		m |= paintMaskRotationEffect
	}
	return m
}

func unpackPaintMask(m uint8) uint64 {
	var set uint64
	if m&paintMaskBg != 0 {
		set |= sBg
	}
	if m&paintMaskBorderC != 0 {
		set |= sBorderC
	}
	if m&paintMaskTextColor != 0 {
		set |= sTextColor
	}
	if m&paintMaskUnderline != 0 {
		set |= sUnderline
	}
	if m&paintMaskOpacity != 0 {
		set |= sOpacity
	}
	if m&paintMaskScaleEffect != 0 {
		set |= sScaleEffect
	}
	if m&paintMaskRotationEffect != 0 {
		set |= sRotationEffect
	}
	return set
}

// paintBindings holds sparse dynamic paint-phase bindings attached via
// semAttrs so elements without bindings pay zero bytes.
type paintBindings struct {
	bg             Source[Color]
	borderC        Source[Color]
	textColor      Source[Color]
	opacity        Source[float32]
	scaleEffect    Source[float32]
	rotationEffect Source[float32]
	styles         []func(at FrameClock, s *Style)
}

func (p *paintBindings) empty() bool {
	return p == nil || p.bg == nil && p.borderC == nil && p.textColor == nil &&
		p.opacity == nil && p.scaleEffect == nil && p.rotationEffect == nil && len(p.styles) == 0
}

// Keep discovery on the slot's node version, never on the declaration.
// Shared builds and placement copies retain these immutable flags.
const (
	nodeStyleProbed = nodePressStyle << 1
	nodeStyleEffect = nodeStyleProbed << 1
)

func (n *node) hasDynamicEffect() bool {
	p := n.paintBindings()
	return p != nil && (p.scaleEffect != nil || p.rotationEffect != nil || n.buildFlags&nodeStyleEffect != 0)
}

// probeStyleEffect runs once per new build, before ink is summarized.
// Even a node outside the clip can scale into it. Read without subscribing,
// updating Derived caches or requesting animation frames.
func (b *builder) probeStyleEffect(n *node) {
	n.buildFlags |= nodeStyleProbed
	if n.hidden || n.hasDynamicEffect() {
		return
	}
	c := &b.bindClock
	*c = paintClock{b: b}
	checking := b.w.rechecking
	b.w.rechecking = true
	defer func() {
		b.w.rechecking = checking
		c.b = nil
	}()
	for _, fn := range n.attrs.paint.styles {
		var s Style
		fn(c, &s)
		if s.set[0]&(sScaleEffect|sRotationEffect) != 0 {
			n.buildFlags |= nodeStyleEffect
			return
		}
	}
}

func (b *base) ensurePaintBindings() *paintBindings {
	a := b.attrs()
	if a.paint == nil {
		a.paint = &paintBindings{}
	}
	return a.paint
}

func (b *base) maybeClearPaintBindings() {
	if b.sem != nil && b.sem.paint != nil && b.sem.paint.empty() {
		b.sem.paint = nil
	}
}

func (b *base) bindBg(src Source[Color]) {
	if src == nil {
		if b.sem != nil && b.sem.paint != nil {
			b.sem.paint.bg = nil
			b.maybeClearPaintBindings()
		}
		return
	}
	b.ensurePaintBindings().bg = src
}

func (b *base) bindBorderColor(src Source[Color]) {
	if src == nil {
		if b.sem != nil && b.sem.paint != nil {
			b.sem.paint.borderC = nil
			b.maybeClearPaintBindings()
		}
		return
	}
	b.ensurePaintBindings().borderC = src
}

func (b *base) bindTextColor(src Source[Color]) {
	if src == nil {
		if b.sem != nil && b.sem.paint != nil {
			b.sem.paint.textColor = nil
			b.maybeClearPaintBindings()
		}
		return
	}
	b.ensurePaintBindings().textColor = src
}

// Sources can be pointers or read-only value adapters.
func isNilSource[T any](src Source[T]) bool {
	v := reflect.ValueOf(src)
	return src == nil || v.Kind() == reflect.Pointer && v.IsNil()
}

func (b *base) bindOpacity(src Source[float32]) {
	if isNilSource(src) {
		if b.sem != nil && b.sem.paint != nil {
			b.sem.paint.opacity = nil
			b.maybeClearPaintBindings()
		}
		return
	}
	b.ensurePaintBindings().opacity = src
}

func (b *base) bindScaleEffect(src Source[float32]) {
	if src == nil {
		if b.sem != nil && b.sem.paint != nil {
			b.sem.paint.scaleEffect = nil
			b.maybeClearPaintBindings()
		}
		return
	}
	b.ensurePaintBindings().scaleEffect = src
}

func (b *base) bindRotationEffect(src Source[float32]) {
	if src == nil {
		if b.sem != nil && b.sem.paint != nil {
			b.sem.paint.rotationEffect = nil
			b.maybeClearPaintBindings()
		}
		return
	}
	b.ensurePaintBindings().rotationEffect = src
}

func (b *base) addPaintStyle(fn func(at FrameClock, s *Style)) {
	if fn == nil {
		return
	}
	pb := b.ensurePaintBindings()
	pb.styles = append(pb.styles, fn)
}

func (n *node) paintBindings() *paintBindings {
	if n.attrs == nil {
		return nil
	}
	return n.attrs.paint
}

func (n *node) hasPaintBindings() bool {
	return n.attrs != nil && n.attrs.paint != nil
}

// copyAttrsWithPaintStateMask stores the active state-style bitmask on n.attrs
// without mutating a shared element semAttrs.
func (n *node) copyAttrsWithPaintStateMask(mask uint64) {
	packed := packPaintMask(mask & paintBindingAllowed)
	if packed == 0 {
		return
	}
	if n.attrs == nil {
		n.attrs = &semAttrs{paintStateMask: packed}
		return
	}
	if n.attrs.paintStateMask == packed {
		return
	}
	c := *n.attrs
	c.paintStateMask = packed
	n.attrs = &c
}

// framePaintDyn holds per-frame state created only when dynamic paint
// bindings are evaluated, keeping frames without bindings zero-cost.
type framePaintDyn struct {
	textColors    map[*node]Color
	zeroOpacity   map[*node]bool
	zeroHostScale map[*node]bool
	underlines    map[*node]UnderlineStyle
	stateMasks    map[*node]uint64
}

func (f *frame) ensurePaintDyn() *framePaintDyn {
	if f.paintDyn == nil {
		f.paintDyn = &framePaintDyn{}
	}
	return f.paintDyn
}

func (f *frame) resetPaintDynForPaint() {
	if f.paintDyn == nil {
		return
	}
	if len(f.paintDyn.stateMasks) == 0 {
		f.paintDyn = nil
		return
	}
	f.paintDyn.textColors = nil
	f.paintDyn.zeroOpacity = nil
	f.paintDyn.zeroHostScale = nil
	f.paintDyn.underlines = nil
}

func (f *frame) hasDynTextColors() bool {
	return f.paintDyn != nil && len(f.paintDyn.textColors) > 0
}

func (f *frame) paintStateMask(n *node) uint64 {
	if f.paintDyn != nil && f.paintDyn.stateMasks != nil {
		if mask, ok := f.paintDyn.stateMasks[n]; ok {
			return mask
		}
	}
	if n.attrs != nil && n.attrs.paintStateMask != 0 {
		return unpackPaintMask(n.attrs.paintStateMask)
	}
	return 0
}

func (f *frame) setPaintStateMask(n *node, mask uint64) {
	mask &= paintBindingAllowed
	var base uint64
	if n.attrs != nil && n.attrs.paintStateMask != 0 {
		base = unpackPaintMask(n.attrs.paintStateMask)
	}
	if mask == base {
		if f.paintDyn != nil && f.paintDyn.stateMasks != nil {
			delete(f.paintDyn.stateMasks, n)
		}
		return
	}
	d := f.ensurePaintDyn()
	if d.stateMasks == nil {
		d.stateMasks = make(map[*node]uint64)
	}
	d.stateMasks[n] = mask
}

func (f *frame) opacityZero(n *node) bool {
	if f.paintDyn != nil && f.paintDyn.zeroOpacity != nil {
		if zero, ok := f.paintDyn.zeroOpacity[n]; ok {
			return zero
		}
	}
	return n.style.set[0]&sOpacity != 0 && n.style.opacity <= 0
}

func (f *frame) hostScaleOverrides() map[*node]bool {
	if f == nil || f.paintDyn == nil {
		return nil
	}
	return f.paintDyn.zeroHostScale
}

func (f *frame) hostScaleZero(n *node) bool {
	if zero, ok := f.hostScaleOverrides()[n]; ok {
		return zero
	}
	scale, _ := n.style.effectTransform()
	return scale <= 0
}

func (f *frame) hasHostVisibilityOverrides() bool {
	return f.paintDyn != nil && (len(f.paintDyn.zeroOpacity) != 0 || len(f.paintDyn.zeroHostScale) != 0)
}

func (f *frame) opacityAffectsSemanticsOrHost(n *node) bool {
	return f.subtreeMayHaveSemantics(n) || f.subtreeHasHost(n)
}

func (f *frame) subtreeHasHost(n *node) bool {
	for _, h := range f.hosts {
		if f.contains(n, h) {
			return true
		}
	}
	return false
}

func (f *frame) subtreeMayHaveSemantics(n *node) bool {
	if n.isHidden() || (n.attrs != nil && n.attrs.exposure == semanticHidden) {
		return false
	}
	switch n.kind {
	case kindIcon:
		return n.id != "" || n.hasLabel
	case kindImage, kindTextField, kindWebView:
		return true
	case kindText:
		if !n.labelText || n.hasTextClick() {
			return true
		}
		// A suppressed text node can still contribute both the label and
		// the private bit of a control (semBuilder.control/collectText).
		for p := f.parent(n); p != nil; p = f.parent(p) {
			if p.isHidden() || p.attrs != nil && p.attrs.exposure == semanticHidden {
				break
			}
			// semBuilder exposes independent body text even under an explicit label.
			if semanticLabelBoundary(p) {
				return true
			}
			if p.hasLabel {
				continue
			}
			switch p.role {
			case RoleButton, RoleCheckbox, RoleRadio, RoleCell, RoleGridCell, RoleColumnHeader, RoleHeading, RoleTreeItem:
				return true
			case RoleRow:
				if p.attrs != nil && p.attrs.row {
					return true
				}
			}
		}
		return false
	default:
		if !(n.role == RoleNone && (n.id == "" || n.attrs != nil && n.attrs.exposure == semanticChildrenOnly)) {
			return true
		}
		if n.presentational {
			return false
		}
		for _, c := range n.children {
			if f.subtreeMayHaveSemantics(c) {
				return true
			}
		}
		return false
	}
}

// paintClock is a zero-allocation FrameClock reused across painted nodes
// with dynamic bindings. It tracks Source reads into valuePaint keyed by
// the node's stable layout slot so offscreen nodes hold zero subscriptions.
type paintClock struct {
	b      *builder
	slot   *nodeSlot
	track  bool
	moving bool
}

func (*paintClock) readContextMarker() {}

func (c *paintClock) frameTime() time.Time {
	if c == nil || c.b == nil {
		return time.Time{}
	}
	checkDerivedFrameTime(c.b.w.app.values)
	return c.b.now
}

func (c *paintClock) stillMoving() {
	if c != nil && c.b != nil {
		c.moving = true
	}
}

type paintEvalResult struct {
	scale, rotation float32
	hasEffect       bool
	animOpacity     float32
	effectMoving    bool
	dynTextColor    bool
	dynUnderline    bool
	dynBg           bool
	hasElev         bool
	elevDynBg       bool
}

func applyPaintBindingValues(dst *Style, src *Style) {
	set := src.set[0] & paintBindingAllowed
	if set&sBg != 0 {
		dst.bg = src.bg
	}
	if set&sBorderC != 0 {
		dst.borderC = src.borderC
	}
	if set&sTextColor != 0 {
		dst.textColor = src.textColor
	}
	if set&sUnderline != 0 {
		dst.underline = src.underline
	}
	if set&sOpacity != 0 {
		dst.opacity = src.opacity
	}
	dst.set[0] |= set
}

func (b *builder) evalPaintBindings(n *node, baseStyle *Style, dst *Style) (res paintEvalResult, ok bool) {
	pb := n.paintBindings()
	res.animOpacity = -1
	if frameMetricsEnabled && !b.uncull {
		b.w.metricCount(metricPaintBindings, 1)
	}
	c := &b.bindClock
	*c = paintClock{b: b, slot: n.slot, track: !b.uncull && !b.w.verifying()}
	defer func() {
		c.b, c.slot = nil, nil
	}()

	var dyn Style
	var dynScale float32 = 1
	var dynRot float32
	if pb.bg != nil {
		dyn.Background(pb.bg.readSource(c))
	}
	if pb.borderC != nil {
		dyn.BorderColor(pb.borderC.readSource(c))
	}
	if pb.textColor != nil {
		dyn.TextColor(pb.textColor.readSource(c))
	}
	if pb.opacity != nil {
		dyn.Opacity(pb.opacity.readSource(c))
	}
	if pb.scaleEffect != nil {
		dynScale = max(finiteOr(pb.scaleEffect.readSource(c), 1), 0)
		dyn.set[0] |= sScaleEffect
	}
	if pb.rotationEffect != nil {
		dynRot = finiteOr(pb.rotationEffect.readSource(c), 0)
		dyn.set[0] |= sRotationEffect
	}

	for _, fn := range pb.styles {
		if fn == nil {
			continue
		}
		var r Style
		fn(c, &r)
		if r.set[0]&^paintBindingAllowed != 0 || r.set[1] != 0 {
			b.errorf("PaintStyle on %s can only set paint properties (Background, BorderColor, TextColor, Opacity, ScaleEffect, RotationEffect, Underline)", describeNode(n))
			return paintEvalResult{}, false
		}
		applyPaintBindingValues(&dyn, &r)
		if r.set[0]&(sScaleEffect|sRotationEffect) != 0 {
			if !b.uncull && !n.hasDynamicEffect() {
				// The cached ink is no longer conservative. Stop this paint
				// and probe every occurrence before summarizing fresh nodes.
				b.styleEffectRestart = true
				if b.f.repainted {
					b.paintNeedsRebuild, b.paintRebuildReason = true, fallbackStyle
				}
				return paintEvalResult{}, false
			}
			es, er := r.effectTransform()
			if r.set[0]&sScaleEffect != 0 {
				dynScale = es
			}
			if r.set[0]&sRotationEffect != 0 {
				dynRot = er
			}
		}
	}

	if c.moving {
		b.paintMoving = true
	}

	stateMask := b.f.paintStateMask(n)
	eff := dyn.set[0] &^ stateMask

	if baseStyle.set[0]&(sScaleEffect|sRotationEffect) != 0 {
		res.scale, res.rotation = baseStyle.effectTransform()
	} else {
		res.scale, res.rotation = 1, 0
	}
	if dst != baseStyle {
		*dst = *baseStyle
	}
	if eff != 0 {
		if eff&sBg != 0 {
			dst.bg = dyn.bg
			res.dynBg = true
		}
		if eff&sBorderC != 0 {
			dst.borderC = dyn.borderC
		}
		if eff&sTextColor != 0 {
			dst.textColor = dyn.textColor
			res.dynTextColor = true
		}
		if eff&sUnderline != 0 {
			dst.underline = dyn.underline
			res.dynUnderline = true
		}
		if eff&sOpacity != 0 {
			dst.opacity = dyn.opacity
		}
		dst.set[0] |= eff
	}

	if eff&sScaleEffect != 0 {
		res.scale = dynScale
	}
	if eff&sRotationEffect != 0 {
		res.rotation = dynRot
	}
	res.hasEffect = dst.set[0]&(sScaleEffect|sRotationEffect) != 0
	if c.moving && eff&(sScaleEffect|sRotationEffect) != 0 {
		res.effectMoving = true
	}

	hasElev := dst.set[1]&sElevation != 0
	res.hasElev = hasElev
	if hasElev {
		res.elevDynBg = eff&sBg != 0
	}

	if n.kind != kindText && n.id != "" && dst.set[0]&sTransition != 0 && dst.transition > 0 {
		if eff&(sScaleEffect|sRotationEffect) != 0 {
			m := dst.motionValues()
			m.effect.scale = res.scale
			m.effect.rotation = res.rotation
			dst.setMotion(m)
		}
		if st := b.w.states[n.id]; st != nil {
			local := *st
			if staged, exists := b.bindingAnims[st]; exists {
				local.anim = staged
			} else if st.anim != nil {
				anim := *st.anim
				local.anim = &anim
			}
			targetSet0, targetBG, targetBorder, targetText := dst.set[0], dst.bg, dst.borderC, dst.textColor
			targetScale, targetRot := res.scale, res.rotation
			targetBg, targetBgSet := dst.bg, dst.set[0]&(sBg|sDefaultBg) != 0
			if hasElev {
				elev := resolveElevation(dst, b.th, res.elevDynBg)
				targetBg, targetBgSet = elev.bg, elev.bgSet
			}
			animOpacity, moving, effectMoving, wakeAt := b.animateWithTargetBg(dst, &local, targetBg, targetBgSet)
			if b.bindingAnims == nil {
				b.bindingAnims = make(map[*elemState]*transitions)
			}
			b.bindingAnims[st] = local.anim
			if animOpacity >= 0 {
				res.animOpacity = animOpacity
			}
			if moving {
				b.paintMoving = true
			} else if !wakeAt.IsZero() {
				b.f.noteDelayWake(wakeAt)
			}
			curScale, curRot := dst.effectTransform()
			if curScale != targetScale || curRot != targetRot {
				res.scale, res.rotation = curScale, curRot
				res.hasEffect = true
				if effectMoving {
					res.effectMoving = true
				}
			}
			// If a transition changes bg/text/underline compared to baseStyle,
			// ensure downstream paint sees them cleanly.
			if dst.set[0]&sBg != 0 && (dst.bg != targetBG || dst.set[0]&sBg != targetSet0&sBg) {
				res.dynBg = true
			}
			if dst.set[0]&sTextColor != 0 && (dst.textColor != targetText || dst.set[0]&sTextColor != targetSet0&sTextColor) {
				res.dynTextColor = true
			}
			_ = targetBorder
		}
	}
	return res, true
}

//go:noinline
func (b *builder) applyPaintBindings(n *node, baseStyle *Style, dst *Style) (paintNodeDyn, bool) {
	if b.hasDynTextColor && len(b.f.textColorLayers) > 0 {
		if boundary, ok := b.f.textColorLayers[n]; ok && !boundary.inherited {
			b.hasDynTextColor = false
		}
	}
	if b.hasDynTextColor && len(b.f.themeScopes) > 0 && b.f.themeScopes[n.nodeBuild] != nil {
		b.hasDynTextColor = false
	}
	dynRes, ok := b.evalPaintBindings(n, baseStyle, dst)
	if !ok {
		return paintNodeDyn{}, false
	}
	if dynRes.dynTextColor {
		b.hasDynTextColor, b.dynTextColor = true, dst.textColor
		d := b.f.ensurePaintDyn()
		if d.textColors == nil {
			d.textColors = make(map[*node]Color)
		}
		d.textColors[n] = dst.textColor
	} else if dst.set[0]&sTextColor != 0 {
		b.hasDynTextColor = false
	}
	if dynRes.dynUnderline && n.kind == kindText {
		d := b.f.ensurePaintDyn()
		if d.underlines == nil {
			d.underlines = make(map[*node]UnderlineStyle)
		}
		d.underlines[n] = dst.underline
	}
	own := float32(1)
	switch {
	case dynRes.animOpacity >= 0:
		own = dynRes.animOpacity
	case n.fading:
		own = n.fade
	case dst.set[0]&sOpacity != 0:
		own = dst.opacity
	}
	staticZero := n.style.set[0]&sOpacity != 0 && n.style.opacity <= 0
	dynZero := own <= 0
	if dynZero != staticZero {
		d := b.f.ensurePaintDyn()
		if d.zeroOpacity == nil {
			d.zeroOpacity = make(map[*node]bool)
		}
		d.zeroOpacity[n] = dynZero
	}
	if b.f.repainted && !b.uncull && !b.paintNeedsRebuild && dynZero != b.w.presented.opacityZero(n) && b.f.opacityAffectsSemanticsOrHost(n) {
		b.paintNeedsRebuild = true
		b.paintRebuildReason = fallbackStyle
	}
	// Scale affects host visibility but leaves semantics unchanged. Keep only
	// overrides on host paths, including a positive sample over a static zero.
	if dynRes.hasEffect && len(b.f.hosts) != 0 && !b.uncull {
		scale, _ := n.style.effectTransform()
		if (dynRes.scale <= 0) != (scale <= 0) && b.f.subtreeHasHost(n) {
			d := b.f.ensurePaintDyn()
			if d.zeroHostScale == nil {
				d.zeroHostScale = make(map[*node]bool)
			}
			d.zeroHostScale[n] = dynRes.scale <= 0
		}
	}
	return paintNodeDyn{
		animOpacity:  dynRes.animOpacity,
		scale:        dynRes.scale,
		rot:          dynRes.rotation,
		effectMoving: dynRes.effectMoving,
		hasDyn:       true,
		hasElev:      dynRes.hasElev,
		elevDynBg:    dynRes.elevDynBg,
	}, true
}

func commitBindingAnimsMap(anims map[*elemState]*transitions) {
	for st, anim := range anims {
		st.anim = anim
	}
}

func (b *builder) commitBindingAnims() {
	commitBindingAnimsMap(b.bindingAnims)
	clear(b.bindingAnims)
}
