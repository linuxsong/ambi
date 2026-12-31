package gpu

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"image"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/webgputest"
	"github.com/linuxsong/ambi/internal/scene"
)

type resourceBalanceSnapshot struct {
	liveBuffers            int
	liveTextures           int
	liveTextureViews       int
	liveEncoders           int
	liveCmdBuffers         int
	createdBuffers         int
	createdTextures        int
	peakBuffers            int
	peakTextures           int
	readbackLiveBuffers    int
	readbackLiveTextures   int
	readbackLiveViews      int
	readbackCreatedBuffers int
}

type resourceBalance struct {
	mu               sync.Mutex
	snap             resourceBalanceSnapshot
	readbackBuffers  map[webgpu.Buffer]struct{}
	readbackTextures map[webgpu.Texture]struct{}
	readbackViews    map[webgpu.TextureView]struct{}
}

func (b *resourceBalance) snapshot() resourceBalanceSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snap
}

func (b *resourceBalance) trackCreateBuffer(h webgpu.Buffer, label string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveBuffers++
	b.snap.createdBuffers++
	if b.snap.liveBuffers > b.snap.peakBuffers {
		b.snap.peakBuffers = b.snap.liveBuffers
	}
	if label == "readback staging" {
		if b.readbackBuffers == nil {
			b.readbackBuffers = make(map[webgpu.Buffer]struct{})
		}
		b.readbackBuffers[h] = struct{}{}
		b.snap.readbackLiveBuffers++
		b.snap.readbackCreatedBuffers++
	}
}

func (b *resourceBalance) trackReleaseBuffer(h webgpu.Buffer) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveBuffers--
	if _, ok := b.readbackBuffers[h]; ok {
		delete(b.readbackBuffers, h)
		b.snap.readbackLiveBuffers--
	}
}

func (b *resourceBalance) trackCreateTexture(h webgpu.Texture, label string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveTextures++
	b.snap.createdTextures++
	if b.snap.liveTextures > b.snap.peakTextures {
		b.snap.peakTextures = b.snap.liveTextures
	}
	if label == "offscreen readback" {
		if b.readbackTextures == nil {
			b.readbackTextures = make(map[webgpu.Texture]struct{})
		}
		b.readbackTextures[h] = struct{}{}
		b.snap.readbackLiveTextures++
	}
}

func (b *resourceBalance) trackReleaseTexture(h webgpu.Texture) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveTextures--
	if _, ok := b.readbackTextures[h]; ok {
		delete(b.readbackTextures, h)
		b.snap.readbackLiveTextures--
	}
}

func (b *resourceBalance) trackCreateTextureView(tex webgpu.Texture, view webgpu.TextureView) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveTextureViews++
	if _, ok := b.readbackTextures[tex]; ok {
		if b.readbackViews == nil {
			b.readbackViews = make(map[webgpu.TextureView]struct{})
		}
		b.readbackViews[view] = struct{}{}
		b.snap.readbackLiveViews++
	}
}

func (b *resourceBalance) trackReleaseTextureView(view webgpu.TextureView) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveTextureViews--
	if _, ok := b.readbackViews[view]; ok {
		delete(b.readbackViews, view)
		b.snap.readbackLiveViews--
	}
}

func (b *resourceBalance) addEncoder(delta int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveEncoders += delta
}

func (b *resourceBalance) addCmdBuffer(delta int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snap.liveCmdBuffers += delta
}

// countingRenderDevice wraps any webgpu.RenderDevice without exposing
// SubmissionTracker or backend concrete types.
type countingRenderDevice struct {
	webgpu.RenderDevice
	balance resourceBalance
}

func (d *countingRenderDevice) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	h := d.RenderDevice.CreateBuffer(desc)
	if h != 0 {
		d.balance.trackCreateBuffer(h, desc.Label)
	}
	return h
}

func (d *countingRenderDevice) ReleaseBuffer(h webgpu.Buffer) {
	if h != 0 {
		d.balance.trackReleaseBuffer(h)
	}
	d.RenderDevice.ReleaseBuffer(h)
}

func (d *countingRenderDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	h := d.RenderDevice.CreateTexture(desc)
	if h != 0 {
		d.balance.trackCreateTexture(h, desc.Label)
	}
	return h
}

func (d *countingRenderDevice) ReleaseTexture(h webgpu.Texture) {
	if h != 0 {
		d.balance.trackReleaseTexture(h)
	}
	d.RenderDevice.ReleaseTexture(h)
}

func (d *countingRenderDevice) CreateTextureView(tex webgpu.Texture) webgpu.TextureView {
	h := d.RenderDevice.CreateTextureView(tex)
	if h != 0 {
		d.balance.trackCreateTextureView(tex, h)
	}
	return h
}

func (d *countingRenderDevice) ReleaseTextureView(h webgpu.TextureView) {
	if h != 0 {
		d.balance.trackReleaseTextureView(h)
	}
	d.RenderDevice.ReleaseTextureView(h)
}

func (d *countingRenderDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	h := d.RenderDevice.CreateCommandEncoder()
	if h != 0 {
		d.balance.addEncoder(1)
	}
	return h
}

func (d *countingRenderDevice) ReleaseCommandEncoder(h webgpu.CommandEncoder) {
	if h != 0 {
		d.balance.addEncoder(-1)
	}
	d.RenderDevice.ReleaseCommandEncoder(h)
}

func (d *countingRenderDevice) Finish(enc webgpu.CommandEncoder) webgpu.CommandBuffer {
	h := d.RenderDevice.Finish(enc)
	if h != 0 {
		d.balance.addCmdBuffer(1)
	}
	return h
}

func (d *countingRenderDevice) ReleaseCommandBuffer(h webgpu.CommandBuffer) {
	if h != 0 {
		d.balance.addCmdBuffer(-1)
	}
	d.RenderDevice.ReleaseCommandBuffer(h)
}

// countingTrackedDevice wraps an asynchronous RenderDevice while forwarding
// only the narrow webgpu.SubmissionTracker and webgpu.DeviceEpochProvider
// interfaces, proving ReadbackQueue never relies on concrete backend assertions.
type countingTrackedDevice struct {
	*countingRenderDevice
	tracker webgpu.SubmissionTracker
	epoch   webgpu.DeviceEpochProvider
}

func newCountingTrackedDevice(dev webgpu.RenderDevice) *countingTrackedDevice {
	tracker, _ := dev.(webgpu.SubmissionTracker)
	epoch, _ := dev.(webgpu.DeviceEpochProvider)
	return &countingTrackedDevice{
		countingRenderDevice: &countingRenderDevice{RenderDevice: dev},
		tracker:              tracker,
		epoch:                epoch,
	}
}

func (d *countingTrackedDevice) MaxInFlight() int         { return d.tracker.MaxInFlight() }
func (d *countingTrackedDevice) LastSubmittedSeq() uint64 { return d.tracker.LastSubmittedSeq() }
func (d *countingTrackedDevice) CompletedSeq() uint64     { return d.tracker.CompletedSeq() }
func (d *countingTrackedDevice) Wakeup() <-chan struct{}  { return d.tracker.Wakeup() }
func (d *countingTrackedDevice) Epoch() uint64            { return d.epoch.Epoch() }

var (
	_ webgpu.RenderDevice        = (*countingTrackedDevice)(nil)
	_ webgpu.SubmissionTracker   = (*countingTrackedDevice)(nil)
	_ webgpu.DeviceEpochProvider = (*countingTrackedDevice)(nil)
)

// asyncRecordDevice wraps webgputest.Device with deterministic SubmissionTracker
// and DeviceEpochProvider controls for cross-platform readback testing.
type asyncRecordDevice struct {
	*webgputest.Device

	maxInFlight       int
	epoch             atomic.Uint64
	lastSub           atomic.Uint64
	completed         atomic.Uint64
	wakeCh            chan struct{}
	autoComplete      bool
	waitIdleAdvances  bool
	stallNextSubmit   bool
	nextMapErr        error
	nextMapShortBytes int
	onCopyToBuffer    func(buf webgpu.Buffer, size webgpu.Extent3D, stride uint32) []byte
	onBeforeMapRead   func(buf webgpu.Buffer)
}

func newAsyncRecordDevice(maxInFlight int) *asyncRecordDevice {
	base := webgputest.New()
	base.Strict = true
	d := &asyncRecordDevice{
		Device:           base,
		maxInFlight:      maxInFlight,
		wakeCh:           make(chan struct{}, 1),
		waitIdleAdvances: true,
	}
	d.epoch.Store(1)
	return d
}

func (d *asyncRecordDevice) MaxInFlight() int         { return d.maxInFlight }
func (d *asyncRecordDevice) LastSubmittedSeq() uint64 { return d.lastSub.Load() }
func (d *asyncRecordDevice) CompletedSeq() uint64     { return d.completed.Load() }
func (d *asyncRecordDevice) Wakeup() <-chan struct{}  { return d.wakeCh }
func (d *asyncRecordDevice) Epoch() uint64            { return d.epoch.Load() }

func (d *asyncRecordDevice) signalWakeup() {
	select {
	case d.wakeCh <- struct{}{}:
	default:
	}
}

func (d *asyncRecordDevice) CompleteUpTo(seq uint64) {
	if seq > d.lastSub.Load() {
		seq = d.lastSub.Load()
	}
	for {
		cur := d.completed.Load()
		if seq <= cur {
			break
		}
		if d.completed.CompareAndSwap(cur, seq) {
			d.signalWakeup()
			break
		}
	}
}

func (d *asyncRecordDevice) CompleteAll() {
	d.CompleteUpTo(d.lastSub.Load())
}

func (d *asyncRecordDevice) CopyTextureToBuffer(encoder webgpu.CommandEncoder, source webgpu.TextureCopy, destination webgpu.BufferCopy, size webgpu.Extent3D) {
	d.Device.CopyTextureToBuffer(encoder, source, destination, size)
	if d.onCopyToBuffer != nil {
		if data := d.onCopyToBuffer(destination.Buffer, size, destination.Layout.BytesPerRow); data != nil {
			d.SetReadData(destination.Buffer, data)
		}
	}
}

func (d *asyncRecordDevice) Submit(command webgpu.CommandBuffer) {
	d.Device.Submit(command)
	if command == 0 || d.Fault() != nil {
		return
	}
	if d.stallNextSubmit {
		d.stallNextSubmit = false
		return
	}
	seq := d.lastSub.Add(1)
	if d.autoComplete {
		d.CompleteUpTo(seq)
	}
}

func (d *asyncRecordDevice) WaitIdle() {
	d.Device.WaitIdle()
	if d.waitIdleAdvances {
		d.CompleteAll()
	}
}

