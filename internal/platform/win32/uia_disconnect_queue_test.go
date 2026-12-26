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
	if q.len() != 2 || q.quarantinedLen() != 0 || addRefCalls != 2 {
		t.Fatalf("len=%d quarantine=%d addRefCalls=%d, want 2/0/2", q.len(), q.quarantinedLen(), addRefCalls)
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

	if flushed, deferred := q.flush(func() bool { return true }, nil, nil); flushed != 0 || !deferred || q.len() != 2 {
		t.Fatalf("nil disconnect = (%d, %v) len=%d", flushed, deferred, q.len())
	}

	safe := false
	if flushed, deferred := q.flush(func() bool { return safe }, func(uintptr) uint32 {
		t.Fatal("disconnect called outside safe point")
		return hrUIASOK
	}, nil); flushed != 0 || !deferred || q.len() != 2 {
		t.Fatalf("unsafe flush = (%d, %v) len=%d", flushed, deferred, q.len())
	}

	// Reentrant flush and drainAfterDisconnectAll inside disconnect must be no-ops.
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
				if got := q.drainAfterDisconnectAll(func(uintptr) {
					t.Fatal("reentrant drainAfterDisconnectAll released entries")
				}); got != 0 {
					t.Errorf("reentrant drainAfterDisconnectAll = %d, want 0", got)
				}
			}
			return hrUIASOK
		},
		func(base uintptr) { released = append(released, base) },
	)
	if !reentered || flushed != 2 || deferred || q.len() != 0 || q.quarantinedLen() != 0 {
		t.Fatalf("after flush: reentered=%v flushed=%d deferred=%v len=%d quarantine=%d",
			reentered, flushed, deferred, q.len(), q.quarantinedLen())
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

func TestUIADisconnectQueueRetryConfirmedAndQuarantineHRESULTs(t *testing.T) {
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
			if flushed != 0 || !deferred || q.len() != 1 || q.quarantinedLen() != 0 || released != 0 || attempt != 1 {
				t.Fatalf("retry %s: flushed=%d deferred=%v len=%d q=%d released=%d attempt=%d",
					tc.name, flushed, deferred, q.len(), q.quarantinedLen(), released, attempt)
			}
			flushed, deferred = q.flush(
				func() bool { return true },
				func(uintptr) uint32 { return hrUIASOK },
				func(uintptr) { released++ },
			)
			if flushed != 1 || deferred || q.len() != 0 || q.quarantinedLen() != 0 || released != 1 {
				t.Fatalf("drain after %s: flushed=%d deferred=%v len=%d q=%d released=%d",
					tc.name, flushed, deferred, q.len(), q.quarantinedLen(), released)
			}
		})
	}

	confirmedCases := []struct {
		name string
		hr   uint32
	}{
		{"s_ok", hrUIASOK},
		{"s_false", hrUIASFalse},
		{"disconnected", hrUIADisconnected},
		{"element_not_available", hrUIAElementNotAvailable},
		{"obj_not_connected", hrUIAObjNotConnected},
	}
	for _, tc := range confirmedCases {
		t.Run("confirmed/"+tc.name, func(t *testing.T) {
			var q uiaDisconnectQueue
			q.enqueue(0x4000, func(uintptr) uint32 { return 2 })
			released := 0
			flushed, deferred := q.flush(
				func() bool { return true },
				func(uintptr) uint32 { return tc.hr },
				func(uintptr) { released++ },
			)
			if flushed != 1 || deferred || q.len() != 0 || q.quarantinedLen() != 0 || released != 1 {
				t.Fatalf("confirmed %s: flushed=%d deferred=%v len=%d q=%d released=%d",
					tc.name, flushed, deferred, q.len(), q.quarantinedLen(), released)
			}
		})
	}

	quarantineCases := []struct {
		name string
		hr   uint32
	}{
		{"rpc_e_fault", hrUIAFault},
		{"e_fail", 0x80004005},
		{"e_outofmemory", 0x8007000E},
	}
	for _, tc := range quarantineCases {
		t.Run("quarantine/"+tc.name, func(t *testing.T) {
			var q uiaDisconnectQueue
			q.enqueue(0x4100, func(uintptr) uint32 { return 2 })
			q.enqueue(0x4200, func(uintptr) uint32 { return 2 })
			var released []uintptr
			flushed, deferred := q.flush(
				func() bool { return true },
				func(base uintptr) uint32 {
					if base == 0x4100 {
						return tc.hr
					}
					return hrUIASOK
				},
				func(base uintptr) { released = append(released, base) },
			)
			if flushed != 1 || deferred || q.len() != 0 || q.quarantinedLen() != 1 {
				t.Fatalf("quarantine %s: flushed=%d deferred=%v len=%d q=%d",
					tc.name, flushed, deferred, q.len(), q.quarantinedLen())
			}
			if !reflect.DeepEqual(released, []uintptr{0x4200}) {
				t.Fatalf("quarantine %s released = %x, want [4200]", tc.name, released)
			}
		})
	}
}

