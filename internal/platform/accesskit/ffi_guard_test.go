//go:build !wasm && !android && !ios

package accesskit

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const accesskitFFIChildEnv = "AMBI_ACCESSKIT_FFI_FATAL_CHILD"

func TestAccessKitFFIPanicDirectExit(t *testing.T) {
	if scenario := os.Getenv(accesskitFFIChildEnv); scenario != "" {
		req := &nativeActionRequest{}
		switch scenario {
		case "uintptr-cb":
			guardedUintptrCallback(7, func(uintptr) uintptr { panic("accesskit-uintptr-boom") })
		case "void-cb":
			guardedVoidCallback(7, func(uintptr) { panic("accesskit-void-boom") })
		case "void-action":
			guardedVoidAction(req, 7, func(*nativeActionRequest, uintptr) { panic("accesskit-void-action-boom") })
		case "uintptr-action":
			guardedUintptrAction(req, 7, func(*nativeActionRequest, uintptr) uintptr { panic("accesskit-uintptr-action-boom") })
		default:
			os.Exit(11)
		}
		os.Exit(12)
	}

	// Normal return paths remain intact without allocating or panicking.
	if got := guardedUintptrCallback(7, func(tok uintptr) uintptr { return tok + 1 }); got != 8 {
		t.Fatalf("guardedUintptrCallback = %d, want 8", got)
	}
	var voidSeen uintptr
	guardedVoidCallback(9, func(tok uintptr) { voidSeen = tok })
	if voidSeen != 9 {
		t.Fatalf("guardedVoidCallback saw %d, want 9", voidSeen)
	}
	req := &nativeActionRequest{}
	var actionReq *nativeActionRequest
	guardedVoidAction(req, 3, func(r *nativeActionRequest, _ uintptr) { actionReq = r })
	if actionReq != req {
		t.Fatalf("guardedVoidAction req mismatch")
	}
	if got := guardedUintptrAction(req, 4, func(_ *nativeActionRequest, tok uintptr) uintptr { return tok * 2 }); got != 8 {
		t.Fatalf("guardedUintptrAction = %d, want 8", got)
	}

	cases := []struct {
		scenario string
		wantVal  string
	}{
		{scenario: "uintptr-cb", wantVal: "accesskit-uintptr-boom"},
		{scenario: "void-cb", wantVal: "accesskit-void-boom"},
		{scenario: "void-action", wantVal: "accesskit-void-action-boom"},
		{scenario: "uintptr-action", wantVal: "accesskit-uintptr-action-boom"},
	}
	for _, tc := range cases {
		t.Run(tc.scenario, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var errBuf bytes.Buffer
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAccessKitFFIPanicDirectExit$")
			cmd.Env = append(os.Environ(), accesskitFFIChildEnv+"="+tc.scenario)
			cmd.Stderr = &errBuf
			err := cmd.Run()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("exit = (%v), want exit code 2\nstderr:\n%s", err, errBuf.String())
			}
			stderr := errBuf.String()
			for _, want := range []string{"ambi: fatal panic in FFI callback", tc.wantVal, "TestAccessKitFFIPanicDirectExit"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("stderr missing %q:\n%s", want, stderr)
				}
			}
		})
	}
}
