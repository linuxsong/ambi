package ui

import (
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/testexcl"
)

func TestGPURedTeamP0_ThreadedBackoffSuspendsBrokenSurfaceAndChecksPresentGen(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	var closedSurfaces atomic.Int32
	var brokenRenders atomic.Int32
	var createCalls atomic.Int32
	recreatedCh := make(chan struct{}, 1)

	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			n := createCalls.Add(1)
			var s *scriptedSurface
			s = &scriptedSurface{
				renderFn: func() error {
					if n == 1 {
						c := brokenRenders.Add(1)
						if c == 1 {
							return nil
						}
						return webgpu.WrapStage(webgpu.StageSurface, errors.New("broken swapchain"))
					}
					select {
					case recreatedCh <- struct{}{}:
					default:
					}
					return nil
				},
			}
			return &closeTrackingSurface{scriptedSurface: s, onClose: func() { closedSurfaces.Add(1) }}, nil
		},
	}

	var wRT *windowRuntime
	var execRef *threadedRenderExecutor
	var stalledPresentIgnored bool
	now := time.Unix(3000, 0)

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.clock = &now
		execRef = app.executor.(*threadedRenderExecutor)
		w := app.OpenWindow(WindowOptions{Title: "Backoff", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		wRT = w.rt

		go func() {
			// Wait for initial render to complete, then provoke a surface error.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if brokenRenders.Load() >= 1 {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			app.Post(func() {
				if len(plat.windows) > 0 {
					plat.windows[0].h.Frame(platform.FrameInfo{ContentLost: true})
				}
			})
			// Wait until window enters surfaceRecovering backoff.
			for time.Now().Before(deadline) {
				done := make(chan bool, 1)
				app.Post(func() {
					done <- wRT.surfaceState == surfaceRecovering
				})
				if <-done {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			// During backoff: verify offThreadSurface is disabled, slot is suspended,
			// new frame submissions do not bypass backoff, and stale-gen renderPresented
			// does NOT clear surfaceRetries or cancel the retry timer.
			checked := make(chan struct{})
			app.Post(func() {
				if wRT.offThreadSurface {
					t.Errorf("offThreadSurface remained true during backoff")
				}
				execRef.mu.Lock()
				slot := execRef.slots[wRT]
				suspended := slot != nil && slot.suspended
				execRef.mu.Unlock()
				if !suspended {
					t.Errorf("threaded slot was not suspended during backoff")
				}
				beforeRenders := brokenRenders.Load()
				// Try submitting a new frame while suspended: must be rejected.
				if wRT.presented != nil {
					sub := wRT.submission(wRT.presented)
					execRef.submit(sub, nil)
				}
				// Deliver a stale-surfaceGen renderPresented receipt: must NOT clear retries!
				retriesBefore := wRT.surfaceRetries
				wRT.applyRenderReceipt(renderReceipt{
					window:      wRT,
					generation:  wRT.presented.gen,
					surfaceGen:  1, // stale gen; backoff already advanced wRT.surfaceGen to >= 2
					deviceEpoch: app.deviceEpoch,
					outcome:     renderPresented,
				}, false)
				if wRT.surfaceRetries == retriesBefore && wRT.surfaceState == surfaceRecovering && wRT.cancelSurfaceRetry != nil {
					stalledPresentIgnored = true
				}
				if brokenRenders.Load() != beforeRenders {
					t.Errorf("broken surface rendered again during backoff: %d -> %d", beforeRenders, brokenRenders.Load())
				}
				// Now fire the backoff timer so the fresh surface is recreated cleanly.
				now = now.Add(200 * time.Millisecond)
				app.runTimers()
				close(checked)
			})
			<-checked
			select {
			case <-recreatedCh:
				app.Post(func() { app.Quit() })
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
			}
		}()
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if !stalledPresentIgnored {
		t.Fatal("stale-surfaceGen renderPresented cleared surfaceRetries or canceled backoff")
	}
	if closedSurfaces.Load() < 1 {
		t.Fatalf("broken surface was not closed on suspend/recreate (closed=%d)", closedSurfaces.Load())
	}
	if createCalls.Load() != 2 {
		t.Fatalf("createCalls = %d, want 2", createCalls.Load())
	}
}

type closeTrackingSurface struct {
	*scriptedSurface
	onClose func()
}

func (c *closeTrackingSurface) Close() {
	c.scriptedSurface.Close()
	if c.onClose != nil {
		c.onClose()
	}
}

func TestGPURedTeamP0_SyncWaitDefersRenderFailedReceipt(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 160, Height: 120})
	defer h.Close()

	var onErrCount atomic.Int32
	var syncErrCount int32
	var syncLastGen uint64
	var syncDeferred int
	var targetGen uint64
	step1Done := make(chan struct{})
	h.app.Post(func() {
		h.app.OnError(func(error) { onErrCount.Add(1) })
		exec := newThreadedRenderExecutor(h.app, &scriptedGPUBackend{})
		h.app.executor = exec
		w := h.w
		w.surfaceState = surfaceReady
		h.app.gpuState = gpuStateReady
		targetGen = w.presented.gen

		exec.mu.Lock()
		exec.receipts = append(exec.receipts, renderReceipt{
			window:       w,
			generation:   targetGen,
			surfaceGen:   w.surfaceGen,
			deviceEpoch:  h.app.deviceEpoch,
			outcome:      renderFailed,
			deviceFailed: true,
			err:          webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("lost during sync resize")),
		})
		exec.mu.Unlock()

		// Drain in sync-wait mode on the UI thread: must NOT run OnError /
		// handleRenderError synchronously, must still advance lastReceiptGen so
		// waitSyncResize unblocks immediately, and must schedule top-level drain
		// via App.Post.
		exec.drainReceiptsMode(true)
		syncErrCount = onErrCount.Load()
		syncLastGen = w.lastReceiptGen
		syncDeferred = len(exec.deferredReceipts)
		close(step1Done)
	})
	<-step1Done
	if syncErrCount != 0 {
		t.Fatalf("onErrCount = %d during inSyncWait, want 0 (must defer to top-level loop)", syncErrCount)
	}
	if syncLastGen != targetGen {
		t.Fatalf("lastReceiptGen = %d during inSyncWait, want %d so waitSyncResize unblocks", syncLastGen, targetGen)
	}
	if syncDeferred != 1 {
		t.Fatalf("deferredReceipts = %d, want 1", syncDeferred)
	}

	// Next top-level pump drains the App.Post(e.postDrain) scheduled by drainReceiptsMode(true).
	h.Settle()
	if got := onErrCount.Load(); got != 1 {
		t.Fatalf("onErrCount = %d after top-level drain, want 1", got)
	}
}

