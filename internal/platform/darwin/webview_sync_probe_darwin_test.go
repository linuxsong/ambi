//go:build darwin && !ios && arm64

package darwin

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu/wgpunative"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

const (
	probeBits    = 13
	probeCell    = 4
	probeHeight  = 8
	probeNativeX = 8
	probeGPUX    = -72
	probeY       = 8
)

type probeMarker struct{ ID, X, Y int }

// Start and end bound the capture time: CGWindowListCreateImage does not
// provide the WindowServer composition timestamp.
type probeSample struct {
	Start, End  time.Duration
	GPU, Native probeMarker
}

type probeFrame struct {
	ID                      int
	Start, Render           time.Duration
	Skipped, Occluded       bool
	Requested               platform.HostSpec
	BeforeRender, AfterSync nsRect
	Metal                   metalProbeFrame
}

type probeCapture struct {
	grab    func(nsRect, uint32, uint32, uint32) uintptr
	release func(uintptr)
}

func newProbeCapture(t *testing.T) probeCapture {
	t.Helper()
	var c probeCapture
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		t.Fatal(err)
	}
	purego.RegisterLibFunc(&c.grab, cg, "CGWindowListCreateImage")
	purego.RegisterLibFunc(&c.release, cg, "CGImageRelease")
	return c
}

func (c probeCapture) window(id uint32, reuse **image.RGBA) *image.RGBA {
	im := c.grab(nsRect{Origin: nsPoint{X: math.Inf(1), Y: math.Inf(1)}}, 8, id, 1)
	if im == 0 {
		return nil
	}
	defer c.release(im)
	w, h := int(webImageWidth(im)), int(webImageHeight(im))
	if w == 0 || h == 0 {
		return nil
	}
	r := image.Rect(0, 0, w, h)
	if *reuse == nil || (*reuse).Rect != r {
		*reuse = image.NewRGBA(r)
	}
	dst := *reuse
	space := webColorSpaceCreate()
	defer webColorSpaceRelease(space)
	ctx := webBitmapCreate(unsafe.Pointer(&dst.Pix[0]), w, h, 8, dst.Stride, space, 1)
	if ctx == 0 {
		return nil
	}
	webDrawImage(ctx, nsRect{Size: nsSize{W: float64(w), H: float64(h)}}, im)
	webContextRelease(ctx)
	runtime.KeepAlive(dst)
	return dst
}

func (c probeCapture) start(id uint32, scale int, epoch time.Time) func() []probeSample {
	stop := make(chan struct{})
	done := make(chan []probeSample, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var buf *image.RGBA
		var samples []probeSample
		ticks := time.NewTicker(4 * time.Millisecond)
		defer ticks.Stop()
		for {
			select {
			case <-stop:
				done <- samples
				return
			case <-ticks.C:
				s := probeSample{Start: time.Since(epoch)}
				img := c.window(id, &buf)
				s.End = time.Since(epoch)
				if img != nil {
					s.GPU = decodeProbeMarker(img, scale, false)
					s.Native = decodeProbeMarker(img, scale, true)
				}
				samples = append(samples, s)
			}
		}
	}()
	return func() []probeSample {
		close(stop)
		return <-done
	}
}

// The marker uses saturated guards and black/white bits, avoiding small
// channel differences between Core Animation, Metal, and capture profiles.
// The first and last guards bracket the bits; the penultimate cell is parity.
func decodeProbeMarker(im *image.RGBA, scale int, native bool) probeMarker {
	guard := func(c color.RGBA) bool {
		if native {
			return c.R > 160 && c.G < 70 && c.B > 160
		}
		return c.R < 70 && c.G > 160 && c.B > 160
	}
	cell := probeCell * scale
	minX, maxX := 0, 120*scale
	if native {
		minX, maxX = 100*scale, 230*scale
	}
	maxX = min(maxX, im.Rect.Dx()-(probeBits+3)*cell)
	for y := 0; y < min(im.Rect.Dy(), 230*scale); y++ {
		for x := minX; x < maxX; x++ {
			if !guard(im.RGBAAt(x, y)) || (x > 0 && guard(im.RGBAAt(x-1, y))) {
				continue
			}
			cx := x + cell/2
			if !guard(im.RGBAAt(cx, y)) || !guard(im.RGBAAt(cx+(probeBits+2)*cell, y)) {
				continue
			}
			id, parity := 0, 0
			ok := true
			for i := 0; i <= probeBits; i++ {
				c := im.RGBAAt(cx+(i+1)*cell, y)
				bit := 0
				switch {
				case c.R > 185 && c.G > 185 && c.B > 185:
					bit = 1
				case c.R < 65 && c.G < 65 && c.B < 65:
				default:
					ok = false
				}
				parity ^= bit
				if i < probeBits {
					id |= bit << i
				}
			}
			if ok && parity == 0 && id != 0 {
				return probeMarker{ID: id, X: x, Y: y}
			}
		}
	}
	return probeMarker{}
}

