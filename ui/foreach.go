package ui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ForEachElement expands a ListModel[T] transparently into its parent
// container's children without inserting an extra wrapper layout node.
// Create it with ForEach.
type ForEachElement[T any] struct {
	model    ListModel[T]
	row      func(cx *Cx, item T) Element
	scope    string
	hasScope bool
}

func (*ForEachElement[T]) isElement() {}

// ForEach returns a reactive collection builder that expands model's items as
// direct children of a container element (such as Div).
//
// Each item is identified by model.Key(i) (non-empty and containing no "/"),
// receiving an independent incremental build boundary, layout slot scope, and
// KeyedState lifetime. When model is a *Model[T] or embeds ModelNotifier, row
// updates rebuild only the changed row and structural mutations splice only
// affected rows while keeping unchanged row subtrees and state intact. Passing
// a nil row function panics; passing a nil model renders zero children.
func ForEach[T any](model ListModel[T], row func(cx *Cx, item T) Element) *ForEachElement[T] {
	if row == nil {
		panic("ui: ForEach row function is nil")
	}
	return &ForEachElement[T]{model: model, row: row}
}

// ID assigns an optional scope segment (containing no "/") to isolate this
// ForEach's row IDs from sibling ForEach elements inside the same container,
// without creating an extra layout box.
func (f *ForEachElement[T]) ID(scope string) *ForEachElement[T] {
	f.scope = scope
	f.hasScope = true
	return f
}

type forEachElement interface {
	Element
	forEachSpec(parentScope string) (forEachModelAdapter, string, error)
}

type forEachModelAdapter interface {
	len() int
	key(i int) string
	buildRow(cx *Cx, i int) Element
	notifier() *ModelNotifier
	keyedVersion() keyedVersionModel
	verifyKeys(w *windowRuntime) ([]string, bool)
}

// fullEvaluationKeyer is implemented by derived models, which can evaluate
// their keys from the source without their incremental cache.
type fullEvaluationKeyer interface {
	fullEvaluationKeys(w *windowRuntime) []string
}

type forEachTypedAdapter[T any] struct {
	model ListModel[T]
	row   func(cx *Cx, item T) Element
}

func (a forEachTypedAdapter[T]) len() int {
	if a.model == nil {
		return 0
	}
	return a.model.Len()
}

func (a forEachTypedAdapter[T]) key(i int) string {
	return a.model.Key(i)
}

func (a forEachTypedAdapter[T]) buildRow(cx *Cx, i int) Element {
	item := a.model.Item(i)
	if cx != nil && cx.w != nil && cx.w.closed {
		return nil
	}
	return a.row(cx, item)
}

func (a forEachTypedAdapter[T]) notifier() *ModelNotifier {
	if om, ok := a.model.(observableListModel); ok {
		return om.modelNotifier()
	}
	return nil
}

// verifyKeys returns the keys a full rebuild sees during incremental
// verification: a derived model's read-only full evaluation rather than its
// incremental cache (§4.7). It reports false for other models.
func (a forEachTypedAdapter[T]) verifyKeys(w *windowRuntime) ([]string, bool) {
	if m, ok := a.model.(fullEvaluationKeyer); ok {
		return m.fullEvaluationKeys(w), true
	}
	return nil, false
}

// forEachVerifyKeys returns the verification keys of adapter while w replays
// a full rebuild, and false otherwise.
func forEachVerifyKeys(w *windowRuntime, adapter forEachModelAdapter) ([]string, bool) {
	if !w.verifying() {
		return nil, false
	}
	return adapter.verifyKeys(w)
}

// rowVersionByKey is the incremental row version of key, or 0 when the
// incremental model lacks it, so a full rebuild in another order compares
// rows by key.
func rowVersionByKey(km keyedVersionModel, key string, hint int) uint64 {
	if i := km.indexByRowKey(key, hint); i >= 0 {
		return km.rowVersionAt(i)
	}
	return 0
}

func (a forEachTypedAdapter[T]) keyedVersion() keyedVersionModel {
	if km, ok := a.model.(keyedVersionModel); ok {
		return km
	}
	return nil
}

func (f *ForEachElement[T]) forEachSpec(parentScope string) (forEachModelAdapter, string, error) {
	if f.hasScope {
		if strings.Contains(f.scope, "/") {
			return nil, "", fmt.Errorf("element ID %q must not contain '/'", f.scope)
		}
		if f.scope != "" {
			return forEachTypedAdapter[T]{model: f.model, row: f.row}, joinID(parentScope, f.scope), nil
		}
	}
	return forEachTypedAdapter[T]{model: f.model, row: f.row}, parentScope, nil
}

type forEachSlotKey struct {
	owner     *viewEntry
	scope     string
	parentKey layoutKey
	index     int
	depth     uint8
}

type forEachRowEntry struct {
	slot   *forEachSlot
	key    string
	comp   *forEachRowComp
	scope  string
	prefix string

	committedPos   int
	committedVer   uint64
	committedNode  *node
	committedCache *viewBuildCache
	committedBuilt builtComponent

	stagedValid bool
	stagedPos   int
	stagedVer   uint64
	stagedNode  *node
	stagedCache *viewBuildCache
}

func (e *forEachRowEntry) currentNode() *node {
	if e.committedCache != nil {
		return e.committedCache.root
	}
	return e.committedNode
}

func (e *forEachRowEntry) activePos() int {
	if e.stagedValid {
		return e.stagedPos
	}
	return e.committedPos
}

func (e *forEachRowEntry) activeVersion() uint64 {
	if e.stagedValid {
		return e.stagedVer
	}
	return e.committedVer
}

func (e *forEachRowEntry) activeCache() *viewBuildCache {
	if e.stagedValid {
		return e.stagedCache
	}
	return e.committedCache
}

func (e *forEachRowEntry) activeNode() *node {
	if e.stagedValid {
		if e.stagedCache != nil {
			return e.stagedCache.root
		}
		return e.stagedNode
	}
	return e.currentNode()
}

type forEachRowComp struct {
	entry *forEachRowEntry
}

func (*forEachRowComp) isElement() {}
func (*forEachRowComp) component() {}

func (r *forEachRowComp) Build(cx *Cx) Element {
	e := r.entry
	s := e.slot
	idx := e.stagedPos
	if !e.stagedValid {
		idx = e.committedPos
	}
	a := s.stagedAdapter
	if a == nil {
		a = s.committedAdapter
	}
	if km := a.keyedVersion(); km != nil {
		idx = km.indexByRowKey(e.key, idx)
	}
	if n := a.notifier(); n != nil {
		n.trackRowKey(cx, e.key, nil)
	}
	if idx < 0 || idx >= a.len() {
		return nil
	}
	return a.buildRow(cx, idx)
}

type forEachSlot struct {
	slotKey forEachSlotKey
	index   int // declaration child index in parent Div

	committedValid    bool
	committedAdapter  forEachModelAdapter
	committedNotifier *ModelNotifier
	committedSeq      uint64
	committedStart    int
	committedEnd      int
	committedRows     []*forEachRowEntry
	committedByKey    map[string]*forEachRowEntry
	committedBuilt    builtComponent
	committedLocalGen uint64

	staged            bool
	stagedFresh       bool
	stagedRebuilt     bool
	stagedSpliced     bool
	stagedHasRange    bool
	stagedAdapter     forEachModelAdapter
	stagedNotifier    *ModelNotifier
	stagedSeq         uint64
	stagedLocalGen    uint64
	stagedStart       int
	stagedEnd         int
	stagedRows        []*forEachRowEntry
	stagedByKey       map[string]*forEachRowEntry
	stagedAdded       []*forEachRowEntry
	stagedRemoved     []*forEachRowEntry
	stagedDirtyRows   []*forEachRowEntry
	stagedBuiltNodes  []*node
	stagedCachedViews []*viewBuildCache
	hasSavedBuilt     bool
	savedBuilt        builtComponent
	savedLocalGen     uint64
}

func (*forEachSlot) isElement() {}
func (*forEachSlot) component() {}

func (s *forEachSlot) activeStart() int {
	if s.stagedHasRange {
		return s.stagedStart
	}
	return s.committedStart
}

func (s *forEachSlot) activeEnd() int {
	if s.stagedHasRange {
		return s.stagedEnd
	}
	return s.committedEnd
}

func (s *forEachSlot) activeAdapter() forEachModelAdapter {
	if (s.stagedRebuilt || s.stagedSpliced) && s.stagedAdapter != nil {
		return s.stagedAdapter
	}
	return s.committedAdapter
}

func (s *forEachSlot) activeLocalGen() uint64 {
	if s.stagedRebuilt || s.stagedSpliced {
		return s.stagedLocalGen
	}
	return s.committedLocalGen
}

type forEachReplayBase struct {
	rows     []*forEachRowEntry
	byKey    map[string]*forEachRowEntry
	seq      uint64
	notifier *ModelNotifier
	valid    bool
}

func (s *forEachSlot) replayBase() forEachReplayBase {
	if s == nil {
		return forEachReplayBase{}
	}
	if (s.stagedRebuilt || s.stagedSpliced) && s.stagedByKey != nil {
		return forEachReplayBase{
			rows:     s.stagedRows,
			byKey:    s.stagedByKey,
			seq:      s.stagedSeq,
			notifier: s.stagedNotifier,
			valid:    true,
		}
	}
	if s.committedValid {
		return forEachReplayBase{
			rows:     s.committedRows,
			byKey:    s.committedByKey,
			seq:      s.committedSeq,
			notifier: s.committedNotifier,
			valid:    true,
		}
	}
	return forEachReplayBase{}
}

