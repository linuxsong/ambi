package ui

import (
	"context"
	"math"
	"reflect"
	"time"
)

// View is an application component: a stateful struct (normally a pointer)
// that describes its UI. The framework keeps the view and caches the last
// element tree; Render is called again only after the view is invalidated
// (an event handler ran, Notify / Handle.Update was called, the
// window size or title bar area changed after its output read Cx.WindowSize
// or Cx.TitleBarArea, or the window scale changed after it read Cx.WindowScale
// or Cx.MeasureText).
// Embedding Observed opts out of automatic invalidation after handlers.
type View interface {
	// Render returns a fresh element tree describing the view's current
	// state. It runs on the UI thread and must not block.
	//
	// Render must be idempotent: called twice with the same state it
	// returns equal trees, and the second call changes nothing. Assigning
	// a child view's fields from the view's own state and then calling
	// cx.NotifyView on the child satisfies this; incrementing a counter,
	// appending to a slice or consuming a queue does not. The framework
	// may call Render more often than the view is invalidated (for example
	// AMBI_VERIFY_NOTIFY calls it again to look for missing Notify calls).
	Render(cx *Cx) Element
}

// Cx is the context passed to Render and to event and action handlers. It
// is valid only during that call, on the UI thread.
type Cx struct {
	w    *windowRuntime
	view View
	// scope is the ID scope of the component whose Build gets this
	// context (scoped is set then); see ID.
	scope  string
	scoped bool
	// trackDeps makes WindowSize, WindowScale, and MeasureText dependencies of the view's
	// output (set for Render and component Build).
	trackDeps      bool
	direction      LayoutDirection
	readDirection  bool
	readFlags      viewReadFlags
	th             *Theme
	valuePhase     valueReadPhase
	valueComponent Element // the pointer component whose Build owns the reads
	radioTarget    radioSelectTarget
}

func (cx *Cx) recordSkipDep(flag skipDepFlags) {
	if cx.trackDeps && cx.w != nil && cx.w.activeBuilder != nil && cx.w.activeBuilder.skipDeps != nil {
		*cx.w.activeBuilder.skipDeps |= flag
	}
}

// Notify invalidates the current view so it renders again.
func (cx *Cx) Notify() { cx.w.invalidateBy(cx.view, causeNotify, "") }

// NotifyView re-renders another view, in every window that shows it (for
// example the root view of a second window showing the same data).
func (cx *Cx) NotifyView(v View) {
	if cx.w.rechecking {
		return
	}
	from := ""
	if frameMetricsEnabled {
		from = typeName(reflect.TypeOf(cx.view))
	}
	cx.w.app.eachRuntime(func(w *windowRuntime) {
		if _, shown := w.views[v]; shown || w.root == v {
			w.invalidateBy(v, causeNotifyView, from)
		}
	})
}

// Theme returns an immutable read-only snapshot of the active theme for this
// context (enclosing WithTheme scope if any, otherwise the window theme).
// During event and action handlers, it returns the presented frame's theme
// rather than an uncommitted build pass.
func (cx *Cx) Theme() *Theme {
	if cx == nil || cx.w == nil {
		return nil
	}
	if cx.trackDeps {
		cx.readFlags |= viewReadTheme
	}
	if !cx.w.rechecking {
		if b := cx.w.activeBuilder; b != nil && b.f != nil && b.f.work && b.skipThemeDeps != nil {
			*b.skipThemeDeps |= skipDepTheme
		}
	}
	if cx.th != nil {
		return cx.th
	}
	return cx.w.presented.effectiveRootTheme(cx.w.app.theme)
}

// App returns the application.
func (cx *Cx) App() *App { return cx.w.app }

// Window returns the window this context belongs to, or nil for an
// application-level handler (App.On) run while no window is open. Window
// operations of such a context (Focus, Toast, ScrollTo ...) do nothing,
// as for a closed window.
func (cx *Cx) Window() *Window { return cx.w.handle }

