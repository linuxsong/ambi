//go:build darwin && arm64 && !ios

package gpu

import (
	"fmt"
	"testing"
)

func TestGradMaskRenderMetalAndCrossBackend(t *testing.T) {
	requireWGPUBackend(t)
	metalCtx := newMetalTestContext(t)
	wgpuCtx := newTestContext(t)
	suite := makeGradMaskSuite()
	for _, tc := range suite {
		t.Run(tc.name, func(t *testing.T) {
			mBatched := renderWithBatchMode(t, metalCtx, tc.sc, false)
			mUnbatched := renderWithBatchMode(t, metalCtx, tc.sc, true)
			assertImagesByteEqual(t, fmt.Sprintf("metal %s batched vs unbatched", tc.name), mBatched, mUnbatched)
			if tc.ref != nil {
				assertGradMaskChannelMaxDiff(t, fmt.Sprintf("metal %s vs cpu", tc.name), mBatched, tc.ref, 1)
			}
			wBatched := renderWithBatchMode(t, wgpuCtx, tc.sc, false)
			assertGradMaskChannelMaxDiff(t, fmt.Sprintf("metal vs wgpu %s", tc.name), mBatched, wBatched, 1)
		})
	}
}
