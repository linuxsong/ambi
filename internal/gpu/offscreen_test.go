package gpu

import (
	"errors"
	"image"
	"reflect"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type readbackErrorDevice struct {
	webgpu.Device
	err error
}

func (d readbackErrorDevice) MapRead(_ webgpu.Buffer, _, _ uint64, done func([]byte, error)) {
	done(nil, d.err)
}

func TestOffscreenReadbackErrorStage(t *testing.T) {
	c, device := recordingContext(t)
	cause := errors.New("map failed")
	for _, tc := range []struct {
		err  error
		want webgpu.Stage
	}{
		{cause, webgpu.StageDevice},
		{webgpu.WrapStage(webgpu.StageDeviceLost, cause), webgpu.StageDeviceLost},
	} {
		c.setDeviceForTest(readbackErrorDevice{device, tc.err})
		_, err := c.RenderImage(surfaceFrame(), nil)
		if stage, ok := webgpu.StageOf(err); !ok || stage != tc.want || !errors.Is(err, cause) || device.Fault() != nil {
			t.Fatalf("RenderImage = %v, stage %v, fault %v, want %v preserving cause without fault", err, stage, device.Fault(), tc.want)
		}
	}
	for _, sc := range []*scene.Scene{nil, {Width: 0, Height: 1}} {
		_, err := c.RenderImage(sc, nil)
		if _, ok := webgpu.StageOf(err); err == nil || ok {
			t.Fatalf("RenderImage(%v) = %v, want non-GPU argument error", sc, err)
		}
	}
}

type submitWatchDevice struct {
	webgpu.Device
	t         *testing.T
	watch     RenderWatch
	sequences []uint64
}

func (d *submitWatchDevice) Submit(cmd webgpu.CommandBuffer) {
	stage, _, seq := d.watch.Snapshot()
	if stage != CallSubmit {
		d.t.Errorf("stage inside Submit(%v) = %v", cmd, stage)
	}
	d.sequences = append(d.sequences, seq)
	d.Device.Submit(cmd)
}

func TestWatchdogQueueSubmissions(t *testing.T) {
	c, recorder := recordingContext(t)
	d := &submitWatchDevice{Device: recorder, t: t}
	c.setDeviceForTest(d)
	c.SetRenderWatch(&d.watch)
	checkIdle := func(want uint64) {
		t.Helper()
		if stage, _, seq := d.watch.Snapshot(); stage != CallIdle || seq != want {
			t.Fatalf("after submission: stage %v, sequence %d, want idle at %d", stage, seq, want)
		}
	}

	c.atlas.initial, c.atlas.max = 16, 32
	f := newFakeRaster()
	prepareFrame(t, c, gridScene(f, 0, 9), f)
	checkIdle(1) // growth
	prepareFrame(t, c, listScene(f, 20, 6, 7, 8), f)
	checkIdle(2) // repack
	c.flushWrites()
	checkIdle(3)
	if _, err := c.RenderImage(surfaceFrame(), nil); err != nil {
		t.Fatal(err)
	}
	checkIdle(4)
	s := recordingSurface(t, c, 32, 32)
	if err := s.Render(surfaceFrame(), nil); err != nil {
		t.Fatal(err)
	}
	checkIdle(7) // acquire, submit, present
	if !slices.Equal(d.sequences, []uint64{1, 2, 3, 4, 6}) {
		t.Fatalf("submit sequences = %v", d.sequences)
	}
}

type renderOnlyDevice struct {
	webgpu.RenderDevice
}

func TestDeviceInterfaceSplitCounts(t *testing.T) {
	renderType := reflect.TypeOf((*webgpu.RenderDevice)(nil)).Elem()
	surfaceType := reflect.TypeOf((*webgpu.SurfaceDevice)(nil)).Elem()
	deviceType := reflect.TypeOf((*webgpu.Device)(nil)).Elem()

	if got := renderType.NumMethod(); got != 40 {
		t.Fatalf("RenderDevice methods = %d, want 40", got)
	}
	if got := surfaceType.NumMethod(); got != 7 {
		t.Fatalf("SurfaceDevice methods = %d, want 7", got)
	}
	if got := deviceType.NumMethod(); got != 47 {
		t.Fatalf("Device methods = %d, want 47", got)
	}
	if _, ok := deviceType.MethodByName("BindGroupLayout"); ok {
		t.Fatal("Device must not expose implicit BindGroupLayout")
	}
	if _, ok := renderType.MethodByName("BindGroupLayout"); ok {
		t.Fatal("RenderDevice must not expose implicit BindGroupLayout")
	}
	for i := range surfaceType.NumMethod() {
		name := surfaceType.Method(i).Name
		if _, ok := renderType.MethodByName(name); ok {
			t.Fatalf("RenderDevice must not include surface method %s", name)
		}
	}
}

func TestRenderDeviceOnlyRenderImageAndRejectsNewSurface(t *testing.T) {
	d := webgputest.New()
	d.Strict = true
	var rd webgpu.RenderDevice = renderOnlyDevice{RenderDevice: d}
	if _, ok := any(rd).(webgpu.SurfaceDevice); ok {
		t.Fatal("renderOnlyDevice unexpectedly implements webgpu.SurfaceDevice")
	}
	if _, ok := any(rd).(webgpu.Device); ok {
		t.Fatal("renderOnlyDevice unexpectedly implements webgpu.Device")
	}

	c, err := newContext(rd, nil, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	c.atlas.initial, c.atlas.max = 32, 32

	f := newFakeRaster()
	var sc scene.Scene
	sc.Reset(64, 64, black)
	sc.PushClip(scene.Rect{X: 0, Y: 0, W: 64, H: 64})
	sc.PushRoundedClip(scene.Rect{X: 2, Y: 2, W: 60, H: 60}, scene.UniformRadii(6))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 2, Y: 2, W: 20, H: 20}, Fill: red})
	sc.AddShadow(scene.Shadow{Bounds: scene.Rect{X: 8, Y: 8, W: 16, H: 16}, Blur: 4, Color: black})
	sc.AddImage(scene.Image{Bounds: scene.Rect{X: 24, Y: 2, W: 8, H: 8}, Src: solidImage(8, 8, rgba(green)), Key: 1, Opacity: 1})
	dot := image.NewAlpha(image.Rect(0, 0, 2, 2))
	for i := range dot.Pix {
		dot.Pix[i] = 255
	}
	sc.AddMask(scene.Mask{X: 40, Y: 4, Src: dot, Key: 1, Color: white})
	sc.PushLayer(plainLayer(scene.Rect{X: 4, Y: 24, W: 24, H: 24}, 0.75))
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 4, Y: 24, W: 24, H: 24}, Fill: blue})
	sc.AddQuad(scene.Quad{Bounds: scene.Rect{X: 8, Y: 28, W: 8, H: 8}, Fill: white})
	sc.PopLayer()
	for i, id := range ids(0, 9) {
		f.solid(id, 8, 8, 255)
		sc.AddGlyph(scene.Glyph{Key: key(id), X: float32(i * 4), Y: 56, Color: white})
	}
	sc.PopClip()
	sc.PopClip()

	img, err := c.RenderImage(&sc, f)
	if err != nil {
		t.Fatalf("RenderImage with RenderDevice-only context failed: %v", err)
	}
	if img == nil || img.Rect.Dx() != 64 || img.Rect.Dy() != 64 {
		t.Fatalf("RenderImage returned %v, want 64x64 image", img)
	}

	// Second frame triggers glyph eviction through atlasCopy on RenderDevice-only context.
	img2, err := c.RenderImage(listScene(f, 20, 6, 7, 8), f)
	if err != nil {
		t.Fatalf("second RenderImage with eviction failed: %v", err)
	}
	if img2 == nil || c.Stats().AtlasEvictions != 1 {
		t.Fatalf("AtlasEvictions = %d, want 1", c.Stats().AtlasEvictions)
	}

	target := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 0xdeadbeef}
	if _, err := c.NewSurface(target); err == nil {
		t.Fatal("NewSurface succeeded without SurfaceDevice")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
		t.Fatalf("NewSurface without SurfaceDevice = %v (stage %v, ok=%v), want StageSurface", err, st, ok)
	}
	d.InjectFault(errors.New("ordinary device fault"))
	if _, err := c.NewSurface(target); err == nil {
		t.Fatal("NewSurface succeeded without SurfaceDevice after fault")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageSurface {
		t.Fatalf("NewSurface without SurfaceDevice after fault = %v (stage %v, ok=%v), want StageSurface", err, st, ok)
	}

	for _, call := range d.Calls {
		if call.Method == "CreateSurface" || call.Method == "BindGroupLayout" {
			t.Fatalf("unexpected %s call on RenderDevice-only context: %+v", call.Method, call)
		}
	}

	c.Close()
	if len(d.Violations) > 0 {
		t.Fatalf("RenderDevice-only violations: %v", d.Violations)
	}

	if _, err := newContext(nil, nil, NewAbandonedQuota()); err == nil {
		t.Fatal("newContext(nil, nil, ...) succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("newContext(nil) stage = (%v, %v), want StageDevice", st, ok)
	}

	exhausted := NewAbandonedQuota()
	exhausted.Add(MaxProcessAbandonedSurfaces + 1)
	d2 := webgputest.New()
	d2.Strict = true
	if _, err := newContext(renderOnlyDevice{RenderDevice: d2}, nil, exhausted); err == nil {
		t.Fatal("newContext with exhausted quota succeeded")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("newContext(exhausted) stage = (%v, %v), want StageDeviceLost", st, ok)
	}
	var closed bool
	for _, call := range d2.Calls {
		if call.Method == "Close" {
			closed = true
		}
	}
	if !closed || len(d2.Violations) > 0 {
		t.Fatalf("exhausted newContext closed=%v violations=%v", closed, d2.Violations)
	}
}
