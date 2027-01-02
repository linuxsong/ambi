package core

type inheritedStyleCtx struct {
	theme               *Theme
	layoutDir           LayoutDirection
	textColor           Color
	fontSize            float32
	hasExplicitFontSize bool
	lineHeight          float32
	weight              Weight
	textAlign           Align
	maxLines            int
	truncate            bool
	overflowW           OverflowWrap
	lang                langID
	family              familyID
	hasExplicitFamily   bool
	textScaleFixed      bool
	interactionFlags    nodeFlags
	hidden              bool
	disabled            bool
	private             bool
	focusExcluded       bool
	inErrorFallback     bool
}

func baseInheritedStyleCtx(th *Theme, dir LayoutDirection) inheritedStyleCtx {
	if th == nil {
		th = &lightThemeBase
	}
	if dir != LayoutDirectionRightToLeft {
		dir = LayoutDirectionLeftToRight
	}
	return inheritedStyleCtx{
		theme:     th,
		layoutDir: dir,
		textColor: ColorText,
		fontSize:  resolveThemeFontSize(th),
		weight:    Regular,
		family:    th.FontFamily.id,
	}
}

func (p *framePipeline) runStylePhase(root *RenderNode, baseTheme *Theme, baseDir LayoutDirection, forceAll bool) {
	p.runStylePhaseTx(root, baseTheme, baseDir, forceAll, nil)
}

func (p *framePipeline) runStylePhaseTx(root *RenderNode, baseTheme *Theme, baseDir LayoutDirection, forceAll bool, tx *presentRestartState) {
	if err := p.runStylePhaseScoped(root, nil, baseTheme, baseDir, forceAll, tx); err != nil {
		panic(err)
	}
}

func (p *framePipeline) runStylePhaseScoped(root, stopAt *RenderNode, baseTheme *Theme, baseDir LayoutDirection, forceAll bool, tx *presentRestartState) error {
	p.checkWritablePhase("runStylePhase")
	if root == nil || (!forceAll && root.dirty&(dirtyStyle|subDirtyStyle) == 0 && root.inhDirtyMask() == 0) {
		return nil
	}
	for {
		pep := p.resolveStyleSafe(root, baseTheme, baseDir, forceAll)
		if pep == nil {
			return nil
		}
		curNode := p.tree.arena.resolve(pep.nodeID)
		curErr := pep.err
		for {
			bn, routedErr := p.findEnclosingBoundary(curNode, stopAt, curErr)
			if bn == nil {
				return routedErr
			}
			if p.frameRecoveryRounds >= maxErrorRecoveryRounds {
				return p.collectFailedAncestors(bn.parentPtr, stopAt, routedErr)
			}
			p.frameRecoveryRounds++
			if fbErr := p.recoverBoundaryTx(bn, routedErr, baseTheme, baseDir, tx, nil); fbErr != nil {
				curNode = bn.parentPtr
				curErr = fbErr
				continue
			}
			root = p.tree.rootNode()
			break
		}
	}
}

func (p *framePipeline) resolveStyleSafe(root *RenderNode, baseTheme *Theme, baseDir LayoutDirection, forceAll bool) (pep *phaseErrorPanic) {
	if root == nil {
		return nil
	}
	var inhMask inheritedDirtyMask
	if forceAll {
		inhMask = inhAll
	}
	defer func() {
		if r := recover(); r != nil {
			if pErr, ok := r.(phaseErrorPanic); ok {
				pep = &pErr
				return
			}
			panic(r)
		}
	}()
	ctx := baseInheritedStyleCtx(baseTheme, baseDir)
	p.resolveStyleNode(root, ctx, inhMask, forceAll)
	return nil
}

func (p *framePipeline) applyFallbackAndRedaction(n *RenderNode, ctx inheritedStyleCtx) (inheritedStyleCtx, inheritedDirtyMask) {
	b := n.boundaryCold()
	effInFallback := ctx.inErrorFallback || (b != nil && b.failed)
	effRedacted := effInFallback && ctx.private
	ctx.inErrorFallback = effInFallback

	var childInh inheritedDirtyMask
	if (n.flags&flagInErrorFallback != 0) != effInFallback {
		updateFlag(&n.flags, flagInErrorFallback, effInFallback)
		childInh |= inhFallback
	}
	if (n.flags&flagRedacted != 0) != effRedacted {
		updateFlag(&n.flags, flagRedacted, effRedacted)
		if n.kind != kindText {
			flags := dirtyPaint | dirtySemantics
			if n.kind == kindEditableText {
				flags = dirtySemantics
			}
			p.tree.markDirty(n, flags)
		}
	}
	return ctx, childInh
}

func paintSubNeedsRunSafe(n *RenderNode, sub *nodeSubscriber, app *App) bool {
	if sub == nil || sub.state == computedDirty {
		return true
	}
	if sub.state == computedClean {
		return false
	}
	return callPaintSubNeedsRun(n.id, sub, app)
}

func callPaintSubNeedsRun(nodeID NodeID, sub *nodeSubscriber, app *App) bool {
	defer func() {
		if r := recover(); r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(phaseErrorPanic{nodeID: nodeID, err: recoveredToError(r)})
		}
	}()
	return sub.needsRun(app)
}

