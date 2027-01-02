//go:build js && wasm

// Command web-platform-smoke exercises internal/platform/web together with
// internal/gpu/browser inside real browsers via Module Worker and OffscreenCanvas.
//
// It intentionally avoids importing syscall/js; Playwright drives transitions
// via real browser viewport, DPR, focus, visibility, media preference, and
// pointer/wheel/keyboard events.
//
// Six session modes selected by initial viewport width (ADR-084 stage 4A-1):
//   - Default (e.g. 640x480): Session A (WebGPU + 1B-1 + stageInput1B2 + idle + Quit).
//   - Width == 641: Session B (ShowFatalMessage + clean exit).
//   - Width == 643: Session C (no-WebGPU pure input smoke for Firefox/WebKit).
//   - Width == 645: Session D (stateless TextBridge IME, FocusArbiter, Secure, and 60 KiB cap).
//   - Width == 649: Session E (ADR-084 stage 2A-2a prefs, locale, clipboard, and paste).
//   - Width == 651: Session F (ADR-084 stage 2A-2b streaming files and visibility/unload).
//   - Width == 657: Session G-1 (ADR-084 stage 4A-1 ARIA projection, sentinel, modal, live region, FocusArbiter).
//   - Width == 659: Session G-2 (ADR-084 stage 4A-2 TextBridge x aria-layer isolation).
//   - Width == 661: Session H (ADR-084 stage 5B-2 GPU startup + clean exit smoke).
//   - Width == 663: Session I (ADR-084 stage 4B-1 window.__ambiAgent + SSE/POST/Unix relay).
//   - Width == 665: Session J (ADR-084 stage 3C-1 HostWebView controlled iframe).
//   - Width == 667: Session K (ADR-084 Web OpenURL direct window.open + independent relay bar).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/linuxsong/ambi/internal/gpu/browser"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	platweb "github.com/linuxsong/ambi/internal/platform/web"
)

type smokeStage uint8

const (
	stageWaitOpen smokeStage = iota
	stageWaitActivate
	stageWaitDPR
	stageWaitResume
	stageWaitAppearance
	stageInput1B2
	stageIdleThenQuit
	stageSessionC
	stageSessionD
	stageSessionE
	stageSessionF
	stageSessionG1
	stageSessionG2
	stageSessionH
	stageSessionI
	stageSessionJ
	stageSessionK
	stageDone
)

// smokePNG is a valid 1x1 PNG encoded with image/png for real browser clipboard decoding.
var smokePNG = func() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 0x20, G: 0x80, B: 0xe0, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}()

type smokePendingImage struct {
	done chan struct{}
	once sync.Once
	png  []byte
}

func newSmokePendingImage(ready bool, png []byte) *smokePendingImage {
	ch := make(chan struct{})
	if ready {
		close(ch)
	}
	return &smokePendingImage{done: ch, png: png}
}

func (s *smokePendingImage) Done() <-chan struct{} { return s.done }
func (s *smokePendingImage) PNG() []byte           { <-s.done; return s.png }
func (s *smokePendingImage) Image() image.Image    { return nil }
func (s *smokePendingImage) Cancel() {
	s.once.Do(func() {
		s.png = nil
		close(s.done)
	})
}
func (s *smokePendingImage) Finish() {
	s.once.Do(func() {
		close(s.done)
	})
}

type smokeApp struct {
	plat     *platweb.Platform
	win      platform.Window
	bufSizer platform.BufferSizer
	occ      platform.Occlusion
	dev      *browser.Device
	surf     webgpu.Surface
	sFmt     webgpu.TextureFormat
	stage    smokeStage

	visEvents      []bool
	focusEvents    []bool
	frameCount     int
	closeReqCnt    int
	visAtResumeArm int
	consumeNextKey bool
	lastError      string

	fKeptHandle platform.FileHandle
	fCancel     context.CancelFunc
	fSaveSeq    int

	gModalOpen bool
	gPressed   bool
	gSliderVal string
	gTextOpen  bool

	g2Mode      string
	g2FieldVal  string
	g2SliderVal string
	g2DeferBump bool

	jPort      string
	jModalOpen bool

	kPort   int
	kCancel context.CancelFunc
}

func (a *smokeApp) fail(msg string) {
	a.lastError = msg
	fmt.Printf("SMOKE_FAIL %s\n", msg)
	a.cleanupGPU()
	a.plat.Quit()
}

func (a *smokeApp) cleanupGPU() {
	if a.dev == nil {
		return
	}
	if a.surf != 0 {
		a.dev.ReleaseSurface(a.surf)
		a.surf = 0
	}
	a.dev.Close()
}

func (a *smokeApp) renderColor(r, g, b float64) error {
	if a.dev == nil || a.surf == 0 {
		return errors.New("gpu device or surface not ready")
	}
	physW, physH := a.bufSizer.BufferSize()
	if physW <= 0 || physH <= 0 {
		return fmt.Errorf("invalid buffer size %dx%d", physW, physH)
	}
	cfg := webgpu.SurfaceConfiguration{
		Format:    a.sFmt,
		Usage:     webgpu.TextureUsageRenderAttachment,
		Width:     uint32(physW),
		Height:    uint32(physH),
		AlphaMode: webgpu.AlphaModeOpaque,
	}
	a.dev.ConfigureSurface(a.surf, cfg)
	if err := a.dev.Fault(); err != nil {
		return fmt.Errorf("ConfigureSurface(%dx%d): %w", physW, physH, err)
	}
	tex, status := a.dev.CurrentTexture(a.surf)
	if status != webgpu.SurfaceStatusOptimal && status != webgpu.SurfaceStatusSuboptimal {
		return fmt.Errorf("CurrentTexture status=%d", status)
	}
	view := a.dev.CreateTextureView(tex)
	enc := a.dev.CreateCommandEncoder()
	pass := a.dev.BeginRenderPass(enc, webgpu.RenderPassDescriptor{
		Label: "smoke-clear",
		ColorAttachment: webgpu.RenderPassColorAttachment{
			View:           view,
			LoadOperation:  webgpu.LoadOperationClear,
			StoreOperation: webgpu.StoreOperationStore,
			ClearValue:     webgpu.Color{Red: r, Green: g, Blue: b, Alpha: 1},
		},
	})
	a.dev.EndRenderPass(pass)
	cmd := a.dev.Finish(enc)
	a.dev.Submit(cmd)
	a.dev.Present(a.surf)
	a.dev.ReleaseCommandBuffer(cmd)
	a.dev.ReleaseCommandEncoder(enc)
	a.dev.ReleaseTextureView(view)
	a.dev.ReleaseTexture(tex)
	return nil
}

func formatEventTime(t time.Time) string {
	if t.IsZero() {
		return "hasTime=false ageMs=0.00"
	}
	age := float64(time.Since(t)) / float64(time.Millisecond)
	return fmt.Sprintf("hasTime=true ageMs=%.2f", age)
}

func (a *smokeApp) Frame(info platform.FrameInfo) {
	a.frameCount++
	fmt.Printf("SMOKE_FRAME count=%d stage=%d contentLost=%t resetPred=%t targetZero=%t targetAgeMs=%.2f\n",
		a.frameCount, a.stage, info.ContentLost, info.ResetPrediction, info.Target.IsZero(),
		float64(time.Since(info.Target))/float64(time.Millisecond))

	switch a.stage {
	case stageWaitDPR:
		if err := a.renderColor(0.1, 0.45, 0.9); err != nil {
			a.fail(err.Error())
			return
		}
		w, h, scale := a.win.Size()
		pw, ph := a.bufSizer.BufferSize()
		fmt.Printf("SMOKE_PHASE active_rendered w=%.0f h=%.0f scale=%.2f physW=%d physH=%d\n", w, h, scale, pw, ph)
	case stageWaitResume:
		if err := a.renderColor(0.15, 0.75, 0.35); err != nil {
			a.fail(err.Error())
			return
		}
		if info.ContentLost && info.ResetPrediction {
			occluded := a.occ.Occluded()
			fmt.Printf("SMOKE_PHASE resume_frame contentLost=true resetPred=true vis_delta=%d occluded=%t\n",
				len(a.visEvents)-a.visAtResumeArm, occluded)
			a.stage = stageWaitAppearance
			return
		}
		w, h, scale := a.win.Size()
		pw, ph := a.bufSizer.BufferSize()
		fmt.Printf("SMOKE_PHASE dpr_resized w=%.0f h=%.0f scale=%.2f physW=%d physH=%d\n", w, h, scale, pw, ph)
		a.visAtResumeArm = len(a.visEvents)
	case stageInput1B2:
		if err := a.renderColor(0.3, 0.2, 0.7); err != nil {
			a.fail(err.Error())
			return
		}
		fmt.Printf("SMOKE_PHASE input_frame_target_ok targetZero=%t\n", info.Target.IsZero())
	case stageSessionF:
		if info.ContentLost && info.ResetPrediction {
			fmt.Printf("SMOKE_F_RESUME_FRAME contentLost=true resetPred=true vis_delta=%d occluded=%t\n",
				len(a.visEvents)-a.visAtResumeArm, a.occ.Occluded())
		} else {
			fmt.Printf("SMOKE_F_FRAME count=%d\n", a.frameCount)
		}
	default:
	}
}

