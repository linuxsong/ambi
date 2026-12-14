//go:build windows

package win32

import (
	"fmt"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	// ICoreWebView2.
	webGetSource                  = 4
	webNavigate                   = 5
	webAddNavigationStarting      = 7
	webAddContentLoading          = 9
	webAddSourceChanged           = 11
	webAddNavigationCompleted     = 15
	webAddFrameNavigationStarting = 17
	webAddDocumentScript          = 27
	webExecuteScript              = 29
	webReload                     = 31
	webPostMessage                = 33
	webAddMessageReceived         = 34
	webGoBack                     = 40
	webAddNewWindowRequested      = 44
	webAddDocumentTitleChanged    = 46
	webGetDocumentTitle           = 48

	// ICoreWebView2ContentLoadingEventArgs.
	webGetContentNavigationID = 4

	// ICoreWebView2NavigationStartingEventArgs.
	webGetNavigationURI        = 3
	webGetNavigationRedirected = 5
	webCancelNavigation        = 8
	webGetStartingNavigationID = 9

	// ICoreWebView2NavigationCompletedEventArgs.
	webGetNavigationSuccess     = 3
	webGetNavigationErrorStatus = 4
	webGetCompletedNavigationID = 5

	// ICoreWebView2WebMessageReceivedEventArgs.
	webGetMessageSource = 3
	webGetMessageString = 5

	// ICoreWebView2NewWindowRequestedEventArgs.
	webHandleNewWindow = 6
)

var (
	iidWebContentLoading = windows.GUID{Data1: 0x364471e7, Data2: 0xf2be, Data3: 0x4910,
		Data4: [8]byte{0xbd, 0xba, 0xd7, 0x20, 0x77, 0xd5, 0x1c, 0x4b}}
	iidWebNavigationStarting = windows.GUID{Data1: 0x9adbe429, Data2: 0xf36d, Data3: 0x432b,
		Data4: [8]byte{0x9d, 0xdc, 0xf8, 0x88, 0x1f, 0xbd, 0x76, 0xe3}}
	iidWebNavigationCompleted = windows.GUID{Data1: 0xd33a35bf, Data2: 0x1c49, Data3: 0x4f98,
		Data4: [8]byte{0x93, 0xab, 0x00, 0x6e, 0x05, 0x33, 0xfe, 0x1c}}
	iidWebSourceChanged = windows.GUID{Data1: 0x3c067f9f, Data2: 0x5388, Data3: 0x4772,
		Data4: [8]byte{0x8b, 0x48, 0x79, 0xf7, 0xef, 0x1a, 0xb3, 0x7c}}
	iidWebTitleChanged = windows.GUID{Data1: 0xf5f2b923, Data2: 0x953e, Data3: 0x4042,
		Data4: [8]byte{0x9f, 0x95, 0xf3, 0xa1, 0x18, 0xe1, 0xaf, 0xd4}}
	iidWebMessageReceived = windows.GUID{Data1: 0x57213f19, Data2: 0x00e6, Data3: 0x49fa,
		Data4: [8]byte{0x8e, 0x07, 0x89, 0x8e, 0xa0, 0x1e, 0xcb, 0xd2}}
	iidWebNewWindowRequested = windows.GUID{Data1: 0xd4c185fe, Data2: 0xc81c, Data3: 0x4989,
		Data4: [8]byte{0x97, 0xaf, 0x2d, 0x3f, 0xa7, 0xab, 0x56, 0x51}}
	iidWebAddDocumentScriptCompleted = windows.GUID{Data1: 0xb99369f3, Data2: 0x9b11, Data3: 0x47b5,
		Data4: [8]byte{0xbc, 0x6f, 0x8e, 0x78, 0x95, 0xfc, 0xea, 0x17}}
	iidWebExecuteScriptCompleted = windows.GUID{Data1: 0x49511172, Data2: 0xcc67, Data3: 0x4bca,
		Data4: [8]byte{0x99, 0x23, 0x13, 0x71, 0x12, 0xf4, 0xc4, 0xcc}}
)

const webPageBridge = `if (window.top === window) {
	window.ambi = {
		postMessage(data) { window.chrome.webview.postMessage(String(data)); }
	};
	window.chrome.webview.addEventListener("message", event => {
		window.ambi?.onMessage?.(event.data);
	});
}`

type webNavigationRequest struct {
	address string
	silent  bool // The policy rejected the initial request before LoadStart.
}

type webEventBinding struct {
	method int
	iid    windows.GUID
	name   string
	handle func(comObject)
}

