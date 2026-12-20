package ui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
)

const maxModelDeltaLog = 256

type modelDeltaKind uint8

const (
	modelDeltaInsert modelDeltaKind = iota
	modelDeltaRemove
	modelDeltaMove
	modelDeltaSwap
	modelDeltaChange
	modelDeltaReorder
	modelDeltaReset
)

type modelDelta struct {
	kind  modelDeltaKind
	index int
	count int
	key   string
}

// ModelNotifier tracks structural and row-level changes for a custom
// ListModel[T] implementation without copying items into a separate Model[T].
//
// Embed ModelNotifier in a custom model struct and call the Notify* methods
// (or Batch) after mutating the backing storage on the UI thread. A zero-value
// ModelNotifier is ready to use; do not copy it after first use.
type ModelNotifier struct {
	app        atomic.Pointer[valueDomain]
	lenSrc     valueSource
	structSrc  valueSource
	rowBuckets map[string]*modelRowBucket

	structVer    uint64
	keyChangeVer uint64
	logStart     uint64
	logSeq       uint64
	deltas       []modelDelta

	batchDepth         int
	batchLenDirty      bool
	batchStructDirty   bool
	mutating           bool
	batchChangedKeys   map[string]bool
	batchDeltaOverflow bool

	ext *modelNotifierExt
}

// modelNotifierHost is implemented by a derived model that owns the
// notifier, so readers of the notifier also pull and keep alive its host.
type modelNotifierHost interface {
	bindHost(domain *valueDomain)
	pullHost(domain *valueDomain)
	hostNode() *derivedNode
	stageHostReader(r *valueReader)
	subscribeHostReader(r *valueReader)
	unsubscribeHostReader(r *valueReader)
	releaseHostStaged(r *valueReader)
	verifyHostInputs()
	syncBeforeRead(at ReadContext)
}

type modelSourceEdge struct {
	source   *valueSource
	dep      any // holds modelKeyEdge(this edge)
	notifier *ModelNotifier
	staged   int
}

func (e *modelSourceEdge) stage(r *valueReader) {
	e.staged++
	if h := e.notifier.host(); h != nil {
		h.stageHostReader(r)
	}
}

func (e *modelSourceEdge) isChangeSource() bool {
	return e.notifier != nil && e.notifier.ext != nil && e.source == &e.notifier.ext.changeSrc
}

func (e *modelSourceEdge) subscribeModelKey(r *valueReader, index int) {
	if h := e.notifier.host(); h != nil {
		h.subscribeHostReader(r)
	}
	if e.isChangeSource() {
		e.notifier.resumeRowChanges()
		e.notifier.ext.changeHadReader = true
	}
	e.source.subscribe(r, index)
}

func (e *modelSourceEdge) pauseIfIdle() {
	if e.isChangeSource() && e.notifier.ext.changeHadReader && !e.source.hasReaders() && e.staged == 0 {
		e.notifier.ext.changeHadReader = false
		e.notifier.pauseRowChanges()
	}
}

func (e *modelSourceEdge) unsubscribeModelKey(r *valueReader, index int) {
	e.source.unsubscribe(r, index)
	e.pauseIfIdle()
	if h := e.notifier.host(); h != nil {
		h.unsubscribeHostReader(r)
	}
}

func (e *modelSourceEdge) releaseSelectorStaged(r *valueReader) {
	if e.staged > 0 {
		e.staged--
	}
	e.pauseIfIdle()
	if h := e.notifier.host(); h != nil {
		h.releaseHostStaged(r)
	}
}

func (e *modelSourceEdge) pullModelKey(domain *valueDomain) {
	if h := e.notifier.host(); h != nil {
		h.pullHost(domain)
	}
}

func (e *modelSourceEdge) bindModelKey(domain *valueDomain) {
	e.notifier.bind(domain)
	if h := e.notifier.host(); h != nil {
		h.bindHost(domain)
	}
}

func (e *modelSourceEdge) modelParent() *derivedNode {
	if h := e.notifier.host(); h != nil {
		return h.hostNode()
	}
	return nil
}

func (e *modelSourceEdge) verifyModelInputs() {
	if h := e.notifier.host(); h != nil {
		h.verifyHostInputs()
	}
}

type modelNotifierExt struct {
	host modelNotifierHost

	lenEdge    *modelSourceEdge
	structEdge *modelSourceEdge
	changeEdge *modelSourceEdge

	changeSrc       valueSource
	changeEnabled   bool
	changeLogStart  uint64
	changeLogSeq    uint64
	changeRing      []string
	changePaused    bool
	changeHadReader bool
}

func (n *ModelNotifier) host() modelNotifierHost {
	if n == nil || n.ext == nil {
		return nil
	}
	return n.ext.host
}

func (n *ModelNotifier) hasRowChanges() bool {
	return n != nil && n.ext != nil && n.ext.changeEnabled
}

func (n *ModelNotifier) ensureExt() *modelNotifierExt {
	if n.ext == nil {
		n.ext = &modelNotifierExt{}
		if d := n.app.Load(); d != nil {
			n.ext.changeSrc.bind(d)
		}
	}
	return n.ext
}

// enableRowChanges starts recording row content changes for a downstream
// derived model.
func (n *ModelNotifier) enableRowChanges() *modelNotifierExt {
	ext := n.ensureExt()
	ext.changeEnabled = true
	return ext
}

func (n *ModelNotifier) setHost(h modelNotifierHost) {
	n.ensureExt().host = h
}

// edgeForSource returns the edge that links reads of src to the notifier's
// host, or of its change source. Plain models without a host read lenSrc and
// structSrc directly.
func (n *ModelNotifier) edgeForSource(src *valueSource) *modelSourceEdge {
	if n == nil || n.ext == nil || src == nil {
		return nil
	}
	ext := n.ext
	var slot **modelSourceEdge
	switch {
	case src == &ext.changeSrc:
		slot = &ext.changeEdge
	case ext.host == nil:
		return nil
	case src == &n.lenSrc:
		slot = &ext.lenEdge
	case src == &n.structSrc:
		slot = &ext.structEdge
	default:
		return nil
	}
	if *slot == nil {
		e := &modelSourceEdge{source: src, notifier: n}
		e.dep = modelKeyEdge(e)
		*slot = e
	}
	return *slot
}

func (n *ModelNotifier) syncBeforeRead(at ReadContext) {
	if h := n.host(); h != nil {
		h.syncBeforeRead(at)
	}
}

