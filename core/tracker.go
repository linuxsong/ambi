package core

// ReadTracker accumulates reactive dependencies across incremental callback invocations
// without dropping existing edges on delete-only splices.
type ReadTracker struct {
	ownerApp       *App
	version        uint64
	lastNotifyPass uint64
	subs           subList
	state          computedState
	active         bool
	evaluating     bool
	deps           []depRecord
	depIndex       map[depNode]int
}

// NewReadTracker creates an empty ReadTracker.
func NewReadTracker() *ReadTracker {
	return &ReadTracker{}
}

func (t *ReadTracker) depOwner() *App { return t.ownerApp }

func (t *ReadTracker) depValidateOwner(app *App, op string, seen map[depNode]struct{}) {
	if _, ok := seen[t]; ok {
		return
	}
	seen[t] = struct{}{}
	checkOwnerMatch(t.ownerApp, app, op)
	for _, rec := range t.deps {
		rec.dep.depValidateOwner(app, op, seen)
	}
}

func (t *ReadTracker) depAssignOwner(app *App, seen map[depNode]struct{}) {
	if _, ok := seen[t]; ok {
		return
	}
	seen[t] = struct{}{}
	if t.ownerApp == nil {
		t.ownerApp = app
	}
	for _, rec := range t.deps {
		rec.dep.depAssignOwner(app, seen)
	}
}

func (t *ReadTracker) depBind(app *App, op string) {
	if app == nil {
		return
	}
	if t.ownerApp == app {
		app.checkUIThread(op)
		return
	}
	if t.ownerApp != nil {
		checkOwnerMatch(t.ownerApp, app, op)
		return
	}
	app.checkUIThread(op)
	seen := make(map[depNode]struct{})
	t.depValidateOwner(app, op, seen)
	clear(seen)
	t.depAssignOwner(app, seen)
}

func (t *ReadTracker) depVersion() uint64 { return t.version }

func (t *ReadTracker) depIsStale() bool { return t.state != computedClean }

func (t *ReadTracker) depPull(sink *notifyPass) { t.pull(sink) }

func (t *ReadTracker) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	if vrc.checks == nil {
		vrc.checks = make(map[depNode]any)
	}
	if cached, ok := vrc.checks[t]; ok {
		if cached == verifyInProgressSentinel {
			panic("core: cycle detected in ReadTracker evaluation")
		}
		if ver, ok := cached.(uint64); ok {
			return ver
		}
	}
	vrc.checks[t] = verifyInProgressSentinel
	defer func() {
		if vrc.checks[t] == verifyInProgressSentinel {
			delete(vrc.checks, t)
		}
	}()
	ver := t.version
	for _, rec := range t.deps {
		if rec.dep.depPeekVersionReadOnly(vrc) != rec.version {
			ver = t.version + 1
			break
		}
	}
	vrc.checks[t] = ver
	return ver
}

func (t *ReadTracker) depSubscribe(sub subscriber) {
	wasEmpty := t.subs.len() == 0
	t.subs.add(sub)
	if wasEmpty && t.subs.len() == 1 {
		t.activate()
	}
}

func (t *ReadTracker) depUnsubscribe(sub subscriber) {
	wasNonEmpty := t.subs.len() > 0
	t.subs.remove(sub)
	if wasNonEmpty && t.subs.len() == 0 {
		t.deactivate()
	}
}

func (t *ReadTracker) activate() {
	if t.active {
		return
	}
	t.active = true
	for _, rec := range t.deps {
		rec.dep.depSubscribe(t)
		if (rec.dep.depVersion() != rec.version || rec.dep.depIsStale()) && t.state == computedClean {
			t.state = computedCheck
		}
	}
}

func (t *ReadTracker) deactivate() {
	if !t.active {
		return
	}
	t.active = false
	for _, rec := range t.deps {
		rec.dep.depUnsubscribe(t)
	}
}

func (t *ReadTracker) onInvalidate(pass *notifyPass, dirty bool) {
	prev := t.state
	if dirty {
		t.state = computedDirty
	} else if prev == computedClean {
		t.state = computedCheck
	}
	if pass.id != 0 && t.lastNotifyPass == pass.id && (prev == computedDirty || (!dirty && prev == computedCheck)) {
		return
	}
	t.lastNotifyPass = pass.id
	t.subs.notify(pass, false)
}

func (t *ReadTracker) pull(sink *notifyPass) {
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	if t.state == computedClean && t.active {
		return
	}
	t.evaluating = true
	defer func() { t.evaluating = false }()
	for i := range t.deps {
		t.deps[i].dep.depPull(sink)
	}
	changed := false
	for i := range t.deps {
		curVer := t.deps[i].dep.depVersion()
		if curVer != t.deps[i].version {
			t.deps[i].version = curVer
			changed = true
		}
	}
	if changed {
		t.version++
	}
	t.state = computedClean
}

