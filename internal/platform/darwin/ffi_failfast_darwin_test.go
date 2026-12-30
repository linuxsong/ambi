//go:build darwin && !ios && arm64

package darwin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ebitengine/purego/objc"

	"github.com/linuxsong/ambi/internal/platform"
)

const ffiFailFastChildEnv = "AMBI_DARWIN_FFI_FAILFAST_CHILD"

type ffiFailFastHandler struct {
	platform.Handler
	onCloseRequested func()
	onClosed         func()
}

func (h *ffiFailFastHandler) CloseRequested() bool {
	if h.onCloseRequested != nil {
		h.onCloseRequested()
	}
	return false
}

func (h *ffiFailFastHandler) Closed() {
	if h.onClosed != nil {
		h.onClosed()
	}
}

func runFFIFailFastChild(scenario string) int {
	switch scenario {
	case "wrapper_method":
		fn := wrapObjCMethod(func(objc.ID, objc.SEL) {
			panic("darwin-wrapper-method-boom")
		}).(func(objc.ID, objc.SEL))
		fn(0, 0)
		return 14
	case "wrapper_block":
		fn := wrapObjCBlock(func(objc.Block, objc.ID) {
			panic("darwin-wrapper-block-boom")
		}).(func(objc.Block, objc.ID))
		fn(0, 0)
		return 14
	}

	testProhibitActivation.Store(true)
	p, err := New()
	if err != nil {
		fmt.Fprintf(os.Stderr, "child New failed: %v\n", err)
		return 10
	}
	a := p.(*app)
	a.suppressWorkspacePrompts = true
	a.SetShutdownHook(func() {
		if scenario == "teardown" {
			return
		}
		fmt.Fprintln(os.Stderr, "UNEXPECTED_SHUTDOWN_HOOK")
	})

	h := &ffiFailFastHandler{
		onClosed: func() {
			fmt.Fprintln(os.Stderr, "UNEXPECTED_WINDOW_CLOSED")
		},
	}
	switch scenario {
	case "objc", "teardown":
		h.onCloseRequested = func() {
			panic("darwin-" + scenario + "-boom")
		}
	}

	var rethrown any
	func() {
		defer func() {
			rethrown = recover()
		}()
		runErr := p.Run(func() {
			win, werr := p.NewWindow(platform.WindowOptions{
				Title:  "ffi-failfast",
				Width:  160,
				Height: 120,
				Hidden: true,
			}, h)
			if werr != nil {
				fmt.Fprintf(os.Stderr, "child NewWindow failed: %v\n", werr)
				os.Exit(11)
			}
			w := win.(*window)
			switch scenario {
			case "post":
				p.Post(func() {
					panic("darwin-post-boom")
				})
			case "objc":
				p.Post(func() {
					send(w.delegate, "windowShouldClose:", w.nsWindow)
				})
			case "teardown":
				a.SetShutdownHook(func() {
					send(w.delegate, "windowShouldClose:", w.nsWindow)
				})
				p.Quit()
			case "shutdown_hook_go_panic":
				a.SetShutdownHook(func() {
					panic("darwin-shutdown-hook-go-panic")
				})
				p.Quit()
			default:
				fmt.Fprintf(os.Stderr, "unknown scenario %q\n", scenario)
				os.Exit(12)
			}
		})
		if runErr != nil {
			fmt.Fprintf(os.Stderr, "child Run failed: %v\n", runErr)
			os.Exit(13)
		}
	}()

	if scenario == "shutdown_hook_go_panic" {
		if rethrown != "darwin-shutdown-hook-go-panic" {
			fmt.Fprintf(os.Stderr, "expected raw Go panic darwin-shutdown-hook-go-panic, got %#v\n", rethrown)
			return 18
		}
		fmt.Fprintf(os.Stderr, "RAW_GO_PANIC_OK:%v\n", rethrown)
		return 0
	}
	fmt.Fprintf(os.Stderr, "unexpected return without exit(2): rethrown=%#v\n", rethrown)
	return 14
}

func configureFFIFailFastCmd(cmd *exec.Cmd, scenario string, stdout, stderr *bytes.Buffer) {
	env := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "AMBI_GUI_TESTS=") || strings.HasPrefix(entry, ffiFailFastChildEnv+"=") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, ffiFailFastChildEnv+"="+scenario)
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
}

