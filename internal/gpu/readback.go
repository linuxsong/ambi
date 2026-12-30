package gpu

import (
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/scene"
)

var (
	// ErrReadbackQueueFull is returned by ReadbackQueue.Enqueue when the queue
	// already holds Capacity in-flight requests.
	ErrReadbackQueueFull = errors.New("gpu: readback queue full")

	// ErrReadbackCanceled is delivered to an accepted readback request's callback
	// when the request is canceled before delivery.
	ErrReadbackCanceled = errors.New("gpu: readback canceled")
)

const (
	defaultReadbackCapacity  = 4
	maxReadbackCapacity      = 64
	defaultReadbackInlineCap = 4
	defaultReadbackPoolLimit = 4
)

// ReadbackOutcome classifies the terminal state of an accepted readback request.
type ReadbackOutcome uint8

const (
	// ReadbackCompleted indicates pixels were copied into an independent RGBA image.
	ReadbackCompleted ReadbackOutcome = iota + 1
	// ReadbackCanceled indicates the request was canceled prior to delivery.
	ReadbackCanceled
	// ReadbackFailed indicates mapping, device failure, loss, or queue close prevented completion.
	ReadbackFailed
)

// String returns the canonical lowercase outcome name.
func (o ReadbackOutcome) String() string {
	switch o {
	case ReadbackCompleted:
		return "completed"
	case ReadbackCanceled:
		return "canceled"
	case ReadbackFailed:
		return "failed"
	default:
		return fmt.Sprintf("outcome(%d)", uint8(o))
	}
}

// ReadbackOptions configures a bounded ReadbackQueue bound to a shared Context.
type ReadbackOptions struct {
	// Capacity bounds simultaneously queued in-flight readbacks. Values <= 0
	// default to 4; values above 64 clamp to 64.
	Capacity int

	// MaxPooledTargets bounds idle offscreen texture and staging buffer sets
	// kept for reuse between readbacks. Values < 0 disable pooling; 0 defaults
	// to min(Capacity, 4); values above Capacity clamp to Capacity.
	MaxPooledTargets int

	// Format selects the offscreen attachment format. Zero defaults to
	// TextureFormatRGBA8Unorm. Only RGBA8Unorm and BGRA8Unorm are supported.
	Format webgpu.TextureFormat

	// Now supplies timestamps for ReadbackResult.MappedAt and DeliveredAt.
	// When nil, time.Now is used.
	Now func() time.Time
}

// ReadbackResult is delivered exactly once per accepted readback request in
// strict submission (FIFO) order.
type ReadbackResult struct {
	Sequence    uint64
	FrameID     uint64
	DeviceEpoch uint64
	Outcome     ReadbackOutcome
	Image       *image.RGBA
	Err         error
	MappedAt    time.Time
	DeliveredAt time.Time
}

type readbackSlotState uint8

const (
	readbackEmpty readbackSlotState = iota
	readbackSubmitted
	readbackMapping
	readbackReady
	readbackCanceled
	readbackFailed
)

func (s readbackSlotState) isTerminal() bool {
	return s == readbackReady || s == readbackCanceled || s == readbackFailed
}

type readbackTarget struct {
	texture webgpu.Texture
	view    webgpu.TextureView
	buffer  webgpu.Buffer
	width   int
	height  int
	stride  int
	bufSize uint64
	format  webgpu.TextureFormat
}

type readbackSlot struct {
	state     readbackSlotState
	seq       uint64
	frameID   uint64
	submitSeq uint64
	target    readbackTarget
	img       *image.RGBA
	err       error
	mappedAt  time.Time
	done      func(ReadbackResult)
}

type readbackDelivery struct {
	result ReadbackResult
	done   func(ReadbackResult)
}

// ReadbackQueue manages bounded, asynchronous, FIFO-ordered offscreen readbacks
// on a shared Context without blocking regular frame submissions. Like Context,
// a ReadbackQueue must only be called from its Context's single owning thread.
type ReadbackQueue struct {
	ctx           *Context
	tracker       webgpu.SubmissionTracker
	epochProvider webgpu.DeviceEpochProvider
	deviceEpoch   uint64
	format        webgpu.TextureFormat
	maxPooled     int
	now           func() time.Time
	nextSeq       uint64

	inlineSlots [defaultReadbackInlineCap]readbackSlot
	slots       []readbackSlot
	head        int
	count       int

	inlineReady [defaultReadbackInlineCap]readbackDelivery
	ready       []readbackDelivery
	readyHead   int

	inlinePool [defaultReadbackInlineCap]readbackTarget
	pool       []readbackTarget

	delivering bool
	closed     bool
}

