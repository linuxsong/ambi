package core

import (
	"slices"
	"time"
)

// presentedStylePrev snapshots a node's pre-frame presented style and inherited
// raw text/theme context before Phase 1 overwrites its declared style or parent.
type presentedStylePrev struct {
	rs               resolvedStyle
	hasStyle         bool
	hasRawText       bool
	rawText          Color
	effInheritedText Color
	theme            *Theme
}

// presentedStyleState splits presented style authority into two explicit tiers:
//   - Layer A (durable across skipPaint and raw-panic frames): pendingSync, and prevMap
//     which preserves pre-frame presented style snapshots under Plan A until consumed
//     and cleared by the next successful non-skipPaint PONR Step B.4.
//   - Layer B (published only at PONR Step B.4): appTheme.
type presentedStyleState struct {
	appTheme    *Theme
	prevMap     map[NodeID]presentedStylePrev
	pendingSync bool
}

func (p *framePipeline) resolveDynamicPrevBaseline(
	n *RenderNode,
	dyn *dynamicStyleCold,
	entry *dynStyleTxEntry,
) (
	hadResolved bool,
	oldHasRaw bool,
	oldRaw Color,
	prevEffScale float32,
	prevEffRot float32,
	prevEffActive bool,
	prevMovingScale bool,
	prevFlags nodeFlags,
	prevOpacity float32,
	prevDir LayoutDirection,
) {
	if entry != nil {
		hadResolved = entry.hadDyn && entry.prevSnap.hasResolved
		if hadResolved {
			p.styleScratch = entry.prevSnap.resolved
			oldHasRaw = entry.prevSnap.hasRawTextColor
			oldRaw = entry.prevSnap.lastRawTextColor
		} else {
			p.styleScratch = resolvedStyle{}
		}
		prevEffScale, prevEffRot, prevEffActive = prevVisualEffectFromEntry(n, entry)
		prevMovingScale = nodeHasLiveMovingScale(n)
		prevFlags = (n.flags &^ styleRollbackHotFlags) | entry.prevHotFlags
		recomputeStyleDerivedHotFlags(&prevFlags)
		prevOpacity = entry.prevOpacity
		prevDir = entry.prevLayoutDir
		return
	}
	hadResolved = dyn.hasResolved
	if hadResolved {
		p.styleScratch = dyn.resolved
		oldHasRaw = dyn.hasRawTextColor
		oldRaw = dyn.lastRawTextColor
	} else {
		p.styleScratch = resolvedStyle{}
	}
	prevEffScale, prevEffRot, prevEffActive = nodeVisualEffect(n)
	prevMovingScale = nodeHasLiveMovingScale(n)
	prevFlags = n.flags
	prevOpacity = n.opacity
	prevDir = n.effectiveLayoutDir()
	return
}

func prevVisualEffectFromEntry(n *RenderNode, entry *dynStyleTxEntry) (scale, rot float32, active bool) {
	if entry.hadDyn && entry.prevSnap.hasResolved {
		if entry.prevSnap.hasEffOverride {
			s, r := entry.prevSnap.effScale, entry.prevSnap.effRotation
			return s, r, s != 1 || r != 0
		}
		s, r := styleEffectiveScaleRotation(&entry.prevSnap.resolved)
		return s, r, s != 1 || r != 0
	}
	var scratch resolvedStyle
	rs, _, _ := declaredNodeStyleSnapshot(n, &scratch)
	s, r := styleEffectiveScaleRotation(rs)
	return s, r, s != 1 || r != 0
}

func (t *treeStore) hasPresentedPrev(id NodeID) bool {
	if t == nil || len(t.presented.prevMap) == 0 {
		return false
	}
	_, ok := t.presented.prevMap[id]
	return ok
}

