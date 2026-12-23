//go:build darwin && !ios && arm64

package darwin

import (
	"errors"
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type probeLayerMode uint8

const (
	probeViewLayer probeLayerMode = iota
	probeDetachedSublayer
	probeDelegateSublayer
)

func (m probeLayerMode) String() string {
	switch m {
	case probeViewLayer:
		return "view-layer"
	case probeDetachedSublayer:
		return "detached-sublayer"
	case probeDelegateSublayer:
		return "delegate-isolated-sublayer"
	default:
		return "unknown"
	}
}

func (m probeLayerMode) usesSublayer() bool {
	return m == probeDetachedSublayer || m == probeDelegateSublayer
}

type renderProbeCmdKind uint8

const (
	probeCmdRender renderProbeCmdKind = iota + 1
	probeCmdResize
	probeCmdStop
)

type renderProbeCmd struct {
	kind   renderProbeCmdKind
	width  int
	height int
	color  scene.Color
	reply  chan error
}

var (
	probeDelegateOnce       sync.Once
	probeDelegateClass      objc.Class
	probeDelegateErr        error
	probeNSNull             objc.ID
	probeDelegateOcclusions sync.Map // objc.ID -> *atomic.Uint64
)

func registerProbeMetalLayerDelegateClass() (objc.Class, error) {
	probeDelegateOnce.Do(func() {
		probeNSNull = send(class("NSNull"), "null")
		if probeNSNull != 0 {
			send(probeNSNull, "retain")
		}
		probeDelegateClass, probeDelegateErr = objc.RegisterClass(
			"AmbiProbeMetalLayerDelegate",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{Cmd: sel("window"), Fn: func(self objc.ID, _ objc.SEL) objc.ID {
					return self
				}},
				{Cmd: sel("occlusionState"), Fn: func(self objc.ID, _ objc.SEL) uint64 {
					if v, ok := probeDelegateOcclusions.Load(self); ok {
						return v.(*atomic.Uint64).Load()
					}
					return occlusionVisible
				}},
				{Cmd: sel("actionForLayer:forKey:"), Fn: func(_ objc.ID, _ objc.SEL, _, _ objc.ID) objc.ID {
					return probeNSNull
				}},
			},
		)
	})
	return probeDelegateClass, probeDelegateErr
}

// TestGUIRenderThreadMetalProbe verifies ADR-040 stage 2 step 1 on macOS:
// running wgpunative.Open, CreateSurface, Configure, Acquire, submit, Present,
// resize, hide/occlusion/restore, and Close on a dedicated OS-locked render
// thread. Run under Apple's libMainThreadChecker.dylib (preloading AppKit) to
// compare view.layer, a delegate-nil sublayer, and a sublayer isolated with a
// thread-safe NSObject CALayerDelegate + explicit CATransaction commit/flush.
func TestGUIRenderThreadMetalProbe(t *testing.T) {
	requireVisibleGUI(t)
	lib, err := wgpunative.Load()
	if errors.Is(err, wgpunative.ErrLibraryNotFound) {
		skipOrRequireGPU(t, fmt.Errorf("wgpu-native unavailable (run scripts/fetch-wgpu.sh): %w", err))
	}
	if err != nil {
		t.Fatal(err)
	}

	t.Run("mtc-control", func(t *testing.T) {
		if os.Getenv("AMBI_TEST_MTC_CONTROL") != "1" {
			t.Skip("set AMBI_TEST_MTC_CONTROL=1 to run the intentional off-main-thread AppKit probe")
		}
		rec := &recorder{}
		w := openWindow(t, platform.WindowOptions{Title: "mtc control", Width: 200, Height: 150}, rec)
		done := make(chan [3]uintptr, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			withPool(func() {
				win := uintptr(send(w.view, "window"))
				occ := uintptr(send(w.nsWindow, "occlusionState"))
				ca := uintptr(send(class("CATransaction"), "currentState"))
				done <- [3]uintptr{win, occ, ca}
			})
		}()
		res := <-done
		t.Logf("off-main -[NSView window]=%#x -[NSWindow occlusionState]=%#x +[CATransaction currentState]=%#x", res[0], res[1], res[2])
	})

	t.Run("view-layer", func(t *testing.T) {
		runRenderThreadMetalProbe(t, lib, probeViewLayer)
	})

	t.Run("detached-sublayer", func(t *testing.T) {
		runRenderThreadMetalProbe(t, lib, probeDetachedSublayer)
	})

	t.Run("delegate-isolated-sublayer", func(t *testing.T) {
		runRenderThreadMetalProbe(t, lib, probeDelegateSublayer)
	})
}

