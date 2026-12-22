//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"syscall"
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestFFIFailFastAbortSetsQuitAndWakesPipe(t *testing.T) {
	var fds [2]int
	if err := syscall.Pipe2(fds[:], syscall.O_NONBLOCK|syscall.O_CLOEXEC); err != nil {
		t.Fatalf("Pipe2: %v", err)
	}
	defer syscall.Close(fds[0])
	defer syscall.Close(fds[1])

	p := &plat{pipeR: fds[0], pipeW: fds[1]}
	p.abortFromFFI()
	if !p.quit.Load() {
		t.Fatal("abortFromFFI did not set quit")
	}
	var buf [1]byte
	if n, err := syscall.Read(fds[0], buf[:]); err != nil || n != 1 {
		t.Fatalf("wake pipe read n=%d err=%v, want 1/nil", n, err)
	}
}

func TestFFIFailFastShutdownSkipsCloseAndLoopSteps(t *testing.T) {
	var closed, secondPosted bool
	p := &plat{
		running: true,
		order: []*window{
			{h: &ffiTestHandler{onClosed: func() { closed = true }}},
		},
	}
	g := platform.NewFFIGuard(p.abortFromFFI)
	defer g.DisarmWatchdog()
	p.ffi = g
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	p.queue = []func(){
		func() { g.Catch("x11-fatal") },
		func() { secondPosted = true },
	}
	p.runPosted()
	if secondPosted {
		t.Fatal("runPosted continued executing callbacks after guard tripped")
	}

	p.shutdown()
	if closed {
		t.Fatal("window Closed() ran during fatal teardown")
	}
	if !p.isDead() {
		t.Fatal("expected minimalTeardownOnFatal to mark plat dead")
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
