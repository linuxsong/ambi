//go:build windows

package win32

import (
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

func webPage(html string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, html)
	}))
}

func webCommand(h *harness, w *window, id string, cmd platform.WebViewCommand) {
	h.t.Helper()
	var err error
	h.do(func() { err = w.HostCommand(id, cmd) })
	if err != nil {
		h.fatalf("WebView command %v: %v", cmd.Kind, err)
	}
}

func webLoad(h *harness, w *window, rec *webViewRecorder, id, address string) {
	h.t.Helper()
	webLoadCommand(h, w, rec, id, address, platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: address})
}

func webLoadCommand(h *harness, w *window, rec *webViewRecorder, id, address string, cmd platform.WebViewCommand) {
	h.t.Helper()
	h.do(func() { rec.events = nil })
	webCommand(h, w, id, cmd)
	h.waitFor("load "+address, func() bool {
		return slices.ContainsFunc(rec.events, func(ev webViewTestEvent) bool {
			return ev.id == id && ev.Kind == platform.WebViewEventLoad && ev.Err == nil && ev.URL == address
		})
	}, rec.dump)
}

func webEvalEvent(h *harness, w *window, rec *webViewRecorder, id, js string, req uint64) platform.WebViewEvent {
	h.t.Helper()
	webCommand(h, w, id, platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: js, ReqID: req})
	var event platform.WebViewEvent
	h.waitFor(fmt.Sprintf("Eval %d", req), func() bool {
		for _, ev := range rec.events {
			if ev.id == id && ev.Kind == platform.WebViewEventEval && ev.ReqID == req {
				event = ev.WebViewEvent
				return true
			}
		}
		return false
	}, rec.dump)
	return event
}

func TestGUIWebViewDialogs(t *testing.T) {
	requireWebView2(t)
	server := webPage("<title>Dialogs</title>")
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		spec := webViewTestSpec("web")
		h.do(func() { w.SyncHosts([]platform.HostSpec{spec}) })
		webLoad(h, w, rec, spec.ID, server.URL+"/")
		for _, test := range []struct {
			js, message, initial, text, result string
			kind                               platform.WebViewDialogKind
			accept                             bool
		}{
			{`(alert("alert"), 21)`, "alert", "", "", "21", platform.WebViewDialogAlert, false},
			{`confirm("confirm")`, "confirm", "", "", "true", platform.WebViewDialogConfirm, true},
			{`confirm("decline")`, "decline", "", "", "false", platform.WebViewDialogConfirm, false},
			{`prompt("prompt", "initial")`, "prompt", "initial", "answer", `"answer"`, platform.WebViewDialogPrompt, true},
		} {
			h.do(func() { rec.events = nil })
			webCommand(h, w, spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdEval, ReqID: 1, JS: test.js})
			var req uint64
			h.waitFor("dialog "+test.message, func() bool {
				return rec.saw(platform.WebViewEventDialog, func(ev platform.WebViewEvent) bool {
					if ev.Dialog != test.kind || ev.Data != test.message {
						return false
					}
					if ev.Default != test.initial || ev.Origin != server.URL || !ev.MainFrame {
						t.Errorf("wrong dialog payload: %+v", ev)
					}
					req = ev.ReqID
					return true
				})
			}, rec.dump)
			h.do(func() {
				called := false
				w.CaptureHost(spec.ID, func(img platform.HostImage) {
					called = true
					if img.Pixels != nil {
						t.Error("capture succeeded while a script dialog was pending")
					}
				})
				if !called {
					t.Error("capture did not fail immediately with a pending dialog")
				}
			})
			webCommand(h, w, spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdReply, ReqID: req, OK: test.accept, Text: test.text})
			h.waitFor("dialog result "+test.result, func() bool {
				return rec.saw(platform.WebViewEventEval, func(ev platform.WebViewEvent) bool {
					return ev.ReqID == 1 && ev.Err == nil && ev.Result == test.result
				})
			}, rec.dump)
		}
		ev := webEvalEvent(h, w, rec, spec.ID, `throw new Error("ambi-exception")`, 2)
		if ev.Err == nil || !strings.Contains(ev.Err.Error(), "ambi-exception") {
			t.Errorf("Eval did not report the script exception: %+v", ev)
		}
	})
}

