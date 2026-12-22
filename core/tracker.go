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

func (t *ReadTracker) depCollectApp(found **App, op string, seen *map[depNode]struct{}) {
	if *seen == nil {
		*seen = make(map[depNode]struct{})
	}
	if _, ok := (*seen)[t]; ok {
		return
	}
	(*seen)[t] = struct{}{}
	if t.ownerApp != nil {
		if *found != nil && *found != t.ownerApp {
			panic(lifecyclePhaseError{op: op, phase: "cross-app access"})
		}
		*found = t.ownerApp
	}
	for _, rec := range t.deps {
		rec.dep.depCollectApp(found, op, seen)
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

func (t *ReadTracker) depPull(sink *notifyPass, peekOp string, expectedApp *App) *verifyReadContext {
	return t.pull(sink, peekOp, expectedApp)
}

func (t *ReadTracker) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	return t.peekVersionReadOnlyWithApp(vrc, nil)
}

func (t *ReadTracker) peekVersionReadOnlyWithApp(vrc *verifyReadContext, expectedApp *App) uint64 {
	var vrcApp *App
	if vrc != nil {
		vrcApp = vrc.app
	}
	if vrcApp == nil {
		vrcApp = expectedApp
	}
	resolved := checkGraphOwner(t.ownerApp, t.deps, vrcApp, "ReadTracker")
	if vrc != nil && vrc.app == nil && resolved != nil {
		prev := vrc.app
		vrc.app = resolved
		defer func() { vrc.app = prev }()
	}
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

func (t *ReadTracker) pull(sink *notifyPass, peekOp string, expectedApp *App) *verifyReadContext {
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	resolved, nextPeekOp, roVrc := resolvePullApp(t.ownerApp, t.deps, expectedApp, peekOp, "ReadTracker")
	if roVrc != nil {
		return roVrc
	}
	if resolved != nil {
		expectedApp = resolved
		peekOp = nextPeekOp
	}
	if t.ownerApp != nil && t.state == computedClean && t.active && !hasPendingSelectors(t.ownerApp, sink) {
		return nil
	}
	t.evaluating = true
	defer func() { t.evaluating = false }()
	for i := range t.deps {
		if roVrc := t.deps[i].dep.depPull(sink, peekOp, expectedApp); roVrc != nil {
			return roVrc
		}
		if depApp := depEdgeApp(t.deps[i].dep, "ReadTracker"); depApp != nil {
			checkOwnerMatch(depApp, expectedApp, "ReadTracker")
			expectedApp = depApp
			if peekOp != "" {
				checkPeekAllowed(expectedApp, peekOp)
				peekOp = ""
			}
			if expectedApp.isVerifyReadOnly() {
				return expectedApp.verifyCtxForReadOnly()
			}
		}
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
	return nil
}

func (t *ReadTracker) pullWithLocalSink(peekOp string) *verifyReadContext {
	var localSink notifyPass
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	roVrc := t.pull(&localSink, peekOp, nil)
	completed = true
	return roVrc
}

// Track runs fn under a child ReadContext inheriting parent's ownerApp and verifyReadOnly
// mode (pushing phaseComputed via defer when bound to an App) and unions any observed
// reactive dependencies into the tracker without clearing prior edges.
func (t *ReadTracker) Track(parent ReadContext, fn func(rc ReadContext)) {
	if t == nil || fn == nil {
		return
	}
	parentCC, hasParentCC := parent.(*computedContext)
	if parentCC == nil {
		hasParentCC = false
	}
	if hasParentCC && parentCC.app == nil && !parentCC.readOnly {
		t.trackFromUnboundComputed(parentCC, fn)
		return
	}
	app, vrc, track, isNil := inspectReadContext(parent)
	peekOp := ""
	if isNil {
		peekOp = "ReadTracker.Track"
	}
	targetApp := checkGraphOwner(t.ownerApp, t.deps, app, "ReadTracker.Track")
	readOnly := vrc != nil || (targetApp != nil && targetApp.isVerifyReadOnly())
	if readOnly && vrc == nil {
		vrc = targetApp.verifyCtxForReadOnly()
	}
	if !readOnly && track && app != nil {
		t.depBind(app, "ReadTracker.Track")
	}
	if hasParentCC && !readOnly && peekOp == "" {
		peekOp = parentCC.peekOp
	}
	if targetApp != nil && peekOp != "" {
		checkPeekAllowed(targetApp, peekOp)
		peekOp = ""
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
		}
		targetApp.phase = phaseComputed
	}
	var localSink notifyPass
	sink := &localSink
	if hasParentCC {
		sink = parentCC.sink
	}
	ctx := computedContext{app: targetApp, expectedApp: targetApp, readOnly: readOnly, verifyCtx: vrc, sink: sink, peekOp: peekOp}
	completed := false
	defer func() {
		ctx.restorePhase()
		t.evaluating = false
		if targetApp != nil {
			targetApp.phase = prevPhase
			targetApp.verifyCtx = prevVRC
		}
		if !hasParentCC && localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	fn(&ctx)
	if ctx.readOnly {
		if hasParentCC && !parentCC.readOnly {
			ctx.restorePhase()
			parentCC.enterVerifyReadOnly(ctx.verifyCtx)
		}
		completed = true
		return
	}
	if ctx.capturedApp != nil {
		validateAndBindWithDeps(t, ctx.recorder.reads, ctx.capturedApp, "ReadTracker.Track")
	}
	t.mergeDeps(ctx.recorder.reads)
	completed = true
}

func (t *ReadTracker) trackFromUnboundComputed(parentCC *computedContext, fn func(rc ReadContext)) {
	if t.ownerApp != nil {
		checkOwnerMatch(parentCC.constraintApp(), t.ownerApp, "ReadTracker.Track")
		parentCC.captureApp(t.ownerApp, "ReadTracker.Track")
	} else if len(t.deps) > 0 {
		if foundApp := collectGraphApp(t.deps, "ReadTracker.Track"); foundApp != nil {
			parentCC.captureApp(foundApp, "ReadTracker.Track")
		}
	}
	app, vrc, _, _ := inspectReadContext(parentCC)
	readOnly := vrc != nil || (app != nil && app.isVerifyReadOnly())
	if readOnly && vrc == nil {
		vrc = app.verifyCtxForReadOnly()
	}
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	t.evaluating = true
	var prevPhase framePhase
	var prevVRC *verifyReadContext
	if app != nil {
		prevPhase = app.phase
		prevVRC = app.verifyCtx
		if readOnly {
			app.verifyCtx = vrc
		}
		app.phase = phaseComputed
	}
	ctx := computedContext{
		app:         nil,
		expectedApp: parentCC.constraintApp(),
		readOnly:    readOnly,
		verifyCtx:   vrc,
		sink:        parentCC.sink,
		peekOp:      parentCC.peekOp,
	}
	defer func() {
		ctx.restorePhase()
		t.evaluating = false
		if app != nil {
			app.phase = prevPhase
			app.verifyCtx = prevVRC
		}
	}()
	fn(&ctx)
	if ctx.readOnly {
		if !parentCC.readOnly {
			ctx.restorePhase()
			parentCC.enterVerifyReadOnly(ctx.verifyCtx)
		}
		return
	}
	if ctx.capturedApp != nil {
		ctx.restorePhase()
		parentCC.captureApp(ctx.capturedApp, "ReadTracker.Track")
		if parentCC.readOnly {
			return
		}
		validateAndBindWithDeps(t, ctx.recorder.reads, ctx.capturedApp, "ReadTracker.Track")
	} else if app != nil && len(ctx.recorder.reads) > 0 {
		validateAndBindWithDeps(t, ctx.recorder.reads, app, "ReadTracker.Track")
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
	if t.evaluating {
		panic("core: cannot Reset ReadTracker during evaluation")
	}
	owner := t.ownerApp
	if owner == nil && len(t.deps) > 0 {
		owner = collectGraphApp(t.deps, "ReadTracker.Reset")
	}
	if owner != nil {
		owner.checkUIThread("ReadTracker.Reset")
		if owner.isVerifyReadOnly() {
			panic(lifecyclePhaseError{op: "ReadTracker.Reset", phase: phaseVerifyReadOnly.String()})
		}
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
		resolved, _, roVrc := resolvePullApp(t.ownerApp, t.deps, nil, "ReadTracker.Version(nil)", "ReadTracker.Version(nil)")
		if roVrc != nil {
			return t.peekVersionReadOnlyWithApp(roVrc, resolved)
		}
		if roVrc := t.pullWithLocalSink("ReadTracker.Version(nil)"); roVrc != nil {
			return t.peekVersionReadOnlyWithApp(roVrc, resolved)
		}
		return t.version
	}
	if vrc != nil {
		resolved := checkGraphOwner(t.ownerApp, t.deps, app, "ReadTracker.Version")
		if cc, ok := rc.(*computedContext); ok && cc.constraintApp() == nil && resolved != nil {
			cc.capturedApp = resolved
		}
		return t.peekVersionReadOnlyWithApp(vrc, resolved)
	}
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		if t.ownerApp != nil {
			cc.captureApp(t.ownerApp, "ReadTracker.Version")
		} else if len(t.deps) > 0 {
			if foundApp := collectGraphApp(t.deps, "ReadTracker.Version"); foundApp != nil {
				cc.captureApp(foundApp, "ReadTracker.Version")
			}
		}
		if cc.readOnly {
			return t.peekVersionReadOnlyWithApp(cc.verifyCtx, cc.constraintApp())
		}
		if roVrc := t.pull(cc.sink, cc.peekOp, cc.constraintApp()); roVrc != nil {
			cc.enterVerifyReadOnly(roVrc)
			return t.peekVersionReadOnlyWithApp(cc.verifyCtx, cc.constraintApp())
		}
		if t.ownerApp != nil {
			cc.captureApp(t.ownerApp, "ReadTracker.Version")
		} else if len(t.deps) > 0 {
			if foundApp := collectGraphApp(t.deps, "ReadTracker.Version"); foundApp != nil {
				cc.captureApp(foundApp, "ReadTracker.Version")
			}
		}
		if cc.readOnly {
			return t.peekVersionReadOnlyWithApp(cc.verifyCtx, cc.constraintApp())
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
		if roVrc := t.pull(cc.sink, cc.peekOp, cc.constraintApp()); roVrc != nil {
			cc.enterVerifyReadOnly(roVrc)
			return t.depPeekVersionReadOnly(cc.verifyCtx)
		}
		cc.recordRead(t)
		return t.version
	}
	if roVrc := t.pullWithLocalSink(""); roVrc != nil {
		return t.depPeekVersionReadOnly(roVrc)
	}
	if track {
		rc.recordRead(t)
	}
	return t.version
}
