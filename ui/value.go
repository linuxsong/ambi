package ui

import (
	"bytes"
	"reflect"
	"sync"
	"sync/atomic"
	"unsafe"
	"weak"
)

// ReadContext identifies the reactive read context for reading pure observable
// state without frame time (Value.Get, Derived.Get, KeySelector.IsSelected,
// Model.Count, Model.At, and Model.ByKey). *Cx, *Painter, and the context
// passed to Derive and DeriveFunc all implement ReadContext.
type ReadContext interface {
	readContextMarker()
}

// Source supplies an observable value for bindings such as BackgroundFrom,
// BorderColorFrom, TextColorFrom, OpacityFrom, ScaleEffectFrom,
// RotationEffectFrom, and TextFrom. *Value[T], *Derived[T], *Animated[T], and
// ReadSource[T] values all implement Source[T].
type Source[T any] interface {
	readSource(FrameClock) T
}

// ReadSource is a read-only observable source without frame-time side effects.
// *Value[T], *Derived[T], and framework read-only state sources (such as
// Window.WindowStateSource and Window.WindowActiveSource) implement
// ReadSource[T]; *Animated[T] does not. ReadSource[T] embeds Source[T] so the
// same source can be read inside Derive and passed directly to paint and text
// bindings.
type ReadSource[T any] interface {
	Source[T]
	Get(ReadContext) T
}

// readOnlyValue adapts a framework-owned Value[T] to the public ReadSource[T]
// interface without exposing writes.
type readOnlyValue[T any] struct {
	v *Value[T]
}

func (s readOnlyValue[T]) Get(at ReadContext) T {
	if s.v == nil {
		var zero T
		return zero
	}
	return s.v.Get(at)
}

func (s readOnlyValue[T]) readSource(at FrameClock) T { return s.Get(at) }

// Value holds observable UI state. Its zero value holds the zero value of T.
// Keep a Value at a stable address and do not copy it after first use.
// The first tracked read binds it to that application. Share it among windows
// of that application and use App.Post to make changes from a worker.
type Value[T any] struct {
	source valueSource
	value  T
}

func (*Value[T]) observablePropPtr()   {}
func (*Value[T]) observableStateType() {}

// Get returns the current value. A read in Render, Build, a list row, a
// Canvas paint callback, or a Derived computation updates that subscriber when
// the value changes. Event handlers read without subscribing.
func (v *Value[T]) Get(at ReadContext) T {
	if clock, ok := at.(*derivedClock); ok {
		clock.checkActive()
		v.source.checkOwner(clock.domain)
		if !clock.readOnly {
			if clock.tracking {
				v.source.bind(clock.domain)
			}
			clock.read(&v.source, nil)
		}
		return v.value
	}
	w, key := valueReadAt(at)
	if r := v.source.track(w, key); r != nil && w.verifyIncremental && pureValueType(reflect.TypeFor[T]()) {
		saved := v.value
		r.snapshot(func() bool {
			return sameValueSnapshot(reflect.ValueOf(&saved).Elem(), reflect.ValueOf(&v.value).Elem())
		})
	}
	return v.value
}

func (v *Value[T]) readSource(at FrameClock) T { return v.Get(at) }

var (
	_ ReadContext     = (*Cx)(nil)
	_ ReadContext     = (*Painter)(nil)
	_ ReadContext     = (*derivedClock)(nil)
	_ ReadContext     = (*paintClock)(nil)
	_ FrameClock      = (*Cx)(nil)
	_ FrameClock      = (*Painter)(nil)
	_ FrameClock      = (*paintClock)(nil)
	_ ReadSource[int] = (*Value[int])(nil)
	_ Source[int]     = (*Value[int])(nil)
	_ ReadSource[int] = (*Derived[int])(nil)
	_ Source[int]     = (*Derived[int])(nil)
	_ ReadSource[int] = readOnlyValue[int]{}
	_ Source[int]     = readOnlyValue[int]{}
)

// Set stores x and schedules the readers on the application's UI thread.
// Equal booleans, numbers, strings and arrays or structs made solely of
// those types do not notify readers. Other types always notify, including
// when the same pointer is written after changing what it points to.
// Writing a bound Value while the application builds or paints is a frame error.
func (v *Value[T]) Set(x T) {
	v.setWithCause(x, causeValueSet)
}

