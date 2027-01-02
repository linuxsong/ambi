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
		if tx := app.activeTx(); tx != nil {
			tx.recordTrackerState(t)
		}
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

func (t *ReadTracker) depHasDrift(seen *map[depNode]struct{}, walkActive bool) bool {
	if t.depIsStale() {
		return true
	}
	if *seen == nil {
		*seen = make(map[depNode]struct{})
	}
	if _, ok := (*seen)[t]; ok {
		return false
	}
	(*seen)[t] = struct{}{}
	if !t.active || walkActive {
		return depsHaveDrift(t.deps, seen, walkActive)
	}
	return false
}

func (t *ReadTracker) depPull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
	t.pull(sink, peekOp, expectedApp, parent)
}

func (t *ReadTracker) depPeekVersionReadOnly(vrc *verifyReadContext) uint64 {
	vrcApp := requireVerifyReadApp(vrc)
	_ = checkGraphOwner(t.ownerApp, t.deps, vrcApp, "ReadTracker.Version")
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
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
	t.evaluating = true
	defer func() {
		t.evaluating = false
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
	if pass != nil && pass.unwindRollback {
		prev := t.state
		if prev == computedClean {
			t.state = computedCheck
		}
		if pass.id != 0 && t.lastNotifyPass == pass.id && prev != computedClean {
			return
		}
		t.lastNotifyPass = pass.id
		t.subs.notify(pass, false)
		return
	}
	if tx := t.ownerApp.activeTx(); tx != nil {
		tx.recordTrackerState(t)
	}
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

func (t *ReadTracker) pull(sink *notifyPass, peekOp string, expectedApp *App, parent *computedContext) {
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	checkWritablePhaseApp(t.ownerApp, expectedApp, "ReadTracker")
	resolved, nextPeekOp := resolvePullApp(t.ownerApp, t.deps, expectedApp, peekOp, "ReadTracker", parent)
	if resolved != nil {
		expectedApp = resolved
		peekOp = nextPeekOp
	}
	if t.ownerApp != nil && t.state == computedClean && t.active && !hasPendingSelectors(t.ownerApp, sink) {
		return
	}
	t.evaluating = true
	defer func() { t.evaluating = false }()
	childPeek := peekOp
	if parent != nil {
		childPeek = ""
	}
	for i := range t.deps {
		t.deps[i].dep.depPull(sink, childPeek, expectedApp, parent)
		if depApp := depEdgeApp(t.deps[i].dep, "ReadTracker"); depApp != nil {
			checkOwnerMatch(depApp, expectedApp, "ReadTracker")
			expectedApp = depApp
			if parent != nil {
				parent.captureApp(depApp, "ReadTracker")
				peekOp = ""
				childPeek = ""
			} else if peekOp != "" {
				checkPeekAllowed(expectedApp, peekOp)
				peekOp = ""
				childPeek = ""
			}
			if expectedApp.isVerifyReadOnly() {
				panic(lifecyclePhaseError{op: "ReadTracker", phase: phaseVerifyReadOnly.String()})
			}
		}
	}
	changed := false
	for i := range t.deps {
		if t.deps[i].dep.depVersion() != t.deps[i].version {
			changed = true
			break
		}
	}
	if changed || t.state != computedClean {
		txApp := t.ownerApp
		if txApp == nil {
			txApp = expectedApp
		}
		if tx := activeTxForApp(txApp); tx != nil {
			tx.recordTrackerPull(t)
		}
		if changed {
			for i := range t.deps {
				t.deps[i].version = t.deps[i].dep.depVersion()
			}
			t.version++
		}
		t.state = computedClean
	}
}

func (t *ReadTracker) pullWithLocalSink(peekOp string) {
	var localSink notifyPass
	completed := false
	defer func() {
		if localSink.hasPending() {
			localSink.finishOnExit(completed)
		}
	}()
	t.pull(&localSink, peekOp, nil, nil)
	completed = true
}

type trackerCallPlan struct {
	parentCC     *computedContext
	hasParentCC  bool
	app          *App
	track        bool
	deferredBind bool
	oldDepApp    *App
	targetApp    *App
	readOnly     bool
	vrc          *verifyReadContext
	peekOp       string
}

func resolveTrackerReadOnlyVRC(expired bool, vrc *verifyReadContext, targetApp *App) (readOnly bool, outVRC *verifyReadContext) {
	if vrc != nil {
		return true, vrc
	}
	if targetApp != nil && (expired || targetApp.isVerifyReadOnly()) {
		return true, resolveExpiredAppVRC(targetApp)
	}
	return false, nil
}

func (t *ReadTracker) prepareCall(parent ReadContext, op string, captureOldDeps bool) trackerCallPlan {
	checkReadAllowed(parent, op)
	checkNotDisposing(t.ownerApp, op)
	parentCC, hasParentCC := parent.(*computedContext)
	if parentCC == nil {
		hasParentCC = false
	}
	app, vrc, track, isNil, expired := inspectReadContext(parent)
	deferredBind := hasParentCC && parentCC.app == nil && vrc == nil && !parentCC.isReadOnly()
	if deferredBind {
		if captureOldDeps {
			captureNodeApp(parentCC, t.ownerApp, t.deps, op)
			app, vrc, _, _, _ = inspectReadContext(parentCC)
		} else if t.ownerApp != nil {
			parentCC.captureApp(t.ownerApp, op)
			app, vrc, _, _, _ = inspectReadContext(parentCC)
		}
	}
	parentApp := app
	if deferredBind {
		if cApp := parentCC.constraintApp(); cApp != nil {
			parentApp = cApp
		}
	}
	if parentApp != nil {
		parentApp.checkUIThread(op)
	}
	var oldDepApp *App
	targetApp := parentApp
	if t.ownerApp != nil {
		checkOwnerMatch(t.ownerApp, parentApp, op)
		targetApp = t.ownerApp
	} else if len(t.deps) > 0 {
		oldDepApp = collectGraphApp(t.deps, op)
		if oldDepApp != nil {
			checkOwnerMatch(oldDepApp, parentApp, op)
			targetApp = oldDepApp
		}
	}
	checkNotDisposing(targetApp, op)
	if hasParentCC && !parentCC.isReadOnly() && targetApp != nil && targetApp.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: op, phase: phaseVerifyReadOnly.String()})
	}
	readOnly, vrc := resolveTrackerReadOnlyVRC(expired, vrc, targetApp)
	peekOp := ""
	if isNil {
		peekOp = op
	}
	if !hasParentCC && targetApp != nil && peekOp != "" {
		checkPeekAllowed(targetApp, peekOp)
		peekOp = ""
	}
	if t.evaluating {
		panic("core: cycle detected in ReadTracker evaluation")
	}
	return trackerCallPlan{
		parentCC:     parentCC,
		hasParentCC:  hasParentCC,
		app:          app,
		track:        track,
		deferredBind: deferredBind,
		oldDepApp:    oldDepApp,
		targetApp:    targetApp,
		readOnly:     readOnly,
		vrc:          vrc,
		peekOp:       peekOp,
	}
}

