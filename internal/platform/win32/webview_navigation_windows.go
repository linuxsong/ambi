//go:build windows

package win32

import (
	"fmt"
	"maps"
	"slices"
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

type webEventSub struct {
	object       comObject
	removeMethod int
	token        int64
	handler      comObject
}

type webEventGroup struct {
	retired bool
	subs    []webEventSub
}

type webEventBinding struct {
	addMethod    int
	removeMethod int
	iid          windows.GUID
	name         string
	policy       webEventPolicy
	handle       func(*webEventGroup, comObject)
	fallback     func(comObject)
}

func (h *webHost) installWebEvents(startEpoch uint64) error {
	env := h.environment
	events := []webEventBinding{
		{webAddNavigationStarting, webAddNavigationStarting + 1, iidWebNavigationStarting, "NavigationStarting", webEventNavigation,
			func(group *webEventGroup, args comObject) { h.navigationStarting(group, args, true) },
			func(args comObject) { args.call(webCancelNavigation, 1) }},
		{webAddFrameNavigationStarting, webAddFrameNavigationStarting + 1, iidWebNavigationStarting, "FrameNavigationStarting", webEventNavigation,
			func(group *webEventGroup, args comObject) { h.navigationStarting(group, args, false) },
			func(args comObject) { args.call(webCancelNavigation, 1) }},
		{webAddNavigationCompleted, webAddNavigationCompleted + 1, iidWebNavigationCompleted, "NavigationCompleted", webEventActiveOnly,
			h.navigationCompleted, nil},
		{webAddContentLoading, webAddContentLoading + 1, iidWebContentLoading, "ContentLoading", webEventActiveOnly,
			h.contentLoading, nil},
		{webAddSourceChanged, webAddSourceChanged + 1, iidWebSourceChanged, "SourceChanged", webEventActiveOnly,
			func(group *webEventGroup, _ comObject) {
				if source, ok := webString(h.core, webGetSource); ok && h.isGroupDelivering(group, webEventActiveOnly) {
					h.navigation.source = source
					h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNavigate, URL: source})
				}
			}, nil},
		{webAddDocumentTitleChanged, webAddDocumentTitleChanged + 1, iidWebTitleChanged, "DocumentTitleChanged", webEventActiveOnly,
			func(group *webEventGroup, _ comObject) {
				if title, ok := webString(h.core, webGetDocumentTitle); ok && h.isGroupDelivering(group, webEventActiveOnly) {
					h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTitle, Title: title})
				}
			}, nil},
		{webAddMessageReceived, webAddMessageReceived + 1, iidWebMessageReceived, "WebMessageReceived", webEventActiveOnly,
			h.messageReceived, nil},
		{webAddNewWindowRequested, webAddNewWindowRequested + 1, iidWebNewWindowRequested, "NewWindowRequested", webEventFallbackOnInactive,
			h.newWebWindow,
			func(args comObject) { args.call(webHandleNewWindow, 1) }},
		{webAddScriptDialog, webAddScriptDialog + 1, iidWebScriptDialog, "ScriptDialogOpening", webEventFallbackOnInactive,
			h.scriptDialog,
			func(args comObject) {
				if nativeKind, ok := webUint(args, webDialogKind); ok && nativeKind == 3 {
					args.call(webDialogAccept)
				}
			}},
		{webAddProcessFailed, webAddProcessFailed + 1, iidWebProcessFailed, "ProcessFailed", webEventLifecycle,
			func(group *webEventGroup, args comObject) { h.processFailed(group, env, args) }, nil},
	}
	return h.bindWebEvents(startEpoch, h.core, events)
}

func (h *webHost) bindWebEvents(startEpoch uint64, object comObject, events []webEventBinding) error {
	if object == 0 || !h.live() || !h.session.matchesStarting(startEpoch) {
		return errWebHostClosed
	}
	object.call(unknownAddRef)
	defer object.release()
	group := h.events
	if group == nil {
		group = &webEventGroup{}
		h.events = group
	}
	for _, event := range events {
		if !h.isGroupActive(group) {
			return errWebHostClosed
		}
		if err := h.bindOneWebEvent(group, object, event); err != nil {
			return err
		}
	}
	return nil
}

