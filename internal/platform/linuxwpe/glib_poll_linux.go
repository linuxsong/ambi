//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"math"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

// GPollFD matches GLib's struct _GPollFD on Linux (8 bytes, identical layout to unix.PollFd).
type GPollFD struct {
	Fd      int32
	Events  uint16
	Revents uint16
}

// Compile-time check that GPollFD and unix.PollFd have identical size.
var _ [unsafe.Sizeof(GPollFD{}) - unsafe.Sizeof(unix.PollFd{})]byte
var _ [unsafe.Sizeof(unix.PollFd{}) - unsafe.Sizeof(GPollFD{})]byte

// inlinePollFDCap is the fixed inline capacity for GPollFD / unix.PollFd entries
// before falling back to reusable heap slices.
const inlinePollFDCap = 16

// GLibPollOps abstracts GLib GMainContext operations so the Ppoll bridge can be
// unit-tested deterministically without loading libglib, including cap / cap+1
// heap fallback paths and GMainContext ownership acquisition.
type GLibPollOps interface {
	Acquire(ctx uintptr) bool
	Prepare(ctx uintptr, priority *int32) bool
	Query(ctx uintptr, maxPriority int32, timeoutMs *int32, fds *GPollFD, nFDs int32) int32
	Check(ctx uintptr, maxPriority int32, fds *GPollFD, nFDs int32) bool
	Dispatch(ctx uintptr)
	Release(ctx uintptr)
}

// PollFunc abstracts unix.Ppoll for deterministic unit tests.
type PollFunc func(fds []unix.PollFd, ts *unix.Timespec) (int, error)

// GLibPpollBridge merges a GLib GMainContext into ambi's unix.Ppoll event loop
// with zero busy-polling and zero steady-state allocations when fd counts stay
// within inlinePollFDCap.
//
// Polling and dispatching are intentionally split into PrepareAndPoll and
// CheckAndDispatch so Wayland can finish wl_display_read_events /
// wl_display_cancel_read before GLib callbacks re-enter the platform.
type GLibPpollBridge struct {
	ops      GLibPollOps
	ctx      uintptr
	poll     PollFunc
	lease    *nativeDispatchLease
	ownLease nativeDispatchLease

	// Fixed inline scratch storage owned by the bridge (single-threaded UI loop)
	// so passing pointers to GLib/Ppoll does not heap-allocate per iteration.
	inlineGPoll     [inlinePollFDCap]GPollFD
	inlineUnix      [inlinePollFDCap]unix.PollFd
	maxPriority     int32
	glibTimeoutMs   int32
	ts              unix.Timespec
	acquired        bool
	readyBeforePoll bool
	lastGSlice      []GPollFD

	// Reusable heap slow-path buffers for fd counts exceeding inlinePollFDCap.
	heapGPoll []GPollFD
	heapUnix  []unix.PollFd

	// Diagnostic counters for tests and idle verification.
	PpollCalls    uint64
	PpollWakeups  uint64
	DispatchCalls uint64
	HeapFallbacks uint64
	LastGLibFDs   int
	LastTimeoutMs int32
	LastUsedHeap  bool
}

// NewGLibPpollBridge constructs a bridge backed by unix.Ppoll, bound to the
// shared dispatch lease for non-zero ctx (falling back to ownLease when ctx == 0).
// Callers must use the bridge exclusively from the single UI thread, and ctx
// must be the default or a static GMainContext that outlives the bridge.
func NewGLibPpollBridge(ops GLibPollOps, ctx uintptr) *GLibPpollBridge {
	return newGLibPpollBridgeWithLease(ops, ctx, sharedDispatchLease(ctx))
}

func newGLibPpollBridgeWithLease(ops GLibPollOps, ctx uintptr, lease *nativeDispatchLease) *GLibPpollBridge {
	return &GLibPpollBridge{
		ops:   ops,
		ctx:   ctx,
		lease: lease,
		poll: func(fds []unix.PollFd, ts *unix.Timespec) (int, error) {
			return unix.Ppoll(fds, ts, nil)
		},
	}
}