func (a *smokeApp) Resized(width, height, scale float32) {
	pw, ph := a.bufSizer.BufferSize()
	fmt.Printf("SMOKE_RESIZED w=%.0f h=%.0f scale=%.2f physW=%d physH=%d stage=%d\n",
		width, height, scale, pw, ph, a.stage)

	switch a.stage {
	case stageWaitActivate:
		if int(width) == 700 && int(height) == 500 {
			a.stage = stageWaitDPR
			a.runActivateHideChecks()
		}
	case stageWaitDPR:
		if scale >= 1.9 {
			a.stage = stageWaitResume
			a.win.RequestFrame()
		}
	case stageIdleThenQuit:
		if int(width) == 642 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionA)
		}
	case stageSessionC:
		if int(width) == 644 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionC)
		}
	case stageSessionD:
		switch int(width) {
		case 646:
			a.win.Hide()
			fmt.Println("SMOKE_D_HIDDEN")
		case 647:
			a.win.Activate()
			fmt.Println("SMOKE_D_ACTIVATED")
		case 648:
			a.stage = stageDone
			a.plat.Post(a.finishSessionD)
		}
	case stageSessionE:
		if int(width) == 650 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionE)
		}
	case stageSessionF:
		switch int(width) {
		case 652:
			a.stage = stageDone
			a.plat.Post(a.finishSessionF)
		case 653:
			a.visAtResumeArm = len(a.visEvents)
			a.win.RequestFrame()
			fmt.Printf("SMOKE_F_STATUS occluded=%t frames=%d live=%d\n", a.occ.Occluded(), a.frameCount, a.plat.LiveJSFuncs())
		case 654, 655:
			// Non-activation viewport resize trigger exercises genuine navigator.userActivation.isActive === false.
			a.handleSessionFSave(fmt.Sprintf("inactive-%d.bin", int(width)), 4<<10, []string{".bin"})
		}
	case stageSessionG1:
		if int(width) == 658 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionG1)
		}
	case stageSessionG2:
		if int(width) == 660 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionG2)
		}
	case stageSessionH:
		if int(width) == 662 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionH)
		}
	case stageSessionI:
		if int(width) == 664 {
			a.stage = stageDone
			a.plat.Post(a.finishSessionI)
		}
	case stageSessionK:
		a.handleSessionKResize(int(width), int(height))
	default:
	}
}

func (a *smokeApp) runActivateHideChecks() {
	a.win.Activate()
	a.win.Hide()
	occludedWhileHidden := a.occ.Occluded()
	fmt.Printf("SMOKE_HIDE_OCCLUDED occluded=%t\n", occludedWhileHidden)
	if occludedWhileHidden {
		a.fail("Hide() mutated Occluded() while document remained visible")
		return
	}
	a.win.Activate()
	a.win.SetTitle("Ambi Smoke Active")
	a.win.SetCursor(platform.CursorGrab)
	a.win.RequestFrame()
}

