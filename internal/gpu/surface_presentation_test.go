package gpu

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/platform"
	"github.com/linuxsong/ambi/internal/scene"
)

type recordingPresentationBinder struct {
	pending uint64
	events  []string
}

func (b *recordingPresentationBinder) PrepareAcquire(frameID uint64) {
	b.pending = frameID
	b.events = append(b.events, fmt.Sprintf("prepare:%d", frameID))
}

func (b *recordingPresentationBinder) CancelAcquire(submitID uint64) {
	if submitID != 0 && b.pending == submitID {
		b.pending = 0
	}
	b.events = append(b.events, fmt.Sprintf("cancel:%d", submitID))
}

type presentationOrderDevice struct {
	*webgputest.Device
	binder        *recordingPresentationBinder
	presentStatus webgpu.SurfaceStatus
}

func (d *presentationOrderDevice) CurrentTexture(s webgpu.Surface) (webgpu.Texture, webgpu.SurfaceStatus) {
	d.binder.events = append(d.binder.events, fmt.Sprintf("acquire:%d", d.binder.pending))
	d.binder.pending = 0
	return d.Device.CurrentTexture(s)
}

func (d *presentationOrderDevice) Present(s webgpu.Surface) webgpu.SurfaceStatus {
	d.binder.events = append(d.binder.events, fmt.Sprintf("present:%d", d.binder.pending))
	if d.presentStatus != 0 {
		st := d.presentStatus
		d.presentStatus = 0
		return st
	}
	return d.Device.Present(s)
}

func TestSurfacePrepareAcquireLifecycle(t *testing.T) {
	t.Run("normal frame binds before acquire and clears on exit", func(t *testing.T) {
		binder := &recordingPresentationBinder{}
		dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
		ctx, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		defer ctx.Close()

		surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(64, 64); err != nil {
			t.Fatal(err)
		}

		surf.SetNextFrame(42)
		if err := surf.Render(&scene.Scene{}, nil); err != nil {
			t.Fatalf("Render error: %v", err)
		}
		want := []string{"prepare:42", "acquire:42", "present:0"}
		if !slices.Equal(binder.events, want) {
			t.Fatalf("events = %v, want %v", binder.events, want)
		}
		if binder.pending != 0 {
			t.Fatalf("pending = %d, want 0", binder.pending)
		}
	})

	t.Run("occluded and timeout clear unconsumed binding", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status webgpu.SurfaceStatus
			want   error
		}{
			{name: "occluded", status: webgpu.SurfaceStatusOccluded, want: ErrOccluded},
			{name: "timeout", status: webgpu.SurfaceStatusTimeout, want: ErrSkipped},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binder := &recordingPresentationBinder{}
				dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
				dev.Acquisitions = []webgputest.Acquisition{{Status: tc.status}}
				ctx, err := NewContext(dev)
				if err != nil {
					t.Fatal(err)
				}
				defer ctx.Close()

				surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
				if err != nil {
					t.Fatal(err)
				}
				if err := surf.Configure(64, 64); err != nil {
					t.Fatal(err)
				}

				surf.SetNextFrame(11)
				if err := surf.Render(&scene.Scene{}, nil); !errors.Is(err, tc.want) {
					t.Fatalf("Render err = %v, want %v", err, tc.want)
				}
				if binder.pending != 0 {
					t.Fatalf("pending = %d after skipped frame, want 0", binder.pending)
				}
				// Next render without SetNextFrame must not reuse frame 11.
				binder.events = nil
				if err := surf.Render(&scene.Scene{}, nil); err != nil {
					t.Fatalf("second Render error: %v", err)
				}
				want := []string{"acquire:0", "present:0"}
				if !slices.Equal(binder.events, want) {
					t.Fatalf("second render events = %v, want %v", binder.events, want)
				}
			})
		}
	})

	t.Run("outdated retry rebinds before second acquire", func(t *testing.T) {
		binder := &recordingPresentationBinder{}
		dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
		dev.Acquisitions = []webgputest.Acquisition{{Status: webgpu.SurfaceStatusOutdated}}
		ctx, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		defer ctx.Close()

		surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(64, 64); err != nil {
			t.Fatal(err)
		}

		surf.SetNextFrame(77)
		if err := surf.Render(&scene.Scene{}, nil); err != nil {
			t.Fatalf("Render error: %v", err)
		}
		want := []string{"prepare:77", "acquire:77", "cancel:77", "prepare:77", "acquire:77", "present:0"}
		if !slices.Equal(binder.events, want) {
			t.Fatalf("events = %v, want %v", binder.events, want)
		}
	})

	t.Run("validator revocation skips prepare and clears safely", func(t *testing.T) {
		binder := &recordingPresentationBinder{}
		dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
		ctx, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		defer ctx.Close()

		surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(64, 64); err != nil {
			t.Fatal(err)
		}

		surf.SetNextFrame(99)
		surf.SetNextValidator(func() bool { return false })
		if err := surf.Render(&scene.Scene{}, nil); !errors.Is(err, ErrRevoked) {
			t.Fatalf("Render err = %v, want ErrRevoked", err)
		}
		if len(binder.events) != 0 {
			t.Fatalf("events = %v, want empty (must not bind or cancel 99 before revoked check)", binder.events)
		}
	})

	t.Run("present fault cancels acquired unpresented binding", func(t *testing.T) {
		binder := &recordingPresentationBinder{}
		dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
		ctx, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		defer ctx.Close()

		surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(64, 64); err != nil {
			t.Fatal(err)
		}

		surf.SetNextFrame(55)
		dev.presentStatus = webgpu.SurfaceStatusLost
		if err := surf.Render(&scene.Scene{}, nil); err == nil {
			t.Fatal("expected present failure")
		}
		want := []string{"prepare:55", "acquire:55", "present:0", "cancel:55"}
		if !slices.Equal(binder.events, want) {
			t.Fatalf("events = %v, want %v", binder.events, want)
		}
	})

	t.Run("present non-fatal statuses cancel acquired unpresented binding", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status webgpu.SurfaceStatus
			want   error
		}{
			{name: "occluded", status: webgpu.SurfaceStatusOccluded, want: ErrOccluded},
			{name: "timeout", status: webgpu.SurfaceStatusTimeout, want: ErrSkipped},
			{name: "outdated", status: webgpu.SurfaceStatusOutdated, want: ErrSkipped},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binder := &recordingPresentationBinder{}
				dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
				dev.PresentStatus = tc.status
				ctx, err := NewContext(dev)
				if err != nil {
					t.Fatal(err)
				}
				defer ctx.Close()

				surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
				if err != nil {
					t.Fatal(err)
				}
				if err := surf.Configure(64, 64); err != nil {
					t.Fatal(err)
				}

				surf.SetNextFrame(66)
				if err := surf.Render(&scene.Scene{}, nil); !errors.Is(err, tc.want) {
					t.Fatalf("Render err = %v, want %v", err, tc.want)
				}
				want := []string{"prepare:66", "acquire:66", "present:0", "cancel:66"}
				if !slices.Equal(binder.events, want) {
					t.Fatalf("events = %v, want %v", binder.events, want)
				}
				if surf.Abandoned() {
					t.Fatal("non-fatal Present status must not abandon surface")
				}
			})
		}
	})

	t.Run("present suboptimal marks presented and defers reconfigure before next prepare", func(t *testing.T) {
		binder := &recordingPresentationBinder{}
		dev := &presentationOrderDevice{Device: webgputest.New(), binder: binder}
		dev.PresentStatus = webgpu.SurfaceStatusSuboptimal
		ctx, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		defer ctx.Close()

		surf, err := ctx.NewSurface(platform.SurfaceTarget{Binder: binder})
		if err != nil {
			t.Fatal(err)
		}
		if err := surf.Configure(64, 64); err != nil {
			t.Fatal(err)
		}

		surf.SetNextFrame(88)
		if err := surf.Render(&scene.Scene{}, nil); err != nil {
			t.Fatalf("Render err = %v, want nil", err)
		}
		want1 := []string{"prepare:88", "acquire:88", "present:0"}
		if !slices.Equal(binder.events, want1) {
			t.Fatalf("frame 1 events = %v, want %v", binder.events, want1)
		}
		dev.Calls = nil
		binder.events = nil
		dev.PresentStatus = webgpu.SurfaceStatusOptimal
		surf.SetNextFrame(89)
		if err := surf.Render(&scene.Scene{}, nil); err != nil {
			t.Fatalf("frame 2 Render err = %v, want nil", err)
		}
		want2 := []string{"prepare:89", "acquire:89", "present:0"}
		if !slices.Equal(binder.events, want2) {
			t.Fatalf("frame 2 events = %v, want %v", binder.events, want2)
		}
		if got := lifecycle(dev.Calls); len(got) == 0 || got[0] != "ConfigureSurface" {
			t.Fatalf("frame 2 lifecycle = %v, want leading ConfigureSurface", got)
		}
	})

	t.Run("SurfaceTarget with pointer Binder remains comparable", func(t *testing.T) {
		b1 := &recordingPresentationBinder{}
		b2 := &recordingPresentationBinder{}
		t1 := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1, Binder: b1}
		t2 := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1, Binder: b1}
		t3 := platform.SurfaceTarget{Kind: platform.SurfaceMetalLayer, MetalLayer: 1, Binder: b2}
		if t1 != t2 {
			t.Fatal("identical SurfaceTarget with same pointer Binder should compare equal")
		}
		if t1 == t3 {
			t.Fatal("SurfaceTarget with distinct pointer Binders should not compare equal")
		}
	})
}