func childExitCode(err error) (int, error) {
	if err == nil {
		return 0, nil
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), nil
	}
	return -1, err
}

func spawnFFIFailFastChild(t *testing.T, scenario string, timeout time.Duration) (stderr string, exitCode int, err error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var outBuf, errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^$")
	configureFFIFailFastCmd(cmd, scenario, &outBuf, &errBuf)
	err = cmd.Run()
	if ctx.Err() != nil {
		return errBuf.String(), -1, fmt.Errorf("child %s timed out after %v: %w", scenario, timeout, ctx.Err())
	}
	code, exitErr := childExitCode(err)
	return errBuf.String(), code, exitErr
}

func TestFFIFailFastDarwinWrapperDirectExit(t *testing.T) {
	cases := []struct {
		scenario string
		wantVal  string
	}{
		{scenario: "wrapper_method", wantVal: "darwin-wrapper-method-boom"},
		{scenario: "wrapper_block", wantVal: "darwin-wrapper-block-boom"},
	}
	for _, tc := range cases {
		t.Run(tc.scenario, func(t *testing.T) {
			stderr, code, err := spawnFFIFailFastChild(t, tc.scenario, 5*time.Second)
			if err != nil {
				t.Fatalf("spawn %s child: %v\nstderr:\n%s", tc.scenario, err, stderr)
			}
			if code != 2 {
				t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
			}
			for _, want := range []string{"ambi: fatal panic in FFI callback", tc.wantVal, "runFFIFailFastChild"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q:\n%s", want, stderr)
				}
			}
		})
	}
}

func TestFFIFailFastDarwinSubprocess(t *testing.T) {
	t.Run("PostCallbackPanicExitsWithCode2", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "post", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn post child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 2 {
			t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
		}
		for _, want := range []string{"ambi: fatal panic in FFI callback", "darwin-post-boom", "runFFIFailFastChild"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		for _, forbid := range []string{"UNEXPECTED_SHUTDOWN_HOOK", "UNEXPECTED_WINDOW_CLOSED"} {
			if strings.Contains(stderr, forbid) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", forbid, stderr)
			}
		}
	})

	t.Run("ObjCDelegatePanicExitsWithCode2", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "objc", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn objc child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 2 {
			t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
		}
		for _, want := range []string{"ambi: fatal panic in FFI callback", "darwin-objc-boom", "CloseRequested"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		for _, forbid := range []string{"UNEXPECTED_SHUTDOWN_HOOK", "UNEXPECTED_WINDOW_CLOSED"} {
			if strings.Contains(stderr, forbid) {
				t.Fatalf("stderr unexpectedly contains %q:\n%s", forbid, stderr)
			}
		}
	})

	t.Run("TeardownLateFFIPanicExitsWithCode2", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "teardown", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn teardown child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 2 {
			t.Fatalf("exit code = %d, want 2\nstderr:\n%s", code, stderr)
		}
		for _, want := range []string{"ambi: fatal panic in FFI callback", "darwin-teardown-boom", "CloseRequested"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("stderr missing %q:\n%s", want, stderr)
			}
		}
		if strings.Contains(stderr, "UNEXPECTED_WINDOW_CLOSED") {
			t.Fatalf("stderr unexpectedly contains UNEXPECTED_WINDOW_CLOSED:\n%s", stderr)
		}
	})

	t.Run("TeardownPureGoPanicPropagatesRawAndSkipsShutdown", func(t *testing.T) {
		stderr, code, err := spawnFFIFailFastChild(t, "shutdown_hook_go_panic", 5*time.Second)
		if err != nil {
			t.Fatalf("spawn shutdown_hook_go_panic child: %v\nstderr:\n%s", err, stderr)
		}
		if code != 0 {
			t.Fatalf("exit code = %d, want 0\nstderr:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "RAW_GO_PANIC_OK:darwin-shutdown-hook-go-panic") {
			t.Fatalf("stderr missing RAW_GO_PANIC_OK:\n%s", stderr)
		}
		if strings.Contains(stderr, "UNEXPECTED_WINDOW_CLOSED") {
			t.Fatalf("stderr unexpectedly contains UNEXPECTED_WINDOW_CLOSED:\n%s", stderr)
		}
	})
}

