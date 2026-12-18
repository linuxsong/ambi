//go:build darwin && arm64 && !ios

package metalnative

import (
	"errors"
	"fmt"
	"sync"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

var (
	// ErrReadbackQueueFull indicates the bounded readback queue reached Capacity.
	ErrReadbackQueueFull = errors.New("metal: readback queue is full")
	// ErrReadbackStopped indicates Stop was called and new requests are rejected.
	ErrReadbackStopped = errors.New("metal: readback queue is stopped")
	// ErrReadbackClosed indicates the readback queue was closed.
	ErrReadbackClosed = errors.New("metal: readback queue is closed")
	// ErrReadbackCancelled indicates an individual request was explicitly cancelled.
	ErrReadbackCancelled = errors.New("metal: readback request cancelled")
)

const (
	maxReadbackCapacity = 16
)

// BackpressureMode controls Begin behavior when Capacity active requests exist.
type BackpressureMode uint8

const (
	// BackpressureReject returns ErrReadbackQueueFull immediately at Capacity.
	BackpressureReject BackpressureMode = iota
	// BackpressureWait drains ready items and waits for capacity on the owning thread.
	BackpressureWait
)

// ReadbackOptions configures a bounded ordered asynchronous readback queue.
type ReadbackOptions struct {
	// Capacity bounds active in-flight readback requests and pooled staging buffers.
	// Values <= 0 default to the device's MaxInFlight depth.
	Capacity int
	// Backpressure selects whether Begin rejects or waits when at Capacity.
	Backpressure BackpressureMode
}

// ReadbackTargetSpec describes the staging layout and optional RGBA packing of a request.
type ReadbackTargetSpec struct {
	Width       uint32
	Height      uint32
	BytesPerRow uint32
	Format      webgpu.TextureFormat
	Offset      uint64
	Size        uint64
	PackRGBA    bool
}

// ReadbackResult delivers the terminal outcome of one accepted readback request.
type ReadbackResult struct {
	DeviceEpoch uint64
	RequestID   uint64
	FrameID     uint64
	SubmitSeq   uint64
	Target      ReadbackTargetSpec
	Data        []byte
	Err         error
}

// ReadbackStats snapshots cumulative counters and live staging pool balance.
type ReadbackStats struct {
	Accepted          uint64
	Delivered         uint64
	Rejected          uint64
	Cancelled         uint64
	Failed            uint64
	StagingCreated    uint64
	StagingReused     uint64
	StagingReleased   uint64
	PooledStaging     int
	PeakPooledStaging int
	Pending           int
}

// ReadbackTicket identifies an accepted readback request prior to Commit/Abort.
type ReadbackTicket struct {
	queue       *ReadbackQueue
	deviceEpoch uint64
	requestID   uint64
	frameID     uint64
	staging     webgpu.Buffer
	bytesPerRow uint32
	copySize    uint64
}

// RequestID returns the monotonic queue request identifier.
func (t *ReadbackTicket) RequestID() uint64 {
	if t == nil {
		return 0
	}
	return t.requestID
}

// FrameID returns the caller-assigned frame identifier associated with this ticket.
func (t *ReadbackTicket) FrameID() uint64 {
	if t == nil {
		return 0
	}
	return t.frameID
}

// DeviceEpoch returns the device epoch captured when the request was accepted.
func (t *ReadbackTicket) DeviceEpoch() uint64 {
	if t == nil {
		return 0
	}
	return t.deviceEpoch
}

// Buffer returns the staging buffer to receive CopyTextureToBuffer bytes.
func (t *ReadbackTicket) Buffer() webgpu.Buffer {
	if t == nil {
		return 0
	}
	return t.staging
}

// BytesPerRow returns the normalized staging stride for texture copies.
func (t *ReadbackTicket) BytesPerRow() uint32 {
	if t == nil {
		return 0
	}
	return t.bytesPerRow
}

// CopySize returns the staging byte size covered by this request.
func (t *ReadbackTicket) CopySize() uint64 {
	if t == nil {
		return 0
	}
	return t.copySize
}

type readbackState uint8

const (
	rbRecording readbackState = iota
	rbPending
	rbFailed
)

type readbackRequest struct {
	deviceEpoch uint64
	requestID   uint64
	frameID     uint64
	submitSeq   uint64
	staging     webgpu.Buffer
	stagingSize uint64
	offset      uint64
	copySize    uint64
	spec        ReadbackTargetSpec
	state       readbackState
	cancelled   bool
	err         error
	onDone      func(ReadbackResult)
}

type pooledStagingBuffer struct {
	buf  webgpu.Buffer
	size uint64
}

// ReadbackQueue manages a bounded, strictly ordered asynchronous readback pipeline
// over a single-owner Metal Device. All submission, Poll, Drain, Stop, and Close
// calls run on the device's owning thread; Cancel may be called concurrently.
type ReadbackQueue struct {
	dev          *Device
	cap          int
	backpressure BackpressureMode
	wakeCh       chan struct{}

	mu         sync.Mutex
	nextID     uint64
	stopped    bool
	closed     bool
	polling    bool
	delivering int
	pending    []*readbackRequest
	pool       []pooledStagingBuffer
	stats      ReadbackStats
}

// NewReadbackQueue creates a bounded continuous readback queue bound to dev.
func NewReadbackQueue(dev *Device, opts ReadbackOptions) *ReadbackQueue {
	capacity := opts.Capacity
	if capacity <= 0 && dev != nil {
		capacity = dev.MaxInFlight()
	}
	if capacity < 1 {
		capacity = 1
	}
	if capacity > maxReadbackCapacity {
		capacity = maxReadbackCapacity
	}
	return &ReadbackQueue{
		dev:          dev,
		cap:          capacity,
		backpressure: opts.Backpressure,
		wakeCh:       make(chan struct{}, 1),
		nextID:       1,
		pending:      make([]*readbackRequest, 0, capacity),
		pool:         make([]pooledStagingBuffer, 0, capacity),
	}
}

// Capacity returns the bounded active capacity of the readback queue.
func (q *ReadbackQueue) Capacity() int {
	if q == nil {
		return 0
	}
	return q.cap
}

// Wakeup returns a notification channel signaled on queue state transitions.
func (q *ReadbackQueue) Wakeup() <-chan struct{} {
	if q == nil {
		return nil
	}
	return q.wakeCh
}

// Stats returns a snapshot of queue counters and staging pool balance.
func (q *ReadbackQueue) Stats() ReadbackStats {
	if q == nil {
		return ReadbackStats{}
	}
	q.mu.Lock()
	st := q.stats
	st.PooledStaging = len(q.pool)
	st.Pending = len(q.pending) + q.delivering
	q.mu.Unlock()
	return st
}

func (q *ReadbackQueue) signalWakeup() {
	if q == nil {
		return
	}
	select {
	case q.wakeCh <- struct{}{}:
	default:
	}
}

func normalizeReadbackSpec(spec ReadbackTargetSpec) (ReadbackTargetSpec, uint64, uint64, error) {
	if !spec.PackRGBA {
		copySize := spec.Size
		if copySize == 0 && spec.BytesPerRow > 0 && spec.Height > 0 {
			copySize = uint64(spec.BytesPerRow) * uint64(spec.Height)
		}
		if copySize == 0 {
			return spec, 0, 0, errors.New("metal: readback size must be non-zero")
		}
		total := spec.Offset + copySize
		if total < spec.Offset {
			return spec, 0, 0, errors.New("metal: readback offset+size overflow")
		}
		spec.Size = copySize
		return spec, copySize, total, nil
	}

	if spec.Width == 0 || spec.Height == 0 {
		return spec, 0, 0, fmt.Errorf("metal: invalid readback dimensions %dx%d", spec.Width, spec.Height)
	}
	if spec.Format != webgpu.TextureFormatRGBA8Unorm && spec.Format != webgpu.TextureFormatBGRA8Unorm {
		return spec, 0, 0, fmt.Errorf("metal: unsupported packed readback format %d", spec.Format)
	}
	rowBytes := uint64(spec.Width) * 4
	bpr := uint64(spec.BytesPerRow)
	if bpr == 0 {
		bpr = (rowBytes + 255) &^ 255
	}
	if bpr < rowBytes || bpr%256 != 0 || bpr > uint64(^uint32(0)) {
		return spec, 0, 0, fmt.Errorf("metal: invalid packed readback BytesPerRow %d", bpr)
	}
	copySize := bpr * uint64(spec.Height)
	total := spec.Offset + copySize
	if total < spec.Offset {
		return spec, 0, 0, errors.New("metal: readback buffer size overflow")
	}
	spec.BytesPerRow = uint32(bpr)
	spec.Size = copySize
	return spec, copySize, total, nil
}

func (q *ReadbackQueue) checkAcceptErrorLocked() error {
	if q.closed {
		return ErrReadbackClosed
	}
	if q.stopped {
		return ErrReadbackStopped
	}
	if q.dev == nil || q.dev.isClosedOrClosing() {
		return webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: readback on closed device"))
	}
	if q.dev.DeviceLost() {
		if err := q.dev.Fault(); err != nil {
			return err
		}
		return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("metal: device lost"))
	}
	if err := q.dev.Fault(); err != nil {
		return err
	}
	return nil
}