func (h *webHost) bindOneWebEvent(group *webEventGroup, object comObject, event webEventBinding) error {
	handler, err := newCOMHandler(event.iid, func(_, args uintptr) uint32 {
		if !h.isGroupActive(group) {
			return 0
		}
		obj := comObject(args)
		switch h.session.eventAction(event.policy) {
		case webEventDeliver:
			event.handle(group, obj)
		case webEventFallback:
			if event.fallback != nil {
				event.fallback(obj)
			}
		case webEventDrop:
		}
		return 0
	})
	if err != nil {
		return err
	}
	var token int64
	hr := object.call(event.addMethod, uintptr(handler), uintptr(unsafe.Pointer(&token)))
	if failed(hr) {
		handler.release()
		return hresultError("add_"+event.name, hr)
	}
	if !h.isGroupActive(group) {
		disconnectCOMHandler(handler)
		object.call(event.removeMethod, uintptr(token))
		handler.release()
		return errWebHostClosed
	}
	group.subs = append(group.subs, webEventSub{
		object:       object,
		removeMethod: event.removeMethod,
		token:        token,
		handler:      handler,
	})
	return nil
}

// unbindWebEvents silences every handler in the group before calling remove_*
// and releasing our references, preventing cross-handler reentrancy during teardown.
func unbindWebEvents(group *webEventGroup) {
	if group == nil {
		return
	}
	group.retired = true
	for i := range group.subs {
		disconnectCOMHandler(group.subs[i].handler)
	}
	for i := range group.subs {
		unbindWebEventSub(&group.subs[i])
	}
	group.subs = nil
}

func unbindWebEventSub(sub *webEventSub) {
	if sub == nil || sub.handler == 0 {
		return
	}
	disconnectCOMHandler(sub.handler)
	if sub.object != 0 {
		sub.object.call(sub.removeMethod, uintptr(sub.token))
	}
	sub.handler.release()
	*sub = webEventSub{}
}

func webString(object comObject, method int) (string, bool) {
	var value uintptr
	hr := object.call(method, uintptr(unsafe.Pointer(&value)))
	return taskString(value), !failed(hr)
}

func (h *webHost) navigationStarting(group *webEventGroup, args comObject, mainFrame bool) {
	address, ok := webString(args, webGetNavigationURI)
	if !h.isGroupActive(group) {
		args.call(webCancelNavigation, 1)
		return
	}
	allowed := ok && h.session.eventAction(webEventNavigation) == webEventDeliver && h.allowNavigation(address)
	if !h.isGroupDelivering(group, webEventNavigation) {
		args.call(webCancelNavigation, 1)
		return
	}
	if !allowed || h.core == 0 {
		args.call(webCancelNavigation, 1)
	}
	if !mainFrame || h.core == 0 {
		return
	}

	var redirected int32
	args.call(webGetNavigationRedirected, uintptr(unsafe.Pointer(&redirected)))
	if !h.isGroupDelivering(group, webEventNavigation) {
		args.call(webCancelNavigation, 1)
		return
	}
	var id uint64
	hr := args.call(webGetStartingNavigationID, uintptr(unsafe.Pointer(&id)))
	if !h.isGroupDelivering(group, webEventNavigation) {
		args.call(webCancelNavigation, 1)
		return
	}
	if !failed(hr) {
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

func (h *webHost) contentLoading(group *webEventGroup, args comObject) {
	var id uint64
	hr := args.call(webGetContentNavigationID, uintptr(unsafe.Pointer(&id)))
	if !failed(hr) && h.isGroupDelivering(group, webEventActiveOnly) {
		h.navigation.settled(id)
	}
}

func (h *webHost) navigationCompleted(group *webEventGroup, args comObject) {
	var id uint64
	args.call(webGetCompletedNavigationID, uintptr(unsafe.Pointer(&id)))
	if !h.isGroupDelivering(group, webEventActiveOnly) {
		return
	}
	request := h.navigations[id]
	delete(h.navigations, id)
	h.navigation.settled(id)
	if request.silent {
		return
	}

	event := platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: request.address}
	var success, status int32
	hr := args.call(webGetNavigationSuccess, uintptr(unsafe.Pointer(&success)))
	if !h.isGroupDelivering(group, webEventActiveOnly) {
		return
	}
	switch {
	case failed(hr):
		event.Err = hresultError("NavigationCompleted::get_IsSuccess", hr)
	case success == 0:
		args.call(webGetNavigationErrorStatus, uintptr(unsafe.Pointer(&status)))
		if !h.isGroupDelivering(group, webEventActiveOnly) {
			return
		}
		event.Err = fmt.Errorf("win32: WebView2 navigation failed (WebErrorStatus %d)", status)
	case request.address == "":
		event.URL, _ = webString(h.core, webGetSource)
		if !h.isGroupDelivering(group, webEventActiveOnly) {
			return
		}
	}
	h.postEvent(event)
	if event.Err == nil && h.session.isReady() && h.snapshot != nil && h.snapshot.ready && h.snapshot.image.Pixels == nil {
		h.snapshot = nil
		h.w.layoutWebHosts(h.w.webSpecs)
	}
}

func (h *webHost) messageReceived(group *webEventGroup, args comObject) {
	data, ok := webString(args, webGetMessageString)
	if !ok || !h.isGroupDelivering(group, webEventActiveOnly) {
		return
	}
	source, _ := webString(args, webGetMessageSource)
	if !h.isGroupDelivering(group, webEventActiveOnly) {
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventMessage, Data: data, Origin: webViewOrigin(source)})
}

