package core

import (
	"context"
	"errors"
	"runtime"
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

// TestSurfaceLeaseOrderingAndPanic verifies withSurfaceOp across:
// 1. synchronous Closed inside PreparePresent (no Configure, strict CompletePresent -> Surface.Close -> HoldRelease -> GPU.Close -> Quit),
// 2. synchronous Closed inside Configure (no Render, deferred surface/GPU teardown),
// 3. ordinary Go panic during Render with pendingSurfaceDestroy (releases surface + hold, skips GPU.Close/Quit, rethrows original panic),
// 4. ordinary Go panic inside Surface.Close (closeReturned==false, does not call releaseHold).
func TestSurfaceLeaseOrderingAndPanic(t *testing.T) {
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
						if bridge.Alive() || a.canAcceptWindow() {
							t.Error("bridge.Alive()/canAcceptWindow() returned true during appClosing")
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

// TestSetupFailureLockFreeQuitAndMonotonicStopPhase verifies that setup errors
// call requestDeferredTerminate() (unlocking postMu) before calling a.Quit().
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

// TestR1FileDialogDualGateAdmission verifies the App-level dual-gate admission
// primitive for file panels:
//  1. Pre-check rejects before filePanels registration, AfterFunc binding, or modal
//     window interruption when a stopping realAppHost is active.
//  2. Second fail-closed gate before launching the native backend explicitly unwinds
//     registration and AfterFunc if stopping occurs during modal interruption.
//  3. attachPlatform(fake) + newHeadlessCore (host == nil) continues to route to
//     native dialogs with optional headless parent handle (Parent == nil).
func TestR1FileDialogDualGateAdmission(t *testing.T) {
	t.Run("PreCheckZeroRegisterZeroInterruptOnStoppingHost", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}

		app := NewApp()
		var cancelCalls, openDoneCalls int
		err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			_, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel {
					cancelCalls++
				}
				return true
			}))
			if werr != nil {
				return werr
			}
			fw.h.Frame(platform.FrameInfo{})
			fw.h.Pointer(platform.PointerEvent{
				Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
				Button: platform.PointerButtonPrimary, X: 10, Y: 10,
			})
			a.host.Load().requestDeferredTerminate()
			a.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) {
				openDoneCalls++
			})
			if cancelCalls != 0 || openDoneCalls != 0 || len(a.filePanels) != 0 {
				t.Fatalf("file dialog pre-check leaked under stopping host: cancel=%d done=%d panels=%d",
					cancelCalls, openDoneCalls, len(a.filePanels))
			}
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("SecondGateRollsBackRegistrationAndAfterFuncOnStoppingDuringModalInterrupt", func(t *testing.T) {
		plat := newFakeRealPlatform()
		gpuBE := &fakeGPUBackend{}
		var fw *fakeRealWindow
		var openFilesCalls int
		plat.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
			fw = &fakeRealWindow{plat: plat, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
			return fw, nil
		}
		dialogPlat := &fileDialogSpyPlatform{
			fakeRealPlatform: plat,
			onOpenFiles: func(context.Context, platform.OpenOptions, func([]string, error)) {
				openFilesCalls++
			},
		}

		app := NewApp()
		var interruptTriggered bool
		err := app.runWithPlatform(dialogPlat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
			w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div().Style(NewStyle().Width(200).Height(120).Build()).OnPointer(func(_ *Cx, ev PointerEvent) bool {
				if ev.Phase == PointerCancel {
					interruptTriggered = true
					a.host.Load().requestDeferredTerminate()
				}
				return true
			}))
			if werr != nil {
				return werr
			}
			fw.h.FocusChanged(true)
			fw.h.Frame(platform.FrameInfo{})
			fw.h.Pointer(platform.PointerEvent{
				Phase: platform.PointerDown, Type: platform.PointerMouse, Primary: true,
				Button: platform.PointerButtonPrimary, X: 10, Y: 10,
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			a.OpenFiles(ctx, OpenFileOptions{Parent: w}, func([]FileHandle, error) {})
			if !interruptTriggered {
				t.Fatal("expected modal interrupt PointerCancel to run")
			}
			if openFilesCalls != 0 || len(a.filePanels) != 0 {
				t.Fatalf("second file dialog gate leaked: openFilesCalls=%d panels=%d, want 0/0",
					openFilesCalls, len(a.filePanels))
			}
			// Canceling callerCtx after rollback must not panic or resurrect panel state.
			cancel()
			return nil
		})
		if err != nil {
			t.Fatalf("runWithPlatform: %v", err)
		}
	})

	t.Run("MockHeadlessNativeOptionalParentRoutesToNative", func(t *testing.T) {
		app := NewApp()
		var gotOpen int
		var gotParent platform.Window
		spy := &fileDialogSpyPlatform{
			fakeRealPlatform: newFakeRealPlatform(),
			onOpenFiles: func(_ context.Context, opts platform.OpenOptions, done func([]string, error)) {
				gotOpen++
				gotParent = opts.Parent
				done(nil, platform.ErrCanceled)
			},
		}
		app.attachPlatform(spy)
		hc := newHeadlessCore(corebridge.HeadlessConfig{App: app, Width: 160, Height: 100, Root: Div()})
		defer func() {
			hc.Close()
			app.closeApp()
		}()
		var doneErr error
		app.OpenFiles(context.Background(), OpenFileOptions{Parent: hc.win}, func(_ []FileHandle, err error) {
			doneErr = err
		})
		app.drainExternalPosts()
		if gotOpen != 1 || gotParent != nil || !errors.Is(doneErr, ErrCanceled) {
			t.Fatalf("mock headless native dialog mismatch: open=%d parent=%v err=%v", gotOpen, gotParent, doneErr)
		}
	})
}

