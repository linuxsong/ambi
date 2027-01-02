package core

import (
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type fakeWatchdogTimer struct {
	mu      sync.Mutex
	cb      func()
	stopped bool
	resets  int
	delay   time.Duration
}

func (t *fakeWatchdogTimer) Stop() bool {
	t.mu.Lock()
	wasActive := !t.stopped
	t.stopped = true
	t.mu.Unlock()
	return wasActive
}

func (t *fakeWatchdogTimer) Reset(d time.Duration) bool {
	t.mu.Lock()
	wasActive := !t.stopped
	t.stopped = false
	t.delay = d
	t.resets++
	t.mu.Unlock()
	return wasActive
}

func (t *fakeWatchdogTimer) fire() {
	t.mu.Lock()
	stopped := t.stopped
	cb := t.cb
	t.mu.Unlock()
	if !stopped && cb != nil {
		cb()
	}
}

func TestRenderWatchdogReusesSingleTimerAndReportsStallOnce(t *testing.T) {
	w := newRenderWatchdog()
	var created int
	var ft *fakeWatchdogTimer
	w.afterFunc = func(d time.Duration, fn func()) watchdogTimer {
		created++
		ft = &fakeWatchdogTimer{cb: fn, delay: d}
		return ft
	}

	var curStage gpu.CallStage
	var curElapsed time.Duration
	var curSeq uint64
	w.snapshotFn = func() (gpu.CallStage, time.Duration, uint64) {
		return curStage, curElapsed, curSeq
	}

	var warns int
	var lastDriver, lastMode string
	var lastWinID uint64
	w.warnFn = func(_ gpu.CallStage, _ time.Duration, winID uint64, driver, presentMode string) {
		warns++
		lastWinID = winID
		lastDriver = driver
		lastMode = presentMode
	}

	driver := formatAdapterDriver(webgpu.AdapterInfo{
		Backend: webgpu.BackendMetal,
		Name:    "Apple M5",
		Driver:  "Metal 4",
	})
	if driver != "Metal / Apple M5 / Metal 4" {
		t.Fatalf("formatAdapterDriver = %q", driver)
	}
	if empty := formatAdapterDriver(webgpu.AdapterInfo{}); empty != "unknown" {
		t.Fatalf("empty formatAdapterDriver = %q, want unknown", empty)
	}
	w.setBackendMeta(driver, "FIFO")

	// 100 fast busy/idle frames must allocate exactly one reusable timer and emit 0 warnings.
	for i := range 100 {
		w.markBusy(uint64(i + 1))
		w.markIdle()
	}
	if created != 1 {
		t.Fatalf("watchdog timer creations = %d after 100 frames, want 1", created)
	}
	if warns != 0 {
		t.Fatalf("watchdog warns = %d after idle frames, want 0", warns)
	}

	// Simulate an active blocking call below threshold, then crossing 1s threshold.
	w.markBusy(42)
	curStage, curElapsed, curSeq = gpu.CallAcquire, 400*time.Millisecond, 7
	ft.fire()
	if warns != 0 {
		t.Fatalf("premature warn at 400ms: warns=%d", warns)
	}
	curElapsed = time.Second + 10*time.Millisecond
	ft.fire()
	ft.fire() // Same seq must only warn once.
	if warns != 1 || lastWinID != 42 || lastDriver != driver || lastMode != "FIFO" {
		t.Fatalf("stall warning mismatch: warns=%d win=%d driver=%q mode=%q", warns, lastWinID, lastDriver, lastMode)
	}

	// New stalled sequence warns once again.
	curSeq = 8
	ft.fire()
	if warns != 2 {
		t.Fatalf("second stall sequence warns = %d, want 2", warns)
	}

	w.stop()
	w.markBusy(99) // Stopped watchdog ignores subsequent markBusy.
	if created != 1 {
		t.Fatalf("stopped watchdog created another timer: %d", created)
	}
}

func TestChanSignalManualResetSemantics(t *testing.T) {
	sig := newChanSignal()
	if sig.WaitOnUIThread(0) {
		t.Fatal("unsignaled chanSignal returned true for zero timeout")
	}
	if sig.WaitOnUIThread(time.Millisecond) {
		t.Fatal("unsignaled chanSignal timed out as true")
	}

	sig.Signal()
	if !sig.WaitOnUIThread(0) {
		t.Fatal("signaled chanSignal must wake immediately")
	}
	// Manual-reset stays signaled until Reset.
	if !sig.WaitOnUIThread(0) {
		t.Fatal("manual-reset chanSignal did not stay signaled")
	}
	sig.Reset()
	if sig.WaitOnUIThread(0) {
		t.Fatal("reset chanSignal must not wake before next Signal")
	}

	done := make(chan bool, 1)
	go func() {
		time.Sleep(2 * time.Millisecond)
		sig.Signal()
		done <- true
	}()
	if !sig.WaitOnUIThread(time.Second) {
		t.Fatal("chanSignal did not wake on concurrent Signal")
	}
	<-done

	sig.Reset()
	sig.Close()
	if !sig.WaitOnUIThread(0) {
		t.Fatal("closed chanSignal must wake waiters immediately")
	}
	sig.Close()
}

type screenshotFakeGPUBackend struct {
	*fakeGPUBackend
	renderImgFn func(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error)
}

func (b *screenshotFakeGPUBackend) renderImage(sc *scene.Scene, raster scene.GlyphRasterizer) (*image.RGBA, error) {
	if b.renderImgFn != nil {
		return b.renderImgFn(sc, raster)
	}
	return image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height)), nil
}

