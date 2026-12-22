//go:build linux && !android && (amd64 || arm64)

package wayland

import (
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
	if !p.quit.Load() {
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
		windows: map[uintptr]*window{
			1: {handler: &ffiTestHandler{onClosed: func() { closed = true }}},
		},
	}
	g := platform.NewFFIGuard(p.abortFromFFI)
	defer g.DisarmWatchdog()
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
	if platform.ActiveFFIGuard() != nil {
		t.Fatal("expected ActiveFFIGuard to be cleared")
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