func (q *ReadbackQueue) hasPendingWorkLocked() bool {
	for _, req := range q.pending {
		if req.state == rbPending || req.cancelled || req.state == rbFailed {
			return true
		}
	}
	return q.delivering > 0
}

func (q *ReadbackQueue) waitForCapacity() error {
	for {
		q.Poll()
		q.mu.Lock()
		if err := q.checkAcceptErrorLocked(); err != nil {
			q.mu.Unlock()
			return err
		}
		if len(q.pending)+q.delivering < q.cap {
			q.mu.Unlock()
			return nil
		}
		if !q.hasPendingWorkLocked() {
			q.stats.Rejected++
			q.mu.Unlock()
			return ErrReadbackQueueFull
		}
		q.mu.Unlock()

		var devWake <-chan struct{}
		if q.dev != nil {
			devWake = q.dev.readbackWakeup()
		}
		select {
		case <-q.wakeCh:
		case <-devWake:
		}
	}
}

func (q *ReadbackQueue) acquireStaging(needSize uint64) (webgpu.Buffer, uint64, error) {
	var toRelease []webgpu.Buffer

	q.mu.Lock()
	for i := len(q.pool) - 1; i >= 0; i-- {
		entry := q.pool[i]
		if entry.size >= needSize && entry.size <= needSize*2 {
			q.pool = append(q.pool[:i], q.pool[i+1:]...)
			q.stats.StagingReused++
			q.mu.Unlock()
			return entry.buf, entry.size, nil
		}
	}
	// Keep total live (active + pooled) staging buffers bounded by q.cap.
	for len(q.pending)+q.delivering+len(q.pool) >= q.cap && len(q.pool) > 0 {
		drop := q.pool[0]
		q.pool = q.pool[1:]
		toRelease = append(toRelease, drop.buf)
		q.stats.StagingReleased++
	}
	q.mu.Unlock()

	for _, b := range toRelease {
		q.dev.ReleaseBuffer(b)
	}

	buf := q.dev.CreateBuffer(webgpu.BufferDescriptor{
		Label: "async_readback_staging",
		Usage: webgpu.BufferUsageCopyDestination | webgpu.BufferUsageMapRead,
		Size:  needSize,
	})
	if buf == 0 {
		if err := q.dev.Fault(); err != nil {
			return 0, 0, err
		}
		return 0, 0, webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: staging buffer creation failed"))
	}

	q.mu.Lock()
	q.stats.StagingCreated++
	q.mu.Unlock()
	return buf, needSize, nil
}