func (p *framePipeline) resolveStyleNode(n *RenderNode, parentCtx inheritedStyleCtx, inhMask inheritedDirtyMask, forceAll bool) {
	p.checkWritablePhase("resolveStyleNode")
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if len(p.lb.styleSkip) > 0 {
		if _, skip := p.lb.styleSkip[n.id]; skip {
			return
		}
	}
	if n.isOverlayHost() {
		p.resolveOverlayHostStyle(n, parentCtx, inhMask, forceAll)
		return
	}
	effMask := inhMask | n.inhDirtyMask()
	hadSelfDirty := n.dirty&dirtyStyle != 0
	hadSubDirty := n.dirty&subDirtyStyle != 0
	if !forceAll && !hadSelfDirty && !hadSubDirty && effMask == 0 {
		return
	}
	childCtx := parentCtx
	childInh := effMask
	if ov := n.themeOverride(); ov != nil {
		childCtx.theme = ov
		themeChanged := effMask&inhTheme != 0 || forceAll
		if !childCtx.hasExplicitFontSize {
			nextSize := resolveThemeFontSize(ov)
			if nextSize != childCtx.fontSize {
				childCtx.fontSize = nextSize
				if themeChanged {
					childInh |= inhTextStyle
				}
			}
		}
		if !childCtx.hasExplicitFamily && ov.FontFamily.id != childCtx.family {
			childCtx.family = ov.FontFamily.id
			if themeChanged {
				childInh |= inhTextStyle
			}
		}
	}
	if forceAll || hadSelfDirty || effMask != 0 {
		nextCtx, nextInh := p.resolveSingleNodeStyle(n, childCtx, effMask)
		childCtx = nextCtx
		childInh |= nextInh
	} else {
		childCtx = inheritFromCleanNode(p.tree, n, childCtx)
	}
	if n.kind == kindVirtualScroll {
		p.cacheVirtualScrollInheritedStyle(n, childCtx, childInh, hadSubDirty, forceAll)
		n.dirty &^= dirtyStyle | subDirtyStyle
		n.setInhDirtyMask(0)
		return
	}
	if n.isLayoutBuilder() {
		p.syncLayoutBuilderStyleCtx(n, childCtx)
	}
	if childInh != 0 {
		n.addInhDirtyMask(childInh)
	}
	if len(n.children) > 0 {
		if forceAll || childInh != 0 {
			for _, ch := range n.children {
				p.resolveStyleNode(ch, childCtx, childInh, forceAll)
			}
		} else if hadSubDirty {
			for _, ch := range n.children {
				if ch != nil && (ch.dirty&(dirtyStyle|subDirtyStyle) != 0 || ch.inhDirtyMask() != 0) {
					p.resolveStyleNode(ch, childCtx, 0, false)
				}
			}
		}
	}
	// Clear style dirty flags and inheritance mask only after descendants complete
	// so recovery restarts never drop sibling inheritance updates.
	n.dirty &^= dirtyStyle | subDirtyStyle
	n.setInhDirtyMask(0)
}

func (p *framePipeline) cacheVirtualScrollInheritedStyle(
	n *RenderNode,
	childCtx inheritedStyleCtx,
	childInh inheritedDirtyMask,
	hadSubDirty bool,
	forceAll bool,
) {
	vc := n.ensureVirtualCold()
	diffMask := diffInheritedStyleCtx(vc.inheritedCtx, childCtx, vc.hasInheritedCtx)
	ctxChanged := !vc.hasInheritedCtx || diffMask != 0
	vc.inheritedCtx = childCtx
	vc.hasInheritedCtx = true
	if forceAll {
		vc.pendingInhMask |= inhAll
	} else {
		vc.pendingInhMask |= childInh | diffMask
	}
	if ctxChanged || childInh != 0 || hadSubDirty || forceAll {
		p.tree.markDirty(n, dirtyPostLayout)
	}
}

func inheritFromCleanNode(t *treeStore, n *RenderNode, ctx inheritedStyleCtx) inheritedStyleCtx {
	ctx.hidden = ctx.hidden || n.flags&flagStyleHidden != 0
	ctx.disabled = ctx.disabled || n.flags&flagDisabled != 0
	ctx.private = ctx.private || n.flags&flagPrivate != 0
	ctx.focusExcluded = ctx.focusExcluded || n.flags&flagFocusExcluded != 0
	ctx.inErrorFallback = ctx.inErrorFallback || n.flags&flagInErrorFallback != 0
	if !n.isTransparentHost() {
		rs, isResolved := n.effectiveResolvedStyle()
		var rawText Color
		var hasRawText bool
		if isResolved {
			dyn := n.cold.dynStyle
			rawText, hasRawText = effectiveDynRawTextColor(t, n, &dyn.resolved, dyn.hasRawTextColor, dyn.lastRawTextColor)
		} else if rs != nil && rs.set[0]&sTextColor != 0 {
			rawText = rs.rawTextColor()
			hasRawText = true
		}
		ctx = applyStyleInheritance(rs, ctx, rawText, hasRawText)
		if n.flags&flagInteractionScope != 0 {
			ctx.interactionFlags = nodeScopeInteractionFlags(n, ctx.interactionFlags, ctx.disabled, ctx.hidden)
		}
	}
	return ctx
}

func (p *framePipeline) resolveSingleNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	if n.isTransparentHost() {
		return p.resolveHostNodeStyle(n, ctx, effMask)
	}
	if n.hasStaticStyleOnly() {
		return p.resolveStaticNodeStyle(n, ctx, effMask)
	}
	return p.resolveDynamicNodeStyle(n, ctx, effMask)
}

func (p *framePipeline) resolveHostNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	p.styleTx.recordPresentedCandidate(n)
	prevFlags := n.flags
	prevDir := n.effectiveLayoutDir()
	var childInh inheritedDirtyMask
	ownPrivate := n.flags&flagOwnPrivate != 0
	ownDisabled := n.flags&flagOwnDisabled != 0
	ownHidden := n.flags&flagOwnHidden != 0
	effPrivate := ownPrivate || ctx.private
	effDisabled := ownDisabled || ctx.disabled
	effStyleHidden := ownHidden || ctx.hidden
	effHidden := effStyleHidden || n.flags&flagCollapsed != 0
	effFocusExcluded := n.flags&flagOwnFocusExcluded != 0 || ctx.focusExcluded
	updateFlag(&n.flags, flagPrivate, effPrivate)
	updateFlag(&n.flags, flagDisabled, effDisabled)
	updateFlag(&n.flags, flagStyleHidden, effStyleHidden)
	updateFlag(&n.flags, flagHidden, effHidden)
	updateFlag(&n.flags, flagFocusExcluded, effFocusExcluded)
	n.setEffectiveLayoutDir(ctx.layoutDir)
	ctx.private = effPrivate
	ctx.disabled = effDisabled
	ctx.hidden = effStyleHidden
	ctx.focusExcluded = effFocusExcluded
	ctx, fbInh := p.applyFallbackAndRedaction(n, ctx)
	childInh |= fbInh
	if prevDir != ctx.layoutDir {
		childInh |= inhLayoutDir
	}
	if n.flags&flagPrivate != prevFlags&flagPrivate {
		childInh |= inhPrivate
	}
	if n.flags&flagDisabled != prevFlags&flagDisabled {
		childInh |= inhDisabled
	}
	if n.flags&flagFocusExcluded != prevFlags&flagFocusExcluded {
		childInh |= inhFocusExcluded
	}
	styleHiddenChanged := n.flags&flagStyleHidden != prevFlags&flagStyleHidden
	if styleHiddenChanged {
		childInh |= inhHidden
		p.tree.actionsDirty = true
		p.tree.ids.dirty = true
	}
	if n.flags&summaryAffectingFlags != prevFlags&summaryAffectingFlags {
		p.tree.markDirty(n, dirtySummary)
	}
	if styleHiddenChanged {
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	} else if n.flags != prevFlags {
		p.tree.markDirty(n, dirtySemantics|dirtyPaint)
	}
	if effMask&inhTheme != 0 && nodeNeedsThemeFocusRingRefresh(n) {
		p.tree.markDirty(n, dirtyPaint|dirtySummary)
	}
	return ctx, childInh
}

