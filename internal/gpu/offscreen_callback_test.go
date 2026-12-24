package gpu

import (
	"errors"
	"strings"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

type syncReadbackSupportDevice struct {
	*asyncRecordDevice
	supportsSync bool
	pumps        int
	onPump       func() int
	pendingMaps  []func()
	creates      int
	maps         int
}

func (d *syncReadbackSupportDevice) SupportsSyncMapRead() bool {
	return d.supportsSync
}

func (d *syncReadbackSupportDevice) PollCallbacks() int {
	d.pumps++
	if d.onPump != nil {
		return d.onPump()
	}
	pending := d.pendingMaps
	d.pendingMaps = nil
	for _, fn := range pending {
		fn()
	}
	return len(pending)
}

func (d *syncReadbackSupportDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	d.creates++
	return d.asyncRecordDevice.CreateTexture(desc)
}

func (d *syncReadbackSupportDevice) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	d.creates++
	return d.asyncRecordDevice.CreateBuffer(desc)
}

func (d *syncReadbackSupportDevice) MapRead(buf webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	d.maps++
	d.pendingMaps = append(d.pendingMaps, func() {
		d.asyncRecordDevice.MapRead(buf, offset, size, done)
	})
}

func TestRenderImageSyncMapReadSupportAndPriority(t *testing.T) {
	dev := &syncReadbackSupportDevice{
		asyncRecordDevice: newAsyncRecordDevice(2),
		supportsSync:      false,
	}
	c, err := newContext(dev, nil, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Invalid scene still reports ErrSceneContent before SyncMapReadSupport check.
	if _, err := c.RenderImage(nil, nil); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("RenderImage(nil) = %v, want ErrSceneContent", err)
	}
	if _, err := c.RenderImage(&scene.Scene{Width: 0, Height: 4}, nil); !errors.Is(err, ErrSceneContent) {
		t.Fatalf("RenderImage(0x4) = %v, want ErrSceneContent", err)
	}

	createsBefore := dev.creates
	mapsBefore := dev.maps
	_, err = c.RenderImage(surfaceFrame(), nil)
	if err == nil || !strings.Contains(err.Error(), "synchronous readback unavailable") {
		t.Fatalf("RenderImage with SupportsSyncMapRead=false = %v, want synchronous readback unavailable", err)
	}
	if dev.creates != createsBefore || dev.maps != mapsBefore {
		t.Fatalf("RenderImage touched device despite !SupportsSyncMapRead: creates %d->%d maps %d->%d",
			createsBefore, dev.creates, mapsBefore, dev.maps)
	}

	// Fault and DeviceLost still take priority over SyncMapReadSupport.
	dev.InjectFault(errors.New("device fault"))
	if _, err := c.RenderImage(surfaceFrame(), nil); err == nil {
		t.Fatal("expected fault error")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("RenderImage after fault stage = (%v, %v), want StageDevice", st, ok)
	}

	dev.LoseDevice()
	if _, err := c.RenderImage(surfaceFrame(), nil); err == nil {
		t.Fatal("expected lost error")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("RenderImage after loss stage = (%v, %v), want StageDeviceLost", st, ok)
	}

	c.Close()
	if _, err := c.RenderImage(surfaceFrame(), nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("RenderImage after Close = %v, want ErrClosed", err)
	}
}

func TestCallbackPumperContextAndReadbackQueue(t *testing.T) {
	t.Run("context_polls_with_zero_queues_and_rechecks_close", func(t *testing.T) {
		dev := &syncReadbackSupportDevice{
			asyncRecordDevice: newAsyncRecordDevice(2),
			supportsSync:      false,
		}
		c, err := newContext(dev, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		if got := c.PollReadbacks(); got != 0 || dev.pumps != 1 {
			t.Fatalf("PollReadbacks() = %d, pumps = %d, want (0, 1)", got, dev.pumps)
		}
		dev.onPump = func() int {
			c.Close()
			return 0
		}
		if got := c.PollReadbacks(); got != 0 || dev.pumps != 2 {
			t.Fatalf("PollReadbacks() closing in pump = %d, pumps = %d, want (0, 2)", got, dev.pumps)
		}
	})

	t.Run("queue_poll_and_drain_pump_and_respect_mapping_early_exit", func(t *testing.T) {
		dev := &syncReadbackSupportDevice{
			asyncRecordDevice: newAsyncRecordDevice(2),
			supportsSync:      false,
		}
		dev.autoComplete = false
		dev.waitIdleAdvances = false
		c, err := newContext(dev, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		dev.onCopyToBuffer = func(_ webgpu.Buffer, size webgpu.Extent3D, stride uint32) []byte {
			return make([]byte, int(stride)*int(size.Height))
		}
		var results []ReadbackResult
		if _, err := q.Enqueue(surfaceFrame(), nil, 1, func(r ReadbackResult) {
			results = append(results, r)
			// Reentrant Poll/Drain while delivering must not call PollCallbacks.
			pumps := dev.pumps
			if q.Poll() != 0 || q.Drain() != 0 || dev.pumps != pumps {
				t.Errorf("reentrant Poll/Drain violated delivering guard: pumps %d -> %d", pumps, dev.pumps)
			}
		}); err != nil {
			t.Fatal(err)
		}

		// Enqueue completed GPU sequence so Poll transitions slot into readbackMapping
		// while async MapRead remains pending.
		dev.CompleteAll()
		if got := q.Poll(); got != 0 {
			t.Fatalf("Poll before async map pump = %d, want 0", got)
		}
		if q.slots[q.head].state != readbackMapping {
			t.Fatalf("head state = %v, want readbackMapping", q.slots[q.head].state)
		}

		// Drain with waitIdleAdvances=false and pending map held outside pump
		// returns early without spinning.
		savedMaps := dev.pendingMaps
		dev.pendingMaps = nil
		if got := q.Drain(); got != 0 {
			t.Fatalf("Drain while awaiting external map = %d, want 0", got)
		}
		if dev.pumps < 2 {
			t.Fatalf("expected PollCallbacks during Poll and Drain, got %d", dev.pumps)
		}

		// Release map completion so the next Drain pumps and delivers it.
		dev.pendingMaps = savedMaps
		if got := q.Drain(); got != 1 || len(results) != 1 || results[0].Outcome != ReadbackCompleted {
			t.Fatalf("Drain after map ready = %d, results = %+v", got, results)
		}

		// Enqueue a second readback that WaitIdle completes; verify Drain pumps after WaitIdle.
		dev.waitIdleAdvances = true
		if _, err := q.Enqueue(surfaceFrame(), nil, 2, func(r ReadbackResult) {
			results = append(results, r)
		}); err != nil {
			t.Fatal(err)
		}
		if got := q.Drain(); got != 1 || len(results) != 2 || results[1].Outcome != ReadbackCompleted {
			t.Fatalf("Drain via WaitIdle = %d, results = %+v", got, results)
		}

		// Closed queue must not pump callbacks.
		q.Close()
		pumpsClosed := dev.pumps
		if q.Poll() != 0 || q.Drain() != 0 || dev.pumps != pumpsClosed {
			t.Fatalf("closed queue pumped callbacks: %d -> %d", pumpsClosed, dev.pumps)
		}
	})
}