func TestGPURedTeamP0_OpenWindowFallbackToInlineOpensSurfaceOnce(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	plat.requireInline = true
	var surfaceOpens atomic.Int32
	rendered := make(chan struct{}, 1)
	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			surfaceOpens.Add(1)
			return &scriptedSurface{
				renderFn: func() error {
					select {
					case rendered <- struct{}{}:
					default:
					}
					return nil
				},
			}, nil
		},
	}

	var finalState gpuLifecycleState
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OpenWindow(WindowOptions{Title: "FallbackOnce", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		go func() {
			select {
			case <-rendered:
				app.Post(func() {
					finalState = app.gpuState
					app.Quit()
				})
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
			}
		}()
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if got := surfaceOpens.Load(); got != 1 {
		t.Fatalf("gpu.newSurface calls = %d, want 1 (fallbackToInline + OpenWindow must not double-create)", got)
	}
	if finalState != gpuStateReady {
		t.Fatalf("app.gpuState = %v, want gpuStateReady", finalState)
	}
}

func TestGPURedTeamP0_MultiWindowHealthyPresentDoesNotResetGlobalRecoveryTimer(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			t.Setenv(gpuErrorDialogEnv, "0")
			plat := newScriptedPlatform()
			var healthyFrames atomic.Int32

			// scriptedPlatform assigns MetalLayer=1 to window 1 and MetalLayer=2 to window 2.
			gpu := &scriptedGPUBackend{
				allowSWFallback: false,
				newSurfaceFn: func(t platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
					if t.MetalLayer == 2 {
						return &scriptedSurface{
							renderFn: func() error {
								return webgpu.WrapStage(webgpu.StageSurface, errors.New("window 2 permanently broken"))
							},
						}, nil
					}
					return &scriptedSurface{
						renderFn: func() error {
							healthyFrames.Add(1)
							return nil
						},
					}, nil
				},
			}

			now := time.Unix(7000, 0)
			err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
				app.OnError(func(error) {})
				app.clock = &now
				app.OpenWindow(WindowOptions{Title: "Healthy", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
				app.OpenWindow(WindowOptions{Title: "Broken", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))

				// Continually present frames on healthy window 1 while advancing clock past
				// each 4-retry cycle on broken window 2: healthy window 1 MUST NOT reset
				// app.gpuRecoveryStart, so the 10s total budget still terminates recovery.
				go func() {
					deadline := time.Now().Add(4 * time.Second)
					for time.Now().Before(deadline) {
						if plat.quitCalled.Load() {
							return
						}
						app.Post(func() {
							if len(plat.windows) > 0 && !plat.windows[0].closed.Load() {
								plat.windows[0].h.Frame(platform.FrameInfo{ContentLost: true})
							}
							if len(app.timers) > 0 {
								now = now.Add(1100 * time.Millisecond)
								app.runTimers()
							}
						})
						time.Sleep(5 * time.Millisecond)
					}
					app.Post(func() { app.Quit() })
				}()
			})
			var ge *GPUError
			if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
				t.Fatalf("Run = %v, want GPUStageDeviceLost (healthy sibling must not defeat 10s recovery cap)", err)
			}
			if healthyFrames.Load() < 2 {
				t.Fatalf("expected healthy window to keep presenting frames during recovery, got %d", healthyFrames.Load())
			}
		})
	}
}

func TestGPURedTeamP1_FatalDialogRunsAfterWindowsClosedAndRenderThreadStopped(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			enableFatalDialogInTest(t)
			t.Setenv(gpuErrorDialogEnv, "")
			plat := newScriptedPlatform()
			gpu := &scriptedGPUBackend{
				newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
					return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("fatal device error"))
				},
			}

			var execRef *threadedRenderExecutor
			var windowsClosedAtDialog bool
			var threadStoppedAtDialog bool
			var quitCalledAtDialog bool
			plat.onDialog = func(title, msg string) {
				allClosed := len(plat.windows) > 0
				for _, w := range plat.windows {
					if !w.closed.Load() {
						allClosed = false
					}
				}
				windowsClosedAtDialog = allClosed
				quitCalledAtDialog = plat.quitCalled.Load()
				if execRef != nil {
					threadStoppedAtDialog = execRef.shutdownStopped()
				} else {
					threadStoppedAtDialog = true
				}
			}

			err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
				if te, ok := app.executor.(*threadedRenderExecutor); ok {
					execRef = te
				}
				app.OnError(func(error) {})
				app.OpenWindow(WindowOptions{Title: "OrderCheck", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			})
			var ge *GPUError
			if !errors.As(err, &ge) || ge.Stage != GPUStageDevice {
				t.Fatalf("Run = %v, want GPUStageDevice", err)
			}
			if !windowsClosedAtDialog {
				t.Fatal("fatal dialog ran BEFORE all windows were closed")
			}
			if !threadStoppedAtDialog {
				t.Fatal("fatal dialog ran BEFORE threaded render executor stopped")
			}
			if quitCalledAtDialog {
				t.Fatal("plat.Quit() was called BEFORE ShowFatalMessage returned (would kill native modal dialog)")
			}
			if !plat.quitCalled.Load() {
				t.Fatal("plat.Quit() was NOT called after ShowFatalMessage returned")
			}
		})
	}
}

func TestGPURedTeamP1_DeviceFailedAndAbandonedOverflowBypassSurfaceGenFilter(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	for _, tc := range []struct {
		name              string
		deviceFailed      bool
		abandonedOverflow bool
	}{
		{"device_failed", true, false},
		{"abandoned_overflow", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gpu := &scriptedGPUBackend{}
			h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 160, Height: 120})
			defer h.Close()
			h.app.gpu = gpu
			h.app.OnError(func(error) {})
			w := h.w
			w.surface = &scriptedSurface{}
			w.surfaceState = surfaceReady
			w.surfaceGen = 5
			h.app.gpuState = gpuStateReady

			w.handleRenderError(renderReceipt{
				window:            w,
				surfaceGen:        1, // intentionally stale surfaceGen
				deviceEpoch:       h.app.deviceEpoch,
				outcome:           renderFailed,
				deviceFailed:      tc.deviceFailed,
				abandonedOverflow: tc.abandonedOverflow,
				err:               errors.New("fatal condition"),
			})
			gpu.mu.Lock()
			resets := gpu.resets
			gpu.mu.Unlock()
			if resets != 1 {
				t.Fatalf("resets = %d, want 1 (device-level error must not be dropped by surfaceGen filter)", resets)
			}
		})
	}
}

func TestGPURedTeamP1_HiddenWindowPausesAndResumesSurfaceRetries(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	var createCalls atomic.Int32
	recoveredCh := make(chan struct{}, 1)
	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			n := createCalls.Add(1)
			if n == 1 {
				return &scriptedSurface{
					renderFn: func() error {
						return webgpu.WrapStage(webgpu.StageSurface, errors.New("transient surface loss"))
					},
				}, nil
			}
			return &scriptedSurface{
				renderFn: func() error {
					select {
					case recoveredCh <- struct{}{}:
					default:
					}
					return nil
				},
			}, nil
		},
	}

	now := time.Unix(8000, 0)
	var pausedCleanly bool
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.clock = &now
		w := app.OpenWindow(WindowOptions{Title: "HidePause", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))

		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				ready := make(chan bool, 1)
				app.Post(func() { ready <- w.rt.surfaceState == surfaceRecovering })
				if <-ready {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			done := make(chan struct{})
			app.Post(func() {
				// Hide window while in backoff: retry timer must stop and advancing clock must not burn attempts.
				plat.windows[0].h.VisibilityChanged(false)
				retriesWhileHidden := w.rt.surfaceRetries
				createsWhileHidden := createCalls.Load()
				now = now.Add(5 * time.Second)
				app.runTimers()
				if w.rt.cancelSurfaceRetry == nil && w.rt.surfaceRetries == retriesWhileHidden && createCalls.Load() == createsWhileHidden {
					pausedCleanly = true
				}
				// Show window again: retries resume and recreate succeeds.
				plat.windows[0].h.VisibilityChanged(true)
				now = now.Add(500 * time.Millisecond)
				app.runTimers()
				close(done)
			})
			<-done
			select {
			case <-recoveredCh:
				app.Post(func() { app.Quit() })
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
			}
		}()
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if !pausedCleanly {
		t.Fatal("hidden window did not pause surface retries cleanly")
	}
}