// Begin reserves a bounded readback slot and staging buffer for frameID.
// Once Begin returns a nil error, the request is guaranteed exactly one
// terminal delivery via onDone.
func (q *ReadbackQueue) Begin(frameID uint64, spec ReadbackTargetSpec, onDone func(ReadbackResult)) (*ReadbackTicket, error) {
	if q == nil {
		return nil, errors.New("metal: nil ReadbackQueue")
	}
	normSpec, copySize, bufSize, err := normalizeReadbackSpec(spec)
	if err != nil {
		return nil, err
	}

	q.mu.Lock()
	if err := q.checkAcceptErrorLocked(); err != nil {
		q.mu.Unlock()
		return nil, err
	}
	if len(q.pending)+q.delivering >= q.cap {
		if q.backpressure == BackpressureReject {
			q.stats.Rejected++
			q.mu.Unlock()
			return nil, ErrReadbackQueueFull
		}
		q.mu.Unlock()
		if err := q.waitForCapacity(); err != nil {
			return nil, err
		}
		q.mu.Lock()
		if err := q.checkAcceptErrorLocked(); err != nil {
			q.mu.Unlock()
			return nil, err
		}
	}
	q.mu.Unlock()

	buf, actualSize, err := q.acquireStaging(bufSize)
	if err != nil {
		return nil, err
	}

	q.mu.Lock()
	if err := q.checkAcceptErrorLocked(); err != nil {
		q.stats.StagingReleased++
		q.mu.Unlock()
		q.dev.ReleaseBuffer(buf)
		return nil, err
	}
	if len(q.pending)+q.delivering >= q.cap {
		q.stats.Rejected++
		q.stats.StagingReleased++
		q.mu.Unlock()
		q.dev.ReleaseBuffer(buf)
		return nil, ErrReadbackQueueFull
	}

	reqID := q.nextID
	q.nextID++
	epoch := q.dev.Epoch()
	req := &readbackRequest{
		deviceEpoch: epoch,
		requestID:   reqID,
		frameID:     frameID,
		staging:     buf,
		stagingSize: actualSize,
		offset:      normSpec.Offset,
		copySize:    copySize,
		spec:        normSpec,
		state:       rbRecording,
		onDone:      onDone,
	}
	q.pending = append(q.pending, req)
	q.stats.Accepted++
	q.mu.Unlock()

	return &ReadbackTicket{
		queue:       q,
		deviceEpoch: epoch,
		requestID:   reqID,
		frameID:     frameID,
		staging:     buf,
		bytesPerRow: normSpec.BytesPerRow,
		copySize:    copySize,
	}, nil
}