func resolveTrackerBindApp(ownerApp *App, plan trackerCallPlan, ctx *computedContext) *App {
	if ctx.capturedApp != nil {
		return ctx.capturedApp
	}
	if plan.deferredBind {
		if eff := plan.parentCC.effectiveApp(); eff != nil {
			return eff
		}
	} else if plan.track && plan.app != nil {
		return plan.app
	}
	return ownerApp
}

func (t *ReadTracker) oldDepsChanged(sink *notifyPass, checkApp *App) bool {
	if len(t.deps) == 0 {
		return false
	}
	if t.state == computedDirty {
		return true
	}
	if checkApp != nil && t.state == computedClean && t.active && !hasPendingSelectors(checkApp, sink) {
		return false
	}
	walkActive := checkApp == nil || hasPendingSelectors(checkApp, sink)
	var seen map[depNode]struct{}
	return depsHaveDrift(t.deps, &seen, walkActive)
}

func depListContains(recs []depRecord, idx map[depNode]int, target depNode) bool {
	if idx != nil {
		_, ok := idx[target]
		return ok
	}
	return containsDep(recs, target)
}

func (t *ReadTracker) replaceDeps(next []depRecord, nextIndex map[depNode]int) bool {
	oldDeps := t.deps
	oldIndex := t.depIndex
	if t.active {
		for _, newRec := range next {
			if !depListContains(oldDeps, oldIndex, newRec.dep) {
				newRec.dep.depSubscribe(t)
			}
		}
		for _, oldRec := range oldDeps {
			if !depListContains(next, nextIndex, oldRec.dep) {
				oldRec.dep.depUnsubscribe(t)
			}
		}
	}
	clear(oldDeps)
	t.deps = next
	t.depIndex = nextIndex
	for _, rec := range t.deps {
		if rec.dep.depVersion() != rec.version || rec.dep.depIsStale() {
			t.state = computedCheck
			return true
		}
	}
	t.state = computedClean
	return false
}