func (t *treeStore) recordPresentedPrevStyle(n *RenderNode, prevText Color, prevTheme *Theme) {
	if t == nil || n == nil || n.flags&flagStylePresented == 0 {
		return
	}
	if _, exists := t.presented.prevMap[n.id]; exists {
		return
	}
	var scratch resolvedStyle
	rs, hasRaw, raw := snapshotNodePrevStyle(n, &scratch)
	prev := presentedStylePrev{
		hasRawText:       hasRaw,
		rawText:          raw,
		effInheritedText: prevText,
		theme:            prevNodePresentedTheme(t, n, prevTheme),
	}
	if rs != nil {
		prev.rs = *rs
		prev.hasStyle = true
	}
	if t.presented.prevMap == nil {
		t.presented.prevMap = make(map[NodeID]presentedStylePrev, 8)
	}
	t.presented.prevMap[n.id] = prev
}

func nodePresentedTheme(t *treeStore, n *RenderNode) *Theme {
	var prevMap map[NodeID]presentedStylePrev
	if t != nil {
		prevMap = t.presented.prevMap
	}
	for cur := n; cur != nil; cur = cur.parentPtr {
		if prev, ok := prevMap[cur.id]; ok && prev.theme != nil {
			return prev.theme
		}
		if cur.isOverlayHost() {
			if ov := cur.overlayCold(); ov != nil && ov.state == overlayActive && ov.presentedTheme != nil {
				return ov.presentedTheme
			}
		}
		if cur.cold != nil && cur.cold.theme != nil && cur.cold.theme.presentedOverride != nil {
			return cur.cold.theme.presentedOverride
		}
	}
	if t != nil && t.presented.appTheme != nil {
		return t.presented.appTheme
	}
	if t != nil && t.app != nil {
		return t.app.Theme()
	}
	return LightTheme()
}

func prevNodePresentedTheme(t *treeStore, n *RenderNode, parentPrevTheme *Theme) *Theme {
	if n != nil && t != nil {
		if prev, ok := t.presented.prevMap[n.id]; ok && prev.theme != nil {
			return prev.theme
		}
	}
	if n != nil && n.cold != nil && n.cold.theme != nil && n.cold.theme.presentedOverride != nil {
		return n.cold.theme.presentedOverride
	}
	if parentPrevTheme != nil {
		return parentPrevTheme
	}
	return nodePresentedTheme(t, n)
}

func prevNodeEffectiveRawTextColor(t *treeStore, n *RenderNode, parentPrevText Color) Color {
	if n == nil {
		return parentPrevText
	}
	if t != nil {
		if prev, ok := t.presented.prevMap[n.id]; ok {
			if prev.hasRawText {
				return prev.rawText
			}
			return prev.effInheritedText
		}
	}
	var scratch resolvedStyle
	_, hasRaw, raw := snapshotNodePrevStyle(n, &scratch)
	if hasRaw {
		return raw
	}
	return parentPrevText
}

func declaredNodeStyleSnapshot(p *RenderNode, scratch *resolvedStyle) (rs *resolvedStyle, hasRaw bool, raw Color) {
	if p == nil {
		return nil, false, Color{}
	}
	if p.declaredStyle.spec != nil {
		rs = &p.declaredStyle.spec.core
	} else if p.cold != nil && p.cold.styleChain.s0 != nil {
		if p.cold.styleChain.s1 == nil && p.cold.styleChain.more == nil {
			rs = &p.cold.styleChain.s0.core
		} else {
			*scratch = resolvedStyle{}
			p.cold.styleChain.foldCore(scratch)
			rs = scratch
		}
	}
	if rs != nil && rs.set[0]&sTextColor != 0 {
		raw = rs.rawTextColor()
		return rs, true, raw
	}
	return rs, false, Color{}
}

func declaredNodeRawTextColor(p *RenderNode) (Color, bool) {
	var scratch resolvedStyle
	_, hasRaw, raw := declaredNodeStyleSnapshot(p, &scratch)
	return raw, hasRaw
}

func nodeHasActiveTextTransition(n *RenderNode) bool {
	return n != nil && n.cold != nil && n.cold.anim != nil && n.cold.anim.channels[animChText].phase != animSettled
}

