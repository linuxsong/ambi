//go:build windows

package win32

import (
	"errors"
	"image"
	"image/color"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

// TestGUIWebViewFrameObservation measures visible composition while the
// GPU and a child HWND follow the same scroll or zoom geometry. Matching
// edges at rest are required to validate the probe. Dynamic mismatches
// are recorded as observations, with no runtime acceptance threshold.
func TestGUIWebViewFrameObservation(t *testing.T) {
	requireWebView2(t)
	server := webPage("<title>Frame probe</title><body style='background:#ff0000'></body>")
	defer server.Close()
	runHarness(t, func(h *harness) {
		rec := &webViewRecorder{}
		w := webViewTestWindow(h, rec)
		h.place(w, 60, 60)
		h.activate(w)
		surface := openWebGPUSurface(h, w, rec)

		const frames = 96
		viewport := platform.Rect{X: 12, Y: 48, W: 172, H: 190}
		wave := func(frame int) float32 {
			return float32(24 - absInt(frame%48-24))
		}
		scroll := func(frame int) platform.Rect {
			return platform.Rect{X: 24, Y: 125 - 5*wave(frame), W: 132, H: 100}
		}
		zoom := func(frame int) platform.Rect {
			factor := 0.72 + 0.036*wave(frame)
			width, height := 134*factor, 115*factor
			return platform.Rect{X: 100 - width/2, Y: 148 - height/2, W: width, H: height}
		}
		makeSpec := func(area platform.Rect) platform.HostSpec {
			return platform.HostSpec{ID: "frame-probe", Kind: platform.HostWebView, Mode: platform.HostLive,
				Rect: area, Clip: intersectWebRects(area, viewport)}
		}

		var origin point
		var width, height int32
		var scale float32
		h.do(func() {
			call(procClientToScreen, w.hwnd, uintptr(unsafe.Pointer(&origin)))
			width, height, scale = w.width, w.height, w.scale()
			w.SyncHosts([]platform.HostSpec{makeSpec(scroll(0))})
		})
		webLoad(h, w, rec, "frame-probe", server.URL+"/")

		// A single BitBlt samples both lanes, so their edges come from the
		// same screen read. Keep the crop narrow enough to sample often.
		redX, greenX := physical(80, scale), physical(280, scale)
		crop := rect{left: origin.x + redX, top: origin.y, right: origin.x + greenX + 1, bottom: origin.y + height}
		render := func(spec platform.HostSpec) error {
			clip := webViewBounds(spec.Clip, scale)
			var frame scene.Scene
			frame.Reset(int(width), int(height), scene.Color{B: 1, A: 1})
			frame.AddQuad(scene.Quad{Bounds: scene.Rect{
				X: float32(greenX - 8), Y: float32(clip.top), W: 16, H: float32(clip.height()),
			}, Fill: scene.Color{G: 1, A: 1}})
			specs := []platform.HostSpec{spec}
			end := w.BeginHostFrame(specs)
			err := surface.Render(&frame, nil)
			end(err == nil)
			if err == nil {
				w.SyncHosts(specs) // same order as ui's frame and commit
			}
			return err
		}
		present := func(spec platform.HostSpec) {
			var err error
			h.do(func() { err = render(spec) })
			if errors.Is(err, gpu.ErrSkipped) {
				h.do(func() { err = render(spec) })
			}
			if err != nil {
				h.fatalf("present composition probe: %v", err)
			}
		}
		waitAligned := func(spec platform.HostSpec) {
			want := webViewBounds(spec.Clip, scale)
			h.waitFor("both probe lanes at the settled geometry", func() bool {
				pair := webFramePairAt(webScreenImage(crop), int(greenX-redX))
				return pair.readable() && pair.native == pair.gpu &&
					pair.native.top == int(want.top) && pair.native.bottom == int(want.bottom)
			})
		}

		for _, motion := range []struct {
			name string
			area func(int) platform.Rect
		}{{"scroll", scroll}, {"zoom", zoom}} {
			initial := makeSpec(motion.area(0))
			present(initial)
			waitAligned(initial)

			var samples webFrameSamples
			func() {
				stop := make(chan struct{})
				done := make(chan webFrameSamples, 1)
				go observeWebFrames(t, crop, int(greenX-redX), motion.name, stop, done)
				defer func() {
					close(stop)
					samples = <-done
				}()
				pace := time.NewTicker(16 * time.Millisecond)
				defer pace.Stop()
				for i := 1; i <= frames; i++ {
					<-pace.C
					present(makeSpec(motion.area(i)))
				}
			}()
			waitAligned(makeSpec(motion.area(frames)))
			if samples.readable < 10 || samples.positions < 4 {
				t.Errorf("%s probe had too little readable motion", motion.name)
			}
			t.Logf("%s: %d presents, %d/%d readable samples, %d native positions, %d mismatches (>1 px), max edge delta %d px",
				motion.name, frames, samples.readable, samples.total, samples.positions, samples.mismatch, samples.maxDelta)
		}
	})
}

type webFrameSpan struct{ top, bottom int }

type webFramePair struct{ native, gpu webFrameSpan }

func (p webFramePair) readable() bool {
	return p.native.top < p.native.bottom && p.gpu.top < p.gpu.bottom
}

func webFramePairAt(img image.Image, gpuX int) webFramePair {
	if img == nil {
		return webFramePair{}
	}
	column := func(x int, want color.RGBA) webFrameSpan {
		var span webFrameSpan
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			if img.At(x, y) == want {
				if span.top == span.bottom {
					span.top = y
				}
				span.bottom = y + 1
			}
		}
		return span
	}
	return webFramePair{
		native: column(0, color.RGBA{R: 255, A: 255}),
		gpu:    column(gpuX, color.RGBA{G: 255, A: 255}),
	}
}

type webFrameSamples struct {
	total, readable, positions, mismatch, maxDelta int
}

func observeWebFrames(t *testing.T, crop rect, gpuX int, phase string, stop <-chan struct{}, done chan<- webFrameSamples) {
	runtime.LockOSThread() // GetDC and ReleaseDC stay on the same thread.
	defer runtime.UnlockOSThread()
	tick := time.NewTicker(6 * time.Millisecond)
	defer tick.Stop()
	var samples webFrameSamples
	positions := map[webFrameSpan]bool{}
	var mismatch image.Image
	for {
		select {
		case <-stop:
			samples.positions = len(positions)
			saveWebTestImage(t, "webview-"+phase+"-mismatch.png", mismatch)
			done <- samples
			return
		case <-tick.C:
			samples.total++
			img := webScreenImage(crop)
			pair := webFramePairAt(img, gpuX)
			if !pair.readable() {
				continue
			}
			samples.readable++
			positions[pair.native] = true
			delta := max(absInt(pair.native.top-pair.gpu.top), absInt(pair.native.bottom-pair.gpu.bottom))
			if delta > 1 {
				samples.mismatch++
			}
			if delta > samples.maxDelta {
				samples.maxDelta = delta
				if delta > 1 {
					mismatch = img
				}
			}
		}
	}
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}
