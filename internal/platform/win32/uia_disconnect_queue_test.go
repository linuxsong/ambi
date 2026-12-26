package win32

import (
	"reflect"
	"testing"
)

func TestUIADisconnectQueueEnqueueGuards(t *testing.T) {
	var q uiaDisconnectQueue
	addRefCalls := 0
	addRefOK := func(uintptr) uint32 {
		addRefCalls++
		return 2
	}
	if q.enqueue(0, addRefOK) {
		t.Fatal("enqueue(0) succeeded")
	}
	if q.enqueue(0x1000, nil) {
		t.Fatal("enqueue(nil addRef) succeeded")
	}
	if q.enqueue(0x1000, func(uintptr) uint32 { return 0 }) {
		t.Fatal("enqueue with dead refcount succeeded")
	}
	if !q.enqueue(0x1000, addRefOK) || !q.enqueue(0x2000, addRefOK) {
		t.Fatal("enqueue valid entries failed")
	}
	if q.len() != 2 || addRefCalls != 2 {
		t.Fatalf("len=%d addRefCalls=%d, want 2/2", q.len(), addRefCalls)
	}
}

func TestUIADisconnectQueueSafePointAndReentrancy(t *testing.T) {
	var q uiaDisconnectQueue
	q.enqueue(0x1110, func(uintptr) uint32 { return 2 })
	q.enqueue(0x2220, func(uintptr) uint32 { return 2 })

	if flushed, deferred := q.flush(nil, func(uintptr) uint32 {
		t.Fatal("disconnect called without safePoint")
		return hrUIASOK
	}, nil); flushed != 0 || !deferred || q.len() != 2 {
		t.Fatalf("nil safePoint = (%d, %v) len=%d", flushed, deferred, q.len())
	}

	safe := false
	if flushed, deferred := q.flush(func() bool { return safe }, func(uintptr) uint32 {
		t.Fatal("disconnect called outside safe point")
		return hrUIASOK
	}, nil); flushed != 0 || !deferred || q.len() != 2 {
		t.Fatalf("unsafe flush = (%d, %v) len=%d", flushed, deferred, q.len())
	}

	// Reentrant flush inside disconnect must defer without disturbing the head item.
	safe = true
	reentered := false
	var released []uintptr
	flushed, deferred := q.flush(
		func() bool { return safe },
		func(base uintptr) uint32 {
			if base == 0x1110 && !reentered {
				reentered = true
				rf, rd := q.flush(func() bool { return true }, func(uintptr) uint32 {
					t.Fatal("reentrant disconnect ran")
					return hrUIASOK
				}, nil)
				if rf != 0 || !rd {
					t.Errorf("reentrant flush = (%d, %v), want (0, true)", rf, rd)
				}
			}
			return hrUIASOK
		},
		func(base uintptr) { released = append(released, base) },
	)
	if !reentered || flushed != 2 || deferred || q.len() != 0 {
		t.Fatalf("after flush: reentered=%v flushed=%d deferred=%v len=%d", reentered, flushed, deferred, q.len())
	}
	if !reflect.DeepEqual(released, []uintptr{0x1110, 0x2220}) {
		t.Fatalf("released = %x, want [1110 2220]", released)
	}
	// Backing array slots must be zeroed when drained so stale pointers are dropped.
	backing := q.items[:cap(q.items)]
	for i, v := range backing {
		if v != 0 {
			t.Fatalf("backing[%d] = %#x, want 0", i, v)
		}
	}
}