type forEachReplayPlan struct {
	work             []*forEachRowEntry
	curSeq           uint64
	usedDeltas       bool
	notifierSwitched bool
	unprovable       bool
	rebuildAllRows   bool
}

func forEachRowPrefix(index int, key string) string {
	// A key may itself contain a kind and anonymous child path (e.g. "a:0#0").
	// Only '/' is reserved, so use it to terminate the key in the layout path.
	return "$fe" + strconv.Itoa(index) + ":" + key + "/"
}

func (w *windowRuntime) stageForEachSlot(s *forEachSlot) {
	if !s.staged {
		s.staged = true
		w.stagedForEaches = append(w.stagedForEaches, s)
	}
}

func (w *windowRuntime) commitForEaches() {
	if len(w.stagedForEaches) == 0 {
		return
	}
	for _, s := range w.stagedForEaches {
		e := w.views[s.slotKey.owner.view]
		if e == s.slotKey.owner {
			if r, ok := e.comps[s]; ok {
				s.committedBuilt = r
			}
		}
		var prevRows []*forEachRowEntry
		if s.stagedRebuilt {
			prevRows = s.committedRows
			s.committedValid = true
			s.committedAdapter = s.stagedAdapter
			s.committedNotifier = s.stagedNotifier
			s.committedSeq = s.stagedSeq
			s.committedLocalGen = s.stagedLocalGen
			s.committedRows = s.stagedRows
			s.committedByKey = s.stagedByKey
			for i, row := range s.committedRows {
				row.committedPos = i
				if row.stagedValid {
					row.committedVer = row.stagedVer
					row.committedCache = row.stagedCache
					row.committedNode = row.currentNode()
				}
				if e == s.slotKey.owner {
					if rr, ok := e.comps[row.comp]; ok {
						row.committedBuilt = rr
					}
				}
				row.stagedValid = false
				row.stagedPos = 0
				row.stagedVer = 0
				row.stagedNode = nil
				row.stagedCache = nil
			}
		} else if len(s.stagedDirtyRows) != 0 {
			for _, row := range s.stagedDirtyRows {
				row.committedVer = row.stagedVer
				row.committedCache = row.stagedCache
				row.committedNode = row.currentNode()
				if e == s.slotKey.owner {
					if rr, ok := e.comps[row.comp]; ok {
						row.committedBuilt = rr
					}
				}
				row.stagedValid = false
				row.stagedPos = 0
				row.stagedVer = 0
				row.stagedNode = nil
				row.stagedCache = nil
			}
		}
		if s.stagedHasRange {
			s.committedStart = s.stagedStart
			s.committedEnd = s.stagedEnd
		}
		releaseRow := func(rem *forEachRowEntry) {
			if rem == nil {
				return
			}
			if e == s.slotKey.owner {
				if r, ok := e.comps[rem.comp]; ok {
					w.releaseComponent(componentUse{e, rem.comp}, r)
					w.replaceBuild(r.build)
				} else {
					w.unmanageComponent(e, rem.comp)
					w.forgetKeyedUses(e.view, rem.comp)
					w.dropComponentValues(e.view, rem.comp)
				}
			}
			rem.stagedValid = false
			rem.committedCache = nil
			rem.committedNode = nil
			rem.stagedCache = nil
			rem.stagedNode = nil
		}
		for _, rem := range prevRows {
			if s.committedByKey[rem.key] != rem {
				releaseRow(rem)
			}
		}
		for _, added := range s.stagedAdded {
			if s.committedByKey[added.key] != added {
				releaseRow(added)
			}
		}
		s.clearStaged()
	}
	clear(w.stagedForEaches)
	w.stagedForEaches = w.stagedForEaches[:0]
}

func replayForEachDeltas(committed []*forEachRowEntry, deltas []modelDelta, expectedLen int) (work, removed []*forEachRowEntry, ok bool) {
	work = make([]*forEachRowEntry, len(committed))
	copy(work, committed)
	for _, dt := range deltas {
		switch dt.kind {
		case modelDeltaInsert:
			if dt.index < 0 || dt.index > len(work) || dt.count < 0 {
				return nil, nil, false
			}
			if dt.count > 0 {
				work = slices.Insert(work, dt.index, make([]*forEachRowEntry, dt.count)...)
			}
		case modelDeltaRemove:
			if dt.index < 0 || dt.count < 0 || dt.index+dt.count > len(work) {
				return nil, nil, false
			}
			if dt.count > 0 {
				for i := dt.index; i < dt.index+dt.count; i++ {
					if rem := work[i]; rem != nil {
						removed = append(removed, rem)
					}
				}
				work = slices.Delete(work, dt.index, dt.index+dt.count)
			}
		case modelDeltaMove:
			if dt.index < 0 || dt.index >= len(work) || dt.count < 0 || dt.count >= len(work) {
				return nil, nil, false
			}
			if dt.index != dt.count {
				item := work[dt.index]
				if dt.index < dt.count {
					copy(work[dt.index:dt.count], work[dt.index+1:dt.count+1])
				} else {
					copy(work[dt.count+1:dt.index+1], work[dt.count:dt.index])
				}
				work[dt.count] = item
			}
		case modelDeltaSwap:
			if dt.index < 0 || dt.index >= len(work) || dt.count < 0 || dt.count >= len(work) {
				return nil, nil, false
			}
			work[dt.index], work[dt.count] = work[dt.count], work[dt.index]
		default:
			return nil, nil, false
		}
	}
	if len(work) != expectedLen {
		return nil, nil, false
	}
	return work, removed, true
}

func (base forEachReplayBase) replay(n *ModelNotifier, expectedLen int) (work, removed []*forEachRowEntry, curSeq uint64, ok bool) {
	if n == nil {
		return nil, nil, 0, false
	}
	curSeq = n.logSeq
	if !base.valid || n != base.notifier || curSeq < base.seq {
		return nil, nil, curSeq, false
	}
	if curSeq == base.seq {
		if len(base.rows) != expectedLen {
			return nil, nil, curSeq, false
		}
		return base.rows, nil, curSeq, true
	}
	deltas, seq, canReplay := n.deltasSince(base.seq)
	if !canReplay {
		return nil, nil, seq, false
	}
	work, removed, ok = replayForEachDeltas(base.rows, deltas, expectedLen)
	return work, removed, seq, ok
}

func (base forEachReplayBase) plan(n *ModelNotifier, km keyedVersionModel, expectedLen int, outerChanged bool) forEachReplayPlan {
	var p forEachReplayPlan
	if n != nil {
		if base.valid && n != base.notifier {
			p.notifierSwitched = true
		}
		if km == nil && !outerChanged {
			p.work, _, p.curSeq, p.usedDeltas = base.replay(n, expectedLen)
		} else {
			p.curSeq = n.logSeq
		}
	} else if base.valid && base.notifier != nil {
		p.notifierSwitched = true
	}
	p.unprovable = km == nil && n != nil && base.valid && !outerChanged && !p.usedDeltas
	p.rebuildAllRows = outerChanged || p.notifierSwitched || (km == nil && n == nil) || p.unprovable
	return p
}

func (base forEachReplayBase) selectRow(i int, k string, p forEachReplayPlan, outerChanged bool) (entry *forEachRowEntry, mismatchDirty bool) {
	if p.usedDeltas && !outerChanged {
		if i < len(p.work) {
			if cand := p.work[i]; cand != nil {
				if cand.key == k {
					return cand, false
				}
				return base.byKey[k], true
			}
		}
		return nil, false
	}
	return base.byKey[k], false
}

