//go:build !wasm && !android && !ios

package wgpunative

import (
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/linuxsong/ambi/internal/platform"
)

// Native callbacks are created once per process (purego cannot free them and
// caps their number at about 2000). Each native request carries a numeric
// token in userdata1 that maps to its Go receiver; no Go pointer crosses the
// boundary. newCallbacks (callbacks_windows.go, callbacks_other.go) adapts
// the C signatures to the platform's calling convention.
var callbacks struct {
	once                 sync.Once
	requestAdapter       uintptr
	requestDevice        uintptr
	bufferMap            uintptr
	deviceLost           uintptr
	uncapturedErrorEvent uintptr
	log                  uintptr
}

var (
	tokenSeq          atomic.Uint64
	receivers         sync.Map // token -> *asyncResult or *faultSink
	lateDeviceRelease atomic.Pointer[func(uintptr)]
)

func setLateDeviceRelease(fn func(uintptr)) {
	if fn != nil {
		lateDeviceRelease.Store(&fn)
	}
}

func newToken() uintptr { return uintptr(tokenSeq.Add(1)) }

func initCallbacks() { callbacks.once.Do(newCallbacks) }

func onDeviceLost(reason uint32, msg nativeStringView, token uintptr) {
	if s, ok := loadSink(token); ok {
		s.record(fmt.Errorf("gpu: device lost (reason %d): %s", reason, msg.String()), true)
	}
}

func onUncapturedError(kind uint32, msg nativeStringView, token uintptr) {
	if kind == errorTypeNoError {
		return
	}
	if s, ok := loadSink(token); ok {
		s.record(fmt.Errorf("gpu: uncaptured %s error: %s", errorTypeName(kind), msg.String()), false)
	}
}

// asyncResult receives one RequestAdapter/RequestDevice/MapAsync completion.
type asyncResult struct {
	done   bool
	status uint32
	handle uintptr
	msg    string
}

func complete(token uintptr, status uint32, handle uintptr, msg nativeStringView) bool {
	v, ok := receivers.Load(token)
	if !ok {
		return false
	}
	r, ok := v.(*asyncResult)
	if !ok {
		return false
	}
	r.done, r.status, r.handle, r.msg = true, status, handle, msg.String()
	return true
}

// completeDevice delivers a requestDevice callback, or releases the native
// WGPUDevice handle immediately if the caller already timed out and deleted
// its receiver token.
func completeDevice(token uintptr, status uint32, device uintptr, msg nativeStringView) {
	if platform.ActiveFFITripped() {
		return
	}
	if complete(token, status, device, msg) {
		return
	}
	if device != 0 {
		if rel := lateDeviceRelease.Load(); rel != nil && *rel != nil {
			(*rel)(device)
		}
	}
}

// await registers a result slot, runs start with its token, then drives
// progress until the callback fires. Callbacks use AllowProcessEvents, so
// they run synchronously inside progress on the calling thread.
func await(start func(token uintptr), progress func(), limit int) *asyncResult {
	r := &asyncResult{}
	if platform.ActiveFFITripped() {
		return r
	}
	token := newToken()
	receivers.Store(token, r)
	defer receivers.Delete(token)
	start(token)
	for i := 0; !r.done && i < limit && !platform.ActiveFFITripped(); i++ {
		progress()
	}
	return r
}

// faultSink keeps the first device error reported for one device, and
// whether the device was lost (wgpu-native reports the loss when a later
// operation fails because of it).
type faultSink struct {
	mu   sync.Mutex
	err  error
	lost bool
}

func loadSink(token uintptr) (*faultSink, bool) {
	v, ok := receivers.Load(token)
	if !ok {
		return nil, false
	}
	s, ok := v.(*faultSink)
	return s, ok
}

func (s *faultSink) record(err error, lost bool) {
	s.mu.Lock()
	if s.err == nil {
		s.err = err
	}
	s.lost = s.lost || lost
	s.mu.Unlock()
}

func (s *faultSink) get() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

func (s *faultSink) deviceLost() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lost
}

func errorTypeName(kind uint32) string {
	switch kind {
	case 2:
		return "validation"
	case 3:
		return "out-of-memory"
	case 4:
		return "internal"
	}
	return fmt.Sprintf("type-%d", kind)
}
