//go:build !(darwin && !ios && arm64 && ambi_metal_native)

package ui

import "testing"

func maybeRunMetalNativeGUIChild() {}

func setScreenshotOpenFailureForTest(t *testing.T) GPUStage {
	t.Helper()
	t.Setenv("AMBI_WGPU_LIB", "/nonexistent/wgpu/library/path")
	return GPUStageLibrary
}
