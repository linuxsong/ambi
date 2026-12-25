//go:build windows

package win32

import (
	"errors"
	"fmt"
	"log/slog"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	// ICoreWebView2.
	webAddScriptDialog  = 21
	webAddProcessFailed = 25
	// ICoreWebView2ScriptDialogOpeningEventArgs.
	webDialogURI         = 3
	webDialogKind        = 4
	webDialogMessage     = 5
	webDialogAccept      = 6
	webDialogDefaultText = 7
	webDialogResult      = 9
	webDialogDeferral    = 10
	// ICoreWebView2Deferral and ICoreWebView2ProcessFailedEventArgs.
	webCompleteDeferral  = 3
	webProcessFailedKind = 3
	// ICoreWebView2NewWindowRequestedEventArgs.
	webNewWindowURI           = 3
	webNewWindowUserInitiated = 8
)

var (
	iidWebScriptDialog = windows.GUID{Data1: 0xef381bf9, Data2: 0xafa8, Data3: 0x4e37,
		Data4: [8]byte{0x91, 0xc4, 0x8a, 0xc4, 0x85, 0x24, 0xbd, 0xfb}}
	iidWebProcessFailed = windows.GUID{Data1: 0x79e0aea4, Data2: 0x990b, Data3: 0x42d9,
		Data4: [8]byte{0xaa, 0x1d, 0x0f, 0xcc, 0x2e, 0x5b, 0xc7, 0xf1}}
	errWebTerminated = errors.New("win32: WebView2 content process terminated")
)

type webDialog struct {
	args     comObject
	deferral comObject
	kind     platform.WebViewDialogKind
}

func (h *webHost) scriptDialog(group *webEventGroup, args comObject) {
	nativeKind, ok := webUint(args, webDialogKind)
	if !ok {
		return
	}
	if nativeKind == 3 { // BEFOREUNLOAD
		args.call(webDialogAccept)
		return
	}
	if nativeKind > 2 || !h.isGroupDelivering(group, webEventFallbackOnInactive) {
		return
	}
	deferral, hr := args.interfaceAt(webDialogDeferral)
	if failed(hr) || deferral == 0 {
		return
	}
	if !h.isGroupDelivering(group, webEventFallbackOnInactive) {
		deferral.call(webCompleteDeferral)
		deferral.release()
		return
	}
	kind := platform.WebViewDialogAlert + platform.WebViewDialogKind(nativeKind)
	args.call(unknownAddRef)
	if h.dialogs == nil {
		h.dialogs = make(map[uint64]webDialog)
	}
	h.nextDialog++
	id := h.nextDialog
	h.dialogs[id] = webDialog{args, deferral, kind}
	uri, _ := webString(args, webDialogURI)
	message, _ := webString(args, webDialogMessage)
	initial, _ := webString(args, webDialogDefaultText)
	if _, still := h.dialogs[id]; !still || !h.isGroupDelivering(group, webEventFallbackOnInactive) {
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventDialog, ReqID: id, Dialog: kind,
		Data: message, Default: initial, Origin: webViewOrigin(uri), MainFrame: uri != "" && uri == h.navigation.source})
}

func (h *webHost) reply(command platform.WebViewCommand) {
	dialog, ok := h.dialogs[command.ReqID]
	if !ok {
		return
	}
	delete(h.dialogs, command.ReqID)
	dialog.complete(command.OK, command.Text)
	if len(h.dialogs) == 0 && h.session.isReady() && h.snapshot != nil && h.snapshot.ready && h.snapshot.image.Pixels == nil {
		h.snapshot = nil
		h.w.layoutWebHosts(h.w.webSpecs)
	}
}

func (d webDialog) complete(accept bool, text string) {
	if accept || d.kind == platform.WebViewDialogAlert {
		if d.kind == platform.WebViewDialogPrompt {
			if p, err := windows.UTF16PtrFromString(text); err == nil {
				d.args.call(webDialogResult, uintptr(unsafe.Pointer(p)))
			}
		}
		d.args.call(webDialogAccept)
	}
	d.deferral.call(webCompleteDeferral)
	d.deferral.release()
	d.args.release()
}

