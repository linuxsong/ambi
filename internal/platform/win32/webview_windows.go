//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	// ICoreWebView2Environment.
	webCreateController = 3

	// ICoreWebView2Controller.
	webPutVisible        = 4
	webPutBounds         = 6
	webNotifyParentMoved = 23
	webCloseController   = 24
	webGetCore           = 25

	// ICoreWebView2Controller3.
	webPutDetectMonitorScale = 31
	webPutBoundsMode         = 35
	webBoundsRawPixels       = 0

	// ICoreWebView2.
	webGetSettings = 3

	qsAllInput = 0x04ff
)

var (
	iidWebEnvironmentCompleted = windows.GUID{Data1: 0x4e8a3389, Data2: 0xc9d8, Data3: 0x4bd2,
		Data4: [8]byte{0xb6, 0xb5, 0x12, 0x4f, 0xee, 0x6c, 0xc1, 0x4d}}
	iidWebControllerCompleted = windows.GUID{Data1: 0x6c4819f3, Data2: 0xc9b7, Data3: 0x4260,
		Data4: [8]byte{0x81, 0x27, 0xc9, 0xf5, 0xbd, 0xe7, 0xf6, 0x8c}}
	iidWebController3 = windows.GUID{Data1: 0xf9614724, Data2: 0x5d2b, Data3: 0x41dc,
		Data4: [8]byte{0xae, 0xf7, 0x73, 0xd6, 0x2b, 0x51, 0x54, 0x3b}}
)

type webViewState struct {
	environment comObject
	creating    comObject // our reference to the environment completion handler
	waiting     []func(comObject, error)
	clearing    map[*webDataClear]struct{}
	stopping    bool
}

type webHost struct {
	w    *window
	spec platform.HostSpec
	cfg  platform.WebViewConfig

	container         uintptr
	environment       comObject // identity only; owned by plat
	controller        comObject
	core              comObject
	ready             bool
	generation        uint64
	logicalGen        uint64
	createErr         error
	createLoadPending bool
	commands          []platform.WebViewCommand

	applied      platform.HostSpec
	placement    webPlacement
	webEnabled   bool
	fullSnapshot bool
	snapshot     *webSnapshot
	captures     map[*webCapture]struct{}

	focusRequested bool
	webAltTap      bool

	navigations map[uint64]webNavigationRequest
	navigation  webNavigation
	terminated  bool
	browserLost bool
	termGen     uint64
	evals       map[*webEval]struct{}
	dialogs     map[uint64]webDialog
	nextDialog  uint64
}

var _ platform.HostSupport = (*window)(nil)

func (w *window) SupportsHost(kind platform.HostKind) bool {
	if kind != platform.HostWebView {
		return false
	}
	_, err := loadWebView2()
	return err == nil
}

func (w *window) SyncHosts(specs []platform.HostSpec) {
	if w.closed || w.p.webView.stopping || w.p.quit.Load() {
		return
	}
	w.webSpecs = slices.Clone(specs)
	for id, host := range w.webHosts {
		if !slices.ContainsFunc(specs, func(s platform.HostSpec) bool {
			cfg, _ := s.Config.(platform.WebViewConfig)
			return s.Kind == platform.HostWebView && s.ID == id && cfg == host.cfg
		}) {
			delete(w.webHosts, id)
			host.dispose()
		}
	}
	for _, s := range specs {
		if s.Kind != platform.HostWebView {
			continue
		}
		host := w.webHosts[s.ID]
		if host != nil {
			if w.webFocused == host && (host.spec.Focus || host.applied.Focus) && !s.Focus {
				host.returnWebFocus(0)
				host.focusRequested = false
			}
			host.spec = s
			continue
		}
		cfg, _ := s.Config.(platform.WebViewConfig)
		host = &webHost{w: w, spec: s, cfg: cfg}
		if w.webHosts == nil {
			w.webHosts = make(map[string]*webHost)
		}
		w.webHosts[s.ID] = host
		w.p.startWebHost(host)
	}
	w.layoutWebHosts(specs)
}

