//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"fmt"
	"log/slog"
	"math"
	"os"
	"slices"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type pendingClearOp struct {
	cancel uintptr
	done   func(error)
}

// Manager owns the process-platform WPE headless display, dedicated
// WebKitWebContext, and GLib GMainContext Ppoll bridge shared across all
// windows of a Linux Wayland or X11 Platform.
//
// Initialization is lazy: applications that never query SupportsHost(HostWebView),
// mount a WebView, or call ClearWebsiteData never dlopen GLib/WPE or enter GLib
// polling. All methods must run on the UI thread.
type Manager struct {
	post func(func())

	probed        bool
	available     bool
	initErr       error
	closed        bool
	rt            *Runtime
	display       uintptr
	webCtx        uintptr
	identity      *platform.AppIdentity
	session       uintptr // shared persistent WebKitNetworkSession, owned
	glibCtx       uintptr
	bridge        *GLibPpollBridge
	windows       map[*WindowHosts]struct{}
	activeViews   int
	pendingOps    int // in-flight platform-level GLib async ops (e.g. ClearWebsiteData)
	pendingClears map[uintptr]pendingClearOp

	// Bidirectional WPEClipboard bridge (see clipboard_linux.go).
	clipboard        ClipboardCallbacks
	clip             uintptr // borrowed WPEClipboard*
	clipSigID        uintptr
	clipCBID         uintptr
	syncingClipboard bool
}

// NewManager creates a lazy WPE manager bound to the platform's UI-thread Post function.
func NewManager(post func(func())) *Manager {
	return &Manager{
		post:    post,
		windows: make(map[*WindowHosts]struct{}),
	}
}

// SetClipboard configures host system clipboard callbacks (Wayland or X11)
// bridged to WPE's WPEClipboard. Safe to call before or after lazy init.
func (m *Manager) SetClipboard(cb ClipboardCallbacks) {
	if m == nil {
		return
	}
	m.clipboard = cb
}

// NewTestManager constructs an active Manager backed by a fake GLibPollOps
// so Wayland and X11 event-loop tests can exercise PrepareAndPoll and
// CheckAndDispatch deterministically without loading libWPEWebKit.
func NewTestManager(post func(func()), ops GLibPollOps) *Manager {
	return &Manager{
		post:        post,
		probed:      true,
		available:   true,
		bridge:      NewGLibPpollBridge(ops, 1),
		windows:     make(map[*WindowHosts]struct{}),
		activeViews: 1,
	}
}

// Available probes WPEPlatform 2.54.3+ lazily and reports whether composited
// WebView hosting is ready on this machine.
func (m *Manager) Available() bool {
	if m == nil || m.closed {
		return false
	}
	return m.ensureInit() == nil
}

// Active reports whether GLib GMainContext polling must be merged into the
// platform's event loop. Returns false when no WebView is alive and no async
// website data clear is pending, preserving zero overhead for non-WebView apps.
func (m *Manager) Active() bool {
	if m == nil || m.closed || !m.available || m.bridge == nil {
		return false
	}
	return m.activeViews > 0 || m.pendingOps > 0
}

// Bridge returns the GLib Ppoll bridge for diagnostics and testing (nil before init).
func (m *Manager) Bridge() *GLibPpollBridge {
	if m == nil {
		return nil
	}
	return m.bridge
}

// Runtime returns the loaded WPE runtime (nil before init or if unavailable).
func (m *Manager) Runtime() *Runtime {
	if m == nil {
		return nil
	}
	return m.rt
}

