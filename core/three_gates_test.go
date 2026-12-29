package core

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/corebridge"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type threeGatesAgentHook struct {
	onAdded   func(any)
	onRemoved func(any)
	onClosing func()
}

func (h *threeGatesAgentHook) OnWindowAdded(w any) {
	if h.onAdded != nil {
		h.onAdded(w)
	}
}

func (h *threeGatesAgentHook) OnWindowRemoved(w any) {
	if h.onRemoved != nil {
		h.onRemoved(w)
	}
}

func (h *threeGatesAgentHook) OnResolveWaiters(any) {}

func (h *threeGatesAgentHook) OnAppClosing() {
	if h.onClosing != nil {
		h.onClosing()
	}
}

// TestZeroWindowSettleDefersWhileOpeningSecondWindow covers P1-1:
// closing w1 synchronously while w2 is opening must not tear down h.gpu mid-open,
// must preserve ReleaseAndQuit if w2 fails to open, and must reject OpenWindow
// during exclusive zeroWinSettling.
func TestZeroWindowSettleDefersWhileOpeningSecondWindow(t *testing.T) {
	t.Run("CloseW1DuringW2OpenSucceedsThenClosesCleanly", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var w1 *Window
		var fws []*fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			fws = append(fws, fw)
			if len(fws) == 2 && w1 != nil {
				// Close w1 synchronously before w2 calls h.gpu.newSurface(target).
				w1.Close()
			}
			return fw, nil
		}

		app := NewApp()
		var w2 *Window
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var werr error
			w1, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			w2, werr = a.OpenWindow(WindowOptions{Width: 240, Height: 160}, Div())
			if werr != nil {
				return werr
			}
			if gpuBE.closeCnt != 0 || plat.quitCalls.Load() != 0 {
				t.Fatalf("closing w1 while w2 opened prematurely settled: gpuClose=%d quit=%d",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			fws[1].h.Frame(platform.FrameInfo{})
			if w2.host.presentedFrames != 1 {
				t.Fatalf("w2 presentedFrames = %d, want 1", w2.host.presentedFrames)
			}
			// Now closing w2 must release GPU and trigger Quit.
			w2.Close()
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("closing w2 did not settle zero-window GPU/Quit: gpuClose=%d quit=%d",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("CloseW1DuringW2OpenFailurePreservesReleaseAndQuit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var w1 *Window
		wantOpenErr := errors.New("w2-open-failed")
		calls := 0
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			calls++
			if calls == 1 {
				return &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}, nil
			}
			// Close w1 synchronously (queues ReleaseAndQuit for gen 1), then fail w2 open (ReleaseOnly must not downgrade).
			w1.Close()
			return nil, wantOpenErr
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var werr error
			w1, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			_, err2 := a.OpenWindow(WindowOptions{Width: 240, Height: 160}, Div())
			if !errors.Is(err2, wantOpenErr) {
				t.Fatalf("w2 OpenWindow err = %v, want %v", err2, wantOpenErr)
			}
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("after w1 close + w2 fail: gpuClose=%d quit=%d, want 1/1",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("OpenWindowRejectedDuringZeroWinSettling", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var reopenErr error

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			a.SetQuitOnLastWindowClosed(false)
			w1, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.onClose = func() {
				_, reopenErr = a.OpenWindow(WindowOptions{Width: 100, Height: 100}, Div())
			}
			w1.Close()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if !errors.Is(reopenErr, errRealHostNotRunning) {
			t.Fatalf("reentrant OpenWindow during zeroWinSettling err = %v, want errRealHostNotRunning", reopenErr)
		}
	})

	t.Run("SameGenMonotonicUpgradeReleaseOnlyToReleaseAndQuit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w1, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			h := a.host.Load()
			// Hold a resource lease, request ReleaseOnly first, then upgrade same gen to ReleaseAndQuit.
			h.openingWinDepth++
			h.requestZeroWindowSettle(false, h.winOpenGen)
			w1.Close() // calls requestZeroWindowSettle(true, snapGen) on same gen -> upgrades to ReleaseAndQuit
			if gpuBE.closeCnt != 0 || plat.quitCalls.Load() != 0 {
				t.Fatalf("settled while lease held: gpuClose=%d quit=%d", gpuBE.closeCnt, plat.quitCalls.Load())
			}
			h.openingWinDepth--
			h.flushDeferredZeroWindowSettle()
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("upgraded settle mismatch: gpuClose=%d quit=%d, want 1/1", gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

// TestSurfaceLeaseOrderingPanicAndFFITrip verifies withSurfaceOp across:
// 1. synchronous Closed inside PreparePresent (no Configure, strict CompletePresent -> Surface.Close -> HoldRelease -> GPU.Close -> Quit),
// 2. synchronous Closed inside Configure (no Render, deferred surface/GPU teardown),
// 3. ordinary Go panic during Render with pendingSurfaceDestroy (releases surface + hold, skips GPU.Close/Quit, rethrows original panic),
// 4. ordinary Go panic inside Surface.Close (closeReturned==false, does not call releaseHold),
// 5. FFI trip inside deferred Surface.Close (closeReturned==true, still calls releaseHold, skips GPU.Close/Quit),
// 6. FFI trip before deferred Surface.Close unwind (skips Close, hold release, and GPU.Close).
func TestSurfaceLeaseOrderingPanicAndFFITrip(t *testing.T) {
	t.Run("SyncCloseInPreparePresentSkipsConfigureAndOrdersTeardown", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		var quitAtGPUClose int32
		gpuBE.onClose = func() {
			quitAtGPUClose = plat.quitCalls.Load()
		}
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			fw.preparePresentFn = func() platform.PresentationFrame {
				fw.h.Closed()
				return &fakePresFrame{id: 7}
			}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if w.host.nextSubID != 0 || w.host.presentedFrames != 0 {
				t.Fatalf("PreparePresent Closed advanced ids: subID=%d presented=%d",
					w.host.nextSubID, w.host.presentedFrames)
			}
			want := []string{"PreparePresent", "CompletePresent(false)", "Surface.Close", "DeferredDestroy.Release", "GPU.Close"}
			if !slices.Equal(order, want) {
				t.Fatalf("teardown order = %v, want %v", order, want)
			}
			if quitAtGPUClose != 0 || plat.quitCalls.Load() != 1 {
				t.Fatalf("Quit ordering mismatch: quitAtGPUClose=%d finalQuit=%d, want 0/1",
					quitAtGPUClose, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("SyncCloseInConfigureSkipsRenderAndDefersSurfaceDestroy", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.surfaces[0].onConfigure = func(int, int) error {
				fw.h.Closed()
				return nil
			}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if w.host.nextSubID != 0 || gpuBE.surfaces[0].renderCnt != 0 {
				t.Fatalf("Configure Closed still rendered: subID=%d renderCnt=%d",
					w.host.nextSubID, gpuBE.surfaces[0].renderCnt)
			}
			want := []string{"PreparePresent", "Configure", "CompletePresent(false)", "Surface.Close", "DeferredDestroy.Release", "GPU.Close"}
			if !slices.Equal(order, want) {
				t.Fatalf("Configure Closed order = %v, want %v", order, want)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("RenderGoPanicReleasesPendingSurfaceAndHoldWithoutGPUCloseOrQuit", func(t *testing.T) {
		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		var gotPanic any
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				fw.h.Closed()
				panic("render-go-boom")
			}
			order = nil
			func() {
				defer func() { gotPanic = recover() }()
				fw.h.Frame(platform.FrameInfo{})
			}()
			if gotPanic != "render-go-boom" {
				t.Fatalf("recovered panic = %#v, want render-go-boom", gotPanic)
			}
			want := []string{"PreparePresent", "Configure", "SetNextPresentation", "SetNextFrame", "Render", "CompletePresent(false)", "Surface.Close", "DeferredDestroy.Release"}
			if !slices.Equal(order, want) {
				t.Fatalf("panic unwind order = %v, want %v", order, want)
			}
			if fw.holdReleasedCnt != 1 || gpuBE.closeCnt != 0 || plat.quitCalls.Load() != 0 {
				t.Fatalf("panic unwind mismatch: holdRel=%d gpuClose=%d quit=%d, want 1/0/0",
					fw.holdReleasedCnt, gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("SurfaceCloseGoPanicSkipsHoldReleaseAndRethrows", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.surfaces[0].onClose = func() {
				panic("surface-close-go-boom")
			}
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				w.Close()
			}()
			if gotPanic != "surface-close-go-boom" {
				t.Fatalf("recovered = %#v, want surface-close-go-boom", gotPanic)
			}
			if fw.holdReleasedCnt != 0 {
				t.Fatalf("holdReleasedCnt = %d after Surface.Close panic, want 0", fw.holdReleasedCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("DeferredSurfaceCloseFFITripStillReleasesHoldAndSkipsGPUClose", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				fw.h.Closed()
				return nil
			}
			gpuBE.surfaces[0].onClose = func() {
				g.Catch("ffi-during-deferred-surface-close")
			}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if fw.holdReleasedCnt != 1 || gpuBE.closeCnt != 0 || plat.quitCalls.Load() != 0 {
				t.Fatalf("deferred Surface.Close FFI trip mismatch: holdRel=%d gpuClose=%d quit=%d, want 1/0/0",
					fw.holdReleasedCnt, gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("FFITripBeforeDeferredDestroySkipsCloseAndHoldRelease", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		var order []string
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{order: &order}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1, order: &order}
			return fakeRealWindowExtended{fw}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
				fw.h.Closed()
				g.Catch("ffi-after-closed-before-deferred-destroy")
				return nil
			}
			order = nil
			fw.h.Frame(platform.FrameInfo{})
			if gpuBE.surfaces[0].closeCnt != 0 || fw.holdReleasedCnt != 0 || gpuBE.closeCnt != 0 {
				t.Fatalf("FFI trip before deferred destroy leaked teardown: surfClose=%d holdRel=%d gpuClose=%d",
					gpuBE.surfaces[0].closeCnt, fw.holdReleasedCnt, gpuBE.closeCnt)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

// TestStoppingChUnblocksRunSyncAndBridgeRejectsClosing verifies:
// 1. waiting on RunSync from OnUnmount, OnClosed, and OnAppClosing returns errAppClosed immediately without deadlock,
// 2. all 6 bridge acceptance sites reject during appClosing,
// 3. draining external posts during transition to appClosing drops remaining items without requeuing.
func TestStoppingChUnblocksRunSyncAndBridgeRejectsClosing(t *testing.T) {
	waitRunSyncUnblocks := func(t *testing.T, app *App) {
		t.Helper()
		bridge := corebridge.AppBridge(app)
		errCh := make(chan error, 1)
		go func() {
			errCh <- bridge.RunSync(context.Background(), func() {
				t.Error("RunSync callback must not run after stoppingCh closed")
			})
		}()
		select {
		case err := <-errCh:
			if !errors.Is(err, errAppClosed) {
				t.Fatalf("RunSync during closing err = %v, want errAppClosed", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("RunSync deadlocked while waiting during appClosing")
		}
	}

	t.Run("RunSyncUnblocksInOnUnmountOnClosedOnAppClosingAndRejectsAll6Entries", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		bridge := corebridge.AppBridge(app)

		// Pre-park a background RunSync goroutine BEFORE shutdown starts so it blocks in select{<-done, <-stoppingCh}.
		var parkedRunSyncErrCh chan error
		var sawUnmount, sawClosed, sawAppClosing bool
		var win *Window

		hook := &threeGatesAgentHook{
			onClosing: func() {
				sawAppClosing = true
				waitRunSyncUnblocks(t, app)
			},
		}
		if _, err := bridge.AttachAgentHook(hook); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			root := Mount(func(*InitContext) *probeComp {
				return &probeComp{
					unmountFn: func() {
						sawUnmount = true
						waitRunSyncUnblocks(t, a)
						// Verify all 6 bridge acceptance entries reject during appClosing.
						if a.isAlive() {
							t.Error("isAlive() returned true during appClosing")
						}
						if a.postExternalWithDrop(func() {}, nil) {
							t.Error("postExternalWithDrop accepted during appClosing")
						}
						if a.postExternalForWindow(win, func() {}, nil) {
							t.Error("postExternalForWindow accepted during appClosing")
						}
						if a.postExternalCxForWindow(win, nil, 0, func(*Cx) {}) {
							t.Error("postExternalCxForWindow accepted during appClosing")
						}
						if a.postBackgroundDiagnostic(func() {}, nil) {
							t.Error("postBackgroundDiagnostic accepted during appClosing")
						}
						if _, herr := bridge.AttachAgentHook(&threeGatesAgentHook{}); !errors.Is(herr, errAppClosed) {
							t.Errorf("AttachAgentHook during appClosing err = %v, want errAppClosed", herr)
						}
					},
				}
			})
			var werr error
			win, werr = a.OpenWindow(WindowOptions{
				Width:  200,
				Height: 120,
				OnClosed: func() {
					sawClosed = true
					waitRunSyncUnblocks(t, a)
				},
			}, root)
			if werr != nil {
				return werr
			}
			// Render one frame so OnMount registers cleanup.
			plat.onNewWindow = nil
			win.pipeline.runFrame()

			// Enqueue a pending RunSync from a background goroutine while app is still alive,
			// without pumping the UI queue, so it sits in select{<-done, <-stoppingCh}.
			parkedRunSyncErrCh = make(chan error, 1)
			postedCh := make(chan struct{})
			go func() {
				// Signal once enqueued by racing with a small sync after Post; use direct RunSync.
				close(postedCh)
				parkedRunSyncErrCh <- bridge.RunSync(context.Background(), func() {
					t.Error("parked RunSync fn ran after shutdownSync")
				})
			}()
			<-postedCh
			// Wait until the RunSync item is enqueued in extPosts.queue before triggering Terminate.
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				a.postMu.Lock()
				qlen := len(a.extPosts.queue)
				a.postMu.Unlock()
				if qlen > 0 {
					break
				}
				time.Sleep(time.Millisecond)
			}

			// Trigger canonical safepoint Terminate -> shutdownSync -> enterAppClosingLocked closes stoppingCh!
			plat.getAppHandler().Terminate()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if !sawUnmount || !sawClosed || !sawAppClosing {
			t.Fatalf("callbacks missing: unmount=%v closed=%v appClosing=%v", sawUnmount, sawClosed, sawAppClosing)
		}
		select {
		case perr := <-parkedRunSyncErrCh:
			if !errors.Is(perr, errAppClosed) {
				t.Fatalf("parked RunSync err = %v, want errAppClosed", perr)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("parked RunSync deadlocked across shutdownSync")
		}
	})

	t.Run("DrainRemainingItemsDroppedNotRequeuedOnAppClosing", func(t *testing.T) {
		app := NewApp()
		var item2Ran, item2Dropped int
		app.postExternalWithDrop(func() {
			// Transition to appClosing mid-drain (without running finishCloseApp yet).
			app.postMu.Lock()
			app.enterAppClosingLocked()
			app.postMu.Unlock()
		}, nil)
		app.postExternalWithDrop(func() {
			item2Ran++
		}, func() {
			item2Dropped++
		})

		app.drainExternalPostsOnce()

		app.postMu.Lock()
		qlen := len(app.extPosts.queue)
		app.postMu.Unlock()
		if item2Ran != 0 || item2Dropped != 1 || qlen != 0 {
			t.Fatalf("mid-drain appClosing mismatch: ran=%d dropped=%d queueLen=%d, want 0/1/0",
				item2Ran, item2Dropped, qlen)
		}
		app.finishCloseApp(nil)
	})
}

type quitReenterPostMuPlatform struct {
	*fakeRealPlatform
	app       *App
	sawUnlock bool
	quitMu    sync.Mutex
}

func (p *quitReenterPostMuPlatform) Quit() {
	// Acquire a.postMu via currentPlatform() inside Quit() to prove setup-error
	// Quit() runs completely lock-free after requestDeferredTerminate().
	if p.app != nil && p.app.currentPlatform() != nil {
		p.quitMu.Lock()
		p.sawUnlock = true
		p.quitMu.Unlock()
	}
	p.fakeRealPlatform.Quit()
}

// TestSetupFailureLockFreeQuitAndMonotonicStopPhase verifies:
// 1. setup error calls requestDeferredTerminate() (unlocking postMu) before calling a.Quit(),
// 2. hostStopPhase stays in hostStopping (never reverts to hostRunning, never enters hostStopped) on mid-shutdown FFI trip,
// 3. finishCloseApp Step 2 FFI trip never sets appClosed and never closes closedCh.
func TestSetupFailureLockFreeQuitAndMonotonicStopPhase(t *testing.T) {
	t.Run("SetupErrorCallsQuitLockFree", func(t *testing.T) {
		base := newFakeRealPlatform()
		app := NewApp()
		plat := &quitReenterPostMuPlatform{fakeRealPlatform: base, app: app}
		gpuBE := &fakeGPUBackend{}
		wantErr := errors.New("setup-lockfree-fail")

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(*App) error {
			return wantErr
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("runWithPlatform err = %v, want %v", err, wantErr)
		}
		plat.quitMu.Lock()
		sawUnlock := plat.sawUnlock
		plat.quitMu.Unlock()
		if !sawUnlock {
			t.Fatal("Quit() did not observe unlocked postMu / live platform during setup failure")
		}
	})

	t.Run("ShutdownSyncFFITripStaysHostStoppingNeverHostStopped", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var hostRef *realAppHost
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			hostRef = a.host.Load()
			_, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			gpuBE.onClose = func() {
				g.Catch("ffi-during-shutdown-gpu-close")
			}
			plat.getAppHandler().Terminate()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if hostRef.stopPhase != hostStopping {
			t.Fatalf("stopPhase after mid-shutdown FFI trip = %v, want hostStopping (%v)", hostRef.stopPhase, hostStopping)
		}
		// App must remain in appClosing (never appClosed) and closedCh must remain open.
		app.postMu.Lock()
		life := app.lifeState
		app.postMu.Unlock()
		if life != appClosing {
			t.Fatalf("lifeState after mid-shutdown FFI trip = %v, want appClosing", life)
		}
		select {
		case <-app.closedCh:
			t.Fatal("closedCh closed despite mid-shutdown FFI trip")
		default:
		}
	})

	t.Run("FinishCloseAppStep2FFITripSkipsStep3ClosedCh", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		var secondHookRan bool
		if _, err := corebridge.AppBridge(app).AttachAgentHook(&threeGatesAgentHook{
			onClosing: func() {
				g.Catch("ffi-during-finish-close-step2")
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook 1: %v", err)
		}
		if _, err := corebridge.AppBridge(app).AttachAgentHook(&threeGatesAgentHook{
			onClosing: func() {
				secondHookRan = true
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook 2: %v", err)
		}

		app.finishCloseApp(nil)

		if secondHookRan {
			t.Fatal("second OnAppClosing hook ran after FFI trip in Step 2")
		}
		app.postMu.Lock()
		life := app.lifeState
		finalized := app.closingFinalized
		app.postMu.Unlock()
		if life != appClosing || !finalized {
			t.Fatalf("after Step 2 FFI trip: lifeState=%v closingFinalized=%v, want appClosing/true", life, finalized)
		}
		select {
		case <-app.closedCh:
			t.Fatal("closedCh closed despite Step 2 FFI trip")
		default:
		}
		select {
		case <-app.stoppingCh:
		default:
			t.Fatal("stoppingCh was not closed in Step 1")
		}
		// Idempotent re-entry must be a no-op because closingFinalized == true.
		app.finishCloseApp(nil)
	})
}
