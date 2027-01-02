//go:build linux && !android && (amd64 || arm64)

package accesskit

import (
	"image"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

type unixTxState uint8

const (
	unixTxNone unixTxState = iota
	unixTxPending
	unixTxCommitted
	unixTxRejected
)

type unixStagedTx struct {
	state         unixTxState
	slotOnly      bool
	expectedEpoch uint64
	update        treeUpdate
	scale         float64
}

type safepointAction uint8

const (
	safepointDone safepointAction = iota
	safepointReset
	safepointBounds
	safepointBlur
	safepointTreeUpdate
	safepointAnnounceSlot
	safepointAnnounceWithTree
	safepointFocus
)

// UnixAdapter owns the AccessKit tree for one window. Outside the native
// callbacks it is used only from the window's UI thread.
type UnixAdapter struct {
	nativeLease
	library          *Library
	handler          platform.Handler
	post             func(func())
	changed          func()
	monitor          *registryMonitor
	observeListeners listenerObserver

	registration *unixRegistration
	nativeEpoch  uint64
	publishing   uint64
	activeEpoch  uint64

	root           *platform.AXNode
	mapper         mapper
	dirty          bool
	scale          float64
	focused        bool
	publishedFocus bool
	outer, inner   image.Rectangle
	hasBounds      bool

	pendingUpdate bool
	pendingReset  bool
	pendingBounds bool
	pendingNotify func()
	tx            unixStagedTx
}

type unixCallbacks struct{ activation, deactivation, action, factory uintptr }

// Each native adapter gets its own token and epoch. An in-flight callback
// cannot advance the epoch of a replacement even if it already has the token.
// post is copied from UnixAdapter.post at registration time and never mutates.
type unixRegistration struct {
	adapter *UnixAdapter
	post    func(func())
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
			return guardedUintptrCallback(token, buildUnixUpdate)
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
	r := &unixRegistration{
		adapter: a,
		post:    a.post,
		token:   nextUnixAdapterToken.Add(1),
	}
	a.registration = r
	unixAdapterTokens.Store(r.token, r)
	p := &a.library.platform
	c := p.callbacks
	a.leaseOpen(p.newAdapter(c.activation, r.token, c.action, r.token, c.deactivation, r.token))
	if a.handle == 0 {
		r.closed.Store(true)
		unixAdapterTokens.Delete(r.token)
		a.registration = nil
	}
}

func deleteUnixToken(token uintptr) {
	unixAdapterTokens.Delete(token)
}

func (a *UnixAdapter) freeFunc() func(uintptr) {
	if a.library == nil {
		return nil
	}
	return a.library.platform.freeAdapter
}

func (a *UnixAdapter) leaveProtected() {
	if a.depth == 1 && a.pendingReset {
		a.pendingReset = false
		a.reset()
	}
	a.leaseLeave(false, a.freeFunc(), deleteUnixToken)
}

func (a *UnixAdapter) drainPendingNotify() {
	for a.pendingNotify != nil && !a.leaseBusy() {
		fn := a.pendingNotify
		a.pendingNotify = nil
		fn()
	}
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
	epoch := r.epoch.Add(1)
	if r.post == nil {
		return
	}
	a := r.adapter
	var deliver func()
	deliver = func() {
		if a.registration != r || epoch != r.epoch.Load() {
			return
		}
		if a.leaseBusy() {
			a.pendingNotify = deliver
			return
		}
		a.monitor.remove(r)
		a.nativeEpoch = 0
		if !enabled || a.activeEpoch != epoch {
			a.activeEpoch = 0
		}
		a.setPublication(0)
		if a.registration != r || epoch != r.epoch.Load() {
			return
		}
		if enabled {
			a.nativeEpoch = epoch
			a.monitor.add(r)
			a.registryChanged(r)
		}
	}
	r.post(deliver)
}

// registryChanged runs on the UI thread. Read the latest snapshot even if a
// task was posted for a previous transition in the listener count.
func (a *UnixAdapter) registryChanged(r *unixRegistration) {
	if r == nil || a.registration != r || a.nativeEpoch != r.epoch.Load() {
		return
	}
	if a.leaseBusy() {
		a.pendingNotify = func() { a.registryChanged(r) }
		return
	}
	listeners, ready := a.monitor.count(r)
	if ready && listeners > 0 {
		a.setPublication(a.nativeEpoch)
		return
	}
	a.setPublication(0)
	if a.registration != r || a.nativeEpoch != r.epoch.Load() || a.publishing != 0 {
		return
	}
	listeners, ready = a.monitor.count(r)
	if !ready || listeners > 0 {
		return
	}
	if a.activeEpoch == a.nativeEpoch && a.nativeEpoch != 0 {
		// Invalidate the old token before freeing it. The replacement starts
		// a fresh watch only once Rust confirms activation on the bus.
		a.Close()
		a.register()
		if a.handle == 0 {
			return
		}
		if a.hasBounds {
			a.pendingBounds = true
		}
		func() {
			a.leaseEnter()
			defer a.leaveProtected()
			a.sendFocusSnapshot(a.focused)
		}()
		a.flushAtSafepoint()
	}
}

func (a *UnixAdapter) setPublication(epoch uint64) {
	if a.publishing != epoch {
		a.publishing = epoch
		if a.registration != nil {
			a.registration.actions.Store(nil)
		}
		a.reset()
		a.changed()
	}
}

func (a *UnixAdapter) reset() {
	a.root, a.dirty, a.pendingUpdate = nil, false, false
	// A numeric ID from an older publication must never address a different
	// element, even if an AT-SPI client queues an action during reactivation.
	a.mapper = mapper{next: a.mapper.next}
}

// Close releases the native adapter and invalidates its callback token while
// retaining post, observeListeners, and library for deferred unwind cleanup.
func (a *UnixAdapter) Close() {
	if a.handle == 0 {
		return
	}
	var token uintptr
	if r := a.registration; r != nil {
		r.closed.Store(true)
		a.monitor.remove(r)
		token = r.token
	}
	a.registration = nil
	a.publishing, a.nativeEpoch, a.activeEpoch = 0, 0, 0
	a.pendingUpdate, a.pendingBounds = false, false
	a.pendingNotify = nil
	a.tx = unixStagedTx{}
	if a.leaseBusy() {
		a.root, a.dirty = nil, false
		a.pendingReset = true
	} else {
		a.reset()
	}
	a.leaseClose(token, false, a.freeFunc(), deleteUnixToken)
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
		if root == nil {
			a.pendingUpdate = false
		}
	}
}