// WindowContext returns the context bound to this context's window, canceled
// automatically when the window closes. An application-level context without an
// open window returns an already-canceled context.
func (cx *Cx) WindowContext() context.Context {
	if cx == nil || cx.w == nil || cx.w.detached || cx.w.closed || cx.w.handle == nil {
		return canceledContext
	}
	return cx.w.handle.Context()
}

// WindowSize returns the content size of the context's window in logical
// pixels. It includes the title bar band in an overlay window. A view whose
// Render, or a component Build in that view, reads WindowSize renders again when the
// width or height changes; a scale-only change does not. Handlers and other
// callbacks get the current size without subscribing. The size is zero for
// an application-level context without a window.
func (cx *Cx) WindowSize() Size {
	w := cx.w
	if w.detached {
		return Size{}
	}
	if cx.trackDeps {
		w.saveViewWindowDep(w.views[cx.view], viewDepWindowSize)
	}
	cx.recordSkipDep(skipDepWindowSize)
	return w.windowLogicalSize()
}

// WindowScale returns the enclosing window's current physical-to-logical scale
// factor and records a window-scale dependency so the reading View, Component,
// Memo, or Observed recomputes when the window's scale changes (for example
// when moving across monitors). Handlers and other callbacks read the current
// scale without subscribing. Returns 1 when unavailable, closed, or on an
// application-level context without a window.
func (cx *Cx) WindowScale() float32 {
	if cx == nil || cx.w == nil || cx.w.detached || cx.w.closed {
		return 1
	}
	w := cx.w
	if cx.trackDeps {
		w.saveViewWindowDep(w.views[cx.view], viewDepWindowScale)
	}
	cx.recordSkipDep(skipDepWindowScale)
	return windowScaleValue(w.scale)
}

// MeasureText returns the size a Text element styled by st needs to show s
// without wrapping, in logical pixels: a Div of that size holding Text(s)
// with the same font fits it on the same lines ("\n" starts another line).
// A zero st.Size uses st.Role resolved against the current theme when set
// (overridden per field by finite positive st.Size and st.Bold), or the theme
// font size; Color, Align and Baseline are ignored, and the application's
// languages pick the glyphs (App.SetLang).
// A neutral paragraph uses the layout direction at the context. Render
// and component Build recompute output that reads MeasureText when the
// inherited direction or window scale changes. An application-level
// context without a window measures at scale 1.
func (cx *Cx) MeasureText(s string, st TextStyle) Size {
	w := cx.w
	scale := cx.WindowScale()
	th := cx.Theme()
	var fallback familyID
	if th != nil {
		fallback = th.FontFamily.id
	}
	baseSize := resolveThemeFontSize(th)
	family := resolveTextStyleFamily(st, fallback)
	ts := textStyle{size: baseSize, weight: Regular, family: family, layoutDirection: cx.LayoutDirection(), lang: w.app.lang}
	if roleSize, roleWeight, roleLH, ok := resolveTextRole(st.Role, th); ok {
		ts.size = roleSize
		ts.weight = roleWeight
		ts.lineHeight = roleLH
	}
	if st.Size > 0 && !nan(st.Size) && !math.IsInf(float64(st.Size), 0) {
		ts.size = st.Size
	}
	if st.Bold {
		ts.weight = Bold
	}
	_ = cx.TextScale()
	tst, opt := textOptionsWithScale(scale, w.app.effectiveLayoutTextScale(), ts, 0)
	width, height := textBoxSize(w.app.fonts.Layout(s, tst, opt), opt, scale)
	return Size{Width: width, Height: height}
}

// Focus moves keyboard focus to the element with the given full ID. The
// element may first appear in the next frame (a dialog opened by the same
// handler); if it then does not exist or cannot take focus, the error is
// reported to OnError.
func (cx *Cx) Focus(id string) {
	if cx.w.rechecking {
		return
	}
	cx.w.verifyMutation()
	cx.w.focusAsked = id
	cx.w.refAsk.clearFocus() // the latest request wins
	cx.w.requestFocus(id)
}