func (p *plat) startWebHost(h *webHost) {
	container, err := newWebContainer(p, h.w.hwnd)
	if err != nil {
		h.fail(err)
		return
	}
	h.container, h.webEnabled = container, true
	gen, logicalGen := h.generation, h.logicalGen
	p.withWebEnvironment(func(environment comObject, err error) {
		if !h.live() || h.generation != gen || h.logicalGen != logicalGen {
			return
		}
		if err != nil {
			h.fail(err)
		} else {
			h.createController(environment)
		}
	})
}

func (p *plat) withWebEnvironment(ready func(comObject, error)) {
	state := &p.webView
	if state.environment != 0 {
		ready(state.environment, nil)
		return
	}
	state.waiting = append(state.waiting, ready)
	if state.creating == 0 {
		if err := p.createWebEnvironment(); err != nil {
			p.webEnvironmentCompleted(err, 0)
		}
	}
}

func webViewDataDirectory(appID string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	dir, err := webViewDataPath(cache, appID, os.Executable)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return dir, nil
}

func (p *plat) createWebEnvironment() error {
	loader, err := loadWebView2()
	if err != nil {
		return err
	}
	if err := p.initCOM(); err != nil {
		return err
	}
	if !p.comUninitialize {
		// initCOM lets file dialogs use an existing MTA. WebView2 needs STA.
		return hresultError("WebView2 requires a single-threaded COM apartment", rpcEChangedMode)
	}
	dir, err := webViewDataDirectory(p.identity.ID)
	if err != nil {
		return fmt.Errorf("win32: WebView2 user data directory: %w", err)
	}
	path, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	handler, err := newCOMHandler(iidWebEnvironmentCompleted, func(hr, environment uintptr) uint32 {
		p.webEnvironmentCompleted(webCreationError("create WebView2 environment", uint32(hr), environment),
			comObject(environment))
		return 0
	})
	if err != nil {
		return err
	}
	p.webView.creating = handler
	hr := callWebViewLoader(loader.create, 0, uintptr(unsafe.Pointer(path)), 0, uintptr(handler))
	if failed(hr) {
		return hresultError("CreateCoreWebView2EnvironmentWithOptions", hr)
	}
	return nil
}

func webCreationError(what string, hr uint32, object uintptr) error {
	if failed(hr) {
		return hresultError(what, hr)
	}
	if object == 0 {
		return fmt.Errorf("win32: %s returned a nil interface", what)
	}
	return nil
}

func (p *plat) webEnvironmentCompleted(err error, environment comObject) {
	state := &p.webView
	if state.creating != 0 {
		state.creating.release()
		state.creating = 0
	}
	waiting := state.waiting
	state.waiting = nil
	if state.stopping || p.quit.Load() {
		return
	}
	if err == nil {
		environment.call(unknownAddRef) // the callback only lends its reference
		state.environment = environment
	}
	for _, ready := range waiting {
		ready(environment, err)
	}
}

func (h *webHost) createController(environment comObject) {
	generation, logicalGen := h.generation, h.logicalGen
	handler, err := newCOMHandler(iidWebControllerCompleted, func(hr, value uintptr) uint32 {
		if h.generation != generation || h.logicalGen != logicalGen {
			if value != 0 {
				comObject(value).call(webCloseController)
			}
			return 0
		}
		return h.controllerCompleted(hr, value)
	})
	if err != nil {
		h.fail(err)
		return
	}
	defer handler.release() // the asynchronous call owns its own reference
	h.environment = environment
	if err := webCreateHostController(environment, h.container, h.cfg.Ephemeral, handler); err != nil {
		h.fail(err)
	}
}

func (h *webHost) controllerCompleted(hr, value uintptr) uint32 {
	controller := comObject(value)
	err := webCreationError("create WebView2 controller", uint32(hr), value)
	if err != nil || !h.live() || h.browserLost {
		if controller != 0 {
			controller.call(webCloseController)
		}
		if err != nil && h.live() && !h.browserLost {
			h.fail(err)
		}
		return 0
	}
	controller.call(unknownAddRef)
	h.controller = controller
	if err := h.configure(); err != nil {
		h.fail(err)
	}
	return 0
}

