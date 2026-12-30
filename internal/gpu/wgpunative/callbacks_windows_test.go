//go:build windows

package wgpunative

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestWindowsCallbacksNilMessageAndPanicGuard(t *testing.T) {
	const envKey = "AMBI_TEST_WIN_WGPU_FFI_PANIC"
	if os.Getenv(envKey) == "1" {
		wgpuLog.writeMu.Lock()
		wgpuLog.writer = panickingLogWriter{msg: "win-wgpu-log-boom"}
		wgpuLog.writeMu.Unlock()
		_ = wgpuLogCB(logLevelError, nil, 0)
		os.Exit(0)
	}

	// All 6 Windows callbacks must accept nil *nativeStringView safely after
	// installing defer recover() on entry.
	if got := wgpuRequestAdapterCB(0, 0, nil, 0, 0); got != 0 {
		t.Fatalf("wgpuRequestAdapterCB(nil) = %d, want 0", got)
	}
	if got := wgpuRequestDeviceCB(0, 0, nil, 0, 0); got != 0 {
		t.Fatalf("wgpuRequestDeviceCB(nil) = %d, want 0", got)
	}
	if got := wgpuBufferMapCB(0, nil, 0, 0); got != 0 {
		t.Fatalf("wgpuBufferMapCB(nil) = %d, want 0", got)
	}
	if got := wgpuDeviceLostCB(0, 0, nil, 0, 0); got != 0 {
		t.Fatalf("wgpuDeviceLostCB(nil) = %d, want 0", got)
	}
	if got := wgpuUncapturedErrorCB(0, 0, nil, 0, 0); got != 0 {
		t.Fatalf("wgpuUncapturedErrorCB(nil) = %d, want 0", got)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestWindowsCallbacksNilMessageAndPanicGuard$")
	cmd.Env = append(os.Environ(), envKey+"=1")
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
		t.Fatalf("err=%v (want exit code 2)\noutput:\n%s", err, out)
	}
	s := string(out)
	if !strings.Contains(s, "ambi: fatal panic in FFI callback") || !strings.Contains(s, "win-wgpu-log-boom") {
		t.Fatalf("stderr missing header or panic value:\n%s", s)
	}
}
