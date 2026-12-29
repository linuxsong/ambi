package core

// EdgeInsets holds non-negative finite logical pixel insets along the four
// window edges.
type EdgeInsets struct {
	Top, Right, Bottom, Left float32
}

func sanitizeEdgeInset(v float32) float32 {
	if !(v > 0) || !isFinite(v) {
		return 0
	}
	return v
}

func sanitizeEdgeInsets(in EdgeInsets) EdgeInsets {
	return EdgeInsets{
		Top:    sanitizeEdgeInset(in.Top),
		Right:  sanitizeEdgeInset(in.Right),
		Bottom: sanitizeEdgeInset(in.Bottom),
		Left:   sanitizeEdgeInset(in.Left),
	}
}

// IsZero reports whether all four edges are zero after sanitization.
func (e EdgeInsets) IsZero() bool {
	s := sanitizeEdgeInsets(e)
	return s == EdgeInsets{}
}

// Max returns the edge-wise maximum of sanitized e and other.
func (e EdgeInsets) Max(other EdgeInsets) EdgeInsets {
	a := sanitizeEdgeInsets(e)
	b := sanitizeEdgeInsets(other)
	return EdgeInsets{
		Top:    max(a.Top, b.Top),
		Right:  max(a.Right, b.Right),
		Bottom: max(a.Bottom, b.Bottom),
		Left:   max(a.Left, b.Left),
	}
}

// WindowInsets holds display safe area and soft-keyboard/IME occlusion insets.
type WindowInsets struct {
	SafeArea EdgeInsets
	Keyboard EdgeInsets
}

func sanitizeWindowInsets(in WindowInsets) WindowInsets {
	return WindowInsets{
		SafeArea: sanitizeEdgeInsets(in.SafeArea),
		Keyboard: sanitizeEdgeInsets(in.Keyboard),
	}
}

// Combined returns the edge-wise maximum of SafeArea and Keyboard insets.
func (in WindowInsets) Combined() EdgeInsets {
	return in.SafeArea.Max(in.Keyboard)
}

var safeAreaEnvKey = NewEnvironmentKey(EdgeInsets{})

func edgeInsetsEnvEqual(a, b any) bool {
	ea, okA := a.(EdgeInsets)
	eb, okB := b.(EdgeInsets)
	return okA && okB && ea == eb
}

// WithSafeAreaInsets overrides Cx.SafeAreaInsets for descendants of child
// without creating a RenderNode. Negative or non-finite edges are sanitized to 0.
func WithSafeAreaInsets(insets EdgeInsets, child Element) Element {
	if isEmptySingleSlot(child) {
		return emptySlotSingleton
	}
	return &envElement{
		keyID: safeAreaEnvKey.id,
		val:   sanitizeEdgeInsets(insets),
		equal: edgeInsetsEnvEqual,
		child: child,
	}
}

type windowEnvValues struct {
	safeArea State[EdgeInsets]
	keyboard State[EdgeInsets]
}

func newWindowEnvValues(app *App, initial WindowInsets) *windowEnvValues {
	norm := sanitizeWindowInsets(initial)
	cmp := classifyCmpKind[EdgeInsets]()
	return &windowEnvValues{
		safeArea: State[EdgeInsets]{
			src:   sourceCore{ownerApp: app},
			value: norm.SafeArea,
			cmp:   cmp,
		},
		keyboard: State[EdgeInsets]{
			src:   sourceCore{ownerApp: app},
			value: norm.Keyboard,
			cmp:   cmp,
		},
	}
}

func (w *Window) ensureWindowEnv() *windowEnvValues {
	if w.env == nil {
		w.env = newWindowEnvValues(w.app, WindowInsets{})
	}
	return w.env
}

func (w *Window) currentWindowInsets() WindowInsets {
	if w == nil || w.closed || w.env == nil {
		return WindowInsets{}
	}
	return WindowInsets{
		SafeArea: w.env.safeArea.value,
		Keyboard: w.env.keyboard.value,
	}
}