func nodeEffectiveTextTransitionActive(t *treeStore, n *RenderNode) bool {
	if n != nil && t != nil && t.styleTx != nil && t.styleTx.active {
		if idx, ok := t.styleTx.animIndex[n.id]; ok {
			e := &t.styleTx.animEntries[idx]
			return !e.clearAnim && e.hasNextAnim && e.nextAnim.channels[animChText].phase != animSettled
		}
	}
	return nodeHasActiveTextTransition(n)
}

func effectiveDynRawTextColor(t *treeStore, n *RenderNode, resolved *resolvedStyle, hasRaw bool, raw Color) (Color, bool) {
	if nodeEffectiveTextTransitionActive(t, n) {
		return resolved.textColor.Color(), true
	}
	return raw, hasRaw
}

func presentedDynRawTextColor(n *RenderNode, resolved *resolvedStyle, hasRaw bool, raw Color) (Color, bool) {
	if nodeHasActiveTextTransition(n) {
		return resolved.textColor.Color(), true
	}
	return raw, hasRaw
}

func nodePresentedRawTextColor(t *treeStore, p *RenderNode) (Color, bool) {
	if t != nil {
		if prev, ok := t.presented.prevMap[p.id]; ok {
			if prev.hasRawText {
				return prev.rawText, true
			}
			return prev.effInheritedText, true
		}
		if t.styleTx != nil && t.styleTx.active {
			if idx, ok := t.styleTx.dynIndex[p.id]; ok {
				e := &t.styleTx.dynEntries[idx]
				if e.hadDyn && e.prevSnap.hasResolved {
					return presentedDynRawTextColor(p, &e.prevSnap.resolved, e.prevSnap.hasRawTextColor, e.prevSnap.lastRawTextColor)
				}
				return declaredNodeRawTextColor(p)
			}
		}
	}
	var scratch resolvedStyle
	_, hasRaw, raw := snapshotNodePrevStyle(p, &scratch)
	return raw, hasRaw
}

func nodePresentedInheritedRawTextColor(t *treeStore, n *RenderNode) Color {
	if n == nil {
		return ColorText
	}
	for p := n.parentPtr; p != nil; p = p.parentPtr {
		if p.isOverlayHost() {
			if ov := p.overlayCold(); ov != nil && ov.hasPresentedInheritedTextColor {
				return ov.presentedInheritedTextColor
			}
			return ColorText
		}
		if raw, ok := nodePresentedRawTextColor(t, p); ok {
			return raw
		}
	}
	return ColorText
}

func (p *framePipeline) hasStagedOrLiveAnim(n *RenderNode) bool {
	if n == nil {
		return false
	}
	if n.cold != nil && n.cold.anim != nil {
		return true
	}
	if p != nil && p.styleTx.active {
		_, ok := p.styleTx.animIndex[n.id]
		return ok
	}
	return false
}

// --- PONR Step B.4: Finalize Presented Style & Two-Pass Collapsed Target Restore ---

