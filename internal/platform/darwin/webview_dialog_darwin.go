//go:build darwin && !ios && arm64

package darwin

import (
	"log/slog"
	"slices"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

// JavaScript dialogs, file choosers and new windows (ADR-014). WebKit raises
// an exception when a completion handler is released without being called,
// so every request is completed exactly once: by WebViewCmdReply, or as
// cancelled when the host is destroyed or its content process ends.

type webRequestKind uint8

const (
	webRequestAlert webRequestKind = iota + 1
	webRequestConfirm
	webRequestPrompt
	webRequestFiles
)

type webRequest struct {
	kind    webRequestKind
	handler objc.Block // heap copy, released after the call
}

const (
	webAlertSel   = "webView:runJavaScriptAlertPanelWithMessage:initiatedByFrame:completionHandler:"
	webConfirmSel = "webView:runJavaScriptConfirmPanelWithMessage:initiatedByFrame:completionHandler:"
	webPromptSel  = "webView:runJavaScriptTextInputPanelWithPrompt:defaultText:initiatedByFrame:completionHandler:"
	webFilesSel   = "webView:runOpenPanelWithParameters:initiatedByFrame:completionHandler:"
	webCreateSel  = "webView:createWebViewWithConfiguration:forNavigationAction:windowFeatures:"

	webPanelEnc  = "v48@0:8@16@24@32@?40"
	webPromptEnc = "v56@0:8@16@24@32@40@?48"
	webCreateEnc = "@48@0:8@16@24@32@40"
)

func webUIDelegateProtocol() *objc.Protocol {
	return webProtocol("WKUIDelegate", map[objc.SEL]string{
		sel(webAlertSel): webPanelEnc, sel(webConfirmSel): webPanelEnc, sel(webPromptSel): webPromptEnc,
		sel(webFilesSel): webPanelEnc, sel(webCreateSel): webCreateEnc,
	}, false)
}

// addWebUIMethods adds the WKUIDelegate methods. Like the decision handlers,
// their completion handlers are blocks (@?), so they get explicit encodings.
func addWebUIMethods(c objc.Class) {
	c.AddMethod(sel(webAlertSel), objc.NewIMP(func(self objc.ID, _ objc.SEL, _, message, frame objc.ID, handler objc.Block) {
		webDialog(self, webRequestAlert, message, 0, frame, handler)
	}), webPanelEnc)
	c.AddMethod(sel(webConfirmSel), objc.NewIMP(func(self objc.ID, _ objc.SEL, _, message, frame objc.ID, handler objc.Block) {
		webDialog(self, webRequestConfirm, message, 0, frame, handler)
	}), webPanelEnc)
	c.AddMethod(sel(webPromptSel), objc.NewIMP(func(self objc.ID, _ objc.SEL, _, message, defaultText, frame objc.ID, handler objc.Block) {
		webDialog(self, webRequestPrompt, message, defaultText, frame, handler)
	}), webPromptEnc)
	c.AddMethod(sel(webFilesSel), objc.NewIMP(webOpenPanel), webPanelEnc)
	c.AddMethod(sel(webCreateSel), objc.NewIMP(webCreateWebView), webCreateEnc)
}

func webDialog(self objc.ID, kind webRequestKind, message, defaultText, frame objc.ID, handler objc.Block) {
	assertMain("WKWebView JavaScript dialog")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	h := webDelegates[self]
	if h == nil || h.view == 0 || h.terminated {
		webCallHandler(kind, handler, false, "", nil)
		return
	}
	dialog := map[webRequestKind]platform.WebViewDialogKind{
		webRequestAlert: platform.WebViewDialogAlert, webRequestConfirm: platform.WebViewDialogConfirm,
		webRequestPrompt: platform.WebViewDialogPrompt,
	}[kind]
	h.postEvent(platform.WebViewEvent{
		Kind: platform.WebViewEventDialog, ReqID: h.addRequest(kind, handler), Dialog: dialog,
		Data: goString(message), Default: goString(defaultText),
		Origin: webOrigin(send(frame, "securityOrigin")), MainFrame: sendBool(frame, "isMainFrame"),
	})
}

func webOpenPanel(self objc.ID, _ objc.SEL, _, params, _ objc.ID, handler objc.Block) {
	assertMain("WKWebView open panel")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	h := webDelegates[self]
	if h == nil || h.view == 0 || h.terminated {
		webCallHandler(webRequestFiles, handler, false, "", nil)
		return
	}
	h.postEvent(platform.WebViewEvent{
		Kind: platform.WebViewEventFileChooser, ReqID: h.addRequest(webRequestFiles, handler),
		Multiple:    sendBool(params, "allowsMultipleSelection"),
		Directories: sendBool(params, "allowsDirectories"),
	})
}

// webCreateWebView handles window.open. Without a user gesture WebKit blocks
// it before asking (javaScriptCanOpenWindowsAutomatically is NO). Returning
// nil opens nothing and gives the page null.
func webCreateWebView(self objc.ID, _ objc.SEL, _, _, action, _ objc.ID) objc.ID {
	assertMain("WKWebView createWebView")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	if h := webDelegates[self]; h != nil {
		h.newWindow(send(send(action, "request"), "URL"))
	}
	return 0
}

func (h *webHost) newWindow(address objc.ID) {
	u := goString(send(address, "absoluteString"))
	if u == "" || u == "about:blank" {
		slog.Debug("WebView ignored a new window without an address", "url", u)
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNewWindow, URL: u})
}

func (h *webHost) addRequest(kind webRequestKind, handler objc.Block) uint64 {
	if h.requests == nil {
		h.requests = make(map[uint64]webRequest)
	}
	h.nextRequest++
	h.requests[h.nextRequest] = webRequest{kind: kind, handler: handler.Copy()}
	return h.nextRequest
}

// reply completes request id; an unknown id was completed or cancelled.
func (h *webHost) reply(id uint64, ok bool, text string, paths []string) {
	r, found := h.requests[id]
	if !found {
		return
	}
	delete(h.requests, id)
	webCallHandler(r.kind, r.handler, ok, text, paths)
	r.handler.Release()
}

// cancelRequests completes every pending request as cancelled.
func (h *webHost) cancelRequests() {
	ids := make([]uint64, 0, len(h.requests))
	for id := range h.requests {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		h.reply(id, false, "", nil)
	}
}

// dialogOpen reports whether a JavaScript dialog blocks the page. WebKit
// does not complete snapshots then.
func (h *webHost) dialogOpen() bool {
	for _, r := range h.requests {
		if r.kind != webRequestFiles {
			return true
		}
	}
	return false
}

func webCallHandler(kind webRequestKind, handler objc.Block, ok bool, text string, paths []string) {
	// A foreign block is absent from purego's Go callback cache; see webDecision.
	var invoke uintptr
	memcpyFn(unsafe.Pointer(&invoke), uintptr(handler)+16, unsafe.Sizeof(invoke))
	withPool(func() {
		var arg uintptr
		switch kind {
		case webRequestConfirm:
			if ok {
				arg = 1
			}
		case webRequestPrompt:
			if ok {
				arg = uintptr(nsString(text))
			}
		case webRequestFiles:
			if ok && len(paths) > 0 {
				urls := send(class("NSMutableArray"), "array")
				for _, p := range paths {
					send(urls, "addObject:", send(class("NSURL"), "fileURLWithPath:", nsString(p)))
				}
				arg = uintptr(urls)
			}
		}
		if kind == webRequestAlert {
			purego.SyscallN(invoke, uintptr(handler))
		} else {
			purego.SyscallN(invoke, uintptr(handler), arg)
		}
	})
}