func (a *UnixAdapter) SetWindowBounds(outer, inner image.Rectangle) {
	if a.hasBounds && a.outer == outer && a.inner == inner {
		return
	}
	a.outer, a.inner, a.hasBounds = outer, inner, true
	if a.handle == 0 {
		a.pendingBounds = false
		return
	}
	a.pendingBounds = true
	a.flushAtSafepoint()
}

func (a *UnixAdapter) SetFocused(focused bool) {
	a.focused = focused
	// A static window may never produce another frame. Only defer focus
	// acquisition when the native tree is missing or about to change.
	if !focused || a.currentPublication() && a.root != nil && !a.dirty {
		a.flushAtSafepoint()
	}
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
	a.flushAtSafepoint()
}

// ClearAnnouncements discards any pending announcement steps.
func (a *UnixAdapter) ClearAnnouncements() {
	a.mapper.clearAnnouncements()
}

// Update is called after the frame handler returns. Tree construction (including
// TextLines queries) completes before entering updateIfActive so a reentrant
// Close inside TextLines never enters the native adapter mid-update.
func (a *UnixAdapter) Update() {
	if a.currentPublication() && a.root != nil {
		a.pendingUpdate = true
	}
	a.flushAtSafepoint()
}

// flushAtSafepoint drains staged transitions under a single native lease.
// The per-call budget bounds work per UI turn; when more work remains,
// it schedules a follow-up turn after releasing the lease (supporting both
// synchronous and asynchronous post callbacks). Eventual convergence after
// concurrent epoch advances relies on a non-nil UI-thread post callback.
func (a *UnixAdapter) flushAtSafepoint() {
	if a.leaseBusy() {
		return
	}
	a.drainPendingNotify()
	if a.leaseBusy() || a.handle == 0 {
		return
	}
	needMore := a.runSafepointProtected()
	a.drainPendingNotify()
	if needMore && a.handle != 0 && a.post != nil {
		a.post(a.flushAtSafepoint)
	}
}

