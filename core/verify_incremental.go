package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/linuxsong/ambi/internal/scene"
)

type oraclePrevValues struct {
	bounds  Rect
	flags   nodeFlags
	opacity float32
}

type oracleBoundaryState struct {
	failed      bool
	err         error
	hasResetKey bool
	resetKey    any
}

type preFrameOracleState struct {
	liveComponents  map[string]Component
	livePropsSlots  map[string]any
	liveByGlobalKey map[GlobalKey]Component
	propsByGlobal   map[GlobalKey]any
	boundaryStates  map[string]oracleBoundaryState
	prevNodeValues  map[string]oraclePrevValues
	theme           *Theme
	layoutDir       LayoutDirection
	width           float32
	height          float32
	scale           float32
}

type verifyBuildTape struct {
	verifyReadOnly bool
	newComponents  map[string]Component
	newPropsSlots  map[string]any
	newByGlobalKey map[GlobalKey]Component
	newPropsGlobal map[GlobalKey]any
	pre            *preFrameOracleState
}

func newVerifyBuildTape() *verifyBuildTape {
	return &verifyBuildTape{
		newComponents:  make(map[string]Component),
		newPropsSlots:  make(map[string]any),
		newByGlobalKey: make(map[GlobalKey]Component),
		newPropsGlobal: make(map[GlobalKey]any),
	}
}

func (t *verifyBuildTape) recordNewComponent(gk GlobalKey, path string, comp Component, propsSlot any) {
	if t == nil || comp == nil {
		return
	}
	t.newComponents[path] = comp
	if propsSlot != nil {
		t.newPropsSlots[path] = propsSlot
	}
	if gk.Valid() {
		t.newByGlobalKey[gk] = comp
		if propsSlot != nil {
			t.newPropsGlobal[gk] = propsSlot
		}
	}
}

func (t *verifyBuildTape) lookupForVerify(gk GlobalKey, path string) Component {
	if t == nil {
		return nil
	}
	if gk.Valid() {
		if t.pre != nil {
			if c := t.pre.liveByGlobalKey[gk]; c != nil {
				return c
			}
		}
		if c := t.newByGlobalKey[gk]; c != nil {
			return c
		}
	}
	if t.pre != nil {
		if c := t.pre.liveComponents[path]; c != nil {
			return c
		}
	}
	return t.newComponents[path]
}

func (t *verifyBuildTape) lookupPropsSlot(gk GlobalKey, path string) any {
	if t == nil {
		return nil
	}
	if gk.Valid() {
		if t.pre != nil {
			if ps := t.pre.propsByGlobal[gk]; ps != nil {
				return ps
			}
		}
		if ps := t.newPropsGlobal[gk]; ps != nil {
			return ps
		}
	}
	if t.pre != nil {
		if ps := t.pre.livePropsSlots[path]; ps != nil {
			return ps
		}
	}
	return t.newPropsSlots[path]
}

func structuralPathForNode(n *RenderNode) string {
	if n == nil {
		return ""
	}
	var chain []*RenderNode
	for cur := n; cur != nil; cur = cur.parentPtr {
		chain = append(chain, cur)
	}
	path := ""
	for _, cur := range slices.Backward(chain) {
		slotIdx := int32(0)
		if cur.cold != nil && cur.cold.slotIndex >= 0 {
			slotIdx = cur.cold.slotIndex
		} else if cur.parentPtr != nil {
			for j, sib := range cur.parentPtr.children {
				if sib == cur {
					slotIdx = int32(j)
					break
				}
			}
		}
		path = buildStructuralPath(path, slotIdx, cur.flowPath(), cur.explicitKey(), cur.kind)
	}
	return path
}

func (p *framePipeline) capturePreFrameOracle() *preFrameOracleState {
	snap := &preFrameOracleState{
		liveComponents:  make(map[string]Component),
		livePropsSlots:  make(map[string]any),
		liveByGlobalKey: make(map[GlobalKey]Component),
		propsByGlobal:   make(map[GlobalKey]any),
		boundaryStates:  make(map[string]oracleBoundaryState),
		prevNodeValues:  make(map[string]oraclePrevValues),
		theme:           p.effectiveTheme(),
		layoutDir:       p.effectiveLayoutDir(),
		width:           p.render.width,
		height:          p.render.height,
		scale:           p.render.scale,
	}
	if root := p.tree.rootNode(); root != nil {
		captureSubtreeOracle(root, "", 0, snap)
	}
	return snap
}