func probeBit(id, i int) bool {
	if i < probeBits {
		return id&(1<<i) != 0
	}
	parity := false
	for j := 0; j < probeBits; j++ {
		parity = parity != probeBit(id, j)
	}
	return parity
}

func addGPUProbe(sc *scene.Scene, id int, x, y, scale float32) {
	for i := 0; i < probeBits+3; i++ {
		fill := scene.Color{A: 1}
		if i == 0 || i == probeBits+2 {
			fill.G, fill.B = 1, 1
		} else if probeBit(id, i-1) {
			fill.R, fill.G, fill.B = 1, 1, 1
		}
		sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: (x + float32(i*probeCell)) * scale, Y: y * scale, W: probeCell * scale, H: probeHeight * scale}, Fill: fill})
	}
}

type nativeProbe struct {
	layers              [probeBits + 3]objc.ID
	last                int
	black, white, guard uintptr
	release             func(uintptr)
}

func makeNativeProbe(parent objc.ID) nativeProbe {
	cg, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		panic(err)
	}
	var rgb func(float64, float64, float64, float64) uintptr
	purego.RegisterLibFunc(&rgb, cg, "CGColorCreateGenericRGB")
	n := nativeProbe{black: rgb(0, 0, 0, 1), white: rgb(1, 1, 1, 1), guard: rgb(1, 0, 1, 1)}
	purego.RegisterLibFunc(&n.release, cg, "CGColorRelease")
	for i := range n.layers {
		layer := send(class("CALayer"), "layer")
		send(layer, "setFrame:", nsRect{Origin: nsPoint{X: probeNativeX + float64(i*probeCell), Y: probeY}, Size: nsSize{W: probeCell, H: probeHeight}})
		send(layer, "setZPosition:", float64(100))
		send(parent, "addSublayer:", layer)
		n.layers[i] = layer
	}
	return n
}

func (n *nativeProbe) set(id int) {
	send(class("CATransaction"), "begin")
	send(class("CATransaction"), "setDisableActions:", true)
	for i, layer := range n.layers {
		fill := n.guard
		if i > 0 && i < probeBits+2 {
			bit := probeBit(id, i-1)
			if n.last != 0 && bit == probeBit(n.last, i-1) {
				continue
			}
			fill = n.black
			if bit {
				fill = n.white
			}
		} else if n.last != 0 {
			continue
		}
		send(layer, "setBackgroundColor:", fill)
	}
	send(class("CATransaction"), "commit")
	n.last = id
}

func (n *nativeProbe) close() {
	for _, l := range n.layers {
		send(l, "removeFromSuperlayer")
	}
	for _, c := range []uintptr{n.black, n.white, n.guard} {
		n.release(c)
	}
}

type probeWindow struct {
	w       *window
	rec     *webTestHandler
	ctx     *gpu.Context
	surface *gpu.Surface
	spec    platform.HostSpec
	pw, ph  int
	scale   float32
	id      uint32
}