func (p *framePipeline) resolveStaticNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	p.styleTx.recordPresentedCandidate(n)
	if n.cold != nil && (n.cold.dynStyle != nil || n.cold.anim != nil) {
		if entry := p.styleTx.ensureDynEntry(n); entry != nil {
			entry.retiredToStatic = true
		}
		if n.cold.dynStyle != nil {
			n.cold.dynStyle.hasResolved = false
			n.cold.dynStyle.hasRawTextColor = false
			n.cold.dynStyle.lastRawTextColor = Color{}
			n.cold.dynStyle.hasEffOverride = false
			n.cold.dynStyle.effScale = 0
			n.cold.dynStyle.effRotation = 0
		}
		if n.cold.anim != nil || p.styleTx.hasAnimEntry(n.id) {
			p.stageAnimClear(n)
		}
	}
	var rs *resolvedStyle
	if n.declaredStyle.spec != nil {
		rs = &n.declaredStyle.spec.core
	}
	var rawText Color
	hasRawText := rs != nil && rs.set[0]&sTextColor != 0
	if hasRawText {
		rawText = rs.rawTextColor()
	}
	prevFlags := n.flags
	prevOpacity := n.opacity
	prevDir := n.effectiveLayoutDir()

	nextCtx := applyStyleInheritance(rs, ctx, rawText, hasRawText)
	ownHidden := rs != nil && rs.set[0]&sDisplay != 0 && rs.hidden
	effStyleHidden := ownHidden || nextCtx.hidden
	effHidden := effStyleHidden || n.flags&flagCollapsed != 0
	effDisabled := n.flags&flagOwnDisabled != 0 || nextCtx.disabled
	effPrivate := n.flags&flagOwnPrivate != 0 || nextCtx.private
	effFocusExcluded := n.flags&flagOwnFocusExcluded != 0 || nextCtx.focusExcluded
	nextCtx.hidden = effStyleHidden
	nextCtx.disabled = effDisabled
	nextCtx.private = effPrivate
	nextCtx.focusExcluded = effFocusExcluded
	nextCtx, fbInh := p.applyFallbackAndRedaction(n, nextCtx)

	opacity := float32(1)
	if rs != nil && rs.set[0]&sOpacity != 0 {
		opacity = rs.opacity
	}
	p.syncNodeScrollableStyle(n, rs)
	n.opacity = opacity
	n.setEffectiveLayoutDir(nextCtx.layoutDir)

	updateFlag(&n.flags, flagOwnHidden, ownHidden)
	updateFlag(&n.flags, flagStyleHidden, effStyleHidden)
	updateFlag(&n.flags, flagHidden, effHidden)
	updateFlag(&n.flags, flagDisabled, effDisabled)
	updateFlag(&n.flags, flagPrivate, effPrivate)
	updateFlag(&n.flags, flagFocusExcluded, effFocusExcluded)
	updateFlag(&n.flags, flagClips, nodeClipsContent(n, rs))
	updateFlag(&n.flags, flagOpaque, isNodeOpaque(n, rs, nextCtx.theme))

	childInh := fbInh
	if n.flags&flagStyleHidden != prevFlags&flagStyleHidden {
		childInh |= inhHidden
		p.tree.actionsDirty = true
		p.tree.ids.dirty = true
	}
	if n.flags&flagDisabled != prevFlags&flagDisabled {
		childInh |= inhDisabled
	}
	if n.flags&flagPrivate != prevFlags&flagPrivate {
		childInh |= inhPrivate
	}
	if n.flags&flagFocusExcluded != prevFlags&flagFocusExcluded {
		childInh |= inhFocusExcluded
	}
	if prevDir != nextCtx.layoutDir {
		childInh |= inhLayoutDir
	}
	if n.flags&flagInteractionScope != 0 {
		nextScopeFlags := nodeScopeInteractionFlags(n, nextCtx.interactionFlags, effDisabled, effStyleHidden)
		if nextScopeFlags != nextCtx.interactionFlags ||
			n.flags&(flagDisabled|flagStyleHidden) != prevFlags&(flagDisabled|flagStyleHidden) {
			childInh |= inhInteraction
		}
		nextCtx.interactionFlags = nextScopeFlags
	}

	p.markStaticStyleDirty(n, rs, prevFlags, prevOpacity, prevDir, effMask, nextCtx.layoutDir)
	switch n.kind {
	case kindText:
		p.syncTextColdFromStyle(n, rs, nextCtx, effMask)
	case kindEditableText:
		p.syncEditableStyle(n, rs, nextCtx, effMask, prevDir != nextCtx.layoutDir)
	case kindCanvas:
		p.syncCanvasColdFromStyle(n, nextCtx, effMask)
	case kindPinnedRow:
		if effMask&inhTheme != 0 {
			p.tree.markDirty(n, dirtyPaint)
		}
	default:
	}
	return nextCtx, childInh
}

// markEffectiveFlagDirty marks what a change of the effective (own or
// inherited) state flags invalidates for static and dynamic styles alike. An
// editable also repaints on focus exclusion, which gates its inline preedit.
func (p *framePipeline) markEffectiveFlagDirty(n *RenderNode, prevFlags nodeFlags) {
	changed := n.flags ^ prevFlags
	if changed&summaryAffectingFlags != 0 {
		p.tree.markDirty(n, dirtySummary)
	}
	if changed&(flagDisabled|flagPrivate) != 0 {
		p.tree.markDirty(n, dirtySemantics|dirtyPaint)
	}
	if changed&flagFocusExcluded == 0 {
		return
	}
	p.tree.markDirty(n, dirtySemantics)
	if n.kind == kindEditableText {
		p.tree.imeNeedsResolve = true
		p.tree.markDirty(n, dirtyPaint)
	}
}