func (h *webHost) newWebWindow(group *webEventGroup, args comObject) {
	args.call(webHandleNewWindow, 1)
	if !h.isGroupDelivering(group, webEventFallbackOnInactive) {
		return
	}
	initiated, ok := webUint(args, webNewWindowUserInitiated)
	if !ok || initiated == 0 || !h.isGroupDelivering(group, webEventFallbackOnInactive) {
		return
	}
	uri, ok := webString(args, webNewWindowURI)
	if !ok || !h.isGroupDelivering(group, webEventFallbackOnInactive) {
		return
	}
	h.emitNewWindow(uri)
}

func (h *webHost) emitNewWindow(uri string) {
	if uri == "" || uri == "about:blank" {
		slog.Debug("win32: WebView ignored a new window without an address", "url", uri)
		return
	}
	h.postEvent(platform.WebViewEvent{Kind: platform.WebViewEventNewWindow, URL: uri})
}

func (h *webHost) processFailed(group *webEventGroup, env, args comObject) {
	kind, ok := webUint(args, webProcessFailedKind)
	if !ok || !h.isGroupDelivering(group, webEventLifecycle) {
		return
	}
	switch kind {
	case 0: // BROWSER_PROCESS_EXITED
		if !h.session.isBrowserLost() {
			h.w.p.webBrowserExited(env)
		}
	case 1, 2: // RENDER_PROCESS_EXITED, RENDER_PROCESS_UNRESPONSIVE
		h.markTerminated(false)
	}
}

func (p *plat) webBrowserExited(env comObject) {
	if env == 0 || p.webView.environment != env {
		return
	}
	p.webView.environment = 0
	p.invalidateWebDataClears(env)
	for _, w := range p.order {
		for _, h := range w.webHosts {
			if h.environment == env {
				h.markTerminated(true)
			}
		}
	}
	env.release()
}

type detachedWebRequests struct {
	dialogs  []webDialog
	evals    []*webEval
	captures []*webCapture
}

func (h *webHost) detachWebRequests() detachedWebRequests {
	var out detachedWebRequests
	if len(h.dialogs) > 0 {
		out.dialogs = make([]webDialog, 0, len(h.dialogs))
		for _, dialog := range h.dialogs {
			out.dialogs = append(out.dialogs, dialog)
		}
		h.dialogs = nil
	}
	if len(h.evals) > 0 {
		out.evals = make([]*webEval, 0, len(h.evals))
		for eval := range h.evals {
			out.evals = append(out.evals, eval)
		}
		h.evals = nil
	}
	if len(h.captures) > 0 {
		out.captures = make([]*webCapture, 0, len(h.captures))
		for job := range h.captures {
			if job.stream != 0 {
				job.stream.release()
				job.stream = 0
			}
			out.captures = append(out.captures, job)
		}
		h.captures = nil
	}
	return out
}

func (r *detachedWebRequests) merge(other detachedWebRequests) {
	r.dialogs = append(r.dialogs, other.dialogs...)
	r.evals = append(r.evals, other.evals...)
	r.captures = append(r.captures, other.captures...)
}

func (h *webHost) markTerminated(browserLost bool) {
	termID, notifyPost, cleanupPost, changed := h.session.enterTerminated(browserLost)
	if !changed {
		return
	}
	h.navigation.awaiting = nil
	for i := len(h.commands) - 1; i >= 0; i-- {
		if cmd := h.commands[i]; cmd.Kind == platform.WebViewCmdNavigate {
			h.navigation.pending = cmd.URL
			break
		}
	}
	h.recoverEvents = nil
	h.w.clearWebMenuRequest(h)
	if notifyPost {
		h.postTerminationWork(termID)
	} else if cleanupPost {
		h.postBrowserLostCleanup(h.session.epoch)
	}
}