func (n *ModelNotifier) publishDerivedCommit(
	deltas []modelDelta,
	resetAll bool,
	reorderAll bool,
	lenChanged bool,
	structChanged bool,
	contentChangedKeys []string,
	edgeKeys []string,
) {
	if resetAll {
		n.appendDelta(modelDelta{kind: modelDeltaReset})
		structChanged = true
	} else if reorderAll {
		n.appendDelta(modelDelta{kind: modelDeltaReorder})
		structChanged = true
	} else if len(deltas) > 0 {
		if len(deltas) > maxModelDeltaLog {
			n.appendDelta(modelDelta{kind: modelDeltaReset})
		} else {
			for _, d := range deltas {
				n.appendDelta(d)
			}
		}
		structChanged = true
	}
	if structChanged {
		n.structVer++
		n.keyChangeVer++
	} else if len(contentChangedKeys) > 0 || len(edgeKeys) > 0 {
		n.keyChangeVer++
	}
	if lenChanged {
		n.lenSrc.notifyChanged(causeDerived)
	}
	if structChanged {
		n.structSrc.notifyChanged(causeDerived)
	}
	if len(contentChangedKeys) > 0 {
		ext := n.ext
		if ext != nil && ext.changeEnabled && !ext.changePaused {
			if len(contentChangedKeys) > maxModelDeltaLog {
				n.markChangeLogOverflow()
			} else {
				for _, k := range contentChangedKeys {
					n.recordRowChange(k)
				}
			}
		}
		for _, k := range contentChangedKeys {
			if b := n.rowBuckets[k]; b != nil {
				b.source.notifyChanged(causeDerived)
			}
		}
		if ext != nil && ext.changeEnabled {
			ext.changeSrc.notifyChanged(causeDerived)
		}
	}
	for _, k := range edgeKeys {
		if b := n.rowBuckets[k]; b != nil {
			b.source.notifyChanged(causeDerived)
		}
	}
}

type modelRowBucket struct {
	source        valueSource
	dep           any // holds modelKeyEdge(this bucket); addressed by valueRead.dep
	notifier      *ModelNotifier
	key           string
	staged        int
	detachedAtVer uint64
	detached      bool
}

// canonicalReadFor resolves a detached bucket to the key's current bucket
// when the caller reads in the notifier's own application.
func (b *modelRowBucket) canonicalReadFor(domain *valueDomain) (*valueSource, *any) {
	if b.detached && b.notifier != nil && domain != nil && b.notifier.app.Load() == domain {
		if cur := b.notifier.rowBuckets[b.key]; cur != nil {
			return &cur.source, &cur.dep
		}
	}
	return &b.source, &b.dep
}

func (b *modelRowBucket) canonicalReadSourceFor(domain *valueDomain) *valueSource {
	s, _ := b.canonicalReadFor(domain)
	return s
}

func (b *modelRowBucket) canonicalKey() condCanonicalKey {
	return condCanonicalKey{owner: b.notifier, key: b.key}
}

func (b *modelRowBucket) matchesCanonicalKey(owner any, key any) bool {
	n, okOwner := owner.(*ModelNotifier)
	k, okKey := key.(string)
	return okOwner && okKey && b.notifier == n && b.key == k
}

func (b *modelRowBucket) subscribeModelKey(r *valueReader, index int) {
	if h := b.notifier.host(); h != nil {
		h.subscribeHostReader(r)
	}
	if b.detached && b.notifier != nil {
		domain := b.notifier.app.Load()
		cur := b.notifier.rowBuckets[b.key]
		if cur == nil {
			if b.notifier.rowBuckets == nil {
				b.notifier.rowBuckets = make(map[string]*modelRowBucket)
			}
			b.detached = false
			b.notifier.rowBuckets[b.key] = b
			if domain != nil {
				b.source.bind(domain)
			}
		} else if cur != b {
			if domain != nil {
				cur.source.bind(domain)
			}
			r.reads[index].source = &cur.source
			r.reads[index].dep = &cur.dep
			r.reads[index].version = cur.source.version
			cur.source.subscribe(r, index)
			return
		}
	}
	b.source.subscribe(r, index)
}

func (b *modelRowBucket) unsubscribeModelKey(r *valueReader, index int) {
	b.source.unsubscribe(r, index)
	b.pruneIfIdle()
	if h := b.notifier.host(); h != nil {
		h.unsubscribeHostReader(r)
	}
}

func (b *modelRowBucket) releaseSelectorStaged(r *valueReader) {
	b.staged--
	if b.staged < 0 {
		b.staged = 0
	}
	b.pruneIfIdle()
	if h := b.notifier.host(); h != nil {
		h.releaseHostStaged(r)
	}
}

func (b *modelRowBucket) pullModelKey(domain *valueDomain) {
	if h := b.notifier.host(); h != nil {
		h.pullHost(domain)
	}
	if b.detached && b.notifier != nil && b.notifier.keyChangeVer != b.detachedAtVer {
		b.source.version++
		b.detachedAtVer = b.notifier.keyChangeVer
	}
}

func (b *modelRowBucket) bindModelKey(domain *valueDomain) {
	b.source.bind(domain)
	if b.notifier != nil {
		b.notifier.bind(domain)
		if h := b.notifier.host(); h != nil {
			h.bindHost(domain)
		}
	}
}

func (b *modelRowBucket) modelParent() *derivedNode {
	if h := b.notifier.host(); h != nil {
		return h.hostNode()
	}
	return nil
}

func (b *modelRowBucket) verifyModelInputs() {
	if h := b.notifier.host(); h != nil {
		h.verifyHostInputs()
	}
}

func (b *modelRowBucket) pruneIfIdle() {
	if b.staged <= 0 && !b.source.hasReaders() && b.notifier != nil {
		if cur := b.notifier.rowBuckets[b.key]; cur == b {
			b.detached = true
			b.detachedAtVer = b.notifier.keyChangeVer
			delete(b.notifier.rowBuckets, b.key)
			if len(b.notifier.rowBuckets) == 0 {
				b.notifier.rowBuckets = nil
			}
		}
	}
}

type observableListModel interface {
	modelNotifier() *ModelNotifier
}

type keyedIndexModel interface {
	indexByRowKey(key string, hint int) int
}

type keyedVersionModel interface {
	keyedIndexModel
	rowVersionAt(index int) uint64
}

type immutableRowSnapshot interface {
	rowSnapshotID() any
}

type precomputedSectionModel interface {
	sectionCounts() (itemCount int, prefix []int32)
}