func (p *framePipeline) markStaticStyleDirty(
	n *RenderNode,
	rs *resolvedStyle,
	prevFlags nodeFlags,
	prevOpacity float32,
	prevDir LayoutDirection,
	effMask inheritedDirtyMask,
	nextDir LayoutDirection,
) {
	if n.flags&flagStyleHidden != prevFlags&flagStyleHidden || (prevOpacity <= 0) != (n.opacity <= 0) || prevDir != nextDir {
		if n.flags&flagStyleHidden != prevFlags&flagStyleHidden {
			if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
				p.tree.markFocusWithinAncestorsRingDirty(n.parentPtr)
			}
			p.tree.ids.dirty = true
		} else if (prevOpacity <= 0) != (n.opacity <= 0) {
			p.tree.ids.dirty = true
		}
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	p.markEffectiveFlagDirty(n, prevFlags)
	if prevOpacity != n.opacity || (effMask&inhTheme != 0 && (styleUsesThemeColor(rs) || n.flags&flagScrollable != 0)) {
		p.tree.markDirty(n, dirtyPaint)
	}
	if effMask&inhTheme != 0 && (styleUsesThemeShadow(rs) || (styleUsesThemeElevation(rs) && rs.set[1]&sShadow == 0)) {
		p.tree.markDirty(n, dirtySummary)
	}
	if effMask&inhTheme != 0 && nodeNeedsThemeFocusRingRefresh(n) {
		p.tree.markDirty(n, dirtyPaint|dirtySummary)
	}
}

func nodeFocusRingMode(n *RenderNode) FocusRingMode {
	if n == nil {
		return FocusRingAuto
	}
	rs, _ := n.effectiveResolvedStyle()
	return rs.focusRingMode()
}

func nodeNeedsThemeFocusRingRefresh(n *RenderNode) bool {
	return n.flags&flagHasFocus != 0 ||
		(n.flags&flagHasFocusWithin != 0 && !n.isTransparentHost() && nodeFocusRingMode(n) == FocusRingWithin)
}

// transientPointerStateFlags holds pointer-driven transient state bits stripped
// when a node is hidden via ctx.hidden or ownHidden.
// disabledStrippedStateFlags holds transient bits stripped when effDisabled is
// true (flagHasDragging stays independent per D4470 #4; external drag clears it on commit).
const (
	transientPointerStateFlags = flagHasHover | flagHasActive | flagHasDragging | flagHasDragOver
	disabledStrippedStateFlags = flagHasHover | flagHasActive | flagHasDragOver
	interactionStateMask       = flagHasHover | flagHasFocusWithin | flagHasFocus | flagHasActive | flagHasDragging | flagHasDragOver
)

func nodeScopeInteractionFlags(n *RenderNode, inherited nodeFlags, effDisabled, effStyleHidden bool) nodeFlags {
	flags := n.flags & interactionStateMask
	if n.flags&flagInheritInteraction != 0 {
		flags |= inherited
	}
	if effStyleHidden {
		flags &^= transientPointerStateFlags
	}
	if effDisabled {
		flags &^= disabledStrippedStateFlags
	}
	return flags
}