func (d *asyncRecordDevice) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	if d.onBeforeMapRead != nil {
		d.onBeforeMapRead(buffer)
	}
	if d.nextMapErr != nil {
		err := d.nextMapErr
		d.nextMapErr = nil
		done(nil, err)
		return
	}
	if d.nextMapShortBytes > 0 {
		n := d.nextMapShortBytes
		d.nextMapShortBytes = 0
		done(make([]byte, n), nil)
		return
	}
	d.Device.MapRead(buffer, offset, size, done)
}

func buildTransparentStressScene(tick, width, height int) *scene.Scene {
	var sc scene.Scene
	// Translucent premultiplied background: alpha is explicitly < 1 (never 0xFF).
	bgAlpha := float32(0.0)
	if tick%2 == 1 {
		bgAlpha = 0.25
	}
	sc.Reset(width, height, scene.Color{R: 0.2, G: 0.4, B: 0.6, A: bgAlpha})

	x := float32(8 + (tick*7)%(max(width-36, 8)))
	y := float32(8 + (tick*5)%(max(height-28, 8)))
	sc.AddQuad(scene.Quad{
		Bounds:      scene.Rect{X: x, Y: y, W: 24, H: 18},
		Fill:        scene.Color{R: float32((tick*37)%255) / 255, G: 0.75, B: float32((tick*73)%255) / 255, A: 0.6},
		BorderColor: scene.Color{R: 1, G: 0.9, B: 0.2, A: 0.8},
		BorderWidth: 1.5,
		Radii:       scene.UniformRadii(4),
	})
	sc.AddQuad(scene.Quad{
		Bounds: scene.Rect{X: float32(width - 18), Y: float32(height - 16), W: 12, H: 10},
		Fill:   scene.Color{R: 0.9, G: 0.2, B: 0.3, A: 1.0},
	})
	return &sc
}

func synthPremultipliedPayload(tick, width, height, stride int, format webgpu.TextureFormat) []byte {
	buf := make([]byte, stride*height)
	bgA := uint8(0)
	if tick%2 == 1 {
		bgA = 64
	}
	for y := range height {
		row := buf[y*stride:]
		for x := range width {
			a := bgA
			r := uint8(int(bgA) * 51 / 255)
			g := uint8(int(bgA) * 102 / 255)
			b := uint8(int(bgA) * 153 / 255)
			if x >= 8 && x < 24 && y >= 8 && y < 20 {
				a = 153
				r = uint8((tick*19 + x*3) % int(a+1))
				g = uint8((tick*29 + y*5) % int(a+1))
				b = uint8((tick*41 + (x ^ y)) % int(a+1))
			}
			off := x * 4
			if format == webgpu.TextureFormatBGRA8Unorm {
				row[off], row[off+1], row[off+2], row[off+3] = b, g, r, a
			} else {
				row[off], row[off+1], row[off+2], row[off+3] = r, g, b, a
			}
		}
	}
	return buf
}

type readbackStressConfig struct {
	ctx            *Context
	counter        *resourceBalance
	format         webgpu.TextureFormat
	capacity       int
	maxPooled      int
	totalTicks     int
	compareSyncRef bool
	onBeforePoll   func(tick int)
	onBeforeDrain  func()
}

type readbackLogEntry struct {
	seq         uint64
	frameID     uint64
	deviceEpoch uint64
	outcome     ReadbackOutcome
	err         error
	digest      [32]byte
	img         *image.RGBA
	mappedAt    time.Time
	deliveredAt time.Time
}

// runReadbackDeterministicStress executes the deterministic readback contract
// across recording, wgpu, and native Metal backends: every 17th tick defers two
// processing opportunities, records sequence/outcome/digest/timestamps per frame,
// checks strict FIFO ordering and zero pixel mutation after staging reuse, verifies
// premultiplied alpha preservation, and confirms zero resource balance after Close.
func runReadbackDeterministicStress(t *testing.T, cfg readbackStressConfig) []readbackLogEntry {
	t.Helper()

	baseSnap := cfg.counter.snapshot()
	q, err := cfg.ctx.NewReadbackQueue(ReadbackOptions{
		Capacity:         cfg.capacity,
		MaxPooledTargets: cfg.maxPooled,
		Format:           cfg.format,
	})
	if err != nil {
		t.Fatalf("NewReadbackQueue: %v", err)
	}

	type acceptedReq struct {
		seq      uint64
		frameID  uint64
		sc       *scene.Scene
		canceled bool
	}

	var accepted []acceptedReq
	var records []readbackLogEntry
	var deferPolls int
	var deferWindows int
	var peakPending int

	for tick := 1; tick <= cfg.totalTicks; tick++ {
		if tick%17 == 0 {
			deferPolls = 2
			deferWindows++
		}
		w, h := 96, 64
		if tick == 25 || tick == 26 {
			w, h = 112, 72
		}
		sc := buildTransparentStressScene(tick, w, h)

		onResult := func(res ReadbackResult) {
			entry := readbackLogEntry{
				seq:         res.Sequence,
				frameID:     res.FrameID,
				deviceEpoch: res.DeviceEpoch,
				outcome:     res.Outcome,
				err:         res.Err,
				img:         res.Image,
				mappedAt:    res.MappedAt,
				deliveredAt: res.DeliveredAt,
			}
			if res.Image != nil {
				entry.digest = sha256.Sum256(res.Image.Pix)
			}
			records = append(records, entry)
		}
		var seq uint64
		var enqErr error
		deadline := time.Now().Add(3 * time.Second)
		for {
			seq, enqErr = q.Enqueue(sc, nil, uint64(tick), onResult)
			if !errors.Is(enqErr, ErrReadbackQueueFull) {
				break
			}
			if cfg.onBeforePoll != nil {
				cfg.onBeforePoll(tick)
			}
			if q.Poll() > 0 {
				continue
			}
			if wake := q.Wakeup(); wake != nil {
				remaining := time.Until(deadline)
				if remaining <= 0 {
					t.Fatalf("tick %d timed out waiting for queue slot to free", tick)
				}
				timer := time.NewTimer(remaining)
				select {
				case <-wake:
					timer.Stop()
				case <-timer.C:
					t.Fatalf("tick %d timed out waiting for Wakeup on full queue", tick)
				}
				continue
			}
			q.Drain()
		}
		if enqErr != nil {
			t.Fatalf("tick %d Enqueue: %v", tick, enqErr)
		}

		req := acceptedReq{seq: seq, frameID: uint64(tick), sc: sc}
		if tick%19 == 0 {
			if !q.Cancel(seq) {
				t.Fatalf("tick %d Cancel(%d) = false, want true", tick, seq)
			}
			req.canceled = true
		}
		accepted = append(accepted, req)
		if p := q.Pending(); p > peakPending {
			peakPending = p
		}

		if deferPolls > 0 {
			deferPolls--
			continue
		}
		if cfg.onBeforePoll != nil {
			cfg.onBeforePoll(tick)
		}
		q.Poll()
	}

	if cfg.onBeforeDrain != nil {
		cfg.onBeforeDrain()
	}
	q.Drain()
	if q.Pending() != 0 {
		t.Fatalf("Pending() after Drain = %d, want 0", q.Pending())
	}

	if deferWindows < 3 {
		t.Fatalf("deferWindows = %d, want >= 3", deferWindows)
	}
	if peakPending < 2 {
		t.Fatalf("peakPending = %d, want >= 2 during 17-tick deferred windows", peakPending)
	}
	if len(records) != len(accepted) {
		t.Fatalf("delivered %d records, accepted %d", len(records), len(accepted))
	}

	seenSeq := make(map[uint64]bool, len(accepted))
	completedCount := 0
	for i, want := range accepted {
		got := records[i]
		if seenSeq[got.seq] {
			t.Fatalf("duplicate delivery for seq %d", got.seq)
		}
		seenSeq[got.seq] = true
		if got.seq != want.seq {
			t.Fatalf("record[%d].seq = %d, want %d (out of order)", i, got.seq, want.seq)
		}
		if got.frameID != want.frameID {
			t.Fatalf("record[%d].frameID = %d, want %d", i, got.frameID, want.frameID)
		}
		if got.deviceEpoch != q.DeviceEpoch() {
			t.Fatalf("record[%d].deviceEpoch = %d, want %d", i, got.deviceEpoch, q.DeviceEpoch())
		}
		if got.deliveredAt.IsZero() {
			t.Fatalf("record[%d] missing deliveredAt", i)
		}
		if i > 0 && got.deliveredAt.Before(records[i-1].deliveredAt) {
			t.Fatalf("record[%d].deliveredAt %v precedes record[%d] %v", i, got.deliveredAt, i-1, records[i-1].deliveredAt)
		}
		if want.canceled {
			if got.outcome != ReadbackCanceled || !errors.Is(got.err, ErrReadbackCanceled) || got.img != nil || !got.mappedAt.IsZero() {
				t.Fatalf("canceled record[%d] = %+v, want ReadbackCanceled", i, got)
			}
			continue
		}
		if got.outcome != ReadbackCompleted || got.err != nil || got.img == nil {
			t.Fatalf("completed record[%d] = %+v, want ReadbackCompleted with image", i, got)
		}
		if got.mappedAt.IsZero() || got.deliveredAt.Before(got.mappedAt) {
			t.Fatalf("record[%d] invalid timestamps: mappedAt=%v deliveredAt=%v", i, got.mappedAt, got.deliveredAt)
		}
		completedCount++

		// Re-hash every delivered image after subsequent frames reused staging buffers.
		if nowDigest := sha256.Sum256(got.img.Pix); nowDigest != got.digest {
			t.Fatalf("record[%d] (seq=%d) pixel bytes mutated after staging buffer reuse", i, got.seq)
		}
		// Verify premultiplied transparent background semantics (alpha never forced to 0xFF).
		corner := got.img.RGBAAt(1, 1)
		if corner.A == 255 {
			t.Fatalf("record[%d] corner alpha = 255, expected preserved translucent alpha", i)
		}
		if corner.R > corner.A || corner.G > corner.A || corner.B > corner.A {
			t.Fatalf("record[%d] corner pixel %v violates premultiplied alpha invariant", i, corner)
		}
	}

	afterDrainSnap := cfg.counter.snapshot()
	buffersCreated := afterDrainSnap.readbackCreatedBuffers - baseSnap.readbackCreatedBuffers
	if cfg.maxPooled > 0 && buffersCreated >= completedCount {
		t.Fatalf("expected staging buffer reuse: created %d readback buffers for %d completed readbacks", buffersCreated, completedCount)
	}

	if cfg.compareSyncRef {
		format := cfg.format
		if format == 0 {
			format = webgpu.TextureFormatRGBA8Unorm
		}
		for _, idx := range []int{0, 1, 16, 17, 24, len(accepted) - 1} {
			if idx >= len(accepted) || accepted[idx].canceled {
				continue
			}
			syncImg, syncErr := cfg.ctx.renderImage(accepted[idx].sc, nil, format)
			if syncErr != nil {
				t.Fatalf("sync renderImage(idx=%d): %v", idx, syncErr)
			}
			if !bytes.Equal(records[idx].img.Pix, syncImg.Pix) {
				t.Fatalf("queued readback idx=%d (seq=%d) differs from synchronous renderImage", idx, accepted[idx].seq)
			}
		}
	}

	q.Close()
	if !q.Closed() || q.Pending() != 0 || q.PooledTargets() != 0 {
		t.Fatalf("after Close: closed=%v pending=%d pooled=%d", q.Closed(), q.Pending(), q.PooledTargets())
	}
	afterCloseSnap := cfg.counter.snapshot()
	if afterCloseSnap.readbackLiveBuffers != baseSnap.readbackLiveBuffers ||
		afterCloseSnap.readbackLiveTextures != baseSnap.readbackLiveTextures ||
		afterCloseSnap.readbackLiveViews != baseSnap.readbackLiveViews {
		t.Fatalf("readback GPU resource balance after ReadbackQueue.Close = %+v, base = %+v", afterCloseSnap, baseSnap)
	}
	return records
}

