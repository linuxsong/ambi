//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"errors"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestFFIFailFastWakeLoopSkipsZeroAndClosedFDs(t *testing.T) {
	var zero Platform
	zero.wakeLoop()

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
	p.wakeLoop()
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
	})
}