func (p *framePipeline) resolveDynamicNodeStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) (inheritedStyleCtx, inheritedDirtyMask) {
	var dyn *dynamicStyleCold
	var b *PaintBindings
	if n.cold != nil {
		dyn = n.cold.dynStyle
		b = n.cold.paintBindings
	}
	app := p.tree.app
	readOnly := app.isVerifyReadOnly()
	// Defense-in-depth guard against passing a live node with paintSub into a verify pipeline.
	if readOnly && dyn != nil && dyn.paintSub != nil {
		panic(lifecyclePhaseError{op: "resolveStyleNode on live node", phase: phaseVerifyReadOnly.String()})
	}
	effDisabled := n.flags&flagOwnDisabled != 0 || ctx.disabled
	var desiredStateFlags nodeFlags
	if n.hasInteractiveStates() {
		desiredStateFlags = n.flags & interactionStateMask
		if n.flags&flagInheritInteraction != 0 {
			desiredStateFlags |= ctx.interactionFlags
		}
		if ctx.hidden {
			desiredStateFlags &^= transientPointerStateFlags
		}
		if effDisabled {
			desiredStateFlags &^= disabledStrippedStateFlags
			desiredStateFlags |= flagDisabled
		}
	}

	// Short-circuit when only a paintSub check-only signal woke Phase 2 and
	// upstream Computed values remained unchanged (0 Paint, 0 Layout).
	isRichText := n.kind == kindText && n.cold != nil && n.cold.text != nil && n.cold.text.rich != nil
	if !readOnly && n.kind != kindEditableText && !isRichText && dyn != nil && dyn.hasResolved && b != nil && effMask == 0 && dyn.paintSub != nil &&
		desiredStateFlags == dyn.lastStateFlags &&
		!p.hasStagedOrLiveAnim(n) &&
		n.flags&flagStylePresented != 0 &&
		!p.tree.hasPresentedPrev(n.id) &&
		!paintSubNeedsRunSafe(n, dyn.paintSub, app) {
		return inheritFromCleanNode(p.tree, n, ctx), 0
	}

	p.styleTx.recordPresentedCandidate(n)
	entry := p.styleTx.ensureDynEntry(n)
	dyn = n.ensureDynStyle()

	hadResolved, oldHasRaw, oldRaw, prevEffScale, prevEffRot, prevEffActive, prevMovingScale, prevFlags, prevOpacity, prevDir := p.resolveDynamicPrevBaseline(n, dyn, entry)
	prevHadTextAnim := nodeHasActiveTextTransition(n)

	// Fold declared core and active interaction states in place to avoid allocations.
	dst := &dyn.resolved
	*dst = resolvedStyle{}
	foldNodeCoreAndStates(n, desiredStateFlags, dst)
	// Strip transient pointer states only when the underlying non-transient state
	// is itself ownHidden, preserving styles such as .Hover(Hidden(true)) or
	// .Dragging(Hidden(true)) and ensuring evalNodePaintBindings runs at most once.
	if desiredStateFlags&transientPointerStateFlags != 0 && dst.set[0]&sDisplay != 0 && dst.hidden {
		baseFlags := desiredStateFlags &^ transientPointerStateFlags
		var baseStyle resolvedStyle
		foldNodeCoreAndStates(n, baseFlags, &baseStyle)
		if baseStyle.set[0]&sDisplay != 0 && baseStyle.hidden {
			desiredStateFlags = baseFlags
			*dst = baseStyle
		}
	}

	if b != nil {
		p.evalNodePaintBindings(n, dyn, b, ctx.theme, dst, readOnly)
	}

	// Extract raw text Color BEFORE resolveColorTokens clears semantic colorTokens,
	// so nested WithTheme scopes still resolve inherited semantic tokens dynamically.
	hasRawText := dst.set[0]&sTextColor != 0
	var rawText Color
	if hasRawText {
		rawText = dst.rawTextColor()
	}

	nextCtx := applyStyleInheritance(dst, ctx, rawText, hasRawText)
	ownHidden := dst.set[0]&sDisplay != 0 && dst.hidden
	effStyleHidden := ownHidden || nextCtx.hidden
	effHidden := effStyleHidden || n.flags&flagCollapsed != 0
	effPrivate := n.flags&flagOwnPrivate != 0 || nextCtx.private
	effFocusExcluded := n.flags&flagOwnFocusExcluded != 0 || nextCtx.focusExcluded
	nextCtx.hidden = effStyleHidden
	nextCtx.disabled = effDisabled
	nextCtx.private = effPrivate
	nextCtx.focusExcluded = effFocusExcluded
	nextCtx, fbInh := p.applyFallbackAndRedaction(n, nextCtx)

	dst.resolveColorTokens(nextCtx.theme)

	opacity := float32(1)
	if dst.set[0]&sOpacity != 0 {
		opacity = dst.opacity
	}
	n.opacity = opacity
	n.setEffectiveLayoutDir(nextCtx.layoutDir)

	updateFlag(&n.flags, flagOwnHidden, ownHidden)
	updateFlag(&n.flags, flagStyleHidden, effStyleHidden)
	updateFlag(&n.flags, flagHidden, effHidden)
	updateFlag(&n.flags, flagDisabled, effDisabled)
	updateFlag(&n.flags, flagPrivate, effPrivate)
	updateFlag(&n.flags, flagFocusExcluded, effFocusExcluded)
	updateFlag(&n.flags, flagClips, nodeClipsContent(n, dst))
	p.syncNodeScrollableStyle(n, dst)

	dyn.hasResolved = true
	dyn.hasRawTextColor = hasRawText
	dyn.lastRawTextColor = rawText
	dyn.lastStateFlags = desiredStateFlags

	textTransColor, hasTextTrans := p.applyStyleTransitions(n, dyn, &p.styleScratch, hadResolved, &nextCtx, hasRawText, rawText)
	if hasTextTrans {
		nextCtx.textColor = textTransColor
	}
	updateFlag(&n.flags, flagOpaque, isNodeOpaque(n, dst, nextCtx.theme))

	childInh := diffInheritedMask(&p.styleScratch, oldHasRaw, oldRaw, dst, hasRawText, rawText) | fbInh
	if hasTextTrans || prevHadTextAnim {
		childInh |= inhTextColor
	}
	if n.flags&flagStyleHidden != prevFlags&flagStyleHidden {
		childInh |= inhHidden
		p.tree.actionsDirty = true
		p.tree.ids.dirty = true
	}
	if n.flags&flagDisabled != prevFlags&flagDisabled {
		childInh |= inhDisabled
	}
	if n.flags&flagPrivate != prevFlags&flagPrivate {
		childInh |= inhPrivate
	}
	if n.flags&flagFocusExcluded != prevFlags&flagFocusExcluded {
		childInh |= inhFocusExcluded
	}
	if prevDir != nextCtx.layoutDir {
		childInh |= inhLayoutDir
	}
	if n.flags&flagInteractionScope != 0 {
		nextScopeFlags := nodeScopeInteractionFlags(n, nextCtx.interactionFlags, effDisabled, effStyleHidden)
		if nextScopeFlags != nextCtx.interactionFlags ||
			n.flags&(flagDisabled|flagStyleHidden) != prevFlags&(flagDisabled|flagStyleHidden) {
			childInh |= inhInteraction
		}
		nextCtx.interactionFlags = nextScopeFlags
	}

	nextEffScale, nextEffRot, nextEffActive := nodeVisualEffect(n)
	if prevEffActive != nextEffActive {
		p.styleTx.effectActiveChanged = true
	}
	effChanged := prevEffActive != nextEffActive || (nextEffActive && (prevEffScale != nextEffScale || prevEffRot != nextEffRot))
	nextMovingScale := p.paintWantScaleLayer(n)
	p.applyDynamicDiffDirty(n, &p.styleScratch, dst, hadResolved, prevFlags, prevOpacity, prevDir, nextCtx.theme, nextCtx.layoutDir, effMask, effChanged, prevMovingScale != nextMovingScale)
	switch n.kind {
	case kindText:
		p.syncTextColdFromStyle(n, dst, nextCtx, effMask)
	case kindEditableText:
		p.syncEditableStyle(n, dst, nextCtx, effMask, prevDir != nextCtx.layoutDir)
	case kindCanvas:
		p.syncCanvasColdFromStyle(n, nextCtx, effMask)
	case kindPinnedRow:
		if effMask&inhTheme != 0 {
			p.tree.markDirty(n, dirtyPaint)
		}
	default:
	}
	return nextCtx, childInh
}

