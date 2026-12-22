//go:build darwin && !ios && arm64

package accesskit

import (
	"slices"
	"sync"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

type macOSCallbacks struct {
	activation uintptr
	factory    uintptr
	action     uintptr
}

type platformProcedures struct {
	callbackOnce   sync.Once
	callbacks      macOSCallbacks
	newAdapter     func(view uintptr, focused bool, callback, userdata uintptr) uintptr
	freeAdapter    func(adapter uintptr)
	updateIfActive func(adapter, factory, userdata uintptr) uintptr
	updateFocus    func(adapter uintptr, focused bool) uintptr
	viewChildren   func(adapter, activation, userdata uintptr) uintptr
	focus          func(adapter, activation, userdata uintptr) uintptr
	hitTest        func(adapter uintptr, x, y float64, activation, userdata uintptr) uintptr
	raiseEvents    func(events uintptr)
}

func (p *platformProcedures) table() []symbolBinding {
	return []symbolBinding{
		{"accesskit_macos_adapter_new", &p.newAdapter},
		{"accesskit_macos_adapter_free", &p.freeAdapter},
		{"accesskit_macos_adapter_update_if_active", &p.updateIfActive},
		{"accesskit_macos_adapter_update_view_focus_state", &p.updateFocus},
		{"accesskit_macos_adapter_view_children", &p.viewChildren},
		{"accesskit_macos_adapter_focus", &p.focus},
		{"accesskit_macos_adapter_hit_test", &p.hitTest},
		{"accesskit_macos_queued_events_raise", &p.raiseEvents},
	}
}

func (p *platformProcedures) optionalTable() []symbolBinding { return nil }

// Adapter owns the AccessKit projection of one NSView. All its methods and the
// macOS C callbacks run on the AppKit main thread. C retains only a numeric
// window token; the registered Go callbacks are shared by all windows.
type Adapter struct {
	library    *Library
	handle     uintptr
	token      uintptr
	handler    platform.Handler
	post       func(func())
	onActivate func()

	root        *platform.AXNode
	mapper      mapper
	active      bool
	nativeReady bool
	dirty       bool

	scale, publishedScale float64
	focused, focusDirty   bool
	raising               int
	inNative              int
	inQuery               bool
	building              bool
	stagedUpdate          *stagedTreeUpdate
	pendingFree           uintptr
}

var adapters struct {
	byToken   map[uintptr]*Adapter
	lastToken uintptr
}

func (l *Library) ensureMacOSCallbacks() macOSCallbacks {
	p := &l.platform
	p.callbackOnce.Do(func() {
		p.callbacks.activation = purego.NewCallback(func(token uintptr) uintptr {
			return guardedUintptrCallback(token, func(tok uintptr) uintptr {
				return activateUpdate(l, tok)
			})
		})
		p.callbacks.factory = purego.NewCallback(func(token uintptr) uintptr {
			return guardedFactory(l, token, func(tok uintptr) uintptr {
				return buildUpdate(l, tok)
			})
		})
		p.callbacks.action = purego.NewCallback(func(request *nativeActionRequest, token uintptr) {
			guardedVoidAction(request, token, func(req *nativeActionRequest, tok uintptr) {
				handleAction(l, req, tok)
			})
		})
		// The pinned non-subclassing macOS adapter never deactivates
		// independently, so there is no deactivation trampoline.
	})
	return p.callbacks
}

// NewAdapter creates the non-subclassing adapter for an NSView. The caller
// must close the adapter before releasing the view. scale is the window's
// backing scale factor and focused combines its key and first responder states.
// When onActivate is non-nil, it runs once when the first accessibility client
// query activates the adapter.
func (l *Library) NewAdapter(view uintptr, focused bool, scale float64, h platform.Handler, post func(func()), onActivate func()) *Adapter {
	callbacks := l.ensureMacOSCallbacks()
	if adapters.byToken == nil {
		adapters.byToken = make(map[uintptr]*Adapter)
	}
	adapters.lastToken++
	a := &Adapter{
		library: l, token: adapters.lastToken, handler: h, post: post, onActivate: onActivate,
		scale: scale, focused: focused,
	}
	adapters.byToken[a.token] = a
	a.handle = l.platform.newAdapter(view, focused, callbacks.action, a.token)
	if a.handle == 0 {
		delete(adapters.byToken, a.token)
		a.token = 0
	}
	return a
}

// Close frees the native adapter and its window registration. If Close runs
// reentrantly while a native AccessKit call borrows the adapter pointer (e.g.
// inside Children/Focus/HitTest or updateIfActive), native teardown is
// deferred until the outermost native call unwinds to prevent heap UAF.
func (a *Adapter) Close() {
	if a.handle == 0 {
		return
	}
	handle := a.handle
	freeFn := a.library.platform.freeAdapter
	a.handle = 0
	a.active = false
	a.nativeReady = false
	a.stagedUpdate = nil
	a.root, a.handler, a.post, a.onActivate = nil, nil, nil, nil
	if !a.building {
		a.mapper = mapper{}
	}
	if freeFn != nil {
		if a.inNative > 0 {
			a.pendingFree = handle
		} else {
			freeFn(handle)
		}
	}
	if a.raising == 0 && a.inNative == 0 {
		delete(adapters.byToken, a.token)
	}
}

func (a *Adapter) enterNative() {
	a.inNative++
}

func (a *Adapter) leaveNative() {
	a.inNative--
	if a.inNative == 0 {
		if a.pendingFree != 0 {
			handle := a.pendingFree
			a.pendingFree = 0
			if a.library != nil && a.library.platform.freeAdapter != nil {
				a.library.platform.freeAdapter(handle)
			}
		}
		if a.raising == 0 && a.handle == 0 {
			delete(adapters.byToken, a.token)
		}
	}
}

// Publishes reports whether an accessibility client has activated this adapter.
func (a *Adapter) Publishes() bool {
	return a.handle != 0 && a.active
}

// Pending reports whether staged tree or focus changes remain unpublished
// once the native adapter has entered Placeholder or Active state and is idle
// (not inside Update() or an accessibility query).
func (a *Adapter) Pending() bool {
	return a.handle != 0 && a.active && !a.inQuery && a.inNative == 0 && !a.building &&
		((a.nativeReady && a.dirty) || a.focusDirty)
}

// HasRoot reports whether a semantic tree root is currently staged.
func (a *Adapter) HasRoot() bool {
	return a.root != nil
}

// SetRoot stages a tree for the next Update.
func (a *Adapter) SetRoot(root *platform.AXNode) {
	a.root = root
	a.dirty = true
}

// Invalidate requests that the next Update also check focused editor state.
// It reports whether a published editor needs that check.
func (a *Adapter) Invalidate() bool {
	if a.mapper.editor.field == 0 {
		return false
	}
	a.dirty = true
	return true
}

// SetScale stages a new backing scale factor.
func (a *Adapter) SetScale(scale float64) {
	if a.scale != scale {
		a.scale = scale
		a.dirty = true
	}
}

// SetFocused stages the combined view and window focus state.
func (a *Adapter) SetFocused(focused bool) {
	if a.focused != focused {
		a.focused = focused
		a.focusDirty = true
	}
}

// Update pushes staged changes and raises native events. The caller runs it
// after returning from its Handler. While inactive, staged state is retained for
// the first client query so no tree update work is done upfront.
func (a *Adapter) Update() {
	if a.handle == 0 || !a.active || a.inQuery || a.inNative > 0 || a.building {
		return
	}
	if a.focusDirty && !a.focused {
		a.updateFocus()
	}
	if a.handle != 0 && a.active && a.nativeReady && a.dirty {
		a.dirty = false
		prepared, ok := a.prepareUpdate()
		if !ok || a.handle == 0 || !a.active {
			return
		}
		a.stagedUpdate = &prepared
		handle := a.handle
		token := a.token
		fn := a.library.platform.updateIfActive
		factoryCB := a.library.ensureMacOSCallbacks().factory
		// Keep token installed across native update -> raiseEvents handoff so a
		// reentrant Close inside updateIfActive cannot drop byToken before raise.
		a.raising++
		events := func() uintptr {
			a.enterNative()
			defer a.leaveNative()
			return fn(handle, factoryCB, token)
		}()
		a.stagedUpdate = nil
		a.finishRaise(events)
	}
	if a.handle != 0 && a.active && a.focusDirty {
		// On activation, notify focus after publishing the current node.
		a.updateFocus()
	}
}

// SyncFocus pushes any staged focus state to the native adapter without raising
// an accessibility tree update.
func (a *Adapter) SyncFocus() {
	if a.handle != 0 && a.focusDirty && !a.inQuery && a.inNative == 0 && !a.building {
		a.updateFocus()
	}
}

func (a *Adapter) ensureActive() {
	if a.active {
		return
	}
	a.active = true
	if a.onActivate != nil {
		a.onActivate()
	}
}

func (a *Adapter) prepareQuery() bool {
	if a.handle == 0 || a.inQuery || a.inNative > 0 || a.building {
		return false
	}
	a.inQuery = true
	a.ensureActive()
	if a.handle != 0 && a.focusDirty {
		a.updateFocus()
	}
	if a.handle == 0 {
		a.inQuery = false
		return false
	}
	return true
}

func (a *Adapter) updateFocus() {
	if a.handle == 0 || a.inNative > 0 || a.building {
		return
	}
	a.focusDirty = false
	handle := a.handle
	focused := a.focused
	fn := a.library.platform.updateFocus
	a.raising++
	events := func() uintptr {
		a.enterNative()
		defer a.leaveNative()
		return fn(handle, focused)
	}()
	a.finishRaise(events)
}

func (a *Adapter) finishRaise(events uintptr) {
	if events != 0 {
		// The queue can hold the Rust context even after a reentrant close.
		// Keep the token installed until it releases that context, so any
		// synchronous action callback can still free its request.
		a.library.platform.raiseEvents(events)
	}
	a.raising--
	if a.raising == 0 && a.inNative == 0 && a.handle == 0 {
		delete(adapters.byToken, a.token)
	}
}

// Children returns an autoreleased NSArray supplied by AccessKit.
func (a *Adapter) Children() uintptr {
	if !a.prepareQuery() {
		return 0
	}
	defer func() { a.inQuery = false }()
	handle, token := a.handle, a.token
	fn := a.library.platform.viewChildren
	activationCB := a.library.ensureMacOSCallbacks().activation
	res := func() uintptr {
		a.enterNative()
		defer a.leaveNative()
		return fn(handle, activationCB, token)
	}()
	if a.handle == 0 {
		return 0
	}
	return res
}

// Focus returns an autoreleased NSObject supplied by AccessKit.
func (a *Adapter) Focus() uintptr {
	if !a.prepareQuery() {
		return 0
	}
	defer func() { a.inQuery = false }()
	handle, token := a.handle, a.token
	fn := a.library.platform.focus
	activationCB := a.library.ensureMacOSCallbacks().activation
	res := func() uintptr {
		a.enterNative()
		defer a.leaveNative()
		return fn(handle, activationCB, token)
	}()
	if a.handle == 0 {
		return 0
	}
	return res
}

// HitTest takes an AppKit screen point. The native adapter converts the point
// to flipped view coordinates and applies the inverse root transform.
func (a *Adapter) HitTest(x, y float64) uintptr {
	if !a.prepareQuery() {
		return 0
	}
	defer func() { a.inQuery = false }()
	handle, token := a.handle, a.token
	fn := a.library.platform.hitTest
	activationCB := a.library.ensureMacOSCallbacks().activation
	res := func() uintptr {
		a.enterNative()
		defer a.leaveNative()
		return fn(handle, x, y, activationCB, token)
	}()
	if a.handle == 0 {
		return 0
	}
	return res
}

func activateUpdate(_ *Library, token uintptr) uintptr {
	a := adapters.byToken[token]
	if a == nil || a.handle == 0 {
		return 0
	}
	a.ensureActive()
	if a.handle == 0 {
		return 0
	}
	if a.root == nil {
		a.mapper = mapper{}
		a.nativeReady = true
		return 0
	}
	a.dirty = false
	prepared, ok := a.prepareUpdate()
	if !ok || a.handle == 0 {
		if a.handle != 0 {
			a.nativeReady = true
		}
		return 0
	}
	if a.root == nil {
		a.mapper = mapper{}
		a.nativeReady = true
		return 0
	}
	a.nativeReady = true
	a.publishedScale = prepared.scale
	return a.library.common.makeUpdate(prepared.update, prepared.scale)
}

func (a *Adapter) prepareUpdate() (stagedTreeUpdate, bool) {
	if a.handle == 0 || !a.active {
		return stagedTreeUpdate{}, false
	}
	scale := a.scale
	var textLines func(string) (platform.AccessibleText, bool)
	if h, ok := a.handler.(platform.TextLinesHandler); ok {
		textLines = func(id string) (platform.AccessibleText, bool) {
			tx, ok := h.TextLines(id)
			if a.handle == 0 {
				return platform.AccessibleText{}, false
			}
			return tx, ok
		}
	}
	a.building = true
	update := a.mapper.update(a.root, textLines)
	a.building = false
	if a.handle == 0 || !a.active {
		a.mapper = mapper{}
		return stagedTreeUpdate{}, false
	}
	if scale != a.publishedScale {
		if !slices.ContainsFunc(update.nodes, func(n node) bool { return n.id == rootID }) {
			if rootEntry := a.mapper.byID[rootID]; rootEntry != nil {
				update.nodes = append(update.nodes, rootEntry.node)
			}
		}
	}
	return stagedTreeUpdate{update: update, scale: scale}, true
}

func buildUpdate(l *Library, token uintptr) uintptr {
	a := adapters.byToken[token]
	if a == nil {
		if l == nil {
			return 0
		}
		return l.common.minimalUpdate()
	}
	lib := a.library
	if lib == nil {
		lib = l
	}
	if a.stagedUpdate != nil {
		u := *a.stagedUpdate
		a.stagedUpdate = nil
		if a.handle == 0 || !a.active {
			return lib.common.minimalUpdate()
		}
		a.publishedScale = u.scale
		return lib.common.makeUpdate(u.update, u.scale)
	}
	if a.handle == 0 || !a.active || a.root == nil {
		return lib.common.minimalUpdate()
	}
	a.dirty = false
	prepared, ok := a.prepareUpdate()
	if !ok {
		return lib.common.minimalUpdate()
	}
	a.publishedScale = prepared.scale
	return lib.common.makeUpdate(prepared.update, prepared.scale)
}

func handleAction(l *Library, request *nativeActionRequest, token uintptr) {
	// The adapter or pending event queue keeps this token registered for
	// the lifetime of the native context that can call back.
	a := adapters.byToken[token]
	if a == nil {
		if request != nil && l != nil && l.common.actionRequestFree != nil {
			l.common.actionRequestFree(request)
		}
		return
	}
	copied, ok := request.copy()
	a.library.common.actionRequestFree(request)
	if !ok || a.handle == 0 || a.post == nil {
		return
	}
	op, ok := a.mapper.action(copied)
	if ok {
		a.post(func() { a.perform(op) })
	}
}

func (a *Adapter) perform(op operation) {
	if a.handle == 0 || !a.mapper.liveAction(op, a.root, a.handler) {
		return
	}
	switch op.name {
	case "set_value":
		if h, ok := a.handler.(platform.AXValueHandler); ok {
			h.AXSetValue(op.id, op.value)
		}
	case "select_text", "replace_text":
		state, ok := a.handler.TextState()
		if !ok || state.MarkStart >= 0 {
			return
		}
		if op.name == "replace_text" {
			a.handler.ReplaceText(state.SelStart, state.SelEnd, op.value)
		} else if state.Text == op.text {
			a.handler.SelectText(op.anchor, op.caret)
		}
	default:
		a.handler.AXAction(op.id, op.name)
	}
}