func TestUIADisconnectQueueCallRejectedQuarantinesAndContinues(t *testing.T) {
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
		if flushed != 0 || !deferred || q.len() != 2 || q.quarantinedLen() != 0 || len(released) != 0 || q.callRejectedRetries != i {
			t.Fatalf("attempt %d: flushed=%d deferred=%v len=%d q=%d released=%v retries=%d",
				i, flushed, deferred, q.len(), q.quarantinedLen(), released, q.callRejectedRetries)
		}
	}

	// Attempt 9 moves 0x5000 to quarantine without releasing it, resets retries,
	// does not return deferred, and immediately drains 0x6000 on S_OK.
	var seen []uintptr
	flushed, deferred := q.flush(
		func() bool { return true },
		func(base uintptr) uint32 {
			seen = append(seen, base)
			if base == 0x5000 {
				return hrUIACallRejected
			}
			return hrUIASOK
		},
		func(base uintptr) { released = append(released, base) },
	)
	if flushed != 1 || deferred || q.len() != 0 || q.quarantinedLen() != 1 || q.callRejectedRetries != 0 {
		t.Fatalf("overflow attempt: flushed=%d deferred=%v len=%d q=%d retries=%d",
			flushed, deferred, q.len(), q.quarantinedLen(), q.callRejectedRetries)
	}
	if !reflect.DeepEqual(seen, []uintptr{0x5000, 0x6000}) {
		t.Fatalf("seen = %x, want [5000 6000]", seen)
	}
	if !reflect.DeepEqual(released, []uintptr{0x6000}) {
		t.Fatalf("released = %x, want [6000]", released)
	}
	if q.quarantine[0] != 0x5000 {
		t.Fatalf("quarantine[0] = %#x, want 0x5000", q.quarantine[0])
	}
}

func TestUIADisconnectQueueDrainAfterDisconnectAll(t *testing.T) {
	var empty uiaDisconnectQueue
	empty.callRejectedRetries = 3
	if got := empty.drainAfterDisconnectAll(func(uintptr) { t.Fatal("empty drain released") }); got != 0 || empty.callRejectedRetries != 0 {
		t.Fatalf("empty drain = %d retries=%d, want 0/0", got, empty.callRejectedRetries)
	}

	var q uiaDisconnectQueue
	q.enqueue(0x7100, func(uintptr) uint32 { return 2 })
	q.enqueue(0x7200, func(uintptr) uint32 { return 2 })
	// Quarantine 0x7100 via RPC_E_FAULT and leave 0x7200 queued in items.
	flushed, deferred := q.flush(
		func() bool { return true },
		func(base uintptr) uint32 {
			if base == 0x7100 {
				return hrUIAFault
			}
			return hrUIACantCalloutInInputSyncCall
		},
		nil,
	)
	if flushed != 0 || !deferred || q.len() != 1 || q.quarantinedLen() != 1 {
		t.Fatalf("setup: flushed=%d deferred=%v len=%d q=%d", flushed, deferred, q.len(), q.quarantinedLen())
	}

	var released []uintptr
	drained := q.drainAfterDisconnectAll(func(base uintptr) {
		released = append(released, base)
		// Reentrant drain during release must release nothing a second time.
		if extra := q.drainAfterDisconnectAll(func(uintptr) {
			t.Fatal("double release during reentrant drainAfterDisconnectAll")
		}); extra != 0 {
			t.Errorf("reentrant drain returned %d, want 0", extra)
		}
	})
	if drained != 2 || q.len() != 0 || q.quarantinedLen() != 0 || q.callRejectedRetries != 0 {
		t.Fatalf("drained=%d len=%d q=%d retries=%d, want 2/0/0/0", drained, q.len(), q.quarantinedLen(), q.callRejectedRetries)
	}
	if !reflect.DeepEqual(released, []uintptr{0x7200, 0x7100}) {
		t.Fatalf("released = %x, want [7200 7100]", released)
	}
	for i, v := range q.items[:cap(q.items)] {
		if v != 0 {
			t.Fatalf("items backing[%d] = %#x, want 0", i, v)
		}
	}
	for i, v := range q.quarantine[:cap(q.quarantine)] {
		if v != 0 {
			t.Fatalf("quarantine backing[%d] = %#x, want 0", i, v)
		}
	}
}