func (v *Value[T]) setWithCause(x T, cause renderCause) {
	if !v.source.canWrite() {
		return
	}
	if pureValueType(reflect.TypeFor[T]()) && any(v.value) == any(x) {
		return
	}
	v.value = x
	v.source.changedWithCause(cause)
}

// Update calls fn on the stored value and always notifies its readers. As
// with Set, call it on the UI thread outside a build or paint callback.
func (v *Value[T]) Update(fn func(*T)) {
	if v.source.canWrite() {
		fn(&v.value)
		v.source.changed()
	}
}

var pureValueTypes sync.Map // reflect.Type -> bool

func pureValueType(t reflect.Type) bool {
	if pure, ok := pureValueTypes.Load(t); ok {
		return pure.(bool)
	}
	pure := false
	switch t.Kind() {
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr,
		reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128, reflect.String:
		pure = true
	case reflect.Array:
		pure = pureValueType(t.Elem())
	case reflect.Struct:
		pure = true
		for i := range t.NumField() {
			if !pureValueType(t.Field(i).Type) {
				pure = false
				break
			}
		}
	}
	pureValueTypes.Store(t, pure)
	return pure
}

// A valueDomain is an application's observable identity. It has no permanent
// reference to the App or its windows, so a long-lived Value can keep its
// binding after the last window closes. Callback pointers and pending work
// are cleared after use or when their readers go away.
type valueDomain struct {
	app          weak.Pointer[App]
	phase        valueAppPhase
	writes       uint64
	computing    *derivedClock
	pass         derivedPass
	pending      []*derivedNode
	pendingCount int
	pendingSeq   uint64 // monotonic count of Derived enqueues/dirty marks (ADR-092)
	wave         uint64
	stabilizing  bool
	// contextless marks a scratch domain that evaluates an unbound derived
	// model for a contextless ListModel read (Len, Key, Item, IndexOf). It
	// never binds sources and skips owner checks: ADR-089 allows such reads
	// only on the owning application's UI goroutine, where the race detector
	// reports misuse.
	contextless bool
	derivedDomainMetrics
	notifyWindow    *windowRuntime
	stagedSelectors []stagedSelectorRead
}

type stagedSelectorRead struct {
	reader *valueReader
	edge   interface{ releaseSelectorStaged(*valueReader) }
}

func (d *valueDomain) releaseStagedSelectors(start int) {
	if start >= len(d.stagedSelectors) {
		return
	}
	for i := start; i < len(d.stagedSelectors); i++ {
		staged := d.stagedSelectors[i]
		staged.edge.releaseSelectorStaged(staged.reader)
	}
	clear(d.stagedSelectors[start:])
	d.stagedSelectors = d.stagedSelectors[:start]
}

type valueAppPhase uint8

const (
	valueAppIdle valueAppPhase = iota
	valueAppFrame
	valueAppCheck
)

func (a *App) valueDomain() *valueDomain {
	if a == nil {
		return nil
	}
	if a.values == nil {
		a.values = &valueDomain{app: weak.Make(a)}
	} else if a.values.app.Value() == nil {
		a.values.app = weak.Make(a)
	}
	return a.values
}

func (d *valueDomain) enter(p valueAppPhase) valueAppPhase {
	old := d.phase
	d.phase = p
	return old
}

func (d *valueDomain) maybeWakeDisplayRefresh() {
	if d == nil || d.phase != valueAppIdle || d.computing != nil {
		return
	}
	if a := d.app.Value(); a != nil {
		a.maybeSchedulePendingDisplayRefresh()
	}
}

func (d *valueDomain) restore(p valueAppPhase) {
	d.phase = p
	d.maybeWakeDisplayRefresh()
}

// valueSource's atomic binding contains a noCopy guard understood by vet.
// It also makes simultaneous first reads in different headless apps claim
// exactly one owner, before either app can touch its subscriptions.
type valueSource struct {
	app     atomic.Pointer[valueDomain]
	version uint64
	first   *valueReader
	others  []valueSubscriber
}