func (a *UnixAdapter) runSafepointProtected() bool {
	a.leaseEnter()
	defer a.leaveProtected()
	budget := max(16, len(a.mapper.announce.queue)+16)
	nativeRejected := false
	for range budget {
		act := a.planSafepointAction(nativeRejected)
		if act == safepointDone {
			a.pendingUpdate = false
			return false
		}
		if a.executeSafepointAction(act) {
			nativeRejected = true
		}
	}
	return a.handle != 0 && a.planSafepointAction(nativeRejected) != safepointDone
}

func (a *UnixAdapter) planSafepointAction(nativeRejected bool) safepointAction {
	if a.pendingReset {
		return safepointReset
	}
	if a.handle == 0 {
		return safepointDone
	}
	if a.pendingBounds {
		return safepointBounds
	}
	if !a.focused && a.publishedFocus {
		return safepointBlur
	}
	if !nativeRejected && a.currentPublication() && a.root != nil {
		if a.pendingUpdate {
			return safepointTreeUpdate
		}
		if a.mapper.hasPendingAnnouncement() {
			if !a.dirty && a.mapper.canUpdateAnnounceOnly() {
				return safepointAnnounceSlot
			}
			return safepointAnnounceWithTree
		}
		if a.focused && !a.publishedFocus && !a.dirty {
			return safepointFocus
		}
	}
	return safepointDone
}

func (a *UnixAdapter) executeSafepointAction(act safepointAction) bool {
	switch act {
	case safepointDone:
	case safepointReset:
		a.pendingReset = false
		a.reset()
	case safepointBounds:
		a.sendBoundsSnapshot()
	case safepointBlur:
		a.sendFocusSnapshot(false)
	case safepointFocus:
		a.sendFocusSnapshot(true)
	case safepointTreeUpdate:
		a.pendingUpdate = false
		if !a.dirty && a.mapper.editor.field == 0 && len(a.mapper.textFields) == 0 {
			return false
		}
		return a.runUnixTreeUpdate()
	case safepointAnnounceSlot:
		return a.runUnixSlotUpdate()
	case safepointAnnounceWithTree:
		return a.runUnixTreeUpdate()
	}
	return false
}

func (a *UnixAdapter) sendBoundsSnapshot() {
	a.pendingBounds = false
	outer, inner := a.outer, a.inner
	handle := a.handle
	fn := a.library.platform.setWindowBounds
	convert := func(r image.Rectangle) rect {
		return rect{float64(r.Min.X), float64(r.Min.Y), float64(r.Max.X), float64(r.Max.Y)}
	}
	fn(handle, convert(outer), convert(inner))
}

func (a *UnixAdapter) sendFocusSnapshot(focused bool) {
	a.publishedFocus = focused
	handle := a.handle
	a.library.platform.updateWindowFocus(handle, focused)
}

func (a *UnixAdapter) updateAborted() bool {
	return a.pendingReset || !a.currentPublication() || a.handle == 0 || a.root == nil
}

func (a *UnixAdapter) runUnixTreeUpdate() bool {
	prepared, ok := a.prepareUnixUpdate()
	if !ok {
		return false
	}
	a.tx = unixStagedTx{
		state:         unixTxPending,
		expectedEpoch: a.registration.epoch.Load(),
		update:        prepared,
		scale:         a.scale,
	}
	return a.invokeUnixUpdate()
}