func TestUIARetryStateFinishAndTokenGuards(t *testing.T) {
	var s uiaRetryState
	if uiaShouldDeferRetry(false, false) {
		t.Fatal("expected false when neither phase is blocked")
	}
	if !uiaShouldDeferRetry(true, false) || !uiaShouldDeferRetry(false, true) || !uiaShouldDeferRetry(true, true) {
		t.Fatal("expected true when either phase is blocked")
	}

	// Clearing an unarmed state is a no-op and does not advance token.
	s.clear()
	if s.armed || s.token != 0 {
		t.Fatalf("clear unarmed mutated state: %+v", s)
	}

	// Events blocked arms once; disconnect blocked while already armed does not re-schedule.
	tok1, sched1 := s.finish(true, false, true)
	if !sched1 || tok1 != 1 || !s.armed {
		t.Fatalf("first arm = (%d, %v) state=%+v", tok1, sched1, s)
	}
	if tok2, sched2 := s.finish(false, true, true); sched2 || tok2 != tok1 || !s.armed {
		t.Fatalf("idempotent arm = (%d, %v) state=%+v", tok2, sched2, s)
	}

	// Unblocked flush with pending work (e.g. deferred by uiBusy/inFrame) keeps existing arm intact.
	if tok, sched := s.finish(false, false, true); sched || tok != 0 || !s.armed || s.token != tok1 {
		t.Fatalf("unblocked pending finish = (%d, %v) state=%+v", tok, sched, s)
	}

	// Fully drained flush clears arm and invalidates old token.
	if tok, sched := s.finish(false, false, false); sched || tok != 0 || s.armed || s.token != tok1+1 {
		t.Fatalf("drained finish = (%d, %v) state=%+v", tok, sched, s)
	}
	if s.consume(tok1) {
		t.Fatal("stale token was consumed after clear")
	}

	// Re-arm and consume matching token vs wrong token.
	tok3, sched3 := s.finish(false, true, true)
	if !sched3 || tok3 == tok1 || !s.armed {
		t.Fatalf("re-arm = (%d, %v) state=%+v", tok3, sched3, s)
	}
	if s.consume(tok3 + 1) {
		t.Fatal("mismatched token was consumed")
	}
	if !s.consume(tok3) || s.armed {
		t.Fatalf("matching token consume failed: state=%+v", s)
	}
	if s.consume(tok3) {
		t.Fatal("double consume succeeded")
	}
}

func TestUIADisconnectQueueVisitAll(t *testing.T) {
	var q uiaDisconnectQueue
	addRefOK := func(uintptr) uint32 { return 2 }
	q.visitAll(nil)

	q.enqueue(0x1001, addRefOK)
	q.enqueue(0x1002, addRefOK)
	// Move 0x1001 into quarantine and leave 0x1002 queued.
	q.flush(
		func() bool { return q.quarantinedLen() == 0 },
		func(uintptr) uint32 { return hrUIAFault },
		nil,
	)

	var seen []uintptr
	q.visitAll(func(base uintptr) { seen = append(seen, base) })
	want := []uintptr{0x1002, 0x1001}
	if !reflect.DeepEqual(seen, want) {
		t.Fatalf("visitAll = %v, want %v", seen, want)
	}
	if q.len() != 1 || q.quarantinedLen() != 1 {
		t.Fatalf("visitAll mutated queue: len=%d quar=%d", q.len(), q.quarantinedLen())
	}
}
