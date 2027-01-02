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
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
	"github.com/linuxsong/ambi/internal/text"
)

// oraclePreservedFlags carries pre-frame interactive and style-presentation flags
// into the fresh Oracle reference tree.
const oraclePreservedFlags = flagHasHover | flagHasFocusWithin | flagHasFocus | flagHasActive | flagHasDragging | flagHasDragOver | flagStylePresented

// oracleRetainedLBReconcileFlags carries own flags that LayoutBuilder descendants
// keep when their builder is not re-run. Effective flags are excluded because the
// reference tree always re-derives them in a forced Phase 2 pass.
const oracleRetainedLBReconcileFlags = flagOwnPrivate | flagOwnHidden | flagOwnDisabled | flagFocusable |
	flagIgnorePointer | flagRovingActive | flagRovingExcluded |
	flagInteractionScope | flagInheritInteraction | flagBlockActivation | flagOwnFocusExcluded |
	flagSelectableText | flagSelectionScope | flagSelectionExcluded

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

type oracleLBKey struct {
	hostID NodeID
	gk     GlobalKey
	path   string
}

type oracleBoolQueue struct {
	items []bool
	pos   int
}

const (
	lbUnfreezeReconciled   uint8 = 1 << 0
	lbUnfreezeSubReconcile uint8 = 1 << 1
)

type verifyBuildTape struct {
	byPath             map[string]*oracleCompQueue
	byGlobalKey        map[GlobalKey]*oracleCompQueue
	forcedResetsByPath map[string]int
	forcedResetsByGK   map[GlobalKey]int
	canvasByPath       map[string]*oracleCanvasQueue
	lbSubNeedsRunLog   map[oracleLBKey]*oracleBoolQueue
	lbSubReconcileLog  map[oracleLBKey]*oracleBoolQueue
	lbReconciledCount  map[oracleLBKey]int
	unfrozenBlockedLB  map[oracleLBKey]uint8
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
	preFrameMainToRef      map[NodeID]NodeID
}

func (o *frameOracleRun) deliveredImageVer(buf *ImageBuffer) (uint64, bool) {
	if o == nil || o.mainCanvasImages == nil || buf == nil {
		return 0, false
	}
	entry, ok := o.mainCanvasImages.committed[buf]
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

func makeOracleLBKey(hostID NodeID, gk GlobalKey, path string) oracleLBKey {
	if gk.Valid() {
		return oracleLBKey{hostID: hostID, gk: gk}
	}
	return oracleLBKey{hostID: hostID, path: path}
}

func recordOracleBool(m *map[oracleLBKey]*oracleBoolQueue, key oracleLBKey, v bool) {
	if *m == nil {
		*m = make(map[oracleLBKey]*oracleBoolQueue)
	}
	q := (*m)[key]
	if q == nil {
		q = &oracleBoolQueue{}
		(*m)[key] = q
	}
	q.items = append(q.items, v)
}

func consumeOracleBool(m map[oracleLBKey]*oracleBoolQueue, key oracleLBKey) bool {
	if len(m) == 0 {
		return false
	}
	q := m[key]
	if q == nil || q.pos >= len(q.items) {
		return false
	}
	v := q.items[q.pos]
	q.pos++
	return v
}

func cloneOracleBoolMap(src map[oracleLBKey]*oracleBoolQueue) map[oracleLBKey]*oracleBoolQueue {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[oracleLBKey]*oracleBoolQueue, len(src))
	for k, q := range src {
		dst[k] = &oracleBoolQueue{items: slices.Clone(q.items)}
	}
	return dst
}

func (t *verifyBuildTape) recordLBSubNeedsRun(key oracleLBKey, needs bool) {
	if t == nil || t.replayOnly {
		return
	}
	recordOracleBool(&t.lbSubNeedsRunLog, key, needs)
}

func (t *verifyBuildTape) consumeLBSubNeedsRun(key oracleLBKey) bool {
	if t == nil {
		return false
	}
	return consumeOracleBool(t.lbSubNeedsRunLog, key)
}

func (t *verifyBuildTape) recordLBSubReconcile(key oracleLBKey, dirty bool) {
	if t == nil || t.replayOnly {
		return
	}
	recordOracleBool(&t.lbSubReconcileLog, key, dirty)
}

func (t *verifyBuildTape) consumeLBSubReconcile(key oracleLBKey) bool {
	if t == nil {
		return false
	}
	return consumeOracleBool(t.lbSubReconcileLog, key)
}

func (t *verifyBuildTape) recordLBReconciled(key oracleLBKey, wasBlocked bool) {
	if t == nil || t.replayOnly {
		return
	}
	if t.lbReconciledCount == nil {
		t.lbReconciledCount = make(map[oracleLBKey]int)
	}
	t.lbReconciledCount[key]++
	if wasBlocked {
		t.recordUnfrozenBlockedLBBit(key, lbUnfreezeReconciled)
	}
}

func (t *verifyBuildTape) consumeLBReconciled(key oracleLBKey) bool {
	if t == nil || len(t.lbReconciledCount) == 0 {
		return false
	}
	rem := t.lbReconciledCount[key]
	if rem <= 0 {
		return false
	}
	if rem == 1 {
		delete(t.lbReconciledCount, key)
	} else {
		t.lbReconciledCount[key] = rem - 1
	}
	t.consumeUnfrozenBlockedLBBit(key, lbUnfreezeReconciled)
	return true
}

func (t *verifyBuildTape) recordUnfrozenBlockedLBBit(key oracleLBKey, bit uint8) {
	if t == nil || t.replayOnly || bit == 0 {
		return
	}
	if t.unfrozenBlockedLB == nil {
		t.unfrozenBlockedLB = make(map[oracleLBKey]uint8)
	}
	t.unfrozenBlockedLB[key] |= bit
}

