package core

import (
	"context"
	"errors"
	"io"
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

// TestR1DeferredTerminateAndGPUFatalUnblockRunSyncAndRejectPost verifies P1-1:
// both requestDeferredTerminate and handleFatalGPUError reject new posts/RunSync
// under postMu and close stoppingCh while keeping lifeState == appAlive and closedCh open (D4671).
func TestR1DeferredTerminateAndGPUFatalUnblockRunSyncAndRejectPost(t *testing.T) {
	for _, tc := range []struct {
		name    string
		trigger func(h *realAppHost)
	}{
		{"DeferredTerminate", func(h *realAppHost) { h.requestDeferredTerminate() }},
		{"FatalGPUError", func(h *realAppHost) { h.handleFatalGPUError(errors.New("gpu-fatal-r1")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plat := newFakeRealPlatform()
			gpuBE := &fakeGPUBackend{}
			app := NewApp()
			bridge := corebridge.AppBridge(app)

			var parkedErrCh chan error
			var sawParkedErr error
			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
				if werr != nil {
					return werr
				}

				parkedErrCh = make(chan error, 1)
				go func() {
					parkedErrCh <- bridge.RunSync(context.Background(), func() {
						t.Error("parked RunSync ran after stop trigger")
					})
				}()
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

				h := a.host.Load()
				tc.trigger(h)

				// D4671: lifeState remains appAlive and closedCh remains open until canonical shutdownSync.
				a.postMu.Lock()
				life := a.lifeState
				a.postMu.Unlock()
				if life != appAlive {
					t.Fatalf("%s mutated lifeState = %v, want appAlive", tc.name, life)
				}
				select {
				case <-a.closedCh:
					t.Fatalf("%s prematurely closed closedCh", tc.name)
				default:
				}
				select {
				case <-a.stoppingCh:
				default:
					t.Fatalf("%s did not close stoppingCh", tc.name)
				}

				// Parked RunSync must unblock immediately with errAppClosed.
				select {
				case sawParkedErr = <-parkedErrCh:
				case <-time.After(2 * time.Second):
					t.Fatalf("%s deadlocked parked RunSync", tc.name)
				}

				// All external post / bridge acceptance entries must reject cleanly.
				if bridge.Alive() {
					t.Errorf("%s: bridge.Alive() = true, want false", tc.name)
				}
				if a.Post(func() {}) {
					t.Errorf("%s: App.Post accepted", tc.name)
				}
				if bridge.Post(func() {}) {
					t.Errorf("%s: bridge.Post accepted", tc.name)
				}
				if a.postExternalIfAliveWithDrop(func() {}, nil) {
					t.Errorf("%s: postExternalIfAliveWithDrop accepted", tc.name)
				}
				if a.postExternalForWindow(w, func() {}, nil) {
					t.Errorf("%s: postExternalForWindow accepted", tc.name)
				}
				if a.postExternalCxForWindow(w, nil, 0, func(*Cx) {}) {
					t.Errorf("%s: postExternalCxForWindow accepted", tc.name)
				}
				if a.postBackgroundDiagnostic(func() {}, nil) {
					t.Errorf("%s: postBackgroundDiagnostic accepted", tc.name)
				}
				if err := bridge.RunSync(context.Background(), func() {}); !errors.Is(err, errAppClosed) {
					t.Errorf("%s: new RunSync err = %v, want errAppClosed", tc.name, err)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
			if !errors.Is(sawParkedErr, errAppClosed) {
				t.Fatalf("%s parked RunSync err = %v, want errAppClosed", tc.name, sawParkedErr)
			}
		})
	}
}

// TestR1ZeroWindowSettleWaitsForSafepointAndFlushesOnExit verifies P1-2 across
// OnClosed, Window.Run, endTx (Pointer), finishFrameTx (Frame), CloseRequested, and drainUIPump.
func TestR1ZeroWindowSettleWaitsForSafepointAndFlushesOnExit(t *testing.T) {
	t.Run("OuterOnClosedClosingLastWindowDefersUntilOuterReturns", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}

		app := NewApp()
		var gpuDuringOuter int
		var quitDuringOuter int32
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var w2 *Window
			w1, werr := a.OpenWindow(WindowOptions{
				Width:  200,
				Height: 120,
				OnClosed: func() {
					w2.Close()
					// Still inside outer w1.OnClosed (hostCallbackDepth == 1): zero-window settle must wait.
					gpuDuringOuter = gpuBE.closeCnt
					quitDuringOuter = plat.quitCalls.Load()
				},
			}, Div())
			if werr != nil {
				return werr
			}
			w2, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			w1.Close()
			if gpuDuringOuter != 0 || quitDuringOuter != 0 {
				t.Fatalf("settled inside outer OnClosed: gpuClose=%d quit=%d, want 0/0", gpuDuringOuter, quitDuringOuter)
			}
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("did not flush settle after outer OnClosed returned: gpuClose=%d quit=%d, want 1/1",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("WindowRunClosingLastWindowDefersUntilTopLevelExit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}

		app := NewApp()
		var gpuInsideRun int
		var quitInsideRun int32
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			w.Run(func(*Cx) {
				w.Close()
				gpuInsideRun = gpuBE.closeCnt
				quitInsideRun = plat.quitCalls.Load()
			})
			if gpuInsideRun != 0 || quitInsideRun != 0 {
				t.Fatalf("settled inside Window.Run: gpuClose=%d quit=%d, want 0/0", gpuInsideRun, quitInsideRun)
			}
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("did not flush settle on Window.Run exit: gpuClose=%d quit=%d, want 1/1",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("PointerTxAndFrameTxAndCloseRequestedFlushOnNormalExit", func(t *testing.T) {
		for _, mode := range []string{"pointer", "frame", "closeRequested", "drainUIPump"} {
			t.Run(mode, func(t *testing.T) {
				plat := newFakeRealPlatform()
				gpuBE := &fakeGPUBackend{}
				var fw *fakeRealWindow
				plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
					fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
					return fw, nil
				}

				app := NewApp()
				var gpuDuring int
				var quitDuring int32
				err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
					var w *Window
					var werr error
					opts := WindowOptions{Width: 200, Height: 120}
					var root Element = Div()
					switch mode {
					case "pointer":
						root = Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
							if ev.Phase == PointerDown {
								w.Close()
								gpuDuring = gpuBE.closeCnt
								quitDuring = plat.quitCalls.Load()
							}
							return true
						})
					case "frame":
						// Will trigger w.Close() from drainAppWork() inside handleFrame -> finishFrameTx(true).
					case "closeRequested":
						opts.OnCloseRequest = func(*Cx) bool {
							w.Close()
							gpuDuring = gpuBE.closeCnt
							quitDuring = plat.quitCalls.Load()
							return false
						}
					}
					w, werr = a.OpenWindow(opts, root)
					if werr != nil {
						return werr
					}
					switch mode {
					case "pointer":
						fw.h.Frame(platform.FrameInfo{})
						fw.h.Pointer(platform.PointerEvent{
							Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
							Button: platform.PointerButtonPrimary, X: 10, Y: 10,
						})
					case "frame":
						a.Post(func() {
							w.Close()
							gpuDuring = gpuBE.closeCnt
							quitDuring = plat.quitCalls.Load()
						})
						fw.h.Frame(platform.FrameInfo{})
					case "closeRequested":
						_ = fw.h.CloseRequested()
					case "drainUIPump":
						a.Post(func() {
							w.Close()
							// Inside drainExternalPosts: draining == true -> isEngineBusyForSideEffects -> deferred.
							gpuDuring = gpuBE.closeCnt
							quitDuring = plat.quitCalls.Load()
						})
						a.host.Load().drainUIPump()
					}
					if gpuDuring != 0 || quitDuring != 0 {
						t.Fatalf("%s settled prematurely inside busy callback: gpuClose=%d quit=%d", mode, gpuDuring, quitDuring)
					}
					if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
						t.Fatalf("%s did not flush settle at safepoint: gpuClose=%d quit=%d, want 1/1",
							mode, gpuBE.closeCnt, plat.quitCalls.Load())
					}
					return nil
				})
				if err != nil {
					t.Fatalf("runWithPlatform(%s): %v", mode, err)
				}
			})
		}
	})
}