func (a *smokeApp) finishSessionA() {
	fmt.Println("SMOKE_PHASE liveness_ok")
	a.win.Close()
	if _, err := a.plat.NewWindow(platform.WindowOptions{}, a); !errors.Is(err, platform.ErrUnsupported) {
		a.fail(fmt.Sprintf("second NewWindow after Close returned %v, want ErrUnsupported", err))
		return
	}
	fmt.Println("SMOKE_PHASE second_win_after_close_unsupported")
	a.cleanupGPU()
	fmt.Printf("SMOKE_PHASE gpu_closed live_js_funcs=%d\n", a.dev.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionC() {
	a.win.Close()
	fmt.Printf("SMOKE_C_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionD() {
	a.win.Close()
	fmt.Printf("SMOKE_D_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionE() {
	a.win.Close()
	winDispAfter := ""
	if wd, ok := a.win.(platform.WindowDisplay); ok {
		winDispAfter = wd.DisplayID()
	}
	fmt.Printf("SMOKE_E_CLOSED live_js_funcs=%d winDispAfterClose=%q\n", a.plat.LiveJSFuncs(), winDispAfter)
	a.plat.Quit()
}

func (a *smokeApp) finishSessionF() {
	if a.fKeptHandle != nil {
		_ = a.fKeptHandle.Close()
		a.fKeptHandle = nil
	}
	if a.fCancel != nil {
		a.fCancel()
		a.fCancel = nil
	}
	fmt.Printf("SMOKE_F_BEFORE_EXIT live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.win.Close()
	fmt.Printf("SMOKE_F_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionG1() {
	fmt.Printf("SMOKE_G1_BEFORE_EXIT live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.win.Close()
	fmt.Printf("SMOKE_G1_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionG2() {
	fmt.Printf("SMOKE_G2_BEFORE_EXIT live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.win.Close()
	fmt.Printf("SMOKE_G2_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionH() {
	a.win.Close()
	a.cleanupGPU()
	fmt.Printf("SMOKE_H_CLOSED live_js_funcs=%d gpu_live_js_funcs=%d\n", a.plat.LiveJSFuncs(), a.dev.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionI() {
	a.win.Close()
	fmt.Printf("SMOKE_I_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionJ() {
	a.win.Close()
	fmt.Printf("SMOKE_J_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) finishSessionK() {
	if a.kCancel != nil {
		a.kCancel()
		a.kCancel = nil
	}
	a.win.Close()
	fmt.Printf("SMOKE_K_CLOSED live_js_funcs=%d\n", a.plat.LiveJSFuncs())
	a.plat.Quit()
}

func (a *smokeApp) runSessionKOpen(ctx context.Context, tag, rawURL string) {
	a.plat.OpenURL(ctx, rawURL, a.win, func(err error) {
		fmt.Printf("SMOKE_K_OPEN_DONE tag=%s err=%v\n", tag, err)
	})
}

func (a *smokeApp) runSessionKRejectChecks() {
	var wg sync.WaitGroup
	var errMu sync.Mutex
	var failures []string
	record := func(msg string) {
		errMu.Lock()
		failures = append(failures, msg)
		errMu.Unlock()
	}

	wg.Add(6)
	a.plat.OpenURL(context.Background(), "javascript:alert(1)", a.win, func(err error) {
		defer wg.Done()
		if err == nil || errors.Is(err, platform.ErrUnsupported) {
			record(fmt.Sprintf("javascript err=%v", err))
		}
	})
	a.plat.OpenURL(context.Background(), "file:///etc/passwd", a.win, func(err error) {
		defer wg.Done()
		if err == nil || errors.Is(err, platform.ErrUnsupported) {
			record(fmt.Sprintf("file err=%v", err))
		}
	})
	a.plat.OpenURL(context.Background(), "slack://open", a.win, func(err error) {
		defer wg.Done()
		if !errors.Is(err, platform.ErrUnsupported) {
			record(fmt.Sprintf("custom scheme err=%v", err))
		}
	})
	a.plat.OpenFile(context.Background(), "/tmp/a", a.win, func(err error) {
		defer wg.Done()
		if !errors.Is(err, platform.ErrUnsupported) {
			record(fmt.Sprintf("OpenFile err=%v", err))
		}
	})
	a.plat.RevealFile(context.Background(), "/tmp/a", a.win, func(err error) {
		defer wg.Done()
		if !errors.Is(err, platform.ErrUnsupported) {
			record(fmt.Sprintf("RevealFile err=%v", err))
		}
	})
	a.plat.TrashFile(context.Background(), "/tmp/a", a.win, func(err error) {
		defer wg.Done()
		if !errors.Is(err, platform.ErrUnsupported) {
			record(fmt.Sprintf("TrashFile err=%v", err))
		}
	})
	go func() {
		wg.Wait()
		a.plat.Post(func() {
			if len(failures) > 0 {
				a.fail("session K rejects failed: " + strings.Join(failures, "; "))
				return
			}
			fmt.Printf("SMOKE_K_REJECTS_OK port=%d\n", a.kPort)
		})
	}()
}

func (a *smokeApp) sessionKTargetURL(tag string) string {
	return fmt.Sprintf("http://127.0.0.1:%d/openurl-target.html?case=%s", a.kPort, tag)
}

func (a *smokeApp) handleSessionKResize(w, h int) {
	if w >= 700 && w <= 955 && h >= 500 && h <= 755 {
		a.kPort = ((w - 700) << 8) | (h - 500)
		a.runSessionKRejectChecks()
		return
	}
	switch w {
	case 670:
		ctx, cancel := context.WithCancel(context.Background())
		a.kCancel = cancel
		a.runSessionKOpen(ctx, "ctx-cancel", a.sessionKTargetURL("ctx-cancel"))
	case 671:
		if a.kCancel != nil {
			a.kCancel()
			a.kCancel = nil
		}
	case 672:
		a.runSessionKOpen(context.Background(), "bfcache", a.sessionKTargetURL("bfcache"))
	case 673:
		a.runSessionKOpen(context.Background(), "relay-click", a.sessionKTargetURL("relay-click"))
	case 674:
		a.runSessionKOpen(context.Background(), "relay-escape", a.sessionKTargetURL("relay-escape"))
	case 675:
		a.runSessionKOpen(context.Background(), "relay-cancel", a.sessionKTargetURL("relay-cancel"))
	case 676:
		a.stage = stageDone
		a.plat.Post(a.finishSessionK)
	}
}

func (a *smokeApp) handleSessionKPointer(ev platform.PointerEvent) {
	if ev.Phase != platform.PointerUp || !ev.Primary || a.kPort <= 0 {
		return
	}
	switch {
	case ev.X < 220:
		a.runSessionKOpen(context.Background(), "direct-http", a.sessionKTargetURL("direct-http"))
	case ev.X < 440:
		a.runSessionKOpen(context.Background(), "mailto", "mailto:smoke@example.com?subject=AmbiSmoke")
	default:
		a.runSessionKOpen(context.Background(), "tel", "tel:+1-555-0100")
	}
}

func (a *smokeApp) publishSessionJTree() {
	if a.win == nil || !a.win.PublishesAccessibility() {
		return
	}
	if !a.jModalOpen {
		a.win.SetAccessibility(&platform.AXNode{
			ID: "j-root", Role: "window", Label: "J Root",
			X: 0, Y: 0, W: 665, H: 480,
		})
		return
	}
	a.win.SetAccessibility(&platform.AXNode{
		ID: "j-root", Role: "window", Label: "J Root",
		X: 0, Y: 0, W: 665, H: 480,
		Children: []*platform.AXNode{
			{
				ID: "j-modal", Role: "dialog", Label: "J Modal", Modal: true,
				X: 380, Y: 40, W: 220, H: 140,
				Children: []*platform.AXNode{
					{
						ID: "j-ok", Role: "button", Label: "OK",
						Actions: []string{"press", "focus"},
						X:       400, Y: 90, W: 80, H: 36,
					},
				},
			},
		},
	})
}

func (a *smokeApp) checkSessionJUnsupported() error {
	hs, ok := a.win.(platform.HostSupport)
	if !ok || !hs.SupportsHost(platform.HostWebView) || hs.SupportsHost(0) {
		return errors.New("unexpected HostSupport contract")
	}
	hc, ok := a.win.(platform.HostCompositing)
	if !ok || hc.HostIsComposited(platform.HostWebView) {
		return errors.New("unexpected HostCompositing contract")
	}
	if snap := a.win.HostSnapshot("wv1"); snap != (platform.HostImage{}) {
		return fmt.Errorf("HostSnapshot = %+v, want zero", snap)
	}
	a.win.SyncHosts([]platform.HostSpec{
		{ID: "wv-script", Kind: platform.HostWebView, Config: platform.WebViewConfig{Script: "x()"}},
		{ID: "wv-ephem", Kind: platform.HostWebView, Config: platform.WebViewConfig{Ephemeral: true}},
	})
	cmds := []platform.WebViewCommand{
		{Kind: platform.WebViewCmdEval, JS: "1+1"},
		{Kind: platform.WebViewCmdBack},
		{Kind: platform.WebViewCmdReload},
		{Kind: platform.WebViewCmdReply, ReqID: 1},
		{Kind: platform.WebViewCmdOptionSelect, ReqID: 1},
		{Kind: platform.WebViewCmdContextAction, ReqID: 1},
	}
	for i := range cmds {
		if err := a.win.HostCommand("wv-script", cmds[i]); !errors.Is(err, platform.ErrUnsupported) {
			return fmt.Errorf("cmd %d returned %w, want ErrUnsupported", cmds[i].Kind, err)
		}
	}
	if err := a.win.HostCommand("wv-script", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "http://127.0.0.1/a"}); !errors.Is(err, platform.ErrUnsupported) {
		return fmt.Errorf("rejected navigate returned %w, want ErrUnsupported", err)
	}
	a.win.SyncHosts(nil)
	return nil
}

func (a *smokeApp) handleSessionJKey(key string) {
	if len(key) == 1 && key[0] >= '0' && key[0] <= '9' {
		a.jPort += key
		return
	}
	switch key {
	case "k":
		fmt.Println("SMOKE_J_KEY key=k")
	case "f1":
		a.jPort = ""
		a.win.SyncHosts([]platform.HostSpec{
			{
				ID:   "wv1",
				Kind: platform.HostWebView,
				Rect: platform.Rect{X: 20, Y: 40, W: 260, H: 140},
				Clip: platform.Rect{X: 20, Y: 40, W: 220, H: 120},
				Mode: platform.HostLive,
			},
		})
		fmt.Println("SMOKE_J_MOUNTED")
	case "f2":
		if err := a.win.HostCommand("wv1", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "javascript:alert(1)"}); err == nil {
			a.fail("javascript URL should be rejected")
			return
		}
		if err := a.win.HostCommand("wv1", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: "file:///etc/passwd"}); err == nil {
			a.fail("file URL should be rejected")
			return
		}
		target := fmt.Sprintf("http://127.0.0.1:%s/host-webview-child.html", a.jPort)
		if err := a.win.HostCommand("wv1", platform.WebViewCommand{Kind: platform.WebViewCmdNavigate, URL: target}); err != nil {
			a.fail(fmt.Sprintf("navigate %s failed: %v", target, err))
			return
		}
		fmt.Printf("SMOKE_J_NAVIGATED url=%s\n", target)
	case "f3":
		if err := a.win.HostCommand("wv1", platform.WebViewCommand{Kind: platform.WebViewCmdPostMessage, Data: "from-go"}); err != nil {
			a.fail(fmt.Sprintf("postMessage failed: %v", err))
			return
		}
		fmt.Println("SMOKE_J_POSTED")
	case "f4":
		a.win.SyncHosts([]platform.HostSpec{
			{
				ID:   "wv1",
				Kind: platform.HostWebView,
				Rect: platform.Rect{X: 20, Y: 40, W: 260, H: 140},
				Clip: platform.Rect{X: 20, Y: 40, W: 220, H: 120},
				Mode: platform.HostHidden,
			},
		})
		fmt.Println("SMOKE_J_HIDDEN")
	case "f5":
		a.win.SyncHosts([]platform.HostSpec{
			{
				ID:   "wv1",
				Kind: platform.HostWebView,
				Rect: platform.Rect{X: 20, Y: 40, W: 260, H: 140},
				Clip: platform.Rect{X: 20, Y: 40, W: 220, H: 120},
				Mode: platform.HostLive,
			},
		})
		fmt.Println("SMOKE_J_SHOWN")
	case "f6":
		a.jModalOpen = true
		a.publishSessionJTree()
		fmt.Println("SMOKE_J_MODAL_OPEN")
	case "f7":
		a.jModalOpen = false
		a.publishSessionJTree()
		fmt.Println("SMOKE_J_MODAL_CLOSED")
	case "f8":
		if err := a.win.HostCommand("wv1", platform.WebViewCommand{Kind: platform.WebViewCmdEval, JS: "1+1"}); !errors.Is(err, platform.ErrUnsupported) {
			a.fail(fmt.Sprintf("eval returned %v, want ErrUnsupported", err))
			return
		}
		fmt.Println("SMOKE_J_UNSUPPORTED_OK")
	case "f9":
		a.win.SyncHosts(nil)
		fmt.Println("SMOKE_J_REMOVED")
	case "f10":
		a.finishSessionJ()
	}
}

type smokeAgentReq struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (a *smokeApp) handleSessionIAgent(conn io.ReadWriteCloser) {
	defer func() { _ = conn.Close() }()
	var writeMu sync.Mutex
	var wg sync.WaitGroup
	writeResp := func(payload map[string]any) {
		raw, err := json.Marshal(payload)
		if err != nil {
			return
		}
		raw = append(raw, '\n')
		writeMu.Lock()
		_, _ = conn.Write(raw)
		writeMu.Unlock()
	}

	br := bufio.NewReaderSize(conn, 64*1024)
	for {
		line, err := br.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			handleSessionIAgentLine(trimmed, &wg, writeResp)
		}
		if err != nil {
			break
		}
	}
	wg.Wait()
}

func handleSessionIAgentLine(line []byte, wg *sync.WaitGroup, writeResp func(map[string]any)) {
	var req smokeAgentReq
	if err := json.Unmarshal(line, &req); err != nil {
		writeResp(map[string]any{
			"id":    nil,
			"error": map[string]any{"code": "bad_request", "message": "invalid json"},
		})
		return
	}
	var params struct {
		DelayMs int    `json:"delayMs"`
		Echo    string `json:"echo"`
	}
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}
	reply := func() {
		writeResp(buildSessionIAgentResp(req, params.Echo))
	}
	if params.DelayMs > 0 && params.DelayMs <= 2000 {
		wg.Add(1)
		delay := time.Duration(params.DelayMs) * time.Millisecond
		go func() {
			defer wg.Done()
			time.Sleep(delay)
			reply()
		}()
		return
	}
	reply()
}

func buildSessionIAgentResp(req smokeAgentReq, echo string) map[string]any {
	switch req.Method {
	case "hello":
		return map[string]any{
			"id": req.ID,
			"result": map[string]any{
				"protocol":     "ambi.agent/2",
				"capabilities": []string{"read", "interact", "mutate"},
				"session":      "smoke-i",
			},
		}
	case "windows":
		return map[string]any{
			"id":     req.ID,
			"result": map[string]any{"windows": []map[string]any{{"id": "w1", "title": "Ambi Smoke Session I Agent"}}},
		}
	case "observe", "act", "invoke", "wait", "screenshot", "echo":
		return map[string]any{
			"id": req.ID,
			"result": map[string]any{
				"method": req.Method,
				"echo":   echo,
				"len":    len(echo),
			},
		}
	case "error":
		return map[string]any{
			"id":    req.ID,
			"error": map[string]any{"code": "bad_request", "message": "smoke error"},
		}
	default:
		return map[string]any{
			"id":    req.ID,
			"error": map[string]any{"code": "not_found", "message": "unknown method"},
		}
	}
}

func (a *smokeApp) AccessibilityPublicationChanged() {
	fmt.Printf("SMOKE_G1_PUB_CHANGED active=%t\n", a.win != nil && a.win.PublishesAccessibility())
	if a.stage == stageSessionG1 && a.win != nil && a.win.PublishesAccessibility() {
		a.publishSessionG1Tree(0)
	}
	if a.stage == stageSessionG2 && a.win != nil && a.win.PublishesAccessibility() {
		a.publishSessionG2Tree()
	}
	if a.stage == stageSessionJ && a.win != nil && a.win.PublishesAccessibility() {
		a.publishSessionJTree()
	}
}

func (a *smokeApp) AXSetValue(id, value string) {
	if a.stage == stageSessionG1 && id == "g-slider" {
		a.gSliderVal = value
		a.publishSessionG1Tree(0)
	}
	if a.stage == stageSessionG2 && id == "g2-slider" {
		a.g2SliderVal = value
		a.publishSessionG2Tree()
		fmt.Printf("SMOKE_G2_SET_VALUE id=%s value=%q\n", id, value)
		return
	}
	fmt.Printf("SMOKE_G1_SET_VALUE id=%s value=%q\n", id, value)
}

func (a *smokeApp) publishSessionG2Tree() {
	if a.win == nil || !a.win.PublishesAccessibility() {
		return
	}
	btn := &platform.AXNode{
		ID: "g2-btn", Role: "button", Label: "G2 Btn",
		Focused: a.g2Mode == "" || a.g2Mode == "off" || a.g2Mode == "secure",
		X:       20, Y: 20, W: 120, H: 36, Actions: []string{"press", "focus"},
	}
	tf := &platform.AXNode{
		ID: "g2-tf", Role: "textfield", Label: "G2 Field", Value: a.g2FieldVal,
		Focused: a.g2Mode == "single",
		X:       20, Y: 70, W: 200, H: 32, Actions: []string{"set_value", "focus"},
	}
	ml := &platform.AXNode{
		ID: "g2-ml", Role: "textfield", Label: "G2 Multiline", Value: "line1\nline2",
		Multiline: true, Focused: a.g2Mode == "multiline",
		X: 20, Y: 112, W: 200, H: 60, Actions: []string{"set_value", "focus"},
	}
	cbKids := []*platform.AXNode{
		{
			ID: "g2-pop", Role: "listbox", Label: "G2 List",
			X: 0, Y: 36, W: 180, H: 48,
			Children: []*platform.AXNode{
				{ID: "g2-opt1", Role: "row", Label: "Choice 1", X: 0, Y: 0, W: 180, H: 24, Actions: []string{"select"}},
			},
		},
	}
	cb := &platform.AXNode{
		ID: "g2-cb", Role: "combobox", Label: "G2 Combo", Editable: true,
		Focused: a.g2Mode == "combo" || a.g2Mode == "combo-ml",
		X:       20, Y: 186, W: 180, H: 32, Actions: []string{"set_value", "focus"},
		Children: cbKids,
	}
	sec := &platform.AXNode{
		ID: "g2-sec", Role: "textfield", Label: "G2 Secret", Secure: true, Value: "",
		X: 20, Y: 240, W: 180, H: 32, Actions: []string{"set_value", "focus"},
	}
	other := &platform.AXNode{
		ID: "g2-other", Role: "textfield", Label: "G2 Other", Value: "other",
		X: 20, Y: 290, W: 180, H: 32, Actions: []string{"set_value", "focus"},
	}
	slider := &platform.AXNode{
		ID: "g2-slider", Role: "slider", Label: "G2 Slider", Value: a.g2SliderVal,
		Min: new(0.0), Max: new(100.0), X: 20, Y: 334, W: 180, H: 24,
		Actions: []string{"set_value", "focus"},
	}
	a.win.SetAccessibility(&platform.AXNode{
		ID: "g2-root", Role: "window", X: 0, Y: 0, W: 659, H: 480,
		Children: []*platform.AXNode{btn, tf, ml, cb, sec, other, slider},
	})
}

func (a *smokeApp) handleSessionG2Key(key string) {
	switch key {
	case "f1":
		a.g2Mode = "single"
		a.g2DeferBump = false
		a.publishSessionG2Tree()
		a.win.SetTextInput(&platform.TextInput{Session: 11, ID: "g2-tf", X: 20, Y: 70, W: 200, H: 32, CaretX: 30, CaretY: 76, CaretH: 18})
		fmt.Println("SMOKE_G2_STATE mode=single")
	case "f2":
		a.g2Mode = "multiline"
		a.publishSessionG2Tree()
		a.win.SetTextInput(&platform.TextInput{Session: 12, ID: "g2-ml", Multiline: true, X: 20, Y: 112, W: 200, H: 60, CaretX: 30, CaretY: 120, CaretH: 18})
		fmt.Println("SMOKE_G2_STATE mode=multiline")
	case "f3":
		a.g2Mode = "combo"
		a.publishSessionG2Tree()
		a.win.SetTextInput(&platform.TextInput{Session: 13, ID: "g2-cb", X: 20, Y: 186, W: 180, H: 32, CaretX: 30, CaretY: 192, CaretH: 18})
		fmt.Println("SMOKE_G2_STATE mode=combo")
	case "f4":
		a.g2Mode = "off"
		a.win.SetTextInput(nil)
		a.publishSessionG2Tree()
		fmt.Println("SMOKE_G2_STATE mode=off")
	case "f5":
		a.g2Mode = "secure"
		a.win.SetTextInput(&platform.TextInput{Session: 14, ID: "g2-sec", Secure: true, X: 20, Y: 240, W: 180, H: 32, CaretX: 30, CaretY: 246, CaretH: 18})
		a.publishSessionG2Tree()
		fmt.Println("SMOKE_G2_STATE mode=secure")
	case "f8":
		a.g2Mode = "combo-ml"
		a.publishSessionG2Tree()
		a.win.SetTextInput(&platform.TextInput{Session: 15, ID: "g2-cb", Multiline: true, X: 20, Y: 186, W: 180, H: 32, CaretX: 30, CaretY: 192, CaretH: 18})
		fmt.Println("SMOKE_G2_STATE mode=combo-ml")
	}
}

func (a *smokeApp) publishSessionG1Tree(scrollY float32) {
	if a.win == nil || !a.win.PublishesAccessibility() {
		return
	}
	checked := int8(0)
	if a.gPressed {
		checked = 1
	}
	rowCount := 10
	rowIdx := 0
	btn := &platform.AXNode{
		ID: "g-btn", Role: "button", Label: "Toggle G1", Checked: checked,
		Focused: !a.gModalOpen && !a.gTextOpen, X: 20, Y: 20, W: 120, H: 36,
		Actions: []string{"press", "toggle", "focus"},
	}
	slider := &platform.AXNode{
		ID: "g-slider", Role: "slider", Label: "Volume", Value: a.gSliderVal,
		Min: new(0.0), Max: new(100.0), X: 20, Y: 70, W: 180, H: 24,
		Actions: []string{"set_value", "focus"},
	}
	tf := &platform.AXNode{
		ID: "g-tf", Role: "textfield", Label: "Editor", Value: "",
		X: 20, Y: 110, W: 200, H: 32, Actions: []string{"set_value", "focus"},
	}
	hRow := &platform.AXNode{
		ID: "g-hrow", Role: "row", X: 0, Y: 0, W: 300, H: 24,
		Children: []*platform.AXNode{{ID: "g-h0", Role: "columnheader", Label: "Name", X: 0, Y: 0, W: 150, H: 24}},
	}
	dRow := &platform.AXNode{
		ID: "g-drow", Role: "row", Index: &rowIdx, X: 0, Y: 24, W: 300, H: 24,
		Children: []*platform.AXNode{{ID: "g-cell0", Role: "cell", Label: "Alpha", X: 0, Y: 0, W: 150, H: 24, Actions: []string{"press"}}},
	}
	dList := &platform.AXNode{
		ID: "g-dlist", Role: "list", Label: "MustStrip", Count: &rowCount,
		X: 0, Y: scrollY, W: 300, H: 200, Scroller: true,
		Children: []*platform.AXNode{dRow},
	}
	grid := &platform.AXNode{
		ID: "g-grid", Role: "table", Label: "Data Grid", X: 20, Y: 160, W: 300, H: 240,
		Children: []*platform.AXNode{hRow, dList, {ID: "g-aux", Role: "group", Label: "Summary", X: 0, Y: 220, W: 120, H: 20}},
	}
	kids := []*platform.AXNode{btn, slider, tf, grid}
	if a.gModalOpen {
		opt1 := &platform.AXNode{ID: "opt1", Role: "row", Label: "Opt1", X: 0, Y: 0, W: 120, H: 24, Actions: []string{"select"}}
		opt2 := &platform.AXNode{ID: "opt2", Role: "row", Label: "Opt2", X: 0, Y: 24, W: 120, H: 24, Actions: []string{"select"}}
		popup := &platform.AXNode{
			ID: "g-popup", Role: "listbox", Label: "Choices", X: 220, Y: 200, W: 120, H: 60,
			Children: []*platform.AXNode{opt1, opt2},
		}
		cb := &platform.AXNode{
			ID: "g-cb", Role: "combobox", Label: "Pick", Focused: true, ActiveDescendantID: "opt2",
			X: 10, Y: 10, W: 140, H: 30, Actions: []string{"focus"},
		}
		modal := &platform.AXNode{
			ID: "g-modal", Role: "dialog", Label: "Confirm", Modal: true,
			X: 120, Y: 120, W: 260, H: 140, Children: []*platform.AXNode{cb},
		}
		kids = append(kids, modal, popup)
	}
	a.win.SetAccessibility(&platform.AXNode{ID: "g-root", Role: "window", X: 0, Y: 0, W: 657, H: 480, Children: kids})
}

func (a *smokeApp) handleSessionG1Key(key string) {
	switch key {
	case "f2":
		a.gModalOpen = true
		a.gTextOpen = false
		a.win.SetTextInput(nil)
		a.publishSessionG1Tree(0)
		if ann, ok := a.win.(platform.Announcer); ok {
			res := ann.Announce("Modal Alert", true)
			fmt.Printf("SMOKE_G1_ANNOUNCE res=%d\n", res)
		}
		fmt.Println("SMOKE_G1_MODAL open=true")
	case "f3":
		a.gModalOpen = false
		a.gTextOpen = true
		a.publishSessionG1Tree(0)
		a.win.SetTextInput(&platform.TextInput{Session: 21, ID: "g-tf", X: 20, Y: 110, W: 200, H: 32, CaretX: 30, CaretY: 116, CaretH: 18})
		fmt.Println("SMOKE_G1_TEXT open=true")
	case "f4":
		a.gTextOpen = false
		a.win.SetTextInput(nil)
		a.publishSessionG1Tree(0)
		fmt.Println("SMOKE_G1_TEXT open=false")
	case "f7":
		for i := range 20 {
			a.publishSessionG1Tree(float32(-i * 12))
		}
		fmt.Println("SMOKE_G1_SCROLL_DONE steps=20")
	}
}

func (a *smokeApp) Paste(d platform.PasteData) {
	fmt.Printf("SMOKE_E_PASTE text=%q html=%q urls=%d imgType=%q imgBytes=%d\n",
		d.Text, d.HTML, len(d.URLs), d.ImageType, len(d.ImageBytes))
}

func (a *smokeApp) StateChanged()    {}
func (a *smokeApp) Moved()           {}
func (a *smokeApp) TitleBarChanged() {}
func (a *smokeApp) WindowRegionAt(float32, float32) platform.WindowRegion {
	return platform.WindowRegionClient
}

func (a *smokeApp) Pointer(ev platform.PointerEvent) {
	fmt.Printf("SMOKE_PTR phase=%d type=%d primary=%t btn=%d btns=%d id=%d x=%.1f y=%.1f clicks=%d mods=%d %s\n",
		ev.Phase, ev.Type, ev.Primary, ev.Button, ev.Buttons, ev.PointerID,
		ev.X, ev.Y, ev.Clicks, ev.Mods, formatEventTime(ev.Time))
	if a.stage == stageSessionK {
		a.handleSessionKPointer(ev)
	}
}

func (a *smokeApp) Scroll(ev platform.ScrollEvent) {
	fmt.Printf("SMOKE_SCROLL phase=%d precise=%t pinch=%t mods=%d x=%.1f y=%.1f dx=%.2f dy=%.2f magnify=%.4f %s\n",
		ev.Phase, ev.Precise, ev.Pinch, ev.Mods, ev.X, ev.Y, ev.DX, ev.DY, ev.Magnify, formatEventTime(ev.Time))
}

func (a *smokeApp) Key(ev platform.KeyEvent) bool {
	fmt.Printf("SMOKE_KEY down=%t key=%q text=%q mods=%d repeat=%t cand=%t %s\n",
		ev.Down, ev.Key, ev.Text, ev.Mods, ev.Repeat, ev.TextInputCandidate, formatEventTime(ev.Time))
	if ev.Down && (a.stage == stageInput1B2 || a.stage == stageSessionC) {
		switch ev.Key {
		case "f8":
			a.win.SetKeyCapture(true)
			fmt.Println("SMOKE_POLICY capture=true")
		case "f9":
			a.win.SetKeyCapture(false)
			fmt.Println("SMOKE_POLICY capture=false")
			if a.stage == stageInput1B2 {
				a.stage = stageIdleThenQuit
				fmt.Println("SMOKE_PHASE input_1b2_done")
			}
		case "f10":
			if a.stage == stageInput1B2 {
				a.win.RequestFrame()
			}
		}
	}
	if ev.Down && a.stage == stageSessionD {
		switch ev.Key {
		case "f1":
			a.win.SetTextInput(&platform.TextInput{Session: 1, ID: "fieldA", X: 20, Y: 20, W: 240, H: 36, CaretX: 40, CaretY: 26, CaretH: 20})
			fmt.Println("SMOKE_D_FIELD id=fieldA")
			return true
		case "f2":
			a.win.SetTextInput(&platform.TextInput{Session: 2, ID: "fieldB", X: 20, Y: 70, W: 240, H: 72, CaretX: 40, CaretY: 80, CaretH: 20, Multiline: true})
			fmt.Println("SMOKE_D_FIELD id=fieldB")
			return true
		case "f3":
			a.win.SetTextInput(&platform.TextInput{Session: 3, ID: "secure", X: 20, Y: 160, W: 240, H: 36, CaretX: 40, CaretY: 166, CaretH: 20, Secure: true, Text: "pw-secret"})
			fmt.Println("SMOKE_D_FIELD id=secure")
			return true
		case "f4":
			a.win.SetTextInput(nil)
			fmt.Println("SMOKE_D_FIELD id=none")
			return true
		case "f7":
			a.consumeNextKey = true
			fmt.Println("SMOKE_D_CONSUME_ARMED")
			return true
		}
		if a.consumeNextKey {
			a.consumeNextKey = false
			fmt.Printf("SMOKE_D_CONSUMED key=%q\n", ev.Key)
			return true
		}
	}
	if ev.Down && a.stage == stageSessionE {
		a.handleSessionEKey(ev.Key)
	}
	if ev.Down && a.stage == stageSessionF {
		a.handleSessionFKey(ev.Key)
	}
	if ev.Down && a.stage == stageSessionG1 {
		a.handleSessionG1Key(ev.Key)
	}
	if ev.Down && a.stage == stageSessionG2 {
		a.handleSessionG2Key(ev.Key)
	}
	if ev.Down && a.stage == stageSessionJ {
		a.handleSessionJKey(ev.Key)
	}
	if ev.Down && a.stage == stageSessionK && ev.Key == "f10" {
		a.stage = stageDone
		a.plat.Post(a.finishSessionK)
	}
	return false
}

func hashReader(r io.ReadCloser) (int, uint32, error) {
	defer r.Close()
	h := fnv.New32a()
	buf := make([]byte, 64<<10)
	total := 0
	for {
		n, err := r.Read(buf)
		if n > 0 {
			total += n
			_, _ = h.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			return total, h.Sum32(), nil
		}
		if err != nil {
			return total, 0, err
		}
	}
}

func (a *smokeApp) handleSessionFOpenMultiple(keepFirst bool, suffixes []string) {
	a.plat.OpenFileHandles(context.Background(), platform.OpenOptions{
		Multiple:        true,
		AllowedSuffixes: suffixes,
		Parent:          a.win,
	}, func(hs []platform.FileHandle, err error) {
		if err != nil {
			fmt.Printf("SMOKE_F_OPEN_ERR err=%v\n", err)
			return
		}
		if len(hs) == 0 {
			fmt.Println("SMOKE_F_OPEN_CANCELED")
			return
		}
		for i, fh := range hs {
			r, rErr := fh.OpenRead()
			if rErr != nil {
				fmt.Printf("SMOKE_F_OPEN_ERR idx=%d err=%v\n", i, rErr)
				_ = fh.Close()
				continue
			}
			n, sum, readErr := hashReader(r)
			fmt.Printf("SMOKE_F_OPEN_FILE idx=%d name=%q size=%d read=%d fnv=%08x err=%v\n",
				i, fh.Name(), fh.Size(), n, sum, readErr)
			if i == 0 && readErr == nil {
				r2, r2Err := fh.OpenRead()
				if r2Err != nil {
					fmt.Printf("SMOKE_F_REREAD_ERR err=%v\n", r2Err)
				} else {
					n2, sum2, err2 := hashReader(r2)
					fmt.Printf("SMOKE_F_REREAD_OK read=%d fnv=%08x match=%t err=%v\n",
						n2, sum2, n2 == n && sum2 == sum && err2 == nil, err2)
				}
			}
			if keepFirst && i == 0 {
				if a.fKeptHandle != nil {
					_ = a.fKeptHandle.Close()
				}
				a.fKeptHandle = fh
				fmt.Printf("SMOKE_F_KEPT_READY name=%q size=%d\n", fh.Name(), fh.Size())
			} else {
				_ = fh.Close()
			}
		}
		fmt.Printf("SMOKE_F_OPEN_DONE count=%d\n", len(hs))
	})
}

func (a *smokeApp) handleSessionFSave(name string, totalBytes int, suffixes []string) {
	a.fSaveSeq++
	seq := a.fSaveSeq
	a.plat.SaveFileHandle(context.Background(), platform.SaveOptions{
		Name:            name,
		AllowedSuffixes: suffixes,
		Parent:          a.win,
	}, func(fh platform.FileHandle, err error) {
		if err != nil {
			fmt.Printf("SMOKE_F_SAVE_ERR seq=%d err=%v\n", seq, err)
			return
		}
		if fh == nil {
			fmt.Printf("SMOKE_F_SAVE_CANCELED seq=%d\n", seq)
			return
		}
		defer fh.Close()
		w, wErr := fh.OpenWrite()
		if wErr != nil {
			fmt.Printf("SMOKE_F_SAVE_ERR seq=%d err=%v\n", seq, wErr)
			return
		}
		payload := make([]byte, totalBytes)
		for i := range payload {
			payload[i] = byte((i*31 + seq*17 + 7) & 0xff)
		}
		h := fnv.New32a()
		_, _ = h.Write(payload)
		written, writeErr := w.Write(payload)
		closeErr := w.Close()
		fmt.Printf("SMOKE_F_SAVE_DONE seq=%d name=%q bytes=%d written=%d fnv=%08x writeErr=%v closeErr=%v\n",
			seq, fh.Name(), totalBytes, written, h.Sum32(), writeErr, closeErr)
	})
}

func (a *smokeApp) handleSessionFKey(key string) {
	switch key {
	case "f1":
		a.handleSessionFOpenMultiple(false, nil)
	case "f2":
		a.handleSessionFSave("smoke-save.bin", 520<<10, []string{".bin"})
	case "f3":
		ctx, cancel := context.WithCancel(context.Background())
		a.plat.OpenFileHandles(ctx, platform.OpenOptions{Parent: a.win}, func(_ []platform.FileHandle, err error) {
			fmt.Printf("SMOKE_F_CTX_CANCEL err=%v\n", err)
		})
		cancel()
	case "f4":
		a.plat.OpenFileHandles(context.Background(), platform.OpenOptions{Directories: true}, func(_ []platform.FileHandle, err error) {
			fmt.Printf("SMOKE_F_DIRS err=%v\n", err)
		})
	case "f5":
		ctx, cancel := context.WithCancel(context.Background())
		a.fCancel = cancel
		a.plat.OpenFileHandles(ctx, platform.OpenOptions{Parent: a.win}, func(_ []platform.FileHandle, err error) {
			fmt.Printf("SMOKE_F_CONCURRENT_FIRST err=%v\n", err)
		})
		a.plat.OpenFileHandles(context.Background(), platform.OpenOptions{Parent: a.win}, func(_ []platform.FileHandle, err error) {
			fmt.Printf("SMOKE_F_CONCURRENT_SECOND err=%v\n", err)
		})
	case "f6":
		a.visAtResumeArm = len(a.visEvents)
		a.win.Hide()
		fmt.Printf("SMOKE_F_HIDDEN occluded=%t frames=%d\n", a.occ.Occluded(), a.frameCount)
	case "f7":
		a.win.Activate()
		fmt.Printf("SMOKE_F_ACTIVATED occluded=%t frames=%d\n", a.occ.Occluded(), a.frameCount)
	case "f8":
		a.handleSessionFOpenMultiple(true, nil)
	case "f9":
		keptOK := false
		if a.fKeptHandle != nil {
			r, err := a.fKeptHandle.OpenRead()
			if err == nil {
				n, _, rErr := hashReader(r)
				keptOK = rErr == nil && n > 0
			}
		}
		fmt.Printf("SMOKE_F_STATUS occluded=%t frames=%d keptOK=%t live=%d\n",
			a.occ.Occluded(), a.frameCount, keptOK, a.plat.LiveJSFuncs())
	case "f10":
		a.visAtResumeArm = len(a.visEvents)
		a.win.RequestFrame()
		fmt.Printf("SMOKE_F_REQ_FRAME occluded=%t frames=%d\n", a.occ.Occluded(), a.frameCount)
	case "f11":
		a.plat.SaveFileHandle(context.Background(), platform.SaveOptions{
			Name:            "quota-over.bin",
			AllowedSuffixes: []string{".bin"},
		}, func(fh platform.FileHandle, err error) {
			if err != nil || fh == nil {
				fmt.Printf("SMOKE_F_QUOTA_ERR openErr=%v\n", err)
				return
			}
			defer fh.Close()
			w, wErr := fh.OpenWrite()
			if wErr != nil {
				fmt.Printf("SMOKE_F_QUOTA_ERR openWriteErr=%v\n", wErr)
				return
			}
			chunk := make([]byte, 256<<10)
			written := 0
			var writeErr error
			for range 513 {
				n, err := w.Write(chunk)
				written += n
				if err != nil {
					writeErr = err
					break
				}
			}
			closeErr := w.Close()
			fmt.Printf("SMOKE_F_QUOTA_ERR writeErr=%v closeErr=%v written=%d\n", writeErr, closeErr, written)
		})
	case "f12":
		if a.fKeptHandle != nil {
			_ = a.fKeptHandle.Close()
			a.fKeptHandle = nil
		}
		if a.fCancel != nil {
			a.fCancel()
			a.fCancel = nil
		}
		fmt.Println("SMOKE_F_KEPT_CLOSED")
	case "b":
		a.handleSessionFOpenMultiple(false, []string{".foo-bar", ".txt"})
	case "r":
		a.handleSessionFSave("empty.txt", 0, []string{".txt"})
	case "s":
		a.handleSessionFSave("inactive-save.bin", 4<<10, []string{".bin"})
	case "q":
		if a.fCancel != nil {
			a.fCancel()
			a.fCancel = nil
			fmt.Println("SMOKE_F_CANCEL_SENT")
		}
	}
}

func (a *smokeApp) handleSessionEKey(key string) {
	switch key {
	case "f1":
		a.win.SetTextInput(&platform.TextInput{Session: 31, ID: "eField", X: 20, Y: 20, W: 240, H: 36, CaretX: 40, CaretY: 26, CaretH: 20})
		fmt.Println("SMOKE_E_FIELD id=eField")
	case "f2":
		a.win.SetTextInput(&platform.TextInput{Session: 32, ID: "eSecure", X: 20, Y: 80, W: 240, H: 36, CaretX: 40, CaretY: 86, CaretH: 20, Secure: true, Text: "pw"})
		fmt.Println("SMOKE_E_FIELD id=eSecure")
	case "f3":
		a.win.SetTextInput(nil)
		fmt.Println("SMOKE_E_FIELD id=none")
	case "f4":
		err := a.plat.WriteClipboardData(platform.ClipboardData{
			Text:   "smoke-4fmt",
			HTML:   "<b>smoke</b>",
			Image:  newSmokePendingImage(true, smokePNG),
			Custom: map[string][]byte{"application/x-ambi-smoke": {1, 2, 3}},
		})
		fmt.Printf("SMOKE_E_WRITE_4FMT err=%v\n", err)
	case "f5":
		pending := newSmokePendingImage(false, smokePNG)
		err := a.plat.WriteClipboardData(platform.ClipboardData{
			Text:  "smoke-pland",
			Image: pending,
		})
		fmt.Printf("SMOKE_E_WRITE_PLAND err=%v\n", err)
		go func() {
			time.Sleep(40 * time.Millisecond)
			pending.Finish()
		}()
	case "f6":
		want := platform.ClipboardText | platform.ClipboardHTML | platform.ClipboardImage | platform.ClipboardCustom
		a.plat.ReadClipboardData(want, func(d platform.ClipboardData, err error) {
			fmt.Printf("SMOKE_E_READ text=%q html=%q imgType=%q imgLen=%d customLen=%d err=%v\n",
				d.Text, d.HTML, d.ImageType, len(d.ImageBytes), len(d.Custom["application/x-ambi-smoke"]), err)
		})
	case "f7":
		err := a.plat.ClearClipboard()
		fmt.Printf("SMOKE_E_CLEAR err=%v\n", err)
	case "f8":
		txt, ok := a.plat.ReadClipboard()
		fmt.Printf("SMOKE_E_STATUS owns=%t fmt=%d text=%q ok=%t\n",
			a.plat.OwnsClipboard(), a.plat.ClipboardFormats(), txt, ok)
	case "f9":
		err := a.plat.WriteClipboardText("smoke-text-only")
		fmt.Printf("SMOKE_E_WRITE_TEXT err=%v\n", err)
	}
}

func (a *smokeApp) Text(s string) {
	if len(s) > 200 {
		fmt.Printf("SMOKE_TEXT_LONG bytes=%d validUTF8=%t\n", len(s), utf8.ValidString(s))
		return
	}
	fmt.Printf("SMOKE_TEXT text=%q bytes=%d\n", s, len(s))
}

func (a *smokeApp) Preedit(e platform.PreeditEvent) {
	fmt.Printf("SMOKE_PREEDIT text=%q caret=%d\n", e.Text, e.SelEnd)
	if a.stage == stageSessionG2 && a.g2Mode == "single" && e.Text == "nihao" && !a.g2DeferBump {
		a.g2DeferBump = true
		a.g2FieldVal = "Updated"
		a.publishSessionG2Tree()
		fmt.Println("SMOKE_G2_DEFERRED_PATCH value=\"Updated\"")
	}
}
func (a *smokeApp) IMECommit(e platform.IMECommitEvent) {
	if e.Text != "" {
		a.Text(e.Text)
	}
	if e.HasNextPreedit {
		a.Preedit(e.NextPreedit)
	}
}
func (a *smokeApp) ReplaceText(int, int, string) {}
func (a *smokeApp) SelectText(int, int)          {}
func (a *smokeApp) TextState() (platform.TextState, bool) {
	return platform.TextState{}, false
}
func (a *smokeApp) TextRect(int, int) (float32, float32, float32, float32, bool) {
	return 0, 0, 0, 0, false
}
func (a *smokeApp) TextIndexAt(float32, float32) int { return -1 }

func (a *smokeApp) FocusChanged(focused bool) {
	a.focusEvents = append(a.focusEvents, focused)
	fmt.Printf("SMOKE_FOCUS focused=%t count=%d\n", focused, len(a.focusEvents))
}

func (a *smokeApp) VisibilityChanged(visible bool) {
	a.visEvents = append(a.visEvents, visible)
	fmt.Printf("SMOKE_VIS visible=%t count=%d\n", visible, len(a.visEvents))
}

func (a *smokeApp) CloseRequested() bool {
	a.closeReqCnt++
	fmt.Printf("SMOKE_CLOSE_REQUESTED count=%d\n", a.closeReqCnt)
	return true
}
func (a *smokeApp) Closed() { fmt.Println("SMOKE_WIN_CLOSED") }
func (a *smokeApp) AXAction(id, action string) {
	if a.stage == stageSessionG1 && id == "g-btn" && (action == "toggle" || action == "press") {
		a.gPressed = !a.gPressed
		a.publishSessionG1Tree(0)
	}
	fmt.Printf("SMOKE_G1_ACTION id=%s action=%s\n", id, action)
}
func (a *smokeApp) HostEvent(id string, ev any) {
	if a.stage != stageSessionJ {
		return
	}
	wv, ok := ev.(platform.WebViewEvent)
	if !ok {
		return
	}
	switch wv.Kind {
	case platform.WebViewEventLoad:
		fmt.Printf("SMOKE_J_EVENT kind=load id=%s url=%q err=%v\n", id, wv.URL, wv.Err)
	case platform.WebViewEventMessage:
		fmt.Printf("SMOKE_J_EVENT kind=msg id=%s origin=%q data=%q\n", id, wv.Origin, wv.Data)
		switch wv.Data {
		case "cmd:hide":
			a.win.SyncHosts([]platform.HostSpec{
				{
					ID:   "wv1",
					Kind: platform.HostWebView,
					Rect: platform.Rect{X: 20, Y: 40, W: 260, H: 140},
					Clip: platform.Rect{X: 20, Y: 40, W: 220, H: 120},
					Mode: platform.HostHidden,
				},
			})
			fmt.Println("SMOKE_J_CMD_HIDE_DONE")
		case "cmd:modal":
			a.jModalOpen = true
			a.publishSessionJTree()
			fmt.Println("SMOKE_J_CMD_MODAL_DONE")
		}
	case platform.WebViewEventFocusIn:
		fmt.Printf("SMOKE_J_EVENT kind=focusin id=%s\n", id)
	case platform.WebViewEventFocusOut:
		fmt.Printf("SMOKE_J_EVENT kind=focusout id=%s delta=%d\n", id, wv.Delta)
	default:
	}
}

func main() {
	p := platweb.New()
	app := &smokeApp{plat: p}

	err := p.Run(func() {
		w, err := p.NewWindow(platform.WindowOptions{
			Title:  "Ambi Smoke Hidden",
			Hidden: true,
		}, app)
		if err != nil {
			app.fail(fmt.Sprintf("NewWindow failed: %v", err))
			return
		}
		app.win = w
		bs, ok := w.(platform.BufferSizer)
		if !ok {
			app.fail("window does not implement platform.BufferSizer")
			return
		}
		occ, ok := w.(platform.Occlusion)
		if !ok {
			app.fail("window does not implement platform.Occlusion")
			return
		}
		app.bufSizer = bs
		app.occ = occ
		if len(app.focusEvents) != 0 {
			app.fail("FocusChanged fired synchronously before NewWindow returned")
			return
		}

		lw, lh, scale := w.Size()
		if int(lw) == 641 {
			fmt.Println("SMOKE_SESSION_B_START")
			p.ShowFatalMessage("Fatal Smoke Title", "Fatal body <escaped>")
			return
		}
		if int(lw) == 643 {
			app.stage = stageSessionC
			w.Activate()
			w.SetTitle("Ambi Smoke Session C")
			fmt.Printf("SMOKE_SESSION_C_READY w=%.0f h=%.0f scale=%.2f measureInputTime=%t\n",
				lw, lh, scale, platform.MeasureInputTime)
			return
		}
		if int(lw) == 645 {
			app.stage = stageSessionD
			w.Activate()
			w.SetTitle("Ambi Smoke Session D IME")
			w.SetTextInput(&platform.TextInput{
				Session: 1, ID: "fieldA", X: 20, Y: 20, W: 240, H: 36, CaretX: 40, CaretY: 26, CaretH: 20,
			})
			fmt.Printf("SMOKE_SESSION_D_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 649 {
			app.stage = stageSessionE
			w.Activate()
			w.SetTitle("Ambi Smoke Session E 2A-2a")
			sp := p.SystemPreferences()
			loc := p.SystemLocale()
			dp := p.DatePreferences()
			np := p.NumberPreferences()
			disps := p.Displays()
			dispID, dispScale, dispHeadroom, dispNits := "", float32(0), float32(0), float32(-1)
			if len(disps) > 0 {
				dispID = disps[0].ID
				dispScale = disps[0].Scale
				dispHeadroom = disps[0].HDRHeadroom
				dispNits = disps[0].SDRWhiteNits
			}
			winDispID := ""
			if wd, ok := w.(platform.WindowDisplay); ok {
				winDispID = wd.DisplayID()
			}
			p.WatchAppearance(func() {
				fmt.Printf("SMOKE_E_APPEAR dark=%t motion=%d\n", p.DarkAppearance(), p.MotionMode(false))
			})
			p.WatchSystemPreferences(func() {
				cur := p.SystemPreferences()
				fmt.Printf("SMOKE_E_PREFS dark=%t motion=%d hc=%t fc=%t rt=%t scale=%.2f\n",
					cur.Dark, cur.MotionMode, cur.HighContrast, cur.ForcedColors, cur.ReducedTransparency, cur.TextScale)
			})
			p.WatchLocale(func() {
				cur := p.SystemLocale()
				fmt.Printf("SMOKE_E_LOCALE reg=%q langs=%d\n", cur.RegionalFormat, len(cur.Languages))
			})
			p.WatchDisplays(func() {
				cur := p.Displays()
				if len(cur) > 0 {
					d := cur[0]
					fmt.Printf("SMOKE_E_DISPLAY id=%q name=%q primary=%t hasBounds=%t hasWork=%t bw=%.0f bh=%.0f scale=%.2f gamut=%d hdr=%t headroom=%.1f nits=%.1f\n",
						d.ID, d.Name, d.Primary, d.HasBounds, d.HasWorkArea, d.Bounds.W, d.Bounds.H, d.Scale, d.ColorGamut, d.HDR, d.HDRHeadroom, d.SDRWhiteNits)
				}
			})
			fmt.Printf("SMOKE_SESSION_E_READY scale=%.2f blink=%v dbl=%v drag=%.1f fka=%t hasFka=%t reg=%q langs=%d hc=%d dec=%q dispID=%q winDispID=%q dispCount=%d dispScale=%.2f dispHeadroom=%.1f dispNits=%.1f\n",
				sp.TextScale, sp.CaretBlinkInterval, sp.DoubleClickInterval, sp.DragThreshold,
				sp.FullKeyboardAccess, sp.HasFullKeyboard, loc.RegionalFormat, len(loc.Languages),
				dp.HourCycle, np.DecimalSeparator, dispID, winDispID, len(disps), dispScale, dispHeadroom, dispNits)
			return
		}
		if int(lw) == 651 {
			app.stage = stageSessionF
			w.Activate()
			w.SetTitle("Ambi Smoke Session F 2A-2b")
			fmt.Printf("SMOKE_SESSION_F_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 657 {
			app.stage = stageSessionG1
			app.gSliderVal = "42"
			w.Activate()
			w.SetTitle("Ambi Smoke Session G-1 ARIA")
			fmt.Printf("SMOKE_SESSION_G1_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 659 {
			app.stage = stageSessionG2
			app.g2FieldVal = "hello"
			app.g2SliderVal = "25"
			w.Activate()
			w.SetTitle("Ambi Smoke Session G-2 Bridge")
			fmt.Printf("SMOKE_SESSION_G2_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 663 {
			app.stage = stageSessionI
			p.SetAgentSessionHandler(app.handleSessionIAgent)
			w.Activate()
			w.SetTitle("Ambi Smoke Session I Agent")
			fmt.Printf("SMOKE_SESSION_I_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 665 {
			app.stage = stageSessionJ
			w.Activate()
			w.SetTitle("Ambi Smoke Session J HostWebView")
			if err := app.checkSessionJUnsupported(); err != nil {
				app.fail(err.Error())
				return
			}
			fmt.Printf("SMOKE_SESSION_J_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 667 {
			app.stage = stageSessionK
			w.Activate()
			w.SetTitle("Ambi Smoke Session K OpenURL")
			fmt.Printf("SMOKE_SESSION_K_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			return
		}
		if int(lw) == 661 {
			app.stage = stageSessionH
			w.Activate()
			w.SetTitle("Ambi Smoke Session H 5B-2")
			fmt.Printf("SMOKE_SESSION_H_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
			go func() {
				dev, openErr := browser.Open(context.Background())
				p.Post(func() {
					if openErr != nil {
						app.fail(fmt.Sprintf("browser.Open failed: %v", openErr))
						return
					}
					app.dev = dev
					info := dev.AdapterInfo()
					backend := "webgpu"
					if strings.Contains(strings.ToLower(info.Description), "webgl") {
						backend = "webgl2"
					}
					surf, surfErr := dev.CreateSurface(w.Target())
					if surfErr != nil || surf == 0 {
						app.fail(fmt.Sprintf("CreateSurface failed: surf=%d err=%v", surf, surfErr))
						return
					}
					app.surf = surf
					caps := dev.SurfaceCapabilities(app.surf)
					if len(caps.Formats) == 0 {
						app.fail("SurfaceCapabilities returned no formats")
						return
					}
					app.sFmt = caps.Formats[0]
					if err := app.renderColor(0.2, 0.5, 0.8); err != nil {
						app.fail(err.Error())
						return
					}
					fmt.Printf("SMOKE_5B2_GPU_READY backend=%s name=%q driver=%q desc=%q\n",
						backend, info.Name, info.Driver, info.Description)
				})
			}()
			return
		}

		if err := checkSessionAContracts(p, w, app, lw, lh, scale); err != nil {
			app.fail(err.Error())
			return
		}

		app.plat.WatchAppearance(func() {
			fmt.Printf("SMOKE_PHASE appearance dark=%t motion=%d\n",
				p.DarkAppearance(), p.MotionMode(false))
			if app.stage == stageWaitAppearance {
				app.stage = stageInput1B2
				fmt.Printf("SMOKE_PHASE input_1b2_ready measureInputTime=%t\n", platform.MeasureInputTime)
			}
		})

		go func() {
			// Avoid context.WithTimeout here: Go 1.27 runtime/lock_js.go:beforeIdle
			// does not call clearIdleTimeout() when pollUntil drops back to 0 after
			// Cancel(), leaving a stale host setTimeout until the original deadline.
			// Outer Playwright wait_for_marker enforces the open timeout.
			dev, openErr := browser.Open(context.Background())
			p.Post(func() {
				if openErr != nil {
					app.fail(fmt.Sprintf("browser.Open failed: %v", openErr))
					return
				}
				app.dev = dev
				info := dev.AdapterInfo()
				fmt.Printf("SMOKE_ADAPTER name=%q desc=%q driver=%q software=%t maxTex=%d\n",
					info.Name, info.Description, info.Driver, info.Software, info.MaxTextureDimension2D)
				if int(lh) != 481 {
					if info.Software {
						app.fail("adapter reports Software=true")
						return
					}
					lower := strings.ToLower(info.Name + " " + info.Description)
					for _, tok := range []string{"swiftshader", "llvmpipe", "basic render"} {
						if strings.Contains(lower, tok) {
							app.fail(fmt.Sprintf("software adapter token %q detected", tok))
							return
						}
					}
				}
				surf, surfErr := dev.CreateSurface(w.Target())
				if surfErr != nil || surf == 0 {
					app.fail(fmt.Sprintf("CreateSurface failed: surf=%d err=%v", surf, surfErr))
					return
				}
				app.surf = surf
				caps := dev.SurfaceCapabilities(app.surf)
				if len(caps.Formats) == 0 {
					app.fail("SurfaceCapabilities returned no formats")
					return
				}
				app.sFmt = caps.Formats[0]
				pw, ph := app.bufSizer.BufferSize()
				app.stage = stageWaitActivate
				fmt.Printf("SMOKE_PHASE hidden_created w=%.0f h=%.0f scale=%.2f physW=%d physH=%d\n",
					lw, lh, scale, pw, ph)
			})
		}()
	})
	if err != nil {
		fmt.Printf("SMOKE_FAIL Run returned error: %v\n", err)
		os.Exit(1)
	}

	if app.lastError != "" {
		os.Exit(1)
	}

	platLive := p.LiveJSFuncs()
	gpuLive := 0
	if app.dev != nil {
		gpuLive = app.dev.LiveJSFuncs()
	}
	if platLive != 0 || gpuLive != 0 {
		fmt.Printf("SMOKE_FAIL live_js_funcs platform=%d gpu=%d\n", platLive, gpuLive)
		os.Exit(1)
	}

	if app.closeReqCnt != 0 {
		fmt.Printf("SMOKE_FAIL CloseRequested invoked %d times, want 0\n", app.closeReqCnt)
		os.Exit(1)
	}
	if app.stage == stageWaitOpen {
		fmt.Printf("SMOKE_SESSION_B_FATAL live_js_funcs=%d\n", platLive)
		time.Sleep(25 * time.Millisecond)
		fmt.Println("SMOKE_SESSION_B_DONE")
		return
	}
	if app.dev == nil {
		fmt.Printf("SMOKE_C_OK platform_live_js_funcs=%d\n", platLive)
		return
	}

	fmt.Printf("SMOKE_OK platform_live_js_funcs=%d gpu_live_js_funcs=%d\n", platLive, gpuLive)
	// Confirm Go timers keep resuming cleanly after host.dispose() until process exit.
	time.Sleep(15 * time.Millisecond)
	fmt.Println("SMOKE_EXIT_AFTER_TIMER_OK")
}

func checkSessionAContracts(p *platweb.Platform, w platform.Window, app *smokeApp, lw, lh, scale float32) error {
	if _, err := p.NewWindow(platform.WindowOptions{}, app); !errors.Is(err, platform.ErrUnsupported) {
		return fmt.Errorf("second active NewWindow returned %w, want ErrUnsupported", err)
	}
	w.SetCursor(platform.CursorPointer)
	if txt, ok := p.ReadClipboard(); txt != "" || ok {
		return fmt.Errorf("ReadClipboard = (%q, %t), want (\"\", false)", txt, ok)
	}
	if w.PublishesAccessibility() {
		return errors.New("PublishesAccessibility must be false in web-platform-smoke")
	}
	if err := w.HostCommand("x", nil); !errors.Is(err, platform.ErrUnsupported) {
		return fmt.Errorf("HostCommand returned %w, want ErrUnsupported", err)
	}
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	var order []int
	p.Post(func() { order = append(order, 1) })
	p.Post(func() {
		order = append(order, 2)
		if len(order) != 2 || order[0] != 1 || order[1] != 2 {
			app.fail(fmt.Sprintf("Post FIFO order violated: %v", order))
		}
	})
	p.OpenFiles(context.Background(), platform.OpenOptions{}, func(paths []string, err error) {
		if paths != nil || !errors.Is(err, platform.ErrUnsupported) {
			app.fail(fmt.Sprintf("OpenFiles unexpected: %v, %v", paths, err))
		}
	})
	p.SaveFile(canceledCtx, platform.SaveOptions{}, func(path string, err error) {
		if path != "" || !errors.Is(err, platform.ErrCanceled) {
			app.fail(fmt.Sprintf("SaveFile canceled unexpected: %q, %v", path, err))
		}
	})
	fmt.Printf("SMOKE_CONTRACTS_OK init=%.0fx%.0f@%.2f motion_forced=%d\n",
		lw, lh, scale, p.MotionMode(true))
	return nil
}
