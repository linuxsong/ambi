package linuxwpe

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

const linuxwpeFFIChildEnv = "AMBI_LINUXWPE_FFI_FATAL_CHILD"

func TestGuardedGetPreeditZeroesOutputsOnEntry(t *testing.T) {
	text := new(uintptr)
	underlines := new(uintptr)
	cursor := new(uint32)
	var pinner runtime.Pinner
	pinner.Pin(text)
	pinner.Pin(underlines)
	pinner.Pin(cursor)
	defer pinner.Unpin()

	*text, *underlines, *cursor = 0xDEADBEEF, 0xCAFEBABE, 99
	var sawZeroed bool
	guardedGetPreedit(
		uintptr(unsafe.Pointer(text)),
		uintptr(unsafe.Pointer(underlines)),
		uintptr(unsafe.Pointer(cursor)),
		func() {
			sawZeroed = *text == 0 && *underlines == 0 && *cursor == 0
		},
	)
	if !sawZeroed {
		t.Fatal("guardedGetPreedit did not clear out-params before invoking callback")
	}
	if *text != 0 || *underlines != 0 || *cursor != 0 {
		t.Fatalf("outputs after empty callback: text=%#x underlines=%#x cursor=%d, want all 0", *text, *underlines, *cursor)
	}
}

func TestLinuxWPEFFIPanicDirectExit(t *testing.T) {
	if scenario := os.Getenv(linuxwpeFFIChildEnv); scenario != "" {
		switch scenario {
		case "wpe":
			guardedWPE(func() uintptr { panic("wpe-boom") })
		case "preedit":
			guardedGetPreedit(0, 0, 0, func() { panic("preedit-boom") })
		default:
			os.Exit(11)
		}
		os.Exit(12)
	}

	if got := guardedWPE(func() uintptr { return 42 }); got != 42 {
		t.Fatalf("guardedWPE = %d, want 42", got)
	}

	if runtime.GOOS == "js" {
		t.Skip("os/exec subprocess tests are not supported on js/wasm")
	}

	for _, tc := range []struct {
		scenario string
		wantVal  string
	}{
		{scenario: "wpe", wantVal: "wpe-boom"},
		{scenario: "preedit", wantVal: "preedit-boom"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var errBuf bytes.Buffer
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestLinuxWPEFFIPanicDirectExit$")
			cmd.Env = append(os.Environ(), linuxwpeFFIChildEnv+"="+tc.scenario)
			cmd.Stderr = &errBuf
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("exit = (%v), want exit code 2\nstderr:\n%s", err, errBuf.String())
			}
			stderr := errBuf.String()
			for _, want := range []string{"ambi: fatal panic in FFI callback", tc.wantVal, "TestLinuxWPEFFIPanicDirectExit"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q:\n%s", want, stderr)
				}
			}
		})
	}
}