func TestReadbackDeterministicStressRecordingDevice(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format webgpu.TextureFormat
	}{
		{"RGBA8Unorm", webgpu.TextureFormatRGBA8Unorm},
		{"BGRA8Unorm", webgpu.TextureFormatBGRA8Unorm},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := newAsyncRecordDevice(4)
			var copyTick int
			rec.onCopyToBuffer = func(_ webgpu.Buffer, size webgpu.Extent3D, stride uint32) []byte {
				copyTick++
				return synthPremultipliedPayload(copyTick, int(size.Width), int(size.Height), int(stride), tc.format)
			}
			wrapped := newCountingTrackedDevice(rec)
			c, err := newContext(wrapped, nil, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			records := runReadbackDeterministicStress(t, readbackStressConfig{
				ctx:        c,
				counter:    &wrapped.balance,
				format:     tc.format,
				capacity:   4,
				maxPooled:  2,
				totalTicks: 56,
				onBeforePoll: func(tick int) {
					// Simulate lagged GPU completion by holding back the newest submission
					// every third tick so FIFO head-blocking is continuously exercised.
					sub := rec.LastSubmittedSeq()
					if tick%3 == 0 && sub > 1 {
						rec.CompleteUpTo(sub - 1)
					} else {
						rec.CompleteAll()
					}
				},
				onBeforeDrain: func() {
					rec.CompleteAll()
				},
			})
			// Verify channel swizzle produced valid premultiplied RGBA regardless of format.
			for _, r := range records {
				if r.outcome != ReadbackCompleted {
					continue
				}
				p := r.img.RGBAAt(10, 10)
				if p.A != 153 || p.R > p.A || p.G > p.A || p.B > p.A {
					t.Fatalf("seq %d premultiplied pixel at (10,10) = %v, want A=153 and R,G,B<=A", r.seq, p)
				}
			}
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("webgputest violations: %v", rec.Violations)
			}
			if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 || snap.liveEncoders != 0 || snap.liveCmdBuffers != 0 {
				t.Fatalf("leaked resources after Context.Close: %+v", snap)
			}
		})
	}
}

func TestReadbackCapacityInlineAndHeapSlowPaths(t *testing.T) {
	t.Run("inline_cap_K4_and_Kplus1_reject", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = false
		c, err := newContext(rec, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		}()

		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: defaultReadbackInlineCap})
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		if q.Capacity() != defaultReadbackInlineCap {
			t.Fatalf("Capacity = %d, want %d", q.Capacity(), defaultReadbackInlineCap)
		}

		var got []uint64
		sc := buildTransparentStressScene(1, 32, 32)
		for i := range defaultReadbackInlineCap {
			seq, err := q.Enqueue(sc, nil, uint64(i+1), func(res ReadbackResult) {
				got = append(got, res.Sequence)
			})
			if err != nil {
				t.Fatalf("Enqueue %d: %v", i+1, err)
			}
			if seq != uint64(i+1) {
				t.Fatalf("seq = %d, want %d", seq, i+1)
			}
		}

		// K+1 must be rejected without invoking its callback or mutating queue state.
		rejectedCalled := false
		if seq, err := q.Enqueue(sc, nil, 99, func(ReadbackResult) { rejectedCalled = true }); !errors.Is(err, ErrReadbackQueueFull) || seq != 0 {
			t.Fatalf("K+1 Enqueue = (%d, %v), want (0, ErrReadbackQueueFull)", seq, err)
		}
		if rejectedCalled {
			t.Fatal("rejected K+1 request unexpectedly invoked callback")
		}

		// Complete only the first submission and verify head delivery frees one slot.
		rec.CompleteUpTo(1)
		if n := q.Poll(); n != 1 {
			t.Fatalf("Poll = %d, want 1", n)
		}
		seq, err := q.Enqueue(sc, nil, 5, func(res ReadbackResult) {
			got = append(got, res.Sequence)
		})
		if err != nil || seq != 5 {
			t.Fatalf("Enqueue after freeing slot = (%d, %v), want (5, nil)", seq, err)
		}
		rec.CompleteAll()
		if n := q.Drain(); n != 4 {
			t.Fatalf("Drain = %d, want 4", n)
		}
		if len(got) != 5 || got[0] != 1 || got[4] != 5 {
			t.Fatalf("delivered sequences = %v, want [1 2 3 4 5]", got)
		}
	})

	t.Run("heap_slow_paths_Kplus1_slots_ready_and_pool_cap", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = false
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		}()

		// Capacity = inlineCap + 2 (6) and MaxPooledTargets = inlineCap + 1 (5)
		// exercises heap fallback for slots, ready batch delivery (>4), heap pool
		// growth (>4), and pool-full immediate release when the 6th target retires.
		const capN = defaultReadbackInlineCap + 2
		const poolN = defaultReadbackInlineCap + 1
		q, err := c.NewReadbackQueue(ReadbackOptions{
			Capacity:         capN,
			MaxPooledTargets: poolN,
		})
		if err != nil {
			t.Fatal(err)
		}

		var got []uint64
		sc := buildTransparentStressScene(3, 32, 32)
		for i := range capN {
			if _, err := q.Enqueue(sc, nil, uint64(i+1), func(res ReadbackResult) {
				got = append(got, res.Sequence)
			}); err != nil {
				t.Fatalf("Enqueue %d: %v", i+1, err)
			}
		}
		if _, err := q.Enqueue(sc, nil, 999, nil); !errors.Is(err, ErrReadbackQueueFull) {
			t.Fatalf("Enqueue past capN = %v, want ErrReadbackQueueFull", err)
		}

		// Complete all 6 at once so a single Poll pushes 6 items into ready (> inlineCap).
		rec.CompleteAll()
		if n := q.Poll(); n != capN {
			t.Fatalf("Poll = %d, want %d", n, capN)
		}
		if len(got) != capN {
			t.Fatalf("delivered = %d, want %d", len(got), capN)
		}
		if q.PooledTargets() != poolN {
			t.Fatalf("PooledTargets = %d, want %d (6th released directly)", q.PooledTargets(), poolN)
		}
		// Trigger TrimPool explicitly to release all pooled targets while staying open.
		q.TrimPool()
		if q.PooledTargets() != 0 {
			t.Fatalf("PooledTargets after TrimPool = %d, want 0", q.PooledTargets())
		}
		// Calling TrimPool when already empty is a no-op.
		q.TrimPool()
		q.Close()
	})

	t.Run("option_normalization_and_validation", func(t *testing.T) {
		c, _ := recordingContext(t)
		qDefault, err := c.NewReadbackQueue(ReadbackOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if qDefault.Capacity() != defaultReadbackCapacity || qDefault.DeviceEpoch() != 1 || qDefault.Wakeup() != nil {
			t.Fatalf("default queue: cap=%d epoch=%d wake=%v", qDefault.Capacity(), qDefault.DeviceEpoch(), qDefault.Wakeup())
		}
		qDefault.Close()

		qClamped, err := c.NewReadbackQueue(ReadbackOptions{
			Capacity:         maxReadbackCapacity + 10,
			MaxPooledTargets: maxReadbackCapacity + 20,
		})
		if err != nil {
			t.Fatal(err)
		}
		if qClamped.Capacity() != maxReadbackCapacity {
			t.Fatalf("clamped capacity = %d, want %d", qClamped.Capacity(), maxReadbackCapacity)
		}
		qClamped.Close()

		qNoPool, err := c.NewReadbackQueue(ReadbackOptions{
			Capacity:         2,
			MaxPooledTargets: -1,
			Format:           webgpu.TextureFormatBGRA8Unorm,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := qNoPool.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, nil); err != nil {
			t.Fatal(err)
		}
		if n := qNoPool.Poll(); n != 1 || qNoPool.PooledTargets() != 0 {
			t.Fatalf("no-pool Poll = %d, pooled = %d", n, qNoPool.PooledTargets())
		}
		qNoPool.Close()

		if _, err := c.NewReadbackQueue(ReadbackOptions{Format: webgpu.TextureFormatR8Unorm}); err == nil {
			t.Fatal("expected error for unsupported R8Unorm readback format")
		}

		// Nil receiver methods are safe no-ops.
		var nilQ *ReadbackQueue
		if nilQ.Capacity() != 0 || nilQ.Pending() != 0 || nilQ.PooledTargets() != 0 ||
			nilQ.DeviceEpoch() != 0 || !nilQ.Closed() || nilQ.Wakeup() != nil ||
			nilQ.Cancel(1) || nilQ.Poll() != 0 || nilQ.Drain() != 0 {
			t.Fatal("nil ReadbackQueue query/op returned unexpected non-zero value")
		}
		nilQ.TrimPool()
		nilQ.Close()
		if _, err := nilQ.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, nil); !errors.Is(err, ErrClosed) {
			t.Fatalf("nilQ.Enqueue = %v, want ErrClosed", err)
		}
		if ReadbackCompleted.String() != "completed" || ReadbackCanceled.String() != "canceled" ||
			ReadbackFailed.String() != "failed" || ReadbackOutcome(99).String() != "outcome(99)" {
			t.Fatal("unexpected ReadbackOutcome.String()")
		}
	})
}