func (t *ReadTracker) commitReplace(plan trackerCallPlan, ctx *computedContext, sink *notifyPass) {
	bindApp := resolveTrackerBindApp(t.ownerApp, plan, ctx)
	checkApp := bindApp
	if checkApp == nil {
		checkApp = t.ownerApp
	}
	if checkApp == nil {
		checkApp = plan.oldDepApp
	}
	oldChanged := t.oldDepsChanged(sink, checkApp)
	var seen map[depNode]struct{}
	if bindApp != nil {
		checkOwnerMatch(t.ownerApp, bindApp, "ReadTracker.Replace")
		if len(ctx.recorder.reads) > 0 {
			seen = make(map[depNode]struct{}, len(ctx.recorder.reads))
			for _, rec := range ctx.recorder.reads {
				rec.dep.depValidateOwner(bindApp, "ReadTracker.Replace", seen)
			}
		}
		if t.subs.len() > 0 {
			checkOwnerMatch(sink.app, bindApp, "notifyPass")
		}
	}
	if tx := activeTxForApp(checkApp); tx != nil {
		tx.recordTrackerWrite(t)
	}
	if oldChanged {
		t.version++
	}
	newDrifted := t.replaceDeps(ctx.recorder.reads, ctx.recorder.index)
	if bindApp != nil {
		t.ownerApp = bindApp
		t.assignNewDepOwners(bindApp, seen)
	}
	if (oldChanged || newDrifted) && t.subs.len() > 0 {
		if bindApp != nil {
			sink.bindApp(bindApp)
		}
		if sink.id == 0 {
			sink.init(sink.app)
		}
		t.subs.notify(sink, false)
	}
}

func (t *ReadTracker) assignNewDepOwners(bindApp *App, seen map[depNode]struct{}) {
	if len(t.deps) == 0 {
		return
	}
	if seen == nil {
		seen = make(map[depNode]struct{}, len(t.deps))
	} else {
		clear(seen)
	}
	for _, rec := range t.deps {
		rec.dep.depAssignOwner(bindApp, seen)
	}
}