func (p *framePipeline) promoteSkipPaintDynEntryToPrevMap(e *dynStyleTxEntry) {
	n := e.node
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	// Entries created solely by recordScrollRuntimeBaseline on static nodes have no
	// dynamic style state to promote or re-dirty across skipPaint.
	if e.hasScrollSnap && !e.hadDyn && !e.hasTarget && !e.retiredToStatic && (n.cold == nil || n.cold.dynStyle == nil) {
		return
	}
	t := p.tree
	_, hasPrev := t.presented.prevMap[n.id]
	if !hasPrev && e.hadDyn && e.prevSnap.hasResolved && !e.retiredToStatic && n.cold != nil && n.cold.dynStyle != nil {
		dyn := n.cold.dynStyle
		if dyn.hasResolved &&
			dyn.resolved == e.prevSnap.resolved &&
			dyn.hasRawTextColor == e.prevSnap.hasRawTextColor &&
			dyn.lastRawTextColor == e.prevSnap.lastRawTextColor &&
			dyn.hasEffOverride == e.prevSnap.hasEffOverride &&
			dyn.effScale == e.prevSnap.effScale &&
			dyn.effRotation == e.prevSnap.effRotation {
			return
		}
	}
	if n.flags&flagStylePresented != 0 && !hasPrev {
		prev := presentedStylePrev{
			effInheritedText: nodePresentedInheritedRawTextColor(t, n),
			theme:            nodePresentedTheme(t, n),
		}
		if e.hadDyn && e.prevSnap.hasResolved {
			prev.rs = e.prevSnap.resolved
			prev.hasStyle = true
			prev.rawText, prev.hasRawText = presentedDynRawTextColor(n, &e.prevSnap.resolved, e.prevSnap.hasRawTextColor, e.prevSnap.lastRawTextColor)
		} else {
			var scratch resolvedStyle
			rs, hasRaw, raw := declaredNodeStyleSnapshot(n, &scratch)
			if rs != nil {
				prev.rs = *rs
				prev.hasStyle = true
			}
			prev.hasRawText = hasRaw
			prev.rawText = raw
		}
		if t.presented.prevMap == nil {
			t.presented.prevMap = make(map[NodeID]presentedStylePrev, 8)
		}
		t.presented.prevMap[n.id] = prev
	}
	t.markDirty(n, dirtyStyle)
}

func (p *framePipeline) deferStyleAnimTxForSkipPaint() {
	if p == nil || p.tree == nil {
		return
	}
	t := p.tree
	t.presented.pendingSync = true
	// Must execute while p.styleTx.active == true (strictly before B.6 clearStyleAnimTx)
	// so nodePresentedInheritedRawTextColor reads true pre-frame ancestor snapshots.
	for i := range p.styleTx.dynEntries {
		p.promoteSkipPaintDynEntryToPrevMap(&p.styleTx.dynEntries[i])
	}
	for i := range p.styleTx.animEntries {
		e := &p.styleTx.animEntries[i]
		if n := e.node; n != nil && n.flags&flagDead == 0 {
			animChanged := e.clearAnim || !e.hasNextAnim || n.cold == nil || n.cold.anim == nil || *n.cold.anim != e.nextAnim
			if !animChanged && t.canRecordAnimState() {
				rec := t.anim.delayWakes[n.id]
				animChanged = t.anim.hasTransition(n.id) != e.moving ||
					!rec.transitionAt.Equal(e.delayAt)
			}
			if animChanged {
				// Re-arm paintSub so the next visible frame cannot short-circuit
				// past a transition deferred at t=0 when dyn.resolved stayed equal
				// to e.prevSnap and left prevMap empty.
				markNodePaintSubDirty(n)
				t.markDirty(n, dirtyStyle)
			}
		}
	}
	for _, id := range p.styleTx.presentedNodes {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 && n.flags&flagHidden != 0 && n.cold != nil && n.cold.anim != nil {
			t.markDirty(n, dirtyStyle)
		}
	}
	if !t.canRecordAnimState() {
		clear(p.styleTx.virtualRowSubEntries)
		return
	}
	commitPaintAnimPool(t, p.styleTx.paintAnimPool)
	commitVirtualRowAnimPool(t, p.styleTx.virtualRowSubEntries)
}

func isLiveMountedVirtualRowSub(t *treeStore, host *RenderNode, sub *nodeSubscriber) bool {
	if t == nil || host == nil || sub == nil || host.flags&flagDead != 0 || host.kind != kindVirtualScroll {
		return false
	}
	vc := host.virtualCold()
	if vc == nil {
		return false
	}
	for i := range vc.mountedRows {
		e := &vc.mountedRows[i]
		if e.rowSub != sub {
			continue
		}
		rn := t.arena.resolve(e.nodeID)
		return rn != nil && rn.flags&flagDead == 0
	}
	return false
}

