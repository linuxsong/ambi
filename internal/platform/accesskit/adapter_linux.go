//go:build linux && !android && (amd64 || arm64)

package accesskit

import (
	"image"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// UnixAdapter owns the AccessKit tree for one window. Outside the native
// callbacks it is used only from the window's UI thread.
type UnixAdapter struct {
	library          *Library
	handler          platform.Handler
	post             func(func())
	changed          func()
	monitor          *registryMonitor
	observeListeners listenerObserver

	registration *unixRegistration
	handle       uintptr
	nativeEpoch  uint64
	publishing   uint64
	activeEpoch  uint64

	root           *platform.AXNode
	mapper         mapper
	dirty          bool
	announceOnly   bool
	scale          float64
	focused        bool
	publishedFocus bool
	outer, inner   image.Rectangle
	hasBounds      bool

	inNative           int
	building           bool
	pendingReset       bool
	pendingBounds      bool
	stagedUpdate       *stagedTreeUpdate
	pendingDeleteToken uintptr
	pendingFree        uintptr
}

type unixCallbacks struct{ activation, deactivation, action, factory uintptr }

// Each native adapter gets its own token and epoch. An in-flight callback
// cannot advance the epoch of a replacement even if it already has the token.
type unixRegistration struct {
	adapter *UnixAdapter
	token   uintptr
	epoch   atomic.Uint64
	closed  atomic.Bool
	actions atomic.Pointer[actionSnapshot]
}

var unixAdapterTokens sync.Map // uintptr -> *unixRegistration
var nextUnixAdapterToken atomic.Uintptr

// NewUnixAdapter registers a window. Native callbacks post publication and
// action notifications to the owner; closing the adapter invalidates the token.
func (l *Library) NewUnixAdapter(handler platform.Handler, scale float64, post func(func()), changed func(), observe listenerObserver) *UnixAdapter {
	p := &l.platform
	p.callbackOnce.Do(func() {
		p.callbacks.activation = purego.NewCallback(func(token uintptr) uintptr {
			return guardedUintptrCallback(token, func(tok uintptr) uintptr {
				notifyUnixPublication(tok, true)
				return 0 // Pending until the UI provides the first tree.
			})
		})
		p.callbacks.deactivation = purego.NewCallback(func(token uintptr) {
			guardedVoidCallback(token, func(tok uintptr) {
				notifyUnixPublication(tok, false)
			})
		})
		p.callbacks.action = purego.NewCallback(func(request *nativeActionRequest, token uintptr) {
			guardedVoidAction(request, token, func(req *nativeActionRequest, tok uintptr) {
				dispatchUnixAction(l, req, tok)
			})
		})
		p.callbacks.factory = purego.NewCallback(func(token uintptr) uintptr {
			return guardedFactory(l, token, buildUnixUpdate)
		})
	})
	a := &UnixAdapter{
		library: l, handler: handler, scale: scale, post: post, changed: changed,
		monitor: &unixRegistry, observeListeners: observe,
	}
	a.register()
	return a
}

func (a *UnixAdapter) register() {
	r := &unixRegistration{adapter: a, token: nextUnixAdapterToken.Add(1)}
	a.registration = r
	unixAdapterTokens.Store(r.token, r)
	p := &a.library.platform
	c := p.callbacks
	a.handle = p.newAdapter(c.activation, r.token, c.action, r.token, c.deactivation, r.token)
}

func notifyUnixPublication(token uintptr, enabled bool) {
	entry, live := unixAdapterTokens.Load(token)
	if !live {
		return
	}
	r := entry.(*unixRegistration)
	if r.closed.Load() {
		return
	}
	a := r.adapter
	epoch := r.epoch.Add(1)
	a.post(func() {
		if a.registration != r || epoch != r.epoch.Load() {
			return
		}
		a.monitor.remove(r)
		a.setPublication(0)
		a.nativeEpoch = 0
		if !enabled || a.activeEpoch != epoch {
			a.activeEpoch = 0
		}
		if enabled {
			a.nativeEpoch = epoch
			a.monitor.add(r)
			a.registryChanged(r)
		}
	})
}

// registryChanged runs on the UI thread. Read the latest snapshot even if a
// task was posted for a previous transition in the listener count.
func (a *UnixAdapter) registryChanged(r *unixRegistration) {
	if r == nil || a.registration != r || a.nativeEpoch != r.epoch.Load() {
		return
	}
	if a.inNative > 0 || a.building {
		a.post(func() { a.registryChanged(r) })
		return
	}
	listeners, ready := a.monitor.count(r)
	if ready && listeners > 0 {
		a.setPublication(a.nativeEpoch)
		return
	}
	a.setPublication(0)
	if ready && a.activeEpoch == a.nativeEpoch && a.nativeEpoch != 0 {
		// Invalidate the old token before freeing it. The replacement starts
		// a fresh watch only once Rust confirms activation on the bus.
		a.Close()
		a.register()
		handle := a.handle
		a.enterNative()
		a.library.platform.updateWindowFocus(handle, a.focused)
		a.leaveNative()
		a.publishedFocus = a.focused
		if a.hasBounds {
			a.sendWindowBounds()
		}
	}
}

func (a *UnixAdapter) setPublication(epoch uint64) {
	if a.publishing != epoch {
		a.publishing = epoch
		a.registration.actions.Store(nil)
		a.reset()
		a.changed()
	}
}

func (a *UnixAdapter) reset() {
	a.root, a.dirty, a.announceOnly = nil, false, false
	// A numeric ID from an older publication must never address a different
	// element, even if an AT-SPI client queues an action during reactivation.
	a.mapper = mapper{next: a.mapper.next}
}

func (a *UnixAdapter) Close() {
	if a.handle == 0 {
		return
	}
	r := a.registration
	if r != nil {
		r.closed.Store(true)
		if a.inNative > 0 {
			a.pendingDeleteToken = r.token
		}
		a.monitor.remove(r)
	}
	handle := a.handle
	freeFn := a.library.platform.freeAdapter
	a.registration, a.handle, a.publishing = nil, 0, 0
	a.nativeEpoch, a.activeEpoch = 0, 0
	a.stagedUpdate = nil
	a.pendingBounds = false
	if a.building {
		a.root, a.dirty = nil, false
		a.pendingReset = true
	} else {
		a.reset()
	}
	if freeFn != nil {
		if a.inNative > 0 {
			a.pendingFree = handle
		} else {
			freeFn(handle)
		}
	}
	if r != nil && a.inNative == 0 {
		unixAdapterTokens.Delete(r.token)
	}
}

func (a *UnixAdapter) enterNative() {
	a.inNative++
}

func (a *UnixAdapter) leaveNative() {
	a.inNative--
	if a.inNative == 0 {
		if a.pendingFree != 0 {
			handle := a.pendingFree
			a.pendingFree = 0
			if a.library != nil && a.library.platform.freeAdapter != nil {
				a.library.platform.freeAdapter(handle)
			}
		}
		if a.pendingDeleteToken != 0 {
			unixAdapterTokens.Delete(a.pendingDeleteToken)
			a.pendingDeleteToken = 0
		}
		if a.handle != 0 && a.pendingBounds && !a.building {
			a.sendWindowBounds()
		}
	}
}

func (a *UnixAdapter) Publishes() bool {
	return a.currentPublication()
}

func (a *UnixAdapter) currentPublication() bool {
	return a.handle != 0 && a.registration != nil && a.publishing != 0 && a.publishing == a.registration.epoch.Load()
}

func (a *UnixAdapter) SetRoot(root *platform.AXNode) {
	if a.Publishes() {
		a.root, a.dirty = root, true
	}
}

func (a *UnixAdapter) SetWindowBounds(outer, inner image.Rectangle) {
	if a.hasBounds && a.outer == outer && a.inner == inner {
		return
	}
	a.outer, a.inner, a.hasBounds = outer, inner, true
	a.sendWindowBounds()
}

func (a *UnixAdapter) sendWindowBounds() {
	if a.handle == 0 {
		a.pendingBounds = false
		return
	}
	if a.inNative > 0 || a.building {
		a.pendingBounds = true
		return
	}
	a.pendingBounds = false
	convert := func(r image.Rectangle) rect {
		return rect{float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)}
	}
	handle := a.handle
	fn := a.library.platform.setWindowBounds
	a.enterNative()
	fn(handle, convert(a.outer), convert(a.inner))
	a.leaveNative()
}

