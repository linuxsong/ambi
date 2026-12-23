//go:build darwin && arm64 && !ios

package swrender_test

import (
	"os"
	"testing"

	"github.com/linuxsong/ambi/internal/gpu"
	"github.com/linuxsong/ambi/internal/gpu/metalnative"
)

func newCompareGPUContext(tb testing.TB) *gpu.Context {
	tb.Helper()
	dev, err := metalnative.Open()
	if err != nil {
		if os.Getenv("AMBI_REQUIRE_GPU") == "1" {
			tb.Fatalf("AMBI_REQUIRE_GPU=1, but Metal unavailable: %v", err)
		}
		tb.Skipf("gpu unavailable: %v", err)
	}
	ctx, err := gpu.NewContextWithQuota(dev, gpu.NewAbandonedQuota())
	if err != nil {
		dev.Close()
		tb.Fatalf("gpu.NewContextWithQuota(metal): %v", err)
	}
	tb.Cleanup(ctx.Close)
	return ctx
}
