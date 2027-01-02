//go:build windows && (amd64 || arm64)

package accesskit

import (
	"slices"
	"sync"
	"sync/atomic"

	"github.com/ebitengine/purego"
	"github.com/linuxsong/ambi/internal/platform"
)

// WindowsAdapterOptions configures optional per-window behavior of a Windows
// AccessKit adapter.
type WindowsAdapterOptions struct {
	// RefuseNonClientSupport requests ProviderOptions_RefuseNonClientSupport
	// for Overlay title bar windows (ADR-030 / D1306). When the loaded DLL
	// does not export an optional hook (e.g. official 0.23.2), creation falls
	// back to the standard ServerSideProvider without error.
	RefuseNonClientSupport bool
}

// WindowsAdapter owns the AccessKit UIA projection of one Win32 HWND.
// All methods except the native ActionHandler callback run on the window's UI
// thread. ActionHandler may be invoked on UIA worker threads, so it copies and
// frees the native request before posting execution back to the UI thread.
type WindowsAdapter struct {
	nativeLease
	library      *Library
	registration *windowsRegistration
	handler      platform.Handler
	post         func(func())
	onActivate   func()

	root         *platform.AXNode
	mapper       mapper
	active       bool
	nativeReady  bool
	dirty        bool
	announceOnly bool

	scale, publishedScale float64
	focused, focusDirty   bool
	raising               int
	building              bool
	stagedUpdate          *stagedTreeUpdate
	refuseNonClient       bool
}

type windowsRegistration struct {
	adapter *WindowsAdapter
	library *Library
	post    func(func())
	token   uintptr
	closed  atomic.Bool
	actions atomic.Pointer[actionSnapshot]
}

var (
	windowsAdapterTokens    sync.Map // uintptr -> *windowsRegistration
	nextWindowsAdapterToken atomic.Uintptr
)

// normalizeWMGetObjectID truncates lParam to int32 to match accesskit_windows
// and Win32 OBJID_* conventions on 64-bit Windows.
func normalizeWMGetObjectID(lParam uintptr) int32 {
	return int32(uint32(lParam))
}

func isHandledWMGetObjectID(lParam uintptr) bool {
	objID := normalizeWMGetObjectID(lParam)
	return objID >= 0 || objID == uiaRootObjectID || objID == objIDClient
}

func (l *Library) ensureWindowsCallbacks() windowsCallbacks {
	p := &l.platform
	p.callbackOnce.Do(func() {
		// On Windows, purego.NewCallback delegates to syscall.NewCallback,
		// which strictly requires every callback to return exactly one
		// uintptr-sized result (otherwise it panics at runtime).
		p.callbacks.activation = purego.NewCallback(func(token uintptr) uintptr {
			return guardedUintptrCallback(token, activateWindowsUpdate)
		})
		p.callbacks.factory = purego.NewCallback(func(token uintptr) uintptr {
			return guardedUintptrCallback(token, buildWindowsUpdate)
		})
		p.callbacks.action = purego.NewCallback(func(request *nativeActionRequest, token uintptr) uintptr {
			return guardedUintptrAction(request, token, func(req *nativeActionRequest, tok uintptr) uintptr {
				return dispatchWindowsAction(l, req, tok)
			})
		})
	})
	return p.callbacks
}

// NewWindowsAdapter creates a non-subclassing AccessKit adapter for hwnd.
// It must be called on the UI thread before the window receives WM_GETOBJECT
// so accesskit_windows can initialize UIA ahead of the first query.
// The adapter starts inactive (Publishes() == false) and stays zero-cost until
// the first client WM_GETOBJECT triggers onActivate.
func (l *Library) NewWindowsAdapter(
	hwnd uintptr,
	focused bool,
	scale float64,
	opts WindowsAdapterOptions,
	h platform.Handler,
	post func(func()),
	onActivate func(),
) *WindowsAdapter {
	if scale <= 0 {
		scale = 1
	}
	callbacks := l.ensureWindowsCallbacks()
	a := &WindowsAdapter{
		library:    l,
		handler:    h,
		post:       post,
		onActivate: onActivate,
		scale:      scale,
		focused:    focused,
	}
	r := &windowsRegistration{
		adapter: a,
		library: l,
		post:    post,
		token:   nextWindowsAdapterToken.Add(1),
	}
	a.registration = r
	windowsAdapterTokens.Store(r.token, r)

	p := &l.platform
	if opts.RefuseNonClientSupport {
		switch {
		case p.setRefuseNonClientSupport != nil:
			a.leaseOpen(p.newAdapter(hwnd, focused, callbacks.action, r.token))
			if a.handle != 0 {
				p.setRefuseNonClientSupport(a.handle, true)
				a.refuseNonClient = true
			}
		case p.newAdapterWithOptions != nil:
			a.leaseOpen(p.newAdapterWithOptions(hwnd, focused, windowsAdapterOptionRefuseNonClientSupport, callbacks.action, r.token))
			if a.handle != 0 {
				a.refuseNonClient = true
			}
		default:
			a.leaseOpen(p.newAdapter(hwnd, focused, callbacks.action, r.token))
		}
	} else {
		a.leaseOpen(p.newAdapter(hwnd, focused, callbacks.action, r.token))
	}
	if a.handle == 0 {
		r.closed.Store(true)
		windowsAdapterTokens.Delete(r.token)
		a.registration = nil
	}
	return a
}