func (h *webHost) configure() error {
	core, hr := h.controller.interfaceAt(webGetCore)
	if err := webCreationError("get_CoreWebView2", hr, uintptr(core)); err != nil {
		return err
	}
	h.core = core
	settings, hr := core.interfaceAt(webGetSettings)
	if err := webCreationError("ICoreWebView2::get_Settings", hr, uintptr(settings)); err != nil {
		return err
	}
	defer settings.release()
	if err := applyWebSettings(settings); err != nil {
		return err
	}
	if hr := h.controller.call(webPutVisible, 0); failed(hr) {
		return hresultError("put_IsVisible", hr)
	}

	var controller3 comObject
	if hr := h.controller.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidWebController3)),
		uintptr(unsafe.Pointer(&controller3))); !failed(hr) {
		defer controller3.release()
		if hr := controller3.call(webPutBoundsMode, webBoundsRawPixels); failed(hr) {
			return hresultError("put_BoundsMode", hr)
		}
		if hr := controller3.call(webPutDetectMonitorScale, 1); failed(hr) {
			return hresultError("put_ShouldDetectMonitorScaleChanges", hr)
		}
	}
	if err := h.installWebEvents(); err != nil {
		return err
	}
	if err := h.installWebInputEvents(); err != nil {
		return err
	}
	return h.addDocumentScript(webPageBridge, func() {
		if h.cfg.Script == "" {
			h.finishCreation()
			return
		}
		if err := h.addDocumentScript("if (window.top === window) {\n"+h.cfg.Script+"\n}", h.finishCreation); err != nil {
			h.fail(err)
		}
	})
}

func (h *webHost) finishCreation() {
	h.ready = true
	h.w.layoutWebHosts(h.w.webSpecs)
	h.runQueuedCommands()
}

func (h *webHost) runQueuedCommands() {
	commands := h.detachQueuedCommands()
	gen, logicalGen := h.generation, h.logicalGen
	for i, command := range commands {
		if !h.live() || !h.ready || h.generation != gen || h.logicalGen != logicalGen || h.terminated {
			h.settleDetachedCommands(commands[i:], errWebTerminated)
			return
		}
		if err := h.command(command); err != nil {
			h.reportQueuedCommandError(command, err)
		}
	}
}

func (h *webHost) fail(err error) {
	h.createErr = err
	commands := h.detachQueuedCommands()
	req := h.disposeNativeResources()
	gen, logicalGen := h.generation, h.logicalGen
	h.createLoadPending = !slices.ContainsFunc(commands, webCommandLoadsPage)
	h.settleDetachedRequests(req, commands, err, true, false)
	if !h.live() || h.generation != gen || h.logicalGen != logicalGen {
		return
	}
	for _, cmd := range commands {
		if webCommandLoadsPage(cmd) {
			h.reportQueuedCommandError(cmd, err)
		}
	}
	// Without a queued navigation, report creation failure unless a command
	// picks up the same error synchronously before the UI thread drains it.
	if h.createLoadPending {
		h.w.p.Post(func() {
			if h.live() && h.generation == gen && h.logicalGen == logicalGen && h.createLoadPending {
				h.createLoadPending = false
				h.w.h.HostEvent(h.spec.ID, platform.WebViewEvent{Kind: platform.WebViewEventLoad, Err: err})
			}
		})
	}
}

func (h *webHost) live() bool {
	w := h.w
	return !w.closed && !w.p.webView.stopping && !w.p.quit.Load() && w.webHosts[h.spec.ID] == h
}

func (h *webHost) stillTerminated(gen, logicalGen, termGen uint64) bool {
	return h.live() && h.terminated && h.generation == gen && h.logicalGen == logicalGen && h.termGen == termGen
}

func (h *webHost) detachQueuedCommands() []platform.WebViewCommand {
	cmds := h.commands
	h.commands = nil
	return cmds
}

func (h *webHost) dispose() {
	commands := h.detachQueuedCommands()
	req := h.disposeNativeResources()
	h.settleDetachedRequests(req, commands, errWebTerminated, false, false)
}

func (h *webHost) disposeNative() {
	req := h.disposeNativeResources()
	h.settleDetachedRequests(req, nil, errWebTerminated, false, false)
}

