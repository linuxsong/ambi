//go:build darwin && !ios && arm64

package ui

import (
	"fmt"
	"image"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/text"
)

type darwinNSSize struct{ W, H float64 }

func resizeDarwinTestWindow(w, h float64) bool {
	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	if nsApp == 0 {
		return false
	}
	windows := nsApp.Send(objc.RegisterName("windows"))
	if windows == 0 {
		return false
	}
	count := uint64(windows.Send(objc.RegisterName("count")))
	selObjAt := objc.RegisterName("objectAtIndex:")
	selIsVisible := objc.RegisterName("isVisible")
	selSetContentSize := objc.RegisterName("setContentSize:")
	var target objc.ID
	for i := uint64(0); i < count; i++ {
		nw := windows.Send(selObjAt, i)
		if nw == 0 {
			continue
		}
		if uint8(nw.Send(selIsVisible)) != 0 {
			target = nw
			break
		}
		if target == 0 {
			target = nw
		}
	}
	if target == 0 {
		return false
	}
	target.Send(selSetContentSize, darwinNSSize{W: w, H: h})
	return true
}

const darwinThreadedChildEnv = "AMBI_DARWIN_THREADED_GUI_CHILD"

func maybeRunDarwinGUIThreadedChild() {
	if os.Getenv(darwinThreadedChildEnv) != "1" {
		return
	}
	if err := runDarwinGUIThreadedChild(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runDarwinGUIThreadedChild() error {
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
	if app.gpu == nil {
		return ErrNoRenderer
	}
	app.executor = selectRenderExecutor(app, true)

	var (
		appErrs []error
		win     *Window
		exec    = app.executor.(*threadedRenderExecutor)
	)
	app.OnError(func(e error) {
		appErrs = append(appErrs, e)
	})

	phaseErr := make(chan error, 1)
	done := make(chan struct{})

	waitUI := func(what string, timeout time.Duration, cond func() bool) error {
		deadline := time.Now().Add(timeout)
		for {
			res := make(chan bool, 1)
			plat.Post(func() {
				res <- cond()
			})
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
			time.Sleep(10 * time.Millisecond)
		}
	}

	label := "ADR-040 macOS threaded"
	view := newView(func(*Cx) Element {
		return Div().ID("root").Column().Size(200).Background(RGB(0xf0f4f8)).
			Child(Div().ID("swatch").Width(120).Height(48).Background(RGB(0x2563eb))).
			Child(Text(label).ID("txt").FontSize(18).TextColor(RGB(0x111827)))
	})

	runErr := plat.Run(func() {
		app.watchSystemPreferences()
		app.watchScrollbarPreference()
		app.watchLocale()
		win = app.OpenWindow(WindowOptions{Title: "ambi threaded gui", Width: 320, Height: 240}, view)
		go func() {
			defer close(done)
			if err := waitUI("initial frame presented on render thread", 5*time.Second, func() bool {
				return win != nil && win.rt.visualGen >= 1 && !win.rt.visualStale
			}); err != nil {
				phaseErr <- err
				plat.Post(app.Quit)
				return
			}

			// Exercise dynamic real window resize & SyncResize path on live macOS window.
			resizedDone := make(chan struct{})
			resizedOK := false
			var genBefore uint64
			plat.Post(func() {
				genBefore = win.rt.visualGen
				resizedOK = resizeDarwinTestWindow(420, 300)
				(*platformHandler)(win.rt).Frame(platform.FrameInfo{SyncResize: true})
				close(resizedDone)
			})
			<-resizedDone
			if !resizedOK {
				phaseErr <- fmt.Errorf("failed to resize macOS test NSWindow")
				plat.Post(app.Quit)
				return
			}
			if err := waitUI("resized frame presented", 5*time.Second, func() bool {
				return win.rt.width == 420 && win.rt.height == 300 && win.rt.visualGen > genBefore && !win.rt.visualStale
			}); err != nil {
				phaseErr <- err
				plat.Post(app.Quit)
				return
			}

			// Exercise Hide -> dirty commit while hidden -> Activate visibility recovery.
			plat.Post(func() { win.Hide() })
			if err := waitUI("window hidden", 2*time.Second, func() bool {
				return !win.Visible() && win.rt.platHidden
			}); err != nil {
				phaseErr <- err
				plat.Post(app.Quit)
				return
			}
			var (
				genAfterHide uint64
				semAfterHide uint64
			)
			hiddenDirtyPosted := make(chan struct{})
			plat.Post(func() {
				genAfterHide = win.rt.visualGen
				semAfterHide = win.rt.semRev
				label = "ADR-040 macOS threaded (hidden update)"
				win.rt.invalidate(view)
				close(hiddenDirtyPosted)
			})
			<-hiddenDirtyPosted
			if err := waitUI("hidden dirty frame committed as stale", 2*time.Second, func() bool {
				return !win.Visible() && win.rt.semRev > semAfterHide && win.rt.visualStale && win.rt.visualGen == genAfterHide
			}); err != nil {
				phaseErr <- err
				plat.Post(app.Quit)
				return
			}
			plat.Post(func() { win.Activate() })
			if err := waitUI("frame presented after Activate", 5*time.Second, func() bool {
				return win.Visible() && win.rt.visualGen > genAfterHide && !win.rt.visualStale
			}); err != nil {
				phaseErr <- err
				plat.Post(app.Quit)
				return
			}

			// Exercise async screenshot on the render thread and verify rendered pixels.
			type shotOut struct {
				img *image.RGBA
				err error
			}
			shotCh := make(chan shotOut, 1)
			var winScale float32
			plat.Post(func() {
				winScale = win.rt.scale
				exec.renderScreenshot(win.rt, win.rt.presented.scene, func(img *image.RGBA, shotErr error) {
					shotCh <- shotOut{img: img, err: shotErr}
				})
			})
			select {
			case out := <-shotCh:
				if out.err != nil {
					phaseErr <- fmt.Errorf("async screenshot failed: %w", out.err)
					plat.Post(app.Quit)
					return
				}
				if out.img == nil || out.img.Bounds().Empty() {
					phaseErr <- fmt.Errorf("async screenshot returned empty image: %v", out.img)
					plat.Post(app.Quit)
					return
				}
				sc := float64(winScale)
				if sc <= 0 {
					sc = 1
				}
				sw := out.img.RGBAAt(int(60*sc), int(24*sc))
				bg := out.img.RGBAAt(int(160*sc), int(24*sc))
				if sw.A < 200 || sw.B <= sw.R+80 || sw.B < 180 {
					phaseErr <- fmt.Errorf("unexpected swatch pixel %+v (scale=%v)", sw, sc)
					plat.Post(app.Quit)
					return
				}
				if bg.A < 200 || bg.R < 200 || bg.G < 200 || bg.B < 200 {
					phaseErr <- fmt.Errorf("unexpected background pixel %+v (scale=%v)", bg, sc)
					plat.Post(app.Quit)
					return
				}
			case <-time.After(5 * time.Second):
				phaseErr <- fmt.Errorf("async screenshot timed out")
				plat.Post(app.Quit)
				return
			}

			// Trigger regular close + DeferredDestroy + graceful shutdown barrier.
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
	if len(appErrs) > 0 {
		return fmt.Errorf("app reported errors: %v", appErrs)
	}
	if !exec.isStopped() {
		return fmt.Errorf("threadedRenderExecutor did not stop on shutdown")
	}
	return nil
}

// TestDarwinGUIThreadedWindowResizeAndScreenshot launches an isolated child process
// on the macOS AppKit main thread with real Metal/wgpu-native and inherits any
// Main Thread Checker DYLD instrumentation from the environment.
func TestDarwinGUIThreadedWindowResizeAndScreenshot(t *testing.T) {
	if os.Getenv("AMBI_GUI_TESTS") != "1" {
		t.Skip("set AMBI_GUI_TESTS=1 to run real macOS GUI tests")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	env := make([]string, 0, len(os.Environ())+2)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, darwinThreadedChildEnv+"=") {
			env = append(env, kv)
		}
	}
	env = append(env, darwinThreadedChildEnv+"=1")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("macOS threaded GUI child failed: %v\n%s", err, out)
	}
}