func captureSubtreeOracle(n *RenderNode, parentPath string, childIdx int, snap *preFrameOracleState) {
	if n == nil || n.flags&flagDead != 0 {
		return
	}
	slotIdx := n.logicalSlotIndex(childIdx)
	path := buildStructuralPath(parentPath, slotIdx, n.flowPath(), n.explicitKey(), n.kind)
	snap.prevNodeValues[path] = oraclePrevValues{
		bounds:  n.prevBounds,
		flags:   n.prevFlags,
		opacity: n.prevOpacity,
	}
	if n.cold != nil && n.cold.boundary != nil {
		b := n.cold.boundary
		snap.boundaryStates[path] = oracleBoundaryState{
			failed:      b.failed,
			err:         b.err,
			hasResetKey: b.hasResetKey,
			resetKey:    b.resetKey,
		}
	}
	if n.cold != nil && n.cold.comp != nil && n.cold.comp.comp != nil {
		snap.liveComponents[path] = n.cold.comp.comp
		if n.cold.comp.propsSlot != nil {
			snap.livePropsSlots[path] = n.cold.comp.propsSlot
		}
		if gk := n.cold.globalKey; gk.Valid() {
			snap.liveByGlobalKey[gk] = n.cold.comp.comp
			if n.cold.comp.propsSlot != nil {
				snap.propsByGlobal[gk] = n.cold.comp.propsSlot
			}
		}
	}
	for i, ch := range n.children {
		captureSubtreeOracle(ch, path, i, snap)
	}
}

func (p *framePipeline) verifyFrameAgainstOracle(pre *preFrameOracleState) error {
	refTree := newTreeStore(p.app, p.tree.fonts, p.render.scale, p.tree.allowDuplicateIDs)
	refPipe := &framePipeline{
		app:        p.app,
		win:        p.win,
		tree:       refTree,
		render:     newRenderBridge(p.render.width, p.render.height, p.render.scale),
		now:        p.now,
		verifyMode: true,
		verifyCtx:  &verifyReadContext{app: p.app, now: p.now, propsOverrides: make(map[any]any)},
		rootEl:     p.rootEl,
		tape:       &verifyBuildTape{verifyReadOnly: true, pre: pre},
	}
	if p.tape != nil {
		refPipe.tape.newComponents = p.tape.newComponents
		refPipe.tape.newPropsSlots = p.tape.newPropsSlots
		refPipe.tape.newByGlobalKey = p.tape.newByGlobalKey
		refPipe.tape.newPropsGlobal = p.tape.newPropsGlobal
	}
	th := p.effectiveTheme()
	dir := p.effectiveLayoutDir()

	var refRoot *RenderNode
	var refErr error
	p.app.withPhase(phaseVerifyReadOnly, func() {
		defer func() {
			if r := recover(); r != nil {
				if isUncatchablePanic(r) {
					panic(r)
				}
				refErr = recoveredToError(r)
			}
		}()
		st := newPhase1State(refTree, refPipe.tape, nil)
		baseCx := &Cx{
			app:            p.app,
			verify:         refPipe.verifyCtx,
			theme:          th,
			layoutDir:      dir,
			window:         p.win,
			defaultEnvDeps: refTree.defaultEnvDeps,
			now:            p.now,
		}
		refRoot = st.runRoot(p.rootEl, baseCx, true)
		refPipe.runStylePhase(refRoot, th, dir, true)
		refPipe.runLayoutPhase(refRoot, p.render.width, p.render.height, p.render.scale, true)
		refPipe.runSummaryPhase(refRoot, Rect{Width: p.render.width, Height: p.render.height}, true)
		refPipe.runPaintPhase(refRoot, th)
	})
	if refErr != nil {
		return fmt.Errorf("core: incremental oracle reference rerun failed: %w", refErr)
	}
	mainRoot := p.tree.rootNode()
	if err := compareOracleTrees(mainRoot, refRoot, th); err != nil {
		return err
	}
	return compareScenes(p.render.presentedScene(), refPipe.render.presentedScene())
}

type oracleNodeEntry struct {
	node       *RenderNode
	parentPath string
	childPaths []string
}

func collectOracleNodes(n *RenderNode, parentPath string, childIdx int, out map[string]oracleNodeEntry) string {
	if n == nil || n.flags&flagDead != 0 {
		return ""
	}
	slotIdx := n.logicalSlotIndex(childIdx)
	path := buildStructuralPath(parentPath, slotIdx, n.flowPath(), n.explicitKey(), n.kind)
	entry := oracleNodeEntry{
		node:       n,
		parentPath: parentPath,
	}
	if len(n.children) > 0 {
		entry.childPaths = make([]string, 0, len(n.children))
	}
	for i, ch := range n.children {
		if cp := collectOracleNodes(ch, path, i, out); cp != "" {
			entry.childPaths = append(entry.childPaths, cp)
		}
	}
	out[path] = entry
	return path
}