func (w *windowRuntime) rollbackForEaches() {
	if len(w.stagedForEaches) == 0 {
		return
	}
	var undo map[retiredChildGroupKey]struct{}
	var liveParents map[*viewEntry]map[uint64]bool
	for i := len(w.stagedForEaches) - 1; i >= 0; i-- {
		s := w.stagedForEaches[i]
		e := s.slotKey.owner
		if !s.committedValid || s.stagedFresh {
			delete(w.forEaches, s.slotKey)
			if e != nil && w.views[e.view] == e {
				if r, ok := e.comps[s]; ok {
					w.releaseComponent(componentUse{e, s}, r)
				} else {
					w.unmanageComponent(e, s)
					w.forgetKeyedUses(e.view, s)
					w.dropComponentValues(e.view, s)
				}
			}
			for _, row := range s.stagedAdded {
				if e != nil && w.views[e.view] == e {
					if r, ok := e.comps[row.comp]; ok {
						w.releaseComponent(componentUse{e, row.comp}, r)
					} else {
						w.unmanageComponent(e, row.comp)
						w.forgetKeyedUses(e.view, row.comp)
						w.dropComponentValues(e.view, row.comp)
					}
				}
				row.stagedValid = false
				row.stagedPos = 0
				row.stagedVer = 0
				row.stagedNode = nil
				row.stagedCache = nil
			}
		} else {
			for _, row := range s.stagedAdded {
				if s.committedByKey[row.key] == row {
					continue
				}
				if e != nil && w.views[e.view] == e {
					if r, ok := e.comps[row.comp]; ok {
						w.releaseComponent(componentUse{e, row.comp}, r)
					} else {
						w.unmanageComponent(e, row.comp)
						w.forgetKeyedUses(e.view, row.comp)
						w.dropComponentValues(e.view, row.comp)
					}
				}
				row.stagedValid = false
				row.stagedPos = 0
				row.stagedVer = 0
				row.stagedNode = nil
				row.stagedCache = nil
			}
			if undo == nil && (len(s.committedRows) != 0 || s.hasSavedBuilt || s.committedBuilt.output != 0) {
				undo = make(map[retiredChildGroupKey]struct{}, len(s.committedRows)+1)
			}
			for _, row := range s.committedRows {
				if e != nil && w.views[e.view] == e && row.committedBuilt.output != 0 {
					w.restoreComponentOwnership(e, row.comp, row.committedBuilt.parentOutput, row.committedBuilt.output, undo, &liveParents)
					restored := row.committedBuilt
					cur, ok := e.comps[row.comp]
					restored.dirty = restored.dirty || !ok || cur.dirty || cur.output != restored.output
					e.comps[row.comp] = restored
					w.staleView(row.committedBuilt.build)
				}
				row.stagedValid = false
				row.stagedPos = 0
				row.stagedVer = 0
				row.stagedNode = nil
				row.stagedCache = nil
			}
			if e != nil && w.views[e.view] == e {
				if s.hasSavedBuilt {
					w.restoreComponentOwnership(e, s, s.savedBuilt.parentOutput, s.savedBuilt.output, undo, &liveParents)
					restored := s.savedBuilt
					restored.dirty = true
					e.comps[s] = restored
					s.committedLocalGen = s.savedLocalGen
				} else if s.committedBuilt.output != 0 {
					w.restoreComponentOwnership(e, s, s.committedBuilt.parentOutput, s.committedBuilt.output, undo, &liveParents)
					restored := s.committedBuilt
					restored.dirty = true
					e.comps[s] = restored
				}
				w.staleView(e.comps[s].build)
			}
		}
		s.clearStaged()
	}
	w.undoRetiredComponentGroups(undo)
	clear(w.stagedForEaches)
	w.stagedForEaches = w.stagedForEaches[:0]
}

func (s *forEachSlot) clearStaged() {
	s.staged = false
	s.stagedFresh = false
	s.stagedRebuilt = false
	s.stagedSpliced = false
	s.stagedHasRange = false
	s.stagedAdapter = nil
	s.stagedNotifier = nil
	s.stagedSeq = 0
	s.stagedLocalGen = 0
	s.stagedRows = nil
	s.stagedByKey = nil
	clear(s.stagedAdded)
	s.stagedAdded = s.stagedAdded[:0]
	clear(s.stagedRemoved)
	s.stagedRemoved = s.stagedRemoved[:0]
	clear(s.stagedDirtyRows)
	s.stagedDirtyRows = s.stagedDirtyRows[:0]
	clear(s.stagedBuiltNodes)
	s.stagedBuiltNodes = s.stagedBuiltNodes[:0]
	s.stagedCachedViews = nil
	s.hasSavedBuilt = false
	s.savedBuilt = builtComponent{}
	s.savedLocalGen = 0
}

type forEachEvalStamp struct {
	pass     uint64
	local    uint64
	uncached bool
}

func forEachEvalVerifyKey(key forEachSlotKey) string {
	return "ForEachEval:" + key.scope + "|" + key.parentKey.id + "#" + key.parentKey.path + "|" +
		strconv.Itoa(key.index) + "|" + strconv.Itoa(int(key.depth))
}

func forEachUncachedKeysVerifyKey(scope string, parentKey layoutKey, childIdx, depth int) string {
	return "ForEachKeys:" + scope + "|" + parentKey.id + "#" + parentKey.path + "|" +
		strconv.Itoa(childIdx) + "|" + strconv.Itoa(depth)
}

func (b *builder) validateForEachKey(feScope string, i int, k string) bool {
	if k == "" {
		b.errorf("ForEach key at index %d %s must not be empty", i, atScope(feScope))
		return false
	}
	if strings.Contains(k, "/") {
		b.errorf("ForEach key %q %s must not contain '/'", k, atScope(feScope))
		return false
	}
	return true
}

func (b *builder) validateForEachKeys(feScope string, n int, keyAt func(int) string) ([]string, bool) {
	rowKeys := make([]string, n)
	seen := make(map[string]struct{}, n)
	ok := true
	for i := range n {
		k := keyAt(i)
		if !b.validateForEachKey(feScope, i, k) {
			ok = false
			continue
		}
		if _, dup := seen[k]; dup {
			b.errorf("duplicate ForEach key %q %s", k, atScope(feScope))
			ok = false
			continue
		}
		seen[k] = struct{}{}
		rowKeys[i] = k
	}
	return rowKeys, ok
}

func (b *builder) checkForEachKeyOrder(feScope string, wantCount int, wantKey func(int) string, got []string, countFmt, keyFmt string) bool {
	if wantCount != len(got) {
		b.errorf(countFmt, atScope(feScope), wantCount, len(got))
		return false
	}
	for i, k := range got {
		if wantKey(i) != k {
			b.errorf(keyFmt, atScope(feScope), i, wantKey(i), k)
			return false
		}
	}
	return true
}

