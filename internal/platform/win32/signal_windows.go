//go:build windows

package win32

import (
	"fmt"
	"sync"
	"time"
	"unsafe"

	"github.com/linuxsong/ambi/internal/platform"
)

var (
	_ platform.SignalFactory = (*plat)(nil)
	_ platform.NativeSignal  = (*nativeSignal)(nil)
)

type nativeSignal struct {
	mu     sync.Mutex
	handle uintptr
}

// NewSignal implements platform.SignalFactory using a manual-reset Win32 Event.
func (p *plat) NewSignal() (platform.NativeSignal, error) {
	h, _, err := procCreateEventW.Call(0, 1, 0, 0)
	if h == 0 {
		return nil, fmt.Errorf("win32: CreateEventW: %w", err)
	}
	return &nativeSignal{handle: h}, nil
}

func (s *nativeSignal) Signal() {
	s.mu.Lock()
	if s.handle != 0 {
		call(procSetEvent, s.handle)
	}
	s.mu.Unlock()
}

func (s *nativeSignal) Reset() {
	s.mu.Lock()
	if s.handle != 0 {
		call(procResetEvent, s.handle)
	}
	s.mu.Unlock()
}

func (s *nativeSignal) Close() {
	s.mu.Lock()
	h := s.handle
	s.handle = 0
	if h != 0 {
		call(procCloseHandle, h)
	}
	s.mu.Unlock()
}

// WaitOnUIThread waits for Signal while pumping only synchronous cross-thread
// SendMessage traffic (QS_SENDMESSAGE) and never queued input, timers, or paint.
func (s *nativeSignal) WaitOnUIThread(timeout time.Duration) bool {
	s.mu.Lock()
	h := s.handle
	s.mu.Unlock()
	if h == 0 {
		return false
	}
	hasDeadline := timeout >= 0
	var deadline time.Time
	if hasDeadline {
		deadline = time.Now().Add(timeout)
	}
	for {
		ms := uintptr(infiniteTimeout)
		if hasDeadline {
			rem := time.Until(deadline)
			if rem <= 0 {
				r := call(procMsgWaitForMultipleObjectsEx, 1, uintptr(unsafe.Pointer(&h)), 0, 0, 0)
				return r == waitObject0
			}
			ms64 := int64(rem / time.Millisecond)
			if rem%time.Millisecond != 0 {
				ms64++
			}
			ms64 = min(max(int64(1), ms64), int64(infiniteTimeout-1))
			ms = uintptr(ms64)
		}
		r := call(procMsgWaitForMultipleObjectsEx, 1, uintptr(unsafe.Pointer(&h)), ms, qsSendMessage, mwmoInputAvailable)
		switch r {
		case waitObject0:
			return true
		case waitObject0 + 1:
			var m msg
			peekMessage(&m, 0, 0, 0, pmNoRemove|pmQSSendMessage)
		default:
			return false
		}
	}
}
