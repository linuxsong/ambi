package core

type inheritedStyleCtx struct {
	theme       *Theme
	layoutDir   LayoutDirection
	textColor   ResolvedColor
	hasTextCol  bool
	fontSize    float32
	lineHeight  float32
	weight      Weight
	textAlign   Align
	maxLines    int
	truncate    bool
	overflowW   OverflowWrap
	lang        langID
	family      familyID
	hidden      bool
	disabled    bool
	private     bool
	controlSize ControlSize
}

func baseInheritedStyleCtx(th *Theme, dir LayoutDirection) inheritedStyleCtx {
	if th == nil {
		th = &lightThemeBase
	}
	if dir == LayoutDirectionAutomatic {
		dir = LayoutDirectionLeftToRight
	}
	return inheritedStyleCtx{
		theme:      th,
		layoutDir:  dir,
		textColor:  th.Text.Resolve(th),
		hasTextCol: true,
		fontSize:   resolveThemeFontSize(th),
		weight:     Regular,
		family:     th.FontFamily.id,
	}
}

func (p *framePipeline) runStylePhase(root *RenderNode, baseTheme *Theme, baseDir LayoutDirection, forceAll bool) {
	if root == nil {
		return
	}
	var inhMask inheritedDirtyMask
	if forceAll {
		inhMask = inhTheme | inhTextStyle | inhTextColor | inhDisabled | inhHidden | inhPrivate | inhControlSize | inhEnv
	}
	if !forceAll && root.dirty&(dirtyStyle|subDirtyStyle) == 0 && root.inhDirtyMask() == 0 {
		return
	}
	ctx := baseInheritedStyleCtx(baseTheme, baseDir)
	p.resolveStyleNode(root, ctx, inhMask, forceAll)
}

func (p *framePipeline) resolveStyleNode(n *RenderNode, parentCtx inheritedStyleCtx, inhMask inheritedDirtyMask, forceAll bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	effMask := inhMask | n.inhDirtyMask()
	if !forceAll && n.dirty&(dirtyStyle|subDirtyStyle) == 0 && effMask == 0 {
		return
	}
	childCtx := parentCtx
	childInh := effMask &^ inhEnv
	if n.cold != nil && n.cold.theme != nil && n.cold.theme.hasTheme {
		childCtx.theme = n.cold.theme.themePtr
		if effMask&inhTheme != 0 {
			childInh |= inhTheme
		}
	}
	needSelf := forceAll || n.dirty&dirtyStyle != 0 || effMask != 0
	if needSelf {
		nextCtx, nextInh := p.resolveSingleNodeStyle(n, childCtx, effMask)
		childCtx = nextCtx
		childInh |= nextInh
	}
	n.dirty &^= dirtyStyle | subDirtyStyle
	n.setInhDirtyMask(0)
	if len(n.children) == 0 {
		return
	}
	if !forceAll && childInh == 0 && n.dirty&subDirtyStyle == 0 {
		// Check children directly only if any child still has subDirtyStyle or dirtyStyle set.
		for _, ch := range n.children {
			if ch != nil && (ch.dirty&(dirtyStyle|subDirtyStyle) != 0 || ch.inhDirtyMask() != 0) {
				p.resolveStyleNode(ch, childCtx, 0, false)
			}
		}
		return
	}
	for _, ch := range n.children {
		p.resolveStyleNode(ch, childCtx, childInh, forceAll)
	}
}

func (p *framePipeline) resolveSingleNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	if n.isTransparentHost() {
		return p.resolveHostNodeStyle(n, ctx, effMask)
	}
	if n.hasStaticStyleOnly() && !n.needsDynamicStyleNow() {
		return p.resolveStaticNodeStyle(n, ctx, effMask)
	}
	return p.resolveDynamicNodeStyle(n, ctx, effMask)
}

func (n *RenderNode) needsDynamicStyleNow() bool {
	if n.flags&(flagHasHover|flagHasFocus|flagHasActive|flagDisabled) != 0 {
		return true
	}
	if n.cold != nil && n.cold.style != nil {
		sc := n.cold.style
		if sc.bindings != nil || sc.chain.s1 != nil || sc.chain.more != nil {
			return true
		}
		if sc.chain.s0 != nil && sc.chain.s0.states != nil {
			return true
		}
	}
	return false
}