func (h *webHost) installWebEvents() error {
	events := []webEventBinding{
		{webAddNavigationStarting, iidWebNavigationStarting, "NavigationStarting", func(args comObject) {
			h.navigationStarting(args, true)
		}},
		{webAddFrameNavigationStarting, iidWebNavigationStarting, "FrameNavigationStarting", func(args comObject) {
			h.navigationStarting(args, false)
		}},
		{webAddNavigationCompleted, iidWebNavigationCompleted, "NavigationCompleted", h.navigationCompleted},
		{webAddContentLoading, iidWebContentLoading, "ContentLoading", h.contentLoading},
		{webAddSourceChanged, iidWebSourceChanged, "SourceChanged", func(comObject) {
			if source, ok := webString(h.core, webGetSource); ok && !h.terminated {
				h.navigation.source = source
				h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNavigate, URL: source})
			}
		}},
		{webAddDocumentTitleChanged, iidWebTitleChanged, "DocumentTitleChanged", func(comObject) {
			if title, ok := webString(h.core, webGetDocumentTitle); ok && !h.terminated {
				h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTitle, Title: title})
			}
		}},
		{webAddMessageReceived, iidWebMessageReceived, "WebMessageReceived", h.messageReceived},
		{webAddNewWindowRequested, iidWebNewWindowRequested, "NewWindowRequested", h.newWebWindow},
		{webAddScriptDialog, iidWebScriptDialog, "ScriptDialogOpening", h.scriptDialog},
		{webAddProcessFailed, iidWebProcessFailed, "ProcessFailed", h.processFailed},
	}
	return h.bindWebEvents(h.core, events)
}

func (h *webHost) bindWebEvents(object comObject, events []webEventBinding) error {
	generation := h.generation
	for _, event := range events {
		handler, err := newCOMHandler(event.iid, func(_, args uintptr) uint32 {
			if h.live() && h.core != 0 && h.generation == generation {
				event.handle(comObject(args))
			}
			return 0
		})
		if err != nil {
			return err
		}
		var token int64 // EventRegistrationToken; Controller.Close removes these subscriptions.
		hr := object.call(event.method, uintptr(handler), uintptr(unsafe.Pointer(&token)))
		handler.release()
		if failed(hr) {
			return hresultError("add_"+event.name, hr)
		}
	}
	return nil
}

func webString(object comObject, method int) (string, bool) {
	var value uintptr
	hr := object.call(method, uintptr(unsafe.Pointer(&value)))
	return taskString(value), !failed(hr)
}

func (h *webHost) navigationStarting(args comObject, mainFrame bool) {
	address, ok := webString(args, webGetNavigationURI)
	allowed := ok && !h.terminated && h.allowNavigation(address)
	if !allowed || !h.live() || h.core == 0 {
		args.call(webCancelNavigation, 1)
	}
	if !mainFrame || !h.live() || h.core == 0 || h.terminated {
		return
	}

	var redirected int32
	args.call(webGetNavigationRedirected, uintptr(unsafe.Pointer(&redirected)))
	var id uint64
	if hr := args.call(webGetStartingNavigationID, uintptr(unsafe.Pointer(&id))); !failed(hr) {
		if h.navigations == nil {
			h.navigations = make(map[uint64]webNavigationRequest)
		}
		// Redirects reuse the original ID. Keep the final URL for completion,
		// and settle the pending command even when the initial request is denied.
		h.navigations[id] = webNavigationRequest{address: address, silent: !allowed && redirected == 0}
		if redirected == 0 {
			h.navigation.started(id, address)
		}
	}
	if allowed && redirected == 0 {
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoadStart, URL: address})
	}
}

func (h *webHost) allowNavigation(address string) bool {
	if address == "" {
		return false
	}
	if policy, ok := h.w.h.(platform.HostNavigationPolicy); ok {
		p := h.w.p
		p.enterUI()
		defer p.leaveUI()
		return policy.HostAllowNavigation(h.spec.ID, address)
	}
	return platform.DefaultWebNavigation(address)
}

func (h *webHost) contentLoading(args comObject) {
	if h.terminated {
		return
	}
	var id uint64
	if hr := args.call(webGetContentNavigationID, uintptr(unsafe.Pointer(&id))); !failed(hr) {
		h.navigation.settled(id)
	}
}

func (h *webHost) navigationCompleted(args comObject) {
	if h.terminated {
		return
	}
	var id uint64
	args.call(webGetCompletedNavigationID, uintptr(unsafe.Pointer(&id)))
	request := h.navigations[id]
	delete(h.navigations, id)
	h.navigation.settled(id)
	if request.silent {
		return
	}

	event := platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: request.address}
	var success, status int32
	hr := args.call(webGetNavigationSuccess, uintptr(unsafe.Pointer(&success)))
	switch {
	case failed(hr):
		event.Err = hresultError("NavigationCompleted::get_IsSuccess", hr)
	case success == 0:
		args.call(webGetNavigationErrorStatus, uintptr(unsafe.Pointer(&status)))
		event.Err = fmt.Errorf("win32: WebView2 navigation failed (WebErrorStatus %d)", status)
	case request.address == "":
		event.URL, _ = webString(h.core, webGetSource)
	}
	h.postEvent(event)
	if event.Err == nil && h.snapshot != nil && h.snapshot.ready && h.snapshot.image.Pixels == nil {
		h.snapshot = nil
		h.w.layoutWebHosts(h.w.webSpecs)
	}
}

func (h *webHost) messageReceived(args comObject) {
	if h.terminated {
		return
	}
	data, ok := webString(args, webGetMessageString)
	if !ok {
		return
	}
	source, _ := webString(args, webGetMessageSource)
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventMessage, Data: data, Origin: webViewOrigin(source)})
}