func (s *valueSource) canWrite() bool {
	a := s.app.Load()
	if computingDerived(a) {
		panic("Value write during Derived computation")
	}
	if a != nil {
		switch a.phase {
		case valueAppCheck:
			return false
		case valueAppFrame:
			panic("Value write during build or paint")
		}
	} else if valueChecks.Load() != 0 && inValueCheck() {
		return false
	}
	return true
}

func (s *valueSource) changed() {
	s.changedWithCause(causeValueSet)
}

func (s *valueSource) changedWithCause(cause renderCause) {
	if a := s.app.Load(); a != nil {
		a.writes++
	}
	s.notifyChanged(cause)
}

func (s *valueSource) notifyChanged(cause renderCause) {
	s.version++
	id := ""
	if frameMetricsEnabled && cause != causeWindowState && cause != causeWindowActive && cause != causeSystemPreferences && cause != causeWindowDisplay {
		id = valueCauseID(s)
	}
	if s.first != nil {
		s.first.invalidateFrom(s, id, cause)
	}
	for _, edge := range s.others {
		edge.reader.invalidateFrom(s, id, cause)
	}
}

// The index addresses the source's edge in the reader's committed read set.
// It stays valid until that entire set is unlinked at commit, even if the
// callback has already collected a differently ordered next set.
type valueSubscriber struct {
	reader *valueReader
	index  int
}

func (s *valueSource) subscribe(r *valueReader, index int) {
	if s.first == nil {
		r.reads[index].slot = -1
		s.first = r
		return
	}
	r.reads[index].slot = len(s.others)
	s.others = append(s.others, valueSubscriber{r, index})
}

func (s *valueSource) unsubscribe(r *valueReader, index int) {
	slot := r.reads[index].slot
	if s.first == r && slot == -1 {
		s.first = nil
		return
	}
	if slot < 0 || slot >= len(s.others) {
		return
	}
	last := len(s.others) - 1
	moved := s.others[last]
	s.others[slot] = moved
	moved.reader.reads[moved.index].slot = slot
	s.others[last] = valueSubscriber{}
	s.others = s.others[:last]
}

type valueReadPhase uint8

const (
	valueUntracked valueReadPhase = iota
	valueRender
	valueBuild
	valueRows
	valuePaint
	valueDerived
)

type valueReaderKey struct {
	view   View
	target any // component identity for Build and row reads, node slot for Canvas reads
	phase  valueReadPhase
}

type valueRead struct {
	source  *valueSource
	dep     *any // nil for plain Values; points to *derivedNode or selectorKeyEdge
	version uint64
	slot    int // index in source.others unless this is the inline first reader
}

// selectorKeyEdge links a KeySelector key bucket into the shared read set
// without widening valueRead or allocating a per-key derivedNode.
type selectorKeyEdge interface {
	subscribeSelector(*valueReader, int)
	unsubscribeSelector(*valueReader, int)
	releaseSelectorStaged(*valueReader)
	pullSelectorInput(*valueDomain)
	bindSelector(*valueDomain)
	selectorParent() *derivedNode
	verifySelectorInputs()
}

// modelKeyEdge links a lazy Model row-key bucket or derived model source into
// the shared read set without widening valueRead or pre-allocating per-item sources.
type modelKeyEdge interface {
	subscribeModelKey(*valueReader, int)
	unsubscribeModelKey(*valueReader, int)
	releaseSelectorStaged(*valueReader)
	pullModelKey(*valueDomain)
	bindModelKey(*valueDomain)
	modelParent() *derivedNode
	verifyModelInputs()
}

type canonicalReadEdge interface {
	canonicalReadFor(domain *valueDomain) (*valueSource, *any)
}

type canonicalSourceEdge interface {
	canonicalReadSourceFor(domain *valueDomain) *valueSource
}

type condCanonicalKey struct {
	owner any
	key   any
}

type canonicalKeyEdge interface {
	canonicalKey() condCanonicalKey
	matchesCanonicalKey(owner any, key any) bool
}

func canonicalizeReadFor(domain *valueDomain, source *valueSource, dep *any) (*valueSource, *any) {
	if dep != nil {
		if edge, ok := (*dep).(canonicalReadEdge); ok {
			if cs, cdep := edge.canonicalReadFor(domain); cs != nil {
				return cs, cdep
			}
		}
		if edge, ok := (*dep).(canonicalSourceEdge); ok {
			if cs := edge.canonicalReadSourceFor(domain); cs != nil {
				return cs, dep
			}
		}
	}
	return source, dep
}