func (p *framePipeline) resolveHostNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	prevFlags := n.flags
	if n.flags&flagOwnPrivate != 0 || ctx.private {
		n.flags |= flagPrivate
		ctx.private = true
	} else {
		n.flags &^= flagPrivate
	}
	if n.flags&flagOwnDisabled != 0 || ctx.disabled {
		n.flags |= flagDisabled
		ctx.disabled = true
	} else {
		n.flags &^= flagDisabled
	}
	if n.flags&flagOwnHidden != 0 || ctx.hidden {
		n.flags |= flagHidden
		ctx.hidden = true
	} else {
		n.flags &^= flagHidden
	}
	if n.flags&flagOwnPrivate != 0 {
		effMask |= inhPrivate
	}
	if n.flags&flagOwnDisabled != 0 {
		effMask |= inhDisabled
	}
	if n.flags&flagOwnHidden != 0 {
		effMask |= inhHidden
	}
	if n.flags != prevFlags {
		p.tree.markDirty(n, dirtySemantics|dirtyPaint)
	}
	return ctx, effMask
}

func (p *framePipeline) resolveStaticNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	var rs *resolvedStyle
	if n.declaredStyle.spec != nil {
		rs = &n.declaredStyle.spec.core
	}
	nextCtx, childInh := applyStyleInheritance(rs, ctx)
	if n.flags&flagOwnPrivate != 0 {
		nextCtx.private = true
		childInh |= inhPrivate
	}
	if n.flags&flagOwnDisabled != 0 {
		nextCtx.disabled = true
		childInh |= inhDisabled
	}
	p.applyNodeHotStyleFields(n, rs, nextCtx, effMask, true)
	if n.kind == kindText {
		p.syncTextColdFromStyle(n, rs, nextCtx, effMask)
	}
	return nextCtx, childInh
}

func (p *framePipeline) resolveDynamicNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	c := n.ensureCold()
	if c.style == nil {
		c.style = &styleCold{}
	}
	sc := c.style
	hadResolved := sc.resolved != nil
	var old resolvedStyle
	if hadResolved {
		old = *sc.resolved
	} else {
		sc.resolved = &resolvedStyle{}
	}
	dst := sc.resolved
	*dst = resolvedStyle{}
	if sc.chain.s0 == nil && n.declaredStyle.spec != nil {
		dst.apply(&n.declaredStyle.spec.core)
		applyTableStates(dst, n.declaredStyle.spec.states, n.flags)
	} else {
		sc.chain.foldCore(dst)
		applyChainStates(dst, &sc.chain, n.flags)
	}
	if sc.bindings != nil {
		p.evalNodePaintBindings(n, c, sc.bindings, ctx.theme, dst)
	}
	dst.resolveColorTokens(ctx.theme)

	nextCtx, childInh := applyStyleInheritance(dst, ctx)
	if n.flags&flagOwnPrivate != 0 {
		nextCtx.private = true
		childInh |= inhPrivate
	}
	if n.flags&flagOwnDisabled != 0 {
		nextCtx.disabled = true
		childInh |= inhDisabled
	}
	p.applyDynamicDiffDirty(n, &old, dst, hadResolved, nextCtx, effMask)
	if n.kind == kindText {
		p.syncTextColdFromStyle(n, dst, nextCtx, effMask)
	}
	return nextCtx, childInh
}

func (p *framePipeline) evalNodePaintBindings(n *RenderNode, c *nodeCold, b *PaintBindings, th *Theme, dst *resolvedStyle) {
	if p.verifyMode {
		p.paintRC.initVerify(p.app, p.verifyCtx, p.now)
		evalPaintBindings(&p.paintRC, th, *b, dst)
		return
	}
	if c.paintSub == nil {
		c.paintSub = newNodeSubscriber(p.tree, n.id, subPaint)
	}
	rec := c.paintSub.beginRecord()
	p.paintRC.init(p.app, rec, p.now, &p.moving)
	if p.app != nil {
		prevPhase := p.app.phase
		p.app.phase = phasePaint
		defer func() {
			p.app.phase = prevPhase
		}()
	}
	evalPaintBindings(&p.paintRC, th, *b, dst)
	c.paintSub.commitRecord()
}

func applyChainStates(dst *resolvedStyle, chain *styleChain, flags nodeFlags) {
	if chain.s0 == nil {
		return
	}
	applyTableStates(dst, chain.s0.states, flags)
	if chain.s1 == nil {
		return
	}
	applyTableStates(dst, chain.s1.states, flags)
	if chain.more == nil {
		return
	}
	for _, sp := range *chain.more {
		if sp != nil {
			applyTableStates(dst, sp.states, flags)
		}
	}
}

func applyTableStates(dst *resolvedStyle, tbl *stateStyleTable, flags nodeFlags) {
	if tbl == nil {
		return
	}
	// Precedence: Hover < Focus < Active < Disabled.
	if flags&flagHasHover != 0 && tbl.hover != nil {
		dst.apply(tbl.hover)
	}
	if flags&flagHasFocus != 0 && tbl.focus != nil {
		dst.apply(tbl.focus)
	}
	if flags&flagHasActive != 0 && tbl.active != nil {
		dst.apply(tbl.active)
	}
	if flags&flagDisabled != 0 && tbl.disabled != nil {
		dst.apply(tbl.disabled)
	}
}

