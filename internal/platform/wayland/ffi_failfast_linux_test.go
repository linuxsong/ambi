//go:build linux && !android && (amd64 || arm64)

package wayland

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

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

func TestFFIFailFastWaylandDispatcherDirectExit(t *testing.T) {
	const envKey = "AMBI_TEST_WAYLAND_DISPATCHER_FFI_EXIT"
	if os.Getenv(envKey) == "1" {
		id := nextListener.Add(1)
		listeners.Store(id, listener(func(uint32, []uintptr) {
			panic("wayland-dispatcher-ffi-boom")
		}))
		c := &client{
			userData: func(uintptr) uintptr { return id },
		}
		sig := byte(0)
		msg := wlMessage{signature: &sig}
		_ = dispatchWaylandCallback(c, 0x1, 0, &msg, nil)
		os.Exit(0)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFIFailFastWaylandDispatcherDirectExit$")
	cmd.Env = append(os.Environ(), envKey+"=1")
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("wayland dispatcher subprocess timed out: %v\noutput:\n%s", ctx.Err(), out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("err=%v (want exit code 2)\noutput:\n%s", err, out)
	}
	s := string(out)
	for _, want := range []string{"ambi: fatal panic in FFI callback", "wayland-dispatcher-ffi-boom", "dispatchWaylandCallback"} {
		if !strings.Contains(s, want) {
			t.Fatalf("stderr missing %q:\n%s", want, s)
		}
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