func canonicalReadSourceFor(domain *valueDomain, source *valueSource, dep *any) *valueSource {
	cs, _ := canonicalizeReadFor(domain, source, dep)
	return cs
}

func (read valueRead) derivedNode() *derivedNode {
	if read.dep == nil {
		return nil
	}
	n, _ := (*read.dep).(*derivedNode)
	return n
}

func (read valueRead) selectorEdge() selectorKeyEdge {
	if read.dep == nil {
		return nil
	}
	edge, _ := (*read.dep).(selectorKeyEdge)
	return edge
}

func (read valueRead) modelEdge() modelKeyEdge {
	if read.dep == nil {
		return nil
	}
	edge, _ := (*read.dep).(modelKeyEdge)
	return edge
}

type valueReader struct {
	w *windowRuntime
	valueReaderKey
	reads    []valueRead
	next     []valueRead
	index    *valueReadIndex
	pending  bool
	observed bool            // a successful Build used a Value at least once
	check    *valueSnapshots // pure-value copies, only in incremental verification
}

// Index only large staged read sets. Small sets scan the existing buffer,
// including when a previously large reader has shrunk.
const linearReadLimit = 16

type valueReadIndex struct {
	sources   map[*valueSource]int
	selectors map[condCanonicalKey]selectorKeyEdge
}

func (r *valueReader) clearIndex() {
	if r.index != nil {
		clear(r.index.sources)
		clear(r.index.selectors)
	}
}

func (r *valueReader) addRead(read valueRead) int {
	n := len(r.next)
	if n <= linearReadLimit {
		for i, old := range r.next {
			if old.source == read.source {
				return i
			}
		}
		if n == linearReadLimit {
			if r.index == nil {
				r.index = &valueReadIndex{sources: make(map[*valueSource]int, n+1)}
			}
			for i, old := range r.next {
				r.index.sources[old.source] = i
			}
		}
	} else if i, ok := r.index.sources[read.source]; ok {
		return i
	}
	if n >= linearReadLimit {
		r.index.sources[read.source] = n
	}
	r.next = append(r.next, read)
	return n
}

type valueSnapshots struct {
	current, next []func() bool
}

// The check compares the actual inputs even when both the version bump and
// invalidation were missed. Float and complex scalars have no padding: read
// their representation directly so signed zeros and all NaN payloads,
// including signaling float32 NaNs, survive reflection without conversion.
func sameValueSnapshot(a, b reflect.Value) bool {
	switch a.Kind() {
	case reflect.Array:
		for i := range a.Len() {
			if !sameValueSnapshot(a.Index(i), b.Index(i)) {
				return false
			}
		}
	case reflect.Struct:
		for i := range a.NumField() {
			if !sameValueSnapshot(a.Field(i), b.Field(i)) {
				return false
			}
		}
	case reflect.Float32, reflect.Float64, reflect.Complex64, reflect.Complex128:
		n := a.Type().Size()
		return bytes.Equal(unsafe.Slice((*byte)(a.Addr().UnsafePointer()), n),
			unsafe.Slice((*byte)(b.Addr().UnsafePointer()), n))
	default:
		return a.Equal(b)
	}
	return true
}

// Sparse until a callback uses a Value. Only callbacks that actually ran
// during a transaction participate in commit and rollback.
type windowValues struct {
	readers  map[valueReaderKey]*valueReader
	rows     map[valueReaderKey]*valueReader // enclosing builds visited in a full pass
	canvases map[valueReaderKey]*valueReader // node slots painted in a scene
	pending  []*valueReader
	repaint  bool
}

func (v *windowValues) table(phase valueReadPhase) *map[valueReaderKey]*valueReader {
	switch phase {
	case valueRows:
		return &v.rows
	case valuePaint:
		return &v.canvases
	default:
		return &v.readers
	}
}

