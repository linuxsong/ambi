package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const errUnsafePointerDisposeMsg = "core: WithDispose does not support unsafe.Pointer"

var errNoWindowForResource = errors.New("core: NewResource requires a window")

type resourceOwnershipError struct {
	op            string
	unsafePointer bool
}

func (e resourceOwnershipError) Error() string {
	if e.unsafePointer {
		return errUnsafePointerDisposeMsg
	}
	if e.op == "Resource.MutateInPlace" {
		return "core: Resource.MutateInPlace replaced top-level pointer/interface identity under WithDispose; edit fields in place or use Mutate to transfer new ownership"
	}
	return "core: " + e.op + " passed the same live pointer as current Resource data under WithDispose; use MutateInPlace for in-place edits or remove WithDispose for shared cached objects"
}

func (resourceOwnershipError) isUncatchableCorePanic() bool { return true }

// ResourcePhase describes the lifecycle phase of a Resource[T].
type ResourcePhase uint8

const (
	ResourceIdle ResourcePhase = iota
	ResourceLoading
	ResourceReloading
	ResourceReady
	ResourceError
)

// String returns the canonical phase name ("Idle", "Loading", "Reloading",
// "Ready", "Error", or "Unknown").
func (p ResourcePhase) String() string {
	switch p {
	case ResourceIdle:
		return "Idle"
	case ResourceLoading:
		return "Loading"
	case ResourceReloading:
		return "Reloading"
	case ResourceReady:
		return "Ready"
	case ResourceError:
		return "Error"
	default:
		return "Unknown"
	}
}

// ResourceSnapshot holds the immutable UI-thread snapshot exposed by Resource[T].
// Progress is in [0, 1], or < 0 (normalized to -1) for indeterminate progress
// while Loading or Reloading.
type ResourceSnapshot[T any] struct {
	Phase    ResourcePhase
	Data     T
	HasData  bool
	Progress float32
	Message  string
	Err      error
}

// ResourceContext embeds context.Context for cancellation and reports coalesced
// progress updates back to the owning Resource[T]. Zero values are safe no-ops
// whose context.Context methods behave like context.Background().
type ResourceContext struct {
	context.Context
	app *App
	win *Window
	run *resourceRunBase
}

// Deadline delegates to the underlying context, or returns (zero, false) on zero ResourceContext.
func (r ResourceContext) Deadline() (time.Time, bool) {
	if r.Context == nil {
		return time.Time{}, false
	}
	return r.Context.Deadline()
}

// Done delegates to the underlying context, or returns nil on zero ResourceContext.
func (r ResourceContext) Done() <-chan struct{} {
	if r.Context == nil {
		return nil
	}
	return r.Context.Done()
}

// Err delegates to the underlying context, or returns nil on zero ResourceContext.
func (r ResourceContext) Err() error {
	if r.Context == nil {
		return nil
	}
	return r.Context.Err()
}

// Value delegates to the underlying context, or returns nil on zero ResourceContext.
func (r ResourceContext) Value(key any) any {
	if r.Context == nil {
		return nil
	}
	return r.Context.Value(key)
}

func normalizeProgress(p float32) float32 {
	if math.IsNaN(float64(p)) || p < 0 {
		return -1
	}
	if p > 1 {
		return 1
	}
	if p == 0 {
		return 0
	}
	return p
}

// ReportProgress sends a coalesced progress update for the active fetch run.
// NaN or negative values normalize to -1 (indeterminate); values > 1 clamp to 1.
// Ignored once the run is canceled, replaced, finished, or the window closes.
func (r ResourceContext) ReportProgress(progress float32, message string) {
	if r.run == nil || r.win == nil || r.app == nil {
		return
	}
	r.app.checkNotDisposingFromAnyGoroutine("ResourceContext.ReportProgress")
	r.run.reportProgress(r.app, progress, message)
}

type resourceConfig[T any] struct {
	disposer    func(T)
	disposerSet bool
}

type builtinHandleKind uint8

const (
	builtinHandleNone builtinHandleKind = iota
	builtinHandleSingle
	builtinHandleSlice
	builtinHandlePackage
)

const livePtrInlineCap = 8

func classifyBuiltinHandle[T any]() (builtinHandleKind, func(T)) {
	switch reflect.TypeFor[T]() {
	case reflect.TypeFor[FileHandle]():
		return builtinHandleSingle, func(v T) {
			if h, ok := any(v).(FileHandle); ok && !isNilFileHandle(h) {
				_ = h.Close()
			}
		}
	case reflect.TypeFor[[]FileHandle]():
		return builtinHandleSlice, func(v T) {
			if files, ok := any(v).([]FileHandle); ok {
				closeFilesIgnoredErr(files)
			}
		}
	case reflect.TypeFor[DataPackage]():
		return builtinHandlePackage, func(v T) {
			if pkg, ok := any(v).(DataPackage); ok {
				closeDataPackageIgnoredErr(pkg)
			}
		}
	default:
		return builtinHandleNone, nil
	}
}

// ResourceOption configures a Resource[T] constructed by NewResource.
type ResourceOption[T any] func(*resourceConfig[T])