func (q *ReadbackQueue) findPendingLocked(requestID uint64) *readbackRequest {
	for _, req := range q.pending {
		if req.requestID == requestID {
			return req
		}
	}
	return nil
}

// Commit binds a recorded ticket to its GPU submission sequence number.
func (q *ReadbackQueue) Commit(ticket *ReadbackTicket, submitSeq uint64) {
	if q == nil || ticket == nil {
		return
	}
	q.mu.Lock()
	req := q.findPendingLocked(ticket.requestID)
	if req != nil && req.state == rbRecording {
		if submitSeq == 0 {
			req.state = rbFailed
			if err := q.dev.Fault(); err != nil {
				req.err = err
			} else {
				req.err = webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: readback command submission failed"))
			}
		} else {
			req.submitSeq = submitSeq
			req.state = rbPending
		}
	}
	q.mu.Unlock()
	q.signalWakeup()
}

// Abort transitions an unsubmitted ticket to an error terminal state while
// preserving request ordering.
func (q *ReadbackQueue) Abort(ticket *ReadbackTicket, err error) {
	if q == nil || ticket == nil {
		return
	}
	if err == nil {
		err = errors.New("metal: readback request aborted")
	}
	q.mu.Lock()
	req := q.findPendingLocked(ticket.requestID)
	if req != nil && req.state == rbRecording {
		req.state = rbFailed
		req.err = err
	}
	q.mu.Unlock()
	q.signalWakeup()
}

// Cancel marks an undelivered request cancelled; its error result delivers in
// submission order once earlier requests complete.
func (q *ReadbackQueue) Cancel(requestID uint64) bool {
	if q == nil || requestID == 0 {
		return false
	}
	q.mu.Lock()
	req := q.findPendingLocked(requestID)
	if req == nil || req.cancelled {
		q.mu.Unlock()
		return false
	}
	req.cancelled = true
	if req.err == nil {
		req.err = ErrReadbackCancelled
	}
	q.mu.Unlock()
	q.signalWakeup()
	return true
}