func commitVirtualRowAnimPool(t *treeStore, entries map[*nodeSubscriber]virtualRowAnimTxEntry) {
	if t == nil || len(entries) == 0 {
		return
	}
	for sub, e := range entries {
		if sub == nil {
			continue
		}
		host := t.arena.resolve(sub.nodeID)
		if isLiveMountedVirtualRowSub(t, host, sub) {
			t.anim.setVirtualRowMoving(sub, e.moving)
			t.anim.setVirtualRowDelayWake(sub, e.delayAt)
		} else {
			t.anim.clearVirtualRowSub(sub)
		}
	}
	clear(entries)
}

func commitPaintAnimPool(t *treeStore, pool map[NodeID]paintAnimTxEntry) {
	for id, pe := range pool {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 && n.hasPaintBindings() {
			t.anim.setPaintMoving(id, pe.moving)
			t.anim.setDelayWake(id, delaySlotPaint, pe.delayAt)
		} else {
			t.anim.clearPaintNode(id)
		}
	}
}

func (p *framePipeline) finalizePresentedStyleTx(root *RenderNode, skipPaint bool, baseTheme *Theme) {
	if p == nil || p.tree == nil {
		return
	}
	if skipPaint {
		p.deferStyleAnimTxForSkipPaint()
		return
	}
	t := p.tree
	tx := &p.styleTx

	// Pass 1: restore collapsed/hidden transition nodes back to logical target values
	// so unfolding on a subsequent frame never solidifies mid-flight colors/effects.
	for i := range tx.dynEntries {
		e := &tx.dynEntries[i]
		n := e.node
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if e.retiredToStatic && n.cold != nil {
			n.cold.anim = nil
			if n.cold.dynStyle != nil && n.cold.dynStyle.paintSub == nil {
				n.cold.dynStyle = nil
			}
			p.clearNodeStyleTransitionClock(n.id)
			continue
		}
		if n.flags&flagHidden == 0 || !e.hasTarget {
			continue
		}
		p.restoreCollapsedAnimTarget(n, &e.targetResolved, e.targetHasRawText, e.targetRawText, e.targetOpacity, e.targetTheme)
	}
	// Also restore pure-layout/resize collapsed nodes that skipped Phase 2 (not in tx.dynEntries)
	// using the logical target snapshot persisted on cold nodeAnimCold.
	var collapsedLayoutBuf [8]*RenderNode
	collapsedLayout := collapsedLayoutBuf[:0]
	for _, id := range tx.presentedNodes {
		if _, inDyn := tx.dynIndex[id]; inDyn {
			continue
		}
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden == 0 || n.cold == nil || n.cold.anim == nil {
			continue
		}
		a := n.cold.anim
		if a.hasTarget {
			targetTheme, _ := logicalEffectiveThemeAndText(t, n, baseTheme)
			p.restoreCollapsedAnimTarget(n, &a.targetResolved, a.targetHasRawText, a.targetRawText, a.targetOpacity, targetTheme)
			collapsedLayout = append(collapsedLayout, n)
		} else {
			n.cold.anim = nil
			n.flags &^= flagStylePresented
			p.clearNodeStyleTransitionClock(n.id)
		}
	}
	// Pass 1b: resync collapsed descendants' Text/Editable/Canvas logical target colors
	// after all collapsed ancestors' dynStyle values have been restored in Pass 1.
	for i := range tx.dynEntries {
		e := &tx.dynEntries[i]
		n := e.node
		if n == nil || n.flags&flagDead != 0 || n.flags&flagHidden == 0 || !e.hasTarget || e.retiredToStatic {
			continue
		}
		p.restoreCollapsedSubtreeTextTargets(n, baseTheme)
	}
	for _, n := range collapsedLayout {
		p.restoreCollapsedSubtreeTextTargets(n, baseTheme)
	}

	// Pass 2: publish flagStylePresented, staged nodeAnimCold, paintAnim, theme shells, overlay text colors.
	for _, id := range tx.presentedNodes {
		n := t.arena.resolve(id)
		if n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
			continue
		}
		updateFlag(&n.flags, flagStylePresented, n.flags&flagHidden == 0)
	}
	for i := range tx.animEntries {
		e := &tx.animEntries[i]
		id := e.id
		n := e.node
		if n == nil || n.flags&flagDead != 0 {
			continue
		}
		if n.flags&flagHidden != 0 || e.clearAnim || !e.hasNextAnim {
			if n.cold != nil {
				n.cold.anim = nil
			}
			if t.canRecordAnimState() {
				t.anim.setTransitionMoving(id, false)
				t.anim.setDelayWake(id, delaySlotTransition, time.Time{})
			}
			continue
		}
		c := n.ensureCold()
		if c.anim == nil {
			cp := e.nextAnim
			c.anim = &cp
		} else {
			*c.anim = e.nextAnim
		}
		if t.canRecordAnimState() {
			t.anim.setTransitionMoving(id, e.moving)
			t.anim.setDelayWake(id, delaySlotTransition, e.delayAt)
		}
	}
	if t.canRecordAnimState() {
		commitPaintAnimPool(t, tx.paintAnimPool)
		commitVirtualRowAnimPool(t, tx.virtualRowSubEntries)
	} else {
		clear(tx.virtualRowSubEntries)
	}
	for _, n := range tx.themeShells {
		if n == nil || n.flags&flagDead != 0 || n.cold == nil || n.cold.theme == nil {
			continue
		}
		if n.cold.theme.override == nil {
			n.cold.theme = nil
		} else {
			n.cold.theme.presentedOverride = n.cold.theme.override
		}
	}
	for _, ovNode := range tx.overlayTextHosts {
		if ovNode == nil || ovNode.flags&flagDead != 0 {
			continue
		}
		if ov := ovNode.overlayCold(); ov != nil && ov.hasInheritedCtx {
			ov.hasPresentedInheritedTextColor = true
			ov.presentedInheritedTextColor = ov.inheritedCtx.textColor
			if ov.state == overlayActive {
				ov.presentedTheme = ov.inheritedCtx.theme
			} else {
				ov.presentedTheme = nil
			}
		}
	}
	t.presented.appTheme = baseTheme

	if t.presented.pendingSync {
		p.syncTreePresentedState(root, baseTheme)
	}
	clear(t.presented.prevMap)
	t.presented.pendingSync = false
}

