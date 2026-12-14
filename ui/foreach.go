package ui

import (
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
	return a.row(cx, a.model.Item(i))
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

	stagedValid    bool
	stagedPreDirty bool
	stagedPos      int
	stagedVer      uint64
	stagedNode     *node
	stagedCache    *viewBuildCache
}

func (e *forEachRowEntry) currentNode() *node {
	if e.committedCache != nil {
		return e.committedCache.root
	}
	return e.committedNode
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
				row.stagedPreDirty = false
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
				row.stagedPreDirty = false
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
			rem.stagedPreDirty = false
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

func resolveNotifierRowReplay(s *forEachSlot, n *ModelNotifier, expectedLen int) (work []*forEachRowEntry, curSeq uint64, usedDeltas bool) {
	return resolveNotifierRowReplayFrom(s.committedRows, s.committedSeq, s.committedValid, n, expectedLen)
}

func resolveNotifierRowReplayFrom(rows []*forEachRowEntry, baseSeq uint64, valid bool, n *ModelNotifier, expectedLen int) (work []*forEachRowEntry, curSeq uint64, usedDeltas bool) {
	if n == nil {
		return nil, 0, false
	}
	curSeq = n.logSeq
	if !valid {
		return nil, curSeq, false
	}
	if curSeq == baseSeq && len(rows) == expectedLen {
		return rows, curSeq, true
	}
	deltas, seq, canReplay := n.deltasSince(baseSeq)
	curSeq = seq
	if canReplay {
		if w, _, ok := replayForEachDeltas(rows, deltas, expectedLen); ok {
			return w, curSeq, true
		}
	}
	return nil, curSeq, false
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
				row.stagedPreDirty = false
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
				row.stagedPreDirty = false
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
					if cur, ok := e.comps[row.comp]; ok && (cur.dirty || cur.output != row.committedBuilt.output) || row.stagedPreDirty {
						restored.dirty = true
					}
					e.comps[row.comp] = restored
					w.staleView(row.committedBuilt.build)
				}
				row.stagedValid = false
				row.stagedPreDirty = false
				row.stagedNode = nil
				row.stagedCache = nil
			}
			if e != nil && w.views[e.view] == e {
				if s.hasSavedBuilt {
					w.restoreComponentOwnership(e, s, s.savedBuilt.parentOutput, s.savedBuilt.output, undo, &liveParents)
					restored := s.savedBuilt
					if cur, ok := e.comps[s]; ok && cur.dirty {
						restored.dirty = true
					}
					e.comps[s] = restored
					s.committedLocalGen = s.savedLocalGen
				} else if s.committedBuilt.output != 0 {
					w.restoreComponentOwnership(e, s, s.committedBuilt.parentOutput, s.committedBuilt.output, undo, &liveParents)
					restored := s.committedBuilt
					if cur, ok := e.comps[s]; ok && cur.dirty {
						restored.dirty = true
					}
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
	if w.verifying() {
		b.buildForEachVerify(adapter, parent, owner, feScope, ts, disabled, childIdx)
		return
	}
	if len(b.viewBuilds) == 0 {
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
	if w.forEaches == nil {
		w.forEaches = make(map[forEachSlotKey]*forEachSlot)
	}
	s := w.forEaches[slotKey]
	fresh := false
	if s == nil {
		s = &forEachSlot{slotKey: slotKey, index: childIdx}
		w.forEaches[slotKey] = s
		fresh = true
	}
	w.stageForEachSlot(s)
	s.stagedFresh = fresh
	s.stagedRebuilt = true
	s.stagedAdapter = adapter

	outer := b.viewBuilds[len(b.viewBuilds)-1]
	ownerOutput := e.output
	if b.componentOwner == owner && b.componentOutputID != 0 {
		ownerOutput = b.componentOutputID
	}
	r, found := e.comps[s]
	if e.comps == nil {
		e.comps = map[Element]builtComponent{}
	}
	w.componentCacheVisits++
	b.trackDynamicComponent(e, s)
	if found && !s.hasSavedBuilt {
		s.hasSavedBuilt = true
		s.savedBuilt = r
		s.savedLocalGen = s.committedLocalGen
	}
	s.stagedLocalGen = b.localCallbackGen
	outerChanged := !found || r.output == 0 || r.parentOutput != ownerOutput || r.scope != feScope ||
		s.committedLocalGen != b.localCallbackGen ||
		(r.readDirection != LayoutDirectionAutomatic && r.readDirection != ts.layoutDirection) ||
		(r.readTheme && !themesEqual(r.theme, b.th))
	km := adapter.keyedVersion()
	if w.verifyValueReaders != nil {
		w.checkValueVersions(valueReaderKey{owner, s, valueBuild})
	}
	feOutput := r.output
	if outerChanged || feOutput == 0 {
		if r.output != 0 {
			w.retireComponentChildren(e, r.output)
		}
		w.outputs++
		feOutput = w.outputs
	}
	if b.componentOwner == e.view && (!found || r.parentOutput != ownerOutput) {
		w.rememberComponentChild(e, ownerOutput, s)
	}
	w.manageComponent(e, s)

	w.staleView(r.build)

	// Track only structural notifications on this ForEach boundary.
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
	var curSeq uint64
	var replayWork []*forEachRowEntry
	usedDeltas := false
	if notifier := adapter.notifier(); notifier != nil {
		notifier.syncBeforeRead(feCx)
		notifier.trackSource(feCx, &notifier.structSrc, nil)
		if km == nil && !outerChanged {
			replayWork, curSeq, usedDeltas = resolveNotifierRowReplay(s, notifier, n)
		} else {
			curSeq = notifier.logSeq
		}
	}
	s.stagedSeq = curSeq
	unprovableNotifier := km == nil && adapter.notifier() != nil && s.committedValid && !usedDeltas
	rebuildAllRows := outerChanged || (km == nil && adapter.notifier() == nil) || unprovableNotifier
	if w.verify != nil && !w.verify.replaying && rebuildAllRows {
		if w.verify.forEachFull == nil {
			w.verify.forEachFull = make(map[*forEachSlot]bool)
		}
		w.verify.forEachFull[s] = true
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
	e.comps[s] = r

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
	prevEncOut := b.pushOutput(feOutput)
	prevLG, prevLI := b.resetLocalCallback()
	b.componentOwner, b.componentOutputID = owner, feOutput
	b.compDepth++

	for i := range n {
		k := adapter.key(i)
		if k == "" {
			b.errorf("ForEach key at index %d %s must not be empty", i, atScope(feScope))
			continue
		}
		if strings.Contains(k, "/") {
			b.errorf("ForEach key %q %s must not contain '/'", k, atScope(feScope))
			continue
		}
		if newByKey[k] != nil {
			b.errorf("duplicate ForEach key %q %s", k, atScope(feScope))
			continue
		}
		var entry *forEachRowEntry
		forceRowDirty := false
		if usedDeltas && !outerChanged {
			if i < len(replayWork) {
				if cand := replayWork[i]; cand != nil {
					if cand.key == k {
						entry = cand
					} else {
						entry = s.committedByKey[k]
						forceRowDirty = true
					}
				}
			}
		} else {
			entry = s.committedByKey[k]
		}
		var curVer uint64
		if km != nil {
			curVer = km.rowVersionAt(i)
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
			if rr.dirty {
				entry.stagedPreDirty = true
			}
			if rebuildAllRows || forceRowDirty || (km != nil && curVer != entry.committedVer) {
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

		prevPrefix := b.slotRowPrefix
		b.slotRowPrefix = entry.prefix
		rn := b.buildComponent(entry.comp, parent, owner, entry.scope, ts, disabled)
		b.slotRowPrefix = prevPrefix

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
	b.restoreLocalCallback(prevLG, prevLI)
	b.restoreOutput(prevEncOut)
	b.componentOwner, b.componentOutputID = prevOwner, prevOutput
	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
	if doneVerify != nil {
		doneVerify()
	}

	s.stagedRows = newRows
	s.stagedByKey = newByKey
	s.stagedEnd = len(parent.children)

	for _, oldRow := range s.committedRows {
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
	if !b.w.verifying() && !b.w.rechecking {
		if n := adapter.notifier(); n != nil {
			n.syncBeforeRead(nil)
		}
	}
	keys, full := forEachVerifyKeys(b.w, adapter)
	n := len(keys)
	if !full {
		n = adapter.len()
	}
	seen := make(map[string]struct{}, n)
	for i := range n {
		var k string
		if full {
			k = keys[i]
		} else {
			k = adapter.key(i)
		}
		if k == "" {
			b.errorf("ForEach key at index %d %s must not be empty", i, atScope(feScope))
			continue
		}
		if strings.Contains(k, "/") {
			b.errorf("ForEach key %q %s must not contain '/'", k, atScope(feScope))
			continue
		}
		if _, dup := seen[k]; dup {
			b.errorf("duplicate ForEach key %q %s", k, atScope(feScope))
			continue
		}
		seen[k] = struct{}{}
		rowScope := joinID(feScope, k)
		el := verifyValue(b.w, "Component:"+rowScope, func() Element {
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
			el := adapter.buildRow(cx, i)
			if el != nil && isNilElement(el) {
				return nil
			}
			return el
		})
		prevPrefix := b.slotRowPrefix
		b.slotRowPrefix = forEachRowPrefix(childIdx, k)
		rn := b.build(el, parent, owner, rowScope, ts, disabled)
		b.slotRowPrefix = prevPrefix
		if rn != nil {
			parent.children = append(parent.children, rn)
		}
	}
}

func (b *builder) buildForEachVerify(adapter forEachModelAdapter, parent *node, owner View, feScope string, ts textStyle, disabled bool, childIdx int) {
	w := b.w
	e := w.views[owner]
	parentKey := b.slotOf(parent).key
	slotKey := forEachSlotKey{
		owner:     e,
		scope:     feScope,
		parentKey: parentKey,
		index:     childIdx,
		depth:     uint8(b.compDepth),
	}
	s := w.forEaches[slotKey]
	origS := s
	if w.verifySource != nil && s != nil {
		origKey := slotKey
		origKey.owner = w.verifySource.views[owner]
		if orig := w.verifySource.forEaches[origKey]; orig != nil {
			origS = orig
		}
	}
	hasStagedRows := s != nil && (s.stagedRebuilt || s.stagedSpliced) && s.stagedByKey != nil
	hasActive := s != nil && (s.committedValid || hasStagedRows)
	if !hasActive {
		b.buildForEachUncached(adapter, parent, owner, feScope, ts, disabled, childIdx)
		return
	}
	activeRows := s.committedRows
	activeByKey := s.committedByKey
	activeSeq := s.committedSeq
	if hasStagedRows {
		activeRows = s.stagedRows
		activeByKey = s.stagedByKey
		activeSeq = s.stagedSeq
	}
	if w.verifyValueReaders != nil {
		w.checkValueVersions(valueReaderKey{owner, origS, valueBuild})
	}
	ownerOutput := e.output
	if b.componentOwner == owner && b.componentOutputID != 0 {
		ownerOutput = b.componentOutputID
	}
	outerR, outerFound := e.comps[origS]
	km := adapter.keyedVersion()
	outerChanged := !outerFound || outerR.output == 0 || outerR.parentOutput != ownerOutput || outerR.scope != feScope ||
		(outerR.readDirection != LayoutDirectionAutomatic && outerR.readDirection != ts.layoutDirection) ||
		(outerR.readTheme && !themesEqual(outerR.theme, b.th)) ||
		(b.inLocalCallback && (e.build == nil || outerR.build == nil || w.verify.forEachFull[origS]))
	keys, full := forEachVerifyKeys(w, adapter)
	n := len(keys)
	if !full {
		n = adapter.len()
	}
	var replayWork []*forEachRowEntry
	usedDeltas := false
	if km == nil && !outerChanged {
		if notifier := adapter.notifier(); notifier != nil {
			notifier.syncBeforeRead(nil)
			replayWork, _, usedDeltas = resolveNotifierRowReplayFrom(activeRows, activeSeq, hasActive, notifier, n)
		}
	}
	unprovableNotifier := km == nil && adapter.notifier() != nil && hasActive && !outerChanged && !usedDeltas
	if w.verify != nil && !outerChanged && !(km == nil && adapter.notifier() == nil) && !unprovableNotifier && w.verify.forEachFull[origS] {
		b.errorf("AMBI_VERIFY_INCREMENTAL: ForEach %s ran full row rebuild while enclosing closure output was unchanged", atScope(feScope))
	}
	ranAll := outerChanged || unprovableNotifier || (km == nil && adapter.notifier() == nil && w.verify.forEachFull[origS])
	seen := make(map[string]struct{}, n)
	for i := range n {
		var k string
		if full {
			k = keys[i]
		} else {
			k = adapter.key(i)
		}
		if k == "" {
			b.errorf("ForEach key at index %d %s must not be empty", i, atScope(feScope))
			continue
		}
		if strings.Contains(k, "/") {
			b.errorf("ForEach key %q %s must not contain '/'", k, atScope(feScope))
			continue
		}
		if _, dup := seen[k]; dup {
			b.errorf("duplicate ForEach key %q %s", k, atScope(feScope))
			continue
		}
		seen[k] = struct{}{}
		rowScope := joinID(feScope, k)

		var entry *forEachRowEntry
		mismatchDirty := false
		if usedDeltas && !outerChanged {
			if i < len(replayWork) {
				if cand := replayWork[i]; cand != nil {
					if cand.key == k {
						entry = cand
					} else {
						entry = activeByKey[k]
						mismatchDirty = true
					}
				}
			}
		} else {
			entry = activeByKey[k]
		}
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
			entryVer := entry.committedVer
			if entry.stagedValid {
				entryVer = entry.stagedVer
			}
			if full {
				rowChanged = rowVersionByKey(km, k, i) != entryVer
			} else {
				rowChanged = km.rowVersionAt(i) != entryVer
			}
		}
		ranBuild := ranAll || entry == nil || !hasR || r.dirty || r.scope != rowScope ||
			(r.readDirection != LayoutDirectionAutomatic && r.readDirection != ts.layoutDirection) ||
			(r.readTheme && !themesEqual(r.theme, b.th)) ||
			rowChanged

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
		prevEncOut := b.pushOutput(rowOut)
		prevPrefix := b.slotRowPrefix
		prevDyn := b.dynamicLower()
		if ranBuild {
			b.setDynamicLower(true)
		}
		b.componentOwner, b.componentOutputID = owner, rowOut
		b.compDepth += 2
		b.slotRowPrefix = forEachRowPrefix(childIdx, k)
		prevLG, prevLI := b.resetLocalCallback()
		rn := b.build(el, parent, owner, rowScope, ts, disabled)
		b.restoreLocalCallback(prevLG, prevLI)
		b.setDynamicLower(prevDyn)
		b.slotRowPrefix = prevPrefix
		b.compDepth -= 2
		b.restoreOutput(prevEncOut)
		b.componentOwner, b.componentOutputID = prevOwner, prevOutput
		if rn != nil {
			parent.children = append(parent.children, rn)
		}
	}
}

func (b *builder) forEachPathTo(c, d *viewBuildCache) bool {
	if e := b.w.views[d.view]; e == nil {
		return false
	}
	if d.outer != c || len(d.more) != 0 || d.private || !d.stale && len(d.inner) == 0 {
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
	if a := s.committedAdapter; a != nil {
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
	prevEncOut := b.pushOutput(r.output)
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
		b.restoreOutput(prevEncOut)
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
	a := s.committedAdapter
	if a == nil {
		return true
	}
	if n := a.notifier(); n != nil {
		n.syncBeforeRead(nil)
		return n.logSeq != s.committedSeq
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
	if rc.hasMountedActions {
		b.restoreMountedActions(rc, nil)
	}
	if rc.hasThemeScopes {
		b.restoreThemeScopes(rc, nil)
	}
	if rc.hasRadioTargets {
		b.restoreRadioTargets(rc, nil)
	}
}

func (b *builder) forEachRowUpdates(c *viewBuildCache, s *forEachSlot, d *viewBuildCache, e *viewEntry, pOld, cp *node) bool {
	w := b.w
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

	wasMounted := d.hasMountedActions
	wasThemed := d.hasThemeScopes
	restoreRows := wasMounted || wasThemed || d.hasRadioTargets
	var rebuiltSet map[*viewBuildCache]bool
	if restoreRows || (w.verify != nil && !w.verify.replaying) {
		rebuiltSet = make(map[*viewBuildCache]bool, len(dirtyList))
	}
	start := s.activeStart()
	end := s.activeEnd()
	allVisible := end-start == len(s.committedRows)
	var childOffsets []int
	offsetsReady := false
	childOffsetOf := func(rowIdx int) int {
		if allVisible {
			return start + rowIdx
		}
		if len(dirtyList) <= 4 {
			pos := 0
			for i := range rowIdx {
				if s.committedRows[i].currentNode() != nil {
					pos++
				}
			}
			return start + pos
		}
		if !offsetsReady {
			childOffsets = make([]int, len(s.committedRows))
			pos := 0
			for i, row := range s.committedRows {
				childOffsets[i] = pos
				if row.currentNode() != nil {
					pos++
				}
			}
			offsetsReady = true
		}
		return start + childOffsets[rowIdx]
	}

	b.viewBuilds = append(b.viewBuilds, d)
	b.pushViewSeenAt()
	prevValBoundaries := d.valueBoundaries
	d.hasMountedActions = false
	d.hasThemeScopes = false
	d.mountedActions = d.mountedActions[:0]
	layoutDirty := false
	needNilSplice := false
	var builtRowCaches []*viewBuildCache
	if d.hasToolbars {
		builtRowCaches = make([]*viewBuildCache, 0, len(dirtyList))
	}

	for _, rc := range dirtyList {
		comp, ok := rc.component.(*forEachRowComp)
		if !ok || comp.entry == nil || comp.entry.slot != s {
			d.hasMountedActions, d.hasThemeScopes = wasMounted, wasThemed
			b.popViewSeenAt()
			b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
			b.collision()
			return false
		}
		entry := comp.entry
		rowIdx := entry.committedPos
		oldNode := entry.currentNode()
		childIdxInCP := childOffsetOf(rowIdx)

		entry.stagedValid = true
		entry.stagedPos = rowIdx
		entry.stagedVer = entry.committedVer
		if km := s.committedAdapter.keyedVersion(); km != nil {
			entry.stagedVer = km.rowVersionAt(rowIdx)
		}

		var newCache *viewBuildCache
		var newNode *node

		b.slotRowPrefix = entry.prefix
		inRow := b.viewInput(cp, entry.scope, d.input.text, d.input.disabled)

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
			if rr, ok := e.comps[comp]; ok && rr.dirty {
				entry.stagedPreDirty = true
			}
			b.compDepth += 2
			newCache, newNode = b.rebuildPathComponentStep(rc, e, cp, inRow)
			b.compDepth -= 2
			newCache.outer = d
			d.views[rowIdx] = newCache
		}
		if d.hasToolbars {
			builtRowCaches = append(builtRowCaches, newCache)
		}
		b.slotRowPrefix = ""

		if newNode == nil && oldNode == nil {
			entry.stagedNode = nil
			entry.stagedCache = newCache
			s.stagedDirtyRows = append(s.stagedDirtyRows, entry)
			d.valueBoundaries += newCache.valueBoundaries - rc.valueBoundaries
			if rebuiltSet != nil {
				rebuiltSet[newCache] = true
			}
			continue
		}
		entry.stagedNode = newNode
		entry.stagedCache = newCache
		s.stagedDirtyRows = append(s.stagedDirtyRows, entry)
		if rebuiltSet != nil {
			rebuiltSet[newCache] = true
		}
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
			cp.children[childIdxInCP] = newNode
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
		newSection := make([]*node, 0, len(s.committedRows))
		for _, row := range s.committedRows {
			nd := row.currentNode()
			if row.stagedValid {
				nd = row.stagedNode
			}
			if nd != nil {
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
	hasTB := false
	hasTheme := false
	for _, vc := range d.views {
		if vc == nil {
			continue
		}
		if vc.hasToolbars {
			hasTB = true
			if d.hasToolbars && !slices.Contains(builtRowCaches, vc) {
				b.collectViewToolbars(vc, nil)
			}
		}
		if vc.hasThemeScopes {
			hasTheme = true
		}
	}
	d.hasToolbars = hasTB
	if hasTB {
		b.markToolbars()
	}
	d.hasThemeScopes = hasTheme
	if hasTheme {
		for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasThemeScopes; i-- {
			b.viewBuilds[i].hasThemeScopes = true
		}
	}
	c.valueBoundaries += d.valueBoundaries - prevValBoundaries

	if layoutDirty {
		b.detachNodeBuild(cp, pOld.nodeBuild)
		b.refreshLayout(cp, true)
	}
	return true
}

func (b *builder) forEachSplicePath(c *viewBuildCache, s *forEachSlot, d *viewBuildCache, e *viewEntry, pOld, cp *node) bool {
	w := b.w
	adapter := s.committedAdapter
	if adapter == nil {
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
	s.stagedLocalGen = s.committedLocalGen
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
	var curSeq uint64
	canReplayDeltas := false
	var deltas []modelDelta
	if n := adapter.notifier(); n != nil {
		n.trackSource(feCx, &n.structSrc, nil)
		deltas, curSeq, canReplayDeltas = n.deltasSince(s.committedSeq)
	}

	clear(d.inner)
	d.inner = d.inner[:0]
	d.used = w.passSeq
	d.stale = false
	d.output = feOutput

	s.stagedRebuilt = true
	s.stagedSpliced = true
	s.stagedAdapter = adapter
	s.stagedSeq = curSeq

	newLen := adapter.len()
	var work []*forEachRowEntry
	usedDeltas := false

	if canReplayDeltas {
		var removed []*forEachRowEntry
		work, removed, usedDeltas = replayForEachDeltas(s.committedRows, deltas, newLen)
		if usedDeltas && len(removed) != 0 {
			s.stagedRemoved = append(s.stagedRemoved, removed...)
		}
	}

	if !usedDeltas {
		work = make([]*forEachRowEntry, newLen)
		usedOld := make(map[*forEachRowEntry]bool, len(s.committedRows))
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
			if old := s.committedByKey[k]; old != nil && !usedOld[old] {
				work[i] = old
				usedOld[old] = true
			}
		}
		for _, old := range s.committedRows {
			if !usedOld[old] {
				s.stagedRemoved = append(s.stagedRemoved, old)
			}
		}
	}

	km := adapter.keyedVersion()
	newByKey := make(map[string]*forEachRowEntry, newLen)
	newViews := make([]*viewBuildCache, 0, newLen)
	newSection := make([]*node, 0, newLen)
	rebuiltSet := make(map[*viewBuildCache]bool)
	d.views = make([]*viewBuildCache, 0, newLen)

	b.viewBuilds = append(b.viewBuilds, d)
	b.pushViewSeenAt()
	prevEncOut := b.pushOutput(feOutput)
	b.componentOutputID = feOutput
	b.compDepth++

	prevValBoundaries := d.valueBoundaries
	wasMounted, wasThemed := d.hasMountedActions, d.hasThemeScopes
	d.hasMountedActions = false
	d.hasThemeScopes = false
	d.mountedActions = d.mountedActions[:0]
	abort := func() bool {
		d.hasMountedActions, d.hasThemeScopes = wasMounted, wasThemed
		b.compDepth--
		b.restoreOutput(prevEncOut)
		b.popViewSeenAt()
		b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]
		return false
	}
	var valBoundaries int
	if d.safe {
		valBoundaries = 1
	}

	for i := range newLen {
		entry := work[i]
		if entry == nil {
			k := adapter.key(i)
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
			}
			newByKey[k] = entry

			b.slotRowPrefix = entry.prefix
			rn := b.buildComponent(entry.comp, cp, e.view, entry.scope, d.input.text, d.input.disabled)
			b.slotRowPrefix = ""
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
		curVer := entry.committedVer
		if km != nil {
			curVer = km.rowVersionAt(i)
		}
		rc := entry.committedCache
		// Once a structural change marks d stale, addInner stops recording
		// later invalidations. The row itself still tracks them.
		needsRebuild := rc == nil || rc.stale || len(rc.inner) != 0 || curVer != entry.committedVer || (!usedDeltas && km == nil)

		if !needsRebuild {
			if rc.hasToolbars {
				b.collectViewToolbars(rc, nil)
			}
			b.restoreForEachRow(rc)
			curNode := entry.currentNode()
			entry.stagedValid = true
			entry.stagedPos = i
			entry.stagedVer = curVer
			entry.stagedNode = curNode
			entry.stagedCache = rc
			newViews = append(newViews, rc)
			valBoundaries += rc.valueBoundaries
			if curNode != nil {
				newSection = append(newSection, curNode)
			}
			continue
		}

		entry.stagedValid = true
		entry.stagedPos = i
		entry.stagedVer = curVer
		if rr, ok := e.comps[entry.comp]; ok {
			if rr.dirty {
				entry.stagedPreDirty = true
			}
			if curVer != entry.committedVer || (!usedDeltas && km == nil) {
				rr.dirty = true
				e.comps[entry.comp] = rr
				w.staleView(rr.build)
			}
		}
		oldNode := entry.currentNode()
		b.slotRowPrefix = entry.prefix
		inRow := b.viewInput(cp, entry.scope, d.input.text, d.input.disabled)
		var newCache *viewBuildCache
		var newNode *node
		if rc != nil && oldNode != nil && !rc.stale && len(rc.inner) > 0 && curVer == entry.committedVer &&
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
			b.compDepth++
			newCache, newNode = b.rebuildPathComponentStep(rc, e, cp, inRow)
			b.compDepth--
			newCache.outer = d
		}
		b.slotRowPrefix = ""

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
	b.restoreOutput(prevEncOut)
	b.popViewSeenAt()
	b.viewBuilds = b.viewBuilds[:len(b.viewBuilds)-1]

	d.views = newViews
	hasTB := false
	hasTheme := false
	for _, vc := range newViews {
		if vc == nil {
			continue
		}
		if vc.hasToolbars {
			hasTB = true
		}
		if vc.hasThemeScopes {
			hasTheme = true
		}
	}
	d.hasToolbars = hasTB
	if hasTB {
		b.markToolbars()
	}
	d.hasThemeScopes = hasTheme
	if hasTheme {
		for i := len(b.viewBuilds) - 1; i >= 0 && !b.viewBuilds[i].hasThemeScopes; i-- {
			b.viewBuilds[i].hasThemeScopes = true
		}
	}
	d.valueBoundaries = valBoundaries
	c.valueBoundaries += d.valueBoundaries - prevValBoundaries

	start, end := s.activeStart(), s.activeEnd()
	cp.children = slices.Replace(cp.children, start, end, newSection...)

	s.stagedHasRange = true
	s.stagedStart = start
	s.stagedEnd = start + len(newSection)
	s.stagedRows = work
	s.stagedByKey = newByKey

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