func (w *Window) clearEnvValuesSilent() (safeChanged, kbChanged bool) {
	if w == nil || w.env == nil {
		return false, false
	}
	if w.env.safeArea.value != (EdgeInsets{}) {
		w.env.safeArea.value = EdgeInsets{}
		safeChanged = true
	}
	if w.env.keyboard.value != (EdgeInsets{}) {
		w.env.keyboard.value = EdgeInsets{}
		kbChanged = true
	}
	return safeChanged, kbChanged
}

func (w *Window) envSafeHasSubscribers() bool {
	return w != nil && w.env != nil && w.env.safeArea.src.subs.len() > 0
}

func (w *Window) envKBHasSubscribers() bool {
	return w != nil && w.env != nil && w.env.keyboard.src.subs.len() > 0
}

func notifyClosedWindowEnv(app *App, env *windowEnvValues, notifySafe, notifyKB, unwinding bool) {
	if env == nil || app == nil || !app.canAcceptWindow() {
		return
	}
	hasSafe := notifySafe && env.safeArea.src.subs.len() > 0
	hasKB := notifyKB && env.keyboard.src.subs.len() > 0
	if !hasSafe && !hasKB {
		return
	}
	emit := func() {
		if hasSafe {
			env.safeArea.src.notifyChanged()
		}
		if hasKB {
			env.keyboard.src.notifyChanged()
		}
		app.pendingOverflowWake = true
	}
	if unwinding {
		tok := app.beginBatch()
		emit()
		app.endBatch(false, tok)
		app.flushOverflowStateWakes()
		return
	}
	app.Batch(emit)
	app.flushOverflowStateWakes()
}

// checkClosedSourceRead validates UI thread, read phase, and cross-App owner
// BEFORE reading non-atomic w.closed, while registering zero subscriptions.
func checkClosedSourceRead(owner *App, rc ReadContext, op string) {
	owner.checkUIThread(op)
	checkReadAllowed(rc, op)
	checkNotDisposing(owner, op)
	app, vrc, _, isNil, expired := inspectReadContext(rc)
	if isNil {
		checkPeekAllowed(owner, op)
		return
	}
	if expired {
		checkOwnerMatch(owner, app, op)
		return
	}
	if vrc != nil {
		resolved := checkGraphOwner(owner, nil, app, op)
		vrc.observeUnboundApp(resolved, op)
		return
	}
	checkWritableComputedContext(rc, op)
	checkOwnerMatch(owner, app, op)
}

type windowEdgeInsetsSource struct {
	win   *Window
	owner *App
	state *State[EdgeInsets]
}

func (windowEdgeInsetsSource) isNilSource() bool { return false }
func (windowEdgeInsetsSource) isStableSource()   {}

func (s windowEdgeInsetsSource) readSource(fc FrameClock) EdgeInsets { return s.Get(fc) }

func (s windowEdgeInsetsSource) isInactive() bool {
	return s.win == nil || s.win.closed || s.state == nil
}

func (s windowEdgeInsetsSource) Get(rc ReadContext) EdgeInsets {
	checkClosedSourceRead(s.owner, rc, "WindowInsetsSource.Get")
	if s.isInactive() {
		return EdgeInsets{}
	}
	return s.state.Get(rc)
}

func (s windowEdgeInsetsSource) Peek() EdgeInsets {
	checkPeekAllowed(s.owner, "WindowInsetsSource.Peek")
	if s.isInactive() {
		return EdgeInsets{}
	}
	return s.state.Peek()
}

type combinedWindowInsetsSource struct {
	win   *Window
	owner *App
	env   *windowEnvValues
}

func (combinedWindowInsetsSource) isNilSource() bool { return false }
func (combinedWindowInsetsSource) isStableSource()   {}

func (s combinedWindowInsetsSource) readSource(fc FrameClock) WindowInsets { return s.Get(fc) }

func (s combinedWindowInsetsSource) isInactive() bool {
	return s.win == nil || s.win.closed || s.env == nil
}