func (p *framePipeline) clearNodeStyleTransitionClock(id NodeID) {
	if p != nil && p.tree != nil && p.tree.canRecordAnimState() {
		p.tree.anim.setTransitionMoving(id, false)
		p.tree.anim.setDelayWake(id, delaySlotTransition, time.Time{})
	}
}

func (p *framePipeline) restoreCollapsedAnimTarget(
	n *RenderNode,
	targetRS *resolvedStyle,
	hasRaw bool,
	raw Color,
	opacity float32,
	targetTheme *Theme,
) {
	if n.cold != nil && n.cold.dynStyle != nil {
		dyn := n.cold.dynStyle
		dyn.resolved = *targetRS
		dyn.hasRawTextColor = hasRaw
		dyn.lastRawTextColor = raw
		dyn.hasEffOverride = false
		dyn.effScale = 0
		dyn.effRotation = 0
		n.opacity = opacity
		updateFlag(&n.flags, flagOpaque, isNodeOpaque(n, &dyn.resolved, targetTheme))
	}
	if n.cold != nil {
		n.cold.anim = nil
	}
	n.flags &^= flagStylePresented
	p.clearNodeStyleTransitionClock(n.id)
}

func (p *framePipeline) syncTreePresentedState(root *RenderNode, baseTheme *Theme) {
	if p == nil || p.tree == nil {
		return
	}
	if root != nil {
		syncPresentedSubtree(root, false)
	}
	p.tree.presented.appTheme = baseTheme
}