func TestReadbackNoNextFrameWakeupAndOcclusionInterleaving(t *testing.T) {
	t.Run("wakeup_without_next_frame", func(t *testing.T) {
		rec := newAsyncRecordDevice(3)
		c, err := newContext(rec, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		}()

		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 3})
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()
		if q.Wakeup() == nil {
			t.Fatal("expected non-nil Wakeup channel for SubmissionTracker backend")
		}

		var got []uint64
		for i := range 2 {
			if _, err := q.Enqueue(buildTransparentStressScene(i+1, 32, 32), nil, uint64(i+1), func(res ReadbackResult) {
				got = append(got, res.Sequence)
			}); err != nil {
				t.Fatal(err)
			}
		}
		// No further frames are submitted. Background completion triggers Wakeup.
		if q.Poll() != 0 {
			t.Fatal("Poll delivered before GPU completion")
		}
		go func() {
			time.Sleep(5 * time.Millisecond)
			rec.CompleteAll()
		}()
		select {
		case <-q.Wakeup():
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for Wakeup signal")
		}
		if n := q.Poll(); n != 2 || len(got) != 2 || got[0] != 1 || got[1] != 2 {
			t.Fatalf("after Wakeup: Poll=%d got=%v, want 2 [1 2]", n, got)
		}
	})

	t.Run("shared_context_surface_occlusion_and_skip_frames", func(t *testing.T) {
		rec := newAsyncRecordDevice(2)
		rec.autoComplete = true
		c, err := NewContext(rec)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		}()

		surf := recordingSurface(t, c, 48, 48)
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()

		rec.Acquisitions = []webgputest.Acquisition{
			{Status: webgpu.SurfaceStatusOccluded},
			{Status: webgpu.SurfaceStatusTimeout},
			{Status: webgpu.SurfaceStatusOptimal},
		}

		var delivered []ReadbackResult
		sc := buildTransparentStressScene(4, 48, 48)
		if _, err := q.Enqueue(sc, nil, 10, func(res ReadbackResult) {
			delivered = append(delivered, res)
		}); err != nil {
			t.Fatal(err)
		}
		if err := surf.Render(sc, nil); !errors.Is(err, ErrOccluded) {
			t.Fatalf("occluded Surface.Render = %v, want ErrOccluded", err)
		}
		if _, err := q.Enqueue(sc, nil, 11, func(res ReadbackResult) {
			delivered = append(delivered, res)
		}); err != nil {
			t.Fatal(err)
		}
		if err := surf.Render(sc, nil); !errors.Is(err, ErrSkipped) {
			t.Fatalf("timeout Surface.Render = %v, want ErrSkipped", err)
		}
		if err := surf.Render(sc, nil); err != nil {
			t.Fatalf("optimal Surface.Render = %v, want nil", err)
		}
		if n := q.Drain(); n != 2 {
			t.Fatalf("Drain = %d, want 2", n)
		}
		if len(delivered) != 2 || delivered[0].Sequence != 1 || delivered[1].Sequence != 2 {
			t.Fatalf("delivered = %+v", delivered)
		}
		surf.Close()
	})
}

func TestReadbackCancelOrderingAndDeferredMapLateCallback(t *testing.T) {
	t.Run("middle_cancel_never_reorders_ahead_of_head", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		c, err := newContext(rec, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		}()

		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()

		var delivered []ReadbackResult
		sc := buildTransparentStressScene(1, 32, 32)
		seq1, _ := q.Enqueue(sc, nil, 1, func(r ReadbackResult) { delivered = append(delivered, r) })
		seq2, _ := q.Enqueue(sc, nil, 2, func(r ReadbackResult) { delivered = append(delivered, r) })
		seq3, _ := q.Enqueue(sc, nil, 3, func(r ReadbackResult) { delivered = append(delivered, r) })

		if !q.Cancel(seq2) {
			t.Fatal("Cancel(seq2) = false, want true")
		}
		if q.Cancel(seq2) || q.Cancel(0) || q.Cancel(999) {
			t.Fatal("duplicate or unknown Cancel unexpectedly returned true")
		}
		// Head seq1 is not done yet; canceled seq2 must NOT overtake seq1.
		if n := q.Poll(); n != 0 || len(delivered) != 0 {
			t.Fatalf("Poll delivered %d ahead of incomplete head", n)
		}
		rec.CompleteUpTo(1)
		if n := q.Poll(); n != 2 {
			t.Fatalf("Poll after seq1 complete = %d, want 2 (seq1 completed + seq2 canceled)", n)
		}
		if len(delivered) != 2 || delivered[0].Sequence != seq1 || delivered[0].Outcome != ReadbackCompleted ||
			delivered[1].Sequence != seq2 || delivered[1].Outcome != ReadbackCanceled {
			t.Fatalf("delivered = %+v", delivered)
		}
		// Cancel head seq3 before completion -> Poll delivers immediately without waiting.
		if !q.Cancel(seq3) {
			t.Fatal("Cancel(seq3) = false, want true")
		}
		if n := q.Poll(); n != 1 || len(delivered) != 3 || delivered[2].Sequence != seq3 || delivered[2].Outcome != ReadbackCanceled {
			t.Fatalf("head cancel delivery = %d, delivered=%+v", n, delivered)
		}
	})

	t.Run("deferred_map_cancel_and_stale_callback_ignored", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		base.DeferredReads = true
		c, err := NewContext(base)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(base.Violations) > 0 {
				t.Fatalf("violations: %v", base.Violations)
			}
		}()

		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()

		calls := map[uint64]int{}
		var outcomes []ReadbackResult
		sc := buildTransparentStressScene(2, 32, 32)
		seq1, err := q.Enqueue(sc, nil, 1, func(r ReadbackResult) {
			calls[r.Sequence]++
			outcomes = append(outcomes, r)
		})
		if err != nil {
			t.Fatal(err)
		}
		// Poll initiates deferred MapRead (enters readbackMapping) and does not block.
		if n := q.Poll(); n != 0 {
			t.Fatalf("Poll during pending deferred map = %d, want 0", n)
		}
		// Drain must not spin forever while waiting for external Flush.
		if n := q.Drain(); n != 0 {
			t.Fatalf("Drain while awaiting deferred map = %d, want 0", n)
		}
		// Cancel while MapRead is still pending, then deliver canceled head and reuse slot.
		if !q.Cancel(seq1) {
			t.Fatal("Cancel during mapping = false, want true")
		}
		if n := q.Poll(); n != 1 {
			t.Fatalf("Poll after canceling mapped head = %d, want 1", n)
		}
		seq2, err := q.Enqueue(sc, nil, 2, func(r ReadbackResult) {
			calls[r.Sequence]++
			outcomes = append(outcomes, r)
		})
		if err != nil {
			t.Fatal(err)
		}
		// Flush fires the stale MapRead callback for seq1; it must be ignored and never corrupt seq2.
		base.Flush()
		if n := q.Poll(); n != 0 {
			t.Fatalf("Poll initiating seq2 map = %d, want 0", n)
		}
		base.Flush()
		if n := q.Poll(); n != 1 {
			t.Fatalf("Poll completing seq2 = %d, want 1", n)
		}
		if calls[seq1] != 1 || calls[seq2] != 1 || len(outcomes) != 2 ||
			outcomes[0].Outcome != ReadbackCanceled || outcomes[1].Outcome != ReadbackCompleted {
			t.Fatalf("calls=%v outcomes=%+v", calls, outcomes)
		}
	})
}