type liveRowResolver interface {
	liveResolveRow(i int) bool
}

func (n *ModelNotifier) modelNotifier() *ModelNotifier { return n }

func (n *ModelNotifier) checkOwner(domain *valueDomain) {
	if owner := n.app.Load(); owner != nil && owner != domain && (domain == nil || !domain.contextless) {
		panic("observable model read by another application")
	}
}

func (n *ModelNotifier) bind(domain *valueDomain) {
	if domain != nil && domain.contextless {
		return
	}
	if n.app.Load() != domain && !n.app.CompareAndSwap(nil, domain) {
		n.checkOwner(domain)
	}
	n.lenSrc.bind(domain)
	n.structSrc.bind(domain)
	if n.ext != nil {
		n.ext.changeSrc.bind(domain)
	}
}

func (n *ModelNotifier) canWrite() bool {
	if n.mutating {
		panic("Model write during Model callback")
	}
	a := n.app.Load()
	if computingDerived(a) {
		panic("Model write during Derived computation")
	}
	if a != nil {
		switch a.phase {
		case valueAppCheck:
			return false
		case valueAppFrame:
			panic("Model write during build or paint")
		}
	} else if valueChecks.Load() != 0 && inValueCheck() {
		return false
	}
	return true
}

func (n *ModelNotifier) leaveMutation() {
	n.mutating = false
}

// bucketFor returns the key's bucket. An untracked read gets the current
// bucket when one exists in its application, or a detached bucket that is
// not registered until a reader subscribes to it.
func (n *ModelNotifier) bucketFor(domain *valueDomain, key string, bind bool) *modelRowBucket {
	if !bind {
		if domain != nil && n.app.Load() == domain {
			if b := n.rowBuckets[key]; b != nil {
				return b
			}
		}
		b := &modelRowBucket{notifier: n, key: key, detached: true, detachedAtVer: n.keyChangeVer}
		b.dep = modelKeyEdge(b)
		return b
	}
	if n.rowBuckets == nil {
		n.rowBuckets = make(map[string]*modelRowBucket)
	}
	b := n.rowBuckets[key]
	if b == nil {
		b = &modelRowBucket{notifier: n, key: key}
		b.dep = modelKeyEdge(b)
		n.rowBuckets[key] = b
	}
	if domain != nil {
		b.source.bind(domain)
	}
	return b
}

// tempBucketFor finds the bucket an untracked computation already read for
// key, so repeated reads within one evaluation reuse one edge.
func (n *ModelNotifier) tempBucketFor(clock *derivedClock, key string) *modelRowBucket {
	if clock.domain != nil && n.app.Load() == clock.domain {
		if existing := n.rowBuckets[key]; existing != nil {
			return existing
		}
	}
	if clock.tempEdges != nil {
		deps, edgeMap := clock.tempEdges.activeTempEdges()
		if edgeMap != nil {
			if mb, ok := clock.lookupTempEdge(n, key).(*modelRowBucket); ok && mb.notifier == n && mb.key == key {
				return mb
			}
		} else {
			for i := range deps {
				if dep := deps[i].read.dep; dep != nil {
					if mb, ok := (*dep).(*modelRowBucket); ok && mb.notifier == n && mb.key == key {
						return mb
					}
				}
			}
		}
	}
	if !clock.skipNextReads {
		for _, read := range clock.reader.next {
			if mb, ok := read.modelEdge().(*modelRowBucket); ok && mb.notifier == n && mb.key == key {
				return mb
			}
		}
	}
	return n.bucketFor(clock.domain, key, false)
}

// trackClockSource records a computation's read of src and returns its index
// in the next read set, or -1 when the read is not kept there.
func (n *ModelNotifier) trackClockSource(clock *derivedClock, src *valueSource) int {
	clock.checkActive()
	n.checkOwner(clock.domain)
	if clock.readOnly {
		return -1
	}
	if clock.tracking {
		if h := n.host(); h != nil {
			h.bindHost(clock.domain)
		}
		n.bind(clock.domain)
	}
	edge := n.edgeForSource(src)
	var dep *any
	if edge != nil {
		dep = &edge.dep
	}
	before := len(clock.reader.next)
	index := clock.read(src, dep)
	if clock.tracking && edge != nil && (len(clock.reader.next) != before || (clock.skipNextReads && edge.staged == 0 && !src.hasReaders())) {
		edge.stage(clock.reader)
		clock.domain.stagedSelectors = append(clock.domain.stagedSelectors, stagedSelectorRead{
			reader: clock.reader,
			edge:   edge,
		})
	}
	return index
}

func (n *ModelNotifier) trackSource(at ReadContext, src *valueSource, snapshotFn func(*valueReader)) {
	if clock, ok := at.(*derivedClock); ok {
		n.trackClockSource(clock, src)
		return
	}
	w, key := valueReadAt(at)
	domain := w.app.valueDomain()
	n.checkOwner(domain)
	if key.phase == valueUntracked || w.rechecking || w.verifying() {
		return
	}
	if h := n.host(); h != nil {
		h.bindHost(domain)
	}
	n.bind(domain)
	if edge := n.edgeForSource(src); edge != nil {
		if r := src.trackDep(w, key, &edge.dep); r != nil {
			edge.stage(r)
			if snapshotFn != nil && w.verifyIncremental {
				snapshotFn(r)
			}
		}
		return
	}
	if r := src.track(w, key); r != nil && snapshotFn != nil && w.verifyIncremental {
		snapshotFn(r)
	}
}

// trackClockRowKey records a computation's read of the row rowKey and returns
// its index in the next read set, or -1 when the read is not kept there.
func (n *ModelNotifier) trackClockRowKey(clock *derivedClock, rowKey string) int {
	clock.checkActive()
	n.checkOwner(clock.domain)
	if clock.readOnly || rowKey == "" {
		return -1
	}
	var bucket *modelRowBucket
	if clock.tracking {
		if h := n.host(); h != nil {
			h.bindHost(clock.domain)
		}
		n.bind(clock.domain)
		bucket = n.bucketFor(clock.domain, rowKey, true)
	} else {
		bucket = n.tempBucketFor(clock, rowKey)
	}
	before := len(clock.reader.next)
	index := clock.read(&bucket.source, &bucket.dep)
	if clock.tracking && (len(clock.reader.next) != before || (clock.skipNextReads && bucket.staged == 0 && !bucket.source.hasReaders())) {
		bucket.staged++
		if h := n.host(); h != nil {
			h.stageHostReader(clock.reader)
		}
		clock.domain.stagedSelectors = append(clock.domain.stagedSelectors, stagedSelectorRead{
			reader: clock.reader,
			edge:   bucket,
		})
	}
	return index
}

