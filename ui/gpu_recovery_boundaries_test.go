package ui

import (
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
)

func solidTestRGBA(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	if len(img.Pix) >= 4 {
		img.Pix[0], img.Pix[1], img.Pix[2], img.Pix[3] = c.R, c.G, c.B, c.A
	}
	return img
}

func captureStderrDuring(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stderr
	f, err := os.CreateTemp(t.TempDir(), "stderr-*")
	if err != nil {
		t.Fatalf("os.CreateTemp: %v", err)
	}
	os.Stderr = f
	t.Cleanup(func() {
		os.Stderr = orig
		_ = f.Close()
	})

	func() {
		defer func() {
			os.Stderr = orig
		}()
		fn()
	}()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("stderr seek: %v", err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("stderr read: %v", err)
	}
	_ = f.Close()
	return string(data)
}

func waitAppCond(app *App, plat *scriptedPlatform, timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			return false
		}
		reply := make(chan bool, 1)
		app.Post(func() { reply <- cond() })
		select {
		case ok := <-reply:
			if ok {
				return true
			}
		case <-plat.quitCh:
			return false
		case <-time.After(rem):
			return false
		}
		select {
		case <-plat.quitCh:
			return false
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func postOnApp(app *App, plat *scriptedPlatform, timeout time.Duration, fn func()) bool {
	done := make(chan struct{})
	app.Post(func() {
		defer close(done)
		fn()
	})
	select {
	case <-done:
		return true
	case <-plat.quitCh:
		return false
	case <-time.After(timeout):
		return false
	}
}

func waitSignalOrQuit(ch <-chan struct{}, plat *scriptedPlatform, timeout time.Duration) bool {
	select {
	case <-ch:
		return true
	case <-plat.quitCh:
		return false
	case <-time.After(timeout):
		return false
	}
}

type testNativeSignal struct {
	ch           chan struct{}
	signals      atomic.Int32
	wokeBySignal atomic.Bool
	timedOut     atomic.Bool
	onWait       func()
	once         sync.Once
}

func newTestNativeSignal(onWait func()) *testNativeSignal {
	return &testNativeSignal{ch: make(chan struct{}, 1), onWait: onWait}
}

func (s *testNativeSignal) Signal() {
	s.signals.Add(1)
	select {
	case s.ch <- struct{}{}:
	default:
	}
}

func (s *testNativeSignal) Reset() {
	select {
	case <-s.ch:
	default:
	}
}

func (s *testNativeSignal) WaitOnUIThread(timeout time.Duration) bool {
	if s.onWait != nil {
		s.once.Do(s.onWait)
	}
	select {
	case <-s.ch:
		s.wokeBySignal.Store(true)
		return true
	case <-time.After(timeout):
		s.timedOut.Store(true)
		return false
	}
}

type sentinelPresentFrame struct{ id int }

func (*sentinelPresentFrame) BeforePresent() {}

type presentSentinelTracker struct {
	*scriptedWindow
	mu        sync.Mutex
	completed []platform.PresentationFrame
}

func (p *presentSentinelTracker) PreparePresent() platform.PresentationFrame {
	return &sentinelPresentFrame{id: -1}
}

func (p *presentSentinelTracker) CompletePresent(frame platform.PresentationFrame, _ bool) {
	p.mu.Lock()
	p.completed = append(p.completed, frame)
	p.mu.Unlock()
}

func (p *presentSentinelTracker) completedCount(target platform.PresentationFrame) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, f := range p.completed {
		if f == target {
			n++
		}
	}
	return n
}

type activatingScriptedWindow struct {
	*scriptedWindow
}

func (w *activatingScriptedWindow) Activate() {
	w.scriptedWindow.Activate()
	if w.scriptedWindow.h != nil {
		w.scriptedWindow.h.VisibilityChanged(true)
	}
}

func (s *testNativeSignal) Close() {}