// NewReadbackQueue creates a bounded asynchronous readback queue sharing c's
// GPU device, pipelines, and caches. Closing c automatically closes and drains
// all queues attached to it.
func (c *Context) NewReadbackQueue(opts ReadbackOptions) (*ReadbackQueue, error) {
	if c == nil || c.closed {
		return nil, ErrClosed
	}
	if err := c.fault(); err != nil {
		return nil, c.stageDeviceErr(err)
	}
	if c.draw != nil && c.draw.DeviceLost() {
		return nil, webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device lost"))
	}
	format, err := normalizeReadbackFormat(opts.Format)
	if err != nil {
		return nil, err
	}
	capacity := normalizeReadbackCapacity(opts.Capacity)
	maxPooled := normalizeReadbackPoolLimit(opts.MaxPooledTargets, capacity)
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	tracker, _ := c.draw.(webgpu.SubmissionTracker)
	epochProvider, _ := c.draw.(webgpu.DeviceEpochProvider)
	epoch := readDeviceEpoch(epochProvider)

	q := &ReadbackQueue{
		ctx:           c,
		tracker:       tracker,
		epochProvider: epochProvider,
		deviceEpoch:   epoch,
		format:        format,
		maxPooled:     maxPooled,
		now:           nowFn,
		nextSeq:       1,
	}
	if capacity <= len(q.inlineSlots) {
		q.slots = q.inlineSlots[:capacity]
	} else {
		q.slots = make([]readbackSlot, capacity)
	}
	q.ready = q.inlineReady[:0]
	q.pool = q.inlinePool[:0]
	c.registerReadback(q)
	return q, nil
}

func normalizeReadbackFormat(format webgpu.TextureFormat) (webgpu.TextureFormat, error) {
	switch format {
	case 0, webgpu.TextureFormatRGBA8Unorm:
		return webgpu.TextureFormatRGBA8Unorm, nil
	case webgpu.TextureFormatBGRA8Unorm:
		return webgpu.TextureFormatBGRA8Unorm, nil
	default:
		return 0, fmt.Errorf("gpu: unsupported readback format %d", format)
	}
}

func normalizeReadbackCapacity(capacity int) int {
	if capacity <= 0 {
		return defaultReadbackCapacity
	}
	if capacity > maxReadbackCapacity {
		return maxReadbackCapacity
	}
	return capacity
}

func normalizeReadbackPoolLimit(limit, capacity int) int {
	if limit < 0 {
		return 0
	}
	if limit == 0 {
		return min(capacity, defaultReadbackPoolLimit)
	}
	return min(limit, capacity)
}

func readDeviceEpoch(provider webgpu.DeviceEpochProvider) uint64 {
	if provider == nil {
		return 1
	}
	if epoch := provider.Epoch(); epoch != 0 {
		return epoch
	}
	return 1
}

// Capacity returns the maximum number of simultaneously queued in-flight readbacks.
func (q *ReadbackQueue) Capacity() int {
	if q == nil {
		return 0
	}
	return len(q.slots)
}

// Pending returns the number of accepted readbacks whose callbacks have not yet
// been invoked.
func (q *ReadbackQueue) Pending() int {
	if q == nil {
		return 0
	}
	return q.count + (len(q.ready) - q.readyHead)
}

// PooledTargets returns the number of idle offscreen target sets retained for reuse.
func (q *ReadbackQueue) PooledTargets() int {
	if q == nil {
		return 0
	}
	return len(q.pool)
}

// DeviceEpoch returns the device generation bound to q when it was created.
func (q *ReadbackQueue) DeviceEpoch() uint64 {
	if q == nil {
		return 0
	}
	return q.deviceEpoch
}

// Closed reports whether Close has been called on q (or q is nil).
func (q *ReadbackQueue) Closed() bool {
	return q == nil || q.closed
}

