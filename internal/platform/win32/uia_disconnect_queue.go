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
type uiaDisconnectQueue struct {
	items               []uintptr
	flushing            bool
	callRejectedRetries uint8
}

func (q *uiaDisconnectQueue) len() int {
	return len(q.items)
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

// flush drains queued providers sequentially while inSafePoint reports true.
// A retryable HRESULT leaves the head entry and its strong reference intact and
// returns deferred=true. RPC_E_CALL_REJECTED is bounded to
// uiaMaxCallRejectedRetries retries per head item before treating it as terminal.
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
		if inSafePoint == nil || !inSafePoint() {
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
		if release != nil {
			release(base)
		}
		flushed++
	}
	return flushed, false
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