func (b *builder) buildForEachChild(fe forEachElement, parent *node, owner View, scope string, ts textStyle, disabled bool, childIdx int) {
	adapter, feScope, err := fe.forEachSpec(scope)
	if err != nil {
		b.errs = append(b.errs, err)
		return
	}
	w := b.w
	e := w.views[owner]
	if b.tree != w.tree || e == nil {
		b.buildForEachUncached(adapter, parent, owner, feScope, ts, disabled, childIdx)
		return
	}
	parentKey := b.slotOf(parent).key
	slotKey := forEachSlotKey{
		owner:     e,
		scope:     feScope,
		parentKey: parentKey,
		index:     childIdx,
		depth:     uint8(b.compDepth),
	}
	if w.verifying() {
		b.buildForEachVerify(adapter, slotKey, parent, owner, feScope, ts, disabled, childIdx)
		return
	}
	uncached := len(b.viewBuilds) == 0
	if w.verify != nil {
		verifyPureValue(w, forEachEvalVerifyKey(slotKey), func() forEachEvalStamp {
			return forEachEvalStamp{pass: w.passSeq, local: b.localCallbackGen, uncached: uncached}
		})
	}
	if uncached {
		b.buildForEachUncached(adapter, parent, owner, feScope, ts, disabled, childIdx)
		return
	}

	if w.forEaches == nil {
		w.forEaches = make(map[forEachSlotKey]*forEachSlot)
	}
	s := w.forEaches[slotKey]
	base := s.replayBase()
	fresh := false
	if s == nil {
		s = &forEachSlot{slotKey: slotKey, index: childIdx}
		w.forEaches[slotKey] = s
		fresh = true
	}
	w.stageForEachSlot(s)
	if fresh {
		s.stagedFresh = true
	}

	outer := b.viewBuilds[len(b.viewBuilds)-1]
	ownerOutput := b.parentOutput(owner, e)
	r, found := e.comps[s]
	rememberChild := b.componentOwner == e.view && (!found || r.parentOutput != ownerOutput)
	if found && !s.hasSavedBuilt {
		s.hasSavedBuilt = true
		s.savedBuilt = r
		s.savedLocalGen = s.committedLocalGen
	}
	activeLocalGen := s.activeLocalGen()
	outerChanged := !found || r.output == 0 || r.parentOutput != ownerOutput || r.scope != feScope ||
		activeLocalGen != b.localCallbackGen ||
		(r.readDirection != LayoutDirectionAutomatic && r.readDirection != ts.layoutDirection) ||
		(r.readTheme && !themesEqual(r.theme, b.th))
	km := adapter.keyedVersion()
	if w.verifyValueReaders != nil {
		w.checkValueVersions(valueReaderKey{owner, s, valueBuild})
	}

	// Track only structural notifications on this ForEach boundary before calling Len/notifier.
	b.pushBoundary(owner, s)
	defer b.popBoundary()
	w.beginValueReads(valueReaderKey{owner, s, valueBuild})
	feCx := &Cx{
		w:              w,
		view:           owner,
		scope:          feScope,
		scoped:         true,
		trackDeps:      true,
		direction:      ts.layoutDirection,
		th:             b.th,
		valuePhase:     valueBuild,
		valueComponent: s,
	}
	n := adapter.len()
	notifier := adapter.notifier()
	if notifier != nil {
		notifier.syncBeforeRead(feCx)
		if w.closed {
			return
		}
		notifier.trackSource(feCx, &notifier.structSrc, nil)
	}
	if w.closed {
		return
	}
	plan := base.plan(notifier, km, n, outerChanged)
	if w.verify != nil && !w.verify.replaying && plan.rebuildAllRows {
		if w.verify.forEachFull == nil {
			w.verify.forEachFull = make(map[*forEachSlot]bool)
		}
		w.verify.forEachFull[s] = true
	}

	feOutput := r.output
	if outerChanged || feOutput == 0 {
		if r.output != 0 {
			w.retireComponentChildren(e, r.output)
		}
		w.outputs++
		feOutput = w.outputs
	}

	in := b.viewInput(parent, feScope, ts, disabled)
	in.parentKey = parentKey
	in.index = childIdx

	feCache := &viewBuildCache{
		view:       e.view,
		component:  s,
		outer:      outer,
		input:      in,
		rendered:   e.rendered,
		output:     feOutput,
		safe:       b.tree == w.tree,
		used:       w.passSeq,
		imageEpoch: imageResizes.Load(),
	}
	if feCache.safe {
		feCache.valueBoundaries = 1
	}

	prevBuild := r.build
	r = builtComponent{
		scope:         feScope,
		readDirection: LayoutDirectionAutomatic,
		direction:     ts.layoutDirection,
		theme:         b.th,
		build:         feCache,
		parentOutput:  ownerOutput,
		output:        feOutput,
		seen:          w.gen,
		seenPass:      w.passSeq,
	}
	if e.comps == nil {
		e.comps = map[Element]builtComponent{}
	}
	e.comps[s] = r
	w.componentCacheVisits++
	if rememberChild {
		w.rememberComponentChild(e, ownerOutput, s)
	}
	w.manageComponent(e, s)
	b.trackDynamicComponent(e, s)
	w.staleView(prevBuild)

	s.stagedAdapter = adapter
	s.stagedLocalGen = b.localCallbackGen

	startChild := len(parent.children)
	s.stagedHasRange = true
	s.stagedStart = startChild

	newRows := make([]*forEachRowEntry, 0, n)
	newByKey := make(map[string]*forEachRowEntry, n)
	newViews := make([]*viewBuildCache, 0, n)

	startVerify := w.verifyStart()
	doneVerify := w.verifyViewBuild(&feCache.verify)

	b.viewBuilds = append(b.viewBuilds, feCache)
	b.pushViewSeenAt()
	prevOwner, prevOutput := b.componentOwner, b.componentOutputID
	prevScope := b.enterCached(feOutput)
	b.componentOwner, b.componentOutputID = owner, feOutput
	b.compDepth++

	for i := range n {
		if w.closed {
			break
		}
		k := adapter.key(i)
		if w.closed {
			break
		}
		if !b.validateForEachKey(feScope, i, k) {
			continue
		}
		if newByKey[k] != nil {
			b.errorf("duplicate ForEach key %q %s", k, atScope(feScope))
			continue
		}
		entry, forceRowDirty := base.selectRow(i, k, plan, outerChanged)
		var prevCache *viewBuildCache
		if entry != nil {
			prevCache = entry.activeCache()
		}
		var prevVer, curVer uint64
		if km != nil {
			curVer = km.rowVersionAt(i)
			if w.closed {
				break
			}
		}
		if entry != nil {
			prevVer = entry.activeVersion()
		}
		if entry == nil {
			entry = &forEachRowEntry{
				slot:   s,
				key:    k,
				scope:  joinID(feScope, k),
				prefix: forEachRowPrefix(s.index, k),
			}
			entry.comp = &forEachRowComp{entry: entry}
			s.stagedAdded = append(s.stagedAdded, entry)
		} else if rr, ok := e.comps[entry.comp]; ok {
			if plan.rebuildAllRows || forceRowDirty || (km != nil && curVer != prevVer) {
				rr.dirty = true
				e.comps[entry.comp] = rr
				w.staleView(rr.build)
			}
		}
		entry.stagedValid = true
		entry.stagedPos = i
		if km != nil {
			entry.stagedVer = curVer
		}
		newByKey[k] = entry

		prevLogicalIndex, prevPrefix := b.slotLogicalIndex, b.slotRowPrefix
		b.slotLogicalIndex = -1
		b.slotRowPrefix = entry.prefix
		rn := b.buildComponentWithCache(entry.comp, prevCache, parent, owner, entry.scope, ts, disabled)
		b.slotLogicalIndex, b.slotRowPrefix = prevLogicalIndex, prevPrefix
		if w.closed {
			break
		}

		entry.stagedNode = rn
		var rowCache *viewBuildCache
		if len(feCache.views) > len(newViews) {
			rowCache = feCache.views[len(feCache.views)-1]
		}
		entry.stagedCache = rowCache
		newViews = append(newViews, rowCache)
		if rn != nil {
			parent.children = append(parent.children, rn)
			if rowCache != nil && !rowCache.safe {
				feCache.safe = false
			}
		}
		newRows = append(newRows, entry)
	}

	feCache.views = newViews
	b.compDepth--
	b.restoreOutputScope(prevScope)
	b.componentOwner, b.componentOutputID = prevOwner, prevOutput
	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
	if doneVerify != nil {
		doneVerify()
	}

	s.stagedRows = newRows
	s.stagedByKey = newByKey
	s.stagedSeq = plan.curSeq
	s.stagedNotifier = notifier
	s.stagedRebuilt = true
	s.stagedEnd = len(parent.children)

	for _, oldRow := range base.rows {
		if newByKey[oldRow.key] == nil {
			s.stagedRemoved = append(s.stagedRemoved, oldRow)
		}
	}

	b.recordView(feCache)
	w.verifyNested(startVerify, len(outer.views)-1)
}

func (b *builder) buildForEachUncached(adapter forEachModelAdapter, parent *node, owner View, feScope string, ts textStyle, disabled bool, childIdx int) {
	prevDyn := b.setDynamicLower(true)
	defer b.setDynamicLower(prevDyn)
	w := b.w
	if !w.verifying() && !w.rechecking {
		if n := adapter.notifier(); n != nil {
			n.syncBeforeRead(nil)
			if w.closed {
				return
			}
		}
	}
	if w.verify == nil {
		n := adapter.len()
		if w.closed {
			return
		}
		seen := make(map[string]struct{}, n)
		for i := range n {
			if w.closed {
				return
			}
			k := adapter.key(i)
			if w.closed {
				return
			}
			if !b.validateForEachKey(feScope, i, k) {
				continue
			}
			if _, dup := seen[k]; dup {
				b.errorf("duplicate ForEach key %q %s", k, atScope(feScope))
				continue
			}
			seen[k] = struct{}{}
			b.buildForEachUncachedRow(adapter, i, childIdx, k, parent, owner, joinID(feScope, k), ts, disabled)
			if w.closed {
				return
			}
		}
		return
	}
	keys, full := forEachVerifyKeys(w, adapter)
	n := len(keys)
	if !full {
		n = adapter.len()
	}
	if w.closed {
		return
	}
	keyAt := adapter.key
	if full {
		keyAt = func(i int) string { return keys[i] }
	}
	rowKeys, ok := b.validateForEachKeys(feScope, n, keyAt)
	if !ok || w.closed {
		return
	}
	tapeKey := forEachUncachedKeysVerifyKey(feScope, b.slotOf(parent).key, childIdx, b.compDepth)
	if w.verifying() {
		actualKeys := verifyPureValue(w, tapeKey, func() []string { return nil })
		countFmt := "incremental verification: ForEach %s row count changed (%d -> %d) during full evaluation"
		keyFmt := "incremental verification: ForEach %s key at index %d changed (%q -> %q) during full evaluation"
		if w.verify.repaint {
			countFmt = "incremental verification: repaint attempted while ForEach %s row count changed (%d -> %d)"
			keyFmt = "incremental verification: repaint attempted while ForEach %s key at index %d changed (%q -> %q)"
		}
		if !b.checkForEachKeyOrder(feScope, len(actualKeys), func(i int) string { return actualKeys[i] }, rowKeys, countFmt, keyFmt) {
			return
		}
	} else {
		verifyPureValue(w, tapeKey, func() []string { return rowKeys })
	}
	for i, k := range rowKeys {
		if w.closed {
			return
		}
		b.buildForEachUncachedRow(adapter, i, childIdx, k, parent, owner, joinID(feScope, k), ts, disabled)
	}
}

func (b *builder) buildForEachUncachedRow(adapter forEachModelAdapter, rowIndex, childIdx int, key string, parent *node, owner View, rowScope string, ts textStyle, disabled bool) {
	if b.w.closed {
		return
	}
	prevScope := b.enterLocal(0, "fe-uncached", rowScope)
	defer b.restoreOutputScope(prevScope)
	el := verifyValue(b.w, "UncachedForEach:"+rowScope, func() Element {
		cx := &Cx{
			w:         b.w,
			view:      owner,
			scope:     rowScope,
			scoped:    true,
			trackDeps: true,
			direction: ts.layoutDirection,
			th:        b.th,
		}
		b.rowValueContext(cx)
		el := adapter.buildRow(cx, rowIndex)
		if el != nil && isNilElement(el) {
			return nil
		}
		return el
	})
	if b.w.closed {
		return
	}
	prevPrefix := b.slotRowPrefix
	b.slotRowPrefix = forEachRowPrefix(childIdx, key)
	rn := b.build(el, parent, owner, rowScope, ts, disabled)
	b.slotRowPrefix = prevPrefix
	if rn != nil {
		parent.children = append(parent.children, rn)
	}
}

