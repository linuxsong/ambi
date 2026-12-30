package win32

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"
)

const win32GuardChildEnv = "AMBI_WIN32_GUARD_FATAL_CHILD"

func TestGuardedQueryInterfaceClearsOutOnEntry(t *testing.T) {
	out := new(uintptr)
	var pinner runtime.Pinner
	pinner.Pin(out)
	defer pinner.Unpin()

	*out = 0xDEADBEEF
	var sawZero bool
	hr := guardedQueryInterface(uintptr(unsafe.Pointer(out)), func() uintptr {
		sawZero = *out == 0
		return 0x80004002
	})
	if !sawZero || hr != 0x80004002 || *out != 0 {
		t.Fatalf("QI entry clear: sawZero=%v hr=%#x out=%#x, want true/E_NOINTERFACE/0", sawZero, hr, *out)
	}
}

func TestWin32FFIPanicDirectExit(t *testing.T) {
	if scenario := os.Getenv(win32GuardChildEnv); scenario != "" {
		switch scenario {
		case "qi":
			guardedQueryInterface(0, func() uintptr { panic("qi-boom") })
		case "hr":
			guardedHRESULT(func() uintptr { panic("com-invoke-boom") })
		case "uintptr":
			guardedUintptr(func() uintptr { panic("enum-boom") })
		default:
			os.Exit(11)
		}
		os.Exit(12)
	}

	if got := guardedHRESULT(func() uintptr { return 0 }); got != 0 {
		t.Fatalf("guardedHRESULT = %#x, want 0", got)
	}
	if got := guardedUintptr(func() uintptr { return 77 }); got != 77 {
		t.Fatalf("guardedUintptr = %d, want 77", got)
	}

	if runtime.GOOS == "js" {
		t.Skip("os/exec subprocess tests are not supported on js/wasm")
	}

	for _, tc := range []struct {
		scenario string
		wantVal  string
	}{
		{scenario: "qi", wantVal: "qi-boom"},
		{scenario: "hr", wantVal: "com-invoke-boom"},
		{scenario: "uintptr", wantVal: "enum-boom"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var errBuf bytes.Buffer
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWin32FFIPanicDirectExit$")
			cmd.Env = append(os.Environ(), win32GuardChildEnv+"="+tc.scenario)
			cmd.Stderr = &errBuf
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("exit = (%v), want exit code 2\nstderr:\n%s", err, errBuf.String())
			}
			stderr := errBuf.String()
			for _, want := range []string{"ambi: fatal panic in FFI callback", tc.wantVal, "TestWin32FFIPanicDirectExit"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q:\n%s", want, stderr)
				}
			}
		})
	}
}
