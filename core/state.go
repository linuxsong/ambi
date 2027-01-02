package core

import "sync/atomic"

const inlineSubCap = 4

var orphanNotifySeq atomic.Uint64

// subList stores reactive subscribers inline up to capacity 4 before spilling
// to a slice and O(1) index map for idempotent add/remove without sync.Map.
type subList struct {
	inline [inlineSubCap]subscriber
	n      int
	more   []subscriber
	idx    map[subscriber]int
}

func (s *subList) len() int {
	return s.n + len(s.more)
}

func (s *subList) getAt(pos int) subscriber {
	if pos < inlineSubCap {
		return s.inline[pos]
	}
	return s.more[pos-inlineSubCap]
}

func (s *subList) setAt(pos int, sub subscriber) {
	if pos < inlineSubCap {
		s.inline[pos] = sub
		return
	}
	s.more[pos-inlineSubCap] = sub
}

func (s *subList) add(sub subscriber) {
	if sub == nil {
		return
	}
	if s.idx != nil {
		if _, exists := s.idx[sub]; exists {
			return
		}
		s.appendSpilled(sub)
		return
	}
	for i := range s.n {
		if s.inline[i] == sub {
			return
		}
	}
	if s.n < inlineSubCap {
		s.inline[s.n] = sub
		s.n++
		return
	}
	s.spillAndAdd(sub)
}

func (s *subList) spillAndAdd(sub subscriber) {
	s.idx = make(map[subscriber]int, inlineSubCap+4)
	for i := range s.n {
		s.idx[s.inline[i]] = i
	}
	s.more = append(s.more, sub)
	s.idx[sub] = inlineSubCap
}

func (s *subList) appendSpilled(sub subscriber) {
	if s.n < inlineSubCap {
		pos := s.n
		s.inline[pos] = sub
		s.n++
		s.idx[sub] = pos
		return
	}
	pos := inlineSubCap + len(s.more)
	s.more = append(s.more, sub)
	s.idx[sub] = pos
}

func (s *subList) remove(sub subscriber) {
	if sub == nil {
		return
	}
	if s.idx != nil {
		s.removeSpilled(sub)
		return
	}
	for i := range s.n {
		if s.inline[i] != sub {
			continue
		}
		last := s.n - 1
		s.inline[i] = s.inline[last]
		s.inline[last] = nil
		s.n--
		return
	}
}

func (s *subList) removeSpilled(sub subscriber) {
	pos, ok := s.idx[sub]
	if !ok {
		return
	}
	delete(s.idx, sub)
	lastPos := s.len() - 1
	if pos != lastPos {
		moved := s.getAt(lastPos)
		s.setAt(pos, moved)
		s.idx[moved] = pos
	}
	s.setAt(lastPos, nil)
	if lastPos < inlineSubCap {
		s.n--
	} else {
		s.more = s.more[:lastPos-inlineSubCap]
	}
	if s.len() == 0 {
		s.more = nil
		s.idx = nil
	}
}

func (s *subList) notifyNodeSubsOnly() bool {
	return s.notifyNodeSubsOnlyExcluding(nil)
}

func (s *subList) notifyNodeSubsOnlyExcluding(skip *nodeSubscriber) bool {
	if len(s.more) > 0 {
		return false
	}
	for i := range s.n {
		if _, ok := s.inline[i].(*nodeSubscriber); !ok {
			return false
		}
	}
	snap := s.inline
	n := s.n
	for i := range n {
		if ns, ok := snap[i].(*nodeSubscriber); ok && ns != skip {
			ns.onInvalidate(nil, true)
		}
	}
	return true
}

func (s *subList) notify(pass *notifyPass, dirty bool) {
	s.notifyExcluding(pass, dirty, nil)
}

func (s *subList) notifyExcluding(pass *notifyPass, dirty bool, skip *nodeSubscriber) {
	total := s.len()
	if total == 0 {
		return
	}
	if len(s.more) == 0 {
		snap := s.inline
		n := s.n
		for i := range n {
			if snap[i] != nil && snap[i] != skip {
				snap[i].onInvalidate(pass, dirty)
			}
		}
		return
	}
	var stackBuf [16]subscriber
	var snap []subscriber
	if total <= len(stackBuf) {
		snap = stackBuf[:total]
	} else {
		snap = make([]subscriber, total)
	}
	copied := copy(snap, s.inline[:s.n])
	copy(snap[copied:], s.more)
	for _, sub := range snap {
		if sub != nil && sub != skip {
			sub.onInvalidate(pass, dirty)
		}
	}
}