func TestGUIWebViewNavigationPolicy(t *testing.T) {
	requireWebView2(t)
	var forbidden atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/forbidden", http.StatusFound)
		case "/allowed-redirect":
			http.Redirect(w, r, "/allowed", http.StatusFound)
		case "/forbidden":
			forbidden.Add(1)
			fmt.Fprint(w, `<title>Forbidden</title><script>
				if (parent === window) window.ambi.postMessage("forbidden");
				else parent.postMessage("forbidden", "*");
			</script>`)
		case "/allowed":
			fmt.Fprint(w, "<title>Allowed redirect</title>")
		case "/":
			fmt.Fprint(w, `<title>Original</title><script>
				addEventListener("message", e => window.ambi.postMessage(e.data));
			</script><iframe src="/redirect"></iframe><a id="denied" href="/forbidden">Denied</a>`)
		}
	}))
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		deniedURL := server.URL + "/forbidden"
		handler := &webPolicyRecorder{webViewRecorder: rec, allow: func(addr string) bool {
			return platform.DefaultWebNavigation(addr) && addr != deniedURL
		}}
		var w *window
		h.do(func() {
			win, err := h.p.NewWindow(platform.WindowOptions{Width: 460, Height: 320}, handler)
			if err != nil {
				t.Error(err)
				return
			}
			w = win.(*window)
		})
		if w == nil {
			return
		}
		spec := webViewTestSpec("web")
		deniedCommand := platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: deniedURL}
		checkDeniedCommand := func() {
			if err := w.HostCommand(spec.ID, deniedCommand); err == nil || err.Error() != "win32: WebView navigation denied" {
				t.Errorf("Navigate to a denied URL: %v", err)
			}
		}
		h.do(func() {
			w.SyncHosts([]platform.HostSpec{spec})
			checkDeniedCommand() // The controller and document scripts are still being initialized.
		})
		webLoad(h, w, rec, spec.ID, server.URL+"/")

		checkLoads := func(what string, urls []string, failed bool) {
			h.do(func() {
				var loads []webViewTestEvent
				for _, ev := range rec.events {
					if ev.id == spec.ID && (ev.Kind == platform.WebViewEventLoadStart || ev.Kind == platform.WebViewEventLoad) {
						loads = append(loads, ev)
					}
				}
				want := []platform.WebViewEventKind{platform.WebViewEventLoadStart, platform.WebViewEventLoad}
				if len(loads) != len(urls) {
					t.Errorf("%s: got %d load events, want %d; %s", what, len(loads), len(urls), rec.dump())
					return
				}
				for i, ev := range loads {
					if ev.Kind != want[i] || ev.URL != urls[i] || (ev.Err != nil) != (failed && i == 1) {
						t.Errorf("%s: unexpected event %d: %+v; %s", what, i, ev, rec.dump())
					}
				}
				t.Logf("%s: %d load events", what, len(loads))
			})
		}
		checkOriginal := func(what string, req uint64) {
			if ev := webEvalEvent(h, w, rec, spec.ID, "document.title", req); ev.Err != nil || ev.Result != `"Original"` {
				t.Errorf("%s replaced the original document: %+v", what, ev)
			}
			h.do(func() {
				if rec.saw(platform.WebViewEventNavigate, func(ev platform.WebViewEvent) bool {
					return ev.URL == deniedURL
				}) || rec.saw(platform.WebViewEventMessage, func(ev platform.WebViewEvent) bool {
					return ev.Data == "forbidden"
				}) {
					t.Errorf("%s committed the denied page or ran its script; %s", what, rec.dump())
				}
			})
		}

		h.waitFor("denied frame policy", func() bool {
			// The explicit command and the frame redirect both reach the policy.
			denials := 0
			for _, addr := range handler.seen {
				if addr == deniedURL {
					denials++
				}
			}
			return denials == 2
		}, rec.dump)
		checkOriginal("denied frame", 10)
		checkLoads("initial load (including denied frame and pre-ready command)", []string{server.URL + "/", server.URL + "/"}, false)
		h.do(func() {
			rec.events = nil
			handler.seen = nil
		})
		webEvalEvent(h, w, rec, spec.ID, "document.querySelector('#denied').click()", 1)
		h.waitFor("denied link policy", func() bool { return slices.Contains(handler.seen, deniedURL) }, rec.dump)
		// Cancellation completes asynchronously in WebView2.
		time.Sleep(300 * time.Millisecond)
		checkOriginal("denied link", 2)
		checkLoads("denied link", nil, false)

		h.do(func() {
			rec.events = nil
			checkDeniedCommand()
		})
		time.Sleep(300 * time.Millisecond)
		checkOriginal("denied command", 3)
		checkLoads("denied command", nil, false)

		h.do(func() { rec.events = nil })
		webCommand(h, w, spec.ID, platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL + "/redirect"})
		h.waitFor("denied redirected navigation", func() bool {
			return rec.saw(platform.WebViewEventLoad, func(ev platform.WebViewEvent) bool {
				return ev.URL == deniedURL && ev.Err != nil
			})
		}, rec.dump)
		checkOriginal("denied redirect", 4)
		checkLoads("denied redirect", []string{server.URL + "/redirect", deniedURL}, true)
		t.Logf("denied navigation before commit; WebView2 sent %d speculative GETs", forbidden.Load())

		webLoadCommand(h, w, rec, spec.ID, server.URL+"/allowed",
			platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: server.URL + "/allowed-redirect"})
		checkLoads("allowed redirect", []string{server.URL + "/allowed-redirect", server.URL + "/allowed"}, false)
	})
}