func openProbeWindow(t *testing.T, screen int, width, height float32) *probeWindow {
	t.Helper()
	lib, err := wgpunative.Load()
	if err != nil {
		t.Fatal(err)
	}
	p := &probeWindow{rec: &webTestHandler{allow: func(s string) bool { return s == "about:blank" }}}
	onMain(t, func() {
		w, err := newWindow(gui, platform.WindowOptions{Title: "WebView frame probe", Width: width, Height: height, Resizable: true}, p.rec)
		if err != nil {
			panic(err)
		}
		p.w = w
		s := send(send(class("NSScreen"), "screens"), "objectAtIndex:", uint64(screen))
		r := msgRect(s, sel("visibleFrame"))
		send(w.nsWindow, "setFrameOrigin:", nsPoint{X: r.Origin.X + 40, Y: r.Origin.Y + 100})
		p.id = uint32(send(w.nsWindow, "windowNumber"))
		t.Logf("screen=%q maximumHz=%d", goString(send(s, "localizedName")), send(s, "maximumFramesPerSecond"))
		target := w.Target()
		device, err := wgpunative.Open(lib, &target)
		if err != nil {
			panic(err)
		}
		p.ctx, err = gpu.NewContext(device)
		if err != nil {
			panic(err)
		}
		p.surface, err = p.ctx.NewSurface(target)
		if err != nil {
			panic(err)
		}
		p.configure()
		r0 := platform.Rect{X: 110, Y: 42, W: width - 130, H: height - 65}
		p.spec = platform.HostSpec{ID: "web", Kind: platform.HostWebView, Mode: platform.HostLive, Rect: r0, Clip: r0,
			Config: platform.WebViewConfig{Ephemeral: true}}
		w.SyncHosts([]platform.HostSpec{p.spec})
		h := w.webHosts["web"]
		send(h.view, "loadHTMLString:baseURL:", nsString("<!doctype html><body style='margin:0;background:#169747'>"), objc.ID(0))
	})
	t.Cleanup(func() { onMain(t, func() { p.surface.Close(); p.ctx.Close(); p.w.Close() }) })
	waitFor(t, "WebKit page", 5*time.Second, func() bool {
		var loaded bool
		onMain(t, func() { v := p.w.webHosts["web"].view; loaded = send(v, "URL") != 0 && !sendBool(v, "isLoading") })
		return loaded
	})
	return p
}

func (p *probeWindow) configure() {
	w, h, s := p.w.Size()
	p.scale = s
	p.pw, p.ph = int(math.Round(float64(w*s))), int(math.Round(float64(h*s)))
	if err := p.surface.Configure(p.pw, p.ph); err != nil {
		panic(err)
	}
}

type probeRun struct {
	name                                          string
	frames                                        int
	capture, transaction, pressure, resize, slide bool
	drawables                                     int
	wrap, paced, manual, flush                    bool
}

func probeDistribution[T ~float64 | ~int | ~int64](values []T) string {
	if len(values) == 0 {
		return "n=0"
	}
	slices.Sort(values)
	at := func(q float64) T { return values[max(0, int(math.Ceil(q*float64(len(values))))-1)] }
	return fmt.Sprintf("n=%d %.3f/%.3f/%.3f", len(values), float64(at(.5)), float64(at(.95)), float64(values[len(values)-1]))
}