// TestR1DestroySurfaceNowSkippedByWithGPUOpVoidDoesNotReleaseHold verifies P1-3.
func TestR1DestroySurfaceNowSkippedByWithGPUOpVoidDoesNotReleaseHold(t *testing.T) {
	surf := &fakeRenderSurface{}
	holdReleased := 0
	// Nil appHost causes withGPUOpVoid to return early without running closure -> closeReturned remains false.
	wh := &realWindowHost{appHost: nil}
	wh.destroySurfaceNow(surf, false, func() { holdReleased++ })
	if surf.closeCnt != 0 || holdReleased != 0 {
		t.Fatalf("skipped withGPUOpVoid still ran close/release: close=%d holdRel=%d, want 0/0",
			surf.closeCnt, holdReleased)
	}
}

type r1ClipboardSpyPlatform struct {
	*fakeRealPlatform
	async             bool
	onFormats         func() platform.ClipboardFormat
	onOwns            func() bool
	onWriteText       func(string) error
	onWriteData       func(platform.ClipboardData) error
	onClear           func() error
	onReadData        func(platform.ClipboardFormat, func(platform.ClipboardData, error))
	ownsCalls         int
	readDataCalls     int
	writeHandlerCalls int
}

func (p *r1ClipboardSpyPlatform) ClipboardFormats() platform.ClipboardFormat {
	if p.onFormats != nil {
		return p.onFormats()
	}
	return platform.ClipboardText
}

func (p *r1ClipboardSpyPlatform) WriteClipboardText(text string) error {
	if p.onWriteText != nil {
		return p.onWriteText(text)
	}
	return nil
}

func (p *r1ClipboardSpyPlatform) WriteClipboardData(d platform.ClipboardData) error {
	if p.onWriteData != nil {
		return p.onWriteData(d)
	}
	return nil
}

func (p *r1ClipboardSpyPlatform) ReadClipboardData(want platform.ClipboardFormat, done func(platform.ClipboardData, error)) {
	p.readDataCalls++
	if p.onReadData != nil {
		p.onReadData(want, done)
	}
}

func (p *r1ClipboardSpyPlatform) ClearClipboard() error {
	if p.onClear != nil {
		return p.onClear()
	}
	return nil
}

func (p *r1ClipboardSpyPlatform) OwnsClipboard() bool {
	p.ownsCalls++
	if p.onOwns != nil {
		return p.onOwns()
	}
	return true
}

type r1AsyncClipboardSpyPlatform struct {
	*r1ClipboardSpyPlatform
}

func (p *r1AsyncClipboardSpyPlatform) SetClipboardWriteHandler(func(platform.ClipboardWriteResult)) {
	p.writeHandlerCalls++
}

