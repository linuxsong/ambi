//go:build windows

package win32

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

const (
	webGetBrowserVersion     = 5  // ICoreWebView2Environment
	webGetVisible            = 3  // ICoreWebView2Controller
	webGetBounds             = 5  // ICoreWebView2Controller
	webGetRasterizationScale = 28 // ICoreWebView2Controller3
	webGetDevToolsEnabled    = 11 // ICoreWebView2Settings
)

type webViewTestEvent struct {
	id string
	platform.WebViewEvent
}

type webViewRecorder struct {
	recorder
	events []webViewTestEvent
}

func (r *webViewRecorder) HostEvent(id string, event any) {
	r.events = append(r.events, webViewTestEvent{id, event.(platform.WebViewEvent)})
}

func (r *webViewRecorder) saw(kind platform.WebViewEventKind, matches func(platform.WebViewEvent) bool) bool {
	return slices.ContainsFunc(r.events, func(ev webViewTestEvent) bool {
		return ev.Kind == kind && (matches == nil || matches(ev.WebViewEvent))
	})
}

func (r *webViewRecorder) dump() string { return fmt.Sprintf("WebView2 events: %+v", r.events) }

func requireWebView2(t *testing.T) {
	t.Helper()
	requireGUI(t)
	if onWine() {
		t.Skip("Wine does not run the WebView2 Runtime; only COM and loader fallback are tested there")
	}
	loader, err := loadWebView2()
	if err != nil {
		t.Fatalf("WebView2 runtime detection: %v", err)
	}
	t.Logf("WebView2 Runtime %s, test process %s/%s", loader.version, runtime.GOOS, runtime.GOARCH)
	// A cancelled controller can have just started the browser process.
	// Its data-directory handles may outlive Run and CoUninitialize.
	dir, err := os.MkdirTemp("", "ambi-webview2-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for {
			err := os.RemoveAll(dir)
			if err == nil {
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("remove WebView2 test profile: %v", err)
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	t.Setenv("LOCALAPPDATA", dir)
}

func webViewTestWindow(h *harness, r *webViewRecorder) *window {
	h.t.Helper()
	var win platform.Window
	var err error
	h.do(func() { win, err = h.p.NewWindow(platform.WindowOptions{Width: 480, Height: 320}, r) })
	if err != nil {
		h.fatalf("NewWindow: %v", err)
	}
	return win.(*window)
}

func webViewTestSpec(id string) platform.HostSpec {
	bounds := platform.Rect{X: 10, Y: 20, W: 180, H: 120}
	return platform.HostSpec{ID: id, Kind: platform.HostWebView, Mode: platform.HostLive, Rect: bounds, Clip: bounds}
}

// Run this smoke test first on Windows 11 Arm64, with an x64 test binary.
func TestGUIWebViewRuntimeAMD64(t *testing.T) {
	requireWebView2(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/two" {
			fmt.Fprint(w, "<title>Second page</title>")
			return
		}
		fmt.Fprint(w, `<title>First page</title><script>
			window.ambi.onMessage = data => window.ambi.postMessage("echo:" + data);
			window.ambi.postMessage("ready:" + window.injected);
		</script>`)
	}))
	defer server.Close()

	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		spec := webViewTestSpec("web")
		spec.Config = platform.WebViewConfig{Script: `window.injected = "document-start";`}
		address := server.URL + "/one"
		h.do(func() {
			if !w.SupportsHost(platform.HostWebView) {
				t.Error("SupportsHost rejected the detected runtime")
				return
			}
			w.SyncHosts([]platform.HostSpec{spec})
			if err := w.HostCommand(spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address}); err != nil {
				t.Errorf("queue initial Navigate: %v", err)
			}
			if host := w.webHosts[spec.ID]; host == nil || host.session.isReady() || len(host.commands) != 1 {
				t.Error("initial Navigate did not queue before controller creation")
			}
		})
		h.waitFor("x64 WebView2 controller", func() bool {
			return w.webHosts[spec.ID].session.isReady() || rec.saw(platform.WebViewEventLoad, nil)
		}, rec.dump)
		h.do(func() {
			if !w.webHosts[spec.ID].session.isReady() {
				t.Errorf("x64 WebView2 controller creation failed: %s", rec.dump())
				return
			}
			version, ok := webString(h.p.webView.environment, webGetBrowserVersion)
			if !ok || version == "" {
				t.Error("could not read the active WebView2 environment version")
			} else {
				t.Logf("x64 WebView2 controller created with Runtime %s", version)
			}
		})
		if t.Failed() {
			return
		}
		h.waitFor("first local page to load", func() bool {
			return rec.saw(platform.WebViewEventLoad, func(ev platform.WebViewEvent) bool {
				return ev.Err == nil && ev.URL == address
			})
		}, rec.dump)
		h.waitFor("load start, navigation, title and document-start message", func() bool {
			atAddress := func(ev platform.WebViewEvent) bool { return ev.URL == address }
			return rec.saw(platform.WebViewEventLoadStart, atAddress) &&
				rec.saw(platform.WebViewEventNavigate, atAddress) &&
				rec.saw(platform.WebViewEventTitle, func(ev platform.WebViewEvent) bool { return ev.Title == "First page" }) &&
				rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
					return ev.Data == "ready:document-start" && ev.Origin == server.URL
				})
		}, rec.dump)

		send := func(command platform.WebViewCommand) {
			h.do(func() {
				if err := w.HostCommand(spec.ID, command); err != nil {
					t.Errorf("HostCommand %v: %v", command.Kind, err)
				}
			})
		}
		send(platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: `({title: document.title})`, ReqID: 7})
		send(platform.WebViewCommand{Kind: platform.WebViewCmdPostMessage, Data: "你好"})
		h.waitFor("Eval and PostMessage round trips", func() bool {
			return rec.saw(platform.WebViewEventEval, func(ev platform.WebViewEvent) bool {
				return ev.ReqID == 7 && ev.Err == nil && ev.Result == `{"title":"First page"}`
			}) && rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
				return ev.Data == "echo:你好" && ev.Origin == server.URL
			})
		}, rec.dump)

		load := func(command platform.WebViewCommand, want string) {
			h.do(func() { rec.events = nil })
			send(command)
			h.waitFor("load "+want, func() bool {
				return rec.saw(platform.WebViewEventLoad, func(ev platform.WebViewEvent) bool {
					return ev.Err == nil && ev.URL == want
				})
			}, rec.dump)
		}
		load(platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL + "/two"}, server.URL+"/two")
		load(platform.WebViewCommand{Kind: platform.WebViewCmdBack}, address)
		load(platform.WebViewCommand{Kind: platform.WebViewCmdReload}, address)

		h.do(func() {
			host := w.webHosts[spec.ID]
			checkWebViewGeometry(t, host, spec.Rect, w.scale(), true)
			spec.Rect.X, spec.Rect.W = 38, 240
			spec.Clip, spec.Mode = spec.Rect, platform.HostHidden
			w.SyncHosts([]platform.HostSpec{spec})
			checkWebViewGeometry(t, host, spec.Rect, w.scale(), false)
			if err := w.HostCommand(spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdClose}); err != nil {
				t.Errorf("Close: %v", err)
			}
			if host.controller != 0 || host.core != 0 || w.webHosts[spec.ID] != nil {
				t.Error("Close retained the native host")
			}
		})
	})
}