func TestUIADisconnectQueueRetryableAndTerminalHRESULTs(t *testing.T) {
	retryCases := []struct {
		name string
		hr   uint32
	}{
		{"in_input_sync_call", hrUIACantCalloutInInputSyncCall},
		{"in_async_call", hrUIACantCalloutInAsyncCall},
		{"in_external_call", hrUIACantCalloutInExternalCall},
	}
	for _, tc := range retryCases {
		t.Run("retry/"+tc.name, func(t *testing.T) {
			var q uiaDisconnectQueue
			q.enqueue(0x3000, func(uintptr) uint32 { return 2 })
			attempt := 0
			released := 0
			flushed, deferred := q.flush(
				func() bool { return true },
				func(uintptr) uint32 {
					attempt++
					return tc.hr
				},
				func(uintptr) { released++ },
			)
			if flushed != 0 || !deferred || q.len() != 1 || released != 0 || attempt != 1 {
				t.Fatalf("retry %s: flushed=%d deferred=%v len=%d released=%d attempt=%d",
					tc.name, flushed, deferred, q.len(), released, attempt)
			}
			flushed, deferred = q.flush(
				func() bool { return true },
				func(uintptr) uint32 { return hrUIASOK },
				func(uintptr) { released++ },
			)
			if flushed != 1 || deferred || q.len() != 0 || released != 1 {
				t.Fatalf("drain after %s: flushed=%d deferred=%v len=%d released=%d",
					tc.name, flushed, deferred, q.len(), released)
			}
		})
	}

	terminalCases := []struct {
		name string
		hr   uint32
	}{
		{"s_ok", hrUIASOK},
		{"s_false", hrUIASFalse},
		{"disconnected", hrUIADisconnected},
		{"element_not_available", hrUIAElementNotAvailable},
		{"obj_not_connected", hrUIAObjNotConnected},
		{"rpc_e_fault", hrUIAFault},
		{"unknown_failure", 0x80004005},
	}
	for _, tc := range terminalCases {
		t.Run("terminal/"+tc.name, func(t *testing.T) {
			var q uiaDisconnectQueue
			q.enqueue(0x4000, func(uintptr) uint32 { return 2 })
			released := 0
			flushed, deferred := q.flush(
				func() bool { return true },
				func(uintptr) uint32 { return tc.hr },
				func(uintptr) { released++ },
			)
			if flushed != 1 || deferred || q.len() != 0 || released != 1 {
				t.Fatalf("terminal %s: flushed=%d deferred=%v len=%d released=%d",
					tc.name, flushed, deferred, q.len(), released)
			}
		})
	}
}

func TestUIADisconnectQueueCallRejectedBoundedRetriesAndReset(t *testing.T) {
	var q uiaDisconnectQueue
	q.enqueue(0x5000, func(uintptr) uint32 { return 2 })
	q.enqueue(0x6000, func(uintptr) uint32 { return 2 })

	var released []uintptr
	for i := uint8(1); i <= uiaMaxCallRejectedRetries; i++ {
		flushed, deferred := q.flush(
			func() bool { return true },
			func(base uintptr) uint32 {
				if base != 0x5000 {
					t.Fatalf("attempt %d hit wrong base %#x", i, base)
				}
				return hrUIACallRejected
			},
			func(base uintptr) { released = append(released, base) },
		)
		if flushed != 0 || !deferred || q.len() != 2 || len(released) != 0 || q.callRejectedRetries != i {
			t.Fatalf("attempt %d: flushed=%d deferred=%v len=%d released=%v retries=%d",
				i, flushed, deferred, q.len(), released, q.callRejectedRetries)
		}
	}

	// Attempt 9 exceeds the retry budget: pop 0x5000, reset retries, and defer 0x6000 on its own retry #1.
	flushed, deferred := q.flush(
		func() bool { return true },
		func(uintptr) uint32 { return hrUIACallRejected },
		func(base uintptr) { released = append(released, base) },
	)
	if flushed != 1 || !deferred || q.len() != 1 || q.callRejectedRetries != 1 {
		t.Fatalf("overflow attempt: flushed=%d deferred=%v len=%d retries=%d",
			flushed, deferred, q.len(), q.callRejectedRetries)
	}
	if !reflect.DeepEqual(released, []uintptr{0x5000}) {
		t.Fatalf("released = %x, want [5000]", released)
	}
	if q.items[0] != 0x6000 {
		t.Fatalf("remaining head = %#x, want 0x6000", q.items[0])
	}
	// Ensure 0x6000 still gets its full remaining retries cleanly, then drains on S_OK.
	flushed, deferred = q.flush(
		func() bool { return true },
		func(base uintptr) uint32 {
			if base != 0x6000 {
				t.Fatalf("unexpected base %#x", base)
			}
			return hrUIASOK
		},
		func(base uintptr) { released = append(released, base) },
	)
	if flushed != 1 || deferred || q.len() != 0 || q.callRejectedRetries != 0 {
		t.Fatalf("final drain: flushed=%d deferred=%v len=%d retries=%d",
			flushed, deferred, q.len(), q.callRejectedRetries)
	}
	if !reflect.DeepEqual(released, []uintptr{0x5000, 0x6000}) {
		t.Fatalf("final released = %x, want [5000 6000]", released)
	}
}