// TestR1ClipboardAsyncAndNativeFFITripGuards verifies P1-4.
func TestR1ClipboardAsyncAndNativeFFITripGuards(t *testing.T) {
	t.Run("AsyncClipboardFFITripDoesNotWriteLastOrNotifyOrProbeOwns", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		base := &r1ClipboardSpyPlatform{fakeRealPlatform: newFakeRealPlatform(), async: true}
		spy := &r1AsyncClipboardSpyPlatform{r1ClipboardSpyPlatform: base}
		app := NewApp()
		app.attachPlatform(spy)
		var changeCalls int
		app.OnClipboardChange(func(DataFormat) { changeCalls++ })

		base.onWriteText = func(string) error {
			g.Catch("ffi-during-async-write-text")
			return nil
		}
		if err := app.WriteClipboard(TextPackage("secret")); err != nil {
			t.Fatalf("WriteClipboard err = %v", err)
		}
		if app.clipboard.hasLast || changeCalls != 0 {
			t.Fatalf("async WriteClipboardText FFI trip polluted last/notified: hasLast=%v changes=%d",
				app.clipboard.hasLast, changeCalls)
		}
	})

	t.Run("AsyncClipboardWriteDataFFITripAndReadSyncOwnsFFITrip", func(t *testing.T) {
		// 1. WriteClipboardData on async backend tripping FFI must not write last.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			base := &r1ClipboardSpyPlatform{fakeRealPlatform: newFakeRealPlatform(), async: true}
			spy := &r1AsyncClipboardSpyPlatform{r1ClipboardSpyPlatform: base}
			app := NewApp()
			app.attachPlatform(spy)
			base.onWriteData = func(platform.ClipboardData) error {
				g.Catch("ffi-during-async-write-data")
				return nil
			}
			if err := app.WriteClipboard(DataPackage{Text: "sensitive", Sensitive: true}); err != nil {
				t.Fatalf("WriteClipboardData err = %v", err)
			}
			if app.clipboard.hasLast {
				t.Fatal("async WriteClipboardData FFI trip polluted clipboard.last")
			}
		}()

		// 2. Sync ClipboardFormats / OwnsClipboard / startClipboardRead OwnsClipboard FFI trip.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := &r1ClipboardSpyPlatform{fakeRealPlatform: newFakeRealPlatform()}
			app := NewApp()
			app.attachPlatform(spy)
			spy.onFormats = func() platform.ClipboardFormat {
				g.Catch("ffi-during-formats")
				return platform.ClipboardText
			}
			if got := app.ClipboardFormats(); got != 0 {
				t.Fatalf("ClipboardFormats after mid-call FFI trip = %v, want 0", got)
			}
		}()

		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := &r1ClipboardSpyPlatform{fakeRealPlatform: newFakeRealPlatform()}
			app := NewApp()
			app.attachPlatform(spy)
			spy.onOwns = func() bool {
				g.Catch("ffi-during-owns")
				return true
			}
			if app.OwnsClipboard() {
				t.Fatal("OwnsClipboard after mid-call FFI trip = true, want false")
			}
		}()

		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			spy := &r1ClipboardSpyPlatform{fakeRealPlatform: newFakeRealPlatform()}
			app := NewApp()
			app.attachPlatform(spy)
			app.clipboard.hasLast = true
			app.clipboard.last = clipboardSnapshot{text: "cached", hasText: true}
			spy.onOwns = func() bool {
				g.Catch("ffi-during-read-owns")
				return true
			}
			var readDone int
			app.ReadClipboard(context.Background(), DataFormatText, func(DataPackage, error) { readDone++ })
			app.drainExternalPosts()
			if spy.readDataCalls != 0 || readDone != 0 {
				t.Fatalf("startClipboardRead leaked after OwnsClipboard trip: readData=%d done=%d",
					spy.readDataCalls, readDone)
			}
		}()
	})
}

type r1SpyFileHandle struct {
	closeCalls int
}

func (*r1SpyFileHandle) Name() string                       { return "a.txt" }
func (*r1SpyFileHandle) MIMEType() string                   { return "text/plain" }
func (*r1SpyFileHandle) Size() int64                        { return 1 }
func (*r1SpyFileHandle) Path() string                       { return "" }
func (*r1SpyFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (*r1SpyFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (h *r1SpyFileHandle) Close() error {
	h.closeCalls++
	return nil
}

// TestR1FileDialogFFIFatalBlocksModalInterruptAndCallbacks verifies P1-5.
func TestR1FileDialogFFIFatalBlocksModalInterruptAndCallbacks(t *testing.T) {
	defer platform.ResetProcessFFIFatalForTest()
	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	app := NewApp()
	var cancelCalls int
	hc := newHeadlessCore(corebridge.HeadlessConfig{
		App:    app,
		Width:  200,
		Height: 120,
		Root: Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
			if ev.Phase == PointerCancel {
				cancelCalls++
			}
			return true
		}),
	})
	defer func() {
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		platform.ResetProcessFFIFatalForTest()
		hc.Close()
	}()
	hc.Settle()
	// Arm active pointer so interruptWindowsForModalFilePanel would fire PointerCancel if reached.
	hc.SendPointer(corebridge.PointerInput{
		Phase: corebridge.PointerPhaseDown, Type: corebridge.PointerTypeMouse, Primary: true,
		Button: corebridge.PointerButtonPrimary, PositionX: 10, PositionY: 10,
	})

	// Pre-register a panel so we can also exercise onFilePanelPlatformDoneOnUI and deliverFileDialogResult under fatal.
	panelCtx, cancelPanel := context.WithCancel(context.Background())
	var openDoneCalls int
	entry := &activeFilePanel{
		app:         app,
		kind:        fileDialogOpen,
		state:       filePanelOpen,
		panelCtx:    panelCtx,
		cancelPanel: cancelPanel,
		callerCtx:   context.Background(),
		appOpenDone: func([]FileHandle, error) { openDoneCalls++ },
	}
	app.filePanels = append(app.filePanels, entry)
	spyFH := &r1SpyFileHandle{}
	tr := newInboundOwnership([]FileHandle{spyFH})

	g.Catch("ffi-file-dialog-r1")

	// 1. startFileDialog must return immediately without interrupting windows or posting immediate results.
	app.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) {
		openDoneCalls++
	})
	// 2. postFileDialogImmediateResult / deliverFileDialogResult / onFilePanelPlatformDoneOnUI must emit 0 callbacks and 0 handle closes.
	app.postFileDialogImmediateResult(entry, ErrCanceled)
	app.deliverFileDialogResult(entry, nil, ErrCanceled)
	app.onFilePanelPlatformDoneOnUI(entry, tr, ErrCanceled)
	app.drainExternalPosts()

	if cancelCalls != 0 || openDoneCalls != 0 || spyFH.closeCalls != 0 {
		t.Fatalf("file dialog leaked under FFI fatal: cancel=%d done=%d fhClose=%d, want 0/0/0",
			cancelCalls, openDoneCalls, spyFH.closeCalls)
	}
}

