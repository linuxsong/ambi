//go:build linux && !android && (amd64 || arm64)

package linuxwpe

import (
	"errors"
	"math"
	"testing"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/unix"
)

type fakeGLibOps struct {
	readyBefore bool
	timeoutMs   int32
	fds         []GPollFD
	checkReady  bool
	acquireFail bool
	onDispatch  func()

	acquireCalls int
	releaseCalls int
	prepareCalls int
	queryCalls   int
	checkCalls   int
	checkedCount int32
	lastChecked  []GPollFD
	dispatched   int
	seq          []string
}

func (f *fakeGLibOps) Acquire(_ uintptr) bool {
	f.acquireCalls++
	f.seq = append(f.seq, "Acquire")
	return !f.acquireFail
}

func (f *fakeGLibOps) Prepare(_ uintptr, priority *int32) bool {
	f.prepareCalls++
	f.seq = append(f.seq, "Prepare")
	*priority = 0
	return f.readyBefore
}

func (f *fakeGLibOps) Query(_ uintptr, _ int32, timeoutMs *int32, out *GPollFD, nFDs int32) int32 {
	f.queryCalls++
	f.seq = append(f.seq, "Query")
	*timeoutMs = f.timeoutMs
	if len(f.fds) <= int(nFDs) && len(f.fds) > 0 {
		dst := unsafe.Slice(out, int(nFDs))
		copy(dst, f.fds)
	}
	return int32(len(f.fds))
}

func (f *fakeGLibOps) Check(_ uintptr, _ int32, fds *GPollFD, nFDs int32) bool {
	f.checkCalls++
	f.seq = append(f.seq, "Check")
	f.checkedCount = nFDs
	if nFDs > 0 && fds != nil {
		src := unsafe.Slice(fds, int(nFDs))
		f.lastChecked = append(f.lastChecked[:0], src...)
	} else {
		f.lastChecked = f.lastChecked[:0]
	}
	return f.checkReady
}

func (f *fakeGLibOps) Dispatch(_ uintptr) {
	f.dispatched++
	f.seq = append(f.seq, "Dispatch")
	if f.onDispatch != nil {
		f.onDispatch()
	}
}

func (f *fakeGLibOps) Release(_ uintptr) {
	f.releaseCalls++
	f.seq = append(f.seq, "Release")
}

func makeFakeFDs(n int, startFD int32) []GPollFD {
	out := make([]GPollFD, n)
	for i := range n {
		out[i] = GPollFD{Fd: startFD + int32(i), Events: uint16(unix.POLLIN)}
	}
	return out
}

