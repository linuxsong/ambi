//go:build ambi_metrics

package gpu

import (
	"errors"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
)

type delayedSurfaceDevice struct {
	*webgputest.Device
	lastPresent time.Time
}

const acquireDelay = 10 * time.Millisecond

func (d *delayedSurfaceDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	time.Sleep(acquireDelay)
	return d.Device.CurrentTexture(s)
}

func (d *delayedSurfaceDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	status := d.Device.Present(s)
	d.lastPresent = time.Now()
	return status
}

func TestSurfaceRenderTiming(t *testing.T) {
	for _, status := range []webgpu.SurfaceStatus{webgpu.SurfaceStatusOutdated, webgpu.SurfaceStatusLost} {
		d := &delayedSurfaceDevice{Device: webgputest.New()}
		c, err := NewContext(d)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		s := recordingSurface(t, c, 32, 32)
		d.Acquisitions = []webgputest.Acquisition{{Status: status}}
		var timing RenderTiming
		if err := s.RenderMeasured(surfaceFrame(), nil, &timing); err != nil {
			t.Fatal(err)
		}
		if timing.Acquire < 2*acquireDelay {
			t.Fatalf("status %d: acquire %s did not include both calls", status, timing.Acquire)
		}
		if d.lastPresent.IsZero() || timing.PresentReturned.Before(d.lastPresent) || timing.PresentReturned.After(time.Now()) {
			t.Fatalf("Present returned at %s, recorded %s", d.lastPresent, timing.PresentReturned)
		}

		d.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusTimeout}}
		if err := s.RenderMeasured(surfaceFrame(), nil, &timing); !errors.Is(err, ErrSkipped) {
			t.Fatalf("timed-out acquire returned %v", err)
		}
		if timing.Acquire < acquireDelay || !timing.PresentReturned.IsZero() {
			t.Fatalf("timed-out acquire recorded %+v", timing)
		}
	}
}