func checkWebViewGeometry(t *testing.T, host *webHost, bounds platform.Rect, scale float32, visible bool) {
	t.Helper()
	var got rect
	var shown int32
	_, expected := webViewPlacement(bounds, bounds, scale)
	if hr := host.controller.call(webGetBounds, uintptr(unsafe.Pointer(&got))); failed(hr) || got != expected {
		t.Errorf("get_Bounds = %+v, HRESULT %#x, want %+v", got, hr, expected)
	}
	if hr := host.controller.call(webGetVisible, uintptr(unsafe.Pointer(&shown))); failed(hr) || (shown != 0) != visible {
		t.Errorf("get_IsVisible = %d, HRESULT %#x, want %t", shown, hr, visible)
	}

	var settings comObject
	if hr := host.core.call(webGetSettings, uintptr(unsafe.Pointer(&settings))); failed(hr) {
		t.Errorf("get_Settings: HRESULT %#x", hr)
	} else {
		defer settings.release()
		var devtools int32
		if hr := settings.call(webGetDevToolsEnabled, uintptr(unsafe.Pointer(&devtools))); failed(hr) || devtools != 0 {
			t.Errorf("get_AreDevToolsEnabled = %d, HRESULT %#x, want FALSE", devtools, hr)
		}
	}

	var controller3 comObject
	if hr := host.controller.call(unknownQueryInterface, uintptr(unsafe.Pointer(&iidWebController3)),
		uintptr(unsafe.Pointer(&controller3))); failed(hr) {
		t.Errorf("ICoreWebView2Controller3: HRESULT %#x", hr)
	} else {
		defer controller3.release()
		var rasterScale float64
		if hr := controller3.call(webGetRasterizationScale, uintptr(unsafe.Pointer(&rasterScale))); failed(hr) ||
			math.Abs(rasterScale-float64(scale)) > 0.01 {
			t.Errorf("get_RasterizationScale = %g, HRESULT %#x, want %g", rasterScale, hr, scale)
		}
	}
}