// Track runs fn under a child ReadContext inheriting parent's ownerApp and verifyReadOnly
// mode (pushing App.computedDepth via computedContext when bound to an App) and unions
// any observed reactive dependencies into the tracker without clearing prior edges.
func (t *ReadTracker) Track(parent ReadContext, fn func(rc ReadContext)) {
	if t == nil || fn == nil {
		return
	}
	plan := t.prepareCall(parent, "ReadTracker.Track", true)
	if !plan.deferredBind && !plan.readOnly && plan.track && plan.app != nil {
		if t.ownerApp == nil {
			if tx := activeTxForApp(plan.app); tx != nil {
				tx.recordTrackerWrite(t)
			}
		}
		t.depBind(plan.app, "ReadTracker.Track")
	}
	useLocalSink := !plan.hasParentCC || plan.parentCC.sink == nil
	var localSink notifyPass
	sink := &localSink
	if !useLocalSink {
		sink = plan.parentCC.sink
	}
	var ctxParent *computedContext
	if plan.hasParentCC {
		ctxParent = plan.parentCC
	}
	ctxApp := t.ownerApp
	expectedApp := plan.targetApp
	if plan.readOnly {
		ctxApp = plan.targetApp
	} else if plan.deferredBind {
		ctxApp = nil
		expectedApp = plan.parentCC.constraintApp()
	}
	guardApp := plan.targetApp
	if guardApp == nil {
		guardApp = expectedApp
	}
	ctx := computedContext{
		app:         ctxApp,
		expectedApp: expectedApp,
		parent:      ctxParent,
		readOnly:    plan.readOnly,
		verifyCtx:   plan.vrc,
		sink:        sink,
		peekOp:      plan.peekOp,
	}
	t.evaluating = true
	defer ctx.popActiveApp()
	ctx.begin(guardApp)
	completed := false
	defer func() {
		t.evaluating = false
		flushed := ctx.releaseGuard()
		if plan.readOnly {
			return
		}
		if useLocalSink && localSink.hasPending() {
			localSink.finishOnExit(completed)
			if flushed != nil && localSink.app != flushed {
				flushed.exitDeferralScope(completed)
			}
			return
		}
		flushed.exitDeferralScope(completed)
	}()
	fn(&ctx)
	if plan.readOnly {
		completed = true
		return
	}
	resolvedApp := resolveTrackerBindApp(nil, plan, &ctx)
	if resolvedApp != nil {
		if t.ownerApp == nil {
			if tx := activeTxForApp(resolvedApp); tx != nil {
				tx.recordTrackerWrite(t)
			}
		}
		validateAndBindWithDeps(t, ctx.recorder.reads, resolvedApp, "ReadTracker.Track")
	}
	t.mergeDeps(ctx.recorder.reads, resolvedApp)
	completed = true
}

// Replace atomically replaces t's dependency set with the dependencies read during fn
// (clearing all dependencies when fn is nil in a writable scope; under VerifyReadOnly
// Replace remains strictly side-effect-free). It never re-executes discarded old
// dependency callbacks; if any previous dependency changed or is stale/unchecked,
// Replace conservatively advances Version and notifies downstream subscribers so
// changes are never missed.
func (t *ReadTracker) Replace(parent ReadContext, fn func(rc ReadContext)) {
	if t == nil {
		return
	}
	plan := t.prepareCall(parent, "ReadTracker.Replace", false)
	if plan.readOnly && fn == nil {
		return
	}
	useLocalSink := !plan.hasParentCC || plan.parentCC.sink == nil
	var localSink notifyPass
	sink := &localSink
	if !useLocalSink {
		sink = plan.parentCC.sink
	}
	var ctxParent *computedContext
	if plan.hasParentCC {
		ctxParent = plan.parentCC
	}
	var ctxApp *App
	if plan.readOnly {
		ctxApp = plan.targetApp
	}
	ctx := computedContext{
		app:         ctxApp,
		expectedApp: plan.targetApp,
		parent:      ctxParent,
		readOnly:    plan.readOnly,
		verifyCtx:   plan.vrc,
		sink:        sink,
		peekOp:      plan.peekOp,
	}
	t.evaluating = true
	defer ctx.popActiveApp()
	ctx.begin(plan.targetApp)
	completed := false
	defer func() {
		t.evaluating = false
		flushed := ctx.releaseGuard()
		if plan.readOnly {
			return
		}
		if useLocalSink && localSink.hasPending() {
			localSink.finishOnExit(completed)
			if flushed != nil && localSink.app != flushed {
				flushed.exitDeferralScope(completed)
			}
			return
		}
		flushed.exitDeferralScope(completed)
	}()
	if fn != nil {
		fn(&ctx)
	}
	if plan.readOnly {
		completed = true
		return
	}
	t.commitReplace(plan, &ctx, sink)
	completed = true
}

