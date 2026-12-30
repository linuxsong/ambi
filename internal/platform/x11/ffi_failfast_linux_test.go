//go:build linux && !android && (amd64 || arm64)

package x11

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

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

func TestFFIFailFastX11CallbacksDirectExit(t *testing.T) {
	const envKey = "AMBI_TEST_X11_CALLBACK_FFI_EXIT"
	if mode := os.Getenv(envKey); mode != "" {
		switch mode {
		case "error-handler":
			_ = errorHandler(0, nil)
		case "im-destroyed":
			imPlatsMu.Lock()
			imPlats[1] = &plat{im: 0x1234, order: []*window{nil}}
			imPlatsMu.Unlock()
			onIMDestroyedCallback(0x1234)
		case "im-instantiate":
			imPlatsMu.Lock()
			imPlats[1] = nil
			imPlatsMu.Unlock()
			onIMInstantiateCallback(1)
		case "preedit-start":
			imPlatsMu.Lock()
			imPlats[1] = &plat{order: []*window{nil}}
			imPlatsMu.Unlock()
			_ = onPreeditStartCallback(0x1)
		case "preedit-done":
			imPlatsMu.Lock()
			imPlats[1] = &plat{order: []*window{nil}}
			imPlatsMu.Unlock()
			onPreeditDoneCallback(0x1)
		case "preedit-draw":
			imPlatsMu.Lock()
			imPlats[1] = &plat{order: []*window{nil}}
			imPlatsMu.Unlock()
			onPreeditDrawCallback(0x1, &ximPreeditDraw{})
		case "preedit-caret":
			imPlatsMu.Lock()
			imPlats[1] = &plat{order: []*window{nil}}
			imPlatsMu.Unlock()
			onPreeditCaretCallback(0x1, &ximPreeditCaret{})
		}
		os.Exit(0)
	}

	for _, tc := range []struct {
		mode      string
		wantFrame string
	}{
		{"error-handler", "errorHandler"},
		{"im-destroyed", "onIMDestroyedCallback"},
		{"im-instantiate", "onIMInstantiateCallback"},
		{"preedit-start", "onPreeditStartCallback"},
		{"preedit-done", "onPreeditDoneCallback"},
		{"preedit-draw", "onPreeditDrawCallback"},
		{"preedit-caret", "onPreeditCaretCallback"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFIFailFastX11CallbacksDirectExit$")
			cmd.Env = append(os.Environ(), envKey+"="+tc.mode)
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("mode %s timed out: %v\noutput:\n%s", tc.mode, ctx.Err(), out)
			}
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("mode %s: err=%v (want exit code 2)\noutput:\n%s", tc.mode, err, out)
			}
			s := string(out)
			for _, want := range []string{"ambi: fatal panic in FFI callback", "invalid memory address", tc.wantFrame} {
				if !strings.Contains(s, want) {
					t.Fatalf("mode %s: stderr missing %q:\n%s", tc.mode, want, s)
				}
			}
		})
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