func (n *ModelNotifier) trackRowKey(at ReadContext, rowKey string, snapshotFn func(*valueReader)) {
	if rowKey == "" {
		return
	}
	if clock, ok := at.(*derivedClock); ok {
		n.trackClockRowKey(clock, rowKey)
		return
	}
	w, readerKey := valueReadAt(at)
	domain := w.app.valueDomain()
	n.checkOwner(domain)
	if readerKey.phase == valueUntracked || w.rechecking || w.verifying() {
		return
	}
	if h := n.host(); h != nil {
		h.bindHost(domain)
	}
	n.bind(domain)
	bucket := n.bucketFor(domain, rowKey, true)
	if r := bucket.source.trackDep(w, readerKey, &bucket.dep); r != nil {
		bucket.staged++
		if h := n.host(); h != nil {
			h.stageHostReader(r)
		}
		if snapshotFn != nil && w.verifyIncremental {
			snapshotFn(r)
		}
	} else {
		bucket.pruneIfIdle()
	}
}

func (n *ModelNotifier) appendDelta(d modelDelta) {
	if n.batchDeltaOverflow {
		return
	}
	if d.kind == modelDeltaReset || len(n.deltas) >= maxModelDeltaLog {
		if d.kind == modelDeltaReset {
			clear(n.deltas)
			n.deltas = append(n.deltas[:0], d)
			n.logStart = n.logSeq
			n.logSeq++
			if ext := n.ext; ext != nil && ext.changeEnabled && !ext.changePaused {
				n.markChangeLogOverflow()
			}
			return
		}
		// Keep a bounded window by dropping oldest entries while advancing logStart.
		drop := len(n.deltas) - maxModelDeltaLog + 1
		copy(n.deltas, n.deltas[drop:])
		clear(n.deltas[len(n.deltas)-drop:])
		n.deltas = n.deltas[:len(n.deltas)-drop]
		n.logStart += uint64(drop)
	}
	n.deltas = append(n.deltas, d)
	n.logSeq++
}

func (n *ModelNotifier) deltasSince(cursor uint64) ([]modelDelta, uint64, bool) {
	if cursor >= n.logSeq {
		return nil, n.logSeq, true
	}
	if cursor < n.logStart {
		return nil, n.logSeq, false
	}
	off := int(cursor - n.logStart)
	return n.deltas[off:], n.logSeq, true
}

func (n *ModelNotifier) bumpWriteEpoch() {
	if a := n.app.Load(); a != nil {
		a.writes++
	}
}

func (n *ModelNotifier) emitLen() {
	if n.batchDepth > 0 {
		n.batchLenDirty = true
		return
	}
	n.bumpWriteEpoch()
	n.lenSrc.notifyChanged(causeValueSet)
}

func (n *ModelNotifier) emitStruct() {
	n.structVer++
	if n.batchDepth > 0 {
		n.batchStructDirty = true
		return
	}
	n.keyChangeVer++
	n.bumpWriteEpoch()
	n.structSrc.notifyChanged(causeValueSet)
}

func (n *ModelNotifier) recordRowChange(key string) {
	if n == nil || key == "" {
		return
	}
	ext := n.ext
	if ext == nil || !ext.changeEnabled || ext.changePaused {
		return
	}
	if len(ext.changeRing) == 0 {
		ext.changeRing = make([]string, maxModelDeltaLog)
	}
	if ext.changeLogSeq-ext.changeLogStart >= maxModelDeltaLog {
		ext.changeLogStart = ext.changeLogSeq - maxModelDeltaLog + 1
	}
	ext.changeRing[ext.changeLogSeq%maxModelDeltaLog] = key
	ext.changeLogSeq++
}

func (n *ModelNotifier) markChangeLogOverflow() {
	if n == nil {
		return
	}
	ext := n.ext
	if ext == nil || !ext.changeEnabled {
		return
	}
	clear(ext.changeRing)
	ext.changeLogSeq++
	ext.changeLogStart = ext.changeLogSeq
}

func (n *ModelNotifier) pauseRowChanges() {
	if n == nil {
		return
	}
	ext := n.ext
	if ext == nil || !ext.changeEnabled || ext.changePaused {
		return
	}
	ext.changePaused = true
	ext.changeRing = nil
	ext.changeLogSeq++
	ext.changeLogStart = ext.changeLogSeq
}

func (n *ModelNotifier) resumeRowChanges() {
	if n == nil {
		return
	}
	ext := n.ext
	if ext != nil && ext.changeEnabled && ext.changePaused {
		ext.changePaused = false
		ext.changeLogSeq++
		ext.changeLogStart = ext.changeLogSeq
	}
}

func (n *ModelNotifier) rowChangesSince(cursor uint64) ([]string, []string, uint64, bool) {
	if n == nil {
		return nil, nil, 0, true
	}
	ext := n.ext
	if ext == nil || !ext.changeEnabled {
		return nil, nil, 0, true
	}
	if ext.changePaused || cursor < ext.changeLogStart {
		return nil, nil, ext.changeLogSeq, false
	}
	if cursor >= ext.changeLogSeq {
		return nil, nil, ext.changeLogSeq, true
	}
	startIdx := int(cursor % maxModelDeltaLog)
	endIdx := int(ext.changeLogSeq % maxModelDeltaLog)
	if startIdx < endIdx {
		return ext.changeRing[startIdx:endIdx], nil, ext.changeLogSeq, true
	}
	return ext.changeRing[startIdx:], ext.changeRing[:endIdx], ext.changeLogSeq, true
}

func (n *ModelNotifier) changeSeq() uint64 {
	if n == nil {
		return 0
	}
	ext := n.ext
	if ext == nil || !ext.changeEnabled {
		return 0
	}
	return ext.changeLogSeq
}

func (n *ModelNotifier) changeVersion() uint64 {
	if n == nil {
		return 0
	}
	ext := n.ext
	if ext == nil || !ext.changeEnabled {
		return 0
	}
	return ext.changeSrc.version
}

func (n *ModelNotifier) emitKey(key string) {
	if key == "" {
		return
	}
	if n.batchDepth > 0 {
		if n.batchChangedKeys == nil {
			n.batchChangedKeys = make(map[string]bool)
		}
		if _, exists := n.batchChangedKeys[key]; !exists {
			n.batchChangedKeys[key] = false
		}
		return
	}
	n.keyChangeVer++
	if b := n.rowBuckets[key]; b != nil {
		n.bumpWriteEpoch()
		b.source.notifyChanged(causeValueSet)
	}
}