func (a *UnixAdapter) SetFocused(focused bool) {
	a.focused = focused
	// A static window may never produce another frame. Only defer focus
	// acquisition when the native tree is missing or about to change.
	if !focused || a.currentPublication() && a.root != nil && !a.dirty {
		a.syncFocus()
	}
}

func (a *UnixAdapter) syncFocus() {
	if a.focused == a.publishedFocus || a.handle == 0 || a.inNative > 0 || a.building {
		return
	}
	a.publishedFocus = a.focused
	a.enterNative()
	a.library.platform.updateWindowFocus(a.handle, a.focused)
	a.leaveNative()
}

// Announce updates the adapter's internal live-region status slot without
// mutating the caller's AXNode tree. Same-text repeats perform two independent
// updateIfActive calls (clear then re-emit) so Orca announces each occurrence
// without appending numeric suffixes.
func (a *UnixAdapter) Announce(message string, assertive bool) {
	if message == "" || !a.currentPublication() {
		return
	}
	a.mapper.enqueueAnnouncement(message, assertive)
	a.flushAnnouncements()
}

// ClearAnnouncements discards any pending announcement steps.
func (a *UnixAdapter) ClearAnnouncements() {
	a.mapper.clearAnnouncements()
}

func (a *UnixAdapter) flushAnnouncements() {
	for a.currentPublication() && a.root != nil && a.inNative == 0 && !a.building && a.mapper.hasPendingAnnouncement() {
		before := len(a.mapper.announce.queue)
		if !a.dirty && a.mapper.canUpdateAnnounceOnly() {
			handle := a.handle
			token := a.registration.token
			fn := a.library.platform.updateIfActive
			factoryCB := a.library.platform.callbacks.factory
			func() {
				a.announceOnly = true
				a.enterNative()
				defer func() {
					a.announceOnly = false
					a.leaveNative()
				}()
				fn(handle, factoryCB, token)
			}()
		} else {
			prepared, ok := a.prepareUnixUpdate()
			if !ok || !a.currentPublication() {
				break
			}
			a.stagedUpdate = &prepared
			handle := a.handle
			token := a.registration.token
			fn := a.library.platform.updateIfActive
			factoryCB := a.library.platform.callbacks.factory
			func() {
				a.enterNative()
				defer a.leaveNative()
				fn(handle, factoryCB, token)
			}()
			if a.stagedUpdate != nil {
				// Native updateIfActive skipped factory (async deactivation race):
				// discard the unconsumed delta and reset the unpublished mapper state
				// while preserving queued announcements so recovery emits a complete tree.
				a.stagedUpdate = nil
				a.mapper.resetUnpublishedTree()
				a.dirty = true
				break
			}
		}
		if len(a.mapper.announce.queue) >= before {
			break
		}
	}
}