func TestBeta1Pkg3_R19_01_SceneContentErrorBoundariesDualExecutor(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	const maxImgDim = 8192

	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			t.Run("8192_passes_8193_reports_once_without_recovery_then_recovers", func(t *testing.T) {
				var (
					devMu   sync.Mutex
					devices []*webgputest.Device
				)
				backend := newWebGPUTestFactoryBackend(func() webgpu.Device {
					d := webgputest.New()
					d.Strict = true
					devMu.Lock()
					devices = append(devices, d)
					devMu.Unlock()
					return d
				})

				imgOK := NewImage(solidTestRGBA(maxImgDim, 1, color.RGBA{R: 255, A: 255}))
				imgBad := NewImage(solidTestRGBA(maxImgDim+1, 1, color.RGBA{G: 255, A: 255}))
				var curImg atomic.Pointer[ImageData]
				curImg.Store(imgOK)

				var view View
				view = newView(func(*Cx) Element {
					return Div().Width(80).Height(40).Child(
						Image(curImg.Load()).Width(40).Height(20),
					)
				})

				plat := newScriptedPlatform()
				var (
					errMu sync.Mutex
					errs  []error
				)
				var win *Window
				var initEpoch uint64
				var initSurfGen uint64
				var failedSnap, recoveredSnap bool

				doneCh := make(chan struct{})
				var closeOnce sync.Once
				err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(err error) {
						errMu.Lock()
						errs = append(errs, err)
						errMu.Unlock()
					})
					win = app.OpenWindow(WindowOptions{Title: "R19-01", Width: 200, Height: 120}, view)
					go func() {
						defer closeOnce.Do(func() { close(doneCh) })
						if !waitAppCond(app, plat, 3*time.Second, func() bool {
							return win.rt != nil && win.rt.surfaceState == surfaceReady && !win.rt.visualStale && win.rt.visualGen >= 1
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if !postOnApp(app, plat, 2*time.Second, func() {
							initEpoch = app.deviceEpoch
							initSurfGen = win.rt.surfaceGen
							curImg.Store(imgBad)
							win.rt.invalidate(view)
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if !waitAppCond(app, plat, 3*time.Second, func() bool {
							errMu.Lock()
							n := len(errs)
							errMu.Unlock()
							return n >= 1 && !win.rt.visualStale
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						// Confirm no follow-up retries spin on the next tick.
						select {
						case <-plat.quitCh:
							return
						case <-time.After(25 * time.Millisecond):
						}
						if !postOnApp(app, plat, 2*time.Second, func() {
							failedSnap = app.gpuState == gpuStateReady &&
								app.gpuRecoveries == 0 &&
								app.gpuRecoveryStart.IsZero() &&
								app.deviceEpoch == initEpoch &&
								win.rt.surfaceRetries == 0 &&
								win.rt.surfaceGen == initSurfGen &&
								win.rt.surfaceState == surfaceReady &&
								!win.rt.visualStale

							curImg.Store(imgOK)
							win.rt.invalidate(view)
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if !waitAppCond(app, plat, 3*time.Second, func() bool {
							return win.rt != nil && !win.rt.visualStale && win.rt.visualGen >= 3 &&
								win.rt.surfaceGen == initSurfGen && app.deviceEpoch == initEpoch
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						postOnApp(app, plat, 2*time.Second, func() {
							recoveredSnap = app.gpuState == gpuStateReady &&
								app.gpuRecoveries == 0 &&
								app.gpuRecoveryStart.IsZero() &&
								app.deviceEpoch == initEpoch &&
								win.rt.surfaceRetries == 0
							app.Quit()
						})
					}()
				})
				<-doneCh
				if err != nil {
					t.Fatalf("Run = %v, want nil", err)
				}
				errMu.Lock()
				gotErrs := append([]error(nil), errs...)
				errMu.Unlock()
				if len(gotErrs) != 1 {
					t.Fatalf("OnError count = %d (%v), want exactly 1 (must not spin-retry scene content error)", len(gotErrs), gotErrs)
				}
				if !errors.Is(gotErrs[0], gpu.ErrSceneContent) {
					t.Fatalf("OnError[0] = %v, want errors.Is(gpu.ErrSceneContent)", gotErrs[0])
				}
				var ge *GPUError
				if errors.As(gotErrs[0], &ge) {
					t.Fatalf("OnError[0] wrapped as *GPUError (%+v), want non-recovery scene content error", ge)
				}
				if !failedSnap {
					t.Fatal("8193 image altered recovery budget, surfaceGen/deviceEpoch, or left visualStale=true")
				}
				if !recoveredSnap {
					t.Fatal("recovering back to 8192 image did not present cleanly on original surfaceGen/deviceEpoch")
				}
				devMu.Lock()
				devCount := len(devices)
				for i, d := range devices {
					if len(d.Violations) > 0 {
						t.Errorf("device %d Strict violations: %v", i, d.Violations)
					}
				}
				devMu.Unlock()
				if devCount != 1 {
					t.Fatalf("devices created = %d, want 1 (scene content error must not reset device)", devCount)
				}
			})

			t.Run("real_device_lost_still_triggers_recovery_even_with_8193_image", func(t *testing.T) {
				var (
					devMu   sync.Mutex
					devices []*webgputest.Device
				)
				backend := newWebGPUTestFactoryBackend(func() webgpu.Device {
					d := webgputest.New()
					d.Strict = true
					devMu.Lock()
					devices = append(devices, d)
					devMu.Unlock()
					return d
				})

				imgOK := NewImage(solidTestRGBA(maxImgDim, 1, color.RGBA{R: 255, A: 255}))
				imgBad := NewImage(solidTestRGBA(maxImgDim+1, 1, color.RGBA{G: 255, A: 255}))
				var curImg atomic.Pointer[ImageData]
				curImg.Store(imgOK)

				var view View
				view = newView(func(*Cx) Element {
					return Div().Width(80).Height(40).Child(
						Image(curImg.Load()).Width(40).Height(20),
					)
				})

				plat := newScriptedPlatform()
				var win *Window
				var initEpoch uint64
				var recoveredAfterLoss bool

				err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, threaded, nil, nil, nil, func(app *App) {
					app.OnError(func(error) {})
					win = app.OpenWindow(WindowOptions{Title: "R19-01-Loss", Width: 200, Height: 120}, view)
					go func() {
						if !waitAppCond(app, plat, 3*time.Second, func() bool {
							return win.rt != nil && win.rt.surfaceState == surfaceReady && !win.rt.visualStale
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if !postOnApp(app, plat, 2*time.Second, func() {
							initEpoch = app.deviceEpoch
							devMu.Lock()
							d0 := devices[0]
							devMu.Unlock()
							d0.LoseDevice()
							// Even while drawing 8193, real DeviceLost must trigger recovery.
							curImg.Store(imgBad)
							win.rt.invalidate(view)
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if !waitAppCond(app, plat, 3*time.Second, func() bool {
							devMu.Lock()
							n := len(devices)
							devMu.Unlock()
							return app.deviceEpoch > initEpoch && n >= 2
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if !postOnApp(app, plat, 2*time.Second, func() {
							curImg.Store(imgOK)
							win.rt.invalidate(view)
						}) {
							app.Post(func() { app.Quit() })
							return
						}
						if waitAppCond(app, plat, 3*time.Second, func() bool {
							return win.rt != nil && win.rt.surfaceState == surfaceReady && !win.rt.visualStale &&
								app.gpuRecoveries == 0 && app.gpuRecoveryStart.IsZero()
						}) {
							recoveredAfterLoss = true
						}
						app.Post(func() { app.Quit() })
					}()
				})
				if err != nil {
					t.Fatalf("Run = %v, want nil", err)
				}
				if !recoveredAfterLoss {
					t.Fatal("real DeviceLost did not override ErrSceneContent and recover onto replacement device")
				}
			})
		})
	}
}

func TestBeta1Pkg3_R30_01_InlineRecoverySnapshotAndOnErrorCloseWindow(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")

	t.Run("per_window_OnError_closing_W1_does_not_panic_or_skip_W2_recreate", func(t *testing.T) {
		plat := newScriptedPlatform()
		var inRecovery atomic.Bool
		var failPhase atomic.Bool
		gpuBackend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if inRecovery.Load() && failPhase.Load() && (target.MetalLayer == 1 || target.MetalLayer == 2) {
					return nil, webgpu.ForceStage(webgpu.StageSurface, fmt.Errorf("surface fail window %d", target.MetalLayer))
				}
				return &scriptedSurface{}, nil
			},
		}

		var (
			w1, w2, w3  *Window
			errMsgs     []string
			w1Closed    bool
			w2Recovered bool
			w3Ready     bool
		)
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpuBackend, false, nil, nil, nil, func(app *App) {
			app.OnError(func(err error) {
				errMsgs = append(errMsgs, err.Error())
				if strings.Contains(err.Error(), "surface fail window 1") && w1 != nil && w1.rt != nil && !w1.rt.closed {
					// Mutates app.windows synchronously inside OnError.
					w1.Close()
				}
			})
			v := newView(func(*Cx) Element { return Div() })
			w1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, v)
			w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, v)
			w3 = app.OpenWindow(WindowOptions{Title: "W3", Width: 200, Height: 120}, v)
			app.Post(func() {
				inRecovery.Store(true)
				failPhase.Store(true)
				app.dispatchDeviceRecovery(gpuOpenOptions{})
				// After dispatchDeviceRecovery finishes: gpuRecovering cleared, W1 closed without
				// retry scheduled, W2 did NOT get skipped and scheduled surface recreate, W3 ready.
				w1Closed = w1.rt.closed && w1.rt.cancelSurfaceRetry == nil
				w3Ready = w3.rt.surfaceState == surfaceReady && !w3.rt.closed
				if w2.rt.closed || w2.rt.surfaceState != surfaceRecovering || w2.rt.cancelSurfaceRetry == nil {
					t.Errorf("W2 state right after recovery: closed=%v state=%v cancelRetry=%v",
						w2.rt.closed, w2.rt.surfaceState, w2.rt.cancelSurfaceRetry != nil)
				}
				// Allow W2's scheduled surface recreate timer (~100ms) to succeed.
				failPhase.Store(false)
				go func() {
					if waitAppCond(app, plat, 2*time.Second, func() bool {
						return w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale
					}) {
						w2Recovered = true
					}
					app.Post(func() { app.Quit() })
				}()
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !w1Closed || !w3Ready || !w2Recovered {
			t.Fatalf("post-recovery invariants failed: w1Closed=%v w3Ready=%v w2Recovered=%v", w1Closed, w3Ready, w2Recovered)
		}
		joined := strings.Join(errMsgs, " | ")
		if !strings.Contains(joined, "surface fail window 1") || !strings.Contains(joined, "surface fail window 2") {
			t.Fatalf("OnError missed window errors when W1 closed inline: %q", joined)
		}
	})

	t.Run("globalErr_OnError_closing_last_window_stops_recovery_cleanly", func(t *testing.T) {
		plat := newScriptedPlatform()
		var failGlobal atomic.Bool
		gpuBackend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if failGlobal.Load() && target.MetalLayer == 2 {
					return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("global device loss on W2"))
				}
				return &scriptedSurface{}, nil
			},
		}

		var w1, w2 *Window
		var onErrCount int
		var epochBeforeClose uint64
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpuBackend, false, nil, nil, nil, func(app *App) {
			app.SetQuitOnLastWindowClosed(false)
			app.OnError(func(error) {
				onErrCount++
				epochBeforeClose = app.deviceEpoch
				if w1.rt.surface != nil || w1.rt.surfaceState != surfaceRecovering {
					t.Errorf("W1 not rolled back before OnError: surface=%v state=%v", w1.rt.surface, w1.rt.surfaceState)
				}
				w1.Close()
				w2.Close()
			})
			v := newView(func(*Cx) Element { return Div() })
			w1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, v)
			w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, v)
			app.Post(func() {
				failGlobal.Store(true)
				app.recoverGPU()
				// Run after any recovery incorrectly posted by the failed batch.
				app.Post(func() {
					if app.deviceEpoch != epochBeforeClose+1 || !app.gpuRecoveryStart.IsZero() || app.gpuRecovering {
						t.Errorf("after last close: epoch=%d want %d, start=%v recovering=%v",
							app.deviceEpoch, epochBeforeClose+1, app.gpuRecoveryStart, app.gpuRecovering)
					}
					app.Quit()
				})
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil (closing all windows in global OnError must not trigger Fatal)", err)
		}
		if onErrCount != 1 {
			t.Fatalf("onErrCount = %d, want 1 (no further recovery after all windows closed)", onErrCount)
		}
	})
}

func injectDeviceLoss(w *Window) {
	rt := w.rt
	rt.applyRenderReceipt(renderReceipt{
		window:      rt,
		generation:  rt.presented.gen,
		surfaceGen:  rt.surfaceGen,
		deviceEpoch: rt.app.deviceEpoch,
		outcome:     renderFailed,
		err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("render device lost")),
	}, false)
}

func TestBeta1Pkg3_InlineRecoveryWithOnlyOccludedSurvivor(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	rebuildLoss := errors.New("device lost rebuilding B")
	backend := &scriptedGPUBackend{
		allowSWFallback: false,
		newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, call int) (gpuSurface, error) {
			if target.MetalLayer == 1 && call > 1 {
				return nil, webgpu.ForceStage(webgpu.StageDeviceLost, rebuildLoss)
			}
			return &scriptedSurface{}, nil
		},
	}
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, false, nil, nil, nil, func(app *App) {
		now := time.Unix(20_000, 0)
		app.clock = &now
		v := newView(func(*Cx) Element { return Div() })
		wB := app.OpenWindow(WindowOptions{Title: "VisibleB"}, v)
		wA := app.OpenWindow(WindowOptions{Title: "OccludedA"}, v)
		occA := &occludedScriptedWindow{scriptedWindow: plat.windows[1]}
		occA.occ.Store(true)
		wA.rt.plat = occA
		app.OnError(func(err error) {
			if errors.Is(err, rebuildLoss) {
				wB.Close()
			}
		})
		app.Post(func() {
			injectDeviceLoss(wB)
			if !wB.rt.closed || wA.rt.surfaceState != surfaceRecovering || app.gpuRecoveryStart.IsZero() {
				t.Error("closing B after the failed batch did not leave A recovering with an active budget")
			}
			// The retry posted by the failed batch runs before this check.
			app.Post(func() {
				if wA.rt.surface == nil || wA.rt.surfaceState != surfaceReady || !wA.rt.awaitingRecoveryPresent ||
					wA.rt.canSubmitFrame(wA.rt.presented, false) || !app.gpuRecoveryStart.IsZero() {
					t.Errorf("occluded A after retry: state=%v awaiting=%v start=%v",
						wA.rt.surfaceState, wA.rt.awaitingRecoveryPresent, app.gpuRecoveryStart)
				}
				now = now.Add(11 * time.Second)
				occA.occ.Store(false)
				epoch := app.deviceEpoch
				injectDeviceLoss(wA)
				if app.deviceEpoch != epoch+1 || !app.gpuRecoveryStart.Equal(now) {
					t.Errorf("fresh loss: epoch=%d want %d, start=%v want %v", app.deviceEpoch, epoch+1, app.gpuRecoveryStart, now)
				}
				app.Post(func() {
					if app.gpuState != gpuStateReady || wA.rt.closed || wA.rt.surfaceState != surfaceReady ||
						wA.rt.awaitingRecoveryPresent || wA.rt.visualStale || !app.gpuRecoveryStart.IsZero() {
						t.Error("A did not present and finish recovery after the independent loss at +11s")
					}
					app.Quit()
				})
			})
		})
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
}

func TestBeta1Pkg3_DeviceLossOnErrorClosesWindow(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	for _, tc := range []struct {
		name    string
		reopen  bool
		sibling bool
	}{
		{name: "close_last"},
		{name: "close_last_and_open_W2", reopen: true},
		{name: "keep_W2_in_same_epoch", sibling: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &scriptedGPUBackend{}
			err := runWithPlatform(AppOptions{}, newScriptedPlatform(), testFonts(t), backend, false, nil, nil, nil, func(app *App) {
				app.SetQuitOnLastWindowClosed(false)
				v := newView(func(*Cx) Element { return Div() })
				w1 := app.OpenWindow(WindowOptions{Title: "W1"}, v)
				var w2 *Window
				if tc.sibling {
					w2 = app.OpenWindow(WindowOptions{Title: "W2"}, v)
				}
				var surface gpuSurface
				var gen uint64
				app.OnError(func(error) {
					w1.Close()
					if tc.reopen {
						w2 = app.OpenWindow(WindowOptions{Title: "W2"}, v)
					}
					if w2 != nil {
						surface, gen = w2.rt.surface, w2.rt.surfaceGen
					}
				})
				app.Post(func() {
					defer app.Quit()
					epoch := app.deviceEpoch
					injectDeviceLoss(w1)
					if !w1.rt.closed || app.deviceEpoch != epoch+1 || backend.resets != 1 || app.gpuRecovering {
						t.Errorf("after OnError: W1 closed=%v epoch=%d want %d, resets=%d recovering=%v",
							w1.rt.closed, app.deviceEpoch, epoch+1, backend.resets, app.gpuRecovering)
					}
					if tc.sibling {
						if app.gpuRecoveryStart.IsZero() || w2.rt.surface == nil || w2.rt.surface == surface ||
							w2.rt.surfaceGen != gen+1 || !w2.rt.awaitingRecoveryPresent {
							t.Error("same-epoch device loss did not rebuild the surviving W2")
						}
						return
					}
					if !app.gpuRecoveryStart.IsZero() {
						t.Errorf("old receipt restarted recovery after last close: %v", app.gpuRecoveryStart)
					}
					if tc.reopen && (w2 == nil || w2.rt.closed || surface == nil || w2.rt.surface != surface ||
						w2.rt.surfaceGen != gen || w2.rt.surfaceState != surfaceReady || w2.rt.awaitingRecoveryPresent) {
						t.Error("old receipt disturbed the new W2 surface")
					}
				})
			})
			if err != nil {
				t.Fatalf("Run = %v, want nil", err)
			}
		})
	}
}

func TestBeta1Pkg3_R19_02_R30_03_ThreadedGlobalRecoveryFailureSurvivesFirstWindowClose(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")

	t.Run("closing_W1_while_cmdRecoverGPU_fails_drives_surviving_W2_recovery_to_ready", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			phase         atomic.Int32 // 0=init, 1=rec#1 (block W1 & lose), 2=rec#2 (succeed W2)
			triggerLoss   atomic.Bool
			w1BlockOnce   sync.Once
			w1Blocking    = make(chan struct{})
			releaseW1Once sync.Once
			releaseW1     = make(chan struct{})
		)
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				switch phase.Load() {
				case 0:
					return &scriptedSurface{
						renderFn: func() error {
							if target.MetalLayer == 1 && triggerLoss.CompareAndSwap(true, false) {
								phase.Store(1)
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("initial render loss"))
							}
							return nil
						},
					}, nil
				case 1:
					if target.MetalLayer == 1 {
						w1BlockOnce.Do(func() { close(w1Blocking) })
						<-releaseW1
						return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("recovery#1 device lost on closing W1"))
					}
					return &scriptedSurface{}, nil
				default:
					return &scriptedSurface{}, nil
				}
			},
		}

		var w1, w2 *Window
		var w2Recovered bool
		var epochAfter uint64

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			v := newView(func(*Cx) Element { return Div() })
			w1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, v)
			w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, v)

			go func() {
				defer releaseW1Once.Do(func() { close(releaseW1) })
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return w1.rt != nil && w1.rt.surfaceState == surfaceReady && !w1.rt.visualStale &&
						w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !postOnApp(app, plat, 2*time.Second, func() {
					triggerLoss.Store(true)
					w1.rt.invalidate(v)
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				// Wait until cmdRecoverGPU enters newSurface(W1) in phase 1.
				if !waitSignalOrQuit(w1Blocking, plat, 5*time.Second) {
					app.Post(func() { app.Quit() })
					return
				}
				// Close W1 on UI thread BEFORE unblocking cmdRecoverGPU's global failure!
				if !postOnApp(app, plat, 2*time.Second, func() {
					w1.Close()
					phase.Store(2)
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				releaseW1Once.Do(func() { close(releaseW1) })

				if waitAppCond(app, plat, 5*time.Second, func() bool {
					return w2.rt != nil && !w2.rt.closed &&
						w2.rt.surfaceState == surfaceReady &&
						!w2.rt.visualStale &&
						app.gpuRecoveries == 0 &&
						app.gpuRecoveryStart.IsZero()
				}) {
					postOnApp(app, plat, 2*time.Second, func() {
						epochAfter = app.deviceEpoch
						w2Recovered = true
						app.Quit()
					})
					return
				}
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !w2Recovered || epochAfter < 3 {
			t.Fatalf("W2 failed to continue recovery after W1 closed during global failure: w2Recovered=%v epochAfter=%d", w2Recovered, epochAfter)
		}
	})

	t.Run("closing_W1_under_exhausted_budget_still_terminates_surviving_W2_fatally", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			inRecovery    atomic.Bool
			triggerLoss   atomic.Bool
			w1BlockOnce   sync.Once
			w1Blocking    = make(chan struct{})
			releaseW1Once sync.Once
			releaseW1     = make(chan struct{})
		)
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if !inRecovery.Load() {
					return &scriptedSurface{
						renderFn: func() error {
							if target.MetalLayer == 1 && triggerLoss.CompareAndSwap(true, false) {
								inRecovery.Store(true)
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("initial device lost"))
							}
							return nil
						},
					}, nil
				}
				if target.MetalLayer == 1 {
					w1BlockOnce.Do(func() { close(w1Blocking) })
					<-releaseW1
				}
				return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("persistent global recovery failure"))
			},
		}

		var w1, w2 *Window
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			v := newView(func(*Cx) Element { return Div() })
			w1 = app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, v)
			w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, v)

			go func() {
				defer releaseW1Once.Do(func() { close(releaseW1) })
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return w1.rt != nil && w1.rt.surfaceState == surfaceReady && !w1.rt.visualStale &&
						w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !postOnApp(app, plat, 2*time.Second, func() {
					triggerLoss.Store(true)
					w1.rt.invalidate(v)
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !waitSignalOrQuit(w1Blocking, plat, 5*time.Second) {
					app.Post(func() { app.Quit() })
					return
				}
				postOnApp(app, plat, 2*time.Second, func() {
					w1.Close()
				})
			}()
		})
		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("Run err = %v, want fatal *GPUError{Stage: GPUStageDeviceLost}", err)
		}
		if w2 == nil || w2.rt == nil || !w2.rt.closed {
			t.Fatalf("surviving W2 was not closed during fatal termination after W1 closed")
		}
	})

	t.Run("stale_duplicate_epoch_and_inSyncWait_deferral_for_app_receipts", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			blockRecovery     atomic.Bool
			releaseRecovery   = make(chan struct{})
			releaseRecoveryDo sync.Once
			unblockRecovery   = func() { releaseRecoveryDo.Do(func() { close(releaseRecovery) }) }
		)
		defer unblockRecovery()
		var backend *scriptedGPUBackend
		backend = &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if blockRecovery.Load() {
					// Hold cmdRecoverGPU on the render thread until the test asserts
					// app.gpuRecoveries == 1, preventing a fast recovery completion
					// receipt from racing back into the same drainReceiptsMode loop
					// and resetting app.gpuRecoveries to 0 before the assertion runs.
					<-releaseRecovery
				}
				return &scriptedSurface{}, nil
			},
		}
		var onErrCalls int
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) { onErrCalls++ })
			v := newView(func(*Cx) Element { return Div() })
			w := app.OpenWindow(WindowOptions{Title: "EpochFilter", Width: 200, Height: 120}, v)
			app.Post(func() {
				defer unblockRecovery()
				te := app.executor.(*threadedRenderExecutor)
				app.deviceEpoch = 5
				te.mu.Lock()
				te.deviceEpoch = 5
				te.mu.Unlock()
				_ = w

				// 1. Stale epoch (4 < 5) must be ignored completely.
				te.mu.Lock()
				te.pushReceiptLocked(renderReceipt{
					window:      nil,
					deviceEpoch: 4,
					outcome:     renderFailed,
					err:         webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("stale epoch")),
				})
				te.mu.Unlock()
				te.drainReceiptsMode(false)
				if app.deviceEpoch != 5 || onErrCalls != 0 || app.gpuRecoveries != 0 {
					t.Fatalf("stale receipt applied: epoch=%d onErr=%d recoveries=%d", app.deviceEpoch, onErrCalls, app.gpuRecoveries)
				}

				// 2. Two duplicate receipts for current epoch 5 in one drain + deferred during inSyncWait.
				te.mu.Lock()
				dupErr := webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("epoch 5 loss"))
				te.pushReceiptLocked(renderReceipt{window: nil, deviceEpoch: 5, outcome: renderFailed, err: dupErr})
				te.pushReceiptLocked(renderReceipt{window: nil, deviceEpoch: 5, outcome: renderFailed, err: dupErr})
				te.mu.Unlock()

				// inSyncWait=true must defer both instead of running recovery reentrantly.
				te.drainReceiptsMode(true)
				if app.deviceEpoch != 5 || onErrCalls != 0 {
					t.Fatalf("inSyncWait ran handleDeviceRecoveryFailure early: epoch=%d onErr=%d", app.deviceEpoch, onErrCalls)
				}

				// Top-level drain executes first receipt (advancing epoch 5 -> 6) and drops duplicate epoch 5.
				blockRecovery.Store(true)
				te.drainReceiptsMode(false)
				if app.deviceEpoch != 6 || onErrCalls != 1 || app.gpuRecoveries != 1 {
					t.Fatalf("duplicate epoch handling: epoch=%d onErr=%d recoveries=%d, want 6/1/1",
						app.deviceEpoch, onErrCalls, app.gpuRecoveries)
				}
				unblockRecovery()
				app.Post(func() { app.Quit() })
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
	})

	t.Run("roundN_global_rollback_does_not_revoke_roundN1_pending_frame", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			stage          atomic.Int32 // 0=init, 1=roundN, 2=roundN+1
			cEnteredOnce   sync.Once
			cEntered       = make(chan struct{})
			releaseCOnce   sync.Once
			releaseC       = make(chan struct{})
			cFinishedOnce  sync.Once
			cFinished      = make(chan struct{})
			roundN1Entered atomic.Bool
		)
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				switch stage.Load() {
				case 0:
					return &scriptedSurface{}, nil
				case 1:
					switch target.MetalLayer {
					case 1:
						return &scriptedSurface{}, nil
					case 2:
						return nil, webgpu.ForceStage(webgpu.StageSurface, errors.New("B local fail in round N"))
					case 3:
						cEnteredOnce.Do(func() { close(cEntered) })
						<-releaseC
						defer cFinishedOnce.Do(func() { close(cFinished) })
						return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("C global fail in round N"))
					}
				case 2:
					roundN1Entered.Store(true)
					return &scriptedSurface{}, nil
				}
				return &scriptedSurface{}, nil
			},
		}

		var wA, wB, wC *Window
		var aPendingBeforeN1 bool
		var cPendingBeforeN1 bool
		var aGenBeforeN1 uint64
		var aEarlyCompletions, cEarlyCompletions int
		var spyA, spyC *presentSentinelTracker

		tokenA := &sentinelPresentFrame{id: 99}
		tokenC := &sentinelPresentFrame{id: 100}

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			v := newView(func(*Cx) Element { return Div() })
			wA = app.OpenWindow(WindowOptions{Title: "A", Width: 200, Height: 120}, v)
			wB = app.OpenWindow(WindowOptions{Title: "B", Width: 200, Height: 120}, v)
			wC = app.OpenWindow(WindowOptions{Title: "C", Width: 200, Height: 120}, v)

			go func() {
				defer releaseCOnce.Do(func() { close(releaseC) })
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return wA.rt != nil && wA.rt.surfaceState == surfaceReady && !wA.rt.visualStale &&
						wB.rt != nil && wB.rt.surfaceState == surfaceReady && !wB.rt.visualStale &&
						wC.rt != nil && wC.rt.surfaceState == surfaceReady && !wC.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}

				if !postOnApp(app, plat, 2*time.Second, func() {
					spyA = &presentSentinelTracker{scriptedWindow: plat.windows[0]}
					spyC = &presentSentinelTracker{scriptedWindow: plat.windows[2]}
					wA.rt.plat = spyA
					wC.rt.plat = spyC
					stage.Store(1)
					// Start Round N cmdRecoverGPU across [A, B, C].
					app.recoverGPUWithCause(&GPUError{Stage: GPUStageDeviceLost, Err: errors.New("start round N")})
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !waitSignalOrQuit(cEntered, plat, 5*time.Second) {
					app.Post(func() { app.Quit() })
					return
				}

				// While Round N is blocked in newSurface(C): simulate Round N+1 starting
				// on the UI thread with new pending frames on A and C!
				if !postOnApp(app, plat, 2*time.Second, func() {
					stage.Store(2)
					te := app.executor.(*threadedRenderExecutor)
					app.deviceEpoch++
					te.mu.Lock()
					te.deviceEpoch = app.deviceEpoch
					slotA := te.slots[wA.rt]
					slotC := te.slots[wC.rt]
					if slotA != nil {
						wA.rt.surfaceGen++
						slotA.surfaceGen = wA.rt.surfaceGen
						te.setSlotPermittedLocked(slotA, true)
						slotA.suspended = false
						slotA.pending = renderSubmission{window: wA.rt, generation: 99, presentFrame: tokenA}
						slotA.hasPending = true
					}
					if slotC != nil {
						wC.rt.surfaceGen++
						slotC.surfaceGen = wC.rt.surfaceGen
						te.setSlotPermittedLocked(slotC, true)
						slotC.suspended = false
						slotC.pending = renderSubmission{window: wC.rt, generation: 100, presentFrame: tokenC}
						slotC.hasPending = true
					}
					te.mu.Unlock()
				}) {
					app.Post(func() { app.Quit() })
					return
				}

				// Unblock Round N's global failure in C, wait for Round N rollback to finish,
				// then inspect slotA / slotC pending state & receipts.
				releaseCOnce.Do(func() { close(releaseC) })
				if !waitSignalOrQuit(cFinished, plat, 5*time.Second) {
					app.Post(func() { app.Quit() })
					return
				}
				// Synchronize with render thread using a screenshot barrier so Round N's
				// cmdRecoverGPU has completely exited its rollback lock before we inspect.
				shotDone := make(chan struct{})
				if !postOnApp(app, plat, 2*time.Second, func() {
					te := app.executor.(*threadedRenderExecutor)
					te.renderScreenshot(wA.rt, nil, func(*image.RGBA, error) { close(shotDone) })
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !waitSignalOrQuit(shotDone, plat, 5*time.Second) {
					app.Post(func() { app.Quit() })
					return
				}
				postOnApp(app, plat, 2*time.Second, func() {
					te := app.executor.(*threadedRenderExecutor)
					// Explicitly flush any receipts emitted during Round N rollback BEFORE Quit
					// so any bogus renderRevoked for tokenA/tokenC would CompletePresent immediately.
					te.drainReceiptsMode(false)
					aEarlyCompletions = spyA.completedCount(tokenA)
					cEarlyCompletions = spyC.completedCount(tokenC)
					te.mu.Lock()
					if sa := te.slots[wA.rt]; sa != nil && sa.hasPending {
						aPendingBeforeN1 = sa.pending.presentFrame == tokenA
						aGenBeforeN1 = sa.pending.generation
					}
					if sc := te.slots[wC.rt]; sc != nil && sc.hasPending {
						cPendingBeforeN1 = sc.pending.presentFrame == tokenC && sc.pending.generation == 100
					}
					te.mu.Unlock()
					app.Quit()
				})
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if roundN1Entered.Load() {
			t.Log("note: Round N+1 surface open ran alongside screenshot barrier")
		}
		if !aPendingBeforeN1 || aGenBeforeN1 != 99 {
			t.Fatalf("Round N rollback wrongly revoked Round N+1 pending frame on A: pending=%v gen=%d", aPendingBeforeN1, aGenBeforeN1)
		}
		if !cPendingBeforeN1 {
			t.Fatal("Round N openSlotSurfaceMode wrongly revoked Round N+1 pending frame on C")
		}
		if aEarlyCompletions != 0 || cEarlyCompletions != 0 {
			t.Fatalf("Round N prematurely completed Round N+1 sentinel tokens: A=%d C=%d", aEarlyCompletions, cEarlyCompletions)
		}
	})

	t.Run("hidden_window_after_rollback_does_not_clear_exhausted_recovery_budget", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			phase        atomic.Int32 // 0=init, 1=rec#3 (A opens, B fails globally)
			triggerLoss  atomic.Bool
			bClosedInErr atomic.Bool
			errCount     atomic.Int32
			sawRecKeep   atomic.Bool
		)
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if phase.Load() == 0 {
					return &scriptedSurface{
						renderFn: func() error {
							if target.MetalLayer == 2 && triggerLoss.CompareAndSwap(true, false) {
								phase.Store(1)
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("B lost at recovery limit"))
							}
							return nil
						},
					}, nil
				}
				if target.MetalLayer == 1 {
					return &scriptedSurface{}, nil
				}
				return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("B global fail during 3rd recovery"))
			},
		}

		var wA, wB *Window
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(err error) {
				n := errCount.Add(1)
				if n >= 2 && wB != nil && wB.rt != nil && !wB.rt.closed && bClosedInErr.CompareAndSwap(false, true) {
					wB.Close()
					// Closing visible B while hidden A's rollback surfaceReady was deferred
					// must NOT treat A as ready or reset gpuRecoveries to 0!
					if app.gpuRecoveries > 0 && !app.gpuRecoveryStart.IsZero() && wA.rt.surfaceState == surfaceRecovering {
						sawRecKeep.Store(true)
					}
				}
			})
			v := newView(func(*Cx) Element { return Div() })
			wA = app.OpenWindow(WindowOptions{Title: "HiddenA", Width: 200, Height: 120, Hidden: true}, v)
			wB = app.OpenWindow(WindowOptions{Title: "VisibleB", Width: 200, Height: 120}, v)

			go func() {
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return wA.rt != nil && wA.rt.surfaceState == surfaceReady &&
						wB.rt != nil && wB.rt.surfaceState == surfaceReady && !wB.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				postOnApp(app, plat, 2*time.Second, func() {
					// Pre-seed budget so the next recovery enters the 3rd hardware attempt.
					app.gpuRecoveries = maxDeviceRecoveries - 1
					app.gpuRecoveryStart = app.now().Add(-10 * time.Millisecond)
					app.gpuRecovered = app.now()
					triggerLoss.Store(true)
					wB.rt.invalidate(v)
				})
			}()
		})
		var ge *GPUError
		if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
			t.Fatalf("Run err = %v, want fatal *GPUError{Stage: GPUStageDeviceLost}", err)
		}
		if !bClosedInErr.Load() {
			t.Fatal("OnError did not observe global failure and close B")
		}
		if !sawRecKeep.Load() {
			t.Fatal("closing B cleared recovery budget or saw hidden A erroneously marked surfaceReady after rollback")
		}
		if wA == nil || wA.rt == nil || !wA.rt.closed {
			t.Fatal("hidden surviving window A was not terminated on exhausted recovery budget")
		}
	})

	t.Run("waitSyncResize_wakes_immediately_when_uiDrainScheduled_is_true_and_defers_OnError", func(t *testing.T) {
		plat := newScriptedPlatform()
		var failRec atomic.Bool
		allowRecOpen := make(chan struct{})
		var allowRecOnce sync.Once
		recDone := make(chan struct{})
		var recDoneOnce sync.Once
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if failRec.Load() {
					<-allowRecOpen
					if target.MetalLayer == 1 {
						defer recDoneOnce.Do(func() { close(recDone) })
						return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("sync wait global failure on W1"))
					}
				}
				return &scriptedSurface{}, nil
			},
		}

		sig := newTestNativeSignal(func() {
			// Unblock cmdRecoverGPU only while waitSyncResize is actively inside WaitOnUIThread.
			allowRecOnce.Do(func() { close(allowRecOpen) })
		})

		var w1, w2 *Window
		var onErrCalls atomic.Int32
		var waitedOK, deferredOK bool

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(error) { onErrCalls.Add(1) })
			// Install custom NativeSignal BEFORE OpenWindow starts the render thread (zero race).
			te := app.executor.(*threadedRenderExecutor)
			te.signal = sig

			v := newView(func(*Cx) Element { return Div() })
			w1 = app.OpenWindow(WindowOptions{Title: "SyncWait-W1", Width: 200, Height: 120}, v)
			w2 = app.OpenWindow(WindowOptions{Title: "SyncWait-W2", Width: 200, Height: 120}, v)

			go func() {
				defer allowRecOnce.Do(func() { close(allowRecOpen) })
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return w1.rt != nil && w1.rt.surfaceState == surfaceReady && !w1.rt.visualStale &&
						w2.rt != nil && w2.rt.surfaceState == surfaceReady && !w2.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				postOnApp(app, plat, 2*time.Second, func() {
					failRec.Store(true)
					app.deviceEpoch++
					te.mu.Lock()
					// Seed a stale deferred renderFailed receipt so waitSyncResize's initial
					// drainReceiptsMode(true) organically sets uiDrainScheduled = true -> needWake = false!
					te.receipts = append(te.receipts, renderReceipt{
						window:      nil,
						deviceEpoch: app.deviceEpoch - 1,
						outcome:     renderFailed,
						err:         errors.New("pre-seeded inSyncWait deferred receipt"),
					})
					slot2 := te.slots[w2.rt]
					slot2.pending = renderSubmission{window: w2.rt, generation: 77}
					slot2.hasPending = true
					te.mu.Unlock()

					// Queue cmdRecoverGPU before entering waitSyncResize; newSurface blocks on allowRecOpen
					// until sig.WaitOnUIThread executes onWait.
					te.recoverDevice([]windowTargetSnapshot{
						{window: w1.rt, surfaceGen: w1.rt.surfaceGen, target: w1.rt.refreshSurfaceTarget()},
						{window: w2.rt, surfaceGen: w2.rt.surfaceGen, target: w2.rt.refreshSurfaceTarget()},
					})

					waitedOK = te.waitSyncResize(w2.rt, 77, 1500*time.Millisecond)
					deferredOK = onErrCalls.Load() == 0

					if !waitSignalOrQuit(recDone, plat, 2*time.Second) {
						app.Quit()
						return
					}
					// Wait until cmdRecoverGPU pushes its App-level failure receipt, verify it is
					// still deferred during inSyncWait drain, then flush on top-level drain.
					te.drainReceiptsMode(true)
					if onErrCalls.Load() != 0 {
						t.Errorf("OnError ran inside drainReceiptsMode(true): calls=%d", onErrCalls.Load())
					}
					te.drainReceiptsMode(false)
					app.Quit()
				})
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !waitedOK || !sig.wokeBySignal.Load() || sig.timedOut.Load() || sig.signals.Load() == 0 {
			t.Fatalf("waitSyncResize did not wake cleanly by signal when uiDrainScheduled=true: waitedOK=%v wokeBySignal=%v timedOut=%v signals=%d",
				waitedOK, sig.wokeBySignal.Load(), sig.timedOut.Load(), sig.signals.Load())
		}
		if !deferredOK {
			t.Fatal("OnError executed reentrantly inside waitSyncResize instead of being deferred")
		}
		if onErrCalls.Load() == 0 {
			t.Fatal("deferred global failure receipt never reached OnError after top-level drain")
		}
	})

	t.Run("hidden_A_recovery_and_Activate_VisibilityChanged_does_not_retrigger_retry", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			phase        atomic.Int32 // 0=init, 1=batch recover (A opens, B fails locally), 2=heal B
			triggerRec   atomic.Bool
			allowAOnce   sync.Once
			allowA       = make(chan struct{})
			aOpeningGate = make(chan struct{})
			aOpenOnce    sync.Once
		)
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				switch phase.Load() {
				case 0:
					return &scriptedSurface{
						renderFn: func() error {
							if target.MetalLayer == 2 && triggerRec.CompareAndSwap(true, false) {
								phase.Store(1)
								return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("start batch recovery"))
							}
							return nil
						},
					}, nil
				case 1:
					if target.MetalLayer == 1 {
						aOpenOnce.Do(func() { close(aOpeningGate) })
						<-allowA
						return &scriptedSurface{}, nil
					}
					return nil, webgpu.ForceStage(webgpu.StageSurface, errors.New("B local fail in batch"))
				default:
					return &scriptedSurface{}, nil
				}
			},
		}

		var wA, wB *Window
		var gotBatchErr, activatedInFlight, recoveredReady bool

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.OnError(func(err error) {
				if strings.Contains(err.Error(), "B local fail in batch") && !gotBatchErr {
					gotBatchErr = true
					genBefore := wA.rt.surfaceGen
					epochBefore := app.deviceEpoch
					wA.Activate() // triggers VisibilityChanged(true) synchronously via activatingScriptedWindow
					phase.Store(2)
					if wA.rt.surfaceGen != genBefore || app.deviceEpoch != epochBefore || app.gpuState == gpuStateFatal {
						t.Errorf("OnError Activate changed state: gen %d->%d epoch %d->%d gpuState=%v",
							genBefore, wA.rt.surfaceGen, epochBefore, app.deviceEpoch, app.gpuState)
					}
				}
			})
			v := newView(func(*Cx) Element { return Div() })
			wA = app.OpenWindow(WindowOptions{Title: "HiddenA", Width: 200, Height: 120, Hidden: true}, v)
			wB = app.OpenWindow(WindowOptions{Title: "VisibleB", Width: 200, Height: 120}, v)

			go func() {
				defer allowAOnce.Do(func() { close(allowA) })
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return wA.rt != nil && wA.rt.surfaceState == surfaceReady &&
						wB.rt != nil && wB.rt.surfaceState == surfaceReady && !wB.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !postOnApp(app, plat, 2*time.Second, func() {
					wA.rt.plat = &activatingScriptedWindow{scriptedWindow: plat.windows[0]}
					wA.rt.surfaceRetries = maxWindowSurfaceRetries
					triggerRec.Store(true)
					wB.rt.invalidate(v)
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if !waitSignalOrQuit(aOpeningGate, plat, 5*time.Second) {
					app.Post(func() { app.Quit() })
					return
				}
				// Activate clears hidden before VisibilityChanged(true) while the
				// render thread is still opening A with no retries left.
				if !postOnApp(app, plat, 2*time.Second, func() {
					gen, epoch := wA.rt.surfaceGen, app.deviceEpoch
					wA.Activate()
					activatedInFlight = !wA.rt.surfaceRetryPausedForVisibility() &&
						wA.rt.surfaceState == surfaceRecovering && wA.rt.offThreadSurface &&
						wA.rt.surfaceGen == gen && app.deviceEpoch == epoch &&
						wA.rt.cancelSurfaceRetry == nil &&
						wA.rt.surfaceRetries == maxWindowSurfaceRetries &&
						!app.gpuRecovering && app.gpuState != gpuStateFatal
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				allowAOnce.Do(func() { close(allowA) })

				recoveredReady = waitAppCond(app, plat, 5*time.Second, func() bool {
					return gotBatchErr &&
						wA.rt != nil && wA.rt.surfaceState == surfaceReady &&
						wB.rt != nil && wB.rt.surfaceState == surfaceReady && !wB.rt.visualStale
				})
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !activatedInFlight || !gotBatchErr || !recoveredReady {
			t.Fatalf("batch recovery failed: activatedInFlight=%v gotBatchErr=%v recoveredReady=%v",
				activatedInFlight, gotBatchErr, recoveredReady)
		}
	})

	t.Run("occluded_A_handleSurfaceReady_clears_recovery_budget_for_future_fault", func(t *testing.T) {
		plat := newScriptedPlatform()
		var (
			phase        atomic.Int32 // 0=init, 1=A recreate (slow/ready) while B fails locally, 2=future device loss
			allowA       = make(chan struct{})
			allowAOnce   sync.Once
			failNextLoss atomic.Bool
		)
		backend := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				switch phase.Load() {
				case 0:
					return &scriptedSurface{}, nil
				case 1:
					if target.MetalLayer == 1 {
						<-allowA
						return &scriptedSurface{}, nil
					}
					return nil, webgpu.ForceStage(webgpu.StageSurface, errors.New("B local fail before close"))
				case 2:
					if failNextLoss.CompareAndSwap(true, false) {
						return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("fresh fault at +11s"))
					}
					return &scriptedSurface{}, nil
				default:
					return &scriptedSurface{}, nil
				}
			},
		}

		var wA, wB *Window
		var occWinA *occludedScriptedWindow
		now := time.Unix(20_000, 0)
		var bClosed atomic.Bool
		var recoveredAt11s bool

		err := runWithPlatform(AppOptions{}, plat, testFonts(t), backend, true, nil, nil, nil, func(app *App) {
			app.clock = &now
			app.OnError(func(err error) {
				if strings.Contains(err.Error(), "B local fail before close") && bClosed.CompareAndSwap(false, true) {
					wB.Close()
				}
			})
			v := newView(func(*Cx) Element { return Div() })
			wA = app.OpenWindow(WindowOptions{Title: "OccludedA", Width: 200, Height: 120}, v)
			wB = app.OpenWindow(WindowOptions{Title: "VisibleB", Width: 200, Height: 120}, v)

			go func() {
				defer allowAOnce.Do(func() { close(allowA) })
				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return wA.rt != nil && wA.rt.surfaceState == surfaceReady && !wA.rt.visualStale &&
						wB.rt != nil && wB.rt.surfaceState == surfaceReady && !wB.rt.visualStale
				}) {
					app.Post(func() { app.Quit() })
					return
				}

				if !postOnApp(app, plat, 2*time.Second, func() {
					occWinA = &occludedScriptedWindow{scriptedWindow: plat.windows[0]}
					occWinA.occ.Store(true)
					wA.rt.plat = occWinA
					app.gpuRecoveries = 1
					app.gpuRecoveryStart = now
					app.gpuRecovered = now
					phase.Store(1)

					// Queue B first so B hits a local surface error and closes in OnError
					// while A's recreateSurface is still in-flight behind allowA.
					wB.rt.surfaceGen++
					wB.rt.surfaceState = surfaceRecovering
					te := app.executor.(*threadedRenderExecutor)
					te.recreateSurface(wB.rt, wB.rt.surfaceGen, wB.rt.refreshSurfaceTarget())

					wA.rt.surfaceGen++
					wA.rt.surfaceState = surfaceRecovering
					wA.rt.awaitingRecoveryPresent = true
					wA.rt.offThreadSurface = true
					te.recreateSurface(wA.rt, wA.rt.surfaceGen, wA.rt.refreshSurfaceTarget())
				}) {
					app.Post(func() { app.Quit() })
					return
				}

				if !waitAppCond(app, plat, 5*time.Second, func() bool { return bClosed.Load() }) {
					app.Post(func() { app.Quit() })
					return
				}
				// Unblock A's surfaceReady AFTER B already closed; handleSurfaceReady(A)
				// must call maybeClearRecoveryState() and clear gpuRecoveryStart despite A being occluded.
				allowAOnce.Do(func() { close(allowA) })

				if !waitAppCond(app, plat, 5*time.Second, func() bool {
					return wA.rt != nil && wA.rt.surfaceState == surfaceReady &&
						app.gpuRecoveryStart.IsZero() && app.gpuRecoveries == 0
				}) {
					app.Post(func() { app.Quit() })
					return
				}

				// Advance clock by 11s (> 10s maxTotalRecoveryDuration) and trigger a new device fault:
				// must enjoy a fresh budget and recover to surfaceReady instead of terminating Fatally!
				if !postOnApp(app, plat, 2*time.Second, func() {
					now = now.Add(11 * time.Second)
					phase.Store(2)
					failNextLoss.Store(true)
					occWinA.occ.Store(false)
					app.recoverGPUWithCause(&GPUError{Stage: GPUStageDeviceLost, Err: errors.New("later device fault at +11s")})
				}) {
					app.Post(func() { app.Quit() })
					return
				}
				if waitAppCond(app, plat, 5*time.Second, func() bool {
					return wA.rt != nil && wA.rt.surfaceState == surfaceReady && !wA.rt.visualStale &&
						app.gpuState == gpuStateReady && app.gpuRecoveries == 0 && app.gpuRecoveryStart.IsZero()
				}) {
					recoveredAt11s = true
				}
				app.Post(func() { app.Quit() })
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil (old recovery clock leaked past handleSurfaceReady)", err)
		}
		if !recoveredAt11s {
			t.Fatal("occluded window failed to recover with a fresh budget 11s after handleSurfaceReady")
		}
	})
}

