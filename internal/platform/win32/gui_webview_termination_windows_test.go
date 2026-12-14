//go:build windows

package win32

import (
	"fmt"
	"slices"
	"testing"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

// ICoreWebView2Environment8, ICoreWebView2ProcessInfoCollection,
// ICoreWebView2ProcessInfo and ICoreWebView2.
const (
	testWebGetProcesses = 18
	testWebProcessCount = 3
	testWebProcessAt    = 4
	testWebProcessID    = 3
	testWebProcessKind  = 4
	testWebBrowserPID   = 37
)

var testIIDWebEnvironment8 = windows.GUID{Data1: 0xd6eb91dd, Data2: 0xc3d2, Data3: 0x45e5,
	Data4: [8]byte{0xbd, 0x29, 0x6d, 0xc2, 0xbc, 0x4d, 0xe9, 0xcf}}

func testWebTerminate(pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	return windows.TerminateProcess(process, 101)
}

func testWebRendererPIDs(environment comObject) ([]uint32, error) {
	env := environment.query(&testIIDWebEnvironment8)
	if env == 0 {
		return nil, platform.ErrUnsupported
	}
	defer env.release()
	list, hr := env.interfaceAt(testWebGetProcesses)
	if err := webCreationError("GetProcessInfos", hr, uintptr(list)); err != nil {
		return nil, err
	}
	defer list.release()
	count, _ := webUint(list, testWebProcessCount)
	var ids []uint32
	for i := range count {
		var info comObject
		if hr := list.call(testWebProcessAt, uintptr(i), uintptr(unsafe.Pointer(&info))); failed(hr) {
			return nil, hresultError("GetValueAtIndex", hr)
		}
		kind, ok := webUint(info, testWebProcessKind)
		if ok && kind == 1 {
			if pid, ok := webUint(info, testWebProcessID); ok && pid != 0 {
				ids = append(ids, pid)
			}
		}
		info.release()
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("test WebView2 has no renderer in %d processes", count)
	}
	return ids, nil
}

func TestGUIWebViewProcessTermination(t *testing.T) {
	requireWebView2(t)
	server := webPage("<title>Process recovery</title>")
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		spec := webViewTestSpec("web")
		address := server.URL + "/"
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		webLoad(h, w, rec, spec.ID, address)
		webCommand(h, w, spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdEval, ReqID: 50, JS: `confirm("pending")`})
		h.waitFor("pending dialog before renderer exit", func() bool {
			return rec.saw(platform.WebViewEventDialog, nil)
		}, rec.dump)
		var pids []uint32
		var err error
		h.do(func() { pids, err = testWebRendererPIDs(h.p.webView.environment) })
		if err != nil {
			h.fatalf("find test renderer: %v", err)
		}
		// A dedicated data folder ensures none of these processes belong to
		// other apps or tests.
		t.Logf("terminating test WebView2 renderers %v", pids)
		for _, pid := range pids {
			if err := testWebTerminate(pid); err != nil {
				h.fatalf("terminate renderer %d: %v", pid, err)
			}
		}
		h.waitFor("renderer Terminated", func() bool {
			return rec.saw(platform.WebViewEventTerminated, nil)
		}, rec.dump)
		h.do(func() {
			get := func(kind platform.WebViewEventKind) int {
				return slices.IndexFunc(rec.events, func(e webViewTestEvent) bool { return e.Kind == kind })
			}
			terminatedIndex, evalIndex := get(platform.WebViewEventTerminated), get(platform.WebViewEventEval)
			if evalIndex < 0 || evalIndex >= terminatedIndex || rec.events[evalIndex].Err == nil ||
				len(w.webHosts[spec.ID].dialogs) != 0 {
				t.Errorf("pending requests did not end before Terminated: %s", rec.dump())
			}
		})
		webLoadCommand(h, w, rec, spec.ID, address, platform.WebViewCommand{Kind: platform.WebViewCmdReload})

		// The browser process path additionally invalidates the environment
		// and replaces the controller before the next navigation.
		var browser uint32
		h.do(func() {
			rec.events = nil
			browser, _ = webUint(w.webHosts[spec.ID].core, testWebBrowserPID)
		})
		if browser == 0 {
			h.fatalf("no test WebView2 browser PID")
		}
		if err := testWebTerminate(browser); err != nil {
			h.fatalf("terminate test browser: %v", err)
		}
		h.waitFor("browser Terminated", func() bool {
			return rec.saw(platform.WebViewEventTerminated, nil) && h.p.webView.environment == 0
		}, rec.dump)
		webLoadCommand(h, w, rec, spec.ID, address, platform.WebViewCommand{Kind: platform.WebViewCmdReload})
		h.do(func() {
			next, _ := webUint(w.webHosts[spec.ID].core, testWebBrowserPID)
			if next == 0 || next == browser {
				t.Errorf("browser recovery kept PID %d", browser)
			}
		})
	})
}

func TestGUIWebViewDestroyWithOpenRequests(t *testing.T) {
	requireWebView2(t)
	server := webPage("<title>Pending requests</title>")
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		spec := webViewTestSpec("web")
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		webLoad(h, w, rec, spec.ID, server.URL+"/")
		webCommand(h, w, spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdEval, ReqID: 80, JS: `prompt("pending")`})
		h.waitFor("open request before removing host", func() bool { return rec.saw(platform.WebViewEventDialog, nil) }, rec.dump)
		h.do(func() {
			old := w.webHosts[spec.ID]
			w.SyncHosts(nil)
			if len(old.evals) != 0 || len(old.dialogs) != 0 || old.controller != 0 || old.container != 0 {
				t.Errorf("destroy retained an open request or native object")
			}
			w.SyncHosts([]platform.HostSpec{spec})
		})
		webLoad(h, w, rec, spec.ID, server.URL+"/")
		h.do(func() {
			if rec.saw(platform.WebViewEventEval, func(ev platform.WebViewEvent) bool { return ev.ReqID == 80 }) ||
				rec.saw(platform.WebViewEventDialog, nil) {
				t.Errorf("old request reported an event after replacement: %s", rec.dump())
			}
		})
	})
}
