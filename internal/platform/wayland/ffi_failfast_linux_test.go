//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestFFIFailFastAbortSetsQuitAndWakesPipe(t *testing.T) {
	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatalf("Pipe2: %v", err)
	}
	defer unix.Close(fds[0])
	defer unix.Close(fds[1])

	p := &Platform{wake: fds}
	p.abortFromFFI()
	if !p.isQuitting() {
		t.Fatal("abortFromFFI did not set quit")
	}
	var buf [1]byte
	if n, err := unix.Read(fds[0], buf[:]); err != nil || n != 1 {
		t.Fatalf("wake pipe read n=%d err=%v, want 1/nil", n, err)
	}
}

func TestFFIFailFastShutdownSkipsCloseAndDisconnect(t *testing.T) {
	var closed bool
	p := &Platform{
		running: true,
		display: 0xDEAD,
		wake:    [2]int{-1, -1},
		windows: map[uintptr]*window{
			1: {handler: &ffiTestHandler{onClosed: func() { closed = true }}},
		},
	}
	g := platform.NewFFIGuard(p.abortFromFFI)
	defer g.DisarmWatchdog()
	defer platform.ResetProcessFFIFatalForTest()
	p.ffi = g
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	g.Catch("wayland-fatal")
	p.shutdown()

	if closed {
		t.Fatal("window Closed() ran during fatal teardown")
	}
	if p.display != 0xDEAD {
		t.Fatal("display handle was disconnected/cleared during fatal teardown")
	}
	if !p.isDead() {
		t.Fatal("expected minimalTeardownOnFatal to mark platform dead")
	}
	if platform.ActiveFFIGuard() != g {
		t.Fatal("expected ActiveFFIGuard to remain set until process exit")
	}
	// Must not panic or write to closed/invalid fds after teardown.
	p.abortFromFFI()
	// Window.Close must also short-circuit before Handler.Closed() when tripped.
	p.windows[1].p = p
	p.windows[1].Close()
	if closed {
		t.Fatal("window.Close called Handler.Closed() after guard tripped")
	}
}

func TestFFIFailFastAbortSkipsZeroAndClosedFDs(t *testing.T) {
	var zero Platform
	zero.abortFromFFI()
	if !zero.isQuitting() {
		t.Fatal("expected zero Platform abortFromFFI to set quit")
	}

	var fds [2]int
	if err := unix.Pipe2(fds[:], unix.O_NONBLOCK|unix.O_CLOEXEC); err != nil {
		t.Fatalf("Pipe2: %v", err)
	}
	defer unix.Close(fds[0])
	p := &Platform{wake: fds}
	p.shutdown()
	if p.wake != ([2]int{-1, -1}) {
		t.Fatalf("wake fds after shutdown = %v, want [-1 -1]", p.wake)
	}
	p.abortFromFFI()
	var buf [1]byte
	if n, err := unix.Read(fds[0], buf[:]); n > 0 || !errors.Is(err, unix.EBADF) {
		t.Fatalf("expected closed wake pipe after shutdown (EBADF, n<=0), got n=%d err=%v", n, err)
	}
}

type ffiTestHandler struct {
	platform.Handler
	onClosed func()
}

func (h *ffiTestHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
}

func TestFFIFailFastPureGoPanicSkipsShutdown(t *testing.T) {
	t.Run("ReadyPanic", func(t *testing.T) {
		var closed bool
		p := &Platform{
			display: 0xDEAD,
			wake:    [2]int{-1, -1},
			windows: map[uintptr]*window{
				1: {handler: &ffiTestHandler{onClosed: func() { closed = true }}},
			},
		}
		var got any
		func() {
			defer func() { got = recover() }()
			_ = p.Run(func() {
				panic("wayland-ready-go-panic")
			})
		}()
		if got != "wayland-ready-go-panic" {
			t.Fatalf("recovered = %#v, want wayland-ready-go-panic", got)
		}
		if closed {
			t.Fatal("Handler.Closed() ran on pure Go panic unwind")
		}
		if p.display != 0xDEAD {
			t.Fatal("display handle was cleared during pure Go panic unwind")
		}
		if !p.isDead() {
			t.Fatal("expected minimalTeardownOnFatal to mark platform dead")
		}
		if platform.ActiveFFIGuard() != nil {
			t.Fatal("ActiveFFIGuard was not cleared after pure Go panic unwind")
		}
	})

	t.Run("ShutdownHookPanic", func(t *testing.T) {
		var closed bool
		p := &Platform{
			display: 0xDEAD,
			wake:    [2]int{-1, -1},
			windows: map[uintptr]*window{
				1: {handler: &ffiTestHandler{onClosed: func() { closed = true }}},
			},
		}
		p.SetShutdownHook(func() {
			panic("wayland-hook-go-panic")
		})
		var got any
		func() {
			defer func() { got = recover() }()
			_ = p.Run(func() {
				p.Quit()
			})
		}()
		if got != "wayland-hook-go-panic" {
			t.Fatalf("recovered = %#v, want wayland-hook-go-panic", got)
		}
		if closed {
			t.Fatal("Handler.Closed() ran on shutdownHook pure Go panic unwind")
		}
		if p.display != 0xDEAD {
			t.Fatal("display handle was cleared during shutdownHook pure Go panic unwind")
		}
		if !p.isDead() {
			t.Fatal("expected minimalTeardownOnFatal to mark platform dead")
		}
		if platform.ActiveFFIGuard() != nil {
			t.Fatal("ActiveFFIGuard was not cleared after shutdownHook pure Go panic unwind")
		}
	})
}