func TestGPURedTeamP1_DialogSuppressedUnderGoTestAndAgent(t *testing.T) {
	t.Run("suppressed_by_default_under_go_test", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "")
		t.Setenv("AMBI_AGENT", "")
		plat := newScriptedPlatform()
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				return nil, webgpu.WrapStage(webgpu.StageLibrary, errors.New("missing lib"))
			},
		}
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.OpenWindow(WindowOptions{Title: "NoModalInGoTest", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		})
		if err == nil {
			t.Fatal("expected startup error")
		}
		if len(plat.dialogCalls()) != 0 {
			t.Fatalf("dialog popped under go test without opt-in: %v", plat.dialogCalls())
		}
	})

	t.Run("suppressed_when_AMBI_AGENT_set", func(t *testing.T) {
		enableFatalDialogInTest(t)
		t.Setenv(gpuErrorDialogEnv, "")
		t.Setenv("AMBI_AGENT", "unix:/tmp/nonexistent-agent-check.sock")
		plat := newScriptedPlatform()
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				return nil, webgpu.WrapStage(webgpu.StageLibrary, errors.New("missing lib"))
			},
		}
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.OpenWindow(WindowOptions{Title: "NoModalWithAgent", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		})
		if err == nil {
			t.Fatal("expected startup error")
		}
		if len(plat.dialogCalls()) != 0 {
			t.Fatalf("dialog popped when AMBI_AGENT is set: %v", plat.dialogCalls())
		}
	})

	t.Run("typed_nil_GPUError_does_not_match_ErrNoRenderer", func(t *testing.T) {
		var nilGPU *GPUError
		if errors.Is(nilGPU, ErrNoRenderer) {
			t.Fatal("typed-nil *GPUError must not match ErrNoRenderer")
		}
	})
}

func TestGPURedTeamP1_InlineDeviceRecoveryConfigureFailureDoesNotReenter(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	var mu sync.Mutex
	var openCount int
	var closedCount int
	var recoveryCalls int

	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(_ platform.SurfaceTarget, _ gpuOpenOptions, call int) (gpuSurface, error) {
			mu.Lock()
			openCount++
			mu.Unlock()
			s := &scriptedSurface{}
			if call == 3 {
				// First window's recreated surface fails Configure with a device error during recovery.
				s.configErr = webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("configure failed on recovery"))
			}
			return &closeTrackingSurface{
				scriptedSurface: s,
				onClose: func() {
					mu.Lock()
					closedCount++
					mu.Unlock()
				},
			}, nil
		},
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		app.Post(func() {
			recoveryCalls++
			app.recoverGPUWithCause(&GPUError{Stage: GPUStageDeviceLost, Err: errors.New("lost")})
			app.Post(func() { app.Quit() })
		})
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if openCount != closedCount {
		t.Fatalf("surface leak detected during inline recovery configure failure: opened=%d closed=%d (recoveryCalls=%d)", openCount, closedCount, recoveryCalls)
	}
}

func TestGPURedTeamP1_SoftwareFallbackFailureAfter2sStillTerminates(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	now := time.Unix(9000, 0)
	var swAttempts atomic.Int32
	var gpu *scriptedGPUBackend
	gpu = &scriptedGPUBackend{
		allowSWFallback: true,
		newSurfaceFn: func(_ platform.SurfaceTarget, opts gpuOpenOptions, _ int) (gpuSurface, error) {
			if opts.ForceSoftware {
				swAttempts.Add(1)
				return &scriptedSurface{
					renderFn: func() error {
						// Advance clock by 5s (> 2s deviceRecoveryWindow) before software fails:
						// software fallback failure must STILL terminate immediately!
						now = now.Add(5 * time.Second)
						gpu.mu.Lock()
						gpu.isFailed = true
						gpu.mu.Unlock()
						return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("software lost after 5s"))
					},
				}, nil
			}
			return &scriptedSurface{
				renderFn: func() error {
					gpu.mu.Lock()
					gpu.isFailed = true
					gpu.mu.Unlock()
					return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("hardware lost"))
				},
			}, nil
		},
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.clock = &now
		app.OpenWindow(WindowOptions{Title: "SWFatal", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
	})
	var ge *GPUError
	if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
		t.Fatalf("Run = %v, want GPUStageDeviceLost", err)
	}
	if got := swAttempts.Load(); got != 1 {
		t.Fatalf("software fallback attempts = %d, want 1 (must terminate immediately when software fallback fails even after >2s)", got)
	}
}

func TestGPURedTeamP1_TrayPanelInlineAndThreadedUnifiedSurfaceRecovery(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			t.Setenv(gpuErrorDialogEnv, "0")
			plat := newScriptedPlatform()
			var mainTarget atomic.Uintptr
			var trayCreates atomic.Int32
			trayRecovered := make(chan struct{}, 1)
			gpu := &scriptedGPUBackend{
				newSurfaceFn: func(t platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
					if mainTarget.Load() != 0 && t.MetalLayer != mainTarget.Load() {
						n := trayCreates.Add(1)
						if n == 1 {
							return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("transient tray panel surface failure"))
						}
						return &scriptedSurface{
							renderFn: func() error {
								select {
								case trayRecovered <- struct{}{}:
								default:
								}
								return nil
							},
						}, nil
					}
					return &scriptedSurface{}, nil
				},
			}

			now := time.Unix(11000, 0)
			err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
				app.OnError(func(error) {})
				app.clock = &now
				mainWin := app.OpenWindow(WindowOptions{Title: "Main", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
				mainTarget.Store(mainWin.rt.plat.Target().MetalLayer)
				tray, trayErr := app.NewTray(TrayOptions{
					Icon:    image.NewRGBA(image.Rect(0, 0, 16, 16)),
					Tooltip: "Tray",
					Panel:   &TrayPanelOptions{Width: 220, Height: 160, Root: newView(func(*Cx) Element { return Div() })},
				})
				if trayErr != nil {
					t.Errorf("NewTray: %v", trayErr)
					app.Quit()
					return
				}
				go func() {
					deadline := time.Now().Add(3 * time.Second)
					for time.Now().Before(deadline) {
						ready := make(chan bool, 1)
						app.Post(func() { ready <- app.gpuState == gpuStateReady })
						if <-ready {
							break
						}
						time.Sleep(5 * time.Millisecond)
					}
					app.Post(func() { tray.OpenPanel() })
					for time.Now().Before(deadline) {
						select {
						case <-trayRecovered:
							app.Post(func() { app.Quit() })
							return
						default:
						}
						app.Post(func() {
							if len(app.timers) > 0 {
								now = now.Add(200 * time.Millisecond)
								app.runTimers()
							}
						})
						time.Sleep(5 * time.Millisecond)
					}
					app.Post(func() { app.Quit() })
				}()
			})
			if err != nil {
				t.Fatalf("Run = %v, want nil after tray panel surface recovery", err)
			}
			if got := trayCreates.Load(); got < 2 {
				t.Fatalf("trayCreates = %d, want >= 2 (initial fail + retry recreate)", got)
			}
		})
	}
}