func (s *subList) forEach(fn func(subscriber)) {
	if s == nil || fn == nil {
		return
	}
	for i := range s.n {
		if s.inline[i] != nil {
			fn(s.inline[i])
		}
	}
	for _, sub := range s.more {
		if sub != nil {
			fn(sub)
		}
	}
}

type notifyPass struct {
	app            *App
	id             uint64
	unwindRollback bool
	inlineSels     [4]*selectorCore
	selCount       int
	selectors      []*selectorCore
	effects        []pendingReaction
}

func newNotifyPass(app *App) notifyPass {
	var p notifyPass
	p.init(app)
	return p
}

func (p *notifyPass) init(app *App) {
	p.app = app
	if app != nil {
		app.notifySeq++
		p.id = app.notifySeq
		return
	}
	// Reserve the high bit for orphan graphs so pass IDs never collide with an App's notifySeq.
	p.id = (uint64(1) << 63) | orphanNotifySeq.Add(1)
}

func (p *notifyPass) bindApp(app *App) {
	if p == nil || app == nil {
		return
	}
	if p.app == nil {
		p.app = app
		if p.id == 0 {
			app.notifySeq++
			p.id = app.notifySeq
		}
		return
	}
	if p.app != app {
		panic(lifecyclePhaseError{op: "notifyPass", phase: "cross-app access"})
	}
}

func (p *notifyPass) hasPending() bool {
	return p != nil && (p.selCount > 0 || len(p.selectors) > 0 || len(p.effects) > 0)
}

func (p *notifyPass) drainEffectsToApp() {
	if p.app == nil || len(p.effects) == 0 {
		return
	}
	for _, r := range p.effects {
		r.setReactionQueued(false)
		p.app.enqueueReaction(r)
	}
	p.effects = nil
}

func (p *notifyPass) parkSelectorsOnApp() {
	if p.app == nil {
		return
	}
	for {
		sel, ok := p.popSelector()
		if !ok {
			return
		}
		sel.queued = true
		p.app.pendingSel = append(p.app.pendingSel, sel)
	}
}

func (p *notifyPass) addSelector(sel *selectorCore) {
	if sel == nil {
		return
	}
	p.bindApp(sel.core.ownerApp)
	if sel.queued {
		return
	}
	sel.queued = true
	if p.selCount < len(p.inlineSels) {
		p.inlineSels[p.selCount] = sel
		p.selCount++
		return
	}
	p.selectors = append(p.selectors, sel)
}

func (p *notifyPass) addReaction(r pendingReaction, dirty bool) {
	if r == nil || r.reactionDisposed() {
		return
	}
	p.bindApp(r.reactionApp())
	r.markDirtyOrCheck(dirty)
	if r.reactionQueued() {
		return
	}
	r.setReactionQueued(true)
	p.effects = append(p.effects, r)
}

func (p *notifyPass) clearQueued() {
	var markSeen map[subscriber]struct{}
	for i := range p.selCount {
		sel := p.inlineSels[i]
		p.inlineSels[i] = nil
		if sel == nil {
			continue
		}
		sel.queued = false
		if markSeen == nil {
			markSeen = make(map[subscriber]struct{})
		}
		sel.markSubsCheckOnly(markSeen)
	}
	p.selCount = 0
	for i, sel := range p.selectors {
		p.selectors[i] = nil
		if sel == nil {
			continue
		}
		sel.queued = false
		if markSeen == nil {
			markSeen = make(map[subscriber]struct{})
		}
		sel.markSubsCheckOnly(markSeen)
	}
	p.selectors = nil
	for i, r := range p.effects {
		if r != nil {
			r.setReactionQueued(false)
			p.effects[i] = nil
		}
	}
	p.effects = nil
}

func (p *notifyPass) popSelector() (*selectorCore, bool) {
	if len(p.selectors) > 0 {
		last := len(p.selectors) - 1
		sel := p.selectors[last]
		p.selectors[last] = nil
		p.selectors = p.selectors[:last]
		return sel, true
	}
	if p.selCount > 0 {
		p.selCount--
		sel := p.inlineSels[p.selCount]
		p.inlineSels[p.selCount] = nil
		return sel, true
	}
	return nil, false
}