func (b *builder) buildForEachVerify(adapter forEachModelAdapter, slotKey forEachSlotKey, parent *node, owner View, feScope string, ts textStyle, disabled bool, childIdx int) {
	w := b.w
	e := w.views[owner]
	evalStamp := verifyPureValue(w, forEachEvalVerifyKey(slotKey), func() forEachEvalStamp {
		return forEachEvalStamp{}
	})
	evaluated := !w.verify.repaint && evalStamp.pass == w.passSeq
	if evalStamp.uncached {
		b.buildForEachUncached(adapter, parent, owner, feScope, ts, disabled, childIdx)
		return
	}
	s := w.forEaches[slotKey]
	var origS *forEachSlot
	if w.verifySource != nil {
		origKey := slotKey
		origKey.owner = w.verifySource.views[owner]
		origS = w.verifySource.forEaches[origKey]
	} else {
		origS = s
	}
	before := s.replayBase()
	actual := origS.replayBase()
	if !evalStamp.uncached && !evaluated && origS != nil && actual.valid {
		activeLocal := origS.activeLocalGen()
		if evalStamp.local != activeLocal || evalStamp.local != b.localCallbackGen {
			b.errorf("AMBI_VERIFY_INCREMENTAL: ForEach %s inherited mismatched local output generation (eval=%d active=%d lexical=%d)", atScope(feScope), evalStamp.local, activeLocal, b.localCallbackGen)
		}
	}
	if !before.valid && !actual.valid {
		b.buildForEachUncached(adapter, parent, owner, feScope, ts, disabled, childIdx)
		return
	}
	if w.verifyValueReaders != nil && origS != nil {
		w.checkValueVersions(valueReaderKey{owner, origS, valueBuild})
	}
	ownerOutput := b.parentOutput(owner, e)
	outerR, outerFound := e.comps[origS]
	km := adapter.keyedVersion()
	outerInvalid := !outerFound || outerR.output == 0 || outerR.parentOutput != ownerOutput || outerR.scope != feScope ||
		(outerR.readDirection != LayoutDirectionAutomatic && outerR.readDirection != ts.layoutDirection) ||
		(outerR.readTheme && !themesEqual(outerR.theme, b.th)) ||
		(w.verify.repaint && outerR.dirty)
	freshLocal := evaluated && b.freshLocalOutput()
	outerChanged := outerInvalid || freshLocal
	keys, full := forEachVerifyKeys(w, adapter)
	n := len(keys)
	if !full {
		n = adapter.len()
	}
	notifier := adapter.notifier()
	if km == nil && !outerChanged && notifier != nil {
		notifier.syncBeforeRead(nil)
	}
	plan := before.plan(notifier, km, n, outerChanged)
	if !outerChanged && !plan.notifierSwitched && !(km == nil && notifier == nil) && !plan.unprovable && w.verify.forEachFull[origS] {
		b.errorf("AMBI_VERIFY_INCREMENTAL: ForEach %s ran full row rebuild while enclosing closure output was unchanged", atScope(feScope))
	}
	ranAll := outerChanged || plan.notifierSwitched || plan.unprovable || (km == nil && notifier == nil && evaluated)
	if w.verify.repaint && (outerChanged || ranAll) {
		b.errorf("incremental verification: repaint attempted while ForEach %s inputs changed", atScope(feScope))
		return
	}
	keyAt := adapter.key
	if full {
		keyAt = func(i int) string { return keys[i] }
	}
	rowKeys, ok := b.validateForEachKeys(feScope, n, keyAt)
	if !ok {
		return
	}
	if w.verify.repaint {
		if !b.checkForEachKeyOrder(
			feScope,
			len(before.rows),
			func(i int) string { return before.rows[i].key },
			rowKeys,
			"incremental verification: repaint attempted while ForEach %s row count changed (%d -> %d)",
			"incremental verification: repaint attempted while ForEach %s key at index %d changed (%q -> %q)",
		) {
			return
		}
	} else if actual.valid {
		countFmt := "incremental verification: ForEach %s row count changed (%d -> %d) without incremental update"
		keyFmt := "incremental verification: ForEach %s key at index %d changed (%q -> %q) without incremental update"
		if outerChanged {
			countFmt = "incremental verification: ForEach %s row count changed (%d -> %d) during full evaluation"
			keyFmt = "incremental verification: ForEach %s key at index %d changed (%q -> %q) during full evaluation"
		}
		if !b.checkForEachKeyOrder(feScope, len(actual.rows), func(i int) string { return actual.rows[i].key }, rowKeys, countFmt, keyFmt) {
			return
		}
	}

	for i := range n {
		k := rowKeys[i]
		rowScope := joinID(feScope, k)

		entry, mismatchDirty := before.selectRow(i, k, plan, outerChanged)
		var r builtComponent
		var hasR bool
		if entry != nil && entry.comp != nil {
			if w.verifyValueReaders != nil {
				w.checkValueVersions(valueReaderKey{owner, entry.comp, valueBuild})
			}
			r, hasR = e.comps[entry.comp]
		}
		rowChanged := mismatchDirty
		if km != nil && entry != nil {
			entryVer := entry.activeVersion()
			if full {
				rowChanged = rowChanged || rowVersionByKey(km, k, i) != entryVer
			} else {
				rowChanged = rowChanged || km.rowVersionAt(i) != entryVer
			}
		}
		ranBuild := ranAll || entry == nil || !hasR || r.dirty || r.parentOutput != outerR.output || r.scope != rowScope ||
			(r.readDirection != LayoutDirectionAutomatic && r.readDirection != ts.layoutDirection) ||
			(r.readTheme && !themesEqual(r.theme, b.th)) ||
			rowChanged
		if w.verify.repaint && ranBuild {
			b.errorf("incremental verification: repaint attempted while ForEach row %q %s requires rebuild", k, atScope(feScope))
			return
		}

		var el Element
		var rowOut uint64
		if ranBuild {
			el = verifyValue(w, "Component:"+rowScope, func() Element {
				cx := &Cx{
					w:         w,
					view:      owner,
					scope:     rowScope,
					scoped:    true,
					trackDeps: true,
					direction: ts.layoutDirection,
					th:        b.th,
				}
				b.rowValueContext(cx)
				el := adapter.buildRow(cx, i)
				if el != nil && isNilElement(el) {
					return nil
				}
				return el
			})
			w.outputs++
			rowOut = w.outputs
		} else {
			el = r.el
			rowOut = r.output
		}

		prevOwner, prevOutput := b.componentOwner, b.componentOutputID
		prevPrefix := b.slotRowPrefix
		prevDyn := b.dynamicLower()
		if ranBuild {
			b.setDynamicLower(true)
		}
		b.componentOwner, b.componentOutputID = owner, rowOut
		b.compDepth += 2
		b.slotRowPrefix = forEachRowPrefix(childIdx, k)
		prevScope := b.enterCached(rowOut)
		rn := b.build(el, parent, owner, rowScope, ts, disabled)
		b.restoreOutputScope(prevScope)
		b.setDynamicLower(prevDyn)
		b.slotRowPrefix = prevPrefix
		b.compDepth -= 2
		b.componentOwner, b.componentOutputID = prevOwner, prevOutput
		if rn != nil {
			parent.children = append(parent.children, rn)
		}
	}
}

func (b *builder) forEachPathTo(c, d *viewBuildCache) bool {
	if !b.forEachPathToTopology(c, d) {
		return false
	}
	return b.forEachSourceMatches(d.component.(*forEachSlot))
}

func (b *builder) forEachPathToTopology(c, d *viewBuildCache) bool {
	if e := b.w.views[d.view]; e == nil {
		return false
	}
	if _, ok := d.component.(*forEachSlot); !ok {
		return false
	}
	if d.outer != c || len(d.more) != 0 || d.hasFlag(viewBuildPrivate) || !d.stale && len(d.inner) == 0 {
		return false
	}
	pSlot := b.w.slots[d.input.parentKey]
	if pSlot == nil || pSlot.cur == nil || pSlot.tree != b.tree || pSlot.cur.slot != pSlot {
		return false
	}
	p := pSlot.cur
	if !pathNode(p) {
		return false
	}
	if p == c.root {
		return true
	}
	if p.up == nil || p.up.cur == nil {
		return false
	}
	for x := p.up.cur; pathNode(x); x = x.up.cur {
		if x == c.root {
			return true
		}
		if x.up == nil || x.up.cur == nil {
			return false
		}
	}
	return false
}

func (b *builder) forEachPathStep(c *viewBuildCache, s *forEachSlot, d *viewBuildCache, parent, top *node) (*node, bool) {
	w := b.w
	e := w.views[d.view]
	pSlot := w.slots[d.input.parentKey]
	if e == nil || pSlot == nil || pSlot.cur == nil {
		b.collision()
		return nil, false
	}
	pOld := pSlot.cur
	cp := b.ensureCopy(pOld, top)
	if cp == nil {
		return nil, false
	}

	// As in a first build, bring a derived model up to date before reading
	// its log or this boundary's state: a rebuild here can publish a Reset,
	// which marks this boundary stale and dirty before the step clears that.
	if a := s.activeAdapter(); a != nil {
		if n := a.notifier(); n != nil {
			n.syncBeforeRead(nil)
		}
	}
	w.stageForEachSlot(s)
	r, hasR := e.comps[s]
	if hasR && !s.hasSavedBuilt {
		s.hasSavedBuilt = true
		s.savedBuilt = r
		s.savedLocalGen = s.committedLocalGen
	}
	r.seen, r.seenPass, r.dirty = w.gen, w.passSeq, false
	e.comps[s] = r

	depth := b.compDepth
	b.compDepth = int(d.input.componentDepth)
	prevChildIndex := b.childIndex
	b.childIndex = s.index
	prevCtx, prevTh := b.ctx, b.th
	prevSkipThemeDeps := b.skipThemeDeps
	prevNoShrink := b.toolbarNoShrink
	b.ctx = d.input.ctx
	b.th = b.effectiveContextTheme(d.input.ctx)
	b.skipThemeDeps = nil
	b.toolbarNoShrink = d.input.toolbarNoShrink()
	prevOwner, prevOutput := b.componentOwner, b.componentOutputID
	prevScope := b.enterCached(r.output)
	b.componentOwner, b.componentOutputID = e.view, r.output
	prevLogicalParent, prevLogicalIndex, prevRowPrefix := b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix
	b.slotLogicalParent = cp
	b.slotLogicalIndex = -1
	b.pushBoundary(e.view, s)
	defer b.popBoundary()
	defer func() {
		b.compDepth = depth
		b.childIndex = prevChildIndex
		b.ctx, b.th = prevCtx, prevTh
		b.skipThemeDeps = prevSkipThemeDeps
		b.toolbarNoShrink = prevNoShrink
		b.restoreOutputScope(prevScope)
		b.componentOwner, b.componentOutputID = prevOwner, prevOutput
		b.slotLogicalParent, b.slotLogicalIndex, b.slotRowPrefix = prevLogicalParent, prevLogicalIndex, prevRowPrefix
	}()

	var resRoot *node
	var ok bool
	if !d.stale && !s.modelStructChanged() {
		ok = b.forEachRowUpdates(c, s, d, e, pOld, cp)
	} else {
		ok = b.forEachSplicePath(c, s, d, e, pOld, cp)
	}
	if !ok {
		return nil, false
	}
	if !d.safe {
		for _, o := range b.viewBuilds {
			o.safe = false
		}
	}
	if pOld == top {
		resRoot = cp
	}
	return resRoot, true
}