func (q *ReadbackQueue) deviceTerminalErr() error {
	if q.dev == nil || q.dev.isClosedOrClosing() {
		return webgpu.WrapStage(webgpu.StageDevice, errors.New("metal: readback on closed device"))
	}
	if err := q.dev.Fault(); err != nil {
		return err
	}
	if q.dev.DeviceLost() {
		return webgpu.ForceStage(webgpu.StageDeviceLost, errors.New("metal: device lost"))
	}
	return nil
}

type pollActionKind uint8

const (
	pollStop pollActionKind = iota
	pollDeliverErr
	pollMapAndDeliver
)

type pollDecision struct {
	kind pollActionKind
	req  *readbackRequest
	err  error
}

func (q *ReadbackQueue) nextPollDecision() pollDecision {
	devErr := q.deviceTerminalErr()
	completedSeq := uint64(0)
	if q.dev != nil {
		completedSeq = q.dev.CompletedSeq()
	}

	q.mu.Lock()
	defer q.mu.Unlock()

	if len(q.pending) == 0 {
		return pollDecision{kind: pollStop}
	}
	head := q.pending[0]

	if q.closed {
		q.popHeadLocked()
		err := head.err
		if err == nil {
			err = ErrReadbackClosed
		}
		return pollDecision{kind: pollDeliverErr, req: head, err: err}
	}
	if head.cancelled || head.state == rbFailed {
		q.popHeadLocked()
		return pollDecision{kind: pollDeliverErr, req: head, err: head.err}
	}
	if head.state == rbRecording {
		if devErr != nil {
			q.popHeadLocked()
			return pollDecision{kind: pollDeliverErr, req: head, err: devErr}
		}
		return pollDecision{kind: pollStop}
	}
	if devErr != nil {
		q.popHeadLocked()
		return pollDecision{kind: pollDeliverErr, req: head, err: devErr}
	}
	if head.submitSeq > completedSeq {
		return pollDecision{kind: pollStop}
	}

	q.popHeadLocked()
	q.delivering++
	return pollDecision{kind: pollMapAndDeliver, req: head}
}

func (q *ReadbackQueue) popHeadLocked() {
	copy(q.pending, q.pending[1:])
	q.pending[len(q.pending)-1] = nil
	q.pending = q.pending[:len(q.pending)-1]
}

func copyMappedPayload(mapped []byte, spec ReadbackTargetSpec) []byte {
	if !spec.PackRGBA {
		out := make([]byte, len(mapped))
		copy(out, mapped)
		return out
	}
	w, h, bpr := int(spec.Width), int(spec.Height), int(spec.BytesPerRow)
	rowBytes := w * 4
	out := make([]byte, h*rowBytes)
	for y := range h {
		copy(out[y*rowBytes:(y+1)*rowBytes], mapped[y*bpr:y*bpr+rowBytes])
	}
	if spec.Format == webgpu.TextureFormatBGRA8Unorm {
		for i := 0; i < len(out); i += 4 {
			out[i], out[i+2] = out[i+2], out[i]
		}
	}
	return out
}

func (q *ReadbackQueue) finishStagingAfterMap(req *readbackRequest, ok bool) {
	reuse := false
	q.mu.Lock()
	q.delivering--
	if ok && !q.stopped && !q.closed && q.dev != nil && !q.dev.isClosedOrClosing() &&
		!q.dev.DeviceLost() && q.dev.Fault() == nil && len(q.pool) < q.cap {
		q.pool = append(q.pool, pooledStagingBuffer{buf: req.staging, size: req.stagingSize})
		if len(q.pool) > q.stats.PeakPooledStaging {
			q.stats.PeakPooledStaging = len(q.pool)
		}
		reuse = true
	} else if req.staging != 0 {
		q.stats.StagingReleased++
	}
	q.mu.Unlock()

	if !reuse && req.staging != 0 && q.dev != nil {
		q.dev.ReleaseBuffer(req.staging)
	}
}