func (p *notifyPass) flushSelectors() {
	app := p.app
	if app != nil {
		app.flushingSelDepth++
		defer func() { app.flushingSelDepth-- }()
	}
	var active *selectorCore
	defer func() {
		if active != nil {
			active.markSubsCheckOnly(nil)
		}
	}()
	for {
		sel, ok := p.popSelector()
		if !ok {
			return
		}
		sel.queued = false
		active = sel
		sel.reconcileAndNotify(p)
		active = nil
	}
}

func (p *notifyPass) finalizeWithoutSchedule() {
	p.drainEffectsToApp()
	p.parkSelectorsOnApp()
	p.clearQueued()
}

func (p *notifyPass) finishOnExit(completed bool) {
	if !completed || (p.app != nil && !p.app.canFlushNow()) {
		p.finalizeWithoutSchedule()
		if !completed {
			p.app.schedulePostOnUnwind()
		}
		return
	}
	flushed := false
	defer func() {
		p.finalizeWithoutSchedule()
		p.app.finishPostWork(flushed)
	}()
	p.flushSelectors()
	flushed = true
}

type stableSourceIdentity interface {
	isStableSource()
}

type sourceCore struct {
	ownerApp *App
	version  uint64
	subs     subList
}

func (s *sourceCore) depOwner() *App { return s.ownerApp }

func (s *sourceCore) depValidateOwner(app *App, op string, _ map[depNode]struct{}) {
	checkOwnerMatch(s.ownerApp, app, op)
}

func (s *sourceCore) depCollectApp(found **App, op string, _ *map[depNode]struct{}) {
	if s.ownerApp == nil {
		return
	}
	if *found != nil && *found != s.ownerApp {
		panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
	}
	*found = s.ownerApp
}

func (s *sourceCore) depBind(app *App, op string) {
	bindOwnerApp(&s.ownerApp, app, op)
}

func (s *sourceCore) depAssignOwner(app *App, _ map[depNode]struct{}) {
	if s.ownerApp == nil {
		s.ownerApp = app
	}
}

func (s *sourceCore) depVersion() uint64 { return s.version }

func (s *sourceCore) depIsStale() bool { return false }

func (s *sourceCore) depPull(*notifyPass, string, *App, *computedContext) {}

func (s *sourceCore) depHasDrift(*map[depNode]struct{}, bool) bool { return false }

func (s *sourceCore) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc != nil {
		checkOwnerMatch(s.ownerApp, requireVerifyReadApp(vrc), "State")
	}
	return s.version
}

func (s *sourceCore) depSubscribe(sub subscriber) { s.subs.add(sub) }

func (s *sourceCore) depUnsubscribe(sub subscriber) { s.subs.remove(sub) }

func (s *sourceCore) notifyRollback(pass *notifyPass) {
	if s == nil || pass == nil || s.subs.len() == 0 {
		return
	}
	s.subs.notify(pass, true)
}

func (s *sourceCore) notifyChanged() {
	s.version++
	if s.subs.len() == 0 {
		return
	}
	if s.subs.notifyNodeSubsOnly() {
		return
	}
	pass := newNotifyPass(s.ownerApp)
	completed := false
	defer func() {
		if pass.hasPending() {
			pass.finishOnExit(completed)
		}
	}()
	s.subs.notify(&pass, true)
	completed = true
}

// State holds observable comparable UI state using 5-tier safe equality
// with a zero-allocation fast path for cmpDirect types.
type State[T comparable] struct {
	src   sourceCore
	value T
	cmp   cmpKind
}

// NewState creates an unbound State initialized to initial.
func NewState[T comparable](initial T) *State[T] {
	return &State[T]{
		value: initial,
		cmp:   classifyCmpKind[T](),
	}
}

func (s *State[T]) isNilSource() bool { return s == nil }

func (s *State[T]) isStableSource() {}

func (s *State[T]) readSource(fc FrameClock) T { return s.Get(fc) }

// Get returns the current value and subscribes rc when rc tracks dependencies.
// Passing nil performs an untracked UI-thread read subject to Peek phase checks.
func (s *State[T]) Get(rc ReadContext) T {
	if s == nil {
		var zero T
		return zero
	}
	readSourceDep(rc, &s.src, "State.Get")
	return s.value
}

// Peek returns the current value without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (s *State[T]) Peek() T {
	if s == nil {
		var zero T
		return zero
	}
	checkPeekAllowed(s.src.ownerApp, "State.Peek")
	return s.value
}

// Set stores v and notifies subscribers if v differs from the current value.
func (s *State[T]) Set(v T) {
	if s == nil {
		return
	}
	checkWriteAllowed(s.src.ownerApp, "State.Set")
	if equalWithKind(s.cmp, s.value, v) {
		return
	}
	s.value = v
	s.src.notifyChanged()
}