func deleteWindowsToken(token uintptr) {
	windowsAdapterTokens.Delete(token)
}

func (a *WindowsAdapter) freeFunc() func(uintptr) {
	if a.library == nil {
		return nil
	}
	return a.library.platform.freeAdapter
}

// Close frees the native adapter and invalidates its callback registration.
// Must be called synchronously on the UI thread while hwnd is still valid
// (e.g. inside window.retire), never deferred until after DestroyWindow.
// If Close runs reentrantly while a native AccessKit call borrows the adapter
// pointer (e.g. inside onActivate or TextLines), native teardown is deferred
// until the outermost native call unwinds to prevent heap UAF.
func (a *WindowsAdapter) Close() {
	if a.handle == 0 {
		return
	}
	var token uintptr
	if r := a.registration; r != nil {
		r.closed.Store(true)
		token = r.token
	}
	a.active = false
	a.nativeReady = false
	a.stagedUpdate = nil
	a.announceOnly = false
	a.registration = nil
	a.refuseNonClient = false
	a.root, a.handler, a.post, a.onActivate = nil, nil, nil, nil
	if !a.building {
		a.mapper = mapper{}
	}
	a.leaseClose(token, false, a.freeFunc(), deleteWindowsToken)
}

// Publishes reports whether a UIA/MSAA client has activated this adapter.
func (a *WindowsAdapter) Publishes() bool {
	return a.handle != 0 && a.active
}

// HasRoot reports whether a semantic tree root is currently staged.
func (a *WindowsAdapter) HasRoot() bool {
	return a.root != nil
}

// Pending reports whether staged tree or focus changes remain unpublished
// (for example, when a COM STA message pump reentered while raising events).
// Its predicate matches what Update() can actually flush once Rust leaves
// State::Inactive and is idle (not raising, in native, or building) so
// Placeholder windows and reentrant flushes never spin wmAmbiAX.
func (a *WindowsAdapter) Pending() bool {
	return a.handle != 0 && a.active && a.raising == 0 && !a.leaseBusy() && !a.building &&
		((a.nativeReady && (a.dirty || a.mapper.hasPendingAnnouncement()) && a.root != nil) || a.focusDirty)
}

// RefuseNonClientSupportActive reports whether the optional
// ProviderOptions::RefuseNonClientSupport hook took effect for this adapter.
func (a *WindowsAdapter) RefuseNonClientSupportActive() bool {
	return a.handle != 0 && a.refuseNonClient
}

// SetRoot stages a semantic tree for the next Update (or immediate activation).
func (a *WindowsAdapter) SetRoot(root *platform.AXNode) {
	a.root = root
	a.dirty = true
}

// Announce queues an announcement step for the adapter's internal live-region
// status slot to be delivered on the next UI safe-point Update. When inactive
// or empty, it returns without allocating.
func (a *WindowsAdapter) Announce(message string, assertive bool) {
	if message == "" || a.handle == 0 || !a.active {
		return
	}
	a.mapper.enqueueAnnouncement(message, assertive)
}

// ClearAnnouncements discards any pending announcement steps without
// disturbing staged semantic tree or focus updates.
func (a *WindowsAdapter) ClearAnnouncements() {
	a.mapper.clearAnnouncements()
}

// Invalidate marks the focused text editor for re-check on the next Update.
// It reports whether a published editor needs that check.
func (a *WindowsAdapter) Invalidate() bool {
	if a.mapper.editor.field == 0 {
		return false
	}
	a.dirty = true
	return true
}