// AsyncPolling reports whether q is open and backed by a device implementing
// webgpu.SubmissionTracker so Poll checks GPU completion without blocking.
func (q *ReadbackQueue) AsyncPolling() bool {
	return q != nil && !q.closed && q.tracker != nil
}

// Wakeup returns the underlying backend completion notification channel when
// available, allowing callers to drive Poll without waiting for a next frame.
// Because the underlying channel is a single-consumer buffered(1) channel,
// callers running multiple ReadbackQueues on one Context must use
// Context.ReadbackWakeup and Context.PollReadbacks rather than reading
// per-queue Wakeup channels competitively.
func (q *ReadbackQueue) Wakeup() <-chan struct{} {
	if !q.AsyncPolling() {
		return nil
	}
	return q.tracker.Wakeup()
}

// TrimPool immediately releases all idle pooled offscreen textures, views, and
// staging buffers without affecting in-flight readbacks.
func (q *ReadbackQueue) TrimPool() {
	if q == nil || len(q.pool) == 0 {
		return
	}
	for i := len(q.pool) - 1; i >= 0; i-- {
		q.releaseTarget(q.pool[i])
		q.pool[i] = readbackTarget{}
	}
	q.pool = q.inlinePool[:0]
}

// Enqueue renders sc into an offscreen target on the shared Context, copies it
// into a staging buffer, submits the command buffer, and queues the request for
// FIFO-ordered delivery via Poll or Drain. On error, the request is not accepted
// and done will not be called. On success, done is guaranteed to be called
// exactly once with a deterministic terminal ReadbackResult.
func (q *ReadbackQueue) Enqueue(sc *scene.Scene, raster scene.GlyphRasterizer, frameID uint64, done func(ReadbackResult)) (uint64, error) {
	if err := q.deviceFailureErr(); err != nil {
		return 0, err
	}
	w, h, err := validateReadbackScene(sc)
	if err != nil {
		return 0, err
	}
	if q.count >= len(q.slots) {
		return 0, ErrReadbackQueueFull
	}
	if err := q.ctx.prepare(sc, raster, w, h, q.format, webgpu.SurfaceColorSpaceSRGB); err != nil {
		if q.ctx.draw != nil && (q.ctx.draw.DeviceLost() || q.ctx.draw.Fault() != nil) {
			return 0, q.ctx.stageDeviceErr(err)
		}
		return 0, err
	}

	submitted := false
	defer func() {
		if !submitted {
			q.ctx.flushWrites()
		}
	}()

	target, err := q.acquireTarget(w, h, q.format)
	if err != nil {
		return 0, err
	}
	ownedTarget := true
	defer func() {
		if ownedTarget {
			q.releaseTarget(target)
		}
	}()

	prevSubmitSeq := q.lastSubmittedSeq()
	if err := q.encodeAndSubmit(sc, target); err != nil {
		return 0, err
	}
	submitted = true

	if err := q.postSubmitCheck(prevSubmitSeq); err != nil {
		return 0, err
	}

	seq := q.nextSeq
	q.nextSeq++
	idx := (q.head + q.count) % len(q.slots)
	q.slots[idx] = readbackSlot{
		state:     readbackSubmitted,
		seq:       seq,
		frameID:   frameID,
		submitSeq: q.lastSubmittedSeq(),
		target:    target,
		done:      done,
	}
	q.count++
	ownedTarget = false
	return seq, nil
}

func validateReadbackScene(sc *scene.Scene) (int, int, error) {
	if sc == nil {
		return 0, 0, sceneContentErr(errors.New("gpu: nil scene"))
	}
	w, h := sc.Width, sc.Height
	if w <= 0 || h <= 0 || w > maxImageSize || h > maxImageSize {
		return 0, 0, sceneContentErr(fmt.Errorf("gpu: invalid image size %dx%d", w, h))
	}
	return w, h, nil
}