func valueReadAt(at ReadContext) (*windowRuntime, valueReaderKey) {
	switch cx := at.(type) {
	case *Cx:
		if cx != nil && cx.w != nil {
			checkDerivedOuterContext(cx.w.app.values)
			return cx.w, valueReaderKey{cx.view, cx.valueComponent, cx.valuePhase}
		}
	case *Painter:
		if cx != nil && cx.live() {
			checkDerivedOuterContext(cx.b.w.app.values)
			return cx.b.w, valueReaderKey{target: cx.n.slot, phase: valuePaint}
		}
	case *paintClock:
		if cx != nil && cx.b != nil {
			checkDerivedOuterContext(cx.b.w.app.values)
			if cx.track && cx.slot != nil {
				return cx.b.w, valueReaderKey{target: cx.slot, phase: valuePaint}
			}
			return cx.b.w, valueReaderKey{phase: valueUntracked}
		}
	}
	panic("Value.Get requires a live frame context")
}

func computingDerived(domain *valueDomain) bool {
	return domain != nil && domain.computing != nil || derivedComputations.Load() != 0 && inDerivedComputation()
}

func checkDerivedOuterContext(domain *valueDomain) {
	if computingDerived(domain) {
		panic("source read with an outer context during Derived computation")
	}
}

func (s *valueSource) checkOwner(domain *valueDomain) {
	if owner := s.app.Load(); owner != nil && owner != domain && (domain == nil || !domain.contextless) {
		panic("observable source read by another application")
	}
}

func (s *valueSource) bind(domain *valueDomain) {
	if domain != nil && domain.contextless {
		return
	}
	if s.app.Load() != domain && !s.app.CompareAndSwap(nil, domain) {
		s.checkOwner(domain)
	}
}

func (s *valueSource) hasReaders() bool { return s.first != nil || len(s.others) != 0 }

func (s *valueSource) hasLiveReaders() bool {
	if s.first != nil && s.first.w != nil && !s.first.w.closed {
		return true
	}
	for _, edge := range s.others {
		if edge.reader != nil && edge.reader.w != nil && !edge.reader.w.closed {
			return true
		}
	}
	return false
}

func (s *valueSource) hasReadersIn(w *windowRuntime) bool {
	if w == nil || w.closed {
		return false
	}
	if s.first != nil && s.first.w == w {
		return true
	}
	for _, edge := range s.others {
		if edge.reader != nil && edge.reader.w == w {
			return true
		}
	}
	return false
}

func (s *valueSource) firstActiveWindow() *windowRuntime {
	if s.first != nil && !s.first.w.delayWakePaused() {
		return s.first.w
	}
	for _, edge := range s.others {
		if edge.reader != nil && !edge.reader.w.delayWakePaused() {
			return edge.reader.w
		}
	}
	return nil
}

func (s *valueSource) track(w *windowRuntime, key valueReaderKey) *valueReader {
	return s.trackDep(w, key, nil)
}

func (s *valueSource) trackDep(w *windowRuntime, key valueReaderKey, dep *any) *valueReader {
	owner := s.app.Load()
	if owner != nil && owner != w.app.values {
		panic("observable source read by another application")
	}
	if key.phase == valueUntracked || w.rechecking || w.verifying() {
		return nil
	}
	if owner == nil {
		s.bind(w.app.valueDomain())
	}
	table := w.values.table(key.phase)
	r := (*table)[key]
	if r == nil {
		if *table == nil {
			*table = make(map[valueReaderKey]*valueReader)
		}
		r = &valueReader{w: w, valueReaderKey: key}
		(*table)[key] = r
	}
	w.touchValueReader(r)
	before := len(r.next)
	if r.addRead(valueRead{source: s, dep: dep, version: s.version}) != before {
		return nil
	}
	return r
}

func (w *windowRuntime) touchValueReader(r *valueReader) {
	if !r.pending {
		w.values.pending = append(w.values.pending, r)
		r.pending = true
	}
}

func (w *windowRuntime) beginValueReads(key valueReaderKey) {
	if w.values.readers == nil {
		return
	}
	if r := w.values.readers[key]; r != nil {
		w.resetValueReads(r)
	}
}

// All list and non-pointer component callbacks participate in a full build.
// Painting visits each visible Canvas on either kind of frame. Staging empty
// read sets for last time's participants drops the hidden or removed ones at
// commit, while a failed build retains all their previous subscriptions.
func (w *windowRuntime) beginValueGroup(group map[valueReaderKey]*valueReader) {
	if group == nil {
		return
	}
	for _, r := range group {
		w.resetValueReads(r)
	}
}