func (n *ModelNotifier) emitRowContentChanged(key string) {
	if key == "" {
		return
	}
	if n.batchDepth > 0 {
		if n.batchChangedKeys == nil {
			n.batchChangedKeys = make(map[string]bool)
		}
		n.batchChangedKeys[key] = true
		return
	}
	// Dormant Derived readers check the write epoch before pulling their
	// detached buckets, even when no live reader needs a notification.
	n.keyChangeVer++
	n.bumpWriteEpoch()
	if b := n.rowBuckets[key]; b != nil {
		b.source.notifyChanged(causeValueSet)
	}
	if ext := n.ext; ext != nil && ext.changeEnabled {
		if !ext.changePaused {
			n.recordRowChange(key)
		}
		ext.changeSrc.notifyChanged(causeValueSet)
	}
}

// Batch groups multiple model mutations into one notification flush at the end
// of the outermost Batch call.
func (n *ModelNotifier) Batch(fn func()) {
	if fn == nil {
		panic("ui: ModelNotifier.Batch function is nil")
	}
	if !n.canWrite() {
		return
	}
	n.batchDepth++
	defer func() {
		n.batchDepth--
		if n.batchDepth == 0 {
			n.flushBatch()
		}
	}()
	fn()
}

func (n *ModelNotifier) flushBatch() {
	lenDirty := n.batchLenDirty
	structDirty := n.batchStructDirty
	keys := n.batchChangedKeys
	n.batchLenDirty = false
	n.batchStructDirty = false
	n.batchChangedKeys = nil
	n.batchDeltaOverflow = false

	if !lenDirty && !structDirty && len(keys) == 0 {
		return
	}
	n.keyChangeVer++
	n.bumpWriteEpoch()
	if lenDirty {
		n.lenSrc.notifyChanged(causeValueSet)
	}
	if structDirty {
		n.structSrc.notifyChanged(causeValueSet)
	}
	hasRowChanges := false
	if ext := n.ext; ext != nil && ext.changeEnabled && len(keys) > 0 {
		contentCount := 0
		for k, isContent := range keys {
			if isContent {
				contentCount++
				hasRowChanges = true
			}
			if b := n.rowBuckets[k]; b != nil {
				b.source.notifyChanged(causeValueSet)
			}
		}
		if hasRowChanges {
			if !ext.changePaused {
				if contentCount > maxModelDeltaLog {
					n.markChangeLogOverflow()
				} else {
					for k, isContent := range keys {
						if isContent {
							n.recordRowChange(k)
						}
					}
				}
			}
			ext.changeSrc.notifyChanged(causeValueSet)
		}
	} else {
		for k := range keys {
			if b := n.rowBuckets[k]; b != nil {
				b.source.notifyChanged(causeValueSet)
			}
		}
	}
}

// NotifyChanged notifies active readers of the item identified by key that its
// contents have changed without structural reordering.
func (n *ModelNotifier) NotifyChanged(key string) {
	if key == "" {
		return
	}
	if !n.canWrite() {
		return
	}
	n.emitRowContentChanged(key)
}

// NotifyInserted notifies length and structure readers that count items were
// inserted starting at index.
func (n *ModelNotifier) NotifyInserted(index, count int) {
	if count <= 0 {
		return
	}
	if !n.canWrite() {
		return
	}
	n.appendDelta(modelDelta{kind: modelDeltaInsert, index: index, count: count})
	n.emitLen()
	n.emitStruct()
}

// NotifyRemoved notifies length, structure, and any removed-key readers that
// count items were removed starting at index.
func (n *ModelNotifier) NotifyRemoved(index, count int, removedKeys ...string) {
	if count <= 0 {
		return
	}
	if !n.canWrite() {
		return
	}
	singleKey := ""
	if count == 1 && len(removedKeys) == 1 {
		singleKey = removedKeys[0]
	}
	n.appendDelta(modelDelta{kind: modelDeltaRemove, index: index, count: count, key: singleKey})
	n.emitLen()
	n.emitStruct()
	if len(n.rowBuckets) != 0 {
		for _, k := range removedKeys {
			n.emitKey(k)
		}
	}
}

// NotifyMoved notifies structure readers that an item moved from index from to to.
func (n *ModelNotifier) NotifyMoved(from, to int) {
	if from == to {
		return
	}
	if !n.canWrite() {
		return
	}
	n.appendDelta(modelDelta{kind: modelDeltaMove, index: from, count: to})
	n.emitStruct()
}

// NotifyReset notifies length, structure, and all currently subscribed row-key
// readers after an arbitrary wholesale replacement of model items.
func (n *ModelNotifier) NotifyReset() {
	if !n.canWrite() {
		return
	}
	n.appendDelta(modelDelta{kind: modelDeltaReset})
	n.emitLen()
	n.emitStruct()
	if len(n.rowBuckets) != 0 {
		for k := range n.rowBuckets {
			n.emitKey(k)
		}
	}
}

// Model holds an observable keyed slice of items for ForEach and virtualized
// collection widgets (List, Table, GridView). Create it with NewModel.
//
// Each item is identified by a unique, non-empty string key without "/".
// Structural changes notify length/structure observers, while per-row content
// updates notify only readers observing that specific row's key.
type Model[T any] struct {
	notifier   ModelNotifier
	items      []T
	keys       []string
	rowVers    []uint64
	nextRowVer uint64
	keyFn      func(T) string
	indexByKey map[string]int
}

func (*Model[T]) observablePropPtr()   {}
func (*Model[T]) observableStateType() {}

func (m *Model[T]) modelNotifier() *ModelNotifier {
	if m == nil {
		return nil
	}
	return &m.notifier
}

func (m *Model[T]) indexByRowKey(key string, hint int) int {
	if m == nil {
		return -1
	}
	if hint >= 0 && hint < len(m.keys) && m.keys[hint] == key {
		return hint
	}
	if i, ok := m.indexByKey[key]; ok {
		return i
	}
	return -1
}

func (m *Model[T]) rowVersionAt(index int) uint64 {
	return m.rowVers[index]
}