func (q *ReadbackQueue) encodeAndSubmit(sc *scene.Scene, target readbackTarget) error {
	enc := q.ctx.draw.CreateCommandEncoder()
	if enc == 0 {
		return q.ctx.stageDeviceErr(q.ctx.faultOr("gpu: command encoder creation failed"))
	}
	defer q.ctx.draw.ReleaseCommandEncoder(enc)

	if err := q.ctx.encode(enc, target.view, target.format, target.width, target.height, sc); err != nil {
		if errors.Is(err, ErrSceneContent) {
			return err
		}
		return q.ctx.stageDeviceErr(err)
	}
	size := webgpu.Extent3D{Width: uint32(target.width), Height: uint32(target.height), DepthOrArrayLayers: 1}
	q.ctx.draw.CopyTextureToBuffer(enc,
		webgpu.TextureCopy{Texture: target.texture},
		webgpu.BufferCopy{
			Layout: webgpu.TextureDataLayout{BytesPerRow: uint32(target.stride), RowsPerImage: uint32(target.height)},
			Buffer: target.buffer,
		},
		size)
	if err := q.ctx.submit(enc); err != nil {
		return q.ctx.stageDeviceErr(err)
	}
	return nil
}

func (q *ReadbackQueue) postSubmitCheck(prevSubmitSeq uint64) error {
	if err := q.deviceFailureErr(); err != nil {
		return err
	}
	if q.tracker != nil && q.tracker.LastSubmittedSeq() <= prevSubmitSeq {
		return q.ctx.stageDeviceErr(errors.New("gpu: readback submission did not advance sequence"))
	}
	return nil
}

func (q *ReadbackQueue) lastSubmittedSeq() uint64 {
	if q.tracker == nil {
		return 0
	}
	return q.tracker.LastSubmittedSeq()
}

func (q *ReadbackQueue) epochMismatch() bool {
	return q.epochProvider != nil && readDeviceEpoch(q.epochProvider) != q.deviceEpoch
}

func (q *ReadbackQueue) deviceFailureErr() error {
	if q == nil || q.closed || q.ctx == nil || q.ctx.closed {
		return ErrClosed
	}
	if q.epochMismatch() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device generation changed"))
	}
	if q.ctx.draw != nil && q.ctx.draw.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("gpu: device lost"))
	}
	if err := q.ctx.fault(); err != nil {
		return q.ctx.stageDeviceErr(err)
	}
	return nil
}

func (q *ReadbackQueue) canPoolTarget() bool {
	return q.maxPooled > 0 && len(q.pool) < q.maxPooled && q.deviceFailureErr() == nil
}

func (q *ReadbackQueue) headReadyToMap(slot *readbackSlot) bool {
	if q.tracker == nil {
		return true
	}
	return q.tracker.CompletedSeq() >= slot.submitSeq
}

func (q *ReadbackQueue) acquireTarget(width, height int, format webgpu.TextureFormat) (readbackTarget, error) {
	if target, ok := q.popPooledTarget(width, height, format); ok {
		return target, nil
	}
	// Release mismatched cached targets so a resize or format switch does not
	// retain stale staging memory.
	q.TrimPool()
	return q.createTarget(width, height, format)
}

func (q *ReadbackQueue) popPooledTarget(width, height int, format webgpu.TextureFormat) (readbackTarget, bool) {
	for i := len(q.pool) - 1; i >= 0; i-- {
		t := q.pool[i]
		if t.width != width || t.height != height || t.format != format {
			continue
		}
		last := len(q.pool) - 1
		q.pool[i] = q.pool[last]
		q.pool[last] = readbackTarget{}
		q.pool = q.pool[:last]
		if len(q.pool) == 0 {
			q.pool = q.inlinePool[:0]
		}
		return t, true
	}
	return readbackTarget{}, false
}