func (h *webHost) disposeNativeResources() detachedWebRequests {
	h.generation++
	h.logicalGen++
	h.ready = false
	h.navigations = nil
	h.snapshot = nil
	h.w.clearWebMenuRequest(h)
	req := h.detachWebRequests()
	h.returnWebFocus(0)
	h.focusRequested = false
	h.webAltTap = false
	h.placement = webPlacement{}
	h.applied = platform.HostSpec{}
	if h.controller != 0 {
		controller, core := h.controller, h.core
		h.controller, h.core = 0, 0
		// Close unhooks the event handlers and stops native event delivery.
		controller.call(webCloseController)
		if core != 0 {
			core.release()
		}
		controller.release()
	}
	if h.container != 0 {
		container := h.container
		h.container = 0
		call(procDestroyWindow, container)
	}
	h.environment = 0
	return req
}

func (w *window) closeWebHosts() {
	hosts := w.webHosts
	w.webHosts, w.webSpecs, w.webOrder = nil, nil, nil
	w.webMenuFocus = menuWebFocusIdle
	w.clearWebMenuRequest(nil)
	w.webKeys, w.webTabUp = nil, false
	for _, h := range hosts {
		h.dispose()
	}
}

func (p *plat) stopWebViews() {
	p.webView.stopping = true
	p.webView.waiting = nil
	for clear := range p.webView.clearing {
		clear.finish(errWebHostClosed)
	}
	for _, w := range p.order {
		w.closeWebHosts()
	}
}

// DestroyWindow cancels pending controller creation synchronously. The
// loader's environment creation has no HWND or cancellation API, so give
// its completion a bounded chance to run on the STA before it is torn down.
func (p *plat) releaseWebEnvironment() {
	state := &p.webView
	if state.creating == 0 && state.environment == 0 {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	var m msg
	for state.creating != 0 && time.Now().Before(deadline) {
		if peekMessage(&m, 0, 0, 0, pmRemove) {
			if m.message != wmQuit {
				call(procDispatchMessageW, uintptr(unsafe.Pointer(&m)))
			}
		} else if remaining := time.Until(deadline).Milliseconds(); remaining > 0 {
			call(procMsgWaitForMultipleObjectsEx, 0, 0, uintptr(remaining), qsAllInput, mwmoInputAvailable)
		}
	}
	if handler := state.creating; handler != 0 {
		// The runtime may still own a reference. Leave its IUnknown valid
		// but let a late Invoke return without touching the retired platform.
		disconnectCOMHandler(handler)
		handler.release()
		state.creating = 0
	}
	if state.environment != 0 {
		state.environment.release()
		state.environment = 0
	}
}

func (w *window) webViewDPIChanged() {
	w.layoutWebHosts(w.webSpecs)
}

func (w *window) webViewParentMoved() {
	for _, h := range w.webHosts {
		if h.controller != 0 {
			h.controller.call(webNotifyParentMoved)
		}
	}
}

var errWebHostClosed = errors.New("win32: WebView2 host is closed")

func (w *window) HostCommand(id string, raw any) error {
	h := w.webHosts[id]
	command, ok := raw.(platform.WebViewCommand)
	if !ok || h == nil {
		return platform.ErrUnsupported
	}
	if command.Kind == platform.WebViewCmdClose {
		delete(w.webHosts, id)
		h.dispose()
		return nil
	}
	if !h.live() {
		return errWebHostClosed
	}
	if command.Kind == platform.WebViewCmdReply {
		h.reply(command)
		return nil
	}
	if h.createErr != nil {
		if webCommandLoadsPage(command) {
			h.createLoadPending = false
		}
		return h.createErr
	}
	if h.terminated && command.Kind != platform.WebViewCmdNavigate && command.Kind != platform.WebViewCmdReload {
		return errWebTerminated
	}
	switch command.Kind {
	case platform.WebViewCmdNavigate:
		if !h.allowNavigation(command.URL) {
			return fmt.Errorf("win32: WebView navigation denied")
		}
	case platform.WebViewCmdBack, platform.WebViewCmdReload, platform.WebViewCmdEval, platform.WebViewCmdPostMessage:
	default:
		return platform.ErrUnsupported
	}
	if h.browserLost {
		return h.restart(command)
	}
	if !h.ready {
		h.commands = append(h.commands, command)
		return nil
	}
	return h.command(command)
}