// Update is called after the frame handler returns. Tree construction (including
// TextLines queries) completes on Go's side before entering the native adapter
// update so a reentrant Close inside TextLines never borrows or frees the native
// adapter mid-update.
func (a *UnixAdapter) Update() {
	if !a.currentPublication() || a.root == nil || a.inNative > 0 || a.building {
		return
	}
	if a.dirty || a.mapper.editor.field != 0 || len(a.mapper.textFields) != 0 {
		prepared, ok := a.prepareUnixUpdate()
		if !ok || !a.currentPublication() {
			return
		}
		a.stagedUpdate = &prepared
		handle := a.handle
		token := a.registration.token
		fn := a.library.platform.updateIfActive
		factoryCB := a.library.platform.callbacks.factory
		func() {
			a.enterNative()
			defer a.leaveNative()
			fn(handle, factoryCB, token)
		}()
		if a.stagedUpdate != nil {
			a.stagedUpdate = nil
			a.mapper.resetUnpublishedTree()
			a.dirty = true
			return
		}
	}
	a.flushAnnouncements()
	if a.currentPublication() {
		a.syncFocus()
	}
}

type unixTextGuard struct {
	adapter   *UnixAdapter
	focused   platform.TextLinesHandler
	unfocused platform.UnfocusedTextLinesHandler
}

func (g unixTextGuard) TextLines(id string) (platform.AccessibleText, bool) {
	if g.focused == nil || !g.adapter.currentPublication() {
		return platform.AccessibleText{}, false
	}
	tx, ok := g.focused.TextLines(id)
	if !g.adapter.currentPublication() {
		return platform.AccessibleText{}, false
	}
	return tx, ok
}