func (b *GLibPpollBridge) leaseOrOwn() *nativeDispatchLease {
	if b.lease != nil {
		return b.lease
	}
	return &b.ownLease
}

// PrepareAndPoll acquires ownership of the GLib GMainContext, prepares it,
// merges its fds with baseFDs, blocks in unix.Ppoll up to min(maxWait, glibTimeout),
// and copies revents back into baseFDs and the internal GPollFD slice.
//
// maxWait < 0 means no caller deadline. Callers must follow a successful
// PrepareAndPoll (including EINTR) with CheckAndDispatch after releasing any
// display read locks (such as wl_display_prepare_read); CheckAndDispatch releases
// GMainContext ownership. On non-EINTR poll errors, ownership is released before
// returning.
func (b *GLibPpollBridge) PrepareAndPoll(baseFDs []unix.PollFd, maxWait time.Duration) (int, error) {
	if b == nil || b.ops == nil || b.poll == nil {
		return 0, platform.ErrUnsupported
	}
	if b.leaseOrOwn().dispatchOwner != nil {
		return 0, platform.ErrUnsupported
	}
	b.acquired = b.ops.Acquire(b.ctx)
	usedHeap := false
	n := 0
	var gSlice []GPollFD
	timeoutMs := int32(-1)

	if b.acquired {
		b.maxPriority = 0
		b.readyBeforePoll = b.ops.Prepare(b.ctx, &b.maxPriority)

		gBuf := b.inlineGPoll[:]
		b.glibTimeoutMs = -1
		n = int(b.ops.Query(b.ctx, b.maxPriority, &b.glibTimeoutMs, &gBuf[0], int32(len(gBuf))))
		for n > len(gBuf) {
			usedHeap = true
			if cap(b.heapGPoll) < n {
				b.heapGPoll = make([]GPollFD, n)
			} else {
				b.heapGPoll = b.heapGPoll[:n]
			}
			gBuf = b.heapGPoll
			n = int(b.ops.Query(b.ctx, b.maxPriority, &b.glibTimeoutMs, &gBuf[0], int32(len(gBuf))))
		}
		if n < 0 {
			n = 0
		}
		gSlice = gBuf[:n]
		b.lastGSlice = gSlice
		b.LastGLibFDs = n
		b.LastTimeoutMs = b.glibTimeoutMs

		timeoutMs = b.glibTimeoutMs
		if b.readyBeforePoll {
			timeoutMs = 0
		}
	} else {
		b.readyBeforePoll = false
		b.lastGSlice = nil
		b.LastGLibFDs = 0
		b.LastTimeoutMs = -1
		b.glibTimeoutMs = -1
		// Bound wait while another thread temporarily owns GMainContext so we
		// retry acquisition promptly without busy-spinning.
		const contendedCap = 5 * time.Millisecond
		if maxWait < 0 || maxWait > contendedCap {
			maxWait = contendedCap
		}
	}

	if maxWait >= 0 {
		ms64 := int64(maxWait / time.Millisecond)
		if ms64 > math.MaxInt32 {
			ms64 = math.MaxInt32
		}
		ms := int32(ms64)
		if maxWait > 0 && ms == 0 {
			ms = 1
		}
		if timeoutMs < 0 || ms < timeoutMs {
			timeoutMs = ms
		}
	}

	totalFDs := len(baseFDs) + n
	var pollSlice []unix.PollFd
	if totalFDs <= len(b.inlineUnix) {
		pollSlice = b.inlineUnix[:totalFDs]
	} else {
		usedHeap = true
		if cap(b.heapUnix) < totalFDs {
			b.heapUnix = make([]unix.PollFd, totalFDs)
		} else {
			b.heapUnix = b.heapUnix[:totalFDs]
		}
		pollSlice = b.heapUnix
	}
	b.LastUsedHeap = usedHeap
	if usedHeap {
		b.HeapFallbacks++
	}

	copy(pollSlice[:len(baseFDs)], baseFDs)
	for i := range n {
		pollSlice[len(baseFDs)+i] = unix.PollFd{
			Fd:     gSlice[i].Fd,
			Events: int16(gSlice[i].Events),
		}
	}

	var tsPtr *unix.Timespec
	if timeoutMs >= 0 {
		if timeoutMs == 0 {
			b.ts = unix.Timespec{}
		} else if maxWait >= 0 && (b.glibTimeoutMs < 0 || maxWait < time.Duration(b.glibTimeoutMs)*time.Millisecond) {
			b.ts = unix.NsecToTimespec(int64(maxWait))
		} else {
			b.ts = unix.NsecToTimespec(int64(timeoutMs) * int64(time.Millisecond))
		}
		tsPtr = &b.ts
	}

	b.PpollCalls++
	nReady, pollErr := b.poll(pollSlice, tsPtr)
	if pollErr != nil {
		for i := range baseFDs {
			baseFDs[i].Revents = 0
		}
		for i := range n {
			gSlice[i].Revents = 0
		}
		if pollErr != unix.EINTR {
			b.Release()
		}
		return nReady, pollErr
	}
	if nReady > 0 {
		b.PpollWakeups++
	}

	for i := range baseFDs {
		baseFDs[i].Revents = pollSlice[i].Revents
	}
	for i := range n {
		gSlice[i].Revents = uint16(pollSlice[len(baseFDs)+i].Revents)
	}
	return nReady, nil
}