func (q *ReadbackQueue) createTarget(width, height int, format webgpu.TextureFormat) (readbackTarget, error) {
	size := webgpu.Extent3D{Width: uint32(width), Height: uint32(height), DepthOrArrayLayers: 1}
	tex := q.ctx.draw.CreateTexture(webgpu.TextureDescriptor{
		Label:  "offscreen readback",
		Usage:  webgpu.TextureUsageRenderAttachment | webgpu.TextureUsageCopySource,
		Size:   size,
		Format: format,
	})
	if tex == 0 {
		return readbackTarget{}, q.ctx.stageDeviceErr(q.ctx.faultOr("gpu: offscreen texture creation failed"))
	}
	if err := q.ctx.fault(); err != nil {
		q.ctx.draw.ReleaseTexture(tex)
		return readbackTarget{}, q.ctx.stageDeviceErr(err)
	}

	view := q.ctx.draw.CreateTextureView(tex)
	if view == 0 {
		q.ctx.draw.ReleaseTexture(tex)
		return readbackTarget{}, q.ctx.stageDeviceErr(q.ctx.faultOr("gpu: offscreen view creation failed"))
	}
	if err := q.ctx.fault(); err != nil {
		q.ctx.draw.ReleaseTextureView(view)
		q.ctx.draw.ReleaseTexture(tex)
		return readbackTarget{}, q.ctx.stageDeviceErr(err)
	}

	stride := readbackStride(width)
	bufSize := uint64(stride * height)
	buf := q.ctx.draw.CreateBuffer(webgpu.BufferDescriptor{
		Label: "readback staging",
		Usage: webgpu.BufferUsageMapRead | webgpu.BufferUsageCopyDestination,
		Size:  bufSize,
	})
	if buf == 0 {
		q.ctx.draw.ReleaseTextureView(view)
		q.ctx.draw.ReleaseTexture(tex)
		return readbackTarget{}, q.ctx.stageDeviceErr(q.ctx.faultOr("gpu: readback buffer creation failed"))
	}
	if err := q.ctx.fault(); err != nil {
		q.ctx.draw.ReleaseBuffer(buf)
		q.ctx.draw.ReleaseTextureView(view)
		q.ctx.draw.ReleaseTexture(tex)
		return readbackTarget{}, q.ctx.stageDeviceErr(err)
	}

	return readbackTarget{
		texture: tex,
		view:    view,
		buffer:  buf,
		width:   width,
		height:  height,
		stride:  stride,
		bufSize: bufSize,
		format:  format,
	}, nil
}

func (q *ReadbackQueue) releaseTarget(t readbackTarget) {
	if q == nil || q.ctx == nil || q.ctx.draw == nil {
		return
	}
	if t.buffer != 0 {
		q.ctx.draw.ReleaseBuffer(t.buffer)
	}
	if t.view != 0 {
		q.ctx.draw.ReleaseTextureView(t.view)
	}
	if t.texture != 0 {
		q.ctx.draw.ReleaseTexture(t.texture)
	}
}

// Cancel marks the queued readback identified by sequence as canceled without
// invoking user callbacks inline. Requests still pending delivery—whether
// submitted, mapping, or already copied into an undelivered result—transition
// to ReadbackCanceled and clear any copied image and MappedAt timestamp.
// Requests that have already reached ReadbackCanceled or ReadbackFailed return
// false so prior failure errors are preserved. The terminal result is delivered
// in strict FIFO order on the next Poll, Drain, or Close.
func (q *ReadbackQueue) Cancel(sequence uint64) bool {
	if q == nil || q.closed || sequence == 0 {
		return false
	}
	if canceled, found := q.cancelReady(sequence); found {
		return canceled
	}
	return q.cancelSlot(sequence)
}

func (q *ReadbackQueue) cancelReady(sequence uint64) (canceled, found bool) {
	for i := q.readyHead; i < len(q.ready); i++ {
		res := &q.ready[i].result
		if res.Sequence != sequence {
			continue
		}
		if res.Outcome != ReadbackCompleted {
			return false, true
		}
		res.Outcome = ReadbackCanceled
		res.Image = nil
		res.Err = ErrReadbackCanceled
		res.MappedAt = time.Time{}
		return true, true
	}
	return false, false
}

func (q *ReadbackQueue) cancelSlot(sequence uint64) bool {
	for i := range q.count {
		idx := (q.head + i) % len(q.slots)
		slot := &q.slots[idx]
		if slot.seq != sequence {
			continue
		}
		if slot.state == readbackCanceled || slot.state == readbackFailed {
			return false
		}
		slot.state = readbackCanceled
		slot.err = ErrReadbackCanceled
		slot.img = nil
		slot.mappedAt = time.Time{}
		// Never pool canceled targets: the GPU copy may still be in flight.
		// Releasing lets the backend defer destruction safely until completion.
		q.releaseTarget(slot.target)
		slot.target = readbackTarget{}
		return true
	}
	return false
}