func (s combinedWindowInsetsSource) Get(rc ReadContext) WindowInsets {
	checkClosedSourceRead(s.owner, rc, "WindowInsetsSource.Get")
	if s.isInactive() {
		return WindowInsets{}
	}
	return WindowInsets{
		SafeArea: s.env.safeArea.Get(rc),
		Keyboard: s.env.keyboard.Get(rc),
	}
}

func (s combinedWindowInsetsSource) Peek() WindowInsets {
	checkPeekAllowed(s.owner, "WindowInsetsSource.Peek")
	if s.isInactive() {
		return WindowInsets{}
	}
	return WindowInsets{
		SafeArea: s.env.safeArea.Peek(),
		Keyboard: s.env.keyboard.Peek(),
	}
}

// Insets returns the current window insets snapshot, or zero for a nil or
// closed window.
func (w *Window) Insets() WindowInsets {
	return w.currentWindowInsets()
}

// SafeAreaInsetsSource returns a reactive ReadSource tracking this window's
// safe area insets. After the window closes it returns zero without subscribing.
func (w *Window) SafeAreaInsetsSource() ReadSource[EdgeInsets] {
	if w == nil {
		return windowEdgeInsetsSource{}
	}
	if w.closed {
		return windowEdgeInsetsSource{win: w, owner: w.app}
	}
	env := w.ensureWindowEnv()
	return windowEdgeInsetsSource{win: w, owner: w.app, state: &env.safeArea}
}

// KeyboardInsetsSource returns a reactive ReadSource tracking this window's
// soft-keyboard insets. After the window closes it returns zero without subscribing.
func (w *Window) KeyboardInsetsSource() ReadSource[EdgeInsets] {
	if w == nil {
		return windowEdgeInsetsSource{}
	}
	if w.closed {
		return windowEdgeInsetsSource{win: w, owner: w.app}
	}
	env := w.ensureWindowEnv()
	return windowEdgeInsetsSource{win: w, owner: w.app, state: &env.keyboard}
}

// WindowInsetsSource returns a reactive ReadSource tracking both SafeArea and
// Keyboard insets for this window. After the window closes it returns zero
// without subscribing.
func (w *Window) WindowInsetsSource() ReadSource[WindowInsets] {
	if w == nil {
		return combinedWindowInsetsSource{}
	}
	if w.closed {
		return combinedWindowInsetsSource{win: w, owner: w.app}
	}
	env := w.ensureWindowEnv()
	return combinedWindowInsetsSource{win: w, owner: w.app, env: env}
}

func (cx *Cx) readWindowEdgeInset(
	envKeyID uint32,
	op string,
	pickVerify func(WindowInsets) EdgeInsets,
	pickState func(*windowEnvValues) *State[EdgeInsets],
) EdgeInsets {
	if cx == nil {
		return EdgeInsets{}
	}
	if cx.guardExpired(op) {
		return EdgeInsets{}
	}
	cx.app.checkUIThread(op)
	checkReadAllowed(cx, op)
	// 1. Closed window ALWAYS returns zero (even inside explicit WithSafeAreaInsets)
	//    with zero readScope / recordRead / defaultEnvDeps mutations.
	if cx.win != nil && cx.win.closed {
		return EdgeInsets{}
	}
	// 2. Pure read-only explicit scope probe; only record scope dependency when present.
	if envKeyID != 0 && cx.hasEnvScopeNoTrack(envKeyID) {
		if val, ok := cx.lookupEnvScope(envKeyID, op); ok {
			if in, ok := val.(EdgeInsets); ok {
				return in
			}
		}
	}
	// 3. Oracle read-only snapshot.
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		if cx.readTarget != nil && cx.readTarget.verifyShadow && cx.tree.verifySourceTree != nil && cx.tree.verifySourceTree.win != nil && cx.tree.verifySourceTree.win.env != nil {
			if envKeyID != 0 {
				cx.recordDefaultEnvDep(envKeyID)
			}
			cx.recordRead(&pickState(cx.tree.verifySourceTree.win.env).src)
		}
		return pickVerify(cx.tree.verifyInsets)
	}
	// 4. Windowless Cx (no explicit scope): zero with zero defaultEnvDeps writes.
	if cx.win == nil || cx.win.env == nil {
		return EdgeInsets{}
	}
	// 5. Live window only: register defaultEnvDeps for future WithSafeAreaInsets shadowing,
	//    then subscribe to the window's single-slot State.
	if envKeyID != 0 {
		cx.recordDefaultEnvDep(envKeyID)
	}
	return pickState(cx.win.env).Get(cx)
}