type fileDialogSpyPlatform struct {
	*fakeRealPlatform
	onOpenFiles func(context.Context, platform.OpenOptions, func([]string, error))
}

func (p *fileDialogSpyPlatform) OpenFiles(ctx context.Context, opts platform.OpenOptions, done func([]string, error)) {
	if p.onOpenFiles != nil {
		p.onOpenFiles(ctx, opts, done)
		return
	}
	p.fakeRealPlatform.OpenFiles(ctx, opts, done)
}

// TestR1OnErrorBlocksClosing verifies appClosing suppresses OnError dispatch.
func TestR1OnErrorBlocksClosing(t *testing.T) {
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
}

// TestR1P2OpenWindowPanicNoQuitAndWithSurfaceOpFalse verifies P2-1 and P2-2.
func TestR1P2OpenWindowPanicNoQuitAndWithSurfaceOpFalse(t *testing.T) {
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

// TestR2RunWithPlatformAbnormalExitClosesStoppingCh verifies R2 P1-3.
func TestR2RunWithPlatformAbnormalExitClosesStoppingCh(t *testing.T) {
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
}

type outboundSpyPlatform struct {
	*fakeRealPlatform
	shareCalls    int
	permCalls     int
	clipWatchNull int
	appearNull    int
}

var (
	_ platform.ShareTarget        = (*outboundSpyPlatform)(nil)
	_ platform.PermissionPlatform = (*outboundSpyPlatform)(nil)
	_ platform.ClipboardWatcher   = (*outboundSpyPlatform)(nil)
)

func (p *outboundSpyPlatform) ShareSupport(platform.Window) platform.CapabilitySupport {
	return platform.CapabilitySupported
}

func (p *outboundSpyPlatform) Share(_ context.Context, _ platform.Window, _ platform.ShareData, _ platform.Rect, done func(error)) {
	p.shareCalls++
	if done != nil {
		done(nil)
	}
}

func (p *outboundSpyPlatform) PermissionStatus(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.permCalls++
	if done != nil {
		done(platform.PermissionGranted, nil)
	}
}

func (p *outboundSpyPlatform) RequestPermission(_ context.Context, _ platform.PermissionKind, done func(platform.PermissionStatus, error)) {
	p.permCalls++
	if done != nil {
		done(platform.PermissionGranted, nil)
	}
}

func (p *outboundSpyPlatform) OpenPermissionSettings(platform.PermissionKind) error {
	p.permCalls++
	return nil
}

func (p *outboundSpyPlatform) WatchClipboard(fn func()) {
	if fn == nil {
		p.clipWatchNull++
	}
}

func (p *outboundSpyPlatform) WatchAppearance(fn func()) {
	if fn == nil {
		p.appearNull++
	}
}

// TestHostOutboundAcquireVsAdmitDuringStopping verifies the orthogonal
// acquire* vs admit* outbound primitives and fail-closed zero outboundDenied:
//  1. Zero outboundPermit == outboundDenied; nil App/Window return outboundDenied;
//     headless App/Window return outboundHeadless.
//  2. While realAppHost is stopping (hostTerminateDeferred / hostStopping / terminalQuitFatal),
//     acquire* still resolves outboundNative so canonical teardown reaches native
//     (Quit, watcher detach, closeNativeAndCore), while admit* returns outboundDenied
//     and never falls back to outboundHeadless or invokes native backends.
func TestHostOutboundAcquireVsAdmitDuringStopping(t *testing.T) {
	var zero outboundPermit
	if zero != outboundDenied {
		t.Fatalf("zero outboundPermit = %d, want outboundDenied (%d)", zero, outboundDenied)
	}
	var nilApp *App
	if plat, permit := nilApp.acquirePlatformOutbound(); plat != nil || permit != outboundDenied {
		t.Fatalf("nilApp.acquirePlatformOutbound = (%v, %d), want (nil, outboundDenied)", plat, permit)
	}
	if plat, permit := nilApp.admitPlatformOutbound(); plat != nil || permit != outboundDenied {
		t.Fatalf("nilApp.admitPlatformOutbound = (%v, %d), want (nil, outboundDenied)", plat, permit)
	}
	var nilWin *Window
	if pw, permit := nilWin.acquireWindowOutbound(); pw != nil || permit != outboundDenied {
		t.Fatalf("nilWin.acquireWindowOutbound = (%v, %d), want (nil, outboundDenied)", pw, permit)
	}
	if pw, permit := nilWin.admitWindowOutbound(); pw != nil || permit != outboundDenied {
		t.Fatalf("nilWin.admitWindowOutbound = (%v, %d), want (nil, outboundDenied)", pw, permit)
	}

	headless := NewApp()
	defer headless.closeApp()
	if plat, permit := headless.acquirePlatformOutbound(); plat != nil || permit != outboundHeadless {
		t.Fatalf("headless.acquirePlatformOutbound = (%v, %d), want (nil, outboundHeadless)", plat, permit)
	}
	if plat, permit := headless.admitPlatformOutbound(); plat != nil || permit != outboundHeadless {
		t.Fatalf("headless.admitPlatformOutbound = (%v, %d), want (nil, outboundHeadless)", plat, permit)
	}
	hc := newHeadlessCore(corebridge.HeadlessConfig{App: headless, Width: 100, Height: 80, Root: Div()})
	defer hc.Close()
	if pw, permit := hc.win.acquireWindowOutbound(); pw != nil || permit != outboundHeadless {
		t.Fatalf("headless win.acquireWindowOutbound = (%v, %d), want (nil, outboundHeadless)", pw, permit)
	}
	if pw, permit := hc.win.admitWindowOutbound(); pw != nil || permit != outboundHeadless {
		t.Fatalf("headless win.admitWindowOutbound = (%v, %d), want (nil, outboundHeadless)", pw, permit)
	}

	spy := &outboundSpyPlatform{fakeRealPlatform: newFakeRealPlatform()}
	gpuBE := &fakeGPUBackend{}
	var fws []*fakeRealWindow
	spy.onNewWindow = func(opts platform.WindowOptions, h platform.Handler) (platform.Window, error) {
		fw := &fakeRealWindow{plat: spy.fakeRealPlatform, opts: opts, h: h, width: opts.Width, height: opts.Height, scale: 1}
		fws = append(fws, fw)
		return fw, nil
	}

	app := NewApp()
	err := app.runWithPlatform(spy, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		a.OnClipboardChange(func(DataFormat) {})
		w, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120, Hidden: true}, Div())
		if werr != nil {
			return werr
		}
		fw := fws[0]
		if pw, permit := w.admitWindowOutbound(); pw != fw || permit != outboundNative {
			t.Fatalf("running admitWindowOutbound = (%v, %d), want (fw, outboundNative)", pw, permit)
		}
		wVis, werr := a.OpenWindow(WindowOptions{Width: 200, Height: 120}, Div())
		if werr != nil {
			return werr
		}
		fwVis := fws[1]
		// Render one frame while running so resolveWindowCursor is ready and
		// surface has a clean baseline before transitioning into stopping state.
		fwVis.h.Frame(platform.FrameInfo{})
		if wVis.host.presentedFrames != 1 {
			t.Fatalf("baseline presentedFrames = %d, want 1", wVis.host.presentedFrames)
		}

		// Transition host into stopping state (hostTerminateDeferred).
		h := a.host.Load()
		h.requestDeferredTerminate()

		// Admission primitives MUST return outboundDenied (never outboundHeadless).
		if p, permit := a.admitPlatformOutbound(); p != nil || permit != outboundDenied {
			t.Fatalf("stopping admitPlatformOutbound = (%v, %d), want (nil, outboundDenied)", p, permit)
		}
		if pw, permit := w.admitWindowOutbound(); pw != nil || permit != outboundDenied {
			t.Fatalf("stopping admitWindowOutbound = (%v, %d), want (nil, outboundDenied)", pw, permit)
		}
		if a.canAdmitHostOutbound() {
			t.Fatal("canAdmitHostOutbound returned true while host is stopping")
		}

		// G-A-P1-1: flushCursorIfDirty, configureAndPresent, and handleResized
		// all use admitWindowOutbound and fail closed under stopping without
		// invoking native backends or falling back to headless commit.
		cursorsBefore := len(fwVis.cursors)
		wVis.cursor.dirty = true
		wVis.cursor.hasCommitted = false
		if wVis.flushCursorIfDirty() || len(fwVis.cursors) != cursorsBefore || wVis.cursor.hasCommitted {
			t.Fatalf("stopping flushCursorIfDirty leaked: cursors=%d->%d hasCommitted=%v",
				cursorsBefore, len(fwVis.cursors), wVis.cursor.hasCommitted)
		}
		surfVis := gpuBE.surfaces[1]
		cfgBefore, rendBefore := surfVis.configureCnt, surfVis.renderCnt
		h.exec.configureAndPresent(wVis.host, &scene.Scene{}, nil)
		if surfVis.configureCnt != cfgBefore || surfVis.renderCnt != rendBefore || wVis.host.presentedFrames != 1 {
			t.Fatalf("stopping configureAndPresent leaked GPU calls: cfg=%d->%d rend=%d->%d presented=%d",
				cfgBefore, surfVis.configureCnt, rendBefore, surfVis.renderCnt, wVis.host.presentedFrames)
		}
		physWBefore, physHBefore, reqBefore := wVis.host.physWidth, wVis.host.physHeight, fwVis.requestFrameCnt
		fwVis.h.Resized(320, 240, 2)
		if wVis.host.physWidth != physWBefore || wVis.host.physHeight != physHBefore || fwVis.requestFrameCnt != reqBefore {
			t.Fatalf("stopping handleResized mutated window state: phys=%dx%d->%dx%d req=%d->%d",
				physWBefore, physHBefore, wVis.host.physWidth, wVis.host.physHeight, reqBefore, fwVis.requestFrameCnt)
		}

		// New requests must be rejected without falling back to headless or hitting native.
		w.Activate()
		if w.Active() || fw.activateCnt != 0 {
			t.Fatalf("stopping Activate leaked: active=%v native=%d", w.Active(), fw.activateCnt)
		}
		var shareDone, openDone int
		w.Share(context.Background(), DataPackage{Text: "denied"}, Rect{}, func(error) { shareDone++ })
		a.OpenFiles(context.Background(), OpenFileOptions{}, func([]FileHandle, error) { openDone++ })
		handled, permErr := a.openNativePermissionSettings(platform.PermissionNotifications)
		if !handled || !errors.Is(permErr, ErrUnavailable) {
			t.Fatalf("stopping openNativePermissionSettings = (%v, %v), want (true, ErrUnavailable)", handled, permErr)
		}
		if spy.shareCalls != 0 || shareDone != 0 || openDone != 0 || spy.permCalls != 0 {
			t.Fatalf("stopping admission leaked requests: share=%d shareDone=%d openDone=%d perm=%d",
				spy.shareCalls, shareDone, openDone, spy.permCalls)
		}

		// Acquire primitives MUST still resolve outboundNative during stopping so
		// canonical teardown reaches native Quit, watcher detach, and window close.
		if p, permit := a.acquirePlatformOutbound(); p != spy || permit != outboundNative {
			t.Fatalf("stopping acquirePlatformOutbound = (%v, %d), want (spy, outboundNative)", p, permit)
		}
		if pw, permit := w.acquireWindowOutbound(); pw != fw || permit != outboundNative {
			t.Fatalf("stopping acquireWindowOutbound = (%v, %d), want (fw, outboundNative)", pw, permit)
		}
		a.Quit()
		if spy.quitCalls.Load() == 0 {
			t.Fatal("stopping Quit did not reach native platform via acquirePlatformOutbound")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
	if spy.clipWatchNull == 0 || spy.appearNull == 0 || fws[0].closeCnt != 1 || fws[1].closeCnt != 1 {
		t.Fatalf("stopping canonical teardown skipped native detach/close: clipNull=%d appearNull=%d winClose=%d/%d",
			spy.clipWatchNull, spy.appearNull, fws[0].closeCnt, fws[1].closeCnt)
	}
}

// TestRealAppHostStopPhaseAndFatalShownConcurrentRace verifies that concurrent
// readers of isStopping / admitPlatformOutbound / canAdmitHostOutbound /
// stopPhaseValue / terminalQuitValue / isFatalClaimed are race-free while the
// UI thread transitions stopPhase and terminalQuit across normal and fatal
// shutdown paths.
func TestRealAppHostStopPhaseAndFatalShownConcurrentRace(t *testing.T) {
	plat := newFakeRealPlatform()
	gpuBE := &fakeGPUBackend{}
	app := NewApp()

	var started, wg sync.WaitGroup
	err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
		h := a.host.Load()
		if _, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 120}, Div()); werr != nil {
			return werr
		}
		for range 4 {
			started.Add(1)
			wg.Go(func() {
				started.Done()
				for i := range 2000 {
					_ = h.isStopping()
					_ = h.stopPhaseValue()
					_ = h.terminalQuitValue()
					_ = h.isFatalClaimed()
					_, _ = a.admitPlatformOutbound()
					_ = a.canAdmitHostOutbound()
					if i%64 == 0 {
						runtime.Gosched()
					}
				}
			})
		}
		started.Wait()
		runtime.Gosched()
		h.requestDeferredTerminate()
		runtime.Gosched()
		h.terminalQuit.Store(uint32(terminalQuitFatal))
		runtime.Gosched()
		h.shutdownSync()
		return nil
	})
	wg.Wait()
	if err != nil {
		t.Fatalf("runWithPlatform: %v", err)
	}
}