// ID returns the full ID of the element at path id inside this view, for
// Focus, ScrollIntoView and ScrollTo, so a reusable view need not know
// where it is embedded. The path starts at the view's own elements: a view
// embedded inside "chat" whose root element has ID "conv" gets
// "chat/conv/composer" for cx.ID("conv/composer"). Inside a component's
// Build the path starts at the component's position instead (see
// ComponentBase).
func (cx *Cx) ID(id string) string {
	if cx.scoped {
		return joinID(cx.scope, id)
	}
	if cx.trackDeps {
		cx.readFlags |= viewReadScope
	}
	if e := cx.w.views[cx.view]; e != nil {
		return joinID(e.scope, id)
	}
	return id
}

// FocusedID returns the full ID of the focused element ("" when none).
func (cx *Cx) FocusedID() string { return cx.w.focus }

// Modifiers returns the modifier keys held during the pointer event being
// handled: in OnClick after a pointer click (Cmd-click, Shift-click),
// OnDrag and OnPointerMove. It is 0 for clicks from the keyboard (Enter,
// Space), Agent actions and outside event handlers.
func (cx *Cx) Modifiers() Modifiers { return cx.w.interact.pointerMods }

// Dispatch dispatches an action from the focused element (or the root), as
// a key binding would. A failure is returned and also reported to OnError
// (ErrInvalidInput excepted), so callers may ignore the result.
func (cx *Cx) Dispatch(call ActionCall) error {
	if cx.w.rechecking {
		return nil
	}
	cx.w.verifyMutation()
	err := cx.w.dispatchFromFocus(call, nil)
	cx.w.app.reportError(err)
	return err
}

// ScrollIntoView scrolls the scroll containers around the element with the
// given full ID so that it is visible, at the next frame (the element may
// be added by the same handler). For virtualized items use ScrollToIndex.
func (cx *Cx) ScrollIntoView(id string, opts ScrollOptions) {
	cx.requestScroll(scrollCommand{id: id, kind: scrollCommandReveal, options: opts})
}

// ScrollToIndex reveals a model index in a List, Table or GridView, even
// when the item is not built. Pass the full ID of a List or GridView,
// or the rows list of a Table (for example, "files/rows").
// A smooth request follows the item's key across reorder and grid reflow.
func (cx *Cx) ScrollToIndex(listID string, index int, opts ScrollOptions) {
	cx.w.verifyMutation()
	if index < 0 {
		return
	}
	cx.requestScroll(scrollCommand{id: listID, kind: scrollCommandIndex, index: index, options: opts})
}

// Announcement is an imperative accessibility announcement recorded for a
// Headless window via Cx.Announce or Window.Announce.
type Announcement struct {
	Message    string
	Politeness LiveRegion
}

// Announce speaks message through the system's assistive technology without
// mutating the semantic tree, advancing semRev or requesting a frame. Valid
// politeness levels are LivePolite and LiveAssertive; empty messages, LiveOff
// and closed, hidden or detached windows are no-ops. Announce must be called
// on the UI thread from an event handler, action handler or App.Post callback;
// calling it during Render or Build reports a build error and discards the
// announcement.
func (cx *Cx) Announce(message string, politeness LiveRegion) {
	if cx == nil || cx.w == nil {
		return
	}
	cx.w.announce(message, politeness)
}

// Handle returns a goroutine-safe handle to the current view.
func (cx *Cx) Handle() *Handle {
	h := &Handle{w: cx.w, view: cx.view}
	if cx.w.rechecking {
		h.rerun = cx.w.reruns
	}
	return h
}

