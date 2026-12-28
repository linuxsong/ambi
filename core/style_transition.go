package core

import (
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const scaleLayerCooldown = 160 * time.Millisecond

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

type framePublishStage uint8

const (
	publishStageNone framePublishStage = iota
	publishStagePaintStaged
	publishStageEmptyClearStaged
)

// framePublishScratch holds long-lived reusable staging buffers on framePipeline
// so steady-state 2PC frame publishing achieves 0 allocs/op.
type framePublishScratch struct {
	stagedRefs        map[*Ref]NodeID
	refsReady         bool
	refsChanged       bool
	stagedTextStates  map[*TextFieldState]NodeID
	nextTextHosts     map[*TextFieldState]textFieldHostEntry
	textReady         bool
	textChanged       bool
	stagedScrollCtrls map[*ScrollController]NodeID
	scrollReady       bool
	scrollChanged     bool
	idScratch         idIndexScratch
	semScratch        semExportScratch
	stagedSem         stagedSemExport
}

func (s *framePublishScratch) reset() {
	clear(s.stagedRefs)
	s.refsReady = false
	s.refsChanged = false
	clear(s.stagedTextStates)
	clear(s.nextTextHosts)
	s.textReady = false
	s.textChanged = false
	clear(s.stagedScrollCtrls)
	s.scrollReady = false
	s.scrollChanged = false
	s.idScratch.reset()
	s.semScratch.reset()
	s.stagedSem = stagedSemExport{}
}

// --- Lightweight Layer-2 Overlay Publish Transaction ---

type ovAnimOp struct {
	id        NodeID
	clearNode bool
	moving    bool
	delayAt   time.Time
}

// overlayPublishTx stages overlay tree.anim updates until PONR Step B.5.
// Build-sub dep clears and detached child stageSubtreeUnmount execute eagerly in place
// because Plan A (ADR-127:20) never rewinds live tree topology and eager flagging prevents
// same-frame restart GlobalKey/buildSub resurrection races.
type overlayPublishTx struct {
	active          bool
	deferredAnimOps []ovAnimOp
}

func (tx *overlayPublishTx) deferOverlayAnimClear(id NodeID) bool {
	if tx == nil || !tx.active {
		return false
	}
	tx.deferredAnimOps = append(tx.deferredAnimOps, ovAnimOp{
		id:        id,
		clearNode: true,
	})
	return true
}

func (tx *overlayPublishTx) deferOverlayAnimReconcile(id NodeID, moving bool, delayAt time.Time) bool {
	if tx == nil || !tx.active {
		return false
	}
	tx.deferredAnimOps = append(tx.deferredAnimOps, ovAnimOp{
		id:      id,
		moving:  moving,
		delayAt: delayAt,
	})
	return true
}

func (p *framePipeline) beginOverlayPublishTx() {
	if p == nil {
		return
	}
	p.overlayTx.active = true
}

func (p *framePipeline) resetOverlayPublishTx() {
	if p == nil {
		return
	}
	ov := &p.overlayTx
	ov.active = false
	clear(ov.deferredAnimOps)
	ov.deferredAnimOps = ov.deferredAnimOps[:0]
}

// commitOverlayTx executes PONR Step B.5 (strictly AFTER B.4 finalizePresentedStyleTx).
func (p *framePipeline) commitOverlayTx() {
	if p == nil || !p.overlayTx.active {
		return
	}
	ov := &p.overlayTx
	if p.tree != nil && p.tree.canRecordAnimState() {
		for _, op := range ov.deferredAnimOps {
			if op.clearNode {
				p.tree.anim.clearNode(op.id)
				continue
			}
			p.tree.anim.setReconcileMoving(op.id, op.moving)
			p.tree.anim.setDelayWake(op.id, delaySlotReconcile, op.delayAt)
		}
	}
}

// rollbackOverlayPublishTx discards staged tree.anim writes and marks affected
// live overlay hosts dirty so the next recovery frame recomputes their anim state.
func (p *framePipeline) rollbackOverlayPublishTx() {
	if p == nil || !p.overlayTx.active {
		return
	}
	ov := &p.overlayTx
	if p.tree != nil {
		for _, op := range ov.deferredAnimOps {
			ovNode := p.tree.arena.resolve(op.id)
			active := ovNode != nil && ovNode.flags&flagDead == 0 && ovNode.overlayCold() != nil && ovNode.overlayCold().state == overlayActive
			if op.clearNode || !active {
				if p.tree.canRecordAnimState() {
					p.tree.anim.clearNode(op.id)
				}
				continue
			}
			ovNode.overlayCold().ovDirty |= ovDirtyContent
			p.tree.markOverlaySubDirty(ovNode)
		}
	}
	p.resetOverlayPublishTx()
}

// --- Style & Animation Transaction Types (0 allocs/op steady state) ---

type dynStyleValueSnapshot struct {
	resolved         resolvedStyle
	hasResolved      bool
	hasEffOverride   bool
	effScale         float32
	effRotation      float32
	lastRawTextColor Color
	hasRawTextColor  bool
	lastStateFlags   nodeFlags
}

func snapshotDynStyleValues(d *dynamicStyleCold) dynStyleValueSnapshot {
	return dynStyleValueSnapshot{
		resolved:         d.resolved,
		hasResolved:      d.hasResolved,
		hasEffOverride:   d.hasEffOverride,
		effScale:         d.effScale,
		effRotation:      d.effRotation,
		lastRawTextColor: d.lastRawTextColor,
		hasRawTextColor:  d.hasRawTextColor,
		lastStateFlags:   d.lastStateFlags,
	}
}

func applyDynStyleValues(d *dynamicStyleCold, s dynStyleValueSnapshot) {
	d.resolved = s.resolved
	d.hasResolved = s.hasResolved
	d.hasEffOverride = s.hasEffOverride
	d.effScale = s.effScale
	d.effRotation = s.effRotation
	d.lastRawTextColor = s.lastRawTextColor
	d.hasRawTextColor = s.hasRawTextColor
	d.lastStateFlags = s.lastStateFlags
}

const styleRollbackHotFlags = flagOwnHidden | flagStyleHidden | flagDisabled | flagPrivate | flagClips | flagScrollable | flagOpaque

type scrollRuntimeSnapshot struct {
	hadScrollCold  bool
	offset         Point
	min            Point
	max            Point
	viewport       Size
	contentSize    Size
	canScrollX     bool
	canScrollY     bool
	hasPrevMax     bool
	prevMaxY       float32
	wasScrollable  bool
	wasInDirtyPrev bool
}

type dynStyleTxEntry struct {
	node             *RenderNode
	hadDyn           bool
	prevSnap         dynStyleValueSnapshot
	prevOpacity      float32
	prevHotFlags     nodeFlags
	prevLayoutDir    LayoutDirection
	hasScrollSnap    bool
	scrollSnap       scrollRuntimeSnapshot
	hasTarget        bool
	targetResolved   resolvedStyle
	targetHasRawText bool
	targetRawText    Color
	targetOpacity    float32
	targetTheme      *Theme
	targetDir        LayoutDirection
	retiredToStatic  bool
}

type animTxEntry struct {
	id          NodeID
	node        *RenderNode
	hasNextAnim bool
	nextAnim    nodeAnimCold
	moving      bool
	delayAt     time.Time
	cooldownEnd time.Time
	clearAnim   bool
}

type paintAnimTxEntry struct {
	moving  bool
	delayAt time.Time
}

type styleFrameTx struct {
	active           bool
	dynEntries       []dynStyleTxEntry
	dynIndex         map[NodeID]int
	animEntries      []animTxEntry
	animIndex        map[NodeID]int
	paintAnimPool    map[NodeID]paintAnimTxEntry
	presentedNodes   []NodeID
	presentedSeen    map[NodeID]struct{}
	themeShells      []*RenderNode
	overlayTextHosts []*RenderNode
}

func (p *framePipeline) beforePublishStep(step int) {
	if p != nil && p.beforePublishStepHook != nil {
		p.beforePublishStepHook(step)
	}
}

func (p *framePipeline) beginStyleAnimTx() {
	if p == nil {
		return
	}
	tx := &p.styleTx
	if tx.active {
		return
	}
	tx.active = true
	if p.tree != nil {
		p.tree.styleTx = tx
	}
}

func (p *framePipeline) clearStyleAnimTx() {
	if p == nil {
		return
	}
	tx := &p.styleTx
	tx.active = false
	clear(tx.dynEntries)
	tx.dynEntries = tx.dynEntries[:0]
	clear(tx.dynIndex)
	clear(tx.animEntries)
	tx.animEntries = tx.animEntries[:0]
	clear(tx.animIndex)
	clear(tx.paintAnimPool)
	tx.presentedNodes = tx.presentedNodes[:0]
	clear(tx.presentedSeen)
	clear(tx.themeShells)
	tx.themeShells = tx.themeShells[:0]
	clear(tx.overlayTextHosts)
	tx.overlayTextHosts = tx.overlayTextHosts[:0]
	if p.tree != nil {
		p.tree.styleTx = nil
	}
}

func (p *framePipeline) restoreRolledBackDynEntry(e *dynStyleTxEntry) bool {
	n := e.node
	if n == nil || n.flags&flagDead != 0 {
		return false
	}
	if e.hadDyn {
		if n.cold != nil && n.cold.dynStyle != nil {
			dyn := n.cold.dynStyle
			applyDynStyleValues(dyn, e.prevSnap)
			if dyn.paintSub != nil {
				dyn.paintSub.state = computedDirty
			}
		}
	} else if n.cold != nil && n.cold.dynStyle != nil {
		if liveSub := n.cold.dynStyle.paintSub; liveSub != nil {
			liveSub.clearDeps()
		}
		n.cold.dynStyle = nil
	}
	n.opacity = e.prevOpacity
	n.flags = (n.flags &^ styleRollbackHotFlags) | (e.prevHotFlags & styleRollbackHotFlags)
	updateFlag(&n.flags, flagHidden, n.flags&(flagStyleHidden|flagCollapsed) != 0)
	n.setEffectiveLayoutDir(e.prevLayoutDir)
	if e.hasScrollSnap {
		p.restoreRolledBackScrollRuntime(n, e.scrollSnap)
		return true
	}
	rs, _ := n.effectiveResolvedStyle()
	p.syncNodeScrollableStyle(n, rs)
	return false
}

func (p *framePipeline) restoreRolledBackScrollRuntime(n *RenderNode, snap scrollRuntimeSnapshot) {
	updateFlag(&n.flags, flagScrollable, snap.wasScrollable)
	if !snap.hadScrollCold {
		if sc := n.scrollCold(); sc != nil {
			sc.clearRuntimeState()
			p.removeDirtyScrollPrev(n, sc)
		}
		return
	}
	sc := n.ensureScrollCold()
	sc.offset = snap.offset
	sc.min = snap.min
	sc.max = snap.max
	sc.viewport = snap.viewport
	sc.contentSize = snap.contentSize
	sc.canScrollX = snap.canScrollX
	sc.canScrollY = snap.canScrollY
	sc.hasPrevMax = snap.hasPrevMax
	sc.prevMaxY = snap.prevMaxY
	sc.invalidateContentCache()
	if !snap.wasInDirtyPrev {
		p.removeDirtyScrollPrev(n, sc)
	}
}

func (p *framePipeline) removeDirtyScrollPrev(n *RenderNode, sc *scrollCold) {
	if !sc.inDirtyPrev {
		return
	}
	sc.inDirtyPrev = false
	for i := len(p.dirtyScrollPrev) - 1; i >= 0; i-- {
		if p.dirtyScrollPrev[i] == n.id {
			p.dirtyScrollPrev = slices.Delete(p.dirtyScrollPrev, i, i+1)
			break
		}
	}
}

func (p *framePipeline) rollbackStyleAnimTx(snapRestored []NodeID) []NodeID {
	if p == nil || !p.styleTx.active {
		return snapRestored
	}
	tx := &p.styleTx
	tx.active = false
	for i := range tx.dynEntries {
		if p.restoreRolledBackDynEntry(&tx.dynEntries[i]) {
			snapRestored = append(snapRestored, tx.dynEntries[i].node.id)
		}
	}
	if p.tree != nil {
		for i := range tx.dynEntries {
			e := &tx.dynEntries[i]
			if n := e.node; n != nil && n.flags&flagDead == 0 {
				dirty := dirtyStyle
				if e.hasScrollSnap {
					dirty |= dirtyLayout | dirtySummary | dirtyPaint | dirtySemantics
				}
				p.tree.markDirty(n, dirty)
			}
		}
		for _, id := range tx.presentedNodes {
			if n := p.tree.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
				p.tree.markDirty(n, dirtyStyle)
			}
		}
		for _, n := range tx.themeShells {
			if n != nil && n.flags&flagDead == 0 {
				n.addInhDirtyMask(inhTheme)
				p.tree.markDirty(n, dirtyStyle)
			}
		}
		for _, n := range tx.overlayTextHosts {
			if n != nil && n.flags&flagDead == 0 {
				p.tree.markDirty(n, dirtyStyle)
			}
		}
		// Always arm durable pendingSync on rollback so the next successful non-skipPaint
		// frame runs B.4 syncTreePresentedState to sweep stale theme shells and flags.
		p.tree.presented.pendingSync = true
	}
	p.clearStyleAnimTx()
	return snapRestored
}

