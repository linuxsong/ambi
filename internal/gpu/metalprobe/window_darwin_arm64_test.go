//go:build darwin && arm64 && !ios

package metalprobe

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/scene"
)

// TestMain owns AppKit. The test goroutine only acquires and presents Metal
// drawables. Keep NSWindow creation, sizing and teardown on the main thread.
func init() { runtime.LockOSThread() }

var mainCalls = make(chan func())

func onMain(fn func()) {
	done := make(chan struct{})
	mainCalls <- func() { defer close(done); fn() }
	<-done
}

func TestMain(m *testing.M) {
	if os.Getenv("AMBI_METAL_WINDOW") != "1" {
		os.Exit(m.Run())
	}
	for _, name := range []string{"AppKit", "QuartzCore"} {
		if _, err := purego.Dlopen("/System/Library/Frameworks/"+name+".framework/"+name, purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
			panic(err)
		}
	}
	pool := send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
	app := send(objc.ID(objc.GetClass("NSApplication")), "sharedApplication")
	send(app, "setActivationPolicy:", int64(0)) // regular
	send(app, "finishLaunching")
	send(app, "activateIgnoringOtherApps:", true)
	done := make(chan int, 1)
	go func() { done <- m.Run() }()
	for {
		select {
		case code := <-done:
			send(pool, "drain")
			os.Exit(code)
		case fn := <-mainCalls:
			fn()
		default:
			inner := send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
			until := send(objc.ID(objc.GetClass("NSDate")), "dateWithTimeIntervalSinceNow:", 0.01)
			event := send(app, "nextEventMatchingMask:untilDate:inMode:dequeue:", ^uint64(0), until, text("kCFRunLoopDefaultMode"), true)
			if event != 0 {
				send(app, "sendEvent:", event)
			}
			send(app, "updateWindows")
			send(inner, "drain")
		}
	}
}

type probeWindow struct{ win, layer objc.ID }

func openWindow(t *testing.T, m metal, x float64) *probeWindow {
	t.Helper()
	type rect struct{ X, Y, W, H float64 }
	w := new(probeWindow)
	onMain(func() {
		w.win = send(send(objc.ID(objc.GetClass("NSWindow")), "alloc"), "initWithContentRect:styleMask:backing:defer:", rect{x, 100, 320, 180}, uint64(1), uint64(2), false)
		send(w.win, "setReleasedWhenClosed:", false)
		send(w.win, "setTitle:", text("Ambi Metal probe"))
		view := send(w.win, "contentView")
		send(view, "setWantsLayer:", true)
		w.layer = send(objc.ID(objc.GetClass("CAMetalLayer")), "layer")
		send(w.layer, "setDevice:", m.device)
		send(w.layer, "setPixelFormat:", bgra8Unorm)
		send(w.layer, "setFramebufferOnly:", true)
		send(w.layer, "setFrame:", rect{W: 320, H: 180})
		send(send(view, "layer"), "addSublayer:", w.layer)
		send(w.win, "makeKeyAndOrderFront:", objc.ID(0))
		send(objc.ID(objc.GetClass("CATransaction")), "flush")
	})
	require(t, w.win, "NSWindow")
	require(t, w.layer, "CAMetalLayer")
	return w
}

func (w *probeWindow) close() {
	onMain(func() {
		send(w.win, "close")
		send(w.win, "release")
	})
}

func layerTransaction(fn func()) {
	ca := objc.ID(objc.GetClass("CATransaction"))
	send(ca, "begin")
	send(ca, "setDisableActions:", true)
	fn()
	send(ca, "commit")
	send(ca, "flush")
}

func (w *probeWindow) present(t *testing.T, m metal, name string, marker scene.Color) <-chan float64 {
	t.Helper()
	sc := scenes()[name]
	width, height := float32(sc.Width), float32(sc.Height)
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: width * .3, Y: height * .3, W: width * .4, H: height * .4}, Fill: marker})
	type size struct{ W, H float64 }
	var occlusion objc.ID
	onMain(func() {
		layerTransaction(func() {
			send(w.layer, "setDrawableSize:", size{float64(sc.Width), float64(sc.Height)})
		})
	})
	const visible = 1 << 1 // NSWindowOcclusionStateVisible
	deadline := time.Now().Add(time.Second)
	for {
		onMain(func() { occlusion = send(w.win, "occlusionState") })
		if occlusion&visible != 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Logf("%s occlusionState=%#x", name, occlusion)
	// Let WindowServer observe the new layer size before timing the frame.
	time.Sleep(30 * time.Millisecond)
	feedback := w.submit(t, m, sc)
	w.checkMarker(t, name, marker)
	return feedback
}

func (w *probeWindow) submit(t *testing.T, m metal, sc *scene.Scene) <-chan float64 {
	t.Helper()
	feedback := make(chan float64, 1)
	handler := objc.NewBlock(func(_ objc.Block, d objc.ID) {
		feedback <- objc.Send[float64](d, objc.RegisterName("presentedTime"))
	})
	defer handler.Release()
	// Release all frame-local references before waiting for Core Animation.
	func() {
		pool := send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
		defer send(pool, "drain")
		drawable := require(t, send(w.layer, "nextDrawable"), "nextDrawable")
		if send(drawable, "layer") != w.layer {
			t.Fatal("drawable belongs to a different layer")
		}
		send(drawable, "addPresentedHandler:", handler)
		m.replay(t, sc, drawable)
		send(objc.ID(objc.GetClass("CATransaction")), "flush")
	}()
	return feedback
}

// Wait after all submissions, so a missing callback cannot prevent checking
// the next frame or the other window. A marker never counts as a timestamp.
func checkTiming(t *testing.T, device string, frames []<-chan float64) {
	positive := 0
	for i, ch := range frames {
		select {
		case at := <-ch:
			t.Logf("frame %d presentedTime=%.6f", i+1, at)
			if at > 0 {
				positive++
			}
		case <-time.After(4 * time.Second):
			t.Logf("frame %d no presentation feedback", i+1)
		}
	}
	if positive == len(frames) {
		return
	}
	// Hosted macOS can validate WindowServer contents without a hardware
	// presentation clock. Only this explicit VM run may leave timing open.
	if os.Getenv("AMBI_METAL_VIRTUAL_DISPLAY") == "1" && device == "Apple Paravirtual device" {
		t.Skipf("virtual display: timing unverified (%d/%d positive timestamps)", positive, len(frames))
	}
	t.Fatalf("only %d/%d positive presentation timestamps", positive, len(frames))
}

func TestMetalWindow(t *testing.T) {
	if os.Getenv("AMBI_METAL_WINDOW") != "1" {
		t.Skip("set AMBI_METAL_WINDOW=1 in a graphical macOS session")
	}
	withMetal(t, func(m metal) {
		var frames []<-chan float64
		present := func(w *probeWindow, name string, marker scene.Color) {
			t.Helper()
			frames = append(frames, w.present(t, m, name, marker))
		}
		first := openWindow(t, m, 40)
		defer first.close()
		present(first, "border", scene.Color{R: 1, A: 1})
		func() {
			second := openWindow(t, m, 400)
			defer second.close()
			if first.layer == second.layer {
				t.Fatal("windows share a presentation layer")
			}
			present(second, "grid", scene.Color{G: 1, A: 1})
			present(first, "grid", scene.Color{B: 1, A: 1})
			present(second, "border", scene.Color{R: 1, G: 1, A: 1})
		}()
		present(first, "nested", scene.Color{B: 1, G: 1, A: 1})
		device := description(send(m.device, "name"))
		t.Run("PresentationTiming", func(t *testing.T) { checkTiming(t, device, frames) })
	})
}