// RunInView calls fn synchronously as the view identified by owner. Use it
// on the UI thread in a live event or action handler to forward an event
// from a child view. Keep the owner's Handle, never a Render or Build context.
//
// The callback receives a context valid only for that call. ID resolves from
// the owner's view, while the presented target's layout direction, theme and
// current event modifiers are preserved. Reads do not subscribe the owner
// or bind an unbound Value to the application.
// After fn returns, the owner is invalidated if still mounted, unless it
// embeds Observed. An Observed owner must call Notify for changes to plain
// fields used by Render.
//
// RunInView does nothing for a nil context, owner or fn, a different or
// closing window, an unmounted owner, a construction context, or a call
// during frame construction or diagnostic replay.
func (cx *Cx) RunInView(owner *Handle, fn func(*Cx)) {
	if cx == nil || cx.w == nil || owner == nil || fn == nil || owner.w != cx.w || owner.inert() {
		return
	}
	w, view := owner.w, owner.view
	if w.isClosingOrClosed() || view == nil || w.views[view] == nil ||
		w.building || w.rechecking || w.verifying() || cx.valuePhase != valueUntracked {
		return
	}
	fn(&Cx{w: w, view: view, direction: cx.direction, th: cx.th})
	if !w.isClosingOrClosed() && w.views[view] != nil {
		w.afterHandler(view, causeEvent, "")
	}
}

// Handle lets other goroutines update a view on the UI thread.
type Handle struct {
	w    *windowRuntime
	view View
	// rerun is the Render or Build run again (verify_notify.go) that made
	// the handle: within that run its operations are no-ops; once it
	// returns, the handle works, as Render may keep it.
	rerun uint64
}

// inert reports whether h was made by the Render or Build being run again.
// Other goroutines' calls on other handles are never suppressed.
func (h *Handle) inert() bool { return h.rerun != 0 && h.w.rerunning.Load() == h.rerun }

// Go runs work on a new goroutine, then applies the update it returns (may
// be nil) on the UI thread like Update. Until that update has run the
// window counts as busy: Agent wait with idle and Headless.Settle wait for
// it, so tests and Agents see the result without polling. Safe from any
// goroutine.
//
//	cx.Handle().Go(func() func(cx *ui.Cx) {
//		entries, err := os.ReadDir(dir) // off the UI thread
//		return func(cx *ui.Cx) { v.entries, v.err = entries, err }
//	})
func (h *Handle) Go(work func() func(cx *Cx)) {
	w := h.w
	if h.inert() {
		return
	}
	w.pending.Add(1)
	go func() {
		update := work()
		w.app.post(func() {
			if !w.closed && update != nil {
				update(&Cx{w: w, view: h.view})
				w.afterHandler(h.view, causeHandle, "")
			}
			// Settle can read pending while the UI thread runs this callback.
			w.pending.Add(-1)
			w.resolveWaiters()
		})
	}()
}

// Update runs fn on the UI thread with a context for the view, then
// re-renders the view unless it embeds Observed. It does not wait for fn to
// run. Safe from any goroutine.
func (h *Handle) Update(fn func(cx *Cx)) {
	// Update must stay inlinable: inlined, the compiler sees fn's closure
	// and keeps the Cx below off the heap. The inert check is in post.
	h.post(func() {
		if h.w.closed {
			return
		}
		fn(&Cx{w: h.w, view: h.view})
		h.w.afterHandler(h.view, causeHandle, "")
	})
}

// post queues f on the UI thread unless h is inert.
//
//go:noinline
func (h *Handle) post(f func()) {
	if h.inert() {
		return
	}
	h.w.app.post(f)
}

// OnNextFrame schedules callback to run once on the UI thread at the start of
// the window's next display frame, receiving the frame's monotonic display
// sampling time. Callback runs before derived values stabilize and before any
// build or paint, so updates to Values or ImageData take effect in the same
// frame; if callback causes no invalidation, the frame skips building, painting
// and GPU submission.
//
// Registering from inside a frame callback schedules for the following frame.
// Safe to call from any goroutine. The returned cancel function is idempotent
// and safe to call from any goroutine. Pending callbacks are automatically
// dropped when the view unmounts or the window closes.
func (h *Handle) OnNextFrame(callback func(frameTime time.Time)) (cancel func()) {
	if h == nil || callback == nil || h.w == nil || h.view == nil || h.w.detached || h.w.verifySource != nil || h.inert() {
		return noopFrameCancel
	}
	entry := &frameCallbackEntry{view: h.view, fn: callback}
	h.w.enqueueFrameCallback(entry)
	return entry.cancel
}