// NewModel constructs an observable keyed Model[T] initialized with items.
// key must return a non-empty unique string containing no "/" for each item.
func NewModel[T any](key func(T) string, items ...T) *Model[T] {
	if key == nil {
		panic("ui: NewModel requires a key function")
	}
	m := &Model[T]{
		keyFn:      key,
		nextRowVer: 2,
		indexByKey: make(map[string]int, len(items)),
	}
	if len(items) > 0 {
		m.items = make([]T, len(items))
		m.keys = make([]string, len(items))
		m.rowVers = make([]uint64, len(items))
		for i, item := range items {
			k := validateModelKey(key(item))
			if _, exists := m.indexByKey[k]; exists {
				panic(fmt.Sprintf("ui: duplicate Model key %q", k))
			}
			m.items[i] = item
			m.keys[i] = k
			m.rowVers[i] = 1
			m.indexByKey[k] = i
		}
	}
	return m
}

func validateModelKey(k string) string {
	if k == "" {
		panic("ui: Model key must not be empty")
	}
	if strings.Contains(k, "/") {
		panic(fmt.Sprintf("ui: Model key %q must not contain '/'", k))
	}
	return k
}

func (m *Model[T]) ensureInit() {
	if m == nil || m.keyFn == nil {
		panic("ui: Model requires NewModel")
	}
}

func (m *Model[T]) checkBounds(index int) {
	if index < 0 || index >= len(m.items) {
		panic(fmt.Sprintf("ui: Model index %d out of bounds (len=%d)", index, len(m.items)))
	}
}

// Len returns the number of items without tracking reads (implements ListModel[T]).
func (m *Model[T]) Len() int {
	if m == nil {
		return 0
	}
	return len(m.items)
}

// Key returns the key of item index without tracking reads (implements ListModel[T]).
func (m *Model[T]) Key(index int) string {
	m.ensureInit()
	m.checkBounds(index)
	return m.keys[index]
}

// Item returns the item at index without tracking reads (implements ListModel[T]).
func (m *Model[T]) Item(index int) T {
	m.ensureInit()
	m.checkBounds(index)
	return m.items[index]
}

// IndexOf returns the current index of key, or -1 if key is not present.
// IndexOf does not subscribe to observable reads.
func (m *Model[T]) IndexOf(key string) int {
	if m == nil || m.indexByKey == nil {
		return -1
	}
	if i, ok := m.indexByKey[key]; ok {
		return i
	}
	return -1
}

// Count returns the current number of items and subscribes only to length
// changes (insertions, deletions, clears, or resets that change Len).
func (m *Model[T]) Count(at ReadContext) int {
	m.ensureInit()
	saved := len(m.items)
	m.notifier.trackSource(at, &m.notifier.lenSrc, func(r *valueReader) {
		r.snapshot(func() bool { return len(m.items) == saved })
	})
	return saved
}

// At returns the item at index and subscribes to structural changes and updates
// for the item's key at index.
func (m *Model[T]) At(at ReadContext, index int) T {
	m.ensureInit()
	m.checkBounds(index)
	key := m.keys[index]
	saved := m.items[index]
	pure := pureValueType(reflect.TypeFor[T]())
	m.notifier.trackSource(at, &m.notifier.structSrc, nil)
	m.notifier.trackRowKey(at, key, func(r *valueReader) {
		r.snapshot(func() bool {
			if index >= len(m.items) || m.keys[index] != key {
				return false
			}
			if pure {
				return sameValueSnapshot(reflect.ValueOf(&saved).Elem(), reflect.ValueOf(&m.items[index]).Elem())
			}
			return true
		})
	})
	return saved
}

// ByKey returns the item with key and whether it is present, subscribing only
// to changes affecting key (unrelated insertions or reorderings do not wake it).
func (m *Model[T]) ByKey(at ReadContext, key string) (T, bool) {
	m.ensureInit()
	var zero T
	if key == "" || strings.Contains(key, "/") {
		return zero, false
	}
	i, ok := m.indexByKey[key]
	var saved T
	if ok {
		saved = m.items[i]
	}
	pure := pureValueType(reflect.TypeFor[T]())
	m.notifier.trackRowKey(at, key, func(r *valueReader) {
		r.snapshot(func() bool {
			curIdx, curOK := m.indexByKey[key]
			if curOK != ok {
				return false
			}
			if !curOK {
				return true
			}
			if pure {
				return sameValueSnapshot(reflect.ValueOf(&saved).Elem(), reflect.ValueOf(&m.items[curIdx]).Elem())
			}
			return true
		})
	})
	if !ok {
		return zero, false
	}
	return saved, true
}

// Set replaces the item at index. Equal pure-value items with unchanged keys
// do not notify readers. If the item's key changed, Set records a key change
// atomically as a structural change for the position.
func (m *Model[T]) Set(index int, item T) {
	m.ensureInit()
	m.checkBounds(index)
	if !m.notifier.canWrite() {
		return
	}
	m.notifier.mutating = true
	defer m.notifier.leaveMutation()
	newKey := validateModelKey(m.keyFn(item))
	oldKey := m.keys[index]
	if newKey == oldKey {
		if pureValueType(reflect.TypeFor[T]()) && any(m.items[index]) == any(item) {
			return
		}
		m.items[index] = item
		m.rowVers[index] = m.nextRowVer
		m.nextRowVer++
		m.notifier.mutating = false
		m.notifier.emitRowContentChanged(oldKey)
		return
	}
	if _, exists := m.indexByKey[newKey]; exists {
		panic(fmt.Sprintf("ui: duplicate Model key %q", newKey))
	}
	delete(m.indexByKey, oldKey)
	m.items[index] = item
	m.keys[index] = newKey
	m.indexByKey[newKey] = index
	m.rowVers[index] = m.nextRowVer
	m.nextRowVer++
	m.notifier.mutating = false
	m.notifier.appendDelta(modelDelta{kind: modelDeltaRemove, index: index, count: 1, key: oldKey})
	m.notifier.appendDelta(modelDelta{kind: modelDeltaInsert, index: index, count: 1, key: newKey})
	m.notifier.emitStruct()
	m.notifier.emitKey(oldKey)
	m.notifier.emitKey(newKey)
}

// SetByKey replaces the item currently stored under key, returning false if key
// is not present.
func (m *Model[T]) SetByKey(key string, item T) bool {
	m.ensureInit()
	if !m.notifier.canWrite() {
		return false
	}
	i, ok := m.indexByKey[key]
	if !ok {
		return false
	}
	m.Set(i, item)
	return true
}