func (p *framePipeline) evalNodePaintBindings(n *RenderNode, dyn *dynamicStyleCold, b *PaintBindings, th *Theme, dst *resolvedStyle, readOnly bool) {
	app := p.tree.app
	if readOnly {
		// Under phaseVerifyReadOnly, evaluate strictly read-only without
		// mutating App.phase or registering paintSub dependencies.
		var verifyRec readRecorder
		var recPtr *readRecorder
		if p.verifyOnly {
			recPtr = &verifyRec
		}
		p.paintRC = paintReadCtx{
			app:            app,
			theme:          th,
			readTarget:     recPtr,
			now:            p.now,
			motionModeVal:  p.effectiveMotionMode(),
			motionEpochVal: p.effectiveMotionEpoch(),
			verifyArena:    p.verifyOnly,
			noAnimClock:    !p.hasAnimationClock(),
		}
		defer func() {
			p.paintRC.theme = nil
			p.paintRC.readTarget = nil
			if r := recover(); r != nil {
				if isUncatchablePanic(r) {
					panic(r)
				}
				panic(phaseErrorPanic{nodeID: n.id, err: recoveredToError(r)})
			}
		}()
		evalPaintBindings(&p.paintRC, th, *b, dst)
		if p.verifyOnly {
			if !p.styleTx.recordPaintAnim(n.id, verifyRec.stillMoving, verifyRec.delayWakeAt) && p.tree.canRecordAnimState() {
				p.tree.anim.setPaintMoving(n.id, verifyRec.stillMoving)
				p.tree.anim.setDelayWake(n.id, delaySlotPaint, verifyRec.delayWakeAt)
			}
		}
		return
	}
	if dyn.paintSub == nil {
		dyn.paintSub = &nodeSubscriber{
			tree:   p.tree,
			nodeID: n.id,
			kind:   subPaint,
			state:  computedDirty,
		}
	}
	rec := dyn.paintSub.beginRecord()
	committed := false
	var prevPhase framePhase
	if app != nil {
		prevPhase = app.phase
		app.phase = phasePaint
	}
	defer func() {
		r := recover()
		if app != nil {
			app.phase = prevPhase
		}
		p.paintRC.theme = nil
		p.paintRC.readTarget = nil
		if !committed {
			dyn.paintSub.abortRecord()
		}
		if app != nil {
			app.exitDeferralScope(committed && r == nil)
		}
		if r != nil {
			if isUncatchablePanic(r) {
				panic(r)
			}
			panic(phaseErrorPanic{nodeID: n.id, err: recoveredToError(r)})
		}
	}()
	p.paintRC = paintReadCtx{
		app:            app,
		theme:          th,
		readTarget:     rec,
		now:            p.now,
		motionModeVal:  p.effectiveMotionMode(),
		motionEpochVal: p.effectiveMotionEpoch(),
		verifyArena:    p.verifyOnly,
		noAnimClock:    !p.hasAnimationClock(),
	}
	evalPaintBindings(&p.paintRC, th, *b, dst)
	dyn.paintSub.commitRecord()
	if !p.styleTx.recordPaintAnim(n.id, rec.stillMoving, rec.delayWakeAt) && p.tree.canRecordAnimState() {
		p.tree.anim.setPaintMoving(n.id, rec.stillMoving)
		p.tree.anim.setDelayWake(n.id, delaySlotPaint, rec.delayWakeAt)
	}
	committed = true
}

func foldNodeCoreAndStates(n *RenderNode, activeFlags nodeFlags, dst *resolvedStyle) {
	if n.declaredStyle.spec != nil {
		dst.apply(&n.declaredStyle.spec.core)
		if activeFlags != 0 && n.declaredStyle.spec.states != nil {
			applyActiveStates(n.declaredStyle.spec.states, activeFlags, dst)
		}
		return
	}
	if n.cold == nil {
		return
	}
	c := &n.cold.styleChain
	c.foldCore(dst)
	if activeFlags == 0 {
		return
	}
	// Apply interaction states across the chain in canonical specificity order:
	// Hover < FocusWithin < Focus < Active < Disabled < Dragging < DragOver.
	applyChainStateSlot(c, activeFlags, flagHasHover, stateSlotHover, dst)
	applyChainStateSlot(c, activeFlags, flagHasFocusWithin, stateSlotFocusWithin, dst)
	applyChainStateSlot(c, activeFlags, flagHasFocus, stateSlotFocus, dst)
	applyChainStateSlot(c, activeFlags, flagHasActive, stateSlotActive, dst)
	applyChainStateSlot(c, activeFlags, flagDisabled, stateSlotDisabled, dst)
	applyChainStateSlot(c, activeFlags, flagHasDragging, stateSlotDragging, dst)
	applyChainStateSlot(c, activeFlags, flagHasDragOver, stateSlotDragOver, dst)
}

func applyActiveStates(st *stateStyleTable, activeFlags nodeFlags, dst *resolvedStyle) {
	if activeFlags&flagHasHover != 0 && st.hover != nil {
		dst.apply(st.hover)
	}
	if activeFlags&flagHasFocusWithin != 0 && st.focusWithin != nil {
		dst.apply(st.focusWithin)
	}
	if activeFlags&flagHasFocus != 0 && st.focus != nil {
		dst.apply(st.focus)
	}
	if activeFlags&flagHasActive != 0 && st.active != nil {
		dst.apply(st.active)
	}
	if activeFlags&flagDisabled != 0 && st.disabled != nil {
		dst.apply(st.disabled)
	}
	if activeFlags&flagHasDragging != 0 && st.dragging != nil {
		dst.apply(st.dragging)
	}
	if activeFlags&flagHasDragOver != 0 && st.dragOver != nil {
		dst.apply(st.dragOver)
	}
}

func applyChainStateSlot(c *styleChain, activeFlags, flag nodeFlags, kind stateSlotKind, dst *resolvedStyle) {
	if activeFlags&flag == 0 || c.s0 == nil {
		return
	}
	applySpecState(c.s0, kind, dst)
	if c.s1 == nil {
		return
	}
	applySpecState(c.s1, kind, dst)
	if c.more == nil {
		return
	}
	for _, sp := range *c.more {
		applySpecState(sp, kind, dst)
	}
}

func applySpecState(sp *styleSpec, kind stateSlotKind, dst *resolvedStyle) {
	if sp == nil || sp.states == nil {
		return
	}
	if slot := *stateSlotPtr(sp.states, kind); slot != nil {
		dst.apply(slot)
	}
}