func (m *Manager) ensureInit() error {
	if m.closed {
		return platform.ErrUnsupported
	}
	if m.probed {
		return m.initErr
	}
	m.probed = true

	rt, err := LoadRuntime()
	if err != nil {
		m.initErr = err
		return err
	}

	disp := rt.wpeDisplayHeadlessNew()
	if disp == 0 {
		m.initErr = fmt.Errorf("linuxwpe: wpe_display_headless_new failed: %w", platform.ErrUnavailable)
		return m.initErr
	}
	var gerr *GError
	if rt.wpeDisplayConnect(disp, &gerr) == 0 {
		rt.gObjectUnref(disp)
		if gerr != nil {
			m.initErr = fmt.Errorf("linuxwpe: wpe_display_connect: %w", rt.takeGError(gerr))
		} else {
			m.initErr = fmt.Errorf("linuxwpe: wpe_display_connect failed: %w", platform.ErrUnavailable)
		}
		slog.Warn("linuxwpe: headless display connect failed", "err", m.initErr)
		return m.initErr
	}

	webCtx := rt.webkitWebContextNew()
	if webCtx == 0 {
		rt.gObjectUnref(disp)
		m.initErr = fmt.Errorf("linuxwpe: webkit_web_context_new failed: %w", platform.ErrUnavailable)
		return m.initErr
	}

	glibCtx := rt.gMainContextDefault()
	callbacks.ensureInit()
	rt.installCursorHook()

	m.rt = rt
	m.display = disp
	m.webCtx = webCtx
	m.glibCtx = glibCtx
	m.bridge = NewGLibPpollBridge(rt, glibCtx)
	m.attachClipboard()
	m.available = true
	return nil
}

// PrepareAndPoll runs phase 1 of the unified GLib + baseFDs unix.Ppoll wait.
// Callers must invoke CheckAndDispatch after releasing any display read locks.
func (m *Manager) PrepareAndPoll(baseFDs []unix.PollFd, maxWait time.Duration) (int, error) {
	if m == nil || m.bridge == nil {
		return 0, platform.ErrUnsupported
	}
	return m.bridge.PrepareAndPoll(baseFDs, maxWait)
}

// CheckAndDispatch runs phase 2 of the unified GLib poll cycle.
func (m *Manager) CheckAndDispatch() {
	if m != nil && m.bridge != nil {
		m.bridge.CheckAndDispatch()
	}
}

// ReleasePoll releases GMainContext ownership if a PrepareAndPoll cycle aborts
// before CheckAndDispatch.
func (m *Manager) ReleasePoll() {
	if m != nil && m.bridge != nil {
		m.bridge.Release()
	}
}

// persistentSession is shared by all default views and windowless clears.
func (m *Manager) persistentSession() (uintptr, error) {
	if m.session == 0 {
		if m.rt.webkitNetworkSessionNew == nil {
			return 0, platform.ErrUnsupported
		}
		var id string
		if m.identity != nil {
			id = m.identity.ID
		}
		data, cache, err := storagePaths(id, os.Executable)
		if err != nil {
			return 0, err
		}
		m.session = m.rt.webkitNetworkSessionNew(data, cache)
		if m.session == 0 {
			return 0, fmt.Errorf("linuxwpe: WebKitNetworkSession unavailable: %w", platform.ErrUnavailable)
		}
	}
	return m.session, nil
}

// ClearWebsiteData clears the application's persistent session on the UI thread.
func (m *Manager) ClearWebsiteData(done func(error)) {
	postDone := func(err error) {
		if done == nil {
			return
		}
		if m != nil && m.post != nil {
			m.post(func() { done(err) })
		} else {
			done(err)
		}
	}
	if m == nil || m.closed {
		postDone(platform.ErrUnsupported)
		return
	}
	if err := m.ensureInit(); err != nil {
		postDone(err)
		return
	}

	rt := m.rt
	if rt == nil || rt.webkitNetworkSessionGetDataManager == nil || rt.webkitWebsiteDataManagerClear == nil {
		postDone(platform.ErrUnsupported)
		return
	}
	session, err := m.persistentSession()
	if err != nil {
		postDone(err)
		return
	}
	dataMgr := rt.webkitNetworkSessionGetDataManager(session)
	if dataMgr == 0 {
		postDone(fmt.Errorf("linuxwpe: WebKitWebsiteDataManager unavailable: %w", platform.ErrUnavailable))
		return
	}

	var cancel uintptr
	if rt.gCancellableNew != nil {
		cancel = rt.gCancellableNew()
	}
	callbacks.ensureInit()
	m.pendingOps++
	callbacks.mu.Lock()
	id := callbacks.allocIDLocked()
	if m.pendingClears == nil {
		m.pendingClears = make(map[uintptr]pendingClearOp)
	}
	m.pendingClears[id] = pendingClearOp{cancel: cancel, done: done}
	callbacks.clearAsyncHandlers[id] = func(mgr, res uintptr) {
		op, ok := m.pendingClears[id]
		if !ok {
			return
		}
		delete(m.pendingClears, id)
		if m.pendingOps > 0 {
			m.pendingOps--
		}
		if op.cancel != 0 && rt.gObjectUnref != nil {
			rt.gObjectUnref(op.cancel)
		}
		if m.closed {
			return
		}
		var gerr *GError
		var err error
		if rt.webkitWebsiteDataManagerClearFinish != nil {
			okFinish := rt.webkitWebsiteDataManagerClearFinish(mgr, res, &gerr)
			if okFinish == 0 {
				if gerr != nil {
					err = rt.takeGError(gerr)
				} else {
					err = fmt.Errorf("linuxwpe: clear website data failed")
				}
			} else if gerr != nil {
				err = rt.takeGError(gerr)
			}
		}
		postDone(err)
	}
	callbacks.mu.Unlock()

	rt.webkitWebsiteDataManagerClear(dataMgr, webkitWebsiteDataAll, 0, cancel, callbacks.trampClearAsync, id)
	// Kick the loop once in case the caller is not already inside a GLib poll.
	if m.post != nil {
		m.post(func() {})
	}
}