// postEvent lets the native callback return before user code can start a
// modal loop or close the view, and uses runPosted's uiBusy guard. Stale
// non-eval page events queued before a logical or native generation boundary
// are dropped once generation or logicalGen advances.
func (h *webHost) postEvent(event platform.WebViewEvent) {
	gen, logicalGen := h.generation, h.logicalGen
	h.w.p.Post(func() {
		if _, pending := h.dialogs[event.ReqID]; event.Kind == platform.WebViewEventDialog && !pending {
			return
		}
		if h.live() && h.generation == gen && h.logicalGen == logicalGen {
			h.w.h.HostEvent(h.spec.ID, event)
		}
	})
}

// postEvalEvent settles an already-detached or COM-completed Eval once on the
// owning host regardless of subsequent Reload/logicalGen transitions.
func (h *webHost) postEvalEvent(event platform.WebViewEvent) {
	h.w.p.Post(func() {
		if h.live() {
			h.w.h.HostEvent(h.spec.ID, event)
		}
	})
}

func (h *webHost) addDocumentScript(script string, next func()) error {
	generation, logicalGen := h.generation, h.logicalGen
	return asyncWebScript(h.core, webAddDocumentScript, "AddScriptToExecuteOnDocumentCreated", script,
		iidWebAddDocumentScriptCompleted, func(hr, _ uintptr) uint32 {
			if h.live() && h.generation == generation && h.logicalGen == logicalGen && !h.terminated {
				if failed(uint32(hr)) {
					h.fail(hresultError("AddScriptToExecuteOnDocumentCreated completion", uint32(hr)))
				} else {
					next()
				}
			}
			return 0
		})
}

func asyncWebScript(object comObject, method int, name, script string, iid windows.GUID, done comInvoke) error {
	text, err := windows.UTF16PtrFromString(script)
	if err != nil {
		return err
	}
	handler, err := newCOMHandler(iid, done)
	if err != nil {
		return err
	}
	defer handler.release()
	if hr := object.call(method, uintptr(unsafe.Pointer(text)), uintptr(handler)); failed(hr) {
		return hresultError(name, hr)
	}
	return nil
}

func (h *webHost) command(command platform.WebViewCommand) error {
	switch command.Kind {
	case platform.WebViewCmdNavigate:
		return h.navigate(command.URL)
	case platform.WebViewCmdBack:
		if hr := h.core.call(webGoBack); failed(hr) {
			return hresultError("GoBack", hr)
		}
	case platform.WebViewCmdReload:
		return h.reload()
	case platform.WebViewCmdPostMessage:
		return h.stringCommand(webPostMessage, "PostWebMessageAsString", command.Data)
	case platform.WebViewCmdEval:
		return h.eval(command)
	}
	return nil
}

func (h *webHost) navigate(url string) error {
	previous, recovering := h.navigation, h.terminated
	h.navigation.start(url)
	h.terminated = false
	if h.core == 0 {
		h.navigation, h.terminated = previous, recovering
		return errWebHostClosed
	}
	if err := h.stringCommand(webNavigate, "Navigate", url); err != nil {
		h.navigation, h.terminated = previous, recovering
		return err
	}
	if recovering {
		h.logicalGen++
		req := h.detachWebRequests()
		cmds := h.detachQueuedCommands()
		h.navigations = nil
		h.snapshot = nil
		h.w.layoutWebHosts(h.w.webSpecs)
		h.settleDetachedRequests(req, cmds, errWebTerminated, true, false)
	}
	return nil
}

func (h *webHost) reload() error {
	recovering := h.terminated
	if recovering && h.navigation.pending != "" {
		return h.navigate(h.navigation.pending)
	}
	h.terminated = false
	if h.core == 0 {
		h.terminated = recovering
		return errWebHostClosed
	}
	if hr := h.core.call(webReload); failed(hr) {
		h.terminated = recovering
		return hresultError("Reload", hr)
	}
	if recovering {
		h.logicalGen++
		req := h.detachWebRequests()
		cmds := h.detachQueuedCommands()
		h.navigations = nil
		h.snapshot = nil
		h.w.layoutWebHosts(h.w.webSpecs)
		h.settleDetachedRequests(req, cmds, errWebTerminated, true, false)
	}
	return nil
}

func (h *webHost) stringCommand(method int, name, value string) error {
	text, err := windows.UTF16PtrFromString(value)
	if err != nil {
		return err
	}
	if hr := h.core.call(method, uintptr(unsafe.Pointer(text))); failed(hr) {
		return hresultError(name, hr)
	}
	return nil
}

func webCommandLoadsPage(command platform.WebViewCommand) bool {
	switch command.Kind {
	case platform.WebViewCmdNavigate, platform.WebViewCmdBack, platform.WebViewCmdReload:
		return true
	}
	return false
}

func (h *webHost) reportQueuedCommandError(command platform.WebViewCommand, err error) {
	if webCommandLoadsPage(command) {
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: command.URL, Err: err})
	} else if command.Kind == platform.WebViewCmdEval {
		h.postEvalEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: command.ReqID, Err: err})
	}
}
