//go:build windows

package win32

import (
	"runtime"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
	"golang.org/x/sys/windows"
)

func TestNativeSignalLifecycle(t *testing.T) {
	p := &plat{}
	var factory platform.SignalFactory = p
	sig, err := factory.NewSignal()
	if err != nil {
		t.Fatalf("NewSignal: %v", err)
	}
	defer sig.Close()

	if sig.WaitOnUIThread(0) {
		t.Fatal("unsignaled event returned true on zero timeout")
	}
	sig.Signal()
	if !sig.WaitOnUIThread(0) {
		t.Fatal("signaled event returned false on WaitOnUIThread")
	}
	sig.Reset()
	if sig.WaitOnUIThread(0) {
		t.Fatal("reset event remained signaled")
	}

	go func() {
		time.Sleep(15 * time.Millisecond)
		sig.Signal()
	}()
	if !sig.WaitOnUIThread(time.Second) {
		t.Fatal("cross-goroutine Signal did not wake WaitOnUIThread")
	}

	sig.Close()
	sig.Close()
	if sig.WaitOnUIThread(0) {
		t.Fatal("closed signal reported signaled")
	}
}

func TestWin32ShutdownHoldDestroyNilAndAbandonedFlag(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	p := &plat{windows: make(map[uintptr]*window)}
	p.setThread(windows.GetCurrentThreadId())
	w := &window{p: p}
	rel := w.HoldDestroy()
	if rel == nil {
		t.Fatal("HoldDestroy returned nil before shutdown")
	}
	rel()

	p.shuttingDown = true
	if got := w.HoldDestroy(); got != nil {
		t.Fatal("HoldDestroy must return nil during platform shutdown")
	}
	var ss platform.ShutdownSafety = p
	ss.MarkRenderThreadAbandoned()
	if !p.renderAbandoned.Load() {
		t.Fatal("MarkRenderThreadAbandoned did not set renderAbandoned")
	}
	if got := w.HoldDestroy(); got != nil {
		t.Fatal("HoldDestroy must return nil after MarkRenderThreadAbandoned")
	}

	// Abandoned finishDestroy detaches window mappings without destroying native HWND.
	w2 := &window{p: p, hwnd: 0xdeadbeef, destroyPending: true}
	p.windows[w2.hwnd] = w2
	p.order = []*window{w2}
	w2.finishDestroy()
	if !w2.destroyed {
		t.Fatal("abandoned finishDestroy did not mark window destroyed")
	}
	if _, ok := p.windows[w2.hwnd]; ok || len(p.order) != 0 {
		t.Fatal("abandoned finishDestroy did not detach window from p.windows/p.order")
	}

	// Non-abandoned retired hold keeps activeDestroyHolds > 0 so shutdown/finishDestroy stay guarded.
	p2 := &plat{windows: make(map[uintptr]*window)}
	p2.setThread(windows.GetCurrentThreadId())
	w3 := &window{p: p2, hwnd: 0xcafebabe}
	rel3 := w3.HoldDestroy()
	if rel3 == nil {
		t.Fatal("HoldDestroy returned nil before shutdown on p2")
	}
	if p2.activeDestroyHolds.Load() != 1 {
		t.Fatalf("activeDestroyHolds = %d, want 1", p2.activeDestroyHolds.Load())
	}
	p2.shuttingDown = true
	w4 := &window{p: p2, hwnd: 0xbadf00d, destroyPending: true}
	p2.windows[w4.hwnd] = w4
	p2.order = []*window{w4}
	w4.finishDestroy()
	if !w4.destroyed || len(p2.windows) != 0 || len(p2.order) != 0 {
		t.Fatal("shuttingDown finishDestroy with activeDestroyHolds did not detach cleanly")
	}
	rel3()
	rel3()
	if p2.activeDestroyHolds.Load() != 0 {
		t.Fatalf("activeDestroyHolds = %d after double release, want 0", p2.activeDestroyHolds.Load())
	}
}
