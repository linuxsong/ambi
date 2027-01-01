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
	scale    State[float32]
	active   State[bool]
}

func newWindowEnvValues(app *App, initial WindowInsets, initialScale float32, initialActive bool) *windowEnvValues {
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
		scale: State[float32]{
			src:   sourceCore{ownerApp: app},
			value: normalizeScale(initialScale),
			cmp:   classifyCmpKind[float32](),
		},
		active: State[bool]{
			src:   sourceCore{ownerApp: app},
			value: initialActive,
			cmp:   classifyCmpKind[bool](),
		},
	}
}

func (w *Window) ensureWindowEnv() *windowEnvValues {
	if w.env == nil {
		initialScale := float32(1)
		if w.pipeline != nil {
			initialScale = w.pipeline.viewScale
		}
		w.env = newWindowEnvValues(w.app, WindowInsets{}, initialScale, w.active)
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

func (w *Window) currentWindowScale() float32 {
	if w == nil || w.closed {
		return 1
	}
	if w.env != nil {
		return normalizeScale(w.env.scale.value)
	}
	return w.Scale()
}

func (w *Window) clearEnvValuesSilent() (safeChanged, kbChanged, scaleChanged, activeChanged bool) {
	if w == nil || w.env == nil {
		return false, false, false, false
	}
	if w.env.safeArea.value != (EdgeInsets{}) {
		w.env.safeArea.value = EdgeInsets{}
		w.env.safeArea.src.version++
		safeChanged = true
	}
	if w.env.keyboard.value != (EdgeInsets{}) {
		w.env.keyboard.value = EdgeInsets{}
		w.env.keyboard.src.version++
		kbChanged = true
	}
	if w.env.scale.value != 1 {
		w.env.scale.value = 1
		w.env.scale.src.version++
		scaleChanged = true
	}
	if w.env.active.value {
		w.env.active.value = false
		w.env.active.src.version++
		activeChanged = true
	}
	return safeChanged, kbChanged, scaleChanged, activeChanged
}

func (w *Window) envSafeHasSubscribers() bool {
	return w != nil && w.env != nil && w.env.safeArea.src.subs.len() > 0
}

func (w *Window) envKBHasSubscribers() bool {
	return w != nil && w.env != nil && w.env.keyboard.src.subs.len() > 0
}

func (w *Window) envScaleHasSubscribers() bool {
	return w != nil && w.env != nil && w.env.scale.src.subs.len() > 0
}

func (w *Window) envActiveHasSubscribers() bool {
	return w != nil && w.env != nil && w.env.active.src.subs.len() > 0
}

func notifyClosedWindowEnv(app *App, env *windowEnvValues, notifySafe, notifyKB, notifyScale, notifyActive, unwinding bool) {
	if env == nil || app == nil || !app.canAcceptWindow() {
		return
	}
	hasSafe := notifySafe && env.safeArea.src.subs.len() > 0
	hasKB := notifyKB && env.keyboard.src.subs.len() > 0
	hasScale := notifyScale && env.scale.src.subs.len() > 0
	hasActive := notifyActive && env.active.src.subs.len() > 0
	if !hasSafe && !hasKB && !hasScale && !hasActive {
		return
	}
	emit := func() {
		if hasSafe {
			env.safeArea.src.notifyChanged()
		}
		if hasKB {
			env.keyboard.src.notifyChanged()
		}
		if hasScale {
			env.scale.src.notifyChanged()
		}
		if hasActive {
			env.active.src.notifyChanged()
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
		_ = checkGraphOwner(owner, nil, app, op)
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

type windowScaleSource struct {
	win   *Window
	owner *App
	state *State[float32]
}

func (windowScaleSource) isNilSource() bool { return false }
func (windowScaleSource) isStableSource()   {}

func (s windowScaleSource) readSource(fc FrameClock) float32 { return s.Get(fc) }

func (s windowScaleSource) isInactive() bool {
	return s.win == nil || s.win.closed || s.state == nil
}

func (s windowScaleSource) Get(rc ReadContext) float32 {
	checkClosedSourceRead(s.owner, rc, "WindowScaleSource.Get")
	if s.isInactive() {
		return 1
	}
	return s.state.Get(rc)
}

func (s windowScaleSource) Peek() float32 {
	checkPeekAllowed(s.owner, "WindowScaleSource.Peek")
	if s.isInactive() {
		return 1
	}
	return s.state.Peek()
}

// ScaleSource returns a reactive ReadSource tracking this window's display
// scale factor. After the window closes it returns 1 without subscribing.
func (w *Window) ScaleSource() ReadSource[float32] {
	if w == nil {
		return windowScaleSource{}
	}
	if w.closed {
		return windowScaleSource{win: w, owner: w.app}
	}
	env := w.ensureWindowEnv()
	return windowScaleSource{win: w, owner: w.app, state: &env.scale}
}

func (cx *Cx) verifyShadowWindowEnv() *windowEnvValues {
	if cx.readTarget == nil || !cx.readTarget.verifyShadow {
		return nil
	}
	return cx.verifySourceWindowEnv()
}

func (cx *Cx) verifySourceWindowEnv() *windowEnvValues {
	if cx.tree == nil || cx.tree.verifySourceTree == nil {
		return nil
	}
	win := cx.tree.verifySourceTree.win
	if win == nil {
		return nil
	}
	return win.env
}

func (cx *Cx) usesDirectWindowEnvRead(app *App) bool {
	return cx.offline != nil || (app != nil && app.isVerifyReadOnly() && cx.win.env == nil)
}

// WindowScale returns the current window's display scale factor and subscribes
// cx when live. Returns 1 when cx is nil, windowless, or the window is closed.
func (cx *Cx) WindowScale() float32 {
	if cx == nil {
		return 1
	}
	app := cx.envApp()
	app.checkUIThread("Cx.WindowScale")
	checkReadAllowed(cx, "Cx.WindowScale")
	checkNotDisposing(app, "Cx.WindowScale")
	if cx.win != nil && cx.win.closed {
		return 1
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		if env := cx.verifyShadowWindowEnv(); env != nil {
			cx.recordRead(&env.scale.src)
		}
		return normalizeScale(cx.tree.verifyScale)
	}
	if cx.win == nil {
		return 1
	}
	if cx.usesDirectWindowEnvRead(app) {
		return cx.win.currentWindowScale()
	}
	return cx.win.ensureWindowEnv().scale.Get(cx)
}

// WindowActive reports whether the window associated with cx is currently active
// and subscribes cx when live. Returns false when cx is nil, windowless, or closed.
func (cx *Cx) WindowActive() bool {
	if cx == nil {
		return false
	}
	app := cx.envApp()
	app.checkUIThread("Cx.WindowActive")
	checkReadAllowed(cx, "Cx.WindowActive")
	checkNotDisposing(app, "Cx.WindowActive")
	if cx.win != nil && cx.win.closed {
		return false
	}
	if cx.tree != nil && cx.tree.arena.isVerifyArena {
		if cx.tree.verifySourceTree != nil && cx.tree.verifySourceTree.win == nil {
			return false
		}
		if env := cx.verifyShadowWindowEnv(); env != nil {
			cx.recordRead(&env.active.src)
		}
		return cx.tree.verifyWindowActive
	}
	if cx.win == nil {
		return false
	}
	if cx.usesDirectWindowEnvRead(app) {
		return cx.win.active
	}
	return cx.win.ensureWindowEnv().active.Get(cx)
}

func (w *Window) syncWindowActiveEnvLocked(active bool) bool {
	if w == nil || w.env == nil || w.env.active.value == active {
		return false
	}
	w.env.active.value = active
	w.env.active.src.notifyChanged()
	if w.app != nil && w.env.active.src.subs.len() > 0 {
		w.app.pendingOverflowWake = true
	}
	return true
}

func (w *Window) commitWindowScale(scale float32) {
	if w == nil || w.closed {
		return
	}
	next := normalizeScale(scale)
	env := w.ensureWindowEnv()
	if env.scale.value == next {
		return
	}
	emit := func() {
		if env.scale.value == next {
			return
		}
		env.scale.value = next
		env.scale.src.notifyChanged()
		if w.app != nil {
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
		if envKeyID != 0 && cx.verifySourceWindowEnv() != nil {
			cx.recordDefaultEnvDep(envKeyID)
		}
		if env := cx.verifyShadowWindowEnv(); env != nil {
			cx.recordRead(&pickState(env).src)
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