func applyStyleInheritance(rs *resolvedStyle, ctx inheritedStyleCtx) (inheritedStyleCtx, inheritedDirtyMask) {
	next := ctx
	var childInh inheritedDirtyMask
	if rs == nil {
		return next, childInh
	}
	if rs.set[0]&sLayoutDirection != 0 && rs.layoutDirection != LayoutDirectionAutomatic {
		next.layoutDir = rs.layoutDirection
	}
	if rs.set[0]&sDisplay != 0 && rs.hidden {
		next.hidden = true
	}
	if rs.set[0]&sTextColor != 0 {
		next.textColor = rs.resolveTextColor(ctx.theme)
		next.hasTextCol = true
		if next.textColor != ctx.textColor {
			childInh |= inhTextColor
		}
	}
	if rs.set[1]&sTextRole != 0 && rs.textRole != TextRoleInherit {
		fs, lh, w := ctx.theme.ResolveTextRole(rs.textRole)
		if fs > 0 {
			next.fontSize = fs
			childInh |= inhTextStyle
		}
		if lh > 0 {
			next.lineHeight = lh
			childInh |= inhTextStyle
		}
		if w > 0 {
			next.weight = w
			childInh |= inhTextStyle
		}
	}
	if rs.set[0]&sFontSize != 0 {
		next.fontSize = rs.fontSize
		childInh |= inhTextStyle
	}
	if rs.set[0]&sLineHeight != 0 {
		next.lineHeight = rs.lineHeight
		childInh |= inhTextStyle
	}
	if rs.set[0]&sWeight != 0 {
		next.weight = rs.weight
		childInh |= inhTextStyle
	}
	if rs.set[0]&sTextAlign != 0 {
		next.textAlign = rs.textAlign
		childInh |= inhTextStyle
	}
	if rs.set[0]&sMaxLines != 0 {
		next.maxLines = rs.maxLines
		childInh |= inhTextStyle
	}
	if rs.set[0]&sTruncate != 0 {
		next.truncate = rs.truncate
		childInh |= inhTextStyle
	}
	if rs.set[1]&sOverflowWrap != 0 {
		next.overflowW = rs.overflowWrap
		childInh |= inhTextStyle
	}
	if rs.set[0]&sLang != 0 {
		next.lang = rs.lang
		childInh |= inhTextStyle
	}
	if rs.set[1]&sFontFamily != 0 {
		next.family = rs.fontFamily
		childInh |= inhTextStyle
	}
	if rs.set[1]&sControlSize != 0 {
		if lr := rs.layoutRareValues(); lr.controlSize != ControlSizeInherit {
			next.controlSize = lr.controlSize
			childInh |= inhControlSize
		}
	}
	return next, childInh
}

func (p *framePipeline) applyNodeHotStyleFields(n *RenderNode, rs *resolvedStyle, ctx inheritedStyleCtx, effMask inheritedDirtyMask, isStatic bool) {
	prevFlags := n.flags
	prevOpacity := n.opacity
	prevDir := n.effectiveLayoutDir()

	ownHidden := rs != nil && rs.set[0]&sDisplay != 0 && rs.hidden
	updateFlag(&n.flags, flagOwnHidden, ownHidden)
	updateFlag(&n.flags, flagHidden, ownHidden || ctx.hidden)
	updateFlag(&n.flags, flagDisabled, n.flags&flagOwnDisabled != 0 || ctx.disabled)
	updateFlag(&n.flags, flagPrivate, n.flags&flagOwnPrivate != 0 || ctx.private)
	clips := rs != nil && ((rs.set[0]&sOverflowX != 0 && rs.overflowX != overflowVisible) ||
		(rs.set[0]&sOverflowY != 0 && rs.overflowY != overflowVisible))
	updateFlag(&n.flags, flagClips, clips)

	opacity := float32(1)
	if rs != nil && rs.set[0]&sOpacity != 0 {
		opacity = rs.opacity
	}
	n.opacity = opacity
	n.setEffectiveLayoutDir(ctx.layoutDir)

	if n.flags&flagHidden != prevFlags&flagHidden || (prevOpacity == 0) != (opacity == 0) || prevDir != ctx.layoutDir {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		p.tree.ids.dirty = true
		return
	}
	if n.flags != prevFlags {
		p.tree.markDirty(n, dirtySemantics|dirtyPaint|dirtySummary)
		p.tree.ids.dirty = true
		return
	}
	if isStatic && effMask&inhTheme != 0 {
		p.tree.markDirty(n, dirtyPaint)
	}
	if prevOpacity != opacity {
		p.tree.markDirty(n, dirtyPaint)
	}
	if isStatic && n.dirty&(dirtyLayout|dirtyPaint) == 0 && rs != nil {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
	}
}