func (tx *styleFrameTx) ensureDynEntry(n *RenderNode) *dynStyleTxEntry {
	if tx == nil || !tx.active || n == nil {
		return nil
	}
	if idx, ok := tx.dynIndex[n.id]; ok {
		return &tx.dynEntries[idx]
	}
	if tx.dynIndex == nil {
		tx.dynIndex = make(map[NodeID]int, 8)
	}
	e := dynStyleTxEntry{
		node:          n,
		prevOpacity:   n.opacity,
		prevHotFlags:  n.flags & styleRollbackHotFlags,
		prevLayoutDir: n.effectiveLayoutDir(),
	}
	if n.cold != nil && n.cold.dynStyle != nil {
		e.hadDyn = true
		e.prevSnap = snapshotDynStyleValues(n.cold.dynStyle)
	}
	idx := len(tx.dynEntries)
	tx.dynEntries = append(tx.dynEntries, e)
	tx.dynIndex[n.id] = idx
	return &tx.dynEntries[idx]
}

func (tx *styleFrameTx) hasAnimEntry(id NodeID) bool {
	if tx == nil || !tx.active {
		return false
	}
	_, ok := tx.animIndex[id]
	return ok
}

func (tx *styleFrameTx) recordScrollRuntimeBaseline(n *RenderNode, sc *scrollCold, wasScrollable bool) {
	e := tx.ensureDynEntry(n)
	if e == nil || e.hasScrollSnap {
		return
	}
	e.hasScrollSnap = true
	snap := scrollRuntimeSnapshot{
		wasScrollable: wasScrollable,
	}
	if sc != nil {
		snap.hadScrollCold = true
		snap.offset = sc.offset
		snap.min = sc.min
		snap.max = sc.max
		snap.viewport = sc.viewport
		snap.contentSize = sc.contentSize
		snap.canScrollX = sc.canScrollX
		snap.canScrollY = sc.canScrollY
		snap.hasPrevMax = sc.hasPrevMax
		snap.prevMaxY = sc.prevMaxY
		snap.wasInDirtyPrev = sc.inDirtyPrev
	}
	e.scrollSnap = snap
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
	prevHadScaleLayer bool,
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
		prevHadScaleLayer = n.cold != nil && n.cold.anim != nil && !n.cold.anim.scaleCooldownEnd.IsZero()
		prevFlags = (n.flags &^ styleRollbackHotFlags) | entry.prevHotFlags
		updateFlag(&prevFlags, flagHidden, prevFlags&(flagStyleHidden|flagCollapsed) != 0)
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
	prevHadScaleLayer = n.cold != nil && n.cold.anim != nil && !n.cold.anim.scaleCooldownEnd.IsZero()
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

func (tx *styleFrameTx) recordPaintAnim(id NodeID, moving bool, delayAt time.Time) bool {
	if tx == nil || !tx.active || id == 0 {
		return false
	}
	if tx.paintAnimPool == nil {
		tx.paintAnimPool = make(map[NodeID]paintAnimTxEntry, 8)
	}
	tx.paintAnimPool[id] = paintAnimTxEntry{moving: moving, delayAt: delayAt}
	return true
}

func (t *treeStore) hasPresentedPrev(id NodeID) bool {
	if t == nil || len(t.presented.prevMap) == 0 {
		return false
	}
	_, ok := t.presented.prevMap[id]
	return ok
}

func (tx *styleFrameTx) recordPresentedCandidate(n *RenderNode) {
	if tx == nil || !tx.active || n == nil || n.flags&flagDead != 0 || n.isOverlayHost() {
		return
	}
	if tx.presentedSeen == nil {
		tx.presentedSeen = make(map[NodeID]struct{}, 16)
	}
	if _, ok := tx.presentedSeen[n.id]; ok {
		return
	}
	tx.presentedSeen[n.id] = struct{}{}
	tx.presentedNodes = append(tx.presentedNodes, n.id)
}

func (tx *styleFrameTx) recordThemeShellCandidate(n *RenderNode) {
	if tx == nil || !tx.active || n == nil {
		return
	}
	if !slices.Contains(tx.themeShells, n) {
		tx.themeShells = append(tx.themeShells, n)
	}
}

func (tx *styleFrameTx) recordOverlayTextHost(ovNode *RenderNode) {
	if tx == nil || !tx.active || ovNode == nil {
		return
	}
	if !slices.Contains(tx.overlayTextHosts, ovNode) {
		tx.overlayTextHosts = append(tx.overlayTextHosts, ovNode)
	}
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
	return n != nil && n.cold != nil && n.cold.anim != nil && n.cold.anim.channels[animChText].active
}

func nodeEffectiveTextTransitionActive(t *treeStore, n *RenderNode) bool {
	if n != nil && t != nil && t.styleTx != nil && t.styleTx.active {
		if idx, ok := t.styleTx.animIndex[n.id]; ok {
			e := &t.styleTx.animEntries[idx]
			return !e.clearAnim && e.hasNextAnim && e.nextAnim.channels[animChText].active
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

// paintScaleCooldownEnd returns the active scale-layer cooldown deadline for n.
func (p *framePipeline) paintScaleCooldownEnd(n *RenderNode) time.Time {
	if n == nil {
		return time.Time{}
	}
	if p != nil && p.styleTx.active {
		if idx, ok := p.styleTx.animIndex[n.id]; ok {
			e := &p.styleTx.animEntries[idx]
			if e.clearAnim || !e.hasNextAnim {
				return time.Time{}
			}
			return e.nextAnim.scaleCooldownEnd
		}
	}
	if n.cold != nil && n.cold.anim != nil {
		return n.cold.anim.scaleCooldownEnd
	}
	return time.Time{}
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

	if ch.active && (!verMatch || !allowed) {
		snappedFrom := ch.to
		*ch = animChannel{}
		if !allowed || dur <= 0 || snappedFrom == toVec {
			return vec4{}, animSettled, time.Time{}
		}
		ch.startTo(snappedFrom, toVec, vec4{}, dims, now, dur, delay, ease)
	} else if ch.active && ch.to != toVec {
		if dur <= 0 || !allowed {
			*ch = animChannel{}
		} else {
			curVal, curVel, _ := ch.sample(now)
			ch.startTo(curVal, toVec, curVel, dims, now, dur, delay, ease)
		}
	} else if !ch.active && hasOld && dur > 0 && allowed {
		fromVec := channelTargetVec(oldTargets, k)
		if fromVec != toVec {
			ch.startTo(fromVec, toVec, vec4{}, dims, now, dur, delay, ease)
		}
	}
	if !ch.active {
		return vec4{}, animSettled, time.Time{}
	}
	val, _, ph := ch.sample(now)
	if ph == animSettled {
		*ch = animChannel{}
		return vec4{}, animSettled, time.Time{}
	}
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
			if k == animChScale {
				nextAnim.scaleCooldownEnd = now.Add(scaleLayerCooldown)
			}
		} else {
			earliestDelay = minNonZeroTime(earliestDelay, startAt)
		}
		if applySampledChannelValue(n, dyn, k, val, &textTransColor, &hasTextTrans) {
			effChanged = true
		}
	}

	nextAnim.styleAllMotionVer = epoch.allMotionVersion
	nextAnim.styleMovementVer = epoch.movementVersion
	if !nextAnim.channels[animChScale].active && !nextAnim.channels[animChRotation].active {
		dyn.hasEffOverride = false
	}

	cooldownActive := nextAnim.scaleCooldownEnd.After(now)
	if !cooldownActive {
		nextAnim.scaleCooldownEnd = time.Time{}
	}
	if !anyActive && !cooldownActive {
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
			cooldownEnd: nextAnim.scaleCooldownEnd,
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

// --- PONR Step B.4: Finalize Presented Style & Two-Pass Collapsed Target Restore ---

func (p *framePipeline) promoteSkipPaintDynEntryToPrevMap(e *dynStyleTxEntry) {
	n := e.node
	if n == nil || n.flags&flagDead != 0 {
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
					!rec.transitionAt.Equal(e.delayAt) ||
					!rec.scaleCooldownAt.Equal(e.cooldownEnd)
			}
			if animChanged {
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
		return
	}
	for id, pe := range p.styleTx.paintAnimPool {
		if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
			t.anim.setPaintMoving(id, pe.moving)
			t.anim.setDelayWake(id, delaySlotPaint, pe.delayAt)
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
				t.anim.setDelayWake(id, delaySlotScaleCooldown, time.Time{})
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
			t.anim.setDelayWake(id, delaySlotScaleCooldown, e.cooldownEnd)
		}
	}
	if t.canRecordAnimState() {
		for id, pe := range tx.paintAnimPool {
			if n := t.arena.resolve(id); n != nil && n.flags&flagDead == 0 {
				t.anim.setPaintMoving(id, pe.moving)
				t.anim.setDelayWake(id, delaySlotPaint, pe.delayAt)
			}
		}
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
		p.tree.anim.setDelayWake(id, delaySlotScaleCooldown, time.Time{})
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

// --- PONR Atomic Publish (Steps B.1 through B.6) & Symmetric Unwind ---

func (p *framePipeline) commitFramePublish(root *RenderNode, st *presentRestartState, commitIDAndSem bool) {
	sc := &p.publishScratch

	// B.1: Scene & Canvas commit.
	switch st.publishStage {
	case publishStagePaintStaged:
		p.render.swap()
		if !p.verifyOnly {
			p.scrollbar.lastPaintNow = p.now
			p.scrollbar.hasLastPaintNow = true
		}
		p.render.hasPresented = true
		p.counters.Paints++
		p.commitCanvasPaintTx()
	case publishStageEmptyClearStaged:
		p.commitEmptyRootPublish(st)
	default:
		if st.emptyRootStaged {
			p.commitEmptyRootPublish(st)
		} else if st.skipPaint {
			p.render.visualStale = true
		}
	}

	// B.2: ID index & Semantics atomic swap.
	if commitIDAndSem {
		p.tree.commitIDIndexRebuild(&sc.idScratch)
		p.commitSemanticsExport(&sc.stagedSem, &sc.semScratch)
	}

	// B.3: External bindings double-buffer swap (with writeExternal guard & post-PONR st.initDeps) + scroll tail.
	p.commitStagedFinalFrameState(root, st)

	// B.4: Finalize presented style state (strictly BEFORE B.5 overlay anim commit).
	p.finalizePresentedStyleTx(root, st.skipPaint, st.baseTheme)

	// B.5: Deferred overlay anim clock operations.
	p.commitOverlayTx()

	// B.6: Reset all frame transaction buffers.
	p.clearStyleAnimTx()
	p.resetOverlayPublishTx()
	sc.reset()
}

func (p *framePipeline) commitEmptyRootPublish(st *presentRestartState) {
	p.clearEmptyCanvasState()
	p.tree.clearOverlays()
	if p.tree.canRecordAnimState() {
		p.tree.anim.reset()
	}
	clear(p.tree.nodeErrors)
	p.tree.nodeErrors = p.tree.nodeErrors[:0]
	if st.skipPaint {
		p.render.visualStale = true
		p.lastWidth, p.lastHeight, p.lastScale = st.width, st.height, st.scale
		p.tree.sem.dirty = true
		return
	}
	p.publishEmptyFrameClear(st.baseTheme, st.width, st.height, st.scale)
}

func (p *framePipeline) unwindPresentFailure(st *presentRestartState) {
	if p == nil {
		return
	}
	if p.canvasPaintTxActive {
		p.rollbackCanvasPaintTx()
	}
	if st != nil && (st.hadPhase1 || st.phase1RefsPending || st.phase1TextPending || st.phase1ScrollPending ||
		st.needLiveRefCommit || st.needLiveTextCommit || st.needLiveScrollCtrlCommit) {
		p.pendingBindingsSync = true
	}
	p.publishScratch.reset()
	var snapBuf [4]NodeID
	snapRestored := p.rollbackStyleAnimTx(snapBuf[:0])
	p.rollbackScrollFrameMutations(st, snapRestored)
	p.rollbackOverlayPublishTx()
	if p.tree != nil {
		p.tree.pruneDeadRefs()
		p.tree.pruneDeadTextFieldHosts()
		p.tree.pruneDeadScrollControllers()
		p.tree.pruneOrphanObservers()
		p.tree.sem.dirty = true
		p.tree.ids.dirty = true
	}
	p.render.visualStale = true
	p.unbindDeadOverflowStatesOnUnwind()
	p.flushPostFrameReconcileDirty()
	if !p.verifyOnly && p.tree != nil && p.tree.isLiveAnimTree() {
		p.tree.reconcileAnimatingState(p.tree.rootNode())
		if p.win != nil {
			p.win.syncDelayWakeTimer()
		}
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
		default:
		}
		for _, ch := range n.children {
			walk(ch, curTheme, curText)
		}
	}
	walk(root, th, textC)
}
