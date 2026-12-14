//go:build windows

package win32

import (
	"errors"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

const (
	// ICoreWebView2_21.
	webExecuteWithResult = 122
	// ICoreWebView2ExecuteScriptResult.
	webScriptSucceeded = 3
	webScriptJSON      = 4
	webScriptException = 6
	// ICoreWebView2ScriptException.
	webExceptionMessage = 6
)

var (
	iidWebCore21 = windows.GUID{Data1: 0xc4980dea, Data2: 0x587b, Data3: 0x43b9,
		Data4: [8]byte{0x81, 0x43, 0x3e, 0xf3, 0xbf, 0x55, 0x2d, 0x95}}
	iidWebExecuteWithResultCompleted = windows.GUID{Data1: 0x1bb5317b, Data2: 0x8238, Data3: 0x4c67,
		Data4: [8]byte{0xa7, 0xff, 0xba, 0xf6, 0x55, 0x8f, 0x28, 0x9d}}
)

type webEval struct{ id uint64 }

func (h *webHost) eval(command platform.WebViewCommand) error {
	job := &webEval{id: command.ReqID}
	if h.evals == nil {
		h.evals = make(map[*webEval]struct{})
	}
	h.evals[job] = struct{}{}
	core := h.core.query(&iidWebCore21)
	method, name, iid := webExecuteWithResult, "ExecuteScriptWithResult", iidWebExecuteWithResultCompleted
	modern := core != 0
	if modern {
		defer core.release()
	} else {
		core, method, name, iid = h.core, webExecuteScript, "ExecuteScript", iidWebExecuteScriptCompleted
	}
	gen, logicalGen := h.generation, h.logicalGen
	err := asyncWebScript(core, method, name, command.JS, iid, func(hr, result uintptr) uint32 {
		if _, ok := h.evals[job]; !ok || !h.live() || h.terminated || h.generation != gen || h.logicalGen != logicalGen {
			return 0
		}
		delete(h.evals, job)
		event := platform.WebViewEvent{Kind: platform.WebViewEventEval, ReqID: job.id}
		switch {
		case failed(uint32(hr)):
			event.Err = hresultError(name+" completion", uint32(hr))
		case modern:
			event.Result, event.Err = webEvalResult(comObject(result))
		case result != 0:
			// Legacy ExecuteScript lends the completion LPCWSTR to the caller.
			event.Result = windows.UTF16PtrToString((*uint16)(addrPointer(result)))
		default:
			event.Result = "null"
		}
		h.postEvalEvent(event)
		return 0
	})
	if err != nil {
		delete(h.evals, job)
	}
	return err
}

func webEvalResult(result comObject) (string, error) {
	if result == 0 {
		return "", errors.New("win32: WebView2 script supplied no result")
	}
	if success, ok := webUint(result, webScriptSucceeded); ok && success != 0 {
		if json, ok := webString(result, webScriptJSON); ok {
			return json, nil
		}
		return "", errors.New("win32: WebView2 could not obtain the script JSON result")
	}
	if exception, hr := result.interfaceAt(webScriptException); !failed(hr) && exception != 0 {
		defer exception.release()
		if msg, ok := webString(exception, webExceptionMessage); ok && msg != "" {
			return "", errors.New(msg)
		}
	}
	return "", errors.New("win32: WebView2 script failed")
}