// Update applies fn to the item at index. As with Set, equal pure-value
// items with unchanged keys do not notify readers. If fn changes the item's
// key, the model checks key uniqueness before committing.
func (m *Model[T]) Update(index int, fn func(*T)) {
	m.ensureInit()
	m.checkBounds(index)
	if fn == nil {
		panic("ui: Model.Update function is nil")
	}
	if !m.notifier.canWrite() {
		return
	}
	m.notifier.mutating = true
	defer m.notifier.leaveMutation()
	next := m.items[index]
	fn(&next)
	newKey := validateModelKey(m.keyFn(next))
	oldKey := m.keys[index]
	if newKey == oldKey {
		if pureValueType(reflect.TypeFor[T]()) && any(m.items[index]) == any(next) {
			return
		}
		m.items[index] = next
		m.rowVers[index] = m.nextRowVer
		m.nextRowVer++
		m.notifier.mutating = false
		m.notifier.emitRowContentChanged(oldKey)
		return
	}
	if _, exists := m.indexByKey[newKey]; exists {
		panic(fmt.Sprintf("ui: duplicate Model key %q", newKey))
	}
	delete(m.indexByKey, oldKey)
	m.items[index] = next
	m.keys[index] = newKey
	m.indexByKey[newKey] = index
	m.rowVers[index] = m.nextRowVer
	m.nextRowVer++
	m.notifier.mutating = false
	m.notifier.appendDelta(modelDelta{kind: modelDeltaRemove, index: index, count: 1, key: oldKey})
	m.notifier.appendDelta(modelDelta{kind: modelDeltaInsert, index: index, count: 1, key: newKey})
	m.notifier.emitStruct()
	m.notifier.emitKey(oldKey)
	m.notifier.emitKey(newKey)
}

// UpdateByKey applies fn to the item stored under key, returning false if key
// is not present.
func (m *Model[T]) UpdateByKey(key string, fn func(*T)) bool {
	m.ensureInit()
	if fn == nil {
		panic("ui: Model.UpdateByKey function is nil")
	}
	if !m.notifier.canWrite() {
		return false
	}
	i, ok := m.indexByKey[key]
	if !ok {
		return false
	}
	m.Update(i, fn)
	return true
}

// Insert inserts items before index (index == Len() appends).
func (m *Model[T]) Insert(index int, items ...T) {
	m.ensureInit()
	if index < 0 || index > len(m.items) {
		panic(fmt.Sprintf("ui: Model.Insert index %d out of bounds (len=%d)", index, len(m.items)))
	}
	if !m.notifier.canWrite() || len(items) == 0 {
		return
	}
	m.notifier.mutating = true
	defer m.notifier.leaveMutation()
	newKeys := make([]string, len(items))
	seen := make(map[string]struct{}, len(items))
	for i, item := range items {
		k := validateModelKey(m.keyFn(item))
		if _, dup := seen[k]; dup {
			panic(fmt.Sprintf("ui: duplicate Model key %q", k))
		}
		if _, exists := m.indexByKey[k]; exists {
			panic(fmt.Sprintf("ui: duplicate Model key %q", k))
		}
		seen[k] = struct{}{}
		newKeys[i] = k
	}
	newVers := make([]uint64, len(items))
	for i := range items {
		newVers[i] = m.nextRowVer
		m.nextRowVer++
	}
	m.items = slices.Insert(m.items, index, items...)
	m.keys = slices.Insert(m.keys, index, newKeys...)
	m.rowVers = slices.Insert(m.rowVers, index, newVers...)
	if m.indexByKey == nil {
		m.indexByKey = make(map[string]int, len(m.items))
	}
	for i := index; i < len(m.keys); i++ {
		m.indexByKey[m.keys[i]] = i
	}
	m.notifier.mutating = false
	singleKey := ""
	if len(newKeys) == 1 {
		singleKey = newKeys[0]
	}
	m.notifier.appendDelta(modelDelta{kind: modelDeltaInsert, index: index, count: len(items), key: singleKey})
	m.notifier.emitLen()
	m.notifier.emitStruct()
	if len(m.notifier.rowBuckets) != 0 {
		for _, k := range newKeys {
			if m.notifier.rowBuckets[k] != nil {
				m.notifier.emitKey(k)
			}
		}
	}
}

// Append adds items to the end of the model.
func (m *Model[T]) Append(items ...T) {
	m.ensureInit()
	m.Insert(len(m.items), items...)
}

// Prepend inserts items at the start of the model.
func (m *Model[T]) Prepend(items ...T) {
	m.ensureInit()
	m.Insert(0, items...)
}

// Remove deletes count items starting at index.
func (m *Model[T]) Remove(index, count int) {
	m.ensureInit()
	if count < 0 || index < 0 || count > len(m.items)-index {
		panic(fmt.Sprintf("ui: Model.Remove range out of bounds (index=%d, count=%d, len=%d)", index, count, len(m.items)))
	}
	if !m.notifier.canWrite() || count == 0 {
		return
	}
	var removedKeys []string
	if len(m.notifier.rowBuckets) != 0 {
		removedKeys = make([]string, 0, count)
	}
	singleKey := ""
	if count == 1 {
		singleKey = m.keys[index]
	}
	for i := index; i < index+count; i++ {
		k := m.keys[i]
		delete(m.indexByKey, k)
		if removedKeys != nil && m.notifier.rowBuckets[k] != nil {
			removedKeys = append(removedKeys, k)
		}
	}
	m.items = slices.Delete(m.items, index, index+count)
	m.keys = slices.Delete(m.keys, index, index+count)
	m.rowVers = slices.Delete(m.rowVers, index, index+count)
	for i := index; i < len(m.keys); i++ {
		m.indexByKey[m.keys[i]] = i
	}
	m.notifier.appendDelta(modelDelta{kind: modelDeltaRemove, index: index, count: count, key: singleKey})
	m.notifier.emitLen()
	m.notifier.emitStruct()
	for _, k := range removedKeys {
		m.notifier.emitKey(k)
	}
}

// RemoveByKey deletes the item with key, returning false if key is not present.
func (m *Model[T]) RemoveByKey(key string) bool {
	m.ensureInit()
	if !m.notifier.canWrite() {
		return false
	}
	i, ok := m.indexByKey[key]
	if !ok {
		return false
	}
	m.Remove(i, 1)
	return true
}