// Poll advances queue entries from the head and invokes completion callbacks in
// strict FIFO order, returning the number of requests delivered. On backends
// implementing webgpu.SubmissionTracker (AsyncPolling() == true), Poll does not
// block on incomplete GPU work and maps a head entry only once CompletedSeq
// reaches its submission sequence. On synchronous MapRead backends without
// SubmissionTracker (such as wgpu), Poll maps via MapRead and waits for that
// submission to finish. Reentrant calls from inside a completion callback return
// 0 so the outer loop preserves FIFO order.
func (q *ReadbackQueue) Poll() int {
	if q == nil || q.delivering {
		return 0
	}
	if !q.closed {
		q.ctx.pumpCallbacks()
	}
	q.advance()
	return q.dispatchReady()
}

// Drain actively advances and waits for queued readbacks to reach terminal
// states without requiring subsequent frame submissions, returning the total
// number of requests delivered. If called reentrantly from a completion
// callback, or when the head entry awaits an externally driven same-thread
// asynchronous MapRead that WaitIdle cannot advance, Drain returns the count
// delivered so far without blocking indefinitely.
func (q *ReadbackQueue) Drain() int {
	if q == nil || q.delivering {
		return 0
	}
	delivered := 0
	for {
		if !q.closed {
			q.ctx.pumpCallbacks()
		}
		q.advance()
		delivered += q.dispatchReady()
		if q.count == 0 || q.closed {
			return delivered
		}
		head := &q.slots[q.head]
		if head.state == readbackMapping && q.deviceFailureErr() == nil {
			// Awaiting an external asynchronous MapRead callback that WaitIdle cannot drive.
			return delivered
		}
		prevHead, prevCount, prevState := q.head, q.count, head.state
		q.ctx.draw.WaitIdle()
		if !q.closed {
			q.ctx.pumpCallbacks()
		}
		q.advance()
		n := q.dispatchReady()
		delivered += n
		if q.count == 0 || q.closed {
			return delivered
		}
		if n == 0 && q.head == prevHead && q.count == prevCount && q.slots[q.head].state == prevState {
			// Guard against non-advancing mocks or dropped completions.
			return delivered
		}
	}
}

// Close rejects new Enqueue calls, releases all GPU staging targets, and
// ensures every remaining accepted request receives a deterministic terminal
// result in strict FIFO order. When called outside a completion callback, all
// remaining callbacks run before Close returns. When called reentrantly from
// inside a completion callback (including via Context.Close), Close freezes the
// queue, unregisters it, releases all GPU targets, and appends the remaining
// terminal results so the active outer Poll/Drain loop delivers them
// non-recursively in strict FIFO order once the current callback returns.
// Close is idempotent.
func (q *ReadbackQueue) Close() {
	if q == nil {
		return
	}
	if !q.closed {
		q.closed = true
		if q.ctx != nil {
			q.ctx.unregisterReadback(q)
		}
		q.finishAllForClose()
		q.TrimPool()
	}
	q.dispatchReady()
}

// advance performs pure state transitions and MapRead initiation from the head
// of the ring without invoking user callbacks.
func (q *ReadbackQueue) advance() {
	for q.stepHead() {
	}
}

func (q *ReadbackQueue) stepHead() bool {
	if q.count == 0 {
		return false
	}
	slot := &q.slots[q.head]
	if slot.state.isTerminal() {
		q.retireHead()
		return true
	}
	if devErr := q.deviceFailureErr(); devErr != nil {
		q.failNonTerminalSlots(devErr)
		q.TrimPool()
		q.retireHead()
		return true
	}
	if slot.state == readbackMapping || !q.headReadyToMap(slot) {
		return false
	}

	expectedSeq := slot.seq
	q.beginHeadMap()
	if q.closed || q.count == 0 || q.slots[q.head].seq != expectedSeq {
		return false
	}
	slot = &q.slots[q.head]
	if slot.state == readbackMapping {
		return false
	}
	if devErr := q.deviceFailureErr(); devErr != nil {
		if slot.state == readbackReady {
			slot.img = nil
			slot.err = devErr
			slot.mappedAt = time.Time{}
			slot.state = readbackFailed
		}
		q.TrimPool()
	}
	q.retireHead()
	return true
}

func (q *ReadbackQueue) beginHeadMap() {
	slotIdx := q.head
	slot := &q.slots[slotIdx]
	expectedSeq := slot.seq
	width, height := slot.target.width, slot.target.height
	stride, format := slot.target.stride, slot.target.format
	buf, bufSize := slot.target.buffer, slot.target.bufSize

	slot.state = readbackMapping
	q.ctx.draw.MapRead(buf, 0, bufSize, func(data []byte, err error) {
		q.handleMapComplete(expectedSeq, slotIdx, width, height, stride, format, data, err)
	})
}