type webPolicyRecorder struct {
	*webViewRecorder
	allow func(string) bool
	seen  []string
}

func (r *webPolicyRecorder) HostAllowNavigation(id, address string) bool {
	r.seen = append(r.seen, address)
	return r.allow(address)
}

var (
	testWebGetDC     = user32.NewProc("GetDC")
	testWebReleaseDC = user32.NewProc("ReleaseDC")
	testWebGetPixel  = gdi32.NewProc("GetPixel")
	testWebBitBlt    = gdi32.NewProc("BitBlt")
)

func webScreenPixel(p point) uint32 {
	dc := call(testWebGetDC, 0)
	if dc == 0 {
		return 0xffffffff
	}
	defer call(testWebReleaseDC, 0, dc)
	return uint32(call(testWebGetPixel, dc, uintptr(p.x), uintptr(p.y)))
}

func TestGUIWebViewGeometryAndSnapshot(t *testing.T) {
	requireWebView2(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		background := "#ff0000"
		if r.URL.Path == "/green" {
			background = "#00ff00"
		}
		fmt.Fprintf(w, "<title>Color</title><body style='background:%s'></body>", background)
	}))
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		h.place(w, 80, 80)
		h.activate(w)
		surface := openWebGPUSurface(h, w, rec)
		draw := func() {
			var frame scene.Scene
			frame.Reset(int(w.width), int(w.height), scene.Color{B: 1, A: 1})
			for range 5 {
				err := surface.Render(&frame, nil)
				if err == nil {
					return
				}
				if !errors.Is(err, gpu.ErrSkipped) {
					t.Errorf("present GPU clear: %v", err)
					return
				}
			}
			t.Error("GPU background never presented")
		}
		h.do(draw)
		red, green := webViewTestSpec("red"), webViewTestSpec("green")
		red.Clip = platform.Rect{X: 60, Y: 20, W: 130, H: 120}
		green.Rect.X, green.Rect.Y, green.Order = 100, 35, 1
		green.Rect.W, green.Rect.H = 70, 60
		green.Clip = green.Rect
		h.do(func() { w.SyncHosts([]platform.HostSpec{red, green}) })
		webLoad(h, w, rec, red.ID, server.URL+"/red")
		webLoad(h, w, rec, green.ID, server.URL+"/green")
		ptRed, ptOverlap, ptClipped := h.screen(w, 75, 40), h.screen(w, 125, 50), h.screen(w, 35, 50)
		assertPixels := func(redPixel, overlapPixel uint32) {
			h.t.Helper()
			h.waitFor("WebView2 composited pixels", func() bool {
				return webScreenPixel(ptRed) == redPixel && webScreenPixel(ptOverlap) == overlapPixel &&
					webScreenPixel(ptClipped) == 0xff0000
			}, func() string {
				saveWebTestImage(t, "webview-geometry-failure.png", webScreenImage(windowRect(w.hwnd)))
				return fmt.Sprintf("screen pixels red=%#x overlap=%#x clipped=%#x",
					webScreenPixel(ptRed), webScreenPixel(ptOverlap), webScreenPixel(ptClipped))
			})
		}
		assertPixels(0x0000ff, 0x00ff00)
		h.do(func() {
			red.Order = 2
			w.BeginHostFrame([]platform.HostSpec{red, green})(true)
		})
		assertPixels(0x0000ff, 0x0000ff)

		h.do(func() {
			red.Cutout = platform.Rect{X: 100, Y: 40, W: 60, H: 40}
			red.CutoutRadius = 6
			w.SyncHosts([]platform.HostSpec{red, green})
		})
		assertPixels(0x0000ff, 0x00ff00)

		h.do(func() {
			red.Cutout, red.Mode, red.Occlude = platform.Rect{}, platform.HostSnapshot, red.Cutout
			w.SyncHosts([]platform.HostSpec{red, green})
		})
		h.waitFor("CapturePreview snapshot", func() bool {
			snap := w.webHosts[red.ID].snapshot
			return snap != nil && snap.ready
		}, rec.dump)
		h.do(func() {
			img := w.HostSnapshot(red.ID)
			checkWebPreview(t, img, platform.Rect{X: 90, Y: 20, W: 60, H: 40})
			w.BeginHostFrame([]platform.HostSpec{red, green})(false)
		})
		assertPixels(0x0000ff, 0x0000ff)
		h.do(func() {
			end := w.BeginHostFrame([]platform.HostSpec{red, green})
			draw()
			end(true)
		})
		assertPixels(0x0000ff, 0x00ff00)
		var capture platform.HostImage
		var complete bool
		h.do(func() { w.CaptureHost(red.ID, func(img platform.HostImage) { capture, complete = img, true }) })
		h.waitFor("Agent host capture", func() bool { return complete })
		checkWebPreview(t, capture, platform.Rect{X: 50, W: 130, H: 120})

		h.do(func() {
			h := w.webHosts[red.ID]
			_, want := webViewPlacement(red.Rect, red.Clip, w.scale())
			var got rect
			if hr := h.controller.call(webGetBounds, uintptr(unsafe.Pointer(&got))); failed(hr) || got != want {
				t.Errorf("clipped Bounds = %v, want %v (HRESULT %#x)", got, want, hr)
			}
			outer := windowRect(w.hwnd)
			dpi := w.dpi + 48
			sendMessage(w.hwnd, wmDPIChanged, uintptr(dpi)|uintptr(dpi)<<16, uintptr(unsafe.Pointer(&outer)))
			_, want = webViewPlacement(red.Rect, red.Clip, scaleForDPI(dpi))
			if hr := h.controller.call(webGetBounds, uintptr(unsafe.Pointer(&got))); failed(hr) || got != want {
				t.Errorf("Bounds after WM_DPICHANGED = %v, want %v (HRESULT %#x)", got, want, hr)
			}
		})
	})
}