// TestR1OnErrorBlocksClosingAndStopsAfterFirstFFITrip verifies P1-6.
func TestR1OnErrorBlocksClosingAndStopsAfterFirstFFITrip(t *testing.T) {
	t.Run("AppClosingBlocksErrorDispatch", func(t *testing.T) {
		app := NewApp()
		defer app.closeApp()
		var got int
		app.OnError(func(error) { got++ })
		app.postMu.Lock()
		app.enterAppClosingLocked()
		app.postMu.Unlock()
		if app.isErrorDispatchContextIdle() {
			t.Fatal("isErrorDispatchContextIdle returned true during appClosing")
		}
		app.dispatchError(errors.New("during-closing"))
		if got != 0 {
			t.Fatalf("OnError ran %d times during appClosing, want 0", got)
		}
	})

	t.Run("StopsAfterFirstCallbackFFITripAndBlocksSyncDispatch", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		var calls int
		app.OnError(func(error) {
			calls++
			g.Catch("ffi-during-first-onerror")
		})
		app.pendingOnErrors = []error{errors.New("e1"), errors.New("e2")}
		app.flushPendingOnErrors()
		// Subsequent direct dispatchError must also return silently without invoking OnError.
		app.dispatchError(errors.New("e3"))
		if calls != 1 {
			t.Fatalf("OnError calls = %d, want 1", calls)
		}
	})
}

type r1SpyReaction struct {
	app    *App
	queued bool
	fn     func()
}

func (*r1SpyReaction) onInvalidate(*notifyPass, bool) {}
func (r *r1SpyReaction) reactionApp() *App            { return r.app }
func (*r1SpyReaction) reactionDisposed() bool         { return false }
func (r *r1SpyReaction) reactionQueued() bool         { return r.queued }
func (r *r1SpyReaction) setReactionQueued(v bool)     { r.queued = v }
func (*r1SpyReaction) markDirtyOrCheck(bool)          {}
func (*r1SpyReaction) markCheckIfClean()              {}
func (r *r1SpyReaction) runIfDirty(*Cx) {
	if r.fn != nil {
		r.fn()
	}
}

// TestR1BatchPostEffectDropAndHooksStopMidBatchOnFFITrip verifies P1-7.
func TestR1BatchPostEffectDropAndHooksStopMidBatchOnFFITrip(t *testing.T) {
	t.Run("PostAndEffectBatchesStopAndDoNotRequeue", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		var post1, post2 int
		app.runPostBatch([]func(){
			func() { post1++; g.Catch("ffi-post-batch") },
			func() { post2++ },
		})
		if post1 != 1 || post2 != 0 || len(app.postQueue) != 0 {
			t.Fatalf("runPostBatch mismatch: post1=%d post2=%d requeued=%d, want 1/0/0",
				post1, post2, len(app.postQueue))
		}

		// Reset to test runEffectBatch independently.
		platform.EndActiveFFIGuard(g)
		g.DisarmWatchdog()
		platform.ResetProcessFFIFatalForTest()
		g2 := platform.NewFFIGuard(nil)
		defer g2.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g2)
		defer platform.EndActiveFFIGuard(g2)

		var eff1, eff2 int
		r1 := &r1SpyReaction{app: app, fn: func() { eff1++; g2.Catch("ffi-effect-batch") }}
		r2 := &r1SpyReaction{app: app, fn: func() { eff2++ }}
		app.runEffectBatch([]pendingReaction{r1, r2}, newCx(app))
		if eff1 != 1 || eff2 != 0 || len(app.pendingEffects) != 0 {
			t.Fatalf("runEffectBatch mismatch: eff1=%d eff2=%d requeued=%d, want 1/0/0",
				eff1, eff2, len(app.pendingEffects))
		}
	})

	t.Run("DrainAppWorkDropCallbacksAndAgentHooksStopMidBatch", func(t *testing.T) {
		// 1. drainAppWork skips drainPost when external post trips FFI.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			app := NewApp()
			w := &Window{app: app}
			postRan := false
			app.postQueue = []func(){func() { postRan = true }}
			app.postExternal(func() { g.Catch("ffi-drain-app-work") })
			if ok := w.drainAppWork(); ok || postRan {
				t.Fatalf("drainAppWork continued after ext post FFI trip: ok=%v postRan=%v", ok, postRan)
			}
		}()

		// 2. runDropCallbacksCollectPanic stops before item 2.
		func() {
			defer platform.ResetProcessFFIFatalForTest()
			g := platform.NewFFIGuard(nil)
			defer g.DisarmWatchdog()
			platform.BeginActiveFFIGuard(g)
			defer platform.EndActiveFFIGuard(g)

			app := NewApp()
			var d1, d2 int
			_ = app.runDropCallbacksCollectPanic([]extPostItem{
				{onDrop: func() { d1++; g.Catch("ffi-drop-batch") }},
				{onDrop: func() { d2++ }},
			})
			if d1 != 1 || d2 != 0 {
				t.Fatalf("runDropCallbacksCollectPanic ran after FFI trip: d1=%d d2=%d, want 1/0", d1, d2)
			}
		}()

		// 3. notifyWindowAdded / notifyWindowRemovedCollectPanic / notifyResolveWaiters stop after hook 1 trips.
		for _, kind := range []string{"added", "removed", "resolve"} {
			func() {
				defer platform.ResetProcessFFIFatalForTest()
				g := platform.NewFFIGuard(nil)
				defer g.DisarmWatchdog()
				platform.BeginActiveFFIGuard(g)
				defer platform.EndActiveFFIGuard(g)

				app := NewApp()
				w := &Window{app: app}
				var h1, h2 int
				bridge := corebridge.AppBridge(app)
				tripHook := &r1AgentHook{
					onAdded:   func(any) { h1++; g.Catch("ffi-hook-added") },
					onRemoved: func(any) { h1++; g.Catch("ffi-hook-removed") },
					onResolve: func(any) { h1++; g.Catch("ffi-hook-resolve") },
				}
				secondHook := &r1AgentHook{
					onAdded:   func(any) { h2++ },
					onRemoved: func(any) { h2++ },
					onResolve: func(any) { h2++ },
				}
				if _, err := bridge.AttachAgentHook(tripHook); err != nil {
					t.Fatalf("AttachAgentHook 1: %v", err)
				}
				if _, err := bridge.AttachAgentHook(secondHook); err != nil {
					t.Fatalf("AttachAgentHook 2: %v", err)
				}
				switch kind {
				case "added":
					app.notifyWindowAdded(w)
				case "removed":
					_ = app.notifyWindowRemovedCollectPanic(w)
				case "resolve":
					app.notifyResolveWaiters(w)
				}
				if h1 != 1 || h2 != 0 {
					t.Fatalf("notify(%s) ran second hook after FFI trip: h1=%d h2=%d, want 1/0", kind, h1, h2)
				}
			}()
		}
	})
}