func TestGLibPpollBridgeInlineCapAndHeapFallback(t *testing.T) {
	ops := &fakeGLibOps{timeoutMs: -1, checkReady: true}
	bridge := NewGLibPpollBridge(ops, 0x1234)
	var seenPollLen int
	var seenTimeout *unix.Timespec
	bridge.poll = func(fds []unix.PollFd, ts *unix.Timespec) (int, error) {
		seenPollLen = len(fds)
		if ts != nil {
			cp := *ts
			seenTimeout = &cp
		} else {
			seenTimeout = nil
		}
		if len(fds) > 0 {
			fds[0].Revents = unix.POLLIN
		}
		if len(fds) > 2 {
			fds[len(fds)-1].Revents = unix.POLLIN
		}
		return 2, nil
	}

	base := []unix.PollFd{
		{Fd: 3, Events: unix.POLLIN},
		{Fd: 4, Events: unix.POLLIN},
	}

	// Case 1: totalFDs == inlinePollFDCap (2 base + 14 GLib == 16) -> inline fast path.
	ops.fds = makeFakeFDs(inlinePollFDCap-len(base), 100)
	readyBase, err := bridge.Iterate(base, -1)
	if err != nil {
		t.Fatalf("cap iterate error: %v", err)
	}
	if readyBase != 1 || seenPollLen != inlinePollFDCap || bridge.LastUsedHeap || bridge.HeapFallbacks != 0 {
		t.Fatalf("cap path mismatch: readyBase=%d pollLen=%d usedHeap=%v fallbacks=%d",
			readyBase, seenPollLen, bridge.LastUsedHeap, bridge.HeapFallbacks)
	}
	if seenTimeout != nil || ops.dispatched != 1 || int(ops.checkedCount) != len(ops.fds) {
		t.Fatalf("cap dispatch mismatch: timeout=%v dispatched=%d checked=%d", seenTimeout, ops.dispatched, ops.checkedCount)
	}
	if ops.lastChecked[len(ops.lastChecked)-1].Revents != uint16(unix.POLLIN) {
		t.Fatalf("last GLib fd revents not propagated: %+v", ops.lastChecked[len(ops.lastChecked)-1])
	}

	// Case 2: totalFDs == inlinePollFDCap + 1 (2 base + 15 GLib == 17) -> heapUnix slow path.
	ops.fds = makeFakeFDs(inlinePollFDCap-len(base)+1, 200)
	if _, err := bridge.Iterate(base, 50*time.Millisecond); err != nil {
		t.Fatalf("cap+1 unix slow path error: %v", err)
	}
	if !bridge.LastUsedHeap || seenPollLen != inlinePollFDCap+1 || bridge.HeapFallbacks != 1 {
		t.Fatalf("cap+1 unix slow path not hit: usedHeap=%v pollLen=%d fallbacks=%d",
			bridge.LastUsedHeap, seenPollLen, bridge.HeapFallbacks)
	}
	if seenTimeout == nil || seenTimeout.Nsec != 50*int64(time.Millisecond) {
		t.Fatalf("maxWait timeout = %+v, want 50ms", seenTimeout)
	}

	// Case 3: GLib fds alone == inlinePollFDCap + 1 (17) -> heapGPoll re-query + heapUnix slow path.
	ops.queryCalls = 0
	ops.fds = makeFakeFDs(inlinePollFDCap+1, 300)
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatalf("glib cap+1 slow path error: %v", err)
	}
	if ops.queryCalls != 2 || !bridge.LastUsedHeap || seenPollLen != len(base)+inlinePollFDCap+1 {
		t.Fatalf("glib cap+1 slow path mismatch: queryCalls=%d usedHeap=%v pollLen=%d",
			ops.queryCalls, bridge.LastUsedHeap, seenPollLen)
	}

	// Case 4: Dynamic growth beyond initial heap cap (17 -> 33) and subsequent shrink back to inline.
	ops.queryCalls = 0
	ops.fds = makeFakeFDs(inlinePollFDCap*2+1, 400)
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatalf("growth slow path error: %v", err)
	}
	if ops.queryCalls != 2 || seenPollLen != len(base)+inlinePollFDCap*2+1 {
		t.Fatalf("growth mismatch: queryCalls=%d pollLen=%d", ops.queryCalls, seenPollLen)
	}

	// Re-run at 20 fds -> reuses existing heapGPoll/heapUnix capacity without reallocating.
	ops.fds = makeFakeFDs(inlinePollFDCap+4, 450)
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatalf("heap reuse error: %v", err)
	}
	if !bridge.LastUsedHeap || seenPollLen != len(base)+inlinePollFDCap+4 {
		t.Fatalf("heap reuse mismatch: usedHeap=%v pollLen=%d", bridge.LastUsedHeap, seenPollLen)
	}

	// Shrink back to <= inlinePollFDCap -> returns cleanly to inline path.
	ops.fds = makeFakeFDs(4, 500)
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatalf("shrink back error: %v", err)
	}
	if bridge.LastUsedHeap || seenPollLen != len(base)+4 {
		t.Fatalf("shrink did not return to inline: usedHeap=%v pollLen=%d", bridge.LastUsedHeap, seenPollLen)
	}
}