func TestFFIFailFastDarwinWrapperZeroAlloc(t *testing.T) {
	voidFn := wrapObjCMethod(func(objc.ID, objc.SEL) {}).(func(objc.ID, objc.SEL))
	boolFn := wrapObjCMethod(func(objc.ID, objc.SEL, objc.ID) bool { return true }).(func(objc.ID, objc.SEL, objc.ID) bool)
	rectFn := wrapObjCMethod(func(_ objc.ID, _ objc.SEL, r nsRect, _ objc.ID) nsRect { return r }).(func(objc.ID, objc.SEL, nsRect, objc.ID) nsRect)
	sizeFn := wrapObjCMethod(func(_ objc.ID, _ objc.SEL, _ objc.ID, s nsSize) nsSize { return s }).(func(objc.ID, objc.SEL, objc.ID, nsSize) nsSize)
	rangeIDFn := wrapObjCMethod(func(_ objc.ID, _ objc.SEL, r nsRange, actual *nsRange) objc.ID {
		if actual != nil {
			*actual = r
		}
		return 0
	}).(func(objc.ID, objc.SEL, nsRange, *nsRange) objc.ID)
	blkFn := wrapObjCBlock(func(objc.Block, objc.ID) {}).(func(objc.Block, objc.ID))

	var actual nsRange
	inRect := nsRect{Origin: nsPoint{X: 1, Y: 2}, Size: nsSize{W: 3, H: 4}}
	inSize := nsSize{W: 800, H: 600}
	inRange := nsRange{Location: 2, Length: 5}

	if allocs := testing.AllocsPerRun(1000, func() {
		voidFn(0, 0)
		if !boolFn(0, 0, 0) {
			t.Fatal("boolFn returned false")
		}
		if got := rectFn(0, 0, inRect, 0); got != inRect {
			t.Fatalf("rectFn = %+v, want %+v", got, inRect)
		}
		if got := sizeFn(0, 0, 0, inSize); got != inSize {
			t.Fatalf("sizeFn = %+v, want %+v", got, inSize)
		}
		rangeIDFn(0, 0, inRange, &actual)
		blkFn(0, 0)
	}); allocs != 0 {
		t.Fatalf("ObjC wrapper call path allocs = %v, want 0", allocs)
	}
}

var (
	poolDrainSpyOnce     sync.Once
	poolDrainSpyClass    objc.Class
	poolDrainSpyErr      error
	poolDrainSpyReleases atomic.Int32
)

func TestFFIFailFastDarwinWithPoolNormalAndGoPanic(t *testing.T) {
	if err := loadRuntime(); err != nil {
		t.Fatalf("loadRuntime: %v", err)
	}
	poolDrainSpyOnce.Do(func() {
		poolDrainSpyClass, poolDrainSpyErr = registerClassGuarded("AmbiTestPoolDrainSpy", objc.GetClass("NSObject"), nil, []objc.MethodDef{
			{Cmd: sel("release"), Fn: func(objc.ID, objc.SEL) {
				poolDrainSpyReleases.Add(1)
			}},
		})
	})
	if poolDrainSpyErr != nil {
		t.Fatalf("registerClassGuarded: %v", poolDrainSpyErr)
	}

	autoreleaseProbe := func() {
		obj := send(objc.ID(poolDrainSpyClass), "new")
		send(obj, "autorelease")
	}

	// 1. Normal path drains the autorelease pool exactly once (probe released == 1).
	poolDrainSpyReleases.Store(0)
	var ran bool
	withPool(func() {
		ran = true
		autoreleaseProbe()
	})
	if !ran {
		t.Fatal("withPool did not execute fn")
	}
	if got := poolDrainSpyReleases.Load(); got != 1 {
		t.Fatalf("normal withPool drain releases = %d, want 1", got)
	}

	// 2. Ordinary Go panic skips send(pool, "drain") (probe released == 0).
	poolDrainSpyReleases.Store(0)
	var gotPanic any
	func() {
		defer func() { gotPanic = recover() }()
		withPool(func() {
			autoreleaseProbe()
			panic("withpool-go-panic")
		})
	}()
	if gotPanic != "withpool-go-panic" {
		t.Fatalf("withPool panic = %v, want withpool-go-panic", gotPanic)
	}
	if got := poolDrainSpyReleases.Load(); got != 0 {
		t.Fatalf("Go panic withPool drain releases = %d, want 0", got)
	}
}