func TestGPURedTeamP1_BootstrappingClosingLastOpeningSiblingTerminatesFailedZombie(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	blockW2 := make(chan struct{})
	w1Failed := make(chan struct{}, 1)
	var firstTarget atomic.Uintptr

	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(t platform.SurfaceTarget, _ gpuOpenOptions, call int) (gpuSurface, error) {
			if call == 1 || t.MetalLayer == firstTarget.Load() {
				select {
				case w1Failed <- struct{}{}:
				default:
				}
				return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("window 1 surface failed"))
			}
			<-blockW2
			return &scriptedSurface{}, nil
		},
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		w1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		firstTarget.Store(w1.rt.plat.Target().MetalLayer)
		w2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))

		go func() {
			defer close(blockW2)
			// Wait until W1 reaches surfaceFailed while W2 is still opening.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				stateCh := make(chan windowSurfaceState, 1)
				app.Post(func() { stateCh <- w1.rt.surfaceState })
				if <-stateCh == surfaceFailed {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			// User closes the only still-opening sibling W2: W1 zombie must terminate deterministically.
			app.Post(func() { w2.Close() })
		}()
	})
	var ge *GPUError
	if !errors.As(err, &ge) || ge.Stage != GPUStageSurface {
		t.Fatalf("Run = %v, want GPUStageSurface when last opening sibling closes leaving failed zombie", err)
	}
}

func TestGPURedTeamR2_P0_DeferredWindowSurfaceFailureSurvivesNewerPresentedGen(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	h := NewHeadless(newView(func(*Cx) Element { return Div() }), HeadlessOptions{Width: 160, Height: 120})
	defer h.Close()

	var onErrCount atomic.Int32
	var stateAfterDrain atomic.Uint32
	step1Done := make(chan struct{})
	h.app.Post(func() {
		h.app.OnError(func(error) { onErrCount.Add(1) })
		exec := newThreadedRenderExecutor(h.app, &scriptedGPUBackend{})
		h.app.executor = exec
		w := h.w
		w.surfaceState = surfaceReady
		h.app.gpuState = gpuStateReady
		oldGen := w.presented.gen

		// Push a window-scoped (deviceFailed: false) renderFailed receipt for oldGen.
		exec.mu.Lock()
		exec.receipts = append(exec.receipts, renderReceipt{
			window:       w,
			generation:   oldGen,
			surfaceGen:   w.surfaceGen,
			deviceEpoch:  h.app.deviceEpoch,
			outcome:      renderFailed,
			deviceFailed: false,
			err:          webgpu.WrapStage(webgpu.StageSurface, errors.New("swapchain outdated during sync resize")),
		})
		exec.mu.Unlock()

		// Drain during sync wait: deferred to top-level loop.
		exec.drainReceiptsMode(true)
		if onErrCount.Load() != 0 {
			t.Errorf("onErrCount = %d during sync wait, want 0", onErrCount.Load())
		}
		// Advance w.presented.gen BEFORE top-level postDrain runs (simulating live resize / animation).
		w.presented.gen = oldGen + 1
		close(step1Done)
	})
	<-step1Done
	h.Settle()

	checked := make(chan struct{})
	h.app.Post(func() {
		stateAfterDrain.Store(uint32(h.w.surfaceState))
		close(checked)
	})
	<-checked
	if got := onErrCount.Load(); got != 1 {
		t.Fatalf("onErrCount = %d, want 1 (deferred window-level renderFailed must not be dropped when presented.gen advances)", got)
	}
	if windowSurfaceState(stateAfterDrain.Load()) != surfaceRecovering {
		t.Fatalf("surfaceState = %v, want surfaceRecovering", windowSurfaceState(stateAfterDrain.Load()))
	}
}

func TestGPURedTeamR2_P0_FallbackToInlineFailureOpensSurfaceOnce(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	plat.requireInline = true
	var surfaceOpens atomic.Int32
	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			surfaceOpens.Add(1)
			return nil, webgpu.WrapStage(webgpu.StageSurface, errors.New("inline fallback surface open failed"))
		},
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.OpenWindow(WindowOptions{Title: "FallbackFailOnce", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
	})
	var ge *GPUError
	if !errors.As(err, &ge) || ge.Stage != GPUStageSurface {
		t.Fatalf("Run = %v, want GPUStageSurface", err)
	}
	if got := surfaceOpens.Load(); got != 1 {
		t.Fatalf("gpu.newSurface calls = %d, want 1 (OpenWindow after failed fallbackToInline must not double-open)", got)
	}
}

func TestGPURedTeamR2_P1_Hidden15sAndRapidHideShowPreserveRetryAnd10sBudget(t *testing.T) {
	t.Run("hide_15s_does_not_exhaust_10s_recovery_cap", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var createCalls atomic.Int32
		recoveredCh := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				n := createCalls.Add(1)
				if n == 1 {
					return &scriptedSurface{
						renderFn: func() error {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("transient loss"))
						},
					}, nil
				}
				return &scriptedSurface{
					renderFn: func() error {
						select {
						case recoveredCh <- struct{}{}:
						default:
						}
						return nil
					},
				}, nil
			},
		}

		now := time.Unix(12000, 0)
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.clock = &now
			w := app.OpenWindow(WindowOptions{Title: "LongHide", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					ready := make(chan bool, 1)
					app.Post(func() { ready <- w.rt.surfaceState == surfaceRecovering })
					if <-ready {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				done := make(chan struct{})
				app.Post(func() {
					// Hide window, advance clock by 15s (> 10s total recovery budget), then show again.
					plat.windows[0].h.VisibilityChanged(false)
					now = now.Add(15 * time.Second)
					app.runTimers()
					plat.windows[0].h.VisibilityChanged(true)
					// Advance by 200ms to fire the 100ms first window-level retry (must NOT escalate or terminate).
					now = now.Add(200 * time.Millisecond)
					app.runTimers()
					close(done)
				})
				<-done
				select {
				case <-recoveredCh:
					app.Post(func() { app.Quit() })
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil (15s hidden time must not burn 10s active recovery budget)", err)
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		if resets != 1 {
			t.Fatalf("resets = %d, want 1 (shutdown only; must recover at surface level without escalation)", resets)
		}
	})

	t.Run("rapid_hide_show_6_times_burns_zero_retries", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var createCalls atomic.Int32
		recoveredCh := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
				n := createCalls.Add(1)
				if n == 1 {
					return &scriptedSurface{
						renderFn: func() error {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("transient loss"))
						},
					}, nil
				}
				return &scriptedSurface{
					renderFn: func() error {
						select {
						case recoveredCh <- struct{}{}:
						default:
						}
						return nil
					},
				}, nil
			},
		}

		now := time.Unix(13000, 0)
		var retriesAfterToggles int
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.clock = &now
			w := app.OpenWindow(WindowOptions{Title: "RapidToggle", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					ready := make(chan bool, 1)
					app.Post(func() { ready <- w.rt.surfaceState == surfaceRecovering })
					if <-ready {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				done := make(chan struct{})
				app.Post(func() {
					// Toggle hide/show 6 times before any timer fires: 0 actual recreations, 0 retries burned.
					for range 6 {
						plat.windows[0].h.VisibilityChanged(false)
						now = now.Add(10 * time.Millisecond)
						plat.windows[0].h.VisibilityChanged(true)
					}
					retriesAfterToggles = w.rt.surfaceRetries
					// Fire the retry timer once: succeeds cleanly on first real recreate attempt.
					now = now.Add(200 * time.Millisecond)
					app.runTimers()
					close(done)
				})
				<-done
				select {
				case <-recoveredCh:
					app.Post(func() { app.Quit() })
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if retriesAfterToggles != 0 {
			t.Fatalf("surfaceRetries after 6 rapid hide/show toggles = %d, want 0", retriesAfterToggles)
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		if resets != 1 {
			t.Fatalf("resets = %d, want 1 (shutdown only)", resets)
		}
	})
}

func TestGPURedTeamR2_P1_WedgedRenderThreadFatalExitStillCallsPlatQuit(t *testing.T) {
	enableFatalDialogInTest(t)
	t.Setenv(gpuErrorDialogEnv, "")
	plat := newScriptedPlatform()
	wedgeEntered := make(chan struct{})
	releaseWedge := make(chan struct{})
	defer close(releaseWedge)

	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			return &scriptedSurface{
				renderFn: func() error {
					select {
					case <-wedgeEntered:
					default:
						close(wedgeEntered)
					}
					<-releaseWedge
					return nil
				},
			}, nil
		},
	}

	var quitCalledAtDialog bool
	var onQuitCalls atomic.Int32
	plat.onDialog = func(title, msg string) {
		quitCalledAtDialog = plat.quitCalled.Load()
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.OnQuit(func() { onQuitCalls.Add(1) })
		te := app.executor.(*threadedRenderExecutor)
		// Monotonically advance fake clock on each call so bounded shutdown
		// times out deterministically in <1ms without sleeping 2s.
		base := time.Unix(14000, 0)
		var ticks atomic.Int64
		te.nowFn = func() time.Time {
			return base.Add(time.Duration(ticks.Add(1)) * (threadedShutdownTimeout + time.Millisecond))
		}
		app.OpenWindow(WindowOptions{Title: "Wedged", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		go func() {
			select {
			case <-wedgeEntered:
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
				return
			}
			// Trigger fatal GPU while the render thread is permanently wedged.
			app.Post(func() {
				app.triggerFatalGPU(&GPUError{Stage: GPUStageDeviceLost, Err: errors.New("wedged driver")}, false)
			})
		}()
	})
	var ge *GPUError
	if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
		t.Fatalf("Run = %v, want GPUStageDeviceLost", err)
	}
	if quitCalledAtDialog {
		t.Fatal("plat.Quit() was called BEFORE ShowFatalMessage returned")
	}
	if !plat.quitCalled.Load() {
		t.Fatal("plat.Quit() was NOT called after wedged render thread shutdown timeout")
	}
	if !plat.renderAbandoned.Load() {
		t.Fatal("ShutdownSafety.MarkRenderThreadAbandoned() was NOT called on wedged render thread timeout")
	}
	if got := onQuitCalls.Load(); got != 1 {
		t.Fatalf("OnQuit calls = %d, want 1", got)
	}
}