func TestGLibPpollBridgeTimeoutsErrorsAndZeroAllocs(t *testing.T) {
	ops := &fakeGLibOps{timeoutMs: 25, checkReady: false}
	bridge := NewGLibPpollBridge(ops, 0x5678)
	var lastTS unix.Timespec
	var hasTS bool
	var pollErr error
	bridge.poll = func(fds []unix.PollFd, ts *unix.Timespec) (int, error) {
		if ts != nil {
			lastTS = *ts
			hasTS = true
		} else {
			hasTS = false
		}
		return 0, pollErr
	}

	base := []unix.PollFd{{Fd: 3, Events: unix.POLLIN}}
	ops.fds = makeFakeFDs(3, 10)

	// Sub-millisecond positive maxWait clamps to non-zero timeout (never busy-spins at 0).
	if _, err := bridge.Iterate(base, 200*time.Microsecond); err != nil {
		t.Fatal(err)
	}
	if !hasTS || lastTS.Nsec != 200*int64(time.Microsecond) {
		t.Fatalf("sub-ms maxWait = (%v, %+v), want 200us", hasTS, lastTS)
	}

	// GLib timeout shorter than maxWait wins.
	if _, err := bridge.Iterate(base, 500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !hasTS || lastTS.Nsec != 25*int64(time.Millisecond) {
		t.Fatalf("glib timeout = (%v, %+v), want 25ms", hasTS, lastTS)
	}

	// readyBeforePoll forces 0 timeout and still dispatches even when Check is false.
	ops.readyBefore = true
	ops.dispatched = 0
	if _, err := bridge.Iterate(base, 500*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !hasTS || lastTS.Sec != 0 || lastTS.Nsec != 0 || ops.dispatched != 1 {
		t.Fatalf("readyBeforePoll: hasTS=%v ts=%+v dispatched=%d", hasTS, lastTS, ops.dispatched)
	}
	ops.readyBefore = false

	// EINTR is ignored and still runs CheckAndDispatch; non-EINTR error is returned.
	pollErr = unix.EINTR
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatalf("EINTR returned error: %v", err)
	}
	pollErr = errors.New("boom")
	if _, err := bridge.Iterate(base, -1); err == nil {
		t.Fatal("expected non-EINTR poll error")
	}
	pollErr = nil

	// Large maxWait values (>= 24.85 days / math.MaxInt32 ms) clamp to math.MaxInt32
	// instead of overflowing int32 negative/zero and overriding shorter GLib timeouts.
	const maxInt32Ms = time.Duration(math.MaxInt32) * time.Millisecond
	largeCases := []struct {
		name      string
		glibMs    int32
		maxWait   time.Duration
		wantSec   int64
		wantNsec  int64
		wantExact bool
	}{
		{
			name:      "glib_short_wins_at_cap",
			glibMs:    15,
			maxWait:   maxInt32Ms,
			wantNsec:  15 * int64(time.Millisecond),
			wantExact: true,
		},
		{
			name:      "glib_short_wins_above_cap_negative_overflow",
			glibMs:    15,
			maxWait:   maxInt32Ms + time.Millisecond,
			wantNsec:  15 * int64(time.Millisecond),
			wantExact: true,
		},
		{
			name:      "glib_short_wins_at_25_days",
			glibMs:    15,
			maxWait:   25 * 24 * time.Hour,
			wantNsec:  15 * int64(time.Millisecond),
			wantExact: true,
		},
		{
			name:      "glib_short_wins_at_uint32_wrap_zero",
			glibMs:    25,
			maxWait:   time.Duration(1<<32) * time.Millisecond,
			wantNsec:  25 * int64(time.Millisecond),
			wantExact: true,
		},
		{
			name:      "glib_short_wins_at_max_duration",
			glibMs:    10,
			maxWait:   math.MaxInt64,
			wantNsec:  10 * int64(time.Millisecond),
			wantExact: true,
		},
		{
			name:      "glib_infinite_preserves_full_maxWait",
			glibMs:    -1,
			maxWait:   25 * 24 * time.Hour,
			wantExact: false,
		},
		{
			name:      "glib_infinite_preserves_max_duration",
			glibMs:    -1,
			maxWait:   math.MaxInt64,
			wantExact: false,
		},
	}
	for _, tc := range largeCases {
		ops.timeoutMs = tc.glibMs
		hasTS = false
		if _, err := bridge.Iterate(base, tc.maxWait); err != nil {
			t.Fatalf("%s iterate err: %v", tc.name, err)
		}
		if !hasTS {
			t.Fatalf("%s produced nil Timespec (infinite poll)", tc.name)
		}
		if tc.wantExact {
			if lastTS.Sec != tc.wantSec || lastTS.Nsec != tc.wantNsec {
				t.Fatalf("%s ts = %+v, want {%d %d}", tc.name, lastTS, tc.wantSec, tc.wantNsec)
			}
		} else {
			wantTS := unix.NsecToTimespec(int64(tc.maxWait))
			if lastTS != wantTS {
				t.Fatalf("%s ts = %+v, want %+v", tc.name, lastTS, wantTS)
			}
		}
	}
	ops.timeoutMs = 25

	// Steady-state inline path performs 0 heap allocations.
	allocs := testing.AllocsPerRun(50, func() {
		_, _ = bridge.PrepareAndPoll(base, 10*time.Millisecond)
		bridge.CheckAndDispatch()
	})
	if allocs != 0 {
		t.Fatalf("steady-state PrepareAndPoll+CheckAndDispatch allocs = %v, want 0", allocs)
	}
	if ops.acquireCalls != ops.releaseCalls {
		t.Fatalf("unbalanced Acquire/Release: acquire=%d release=%d", ops.acquireCalls, ops.releaseCalls)
	}
}

func TestGLibPpollBridgeAcquireReleaseAndContention(t *testing.T) {
	ops := &fakeGLibOps{timeoutMs: -1, checkReady: true, fds: makeFakeFDs(1, 50)}
	bridge := NewGLibPpollBridge(ops, 0x9999)
	var pollErr error
	var lastTS *unix.Timespec
	bridge.poll = func(fds []unix.PollFd, ts *unix.Timespec) (int, error) {
		if ts != nil {
			cp := *ts
			lastTS = &cp
		} else {
			lastTS = nil
		}
		if pollErr != nil {
			return 0, pollErr
		}
		return 1, nil
	}
	base := []unix.PollFd{{Fd: 3, Events: unix.POLLIN}}

	// 1. Normal Iterate acquires before Prepare/Query and releases after Dispatch.
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatal(err)
	}
	wantSeq := []string{"Acquire", "Prepare", "Query", "Check", "Dispatch", "Release"}
	if len(ops.seq) != len(wantSeq) {
		t.Fatalf("seq = %v, want %v", ops.seq, wantSeq)
	}
	for i, w := range wantSeq {
		if ops.seq[i] != w {
			t.Fatalf("seq[%d] = %s, want %s (full=%v)", i, ops.seq[i], w, ops.seq)
		}
	}

	// 2. Non-EINTR poll error releases ownership immediately without Check/Dispatch.
	ops.seq = nil
	pollErr = errors.New("poll failed")
	if _, err := bridge.Iterate(base, -1); err == nil {
		t.Fatal("expected poll error")
	}
	if ops.acquireCalls != ops.releaseCalls || ops.checkCalls != 1 {
		t.Fatalf("after error: acquire=%d release=%d checkCalls=%d", ops.acquireCalls, ops.releaseCalls, ops.checkCalls)
	}

	// 3. Aborted PrepareAndPoll followed by Release() balances ownership idempotently.
	pollErr = nil
	ops.seq = nil
	if _, err := bridge.PrepareAndPoll(base, -1); err != nil {
		t.Fatal(err)
	}
	bridge.Release()
	bridge.Release()
	if ops.acquireCalls != ops.releaseCalls {
		t.Fatalf("after Release(): acquire=%d release=%d", ops.acquireCalls, ops.releaseCalls)
	}

	// 4. Contended Acquire (returns false) skips Prepare/Query/Check/Dispatch/Release
	// and bounds infinite wait so we retry acquiring promptly.
	ops.acquireFail = true
	ops.seq = nil
	prevPrepare, prevQuery, prevCheck, prevDispatch, prevRelease := ops.prepareCalls, ops.queryCalls, ops.checkCalls, ops.dispatched, ops.releaseCalls
	if _, err := bridge.Iterate(base, -1); err != nil {
		t.Fatal(err)
	}
	if ops.prepareCalls != prevPrepare || ops.queryCalls != prevQuery ||
		ops.checkCalls != prevCheck || ops.dispatched != prevDispatch || ops.releaseCalls != prevRelease {
		t.Fatalf("contended Acquire ran GLib ops: seq=%v", ops.seq)
	}
	if lastTS == nil || lastTS.Nsec > 5*int64(time.Millisecond) {
		t.Fatalf("contended timeout = %+v, want <= 5ms", lastTS)
	}

	// 5. Nil bridge, nil ops, and nil poll function degrade safely without panic.
	var nilBridge *GLibPpollBridge
	if _, err := nilBridge.PrepareAndPoll(base, -1); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("nilBridge.PrepareAndPoll err = %v, want ErrUnsupported", err)
	}
	if _, err := nilBridge.Iterate(base, -1); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("nilBridge.Iterate err = %v, want ErrUnsupported", err)
	}
	nilBridge.CheckAndDispatch()
	nilBridge.Release()

	nilOpsBridge := NewGLibPpollBridge(nil, 1)
	if _, err := nilOpsBridge.PrepareAndPoll(base, -1); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("nilOpsBridge.PrepareAndPoll err = %v, want ErrUnsupported", err)
	}
	nilOpsBridge.acquired = true
	nilOpsBridge.CheckAndDispatch()
	nilOpsBridge.acquired = true
	nilOpsBridge.Release()

	nilPollBridge := &GLibPpollBridge{ops: ops, ctx: 1}
	if _, err := nilPollBridge.PrepareAndPoll(base, -1); !errors.Is(err, platform.ErrUnsupported) {
		t.Fatalf("nilPollBridge.PrepareAndPoll err = %v, want ErrUnsupported", err)
	}
}