func (p *framePipeline) applyDynamicDiffDirty(n *RenderNode, old, next *resolvedStyle, hadResolved bool, ctx inheritedStyleCtx, effMask inheritedDirtyMask) {
	prevFlags := n.flags
	prevOpacity := n.opacity
	prevDir := n.effectiveLayoutDir()

	ownHidden := next.set[0]&sDisplay != 0 && next.hidden
	updateFlag(&n.flags, flagOwnHidden, ownHidden)
	updateFlag(&n.flags, flagHidden, ownHidden || ctx.hidden)
	updateFlag(&n.flags, flagDisabled, n.flags&flagOwnDisabled != 0 || ctx.disabled)
	updateFlag(&n.flags, flagPrivate, n.flags&flagOwnPrivate != 0 || ctx.private)
	clips := (next.set[0]&sOverflowX != 0 && next.overflowX != overflowVisible) ||
		(next.set[0]&sOverflowY != 0 && next.overflowY != overflowVisible)
	updateFlag(&n.flags, flagClips, clips)

	opacity := float32(1)
	if next.set[0]&sOpacity != 0 {
		opacity = next.opacity
	}
	n.opacity = opacity
	dir := ctx.layoutDir
	if next.set[0]&sLayoutDirection != 0 && next.layoutDirection != LayoutDirectionAutomatic {
		dir = next.layoutDirection
	}
	n.setEffectiveLayoutDir(dir)

	if !hadResolved {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	hiddenChanged := n.flags&flagHidden != prevFlags&flagHidden
	opacityCrossZero := (prevOpacity == 0) != (opacity == 0)
	if hiddenChanged || opacityCrossZero || dir != prevDir {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		p.tree.ids.dirty = true
		return
	}
	if isPaintOnlyStyleChange(old, next, ctx.theme) {
		if *old != *next || effMask&inhTheme != 0 {
			p.tree.markDirty(n, dirtyPaint)
		}
		return
	}
	p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
}

func isPaintOnlyStyleChange(a, b *resolvedStyle, th *Theme) bool {
	if paintCompatible(a, b, th) {
		return true
	}
	// Non-zero-crossing Opacity changes stay on the paint-only fast path.
	ca, cb := *a, *b
	opA := float32(1)
	if ca.set[0]&sOpacity != 0 {
		opA = ca.opacity
	}
	opB := float32(1)
	if cb.set[0]&sOpacity != 0 {
		opB = cb.opacity
	}
	if (opA == 0) != (opB == 0) {
		return false
	}
	ca.set[0] &^= sOpacity
	cb.set[0] &^= sOpacity
	ca.opacity, cb.opacity = 0, 0
	return paintCompatible(&ca, &cb, th)
}

func (p *framePipeline) syncTextColdFromStyle(n *RenderNode, rs *resolvedStyle, ctx inheritedStyleCtx, effMask inheritedDirtyMask) {
	if n.cold == nil || n.cold.text == nil {
		return
	}
	tc := n.cold.text
	prev := *tc
	tc.fontSize = ctx.fontSize
	if tc.fontSize <= 0 {
		tc.fontSize = resolveThemeFontSize(ctx.theme)
	}
	tc.lineHeight = ctx.lineHeight
	tc.weight = ctx.weight
	tc.textAlign = ctx.textAlign
	tc.maxLines = ctx.maxLines
	tc.truncate = ctx.truncate
	tc.overflowWrap = ctx.overflowW
	tc.lang = ctx.lang
	tc.family = ctx.family
	if ctx.hasTextCol {
		tc.color = ctx.textColor
	} else {
		tc.color = ctx.theme.Text.Resolve(ctx.theme)
	}
	if rs != nil && rs.set[0]&sUnderline != 0 {
		tc.underline = rs.underline
	} else {
		tc.underline = UnderlineNone
	}
	if tc.metricsChanged(prev) || effMask&(inhTheme|inhTextStyle) != 0 {
		tc.para = nil
		if n.layoutID != invalidLayoutID {
			p.tree.layout.MarkDirty(n.layoutID)
		}
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySummary)
	} else if tc.color != prev.color || tc.underline != prev.underline {
		p.tree.markDirty(n, dirtyPaint)
	}
}

func updateFlag(dst *nodeFlags, bit nodeFlags, on bool) {
	if on {
		*dst |= bit
		return
	}
	*dst &^= bit
}
