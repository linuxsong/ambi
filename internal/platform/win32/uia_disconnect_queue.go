package win32

const (
	hrUIASOK                        uint32 = 0x00000000
	hrUIASFalse                     uint32 = 0x00000001
	hrUIACallRejected               uint32 = 0x80010001
	hrUIACantCalloutInAsyncCall     uint32 = 0x80010004
	hrUIACantCalloutInExternalCall  uint32 = 0x80010005
	hrUIAFault                      uint32 = 0x80010104
	hrUIADisconnected               uint32 = 0x80010108
	hrUIACantCalloutInInputSyncCall uint32 = 0x8001010D
	hrUIAObjNotConnected            uint32 = 0x800401FD
	hrUIAElementNotAvailable        uint32 = 0x80040201

	uiaMaxCallRejectedRetries uint8 = 8
)

// uiaDisconnectQueue holds canonical provider base pointers waiting for
// UiaDisconnectProvider at a safe point on the UI/STA thread. Each queued entry
// owns an independent COM reference acquired before the server drops its own
// authoritative reference so CoTaskMemFree cannot run before disconnect returns.
// Entries whose disconnect HRESULT does not confirm disconnection are moved to
// quarantine with their strong reference retained until process teardown calls
// drainAfterDisconnectAll following UiaDisconnectAllProviders.
type uiaDisconnectQueue struct {
	items               []uintptr
	quarantine          []uintptr
	flushing            bool
	callRejectedRetries uint8
}

func (q *uiaDisconnectQueue) len() int {
	return len(q.items)
}

func (q *uiaDisconnectQueue) quarantinedLen() int {
	return len(q.quarantine)
}

// visitAll invokes fn for every queued and quarantined provider base without
// mutating either slice. Callers must not enqueue or drain reentrantly.
func (q *uiaDisconnectQueue) visitAll(fn func(uintptr)) {
	if fn == nil {
		return
	}
	for _, base := range q.items {
		fn(base)
	}
	for _, base := range q.quarantine {
		fn(base)
	}
}

func (q *uiaDisconnectQueue) enqueue(base uintptr, addRef func(uintptr) uint32) bool {
	if base == 0 || addRef == nil || addRef(base) == 0 {
		return false
	}
	q.items = append(q.items, base)
	return true
}

func isUnboundedRetryableUIADisconnectHR(hr uint32) bool {
	return hr == hrUIACantCalloutInInputSyncCall ||
		hr == hrUIACantCalloutInAsyncCall ||
		hr == hrUIACantCalloutInExternalCall
}

// isConfirmedUIADisconnectHR defines the closed whitelist of HRESULTs that
// confirm UIA no longer holds live references to the provider.
func isConfirmedUIADisconnectHR(hr uint32) bool {
	return hr == hrUIASOK ||
		hr == hrUIASFalse ||
		hr == hrUIADisconnected ||
		hr == hrUIAElementNotAvailable ||
		hr == hrUIAObjNotConnected
}

// flush drains queued providers sequentially while inSafePoint reports true.
// Retryable HRESULTs leave the head entry and its strong reference intact and
// return deferred=true. Confirmed disconnects pop and release the strong
// reference and increment flushed. Any other failure (including
// RPC_E_CALL_REJECTED past uiaMaxCallRejectedRetries) moves the entry into
// quarantine with its strong reference retained and continues immediately.
func (q *uiaDisconnectQueue) flush(
	inSafePoint func() bool,
	disconnect func(uintptr) uint32,
	release func(uintptr),
) (flushed int, deferred bool) {
	if q.flushing {
		return 0, true
	}
	q.flushing = true
	defer func() { q.flushing = false }()

	for len(q.items) > 0 {
		if inSafePoint == nil || disconnect == nil || !inSafePoint() {
			return flushed, true
		}
		base := q.items[0]
		hr := disconnect(base)
		if isUnboundedRetryableUIADisconnectHR(hr) {
			return flushed, true
		}
		if hr == hrUIACallRejected && q.callRejectedRetries < uiaMaxCallRejectedRetries {
			q.callRejectedRetries++
			return flushed, true
		}
		q.callRejectedRetries = 0
		q.popHead()
		if !isConfirmedUIADisconnectHR(hr) {
			q.quarantine = append(q.quarantine, base)
			continue
		}
		if release != nil {
			release(base)
		}
		flushed++
	}
	return flushed, false
}

// drainAfterDisconnectAll detaches and zeroes both items and quarantine before
// invoking release for each retained provider during shutdown after
// UiaDisconnectAllProviders has completed.
func (q *uiaDisconnectQueue) drainAfterDisconnectAll(release func(uintptr)) int {
	if q.flushing {
		return 0
	}
	total := len(q.items) + len(q.quarantine)
	if total == 0 {
		q.callRejectedRetries = 0
		return 0
	}
	detached := make([]uintptr, 0, total)
	detached = append(detached, q.items...)
	detached = append(detached, q.quarantine...)
	clear(q.items)
	q.items = q.items[:0]
	clear(q.quarantine)
	q.quarantine = q.quarantine[:0]
	q.callRejectedRetries = 0
	if release != nil {
		for _, base := range detached {
			release(base)
		}
	}
	return len(detached)
}

func (q *uiaDisconnectQueue) popHead() {
	n := len(q.items)
	if n <= 1 {
		if n == 1 {
			q.items[0] = 0
		}
		q.items = q.items[:0]
		return
	}
	copy(q.items, q.items[1:])
	q.items[n-1] = 0
	q.items = q.items[:n-1]
}

// uiaRetryState tracks the single UI-thread backoff timer token shared by
// deferred UIA structure events and the platform disconnect queue.
type uiaRetryState struct {
	armed bool
	token uint64
}

func uiaShouldDeferRetry(eventsBlocked, disconnectBlocked bool) bool {
	return eventsBlocked || disconnectBlocked
}

// arm starts a single backoff cycle if none is currently active. It returns
// (token, true) only when the caller should schedule a new timer callback.
func (s *uiaRetryState) arm() (uint64, bool) {
	if s.armed {
		return s.token, false
	}
	s.token++
	s.armed = true
	return s.token, true
}

// clear cancels any active backoff cycle by bumping token so in-flight timer
// callbacks become stale no-ops.
func (s *uiaRetryState) clear() {
	if !s.armed {
		return
	}
	s.token++
	s.armed = false
}

// consume marks the active backoff cycle finished when token matches.
func (s *uiaRetryState) consume(token uint64) bool {
	if !s.armed || s.token != token {
		return false
	}
	s.armed = false
	return true
}

// finishUIARetry decides whether to arm or clear the shared backoff timer after
// both flush phases finish. It clears only when neither phase was blocked and
// nothing remains pending.
func (s *uiaRetryState) finish(eventsBlocked, disconnectBlocked, hasPending bool) (scheduleTok uint64, shouldSchedule bool) {
	if uiaShouldDeferRetry(eventsBlocked, disconnectBlocked) {
		return s.arm()
	}
	if !hasPending {
		s.clear()
	}
	return 0, false
}