func compareOracleTrees(mainRoot, refRoot *RenderNode, th *Theme) error {
	mainMap := make(map[string]oracleNodeEntry)
	refMap := make(map[string]oracleNodeEntry)
	collectOracleNodes(mainRoot, "", 0, mainMap)
	collectOracleNodes(refRoot, "", 0, refMap)

	if len(mainMap) != len(refMap) {
		return fmt.Errorf("core: oracle node count mismatch: main=%d ref=%d", len(mainMap), len(refMap))
	}
	for path, me := range mainMap {
		re, ok := refMap[path]
		if !ok {
			return fmt.Errorf("core: oracle missing node %q in reference tree", path)
		}
		if err := compareOracleNode(path, me, re, th); err != nil {
			return err
		}
	}
	return nil
}

func compareOracleNode(path string, me, re oracleNodeEntry, th *Theme) error {
	mn, rn := me.node, re.node
	if mn.kind != rn.kind {
		return fmt.Errorf("core: oracle %q kind mismatch: main=%d ref=%d", path, mn.kind, rn.kind)
	}
	const ignoreMask = flagMounted | flagDead
	if (mn.flags &^ ignoreMask) != (rn.flags &^ ignoreMask) {
		return fmt.Errorf("core: oracle %q flags mismatch: main=%#x ref=%#x", path, mn.flags&^ignoreMask, rn.flags&^ignoreMask)
	}
	if mn.opacity != rn.opacity {
		return fmt.Errorf("core: oracle %q opacity mismatch: main=%v ref=%v", path, mn.opacity, rn.opacity)
	}
	if mn.bounds != rn.bounds {
		return fmt.Errorf("core: oracle %q bounds mismatch: main=%+v ref=%+v", path, mn.bounds, rn.bounds)
	}
	if mn.clipRect != rn.clipRect {
		return fmt.Errorf("core: oracle %q clipRect mismatch: main=%+v ref=%+v", path, mn.clipRect, rn.clipRect)
	}
	if mn.inkBounds != rn.inkBounds {
		return fmt.Errorf("core: oracle %q inkBounds mismatch: main=%+v ref=%+v", path, mn.inkBounds, rn.inkBounds)
	}
	if mn.hitExtent != rn.hitExtent {
		return fmt.Errorf("core: oracle %q hitExtent mismatch: main=%+v ref=%+v", path, mn.hitExtent, rn.hitExtent)
	}
	if me.parentPath != re.parentPath {
		return fmt.Errorf("core: oracle %q parent mismatch: main=%q ref=%q", path, me.parentPath, re.parentPath)
	}
	if strings.Join(me.childPaths, ",") != strings.Join(re.childPaths, ",") {
		return fmt.Errorf("core: oracle %q children mismatch: main=%v ref=%v", path, me.childPaths, re.childPaths)
	}
	if mn.explicitID() != rn.explicitID() || mn.scopeID() != rn.scopeID() || mn.explicitKey() != rn.explicitKey() || mn.globalKey() != rn.globalKey() {
		return fmt.Errorf("core: oracle %q metadata mismatch", path)
	}
	if err := compareOracleStyle(path, mn, rn, th); err != nil {
		return err
	}
	if err := compareOracleText(path, mn, rn); err != nil {
		return err
	}
	return compareOracleBoundary(path, mn, rn)
}

func compareOracleStyle(path string, mn, rn *RenderNode, th *Theme) error {
	ms, _ := mn.effectiveResolvedStyle()
	rs, _ := rn.effectiveResolvedStyle()
	if ms == nil && rs == nil {
		return nil
	}
	if ms == nil || rs == nil {
		return fmt.Errorf("core: oracle %q style nil mismatch", path)
	}
	if ms.resolveBg(th) != rs.resolveBg(th) {
		return fmt.Errorf("core: oracle %q bg mismatch: main=%+v ref=%+v", path, ms.resolveBg(th), rs.resolveBg(th))
	}
	if ms.resolveBorderColor(th) != rs.resolveBorderColor(th) {
		return fmt.Errorf("core: oracle %q borderColor mismatch", path)
	}
	if ms.resolveTextColor(th) != rs.resolveTextColor(th) {
		return fmt.Errorf("core: oracle %q textColor mismatch", path)
	}
	if ms.borderW != rs.borderW || ms.radii != rs.radii || ms.padding != rs.padding || ms.margin != rs.margin {
		return fmt.Errorf("core: oracle %q box geometry style mismatch", path)
	}
	if ms.gapX != rs.gapX || ms.gapY != rs.gapY || ms.overflowX != rs.overflowX || ms.overflowY != rs.overflowY || ms.direction != rs.direction {
		return fmt.Errorf("core: oracle %q layout style mismatch", path)
	}
	if ms.resolveShadow(th) != rs.resolveShadow(th) {
		return fmt.Errorf("core: oracle %q shadow mismatch", path)
	}
	return nil
}