// WithDispose registers a thread-agnostic value destructor for values owned by
// a Resource[T] (such as OS file handles, slices of handles, or compound structs).
// Passing WithDispose[T](nil) explicitly opts out of automatic disposal even for
// built-in handle types (FileHandle, []FileHandle, DataPackage; D4471 DE-3).
//
// Unique ownership transfer contract (D4469):
//   - Applies ONLY when WithDispose is active (either explicitly registered or
//     auto-installed for built-in handle types; resources without a disposer
//     have zero restrictions on shared or cached objects).
//   - Every successful fetcher return (val, nil) and every Mutate(val) call MUST
//     transfer an independent ownership unit. Replaced, stale, dropped, cleared,
//     or unmounted values are unconditionally passed to fn.
//   - To edit the currently stored value in place without transferring ownership,
//     use MutateInPlace(func(*T)). For shared/cached underlying objects, either
//     omit WithDispose (or pass WithDispose[T](nil) for built-in handle types) or
//     wrap each transfer in an independent refcounted handle.
//   - Passing a value pointing to the same live non-zero-sized allocation as the
//     currently stored Data (or passing a FileHandle container containing
//     duplicate live non-zero-sized pointer identities) into Mutate or returning
//     it from fetcher panics Fail-Fast across all builds WITHOUT closing shared
//     handles. Managed identity checks cover top-level non-zero-sized pointer
//     identities and comparable value deduplication on close; custom non-pointer
//     FileHandle value types MUST keep Close idempotent and MUST NOT share
//     mutable external destructible state across copies (D4469, D4480).
//   - WithDispose[unsafe.Pointer] is rejected at construction time.
//
// Threading and safety contract (Model T1, D4468):
//   - While the owning window and App are alive, fn runs on the UI thread inside
//     an internal Disposing phase. Calling UI state, read, lifecycle, or frame
//     APIs inside fn panics immediately with a lifecycle phase error.
//   - When a background fetcher finishes after the owning window or App has
//     already closed (so UI-thread delivery is rejected), fn runs synchronously
//     on the background fetcher goroutine to guarantee 1-to-1 release without
//     leaks. Therefore fn MUST be goroutine-safe and MUST ONLY release v itself.
func WithDispose[T any](fn func(T)) ResourceOption[T] {
	if reflect.TypeFor[T]().Kind() == reflect.UnsafePointer {
		panic(resourceOwnershipError{op: "WithDispose", unsafePointer: true})
	}
	return func(cfg *resourceConfig[T]) {
		cfg.disposer = fn
		cfg.disposerSet = true
	}
}

func typeMayBePointerOrInterface[T any]() bool {
	k := reflect.TypeFor[T]().Kind()
	return k == reflect.Pointer || k == reflect.Interface
}

func unwrapInterfaceValue(v any) (reflect.Value, bool) {
	if v == nil {
		return reflect.Value{}, false
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return reflect.Value{}, false
		}
		rv = rv.Elem()
	}
	return rv, true
}

func isUnsafePointerValue(v any) bool {
	rv, ok := unwrapInterfaceValue(v)
	return ok && rv.Kind() == reflect.UnsafePointer
}

func rejectUnsafePointer(v any) {
	if isUnsafePointerValue(v) {
		panic(resourceOwnershipError{unsafePointer: true})
	}
}

func liveNonZeroPointer(v any) (uintptr, bool) {
	rv, ok := unwrapInterfaceValue(v)
	if !ok || rv.Kind() != reflect.Pointer || rv.IsNil() {
		return 0, false
	}
	// Exclude zero-sized allocations (Go runtime.zerobase) to guarantee 0 false positives.
	if rv.Elem().Type().Size() == 0 {
		return 0, false
	}
	return rv.Pointer(), true
}

func sameLiveNonZeroPointer[T any](a, b T) bool {
	pa, okA := liveNonZeroPointer(a)
	if !okA {
		return false
	}
	pb, okB := liveNonZeroPointer(b)
	return okB && pa == pb
}

func topLevelOwnedIdentityChanged[T any](before, after T) (isUnsafe, changed bool) {
	if isUnsafePointerValue(after) {
		return true, true
	}
	pb, okB := liveNonZeroPointer(before)
	pa, okA := liveNonZeroPointer(after)
	if okB != okA || (okB && pb != pa) {
		return false, true
	}
	return false, false
}

func extractBuiltinFiles[T any](v T) []FileHandle {
	switch x := any(v).(type) {
	case []FileHandle:
		return x
	case DataPackage:
		return x.Files
	default:
		return nil
	}
}

func restoreBuiltinFiles[T any](orig T, origFiles []FileHandle) T {
	switch x := any(orig).(type) {
	case []FileHandle:
		if out, ok := any(origFiles).(T); ok {
			return out
		}
	case DataPackage:
		x.Files = origFiles
		if out, ok := any(x).(T); ok {
			return out
		}
	}
	return orig
}

type livePtrSet struct {
	inline   [livePtrInlineCap]uintptr
	inlineN  int
	overflow map[uintptr]struct{}
}

func (s *livePtrSet) add(ptr uintptr) (duplicate bool) {
	if s.overflow != nil {
		if _, dup := s.overflow[ptr]; dup {
			return true
		}
		s.overflow[ptr] = struct{}{}
		return false
	}
	for i := range s.inlineN {
		if s.inline[i] == ptr {
			return true
		}
	}
	if s.inlineN < livePtrInlineCap {
		s.inline[s.inlineN] = ptr
		s.inlineN++
		return false
	}
	s.overflow = make(map[uintptr]struct{}, livePtrInlineCap*2)
	for i := range s.inlineN {
		s.overflow[s.inline[i]] = struct{}{}
	}
	s.overflow[ptr] = struct{}{}
	return false
}

func collectLiveFilePtrs(files []FileHandle) livePtrSet {
	var set livePtrSet
	for _, h := range files {
		if ptr, ok := liveNonZeroPointer(h); ok {
			set.add(ptr)
		}
	}
	return set
}