func runRenderThreadMetalProbe(t *testing.T, lib *wgpunative.Library, mode probeLayerMode) {
	t.Helper()
	rec := &recorder{}
	w := openWindow(t, platform.WindowOptions{
		Title: "ambi render thread probe", Width: 240, Height: 160, Resizable: true,
	}, rec)

	flushCATransaction := mode == probeDelegateSublayer || os.Getenv("AMBI_TEST_MTC_FLUSH") == "1"

	var (
		target        platform.SurfaceTarget
		sublayer      objc.ID
		layerDelegate objc.ID
		occState      atomic.Uint64
		pw, ph        int
	)
	syncOcc := func() {
		occ := uint64(send(w.nsWindow, "occlusionState"))
		occState.Store(occ)
	}

	onMain(t, func() {
		width, height, scale := w.Size()
		pw, ph = int(math.Round(float64(width*scale))), int(math.Round(float64(height*scale)))
		syncOcc()
		if !mode.usesSublayer() {
			target = w.Target()
			del := send(w.layer, "delegate")
			delClass := ""
			if del != 0 {
				delClass = goString(send(del, "className"))
			}
			t.Logf("mode=%s view.layer=%#x delegate=%#x delegateIsView=%v delegateClass=%q",
				mode, target.MetalLayer, uintptr(del), del == w.view, delClass)
			return
		}
		sublayer = send(class("CAMetalLayer"), "layer")
		if sublayer == 0 {
			panic("CAMetalLayer creation failed")
		}
		send(sublayer, "retain")
		if mode == probeDelegateSublayer {
			cls, err := registerProbeMetalLayerDelegateClass()
			if err != nil {
				panic(err)
			}
			layerDelegate = send(objc.ID(cls), "new")
			if layerDelegate == 0 {
				panic("AmbiProbeMetalLayerDelegate creation failed")
			}
			probeDelegateOcclusions.Store(layerDelegate, &occState)
			send(sublayer, "setDelegate:", layerDelegate)
		}
		syncDetachedSublayer(sublayer, float64(width), float64(height), float64(scale))
		parent := w.viewLayer
		if parent == 0 {
			parent = w.layer
		}
		send(parent, "addSublayer:", sublayer)
		target = platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: uintptr(sublayer)}
		t.Logf("mode=%s sublayer=%#x delegate=%#x parent=%#x",
			mode, target.MetalLayer, uintptr(send(sublayer, "delegate")), uintptr(parent))
	})

	cmds := make(chan renderProbeCmd, 8)
	ready := make(chan error, 1)
	stopped := make(chan error, 1)

	configureSurface := func(surf *gpu.Surface, curW, curH int) error {
		if mode != probeDelegateSublayer {
			err := surf.Configure(curW, curH)
			if flushCATransaction {
				caBefore := uintptr(send(class("CATransaction"), "currentState"))
				send(class("CATransaction"), "flush")
				caAfter := uintptr(send(class("CATransaction"), "currentState"))
				t.Logf("after Configure (flush=%v): CATransaction before=%#x after=%#x", flushCATransaction, caBefore, caAfter)
			}
			return err
		}
		send(class("CATransaction"), "begin")
		send(class("CATransaction"), "setDisableActions:", true)
		err := surf.Configure(curW, curH)
		send(class("CATransaction"), "commit")
		send(class("CATransaction"), "flush")
		if ca := uintptr(send(class("CATransaction"), "currentState")); ca != 0 {
			t.Errorf("CATransaction currentState=%#x after explicit Configure commit+flush, want 0", ca)
		}
		return err
	}

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		var (
			ctx  *gpu.Context
			surf *gpu.Surface
			sc   scene.Scene
			curW = pw
			curH = ph
		)
		cleanup := func() error {
			var devErr error
			withPool(func() {
				if surf != nil {
					surf.Close()
					surf = nil
				}
				if ctx != nil {
					devErr = ctx.DeviceError()
					ctx.Close()
					ctx = nil
				}
			})
			return devErr
		}

		var initErr error
		withPool(func() {
			device, err := wgpunative.Open(lib, &target)
			if err != nil {
				initErr = err
				return
			}
			ctx, err = gpu.NewContext(device)
			if err != nil {
				device.Close()
				initErr = err
				return
			}
			surf, err = ctx.NewSurface(target)
			if err != nil {
				initErr = err
				return
			}
			initErr = configureSurface(surf, curW, curH)
		})
		if initErr != nil {
			_ = cleanup()
			ready <- initErr
			stopped <- nil
			return
		}
		ready <- nil

		for cmd := range cmds {
			switch cmd.kind {
			case probeCmdStop:
				stopped <- cleanup()
				return
			case probeCmdResize:
				curW, curH = cmd.width, cmd.height
				var err error
				withPool(func() {
					err = configureSurface(surf, curW, curH)
					if err == nil {
						err = renderProbeFrame(&sc, surf, curW, curH, cmd.color)
						if mode == probeDelegateSublayer {
							if ca := uintptr(send(class("CATransaction"), "currentState")); ca != 0 {
								t.Errorf("CATransaction currentState=%#x after resize renderProbeFrame, want 0", ca)
							}
						}
					}
				})
				cmd.reply <- err
			case probeCmdRender:
				var err error
				withPool(func() {
					if flushCATransaction {
						send(class("CATransaction"), "flush")
					}
					err = renderProbeFrame(&sc, surf, curW, curH, cmd.color)
					if mode == probeDelegateSublayer {
						if ca := uintptr(send(class("CATransaction"), "currentState")); ca != 0 {
							t.Errorf("CATransaction currentState=%#x after renderProbeFrame, want 0", ca)
						}
					}
				})
				cmd.reply <- err
			}
		}
		stopped <- cleanup()
	}()

	var stopOnce sync.Once
	stopRender := func() {
		stopOnce.Do(func() {
			cmds <- renderProbeCmd{kind: probeCmdStop}
			if err := <-stopped; err != nil {
				t.Errorf("render thread cleanup device error: %v", err)
			}
			if sublayer != 0 || layerDelegate != 0 {
				onMain(t, func() {
					if sublayer != 0 {
						send(sublayer, "setDelegate:", objc.ID(0))
						send(sublayer, "removeFromSuperlayer")
						send(sublayer, "release")
						sublayer = 0
					}
					if layerDelegate != 0 {
						probeDelegateOcclusions.Delete(layerDelegate)
						send(layerDelegate, "release")
						layerDelegate = 0
					}
				})
			}
		})
	}
	t.Cleanup(stopRender)

	if err := <-ready; err != nil {
		t.Fatalf("render thread initialization failed: %v", err)
	}

	var layerDevice uintptr
	onMain(t, func() {
		if mode.usesSublayer() {
			layerDevice = uintptr(send(sublayer, "device"))
		} else {
			layerDevice = uintptr(send(w.layer, "device"))
		}
	})
	if layerDevice == 0 {
		t.Fatal("wgpu did not assign an MTLDevice to the target CAMetalLayer")
	}

	sendRender := func(c scene.Color) error {
		reply := make(chan error, 1)
		cmds <- renderProbeCmd{kind: probeCmdRender, color: c, reply: reply}
		return <-reply
	}
	sendResize := func(width, height int, c scene.Color) error {
		reply := make(chan error, 1)
		cmds <- renderProbeCmd{kind: probeCmdResize, width: width, height: height, color: c, reply: reply}
		return <-reply
	}

	teal := scene.Color{R: 0.1, G: 0.5, B: 0.6, A: 1}
	amber := scene.Color{R: 0.9, G: 0.6, B: 0.1, A: 1}
	presented := 0
	for range 10 {
		onMain(t, syncOcc)
		err := sendRender(teal)
		switch {
		case err == nil:
			presented++
		case errors.Is(err, gpu.ErrSkipped):
		default:
			t.Fatalf("initial render failed: %v", err)
		}
		if presented >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if presented == 0 {
		var occlusion uint64
		onMain(t, func() { occlusion = uint64(send(w.nsWindow, "occlusionState")) })
		if occlusion&(1<<1) == 0 {
			t.Skipf("window occluded (occlusionState %#x, screen locked or asleep)", occlusion)
		}
		t.Fatal("visible window presented 0 initial frames from render thread")
	}

	// Hide/occlusion round-trip while render thread stays active.
	var hideOcc uint64
	onMain(t, func() {
		send(w.nsWindow, "orderOut:", objc.ID(0))
		hideOcc = uint64(send(w.nsWindow, "occlusionState"))
		occState.Store(hideOcc)
	})
	hideErr := sendRender(amber)
	if hideErr != nil && !errors.Is(hideErr, gpu.ErrSkipped) {
		t.Fatalf("render while hidden failed unexpectedly: %v", hideErr)
	}
	var afterOcc uint64
	var afterHideErr error
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		onMain(t, func() {
			afterOcc = uint64(send(w.nsWindow, "occlusionState"))
			occState.Store(afterOcc)
		})
		afterHideErr = sendRender(amber)
		if errors.Is(afterHideErr, gpu.ErrSkipped) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Logf("hide probe: immediate occ=%#x err=%v; settled occ=%#x err=%v", hideOcc, hideErr, afterOcc, afterHideErr)

	onMain(t, func() {
		send(w.nsWindow, "makeKeyAndOrderFront:", objc.ID(0))
		syncOcc()
	})
	restored := false
	for range 12 {
		onMain(t, syncOcc)
		err := sendRender(amber)
		if err == nil {
			restored = true
			break
		}
		if !errors.Is(err, gpu.ErrSkipped) {
			t.Fatalf("render after restore failed: %v", err)
		}
		time.Sleep(16 * time.Millisecond)
	}
	if !restored {
		t.Fatal("failed to resume presentation after restoring window")
	}

	// Check genuine occlusion via miniaturize: (unlike orderOut:, macOS drops NSWindowOcclusionStateVisible cleanly).
	onMain(t, func() {
		send(w.nsWindow, "miniaturize:", objc.ID(0))
		syncOcc()
	})
	var mini bool
	miniDeadline := time.Now().Add(2 * time.Second)
	for !mini && time.Now().Before(miniDeadline) {
		onMain(t, func() { mini = sendBool(w.nsWindow, "isMiniaturized") })
		time.Sleep(15 * time.Millisecond)
	}
	var miniOcc uint64
	var miniErr error
	if mini {
		occDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(occDeadline) {
			onMain(t, func() {
				miniOcc = uint64(send(w.nsWindow, "occlusionState"))
				occState.Store(miniOcc)
			})
			if miniOcc&occlusionVisible == 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		miniErr = sendRender(amber)
		if miniOcc&occlusionVisible == 0 && !errors.Is(miniErr, gpu.ErrSkipped) {
			t.Fatalf("occluded miniaturized render got err=%v, want gpu.ErrSkipped", miniErr)
		}
		onMain(t, func() {
			send(w.nsWindow, "deminiaturize:", objc.ID(0))
			syncOcc()
		})
		deminiDeadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deminiDeadline) {
			var still bool
			onMain(t, func() {
				still = sendBool(w.nsWindow, "isMiniaturized")
				syncOcc()
			})
			if !still {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	t.Logf("miniaturize probe: mini=%v occ=%#x err=%v", mini, miniOcc, miniErr)

	// Restore presentation after miniaturize.
	restored = false
	for range 20 {
		onMain(t, syncOcc)
		err := sendRender(amber)
		if err == nil {
			restored = true
			break
		}
		if !errors.Is(err, gpu.ErrSkipped) {
			t.Fatalf("render after deminiaturize failed: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !restored {
		t.Fatal("failed to resume presentation after deminiaturize")
	}

	// Dynamic resize steps on main thread followed by Configure+Render on render thread.
	for _, size := range []nsSize{{W: 320, H: 200}, {W: 400, H: 260}} {
		var newW, newH int
		var scale float32
		onMain(t, func() {
			send(w.nsWindow, "setContentSize:", size)
			lw, lh, ls := w.Size()
			scale = ls
			newW, newH = int(math.Round(float64(lw*ls))), int(math.Round(float64(lh*ls)))
			if mode.usesSublayer() {
				syncDetachedSublayer(sublayer, float64(lw), float64(lh), float64(ls))
			}
			syncOcc()
		})
		resumed := false
		for range 5 {
			err := sendResize(newW, newH, teal)
			if err == nil {
				resumed = true
				break
			}
			if !errors.Is(err, gpu.ErrSkipped) {
				t.Fatalf("resize (%dx%d) render failed: %v", newW, newH, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !resumed {
			t.Fatalf("resize (%dx%d) never presented", newW, newH)
		}
		var drawable nsSize
		onMain(t, func() {
			if mode.usesSublayer() {
				drawable = msgSize(sublayer, sel("drawableSize"))
			} else {
				drawable = msgSize(w.layer, sel("drawableSize"))
			}
		})
		if drawable.W != math.Round(size.W*float64(scale)) || drawable.H != math.Round(size.H*float64(scale)) {
			t.Fatalf("drawable %+v after resize to %+v at scale %v", drawable, size, scale)
		}
	}

	stopRender()
	t.Logf("mode=%s: initial=%d, hideErr=%v, restore=ok, resizes=ok, device=%#x", mode, presented, hideErr, layerDevice)
}

func syncDetachedSublayer(sublayer objc.ID, width, height, scale float64) {
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", true)
	defer send(class("CATransaction"), "commit")
	send(sublayer, "setContentsScale:", scale)
	send(sublayer, "setFrame:", nsRect{Size: nsSize{W: width, H: height}})
	pw, ph := math.Round(width*scale), math.Round(height*scale)
	if pw >= 1 && ph >= 1 {
		send(sublayer, "setDrawableSize:", nsSize{W: pw, H: ph})
	}
	send(sublayer, "setOpaque:", true)
}

func renderProbeFrame(sc *scene.Scene, surf *gpu.Surface, pw, ph int, bg scene.Color) error {
	sc.Reset(pw, ph, bg)
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: 16, Y: 16, W: float32(pw) / 2, H: float32(ph) / 3},
		Fill:   scene.Color{R: 1, G: 0.8, B: 0.2, A: 1},
		Radii:  scene.UniformRadii(12),
	})
	return surf.Render(sc, nil)
}