// Close destroys all remaining window hosts, cancels and releases any in-flight
// ClearWebsiteData async handles and callbacks, and unrefs the dedicated
// WebKitWebContext and WPEDisplayHeadless so WPEWebProcess instances exit.
func (m *Manager) Close() {
	if m == nil || m.closed {
		return
	}
	m.closed = true
	for wh := range m.windows {
		wh.Close()
	}
	m.windows = nil

	m.detachClipboard()

	var canceledClears []pendingClearOp
	if len(m.pendingClears) > 0 {
		ids := make([]uintptr, 0, len(m.pendingClears))
		for id := range m.pendingClears {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		callbacks.mu.Lock()
		for _, id := range ids {
			delete(callbacks.clearAsyncHandlers, id)
		}
		callbacks.mu.Unlock()
		for _, id := range ids {
			op := m.pendingClears[id]
			delete(m.pendingClears, id)
			if op.cancel != 0 && m.rt != nil {
				if m.rt.gCancellableCancel != nil {
					m.rt.gCancellableCancel(op.cancel)
				}
				if m.rt.gObjectUnref != nil {
					m.rt.gObjectUnref(op.cancel)
				}
			}
			if op.done != nil {
				canceledClears = append(canceledClears, op)
			}
		}
		m.pendingClears = nil
	}
	m.pendingOps = 0
	if m.rt != nil {
		if m.rt.gObjectUnref != nil {
			if m.session != 0 {
				m.rt.gObjectUnref(m.session)
			}
			if m.webCtx != 0 {
				m.rt.gObjectUnref(m.webCtx)
			}
			if m.display != 0 {
				m.rt.gObjectUnref(m.display)
			}
		}
		m.session = 0
		m.webCtx = 0
		m.display = 0
		// Pump one non-blocking GLib turn so pending unref cleanup runs promptly.
		if m.bridge != nil {
			_, _ = m.bridge.Iterate(nil, 0)
		}
	}
	m.available = false
	m.bridge = nil

	cancelErr := fmt.Errorf("linuxwpe: ClearWebsiteData canceled on close: %w", platform.ErrCanceled)
	for _, op := range canceledClears {
		op.done(cancelErr)
	}
}

// WindowCallbacks binds a WindowHosts controller to its owning Wayland or X11 window.
type WindowCallbacks struct {
	Post    func(func())
	Scale   func() float32
	Live    func() bool
	Handler func() platform.Handler
}

// WindowHosts manages all composited WPE WebViews hosted inside one native window.
type WindowHosts struct {
	mgr    *Manager
	cb     WindowCallbacks
	hosts  map[string]*webViewHost
	failed map[string]*platform.WebViewEvent
	closed bool
}

// NewWindowHosts creates a host controller attached to mgr.
func (m *Manager) NewWindowHosts(cb WindowCallbacks) *WindowHosts {
	wh := &WindowHosts{mgr: m, cb: cb}
	if m != nil && !m.closed {
		if m.windows == nil {
			m.windows = make(map[*WindowHosts]struct{})
		}
		m.windows[wh] = struct{}{}
	}
	return wh
}

// AddTestScaleHost installs a stub webViewHost with zero native handles so
// platform scale-sync tests can observe SyncScale -> wpeToplevelScaleChanged
// without loading libWPEWebKit.
func (wh *WindowHosts) AddTestScaleHost(id string, initialScale float64, onScale func(float64)) {
	if wh == nil || wh.closed {
		return
	}
	if wh.hosts == nil {
		wh.hosts = make(map[string]*webViewHost)
	}
	if math.IsNaN(initialScale) || math.IsInf(initialScale, 0) || initialScale <= 0 {
		initialScale = 1
	}
	wh.hosts[id] = &webViewHost{
		wh:  wh,
		mgr: wh.mgr,
		rt: &Runtime{
			wpeToplevelScaleChanged: func(_ uintptr, sc float64) {
				if onScale != nil {
					onScale(sc)
				}
			},
		},
		scale: initialScale,
	}
}

// SupportsHost implements platform.HostSupport.
func (wh *WindowHosts) SupportsHost(kind platform.HostKind) bool {
	if wh == nil || wh.closed || kind != platform.HostWebView {
		return false
	}
	return wh.mgr != nil && wh.mgr.Available()
}

// HostIsComposited implements platform.HostCompositing.
func (wh *WindowHosts) HostIsComposited(kind platform.HostKind) bool {
	return wh.SupportsHost(kind)
}

// SyncScale updates the HiDPI scale factor of every live WebView host in this
// window when display scale changes without changing logical HostSpec geometry.
func (wh *WindowHosts) SyncScale(scale float32) {
	if wh == nil || wh.closed || (wh.cb.Live != nil && !wh.cb.Live()) {
		return
	}
	for _, h := range wh.hosts {
		if h != nil {
			h.applyScale(scale)
		}
	}
}

// SyncHosts implements platform.Window.SyncHosts.
func (wh *WindowHosts) SyncHosts(specs []platform.HostSpec) {
	if wh == nil || wh.closed || (wh.cb.Live != nil && !wh.cb.Live()) {
		return
	}

	// Remove hosts absent from specs or whose creation-time WebViewConfig changed.
	for id, h := range wh.hosts {
		if h == nil {
			delete(wh.hosts, id)
			continue
		}
		i := slices.IndexFunc(specs, func(s platform.HostSpec) bool {
			return s.ID == id && s.Kind == platform.HostWebView
		})
		if i < 0 || specs[i].Config != h.spec.Config {
			h.destroy()
			delete(wh.hosts, id)
		}
	}
	for id := range wh.failed {
		if !slices.ContainsFunc(specs, func(s platform.HostSpec) bool { return s.ID == id }) {
			delete(wh.failed, id)
		}
	}
	if len(specs) == 0 {
		return
	}

	scale := float32(1)
	if wh.cb.Scale != nil {
		if s := wh.cb.Scale(); s > 0 && !math.IsInf(float64(s), 0) {
			scale = s
		}
	}

	for _, s := range specs {
		if s.Kind != platform.HostWebView || wh.failed[s.ID] != nil {
			continue
		}
		h := wh.hosts[s.ID]
		if h == nil {
			var err error
			h, err = wh.createHost(s, scale)
			if err != nil {
				if wh.failed == nil {
					wh.failed = make(map[string]*platform.WebViewEvent)
				}
				id := s.ID
				failure := &platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: err}
				wh.failed[id] = failure
				wh.post(func() {
					if !wh.closed && wh.live() && wh.failed[id] == failure {
						if handler := wh.handler(); handler != nil {
							handler.HostEvent(id, *failure)
						}
					}
				})
				continue
			}
			if wh.hosts == nil {
				wh.hosts = make(map[string]*webViewHost)
			}
			wh.hosts[s.ID] = h
		}
		h.sync(s, scale)
	}
}