// TestCanRunPlatformCallbackNowDefersWhenHostBusy verifies G-R3-P2-4:
// wrapPlatformCallback defers execution via postExternal whenever the attached
// realAppHost is in any busy side-effect phase (openingWinDepth, gpuOpDepth,
// zeroWinSettling, hostCallbackDepth, or window txDepth) and runs cleanly once
// drained at the top-level safepoint.
func TestCanRunPlatformCallbackNowDefersWhenHostBusy(t *testing.T) {
	phases := []struct {
		name  string
		enter func(h *realAppHost, w *Window)
		leave func(h *realAppHost, w *Window)
	}{
		{
			name:  "openingWinDepth",
			enter: func(h *realAppHost, _ *Window) { h.openingWinDepth++ },
			leave: func(h *realAppHost, _ *Window) { h.openingWinDepth-- },
		},
		{
			name:  "gpuOpDepth",
			enter: func(h *realAppHost, _ *Window) { h.gpuOpDepth++ },
			leave: func(h *realAppHost, _ *Window) { h.gpuOpDepth-- },
		},
		{
			name:  "zeroWinSettling",
			enter: func(h *realAppHost, _ *Window) { h.zeroWinSettling = true },
			leave: func(h *realAppHost, _ *Window) { h.zeroWinSettling = false },
		},
		{
			name:  "hostCallbackDepth",
			enter: func(h *realAppHost, _ *Window) { h.hostCallbackDepth++ },
			leave: func(h *realAppHost, _ *Window) { h.hostCallbackDepth-- },
		},
		{
			name:  "windowTxDepth",
			enter: func(_ *realAppHost, w *Window) { w.host.txDepth++ },
			leave: func(_ *realAppHost, w *Window) { w.host.txDepth-- },
		},
	}

	for _, tc := range phases {
		t.Run(tc.name, func(t *testing.T) {
			base := newFakeRealPlatform()
			plat := &r2SysEnvRealPlatform{
				fakeRealPlatform: base,
				locale:           platform.LocaleSnapshot{Languages: []string{"en-US"}, RegionalFormat: "en-US"},
			}
			gpuBE := &fakeGPUBackend{}
			app := NewApp()
			var prefEvents int
			err := app.runWithPlatform(plat, func() (gpuBackend, error) { return gpuBE, nil }, func(a *App) error {
				w, werr := a.OpenWindow(WindowOptions{Width: 160, Height: 120}, Div())
				if werr != nil {
					return werr
				}
				a.OnSystemPreferencesChange(func(SystemPreferences) { prefEvents++ })
				h := a.host.Load()
				env := a.sysEnv.Load()

				if !a.canRunPlatformCallbackNow(env) {
					t.Fatal("canRunPlatformCallbackNow returned false at idle safepoint")
				}
				tc.enter(h, w)
				if a.canRunPlatformCallbackNow(env) {
					t.Fatalf("canRunPlatformCallbackNow returned true during %s", tc.name)
				}
				plat.prefs.Dark = true
				plat.onPrefsChanged()
				if prefEvents != 0 {
					t.Fatalf("platform callback ran synchronously during %s: events=%d", tc.name, prefEvents)
				}
				tc.leave(h, w)

				// Leaving the busy phase and draining external posts delivers the deferred callback once.
				base.drainPosts()
				if prefEvents != 1 {
					t.Fatalf("deferred platform callback did not run at safepoint after %s: events=%d, want 1", tc.name, prefEvents)
				}
				return nil
			})
			if err != nil {
				t.Fatalf("runWithPlatform: %v", err)
			}
		})
	}
}