func syncPresentedSubtree(n *RenderNode, inInactiveOverlay bool) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	if n.cold != nil && n.cold.theme != nil {
		if n.cold.theme.override == nil {
			n.cold.theme = nil
		} else {
			n.cold.theme.presentedOverride = n.cold.theme.override
		}
	}
	nextInactive := inInactiveOverlay
	if n.isOverlayHost() {
		if ov := n.overlayCold(); ov != nil {
			if ov.hasInheritedCtx {
				ov.hasPresentedInheritedTextColor = true
				ov.presentedInheritedTextColor = ov.inheritedCtx.textColor
				if ov.state == overlayActive {
					ov.presentedTheme = ov.inheritedCtx.theme
				} else {
					ov.presentedTheme = nil
				}
			}
			if ov.state != overlayActive {
				nextInactive = true
			}
		}
	} else {
		presented := !nextInactive && n.flags&flagHidden == 0
		updateFlag(&n.flags, flagStylePresented, presented)
	}
	for _, ch := range n.children {
		syncPresentedSubtree(ch, nextInactive)
	}
}

func logicalEffectiveThemeAndText(t *treeStore, n *RenderNode, baseTheme *Theme) (*Theme, Color) {
	var stack [16]*RenderNode
	chain := stack[:0]
	for cur := n; cur != nil; cur = cur.parentPtr {
		chain = append(chain, cur)
	}
	th := baseTheme
	if th == nil {
		th = LightTheme()
	}
	textC := ColorText
	for _, cur := range slices.Backward(chain) {
		if ov := cur.themeOverride(); ov != nil {
			th = ov
		}
		if cur.hasResolvedDynStyle() {
			if cur.flags&flagHidden == 0 && nodeEffectiveTextTransitionActive(t, cur) {
				textC = cur.cold.dynStyle.resolved.textColor.Color()
			} else if cur.cold.dynStyle.hasRawTextColor {
				textC = cur.cold.dynStyle.lastRawTextColor
			}
			continue
		}
		if rs, _ := cur.effectiveResolvedStyle(); rs != nil && rs.set[0]&sTextColor != 0 {
			textC = rs.rawTextColor()
		}
	}
	return th, textC
}

func (p *framePipeline) restoreCollapsedSubtreeTextTargets(root *RenderNode, baseTheme *Theme) {
	th, textC := logicalEffectiveThemeAndText(p.tree, root.parentPtr, baseTheme)
	var walk func(n *RenderNode, curTheme *Theme, curText Color)
	walk = func(n *RenderNode, curTheme *Theme, curText Color) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if ov := n.themeOverride(); ov != nil {
			curTheme = ov
		}
		if n.hasResolvedDynStyle() {
			if n.cold.dynStyle.hasRawTextColor {
				curText = n.cold.dynStyle.lastRawTextColor
			}
		} else if rs, _ := n.effectiveResolvedStyle(); rs != nil && rs.set[0]&sTextColor != 0 {
			curText = rs.rawTextColor()
		}
		switch n.kind {
		case kindText:
			if n.cold != nil && n.cold.text != nil {
				n.cold.text.color = curText.Resolve(curTheme)
			}
		case kindCanvas:
			if n.cold != nil && n.cold.canvas != nil && n.cold.canvas.hasTextStyle {
				n.cold.canvas.textStyle.color = curText.Resolve(curTheme)
			}
		case kindEditableText:
			if n.cold != nil && n.cold.editable != nil {
				c := curText.Resolve(curTheme)
				n.cold.editable.color = c
				n.cold.editable.caretColor = c
			}
			p.tree.editableNeedsResolve = true
		case kindOverlay:
			if ov := n.overlayCold(); ov != nil && ov.hasInheritedCtx {
				ov.inheritedCtx.textColor = curText
				ov.inheritedCtx.theme = curTheme
			}
		case kindVirtualScroll:
			if vc := n.virtualCold(); vc != nil && vc.hasInheritedCtx {
				vc.inheritedCtx.textColor = curText
				vc.inheritedCtx.theme = curTheme
			}
		default:
		}
		for _, ch := range n.children {
			walk(ch, curTheme, curText)
		}
	}
	walk(root, th, textC)
}