func hasDuplicateLiveFileHandle(files []FileHandle) bool {
	if len(files) < 2 {
		return false
	}
	var set livePtrSet
	for _, h := range files {
		if ptr, ok := liveNonZeroPointer(h); ok && set.add(ptr) {
			return true
		}
	}
	return false
}

func (s *livePtrSet) contains(ptr uintptr) bool {
	if s.overflow != nil {
		_, ok := s.overflow[ptr]
		return ok
	}
	for i := range s.inlineN {
		if s.inline[i] == ptr {
			return true
		}
	}
	return false
}

func (s *livePtrSet) empty() bool {
	return s.inlineN == 0 && len(s.overflow) == 0
}

func sharesLiveFileHandle(cur, incoming []FileHandle) bool {
	if len(cur) == 0 || len(incoming) == 0 {
		return false
	}
	set := collectLiveFilePtrs(cur)
	if set.empty() {
		return false
	}
	for _, h := range incoming {
		if ptr, ok := liveNonZeroPointer(h); ok && set.contains(ptr) {
			return true
		}
	}
	return false
}

func isDynamicIncomparableNonPointerFileHandle(h FileHandle) bool {
	if isNilFileHandle(h) {
		return false
	}
	rv := reflect.ValueOf(h)
	return rv.Kind() != reflect.Pointer && !rv.Comparable()
}

func hasDynamicIncomparableFileHandle(files []FileHandle) bool {
	return slices.ContainsFunc(files, isDynamicIncomparableNonPointerFileHandle)
}

func unsharedIncomingFiles(cur, incoming []FileHandle) []FileHandle {
	unique := dedupFileHandles(incoming)
	if len(unique) == 0 {
		return nil
	}
	set := collectLiveFilePtrs(cur)
	var unshared []FileHandle
	for _, h := range unique {
		if ptr, ok := liveNonZeroPointer(h); ok && set.contains(ptr) {
			continue
		}
		unshared = append(unshared, h)
	}
	return unshared
}

func sameFileHandleSlot(before, after FileHandle) bool {
	bNil, aNil := isNilFileHandle(before), isNilFileHandle(after)
	if bNil != aNil {
		return false
	}
	if bNil {
		return true
	}
	rb, ra := reflect.ValueOf(before), reflect.ValueOf(after)
	if rb.Kind() == reflect.Pointer || ra.Kind() == reflect.Pointer {
		return rb.Kind() == reflect.Pointer && ra.Kind() == reflect.Pointer &&
			rb.Type() == ra.Type() && rb.Pointer() == ra.Pointer()
	}
	if rb.Type() != ra.Type() || !rb.Comparable() || !ra.Comparable() {
		return false
	}
	return safeValueEqual(rb, ra)
}

func builtinFilesIdentityChanged(origFiles, curFiles []FileHandle) bool {
	if len(origFiles) != len(curFiles) {
		return true
	}
	for i := range origFiles {
		if !sameFileHandleSlot(origFiles[i], curFiles[i]) {
			return true
		}
	}
	return false
}

type resourceRunBase struct {
	win             *Window
	ctx             context.Context
	cancel          context.CancelFunc
	closed          atomic.Bool
	pendingReleased atomic.Bool
	onDrainProgress func()

	// mu protects progress, message, progressQueued, and hasProgress.
	// Never nested with App.postMu or any other lock.
	mu             sync.Mutex
	progress       float32
	message        string
	progressQueued bool
	hasProgress    bool
}

func (run *resourceRunBase) finishWorker() {
	run.mu.Lock()
	run.closed.Store(true)
	run.mu.Unlock()
	if run.cancel != nil {
		run.cancel()
	}
}

func (run *resourceRunBase) cancelAndClear() {
	run.mu.Lock()
	run.closed.Store(true)
	run.progress = 0
	run.message = ""
	run.progressQueued = false
	run.hasProgress = false
	run.mu.Unlock()
	if run.cancel != nil {
		run.cancel()
	}
}

func (run *resourceRunBase) clearProgressSlot() {
	run.mu.Lock()
	run.progress = 0
	run.message = ""
	run.progressQueued = false
	run.hasProgress = false
	run.mu.Unlock()
}

func (run *resourceRunBase) reportProgress(app *App, progress float32, message string) {
	if run.closed.Load() || run.win.async.closedAtomic.Load() {
		return
	}
	norm := normalizeProgress(progress)
	run.mu.Lock()
	if run.closed.Load() {
		run.mu.Unlock()
		return
	}
	run.progress = norm
	run.message = message
	run.hasProgress = true
	if run.progressQueued {
		run.mu.Unlock()
		return
	}
	run.progressQueued = true
	run.mu.Unlock()

	if !app.postExternalForWindow(run.win, run.onDrainProgress, run.clearProgressSlot) {
		run.clearProgressSlot()
	}
}

func (run *resourceRunBase) takeProgressUI() (progress float32, message string, ok bool) {
	run.mu.Lock()
	run.progressQueued = false
	if !run.hasProgress {
		run.mu.Unlock()
		return 0, "", false
	}
	progress = run.progress
	message = run.message
	run.hasProgress = false
	run.message = ""
	run.mu.Unlock()
	return progress, message, true
}

func (run *resourceRunBase) releasePending() {
	if run == nil || run.win == nil {
		return
	}
	if !run.pendingReleased.CompareAndSwap(false, true) {
		return
	}
	run.win.async.pending.Add(-1)
	if run.win.app != nil {
		run.win.app.signalExtWake()
	}
}