// HostCommand implements platform.Window.HostCommand.
func (wh *WindowHosts) HostCommand(id string, cmd any) error {
	if wh == nil || wh.closed {
		return platform.ErrUnsupported
	}
	// Bind the platform identity once, before probing WPE or attaching a window.
	if identity, ok := cmd.(platform.AppIdentity); ok && id == "" && wh.cb.Handler == nil {
		m := wh.mgr
		if m == nil || m.closed || m.probed || m.identity != nil || len(m.windows) != 1 {
			return platform.ErrUnsupported
		}
		m.identity = &identity
		return nil
	}
	h := wh.hosts[id]
	command, ok := cmd.(platform.WebViewCommand)
	if h == nil || !ok {
		return platform.ErrUnsupported
	}
	switch command.Kind {
	case platform.WebViewCmdNavigate:
		return h.navigate(command.URL)
	case platform.WebViewCmdBack:
		h.back()
		return nil
	case platform.WebViewCmdReload:
		return h.reload()
	case platform.WebViewCmdEval:
		return h.eval(command.JS, command.ReqID)
	case platform.WebViewCmdPostMessage:
		h.postMessage(command.Data)
		return nil
	case platform.WebViewCmdReply:
		h.reply(command.ReqID, command.OK, command.Text, command.Paths)
		return nil
	case platform.WebViewCmdOptionSelect:
		h.selectOptionMenu(command.ReqID, command.OK, command.Index)
		return nil
	case platform.WebViewCmdContextAction:
		h.activateContextMenu(command.ReqID, command.OK, command.Action)
		return nil
	case platform.WebViewCmdClose:
		h.destroy()
		delete(wh.hosts, id)
		return nil
	default:
		return platform.ErrUnsupported
	}
}