func TestReadbackFailuresEpochChangeDeviceLossAndClose(t *testing.T) {
	t.Run("enqueue_creation_encoding_and_submission_failures_zero_leak", func(t *testing.T) {
		// Cover every failure step in NewReadbackQueue + Enqueue: texture, view,
		// buffer, encoder, finish/submit, and faulted/lost device.
		for failStep := 1; failStep <= 10; failStep++ {
			base := webgputest.New()
			base.Strict = true
			wrapped := &countingRenderDevice{RenderDevice: base}
			c, err := newContext(wrapped, nil, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			// Warm pipelines on the first frame so FailCreation targets offscreen readback steps.
			if _, err := c.RenderImage(buildTransparentStressScene(1, 16, 16), nil); err != nil {
				t.Fatalf("warmup: %v", err)
			}
			q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
			if err != nil {
				t.Fatal(err)
			}
			base.FailCreation = base.Creations + failStep
			cbCalled := false
			seq, enqErr := q.Enqueue(buildTransparentStressScene(2, 16, 16), nil, 2, func(ReadbackResult) {
				cbCalled = true
			})
			if enqErr != nil && (seq != 0 || cbCalled) {
				t.Fatalf("failStep %d: failed Enqueue returned seq=%d cbCalled=%v", failStep, seq, cbCalled)
			}
			q.Close()
			c.Close()
			if len(base.Violations) > 0 {
				t.Fatalf("failStep %d violations: %v", failStep, base.Violations)
			}
			if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
				t.Fatalf("failStep %d leaked resources: %+v", failStep, snap)
			}
		}

		// Explicit zero-handle creation failures (CreateTexture, CreateTextureView, CreateBuffer, CreateCommandEncoder).
		for _, failOp := range []string{"CreateTexture", "CreateTextureView", "CreateBuffer", "CreateCommandEncoder"} {
			t.Run("zero_"+failOp, func(t *testing.T) {
				base := webgputest.New()
				base.Strict = true
				zeroDev := &zeroHandleDevice{Device: base, failMethod: failOp}
				c, err := NewContext(zeroDev)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := c.RenderImage(buildTransparentStressScene(1, 16, 16), nil); err != nil {
					t.Fatal(err)
				}
				q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
				if err != nil {
					t.Fatal(err)
				}
				zeroDev.armed = true
				if seq, err := q.Enqueue(buildTransparentStressScene(2, 16, 16), nil, 2, nil); err == nil || seq != 0 {
					t.Fatalf("%s zero-handle Enqueue = (%d, %v), want error", failOp, seq, err)
				}
				zeroDev.armed = false
				q.Close()
				c.Close()
				if len(base.Violations) > 0 {
					t.Fatalf("%s violations: %v", failOp, base.Violations)
				}
			})
		}

		// Submission failure and stalled submit sequence check.
		t.Run("submit_failure_and_stalled_seq", func(t *testing.T) {
			rec := newAsyncRecordDevice(2)
			rec.autoComplete = true
			c, err := newContext(rec, nil, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
			if err != nil {
				t.Fatal(err)
			}
			// Stalled sequence (Submit returned without advancing LastSubmittedSeq).
			rec.stallNextSubmit = true
			if _, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, nil); err == nil {
				t.Fatal("expected error when Submit did not advance sequence")
			} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
				t.Fatalf("stalled submit stage = (%v, %v), want StageDevice", st, ok)
			}
			// Injected submission fault.
			rec.FailSubmission = rec.Submissions + 1
			if _, err := q.Enqueue(buildTransparentStressScene(2, 16, 16), nil, 2, nil); err == nil {
				t.Fatal("expected error on injected submission failure")
			} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
				t.Fatalf("submit failure stage = (%v, %v), want StageDevice", st, ok)
			}
			// Finish returning 0 handle must return a GPU-staged error.
			baseFin := webgputest.New()
			baseFin.Strict = true
			finDev := &zeroHandleDevice{Device: baseFin, failMethod: "Finish"}
			cFin, err := NewContext(finDev)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := cFin.RenderImage(buildTransparentStressScene(1, 16, 16), nil); err != nil {
				t.Fatal(err)
			}
			qFin, err := cFin.NewReadbackQueue(ReadbackOptions{Capacity: 2})
			if err != nil {
				t.Fatal(err)
			}
			finDev.armed = true
			if _, err := qFin.Enqueue(buildTransparentStressScene(2, 16, 16), nil, 2, nil); err == nil {
				t.Fatal("expected submit error when Finish returns 0")
			} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
				t.Fatalf("Finish=0 submit stage = (%v, %v), want StageDevice", st, ok)
			}
			finDev.armed = false
			qFin.Close()
			cFin.Close()
			if len(baseFin.Violations) > 0 {
				t.Fatalf("Finish=0 violations: %v", baseFin.Violations)
			}
			// Invalid scene inputs on healthy context.
			c2, _ := recordingContext(t)
			q2, _ := c2.NewReadbackQueue(ReadbackOptions{})
			for _, sc := range []*scene.Scene{nil, {Width: 0, Height: 8}, {Width: maxImageSize + 1, Height: 8}} {
				if _, err := q2.Enqueue(sc, nil, 1, nil); !errors.Is(err, ErrSceneContent) {
					t.Fatalf("Enqueue(%v) = %v, want ErrSceneContent", sc, err)
				}
			}
			q.Close()
			c.Close()
			q2.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		})
	})

	t.Run("map_failure_short_buffer_and_post_map_fault", func(t *testing.T) {
		rec := newAsyncRecordDevice(3)
		rec.autoComplete = true
		c, err := newContext(rec, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
		}()

		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 3})
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close()

		var results []ReadbackResult
		sc := buildTransparentStressScene(1, 16, 16)
		// Warm one pooled target so we verify the final failing MapRead trims the pool.
		if _, err := q.Enqueue(sc, nil, 10, nil); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 1 || q.PooledTargets() != 1 {
			t.Fatalf("warmup Poll=%d pooled=%d, want 1/1", n, q.PooledTargets())
		}

		mapErr := errors.New("simulated map error")
		rec.nextMapErr = mapErr
		if _, err := q.Enqueue(sc, nil, 1, func(r ReadbackResult) { results = append(results, r) }); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 1 || results[0].Outcome != ReadbackFailed || !errors.Is(results[0].Err, mapErr) || !results[0].MappedAt.IsZero() {
			t.Fatalf("map failure result = %+v", results)
		}

		// Short mapped slice must fail cleanly rather than panic.
		rec.nextMapShortBytes = 4
		if _, err := q.Enqueue(sc, nil, 2, func(r ReadbackResult) { results = append(results, r) }); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 1 || results[1].Outcome != ReadbackFailed || results[1].Err == nil || !results[1].MappedAt.IsZero() {
			t.Fatalf("short buffer result = %+v", results)
		}

		// Re-warm pool so we prove last-entry MapRead fault trims idle pooled targets.
		if _, err := q.Enqueue(sc, nil, 20, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := q.Enqueue(sc, nil, 21, nil); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 2 || q.PooledTargets() != 2 {
			t.Fatalf("re-warm Poll=%d pooled=%d, want 2/2", n, q.PooledTargets())
		}

		// Fault injected inside MapRead on the final item must downgrade and TrimPool.
		rec.onBeforeMapRead = func(webgpu.Buffer) {
			rec.InjectFault(errors.New("late fault during map"))
		}
		if _, err := q.Enqueue(sc, nil, 3, func(r ReadbackResult) { results = append(results, r) }); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 1 || results[2].Outcome != ReadbackFailed || results[2].Image != nil || !results[2].MappedAt.IsZero() {
			t.Fatalf("post-map fault result = %+v", results)
		}
		if q.PooledTargets() != 0 {
			t.Fatalf("PooledTargets after failing last MapRead = %d, want 0", q.PooledTargets())
		}
	})

	t.Run("epoch_mismatch_and_device_loss_drain_all_in_order", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = false
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
		if err != nil {
			t.Fatal(err)
		}
		var results []ReadbackResult
		sc := buildTransparentStressScene(1, 32, 32)
		for i := range 3 {
			if _, err := q.Enqueue(sc, nil, uint64(i+1), func(r ReadbackResult) {
				results = append(results, r)
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Cancel middle entry before epoch mismatch; canceled outcome must be preserved.
		q.Cancel(2)
		// Simulate device generation change (old epoch retired).
		rec.epoch.Store(2)
		if _, err := q.Enqueue(sc, nil, 4, nil); err == nil {
			t.Fatal("Enqueue after epoch change unexpectedly succeeded")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("Enqueue after epoch change stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		if n := q.Poll(); n != 3 {
			t.Fatalf("Poll after epoch change = %d, want 3", n)
		}
		if len(results) != 3 ||
			results[0].Outcome != ReadbackFailed ||
			results[1].Outcome != ReadbackCanceled ||
			results[2].Outcome != ReadbackFailed {
			t.Fatalf("epoch change results = %+v", results)
		}
		if st, ok := webgpu.StageOf(results[0].Err); !ok || st != webgpu.StageDeviceLost {
			t.Fatalf("results[0].Err stage = (%v, %v), want StageDeviceLost", st, ok)
		}
		q.Close()
		c.Close()
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources after epoch mismatch: %+v", snap)
		}
	})

	t.Run("device_lost_and_context_close_auto_drains_queues", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = false
		rec.waitIdleAdvances = false
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}

		// Also cover NewReadbackQueue failure on faulted / lost / closed contexts.
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
		if err != nil {
			t.Fatal(err)
		}
		var results []ReadbackResult
		sc := buildTransparentStressScene(1, 24, 24)
		for i := range 2 {
			if _, err := q.Enqueue(sc, nil, uint64(i+1), func(r ReadbackResult) {
				results = append(results, r)
			}); err != nil {
				t.Fatal(err)
			}
		}
		// Non-advancing WaitIdle in Drain must return safely without hanging.
		if n := q.Drain(); n != 0 {
			t.Fatalf("Drain with stalled mock = %d, want 0", n)
		}

		// Losing the device drains all pending requests with StageDeviceLost.
		rec.LoseDevice()
		if _, err := c.NewReadbackQueue(ReadbackOptions{}); err == nil {
			t.Fatal("NewReadbackQueue succeeded on lost device")
		}
		if n := q.Drain(); n != 2 {
			t.Fatalf("Drain after LoseDevice = %d, want 2", n)
		}
		for i, r := range results {
			if st, ok := webgpu.StageOf(r.Err); !ok || st != webgpu.StageDeviceLost {
				t.Fatalf("result[%d] err=%v stage=(%v,%v), want StageDeviceLost", i, r.Err, st, ok)
			}
		}
		q.Close()
		c.Close()
		if _, err := c.NewReadbackQueue(ReadbackOptions{}); !errors.Is(err, ErrClosed) {
			t.Fatalf("NewReadbackQueue on closed Context = %v, want ErrClosed", err)
		}
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources: %+v", snap)
		}

		// Closing Context directly while requests remain in-flight closes and drains all attached queues.
		rec2 := newAsyncRecordDevice(3)
		rec2.autoComplete = false
		wrapped2 := newCountingTrackedDevice(rec2)
		c2, err := newContext(wrapped2, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q2, err := c2.NewReadbackQueue(ReadbackOptions{Capacity: 3})
		if err != nil {
			t.Fatal(err)
		}
		var closeDelivered []ReadbackResult
		for i := range 2 {
			if _, err := q2.Enqueue(sc, nil, uint64(i+1), func(r ReadbackResult) {
				closeDelivered = append(closeDelivered, r)
			}); err != nil {
				t.Fatal(err)
			}
		}
		c2.Close()
		if !q2.Closed() || len(closeDelivered) != 2 ||
			!errors.Is(closeDelivered[0].Err, ErrClosed) || !errors.Is(closeDelivered[1].Err, ErrClosed) {
			t.Fatalf("Context.Close auto-drain = closed=%v results=%+v", q2.Closed(), closeDelivered)
		}
		if snap := wrapped2.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources on Context.Close: %+v", snap)
		}
	})
}

func TestReadbackReentrantCallbackSafety(t *testing.T) {
	t.Run("reentrant_close_before_recording_is_non_recursive_fifo", func(t *testing.T) {
		for _, mode := range []string{"poll", "drain"} {
			t.Run(mode, func(t *testing.T) {
				rec := newAsyncRecordDevice(4)
				rec.autoComplete = true
				wrapped := newCountingTrackedDevice(rec)
				c, err := newContext(wrapped, nil, NewAbandonedQuota())
				if err != nil {
					t.Fatal(err)
				}
				q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
				if err != nil {
					t.Fatal(err)
				}

				var order []uint64
				var outcomes []ReadbackOutcome
				inCallback := false
				sc := buildTransparentStressScene(1, 24, 24)
				sharedDone := func(r ReadbackResult) {
					if inCallback {
						t.Errorf("recursive reentrant delivery detected on seq %d", r.Sequence)
					}
					inCallback = true
					defer func() { inCallback = false }()

					if r.Sequence == 1 {
						// Nested Poll and Drain must be no-ops to preserve FIFO ordering.
						if q.Poll() != 0 || q.Drain() != 0 {
							t.Error("nested Poll/Drain unexpectedly delivered reentrantly")
						}
						// Enqueue a 4th item during delivery before calling Close.
						if _, err := q.Enqueue(sc, nil, 4, nil); err != nil {
							t.Errorf("reentrant Enqueue: %v", err)
						}
						// Close BEFORE recording seq 1: remaining items must run non-recursively
						// after this callback returns so order stays strictly [1 2 3].
						q.Close()
					}
					order = append(order, r.Sequence)
					outcomes = append(outcomes, r.Outcome)
				}

				for i := 1; i <= 3; i++ {
					if _, err := q.Enqueue(sc, nil, uint64(i), sharedDone); err != nil {
						t.Fatalf("Enqueue %d: %v", i, err)
					}
				}

				var delivered int
				if mode == "poll" {
					delivered = q.Poll()
				} else {
					delivered = q.Drain()
				}
				if delivered != 4 {
					t.Fatalf("%s delivered = %d, want 4", mode, delivered)
				}
				wantOrder := []uint64{1, 2, 3}
				if len(order) != len(wantOrder) {
					t.Fatalf("order = %v, want %v", order, wantOrder)
				}
				for i := range wantOrder {
					if order[i] != wantOrder[i] {
						t.Fatalf("order = %v, want %v", order, wantOrder)
					}
				}
				if outcomes[0] != ReadbackCompleted || outcomes[1] != ReadbackCompleted || outcomes[2] != ReadbackCompleted {
					t.Fatalf("outcomes = %v, want all completed for already-ready items 1..3", outcomes)
				}
				c.Close()
				if len(rec.Violations) > 0 {
					t.Fatalf("violations: %v", rec.Violations)
				}
				if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
					t.Fatalf("leaked resources after reentrant Close: %+v", snap)
				}
			})
		}
	})

	t.Run("reentrant_context_close_with_pending_failures_and_panic_recovery", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = false
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
		if err != nil {
			t.Fatal(err)
		}

		var order []uint64
		var outcomes []ReadbackOutcome
		var errs []error
		inCallback := false
		sc := buildTransparentStressScene(1, 24, 24)
		sharedDone := func(r ReadbackResult) {
			if inCallback {
				t.Errorf("recursive delivery during Context.Close on seq %d", r.Sequence)
			}
			inCallback = true
			defer func() { inCallback = false }()
			if r.Sequence == 1 {
				// Close the entire Context BEFORE recording seq 1.
				c.Close()
			}
			order = append(order, r.Sequence)
			outcomes = append(outcomes, r.Outcome)
			errs = append(errs, r.Err)
		}

		for i := 1; i <= 3; i++ {
			if _, err := q.Enqueue(sc, nil, uint64(i), sharedDone); err != nil {
				t.Fatalf("Enqueue %d: %v", i, err)
			}
		}
		// Only seq 1 is completed; seq 2 and 3 remain in-flight and must fail with ErrClosed.
		rec.CompleteUpTo(1)
		if n := q.Drain(); n != 3 {
			t.Fatalf("Drain delivered = %d, want 3", n)
		}
		if len(order) != 3 || order[0] != 1 || order[1] != 2 || order[2] != 3 {
			t.Fatalf("order = %v, want [1 2 3]", order)
		}
		if outcomes[0] != ReadbackCompleted || outcomes[1] != ReadbackFailed || outcomes[2] != ReadbackFailed {
			t.Fatalf("outcomes = %v, want [completed failed failed]", outcomes)
		}
		if !errors.Is(errs[1], ErrClosed) || !errors.Is(errs[2], ErrClosed) {
			t.Fatalf("errs = %v, want ErrClosed for seq 2 and 3", errs)
		}
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources after reentrant Context.Close: %+v", snap)
		}

		// Callback panic must reset delivering so defer q.Close() still drains remaining items.
		rec2 := newAsyncRecordDevice(2)
		rec2.autoComplete = true
		c2, err := newContext(rec2, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q2, err := c2.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		seq2Delivered := false
		if _, err := q2.Enqueue(sc, nil, 1, func(ReadbackResult) {
			panic("boom")
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := q2.Enqueue(sc, nil, 2, func(ReadbackResult) {
			seq2Delivered = true
		}); err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() {
				if r := recover(); r == nil {
					t.Error("expected panic from seq 1 callback")
				}
			}()
			defer q2.Close()
			q2.Poll()
		}()
		if !seq2Delivered {
			t.Fatal("defer q2.Close() failed to deliver seq 2 after callback panic")
		}
		c2.Close()
	})
}