type resourceSourceSub struct {
	app      *App
	deps     []depRecord
	state    computedState
	queued   bool
	running  bool
	disposed bool
	onDirty  func()
}

func (s *resourceSourceSub) reactionApp() *App { return s.app }

func (s *resourceSourceSub) reactionDisposed() bool { return s.disposed }

func (s *resourceSourceSub) reactionQueued() bool { return s.queued }

func (s *resourceSourceSub) setReactionQueued(q bool) { s.queued = q }

func (s *resourceSourceSub) markDirtyOrCheck(dirty bool) {
	if tx := s.app.activeTx(); tx != nil {
		tx.recordResourceSub(s)
	}
	if dirty {
		s.state = computedDirty
	} else if s.state == computedClean {
		s.state = computedCheck
	}
}

func (s *resourceSourceSub) markCheckIfClean() {
	if tx := s.app.activeTx(); tx != nil {
		tx.recordResourceSub(s)
	}
	if s.state == computedClean {
		s.state = computedCheck
	}
}

func (s *resourceSourceSub) onInvalidate(pass *notifyPass, dirty bool) {
	if s.disposed || s.running {
		return
	}
	if pass != nil && pass.unwindRollback {
		return
	}
	pass.addReaction(s, dirty)
}

func (s *resourceSourceSub) dispose() {
	if s == nil || s.disposed {
		return
	}
	s.disposed = true
	s.queued = false
	s.state = computedClean
	for _, rec := range s.deps {
		rec.dep.depUnsubscribe(s)
	}
	clear(s.deps)
	s.deps = s.deps[:0]
	s.onDirty = nil
}

func (s *resourceSourceSub) replaceDeps(next []depRecord) {
	oldDeps := s.deps
	for _, oldRec := range oldDeps {
		if !containsDep(next, oldRec.dep) {
			oldRec.dep.depUnsubscribe(s)
		}
	}
	for _, newRec := range next {
		if !containsDep(oldDeps, newRec.dep) {
			newRec.dep.depSubscribe(s)
		}
	}
	clear(oldDeps)
	s.deps = next
}

func (s *resourceSourceSub) checkDepsChanged() bool {
	var localSink notifyPass
	changed := false
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	for _, rec := range s.deps {
		rec.dep.depPull(&localSink, "", s.app, nil)
		if rec.dep.depVersion() != rec.version {
			changed = true
			break
		}
	}
	completed = true
	return changed
}

func (s *resourceSourceSub) runIfDirty(_ *Cx) {
	if s == nil || s.disposed || s.state == computedClean {
		return
	}
	if s.state == computedCheck && !s.checkDepsChanged() {
		s.state = computedClean
		return
	}
	s.state = computedClean
	if s.onDirty != nil {
		s.onDirty()
	}
}

func evalResourceSource[K comparable](s *resourceSourceSub, fn func(rc ReadContext) (K, bool)) (key K, ok bool) {
	var localSink notifyPass
	cc := computedContext{
		app:         s.app,
		expectedApp: s.app,
		sink:        &localSink,
	}
	s.running = true
	defer cc.popActiveApp()
	cc.begin(s.app)
	completed := false
	defer func() {
		s.running = false
		if !completed && !s.disposed {
			s.replaceDeps(cc.recorder.reads)
		}
		flushed := cc.releaseGuard()
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
			if flushed != nil && localSink.app != flushed {
				flushed.exitDeferralScope(completed)
			}
			return
		}
		flushed.exitDeferralScope(completed)
	}()
	key, ok = fn(&cc)
	if !s.disposed {
		s.replaceDeps(cc.recorder.reads)
	}
	completed = true
	return key, ok
}

type resourceDriver interface {
	reconcile(initial bool)
	refetch()
	clearKey()
}

type resourceKeyDriver[K comparable, T any] struct {
	res     *Resource[T]
	source  func(rc ReadContext) (K, bool)
	fetcher func(ctx ResourceContext, key K) (T, error)
	cmp     cmpKind
	hasKey  bool
	lastKey K
}

func (d *resourceKeyDriver[K, T]) clearKey() {
	d.hasKey = false
	var zeroK K
	d.lastKey = zeroK
}

func (d *resourceKeyDriver[K, T]) reconcile(initial bool) {
	r := d.res
	if r == nil || r.sourceSub == nil || r.disposed || r.discarded || r.win.isAsyncUnavailable() {
		return
	}
	key, ok := evalResourceSource(r.sourceSub, d.source)
	if r.sourceSub.disposed || r.disposed || r.discarded || r.win.isAsyncUnavailable() {
		return
	}
	if initial && r.presetBeforeActivate {
		r.presetBeforeActivate = false
		if ok {
			d.hasKey = true
			d.lastKey = key
		} else {
			d.clearKey()
		}
		return
	}
	if !ok {
		d.clearKey()
		r.clearToIdle()
		return
	}
	if d.hasKey && equalWithKind(d.cmp, d.lastKey, key) {
		return
	}
	d.hasKey = true
	d.lastKey = key
	d.startFetch(key)
}

func (d *resourceKeyDriver[K, T]) refetch() {
	if !d.hasKey {
		return
	}
	d.startFetch(d.lastKey)
}