// Track runs fn under a child ReadContext inheriting parent's ownerApp and verifyReadOnly
// mode (pushing phaseComputed via defer when bound to an App) and unions any observed
// reactive dependencies into the tracker without clearing prior edges.
func (t *ReadTracker) Track(parent ReadContext, fn func(rc ReadContext)) {
	if t == nil || fn == nil {
		return
	}
	app, vrc, track, isNil := inspectReadContext(parent)
	peekOp := ""
	if isNil {
		peekOp = "ReadTracker.Track"
		checkPeekAllowed(t.ownerApp, peekOp)
	}
	targetApp := app
	if targetApp == nil {
		targetApp = t.ownerApp
	}
	if targetApp == nil && len(t.deps) > 0 {
		if roApp := findVerifyReadOnlyApp(t.deps, nil); roApp != nil {
			targetApp = roApp
		}
	}
	readOnly := vrc != nil || (targetApp != nil && targetApp.isVerifyReadOnly())
	if readOnly && vrc == nil {
		vrc = targetApp.verifyCtxForReadOnly()
	}
	if !readOnly && track && app != nil {
		t.depBind(app, "ReadTracker.Track")
	} else {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Track")
	}
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	t.evaluating = true
	var prevPhase framePhase
	var prevVRC *verifyReadContext
	if targetApp != nil {
		prevPhase = targetApp.phase
		prevVRC = targetApp.verifyCtx
		if readOnly {
			targetApp.verifyCtx = vrc
		} else {
			targetApp.phase = phaseComputed
		}
	}
	var localSink notifyPass
	parentCC, hasParentCC := parent.(*computedContext)
	sink := &localSink
	if hasParentCC {
		sink = parentCC.sink
		if peekOp == "" {
			peekOp = parentCC.peekOp
		}
	}
	defer func() {
		t.evaluating = false
		if targetApp != nil {
			targetApp.phase = prevPhase
			targetApp.verifyCtx = prevVRC
		}
		if !hasParentCC && localSink.hasPending() {
			localSink.flush()
		}
	}()
	ctx := computedContext{app: targetApp, readOnly: readOnly, verifyCtx: vrc, sink: sink, peekOp: peekOp}
	defer ctx.restorePhase()
	fn(&ctx)
	if ctx.readOnly {
		if hasParentCC && !readOnly {
			parentCC.enterVerifyReadOnly(ctx.verifyCtx)
		}
		return
	}
	if ctx.capturedApp != nil {
		validateAndBindWithDeps(t, ctx.recorder.reads, ctx.capturedApp, "ReadTracker.Track")
	}
	t.mergeDeps(ctx.recorder.reads)
}

func (t *ReadTracker) mergeDeps(observed []depRecord) {
	for _, rec := range observed {
		if t.hasDep(rec.dep) {
			continue
		}
		if t.depIndex == nil && len(t.deps) >= linearDepCap {
			t.depIndex = make(map[depNode]int, linearDepCap*2)
			for i, existing := range t.deps {
				t.depIndex[existing.dep] = i
			}
		}
		if t.depIndex != nil {
			t.depIndex[rec.dep] = len(t.deps)
		}
		t.deps = append(t.deps, rec)
		if t.active {
			rec.dep.depSubscribe(t)
		}
	}
}

func (t *ReadTracker) hasDep(target depNode) bool {
	if t.depIndex != nil {
		_, ok := t.depIndex[target]
		return ok
	}
	for _, rec := range t.deps {
		if rec.dep == target {
			return true
		}
	}
	return false
}

// Reset clears all accumulated upstream dependencies (unsubscribing them if active)
// and resets dirty state without resetting version or clearing downstream subscribers.
func (t *ReadTracker) Reset() {
	if t == nil {
		return
	}
	if t.ownerApp != nil {
		t.ownerApp.checkUIThread("ReadTracker.Reset")
	}
	if t.active {
		for _, rec := range t.deps {
			rec.dep.depUnsubscribe(t)
		}
	}
	clear(t.deps)
	t.deps = t.deps[:0]
	t.depIndex = nil
	t.state = computedClean
}

// Version subscribes rc to the tracker and returns its monotonic version, which advances
// only when at least one tracked dependency genuinely changes value.
// Safe and side-effect-free under verifyReadContext.
func (t *ReadTracker) Version(rc ReadContext) uint64 {
	if t == nil {
		return 0
	}
	app, vrc, track, isNil := inspectReadContext(rc)
	if isNil {
		checkPeekAllowed(t.ownerApp, "ReadTracker.Version(nil)")
		if t.ownerApp != nil && t.ownerApp.isVerifyReadOnly() {
			return t.depPeekVersionReadOnly(t.ownerApp.verifyCtxForReadOnly())
		}
		if t.ownerApp == nil && len(t.deps) > 0 {
			if roApp := findVerifyReadOnlyApp(t.deps, nil); roApp != nil {
				return t.depPeekVersionReadOnly(roApp.verifyCtxForReadOnly())
			}
		}
		var localSink notifyPass
		t.pull(&localSink)
		if localSink.hasPending() {
			localSink.flush()
		}
		return t.version
	}
	if vrc != nil {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Version")
		return t.depPeekVersionReadOnly(vrc)
	}
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if t.ownerApp != nil {
			cc.captureApp(t.ownerApp, "ReadTracker.Version")
		}
		if cc.readOnly {
			return t.depPeekVersionReadOnly(cc.verifyCtx)
		}
		if t.ownerApp == nil && len(t.deps) > 0 {
			if roApp := findVerifyReadOnlyApp(t.deps, nil); roApp != nil {
				cc.enterVerifyReadOnly(roApp.verifyCtxForReadOnly())
				return t.depPeekVersionReadOnly(cc.verifyCtx)
			}
		}
		t.pull(cc.sink)
		if t.ownerApp != nil {
			cc.captureApp(t.ownerApp, "ReadTracker.Version")
			if cc.readOnly {
				return t.depPeekVersionReadOnly(cc.verifyCtx)
			}
		}
		cc.recordRead(t)
		return t.version
	}
	if track && app != nil {
		t.depBind(app, "ReadTracker.Version")
	} else {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Version")
	}
	if cc, ok := rc.(*computedContext); ok {
		t.pull(cc.sink)
		cc.recordRead(t)
		return t.version
	}
	var localSink notifyPass
	t.pull(&localSink)
	if localSink.hasPending() {
		localSink.flush()
	}
	if track {
		rc.recordRead(t)
	}
	return t.version
}