// releaseOwned clears prepared state and acquired before invoking ops.Release
// so any synchronous reentrancy observed during ops.Release sees acquired == false
// while lease.dispatchOwner remains non-nil until Release returns or panics.
func (b *GLibPpollBridge) releaseOwned(lease *nativeDispatchLease) {
	defer lease.clearDispatchOwner(b)
	b.lastGSlice = nil
	b.readyBeforePoll = false
	if b.acquired {
		b.acquired = false
		if b.ops != nil {
			b.ops.Release(b.ctx)
		}
	}
}

// Release releases GMainContext ownership if still held from a PrepareAndPoll
// cycle that aborted before CheckAndDispatch. Reentrant calls during an active
// dispatch on the same GMainContext lease are ignored.
func (b *GLibPpollBridge) Release() {
	if b == nil {
		return
	}
	lease := b.leaseOrOwn()
	if lease.dispatchOwner != nil {
		return
	}
	if !b.acquired {
		b.lastGSlice = nil
		b.readyBeforePoll = false
		return
	}
	lease.enter()
	defer lease.leave()
	lease.dispatchOwner = b
	b.releaseOwned(lease)
}

// CheckAndDispatch checks the revents recorded by the preceding PrepareAndPoll,
// dispatches ready GLib sources, and releases GMainContext ownership.
func (b *GLibPpollBridge) CheckAndDispatch() {
	if b == nil {
		return
	}
	lease := b.leaseOrOwn()
	if lease.dispatchOwner != nil {
		return
	}
	if !b.acquired || b.ops == nil {
		b.acquired = false
		b.lastGSlice = nil
		b.readyBeforePoll = false
		return
	}
	lease.enter()
	defer lease.leave()
	lease.dispatchOwner = b
	defer b.releaseOwned(lease)

	n := len(b.lastGSlice)
	var gPtr *GPollFD
	if n > 0 {
		gPtr = &b.lastGSlice[0]
	}
	ready := b.ops.Check(b.ctx, b.maxPriority, gPtr, int32(n))
	if ready || b.readyBeforePoll {
		b.ops.Dispatch(b.ctx)
		b.DispatchCalls++
	}
}

// Iterate executes PrepareAndPoll followed immediately by CheckAndDispatch.
func (b *GLibPpollBridge) Iterate(baseFDs []unix.PollFd, maxWait time.Duration) (int, error) {
	if b == nil || b.leaseOrOwn().dispatchOwner != nil {
		return 0, platform.ErrUnsupported
	}
	_, err := b.PrepareAndPoll(baseFDs, maxWait)
	if err != nil && err != unix.EINTR {
		return 0, err
	}
	b.CheckAndDispatch()
	var baseReady int
	for i := range baseFDs {
		if baseFDs[i].Revents != 0 {
			baseReady++
		}
	}
	return baseReady, nil
}