func (d *resourceKeyDriver[K, T]) startFetch(key K) {
	r := d.res
	w := r.win
	if w.isAsyncUnavailable() {
		return
	}
	r.cancelActiveRun()
	ctx, cancel := context.WithCancel(w.async.ensureCtx())
	run := &resourceRunBase{
		win:    w,
		ctx:    ctx,
		cancel: cancel,
	}
	run.onDrainProgress = func() {
		r.applyProgress(run)
	}
	r.activeRun = run
	nextPhase := ResourceLoading
	if r.snap.HasData {
		nextPhase = ResourceReloading
	}
	r.snap = ResourceSnapshot[T]{
		Phase:    nextPhase,
		Data:     r.snap.Data,
		HasData:  r.snap.HasData,
		Progress: -1,
	}
	w.async.pending.Add(1)
	go runFetchWorkerTyped(r, w, run, key, d.fetcher)
	r.src.notifyChanged()
}

// Resource manages declarative five-phase asynchronous data driven by a
// reactive key source. *Resource[T] implements ReadSource[ResourceSnapshot[T]].
type Resource[T any] struct {
	app                  *App
	win                  *Window
	snap                 ResourceSnapshot[T]
	src                  sourceCore
	driver               resourceDriver
	sourceSub            *resourceSourceSub
	activeRun            *resourceRunBase
	disposer             func(T)
	trackLivePtr         bool
	builtinKind          builtinHandleKind
	activated            bool
	presetBeforeActivate bool
	mutatingInPlace      bool
	disposed             bool
	discarded            bool
}

// NewResource creates a Resource[T] bound to scope (*InitContext or a mounted
// post-commit/event *Cx). Panics if scope, source, or fetcher is nil, if
// InitContext is sealed, or if called during forbidden frame phases.
//
// When created on *InitContext, NewResource binds the owning *App immediately
// (so Build write/Peek guards and Disposing guards are active before OnMount)
// while remaining in ResourceIdle with zero goroutines until Phase 4b activation.
// When created on an active mounted *Cx, it registers on the component scope
// and activates immediately (short-circuiting if the scope is already dead).
func NewResource[K comparable, T any](
	scope Scope,
	source func(rc ReadContext) (key K, ok bool),
	fetcher func(ctx ResourceContext, key K) (T, error),
	opts ...ResourceOption[T],
) *Resource[T] {
	ownerApp := validateScopeRegistration(scope, "NewResource")
	if source == nil {
		panic("core: NewResource requires a non-nil source function")
	}
	if fetcher == nil {
		panic("core: NewResource requires a non-nil fetcher function")
	}

	var cfg resourceConfig[T]
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	builtinKind, defaultDisposer := classifyBuiltinHandle[T]()
	disposer := cfg.disposer
	if !cfg.disposerSet {
		disposer = defaultDisposer
	}

	r := &Resource[T]{
		app:          ownerApp,
		src:          sourceCore{ownerApp: ownerApp},
		disposer:     disposer,
		trackLivePtr: typeMayBePointerOrInterface[T](),
		builtinKind:  builtinKind,
	}
	r.driver = &resourceKeyDriver[K, T]{
		res:     r,
		source:  source,
		fetcher: fetcher,
		cmp:     classifyCmpKind[K](),
	}

	if ic, ok := scope.(*InitContext); ok {
		ic.registerScopeResource(r)
		return r
	}
	if cx, ok := scope.(*Cx); ok {
		cx.registerScopeResource(r)
		if r.discarded || r.disposed {
			return r
		}
		if slot, isSlot := cx.scope.(*componentSlot); isSlot && !slot.mounted {
			return r
		}
		r.activate(cx)
		return r
	}
	scope.registerScopeResource(r)
	return r
}

func (r *Resource[T]) isNilSource() bool { return r == nil }

func (r *Resource[T]) isStableSource() {}

func (r *Resource[T]) readSource(fc FrameClock) ResourceSnapshot[T] { return r.Get(fc) }

func (r *Resource[T]) activate(cx *Cx) {
	if r == nil || r.activated || r.disposed || r.discarded {
		return
	}
	r.activated = true
	if cx == nil {
		return
	}
	if r.app == nil {
		app := cx.app
		if app == nil && cx.win != nil {
			app = cx.win.app
		}
		r.app = app
		r.src.ownerApp = app
	}
	if cx.win == nil {
		if r.app != nil {
			r.app.recordAppError(errNoWindowForResource)
		}
		return
	}
	r.win = cx.win
	if r.win.isAsyncUnavailable() {
		return
	}
	r.sourceSub = &resourceSourceSub{
		app: r.app,
		onDirty: func() {
			r.driver.reconcile(false)
		},
	}
	r.driver.reconcile(true)
}

func (r *Resource[T]) isRunStale(run *resourceRunBase) bool {
	return r.disposed || r.discarded || run == nil || r.activeRun != run
}

func (r *Resource[T]) tracksOwnedIdentity() bool {
	return r.disposer != nil && (r.trackLivePtr || r.builtinKind >= builtinHandleSlice)
}

func (r *Resource[T]) hasBuiltinContainerViolation(inFiles []FileHandle) bool {
	return hasDynamicIncomparableFileHandle(inFiles) ||
		hasDuplicateLiveFileHandle(inFiles) ||
		(r.snap.HasData && sharesLiveFileHandle(extractBuiltinFiles(r.snap.Data), inFiles))
}

func (r *Resource[T]) hasOwnedTransferViolation(incoming T) bool {
	if !r.tracksOwnedIdentity() {
		return false
	}
	if r.trackLivePtr && isUnsafePointerValue(incoming) {
		return true
	}
	if r.builtinKind >= builtinHandleSlice {
		return r.hasBuiltinContainerViolation(extractBuiltinFiles(incoming))
	}
	return r.snap.HasData && sameLiveNonZeroPointer(r.snap.Data, incoming)
}

