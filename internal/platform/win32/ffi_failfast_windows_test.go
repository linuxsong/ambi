//go:build windows

package win32

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

const win32FFIFailFastChildEnv = "AMBI_WIN32_FFI_FAILFAST_CHILD"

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
		p, err := New()
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		pl := p.(*plat)
		var closed bool
		pl.order = []*window{{h: &ffiTestHandler{onClosed: func() { closed = true }}}}
		var got any
		func() {
			defer func() { got = recover() }()
			_ = p.Run(func() {
				panic("win32-ready-go-panic")
			})
		}()
		if got != "win32-ready-go-panic" {
			t.Fatalf("recovered = %#v, want win32-ready-go-panic", got)
		}
		if closed {
			t.Fatal("Handler.Closed() ran on pure Go panic unwind")
		}
		if !pl.isDead() {
			t.Fatal("expected minimalTeardownOnFatal to mark plat dead")
		}
	})

	t.Run("ShutdownHookPanic", func(t *testing.T) {
		p, err := New()
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		pl := p.(*plat)
		var closed bool
		pl.order = []*window{{h: &ffiTestHandler{onClosed: func() { closed = true }}}}
		pl.SetShutdownHook(func() {
			panic("win32-hook-go-panic")
		})
		var got any
		func() {
			defer func() { got = recover() }()
			_ = p.Run(func() {
				p.Quit()
			})
		}()
		if got != "win32-hook-go-panic" {
			t.Fatalf("recovered = %#v, want win32-hook-go-panic", got)
		}
		if closed {
			t.Fatal("Handler.Closed() ran on shutdownHook pure Go panic unwind")
		}
		if !pl.isDead() {
			t.Fatal("expected minimalTeardownOnFatal to mark plat dead")
		}
	})
}

func TestFFIFailFastWin32PostCallbackDirectExit(t *testing.T) {
	if os.Getenv(win32FFIFailFastChildEnv) == "post" {
		p, err := New()
		if err != nil {
			os.Exit(10)
		}
		_ = p.Run(func() {
			p.Post(func() {
				panic("win32-post-boom")
			})
		})
		os.Exit(11)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFFIFailFastWin32PostCallbackDirectExit$")
	cmd.Env = append(os.Environ(), win32FFIFailFastChildEnv+"=post")
	cmd.Stderr = &errBuf
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("exit = (%v), want exit code 2\nstderr:\n%s", err, errBuf.String())
	}
	stderr := errBuf.String()
	for _, want := range []string{"ambi: fatal panic in FFI callback", "win32-post-boom", "TestFFIFailFastWin32PostCallbackDirectExit"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("stderr missing %q:\n%s", want, stderr)
		}
	}
}