func TestBeta1Pkg3_R19_03_OutdatedLogicalFrameConfirmsSurfaceRecoveryAndStaleRejects(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	v := newView(func(*Cx) Element { return Div() })
	h := NewHeadless(v, HeadlessOptions{Width: 200, Height: 120})
	defer h.Close()

	h.do(func() {
		pw, err := plat.NewWindow(platform.WindowOptions{Title: "R19-03", Width: 200, Height: 120}, nil)
		if err != nil {
			t.Fatalf("NewWindow: %v", err)
		}
		h.app.plat = plat
		h.w.plat = pw
		// Advance presented frame to logical generation 3.
		h.w.invalidate(v)
		h.w.produceFrame(true)
		h.w.invalidate(v)
		h.w.produceFrame(true)
		h.w.invalidate(v)
		h.w.produceFrame(true)

		f := h.w.presented
		if f == nil || f.gen < 3 {
			t.Fatalf("expected presented.gen >= 3, got %v", f)
		}
		latestGen := f.gen
		outdatedLogicalGen := latestGen - 1

		h.w.visualGen = 1
		h.w.visualStale = true
		h.app.deviceEpoch = 4
		h.w.surfaceGen = 7
		h.w.surfaceState = surfaceReady
		h.w.surfaceRetries = 2
		h.w.awaitingRecoveryPresent = true
		h.app.gpuRecoveries = 1
		h.app.gpuRecoveryStart = h.app.now().Add(-500 * time.Millisecond)

		// Combination 1: stale deviceEpoch must NEVER clear recovery budget.
		h.w.applyRenderReceipt(renderReceipt{
			window:      h.w,
			generation:  latestGen,
			surfaceGen:  7,
			deviceEpoch: 3,
			outcome:     renderPresented,
		}, false)
		if h.w.surfaceRetries != 2 || !h.w.awaitingRecoveryPresent || h.app.gpuRecoveries != 1 || h.app.gpuRecoveryStart.IsZero() || h.w.visualGen != 1 {
			t.Fatalf("stale deviceEpoch receipt mutated state: retries=%d awaiting=%v rec=%d vis=%d",
				h.w.surfaceRetries, h.w.awaitingRecoveryPresent, h.app.gpuRecoveries, h.w.visualGen)
		}

		// Combination 2: stale surfaceGen must NEVER clear recovery budget.
		h.w.applyRenderReceipt(renderReceipt{
			window:      h.w,
			generation:  latestGen,
			surfaceGen:  6,
			deviceEpoch: 4,
			outcome:     renderPresented,
		}, false)
		if h.w.surfaceRetries != 2 || !h.w.awaitingRecoveryPresent || h.app.gpuRecoveries != 1 || h.app.gpuRecoveryStart.IsZero() || h.w.visualGen != 1 {
			t.Fatalf("stale surfaceGen receipt mutated state: retries=%d awaiting=%v rec=%d vis=%d",
				h.w.surfaceRetries, h.w.awaitingRecoveryPresent, h.app.gpuRecoveries, h.w.visualGen)
		}

		// Combination 3: outdated logical frame on CURRENT (deviceEpoch, surfaceGen)
		// MUST confirm surface recovery and clear budget, while keeping visualGen/visualStale intact!
		h.w.applyRenderReceipt(renderReceipt{
			window:      h.w,
			generation:  outdatedLogicalGen,
			surfaceGen:  7,
			deviceEpoch: 4,
			outcome:     renderPresented,
		}, false)
		if h.w.surfaceRetries != 0 || h.w.awaitingRecoveryPresent || h.app.gpuRecoveries != 0 || !h.app.gpuRecoveryStart.IsZero() {
			t.Fatalf("outdated logical frame on valid (epoch, surfaceGen) failed to clear recovery budget: retries=%d awaiting=%v rec=%d startZero=%v",
				h.w.surfaceRetries, h.w.awaitingRecoveryPresent, h.app.gpuRecoveries, h.app.gpuRecoveryStart.IsZero())
		}
		if h.w.visualGen != 1 || !h.w.visualStale {
			t.Fatalf("outdated logical frame prematurely updated visual state: visualGen=%d (want 1) visualStale=%v (want true)",
				h.w.visualGen, h.w.visualStale)
		}

		// When the latest logical frame presents afterwards, visualGen and visualStale update normally.
		h.w.applyRenderReceipt(renderReceipt{
			window:      h.w,
			generation:  latestGen,
			surfaceGen:  7,
			deviceEpoch: 4,
			outcome:     renderPresented,
		}, false)
		if h.w.visualGen != latestGen || h.w.visualStale {
			t.Fatalf("latest logical frame failed to advance visualGen=%d (want %d) or clear visualStale=%v",
				h.w.visualGen, latestGen, h.w.visualStale)
		}
	})
}