func checkWebPreview(t *testing.T, img platform.HostImage, region platform.Rect) {
	t.Helper()
	if img.Pixels == nil || img.Region != region {
		t.Errorf("CapturePreview region %+v, image available %t, want %+v", img.Region, img.Pixels != nil, region)
		return
	}
	b := img.Pixels.Bounds()
	check := func(p image.Point) bool {
		r, g, b, a := img.Pixels.At(p.X, p.Y).RGBA()
		return r > 0xf000 && g < 0x1000 && b < 0x1000 && a > 0xf000
	}
	if b.Empty() || !check(image.Pt(b.Min.X+b.Dx()/2, b.Min.Y+b.Dy()/2)) {
		t.Errorf("unexpected CapturePreview pixels in %v", b)
		saveWebTestImage(t, "webview-capture-failure.png", img.Pixels)
	}
}

func openWebGPUSurface(h *harness, w *window, rec *webViewRecorder) *gpu.Surface {
	h.t.Helper()
	var surface *gpu.Surface
	var err error
	h.do(func() {
		library, loadErr := wgpunative.Load()
		if loadErr != nil {
			err = loadErr
			return
		}
		target := w.Target()
		device, deviceErr := wgpunative.Open(library, &target)
		if deviceErr != nil {
			err = deviceErr
			return
		}
		var context *gpu.Context
		context, err = gpu.NewContext(device)
		if err != nil {
			return
		}
		rec.onClosed = context.Close
		info := context.Adapter()
		h.t.Logf("adapter %q backend %d software %t", info.Name, info.Backend, info.Software)
		surface, err = context.NewSurface(target)
		if err == nil {
			err = surface.Configure(int(w.width), int(w.height))
		}
	})
	if err != nil {
		h.fatalf("GPU surface: %v", err)
	}
	return surface
}