func (t *ReadTracker) mergeDeps(observed []depRecord, txApp *App) {
	recordedTx := false
	for _, rec := range observed {
		if t.hasDep(rec.dep) {
			continue
		}
		if !recordedTx {
			app := txApp
			if app == nil {
				app = t.ownerApp
			}
			if tx := activeTxForApp(app); tx != nil {
				tx.recordTrackerWrite(t)
			}
			recordedTx = true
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

// Reset silently clears all accumulated upstream dependencies (unsubscribing them
// if active) and resets dirty state without advancing version, notifying downstream
// subscribers, or clearing downstream subscribers. Use Replace(parent, nil) to
// clear dependencies while advancing version when prior dependencies changed.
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
		checkNotDisposing(owner, "ReadTracker.Reset")
		if owner.isVerifyReadOnly() {
			panic(lifecyclePhaseError{op: "ReadTracker.Reset", phase: phaseVerifyReadOnly.String()})
		}
	}
	if len(t.deps) > 0 || t.state != computedClean {
		if tx := activeTxForApp(owner); tx != nil {
			tx.recordTrackerWrite(t)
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
	checkReadAllowed(rc, "ReadTracker.Version")
	app, vrc, track, isNil, expired := inspectReadContext(rc)
	if isNil {
		nodeApp := checkGraphOwner(t.ownerApp, t.deps, nil, "ReadTracker.Version(nil)")
		checkPeekAllowed(nodeApp, "ReadTracker.Version(nil)")
		if nodeApp != nil && nodeApp.isVerifyReadOnly() {
			return t.depPeekVersionReadOnly(nodeApp.verifyCtxForReadOnly())
		}
		t.pullWithLocalSink("ReadTracker.Version(nil)")
		return t.version
	}
	checkNotDisposing(t.ownerApp, "ReadTracker.Version")
	if expired && vrc == nil {
		nodeApp := checkGraphOwner(t.ownerApp, t.deps, app, "ReadTracker.Version")
		checkNotDisposing(nodeApp, "ReadTracker.Version")
		vrc = resolveExpiredAppVRC(nodeApp)
	}
	if vrc != nil {
		nodeApp := checkGraphOwner(t.ownerApp, t.deps, app, "ReadTracker.Version")
		checkNotDisposing(nodeApp, "ReadTracker.Version")
		ver := t.depPeekVersionReadOnly(vrc)
		if rec := verifyShadowRecorder(rc); rec != nil {
			rec.recordWithVersion(t, ver)
		}
		return ver
	}
	checkWritableComputedContext(rc, "ReadTracker.Version")
	if cc, ok := rc.(*computedContext); ok && cc.app == nil {
		captureNodeApp(cc, t.ownerApp, t.deps, "ReadTracker.Version")
		t.pull(cc.sink, "", cc.constraintApp(), cc)
		captureNodeApp(cc, t.ownerApp, t.deps, "ReadTracker.Version")
		cc.recordRead(t)
		return t.version
	}
	if app == nil {
		if nodeApp := checkGraphOwner(t.ownerApp, t.deps, nil, "ReadTracker.Version"); nodeApp != nil {
			checkNotDisposing(nodeApp, "ReadTracker.Version")
			if nodeApp.isVerifyReadOnly() {
				return t.depPeekVersionReadOnly(nodeApp.verifyCtxForReadOnly())
			}
		}
	}
	if track && app != nil {
		t.depBind(app, "ReadTracker.Version")
	} else {
		checkOwnerMatch(t.ownerApp, app, "ReadTracker.Version")
	}
	if cc, ok := rc.(*computedContext); ok {
		t.pull(cc.sink, "", cc.constraintApp(), cc)
		cc.recordRead(t)
		return t.version
	}
	if t.ownerApp != nil && t.state == computedClean && t.active && !t.evaluating &&
		!t.ownerApp.isVerifyReadOnly() && !hasPendingSelectors(t.ownerApp, nil) {
		t.ownerApp.checkUIThread("ReadTracker")
		if track {
			rc.recordRead(t)
		}
		return t.version
	}
	t.pullWithLocalSink("")
	if track {
		rc.recordRead(t)
	}
	return t.version
}
