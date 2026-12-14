package gpu

import (
	"errors"
	"slices"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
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
		c.device = readbackErrorDevice{device, tc.err}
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
	c.device = d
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