func compareOracleText(path string, mn, rn *RenderNode) error {
	var mt, rt *textCold
	if mn.cold != nil {
		mt = mn.cold.text
	}
	if rn.cold != nil {
		rt = rn.cold.text
	}
	if mt == nil && rt == nil {
		return nil
	}
	if mt == nil || rt == nil {
		return fmt.Errorf("core: oracle %q text presence mismatch", path)
	}
	if mt.content != rt.content || mt.redacted != rt.redacted || mt.fontSize != rt.fontSize ||
		mt.lineHeight != rt.lineHeight || mt.color != rt.color {
		return fmt.Errorf("core: oracle %q text mismatch: main=%q ref=%q", path, mt.content, rt.content)
	}
	var ml, rl int
	var mtr, rtr bool
	if mt.para != nil {
		ml, mtr = len(mt.para.Lines), mt.para.Truncated
	}
	if rt.para != nil {
		rl, rtr = len(rt.para.Lines), rt.para.Truncated
	}
	if ml != rl || mtr != rtr {
		return fmt.Errorf("core: oracle %q text layout mismatch: lines=%d/%d trunc=%v/%v", path, ml, rl, mtr, rtr)
	}
	return nil
}

func compareOracleBoundary(path string, mn, rn *RenderNode) error {
	var mb, rb *errorBoundaryCold
	if mn.cold != nil {
		mb = mn.cold.boundary
	}
	if rn.cold != nil {
		rb = rn.cold.boundary
	}
	if mb == nil && rb == nil {
		return nil
	}
	if mb == nil || rb == nil || mb.failed != rb.failed {
		return fmt.Errorf("core: oracle %q error boundary state mismatch", path)
	}
	return nil
}

func compareScenes(a, b *scene.Scene) error {
	if a == nil && b == nil {
		return nil
	}
	if a == nil || b == nil {
		return errors.New("core: oracle scene nil mismatch")
	}
	if a.Width != b.Width || a.Height != b.Height || a.Clear != b.Clear {
		return fmt.Errorf("core: oracle scene header mismatch: (%dx%d %+v) vs (%dx%d %+v)",
			a.Width, a.Height, a.Clear, b.Width, b.Height, b.Clear)
	}
	if len(a.Cmds) != len(b.Cmds) {
		return fmt.Errorf("core: oracle scene cmds length mismatch: %d vs %d", len(a.Cmds), len(b.Cmds))
	}
	for i := range a.Cmds {
		if a.Cmds[i] != b.Cmds[i] {
			return fmt.Errorf("core: oracle scene cmd[%d] mismatch: %+v vs %+v", i, a.Cmds[i], b.Cmds[i])
		}
	}
	if len(a.Quads) != len(b.Quads) {
		return fmt.Errorf("core: oracle scene quads length mismatch: %d vs %d", len(a.Quads), len(b.Quads))
	}
	for i := range a.Quads {
		if a.Quads[i] != b.Quads[i] {
			return fmt.Errorf("core: oracle scene quad[%d] mismatch: %+v vs %+v", i, a.Quads[i], b.Quads[i])
		}
	}
	if len(a.Glyphs) != len(b.Glyphs) {
		return fmt.Errorf("core: oracle scene glyphs length mismatch: %d vs %d", len(a.Glyphs), len(b.Glyphs))
	}
	for i := range a.Glyphs {
		if a.Glyphs[i] != b.Glyphs[i] {
			return fmt.Errorf("core: oracle scene glyph[%d] mismatch: %+v vs %+v", i, a.Glyphs[i], b.Glyphs[i])
		}
	}
	if len(a.Shadows) != len(b.Shadows) {
		return fmt.Errorf("core: oracle scene shadows length mismatch: %d vs %d", len(a.Shadows), len(b.Shadows))
	}
	for i := range a.Shadows {
		if a.Shadows[i] != b.Shadows[i] {
			return fmt.Errorf("core: oracle scene shadow[%d] mismatch", i)
		}
	}
	if len(a.Clips) != len(b.Clips) {
		return fmt.Errorf("core: oracle scene clips length mismatch: %d vs %d", len(a.Clips), len(b.Clips))
	}
	for i := range a.Clips {
		if a.Clips[i] != b.Clips[i] {
			return fmt.Errorf("core: oracle scene clip[%d] mismatch", i)
		}
	}
	if len(a.Layers) != len(b.Layers) {
		return fmt.Errorf("core: oracle scene layers length mismatch: %d vs %d", len(a.Layers), len(b.Layers))
	}
	for i := range a.Layers {
		if a.Layers[i] != b.Layers[i] {
			return fmt.Errorf("core: oracle scene layer[%d] mismatch: %+v vs %+v", i, a.Layers[i], b.Layers[i])
		}
	}
	return nil
}