func (s *forEachSlot) modelStructChanged() bool {
	base := s.replayBase()
	a := s.activeAdapter()
	if !base.valid || a == nil {
		return true
	}
	n := a.notifier()
	if n != base.notifier {
		return true
	}
	if n != nil {
		n.syncBeforeRead(nil)
		return n.logSeq != base.seq
	}
	return false
}

func (b *builder) recordSplicedDrop(pOld, cp, oldNode *node) {
	if pOld != nil && cp != nil {
		if b.splicedParents == nil {
			b.splicedParents = make(map[*node]*node)
		}
		b.splicedParents[pOld] = cp
	}
	if oldNode != nil {
		if b.pathOut == nil {
			b.pathOut = make(map[*node]struct{})
		}
		b.pathOut[oldNode] = struct{}{}
		if b.splicedOut == nil {
			b.splicedOut = make(map[*node]struct{})
		}
		b.splicedOut[oldNode] = struct{}{}
	}
}

func (b *builder) shiftForEachSiblings(c *viewBuildCache, s *forEachSlot, feCache *viewBuildCache, delta int) {
	if delta == 0 {
		return
	}
	parentKey := feCache.input.parentKey
	// Ranges are staged, so clearing them on rollback restores all slots.
	// Regenerable outer/sibling build caches are reset on full-frame failure.
	foundSelf := false
	for _, sibling := range c.views {
		if sibling.input.parentKey != parentKey {
			continue
		}
		if sibling == feCache {
			foundSelf = true
			continue
		}
		if !foundSelf {
			continue
		}
		if sibFE, ok := sibling.component.(*forEachSlot); ok {
			st, en := sibFE.activeStart(), sibFE.activeEnd()
			b.w.stageForEachSlot(sibFE)
			sibFE.stagedHasRange = true
			sibFE.stagedStart = st + delta
			sibFE.stagedEnd = en + delta
		} else {
			sibling.input.index += delta
		}
	}
}

func (b *builder) restoreForEachRow(rc *viewBuildCache) {
	if rc.hasFlag(viewBuildHasMountedActions) {
		b.restoreMountedActions(rc, nil)
	}
	if rc.hasFlag(viewBuildHasThemeScopes) {
		b.restoreThemeScopes(rc, nil)
	}
	if rc.hasFlag(viewBuildHasRadioTargets) {
		b.restoreRadioTargets(rc, nil)
	}
}

