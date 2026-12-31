//go:build linux && !android && (amd64 || arm64)

package gpu

import (
	"fmt"
	"testing"
)

func TestGradMaskVulkanAndCrossBackend(t *testing.T) {
	requireWGPUBackend(t)
	vkCtx := newVulkanTestContext(t)
	wgpuCtx := newTestContext(t)
	suite := makeGradMaskSuite()
	for _, tc := range suite {
		t.Run(tc.name, func(t *testing.T) {
			vBatched := renderWithBatchMode(t, vkCtx, tc.sc, false)
			vUnbatched := renderWithBatchMode(t, vkCtx, tc.sc, true)
			assertImagesByteEqual(t, fmt.Sprintf("vulkan %s batched vs unbatched", tc.name), vBatched, vUnbatched)
			if tc.ref != nil {
				// Mirror grad_mask_test.go:374-377 for software rasterizers
				// pre-quantizing two-pass RGBA8Unorm layer compositing.
				tol := 1
				if vkCtx.Adapter().Software && tc.name == "rounded_clip_and_layer" {
					tol = 2
				}
				assertGradMaskChannelMaxDiff(t, fmt.Sprintf("vulkan %s vs cpu", tc.name), vBatched, tc.ref, tol)
			}
			wBatched := renderWithBatchMode(t, wgpuCtx, tc.sc, false)
			assertGradMaskChannelMaxDiff(t, fmt.Sprintf("vulkan vs wgpu %s", tc.name), vBatched, wBatched, 1)
		})
	}
}