func TestWebViewSyncProbe(t *testing.T) {
	requireVisibleGUI(t)
	if os.Getenv("AMBI_WEBVIEW_SYNC_PROBE") != "1" {
		t.Skip("set AMBI_WEBVIEW_SYNC_PROBE=1 for the compositor timing probe")
	}
	var count int
	onMain(t, func() { count = int(send(send(class("NSScreen"), "screens"), "count")) })
	capture := newProbeCapture(t)
	var trace *json.Encoder
	if path := os.Getenv("AMBI_WEBVIEW_PROBE_TRACE"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		trace = json.NewEncoder(f)
	}
	if os.Getenv("AMBI_WEBVIEW_PROBE_ALL_SCREENS") != "1" {
		count = min(count, 1)
	}
	for screen := 0; screen < count; screen++ {
		t.Run(fmt.Sprint(screen), func(t *testing.T) {
			p := openProbeWindow(t, screen, 460, 340)
			var metal *metalProbe
			if os.Getenv("AMBI_WEBVIEW_METAL_PROBE") == "1" {
				metal = installMetalProbe(t, p.w)
			}
			var native nativeProbe
			var scale int
			var drawableCount int
			onMain(t, func() {
				native = makeNativeProbe(send(p.w.webHosts["web"].container, "layer"))
				scale = int(p.scale)
				drawableCount = int(send(p.w.layer, "maximumDrawableCount"))
			})
			t.Cleanup(func() {
				onMain(t, func() {
					hostTransactions = false
					send(p.w.layer, "setMaximumDrawableCount:", uint64(drawableCount))
					native.close()
				})
			})
			runs := []probeRun{
				{name: "warm-up", frames: 40},
				{name: "scroll-b", frames: 120, capture: true},
				{name: "resize-b", frames: 25, capture: true, resize: true},
				{name: "slide-b", frames: 120, capture: true, slide: true},
				{name: "pressure-b", frames: 75, capture: true, pressure: true},
				{name: "pressure-c", frames: 75, capture: true, pressure: true, transaction: true},
				{name: "scroll-b-2", frames: 120, capture: true, drawables: 2},
				{name: "slide-c", frames: 120, capture: true, slide: true, transaction: true},
				{name: "scroll-c", frames: 120, capture: true, transaction: true},
				{name: "pressure-b-2", frames: 75, capture: true, pressure: true, drawables: 2},
			}
			for i := 0; i < 3; i++ {
				runs = append(runs, probeRun{name: fmt.Sprintf("quiet-%d", i), frames: 120},
					probeRun{name: fmt.Sprintf("capture-%d", i), frames: 120, capture: true})
			}
			switch os.Getenv("AMBI_WEBVIEW_PROBE_MATRIX") {
			case "transaction":
				runs = []probeRun{
					{name: "warm-up", frames: 40, transaction: true},
					{name: "scroll-b", frames: 120, capture: true},
					{name: "scroll-c", frames: 120, capture: true, transaction: true},
					{name: "slide-c", frames: 120, capture: true, transaction: true, slide: true},
					{name: "scroll-c-2", frames: 120, capture: true, transaction: true, drawables: 2},
					{name: "scroll-c-flush", frames: 120, capture: true, transaction: true, flush: true},
					{name: "scroll-c-paced", frames: 50, capture: true, transaction: true, paced: true},
					{name: "scroll-b-paced", frames: 50, capture: true, paced: true},
					{name: "scroll-c-paced-flush", frames: 50, capture: true, transaction: true, paced: true, flush: true},
					{name: "scroll-c-manual-flush", frames: 50, capture: true, transaction: true, manual: true, flush: true},
					{name: "scroll-b-manual-flush", frames: 50, capture: true, manual: true, flush: true},
				}
			case "drawables":
				runs = []probeRun{{name: "warm-up", frames: 40}}
				for range 3 {
					for _, wrap := range []bool{false, true} {
						for _, scenario := range []probeRun{
							{name: "scroll", frames: 120},
							{name: "slide", frames: 120, slide: true},
							{name: "resize", frames: 25, resize: true},
							{name: "pressure", frames: 75, pressure: true},
						} {
							for _, d := range []int{drawableCount, 2} {
								r := scenario
								r.name = fmt.Sprintf("%s-%d", r.name, d)
								if wrap {
									r.name += "-wrap"
								}
								r.capture, r.wrap, r.drawables = true, wrap, d
								runs = append(runs, r)
							}
						}
					}
				}
			}
			nextID := 1
			for _, run := range runs {
				base := nextID
				nextID += run.frames
				onMain(t, func() {
					if p.ph != int(340*p.scale) {
						send(p.w.nsWindow, "setContentSize:", nsSize{W: 460, H: 340})
						p.configure()
					}
					d := run.drawables
					if d == 0 {
						d = drawableCount
					}
					if int(send(p.w.layer, "maximumDrawableCount")) != d {
						send(p.w.layer, "setMaximumDrawableCount:", uint64(d))
					}
				})
				time.Sleep(40 * time.Millisecond)
				epoch := time.Now()
				stop := func() []probeSample { return nil }
				if run.capture {
					stop = capture.start(p.id, scale, epoch)
				}
				frames := make([]probeFrame, 0, run.frames)
				done := make(chan error, 1)
				onMain(t, func() {
					hostTransactions = run.transaction
					var sc scene.Scene
					p.rec.onFrame = func() {
						index := len(frames)
						f := probeFrame{ID: base + index, Start: time.Since(epoch), Requested: p.spec}
						s := &f.Requested
						if run.resize {
							send(p.w.nsWindow, "setContentSize:", nsSize{W: 460, H: 340 + float64(index%10)*2})
							p.configure()
							s.Rect.H += float32(index%10) * 2
							s.Clip = s.Rect
						} else if run.wrap {
							s.Rect.Y = 30 + float32(index%15)*5
							if run.slide {
								s.Rect.X += float32(index%10) * 4
							}
							s.Clip = s.Rect
							if !run.slide && !run.pressure {
								s.Clip.Y = max(60, s.Rect.Y)
								s.Clip.H -= s.Clip.Y - s.Rect.Y
							}
						} else if run.slide {
							s.Rect.X += float32(triangle(index, 11)) * 4
							s.Rect.Y += float32(triangle(index, 11)) * 3
							s.Clip = s.Rect
						} else {
							s.Rect.Y -= float32(triangle(index, 12)) * 4
							s.Clip = s.Rect
							s.Clip.Y = max(18, s.Rect.Y)
							s.Clip.H -= s.Clip.Y - s.Rect.Y
						}
						sc.Reset(p.pw, p.ph, scene.Color{R: .2, G: .2, B: .2, A: 1})
						if run.pressure {
							for i := 0; i < 36; i++ {
								sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 40, Y: 20, W: float32(p.pw) - 90, H: float32(p.ph) - 45}, Blur: float32(4 + i%8), Color: scene.Color{A: .035}})
							}
						}
						addGPUProbe(&sc, f.ID, s.Clip.X+probeGPUX, s.Clip.Y+probeY, p.scale)
						specs := []platform.HostSpec{*s}
						if metal != nil {
							metal.frame = &f.Metal
						}
						end := p.w.BeginHostFrame(specs)
						f.Metal.GeometryDepth = f.Metal.Depth
						h := p.w.webHosts["web"]
						f.BeforeRender = msgRect(h.container, sel("frame"))
						previous := native.last
						native.set(f.ID)
						f.Metal.MarkerDepth = f.Metal.Depth
						if run.pressure {
							time.Sleep(time.Duration(10+index%21) * time.Millisecond)
						}
						if metal != nil {
							f.Metal.BeforeRender = sendBool(p.w.layer, "presentsWithTransaction")
						}
						begin := time.Now()
						err := p.surface.Render(&sc, nil)
						f.Render = time.Since(begin)
						f.Skipped = errors.Is(err, gpu.ErrSkipped)
						f.Occluded = errors.Is(err, gpu.ErrOccluded)
						if err != nil && previous != 0 {
							native.set(previous)
						}
						end(err == nil)
						if metal != nil {
							metal.frame = nil
						}
						if run.flush {
							send(p.w.view, "layoutSubtreeIfNeeded")
							send(class("CATransaction"), "flush")
						}
						if err == nil || f.Occluded {
							p.w.SyncHosts(specs)
						}
						f.AfterSync = msgRect(h.container, sel("frame"))
						frames = append(frames, f)
						if len(frames) == run.frames || (err != nil && !f.Skipped && !f.Occluded) {
							p.rec.onFrame = nil
							if f.Skipped || f.Occluded {
								err = nil
							}
							done <- err
						} else if run.manual {
							time.AfterFunc(25*time.Millisecond, func() {
								gui.Post(func() {
									p.w.frameRequested = true
									p.w.runFrame()
								})
							})
						} else if run.paced {
							time.AfterFunc(25*time.Millisecond, func() { gui.Post(p.w.RequestFrame) })
						} else {
							p.w.RequestFrame()
						}
					}
					if run.manual {
						gui.Post(func() {
							p.w.frameRequested = true
							p.w.runFrame()
						})
					} else {
						p.w.RequestFrame()
					}
				})
				select {
				case err := <-done:
					if err != nil {
						stop()
						t.Fatal(err)
					}
				case <-time.After(12 * time.Second):
					stop()
					t.Fatal("timed out waiting for frames")
				}
				time.Sleep(40 * time.Millisecond)
				samples := stop()
				reportProbeRun(t, run, frames, samples, scale)
				if metal != nil {
					reportProbeAlignment(t, run, frames, samples, scale)
					var calls, inTransaction, bad int
					for _, f := range frames {
						m := f.Metal
						if f.Skipped || f.Occluded {
							continue
						}
						calls += m.Acquires
						if m.AtNextDrawable {
							inTransaction++
						}
						if m.BeforeRender != run.transaction || m.AtNextDrawable != run.transaction || m.Acquires != 1 ||
							m.Depth != 0 || m.Flushes != 0 ||
							(run.transaction && (m.GeometryDepth != 1 || m.MarkerDepth != 1 || m.PresentDepth != 1 || m.DrawablePresents != 1 || m.BufferPresents != 0)) ||
							(!run.transaction && (m.GeometryDepth != 0 || m.MarkerDepth != 0 || m.DrawablePresents != 0 || m.BufferPresents != 1)) {
							bad++
							if bad == 1 {
								t.Logf("%s first unexpected frame: %+v", run.name, m)
							}
						}
					}
					t.Logf("%s Metal: nextDrawable=%d withTransaction=%d unexpected=%d", run.name, calls, inTransaction, bad)
					if bad != 0 {
						t.Errorf("%s: unexpected Metal present path or transaction scope", run.name)
					}
				}
				if trace != nil {
					if err := trace.Encode(struct {
						Screen  int
						Run     string
						Frames  []probeFrame
						Samples []probeSample
					}{screen, run.name, frames, samples}); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

func triangle(index, span int) int {
	i := index % (2 * span)
	return min(i, 2*span-i)
}

func reportProbeRun(t *testing.T, run probeRun, frames []probeFrame, samples []probeSample, scale int) {
	t.Helper()
	var interval, render, cost []float64
	var lag, pixels []int
	invalid, skipped, occluded, changed, leading, trailing := 0, 0, 0, 0, 0, 0
	lastPair := [2]int{}
	seen := map[int]bool{}
	for i, f := range frames {
		if i > 0 {
			interval = append(interval, float64(f.Start-frames[i-1].Start)/float64(time.Millisecond))
		}
		render = append(render, float64(f.Render)/float64(time.Millisecond))
		if f.Skipped {
			skipped++
		}
		if f.Occluded {
			occluded++
		}
		if !f.Skipped && !f.Occluded && f.BeforeRender != f.AfterSync {
			changed++
		}
	}
	for _, s := range samples {
		cost = append(cost, float64(s.End-s.Start)/float64(time.Millisecond))
		if s.GPU.ID == 0 || s.Native.ID == 0 {
			invalid++
			continue
		}
		a, b := s.GPU.ID, s.Native.ID
		if a < frames[0].ID || b < frames[0].ID || a > frames[len(frames)-1].ID || b > frames[len(frames)-1].ID {
			continue
		}
		pair := [2]int{a, b}
		if pair == lastPair {
			continue
		}
		lastPair = pair
		seen[a] = true
		if b > a {
			leading++
		} else if b < a {
			trailing++
		}
		lag = append(lag, absProbe(b-a))
		dx := s.Native.X - s.GPU.X - (probeNativeX-probeGPUX)*scale
		pixels = append(pixels, max(absProbe(dx), absProbe(s.Native.Y-s.GPU.Y)))
	}
	hz := float64(len(frames)-1) / (frames[len(frames)-1].Start - frames[0].Start).Seconds()
	t.Logf("%s callback_hz=%.2f interval_ms=%s render_ms=%s capture_ms=%s raw=%d invalid=%d distinct_gpu=%d lag_frames=%s native_leads=%d native_trails=%d px=%s skipped=%d occluded=%d geometry_changed=%d",
		run.name, hz, probeDistribution(interval), probeDistribution(render), probeDistribution(cost), len(samples), invalid, len(seen),
		probeDistribution(lag), leading, trailing, probeDistribution(pixels), skipped, occluded, changed)
	if run.capture && (len(seen) < len(frames)/2) {
		t.Errorf("%s: decoded only %d/%d presented frame IDs", run.name, len(seen), len(frames))
	}
}

func absProbe(n int) int {
	return max(n, -n)
}

// Compare each marker to the geometry of its own frame. Window grabs can
// include a fixed titlebar offset; it must be the same for both markers.
func reportProbeAlignment(t *testing.T, run probeRun, frames []probeFrame, samples []probeSample, scale int) {
	if len(samples) == 0 {
		return
	}
	var checked, wrong, settled, settledSkew, originY int
	for _, sample := range samples {
		i, j := sample.GPU.ID-frames[0].ID, sample.Native.ID-frames[0].ID
		if i < 0 || i >= len(frames) || j < 0 || j >= len(frames) {
			continue
		}
		g, n := frames[i].Requested.Clip, frames[j].Requested.Clip
		gx := sample.GPU.X - int((g.X+probeGPUX)*float32(scale))
		nx := sample.Native.X - int((n.X+probeNativeX)*float32(scale))
		gy := sample.GPU.Y - int((g.Y+probeY)*float32(scale))
		ny := sample.Native.Y - int((n.Y+probeY)*float32(scale))
		if checked == 0 {
			originY = gy
		}
		checked++
		if gx != 0 || nx != 0 || gy != originY || ny != originY {
			wrong++
		}
		// Also report settled observations like the earlier prototype.
		// Do not filter them out of the full frame-ID distribution.
		if sample.Start-frames[j].Start >= 16*time.Millisecond {
			settled++
			if i != j {
				settledSkew++
			}
		}
	}
	t.Logf("%s marker pairs=%d geometry mismatches=%d settled >=16ms=%d settled skew=%d", run.name, checked, wrong, settled, settledSkew)
	if wrong != 0 {
		t.Errorf("%s: frame marker does not follow its geometry", run.name)
	}
}
