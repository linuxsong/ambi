package core

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"maps"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/linuxsong/ambi/internal/layout"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

const oraclePreservedFlags = flagHasHover | flagHasFocus | flagHasActive

type oracleMismatchError struct {
	msg string
}

func (e oracleMismatchError) Error() string {
	return "core: incremental verification mismatch: " + e.msg
}

func mismatchf(format string, args ...any) error {
	return oracleMismatchError{msg: fmt.Sprintf(format, args...)}
}

type oracleCompEntry struct {
	compType  reflect.Type
	propsType reflect.Type
	slot      *componentSlot
	initPanic any
}

type oracleCompQueue struct {
	items []oracleCompEntry
	pos   int
}

type verifyBuildTape struct {
	byPath             map[string]*oracleCompQueue
	byGlobalKey        map[GlobalKey]*oracleCompQueue
	forcedResetsByPath map[string]int
	forcedResetsByGK   map[GlobalKey]int
	canvasByPath       map[string]*oracleCanvasQueue
	canvasDidPaint     bool
	replayOnly         bool
}

type frameOracleRun struct {
	tape                   *verifyBuildTape
	vrc                    *verifyReadContext
	canvasRecordingEnabled bool
	committedCanvas        map[string]*canvasSceneRecording
	committedUsed          map[string]struct{}
	mainCanvasImages       *canvasImageTracker
}

func (o *frameOracleRun) deliveredImageVer(img *ImageData) (uint64, bool) {
	if o == nil || o.mainCanvasImages == nil || img == nil {
		return 0, false
	}
	entry, ok := o.mainCanvasImages.committed[img]
	if !ok {
		return 0, false
	}
	return entry.deliveredVer, true
}

func newVerifyBuildTape() *verifyBuildTape {
	return &verifyBuildTape{}
}

func (t *verifyBuildTape) recordComponent(gk GlobalKey, path string, entry oracleCompEntry) {
	if t == nil || t.replayOnly {
		return
	}
	if gk.Valid() {
		if t.byGlobalKey == nil {
			t.byGlobalKey = make(map[GlobalKey]*oracleCompQueue)
		}
		q := t.byGlobalKey[gk]
		if q == nil {
			q = &oracleCompQueue{}
			t.byGlobalKey[gk] = q
		}
		q.items = append(q.items, entry)
		return
	}
	if t.byPath == nil {
		t.byPath = make(map[string]*oracleCompQueue)
	}
	q := t.byPath[path]
	if q == nil {
		q = &oracleCompQueue{}
		t.byPath[path] = q
	}
	q.items = append(q.items, entry)
}

func consumeOracleCompEntry(t *verifyBuildTape, gk GlobalKey, path string, compType, propsType reflect.Type) (oracleCompEntry, bool) {
	if t == nil {
		return oracleCompEntry{}, false
	}
	var q *oracleCompQueue
	if gk.Valid() {
		q = t.byGlobalKey[gk]
	} else {
		q = t.byPath[path]
	}
	if q == nil || q.pos >= len(q.items) {
		return oracleCompEntry{}, false
	}
	entry := q.items[q.pos]
	q.pos++
	if entry.compType != compType || entry.propsType != propsType {
		return oracleCompEntry{}, false
	}
	return entry, true
}

func (t *verifyBuildTape) recordForcedReset(gk GlobalKey, path string) {
	if t == nil || t.replayOnly {
		return
	}
	if gk.Valid() {
		if t.forcedResetsByGK == nil {
			t.forcedResetsByGK = make(map[GlobalKey]int)
		}
		t.forcedResetsByGK[gk]++
		return
	}
	if t.forcedResetsByPath == nil {
		t.forcedResetsByPath = make(map[string]int)
	}
	t.forcedResetsByPath[path]++
}

func (t *verifyBuildTape) consumeForcedReset(gk GlobalKey, path string) bool {
	if t == nil {
		return false
	}
	if gk.Valid() {
		if t.forcedResetsByGK[gk] <= 0 {
			return false
		}
		t.forcedResetsByGK[gk]--
		return true
	}
	if t.forcedResetsByPath[path] <= 0 {
		return false
	}
	t.forcedResetsByPath[path]--
	return true
}

func (t *verifyBuildTape) recordCanvas(path string, rec *canvasSceneRecording) {
	if t == nil || t.replayOnly || rec == nil {
		return
	}
	if t.canvasByPath == nil {
		t.canvasByPath = make(map[string]*oracleCanvasQueue)
	}
	q := t.canvasByPath[path]
	if q == nil {
		q = &oracleCanvasQueue{}
		t.canvasByPath[path] = q
	}
	q.items = append(q.items, rec)
}

func (t *verifyBuildTape) consumeCanvas(path string) (*canvasSceneRecording, bool) {
	if t == nil || t.canvasByPath == nil {
		return nil, false
	}
	q := t.canvasByPath[path]
	if q == nil || q.pos >= len(q.items) {
		return nil, false
	}
	rec := q.items[q.pos]
	q.pos++
	return rec, true
}

func (t *verifyBuildTape) cloneForReplay() *verifyBuildTape {
	if t == nil {
		return nil
	}
	cp := &verifyBuildTape{
		replayOnly:         true,
		canvasDidPaint:     t.canvasDidPaint,
		forcedResetsByPath: maps.Clone(t.forcedResetsByPath),
		forcedResetsByGK:   maps.Clone(t.forcedResetsByGK),
	}
	if len(t.byPath) > 0 {
		cp.byPath = make(map[string]*oracleCompQueue, len(t.byPath))
		for k, q := range t.byPath {
			cp.byPath[k] = &oracleCompQueue{items: slices.Clone(q.items)}
		}
	}
	if len(t.byGlobalKey) > 0 {
		cp.byGlobalKey = make(map[GlobalKey]*oracleCompQueue, len(t.byGlobalKey))
		for k, q := range t.byGlobalKey {
			cp.byGlobalKey[k] = &oracleCompQueue{items: slices.Clone(q.items)}
		}
	}
	if len(t.canvasByPath) > 0 {
		cp.canvasByPath = make(map[string]*oracleCanvasQueue, len(t.canvasByPath))
		for k, q := range t.canvasByPath {
			cp.canvasByPath[k] = &oracleCanvasQueue{items: slices.Clone(q.items)}
		}
	}
	return cp
}

func (t *verifyBuildTape) unconsumedSummary() string {
	if t == nil {
		return ""
	}
	for path, q := range t.byPath {
		if q.pos < len(q.items) {
			return fmt.Sprintf("unconsumed recorded component(s) at path %q (%d remaining)", path, len(q.items)-q.pos)
		}
	}
	for gk, q := range t.byGlobalKey {
		if q.pos < len(q.items) {
			return fmt.Sprintf("unconsumed recorded component(s) for globalKey %v (%d remaining)", gk, len(q.items)-q.pos)
		}
	}
	for path, rem := range t.forcedResetsByPath {
		if rem > 0 {
			return fmt.Sprintf("unconsumed forced reset(s) at path %q (%d remaining)", path, rem)
		}
	}
	for gk, rem := range t.forcedResetsByGK {
		if rem > 0 {
			return fmt.Sprintf("unconsumed forced reset(s) for globalKey %v (%d remaining)", gk, rem)
		}
	}
	for path, q := range t.canvasByPath {
		if q.pos < len(q.items) {
			return fmt.Sprintf("unconsumed recorded canvas execution(s) at path %q (%d remaining)", path, len(q.items)-q.pos)
		}
	}
	return ""
}

// oraclePropsEqual matches props equality across applyPropsOverride and
// propsSlot.depPeekVersionReadOnly so ReadTracker sees zero false drift.
func oraclePropsEqual(cmp cmpKind, a, b any) bool {
	if cmp != cmpInterface && equalAnyWithKind(cmp, a, b) {
		return true
	}
	return oracleValuesEqual(a, b)
}

type visitPair struct {
	pa  uintptr
	pb  uintptr
	n   int
	typ reflect.Type
}

// oracleValuesEqual performs read-only cycle-safe structural equality without
// calling Interface() on unexported fields. Component identity is checked via
// componentSlot.origin instead of this helper.
func oracleValuesEqual(a, b any) bool {
	if valuesEqual(a, b) {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if reflect.TypeOf(a) != reflect.TypeOf(b) {
		return false
	}
	return oracleReflectEqual(reflect.ValueOf(a), reflect.ValueOf(b), nil)
}

func markVisitPair(visited *map[visitPair]struct{}, key visitPair) bool {
	if *visited == nil {
		*visited = make(map[visitPair]struct{})
	} else if _, seen := (*visited)[key]; seen {
		return false
	}
	(*visited)[key] = struct{}{}
	return true
}

func oracleReflectEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	if !a.IsValid() || !b.IsValid() {
		return !a.IsValid() && !b.IsValid()
	}
	if a.Type() != b.Type() {
		return false
	}
	switch a.Kind() {
	case reflect.Bool:
		return a.Bool() == b.Bool()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return a.Int() == b.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return a.Uint() == b.Uint()
	case reflect.Float32, reflect.Float64:
		return float64Equal(a.Float(), b.Float())
	case reflect.Complex64, reflect.Complex128:
		return complex128Equal(a.Complex(), b.Complex())
	case reflect.String:
		return a.String() == b.String()
	case reflect.Chan, reflect.UnsafePointer:
		return a.Pointer() == b.Pointer()
	case reflect.Func:
		return a.IsNil() == b.IsNil()
	case reflect.Interface:
		return oracleInterfaceEqual(a, b, visited)
	case reflect.Pointer:
		return oraclePointerEqual(a, b, visited)
	case reflect.Slice:
		return oracleSliceEqual(a, b, visited)
	case reflect.Map:
		return oracleMapEqual(a, b, visited)
	case reflect.Array:
		return oracleArrayEqual(a, b, visited)
	case reflect.Struct:
		return oracleStructEqual(a, b, visited)
	default:
		return false
	}
}

func oracleInterfaceEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	aNil, bNil := a.IsNil(), b.IsNil()
	if aNil || bNil {
		return aNil && bNil
	}
	return oracleReflectEqual(a.Elem(), b.Elem(), visited)
}

func oraclePointerEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	if a.IsNil() || b.IsNil() {
		return a.IsNil() == b.IsNil()
	}
	if a.Pointer() == b.Pointer() {
		return true
	}
	if !markVisitPair(&visited, visitPair{pa: a.Pointer(), pb: b.Pointer(), typ: a.Type()}) {
		return true
	}
	return oracleReflectEqual(a.Elem(), b.Elem(), visited)
}

func oracleSliceEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
		return false
	}
	if a.Len() == 0 {
		return true
	}
	if !markVisitPair(&visited, visitPair{pa: a.Pointer(), pb: b.Pointer(), n: a.Len(), typ: a.Type()}) {
		return true
	}
	for i := range a.Len() {
		if !oracleReflectEqual(a.Index(i), b.Index(i), visited) {
			return false
		}
	}
	return true
}