func (r *Resource[T]) closeUnsharedFilesOnViolation(incoming []FileHandle) {
	var cur []FileHandle
	if r.snap.HasData {
		cur = extractBuiltinFiles(r.snap.Data)
	}
	unshared := unsharedIncomingFiles(cur, incoming)
	if len(unshared) == 0 {
		return
	}
	if r.app != nil {
		r.app.withPhase(phaseDisposing, func() {
			closeFilesIgnoredErr(unshared)
		})
		return
	}
	closeFilesIgnoredErr(unshared)
}

func (r *Resource[T]) checkOwnedTransfer(op string, incoming T) {
	if !r.tracksOwnedIdentity() {
		return
	}
	if r.trackLivePtr {
		rejectUnsafePointer(incoming)
	}
	if r.builtinKind >= builtinHandleSlice {
		inFiles := extractBuiltinFiles(incoming)
		if r.hasBuiltinContainerViolation(inFiles) {
			closePanic := callRecover(func() {
				r.closeUnsharedFilesOnViolation(inFiles)
			})
			panic(mergePanic(closePanic, resourceOwnershipError{op: op}))
		}
		return
	}
	if r.snap.HasData && sameLiveNonZeroPointer(r.snap.Data, incoming) {
		panic(resourceOwnershipError{op: op})
	}
}

func (r *Resource[T]) checkMethodWriteAllowed(op string) {
	if r.mutatingInPlace {
		panic(lifecyclePhaseError{op: op, phase: phaseMutatingInPlace.String()})
	}
	var p *framePipeline
	if r.win != nil {
		p = r.win.pipeline
	}
	checkWindowStateWriteAllowed(r.app, p, op)
}

func (r *Resource[T]) cancelActiveRun() {
	if r.activeRun == nil {
		return
	}
	run := r.activeRun
	r.activeRun = nil
	run.cancelAndClear()
}

func (r *Resource[T]) disposeValueUI(val T) {
	fn := r.disposer
	if fn == nil {
		return
	}
	if r.trackLivePtr {
		rejectUnsafePointer(val)
	}
	if r.app != nil {
		r.app.withPhase(phaseDisposing, func() {
			fn(val)
		})
		return
	}
	fn(val)
}

func (r *Resource[T]) disposeValueBackground(w *Window, val T) {
	fn := r.disposer
	if fn == nil {
		return
	}
	defer func() {
		rec := recover()
		if rec == nil {
			return
		}
		panicErr := fmt.Errorf("core: Resource WithDispose background panic: %v", rec)
		app := r.app
		if app == nil && w != nil {
			app = w.app
		}
		isHeadless := w != nil && w.headless
		writeFallback := func() {
			if !isHeadless {
				_, _ = fmt.Fprintln(app.stderrWriter(), "ambi:", panicErr)
			}
		}
		if app == nil {
			writeFallback()
			return
		}
		if !app.postBackgroundDiagnostic(func() {
			app.recordAppError(panicErr)
		}, writeFallback) {
			writeFallback()
		}
	}()
	if r.trackLivePtr {
		rejectUnsafePointer(val)
	}
	fn(val)
}

func (r *Resource[T]) isCleanIdle() bool {
	return r.snap.Phase == ResourceIdle && !r.snap.HasData && r.snap.Err == nil && r.snap.Progress == 0 && r.snap.Message == ""
}

func (r *Resource[T]) clearToIdle() {
	r.cancelActiveRun()
	if r.isCleanIdle() {
		return
	}
	tok := r.app.beginBatch()
	completed := false
	defer func() {
		r.app.endBatch(completed, tok)
	}()
	hadOld := r.snap.HasData
	oldVal := r.snap.Data
	r.snap = ResourceSnapshot[T]{Phase: ResourceIdle}
	r.src.notifyChanged()
	if hadOld {
		r.disposeValueUI(oldVal)
	}
	completed = true
}

func runFetchWorkerTyped[K comparable, T any](
	r *Resource[T],
	w *Window,
	run *resourceRunBase,
	key K,
	fetcher func(ctx ResourceContext, key K) (T, error),
) {
	var (
		val      T
		err      error
		panicked bool
		panicVal any
	)
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				panicked = true
				panicVal = rec
			}
		}()
		rc := ResourceContext{
			Context: run.ctx,
			app:     r.app,
			win:     w,
			run:     run,
		}
		val, err = fetcher(rc, key)
	}()

	run.finishWorker()

	if panicked {
		panicErr := fmt.Errorf("core: Resource fetcher panic: %v", panicVal)
		posted := r.app.postExternalForWindow(w, func() {
			defer run.releasePending()
			r.applyFetchError(run, panicErr, true)
		}, func() {
			run.releasePending()
		})
		if !posted {
			run.releasePending()
		}
		return
	}

	if err != nil {
		posted := r.app.postExternalForWindow(w, func() {
			defer run.releasePending()
			r.applyFetchError(run, err, false)
		}, func() {
			run.releasePending()
		})
		if !posted {
			run.releasePending()
		}
		return
	}

	posted := r.app.postExternalForWindow(w, func() {
		defer run.releasePending()
		r.applyFetchSuccess(run, val)
	}, func() {
		defer run.releasePending()
		r.disposeValueUI(val)
	})
	if !posted {
		defer run.releasePending()
		r.disposeValueBackground(w, val)
	}
}

