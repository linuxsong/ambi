//go:build darwin && !ios && arm64

package darwin

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"strconv"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

const webPageBridge = `window.ambi = {
	postMessage(data) { window.webkit.messageHandlers.ambi.postMessage(String(data)); }
};`

var webDelegateClass objc.Class

func webHostApp(self objc.ID) *app {
	if h := webDelegates[self]; h != nil && h.w != nil {
		return h.w.app
	}
	return nil
}

var webDelegates = map[objc.ID]*webHost{}

func registerWebDelegate() error {
	msg := sel("userContentController:didReceiveScriptMessage:")
	action := sel("webView:decidePolicyForNavigationAction:decisionHandler:")
	response := sel("webView:decidePolicyForNavigationResponse:decisionHandler:")
	start := sel("webView:didStartProvisionalNavigation:")
	finish := sel("webView:didFinishNavigation:")
	failProvisional := sel("webView:didFailProvisionalNavigation:withError:")
	fail := sel("webView:didFailNavigation:withError:")
	commit := sel("webView:didCommitNavigation:")
	terminated := sel("webViewWebContentProcessDidTerminate:")
	protocols := []*objc.Protocol{
		webProtocol("WKScriptMessageHandler", map[objc.SEL]string{msg: "v32@0:8@16@24"}, true),
		webProtocol("WKNavigationDelegate", map[objc.SEL]string{
			action: "v40@0:8@16@24@?32", response: "v40@0:8@16@24@?32",
			start: "v32@0:8@16@24", finish: "v32@0:8@16@24",
			failProvisional: "v40@0:8@16@24@32", fail: "v40@0:8@16@24@32",
			commit: "v32@0:8@16@24", terminated: "v24@0:8@16",
		}, false),
		webUIDelegateProtocol(),
	}
	var err error
	webDelegateClass, err = registerClassGuarded("AmbiWebDelegate", objc.GetClass("NSObject"), protocols, []objc.MethodDef{
		{Cmd: msg, Fn: webScriptMessage},
		{Cmd: start, Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, _ objc.ID) {
			if a := webHostApp(self); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			if h := webDelegates[self]; h != nil {
				h.terminated = false
				h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoadStart, URL: h.url()})
			}
		}},
		{Cmd: commit, Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, navigation objc.ID) {
			if a := webHostApp(self); a != nil {
				a.enterCallback()
				defer a.leaveCallback()
			}
			if h := webDelegates[self]; h != nil {
				h.settleNavigation(navigation)
			}
		}},
		{Cmd: finish, Fn: func(self objc.ID, _ objc.SEL, _ objc.ID, _ objc.ID) { webLoadFinished(self, 0) }},
		{Cmd: failProvisional, Fn: webProvisionalFailed},
		{Cmd: fail, Fn: webLoadFailed},
		{Cmd: terminated, Fn: webProcessTerminated},
		{Cmd: sel("observeValueForKeyPath:ofObject:change:context:"), Fn: webObserve},
	})
	if err != nil {
		return err
	}
	// The decision handlers are Objective-C blocks (@?), not object pointers.
	webDelegateClass.AddMethod(action, objc.NewIMP(wrapWebDecisionMethod(webDecideAction)), "v40@0:8@16@24@?32")
	webDelegateClass.AddMethod(response, objc.NewIMP(wrapWebDecisionMethod(webDecideResponse)), "v40@0:8@16@24@?32")
	addWebUIMethods(webDelegateClass)
	return nil
}

func webProtocol(name string, methods map[objc.SEL]string, required bool) *objc.Protocol {
	if p := objc.GetProtocol(name); p != nil {
		return p
	}
	p := objc.AllocateProtocol(name)
	if parent := objc.GetProtocol("NSObject"); parent != nil {
		p.AddProtocol(parent)
	}
	for selector, encoding := range methods {
		p.AddMethodDescription(selector, encoding, required, true)
	}
	p.Register()
	return p
}

func webDecideAction(self objc.ID, _ objc.SEL, _ objc.ID, action objc.ID, decision objc.Block, called *bool) {
	assertMain("WKWebView navigation policy")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	address := send(send(action, "request"), "URL")
	h := webDelegates[self]
	if send(action, "targetFrame") == 0 {
		// A link to a new window (target=_blank): report it, open nothing.
		if h != nil {
			h.newWindow(address)
		}
		*called = true
		webDecision(decision, false)
		return
	}
	allow := h != nil && h.allows(address)
	*called = true
	webDecision(decision, allow)
}

func webDecideResponse(self objc.ID, _ objc.SEL, _ objc.ID, response objc.ID, decision objc.Block, called *bool) {
	assertMain("WKWebView navigation response policy")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	address := send(send(response, "response"), "URL")
	h := webDelegates[self]
	allow := h != nil && h.allows(address)
	*called = true
	webDecision(decision, allow)
}

func webDecision(block objc.Block, allow bool) {
	var policy uintptr
	if allow {
		policy = 1
	}
	invokeForeignBlock(uintptr(block), policy)
}