func (q *ReadbackQueue) acceptsMapSlot(expectedSeq uint64, slotIdx int) (*readbackSlot, bool) {
	if q.closed || slotIdx < 0 || slotIdx >= len(q.slots) {
		return nil, false
	}
	slot := &q.slots[slotIdx]
	if slot.seq != expectedSeq || slot.state != readbackMapping {
		return nil, false
	}
	return slot, true
}

func (q *ReadbackQueue) handleMapComplete(expectedSeq uint64, slotIdx, width, height, stride int, format webgpu.TextureFormat, data []byte, err error) {
	slot, ok := q.acceptsMapSlot(expectedSeq, slotIdx)
	if !ok {
		return
	}
	if devErr := q.deviceFailureErr(); devErr != nil {
		slot.err = devErr
		slot.state = readbackFailed
		return
	}
	if err != nil {
		slot.err = q.ctx.stageDeviceErr(err)
		slot.state = readbackFailed
		return
	}
	img, copyErr := copyReadbackRGBA(data, width, height, stride, format)
	if copyErr != nil {
		slot.err = q.ctx.stageDeviceErr(copyErr)
		slot.state = readbackFailed
		return
	}
	mappedAt := q.now()
	slot, ok = q.acceptsMapSlot(expectedSeq, slotIdx)
	if !ok {
		return
	}
	if devErr := q.deviceFailureErr(); devErr != nil {
		slot.err = devErr
		slot.state = readbackFailed
		return
	}
	slot.mappedAt = mappedAt
	slot.img = img
	slot.state = readbackReady
}

func (q *ReadbackQueue) failNonTerminalSlots(err error) {
	for i := range q.count {
		idx := (q.head + i) % len(q.slots)
		slot := &q.slots[idx]
		if slot.state.isTerminal() {
			continue
		}
		slot.state = readbackFailed
		slot.err = err
		q.releaseTarget(slot.target)
		slot.target = readbackTarget{}
	}
}

func (q *ReadbackQueue) finishAllForClose() {
	for q.count > 0 {
		slot := &q.slots[q.head]
		if !slot.state.isTerminal() {
			slot.state = readbackFailed
			slot.err = ErrClosed
		}
		q.retireHead()
	}
}

func (q *ReadbackQueue) retireHead() {
	slot := &q.slots[q.head]
	if slot.state == readbackReady && q.canPoolTarget() {
		q.pool = append(q.pool, slot.target)
	} else {
		q.releaseTarget(slot.target)
	}

	var outcome ReadbackOutcome
	switch slot.state {
	case readbackReady:
		outcome = ReadbackCompleted
	case readbackCanceled:
		outcome = ReadbackCanceled
	default:
		outcome = ReadbackFailed
	}

	q.ready = append(q.ready, readbackDelivery{
		result: ReadbackResult{
			Sequence:    slot.seq,
			FrameID:     slot.frameID,
			DeviceEpoch: q.deviceEpoch,
			Outcome:     outcome,
			Image:       slot.img,
			Err:         slot.err,
			MappedAt:    slot.mappedAt,
		},
		done: slot.done,
	})
	*slot = readbackSlot{}
	q.head = (q.head + 1) % len(q.slots)
	q.count--
}

// dispatchReady invokes user callbacks in strict FIFO order outside all queue
// state mutation loops. Reentrant calls while delivering return immediately so
// the outer loop delivers any newly appended items non-recursively in FIFO
// order.
func (q *ReadbackQueue) dispatchReady() int {
	if q.delivering {
		return 0
	}
	q.delivering = true
	defer func() {
		q.delivering = false
	}()

	delivered := 0
	for q.readyHead < len(q.ready) {
		item := q.ready[q.readyHead]
		q.ready[q.readyHead] = readbackDelivery{}
		q.readyHead++
		if q.readyHead == len(q.ready) {
			q.ready = q.inlineReady[:0]
			q.readyHead = 0
		}
		delivered++
		if item.done != nil {
			item.result.DeliveredAt = q.now()
			item.done(item.result)
		}
	}
	return delivered
}