func (r *Resource[T]) applyProgress(run *resourceRunBase) {
	p, msg, ok := run.takeProgressUI()
	if !ok || r.isRunStale(run) {
		return
	}
	if r.snap.Phase != ResourceLoading && r.snap.Phase != ResourceReloading {
		return
	}
	if r.snap.Progress == p && r.snap.Message == msg {
		return
	}
	r.snap.Progress = p
	r.snap.Message = msg
	r.src.notifyChanged()
}

func (r *Resource[T]) applyFetchError(run *resourceRunBase, err error, fromPanic bool) {
	if r.isRunStale(run) {
		return
	}
	tok := r.app.beginBatch()
	completed := false
	defer func() {
		r.app.endBatch(completed, tok)
	}()
	r.activeRun = nil
	r.snap = ResourceSnapshot[T]{
		Phase:   ResourceError,
		Data:    r.snap.Data,
		HasData: r.snap.HasData,
		Err:     err,
	}
	r.src.notifyChanged()
	if fromPanic && r.win != nil {
		r.win.reportWindowError(err)
	}
	completed = true
}

func (r *Resource[T]) settlePhaseOnOwnedTransferViolation() {
	r.activeRun = nil
	if r.snap.HasData {
		r.snap = ResourceSnapshot[T]{
			Phase:   ResourceReady,
			Data:    r.snap.Data,
			HasData: true,
		}
	} else {
		r.snap = ResourceSnapshot[T]{Phase: ResourceIdle}
	}
	r.src.notifyChanged()
}

func (r *Resource[T]) applyFetchSuccess(run *resourceRunBase, val T) {
	if r.isRunStale(run) {
		r.checkOwnedTransfer("Resource.fetch", val)
		r.disposeValueUI(val)
		return
	}
	tok := r.app.beginBatch()
	completed := false
	defer func() {
		r.app.endBatch(completed, tok)
	}()
	if r.hasOwnedTransferViolation(val) {
		r.settlePhaseOnOwnedTransferViolation()
		r.checkOwnedTransfer("Resource.fetch", val)
	}
	r.activeRun = nil
	hadOld := r.snap.HasData
	oldVal := r.snap.Data
	r.snap = ResourceSnapshot[T]{
		Phase:   ResourceReady,
		Data:    val,
		HasData: true,
	}
	r.src.notifyChanged()
	if hadOld {
		r.disposeValueUI(oldVal)
	}
	completed = true
}

// Get returns the current snapshot and subscribes rc when rc tracks reads.
// Under VerifyReadOnly, Get returns the current snapshot without side effects.
// Panics with a lifecycle phase error during Disposing. Passing nil performs
// an untracked UI-thread read subject to Peek phase checks.
func (r *Resource[T]) Get(rc ReadContext) ResourceSnapshot[T] {
	if r == nil {
		return ResourceSnapshot[T]{}
	}
	readSourceDep(rc, &r.src, "Resource.Get")
	return r.snap
}

// Peek returns the current snapshot without subscribing.
// Forbidden during Build, Computed, and Disposing phases.
func (r *Resource[T]) Peek() ResourceSnapshot[T] {
	if r == nil {
		return ResourceSnapshot[T]{}
	}
	checkPeekAllowed(r.src.ownerApp, "Resource.Peek")
	return r.snap
}

// Refetch cancels any active fetch and re-runs fetcher with the latest valid
// key (entering ResourceReloading if HasData, else ResourceLoading).
// No-op when r is nil, disposed, discarded, not yet activated, has no valid key,
// or the window/App is closed. Panics in forbidden phases or inside MutateInPlace.
func (r *Resource[T]) Refetch() {
	if r == nil {
		return
	}
	r.checkMethodWriteAllowed("Resource.Refetch")
	if r.disposed || r.discarded || !r.activated || r.win == nil || r.win.isAsyncUnavailable() {
		return
	}
	tok := pushActiveUIApp(r.app)
	defer popActiveUIApp(tok)
	r.driver.refetch()
}

// Cancel cancels the currently active fetch run, transitioning ResourceReloading
// back to ResourceReady (preserving Data) and ResourceLoading back to
// ResourceIdle (preserving lastKey so Refetch can retry). Strictly a no-op when
// no fetch is active (including ResourceIdle, ResourceReady, and ResourceError).
// Panics in forbidden phases or inside MutateInPlace.
func (r *Resource[T]) Cancel() {
	if r == nil {
		return
	}
	r.checkMethodWriteAllowed("Resource.Cancel")
	if r.disposed || r.discarded || r.activeRun == nil {
		return
	}
	tok := pushActiveUIApp(r.app)
	defer popActiveUIApp(tok)
	r.cancelActiveRun()
	if r.snap.HasData {
		r.snap = ResourceSnapshot[T]{
			Phase:   ResourceReady,
			Data:    r.snap.Data,
			HasData: true,
		}
	} else {
		r.snap = ResourceSnapshot[T]{Phase: ResourceIdle}
	}
	r.src.notifyChanged()
}

func (r *Resource[T]) isUnavailableForMutation() bool {
	return (r.win != nil && r.win.isAsyncUnavailable()) || (r.app != nil && !r.app.isAlive())
}