type occludedScriptedWindow struct {
	*scriptedWindow
	occ atomic.Bool
}

func (w *occludedScriptedWindow) Occluded() bool { return w.occ.Load() }

func TestGPURedTeamR2_P1_RecoveryClockClearsOnFailedWindowCloseAndOccludedSibling(t *testing.T) {
	t.Run("closing_failed_window_clears_global_recovery_clock_with_idle_healthy_sibling", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		gpu := &scriptedGPUBackend{}
		var clearedAfterClose bool
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			now := time.Unix(15000, 0)
			app.clock = &now
			_ = app.OpenWindow(WindowOptions{Title: "IdleHealthy", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			w2 := app.OpenWindow(WindowOptions{Title: "Failing", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			app.Post(func() {
				// Simulate w2 entering recovery while w1 stays idle.
				w2.rt.scheduleSurfaceRecreate(&GPUError{Stage: GPUStageSurface, Err: errors.New("w2 failed")})
				if app.gpuRecoveryStart.IsZero() {
					t.Errorf("expected gpuRecoveryStart to be armed")
				}
				// Close w2: even though w1 never renders another frame, gpuRecoveryStart must clear.
				w2.Close()
				clearedAfterClose = app.gpuRecoveryStart.IsZero()
				app.Quit()
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !clearedAfterClose {
			t.Fatal("closing the only failing window left app.gpuRecoveryStart pinned")
		}
	})

	t.Run("occluded_sibling_does_not_pin_global_recovery_clock", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		gpu := &scriptedGPUBackend{}
		var clearedWithOccluded bool
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			now := time.Unix(16000, 0)
			app.clock = &now
			w1 := app.OpenWindow(WindowOptions{Title: "Visible", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			w2 := app.OpenWindow(WindowOptions{Title: "Occluded", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			app.Post(func() {
				occWin := &occludedScriptedWindow{scriptedWindow: plat.windows[1]}
				occWin.occ.Store(true)
				w2.rt.plat = occWin
				app.gpuRecoveryStart = now
				w1.rt.awaitingRecoveryPresent = true
				w2.rt.awaitingRecoveryPresent = true
				// Visible w1 presents; occluded w2 does not present, yet recovery clock must clear.
				w1.rt.noteSurfacePresented()
				clearedWithOccluded = app.gpuRecoveryStart.IsZero()
				app.Quit()
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !clearedWithOccluded {
			t.Fatal("occluded sibling window pinned app.gpuRecoveryStart")
		}
	})
}

func TestGPURedTeamR2_P2_StateResetsAndErrorWrapping(t *testing.T) {
	t.Run("quitOnLast_false_close_all_windows_resets_software_fallback_flags", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		gpu := &scriptedGPUBackend{}
		var flagsCleared bool
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.SetQuitOnLastWindowClosed(false)
			w := app.OpenWindow(WindowOptions{Title: "Resident", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			app.Post(func() {
				app.gpuSoftwareTried = true
				app.gpuInSoftwareFallback = true
				w.Close()
				flagsCleared = !app.gpuSoftwareTried && !app.gpuInSoftwareFallback && app.gpuRecoveryStart.IsZero()
				app.Quit()
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !flagsCleared {
			t.Fatal("closing all windows with SetQuitOnLastWindowClosed(false) did not reset gpuInSoftwareFallback / gpuSoftwareTried")
		}
	})

	t.Run("inline_device_recovery_globalErr_closes_previously_opened_surfaces", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var mu sync.Mutex
		var opened, closed int
		var failW2 atomic.Bool
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if failW2.Load() && target.MetalLayer == 2 {
					return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("w2 hit device lost during recovery"))
				}
				mu.Lock()
				opened++
				mu.Unlock()
				return &closeTrackingSurface{
					scriptedSurface: &scriptedSurface{},
					onClose: func() {
						mu.Lock()
						closed++
						mu.Unlock()
					},
				}, nil
			},
		}
		var w1SurfaceNilAfterGlobalErr bool
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			w1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			_ = app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			app.Post(func() {
				failW2.Store(true)
				app.dispatchDeviceRecovery(gpuOpenOptions{})
				w1SurfaceNilAfterGlobalErr = w1.rt.surface == nil && w1.rt.surfaceState == surfaceRecovering
				failW2.Store(false)
				app.Post(func() { app.Quit() })
			})
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !w1SurfaceNilAfterGlobalErr {
			t.Fatal("W1 surface created before W2 hit globalErr in inline recovery was not closed and suspended")
		}
		mu.Lock()
		defer mu.Unlock()
		if opened != closed {
			t.Fatalf("surface leak: opened=%d closed=%d", opened, closed)
		}
	})

	t.Run("wrapOffscreenRenderError_preserves_non_GPU_arg_errors", func(t *testing.T) {
		argErr := errors.New("gpu: invalid scene size 0x0")
		if got := wrapOffscreenRenderError(false, argErr); got != argErr || errors.Is(got, ErrNoRenderer) {
			t.Fatalf("wrapOffscreenRenderError(argErr) = %v, want original non-GPU error", got)
		}
		stagedErr := webgpu.WrapStage(webgpu.StageDevice, errors.New("device error"))
		got := wrapOffscreenRenderError(false, stagedErr)
		var ge *GPUError
		if !errors.As(got, &ge) || ge.Stage != GPUStageDevice || !errors.Is(got, ErrNoRenderer) {
			t.Fatalf("wrapOffscreenRenderError(stagedErr) = %v, want *GPUError{Stage: GPUStageDevice}", got)
		}
		lost := wrapOffscreenRenderError(true, errors.New("lost"))
		if !errors.As(lost, &ge) || ge.Stage != GPUStageDeviceLost || !errors.Is(lost, ErrNoRenderer) {
			t.Fatalf("wrapOffscreenRenderError(deviceFailed) = %v, want *GPUError{Stage: GPUStageDeviceLost}", lost)
		}
	})
}

func TestGPURedTeamR3_P1_QuitAndRequestQuitIgnoredDuringFatalDialog(t *testing.T) {
	for _, threaded := range []bool{false, true} {
		mode := "inline"
		if threaded {
			mode = "threaded"
		}
		t.Run(mode, func(t *testing.T) {
			enableFatalDialogInTest(t)
			t.Setenv(gpuErrorDialogEnv, "")
			plat := newScriptedPlatform()
			gpu := &scriptedGPUBackend{
				newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
					return nil, webgpu.WrapStage(webgpu.StageDevice, errors.New("fatal device creation error"))
				},
			}
			var (
				onQuitRequestCalls atomic.Int32
				onErrorCalls       atomic.Int32
				onClosedCalls      atomic.Int32
				dialogShown        atomic.Bool
				quitCalledAtDialog atomic.Bool
			)
			plat.onDialog = func(title, msg string) {
				dialogShown.Store(true)
				quitCalledAtDialog.Store(plat.quitCalled.Load())
			}

			err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, threaded, nil, nil, nil, func(app *App) {
				app.OnQuitRequest(func() bool {
					onQuitRequestCalls.Add(1)
					return true
				})
				app.OnError(func(error) {
					onErrorCalls.Add(1)
					// App callbacks calling RequestQuit/Quit during fatal teardown must
					// not run OnQuitRequest or call plat.Quit() before the modal dialog.
					app.RequestQuit()
					app.Quit()
				})
				_ = app.OpenWindow(WindowOptions{
					Title:  "FatalCallbackQuit",
					Width:  200,
					Height: 120,
					OnClosed: func() {
						onClosedCalls.Add(1)
						app.RequestQuit()
						app.Quit()
					},
				}, newView(func(*Cx) Element { return Div() }))
			})
			var ge *GPUError
			if !errors.As(err, &ge) || ge.Stage != GPUStageDevice {
				t.Fatalf("Run = %v, want GPUStageDevice", err)
			}
			if !dialogShown.Load() {
				t.Fatal("fatal dialog was not shown")
			}
			if quitCalledAtDialog.Load() {
				t.Fatal("plat.Quit() was called BEFORE ShowFatalMessage returned")
			}
			if got := onQuitRequestCalls.Load(); got != 0 {
				t.Fatalf("OnQuitRequest calls = %d, want 0 during gpuStateFatal", got)
			}
			if onErrorCalls.Load() == 0 || onClosedCalls.Load() == 0 {
				t.Fatalf("expected OnError (%d) and OnClosed (%d) callbacks to run", onErrorCalls.Load(), onClosedCalls.Load())
			}
			if !plat.quitCalled.Load() {
				t.Fatal("plat.Quit() was not called after dialog returned")
			}
		})
	}
}

func TestGPURedTeamR3_P1_LateRenderFailedAfterNormalQuitIgnored(t *testing.T) {
	enableFatalDialogInTest(t)
	t.Setenv(gpuErrorDialogEnv, "")
	plat := newScriptedPlatform()
	firstPresented := make(chan struct{}, 1)
	secondEntered := make(chan struct{}, 1)
	releaseSecond := make(chan struct{})
	var renderCalls atomic.Int32
	var gpu *scriptedGPUBackend
	gpu = &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			return &scriptedSurface{
				renderFn: func() error {
					n := renderCalls.Add(1)
					if n == 1 {
						select {
						case firstPresented <- struct{}{}:
						default:
						}
						return nil
					}
					select {
					case secondEntered <- struct{}{}:
					default:
					}
					<-releaseSecond
					gpu.mu.Lock()
					gpu.isFailed = true
					gpu.mu.Unlock()
					return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("late device loss during normal quit"))
				},
			}, nil
		},
	}

	var onErrCalls atomic.Int32
	var dialogCalls atomic.Int32
	plat.onDialog = func(title, msg string) {
		dialogCalls.Add(1)
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) { onErrCalls.Add(1) })
		w := app.OpenWindow(WindowOptions{Title: "NormalQuit", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		go func() {
			select {
			case <-firstPresented:
			case <-time.After(3 * time.Second):
				close(releaseSecond)
				app.Post(func() { app.Quit() })
				return
			}
			// Trigger a second frame so the render thread is blocked mid-frame when Quit() starts.
			app.Post(func() {
				w.rt.markDirty()
				plat.windows[0].h.Frame(platform.FrameInfo{})
			})
			select {
			case <-secondEntered:
			case <-time.After(3 * time.Second):
				close(releaseSecond)
				app.Post(func() { app.Quit() })
				return
			}
			// Start normal Quit() on the UI thread (sets quitting & shutdownPending),
			// then release the render thread so it emits a late renderFailed{deviceFailed:true}.
			quitQueued := make(chan struct{})
			app.Post(func() {
				app.Quit()
				close(quitQueued)
			})
			<-quitQueued
			close(releaseSecond)
		}()
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil (late renderFailed during normal Quit must be ignored)", err)
	}
	if got := dialogCalls.Load(); got != 0 {
		t.Fatalf("fatal dialog calls = %d, want 0", got)
	}
	if got := onErrCalls.Load(); got != 0 {
		t.Fatalf("OnError calls = %d, want 0", got)
	}
}

func TestGPURedTeamR3_P1_ShowingUnrelatedHealthyWindowDoesNotUnfreezeHiddenFailedRecoveryClock(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	var w2Creates atomic.Int32
	w2Recovered := make(chan struct{}, 1)
	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
			if target.MetalLayer == 1 {
				return &scriptedSurface{}, nil
			}
			n := w2Creates.Add(1)
			if n == 1 {
				return &scriptedSurface{
					renderFn: func() error {
						return webgpu.WrapStage(webgpu.StageSurface, errors.New("w2 transient surface loss"))
					},
				}, nil
			}
			return &scriptedSurface{
				renderFn: func() error {
					select {
					case w2Recovered <- struct{}{}:
					default:
					}
					return nil
				},
			}, nil
		},
	}

	now := time.Unix(17000, 0)
	var pausedStillSetAfterHealthyShow bool
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		app.clock = &now
		_ = app.OpenWindow(WindowOptions{Title: "HealthyHidden", Width: 200, Height: 120, Hidden: true}, newView(func(*Cx) Element { return Div() }))
		w2 := app.OpenWindow(WindowOptions{Title: "FailingWindow", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				ready := make(chan bool, 1)
				app.Post(func() { ready <- w2.rt.surfaceState == surfaceRecovering })
				if <-ready {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			done := make(chan struct{})
			app.Post(func() {
				// Hide failing W2 -> freezes global recovery clock.
				plat.windows[1].h.VisibilityChanged(false)
				// Advance 5s and show unrelated healthy W1: must NOT unfreeze W2's paused recovery clock.
				now = now.Add(5 * time.Second)
				plat.windows[0].hidden = false
				plat.windows[0].h.VisibilityChanged(true)
				pausedStillSetAfterHealthyShow = !app.gpuRecoveryPausedAt.IsZero()
				// Advance another 10s (15s hidden total > 10s cap), then show W2.
				now = now.Add(10 * time.Second)
				app.runTimers()
				plat.windows[1].h.VisibilityChanged(true)
				// Fire W2's 100ms first window-level retry (must recover cleanly at surface level).
				now = now.Add(200 * time.Millisecond)
				app.runTimers()
				close(done)
			})
			<-done
			select {
			case <-w2Recovered:
				app.Post(func() { app.Quit() })
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
			}
		}()
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if !pausedStillSetAfterHealthyShow {
		t.Fatal("showing an unrelated healthy window unfroze app.gpuRecoveryPausedAt while failing sibling was hidden")
	}
	gpu.mu.Lock()
	resets := gpu.resets
	gpu.mu.Unlock()
	if resets != 1 {
		t.Fatalf("resets = %d, want 1 (shutdown only; W2 must not lose its 10s recovery budget)", resets)
	}
}

func TestGPURedTeamR3_P2_SecondShutdownAfterTimeoutReturnsImmediately(t *testing.T) {
	testexcl.Exclusive(t)
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	wedgeEntered := make(chan struct{})
	releaseWedge := make(chan struct{})
	defer close(releaseWedge)

	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(platform.SurfaceTarget, gpuOpenOptions, int) (gpuSurface, error) {
			return &scriptedSurface{
				renderFn: func() error {
					select {
					case <-wedgeEntered:
					default:
						close(wedgeEntered)
					}
					<-releaseWedge
					return nil
				},
			}, nil
		},
	}

	var secondElapsed time.Duration
	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		te := app.executor.(*threadedRenderExecutor)
		base := time.Unix(18000, 0)
		var ticks atomic.Int64
		te.nowFn = func() time.Time {
			return base.Add(time.Duration(ticks.Add(1)) * (threadedShutdownTimeout + time.Millisecond))
		}
		app.OpenWindow(WindowOptions{Title: "WedgedTwice", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		go func() {
			select {
			case <-wedgeEntered:
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
				return
			}
			app.Post(func() {
				// First shutdown(nil) times out quickly under fake clock and marks shutdownTimedOut.
				te.shutdown(nil)
				// Switch back to real wall clock for second shutdown(nil): must return immediately, not wait another 2s.
				te.nowFn = nil
				start := time.Now()
				te.shutdown(nil)
				secondElapsed = time.Since(start)
				app.triggerFatalGPU(&GPUError{Stage: GPUStageDeviceLost, Err: errors.New("wedged")}, true)
			})
		}()
	})
	var ge *GPUError
	if !errors.As(err, &ge) || ge.Stage != GPUStageDeviceLost {
		t.Fatalf("Run = %v, want GPUStageDeviceLost", err)
	}
	if secondElapsed >= 200*time.Millisecond {
		t.Fatalf("second shutdown(nil) after timeout took %v, want < 200ms (must not wait a second 2s timeout)", secondElapsed)
	}
}

func TestGPURedTeamR3_P2_ThreadedRecoverGPUAbortsLoopOnDeviceLost(t *testing.T) {
	t.Setenv(gpuErrorDialogEnv, "0")
	plat := newScriptedPlatform()
	var (
		initOpens   atomic.Int32
		initReady   = make(chan struct{})
		inRecovery  atomic.Bool
		w1RecCalls  atomic.Int32
		w2OpenedRec atomic.Bool
	)
	gpu := &scriptedGPUBackend{
		newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
			if !inRecovery.Load() {
				if initOpens.Add(1) == 2 {
					close(initReady)
				}
				return &scriptedSurface{}, nil
			}
			if target.MetalLayer == 1 {
				w1RecCalls.Add(1)
				// Return StageDeviceLost while backend.failed() stays false:
				// cmdRecoverGPU must still abort before attempting W2.
				return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("device lost during recovery"))
			}
			w2OpenedRec.Store(true)
			return &scriptedSurface{}, nil
		},
	}

	err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, true, nil, nil, nil, func(app *App) {
		app.OnError(func(error) {})
		w1 := app.OpenWindow(WindowOptions{Title: "W1", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		w2 := app.OpenWindow(WindowOptions{Title: "W2", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
		go func() {
			select {
			case <-initReady:
			case <-time.After(3 * time.Second):
				app.Post(func() { app.Quit() })
				return
			}
			app.Post(func() {
				inRecovery.Store(true)
				// Advance app.deviceEpoch beyond the single recovery command so W1's
				// renderFailed receipt does not trigger a second recovery before Quit.
				te := app.executor.(*threadedRenderExecutor)
				te.recoverDeviceWithOptions([]windowTargetSnapshot{
					{window: w1.rt, target: plat.windows[0].Target(), surfaceGen: w1.rt.surfaceGen + 1},
					{window: w2.rt, target: plat.windows[1].Target(), surfaceGen: w2.rt.surfaceGen + 1},
				}, gpuOpenOptions{})
				te.mu.Lock()
				app.deviceEpoch = te.deviceEpoch + 1
				te.mu.Unlock()
				// Queue a FIFO barrier command (cmdScreenshot) so cmdRecoverGPU finishes
				// its entire loop with e.stopping == false before app.Quit() runs.
				te.renderScreenshot(w1.rt, nil, func(*image.RGBA, error) {
					app.Quit()
				})
			})
		}()
	})
	if err != nil {
		t.Fatalf("Run = %v, want nil", err)
	}
	if w1RecCalls.Load() != 1 {
		t.Fatalf("w1 recovery open calls = %d, want 1", w1RecCalls.Load())
	}
	if w2OpenedRec.Load() {
		t.Fatal("cmdRecoverGPU kept opening W2 after W1 failed with GPUStageDeviceLost")
	}
}

func TestGPURedTeamMerge_ParentCascadeHideShowPausesAndResumesChildRecoveryClock(t *testing.T) {
	t.Run("parent_hide_and_activate_cascade_pauses_and_resumes_10s_recovery_clock", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var childCreates atomic.Int32
		childRecovered := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if target.MetalLayer == 1 {
					return &scriptedSurface{}, nil
				}
				n := childCreates.Add(1)
				if n == 1 {
					return &scriptedSurface{
						renderFn: func() error {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("child transient surface loss"))
						},
					}, nil
				}
				return &scriptedSurface{
					renderFn: func() error {
						select {
						case childRecovered <- struct{}{}:
						default:
						}
						return nil
					},
				}, nil
			},
		}

		now := time.Unix(19000, 0)
		var (
			pausedOnParentHide    bool
			childHiddenByParent   bool
			childTimerStopped     bool
			resumedOnParentShow   bool
			childTimerRescheduled bool
			recovered             atomic.Bool
		)
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.clock = &now
			parent := app.OpenWindow(WindowOptions{Title: "Parent", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			child := app.OpenWindow(WindowOptions{Title: "Child", Width: 180, Height: 100, Parent: parent}, newView(func(*Cx) Element { return Div() }))
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					ready := make(chan bool, 1)
					app.Post(func() { ready <- child.rt.surfaceState == surfaceRecovering })
					if <-ready {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				done := make(chan struct{})
				app.Post(func() {
					// Hiding parent cascades to child via hideSelf() and freezes the
					// global 10s GPU recovery clock while child is pending recovery.
					parent.Hide()
					childHiddenByParent = child.rt.hidden && child.rt.hiddenByParent
					childTimerStopped = child.rt.cancelSurfaceRetry == nil
					pausedOnParentHide = !app.gpuRecoveryPausedAt.IsZero()

					// Advance 15s (> 10s total recovery cap) while cascaded-hidden.
					now = now.Add(15 * time.Second)
					app.runTimers()

					// Activating parent cascades showSelfWithoutFocus() to child,
					// unfreezing the recovery clock and rescheduling child's retry.
					parent.Activate()
					resumedOnParentShow = !child.rt.hidden && !child.rt.hiddenByParent && app.gpuRecoveryPausedAt.IsZero()
					childTimerRescheduled = child.rt.cancelSurfaceRetry != nil

					// Fire the 100ms first window-level surface retry: must recover
					// cleanly without escalating to device recovery or fatal exit.
					now = now.Add(200 * time.Millisecond)
					app.runTimers()
					close(done)
				})
				<-done
				select {
				case <-childRecovered:
					recovered.Store(true)
					app.Post(func() { app.Quit() })
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil (15s parent-cascaded hide must not exhaust child's 10s recovery budget)", err)
		}
		if !recovered.Load() {
			t.Fatal("child window did not recover before timeout")
		}
		if got := childCreates.Load(); got != 2 {
			t.Fatalf("child surface creates = %d, want 2 (initial + 1 window-level recreate)", got)
		}
		if !childHiddenByParent || !childTimerStopped || !pausedOnParentHide {
			t.Fatalf("parent.Hide cascade state: hiddenByParent=%v timerStopped=%v clockPaused=%v, want all true",
				childHiddenByParent, childTimerStopped, pausedOnParentHide)
		}
		if !resumedOnParentShow || !childTimerRescheduled {
			t.Fatalf("parent.Activate cascade state: resumed=%v timerRescheduled=%v, want all true",
				resumedOnParentShow, childTimerRescheduled)
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		if resets != 1 {
			t.Fatalf("resets = %d, want 1 (shutdown only; child must recover at surface level)", resets)
		}
	})

	t.Run("modal_blocked_parent_activate_does_not_unfreeze_child_recovery_clock", func(t *testing.T) {
		t.Setenv(gpuErrorDialogEnv, "0")
		plat := newScriptedPlatform()
		var childCreates atomic.Int32
		childRecovered := make(chan struct{}, 1)
		gpu := &scriptedGPUBackend{
			newSurfaceFn: func(target platform.SurfaceTarget, _ gpuOpenOptions, _ int) (gpuSurface, error) {
				if target.MetalLayer != 2 {
					return &scriptedSurface{}, nil
				}
				n := childCreates.Add(1)
				if n == 1 {
					return &scriptedSurface{
						renderFn: func() error {
							return webgpu.WrapStage(webgpu.StageSurface, errors.New("child transient surface loss"))
						},
					}, nil
				}
				return &scriptedSurface{
					renderFn: func() error {
						select {
						case childRecovered <- struct{}{}:
						default:
						}
						return nil
					},
				}, nil
			},
		}

		now := time.Unix(20000, 0)
		var (
			stillPausedWhenBlocked     bool
			stillHiddenWhenBlocked     bool
			stillPausedAfterModalClose bool
			recovered                  atomic.Bool
		)
		err := runWithPlatform(AppOptions{}, plat, testFonts(t), gpu, false, nil, nil, nil, func(app *App) {
			app.OnError(func(error) {})
			app.clock = &now
			parent := app.OpenWindow(WindowOptions{Title: "Parent", Width: 200, Height: 120}, newView(func(*Cx) Element { return Div() }))
			child := app.OpenWindow(WindowOptions{Title: "Child", Width: 180, Height: 100, Parent: parent}, newView(func(*Cx) Element { return Div() }))
			go func() {
				deadline := time.Now().Add(3 * time.Second)
				for time.Now().Before(deadline) {
					ready := make(chan bool, 1)
					app.Post(func() { ready <- child.rt.surfaceState == surfaceRecovering })
					if <-ready {
						break
					}
					time.Sleep(5 * time.Millisecond)
				}
				done := make(chan struct{})
				app.Post(func() {
					parent.Hide()
					modal := app.OpenWindow(WindowOptions{
						Title:  "AppModal",
						Width:  160,
						Height: 90,
						Modal:  WindowModalityApplication,
					}, newView(func(*Cx) Element { return Div() }))
					now = now.Add(5 * time.Second)
					// Activate on modal-blocked hidden parent must bail early without
					// unhiding or unfreezing child's paused GPU recovery clock.
					parent.Activate()
					stillHiddenWhenBlocked = parent.rt.hidden && child.rt.hidden
					stillPausedWhenBlocked = !app.gpuRecoveryPausedAt.IsZero()

					// Close modal blocker: unrelated window close must NOT clear
					// gpuRecoveryStart or gpuRecoveryPausedAt while child is still
					// in surfaceRecovering.
					modal.Close()
					stillPausedAfterModalClose = !app.gpuRecoveryPausedAt.IsZero() && !app.gpuRecoveryStart.IsZero()

					// Stay hidden another 10s (15s total > 10s cap), then activate
					// parent and confirm child still recovers cleanly.
					now = now.Add(10 * time.Second)
					app.runTimers()
					parent.Activate()
					now = now.Add(200 * time.Millisecond)
					app.runTimers()
					close(done)
				})
				<-done
				select {
				case <-childRecovered:
					recovered.Store(true)
					app.Post(func() { app.Quit() })
				case <-time.After(3 * time.Second):
					app.Post(func() { app.Quit() })
				}
			}()
		})
		if err != nil {
			t.Fatalf("Run = %v, want nil", err)
		}
		if !recovered.Load() {
			t.Fatal("child window did not recover before timeout")
		}
		if got := childCreates.Load(); got != 2 {
			t.Fatalf("child surface creates = %d, want 2 (initial + 1 window-level recreate)", got)
		}
		if !stillHiddenWhenBlocked || !stillPausedWhenBlocked {
			t.Fatalf("modal-blocked parent.Activate: stillHidden=%v stillPaused=%v, want all true",
				stillHiddenWhenBlocked, stillPausedWhenBlocked)
		}
		if !stillPausedAfterModalClose {
			t.Fatal("closing unrelated modal window cleared gpuRecoveryPausedAt/gpuRecoveryStart while hidden child was still surfaceRecovering")
		}
		gpu.mu.Lock()
		resets := gpu.resets
		gpu.mu.Unlock()
		if resets != 1 {
			t.Fatalf("resets = %d, want 1 (shutdown only)", resets)
		}
	})
}