func (b *builder) forEachRowUpdates(c *viewBuildCache, s *forEachSlot, d *viewBuildCache, e *viewEntry, pOld, cp *node) bool {
	w := b.w
	base := s.replayBase()
	adapter := s.activeAdapter()
	if !base.valid || adapter == nil || adapter.notifier() != base.notifier {
		b.collision()
		return false
	}
	if d.hasForEachBelow {
		initialInnerSlice := d.inner
		var initialInner map[*viewBuildCache]bool
		if len(initialInnerSlice) > 4 {
			initialInner = make(map[*viewBuildCache]bool, len(initialInnerSlice))
			for _, x := range initialInnerSlice {
				initialInner[x] = true
			}
		}
		for _, rc := range d.views {
			if rc == nil || !rc.hasForEachBelow {
				continue
			}
			alreadyDirty := false
			if initialInner != nil {
				alreadyDirty = initialInner[rc]
			} else {
				alreadyDirty = slices.Contains(initialInnerSlice, rc)
			}
			if alreadyDirty {
				continue
			}
			if !b.cachedForEachSourcesMatch(rc) {
				w.staleView(rc)
			}
		}
	}
	var single [1]*viewBuildCache
	var dirtyList []*viewBuildCache
	if len(d.inner) == 1 {
		single[0] = d.inner[0]
		dirtyList = single[:]
	} else {
		dirtyList = slices.Clone(d.inner)
	}
	clear(d.inner)
	d.inner = d.inner[:0]
	d.used = w.passSeq

	wasMounted := d.hasFlag(viewBuildHasMountedActions)
	wasThemed := d.hasFlag(viewBuildHasThemeScopes)
	restoreRows := wasMounted || wasThemed || d.hasFlag(viewBuildHasRadioTargets)
	var rebuiltSet map[*viewBuildCache]bool
	if restoreRows || (w.verify != nil && !w.verify.replaying) {
		rebuiltSet = make(map[*viewBuildCache]bool, len(dirtyList))
	}
	start := s.activeStart()
	end := s.activeEnd()
	allVisible := end-start == len(base.rows)

	b.viewBuilds = append(b.viewBuilds, d)
	b.pushViewSeenAt()
	prevValBoundaries := d.valueBoundaries
	d.setFlag(viewBuildHasMountedActions, false)
	d.setFlag(viewBuildHasThemeScopes, false)
	d.mountedActions = d.mountedActions[:0]
	layoutDirty := false
	needNilSplice := false

	abortCollision := func() bool {
		d.setFlag(viewBuildHasMountedActions, wasMounted)
		d.setFlag(viewBuildHasThemeScopes, wasThemed)
		b.popViewSeenAt()
		b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
		b.collision()
		return false
	}
	if w.closed {
		return abortCollision()
	}
	type dirtyRowItem struct {
		rc        *viewBuildCache
		comp      *forEachRowComp
		entry     *forEachRowEntry
		rowIdx    int
		oldNode   *node
		oldPrefix int
	}
	var stackItems [4]dirtyRowItem
	items := stackItems[:0]
	for _, rc := range dirtyList {
		if rc == nil {
			continue
		}
		comp, ok := rc.component.(*forEachRowComp)
		if !ok || comp.entry == nil || comp.entry.slot != s || comp.entry.comp != comp {
			return abortCollision()
		}
		entry := comp.entry
		rowIdx := entry.activePos()
		inBounds := rowIdx >= 0 && rowIdx < len(base.rows) && rowIdx < len(d.views)
		activeMatch := inBounds &&
			base.rows[rowIdx] == entry &&
			d.views[rowIdx] == rc &&
			entry.activeCache() == rc
		rr, hasComp := e.comps[comp]
		if !activeMatch {
			retiredRemoved := base.byKey[entry.key] != entry && !(inBounds && d.views[rowIdx] == rc)
			superseded := inBounds &&
				base.rows[rowIdx] == entry &&
				entry.activeCache() != rc &&
				d.views[rowIdx] != rc &&
				(!hasComp || rr.build != rc)
			if retiredRemoved || superseded {
				continue
			}
			return abortCollision()
		}
		if !hasComp || rr.build != rc {
			return abortCollision()
		}
		items = append(items, dirtyRowItem{
			rc:      rc,
			comp:    comp,
			entry:   entry,
			rowIdx:  rowIdx,
			oldNode: entry.activeNode(),
		})
	}
	if len(items) > 1 {
		slices.SortFunc(items, func(a, b dirtyRowItem) int {
			return cmp.Compare(a.rowIdx, b.rowIdx)
		})
		wIdx := 0
		for i := range items {
			if wIdx > 0 && items[i].rowIdx == items[wIdx-1].rowIdx {
				continue
			}
			items[wIdx] = items[i]
			wIdx++
		}
		items = items[:wIdx]
	}
	if allVisible {
		for idx := range items {
			items[idx].oldPrefix = items[idx].rowIdx
		}
	} else {
		visibleBefore := 0
		scan := 0
		for idx := range items {
			target := items[idx].rowIdx
			for scan < target {
				if base.rows[scan].activeNode() != nil {
					visibleBefore++
				}
				scan++
			}
			items[idx].oldPrefix = visibleBefore
		}
	}
	visibleDelta := 0
	for _, it := range items {
		if w.closed {
			return abortCollision()
		}
		rc, comp, entry, rowIdx, oldNode := it.rc, it.comp, it.entry, it.rowIdx, it.oldNode
		var childIdxInCP int
		if !needNilSplice && oldNode != nil {
			childIdxInCP = start + it.oldPrefix
		}
		insertIdx := start + it.oldPrefix + visibleDelta

		prevVer := entry.activeVersion()
		entry.stagedValid = true
		entry.stagedPos = rowIdx
		entry.stagedVer = prevVer
		if km := adapter.keyedVersion(); km != nil {
			entry.stagedVer = km.rowVersionAt(rowIdx)
			if w.closed {
				return abortCollision()
			}
		}

		var newCache *viewBuildCache
		var newNode *node

		b.compDepth += 2
		b.slotLogicalIndex = insertIdx
		b.slotRowPrefix = entry.prefix
		inRow := b.viewInput(cp, entry.scope, d.input.text, d.input.disabled)
		rc.input.index = insertIdx

		canPath := false
		var rowTodo []int
		if oldNode != nil && b.reuse(e, rc, inRow) == reusePath {
			rowTodo, canPath = b.pathTodo(rc, cp)
		}
		if canPath {
			if rr, ok := e.comps[comp]; ok {
				rr.seen, rr.seenPass = w.gen, w.passSeq
				e.comps[comp] = rr
			}
			newNode = b.rebuildPath(rc, cp, rowTodo)
			newCache = rc
			if cp.toolbarOverflow != 0 && newNode != nil && newNode != oldNode && rc.toolbarItem != nil {
				spec := *rc.toolbarItem
				spec.build = newNode.nodeBuild
				rc.toolbarItem = &spec
				b.applyToolbarItemLayout(newNode, &spec)
			}
		} else {
			newCache, newNode = b.rebuildPathComponentStep(rc, e, cp, inRow)
			if w.closed && newCache == nil {
				b.compDepth -= 2
				b.slotLogicalIndex = -1
				b.slotRowPrefix = ""
				return abortCollision()
			}
			newCache.outer = d
			d.views[rowIdx] = newCache
		}
		b.compDepth -= 2
		b.slotLogicalIndex = -1
		b.slotRowPrefix = ""
		if w.closed {
			return abortCollision()
		}
		if rebuiltSet != nil || newCache.hasFlag(viewBuildHasToolbars) {
			if rebuiltSet == nil {
				rebuiltSet = make(map[*viewBuildCache]bool, len(items))
			}
			rebuiltSet[newCache] = true
		}
		oldVisible := 0
		if oldNode != nil {
			oldVisible = 1
		}
		newVisible := 0
		if newNode != nil {
			newVisible = 1
		}
		visibleDelta += newVisible - oldVisible

		if newNode == nil && oldNode == nil {
			entry.stagedNode = nil
			entry.stagedCache = newCache
			s.stagedDirtyRows = append(s.stagedDirtyRows, entry)
			d.valueBoundaries += newCache.valueBoundaries - rc.valueBoundaries
			continue
		}
		entry.stagedNode = newNode
		entry.stagedCache = newCache
		s.stagedDirtyRows = append(s.stagedDirtyRows, entry)
		if newCache != rc {
			d.valueBoundaries += newCache.valueBoundaries - rc.valueBoundaries
		}
		if oldNode != nil && newNode != nil {
			if newNode != oldNode && newNode != b.pathCopies[oldNode] {
				if b.pathOut == nil {
					b.pathOut = make(map[*node]struct{})
				}
				b.pathOut[oldNode] = struct{}{}
			}
			if !needNilSplice {
				cp.children[childIdxInCP] = newNode
			}
			s.stagedBuiltNodes = append(s.stagedBuiltNodes, newNode)
			if newNode.lid != oldNode.lid {
				layoutDirty = true
			}
		} else {
			needNilSplice = true
			if oldNode != nil {
				b.recordSplicedDrop(pOld, cp, oldNode)
			}
			if newNode != nil {
				s.stagedBuiltNodes = append(s.stagedBuiltNodes, newNode)
			}
			layoutDirty = true
		}
	}

	if needNilSplice {
		newSection := make([]*node, 0, len(base.rows))
		for _, row := range base.rows {
			if nd := row.activeNode(); nd != nil {
				if rc := row.activeCache(); rc != nil {
					rc.input.index = start + len(newSection)
				}
				newSection = append(newSection, nd)
			}
		}
		oldLen := end - start
		delta := len(newSection) - oldLen
		cp.children = slices.Replace(cp.children, start, end, newSection...)
		s.stagedHasRange = true
		s.stagedStart = start
		s.stagedEnd = start + len(newSection)
		b.recordSplicedDrop(pOld, cp, nil)
		b.shiftForEachSiblings(c, s, d, delta)
	}

	if restoreRows {
		for _, rc := range d.views {
			if rc != nil && !rebuiltSet[rc] {
				b.restoreForEachRow(rc)
			}
		}
	}

	if w.verify != nil && !w.verify.replaying {
		p := w.verify
		tape := make(verifyViewTape, len(d.views))
		for i, vc := range d.views {
			tape[i] = verifyEvent{nested: true, view: i}
			if !rebuiltSet[vc] {
				p.importTape(vc)
			}
		}
		d.verify = &tape
	}

	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
	hasFE := false
	hasTB := false
	hasTheme := false
	for _, vc := range d.views {
		if vc == nil {
			continue
		}
		if vc.containsForEach() {
			hasFE = true
		}
		if vc.hasFlag(viewBuildHasToolbars) {
			hasTB = true
			if d.hasFlag(viewBuildHasToolbars) && !rebuiltSet[vc] {
				b.collectViewToolbars(vc, nil)
			}
		}
		if vc.hasFlag(viewBuildHasThemeScopes) {
			hasTheme = true
		}
	}
	d.hasForEachBelow = hasFE
	if hasFE {
		b.markHasForEachAbove(len(b.viewBuilds) - 1)
	}
	d.setFlag(viewBuildHasToolbars, hasTB)
	if hasTB {
		b.markToolbars()
	}
	d.setFlag(viewBuildHasThemeScopes, hasTheme)
	if hasTheme {
		b.markBuildFlag(viewBuildHasThemeScopes)
	}
	c.valueBoundaries += d.valueBoundaries - prevValBoundaries

	if layoutDirty {
		b.detachNodeBuild(cp, pOld.nodeBuild)
		b.refreshLayout(cp, true)
	}
	d.reconcileInner()
	return true
}

