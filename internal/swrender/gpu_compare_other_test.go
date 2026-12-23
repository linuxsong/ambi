//go:build !wasm && !android && !ios && !(darwin && arm64)

package swrender_test

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/webgpu"
	"github.com/linuxsong/ambi/internal/gpu/wgpunative"
)

func skipOrRequireGPU(tb testing.TB, err error) {
	tb.Helper()
	if os.Getenv("AMBI_REQUIRE_GPU") == "1" {
		tb.Fatalf("AMBI_REQUIRE_GPU=1, but gpu unavailable: %v", err)
	}
	tb.Skipf("gpu unavailable: %v", err)
}

func newCompareGPUContext(tb testing.TB) *gpu.Context {
	tb.Helper()
	runtime.LockOSThread()
	tb.Cleanup(runtime.UnlockOSThread)
	lib, err := wgpunative.Load()
	if errors.Is(err, wgpunative.ErrLibraryNotFound) {
		skipOrRequireGPU(tb, fmt.Errorf("wgpu-native unavailable: %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	dev, err := wgpunative.Open(lib, nil)
	if errors.Is(err, webgpu.ErrNoAdapter) {
		skipOrRequireGPU(tb, fmt.Errorf("no GPU adapter: %w", err))
	}
	if err != nil {
		tb.Fatal(err)
	}
	ctx, err := gpu.NewContextWithQuota(dev, gpu.NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("gpu.NewContextWithQuota(wgpu): %v", err)
	}
	tb.Cleanup(ctx.Close)
	return ctx
}