func TestBeta1Pkg3_R30_04_OnErrorReentrancyAndFatalPanicTeardown(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")

	t.Run("reentrant_OpenWindow_inside_fatal_OnError_falls_back_to_stderr_without_recursion", func(t *testing.T) {
		plat := newScriptedPlatform()
		gpuBackend := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				return nil, webgpu.ForceStage(webgpu.StageAdapter, errors.New("no compatible GPU adapter"))
			},
		}

		var onErrCalls int
		stderr := captureStderrDuring(t, func() {
			err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpuBackend, false, nil, nil, nil, func(app *App) {
				app.OnError(func(err error) {
					onErrCalls++
					// Reentrant OpenWindow while gpuStateFatal must trigger a nested reportError,
					// plus explicit nested reportError; neither may re-enter OnError.
					_ = app.OpenWindow(WindowOptions{Title: "Reentrant", Width: 100, Height: 100}, newView(func(*Cx) Element { return Div() }))
					app.reportError(errors.New("reentrant secondary error"))
				})
				_ = app.OpenWindow(WindowOptions{Title: "Boot", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			})
			var ge *GPUError
			if !errors.As(err, &ge) || ge.Stage != GPUStageAdapter {
				t.Fatalf("Run err = %v, want *GPUError{Stage: GPUStageAdapter}", err)
			}
		})
		if onErrCalls != 1 {
			t.Fatalf("OnError invoked %d times, want 1 (reentrant error must not recurse)", onErrCalls)
		}
		if !strings.Contains(stderr, "reentrant error in OnError") {
			t.Fatalf("expected stderr fallback diagnostic for reentrant errors, got %q", stderr)
		}
	})

	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run("fatal_OnError_panic_still_closes_windows_stops_renderer_and_returns_original_GPUError_"+mode, func(t *testing.T) {
			plat := newScriptedPlatform()
			var failLoss atomic.Bool
			var initOpens atomic.Int32
			initReady := make(chan struct{})
			var closeOnce sync.Once
			gpuBackend := &scriptedGPUBackend{
				newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
					if failLoss.Load() {
						return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("fatal permanent loss"))
					}
					if initOpens.Add(1) == 2 {
						closeOnce.Do(func() { close(initReady) })
					}
					return &scriptedSurface{}, nil
				},
			}

			var w1, w2 *Window
			var capturedApp *App
			var runErr error
			var onErrPanics atomic.Int32
			stderr := captureStderrDuring(t, func() {
				runErr = runWithPlatform(AppOptions{}, plat, testFonts(t), gpuBackend, threaded, nil, nil, nil, func(app *App) {
					capturedApp = app
					app.SetQuitOnLastWindowClosed(false)
					app.OnError(func(err error) {
						onErrPanics.Add(1)
						panic("boom inside user OnError: " + err.Error())
					})
					v := newView(func(*Cx) Element { return Div() })
					w1 = app.OpenWindow(WindowOptions{
						Title:  "W1",
						Width:  200,
						Height: 120,
						OnClosed: func() {
							// Trigger another reportError -> OnError panic during Step 3 close!
							_ = app.OpenWindow(WindowOptions{Title: "FromOnClosed", Width: 100, Height: 100}, v)
						},
					}, v)
					w2 = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, v)
					go func() {
						if !waitSignalOrQuit(initReady, plat, 3*time.Second) {
							app.Post(func() { app.Quit() })
							return
						}
						app.Post(func() {
							failLoss.Store(true)
							app.gpuRecoveries = maxDeviceRecoveries
							app.gpuRecoveryStart = app.now().Add(-10 * time.Millisecond)
							app.gpuRecovered = app.now()
							app.recoverGPUWithCause(&GPUError{Stage: GPUStageDeviceLost, Err: errors.New("root trigger")})
						})
					}()
				})
			})

			var ge *GPUError
			if !errors.As(runErr, &ge) || ge.Stage != GPUStageDeviceLost {
				t.Fatalf("Run err = %v, want original *GPUError{Stage: GPUStageDeviceLost}", runErr)
			}
			if capturedApp == nil || capturedApp.gpuFatalErr == nil || runErr != capturedApp.gpuFatalErr {
				t.Fatalf("Run err pointer (%v) != preserved gpuFatalErr (%v)", runErr, capturedApp.gpuFatalErr)
			}
			if onErrPanics.Load() < 2 {
				t.Fatalf("expected >= 2 panicking OnError invocations (Step 1 + Step 3 OnClosed), got %d", onErrPanics.Load())
			}
			if capturedApp.gpuState != gpuStateFatal || capturedApp.inReportError {
				t.Fatalf("post-panic app state = (state=%v, inReportError=%v), want (gpuStateFatal, false)",
					capturedApp.gpuState, capturedApp.inReportError)
			}
			if w1 == nil || w1.rt == nil || !w1.rt.closed || w2 == nil || w2.rt == nil || !w2.rt.closed {
				t.Fatalf("windows were not deterministically closed after OnError panic: w1=%v w2=%v",
					w1 != nil && w1.rt != nil && w1.rt.closed, w2 != nil && w2.rt != nil && w2.rt.closed)
			}
			if threaded && !capturedApp.allExecutorsStopped() {
				t.Fatal("threaded render executor was not stopped after OnError panic during fatal GPU shutdown")
			}
			if !plat.quitCalled.Load() {
				t.Fatal("plat.Quit() (via quitFatal) was not called after OnError panic")
			}
			if !strings.Contains(stderr, "panic in OnError during fatal GPU shutdown") {
				t.Fatalf("expected stderr panic diagnostic, got %q", stderr)
			}
		})
	}
}