func (p *framePipeline) applyDynamicDiffDirty(
	n *RenderNode,
	old *resolvedStyle,
	next *resolvedStyle,
	hadResolved bool,
	prevFlags nodeFlags,
	prevOpacity float32,
	prevDir LayoutDirection,
	th *Theme,
	nextDir LayoutDirection,
	effMask inheritedDirtyMask,
	effChanged bool,
	scaleLayerChanged bool,
) {
	var prevRS *resolvedStyle
	if hadResolved {
		prevRS = old
	} else if n.flags&flagStylePresented != 0 {
		if prev, ok := p.tree.presented.prevMap[n.id]; ok {
			var zero resolvedStyle
			if prev.hasStyle {
				prevRS = &prev.rs
			} else {
				prevRS = &zero
			}
		}
	}
	if prevRS == nil {
		if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			p.tree.markFocusWithinAncestorsRingDirty(n.parentPtr)
		}
		if (prevOpacity <= 0) != (n.opacity <= 0) {
			p.tree.ids.dirty = true
		}
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	hiddenChanged := n.flags&flagStyleHidden != prevFlags&flagStyleHidden
	opacityCrossZero := (prevOpacity <= 0) != (n.opacity <= 0)
	if hiddenChanged || opacityCrossZero || nextDir != prevDir {
		if n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
			p.tree.markFocusWithinAncestorsRingDirty(n.parentPtr)
		}
		if hiddenChanged || opacityCrossZero {
			p.tree.ids.dirty = true
		}
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	if prevRS.focusRingMode() != next.focusRingMode() && n.flags&(flagHasFocus|flagHasFocusWithin) != 0 {
		p.tree.markFocusWithinAncestorsRingDirty(n.parentPtr)
	}
	p.markEffectiveFlagDirty(n, prevFlags)
	if effMask&inhTheme != 0 && nodeNeedsThemeFocusRingRefresh(n) {
		p.tree.markDirty(n, dirtyPaint|dirtySummary)
	}
	if effChanged {
		p.tree.markDirty(n, dirtyPaint|dirtySummary)
	} else if scaleLayerChanged {
		p.tree.markDirty(n, dirtyPaint)
	}
	switch classifyStyleDiff(prevRS, next, th) {
	case styleDiffNone:
		if effMask&inhTheme != 0 || prevOpacity != n.opacity {
			p.tree.markDirty(n, dirtyPaint)
		}
		if effMask&inhTheme != 0 && styleUsesThemeElevation(next) && next.set[1]&sShadow == 0 {
			p.tree.markDirty(n, dirtySummary)
		}
	case styleDiffPaintOnly:
		if effMask&inhTheme != 0 && styleUsesThemeElevation(next) && next.set[1]&sShadow == 0 {
			p.tree.markDirty(n, dirtyPaint|dirtySummary)
			return
		}
		p.tree.markDirty(n, dirtyPaint)
	case styleDiffSummary:
		p.tree.markDirty(n, dirtyPaint|dirtySummary)
	default:
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
	}
}

func applyStyleInheritance(rs *resolvedStyle, ctx inheritedStyleCtx, rawText Color, hasRawText bool) inheritedStyleCtx {
	if rs == nil {
		return ctx
	}
	if rs.set[0]&sLayoutDirection != 0 && rs.layoutDirection != LayoutDirectionAutomatic {
		ctx.layoutDir = rs.layoutDirection
	}
	if hasRawText {
		ctx.textColor = rawText
	}
	if rs.set[1]&sTextRole != 0 && rs.textRole != TextRoleInherit {
		rfSize, rfLine, rfWeight := ctx.theme.ResolveTextRole(rs.textRole)
		if isFinite(rfSize) && rfSize > 0 && rs.set[0]&sFontSize == 0 {
			ctx.fontSize = rfSize
			ctx.hasExplicitFontSize = true
		}
		if rs.set[0]&sLineHeight == 0 {
			ctx.lineHeight = rfLine
		}
		if rfWeight != 0 && rs.set[0]&sWeight == 0 {
			ctx.weight = rfWeight
		}
	}
	if rs.set[0]&sFontSize != 0 {
		if isFinite(rs.fontSize) && rs.fontSize > 0 {
			ctx.fontSize = rs.fontSize
			ctx.hasExplicitFontSize = true
		} else {
			ctx.fontSize = resolveThemeFontSize(ctx.theme)
			ctx.hasExplicitFontSize = false
		}
	}
	if rs.set[0]&sLineHeight != 0 {
		ctx.lineHeight = rs.lineHeight
	}
	if rs.set[0]&sWeight != 0 {
		ctx.weight = rs.weight
	}
	if rs.set[0]&sTextAlign != 0 {
		ctx.textAlign = rs.textAlign
	}
	if rs.set[0]&sMaxLines != 0 {
		ctx.maxLines = rs.maxLines
	}
	if rs.set[0]&sTruncate != 0 {
		ctx.truncate = rs.truncate
	}
	if rs.set[1]&sOverflowWrap != 0 {
		ctx.overflowW = rs.overflowWrap
	}
	if rs.set[0]&sLang != 0 {
		ctx.lang = rs.lang
	}
	if rs.set[1]&sFontFamily != 0 {
		ctx.family = rs.fontFamily
		ctx.hasExplicitFamily = rs.fontFamily != 0
	}
	if rs.set[1]&sTextScaleFixed != 0 {
		ctx.textScaleFixed = rs.textScaleFixed
	}
	return ctx
}

func diffInheritedMask(old *resolvedStyle, oldHasRaw bool, oldRaw Color, next *resolvedStyle, nextHasRaw bool, nextRaw Color) inheritedDirtyMask {
	if old == nil && next == nil {
		return 0
	}
	var zero resolvedStyle
	if old == nil {
		old = &zero
	}
	if next == nil {
		next = &zero
	}
	var mask inheritedDirtyMask
	if oldHasRaw != nextHasRaw || (oldHasRaw && oldRaw != nextRaw) {
		mask |= inhTextColor
	}
	if textStyleInheritedChanged(old, next) {
		mask |= inhTextStyle
	}
	oldHidden := old.set[0]&sDisplay != 0 && old.hidden
	nextHidden := next.set[0]&sDisplay != 0 && next.hidden
	if oldHidden != nextHidden {
		mask |= inhHidden
	}
	if old.set[0]&sLayoutDirection != next.set[0]&sLayoutDirection || old.layoutDirection != next.layoutDirection {
		mask |= inhLayoutDir
	}
	return mask
}

func textStyleInheritedChanged(a, b *resolvedStyle) bool {
	const mask0 = sFontSize | sWeight | sTextAlign | sLineHeight | sMaxLines | sTruncate | sLang
	const mask1 = sFontFamily | sOverflowWrap | sTextScaleFixed | sTextRole
	if a.set[0]&mask0 != b.set[0]&mask0 || a.set[1]&mask1 != b.set[1]&mask1 {
		return true
	}
	return a.fontSize != b.fontSize ||
		a.weight != b.weight ||
		a.textAlign != b.textAlign ||
		a.lineHeight != b.lineHeight ||
		a.maxLines != b.maxLines ||
		a.truncate != b.truncate ||
		a.lang != b.lang ||
		a.fontFamily != b.fontFamily ||
		a.overflowWrap != b.overflowWrap ||
		a.textScaleFixed != b.textScaleFixed ||
		a.textRole != b.textRole
}

func styleUsesThemeShadow(rs *resolvedStyle) bool {
	return rs != nil && rs.set[1]&sShadow != 0 && rs.paintRareValues().shadow.Color.IsSemantic()
}

func styleUsesThemeElevation(rs *resolvedStyle) bool {
	return rs != nil && rs.elevationValue() != ElevationNone
}