func webScreenImage(bounds rect) image.Image {
	screen := call(testWebGetDC, 0)
	if screen == 0 {
		return nil
	}
	defer call(testWebReleaseDC, 0, screen)
	dc := call(procCreateCompatibleDC, screen)
	if dc == 0 {
		return nil
	}
	defer call(procDeleteDC, dc)
	width, height := bounds.width(), bounds.height()
	header := bitmapInfoHeader{size: infoHeaderSize, width: width, height: -height, planes: 1, bitCount: 32}
	var bits uintptr
	bitmap := call(procCreateDIBSection, dc, uintptr(unsafe.Pointer(&header)), dibRGBColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bitmap == 0 || bits == 0 {
		return nil
	}
	defer call(procDeleteObject, bitmap)
	previous := call(procSelectObject, dc, bitmap)
	defer call(procSelectObject, dc, previous)
	const sourceCopy = 0x00cc0020
	if call(testWebBitBlt, dc, 0, 0, uintptr(width), uintptr(height), screen, uintptr(bounds.left), uintptr(bounds.top), sourceCopy) == 0 {
		return nil
	}
	call(procGdiFlush)
	out := image.NewRGBA(image.Rect(0, 0, int(width), int(height)))
	bgra := unsafe.Slice((*byte)(addrPointer(bits)), len(out.Pix))
	for i := 0; i < len(bgra); i += 4 {
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = bgra[i+2], bgra[i+1], bgra[i], 255
	}
	return out
}

func saveWebTestImage(t *testing.T, filename string, img image.Image) {
	t.Helper()
	dir := os.Getenv("AMBI_VM_ARTIFACTS")
	if img == nil || dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Logf("make WebView2 artifact directory: %v", err)
		return
	}
	f, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		t.Logf("create WebView2 artifact: %v", err)
		return
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Logf("encode WebView2 artifact: %v", err)
	}
}