func (h *webHost) allows(address objc.ID) bool {
	u := goString(send(address, "absoluteString"))
	if u == "" || h.view == 0 {
		return false
	}
	if policy, ok := h.w.h.(platform.HostNavigationPolicy); ok {
		return policy.HostAllowNavigation(h.spec.ID, u)
	}
	return platform.DefaultWebNavigation(u)
}

func webLoadFailed(self objc.ID, _ objc.SEL, _, _ objc.ID, err objc.ID) {
	webLoadFinished(self, err)
}

func webProvisionalFailed(self objc.ID, _ objc.SEL, _, navigation objc.ID, err objc.ID) {
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	// A load cancelled by a newer Navigate fails here too; keep the newer one.
	if h := webDelegates[self]; h != nil {
		h.settleNavigation(navigation)
	}
	webLoadFinished(self, err)
}

// webProcessTerminated takes over recovery from WebKit: implementing the
// delegate method disables WebKit's automatic reload. The ui decides whether
// and when to send WebViewCmdReload.
func webProcessTerminated(self objc.ID, _ objc.SEL, _ objc.ID) {
	assertMain("WKWebView process termination")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	if h := webDelegates[self]; h != nil {
		h.terminated = true
		h.cancelRequests()
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
	}
}

func webLoadFinished(self objc.ID, err objc.ID) {
	assertMain("WKWebView navigation callback")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	if h := webDelegates[self]; h != nil {
		h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventLoad, URL: h.url(), Err: webError(err)})
	}
}

func (h *webHost) url() string {
	return goString(send(send(h.view, "URL"), "absoluteString"))
}

func webObserve(self objc.ID, _ objc.SEL, key, _, _ objc.ID, _ uintptr) {
	assertMain("WKWebView observer")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	h := webDelegates[self]
	if h == nil {
		return
	}
	switch goString(key) {
	case "URL":
		if u := h.url(); u != "" && u != h.lastURL {
			h.lastURL = u
			h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNavigate, URL: u})
		}
	case "title":
		title := goString(send(h.view, "title"))
		if title != h.lastTitle {
			h.lastTitle = title
			h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventTitle, Title: title})
		}
	}
}

func webScriptMessage(self objc.ID, _ objc.SEL, _ objc.ID, msg objc.ID) {
	assertMain("WKWebView script message")
	if a := webHostApp(self); a != nil {
		a.enterCallback()
		defer a.leaveCallback()
	}
	h := webDelegates[self]
	frame := send(msg, "frameInfo")
	if h == nil || !sendBool(frame, "isMainFrame") {
		return
	}
	body := send(msg, "body")
	if !sendBool(body, "isKindOfClass:", class("NSString")) {
		return
	}
	switch goString(send(msg, "name")) {
	case "ambi":
		h.postEvent(platform.WebViewEvent{
			Kind: platform.WebViewEventMessage, Data: goString(body),
			Origin: webOrigin(send(frame, "securityOrigin")),
		})
	case "ambiFocus":
		switch goString(body) {
		case "previous":
			h.leaveWebFocus(-1)
		case "next":
			h.leaveWebFocus(1)
		}
	}
}