type kvPair struct {
	k, v reflect.Value
}

func oracleMapEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
		return false
	}
	if a.Len() == 0 {
		return true
	}
	if !markVisitPair(&visited, visitPair{pa: a.Pointer(), pb: b.Pointer(), typ: a.Type()}) {
		return true
	}
	var unmatchedA []kvPair
	iter := a.MapRange()
	for iter.Next() {
		bv := b.MapIndex(iter.Key())
		if !bv.IsValid() {
			unmatchedA = append(unmatchedA, kvPair{k: iter.Key(), v: iter.Value()})
			continue
		}
		if !oracleReflectEqual(iter.Value(), bv, visited) {
			return false
		}
	}
	if len(unmatchedA) == 0 {
		return true
	}
	return matchUnmatchedMapEntries(a, b, unmatchedA, visited)
}

func matchUnmatchedMapEntries(a, b reflect.Value, unmatchedA []kvPair, visited map[visitPair]struct{}) bool {
	unmatchedB := make([]kvPair, 0, len(unmatchedA))
	iterB := b.MapRange()
	for iterB.Next() {
		// Skip keys already paired by the fast MapIndex path to avoid double matching.
		if !a.MapIndex(iterB.Key()).IsValid() {
			unmatchedB = append(unmatchedB, kvPair{k: iterB.Key(), v: iterB.Value()})
		}
	}
	if len(unmatchedA) != len(unmatchedB) {
		return false
	}
	usedB := make([]bool, len(unmatchedB))
	for _, ea := range unmatchedA {
		matched := false
		for j, eb := range unmatchedB {
			if usedB[j] {
				continue
			}
			// Clone visited per trial so failed pairings cannot poison subsequent candidates.
			trial := maps.Clone(visited)
			if oracleReflectEqual(ea.k, eb.k, trial) && oracleReflectEqual(ea.v, eb.v, trial) {
				visited = trial
				usedB[j] = true
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func oracleArrayEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	for i := range a.Len() {
		if !oracleReflectEqual(a.Index(i), b.Index(i), visited) {
			return false
		}
	}
	return true
}

func oracleStructEqual(a, b reflect.Value, visited map[visitPair]struct{}) bool {
	t := a.Type()
	for i := range t.NumField() {
		if t.Field(i).Name == "_" {
			continue
		}
		if !oracleReflectEqual(a.Field(i), b.Field(i), visited) {
			return false
		}
	}
	return true
}

func canonicalSegmentKey(kind nodeKind, slotIndex int32, flowPath uint64, key string, hasKey bool) string {
	var b strings.Builder
	b.WriteString(kindTagName(kind))
	if hasKey {
		b.WriteString("@k")
		if flowPath != 0 {
			b.WriteString(":f")
			b.WriteString(strconv.FormatUint(flowPath, 16))
		}
		b.WriteByte('=')
		writeEscapedSegment(&b, key)
		return b.String()
	}
	b.WriteByte('@')
	b.WriteString(strconv.Itoa(int(slotIndex)))
	if flowPath != 0 {
		b.WriteString(":f")
		b.WriteString(strconv.FormatUint(flowPath, 16))
	}
	return b.String()
}

func formatCanonicalSegment(kind nodeKind, slotIndex int32, flowPath uint64, key string, hasKey bool, occ int) string {
	var b strings.Builder
	b.WriteString(kindTagName(kind))
	if hasKey {
		b.WriteString("@k")
		if flowPath != 0 {
			b.WriteString(":f")
			b.WriteString(strconv.FormatUint(flowPath, 16))
		}
		if occ >= 1 {
			b.WriteString("#occ")
			b.WriteString(strconv.Itoa(occ))
		}
		b.WriteByte('=')
		writeEscapedSegment(&b, key)
		return b.String()
	}
	b.WriteByte('@')
	b.WriteString(strconv.Itoa(int(slotIndex)))
	if flowPath != 0 {
		b.WriteString(":f")
		b.WriteString(strconv.FormatUint(flowPath, 16))
	}
	if occ >= 1 {
		b.WriteString("#occ")
		b.WriteString(strconv.Itoa(occ))
	}
	return b.String()
}

func canonicalSegmentKeyOfNode(n *RenderNode, physicalIndex int) string {
	key, hasKey := n.nodeKey()
	return canonicalSegmentKey(n.kind, n.logicalSlotIndex(physicalIndex), n.nodeFlowPath(), key, hasKey)
}

func formatNodeCanonicalSegment(n *RenderNode, physicalIndex, occ int) string {
	key, hasKey := n.nodeKey()
	return formatCanonicalSegment(n.kind, n.logicalSlotIndex(physicalIndex), n.nodeFlowPath(), key, hasKey, occ)
}

func joinCanonicalPath(parentPath, seg string) string {
	if parentPath == "" {
		return seg
	}
	return parentPath + "/" + seg
}

func computeChildCanonicalPath(rc reconcileContext, kind nodeKind) string {
	occ := 0
	if rc.siblingCounts != nil {
		segKey := canonicalSegmentKey(kind, rc.slotIndex, rc.flowPath, rc.meta.key, rc.meta.hasKey)
		occ = rc.siblingCounts[segKey]
		rc.siblingCounts[segKey] = occ + 1
	}
	seg := formatCanonicalSegment(kind, rc.slotIndex, rc.flowPath, rc.meta.key, rc.meta.hasKey, occ)
	return joinCanonicalPath(rc.parentPath, seg)
}

func nextChildNodeCanonicalPath(parentPath string, sibCounts map[string]int, ch *RenderNode, ci int) string {
	occ := 0
	if sibCounts != nil {
		segKey := canonicalSegmentKeyOfNode(ch, ci)
		occ = sibCounts[segKey]
		sibCounts[segKey] = occ + 1
	}
	return joinCanonicalPath(parentPath, formatNodeCanonicalSegment(ch, ci, occ))
}

func canonicalPathOfNode(n *RenderNode) string {
	if n == nil {
		return ""
	}
	var stack [16]*RenderNode
	anc := stack[:0]
	for cur := n; cur != nil; cur = cur.parentPtr {
		anc = append(anc, cur)
	}
	path := ""
	for _, cur := range slices.Backward(anc) {
		if cur.parentPtr == nil {
			path = formatNodeCanonicalSegment(cur, 0, 0)
			continue
		}
		parent := cur.parentPtr
		ci := slices.Index(parent.children, cur)
		if ci < 0 {
			path = joinCanonicalPath(path, formatNodeCanonicalSegment(cur, 0, 0))
			continue
		}
		segKey := canonicalSegmentKeyOfNode(cur, ci)
		occ := 0
		for j := range ci {
			sib := parent.children[j]
			if sib == nil {
				continue
			}
			if canonicalSegmentKeyOfNode(sib, j) == segKey {
				occ++
			}
		}
		path = joinCanonicalPath(path, formatNodeCanonicalSegment(cur, ci, occ))
	}
	return path
}

func newVerifyTreeStore(app *App) *treeStore {
	t := newTreeStore(app)
	t.arena.isVerifyArena = true
	return t
}

func needsPreFrameCold(src *RenderNode) bool {
	c := src.cold
	if c == nil {
		return src.kind == kindFunc || src.kind == kindCanvas
	}
	return c.hasSlotIndex ||
		c.flowPath != 0 ||
		c.hasKey ||
		c.globalKey.Valid() ||
		c.inEachRow ||
		c.eachRowKey != "" ||
		c.eachRowScopePos != 0 ||
		c.ref != nil ||
		c.comp != nil ||
		src.kind == kindFunc ||
		c.canvas != nil ||
		src.kind == kindCanvas ||
		c.boundary != nil ||
		c.overlay != nil ||
		src.kind == kindOverlay ||
		c.eachMap != nil ||
		c.roving != nil
}

// clonePreFrameTree builds an isolated skeleton of mainTree carrying only
// non-derived pre-frame state (matching identity, interactive flags, prevBounds,
// Ref bindings, and shared component/propsSlot handles behind isolated componentSlot shells).
func clonePreFrameTree(mainTree *treeStore) *treeStore {
	if mainTree == nil {
		return nil
	}
	refTree := newVerifyTreeStore(mainTree.app)
	refTree.verifySourceTree = mainTree
	refTree.verifyFocusVisible = mainTree.win != nil && mainTree.win.focus.focusVisible
	refTree.windowDir = mainTree.windowDir
	refTree.allowDuplicateIDs = mainTree.allowDuplicateIDs
	mainRoot := mainTree.rootNode()
	if mainRoot == nil {
		return refTree
	}
	idMap := make(map[NodeID]NodeID)
	type gkPair struct {
		overlayID NodeID
		key       GlobalKey
		dstID     NodeID
	}
	var gkPairs []gkPair
	var eachPairs []struct {
		src *RenderNode
		dst *RenderNode
	}
	var rovingPairs []struct {
		src *RenderNode
		dst *RenderNode
	}
	var overlayPairs []struct {
		src *RenderNode
		dst *RenderNode
	}
	var cloneNode func(src, parent *RenderNode) *RenderNode
	cloneNode = func(src, parent *RenderNode) *RenderNode {
		if src == nil || src.flags&flagDead != 0 {
			return nil
		}
		dst := refTree.arena.alloc()
		dst.parentPtr = parent
		dst.kind = src.kind
		if src.kind == kindOverlay {
			refTree.overlayHostCount++
		}
		dst.prevBounds = src.prevBounds
		dst.flags = src.flags & (flagMounted | oraclePreservedFlags)
		idMap[src.id] = dst.id
		if needsPreFrameCold(src) {
			clonePreFrameCold(refTree, src, dst)
			if src.cold != nil && src.cold.globalKey.Valid() {
				gkPairs = append(gkPairs, gkPair{
					overlayID: nodeDomainOverlayID(src),
					key:       src.cold.globalKey,
					dstID:     dst.id,
				})
			}
			if src.cold != nil && src.cold.eachMap != nil {
				eachPairs = append(eachPairs, struct {
					src *RenderNode
					dst *RenderNode
				}{src: src, dst: dst})
			}
			if src.cold != nil && src.cold.roving != nil {
				rovingPairs = append(rovingPairs, struct {
					src *RenderNode
					dst *RenderNode
				}{src: src, dst: dst})
			}
			if src.cold != nil && src.cold.overlay != nil {
				overlayPairs = append(overlayPairs, struct {
					src *RenderNode
					dst *RenderNode
				}{src: src, dst: dst})
			}
		}
		if len(src.children) > 0 {
			dst.children = make([]*RenderNode, 0, len(src.children))
			for _, ch := range src.children {
				if cloned := cloneNode(ch, dst); cloned != nil {
					dst.children = append(dst.children, cloned)
				}
			}
		}
		return dst
	}
	refRoot := cloneNode(mainRoot, nil)
	if refRoot == nil {
		return refTree
	}
	refTree.root = refRoot.id
	refTree.verifyMainToRef = idMap
	for _, gp := range gkPairs {
		var dstOvID NodeID
		if gp.overlayID != 0 {
			dstOvID = idMap[gp.overlayID]
		}
		refTree.globalKeys[scopedGlobalKey{overlayID: dstOvID, key: gp.key}] = gp.dstID
	}
	if len(mainTree.overlays) > 0 {
		refTree.overlays = make([]NodeID, 0, len(mainTree.overlays))
		for _, mid := range mainTree.overlays {
			if rid, ok := idMap[mid]; ok {
				refTree.overlays = append(refTree.overlays, rid)
			}
		}
	}
	if len(mainTree.refs) > 0 {
		refTree.refs = make(map[*Ref]NodeID, len(mainTree.refs))
		for r, mid := range mainTree.refs {
			if rid, ok := idMap[mid]; ok {
				refTree.refs[r] = rid
			}
		}
	}
	for _, pair := range eachPairs {
		cloneEachMap(pair.src.cold.eachMap, pair.dst.cold, idMap)
	}
	for _, pair := range rovingPairs {
		if oldID := pair.src.cold.roving.lastFocused; oldID != 0 {
			pair.dst.cold.roving.lastFocused = idMap[oldID]
		}
	}
	for _, pair := range overlayPairs {
		if oldHost := pair.src.cold.overlay.anchorHostOverlay; oldHost != 0 {
			pair.dst.cold.overlay.anchorHostOverlay = idMap[oldHost]
		}
	}
	return refTree
}

func clonePreFrameCold(refTree *treeStore, src, dst *RenderNode) {
	dc := dst.ensureCold()
	sc := src.cold
	if sc != nil {
		dc.slotIndex = sc.slotIndex
		dc.hasSlotIndex = sc.hasSlotIndex
		dc.flowPath = sc.flowPath
		dc.key = sc.key
		dc.hasKey = sc.hasKey
		dc.globalKey = sc.globalKey
		dc.inEachRow = sc.inEachRow
		dc.eachRowKey = sc.eachRowKey
		dc.eachRowScopePos = sc.eachRowScopePos
		dc.ref = sc.ref
		if sc.roving != nil {
			dc.roving = &rovingCold{opts: sc.roving.opts}
		}
		if sc.canvas != nil {
			dc.canvas = &canvasCold{paintFn: sc.canvas.paintFn}
		}
		if sc.comp != nil {
			dc.comp = &componentSlot{
				comp:        sc.comp.comp,
				propsSlot:   sc.comp.propsSlot,
				origin:      sc.comp,
				ownerTree:   refTree,
				ownerNodeID: dst.id,
				mounted:     sc.comp.mounted,
			}
			dc.compType = sc.compType
			dc.propsType = sc.propsType
			dc.buildSub = &nodeSubscriber{
				tree:   refTree,
				nodeID: dst.id,
				state:  computedDirty,
			}
		}
		if sc.boundary != nil {
			dc.boundary = &errorBoundaryCold{
				resetKey:    sc.boundary.resetKey,
				hasResetKey: sc.boundary.hasResetKey,
				failed:      sc.boundary.failed,
				err:         sc.boundary.err,
			}
			dc.buildSub = &nodeSubscriber{
				tree:   refTree,
				nodeID: dst.id,
				state:  computedDirty,
			}
		}
		if sc.overlay != nil {
			dc.overlay = &overlayCold{
				state:                 sc.overlay.state,
				ovDirty:               sc.overlay.ovDirty,
				spec:                  sc.overlay.spec,
				placed:                sc.overlay.placed,
				flippedHorizontal:     sc.overlay.flippedHorizontal,
				flippedVertical:       sc.overlay.flippedVertical,
				pendingParentMigrated: sc.overlay.pendingParentMigrated,
			}
			dc.buildSub = &nodeSubscriber{
				tree:   refTree,
				nodeID: dst.id,
				state:  computedDirty,
			}
		}
	}
	if (src.kind == kindFunc || src.kind == kindOverlay) && dc.buildSub == nil {
		dc.buildSub = &nodeSubscriber{
			tree:   refTree,
			nodeID: dst.id,
			state:  computedDirty,
		}
	}
}

func cloneEachMap(src map[eachSlotKey]*eachState, dstCold *nodeCold, idMap map[NodeID]NodeID) {
	dstMap := make(map[eachSlotKey]*eachState, len(src))
	for k, es := range src {
		if es == nil {
			continue
		}
		rows := make(map[string]NodeID, len(es.rows))
		for rk, oldID := range es.rows {
			if newID, ok := idMap[oldID]; ok {
				rows[rk] = newID
			}
		}
		dstMap[k] = &eachState{rows: rows}
	}
	dstCold.eachMap = dstMap
}

func (p *framePipeline) verifyFrameAgainstOracle(
	rootEl Element,
	width, height, scale float32,
	now time.Time,
	refTree *treeStore,
	tape *verifyBuildTape,
	skipPaint bool,
) (err error) {
	if p == nil || p.tree == nil || refTree == nil {
		return nil
	}
	app := p.tree.app
	scale = normalizeScale(scale)
	refPipe := newVerifyFramePipeline(refTree, p.fonts)
	refPipe.now = now
	refPipe.viewWidth = width
	refPipe.viewHeight = height
	refPipe.viewScale = scale
	refPipe.rootEl = rootEl

	replayTape := tape.cloneForReplay()
	vrc := &verifyReadContext{app: app, now: now}
	refPipe.oracle = &frameOracleRun{
		tape:                   replayTape,
		vrc:                    vrc,
		canvasRecordingEnabled: p.verifyIncremental,
		committedCanvas:        p.committedCanvasTape,
		mainCanvasImages:       &p.canvasImages,
	}
	defer func() {
		refPipe.oracle = nil
	}()

	app.withVerifyReadOnly(vrc, func() {
		defer func() {
			if r := recover(); r != nil {
				if ome, ok := r.(oracleMismatchError); ok {
					err = ome
					return
				}
				if oce, ok := r.(oracleCanvasRecordingDisabledError); ok {
					err = oce
					return
				}
				if rErr, ok := r.(error); ok {
					if _, ok := errors.AsType[oracleCanvasRecordingDisabledError](rErr); ok {
						err = rErr
						return
					}
				}
				panic(r)
			}
		}()
		normalReturn := false
		defer func() {
			if !normalReturn {
				refTree.pruneDeadRefs()
			}
		}()
		refBaseCx := refTree.baseCx()
		refBaseCx.now = now
		st := refTree.runRootPhase1WithOracle(rootEl, refBaseCx, true, refPipe.enqueueBoundaryError, refPipe.oracle, false)
		if len(st.pendingUnmount) > 0 {
			refPipe.stageUnmountNodes(st.pendingUnmount)
			st.pendingUnmount = st.pendingUnmount[:0]
		}
		presentSt := presentRestartState{
			forceStyleAndLayout: true,
			forceSummary:        true,
			forceOverlays:       true,
			phase1Ran:           true,
			phase1Refs:          st.seenRefs,
			phase1RefsPending:   true,
			skipPaint:           skipPaint,
			width:               width,
			height:              height,
			scale:               scale,
			baseTheme:           refBaseCx.theme,
			baseDir:             refBaseCx.layoutDir,
			trackOracle:         true,
		}
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		refRoot := refPipe.runPresentStagesWithRestart(&presentSt)
		normalReturn = true
		if refTree.ids.dirty {
			refTree.ids.rebuild(refRoot, refTree.allowDuplicateIDs)
		}
		if rem := replayTape.unconsumedSummary(); rem != "" {
			err = mismatchf("%s", rem)
			return
		}
		err = compareTreesAndScenesWithMode(p, refPipe, vrc, skipPaint)
	})
	return err
}

type oracleNodeEntry struct {
	node       *RenderNode
	parentPath string
	childIndex int
	childPaths []string
	effTheme   *Theme
}

type oracleTreeView struct {
	entries        map[string]oracleNodeEntry
	order          []string
	pathByLayoutID map[layout.NodeID]string
}

func collectOracleTreeView(tree *treeStore) oracleTreeView {
	view := oracleTreeView{
		entries:        make(map[string]oracleNodeEntry),
		pathByLayoutID: make(map[layout.NodeID]string),
	}
	root := tree.rootNode()
	if root == nil {
		return view
	}
	var walk func(n *RenderNode, parentPath, path string, childIndex int, parentTheme *Theme)
	walk = func(n *RenderNode, parentPath, path string, childIndex int, parentTheme *Theme) {
		effTheme := parentTheme
		if ov := n.themeOverride(); ov != nil {
			effTheme = ov
		}
		childPaths := make([]string, 0, len(n.children))
		sibCounts := make(map[string]int, len(n.children))
		view.order = append(view.order, path)
		if n.layoutID != invalidLayoutID {
			view.pathByLayoutID[n.layoutID] = path
		}
		for ci, ch := range n.children {
			if ch == nil {
				continue
			}
			chPath := nextChildNodeCanonicalPath(path, sibCounts, ch, ci)
			childPaths = append(childPaths, chPath)
			walk(ch, path, chPath, ci, effTheme)
		}
		view.entries[path] = oracleNodeEntry{
			node:       n,
			parentPath: parentPath,
			childIndex: childIndex,
			childPaths: childPaths,
			effTheme:   effTheme,
		}
	}
	rootPath := formatNodeCanonicalSegment(root, 0, 0)
	walk(root, "", rootPath, 0, tree.app.Theme())
	return view
}

func compareTreesAndScenes(mainPipe, refPipe *framePipeline, vrc *verifyReadContext) error {
	return compareTreesAndScenesWithMode(mainPipe, refPipe, vrc, false)
}

func compareTreesAndScenesWithMode(mainPipe, refPipe *framePipeline, vrc *verifyReadContext, skipPaint bool) error {
	mainTree, refTree := mainPipe.tree, refPipe.tree
	if mainTree.ids.dirty {
		return mismatchf("main tree idIndex is dirty after frame")
	}
	if refTree.ids.dirty {
		return mismatchf("reference tree idIndex is dirty after frame")
	}
	mv := collectOracleTreeView(mainTree)
	rv := collectOracleTreeView(refTree)
	if len(mv.order) != len(rv.order) {
		return mismatchf("node count main=%d ref=%d", len(mv.order), len(rv.order))
	}
	if (mainTree.rootNode() == nil) != (refTree.rootNode() == nil) {
		return mismatchf("root presence mismatch: mainNil=%v refNil=%v", mainTree.rootNode() == nil, refTree.rootNode() == nil)
	}
	mainToRef := make(map[NodeID]NodeID, len(mv.order))
	for i, path := range mv.order {
		if rv.order[i] != path {
			return mismatchf("preorder path[%d] main=%q ref=%q", i, path, rv.order[i])
		}
		me := mv.entries[path]
		re, ok := rv.entries[path]
		if !ok {
			return mismatchf("missing node at path %q in reference tree", path)
		}
		if me.parentPath != re.parentPath || !slices.Equal(me.childPaths, re.childPaths) {
			return mismatchf("topology mismatch at path %q: mainChildren=%v refChildren=%v", path, me.childPaths, re.childPaths)
		}
		mainToRef[me.node.id] = re.node.id
	}
	lastMainIDByRef := make(map[*Ref]NodeID)
	for _, path := range mv.order {
		me := mv.entries[path]
		re := rv.entries[path]
		if err := compareNodePairWithMode(path, mainTree, refTree, me, re, mainToRef, lastMainIDByRef, mv.pathByLayoutID, rv.pathByLayoutID, vrc, skipPaint); err != nil {
			return err
		}
	}
	if mainTree.overlayHostCount != refTree.overlayHostCount {
		return mismatchf("overlayHostCount mismatch: main=%d ref=%d", mainTree.overlayHostCount, refTree.overlayHostCount)
	}
	if err := compareOverlayLists(mainTree.overlays, refTree.overlays, mainToRef); err != nil {
		return err
	}
	for ref, wantID := range lastMainIDByRef {
		if ref.NodeID() != wantID || ref.ownerTree != mainTree {
			return mismatchf("Ref binding mismatch: ref=(node=%d owner=%p) want=(node=%d owner=%p)", ref.NodeID(), ref.ownerTree, wantID, mainTree)
		}
	}
	if err := compareTreeRefs(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareGlobalKeys(mainTree.globalKeys, refTree.globalKeys, mainToRef); err != nil {
		return err
	}
	if err := compareNodeErrors(mainTree.nodeErrors, refTree.nodeErrors, mv.pathByLayoutID, rv.pathByLayoutID); err != nil {
		return err
	}
	if err := compareTabAndHitProjections(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareIDIndex(mainTree, refTree, mv, rv, mainToRef); err != nil {
		return err
	}
	if skipPaint {
		if !mainPipe.render.visualStale {
			return mismatchf("skipPaint frame did not mark main visualStale")
		}
		return nil
	}
	if err := compareCanvasAnimIDs(mainTree.anim.canvasIDs, refPipe.verifyCanvasAnimIDs, mainToRef); err != nil {
		return err
	}
	if refPipe.oracle != nil && refPipe.oracle.canvasRecordingEnabled && (refPipe.oracle.tape == nil || !refPipe.oracle.tape.canvasDidPaint) {
		for path := range refPipe.oracle.committedCanvas {
			if _, used := refPipe.oracle.committedUsed[path]; !used {
				return mismatchf("unconsumed committed canvas recording for %q", path)
			}
		}
	}
	return compareRenderBridges(&mainPipe.render, &refPipe.render)
}

func compareCanvasAnimIDs(mainIDs, refIDs map[NodeID]struct{}, mainToRef map[NodeID]NodeID) error {
	if len(mainIDs) != len(refIDs) {
		return mismatchf("canvas anim IDs len mismatch: main=%d ref=%d", len(mainIDs), len(refIDs))
	}
	for mid := range mainIDs {
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("canvas anim ID %d missing in mainToRef", mid)
		}
		if _, found := refIDs[rid]; !found {
			return mismatchf("canvas anim ID main=%d mapped=%d missing in ref", mid, rid)
		}
	}
	return nil
}

func compareNodePairWithMode(
	path string,
	mainTree, refTree *treeStore,
	me, re oracleNodeEntry,
	mainToRef map[NodeID]NodeID,
	lastMainIDByRef map[*Ref]NodeID,
	mainLayoutPaths, refLayoutPaths map[layout.NodeID]string,
	vrc *verifyReadContext,
	skipPaint bool,
) error {
	mn, rn := me.node, re.node
	if err := compareNodeHotWithMode(path, mn, rn, me.childIndex, re.childIndex, skipPaint); err != nil {
		return err
	}
	if err := compareNodeIdentityAndScopes(path, mn, rn, mainTree, refTree, lastMainIDByRef); err != nil {
		return err
	}
	if err := compareNodeComponent(path, mn, rn, vrc); err != nil {
		return err
	}
	if err := compareNodeEachMap(path, mn, rn, mainToRef); err != nil {
		return err
	}
	if err := compareNodeStyles(path, mn, rn, me.effTheme, re.effTheme); err != nil {
		return err
	}
	if err := compareNodeText(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeCanvas(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeInteract(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeRoving(path, mainTree, refTree, mn, rn, mainToRef); err != nil {
		return err
	}
	if err := compareNodeOverlay(path, mn, rn, mainToRef, mainLayoutPaths, refLayoutPaths, skipPaint); err != nil {
		return err
	}
	return compareNodeBoundary(path, mn, rn)
}

func compareNodeRoving(path string, mainTree, refTree *treeStore, mn, rn *RenderNode, mainToRef map[NodeID]NodeID) error {
	var mr, rr *rovingCold
	if mn.cold != nil {
		mr = mn.cold.roving
	}
	if rn.cold != nil {
		rr = rn.cold.roving
	}
	if (mr == nil) != (rr == nil) {
		return mismatchf("%s roving presence mismatch: main=%v ref=%v", path, mr != nil, rr != nil)
	}
	if mr == nil {
		return nil
	}
	if mr.opts != rr.opts {
		return mismatchf("%s roving opts mismatch: main=%+v ref=%+v", path, mr.opts, rr.opts)
	}
	mTarget := mainTree.arena.resolve(mr.lastFocused)
	rTarget := refTree.arena.resolve(rr.lastFocused)
	if (mTarget == nil) != (rTarget == nil) {
		return mismatchf("%s roving lastFocused liveness mismatch: main=%d(live=%v) ref=%d(live=%v)",
			path, mr.lastFocused, mTarget != nil, rr.lastFocused, rTarget != nil)
	}
	if mTarget != nil && mainToRef[mTarget.id] != rTarget.id {
		return mismatchf("%s roving lastFocused mismatch: main=%d mapped=%d ref=%d",
			path, mTarget.id, mainToRef[mTarget.id], rTarget.id)
	}
	return nil
}

func compareOverlayLists(mainOvs, refOvs []NodeID, mainToRef map[NodeID]NodeID) error {
	if len(mainOvs) != len(refOvs) {
		return mismatchf("overlays len main=%d ref=%d", len(mainOvs), len(refOvs))
	}
	for i := range mainOvs {
		mapped, ok := mainToRef[mainOvs[i]]
		if !ok || mapped != refOvs[i] {
			return mismatchf("overlays[%d] mismatch: main=%d mapped=%d ok=%v ref=%d", i, mainOvs[i], mapped, ok, refOvs[i])
		}
	}
	return nil
}

func compareNodeOverlay(
	path string,
	mn, rn *RenderNode,
	mainToRef map[NodeID]NodeID,
	mainLayoutPaths, refLayoutPaths map[layout.NodeID]string,
	skipPaint bool,
) error {
	mo, ro := mn.overlayCold(), rn.overlayCold()
	if (mo == nil) != (ro == nil) {
		return mismatchf("%s overlayCold presence main=%v ref=%v", path, mo != nil, ro != nil)
	}
	if mo == nil {
		return nil
	}
	mDirty, rDirty := mo.ovDirty, ro.ovDirty
	if skipPaint {
		mDirty &^= ovDirtyPaint | ovDirtySubPaint
		rDirty &^= ovDirtyPaint | ovDirtySubPaint
	}
	if mo.state != ro.state || mDirty != rDirty || mo.pendingInhMask != ro.pendingInhMask ||
		mo.placed != ro.placed || mo.flippedHorizontal != ro.flippedHorizontal ||
		mo.flippedVertical != ro.flippedVertical || mo.pendingParentMigrated != ro.pendingParentMigrated {
		return mismatchf("%s overlayCold state mismatch: main=(state=%d dirty=0x%x inh=0x%x placed=%+v flip=%v/%v mig=%v) ref=(state=%d dirty=0x%x inh=0x%x placed=%+v flip=%v/%v mig=%v)",
			path, mo.state, mDirty, mo.pendingInhMask, mo.placed, mo.flippedHorizontal, mo.flippedVertical, mo.pendingParentMigrated,
			ro.state, rDirty, ro.pendingInhMask, ro.placed, ro.flippedHorizontal, ro.flippedVertical, ro.pendingParentMigrated)
	}
	if !overlaySpecEqual(mo.spec, ro.spec) {
		return mismatchf("%s overlayCold spec mismatch", path)
	}
	if mo.hasInheritedCtx != ro.hasInheritedCtx {
		return mismatchf("%s overlayCold hasInheritedCtx main=%v ref=%v", path, mo.hasInheritedCtx, ro.hasInheritedCtx)
	}
	if mo.hasInheritedCtx && diffInheritedStyleCtx(mo.inheritedCtx, ro.inheritedCtx, true) != 0 {
		return mismatchf("%s overlayCold inheritedCtx mismatch", path)
	}
	if mo.lastMatchSig.enabled != ro.lastMatchSig.enabled ||
		!float32Equal(mo.lastMatchSig.triggerWidth, ro.lastMatchSig.triggerWidth) ||
		!float32Equal(mo.lastMatchSig.viewWidth, ro.lastMatchSig.viewWidth) ||
		mo.lastMatchSig.rawMinWidth != ro.lastMatchSig.rawMinWidth {
		return mismatchf("%s overlayCold lastMatchSig mismatch: main=%+v ref=%+v", path, mo.lastMatchSig, ro.lastMatchSig)
	}
	var mappedVis NodeID
	if mo.lastMatchSig.visualRootID != 0 {
		mappedVis = mainToRef[mo.lastMatchSig.visualRootID]
	}
	if mappedVis != ro.lastMatchSig.visualRootID {
		return mismatchf("%s overlayCold lastMatchSig.visualRootID main=%d mapped=%d ref=%d", path, mo.lastMatchSig.visualRootID, mappedVis, ro.lastMatchSig.visualRootID)
	}
	var mappedAnchorHost NodeID
	if mo.anchorHostOverlay != 0 {
		mappedAnchorHost = mainToRef[mo.anchorHostOverlay]
	}
	if mappedAnchorHost != ro.anchorHostOverlay {
		return mismatchf("%s overlayCold anchorHostOverlay main=%d mapped=%d ref=%d", path, mo.anchorHostOverlay, mappedAnchorHost, ro.anchorHostOverlay)
	}
	if (mo.layoutErr == nil) != (ro.layoutErr == nil) {
		return mismatchf("%s overlayCold layoutErr presence main=%v ref=%v", path, mo.layoutErr, ro.layoutErr)
	}
	if mo.layoutErr != nil {
		ms := normalizeLayoutNodeError(mo.layoutErr.Error(), mainLayoutPaths)
		rs := normalizeLayoutNodeError(ro.layoutErr.Error(), refLayoutPaths)
		if ms != rs {
			return mismatchf("%s overlayCold layoutErr main=%q ref=%q", path, ms, rs)
		}
	}
	return nil
}

func compareTabAndHitProjections(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	mainStops := collectAllTabStops(mainTree, mainTree.rootNode(), nil)
	refStops := collectAllTabStops(refTree, refTree.rootNode(), nil)
	if len(mainStops) != len(refStops) {
		return mismatchf("tabStops len main=%d ref=%d", len(mainStops), len(refStops))
	}
	for i := range mainStops {
		if mainToRef[mainStops[i]] != refStops[i] {
			return mismatchf("tabStops[%d] main=%d mapped=%d ref=%d", i, mainStops[i], mainToRef[mainStops[i]], refStops[i])
		}
	}
	for _, ovID := range mainTree.overlays {
		ov := mainTree.arena.resolve(ovID).overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		for _, pt := range []Point{ov.placed.PanelRect.Center(), ov.placed.TriggerRect.Center()} {
			mh := hitTestTree(mainTree, pt)
			rh := hitTestTree(refTree, pt)
			if (mh == nil) != (rh == nil) || (mh != nil && mainToRef[mh.id] != rh.id) {
				return mismatchf("hitTestTree(%+v) mismatch", pt)
			}
		}
	}
	return nil
}

func compareNodeInteract(path string, mn, rn *RenderNode) error {
	var mi, ri *interactCold
	if mn.cold != nil {
		mi = mn.cold.interact
	}
	if rn.cold != nil {
		ri = rn.cold.interact
	}
	if (mi == nil) != (ri == nil) {
		return mismatchf("%s interact presence mismatch: main=%v ref=%v", path, mi != nil, ri != nil)
	}
	if mi == nil {
		return nil
	}
	if (mi.onClick == nil) != (ri.onClick == nil) ||
		(mi.onDoubleClick == nil) != (ri.onDoubleClick == nil) ||
		(mi.onPointer == nil) != (ri.onPointer == nil) ||
		(mi.onDrag == nil) != (ri.onDrag == nil) ||
		(mi.onContextMenu == nil) != (ri.onContextMenu == nil) ||
		(mi.onKeyDown == nil) != (ri.onKeyDown == nil) {
		return mismatchf("%s interact callback presence mismatch", path)
	}
	if len(mi.wrapPointers) != len(ri.wrapPointers) ||
		len(mi.wrapContextMenus) != len(ri.wrapContextMenus) ||
		len(mi.wrapKeyDowns) != len(ri.wrapKeyDowns) {
		return mismatchf("%s interact wrapper chain len mismatch: main=(%d,%d,%d) ref=(%d,%d,%d)",
			path,
			len(mi.wrapPointers), len(mi.wrapContextMenus), len(mi.wrapKeyDowns),
			len(ri.wrapPointers), len(ri.wrapContextMenus), len(ri.wrapKeyDowns))
	}
	if err := compareActionHandlers(path, "actionHandlers", mi.actionHandlers, ri.actionHandlers); err != nil {
		return err
	}
	if err := compareActionHandlers(path, "wrapActionHandlers", mi.wrapActionHandlers, ri.wrapActionHandlers); err != nil {
		return err
	}
	return compareActionCall(path, mi.actionCall, ri.actionCall)
}

func compareActionHandlers(path, field string, mainHandlers, refHandlers []ActionHandler) error {
	if len(mainHandlers) != len(refHandlers) {
		return mismatchf("%s %s len mismatch: main=%d ref=%d", path, field, len(mainHandlers), len(refHandlers))
	}
	for i := range mainHandlers {
		mh, rh := mainHandlers[i], refHandlers[i]
		if mh.name != rh.name || mh.meta != rh.meta || (mh.run != nil) != (rh.run != nil) {
			return mismatchf("%s %s[%d] mismatch: main=(%q,%p,%v) ref=(%q,%p,%v)",
				path, field, i, mh.name, mh.meta, mh.run != nil, rh.name, rh.meta, rh.run != nil)
		}
	}
	return nil
}

func compareActionCall(path string, mc, rc ActionCall) error {
	mEmpty := isEmptyActionCall(mc)
	rEmpty := isEmptyActionCall(rc)
	if mEmpty != rEmpty {
		return mismatchf("%s actionCall presence mismatch: main=%v ref=%v", path, !mEmpty, !rEmpty)
	}
	if mEmpty {
		return nil
	}
	if mc.actionMeta() != rc.actionMeta() || mc.actionName() != rc.actionName() || mc.actionCap() != rc.actionCap() {
		return mismatchf("%s actionCall mismatch: main=(%q,%v,%p) ref=(%q,%v,%p)",
			path, mc.actionName(), mc.actionCap(), mc.actionMeta(),
			rc.actionName(), rc.actionCap(), rc.actionMeta())
	}
	if !actionArgEqual(mc.actionArg(), rc.actionArg()) {
		return mismatchf("%s actionCall arg mismatch: main=%#v ref=%#v", path, mc.actionArg(), rc.actionArg())
	}
	return nil
}

func actionArgEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	return reflect.DeepEqual(a, b)
}

func compareNodeCanvas(path string, mn, rn *RenderNode) error {
	var mc, rc *canvasCold
	if mn.cold != nil {
		mc = mn.cold.canvas
	}
	if rn.cold != nil {
		rc = rn.cold.canvas
	}
	if (mc == nil) != (rc == nil) {
		return mismatchf("%s canvas presence mismatch: main=%v ref=%v", path, mc != nil, rc != nil)
	}
	if mc == nil {
		return nil
	}
	if (mc.paintFn != nil) != (rc.paintFn != nil) {
		return mismatchf("%s canvas paintFn presence mismatch: main=%v ref=%v", path, mc.paintFn != nil, rc.paintFn != nil)
	}
	if mc.hasTextStyle != rc.hasTextStyle {
		return mismatchf("%s canvas hasTextStyle mismatch: main=%v ref=%v", path, mc.hasTextStyle, rc.hasTextStyle)
	}
	if mc.hasTextStyle && !canvasTextStyleEqual(mc.textStyle, rc.textStyle) {
		return mismatchf("%s canvas textStyle mismatch: main=%+v ref=%+v", path, mc.textStyle, rc.textStyle)
	}
	return nil
}

func compareNodeHot(path string, mn, rn *RenderNode, mci, rci int) error {
	return compareNodeHotWithMode(path, mn, rn, mci, rci, false)
}

func compareNodeHotWithMode(path string, mn, rn *RenderNode, mci, rci int, skipPaint bool) error {
	if mn.kind != rn.kind {
		return mismatchf("%s kind main=%v ref=%v", path, mn.kind, rn.kind)
	}
	if mn.flags&flagDead != 0 || rn.flags&flagDead != 0 {
		return mismatchf("%s dead flag set on live tree node: main=0x%x ref=0x%x", path, mn.flags, rn.flags)
	}
	if (mn.flags &^ (flagMounted | flagDead)) != (rn.flags &^ (flagMounted | flagDead)) {
		return mismatchf("%s flags main=0x%x ref=0x%x", path, mn.flags, rn.flags)
	}
	mask := framePhaseDirtyMask
	if skipPaint {
		mask &^= dirtyPaint | subDirtyPaint | subDirtyCanvasCheck
	}
	if (mn.dirty & mask) != (rn.dirty & mask) {
		return mismatchf("%s dirty main=0x%x ref=0x%x", path, mn.dirty&mask, rn.dirty&mask)
	}
	if mn.inhDirtyMask() != rn.inhDirtyMask() {
		return mismatchf("%s inhDirtyMask main=0x%x ref=0x%x", path, mn.inhDirtyMask(), rn.inhDirtyMask())
	}
	if mn.effectiveLayoutDir() != rn.effectiveLayoutDir() {
		return mismatchf("%s layoutDir main=%v ref=%v", path, mn.effectiveLayoutDir(), rn.effectiveLayoutDir())
	}
	if mn.logicalSlotIndex(mci) != rn.logicalSlotIndex(rci) {
		return mismatchf("%s logicalSlotIndex main=%d ref=%d", path, mn.logicalSlotIndex(mci), rn.logicalSlotIndex(rci))
	}
	if !float32Equal(mn.opacity, rn.opacity) {
		return mismatchf("%s opacity main=%v ref=%v", path, mn.opacity, rn.opacity)
	}
	if mn.bounds != rn.bounds || mn.clipRect != rn.clipRect || mn.inkBounds != rn.inkBounds ||
		mn.hitExtent != rn.hitExtent || mn.contentSize != rn.contentSize || mn.prevBounds != rn.prevBounds {
		return mismatchf("%s geometry mismatch: main=(bounds=%+v clip=%+v ink=%+v hit=%+v content=%+v prev=%+v) ref=(bounds=%+v clip=%+v ink=%+v hit=%+v content=%+v prev=%+v)",
			path, mn.bounds, mn.clipRect, mn.inkBounds, mn.hitExtent, mn.contentSize, mn.prevBounds,
			rn.bounds, rn.clipRect, rn.inkBounds, rn.hitExtent, rn.contentSize, rn.prevBounds)
	}
	if mn.sub != rn.sub || mn.below != rn.below {
		return mismatchf("%s summary main=(%d,%d) ref=(%d,%d)", path, mn.sub, mn.below, rn.sub, rn.below)
	}
	return nil
}

func nodeExplicitID(n *RenderNode) string {
	if n == nil || n.cold == nil {
		return ""
	}
	return n.cold.explicitID
}

func nodeScopeIDs(n *RenderNode) []string {
	if n == nil || n.cold == nil {
		return nil
	}
	return n.cold.scopeIDs
}

func nodeRef(n *RenderNode) *Ref {
	if n == nil || n.cold == nil {
		return nil
	}
	return n.cold.ref
}

func nodeEachInfo(n *RenderNode) (bool, string, int) {
	if n == nil || n.cold == nil {
		return false, "", 0
	}
	return n.cold.inEachRow, n.cold.eachRowKey, n.cold.eachRowScopePos
}

func compareNodeIdentityAndScopes(
	path string,
	mn, rn *RenderNode,
	_, _ *treeStore,
	lastMainIDByRef map[*Ref]NodeID,
) error {
	if nodeExplicitID(mn) != nodeExplicitID(rn) {
		return mismatchf("%s explicitID main=%q ref=%q", path, nodeExplicitID(mn), nodeExplicitID(rn))
	}
	if !slices.Equal(nodeScopeIDs(mn), nodeScopeIDs(rn)) {
		return mismatchf("%s scopeIDs main=%v ref=%v", path, nodeScopeIDs(mn), nodeScopeIDs(rn))
	}
	mk, mh := mn.nodeKey()
	rk, rh := rn.nodeKey()
	if mh != rh || mk != rk {
		return mismatchf("%s key main=(%q,%v) ref=(%q,%v)", path, mk, mh, rk, rh)
	}
	if mn.globalKey() != rn.globalKey() {
		return mismatchf("%s globalKey main=%v ref=%v", path, mn.globalKey(), rn.globalKey())
	}
	mIn, mKey, mPos := nodeEachInfo(mn)
	rIn, rKey, rPos := nodeEachInfo(rn)
	if mIn != rIn || mKey != rKey || mPos != rPos {
		return mismatchf("%s eachRow main=(%v,%q,%d) ref=(%v,%q,%d)", path, mIn, mKey, mPos, rIn, rKey, rPos)
	}
	mRef, rRef := nodeRef(mn), nodeRef(rn)
	if mRef != rRef {
		return mismatchf("%s ref pointer mismatch", path)
	}
	if mRef != nil {
		lastMainIDByRef[mRef] = mn.id
	}
	mt, rt := mn.themeOverride(), rn.themeOverride()
	if (mt == nil) != (rt == nil) || (mt != nil && *mt != *rt) {
		return mismatchf("%s themeOverride mismatch", path)
	}
	var mEnv, rEnv []nodeEnvScope
	if mn.cold != nil {
		mEnv = mn.cold.envScopes
	}
	if rn.cold != nil {
		rEnv = rn.cold.envScopes
	}
	if len(mEnv) != len(rEnv) {
		return mismatchf("%s envScopes len main=%d ref=%d", path, len(mEnv), len(rEnv))
	}
	for i := range mEnv {
		if mEnv[i].scope.keyID != rEnv[i].scope.keyID {
			return mismatchf("%s envScopes[%d].keyID main=%d ref=%d", path, i, mEnv[i].scope.keyID, rEnv[i].scope.keyID)
		}
		eq := mEnv[i].equal
		if eq != nil {
			if !eq(mEnv[i].scope.val, rEnv[i].scope.val) {
				return mismatchf("%s envScopes[%d] value mismatch", path, i)
			}
			continue
		}
		if !oracleValuesEqual(mEnv[i].scope.val, rEnv[i].scope.val) {
			return mismatchf("%s envScopes[%d] value mismatch", path, i)
		}
	}
	return nil
}

type oraclePropsReader interface {
	oracleCurrentValue(vrc *verifyReadContext) any
}

func compareNodeComponent(path string, mn, rn *RenderNode, vrc *verifyReadContext) error {
	if mn.kind != kindComponent {
		return nil
	}
	if mn.cold == nil || rn.cold == nil || mn.cold.comp == nil || rn.cold.comp == nil {
		return mismatchf("%s missing componentSlot", path)
	}
	if mn.cold.compType != rn.cold.compType || mn.cold.propsType != rn.cold.propsType {
		return mismatchf("%s component types main=(%v,%v) ref=(%v,%v)", path, mn.cold.compType, mn.cold.propsType, rn.cold.compType, rn.cold.propsType)
	}
	ms, rs := mn.cold.comp, rn.cold.comp
	if rs.origin != ms {
		return mismatchf("%s component instance origin mismatch", path)
	}
	if ms.propsSlot != rs.propsSlot {
		return mismatchf("%s propsSlot identity mismatch", path)
	}
	if ms.propsSlot != nil {
		pr, ok := ms.propsSlot.(oraclePropsReader)
		if !ok {
			return mismatchf("%s propsSlot does not implement oraclePropsReader", path)
		}
		mv := pr.oracleCurrentValue(nil)
		rv := pr.oracleCurrentValue(vrc)
		if !oracleValuesEqual(mv, rv) {
			return mismatchf("%s props value mismatch: main=%#v ref=%#v", path, mv, rv)
		}
	}
	return nil
}

func compareNodeEachMap(path string, mn, rn *RenderNode, mainToRef map[NodeID]NodeID) error {
	var mm, rm map[eachSlotKey]*eachState
	if mn.cold != nil {
		mm = mn.cold.eachMap
	}
	if rn.cold != nil {
		rm = rn.cold.eachMap
	}
	if len(mm) != len(rm) {
		return mismatchf("%s eachMap len main=%d ref=%d", path, len(mm), len(rm))
	}
	for k, mes := range mm {
		res, ok := rm[k]
		if !ok || (mes == nil) != (res == nil) {
			return mismatchf("%s eachMap key %+v missing", path, k)
		}
		if mes == nil {
			continue
		}
		if len(mes.rows) != len(res.rows) {
			return mismatchf("%s eachMap[%+v] row len main=%d ref=%d", path, k, len(mes.rows), len(res.rows))
		}
		for rk, mid := range mes.rows {
			rid, ok := res.rows[rk]
			if !ok || mainToRef[mid] != rid {
				return mismatchf("%s eachMap[%+v][%q] node mismatch", path, k, rk)
			}
		}
	}
	return nil
}

func eqResolvedPtr(a, b *resolvedStyle) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func styleSpecEqual(a, b *styleSpec) bool {
	if a == b {
		return true
	}
	if a == nil || b == nil || a.core != b.core {
		return false
	}
	if a.states.isEmpty() && b.states.isEmpty() {
		return true
	}
	if a.states == nil || b.states == nil {
		return false
	}
	return eqResolvedPtr(a.states.hover, b.states.hover) &&
		eqResolvedPtr(a.states.focus, b.states.focus) &&
		eqResolvedPtr(a.states.active, b.states.active) &&
		eqResolvedPtr(a.states.disabled, b.states.disabled) &&
		eqResolvedPtr(a.states.dragging, b.states.dragging) &&
		eqResolvedPtr(a.states.dragOver, b.states.dragOver)
}

func styleChainValueEqual(a, b styleChain) bool {
	if !styleSpecEqual(a.s0, b.s0) || !styleSpecEqual(a.s1, b.s1) {
		return false
	}
	am, bm := a.moreSlice(), b.moreSlice()
	if len(am) != len(bm) {
		return false
	}
	for i := range am {
		if !styleSpecEqual(am[i], bm[i]) {
			return false
		}
	}
	return true
}

func nodeStyleChain(n *RenderNode) styleChain {
	if n == nil || n.cold == nil {
		return styleChain{}
	}
	return n.cold.styleChain
}

func sameOracleSource[T any](a, b Source[T]) bool {
	aNil, bNil := isNilSource(a), isNilSource(b)
	if aNil || bNil {
		return aNil && bNil
	}
	if reflect.TypeOf(a) != reflect.TypeOf(b) {
		return false
	}
	if _, stable := any(a).(stableSourceIdentity); stable {
		return any(a) == any(b)
	}
	return true
}

func comparePaintBindings(path string, mn, rn *RenderNode) error {
	if mn.hasPaintBindings() != rn.hasPaintBindings() {
		return mismatchf("%s hasPaintBindings main=%v ref=%v", path, mn.hasPaintBindings(), rn.hasPaintBindings())
	}
	if !mn.hasPaintBindings() {
		return nil
	}
	mb, rb := mn.cold.paintBindings, rn.cold.paintBindings
	if !sameOracleSource(mb.Background, rb.Background) ||
		!sameOracleSource(mb.BorderColor, rb.BorderColor) ||
		!sameOracleSource(mb.TextColor, rb.TextColor) ||
		!sameOracleSource(mb.Opacity, rb.Opacity) ||
		!sameOracleSource(mb.ScaleEffect, rb.ScaleEffect) ||
		!sameOracleSource(mb.RotationEffect, rb.RotationEffect) ||
		(mb.Style == nil) != (rb.Style == nil) {
		return mismatchf("%s PaintBindings mismatch", path)
	}
	return nil
}

func compareNodeStyles(path string, mn, rn *RenderNode, mainTheme, refTheme *Theme) error {
	if *mainTheme != *refTheme {
		return mismatchf("%s effective theme mismatch", path)
	}
	if !styleSpecEqual(mn.declaredStyle.spec, rn.declaredStyle.spec) {
		return mismatchf("%s declaredStyle mismatch", path)
	}
	if !styleChainValueEqual(nodeStyleChain(mn), nodeStyleChain(rn)) {
		return mismatchf("%s styleChain mismatch", path)
	}
	if err := comparePaintBindings(path, mn, rn); err != nil {
		return err
	}
	mrs, mRes := mn.effectiveResolvedStyle()
	rrs, rRes := rn.effectiveResolvedStyle()
	if mRes != rRes || (mrs == nil) != (rrs == nil) {
		return mismatchf("%s resolved style state mismatch: main=(%v,%v) ref=(%v,%v)", path, mrs != nil, mRes, rrs != nil, rRes)
	}
	if mrs == nil {
		return nil
	}
	if !mRes {
		mc, rc := *mrs, *rrs
		mc.resolveColorTokens(mainTheme)
		rc.resolveColorTokens(refTheme)
		if mc != rc {
			return mismatchf("%s materialized static style mismatch", path)
		}
		return nil
	}
	if *mrs != *rrs {
		return mismatchf("%s resolved dynamic style mismatch", path)
	}
	md, rd := mn.cold.dynStyle, rn.cold.dynStyle
	if md.hasRawTextColor != rd.hasRawTextColor || md.lastRawTextColor != rd.lastRawTextColor || md.lastStateFlags != rd.lastStateFlags {
		return mismatchf("%s dynamic style metadata mismatch", path)
	}
	return nil
}

func compareNodeText(path string, mn, rn *RenderNode) error {
	var mt, rt *textCold
	if mn.cold != nil {
		mt = mn.cold.text
	}
	if rn.cold != nil {
		rt = rn.cold.text
	}
	if (mt == nil) != (rt == nil) {
		return mismatchf("%s textCold presence main=%v ref=%v", path, mt != nil, rt != nil)
	}
	if mt == nil {
		return nil
	}
	if mt.content != rt.content ||
		!float32Equal(mt.fontSize, rt.fontSize) ||
		!float32Equal(mt.lineHeight, rt.lineHeight) ||
		mt.weight != rt.weight ||
		mt.color != rt.color ||
		mt.underline != rt.underline ||
		mt.textAlign != rt.textAlign ||
		mt.maxLines != rt.maxLines ||
		mt.truncate != rt.truncate ||
		mt.overflowWrap != rt.overflowWrap ||
		mt.lang != rt.lang ||
		mt.family != rt.family ||
		mt.redacted != rt.redacted {
		return mismatchf("%s text semantics mismatch", path)
	}
	if mn.flags&flagHidden != 0 {
		return nil
	}
	if mt.lastWidthMode != rt.lastWidthMode ||
		!float32Equal(mt.layoutW, rt.layoutW) ||
		!float32Equal(mt.lastScale, rt.lastScale) ||
		!float32Equal(mt.lastMaxWidth, rt.lastMaxWidth) ||
		mt.lastWrap != rt.lastWrap ||
		mt.lastBreakWords != rt.lastBreakWords ||
		mt.lastRTL != rt.lastRTL {
		return mismatchf("%s text layout cache mismatch", path)
	}
	if !paragraphsEqual(mt.para, rt.para) {
		return mismatchf("%s text paragraph mismatch", path)
	}
	return nil
}

func paragraphsEqual(a, b *text.Paragraph) bool {
	if a == b {
		return true
	}
	return oracleValuesEqual(a, b)
}

func compareNodeBoundary(path string, mn, rn *RenderNode) error {
	mb, rb := mn.boundaryCold(), rn.boundaryCold()
	if (mb == nil) != (rb == nil) {
		return mismatchf("%s errorBoundaryCold presence main=%v ref=%v", path, mb != nil, rb != nil)
	}
	if mb == nil {
		return nil
	}
	if mb.failed != rb.failed || mb.hasResetKey != rb.hasResetKey || !oracleValuesEqual(mb.resetKey, rb.resetKey) {
		return mismatchf("%s errorBoundary state main=(failed=%v hasRK=%v rk=%#v) ref=(failed=%v hasRK=%v rk=%#v)",
			path, mb.failed, mb.hasResetKey, mb.resetKey, rb.failed, rb.hasResetKey, rb.resetKey)
	}
	if (mb.err == nil) != (rb.err == nil) || (mb.err != nil && mb.err.Error() != rb.err.Error()) {
		return mismatchf("%s errorBoundary err main=%v ref=%v", path, mb.err, rb.err)
	}
	return nil
}

func normalizeLayoutNodeError(msg string, pathByLayoutID map[layout.NodeID]string) string {
	const prefix = "layout: node "
	if !strings.HasPrefix(msg, prefix) {
		return msg
	}
	rest := msg[len(prefix):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 || end >= len(rest) || (rest[end] != ':' && rest[end] != ' ') {
		return msg
	}
	val, err := strconv.ParseUint(rest[:end], 10, 32)
	if err != nil {
		return msg
	}
	path, ok := pathByLayoutID[layout.NodeID(val)]
	if !ok {
		return msg
	}
	return prefix + path + rest[end:]
}

func compareNodeErrors(mainErrs, refErrs []error, mainPaths, refPaths map[layout.NodeID]string) error {
	if len(mainErrs) != len(refErrs) {
		return mismatchf("nodeErrors len main=%d (%v) ref=%d (%v)", len(mainErrs), mainErrs, len(refErrs), refErrs)
	}
	for i := range mainErrs {
		ms := normalizeLayoutNodeError(mainErrs[i].Error(), mainPaths)
		rs := normalizeLayoutNodeError(refErrs[i].Error(), refPaths)
		if ms != rs {
			return mismatchf("nodeErrors[%d] main=%q ref=%q", i, ms, rs)
		}
	}
	return nil
}

func compareIDIndex(mainTree, refTree *treeStore, mv, rv oracleTreeView, mainToRef map[NodeID]NodeID) error {
	mi, ri := &mainTree.ids, &refTree.ids
	if len(mi.duplicateErrors) != len(ri.duplicateErrors) {
		return mismatchf("idIndex.duplicateErrors len main=%d ref=%d", len(mi.duplicateErrors), len(ri.duplicateErrors))
	}
	for i := range mi.duplicateErrors {
		if mi.duplicateErrors[i].Error() != ri.duplicateErrors[i].Error() {
			return mismatchf("idIndex.duplicateErrors[%d] main=%q ref=%q", i, mi.duplicateErrors[i], ri.duplicateErrors[i])
		}
	}
	if len(mi.pathByID) != len(ri.pathByID) || len(mi.idByPath) != len(ri.idByPath) {
		return mismatchf("idIndex size mismatch main=(%d,%d) ref=(%d,%d)", len(mi.pathByID), len(mi.idByPath), len(ri.pathByID), len(ri.idByPath))
	}
	for _, path := range mv.order {
		mn, rn := mv.entries[path].node, rv.entries[path].node
		mp, rp := mi.pathOf(mn.id), ri.pathOf(rn.id)
		if mp != rp {
			return mismatchf("%s idIndex path main=%q ref=%q", path, mp, rp)
		}
		if mainTree.explicitDisplayID(mn) != refTree.explicitDisplayID(rn) {
			return mismatchf("%s explicitDisplayID main=%q ref=%q", path, mainTree.explicitDisplayID(mn), refTree.explicitDisplayID(rn))
		}
		if mp != "" && mainToRef[mi.resolveByPath(mp)] != ri.resolveByPath(mp) {
			return mismatchf("%s idIndex resolveByPath(%q) mismatch", path, mp)
		}
	}
	if err := compareIDSliceMap("explicitByBareID", mi.explicitByBareID, ri.explicitByBareID, mainToRef); err != nil {
		return err
	}
	return compareIDMap("byDisambigID", mi.byDisambigID, ri.byDisambigID, mainToRef)
}

func compareIDSliceMap(name string, m, r map[string][]NodeID, mainToRef map[NodeID]NodeID) error {
	if len(m) != len(r) {
		return mismatchf("%s len main=%d ref=%d", name, len(m), len(r))
	}
	for k, ms := range m {
		rs, ok := r[k]
		if !ok || len(ms) != len(rs) {
			return mismatchf("%s[%q] len mismatch", name, k)
		}
		for i := range ms {
			if mainToRef[ms[i]] != rs[i] {
				return mismatchf("%s[%q][%d] node mismatch", name, k, i)
			}
		}
	}
	return nil
}

func compareTreeRefs(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	if len(mainTree.refs) != len(refTree.refs) {
		return mismatchf("refs len main=%d ref=%d", len(mainTree.refs), len(refTree.refs))
	}
	for r, mid := range mainTree.refs {
		mapped, okM := mainToRef[mid]
		rid, okR := refTree.refs[r]
		if !okM || !okR || mapped != rid {
			return mismatchf("refs[%p] mismatch: main=%d mapped=%d okM=%v ref=%d okR=%v", r, mid, mapped, okM, rid, okR)
		}
		if r.NodeID() != mid || r.ownerTree != mainTree {
			return mismatchf("refs[%p] external projection mismatch: ref=(node=%d owner=%p) want=(node=%d owner=%p)", r, r.NodeID(), r.ownerTree, mid, mainTree)
		}
	}
	return nil
}

func compareGlobalKeys(mainGKs, refGKs map[scopedGlobalKey]NodeID, mainToRef map[NodeID]NodeID) error {
	if len(mainGKs) != len(refGKs) {
		return mismatchf("globalKeys len main=%d ref=%d", len(mainGKs), len(refGKs))
	}
	for sgk, mid := range mainGKs {
		var refOvID NodeID
		if sgk.overlayID != 0 {
			var ok bool
			refOvID, ok = mainToRef[sgk.overlayID]
			if !ok {
				return mismatchf("globalKeys overlay %d missing in mainToRef", sgk.overlayID)
			}
		}
		refSGK := scopedGlobalKey{overlayID: refOvID, key: sgk.key}
		mapped, okM := mainToRef[mid]
		rid, okR := refGKs[refSGK]
		if !okM || !okR || mapped != rid {
			return mismatchf("globalKeys[%+v] mismatch: main=%d mapped=%d okM=%v ref=%d okR=%v", sgk, mid, mapped, okM, rid, okR)
		}
	}
	return nil
}

func compareIDMap(name string, m, r map[string]NodeID, mainToRef map[NodeID]NodeID) error {
	if len(m) != len(r) {
		return mismatchf("%s len main=%d ref=%d", name, len(m), len(r))
	}
	for k, mid := range m {
		rid, ok := r[k]
		if !ok || mainToRef[mid] != rid {
			return mismatchf("%s[%q] node mismatch", name, k)
		}
	}
	return nil
}

func compareRenderBridges(mainRB, refRB *renderBridge) error {
	if mainRB.hasPresented != refRB.hasPresented {
		return mismatchf("render.hasPresented main=%v ref=%v", mainRB.hasPresented, refRB.hasPresented)
	}
	return scenesEqual(mainRB.presentedScene(), refRB.presentedScene())
}

func scenesEqual(a, b *scene.Scene) error {
	if a == nil || b == nil {
		if a != b {
			return mismatchf("scene nil mismatch")
		}
		return nil
	}
	if a.ClipDepth() != 0 || a.LayerDepth() != 0 || b.ClipDepth() != 0 || b.LayerDepth() != 0 {
		return mismatchf("scene stack depth non-zero: main=(%d,%d) ref=(%d,%d)", a.ClipDepth(), a.LayerDepth(), b.ClipDepth(), b.LayerDepth())
	}
	if a.Width != b.Width || a.Height != b.Height ||
		!sceneColorEqual(a.Clear, b.Clear) ||
		!sceneTransformEqual(a.Transform(), b.Transform()) ||
		a.HasRedaction() != b.HasRedaction() {
		return mismatchf("scene header mismatch: main=(%dx%d %+v %+v redact=%v) ref=(%dx%d %+v %+v redact=%v)",
			a.Width, a.Height, a.Clear, a.Transform(), a.HasRedaction(),
			b.Width, b.Height, b.Clear, b.Transform(), b.HasRedaction())
	}
	if !slices.Equal(a.Cmds, b.Cmds) {
		return mismatchf("scene Cmds mismatch: main=%d ref=%d", len(a.Cmds), len(b.Cmds))
	}
	if err := compareSceneQuads(a, b); err != nil {
		return err
	}
	if err := compareSceneGlyphsAndShadows(a, b); err != nil {
		return err
	}
	if err := compareSceneImagesAndMasks(a, b); err != nil {
		return err
	}
	return compareSceneClipsAndLayers(a, b)
}

func sceneColorEqual(a, b scene.Color) bool {
	return float32Equal(a.R, b.R) && float32Equal(a.G, b.G) && float32Equal(a.B, b.B) && float32Equal(a.A, b.A)
}

func sceneRectEqual(a, b scene.Rect) bool {
	return float32Equal(a.X, b.X) && float32Equal(a.Y, b.Y) && float32Equal(a.W, b.W) && float32Equal(a.H, b.H)
}

func scenePointEqual(a, b scene.Point) bool {
	return float32Equal(a.X, b.X) && float32Equal(a.Y, b.Y)
}

func sceneTransformEqual(a, b scene.Transform) bool {
	return float32Equal(a.Scale, b.Scale) && float32Equal(a.X, b.X) && float32Equal(a.Y, b.Y)
}

func float32Array4Equal(a, b [4]float32) bool {
	return float32Equal(a[0], b[0]) && float32Equal(a[1], b[1]) && float32Equal(a[2], b[2]) && float32Equal(a[3], b[3])
}

func float32Array9Equal(a, b [9]float32) bool {
	for i := range a {
		if !float32Equal(a[i], b[i]) {
			return false
		}
	}
	return true
}

func compareSceneQuads(a, b *scene.Scene) error {
	if len(a.Quads) != len(b.Quads) {
		return mismatchf("scene Quads len mismatch: main=%d ref=%d", len(a.Quads), len(b.Quads))
	}
	for i := range a.Quads {
		aq, bq := a.Quads[i], b.Quads[i]
		if !sceneRectEqual(aq.Bounds, bq.Bounds) ||
			!sceneColorEqual(aq.Fill, bq.Fill) ||
			!sceneColorEqual(aq.BorderColor, bq.BorderColor) ||
			!float32Equal(aq.BorderWidth, bq.BorderWidth) ||
			!float32Array4Equal(aq.Radii, bq.Radii) ||
			aq.Redact != bq.Redact {
			return mismatchf("scene Quad[%d] mismatch", i)
		}
		ab, aok := a.BorderWidths(i)
		bb, bok := b.BorderWidths(i)
		if aok != bok || (aok && !float32Array4Equal(ab, bb)) {
			return mismatchf("scene BorderWidths[%d] mismatch", i)
		}
	}
	return nil
}

func compareSceneGlyphsAndShadows(a, b *scene.Scene) error {
	if len(a.Glyphs) != len(b.Glyphs) {
		return mismatchf("scene Glyphs len mismatch: main=%d ref=%d", len(a.Glyphs), len(b.Glyphs))
	}
	for i := range a.Glyphs {
		ag, bg := a.Glyphs[i], b.Glyphs[i]
		if ag.Key.Face != bg.Key.Face || ag.Key.Glyph != bg.Key.Glyph ||
			!float32Equal(ag.Key.Size, bg.Key.Size) ||
			ag.Key.SubX != bg.Key.SubX || ag.Key.Tone != bg.Key.Tone ||
			!float32Equal(ag.X, bg.X) || !float32Equal(ag.Y, bg.Y) ||
			!sceneColorEqual(ag.Color, bg.Color) {
			return mismatchf("scene Glyph[%d] mismatch", i)
		}
	}
	if len(a.Shadows) != len(b.Shadows) {
		return mismatchf("scene Shadows len mismatch: main=%d ref=%d", len(a.Shadows), len(b.Shadows))
	}
	for i := range a.Shadows {
		as, bs := a.Shadows[i], b.Shadows[i]
		if !sceneRectEqual(as.Bounds, bs.Bounds) ||
			!float32Array4Equal(as.Radii, bs.Radii) ||
			!float32Equal(as.Blur, bs.Blur) ||
			!float32Equal(as.Spread, bs.Spread) ||
			!sceneColorEqual(as.Color, bs.Color) {
			return mismatchf("scene Shadow[%d] mismatch", i)
		}
	}
	return nil
}

func compareSceneImagesAndMasks(a, b *scene.Scene) error {
	if len(a.Images) != len(b.Images) {
		return mismatchf("scene Images len mismatch: main=%d ref=%d", len(a.Images), len(b.Images))
	}
	for i := range a.Images {
		ai, bi := a.Images[i], b.Images[i]
		if !sceneRectEqual(ai.Bounds, bi.Bounds) ||
			!sceneRectEqual(ai.SrcRect, bi.SrcRect) ||
			ai.Key != bi.Key || ai.Version != bi.Version ||
			!float32Array4Equal(ai.Radii, bi.Radii) ||
			!float32Array4Equal(ai.Affine, bi.Affine) ||
			!float32Equal(ai.Opacity, bi.Opacity) ||
			ai.Filter != bi.Filter ||
			ai.HasAffine != bi.HasAffine ||
			ai.Host != bi.Host || ai.HostPrivate != bi.HostPrivate ||
			!imagePixelsEqual(ai, bi) {
			return mismatchf("scene Image[%d] mismatch", i)
		}
	}
	if len(a.Masks) != len(b.Masks) {
		return mismatchf("scene Masks len mismatch: main=%d ref=%d", len(a.Masks), len(b.Masks))
	}
	for i := range a.Masks {
		am, bm := a.Masks[i], b.Masks[i]
		if !float32Equal(am.X, bm.X) || !float32Equal(am.Y, bm.Y) ||
			am.Key != bm.Key ||
			!sceneColorEqual(am.Color, bm.Color) ||
			!alphaPixelsEqual(am.Src, bm.Src) {
			return mismatchf("scene Mask[%d] mismatch", i)
		}
	}
	if len(a.GradMasks) != len(b.GradMasks) {
		return mismatchf("scene GradMasks len mismatch: main=%d ref=%d", len(a.GradMasks), len(b.GradMasks))
	}
	for i := range a.GradMasks {
		am, bm := a.GradMasks[i], b.GradMasks[i]
		if !float32Equal(am.X, bm.X) || !float32Equal(am.Y, bm.Y) ||
			am.Key != bm.Key ||
			!float32Equal(am.T0, bm.T0) || !float32Equal(am.GX, bm.GX) || !float32Equal(am.GY, bm.GY) ||
			!float32Equal(am.Opacity, bm.Opacity) ||
			!sceneColorEqual(am.C0, bm.C0) || !sceneColorEqual(am.C1, bm.C1) ||
			!alphaPixelsEqual(am.Src, bm.Src) {
			return mismatchf("scene GradMask[%d] mismatch", i)
		}
	}
	return nil
}

func compareSceneClipsAndLayers(a, b *scene.Scene) error {
	if len(a.Clips) != len(b.Clips) {
		return mismatchf("scene Clips len mismatch: main=%d ref=%d", len(a.Clips), len(b.Clips))
	}
	for i := range a.Clips {
		if !sceneRectEqual(a.Clips[i].Rect, b.Clips[i].Rect) || a.Clips[i].MaskIndex != b.Clips[i].MaskIndex {
			return mismatchf("scene Clip[%d] mismatch", i)
		}
	}
	if len(a.ClipMasks) != len(b.ClipMasks) {
		return mismatchf("scene ClipMasks len mismatch: main=%d ref=%d", len(a.ClipMasks), len(b.ClipMasks))
	}
	for i := range a.ClipMasks {
		ac, bc := a.ClipMasks[i], b.ClipMasks[i]
		if !sceneRectEqual(ac.Rect, bc.Rect) ||
			!float32Array4Equal(ac.Radii, bc.Radii) ||
			!float32Array4Equal(ac.Insets, bc.Insets) ||
			ac.Parent != bc.Parent {
			return mismatchf("scene ClipMask[%d] mismatch", i)
		}
	}
	if len(a.Layers) != len(b.Layers) {
		return mismatchf("scene Layers len mismatch: main=%d ref=%d", len(a.Layers), len(b.Layers))
	}
	for i := range a.Layers {
		al, bl := a.Layers[i], b.Layers[i]
		if !sceneRectEqual(al.Bounds, bl.Bounds) ||
			!float32Equal(al.Opacity, bl.Opacity) ||
			!float32Equal(al.Scale, bl.Scale) ||
			!float32Equal(al.Rotation, bl.Rotation) ||
			!scenePointEqual(al.Origin, bl.Origin) ||
			al.TransformPlusOne != bl.TransformPlusOne ||
			al.IsClipSegment() != bl.IsClipSegment() {
			return mismatchf("scene Layer[%d] mismatch", i)
		}
	}
	if len(a.LayerTransforms) != len(b.LayerTransforms) {
		return mismatchf("scene LayerTransforms len mismatch: main=%d ref=%d", len(a.LayerTransforms), len(b.LayerTransforms))
	}
	for i := range a.LayerTransforms {
		at, bt := a.LayerTransforms[i], b.LayerTransforms[i]
		if !float32Array9Equal(at.H, bt.H) ||
			at.Perspective != bt.Perspective ||
			at.BackfaceHidden != bt.BackfaceHidden ||
			at.FrontFacing != bt.FrontFacing ||
			at.Degenerate != bt.Degenerate {
			return mismatchf("scene LayerTransform[%d] mismatch", i)
		}
	}
	return nil
}

func pixelBackingValid(pixLen, stride, firstOff, h, rowBytes int) bool {
	if stride <= 0 || stride < rowBytes || firstOff < 0 || rowBytes <= 0 || h <= 0 {
		return false
	}
	if firstOff > pixLen || rowBytes > pixLen-firstOff {
		return false
	}
	rem := pixLen - firstOff - rowBytes
	return h-1 <= rem/stride
}

func imagePixelsEqual(a, b scene.Image) bool {
	if (a.Src == nil) != (b.Src == nil) {
		return false
	}
	if a.Src == nil {
		return a.Key != 0 && a.Key == b.Key && a.Version == b.Version
	}
	if a.Src.Rect != b.Src.Rect {
		return false
	}
	w, h := a.Src.Rect.Dx(), a.Src.Rect.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	if w > math.MaxInt/4 {
		return false
	}
	rowBytes := w * 4
	aOff := a.Src.PixOffset(a.Src.Rect.Min.X, a.Src.Rect.Min.Y)
	bOff := b.Src.PixOffset(b.Src.Rect.Min.X, b.Src.Rect.Min.Y)
	if !pixelBackingValid(len(a.Src.Pix), a.Src.Stride, aOff, h, rowBytes) ||
		!pixelBackingValid(len(b.Src.Pix), b.Src.Stride, bOff, h, rowBytes) {
		return false
	}
	for range h {
		if !bytes.Equal(a.Src.Pix[aOff:aOff+rowBytes], b.Src.Pix[bOff:bOff+rowBytes]) {
			return false
		}
		aOff += a.Src.Stride
		bOff += b.Src.Stride
	}
	return true
}

func alphaPixelsEqual(a, b *image.Alpha) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Rect != b.Rect {
		return false
	}
	w, h := a.Rect.Dx(), a.Rect.Dy()
	if w <= 0 || h <= 0 {
		return true
	}
	aOff := a.PixOffset(a.Rect.Min.X, a.Rect.Min.Y)
	bOff := b.PixOffset(b.Rect.Min.X, b.Rect.Min.Y)
	if !pixelBackingValid(len(a.Pix), a.Stride, aOff, h, w) ||
		!pixelBackingValid(len(b.Pix), b.Stride, bOff, h, w) {
		return false
	}
	for range h {
		if !bytes.Equal(a.Pix[aOff:aOff+w], b.Pix[bOff:bOff+w]) {
			return false
		}
		aOff += a.Stride
		bOff += b.Stride
	}
	return true
}