func (h *webHost) postTerminationWork(termID uint64) {
	h.w.p.Post(func() {
		if !h.live() {
			return
		}
		switch h.session.inspectPendingTerm(termID) {
		case termDefer:
			h.session.deferPendingTerm(termID)
			return
		case termStale:
			return
		case termReady:
		}
		req := h.detachWebRequests()
		cmds := h.detachQueuedCommands()
		if h.session.isBrowserLost() {
			// Dispose native COM/container handles and advance epoch BEFORE
			// running application callbacks that may inspect or Reload() the host.
			disposed, _ := h.disposeNativeResources()
			req.merge(disposed)
		} else {
			h.w.layoutWebHosts(h.w.webSpecs)
		}
		h.settleDetachedRequests(req, cmds, errWebTerminated, true, true)
		if h.live() && h.session.inspectPendingTerm(termID) == termReady &&
			h.session.isBrowserLost() && h.hasNativeResources() {
			disposed, _ := h.disposeNativeResources()
			h.settleDetachedRequests(disposed, nil, errWebTerminated, true, true)
		}
		if !h.live() || !h.session.completePendingTerm(termID) {
			return
		}
		p := h.w.p
		p.enterUI()
		h.w.h.HostEvent(h.spec.ID, platform.WebViewEvent{Kind: platform.WebViewEventTerminated})
		p.leaveUI()
	})
}

func (h *webHost) postBrowserLostCleanup(lostEpoch uint64) {
	h.w.p.Post(func() {
		if !h.live() || !h.session.isBrowserLost() || !h.session.matches(lostEpoch) {
			return
		}
		req := h.detachWebRequests()
		cmds := h.detachQueuedCommands()
		disposed, _ := h.disposeNativeResources()
		req.merge(disposed)
		h.settleDetachedRequests(req, cmds, errWebTerminated, true, true)
	})
}

func (h *webHost) settleDetachedCommands(cmds []platform.WebViewCommand, err error) {
	if len(cmds) == 0 {
		return
	}
	for _, cmd := range cmds {
		if cmd.Kind == platform.WebViewCmdEval && h.live() {
			h.postEvalEvent(platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: cmd.ReqID, Err: err})
		}
	}
}

func (h *webHost) settleDetachedRequests(req detachedWebRequests, cmds []platform.WebViewCommand, err error, reportEvals, syncEvals bool) {
	for _, dialog := range req.dialogs {
		dialog.complete(false, "")
	}
	var p *plat
	if h.w != nil {
		p = h.w.p
	}
	if reportEvals {
		for _, eval := range req.evals {
			if !h.live() {
				break
			}
			ev := platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: eval.id, Err: err}
			if syncEvals {
				p.enterUI()
				h.w.h.HostEvent(h.spec.ID, ev)
				p.leaveUI()
			} else {
				h.postEvalEvent(ev)
			}
		}
		for _, cmd := range cmds {
			if cmd.Kind != platform.WebViewCmdEval || !h.live() {
				continue
			}
			ev := platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: cmd.ReqID, Err: err}
			if syncEvals {
				p.enterUI()
				h.w.h.HostEvent(h.spec.ID, ev)
				p.leaveUI()
			} else {
				h.postEvalEvent(ev)
			}
		}
	}
	for _, job := range req.captures {
		if job == nil || job.done == nil {
			continue
		}
		p.enterUI()
		job.done(platform.HostImage{})
		p.leaveUI()
	}
}

func (h *webHost) restart(command platform.WebViewCommand) error {
	if command.Kind == platform.WebViewCmdReload {
		url := h.navigation.resumeURL()
		if url == "" {
			return fmt.Errorf("win32: WebView2 has no page to reload")
		}
		command.Kind, command.URL = platform.WebViewCmdNavigate, url
	}
	if !h.session.beginRestart() {
		return errWebTerminated
	}
	cmds := h.detachQueuedCommands()
	h.commands = []platform.WebViewCommand{command}
	req, startEpoch := h.disposeNativeResources()
	h.settleDetachedRequests(req, cmds, errWebTerminated, true, false)
	if !h.live() {
		return errWebHostClosed
	}
	if !h.session.matchesStarting(startEpoch) {
		return nil
	}
	h.w.p.startWebHost(h)
	return nil
}