func (t *verifyBuildTape) consumeUnfrozenBlockedLBBit(key oracleLBKey, bit uint8) bool {
	if t == nil || len(t.unfrozenBlockedLB) == 0 || bit == 0 {
		return false
	}
	bits := t.unfrozenBlockedLB[key]
	if bits&bit == 0 {
		return false
	}
	bits &^= bit
	if bits == 0 {
		delete(t.unfrozenBlockedLB, key)
	} else {
		t.unfrozenBlockedLB[key] = bits
	}
	return true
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
		lbSubNeedsRunLog:   cloneOracleBoolMap(t.lbSubNeedsRunLog),
		lbSubReconcileLog:  cloneOracleBoolMap(t.lbSubReconcileLog),
		lbReconciledCount:  maps.Clone(t.lbReconciledCount),
		unfrozenBlockedLB:  maps.Clone(t.unfrozenBlockedLB),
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

func lbTapeKeyInTruncatedVS(key oracleLBKey, truncatedVSIDs map[NodeID]struct{}, mainToRef map[NodeID]NodeID, refTree *treeStore) bool {
	if len(truncatedVSIDs) == 0 || refTree == nil {
		return false
	}
	if key.hostID.Valid() && key.hostID != ^NodeID(0) {
		refID, ok := key.hostID, true
		if mainToRef != nil {
			refID, ok = mainToRef[key.hostID]
		}
		if ok {
			for cur := refTree.arena.resolve(refID); cur != nil; cur = cur.parentPtr {
				if _, truncated := truncatedVSIDs[cur.id]; truncated && cur.kind == kindVirtualScroll {
					return true
				}
			}
		}
	}
	for id := range truncatedVSIDs {
		vsNode := refTree.arena.resolve(id)
		if vsNode == nil {
			continue
		}
		path := canonicalPathOfNode(vsNode)
		if key.path == path || strings.HasPrefix(key.path, path+"/") {
			return true
		}
	}
	return false
}

func (t *verifyBuildTape) unconsumedSummary() string {
	return t.unconsumedSummaryExcept(nil, nil, nil)
}

func (t *verifyBuildTape) unconsumedSummaryExcept(truncatedVSIDs map[NodeID]struct{}, mainToRef map[NodeID]NodeID, refTree *treeStore) string {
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
	for key, bits := range t.unfrozenBlockedLB {
		if bits != 0 && !lbTapeKeyInTruncatedVS(key, truncatedVSIDs, mainToRef, refTree) {
			return fmt.Sprintf("unconsumed unfrozen blocked LayoutBuilder entry (globalKey=%v path=%q bits=%#x)", key.gk, key.path, bits)
		}
	}
	for key, rem := range t.lbReconciledCount {
		if rem > 0 && !lbTapeKeyInTruncatedVS(key, truncatedVSIDs, mainToRef, refTree) {
			return fmt.Sprintf("unconsumed LayoutBuilder reconciled entry (globalKey=%v path=%q rem=%d)", key.gk, key.path, rem)
		}
	}
	for key, q := range t.lbSubNeedsRunLog {
		if q.pos < len(q.items) && !lbTapeKeyInTruncatedVS(key, truncatedVSIDs, mainToRef, refTree) {
			return fmt.Sprintf("unconsumed LayoutBuilder subNeedsRun entry (globalKey=%v path=%q rem=%d)", key.gk, key.path, len(q.items)-q.pos)
		}
	}
	for key, q := range t.lbSubReconcileLog {
		if q.pos < len(q.items) && !lbTapeKeyInTruncatedVS(key, truncatedVSIDs, mainToRef, refTree) {
			return fmt.Sprintf("unconsumed LayoutBuilder subReconcile entry (globalKey=%v path=%q rem=%d)", key.gk, key.path, len(q.items)-q.pos)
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
		return src.kind == kindFunc || src.kind == kindScrollView || src.kind == kindVirtualScroll || src.kind == kindCanvas || src.kind == kindPinnedRow || src.kind == kindLayoutBuilder
	}
	return c.hasSlotIndex ||
		c.flowPath != 0 ||
		c.hasKey ||
		c.globalKey.Valid() ||
		c.inEachRow ||
		c.eachRowKey != "" ||
		c.eachRowScopePos != 0 ||
		c.virtualRowKind != vRowNone ||
		c.virtualRowIdx != 0 ||
		c.virtualRowKey != "" ||
		c.ref != nil ||
		c.comp != nil ||
		src.kind == kindFunc ||
		c.canvas != nil ||
		c.paintBindings != nil ||
		src.kind == kindCanvas ||
		c.boundary != nil ||
		c.overlay != nil ||
		src.kind == kindOverlay ||
		c.layoutBuilder != nil ||
		src.kind == kindLayoutBuilder ||
		c.overflow != nil ||
		src.kind == kindOverflowRow ||
		c.eachMap != nil ||
		c.roving != nil ||
		c.editable != nil ||
		c.textLink != nil ||
		src.kind == kindTextLink ||
		c.styleChain.s0 != nil ||
		c.theme != nil ||
		c.dynStyle != nil ||
		c.anim != nil ||
		c.scroll != nil ||
		src.kind == kindScrollView ||
		c.virtual != nil ||
		src.kind == kindVirtualScroll ||
		c.pinnedRow != nil ||
		src.kind == kindPinnedRow
}

type preFrameSelState uint8

const (
	preSelAbsent preFrameSelState = iota
	preSelKnown
	preSelUnmappable
)

type verifyPreSemBaseline struct {
	hasBaseline   bool
	preSemRev     uint64
	preSemHash    uint64
	preSelHash    uint64
	preSelState   preFrameSelState
	refPreSelHash uint64
}

func mapOptionalNodeID(id NodeID, idMap map[NodeID]NodeID) NodeID {
	if !id.Valid() || idMap == nil {
		return 0
	}
	return idMap[id]
}

func mapNodeIDSlice(ids []NodeID, idMap map[NodeID]NodeID) []NodeID {
	if len(ids) == 0 {
		return nil
	}
	out := make([]NodeID, len(ids))
	for i, id := range ids {
		out[i] = mapOptionalNodeID(id, idMap)
	}
	return out
}

func canMapSemanticSelectionToRef(src *semanticTextSelection, idMap map[NodeID]NodeID) bool {
	if src == nil {
		return true
	}
	if _, ok := idMap[src.scopeNodeID]; !ok {
		return false
	}
	if _, ok := idMap[src.anchor.NodeID]; !ok {
		return false
	}
	if _, ok := idMap[src.focus.NodeID]; !ok {
		return false
	}
	for i := range src.segments {
		if _, ok := idMap[src.segments[i].NodeID]; !ok {
			return false
		}
	}
	return true
}

func clonePreFrameFocusSnapshot(src preFrameFocusSnapshot) preFrameFocusSnapshot {
	dst := src
	dst.tabOrder = slices.Clone(src.tabOrder)
	dst.prevFocusOverlays = slices.Clone(src.prevFocusOverlays)
	dst.prevFocusedDelegates = slices.Clone(src.prevFocusedDelegates)
	dst.rovingScopes = slices.Clone(src.rovingScopes)
	for i, scope := range src.rovingScopes {
		dst.rovingScopes[i].items = slices.Clone(scope.items)
	}
	return dst
}

func cloneFocusSettlementInput(src focusSettlementInput) focusSettlementInput {
	dst := src
	dst.overlayStack = slices.Clone(src.overlayStack)
	dst.snap = clonePreFrameFocusSnapshot(src.snap)
	return dst
}

func mapFocusSettlementInput(src focusSettlementInput, idMap map[NodeID]NodeID) focusSettlementInput {
	dst := cloneFocusSettlementInput(src)
	dst.startFocus = mapOptionalNodeID(src.startFocus, idMap)
	if dst.pending.kind == focusIntentNode {
		dst.pending.nodeID = mapOptionalNodeID(src.pending.nodeID, idMap)
	}
	for i := range dst.overlayStack {
		dst.overlayStack[i].overlayID = mapOptionalNodeID(src.overlayStack[i].overlayID, idMap)
		dst.overlayStack[i].returnFocus = mapOptionalNodeID(src.overlayStack[i].returnFocus, idMap)
		dst.overlayStack[i].triggerRovingGroup = mapOptionalNodeID(src.overlayStack[i].triggerRovingGroup, idMap)
	}
	dst.snap.tabOrder = mapNodeIDSlice(src.snap.tabOrder, idMap)
	dst.snap.prevFocusOverlays = mapNodeIDSlice(src.snap.prevFocusOverlays, idMap)
	for i := range dst.snap.prevFocusedDelegates {
		dst.snap.prevFocusedDelegates[i].id = mapOptionalNodeID(src.snap.prevFocusedDelegates[i].id, idMap)
	}
	dst.snap.tabAnchor = mapOptionalNodeID(src.snap.tabAnchor, idMap)
	dst.snap.prevActiveModalID = mapOptionalNodeID(src.snap.prevActiveModalID, idMap)
	dst.snap.prevFocusedID = mapOptionalNodeID(src.snap.prevFocusedID, idMap)
	dst.snap.focusedRestoreGroup = mapOptionalNodeID(src.snap.focusedRestoreGroup, idMap)
	for i := range dst.snap.rovingScopes {
		dst.snap.rovingScopes[i].groupID = mapOptionalNodeID(src.snap.rovingScopes[i].groupID, idMap)
		dst.snap.rovingScopes[i].items = mapNodeIDSlice(src.snap.rovingScopes[i].items, idMap)
		dst.snap.rovingScopes[i].lostSlot = mapOptionalNodeID(src.snap.rovingScopes[i].lostSlot, idMap)
	}
	return dst
}

func freezeOracleSelectionAndFocusBaselines(mainTree, refTree *treeStore, idMap map[NodeID]NodeID) {
	if mainTree == nil || refTree == nil {
		return
	}
	if w := mainTree.win; w != nil {
		if w.textSel.active {
			refTree.verifyTextSel = frameTextSelectionInput{
				active:  true,
				scopeID: mapOptionalNodeID(w.textSel.scopeID, idMap),
				anchor: readOnlySelectionPoint{
					nodeID:  mapOptionalNodeID(w.textSel.anchor.nodeID, idMap),
					offset:  w.textSel.anchor.offset,
					text:    w.textSel.anchor.text,
					embedFP: w.textSel.anchor.embedFP,
				},
				focus: readOnlySelectionPoint{
					nodeID:  mapOptionalNodeID(w.textSel.focus.nodeID, idMap),
					offset:  w.textSel.focus.offset,
					text:    w.textSel.focus.text,
					embedFP: w.textSel.focus.embedFP,
				},
				strictMidIDs:  mapNodeIDSlice(w.textSel.strictMidIDs, idMap),
				strictMidHash: w.textSel.strictMidHash,
			}
		}
		srcSnap := &w.focus.snap
		var tmpSnap preFrameFocusSnapshot
		if !srcSnap.hasSnapshot {
			fillPreFrameFocusSnapshot(w, mainTree, &tmpSnap)
			srcSnap = &tmpSnap
		}
		mainInput := cloneFocusSettlementInput(focusSettlementInput{
			startFocus:        w.focus.nodeID,
			startVisible:      w.focus.focusVisible,
			lastInputKeyboard: w.focus.lastInputKeyboard,
			pending:           w.focus.pending,
			overlayStack:      w.focus.overlayStack,
			snap:              *srcSnap,
		})
		refTree.verifyMainFocusInput = mainInput
		refTree.verifyFocusInput = mapFocusSettlementInput(mainInput, idMap)
		refTree.verifyHasFocusInput = true
	}
	if mainTree.sem.tree != nil {
		base := verifyPreSemBaseline{
			hasBaseline: true,
			preSemRev:   mainTree.sem.rev,
			preSemHash:  mainTree.sem.semHash,
			preSelHash:  mainTree.sem.lastSelHash,
		}
		if mainTree.sem.tree.textSelection == nil {
			base.preSelState = preSelAbsent
		} else if canMapSemanticSelectionToRef(mainTree.sem.tree.textSelection, idMap) {
			base.preSelState = preSelKnown
			base.refPreSelHash = mainTree.sem.lastSelHash
		} else {
			base.preSelState = preSelUnmappable
			base.refPreSelHash = mainTree.sem.lastSelHash
		}
		refTree.verifyPreSem = base
	}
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
	refTree.verifyWindowActive = mainTree.win == nil || mainTree.win.active
	refTree.verifyInsets = mainTree.win.currentWindowInsets()
	refTree.verifyMotionMode = effectiveMotionMode(mainTree.app, mainTree.win)
	refTree.verifyNoAnimClock = !windowHasAnimationClock(mainTree.win)
	refTree.verifyMotionEpoch = effectiveMotionEpoch(mainTree.app)
	refTree.verifyScale = mainTree.win.Scale()
	refTree.windowDir = mainTree.windowDir
	refTree.allowDuplicateIDs = mainTree.allowDuplicateIDs
	refTree.nextOverlayOpenSeq = mainTree.nextOverlayOpenSeq
	refTree.presentedScale = mainTree.presentedScale
	refTree.presented.appTheme = mainTree.presented.appTheme
	refTree.presented.pendingSync = mainTree.presented.pendingSync
	refTree.verifyScrollbarAutoHide = treeScrollbarAutoHide(mainTree)
	mainRoot := mainTree.rootNode()
	if mainRoot == nil {
		freezeOracleSelectionAndFocusBaselines(mainTree, refTree, nil)
		return refTree
	}
	idMap := make(map[NodeID]NodeID)
	type gkPair struct {
		hostID NodeID
		key    GlobalKey
		dstID  NodeID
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
	var virtualPairs []struct {
		src *RenderNode
		dst *RenderNode
	}
	var pinnedPairs []struct {
		src *RenderNode
		dst *RenderNode
	}
	var cloneNode func(src, parent *RenderNode, insideLB bool) *RenderNode
	var retained *retainedLBCloner
	if mainTree.layoutBuilderCount > 0 {
		retained = newRetainedLBCloner(mainTree, refTree)
	}
	cloneNode = func(src, parent *RenderNode, insideLB bool) *RenderNode {
		if src == nil || src.flags&flagDead != 0 {
			return nil
		}
		dst := refTree.arena.alloc()
		dst.parentPtr = parent
		dst.kind = src.kind
		if src.kind == kindOverlay {
			refTree.overlayHostCount++
		}
		if src.kind == kindVirtualScroll {
			refTree.virtualScrollCount++
		}
		if src.kind == kindLayoutBuilder {
			refTree.layoutBuilderCount++
		}
		if src.kind == kindEditableText {
			refTree.editableNodeCount++
		}
		if src.kind == kindTextLink {
			refTree.textLinkCount++
		}
		if src.kind == kindOverflowRow {
			refTree.overflowRowIDs = append(refTree.overflowRowIDs, dst.id)
		}
		if src.kind == kindPinnedRow {
			refTree.pinnedRowIDs = append(refTree.pinnedRowIDs, dst.id)
		}
		dst.prevBounds = src.prevBounds
		dst.declaredStyle = src.declaredStyle
		if insideLB {
			dst.flags = src.flags & (flagMounted | oraclePreservedFlags | oracleRetainedLBReconcileFlags)
			dst.dirty = src.dirty & (dirtyReconcile | subDirtyReconcile)
		} else {
			dst.flags = src.flags & (flagMounted | oraclePreservedFlags)
		}
		dst.setEffectiveLayoutDir(src.effectiveLayoutDir())
		idMap[src.id] = dst.id
		if needsPreFrameCold(src) || (retained != nil && src.cold != nil && (insideLB || len(src.cold.envScopes) > 0)) {
			clonePreFrameCold(refTree, src, dst)
			if insideLB && src.cold != nil {
				cloneRetainedLBDescendantCold(src.cold, dst.ensureCold())
			}
			if retained != nil && src.cold != nil {
				retained.cloneProviders(src.cold, dst.cold)
				if insideLB || src.kind == kindLayoutBuilder {
					retained.addSubscriber(src, dst)
				}
			}
			if src.cold != nil && src.cold.globalKey.Valid() {
				gkPairs = append(gkPairs, gkPair{
					hostID: nodeDeferredHostID(src),
					key:    src.cold.globalKey,
					dstID:  dst.id,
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
			if src.cold != nil && src.cold.virtual != nil {
				virtualPairs = append(virtualPairs, struct {
					src *RenderNode
					dst *RenderNode
				}{src: src, dst: dst})
			}
			if src.cold != nil && src.cold.pinnedRow != nil {
				pinnedPairs = append(pinnedPairs, struct {
					src *RenderNode
					dst *RenderNode
				}{src: src, dst: dst})
			}
		}
		if len(src.children) > 0 {
			childInsideLB := insideLB || src.kind == kindLayoutBuilder
			dst.children = make([]*RenderNode, 0, len(src.children))
			for _, ch := range src.children {
				if cloned := cloneNode(ch, dst, childInsideLB); cloned != nil {
					dst.children = append(dst.children, cloned)
				}
			}
		}
		return dst
	}
	refRoot := cloneNode(mainRoot, nil, false)
	if refRoot == nil {
		freezeOracleSelectionAndFocusBaselines(mainTree, refTree, idMap)
		return refTree
	}
	if retained != nil {
		retained.subscribe()
	}
	if refTree.layoutBuilderCount > 0 {
		refTree.ids.dirty = true
	}
	refTree.root = refRoot.id
	refTree.verifyMainToRef = idMap
	revMap := make(map[NodeID]NodeID, len(idMap))
	for mainID, refID := range idMap {
		revMap[refID] = mainID
	}
	refTree.verifyRefToMain = revMap
	if mainTree.win != nil {
		if fid := mainTree.win.focus.nodeID; fid.Valid() {
			refTree.verifyFocusNodeID = idMap[fid]
		}
		if h := mainTree.win.scroll.hover; h.target.nodeID.Valid() {
			if rid, ok := idMap[h.target.nodeID]; ok {
				h.target.nodeID = rid
				refTree.verifyScrollbarHover = h
			}
		}
		if d := mainTree.win.scroll.drag; d.active() {
			if rid, ok := idMap[d.target.nodeID]; ok {
				d.target.nodeID = rid
				refTree.verifyScrollbarDrag = d
			}
		}
		if preID := mainTree.win.scroll.preInterruptTarget; preID.Valid() {
			refTree.verifyPreInterruptTarget = idMap[preID]
		}
		if c := &mainTree.win.ime.comp; c.active {
			if rid, ok := idMap[c.nodeID]; ok {
				multi := false
				if srcN := mainTree.arena.resolve(c.nodeID); srcN != nil && srcN.cold != nil && srcN.cold.editable != nil {
					multi = srcN.cold.editable.effectiveMultiLine()
				}
				refTree.verifyIME = verifyIMESnapshot{
					active:       true,
					nodeID:       rid,
					statePtr:     c.statePtr,
					text:         c.text,
					selStart:     c.selStart,
					selEnd:       c.selEnd,
					hasSelection: c.hasSelection,
					multiline:    multi,
					rev:          c.rev,
					clauses:      slices.Clone(c.clauses()),
				}
			}
		}
	}
	for _, gp := range gkPairs {
		var dstHostID NodeID
		if gp.hostID != 0 {
			dstHostID = idMap[gp.hostID]
		}
		refTree.globalKeys[scopedGlobalKey{hostID: dstHostID, key: gp.key}] = gp.dstID
	}
	if len(mainTree.focusWithinChain) > 0 {
		refTree.focusWithinChain = make([]NodeID, 0, len(mainTree.focusWithinChain))
		for _, mid := range mainTree.focusWithinChain {
			if rid, ok := idMap[mid]; ok {
				refTree.focusWithinChain = append(refTree.focusWithinChain, rid)
			}
		}
	}
	if len(mainTree.overlays) > 0 {
		refTree.overlays = make([]NodeID, 0, len(mainTree.overlays))
		for _, mid := range mainTree.overlays {
			if rid, ok := idMap[mid]; ok {
				refTree.overlays = append(refTree.overlays, rid)
			}
		}
	}
	if len(mainTree.overlayPlacedOrder) > 0 {
		refTree.overlayPlacedOrder = make([]NodeID, 0, len(mainTree.overlayPlacedOrder))
		for _, mid := range mainTree.overlayPlacedOrder {
			if rid, ok := idMap[mid]; ok {
				refTree.overlayPlacedOrder = append(refTree.overlayPlacedOrder, rid)
			}
		}
	}
	if mainTree.activeModalID != 0 {
		refTree.activeModalID = idMap[mainTree.activeModalID]
	}
	if len(mainTree.refs) > 0 {
		refTree.refs = make(map[*Ref]NodeID, len(mainTree.refs))
		for r, mid := range mainTree.refs {
			if rid, ok := idMap[mid]; ok {
				refTree.refs[r] = rid
			}
		}
	}
	if len(mainTree.textFieldHosts) > 0 {
		refTree.textFieldHosts = make(map[*TextFieldState]textFieldHostEntry, len(mainTree.textFieldHosts))
		for st, entry := range mainTree.textFieldHosts {
			if rid, ok := idMap[entry.nodeID]; ok {
				refTree.textFieldHosts[st] = textFieldHostEntry{nodeID: rid}
			}
		}
	}
	if len(mainTree.scrollControllers) > 0 {
		refTree.scrollControllers = make(map[*ScrollController]NodeID, len(mainTree.scrollControllers))
		for c, mid := range mainTree.scrollControllers {
			if rid, ok := idMap[mid]; ok {
				refTree.scrollControllers[c] = rid
			}
		}
	}
	if len(mainTree.overflowStates) > 0 {
		refTree.overflowStates = make(map[*OverflowState]NodeID, len(mainTree.overflowStates))
		for state, mid := range mainTree.overflowStates {
			if rid, ok := idMap[mid]; ok {
				refTree.overflowStates[state] = rid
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
		srcOv := pair.src.cold.overlay
		dstOv := pair.dst.cold.overlay
		if srcOv.anchorHostOverlay != 0 {
			dstOv.anchorHostOverlay = idMap[srcOv.anchorHostOverlay]
		}
		if srcOv.ownerModalID != 0 {
			dstOv.ownerModalID = idMap[srcOv.ownerModalID]
		}
		if srcOv.faultCloseID != 0 {
			dstOv.faultCloseID = idMap[srcOv.faultCloseID]
		}
	}
	var rowSubMap map[*nodeSubscriber]*nodeSubscriber
	for _, pair := range virtualPairs {
		cloneVirtualMountedRows(refTree, pair.src.cold.virtual, pair.dst, idMap, &rowSubMap)
	}
	for _, pair := range pinnedPairs {
		remapClonedPinnedRow(pair.src.cold.pinnedRow, pair.dst.cold.pinnedRow, idMap)
	}
	if len(mainTree.migratedPrevOps) > 0 {
		refTree.migratedPrevOps = cloneMigratedPrevOps(mainTree.migratedPrevOps, idMap)
	}
	freezeOracleSelectionAndFocusBaselines(mainTree, refTree, idMap)
	if len(mainTree.presented.prevMap) > 0 {
		refTree.presented.prevMap = make(map[NodeID]presentedStylePrev, len(mainTree.presented.prevMap))
		for mid := range mainTree.presented.prevMap {
			if rid, ok := idMap[mid]; ok {
				refTree.presented.prevMap[rid] = mainTree.presented.prevMap[mid]
			}
		}
	}
	clonePreFrameAnimState(&mainTree.anim, &refTree.anim, idMap, rowSubMap)
	return refTree
}

func cloneVirtualMountedRows(refTree *treeStore, sv *virtualScrollCold, dst *RenderNode, idMap map[NodeID]NodeID, rowSubMap *map[*nodeSubscriber]*nodeSubscriber) {
	if sv == nil || len(sv.mountedRows) == 0 || dst == nil || dst.cold == nil || dst.cold.virtual == nil {
		return
	}
	dv := dst.cold.virtual
	dv.mountedRows = make([]virtualRowEntry, 0, len(sv.mountedRows))
	for _, entry := range sv.mountedRows {
		rid, ok := idMap[entry.nodeID]
		if !ok {
			continue
		}
		var clonedSub *nodeSubscriber
		if entry.rowSub != nil {
			clonedSub = &nodeSubscriber{
				tree:   refTree,
				nodeID: dst.id,
				kind:   subVirtualRow,
				state:  computedDirty,
			}
			if rowSubMap != nil {
				if *rowSubMap == nil {
					*rowSubMap = make(map[*nodeSubscriber]*nodeSubscriber, len(sv.mountedRows))
				}
				(*rowSubMap)[entry.rowSub] = clonedSub
			}
		}
		dv.mountedRows = append(dv.mountedRows, virtualRowEntry{
			index:             entry.index,
			rowKind:           entry.rowKind,
			hasLayoutBox:      entry.hasLayoutBox,
			readScrollOffset:  entry.readScrollOffset,
			rowKey:            entry.rowKey,
			nodeID:            rid,
			rowSub:            clonedSub,
			lastLayoutW:       entry.lastLayoutW,
			lastLayoutH:       entry.lastLayoutH,
			lastPlacedX:       entry.lastPlacedX,
			lastPlacedY:       entry.lastPlacedY,
			builtScrollOffset: entry.builtScrollOffset,
		})
	}
}

// retainedLBCloner carries the provider side of retained LayoutBuilder content into
// the reference tree. A builder that runs no Path this frame keeps descendants built
// in an earlier frame, so a provider changing above them must leave the same pending
// reconcile work in both trees. The reference tree derives that work itself, which
// takes the previous provider values and the subscriptions to them. Providers outside
// any builder count too, because retained content reads them as well.
type retainedLBCloner struct {
	refTree *treeStore
	envs    map[*envScope]*envScope
	deps    map[*sourceCore]*sourceCore
	subs    []retainedLBSub
}

type retainedLBSub struct {
	src, dst *nodeSubscriber
}

func newRetainedLBCloner(mainTree, refTree *treeStore) *retainedLBCloner {
	c := &retainedLBCloner{
		refTree: refTree,
		envs:    make(map[*envScope]*envScope),
		deps:    map[*sourceCore]*sourceCore{mainTree.themeDep: refTree.themeDep},
	}
	for keyID, dep := range mainTree.defaultEnvDeps {
		c.cloneDefaultDep(keyID, dep)
	}
	c.cloneDefaultDep(controlSizeEnvKey.id, refTree.app.ensureControlSizeDep())
	c.cloneDefaultDep(componentStylesEnvKey.id, refTree.app.ensureComponentStylesDep())
	return c
}

func (c *retainedLBCloner) cloneDefaultDep(keyID uint32, dep *sourceCore) {
	if dep == nil {
		return
	}
	refDep := &sourceCore{ownerApp: c.refTree.app}
	c.refTree.defaultEnvDeps[keyID] = refDep
	c.deps[dep] = refDep
}

func (c *retainedLBCloner) cloneProviders(sc, dc *nodeCold) {
	if sc.theme != nil && sc.theme.dep != nil {
		c.deps[sc.theme.dep] = dc.theme.dep
	}
	dc.envScopes = slices.Clone(sc.envScopes)
	for i := range dc.envScopes {
		dc.envScopes[i].scope = c.cloneEnvScope(sc.envScopes[i].scope)
	}
}

// cloneEnvScope returns the isolated copy of src, cloning ancestors first.
func (c *retainedLBCloner) cloneEnvScope(src *envScope) *envScope {
	if src == nil {
		return nil
	}
	if cloned, ok := c.envs[src]; ok {
		return cloned
	}
	cloned := &envScope{
		parent: c.cloneEnvScope(src.parent),
		keyID:  src.keyID,
		val:    src.val,
	}
	if src.dep != nil {
		cloned.dep = &sourceCore{ownerApp: c.refTree.app}
		c.deps[src.dep] = cloned.dep
	}
	c.envs[src] = cloned
	return cloned
}

// addSubscriber queues a builder or retained node for subscribe. A builder also brings
// the trigger or Path 2 that an earlier frame left waiting. Its runs replay from the
// tape, but a frame can stop before it reaches the builder, and then the work waits on.
func (c *retainedLBCloner) addSubscriber(src, dst *RenderNode) {
	if src.cold.buildSub != nil {
		c.subs = append(c.subs, retainedLBSub{src: src.cold.buildSub, dst: dst.cold.buildSub})
	}
	if src.kind == kindLayoutBuilder {
		waiting := src.dirty & dirtyPostLayout
		if dst.cold.layoutBuilder.subReconcileDirty {
			waiting |= subDirtyPostLayout
		}
		c.refTree.markDirty(dst, waiting)
	}
}

// subscribe connects retained nodes to the reference tree's own copies of the
// provider dependencies they read. Shared sources stay untouched: their changes
// happen before the frame and arrive through the cloned dirty bits.
func (c *retainedLBCloner) subscribe() {
	for _, sub := range c.subs {
		for _, rec := range sub.src.deps {
			if dep, ok := rec.dep.(*sourceCore); ok && c.deps[dep] != nil {
				refDep := c.deps[dep]
				refDep.depSubscribe(sub.dst)
				sub.dst.deps = append(sub.dst.deps, depRecord{dep: refDep, version: refDep.version})
			}
		}
	}
}

// cloneRetainedTextCold copies text semantics without layout caches or mutable
// backing arrays shared with the main tree.
func cloneRetainedTextCold(src *textCold) *textCold {
	dst := &textCold{
		content:        src.content,
		fontSize:       src.fontSize,
		lineHeight:     src.lineHeight,
		weight:         src.weight,
		color:          src.color,
		underline:      src.underline,
		textAlign:      src.textAlign,
		maxLines:       src.maxLines,
		truncate:       src.truncate,
		overflowWrap:   src.overflowWrap,
		lang:           src.lang,
		family:         src.family,
		redacted:       src.redacted,
		textScaleFixed: src.textScaleFixed,
	}
	if src.rich != nil {
		rich := *src.rich
		rich.spans = slices.Clone(src.rich.spans)
		rich.resolved = slices.Clone(src.rich.resolved)
		rich.inlineSemantics = slices.Clone(src.rich.inlineSemantics)
		rich.runsScratch = nil
		dst.rich = &rich
	}
	return dst
}

func cloneRetainedLBDescendantCold(sc, dc *nodeCold) {
	dc.explicitID = sc.explicitID
	dc.scopeIDs = slices.Clone(sc.scopeIDs)
	dc.styleChain = styleChain{s0: sc.styleChain.s0, s1: sc.styleChain.s1}
	if sc.styleChain.more != nil {
		moreCopy := slices.Clone(*sc.styleChain.more)
		dc.styleChain.more = &moreCopy
	}
	if sc.paintBindings != nil {
		cp := *sc.paintBindings
		dc.paintBindings = &cp
	}
	dc.buildFn = sc.buildFn
	if sc.text != nil {
		dc.text = cloneRetainedTextCold(sc.text)
	}
	if sc.interact != nil {
		cp := *sc.interact
		if cp.extDnd != nil {
			extDnd := *cp.extDnd
			cp.extDnd = &extDnd
		}
		dc.interact = &cp
	}
	if sc.semantics != nil {
		dc.semantics = &semanticsCold{spec: sc.semantics.spec}
	}
	if sc.observer != nil {
		dc.observer = &observerCold{
			onSizeChange: sc.observer.onSizeChange,
			onVisibility: sc.observer.onVisibility,
			visOpts:      sc.observer.visOpts,
			hasVis:       sc.observer.hasVis,
			visValid:     sc.observer.visValid,
		}
	}
	if sc.editable != nil && dc.editable != nil {
		dc.editable.spec = sc.editable.spec
		dc.editable.preferredX = sc.editable.preferredX
	}
	if sc.textLink != nil && dc.textLink != nil {
		dc.textLink.label = sc.textLink.label
		dc.textLink.href = sc.textLink.href
	}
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
		dc.virtualRowKind = sc.virtualRowKind
		dc.virtualRowIdx = sc.virtualRowIdx
		dc.virtualRowKey = sc.virtualRowKey
		dc.ref = sc.ref
		dc.styleChain = sc.styleChain
		if sc.paintBindings != nil {
			cp := *sc.paintBindings
			dc.paintBindings = &cp
		}
		if sc.theme != nil {
			var clonedDep *sourceCore
			if sc.theme.dep != nil {
				clonedDep = &sourceCore{ownerApp: refTree.app}
			}
			dc.theme = &themeScopeCold{
				override:          sc.theme.override,
				presentedOverride: sc.theme.presentedOverride,
				dep:               clonedDep,
			}
		}
		if sc.dynStyle != nil {
			dc.dynStyle = &dynamicStyleCold{
				resolved:         sc.dynStyle.resolved,
				hasResolved:      sc.dynStyle.hasResolved,
				hasEffOverride:   sc.dynStyle.hasEffOverride,
				effScale:         sc.dynStyle.effScale,
				effRotation:      sc.dynStyle.effRotation,
				lastRawTextColor: sc.dynStyle.lastRawTextColor,
				hasRawTextColor:  sc.dynStyle.hasRawTextColor,
				lastStateFlags:   sc.dynStyle.lastStateFlags,
			}
		}
		if sc.anim != nil {
			cp := *sc.anim
			dc.anim = &cp
		}
		if sc.roving != nil {
			dc.roving = &rovingCold{opts: sc.roving.opts}
		}
		if sc.overflow != nil {
			dc.overflow = &overflowCold{
				state:      sc.overflow.state,
				alwaysShow: sc.overflow.alwaysShow,
				slots:      slices.Clone(sc.overflow.slots),
			}
		}
		if sc.editable != nil {
			var preeditCopy *editablePreeditLayout
			if sc.editable.preedit != nil {
				preeditCopy = &editablePreeditLayout{
					baseRev:          sc.editable.preedit.baseRev,
					baseSel:          sc.editable.preedit.baseSel,
					committedScrollX: sc.editable.preedit.committedScrollX,
					frameScrollX:     sc.editable.preedit.committedScrollX,
				}
			}
			dc.editable = &editableCold{
				state: sc.editable.state,
				spec: EditableTextSpec{
					LineLimits: sc.editable.spec.LineLimits, Placeholder: sc.editable.spec.Placeholder, Controlled: sc.editable.spec.Controlled,
					Secure: sc.editable.spec.Secure, RevealText: sc.editable.spec.RevealText,
				},
				controlledTracked: sc.editable.controlledTracked,
				controlledState:   sc.editable.controlledState,
				lastControlled:    sc.editable.lastControlled,
				proj:              sc.editable.proj,
				strictBase:        sc.editable.strictBase,
				declaredSecure:    sc.editable.declaredSecure,
				publishedSecure:   sc.editable.publishedSecure,
				obscured:          sc.editable.obscured,
				secureGen:         sc.editable.secureGen,
				fontSize:          sc.editable.fontSize,
				lineHeight:        sc.editable.lineHeight,
				weight:            sc.editable.weight,
				textAlign:         sc.editable.textAlign,
				lang:              sc.editable.lang,
				family:            sc.editable.family,
				redacted:          sc.editable.redacted,
				textScaleFixed:    sc.editable.textScaleFixed,
				preedit:           preeditCopy,
				committedScrollX:  sc.editable.committedScrollX,
				frameScrollX:      sc.editable.committedScrollX,
				preferredX:        sc.editable.preferredX,
			}
			dc.editable.strictBase.baseUndo = slices.Clone(sc.editable.strictBase.baseUndo)
			dc.editable.strictBase.baseRedo = slices.Clone(sc.editable.strictBase.baseRedo)
		}
		if sc.textLink != nil {
			dc.textLink = &textLinkCold{
				spanIndex: sc.textLink.spanIndex,
				linkIndex: sc.textLink.linkIndex,
			}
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
				build:       sc.boundary.build,
				fallback:    sc.boundary.fallback,
				onError:     sc.boundary.onError,
			}
			dc.buildSub = &nodeSubscriber{
				tree:   refTree,
				nodeID: dst.id,
				state:  computedDirty,
			}
		}
		if sc.overlay != nil {
			dc.overlay = &overlayCold{
				state:                          sc.overlay.state,
				ovDirty:                        sc.overlay.ovDirty,
				spec:                           sc.overlay.spec,
				hasPresentedInheritedTextColor: sc.overlay.hasPresentedInheritedTextColor,
				presentedInheritedTextColor:    sc.overlay.presentedInheritedTextColor,
				presentedTheme:                 sc.overlay.presentedTheme,
				placed:                         sc.overlay.placed,
				flippedHorizontal:              sc.overlay.flippedHorizontal,
				flippedVertical:                sc.overlay.flippedVertical,
				pendingParentMigrated:          sc.overlay.pendingParentMigrated,
				openSeq:                        sc.overlay.openSeq,
				modalRank:                      sc.overlay.modalRank,
				faultActive:                    sc.overlay.faultActive,
				faultDismiss:                   sc.overlay.faultDismiss,
				lastAnchorDir:                  sc.overlay.lastAnchorDir,
				lastInheritBesideFlip:          sc.overlay.lastInheritBesideFlip,
				hiddenDismiss:                  sc.overlay.hiddenDismiss,
				hiddenDismissKey:               sc.overlay.hiddenDismissKey,
				dismissTicket:                  cloneOverlayDismissTicket(sc.overlay.dismissTicket),
			}
			dc.buildSub = &nodeSubscriber{
				tree:   refTree,
				nodeID: dst.id,
				state:  computedDirty,
			}
		}
		if sc.layoutBuilder != nil {
			dc.layoutBuilder = &layoutBuilderCold{
				buildFn:               sc.layoutBuilder.buildFn,
				needsBuild:            sc.layoutBuilder.needsBuild,
				subReconcileDirty:     sc.layoutBuilder.subReconcileDirty,
				lastConstraints:       sc.layoutBuilder.lastConstraints,
				hasBuilt:              sc.layoutBuilder.hasBuilt,
				pendingParentMigrated: sc.layoutBuilder.pendingParentMigrated,
				childStyleCtx:         sc.layoutBuilder.childStyleCtx,
				hasChildStyleCtx:      sc.layoutBuilder.hasChildStyleCtx,
				lastFrameBlocked:      sc.layoutBuilder.lastFrameBlocked,
				blockedConstraints:    sc.layoutBuilder.blockedConstraints,
				lastDiagCode:          sc.layoutBuilder.lastDiagCode,
			}
			dc.buildSub = &nodeSubscriber{tree: refTree, nodeID: dst.id, kind: subPostLayout, state: computedClean}
		}
		if sc.scroll != nil {
			src := sc.scroll
			dc.scroll = &scrollCold{
				controller:           src.controller,
				onScroll:             src.onScroll,
				axis:                 src.axis,
				chain:                src.chain,
				scrollbarX:           src.scrollbarX,
				scrollbarY:           src.scrollbarY,
				stickToBottom:        src.stickToBottom,
				contentLayoutID:      invalidLayoutID,
				offset:               src.offset,
				min:                  src.min,
				max:                  src.max,
				viewport:             src.viewport,
				contentSize:          src.contentSize,
				canScrollX:           src.canScrollX,
				canScrollY:           src.canScrollY,
				hasPrevMax:           src.hasPrevMax,
				prevMaxY:             src.prevMaxY,
				prevOffset:           src.prevOffset,
				prevScale:            src.prevScale,
				hasPrevOffset:        src.hasPrevOffset,
				scrollbar:            src.scrollbar,
				scrollbarRelease:     src.scrollbarRelease,
				flashPending:         src.flashPending,
				flashAcceptedAt:      src.flashAcceptedAt,
				lastPaintedOffset:    src.lastPaintedOffset,
				hasLastPaintedOffset: src.hasLastPaintedOffset,
			}
		}
		if sc.virtual != nil {
			sv := sc.virtual
			dc.virtual = &virtualScrollCold{
				itemCount:         sv.itemCount,
				itemExtent:        sv.itemExtent,
				itemExtentAt:      sv.itemExtentAt,
				dataVersion:       sv.dataVersion,
				overscan:          sv.overscan,
				itemKey:           sv.itemKey,
				buildItem:         sv.buildItem,
				pinFocused:        sv.pinFocused,
				rawAxisInvalid:    sv.rawAxisInvalid,
				extents:           cloneBlockedExtentIndex(sv.extents),
				extentsValid:      sv.extentsValid,
				syncedMode:        sv.syncedMode,
				syncedItemCount:   sv.syncedItemCount,
				syncedDataVersion: sv.syncedDataVersion,
				windowStart:       sv.windowStart,
				windowEnd:         sv.windowEnd,
				pinnedTargetIdx:   sv.pinnedTargetIdx,
				pinnedFocusIdx:    sv.pinnedFocusIdx,
				specDirty:         sv.specDirty,
				inheritedCtx:      sv.inheritedCtx,
				hasInheritedCtx:   sv.hasInheritedCtx,
				pendingInhMask:    sv.pendingInhMask,
				placed:            sv.placed,
				hasPlacedWindow:   sv.hasPlacedWindow,
			}
		}
		if sc.pinnedRow != nil {
			cp := *sc.pinnedRow
			cp.prevProjection.ancExtra = nil
			cp.inDirtyPrev = false
			dc.pinnedRow = &cp
		}
	}
	if (src.kind == kindScrollView || src.kind == kindVirtualScroll) && dc.scroll == nil {
		dc.scroll = newScrollCold()
	}
	if src.kind == kindVirtualScroll && dc.virtual == nil {
		dc.virtual = newVirtualScrollCold()
	}
	if src.kind == kindPinnedRow && dc.pinnedRow == nil {
		dc.pinnedRow = &pinnedRowCold{}
	}
	if src.kind == kindLayoutBuilder && dc.layoutBuilder == nil {
		dc.layoutBuilder = &layoutBuilderCold{}
	}
	if src.kind == kindLayoutBuilder && dc.buildSub == nil {
		dc.buildSub = &nodeSubscriber{tree: refTree, nodeID: dst.id, kind: subPostLayout, state: computedClean}
	}
	if (src.kind == kindFunc || src.kind == kindOverlay) && dc.buildSub == nil {
		dc.buildSub = &nodeSubscriber{
			tree:   refTree,
			nodeID: dst.id,
			state:  computedDirty,
		}
	}
}

func cloneBlockedExtentIndex(src blockedExtentIndex) blockedExtentIndex {
	return blockedExtentIndex{
		extents:     slices.Clone(src.extents),
		blockPrefix: slices.Clone(src.blockPrefix),
		blockHasPos: slices.Clone(src.blockHasPos),
	}
}

func remapClonedPinnedRow(src, dst *pinnedRowCold, idMap map[NodeID]NodeID) {
	if src == nil || dst == nil {
		return
	}
	if src.sourceID != 0 {
		dst.sourceID = idMap[src.sourceID]
	}
	if src.prevProjection.sourceID != 0 {
		dst.prevProjection.sourceID = idMap[src.prevProjection.sourceID]
	}
	for idx := range int(src.prevProjection.ancCount) {
		if oldID := src.prevProjection.ancInline[idx]; oldID != 0 {
			dst.prevProjection.ancInline[idx] = idMap[oldID]
		}
	}
	if len(src.prevProjection.ancExtra) > 0 {
		dst.prevProjection.ancExtra = make([]NodeID, len(src.prevProjection.ancExtra))
		for idx, oldID := range src.prevProjection.ancExtra {
			if oldID != 0 {
				dst.prevProjection.ancExtra[idx] = idMap[oldID]
			}
		}
	}
}

func cloneMigratedPrevOps(src map[NodeID][]migratedPrevOp, idMap map[NodeID]NodeID) map[NodeID][]migratedPrevOp {
	dst := make(map[NodeID][]migratedPrevOp, len(src))
	for oldID, ops := range src {
		newID, ok := idMap[oldID]
		if !ok {
			continue
		}
		cp := make([]migratedPrevOp, len(ops))
		copy(cp, ops)
		dst[newID] = cp
	}
	return dst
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

func seedVerifyScrollbarState(refPipe *framePipeline, scrollbarNow time.Time) {
	sb := &refPipe.scrollbar
	sb.verifyScrollbarNow = scrollbarNow
	sb.hasVerifyScrollbarNow = true
	if sb.drawableAxes == nil {
		sb.drawableAxes = make(map[NodeID]uint8)
	} else {
		clear(sb.drawableAxes)
	}
	sb.pendingFlashScrollIDs = sb.pendingFlashScrollIDs[:0]
	sb.verifyPendingReleaseIDs = sb.verifyPendingReleaseIDs[:0]
	if refPipe.tree == nil {
		return
	}
	var walk func(n *RenderNode)
	walk = func(n *RenderNode) {
		if n == nil || n.flags&flagDead != 0 {
			return
		}
		if sc := n.scrollCold(); sc != nil {
			var mask uint8
			if sc.scrollbar[scrollbarHorizontal].wasDrawable {
				mask |= 1 << uint8(scrollbarHorizontal)
			}
			if sc.scrollbar[scrollbarVertical].wasDrawable {
				mask |= 1 << uint8(scrollbarVertical)
			}
			if mask != 0 {
				sb.drawableAxes[n.id] = mask
			}
			if sc.flashPending {
				sb.pendingFlashScrollIDs = append(sb.pendingFlashScrollIDs, n.id)
			}
			if sc.scrollbarRelease[scrollbarHorizontal].hasReleasedAt || sc.scrollbarRelease[scrollbarVertical].hasReleasedAt {
				sb.verifyPendingReleaseIDs = append(sb.verifyPendingReleaseIDs, n.id)
			}
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(refPipe.tree.rootNode())
}

// checkRetainedLBReconcileOwner enforces who owns reconcile work left at frame end:
// pending bits below a LayoutBuilder require subReconcileDirty on the nearest one,
// or nothing would ever run Path 2 for them. Overlay and VirtualScroll hosts schedule
// their own content, so the search restarts there.
func checkRetainedLBReconcileOwner(n, lbNode *RenderNode) error {
	if pending := n.dirty & (dirtyReconcile | subDirtyReconcile); pending != 0 && lbNode != nil && !lbNode.layoutBuilderCold().subReconcileDirty {
		return mismatchf("%s keeps reconcile bits %#x that its LayoutBuilder does not own", canonicalPathOfNode(n), uint64(pending))
	}
	switch {
	case n.isLayoutBuilder():
		lbNode = n
	case n.isLayerBoundaryHost():
		lbNode = nil
	}
	for _, ch := range n.children {
		if err := checkRetainedLBReconcileOwner(ch, lbNode); err != nil {
			return err
		}
	}
	return nil
}

func (p *framePipeline) verifyFrameAgainstOracle(
	rootEl Element,
	width, height, scale float32,
	now, scrollbarNow time.Time,
	refTree *treeStore,
	tape *verifyBuildTape,
	skipPaint bool,
) (err error) {
	return p.verifyFrameAgainstOracleWithScroll(rootEl, width, height, scale, now, scrollbarNow, refTree, tape, skipPaint, nil)
}

func (p *framePipeline) verifyFrameAgainstOracleWithScroll(
	rootEl Element,
	width, height, scale float32,
	now, scrollbarNow time.Time,
	refTree *treeStore,
	tape *verifyBuildTape,
	skipPaint bool,
	scrollBatch *scrollCmdBatch,
) (err error) {
	return p.verifyFrameAgainstOracleFull(rootEl, width, height, scale, now, scrollbarNow, refTree, tape, skipPaint, scrollBatch, nil, nil, false, p.pendingBindingsSync)
}

func (p *framePipeline) verifyFrameAgainstOracleFull(
	rootEl Element,
	width, height, scale float32,
	now, scrollbarNow time.Time,
	refTree *treeStore,
	tape *verifyBuildTape,
	skipPaint bool,
	scrollBatch *scrollCmdBatch,
	mainTruncatedIDs map[NodeID]struct{},
	mainResolvedSel *resolvedFrameTextSelection,
	idleVerify, hadPendingBindingsSync bool,
) (err error) {
	if p == nil || p.tree == nil || refTree == nil {
		return nil
	}
	if p.tree.layoutBuilderCount > 0 {
		if err := checkRetainedLBReconcileOwner(p.tree.rootNode(), nil); err != nil {
			return err
		}
	}
	app := p.tree.app
	scale = normalizeScale(scale)
	refTree.verifyScale = scale
	refPipe := newVerifyFramePipeline(refTree, p.fonts)
	refPipe.pendingBindingsSync = hadPendingBindingsSync
	seedVerifyScrollbarState(refPipe, scrollbarNow)
	refPipe.now = now
	refPipe.lb.frameEpoch = p.lb.frameEpoch
	if refPipe.lb.frameEpoch == 0 {
		refPipe.lb.frameEpoch = 1
	}
	refPipe.viewWidth = width
	refPipe.viewHeight = height
	refPipe.viewScale = scale
	refPipe.physWidth = p.physWidth
	refPipe.physHeight = p.physHeight
	refPipe.rootEl = rootEl

	replayTape := tape.cloneForReplay()
	vrc := &verifyReadContext{
		app:               app,
		now:               now,
		motionModeVal:     refTree.verifyMotionMode,
		motionEpochVal:    refTree.verifyMotionEpoch,
		hasMotionSnapshot: true,
		noAnimClock:       refTree.verifyNoAnimClock,
	}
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
				refPipe.rollbackStyleAnimTx(nil)
				refPipe.rollbackOverlayPublishTx()
				refTree.pruneDeadRefs()
				refTree.pruneDeadTextFieldHosts()
				refTree.pruneDeadScrollControllers()
				refTree.pruneOrphanObservers()
			}
		}()
		refPipe.beginStyleAnimTx()
		refPipe.beginOverlayPublishTx()
		refBaseCx := refTree.baseCx()
		refBaseCx.now = now
		st := refTree.runRootPhase1WithOracle(rootEl, refBaseCx, true, refPipe.enqueueBoundaryError, refPipe.oracle, false)
		if len(st.pendingUnmount) > 0 {
			refPipe.stageUnmountNodes(st.pendingUnmount)
			st.pendingUnmount = st.pendingUnmount[:0]
		}
		var oracleScroll scrollCmdBatch
		if scrollBatch != nil {
			oracleScroll = scrollBatch.cloneForOracle()
		}
		presentSt := presentRestartState{
			forceStyleAndLayout: true,
			forceSummary:        true,
			forceOverlays:       true,
			phase1Ran:           true,
			hadPhase1:           true,
			skipPaint:           skipPaint,
			width:               width,
			height:              height,
			scale:               scale,
			baseTheme:           refBaseCx.theme,
			baseDir:             refBaseCx.layoutDir,
			trackOracle:         true,
			scrollBatch:         oracleScroll,
		}
		presentSt.markLBReconciled(st.lbReconciled)
		presentSt.importPhase1Tombstones(st.seenGlobalKeys)
		refPipe.handleIndex.openFrame()
		refRoot := refPipe.runPresentStagesWithRestart(&presentSt)
		normalReturn = true
		if refTree.ids.dirty {
			refTree.rebuildIDIndex()
		}
		if !skipPaint {
			refPipe.runSemanticsExportPhaseWithSelection(refRoot, width, height, p.tree.sem.axEnabled, presentSt.resolvedTextSel)
		}
		if rem := replayTape.unconsumedSummaryExcept(presentSt.truncatedVSIDs, refTree.verifyMainToRef, refTree); rem != "" {
			err = mismatchf("%s", rem)
			return
		}
		err = compareTreesAndScenesFull(p, refPipe, vrc, skipPaint, mainTruncatedIDs, presentSt.truncatedVSIDs, mainResolvedSel, presentSt.resolvedTextSel, idleVerify)
	})
	return err
}

type oracleNodeEntry struct {
	node            *RenderNode
	parentPath      string
	childIndex      int
	childPaths      []string
	effTheme        *Theme
	truncatedVS     bool
	ancestorOfTrunc bool
}

type oracleTreeView struct {
	entries        map[string]oracleNodeEntry
	order          []string
	pathByLayoutID map[layout.NodeID]string
}

func collectTruncatedVSPaths(tree *treeStore, truncatedIDs map[NodeID]struct{}, dst map[string]struct{}) {
	if tree == nil || len(truncatedIDs) == 0 {
		return
	}
	root := tree.rootNode()
	if root == nil {
		return
	}
	var walk func(n *RenderNode, path string)
	walk = func(n *RenderNode, path string) {
		if _, trunc := truncatedIDs[n.id]; trunc {
			dst[path] = struct{}{}
			return
		}
		sibCounts := make(map[string]int, len(n.children))
		for ci, ch := range n.children {
			if ch == nil {
				continue
			}
			chPath := nextChildNodeCanonicalPath(path, sibCounts, ch, ci)
			walk(ch, chPath)
		}
	}
	walk(root, formatNodeCanonicalSegment(root, 0, 0))
}

func collectOracleTreeView(tree *treeStore) oracleTreeView {
	return collectOracleTreeViewWithBarrier(tree, nil)
}

func collectOracleTreeViewWithBarrier(tree *treeStore, truncatedPaths map[string]struct{}) oracleTreeView {
	view := oracleTreeView{
		entries:        make(map[string]oracleNodeEntry),
		pathByLayoutID: make(map[layout.NodeID]string),
	}
	root := tree.rootNode()
	if root == nil {
		return view
	}
	var walk func(n *RenderNode, parentPath, path string, childIndex int, parentTheme *Theme) bool
	walk = func(n *RenderNode, parentPath, path string, childIndex int, parentTheme *Theme) bool {
		effTheme := parentTheme
		if ov := n.themeOverride(); ov != nil {
			effTheme = ov
		}
		view.order = append(view.order, path)
		if n.layoutID != invalidLayoutID {
			view.pathByLayoutID[n.layoutID] = path
		}
		if sc := n.scrollCold(); sc != nil && sc.contentLayoutID != invalidLayoutID {
			view.pathByLayoutID[sc.contentLayoutID] = path + "#content"
		}
		if _, isTrunc := truncatedPaths[path]; isTrunc {
			view.entries[path] = oracleNodeEntry{
				node:        n,
				parentPath:  parentPath,
				childIndex:  childIndex,
				effTheme:    effTheme,
				truncatedVS: true,
			}
			return true
		}
		childPaths := make([]string, 0, len(n.children))
		sibCounts := make(map[string]int, len(n.children))
		hasTruncDesc := false
		for ci, ch := range n.children {
			if ch == nil {
				continue
			}
			chPath := nextChildNodeCanonicalPath(path, sibCounts, ch, ci)
			childPaths = append(childPaths, chPath)
			if walk(ch, path, chPath, ci, effTheme) {
				hasTruncDesc = true
			}
		}
		view.entries[path] = oracleNodeEntry{
			node:            n,
			parentPath:      parentPath,
			childIndex:      childIndex,
			childPaths:      childPaths,
			effTheme:        effTheme,
			ancestorOfTrunc: hasTruncDesc,
		}
		return hasTruncDesc
	}
	rootPath := formatNodeCanonicalSegment(root, 0, 0)
	walk(root, "", rootPath, 0, tree.app.Theme())
	return view
}

func compareTreesAndScenes(mainPipe, refPipe *framePipeline, vrc *verifyReadContext) error {
	return compareTreesAndScenesWithMode(mainPipe, refPipe, vrc, false)
}

func compareTreesAndScenesWithMode(mainPipe, refPipe *framePipeline, vrc *verifyReadContext, skipPaint bool) error {
	return compareTreesAndScenesWithTruncated(mainPipe, refPipe, vrc, skipPaint, nil, nil)
}

func checkMainTruncatedCoveredByRef(mainTree *treeStore, mainTruncIDs map[NodeID]struct{}, refPaths map[string]struct{}) error {
	if mainTree == nil || len(mainTruncIDs) == 0 {
		return nil
	}
	root := mainTree.rootNode()
	if root == nil {
		return nil
	}
	var walk func(n *RenderNode, path string) error
	walk = func(n *RenderNode, path string) error {
		if _, covered := refPaths[path]; covered {
			return nil
		}
		if _, mainTrunc := mainTruncIDs[n.id]; mainTrunc {
			return mismatchf("main-only truncated VirtualScroll at %q (ref not truncated)", path)
		}
		sibCounts := make(map[string]int, len(n.children))
		for ci, ch := range n.children {
			if ch == nil {
				continue
			}
			chPath := nextChildNodeCanonicalPath(path, sibCounts, ch, ci)
			if err := walk(ch, chPath); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root, formatNodeCanonicalSegment(root, 0, 0))
}

func compareTreesAndScenesWithTruncated(
	mainPipe, refPipe *framePipeline,
	vrc *verifyReadContext,
	skipPaint bool,
	mainTruncIDs, refTruncIDs map[NodeID]struct{},
) error {
	return compareTreesAndScenesFull(mainPipe, refPipe, vrc, skipPaint, mainTruncIDs, refTruncIDs, nil, nil, false)
}

func compareTreesAndScenesFull(
	mainPipe, refPipe *framePipeline,
	vrc *verifyReadContext,
	skipPaint bool,
	mainTruncIDs, refTruncIDs map[NodeID]struct{},
	mainResolvedSel *resolvedFrameTextSelection,
	refResolvedSel *resolvedFrameTextSelection,
	idleVerify bool,
) error {
	mainTree, refTree := mainPipe.tree, refPipe.tree
	if mainTree.ids.dirty {
		return mismatchf("main tree idIndex is dirty after frame")
	}
	if refTree.ids.dirty {
		return mismatchf("reference tree idIndex is dirty after frame")
	}
	var truncatedPaths map[string]struct{}
	if len(mainTruncIDs) > 0 || len(refTruncIDs) > 0 {
		refPaths := make(map[string]struct{}, len(refTruncIDs))
		collectTruncatedVSPaths(refTree, refTruncIDs, refPaths)
		if err := checkMainTruncatedCoveredByRef(mainTree, mainTruncIDs, refPaths); err != nil {
			return err
		}
		truncatedPaths = refPaths
	}
	mv := collectOracleTreeViewWithBarrier(mainTree, truncatedPaths)
	rv := collectOracleTreeViewWithBarrier(refTree, truncatedPaths)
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
	// When a pre-comparison truncation barrier skipped one or more VirtualScroll
	// subtrees, all nodes outside the truncated containers have already been strictly
	// verified above; skip tree-wide aggregate tables/scenes affected by truncated subtrees.
	if len(truncatedPaths) > 0 {
		return nil
	}
	if mainTree.overlayHostCount != refTree.overlayHostCount {
		return mismatchf("overlayHostCount mismatch: main=%d ref=%d", mainTree.overlayHostCount, refTree.overlayHostCount)
	}
	if mainTree.virtualScrollCount != refTree.virtualScrollCount {
		return mismatchf("virtualScrollCount mismatch: main=%d ref=%d", mainTree.virtualScrollCount, refTree.virtualScrollCount)
	}
	if mainTree.layoutBuilderCount != refTree.layoutBuilderCount {
		return mismatchf("layoutBuilderCount mismatch: main=%d ref=%d", mainTree.layoutBuilderCount, refTree.layoutBuilderCount)
	}
	if !idleVerify {
		if err := compareLBLimitedScopes(mainPipe, refPipe, mainToRef); err != nil {
			return err
		}
	}
	if mainTree.nextOverlayOpenSeq != refTree.nextOverlayOpenSeq {
		return mismatchf("nextOverlayOpenSeq mismatch: main=%d ref=%d", mainTree.nextOverlayOpenSeq, refTree.nextOverlayOpenSeq)
	}
	if err := compareMappedNodeID("activeModalID", mainTree, refTree, mainTree.activeModalID, refTree.activeModalID, mainToRef); err != nil {
		return err
	}
	if err := compareFocusWithinChain(mainTree.focusWithinChain, refTree.focusWithinChain, mainToRef); err != nil {
		return err
	}
	if err := compareOverlayLists(mainTree.overlays, refTree.overlays, mainToRef); err != nil {
		return err
	}
	if err := compareOverlayPlacedOrders(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareFocusSettlementPlans(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareOverflowRowIDs(mainTree, refTree, mv, mainToRef); err != nil {
		return err
	}
	if err := comparePinnedRowIDs(mainTree, refTree, mv, mainToRef); err != nil {
		return err
	}
	if err := compareMigratedPrevOps(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareTextLinkCount(mainTree, refTree, mv); err != nil {
		return err
	}
	for ref, wantID := range lastMainIDByRef {
		if ref.NodeID() != wantID || ref.ownerTree != mainTree {
			return mismatchf("Ref binding mismatch: ref=(node=%d owner=%p) want=(node=%d owner=%p)", ref.NodeID(), ref.ownerTree, wantID, mainTree)
		}
	}
	if !float32Equal(mainTree.presentedScale, refTree.presentedScale) {
		return mismatchf("presentedScale mismatch: main=%v ref=%v", mainTree.presentedScale, refTree.presentedScale)
	}
	if err := comparePresentedStyleState(&mainTree.presented, &refTree.presented, mainToRef); err != nil {
		return err
	}
	var mainRowSubToRef map[*nodeSubscriber]*nodeSubscriber
	if mainTree.virtualScrollCount > 0 {
		mainRowSubToRef = buildMainToRefVirtualRowSubMap(mv, rv)
	}
	if err := compareAnimClockState(&mainTree.anim, &refTree.anim, mainToRef, mainRowSubToRef); err != nil {
		return err
	}
	if err := compareTreeRefs(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareTreeTextFieldHosts(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareScrollControllers(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareTreeObservers(mainTree, refTree, mainToRef); err != nil {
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
	if err := compareResolvedTextSelection(mainResolvedSel, refResolvedSel, mainToRef); err != nil {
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
	if err := compareCanvasDelayWakes(mainTree.anim.delayWakes, refPipe.verifyCanvasDelayWakes, mainToRef); err != nil {
		return err
	}
	if err := compareScrollbarAnimIDs(mainTree.anim.scrollbarIDs, refPipe.scrollbar.verifyAnimIDs, mainToRef); err != nil {
		return err
	}
	if err := compareScrollbarAutoHideTimer(mainPipe, refPipe, mainToRef); err != nil {
		return err
	}
	if err := comparePresentedScrollbars(&mainPipe.render, &refPipe.render, mainToRef); err != nil {
		return err
	}
	if refPipe.oracle != nil && refPipe.oracle.canvasRecordingEnabled && (refPipe.oracle.tape == nil || !refPipe.oracle.tape.canvasDidPaint) {
		for path := range refPipe.oracle.committedCanvas {
			if _, used := refPipe.oracle.committedUsed[path]; !used {
				return mismatchf("unconsumed committed canvas recording for %q", path)
			}
		}
	}
	if err := compareSemanticExportsWithIdle(mainPipe, refPipe, mainToRef, idleVerify); err != nil {
		return err
	}
	return compareRenderBridges(&mainPipe.render, &refPipe.render)
}

func compareResolvedTextSelection(mainSel, refSel *resolvedFrameTextSelection, mainToRef map[NodeID]NodeID) error {
	if mainSel == nil && refSel == nil {
		return nil
	}
	mActive := mainSel != nil && mainSel.active
	rActive := refSel != nil && refSel.active
	mCleared := mainSel != nil && mainSel.clearedFromPrior
	rCleared := refSel != nil && refSel.clearedFromPrior
	if mActive != rActive || mCleared != rCleared {
		return mismatchf("resolved text selection state mismatch: main=(active=%v cleared=%v) ref=(active=%v cleared=%v)",
			mActive, mCleared, rActive, rCleared)
	}
	if !mActive {
		return nil
	}
	if mainToRef[mainSel.scopeID] != refSel.scopeID {
		return mismatchf("resolved text selection scope mismatch: main=%d->%d ref=%d", mainSel.scopeID, mainToRef[mainSel.scopeID], refSel.scopeID)
	}
	if mainToRef[mainSel.anchor.nodeID] != refSel.anchor.nodeID ||
		mainSel.anchor.offset != refSel.anchor.offset ||
		mainSel.anchor.text != refSel.anchor.text ||
		mainSel.anchor.embedFP != refSel.anchor.embedFP ||
		mainSel.anchorPartIdx != refSel.anchorPartIdx ||
		mainSel.anchorPrivate != refSel.anchorPrivate {
		return mismatchf("resolved text selection anchor mismatch: main=%+v ref=%+v", mainSel.anchor, refSel.anchor)
	}
	if mainToRef[mainSel.focus.nodeID] != refSel.focus.nodeID ||
		mainSel.focus.offset != refSel.focus.offset ||
		mainSel.focus.text != refSel.focus.text ||
		mainSel.focus.embedFP != refSel.focus.embedFP ||
		mainSel.focusPartIdx != refSel.focusPartIdx ||
		mainSel.focusPrivate != refSel.focusPrivate {
		return mismatchf("resolved text selection focus mismatch: main=%+v ref=%+v", mainSel.focus, refSel.focus)
	}
	if mainSel.plainText != refSel.plainText ||
		mainSel.hasPrivate != refSel.hasPrivate ||
		mainSel.paintActive != refSel.paintActive ||
		mainSel.evolvedBaseline != refSel.evolvedBaseline ||
		mainSel.strictMidHash != refSel.strictMidHash ||
		len(mainSel.strictMidIDs) != len(refSel.strictMidIDs) ||
		len(mainSel.segments) != len(refSel.segments) {
		return mismatchf("resolved text selection summary mismatch: main=(plain=%q priv=%v active=%v evolved=%v segs=%d) ref=(plain=%q priv=%v active=%v evolved=%v segs=%d)",
			mainSel.plainText, mainSel.hasPrivate, mainSel.paintActive, mainSel.evolvedBaseline, len(mainSel.segments),
			refSel.plainText, refSel.hasPrivate, refSel.paintActive, refSel.evolvedBaseline, len(refSel.segments))
	}
	for i, mid := range mainSel.strictMidIDs {
		if mainToRef[mid] != refSel.strictMidIDs[i] {
			return mismatchf("resolved text selection strictMidIDs[%d] mismatch: main=%d->%d ref=%d", i, mid, mainToRef[mid], refSel.strictMidIDs[i])
		}
	}
	for i := range mainSel.segments {
		ms, rs := mainSel.segments[i], refSel.segments[i]
		if mainToRef[ms.nodeID] != rs.nodeID ||
			ms.participantIndex != rs.participantIndex ||
			ms.start != rs.start ||
			ms.end != rs.end ||
			ms.full != rs.full ||
			ms.private != rs.private ||
			ms.text != rs.text {
			return mismatchf("resolved text selection segment[%d] mismatch: main=%+v ref=%+v", i, ms, rs)
		}
	}
	return nil
}

func compareTextSelectionSnapshotPair(label string, mSnap TextSelectionSnapshot, mOK bool, rSnap TextSelectionSnapshot, rOK bool, mainToRef map[NodeID]NodeID) error {
	if mOK != rOK {
		return mismatchf("%s presence mismatch: main=%v ref=%v", label, mOK, rOK)
	}
	if !mOK {
		return nil
	}
	if mainToRef[mSnap.ScopeNodeID] != rSnap.ScopeNodeID ||
		mSnap.ScopeSemanticID != rSnap.ScopeSemanticID ||
		mSnap.PlainText != rSnap.PlainText ||
		mSnap.HasPrivate != rSnap.HasPrivate ||
		mSnap.Redacted != rSnap.Redacted ||
		len(mSnap.Segments) != len(rSnap.Segments) {
		return mismatchf("%s header mismatch: main=%+v ref=%+v", label, mSnap, rSnap)
	}
	if mainToRef[mSnap.Anchor.NodeID] != rSnap.Anchor.NodeID ||
		mSnap.Anchor.SemanticID != rSnap.Anchor.SemanticID ||
		mSnap.Anchor.ParticipantIndex != rSnap.Anchor.ParticipantIndex ||
		mSnap.Anchor.Offset != rSnap.Anchor.Offset ||
		mSnap.Anchor.Redacted != rSnap.Anchor.Redacted {
		return mismatchf("%s anchor mismatch: main=%+v ref=%+v", label, mSnap.Anchor, rSnap.Anchor)
	}
	if mainToRef[mSnap.Focus.NodeID] != rSnap.Focus.NodeID ||
		mSnap.Focus.SemanticID != rSnap.Focus.SemanticID ||
		mSnap.Focus.ParticipantIndex != rSnap.Focus.ParticipantIndex ||
		mSnap.Focus.Offset != rSnap.Focus.Offset ||
		mSnap.Focus.Redacted != rSnap.Focus.Redacted {
		return mismatchf("%s focus mismatch: main=%+v ref=%+v", label, mSnap.Focus, rSnap.Focus)
	}
	for i := range mSnap.Segments {
		ms, rs := mSnap.Segments[i], rSnap.Segments[i]
		if mainToRef[ms.NodeID] != rs.NodeID ||
			ms.SemanticID != rs.SemanticID ||
			ms.ParticipantIndex != rs.ParticipantIndex ||
			ms.Start != rs.Start ||
			ms.End != rs.End ||
			ms.Text != rs.Text ||
			ms.Full != rs.Full ||
			ms.Private != rs.Private ||
			ms.Redacted != rs.Redacted {
			return mismatchf("%s segment[%d] mismatch: main=%+v ref=%+v", label, i, ms, rs)
		}
	}
	return nil
}

func nonCanvasDelayRec(r delayWakeRec) delayWakeRec {
	r.canvasAt = time.Time{}
	return r
}

func delayWakeRecEqual(a, b delayWakeRec) bool {
	return a.reconcileAt.Equal(b.reconcileAt) &&
		a.paintAt.Equal(b.paintAt) &&
		a.canvasAt.Equal(b.canvasAt) &&
		a.transitionAt.Equal(b.transitionAt)
}

func cloneNodeIDSet(src map[NodeID]struct{}, idMap map[NodeID]NodeID) map[NodeID]struct{} {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[NodeID]struct{}, len(src))
	for mid := range src {
		if rid, ok := idMap[mid]; ok {
			dst[rid] = struct{}{}
		}
	}
	return dst
}

func buildMainToRefVirtualRowSubMap(mv, rv oracleTreeView) map[*nodeSubscriber]*nodeSubscriber {
	var out map[*nodeSubscriber]*nodeSubscriber
	for _, path := range mv.order {
		mn := mv.entries[path].node
		if mn.kind != kindVirtualScroll {
			continue
		}
		rn := rv.entries[path].node
		appendVirtualRowSubPairs(mn.virtualCold(), rn.virtualCold(), &out)
	}
	return out
}

func appendVirtualRowSubPairs(mvc, rvc *virtualScrollCold, out *map[*nodeSubscriber]*nodeSubscriber) {
	if mvc == nil || rvc == nil || len(mvc.mountedRows) != len(rvc.mountedRows) {
		return
	}
	for i := range mvc.mountedRows {
		mSub, rSub := mvc.mountedRows[i].rowSub, rvc.mountedRows[i].rowSub
		if mSub == nil || rSub == nil {
			continue
		}
		if *out == nil {
			*out = make(map[*nodeSubscriber]*nodeSubscriber, len(mvc.mountedRows))
		}
		(*out)[mSub] = rSub
	}
}

func clonePreFrameAnimState(src, dst *animClockState, idMap map[NodeID]NodeID, rowSubMap map[*nodeSubscriber]*nodeSubscriber) {
	dst.rootReconcile = src.rootReconcile
	dst.rootDelayWake = src.rootDelayWake
	dst.reconcileIDs = cloneNodeIDSet(src.reconcileIDs, idMap)
	dst.paintIDs = cloneNodeIDSet(src.paintIDs, idMap)
	dst.transitionIDs = cloneNodeIDSet(src.transitionIDs, idMap)
	if len(src.virtualRowSubs) > 0 && len(rowSubMap) > 0 {
		dst.virtualRowSubs = make(map[*nodeSubscriber]struct{}, len(src.virtualRowSubs))
		for mSub := range src.virtualRowSubs {
			if rSub, ok := rowSubMap[mSub]; ok && rSub != nil {
				dst.virtualRowSubs[rSub] = struct{}{}
			}
		}
	}
	if len(src.virtualRowDelayWakes) > 0 && len(rowSubMap) > 0 {
		dst.virtualRowDelayWakes = make(map[*nodeSubscriber]time.Time, len(src.virtualRowDelayWakes))
		for mSub, at := range src.virtualRowDelayWakes {
			if rSub, ok := rowSubMap[mSub]; ok && rSub != nil && !at.IsZero() {
				dst.virtualRowDelayWakes[rSub] = at
			}
		}
	}
	if len(src.delayWakes) == 0 {
		return
	}
	for mid := range src.delayWakes {
		rec := nonCanvasDelayRec(src.delayWakes[mid])
		if rec.earliest().IsZero() {
			continue
		}
		if rid, ok := idMap[mid]; ok {
			if dst.delayWakes == nil {
				dst.delayWakes = make(map[NodeID]delayWakeRec, len(src.delayWakes))
			}
			dst.delayWakes[rid] = rec
		}
	}
}

func compareNodeIDSet(label string, mainSet, refSet map[NodeID]struct{}, mainToRef map[NodeID]NodeID) error {
	if len(mainSet) != len(refSet) {
		return mismatchf("%s len mismatch: main=%d ref=%d", label, len(mainSet), len(refSet))
	}
	for mid := range mainSet {
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("%s ID %d missing in mainToRef", label, mid)
		}
		if _, found := refSet[rid]; !found {
			return mismatchf("%s ID main=%d mapped=%d missing in ref", label, mid, rid)
		}
	}
	return nil
}

func compareVirtualRowSubSet(mainSet, refSet map[*nodeSubscriber]struct{}, rowSubMap map[*nodeSubscriber]*nodeSubscriber) error {
	if len(mainSet) != len(refSet) {
		return mismatchf("anim.virtualRowSubs len mismatch: main=%d ref=%d", len(mainSet), len(refSet))
	}
	for mSub := range mainSet {
		rSub, ok := rowSubMap[mSub]
		if !ok || rSub == nil {
			return mismatchf("anim.virtualRowSubs sub %p missing in rowSubMap", mSub)
		}
		if _, found := refSet[rSub]; !found {
			return mismatchf("anim.virtualRowSubs sub main=%p mapped=%p missing in ref", mSub, rSub)
		}
	}
	return nil
}

func compareVirtualRowDelayWakes(mainMap, refMap map[*nodeSubscriber]time.Time, rowSubMap map[*nodeSubscriber]*nodeSubscriber) error {
	if len(mainMap) != len(refMap) {
		return mismatchf("anim.virtualRowDelayWakes len mismatch: main=%d ref=%d", len(mainMap), len(refMap))
	}
	for mSub, mAt := range mainMap {
		rSub, ok := rowSubMap[mSub]
		if !ok || rSub == nil {
			return mismatchf("anim.virtualRowDelayWakes sub %p missing in rowSubMap", mSub)
		}
		rAt, found := refMap[rSub]
		if !found {
			return mismatchf("anim.virtualRowDelayWakes sub main=%p mapped=%p missing in ref", mSub, rSub)
		}
		if !mAt.Equal(rAt) {
			return mismatchf("anim.virtualRowDelayWakes sub main=%p mismatch: main=%v ref=%v", mSub, mAt, rAt)
		}
	}
	return nil
}

func compareAnimClockState(mainAnim, refAnim *animClockState, mainToRef map[NodeID]NodeID, rowSubMap map[*nodeSubscriber]*nodeSubscriber) error {
	if mainAnim.rootReconcile != refAnim.rootReconcile {
		return mismatchf("anim.rootReconcile mismatch: main=%v ref=%v", mainAnim.rootReconcile, refAnim.rootReconcile)
	}
	if !mainAnim.rootDelayWake.Equal(refAnim.rootDelayWake) {
		return mismatchf("anim.rootDelayWake mismatch: main=%v ref=%v", mainAnim.rootDelayWake, refAnim.rootDelayWake)
	}
	if err := compareNodeIDSet("anim.reconcileIDs", mainAnim.reconcileIDs, refAnim.reconcileIDs, mainToRef); err != nil {
		return err
	}
	if err := compareNodeIDSet("anim.paintIDs", mainAnim.paintIDs, refAnim.paintIDs, mainToRef); err != nil {
		return err
	}
	if err := compareNodeIDSet("anim.transitionIDs", mainAnim.transitionIDs, refAnim.transitionIDs, mainToRef); err != nil {
		return err
	}
	if err := compareVirtualRowSubSet(mainAnim.virtualRowSubs, refAnim.virtualRowSubs, rowSubMap); err != nil {
		return err
	}
	if err := compareVirtualRowDelayWakes(mainAnim.virtualRowDelayWakes, refAnim.virtualRowDelayWakes, rowSubMap); err != nil {
		return err
	}
	mainNonCanvas := 0
	for mid := range mainAnim.delayWakes {
		mr := nonCanvasDelayRec(mainAnim.delayWakes[mid])
		if mr.earliest().IsZero() {
			continue
		}
		mainNonCanvas++
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("anim.delayWakes ID %d missing in mainToRef", mid)
		}
		rr := nonCanvasDelayRec(refAnim.delayWakes[rid])
		if !delayWakeRecEqual(mr, rr) {
			return mismatchf("anim.delayWakes[%d] mismatch: main=%+v ref=%+v", mid, mr, rr)
		}
	}
	refNonCanvas := 0
	for rid := range refAnim.delayWakes {
		if !nonCanvasDelayRec(refAnim.delayWakes[rid]).earliest().IsZero() {
			refNonCanvas++
		}
	}
	if mainNonCanvas != refNonCanvas {
		return mismatchf("anim.delayWakes non-canvas count mismatch: main=%d ref=%d", mainNonCanvas, refNonCanvas)
	}
	return nil
}

func compareCanvasDelayWakes(mainDelays map[NodeID]delayWakeRec, refDelays map[NodeID]time.Time, mainToRef map[NodeID]NodeID) error {
	mainCount := 0
	for mid := range mainDelays {
		at := mainDelays[mid].canvasAt
		if at.IsZero() {
			continue
		}
		mainCount++
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("canvas delay wake ID %d missing in mainToRef", mid)
		}
		refAt, found := refDelays[rid]
		if !found || !at.Equal(refAt) {
			return mismatchf("canvas delay wake main=%d mapped=%d mismatch: main=%v ref=%v (found=%v)", mid, rid, at, refAt, found)
		}
	}
	if mainCount != len(refDelays) {
		return mismatchf("canvas delay wakes len mismatch: main=%d ref=%d", mainCount, len(refDelays))
	}
	return nil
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
	if me.truncatedVS || re.truncatedVS {
		return compareTruncatedVSHost(path, mainTree, refTree, me, re, lastMainIDByRef, skipPaint)
	}
	if err := compareNodeHotWithBarrier(path, mn, rn, me.childIndex, re.childIndex, skipPaint, me.ancestorOfTrunc || re.ancestorOfTrunc, false); err != nil {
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
	if err := compareNodeTextLink(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeEditable(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeCanvas(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeInteract(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeObserver(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeRoving(path, mainTree, refTree, mn, rn, mainToRef); err != nil {
		return err
	}
	if err := compareNodeScroll(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeVirtualScroll(path, mn, rn, mainToRef); err != nil {
		return err
	}
	if err := compareNodeOverlayWithBarrier(path, mainTree, refTree, mn, rn, mainToRef, mainLayoutPaths, refLayoutPaths, skipPaint, me.ancestorOfTrunc || re.ancestorOfTrunc); err != nil {
		return err
	}
	if err := compareNodeLayoutBuilder(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodeOverflow(path, mn, rn); err != nil {
		return err
	}
	if err := compareNodePinnedRow(path, mainTree, refTree, mn, rn, mainToRef); err != nil {
		return err
	}
	if err := compareNodeSemantics(path, mainTree, refTree, mn, rn, mainToRef); err != nil {
		return err
	}
	return compareNodeBoundary(path, mn, rn)
}

func boxConstraintsBitEqual(a, b BoxConstraints) bool {
	return float32Equal(a.MinWidth, b.MinWidth) &&
		float32Equal(a.MaxWidth, b.MaxWidth) &&
		float32Equal(a.MinHeight, b.MinHeight) &&
		float32Equal(a.MaxHeight, b.MaxHeight)
}

// compareLBLimitedScopes requires both trees to have hit the scope iteration limit in
// the same live scopes this frame. An idle verification replays no wave, so its caller
// skips this.
func compareLBLimitedScopes(mainPipe, refPipe *framePipeline, mainToRef map[NodeID]NodeID) error {
	limited := make(map[NodeID]NodeID)
	for mainID, epoch := range mainPipe.lb.limitEpochs {
		if epoch != mainPipe.lb.frameEpoch {
			continue
		}
		if mainID == 0 {
			limited[0] = 0
		} else if refID, mapped := mainToRef[mainID]; mapped {
			limited[refID] = mainID
		} else if mainPipe.tree.arena.resolve(mainID) != nil {
			return mismatchf("LayoutBuilder scope main=%d hit the iteration limit but has no reference node", mainID)
		}
	}
	for refID, epoch := range refPipe.lb.limitEpochs {
		if epoch != refPipe.lb.frameEpoch {
			continue
		}
		if _, both := limited[refID]; both {
			delete(limited, refID)
			continue
		}
		if refID == 0 || refPipe.tree.arena.resolve(refID) != nil {
			return mismatchf("LayoutBuilder scope ref=%d hit the iteration limit only in the reference tree", refID)
		}
	}
	for refID, mainID := range limited {
		return mismatchf("LayoutBuilder scope main=%d ref=%d hit the iteration limit only in the main tree", mainID, refID)
	}
	return nil
}

func compareNodeLayoutBuilder(path string, mn, rn *RenderNode) error {
	ml, rl := mn.layoutBuilderCold(), rn.layoutBuilderCold()
	if (ml == nil) != (rl == nil) {
		return mismatchf("%s layoutBuilderCold presence main=%v ref=%v", path, ml != nil, rl != nil)
	}
	if ml == nil {
		return nil
	}
	if (ml.buildFn != nil) != (rl.buildFn != nil) ||
		ml.needsBuild != rl.needsBuild ||
		ml.subReconcileDirty != rl.subReconcileDirty ||
		ml.hasBuilt != rl.hasBuilt ||
		!boxConstraintsBitEqual(ml.lastConstraints, rl.lastConstraints) ||
		ml.pendingParentMigrated != rl.pendingParentMigrated ||
		ml.lastFrameBlocked != rl.lastFrameBlocked ||
		ml.lastDiagCode != rl.lastDiagCode ||
		!boxConstraintsBitEqual(ml.blockedConstraints, rl.blockedConstraints) {
		return mismatchf("%s layoutBuilderCold mismatch", path)
	}
	if ml.hasChildStyleCtx != rl.hasChildStyleCtx {
		return mismatchf("%s layoutBuilderCold hasChildStyleCtx main=%v ref=%v", path, ml.hasChildStyleCtx, rl.hasChildStyleCtx)
	}
	if ml.hasChildStyleCtx && diffInheritedStyleCtx(ml.childStyleCtx, rl.childStyleCtx, true) != 0 {
		return mismatchf("%s layoutBuilderCold childStyleCtx mismatch", path)
	}
	return nil
}

func compareOverflowRowIDs(mainTree, refTree *treeStore, mv oracleTreeView, mainToRef map[NodeID]NodeID) error {
	if len(mainTree.overflowRowIDs) != len(refTree.overflowRowIDs) {
		return mismatchf("overflowRowIDs len main=%d ref=%d", len(mainTree.overflowRowIDs), len(refTree.overflowRowIDs))
	}
	mainMapped := make(map[NodeID]struct{}, len(mainTree.overflowRowIDs))
	for i, mid := range mainTree.overflowRowIDs {
		mn := mainTree.arena.resolve(mid)
		if mn == nil || mn.flags&flagDead != 0 || mn.kind != kindOverflowRow {
			return mismatchf("overflowRowIDs[%d] main=%d invalid live OverflowRow", i, mid)
		}
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("overflowRowIDs[%d] main=%d not present in live tree", i, mid)
		}
		if _, dup := mainMapped[rid]; dup {
			return mismatchf("overflowRowIDs[%d] duplicate main=%d mapped=%d", i, mid, rid)
		}
		mainMapped[rid] = struct{}{}
	}
	refSeen := make(map[NodeID]struct{}, len(refTree.overflowRowIDs))
	for i, rid := range refTree.overflowRowIDs {
		rn := refTree.arena.resolve(rid)
		if rn == nil || rn.flags&flagDead != 0 || rn.kind != kindOverflowRow {
			return mismatchf("overflowRowIDs[%d] ref=%d invalid live OverflowRow", i, rid)
		}
		if _, dup := refSeen[rid]; dup {
			return mismatchf("overflowRowIDs[%d] duplicate ref=%d", i, rid)
		}
		refSeen[rid] = struct{}{}
		if _, ok := mainMapped[rid]; !ok {
			return mismatchf("overflowRowIDs[%d] ref=%d missing from main mapping", i, rid)
		}
	}
	liveCount := 0
	for _, path := range mv.order {
		if mv.entries[path].node.kind == kindOverflowRow {
			liveCount++
		}
	}
	if len(mainMapped) != liveCount {
		return mismatchf("overflowRowIDs live completeness mismatch: tracked=%d liveTree=%d", len(mainMapped), liveCount)
	}
	return nil
}

func compareNodeOverflow(path string, mn, rn *RenderNode) error {
	mo, ro := mn.overflowCold(), rn.overflowCold()
	if (mo == nil) != (ro == nil) {
		return mismatchf("%s overflowCold presence main=%v ref=%v", path, mo != nil, ro != nil)
	}
	if mo == nil {
		return nil
	}
	if mo.alwaysShow != ro.alwaysShow {
		return mismatchf("%s overflowCold alwaysShow main=%v ref=%v", path, mo.alwaysShow, ro.alwaysShow)
	}
	if mo.state != ro.state {
		return mismatchf("%s overflowCold state pointer mismatch: main=%p ref=%p", path, mo.state, ro.state)
	}
	if !slices.Equal(mo.slots, ro.slots) {
		return mismatchf("%s overflowCold slots mismatch: main=%+v ref=%+v", path, mo.slots, ro.slots)
	}
	if !slices.Equal(mo.frameCollapsed, ro.frameCollapsed) {
		return mismatchf("%s overflowCold frameCollapsed mismatch: main=%v ref=%v", path, mo.frameCollapsed, ro.frameCollapsed)
	}
	return nil
}

func comparePinnedRowIDs(mainTree, refTree *treeStore, mv oracleTreeView, mainToRef map[NodeID]NodeID) error {
	if len(mainTree.pinnedRowIDs) != len(refTree.pinnedRowIDs) {
		return mismatchf("pinnedRowIDs len main=%d ref=%d", len(mainTree.pinnedRowIDs), len(refTree.pinnedRowIDs))
	}
	mainMapped := make(map[NodeID]struct{}, len(mainTree.pinnedRowIDs))
	for i, mid := range mainTree.pinnedRowIDs {
		mn := mainTree.arena.resolve(mid)
		if mn == nil || mn.flags&flagDead != 0 || mn.kind != kindPinnedRow {
			return mismatchf("pinnedRowIDs[%d] main=%d invalid live PinnedRow", i, mid)
		}
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("pinnedRowIDs[%d] main=%d not present in live tree", i, mid)
		}
		if _, dup := mainMapped[rid]; dup {
			return mismatchf("pinnedRowIDs[%d] duplicate main=%d mapped=%d", i, mid, rid)
		}
		mainMapped[rid] = struct{}{}
	}
	refSeen := make(map[NodeID]struct{}, len(refTree.pinnedRowIDs))
	for i, rid := range refTree.pinnedRowIDs {
		rn := refTree.arena.resolve(rid)
		if rn == nil || rn.flags&flagDead != 0 || rn.kind != kindPinnedRow {
			return mismatchf("pinnedRowIDs[%d] ref=%d invalid live PinnedRow", i, rid)
		}
		if _, dup := refSeen[rid]; dup {
			return mismatchf("pinnedRowIDs[%d] duplicate ref=%d", i, rid)
		}
		refSeen[rid] = struct{}{}
		if _, ok := mainMapped[rid]; !ok {
			return mismatchf("pinnedRowIDs[%d] ref=%d missing from main mapping", i, rid)
		}
	}
	liveCount := 0
	for _, path := range mv.order {
		if mv.entries[path].node.kind == kindPinnedRow {
			liveCount++
		}
	}
	if len(mainMapped) != liveCount {
		return mismatchf("pinnedRowIDs live completeness mismatch: tracked=%d liveTree=%d", len(mainMapped), liveCount)
	}
	return nil
}

func migratedPrevOpsEqual(a, b []migratedPrevOp) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].isPinned != b[i].isPinned ||
			!float32Equal(a[i].shiftX, b[i].shiftX) ||
			!float32Equal(a[i].shiftY, b[i].shiftY) ||
			!float32Equal(a[i].nextXF, b[i].nextXF) ||
			!float32Equal(a[i].scale, b[i].scale) {
			return false
		}
	}
	return true
}

func compareMigratedPrevOps(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	if len(mainTree.migratedPrevOps) != len(refTree.migratedPrevOps) {
		return mismatchf("migratedPrevOps len main=%d ref=%d", len(mainTree.migratedPrevOps), len(refTree.migratedPrevOps))
	}
	for mid, mOps := range mainTree.migratedPrevOps {
		mn := mainTree.arena.resolve(mid)
		if mn == nil || mn.flags&flagDead != 0 {
			return mismatchf("migratedPrevOps main=%d invalid live node", mid)
		}
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("migratedPrevOps main=%d not present in live tree", mid)
		}
		rOps, ok := refTree.migratedPrevOps[rid]
		if !ok {
			return mismatchf("migratedPrevOps main=%d mapped=%d missing in refTree", mid, rid)
		}
		if !migratedPrevOpsEqual(mOps, rOps) {
			return mismatchf("migratedPrevOps main=%d mapped=%d mismatch: main=%+v ref=%+v", mid, rid, mOps, rOps)
		}
	}
	return nil
}

func pinnedGeomEqual(a, b pinnedRowGeom) bool {
	return a.startEndIdx == b.startEndIdx &&
		a.endStartIdx == b.endStartIdx &&
		a.overflowedCounts == b.overflowedCounts &&
		a.hasStart == b.hasStart &&
		a.hasEnd == b.hasEnd &&
		a.startIsRight == b.startIsRight &&
		float32Equal(a.startMinX, b.startMinX) &&
		float32Equal(a.startMaxX, b.startMaxX) &&
		float32Equal(a.endMinX, b.endMinX) &&
		float32Equal(a.endMaxX, b.endMaxX) &&
		float32Equal(a.startW, b.startW) &&
		float32Equal(a.endW, b.endW)
}

func comparePinnedPrevProjection(
	path string,
	mainTree, refTree *treeStore,
	mp, rp *pinnedPrevProjection,
	mainToRef map[NodeID]NodeID,
) error {
	if mp.valid != rp.valid || mp.hasFrozenDx != rp.hasFrozenDx {
		return mismatchf("%s pinnedRow prevProjection flags main=(valid=%v frozen=%v) ref=(valid=%v frozen=%v)",
			path, mp.valid, mp.hasFrozenDx, rp.valid, rp.hasFrozenDx)
	}
	if !mp.valid {
		return nil
	}
	if mp.hasFrozenDx {
		if !float32Equal(mp.frozenDxStart, rp.frozenDxStart) ||
			!float32Equal(mp.frozenDxEnd, rp.frozenDxEnd) ||
			!float32Equal(mp.frozenNextXFStart, rp.frozenNextXFStart) ||
			!float32Equal(mp.frozenNextXFEnd, rp.frozenNextXFEnd) ||
			!float32Equal(mp.scale, rp.scale) ||
			!pinnedGeomEqual(mp.geom, rp.geom) {
			return mismatchf("%s pinnedRow prevProjection frozen mismatch: main=(dx=%v/%v xf=%v/%v scale=%v geom=%+v) ref=(dx=%v/%v xf=%v/%v scale=%v geom=%+v)",
				path, mp.frozenDxStart, mp.frozenDxEnd, mp.frozenNextXFStart, mp.frozenNextXFEnd, mp.scale, mp.geom, rp.frozenDxStart, rp.frozenDxEnd, rp.frozenNextXFStart, rp.frozenNextXFEnd, rp.scale, rp.geom)
		}
		return nil
	}
	if err := compareMappedNodeID(path+" pinnedRow.prevProjection.sourceID", mainTree, refTree, mp.sourceID, rp.sourceID, mainToRef); err != nil {
		return err
	}
	if mp.sourceID == 0 {
		return nil
	}
	if !pinnedGeomEqual(mp.geom, rp.geom) ||
		!rectBitsEqual(mp.rowCB, rp.rowCB) ||
		!rectBitsEqual(mp.srcPadBox, rp.srcPadBox) ||
		!float32Equal(mp.srcMinX, rp.srcMinX) ||
		!float32Equal(mp.srcMaxX, rp.srcMaxX) ||
		!float32Equal(mp.scale, rp.scale) ||
		!float32Equal(mp.summaryMargin, rp.summaryMargin) {
		return mismatchf("%s pinnedRow prevProjection state mismatch: main=(geom=%+v rowCB=%+v srcPad=%+v min=%v max=%v scale=%v margin=%v) ref=(geom=%+v rowCB=%+v srcPad=%+v min=%v max=%v scale=%v margin=%v)",
			path, mp.geom, mp.rowCB, mp.srcPadBox, mp.srcMinX, mp.srcMaxX, mp.scale, mp.summaryMargin,
			rp.geom, rp.rowCB, rp.srcPadBox, rp.srcMinX, rp.srcMaxX, rp.scale, rp.summaryMargin)
	}
	if mp.ancestorLen() != rp.ancestorLen() {
		return mismatchf("%s pinnedRow prevProjection ancestorLen main=%d ref=%d", path, mp.ancestorLen(), rp.ancestorLen())
	}
	for idx := range mp.ancestorLen() {
		if err := compareMappedNodeID(path+" pinnedRow.prevProjection.anc", mainTree, refTree, mp.ancestorAt(idx), rp.ancestorAt(idx), mainToRef); err != nil {
			return err
		}
	}
	return nil
}

func compareNodePinnedRow(path string, mainTree, refTree *treeStore, mn, rn *RenderNode, mainToRef map[NodeID]NodeID) error {
	mp, rp := mn.pinnedRowCold(), rn.pinnedRowCold()
	if (mp == nil) != (rp == nil) {
		return mismatchf("%s pinnedRowCold presence main=%v ref=%v", path, mp != nil, rp != nil)
	}
	if mp == nil {
		return nil
	}
	if mp.scrollSource != rp.scrollSource ||
		mp.startCount != rp.startCount ||
		mp.endCount != rp.endCount ||
		mp.pinSurface != rp.pinSurface ||
		mp.pinShadow != rp.pinShadow {
		return mismatchf("%s pinnedRowCold spec mismatch: main=(src=%p start=%d end=%d surf=%+v shadow=%v) ref=(src=%p start=%d end=%d surf=%+v shadow=%v)",
			path, mp.scrollSource, mp.startCount, mp.endCount, mp.pinSurface, mp.pinShadow,
			rp.scrollSource, rp.startCount, rp.endCount, rp.pinSurface, rp.pinShadow)
	}
	if err := compareMappedNodeID(path+" pinnedRow.sourceID", mainTree, refTree, mp.sourceID, rp.sourceID, mainToRef); err != nil {
		return err
	}
	if !pinnedGeomEqual(mp.geom, rp.geom) {
		return mismatchf("%s pinnedRowCold geom mismatch: main=%+v ref=%+v", path, mp.geom, rp.geom)
	}
	if err := comparePinnedPrevProjection(path, mainTree, refTree, &mp.prevProjection, &rp.prevProjection, mainToRef); err != nil {
		return err
	}
	return nil
}

func compareNodeSemantics(path string, mainTree, refTree *treeStore, mn, rn *RenderNode, mainToRef map[NodeID]NodeID) error {
	var ms, rs *semanticsCold
	if mn.cold != nil {
		ms = mn.cold.semantics
	}
	if rn.cold != nil {
		rs = rn.cold.semantics
	}
	if (ms == nil) != (rs == nil) {
		return mismatchf("%s semantics presence mismatch: main=%v ref=%v", path, ms != nil, rs != nil)
	}
	if ms == nil {
		return nil
	}
	if ms.spec.activeDescendant != rs.spec.activeDescendant {
		return mismatchf("%s semantics activeDescendant ref mismatch: main=%p ref=%p", path, ms.spec.activeDescendant, rs.spec.activeDescendant)
	}
	mTarget := resolveRawRefTarget(mainTree, ms.spec.activeDescendant)
	var mappedMTarget NodeID
	if mTarget.Valid() {
		mappedMTarget = mainToRef[mTarget]
	}
	rTarget := resolveRawRefTarget(refTree, rs.spec.activeDescendant)
	if !ms.spec.labelledBy.equalRefs(rs.spec.labelledBy) {
		return mismatchf("%s semantics labelledBy refs mismatch", path)
	}
	if !ms.spec.describedBy.equalRefs(rs.spec.describedBy) {
		return mismatchf("%s semantics describedBy refs mismatch", path)
	}
	if !semRefListsTargetEqual(mainTree, refTree, &ms.spec.labelledBy, &rs.spec.labelledBy, mainToRef) {
		return mismatchf("%s semantics labelledBy targets mismatch", path)
	}
	if !semRefListsTargetEqual(mainTree, refTree, &ms.spec.describedBy, &rs.spec.describedBy, mainToRef) {
		return mismatchf("%s semantics describedBy targets mismatch", path)
	}
	if !semanticsSpecEquivalent(&ms.spec, &rs.spec, mappedMTarget, rTarget) {
		return mismatchf("%s semantics spec mismatch", path)
	}
	return nil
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

func compareFocusWithinChain(mainChain, refChain []NodeID, mainToRef map[NodeID]NodeID) error {
	if len(mainChain) != len(refChain) {
		return mismatchf("focusWithinChain len main=%d ref=%d", len(mainChain), len(refChain))
	}
	for i := range mainChain {
		mapped, ok := mainToRef[mainChain[i]]
		if !ok || mapped != refChain[i] {
			return mismatchf("focusWithinChain[%d] mismatch: main=%d mapped=%d ok=%v ref=%d", i, mainChain[i], mapped, ok, refChain[i])
		}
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

func validateOverlayPlacedOrder(t *treeStore) error {
	if t == nil {
		return nil
	}
	if len(t.overlayPlacedOrder) != len(t.overlays) {
		return mismatchf("overlayPlacedOrder len=%d overlays len=%d", len(t.overlayPlacedOrder), len(t.overlays))
	}
	indices := make(map[NodeID]int, len(t.overlayPlacedOrder))
	for i, id := range t.overlayPlacedOrder {
		if _, exists := indices[id]; exists {
			return mismatchf("overlayPlacedOrder contains duplicate node %d", id)
		}
		indices[id] = i
	}
	visual := make(map[NodeID]struct{}, len(t.overlays))
	for _, id := range t.overlays {
		if _, exists := visual[id]; exists {
			return mismatchf("overlays contains duplicate node %d", id)
		}
		visual[id] = struct{}{}
	}
	for i, id := range t.overlays {
		_, visualInPlaced := indices[id]
		_, placedInVisual := visual[t.overlayPlacedOrder[i]]
		if !visualInPlaced || !placedInVisual {
			return mismatchf("overlayPlacedOrder and overlays differ at index %d", i)
		}
	}
	for i, id := range t.overlayPlacedOrder {
		node := t.arena.resolve(id)
		if node == nil {
			return mismatchf("overlayPlacedOrder contains dead node %d", id)
		}
		if parent := enclosingOverlay(node.parentPtr); parent != nil {
			if parentIdx, ok := indices[parent.id]; ok && parentIdx >= i {
				return mismatchf("overlayPlacedOrder parent %d does not precede child %d", parent.id, id)
			}
		}
		if ov := node.overlayCold(); ov != nil && ov.anchorHostOverlay.Valid() {
			if anchorIdx, ok := indices[ov.anchorHostOverlay]; ok && anchorIdx >= i {
				return mismatchf("overlayPlacedOrder anchor host %d does not precede child %d", ov.anchorHostOverlay, id)
			}
		}
	}
	return nil
}

func compareOverlayPlacedOrders(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	if err := validateOverlayPlacedOrder(mainTree); err != nil {
		return err
	}
	if err := validateOverlayPlacedOrder(refTree); err != nil {
		return err
	}
	if len(mainTree.overlayPlacedOrder) != len(refTree.overlayPlacedOrder) {
		return mismatchf("overlayPlacedOrder len main=%d ref=%d", len(mainTree.overlayPlacedOrder), len(refTree.overlayPlacedOrder))
	}
	for i, mainID := range mainTree.overlayPlacedOrder {
		mapped, ok := mainToRef[mainID]
		if !ok || mapped != refTree.overlayPlacedOrder[i] {
			return mismatchf("overlayPlacedOrder[%d] mismatch: main=%d mapped=%d ok=%v ref=%d", i, mainID, mapped, ok, refTree.overlayPlacedOrder[i])
		}
	}
	return nil
}

func compareFocusPlanNodeID(label string, mainTree, refTree *treeStore, mainID, refID NodeID, mainToRef map[NodeID]NodeID, strict bool) error {
	if mainID == 0 && refID == 0 {
		return nil
	}
	mainNode := mainTree.arena.resolve(mainID)
	refNode := refTree.arena.resolve(refID)
	mainLive := mainID.Valid() && mainNode != nil && mainNode.flags&flagDead == 0
	refLive := refID.Valid() && refNode != nil && refNode.flags&flagDead == 0
	if !strict && mainID.Valid() && !mainLive {
		if refLive {
			return mismatchf("%s dead main target %d mapped to live ref target %d", label, mainID, refID)
		}
		return nil
	}
	if mainID == 0 || refID == 0 {
		if !strict && !mainLive && !refLive {
			return nil
		}
		return mismatchf("%s mismatch: main=%d ref=%d", label, mainID, refID)
	}
	if !mainLive || !refLive {
		return mismatchf("%s liveness mismatch: main=%d(live=%v) ref=%d(live=%v)", label, mainID, mainLive, refID, refLive)
	}
	mapped, ok := mainToRef[mainID]
	if !ok || mapped != refID {
		return mismatchf("%s mismatch: main=%d mapped=%d ok=%v ref=%d", label, mainID, mapped, ok, refID)
	}
	return nil
}

func compareFocusSettlementPlanValues(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID, mainPlan, refPlan focusSettlementPlan) error {
	if err := compareFocusPlanNodeID("focus plan nextFocus", mainTree, refTree, mainPlan.nextFocus, refPlan.nextFocus, mainToRef, true); err != nil {
		return err
	}
	if mainPlan.nextVisible != refPlan.nextVisible {
		return mismatchf("focus plan nextVisible mismatch: main=%v ref=%v", mainPlan.nextVisible, refPlan.nextVisible)
	}
	if mainPlan.intentHandled != refPlan.intentHandled {
		return mismatchf("focus plan intentHandled mismatch: main=%v ref=%v", mainPlan.intentHandled, refPlan.intentHandled)
	}
	if err := compareFocusPlanNodeID("focus plan intentFocus", mainTree, refTree, mainPlan.intentFocus, refPlan.intentFocus, mainToRef, false); err != nil {
		return err
	}
	if len(mainPlan.nextStack) != len(refPlan.nextStack) {
		return mismatchf("focus plan nextStack len main=%d ref=%d", len(mainPlan.nextStack), len(refPlan.nextStack))
	}
	for i := range mainPlan.nextStack {
		mainEntry := mainPlan.nextStack[i]
		refEntry := refPlan.nextStack[i]
		if err := compareFocusPlanNodeID("focus plan overlayID", mainTree, refTree, mainEntry.overlayID, refEntry.overlayID, mainToRef, true); err != nil {
			return mismatchf("focus plan nextStack[%d]: %v", i, err)
		}
		if err := compareFocusPlanNodeID("focus plan returnFocus", mainTree, refTree, mainEntry.returnFocus, refEntry.returnFocus, mainToRef, false); err != nil {
			return mismatchf("focus plan nextStack[%d]: %v", i, err)
		}
		if err := compareFocusPlanNodeID("focus plan triggerRovingGroup", mainTree, refTree, mainEntry.triggerRovingGroup, refEntry.triggerRovingGroup, mainToRef, false); err != nil {
			return mismatchf("focus plan nextStack[%d]: %v", i, err)
		}
		if mainEntry.returnVisible != refEntry.returnVisible ||
			mainEntry.restoreFocus != refEntry.restoreFocus ||
			mainEntry.isModal != refEntry.isModal ||
			mainEntry.triggerRef != refEntry.triggerRef ||
			mainEntry.triggerNode != refEntry.triggerNode {
			return mismatchf("focus plan nextStack[%d] scalar mismatch: main=%+v ref=%+v", i, mainEntry, refEntry)
		}
	}
	return nil
}

func compareFocusSettlementPlans(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	if !refTree.verifyHasFocusInput {
		return nil
	}
	mainInput := &refTree.verifyMainFocusInput
	refInput := &refTree.verifyFocusInput
	mainStack := slices.Clone(mainInput.overlayStack)
	refStack := slices.Clone(refInput.overlayStack)
	mainPlan := computeFocusSettlementPlan(mainTree, mainTree.rootNode(), mainInput, mainStack, nil, nil)
	refPlan := computeFocusSettlementPlan(refTree, refTree.rootNode(), refInput, refStack, nil, nil)
	return compareFocusSettlementPlanValues(mainTree, refTree, mainToRef, mainPlan, refPlan)
}

func compareMappedNodeID(label string, mainTree, refTree *treeStore, mainID, refID NodeID, mainToRef map[NodeID]NodeID) error {
	if mainID == 0 && refID == 0 {
		return nil
	}
	if mainID == 0 || refID == 0 {
		return mismatchf("%s mismatch: main=%d ref=%d", label, mainID, refID)
	}
	if mainTree.arena.resolve(mainID) == nil || refTree.arena.resolve(refID) == nil {
		return mismatchf("%s liveness mismatch: main=%d(live=%v) ref=%d(live=%v)",
			label, mainID, mainTree.arena.resolve(mainID) != nil, refID, refTree.arena.resolve(refID) != nil)
	}
	mapped, ok := mainToRef[mainID]
	if !ok || mapped != refID {
		return mismatchf("%s mismatch: main=%d mapped=%d ok=%v ref=%d", label, mainID, mapped, ok, refID)
	}
	return nil
}

func compareNodeOverlay(
	path string,
	mainTree, refTree *treeStore,
	mn, rn *RenderNode,
	mainToRef map[NodeID]NodeID,
	mainLayoutPaths, refLayoutPaths map[layout.NodeID]string,
	skipPaint bool,
) error {
	return compareNodeOverlayWithBarrier(path, mainTree, refTree, mn, rn, mainToRef, mainLayoutPaths, refLayoutPaths, skipPaint, false)
}

func compareNodeOverlayWithBarrier(
	path string,
	mainTree, refTree *treeStore,
	mn, rn *RenderNode,
	mainToRef map[NodeID]NodeID,
	mainLayoutPaths, refLayoutPaths map[layout.NodeID]string,
	skipPaint bool,
	ancestorOfTrunc bool,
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
		mDirty &^= ovDirtyPaint | ovDirtySemantics | ovDirtySubPaint
		rDirty &^= ovDirtyPaint | ovDirtySemantics | ovDirtySubPaint
	}
	if ancestorOfTrunc {
		mDirty &^= ovDirtyPostLayout | ovDirtySubPaint
		rDirty &^= ovDirtyPostLayout | ovDirtySubPaint
	}
	if mo.state != ro.state || mDirty != rDirty || mo.pendingInhMask != ro.pendingInhMask ||
		mo.placed != ro.placed || mo.flippedHorizontal != ro.flippedHorizontal ||
		mo.flippedVertical != ro.flippedVertical || mo.pendingParentMigrated != ro.pendingParentMigrated ||
		mo.openSeq != ro.openSeq || mo.modalRank != ro.modalRank ||
		mo.faultActive != ro.faultActive || mo.faultDismiss != ro.faultDismiss ||
		mo.lastAnchorDir != ro.lastAnchorDir || mo.lastInheritBesideFlip != ro.lastInheritBesideFlip ||
		mo.hiddenDismiss != ro.hiddenDismiss || mo.hiddenDismissKey != ro.hiddenDismissKey {
		return mismatchf("%s overlayCold state mismatch: main=(state=%d dirty=0x%x inh=0x%x placed=%+v flip=%v/%v mig=%v seq=%d rank=%d fault=%v/%d dir=%d inhFlip=%v hid=%d/%+v) ref=(state=%d dirty=0x%x inh=0x%x placed=%+v flip=%v/%v mig=%v seq=%d rank=%d fault=%v/%d dir=%d inhFlip=%v hid=%d/%+v)",
			path, mo.state, mDirty, mo.pendingInhMask, mo.placed, mo.flippedHorizontal, mo.flippedVertical, mo.pendingParentMigrated,
			mo.openSeq, mo.modalRank, mo.faultActive, mo.faultDismiss, mo.lastAnchorDir, mo.lastInheritBesideFlip, mo.hiddenDismiss, mo.hiddenDismissKey,
			ro.state, rDirty, ro.pendingInhMask, ro.placed, ro.flippedHorizontal, ro.flippedVertical, ro.pendingParentMigrated,
			ro.openSeq, ro.modalRank, ro.faultActive, ro.faultDismiss, ro.lastAnchorDir, ro.lastInheritBesideFlip, ro.hiddenDismiss, ro.hiddenDismissKey)
	}
	if (mo.dismissTicket == nil) != (ro.dismissTicket == nil) ||
		(mo.dismissTicket != nil && mo.dismissTicket.state != ro.dismissTicket.state) {
		return mismatchf("%s overlayCold dismissTicket mismatch: main=%+v ref=%+v", path, mo.dismissTicket, ro.dismissTicket)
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
	if mo.hasPresentedInheritedTextColor != ro.hasPresentedInheritedTextColor ||
		(mo.hasPresentedInheritedTextColor && mo.presentedInheritedTextColor != ro.presentedInheritedTextColor) {
		return mismatchf("%s overlayCold presentedInheritedTextColor mismatch: main=(%v,%+v) ref=(%v,%+v)",
			path, mo.hasPresentedInheritedTextColor, mo.presentedInheritedTextColor,
			ro.hasPresentedInheritedTextColor, ro.presentedInheritedTextColor)
	}
	if !themesEqualPtr(mo.presentedTheme, ro.presentedTheme) {
		return mismatchf("%s overlayCold presentedTheme mismatch", path)
	}
	if mo.lastMatchSig.enabled != ro.lastMatchSig.enabled ||
		!float32Equal(mo.lastMatchSig.triggerWidth, ro.lastMatchSig.triggerWidth) ||
		!float32Equal(mo.lastMatchSig.safeWidth, ro.lastMatchSig.safeWidth) ||
		mo.lastMatchSig.rawMinWidth != ro.lastMatchSig.rawMinWidth {
		return mismatchf("%s overlayCold lastMatchSig mismatch: main=%+v ref=%+v", path, mo.lastMatchSig, ro.lastMatchSig)
	}
	if err := compareMappedNodeID(path+" overlayCold lastMatchSig.visualRootID", mainTree, refTree, mo.lastMatchSig.visualRootID, ro.lastMatchSig.visualRootID, mainToRef); err != nil {
		return err
	}
	if err := compareMappedNodeID(path+" overlayCold anchorHostOverlay", mainTree, refTree, mo.anchorHostOverlay, ro.anchorHostOverlay, mainToRef); err != nil {
		return err
	}
	if err := compareMappedNodeID(path+" overlayCold ownerModalID", mainTree, refTree, mo.ownerModalID, ro.ownerModalID, mainToRef); err != nil {
		return err
	}
	if err := compareMappedNodeID(path+" overlayCold faultCloseID", mainTree, refTree, mo.faultCloseID, ro.faultCloseID, mainToRef); err != nil {
		return err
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

func compareHitTestPoint(label string, mainTree, refTree *treeStore, pt Point, mainToRef map[NodeID]NodeID) error {
	mh := hitTestTree(mainTree, pt)
	rh := hitTestTree(refTree, pt)
	if (mh == nil) != (rh == nil) || (mh != nil && mainToRef[mh.id] != rh.id) {
		return mismatchf("%s(%+v) mismatch", label, pt)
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
			if err := compareHitTestPoint("hitTestTree", mainTree, refTree, pt, mainToRef); err != nil {
				return err
			}
		}
	}
	if mainRoot := mainTree.rootNode(); mainRoot != nil && activeModalNode(mainTree) != nil {
		pts := [3]Point{{X: 1, Y: 1}, mainRoot.bounds.Center()}
		nPts := 2
		if _, closeBtn := activeFaultEscapeCloseNode(mainTree); closeBtn != nil {
			pts[nPts] = closeBtn.bounds.Center()
			nPts++
		}
		for _, pt := range pts[:nPts] {
			if err := compareHitTestPoint("modal hitTestTree", mainTree, refTree, pt, mainToRef); err != nil {
				return err
			}
		}
	}
	if err := compareScrollHitProjections(mainTree, refTree, mainTree.rootNode(), mainToRef); err != nil {
		return err
	}
	if err := comparePinnedRowHitProjections(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	if err := compareIgnorePointerHitProjections(mainTree, refTree, mainToRef); err != nil {
		return err
	}
	return compareTextLinkHitProjections(mainTree, refTree, mainToRef)
}

func compareIgnorePointerHitProjections(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	var sampled map[Point]struct{}
	if err := compareIgnorePointerPair(mainTree, refTree, mainTree.rootNode(), refTree.rootNode(), mainToRef, &sampled); err != nil {
		return err
	}
	for _, ovID := range mainTree.overlays {
		ovNode := mainTree.arena.resolve(ovID)
		ov := ovNode.overlayCold()
		if ov == nil || ov.state != overlayActive {
			continue
		}
		for _, ch := range ovNode.children {
			if ch == nil {
				continue
			}
			rch := refTree.arena.resolve(mainToRef[ch.id])
			if err := compareIgnorePointerPair(mainTree, refTree, ch, rch, mainToRef, &sampled); err != nil {
				return err
			}
		}
	}
	return nil
}

func compareIgnorePointerPair(
	mainTree, refTree *treeStore,
	m, r *RenderNode,
	mainToRef map[NodeID]NodeID,
	sampled *map[Point]struct{},
) error {
	if m == nil || m.flags&(flagDead|flagHidden) != 0 || m.isOverlayHost() {
		return nil
	}
	mIgn := m.flags&flagIgnorePointer != 0
	rIgn := r != nil && r.flags&(flagDead|flagHidden) == 0 && !r.isOverlayHost() && r.flags&flagIgnorePointer != 0
	if mIgn || rIgn {
		if _, err := sampleIgnorePointerNodeCenter(mainTree, refTree, eventGeometryNode(m), mainToRef, sampled); err != nil {
			return err
		}
		_, err := sampleIgnorePointerSubtreeLeaves(mainTree, refTree, m, mainToRef, sampled)
		return err
	}
	for _, ch := range m.children {
		if ch == nil {
			continue
		}
		rch := refTree.arena.resolve(mainToRef[ch.id])
		if err := compareIgnorePointerPair(mainTree, refTree, ch, rch, mainToRef, sampled); err != nil {
			return err
		}
	}
	return nil
}

func skipIgnorePointerSampleNode(n *RenderNode) bool {
	return n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost()
}

func sampleIgnorePointerNodeCenter(
	mainTree, refTree *treeStore,
	n *RenderNode,
	mainToRef map[NodeID]NodeID,
	sampled *map[Point]struct{},
) (bool, error) {
	if n == nil {
		return false, nil
	}
	vis := nodeWindowVisibleRect(mainTree, n)
	if vis.Empty() {
		return false, nil
	}
	if err := sampleIgnorePointerPoint(mainTree, refTree, vis.Center(), mainToRef, sampled); err != nil {
		return false, err
	}
	return true, nil
}

func sampleIgnorePointerSubtreeLeaves(
	mainTree, refTree *treeStore,
	n *RenderNode,
	mainToRef map[NodeID]NodeID,
	sampled *map[Point]struct{},
) (bool, error) {
	if skipIgnorePointerSampleNode(n) {
		return false, nil
	}
	sampledAny := false
	for _, ch := range n.children {
		childSampled, err := sampleIgnorePointerSubtreeLeaves(mainTree, refTree, ch, mainToRef, sampled)
		if err != nil {
			return false, err
		}
		if childSampled {
			sampledAny = true
		}
	}
	if !sampledAny && !n.isTransparentHost() {
		return sampleIgnorePointerNodeCenter(mainTree, refTree, n, mainToRef, sampled)
	}
	return sampledAny, nil
}

func sampleIgnorePointerPoint(
	mainTree, refTree *treeStore,
	pt Point,
	mainToRef map[NodeID]NodeID,
	sampled *map[Point]struct{},
) error {
	if *sampled == nil {
		*sampled = make(map[Point]struct{}, 8)
	} else if _, seen := (*sampled)[pt]; seen {
		return nil
	}
	(*sampled)[pt] = struct{}{}
	return compareHitTestPoint("ignorePointer hitTestTree", mainTree, refTree, pt, mainToRef)
}

func compareTextLinkCount(mainTree, refTree *treeStore, mv oracleTreeView) error {
	liveCount := 0
	for _, path := range mv.order {
		if mv.entries[path].node.kind == kindTextLink {
			liveCount++
		}
	}
	if mainTree.textLinkCount != refTree.textLinkCount || mainTree.textLinkCount != liveCount {
		return mismatchf("textLinkCount mismatch: main=%d ref=%d live=%d", mainTree.textLinkCount, refTree.textLinkCount, liveCount)
	}
	return nil
}

func walkLiveTextLinks(tree *treeStore, fn func(*RenderNode) error) error {
	var walk func(n *RenderNode) error
	walk = func(n *RenderNode) error {
		if n == nil || n.flags&(flagDead|flagHidden) != 0 || n.isOverlayHost() {
			return nil
		}
		if n.kind == kindTextLink {
			return fn(n)
		}
		for _, ch := range n.children {
			if err := walk(ch); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(tree.rootNode()); err != nil {
		return err
	}
	for _, ovID := range tree.overlays {
		ovNode := tree.arena.resolve(ovID)
		if ovNode == nil || ovNode.flags&(flagDead|flagHidden) != 0 {
			continue
		}
		if ov := ovNode.overlayCold(); ov == nil || ov.state != overlayActive {
			continue
		}
		for _, ch := range overlayContentChildren(ovNode) {
			if err := walk(ch); err != nil {
				return err
			}
		}
	}
	return nil
}

func compareTextLinkHitProjections(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	return walkLiveTextLinks(mainTree, func(ln *RenderNode) error {
		if ln.cold == nil || ln.cold.textLink == nil {
			return nil
		}
		for _, r := range ln.cold.textLink.hits {
			vis := rectToWindowCoords(mainTree, ln, r)
			if vis.Empty() {
				continue
			}
			dx := min(float32(1), vis.Width/4)
			dy := min(float32(1), vis.Height/4)
			pts := [5]Point{
				vis.Center(),
				{X: vis.X + dx, Y: vis.Y + dy},
				{X: vis.X + vis.Width - dx, Y: vis.Y + dy},
				{X: vis.X + dx, Y: vis.Y + vis.Height - dy},
				{X: vis.X + vis.Width - dx, Y: vis.Y + vis.Height - dy},
			}
			for _, pt := range pts {
				if err := compareHitPoint(mainTree, refTree, pt, mainToRef, "text-link"); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func compareScrollHitProjections(mainTree, refTree *treeStore, n *RenderNode, mainToRef map[NodeID]NodeID) error {
	if n == nil || n.flags&(flagDead|flagHidden) != 0 {
		return nil
	}
	if n.flags&flagScrollable != 0 {
		vis := nodeWindowVisibleRect(mainTree, n)
		if !vis.Empty() {
			pts := [2]Point{
				{X: vis.X + 1, Y: vis.Y + 1},
				vis.Center(),
			}
			for _, pt := range pts {
				if err := compareHitPoint(mainTree, refTree, pt, mainToRef, "scroll"); err != nil {
					return err
				}
			}
		}
		if err := compareScrollChildrenHitPoints(mainTree, refTree, n, mainToRef); err != nil {
			return err
		}
	}
	for _, ch := range n.children {
		if err := compareScrollHitProjections(mainTree, refTree, ch, mainToRef); err != nil {
			return err
		}
	}
	return nil
}

func compareScrollChildrenHitPoints(mainTree, refTree *treeStore, parent *RenderNode, mainToRef map[NodeID]NodeID) error {
	for _, ch := range parent.children {
		if ch == nil || ch.flags&(flagDead|flagHidden) != 0 || ch.isOverlayHost() {
			continue
		}
		if ch.isTransparentHost() {
			if err := compareScrollChildrenHitPoints(mainTree, refTree, ch, mainToRef); err != nil {
				return err
			}
			continue
		}
		vis := nodeWindowVisibleRect(mainTree, ch)
		if !vis.Empty() {
			if err := compareHitPoint(mainTree, refTree, vis.Center(), mainToRef, "scroll child"); err != nil {
				return err
			}
		}
	}
	return nil
}

func compareNodeWindowProjections(label string, mainTree, refTree *treeStore, mn, rn *RenderNode) error {
	mb, mok := nodeWindowBounds(mainTree, mn)
	rb, rok := nodeWindowBounds(refTree, rn)
	if mok != rok || !rectBitsEqual(mb, rb) {
		return mismatchf("%s nodeWindowBounds mismatch: main=(%+v,%v) ref=(%+v,%v)", label, mb, mok, rb, rok)
	}
	mc := nodeWindowClipRect(mainTree, mn)
	rc := nodeWindowClipRect(refTree, rn)
	if !rectBitsEqual(mc, rc) {
		return mismatchf("%s nodeWindowClipRect mismatch: main=%+v ref=%+v", label, mc, rc)
	}
	mpb, mpok := nodePrevWindowBounds(mainTree, mn)
	rpb, rpok := nodePrevWindowBounds(refTree, rn)
	if mpok != rpok || !rectBitsEqual(mpb, rpb) {
		return mismatchf("%s nodePrevWindowBounds mismatch: main=(%+v,%v) ref=(%+v,%v)", label, mpb, mpok, rpb, rpok)
	}
	return nil
}

func comparePinnedRowChannelProbes(mainTree, refTree *treeStore, row *RenderNode, mainToRef map[NodeID]NodeID) error {
	if !isPinnedRowActive(row) {
		return nil
	}
	m := computePinnedRowMetrics(mainTree, row, normalizeScale(mainTree.presentedScale))
	if m.centerClipRight <= m.centerClipLeft {
		return nil
	}
	chanLocal := Rect{
		X:      m.centerClipLeft,
		Y:      row.bounds.Y,
		Width:  m.centerClipRight - m.centerClipLeft,
		Height: row.bounds.Height,
	}
	if chanLocal.Empty() {
		return nil
	}
	var chainBuf [nodeChainStackCap]*RenderNode
	chain, _ := appendSameLayerChain(chainBuf[:0], row)
	xf := computeNodeSameLayerAffine2D(mainTree, chain, mainTree.presentedScale)
	lenX := math.Hypot(xf.a, xf.b)
	midY := chanLocal.Y + chanLocal.Height/2
	centerWin, okC := xf.apply(chanLocal.Center())
	leftWin, okL := xf.apply(Point{X: chanLocal.X, Y: midY})
	rightWin, okR := xf.apply(Point{X: chanLocal.X + chanLocal.Width, Y: midY})
	if !okC || !okL || !okR || !(lenX > 0) || !isFinite64(lenX) {
		return nil
	}
	ux, uy := xf.a/lenX, xf.b/lenX
	inStep := min(float64(1), float64(chanLocal.Width)*lenX/4)
	pts := [5]Point{
		centerWin,
		{X: float32(float64(leftWin.X) + inStep*ux), Y: float32(float64(leftWin.Y) + inStep*uy)},
		{X: float32(float64(rightWin.X) - inStep*ux), Y: float32(float64(rightWin.Y) - inStep*uy)},
		{X: float32(float64(leftWin.X) - ux), Y: float32(float64(leftWin.Y) - uy)},
		{X: float32(float64(rightWin.X) + ux), Y: float32(float64(rightWin.Y) + uy)},
	}
	for _, pt := range pts {
		if err := compareHitPoint(mainTree, refTree, pt, mainToRef, "pinnedRow channel"); err != nil {
			return err
		}
	}
	return nil
}

func comparePinnedRowHitProjections(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	var seen map[NodeID]struct{}
	if len(mainTree.pinnedRowIDs) > 0 {
		seen = make(map[NodeID]struct{})
	}
	for _, mid := range mainTree.pinnedRowIDs {
		row := mainTree.arena.resolve(mid)
		if isPinnedWalkSkipped(row) {
			continue
		}
		refRow := refTree.arena.resolve(mainToRef[mid])
		if refRow == nil {
			return mismatchf("pinnedRow main=%d missing in refTree", mid)
		}
		if err := compareNodeWindowProjections("pinnedRow", mainTree, refTree, row, refRow); err != nil {
			return err
		}
		if err := comparePinnedRowDescendantProjections(mainTree, refTree, row, mainToRef, seen); err != nil {
			return err
		}
		if err := comparePinnedRowChannelProbes(mainTree, refTree, row, mainToRef); err != nil {
			return err
		}
	}
	return nil
}

func comparePinnedRowDescendantProjections(
	mainTree, refTree *treeStore,
	parent *RenderNode,
	mainToRef map[NodeID]NodeID,
	seen map[NodeID]struct{},
) error {
	for _, ch := range parent.children {
		if isPinnedWalkSkipped(ch) {
			continue
		}
		if _, done := seen[ch.id]; done {
			continue
		}
		seen[ch.id] = struct{}{}
		refCh := refTree.arena.resolve(mainToRef[ch.id])
		if refCh == nil {
			return mismatchf("pinnedRow child main=%d missing in refTree", ch.id)
		}
		if err := compareNodeWindowProjections("pinnedRow child", mainTree, refTree, ch, refCh); err != nil {
			return err
		}
		if err := comparePinnedRowDescendantHitProbe(mainTree, refTree, ch, mainToRef); err != nil {
			return err
		}
		if err := comparePinnedRowDescendantProjections(mainTree, refTree, ch, mainToRef, seen); err != nil {
			return err
		}
	}
	return nil
}

func comparePinnedRowDescendantHitProbe(mainTree, refTree *treeStore, ch *RenderNode, mainToRef map[NodeID]NodeID) error {
	var chainBuf [nodeChainStackCap]*RenderNode
	chain, has25D := appendSameLayerChain(chainBuf[:0], ch)
	if has25D {
		xf := computeNodeSameLayerAffine2D(mainTree, chain, mainTree.presentedScale)
		if pt, ok := xf.apply(ch.bounds.Center()); ok {
			return compareHitPoint(mainTree, refTree, pt, mainToRef, "pinnedRow 2.5D child")
		}
		return nil
	}
	if vis := nodeWindowVisibleRect(mainTree, ch); !vis.Empty() {
		return compareHitPoint(mainTree, refTree, vis.Center(), mainToRef, "pinnedRow child")
	}
	return nil
}

func compareHitPoint(mainTree, refTree *treeStore, pt Point, mainToRef map[NodeID]NodeID, label string) error {
	mh := hitTestTree(mainTree, pt)
	rh := hitTestTree(refTree, pt)
	if (mh == nil) != (rh == nil) || (mh != nil && mainToRef[mh.id] != rh.id) {
		return mismatchf("%s hitTestTree(%+v) mismatch", label, pt)
	}
	return nil
}

func compareNodeScroll(path string, mn, rn *RenderNode) error {
	ms, rs := mn.scrollCold(), rn.scrollCold()
	if (ms == nil) != (rs == nil) {
		return mismatchf("%s scrollCold presence main=%v ref=%v", path, ms != nil, rs != nil)
	}
	if ms == nil {
		return nil
	}
	if ms.controller != rs.controller ||
		(ms.onScroll == nil) != (rs.onScroll == nil) ||
		ms.axis != rs.axis ||
		ms.chain != rs.chain ||
		ms.scrollbarX != rs.scrollbarX ||
		ms.scrollbarY != rs.scrollbarY ||
		ms.stickToBottom != rs.stickToBottom {
		return mismatchf("%s scrollCold config mismatch", path)
	}
	if ms.offset != rs.offset ||
		ms.min != rs.min ||
		ms.max != rs.max ||
		ms.viewport != rs.viewport ||
		ms.contentSize != rs.contentSize ||
		ms.canScrollX != rs.canScrollX ||
		ms.canScrollY != rs.canScrollY ||
		ms.hasPrevMax != rs.hasPrevMax ||
		!float32Equal(ms.prevMaxY, rs.prevMaxY) ||
		ms.prevOffset != rs.prevOffset ||
		!float32Equal(ms.prevScale, rs.prevScale) ||
		ms.hasPrevOffset != rs.hasPrevOffset {
		return mismatchf("%s scrollCold runtime mismatch: main=(off=%+v min=%+v max=%+v vp=%+v cs=%+v prev=%+v/%v/%v) ref=(off=%+v min=%+v max=%+v vp=%+v cs=%+v prev=%+v/%v/%v)",
			path, ms.offset, ms.min, ms.max, ms.viewport, ms.contentSize, ms.prevOffset, ms.prevScale, ms.hasPrevOffset,
			rs.offset, rs.min, rs.max, rs.viewport, rs.contentSize, rs.prevOffset, rs.prevScale, rs.hasPrevOffset)
	}
	if ms.flashPending != rs.flashPending ||
		!ms.flashAcceptedAt.Equal(rs.flashAcceptedAt) ||
		ms.lastPaintedOffset != rs.lastPaintedOffset ||
		ms.hasLastPaintedOffset != rs.hasLastPaintedOffset {
		return mismatchf("%s scrollCold scrollbar flash/offset mismatch: main=(flash=%v/%v lastOff=%+v/%v) ref=(flash=%v/%v lastOff=%+v/%v)",
			path, ms.flashPending, ms.flashAcceptedAt, ms.lastPaintedOffset, ms.hasLastPaintedOffset,
			rs.flashPending, rs.flashAcceptedAt, rs.lastPaintedOffset, rs.hasLastPaintedOffset)
	}
	for ax := range scrollbarAxis(2) {
		if !scrollbarAxisStateEqual(ms.scrollbar[ax], rs.scrollbar[ax]) {
			return mismatchf("%s scrollbar[%d] state mismatch: main=%+v ref=%+v", path, ax, ms.scrollbar[ax], rs.scrollbar[ax])
		}
		if !scrollbarReleaseEqual(ms.scrollbarRelease[ax], rs.scrollbarRelease[ax]) {
			return mismatchf("%s scrollbarRelease[%d] mismatch: main=%+v ref=%+v", path, ax, ms.scrollbarRelease[ax], rs.scrollbarRelease[ax])
		}
	}
	return nil
}

func oracleRectEqual(a, b Rect) bool {
	return float32Equal(a.X, b.X) && float32Equal(a.Y, b.Y) &&
		float32Equal(a.Width, b.Width) && float32Equal(a.Height, b.Height)
}

func scrollbarAxisStateEqual(a, b scrollbarAxisState) bool {
	return a.phase == b.phase &&
		a.fadeStart.Equal(b.fadeStart) &&
		a.fadeEnd.Equal(b.fadeEnd) &&
		float32Equal(a.fadeFrom, b.fadeFrom) &&
		a.deadline.Equal(b.deadline) &&
		a.hasDeadline == b.hasDeadline &&
		float32Equal(a.lastOpacity, b.lastOpacity) &&
		a.wasDrawable == b.wasDrawable &&
		a.wasHeld == b.wasHeld
}

func scrollbarReleaseEqual(a, b scrollbarReleasePending) bool {
	return a.hasReleasedAt == b.hasReleasedAt && a.at.Equal(b.at)
}

func compareNodeVirtualScroll(path string, mn, rn *RenderNode, mainToRef map[NodeID]NodeID) error {
	mv, rv := mn.virtualCold(), rn.virtualCold()
	if (mv == nil) != (rv == nil) {
		return mismatchf("%s virtualCold presence main=%v ref=%v", path, mv != nil, rv != nil)
	}
	if mv == nil {
		return nil
	}
	if err := compareVirtualScrollSpecAndSync(path, mv, rv); err != nil {
		return err
	}
	if err := compareBlockedExtentIndex(path, &mv.extents, &rv.extents); err != nil {
		return err
	}
	if err := compareVirtualScrollStateAndPlacement(path, mv, rv); err != nil {
		return err
	}
	return compareVirtualMountedRows(path, mn, rn, mv.mountedRows, rv.mountedRows, mainToRef)
}

func compareVirtualScrollSpecOnly(path string, mv, rv *virtualScrollCold) error {
	if mv.itemCount != rv.itemCount ||
		!float32Equal(mv.itemExtent, rv.itemExtent) ||
		(mv.itemExtentAt == nil) != (rv.itemExtentAt == nil) ||
		mv.dataVersion != rv.dataVersion ||
		mv.overscan != rv.overscan ||
		(mv.itemKey == nil) != (rv.itemKey == nil) ||
		(mv.buildItem == nil) != (rv.buildItem == nil) ||
		mv.pinFocused != rv.pinFocused ||
		mv.rawAxisInvalid != rv.rawAxisInvalid {
		return mismatchf("%s virtualCold spec mismatch", path)
	}
	return nil
}

func compareVirtualScrollSpecAndSync(path string, mv, rv *virtualScrollCold) error {
	if err := compareVirtualScrollSpecOnly(path, mv, rv); err != nil {
		return err
	}
	if mv.extentsValid != rv.extentsValid ||
		mv.syncedMode != rv.syncedMode ||
		mv.syncedItemCount != rv.syncedItemCount ||
		mv.syncedDataVersion != rv.syncedDataVersion {
		return mismatchf("%s virtualCold sync mismatch: main=(%v,%v,%d,%d) ref=(%v,%v,%d,%d)",
			path, mv.extentsValid, mv.syncedMode, mv.syncedItemCount, mv.syncedDataVersion,
			rv.extentsValid, rv.syncedMode, rv.syncedItemCount, rv.syncedDataVersion)
	}
	return nil
}

func compareTruncatedVSHost(
	path string,
	mainTree, refTree *treeStore,
	me, re oracleNodeEntry,
	lastMainIDByRef map[*Ref]NodeID,
	skipPaint bool,
) error {
	mn, rn := me.node, re.node
	if err := compareNodeHotWithBarrier(path, mn, rn, me.childIndex, re.childIndex, skipPaint, false, true); err != nil {
		return err
	}
	if err := compareNodeIdentityAndScopes(path, mn, rn, mainTree, refTree, lastMainIDByRef); err != nil {
		return err
	}
	if err := compareNodeStyles(path, mn, rn, me.effTheme, re.effTheme); err != nil {
		return err
	}
	if nodeScrollController(mn) != nodeScrollController(rn) {
		return mismatchf("%s truncated VS ScrollController handle mismatch", path)
	}
	mv, rv := mn.virtualCold(), rn.virtualCold()
	if (mv == nil) != (rv == nil) {
		return mismatchf("%s virtualCold presence main=%v ref=%v", path, mv != nil, rv != nil)
	}
	if mv == nil {
		return nil
	}
	return compareVirtualScrollSpecOnly(path, mv, rv)
}

func compareVirtualScrollStateAndPlacement(path string, mv, rv *virtualScrollCold) error {
	if mv.windowStart != rv.windowStart ||
		mv.windowEnd != rv.windowEnd ||
		mv.pinnedTargetIdx != rv.pinnedTargetIdx ||
		mv.pinnedFocusIdx != rv.pinnedFocusIdx ||
		mv.specDirty != rv.specDirty ||
		mv.hasInheritedCtx != rv.hasInheritedCtx ||
		mv.pendingInhMask != rv.pendingInhMask ||
		mv.hasPlacedWindow != rv.hasPlacedWindow {
		return mismatchf("%s virtualCold window/state mismatch: main=(win=%d..%d pin=%d/%d spec=%v inh=%v/%x placed=%v) ref=(win=%d..%d pin=%d/%d spec=%v inh=%v/%x placed=%v)",
			path, mv.windowStart, mv.windowEnd, mv.pinnedTargetIdx, mv.pinnedFocusIdx, mv.specDirty, mv.hasInheritedCtx, mv.pendingInhMask, mv.hasPlacedWindow,
			rv.windowStart, rv.windowEnd, rv.pinnedTargetIdx, rv.pinnedFocusIdx, rv.specDirty, rv.hasInheritedCtx, rv.pendingInhMask, rv.hasPlacedWindow)
	}
	if mv.hasInheritedCtx && !inheritedStyleCtxEqual(mv.inheritedCtx, rv.inheritedCtx) {
		return mismatchf("%s virtualCold inheritedCtx mismatch", path)
	}
	if mv.hasPlacedWindow && !virtualScrollPlacedEqual(mv.placed, rv.placed) {
		return mismatchf("%s virtualCold placed mismatch: main=%+v ref=%+v", path, mv.placed, rv.placed)
	}
	return nil
}

func compareBlockedExtentIndex(path string, ma, rb *blockedExtentIndex) error {
	if len(ma.extents) != len(rb.extents) ||
		len(ma.blockPrefix) != len(rb.blockPrefix) ||
		len(ma.blockHasPos) != len(rb.blockHasPos) {
		return mismatchf("%s blockedExtentIndex lens mismatch: main=(%d,%d,%d) ref=(%d,%d,%d)",
			path, len(ma.extents), len(ma.blockPrefix), len(ma.blockHasPos),
			len(rb.extents), len(rb.blockPrefix), len(rb.blockHasPos))
	}
	for i := range ma.extents {
		if !float32Equal(ma.extents[i], rb.extents[i]) {
			return mismatchf("%s blockedExtentIndex.extents[%d] main=%v ref=%v", path, i, ma.extents[i], rb.extents[i])
		}
	}
	for i := range ma.blockPrefix {
		if math.Float64bits(ma.blockPrefix[i]) != math.Float64bits(rb.blockPrefix[i]) && ma.blockPrefix[i] != rb.blockPrefix[i] {
			return mismatchf("%s blockedExtentIndex.blockPrefix[%d] main=%v ref=%v", path, i, ma.blockPrefix[i], rb.blockPrefix[i])
		}
	}
	if !slices.Equal(ma.blockHasPos, rb.blockHasPos) {
		return mismatchf("%s blockedExtentIndex.blockHasPos mismatch", path)
	}
	return nil
}

func virtualScrollPlacedEqual(a, b virtualScrollPlacedSnapshot) bool {
	return oracleRectEqual(a.hostBounds, b.hostBounds) &&
		a.hostHidden == b.hostHidden &&
		float32Equal(a.viewport.Width, b.viewport.Width) &&
		float32Equal(a.viewport.Height, b.viewport.Height) &&
		float32Equal(a.rowCross, b.rowCross) &&
		float32Equal(a.origin.X, b.origin.X) &&
		float32Equal(a.origin.Y, b.origin.Y) &&
		float32Equal(a.padMainStart, b.padMainStart) &&
		float32Equal(a.padMainEnd, b.padMainEnd) &&
		a.layoutDir == b.layoutDir &&
		float32Equal(a.scale, b.scale)
}

func inheritedStyleCtxEqual(a, b inheritedStyleCtx) bool {
	if (a.theme == nil) != (b.theme == nil) || (a.theme != nil && *a.theme != *b.theme) {
		return false
	}
	return a.layoutDir == b.layoutDir &&
		a.textColor == b.textColor &&
		float32Equal(a.fontSize, b.fontSize) &&
		a.hasExplicitFontSize == b.hasExplicitFontSize &&
		float32Equal(a.lineHeight, b.lineHeight) &&
		a.weight == b.weight &&
		a.textAlign == b.textAlign &&
		a.maxLines == b.maxLines &&
		a.truncate == b.truncate &&
		a.overflowW == b.overflowW &&
		a.lang == b.lang &&
		a.family == b.family &&
		a.hasExplicitFamily == b.hasExplicitFamily &&
		a.textScaleFixed == b.textScaleFixed &&
		a.hidden == b.hidden &&
		a.disabled == b.disabled &&
		a.private == b.private &&
		a.focusExcluded == b.focusExcluded &&
		a.interactionFlags == b.interactionFlags &&
		a.inErrorFallback == b.inErrorFallback
}

func compareVirtualMountedRows(
	path string,
	mainHost, refHost *RenderNode,
	mRows, rRows []virtualRowEntry,
	mainToRef map[NodeID]NodeID,
) error {
	if len(mRows) != len(rRows) {
		return mismatchf("%s mountedRows len main=%d ref=%d", path, len(mRows), len(rRows))
	}
	for i := range mRows {
		mr, rr := mRows[i], rRows[i]
		if mr.index != rr.index || mr.rowKind != rr.rowKind || mr.rowKey != rr.rowKey {
			return mismatchf("%s mountedRows[%d] identity main=(%d,%d,%q) ref=(%d,%d,%q)",
				path, i, mr.index, mr.rowKind, mr.rowKey, rr.index, rr.rowKind, rr.rowKey)
		}
		if mr.hasLayoutBox != rr.hasLayoutBox ||
			mr.lastLayoutW != rr.lastLayoutW ||
			mr.lastLayoutH != rr.lastLayoutH ||
			mr.lastPlacedX != rr.lastPlacedX ||
			mr.lastPlacedY != rr.lastPlacedY {
			return mismatchf("%s mountedRows[%d] layoutBox main=(%v,%g,%g,%g,%g) ref=(%v,%g,%g,%g,%g)",
				path, i,
				mr.hasLayoutBox, mr.lastLayoutW, mr.lastLayoutH, mr.lastPlacedX, mr.lastPlacedY,
				rr.hasLayoutBox, rr.lastLayoutW, rr.lastLayoutH, rr.lastPlacedX, rr.lastPlacedY)
		}
		if mr.readScrollOffset != rr.readScrollOffset || mr.builtScrollOffset != rr.builtScrollOffset {
			return mismatchf("%s mountedRows[%d] scrollOffsetDep main=(%v,%v) ref=(%v,%v)",
				path, i, mr.readScrollOffset, mr.builtScrollOffset, rr.readScrollOffset, rr.builtScrollOffset)
		}
		mappedID, ok := mainToRef[mr.nodeID]
		if !ok || mappedID != rr.nodeID {
			return mismatchf("%s mountedRows[%d].nodeID main=%d(mapped=%d) ref=%d",
				path, i, mr.nodeID, mappedID, rr.nodeID)
		}
		if err := compareNormalizedRowSub(path, i, mr.rowSub, rr.rowSub, mainHost, refHost, mainToRef); err != nil {
			return err
		}
	}
	return nil
}

type normalizedRowDepKind uint8

const (
	normDepShared normalizedRowDepKind = iota
	normDepTheme
	normDepLayoutDir
	normDepDefaultEnv
	normDepEnvScope
	normDepThemeScope
)

type normalizedRowDepKey struct {
	kind     normalizedRowDepKind
	dep      depNode
	nodeID   NodeID
	keyID    uint32
	scopeIdx int
}

type normalizedRowDepVal struct {
	version uint64
	fresh   bool
	perTree bool
}

func compareNormalizedRowSub(
	path string,
	idx int,
	mSub, rSub *nodeSubscriber,
	mainHost, refHost *RenderNode,
	mainToRef map[NodeID]NodeID,
) error {
	if (mSub == nil) != (rSub == nil) {
		return mismatchf("%s mountedRows[%d].rowSub presence main=%v ref=%v", path, idx, mSub != nil, rSub != nil)
	}
	if mSub == nil {
		return nil
	}
	var mainHostID, refHostID NodeID
	if mainHost != nil {
		mainHostID = mainHost.id
	}
	if refHost != nil {
		refHostID = refHost.id
	}
	if mSub.kind != subVirtualRow || rSub.kind != subVirtualRow {
		return mismatchf("%s mountedRows[%d].rowSub kind main=%v ref=%v", path, idx, mSub.kind, rSub.kind)
	}
	if mSub.nodeID != mainHostID || rSub.nodeID != refHostID {
		return mismatchf("%s mountedRows[%d].rowSub hostID main=%d(want %d) ref=%d(want %d)",
			path, idx, mSub.nodeID, mainHostID, rSub.nodeID, refHostID)
	}
	if mSub.recording || rSub.recording {
		return mismatchf("%s mountedRows[%d].rowSub still recording main=%v ref=%v", path, idx, mSub.recording, rSub.recording)
	}
	if mSub.state != rSub.state {
		return mismatchf("%s mountedRows[%d].rowSub state main=%v ref=%v", path, idx, mSub.state, rSub.state)
	}
	if len(mSub.deps) == 0 && len(rSub.deps) == 0 {
		return nil
	}
	mDeps, err := buildNormalizedRowDeps(mSub, mainHost, mainToRef, path, idx, "main")
	if err != nil {
		return err
	}
	rDeps, err := buildNormalizedRowDeps(rSub, refHost, nil, path, idx, "ref")
	if err != nil {
		return err
	}
	if len(mDeps) != len(rDeps) {
		return mismatchf("%s mountedRows[%d].rowSub normalized deps len main=%d ref=%d", path, idx, len(mDeps), len(rDeps))
	}
	for k, mv := range mDeps {
		rv, ok := rDeps[k]
		if !ok {
			return mismatchf("%s mountedRows[%d].rowSub dep missing in ref: kind=%d node=%d key=%d", path, idx, k.kind, k.nodeID, k.keyID)
		}
		if mv != rv {
			return mismatchf("%s mountedRows[%d].rowSub dep version mismatch (kind=%d): main=%+v ref=%+v", path, idx, k.kind, mv, rv)
		}
	}
	return nil
}

type perTreeDepEntry struct {
	key    normalizedRowDepKey
	curVer uint64
}

func collectPerTreeRowDeps(t *treeStore, host *RenderNode, idMap map[NodeID]NodeID) map[depNode]perTreeDepEntry {
	out := make(map[depNode]perTreeDepEntry, 4)
	if t != nil {
		if t.themeDep != nil {
			out[t.themeDep] = perTreeDepEntry{key: normalizedRowDepKey{kind: normDepTheme}, curVer: t.themeDep.version}
		}
		if t.layoutDirDep != nil {
			out[t.layoutDirDep] = perTreeDepEntry{key: normalizedRowDepKey{kind: normDepLayoutDir}, curVer: t.layoutDirDep.version}
		}
		for keyID, dep := range t.defaultEnvDeps {
			if dep != nil {
				out[dep] = perTreeDepEntry{key: normalizedRowDepKey{kind: normDepDefaultEnv, keyID: keyID}, curVer: dep.version}
			}
		}
	}
	for cur := host; cur != nil; cur = cur.parentPtr {
		if cur.cold == nil {
			continue
		}
		nid := cur.id
		if idMap != nil {
			nid = idMap[cur.id]
		}
		if cur.cold.theme != nil && cur.cold.theme.dep != nil {
			out[cur.cold.theme.dep] = perTreeDepEntry{
				key:    normalizedRowDepKey{kind: normDepThemeScope, nodeID: nid},
				curVer: cur.cold.theme.dep.version,
			}
		}
		for scopeIdx, entry := range cur.cold.envScopes {
			if entry.scope != nil && entry.scope.dep != nil {
				out[entry.scope.dep] = perTreeDepEntry{
					key:    normalizedRowDepKey{kind: normDepEnvScope, nodeID: nid, keyID: entry.scope.keyID, scopeIdx: scopeIdx},
					curVer: entry.scope.dep.version,
				}
			}
		}
	}
	return out
}

type canonicalVerifyDepNode interface {
	canonicalVerifyDep() depNode
}

func buildNormalizedRowDeps(
	sub *nodeSubscriber, host *RenderNode, idMap map[NodeID]NodeID, path string, idx int, side string,
) (map[normalizedRowDepKey]normalizedRowDepVal, error) {
	perTree := collectPerTreeRowDeps(sub.tree, host, idMap)
	out := make(map[normalizedRowDepKey]normalizedRowDepVal, len(sub.deps))
	for _, rec := range sub.deps {
		var key normalizedRowDepKey
		var val normalizedRowDepVal
		if pt, ok := perTree[rec.dep]; ok {
			key = pt.key
			val = normalizedRowDepVal{fresh: rec.version == pt.curVer, perTree: true}
		} else {
			dep := rec.dep
			if canon, ok := dep.(canonicalVerifyDepNode); ok {
				dep = canon.canonicalVerifyDep()
			}
			key = normalizedRowDepKey{kind: normDepShared, dep: dep}
			val = normalizedRowDepVal{version: rec.version}
		}
		if prev, exists := out[key]; exists && prev != val {
			return nil, mismatchf("%s mountedRows[%d].rowSub %s duplicate normalized dep conflict (kind=%d): prev=%+v cur=%+v",
				path, idx, side, key.kind, prev, val)
		}
		out[key] = val
	}
	return out, nil
}

func compareScrollbarAnimIDs(mainIDs, refIDs map[NodeID]struct{}, mainToRef map[NodeID]NodeID) error {
	if len(mainIDs) != len(refIDs) {
		return mismatchf("scrollbar anim IDs len mismatch: main=%d ref=%d", len(mainIDs), len(refIDs))
	}
	for mid := range mainIDs {
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("scrollbar anim ID %d missing in mainToRef", mid)
		}
		if _, found := refIDs[rid]; !found {
			return mismatchf("scrollbar anim ID main=%d mapped=%d missing in ref", mid, rid)
		}
	}
	return nil
}

func compareScrollbarAutoHideTimer(mainPipe, refPipe *framePipeline, mainToRef map[NodeID]NodeID) error {
	if mainPipe.win == nil {
		return nil
	}
	mainTracked := mainPipe.win.scroll.autoHideTracked
	refTracked := refPipe.scrollbar.verifyAutoHideTracked
	if len(mainTracked) != len(refTracked) {
		return mismatchf("scrollbar autoHideTracked len mismatch: main=%d ref=%d", len(mainTracked), len(refTracked))
	}
	for _, mid := range mainTracked {
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("scrollbar autoHideTracked ID %d missing in mainToRef", mid)
		}
		if _, found := refTracked[rid]; !found {
			return mismatchf("scrollbar autoHideTracked ID main=%d mapped=%d missing in ref", mid, rid)
		}
	}
	mainDL, mainHas := mainPipe.win.timers.hasScrollbarIdleTimerAt()
	if !windowScrollbarAutoHideActive(mainPipe.win) {
		if mainHas {
			return mismatchf("inactive/non-autoHide window retained scrollbar timer at %v", mainDL)
		}
		return nil
	}
	refDL, refHas := refPipe.scrollbar.verifyEarliestDL, refPipe.scrollbar.verifyHasEarliestDL
	if mainHas != refHas {
		return mismatchf("scrollbar idle timer presence mismatch: main=%v(%v) ref=%v(%v)", mainHas, mainDL, refHas, refDL)
	}
	if mainHas && !mainDL.Equal(refDL) {
		return mismatchf("scrollbar idle timer deadline mismatch: main=%v ref=%v", mainDL, refDL)
	}
	return nil
}

func scrollbarAffine2DEqual(a, b scrollbarAffine2D) bool {
	return float64Equal(a.a, b.a) &&
		float64Equal(a.b, b.b) &&
		float64Equal(a.c, b.c) &&
		float64Equal(a.d, b.d) &&
		float64Equal(a.tx, b.tx) &&
		float64Equal(a.ty, b.ty)
}

func comparePresentedScrollbars(mainRB, refRB *renderBridge, mainToRef map[NodeID]NodeID) error {
	ms := mainRB.presentedScrollbars()
	rs := refRB.presentedScrollbars()
	if ms.paintSeq != rs.paintSeq || !oracleRectEqual(ms.unionHit, rs.unionHit) {
		return mismatchf("presentedScrollbarSnapshot header mismatch: main=(seq=%d union=%+v) ref=(seq=%d union=%+v)",
			ms.paintSeq, ms.unionHit, rs.paintSeq, rs.unionHit)
	}
	if len(ms.axes) != len(rs.axes) || len(ms.occluders) != len(rs.occluders) || len(ms.clips) != len(rs.clips) {
		return mismatchf("presentedScrollbarSnapshot lens mismatch: main=(%d,%d,%d) ref=(%d,%d,%d)",
			len(ms.axes), len(ms.occluders), len(ms.clips), len(rs.axes), len(rs.occluders), len(rs.clips))
	}
	for i := range ms.axes {
		ma, ra := ms.axes[i], rs.axes[i]
		rid, ok := mainToRef[ma.nodeID]
		if !ok || rid != ra.nodeID || ma.axis != ra.axis || ma.paintOrder != ra.paintOrder ||
			!oracleRectEqual(ma.winHitRect, ra.winHitRect) || !oracleRectEqual(ma.winThumbRect, ra.winThumbRect) ||
			ma.clipStart != ra.clipStart || ma.clipCount != ra.clipCount ||
			ma.hasXF != ra.hasXF || (ma.hasXF && !scrollbarAffine2DEqual(ma.invXF, ra.invXF)) {
			return mismatchf("presentedScrollbarAxis[%d] mismatch: main=%+v (mapped=%d) ref=%+v", i, ma, rid, ra)
		}
	}
	for i := range ms.occluders {
		mo, ro := ms.occluders[i], rs.occluders[i]
		if mo.paintOrder != ro.paintOrder || !oracleRectEqual(mo.winBounds, ro.winBounds) ||
			!float32Array4Equal(mo.radii, ro.radii) || mo.clipStart != ro.clipStart || mo.clipCount != ro.clipCount ||
			mo.hasXF != ro.hasXF || (mo.hasXF && !scrollbarAffine2DEqual(mo.invXF, ro.invXF)) {
			return mismatchf("presentedScrollbarOccluder[%d] mismatch: main=%+v ref=%+v", i, mo, ro)
		}
	}
	for i := range ms.clips {
		mc, rc := ms.clips[i], rs.clips[i]
		if !oracleRectEqual(mc.winBounds, rc.winBounds) ||
			!float32Array4Equal(mc.borderW, rc.borderW) || !float32Array4Equal(mc.radii, rc.radii) ||
			mc.hasXF != rc.hasXF || (mc.hasXF && !scrollbarAffine2DEqual(mc.invXF, rc.invXF)) {
			return mismatchf("presentedScrollbarClip[%d] mismatch: main=%+v ref=%+v", i, mc, rc)
		}
	}
	return nil
}

func nodeMappedTo(mainToRef map[NodeID]NodeID, mid, rid NodeID, okR bool) (NodeID, bool, bool) {
	mapped, okM := mainToRef[mid]
	return mapped, okM, okM && okR && mapped == rid
}

func compareScrollControllers(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	if len(mainTree.scrollControllers) != len(refTree.scrollControllers) {
		return mismatchf("scrollControllers len main=%d ref=%d", len(mainTree.scrollControllers), len(refTree.scrollControllers))
	}
	for c, mid := range mainTree.scrollControllers {
		rid, okR := refTree.scrollControllers[c]
		mapped, okM, match := nodeMappedTo(mainToRef, mid, rid, okR)
		if !match {
			return mismatchf("scrollControllers[%p] mismatch: main=%d mapped=%d okM=%v ref=%d okR=%v", c, mid, mapped, okM, rid, okR)
		}
		if c.boundNode != mid || c.ownerTree != mainTree {
			return mismatchf("scrollControllers[%p] external binding mismatch: got=(node=%d owner=%p) want=(node=%d owner=%p)",
				c, c.boundNode, c.ownerTree, mid, mainTree)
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
		(mi.onKeyDown == nil) != (ri.onKeyDown == nil) ||
		(mi.onWheel == nil) != (ri.onWheel == nil) ||
		(mi.onFocus == nil) != (ri.onFocus == nil) ||
		(mi.onBlur == nil) != (ri.onBlur == nil) ||
		(mi.onTextInput == nil) != (ri.onTextInput == nil) ||
		(mi.onPaste == nil) != (ri.onPaste == nil) {
		return mismatchf("%s interact callback presence mismatch", path)
	}
	if mi.focusDelegate != ri.focusDelegate {
		return mismatchf("%s interact focusDelegate mismatch", path)
	}
	if len(mi.wrapPointers) != len(ri.wrapPointers) ||
		len(mi.wrapContextMenus) != len(ri.wrapContextMenus) ||
		len(mi.wrapKeyDowns) != len(ri.wrapKeyDowns) ||
		len(mi.wrapWheels) != len(ri.wrapWheels) {
		return mismatchf("%s interact wrapper chain len mismatch: main=(%d,%d,%d,%d) ref=(%d,%d,%d,%d)",
			path,
			len(mi.wrapPointers), len(mi.wrapContextMenus), len(mi.wrapKeyDowns), len(mi.wrapWheels),
			len(ri.wrapPointers), len(ri.wrapContextMenus), len(ri.wrapKeyDowns), len(ri.wrapWheels))
	}
	if err := compareActionHandlers(path, "actionHandlers", mi.actionHandlers, ri.actionHandlers); err != nil {
		return err
	}
	if err := compareActionHandlers(path, "wrapActionHandlers", mi.wrapActionHandlers, ri.wrapActionHandlers); err != nil {
		return err
	}
	if err := compareNodeExternalDnD(path, mi.extDnd, ri.extDnd); err != nil {
		return err
	}
	if err := compareDeclaredAction(path, mi.declaredAction, ri.declaredAction); err != nil {
		return err
	}
	return compareActionCall(path, mi.actionCall, ri.actionCall)
}

func compareNodeExternalDnD(path string, me, re *externalDnDSpec) error {
	mEmpty := me == nil || me.isEmpty()
	rEmpty := re == nil || re.isEmpty()
	if mEmpty != rEmpty {
		return mismatchf("%s extDnd presence mismatch: main=%v ref=%v", path, !mEmpty, !rEmpty)
	}
	if mEmpty {
		return nil
	}
	if me.accept != re.accept ||
		(me.onDrop == nil) != (re.onDrop == nil) ||
		(me.onDragOver == nil) != (re.onDragOver == nil) ||
		(me.dragProvider == nil) != (re.dragProvider == nil) ||
		(me.dragOnEnd == nil) != (re.dragOnEnd == nil) {
		return mismatchf("%s extDnd semantic mismatch: main=(accept=%#x drop=%v over=%v prov=%v end=%v) ref=(accept=%#x drop=%v over=%v prov=%v end=%v)",
			path,
			me.accept, me.onDrop != nil, me.onDragOver != nil, me.dragProvider != nil, me.dragOnEnd != nil,
			re.accept, re.onDrop != nil, re.onDragOver != nil, re.dragProvider != nil, re.dragOnEnd != nil)
	}
	return nil
}

func compareDeclaredAction(path string, ma, ra *actionMeta) error {
	if (ma == nil) != (ra == nil) {
		return mismatchf("%s declaredAction presence mismatch: main=%v ref=%v", path, ma != nil, ra != nil)
	}
	if ma == nil {
		return nil
	}
	if ma != ra || ma.name != ra.name || ma.cap != ra.cap || ma.argTyp != ra.argTyp {
		return mismatchf("%s declaredAction mismatch: main=(%q,%v,%p) ref=(%q,%v,%p)",
			path, ma.name, ma.cap, ma, ra.name, ra.cap, ra)
	}
	return nil
}

func compareNodeObserver(path string, mn, rn *RenderNode) error {
	var mo, ro *observerCold
	if mn.cold != nil {
		mo = mn.cold.observer
	}
	if rn.cold != nil {
		ro = rn.cold.observer
	}
	if (mo == nil) != (ro == nil) {
		return mismatchf("%s observer presence mismatch: main=%v ref=%v", path, mo != nil, ro != nil)
	}
	if mo == nil {
		return nil
	}
	if (mo.onSizeChange == nil) != (ro.onSizeChange == nil) ||
		(mo.onVisibility == nil) != (ro.onVisibility == nil) ||
		mo.hasVis != ro.hasVis ||
		mo.visValid != ro.visValid ||
		!visibilityOptionsEqual(mo.visOpts, ro.visOpts) {
		return mismatchf("%s observer declarative mismatch: main=(size=%v vis=%v hasVis=%v valid=%v opts=%+v) ref=(size=%v vis=%v hasVis=%v valid=%v opts=%+v)",
			path,
			mo.onSizeChange != nil, mo.onVisibility != nil, mo.hasVis, mo.visValid, mo.visOpts,
			ro.onSizeChange != nil, ro.onVisibility != nil, ro.hasVis, ro.visValid, ro.visOpts)
	}
	return nil
}

func compareTreeObservers(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	ma, ra := mainTree.observers.active, refTree.observers.active
	if len(ma) != len(ra) {
		return mismatchf("observers.active len main=%d ref=%d", len(ma), len(ra))
	}
	for mid := range ma {
		rid, okM := mainToRef[mid]
		if !okM {
			return mismatchf("observers.active main=%d missing in mainToRef", mid)
		}
		if _, okR := ra[rid]; !okR {
			return mismatchf("observers.active main=%d mapped=%d missing in ref", mid, rid)
		}
	}
	return nil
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
	return oracleValuesEqual(a, b)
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
	return compareNodeHotWithBarrier(path, mn, rn, mci, rci, skipPaint, false, false)
}

func compareNodeHotWithBarrier(path string, mn, rn *RenderNode, mci, rci int, skipPaint bool, ancestorOfTrunc bool, isTruncHost bool) error {
	if mn.kind != rn.kind {
		return mismatchf("%s kind main=%v ref=%v", path, mn.kind, rn.kind)
	}
	if mn.flags&flagDead != 0 || rn.flags&flagDead != 0 {
		return mismatchf("%s dead flag set on live tree node: main=0x%x ref=0x%x", path, mn.flags, rn.flags)
	}
	flagIgnore := flagMounted | flagDead
	if isTruncHost {
		flagIgnore |= flagScrollable
	}
	if (mn.flags &^ flagIgnore) != (rn.flags &^ flagIgnore) {
		return mismatchf("%s flags main=0x%x ref=0x%x", path, mn.flags, rn.flags)
	}
	mask := framePhaseDirtyMask
	if skipPaint {
		mask &^= dirtyPaint | subDirtyPaint | dirtySemantics | subDirtySemantics | subDirtyCanvasCheck
	}
	if ancestorOfTrunc {
		mask &^= subDirtyPostLayout | subDirtyOverlay | subDirtySummary | subDirtyPaint | subDirtySemantics
	}
	if isTruncHost {
		mask &^= dirtyPostLayout | subDirtyPostLayout | dirtySummary | subDirtySummary | dirtyPaint | subDirtyPaint | dirtySemantics | subDirtySemantics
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
	if isTruncHost {
		if mn.bounds != rn.bounds || mn.prevBounds != rn.prevBounds {
			return mismatchf("%s geometry mismatch: main=(bounds=%+v prev=%+v) ref=(bounds=%+v prev=%+v)",
				path, mn.bounds, mn.prevBounds, rn.bounds, rn.prevBounds)
		}
		return nil
	}
	if mn.bounds != rn.bounds || mn.clipRect != rn.clipRect || mn.inkBounds != rn.inkBounds ||
		mn.hitExtent != rn.hitExtent || mn.contentSize != rn.contentSize || mn.prevBounds != rn.prevBounds {
		return mismatchf("%s geometry mismatch: main=(bounds=%+v clip=%+v ink=%+v hit=%+v content=%+v prev=%+v) ref=(bounds=%+v clip=%+v ink=%+v hit=%+v content=%+v prev=%+v)",
			path, mn.bounds, mn.clipRect, mn.inkBounds, mn.hitExtent, mn.contentSize, mn.prevBounds,
			rn.bounds, rn.clipRect, rn.inkBounds, rn.hitExtent, rn.contentSize, rn.prevBounds)
	}
	if !ancestorOfTrunc && (mn.sub != rn.sub || mn.below != rn.below) {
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

func nodeVirtualRowInfo(n *RenderNode) (uint8, int, string) {
	if n == nil || n.cold == nil {
		return vRowNone, 0, ""
	}
	return n.cold.virtualRowKind, n.cold.virtualRowIdx, n.cold.virtualRowKey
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
	mVKind, mVIdx, mVKey := nodeVirtualRowInfo(mn)
	rVKind, rVIdx, rVKey := nodeVirtualRowInfo(rn)
	if mVKind != rVKind || mVIdx != rVIdx || mVKey != rVKey {
		return mismatchf("%s virtualRow main=(%d,%d,%q) ref=(%d,%d,%q)", path, mVKind, mVIdx, mVKey, rVKind, rVIdx, rVKey)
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
	var mThCold, rThCold *themeScopeCold
	if mn.cold != nil {
		mThCold = mn.cold.theme
	}
	if rn.cold != nil {
		rThCold = rn.cold.theme
	}
	if (mThCold == nil) != (rThCold == nil) {
		return mismatchf("%s themeScopeCold shell presence main=%v ref=%v", path, mThCold != nil, rThCold != nil)
	}
	if mThCold != nil && !themesEqualPtr(mThCold.presentedOverride, rThCold.presentedOverride) {
		return mismatchf("%s themeScopeCold presentedOverride mismatch", path)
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
		eqResolvedPtr(a.states.focusWithin, b.states.focusWithin) &&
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

func themesEqualPtr(a, b *Theme) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func comparePresentedStyleState(mainP, refP *presentedStyleState, mainToRef map[NodeID]NodeID) error {
	if mainP.pendingSync != refP.pendingSync {
		return mismatchf("presented.pendingSync mismatch: main=%v ref=%v", mainP.pendingSync, refP.pendingSync)
	}
	if !themesEqualPtr(mainP.appTheme, refP.appTheme) {
		return mismatchf("presented.appTheme mismatch")
	}
	if len(mainP.prevMap) != len(refP.prevMap) {
		return mismatchf("presented.prevMap len mismatch: main=%d ref=%d", len(mainP.prevMap), len(refP.prevMap))
	}
	for mid := range mainP.prevMap {
		mp := mainP.prevMap[mid]
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("presented.prevMap main=%d missing in mainToRef", mid)
		}
		rp, ok := refP.prevMap[rid]
		if !ok {
			return mismatchf("presented.prevMap main=%d mapped=%d missing in ref", mid, rid)
		}
		if mp.hasStyle != rp.hasStyle || (mp.hasStyle && mp.rs != rp.rs) ||
			mp.hasRawText != rp.hasRawText || mp.rawText != rp.rawText ||
			mp.effInheritedText != rp.effInheritedText || !themesEqualPtr(mp.theme, rp.theme) {
			return mismatchf("presented.prevMap[%d] mismatch", mid)
		}
	}
	return nil
}

func animChannelEqual(a, b animChannel) bool {
	return a.phase == b.phase &&
		a.dims == b.dims &&
		a.dur == b.dur &&
		a.ease == b.ease &&
		a.from == b.from &&
		a.to == b.to &&
		a.v0 == b.v0 &&
		a.start.Equal(b.start) &&
		a.end.Equal(b.end)
}

func compareNodeAnimCold(path string, mn, rn *RenderNode) error {
	var ma, ra *nodeAnimCold
	if mn.cold != nil {
		ma = mn.cold.anim
	}
	if rn.cold != nil {
		ra = rn.cold.anim
	}
	if (ma == nil) != (ra == nil) {
		return mismatchf("%s nodeAnimCold presence main=%v ref=%v", path, ma != nil, ra != nil)
	}
	if ma == nil {
		return nil
	}
	if ma.styleAllMotionVer != ra.styleAllMotionVer ||
		ma.styleMovementVer != ra.styleMovementVer ||
		ma.hasTarget != ra.hasTarget ||
		ma.targetHasRawText != ra.targetHasRawText ||
		ma.targetRawText != ra.targetRawText ||
		!float32Equal(ma.targetOpacity, ra.targetOpacity) ||
		ma.targetResolved != ra.targetResolved {
		return mismatchf("%s nodeAnimCold meta mismatch", path)
	}
	for k := range animChannelCount {
		if !animChannelEqual(ma.channels[k], ra.channels[k]) {
			return mismatchf("%s nodeAnimCold channel[%d] mismatch", path, k)
		}
	}
	return nil
}

func compareNodeStyles(path string, mn, rn *RenderNode, mainTheme, refTheme *Theme) error {
	if err := compareNodeAnimCold(path, mn, rn); err != nil {
		return err
	}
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
	if md.hasRawTextColor != rd.hasRawTextColor || md.lastRawTextColor != rd.lastRawTextColor || md.lastStateFlags != rd.lastStateFlags ||
		md.hasEffOverride != rd.hasEffOverride ||
		(md.hasEffOverride && (!float32Equal(md.effScale, rd.effScale) || !float32Equal(md.effRotation, rd.effRotation))) {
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
		mt.redacted != rt.redacted ||
		mt.textScaleFixed != rt.textScaleFixed {
		return mismatchf("%s text semantics mismatch", path)
	}
	if !richTextColdEqual(mt.rich, rt.rich) {
		return mismatchf("%s richTextCold mismatch", path)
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
		mt.lastRTL != rt.lastRTL ||
		mt.lastEnv != rt.lastEnv {
		return mismatchf("%s text layout cache mismatch", path)
	}
	if !paragraphsEqual(mt.para, rt.para) {
		return mismatchf("%s text paragraph mismatch", path)
	}
	return nil
}

func paragraphsEqual(a, b *text.Paragraph) bool {
	return text.ParagraphEqual(a, b)
}

func spanLinkOracleEqual(a, b *spanLink) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	return (a.onClick == nil) == (b.onClick == nil) &&
		actionCallMeta(a.actionCall) == actionCallMeta(b.actionCall) &&
		a.href == b.href &&
		a.child == b.child
}

func textSpanOracleEqual(a, b TextSpan) bool {
	if a.text != b.text ||
		a.color != b.color ||
		!float32Equal(a.size, b.size) ||
		a.weight != b.weight ||
		a.family != b.family ||
		a.lang != b.lang ||
		a.semanticRole != b.semanticRole ||
		a.flags != b.flags ||
		a.hasAltText() != b.hasAltText() ||
		a.altText() != b.altText() ||
		!float32Equal(a.boxPadX(), b.boxPadX()) ||
		!spanBoxVisualEqual(a.box(), b.box()) {
		return false
	}
	var la, lb *spanLink
	if a.extra != nil {
		la = a.extra.link
	}
	if b.extra != nil {
		lb = b.extra.link
	}
	return spanLinkOracleEqual(la, lb)
}

func richTextColdEqual(a, b *richTextCold) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	if len(a.spans) != len(b.spans) ||
		!slices.Equal(a.resolved, b.resolved) ||
		a.accentColor != b.accentColor ||
		a.linkHoverColor != b.linkHoverColor ||
		a.hasVisibleBox != b.hasVisibleBox ||
		!float32Equal(a.maxBoxPadY, b.maxBoxPadY) ||
		!float32Equal(a.maxBoxBorderW, b.maxBoxBorderW) ||
		a.semLabel != b.semLabel ||
		a.hasAltText != b.hasAltText ||
		!slices.Equal(a.inlineSemantics, b.inlineSemantics) {
		return false
	}
	for i := range a.spans {
		if !textSpanOracleEqual(a.spans[i], b.spans[i]) {
			return false
		}
	}
	return true
}

func textLinkColdEqual(a, b *textLinkCold) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	if a == nil {
		return true
	}
	if a.spanIndex != b.spanIndex || a.linkIndex != b.linkIndex ||
		a.label != b.label || a.href != b.href || len(a.hits) != len(b.hits) {
		return false
	}
	for i := range a.hits {
		if !rectBitsEqual(a.hits[i], b.hits[i]) {
			return false
		}
	}
	return true
}

func compareNodeTextLink(path string, mn, rn *RenderNode) error {
	var ml, rl *textLinkCold
	if mn.cold != nil {
		ml = mn.cold.textLink
	}
	if rn.cold != nil {
		rl = rn.cold.textLink
	}
	if !textLinkColdEqual(ml, rl) {
		return mismatchf("%s textLinkCold mismatch", path)
	}
	return nil
}

func strictFrameBaselineEqual(a, b *strictFrameBaseline) bool {
	return a.active == b.active && a.state == b.state && a.baseText == b.baseText &&
		a.baseSel == b.baseSel && a.baseAff == b.baseAff &&
		slices.Equal(a.baseUndo, b.baseUndo) && slices.Equal(a.baseRedo, b.baseRedo) &&
		a.baseUndoBytes == b.baseUndoBytes && a.baseRedoBytes == b.baseRedoBytes &&
		a.baseLastMerge == b.baseLastMerge && a.prevEditedSinceFocus == b.prevEditedSinceFocus &&
		a.baseHistoryClearRev == b.baseHistoryClearRev && a.postEditSel == b.postEditSel &&
		a.postEditAff == b.postEditAff && a.postCoalesceBreakRev == b.postCoalesceBreakRev &&
		a.historyOnly == b.historyOnly && a.historyPostRev == b.historyPostRev &&
		a.postSelMutationRev == b.postSelMutationRev
}

func compareNodeEditable(path string, mn, rn *RenderNode) error {
	var me, re *editableCold
	if mn.cold != nil {
		me = mn.cold.editable
	}
	if rn.cold != nil {
		re = rn.cold.editable
	}
	if (me == nil) != (re == nil) {
		return mismatchf("%s editableCold presence main=%v ref=%v", path, me != nil, re != nil)
	}
	if me == nil {
		return nil
	}
	if me.spec.Controlled != re.spec.Controlled || me.controlledTracked != re.controlledTracked || me.controlledState != re.controlledState ||
		me.lastControlled != re.lastControlled || me.proj != re.proj || !strictFrameBaselineEqual(&me.strictBase, &re.strictBase) {
		return mismatchf("%s controlled editable mismatch", path)
	}
	if me.spec.Secure != re.spec.Secure || me.spec.RevealText != re.spec.RevealText || me.declaredSecure != re.declaredSecure ||
		me.publishedSecure != re.publishedSecure || me.obscured != re.obscured || me.secureGen != re.secureGen {
		return mismatchf("%s secure editable mismatch", path)
	}
	if me.state != re.state ||
		me.spec.LineLimits != re.spec.LineLimits ||
		me.spec.ReadOnly != re.spec.ReadOnly ||
		me.spec.AcceptsTab != re.spec.AcceptsTab ||
		me.spec.Placeholder != re.spec.Placeholder ||
		me.spec.ScrollController != re.spec.ScrollController ||
		me.spec.ScrollChain != re.spec.ScrollChain ||
		(me.spec.OnScroll == nil) != (re.spec.OnScroll == nil) ||
		(me.spec.InputFilter == nil) != (re.spec.InputFilter == nil) ||
		(me.spec.OnChange == nil) != (re.spec.OnChange == nil) ||
		(me.spec.OnSelectionChange == nil) != (re.spec.OnSelectionChange == nil) ||
		(me.spec.OnSubmit == nil) != (re.spec.OnSubmit == nil) ||
		(me.spec.OnEditEnd == nil) != (re.spec.OnEditEnd == nil) ||
		(me.spec.OnPaste == nil) != (re.spec.OnPaste == nil) {
		return mismatchf("%s editable spec/state mismatch", path)
	}
	if !float32Equal(me.fontSize, re.fontSize) ||
		!float32Equal(me.lineHeight, re.lineHeight) ||
		me.weight != re.weight ||
		me.textAlign != re.textAlign ||
		me.lang != re.lang ||
		me.family != re.family ||
		me.color != re.color ||
		me.selectionColor != re.selectionColor ||
		me.caretColor != re.caretColor ||
		me.placeholderColor != re.placeholderColor ||
		me.redacted != re.redacted ||
		me.textScaleFixed != re.textScaleFixed {
		return mismatchf("%s editable style mismatch", path)
	}
	if !float32Equal(me.committedScrollX, re.committedScrollX) ||
		!float32Equal(me.frameScrollX, re.frameScrollX) ||
		me.preferredX.valid != re.preferredX.valid ||
		(me.preferredX.valid && (!float32Equal(me.preferredX.x, re.preferredX.x) ||
			me.preferredX.textRev != re.preferredX.textRev ||
			me.preferredX.sel != re.preferredX.sel ||
			me.preferredX.affinity != re.preferredX.affinity ||
			me.preferredX.env != re.preferredX.env)) ||
		me.resolved != re.resolved ||
		me.resolvedSig != re.resolvedSig ||
		me.layoutTextRev != re.layoutTextRev ||
		me.layoutKey != re.layoutKey ||
		me.placeholderKey != re.placeholderKey ||
		me.placeholderText != re.placeholderText ||
		!slices.Equal(me.breakMap, re.breakMap) {
		return mismatchf("%s editable resolve/cache mismatch: main=(committed=%v frame=%v resolved=%v) ref=(committed=%v frame=%v resolved=%v)",
			path, me.committedScrollX, me.frameScrollX, me.resolved, re.committedScrollX, re.frameScrollX, re.resolved)
	}
	if !text.ParagraphEqual(me.para, re.para) {
		return mismatchf("%s editable para mismatch", path)
	}
	if !text.ParagraphEqual(me.placeholderPara, re.placeholderPara) {
		return mismatchf("%s editable placeholderPara mismatch", path)
	}
	if !text.BlocksEqual(me.blocks, re.blocks) {
		return mismatchf("%s editable blocks mismatch", path)
	}
	return compareEditablePreedit(path, me.preedit, re.preedit)
}

func compareEditablePreedit(path string, mp, rp *editablePreeditLayout) error {
	if (mp == nil) != (rp == nil) {
		return mismatchf("%s editable preedit presence main=%v ref=%v", path, mp != nil, rp != nil)
	}
	if mp == nil {
		return nil
	}
	if mp.doc != rp.doc ||
		mp.baseRev != rp.baseRev ||
		mp.baseSel != rp.baseSel ||
		mp.preeditRev != rp.preeditRev ||
		mp.layoutKey != rp.layoutKey ||
		!float32Equal(mp.committedScrollX, rp.committedScrollX) ||
		!float32Equal(mp.frameScrollX, rp.frameScrollX) ||
		!slices.Equal(mp.breakMap, rp.breakMap) {
		return mismatchf("%s editable preedit metadata mismatch: main=(docLen=%d rev=%d scroll=%v/%v) ref=(docLen=%d rev=%d scroll=%v/%v)",
			path, len(mp.doc), mp.preeditRev, mp.committedScrollX, mp.frameScrollX, len(rp.doc), rp.preeditRev, rp.committedScrollX, rp.frameScrollX)
	}
	if !text.ParagraphEqual(mp.para, rp.para) {
		return mismatchf("%s editable preedit para mismatch", path)
	}
	if !text.BlocksEqual(mp.blocks, rp.blocks) {
		return mismatchf("%s editable preedit blocks mismatch", path)
	}
	return nil
}

func compareTreeTextFieldHosts(mainTree, refTree *treeStore, mainToRef map[NodeID]NodeID) error {
	if mainTree.editableNodeCount != refTree.editableNodeCount {
		return mismatchf("editableNodeCount mismatch: main=%d ref=%d", mainTree.editableNodeCount, refTree.editableNodeCount)
	}
	if len(mainTree.textFieldHosts) != len(refTree.textFieldHosts) {
		return mismatchf("textFieldHosts len main=%d ref=%d", len(mainTree.textFieldHosts), len(refTree.textFieldHosts))
	}
	for st, mEntry := range mainTree.textFieldHosts {
		mapped, okM := mainToRef[mEntry.nodeID]
		rEntry, okR := refTree.textFieldHosts[st]
		if !okM || !okR || mapped != rEntry.nodeID {
			return mismatchf("textFieldHosts[%p] mismatch: main=%d mapped=%d okM=%v ref=%d okR=%v",
				st, mEntry.nodeID, mapped, okM, rEntry.nodeID, okR)
		}
		if mEntry.textSub == nil || mEntry.selSub == nil {
			return mismatchf("textFieldHosts[%p] main node subscribers missing", st)
		}
		if rEntry.textSub != nil || rEntry.selSub != nil {
			return mismatchf("textFieldHosts[%p] ref node subscribers must be nil", st)
		}
		mn := mainTree.arena.resolve(mEntry.nodeID)
		if mn == nil || mn.cold == nil || mn.cold.editable == nil || mn.cold.editable.committedState != st {
			return mismatchf("textFieldHosts[%p] main committedState mismatch", st)
		}
	}
	return nil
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
	if err := compareIDMap("byDisambigID", mi.byDisambigID, ri.byDisambigID, mainToRef); err != nil {
		return err
	}
	if len(mi.semIDByNode) != len(ri.semIDByNode) {
		return mismatchf("semIDByNode len main=%d ref=%d", len(mi.semIDByNode), len(ri.semIDByNode))
	}
	for _, path := range mv.order {
		mn, rn := mv.entries[path].node, rv.entries[path].node
		if mi.semIDByNode[mn.id] != ri.semIDByNode[rn.id] {
			return mismatchf("%s semIDByNode main=%q ref=%q", path, mi.semIDByNode[mn.id], ri.semIDByNode[rn.id])
		}
	}
	return compareIDMap("semNodeByID", mi.semNodeByID, ri.semNodeByID, mainToRef)
}

func compareSemanticExports(mainPipe, refPipe *framePipeline, mainToRef map[NodeID]NodeID) error {
	return compareSemanticExportsWithIdle(mainPipe, refPipe, mainToRef, false)
}

func compareSemanticExportsWithIdle(mainPipe, refPipe *framePipeline, mainToRef map[NodeID]NodeID, idleVerify bool) error {
	ms, rs := &mainPipe.tree.sem, &refPipe.tree.sem
	if ms.dirty || rs.dirty {
		return mismatchf("sem.dirty after export: main=%v ref=%v", ms.dirty, rs.dirty)
	}
	if (ms.tree == nil) != (rs.tree == nil) {
		return mismatchf("sem.tree nil mismatch: main=%v ref=%v", ms.tree == nil, rs.tree == nil)
	}
	if ms.tree != nil {
		if ms.tree.needsRedaction != rs.tree.needsRedaction {
			return mismatchf("sem.tree.needsRedaction mismatch: main=%v ref=%v", ms.tree.needsRedaction, rs.tree.needsRedaction)
		}
		if err := compareSemNodeTrees("root", ms.tree.root, rs.tree.root, mainToRef, true); err != nil {
			return err
		}
		if err := compareSemByID(ms.tree.byID, rs.tree.byID, mainToRef); err != nil {
			return err
		}
		if err := compareAnonAXIDMaps(ms.tree.anonAXIDByNode, rs.tree.anonAXIDByNode, mainToRef); err != nil {
			return err
		}
		if err := compareRelationHosts(ms.relationHosts, rs.relationHosts, mainToRef); err != nil {
			return err
		}
		if err := verifyRelationAndAnonInvariants(mainPipe.tree, ms.tree, ms.axRoot, ms.axEnabled); err != nil {
			return err
		}
		mSel, mSelOK := ms.tree.TextSelection()
		rSel, rSelOK := rs.tree.TextSelection()
		if err := compareTextSelectionSnapshotPair("sem.tree.TextSelection", mSel, mSelOK, rSel, rSelOK, mainToRef); err != nil {
			return err
		}
		mRedSel, mRedSelOK := ms.tree.Redacted().TextSelection()
		rRedSel, rRedSelOK := rs.tree.Redacted().TextSelection()
		if err := compareTextSelectionSnapshotPair("sem.tree.Redacted().TextSelection", mRedSel, mRedSelOK, rRedSel, rRedSelOK, mainToRef); err != nil {
			return err
		}
	}
	if ms.semHash != rs.semHash {
		return mismatchf("sem.semHash mismatch: main=0x%x ref=0x%x", ms.semHash, rs.semHash)
	}
	if ms.lastSelHash != rs.lastSelHash {
		return mismatchf("sem.lastSelHash mismatch: main=0x%x ref=0x%x", ms.lastSelHash, rs.lastSelHash)
	}
	if err := compareSemRevBaseline(ms, rs, refPipe.tree.verifyPreSem, idleVerify); err != nil {
		return err
	}
	if !ms.axEnabled {
		return nil
	}
	if err := compareAXNodeTrees("axRoot", ms.axRoot, rs.axRoot); err != nil {
		return err
	}
	if ms.axHash != rs.axHash {
		return mismatchf("sem.axHash mismatch: main=0x%x ref=0x%x", ms.axHash, rs.axHash)
	}
	return nil
}

func compareSemRevBaseline(ms, rs *semExportState, pre verifyPreSemBaseline, idleVerify bool) error {
	if !pre.hasBaseline {
		return nil
	}
	if ms.rev < pre.preSemRev {
		return mismatchf("semRev regressed: mainRev=%d preRev=%d", ms.rev, pre.preSemRev)
	}
	treeChanged := rs.semHash != pre.preSemHash
	mainSelChanged := ms.lastSelHash != pre.preSelHash
	refSelChanged := rs.lastSelHash != pre.refPreSelHash
	if idleVerify {
		if refSelChanged || rs.semHash != pre.preSemHash || ms.rev != pre.preSemRev {
			return mismatchf("idle semRev baseline mismatch: mainRev=%d preRev=%d treeChanged=%v refSelChanged=%v",
				ms.rev, pre.preSemRev, treeChanged, refSelChanged)
		}
		return nil
	}
	if pre.preSelState == preSelUnmappable {
		if pre.preSelHash == 0 {
			return mismatchf("unmappable pre-frame selection has zero preSelHash")
		}
		if (treeChanged || mainSelChanged) && ms.rev <= pre.preSemRev {
			return mismatchf("unmappable pre-frame selection did not advance semRev: mainRev=%d preRev=%d (treeChanged=%v mainSelChanged=%v)",
				ms.rev, pre.preSemRev, treeChanged, mainSelChanged)
		}
		return nil
	}
	if mainSelChanged != refSelChanged {
		return mismatchf("selection change mismatch: mainSelChanged=%v refSelChanged=%v", mainSelChanged, refSelChanged)
	}
	wantAdvance := treeChanged || refSelChanged
	if wantAdvance && ms.rev <= pre.preSemRev {
		return mismatchf("semRev did not advance: mainRev=%d preRev=%d (treeChanged=%v refSelChanged=%v)",
			ms.rev, pre.preSemRev, treeChanged, refSelChanged)
	}
	if !wantAdvance && ms.rev != pre.preSemRev {
		return mismatchf("semRev unexpectedly advanced: mainRev=%d preRev=%d", ms.rev, pre.preSemRev)
	}
	return nil
}

func compareRelationHosts(m, r map[NodeID]struct{}, mainToRef map[NodeID]NodeID) error {
	if len(m) != len(r) {
		return mismatchf("sem.relationHosts len main=%d ref=%d", len(m), len(r))
	}
	for mid := range m {
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("sem.relationHosts main node %d missing from mainToRef", mid)
		}
		if _, ok := r[rid]; !ok {
			return mismatchf("sem.relationHosts ref node %d missing", rid)
		}
	}
	return nil
}

func compareAnonAXIDMaps(m, r map[NodeID]string, mainToRef map[NodeID]NodeID) error {
	if len(m) != len(r) {
		return mismatchf("sem.tree.anonAXIDByNode len main=%d ref=%d", len(m), len(r))
	}
	for mid, mAlias := range m {
		rid, ok := mainToRef[mid]
		if !ok {
			return mismatchf("sem.tree.anonAXIDByNode main node %d missing from mainToRef", mid)
		}
		rAlias, ok := r[rid]
		if !ok || rAlias != mAlias {
			return mismatchf("sem.tree.anonAXIDByNode[%d->%d] main=%q ref=%q", mid, rid, mAlias, rAlias)
		}
	}
	return nil
}

func expectedRelationIDs(t *treeStore, st *SemanticTree, exported map[NodeID]*semNode, hostID NodeID, list *semRefList, adAnon, relAnon map[NodeID]struct{}) []string {
	var want []string
	n := list.len()
	for i := range n {
		targetID := t.refs[list.at(i)]
		if !targetID.Valid() || targetID == hostID {
			continue
		}
		targetSem, ok := exported[targetID]
		if !ok {
			continue
		}
		id := targetSem.id
		if id == "" {
			if _, inAD := adAnon[targetID]; !inAD {
				relAnon[targetID] = struct{}{}
			}
			id = st.anonAXIDByNode[targetID]
		}
		if id == "" || slices.Contains(want, id) {
			continue
		}
		want = append(want, id)
	}
	return want
}

func checkHostExternalRelations(t *treeStore, st *SemanticTree, exported map[NodeID]*semNode, nid NodeID, sn *semNode, rn *RenderNode, adAnon, relAnon map[NodeID]struct{}) error {
	var gotLbl, gotDesc []string
	if sn.rare != nil {
		gotLbl = sn.rare.labelledByIDs
		gotDesc = sn.rare.describedByIDs
	}
	if nodeIsSemRedacted(rn) {
		if len(gotLbl) != 0 || len(gotDesc) != 0 || sn.flags&semRelationFlagsMask != 0 {
			return mismatchf("redacted host %d retained relation IDs or flags", nid)
		}
		return nil
	}
	sp := &rn.cold.semantics.spec
	wantLbl := expectedRelationIDs(t, st, exported, nid, &sp.labelledBy, adAnon, relAnon)
	wantDesc := expectedRelationIDs(t, st, exported, nid, &sp.describedBy, adAnon, relAnon)
	if !slices.Equal(gotLbl, wantLbl) {
		return mismatchf("exported host %d labelledByIDs=%v, want %v", nid, gotLbl, wantLbl)
	}
	if !slices.Equal(gotDesc, wantDesc) {
		return mismatchf("exported host %d describedByIDs=%v, want %v", nid, gotDesc, wantDesc)
	}
	return nil
}

func verifyAnonAliasMap(st *SemanticTree, exported map[NodeID]*semNode, adAnon, relAnon map[NodeID]struct{}) error {
	if len(st.anonAXIDByNode) != len(adAnon)+len(relAnon) {
		return mismatchf("anonAXIDByNode len=%d, want exact count=%d", len(st.anonAXIDByNode), len(adAnon)+len(relAnon))
	}
	for nid, alias := range st.anonAXIDByNode {
		_, inAD := adAnon[nid]
		_, inRel := relAnon[nid]
		if !inAD && !inRel {
			return mismatchf("ghost anonAXIDByNode entry for node %d (%q)", nid, alias)
		}
		wantPrefix := anonRelationPrefix
		if inAD {
			wantPrefix = anonActiveDescPrefix
		}
		if !strings.HasPrefix(alias, wantPrefix) {
			return mismatchf("anonAXIDByNode[%d] = %q lacks prefix %q", nid, alias, wantPrefix)
		}
		if _, collides := st.byID[alias]; collides {
			return mismatchf("anonAXIDByNode[%d] alias %q collides with public st.byID", nid, alias)
		}
		sn := exported[nid]
		if sn == nil {
			return mismatchf("anonAXIDByNode[%d] missing from exported SemNode tree", nid)
		}
		if sn.id != "" {
			return mismatchf("anonAXIDByNode[%d] must remain anonymous on SemNode (SemNode.ID=%q)", nid, sn.id)
		}
	}
	return nil
}

func verifyRelationAndAnonInvariants(t *treeStore, st *SemanticTree, axRoot *platform.AXNode, axEnabled bool) error {
	if st == nil || st.root == nil {
		return nil
	}
	exported := make(map[NodeID]*semNode)
	var collect func(sn *semNode)
	collect = func(sn *semNode) {
		if sn == nil {
			return
		}
		if sn.nodeID.Valid() {
			exported[sn.nodeID] = sn
		}
		for _, ch := range sn.children {
			collect(ch)
		}
	}
	collect(st.root)

	expectedADAnon := make(map[NodeID]struct{})
	for nid, sn := range exported {
		rn := t.arena.resolve(nid)
		if rn == nil || rn.cold == nil || rn.cold.semantics == nil {
			continue
		}
		ref := rn.cold.semantics.spec.activeDescendant
		if ref == nil {
			continue
		}
		targetID := t.refs[ref]
		targetSem, targetExported := exported[targetID]
		if !targetExported {
			if sn.activeDescendantID != "" {
				return mismatchf("exported host %d has dangling activeDescendantID %q for unexported target %d", nid, sn.activeDescendantID, targetID)
			}
			continue
		}
		if targetSem.id != "" {
			if sn.activeDescendantID != targetSem.id {
				return mismatchf("exported host %d activeDescendantID=%q, want explicit target ID %q", nid, sn.activeDescendantID, targetSem.id)
			}
			continue
		}
		expectedADAnon[targetID] = struct{}{}
		alias := st.anonAXIDByNode[targetID]
		if alias == "" || sn.activeDescendantID != alias {
			return mismatchf("exported host %d activeDescendantID=%q, want anon alias %q for target %d", nid, sn.activeDescendantID, alias, targetID)
		}
	}

	expectedRelAnon := make(map[NodeID]struct{})
	for nid, sn := range exported {
		rn := t.arena.resolve(nid)
		if rn == nil || rn.cold == nil || rn.cold.semantics == nil {
			continue
		}
		if err := checkHostExternalRelations(t, st, exported, nid, sn, rn, expectedADAnon, expectedRelAnon); err != nil {
			return err
		}
	}
	if err := verifyAnonAliasMap(st, exported, expectedADAnon, expectedRelAnon); err != nil {
		return err
	}
	if axEnabled && axRoot != nil {
		if err := verifyAXIDUniquenessAndAnonTargets(st.root, axRoot, st.anonAXIDByNode); err != nil {
			return err
		}
	}
	return nil
}

func verifyAXIDUniquenessAndAnonTargets(semRoot *semNode, axRoot *platform.AXNode, anonMap map[NodeID]string) error {
	seenAXIDs := make(map[string]struct{})
	var walk func(path string, sn *semNode, ax *platform.AXNode) error
	walk = func(path string, sn *semNode, ax *platform.AXNode) error {
		if (sn == nil) != (ax == nil) {
			return mismatchf("%s sem/ax nil mismatch: sem=%v ax=%v", path, sn == nil, ax == nil)
		}
		if sn == nil {
			return nil
		}
		if ax.ID != "" {
			if _, dup := seenAXIDs[ax.ID]; dup {
				return mismatchf("duplicate AXNode.ID %q in exported accessibility tree", ax.ID)
			}
			seenAXIDs[ax.ID] = struct{}{}
		}
		wantID := effectiveAXID(sn, anonMap)
		if ax.ID != wantID {
			return mismatchf("%s paired AXNode.ID = %q, want %q (nodeID=%d semID=%q)", path, ax.ID, wantID, sn.nodeID, sn.id)
		}
		if len(sn.children) != len(ax.Children) {
			return mismatchf("%s sem/ax children len mismatch: sem=%d ax=%d", path, len(sn.children), len(ax.Children))
		}
		for i := range sn.children {
			if err := walk(path+"/"+strconv.Itoa(i), sn.children[i], ax.Children[i]); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("root", semRoot, axRoot); err != nil {
		return err
	}
	for nid, alias := range anonMap {
		if _, ok := seenAXIDs[alias]; !ok {
			return mismatchf("anonAXIDByNode[%d]=%q missing from exported AX tree", nid, alias)
		}
	}
	return nil
}

func compareSemByID(m, r map[string]*semNode, mainToRef map[NodeID]NodeID) error {
	if len(m) != len(r) {
		return mismatchf("sem.tree.byID len main=%d ref=%d", len(m), len(r))
	}
	for id, mn := range m {
		rn, ok := r[id]
		if !ok || mn == nil || rn == nil {
			return mismatchf("sem.tree.byID[%q] presence mismatch", id)
		}
		if mainToRef[mn.nodeID] != rn.nodeID {
			return mismatchf("sem.tree.byID[%q] nodeID main=%d mapped=%d ref=%d", id, mn.nodeID, mainToRef[mn.nodeID], rn.nodeID)
		}
	}
	return nil
}

func compareSemNodeTrees(path string, m, r *semNode, mainToRef map[NodeID]NodeID, isRoot bool) error {
	if (m == nil) != (r == nil) {
		return mismatchf("%s semNode nil mismatch: main=%v ref=%v", path, m == nil, r == nil)
	}
	if m == nil {
		return nil
	}
	if isRoot {
		if m.nodeID != 0 || r.nodeID != 0 {
			return mismatchf("%s root semNode nodeID main=%d ref=%d, want 0", path, m.nodeID, r.nodeID)
		}
	} else if mainToRef[m.nodeID] != r.nodeID {
		return mismatchf("%s semNode nodeID main=%d mapped=%d ref=%d", path, m.nodeID, mainToRef[m.nodeID], r.nodeID)
	}
	if err := compareSemNodeFields(path, m, r); err != nil {
		return err
	}
	if len(m.children) != len(r.children) {
		return mismatchf("%s semNode children len main=%d ref=%d", path, len(m.children), len(r.children))
	}
	for i := range m.children {
		chPath := path + "/" + strconv.Itoa(i)
		if err := compareSemNodeTrees(chPath, m.children[i], r.children[i], mainToRef, false); err != nil {
			return err
		}
	}
	return nil
}

func compareSemNodeFields(path string, m, r *semNode) error {
	if m.id != r.id || m.role != r.role || m.label != r.label || m.value != r.value ||
		m.valueText != r.valueText || m.description != r.description || m.placeholder != r.placeholder ||
		m.activeDescendantID != r.activeDescendantID {
		return mismatchf("%s semNode text mismatch: main=(id=%q role=%q label=%q val=%q vt=%q desc=%q ph=%q ad=%q) ref=(id=%q role=%q label=%q val=%q vt=%q desc=%q ph=%q ad=%q)",
			path, m.id, m.role, m.label, m.value, m.valueText, m.description, m.placeholder, m.activeDescendantID,
			r.id, r.role, r.label, r.value, r.valueText, r.description, r.placeholder, r.activeDescendantID)
	}
	if !rectBitsEqual(m.bounds, r.bounds) || m.present != r.present || m.flags != r.flags || m.actionMask != r.actionMask ||
		m.checked != r.checked || m.hasPopup != r.hasPopup || m.orientation != r.orientation ||
		m.sortDirection != r.sortDirection || m.live != r.live || m.agentMeta != r.agentMeta {
		return mismatchf("%s semNode state mismatch: main=(bounds=%+v pres=0x%x flags=0x%x acts=0x%x agent=0x%x) ref=(bounds=%+v pres=0x%x flags=0x%x acts=0x%x agent=0x%x)",
			path, m.bounds, m.present, m.flags, m.actionMask, m.agentMeta, r.bounds, r.present, r.flags, r.actionMask, r.agentMeta)
	}
	if (m.rare == nil) != (r.rare == nil) {
		return mismatchf("%s semNode rare nil mismatch: main=%v ref=%v", path, m.rare == nil, r.rare == nil)
	}
	if m.rare == nil {
		return nil
	}
	mr, rr := m.rare, r.rare
	if mr.level != rr.level {
		return mismatchf("%s semNode level mismatch: main=%d ref=%d", path, mr.level, rr.level)
	}
	if m.present&semHasRange != 0 && (math.Float64bits(mr.minVal) != math.Float64bits(rr.minVal) || math.Float64bits(mr.maxVal) != math.Float64bits(rr.maxVal)) {
		return mismatchf("%s semNode range mismatch: main=(%v,%v) ref=(%v,%v)", path, mr.minVal, mr.maxVal, rr.minVal, rr.maxVal)
	}
	if mr.index != rr.index || mr.count != rr.count || mr.rowIndex != rr.rowIndex ||
		mr.columnIndex != rr.columnIndex || mr.rowCount != rr.rowCount || mr.columnCount != rr.columnCount {
		return mismatchf("%s semNode coords mismatch", path)
	}
	if !slices.Equal(mr.inlineSemantics, rr.inlineSemantics) {
		return mismatchf("%s semNode inlineSemantics mismatch", path)
	}
	if !slices.Equal(mr.labelledByIDs, rr.labelledByIDs) {
		return mismatchf("%s semNode labelledByIDs mismatch", path)
	}
	if !slices.Equal(mr.describedByIDs, rr.describedByIDs) {
		return mismatchf("%s semNode describedByIDs mismatch", path)
	}
	if mr.hasOptions != rr.hasOptions || !slices.Equal(mr.options, rr.options) {
		return mismatchf("%s semNode options mismatch", path)
	}
	if !slices.Equal(mr.namedActions, rr.namedActions) {
		return mismatchf("%s semNode namedActions mismatch", path)
	}
	return nil
}

func equalFloat64Ptr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Float64bits(*a) == math.Float64bits(*b)
}

func equalBoolPtr(a, b *bool) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func compareAXNodeTrees(path string, m, r *platform.AXNode) error {
	if (m == nil) != (r == nil) {
		return mismatchf("%s axNode nil mismatch: main=%v ref=%v", path, m == nil, r == nil)
	}
	if m == nil {
		return nil
	}
	if err := compareAXNodeFields(path, m, r); err != nil {
		return err
	}
	if len(m.Children) != len(r.Children) {
		return mismatchf("%s axNode children len main=%d ref=%d", path, len(m.Children), len(r.Children))
	}
	for i := range m.Children {
		chPath := path + "/" + strconv.Itoa(i)
		if err := compareAXNodeTrees(chPath, m.Children[i], r.Children[i]); err != nil {
			return err
		}
	}
	return nil
}

func compareAXNodeFields(path string, m, r *platform.AXNode) error {
	if m.ID != r.ID || m.Role != r.Role || m.Label != r.Label || m.Value != r.Value ||
		m.ValueText != r.ValueText || m.Description != r.Description || m.Placeholder != r.Placeholder ||
		m.Orientation != r.Orientation || m.SortDirection != r.SortDirection || m.Live != r.Live ||
		m.ActiveDescendantID != r.ActiveDescendantID || m.HasPopup != r.HasPopup {
		return mismatchf("%s axNode text mismatch", path)
	}
	if !float32Equal(m.X, r.X) || !float32Equal(m.Y, r.Y) || !float32Equal(m.W, r.W) || !float32Equal(m.H, r.H) ||
		!float32Equal(m.ShiftX, r.ShiftX) || !float32Equal(m.ShiftY, r.ShiftY) ||
		m.Scroller != r.Scroller || m.Checked != r.Checked || m.Disabled != r.Disabled ||
		m.ReadOnly != r.ReadOnly || m.Focused != r.Focused || m.Selected != r.Selected ||
		m.Secure != r.Secure || m.Modal != r.Modal || m.Busy != r.Busy ||
		m.Required != r.Required || m.Invalid != r.Invalid || m.Editable != r.Editable ||
		m.Multiline != r.Multiline || m.HighlightableSuggestion != r.HighlightableSuggestion ||
		m.LiveAtomic != r.LiveAtomic || m.Level != r.Level || m.GridView != r.GridView ||
		m.Multiselectable != r.Multiselectable ||
		m.LabelFromRelation != r.LabelFromRelation ||
		m.DescFromRelation != r.DescFromRelation {
		return mismatchf("%s axNode state mismatch", path)
	}
	if !equalFloat64Ptr(m.Min, r.Min) || !equalFloat64Ptr(m.Max, r.Max) ||
		!equalBoolPtr(m.Expanded, r.Expanded) ||
		!equalIntPtr(m.Index, r.Index) || !equalIntPtr(m.Count, r.Count) ||
		!equalIntPtr(m.RowCount, r.RowCount) || !equalIntPtr(m.ColumnCount, r.ColumnCount) ||
		!equalIntPtr(m.RowIndex, r.RowIndex) || !equalIntPtr(m.ColumnIndex, r.ColumnIndex) ||
		!slices.Equal(m.Actions, r.Actions) ||
		!slices.Equal(m.LabelledByIDs, r.LabelledByIDs) ||
		!slices.Equal(m.DescribedByIDs, r.DescribedByIDs) {
		return mismatchf("%s axNode ptr/actions mismatch", path)
	}
	return nil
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
		rid, okR := refTree.refs[r]
		mapped, okM, match := nodeMappedTo(mainToRef, mid, rid, okR)
		if !match {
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
		var refHostID NodeID
		if sgk.hostID != 0 {
			var ok bool
			refHostID, ok = mainToRef[sgk.hostID]
			if !ok {
				return mismatchf("globalKeys deferred host %d missing in mainToRef", sgk.hostID)
			}
		}
		refSGK := scopedGlobalKey{hostID: refHostID, key: sgk.key}
		rid, okR := refGKs[refSGK]
		mapped, okM, match := nodeMappedTo(mainToRef, mid, rid, okR)
		if !match {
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
	if a.ClipDepth() != 0 || a.LayerDepth() != 0 || a.PrivateDepth() != 0 ||
		b.ClipDepth() != 0 || b.LayerDepth() != 0 || b.PrivateDepth() != 0 {
		return mismatchf("scene stack depth non-zero: main=(%d,%d,%d) ref=(%d,%d,%d)",
			a.ClipDepth(), a.LayerDepth(), a.PrivateDepth(),
			b.ClipDepth(), b.LayerDepth(), b.PrivateDepth())
	}
	if a.Width != b.Width || a.Height != b.Height ||
		!sceneColorEqual(a.Clear, b.Clear) ||
		!sceneTransformEqual(a.Transform(), b.Transform()) ||
		a.HasRedaction() != b.HasRedaction() ||
		a.HasHostPrivate() != b.HasHostPrivate() {
		return mismatchf("scene header mismatch: main=(%dx%d %+v %+v redact=%v hostPriv=%v) ref=(%dx%d %+v %+v redact=%v hostPriv=%v)",
			a.Width, a.Height, a.Clear, a.Transform(), a.HasRedaction(), a.HasHostPrivate(),
			b.Width, b.Height, b.Clear, b.Transform(), b.HasRedaction(), b.HasHostPrivate())
	}
	if !slices.Equal(a.Cmds, b.Cmds) || !a.CmdPrivacyEqual(b) {
		return mismatchf("scene Cmds/privacy mismatch: main=%d ref=%d", len(a.Cmds), len(b.Cmds))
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