func TestReadbackZeroOverheadWhenDisabled(t *testing.T) {
	base := webgputest.New()
	base.Strict = true
	base.DiscardCalls = true
	dev := &multiSlotZeroAllocDevice{maxInFlight: 3}
	dev.Device = base
	c, err := NewContext(dev)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		c.Close()
		if len(base.Violations) > 0 {
			t.Fatalf("violations: %v", base.Violations)
		}
	}()

	sc, f := buildMotionLikeScene(true)
	view := webgpu.TextureView(1)
	draw := func() {
		if err := c.prepare(sc, f, sc.Width, sc.Height, webgpu.TextureFormatRGBA8Unorm, webgpu.SurfaceColorSpaceSRGB); err != nil {
			t.Fatal(err)
		}
		enc := c.draw.CreateCommandEncoder()
		if err := c.encode(enc, view, webgpu.TextureFormatRGBA8Unorm, sc.Width, sc.Height, sc); err != nil {
			t.Fatal(err)
		}
		if err := c.submit(enc); err != nil {
			t.Fatal(err)
		}
		c.draw.ReleaseCommandEncoder(enc)
	}
	for range 6 {
		draw()
	}
	if allocs := testing.AllocsPerRun(50, draw); allocs != 0 {
		t.Fatalf("regular non-readback frame allocs/op = %.1f, want 0", allocs)
	}
	// Creating and closing a ReadbackQueue leaves zero residual overhead on regular frames.
	q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	q.Close()
	if allocs := testing.AllocsPerRun(50, draw); allocs != 0 {
		t.Fatalf("regular frame allocs/op after ReadbackQueue.Close = %.1f, want 0", allocs)
	}
}

type zeroHandleDevice struct {
	*webgputest.Device
	failMethod string
	armed      bool
}

func (d *zeroHandleDevice) CreateTexture(desc webgpu.TextureDescriptor) webgpu.Texture {
	if d.armed && d.failMethod == "CreateTexture" {
		return 0
	}
	return d.Device.CreateTexture(desc)
}

func (d *zeroHandleDevice) CreateTextureView(tex webgpu.Texture) webgpu.TextureView {
	if d.armed && d.failMethod == "CreateTextureView" {
		return 0
	}
	return d.Device.CreateTextureView(tex)
}

func (d *zeroHandleDevice) CreateBuffer(desc webgpu.BufferDescriptor) webgpu.Buffer {
	if d.armed && d.failMethod == "CreateBuffer" {
		return 0
	}
	return d.Device.CreateBuffer(desc)
}

func (d *zeroHandleDevice) CreateCommandEncoder() webgpu.CommandEncoder {
	if d.armed && d.failMethod == "CreateCommandEncoder" {
		return 0
	}
	return d.Device.CreateCommandEncoder()
}

func TestReadbackZeroEpochFallbackAndSyncShortBuffer(t *testing.T) {
	// Zero Epoch() normalizes to 1.
	rec := newAsyncRecordDevice(2)
	rec.epoch.Store(0)
	c, err := newContext(rec, nil, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	q, err := c.NewReadbackQueue(ReadbackOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if q.DeviceEpoch() != 1 {
		t.Fatalf("zero Epoch normalized to %d, want 1", q.DeviceEpoch())
	}
	q.Close()
	c.Close()

	// Synchronous RenderImage also guards against short MapRead slices.
	c2, d2 := recordingContext(t)
	c2.setDeviceForTest(shortMapReadDevice{Device: d2})
	if _, err := c2.RenderImage(buildTransparentStressScene(1, 16, 16), nil); err == nil {
		t.Fatal("RenderImage succeeded with short readback buffer")
	} else if _, ok := webgpu.StageOf(err); !ok {
		t.Fatalf("short RenderImage error missing GPU stage: %v", err)
	}
	c2.setDeviceForTest(d2)

	// DeviceLost before NewReadbackQueue without Fault() still returns StageDeviceLost.
	lostOnly := &lostOnlyDevice{Device: webgputest.New()}
	c3, err := NewContext(lostOnly)
	if err != nil {
		t.Fatal(err)
	}
	lostOnly.lost = true
	if _, err := c3.NewReadbackQueue(ReadbackOptions{}); err == nil {
		t.Fatal("NewReadbackQueue succeeded on lostOnlyDevice")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDeviceLost {
		t.Fatalf("stage = (%v, %v), want StageDeviceLost", st, ok)
	}
	lostOnly.lost = false
	c3.Close()
}

type shortMapReadDevice struct {
	webgpu.Device
}

func (d shortMapReadDevice) MapRead(_ webgpu.Buffer, _, _ uint64, done func([]byte, error)) {
	done(make([]byte, 4), nil)
}

type lostOnlyDevice struct {
	*webgputest.Device
	lost bool
}

func (d *lostOnlyDevice) DeviceLost() bool {
	if d.lost {
		return true
	}
	return d.Device.DeviceLost()
}

func TestReadbackContextFaultedPrepareAndCloseBalance(t *testing.T) {
	// Verify prepare failure with an active device fault returns a GPU-staged error.
	rec := newAsyncRecordDevice(2)
	rec.autoComplete = true
	c, err := newContext(rec, nil, NewAbandonedQuota())
	if err != nil {
		t.Fatal(err)
	}
	q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
	if err != nil {
		t.Fatal(err)
	}
	// Inject fault during pipeline creation in prepare (first frame creates shader/layouts).
	rec.FailCreation = rec.Creations + 1
	if _, err := q.Enqueue(buildTransparentStressScene(1, 32, 32), nil, 1, nil); err == nil {
		t.Fatal("expected prepare creation failure")
	} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
		t.Fatalf("prepare fault stage = (%v, %v), want StageDevice", st, ok)
	}
	q.Close()
	c.Close()
	if len(rec.Violations) > 0 {
		t.Fatalf("violations: %v", rec.Violations)
	}
}

type postMapFaultDevice struct {
	*webgputest.Device
	faultAfterMap error
}

func (d *postMapFaultDevice) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	d.Device.MapRead(buffer, offset, size, done)
	if d.faultAfterMap != nil {
		d.InjectFault(d.faultAfterMap)
		d.faultAfterMap = nil
	}
}

func TestReadbackAdditionalEdgePaths(t *testing.T) {
	t.Run("multiple_queues_on_shared_context_and_encode_failure", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		dev := &zeroHandleDevice{Device: base, failMethod: "BeginRenderPass"}
		c, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.RenderImage(buildTransparentStressScene(1, 16, 16), nil); err != nil {
			t.Fatal(err)
		}
		q1, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		q2, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		// Close q2 before q1 to exercise non-first removal in unregisterReadback.
		q2.Close()

		// Prepare returning a scene content error (healthy device) propagates without GPU stage.
		var badImgScene scene.Scene
		badImgScene.Reset(32, 32, black)
		badImgScene.AddImage(scene.Image{
			Bounds:  scene.Rect{W: 16, H: 16},
			Src:     image.NewRGBA(image.Rect(0, 0, maxSourceImageDim+1, 1)),
			Key:     99,
			Opacity: 1,
		})
		if _, err := q1.Enqueue(&badImgScene, nil, 1, nil); !errors.Is(err, ErrSceneContent) {
			t.Fatalf("oversized image prepare error = %v, want ErrSceneContent", err)
		}

		// Encode failure (BeginRenderPass returns 0) fails cleanly with StageDevice and zero leak.
		dev.armed = true
		if _, err := q1.Enqueue(buildTransparentStressScene(2, 16, 16), nil, 2, nil); err == nil {
			t.Fatal("expected encode failure when BeginRenderPass returns 0")
		} else if st, ok := webgpu.StageOf(err); !ok || st != webgpu.StageDevice {
			t.Fatalf("encode failure stage = (%v, %v), want StageDevice", st, ok)
		}
		dev.armed = false

		q1.Close()
		c.Close()
		if len(base.Violations) > 0 {
			t.Fatalf("violations: %v", base.Violations)
		}
	})

	t.Run("post_map_fault_and_closed_late_deferred_map_callback", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		dev := &postMapFaultDevice{Device: base}
		c, err := NewContext(dev)
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		var res ReadbackResult
		dev.faultAfterMap = errors.New("unmap fault")
		if _, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			res = r
		}); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 1 || res.Outcome != ReadbackFailed || res.Image != nil {
			t.Fatalf("post-map fault Poll = %d, res = %+v, want ReadbackFailed", n, res)
		}
		q.Close()
		c.Close()
		if len(base.Violations) > 0 {
			t.Fatalf("violations: %v", base.Violations)
		}

		// Deferred MapRead callback arriving after Close is ignored safely.
		base2 := webgputest.New()
		base2.Strict = true
		base2.DeferredReads = true
		c2, err := NewContext(base2)
		if err != nil {
			t.Fatal(err)
		}
		q2, err := c2.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		var calls int
		if _, err := q2.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			calls++
		}); err != nil {
			t.Fatal(err)
		}
		if n := q2.Poll(); n != 0 {
			t.Fatalf("Poll starting deferred map = %d, want 0", n)
		}
		q2.Close()
		// Firing Flush after Close triggers handleMapComplete on a closed queue; must be ignored.
		base2.Flush()
		if calls != 1 {
			t.Fatalf("callback count after Close + late Flush = %d, want 1", calls)
		}
		c2.Close()
		if len(base2.Violations) > 0 {
			t.Fatalf("violations: %v", base2.Violations)
		}

		// Close triggered synchronously during MapRead before returning to stepHead.
		base3 := webgputest.New()
		base3.Strict = true
		var q3 *ReadbackQueue
		closeInMap := &closeDuringMapDevice{
			Device: base3,
			onMap:  func() { q3.Close() },
		}
		c3, err := NewContext(closeInMap)
		if err != nil {
			t.Fatal(err)
		}
		q3, err = c3.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		var c3Calls int
		if _, err := q3.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(ReadbackResult) {
			c3Calls++
		}); err != nil {
			t.Fatal(err)
		}
		q3.Poll()
		if c3Calls != 1 || !q3.Closed() {
			t.Fatalf("close-during-map: calls=%d closed=%v", c3Calls, q3.Closed())
		}
		c3.Close()
		if len(base3.Violations) > 0 {
			t.Fatalf("violations: %v", base3.Violations)
		}
	})
}