func TestSurfaceAcquireStallThreshold(t *testing.T) {
	dev := webgputest.New()
	ctx, err := NewContext(dev)
	if err != nil {
		t.Fatal(err)
	}
	defer ctx.Close()

	surf, err := ctx.NewSurface(platform.SurfaceTarget{})
	if err != nil {
		t.Fatal(err)
	}
	defer surf.Close()
	if err := surf.Configure(64, 64); err != nil {
		t.Fatal(err)
	}

	surf.SetAcquireStallThreshold(time.Nanosecond)
	surf.recordAcquireDuration(time.Nanosecond)
	if surf.AcquireStalled() {
		t.Fatal("acquire duration equal to threshold must not be flagged stalled")
	}
	surf.recordAcquireDuration(time.Nanosecond)
	if !surf.AcquireStalled() {
		t.Fatal("cumulative acquire duration above threshold must be flagged stalled")
	}

	// Render clears prior stalled flag and consumes the one-shot threshold.
	surf.SetAcquireStallThreshold(time.Second)
	if err := surf.Render(&scene.Scene{}, nil); err != nil {
		t.Fatal(err)
	}
	if surf.AcquireStalled() {
		t.Fatal("fast Render below threshold must not report stalled")
	}
	if surf.acquireStallThreshold != 0 {
		t.Fatalf("acquireStallThreshold leaked after Render: %v", surf.acquireStallThreshold)
	}

	// Negative threshold clamps to zero (disabled).
	surf.SetAcquireStallThreshold(-time.Millisecond)
	surf.recordAcquireDuration(time.Second)
	if surf.AcquireStalled() {
		t.Fatal("disabled threshold must never report stalled")
	}
}