func pickVerifySafeArea(in WindowInsets) EdgeInsets { return in.SafeArea }
func pickVerifyKeyboard(in WindowInsets) EdgeInsets { return in.Keyboard }
func pickEnvSafeArea(e *windowEnvValues) *State[EdgeInsets] {
	return &e.safeArea
}
func pickEnvKeyboard(e *windowEnvValues) *State[EdgeInsets] {
	return &e.keyboard
}

// SafeAreaInsets returns the effective display safe area insets for cx,
// honoring enclosing WithSafeAreaInsets overrides.
func (cx *Cx) SafeAreaInsets() EdgeInsets {
	return cx.readWindowEdgeInset(safeAreaEnvKey.id, "Cx.SafeAreaInsets", pickVerifySafeArea, pickEnvSafeArea)
}

// KeyboardInsets returns the current window's soft-keyboard occlusion insets
// without subscribing to SafeArea changes.
func (cx *Cx) KeyboardInsets() EdgeInsets {
	return cx.readWindowEdgeInset(0, "Cx.KeyboardInsets", pickVerifyKeyboard, pickEnvKeyboard)
}

// WindowInsets returns the combined effective SafeArea and Keyboard insets for cx.
func (cx *Cx) WindowInsets() WindowInsets {
	return WindowInsets{
		SafeArea: cx.SafeAreaInsets(),
		Keyboard: cx.KeyboardInsets(),
	}
}

func (w *Window) applyWindowInsets(in WindowInsets) {
	if w == nil {
		return
	}
	w.app.checkUIThread("Window.applyWindowInsets")
	if w.closed || (w.app != nil && !w.app.canAcceptWindow()) {
		return
	}
	checkNotDisposing(w.app, "Window.applyWindowInsets")
	if w.app != nil && w.app.isVerifyReadOnly() {
		panic(lifecyclePhaseError{op: "Window.applyWindowInsets", phase: phaseVerifyReadOnly.String()})
	}
	cp := sanitizeWindowInsets(in)
	deferApply := (w.pipeline != nil && w.pipeline.producingFrame) ||
		(w.app != nil && (w.app.hasAnyWindowProducingFrame() || !phaseAllowsImmediateFlush(w.app.effectivePhase())))
	if deferApply {
		w.pendingInsets = &cp
		w.wakeOnNeedsFrame()
		return
	}
	checkWindowStateWriteAllowed(w.app, w.pipeline, "Window.applyWindowInsets")
	w.pendingInsets = nil
	w.commitWindowInsets(cp)
}

func (w *Window) commitWindowInsets(in WindowInsets) {
	env := w.ensureWindowEnv()
	if env.safeArea.value == in.SafeArea && env.keyboard.value == in.Keyboard {
		return
	}
	emit := func() {
		changed := false
		if env.safeArea.value != in.SafeArea {
			env.safeArea.value = in.SafeArea
			env.safeArea.src.notifyChanged()
			changed = true
		}
		if env.keyboard.value != in.Keyboard {
			env.keyboard.value = in.Keyboard
			env.keyboard.src.notifyChanged()
			changed = true
		}
		if changed && w.app != nil {
			w.app.pendingOverflowWake = true
		}
	}
	if w.app == nil {
		emit()
		return
	}
	w.app.Batch(emit)
	w.app.flushOverflowStateWakes()
}

func (w *Window) drainPendingInsets() {
	for w != nil && !w.closed && w.pendingInsets != nil && (w.app == nil || w.app.canAcceptWindow()) {
		in := *w.pendingInsets
		w.pendingInsets = nil
		w.commitWindowInsets(in)
	}
}