func styleUsesThemeColor(rs *resolvedStyle) bool {
	if rs == nil {
		return false
	}
	if rs.colorTokens != 0 {
		return true
	}
	return styleUsesThemeShadow(rs) || styleUsesThemeElevation(rs)
}

func isNodeOpaque(n *RenderNode, rs *resolvedStyle, th *Theme) bool {
	if rs == nil || n.flags&flagStyleHidden != 0 || n.opacity < 1 {
		return false
	}
	if hasPositiveRadius(resolvedRadii(rs, n.effectiveLayoutDir())) {
		return false
	}
	if _, _, effActive := nodeVisualEffect(n); effActive {
		return false
	}
	elev := resolveElevation(rs, th)
	return elev.bgSet && elev.bg.A >= 1
}

func (p *framePipeline) syncTextColdFromStyle(n *RenderNode, rs *resolvedStyle, ctx inheritedStyleCtx, effMask inheritedDirtyMask) {
	if n.cold == nil || n.cold.text == nil {
		return
	}
	tc := n.cold.text
	prev := *tc
	tc.fontSize = ctx.fontSize
	tc.lineHeight = ctx.lineHeight
	tc.weight = ctx.weight
	tc.textAlign = ctx.textAlign
	tc.maxLines = ctx.maxLines
	tc.truncate = ctx.truncate
	tc.overflowWrap = ctx.overflowW
	tc.lang = ctx.lang
	tc.family = ctx.family
	tc.textScaleFixed = ctx.textScaleFixed
	tc.color = ctx.textColor.Resolve(ctx.theme)
	tc.redacted = n.flags&flagRedacted != 0
	if rs != nil && rs.set[0]&sUnderline != 0 {
		tc.underline = rs.underline
	} else {
		tc.underline = UnderlineNone
	}
	richPaintDirty, richSummaryDirty := syncRichVisualsFromStyle(tc, ctx.theme)
	metricsDirty := tc.metricsChanged(prev) || (effMask&inhTheme != 0 && (tc.fontSize != prev.fontSize || tc.family != prev.family))
	if metricsDirty {
		tc.para = nil
		if n.layoutID != invalidLayoutID && p.tree.layout != nil {
			p.tree.layout.MarkDirty(n.layoutID)
		}
		p.tree.markDirty(n, dirtyLayout|dirtyPaint|dirtySemantics|dirtySummary)
		return
	}
	var dirty dirtyFlags
	if tc.color != prev.color || tc.underline != prev.underline || richPaintDirty {
		dirty |= dirtyPaint
	}
	if richSummaryDirty || (tc.rich == nil && (tc.underline == UnderlineWavy) != (prev.underline == UnderlineWavy)) {
		dirty |= dirtySummary
	}
	if dirty != 0 {
		p.tree.markDirty(n, dirty)
	}
}

func (p *framePipeline) syncCanvasColdFromStyle(n *RenderNode, ctx inheritedStyleCtx, effMask inheritedDirtyMask) {
	if n == nil || n.cold == nil || n.cold.canvas == nil {
		return
	}
	cc := n.cold.canvas
	fontSize := ctx.fontSize
	weight := ctx.weight
	if weight == 0 {
		weight = Regular
	}
	next := canvasTextStyle{
		fontSize:  fontSize,
		weight:    weight,
		color:     ctx.textColor.Resolve(ctx.theme),
		lang:      ctx.lang,
		family:    ctx.family,
		layoutDir: ctx.layoutDir,
	}
	if !cc.hasTextStyle || !canvasTextStyleEqual(cc.textStyle, next) || effMask&inhTheme != 0 {
		cc.textStyle = next
		cc.hasTextStyle = true
		p.tree.markDirty(n, dirtyPaint)
	}
}

func nodeClipsContent(n *RenderNode, rs *resolvedStyle) bool {
	if n.kind == kindScrollView || n.kind == kindVirtualScroll || editableMultiLineScrollEligible(n) {
		return true
	}
	return rs != nil && ((rs.set[0]&sOverflowX != 0 && rs.overflowX != overflowVisible) ||
		(rs.set[0]&sOverflowY != 0 && rs.overflowY != overflowVisible))
}

func (p *framePipeline) syncNodeScrollableStyle(n *RenderNode, rs *resolvedStyle) {
	var canX, canY bool
	switch {
	case n.kind == kindScrollView || n.kind == kindVirtualScroll:
		sc := n.ensureScrollCold()
		canX = sc.axis == ScrollAxisHorizontal || sc.axis == ScrollAxisBoth
		canY = sc.axis != ScrollAxisHorizontal
	case n.kind == kindEditableText:
		canY = editableMultiLineScrollEligible(n)
	case rs != nil:
		canX = rs.set[0]&sOverflowX != 0 && rs.overflowX == overflowScroll
		canY = rs.set[0]&sOverflowY != 0 && rs.overflowY == overflowScroll
	default:
	}
	isScrollable := canX || canY
	wasScrollable := n.flags&flagScrollable != 0
	if isScrollable {
		sc := n.scrollCold()
		if (!wasScrollable || sc == nil || sc.canScrollX != canX || sc.canScrollY != canY) && p.styleTx.active {
			p.styleTx.recordScrollRuntimeBaseline(n, sc, wasScrollable)
		}
		updateFlag(&n.flags, flagScrollable, true)
		sc = n.ensureScrollCold()
		sc.canScrollX = canX
		sc.canScrollY = canY
		if sc.hasPrevOffset && sc.prevOffset != sc.offset {
			p.markScrollPrevDirty(n)
		}
		return
	}
	sc := n.scrollCold()
	if sc == nil {
		updateFlag(&n.flags, flagScrollable, false)
		return
	}
	// Preserve prevOffset/prevScale/hasPrevOffset until commitDirtyScrollPrev so
	// Phase 1-4a retire snapshots keep accurate pre-frame coordinates.
	hadState := sc.hasNonZeroRuntimeOrObservation()
	if (hadState || wasScrollable) && p.styleTx.active {
		p.styleTx.recordScrollRuntimeBaseline(n, sc, wasScrollable)
	}
	updateFlag(&n.flags, flagScrollable, false)
	sc.clearRuntimeState()
	if hadState {
		p.markScrollPrevDirty(n)
	}
}

func updateFlag(dst *nodeFlags, bit nodeFlags, on bool) {
	if on {
		*dst |= bit
		return
	}
	*dst &^= bit
}