func (g unixTextGuard) UnfocusedTextLines(id string, previous platform.UnfocusedText) (platform.UnfocusedText, bool) {
	if g.unfocused == nil || !g.adapter.currentPublication() {
		return platform.UnfocusedText{}, false
	}
	tx, ok := g.unfocused.UnfocusedTextLines(id, previous)
	if !g.adapter.currentPublication() {
		return platform.UnfocusedText{}, false
	}
	return tx, ok
}

func (a *UnixAdapter) prepareUnixUpdate() (stagedTreeUpdate, bool) {
	if !a.currentPublication() || a.root == nil {
		return stagedTreeUpdate{}, false
	}
	focused, hasFocused := a.handler.(platform.TextLinesHandler)
	unfocused, hasUnfocused := a.handler.(platform.UnfocusedTextLinesHandler)
	guard := unixTextGuard{adapter: a, focused: focused, unfocused: unfocused}
	var fHandler platform.TextLinesHandler
	if hasFocused {
		fHandler = guard
	}
	var uHandler platform.UnfocusedTextLinesHandler
	if hasUnfocused {
		uHandler = guard
	}
	a.dirty = false
	a.building = true
	update := a.mapper.updateUnixWithAnnounce(a.root, fHandler, uHandler, false)
	a.building = false
	if a.pendingReset || !a.currentPublication() {
		a.pendingReset = false
		a.reset()
		if a.handle != 0 && a.pendingBounds && a.inNative == 0 {
			a.sendWindowBounds()
		}
		return stagedTreeUpdate{}, false
	}
	if a.handle != 0 && a.pendingBounds && a.inNative == 0 {
		a.sendWindowBounds()
	}
	return stagedTreeUpdate{update: update, scale: a.scale}, true
}

func buildUnixUpdate(token uintptr) uintptr {
	entry, live := unixAdapterTokens.Load(token)
	if !live {
		return 0
	}
	r := entry.(*unixRegistration)
	a := r.adapter
	a.activeEpoch = r.epoch.Load()
	if a.stagedUpdate != nil {
		u := *a.stagedUpdate
		a.stagedUpdate = nil
		if !a.currentPublication() {
			return a.library.common.minimalUpdate()
		}
		if u.update.root == 0 {
			a.mapper.applyAnnounceSlot(&u.update)
		}
		a.mapper.publishActions(&r.actions)
		return a.library.common.makeUpdate(u.update, u.scale)
	}
	if !a.currentPublication() {
		// Rust may have entered Pending after Update checked the epoch. Its
		// factory must return an owned update even when the staged tree expired.
		return a.library.common.minimalUpdate()
	}
	if a.announceOnly && !a.dirty && a.mapper.canUpdateAnnounceOnly() {
		return a.library.common.makeUpdate(a.mapper.slotOnlyUpdate(), a.scale)
	}
	prepared, ok := a.prepareUnixUpdate()
	if !ok {
		return a.library.common.minimalUpdate()
	}
	if prepared.update.root == 0 {
		a.mapper.applyAnnounceSlot(&prepared.update)
	}
	a.mapper.publishActions(&r.actions)
	return a.library.common.makeUpdate(prepared.update, prepared.scale)
}

func dispatchUnixAction(l *Library, request *nativeActionRequest, token uintptr) {
	entry, live := unixAdapterTokens.Load(token)
	if !live {
		l.common.actionRequestFree(request)
		return
	}
	r := entry.(*unixRegistration)
	epoch := r.epoch.Load()
	snapshot := r.actions.Load()
	req, ok := request.copy()
	l.common.actionRequestFree(request)
	if ok && snapshot != nil && !r.closed.Load() {
		req.snapshot = snapshot
		r.adapter.post(func() { r.adapter.perform(r, epoch, req) })
	}
}

func (a *UnixAdapter) perform(registration *unixRegistration, epoch uint64, request actionRequest) {
	if a.registration != registration || a.publishing != epoch || !a.currentPublication() {
		return
	}
	op, ok := a.mapper.action(request)
	if !ok || !a.mapper.liveAction(op, a.root, a.handler) {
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