// HostSnapshot implements platform.Window.HostSnapshot.
func (wh *WindowHosts) HostSnapshot(id string) platform.HostImage {
	if wh == nil || wh.closed {
		return platform.HostImage{}
	}
	if h := wh.hosts[id]; h != nil {
		return h.snapshot()
	}
	return platform.HostImage{}
}

// HostPointer implements platform.HostInputForwarder.
func (wh *WindowHosts) HostPointer(id string, ev platform.PointerEvent) bool {
	if wh == nil || wh.closed {
		return false
	}
	if h := wh.hosts[id]; h != nil {
		return h.pointer(ev)
	}
	return false
}

// HostScroll implements platform.HostInputForwarder.
func (wh *WindowHosts) HostScroll(id string, ev platform.ScrollEvent) bool {
	if wh == nil || wh.closed {
		return false
	}
	if h := wh.hosts[id]; h != nil {
		return h.scroll(ev)
	}
	return false
}

// HostKey implements platform.HostInputForwarder.
func (wh *WindowHosts) HostKey(id string, ev platform.KeyEvent) bool {
	if wh == nil || wh.closed {
		return false
	}
	if h := wh.hosts[id]; h != nil {
		return h.key(ev)
	}
	return false
}

// HasHost reports whether id is a live composited WebView owned by this window.
func (wh *WindowHosts) HasHost(id string) bool {
	if wh == nil || wh.closed || id == "" {
		return false
	}
	h := wh.hosts[id]
	return h != nil && !h.destroyed
}

// HostIME implements platform.HostInputForwarder by forwarding committed text
// and IME preedit compositions into WebKitInputMethodContext.
func (wh *WindowHosts) HostIME(id string, ev platform.HostIMEEvent) bool {
	if wh == nil || wh.closed {
		return false
	}
	if h := wh.hosts[id]; h != nil {
		return h.handleIME(ev)
	}
	return false
}

// Close destroys every WebView host owned by this window and detaches from Manager.
func (wh *WindowHosts) Close() {
	if wh == nil || wh.closed {
		return
	}
	wh.closed = true
	for id, h := range wh.hosts {
		if h != nil {
			h.destroy()
		}
		delete(wh.hosts, id)
	}
	wh.hosts = nil
	wh.failed = nil
	if wh.mgr != nil && wh.mgr.windows != nil {
		delete(wh.mgr.windows, wh)
	}
}

func (wh *WindowHosts) post(fn func()) {
	if fn == nil {
		return
	}
	if wh.cb.Post != nil {
		wh.cb.Post(fn)
		return
	}
	if wh.mgr != nil && wh.mgr.post != nil {
		wh.mgr.post(fn)
		return
	}
	fn()
}

func (wh *WindowHosts) live() bool {
	return wh.cb.Live == nil || wh.cb.Live()
}

func (wh *WindowHosts) handler() platform.Handler {
	if wh.cb.Handler == nil {
		return nil
	}
	return wh.cb.Handler()
}