func webOrigin(origin objc.ID) string {
	scheme := goString(send(origin, "protocol"))
	host := goString(send(origin, "host"))
	if (scheme != "http" && scheme != "https") || host == "" {
		return "null"
	}
	host = strings.Trim(host, "[]")
	if port := int(send(origin, "port")); port != 0 && !(scheme == "http" && port == 80) && !(scheme == "https" && port == 443) {
		host = net.JoinHostPort(host, strconv.Itoa(port))
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

func (h *webHost) installDelegate(content objc.ID) {
	h.delegate = send(objc.ID(webDelegateClass), "new")
	webDelegates[h.delegate] = h
	send(content, "addScriptMessageHandler:name:", h.delegate, nsString("ambi"))
	send(h.view, "setNavigationDelegate:", h.delegate)
	send(h.view, "setUIDelegate:", h.delegate)
	for _, key := range []string{"URL", "title"} {
		send(h.view, "addObserver:forKeyPath:options:context:", h.delegate, nsString(key), uint64(0), uintptr(0))
	}
}

func (h *webHost) removeDelegate() {
	if h.delegate != 0 {
		delete(webDelegates, h.delegate)
	}
	if h.content != 0 {
		h.removeFocusScript()
	}
	if h.view != 0 {
		if h.delegate != 0 {
			for _, key := range []string{"URL", "title"} {
				send(h.view, "removeObserver:forKeyPath:", h.delegate, nsString(key))
			}
		}
		send(h.view, "setNavigationDelegate:", objc.ID(0))
		send(h.view, "setUIDelegate:", objc.ID(0))
	}
	if h.content != 0 {
		send(h.content, "removeScriptMessageHandlerForName:", nsString("ambi"))
		send(h.content, "removeAllUserScripts")
		send(h.content, "release")
	}
	if h.delegate != 0 {
		send(h.delegate, "release")
	}
	h.delegate, h.content = 0, 0
}

func webUserScript(content objc.ID, js string) {
	if js == "" {
		return
	}
	script := send(send(class("WKUserScript"), "alloc"), "initWithSource:injectionTime:forMainFrameOnly:",
		nsString(js), int64(0), true)
	send(content, "addUserScript:", script)
	send(script, "release")
}

func (h *webHost) postEvent(event platform.WebViewEvent) {
	// Keep application handlers outside WebKit's delegate stack: they may
	// close this web view, change focus, or navigate again.
	h.w.app.Post(func() {
		if event.Kind == platform.WebViewEventDialog || event.Kind == platform.WebViewEventFileChooser {
			if _, pending := h.requests[event.ReqID]; !pending || h.terminated {
				return
			}
		}
		if h.view != 0 && h.w.live() && h.w.webActive() {
			h.w.h.HostEvent(h.spec.ID, event)
		}
	})
}

func webError(err objc.ID) error {
	if err == 0 {
		return nil
	}
	return errors.New(goString(send(err, "localizedDescription")))
}

func (h *webHost) navigate(raw string) error {
	u := send(class("NSURL"), "URLWithString:", nsString(raw))
	if !h.allows(u) {
		return fmt.Errorf("darwin: WebView navigation denied")
	}
	var navigation objc.ID
	if sendBool(u, "isFileURL") {
		navigation = send(h.view, "loadFileURL:allowingReadAccessToURL:", u, u)
	} else {
		navigation = send(h.view, "loadRequest:", send(class("NSURLRequest"), "requestWithURL:", u))
	}
	h.clearPending()
	if navigation != 0 {
		send(navigation, "retain")
	}
	h.pending, h.pendingNav = raw, navigation
	return nil
}

// reload follows WebKit's own recovery after a process termination, which
// reloads a pending API request and otherwise the current history item.
// WebKit drops the request once its provisional load starts and the
// termination clears webView.URL, so the host keeps the last Navigate until
// a commit and also recovers a first load that never committed.
func (h *webHost) reload() error {
	if h.terminated && h.pending != "" {
		return h.navigate(h.pending)
	}
	send(h.view, "reload")
	return nil
}

func (h *webHost) settleNavigation(navigation objc.ID) {
	if navigation != 0 && navigation == h.pendingNav {
		h.clearPending()
	}
}

func (h *webHost) clearPending() {
	if h.pendingNav != 0 {
		send(h.pendingNav, "release")
	}
	h.pending, h.pendingNav = "", 0
}

// isValidJSONFragment checks value before passing it to NSJSONSerialization,
// because purego cannot catch the NSInvalidArgumentException raised for
// non-JSON objects or non-finite numbers.
func isValidJSONFragment(value objc.ID) bool {
	if value == 0 {
		return true
	}
	if sendBool(value, "isKindOfClass:", class("NSNull")) ||
		sendBool(value, "isKindOfClass:", class("NSString")) {
		return true
	}
	if sendBool(value, "isKindOfClass:", class("NSNumber")) {
		v := msgF64(value, sel("doubleValue"))
		return !math.IsNaN(v) && !math.IsInf(v, 0)
	}
	if sendBool(value, "isKindOfClass:", class("NSArray")) ||
		sendBool(value, "isKindOfClass:", class("NSDictionary")) {
		return sendBool(class("NSJSONSerialization"), "isValidJSONObject:", value)
	}
	return false
}

func webEvalResult(value objc.ID) (string, error) {
	if value == 0 {
		return "null", nil
	}
	if !isValidJSONFragment(value) {
		return "", errors.New("darwin: WebView result is not JSON")
	}
	data := send(class("NSJSONSerialization"), "dataWithJSONObject:options:error:", value, uint64(1<<2), uintptr(0))
	if data == 0 {
		return "", errors.New("darwin: WebView result is not JSON")
	}
	// NSJSONSerialization already returns UTF-8. Check the encoded size before
	// copying so a successful result never contains a truncated JSON value.
	n := uint64(send(data, "length"))
	if n > maxStringLength {
		return "", fmt.Errorf("darwin: WebView Eval JSON result exceeds %d MiB limit", maxStringLength>>20)
	}
	return string(unsafe.Slice((*byte)(msgPtr(data, sel("bytes"))), n)), nil
}

func (h *webHost) eval(js string, req uint64) {
	block := h.newBlock(func(value, err objc.ID) {
		assertMain("WKWebView eval callback")
		if h.view == 0 {
			return
		}
		event := platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: req, Err: webError(err)}
		if event.Err == nil {
			event.Result, event.Err = webEvalResult(value)
		}
		h.postEvent(event)
	})
	send(h.view, "evaluateJavaScript:completionHandler:", nsString(js), block)
}

func (h *webHost) postMessage(data string) {
	message, _ := json.Marshal(data)
	h.eval("void window.ambi?.onMessage?.("+string(message)+")", 0)
}