func (a *UnixAdapter) runUnixSlotUpdate() bool {
	a.tx = unixStagedTx{
		state:         unixTxPending,
		slotOnly:      true,
		expectedEpoch: a.registration.epoch.Load(),
		scale:         a.scale,
	}
	return a.invokeUnixUpdate()
}

func (a *UnixAdapter) invokeUnixUpdate() bool {
	handle := a.handle
	token := a.registration.token
	fn := a.library.platform.updateIfActive
	factoryCB := a.library.platform.callbacks.factory
	defer func() {
		st, slotOnly := a.tx.state, a.tx.slotOnly
		a.tx = unixStagedTx{}
		if st != unixTxCommitted && !slotOnly && !a.pendingReset && a.handle != 0 {
			a.mapper.resetUnpublishedTree()
			a.dirty = true
		}
	}()
	fn(handle, factoryCB, token)
	return a.tx.state != unixTxCommitted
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

func (a *UnixAdapter) prepareUnixUpdate() (treeUpdate, bool) {
	if !a.currentPublication() || a.root == nil {
		return treeUpdate{}, false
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
	inPrep := true
	defer func() {
		if !inPrep {
			return
		}
		a.tx = unixStagedTx{}
		if !a.pendingReset && a.handle != 0 {
			a.mapper.resetUnpublishedTree()
			a.dirty = true
		}
	}()
	update := a.mapper.updateUnixWithAnnounce(a.root, fHandler, uHandler, false)
	if a.updateAborted() {
		return treeUpdate{}, false
	}
	inPrep = false
	return update, true
}

func buildUnixUpdate(token uintptr) uintptr {
	entry, live := unixAdapterTokens.Load(token)
	if !live {
		return 0
	}
	r := entry.(*unixRegistration)
	a := r.adapter
	if a == nil || a.tx.state != unixTxPending {
		if a != nil && a.library != nil {
			return a.library.common.minimalUpdate()
		}
		return 0
	}
	if !a.currentPublication() || r.epoch.Load() != a.tx.expectedEpoch {
		a.tx.state = unixTxRejected
		return a.library.common.minimalUpdate()
	}
	var preview treeUpdate
	var plan announcePlan
	switch {
	case a.tx.slotOnly:
		preview, plan = a.mapper.previewSlotOnlyUpdate()
	case a.tx.update.root == 0:
		preview, plan = a.mapper.peekAnnounceSlot(a.tx.update)
	default:
		preview = a.tx.update
	}
	out := a.library.common.makeUpdate(preview, a.tx.scale)
	if out == 0 {
		a.tx.state = unixTxRejected
		return 0
	}
	a.mapper.commitAnnounceSlot(plan)
	if snap := a.mapper.buildActionSnapshot(r.actions.Load()); snap != nil {
		r.actions.Store(snap)
	}
	a.activeEpoch = a.tx.expectedEpoch
	a.tx.state = unixTxCommitted
	return out
}

func dispatchUnixAction(l *Library, request *nativeActionRequest, token uintptr) {
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	entry, live := unixAdapterTokens.Load(token)
	if !live {
		if l != nil && l.common.actionRequestFree != nil {
			l.common.actionRequestFree(request)
		}
		return
	}
	r := entry.(*unixRegistration)
	epoch := r.epoch.Load()
	snapshot := r.actions.Load()
	req, ok := request.copy()
	if l != nil && l.common.actionRequestFree != nil {
		l.common.actionRequestFree(request)
	}
	if ok && snapshot != nil && !r.closed.Load() && r.post != nil {
		req.snapshot = snapshot
		r.post(func() { r.adapter.perform(r, epoch, req) })
	}
}

func (a *UnixAdapter) perform(registration *unixRegistration, epoch uint64, request actionRequest) {
	if a.registration != registration || a.publishing != epoch || !a.currentPublication() {
		return
	}
	op, ok := a.mapper.action(request)
	if !ok {
		return
	}
	performOperation(a.handler, &a.mapper, a.root, op)
}