// Update replaces the current value with fn(current). Panics if fn is nil.
func (s *State[T]) Update(fn func(T) T) {
	if fn == nil {
		panic("core: State.Update requires a non-nil function")
	}
	if s == nil {
		return
	}
	checkWriteAllowed(s.src.ownerApp, "State.Update")
	tok := pushActiveUIApp(s.src.ownerApp)
	defer popActiveUIApp(tok)
	next := fn(s.value)
	if equalWithKind(s.cmp, s.value, next) {
		return
	}
	s.value = next
	s.src.notifyChanged()
}

// CustomState holds observable UI state compared with a caller-supplied predicate.
type CustomState[T any] struct {
	src   sourceCore
	value T
	equal func(a, b T) bool
}

// NewCustomState creates an unbound CustomState. Panics if equal is nil.
func NewCustomState[T any](initial T, equal func(a, b T) bool) *CustomState[T] {
	if equal == nil {
		panic("core: NewCustomState requires a non-nil equal function")
	}
	return &CustomState[T]{
		value: initial,
		equal: equal,
	}
}

func (s *CustomState[T]) isNilSource() bool { return s == nil }

func (s *CustomState[T]) isStableSource() {}

func (s *CustomState[T]) readSource(fc FrameClock) T { return s.Get(fc) }

// Get returns the current value and subscribes rc when rc tracks dependencies.
// Passing nil performs an untracked UI-thread read subject to Peek phase checks.
func (s *CustomState[T]) Get(rc ReadContext) T {
	if s == nil {
		var zero T
		return zero
	}
	readSourceDep(rc, &s.src, "CustomState.Get")
	return s.value
}

// Peek returns the current value without subscribing.
// Forbidden during Build and Computed phases when bound to an App.
func (s *CustomState[T]) Peek() T {
	if s == nil {
		var zero T
		return zero
	}
	checkPeekAllowed(s.src.ownerApp, "CustomState.Peek")
	return s.value
}

// Set stores v and notifies subscribers if !equal(current, v).
func (s *CustomState[T]) Set(v T) {
	if s == nil {
		return
	}
	checkWriteAllowed(s.src.ownerApp, "CustomState.Set")
	tok := pushActiveUIApp(s.src.ownerApp)
	defer popActiveUIApp(tok)
	if s.equal(s.value, v) {
		return
	}
	s.value = v
	s.src.notifyChanged()
}

// Update replaces the current value with fn(current). Panics if fn is nil.
func (s *CustomState[T]) Update(fn func(T) T) {
	if fn == nil {
		panic("core: CustomState.Update requires a non-nil function")
	}
	if s == nil {
		return
	}
	checkWriteAllowed(s.src.ownerApp, "CustomState.Update")
	tok := pushActiveUIApp(s.src.ownerApp)
	defer popActiveUIApp(tok)
	next := fn(s.value)
	if s.equal(s.value, next) {
		return
	}
	s.value = next
	s.src.notifyChanged()
}

// UpdateWith replaces the current value with fn(current) under cx's window and
// App phase guards. An unbound CustomState binds to cx's App only after all
// cross-app and phase checks pass. Panics if fn is nil.
func (s *CustomState[T]) UpdateWith(cx *Cx, fn func(cur T) T) {
	if fn == nil {
		panic("core: CustomState.UpdateWith requires a non-nil function")
	}
	if s == nil {
		return
	}
	var cxApp *App
	var pipe *framePipeline
	if cx != nil {
		cxApp = cx.app
		if cx.win != nil {
			if cxApp == nil {
				cxApp = cx.win.app
			}
			pipe = cx.win.pipeline
		}
	}
	if s.src.ownerApp != nil && cxApp != nil {
		checkOwnerMatch(s.src.ownerApp, cxApp, "CustomState.UpdateWith")
	}
	targetApp := cxApp
	if targetApp == nil {
		targetApp = s.src.ownerApp
	}
	checkWindowRunAllowed(targetApp, pipe, "CustomState.UpdateWith")
	if s.src.ownerApp == nil && cxApp != nil {
		s.src.ownerApp = cxApp
	}
	tok := pushActiveUIApp(targetApp)
	defer popActiveUIApp(tok)
	next := fn(s.value)
	if s.equal(s.value, next) {
		return
	}
	s.value = next
	s.src.notifyChanged()
}