func TestGUIWebViewDiscardsStaleCreation(t *testing.T) {
	requireWebView2(t)
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		spec := webViewTestSpec("removed")
		live := webViewTestSpec("live")
		h.do(func() {
			w.SyncHosts([]platform.HostSpec{spec, live})
			live.Config = platform.WebViewConfig{Script: "window.injected = true;"}
			w.SyncHosts([]platform.HostSpec{live})
		})
		h.waitFor("replacement controller", func() bool { return w.webHosts[live.ID].session.isReady() }, rec.dump)
		var beforeClose int
		h.do(func() {
			for _, ev := range rec.events {
				if ev.id == spec.ID || ev.Err != nil {
					t.Errorf("event from a stale host: %+v", ev)
				}
			}
			beforeClose = len(rec.events)
			// The environment is ready, so these hosts start native controller
			// creation before their specs are replaced or their HWND dies.
			w.SyncHosts([]platform.HostSpec{spec, live})
			old := w.webHosts[spec.ID]
			spec.Config = platform.WebViewConfig{Script: "window.replaced = true;"}
			w.SyncHosts([]platform.HostSpec{spec, live})
			if old == w.webHosts[spec.ID] {
				t.Error("config change reused a pending controller")
			}
			w.Close()
		})
		h.do(func() {
			if len(rec.events) != beforeClose || len(w.webHosts) != 0 {
				t.Errorf("removed/closed host left state or events: %s", rec.dump())
			}
		})
	})
}

func TestGUIWebViewQuitDuringCreation(t *testing.T) {
	requireWebView2(t)
	rec := &webViewRecorder{}
	var w *window
	var host *webHost
	var handlersBefore int
	p := runHarness(t, func(h *harness) {
		w = webViewTestWindow(h, rec)
		h.do(func() {
			handlersBefore = comHandlerPool.activeCount()
			spec := webViewTestSpec("pending")
			w.SyncHosts([]platform.HostSpec{spec})
			host = w.webHosts[spec.ID]
			state := &h.p.webView
			switch {
			case host == nil:
				t.Error("Quit fixture did not create the host")
			case host.createErr != nil:
				t.Errorf("Quit fixture could not start WebView2: %v", host.createErr)
			case host.session.isReady():
				t.Error("Quit fixture finished creation before Quit")
			case state.creating != 0:
				t.Log("quitting with environment creation pending")
			case state.environment != 0 && host.controller == 0:
				t.Log("quitting with controller creation pending")
			case state.environment != 0:
				t.Log("quitting with document script registration pending")
			default:
				t.Error("Quit fixture did not start environment or controller creation")
			}
			h.p.Quit()
		})
	})
	if w == nil || !w.closed || len(w.webHosts) != 0 || len(rec.events) != 0 ||
		p.webView.environment != 0 || p.webView.creating != 0 || (host != nil && host.controller != 0) {
		t.Errorf("Quit retained WebView2 state or reported an event: %s", rec.dump())
	}
	if remaining := comHandlerPool.activeCount(); remaining > handlersBefore {
		t.Errorf("Quit left %d additional COM handler references", remaining-handlersBefore)
	}
}

func TestGUIWebViewRejectsMTA(t *testing.T) {
	requireWebView2(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	// COINIT_MULTITHREADED is zero. The platform must leave this apartment
	// owned by the caller and turn the WebView creation into a load error.
	if hr := uint32(call(procCoInitializeEx, 0, 0)); failed(hr) {
		t.Fatal(hresultError("CoInitializeEx(MTA)", hr))
	}
	defer call(procCoUninitialize)
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		spec := webViewTestSpec("mta")
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		h.waitFor("MTA load error", func() bool {
			return rec.saw(platform.WebViewEventLoad, func(ev platform.WebViewEvent) bool {
				return errors.Is(ev.Err, syscall.Errno(rpcEChangedMode))
			})
		}, rec.dump)
		h.do(func() {
			spec.Rect.X++
			w.SyncHosts([]platform.HostSpec{spec})
		})
		h.do(func() {
			if len(rec.events) != 1 || h.p.comUninitialize {
				t.Errorf("MTA reported duplicate events or was taken over: %s", rec.dump())
			}
		})
	})
}