func (d *zeroHandleDevice) BeginRenderPass(encoder webgpu.CommandEncoder, pass webgpu.RenderPassDescriptor) webgpu.RenderPassEncoder {
	if d.armed && d.failMethod == "BeginRenderPass" {
		return 0
	}
	return d.Device.BeginRenderPass(encoder, pass)
}

func (d *zeroHandleDevice) Finish(encoder webgpu.CommandEncoder) webgpu.CommandBuffer {
	if d.armed && d.failMethod == "Finish" {
		return 0
	}
	return d.Device.Finish(encoder)
}

type closeDuringMapDevice struct {
	*webgputest.Device
	onMap func()
}

func (d *closeDuringMapDevice) MapRead(buffer webgpu.Buffer, offset, size uint64, done func([]byte, error)) {
	d.Device.MapRead(buffer, offset, size, func(data []byte, err error) {
		if d.onMap != nil {
			fn := d.onMap
			d.onMap = nil
			fn()
		}
		done(data, err)
	})
}

func TestReadbackDeferredMapFailureEpochAndLostOnly(t *testing.T) {
	t.Run("epoch_change_before_late_deferred_flush", func(t *testing.T) {
		rec := newAsyncRecordDevice(2)
		rec.DeferredReads = true
		rec.autoComplete = true
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}

		var got ReadbackResult
		if _, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			got = r
		}); err != nil {
			t.Fatal(err)
		}
		// Start deferred MapRead -> slot enters readbackMapping.
		if n := q.Poll(); n != 0 {
			t.Fatalf("Poll starting deferred map = %d, want 0", n)
		}
		// Epoch advances before Flush delivers a stale success (data != nil, err == nil).
		rec.epoch.Store(2)
		rec.Flush()
		if n := q.Poll(); n != 1 {
			t.Fatalf("Poll after epoch change + Flush = %d, want 1", n)
		}
		if st, ok := webgpu.StageOf(got.Err); got.Outcome != ReadbackFailed || !ok || st != webgpu.StageDeviceLost || got.Image != nil || !got.MappedAt.IsZero() {
			t.Fatalf("got = %+v (stage=%v,%v), want ReadbackFailed(StageDeviceLost) with nil Image and zero MappedAt", got, st, ok)
		}
		q.Close()
		c.Close()
		if len(rec.Violations) > 0 {
			t.Fatalf("violations: %v", rec.Violations)
		}
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources: %+v", snap)
		}
	})

	t.Run("lost_only_device_without_fault_before_late_deferred_flush", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		base.DeferredReads = true
		lostDev := &lostOnlyDevice{Device: base}
		wrapped := &countingRenderDevice{RenderDevice: lostDev}
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}

		var got ReadbackResult
		if _, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			got = r
		}); err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 0 {
			t.Fatalf("Poll starting deferred map = %d, want 0", n)
		}
		// DeviceLost becomes true while Fault() stays nil; Flush still returns (data, nil).
		lostDev.lost = true
		if lostDev.Fault() != nil {
			t.Fatalf("expected nil Fault on lostOnlyDevice, got %v", lostDev.Fault())
		}
		base.Flush()
		if n := q.Poll(); n != 1 {
			t.Fatalf("Poll after lostOnlyDevice + Flush = %d, want 1", n)
		}
		if st, ok := webgpu.StageOf(got.Err); got.Outcome != ReadbackFailed || !ok || st != webgpu.StageDeviceLost || got.Image != nil || !got.MappedAt.IsZero() {
			t.Fatalf("got = %+v (stage=%v,%v), want ReadbackFailed(StageDeviceLost) with nil Image and zero MappedAt", got, st, ok)
		}
		lostDev.lost = false
		q.Close()
		c.Close()
		if len(base.Violations) > 0 {
			t.Fatalf("violations: %v", base.Violations)
		}
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources: %+v", snap)
		}
	})
}

func TestReadbackNowHookReentrancy(t *testing.T) {
	for _, action := range []string{"cancel", "close", "lose"} {
		t.Run("now_hook_"+action, func(t *testing.T) {
			rec := newAsyncRecordDevice(2)
			rec.autoComplete = true
			wrapped := newCountingTrackedDevice(rec)
			c, err := newContext(wrapped, nil, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			var q *ReadbackQueue
			var seq uint64
			fired := false
			q, err = c.NewReadbackQueue(ReadbackOptions{
				Capacity: 2,
				Now: func() time.Time {
					if !fired && seq != 0 {
						fired = true
						switch action {
						case "cancel":
							q.Cancel(seq)
						case "close":
							q.Close()
						case "lose":
							rec.LoseDevice()
						}
					}
					return time.Unix(1700000000, 0)
				},
			})
			if err != nil {
				t.Fatal(err)
			}

			var got ReadbackResult
			var calls int
			seq, err = q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
				calls++
				got = r
			})
			if err != nil {
				t.Fatal(err)
			}
			q.Poll()
			if calls != 1 {
				t.Fatalf("calls = %d, want 1", calls)
			}
			if got.Image != nil || !got.MappedAt.IsZero() {
				t.Fatalf("Now() hook %s leaked image or MappedAt: %+v", action, got)
			}
			switch action {
			case "cancel":
				if got.Outcome != ReadbackCanceled || !errors.Is(got.Err, ErrReadbackCanceled) {
					t.Fatalf("cancel hook got = %+v", got)
				}
			case "close":
				if got.Outcome != ReadbackFailed || !errors.Is(got.Err, ErrClosed) {
					t.Fatalf("close hook got = %+v", got)
				}
			case "lose":
				if st, ok := webgpu.StageOf(got.Err); got.Outcome != ReadbackFailed || !ok || st != webgpu.StageDeviceLost {
					t.Fatalf("lose hook got = %+v (stage=%v,%v)", got, st, ok)
				}
			}
			q.Close()
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
			if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
				t.Fatalf("leaked resources after Now() hook %s: %+v", action, snap)
			}
		})
	}
}

func TestReadbackCancelAllPhasesConsistency(t *testing.T) {
	t.Run("cancel_slots_readbackReady_before_poll", func(t *testing.T) {
		base := webgputest.New()
		base.Strict = true
		base.DeferredReads = true
		wrapped := &countingRenderDevice{RenderDevice: base}
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		var got ReadbackResult
		seq, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			got = r
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 0 {
			t.Fatalf("Poll starting deferred map = %d, want 0", n)
		}
		// Flush moves head slot to readbackReady without retiring or delivering it yet.
		base.Flush()
		if !q.Cancel(seq) {
			t.Fatal("Cancel on slots[readbackReady] = false, want true")
		}
		if q.Cancel(seq) {
			t.Fatal("second Cancel on slots[readbackCanceled] = true, want false")
		}
		if n := q.Poll(); n != 1 {
			t.Fatalf("Poll after canceling slots[readbackReady] = %d, want 1", n)
		}
		if got.Outcome != ReadbackCanceled || !errors.Is(got.Err, ErrReadbackCanceled) || got.Image != nil || !got.MappedAt.IsZero() {
			t.Fatalf("got = %+v, want ReadbackCanceled with nil Image and zero MappedAt", got)
		}
		q.Close()
		c.Close()
		if len(base.Violations) > 0 {
			t.Fatalf("violations: %v", base.Violations)
		}
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources: %+v", snap)
		}
	})

	t.Run("cancel_ready_queue_entry_during_callback_preserves_fifo", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = true
		c, err := newContext(rec, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 4})
		if err != nil {
			t.Fatal(err)
		}

		var seq2 uint64
		var results []ReadbackResult
		sc := buildTransparentStressScene(1, 16, 16)
		if _, err := q.Enqueue(sc, nil, 1, func(r ReadbackResult) {
			results = append(results, r)
			if !q.Cancel(seq2) {
				t.Error("Cancel(seq2) in q.ready returned false, want true")
			}
			// Second Cancel on already-canceled q.ready entry returns false.
			if q.Cancel(seq2) {
				t.Error("duplicate Cancel(seq2) in q.ready returned true, want false")
			}
		}); err != nil {
			t.Fatal(err)
		}
		seq2, err = q.Enqueue(sc, nil, 2, func(r ReadbackResult) {
			results = append(results, r)
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.Enqueue(sc, nil, 3, func(r ReadbackResult) {
			results = append(results, r)
		}); err != nil {
			t.Fatal(err)
		}

		if n := q.Poll(); n != 3 {
			t.Fatalf("Poll = %d, want 3", n)
		}
		if len(results) != 3 ||
			results[0].Sequence != 1 || results[0].Outcome != ReadbackCompleted ||
			results[1].Sequence != 2 || results[1].Outcome != ReadbackCanceled || results[1].Image != nil || !results[1].MappedAt.IsZero() || !errors.Is(results[1].Err, ErrReadbackCanceled) ||
			results[2].Sequence != 3 || results[2].Outcome != ReadbackCompleted {
			t.Fatalf("results = %+v", results)
		}
		q.Close()
		c.Close()
	})

	t.Run("cancel_preserves_prior_ReadbackFailed_in_slots_and_ready", func(t *testing.T) {
		// 1) slots[readbackFailed] after deferred Flush error.
		base := webgputest.New()
		base.Strict = true
		base.DeferredReads = true
		c, err := NewContext(base)
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		var slotFailRes ReadbackResult
		seq, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			slotFailRes = r
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := q.Poll(); n != 0 {
			t.Fatalf("Poll starting deferred map = %d, want 0", n)
		}
		faultCause := errors.New("deferred map fault")
		base.InjectFault(faultCause)
		base.Flush() // moves slot to readbackFailed
		if q.Cancel(seq) {
			t.Fatal("Cancel on slots[readbackFailed] = true, want false")
		}
		if n := q.Poll(); n != 1 || slotFailRes.Outcome != ReadbackFailed || !errors.Is(slotFailRes.Err, faultCause) {
			t.Fatalf("slots[readbackFailed] Poll=%d res=%+v, want faultCause preserved", n, slotFailRes)
		}
		q.Close()
		c.Close()

		// 2) q.ready[ReadbackFailed] when seq1 callback tries to cancel already-failed seq2.
		rec := newAsyncRecordDevice(3)
		rec.autoComplete = true
		c2, err := newContext(rec, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q2, err := c2.NewReadbackQueue(ReadbackOptions{Capacity: 3})
		if err != nil {
			t.Fatal(err)
		}
		var seq2 uint64
		var seq2Res ReadbackResult
		sc := buildTransparentStressScene(1, 16, 16)
		mapErr := errors.New("seq2 map error")
		var mapCalls int
		rec.onBeforeMapRead = func(webgpu.Buffer) {
			mapCalls++
			if mapCalls == 2 {
				rec.nextMapErr = mapErr
			}
		}
		if _, err := q2.Enqueue(sc, nil, 1, func(ReadbackResult) {
			if q2.Cancel(seq2) {
				t.Error("Cancel on q.ready[ReadbackFailed] returned true, want false")
			}
		}); err != nil {
			t.Fatal(err)
		}
		seq2, err = q2.Enqueue(sc, nil, 2, func(r ReadbackResult) {
			seq2Res = r
		})
		if err != nil {
			t.Fatal(err)
		}
		if n := q2.Poll(); n != 2 || seq2Res.Outcome != ReadbackFailed || !errors.Is(seq2Res.Err, mapErr) {
			t.Fatalf("q.ready[ReadbackFailed] Poll=%d res=%+v, want mapErr preserved", n, seq2Res)
		}
		q2.Close()
		c2.Close()
	})
}