func (q *ReadbackQueue) recordTerminalStats(req *readbackRequest, err error) {
	q.mu.Lock()
	q.stats.Delivered++
	if err != nil {
		if req.cancelled {
			q.stats.Cancelled++
		} else {
			q.stats.Failed++
		}
	}
	q.mu.Unlock()
}

// Poll delivers all contiguous ready head-of-line requests in strict submission
// order on the device's owning thread.
func (q *ReadbackQueue) Poll() int {
	if q == nil {
		return 0
	}
	q.mu.Lock()
	if q.polling {
		q.mu.Unlock()
		return 0
	}
	q.polling = true
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		q.polling = false
		q.mu.Unlock()
	}()
	delivered := 0
	for {
		dec := q.nextPollDecision()
		if dec.kind == pollStop {
			return delivered
		}
		req := dec.req
		res := ReadbackResult{
			DeviceEpoch: req.deviceEpoch,
			RequestID:   req.requestID,
			FrameID:     req.frameID,
			SubmitSeq:   req.submitSeq,
			Target:      req.spec,
		}
		if dec.kind == pollDeliverErr {
			if req.staging != 0 && q.dev != nil {
				q.mu.Lock()
				q.stats.StagingReleased++
				q.mu.Unlock()
				q.dev.ReleaseBuffer(req.staging)
			}
			res.Err = dec.err
			q.recordTerminalStats(req, res.Err)
			if req.onDone != nil {
				req.onDone(res)
			}
			delivered++
			q.signalWakeup()
			continue
		}

		var data []byte
		var mapErr error
		q.dev.MapRead(req.staging, req.offset, req.copySize, func(mapped []byte, err error) {
			mapErr = err
			if err != nil {
				return
			}
			data = copyMappedPayload(mapped, req.spec)
		})
		q.finishStagingAfterMap(req, mapErr == nil)
		res.Data = data
		res.Err = mapErr
		q.recordTerminalStats(req, res.Err)
		if req.onDone != nil {
			req.onDone(res)
		}
		delivered++
		q.signalWakeup()
	}
}

// Drain waits until all already-accepted requests reach their terminal delivery,
// advancing without requiring any subsequent frame submission.
func (q *ReadbackQueue) Drain() {
	if q == nil {
		return
	}
	for {
		q.Poll()
		q.mu.Lock()
		empty := len(q.pending) == 0 && q.delivering == 0
		q.mu.Unlock()
		if empty {
			return
		}
		var devWake <-chan struct{}
		if q.dev != nil {
			devWake = q.dev.readbackWakeup()
		}
		select {
		case <-q.wakeCh:
		case <-devWake:
		}
	}
}

// Stop rejects new requests, immediately releases idle pooled staging buffers,
// and lets remaining in-flight requests drain without returning staging buffers
// to the pool.
func (q *ReadbackQueue) Stop() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.stopped = true
	var toRelease []webgpu.Buffer
	for _, entry := range q.pool {
		toRelease = append(toRelease, entry.buf)
		q.stats.StagingReleased++
	}
	q.pool = nil
	q.mu.Unlock()

	if q.dev != nil {
		for _, b := range toRelease {
			q.dev.ReleaseBuffer(b)
		}
	}
	q.signalWakeup()
}

// Close stops accepting new requests, releases pooled staging buffers, and
// immediately delivers ErrReadbackClosed in order for every remaining request.
func (q *ReadbackQueue) Close() {
	if q == nil {
		return
	}
	q.mu.Lock()
	q.stopped = true
	q.closed = true
	var toRelease []webgpu.Buffer
	for _, entry := range q.pool {
		toRelease = append(toRelease, entry.buf)
		q.stats.StagingReleased++
	}
	q.pool = nil
	q.mu.Unlock()

	if q.dev != nil {
		for _, b := range toRelease {
			q.dev.ReleaseBuffer(b)
		}
	}
	q.signalWakeup()
	q.Poll()
}