func (b *builder) forEachSplicePath(c *viewBuildCache, s *forEachSlot, d *viewBuildCache, e *viewEntry, pOld, cp *node) bool {
	w := b.w
	base := s.replayBase()
	adapter := s.activeAdapter()
	if !base.valid || adapter == nil {
		b.collision()
		return false
	}

	// Re-subscribe struct source cleanly while keeping the slot's parentOutput ID
	// shared by kept and newly added row entries.
	r := e.comps[s]
	if !s.hasSavedBuilt {
		s.hasSavedBuilt = true
		s.savedBuilt = r
		s.savedLocalGen = s.committedLocalGen
	}
	s.stagedLocalGen = s.activeLocalGen()
	feOutput := r.output
	if feOutput == 0 {
		w.outputs++
		feOutput = w.outputs
		r.output = feOutput
		e.comps[s] = r
	}
	w.beginValueReads(valueReaderKey{e.view, s, valueBuild})
	feCx := &Cx{
		w:              w,
		view:           e.view,
		scope:          d.input.scope,
		scoped:         true,
		trackDeps:      true,
		direction:      d.input.text.layoutDirection,
		th:             b.th,
		valuePhase:     valueBuild,
		valueComponent: s,
	}
	notifier := adapter.notifier()
	sameNotifier := notifier == base.notifier
	if notifier != nil {
		notifier.syncBeforeRead(feCx)
		if w.closed {
			return false
		}
		notifier.trackSource(feCx, &notifier.structSrc, nil)
	}
	newLen := adapter.len()
	if w.closed {
		return false
	}
	work, removed, curSeq, usedDeltas := base.replay(notifier, newLen)
	if usedDeltas {
		// base.rows is shared read-only when curSeq == base.seq; clone before mutating work.
		if len(work) > 0 && len(base.rows) > 0 && &work[0] == &base.rows[0] {
			work = slices.Clone(work)
		}
	} else {
		work = make([]*forEachRowEntry, newLen)
		usedOld := make(map[*forEachRowEntry]bool, len(base.rows))
		seenKeys := make(map[string]struct{}, newLen)
		for i := range newLen {
			k := adapter.key(i)
			if k == "" {
				b.errorf("ForEach key at index %d %s must not be empty", i, atScope(d.input.scope))
				return false
			}
			if strings.Contains(k, "/") {
				b.errorf("ForEach key %q %s must not contain '/'", k, atScope(d.input.scope))
				return false
			}
			if _, dup := seenKeys[k]; dup {
				b.errorf("duplicate ForEach key %q %s", k, atScope(d.input.scope))
				return false
			}
			seenKeys[k] = struct{}{}
			if old := base.byKey[k]; old != nil && !usedOld[old] {
				work[i] = old
				usedOld[old] = true
			}
		}
		for _, old := range base.rows {
			if !usedOld[old] {
				removed = append(removed, old)
			}
		}
	}
	if len(removed) != 0 {
		s.stagedRemoved = append(s.stagedRemoved, removed...)
		// Mark removed rows stale before clearing d.inner so later release at commit
		// is an idempotent no-op and never writes retired caches into winning d.inner.
		for _, rem := range removed {
			w.staleView(rem.activeCache())
		}
	}

	clear(d.inner)
	d.inner = d.inner[:0]
	d.used = w.passSeq
	d.stale = false
	d.output = feOutput
	s.stagedAdapter = adapter

	km := adapter.keyedVersion()
	newByKey := make(map[string]*forEachRowEntry, newLen)
	newViews := make([]*viewBuildCache, 0, newLen)
	newSection := make([]*node, 0, newLen)
	start, end := s.activeStart(), s.activeEnd()
	rebuiltSet := make(map[*viewBuildCache]bool)
	d.views = make([]*viewBuildCache, 0, newLen)

	b.viewBuilds = append(b.viewBuilds, d)
	b.pushViewSeenAt()
	prevScope := b.enterCached(feOutput)
	b.componentOutputID = feOutput
	b.compDepth++

	prevValBoundaries := d.valueBoundaries
	wasMounted, wasThemed := d.hasFlag(viewBuildHasMountedActions), d.hasFlag(viewBuildHasThemeScopes)
	d.setFlag(viewBuildHasMountedActions, false)
	d.setFlag(viewBuildHasThemeScopes, false)
	d.mountedActions = d.mountedActions[:0]
	abort := func() bool {
		d.setFlag(viewBuildHasMountedActions, wasMounted)
		d.setFlag(viewBuildHasThemeScopes, wasThemed)
		b.compDepth--
		b.restoreOutputScope(prevScope)
		b.popViewSeenAt()
		b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
		return false
	}
	var valBoundaries int
	if d.safe {
		valBoundaries = 1
	}

	for i := range newLen {
		if w.closed {
			return abort()
		}
		entry := work[i]
		if entry == nil {
			k := adapter.key(i)
			if w.closed {
				return abort()
			}
			if k == "" {
				b.errorf("ForEach key at index %d %s must not be empty", i, atScope(d.input.scope))
				return abort()
			}
			if strings.Contains(k, "/") {
				b.errorf("ForEach key %q %s must not contain '/'", k, atScope(d.input.scope))
				return abort()
			}
			if newByKey[k] != nil {
				b.errorf("duplicate ForEach key %q %s", k, atScope(d.input.scope))
				return abort()
			}
			entry = &forEachRowEntry{
				slot:   s,
				key:    k,
				scope:  joinID(d.input.scope, k),
				prefix: forEachRowPrefix(s.index, k),
			}
			entry.comp = &forEachRowComp{entry: entry}
			s.stagedAdded = append(s.stagedAdded, entry)
			work[i] = entry
			entry.stagedValid = true
			entry.stagedPos = i
			if km != nil {
				entry.stagedVer = km.rowVersionAt(i)
				if w.closed {
					return abort()
				}
			}
			newByKey[k] = entry

			viewsBefore := len(d.views)
			b.slotLogicalIndex = start + len(newSection)
			b.slotRowPrefix = entry.prefix
			rn := b.buildComponent(entry.comp, cp, e.view, entry.scope, d.input.text, d.input.disabled)
			b.slotLogicalIndex = -1
			b.slotRowPrefix = ""
			if w.closed || len(d.views) <= viewsBefore {
				return abort()
			}
			rowCache := d.views[len(d.views)-1]
			entry.stagedCache = rowCache
			entry.stagedNode = rn
			newViews = append(newViews, rowCache)
			valBoundaries += rowCache.valueBoundaries
			rebuiltSet[rowCache] = true
			if rn != nil {
				newSection = append(newSection, rn)
				s.stagedBuiltNodes = append(s.stagedBuiltNodes, rn)
			}
			continue
		}

		if newByKey[entry.key] != nil {
			b.errorf("duplicate ForEach key %q %s", entry.key, atScope(d.input.scope))
			return abort()
		}
		newByKey[entry.key] = entry
		prevVer := entry.activeVersion()
		curVer := prevVer
		if km != nil {
			curVer = km.rowVersionAt(i)
			if w.closed {
				return abort()
			}
		}
		rc := entry.activeCache()
		// Once a structural change marks d stale, addInner stops recording
		// later invalidations. The row itself still tracks them.
		nestedSwitched := rc != nil && rc.hasForEachBelow && sameNotifier && !rc.stale && len(rc.inner) == 0 && curVer == prevVer && (usedDeltas || km != nil) && !b.cachedForEachSourcesMatch(rc)
		needsRebuild := !sameNotifier || rc == nil || rc.stale || len(rc.inner) != 0 || curVer != prevVer || (!usedDeltas && km == nil) || nestedSwitched

		if !needsRebuild {
			if rc.hasFlag(viewBuildHasToolbars) {
				b.collectViewToolbars(rc, nil)
			}
			b.restoreForEachRow(rc)
			curNode := entry.activeNode()
			entry.stagedValid = true
			entry.stagedPos = i
			entry.stagedVer = curVer
			entry.stagedNode = curNode
			entry.stagedCache = rc
			rc.input.index = start + len(newSection)
			newViews = append(newViews, rc)
			valBoundaries += rc.valueBoundaries
			if curNode != nil {
				newSection = append(newSection, curNode)
			}
			continue
		}

		oldNode := entry.activeNode()
		entry.stagedValid = true
		entry.stagedPos = i
		entry.stagedVer = curVer
		if rr, ok := e.comps[entry.comp]; ok {
			if !sameNotifier || curVer != prevVer || (!usedDeltas && km == nil) {
				rr.dirty = true
				e.comps[entry.comp] = rr
				w.staleView(rr.build)
			}
		}
		b.compDepth++
		b.slotLogicalIndex = start + len(newSection)
		b.slotRowPrefix = entry.prefix
		inRow := b.viewInput(cp, entry.scope, d.input.text, d.input.disabled)
		var newCache *viewBuildCache
		var newNode *node
		if rc != nil {
			rc.input.index = inRow.index
		}
		if sameNotifier && rc != nil && oldNode != nil && !rc.stale && len(rc.inner) > 0 && curVer == prevVer &&
			b.reuse(e, rc, inRow) == reusePath {
			if rowTodo, ok := b.pathTodo(rc, cp); ok {
				if rr, ok := e.comps[entry.comp]; ok {
					rr.seen, rr.seenPass = w.gen, w.passSeq
					e.comps[entry.comp] = rr
				}
				newNode = b.rebuildPath(rc, cp, rowTodo)
				newCache = rc
				if cp.toolbarOverflow != 0 && newNode != nil && newNode != oldNode && rc.toolbarItem != nil {
					spec := *rc.toolbarItem
					spec.build = newNode.nodeBuild
					rc.toolbarItem = &spec
					b.applyToolbarItemLayout(newNode, &spec)
				}
			}
		}
		if newCache == nil {
			newCache, newNode = b.rebuildPathComponentStep(rc, e, cp, inRow)
			if w.closed && newCache == nil {
				b.compDepth--
				b.slotLogicalIndex = -1
				b.slotRowPrefix = ""
				return abort()
			}
			newCache.outer = d
		}
		b.compDepth--
		b.slotLogicalIndex = -1
		b.slotRowPrefix = ""
		if w.closed {
			return abort()
		}

		if oldNode != nil && (newNode == nil || (newNode != oldNode && newNode != b.pathCopies[oldNode])) {
			b.recordSplicedDrop(pOld, cp, oldNode)
		}
		entry.stagedNode = newNode
		entry.stagedCache = newCache
		newViews = append(newViews, newCache)
		valBoundaries += newCache.valueBoundaries
		rebuiltSet[newCache] = true
		if newNode != nil {
			newSection = append(newSection, newNode)
			s.stagedBuiltNodes = append(s.stagedBuiltNodes, newNode)
		}
	}

	b.compDepth--
	b.restoreOutputScope(prevScope)
	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]

	d.views = newViews
	d.reconcileInner()
	hasFE := false
	hasTB := false
	hasTheme := false
	for _, vc := range newViews {
		if vc == nil {
			continue
		}
		if vc.containsForEach() {
			hasFE = true
		}
		if vc.hasFlag(viewBuildHasToolbars) {
			hasTB = true
		}
		if vc.hasFlag(viewBuildHasThemeScopes) {
			hasTheme = true
		}
	}
	d.hasForEachBelow = hasFE
	if hasFE {
		b.markHasForEachAbove(len(b.viewBuilds) - 1)
	}
	d.setFlag(viewBuildHasToolbars, hasTB)
	if hasTB {
		b.markToolbars()
	}
	d.setFlag(viewBuildHasThemeScopes, hasTheme)
	if hasTheme {
		b.markBuildFlag(viewBuildHasThemeScopes)
	}
	d.valueBoundaries = valBoundaries
	c.valueBoundaries += d.valueBoundaries - prevValBoundaries

	cp.children = slices.Replace(cp.children, start, end, newSection...)

	s.stagedHasRange = true
	s.stagedStart = start
	s.stagedEnd = start + len(newSection)
	s.stagedRows = work
	s.stagedByKey = newByKey
	s.stagedSeq = curSeq
	s.stagedNotifier = notifier
	s.stagedRebuilt = true
	s.stagedSpliced = true

	for _, rem := range s.stagedRemoved {
		if old := rem.currentNode(); old != nil {
			b.recordSplicedDrop(pOld, cp, old)
		}
	}
	b.recordSplicedDrop(pOld, cp, nil)
	b.shiftForEachSiblings(c, s, d, len(newSection)-(end-start))

	if w.verify != nil && !w.verify.replaying {
		p := w.verify
		tape := make(verifyViewTape, len(d.views))
		for i, vc := range d.views {
			tape[i] = verifyEvent{nested: true, view: i}
			if !rebuiltSet[vc] {
				p.importTape(vc)
			}
		}
		d.verify = &tape
	}

	b.detachNodeBuild(cp, pOld.nodeBuild)
	b.refreshLayout(cp, true)
	return true
}