// Mutate cancels any active fetch, commits v as ResourceReady, and unconditionally
// disposes the previous value if HasData was true and WithDispose is registered.
// Under WithDispose, passing the same live non-zero-sized pointer as the current
// Data panics Fail-Fast without invoking WithDispose (use MutateInPlace instead).
// If r is already disposed or discarded, Mutate immediately disposes v.
// Panics in forbidden phases or inside MutateInPlace.
func (r *Resource[T]) Mutate(v T) {
	if r == nil {
		return
	}
	r.checkMethodWriteAllowed("Resource.Mutate")
	if r.disposed || r.discarded {
		r.disposeValueUI(v)
		return
	}
	r.checkOwnedTransfer("Resource.Mutate", v)
	if r.isUnavailableForMutation() {
		r.disposeValueUI(v)
		return
	}
	tok := r.app.beginBatch()
	completed := false
	defer func() {
		r.app.endBatch(completed, tok)
	}()
	r.cancelActiveRun()
	hadOld := r.snap.HasData
	oldVal := r.snap.Data
	r.snap = ResourceSnapshot[T]{
		Phase:   ResourceReady,
		Data:    v,
		HasData: true,
	}
	if !r.activated {
		r.presetBeforeActivate = true
	}
	r.src.notifyChanged()
	if hadOld {
		r.disposeValueUI(oldVal)
	}
	completed = true
}

// MutateInPlace cancels any active fetch, exits Reloading/Error to ResourceReady,
// and edits the stored value in place without invoking WithDispose.
//
// Under WithDispose, fn MUST edit the existing value in place and MUST NOT
// replace the top-level non-zero pointer identity (including pointers wrapped
// in interfaces) or overwrite fields holding owned OS handles (use Mutate to
// transfer a new owned value). D4469 enforces top-level non-zero pointer
// identity (including interface-wrapped pointers) and rejects unsafe.Pointer:
// violations restore the original Data and panic Fail-Fast with an uncatchable
// ownership error. Even if fn panics, the guard clears and subscribers are
// notified safely in Ready state (never leaving Reloading with no active run).
// Panics if fn is nil, during forbidden phases, or if called reentrantly inside
// MutateInPlace. No-op when r is nil, disposed, discarded, or !HasData.
func (r *Resource[T]) MutateInPlace(fn func(*T)) {
	if fn == nil {
		panic("core: Resource.MutateInPlace requires a non-nil function")
	}
	if r == nil {
		return
	}
	r.checkMethodWriteAllowed("Resource.MutateInPlace")
	if r.disposed || r.discarded || !r.snap.HasData {
		return
	}
	if r.isUnavailableForMutation() {
		return
	}
	tok := r.app.beginBatch()
	completed := false
	defer func() {
		r.app.endBatch(completed, tok)
	}()
	r.cancelActiveRun()
	r.snap = ResourceSnapshot[T]{
		Phase:   ResourceReady,
		Data:    r.snap.Data,
		HasData: true,
	}
	if !r.activated {
		r.presetBeforeActivate = true
	}
	trackOwned := r.tracksOwnedIdentity()
	var origData T
	var origFiles []FileHandle
	if trackOwned {
		origData = r.snap.Data
		if r.builtinKind >= builtinHandleSlice {
			origFiles = slices.Clone(extractBuiltinFiles(r.snap.Data))
		}
	}
	var ownershipViolation any
	r.mutatingInPlace = true
	fnPanic := callRecover(func() {
		defer func() {
			if trackOwned {
				if r.builtinKind >= builtinHandleSlice {
					if builtinFilesIdentityChanged(origFiles, extractBuiltinFiles(r.snap.Data)) {
						r.snap.Data = restoreBuiltinFiles(origData, origFiles)
						ownershipViolation = resourceOwnershipError{op: "Resource.MutateInPlace"}
					}
				} else if isUnsafe, changed := topLevelOwnedIdentityChanged(origData, r.snap.Data); changed {
					r.snap.Data = origData
					ownershipViolation = resourceOwnershipError{
						op:            "Resource.MutateInPlace",
						unsafePointer: isUnsafe,
					}
				}
			}
			r.mutatingInPlace = false
			r.src.notifyChanged()
		}()
		r.app.withPhase(phaseMutatingInPlace, func() {
			fn(&r.snap.Data)
		})
	})
	if finalPanic := mergePanic(fnPanic, ownershipViolation); finalPanic != nil {
		panic(finalPanic)
	}
	completed = true
}

func (r *Resource[T]) dispose() {
	if r == nil || r.disposed {
		return
	}
	r.disposed = true
	if r.sourceSub != nil {
		r.sourceSub.dispose()
	}
	r.cancelActiveRun()
	if r.driver != nil {
		r.driver.clearKey()
	}
	hadOld := r.snap.HasData
	oldVal := r.snap.Data
	changed := !r.isCleanIdle()
	r.snap = ResourceSnapshot[T]{Phase: ResourceIdle}
	if changed {
		r.src.notifyChanged()
	}
	if hadOld {
		r.disposeValueUI(oldVal)
	}
}

func (r *Resource[T]) discard() {
	if r == nil || r.discarded || r.disposed {
		return
	}
	r.discarded = true
	if r.sourceSub != nil {
		r.sourceSub.dispose()
	}
	r.cancelActiveRun()
	if r.driver != nil {
		r.driver.clearKey()
	}
	hadOld := r.snap.HasData
	oldVal := r.snap.Data
	r.snap = ResourceSnapshot[T]{Phase: ResourceIdle}
	if hadOld {
		r.disposeValueUI(oldVal)
	}
}

var (
	_ context.Context                   = ResourceContext{}
	_ ReadSource[ResourceSnapshot[int]] = (*Resource[int])(nil)
	_ Source[ResourceSnapshot[int]]     = (*Resource[int])(nil)
	_ scopedLifecycle                   = (*Resource[int])(nil)
	_ discardableLifecycle              = (*Resource[int])(nil)
	_ pendingReaction                   = (*resourceSourceSub)(nil)
)
