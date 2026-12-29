package core

import (
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

// nodeHasLiveMovingScale reports whether n's committed scale transition channel
// is actively moving on the presented frame (sole SSOT for HitTest/Unmap/Scrollbar/Editable).
func nodeHasLiveMovingScale(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.anim != nil && n.cold.anim.channels[animChScale].phase == animMoving
}

// paintWantScaleLayer reports whether n wants a moving-scale composite layer
// during the current frame (reading staged styleTx state before PONR commit).
func (p *framePipeline) paintWantScaleLayer(n *RenderNode) bool {
	if n != nil && p != nil && p.styleTx.active {
		if idx, ok := p.styleTx.animIndex[n.id]; ok {
			e := &p.styleTx.animEntries[idx]
			return !e.clearAnim && e.hasNextAnim && e.nextAnim.channels[animChScale].phase == animMoving
		}
	}
	return nodeHasLiveMovingScale(n)
}

// --- 6-Channel Style Transition Engine ---

type styleChannelTargets struct {
	bg      ResolvedColor
	border  ResolvedColor
	text    ResolvedColor
	opacity float32
	scale   float32
	rot     float32
}

func extractStyleChannelTargets(rs *resolvedStyle, th *Theme, inheritedText Color) styleChannelTargets {
	var zero resolvedStyle
	if rs == nil {
		rs = &zero
	}
	elev := resolveElevation(rs, th)
	bg := elev.bg
	if !elev.bgSet {
		bg = ResolvedColor{}
	}
	border := ResolvedColor{}
	if rs.set[0]&sBorderC != 0 {
		border = rs.resolveBorderColor(th)
	}
	var textC ResolvedColor
	if rs.set[0]&sTextColor != 0 {
		textC = rs.resolveTextColor(th)
	} else {
		textC = inheritedText.Resolve(th)
	}
	op := styleEffectiveOpacity(rs)
	sc, rot := styleEffectiveScaleRotation(rs)
	return styleChannelTargets{
		bg:      bg,
		border:  border,
		text:    textC,
		opacity: op,
		scale:   sc,
		rot:     rot,
	}
}

func colorToVec4(c ResolvedColor) vec4 { return vec4{c.R, c.G, c.B, c.A} }

func vec4ToResolvedColor(v vec4) ResolvedColor {
	return ResolvedColor{
		R: clamp01Finite(v[0]),
		G: clamp01Finite(v[1]),
		B: clamp01Finite(v[2]),
		A: clamp01Finite(v[3]),
	}
}

func channelAxis(k animChannelKind) motionEpochAxis {
	if k == animChScale || k == animChRotation {
		return motionAxisMovement
	}
	return motionAxisAllMotion
}

func channelDims(k animChannelKind) uint8 {
	if k <= animChText {
		return 4
	}
	return 1
}

func channelTargetVec(t styleChannelTargets, k animChannelKind) vec4 {
	switch k {
	case animChBg:
		return colorToVec4(t.bg)
	case animChBorder:
		return colorToVec4(t.border)
	case animChText:
		return colorToVec4(t.text)
	case animChOpacity:
		return vec4{t.opacity}
	case animChScale:
		return vec4{t.scale}
	case animChRotation:
		return vec4{t.rot}
	default:
		return vec4{}
	}
}

func stepStyleTransitionChannel(
	ch *animChannel,
	prevAnim *nodeAnimCold,
	k animChannelKind,
	oldTargets, nextTargets styleChannelTargets,
	hasOld bool,
	mode platform.MotionMode,
	epoch motionEpochState,
	now time.Time,
	dur, delay time.Duration,
	ease Easing,
) (vec4, animPhase, time.Time) {
	axis := channelAxis(k)
	dims := channelDims(k)
	verMatch := prevAnim == nil ||
		(axis == motionAxisAllMotion && prevAnim.styleAllMotionVer == epoch.allMotionVersion) ||
		(axis == motionAxisMovement && prevAnim.styleMovementVer == epoch.movementVersion)
	allowed := motionModeAllowsAxis(mode, axis)
	toVec := channelTargetVec(nextTargets, k)

	if ch.phase != animSettled && (!verMatch || !allowed) {
		snappedFrom := ch.to
		*ch = animChannel{}
		if !allowed || dur <= 0 || snappedFrom == toVec {
			return vec4{}, animSettled, time.Time{}
		}
		ch.startTo(snappedFrom, toVec, vec4{}, dims, now, dur, delay, ease)
	} else if ch.phase != animSettled && ch.to != toVec {
		if dur <= 0 || !allowed {
			*ch = animChannel{}
		} else {
			curVal, curVel, _ := ch.sample(now)
			ch.startTo(curVal, toVec, curVel, dims, now, dur, delay, ease)
		}
	} else if ch.phase == animSettled && hasOld && dur > 0 && allowed {
		fromVec := channelTargetVec(oldTargets, k)
		if fromVec != toVec {
			ch.startTo(fromVec, toVec, vec4{}, dims, now, dur, delay, ease)
		}
	}
	if ch.phase == animSettled {
		return vec4{}, animSettled, time.Time{}
	}
	val, _, ph := ch.sample(now)
	if ph == animSettled {
		*ch = animChannel{}
		return vec4{}, animSettled, time.Time{}
	}
	ch.phase = ph
	return val, ph, ch.start
}

func (p *framePipeline) applyStyleTransitions(
	n *RenderNode,
	dyn *dynamicStyleCold,
	prevRS *resolvedStyle,
	hadResolved bool,
	nextCtx *inheritedStyleCtx,
	nextHasRaw bool,
	nextRaw Color,
) (effChanged bool, textTransColor Color, hasTextTrans bool) {
	dst := &dyn.resolved
	tx := &p.styleTx
	entry := tx.ensureDynEntry(n)
	if entry != nil {
		entry.hasTarget = true
		entry.targetResolved = *dst
		entry.targetHasRawText = nextHasRaw
		entry.targetRawText = nextRaw
		entry.targetOpacity = n.opacity
		entry.targetTheme = nextCtx.theme
		entry.targetDir = nextCtx.layoutDir
		entry.retiredToStatic = false
	}

	var prevAnim *nodeAnimCold
	if n.cold != nil {
		prevAnim = n.cold.anim
	}
	if n.flags&flagStylePresented == 0 || n.flags&flagStyleHidden != 0 {
		dyn.hasEffOverride = false
		dyn.effScale = 0
		dyn.effRotation = 0
		if prevAnim != nil || tx.hasAnimEntry(n.id) {
			p.stageAnimClear(n)
		}
		return false, Color{}, false
	}

	hasTransDur := dst.set[0]&sTransition != 0 && dst.transition > 0
	if !hasTransDur && prevAnim == nil {
		dyn.hasEffOverride = false
		dyn.effScale = 0
		dyn.effRotation = 0
		if tx.hasAnimEntry(n.id) {
			p.stageAnimClear(n)
		}
		return false, Color{}, false
	}

	var oldTargets styleChannelTargets
	hasOld := false
	if prev, ok := p.tree.presented.prevMap[n.id]; ok {
		var oldRS *resolvedStyle
		if prev.hasStyle {
			oldRS = &prev.rs
		}
		oldTargets = extractStyleChannelTargets(oldRS, prev.theme, prev.effInheritedText)
		hasOld = true
	} else if hadResolved {
		oldTheme := nodePresentedTheme(p.tree, n)
		oldInh := nodePresentedInheritedRawTextColor(p.tree, n)
		oldTargets = extractStyleChannelTargets(prevRS, oldTheme, oldInh)
		hasOld = true
	}
	nextTargets := extractStyleChannelTargets(dst, nextCtx.theme, nextCtx.textColor)

	mode := p.effectiveMotionMode()
	epoch := p.effectiveMotionEpoch()
	now := p.now
	dur := time.Duration(0)
	if hasTransDur {
		dur = time.Duration(float64(dst.transition) * float64(time.Second))
	}
	delay := time.Duration(0)
	if dst.set[0]&sDelay != 0 && dst.delay > 0 {
		delay = time.Duration(float64(dst.delay) * float64(time.Second))
	}
	ease := dst.resolvedEase()

	dyn.hasEffOverride = false
	dyn.effScale = 0
	dyn.effRotation = 0

	var nextAnim nodeAnimCold
	if prevAnim != nil {
		nextAnim = *prevAnim
	}
	// Capture pure logical target values BEFORE applySampledChannelValue overwrites dst/n.opacity.
	nextAnim.targetResolved = *dst
	nextAnim.targetHasRawText = nextHasRaw
	if nextHasRaw {
		nextAnim.targetRawText = nextRaw
	} else {
		nextAnim.targetRawText = Color{}
	}
	nextAnim.targetOpacity = n.opacity
	nextAnim.hasTarget = true
	anyActive := false
	anyMoving := false
	var earliestDelay time.Time

	for k := range animChannelCount {
		val, ph, startAt := stepStyleTransitionChannel(
			&nextAnim.channels[k], prevAnim, k, oldTargets, nextTargets,
			hasOld, mode, epoch, now, dur, delay, ease,
		)
		if ph == animSettled {
			continue
		}
		anyActive = true
		if ph == animMoving {
			anyMoving = true
		} else {
			earliestDelay = minNonZeroTime(earliestDelay, startAt)
		}
		if applySampledChannelValue(n, dyn, k, val, &textTransColor, &hasTextTrans) {
			effChanged = true
		}
	}

	nextAnim.styleAllMotionVer = epoch.allMotionVersion
	nextAnim.styleMovementVer = epoch.movementVersion
	if nextAnim.channels[animChScale].phase == animSettled && nextAnim.channels[animChRotation].phase == animSettled {
		dyn.hasEffOverride = false
	}

	if !anyActive {
		if prevAnim != nil || tx.hasAnimEntry(n.id) {
			p.stageAnimClear(n)
		}
		return effChanged, textTransColor, hasTextTrans
	}
	if tx.active {
		e := tx.upsertAnimEntry(n)
		*e = animTxEntry{
			id:          n.id,
			node:        n,
			hasNextAnim: true,
			nextAnim:    nextAnim,
			moving:      anyMoving,
			delayAt:     earliestDelay,
		}
	}
	return effChanged, textTransColor, hasTextTrans
}

func (tx *styleFrameTx) upsertAnimEntry(n *RenderNode) *animTxEntry {
	if idx, ok := tx.animIndex[n.id]; ok {
		return &tx.animEntries[idx]
	}
	if tx.animIndex == nil {
		tx.animIndex = make(map[NodeID]int, 8)
	}
	idx := len(tx.animEntries)
	tx.animEntries = append(tx.animEntries, animTxEntry{id: n.id, node: n})
	tx.animIndex[n.id] = idx
	return &tx.animEntries[idx]
}

func (p *framePipeline) stageAnimClear(n *RenderNode) {
	if p == nil || !p.styleTx.active || n == nil {
		return
	}
	e := p.styleTx.upsertAnimEntry(n)
	*e = animTxEntry{
		id:        n.id,
		node:      n,
		clearAnim: true,
	}
}

func applySampledChannelValue(
	n *RenderNode,
	dyn *dynamicStyleCold,
	k animChannelKind,
	val vec4,
	textTransColor *Color,
	hasTextTrans *bool,
) (effChanged bool) {
	dst := &dyn.resolved
	switch k {
	case animChBg:
		dst.bg = vec4ToResolvedColor(val)
		dst.colorTokens = dst.colorTokens.with(colorTokenSlotBg, colorTokenLiteral)
		dst.set[0] = (dst.set[0] &^ sDefaultBg) | sBg
	case animChBorder:
		dst.borderC = vec4ToResolvedColor(val)
		dst.colorTokens = dst.colorTokens.with(colorTokenSlotBorder, colorTokenLiteral)
		dst.set[0] |= sBorderC
	case animChText:
		rc := vec4ToResolvedColor(val)
		dst.textColor = rc
		dst.colorTokens = dst.colorTokens.with(colorTokenSlotText, colorTokenLiteral)
		dst.set[0] |= sTextColor
		*textTransColor = rc.Color()
		*hasTextTrans = true
	case animChOpacity:
		op := clamp01Finite(val[0])
		dst.opacity = op
		dst.set[0] |= sOpacity
		n.opacity = op
	case animChScale:
		if !dyn.hasEffOverride {
			es, er := styleEffectiveScaleRotation(dst)
			dyn.effScale, dyn.effRotation = es, er
			dyn.hasEffOverride = true
		}
		dyn.effScale = val[0]
		return true
	case animChRotation:
		if !dyn.hasEffOverride {
			es, er := styleEffectiveScaleRotation(dst)
			dyn.effScale, dyn.effRotation = es, er
			dyn.hasEffOverride = true
		}
		dyn.effRotation = val[0]
		return true
	default:
	}
	return false
}