func (w *windowRuntime) resetValueReads(r *valueReader) {
	w.touchValueReader(r)
	r.releaseSelectorReads(r.next)
	r.clearIndex()
	clear(r.next)
	r.next = r.next[:0]
	if c := r.check; c != nil {
		clear(c.next)
		c.next = c.next[:0]
	}
}

// componentReadsValue is available as soon as a real Build returns, before
// it has a node cache. A committed promotion remains until the component
// leaves the window; a failed attempt cannot promote a new component.
func (w *windowRuntime) componentReadsValue(view View, component Element) bool {
	if w.values.readers == nil {
		return false
	}
	// Only a tracked Get creates the reader. A later pass in the same frame
	// can collect an empty set without undoing that first read.
	return w.values.readers[valueReaderKey{view, component, valueBuild}] != nil
}

func (b *builder) rowValueContext(cx *Cx) {
	cx.valuePhase = valueRows
	if n := len(b.viewBuilds); n != 0 {
		c := b.viewBuilds[n-1]
		if c.view == cx.view {
			cx.valueComponent = c.component
		}
	}
}

func (b *builder) beginComponentValues(cx *Cx, component Element, cache bool) {
	if !cache {
		// These callbacks, like List rows, run on every full build.
		b.rowValueContext(cx)
		return
	}
	cx.valuePhase, cx.valueComponent = valueBuild, component
	cx.w.beginValueReads(valueReaderKey{cx.view, component, valueBuild})
}

func (r *valueReader) invalidate(id string, cause renderCause) {
	r.invalidateFrom(nil, id, cause)
}

func (r *valueReader) invalidateFrom(source *valueSource, id string, cause renderCause) {
	w := r.w
	switch r.phase {
	case valueRender:
		w.invalidateBy(r.view, cause, id)
	case valueBuild:
		w.dirtyComponentSource(r.view, r.target.(Element), id, cause)
		if w.views[r.view] != nil {
			w.markDirtyPaired()
		} else {
			w.markDirty()
		}
	case valueRows:
		if e := w.views[r.view]; e != nil {
			build := e.build
			if r.target != nil {
				build = e.comps[r.target.(Element)].build
			}
			w.staleView(build)
			if w.interPass != nil {
				if r.target != nil {
					w.interPass.noteDirtyRowComp(e, r.target.(Element))
				} else {
					w.interPass.noteDirtyRowView(e)
				}
			}
			w.markDirtyPaired()
		} else {
			w.markDirty()
		}
	case valueDerived:
		r.target.(*derivedNode).markSource(source)
	case valuePaint:
		w.invalidateCanvasRepaint()
	}
}

// invalidateCanvasRepaint marks canvas/paint bindings for a repaint-only frame
// without triggering view Render or Layout.
func (w *windowRuntime) invalidateCanvasRepaint() {
	if w.rechecking {
		return
	}
	if w.paintOnly {
		// Preserve pending audited paint-state repaint; painting also
		// re-evaluates dynamic paint bindings in the same frame.
		w.animOnly = false
		w.values.repaint = true
		if !w.closed {
			w.metricInvalidated()
		}
		if w.interPass != nil {
			w.interPass.notePaintFrame()
		}
		if !w.needsFrame && !w.closed {
			w.needsFrame = true
			w.requestPlatformFrame()
		}
		return
	}
	canRepaint := !w.needsFrame || w.repaint
	if canRepaint && w.presented != nil && (len(w.presented.colorTargets) != 0 || len(w.paintIDs) != 0) {
		if w.canPaintFrame() {
			w.markPaintState("")
			w.animOnly = false
			w.values.repaint = true
			return
		}
		w.markDirtyPaired()
		return
	}
	w.markDirtyPaired()
	if canRepaint && w.presented.repaintSafe() {
		w.repaint, w.values.repaint = true, true
	}
}

func (r *valueReader) snapshot(matches func() bool) {
	if r.check == nil {
		r.check = new(valueSnapshots)
	}
	r.check.next = append(r.check.next, matches)
}