// SetScale stages a new display scale factor (physical pixels per logical point).
func (a *WindowsAdapter) SetScale(scale float64) {
	if scale > 0 && a.scale != scale {
		a.scale = scale
		a.dirty = true
	}
}

// SetFocused stages whether the Win32 HWND currently holds keyboard focus.
func (a *WindowsAdapter) SetFocused(focused bool) {
	if a.focused != focused {
		a.focused = focused
		a.focusDirty = true
	}
}

// Update pushes staged tree and focus updates and raises queued UIA events.
// Callers must run Update at a top-level UI safe point (uiBusy == 0) outside
// any Handler callback or WM_GETOBJECT dispatch. While inactive, already
// raising UIA events on the STA, or inside a native &mut Adapter borrow,
// staged state is retained with zero native work.
func (a *WindowsAdapter) Update() {
	if a.handle == 0 || !a.active || a.raising > 0 || a.leaseBusy() || a.building {
		return
	}
	if a.focusDirty && !a.focused {
		a.updateFocus()
	}
	if a.handle != 0 && a.active && a.nativeReady && (a.dirty || a.mapper.hasPendingAnnouncement()) && a.root != nil {
		treeDirty := a.dirty
		a.dirty = false
		a.announceOnly = !treeDirty && a.mapper.hasPendingAnnouncement()
		prepared, ok := a.prepareUpdate()
		a.announceOnly = false
		if !ok || a.handle == 0 || !a.active {
			return
		}
		if a.root == nil && prepared.update.root != 0 {
			// TextLines cleared root before promoting from State::Placeholder to Active:
			// keep Placeholder and reset the unpublished tree while preserving queued announcements.
			a.mapper.resetUnpublishedTree()
			return
		}
		a.stagedUpdate = &prepared
		handle := a.handle
		token := a.registration.token
		fn := a.library.platform.updateIfActive
		factoryCB := a.library.platform.callbacks.factory
		events := func() uintptr {
			a.leaseEnter()
			defer func() {
				a.stagedUpdate = nil
				a.announceOnly = false
				a.leaseLeave(false, a.freeFunc(), deleteWindowsToken)
			}()
			return fn(handle, factoryCB, token)
		}()
		// Always consume queued events exactly once even if Close() cleared handle during native update.
		a.raise(events)
	}
	if a.handle != 0 && a.active && a.focusDirty && a.focused {
		// Notify focus acquisition after publishing the updated tree; a blur
		// staged during a reentrant raise stays pending for the next Update.
		a.updateFocus()
	}
}

// HandleWMGetObject forwards WM_GETOBJECT to accesskit_windows on the UI thread.
// Non-client MSAA object IDs are rejected without activating the adapter.
// Reentrant calls while a native &mut Adapter borrow is active (leaseBusy())
// are rejected to avoid aliasing &mut Adapter in Rust; calls while raising > 0
// (after leaseLeave has returned) remain permitted.
func (a *WindowsAdapter) HandleWMGetObject(wParam, lParam uintptr) (uintptr, bool) {
	if a.handle == 0 || a.leaseBusy() || a.building || !isHandledWMGetObjectID(lParam) {
		return 0, false
	}
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	if !a.active && a.focusDirty {
		// In State::Inactive this updates the stored focus bit and returns no
		// events, ensuring initial Tree creation observes the current focus.
		a.updateFocus()
		if a.handle == 0 {
			return 0, false
		}
	}
	handle := a.handle
	token := a.registration.token
	fn := a.library.platform.handleWMGetObj
	activationCB := a.library.platform.callbacks.activation
	res := func() optLResult {
		a.leaseEnter()
		defer a.leaseLeave(false, a.freeFunc(), deleteWindowsToken)
		return fn(handle, wParam, lParam, activationCB, token)
	}()
	if a.handle == 0 || !res.hasValue {
		return 0, false
	}
	return res.value, true
}

func (a *WindowsAdapter) ensureActive() {
	if a.active {
		return
	}
	a.active = true
	if a.onActivate != nil {
		a.onActivate()
	}
}

func (a *WindowsAdapter) updateFocus() {
	if a.handle == 0 || a.raising > 0 || a.leaseBusy() || a.building {
		return
	}
	a.focusDirty = false
	handle := a.handle
	focused := a.focused
	fn := a.library.platform.updateFocus
	events := func() uintptr {
		a.leaseEnter()
		defer a.leaseLeave(false, a.freeFunc(), deleteWindowsToken)
		return fn(handle, focused)
	}()
	// Always consume queued events exactly once even if Close() cleared handle during native update.
	a.raise(events)
}