// Move moves the item at index from so it occupies index to, preserving its
// row key, content version, and view state.
func (m *Model[T]) Move(from, to int) {
	m.ensureInit()
	m.checkBounds(from)
	m.checkBounds(to)
	if !m.notifier.canWrite() || from == to {
		return
	}
	item := m.items[from]
	key := m.keys[from]
	ver := m.rowVers[from]
	if from < to {
		copy(m.items[from:to], m.items[from+1:to+1])
		copy(m.keys[from:to], m.keys[from+1:to+1])
		copy(m.rowVers[from:to], m.rowVers[from+1:to+1])
		m.items[to], m.keys[to], m.rowVers[to] = item, key, ver
		for i := from; i <= to; i++ {
			m.indexByKey[m.keys[i]] = i
		}
	} else {
		copy(m.items[to+1:from+1], m.items[to:from])
		copy(m.keys[to+1:from+1], m.keys[to:from])
		copy(m.rowVers[to+1:from+1], m.rowVers[to:from])
		m.items[to], m.keys[to], m.rowVers[to] = item, key, ver
		for i := to; i <= from; i++ {
			m.indexByKey[m.keys[i]] = i
		}
	}
	m.notifier.appendDelta(modelDelta{kind: modelDeltaMove, index: from, count: to})
	m.notifier.emitStruct()
}

// Swap exchanges the items at indices i and j without changing their keys or
// content versions.
func (m *Model[T]) Swap(i, j int) {
	m.ensureInit()
	m.checkBounds(i)
	m.checkBounds(j)
	if !m.notifier.canWrite() || i == j {
		return
	}
	m.items[i], m.items[j] = m.items[j], m.items[i]
	m.keys[i], m.keys[j] = m.keys[j], m.keys[i]
	m.rowVers[i], m.rowVers[j] = m.rowVers[j], m.rowVers[i]
	m.indexByKey[m.keys[i]] = i
	m.indexByKey[m.keys[j]] = j
	m.notifier.appendDelta(modelDelta{kind: modelDeltaSwap, index: i, count: j})
	m.notifier.emitStruct()
}

// SortFunc stably sorts the model items according to cmp, keeping each item's
// row version intact so unchanged rows reuse without rebuilding.
func (m *Model[T]) SortFunc(cmp func(a, b T) int) {
	m.ensureInit()
	if cmp == nil {
		panic("ui: Model.SortFunc comparator is nil")
	}
	if !m.notifier.canWrite() || len(m.items) <= 1 {
		return
	}
	m.notifier.mutating = true
	defer m.notifier.leaveMutation()
	if slices.IsSortedFunc(m.items, cmp) {
		return
	}
	n := len(m.items)
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return cmp(m.items[a], m.items[b])
	})
	changed := false
	for i, idx := range order {
		if idx != i {
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	items := make([]T, n)
	keys := make([]string, n)
	vers := make([]uint64, n)
	for i, src := range order {
		items[i] = m.items[src]
		keys[i] = m.keys[src]
		vers[i] = m.rowVers[src]
		m.indexByKey[keys[i]] = i
	}
	m.items = items
	m.keys = keys
	m.rowVers = vers
	m.notifier.mutating = false
	m.notifier.appendDelta(modelDelta{kind: modelDeltaReorder})
	m.notifier.emitStruct()
}

// Reset replaces the model's items with items, preserving row versions for
// pure-value items whose key and value stayed equal so views keep their rows
// and state.
func (m *Model[T]) Reset(items []T) {
	m.ensureInit()
	if !m.notifier.canWrite() {
		return
	}
	m.notifier.mutating = true
	defer m.notifier.leaveMutation()
	n := len(items)
	newKeys := make([]string, n)
	newIndex := make(map[string]int, n)
	for i, item := range items {
		k := validateModelKey(m.keyFn(item))
		if _, dup := newIndex[k]; dup {
			panic(fmt.Sprintf("ui: duplicate Model key %q", k))
		}
		newKeys[i] = k
		newIndex[k] = i
	}

	pure := pureValueType(reflect.TypeFor[T]())
	sameOrder := n == len(m.items)
	var changedKey string
	newItems := make([]T, n)
	newVers := make([]uint64, n)
	var changedOrAdded []string
	var changedContent []string
	var removed []string

	for i, item := range items {
		newItems[i] = item
		k := newKeys[i]
		if sameOrder && m.keys[i] != k {
			sameOrder = false
		}
		if oldIdx, ok := m.indexByKey[k]; ok && pure && any(m.items[oldIdx]) == any(item) {
			newVers[i] = m.rowVers[oldIdx]
			continue
		}
		changedKey = k
		newVers[i] = m.nextRowVer
		m.nextRowVer++
		if m.notifier.rowBuckets[k] != nil {
			changedOrAdded = append(changedOrAdded, k)
		} else if m.notifier.hasRowChanges() {
			changedContent = append(changedContent, k)
		}
	}

	if sameOrder && changedKey == "" {
		return
	}

	if len(m.notifier.rowBuckets) != 0 {
		for _, oldK := range m.keys {
			if _, ok := newIndex[oldK]; !ok && m.notifier.rowBuckets[oldK] != nil {
				removed = append(removed, oldK)
			}
		}
	}

	lenChanged := n != len(m.items)
	m.items = newItems
	m.keys = newKeys
	m.rowVers = newVers
	m.indexByKey = newIndex
	m.notifier.mutating = false

	if !sameOrder {
		m.notifier.appendDelta(modelDelta{kind: modelDeltaReset})
		if lenChanged {
			m.notifier.emitLen()
		}
		m.notifier.emitStruct()
	}
	if sameOrder && len(changedOrAdded) == 0 && len(changedContent) == 0 {
		// No changes need delivery. One changed key suffices to advance the
		// dormant-reader epochs, including when Reset is part of a batch.
		m.notifier.emitRowContentChanged(changedKey)
	} else if sameOrder && m.notifier.hasRowChanges() {
		for _, k := range changedOrAdded {
			m.notifier.emitRowContentChanged(k)
		}
		for _, k := range changedContent {
			m.notifier.emitRowContentChanged(k)
		}
	} else {
		for _, k := range changedOrAdded {
			m.notifier.emitKey(k)
		}
	}
	for _, k := range removed {
		m.notifier.emitKey(k)
	}
}

// Clear removes all items from the model.
func (m *Model[T]) Clear() {
	m.ensureInit()
	if !m.notifier.canWrite() || len(m.items) == 0 {
		return
	}
	m.Remove(0, len(m.items))
}

// Batch groups multiple mutations on m into a single notification flush.
func (m *Model[T]) Batch(fn func()) {
	m.ensureInit()
	m.notifier.Batch(fn)
}