type r1AgentHook struct {
	onAdded   func(any)
	onRemoved func(any)
	onResolve func(any)
}

func (h *r1AgentHook) OnWindowAdded(w any) {
	if h.onAdded != nil {
		h.onAdded(w)
	}
}
func (h *r1AgentHook) OnWindowRemoved(w any) {
	if h.onRemoved != nil {
		h.onRemoved(w)
	}
}
func (h *r1AgentHook) OnResolveWaiters(w any) {
	if h.onResolve != nil {
		h.onResolve(w)
	}
}
func (*r1AgentHook) OnAppClosing() {}

// TestR1P2OpenWindowPanicNoQuitWithSurfaceOpFalseAndResizedPermit verifies P2-1, P2-2, and P2-3.
func TestR1P2OpenWindowPanicNoQuitWithSurfaceOpFalseAndResizedPermit(t *testing.T) {
	t.Run("P2_1_OpenWindowGoPanicReleasesGPUWithoutQuit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var w1 *Window
		calls := 0
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			calls++
			fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			if calls == 2 && w1 != nil {
				// Queue ReleaseAndQuit settle while opening w2.
				w1.Close()
			}
			return fw, nil
		}

		app := NewApp()
		if _, err := corebridge.AppBridge(app).AttachAgentHook(&threeGatesAgentHook{
			onAdded: func(any) {
				if calls == 2 {
					panic("w2-onWindowAdded-go-panic")
				}
			},
		}); err != nil {
			t.Fatalf("AttachAgentHook: %v", err)
		}

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			var werr error
			w1, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			var gotPanic any
			func() {
				defer func() { gotPanic = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 240, Height: 160}, Div())
			}()
			if gotPanic != "w2-onWindowAdded-go-panic" {
				t.Fatalf("recovered = %#v, want w2-onWindowAdded-go-panic", gotPanic)
			}
			// Panic unwind must release GPU/raster cleanly but MUST NOT invoke Quit().
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 0 {
				t.Fatalf("openWindow panic unwind mismatch: gpuClose=%d quit=%d, want 1/0",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("P2_2_ConfigureAndPresentDoesNotIncrementPresentedWhenWithSurfaceOpReturnsFalse", func(t *testing.T) {
		h := &realAppHost{}
		wh := &realWindowHost{appHost: h, win: &Window{}, surface: nil}
		h.exec.configureAndPresent(wh, &scene.Scene{}, nil)
		if wh.presentedFrames != 0 {
			t.Fatalf("presentedFrames = %d when surface==nil, want 0", wh.presentedFrames)
		}
	})

	t.Run("P2_3_HandleResizedRoutesThroughWindowOutboundPermitAndRechecksFFI", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		var tripOnBufSize bool
		var bufSizeCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return r1ResizedTripWindow{fakeRealWindow: fw, onBufSize: func() {
				bufSizeCalls++
				if tripOnBufSize {
					g.Catch("ffi-during-buffer-size")
				}
			}}, nil
		}

		app := NewApp()
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			beforeReq := fw.requestFrameCnt
			beforePhysW := w.host.physWidth
			bufSizeCalls = 0
			tripOnBufSize = true
			fw.h.Resized(300, 200, 2)
			if bufSizeCalls != 1 || w.host.physWidth != beforePhysW || fw.requestFrameCnt != beforeReq {
				t.Fatalf("handleResized continued after BufferSize FFI trip: bufCalls=%d physW=%d->%d reqFrame=%d->%d",
					bufSizeCalls, beforePhysW, w.host.physWidth, beforeReq, fw.requestFrameCnt)
			}
			// Subsequent Resized while tripped must not call BufferSize again.
			fw.h.Resized(400, 300, 2)
			if bufSizeCalls != 1 {
				t.Fatalf("subsequent Resized called BufferSize after FFI trip: bufCalls=%d, want 1", bufSizeCalls)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

type r1ResizedTripWindow struct {
	*fakeRealWindow
	onBufSize func()
}

func (w r1ResizedTripWindow) BufferSize() (int, int) {
	if w.onBufSize != nil {
		w.onBufSize()
	}
	return 300, 200
}

// TestR2SafepointFlushBatchOnErrorAndClipboardScope verifies R2 P1-1:
// zero-window settle converges cleanly at flushDirtyCursors() for Batch / OnError
// and is bracketed by runHostCallbackScope for notifyClipboardChange.
func TestR2SafepointFlushBatchOnErrorAndClipboardScope(t *testing.T) {
	t.Run("AppBatchClosingLastWindowFlushesAtBatchExit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var gpuInside int
		var quitInside int32

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			a.Batch(func() {
				w.Close()
				gpuInside = gpuBE.closeCnt
				quitInside = plat.quitCalls.Load()
			})
			if gpuInside != 0 || quitInside != 0 {
				t.Fatalf("Batch settled prematurely inside batch: gpuClose=%d quit=%d", gpuInside, quitInside)
			}
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("Batch exit did not flush zero-window settle: gpuClose=%d quit=%d, want 1/1",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("SyncOnErrorClosingLastWindowFlushesAtOnErrorExit", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var gpuInside int
		var quitInside int32

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			a.OnError(func(error) {
				w.Close()
				gpuInside = gpuBE.closeCnt
				quitInside = plat.quitCalls.Load()
			})
			a.recordAppError(errors.New("sync-onerror-close-last"))
			if gpuInside != 0 || quitInside != 0 {
				t.Fatalf("OnError settled prematurely inside callback: gpuClose=%d quit=%d", gpuInside, quitInside)
			}
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("OnError exit did not flush zero-window settle: gpuClose=%d quit=%d, want 1/1",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("NotifyClipboardChangeClosingLastWindowProtectedByHostCallbackScope", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var gpuInside int
		var quitInside int32
		var depthInside int

		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			unsub := a.OnClipboardChange(func(DataFormat) {
				depthInside = a.host.Load().hostCallbackDepth
				w.Close()
				gpuInside = gpuBE.closeCnt
				quitInside = plat.quitCalls.Load()
			})
			defer unsub()
			a.onPlatformClipboardChanged()
			if depthInside != 1 || gpuInside != 0 || quitInside != 0 {
				t.Fatalf("clipboard callback lacked scope protection: depth=%d gpuInside=%d quitInside=%d",
					depthInside, gpuInside, quitInside)
			}
			if gpuBE.closeCnt != 1 || plat.quitCalls.Load() != 1 {
				t.Fatalf("clipboard callback exit did not flush settle: gpuClose=%d quit=%d, want 1/1",
					gpuBE.closeCnt, plat.quitCalls.Load())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})
}

// TestR2OpenWindowPanicUnderActiveSurfaceOpDoesNotReleaseGPU verifies R2 P1-2:
// if OpenWindow panics while an outer surface/GPU lease is active, the panic
// unwind must not tear down the shared GPU backend (preventing Surface-after-Device UAF).
func TestR2OpenWindowPanicUnderActiveSurfaceOpDoesNotReleaseGPU(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	var fw1 *fakeRealWindow
	var w1 *Window
	calls := 0
	plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		calls++
		fw := &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		if calls == 1 {
			fw1 = fw
		} else if w1 != nil {
			w1.Close()
		}
		return fw, nil
	}

	app := NewApp()
	if _, err := corebridge.AppBridge(app).AttachAgentHook(&threeGatesAgentHook{
		onAdded: func(any) {
			if calls == 2 {
				panic("open-w2-during-render-boom")
			}
		},
	}); err != nil {
		t.Fatalf("AttachAgentHook: %v", err)
	}

	var gpuCloseDuringRender int
	var gotPanic any
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		var werr error
		w1, werr = a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		gpuBE.surfaces[0].onRender = func(*scene.Scene, scene.GlyphRasterizer) error {
			func() {
				defer func() { gotPanic = recover() }()
				_, _ = a.OpenWindow(WindowOptions{Width: 240, Height: 160}, Div())
			}()
			gpuCloseDuringRender = gpuBE.closeCnt
			return nil
		}
		fw1.h.Frame(platform.FrameInfo{})
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if gotPanic != "open-w2-during-render-boom" {
		t.Fatalf("recovered panic = %#v, want open-w2-during-render-boom", gotPanic)
	}
	if gpuCloseDuringRender != 0 {
		t.Fatalf("openWindow panic tore down GPU while Render surface op was active: gpuClose=%d", gpuCloseDuringRender)
	}
}

// TestR2RunWithPlatformAbnormalExitClosesStoppingChAndSameThreadRunSyncFFI verifies R2 P1-3.
func TestR2RunWithPlatformAbnormalExitClosesStoppingChAndSameThreadRunSyncFFI(t *testing.T) {
	t.Run("AbnormalPanicExitClosesStoppingChAndStaysClosedAfterHostClear", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		bridge := corebridge.AppBridge(app)

		parkedErrCh := make(chan error, 1)
		var gotPanic any
		func() {
			defer func() { gotPanic = recover() }()
			_ = app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				go func() {
					parkedErrCh <- bridge.RunSync(context.Background(), func() {
						t.Error("parked RunSync ran after abnormal exit")
					})
				}()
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
				panic("setup-go-panic-abnormal-exit")
			})
		}()
		if gotPanic != "setup-go-panic-abnormal-exit" {
			t.Fatalf("recovered = %#v, want setup-go-panic-abnormal-exit", gotPanic)
		}
		select {
		case err := <-parkedErrCh:
			if !errors.Is(err, errAppClosed) {
				t.Fatalf("parked RunSync err = %v, want errAppClosed", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("parked RunSync deadlocked after abnormal runWithPlatform exit")
		}
		// After host is cleared back to nil, Alive/Post/AttachAgentHook must stay permanently false.
		if app.host.Load() != nil {
			t.Fatal("expected app.host cleared on runWithPlatform exit")
		}
		if bridge.Alive() || app.Post(func() {}) || bridge.Post(func() {}) {
			t.Fatal("acceptance gate bounced back to true after abnormal runWithPlatform exit")
		}
		if _, err := bridge.AttachAgentHook(&threeGatesAgentHook{}); !errors.Is(err, errAppClosed) {
			t.Fatalf("AttachAgentHook after abnormal exit err = %v, want errAppClosed", err)
		}
	})

	t.Run("SameThreadRunSyncRejectsAfterFFIFatal", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		bridge := corebridge.AppBridge(app)
		g.Catch("ffi-same-thread-runsync")

		ran := false
		if err := bridge.RunSync(context.Background(), func() { ran = true }); !errors.Is(err, errAppClosed) || ran {
			t.Fatalf("same-thread RunSync under FFI fatal: err=%v ran=%v, want errAppClosed/false", err, ran)
		}
	})
}

type r2TrippingFileHandle struct {
	onPath   func() string
	onRetain func() (platform.ShareStreamFile, error)
	closed   int
}

func (*r2TrippingFileHandle) Name() string                         { return "trip.dat" }
func (*r2TrippingFileHandle) MIMEType() string                     { return "application/octet-stream" }
func (*r2TrippingFileHandle) Size() int64                          { return 4 }
func (h *r2TrippingFileHandle) OpenRead() (io.ReadCloser, error)   { return nil, ErrUnsupported }
func (h *r2TrippingFileHandle) OpenWrite() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (h *r2TrippingFileHandle) Path() string {
	if h.onPath != nil {
		return h.onPath()
	}
	return ""
}
func (h *r2TrippingFileHandle) Close() error {
	h.closed++
	return nil
}
func (h *r2TrippingFileHandle) RetainShareStream() (platform.ShareStreamFile, error) {
	if h.onRetain != nil {
		return h.onRetain()
	}
	return platform.ShareStreamFile{}, nil
}

// TestR2PostWithOwnershipQueuePathSkipsFileCloseOnValidateFFITrip verifies R2 P1-6.
func TestR2PostWithOwnershipQueuePathSkipsFileCloseOnValidateFFITrip(t *testing.T) {
	t.Run("RealQueuePathValidateTripSkipsOuterDeferClose", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		panelCtx, cancelPanel := context.WithCancel(context.Background())
		var openDone int
		entry := &activeFilePanel{
			app:         app,
			kind:        fileDialogOpen,
			state:       filePanelOpen,
			panelCtx:    panelCtx,
			cancelPanel: cancelPanel,
			callerCtx:   context.Background(),
			appOpenDone: func([]FileHandle, error) { openDone++ },
		}
		app.filePanels = append(app.filePanels, entry)

		fh := &r2TrippingFileHandle{
			onPath: func() string {
				g.Catch("ffi-during-validate-inbound-stream-path")
				return ""
			},
		}
		// Route through the real postWithOwnership queue pipeline.
		app.onFileDialogStreamCallback(entry, []FileHandle{fh}, nil)
		app.drainExternalPosts()

		if fh.closed != 0 || openDone != 0 {
			t.Fatalf("postWithOwnership queue path leaked Close/callback after validate FFI trip: closed=%d done=%d",
				fh.closed, openDone)
		}
	})

	t.Run("PostWithOwnershipDropFnSkipsCloseAndExtraUnderFFIFatal", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		g.Catch("ffi-before-post-with-ownership")
		var closeCnt, extraCnt int
		tok := newInboundOwnership(123)
		posted := postWithOwnership(app, nil, tok, func(int) { closeCnt++ }, func(*inboundOwnership[int]) {}, func() { extraCnt++ })
		if posted || closeCnt != 0 || extraCnt != 0 {
			t.Fatalf("postWithOwnership dropFn ran under FFI fatal: posted=%v close=%d extra=%d",
				posted, closeCnt, extraCnt)
		}
	})
}

// TestR2ClipboardPrepareAndShareRetainFFITripGuards verifies R2 P1-7 and P1-8.
func TestR2ClipboardPrepareAndShareRetainFFITripGuards(t *testing.T) {
	t.Run("ClipboardPrepareDataPackageFFITripSkipsNativeWrite", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		var writeDataCalls int
		spy := &r1ClipboardSpyPlatform{
			fakeRealPlatform: newFakeRealPlatform(),
			onWriteData: func(platform.ClipboardData) error {
				writeDataCalls++
				return nil
			},
		}
		app := NewApp()
		app.attachPlatform(spy)

		fh := &r2TrippingFileHandle{
			onPath: func() string {
				g.Catch("ffi-during-clipboard-prepare-path")
				return "/tmp/x.txt"
			},
		}
		if err := app.WriteClipboard(DataPackage{Files: []FileHandle{fh}}); err != nil {
			t.Fatalf("WriteClipboard err = %v, want nil on FFI abort", err)
		}
		if writeDataCalls != 0 {
			t.Fatalf("WriteClipboardData called %d times after prepareDataPackage FFI trip", writeDataCalls)
		}
	})

	t.Run("OnPlatformClipboardChangedOwnsTripPreservesLastAndSkipsNotify", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := &r1ClipboardSpyPlatform{
			fakeRealPlatform: newFakeRealPlatform(),
			onOwns: func() bool {
				g.Catch("ffi-during-on-platform-changed-owns")
				return false
			},
		}
		app := NewApp()
		app.attachPlatform(spy)
		app.clipboard.hasLast = true
		app.clipboard.last = clipboardSnapshot{text: "keep", hasText: true}
		var notifyCalls int
		app.OnClipboardChange(func(DataFormat) { notifyCalls++ })

		app.onPlatformClipboardChanged()
		if !app.clipboard.hasLast || notifyCalls != 0 {
			t.Fatalf("onPlatformClipboardChanged mutated last/notified after OwnsClipboard trip: hasLast=%v notify=%d",
				app.clipboard.hasLast, notifyCalls)
		}
	})

	t.Run("ShareRetainStreamFFITripSkipsShareAndBGGoroutineAndShellFileAborts", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		spy := newFFIGateSpyPlatform()
		gpuBE := &fakeGPUBackend{}
		app := NewApp()
		var shareDone, shellDone int
		err := app.runWithPlatform(spy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
			if werr != nil {
				return werr
			}
			fh := &r2TrippingFileHandle{
				onRetain: func() (platform.ShareStreamFile, error) {
					g.Catch("ffi-during-retain-share-stream")
					return platform.ShareStreamFile{}, errors.New("retain-err-after-trip")
				},
			}
			w.Share(context.Background(), DataPackage{Files: []FileHandle{fh}}, Rect{}, func(error) {
				shareDone++
			})
			// Now already tripped: dispatchShellFile must abort on entry with 0 callbacks/goroutines.
			a.OpenFile(context.Background(), LocalFile("/tmp/nonexistent"), func(error) {
				shellDone++
			})
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
		if spy.shareCalls != 0 || shareDone != 0 || shellDone != 0 {
			t.Fatalf("Share/ShellFile leaked under FFI trip: shareCalls=%d shareDone=%d shellDone=%d",
				spy.shareCalls, shareDone, shellDone)
		}
		if s := app.sysOps.Load(); s != nil && s.pendingOps.Load() != 0 {
			t.Fatalf("Share spawned background lease despite RetainShareStream FFI trip: pendingOps=%d",
				s.pendingOps.Load())
		}
	})
}

