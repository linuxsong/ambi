//go:build js && wasm

// Command web-platform-smoke exercises internal/platform/web together with
// internal/gpu/browser inside real browsers via Module Worker and OffscreenCanvas.
//
// It intentionally avoids importing syscall/js; Playwright drives transitions
// via real browser viewport, DPR, focus, visibility, media preference, and
// pointer/wheel/keyboard events.
//
// Four session modes selected by initial viewport width (ADR-084 stage 2A-1):
//   - Default (e.g. 640x480): Session A (WebGPU + 1B-1 + stageInput1B2 + idle + Quit).
//   - Width == 641: Session B (ShowFatalMessage + clean exit).
//   - Width == 643: Session C (no-WebGPU pure input smoke for Firefox/WebKit).
//   - Width == 645: Session D (stateless TextBridge IME, FocusArbiter, Secure, and 60 KiB cap).
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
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
	stageDone
)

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
			a.win.SetTextInput(&platform.TextInput{ID: "fieldA", X: 20, Y: 20, W: 240, H: 36, CaretX: 40, CaretY: 26, CaretH: 20})
			fmt.Println("SMOKE_D_FIELD id=fieldA")
			return true
		case "f2":
			a.win.SetTextInput(&platform.TextInput{ID: "fieldB", X: 20, Y: 70, W: 240, H: 72, CaretX: 40, CaretY: 80, CaretH: 20, Multiline: true})
			fmt.Println("SMOKE_D_FIELD id=fieldB")
			return true
		case "f3":
			a.win.SetTextInput(&platform.TextInput{ID: "secure", X: 20, Y: 160, W: 240, H: 36, CaretX: 40, CaretY: 166, CaretH: 20, Secure: true, Text: "pw-secret"})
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
	return false
}

func (a *smokeApp) Text(s string) {
	if len(s) > 200 {
		fmt.Printf("SMOKE_TEXT_LONG bytes=%d validUTF8=%t\n", len(s), utf8.ValidString(s))
		return
	}
	fmt.Printf("SMOKE_TEXT text=%q bytes=%d\n", s, len(s))
}

func (a *smokeApp) Preedit(s string, caret int) {
	fmt.Printf("SMOKE_PREEDIT text=%q caret=%d\n", s, caret)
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
func (a *smokeApp) Closed()                 { fmt.Println("SMOKE_WIN_CLOSED") }
func (a *smokeApp) AXAction(string, string) {}
func (a *smokeApp) HostEvent(string, any)   {}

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
				ID: "fieldA", X: 20, Y: 20, W: 240, H: 36, CaretX: 40, CaretY: 26, CaretH: 20,
			})
			fmt.Printf("SMOKE_SESSION_D_READY w=%.0f h=%.0f scale=%.2f\n", lw, lh, scale)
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
	if w.CommitsCompositionOnBlur() {
		return errors.New("CommitsCompositionOnBlur must be false in web-platform-smoke")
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