func (r *valueReader) releaseSelectorReads(reads []valueRead) {
	for _, read := range reads {
		if edge := read.selectorEdge(); edge != nil {
			edge.releaseSelectorStaged(r)
		} else if medge := read.modelEdge(); medge != nil {
			medge.releaseSelectorStaged(r)
		}
	}
}

func (r *valueReader) subscribe(i int) {
	read := r.reads[i]
	if edge := read.selectorEdge(); edge != nil {
		edge.subscribeSelector(r, i)
		return
	}
	if medge := read.modelEdge(); medge != nil {
		medge.subscribeModelKey(r, i)
		return
	}
	derived := read.derivedNode()
	activate := derived != nil && !read.source.hasReaders()
	read.source.subscribe(r, i)
	if activate {
		derived.activate()
	}
}

func (r *valueReader) unsubscribe(i int) {
	read := r.reads[i]
	if edge := read.selectorEdge(); edge != nil {
		edge.unsubscribeSelector(r, i)
		return
	}
	if medge := read.modelEdge(); medge != nil {
		medge.unsubscribeModelKey(r, i)
		return
	}
	read.source.unsubscribe(r, i)
	if derived := read.derivedNode(); derived != nil && !read.source.hasReaders() {
		derived.deactivate()
	}
}

func (r *valueReader) canonicalizeNext(active bool) {
	domain := selectorDomain(r)
	if len(r.next) <= 1 {
		if len(r.next) == 1 {
			cs, cdep := canonicalizeReadFor(domain, r.next[0].source, r.next[0].dep)
			r.next[0].source = cs
			r.next[0].dep = cdep
		}
		return
	}
	// Canonical sources may have changed since the callback. Rebuild the
	// index in place and keep it for matching committed edges below.
	staged := r.next
	r.next = staged[:0]
	r.clearIndex()
	for _, next := range staged {
		cs, cdep := canonicalizeReadFor(domain, next.source, next.dep)
		next.source, next.dep = cs, cdep
		before := len(r.next)
		if dupIdx := r.addRead(next); dupIdx != before {
			if next.version != cs.version && r.next[dupIdx].version == cs.version {
				r.next[dupIdx].version = next.version
			}
			if active && r.phase != valueDerived {
				if edge := next.selectorEdge(); edge != nil {
					edge.releaseSelectorStaged(r)
				} else if medge := next.modelEdge(); medge != nil {
					medge.releaseSelectorStaged(r)
				}
			}
		}
	}
	clear(staged[len(r.next):])
}

// replaceReads keeps an unchanged derived edge linked during commit, even
// when its index changes. It must not briefly lose its last reader.
func (r *valueReader) replaceReads(active bool) {
	const newEdge = -2
	domain := selectorDomain(r)
	r.canonicalizeNext(active)
	if active {
		for i := range r.next {
			r.next[i].slot = newEdge
		}
		var nextIdx map[*valueSource]int
		if len(r.next) > linearReadLimit {
			nextIdx = r.index.sources
		}
		for i, old := range r.reads {
			retained := false
			if old.dep != nil {
				oldCS := canonicalReadSourceFor(domain, old.source, old.dep)
				if nextIdx != nil {
					if j, ok := nextIdx[oldCS]; ok && r.next[j].slot == newEdge {
						retained = true
						r.next[j].slot = i
					}
				} else {
					for j, next := range r.next {
						if oldCS == next.source && next.slot == newEdge {
							retained = true
							r.next[j].slot = i
							break
						}
					}
				}
			}
			if !retained {
				r.unsubscribe(i)
			}
		}
		// Recursive unsubscription can move a kept edge in a source's
		// subscriber slice. Read its final slot after all removals.
		for j, next := range r.next {
			if next.slot != newEdge {
				old := r.reads[next.slot]
				r.next[j].slot = old.slot
				if old.source.first != r {
					old.source.others[old.slot].index = j
				}
			}
		}
	}
	r.clearIndex()
	clear(r.reads)
	r.reads, r.next = r.next, r.reads[:0]
	if active {
		for i, read := range r.reads {
			if read.slot == newEdge {
				r.subscribe(i)
			}
		}
	}
}