func TestInlineRenderRealWindowScreenshot(t *testing.T) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &screenshotFakeGPUBackend{fakeGPUBackend: &fakeGPUBackend{}}
	var renderedW, renderedH int
	gpuBE.renderImgFn = func(sc *scene.Scene, _ scene.GlyphRasterizer) (*image.RGBA, error) {
		renderedW, renderedH = sc.Width, sc.Height
		return image.NewRGBA(image.Rect(0, 0, sc.Width, sc.Height)), nil
	}

	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 90}, Div().Style(NewStyle().Width(160).Height(90).Build()))
		if werr != nil {
			return werr
		}
		// Before any frame is presented, screenshot returns AgentErrNotFound.
		var gotErr *corebridge.AgentError
		w.screenshotForAgent(false, func(_ *image.RGBA, aerr *corebridge.AgentError) {
			gotErr = aerr
		})
		if gotErr == nil || gotErr.Code != corebridge.AgentErrNotFound {
			t.Fatalf("before-frame screenshot err = %+v, want AgentErrNotFound", gotErr)
		}

		fw.h.Frame(platform.FrameInfo{})
		var gotImg *image.RGBA
		gotErr = nil
		w.screenshotForAgent(false, func(img *image.RGBA, aerr *corebridge.AgentError) {
			gotImg = img
			gotErr = aerr
		})
		if gotErr != nil || gotImg == nil {
			t.Fatalf("inline real-window screenshot failed: img=%v err=%+v", gotImg, gotErr)
		}
		if renderedW != 160 || renderedH != 90 || gotImg.Bounds().Dx() != 160 || gotImg.Bounds().Dy() != 90 {
			t.Fatalf("screenshot dimensions = %dx%d (rendered %dx%d), want 160x90",
				gotImg.Bounds().Dx(), gotImg.Bounds().Dy(), renderedW, renderedH)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

func TestInlineRenderLazySurfaceCreationAndFailureHandling(t *testing.T) {
	t.Run("lazy_create_on_first_inline_frame", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			// Simulate post-fallback inline state: surface cleared, surfaceState == realSurfaceNone.
			w.host.releaseSurfaceWithDeferredDestroy()
			w.host.presentDirty = presentDirtySurfaceConfig | presentDirtyFrame
			fw.h.Frame(platform.FrameInfo{})
			if w.host.surface == nil || w.host.surfaceState != realSurfaceReady || w.host.presentedFrames != 1 {
				t.Fatalf("lazy inline surface creation failed: surf=%v state=%d presented=%d",
					w.host.surface, w.host.surfaceState, w.host.presentedFrames)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("lazy_create_unwrapped_error_triggers_fatal_dialog_and_quit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		gpuBE := &fakeGPUBackend{}
		var reportedErr error
		app := NewApp()
		app.OnError(func(err error) {
			reportedErr = err
		})
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w.host.releaseSurfaceWithDeferredDestroy()
			w.host.presentDirty = presentDirtySurfaceConfig | presentDirtyFrame
			gpuBE.newSurfErr = errors.New("unwrapped surface create failure")
			fw.h.Frame(platform.FrameInfo{})
			if reportedErr == nil || plat.fatalCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("unwrapped lazy create failure did not trigger fatal flow: err=%v fatal=%d quit=%d",
					reportedErr, plat.fatalCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("lazy_create_releases_surface_if_window_closes_during_newSurface", func(t *testing.T) {
		plat := newFakeRealPlatform()
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			w.host.releaseSurfaceWithDeferredDestroy()
			w.host.presentDirty = presentDirtySurfaceConfig | presentDirtyFrame
			gpuBE.configureSurf = func(*fakeRenderSurface) {
				fw.Close()
			}
			fw.h.Frame(platform.FrameInfo{})
			if len(gpuBE.surfaces) < 2 || gpuBE.surfaces[1].closeCnt != 1 {
				t.Fatalf("surface created during sync close was not released: surfaces=%d", len(gpuBE.surfaces))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

func TestFatalDialogGuardDelaysExternalAndConcurrentQuit(t *testing.T) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &fakeGPUBackend{}

	var quitInsideOnError int32
	var quitInsideDialog int32
	var appRef *App
	plat.onShowFatal = func(_, _ string) {
		var wg sync.WaitGroup
		wg.Go(func() {
			appRef.Quit()
		})
		wg.Wait()
		quitInsideDialog = plat.quitCalls.Load()
	}

	app := NewApp()
	appRef = app
	app.OnError(func(error) {
		app.Quit()
		quitInsideOnError = plat.quitCalls.Load()
	})

	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		h := a.host.Load()
		h.commitFatalEffect(renderEffect{
			kind: effectFatalGPUError,
			wh:   w.host,
			err:  webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("lost")),
		})
		_ = fw
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform returned unexpected error for fatal GPU error: %v", err)
	}
	if quitInsideOnError != 0 {
		t.Fatalf("plat.Quit called prematurely during OnError: %d", quitInsideOnError)
	}
	if quitInsideDialog != 0 {
		t.Fatalf("plat.Quit called prematurely during ShowFatalMessage: %d", quitInsideDialog)
	}
	if plat.fatalCnt != 1 || plat.quitCalls.Load() != 1 {
		t.Fatalf("fatal dialog/quit counts = %d/%d, want 1/1", plat.fatalCnt, plat.quitCalls.Load())
	}
}

func TestFatalEffectOnClosedWindowFallsBackToAppOnError(t *testing.T) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &fakeGPUBackend{}

	var gotErr error
	var appOnErrorCalls atomic.Int32
	app := NewApp()
	app.OnError(func(err error) {
		appOnErrorCalls.Add(1)
		gotErr = err
	})
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w1, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		_, werr = a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
		if werr != nil {
			return werr
		}
		h := a.host.Load()
		w1.Close()
		h.commitFatalEffect(renderEffect{
			kind: effectSurfaceCreateFailed,
			wh:   w1.host,
			err:  errors.New("surface create failed on closed window"),
		})
		return nil
	})
	if err == nil {
		t.Fatal("expected terminalStartupErr from effectSurfaceCreateFailed")
	}
	if appOnErrorCalls.Load() != 1 || gotErr == nil {
		t.Fatalf("App.OnError did not receive closed-window fatal error: calls=%d err=%v", appOnErrorCalls.Load(), gotErr)
	}
}

type quitHookPlatform struct {
	*fakeRealPlatform
	onQuit func()
}

func (p *quitHookPlatform) Quit() {
	if p.onQuit != nil {
		p.onQuit()
	}
	p.fakeRealPlatform.Quit()
}

func TestFatalOwnerLinearizesConcurrentQuitAndDeduplicatesMultipleFatals(t *testing.T) {
	t.Run("waits_for_in_flight_quit_and_blocks_subsequent_quits", func(t *testing.T) {
		base := newFakeRealPlatform()
		quitEntered := make(chan struct{})
		quitRelease := make(chan struct{})
		var quitDone atomic.Bool
		var firstQuitOnce sync.Once
		plat := &quitHookPlatform{
			fakeRealPlatform: base,
			onQuit: func() {
				firstQuitOnce.Do(func() {
					close(quitEntered)
					<-quitRelease
					quitDone.Store(true)
				})
			},
		}
		var dialogSawPriorQuitDone bool
		var appRef *App
		base.onShowFatal = func(_, _ string) {
			dialogSawPriorQuitDone = quitDone.Load()
			// Concurrent Quit during modal dialog must be ignored.
			var wg sync.WaitGroup
			wg.Go(func() {
				appRef.Quit()
			})
			wg.Wait()
		}

		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		appRef = app
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			// Start an ordinary App.Quit() that blocks inside plat.Quit() before fatal claims ownership.
			var wg sync.WaitGroup
			wg.Go(func() {
				a.Quit()
			})
			<-quitEntered

			// Release the in-flight Quit asynchronously once fatal is waiting on quitCond.
			go func() {
				deadline := time.Now().Add(time.Second)
				for time.Now().Before(deadline) {
					a.postMu.Lock()
					claimed := a.host.Load().fatalOwnerClaimed
					a.postMu.Unlock()
					if claimed {
						close(quitRelease)
						return
					}
					time.Sleep(time.Millisecond)
				}
			}()

			h := a.host.Load()
			h.commitFatalEffect(renderEffect{
				kind: effectFatalGPUError,
				wh:   w.host,
				err:  webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("lost-concurrent-quit")),
			})
			wg.Wait()
			// Any subsequent App.Quit() after fatal owner finished must still be suppressed.
			a.Quit()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if !dialogSawPriorQuitDone {
			t.Fatal("ShowFatalMessage started before in-flight ordinary plat.Quit() returned")
		}
		// Exactly 1 pre-fatal ordinary Quit + 1 fatal-owner Quit = 2 total (never 3+).
		if base.fatalCnt != 1 || base.quitCalls.Load() != 2 {
			t.Fatalf("fatal/quit counts = %d/%d, want 1/2", base.fatalCnt, base.quitCalls.Load())
		}
	})

	t.Run("multiple_fatal_effects_deliver_once_and_cancel_trailing_screenshots", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var onErrorCalls atomic.Int32
		app := NewApp()
		app.OnError(func(error) {
			onErrorCalls.Add(1)
		})
		var trailingShotCanceled atomic.Bool
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 120, Height: 80}, Div())
			if werr != nil {
				return werr
			}
			h := a.host.Load()
			h.pendingEffects = append(h.pendingEffects,
				renderEffect{
					kind: effectFatalGPUError,
					wh:   w.host,
					err:  webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("first-fatal")),
				},
				renderEffect{
					kind: effectFatalGPUError,
					wh:   w.host,
					err:  webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("second-fatal")),
				},
				renderEffect{
					kind: effectScreenshotDone,
					ticket: &pendingScreenshot{
						done: func(_ *image.RGBA, aerr *corebridge.AgentError) {
							if aerr != nil {
								trailingShotCanceled.Store(true)
							}
						},
					},
				},
			)
			h.drainPendingEffects()
			// Second direct commitFatalEffect / handleFatalGPUError call must be a no-op.
			h.commitFatalEffect(renderEffect{kind: effectFatalGPUError, wh: w.host, err: errors.New("third-fatal")})
			h.handleFatalGPUError(errors.New("fourth-fatal"))
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if onErrorCalls.Load() != 1 || plat.fatalCnt != 1 || plat.quitCalls.Load() != 1 {
			t.Fatalf("deduplicated fatal counts = onError:%d fatal:%d quit:%d, want 1/1/1",
				onErrorCalls.Load(), plat.fatalCnt, plat.quitCalls.Load())
		}
		if !trailingShotCanceled.Load() {
			t.Fatal("trailing screenshot effect after fatal was not canceled")
		}
	})
}

func BenchmarkInlineFrameHandoff(b *testing.B) {
	plat := newFakeRealPlatform()
	var fw *fakeRealWindow
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		return fw, nil
	}
	gpuBE := &fakeGPUBackend{}
	app := NewApp()
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		h := a.host.Load()
		sc := w.pipeline.render.workBuffer()
		sc.Reset(200, 120, scene.Color{})
		w.pipeline.render.swap()
		presented := w.pipeline.render.presentedScene()
		info := platform.FrameInfo{}

		// Warm up surface configuration once.
		w.host.presentDirty = presentDirtySurfaceConfig | presentDirtyFrame
		h.executor().submitFrame(h, w.host, presented, info)

		b.ReportAllocs()
		b.ResetTimer()
		for b.Loop() {
			w.host.presentDirty = presentDirtyFrame
			h.executor().submitFrame(h, w.host, presented, info)
		}
		b.StopTimer()
		return nil
	})
	if err != nil {
		b.Fatalf("runWithPlatform: %v", err)
	}
}