// TestR2BatchTimersPostEventsAndUnmountsShortCircuitOnFFITrip verifies R2 P2-2.
func TestR2BatchTimersPostEventsAndUnmountsShortCircuitOnFFITrip(t *testing.T) {
	t.Run("DrainDueTimersStopsAfterFirstFFITrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Width: 200, Height: 120, Root: Div(), ManualClock: true})
		defer func() {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			platform.ResetProcessFFIFatalForTest()
			hc.Close()
		}()
		hc.Settle()

		var t1, t2 int
		hc.win.Run(func(cx *Cx) {
			cx.After(time.Millisecond, func(*Cx) {
				t1++
				g.Catch("ffi-during-timer-1")
			})
			cx.After(time.Millisecond, func(*Cx) {
				t2++
			})
		})
		hc.Advance(10 * time.Millisecond)
		if t1 != 1 || t2 != 0 {
			t.Fatalf("drainDueTimers ran second timer after FFI trip: t1=%d t2=%d, want 1/0", t1, t2)
		}
	})

	t.Run("DrainPostEventsStopsAfterFirstFFITrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Width: 200, Height: 120, Root: Div(), ManualClock: true})
		defer func() {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			platform.ResetProcessFFIFatalForTest()
			hc.Close()
		}()
		var e1, e2 int
		hc.win.pipeline.lifecycle.postEvents = []func(){
			func() { e1++; g.Catch("ffi-during-post-event-1") },
			func() { e2++ },
		}
		hc.win.pipeline.drainPostEvents()
		if e1 != 1 || e2 != 0 {
			t.Fatalf("drainPostEvents ran second event after FFI trip: e1=%d e2=%d, want 1/0", e1, e2)
		}
	})

	t.Run("RunComponentUnmountsStopsAfterFirstFFITrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		show := NewState(true)
		var u1, u2 int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 120,
			Root: Func(func(cx *Cx) Element {
				if !show.Get(cx) {
					return Div()
				}
				return Column(
					Mount(func(*InitContext) *probeComp {
						return &probeComp{unmountFn: func() { u2++ }}
					}),
					Mount(func(*InitContext) *probeComp {
						return &probeComp{unmountFn: func() {
							u1++
							g.Catch("ffi-during-unmount-1")
						}}
					}),
				)
			}),
		})
		defer func() {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			platform.ResetProcessFFIFatalForTest()
			hc.Close()
		}()
		hc.Settle()

		show.Set(false)
		hc.Settle()
		if u1 != 1 || u2 != 0 {
			t.Fatalf("runComponentUnmountsCollectPanic ran second slot after FFI trip: u1=%d u2=%d, want 1/0", u1, u2)
		}
	})

	t.Run("DrainPendingInputStopsAfterFirstFFITrip", func(t *testing.T) {
		defer platform.ResetProcessFFIFatalForTest()
		g := platform.NewFFIGuard(nil)
		defer g.DisarmWatchdog()
		platform.BeginActiveFFIGuard(g)
		defer platform.EndActiveFFIGuard(g)

		app := NewApp()
		var p1, p2 int
		hc := newHeadlessCore(corebridge.HeadlessConfig{
			App:    app,
			Width:  200,
			Height: 120,
			Root: Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerMove {
					if p1 == 0 {
						p1++
						g.Catch("ffi-during-pending-input-1")
					} else {
						p2++
					}
				}
				return true
			}),
		})
		defer func() {
			platform.EndActiveFFIGuard(g)
			g.DisarmWatchdog()
			platform.ResetProcessFFIFatalForTest()
			hc.Close()
		}()
		hc.Settle()

		r := &hc.win.input
		r.queue.events = []pendingInput{
			{kind: inputKindPointer, pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 10, Y: 10}}},
			{kind: inputKindPointer, pointer: PointerEvent{Phase: PointerMove, Type: PointerMouse, Primary: true, Position: Point{X: 20, Y: 20}}},
		}
		r.queue.head = 0
		hc.win.drainPendingInputsAtSafeExit()
		if p1 != 1 || p2 != 0 {
			t.Fatalf("drainPendingInput ran second event after FFI trip: p1=%d p2=%d, want 1/0", p1, p2)
		}
	})
}