func (a *WindowsAdapter) raise(events uintptr) {
	if events == 0 {
		return
	}
	raiseFn := a.library.platform.raiseEvents
	func() {
		a.raising++
		defer func() { a.raising-- }()
		raiseFn(events)
	}()
}

func activateWindowsUpdate(token uintptr) uintptr {
	entry, ok := windowsAdapterTokens.Load(token)
	if !ok {
		return 0
	}
	r := entry.(*windowsRegistration)
	if r.closed.Load() {
		return 0
	}
	a := r.adapter
	if a == nil || a.handle == 0 {
		return 0
	}
	a.ensureActive()
	if r.closed.Load() || a.handle == 0 {
		return 0
	}
	if a.root == nil {
		a.nativeReady = true
		return 0
	}
	a.dirty = false
	prepared, built := a.prepareUpdate()
	if !built || r.closed.Load() || a.handle == 0 {
		if !r.closed.Load() && a.handle != 0 {
			a.nativeReady = true
		}
		return 0
	}
	if a.root == nil {
		a.mapper.resetUnpublishedTree()
		a.nativeReady = true
		return 0
	}
	a.nativeReady = true
	a.publishedScale = prepared.scale
	a.mapper.publishActions(&a.registration.actions)
	return a.library.common.makeUpdate(prepared.update, prepared.scale)
}

func buildWindowsUpdate(token uintptr) uintptr {
	entry, ok := windowsAdapterTokens.Load(token)
	if !ok {
		return 0
	}
	r := entry.(*windowsRegistration)
	a := r.adapter
	if a != nil && a.stagedUpdate != nil {
		u := *a.stagedUpdate
		a.stagedUpdate = nil
		if !r.closed.Load() && a.handle != 0 {
			a.publishedScale = u.scale
			a.mapper.publishActions(&r.actions)
			return r.library.common.makeUpdate(u.update, u.scale)
		}
		return r.library.common.minimalUpdate()
	}
	// accesskit_windows_adapter_update_if_active requires a non-null owned
	// tree update whenever the factory is called.
	return r.library.common.minimalUpdate()
}

func (a *WindowsAdapter) prepareUpdate() (stagedTreeUpdate, bool) {
	if a.handle == 0 || !a.active || a.root == nil {
		return stagedTreeUpdate{}, false
	}
	defer func() {
		a.announceOnly = false
		if a.building {
			a.building = false
			if a.handle == 0 || !a.active {
				a.mapper = mapper{}
			}
		}
	}()
	scale := a.scale
	var update treeUpdate
	if a.announceOnly && a.mapper.canUpdateAnnounceOnly() {
		a.announceOnly = false
		update = a.mapper.slotOnlyUpdate()
	} else {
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
		update = a.mapper.updateWindows(a.root, textLines)
		if a.handle == 0 || !a.active {
			return stagedTreeUpdate{}, false
		}
	}
	if scale != a.publishedScale {
		if !slices.ContainsFunc(update.nodes, func(n node) bool { return n.id == rootID }) {
			if rootEntry := a.mapper.byID[rootID]; rootEntry != nil {
				update.nodes = append(update.nodes, a.mapper.withAttachedSlot(rootEntry.node))
			}
		}
	}
	return stagedTreeUpdate{update: update, scale: scale}, true
}

func dispatchWindowsAction(l *Library, request *nativeActionRequest, token uintptr) uintptr {
	platform.NoteExternalEvent(platform.ExternalEventAccessibility)
	entry, live := windowsAdapterTokens.Load(token)
	if !live {
		if request != nil && l != nil && l.common.actionRequestFree != nil {
			l.common.actionRequestFree(request)
		}
		return 0
	}
	r := entry.(*windowsRegistration)
	snapshot := r.actions.Load()
	var copied actionRequest
	var ok bool
	if request != nil {
		copied, ok = request.copy()
		if l != nil && l.common.actionRequestFree != nil {
			l.common.actionRequestFree(request)
		}
	}
	if !ok || snapshot == nil || r.closed.Load() || r.post == nil {
		return 0
	}
	copied.snapshot = snapshot
	r.post(func() {
		r.adapter.perform(r, copied)
	})
	return 0
}

func (a *WindowsAdapter) perform(r *windowsRegistration, req actionRequest) {
	if a.handle == 0 || a.registration != r || r.closed.Load() {
		return
	}
	op, ok := a.mapper.action(req)
	if !ok {
		return
	}
	performOperation(a.handler, &a.mapper, a.root, op)
}