func TestReadbackContextFanOutAndReverseCloseOrder(t *testing.T) {
	for _, queueCount := range []int{defaultReadbackInlineCap, defaultReadbackInlineCap + 1} {
		t.Run("fanout_queues", func(t *testing.T) {
			rec := newAsyncRecordDevice(4)
			rec.autoComplete = false
			wrapped := newCountingTrackedDevice(rec)
			c, err := newContext(wrapped, nil, NewAbandonedQuota())
			if err != nil {
				t.Fatal(err)
			}
			if c.ReadbackWakeup() == nil {
				t.Fatal("Context.ReadbackWakeup() = nil, want non-nil")
			}
			queues := make([]*ReadbackQueue, queueCount)
			delivered := make([]int, queueCount)
			sc := buildTransparentStressScene(1, 24, 24)
			for i := range queueCount {
				q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
				if err != nil {
					t.Fatal(err)
				}
				if !q.AsyncPolling() {
					t.Fatalf("queue %d AsyncPolling = false, want true", i)
				}
				queues[i] = q
				idx := i
				if _, err := q.Enqueue(sc, nil, uint64(i+1), func(r ReadbackResult) {
					if r.Outcome != ReadbackCompleted {
						t.Errorf("queue %d outcome = %v, want completed", idx, r.Outcome)
					}
					delivered[idx]++
				}); err != nil {
					t.Fatal(err)
				}
			}

			if n := c.PollReadbacks(); n != 0 {
				t.Fatalf("PollReadbacks before completion = %d, want 0", n)
			}
			rec.CompleteAll()
			select {
			case <-c.ReadbackWakeup():
			default:
				t.Fatal("expected signal on Context.ReadbackWakeup()")
			}
			if n := c.PollReadbacks(); n != queueCount {
				t.Fatalf("PollReadbacks(%d queues) = %d, want %d", queueCount, n, queueCount)
			}
			for i, d := range delivered {
				if d != 1 {
					t.Fatalf("queue %d delivered = %d, want 1", i, d)
				}
			}
			for _, q := range queues {
				q.Close()
			}
			c.Close()
			if len(rec.Violations) > 0 {
				t.Fatalf("violations: %v", rec.Violations)
			}
			if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
				t.Fatalf("leaked resources: %+v", snap)
			}
		})
	}

	t.Run("poll_readbacks_callback_mutates_queue_list_and_context_close", func(t *testing.T) {
		rec := newAsyncRecordDevice(4)
		rec.autoComplete = true
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q0, _ := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		q1, _ := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		q2, _ := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		var qAdded *ReadbackQueue
		var hits [3]int
		sc := buildTransparentStressScene(1, 16, 16)

		// q0 closes itself and q1, and registers a new queue qAdded during PollReadbacks.
		if _, err := q0.Enqueue(sc, nil, 1, func(ReadbackResult) {
			hits[0]++
			q0.Close()
			q1.Close()
			qAdded, err = c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
			if err != nil {
				t.Errorf("NewReadbackQueue during PollReadbacks: %v", err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := q1.Enqueue(sc, nil, 2, func(r ReadbackResult) {
			hits[1]++
			if !errors.Is(r.Err, ErrClosed) {
				t.Errorf("q1 closed by q0 callback got err=%v, want ErrClosed", r.Err)
			}
		}); err != nil {
			t.Fatal(err)
		}
		// q2 was at the tail and gets swapped into index 0/1 when q0/q1 unregister;
		// snapshot iteration must still poll q2 without skipping it.
		if _, err := q2.Enqueue(sc, nil, 3, func(r ReadbackResult) {
			hits[2]++
			if r.Outcome != ReadbackCompleted {
				t.Errorf("q2 outcome = %v, want completed", r.Outcome)
			}
		}); err != nil {
			t.Fatal(err)
		}

		// q0 delivers 1, q1 was already closed & drained inside q0's callback (so q1.Poll()=0), q2 delivers 1 -> total 2.
		if n := c.PollReadbacks(); n != 2 {
			t.Fatalf("PollReadbacks with mutations = %d, want 2", n)
		}
		if hits != [3]int{1, 1, 1} || qAdded == nil {
			t.Fatalf("hits=%v qAdded=%v, want [1 1 1] and non-nil qAdded", hits, qAdded)
		}
		// Also cover c.closed break inside PollReadbacks loop.
		q3, _ := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if _, err := qAdded.Enqueue(sc, nil, 4, func(ReadbackResult) {
			c.Close()
		}); err != nil {
			t.Fatal(err)
		}
		q3Closed := false
		if _, err := q3.Enqueue(sc, nil, 5, func(r ReadbackResult) {
			q3Closed = errors.Is(r.Err, ErrClosed)
		}); err != nil {
			t.Fatal(err)
		}
		c.PollReadbacks()
		if !q3Closed || !qAdded.Closed() || !q3.Closed() {
			t.Fatalf("Context.Close inside PollReadbacks: q3Closed=%v qAdded.Closed=%v q3.Closed=%v", q3Closed, qAdded.Closed(), q3.Closed())
		}
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources: %+v", snap)
		}
	})

	t.Run("reverse_close_order_and_sync_device_accessors", func(t *testing.T) {
		// Nil Context and plain non-tracking device accessors.
		var nilCtx *Context
		if nilCtx.ReadbackWakeup() != nil || nilCtx.PollReadbacks() != 0 {
			t.Fatal("nil Context ReadbackWakeup/PollReadbacks returned non-zero")
		}
		cSync, _ := recordingContext(t)
		if cSync.ReadbackWakeup() != nil || cSync.PollReadbacks() != 0 {
			t.Fatal("plain Context ReadbackWakeup/PollReadbacks returned non-zero")
		}
		qSync, err := cSync.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		if qSync.AsyncPolling() {
			t.Fatal("plain device AsyncPolling = true, want false")
		}
		var nilQ *ReadbackQueue
		if nilQ.AsyncPolling() {
			t.Fatal("nil ReadbackQueue AsyncPolling = true, want false")
		}

		// Close Context first, then invoke every method on the attached ReadbackQueue and Context.
		rec := newAsyncRecordDevice(2)
		wrapped := newCountingTrackedDevice(rec)
		c, err := newContext(wrapped, nil, NewAbandonedQuota())
		if err != nil {
			t.Fatal(err)
		}
		q, err := c.NewReadbackQueue(ReadbackOptions{Capacity: 2})
		if err != nil {
			t.Fatal(err)
		}
		var closeErr error
		if _, err := q.Enqueue(buildTransparentStressScene(1, 16, 16), nil, 1, func(r ReadbackResult) {
			closeErr = r.Err
		}); err != nil {
			t.Fatal(err)
		}
		c.Close()

		if !errors.Is(closeErr, ErrClosed) {
			t.Fatalf("in-flight callback on Context.Close err = %v, want ErrClosed", closeErr)
		}
		if c.ReadbackWakeup() != nil || c.PollReadbacks() != 0 {
			t.Fatal("closed Context ReadbackWakeup/PollReadbacks returned non-zero")
		}
		if !q.Closed() || q.AsyncPolling() || q.Wakeup() != nil || q.Pending() != 0 || q.PooledTargets() != 0 {
			t.Fatalf("post-Context.Close queue state invalid: closed=%v async=%v wake=%v pending=%d pooled=%d",
				q.Closed(), q.AsyncPolling(), q.Wakeup(), q.Pending(), q.PooledTargets())
		}
		if seq, err := q.Enqueue(buildTransparentStressScene(2, 16, 16), nil, 2, nil); !errors.Is(err, ErrClosed) || seq != 0 {
			t.Fatalf("post-Context.Close Enqueue = (%d, %v), want (0, ErrClosed)", seq, err)
		}
		if q.Cancel(1) || q.Poll() != 0 || q.Drain() != 0 {
			t.Fatal("post-Context.Close Cancel/Poll/Drain returned non-zero")
		}
		q.TrimPool()
		q.Close()
		qSync.Close()
		if snap := wrapped.balance.snapshot(); snap.liveBuffers != 0 || snap.liveTextures != 0 || snap.liveTextureViews != 0 {
			t.Fatalf("leaked resources after reverse close: %+v", snap)
		}
	})
}
