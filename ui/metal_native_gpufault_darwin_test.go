//go:build darwin && !ios && arm64 && ambi_metal_native && ambi_gpufault

package ui

import (
	"errors"
	"fmt"
	"image"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/text"
)

func init() {
	metalNativeChildRunners["fault_present_1"] = func() error {
		return runMetalNativeFaultRecoverChild("present:1", GPUStageSurface, false)
	}
	metalNativeChildRunners["fault_lost_1"] = func() error {
		return runMetalNativeFaultRecoverChild("lost:1", GPUStageDeviceLost, true)
	}
	metalNativeChildRunners["fault_lost_4"] = runMetalNativeFaultLost4Child
}

func TestMetalNativeGUIFaultRecovery(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run native Metal fault-recovery GUI tests")
	}
	for _, mode := range []string{"fault_present_1", "fault_lost_1", "fault_lost_4"} {
		t.Run(mode, func(t *testing.T) {
			runMetalNativeGUISubprocess(t, mode, gpuErrorDialogEnv+"=0")
		})
	}
}

func runMetalNativeFaultRecoverChild(faultSpec string, wantStage GPUStage, expectEpochBump bool) error {
	defer webgpu.SetFaultForTest("")
	plat, err := newPlatform()
	if err != nil {
		return fmt.Errorf("newPlatform: %w", err)
	}
	fonts, err := text.NewFontSystem(text.Options{System: true})
	if err != nil {
		return fmt.Errorf("NewFontSystem: %w", err)
	}
	app := newApp(plat, fonts)
	app.gpu = newGPUBackend()
	app.executor = selectRenderExecutor(app, true)
	exec := app.executor.(*threadedRenderExecutor)

	var (
		errMu   sync.Mutex
		appErrs []error
		win     *Window
		pulse   Animated[float32]
	)
	app.OnError(func(e error) {
		errMu.Lock()
		appErrs = append(appErrs, e)
		errMu.Unlock()
	})
	view := newView(func(cx *Cx) Element {
		pulse.Loop(cx, Timing{Duration: time.Second, Easing: Linear}, 0, 60)
		return Div().ID("root").Column().WidthFull().HeightFull().Background(RGB(0xffffff)).
			Child(Div().ID("swatch").Width(100).Height(50).Background(RGB(0x2563eb))).
			Child(Div().ID("bar").Width(20 + pulse.Value(cx)).Height(12).Background(RGB(0x16a34a)))
	})

	waitUI := func(what string, timeout time.Duration, cond func() bool) error {
		deadline := time.Now().Add(timeout)
		for {
			res := make(chan bool, 1)
			plat.Post(func() { res <- cond() })
			select {
			case ok := <-res:
				if ok {
					return nil
				}
			case <-time.After(2 * time.Second):
				return fmt.Errorf("UI post stalled waiting for %s", what)
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timed out waiting for %s", what)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}

	phaseErr := make(chan error, 1)
	done := make(chan struct{})
	runErr := plat.Run(func() {
		win = app.OpenWindow(WindowOptions{Title: "Metal Fault " + faultSpec, Width: 300, Height: 220}, view)
		go func() {
			defer close(done)
			defer plat.Post(app.Quit)

			if err := waitUI("initial frame before fault", 6*time.Second, func() bool {
				return win.rt.visualGen >= 1 && !win.rt.visualStale
			}); err != nil {
				phaseErr <- err
				return
			}
			var epoch0, surfGen0, gen0 uint64
			injectDone := make(chan struct{}, 1)
			plat.Post(func() {
				epoch0 = app.deviceEpoch
				surfGen0 = win.rt.surfaceGen
				gen0 = win.rt.visualGen
				webgpu.SetFaultForTest(faultSpec)
				win.rt.invalidate(view)
				injectDone <- struct{}{}
			})
			<-injectDone

			if err := waitUI("fault observed with expected stage", 6*time.Second, func() bool {
				errMu.Lock()
				defer errMu.Unlock()
				for _, e := range appErrs {
					var ge *GPUError
					if errors.As(e, &ge) && ge.Stage == wantStage {
						return true
					}
				}
				return false
			}); err != nil {
				errMu.Lock()
				gotErrs := append([]error(nil), appErrs...)
				errMu.Unlock()
				phaseErr <- fmt.Errorf("%w (want stage %s, got %v)", err, wantStage, gotErrs)
				return
			}
			if err := waitUI("recovery frame presented after "+faultSpec, 10*time.Second, func() bool {
				epochOK := app.deviceEpoch == epoch0
				if expectEpochBump {
					epochOK = app.deviceEpoch > epoch0
				}
				return epochOK && win.rt.surfaceGen > surfGen0 && win.rt.visualGen > gen0+1 && !win.rt.visualStale && win.rt.surfaceState == surfaceReady
			}); err != nil {
				phaseErr <- err
				return
			}

			// Verify screenshot works cleanly after recovery without loading wgpu.
			type shotOut struct {
				img *image.RGBA
				err error
			}
			shotCh := make(chan shotOut, 1)
			var winScale float32
			plat.Post(func() {
				winScale = win.rt.scale
				exec.renderScreenshot(win.rt, win.rt.presented.scene, func(img *image.RGBA, err error) {
					shotCh <- shotOut{img: img, err: err}
				})
			})
			select {
			case out := <-shotCh:
				if out.err != nil {
					phaseErr <- fmt.Errorf("post-recovery screenshot failed: %w", out.err)
					return
				}
				sc := float64(winScale)
				if sc <= 0 {
					sc = 1
				}
				sw := out.img.RGBAAt(int(50*sc), int(25*sc))
				if sw.A < 200 || sw.B < 180 || sw.B <= sw.R+80 {
					phaseErr <- fmt.Errorf("post-recovery swatch pixel = %+v (scale=%v)", sw, sc)
					return
				}
			case <-time.After(5 * time.Second):
				phaseErr <- errors.New("post-recovery screenshot timed out")
				return
			}
			plat.Post(func() { win.Close() })
			phaseErr <- nil
		}()
	})
	<-done
	app.beginQuit()
	app.shutdown()

	select {
	case err := <-phaseErr:
		if err != nil {
			return err
		}
	default:
	}
	if runErr != nil {
		return fmt.Errorf("plat.Run: %w", runErr)
	}
	if !exec.isStopped() {
		return errors.New("threadedRenderExecutor did not stop cleanly")
	}
	return verifyNoWGPUError()
}

func runMetalNativeFaultLost4Child() error {
	defer webgpu.SetFaultForTest("")
	_ = os.Setenv(gpuErrorDialogEnv, "0")
	plat, err := newPlatform()
	if err != nil {
		return fmt.Errorf("newPlatform: %w", err)
	}
	fonts, err := text.NewFontSystem(text.Options{System: true})
	if err != nil {
		return fmt.Errorf("NewFontSystem: %w", err)
	}
	app := newApp(plat, fonts)
	app.gpu = newGPUBackend()
	app.executor = selectRenderExecutor(app, true)
	app.OnError(func(error) {})

	webgpu.SetFaultForTest("lost:4")
	var (
		win     *Window
		wg      sync.WaitGroup
		runDone = make(chan struct{})
	)
	view := newView(func(*Cx) Element { return Div().Size(120).Background(RGB(0xef4444)) })
	_ = plat.Run(func() {
		win = app.OpenWindow(WindowOptions{Title: "Metal Lost4", Width: 240, Height: 180}, view)
		wg.Add(1)
		go func() {
			defer wg.Done()
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				doneCh := make(chan bool, 1)
				plat.Post(func() {
					doneCh <- app.gpuState == gpuStateFatal || app.quitting
				})
				select {
				case finished := <-doneCh:
					if finished {
						return
					}
				case <-runDone:
					return
				}
				select {
				case <-time.After(25 * time.Millisecond):
				case <-runDone:
					return
				}
			}
			plat.Post(app.Quit)
		}()
	})
	close(runDone)
	wg.Wait()
	app.beginQuit()
	app.shutdown()

	var ge *GPUError
	if !errors.As(app.gpuFatalErr, &ge) || ge.Stage != GPUStageDeviceLost {
		return fmt.Errorf("lost:4 gpuFatalErr = %v, want GPUStageDeviceLost", app.gpuFatalErr)
	}
	if app.gpuInSoftwareFallback || app.gpuSoftwareTried {
		return fmt.Errorf("unexpected software fallback attempt: inFallback=%v tried=%v", app.gpuInSoftwareFallback, app.gpuSoftwareTried)
	}
	if win != nil && !win.rt.closed {
		return errors.New("window remained open after lost:4 fatal endgame")
	}
	return verifyNoWGPUError()
}