func (w *windowRuntime) commitValueReads() {
	for _, r := range w.values.pending {
		if !r.pending { // released with the view or component
			continue
		}
		r.replaceReads(true)
		r.releaseSelectorReads(r.reads)
		r.pending = false
		if c := r.check; c != nil {
			clear(c.current)
			c.current, c.next = c.next, c.current[:0]
		}
		if r.phase == valueBuild {
			r.observed = true
		}
		if len(r.reads) == 0 && !r.observed {
			delete(*w.values.table(r.phase), r.valueReaderKey)
		}
		for _, read := range r.reads {
			if read.source.version != read.version {
				cause := causeValueSet
				if read.dep != nil {
					cause = causeDerived
				}
				r.invalidate("", cause)
			}
		}
	}
	clear(w.values.pending)
	w.values.pending = w.values.pending[:0]
	w.commitCanvasImages()
	if len(w.app.animatedWakes) > 0 {
		w.app.reconcileAnimatedWakes()
	}
}

func (w *windowRuntime) rollbackValueReads() {
	for _, r := range w.values.pending {
		// The framework may have cached the output of a failed attempt.
		// Recompute it on the next frame, leaving its old edges subscribed.
		switch r.phase {
		case valueRender:
			if e := w.views[r.view]; e != nil {
				w.dirtyView(e)
			}
		case valueBuild:
			component := r.target.(Element)
			w.markComponentDirty(r.view, component, "", causeRetry, false)
			if !r.observed {
				w.abandonComponentPromotion(r.view, component)
			}
		}
		r.releaseSelectorReads(r.next)
		r.clearIndex()
		clear(r.next)
		r.next, r.pending = r.next[:0], false
		if c := r.check; c != nil {
			clear(c.next)
			c.next = c.next[:0]
		}
		if len(r.reads) == 0 && !r.observed {
			delete(*w.values.table(r.phase), r.valueReaderKey)
		}
	}
	clear(w.values.pending)
	w.values.pending = w.values.pending[:0]
	w.rollbackCanvasImages()
	if len(w.app.animatedWakes) > 0 {
		w.app.reconcileAnimatedWakes()
	}
}

func (w *windowRuntime) dropValueReads(key valueReaderKey) {
	table := w.values.table(key.phase)
	if r := (*table)[key]; r != nil {
		for i := range r.reads {
			r.unsubscribe(i)
		}
		r.releaseSelectorReads(r.next)
		r.clearIndex()
		clear(r.next)
		r.next = nil
		r.pending = false
		delete(*table, key)
	}
}

func (w *windowRuntime) dropComponentValues(v View, c Element) {
	w.dropValueReads(valueReaderKey{v, c, valueBuild})
}

func (w *windowRuntime) dropViewValues(v View) {
	w.dropValueReads(valueReaderKey{view: v, phase: valueRender})
}

// The full oracle visits every callback output, including descendants of
// boundaries that the incremental build kept without visiting them. A
// cached output whose observed version advanced missed an invalidation.
func (w *windowRuntime) checkValueVersions(key valueReaderKey) {
	if r := (*w.verifyValueReaders.table(key.phase))[key]; r != nil {
		r.checkVersions()
	}
}

func (r *valueReader) checkVersions() {
	if !r.pending {
		for _, read := range r.reads {
			if read.version != read.source.version {
				panic("incremental verification: cached output read an obsolete Value version")
			}
			if read.dep != nil {
				switch dep := (*read.dep).(type) {
				case *derivedNode:
					dep.verifyInputs()
				case selectorKeyEdge:
					dep.verifySelectorInputs()
				case modelKeyEdge:
					dep.verifyModelInputs()
				}
			}
		}
		if c := r.check; c != nil {
			for _, matches := range c.current {
				if !matches() {
					panic("incremental verification: cached output read different Value data")
				}
			}
		}
	}
}

func (w *windowRuntime) closeValues() {
	for _, table := range [...]map[valueReaderKey]*valueReader{w.values.readers, w.values.rows, w.values.canvases} {
		for key := range table {
			w.dropValueReads(key)
		}
	}
	w.values = windowValues{}
	w.repaintBlocked = false
	w.closeCanvasImages()
	w.clearComponentLifecycleOnClose()
	w.closeWindowEnv()
}
