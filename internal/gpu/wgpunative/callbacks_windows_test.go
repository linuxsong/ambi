//go:build windows

package wgpunative

import (
	"testing"

	"github.com/linuxsong/ambi/internal/platform"
)

func TestWindowsCallbacksNilMessageAndPanicGuard(t *testing.T) {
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

	g := platform.NewFFIGuard(nil)
	defer g.DisarmWatchdog()
	defer platform.ResetProcessFFIFatalForTest()
	platform.BeginActiveFFIGuard(g)
	defer platform.EndActiveFFIGuard(g)

	wgpuLog.writeMu.Lock()
	origWriter := wgpuLog.writer
	wgpuLog.writer = panickingLogWriter{msg: "win-wgpu-log-boom"}
	wgpuLog.writeMu.Unlock()
	defer func() {
		wgpuLog.writeMu.Lock()
		wgpuLog.writer = origWriter
		wgpuLog.writeMu.Unlock()
	}()

	if got := wgpuLogCB(logLevelError, nil, 0); got != 0 {
		t.Fatalf("wgpuLogCB(nil) = %d, want 0", got)
	}
	if !g.Tripped() || g.Fatal().Value != "win-wgpu-log-boom" {
		t.Fatalf("windows log guard fatal = %#v, want win-wgpu-log-boom", g.Fatal())
	}
}
