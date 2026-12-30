//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"errors"
	"syscall"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestFFIFailFastWakeWriteSkipsZeroAndClosedFDs(t *testing.T) {
	var zero plat
	zero.wakeWrite()

	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_NONBLOCK|syscall.O_CLOEXEC); err != nil {
		t.Fatalf("Pipe2: %v", err)
	}
	defer syscall.Close(fds[0])
	p := &plat{pipeR: fds[0], pipeW: fds[1]}
	p.renderAbandoned.Store(true)
	p.shutdown()
	if p.pipeR != -1 || p.pipeW != -1 {
		t.Fatalf("pipe fds after shutdown = (%d, %d), want (-1, -1)", p.pipeR, p.pipeW)
	}
	p.wakeWrite()
	var buf [1]byte
	if n, err := syscall.Read(fds[0], buf[:]); n > 0 || !errors.Is(err, syscall.EBADF) {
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
		p := &plat{
			pipeR: -1,
			pipeW: -1,
			order: []*window{
				{h: &ffiTestHandler{onClosed: func() { closed = true }}},
			},
		}
		var got any
		func() {
			defer func() { got = recover() }()
			_ = p.Run(func() {
				panic("x11-ready-go-panic")
			})
		}()
		if got != "x11-ready-go-panic" {
			t.Fatalf("recovered = %#v, want x11-ready-go-panic", got)
		}
		if closed {
			t.Fatal("Handler.Closed() ran on pure Go panic unwind")
		}
		if !p.isDead() {
			t.Fatal("expected minimalTeardownOnFatal to mark plat dead")
		}
	})

	t.Run("ShutdownHookPanic", func(t *testing.T) {
		var closed bool
		p := &plat{
			pipeR: -1,
			pipeW: -1,
			order: []*window{
				{h: &ffiTestHandler{onClosed: func() { closed = true }}},
			},
		}
		p.SetShutdownHook(func() {
			panic("x11-hook-go-panic")
		})
		var got any
		func() {
			defer func() { got = recover() }()
			_ = p.Run(func() {
				p.Quit()
			})
		}()
		if got != "x11-hook-go-panic" {
			t.Fatalf("recovered = %#v, want x11-hook-go-panic", got)
		}
		if closed {
			t.Fatal("Handler.Closed() ran on shutdownHook pure Go panic unwind")
		}
		if !p.isDead() {
			t.Fatal("expected minimalTeardownOnFatal to mark plat dead")
		}
	})
}