// postEvent lets the native callback return before user code can start a
// modal loop or close the view, and uses runPosted's uiBusy guard. Events
// emitted during Recovering are staged until commitRecovery succeeds.
func (h *webHost) postEvent(event platform.WebViewEvent) {
	if h.session.isRecovering() {
		h.recoverEvents = append(h.recoverEvents, event)
		return
	}
	h.postEventAt(event, h.session.epoch)
}

func (h *webHost) postEventAt(event platform.WebViewEvent, epoch uint64) {
	h.w.p.Post(func() {
		if _, pending := h.dialogs[event.ReqID]; event.Kind == platform.WebViewEventDialog && !pending {
			return
		}
		if h.live() && h.session.matches(epoch) {
			h.w.h.HostEvent(h.spec.ID, event)
		}
	})
}

// postEvalEvent settles an already-detached or COM-completed Eval once on the
// owning host regardless of subsequent Reload/epoch transitions.
func (h *webHost) postEvalEvent(event platform.WebViewEvent) {
	h.w.p.Post(func() {
		if h.live() {
			h.w.h.HostEvent(h.spec.ID, event)
		}
	})
}

func (h *webHost) addDocumentScript(startEpoch uint64, script string, next func()) error {
	return asyncWebScript(h.core, webAddDocumentScript, "AddScriptToExecuteOnDocumentCreated", script,
		iidWebAddDocumentScriptCompleted, func(hr, _ uintptr) uint32 {
			if h.live() && h.session.matchesStarting(startEpoch) {
				if failed(uint32(hr)) {
					h.fail(startEpoch, hresultError("AddScriptToExecuteOnDocumentCreated completion", uint32(hr)))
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
	return h.recoverOrCall(url, func() error {
		return h.stringCommand(webNavigate, "Navigate", url)
	})
}

func (h *webHost) reload() error {
	if h.session.isTerminated() && h.navigation.pending != "" {
		return h.navigate(h.navigation.pending)
	}
	return h.recoverOrCall("", func() error {
		if hr := h.core.call(webReload); failed(hr) {
			return hresultError("Reload", hr)
		}
		return nil
	})
}

func (h *webHost) recoverOrCall(navURL string, call func() error) error {
	if h.core == 0 {
		return errWebHostClosed
	}
	switch h.session.phase {
	case webPhaseReady:
		startEpoch := h.session.epoch
		prevNav := h.navigation
		prevNav.awaiting = slices.Clone(h.navigation.awaiting)
		if navURL != "" {
			h.navigation.start(navURL)
		}
		if err := call(); err != nil {
			if h.live() && h.session.matches(startEpoch) {
				h.navigation = prevNav
			}
			return err
		}
		return nil
	case webPhaseTerminated:
		prevNav := h.navigation
		prevNav.awaiting = slices.Clone(h.navigation.awaiting)
		prevNavs := maps.Clone(h.navigations)
		recoverEpoch, ok := h.session.beginRecovery()
		if !ok {
			return errWebTerminated
		}
		h.navigations = nil
		h.recoverEvents = nil
		if navURL != "" {
			h.navigation.start(navURL)
		}
		if err := call(); err != nil {
			if repostID, rolledBack := h.session.rollbackRecovery(recoverEpoch); rolledBack {
				h.recoverEvents = nil
				h.navigation = prevNav
				h.navigations = prevNavs
				if repostID != 0 && h.live() {
					h.postTerminationWork(repostID)
				}
			} else if h.live() && h.session.isTerminated() && h.session.matches(recoverEpoch+1) {
				h.navigation = prevNav
				h.navigation.awaiting = nil
				h.recoverEvents = nil
			}
			return err
		}
		if h.live() && h.session.commitRecovery(recoverEpoch) {
			staged := h.recoverEvents
			h.recoverEvents = nil
			for i := range staged {
				h.postEventAt(staged[i], recoverEpoch)
			}
			h.snapshot = nil
			h.w.clearWebMenuRequest(h)
			req := h.detachWebRequests()
			cmds := h.detachQueuedCommands()
			h.w.layoutWebHosts(h.w.webSpecs)
			h.settleDetachedRequests(req, cmds, errWebTerminated, true, false)
		}
		return nil
	case webPhaseDisposed:
		return errWebHostClosed
	default:
		return errWebTerminated
	}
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
