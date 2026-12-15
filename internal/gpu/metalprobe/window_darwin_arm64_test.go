//go:build darwin && arm64 && !ios

package metalprobe

import (
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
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
	send(app, "setActivationPolicy:", int64(1)) // accessory
	send(app, "finishLaunching")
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

func TestMetalWindow(t *testing.T) {
	if os.Getenv("AMBI_METAL_WINDOW") != "1" {
		t.Skip("set AMBI_METAL_WINDOW=1 in a graphical macOS session")
	}
	withMetal(t, func(m metal) {
		type rect struct{ X, Y, W, H float64 }
		type size struct{ W, H float64 }
		var win, layer objc.ID
		onMain(func() {
			win = send(send(objc.ID(objc.GetClass("NSWindow")), "alloc"), "initWithContentRect:styleMask:backing:defer:", rect{W: 320, H: 180}, uint64(1), uint64(2), false)
			send(win, "setReleasedWhenClosed:", false)
			send(win, "setTitle:", text("Ambi Metal probe"))
			view := send(win, "contentView")
			send(view, "setWantsLayer:", true)
			layer = send(objc.ID(objc.GetClass("CAMetalLayer")), "layer")
			send(layer, "setDevice:", m.device)
			send(layer, "setPixelFormat:", bgra8Unorm)
			send(layer, "setFramebufferOnly:", true)
			send(layer, "setFrame:", rect{W: 320, H: 180})
			send(send(view, "layer"), "addSublayer:", layer)
			send(win, "center")
			send(win, "orderFrontRegardless")
		})
		defer onMain(func() { send(win, "close"); send(win, "release") })
		require(t, win, "NSWindow")
		require(t, layer, "CAMetalLayer")
		cases := scenes()
		for _, name := range []string{"border", "grid", "nested"} {
			sc := cases[name]
			onMain(func() {
				send(layer, "setDrawableSize:", size{float64(sc.Width), float64(sc.Height)})
				send(objc.ID(objc.GetClass("CATransaction")), "flush")
			})
			func() {
				pool := send(objc.ID(objc.GetClass("NSAutoreleasePool")), "new")
				defer send(pool, "drain")
				drawable := require(t, send(layer, "nextDrawable"), "nextDrawable")
				m.replay(t, sc, drawable)
				deadline := time.Now().Add(4 * time.Second)
				for {
					at := objc.Send[float64](drawable, objc.RegisterName("presentedTime"))
					if at > 0 {
						t.Logf("%s %dx%d presentedTime=%.6f", name, sc.Width, sc.Height, at)
						break
					}
					if time.Now().After(deadline) {
						t.Fatalf("%s: no presentation feedback", name)
					}
					time.Sleep(10 * time.Millisecond)
				}
			}()
		}
	})
}
